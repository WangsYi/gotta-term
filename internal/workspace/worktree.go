package workspace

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

func runWorktreeGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	hideCmdWindow(cmd)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func isGitRepo(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	out, err := runWorktreeGit(dir, "rev-parse", "--is-inside-work-tree")
	if err != nil || !strings.EqualFold(strings.TrimSpace(out), "true") {
		return false
	}
	_, err = runWorktreeGit(dir, "rev-parse", "--verify", "HEAD")
	return err == nil
}

// createWorktree provisions an isolated Git worktree under
// <repo>/.gotta-worktrees/<scope>/<name> on branch gotta/wt-<scope>-<name>.
func createWorktree(repoDir, scope, name string) (wtPath, branch string, err error) {
	if !isGitRepo(repoDir) {
		return "", "", fmt.Errorf("worktree: %q is not a git repo with an initial commit", repoDir)
	}
	sPart := sanitizeRefPart(scope)
	nPart := sanitizeRefPart(name)
	branch = fmt.Sprintf("gotta/wt-%s-%s", sPart, nPart)
	wtRoot := filepath.Join(repoDir, ".gotta-worktrees", sPart)
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		return "", "", err
	}
	wtPath = filepath.Join(wtRoot, nPart)
	if _, stErr := os.Stat(wtPath); stErr == nil {
		_ = removeWorktree(repoDir, wtPath)
	}
	if out, err := runWorktreeGit(repoDir, "worktree", "add", "-b", branch, wtPath); err != nil {
		if out2, err2 := runWorktreeGit(repoDir, "worktree", "add", "--force", "-B", branch, wtPath); err2 != nil {
			return "", "", fmt.Errorf("git worktree add: %s (%s)", out2, out)
		}
	}
	return wtPath, branch, nil
}

func removeWorktree(repoDir, wtPath string) error {
	if strings.TrimSpace(wtPath) == "" {
		return nil
	}
	if strings.TrimSpace(repoDir) != "" {
		if _, err := runWorktreeGit(repoDir, "worktree", "remove", "--force", wtPath); err == nil {
			_, _ = runWorktreeGit(repoDir, "worktree", "prune")
			return nil
		}
	}
	if err := os.RemoveAll(wtPath); err != nil {
		return err
	}
	if strings.TrimSpace(repoDir) != "" {
		_, _ = runWorktreeGit(repoDir, "worktree", "prune")
	}
	return nil
}
