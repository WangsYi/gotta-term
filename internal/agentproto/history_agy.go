package agentproto

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func init() {
	RegisterSessionScanner("agy", func(home string) []SavedSession {
		return scanAgySessions(home, 100)
	})
}

const (
	agyHistMaxBytes  = 512 * 1024
	agyHistMaxLines  = 2000
	agyAnnMaxBytes   = 4 * 1024
	agySniffMaxBytes = 8 * 1024
	agyScanHeadLines = 24
	agyScanTailLines = 12
	agyMaxCacheItems = 1024
	agyMaxCandidates = 250
	agyRootCacheTTL  = 3 * time.Second
)

type agyHistMeta struct {
	cwd       string
	title     string
	updatedAt time.Time
}

type agyCachedScan struct {
	modUnixNano int64
	size        int64
	valid       bool
	sess        SavedSession
}

type agyRootFingerprint struct {
	brainExists bool
	brainModNS  int64
	annExists   bool
	annModNS    int64
	histExists  bool
	histModNS   int64
	histSize    int64
}

type agyRootCacheEntry struct {
	fp        agyRootFingerprint
	maxFiles  int
	fetchedAt time.Time
	sessions  []SavedSession
}

var (
	agyPBTitleRe = regexp.MustCompile(`(?m)^\s*title\s*:\s*"((?:[^"\\]|\\.)*)"`)

	agyCacheMu   sync.Mutex
	agyCache     = map[string]agyCachedScan{}
	agyRootCache = map[string]agyRootCacheEntry{}
)

func statAgyRootFingerprint(root string) agyRootFingerprint {
	var fp agyRootFingerprint
	if fi, err := os.Stat(filepath.Join(root, "brain")); err == nil && fi.IsDir() {
		fp.brainExists = true
		fp.brainModNS = fi.ModTime().UnixNano()
	}
	if fi, err := os.Stat(filepath.Join(root, "annotations")); err == nil && fi.IsDir() {
		fp.annExists = true
		fp.annModNS = fi.ModTime().UnixNano()
	}
	if fi, err := os.Stat(filepath.Join(root, "history.jsonl")); err == nil && !fi.IsDir() {
		fp.histExists = true
		fp.histModNS = fi.ModTime().UnixNano()
		fp.histSize = fi.Size()
	}
	return fp
}

func lookupAgyScanCache(fe fileEntry) (SavedSession, bool, bool) {
	modNano := fe.mod.UnixNano()
	agyCacheMu.Lock()
	ent, ok := agyCache[fe.path]
	agyCacheMu.Unlock()
	if !ok || ent.modUnixNano != modNano || ent.size != fe.size {
		return SavedSession{}, false, false
	}
	return ent.sess, ent.valid, true
}

func storeAgyScanCache(fe fileEntry, sess SavedSession, valid bool) {
	agyCacheMu.Lock()
	if len(agyCache) >= agyMaxCacheItems {
		clear(agyCache)
	}
	agyCache[fe.path] = agyCachedScan{
		modUnixNano: fe.mod.UnixNano(),
		size:        fe.size,
		valid:       valid,
		sess:        sess,
	}
	agyCacheMu.Unlock()
}

func agyDataRoots(home string) []string {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".gemini", "antigravity-cli"),
		filepath.Join(home, ".gemini", "antigravity"),
	}
}

func isValidAgyConvID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" || id == "." || id == ".." {
		return false
	}
	return !strings.ContainsAny(id, `/\`)
}

func loadAgyHistoryIndex(root string) map[string]agyHistMeta {
	p := filepath.Join(root, "history.jsonl")
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()

	out := map[string]agyHistMeta{}
	sc := bufio.NewScanner(io.LimitReader(f, agyHistMaxBytes))
	sc.Buffer(make([]byte, 0, 16*1024), 128*1024)
	lines := 0
	for lines < agyHistMaxLines && sc.Scan() {
		lines++
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] != '{' {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		cid := strVal(m, "conversationId", "conversation_id")
		if !isValidAgyConvID(cid) {
			continue
		}
		meta := out[cid]
		if ws := strings.TrimSpace(strVal(m, "workspace", "cwd")); ws != "" {
			meta.cwd = ws
		}
		if ts := parseFlexibleTime(m["timestamp"]); !ts.IsZero() && ts.After(meta.updatedAt) {
			meta.updatedAt = ts
		}
		typ := strings.TrimSpace(strVal(m, "type"))
		if meta.title == "" && !strings.EqualFold(typ, "slash_command") {
			if disp := SanitizeSessionTitle(strVal(m, "display"), 64); disp != "" {
				meta.title = disp
			}
		}
		out[cid] = meta
	}
	return out
}

func loadAgyAnnotations(root string) map[string]string {
	annDir := filepath.Join(root, "annotations")
	entries, err := os.ReadDir(annDir)
	if err != nil || len(entries) == 0 {
		return nil
	}
	out := make(map[string]string, len(entries))
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".pbtxt") {
			continue
		}
		cid := name[:len(name)-len(".pbtxt")]
		if !isValidAgyConvID(cid) {
			continue
		}
		if title := parseAgyAnnotationFile(filepath.Join(annDir, name)); title != "" {
			out[cid] = title
		}
	}
	return out
}

func parseAgyAnnotationFile(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	buf, err := io.ReadAll(io.LimitReader(f, agyAnnMaxBytes))
	if err != nil || len(buf) == 0 {
		return ""
	}
	m := agyPBTitleRe.FindSubmatch(buf)
	if len(m) < 2 {
		return ""
	}
	raw := string(m[1])
	if unq, err := strconv.Unquote(`"` + raw + `"`); err == nil {
		raw = unq
	} else {
		raw = strings.ReplaceAll(raw, `\"`, `"`)
		raw = strings.ReplaceAll(raw, `\\`, `\`)
	}
	return SanitizeSessionTitle(raw, 64)
}

func agyTranscriptHasUserInputPrefix(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, agySniffMaxBytes))
	if err != nil || len(buf) == 0 {
		return false
	}
	return bytes.Contains(buf, []byte(`"USER_INPUT"`))
}

func scanAgySessions(home string, maxFiles int) []SavedSession {
	if maxFiles <= 0 {
		maxFiles = 100
	}
	byID := map[string]SavedSession{}
	for _, root := range agyDataRoots(home) {
		for _, ss := range scanAgyRoot(root, maxFiles) {
			if cur, exists := byID[ss.SessionID]; exists {
				if cur.Title == "" {
					cur.Title = ss.Title
				}
				if cur.Cwd == "" {
					cur.Cwd = ss.Cwd
				}
				if cur.Model == "" {
					cur.Model = ss.Model
				}
				if ss.MessageCount > cur.MessageCount {
					cur.MessageCount = ss.MessageCount
				}
				if ss.UpdatedAt.After(cur.UpdatedAt) {
					cur.UpdatedAt = ss.UpdatedAt
					cur.SessionFile = ss.SessionFile
				}
				byID[ss.SessionID] = cur
				continue
			}
			byID[ss.SessionID] = ss
		}
	}
	out := make([]SavedSession, 0, len(byID))
	for _, ss := range byID {
		out = append(out, ss)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	if len(out) > maxFiles {
		out = out[:maxFiles]
	}
	return out
}

func scanAgyRoot(root string, maxFiles int) []SavedSession {
	fp := statAgyRootFingerprint(root)
	if !fp.brainExists {
		return nil
	}
	now := time.Now()
	agyCacheMu.Lock()
	if ent, ok := agyRootCache[root]; ok && ent.maxFiles >= maxFiles && ent.fp == fp && now.Sub(ent.fetchedAt) < agyRootCacheTTL {
		out := append([]SavedSession(nil), ent.sessions...)
		agyCacheMu.Unlock()
		if len(out) > maxFiles {
			return out[:maxFiles]
		}
		return out
	}
	agyCacheMu.Unlock()

	brainDir := filepath.Join(root, "brain")
	entries, err := os.ReadDir(brainDir)
	if err != nil {
		return nil
	}
	hist := loadAgyHistoryIndex(root)
	anns := loadAgyAnnotations(root)

	type candidate struct {
		convID   string
		fe       fileEntry
		hasHist  bool
		annTitle string
	}
	var cands []candidate
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		cid := ent.Name()
		if !isValidAgyConvID(cid) {
			continue
		}
		trPath := filepath.Join(brainDir, cid, ".system_generated", "logs", "transcript.jsonl")
		fi, err := os.Stat(trPath)
		if err != nil || fi.IsDir() {
			continue
		}
		_, hasHist := hist[cid]
		cands = append(cands, candidate{
			convID:   cid,
			fe:       fileEntry{path: trPath, mod: fi.ModTime(), size: fi.Size()},
			hasHist:  hasHist,
			annTitle: anns[cid],
		})
	}
	sort.Slice(cands, func(i, j int) bool {
		// Prioritize annotated/history-backed sessions so many worker dirs cannot push them out.
		pi := cands[i].annTitle != "" || cands[i].hasHist
		pj := cands[j].annTitle != "" || cands[j].hasHist
		if pi != pj {
			return pi
		}
		return cands[i].fe.mod.After(cands[j].fe.mod)
	})
	if len(cands) > agyMaxCandidates {
		cands = cands[:agyMaxCandidates]
	}

	var out []SavedSession
	for _, cand := range cands {
		if len(out) >= maxFiles {
			break
		}
		hm, hasHist := hist[cand.convID]
		annTitle := cand.annTitle

		if cached, valid, hit := lookupAgyScanCache(cand.fe); hit {
			if valid {
				applyAgyMeta(&cached, annTitle, hm, hasHist)
				out = append(out, cached)
				continue
			}
			// If a file was previously skipped as an internal worker (no USER_INPUT)
			// but now has an annotation or history record, re-include it.
			if annTitle == "" && !hasHist {
				continue
			}
		}

		// Fast path: skip internal swarm worker/subagent transcripts without parsing
		// full JSONL head+tail when neither annotations nor history mention them.
		if annTitle == "" && !hasHist && !agyTranscriptHasUserInputPrefix(cand.fe.path) {
			storeAgyScanCache(cand.fe, SavedSession{}, false)
			continue
		}

		hasUserInput := false
		var title, model string
		var latestTS time.Time
		msgCount := 0

		parseLine := func(ln string, countMsg bool) {
			if ln == "" || ln[0] != '{' {
				return
			}
			var m map[string]any
			if json.Unmarshal([]byte(ln), &m) != nil {
				return
			}
			if ts := parseFlexibleTime(m["created_at"]); !ts.IsZero() && ts.After(latestTS) {
				latestTS = ts
			}
			switch strings.ToUpper(strVal(m, "type")) {
			case "USER_INPUT":
				hasUserInput = true
				if countMsg {
					msgCount++
				}
				if title == "" {
					clean := cleanAgyUserRequest(strVal(m, "content"))
					if t := SanitizeSessionTitle(clean, 64); t != "" {
						title = t
					}
				}
			case "PLANNER_RESPONSE":
				if countMsg {
					msgCount++
				}
				if model == "" {
					model = strings.TrimSpace(strVal(m, "model"))
				}
			}
		}

		for _, ln := range readHeadLines(cand.fe.path, agyScanHeadLines) {
			parseLine(ln, true)
		}
		if hasUserInput || annTitle != "" || hasHist {
			for _, ln := range readTailLines(cand.fe.path, agyScanTailLines) {
				parseLine(ln, false)
			}
		}

		if !hasUserInput && annTitle == "" && !hasHist {
			storeAgyScanCache(cand.fe, SavedSession{}, false)
			continue
		}
		updatedAt := cand.fe.mod
		if latestTS.After(updatedAt) {
			updatedAt = latestTS
		}
		ss := SavedSession{
			AgentID:      "agy",
			SessionID:    cand.convID,
			SessionFile:  cand.fe.path,
			TargetID:     "local",
			Title:        title,
			Model:        model,
			MessageCount: msgCount,
			UpdatedAt:    updatedAt,
			Source:       "agy",
		}
		storeAgyScanCache(cand.fe, ss, hasUserInput)
		applyAgyMeta(&ss, annTitle, hm, hasHist)
		if ss.MessageCount == 0 && ss.Title == "" {
			continue
		}
		out = append(out, ss)
	}
	agyCacheMu.Lock()
	if len(agyRootCache) >= 64 {
		clear(agyRootCache)
	}
	agyRootCache[root] = agyRootCacheEntry{
		fp:        fp,
		maxFiles:  maxFiles,
		fetchedAt: time.Now(),
		sessions:  append([]SavedSession(nil), out...),
	}
	agyCacheMu.Unlock()
	return out
}

func applyAgyMeta(ss *SavedSession, annTitle string, hm agyHistMeta, hasHist bool) {
	if annTitle != "" {
		ss.Title = annTitle
	} else if ss.Title == "" && hasHist && hm.title != "" {
		ss.Title = hm.title
	}
	if hasHist {
		if hm.cwd != "" {
			ss.Cwd = hm.cwd
		}
		if hm.updatedAt.After(ss.UpdatedAt) {
			ss.UpdatedAt = hm.updatedAt
		}
	}
}
