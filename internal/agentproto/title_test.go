package agentproto

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

func TestSanitizeSessionTitle(t *testing.T) {
	cases := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{"agents_md", "# AGENTS.md instructions for E:\\work\\warp-go\n\n<INSTRUCTIONS>...", 64, ""},
		{"env_context", "<environment_context>\n<cwd>E:\\repo</cwd>", 64, ""},
		{"instructions", "<INSTRUCTIONS>follow rules</INSTRUCTIONS>", 64, ""},
		{"local_cmd", "<local-command-caveat>ignore</local-command-caveat>", 64, ""},
		{"bare_slash", "/clear", 64, ""},
		{"bare_model", "  /model  ", 64, ""},
		{"heading_and_ws", "#  Fix   login\nredirect bug  ", 64, "Fix login redirect bug"},
		{"backticks", "`Refactor sidebar`", 64, "Refactor sidebar"},
		{"truncate", "This is a very long session title that should be truncated cleanly", 20, "This is a very long…"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SanitizeSessionTitle(tc.in, tc.max); got != tc.want {
				t.Fatalf("SanitizeSessionTitle(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestScanCodexSessionsUsesIndexAndSkipsInjected(t *testing.T) {
	root := t.TempDir()
	sessDir := filepath.Join(root, "sessions", "2026", "12", "22")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sid1 := "01a29e70-1111-7e42-b302-9cce1d881c74"
	sid2 := "01a29e70-2222-7e42-b302-9cce1d881c74"
	f1 := filepath.Join(sessDir, "rollout-"+sid1+".jsonl")
	f2 := filepath.Join(sessDir, "rollout-"+sid2+".jsonl")

	lines1 := strings.Join([]string{
		`{"type":"session_meta","payload":{"id":"` + sid1 + `","cwd":"e:\\work\\warp-go"}}`,
		`{"type":"response_item","payload":{"role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for e:\\work\\warp-go"}]}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"UserMessage","content":[{"type":"text","text":"Fix markdown table clipping"}]}}}`,
	}, "\n") + "\n"
	lines2 := strings.Join([]string{
		`{"type":"session_meta","payload":{"id":"` + sid2 + `","cwd":"e:\\work\\warp-go"}}`,
		`{"type":"response_item","payload":{"role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions"}]}}`,
		`{"type":"event_msg","payload":{"type":"user_message","message":"Old fallback prompt"}}`,
	}, "\n") + "\n"

	if err := os.WriteFile(f1, []byte(lines1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte(lines2), 0o644); err != nil {
		t.Fatal(err)
	}
	idxPath := filepath.Join(root, "session_index.jsonl")
	idxContent := `{"id":"` + sid2 + `","thread_name":"Initial Name"}` + "\n"
	if err := os.WriteFile(idxPath, []byte(idxContent), 0o644); err != nil {
		t.Fatal(err)
	}

	got := scanCodexSessions(filepath.Join(root, "sessions"), 10)
	byID := map[string]SavedSession{}
	for _, s := range got {
		byID[s.SessionID] = s
	}
	if byID[sid1].Title != "Fix markdown table clipping" {
		t.Fatalf("sid1 title = %q, want %q", byID[sid1].Title, "Fix markdown table clipping")
	}
	if byID[sid2].Title != "Initial Name" {
		t.Fatalf("sid2 title = %q, want %q", byID[sid2].Title, "Initial Name")
	}

	// Update session_index.jsonl without touching rollout JSONL (cache hit path).
	idxUpdated := idxContent + `{"id":"` + sid2 + `","thread_name":"Renamed Smoke Test"}` + "\n"
	if err := os.WriteFile(idxPath, []byte(idxUpdated), 0o644); err != nil {
		t.Fatal(err)
	}
	got2 := scanCodexSessions(filepath.Join(root, "sessions"), 10)
	for _, s := range got2 {
		if s.SessionID == sid2 && s.Title != "Renamed Smoke Test" {
			t.Fatalf("sid2 cached title = %q, want %q", s.Title, "Renamed Smoke Test")
		}
	}
}

func TestScanPiAndClaudeTitlesFromTail(t *testing.T) {
	piDir := t.TempDir()
	piFile := filepath.Join(piDir, "pi-test.jsonl")
	piData := strings.Join([]string{
		`{"type":"session","id":"pi-1","cwd":"e:\\repo"}`,
		`{"type":"message","message":{"role":"user","content":"First user prompt"}}`,
		`{"type":"session_info","name":"Auth Refresh Fix"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(piFile, []byte(piData), 0o644); err != nil {
		t.Fatal(err)
	}
	piRes := scanPiSessions(piDir, 10)
	if len(piRes) != 1 || piRes[0].Title != "Auth Refresh Fix" {
		t.Fatalf("piRes = %+v, want title %q", piRes, "Auth Refresh Fix")
	}

	clDir := t.TempDir()
	clFile := filepath.Join(clDir, "cl-test.jsonl")
	clData := strings.Join([]string{
		`{"type":"user","sessionId":"cl-1","cwd":"e:\\repo","message":{"content":"<local-command-caveat>x</local-command-caveat>"}}`,
		`{"type":"user","sessionId":"cl-1","cwd":"e:\\repo","message":{"content":"Real user question"}}`,
		`{"type":"summary","sessionId":"cl-1","summary":"Summary Title"}`,
		`{"type":"custom-title","sessionId":"cl-1","customTitle":"Custom Title Wins"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(clFile, []byte(clData), 0o644); err != nil {
		t.Fatal(err)
	}
	clRes := scanClaudeSessions(clDir, 10)
	if len(clRes) != 1 || clRes[0].Title != "Custom Title Wins" {
		t.Fatalf("clRes = %+v, want title %q", clRes, "Custom Title Wins")
	}
}

type fakePipeTransport struct {
	r    *io.PipeReader
	w    *io.PipeWriter
	inR  *io.PipeReader
	inW  *io.PipeWriter
}

func newFakePipeTransport() *fakePipeTransport {
	r, inW := io.Pipe()
	inR, w := io.Pipe()
	return &fakePipeTransport{r: r, w: w, inR: inR, inW: inW}
}

func (f *fakePipeTransport) Reader() io.Reader { return f.r }
func (f *fakePipeTransport) Writer() io.Writer { return f.w }
func (f *fakePipeTransport) Wait() error       { return nil }
func (f *fakePipeTransport) Close() error {
	_ = f.r.Close()
	_ = f.w.Close()
	_ = f.inR.Close()
	_ = f.inW.Close()
	return nil
}

func TestCodexDriverSkipsInjectedPreviewTitle(t *testing.T) {
	tr := newFakePipeTransport()
	defer tr.Close()

	go func() {
		dec := json.NewDecoder(tr.inR)
		enc := json.NewEncoder(tr.inW)
		for {
			var req map[string]any
			if err := dec.Decode(&req); err != nil {
				return
			}
			method, _ := req["method"].(string)
			id := req["id"]
			switch method {
			case "initialize":
				_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{}})
			case "thread/start":
				_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{
					"thread": map[string]any{"id": "t-main", "preview": "# AGENTS.md instructions"},
				}})
			default:
				if id != nil {
					_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
				}
			}
		}
	}()

	pre, ok := agentcli.FindPreset("codex")
	if !ok {
		t.Fatal("missing codex preset")
	}
	sess, err := NewSessionWithTransport(context.Background(), tr, SessionOpts{Agent: pre, TargetID: "ssh:test", Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if got := sess.Meta().Title; got != "" {
		t.Fatalf("initial injected title = %q, want empty", got)
	}
}

func TestCodexDriverTitleLiveUpdates(t *testing.T) {
	tr := newFakePipeTransport()
	defer tr.Close()

	go func() {
		dec := json.NewDecoder(tr.inR)
		enc := json.NewEncoder(tr.inW)
		for {
			var req map[string]any
			if err := dec.Decode(&req); err != nil {
				return
			}
			method, _ := req["method"].(string)
			id := req["id"]
			switch method {
			case "initialize":
				_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{}})
			case "thread/start":
				_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{
					"thread": map[string]any{"id": "t-main", "preview": "Initial preview"},
				}})
				go func() {
					time.Sleep(30 * time.Millisecond)
					// Subagent thread rename should be ignored.
					_ = enc.Encode(map[string]any{
						"method": "thread/name/updated",
						"params": map[string]any{"threadId": "t-sub", "name": "Subagent Noise"},
					})
					// Trigger turn/completed to exercise thread/read fallback.
					_ = enc.Encode(map[string]any{
						"method": "turn/completed",
						"params": map[string]any{"threadId": "t-main"},
					})
				}()
			case "thread/read":
				_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{
					"thread": map[string]any{"id": "t-main", "name": "Codex Read Title"},
				}})
			case "thread/list":
				_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{
					"data": []any{
						map[string]any{"id": "t-1", "name": "Named Thread", "preview": "Ignored preview", "cwd": "/repo", "updatedAt": "2026-12-25T05:00:00Z"},
					},
				}})
			case "thread/name/set":
				_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{}})
			default:
				if id != nil {
					_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
				}
			}
		}
	}()

	pre, _ := agentcli.FindPreset("codex")
	sess, err := NewSessionWithTransport(context.Background(), tr, SessionOpts{Agent: pre, TargetID: "ssh:test", Cwd: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if sess.Meta().Title == "Codex Read Title" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := sess.Meta().Title; got != "Codex Read Title" {
		t.Fatalf("after turn/completed thread/read title = %q, want %q", got, "Codex Read Title")
	}

	listed := sess.ListRemoteSessions(context.Background())
	if len(listed) != 1 || listed[0].Title != "Named Thread" {
		t.Fatalf("ListRemoteSessions = %+v, want Named Thread", listed)
	}

	if err := sess.RenameSession(context.Background(), "My Custom Thread"); err != nil {
		t.Fatal(err)
	}
	if got := sess.Meta().Title; got != "My Custom Thread" {
		t.Fatalf("after RenameSession title = %q, want %q", got, "My Custom Thread")
	}
}

func TestPiAndACPDriverTitlesAndSessionClear(t *testing.T) {
	// Pi driver title via get_state + RenameSession + Clear.
	piTr := newFakePipeTransport()
	defer piTr.Close()
	go func() {
		dec := json.NewDecoder(piTr.inR)
		enc := json.NewEncoder(piTr.inW)
		for {
			var req map[string]any
			if err := dec.Decode(&req); err != nil {
				return
			}
			typ, _ := req["type"].(string)
			id := req["id"]
			switch typ {
			case "get_state":
				_ = enc.Encode(map[string]any{"id": id, "type": "response", "command": "get_state", "success": true, "data": map[string]any{
					"sessionId": "pi-s1", "sessionName": "Pi Real Title",
				}})
			case "set_session_name":
				_ = enc.Encode(map[string]any{"id": id, "type": "response", "command": "set_session_name", "success": true})
			case "new_session":
				_ = enc.Encode(map[string]any{"id": id, "type": "response", "command": "new_session", "success": true})
			default:
				_ = enc.Encode(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{}})
			}
		}
	}()
	piPre, _ := agentcli.FindPreset("pi")
	piSess, err := NewSessionWithTransport(context.Background(), piTr, SessionOpts{Agent: piPre, TargetID: "local", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer piSess.Close()
	if got := piSess.Meta().Title; got != "Pi Real Title" {
		t.Fatalf("pi title = %q, want %q", got, "Pi Real Title")
	}
	if err := piSess.RenameSession(context.Background(), "Pi Renamed"); err != nil {
		t.Fatal(err)
	}
	if got := piSess.Meta().Title; got != "Pi Renamed" {
		t.Fatalf("pi renamed title = %q, want %q", got, "Pi Renamed")
	}
	if err := piSess.Clear(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := piSess.Meta().Title; got != "" {
		t.Fatalf("pi title after Clear = %q, want empty", got)
	}

	// ACP driver title via session/new + session_info_update.
	acpTr := newFakePipeTransport()
	defer acpTr.Close()
	go func() {
		dec := json.NewDecoder(acpTr.inR)
		enc := json.NewEncoder(acpTr.inW)
		for {
			var req map[string]any
			if err := dec.Decode(&req); err != nil {
				return
			}
			method, _ := req["method"].(string)
			id := req["id"]
			switch method {
			case "initialize":
				_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{"sessionId": "acp-1", "title": "ACP Initial Title"}})
				go func() {
					time.Sleep(25 * time.Millisecond)
					_ = enc.Encode(map[string]any{
						"method": "session/update",
						"params": map[string]any{
							"sessionId": "acp-1",
							"update":    map[string]any{"sessionUpdate": "session_info_update", "title": "ACP Updated Title"},
						},
					})
				}()
			default:
				if id != nil {
					_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{}})
				}
			}
		}
	}()
	acpPre := agentcli.Preset{ID: "agy", Name: "Antigravity (agy)", StructuredMode: "acp"}
	acpSess, err := NewSessionWithTransport(context.Background(), acpTr, SessionOpts{Agent: acpPre, TargetID: "local", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer acpSess.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if acpSess.Meta().Title == "ACP Updated Title" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := acpSess.Meta().Title; got != "ACP Updated Title" {
		t.Fatalf("acp title = %q, want %q", got, "ACP Updated Title")
	}
}

func TestCodexListSessionsUsesAllProvidersSourceKindsAndCwdPagination(t *testing.T) {
	tr := newFakePipeTransport()
	defer tr.Close()

	var seenReqs []map[string]any
	go func() {
		dec := json.NewDecoder(tr.inR)
		enc := json.NewEncoder(tr.inW)
		for {
			var req map[string]any
			if err := dec.Decode(&req); err != nil {
				return
			}
			method, _ := req["method"].(string)
			id := req["id"]
			switch method {
			case "initialize":
				_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{}})
			case "thread/start":
				_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "t-cur"}}})
			case "thread/list":
				params, _ := req["params"].(map[string]any)
				seenReqs = append(seenReqs, params)
				_, hasCwd := params["cwd"]
				cursor, _ := params["cursor"].(string)
				switch {
				case hasCwd && cursor == "":
					_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{
						"data":       []any{map[string]any{"id": "t-cwd-1", "name": "CWD Page 1", "cwd": `E:\work\warp-go`, "updatedAt": "2026-12-25T05:00:00Z"}},
						"nextCursor": "cur-2",
					}})
				case hasCwd && cursor == "cur-2":
					_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{
						"data": []any{map[string]any{"id": "t-cwd-2", "name": "CWD Page 2", "cwd": `e:\work\warp-go`, "updatedAt": "2026-12-24T05:00:00Z"}},
					}})
				default:
					_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{
						"data": []any{
							map[string]any{"id": "t-cwd-1", "name": "CWD Page 1", "cwd": `E:\work\warp-go`, "updatedAt": "2026-12-25T05:00:00Z"},
							map[string]any{"id": "t-other", "name": "Other Dir", "cwd": `E:\other`, "updatedAt": "2026-12-23T05:00:00Z"},
						},
					}})
				}
			default:
				if id != nil {
					_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
				}
			}
		}
	}()

	pre, _ := agentcli.FindPreset("codex")
	sess, err := NewSessionWithTransport(context.Background(), tr, SessionOpts{Agent: pre, TargetID: "local", Cwd: `e:\work\warp-go`})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	got := sess.ListRemoteSessions(context.Background())
	if len(got) != 3 {
		t.Fatalf("ListRemoteSessions count = %d, want 3 (deduplicated across 2 cwd pages + global): %+v", len(got), got)
	}
	if len(seenReqs) != 3 {
		t.Fatalf("thread/list call count = %d, want 3", len(seenReqs))
	}
	// Verify modelProviders is explicitly an empty array (not nil/omitted), sourceKinds includes all interactive kinds, and sortKey is updated_at.
	first := seenReqs[0]
	mp, ok := first["modelProviders"].([]any)
	if !ok || len(mp) != 0 {
		t.Fatalf("first thread/list modelProviders = %#v, want empty []any", first["modelProviders"])
	}
	if sk, _ := first["sortKey"].(string); sk != "updated_at" {
		t.Fatalf("first thread/list sortKey = %q, want updated_at", sk)
	}
	skinds, _ := first["sourceKinds"].([]any)
	if len(skinds) < 4 {
		t.Fatalf("first thread/list sourceKinds = %#v, want cli/vscode/exec/appServer", first["sourceKinds"])
	}
	cwdArr, _ := first["cwd"].([]any)
	if len(cwdArr) != 2 {
		t.Fatalf("first thread/list Windows cwd filter = %#v, want upper+lower drive variants", first["cwd"])
	}
}
