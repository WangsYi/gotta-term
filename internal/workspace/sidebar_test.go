package workspace

import (
	"testing"

	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// A window comes up with its navigator open on the outline: the spaces
// drive the strip, and a first launch has nothing else to show where the
// person is. Only a save that records the sidebar being closed keeps it
// closed — and the strip then carries the space chip instead (below).
func TestRestoreOpensTheOutlineByDefault(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.Apply(&WinState{})
	if !w.explorerOpen {
		t.Fatal("a window restored without a saved choice hides the sidebar")
	}
	if w.sideView != sideOutline {
		t.Fatalf("the sidebar came back on page %d, want the outline", w.sideView)
	}
}

// A save from before the sidebar's open state was recorded says false by
// accident — omitempty drops a closed flag, not an open one — so it must
// not be read as "the person closed it".
func TestRestoreIgnoresAnUnmarkedSave(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.Apply(&WinState{Explorer: false})
	if !w.explorerOpen {
		t.Fatal("an old save with explorer=false kept the sidebar closed")
	}
}

// The person's own choice wins: closing the sidebar is a preference, and
// the strip's space chip is the way back to the spaces.
func TestRestoreKeepsAClosedSidebar(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.Apply(&WinState{Explorer: false, ExplorerSet: true})
	if w.explorerOpen {
		t.Fatal("a saved closed sidebar opened itself")
	}
}

// The chip shows while the sidebar is away and there is somewhere to go;
// open, the sidebar lists the spaces and a second list would be noise.
func TestSpaceChipShowsOnlyWithoutTheSidebar(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: hcTerms()})
	src.layout = hc.Layout{Spaces: []hc.Space{
		{ID: "sp1", Name: "checkout"},
		{ID: "sp2", Name: "internal"},
	}}
	w.srcs.add(src)

	w.explorerOpen = true
	if w.switcherShown() {
		t.Fatal("the chip is drawn with the sidebar open")
	}
	w.explorerOpen = false
	if !w.switcherShown() {
		t.Fatal("no chip with the sidebar closed and several spaces")
	}
}

// The filter reaches the spaces section too: typing narrows machines
// and their spaces, not just the agent list. A machine that matches
// keeps all of its spaces; a query that matches nothing says so.
func TestNavigatorFilterReachesSpaces(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, nil)
	src.name = "box-01"
	src.layout = hc.Layout{Spaces: []hc.Space{
		{ID: "sp1", Name: "checkout", Folder: `C:/src/checkout`, Tabs: []hc.LayoutTab{
			{ID: "tb1", Name: "fix login", Root: box("t1")},
		}},
		{ID: "sp2", Name: "internal", Folder: `C:/src/internal`, Tabs: []hc.LayoutTab{
			{ID: "tb2", Name: "write", Root: box("t2")},
		}},
	}}
	w.srcs.add(src)
	tt := frameOutline(w)

	tt.Frame() // no query: both spaces of the machine are listed
	if !tt.HasText("checkout") || !tt.HasText("internal") {
		t.Fatalf("unfiltered list misses spaces: %v", tt.Texts())
	}

	w.outlineQuery = "internal"
	tt.Frame()
	if tt.HasText("checkout") {
		t.Fatalf("filter left a space that does not match: %v", tt.Texts())
	}
	if !tt.HasText("internal") {
		t.Fatalf("filter dropped the matching space: %v", tt.Texts())
	}

	// A machine whose own name matches keeps every space under it.
	w.outlineQuery = "box"
	tt.Frame()
	if !tt.HasText("checkout") || !tt.HasText("internal") {
		t.Fatalf("a machine hit should show all its spaces: %v", tt.Texts())
	}

	// Nothing matches: one honest line, not a blank panel.
	w.outlineQuery = "zzz"
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.outline.no_match")) {
		t.Fatalf("no-match hint missing: %v", tt.Texts())
	}
}
