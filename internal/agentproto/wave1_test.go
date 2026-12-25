package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

type fakeSteerDriver struct {
	mu           sync.Mutex
	steerErr     error
	steered      []string
	sent         []string
	canceled     int
	approved     []struct{ id, opt string }
	approvedAllow []bool
}

func (f *fakeSteerDriver) Name() string { return "fake-steer" }
func (f *fakeSteerDriver) Start(_ context.Context, _ Transport, _ SessionOpts, emit func(Event)) error {
	emit(Event{Kind: "state", State: StateIdle})
	return nil
}
func (f *fakeSteerDriver) SendPrompt(_ context.Context, text string) error {
	f.mu.Lock()
	f.sent = append(f.sent, text)
	f.mu.Unlock()
	return nil
}
func (f *fakeSteerDriver) SendSteer(_ context.Context, text string, _ []ImageBlock) error {
	f.mu.Lock()
	err := f.steerErr
	if err == nil {
		f.steered = append(f.steered, text)
	}
	f.mu.Unlock()
	return err
}
func (f *fakeSteerDriver) RespondApproval(_ context.Context, id, opt string, allow bool) error {
	f.mu.Lock()
	f.approved = append(f.approved, struct{ id, opt string }{id, opt})
	f.approvedAllow = append(f.approvedAllow, allow)
	f.mu.Unlock()
	return nil
}
func (f *fakeSteerDriver) Cancel(_ context.Context) error {
	f.mu.Lock()
	f.canceled++
	f.mu.Unlock()
	return nil
}
func (f *fakeSteerDriver) Close() error { return nil }

func newFakeSession(drv *fakeSteerDriver, caps Capabilities, cwd string) *Session {
	s := &Session{
		driver:      drv,
		toolIdx:     map[string]int{},
		lastRuleCwd: normalizeRuleCwd(cwd),
		snap: Snapshot{
			AgentID:      "fake",
			AgentName:    "Fake",
			Protocol:     drv.Name(),
			Cwd:          cwd,
			State:        StateIdle,
			Capabilities: caps,
		},
	}
	return s
}

func TestQueueCapEditSteerRollbackAndCancelSuppress(t *testing.T) {
	// Register a temporary protocol whose EffectiveCapabilities().Steer is true,
	// while Session.snap.Capabilities is left zero to verify EffectiveCapabilities is used.
	const protoID = "test-eff-steer"
	RegisterProtocol(ProtocolSpec{
		ID:    protoID,
		Badge: protoID,
		Capabilities: Capabilities{
			Permission: PermissionToggle,
			Steer:      true,
		},
	})

	drv := &fakeSteerDriver{}
	s := &Session{
		driver:  drv,
		toolIdx: map[string]int{},
		snap: Snapshot{
			AgentID:   "fake",
			AgentName: "Fake",
			Protocol:  protoID,
			Cwd:       `D:\repo`,
			State:     StateIdle,
		},
	}
	ctx := context.Background()
	if err := s.SendPrompt(ctx, "first"); err != nil {
		t.Fatal(err)
	}

	// EffectiveCapabilities().Steer is true even though raw Capabilities is zero.
	drv.steerErr = errors.New("steer rejected")
	before := len(s.Snapshot().Entries)
	if err := s.SendPromptWithOptions(ctx, "bad steer", nil, true); err == nil {
		t.Fatal("expected steer error")
	}
	if got := len(s.Snapshot().Entries); got != before {
		t.Fatalf("failed steer should roll back EntryUser: got %d entries, want %d", got, before)
	}

	// Queue cap at MaxQueuedPrompts (10).
	for i := 0; i < MaxQueuedPrompts; i++ {
		if err := s.SendPromptWithOptions(ctx, "q-item", nil, false); err != nil {
			t.Fatalf("queue item %d failed: %v", i, err)
		}
	}
	if err := s.SendPromptWithOptions(ctx, "overflow", nil, false); err == nil {
		t.Fatal("expected error when queue exceeds MaxQueuedPrompts")
	}

	// EditQueuedPrompt updates text.
	q := s.Snapshot().QueuedPrompts
	if err := s.EditQueuedPrompt(q[1].ID, "edited-second"); err != nil {
		t.Fatal(err)
	}
	if got := s.Snapshot().QueuedPrompts[1].Text; got != "edited-second" {
		t.Fatalf("edited text = %q, want edited-second", got)
	}

	// SteerQueuedPrompt failure rolls back entry and puts prompt at front of queue.
	if err := s.SteerQueuedPrompt(q[1].ID); err == nil {
		t.Fatal("expected SteerQueuedPrompt error")
	}
	if front := s.Snapshot().QueuedPrompts[0]; front.ID != q[1].ID || front.Text != "edited-second" {
		t.Fatalf("failed SteerQueuedPrompt should restore to front: %+v", front)
	}

	// SteerQueuedPrompt succeeds when steer error clears.
	drv.steerErr = nil
	if err := s.SteerQueuedPrompt(q[1].ID); err != nil {
		t.Fatal(err)
	}
	drv.mu.Lock()
	if len(drv.steered) != 1 || drv.steered[0] != "edited-second" {
		drv.mu.Unlock()
		t.Fatalf("expected steered=['edited-second'], got %v", drv.steered)
	}
	drv.mu.Unlock()

	// Cancel suppresses auto-flush on turn_done.
	if err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	remaining := len(s.Snapshot().QueuedPrompts)
	s.applyEvent(Event{Kind: "turn_done"})
	if got := len(s.Snapshot().QueuedPrompts); got != remaining {
		t.Fatalf("turn_done after Cancel auto-flushed queue: got %d, want %d", got, remaining)
	}
	// Next explicit user send clears cancelSuppressFlush.
	if err := s.SendPrompt(ctx, "after cancel"); err != nil {
		t.Fatal(err)
	}
	s.applyEvent(Event{Kind: "turn_done"})
	waitSnap(t, s, func(sn Snapshot) bool { return len(sn.QueuedPrompts) == remaining-1 }, "queue flushed after explicit send")
}

func TestClassifyApprovalRisk(t *testing.T) {
	cases := []struct {
		tool, sum, det string
		wantRisk       string
		wantDestr      bool
	}{
		{"bash", "rm -rf build", "", RiskDestructive, true},
		{"shell", "git reset --hard HEAD~1", "", RiskDestructive, true},
		{"shell", "git push --force origin main", "", RiskDestructive, true},
		{"sql", "DROP TABLE users;", "", RiskDestructive, true},
		{"powershell", "Remove-Item -Recurse -Force ./tmp", "", RiskDestructive, true},
		{"cmd", "del /f /q foo.txt", "", RiskDestructive, true},
		{"bash", "dd if=/dev/zero of=/dev/sda", "", RiskDestructive, true},
		{"bash", "mkfs.ext4 /dev/sdb1", "", RiskDestructive, true},
		{"bash", "chmod 777 /var/app", "", RiskDestructive, true},
		{"write", "write config", "/etc/passwd", RiskDestructive, true},
		{"edit", "add helper function", "func add() {}", RiskHigh, false},
		{"bash", "go test ./...", "", RiskHigh, false},
		{"read_file", "read main.go", "add note", RiskLow, false},
		{"search", "grep foo", "", RiskLow, false},
		{"mcp_tool", "custom action", "", RiskMedium, false},
	}
	for _, tc := range cases {
		risk, destr := ClassifyApprovalRisk(tc.tool, tc.sum, tc.det)
		if risk != tc.wantRisk || destr != tc.wantDestr {
			t.Errorf("ClassifyApprovalRisk(%q, %q, %q) = (%q, %v), want (%q, %v)",
				tc.tool, tc.sum, tc.det, risk, destr, tc.wantRisk, tc.wantDestr)
		}
	}
}

func TestPerDirectoryAllowAlwaysRulesAndDestructiveAlwaysPrompts(t *testing.T) {
	drv := &fakeSteerDriver{}
	s := newFakeSession(drv, Capabilities{Permission: PermissionToggle}, `D:\projA`)

	// Receive non-destructive bash approval and choose Allow Always.
	s.applyEvent(Event{
		Kind:       "approval_request",
		ApprovalID: "a-1",
		ToolName:   "bash",
		Text:       "Run go test",
		Command:    "go test ./...",
		Options: []ApprovalOption{
			{ID: "once", Label: "Allow", Kind: "allow_once"},
			{ID: "always", Label: "Allow Always", Kind: "allow_always"},
			{ID: "deny", Label: "Deny", Kind: "reject"},
		},
	})
	if err := s.RespondApproval("a-1", "always", "Allow Always", true); err != nil {
		t.Fatal(err)
	}
	if !s.AllowAlwaysRule(`d:/proja/`, "bash:go test") {
		t.Fatalf("expected normalized per-dir Allow Always rule 'bash:go test' recorded, got %+v", s.AllowAlwaysRules())
	}
	if s.AllowAlwaysRule(`d:/proja/`, "bash") {
		t.Fatal("tightened approvalToolKey must not record wildcard 'bash' rule")
	}

	// Next non-destructive matching `go test` request is auto-approved.
	s.applyEvent(Event{
		Kind:       "approval_request",
		ApprovalID: "a-2",
		ToolName:   "bash",
		Text:       "Run go test pkg",
		Command:    "go test ./internal/agentproto",
		Options: []ApprovalOption{
			{ID: "once", Label: "Allow", Kind: "allow_once"},
			{ID: "deny", Label: "Deny", Kind: "reject"},
		},
	})
	if s.Snapshot().PendingApproval != nil {
		t.Fatal("expected non-destructive matching approval to auto-approve")
	}

	// Unrelated subcommand (`go vet`) must NOT auto-approve under `bash:go test`.
	s.applyEvent(Event{
		Kind:       "approval_request",
		ApprovalID: "a-2b",
		ToolName:   "bash",
		Text:       "Run go vet",
		Command:    "go vet ./...",
		Options: []ApprovalOption{
			{ID: "once", Label: "Allow", Kind: "allow_once"},
			{ID: "deny", Label: "Deny", Kind: "reject"},
		},
	})
	if pa := s.Snapshot().PendingApproval; pa == nil || pa.ApprovalID != "a-2b" {
		t.Fatalf("unrelated command 'go vet' must prompt instead of auto-approving under 'bash:go test': %+v", pa)
	}
	_ = s.RespondApproval("a-2b", "once", "Allow", true)

	// Destructive bash request MUST still prompt despite Allow Always rule!
	s.applyEvent(Event{
		Kind:       "approval_request",
		ApprovalID: "a-3",
		ToolName:   "bash",
		Text:       "Delete everything",
		Command:    "rm -rf /",
		Options: []ApprovalOption{
			{ID: "once", Label: "Allow", Kind: "allow_once"},
			{ID: "always", Label: "Allow Always", Kind: "allow_always"},
			{ID: "deny", Label: "Deny", Kind: "reject"},
		},
	})
	pa := s.Snapshot().PendingApproval
	if pa == nil || !pa.Destructive || pa.RiskLevel != RiskDestructive {
		t.Fatalf("destructive request must prompt with risk metadata: %+v", pa)
	}
	// Responding Allow Always to destructive op must NOT record a rule.
	s.ClearAllowAlways()
	_ = s.RespondApproval("a-3", "always", "Allow Always", true)
	if s.AllowAlwaysRule(`D:\projA`, "bash:rm") || s.AllowAlwaysRule(`D:\projA`, "bash") {
		t.Fatal("destructive op must never record Allow Always rule")
	}

	// Changing Cwd clears cached rules.
	s.RecordAllowAlways(`D:\projA`, "bash:go test")
	s.SetCwd(`D:\projB`)
	if s.AllowAlwaysRule(`D:\projA`, "bash:go test") || s.AllowAlwaysRule(`D:\projB`, "bash:go test") {
		t.Fatal("SetCwd should clear cached Allow Always rules")
	}
}

func TestACPExtractRawInputAndResolveAllowOptionID(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("opencode")
	gotOptID := make(chan string, 1)

	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var env rpcEnvelope
			if json.Unmarshal(sc.Bytes(), &env) != nil {
				continue
			}
			switch env.Method {
			case "initialize":
				_ = wr.writeJSON(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				_ = wr.writeJSON(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{"sessionId": "acp-r-1"}})
			case "session/prompt":
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      77,
					"method":  "session/request_permission",
					"params": map[string]any{
						"toolCall": map[string]any{
							"title": "Edit main.go",
							"kind":  "edit",
							"rawInput": map[string]any{
								"path":    "main.go",
								"oldText": "oldLine",
								"newText": "newLine",
							},
						},
						"options": []map[string]any{
							{"optionId": "opt_allow_1", "name": "Allow Once", "kind": "allow_once"},
							{"optionId": "opt_reject", "name": "Reject", "kind": "reject"},
						},
					},
				})
			default:
				if env.Method == "" && string(env.ID) == "77" {
					var res struct {
						Outcome struct {
							OptionID string `json:"optionId"`
						} `json:"outcome"`
					}
					_ = json.Unmarshal(env.Result, &res)
					gotOptID <- res.Outcome.OptionID
				}
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{Agent: preset, Cwd: `D:\repo`})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	_ = sess.SendPrompt(ctx, "edit main.go")

	snap := waitSnap(t, sess, func(sn Snapshot) bool { return sn.PendingApproval != nil }, "acp permission")
	pa := snap.PendingApproval
	if pa.TargetPath != "main.go" || !strings.Contains(pa.DiffText, "- oldLine") || !strings.Contains(pa.DiffText, "+ newLine") {
		t.Fatalf("expected rawInput path/diff populated: %+v", pa)
	}
	if pa.RiskLevel != RiskHigh || pa.Destructive {
		t.Fatalf("unexpected risk: %s/%v", pa.RiskLevel, pa.Destructive)
	}
	// Passing empty optionID with allow=true must resolve opt_allow_1.
	if err := sess.RespondApproval(pa.ApprovalID, "", "Allow", true); err != nil {
		t.Fatal(err)
	}
	select {
	case oid := <-gotOptID:
		if oid != "opt_allow_1" {
			t.Fatalf("resolved optionId = %q, want opt_allow_1", oid)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ACP permission response")
	}
}

func TestCodexFileChangeAcceptForSessionCancelRaceAndMCP(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("codex")
	gotDecision := make(chan string, 1)
	gotInterrupt := make(chan string, 1)
	gotMCP := make(chan map[string]any, 1)
	releaseTurnStart := make(chan struct{})

	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var env rpcEnvelope
			if json.Unmarshal(sc.Bytes(), &env) != nil {
				continue
			}
			switch env.Method {
			case "initialize":
				_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{}})
			case "thread/start":
				var p map[string]any
				_ = json.Unmarshal(env.Params, &p)
				if cfg := mapVal(p, "config"); cfg != nil {
					gotMCP <- mapVal(cfg, "mcp_servers")
				}
				_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{"thread": map[string]any{"id": "thr-c1"}}})
				_ = wr.writeJSON(map[string]any{
					"id":     55,
					"method": "item/fileChange/requestApproval",
					"params": map[string]any{
						"reason":    "Update config",
						"grantRoot": `D:\repo`,
						"networkApprovalContext": map[string]any{
							"host": "api.example.com",
						},
						"changes": []map[string]any{
							{"path": `D:\repo\app.go`, "diff": "@@ -1 +1 @@\n-old\n+new"},
						},
					},
				})
			case "turn/start":
				<-releaseTurnStart
				_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{"turn": map[string]any{"id": "turn-race-1"}}})
			case "turn/interrupt":
				var p map[string]any
				_ = json.Unmarshal(env.Params, &p)
				gotInterrupt <- strVal(p, "turnId")
				_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{}})
			default:
				if env.Method == "" && string(env.ID) == "55" {
					var res struct {
						Decision string `json:"decision"`
					}
					_ = json.Unmarshal(env.Result, &res)
					gotDecision <- res.Decision
					_ = wr.writeJSON(map[string]any{"method": "turn/completed", "params": map[string]any{}})
				}
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{
		Agent: preset,
		Cwd:   `D:\repo`,
		MCPServers: []map[string]any{
			{"name": "gotta-hub", "type": "http", "url": "http://127.0.0.1:9999/mcp"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	select {
	case mcp := <-gotMCP:
		if mcp == nil || mcp["gotta-hub"] == nil {
			t.Fatalf("expected codex thread/start config.mcp_servers gotta-hub, got %+v", mcp)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for codex MCP config")
	}

	snap := waitSnap(t, sess, func(sn Snapshot) bool { return sn.PendingApproval != nil }, "codex fileChange approval")
	pa := snap.PendingApproval
	if !strings.Contains(pa.DiffText, "+new") || !strings.Contains(pa.ToolDetail, "grantRoot") || !strings.Contains(pa.ToolDetail, "api.example.com") {
		t.Fatalf("missing codex fileChange metadata: %+v", pa)
	}
	if err := sess.RespondApproval(pa.ApprovalID, "acceptForSession", "Allow Always", true); err != nil {
		t.Fatal(err)
	}
	if d := <-gotDecision; d != "acceptForSession" {
		t.Fatalf("codex decision = %q, want acceptForSession", d)
	}
	waitSnap(t, sess, func(sn Snapshot) bool { return sn.State == StateDone }, "codex idle before cancel race test")

	// Cancel race: call Cancel while turn/start hasn't returned turnID yet.
	sendDone := make(chan error, 1)
	go func() {
		sendDone <- sess.SendPrompt(ctx, "slow turn")
	}()
	time.Sleep(40 * time.Millisecond)
	if err := sess.Cancel(); err != nil {
		t.Fatal(err)
	}
	close(releaseTurnStart)
	if err := <-sendDone; err != nil {
		t.Fatal(err)
	}
	select {
	case tid := <-gotInterrupt:
		if tid != "turn-race-1" {
			t.Fatalf("turn/interrupt turnId = %q, want turn-race-1", tid)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for deferred turn/interrupt")
	}
}

func TestClaudeRespondApprovalUpdatedInputAndListSessions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	projDir := filepath.Join(home, ".claude", "projects", "demo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jsonl := `{"type":"user","sessionId":"cl-hist-1","cwd":"D:/repo","message":{"role":"user","content":"fix bug"}}` + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "cl-hist-1.jsonl"), []byte(jsonl), 0o644); err != nil {
		t.Fatal(err)
	}

	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("claude")
	gotResp := make(chan map[string]any, 2)

	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var m map[string]any
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			switch strVal(m, "type") {
			case "user":
				_ = wr.writeJSON(map[string]any{
					"type":       "control_request",
					"request_id": "cr-allow",
					"request":    map[string]any{"tool_name": "Bash", "input": map[string]any{"command": "go test"}},
				})
				_ = wr.writeJSON(map[string]any{
					"type":       "control_request",
					"request_id": "cr-deny",
					"request":    map[string]any{"tool_name": "Bash", "input": map[string]any{"command": "rm -rf /"}},
				})
			case "control_response":
				gotResp <- mapVal(mapVal(m, "response"), "response")
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{Agent: preset, Cwd: `D:\repo`})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// ListSessions uses Claude transcript scanner.
	list := sess.ListRemoteSessions(ctx)
	if len(list) != 1 || list[0].SessionID != "cl-hist-1" {
		t.Fatalf("claude ListRemoteSessions = %+v, want cl-hist-1", list)
	}

	_ = sess.SendPrompt(ctx, "test")
	waitSnap(t, sess, func(sn Snapshot) bool { return sn.PendingApproval != nil }, "claude control_request")
	_ = sess.RespondApproval("cr-allow", "allow_always", "Allow Always", true)
	r1 := <-gotResp
	if strVal(r1, "behavior") != "allow" || mapVal(r1, "updatedInput") == nil || len(sliceVal(r1, "updatedPermissions")) == 0 {
		t.Fatalf("expected updatedInput + updatedPermissions in allow_always response: %+v", r1)
	}
	_ = sess.RespondApproval("cr-deny", "deny", "Deny", false)
	r2 := <-gotResp
	if strVal(r2, "behavior") != "deny" || strVal(r2, "message") == "" {
		t.Fatalf("expected deny message in response: %+v", r2)
	}
}

func TestPiMCPEnvAndForkContext(t *testing.T) {
	preset, _ := agentcli.FindPreset("pi")
	env := sessionExtraEnv(SessionOpts{
		Agent: preset,
		MCPServers: []map[string]any{
			{"name": "gotta-hub", "type": "http", "url": "http://127.0.0.1:8080"},
		},
	})
	found := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "GOTTA_MCP_SERVERS=") && strings.Contains(kv, "gotta-hub") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected GOTTA_MCP_SERVERS in pi-rpc env: %v", env)
	}

	snap := Snapshot{
		SessionID:       "sess-parent",
		ParentSessionID: "sess-grandparent",
		AgentName:       "Pi",
		Cwd:             `D:\repo`,
		Entries: []Entry{
			{ID: "u-1", Kind: EntryUser, Text: "inspect auth"},
			{ID: "tc-1", Kind: EntryToolCall, ToolName: "edit", ToolStatus: "completed", TargetPath: "auth.go", ToolDetail: "updated token check"},
			{ID: "a-1", Kind: EntryAssistant, Text: "Done with auth."},
			{ID: "u-2", Kind: EntryUser, Text: "should not appear in fork"},
		},
	}
	fork := NewDemoSession(snap).BuildForkContext("a-1")
	for _, want := range []string{"<session-fork>", "sess-parent", "auth.go", "inspect auth", "Done with auth.", "Summary: 1 user message(s), 1 assistant message(s), 1 tool call(s)."} {
		if !strings.Contains(fork, want) {
			t.Fatalf("fork context missing %q:\n%s", want, fork)
		}
	}
	if strings.Contains(fork, "should not appear") {
		t.Fatalf("fork context included entry after upToEntryID:\n%s", fork)
	}
	if got := NewDemoSession(snap).BuildForkContext("missing-id"); got != "" {
		t.Fatalf("expected empty fork context for unknown entry ID, got %q", got)
	}
}
