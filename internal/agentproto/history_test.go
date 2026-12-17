package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

func TestHistoryStoreAndLocalJSONLDiscovery(t *testing.T) {
	home := t.TempDir()
	projCwd := filepath.Join(home, "proj-alpha")

	// Seed Claude JSONL session
	clDir := filepath.Join(home, ".claude", "projects", "proj-alpha")
	if err := os.MkdirAll(clDir, 0o755); err != nil {
		t.Fatal(err)
	}
	clFile := filepath.Join(clDir, "cl-sess-101.jsonl")
	_ = os.WriteFile(clFile, []byte(`{"type":"user","sessionId":"cl-sess-101","cwd":`+jsonQuote(projCwd)+`,"message":{"role":"user","content":"Fix login redirect bug"}}`+"\n"), 0o644)

	// Seed Pi JSONL session
	piDir := filepath.Join(home, ".pi", "agent", "sessions", "2026-12-16")
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	piFile := filepath.Join(piDir, "pi-sess-202.jsonl")
	_ = os.WriteFile(piFile, []byte(`{"type":"session","id":"pi-sess-202","cwd":`+jsonQuote(projCwd)+`}
{"type":"message","message":{"role":"user","content":"Refactor websocket transport"}}
`), 0o644)

	// Seed Codex JSONL session
	cxDir := filepath.Join(home, ".codex", "sessions", "2026", "12")
	if err := os.MkdirAll(cxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cxFile := filepath.Join(cxDir, "rollout-cx-303.jsonl")
	_ = os.WriteFile(cxFile, []byte(`{"type":"session_meta","payload":{"id":"cx-303","cwd":`+jsonQuote(projCwd)+`}}
{"type":"event_msg","payload":{"type":"user_message","message":"Add unit tests for storage"}}
`), 0o644)

	hs := NewHistoryStore(filepath.Join(t.TempDir(), "agent-sessions.json"))
	hs.Record(SavedSession{
		AgentID:   "agy",
		SessionID: "acp-demo-99",
		TargetID:  "local",
		Cwd:       projCwd,
		Title:     "Manual recorded session",
		UpdatedAt: time.Now(),
	})

	clList := hs.listWithHome("claude", "local", projCwd, home, 10)
	if len(clList) != 1 || clList[0].SessionID != "cl-sess-101" || clList[0].Title != "Fix login redirect bug" {
		t.Fatalf("claude discovered = %+v", clList)
	}
	piList := hs.listWithHome("pi", "local", projCwd, home, 10)
	if len(piList) != 1 || piList[0].SessionID != "pi-sess-202" || piList[0].ResumeToken() != piFile {
		t.Fatalf("pi discovered = %+v", piList)
	}
	cxList := hs.listWithHome("codex", "local", projCwd, home, 10)
	if len(cxList) != 1 || cxList[0].SessionID != "cx-303" || cxList[0].Title != "Add unit tests for storage" {
		t.Fatalf("codex discovered = %+v", cxList)
	}
	allList := hs.listWithHome("", "local", projCwd, home, 10)
	if len(allList) != 4 {
		t.Fatalf("all discovered = %d, want 4", len(allList))
	}

	// Empty external sessions (0 messages, no title) must be filtered out,
	// and excludeSessionID must omit the active session.
	emptyPiFile := filepath.Join(piDir, "pi-empty-999.jsonl")
	_ = os.WriteFile(emptyPiFile, []byte(`{"type":"session","id":"pi-empty-999","cwd":`+jsonQuote(projCwd)+`}`+"\n"), 0o644)
	emptyClFile := filepath.Join(clDir, "cl-empty-999.jsonl")
	_ = os.WriteFile(emptyClFile, []byte(`{"type":"system","sessionId":"cl-empty-999","cwd":`+jsonQuote(projCwd)+`}`+"\n"), 0o644)
	filtered := hs.listWithHomeOpts("pi", "local", projCwd, home, "", false, 10)
	if len(filtered) != 1 || filtered[0].SessionID != "pi-sess-202" {
		t.Fatalf("expected empty pi session filtered out, got %+v", filtered)
	}
	excluded := hs.listWithHomeOpts("pi", "local", projCwd, home, "pi-sess-202", false, 10)
	if len(excluded) != 0 {
		t.Fatalf("expected excludeSessionID to hide pi-sess-202, got %+v", excluded)
	}

	// Untrusted empty untitled gotta records & nonexistent Pi session files must never appear.
	hs.Record(SavedSession{AgentID: "pi", SessionID: "ghost-no-file", TargetID: "local", Cwd: projCwd, Source: "gotta"})
	hs.Record(SavedSession{AgentID: "pi", SessionID: "ghost-bad-file", SessionFile: filepath.Join(home, "missing.jsonl"), TargetID: "local", Cwd: projCwd, Title: "Missing file", Source: "gotta"})
	if got := hs.listWithHomeOpts("pi", "local", projCwd, home, "", false, 10); len(got) != 1 {
		t.Fatalf("expected ghost pi sessions dropped, got %+v", got)
	}

	// Current-directory scope filtering vs all directories, plus disk Cwd overriding stale recorded Cwd.
	otherCwd := filepath.Join(home, "proj-beta")
	piOtherFile := filepath.Join(piDir, "pi-other-303.jsonl")
	_ = os.WriteFile(piOtherFile, []byte(`{"type":"session","id":"pi-other-303","cwd":`+jsonQuote(otherCwd)+`}
{"type":"message","message":{"role":"user","content":"Other repo task"}}
`), 0o644)
	// Simulate stale gotta record claiming projCwd for pi-sess-202 while JSONL has projCwd,
	// and verify pi-other-303 is excluded when onlyCwd=true on projCwd.
	hs.Record(SavedSession{AgentID: "pi", SessionID: "pi-other-303", SessionFile: piOtherFile, TargetID: "local", Cwd: projCwd, Source: "gotta"})
	curOnly := hs.listWithHomeOpts("pi", "local", projCwd, home, "", true, 10)
	if len(curOnly) != 1 || curOnly[0].SessionID != "pi-sess-202" {
		t.Fatalf("expected onlyCwd=true to keep only projCwd session & override stale gotta cwd, got %+v", curOnly)
	}
	allDirs := hs.listWithHomeOpts("pi", "local", projCwd, home, "", false, 10)
	if len(allDirs) != 2 {
		t.Fatalf("expected onlyCwd=false to return both projCwd & proj-beta sessions, got %+v", allDirs)
	}

	// Local Claude & Codex JSONL history hydration
	_ = os.WriteFile(clFile, []byte(`{"type":"user","sessionId":"cl-sess-101","cwd":`+jsonQuote(projCwd)+`,"message":{"role":"user","content":"Fix login redirect bug"}}
{"type":"assistant","sessionId":"cl-sess-101","message":{"role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"thinking","thinking":"Inspect auth middleware"},{"type":"text","text":"Updated callback URL validation."}]}}
`), 0o644)
	clEntries := loadLocalHistoryWithHome("claude", "cl-sess-101", projCwd, home)
	if len(clEntries) != 3 || clEntries[0].Kind != EntryUser || clEntries[1].Kind != EntryThought || clEntries[2].Kind != EntryAssistant {
		t.Fatalf("unexpected hydrated claude entries: %+v", clEntries)
	}
	_ = os.WriteFile(cxFile, []byte(`{"type":"session_meta","payload":{"id":"cx-303","cwd":`+jsonQuote(projCwd)+`}}
{"type":"event_msg","payload":{"type":"user_message","message":"Add unit tests for storage"}}
{"type":"event_msg","payload":{"type":"agent_message","message":"Added 4 tests in storage_test.go"}}
`), 0o644)
	cxEntries := loadLocalHistoryWithHome("codex", "cx-303", projCwd, home)
	if len(cxEntries) != 2 || cxEntries[0].Text != "Add unit tests for storage" || cxEntries[1].Text != "Added 4 tests in storage_test.go" {
		t.Fatalf("unexpected hydrated codex entries: %+v", cxEntries)
	}
}

func TestACPResumeModelAndCommands(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("agy")

	loadedID := make(chan string, 1)
	modelSet := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var req rpcEnvelope
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"protocolVersion": 1},
				})
			case "session/load":
				var p struct {
					SessionID string `json:"sessionId"`
				}
				_ = json.Unmarshal(req.Params, &p)
				loadedID <- p.SessionID
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"sessionId": p.SessionID},
				})
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": p.SessionID,
						"update": map[string]any{
							"sessionUpdate": "available_commands_update",
							"availableCommands": []map[string]any{
								{"name": "review", "description": "Review workspace diff"},
							},
						},
					},
				})
			case "session/set_model":
				var p struct {
					ModelID string `json:"modelId"`
				}
				_ = json.Unmarshal(req.Params, &p)
				modelSet <- p.ModelID
				_ = wr.writeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{
		Agent:           preset,
		Cwd:             `E:\work\warp-go`,
		ResumeSessionID: "prev-acp-42",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if got := <-loadedID; got != "prev-acp-42" {
		t.Fatalf("session/load sessionId = %q, want prev-acp-42", got)
	}

	if err := sess.SetModel(ctx, "gemini-2.5-pro"); err != nil {
		t.Fatal(err)
	}
	if got := <-modelSet; got != "gemini-2.5-pro" {
		t.Fatalf("set_model = %q, want gemini-2.5-pro", got)
	}

	snap := waitSnap(t, sess, func(s Snapshot) bool { return len(s.AvailableCommands) > 0 }, "available_commands_update")
	if snap.AvailableCommands[0].Name != "review" {
		t.Fatalf("commands = %+v, want review", snap.AvailableCommands)
	}
}

func TestBuildStructuredCommandResumeFlags(t *testing.T) {
	cl, _ := agentcli.FindPreset("claude")
	argv := BuildStructuredCommand(SessionOpts{
		Agent:           cl,
		BinaryPath:      "claude",
		ResumeSessionID: "cl-123",
		Model:           "sonnet",
		Yolo:            true,
	})
	for _, want := range []string{"--resume", "cl-123", "--model", "sonnet", "--dangerously-skip-permissions"} {
		if !slices.Contains(argv, want) {
			t.Fatalf("claude structured argv missing %q: %v", want, argv)
		}
	}

	pi, _ := agentcli.FindPreset("pi")
	piArgv := BuildStructuredCommand(SessionOpts{
		Agent:          pi,
		BinaryPath:     "pi",
		ContinueLatest: true,
		ThinkingLevel:  "high",
	})
	for _, want := range []string{"--continue", "--thinking", "high"} {
		if !slices.Contains(piArgv, want) {
			t.Fatalf("pi structured argv missing %q: %v", want, piArgv)
		}
	}
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
