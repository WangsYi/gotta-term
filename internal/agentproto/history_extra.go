package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	extraScanMaxFiles    = 100
	extraScanMaxJSONSize = 128 * 1024
	extraScanMaxGeminiB  = 256 * 1024
	extraScanMaxIndexLns = 200
)

func init() {
	RegisterSessionScanner("kimi", func(home string) []SavedSession {
		return scanKimiSessions(home, extraScanMaxFiles)
	})
	RegisterSessionScanner("opencode", func(home string) []SavedSession {
		return scanOpencodeSessions(home, extraScanMaxFiles)
	})
	RegisterSessionScanner("minimax", func(home string) []SavedSession {
		return scanMinimaxSessions(home, extraScanMaxFiles)
	})
	RegisterSessionScanner("gemini", func(home string) []SavedSession {
		return scanGeminiSessions(home, extraScanMaxFiles)
	})
}

func readBoundedFile(path string, maxBytes int64) ([]byte, os.FileInfo, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() || info.Size() == 0 {
		return nil, nil, false
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil || len(b) == 0 {
		return nil, nil, false
	}
	return b, info, true
}

func querySQLiteJSON(dbPath, sql string) ([]map[string]any, bool) {
	if _, err := os.Stat(dbPath); err != nil {
		return nil, false
	}
	sqliteBin, err := exec.LookPath("sqlite3")
	if err != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	uri := "file:" + filepath.ToSlash(dbPath) + "?mode=ro"
	cmd := exec.CommandContext(ctx, sqliteBin, "-readonly", "-json", uri, sql)
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil, false
	}
	var rows []map[string]any
	if json.Unmarshal(out, &rows) != nil {
		return nil, false
	}
	return rows, true
}

func sortAndCapSessions(out []SavedSession, limit int) []SavedSession {
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// --- Kimi Code (~/.kimi-code/session_index.jsonl + sessions/*/*/state.json) ---

func scanKimiSessions(home string, maxFiles int) []SavedSession {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	if maxFiles <= 0 {
		maxFiles = extraScanMaxFiles
	}
	kimiRoot := filepath.Join(home, ".kimi-code")
	seen := map[string]bool{}
	var out []SavedSession

	parseState := func(statePath, fallbackID, fallbackCwd string) {
		raw, info, ok := readBoundedFile(statePath, extraScanMaxJSONSize)
		if !ok {
			return
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			return
		}
		if archived, _ := m["archived"].(bool); archived {
			return
		}
		sid := firstNonEmpty(strVal(m, "id", "sessionId"), fallbackID)
		if sid == "" || seen[sid] {
			return
		}
		cwd := firstNonEmpty(strVal(m, "cwd", "workDir"), fallbackCwd)
		title := SanitizeSessionTitle(firstNonEmpty(strVal(m, "title", "name"), strVal(m, "lastPrompt")), 64)
		msgCount := 0
		if title != "" || strVal(m, "lastPrompt") != "" {
			msgCount = 1
		}
		upd := parseFlexibleTime(m["updatedAt"])
		if upd.IsZero() {
			upd = parseFlexibleTime(m["createdAt"])
		}
		if upd.IsZero() {
			upd = info.ModTime()
		}
		if msgCount == 0 && title == "" {
			return
		}
		seen[sid] = true
		out = append(out, SavedSession{
			AgentID:      "kimi",
			SessionID:    sid,
			SessionFile:  statePath,
			TargetID:     "local",
			Cwd:          cwd,
			Title:        title,
			MessageCount: msgCount,
			UpdatedAt:    upd,
			Source:       "kimi",
		})
	}

	idxPath := filepath.Join(kimiRoot, "session_index.jsonl")
	if f, err := os.Open(idxPath); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		count := 0
		for count < extraScanMaxIndexLns && sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || line[0] != '{' {
				continue
			}
			count++
			var m map[string]any
			if json.Unmarshal([]byte(line), &m) != nil {
				continue
			}
			sid := strVal(m, "sessionId", "id")
			sdir := strVal(m, "sessionDir")
			wdir := strVal(m, "workDir", "cwd")
			if sdir != "" {
				parseState(filepath.Join(filepath.FromSlash(sdir), "state.json"), sid, wdir)
			}
		}
		_ = f.Close()
	}

	// Fallback walk for ~/.kimi-code/sessions/<workspace>/<session>/state.json
	sessRoot := filepath.Join(kimiRoot, "sessions")
	if wsEntries, err := os.ReadDir(sessRoot); err == nil {
		scanned := 0
		for _, ws := range wsEntries {
			if !ws.IsDir() || scanned >= maxFiles {
				continue
			}
			wsDir := filepath.Join(sessRoot, ws.Name())
			sEntries, err := os.ReadDir(wsDir)
			if err != nil {
				continue
			}
			for _, se := range sEntries {
				if !se.IsDir() || scanned >= maxFiles {
					continue
				}
				scanned++
				parseState(filepath.Join(wsDir, se.Name(), "state.json"), se.Name(), "")
			}
		}
	}

	return sortAndCapSessions(out, maxFiles)
}

// --- OpenCode (~/.local/share/opencode/opencode.db + legacy JSON storage) ---

func scanOpencodeSessions(home string, maxFiles int) []SavedSession {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	if maxFiles <= 0 {
		maxFiles = extraScanMaxFiles
	}
	seen := map[string]bool{}
	var out []SavedSession
	add := func(ss SavedSession) {
		if ss.SessionID == "" || seen[ss.SessionID] {
			return
		}
		if ss.MessageCount == 0 && strings.TrimSpace(ss.Title) == "" {
			return
		}
		seen[ss.SessionID] = true
		out = append(out, ss)
	}

	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	if rows, ok := querySQLiteJSON(dbPath,
		`SELECT id, directory, title, model, cost, tokens_input, tokens_output, tokens_cache_read, time_updated FROM session_v2 WHERE time_archived IS NULL ORDER BY time_updated DESC LIMIT 100`); ok {
		for _, ss := range parseOpencodeDBRows(rows, dbPath) {
			add(ss)
		}
	}

	for _, dir := range []string{
		filepath.Join(home, ".local", "share", "opencode", "storage", "session"),
		filepath.Join(home, ".opencode", "sessions"),
	} {
		for _, ss := range scanOpencodeJSONDir(dir, maxFiles) {
			add(ss)
		}
	}

	return sortAndCapSessions(out, maxFiles)
}

func parseOpencodeDBRows(rows []map[string]any, dbPath string) []SavedSession {
	var out []SavedSession
	for _, r := range rows {
		sid := strVal(r, "id")
		if sid == "" {
			continue
		}
		model := parseOpencodeModelField(r["model"])
		upd := parseFlexibleTime(r["time_updated"])
		title := SanitizeSessionTitle(strVal(r, "title"), 64)
		inTok := intVal(r, "tokens_input")
		outTok := intVal(r, "tokens_output")
		cacheRead := intVal(r, "tokens_cache_read")
		msgCount := 0
		if title != "" || inTok > 0 || outTok > 0 {
			msgCount = 1
		}
		out = append(out, SavedSession{
			AgentID:         "opencode",
			SessionID:       sid,
			SessionFile:     dbPath,
			TargetID:        "local",
			Cwd:             strVal(r, "directory"),
			Title:           title,
			Model:           model,
			MessageCount:    msgCount,
			InputTokens:     inTok,
			OutputTokens:    outTok,
			CacheReadTokens: cacheRead,
			CostUSD:         floatVal(r, "cost"),
			UpdatedAt:       upd,
			Source:          "opencode",
		})
	}
	return out
}

func parseOpencodeModelField(v any) string {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if strings.HasPrefix(s, "{") {
			var mm map[string]any
			if json.Unmarshal([]byte(s), &mm) == nil {
				return formatProviderModel(strVal(mm, "providerID", "provider"), strVal(mm, "id", "modelID", "model"))
			}
		}
		return s
	case map[string]any:
		return formatProviderModel(strVal(x, "providerID", "provider"), strVal(x, "id", "modelID", "model"))
	}
	return ""
}

func formatProviderModel(prov, id string) string {
	if id == "" {
		return ""
	}
	if prov != "" && !strings.Contains(id, "/") {
		return prov + "/" + id
	}
	return id
}

func scanOpencodeJSONDir(root string, maxFiles int) []SavedSession {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil
	}
	var files []fileEntry
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil
		}
		if d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			if strings.Count(filepath.ToSlash(rel), "/") > 2 {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".json") {
			if fi, err := d.Info(); err == nil {
				files = append(files, fileEntry{path: p, mod: fi.ModTime(), size: fi.Size()})
			}
		}
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	if len(files) > maxFiles {
		files = files[:maxFiles]
	}
	var out []SavedSession
	for _, fe := range files {
		raw, _, ok := readBoundedFile(fe.path, extraScanMaxJSONSize)
		if !ok {
			continue
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		sid := firstNonEmpty(strVal(m, "id", "sessionId"), strings.TrimSuffix(filepath.Base(fe.path), ".json"))
		title := SanitizeSessionTitle(strVal(m, "title", "name"), 64)
		cwd := strVal(m, "directory", "cwd")
		model := parseOpencodeModelField(m["model"])
		upd := parseFlexibleTime(m["time_updated"])
		if upd.IsZero() {
			if tm := mapVal(m, "time"); tm != nil {
				upd = parseFlexibleTime(tm["updated"])
				if upd.IsZero() {
					upd = parseFlexibleTime(tm["created"])
				}
			}
		}
		if upd.IsZero() {
			upd = fe.mod
		}
		if sid == "" || title == "" {
			continue
		}
		out = append(out, SavedSession{
			AgentID:      "opencode",
			SessionID:    sid,
			SessionFile:  fe.path,
			TargetID:     "local",
			Cwd:          cwd,
			Title:        title,
			Model:        model,
			MessageCount: 1,
			UpdatedAt:    upd,
			Source:       "opencode",
		})
	}
	return out
}

// --- MiniMax Code (~/.minimax/v2/sqlite/runtime-state.sqlite + session dirs) ---

func scanMinimaxSessions(home string, maxFiles int) []SavedSession {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	if maxFiles <= 0 {
		maxFiles = extraScanMaxFiles
	}
	seen := map[string]bool{}
	var out []SavedSession
	add := func(ss SavedSession) {
		if ss.SessionID == "" || seen[ss.SessionID] {
			return
		}
		if ss.MessageCount == 0 && strings.TrimSpace(ss.Title) == "" {
			return
		}
		seen[ss.SessionID] = true
		out = append(out, ss)
	}

	dbPath := filepath.Join(home, ".minimax", "v2", "sqlite", "runtime-state.sqlite")
	if rows, ok := querySQLiteJSON(dbPath,
		`SELECT session_id, parent_session_id, workspace_dir, project_workspace_dir, title, updated_at_ms FROM local_runtime_sessions WHERE archived = 0 AND visibility = 'visible' AND session_kind = 'conversation' ORDER BY updated_at_ms DESC LIMIT 100`); ok {
		for _, ss := range parseMinimaxDBRows(rows, dbPath) {
			add(ss)
		}
	}

	for _, dir := range []string{
		filepath.Join(home, ".minimax", "sessions"),
		filepath.Join(home, ".minimax", "v2", "sessions"),
		filepath.Join(home, ".minimax-code", "sessions"),
	} {
		for _, ss := range scanMinimaxJSONDir(dir, maxFiles) {
			add(ss)
		}
	}

	return sortAndCapSessions(out, maxFiles)
}

func parseMinimaxDBRows(rows []map[string]any, dbPath string) []SavedSession {
	var out []SavedSession
	for _, r := range rows {
		sid := strVal(r, "session_id", "id")
		if sid == "" {
			continue
		}
		title := SanitizeSessionTitle(strVal(r, "title"), 64)
		cwd := firstNonEmpty(strVal(r, "workspace_dir"), strVal(r, "project_workspace_dir"))
		upd := parseFlexibleTime(r["updated_at_ms"])
		msgCount := 0
		if title != "" {
			msgCount = 1
		}
		out = append(out, SavedSession{
			AgentID:         "minimax",
			SessionID:       sid,
			ParentSessionID: strVal(r, "parent_session_id"),
			SessionFile:     dbPath,
			TargetID:        "local",
			Cwd:             cwd,
			Title:           title,
			MessageCount:    msgCount,
			UpdatedAt:       upd,
			Source:          "minimax",
		})
	}
	return out
}

func scanMinimaxJSONDir(root string, maxFiles int) []SavedSession {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil
	}
	var files []fileEntry
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil
		}
		if d.IsDir() {
			if strings.EqualFold(d.Name(), "observability") {
				return filepath.SkipDir
			}
			rel, _ := filepath.Rel(root, p)
			if strings.Count(filepath.ToSlash(rel), "/") > 2 {
				return filepath.SkipDir
			}
			return nil
		}
		low := strings.ToLower(d.Name())
		if strings.HasSuffix(low, ".json") || strings.HasSuffix(low, ".jsonl") {
			if fi, err := d.Info(); err == nil {
				files = append(files, fileEntry{path: p, mod: fi.ModTime(), size: fi.Size()})
			}
		}
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	if len(files) > maxFiles {
		files = files[:maxFiles]
	}
	var out []SavedSession
	for _, fe := range files {
		if strings.HasSuffix(strings.ToLower(fe.path), ".jsonl") {
			sid := strings.TrimSuffix(filepath.Base(fe.path), filepath.Ext(fe.path))
			var cwd, title, model string
			msgCount := 0
			for _, ln := range readHeadLines(fe.path, 40) {
				var m map[string]any
				if json.Unmarshal([]byte(ln), &m) != nil {
					continue
				}
				if s := strVal(m, "session_id", "sessionId", "id"); s != "" {
					sid = s
				}
				if c := strVal(m, "workspace_dir", "cwd"); c != "" && cwd == "" {
					cwd = c
				}
				if mdl := strVal(m, "model"); mdl != "" && model == "" {
					model = mdl
				}
				if t := SanitizeSessionTitle(strVal(m, "title", "summary"), 64); t != "" && title == "" {
					title = t
				}
				if role := strVal(m, "role"); role == "user" || role == "assistant" {
					msgCount++
					if role == "user" && title == "" {
						title = SanitizeSessionTitle(extractTextPreview(m["content"], 160), 64)
					}
				}
			}
			if sid != "" && (msgCount > 0 || title != "") {
				out = append(out, SavedSession{
					AgentID:      "minimax",
					SessionID:    sid,
					SessionFile:  fe.path,
					TargetID:     "local",
					Cwd:          cwd,
					Title:        title,
					Model:        model,
					MessageCount: msgCount,
					UpdatedAt:    fe.mod,
					Source:       "minimax",
				})
			}
			continue
		}
		raw, _, ok := readBoundedFile(fe.path, extraScanMaxJSONSize)
		if !ok {
			continue
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		sid := firstNonEmpty(strVal(m, "session_id", "sessionId", "id"), strings.TrimSuffix(filepath.Base(fe.path), ".json"))
		title := SanitizeSessionTitle(strVal(m, "title", "summary", "name"), 64)
		cwd := firstNonEmpty(strVal(m, "workspace_dir", "project_workspace_dir"), strVal(m, "cwd"))
		upd := parseFlexibleTime(m["updated_at_ms"])
		if upd.IsZero() {
			upd = parseFlexibleTime(m["updatedAt"])
		}
		if upd.IsZero() {
			upd = fe.mod
		}
		if sid == "" || title == "" {
			continue
		}
		out = append(out, SavedSession{
			AgentID:      "minimax",
			SessionID:    sid,
			SessionFile:  fe.path,
			TargetID:     "local",
			Cwd:          cwd,
			Title:        title,
			Model:        strVal(m, "model"),
			MessageCount: 1,
			UpdatedAt:    upd,
			Source:       "minimax",
		})
	}
	return out
}

// --- Gemini CLI (~/.gemini/tmp/<project>/chats/session-*.json[l]) ---

func scanGeminiSessions(home string, maxFiles int) []SavedSession {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	if maxFiles <= 0 {
		maxFiles = extraScanMaxFiles
	}
	var files []fileEntry
	projectRoots := map[string]string{}

	tmpRoot := filepath.Join(home, ".gemini", "tmp")
	if projDirs, err := os.ReadDir(tmpRoot); err == nil {
		for _, pd := range projDirs {
			if !pd.IsDir() {
				continue
			}
			pdir := filepath.Join(tmpRoot, pd.Name())
			if raw, _, ok := readBoundedFile(filepath.Join(pdir, ".project_root"), 4096); ok {
				if root := strings.TrimSpace(string(raw)); root != "" {
					projectRoots[pdir] = root
				}
			}
			chatsDir := filepath.Join(pdir, "chats")
			entries, err := os.ReadDir(chatsDir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				low := strings.ToLower(e.Name())
				if strings.HasSuffix(low, ".json") || strings.HasSuffix(low, ".jsonl") {
					if fi, err := e.Info(); err == nil {
						files = append(files, fileEntry{path: filepath.Join(chatsDir, e.Name()), mod: fi.ModTime(), size: fi.Size()})
					}
				}
			}
		}
	}

	sessRoot := filepath.Join(home, ".gemini", "sessions")
	if entries, err := os.ReadDir(sessRoot); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			low := strings.ToLower(e.Name())
			if strings.HasSuffix(low, ".json") || strings.HasSuffix(low, ".jsonl") {
				if fi, err := e.Info(); err == nil {
					files = append(files, fileEntry{path: filepath.Join(sessRoot, e.Name()), mod: fi.ModTime(), size: fi.Size()})
				}
			}
		}
	}

	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	if len(files) > maxFiles {
		files = files[:maxFiles]
	}

	seen := map[string]bool{}
	var out []SavedSession
	for _, fe := range files {
		pdir := filepath.Dir(filepath.Dir(fe.path))
		fallbackCwd := projectRoots[pdir]
		ss, ok := parseGeminiSessionFile(fe, fallbackCwd)
		if !ok || ss.SessionID == "" || seen[ss.SessionID] {
			continue
		}
		seen[ss.SessionID] = true
		out = append(out, ss)
	}
	return sortAndCapSessions(out, maxFiles)
}

func parseGeminiSessionFile(fe fileEntry, fallbackCwd string) (SavedSession, bool) {
	ext := strings.ToLower(filepath.Ext(fe.path))
	stem := strings.TrimSuffix(filepath.Base(fe.path), filepath.Ext(fe.path))
	if ext == ".jsonl" {
		sid := stem
		var cwd, title, model string
		msgCount := 0
		for _, ln := range readHeadLines(fe.path, 60) {
			var m map[string]any
			if json.Unmarshal([]byte(ln), &m) != nil {
				continue
			}
			if s := strVal(m, "sessionId", "session_id"); s != "" {
				sid = s
			}
			if c := strVal(m, "cwd", "directory"); c != "" && cwd == "" {
				cwd = c
			}
			if mdl := strVal(m, "model"); mdl != "" && model == "" {
				model = mdl
			}
			typ := strings.ToLower(strVal(m, "type", "role"))
			if typ == "user" || typ == "gemini" || typ == "assistant" {
				msgCount++
				if typ == "user" && title == "" {
					title = SanitizeSessionTitle(extractTextPreview(m["content"], 160), 64)
				}
			}
		}
		if cwd == "" {
			cwd = fallbackCwd
		}
		if sid == "" || (msgCount == 0 && title == "") {
			return SavedSession{}, false
		}
		return SavedSession{
			AgentID:      "gemini",
			SessionID:    sid,
			SessionFile:  fe.path,
			TargetID:     "local",
			Cwd:          cwd,
			Title:        title,
			Model:        model,
			MessageCount: msgCount,
			UpdatedAt:    fe.mod,
			Source:       "gemini",
		}, true
	}

	raw, _, ok := readBoundedFile(fe.path, extraScanMaxGeminiB)
	if !ok {
		return SavedSession{}, false
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) == nil {
		sid := firstNonEmpty(strVal(doc, "sessionId", "id"), stem)
		cwd := firstNonEmpty(strVal(doc, "cwd", "directory"), fallbackCwd)
		title := SanitizeSessionTitle(strVal(doc, "summary", "title"), 64)
		var model string
		msgCount := 0
		for _, item := range sliceVal(doc, "messages") {
			mm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			typ := strings.ToLower(strVal(mm, "type", "role"))
			if typ == "user" || typ == "gemini" || typ == "assistant" {
				msgCount++
				if typ == "user" && title == "" {
					title = SanitizeSessionTitle(extractTextPreview(mm["content"], 160), 64)
				}
				if (typ == "gemini" || typ == "assistant") && model == "" {
					model = strVal(mm, "model")
				}
			}
		}
		upd := parseFlexibleTime(doc["lastUpdated"])
		if upd.IsZero() {
			upd = parseFlexibleTime(doc["updatedAt"])
		}
		if upd.IsZero() {
			upd = parseFlexibleTime(doc["startTime"])
		}
		if upd.IsZero() {
			upd = fe.mod
		}
		if sid == "" || (msgCount == 0 && title == "") {
			return SavedSession{}, false
		}
		return SavedSession{
			AgentID:      "gemini",
			SessionID:    sid,
			SessionFile:  fe.path,
			TargetID:     "local",
			Cwd:          cwd,
			Title:        title,
			Model:        model,
			MessageCount: msgCount,
			UpdatedAt:    upd,
			Source:       "gemini",
		}, true
	}

	// File exceeded extraScanMaxGeminiB; stream top-level fields safely without loading full file.
	return parseGeminiLargeSession(fe, fallbackCwd)
}

func parseGeminiLargeSession(fe fileEntry, fallbackCwd string) (SavedSession, bool) {
	f, err := os.Open(fe.path)
	if err != nil {
		return SavedSession{}, false
	}
	defer f.Close()
	dec := json.NewDecoder(io.LimitReader(f, extraScanMaxGeminiB))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return SavedSession{}, false
	}
	sid := strings.TrimSuffix(filepath.Base(fe.path), filepath.Ext(fe.path))
	cwd := fallbackCwd
	var title, model string
	var upd time.Time
	msgCount := 0
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			break
		}
		key, ok := kTok.(string)
		if !ok {
			break
		}
		switch key {
		case "sessionId", "id":
			var s string
			if dec.Decode(&s) == nil && s != "" {
				sid = s
			}
		case "cwd", "directory":
			var s string
			if dec.Decode(&s) == nil && s != "" {
				cwd = s
			}
		case "summary", "title":
			var s string
			if dec.Decode(&s) == nil && s != "" {
				title = SanitizeSessionTitle(s, 64)
			}
		case "lastUpdated", "updatedAt", "startTime":
			var s string
			if dec.Decode(&s) == nil && upd.IsZero() {
				upd = parseFlexibleTime(s)
			}
		case "messages":
			arrTok, err := dec.Token()
			if err != nil || arrTok != json.Delim('[') {
				break
			}
			for dec.More() {
				if msgCount >= 20 {
					var skip json.RawMessage
					if dec.Decode(&skip) != nil {
						break
					}
					continue
				}
				var mm map[string]any
				if dec.Decode(&mm) != nil {
					break
				}
				typ := strings.ToLower(strVal(mm, "type", "role"))
				if typ == "user" || typ == "gemini" || typ == "assistant" {
					msgCount++
					if typ == "user" && title == "" {
						title = SanitizeSessionTitle(extractTextPreview(mm["content"], 160), 64)
					}
					if (typ == "gemini" || typ == "assistant") && model == "" {
						model = strVal(mm, "model")
					}
				}
			}
			if _, err := dec.Token(); err != nil {
				break
			}
		default:
			var skip json.RawMessage
			if dec.Decode(&skip) != nil {
				break
			}
		}
	}
	if upd.IsZero() {
		upd = fe.mod
	}
	if sid == "" || (msgCount == 0 && title == "") {
		return SavedSession{}, false
	}
	return SavedSession{
		AgentID:      "gemini",
		SessionID:    sid,
		SessionFile:  fe.path,
		TargetID:     "local",
		Cwd:          cwd,
		Title:        title,
		Model:        model,
		MessageCount: msgCount,
		UpdatedAt:    upd,
		Source:       "gemini",
	}, true
}
