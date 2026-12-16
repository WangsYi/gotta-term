package agentproto

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gotta/internal/config"
)

// SavedSession describes one resumable local or recorded coding-agent session.
type SavedSession struct {
	AgentID     string    `json:"agent_id"`
	SessionID   string    `json:"session_id"`
	SessionFile string    `json:"session_file,omitempty"`
	TargetID    string    `json:"target_id"`
	Cwd         string    `json:"cwd"`
	Title       string    `json:"title,omitempty"`
	Model       string    `json:"model,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
	Source      string    `json:"source,omitempty"` // "gotta" | "claude" | "pi" | "codex"
}

// ResumeToken returns the identifier/path that should be passed as ResumeSessionID.
func (s SavedSession) ResumeToken() string {
	if s.AgentID == "pi" && strings.TrimSpace(s.SessionFile) != "" {
		return s.SessionFile
	}
	return s.SessionID
}

// HistoryStore records and discovers resumable coding-agent sessions across Gotta
// and native agent session directories (~/.claude, ~/.pi, ~/.codex).
type HistoryStore struct {
	mu       sync.Mutex
	path     string
	sessions []SavedSession
}

var (
	defaultHistOnce sync.Once
	defaultHist     *HistoryStore
)

// DefaultHistory returns the process-wide HistoryStore persisted under
// <config.Dir()>/agent-sessions.json.
func DefaultHistory() *HistoryStore {
	defaultHistOnce.Do(func() {
		defaultHist = NewHistoryStore("")
	})
	return defaultHist
}

// NewHistoryStore opens or creates a HistoryStore backed by path.
func NewHistoryStore(path string) *HistoryStore {
	if strings.TrimSpace(path) == "" {
		if dir, err := config.Dir(); err == nil {
			path = filepath.Join(dir, "agent-sessions.json")
		}
	}
	h := &HistoryStore{path: path}
	h.load()
	return h
}

func (h *HistoryStore) load() {
	if h == nil || h.path == "" {
		return
	}
	b, err := os.ReadFile(h.path)
	if err != nil {
		return
	}
	var doc struct {
		Sessions []SavedSession `json:"sessions"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return
	}
	h.mu.Lock()
	h.sessions = append([]SavedSession(nil), doc.Sessions...)
	h.mu.Unlock()
}

func (h *HistoryStore) saveLocked() {
	if h.path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0o755); err != nil {
		return
	}
	b, err := json.MarshalIndent(map[string]any{"sessions": h.sessions}, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(h.path, b, 0o600)
}

// Record inserts or updates one session record in history.
func (h *HistoryStore) Record(rec SavedSession) {
	if h == nil || strings.TrimSpace(rec.SessionID) == "" {
		return
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = time.Now()
	}
	if rec.TargetID == "" {
		rec.TargetID = "local"
	}
	if rec.Source == "" {
		rec.Source = "gotta"
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	found := false
	for i := range h.sessions {
		if strings.EqualFold(h.sessions[i].AgentID, rec.AgentID) && h.sessions[i].SessionID == rec.SessionID {
			if rec.Title == "" {
				rec.Title = h.sessions[i].Title
			}
			if rec.Model == "" {
				rec.Model = h.sessions[i].Model
			}
			if rec.Cwd == "" {
				rec.Cwd = h.sessions[i].Cwd
			}
			if rec.SessionFile == "" {
				rec.SessionFile = h.sessions[i].SessionFile
			}
			h.sessions[i] = rec
			found = true
			break
		}
	}
	if !found {
		h.sessions = append(h.sessions, rec)
	}
	sort.Slice(h.sessions, func(i, j int) bool {
		return h.sessions[i].UpdatedAt.After(h.sessions[j].UpdatedAt)
	})
	if len(h.sessions) > 120 {
		h.sessions = h.sessions[:120]
	}
	h.saveLocked()
}

// ListFor returns recent resumable sessions for agentID (or all agents if ""),
// prioritizing sessions matching targetID and cwd.
func (h *HistoryStore) ListFor(agentID, targetID, cwd string, limit int) []SavedSession {
	home, _ := os.UserHomeDir()
	return h.listWithHome(agentID, targetID, cwd, home, limit)
}

func (h *HistoryStore) listWithHome(agentID, targetID, cwd, home string, limit int) []SavedSession {
	if limit <= 0 {
		limit = 20
	}
	byKey := map[string]SavedSession{}
	add := func(s SavedSession) {
		if s.SessionID == "" {
			return
		}
		if agentID != "" && !strings.EqualFold(s.AgentID, agentID) {
			return
		}
		key := strings.ToLower(s.AgentID) + "|" + s.SessionID
		if cur, ok := byKey[key]; ok {
			if cur.Title == "" {
				cur.Title = s.Title
			}
			if cur.SessionFile == "" {
				cur.SessionFile = s.SessionFile
			}
			if s.UpdatedAt.After(cur.UpdatedAt) {
				cur.UpdatedAt = s.UpdatedAt
			}
			byKey[key] = cur
			return
		}
		byKey[key] = s
	}

	if h != nil {
		h.mu.Lock()
		for _, s := range h.sessions {
			add(s)
		}
		h.mu.Unlock()
	}

	if home != "" && (targetID == "" || targetID == "local") {
		if agentID == "" || strings.EqualFold(agentID, "claude") {
			for _, s := range scanClaudeSessions(filepath.Join(home, ".claude", "projects"), 15) {
				add(s)
			}
		}
		if agentID == "" || strings.EqualFold(agentID, "pi") {
			for _, s := range scanPiSessions(filepath.Join(home, ".pi", "agent", "sessions"), 15) {
				add(s)
			}
		}
		if agentID == "" || strings.EqualFold(agentID, "codex") {
			for _, s := range scanCodexSessions(filepath.Join(home, ".codex", "sessions"), 15) {
				add(s)
			}
		}
	}

	out := make([]SavedSession, 0, len(byKey))
	for _, s := range byKey {
		out = append(out, s)
	}
	normCwd := normSessPath(cwd)
	sort.SliceStable(out, func(i, j int) bool {
		mi := normCwd != "" && normSessPath(out[i].Cwd) == normCwd
		mj := normCwd != "" && normSessPath(out[j].Cwd) == normCwd
		if mi != mj {
			return mi
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func normSessPath(p string) string {
	return strings.TrimRight(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), `\`, `/`)), "/")
}

type fileEntry struct {
	path string
	mod  time.Time
}

func newestJSONLFiles(root string, maxFiles int) []fileEntry {
	var files []fileEntry
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil
		}
		if !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
			if info, err := d.Info(); err == nil {
				files = append(files, fileEntry{path: p, mod: info.ModTime()})
			}
		}
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	if len(files) > maxFiles {
		files = files[:maxFiles]
	}
	return files
}

func readHeadLines(path string, maxLines int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 512*1024)
	var lines []string
	for len(lines) < maxLines && sc.Scan() {
		if t := strings.TrimSpace(sc.Text()); t != "" {
			lines = append(lines, t)
		}
	}
	return lines
}

func scanClaudeSessions(root string, maxFiles int) []SavedSession {
	var out []SavedSession
	for _, fe := range newestJSONLFiles(root, maxFiles) {
		sid := strings.TrimSuffix(filepath.Base(fe.path), filepath.Ext(fe.path))
		var cwd, title string
		for _, ln := range readHeadLines(fe.path, 25) {
			var m map[string]any
			if json.Unmarshal([]byte(ln), &m) != nil {
				continue
			}
			if s := strVal(m, "sessionId"); s != "" {
				sid = s
			}
			if c := strVal(m, "cwd"); c != "" && cwd == "" {
				cwd = c
			}
			if strVal(m, "type") == "user" && title == "" {
				if msg := mapVal(m, "message"); msg != nil {
					title = extractTextPreview(msg["content"], 60)
				}
			}
		}
		if sid != "" {
			out = append(out, SavedSession{
				AgentID:     "claude",
				SessionID:   sid,
				SessionFile: fe.path,
				TargetID:    "local",
				Cwd:         cwd,
				Title:       title,
				UpdatedAt:   fe.mod,
				Source:      "claude",
			})
		}
	}
	return out
}

func scanPiSessions(root string, maxFiles int) []SavedSession {
	var out []SavedSession
	for _, fe := range newestJSONLFiles(root, maxFiles) {
		sid := strings.TrimSuffix(filepath.Base(fe.path), filepath.Ext(fe.path))
		var cwd, title string
		for _, ln := range readHeadLines(fe.path, 20) {
			var m map[string]any
			if json.Unmarshal([]byte(ln), &m) != nil {
				continue
			}
			switch strVal(m, "type") {
			case "session":
				if s := strVal(m, "id"); s != "" {
					sid = s
				}
				if c := strVal(m, "cwd"); c != "" {
					cwd = c
				}
			case "message":
				if title == "" {
					if msg := mapVal(m, "message"); msg != nil && strVal(msg, "role") == "user" {
						title = extractTextPreview(msg["content"], 60)
					}
				}
			}
		}
		out = append(out, SavedSession{
			AgentID:     "pi",
			SessionID:   sid,
			SessionFile: fe.path,
			TargetID:    "local",
			Cwd:         cwd,
			Title:       title,
			UpdatedAt:   fe.mod,
			Source:      "pi",
		})
	}
	return out
}

func scanCodexSessions(root string, maxFiles int) []SavedSession {
	var out []SavedSession
	for _, fe := range newestJSONLFiles(root, maxFiles) {
		sid := strings.TrimSuffix(filepath.Base(fe.path), filepath.Ext(fe.path))
		var cwd, title string
		for _, ln := range readHeadLines(fe.path, 20) {
			var m map[string]any
			if json.Unmarshal([]byte(ln), &m) != nil {
				continue
			}
			switch strVal(m, "type") {
			case "session_meta":
				if p := mapVal(m, "payload"); p != nil {
					if s := strVal(p, "id"); s != "" {
						sid = s
					}
					if c := strVal(p, "cwd"); c != "" {
						cwd = c
					}
				}
			case "event_msg", "response_item":
				if title == "" {
					if p := mapVal(m, "payload"); p != nil && (strVal(p, "type") == "user_message" || strVal(p, "role") == "user") {
						if txt := strVal(p, "message", "text"); txt != "" {
							title = extractTextPreview(txt, 60)
						} else {
							title = extractTextPreview(p["content"], 60)
						}
					}
				}
			}
		}
		out = append(out, SavedSession{
			AgentID:     "codex",
			SessionID:   sid,
			SessionFile: fe.path,
			TargetID:    "local",
			Cwd:         cwd,
			Title:       title,
			UpdatedAt:   fe.mod,
			Source:      "codex",
		})
	}
	return out
}

func extractTextPreview(v any, maxRunes int) string {
	var raw string
	switch x := v.(type) {
	case string:
		raw = x
	case []any:
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				if t := strVal(m, "text"); t != "" {
					raw = t
					break
				}
			}
		}
	}
	raw = strings.Join(strings.Fields(raw), " ")
	r := []rune(raw)
	if len(r) > maxRunes {
		return string(r[:maxRunes-1]) + "…"
	}
	return raw
}
