package agentproto

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const (
	ompMaxScanFiles = 80
	ompHeadLines    = 80
	ompTailLines    = 40
)

func init() {
	RegisterSessionScanner("omp", func(home string) []SavedSession {
		return scanOmpSessions(filepath.Join(home, ".omp", "agent", "sessions"), ompMaxScanFiles)
	})
}

// scanOmpSessions discovers resumable Oh My Pi (omp) JSONL sessions under root
// using bounded head/tail reads and the shared per-file scan cache.
//
// omp stores sessions under ~/.omp/agent/sessions/--<encoded-cwd>--/*.jsonl,
// starting with an optional fixed-width padded {"type":"title",...} header
// followed by a v3 {"type":"session","id":...,"cwd":...} record and
// Pi-compatible session_info, model_change, and message entries.
func scanOmpSessions(root string, maxFiles int) []SavedSession {
	if strings.TrimSpace(root) == "" || maxFiles <= 0 {
		return nil
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil
	}
	var out []SavedSession
	for _, fe := range newestJSONLFiles(root, maxFiles) {
		if cached, valid, hit := lookupCachedFileScan("omp", fe); hit {
			if valid {
				out = append(out, cached)
			}
			continue
		}
		sid := strings.TrimSuffix(filepath.Base(fe.path), filepath.Ext(fe.path))
		var cwd, title, headerTitle, infoName, model string
		msgCount := 0
		parseLine := func(ln string, countMsg bool) {
			if len(ln) == 0 || ln[0] != '{' {
				return
			}
			var m map[string]any
			if json.Unmarshal([]byte(ln), &m) != nil {
				return
			}
			switch strVal(m, "type") {
			case "title":
				if t := SanitizeSessionTitle(strVal(m, "title", "name"), 64); t != "" {
					headerTitle = t
				}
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
		for _, ln := range readHeadLines(fe.path, ompHeadLines) {
			parseLine(ln, true)
		}
		for _, ln := range readTailLines(fe.path, ompTailLines) {
			parseLine(ln, false)
		}
		switch {
		case headerTitle != "":
			title = headerTitle
		case infoName != "":
			title = infoName
		}
		if sid != "" && (msgCount > 0 || title != "") {
			ss := SavedSession{
				AgentID:      "omp",
				SessionID:    sid,
				SessionFile:  fe.path,
				TargetID:     "local",
				Cwd:          cwd,
				Title:        title,
				Model:        model,
				MessageCount: msgCount,
				UpdatedAt:    fe.mod,
				Source:       "omp",
			}
			storeCachedFileScan("omp", fe, ss, true)
			out = append(out, ss)
		} else {
			storeCachedFileScan("omp", fe, SavedSession{}, false)
		}
	}
	return out
}
