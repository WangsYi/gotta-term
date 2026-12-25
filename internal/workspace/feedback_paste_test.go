package workspace

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/vfs"
)

func TestConfigureRemotePasteDestForSSHAndWSL(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sshSess := &session.Session{}
	w.configureRemotePasteDest(sshSess, "dgx-head", "ssh:dgx-head")
	if sshSess.SSHHost != "dgx-head" {
		t.Fatalf("sshSess.SSHHost = %q, want dgx-head", sshSess.SSHHost)
	}
	if sshSess.PasteDest == nil || !sshSess.PasteDest.Upload || !sshSess.PasteDest.Async || sshSess.PasteDest.Show != "/tmp" || sshSess.PasteDest.Dir != "/tmp" {
		t.Fatalf("sshSess.PasteDest = %+v, want Upload=true Async=true Dir=/tmp Show=/tmp", sshSess.PasteDest)
	}
	if _, ok := sshSess.PasteDest.FS.(*vfs.SSHFS); !ok {
		t.Fatalf("sshSess.PasteDest.FS = %T, want *vfs.SSHFS", sshSess.PasteDest.FS)
	}

	wslSess := &session.Session{}
	w.configureRemotePasteDest(wslSess, "local", "wsl:Ubuntu")
	if wslSess.PasteDest == nil || wslSess.PasteDest.Dir != "//wsl.localhost/Ubuntu/tmp" || wslSess.PasteDest.Show != "/tmp" {
		t.Fatalf("wslSess.PasteDest = %+v, want WSL Ubuntu /tmp", wslSess.PasteDest)
	}
}

func TestAgentPaneImmediatePendingAndLoadingFeedback(t *testing.T) {
	if got := formatLiveActivity("", agentproto.StateWorking); got != i18n.T("gotta.proto.waiting_active") {
		t.Fatalf("formatLiveActivity(\"\", Working) = %q, want %q", got, i18n.T("gotta.proto.waiting_active"))
	}
	if got := formatLiveActivity("__sending__", agentproto.StateWorking); got != i18n.T("gotta.proto.sending_active") {
		t.Fatalf("formatLiveActivity(__sending__) = %q", got)
	}
	if got := formatLiveActivity("__stopping__", agentproto.StateWorking); got != i18n.T("gotta.proto.stopping_active") {
		t.Fatalf("formatLiveActivity(__stopping__) = %q", got)
	}
	if got := formatLiveActivity("__compacting__", agentproto.StateIdle); got != i18n.T("gotta.proto.compacting_active") {
		t.Fatalf("formatLiveActivity(__compacting__) = %q", got)
	}

	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:       "codex",
		AgentName:     "Codex CLI",
		Protocol:      "codex-rpc",
		TargetID:      "local",
		Cwd:           t.TempDir(),
		State:         agentproto.StateWorking,
		Activity:      "",
		TurnStartedAt: time.Now().Add(-3 * time.Second),
		Entries:       []agentproto.Entry{{ID: "u-1", Kind: agentproto.EntryUser, Text: "Explain this"}},
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "codex"})
	ap.remoteFetching = true
	ap.showResumePicker = true

	block := make(chan struct{})
	ap.runSessionOp("compact", i18n.T("gotta.proto.compacting_active"), func() error {
		<-block
		return errors.New("compact failed")
	})

	tt := ui.NewTester(func(c *ui.Context) { ap.View(c) }, 1000, 720)
	tt.Frame()
	joined := strings.Join(tt.Texts(), " ")
	for _, want := range []string{
		i18n.T("gotta.proto.waiting_active"),
		i18n.T("gotta.proto.compacting_active"),
		i18n.T("gotta.composer.loading_sessions"),
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q visible in AgentSessionPane: %v", want, tt.Texts())
		}
	}

	close(block)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		w.drainWork()
		if ap.pendingOp == "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ap.pendingOp != "" || !strings.Contains(ap.queueErr, "compact failed") {
		t.Fatalf("after failed op: pendingOp=%q queueErr=%q", ap.pendingOp, ap.queueErr)
	}
}

func TestLaunchStructuredAgentMountsPlaceholderImmediately(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	w.Tabs = nil
	w.Active = -1

	// Use ssh:nonexistent so startup stays in background while frame 0 mounts immediately.
	w.LaunchStructuredAgent(LaunchAgentRequest{
		TargetID:  "ssh:unit-test-placeholder-host",
		AgentID:   "codex",
		Cwd:       "/home/wangs/repo",
		Placement: "tab",
	})
	if len(w.Tabs) != 1 || w.Tabs[0].Focused == nil {
		t.Fatalf("expected immediate placeholder tab on frame 0, got %d tabs", len(w.Tabs))
	}
	ap, ok := w.Tabs[0].Focused.Leaf.(*AgentSessionPane)
	if !ok || ap == nil || ap.Sess == nil {
		t.Fatalf("expected AgentSessionPane placeholder, got %T", w.Tabs[0].Focused.Leaf)
	}
	meta := ap.Sess.Meta()
	if meta.State != agentproto.StateStarting {
		t.Fatalf("placeholder state = %s, want starting", meta.State)
	}
	// Close placeholder so background goroutine cleanly drops result when done.
	ap.Close()
}

func TestLaunchRemoteTerminalMountsPlaceholderImmediately(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	w.Tabs = nil
	w.Active = -1

	// Plain remote shell must mount a connecting placeholder immediately on frame 0.
	w.LaunchAgent(LaunchAgentRequest{
		TargetID:  "ssh:unit-test-remote-shell",
		Cwd:       "/home/wangs/repo",
		Placement: "tab",
	})
	if len(w.Tabs) != 1 || w.Tabs[0].Focused == nil {
		t.Fatalf("expected immediate remote shell placeholder tab, got %d tabs", len(w.Tabs))
	}
	rp, ok := w.Tabs[0].Focused.Leaf.(*reconnectingPane)
	if !ok || rp == nil {
		t.Fatalf("expected *reconnectingPane placeholder, got %T", w.Tabs[0].Focused.Leaf)
	}
	if rp.host != "unit-test-remote-shell" || rp.status != i18n.T("gotta.daemon.connecting_remote", "unit-test-remote-shell") {
		t.Fatalf("unexpected placeholder state: host=%q status=%q", rp.host, rp.status)
	}
	if rp.onRetry == nil {
		t.Fatal("expected placeholder onRetry callback wired")
	}
	rp.Close()
}

func TestSpawnDaemonTabStripsSSHPrefix(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	w.Tabs = nil
	w.Active = -1

	w.SpawnDaemonTab("ssh:unit-test-daemon-host", "Remote", "", "/home/wangs", nil)
	if len(w.Tabs) != 1 || w.Tabs[0].Focused == nil {
		t.Fatalf("expected immediate placeholder tab for SpawnDaemonTab(ssh:...), got %d tabs", len(w.Tabs))
	}
	rp, ok := w.Tabs[0].Focused.Leaf.(*reconnectingPane)
	if !ok || rp == nil {
		t.Fatalf("expected *reconnectingPane placeholder, got %T", w.Tabs[0].Focused.Leaf)
	}
	if rp.host != "unit-test-daemon-host" {
		t.Fatalf("expected ssh: prefix stripped, got host=%q", rp.host)
	}
	rp.Close()
}

func TestReconnectingPaneErrorAndRetryRender(t *testing.T) {
	retried := false
	rp := &reconnectingPane{
		host:   "dgx-head",
		cwd:    "/home/wangs/repo",
		status: i18n.T("gotta.daemon.connecting_remote", "dgx-head"),
		onRetry: func() {
			retried = true
		},
	}
	tt := ui.NewTester(func(c *ui.Context) { rp.View(c) }, 640, 360)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.daemon.connecting_remote", "dgx-head")) {
		t.Fatalf("expected connecting status visible: %v", tt.Texts())
	}

	rp.errMsg = "ssh: connection refused"
	tt.Frame()
	if !tt.HasText("ssh: connection refused") {
		t.Fatalf("expected error text visible: %v", tt.Texts())
	}
	if err := tt.Click(i18n.T("gotta.agent.retry_turn")); err != nil {
		t.Fatalf("click retry button failed: %v", err)
	}
	if !retried {
		t.Fatal("expected retry callback to fire on click")
	}
}
