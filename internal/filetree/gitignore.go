package filetree

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"gotta/internal/vfs"
)

// Matcher applies .gitignore rules: `*` (in-name), `**` (any depth),
// `?`, trailing-`/` dir-only, `!` negation, and leading-`/` anchoring —
// the subset Warp's `ignore` crate implements that matters in practice.
type Matcher struct {
	root  string
	rel   func(root, p string) (string, error) // nil → filepath.Rel
	rules []rule
}

type rule struct {
	pat      string
	neg      bool
	dirOnly  bool
	anchored bool
	hasSlash bool
}

// LoadIgnores reads the .gitignore files rooted at root (just root's;
// nested ignores are covered as directories expand via Reload).
func LoadIgnores(root string) *Matcher {
	return LoadIgnoresFS(vfs.Local, root)
}

// LoadIgnoresFS is LoadIgnores on any filesystem — remote roots read
// their own ignore files over ssh and skip the machine's global ones.
func LoadIgnoresFS(fsys vfs.FS, root string) *Matcher {
	m := &Matcher{root: fsys.Clean(root), rel: fsys.Rel}
	m.readFS(fsys, fsys.Join(root, ".gitignore"))
	m.readFS(fsys, fsys.Join(root, ".git", "info", "exclude"))
	if fsys.Local() {
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
			m.readFS(fsys, fsys.Join(xdg, "git", "ignore"))
		}
		if home, err := os.UserHomeDir(); err == nil {
			m.readFS(fsys, fsys.Join(home, ".config", "git", "ignore"))
		}
	}
	return m
}

func (m *Matcher) read(path string) { m.readFS(vfs.Local, path) }

func (m *Matcher) readFS(fsys vfs.FS, path string) {
	b, err := fsys.Read(path)
	if err != nil {
		return
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		r := rule{}
		if strings.HasPrefix(line, "!") {
			r.neg = true
			line = line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		if strings.HasPrefix(line, "/") {
			r.anchored = true
			line = strings.TrimPrefix(line, "/")
		}
		r.hasSlash = strings.Contains(line, "/")
		r.pat = line
		m.rules = append(m.rules, r)
	}
}

// Match reports whether path (absolute) is ignored, isDir its kind.
func (m *Matcher) Match(path string, isDir bool) bool {
	relFn := m.rel
	if relFn == nil {
		relFn = filepath.Rel
	}
	rel, err := relFn(m.root, path)
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	ignored := false
	for _, r := range m.rules {
		if r.dirOnly && !isDir {
			continue
		}
		if matchRule(r, rel) {
			ignored = !r.neg
		}
	}
	return ignored
}

func matchRule(r rule, rel string) bool {
	pat := r.pat
	if r.anchored || r.hasSlash {
		return matchGlob(pat, rel)
	}
	// unanchored: the pattern matches at any depth
	for i := 0; i <= strings.Count(rel, "/"); i++ {
		if matchGlob(pat, lastSegments(rel, i+1)) {
			return true
		}
	}
	return matchGlob(pat, filepath.Base(rel)) || matchGlob(pat, rel)
}

func lastSegments(p string, n int) string {
	parts := strings.Split(p, "/")
	if n >= len(parts) {
		return p
	}
	return strings.Join(parts[len(parts)-n:], "/")
}

// matchGlob is a recursive glob with * ? and ** support.
func matchGlob(pat, s string) bool {
	if pat == s {
		return true
	}
	if pat == "" {
		return s == ""
	}
	if strings.HasPrefix(pat, "**/") {
		// **/ consumes zero or more leading path segments.
		if matchGlob(pat[3:], s) {
			return true
		}
		for i := 0; i < len(s); i++ {
			if s[i] == '/' && matchGlob(pat, s[i+1:]) {
				return true
			}
		}
		return false
	}
	if strings.HasSuffix(pat, "/**") {
		return matchGlob(pat[:len(pat)-3], s) || strings.HasPrefix(s, pat[:len(pat)-3]+"/")
	}
	i := strings.IndexByte(pat, '*')
	if i < 0 {
		// no wildcard left: compare char-wise with ? support
		return matchChars(pat, s)
	}
	prefix, rest := pat[:i], pat[i+1:]
	if !matchChars(prefix, s[:min(len(prefix), len(s))]) || len(s) < len(prefix) {
		return false
	}
	tail := s[len(prefix):]
	for j := 0; j <= len(tail); j++ {
		if matchGlob(rest, tail[j:]) {
			return true
		}
	}
	return false
}

func matchChars(pat, s string) bool {
	if len(pat) != len(s) {
		return false
	}
	for i := 0; i < len(pat); i++ {
		if pat[i] != '?' && pat[i] != s[i] {
			return false
		}
	}
	return true
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
