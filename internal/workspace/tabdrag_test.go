package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
)

// dragTabOut drags the sidebar session row at b off the left edge of the window.
func dragTabTo(tt *ui.Tester, b ui.Rect, x float32) {
	gx, gy := b.X+10, b.Y+b.H/2
	tt.Press(gx, gy)
	tt.Frame()
	for i := 1; i <= 6; i++ {
		tt.Move(gx+(x-gx)*float32(i)/6, gy)
		tt.Frame()
	}
	tt.Release(x, gy)
	tt.Frame()
}

// Dragging a tab below the strip tears it out: it leaves the strip and
// the app gets it for a window of its own, panes and all.
func TestTabDragTearsOut(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.OutlineOpen()
	w.explorerFor().frac = 1
	if err := w.AddTab(`d:\two`); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()

	tab := w.Tabs[1]
	leaf := tab.Focused.Leaf
	var torn *Tab
	var into *Workspace
	w.OnTearOff = func(t *Tab, sx, sy int32) {
		torn = t
		into = NewBare(w.NewPane)
		into.Adopt(t)
	}
	b := tab.stripBounds
	if b.W == 0 {
		t.Fatal("tab row has no bounds")
	}
	dragTabTo(tt, b, -40)

	if torn == nil {
		t.Fatalf("no tear-off: %d tabs suggest it reordered", len(w.Tabs))
	}
	if torn != tab {
		t.Fatal("tore off the wrong tab")
	}
	if len(w.Tabs) != 1 || w.Tabs[0] == tab {
		t.Fatalf("strip holds %d tabs; the torn one is still there", len(w.Tabs))
	}
	if into == nil || len(into.Tabs) != 1 || into.Tabs[0] != tab || into.Active != 0 {
		t.Fatalf("new window got %v", into)
	}
	if tab.Focused == nil || tab.Focused.Leaf != leaf {
		t.Fatal("the pane did not come along")
	}
}

// A window whose last tab is torn out has nothing left to show: it
// closes, the tab living on in the window it was dropped into.
func TestTabDragTearsOutOnlyTab(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.OutlineOpen()
	w.explorerFor().frac = 1
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tab := w.Tabs[0]
	var torn *Tab
	closed := 0
	w.OnLastTabClosed = func() { closed++ }
	w.OnTearOff = func(t *Tab, sx, sy int32) { torn = t }
	b := tab.stripBounds
	dragTabTo(tt, b, -40)
	if torn != tab {
		t.Fatal("the only tab was not torn off")
	}
	if closed != 1 {
		t.Fatalf("the emptied window did not close (closed=%d)", closed)
	}
	if len(w.Tabs) != 0 {
		t.Fatalf("source window kept %d tabs", len(w.Tabs))
	}
}

// Without a hook to close it, an emptied strip gets a fresh tab: the
// window stays a window rather than going blank.
func TestTabDragOnlyTabKeepsWindowWithoutCloseHook(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.OutlineOpen()
	w.explorerFor().frac = 1
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tab := w.Tabs[0]
	w.OnTearOff = func(t *Tab, sx, sy int32) {}
	dragTabTo(tt, tab.stripBounds, -40)
	if len(w.Tabs) != 1 || w.Tabs[0] == tab {
		t.Fatalf("source window has %d tabs, want one fresh", len(w.Tabs))
	}
}

// A drag that stays up in the strip tears nothing out.
func TestTabDragInStripKeepsTab(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.OutlineOpen()
	w.explorerFor().frac = 1
	if err := w.AddTab(`d:\two`); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	torn := 0
	w.OnTearOff = func(t *Tab, sx, sy int32) { torn++ }
	b := w.Tabs[1].stripBounds
	dragTabTo(tt, b, b.X+14)
	if torn != 0 {
		t.Fatal("a click in the strip tore the tab out")
	}
	if len(w.Tabs) != 2 {
		t.Fatalf("tabs=%d, want 2", len(w.Tabs))
	}
}

// A tab dragged onto another window moves into that window's strip
// instead of tearing out a new one: Windows Terminal's cross-window drag.
func TestTabDropMovesToOtherWindow(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.OutlineOpen()
	w.explorerFor().frac = 1
	if err := w.AddTab(`d:\two`); err != nil {
		t.Fatal(err)
	}
	other := NewBare(w.NewPane)
	if err := other.AddTab(`d:\there`); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()

	tab := w.Tabs[1]
	// The real pointer is over no window here: the drop hook answers for
	// it, as the app does when a window of its own lies under the point.
	drops, tears := 0, 0
	w.OnDropTab = func(t *Tab, sx, sy int32) bool {
		drops++
		other.Adopt(t)
		return true
	}
	w.OnTearOff = func(t *Tab, sx, sy int32) { tears++ }
	dragTabTo(tt, tab.stripBounds, -40)

	if drops != 1 || tears != 0 {
		t.Fatalf("drops=%d tears=%d, want the other window to take it", drops, tears)
	}
	if len(other.Tabs) != 2 || other.Tabs[1] != tab || other.Active != 1 {
		t.Fatalf("other window holds %d tabs, active %d", len(other.Tabs), other.Active)
	}
	if len(w.Tabs) != 1 || w.Tabs[0] == tab {
		t.Fatalf("source holds %d tabs, want the one left", len(w.Tabs))
	}
}

// With no window under the pointer the same drag tears a window out.
func TestTabDropWithoutTargetTearsOut(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.OutlineOpen()
	w.explorerFor().frac = 1
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tab := w.Tabs[0]
	tears := 0
	w.OnDropTab = func(t *Tab, sx, sy int32) bool { return false }
	w.OnTearOff = func(t *Tab, sx, sy int32) { tears++ }
	dragTabTo(tt, tab.stripBounds, -40)
	if tears != 1 {
		t.Fatalf("tears=%d, want 1", tears)
	}
}

// Adopt points a pane that holds its workspace back at the new one: a
// settings page adopted into a torn-out window edits that window.
func TestAdoptRebindsPaneWorkspace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sp := NewSettingsPane(w, "Appearance")
	n := &PaneNode{Leaf: sp}
	tab := &Tab{Root: n, Focused: n, bounds: map[*PaneNode]ui.Rect{}}

	nw := NewBare(w.NewPane)
	nw.Adopt(tab)
	if len(nw.Tabs) != 1 || nw.Tabs[0] != tab || nw.Active != 0 {
		t.Fatalf("adopted tabs=%d active=%d", len(nw.Tabs), nw.Active)
	}
	if sp.W != nw {
		t.Fatal("the settings page still points at the window it came from")
	}
}

func TestTabDragCombinesTwoAgentTabsIntoSplit(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	w.OutlineOpen()
	w.explorerFor().frac = 1

	a1 := NewAgentSessionPane(w, agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "codex", AgentName: "Codex CLI", State: agentproto.StateIdle, Title: "Codex A"}), LaunchAgentRequest{TargetID: "local", AgentID: "codex"})
	a2 := NewAgentSessionPane(w, agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi", AgentName: "Pi", State: agentproto.StateIdle, Title: "Pi B"}), LaunchAgentRequest{TargetID: "local", AgentID: "pi"})
	t1 := w.Tabs[0]
	t1.Root = &PaneNode{Leaf: a1, TargetID: "local", DaemonAgentID: "ag-1"}
	t1.Focused = t1.Root
	t2 := &Tab{
		Space:   w.tabSpace(t1),
		Root:    &PaneNode{Leaf: a2, TargetID: "local", DaemonAgentID: "ag-2"},
		bounds:  map[*PaneNode]ui.Rect{},
	}
	t2.Focused = t2.Root
	w.Tabs = append(w.Tabs, t2)
	w.Activate(0)

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 760)
	tt.Frame()
	tt.Frame()

	// Drag tab 2's sidebar row into tab 1's right drop zone.
	srcBounds := t2.navBounds
	if srcBounds.W == 0 {
		t.Fatal("agent tab 2 sidebar row has no navBounds")
	}
	dstLeaf := t1.bounds[t1.Root]
	if dstLeaf.W == 0 {
		t.Fatal("agent tab 1 leaf has no bounds")
	}
	gx, gy := srcBounds.X+srcBounds.W/2, srcBounds.Y+srcBounds.H/2
	tx, ty := dstLeaf.X+dstLeaf.W-20, dstLeaf.Y+dstLeaf.H/2

	tt.Press(gx, gy)
	tt.Frame()
	for i := 1; i <= 6; i++ {
		tt.Move(gx+float32(i)*(tx-gx)/6, gy+float32(i)*(ty-gy)/6)
		tt.Frame()
	}
	tt.Release(tx, ty)
	tt.Frame()

	if len(w.Tabs) != 1 {
		t.Fatalf("expected combined into 1 tab, got %d", len(w.Tabs))
	}
	merged := w.Tabs[0]
	if merged.LeafCount() != 2 || merged.Root.Dir != DirH {
		t.Fatalf("expected horizontal 2-pane split, leaves=%d dir=%d", merged.LeafCount(), merged.Root.Dir)
	}
	if merged.Root.Ch[0].Leaf != a1 || merged.Root.Ch[0].DaemonAgentID != "ag-1" {
		t.Fatalf("left leaf lost codex session or daemon ID: %+v", merged.Root.Ch[0])
	}
	if merged.Root.Ch[1].Leaf != a2 || merged.Root.Ch[1].DaemonAgentID != "ag-2" {
		t.Fatalf("right leaf lost pi session or daemon ID: %+v", merged.Root.Ch[1])
	}

	// Separate back, then verify dragging inactive tab 2 down from the top bar
	// onto active tab 1's bottom drop zone combines them vertically.
	sep := w.DetachPaneToTab(merged.Root.Ch[1])
	if sep == nil || len(w.Tabs) != 2 {
		t.Fatalf("DetachPaneToTab failed: tabs=%d", len(w.Tabs))
	}
	w.Activate(0)
	tt.Frame()
	tt.Frame()

	pillBounds := sep.stripBounds
	if pillBounds.W == 0 {
		t.Fatal("tab 2 pill has no stripBounds")
	}
	dstLeaf = w.Tabs[0].bounds[w.Tabs[0].Root]
	pgx, pgy := pillBounds.X+pillBounds.W/2, pillBounds.Y+pillBounds.H/2
	ptx, pty := dstLeaf.X+dstLeaf.W/2, dstLeaf.Y+dstLeaf.H-20

	tt.Press(pgx, pgy)
	tt.Frame()
	for i := 1; i <= 6; i++ {
		tt.Move(pgx+float32(i)*(ptx-pgx)/6, pgy+float32(i)*(pty-pgy)/6)
		tt.Frame()
	}
	tt.Release(ptx, pty)
	tt.Frame()

	if len(w.Tabs) != 1 || w.Tabs[0].LeafCount() != 2 || w.Tabs[0].Root.Dir != DirV {
		t.Fatalf("top-bar drag down did not combine vertically: tabs=%d leaves=%d dir=%d", len(w.Tabs), w.Tabs[0].LeafCount(), w.Tabs[0].Root.Dir)
	}
	if w.Tabs[0].Root.Ch[0].DaemonAgentID != "ag-1" || w.Tabs[0].Root.Ch[1].DaemonAgentID != "ag-2" {
		t.Fatalf("daemon IDs lost after top-bar vertical combine: top=%q bot=%q", w.Tabs[0].Root.Ch[0].DaemonAgentID, w.Tabs[0].Root.Ch[1].DaemonAgentID)
	}
}
