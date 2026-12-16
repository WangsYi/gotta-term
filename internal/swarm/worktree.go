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

// RemoveWorktree removes an isolated worker worktree cleanly.
func RemoveWorktree(repoDir, wtPath string) error {
	if strings.TrimSpace(wtPath) == "" {
		return nil
	}
	if strings.TrimSpace(repoDir) != "" {
		if _, err := runGit(repoDir, "worktree", "remove", "--force", wtPath); err == nil {
			return nil
		}
	}
	return os.RemoveAll(wtPath)
}

// DiffSummary returns a compact `git status --short` summary for a worktree or repo.
func DiffSummary(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", nil
	}
	return runGit(dir, "status", "--short")
}
