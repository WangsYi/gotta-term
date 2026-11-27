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

// A pane dragged from one of a machine's tabs onto a leaf of another
// lands there: the drop is a move on that machine, so both tab
// arrangements — the one that lost the pane and the one that gained it
// — are what the document must carry afterwards.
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

	untilReal(t, "both tab documents to carry the move", func() bool {
		sp := core.lastDoc().SpaceOf("sp1")
		if sp == nil || len(sp.Tabs) != 2 {
			return false
		}
		a, b := sp.TabOf("tb1"), sp.TabOf("tb2")
		return a != nil && b != nil && len(boxLeaves(a.Root)) == 1 && len(boxLeaves(b.Root)) == 2
	})
	sp := core.lastDoc().SpaceOf("sp1")
	if got := boxLeaves(sp.TabOf("tb1").Root); len(got) != 1 || got[0] != "t1" {
		t.Fatalf("the machine's tb1 holds %v, want t1", got)
	}
	if got := boxLeaves(sp.TabOf("tb2").Root); len(got) != 2 || got[0] != "t2" || got[1] != "t3" {
		t.Fatalf("the machine's tb2 holds %v, want t2 beside t3", got)
	}
	if k := core.kills(); len(k) != 0 {
		t.Fatalf("a move killed %v; the pane changed tabs, it did not close", k)
	}
}

// Releasing a pane on another of the machine's tab rows merges it
// beside that tab's focused pane — the lone-pane gesture — and both
// documents follow, so the merge survives the window.
func TestAPaneDroppedOnAnotherTabRowJoinsIt(t *testing.T) {
	w, _, core, tb1, tb2 := machineTwoTabs(t)

	w.movePaneToTab(tb1.Leaves()[1], tb2)

	if got := leafTitles(tb1); len(got) != 1 {
		t.Fatalf("the source tab holds %v, want its pane removed", got)
	}
	if got := leafTitles(tb2); len(got) != 2 {
		t.Fatalf("the tab it was dropped on holds %v, want both panes", got)
	}
	untilReal(t, "the joined arrangement to land in the document", func() bool {
		sp := core.lastDoc().SpaceOf("sp1")
		if sp == nil || len(sp.Tabs) != 2 {
			return false
		}
		return len(boxLeaves(sp.TabOf("tb1").Root)) == 1 && len(boxLeaves(sp.TabOf("tb2").Root)) == 2
	})
	if k := core.kills(); len(k) != 0 {
		t.Fatalf("joining a tab killed %v", k)
	}
}

// A pane of a machine does not join an ordinary tab: that tab writes
// no document, so the pane would leave the arrangement that keeps it
// and land where nothing records it — the next launch would not know
// it moved.
func TestAMachinesPaneDoesNotJoinALocalTab(t *testing.T) {
	w, _, core, tb1, _ := machineTwoTabs(t)
	local := &Tab{bounds: map[*PaneNode]ui.Rect{}}
	w.Tabs = append(w.Tabs, local)

	w.movePaneToTab(tb1.Leaves()[1], local)

	if got := leafTitles(tb1); len(got) != 2 {
		t.Fatalf("the machine's tab lost a pane to a local one: %v", got)
	}
	if n := len(local.Leaves()); n != 0 {
		t.Fatalf("a local tab took %d of the machine's panes", n)
	}
	if core.docCount() != 0 {
		t.Fatal("a refused drag still wrote the machine's document")
	}
}

// Nor does it join a tab of another machine: that tab's document would
// then name a terminal its core does not have.
func TestAMachinesPaneDoesNotJoinAnotherMachine(t *testing.T) {
	w, _, core, tb1, _ := machineTwoTabs(t)
	other := &Tab{bounds: map[*PaneNode]ui.Rect{}, Space: spaceKey("box-02", "sp1")}
	w.Tabs = append(w.Tabs, other)

	w.movePaneToTab(tb1.Leaves()[1], other)

	if got := leafTitles(tb1); len(got) != 2 {
		t.Fatalf("the machine's tab lost a pane to another machine: %v", got)
	}
	if n := len(other.Leaves()); n != 0 {
		t.Fatalf("another machine's tab took %d panes", n)
	}
	if core.docCount() != 0 {
		t.Fatal("a refused drag still wrote a document")
	}
}

// And a local shell does not join a machine's tab: the arrangement
// cannot record a pane the machine's document has no terminal for, so
// the tab would silently drop it on the next write.
func TestALocalPaneDoesNotJoinAMachinesTab(t *testing.T) {
	w, _, _, _, tb2 := machineTwoTabs(t)
	local := &Tab{bounds: map[*PaneNode]ui.Rect{}, Root: &PaneNode{Leaf: &fakePane{title: "pwsh"}}}
	local.Focused = local.Root
	w.Tabs = append(w.Tabs, local)

	w.movePaneToTab(local.Root, tb2)

	if got := leafTitles(tb2); len(got) != 1 || got[0] != "box-01/t3" {
		t.Fatalf("the machine's tab holds %v, want its own pane alone", got)
	}
	if local.Root == nil || len(local.Leaves()) != 1 {
		t.Fatal("the local pane left its tab")
	}
}

// A pane dropped on one of the machine's tabs that the document has
// not arranged yet — one started in this window — gets both written:
// the tab gains the entry it was missing, so the pane that joined it
// has somewhere to come back from.
func TestJoiningAHandMadeTabGivesItADocumentEntry(t *testing.T) {
	w, src, core, tb1, _ := machineTwoTabs(t)
	hand := &Tab{
		Root:   &PaneNode{Source: "box-01", Leaf: &fakePane{title: "box-01/t9", hc: "box-01/t9"}},
		Space:  spaceKey("box-01", "sp1"),
		bounds: map[*PaneNode]ui.Rect{},
	}
	hand.Focused = hand.Root
	w.Tabs = append(w.Tabs, hand)

	w.movePaneToTab(tb1.Leaves()[1], hand)

	if _, ok := src.refOf(hand); !ok {
		t.Fatal("the tab the pane joined still has no document entry")
	}
	untilReal(t, "the joined tab to land in the document", func() bool {
		sp := core.lastDoc().SpaceOf("sp1")
		if sp == nil {
			return false
		}
		for _, tb := range sp.Tabs {
			got := boxLeaves(tb.Root)
			if len(got) == 2 && got[0] == "t9" && got[1] == "t2" {
				return true
			}
		}
		return false
	})
	if k := core.kills(); len(k) != 0 {
		t.Fatalf("a move killed %v", k)
	}
}

// A pane dropped on another of the machine's space rows becomes a tab
// of that space — and, since the machine's spaces are its document,
// the pane's new tab is an entry there: the space it landed in holds
// the terminal, the tab it left no longer does, and nothing was ended.
func TestAPaneDraggedToAnotherSpaceGetsItsTabInTheDocument(t *testing.T) {
	w, src, core, tb1, _ := machineTwoTabs(t)
	sp := WSpace{Key: spaceKey("box-01", "sp2"), Source: "box-01", ID: "sp2", Name: "review"}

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
	if moved == nil || len(moved.Leaves()) != 1 {
		t.Fatalf("the space holds %v, want the dragged pane in a tab of it", moved)
	}
	if _, ok := src.refOf(moved); !ok {
		t.Fatal("the new tab has no entry in the document")
	}

	untilReal(t, "the new tab to land in the document", func() bool {
		l := core.lastDoc()
		s1, s2 := l.SpaceOf("sp1"), l.SpaceOf("sp2")
		return s1 != nil && s2 != nil && len(s2.Tabs) == 1 &&
			s1.TabOf("tb1") != nil && len(boxLeaves(s1.TabOf("tb1").Root)) == 1
	})
	l := core.lastDoc()
	if got := boxLeaves(l.SpaceOf("sp1").TabOf("tb1").Root); len(got) != 1 || got[0] != "t1" {
		t.Fatalf("the machine's tb1 holds %v, want t1", got)
	}
	if got := boxLeaves(l.SpaceOf("sp2").Tabs[0].Root); len(got) != 1 || got[0] != "t2" {
		t.Fatalf("the machine's new tab holds %v, want t2", got)
	}
	if k := core.kills(); len(k) != 0 {
		t.Fatalf("a move killed %v", k)
	}
}
