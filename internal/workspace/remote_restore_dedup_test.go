package workspace

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/daemon"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

type stubProxyBackend struct{}

func (stubProxyBackend) Action(context.Context, agentproto.ProxyActionRequest) (*agentproto.ProxyActionResult, error) {
	return &agentproto.ProxyActionResult{}, nil
}
func (stubProxyBackend) CloseStream() error { return nil }

func TestRestoreApplyDeduplicatesRemotePiTabs(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	tok := "/home/wangs/.pi/agent/sessions/--home-wangs-llm--/2026-12-23T11-18-41-727Z_01a2a29f.jsonl"
	saved := &WinState{
		Active: 2,
		Tabs: []TabState{
			{
				Space: "/main",
				Root:  &NodeState{Cwd: t.TempDir(), TargetID: "local"},
			},
			{
				Rename: "Kimi Code CLI",
				Space:  "/main",
				Root: &NodeState{
					Cwd:              "/home/wangs/llm",
					DaemonHost:       "dgx-head",
					DaemonAgentID:    "ag-6c3edae8",
					DaemonLabel:      "Kimi Code CLI",
					AgentID:          "kimi",
					AgentResumeToken: "session_kimi_1",
					TargetID:         "ssh:dgx-head",
				},
			},
			{
				Rename: "Pi",
				Space:  "/main",
				Root: &NodeState{
					Cwd:              "/home/wangs/llm",
					DaemonHost:       "dgx-head",
					DaemonAgentID:    "ag-fe62fc04",
					DaemonLabel:      "Pi",
					AgentID:          "pi",
					AgentResumeToken: tok,
					TargetID:         "ssh:dgx-head",
				},
			},
			{
				Rename: "Pi",
				Space:  "/main",
				Root: &NodeState{
					Cwd:              "/home/wangs/llm",
					DaemonHost:       "dgx-head",
					DaemonAgentID:    "ag-fe62fc04", // duplicate daemon agent ID
					DaemonLabel:      "Pi",
					AgentID:          "pi",
					AgentResumeToken: tok,
					TargetID:         "ssh:dgx-head",
				},
			},
			{
				Rename: "Pi",
				Space:  "/main",
				Root: &NodeState{
					Cwd:              "/home/wangs/llm",
					DaemonHost:       "dgx-head",
					DaemonAgentID:    "ag-6a0de815", // distinct daemon ID, duplicate resume file
					DaemonLabel:      "Pi",
					AgentID:          "pi",
					AgentResumeToken: tok,
					TargetID:         "ssh:dgx-head",
				},
			},
		},
	}

	w.Apply(saved)
	if len(w.Tabs) != 3 {
		titles := make([]string, 0, len(w.Tabs))
		for _, tb := range w.Tabs {
			titles = append(titles, tb.Title())
		}
		t.Fatalf("expected 3 deduplicated tabs, got %d: %v", len(w.Tabs), titles)
	}
	if w.Tabs[2].Focused.DaemonAgentID != "ag-fe62fc04" {
		t.Fatalf("expected first Pi tab kept (ag-fe62fc04), got %q", w.Tabs[2].Focused.DaemonAgentID)
	}
}

func TestIsDaemonNotFoundErrAndSingleflight(t *testing.T) {
	if !isDaemonNotFoundErr(errors.New(`agent "ag-fe62fc04" not found`)) {
		t.Fatal("expected agent not found error to match")
	}
	for _, transient := range []string{
		"use of closed network connection",
		"EOF",
		"context deadline exceeded",
		"context canceled",
	} {
		if isDaemonNotFoundErr(errors.New(transient)) {
			t.Fatalf("transient error %q must not trigger duplicate respawn", transient)
		}
	}

	w := newWS(t)
	defer w.CloseSources()
	// Mark host as already connecting -> ConnectRemoteDaemon must be a no-op.
	dm := w.daemonMgrFor()
	dm.mu.Lock()
	dm.connecting["dgx-head"] = true
	dm.mu.Unlock()
	w.ConnectRemoteDaemon("dgx-head")
	if _, hasSnap := dm.snaps["dgx-head"]; hasSnap {
		t.Fatal("expected duplicate ConnectRemoteDaemon to skip while already connecting")
	}

	// mountLaunchedPane replace clears pendingRestore and reattaching.
	demo := agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi", State: agentproto.StateIdle})
	pane := NewAgentSessionPane(w, demo, LaunchAgentRequest{AgentID: "pi", TargetID: "ssh:dgx-head"})
	node := w.Tabs[0].Focused
	node.pendingRestore = &NodeState{AgentID: "pi"}
	node.reattaching = true
	w.mountLaunchedPane(pane, "dgx-head", "", launchMountOpts{
		targetID:      "ssh:dgx-head",
		daemonAgentID: "ag-new",
		replaceTab:    w.Tabs[0],
		replaceNode:   node,
	})
	if node.pendingRestore != nil || node.reattaching {
		t.Fatalf("mountLaunchedPane did not clear restore flags: pending=%v reattaching=%v", node.pendingRestore, node.reattaching)
	}
}

func TestIsSSHDisconnectedErr(t *testing.T) {
	for _, match := range []string{
		"ssh: not connected",
		"write tcp: use of closed network connection",
		"write: broken pipe",
		"read: connection reset by peer",
		"daemon client closed",
		"daemon connection unavailable",
	} {
		if !isSSHDisconnectedErr(errors.New(match)) {
			t.Fatalf("expected %q to match SSH disconnected check", match)
		}
	}
	for _, nonMatch := range []string{
		`agent "ag-fe62fc04" not found`,
		"permission denied",
		"rate limit exceeded",
	} {
		if isSSHDisconnectedErr(errors.New(nonMatch)) {
			t.Fatalf("did not expect %q to match SSH disconnected check", nonMatch)
		}
	}
	if isSSHDisconnectedErr(nil) {
		t.Fatal("nil error must not match SSH disconnected check")
	}
}

func TestWaitOrConnectRemoteDaemonWaitsOnSingleflight(t *testing.T) {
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
	defer w.DetachDaemons()
	defer w.CloseSources()

	dm := w.daemonMgrFor()
	ch := make(chan struct{})
	dm.mu.Lock()
	dm.connecting["dgx-head"] = true
	dm.connectingCh["dgx-head"] = ch
	dm.mu.Unlock()

	gotCh := make(chan *daemon.Client, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		gotCh <- w.waitOrConnectRemoteDaemon(ctx, "dgx-head")
	}()

	select {
	case got := <-gotCh:
		t.Fatalf("waitOrConnectRemoteDaemon returned before singleflight finished: %v", got)
	case <-time.After(80 * time.Millisecond):
	}

	w.AttachDaemonClient("dgx-head", cli)
	dm.mu.Lock()
	delete(dm.connecting, "dgx-head")
	delete(dm.connectingCh, "dgx-head")
	close(ch)
	dm.mu.Unlock()

	select {
	case got := <-gotCh:
		if got != cli {
			t.Fatalf("waitOrConnectRemoteDaemon returned %p, want attached client %p", got, cli)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waitOrConnectRemoteDaemon did not wake after singleflight closed")
	}
}

func TestReattachReplaceLiveResumesOnNotFound(t *testing.T) {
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
	defer w.DetachDaemons()
	defer w.CloseSources()

	prior := []agentproto.Entry{
		{ID: "e1", Kind: agentproto.EntryUser, Text: "hello"},
		{ID: "e2", Kind: agentproto.EntryAssistant, Text: "hi there"},
	}
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:       "pi",
		TargetID:      "ssh:dgx-head",
		Cwd:           "/home/wangs/llm",
		SessionID:     "sess-live-123",
		SessionFile:   "/home/wangs/.pi/sessions/live.jsonl",
		State:         agentproto.StateIdle,
		ThinkingLevel: "high",
		Yolo:          true,
		Usage:         agentproto.Usage{Model: "nemochonk-nano"},
		Entries:       prior,
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		AgentID:  "pi",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
		Label:    "Pi",
	})
	node := w.Tabs[0].Focused
	node.Leaf = pane
	node.TargetID = "ssh:dgx-head"
	node.DaemonHost = "dgx-head"
	node.DaemonAgentID = "ag-missing"
	node.DaemonLabel = "Pi"
	node.DaemonCwd = "/home/wangs/llm"
	node.pendingRestore = nil
	node.reattaching = true

	var gotReq LaunchAgentRequest
	called := false
	w.resumeAgentHook = func(req LaunchAgentRequest) {
		called = true
		gotReq = req
	}

	w.reattachPendingAgentLeafOpt("dgx-head", cli, node, true)
	waitCond(t, 3*time.Second, func() bool {
		w.drainWork()
		return called
	}, "expected replaceLive reattach on not-found to call resumeAgentHook")

	if gotReq.ResumeSessionID != "/home/wangs/.pi/sessions/live.jsonl" {
		t.Fatalf("ResumeSessionID = %q, want session file", gotReq.ResumeSessionID)
	}
	if gotReq.Model != "nemochonk-nano" || gotReq.ThinkingLevel != "high" || gotReq.Cwd != "/home/wangs/llm" {
		t.Fatalf("unexpected resume request fields: %+v", gotReq)
	}
	if !gotReq.Yolo {
		t.Fatalf("expected Yolo preserved, got false")
	}
	if len(gotReq.PriorEntries) != len(prior) {
		t.Fatalf("PriorEntries len = %d, want %d", len(gotReq.PriorEntries), len(prior))
	}
	if node.DaemonAgentID != "" || node.reattaching {
		t.Fatalf("expected DaemonAgentID cleared and reattaching=false, got id=%q reattaching=%v", node.DaemonAgentID, node.reattaching)
	}
}

func TestSidebarMachineUpgradeBadgeVisibleWhenUpgradePending(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	demo := agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi", State: agentproto.StateIdle})
	pane := NewAgentSessionPane(w, demo, LaunchAgentRequest{
		AgentID:  "pi",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/llm",
		Label:    "Pi",
	})
	node := w.Tabs[0].Focused
	node.Leaf = pane
	node.TargetID = "ssh:dgx-head"
	node.DaemonHost = "dgx-head"
	node.DaemonCwd = "/home/wangs/llm"

	settings.Current().Set(func(v *settings.Values) { v.SidebarGroupByMachine = true })
	w.DaemonUpgradeBadgeDemo("dgx-head")
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("@dgx-head") {
		t.Fatalf("expected @dgx-head group in sidebar, got: %v", tt.Texts())
	}
	badge := i18n.T("gotta.daemon.upgrade_badge")
	if !tt.HasText(badge) {
		t.Fatalf("expected upgrade badge %q on @dgx-head, got: %v", badge, tt.Texts())
	}
}

func TestRecoverRemoteAgentAfterUpgradeAndSessionClosedSubmit(t *testing.T) {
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
	defer w.DetachDaemons()
	defer w.CloseSources()

	// 1. After remote daemon upgrade, even an exited remote agent leaf whose
	// DaemonAgentID was cleared is automatically recovered on reconnect.
	exitedSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:       "pi",
		TargetID:      "ssh:dgx-head",
		Cwd:           "/home/wangs/llm",
		SessionFile:   "/home/wangs/.pi/sessions/cleared.jsonl",
		State:         agentproto.StateExited,
		ThinkingLevel: "xhigh",
		Usage:         agentproto.Usage{Model: "nemochonk-nano"},
	})
	pane := NewAgentSessionPane(w, exitedSess, LaunchAgentRequest{
		AgentID:    "pi",
		TargetID:   "ssh:dgx-head",
		BinaryPath: "/home/wangs/.local/bin/pi",
		Cwd:        "/home/wangs/llm",
		Label:      "Pi",
	})
	pane.Prompt = "继续"
	node := w.Tabs[0].Focused
	node.Leaf = pane
	node.TargetID = "ssh:dgx-head"
	node.DaemonHost = "dgx-head"
	node.DaemonAgentID = ""

	var gotReq LaunchAgentRequest
	called := false
	w.resumeAgentHook = func(req LaunchAgentRequest) {
		called = true
		gotReq = req
	}

	w.recoverHostLeavesAfterReconnect("dgx-head", cli)
	if !called {
		t.Fatal("expected recoverHostLeavesAfterReconnect to restart exited remote agent leaf")
	}
	if gotReq.DraftPrompt != "继续" || !gotReq.FallbackFreshOnResumeErr || gotReq.BinaryPath != "/home/wangs/.local/bin/pi" {
		t.Fatalf("unexpected recovery request: %+v", gotReq)
	}

	// 2. Submitting a prompt on a closed proxy session triggers recovery instead of
	// permanently failing with raw "agentproto: session closed".
	called = false
	pane.resuming = false
	pane.Prompt = "继续"
	proxySess := agentproto.NewProxySession(agentproto.Snapshot{
		AgentID:     "pi",
		TargetID:    "ssh:dgx-head",
		Cwd:         "/home/wangs/llm",
		SessionFile: "/home/wangs/.pi/sessions/closed.jsonl",
		State:       agentproto.StateIdle,
	}, stubProxyBackend{})
	proxySess.MarkRemoteExited("")
	pane.Sess = proxySess

	pane.submitPromptWithSteer(false)
	waitCond(t, 3*time.Second, func() bool {
		w.drainWork()
		return called
	}, "expected submit on closed remote session to trigger automatic restart recovery")
	if gotReq.DraftPrompt != "继续" {
		t.Fatalf("expected DraftPrompt preserved across closed-session recovery, got %q", gotReq.DraftPrompt)
	}
	if strings.Contains(strings.ToLower(pane.queueErr), "session closed") {
		t.Fatalf("expected raw session closed error to be replaced by recovery, got queueErr=%q", pane.queueErr)
	}
}

func TestStreamingLineWrapScrollAndMarkdownPrefixStability(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	// 1. Streaming trailing partial block markers must not glue onto the previous paragraph.
	blks := parseMarkdownBlocks("第一行内容\n-")
	if len(blks) != 2 || blks[0].text != "第一行内容" || blks[1].text != "-" {
		t.Fatalf("expected trailing '-' to start its own block rather than gluing to prev line, got %+v", blks)
	}
	blks2 := parseMarkdownBlocks("第一行内容\n##")
	if len(blks2) != 2 || blks2[0].text != "第一行内容" || blks2[1].text != "##" {
		t.Fatalf("expected trailing '##' to start its own block, got %+v", blks2)
	}
	blks3 := parseMarkdownBlocks("第一行内容\n1.")
	if len(blks3) != 2 || blks3[0].text != "第一行内容" || blks3[1].text != "1." {
		t.Fatalf("expected trailing '1.' to start its own block, got %+v", blks3)
	}

	// 2. Streaming text wrapping onto new lines must keep scroll.Y == scroll.MaxY on the SAME frame.
	baseSnap := agentproto.Snapshot{
		AgentID:   "pi",
		AgentName: "Pi",
		Protocol:  "Pi RPC",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		State:     agentproto.StateWorking,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Text: "请输出长文本"},
			{ID: "a-1", Kind: agentproto.EntryAssistant, Text: strings.Repeat("这是测试自动换行的输出内容段落。", 30)},
		},
	}
	sess := agentproto.NewProxySession(baseSnap, nil)
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "pi",
		Cwd:      baseSnap.Cwd,
	})
	tt := ui.NewTester(func(c *ui.Context) { pane.View(c) }, 760, 420)
	tt.Frame()
	tt.Frame()
	if pane.scroll.MaxY <= 0 {
		t.Fatalf("expected scrollable timeline, got MaxY=%v", pane.scroll.MaxY)
	}
	if pane.scroll.Y != pane.scroll.MaxY {
		t.Fatalf("initial scroll.Y=%v != MaxY=%v", pane.scroll.Y, pane.scroll.MaxY)
	}

	// Append text chunks that force multiple line wraps; verify EVERY SINGLE FRAME
	// lands directly at scroll.Y == scroll.MaxY (no 1-frame jump behind bottom).
	for step := 0; step < 5; step++ {
		baseSnap.Entries[1].Text += "\n\n" + strings.Repeat("新增的一整段换行输出内容测试。", 8)
		sess.ApplyRemoteSnapshot(baseSnap)
		tt.Frame()
		if pane.scroll.Y != pane.scroll.MaxY {
			t.Fatalf("step %d: 1-frame scroll desync on line wrap: scroll.Y=%v != MaxY=%v", step, pane.scroll.Y, pane.scroll.MaxY)
		}
	}
}
