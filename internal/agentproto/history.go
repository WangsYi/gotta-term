package agentproto

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gotta/internal/agentcli"
	"gotta/internal/config"
)

// SavedSession describes one resumable local or recorded coding-agent session.
type SavedSession struct {
	AgentID         string    `json:"agent_id"`
	SessionID       string    `json:"session_id"`
	ParentSessionID string    `json:"parent_session_id,omitempty"`
	SessionFile     string    `json:"session_file,omitempty"`
	TargetID        string    `json:"target_id"`
	Cwd             string    `json:"cwd"`
	Title           string    `json:"title,omitempty"`
	Model           string    `json:"model,omitempty"`
	MessageCount    int       `json:"message_count,omitempty"`
	InputTokens     int       `json:"input_tokens,omitempty"`
	OutputTokens    int       `json:"output_tokens,omitempty"`
	CacheReadTokens int       `json:"cache_read_tokens,omitempty"`
	CostUSD         float64   `json:"cost_usd,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
	Source          string    `json:"source,omitempty"` // "gotta" | "claude" | "pi" | "codex"
}

// ResumeToken returns the identifier/path that should be passed as ResumeSessionID.
func (s SavedSession) ResumeToken() string {
	if pre, ok := agentcli.FindPreset(s.AgentID); ok && pre.ResumeByFile && strings.TrimSpace(s.SessionFile) != "" {
		return s.SessionFile
	}
	return s.SessionID
}

// HistoryStore records and discovers resumable coding-agent sessions across Gotta
// and native agent session directories (~/.claude, ~/.pi, ~/.codex).
type HistoryStore struct {
	mu           sync.Mutex
	path         string
	sessions     []SavedSession
	scanCache    map[string]*historyScanEntry
	statCache    map[string]cachedFileStat
	onScanUpdate []func()
}

type historyScanEntry struct {
	sessions   []SavedSession
	fetchedAt  time.Time
	refreshing bool
}

type cachedFileStat struct {
	exists    bool
	checkedAt time.Time
}

type cachedFileScan struct {
	modUnixNano int64
	size        int64
	valid       bool
	sess        SavedSession
}

var (
	scanFileCacheMu sync.Mutex
	scanFileCache   = map[string]cachedFileScan{}
)

const (
	historyScanTTL    = 10 * time.Second
	historyStatTTL    = 5 * time.Second
	maxScanCacheItems = 512
)

func lookupCachedFileScan(agentID string, fe fileEntry) (SavedSession, bool, bool) {
	key := agentID + "|" + fe.path
	modNano := fe.mod.UnixNano()
	scanFileCacheMu.Lock()
	ent, ok := scanFileCache[key]
	scanFileCacheMu.Unlock()
	if !ok || ent.modUnixNano != modNano || ent.size != fe.size {
		return SavedSession{}, false, false
	}
	return ent.sess, ent.valid, true
}

func storeCachedFileScan(agentID string, fe fileEntry, sess SavedSession, valid bool) {
	key := agentID + "|" + fe.path
	scanFileCacheMu.Lock()
	if len(scanFileCache) >= maxScanCacheItems {
		clear(scanFileCache)
	}
	scanFileCache[key] = cachedFileScan{
		modUnixNano: fe.mod.UnixNano(),
		size:        fe.size,
		valid:       valid,
		sess:        sess,
	}
	scanFileCacheMu.Unlock()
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
			if rec.InputTokens < h.sessions[i].InputTokens {
				rec.InputTokens = h.sessions[i].InputTokens
			}
			if rec.OutputTokens < h.sessions[i].OutputTokens {
				rec.OutputTokens = h.sessions[i].OutputTokens
			}
			if rec.CacheReadTokens < h.sessions[i].CacheReadTokens {
				rec.CacheReadTokens = h.sessions[i].CacheReadTokens
			}
			if rec.CostUSD < h.sessions[i].CostUSD {
				rec.CostUSD = h.sessions[i].CostUSD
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
	for _, ent := range h.scanCache {
		if ent != nil {
			ent.fetchedAt = time.Time{}
		}
	}
	clear(h.statCache)
	h.saveLocked()
}

// OnScanUpdate registers a callback invoked on a background goroutine when an
// asynchronous local session scan finishes and updates the cache.
func (h *HistoryStore) OnScanUpdate(fn func()) {
	if h == nil || fn == nil {
		return
	}
	h.mu.Lock()
	h.onScanUpdate = append(h.onScanUpdate, fn)
	h.mu.Unlock()
}

// WarmLocalAsync triggers a non-blocking background refresh of the local
// session directory scan cache for agentID when stale or cold.
func (h *HistoryStore) WarmLocalAsync(agentID string) {
	if h == nil || testing.Testing() {
		return
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return
	}
	_ = h.cachedLocalScanned(agentID, home)
}

func (h *HistoryStore) fileExistsCached(path string, useCache bool) bool {
	if !useCache || h == nil {
		_, err := os.Stat(path)
		return err == nil
	}
	now := time.Now()
	h.mu.Lock()
	if ent, ok := h.statCache[path]; ok && now.Sub(ent.checkedAt) < historyStatTTL {
		h.mu.Unlock()
		return ent.exists
	}
	h.mu.Unlock()

	_, err := os.Stat(path)
	exists := err == nil

	h.mu.Lock()
	if h.statCache == nil {
		h.statCache = map[string]cachedFileStat{}
	}
	if len(h.statCache) >= maxScanCacheItems {
		clear(h.statCache)
	}
	h.statCache[path] = cachedFileStat{exists: exists, checkedAt: now}
	h.mu.Unlock()
	return exists
}

func (h *HistoryStore) cachedLocalScanned(agentID, home string) []SavedSession {
	if h == nil || home == "" {
		return nil
	}
	key := strings.ToLower(strings.TrimSpace(agentID)) + "|" + home
	now := time.Now()
	h.mu.Lock()
	if h.scanCache == nil {
		h.scanCache = map[string]*historyScanEntry{}
	}
	ent := h.scanCache[key]
	if ent == nil {
		ent = &historyScanEntry{}
		h.scanCache[key] = ent
	}
	cached := ent.sessions
	fresh := !ent.fetchedAt.IsZero() && now.Sub(ent.fetchedAt) < historyScanTTL
	needRefresh := !fresh && !ent.refreshing
	if needRefresh {
		ent.refreshing = true
	}
	h.mu.Unlock()

	if needRefresh {
		go func() {
			scanned := runSessionScanners(agentID, home)
			h.mu.Lock()
			if cur := h.scanCache[key]; cur != nil {
				cur.sessions = scanned
				cur.fetchedAt = time.Now()
				cur.refreshing = false
			}
			cbs := append([]func(){}, h.onScanUpdate...)
			h.mu.Unlock()
			for _, fn := range cbs {
				if fn != nil {
					fn()
				}
			}
		}()
	}
	return cached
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
	if testing.Testing() {
		return h.listWithHomeOpts(agentID, targetID, cwd, home, excludeSessionID, onlyCwd, limit)
	}
	return h.listWithHomeCached(agentID, targetID, cwd, home, excludeSessionID, onlyCwd, limit)
}

func (h *HistoryStore) listWithHome(agentID, targetID, cwd, home string, limit int) []SavedSession {
	return h.listWithHomeOpts(agentID, targetID, cwd, home, "", false, limit)
}

func (h *HistoryStore) listWithHomeOpts(agentID, targetID, cwd, home, excludeSessionID string, onlyCwd bool, limit int) []SavedSession {
	return h.listWithHomeImpl(agentID, targetID, cwd, home, excludeSessionID, onlyCwd, limit, false)
}

func (h *HistoryStore) listWithHomeCached(agentID, targetID, cwd, home, excludeSessionID string, onlyCwd bool, limit int) []SavedSession {
	return h.listWithHomeImpl(agentID, targetID, cwd, home, excludeSessionID, onlyCwd, limit, true)
}

func (h *HistoryStore) listWithHomeImpl(agentID, targetID, cwd, home, excludeSessionID string, onlyCwd bool, limit int, useCache bool) []SavedSession {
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
		if pre, ok := agentcli.FindPreset(s.AgentID); ok && pre.ResumeByFile && (targetID == "" || targetID == "local") {
			if strings.TrimSpace(s.SessionFile) == "" {
				return
			}
			if !h.fileExistsCached(s.SessionFile, useCache) {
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
			if s.InputTokens > cur.InputTokens {
				cur.InputTokens = s.InputTokens
			}
			if s.OutputTokens > cur.OutputTokens {
				cur.OutputTokens = s.OutputTokens
			}
			if s.CacheReadTokens > cur.CacheReadTokens {
				cur.CacheReadTokens = s.CacheReadTokens
			}
			if s.CostUSD > cur.CostUSD {
				cur.CostUSD = s.CostUSD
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
		saved := append([]SavedSession(nil), h.sessions...)
		h.mu.Unlock()
		for _, s := range saved {
			add(s)
		}
	}

	if home != "" && (targetID == "" || targetID == "local") {
		var scanned []SavedSession
		if useCache {
			scanned = h.cachedLocalScanned(agentID, home)
		} else {
			scanned = runSessionScanners(agentID, home)
		}
		for _, s := range scanned {
			add(s)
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
	s := strings.ReplaceAll(strings.TrimSpace(p), `\`, `/`)
	s = strings.TrimPrefix(s, `//?/`)
	return strings.TrimRight(strings.ToLower(s), "/")
}

type fileEntry struct {
	path string
	mod  time.Time
	size int64
}

func newestJSONLFiles(root string, maxFiles int) []fileEntry {
	var files []fileEntry
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil
		}
		if !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
			if info, err := d.Info(); err == nil {
				files = append(files, fileEntry{path: p, mod: info.ModTime(), size: info.Size()})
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

func readTailLines(path string, maxLines int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return nil
	}
	const maxTailBytes = 32 * 1024
	offset := int64(0)
	if info.Size() > maxTailBytes {
		offset = info.Size() - maxTailBytes
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil
		}
	}
	buf, err := io.ReadAll(f)
	if err != nil || len(buf) == 0 {
		return nil
	}
	raw := string(buf)
	if offset > 0 {
		if nl := strings.IndexByte(raw, '\n'); nl >= 0 {
			raw = raw[nl+1:]
		}
	}
	parts := strings.Split(raw, "\n")
	var lines []string
	for i := len(parts) - 1; i >= 0 && len(lines) < maxLines; i-- {
		if t := strings.TrimSpace(parts[i]); t != "" {
			lines = append(lines, t)
		}
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return lines
}

func loadCodexSessionIndex(codexRoot string) map[string]string {
	if strings.TrimSpace(codexRoot) == "" {
		return nil
	}
	p := filepath.Join(codexRoot, "session_index.jsonl")
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 16*1024), 256*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		id := strVal(m, "id", "thread_id", "threadId")
		name := SanitizeSessionTitle(strVal(m, "thread_name", "name", "title"), 64)
		if id != "" && name != "" {
			out[id] = name
		}
	}
	return out
}

func lookupCodexSessionIndexTitle(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	idx := loadCodexSessionIndex(filepath.Join(home, ".codex"))
	return idx[sid]
}

func scanClaudeSessions(root string, maxFiles int) []SavedSession {
	var out []SavedSession
	for _, fe := range newestJSONLFiles(root, maxFiles) {
		if cached, valid, hit := lookupCachedFileScan("claude", fe); hit {
			if valid {
				out = append(out, cached)
			}
			continue
		}
		sid := strings.TrimSuffix(filepath.Base(fe.path), filepath.Ext(fe.path))
		var cwd, title, customTitle, summaryTitle, model string
		msgCount := 0
		parseLine := func(ln string, countMsg bool) {
			var m map[string]any
			if json.Unmarshal([]byte(ln), &m) != nil {
				return
			}
			if s := strVal(m, "sessionId"); s != "" {
				sid = s
			}
			if c := strVal(m, "cwd"); c != "" && cwd == "" {
				cwd = c
			}
			typ := strVal(m, "type")
			switch typ {
			case "custom-title":
				if t := SanitizeSessionTitle(strVal(m, "customTitle", "title"), 64); t != "" {
					customTitle = t
				}
			case "summary":
				if t := SanitizeSessionTitle(strVal(m, "summary", "title"), 64); t != "" {
					summaryTitle = t
				}
			case "user", "assistant":
				if countMsg {
					msgCount++
				}
				if typ == "assistant" && model == "" {
					if msg := mapVal(m, "message"); msg != nil {
						model = strVal(msg, "model")
					}
				}
				if typ == "user" && title == "" {
					if msg := mapVal(m, "message"); msg != nil {
						title = SanitizeSessionTitle(extractTextPreview(msg["content"], 160), 64)
					}
				}
			}
		}
		for _, ln := range readHeadLines(fe.path, 60) {
			parseLine(ln, true)
		}
		for _, ln := range readTailLines(fe.path, 40) {
			parseLine(ln, false)
		}
		if customTitle != "" {
			title = customTitle
		} else if summaryTitle != "" {
			title = summaryTitle
		}
		if sid != "" && (msgCount > 0 || title != "") {
			ss := SavedSession{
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
			}
			storeCachedFileScan("claude", fe, ss, true)
			out = append(out, ss)
		} else {
			storeCachedFileScan("claude", fe, SavedSession{}, false)
		}
	}
	return out
}

func scanPiSessions(root string, maxFiles int) []SavedSession {
	var out []SavedSession
	for _, fe := range newestJSONLFiles(root, maxFiles) {
		if cached, valid, hit := lookupCachedFileScan("pi", fe); hit {
			if valid {
				out = append(out, cached)
			}
			continue
		}
		sid := strings.TrimSuffix(filepath.Base(fe.path), filepath.Ext(fe.path))
		var cwd, title, infoName, model string
		msgCount := 0
		parseLine := func(ln string, countMsg bool) {
			var m map[string]any
			if json.Unmarshal([]byte(ln), &m) != nil {
				return
			}
			switch strVal(m, "type") {
			case "session":
				if s := strVal(m, "id"); s != "" {
					sid = s
				}
				if c := strVal(m, "cwd"); c != "" {
					cwd = c
				}
			case "session_info":
				if nm := SanitizeSessionTitle(strVal(m, "name", "title"), 64); nm != "" {
					infoName = nm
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
				if countMsg {
					msgCount++
				}
				if msg := mapVal(m, "message"); msg != nil {
					if mdl := strVal(msg, "model"); mdl != "" && model == "" {
						if prov := strVal(msg, "provider"); prov != "" {
							model = prov + "/" + mdl
						} else {
							model = mdl
						}
					}
					if title == "" && strVal(msg, "role") == "user" {
						title = SanitizeSessionTitle(extractTextPreview(msg["content"], 160), 64)
					}
				}
			}
		}
		for _, ln := range readHeadLines(fe.path, 80) {
			parseLine(ln, true)
		}
		for _, ln := range readTailLines(fe.path, 40) {
			parseLine(ln, false)
		}
		if infoName != "" {
			title = infoName
		}
		if sid != "" && (msgCount > 0 || title != "") {
			ss := SavedSession{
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
			}
			storeCachedFileScan("pi", fe, ss, true)
			out = append(out, ss)
		} else {
			storeCachedFileScan("pi", fe, SavedSession{}, false)
		}
	}
	return out
}

func scanCodexSessions(root string, maxFiles int) []SavedSession {
	index := loadCodexSessionIndex(filepath.Dir(root))
	var out []SavedSession
	for _, fe := range newestJSONLFiles(root, maxFiles) {
		if cached, valid, hit := lookupCachedFileScan("codex", fe); hit {
			if valid {
				if idxTitle := index[cached.SessionID]; idxTitle != "" {
					cached.Title = idxTitle
				}
				out = append(out, cached)
			}
			continue
		}
		sid := strings.TrimSuffix(filepath.Base(fe.path), filepath.Ext(fe.path))
		var cwd, title, fallbackTitle, model string
		msgCount := 0
		for _, ln := range readHeadLines(fe.path, 100) {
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
			case "event_msg":
				if p := mapVal(m, "payload"); p != nil {
					ptyp := strVal(p, "type")
					if ptyp == "user_message" || ptyp == "agent_message" {
						msgCount++
					}
					if title == "" && ptyp == "user_message" {
						if txt := strVal(p, "message", "text"); txt != "" {
							title = SanitizeSessionTitle(txt, 64)
						} else {
							title = SanitizeSessionTitle(extractTextPreview(p["content"], 160), 64)
						}
					}
					if title == "" && ptyp == "item_completed" {
						if it := mapVal(p, "item"); it != nil && strings.EqualFold(strVal(it, "type"), "UserMessage") {
							msgCount++
							if txt := extractTextPreview(it["content"], 160); txt != "" {
								title = SanitizeSessionTitle(txt, 64)
							}
						}
					}
				}
			case "response_item":
				if p := mapVal(m, "payload"); p != nil {
					role := strVal(p, "role")
					if role == "user" || role == "assistant" {
						msgCount++
					}
					if fallbackTitle == "" && role == "user" {
						if txt := strVal(p, "message", "text"); txt != "" {
							fallbackTitle = SanitizeSessionTitle(txt, 64)
						} else {
							fallbackTitle = SanitizeSessionTitle(extractTextPreview(p["content"], 160), 64)
						}
					}
				}
			}
		}
		if title == "" {
			title = fallbackTitle
		}
		if sid != "" && (msgCount > 0 || title != "" || index[sid] != "") {
			ss := SavedSession{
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
			}
			storeCachedFileScan("codex", fe, ss, true)
			if idxTitle := index[sid]; idxTitle != "" {
				ss.Title = idxTitle
			}
			out = append(out, ss)
		} else {
			storeCachedFileScan("codex", fe, SavedSession{}, false)
		}
	}
	return out
}

func parseFlexibleTime(v any) time.Time {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return time.Time{}
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if t, err := time.Parse(layout, s); err == nil {
				return t
			}
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			if n > 1e12 {
				return time.UnixMilli(n)
			}
			if n > 1e9 {
				return time.Unix(n, 0)
			}
		}
	case float64:
		n := int64(x)
		if n > 1e12 {
			return time.UnixMilli(n)
		}
		if n > 1e9 {
			return time.Unix(n, 0)
		}
	case json.Number:
		if n, err := x.Int64(); err == nil {
			if n > 1e12 {
				return time.UnixMilli(n)
			}
			if n > 1e9 {
				return time.Unix(n, 0)
			}
		}
	}
	return time.Time{}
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
		sessions = scanClaudeSessions(root, 100)
	} else {
		sessions = scanCodexSessions(root, 200)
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
			ts := parseEntryTimestamp(m["timestamp"])
			if ts.IsZero() {
				ts = parseEntryTimestamp(msg["timestamp"])
			}
			switch typ {
			case "user":
				if txt := extractAllText(msg["content"]); txt != "" {
					out = append(out, Entry{ID: nextID("hist-u"), Kind: EntryUser, Timestamp: ts, Text: txt})
				}
			case "assistant":
				if s, ok := msg["content"].(string); ok && strings.TrimSpace(s) != "" {
					out = append(out, Entry{ID: nextID("hist-a"), Kind: EntryAssistant, Timestamp: ts, Text: s})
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
							out = append(out, Entry{ID: nextID("hist-th"), Kind: EntryThought, Timestamp: ts, Text: th})
						}
					case "tool_use":
						out = append(out, Entry{
							ID:         strVal(bm, "id"),
							Kind:       EntryToolCall,
							Timestamp:  ts,
							ToolName:   strVal(bm, "name"),
							ToolStatus: "completed",
							ToolDetail: extractTextPreview(bm["input"], 160),
						})
					}
				}
				if t := strings.TrimSpace(txtBuf.String()); t != "" {
					out = append(out, Entry{ID: nextID("hist-a"), Kind: EntryAssistant, Timestamp: ts, Text: t})
				}
			}
		case "codex":
			p := mapVal(m, "payload")
			if p == nil {
				continue
			}
			ts := parseEntryTimestamp(m["timestamp"])
			if ts.IsZero() {
				ts = parseEntryTimestamp(p["timestamp"])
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
					out = append(out, Entry{ID: nextID("hist-u"), Kind: EntryUser, Timestamp: ts, Text: txt})
				}
			case ptyp == "agent_message" || role == "assistant":
				txt := strVal(p, "message", "text")
				if txt == "" {
					txt = extractAllText(p["content"])
				}
				if txt != "" {
					out = append(out, Entry{ID: nextID("hist-a"), Kind: EntryAssistant, Timestamp: ts, Text: txt})
				}
			}
		}
	}
	return out
}

func parseEntryTimestamp(v any) time.Time {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return time.Time{}
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return epochToTime(n)
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return epochToTime(int64(f))
		}
	case float64:
		return epochToTime(int64(x))
	case int64:
		return epochToTime(x)
	case int:
		return epochToTime(int64(x))
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return epochToTime(n)
		}
		if f, err := x.Float64(); err == nil {
			return epochToTime(int64(f))
		}
	}
	return time.Time{}
}

func epochToTime(n int64) time.Time {
	if n >= 1_000_000_000_000 {
		return time.UnixMilli(n)
	}
	if n >= 1_000_000_000 {
		return time.Unix(n, 0)
	}
	return time.Time{}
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
