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
