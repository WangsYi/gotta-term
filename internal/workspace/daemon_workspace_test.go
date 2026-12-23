package workspace

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"gotta/internal/agentproto"
	"gotta/internal/daemon"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

func waitCond(t *testing.T, timeout time.Duration, fn func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal(msg)
}

func TestWorkspaceDaemonDetachReattachLabelSplitAndAgents(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	srv, err := daemon.NewServer(daemon.Options{StateDir: dir, Host: "local"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cli, err := daemon.DialStateDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	w := newWS(t)
	w.AttachDaemonClient("local", cli)
	defer w.DetachDaemons()

	// 1. Spawn a background pane on the daemon directly (unattached initially)
	// and verify it appears under BACKGROUND in the navigator + OSC 7501 agent list.
	msgB64 := base64.StdEncoding.EncodeToString([]byte("Approve test run?"))
	bgPane, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
		Label: "bg-agent",
		Command: []string{
			"powershell.exe", "-NoProfile", "-Command",
			"Write-Output ([char]27 + ']7501;state=blocked:app=codex:kind=permission:msg=" + msgB64 + "' + [char]7); Start-Sleep -Seconds 30",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	waitCond(t, 8*time.Second, func() bool {
		w.drainWork()
		for _, r := range w.navAgentEntries() {
			if r.daemonPaneID == bgPane.ID && r.name == "codex" && r.state == "blocked" {
				return true
			}
		}
		return false
	}, "background daemon pane did not appear in merged navAgentEntries")

	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("bg-agent") || !tt.HasText(i18n.T("gotta.sidebar.bg_badge")) {
		t.Fatalf("navigator missing background daemon row: %v", tt.Texts())
	}

	// 2. Reattach background pane into a live tab, verify label pill & rename.
	w.ReattachBackgroundPane("local", bgPane.ID)
	waitCond(t, 5*time.Second, func() bool {
		w.drainWork()
		return w.findDaemonLeaf("local", bgPane.ID) != nil
	}, "reattached pane never mounted into workspace")

	leaf := w.findDaemonLeaf("local", bgPane.ID)
	if leaf.DaemonLabel != "bg-agent" {
		t.Fatalf("leaf DaemonLabel = %q, want bg-agent", leaf.DaemonLabel)
	}

	w.RenameDaemonPane("local", bgPane.ID, "worker-1")
	waitCond(t, 5*time.Second, func() bool {
		w.drainWork()
		return leaf.DaemonLabel == "worker-1"
	}, "RenameDaemonPane did not update live leaf label")

	// 3. Emit ui.action split from CLI and verify GUI splits live.
	splitPane, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
		Label:   "cli-split",
		Command: []string{"cmd.exe", "/d", "/k", "echo SPLIT_CHILD"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.EmitUIAction(ctx, daemon.UIAction{
		Kind:         "split",
		PaneID:       splitPane.ID,
		SourcePaneID: bgPane.ID,
		SplitDir:     "right",
		Focus:        true,
	}); err != nil {
		t.Fatal(err)
	}
	waitCond(t, 5*time.Second, func() bool {
		w.drainWork()
		return w.findDaemonLeaf("local", splitPane.ID) != nil
	}, "ui.action split did not mount child pane live")

	tb, childLeaf := w.findDaemonTabAndLeaf("local", splitPane.ID)
	if tb.LeafCount() < 2 {
		t.Fatalf("expected split tab to hold >=2 leaves, got %d", tb.LeafCount())
	}

	// 4. DetachPaneToBackground removes leaf from UI while keeping daemon pane alive.
	w.DetachPaneToBackground(tb, childLeaf)
	waitCond(t, 4*time.Second, func() bool {
		w.drainWork()
		p, err := cli.InspectPane(ctx, splitPane.ID)
		return err == nil && p.Running && w.findDaemonLeaf("local", splitPane.ID) == nil
	}, "DetachPaneToBackground either failed to detach or killed daemon pane")

	// Explicit KillBackgroundPane ends it.
	w.KillBackgroundPane("local", splitPane.ID)
	w.KillBackgroundPane("local", bgPane.ID)
}

func TestDaemonAndSkillModalsAndSettingsRender(t *testing.T) {
	testStore(t)
	settings.Current().Set(func(v *settings.Values) {
		v.DaemonEnabled = true
	})
	w := newWS(t)

	// Open Orca-style Quick Launch modal and verify direct launch controls render.
	w.OpenAgentLaunchDialog()
	if w.quickLaunch == nil || !w.quickLaunch.open {
		t.Fatal("expected Quick Launch modal to be open")
	}
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.quicklaunch.terminal")) || !tt.HasText("Claude Code") || !tt.HasText(i18n.T("gotta.env.sidebar_hub")) {
		t.Fatalf("Quick Launch modal missing controls: %v", tt.Texts())
	}

	// Open Settings -> Features and verify Daemon & Agent Skills section renders.
	w.OpenSettingsPage("Features")
	tt2 := frameOutline(w)
	tt2.Frame()
	joined := strings.Join(tt2.Texts(), " ")
	if !strings.Contains(joined, i18n.T("gotta.skill.setup_btn")) {
		t.Fatalf("Features settings missing skill setup button: %v", tt2.Texts())
	}
}

type fakeWSAgentDriver struct {
	emit func(agentproto.Event)
}

func (f *fakeWSAgentDriver) Name() string { return "fake-ws-rpc" }
func (f *fakeWSAgentDriver) Start(_ context.Context, _ agentproto.Transport, _ agentproto.SessionOpts, emit func(agentproto.Event)) error {
	f.emit = emit
	emit(agentproto.Event{Kind: "state", State: agentproto.StateIdle})
	return nil
}
func (f *fakeWSAgentDriver) SendPrompt(_ context.Context, text string) error {
	go func() {
		f.emit(agentproto.Event{Kind: "state", State: agentproto.StateWorking})
		f.emit(agentproto.Event{Kind: "text_delta", Text: "ws-echo:" + text})
		f.emit(agentproto.Event{Kind: "turn_done"})
	}()
	return nil
}
func (f *fakeWSAgentDriver) RespondApproval(context.Context, string, string, bool) error { return nil }
func (f *fakeWSAgentDriver) Cancel(context.Context) error                                { return nil }
func (f *fakeWSAgentDriver) Close() error                                                { return nil }

func TestDaemonPersistentNativeAgentDetachReattachAndRestore(t *testing.T) {
	testStore(t)
	mode := "fake-ws-daemon-agent"
	agentproto.RegisterProtocol(agentproto.ProtocolSpec{
		ID:        mode,
		NewDriver: func() agentproto.Driver { return &fakeWSAgentDriver{} },
	})

	dir := t.TempDir()
	srv, err := daemon.NewServer(daemon.Options{StateDir: dir, Host: "local", Version: "0.2.0-test"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.SetAgentSessionFactory(func(ctx context.Context, opts agentproto.SessionOpts) (*agentproto.Session, error) {
		opts.Agent.StructuredMode = mode
		pp := agentproto.NewPipePair()
		return agentproto.NewSessionWithTransport(ctx, pp.Client, opts)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cli, err := daemon.DialStateDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}

	w := newWS(t)
	w.AttachDaemonClient("local", cli)
	defer w.DetachDaemons()

	projDir := t.TempDir()
	created, err := cli.CreateAgent(ctx, daemon.CreateAgentRequest{
		Label:   "persist-pi",
		AgentID: "pi",
		Cwd:     projDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	w.refreshDaemonHost("local")
	waitCond(t, 4*time.Second, func() bool {
		w.drainWork()
		foundNav := false
		for _, r := range w.navAgentEntries() {
			if r.daemonAgentID == created.Info.ID {
				foundNav = true
				break
			}
		}
		foundProj := false
		_, projs := w.sidebarProjects("")
		for _, p := range projs {
			for _, bg := range p.background {
				if bg.daemonAgent != nil && bg.daemonAgent.ID == created.Info.ID {
					foundProj = true
					break
				}
			}
		}
		return foundNav && foundProj
	}, "background daemon native agent missing from navAgentEntries or sidebarProjects")

	// 2. Reattach into workspace, send prompt, verify reply arrives.
	w.ReattachBackgroundAgent("local", created.Info.ID)
	waitCond(t, 4*time.Second, func() bool {
		w.drainWork()
		return w.findDaemonAgentLeaf("local", created.Info.ID) != nil
	}, "ReattachBackgroundAgent failed to mount native agent leaf")

	tb, leaf := w.findDaemonAgentTabAndLeaf("local", created.Info.ID)
	ap, ok := leaf.Leaf.(*AgentSessionPane)
	if !ok || ap.Sess == nil || !ap.Sess.IsDaemonBacked() {
		t.Fatalf("expected daemon-backed *AgentSessionPane, got %T", leaf.Leaf)
	}
	if err := ap.Sess.SendPrompt(ctx, "ping"); err != nil {
		t.Fatalf("SendPrompt: %v", err)
	}
	waitCond(t, 4*time.Second, func() bool {
		for _, e := range ap.Sess.Snapshot().Entries {
			if e.Kind == agentproto.EntryAssistant && strings.Contains(e.Text, "ws-echo:ping") {
				return true
			}
		}
		return false
	}, "daemon native agent did not echo prompt")

	// 3. DetachPaneToBackground keeps daemon agent alive and running.
	w.DetachPaneToBackground(tb, leaf)
	waitCond(t, 4*time.Second, func() bool {
		w.drainWork()
		insp, ierr := cli.InspectAgent(ctx, created.Info.ID)
		return ierr == nil && insp.Info.Running && insp.Info.AttachedCount == 0 && w.findDaemonAgentLeaf("local", created.Info.ID) == nil
	}, "DetachPaneToBackground failed or killed daemon agent")

	// 4. Reattach again, Save + Apply into a new Workspace restores the leaf and entries!
	w.ReattachBackgroundAgent("local", created.Info.ID)
	waitCond(t, 4*time.Second, func() bool {
		w.drainWork()
		return w.findDaemonAgentLeaf("local", created.Info.ID) != nil
	}, "second ReattachBackgroundAgent failed")

	if err := w.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	saved := Load()
	if saved == nil {
		t.Fatal("Load returned nil")
	}

	w2 := newWS(t)
	w2.AttachDaemonClient("local", cli)
	defer w2.DetachDaemons()
	w2.Apply(saved)

	tb2, restoredLeaf := w2.findDaemonAgentTabAndLeaf("local", created.Info.ID)
	if restoredLeaf == nil {
		t.Fatal("Apply did not restore daemon native agent leaf")
	}
	rap, ok := restoredLeaf.Leaf.(*AgentSessionPane)
	if !ok {
		t.Fatalf("restored leaf = %T, want *AgentSessionPane", restoredLeaf.Leaf)
	}
	sawPing := false
	for _, e := range rap.Sess.Snapshot().Entries {
		if e.Kind == agentproto.EntryAssistant && strings.Contains(e.Text, "ws-echo:ping") {
			sawPing = true
			break
		}
	}
	if !sawPing {
		t.Fatalf("restored native agent missing ws-echo:ping: %+v", rap.Sess.Snapshot().Entries)
	}

	// 5. Explicit tab close kills daemon agent.
	tb2.ClosePane(w2, restoredLeaf)
	waitCond(t, 4*time.Second, func() bool {
		_, ierr := cli.InspectAgent(ctx, created.Info.ID)
		return ierr != nil
	}, "explicit ClosePane did not kill daemon native agent")
}

func TestRestoreNativeAgentFallsBackToResumeWithTranscriptAfterDaemonRestart(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	projDir := t.TempDir()
	demo := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:       "pi",
		AgentName:     "Pi",
		Protocol:      "pi-rpc",
		TargetID:      "local",
		Cwd:           projDir,
		SessionID:     "sess-abc-123",
		ThinkingLevel: "high",
		Usage:         agentproto.Usage{Model: "litellm/glm-5.3-flash"},
		State:         agentproto.StateDone,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Timestamp: time.Now(), Text: "Fix the bug"},
			{ID: "a-1", Kind: agentproto.EntryAssistant, Timestamp: time.Now(), Text: "Bug fixed!"},
		},
		StartedAt: time.Now(),
	})
	ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "pi",
		Cwd:      projDir,
		Label:    "bugfix-pi",
	})
	w.Tabs[0].Focused.Leaf = ap
	w.Tabs[0].Focused.TargetID = "local"
	w.Tabs[0].Focused.DaemonLabel = "bugfix-pi"
	w.Tabs[0].Focused.DaemonCwd = projDir

	if err := w.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	saved := Load()
	if saved == nil || len(saved.Tabs) != 1 || saved.Tabs[0].Root == nil {
		t.Fatalf("unexpected Load result: %+v", saved)
	}
	root := saved.Tabs[0].Root
	if root.AgentID != "pi" || root.AgentResumeToken != "sess-abc-123" ||
		root.AgentModel != "litellm/glm-5.3-flash" || root.AgentThinking != "high" ||
		root.AgentSnapshotID == "" {
		t.Fatalf("saved NodeState missing native agent metadata: %+v", root)
	}

	// Restore into a fresh Workspace with NO daemon running (simulates PC reboot / Quit Completely).
	w2 := newWS(t)
	defer w2.CloseSources()
	var gotReq *LaunchAgentRequest
	w2.resumeAgentHook = func(req LaunchAgentRequest) {
		cp := req
		gotReq = &cp
	}
	w2.Apply(saved)
	w2.drainWork()

	restoredNode := w2.Tabs[0].Focused
	rap, ok := restoredNode.Leaf.(*AgentSessionPane)
	if !ok {
		t.Fatalf("restored leaf = %T, want *AgentSessionPane (must not fall back to plain shell)", restoredNode.Leaf)
	}
	entries := rap.Sess.Snapshot().Entries
	if len(entries) != 2 || !strings.Contains(entries[1].Text, "Bug fixed!") {
		t.Fatalf("restored placeholder missing prior transcript: %+v", entries)
	}
	if gotReq == nil {
		t.Fatal("expected resumeAgentHook to be invoked after Apply + drainWork")
	}
	if gotReq.AgentID != "pi" || gotReq.ResumeSessionID != "sess-abc-123" ||
		gotReq.Model != "litellm/glm-5.3-flash" || gotReq.ThinkingLevel != "high" ||
		gotReq.Placement != "replace" || len(gotReq.PriorEntries) != 2 {
		t.Fatalf("resumeAgentHook got unexpected req: %+v", gotReq)
	}
}

func TestRestoreRemoteDaemonPaneUsesReconnectingPlaceholderAndReattaches(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	saved := &WinState{
		Tabs: []TabState{{
			Rename: "remote-cli",
			Root: &NodeState{
				DaemonHost:   "dgx-head",
				DaemonPaneID: "p-99",
				DaemonLabel:  "train-job",
				Cwd:          "/home/wangs/llm",
				TargetID:     "ssh:dgx-head",
			},
		}},
		Active: 0,
	}
	w.Apply(saved)

	leaf := w.Tabs[0].Focused
	if _, ok := leaf.Leaf.(*reconnectingPane); !ok {
		t.Fatalf("expected *reconnectingPane placeholder for offline remote daemon pane, got %T", leaf.Leaf)
	}
	if leaf.DaemonHost != "dgx-head" || leaf.DaemonPaneID != "p-99" || leaf.DaemonCwd != "/home/wangs/llm" || leaf.TargetID != "ssh:dgx-head" {
		t.Fatalf("reconnecting leaf lost metadata: host=%q pane=%q cwd=%q target=%q",
			leaf.DaemonHost, leaf.DaemonPaneID, leaf.DaemonCwd, leaf.TargetID)
	}
}
