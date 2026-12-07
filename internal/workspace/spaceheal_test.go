package workspace

import (
	"testing"

	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// aHerdrMachine puts a connected herdr source in the window.
func aHerdrMachine(t *testing.T, w *Workspace) *herdrSource {
	t.Helper()
	src := newHerdrSource(hc.Options{Machine: "box-01"}, &hc.Conn{}, &fakeHC{terms: hcTerms()})
	w.srcs.add(src)
	return src
}

// Under Workspace-First, unknown legacy machine spaces heal back to /main, while
// valid user-made spaces keep both local and herdr tabs side by side.
func TestALocalTabInAMachineSpaceComesHome(t *testing.T) {
	testStore(t)
	w := newWS(t)
	aHerdrMachine(t, w)

	base := len(w.spaceTabs(spaceKey("", localSpaceID)))
	w.pushTabIn(&fakePane{title: "ps", cwd: "~"}, "", spaceKey("", localSpaceID))
	stray := w.pushTabIn(&fakePane{title: "ps", cwd: "~"}, "", spaceKey("", localSpaceID))
	stray.Space = spaceKey("box-01", "sp1") // legacy unknown space key
	w.space = spaceKey("box-01", "sp1")

	w.healTabSpaces()
	if got, want := stray.Space, spaceKey("", localSpaceID); got != want {
		t.Fatalf("the stray tab stayed in %q, want %q", got, want)
	}
	if n := len(w.spaceTabs(spaceKey("", localSpaceID))); n != base+2 {
		t.Fatalf("this machine holds %d tabs, want %d", n, base+2)
	}
	if got := w.curSpaceKey(); got != spaceKey("", localSpaceID) {
		t.Fatalf("the strip stayed in %q, want default space", got)
	}
	if got := w.ActiveTab(); got != stray {
		t.Fatalf("the strip's active tab is %v, want the one that came home", got)
	}
}

// Pushing a tab to an unknown machine space normalizes onto /main; pushing to a
// user space keeps it there cleanly.
func TestPushingALocalTabAtAMachineSpaceLandsHere(t *testing.T) {
	testStore(t)
	w := newWS(t)
	aHerdrMachine(t, w)

	tb := w.pushTabIn(&fakePane{title: "ps", cwd: "~"}, "", spaceKey("box-01", "sp1"))
	if got, want := tb.Space, spaceKey("", localSpaceID); got != want {
		t.Fatalf("tab landed in %q, want default space", got)
	}
	if got := w.curSpaceKey(); got != spaceKey("", localSpaceID) {
		t.Fatalf("the strip stayed in %q, want default space", got)
	}
}

// The strip shows one space's tabs, so activating a tab in another user space
// switches the strip along with it.
func TestActivateTakesItsSpace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	aHerdrMachine(t, w)
	sp := w.addOwnSpace("", "work")
	w.pushTabIn(&fakePane{title: "ps", cwd: "~"}, "", spaceKey("", localSpaceID))
	herdrTab := w.pushTabIn(&fakePane{title: "term", cwd: "~"}, "", sp.Key)
	w.useSpace(spaceKey("", localSpaceID))

	i := indexOfTab(w.Tabs, herdrTab)
	w.Activate(i)
	if got, want := w.curSpaceKey(), sp.Key; got != want {
		t.Fatalf("activating the tab left the strip in %q, want %q", got, want)
	}
	if w.Active != i {
		t.Fatalf("active = %d, want %d", w.Active, i)
	}
	if n := len(w.spaceTabs(w.curSpaceKey())); n != 1 {
		t.Fatalf("the strip's space holds %d tabs", n)
	}
}

// The top Connections tray lists each herdr core without extra per-protocol blocks.
func TestHerdrMachineRowIsMarked(t *testing.T) {
	testStore(t)
	w := newWS(t)
	aHerdrMachine(t, w)
	tt := frameOutline(w)
	tt.Frame()

	if !tt.HasText("box-01") {
		t.Fatalf("no connection row: %v", tt.Texts())
	}
	if !tt.HasText(i18n.T("gotta.nav.connections")) {
		t.Fatalf("missing Connections tray header: %v", tt.Texts())
	}
}

// Connections tray rows show connecting / orphan count / offline states.
func TestMergedHerdrMachineRowWearsTheMachineMarks(t *testing.T) {
	testStore(t)
	w := newWS(t)
	boxTerms := []hc.Terminal{
		{Address: "box-01/t1", State: "live", CreatedMS: 1},
		{Address: "box-01/t2", State: "live", CreatedMS: 2},
		{Address: "box-01/t3", State: "live", CreatedMS: 3},
	}
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: boxTerms})
	w.srcs.add(src)

	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("box-01") || !tt.HasText(i18n.T("gotta.nav.connections")) {
		t.Fatalf("the Connections tray does not list box-01: %v", tt.Texts())
	}
	if !tt.HasText(i18n.T("gotta.outline.connecting")) {
		t.Fatalf("a connecting row does not say so: %v", tt.Texts())
	}

	src.setLink(&hc.Conn{}, &fakeHC{terms: boxTerms})
	tt.Frame()
	if tt.HasText(i18n.T("gotta.outline.connecting")) {
		t.Fatalf("an online row still says connecting: %v", tt.Texts())
	}
	if !tt.HasText(i18n.T("gotta.conn.orphans_chip", 3)) {
		t.Fatalf("online tray row should show 3 background orphans: %v", tt.Texts())
	}

	src.offline()
	tt.Frame()
	if !tt.HasText("box-01") || !tt.HasText(i18n.T("gotta.space.offline_short")) {
		t.Fatalf("an offline row lost its offline state: %v", tt.Texts())
	}
}

// Without any herdr source registered, the Connections tray stays hidden.
func TestAPlainMachineRowHasNoMachineMarks(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tt := frameOutline(w)
	tt.Frame()
	if tt.HasText(i18n.T("gotta.nav.connections")) {
		t.Fatalf("window with no herdr core renders Connections tray: %v", tt.Texts())
	}
}

// Single default space lists tabs directly in 1-level flat mode.
func TestRemoteMachineListsItsFloorSpace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.pushTabIn(&fakePane{title: "ps", cwd: "~"}, "ps-remote", w.curSpaceKey())
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("ps-remote") {
		t.Fatalf("the tab is not listed in flat mode: %v", tt.Texts())
	}
}

// Opening a source terminal places it directly into the currently active space.
func TestANewTerminalLandsInTheSpaceItWasAskedFrom(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := aHerdrMachine(t, w)
	sp := w.addOwnSpace("", "review")

	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr}, nil
	}
	w.useSpace(sp.Key)
	tb := w.openSpecAsTab(src, &PaneSpec{Source: src.Key(), Term: "t1"}, "")
	if tb == nil {
		t.Fatal("no tab opened")
	}
	if got, want := tb.Space, sp.Key; got != want {
		t.Fatalf("the terminal landed in %q, want %q", got, want)
	}
}
