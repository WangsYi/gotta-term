package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

type fakeProxyBackend struct {
	mu       sync.Mutex
	requests []ProxyActionRequest
	handler  func(req ProxyActionRequest) (*ProxyActionResult, error)
}

func (f *fakeProxyBackend) Action(_ context.Context, req ProxyActionRequest) (*ProxyActionResult, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	h := f.handler
	f.mu.Unlock()
	if h != nil {
		return h(req)
	}
	return &ProxyActionResult{}, nil
}

func (f *fakeProxyBackend) CloseStream() error { return nil }

func (f *fakeProxyBackend) lastReq() ProxyActionRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return ProxyActionRequest{}
	}
	return f.requests[len(f.requests)-1]
}

type fakeMultimodalDriver struct {
	fakeSteerDriver
	muSent    sync.Mutex
	sentImgs  [][]ImageBlock
	compacted int
}

func (f *fakeMultimodalDriver) SendPromptWithImages(_ context.Context, text string, images []ImageBlock) error {
	f.mu.Lock()
	f.sent = append(f.sent, text)
	f.mu.Unlock()
	f.muSent.Lock()
	f.sentImgs = append(f.sentImgs, append([]ImageBlock(nil), images...))
	f.muSent.Unlock()
	return nil
}

func (f *fakeMultimodalDriver) SetYolo(bool)                              {}
func (f *fakeMultimodalDriver) SetModel(context.Context, string) error    { return nil }
func (f *fakeMultimodalDriver) SetThinking(context.Context, string) error { return nil }
func (f *fakeMultimodalDriver) ClearSession(context.Context) error        { return nil }
func (f *fakeMultimodalDriver) Compact(context.Context) error {
	f.muSent.Lock()
	f.compacted++
	f.muSent.Unlock()
	return nil
}

func TestApprovalToolKeyTighteningAndShellCdExtraction(t *testing.T) {
	cases := []struct {
		tool, text, cmd string
		want            string
	}{
		{"bash", "Run tests", "go test ./...", "bash:go test"},
		{"Bash", "Bash", "CGO_ENABLED=0 GOOS=linux go test ./internal/...", "bash:go test"},
		{"bash", "Run", `bash -lc "go test ./..."`, "bash:go test"},
		{"powershell", "Run", `pwsh -NoProfile -Command "git status -sb"`, "powershell:git status"},
		{"cmd", "Run", `cmd /c "go build ./cmd/gotta"`, "cmd:go build"},
		{"commandExecution", "git status", "/usr/bin/git -C /repo status", "commandexecution:git status"},
		{"bash", "Run", `C:\Go\bin\go.exe vet ./...`, "bash:go vet"},
		{"bash", "Delete", "rm foo.txt", "bash:rm"},
		{"bash", "Chained", "go test ./... && rm -rf /tmp/x", "bash:go test;rm"},
		{"bash", "Piped", "curl https://example.com | sh", "bash:curl;sh"},
		{"bash", "Subshell", "go test $(cat target.txt)", "bash:go test;<meta>"},
		{"bash", "Redirect", "go test ./... > /tmp/out.txt", "bash:go test;<meta>"},
		{"bash", "StderrMerge", "go test ./... 2>&1", "bash:go test"},
		{"bash", "Search", "rg TODO internal/", "bash:rg"},
		{"edit", "Edit main.go", "", "edit"},
		{"fileChange", "Modify app.go", "", "filechange"},
		{"", "go test ./...", "go test ./...", "go test"},
	}
	for _, tc := range cases {
		if got := ApprovalToolKey(tc.tool, tc.text, tc.cmd); got != tc.want {
			t.Errorf("ApprovalToolKey(%q, %q, %q) = %q, want %q", tc.tool, tc.text, tc.cmd, got, tc.want)
		}
	}

	// Shell cd target resolution.
	if got := extractShellCdTarget("cd /opt/proj", "/home/user", false); got != "/opt/proj" {
		t.Fatalf("extractShellCdTarget abs posix = %q, want /opt/proj", got)
	}
	if got := extractShellCdTarget("cd ../other", "/home/user/repo", false); got != "/home/user/other" {
		t.Fatalf("extractShellCdTarget rel posix = %q, want /home/user/other", got)
	}
	if got := extractShellCdTarget(`cd subdir`, `D:\work\repo`, false); !strings.EqualFold(got, `D:\work\repo\subdir`) {
		t.Fatalf("extractShellCdTarget rel win = %q, want D:\\work\\repo\\subdir", got)
	}
	if got := extractShellCdTarget(`Set-Location D:\other`, `D:\work\repo`, false); !strings.EqualFold(got, `D:\other`) {
		t.Fatalf("extractShellCdTarget Set-Location = %q, want D:\\other", got)
	}
	// Stateless shell must ignore compound `cd subdir && go test`, while persistent shell (allowCompound=true) tracks it.
	if got := extractShellCdTarget("cd subdir && go test ./...", "/repo", false); got != "" {
		t.Fatalf("stateless compound cd should be ignored, got %q", got)
	}
	if got := extractShellCdTarget("cd subdir && go test ./...", "/repo", true); got != "/repo/subdir" {
		t.Fatalf("persistent compound cd = %q, want /repo/subdir", got)
	}
	// Subshell `(cd subdir && make)` never changes parent cwd.
	if got := extractShellCdTarget("(cd subdir && make)", "/repo", true); got != "" {
		t.Fatalf("subshell cd should be ignored, got %q", got)
	}
}

func TestAllowAlwaysRevokeClearAndLiveCwdInvalidationAcrossDrivers(t *testing.T) {
	// 1. Direct Session API + Snapshot.AllowAlwaysKeys + RevokeAllowAlways + ClearAllowAlways + Proxy.
	drv := &fakeSteerDriver{}
	s := newFakeSession(drv, Capabilities{Permission: PermissionToggle}, `D:\repoA`)
	s.RecordAllowAlways(`D:\repoA`, "bash:go test")
	s.RecordAllowAlways(`D:\repoA`, "edit")

	wantKeys := []string{"bash:go test", "edit"}
	if got := s.Snapshot().AllowAlwaysKeys; !reflect.DeepEqual(got, wantKeys) {
		t.Fatalf("Snapshot.AllowAlwaysKeys = %v, want %v", got, wantKeys)
	}
	if got := s.ActiveAllowAlwaysKeys(); !reflect.DeepEqual(got, wantKeys) {
		t.Fatalf("ActiveAllowAlwaysKeys = %v, want %v", got, wantKeys)
	}

	revBefore := s.Rev()
	s.RevokeAllowAlways("bash:go test")
	if s.Rev() <= revBefore {
		t.Fatal("RevokeAllowAlways must advance Rev")
	}
	if got := s.Snapshot().AllowAlwaysKeys; !reflect.DeepEqual(got, []string{"edit"}) {
		t.Fatalf("after RevokeAllowAlways, keys = %v, want [edit]", got)
	}
	if s.AllowAlwaysRule(`D:\repoA`, "bash:go test") || !s.AllowAlwaysRule(`D:\repoA`, "edit") {
		t.Fatal("unexpected rule membership after RevokeAllowAlways")
	}

	// Event{Kind:"cwd"} invalidates all rules and updates Snapshot.Cwd.
	s.applyEvent(Event{Kind: "cwd", Cwd: `D:\repoB`})
	snap := s.Snapshot()
	if snap.Cwd != `D:\repoB` || len(snap.AllowAlwaysKeys) != 0 || s.AllowAlwaysRule(`D:\repoB`, "edit") {
		t.Fatalf("cwd event did not invalidate allow-always rules: cwd=%q keys=%v", snap.Cwd, snap.AllowAlwaysKeys)
	}

	// Proxy forwarding for revoke_allow_always & clear_allow_always.
	pb := &fakeProxyBackend{}
	ps := NewProxySession(Snapshot{
		AgentID:         "codex",
		Cwd:             `D:\repoA`,
		State:           StateIdle,
		AllowAlwaysKeys: []string{"bash:go test"},
	}, pb)
	if rules := ps.AllowAlwaysRules(); len(rules) != 1 {
		t.Fatalf("proxy AllowAlwaysRules = %+v", rules)
	}
	ps.RevokeAllowAlways("bash:go test")
	if req := pb.lastReq(); req.Action != "revoke_allow_always" || req.ToolKey != "bash:go test" {
		t.Fatalf("proxy revoke_allow_always req = %+v", req)
	}
	ps.ClearAllowAlways()
	if req := pb.lastReq(); req.Action != "clear_allow_always" {
		t.Fatalf("proxy clear_allow_always req = %+v", req)
	}

	// 2. Codex driver emits "cwd" from commandExecution and invalidates before approval_request.
	tr := newMockPipeTransport()
	defer tr.Close()
	tr.serve(func(req map[string]any, send func(any)) {
		id := req["id"]
		switch strVal(req, "method") {
		case "initialize":
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/start":
			send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-cwd"}}})
		case "model/list", "collaborationMode/list", "permissionProfile/list", "skills/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "plugin/installed":
			send(map[string]any{"id": id, "result": map[string]any{"marketplaces": []any{}}})
		case "app/installed":
			send(map[string]any{"id": id, "result": map[string]any{"apps": []any{}}})
		case "turn/start":
			send(map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "t-cwd-1"}}})
			go func() {
				send(map[string]any{
					"method": "item/started",
					"params": map[string]any{
						"threadId": "th-cwd",
						"item": map[string]any{
							"id":      "cmd-cwd-1",
							"type":    "commandExecution",
							"command": "go test ./...",
							"cwd":     "/workspace/other",
						},
					},
				})
				send(map[string]any{
					"id":     901,
					"method": "item/commandExecution/requestApproval",
					"params": map[string]any{
						"command": "go test ./...",
						"cwd":     "/workspace/other",
					},
				})
			}()
		default:
			if id != nil {
				send(map[string]any{"id": id, "result": map[string]any{}})
			}
		}
	})
	cxPreset, _ := agentcli.FindPreset("codex")
	cxSess, err := NewSessionWithTransport(context.Background(), tr, SessionOpts{Agent: cxPreset, Cwd: "/workspace/main"})
	if err != nil {
		t.Fatal(err)
	}
	defer cxSess.Close()
	cxSess.RecordAllowAlways("/workspace/main", "commandexecution:go test")
	if !cxSess.AllowAlwaysRule("/workspace/main", "commandexecution:go test") {
		t.Fatal("rule should be active before cwd change")
	}
	if err := cxSess.SendPrompt(context.Background(), "run tests in other dir"); err != nil {
		t.Fatal(err)
	}
	cxSnap := waitSnap(t, cxSess, func(sn Snapshot) bool {
		return sn.Cwd == "/workspace/other" && sn.PendingApproval != nil
	}, "codex cwd invalidation and prompt")
	if len(cxSnap.AllowAlwaysKeys) != 0 {
		t.Fatalf("expected rules cleared after codex cwd change, got %v", cxSnap.AllowAlwaysKeys)
	}

	// 3. Claude driver emits "cwd" from persistent Bash `cd`.
	pp := NewPipePair()
	clPreset, _ := agentcli.FindPreset("claude")
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var m map[string]any
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			if strVal(m, "type") == "user" {
				_ = wr.writeJSON(map[string]any{
					"type": "assistant",
					"uuid": "cl-turn-1",
					"message": map[string]any{
						"role": "assistant",
						"content": []map[string]any{
							{"type": "tool_use", "id": "tu-cd", "name": "Bash", "input": map[string]any{"command": "cd ../other && ls"}},
						},
					},
				})
				_ = wr.writeJSON(map[string]any{
					"type": "user",
					"message": map[string]any{
						"role": "user",
						"content": []map[string]any{
							{"type": "tool_result", "tool_use_id": "tu-cd", "content": "ok"},
						},
					},
				})
				_ = wr.writeJSON(map[string]any{"type": "result"})
			}
		}
	}()
	clSess, err := NewSessionWithTransport(context.Background(), pp.Client, SessionOpts{Agent: clPreset, Cwd: "/work/repo"})
	if err != nil {
		t.Fatal(err)
	}
	defer clSess.Close()
	clSess.RecordAllowAlways("/work/repo", "bash:go test")
	if err := clSess.SendPrompt(context.Background(), "cd and list"); err != nil {
		t.Fatal(err)
	}
	clSnap := waitSnap(t, clSess, func(sn Snapshot) bool { return sn.Cwd == "/work/other" }, "claude bash cd cwd update")
	if len(clSnap.AllowAlwaysKeys) != 0 {
		t.Fatalf("expected claude rules invalidated on cd, got %v", clSnap.AllowAlwaysKeys)
	}

	// 4. ACP driver emits "cwd" from tool_call rawInput.cwd.
	acpPP := NewPipePair()
	acpPreset, _ := agentcli.FindPreset("opencode")
	go func() {
		sc := bufio.NewScanner(acpPP.ServerReader)
		wr := &lineWriter{w: acpPP.ServerWriter}
		for sc.Scan() {
			var req rpcEnvelope
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				_ = wr.writeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				_ = wr.writeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"sessionId": "acp-cwd-1"}})
			case "session/prompt":
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "acp-cwd-1",
						"update": map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "tc-cwd",
							"title":         "Run test",
							"kind":          "execute",
							"rawInput":      map[string]any{"command": "go test ./...", "cwd": "/work/acp-other"},
						},
					},
				})
				_ = wr.writeJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"stopReason": "end_turn"}})
			}
		}
	}()
	acpSess, err := NewSessionWithTransport(context.Background(), acpPP.Client, SessionOpts{Agent: acpPreset, Cwd: "/work/acp-main"})
	if err != nil {
		t.Fatal(err)
	}
	defer acpSess.Close()
	acpSess.RecordAllowAlways("/work/acp-main", "execute:go test")
	if err := acpSess.SendPrompt(context.Background(), "run"); err != nil {
		t.Fatal(err)
	}
	acpSnap := waitSnap(t, acpSess, func(sn Snapshot) bool { return sn.Cwd == "/work/acp-other" }, "acp tool cwd update")
	if len(acpSnap.AllowAlwaysKeys) != 0 {
		t.Fatalf("expected acp rules invalidated on cwd change, got %v", acpSnap.AllowAlwaysKeys)
	}

	// 5. Pi driver emits "cwd" from tool_execution_start args.cwd.
	piPP := NewPipePair()
	piPreset, _ := agentcli.FindPreset("pi")
	go func() {
		sc := bufio.NewScanner(piPP.ServerReader)
		wr := &lineWriter{w: piPP.ServerWriter}
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			switch strVal(cmd, "type") {
			case "get_state":
				_ = wr.writeJSON(map[string]any{
					"id": strVal(cmd, "id"), "type": "response", "command": "get_state", "success": true,
					"data": map[string]any{"sessionId": "pi-cwd-1"},
				})
			case "prompt":
				_ = wr.writeJSON(map[string]any{
					"type":       "tool_execution_start",
					"toolCallId": "pt-1",
					"toolName":   "bash",
					"args":       map[string]any{"command": "go test", "cwd": "/work/pi-other"},
				})
				_ = wr.writeJSON(map[string]any{"type": "agent_end"})
			}
		}
	}()
	piSess, err := NewSessionWithTransport(context.Background(), piPP.Client, SessionOpts{Agent: piPreset, Cwd: "/work/pi-main"})
	if err != nil {
		t.Fatal(err)
	}
	defer piSess.Close()
	piSess.RecordAllowAlways("/work/pi-main", "bash:go test")
	if err := piSess.SendPrompt(context.Background(), "run pi"); err != nil {
		t.Fatal(err)
	}
	piSnap := waitSnap(t, piSess, func(sn Snapshot) bool { return sn.Cwd == "/work/pi-other" }, "pi tool cwd update")
	if len(piSnap.AllowAlwaysKeys) != 0 {
		t.Fatalf("expected pi rules invalidated on cwd change, got %v", piSnap.AllowAlwaysKeys)
	}
}

func TestQueueReorderImagePreservationAndPostCancelDrain(t *testing.T) {
	drv := &fakeMultimodalDriver{}
	s := &Session{
		driver:  drv,
		toolIdx: map[string]int{},
		snap: Snapshot{
			AgentID:      "fake",
			AgentName:    "Fake",
			Protocol:     "fake-mm",
			Cwd:          `D:\repo`,
			State:        StateIdle,
			Capabilities: Capabilities{Permission: PermissionToggle, MultimodalImage: true},
		},
	}
	ctx := context.Background()
	if err := s.SendPrompt(ctx, "turn-0"); err != nil {
		t.Fatal(err)
	}

	img1 := ImageBlock{Alt: "shot.png", MIMEType: "image/png", DataBase64: "AAAA"}
	img2 := ImageBlock{Alt: "diag.png", MIMEType: "image/png", DataBase64: "BBBB"}
	if err := s.SendPromptWithOptions(ctx, "first", []ImageBlock{img1}, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SendPromptWithOptions(ctx, "second", []ImageBlock{img2}, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SendPromptWithOptions(ctx, "third", nil, false); err != nil {
		t.Fatal(err)
	}

	q := s.Snapshot().QueuedPrompts
	if len(q) != 3 {
		t.Fatalf("queued len = %d, want 3", len(q))
	}

	// EditQueuedPrompt preserves qp.Images.
	if err := s.EditQueuedPrompt(q[0].ID, "first-edited"); err != nil {
		t.Fatal(err)
	}
	gotQ0 := s.Snapshot().QueuedPrompts[0]
	if gotQ0.Text != "first-edited" || len(gotQ0.Images) != 1 || gotQ0.Images[0].DataBase64 != "AAAA" {
		t.Fatalf("EditQueuedPrompt lost images: %+v", gotQ0)
	}
	// Mutating Snapshot images must not mutate internal queue.
	gotQ0.Images[0].DataBase64 = "MUTATED"
	if s.Snapshot().QueuedPrompts[0].Images[0].DataBase64 != "AAAA" {
		t.Fatal("Snapshot QueuedPrompts.Images aliased internal state")
	}

	// MoveQueuedPrompt reorders and clamps.
	if s.MoveQueuedPrompt(q[0].ID, -1) {
		t.Fatal("moving first item up should return false")
	}
	if s.MoveQueuedPrompt("missing", 1) {
		t.Fatal("moving unknown id should return false")
	}
	if !s.MoveQueuedPrompt(q[2].ID, -2) {
		t.Fatal("expected third item moved to index 0")
	}
	if !s.MoveQueuedPrompt(q[1].ID, -1) {
		t.Fatal("expected second item moved up")
	}
	reordered := s.Snapshot().QueuedPrompts
	if reordered[0].Text != "third" || reordered[1].Text != "second" || reordered[2].Text != "first-edited" {
		t.Fatalf("unexpected queue order: %+v", reordered)
	}
	if len(reordered[1].Images) != 1 || reordered[1].Images[0].DataBase64 != "BBBB" {
		t.Fatalf("moved item lost images: %+v", reordered[1])
	}

	// Move `first-edited` (with img1) to head before Cancel/Drain test.
	if !s.MoveQueuedPrompt(q[0].ID, -5) {
		t.Fatal("clamped move to front failed")
	}
	if s.Snapshot().QueuedPrompts[0].Text != "first-edited" {
		t.Fatalf("head = %q, want first-edited", s.Snapshot().QueuedPrompts[0].Text)
	}

	// Cancel pauses queue and sets Snapshot.QueuePaused = true.
	if err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	if !s.Snapshot().QueuePaused {
		t.Fatal("expected Snapshot.QueuePaused=true after Cancel with non-empty queue")
	}
	s.applyEvent(Event{Kind: "turn_done"})
	if snap := s.Snapshot(); !snap.QueuePaused || len(snap.QueuedPrompts) != 3 {
		t.Fatalf("expected queue still paused after turn_done: paused=%v len=%d", snap.QueuePaused, len(snap.QueuedPrompts))
	}

	// DrainQueue clears QueuePaused and immediately dispatches head prompt with preserved images.
	if err := s.DrainQueue(); err != nil {
		t.Fatal(err)
	}
	snap := s.Snapshot()
	if snap.QueuePaused || len(snap.QueuedPrompts) != 2 || snap.State != StateWorking {
		t.Fatalf("DrainQueue did not dispatch head: paused=%v len=%d state=%s", snap.QueuePaused, len(snap.QueuedPrompts), snap.State)
	}
	drv.muSent.Lock()
	if len(drv.sentImgs) != 1 || len(drv.sentImgs[0]) != 1 || drv.sentImgs[0][0].DataBase64 != "AAAA" {
		drv.muSent.Unlock()
		t.Fatalf("DrainQueue did not preserve images on dispatch: %+v", drv.sentImgs)
	}
	drv.muSent.Unlock()

	// Proxy forwarding for move_queued and drain_queue.
	pb := &fakeProxyBackend{
		handler: func(req ProxyActionRequest) (*ProxyActionResult, error) {
			return &ProxyActionResult{BoolVal: true}, nil
		},
	}
	ps := NewProxySession(Snapshot{AgentID: "codex", State: StateDone, QueuePaused: true}, pb)
	if !ps.MoveQueuedPrompt("q-9", -1) {
		t.Fatal("proxy MoveQueuedPrompt returned false")
	}
	if req := pb.lastReq(); req.Action != "move_queued" || req.QueueID != "q-9" || req.IntVal != -1 {
		t.Fatalf("proxy move_queued req = %+v", req)
	}
	if err := ps.DrainQueue(); err != nil {
		t.Fatal(err)
	}
	if req := pb.lastReq(); req.Action != "drain_queue" {
		t.Fatalf("proxy drain_queue req = %+v", req)
	}
}

func TestTurnIDPerTurnMetricsCacheRingCompactionAndCost(t *testing.T) {
	// 1. EstimateTurnCostUSD checks.
	sonnetCost := EstimateTurnCostUSD("claude-sonnet-4-5-20250929", Usage{
		InputTokens:      1_000_000,
		OutputTokens:     100_000,
		CacheReadTokens:  500_000,
		CacheWriteTokens: 200_000,
	})
	// 3.0 + 1.5 + 0.15 + 0.75 = 5.40
	if math.Abs(sonnetCost-5.40) > 1e-6 {
		t.Fatalf("sonnet fallback cost = %v, want 5.40", sonnetCost)
	}
	codexCost := EstimateTurnCostUSD("gpt-5.3-codex", Usage{
		InputTokens:     1_000_000,
		OutputTokens:    100_000,
		CacheReadTokens: 1_000_000,
	})
	// 1.25 + 1.0 + 0.125 = 2.375
	if math.Abs(codexCost-2.375) > 1e-6 {
		t.Fatalf("codex fallback cost = %v, want 2.375", codexCost)
	}
	if got := EstimateTurnCostUSD("local-ollama-custom", Usage{InputTokens: 1000, OutputTokens: 500}); got != 0 {
		t.Fatalf("unknown local model cost = %v, want 0", got)
	}

	// 2. Codex TurnID stamping (live + resumed history), Entry.Metrics stamping + late upgrade,
	//    cache ring default 300s TTL, compaction count (contextCompaction + thread/compacted + Compact() dedup).
	tr := newMockPipeTransport()
	defer tr.Close()
	tr.serve(func(req map[string]any, send func(any)) {
		id := req["id"]
		switch strVal(req, "method") {
		case "initialize":
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/start":
			send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-meta"}}})
		case "model/list", "collaborationMode/list", "permissionProfile/list", "skills/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "plugin/installed":
			send(map[string]any{"id": id, "result": map[string]any{"marketplaces": []any{}}})
		case "app/installed":
			send(map[string]any{"id": id, "result": map[string]any{"apps": []any{}}})
		case "thread/compact/start":
			send(map[string]any{"id": id, "result": map[string]any{}})
			go func() {
				send(map[string]any{"method": "thread/compacted", "params": map[string]any{"threadId": "th-meta"}})
			}()
		case "turn/start":
			send(map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "turn-cx-42"}}})
			go func() {
				send(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": "th-meta", "turn": map[string]any{"id": "turn-cx-42"}}})
				send(map[string]any{"method": "item/reasoning/summaryTextDelta", "params": map[string]any{"threadId": "th-meta", "delta": "Analyzing..."}})
				time.Sleep(30 * time.Millisecond)
				send(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "th-meta", "delta": "Implemented cleanly."}})
				send(map[string]any{
					"method": "thread/tokenUsage/updated",
					"params": map[string]any{
						"threadId": "th-meta",
						"tokenUsage": map[string]any{
							"modelContextWindow": 200000,
							"total": map[string]any{
								"inputTokens":       10000,
								"outputTokens":      1000,
								"cachedInputTokens": 6000,
							},
							"last": map[string]any{"totalTokens": 11000},
						},
					},
				})
				send(map[string]any{
					"method": "item/completed",
					"params": map[string]any{
						"threadId": "th-meta",
						"item":     map[string]any{"id": "cmp-1", "type": "contextCompaction", "status": "completed"},
					},
				})
				send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "th-meta"}})
			}()
		default:
			if id != nil {
				send(map[string]any{"id": id, "result": map[string]any{}})
			}
		}
	})
	cxPreset, _ := agentcli.FindPreset("codex")
	cxSess, err := NewSessionWithTransport(context.Background(), tr, SessionOpts{
		Agent: cxPreset,
		Cwd:   `D:\repo`,
		Model: "gpt-5.3-codex",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cxSess.Close()

	if err := cxSess.SendPrompt(context.Background(), "implement feature"); err != nil {
		t.Fatal(err)
	}
	cxSnap := waitSnap(t, cxSess, func(sn Snapshot) bool {
		return sn.State == StateDone && sn.CompactionCount == 1
	}, "codex turn done with compaction")

	var foundUser, foundAssistant bool
	for _, ent := range cxSnap.Entries {
		switch ent.Kind {
		case EntryUser:
			foundUser = true
			if ent.TurnID != "turn-cx-42" {
				t.Fatalf("user entry TurnID = %q, want turn-cx-42", ent.TurnID)
			}
		case EntryAssistant:
			foundAssistant = true
			if ent.TurnID != "turn-cx-42" {
				t.Fatalf("assistant entry TurnID = %q, want turn-cx-42", ent.TurnID)
			}
			if ent.Metrics == nil || !ent.Metrics.Completed || ent.Metrics.OutputTokens != 1000 {
				t.Fatalf("assistant entry missing stamped TurnMetrics: %+v", ent.Metrics)
			}
			if ent.Metrics.CostUSD <= 0 {
				t.Fatalf("expected fallback CostUSD on assistant TurnMetrics, got %v", ent.Metrics.CostUSD)
			}
		}
	}
	if !foundUser || !foundAssistant {
		t.Fatalf("missing user/assistant entries: %+v", cxSnap.Entries)
	}
	if !cxSnap.LastCacheWriteAt.IsZero() || cxSnap.CacheTTLSeconds != 0 {
		t.Fatalf("expected no cache write timestamp & 0 TTL when unreported, got at=%v ttl=%d", cxSnap.LastCacheWriteAt, cxSnap.CacheTTLSeconds)
	}
	if cxSnap.LastCompactedAt.IsZero() || cxSnap.CompactionCount != 1 {
		t.Fatalf("expected compaction count=1, got %d at=%v", cxSnap.CompactionCount, cxSnap.LastCompactedAt)
	}
	if cxSnap.Usage.CostUSD <= 0 {
		t.Fatalf("expected fallback Usage.CostUSD > 0, got %v", cxSnap.Usage.CostUSD)
	}

	// Calling Compact() followed by thread/compacted must increment count once (to 2, not 3).
	if err := cxSess.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitSnap(t, cxSess, func(sn Snapshot) bool {
		return sn.Activity == "" && sn.CompactionCount == 2
	}, "manual Compact dedup with thread/compacted")
	time.Sleep(40 * time.Millisecond)
	if got := cxSess.Snapshot().CompactionCount; got != 2 {
		t.Fatalf("Compact() + thread/compacted double-counted: got %d, want 2", got)
	}

	// parseCodexTurns stamps TurnID on resumed history.
	parsed := parseCodexTurns([]any{
		map[string]any{
			"id": "hist-turn-7",
			"items": []any{
				map[string]any{"type": "userMessage", "content": []any{map[string]any{"text": "hi"}}},
				map[string]any{"type": "agentMessage", "text": "hello"},
			},
		},
	})
	if len(parsed) != 2 || parsed[0].TurnID != "hist-turn-7" || parsed[1].TurnID != "hist-turn-7" {
		t.Fatalf("parseCodexTurns did not preserve TurnID: %+v", parsed)
	}

	// 3. Claude driver: total_cost_usd, 1h cache tier (3600s), compact_boundary.
	clPP := NewPipePair()
	clPreset, _ := agentcli.FindPreset("claude")
	go func() {
		sc := bufio.NewScanner(clPP.ServerReader)
		wr := &lineWriter{w: clPP.ServerWriter}
		for sc.Scan() {
			var m map[string]any
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			if strVal(m, "type") == "user" {
				_ = wr.writeJSON(map[string]any{"type": "system", "subtype": "compact_boundary"})
				_ = wr.writeJSON(map[string]any{
					"type": "stream_event",
					"event": map[string]any{
						"type":  "content_block_delta",
						"delta": map[string]any{"type": "text_delta", "text": "Claude reply"},
					},
				})
				_ = wr.writeJSON(map[string]any{
					"type":            "result",
					"total_cost_usd":  0.0425,
					"duration_ms":     1200,
					"duration_api_ms": 800,
					"usage": map[string]any{
						"input_tokens":                500,
						"output_tokens":               200,
						"cache_read_input_tokens":     1000,
						"cache_creation_input_tokens": 300,
						"cache_creation": map[string]any{
							"ephemeral_1h_input_tokens": 300,
						},
					},
				})
			}
		}
	}()
	clSess, err := NewSessionWithTransport(context.Background(), clPP.Client, SessionOpts{Agent: clPreset, Cwd: `D:\repo`})
	if err != nil {
		t.Fatal(err)
	}
	defer clSess.Close()
	if err := clSess.SendPrompt(context.Background(), "hello claude"); err != nil {
		t.Fatal(err)
	}
	clSnap := waitSnap(t, clSess, func(sn Snapshot) bool { return sn.State == StateDone }, "claude result")
	if math.Abs(clSnap.Usage.CostUSD-0.0425) > 1e-6 {
		t.Fatalf("claude Usage.CostUSD = %v, want 0.0425", clSnap.Usage.CostUSD)
	}
	if clSnap.CacheTTLSeconds != 3600 || clSnap.LastCacheWriteAt.IsZero() {
		t.Fatalf("claude 1h cache tier = ttl:%d at:%v, want 3600", clSnap.CacheTTLSeconds, clSnap.LastCacheWriteAt)
	}
	if clSnap.CompactionCount != 1 {
		t.Fatalf("claude compact_boundary CompactionCount = %d, want 1", clSnap.CompactionCount)
	}
	if clSnap.Metrics == nil || math.Abs(clSnap.Metrics.CostUSD-0.0425) > 1e-6 {
		t.Fatalf("claude TurnMetrics.CostUSD = %+v, want 0.0425", clSnap.Metrics)
	}

	// 4. Pi driver: cost parsing (object & float) + compact response without double-counting.
	piPP := NewPipePair()
	piPreset, _ := agentcli.FindPreset("pi")
	go func() {
		sc := bufio.NewScanner(piPP.ServerReader)
		wr := &lineWriter{w: piPP.ServerWriter}
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			switch strVal(cmd, "type") {
			case "get_state":
				_ = wr.writeJSON(map[string]any{
					"id": strVal(cmd, "id"), "type": "response", "command": "get_state", "success": true,
					"data": map[string]any{"sessionId": "pi-cost-1"},
				})
			case "get_session_stats":
				_ = wr.writeJSON(map[string]any{
					"id": strVal(cmd, "id"), "type": "response", "command": "get_session_stats", "success": true,
					"data": map[string]any{
						"cost":   0.015,
						"tokens": map[string]any{"input": 300, "output": 100, "cacheRead": 500},
					},
				})
			case "prompt":
				_ = wr.writeJSON(map[string]any{"type": "turn_start", "turnId": "pi-t1"})
				_ = wr.writeJSON(map[string]any{
					"type":                  "message_update",
					"assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "Pi answer"},
				})
				_ = wr.writeJSON(map[string]any{
					"type": "turn_end",
					"message": map[string]any{
						"usage": map[string]any{
							"input": 300, "output": 100, "cacheRead": 500,
							"cost": map[string]any{"total": 0.015},
						},
					},
				})
				_ = wr.writeJSON(map[string]any{"type": "agent_end"})
			case "compact":
				_ = wr.writeJSON(map[string]any{"id": strVal(cmd, "id"), "type": "response", "command": "compact", "success": true})
			}
		}
	}()
	piSess, err := NewSessionWithTransport(context.Background(), piPP.Client, SessionOpts{Agent: piPreset, Cwd: `D:\repo`})
	if err != nil {
		t.Fatal(err)
	}
	defer piSess.Close()
	if err := piSess.SendPrompt(context.Background(), "hello pi"); err != nil {
		t.Fatal(err)
	}
	piSnap := waitSnap(t, piSess, func(sn Snapshot) bool { return sn.State == StateDone }, "pi turn done")
	if math.Abs(piSnap.Usage.CostUSD-0.015) > 1e-6 {
		t.Fatalf("pi Usage.CostUSD = %v, want 0.015", piSnap.Usage.CostUSD)
	}
	if err := piSess.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitSnap(t, piSess, func(sn Snapshot) bool { return sn.Activity == "" && sn.CompactionCount == 1 }, "pi compact")

	// 5. HistoryStore SavedSession preserves usage & cost fields.
	hs := NewHistoryStore(filepath.Join(t.TempDir(), "sessions.json"))
	hs.Record(SavedSession{
		AgentID:         "claude",
		SessionID:       "cost-s1",
		Cwd:             `D:\repo`,
		Title:           "Cost tracking test",
		MessageCount:    4,
		InputTokens:     5000,
		OutputTokens:    1200,
		CacheReadTokens: 3000,
		CostUSD:         0.123,
	})
	// Re-recording with 0 usage fields must preserve previously recorded max usage/cost.
	hs.Record(SavedSession{
		AgentID:   "claude",
		SessionID: "cost-s1",
		Cwd:       `D:\repo`,
		Title:     "Cost tracking test updated",
	})
	reloaded := NewHistoryStore(hs.path)
	list := reloaded.listWithHome("claude", "local", `D:\repo`, "", 10)
	if len(list) != 1 || list[0].InputTokens != 5000 || list[0].OutputTokens != 1200 || list[0].CacheReadTokens != 3000 || math.Abs(list[0].CostUSD-0.123) > 1e-6 {
		t.Fatalf("SavedSession usage/cost lost across reload: %+v", list)
	}
}

func TestSessionArtifactsStoreAndProxy(t *testing.T) {
	s := NewDemoSession(Snapshot{AgentID: "codex", State: StateIdle})
	changes := 0
	s.OnChange(func() { changes++ })

	// Create v1 artifact.
	rev0 := s.Rev()
	a1 := s.UpsertArtifact("arch-doc", "Architecture Spec", "md", "", "# v1\nInitial draft", "Initial version")
	if a1.ID != "arch-doc" || a1.Kind != ArtifactMarkdown || a1.Version != 1 || len(a1.Versions) != 1 {
		t.Fatalf("unexpected v1 artifact: %+v", a1)
	}
	if s.Rev() <= rev0 || changes == 0 {
		t.Fatal("UpsertArtifact did not bump Rev / notifyChange")
	}

	// Upsert same ID appends v2 while keeping v1 history.
	a2 := s.UpsertArtifact("arch-doc", "", "", "", "# v2\nUpdated draft", "Added caching")
	if a2.Version != 2 || len(a2.Versions) != 2 || a2.Title != "Architecture Spec" || a2.Versions[0].Content != "# v1\nInitial draft" || a2.Versions[1].Summary != "Added caching" {
		t.Fatalf("unexpected v2 artifact: %+v", a2)
	}

	// Second artifact with diagram alias + auto ID.
	d1 := s.UpsertArtifact("", "Flow", "mermaid", "mermaid", "flowchart TD\nA-->B", "")
	if d1.ID == "" || d1.Kind != ArtifactDiagram || d1.Version != 1 {
		t.Fatalf("unexpected diagram artifact: %+v", d1)
	}

	if s.Meta().ArtifactCount != 2 {
		t.Fatalf("Meta.ArtifactCount = %d, want 2", s.Meta().ArtifactCount)
	}

	// Add & resolve annotation.
	if _, ok := s.AddArtifactAnnotation("missing", 1, "", "note"); ok {
		t.Fatal("expected false for missing artifact")
	}
	if _, ok := s.AddArtifactAnnotation("arch-doc", 1, "", "   "); ok {
		t.Fatal("expected false for empty annotation comment")
	}
	ann, ok := s.AddArtifactAnnotation("arch-doc", 2, "Updated draft", "Clarify cache TTL")
	if !ok || ann.ID == "" || ann.Line != 2 || ann.Quote != "Updated draft" || ann.Resolved {
		t.Fatalf("unexpected annotation: %+v ok=%v", ann, ok)
	}
	if !s.ResolveArtifactAnnotation("arch-doc", ann.ID) {
		t.Fatal("ResolveArtifactAnnotation returned false")
	}
	if s.ResolveArtifactAnnotation("arch-doc", "missing-ann") {
		t.Fatal("expected false for missing annotation")
	}

	// Deep-clone isolation on both Artifacts() and Snapshot().Artifacts.
	arts := s.Artifacts()
	if len(arts) != 2 || len(arts[0].Annotations) != 1 || !arts[0].Annotations[0].Resolved {
		t.Fatalf("unexpected Artifacts(): %+v", arts)
	}
	arts[0].Versions[0].Content = "MUTATED"
	arts[0].Annotations[0].Comment = "MUTATED"
	snap := s.Snapshot()
	if snap.Artifacts[0].Versions[0].Content != "# v1\nInitial draft" || snap.Artifacts[0].Annotations[0].Comment != "Clarify cache TTL" {
		t.Fatalf("Snapshot.Artifacts was mutated via Artifacts() return slice: %+v", snap.Artifacts[0])
	}

	// Proxy forwarding for artifact actions.
	pb := &fakeProxyBackend{
		handler: func(req ProxyActionRequest) (*ProxyActionResult, error) {
			switch req.Action {
			case "upsert_artifact":
				cp := *req.Artifact
				cp.Version = 1
				return &ProxyActionResult{Artifact: &cp}, nil
			case "add_artifact_annotation":
				return &ProxyActionResult{
					BoolVal:    true,
					Annotation: &ArtifactAnnotation{ID: "ann-p1", Line: req.IntVal, Quote: req.Quote, Comment: req.Text},
				}, nil
			case "resolve_artifact_annotation":
				return &ProxyActionResult{BoolVal: true}, nil
			}
			return &ProxyActionResult{}, nil
		},
	}
	ps := NewProxySession(Snapshot{AgentID: "claude", State: StateIdle}, pb)
	pa := ps.UpsertArtifact("doc-p", "Doc", ArtifactHTML, "html", "<h1>Hi</h1>", "v1")
	if pa.ID != "doc-p" || pb.lastReq().Action != "upsert_artifact" {
		t.Fatalf("proxy upsert_artifact failed: art=%+v req=%+v", pa, pb.lastReq())
	}
	pann, ok := ps.AddArtifactAnnotation("doc-p", 10, "<h1>", "Check heading")
	if !ok || pann.ID != "ann-p1" || pb.lastReq().Action != "add_artifact_annotation" || pb.lastReq().IntVal != 10 {
		t.Fatalf("proxy add_artifact_annotation failed: ann=%+v ok=%v req=%+v", pann, ok, pb.lastReq())
	}
	if !ps.ResolveArtifactAnnotation("doc-p", "ann-p1") || pb.lastReq().Action != "resolve_artifact_annotation" || pb.lastReq().AnnotationID != "ann-p1" {
		t.Fatalf("proxy resolve_artifact_annotation failed: req=%+v", pb.lastReq())
	}
}

type kettuFakeSSHStarter struct {
	mu      sync.Mutex
	scripts []string
}

func (f *kettuFakeSSHStarter) StartExec(script string) (io.WriteCloser, io.Reader, io.Reader, func() error, func() error, error) {
	f.mu.Lock()
	f.scripts = append(f.scripts, script)
	f.mu.Unlock()
	return nopWriteCloser{io.Discard}, strings.NewReader(""), strings.NewReader(""), func() error { return nil }, func() error { return nil }, nil
}

func TestExtraEnvForwardingAndMerge(t *testing.T) {
	merged := mergeEnv(
		[]string{"GOTTA_HOST=old", "KEEP=1"},
		[]string{"GOTTA_HOST=new", "GOTTA_SESSION=sess-42", "INVALID_NO_EQ"},
	)
	gotMap := map[string]string{}
	for _, kv := range merged {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			gotMap[k] = v
		}
	}
	if gotMap["GOTTA_HOST"] != "new" || gotMap["GOTTA_SESSION"] != "sess-42" || gotMap["KEEP"] != "1" {
		t.Fatalf("mergeEnv unexpected: %+v", gotMap)
	}

	script := buildPosixAgentExecScriptWithEnv(
		[]string{"codex", "app-server"},
		"~/repo",
		[]string{
			"GOTTA_SERVER=http://127.0.0.1:7777",
			"GOTTA_HOST=local",
			"GOTTA_SESSION=s-1",
			"GOTTA_AGENT=codex",
			"QUOTED=it's fine",
			"PATH=/ignored",
			"BAD-KEY=ignored",
		},
	)
	for _, want := range []string{
		`export GOTTA_SERVER='http://127.0.0.1:7777';`,
		`export GOTTA_HOST='local';`,
		`export GOTTA_SESSION='s-1';`,
		`export GOTTA_AGENT='codex';`,
		`export QUOTED='it'\''s fine';`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("POSIX exec script missing %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "BAD-KEY") || strings.Contains(script, "export PATH='/ignored'") {
		t.Fatalf("POSIX exec script exported invalid/PATH key:\n%s", script)
	}

	// Verify SSHStarter receives ExtraEnv via SpawnTransport.
	preset, _ := agentcli.FindPreset("codex")
	starter := &kettuFakeSSHStarter{}
	tr, err := SpawnTransport(context.Background(), SessionOpts{
		Agent:      preset,
		TargetID:   "ssh:devbox",
		Cwd:        "/srv/app",
		SSHStarter: starter,
		ExtraEnv:   []string{"GOTTA_SERVER=http://127.0.0.1:8080", "GOTTA_AGENT=codex"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = tr.Close()
	if len(starter.scripts) != 1 || !strings.Contains(starter.scripts[0], "GOTTA_SERVER") || !strings.Contains(starter.scripts[0], "GOTTA_AGENT") {
		t.Fatalf("SSHStarter did not receive ExtraEnv: %v", starter.scripts)
	}
}
