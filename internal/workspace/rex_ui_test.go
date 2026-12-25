package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/agentrules"
	"gotta/internal/daemon"
	"gotta/internal/i18n"
	"gotta/internal/notify"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

// fakeRexProxyDriver is a controllable driver used to exercise all 7 Wave 1C
// proxy actions across daemon/agent.go end-to-end.
type fakeRexProxyDriver struct {
	mu          sync.Mutex
	emit        func(agentproto.Event)
	prompts     []string
	holdTurn    bool
	forkTurnIDs []string
	forkNextID  string
}

func (f *fakeRexProxyDriver) Name() string { return "fake-rex-proxy" }
func (f *fakeRexProxyDriver) Start(_ context.Context, _ agentproto.Transport, _ agentproto.SessionOpts, emit func(agentproto.Event)) error {
	f.mu.Lock()
	f.emit = emit
	f.mu.Unlock()
	emit(agentproto.Event{Kind: "state", State: agentproto.StateIdle})
	return nil
}
func (f *fakeRexProxyDriver) SendPrompt(_ context.Context, text string) error {
	f.mu.Lock()
	f.prompts = append(f.prompts, text)
	emit := f.emit
	hold := f.holdTurn
	f.mu.Unlock()
	go func() {
		emit(agentproto.Event{Kind: "state", State: agentproto.StateWorking})
		emit(agentproto.Event{Kind: "text_delta", Text: "reply:" + text})
		if !hold {
			emit(agentproto.Event{Kind: "turn_done"})
		}
	}()
	return nil
}
func (f *fakeRexProxyDriver) RespondApproval(context.Context, string, string, bool) error { return nil }
func (f *fakeRexProxyDriver) Cancel(context.Context) error {
	f.mu.Lock()
	emit := f.emit
	f.holdTurn = false
	f.mu.Unlock()
	if emit != nil {
		go emit(agentproto.Event{Kind: "turn_done"})
	}
	return nil
}
func (f *fakeRexProxyDriver) Close() error { return nil }
func (f *fakeRexProxyDriver) ForkSession(_ context.Context, lastTurnID string, _ bool) (string, error) {
	f.mu.Lock()
	f.forkTurnIDs = append(f.forkTurnIDs, lastTurnID)
	out := f.forkNextID
	if out == "" {
		out = "forked-sess-001"
	}
	f.mu.Unlock()
	return out, nil
}
func (f *fakeRexProxyDriver) Capabilities() agentproto.Capabilities {
	return agentproto.Capabilities{Fork: true, Permission: agentproto.PermissionToggle}
}

func TestRexUIDaemonAgentNewProxyActions(t *testing.T) {
	testStore(t)
	mode := "fake-rex-proxy-proto"
	var drvMu sync.Mutex
	var lastDrv *fakeRexProxyDriver
	agentproto.RegisterProtocol(agentproto.ProtocolSpec{
		ID: mode,
		NewDriver: func() agentproto.Driver {
			d := &fakeRexProxyDriver{holdTurn: true}
			drvMu.Lock()
			lastDrv = d
			drvMu.Unlock()
			return d
		},
	})

	dir := t.TempDir()
	srv, err := daemon.NewServer(daemon.Options{StateDir: dir, Host: "local", Version: "0.2.26-test"})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()
	srv.SetAgentSessionFactory(func(ctx context.Context, opts agentproto.SessionOpts) (*agentproto.Session, error) {
		opts.Agent.StructuredMode = mode
		pp := agentproto.NewPipePair()
		return agentproto.NewSessionWithTransport(ctx, pp.Client, opts)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := daemon.Dial(ctx, srv.Addr(), srv.Token())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	workDir := t.TempDir()
	created, err := cli.CreateAgent(ctx, daemon.CreateAgentRequest{
		Label:   "proxy-pi",
		AgentID: "pi",
		Cwd:     workDir,
	})
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	sess, _, err := cli.AttachAgent(ctx, created.Info.ID)
	if err != nil {
		t.Fatalf("AttachAgent: %v", err)
	}
	defer sess.Close()
	if !sess.IsDaemonBacked() {
		t.Fatal("expected daemon-backed proxy session")
	}

	// 1 & 2. revoke_allow_always & clear_allow_always
	sess.RecordAllowAlways(workDir, "bash:git status")
	sess.RecordAllowAlways(workDir, "bash:go test")
	waitCond(t, 3*time.Second, func() bool {
		return len(sess.ActiveAllowAlwaysKeys()) == 2
	}, "allow_always keys did not sync from daemon")

	sess.RevokeAllowAlways("bash:git status")
	waitCond(t, 3*time.Second, func() bool {
		keys := sess.ActiveAllowAlwaysKeys()
		return len(keys) == 1 && keys[0] == "bash:go test"
	}, "revoke_allow_always did not remove target key")

	sess.ClearAllowAlways()
	waitCond(t, 3*time.Second, func() bool {
		return len(sess.ActiveAllowAlwaysKeys()) == 0
	}, "clear_allow_always did not clear all keys")

	// 3 & 4. move_queued & drain_queue
	if err := sess.SendPrompt(ctx, "first-turn"); err != nil {
		t.Fatalf("SendPrompt 1: %v", err)
	}
	waitCond(t, 3*time.Second, func() bool {
		return sess.Snapshot().State == agentproto.StateWorking
	}, "session did not enter working state")

	if err := sess.SendPrompt(ctx, "queued-A"); err != nil {
		t.Fatalf("SendPrompt queued-A: %v", err)
	}
	if err := sess.SendPrompt(ctx, "queued-B"); err != nil {
		t.Fatalf("SendPrompt queued-B: %v", err)
	}
	waitCond(t, 3*time.Second, func() bool {
		qp := sess.Snapshot().QueuedPrompts
		return len(qp) == 2 && !strings.HasPrefix(qp[0].ID, "opt-") && !strings.HasPrefix(qp[1].ID, "opt-")
	}, "expected 2 daemon-confirmed queued prompts")

	q := sess.Snapshot().QueuedPrompts
	if !sess.MoveQueuedPrompt(q[1].ID, -1) {
		t.Fatal("MoveQueuedPrompt returned false")
	}
	waitCond(t, 3*time.Second, func() bool {
		qp := sess.Snapshot().QueuedPrompts
		return len(qp) == 2 && qp[0].Text == "queued-B" && qp[1].Text == "queued-A"
	}, "move_queued did not reorder queue on daemon")

	if err := sess.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	waitCond(t, 3*time.Second, func() bool {
		snap := sess.Snapshot()
		return (snap.State == agentproto.StateIdle || snap.State == agentproto.StateDone) && snap.QueuePaused
	}, "expected paused queue after Cancel")

	if err := sess.DrainQueue(); err != nil {
		t.Fatalf("DrainQueue: %v", err)
	}
	waitCond(t, 3*time.Second, func() bool {
		drvMu.Lock()
		defer drvMu.Unlock()
		if lastDrv == nil {
			return false
		}
		lastDrv.mu.Lock()
		defer lastDrv.mu.Unlock()
		for _, p := range lastDrv.prompts {
			if p == "queued-B" {
				return true
			}
		}
		return false
	}, "drain_queue did not dispatch head queued prompt")

	// 5, 6 & 7. upsert_artifact, add_artifact_annotation, resolve_artifact_annotation
	art1 := sess.UpsertArtifact("doc-1", "Design Spec", agentproto.ArtifactMarkdown, "md", "# V1\nLine 2", "initial")
	if art1.ID != "doc-1" || art1.Version != 1 || art1.Title != "Design Spec" {
		t.Fatalf("upsert_artifact v1 unexpected: %+v", art1)
	}
	art2 := sess.UpsertArtifact("doc-1", "Design Spec", agentproto.ArtifactMarkdown, "md", "# V2\nLine 2", "updated")
	if art2.Version != 2 || len(art2.Versions) != 2 {
		t.Fatalf("upsert_artifact v2 unexpected: %+v", art2)
	}

	ann, ok := sess.AddArtifactAnnotation("doc-1", 2, "Line 2", "Clarify edge case")
	if !ok || ann.ID == "" || ann.Line != 2 || ann.Comment != "Clarify edge case" {
		t.Fatalf("add_artifact_annotation failed: ok=%v ann=%+v", ok, ann)
	}
	if !sess.ResolveArtifactAnnotation("doc-1", ann.ID) {
		t.Fatal("resolve_artifact_annotation returned false")
	}
	waitCond(t, 3*time.Second, func() bool {
		arts := sess.Artifacts()
		return len(arts) == 1 && len(arts[0].Annotations) == 1 && arts[0].Annotations[0].Resolved
	}, "resolved annotation did not propagate to proxy snapshot")
}

func TestRexUIActionsFocusZoomSwapNotifyOpenSplitTab(t *testing.T) {
	testStore(t)
	settings.Current().Set(func(v *settings.Values) {
		v.Notifications.Enabled = true
		v.Notifications.OnCLIAgent = true
	})

	var notesMu sync.Mutex
	var notes []notify.Event
	notify.SetDisabledForTest(false)
	notify.ResetRateLimitForTest()
	notify.SetHandler(func(ev notify.Event) {
		notesMu.Lock()
		notes = append(notes, ev)
		notesMu.Unlock()
	})
	defer notify.SetHandler(nil)

	w := newWS(t)
	defer w.CloseSources()

	// Create 2 tabs with split panes and daemon IDs for focus, zoom, swap testing.
	p1 := &fakePane{title: "pane-1", cwd: t.TempDir()}
	p2 := &fakePane{title: "pane-2", cwd: t.TempDir()}
	p3 := &fakePane{title: "pane-3", cwd: t.TempDir()}
	w.Tabs[0].Root = &PaneNode{
		Dir:     DirH,
		Percent: 50,
		Ch: [2]*PaneNode{
			{Leaf: p1, DaemonHost: "local", DaemonPaneID: "p-1", DaemonLabel: "left-pane"},
			{Leaf: p2, DaemonHost: "local", DaemonPaneID: "p-2", DaemonLabel: "right-pane"},
		},
	}
	w.Tabs[0].Focused = w.Tabs[0].Root.Ch[0]
	t2 := w.pushTabIn(p3, "tab-2", w.curSpaceKey())
	t2.Focused.DaemonHost = "local"
	t2.Focused.DaemonPaneID = "p-3"
	w.Activate(0)

	// 1. focus by PaneID across tabs, plus next/prev
	w.handleDaemonUIAction("local", nil, daemon.UIAction{Kind: "focus", PaneID: "p-3"})
	w.drainWork()
	if w.Active != 1 || w.ActiveTab().Focused.DaemonPaneID != "p-3" {
		t.Fatalf("focus p-3 failed: active=%d focused=%q", w.Active, w.ActiveTab().Focused.DaemonPaneID)
	}
	w.handleDaemonUIAction("local", nil, daemon.UIAction{Kind: "focus", TargetPaneID: "p-1"})
	w.drainWork()
	if w.Active != 0 || w.ActiveTab().Focused.DaemonPaneID != "p-1" {
		t.Fatalf("focus p-1 failed: active=%d focused=%q", w.Active, w.ActiveTab().Focused.DaemonPaneID)
	}
	w.handleDaemonUIAction("local", nil, daemon.UIAction{Kind: "focus", TargetPaneID: "next"})
	w.drainWork()
	if w.ActiveTab().Focused.DaemonPaneID != "p-2" {
		t.Fatalf("focus next failed: focused=%q", w.ActiveTab().Focused.DaemonPaneID)
	}
	w.handleDaemonUIAction("local", nil, daemon.UIAction{Kind: "focus", TargetPaneID: "prev"})
	w.drainWork()
	if w.ActiveTab().Focused.DaemonPaneID != "p-1" {
		t.Fatalf("focus prev failed: focused=%q", w.ActiveTab().Focused.DaemonPaneID)
	}

	// 2. zoom on / off / toggle
	w.handleDaemonUIAction("local", nil, daemon.UIAction{Kind: "zoom", PaneID: "p-1", ZoomMode: "on"})
	w.drainWork()
	if !w.Tabs[0].Maxed {
		t.Fatal("zoom on did not maximize tab")
	}
	w.handleDaemonUIAction("local", nil, daemon.UIAction{Kind: "zoom", PaneID: "p-1", ZoomMode: "off"})
	w.drainWork()
	if w.Tabs[0].Maxed {
		t.Fatal("zoom off did not restore tab")
	}
	w.handleDaemonUIAction("local", nil, daemon.UIAction{Kind: "zoom", PaneID: "p-1", ZoomMode: ""})
	w.drainWork()
	if !w.Tabs[0].Maxed {
		t.Fatal("zoom toggle did not maximize tab")
	}
	w.Tabs[0].Maxed = false

	// 3. swap p-1 <-> p-2
	w.paneTold = map[*PaneNode]session.ProgramStatus{
		w.Tabs[0].Root.Ch[0]: {State: "working", App: "codex"},
	}
	w.handleDaemonUIAction("local", nil, daemon.UIAction{Kind: "swap", PaneID: "p-1", TargetPaneID: "p-2"})
	w.drainWork()
	if w.Tabs[0].Root.Ch[0].DaemonPaneID != "p-2" || w.Tabs[0].Root.Ch[1].DaemonPaneID != "p-1" {
		t.Fatalf("swap did not exchange leaves: ch0=%q ch1=%q",
			w.Tabs[0].Root.Ch[0].DaemonPaneID, w.Tabs[0].Root.Ch[1].DaemonPaneID)
	}
	if w.paneTold[w.Tabs[0].Root.Ch[1]].App != "codex" {
		t.Fatalf("swap did not preserve paneTold metadata on moved node: %+v", w.paneTold)
	}

	// 4. notify
	w.handleDaemonUIAction("local", nil, daemon.UIAction{Kind: "notify", Title: "Build", Body: "All tests green"})
	w.drainWork()
	if !strings.Contains(w.notice, "Build") || !strings.Contains(w.notice, "All tests green") {
		t.Fatalf("ui.action notify notice = %q", w.notice)
	}
	notesMu.Lock()
	gotNotes := append([]notify.Event(nil), notes...)
	notesMu.Unlock()
	if len(gotNotes) != 1 || gotNotes[0].Title != "Build" || gotNotes[0].Body != "All tests green" {
		t.Fatalf("ui.action notify events = %+v", gotNotes)
	}

	// 5. open (URL -> openExternalURL, local file:line -> editor)
	var openedURL string
	w.onOpenURL = func(u string) { openedURL = u }
	w.handleDaemonUIAction("local", nil, daemon.UIAction{Kind: "open", URL: "https://example.com/pr/42"})
	w.drainWork()
	if openedURL != "https://example.com/pr/42" {
		t.Fatalf("ui.action open URL = %q, want https://example.com/pr/42", openedURL)
	}

	tmpFile := filepath.Join(t.TempDir(), "demo.txt")
	if err := os.WriteFile(tmpFile, []byte("line 1\nline 2\nline 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.handleDaemonUIAction("local", nil, daemon.UIAction{Kind: "open", URL: tmpFile + ":2"})
	w.drainWork()
	if ep := w.focusedEditor(); ep == nil || !strings.EqualFold(filepath.Clean(ep.ActivePath()), filepath.Clean(tmpFile)) {
		t.Fatalf("ui.action open local file did not open editor: ep=%v path=%q", ep, func() string {
			if ep != nil {
				return ep.ActivePath()
			}
			return ""
		}())
	}

	// 6. split (all 4 directions + Ratio) and tab with a real daemon server
	dir := t.TempDir()
	srv, err := daemon.NewServer(daemon.Options{StateDir: dir, Host: "local"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cli, err := daemon.Dial(ctx, srv.Addr(), srv.Token())
	if err != nil {
		t.Fatal(err)
	}
	w.AttachDaemonClient("local", cli)
	defer w.DetachDaemons()

	anchor, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
		Label:   "anchor",
		Command: []string{"cmd.exe", "/d", "/k", "echo ANCHOR"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// ui.action "tab" mounts anchor in a new tab
	if err := cli.EmitUIAction(ctx, daemon.UIAction{Kind: "tab", PaneID: anchor.ID, Focus: true}); err != nil {
		t.Fatal(err)
	}
	waitCond(t, 6*time.Second, func() bool {
		w.drainWork()
		return w.findDaemonLeaf("local", anchor.ID) != nil
	}, "ui.action tab did not mount anchor pane")

	// ui.action "split" with left + ratio 0.35
	leftChild, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
		Label:   "left-child",
		Command: []string{"cmd.exe", "/d", "/k", "echo LEFT"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.EmitUIAction(ctx, daemon.UIAction{
		Kind:         "split",
		PaneID:       leftChild.ID,
		SourcePaneID: anchor.ID,
		SplitDir:     "left",
		Ratio:        0.35,
		Focus:        true,
	}); err != nil {
		t.Fatal(err)
	}
	waitCond(t, 6*time.Second, func() bool {
		w.drainWork()
		return w.findDaemonLeaf("local", leftChild.ID) != nil
	}, "ui.action split left did not mount")

	anchorTab, _ := w.findDaemonTabAndLeaf("local", anchor.ID)
	if anchorTab.Root.Dir != DirH || anchorTab.Root.Percent != 35 || anchorTab.Root.Ch[0].DaemonPaneID != leftChild.ID {
		t.Fatalf("split left+ratio mismatch: dir=%d pct=%v ch0=%q",
			anchorTab.Root.Dir, anchorTab.Root.Percent, anchorTab.Root.Ch[0].DaemonPaneID)
	}

	// ui.action "split" with above + focus=false keeps focus on leftChild
	aboveChild, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
		Label:   "above-child",
		Command: []string{"cmd.exe", "/d", "/k", "echo ABOVE"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.EmitUIAction(ctx, daemon.UIAction{
		Kind:         "split",
		PaneID:       aboveChild.ID,
		SourcePaneID: leftChild.ID,
		SplitDir:     "above",
		Ratio:        0.4,
		Focus:        false,
	}); err != nil {
		t.Fatal(err)
	}
	waitCond(t, 6*time.Second, func() bool {
		w.drainWork()
		return w.findDaemonLeaf("local", aboveChild.ID) != nil
	}, "ui.action split above did not mount")

	splitParent, _ := anchorTab.parentOf(w.findDaemonLeaf("local", aboveChild.ID))
	if splitParent == nil || splitParent.Dir != DirV || splitParent.Percent != 40 || splitParent.Ch[0].DaemonPaneID != aboveChild.ID {
		t.Fatalf("split above mismatch: parent=%+v", splitParent)
	}
	if anchorTab.Focused == nil || anchorTab.Focused.DaemonPaneID != leftChild.ID {
		t.Fatalf("split with Focus=false unexpectedly moved focus to %+v", anchorTab.Focused)
	}

	_ = cli.KillPane(ctx, aboveChild.ID)
	_ = cli.KillPane(ctx, leftChild.ID)
	_ = cli.KillPane(ctx, anchor.ID)
}

func TestRexUIPaneNotifyProgressAndCLIAgentNotifications(t *testing.T) {
	testStore(t)
	settings.Current().Set(func(v *settings.Values) {
		v.Notifications.Enabled = true
		v.Notifications.OnCLIAgent = true
		v.Notifications.OnApproval = true
		v.Notifications.OnTurnDone = true
		v.Notifications.OnError = true
	})

	var mu sync.Mutex
	var got []notify.Event
	notify.SetDisabledForTest(false)
	notify.ResetRateLimitForTest()
	notify.SetHandler(func(ev notify.Event) {
		mu.Lock()
		got = append(got, ev)
		mu.Unlock()
	})
	defer notify.SetHandler(nil)

	w := newWS(t)
	defer w.CloseSources()
	winFocused := true
	w.winFocusedFn = func() bool { return winFocused }

	t1 := w.Tabs[0]
	t1.Focused.DaemonHost = "local"
	t1.Focused.DaemonPaneID = "p-prog"
	t1.Focused.DaemonLabel = "worker-pane"
	t2 := w.pushTabIn(&fakePane{title: "other-tab", cwd: t.TempDir()}, "other-tab", w.curSpaceKey())
	_ = t2
	// Active tab is now t2 (index 1); t1 is in background.

	// 1. Daemon pane.notify fires when pane is backgrounded.
	w.handleDaemonEvent("local", nil, daemon.Event{
		Type:   "pane.notify",
		Host:   "local",
		PaneID: "p-prog",
		Notify: &daemon.PaneNotify{Title: "Deploy", Body: "Finished", Urgency: notify.UrgencyCritical},
	})
	w.drainWork()
	mu.Lock()
	n1 := len(got)
	mu.Unlock()
	if n1 != 1 || got[0].Kind != notify.KindTerminal || got[0].Title != "Deploy" || got[0].Urgency != notify.UrgencyCritical {
		t.Fatalf("pane.notify background failed: %+v", got)
	}

	// Suppressed when pane IS focused in active window.
	notify.ResetRateLimitForTest()
	w.Activate(0)
	winFocused = true
	w.handleDaemonEvent("local", nil, daemon.Event{
		Type:   "pane.notify",
		Host:   "local",
		PaneID: "p-prog",
		Notify: &daemon.PaneNotify{Title: "Suppressed", Body: "Focused"},
	})
	w.drainWork()
	mu.Lock()
	n2 := len(got)
	mu.Unlock()
	if n2 != 1 {
		t.Fatalf("pane.notify should be suppressed when focused in active window: %+v", got)
	}

	// Fires when window itself is unfocused even on active tab!
	winFocused = false
	w.handleDaemonEvent("local", nil, daemon.Event{
		Type:   "pane.notify",
		Host:   "local",
		PaneID: "p-prog",
		Notify: &daemon.PaneNotify{Title: "UnfocusedWin", Body: "Ping"},
	})
	w.drainWork()
	mu.Lock()
	n3 := len(got)
	mu.Unlock()
	if n3 != 2 || got[1].Title != "UnfocusedWin" {
		t.Fatalf("pane.notify should fire when window unfocused: %+v", got)
	}

	// 2. CLI/terminal agent transition (OSC 7501 & screen rules) notifications + OnCLIAgent gating.
	notify.ResetRateLimitForTest()
	w.paneTold = map[*PaneNode]session.ProgramStatus{
		t1.Focused: {State: "working", App: "codex", Msg: "running tests"},
	}
	w.checkCLIAgentNotifications()
	// Transition working -> blocked while window is unfocused => fires KindCLIAgent!
	w.paneTold[t1.Focused] = session.ProgramStatus{State: "blocked", App: "codex", Msg: "Approve rm?"}
	w.checkCLIAgentNotifications()
	mu.Lock()
	n4 := len(got)
	mu.Unlock()
	if n4 != 3 || got[2].Kind != notify.KindCLIAgent || got[2].Urgency != notify.UrgencyCritical || !strings.Contains(got[2].Body, "Approve rm?") {
		t.Fatalf("CLI agent blocked transition notification mismatch: %+v", got)
	}

	// Disable OnCLIAgent => screen-rule transition into done must NOT notify.
	notify.ResetRateLimitForTest()
	settings.Current().Set(func(v *settings.Values) { v.Notifications.OnCLIAgent = false })
	w.paneTold = nil
	w.paneRule = map[*PaneNode]agentrules.Hit{
		t1.Focused: {Agent: "claude", State: "done"},
	}
	w.checkCLIAgentNotifications()
	mu.Lock()
	n5 := len(got)
	mu.Unlock()
	if n5 != 3 {
		t.Fatalf("OnCLIAgent=false should suppress CLI agent notification: %+v", got)
	}

	// 3. pane.progress event stores progress and renders 2px progress bar on tab & sidebar row!
	w.handleDaemonEvent("local", nil, daemon.Event{
		Type:   "pane.progress",
		Host:   "local",
		PaneID: "p-prog",
		Pane: &daemon.PaneInfo{
			ID:            "p-prog",
			ProgressState: session.ProgressNormal,
			Progress:      65,
			Epoch:         1,
			Revision:      2,
		},
	})
	w.drainWork()
	if st, pct := w.tabProgress(t1); st != session.ProgressNormal || pct != 65 {
		t.Fatalf("tabProgress = (%d, %d), want (1, 65)", st, pct)
	}

	w.OutlineOpen()
	w.explorerFor().frac = 1
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find("progress:1:65"); !ok {
		t.Fatalf("expected rendered progress bar label progress:1:65 in view")
	}
}

type fakeFindStopPane struct {
	fakePane
	findCalls int
	stopCalls int
}

func (f *fakeFindStopPane) OpenFind()    { f.findCalls++ }
func (f *fakeFindStopPane) StopSession() { f.stopCalls++ }

func TestRexUIKeybindingsActionsResizeAttentionAndCopyMode(t *testing.T) {
	testStore(t)
	t.Setenv("GOTTA_NO_DAEMON", "1")
	w := newWS(t)
	defer w.CloseSources()

	// 1. terminal:find and session:stop on interface-implementing leaf
	fsp := &fakeFindStopPane{fakePane: fakePane{title: "custom-leaf", cwd: t.TempDir()}}
	w.Tabs[0].Root = &PaneNode{Leaf: fsp}
	w.Tabs[0].Focused = w.Tabs[0].Root

	w.Run("terminal:find")
	if fsp.findCalls != 1 {
		t.Fatalf("terminal:find findCalls = %d, want 1", fsp.findCalls)
	}
	w.Run("session:stop")
	if fsp.stopCalls != 1 {
		t.Fatalf("session:stop stopCalls = %d, want 1", fsp.stopCalls)
	}

	// 2. terminal:find, terminal:copy-mode, and OnCopy on a real bare *termview.Pane
	sess, err := session.NewBare(80, 24, "powershell", t.TempDir())
	if err != nil {
		t.Fatalf("session.NewBare: %v", err)
	}
	tp, err := termview.NewOn(sess, theme.Dark)
	if err != nil {
		sess.Close()
		t.Fatalf("termview.NewOn: %v", err)
	}
	defer tp.Close()
	w.wireTerminalPane(tp)
	termTab := w.pushTabIn(tp, "term", w.curSpaceKey())
	_ = termTab

	w.Run("terminal:find")
	if !tp.FindOpen() {
		t.Fatal("terminal:find did not open find bar on *termview.Pane")
	}
	w.Run("terminal:copy-mode")
	if !tp.InCopyMode() {
		t.Fatal("terminal:copy-mode did not enter copy mode on *termview.Pane")
	}
	w.Run("terminal:copy-mode")
	if tp.InCopyMode() {
		t.Fatal("second terminal:copy-mode did not exit copy mode")
	}
	tp.OnCopy("hello-clip")
	if w.notice != i18n.T("gotta.copymode.copied") {
		t.Fatalf("tp.OnCopy notice = %q, want %q", w.notice, i18n.T("gotta.copymode.copied"))
	}

	// 3. tab:toggle-unread & tab:pin
	w.Run("tab:toggle-unread")
	if !w.ActiveTab().Unread {
		t.Fatal("tab:toggle-unread did not set Unread=true")
	}
	w.Run("tab:toggle-unread")
	if w.ActiveTab().Unread {
		t.Fatal("second tab:toggle-unread did not clear Unread")
	}
	w.Run("tab:pin")
	if !w.ActiveTab().Pinned {
		t.Fatal("tab:pin did not pin active tab")
	}
	w.Run("tab:pin")
	if w.ActiveTab().Pinned {
		t.Fatal("second tab:pin did not unpin active tab")
	}

	// 4. pane:go-to & file:open-palette
	w.Run("pane:go-to")
	if !w.paletteOpen || w.pal.mode != "goto" || w.pal.tab != palTabAll {
		t.Fatalf("pane:go-to palette state = open:%v mode:%q tab:%d", w.paletteOpen, w.pal.mode, w.pal.tab)
	}
	w.ClosePalette()

	w.Run("file:open-palette")
	if !w.paletteOpen || w.pal.mode != "files" || w.pal.tab != palTabFiles {
		t.Fatalf("file:open-palette state = open:%v mode:%q tab:%d", w.paletteOpen, w.pal.mode, w.pal.tab)
	}
	w.ClosePalette()

	// 5. workspace:activity-mode & workspace:overview
	settings.Current().Set(func(v *settings.Values) { v.SidebarActivityMode = false })
	w.Run("workspace:activity-mode")
	if !settings.Current().Values().SidebarActivityMode {
		t.Fatal("workspace:activity-mode did not enable SidebarActivityMode")
	}
	w.Run("workspace:activity-mode")
	if settings.Current().Values().SidebarActivityMode {
		t.Fatal("second workspace:activity-mode did not disable SidebarActivityMode")
	}

	w.Run("workspace:overview")
	if _, isOv := w.ActiveTab().Focused.Leaf.(*OverviewPane); !isOv {
		t.Fatalf("workspace:overview opened %T, want *OverviewPane", w.ActiveTab().Focused.Leaf)
	}

	// 6. pane:resize-left / right / up / down with clamping [15..85]
	rTab := w.pushTabIn(&fakePane{title: "a"}, "resize-tab", w.curSpaceKey())
	leftLeaf := &PaneNode{Leaf: &fakePane{title: "L"}}
	topRight := &PaneNode{Leaf: &fakePane{title: "TR"}}
	botRight := &PaneNode{Leaf: &fakePane{title: "BR"}}
	rTab.Root = &PaneNode{
		Dir:     DirH,
		Percent: 50,
		Ch: [2]*PaneNode{
			leftLeaf,
			{
				Dir:     DirV,
				Percent: 50,
				Ch:      [2]*PaneNode{topRight, botRight},
			},
		},
	}
	rTab.Focused = topRight
	w.Run("pane:resize-right")
	if rTab.Root.Percent != 55 {
		t.Fatalf("pane:resize-right Root.Percent = %v, want 55", rTab.Root.Percent)
	}
	w.Run("pane:resize-left")
	if rTab.Root.Percent != 50 {
		t.Fatalf("pane:resize-left Root.Percent = %v, want 50", rTab.Root.Percent)
	}
	w.Run("pane:resize-down")
	if rTab.Root.Ch[1].Percent != 55 {
		t.Fatalf("pane:resize-down V.Percent = %v, want 55", rTab.Root.Ch[1].Percent)
	}
	for i := 0; i < 20; i++ {
		w.Run("pane:resize-up")
	}
	if rTab.Root.Ch[1].Percent != 15 {
		t.Fatalf("pane:resize-up clamp = %v, want 15", rTab.Root.Ch[1].Percent)
	}
	for i := 0; i < 25; i++ {
		w.Run("pane:resize-down")
	}
	if rTab.Root.Ch[1].Percent != 85 {
		t.Fatalf("pane:resize-down clamp = %v, want 85", rTab.Root.Ch[1].Percent)
	}

	// 7. agent:next-attention cycling blocked > error > done, and empty notice
	w.Run("agent:next-attention")
	if w.notice != i18n.T("gotta.attention.none") {
		t.Fatalf("empty agent:next-attention notice = %q, want %q", w.notice, i18n.T("gotta.attention.none"))
	}

	doneSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi", AgentName: "DonePi", TargetID: "local", Cwd: t.TempDir(), State: agentproto.StateDone,
	})
	errSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "claude", AgentName: "ErrClaude", TargetID: "local", Cwd: t.TempDir(), State: agentproto.StateError,
	})
	doneTab := w.pushTabIn(NewAgentSessionPane(w, doneSess, LaunchAgentRequest{AgentID: "pi", Label: "DonePi"}), "DonePi", w.curSpaceKey())
	errTab := w.pushTabIn(NewAgentSessionPane(w, errSess, LaunchAgentRequest{AgentID: "claude", Label: "ErrClaude"}), "ErrClaude", w.curSpaceKey())
	cliBlockedTab := w.pushTabIn(&fakePane{title: "cli-blocked", cwd: t.TempDir()}, "cli-blocked", w.curSpaceKey())
	w.paneTold = map[*PaneNode]session.ProgramStatus{
		cliBlockedTab.Focused: {State: "blocked", App: "codex", Msg: "Need approval"},
	}
	w.Activate(0)

	w.Run("agent:next-attention")
	if w.ActiveTab() != cliBlockedTab {
		t.Fatalf("1st Alt+A focused %q, want blocked cli tab", w.ActiveTab().Title())
	}
	w.Run("agent:next-attention")
	if w.ActiveTab() != errTab {
		t.Fatalf("2nd Alt+A focused %q, want error agent tab", w.ActiveTab().Title())
	}
	w.Run("agent:next-attention")
	if w.ActiveTab() != doneTab {
		t.Fatalf("3rd Alt+A focused %q, want done agent tab", w.ActiveTab().Title())
	}
	w.Run("agent:next-attention")
	if w.ActiveTab() != cliBlockedTab {
		t.Fatalf("4th Alt+A wrap focused %q, want blocked cli tab", w.ActiveTab().Title())
	}

	// 8. editor:goto-line opens prompt and moves cursor to target line
	tmp := filepath.Join(t.TempDir(), "goto.go")
	_ = os.WriteFile(tmp, []byte("a\nb\nc\nd\ne\n"), 0o644)
	if err := w.OpenPath(tmp, 1, 1); err != nil {
		t.Fatalf("OpenPath: %v", err)
	}
	w.Run("editor:goto-line")
	if w.askText == nil || !w.askText.open || w.askText.onYes == nil {
		t.Fatal("editor:goto-line did not open prompt")
	}
	w.askText.onYes("4:2")
	if ep := w.focusedEditor(); ep == nil || ep.Active() == nil || ep.Active().St == nil {
		t.Fatal("focused editor missing active state")
	} else if pos := ep.Active().St.CursorPos(); pos.Line != 3 || pos.Col != 1 {
		t.Fatalf("editor cursor = (%d,%d), want (3,1)", pos.Line, pos.Col)
	}
}

func TestRexUIActivityModeAttentionBadgeAndProjectTreePolish(t *testing.T) {
	testStore(t)
	settings.Current().Set(func(v *settings.Values) {
		v.SidebarActivityMode = false
		v.SidebarActivityGroup = "priority"
		v.Notifications.BadgeCount = true
	})

	w := newWS(t)
	defer w.CloseSources()

	projOld := filepath.Join(t.TempDir(), "alpha-old")
	projNew := filepath.Join(t.TempDir(), "zeta-new")
	_ = os.MkdirAll(projOld, 0o755)
	_ = os.MkdirAll(projNew, 0o755)

	tOld := time.Now().Add(-2 * time.Hour)
	tNew := time.Now().Add(-5 * time.Minute)

	parentSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "claude",
		AgentName: "ParentClaude",
		TargetID:  "local",
		Cwd:       projNew,
		SessionID: "sess-parent-1",
		State:     agentproto.StateBlocked,
		StartedAt: tNew,
	})
	childSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:         "claude",
		AgentName:       "ChildFork",
		TargetID:        "local",
		Cwd:             projNew,
		SessionID:       "sess-child-2",
		ParentSessionID: "sess-parent-1",
		State:           agentproto.StateError,
		StartedAt:       tNew.Add(time.Minute),
	})
	oldSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "OldCodex",
		TargetID:  "local",
		Cwd:       projOld,
		SessionID: "sess-old-3",
		State:     agentproto.StateWorking,
		StartedAt: tOld,
	})

	w.Tabs = nil
	w.Active = -1
	w.pushTabIn(NewAgentSessionPane(w, oldSess, LaunchAgentRequest{AgentID: "codex", TargetID: "local", Cwd: projOld, Label: "OldCodex"}), "OldCodex", w.curSpaceKey())
	w.pushTabIn(NewAgentSessionPane(w, parentSess, LaunchAgentRequest{AgentID: "claude", TargetID: "local", Cwd: projNew, Label: "ParentClaude"}), "ParentClaude", w.curSpaceKey())
	w.pushTabIn(NewAgentSessionPane(w, childSess, LaunchAgentRequest{AgentID: "claude", TargetID: "local", Cwd: projNew, Label: "ChildFork"}), "ChildFork", w.curSpaceKey())

	// Stamp explicit timestamps to test deterministic recency sort (zeta-new newer than alpha-old).
	w.projectUpdatedAt = map[string]time.Time{
		w.projectKeyFor("local", projOld): tOld,
		w.projectKeyFor("local", projNew): tNew,
	}

	_, projects := w.sidebarProjects("")
	if len(projects) != 2 {
		t.Fatalf("expected 2 projects, got %d", len(projects))
	}
	if projects[0].name != "zeta-new" || projects[1].name != "alpha-old" {
		t.Fatalf("projects not sorted by most-recently-updated: got [%s, %s]", projects[0].name, projects[1].name)
	}
	// Verify child session is nested directly under parent with depth == 1.
	if len(projects[0].sessions) != 2 || projects[0].sessions[0].title != "ParentClaude" || projects[0].sessions[0].depth != 0 ||
		projects[0].sessions[1].title != "ChildFork" || projects[0].sessions[1].depth != 1 {
		t.Fatalf("expected ChildFork nested under ParentClaude: %+v", projects[0].sessions)
	}

	w.OutlineOpen()
	w.explorerFor().frac = 1
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	tt.Frame()

	// Overview icon button badge shows total blocked (1) + error (1) = 2!
	if !tt.HasText("2") {
		t.Fatalf("expected attention badge '2' (blocked+error) in sidebar header: %v", tt.Texts())
	}

	// Toggling Notifications.BadgeCount off hides the badge count.
	settings.Current().Set(func(v *settings.Values) { v.Notifications.BadgeCount = false })
	tt.Frame()
	// Activity Mode toggle button in sidebar header switches to Activity Mode!
	actBtn, ok := tt.Find(i18n.T("gotta.activity.toggle"))
	if !ok || actBtn.W > 32 {
		t.Fatalf("missing compact Activity Mode icon button in sidebar header: ok=%v rect=%+v", ok, actBtn)
	}
	tt.ClickAt(actBtn.X+actBtn.W/2, actBtn.Y+actBtn.H/2)
	tt.Frame()
	if !settings.Current().Values().SidebarActivityMode {
		t.Fatal("clicking Activity Mode icon button did not enable SidebarActivityMode")
	}
	for _, want := range []string{
		i18n.T("gotta.activity.title"),
		i18n.T("gotta.activity.needs_attention"),
		i18n.T("gotta.activity.working"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("Activity Mode (priority) missing %q: %v", want, tt.Texts())
		}
	}

	// Click icon-only Priority/Session group toggle -> switches to "session" grouping.
	grpBtn, ok := tt.Find(i18n.T("gotta.activity.group_priority"))
	if !ok || grpBtn.W > 32 {
		t.Fatalf("missing Activity group toggle icon button: ok=%v rect=%+v", ok, grpBtn)
	}
	tt.ClickAt(grpBtn.X+grpBtn.W/2, grpBtn.Y+grpBtn.H/2)
	tt.Frame()
	if settings.Current().Values().SidebarActivityGroup != "session" {
		t.Fatalf("SidebarActivityGroup = %q, want session", settings.Current().Values().SidebarActivityGroup)
	}
	if !tt.HasText("zeta-new") || !tt.HasText("alpha-old") {
		t.Fatalf("Activity Mode (session) missing project session groups: %v", tt.Texts())
	}
}

func TestRexUIForkAgentSessionPriorEntriesAndNativeFork(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	// 1. Non-native fork preserves PriorEntries sliced up to upToEntryID + HandoffContext + ParentSessionID.
	demo := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "claude",
		AgentName: "Claude",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		SessionID: "sess-src-1",
		Entries: []agentproto.Entry{
			{ID: "e-1", Kind: agentproto.EntryUser, TurnID: "turn-1", Text: "Step 1"},
			{ID: "e-2", Kind: agentproto.EntryAssistant, TurnID: "turn-1", Text: "Done 1"},
			{ID: "e-3", Kind: agentproto.EntryUser, TurnID: "turn-2", Text: "Step 2"},
		},
	})
	srcPane := NewAgentSessionPane(w, demo, LaunchAgentRequest{AgentID: "claude", TargetID: "local", Label: "Main"})
	var gotReq LaunchAgentRequest
	w.forkAgentHook = func(req LaunchAgentRequest) { gotReq = req }
	w.ForkAgentSession(srcPane, "e-2")

	if gotReq.ParentSessionID != "sess-src-1" || len(gotReq.PriorEntries) != 2 || gotReq.PriorEntries[1].ID != "e-2" || gotReq.HandoffContext == "" {
		t.Fatalf("non-native ForkAgentSession req mismatch: %+v", gotReq)
	}

	// 2. Native fork extracts TurnID from upToEntryID, calls Sess.Fork(ctx, turnID), and passes ResumeSessionID + PriorEntries.
	mode := "fake-rex-native-fork"
	drv := &fakeRexProxyDriver{forkNextID: "native-fork-99"}
	agentproto.RegisterProtocol(agentproto.ProtocolSpec{
		ID:        mode,
		NewDriver: func() agentproto.Driver { return drv },
	})
	pp := agentproto.NewPipePair()
	preset, _ := agentcli.FindPreset("codex")
	preset.StructuredMode = mode
	opts := agentproto.SessionOpts{
		Agent: preset,
		Cwd:   t.TempDir(),
		PriorEntries: []agentproto.Entry{
			{ID: "u1", Kind: agentproto.EntryUser, TurnID: "turn-alpha", Text: "Hello"},
			{ID: "a1", Kind: agentproto.EntryAssistant, TurnID: "turn-alpha", Text: "World"},
			{ID: "u2", Kind: agentproto.EntryUser, TurnID: "turn-beta", Text: "Later"},
		},
	}
	liveSess, err := agentproto.NewSessionWithTransport(context.Background(), pp.Client, opts)
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer liveSess.Close()

	srcNative := NewAgentSessionPane(w, liveSess, LaunchAgentRequest{AgentID: "codex", TargetID: "local", Label: "Codex"})
	gotNative := make(chan LaunchAgentRequest, 1)
	w.forkAgentHook = func(req LaunchAgentRequest) { gotNative <- req }
	w.ForkAgentSession(srcNative, "a1")

	var nativeReq LaunchAgentRequest
	waitCond(t, 3*time.Second, func() bool {
		w.drainWork()
		select {
		case nativeReq = <-gotNative:
			return true
		default:
			return false
		}
	}, "native ForkAgentSession did not dispatch launch request")

	if nativeReq.ResumeSessionID != "native-fork-99" || len(nativeReq.PriorEntries) != 2 {
		t.Fatalf("native ForkAgentSession mismatch: resume=%q prior=%d", nativeReq.ResumeSessionID, len(nativeReq.PriorEntries))
	}
	drv.mu.Lock()
	forkTurns := append([]string(nil), drv.forkTurnIDs...)
	drv.mu.Unlock()
	if len(forkTurns) != 1 || forkTurns[0] != "turn-alpha" {
		t.Fatalf("native Fork did not pass extracted turnID 'turn-alpha': got %v", forkTurns)
	}
}

func TestRexUIDefaultDaemonGUITabsResumePolicyAndSettings(t *testing.T) {
	testStore(t)
	stateDir := t.TempDir()
	srv, err := daemon.NewServer(daemon.Options{
		StateDir:   stateDir,
		Host:       "local",
		HTTPListen: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cli, err := daemon.Dial(ctx, srv.Addr(), srv.Token())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	w := newWS(t)
	w.daemonMgrFor().stateDirOverride = stateDir
	w.AttachDaemonClient("local", cli)
	defer w.DetachDaemons()

	// 1. Default daemon-backed GUI tabs & splits when enabled.
	settings.Current().Set(func(v *settings.Values) {
		v.DaemonEnabled = true
		v.DaemonDefaultForGUITabs = true
	})
	if err := w.AddTab(t.TempDir()); err != nil {
		t.Fatalf("AddTab daemon-backed: %v", err)
	}
	newTab := w.ActiveTab()
	if newTab == nil || newTab.Focused == nil || newTab.Focused.DaemonPaneID == "" {
		t.Fatalf("expected AddTab to route through local daemon when DaemonDefaultForGUITabs=true, got %+v", newTab.Focused)
	}
	tabPaneID := newTab.Focused.DaemonPaneID

	if err := newTab.Split(w, DirH, true); err != nil {
		t.Fatalf("Tab.Split daemon-backed: %v", err)
	}
	if newTab.Focused == nil || newTab.Focused.DaemonPaneID == "" || newTab.Focused.DaemonPaneID == tabPaneID {
		t.Fatalf("expected Tab.Split to route through local daemon, got %+v", newTab.Focused)
	}
	splitPaneID := newTab.Focused.DaemonPaneID

	panes, err := cli.ListPanes(ctx, "")
	if err != nil || len(panes) < 2 {
		t.Fatalf("daemon ListPanes = %d (err=%v), want >=2", len(panes), err)
	}

	// Clean up spawned shell panes before testing fallback.
	_ = cli.KillPane(ctx, tabPaneID)
	_ = cli.KillPane(ctx, splitPaneID)

	// 2. Disabling DaemonDefaultForGUITabs falls back to w.NewPane.
	settings.Current().Set(func(v *settings.Values) {
		v.DaemonDefaultForGUITabs = false
	})
	if err := w.AddTab(""); err != nil {
		t.Fatalf("AddTab fallback: %v", err)
	}
	if w.ActiveTab().Focused.DaemonPaneID != "" {
		t.Fatalf("expected fallback non-daemon tab when DaemonDefaultForGUITabs=false, got %q", w.ActiveTab().Focused.DaemonPaneID)
	}

	// 3. Resume policy TOML sync preserves custom sections and updates strip_dangerous_flags.
	customToml := "[programs.claude]\nenabled = true\ntrusted_flags = [\"--yolo\"]\n"
	if err := os.WriteFile(filepath.Join(stateDir, "resume_policy.toml"), []byte(customToml), 0o600); err != nil {
		t.Fatal(err)
	}
	syncResumePolicyFile(stateDir, false)
	pol := daemon.LoadResumePolicy(stateDir)
	if pol.StripDangerousFlags {
		t.Fatal("expected StripDangerousFlags=false after sync")
	}
	if len(pol.Programs["claude"].TrustedFlags) != 1 {
		t.Fatalf("custom [programs.claude] lost during sync: %+v", pol.Programs["claude"])
	}
	syncResumePolicyFile(stateDir, true)
	pol = daemon.LoadResumePolicy(stateDir)
	if !pol.StripDangerousFlags {
		t.Fatal("expected StripDangerousFlags=true after second sync")
	}

	// 4. Web Companion URL + Token helpers & all Wave 1B settings rows render cleanly.
	if u := w.LocalWebCompanionURL(); !strings.HasPrefix(u, "http://127.0.0.1:") {
		t.Fatalf("LocalWebCompanionURL = %q, want http://127.0.0.1:*", u)
	}
	if tok := w.LocalDaemonToken(); tok != srv.Token() {
		t.Fatalf("LocalDaemonToken mismatch: got %q", tok)
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 900)
	w.OpenSettingsPage("Agents")
	tt.Frame()
	for _, want := range []string{
		i18n.T("gotta.settings.daemon_gui_tabs"),
		i18n.T("gotta.resume.strip_dangerous"),
		i18n.T("gotta.settings.web_companion_addr"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("Settings -> Agents missing %q: %v", want, tt.Texts())
		}
	}
	if _, ok := tt.Find(i18n.T("gotta.companion.copy_token")); !ok {
		t.Fatalf("Settings -> Agents missing copy token button: %v", tt.Texts())
	}

	w.OpenSettingsPage("Notifications")
	tt.Frame()
	for _, want := range []string{
		i18n.T("gotta.settings.notify_cli_agent"),
		i18n.T("gotta.settings.notify_badge_count"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("Settings -> Notifications missing %q: %v", want, tt.Texts())
		}
	}

	w.OpenSettingsPage("Appearance")
	tt.Frame()
	for _, want := range []string{
		i18n.T("gotta.settings.sidebar_activity_mode"),
		i18n.T("gotta.settings.sidebar_activity_group"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("Settings -> Appearance missing %q: %v", want, tt.Texts())
		}
	}
}
