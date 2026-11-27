package session

import (
	"os"
	"path/filepath"
	"strings"
)

// gitBranch reads the current branch by walking up from dir to the
// nearest .git/HEAD — no git process. Empty when not in a repository or
// HEAD is detached.
func gitBranch(dir string) string {
	for d := dir; d != ""; d = parentDir(d) {
		head := filepath.Join(d, ".git", "HEAD")
		data, err := os.ReadFile(head)
		if err != nil {
			continue
		}
		s := strings.TrimSpace(string(data))
		if b, ok := strings.CutPrefix(s, "ref: refs/heads/"); ok {
			return b
		}
		if len(s) >= 8 {
			return s[:8] // detached HEAD: short hash
		}
		return ""
	}
	return ""
}

func parentDir(d string) string {
	p := filepath.Dir(d)
	if p == d {
		return ""
	}
	return p
}

// GitBranchOf exports gitBranch for views showing the context row.
func GitBranchOf(dir string) string { return gitBranch(dir) }
