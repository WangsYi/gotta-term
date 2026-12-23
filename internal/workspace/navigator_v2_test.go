package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
)

// Clicking a session row under a project activates that session cleanly.
func TestMachineRowEntersItsFirstSpace(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.Tabs[0].Rename = "first-sess"
	w.pushTabIn(&fakePane{title: "tab-2", cwd: `d:\two`}, "tab-2", w.curSpaceKey())
	w.Activate(1)

	tt := frameOutline(w)
	row, ok := tt.Find("first-sess")
	if !ok {
		t.Fatalf("no session row for first-sess: %v", tt.Texts())
	}
	tt.ClickAt(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()

	if w.Active != 0 {
		t.Fatalf("clicking session landed on %d, want 0", w.Active)
	}
}

// The header + button opens Kettu's inline New Session Canvas.
func TestNavigatorHeadCarriesTheConnectionButton(t *testing.T) {
	testStore(t)
	w := newWS(t)
	tt := frameOutline(w)
	tt.Frame()

	r, ok := tt.Find(i18n.T("gotta.newsession.title"))
	if !ok {
		t.Fatalf("no New Session button in navigator: %v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if w.quickLaunch == nil || !w.quickLaunch.open || !tt.HasText(i18n.T("gotta.quicklaunch.terminal")) {
		t.Fatalf("clicking New Session did not open Quick Launch modal: %v", tt.Texts())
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

// Collapsing the sidebar exposes its expand button in the top context bar.
func TestSpaceChipShowsWheneverTheSidebarIsAway(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.explorerOpen = false

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	r, ok := tt.Find(i18n.T("gotta.sidebar.toggle"))
	if !ok {
		t.Fatalf("no sidebar expand button when sidebar is collapsed: %v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if !w.explorerOpen {
		t.Fatal("clicking top bar toggle did not reopen sidebar")
	}
}

// Projects section shows its project count chip whether expanded or folded.
func TestMachineCountShowsOnlyWhenFolded(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.pushTabIn(&fakePane{title: "box", cwd: "~"}, "ssh box", w.curSpaceKey())

	tt := frameOutline(w)
	tt.Frame()
	if !tt.HasText("2") {
		t.Fatalf("project count chip missing when unfolded: %v", tt.Texts())
	}

	w.setFold("section:projects", false)
	tt.Frame()
	if !tt.HasText("2") {
		t.Fatalf("folded Projects section lost its summary count: %v", tt.Texts())
	}
}
