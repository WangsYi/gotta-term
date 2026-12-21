// Package swarm implements Gotta's Kettu-style Multi-Agent Swarm orchestrator,
// combining concurrent agentproto sessions, a shared message board with @mention
// dispatch, isolated Git worktrees, and Loopback MCP orchestration tools.
package swarm

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var nonRefCharRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func sanitizeRefPart(s string) string {
	s = nonRefCharRe.ReplaceAllString(strings.TrimSpace(s), "-")
	s = strings.Trim(s, "-.")
	if s == "" {
		return "item"
	}
	return strings.ToLower(s)
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	hideCmdWindow(cmd)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// IsGitRepo reports whether dir sits inside a valid Git working tree with HEAD.
func IsGitRepo(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	out, err := runGit(dir, "rev-parse", "--is-inside-work-tree")
	if err != nil || !strings.EqualFold(strings.TrimSpace(out), "true") {
		return false
	}
	_, err = runGit(dir, "rev-parse", "--verify", "HEAD")
	return err == nil
}

// CreateWorktree provisions an isolated Git worktree for a swarm worker under
// <repo>/.gotta-worktrees/<swarmID>/<workerName> on branch gotta/swarm-<id>-<worker>.
func CreateWorktree(repoDir, swarmID, workerName string) (wtPath, branch string, err error) {
	if !IsGitRepo(repoDir) {
		return "", "", fmt.Errorf("swarm: %q is not a git repo with an initial commit", repoDir)
	}
	sPart := sanitizeRefPart(swarmID)
	wPart := sanitizeRefPart(workerName)
	branch = fmt.Sprintf("gotta/swarm-%s-%s", sPart, wPart)
	wtRoot := filepath.Join(repoDir, ".gotta-worktrees", sPart)
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		return "", "", err
	}
	wtPath = filepath.Join(wtRoot, wPart)
	if _, stErr := os.Stat(wtPath); stErr == nil {
		_ = RemoveWorktree(repoDir, wtPath)
	}
	// Try creating a fresh branch; if branch exists from an older run, attach or reset.
	if out, err := runGit(repoDir, "worktree", "add", "-b", branch, wtPath); err != nil {
		if out2, err2 := runGit(repoDir, "worktree", "add", "--force", "-B", branch, wtPath); err2 != nil {
			return "", "", fmt.Errorf("git worktree add: %s (%s)", out2, out)
		}
	}
	return wtPath, branch, nil
}

// RemoveWorktree removes an isolated worker worktree cleanly and prunes stale entries.
func RemoveWorktree(repoDir, wtPath string) error {
	if strings.TrimSpace(wtPath) == "" {
		return nil
	}
	var removeErr error
	if strings.TrimSpace(repoDir) != "" {
		if _, err := runGit(repoDir, "worktree", "remove", "--force", wtPath); err != nil {
			removeErr = err
		} else {
			_, _ = runGit(repoDir, "worktree", "prune")
			return nil
		}
	}
	if err := os.RemoveAll(wtPath); err != nil {
		return err
	}
	if strings.TrimSpace(repoDir) != "" {
		_, _ = runGit(repoDir, "worktree", "prune")
	}
	if removeErr != nil {
		// Directory is already gone; prune succeeded or best-effort.
		return nil
	}
	return nil
}

// WorktreeDiff returns a combined diff (committed branch delta when available,
// uncommitted patch, and short status summary) for a worker's worktree.
func WorktreeDiff(repoDir, wtPath, branch string) (string, error) {
	dir := strings.TrimSpace(wtPath)
	if dir == "" {
		dir = strings.TrimSpace(repoDir)
	}
	if dir == "" {
		return "", fmt.Errorf("swarm: empty worktree path")
	}
	var parts []string
	if strings.TrimSpace(branch) != "" && strings.TrimSpace(repoDir) != "" && IsGitRepo(repoDir) {
		if out, err := runGit(repoDir, "diff", "HEAD..."+branch); err == nil && out != "" {
			parts = append(parts, out)
		}
	}
	if out, err := runGit(dir, "diff"); err == nil && out != "" {
		parts = append(parts, out)
	} else if err != nil && len(parts) == 0 {
		return "", err
	}
	if st, err := runGit(dir, "status", "--short"); err == nil && st != "" {
		parts = append(parts, "Status:\n"+st)
	}
	return strings.Join(parts, "\n\n"), nil
}

// MergeWorktreeBranch merges branch into the current HEAD of repoDir.
func MergeWorktreeBranch(repoDir, branch string) (string, error) {
	repoDir = strings.TrimSpace(repoDir)
	branch = strings.TrimSpace(branch)
	if !IsGitRepo(repoDir) {
		return "", fmt.Errorf("swarm: %q is not a git repo", repoDir)
	}
	if branch == "" {
		return "", fmt.Errorf("swarm: empty branch name")
	}
	out, err := runGit(repoDir, "merge", "--no-ff", "--no-edit", branch)
	if err != nil {
		_, _ = runGit(repoDir, "merge", "--abort")
		return out, fmt.Errorf("git merge %s: %w (%s)", branch, err, out)
	}
	return out, nil
}

// PruneStaleWorktrees prunes git worktree metadata and removes any directories
// under <repoDir>/.gotta-worktrees that are not present in activePaths.
func PruneStaleWorktrees(repoDir string, activePaths map[string]bool) error {
	repoDir = strings.TrimSpace(repoDir)
	if repoDir == "" {
		return nil
	}
	if IsGitRepo(repoDir) {
		_, _ = runGit(repoDir, "worktree", "prune")
	}
	root := filepath.Join(repoDir, ".gotta-worktrees")
	swarmDirs, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, sd := range swarmDirs {
		if !sd.IsDir() {
			continue
		}
		sPath := filepath.Join(root, sd.Name())
		workerDirs, err := os.ReadDir(sPath)
		if err != nil {
			continue
		}
		for _, wd := range workerDirs {
			if !wd.IsDir() {
				continue
			}
			wPath := filepath.Join(sPath, wd.Name())
			key := normWorktreeKey(wPath)
			if activePaths[key] {
				continue
			}
			_ = RemoveWorktree(repoDir, wPath)
		}
		// Remove empty swarm folder.
		if rem, err := os.ReadDir(sPath); err == nil && len(rem) == 0 {
			_ = os.Remove(sPath)
		}
	}
	if rem, err := os.ReadDir(root); err == nil && len(rem) == 0 {
		_ = os.Remove(root)
	}
	return nil
}

func normWorktreeKey(p string) string {
	abs, err := filepath.Abs(p)
	if err == nil {
		p = abs
	}
	return strings.ToLower(filepath.Clean(p))
}

// DiffSummary returns a compact `git status --short` summary for a worktree or repo.
func DiffSummary(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", nil
	}
	return runGit(dir, "status", "--short")
}
