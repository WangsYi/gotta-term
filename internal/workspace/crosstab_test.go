package workspace

import (
	"testing"

	"gotta/internal/hc"

	"github.com/egoist/mygo/ui"
)

// machineTwoTabs is the real-close fixture with a second document tab:
// sp1 holds tb1 (t1 beside t2) and tb2 (t3 alone) — the shape a pane
// dragged from one of a machine's tabs into another needs.
func machineTwoTabs(t *testing.T) (*Workspace, *herdrSource, *realcloseCore, *Tab, *Tab) {
	t.Helper()
	testStore(t)
	w := newWS(t)
	core := &realcloseCore{terms: []hc.Terminal{
		{Address: "box-01/t1", State: "live", CreatedMS: 1, Cwd: "/srv/api"},
		{Address: "box-01/t2", State: "live", CreatedMS: 2, Cwd: "/srv/api"},
		{Address: "box-01/t3", State: "live", CreatedMS: 3, Cwd: "/srv/api"},
	}}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, core.conn(), &fakeHC{terms: core.terms})
	l := hc.Layout{Spaces: []hc.Space{{
		ID: "sp1", Name: "checkout",
		Tabs: []hc.LayoutTab{
			{ID: "tb1", Name: "fix login", Root: &hc.PaneBox{Type: "row", Children: []hc.PaneBox{
				{Type: "block", Content: &hc.BoxContent{Terminal: "t1"}},
				{Type: "block", Content: &hc.BoxContent{Terminal: "t2"}},
			}}},
			{ID: "tb2", Name: "watch logs", Root: &hc.PaneBox{Type: "block", Content: &hc.BoxContent{Terminal: "t3"}}},
		},
	}, {ID: "sp2", Name: "review"}}}
	qualifyLayoutTerminals(&l, "box-01")
	src.layout = l
	src.lver = 1
	w.srcs.add(src)

	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr, hc: addr}, nil
	}
	tb1 := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	tb2 := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb2"}, "")
	if tb1 == nil || len(tb1.Leaves()) != 2 || tb2 == nil || len(tb2.Leaves()) != 1 {
		t.Fatalf("the document's tabs opened as tb1=%v tb2=%v, want t1+t2 and t3",
			leafTitles(tb1), leafTitles(tb2))
	}
	return w, src, core, tb1, tb2
}

// A pane dragged from one tab onto a leaf of another moves cleanly without
// killing its terminal or writing a remote DocNameHerdr document.
func TestAPaneDraggedToAnotherTabOfTheMachine(t *testing.T) {
	w, _, core, tb1, tb2 := machineTwoTabs(t)

	moved := tb1.Leaves()[1]
	w.dropPaneCross(moved, tb2.Root, dropLeft)

	if got := leafTitles(tb1); len(got) != 1 || got[0] != "box-01/t1" {
		t.Fatalf("the source tab holds %v, want t1 alone", got)
	}
	got := leafTitles(tb2)
	if len(got) != 2 || got[0] != "box-01/t2" || got[1] != "box-01/t3" {
		t.Fatalf("the destination tab holds %v, want the moved pane beside t3", got)
	}
	if tb2.Root.Source != "" {
		t.Fatalf("internal split node retained Source=%q, want empty", tb2.Root.Source)
	}
	if core.docCount() != 0 {
		t.Fatalf("Plan A cross-tab drop wrote %d docs, want 0", core.docCount())
	}
	if k := core.kills(); len(k) != 0 {
		t.Fatalf("a move killed %v; the pane changed tabs, it did not close", k)
	}
}

// Releasing a pane on another tab row merges it beside that tab's focused
// pane without killing the terminal or writing DocNameHerdr.
func TestAPaneDroppedOnAnotherTabRowJoinsIt(t *testing.T) {
	w, _, core, tb1, tb2 := machineTwoTabs(t)

	w.movePaneToTab(tb1.Leaves()[1], tb2)

	if got := leafTitles(tb1); len(got) != 1 {
		t.Fatalf("the source tab holds %v, want its pane removed", got)
	}
	if got := leafTitles(tb2); len(got) != 2 {
		t.Fatalf("the tab it was dropped on holds %v, want both panes", got)
	}
	if tb2.Root.Source != "" {
		t.Fatalf("internal split node retained Source=%q, want empty", tb2.Root.Source)
	}
	if core.docCount() != 0 {
		t.Fatalf("Plan A movePaneToTab wrote %d docs, want 0", core.docCount())
	}
	if k := core.kills(); len(k) != 0 {
		t.Fatalf("joining a tab killed %v", k)
	}
}

// Under Workspace-First, a herdr pane can join a local tab to form a mixed split.
func TestAMachinesPaneDoesNotJoinALocalTab(t *testing.T) {
	w, _, core, tb1, _ := machineTwoTabs(t)
	local := &Tab{Root: &PaneNode{Leaf: &fakePane{title: "pwsh"}}, bounds: map[*PaneNode]ui.Rect{}}
	local.Focused = local.Root
	w.Tabs = append(w.Tabs, local)

	w.movePaneToTab(tb1.Leaves()[1], local)

	if got := leafTitles(tb1); len(got) != 1 || got[0] != "box-01/t1" {
		t.Fatalf("source tab holds %v, want t1 alone", got)
	}
	if got := leafTitles(local); len(got) != 2 || got[0] != "pwsh" || got[1] != "box-01/t2" {
		t.Fatalf("local tab holds %v, want [pwsh box-01/t2]", got)
	}
	if local.Root.Source != "" {
		t.Fatalf("mixed split parent retained Source=%q", local.Root.Source)
	}
	if k := core.kills(); len(k) != 0 || core.docCount() != 0 {
		t.Fatalf("kills=%v docs=%d", k, core.docCount())
	}
}

// Under Workspace-First, a pane from one herdr core can join a pane from
// another core in the same tab.
func TestAMachinesPaneDoesNotJoinAnotherMachine(t *testing.T) {
	w, _, core, tb1, _ := machineTwoTabs(t)
	other := &Tab{
		Root:   &PaneNode{Source: "box-02", Leaf: &fakePane{title: "box-02/t1", hc: "box-02/t1"}},
		bounds: map[*PaneNode]ui.Rect{},
	}
	other.Focused = other.Root
	w.Tabs = append(w.Tabs, other)

	w.movePaneToTab(tb1.Leaves()[1], other)

	if got := leafTitles(tb1); len(got) != 1 || got[0] != "box-01/t1" {
		t.Fatalf("source tab holds %v, want [box-01/t1]", got)
	}
	if got := leafTitles(other); len(got) != 2 || got[0] != "box-02/t1" || got[1] != "box-01/t2" {
		t.Fatalf("other tab holds %v, want [box-02/t1 box-01/t2]", got)
	}
	if other.Root.Source != "" {
		t.Fatalf("cross-core split parent retained Source=%q", other.Root.Source)
	}
	if k := core.kills(); len(k) != 0 || core.docCount() != 0 {
		t.Fatalf("kills=%v docs=%d", k, core.docCount())
	}
}

// Under Workspace-First, a local shell pane can join a herdr tab to form a mixed split.
func TestALocalPaneDoesNotJoinAMachinesTab(t *testing.T) {
	w, _, _, _, tb2 := machineTwoTabs(t)
	local := &Tab{bounds: map[*PaneNode]ui.Rect{}, Root: &PaneNode{Leaf: &fakePane{title: "pwsh"}}}
	local.Focused = local.Root
	w.Tabs = append(w.Tabs, local)

	w.movePaneToTab(local.Root, tb2)

	if got := leafTitles(tb2); len(got) != 2 || got[0] != "box-01/t3" || got[1] != "pwsh" {
		t.Fatalf("herdr tab holds %v, want [box-01/t3 pwsh]", got)
	}
	if tb2.Root.Source != "" {
		t.Fatalf("mixed split parent retained Source=%q", tb2.Root.Source)
	}
}

// A pane dropped on another pane tab merges smoothly without DocNameHerdr writes.
func TestJoiningAHandMadeTabGivesItADocumentEntry(t *testing.T) {
	w, _, core, tb1, _ := machineTwoTabs(t)
	hand := &Tab{
		Root:   &PaneNode{Source: "box-01", Leaf: &fakePane{title: "box-01/t9", hc: "box-01/t9"}},
		Space:  w.curSpaceKey(),
		bounds: map[*PaneNode]ui.Rect{},
	}
	hand.Focused = hand.Root
	w.Tabs = append(w.Tabs, hand)

	w.movePaneToTab(tb1.Leaves()[1], hand)

	if got := leafTitles(hand); len(got) != 2 || got[0] != "box-01/t9" || got[1] != "box-01/t2" {
		t.Fatalf("joined tab holds %v, want [box-01/t9 box-01/t2]", got)
	}
	if hand.Root.Source != "" || core.docCount() != 0 {
		t.Fatalf("root.Source=%q docs=%d, want clean local split", hand.Root.Source, core.docCount())
	}
	if k := core.kills(); len(k) != 0 {
		t.Fatalf("a move killed %v", k)
	}
}

// Dragging a pane onto another workspace group promotes it into a tab of that
// group without killing its terminal or writing a remote document.
func TestAPaneDraggedToAnotherSpaceGetsItsTabInTheDocument(t *testing.T) {
	w, _, core, tb1, _ := machineTwoTabs(t)
	sp := w.addOwnSpace("", "review")

	w.movePaneToSpace(tb1.Leaves()[1], sp)

	if got := leafTitles(tb1); len(got) != 1 || got[0] != "box-01/t1" {
		t.Fatalf("the source tab holds %v, want t1 alone", got)
	}
	var moved *Tab
	for _, t2 := range w.Tabs {
		if t2.Space == sp.Key {
			moved = t2
		}
	}
	if moved == nil || len(moved.Leaves()) != 1 || hcPaneAddr(moved.Leaves()[0].Leaf) != "box-01/t2" {
		t.Fatalf("the space holds %v, want box-01/t2 in a tab of it", moved)
	}
	if core.docCount() != 0 {
		t.Fatalf("Plan A movePaneToSpace wrote %d docs, want 0", core.docCount())
	}
	if k := core.kills(); len(k) != 0 {
		t.Fatalf("a move killed %v", k)
	}
}
