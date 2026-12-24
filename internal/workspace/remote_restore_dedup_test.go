package workspace

import (
	"context"
	"errors"
	"testing"
	"time"

	"gotta/internal/agentproto"
	"gotta/internal/daemon"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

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
