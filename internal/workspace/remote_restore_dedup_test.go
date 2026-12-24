package workspace

import (
	"errors"
	"testing"

	"gotta/internal/agentproto"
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
