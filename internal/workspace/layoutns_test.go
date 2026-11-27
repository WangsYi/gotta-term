package workspace

import (
	"testing"

	"gotta/internal/hc"
)

// docLayout is a machine's herdr-app document as it is written on the
// machine: bare terminal ids, one tab holding a two-pane split.
func docLayout() hc.Layout {
	return hc.Layout{Spaces: []hc.Space{{
		ID: "sp1", Name: "checkout",
		Tabs: []hc.LayoutTab{{
			ID: "tb1", Name: "fix login",
			Root: &hc.PaneBox{Type: "row", Children: []hc.PaneBox{
				{Type: "block", Content: &hc.BoxContent{Terminal: "t1"}},
				{Type: "block", Content: &hc.BoxContent{Terminal: "t2"}},
			}},
		}},
	}}}
}

// The document a machine keeps names its terminals the way its own core
// does — bare ids. A window reaching that machine through the local core
// speaks "machine/term" for everything it does with it, so the layout
// is read into that namespace, and put back into the machine's before
// it is written: herdr-app there reads bare ids, and a doc holding
// prefixed ones would name terminals that do not exist.
func TestTheLayoutRidesTheMachinesNamespace(t *testing.T) {
	l := docLayout()
	qualifyLayoutTerminals(&l, "box-01")
	got := boxLeaves(l.Spaces[0].Tabs[0].Root)
	want := []string{"box-01/t1", "box-01/t2"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("after qualifying: %v, want %v", got, want)
	}
	// A name that already carries a machine is left alone.
	qualifyLayoutTerminals(&l, "box-01")
	if got := boxLeaves(l.Spaces[0].Tabs[0].Root); got[0] != "box-01/t1" {
		t.Fatalf("re-qualifying moved a name: %v", got)
	}
	localizeLayoutTerminals(&l, "box-01")
	got = boxLeaves(l.Spaces[0].Tabs[0].Root)
	if len(got) != 2 || got[0] != "t1" || got[1] != "t2" {
		t.Fatalf("after localizing: %v, want bare ids", got)
	}
}

// A pane the document's tab names opens as that tab — one window tab
// holding the machine's split, not a tab per terminal. The machine's
// terminals as the local core lists them carry its name, which is the
// namespace the qualified document now speaks.
func TestADocumentTabOpensAsOneTabWithItsSplit(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: []hc.Terminal{
		{Address: "box-01/t1", State: "live", CreatedMS: 1, Cwd: `C:\Users\dev\api`},
		{Address: "box-01/t2", State: "live", CreatedMS: 2, Reported: true},
	}})
	l := docLayout()
	qualifyLayoutTerminals(&l, "box-01")
	src.layout = l
	w.srcs.add(src)

	var attached []string
	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		attached = append(attached, addr)
		return &fakePane{title: addr}, nil
	}
	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	if tb == nil {
		t.Fatal("the document's tab did not open")
	}
	leaves := tb.Leaves()
	if len(leaves) != 2 {
		t.Fatalf("the tab holds %d panes, want the split's two", len(leaves))
	}
	if len(attached) != 2 || attached[0] != "box-01/t1" || attached[1] != "box-01/t2" {
		t.Fatalf("attached %v, want both of the split's terminals", attached)
	}
	for _, n := range leaves {
		if n.Source != "box-01" {
			t.Fatalf("a pane of %q in the machine's tab", n.Source)
		}
	}
	if got, want := tb.Space, spaceKey("box-01", "sp1"); got != want {
		t.Fatalf("the tab sits in %q, want %q", got, want)
	}
}

// A machine whose arrangement could not be read fell back to a "_" space
// and a tab per terminal. The arrangement reads now, so a tab parked in
// the stand-in comes home to the machine's first real space — the
// stand-in's row is gone the moment there is a real one to show.
func TestATabInTheStandInSpaceComesHome(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := aHerdrMachine(t, w)

	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr}, nil
	}
	tb := w.openSpecAsTab(src, &PaneSpec{Source: src.Key(), Term: "box-01/t9"}, "")
	if tb == nil {
		t.Fatal("no tab opened")
	}
	tb.Space = spaceKey("box-01", "_") // what the stand-in saved
	w.useSpace(tb.Space)

	w.healTabSpaces()
	if got, want := tb.Space, spaceKey("box-01", "sp1"); got != want {
		t.Fatalf("the tab stayed in %q, want the machine's first space %q", got, want)
	}
}
