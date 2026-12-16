package workspace

import (
	"testing"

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

// The chip shows while the sidebar is away; open, the sidebar lists the spaces.
func TestSpaceChipShowsOnlyWithoutTheSidebar(t *testing.T) {
	testStore(t)
	w := newWS(t)
	_ = w.addOwnSpace("", "checkout")
	_ = w.addOwnSpace("", "internal")

	w.explorerOpen = true
	if w.switcherShown() {
		t.Fatal("the chip is drawn with the sidebar open")
	}
	w.explorerOpen = false
	if !w.switcherShown() {
		t.Fatal("no chip with the sidebar closed and several spaces")
	}
}

// The filter reaches the Projects section too: typing narrows projects and sessions cleanly.
func TestNavigatorFilterReachesSpaces(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.AddProject("local", `d:\checkout`)
	w.AddProject("local", `d:\internal`)
	w.pushTabIn(&fakePane{title: "fix login", cwd: `d:\checkout`}, "fix login", w.curSpaceKey())
	w.pushTabIn(&fakePane{title: "write", cwd: `d:\internal`}, "write", w.curSpaceKey())
	tt := frameOutline(w)

	tt.Frame() // no query: both projects are listed
	if !tt.HasText("checkout") || !tt.HasText("internal") {
		t.Fatalf("unfiltered list misses projects: %v", tt.Texts())
	}

	w.outlineQuery = "internal"
	tt.Frame()
	if tt.HasText("checkout") {
		t.Fatalf("filter left a project that does not match: %v", tt.Texts())
	}
	if !tt.HasText("internal") {
		t.Fatalf("filter dropped the matching project: %v", tt.Texts())
	}

	// Nothing matches: no-match hint renders.
	w.outlineQuery = "zzz"
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.sidebar.no_projects")) {
		t.Fatalf("empty filtered sidebar missing hint: %v", tt.Texts())
	}
}
