package workspace

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
)

func TestStreamingWorkCycleCollapseAndScrollUp(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	now := time.Now()
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex",
		Protocol:  "codex-rpc",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		State:     agentproto.StateWorking,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Timestamp: now.Add(-10 * time.Second), Text: "run checks"},
			{ID: "tc-1", Kind: agentproto.EntryToolCall, Timestamp: now.Add(-8 * time.Second), ToolName: "shell", ToolStatus: "running", ToolDetail: "go test ./..."},
			{ID: "tc-2", Kind: agentproto.EntryToolCall, Timestamp: now.Add(-6 * time.Second), ToolName: "read", ToolStatus: "completed", ToolDetail: "main.go"},
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "codex",
		Cwd:      t.TempDir(),
	})
	tt := ui.NewTester(func(c *ui.Context) { pane.View(c) }, 900, 700)
	tt.Frame()

	// Active cycle starts expanded so tool names are visible.
	if !tt.HasText("shell") {
		t.Fatalf("expected active cycle tool 'shell' visible, texts=%v", tt.Texts())
	}

	// Simulate user scrolling up while streaming maxY changes.
	pane.scroll.MaxY = 500
	pane.prevMaxY = 500
	pane.scroll.Y = 300
	pane.stickyBottom = true
	// New maxY grows (streaming output) — must still detect user scrolled up
	// and MUST NOT snap scroll.Y back to MaxY.
	pane.scroll.MaxY = 540
	tt.Frame()
	if pane.stickyBottom {
		t.Fatal("expected stickyBottom=false when user scrolled up during streaming MaxY growth")
	}
	if pane.scroll.Y > 310 {
		t.Fatalf("scroll.Y jumped down during streaming: got %v, want ~300", pane.scroll.Y)
	}

	// Clicking the active work-cycle header collapses it cleanly.
	var hdrText string
	for _, tx := range tt.Texts() {
		if len(tx) > 0 && (containsAny(tx, "Working", "工作中", "处理中", "已工作", "工作了")) {
			hdrText = tx
			break
		}
	}
	if hdrText == "" {
		// Fallback: locate via groupTimelineItems
		items := groupTimelineItems(sess.Snapshot().Entries, agentproto.StateWorking)
		if len(items) < 2 || items[1].cycle == nil {
			t.Fatalf("expected work cycle item, got %v", items)
		}
		pane.cycleOpen[items[1].cycle.id] = false
	} else {
		if err := tt.Click(hdrText); err != nil {
			t.Fatalf("click work cycle header %q: %v", hdrText, err)
		}
	}
	tt.Frame()
	if tt.HasText("shell") {
		t.Fatalf("expected 'shell' hidden after collapsing active cycle, texts=%v", tt.Texts())
	}
	if open, set := pane.cycleOpen["cyc-tc-1"]; !set || open {
		t.Fatalf("cycleOpen[cyc-tc-1] = (%v, %v), want (false, true)", open, set)
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
	}
	return false
}

func TestInvisibleEntriesDoNotSplitCycleAndPlanCollapses(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	now := time.Now()
	entries := []agentproto.Entry{
		{ID: "u-1", Kind: agentproto.EntryUser, Timestamp: now.Add(-20 * time.Second), Text: "start"},
		{ID: "tc-1", Kind: agentproto.EntryToolCall, Timestamp: now.Add(-15 * time.Second), ToolName: "bash", ToolStatus: "completed", ToolDetail: "echo 1"},
		{ID: "a-empty", Kind: agentproto.EntryAssistant, Timestamp: now.Add(-12 * time.Second), Text: "   \n  "},
		{ID: "act-dis", Kind: agentproto.EntryActivity, Timestamp: now.Add(-11 * time.Second), Activity: &agentproto.ActivityCard{ID: "x", Dismissed: true}},
		{ID: "pl-1", Kind: agentproto.EntryPlan, Timestamp: now.Add(-10 * time.Second), PlanSteps: []agentproto.PlanStep{{Title: "Step Alpha", Status: "completed"}}},
		{ID: "tc-2", Kind: agentproto.EntryToolCall, Timestamp: now.Add(-8 * time.Second), ToolName: "bash", ToolStatus: "running", ToolDetail: "echo 2"},
	}
	items := groupTimelineItems(entries, agentproto.StateWorking)
	if len(items) != 2 || items[1].cycle == nil {
		t.Fatalf("expected invisible entries not to split cycle, got %d items", len(items))
	}
	if len(items[1].cycle.entries) != 3 {
		t.Fatalf("expected 3 visible entries inside cycle, got %d", len(items[1].cycle.entries))
	}

	// Render active cycle: EntryPlan starts collapsed (Step Alpha hidden) until clicked.
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex",
		Protocol:  "codex-rpc",
		State:     agentproto.StateWorking,
		Activity:  "pwsh line1\nline2\nline3\nline4",
		Entries:   entries,
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "codex", Cwd: t.TempDir()})
	tt := ui.NewTester(func(c *ui.Context) { pane.View(c) }, 900, 700)
	tt.Frame()
	if tt.HasText("Step Alpha") {
		t.Fatalf("expected EntryPlan inside cycle to start collapsed, texts=%v", tt.Texts())
	}
	// Live activity footer must be single-line sanitized (no raw newlines).
	for _, tx := range tt.Texts() {
		if containsAny(tx, "pwsh line1\nline2") {
			t.Fatalf("live activity footer rendered raw multiline text: %q", tx)
		}
	}
	pane.expanded["pl-1"] = true
	tt.Frame()
	if !tt.HasText("Step Alpha") {
		t.Fatalf("expected EntryPlan step visible after expanding, texts=%v", tt.Texts())
	}
}

func TestTimelineItemsCacheInvalidatesOnSessionRev(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	now := time.Now()
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "codex",
		Protocol: "codex-rpc",
		State:    agentproto.StateDone,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Timestamp: now.Add(-10 * time.Second), Text: "run"},
			{ID: "tc-1", Kind: agentproto.EntryToolCall, Timestamp: now.Add(-8 * time.Second), ToolName: "bash", ToolStatus: "running", ToolDetail: "sleep 1"},
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "codex", Cwd: t.TempDir()})
	items1 := pane.timelineItemsFor(sess.Snapshot())
	if len(items1) != 2 || !items1[1].cycle.active {
		t.Fatalf("expected active cycle initially, got %+v", items1)
	}
	// Replace snapshot with same len(Entries), same last.ID, same last.Text, same State — only ToolStatus changes.
	sess.ApplyRemoteSnapshot(agentproto.Snapshot{
		AgentID:  "codex",
		Protocol: "codex-rpc",
		State:    agentproto.StateDone,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Timestamp: now.Add(-10 * time.Second), Text: "run"},
			{ID: "tc-1", Kind: agentproto.EntryToolCall, Timestamp: now.Add(-8 * time.Second), ToolName: "bash", ToolStatus: "completed", ToolDetail: "sleep 1"},
		},
	})
	items2 := pane.timelineItemsFor(sess.Snapshot())
	if len(items2) != 2 || items2[1].cycle.active {
		t.Fatalf("expected cache invalidation via Rev() to mark cycle inactive, got %+v", items2)
	}
}

func TestSubagentSidePaneDefaultsCollapsed(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex",
		Protocol:  "codex-rpc",
		TargetID:  "local",
		State:     agentproto.StateDone,
	})
	sub := sess.OpenSubagentView(agentproto.ActivityCard{
		ID:     "sub-1",
		Kind:   "subagent",
		Title:  "Audit sub",
		Role:   "spawnAgent",
		Prompt: "First line of prompt\nSecond hidden prompt line",
		Status: "done",
		Steps: []agentproto.WidgetStep{
			{Title: "step-one", Status: "done", Detail: "detail-one-output"},
			{Title: "step-two", Status: "done", Detail: "detail-two-output"},
		},
		Output: "Final concise answer.",
	}, "")
	parent := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "codex", Cwd: t.TempDir()})
	sp := NewSideThreadPane(w, parent, sub.ID)
	tt := ui.NewTester(func(c *ui.Context) { sp.View(c) }, 800, 600)
	tt.Frame()

	// Final assistant output is visible, while tool step details and multiline prompt body are collapsed by default.
	if !tt.HasText("Final concise answer.") {
		t.Fatalf("expected final assistant output visible: %v", tt.Texts())
	}
	if tt.HasText("detail-two-output") || tt.HasText("Second hidden prompt line") {
		t.Fatalf("expected subagent tool steps & multiline prompt collapsed by default: %v", tt.Texts())
	}

	// Expanding the collapsed tool group reveals step rows.
	grpKey := sub.ID + ":tg-act-s-sub-1-0"
	sp.expanded[grpKey] = true
	tt.Frame()
	if !tt.HasText("step-two") {
		t.Fatalf("expected step-two visible after expanding tool group: %v", tt.Texts())
	}
}
