package workspace

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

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

	// Open inline New Session Canvas and verify composer controls render.
	w.OpenAgentLaunchDialog()
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.newsession.title")) || !tt.HasText(i18n.T("gotta.newsession.start")) || !tt.HasText("This PC (Local)") {
		t.Fatalf("new-session canvas missing composer controls: %v", tt.Texts())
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
