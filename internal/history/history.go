// Package history keeps the command history: a JSONL file in the config
// dir, newest last, consecutive duplicates dropped, capped at 10k.
package history

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Entry is one executed command.
type Entry struct {
	Command  string    `json:"cmd"`
	Cwd      string    `json:"cwd,omitempty"`
	ExitCode int       `json:"exit"`
	Time     time.Time `json:"ts"`
}

const maxEntries = 10000

// History is the session's persistent command history.
type History struct {
	mu      sync.Mutex
	path    string
	entries []Entry
}

// Open loads history.jsonl from the config dir, creating it on save.
func Open() (*History, error) {
	dir, err := configDir()
	if err != nil {
		return nil, err
	}
	return OpenAt(filepath.Join(dir, "history.jsonl"))
}

func configDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "gotta"), nil
}

// OpenAt opens a history file at path (tests).
func OpenAt(path string) (*History, error) {
	h := &History{path: path}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return h, nil
		}
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Command != "" {
			h.entries = append(h.entries, e)
		}
	}
	return h, sc.Err()
}

// Add records a command, dropping a consecutive duplicate and capping at
// 10k entries.
func (h *History) Add(e Entry) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if e.Command == "" {
		return
	}
	if n := len(h.entries); n > 0 && h.entries[n-1].Command == e.Command && h.entries[n-1].Cwd == e.Cwd {
		return
	}
	h.entries = append(h.entries, e)
	if len(h.entries) > maxEntries {
		h.entries = h.entries[len(h.entries)-maxEntries:]
	}
	h.saveLocked()
}

func (h *History) saveLocked() {
	if err := os.MkdirAll(filepath.Dir(h.path), 0o755); err != nil {
		return
	}
	f, err := os.Create(h.path)
	if err != nil {
		return
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, e := range h.entries {
		enc.Encode(e)
	}
}

// Entries returns all entries, oldest first.
func (h *History) Entries() []Entry {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Entry(nil), h.entries...)
}

// Suggest returns the newest entry starting with prefix, for ghost-text
// autosuggestion. Empty prefix matches nothing.
func (h *History) Suggest(prefix string) (Entry, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if prefix == "" {
		return Entry{}, false
	}
	for i := len(h.entries) - 1; i >= 0; i-- {
		if strings.HasPrefix(h.entries[i].Command, prefix) {
			return h.entries[i], true
		}
	}
	return Entry{}, false
}

// Search returns entries containing the query (or equal — fuzzy enough
// for M1), newest first, deduplicated.
func (h *History) Search(query string) []Entry {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []Entry
	seen := map[string]bool{}
	for i := len(h.entries) - 1; i >= 0; i-- {
		e := h.entries[i]
		if query != "" && !strings.Contains(e.Command, query) {
			continue
		}
		if seen[e.Command] {
			continue
		}
		seen[e.Command] = true
		out = append(out, e)
	}
	return out
}
