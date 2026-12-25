package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

func TestScanFileCacheAndHistoryAsyncRefresh(t *testing.T) {
	home := t.TempDir()
	piDir := filepath.Join(home, ".pi", "agent", "sessions", "proj")
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fp := filepath.Join(piDir, "pi-cache-1.jsonl")
	write := func(title string) {
		body := `{"type":"session","id":"pi-cache-1","cwd":"E:/repo"}` + "\n" +
			`{"type":"message","message":{"role":"user","content":` + jsonQuote(title) + `}}` + "\n"
		if err := os.WriteFile(fp, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("Initial title")

	// First scan populates scanFileCache.
	got := scanPiSessions(piDir, 10)
	if len(got) != 1 || got[0].Title != "Initial title" {
		t.Fatalf("initial scan = %+v, want Initial title", got)
	}
	// Second scan reuses cached entry with identical mtime+size.
	got2 := scanPiSessions(piDir, 10)
	if len(got2) != 1 || got2[0].Title != "Initial title" {
		t.Fatalf("cached scan = %+v, want Initial title", got2)
	}

	// Updating file size/mtime immediately invalidates the per-file cache.
	write("Updated much longer title for cache invalidation")
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(fp, future, future)
	got3 := scanPiSessions(piDir, 10)
	if len(got3) != 1 || !strings.Contains(got3[0].Title, "Updated much longer title") {
		t.Fatalf("post-update scan = %+v, want updated title", got3)
	}

	// Async TTL cache on HistoryStore triggers OnScanUpdate and serves cached results.
	hs := NewHistoryStore(filepath.Join(t.TempDir(), "agent-sessions.json"))
	updated := make(chan struct{}, 2)
	hs.OnScanUpdate(func() {
		select {
		case updated <- struct{}{}:
		default:
		}
	})
	if cold := hs.cachedLocalScanned("pi", home); len(cold) != 0 {
		t.Fatalf("expected cold async cache miss to return empty immediately, got %+v", cold)
	}
	select {
	case <-updated:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for async local session scan callback")
	}
	warm := hs.cachedLocalScanned("pi", home)
	if len(warm) != 1 || warm[0].SessionID != "pi-cache-1" {
		t.Fatalf("warm cachedLocalScanned = %+v, want pi-cache-1", warm)
	}
}

func TestSessionMetaAndRev(t *testing.T) {
	sess := NewDemoSession(Snapshot{
		AgentID:   "pi",
		AgentName: "Pi",
		Protocol:  "pi-rpc",
		TargetID:  "local",
		Cwd:       `E:\work\warp-go`,
		SessionID: "sess-meta-1",
		State:     StateIdle,
		Activity:  "ready",
	})
	r0 := sess.Rev()
	if r0 == 0 {
		t.Fatal("expected non-zero initial Rev")
	}
	if sess.Rev() != r0 {
		t.Fatal("expected Rev to stay constant when idle")
	}
	m0 := sess.Meta()
	if m0.AgentID != "pi" || m0.AgentName != "Pi" || m0.Protocol != "pi-rpc" || m0.TargetID != "local" || m0.State != StateIdle || m0.SharedStateCount != 0 {
		t.Fatalf("unexpected initial Meta: %+v", m0)
	}

	sess.SetCwd(`E:\other`)
	r1 := sess.Rev()
	if r1 <= r0 {
		t.Fatalf("expected Rev to advance after SetCwd: %d -> %d", r0, r1)
	}
	if got := sess.Meta().Cwd; got != `E:\other` {
		t.Fatalf("Meta().Cwd = %q, want E:\\other", got)
	}

	sess.SetSharedStateSnapshot(map[string]any{"progress": 50, "phase": "build"})
	r2 := sess.Rev()
	if r2 <= r1 {
		t.Fatalf("expected Rev to advance after SetSharedStateSnapshot: %d -> %d", r1, r2)
	}
	if got := sess.Meta().SharedStateCount; got != 2 {
		t.Fatalf("Meta().SharedStateCount = %d, want 2", got)
	}

	if _, err := sess.PatchSharedState([]JSONPatchOp{{Op: "replace", Path: "/phase", Value: "test"}}, true); err != nil {
		t.Fatalf("PatchSharedState: %v", err)
	}
	r3 := sess.Rev()
	if r3 <= r2 {
		t.Fatalf("expected Rev to advance after PatchSharedState: %d -> %d", r2, r3)
	}
	if got := sess.Meta().ClientStatePatchCount; got != 1 {
		t.Fatalf("Meta().ClientStatePatchCount = %d, want 1", got)
	}
}

func TestHistoryStoreListWithHomeCachedNoDeadlock(t *testing.T) {
	tmp := t.TempDir()
	realPiFile := filepath.Join(tmp, "pi-live.jsonl")
	if err := os.WriteFile(realPiFile, []byte(`{"type":"session","id":"pi-live"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	missingPiFile := filepath.Join(tmp, "pi-missing.jsonl")

	hs := NewHistoryStore(filepath.Join(tmp, "agent-sessions.json"))
	now := time.Now()
	hs.Record(SavedSession{
		AgentID:      "pi",
		SessionID:    "pi-live",
		SessionFile:  realPiFile,
		TargetID:     "local",
		Cwd:          tmp,
		Title:        "Live Pi session",
		MessageCount: 3,
		UpdatedAt:    now,
		Source:       "gotta",
	})
	hs.Record(SavedSession{
		AgentID:      "pi",
		SessionID:    "pi-missing",
		SessionFile:  missingPiFile,
		TargetID:     "local",
		Cwd:          tmp,
		Title:        "Deleted Pi session",
		MessageCount: 2,
		UpdatedAt:    now.Add(-time.Minute),
		Source:       "gotta",
	})
	hs.Record(SavedSession{
		AgentID:      "claude",
		SessionID:    "cl-keep",
		TargetID:     "local",
		Cwd:          tmp,
		Title:        "Claude session",
		MessageCount: 1,
		UpdatedAt:    now.Add(-2 * time.Minute),
		Source:       "gotta",
	})

	runCached := func(agentID string) []SavedSession {
		ch := make(chan []SavedSession, 1)
		go func() {
			// Empty home avoids spawning background scanner goroutines while still
			// exercising useCache=true (statCache) against saved ResumeByFile entries.
			ch <- hs.listWithHomeCached(agentID, "local", tmp, "", "", false, 20)
		}()
		select {
		case got := <-ch:
			return got
		case <-time.After(3 * time.Second):
			t.Fatalf("listWithHomeCached(%q) deadlocked", agentID)
			return nil
		}
	}

	// First call populates statCache; second call hits statCache.
	for pass := 1; pass <= 2; pass++ {
		all := runCached("")
		if len(all) != 2 {
			t.Fatalf("pass %d: listWithHomeCached(\"\") = %+v, want 2 sessions (pi-live + cl-keep)", pass, all)
		}
		if all[0].SessionID != "pi-live" || all[1].SessionID != "cl-keep" {
			t.Fatalf("pass %d: unexpected sessions = %+v", pass, all)
		}

		piOnly := runCached("pi")
		if len(piOnly) != 1 || piOnly[0].SessionID != "pi-live" {
			t.Fatalf("pass %d: listWithHomeCached(\"pi\") = %+v, want [pi-live]", pass, piOnly)
		}
	}
}
