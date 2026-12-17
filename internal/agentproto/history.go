package agentproto

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"gotta/internal/config"
)

// SavedSession describes one resumable local or recorded coding-agent session.
type SavedSession struct {
	AgentID      string    `json:"agent_id"`
	SessionID    string    `json:"session_id"`
	SessionFile  string    `json:"session_file,omitempty"`
	TargetID     string    `json:"target_id"`
	Cwd          string    `json:"cwd"`
	Title        string    `json:"title,omitempty"`
	Model        string    `json:"model,omitempty"`
	MessageCount int       `json:"message_count,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
	Source       string    `json:"source,omitempty"` // "gotta" | "claude" | "pi" | "codex"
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
		if testing.Testing() {
			defaultHist = &HistoryStore{}
			return
		}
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
			if rec.MessageCount == 0 {
				rec.MessageCount = h.sessions[i].MessageCount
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
	return h.ListResumable(agentID, targetID, cwd, "", limit)
}

// ListResumable returns recent non-empty resumable sessions for agentID,
// excluding excludeSessionID (typically the currently open session).
func (h *HistoryStore) ListResumable(agentID, targetID, cwd, excludeSessionID string, limit int) []SavedSession {
	return h.ListResumableInScope(agentID, targetID, cwd, excludeSessionID, false, limit)
}

// ListResumableInScope returns recent non-empty resumable sessions for agentID,
// optionally restricted to cwd when onlyCwd is true.
func (h *HistoryStore) ListResumableInScope(agentID, targetID, cwd, excludeSessionID string, onlyCwd bool, limit int) []SavedSession {
	home, _ := os.UserHomeDir()
	return h.listWithHomeOpts(agentID, targetID, cwd, home, excludeSessionID, onlyCwd, limit)
}

func (h *HistoryStore) listWithHome(agentID, targetID, cwd, home string, limit int) []SavedSession {
	return h.listWithHomeOpts(agentID, targetID, cwd, home, "", false, limit)
}

func (h *HistoryStore) listWithHomeOpts(agentID, targetID, cwd, home, excludeSessionID string, onlyCwd bool, limit int) []SavedSession {
	if limit <= 0 {
		limit = 20
	}
	byKey := map[string]SavedSession{}
	add := func(s SavedSession) {
		if s.SessionID == "" {
			return
		}
		if excludeSessionID != "" && strings.EqualFold(s.SessionID, excludeSessionID) {
			return
		}
		if agentID != "" && !strings.EqualFold(s.AgentID, agentID) {
			return
		}
		if s.MessageCount == 0 && strings.TrimSpace(s.Title) == "" {
			return
		}
		if strings.EqualFold(s.AgentID, "pi") && (targetID == "" || targetID == "local") {
			if strings.TrimSpace(s.SessionFile) == "" {
				return
			}
			if _, err := os.Stat(s.SessionFile); err != nil {
				return
			}
		}
		key := strings.ToLower(s.AgentID) + "|" + s.SessionID
		if cur, ok := byKey[key]; ok {
			if cur.Title == "" {
				cur.Title = s.Title
			}
			if cur.Model == "" {
				cur.Model = s.Model
			}
			if s.Source != "gotta" {
				if s.SessionFile != "" {
					cur.SessionFile = s.SessionFile
				}
				if s.Cwd != "" {
					cur.Cwd = s.Cwd
				}
			} else {
				if cur.SessionFile == "" {
					cur.SessionFile = s.SessionFile
				}
				if cur.Cwd == "" {
					cur.Cwd = s.Cwd
				}
			}
			if s.MessageCount > cur.MessageCount {
				cur.MessageCount = s.MessageCount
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
			for _, s := range scanClaudeSessions(filepath.Join(home, ".claude", "projects"), 30) {
				add(s)
			}
		}
		if agentID == "" || strings.EqualFold(agentID, "pi") {
			for _, s := range scanPiSessions(filepath.Join(home, ".pi", "agent", "sessions"), 80) {
				add(s)
			}
		}
		if agentID == "" || strings.EqualFold(agentID, "codex") {
			for _, s := range scanCodexSessions(filepath.Join(home, ".codex", "sessions"), 30) {
				add(s)
			}
		}
	}

	normCwd := normSessPath(cwd)
	out := make([]SavedSession, 0, len(byKey))
	for _, s := range byKey {
		if onlyCwd && normCwd != "" && normSessPath(s.Cwd) != normCwd {
			continue
		}
		out = append(out, s)
	}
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
		var cwd, title, model string
		msgCount := 0
		for _, ln := range readHeadLines(fe.path, 60) {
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
			typ := strVal(m, "type")
			if typ == "user" || typ == "assistant" {
				msgCount++
			}
			if typ == "assistant" && model == "" {
				if msg := mapVal(m, "message"); msg != nil {
					model = strVal(msg, "model")
				}
			}
			if typ == "user" && title == "" {
				if msg := mapVal(m, "message"); msg != nil {
					title = extractTextPreview(msg["content"], 60)
				}
			}
		}
		if sid != "" && (msgCount > 0 || title != "") {
			out = append(out, SavedSession{
				AgentID:      "claude",
				SessionID:    sid,
				SessionFile:  fe.path,
				TargetID:     "local",
				Cwd:          cwd,
				Title:        title,
				Model:        model,
				MessageCount: msgCount,
				UpdatedAt:    fe.mod,
				Source:       "claude",
			})
		}
	}
	return out
}

func scanPiSessions(root string, maxFiles int) []SavedSession {
	var out []SavedSession
	for _, fe := range newestJSONLFiles(root, maxFiles) {
		sid := strings.TrimSuffix(filepath.Base(fe.path), filepath.Ext(fe.path))
		var cwd, title, model string
		msgCount := 0
		for _, ln := range readHeadLines(fe.path, 80) {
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
			case "model_change":
				prov := strVal(m, "provider")
				mid := strVal(m, "modelId")
				if mid != "" {
					if prov != "" {
						model = prov + "/" + mid
					} else {
						model = mid
					}
				}
			case "message":
				msgCount++
				if msg := mapVal(m, "message"); msg != nil {
					if mdl := strVal(msg, "model"); mdl != "" && model == "" {
						if prov := strVal(msg, "provider"); prov != "" {
							model = prov + "/" + mdl
						} else {
							model = mdl
						}
					}
					if title == "" && strVal(msg, "role") == "user" {
						title = extractTextPreview(msg["content"], 60)
					}
				}
			}
		}
		if sid != "" && (msgCount > 0 || title != "") {
			out = append(out, SavedSession{
				AgentID:      "pi",
				SessionID:    sid,
				SessionFile:  fe.path,
				TargetID:     "local",
				Cwd:          cwd,
				Title:        title,
				Model:        model,
				MessageCount: msgCount,
				UpdatedAt:    fe.mod,
				Source:       "pi",
			})
		}
	}
	return out
}

func scanCodexSessions(root string, maxFiles int) []SavedSession {
	var out []SavedSession
	for _, fe := range newestJSONLFiles(root, maxFiles) {
		sid := strings.TrimSuffix(filepath.Base(fe.path), filepath.Ext(fe.path))
		var cwd, title, model string
		msgCount := 0
		for _, ln := range readHeadLines(fe.path, 60) {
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
					if mdl := strVal(p, "model"); mdl != "" {
						model = mdl
					}
				}
			case "event_msg", "response_item":
				if p := mapVal(m, "payload"); p != nil {
					ptyp := strVal(p, "type")
					role := strVal(p, "role")
					if ptyp == "user_message" || ptyp == "agent_message" || role == "user" || role == "assistant" {
						msgCount++
					}
					if title == "" && (ptyp == "user_message" || role == "user") {
						if txt := strVal(p, "message", "text"); txt != "" {
							title = extractTextPreview(txt, 60)
						} else {
							title = extractTextPreview(p["content"], 60)
						}
					}
				}
			}
		}
		if sid != "" && (msgCount > 0 || title != "") {
			out = append(out, SavedSession{
				AgentID:      "codex",
				SessionID:    sid,
				SessionFile:  fe.path,
				TargetID:     "local",
				Cwd:          cwd,
				Title:        title,
				Model:        model,
				MessageCount: msgCount,
				UpdatedAt:    fe.mod,
				Source:       "codex",
			})
		}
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

// LoadLocalHistoryEntries parses a local Claude or Codex JSONL session file
// into timeline Entries so resumed sessions immediately display prior turns.
func LoadLocalHistoryEntries(agentID, sessionToken, cwd string) []Entry {
	home, _ := os.UserHomeDir()
	return loadLocalHistoryWithHome(agentID, sessionToken, cwd, home)
}

func loadLocalHistoryWithHome(agentID, sessionToken, cwd, home string) []Entry {
	if home == "" {
		return nil
	}
	var root string
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "claude":
		root = filepath.Join(home, ".claude", "projects")
	case "codex":
		root = filepath.Join(home, ".codex", "sessions")
	default:
		return nil
	}
	var sessions []SavedSession
	if strings.EqualFold(agentID, "claude") {
		sessions = scanClaudeSessions(root, 40)
	} else {
		sessions = scanCodexSessions(root, 40)
	}
	var filePath string
	tok := strings.TrimSpace(sessionToken)
	for _, s := range sessions {
		if tok != "" && (s.SessionID == tok || strings.EqualFold(s.SessionFile, tok)) {
			filePath = s.SessionFile
			break
		}
	}
	if filePath == "" && tok == "" && len(sessions) > 0 {
		normCwd := normSessPath(cwd)
		for _, s := range sessions {
			if normCwd == "" || normSessPath(s.Cwd) == normCwd {
				filePath = s.SessionFile
				break
			}
		}
		if filePath == "" {
			filePath = sessions[0].SessionFile
		}
	}
	if filePath == "" {
		return nil
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var out []Entry
	seq := 0
	nextID := func(prefix string) string {
		seq++
		return fmt.Sprintf("%s-%d", prefix, seq)
	}
	for sc.Scan() {
		ln := strings.TrimSpace(sc.Text())
		if ln == "" || ln[0] != '{' {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(ln), &m) != nil {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(agentID)) {
		case "claude":
			typ := strVal(m, "type")
			msg := mapVal(m, "message")
			if msg == nil {
				continue
			}
			switch typ {
			case "user":
				if txt := extractAllText(msg["content"]); txt != "" {
					out = append(out, Entry{ID: nextID("hist-u"), Kind: EntryUser, Text: txt})
				}
			case "assistant":
				if s, ok := msg["content"].(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, Entry{ID: nextID("hist-a"), Kind: EntryAssistant, Text: s})
					continue
				}
				var txtBuf strings.Builder
				for _, blk := range sliceVal(msg, "content") {
					bm, ok := blk.(map[string]any)
					if !ok {
						continue
					}
					switch strVal(bm, "type") {
					case "text":
						txtBuf.WriteString(strVal(bm, "text"))
					case "thinking":
						if th := strVal(bm, "thinking", "text"); th != "" {
							out = append(out, Entry{ID: nextID("hist-th"), Kind: EntryThought, Text: th})
						}
					case "tool_use":
						out = append(out, Entry{
							ID:         strVal(bm, "id"),
							Kind:       EntryToolCall,
							ToolName:   strVal(bm, "name"),
							ToolStatus: "completed",
							ToolDetail: extractTextPreview(bm["input"], 160),
						})
					}
				}
				if t := strings.TrimSpace(txtBuf.String()); t != "" {
					out = append(out, Entry{ID: nextID("hist-a"), Kind: EntryAssistant, Text: t})
				}
			}
		case "codex":
			p := mapVal(m, "payload")
			if p == nil {
				continue
			}
			ptyp := strVal(p, "type")
			role := strVal(p, "role")
			switch {
			case ptyp == "user_message" || role == "user":
				txt := strVal(p, "message", "text")
				if txt == "" {
					txt = extractAllText(p["content"])
				}
				if txt != "" {
					out = append(out, Entry{ID: nextID("hist-u"), Kind: EntryUser, Text: txt})
				}
			case ptyp == "agent_message" || role == "assistant":
				txt := strVal(p, "message", "text")
				if txt == "" {
					txt = extractAllText(p["content"])
				}
				if txt != "" {
					out = append(out, Entry{ID: nextID("hist-a"), Kind: EntryAssistant, Text: txt})
				}
			}
		}
	}
	return out
}

func extractAllText(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case []any:
		var b strings.Builder
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				if t := strVal(m, "text"); t != "" {
					if b.Len() > 0 {
						b.WriteByte('\n')
					}
					b.WriteString(t)
				}
			}
		}
		return strings.TrimSpace(b.String())
	}
	return ""
}
