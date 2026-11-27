// Package complete computes completions for the input editor: command
// names for the first word (executables on PATH, PATHEXT on Windows),
// file and directory paths for later words.
package complete

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// Item is one completion offer.
type Item struct {
	Text  string // inserted text
	Label string // shown text (Text when empty)
	Dir   bool   // completes to a directory
}

// Result is the replacement for the range [Start, Cursor) of input.
type Result struct {
	Start int // byte offset the completion replaces
	Items []Item
}

// Complete returns the completions for input whose caret is at cursor
// (byte offset). No result when the caret is mid-token left of text.
func Complete(input string, cursor int, cwd string) *Result {
	if cursor < 0 || cursor > len(input) {
		cursor = len(input)
	}
	start := cursor
	for start > 0 && !isSpace(input[start-1]) {
		start--
	}
	token := input[start:cursor]
	// First word = command; later words = paths.
	wordStart := 0
	for wordStart < len(input) && isSpace(input[wordStart]) {
		wordStart++
	}
	res := &Result{Start: start}
	if start == wordStart {
		res.Items = commandCandidates(token)
	} else {
		res.Items = pathCandidates(token, cwd)
	}
	return res
}

func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' }

// Quote wraps s for the shell when it contains spaces.
func Quote(s string) string {
	if strings.ContainsAny(s, " \t'\"") {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	return s
}

var (
	pathMu   sync.Mutex
	commands []string
	cmdsOnce bool
)

// commandCandidates lists executables on PATH matching prefix.
func commandCandidates(prefix string) []Item {
	pathMu.Lock()
	if !cmdsOnce {
		commands = scanPath()
		cmdsOnce = true
	}
	cmds := commands
	pathMu.Unlock()
	var out []Item
	for _, c := range cmds {
		if strings.HasPrefix(strings.ToLower(c), strings.ToLower(prefix)) {
			out = append(out, Item{Text: c})
		}
	}
	return out
}

func scanPath() []string {
	seen := map[string]bool{}
	var out []string
	exts := []string{""}
	if runtime.GOOS == "windows" {
		exts = nil
		for _, e := range strings.Split(os.Getenv("PATHEXT"), ";") {
			if e != "" {
				exts = append(exts, strings.ToLower(e))
			}
		}
		if len(exts) == 0 {
			exts = []string{".exe", ".bat", ".cmd", ".ps1"}
		}
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if runtime.GOOS == "windows" {
				low := strings.ToLower(name)
				ok := false
				for _, x := range exts {
					if strings.HasSuffix(low, x) {
						name = name[:len(name)-len(x)]
						ok = true
						break
					}
				}
				if !ok {
					continue
				}
			}
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	sort.Strings(out)
	return out
}

// pathCandidates lists directory entries matching the token. A token may
// be absolute or relative to cwd; \ and / both separate on Windows.
func pathCandidates(token, cwd string) []Item {
	t := strings.TrimPrefix(token, "'")
	dirPart, frag := splitPath(t)
	dir := dirPart
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(cwd, filepath.FromSlash(dir))
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Item
	for _, e := range ents {
		if !strings.HasPrefix(strings.ToLower(e.Name()), strings.ToLower(frag)) {
			continue
		}
		name := e.Name()
		it := Item{Label: name, Dir: e.IsDir()}
		full := dirPart + name
		if it.Dir {
			full += string(filepath.Separator)
		}
		it.Text = Quote(full)
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

// splitPath splits a path token into its directory part (kept, with the
// separator) and the fragment to complete.
func splitPath(t string) (dir, frag string) {
	i := strings.LastIndexAny(t, `/\`)
	if i < 0 {
		return "", t
	}
	return t[:i+1], t[i+1:]
}
