package workspace

import (
	"testing"

	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// aHerdrMachine puts a connected herdr machine with one arrangement
// space in the window: the fixture every case here starts from.
func aHerdrMachine(t *testing.T, w *Workspace) *herdrSource {
	t.Helper()
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: hcTerms()})
	src.layout = hc.Layout{Spaces: []hc.Space{
		{ID: "sp1", Name: "checkout"},
		{ID: "sp2", Name: "build"},
	}}
	w.srcs.add(src)
	return src
}

// A tab holding this machine's shell has no business in a herdr
// machine's space: a window from a build before spaces were keyed per
// machine could leave one there, and it read as a tab of no machine in
// the machine's strip. It comes home instead of being dropped.
func TestALocalTabInAMachineSpaceComesHome(t *testing.T) {
	testStore(t)
	w := newWS(t)
	aHerdrMachine(t, w)

	base := len(w.spaceTabs(spaceKey("", localSpaceID)))
	w.pushTabIn(&fakePane{title: "ps", cwd: "~"}, "", spaceKey("", localSpaceID))
	stray := w.pushTabIn(&fakePane{title: "ps", cwd: "~"}, "", spaceKey("", localSpaceID))
	stray.Space = spaceKey("box-01", "sp1") // what the old save says
	w.useSpace(spaceKey("box-01", "sp1"))

	if n := len(w.spaceTabs(spaceKey("box-01", "sp1"))); n != 1 {
		t.Fatalf("the machine's space starts with %d tabs, want the stray one", n)
	}
	w.healTabSpaces()
	if got, want := stray.Space, spaceKey("", localSpaceID); got != want {
		t.Fatalf("the stray tab stayed in %q, want %q", got, want)
	}
	if n := len(w.spaceTabs(spaceKey("box-01", "sp1"))); n != 0 {
		t.Fatalf("the machine's space still holds %d tabs", n)
	}
	if n := len(w.spaceTabs(spaceKey("", localSpaceID))); n != base+2 {
		t.Fatalf("this machine holds %d tabs, want %d", n, base+2)
	}
	// The strip followed the tab home: it was the one on screen.
	if got := w.curSpaceKey(); got != spaceKey("", localSpaceID) {
		t.Fatalf("the strip stayed in %q, want where the tab went", got)
	}
	if got := w.ActiveTab(); got != stray {
		t.Fatalf("the strip's active tab is %v, want the one that came home", got)
	}
}

// The same rule at creation: a tab pushed at a machine's space without
// the machine's pane lands here, not there.
func TestPushingALocalTabAtAMachineSpaceLandsHere(t *testing.T) {
	testStore(t)
	w := newWS(t)
	aHerdrMachine(t, w)

	tb := w.pushTabIn(&fakePane{title: "ps", cwd: "~"}, "", spaceKey("box-01", "sp1"))
	if got, want := tb.Space, spaceKey("", localSpaceID); got != want {
		t.Fatalf("tab landed in %q, want this machine's space", got)
	}
	if got := w.curSpaceKey(); got != spaceKey("", localSpaceID) {
		t.Fatalf("the strip stayed in %q, want this machine's space", got)
	}
}

// The strip shows one space's tabs, so the active tab is always one of
// them: activating a tab of another space takes the strip along.
func TestActivateTakesItsSpace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	aHerdrMachine(t, w)
	w.pushTabIn(&fakePane{title: "ps", cwd: "~"}, "", spaceKey("", localSpaceID))
	herdrTab := w.pushTabIn(&fakePane{title: "term", cwd: "~"}, "", spaceKey("box-01", "sp1"))
	herdrTab.Space = spaceKey("box-01", "sp1")
	w.useSpace(spaceKey("", localSpaceID))

	i := indexOfTab(w.Tabs, herdrTab)
	w.Activate(i)
	if got, want := w.curSpaceKey(), spaceKey("box-01", "sp1"); got != want {
		t.Fatalf("activating the tab left the strip in %q, want %q", got, want)
	}
	if w.Active != i {
		t.Fatalf("active = %d, want %d", w.Active, i)
	}
	if n := len(w.spaceTabs(w.curSpaceKey())); n != 1 {
		t.Fatalf("the strip's space holds %d tabs", n)
	}
}

// The navigator says which rows are herdr connections: a name alone
// ("box-01") could be an ssh host just as well.
func TestHerdrMachineRowIsMarked(t *testing.T) {
	testStore(t)
	w := newWS(t)
	aHerdrMachine(t, w)
	tt := frameOutline(w)
	tt.Frame()

	if !tt.HasText("box-01") {
		t.Fatalf("no machine row: %v", tt.Texts())
	}
	if !tt.HasText("HERDR") {
		t.Fatalf("the machine row does not say herdr: %v", tt.Texts())
	}
}

// A herdr machine with no arrangement of its own is one machine row: its
// floor space hangs under it when that space is on screen, so the row
// has to wear the machine's own marks — the HERDR pill, and the link's
// state in place of a count while it cannot take tabs.
func TestMergedHerdrMachineRowWearsTheMachineMarks(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: hcTerms()})
	w.srcs.add(src)
	w.useSpace(spaceKey("box-01", "_"))

	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("box-01") || !tt.HasText("HERDR") {
		t.Fatalf("the merged row does not say what machine it is: %v", tt.Texts())
	}
	if !tt.HasText(i18n.T("gotta.outline.connecting")) {
		t.Fatalf("a connecting row does not say so: %v", tt.Texts())
	}

	src.setLink(nil, &fakeHC{terms: hcTerms()})
	tt.Frame()
	if !tt.HasText("HERDR") {
		t.Fatalf("an online row lost the pill: %v", tt.Texts())
	}
	if tt.HasText(i18n.T("gotta.outline.connecting")) {
		t.Fatalf("an online row still says connecting: %v", tt.Texts())
	}

	src.offline()
	tt.Frame()
	if !tt.HasText("HERDR") || !tt.HasText(i18n.T("gotta.space.offline_short")) {
		t.Fatalf("an offline row lost the machine's marks: %v", tt.Texts())
	}
}

// A plain machine's row wears no herdr pill: the pill is what says a row
// is a connection, not just a machine the window has tabs of.
func TestAPlainMachineRowHasNoMachineMarks(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tt := frameOutline(w)
	tt.Frame()
	if tt.HasText("HERDR") {
		t.Fatalf("this machine's row wears a herdr pill: %v", tt.Texts())
	}
}

// A remote machine lists its spaces under its row: the machine row with
// its total, then the floor space — however it is named — and the space's
// tabs below that.
func TestRemoteMachineListsItsFloorSpace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.pushTabIn(&fakePane{title: "ps", cwd: "~"}, "", "wsl:arch/"+localSpaceID)
	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("arch") {
		t.Fatalf("no machine row: %v", tt.Texts())
	}
	if !tt.HasText(i18n.T("gotta.space.default")) {
		t.Fatalf("the machine's floor space is not listed: %v", tt.Texts())
	}
	if !tt.HasText("ps") {
		t.Fatalf("the space's tabs are not listed: %v", tt.Texts())
	}
}

// A terminal asked for on one of a machine's spaces lands in that space,
// not in the machine's first one: a + acts on the row it is on.
func TestANewTerminalLandsInTheSpaceItWasAskedFrom(t *testing.T) {
	testStore(t)
	w := newWS(t)
	src := aHerdrMachine(t, w)

	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr}, nil
	}
	w.useSpace(spaceKey("box-01", "sp2"))
	tb := w.openSpecAsTab(src, &PaneSpec{Source: src.Key(), Term: "t1"}, "")
	if tb == nil {
		t.Fatal("no tab opened")
	}
	if got, want := tb.Space, spaceKey("box-01", "sp2"); got != want {
		t.Fatalf("the terminal landed in %q, want the space it was asked from", got)
	}
}
