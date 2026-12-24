package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/termview"
)

func TestTabSplitPreservesDaemonMetaAndHandlesSSHAgentPane(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	demo := agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi", State: agentproto.StateIdle})
	ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{
		TargetID: "ssh:dgx-head",
		AgentID:  "pi",
		Cwd:      "/home/wangs/llm",
		Label:    "Pi",
	})
	tb := w.ActiveTab()
	tb.Root = &PaneNode{
		Leaf:          ap,
		TargetID:      "ssh:dgx-head",
		DaemonHost:    "dgx-head",
		DaemonAgentID: "ag-pi-1",
		DaemonLabel:   "Pi",
		DaemonCwd:     "/home/wangs/llm",
	}
	tb.Focused = tb.Root
	tb.Maxed = true

	// Splitting an SSH AgentSessionPane must open an SSH terminal (not local ConPTY),
	// clear Maxed, and move daemon metadata onto the old leaf (not the parent split node).
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatalf("Tab.Split on SSH AgentSessionPane failed: %v", err)
	}
	if tb.LeafCount() != 2 {
		t.Fatalf("leaves = %d, want 2", tb.LeafCount())
	}
	if tb.Maxed {
		t.Fatal("Tab.Split must clear Maxed")
	}
	if tb.Root.DaemonAgentID != "" || tb.Root.Ch[0].DaemonAgentID != "ag-pi-1" {
		t.Fatalf("daemon metadata did not move to old leaf: root=%q left=%q", tb.Root.DaemonAgentID, tb.Root.Ch[0].DaemonAgentID)
	}
	tp, ok := tb.Root.Ch[1].Leaf.(*termview.Pane)
	if !ok {
		t.Fatalf("expected new split leaf to be *termview.Pane, got %T", tb.Root.Ch[1].Leaf)
	}
	if tp.Sess.SSHHost != "dgx-head" {
		t.Fatalf("new split SSHHost = %q, want dgx-head", tp.Sess.SSHHost)
	}
	tp.Close()
}

func TestAgentActionBarReplacesHandoffWithSplitTerminal(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	demo := agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi", State: agentproto.StateIdle})
	ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{
		TargetID: "ssh:dgx-head",
		AgentID:  "pi",
		Cwd:      "/home/wangs/llm",
		Label:    "Pi",
	})
	tb := w.ActiveTab()
	tb.Root = &PaneNode{Leaf: ap, TargetID: "ssh:dgx-head"}
	tb.Focused = tb.Root

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 720)
	tt.Frame()

	if tt.HasText(i18n.T("gotta.agent.handoff")) {
		t.Fatal("expected duplicate handoff button removed from pane action bar")
	}
	btnTip := i18n.T("gotta.agent.open_terminal_split")
	r, ok := tt.Find(btnTip)
	if !ok {
		t.Fatalf("missing split terminal button %q in %v", btnTip, tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if tb.LeafCount() != 2 {
		t.Fatalf("expected clicking split terminal button to split current tab: leaves=%d", tb.LeafCount())
	}
	if tp, ok := tb.Focused.Leaf.(*termview.Pane); !ok || tp.Sess.SSHHost != "dgx-head" {
		t.Fatalf("expected SSH terminal split on dgx-head, got %T", tb.Focused.Leaf)
	} else {
		tp.Close()
	}
}
