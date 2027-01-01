package workspace

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/daemon"
	"gotta/internal/i18n"
	"gotta/internal/settings"
	"gotta/internal/termview"
)

type fakeRecoveryDriver struct {
	mu          sync.Mutex
	emit        func(agentproto.Event)
	prompts     []string
	sessionFile string
}

func (f *fakeRecoveryDriver) Name() string { return "Pi RPC" }
func (f *fakeRecoveryDriver) Start(_ context.Context, _ agentproto.Transport, _ agentproto.SessionOpts, emit func(agentproto.Event)) error {
	f.mu.Lock()
	f.emit = emit
	sf := f.sessionFile
	f.mu.Unlock()
	if sf != "" {
		emit(agentproto.Event{Kind: "session_file", SessionFile: sf})
	}
	emit(agentproto.Event{Kind: "state", State: agentproto.StateIdle})
	return nil
}
func (f *fakeRecoveryDriver) SendPrompt(_ context.Context, text string) error {
	f.mu.Lock()
	f.prompts = append(f.prompts, text)
	emit := f.emit
	f.mu.Unlock()
	go func() {
		emit(agentproto.Event{Kind: "state", State: agentproto.StateWorking})
		emit(agentproto.Event{Kind: "text_delta", Text: "recovered:" + text})
		emit(agentproto.Event{Kind: "turn_done"})
	}()
	return nil
}
func (f *fakeRecoveryDriver) RespondApproval(context.Context, string, string, bool) error { return nil }
func (f *fakeRecoveryDriver) Cancel(context.Context) error                                { return nil }
func (f *fakeRecoveryDriver) Close() error                                                { return nil }

func TestSessionClosedAndRemoteHostHelpers(t *testing.T) {
	// isSessionClosedErr matrix
	for _, wantMatch := range []string{
		"agentproto: session closed",
		"AGENTPROTO: SESSION CLOSED",
		"session closed before form response",
		"wrapped: agentproto: session closed",
	} {
		if !isSessionClosedErr(errors.New(wantMatch)) {
			t.Fatalf("isSessionClosedErr(%q) = false, want true", wantMatch)
		}
	}
	for _, wantNoMatch := range []string{
		"context deadline exceeded",
		`agent "ag-1234" not found`,
		"rate limit exceeded",
		"ssh: not connected",
	} {
		if isSessionClosedErr(errors.New(wantNoMatch)) {
			t.Fatalf("isSessionClosedErr(%q) = true, want false", wantNoMatch)
		}
	}
	if isSessionClosedErr(nil) {
		t.Fatal("isSessionClosedErr(nil) = true, want false")
	}

	// leafMatchesRemoteHost matrix (including exact host boundary vs prefix)
	w := newWS(t)
	defer w.CloseSources()
	apHost := NewAgentSessionPane(w, agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi"}), LaunchAgentRequest{
		AgentID:  "pi",
		TargetID: "ssh:dgx-head",
	})
	apPrefix := NewAgentSessionPane(w, agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi"}), LaunchAgentRequest{
		AgentID:  "pi",
		TargetID: "ssh:dgx-head-2",
	})
	cases := []struct {
		name string
		node *PaneNode
		host string
		want bool
	}{
		{"nil node", nil, "dgx-head", false},
		{"empty host", &PaneNode{DaemonHost: "dgx-head"}, "", false},
		{"local host", &PaneNode{DaemonHost: "local"}, "local", false},
		{"DaemonHost match", &PaneNode{DaemonHost: "dgx-head"}, "dgx-head", true},
		{"TargetID fallback match", &PaneNode{TargetID: "ssh:dgx-head"}, "dgx-head", true},
		{"AgentPane TargetID fallback match", &PaneNode{Leaf: apHost}, "dgx-head", true},
		{"different host no match", &PaneNode{DaemonHost: "other", TargetID: "ssh:other"}, "dgx-head", false},
		{"prefix host must not match", &PaneNode{DaemonHost: "dgx-head-2", TargetID: "ssh:dgx-head-2", Leaf: apPrefix}, "dgx-head", false},
		{"local target no match", &PaneNode{TargetID: "local"}, "dgx-head", false},
	}
	for _, tc := range cases {
		if got := leafMatchesRemoteHost(tc.node, tc.host); got != tc.want {
			t.Fatalf("%s: leafMatchesRemoteHost = %v, want %v", tc.name, got, tc.want)
		}
	}

	// markHostReconnectPending / clearHostReconnectPending host & op isolation
	apOther := NewAgentSessionPane(w, agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi"}), LaunchAgentRequest{
		AgentID:  "pi",
		TargetID: "ssh:other-host",
	})
	apOther.pendingOp = "model"
	apOther.pendingLabel = "Switching model"

	apLocal := NewAgentSessionPane(w, agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi"}), LaunchAgentRequest{
		AgentID:  "pi",
		TargetID: "local",
	})
	apHost.resuming = true

	n0 := w.Tabs[0].Focused
	n0.Leaf = apHost
	n0.DaemonHost = "dgx-head"
	n0.TargetID = "ssh:dgx-head"

	tbOther := w.pushTabIn(apOther, "Other", w.curSpaceKey())
	tbOther.Focused.DaemonHost = "other-host"
	tbOther.Focused.TargetID = "ssh:other-host"

	tbLocal := w.pushTabIn(apLocal, "Local", w.curSpaceKey())
	tbLocal.Focused.TargetID = "local"

	w.markHostReconnectPending("dgx-head", "Restarting dgx-head")
	if apHost.pendingOp != "reconnect" || apHost.pendingLabel != "Restarting dgx-head" {
		t.Fatalf("expected apHost marked reconnect, got op=%q lbl=%q", apHost.pendingOp, apHost.pendingLabel)
	}
	if apOther.pendingOp != "model" || apOther.pendingLabel != "Switching model" {
		t.Fatalf("other host pane mutated: op=%q lbl=%q", apOther.pendingOp, apOther.pendingLabel)
	}
	if apLocal.pendingOp != "" {
		t.Fatalf("local pane mutated: op=%q", apLocal.pendingOp)
	}

	w.clearHostReconnectPending("dgx-head")
	if apHost.pendingOp != "" || apHost.pendingLabel != "" || apHost.resuming {
		t.Fatalf("expected apHost reconnect state cleared, got op=%q lbl=%q resuming=%v", apHost.pendingOp, apHost.pendingLabel, apHost.resuming)
	}
	if apOther.pendingOp != "model" || apOther.pendingLabel != "Switching model" {
		t.Fatalf("clearHostReconnectPending touched other host: op=%q lbl=%q", apOther.pendingOp, apOther.pendingLabel)
	}
}

func TestForceReconnectPreservedDuringInFlightConnect(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	dm := w.daemonMgrFor()
	dm.mu.Lock()
	dm.connecting = map[string]bool{"dgx-head": true}
	dm.connectingCh = map[string]chan struct{}{"dgx-head": make(chan struct{})}
	dm.mu.Unlock()

	// A forced reconnect arriving while a non-force connect is already in flight
	// must record forceReattach so the completing dial still recovers open leaves.
	w.ReconnectRemoteDaemon("dgx-head")

	dm.mu.Lock()
	got := dm.forceReattach["dgx-head"]
	dm.mu.Unlock()
	if !got {
		t.Fatal("expected dm.forceReattach[dgx-head] = true while connect in flight")
	}
}

func TestRecoverHostLeavesHandlesAllLeafKindsAndIsolation(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	srv, err := daemon.NewServer(daemon.Options{StateDir: dir, Host: "dgx-head"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dcancel()
	cli, err := daemon.DialStateDir(dctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	w := newWS(t)
	w.AttachDaemonClient("dgx-head", cli)
	w.drainWork()
	defer w.DetachDaemons()
	defer w.CloseSources()

	// 1. Live daemon-backed agent whose old daemon ID is gone on upgraded daemon.
	sessLive := agentproto.NewProxySession(agentproto.Snapshot{
		AgentID:     "pi",
		TargetID:    "ssh:dgx-head",
		Cwd:         "/home/wangs/llm",
		SessionFile: "/home/wangs/.pi/sessions/a.jsonl",
		State:       agentproto.StateIdle,
	}, stubProxyBackend{})
	apLive := NewAgentSessionPane(w, sessLive, LaunchAgentRequest{
		AgentID:    "pi",
		TargetID:   "ssh:dgx-head",
		BinaryPath: "/opt/pi",
		Cwd:        "/home/wangs/llm",
	})
	apLive.Prompt = "draft-live"
	nLive := w.Tabs[0].Focused
	nLive.Leaf = apLive
	nLive.TargetID = "ssh:dgx-head"
	nLive.DaemonHost = "dgx-head"
	nLive.DaemonAgentID = "ag-old-missing"
	nLive.DaemonCwd = "/home/wangs/llm"

	// 2. Exited agent whose DaemonAgentID was already cleared.
	sessExited := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		TargetID:  "ssh:dgx-head",
		Cwd:       "/home/wangs/proj",
		SessionID: "codex-sid-1",
		State:     agentproto.StateExited,
	})
	apExited := NewAgentSessionPane(w, sessExited, LaunchAgentRequest{
		AgentID:  "codex",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/proj",
	})
	apExited.Prompt = "draft-exited"
	tbExited := w.pushTabIn(apExited, "Codex", w.curSpaceKey())
	nExited := tbExited.Focused
	nExited.TargetID = "ssh:dgx-head"
	nExited.DaemonHost = "dgx-head"
	nExited.DaemonAgentID = ""

	// 3. Busy/resuming agent must NOT trigger a duplicate launch.
	sessBusy := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "claude",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/busy",
		State:    agentproto.StateExited,
	})
	apBusy := NewAgentSessionPane(w, sessBusy, LaunchAgentRequest{
		AgentID:  "claude",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/busy",
	})
	apBusy.resuming = true
	tbBusy := w.pushTabIn(apBusy, "Busy", w.curSpaceKey())
	nBusy := tbBusy.Focused
	nBusy.TargetID = "ssh:dgx-head"
	nBusy.DaemonHost = "dgx-head"

	// 4. Local agent pane must NOT be touched by remote host recovery.
	sessLocal := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "pi",
		TargetID: "local",
		Cwd:      t.TempDir(),
		State:    agentproto.StateExited,
	})
	apLocal := NewAgentSessionPane(w, sessLocal, LaunchAgentRequest{
		AgentID:  "pi",
		TargetID: "local",
		Cwd:      sessLocal.Meta().Cwd,
	})
	tbLocal := w.pushTabIn(apLocal, "LocalPi", w.curSpaceKey())
	tbLocal.Focused.TargetID = "local"

	// 5. Remote daemon terminal pane whose old pane ID is gone -> reattach respawns a live terminal pane.
	tbTerm := w.pushTabIn(&reconnectingPane{host: "dgx-head", label: "shell", cwd: "/home/wangs"}, "shell", w.curSpaceKey())
	nTerm := tbTerm.Focused
	nTerm.TargetID = "ssh:dgx-head"
	nTerm.DaemonHost = "dgx-head"
	nTerm.DaemonPaneID = "p-old-missing"
	nTerm.DaemonLabel = "shell"
	nTerm.DaemonCwd = t.TempDir()

	var mu sync.Mutex
	var reqs []LaunchAgentRequest
	w.resumeAgentHook = func(req LaunchAgentRequest) {
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
	}

	w.recoverHostLeavesAfterReconnect("dgx-head", cli)

	waitCond(t, 5*time.Second, func() bool {
		w.drainWork()
		mu.Lock()
		nReqs := len(reqs)
		mu.Unlock()
		_, termLive := nTerm.Leaf.(*termview.Pane)
		return nReqs >= 2 && termLive && !nTerm.reattaching
	}, "expected live agent, exited agent, and remote terminal pane to recover")

	mu.Lock()
	gotReqs := append([]LaunchAgentRequest(nil), reqs...)
	mu.Unlock()
	if len(gotReqs) != 2 {
		t.Fatalf("expected exactly 2 agent recovery requests (live + exited, skipping busy + local), got %d: %+v", len(gotReqs), gotReqs)
	}
	seenAgents := map[string]LaunchAgentRequest{}
	for _, r := range gotReqs {
		seenAgents[r.AgentID] = r
	}
	if r, ok := seenAgents["pi"]; !ok || r.DraftPrompt != "draft-live" || r.BinaryPath != "/opt/pi" || !r.FallbackFreshOnResumeErr {
		t.Fatalf("unexpected live pi recovery request: %+v", r)
	}
	if r, ok := seenAgents["codex"]; !ok || r.DraftPrompt != "draft-exited" || !r.FallbackFreshOnResumeErr {
		t.Fatalf("unexpected exited codex recovery request: %+v", r)
	}
	if _, ok := seenAgents["claude"]; ok {
		t.Fatal("busy resuming agent must not trigger duplicate recovery")
	}
	if nTerm.DaemonPaneID == "" || nTerm.DaemonPaneID == "p-old-missing" {
		t.Fatalf("expected remote terminal pane updated with new daemon pane ID, got %q", nTerm.DaemonPaneID)
	}
}

func TestSubmitOnSessionClosedRecoveryMatrix(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	srv, err := daemon.NewServer(daemon.Options{StateDir: dir, Host: "dgx-head"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dcancel()
	cli, err := daemon.DialStateDir(dctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	w := newWS(t)
	w.AttachDaemonClient("dgx-head", cli)
	w.drainWork()
	defer w.DetachDaemons()
	defer w.CloseSources()

	var mu sync.Mutex
	var reqs []LaunchAgentRequest
	w.resumeAgentHook = func(req LaunchAgentRequest) {
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
	}

	makeClosedProxy := func(targetID, agentID string) *agentproto.Session {
		s := agentproto.NewProxySession(agentproto.Snapshot{
			AgentID:  agentID,
			TargetID: targetID,
			Cwd:      "/home/wangs/llm",
			State:    agentproto.StateIdle,
		}, stubProxyBackend{})
		s.MarkRemoteExited("")
		return s
	}

	// Case A: SSH + live daemon client + DaemonAgentID != "" -> reattachPendingAgentLeafOpt -> resumeAgentHook.
	apA := NewAgentSessionPane(w, makeClosedProxy("ssh:dgx-head", "pi"), LaunchAgentRequest{
		AgentID:  "pi",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
	})
	apA.Prompt = "继续A"
	nA := w.Tabs[0].Focused
	nA.Leaf = apA
	nA.TargetID = "ssh:dgx-head"
	nA.DaemonHost = "dgx-head"
	nA.DaemonAgentID = "ag-gone-a"

	apA.submitPromptWithSteer(false)
	waitCond(t, 3*time.Second, func() bool {
		w.drainWork()
		mu.Lock()
		defer mu.Unlock()
		return len(reqs) == 1
	}, "Case A did not trigger reattach/resume on session closed")
	if apA.Prompt != "继续A" {
		t.Fatalf("Case A lost draft prompt: got %q", apA.Prompt)
	}
	if strings.Contains(strings.ToLower(apA.queueErr), "session closed") {
		t.Fatalf("Case A leaked raw session closed error: %q", apA.queueErr)
	}

	// Case B: SSH + already resuming -> shows friendly notice, preserves draft, no duplicate restart.
	apB := NewAgentSessionPane(w, makeClosedProxy("ssh:dgx-head", "pi"), LaunchAgentRequest{
		AgentID:  "pi",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
	})
	apB.resuming = true
	apB.Prompt = "继续B"
	tbB := w.pushTabIn(apB, "PiB", w.curSpaceKey())
	tbB.Focused.TargetID = "ssh:dgx-head"
	tbB.Focused.DaemonHost = "dgx-head"

	apB.submitPromptWithSteer(false)
	waitCond(t, 2*time.Second, func() bool {
		w.drainWork()
		return apB.queueErr != ""
	}, "Case B expected friendly reconnecting notice")
	if apB.Prompt != "继续B" {
		t.Fatalf("Case B lost draft prompt: got %q", apB.Prompt)
	}
	if apB.queueErr != i18n.T("gotta.daemon.reconnecting_ssh", "dgx-head") {
		t.Fatalf("Case B queueErr = %q, want reconnecting_ssh notice", apB.queueErr)
	}
	mu.Lock()
	if len(reqs) != 1 {
		mu.Unlock()
		t.Fatalf("Case B should not spawn duplicate recovery while resuming; reqs=%d", len(reqs))
	}
	mu.Unlock()

	// Case C: Local closed session -> triggers RestartAgentSession automatically.
	apC := NewAgentSessionPane(w, makeClosedProxy("local", "codex"), LaunchAgentRequest{
		AgentID:  "codex",
		TargetID: "local",
		Cwd:      t.TempDir(),
	})
	apC.Prompt = "继续C"
	tbC := w.pushTabIn(apC, "LocalCodex", w.curSpaceKey())
	tbC.Focused.TargetID = "local"

	apC.submitPromptWithSteer(false)
	waitCond(t, 3*time.Second, func() bool {
		w.drainWork()
		mu.Lock()
		defer mu.Unlock()
		return len(reqs) == 2
	}, "Case C local closed session did not trigger RestartAgentSession")
	mu.Lock()
	localReq := reqs[1]
	mu.Unlock()
	if localReq.AgentID != "codex" || localReq.TargetID != "local" || localReq.DraftPrompt != "继续C" {
		t.Fatalf("Case C unexpected restart request: %+v", localReq)
	}
}

func TestEndToEndDaemonUpgradeFallbackFreshAndSendPrompt(t *testing.T) {
	testStore(t)
	settings.Current().Set(func(v *settings.Values) {
		v.DaemonEnabled = true
	})

	modeOld := "fake-e2e-upgrade-pi-old"
	agentproto.RegisterProtocol(agentproto.ProtocolSpec{
		ID:        modeOld,
		NewDriver: func() agentproto.Driver { return &fakeRecoveryDriver{sessionFile: "/nonexistent/after-clear.jsonl"} },
	})
	modeNew := "fake-e2e-upgrade-pi-new"
	agentproto.RegisterProtocol(agentproto.ProtocolSpec{
		ID:        modeNew,
		NewDriver: func() agentproto.Driver { return &fakeRecoveryDriver{} },
	})

	// 1. Boot "old" daemon and create a live Pi session on it.
	srvOld, err := daemon.NewServer(daemon.Options{StateDir: t.TempDir(), Host: "local", Version: "0.2.25"})
	if err != nil {
		t.Fatal(err)
	}
	srvOld.SetAgentSessionFactory(func(ctx context.Context, opts agentproto.SessionOpts) (*agentproto.Session, error) {
		opts.Agent.StructuredMode = modeOld
		pp := agentproto.NewPipePair()
		return agentproto.NewSessionWithTransport(ctx, pp.Client, opts)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cliOld, err := daemon.Dial(ctx, srvOld.Addr(), srvOld.Token())
	if err != nil {
		t.Fatal(err)
	}

	cwd := t.TempDir()
	createdOld, err := cliOld.CreateAgent(ctx, daemon.CreateAgentRequest{
		Label:   "Pi",
		AgentID: "pi",
		Cwd:     cwd,
		PriorEntries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Text: "old question"},
			{ID: "a-1", Kind: agentproto.EntryAssistant, Text: "old answer"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sessOld, _, err := cliOld.AttachAgent(ctx, createdOld.Info.ID)
	if err != nil {
		t.Fatal(err)
	}

	w := newWS(t)
	w.AttachDaemonClient("local", cliOld)
	defer w.DetachDaemons()
	defer w.CloseSources()

	paneOld := NewAgentSessionPane(w, sessOld, LaunchAgentRequest{
		AgentID:    "pi",
		TargetID:   "local",
		BinaryPath: "/fake/pi",
		Cwd:        cwd,
		Label:      "Pi",
	})
	paneOld.Prompt = "继续"
	node := w.Tabs[0].Focused
	node.Leaf = paneOld
	node.TargetID = "local"
	node.DaemonHost = "local"
	node.DaemonAgentID = createdOld.Info.ID
	node.DaemonCwd = cwd

	// 2. Shut down the old daemon (simulating upgrade) -> attached proxy exits.
	_ = srvOld.Close()
	waitCond(t, 3*time.Second, func() bool {
		w.drainWork()
		return sessOld.Meta().State == agentproto.StateExited
	}, "expected old attached session to mark exited after daemon shutdown")

	// 3. Boot "upgraded" daemon whose factory rejects stale ResumeSessionID
	// (testing FallbackFreshOnResumeErr) and succeeds on the fresh handoff retry.
	var mu sync.Mutex
	var seenOpts []agentproto.SessionOpts
	srvNew, err := daemon.NewServer(daemon.Options{StateDir: t.TempDir(), Host: "local", Version: "0.2.27"})
	if err != nil {
		t.Fatal(err)
	}
	defer srvNew.Close()
	srvNew.SetAgentSessionFactory(func(ctx context.Context, opts agentproto.SessionOpts) (*agentproto.Session, error) {
		mu.Lock()
		seenOpts = append(seenOpts, opts)
		mu.Unlock()
		if strings.TrimSpace(opts.ResumeSessionID) != "" {
			return nil, errors.New("session file not found")
		}
		opts.Agent.StructuredMode = modeNew
		pp := agentproto.NewPipePair()
		return agentproto.NewSessionWithTransport(ctx, pp.Client, opts)
	})
	cliNew, err := daemon.Dial(ctx, srvNew.Addr(), srvNew.Token())
	if err != nil {
		t.Fatal(err)
	}
	w.AttachDaemonClient("local", cliNew)

	// Allow resumeRestoredAgentLeaf / RestartAgentSession to invoke real LaunchStructuredAgent.
	w.resumeAgentHook = func(req LaunchAgentRequest) {
		w.LaunchStructuredAgent(req)
	}

	// 4. User presses Enter on the closed session -> auto-recovers in-place with fallback fresh.
	paneOld.submitPromptWithSteer(false)
	waitCond(t, 5*time.Second, func() bool {
		w.drainWork()
		ap, ok := node.Leaf.(*AgentSessionPane)
		return ok && ap != paneOld && ap.Sess != nil && ap.Sess.Meta().State == agentproto.StateIdle
	}, "expected closed session submit to replace leaf with live recovered pane on upgraded daemon")

	mu.Lock()
	attempts := append([]agentproto.SessionOpts(nil), seenOpts...)
	mu.Unlock()
	if len(attempts) != 2 {
		t.Fatalf("expected 2 daemon CreateAgent attempts (resume fail -> fresh fallback), got %d", len(attempts))
	}
	if attempts[0].ResumeSessionID != "/nonexistent/after-clear.jsonl" {
		t.Fatalf("attempt 0 ResumeSessionID = %q, want stale session file", attempts[0].ResumeSessionID)
	}
	if attempts[1].ResumeSessionID != "" || strings.TrimSpace(attempts[1].HandoffContext) == "" {
		t.Fatalf("attempt 1 expected empty ResumeSessionID + populated HandoffContext, got resume=%q handoff=%q",
			attempts[1].ResumeSessionID, attempts[1].HandoffContext)
	}

	paneNew, ok := node.Leaf.(*AgentSessionPane)
	if !ok {
		t.Fatalf("node.Leaf = %T, want *AgentSessionPane", node.Leaf)
	}
	if paneNew.Prompt != "继续" {
		t.Fatalf("recovered pane lost draft prompt: got %q, want '继续'", paneNew.Prompt)
	}
	if node.DaemonAgentID == "" || node.DaemonAgentID == createdOld.Info.ID {
		t.Fatalf("expected new DaemonAgentID after recovery, got %q", node.DaemonAgentID)
	}

	// 5. Sending "继续" on the recovered pane succeeds end-to-end, carrying
	// the handoff context + user prompt and receiving a live reply.
	paneNew.submitPromptWithSteer(false)
	waitCond(t, 3*time.Second, func() bool {
		w.drainWork()
		for _, e := range paneNew.Sess.Snapshot().Entries {
			if e.Kind == agentproto.EntryAssistant &&
				strings.Contains(e.Text, "recovered:") &&
				strings.Contains(e.Text, "old question") &&
				strings.Contains(e.Text, "继续") {
				return true
			}
		}
		return false
	}, "expected recovered session to deliver '继续' with handoff context and receive live reply")
}

func TestStructuredAgentTabSurvivesProcessExitWithoutAutoClosing(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sessTab := agentproto.NewProxySession(agentproto.Snapshot{
		AgentID:  "pi",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
		State:    agentproto.StateIdle,
	}, stubProxyBackend{})
	apTab := NewAgentSessionPane(w, sessTab, LaunchAgentRequest{
		AgentID:  "pi",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
	})
	tb := w.pushTabIn(apTab, "PiTab", w.curSpaceKey())

	sessSplit := agentproto.NewProxySession(agentproto.Snapshot{
		AgentID:  "codex",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
		State:    agentproto.StateIdle,
	}, stubProxyBackend{})
	apSplit := NewAgentSessionPane(w, sessSplit, LaunchAgentRequest{
		AgentID:  "codex",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
	})
	w.mountSplitPane(tb, tb.Focused, apSplit, "dgx-head", "", "CodexSplit", DirH, true)
	w.wireExit(tb, tb.Root)

	beforeTabs := len(w.Tabs)
	sessTab.MarkRemoteExited("daemon restarting")
	sessSplit.MarkRemoteExited("daemon restarting")
	w.paneExited(tb, apTab)
	w.drainWork()

	if len(w.Tabs) != beforeTabs {
		t.Fatalf("structured agent exit auto-closed tab: tabs=%d, want %d", len(w.Tabs), beforeTabs)
	}
	if len(tb.Leaves()) != 2 {
		t.Fatalf("structured agent exit auto-closed split leaf: leaves=%d, want 2", len(tb.Leaves()))
	}
	if apTab.closed || apSplit.closed {
		t.Fatalf("structured agent panes must remain open for transcript/recovery: tabClosed=%v splitClosed=%v", apTab.closed, apSplit.closed)
	}
}

func TestRemoteDaemonRestartRetryAndAutoRecovery(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	srv, err := daemon.NewServer(daemon.Options{StateDir: dir, Host: "dgx-head"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	mode := "fake-remote-live-reattach"
	agentproto.RegisterProtocol(agentproto.ProtocolSpec{
		ID:        mode,
		NewDriver: func() agentproto.Driver { return &fakeRecoveryDriver{} },
	})
	srv.SetAgentSessionFactory(func(ctx context.Context, opts agentproto.SessionOpts) (*agentproto.Session, error) {
		opts.Agent.StructuredMode = mode
		pp := agentproto.NewPipePair()
		return agentproto.NewSessionWithTransport(ctx, pp.Client, opts)
	})

	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dcancel()
	cli, err := daemon.DialStateDir(dctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	w := newWS(t)
	w.AttachDaemonClient("dgx-head", cli)
	w.drainWork()
	defer w.DetachDaemons()
	defer w.CloseSources()

	var mu sync.Mutex
	var reqs []LaunchAgentRequest
	w.resumeAgentHook = func(req LaunchAgentRequest) {
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
	}

	// 1. Red error banner is suppressed while pendingOp == "reconnect" even with snap.Err populated.
	sessDisc := agentproto.NewProxySession(agentproto.Snapshot{
		AgentID:  "codex",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
		State:    agentproto.StateWorking,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Text: "hi"},
		},
	}, stubProxyBackend{})
	sessDisc.MarkRemoteDisconnected("EOF")
	if !sessDisc.IsDisconnected() {
		t.Fatal("expected IsDisconnected() == true after MarkRemoteDisconnected")
	}

	ap1 := NewAgentSessionPane(w, sessDisc, LaunchAgentRequest{
		AgentID:  "codex",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
	})
	ap1.pendingOp = "reconnect"
	ap1.pendingLabel = i18n.T("gotta.daemon.reconnecting_ssh", "dgx-head")
	n1 := w.Tabs[0].Focused
	n1.Leaf = ap1
	n1.TargetID = "ssh:dgx-head"
	n1.DaemonHost = "dgx-head"
	n1.DaemonAgentID = "ag-missing-1"

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	if tt.HasText("daemon stream disconnected: EOF") {
		t.Fatalf("expected error banner suppressed while reconnecting, texts=%v", tt.Texts())
	}

	// 2. Clicking Retry (retryLastTurn) on a disconnected/exited remote proxy triggers recovery instead of failing.
	ap1.pendingOp = ""
	ap1.lastUserPrompt = "hi"
	ap1.retryLastTurn(sessDisc.Snapshot())
	waitCond(t, 3*time.Second, func() bool {
		w.drainWork()
		mu.Lock()
		defer mu.Unlock()
		return len(reqs) == 1
	}, "retryLastTurn on disconnected remote proxy did not trigger recovery")
	if strings.Contains(strings.ToLower(ap1.queueErr), "closed") || strings.Contains(strings.ToLower(ap1.queueErr), "eof") {
		t.Fatalf("retryLastTurn leaked raw disconnect error: %q", ap1.queueErr)
	}

	// 3. Submitting a prompt on a disconnected (not yet exited) proxy preserves draft, sets no raw error, and recovers immediately.
	sessDisc2 := agentproto.NewProxySession(agentproto.Snapshot{
		AgentID:  "codex",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
		State:    agentproto.StateIdle,
	}, stubProxyBackend{})
	sessDisc2.MarkRemoteDisconnected("EOF")
	ap2 := NewAgentSessionPane(w, sessDisc2, LaunchAgentRequest{
		AgentID:  "codex",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
	})
	ap2.Prompt = "继续2"
	tb2 := w.pushTabIn(ap2, "Codex2", w.curSpaceKey())
	n2 := tb2.Focused
	n2.TargetID = "ssh:dgx-head"
	n2.DaemonHost = "dgx-head"
	n2.DaemonAgentID = "ag-missing-2"

	ap2.submitPromptWithSteer(false)
	waitCond(t, 3*time.Second, func() bool {
		w.drainWork()
		mu.Lock()
		defer mu.Unlock()
		return len(reqs) == 2
	}, "submitPromptWithSteer on disconnected proxy did not trigger recovery")
	if ap2.Prompt != "继续2" {
		t.Fatalf("submitPromptWithSteer lost draft prompt: got %q", ap2.Prompt)
	}
	if ap2.queueErr != "" {
		t.Fatalf("expected no raw queueErr on disconnected submit recovery, got %q", ap2.queueErr)
	}

	// 4. AttachDaemonClient after dropRemoteDaemonClient (oldCli == nil, replacedCli == false)
	// automatically reattaches a disconnected remote agent leaf without manual submit,
	// AND preserves DraftPrompt on live attach success.
	liveCreated, err := cli.CreateAgent(dctx, daemon.CreateAgentRequest{
		Label:   "LiveCodex",
		AgentID: "codex",
		Cwd:     "/home/wangs/llm",
	})
	if err != nil {
		t.Fatal(err)
	}
	sessDrop := agentproto.NewProxySession(agentproto.Snapshot{
		AgentID:  "codex",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
		State:    agentproto.StateIdle,
	}, stubProxyBackend{})
	sessDrop.MarkRemoteDisconnected("EOF")
	ap3 := NewAgentSessionPane(w, sessDrop, LaunchAgentRequest{
		AgentID:  "codex",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
	})
	ap3.Prompt = "保留草稿"
	tb3 := w.pushTabIn(ap3, "LiveCodex", w.curSpaceKey())
	n3 := tb3.Focused
	n3.TargetID = "ssh:dgx-head"
	n3.DaemonHost = "dgx-head"
	n3.DaemonAgentID = liveCreated.Info.ID

	w.dropRemoteDaemonClient("dgx-head", cli)
	cli2, err := daemon.DialStateDir(dctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	w.AttachDaemonClient("dgx-head", cli2)
	waitCond(t, 4*time.Second, func() bool {
		w.drainWork()
		cur, ok := n3.Leaf.(*AgentSessionPane)
		return ok && cur != ap3 && cur.Sess != nil && !cur.Sess.IsDisconnected() && !n3.reattaching
	}, "AttachDaemonClient after dropRemoteDaemonClient did not auto-reattach disconnected agent leaf")

	reattached, ok := n3.Leaf.(*AgentSessionPane)
	if !ok {
		t.Fatalf("expected *AgentSessionPane after reattach, got %T", n3.Leaf)
	}
	if reattached.Prompt != "保留草稿" {
		t.Fatalf("live reattach lost DraftPrompt: got %q, want %q", reattached.Prompt, "保留草稿")
	}
}
