package workspace

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/artifacts"
	"gotta/internal/i18n"
	"gotta/internal/notify"
	"gotta/internal/settings"
)

func TestChallengerR3_ArtifactsExportSelectedVersionMismatch(t *testing.T) {
	testStore(t)
	cfgDir := t.TempDir()
	t.Setenv("GOTTA_CONFIG_DIR", cfgDir)
	projDir := t.TempDir()

	w := newWS(t)
	defer w.CloseSources()

	st := w.Artifacts()
	st.Upsert("Versioned Spec", artifacts.KindMarkdown, "markdown", "s-1", projDir, "# Version 1 Content", "v1")
	art := st.Upsert("Versioned Spec", artifacts.KindMarkdown, "markdown", "s-1", projDir, "# Version 2 Content", "v2")

	w.OpenArtifactsPage()
	ap := w.ActiveTab().Focused.Leaf.(*ArtifactsPane)
	ap.activeID = art.ID

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 840)
	tt.Frame()

	// Select v1 and click Export.
	if err := tt.Click("v1"); err != nil {
		t.Fatalf("click v1: %v", err)
	}
	tt.Frame()
	if ap.activeVersion != 1 {
		t.Fatalf("activeVersion = %d, want 1", ap.activeVersion)
	}
	if err := tt.Click(i18n.T("gotta.artifact.export")); err != nil {
		t.Fatalf("click export: %v", err)
	}
	waitFor(t, tt, func() bool {
		return ap.bannerOK != ""
	}, "v1 artifact exported")

	b, err := os.ReadFile(ap.bannerOK)
	if err != nil {
		t.Fatalf("read exported file %q: %v", ap.bannerOK, err)
	}
	if strings.Contains(string(b), "Version 2") || !strings.Contains(string(b), "Version 1") {
		t.Errorf("exported %q for selected v1 contains wrong version content: %q", ap.bannerOK, string(b))
	}
}

func TestChallengerR3_NotifyGatingActivePaneAndPerKindToggles(t *testing.T) {
	testStore(t)
	origNC := settings.Current().Values().Notifications
	notify.SetDisabledForTest(false)
	notify.ResetRateLimitForTest()

	var mu sync.Mutex
	var events []notify.Event
	notify.SetHandler(func(ev notify.Event) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	t.Cleanup(func() {
		notify.SetHandler(nil)
		notify.SetDisabledForTest(false)
		notify.ResetRateLimitForTest()
		settings.Current().Set(func(v *settings.Values) { v.Notifications = origNC })
	})

	w := newWS(t)
	defer w.CloseSources()

	sess, wr := kettuPipeSession(t, "agy", func(cmd map[string]any, wr *testJSONLineWriter) {
		method, _ := cmd["method"].(string)
		id := cmd["id"]
		switch method {
		case "initialize":
			_ = wr.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
		case "session/new":
			_ = wr.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "n-gate"}})
		}
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: t.TempDir()})
	w.pushTabIn(ap, "NotifyActive", w.curSpaceKey())

	settings.Current().Set(func(v *settings.Values) {
		v.Notifications.Enabled = true
		v.Notifications.OnApproval = true
		v.Notifications.OnError = true
		v.Notifications.OnTurnDone = true
	})

	// 1. While ap IS the active focused pane, Blocked must NOT emit OS notification.
	_ = wr.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      "perm-active",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "n-gate",
			"toolCall":  map[string]any{"toolCallId": "tc-1", "title": "Edit", "kind": "edit"},
			"options":   []map[string]any{{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"}},
		},
	})
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1024, 720)
	waitFor(t, tt, func() bool { return sess.Snapshot().State == agentproto.StateBlocked }, "active pane blocked")
	ap.checkStateNotify()
	mu.Lock()
	if len(events) != 0 {
		t.Fatalf("expected 0 notifications for active focused pane, got %+v", events)
	}
	mu.Unlock()

	// 2. Background the pane, but disable OnApproval -> still 0 notifications.
	w.OpenOverviewPage()
	tt.Frame()
	settings.Current().Set(func(v *settings.Values) {
		v.Notifications.Enabled = true
		v.Notifications.OnApproval = false
	})
	ap.prevNotifyState = agentproto.StateWorking
	ap.checkStateNotify()
	mu.Lock()
	if len(events) != 0 {
		t.Fatalf("expected 0 notifications with OnApproval=false, got %+v", events)
	}
	mu.Unlock()

	// 3. TurnDone notification fires when backgrounded and OnTurnDone=true.
	demoSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi", Protocol: "pi-rpc", TargetID: "local", Cwd: t.TempDir(), State: agentproto.StateDone,
	})
	ap2 := NewAgentSessionPane(w, demoSess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: t.TempDir()})
	w.pushTabIn(ap2, "BgPi", w.curSpaceKey())
	w.Activate(1) // focus Overview so ap2 is backgrounded
	tt.Frame()

	ap2.prevNotifyState = agentproto.StateWorking
	ap2.checkStateNotify()
	mu.Lock()
	gotCount := len(events)
	var last notify.Event
	if gotCount > 0 {
		last = events[gotCount-1]
	}
	mu.Unlock()
	if gotCount != 1 || last.Kind != "turn_done" {
		t.Fatalf("expected 1 turn_done notification, got %+v", events)
	}

	// 4. Error notification suppressed when OnError=false, fires when OnError=true.
	notify.ResetRateLimitForTest()
	errSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi", Protocol: "pi-rpc", TargetID: "local", Cwd: t.TempDir(), State: agentproto.StateError, Err: "boom",
	})
	ap3 := NewAgentSessionPane(w, errSess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: t.TempDir()})
	w.pushTabIn(ap3, "BgErr", w.curSpaceKey())
	w.Activate(1)
	tt.Frame()

	settings.Current().Set(func(v *settings.Values) { v.Notifications.OnError = false })
	ap3.prevNotifyState = agentproto.StateWorking
	ap3.checkStateNotify()
	mu.Lock()
	if len(events) != 1 {
		t.Fatalf("expected OnError=false to suppress error notification, got %+v", events)
	}
	mu.Unlock()

	settings.Current().Set(func(v *settings.Values) { v.Notifications.OnError = true })
	ap3.prevNotifyState = agentproto.StateWorking
	ap3.prevNotifyErr = ""
	ap3.checkStateNotify()
	mu.Lock()
	if len(events) != 2 || events[1].Kind != "error" {
		t.Fatalf("expected error notification when OnError=true, got %+v", events)
	}
	mu.Unlock()
	_ = time.Millisecond
}
