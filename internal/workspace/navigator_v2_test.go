package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// Clicking a space group row activates that space and never creates another.
func TestMachineRowEntersItsFirstSpace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sp := w.addOwnSpace("", "second")
	w.pushTabIn(&fakePane{title: "tab-2"}, "tab-2", sp.Key)
	first := w.normalSpaces("")[0].Key
	before := len(w.normalSpaces(""))
	w.useSpace(sp.Key)

	tt := frameOutline(w)
	row, ok := tt.Find(w.normalSpaces("")[0].Name)
	if !ok {
		t.Fatalf("no group row for default space: %v", tt.Texts())
	}
	tt.ClickAt(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()

	if got := w.curSpaceKey(); got != first {
		t.Fatalf("space row landed in %q, want %q", got, first)
	}
	if got := len(w.normalSpaces("")); got != before {
		t.Fatalf("clicking a space created another: %d spaces, want %d", got, before)
	}
}

// The connection + sits in the navigator's head: with no machine listed
// before it is connected, that is the only door in.
func TestNavigatorHeadCarriesTheConnectionButton(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tt := frameOutline(w)
	tt.Frame()

	r, ok := tt.Find(i18n.T("gotta.conn.new"))
	if !ok {
		t.Fatalf("no connection + in the navigator: %v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.menu.ssh")) {
		t.Fatalf("the + did not open the connection menu: %v", tt.Texts())
	}
}

// Connecting to an already-online herdr source focuses its existing pane rather
// than dialing a duplicate connection or duplicating tabs.
func TestConnectingAgainLandsOnTheMachine(t *testing.T) {
	testStore(t)

	w := newWS(t)
	src := newHerdrSource(hc.Options{Machine: "box-01"}, &hc.Conn{}, &fakeHC{terms: hcTerms()})
	w.srcs.add(src)
	n := &PaneNode{Leaf: &fakePane{title: "remote", hc: "box-01/t1"}, Source: src.Key()}
	tb := &Tab{Root: n, Focused: n, bounds: map[*PaneNode]ui.Rect{}, Space: spaceKey("", localSpaceID)}
	w.Tabs = append(w.Tabs, tb)
	w.Activate(0)

	beforeTabs := len(w.Tabs)
	w.hcOpen(hc.Options{Machine: "box-01"}, "")
	if len(w.Tabs) != beforeTabs {
		t.Fatalf("hcOpen duplicated tabs: got %d, want %d", len(w.Tabs), beforeTabs)
	}
	if w.ActiveTab() != tb || tb.Focused != n {
		t.Fatal("hcOpen did not focus existing source pane")
	}
}

// Closing a user group removes it and its tabs from the navigator.
func TestClosingTheLastSpaceDropsTheMachine(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sp := w.addOwnSpace("", "only")
	w.pushTabIn(&fakePane{title: "box", cwd: "~"}, "only-tab", sp.Key)
	w.useSpace(spaceKey("", localSpaceID))

	if w.spaceOf(sp.Key) == nil {
		t.Fatal("the space is missing before close")
	}
	w.closeOwnSpace(sp)
	if w.spaceOf(sp.Key) != nil {
		t.Fatalf("the space outlived closeOwnSpace: %v", w.allSpaces())
	}
	tt := frameOutline(w)
	tt.Frame()
	if tt.HasText("only-tab") {
		t.Fatalf("the closed space's tab still renders: %v", tt.Texts())
	}
}

// A space's own actions act on that space: the tab it makes lands there
// and the strip follows it, whether or not it was on screen.
func TestSpaceActionsStayInTheirSpace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sp := w.addOwnSpace("", "second")
	w.useSpace(spaceKey("", localSpaceID))

	w.newTabInSpace(sp)
	if got := w.curSpaceKey(); got != sp.Key {
		t.Fatalf("the new tab did not switch to its space: %q", got)
	}
	if n := len(w.spaceTabs(sp.Key)); n != 1 {
		t.Fatalf("the space holds %d tabs, want the new one", n)
	}
	if n := len(w.spaceTabs(spaceKey("", localSpaceID))); n != 1 {
		t.Fatalf("the other space changed: %d tabs", n)
	}
}

// The strip's chip is where a machine is connected while the navigator
// is away, so it shows whenever the sidebar does — even with a single
// space, where switching alone would not need it.
func TestSpaceChipShowsWheneverTheSidebarIsAway(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.explorerOpen = true
	if w.switcherShown() {
		t.Fatal("the chip is drawn with the sidebar open")
	}
	w.explorerOpen = false
	if !w.switcherShown() {
		t.Fatal("no chip with the sidebar closed and one space")
	}
	// The + beside it opens the same menu the navigator's does.
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	r, ok := tt.Find(i18n.T("gotta.conn.new"))
	if !ok {
		t.Fatalf("no connection + beside the chip: %v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.menu.ssh")) {
		t.Fatalf("the chip's + did not open the connection menu: %v", tt.Texts())
	}
}

// Each visible group row shows its tab count chip whether expanded or collapsed.
func TestMachineCountShowsOnlyWhenFolded(t *testing.T) {
	testStore(t)
	w := newWS(t)
	sp := w.addOwnSpace("", "remote")
	w.pushTabIn(&fakePane{title: "box", cwd: "~"}, "ssh box", sp.Key)
	w.useSpace(spaceKey("", localSpaceID))

	tt := frameOutline(w)
	tt.Frame()
	if got := countText(tt.Texts(), "1"); got != 2 {
		t.Fatalf("group counts: count(\"1\") = %d in %v, want 2 (default + remote)", got, tt.Texts())
	}

	w.setFold("space:"+sp.Key, false)
	tt.Frame()
	if got := countText(tt.Texts(), "1"); got != 2 {
		t.Fatalf("folded group lost its summary count: count(\"1\") = %d in %v, want 2", got, tt.Texts())
	}
}
