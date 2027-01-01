package workspace

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

func TestLazyTerminalRestoreDefersSpawnUntilActivate(t *testing.T) {
	testStore(t)
	prevLazy := settings.Current().Values().LazyRestoreTerminals
	settings.Current().Set(func(v *settings.Values) { v.LazyRestoreTerminals = true })
	defer settings.Current().Set(func(v *settings.Values) { v.LazyRestoreTerminals = prevLazy })

	spawned := 0
	base := newWS(t)
	defer base.CloseSources()
	w := NewBare(func(sh, dir string) (PaneContent, error) {
		spawned++
		return base.NewPane(sh, dir)
	})
	defer w.CloseSources()

	state := &WinState{
		Active: 0,
		Tabs: []TabState{
			{Rename: "Active", Root: &NodeState{Cwd: `e:\work\one`}},
			{Rename: "BG1", Root: &NodeState{Cwd: `e:\work\two`, DaemonLabel: "Worker Two"}},
			{Rename: "BG2", Root: &NodeState{Cwd: `e:\work\three`, SSHHost: "dev-box"}},
		},
	}
	w.Apply(state)
	if spawned != 1 {
		t.Fatalf("expected only active tab spawned on restore, got spawned=%d", spawned)
	}
	if _, ok := w.Tabs[1].Root.Leaf.(*LazyTerminalPane); !ok {
		t.Fatalf("expected tab 1 to be *LazyTerminalPane, got %T", w.Tabs[1].Root.Leaf)
	}
	if _, ok := w.Tabs[2].Root.Leaf.(*LazyTerminalPane); !ok {
		t.Fatalf("expected tab 2 to be *LazyTerminalPane, got %T", w.Tabs[2].Root.Leaf)
	}
	if got := w.Tabs[1].Title(); got != "Active" && got != "BG1" {
		// Rename wins over leaf title when set.
		t.Fatalf("unexpected tab 1 title %q", got)
	}
	if got := w.Tabs[2].Root.Leaf.Title(); got != "ssh dev-box" {
		t.Fatalf("lazy SSH title = %q, want ssh dev-box", got)
	}

	// Saving while lazy must preserve full NodeState metadata.
	packed := PackTabs(w)
	if len(packed) != 3 || packed[2].Root == nil || packed[2].Root.SSHHost != "dev-box" {
		t.Fatalf("packNode lost lazy SSH state: %+v", packed[2].Root)
	}

	// Switching to tab 1 materializes its terminal on demand.
	w.Activate(1)
	if spawned != 2 {
		t.Fatalf("expected activating lazy tab to spawn 1 terminal, got spawned=%d", spawned)
	}
	if _, isLazy := w.Tabs[1].Root.Leaf.(*LazyTerminalPane); isLazy {
		t.Fatal("expected tab 1 materialized after Activate(1), still *LazyTerminalPane")
	}
	if _, ok := w.Tabs[2].Root.Leaf.(*LazyTerminalPane); !ok {
		t.Fatalf("expected untouched tab 2 to stay lazy, got %T", w.Tabs[2].Root.Leaf)
	}
}

func TestAgentIdleAutoSleepAndTransparentWake(t *testing.T) {
	testStore(t)
	prevSleep := settings.Current().Values().AgentIdleSleepMinutes
	settings.Current().Set(func(v *settings.Values) { v.AgentIdleSleepMinutes = 15 })
	defer settings.Current().Set(func(v *settings.Values) { v.AgentIdleSleepMinutes = prevSleep })

	w := newWS(t)
	defer w.CloseSources()

	entries := []agentproto.Entry{
		{ID: "u-1", Kind: agentproto.EntryUser, Text: "Explain memory usage"},
		{ID: "a-1", Kind: agentproto.EntryAssistant, Text: "OpenCode holds 1.2GB commit."},
	}
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:       "opencode",
		AgentName:     "OpenCode",
		Protocol:      "acp",
		TargetID:      "local",
		Cwd:           `e:\work\warp-go`,
		SessionID:     "oc-sess-42",
		State:         agentproto.StateIdle,
		ThinkingLevel: "high",
		Usage:         agentproto.Usage{Model: "claude-sonnet-4"},
		Entries:       entries,
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "opencode", Cwd: `e:\work\warp-go`})
	bgTab := &Tab{
		Space:  w.curSpaceKey(),
		Root:   &PaneNode{Leaf: ap, TargetID: "local", DaemonAgentID: "ag-oc-42"},
		bounds: map[*PaneNode]ui.Rect{},
	}
	bgTab.Focused = bgTab.Root
	w.Tabs = append(w.Tabs, bgTab)
	w.Activate(0) // bgTab is NOT active

	// Not old enough yet.
	ap.lastActivityAt = time.Now().Add(-5 * time.Minute)
	if n := w.SweepIdleAgents(time.Now()); n != 0 || ap.IsSleeping() {
		t.Fatalf("agent slept too early: slept=%d sleeping=%v", n, ap.IsSleeping())
	}

	// Past threshold -> auto-sleep!
	ap.lastActivityAt = time.Now().Add(-20 * time.Minute)
	if n := w.SweepIdleAgents(time.Now()); n != 1 || !ap.IsSleeping() {
		t.Fatalf("expected idle background agent to sleep: slept=%d sleeping=%v", n, ap.IsSleeping())
	}
	if bgTab.Root.DaemonAgentID != "" {
		t.Fatalf("expected DaemonAgentID cleared on sleep, got %q", bgTab.Root.DaemonAgentID)
	}
	if got := len(ap.Sess.Snapshot().Entries); got != 2 {
		t.Fatalf("expected transcript preserved while sleeping, got %d entries", got)
	}
	if ap.isDisconnectedOrExited(ap.Sess.Snapshot()) {
		t.Fatal("sleeping session must not report disconnected/error state")
	}

	// Packing while sleeping keeps resume token & transcript metadata.
	packed := packNode(bgTab.Root)
	if packed.AgentResumeToken != "oc-sess-42" || packed.AgentModel != "claude-sonnet-4" {
		t.Fatalf("packNode lost sleeping metadata: %+v", packed)
	}

	// Status strip shows Sleeping badge.
	w.Activate(1)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.agent.sleeping_badge")) {
		t.Fatalf("expected Sleeping badge in status strip: %v", tt.Texts())
	}

	// Sending a message transparently wakes and auto-submits the prompt.
	var gotReq LaunchAgentRequest
	w.resumeAgentHook = func(req LaunchAgentRequest) { gotReq = req }
	ap.Prompt = "continue optimizing"
	ap.submitPromptWithSteer(false)

	if ap.IsSleeping() {
		t.Fatal("expected agent to wake when user sends a prompt")
	}
	if gotReq.ResumeSessionID != "oc-sess-42" || gotReq.Prompt != "continue optimizing" || gotReq.Placement != "replace" {
		t.Fatalf("unexpected wake launch request: %+v", gotReq)
	}
	if gotReq.Model != "claude-sonnet-4" || gotReq.ThinkingLevel != "high" || len(gotReq.PriorEntries) != 2 {
		t.Fatalf("wake lost session state: %+v", gotReq)
	}
}

func TestSettingsRoundTripMemoryOpts(t *testing.T) {
	testStore(t)
	s := settings.Current()
	s.Set(func(v *settings.Values) {
		v.LazyRestoreTerminals = false
		v.AgentIdleSleepMinutes = 25
		v.RenderMode = "cpu"
	})
	v := s.Values()
	if v.LazyRestoreTerminals {
		t.Fatal("expected LazyRestoreTerminals=false")
	}
	if v.AgentIdleSleepMinutes != 25 {
		t.Fatalf("expected AgentIdleSleepMinutes=25, got %d", v.AgentIdleSleepMinutes)
	}
	if v.RenderMode != "cpu" {
		t.Fatalf("expected RenderMode=cpu, got %q", v.RenderMode)
	}
}
