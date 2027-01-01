package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
)

// dragGrip presses the pane's drag handle and releases at (x, y).
func dragGrip(t *testing.T, tt *ui.Tester, w *Workspace, gx, gy, x, y float32) {
	t.Helper()
	tt.Move(gx, gy) // hover so the controls mount
	tt.Frame()
	tt.Press(gx, gy)
	tt.Frame()
	for i := 1; i <= 6; i++ {
		tt.Move(gx+float32(i)*(x-gx)/6, gy+float32(i)*(y-gy)/6)
		tt.Frame()
	}
	tt.Release(x, y)
	tt.Frame()
}

func leafRect(t *testing.T, tb *Tab, n *PaneNode) ui.Rect {
	t.Helper()
	r := tb.bounds[n]
	if r.W == 0 {
		t.Fatal("leaf has no committed bounds")
	}
	return r
}

func gripXY(t *testing.T, tt *ui.Tester, tb *Tab, n *PaneNode) (float32, float32) {
	t.Helper()
	leaf := leafRect(t, tb, n)
	// Commit the leaf's hover before pressing its controls, for lone panes
	// (which mount them on hover) and split panes alike.
	tt.Move(leaf.X+leaf.W/2, leaf.Y+leaf.H/2)
	tt.Frame()
	r, ok := tt.Find(i18n.T("gotta.pane.drag"))
	if !ok {
		t.Fatal("pane drag grip is not labelled")
	}
	return r.X + r.W/2, r.Y + r.H/2
}

// Dragging a pane onto a target's right edge tiles it there.
func TestPaneDragTile(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	leaves := tb.Leaves()
	if len(leaves) != 2 {
		t.Fatalf("leaves %d", len(leaves))
	}
	src, target := leaves[0], leaves[1]
	targetLeaf := target.Leaf
	tr := leafRect(t, tb, target)
	// Drag src's grip to target's right edge (the dropRight strip).
	gx, gy := gripXY(t, tt, tb, src)
	dragGrip(t, tt, w, gx, gy, tr.X+tr.W-20, tr.Y+tr.H/2)
	// src detached, target's node split with src on its right:
	// [target's leaf | src]. The target node object is orphaned by the
	// parent collapse; the root now holds the split.
	if tb.LeafCount() != 2 {
		t.Fatalf("leaves after tile %d", tb.LeafCount())
	}
	if tb.Root.Dir != DirH || tb.Root.Ch[1] != src || tb.Root.Ch[0].Leaf != targetLeaf {
		t.Fatalf("tree after tile: %+v", tb.Root)
	}
	if tb.Focused != src {
		t.Fatal("tiled pane didn't take focus")
	}
}

// Dragging onto a leaf's center swaps the two panes in place.
func TestPaneDragSwap(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	leaves := tb.Leaves()
	src, target := leaves[0], leaves[1]
	srcLeaf, targetLeaf := src.Leaf, target.Leaf
	tr := leafRect(t, tb, target)
	gx, gy := gripXY(t, tt, tb, src)
	dragGrip(t, tt, w, gx, gy, tr.X+tr.W/2, tr.Y+tr.H/2)
	if src.Leaf != targetLeaf || target.Leaf != srcLeaf {
		t.Fatal("center drop didn't swap leaves")
	}
}

// The live preview tracks the pointer while a drag is over a target.
func TestPaneDragPreview(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	leaves := tb.Leaves()
	src, target := leaves[0], leaves[1]
	tr := leafRect(t, tb, target)
	gx, gy := gripXY(t, tt, tb, src)
	tx, ty := tr.X+tr.W/2, tr.Y+tr.H/2
	tt.Move(gx, gy)
	tt.Frame()
	tt.Press(gx, gy)
	tt.Frame()
	for i := 1; i <= 6; i++ {
		tt.Move(gx+float32(i)*(tx-gx)/6, gy+float32(i)*(ty-gy)/6)
		tt.Frame()
	}
	if w.paneDrag == nil || w.paneDrag.src != src {
		t.Fatalf("paneDrag not tracking: %+v", w.paneDrag)
	}
	if w.paneDrag.x < tr.X || w.paneDrag.y < tr.Y {
		t.Fatalf("paneDrag pos %v,%v outside target %v", w.paneDrag.x, w.paneDrag.y, tr)
	}
	tt.Release(tx, ty)
	tt.Frame()
	if w.paneDrag != nil {
		t.Fatal("paneDrag didn't clear on release")
	}
}

// A drop off every zone does nothing.
func TestPaneDragNoTarget(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	leaves := tb.Leaves()
	src := leaves[0]
	gx, gy := gripXY(t, tt, tb, src)
	dragGrip(t, tt, w, gx, gy, gx, gy) // release on itself, over its own zones
	if tb.LeafCount() != 2 {
		t.Fatalf("self drop changed leaves: %d", tb.LeafCount())
	}
}

// A pane let go over another window of the app joins that window as a tab
// of its own — the same rule a dragged tab follows — instead of tearing
// out a window on top of it.
func TestPaneDropJoinsOtherWindow(t *testing.T) {
	testStore(t)
	w := newWS(t)
	if err := w.AddTab(`d:/two`); err != nil {
		t.Fatal(err)
	}
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	src := tb.Leaves()[0]
	leaf := src.Leaf

	other := NewBare(w.NewPane)
	drops, tears := 0, 0
	w.OnDropTab = func(tab *Tab, sx, sy int32) bool {
		if sx != 640 || sy != 480 {
			t.Errorf("drop point %d,%d, want the release point", sx, sy)
		}
		drops++
		other.Adopt(tab)
		return true
	}
	w.OnTearOff = func(tab *Tab, sx, sy int32) { tears++ }

	w.detachLeafWindow(src, 640, 480)

	if drops != 1 || tears != 0 {
		t.Fatalf("drops=%d tears=%d, want the other window to take it", drops, tears)
	}
	if len(other.Tabs) != 1 || other.Tabs[0].Root.Leaf != leaf || other.Active != 0 {
		t.Fatalf("other window holds %d tabs", len(other.Tabs))
	}
	if tb.LeafCount() != 1 || tb.Leaves()[0].Leaf == leaf {
		t.Fatalf("source tab holds %d leaves, the moved one included", tb.LeafCount())
	}
}

// A pane let go nowhere becomes a window of its own, at the release
// point: the tear-off gets the screen coordinates, not a default spot.
func TestPaneTearOffCarriesTheDropPoint(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	src := tb.Leaves()[0]
	var gotX, gotY int32
	w.OnTearOff = func(t *Tab, sx, sy int32) { gotX, gotY = sx, sy }
	w.detachLeafWindow(src, 900, 300)
	if gotX != 900 || gotY != 300 {
		t.Fatalf("tear-off at %d,%d, want 900,300", gotX, gotY)
	}
}

// Dragging a window's only pane out leaves nothing to show there: the
// window closes, as it does when its last tab is dragged away.
func TestPaneTearOffClosesTheEmptiedWindow(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tb := w.ActiveTab()
	src := tb.Root // the tab's only leaf
	closed := 0
	w.OnLastTabClosed = func() { closed++ }
	w.OnTearOff = func(tab *Tab, sx, sy int32) {}
	w.detachLeafWindow(src, 400, 300)
	if closed != 1 {
		t.Fatalf("the emptied window did not close (closed=%d)", closed)
	}
	if len(w.Tabs) != 0 {
		t.Fatalf("source window kept %d tabs", len(w.Tabs))
	}
}

// A lone pane carries the same corner chip as a split one: hovering it
// reveals the grip, and dragging that onto another tab's row merges the
// pane into that tab.
func TestLonePaneDragsIntoAnotherTab(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.OutlineOpen()
	w.explorerFor().frac = 1
	if err := w.AddTab(`d:/two`); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	src := w.ActiveTab() // the pane drawn right now, so it has bounds
	leaf := src.Root.Leaf
	dst := w.Tabs[0]
	if dst == src {
		dst = w.Tabs[1]
	}
	gx, gy := gripXY(t, tt, src, src.Root)
	row := dst.stripBounds
	tt.Move(gx, gy) // hover reveals the chip on a lone pane
	tt.Frame()
	tt.Press(gx, gy)
	tt.Frame()
	if w.paneDrag == nil {
		t.Fatal("the grip took no press: a lone pane has no chip")
	}
	for i := 1; i <= 6; i++ {
		x := gx + float32(i)*(row.X+row.W/2-gx)/6
		y := gy + float32(i)*(row.Y+row.H/2-gy)/6
		tt.Move(x, y)
		tt.Frame()
	}
	// The OS button, as the poll sees it: a headless tester never presses
	// the real one, and a drag's up never reaches the element.
	w.paneDrag.armed = true
	tt.Release(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()

	if len(w.Tabs) != 1 {
		t.Fatalf("tabs=%d, want the emptied tab gone", len(w.Tabs))
	}
	tb := w.Tabs[0]
	if tb.LeafCount() != 2 {
		t.Fatalf("target tab holds %d leaves, want 2", tb.LeafCount())
	}
	found := false
	for _, n := range tb.Leaves() {
		if n.Leaf == leaf {
			found = true
		}
	}
	if !found {
		t.Fatal("the dragged pane is not in the target tab")
	}
}

func TestSplitAgentPaneDragsToTabBarToSeparate(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	a1 := NewAgentSessionPane(w, agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "codex", AgentName: "Codex CLI", State: agentproto.StateIdle}), LaunchAgentRequest{TargetID: "local", AgentID: "codex"})
	a2 := NewAgentSessionPane(w, agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "pi", AgentName: "Pi", State: agentproto.StateIdle}), LaunchAgentRequest{TargetID: "local", AgentID: "pi"})
	n1 := &PaneNode{Leaf: a1, TargetID: "local", DaemonAgentID: "ag-codex"}
	n2 := &PaneNode{Leaf: a2, TargetID: "local", DaemonAgentID: "ag-pi"}
	tb := w.ActiveTab()
	tb.Root = &PaneNode{Dir: DirH, Percent: 50, Ch: [2]*PaneNode{n1, n2}}
	tb.Focused = n2

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 760)
	tt.Frame()
	tt.Frame()

	// Hover right agent pane's grip cue and drag up into empty tab strip area.
	r2 := leafRect(t, tb, n2)
	gx, gy := r2.X+r2.W/2, r2.Y+6
	tt.Move(r2.X+r2.W/2, r2.Y+r2.H/2)
	tt.Frame()
	tt.Move(gx, gy)
	tt.Frame()

	strip := w.tabStripBounds
	if strip.W == 0 {
		t.Fatal("tabStripBounds is empty")
	}
	tx, ty := strip.X+strip.W-60, strip.Y+strip.H/2

	tt.Press(gx, gy)
	tt.Frame()
	for i := 1; i <= 6; i++ {
		tt.Move(gx+float32(i)*(tx-gx)/6, gy+float32(i)*(ty-gy)/6)
		tt.Frame()
	}
	if w.paneDrag == nil || !w.paneDrag.detachToTab {
		t.Fatalf("expected paneDrag.detachToTab=true over tab strip, got %+v", w.paneDrag)
	}
	w.paneDrag.armed = true
	tt.Release(tx, ty)
	tt.Frame()

	if len(w.Tabs) != 2 {
		t.Fatalf("expected 2 tabs after dragging split agent pane to strip, got %d", len(w.Tabs))
	}
	if w.Tabs[0].LeafCount() != 1 || w.Tabs[0].Root.Leaf != a1 || w.Tabs[0].Root.DaemonAgentID != "ag-codex" {
		t.Fatalf("remaining tab lost codex state: leaves=%d daemon=%q", w.Tabs[0].LeafCount(), w.Tabs[0].Root.DaemonAgentID)
	}
	if w.Tabs[1].LeafCount() != 1 || w.Tabs[1].Root.Leaf != a2 || w.Tabs[1].Root.DaemonAgentID != "ag-pi" {
		t.Fatalf("separated tab lost pi state: leaves=%d daemon=%q", w.Tabs[1].LeafCount(), w.Tabs[1].Root.DaemonAgentID)
	}
	if w.Active != 1 {
		t.Fatalf("expected separated tab active (1), got %d", w.Active)
	}
}
