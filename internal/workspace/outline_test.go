package workspace

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
)

// The outline lists every tab of the space on screen as that space's card;
// clicking a tab row jumps the workspace to that tab.
func TestOutlinePanel(t *testing.T) {
	testStore(t)
	w := newWS(t)
	if err := w.AddTab("d:\\two"); err != nil {
		t.Fatal(err)
	}
	if err := w.Tabs[1].Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	w.Tabs[0].Rename = "first"
	w.Tabs[1].Rename = "second"
	w.Active = 0
	w.explorerOpen = false

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()

	// Open the outline through the status bar's navigator button (the sidebar
	// starts closed above, so clicking Navigator opens the sidebar card).
	w.toggleSidePage(sideOutline)
	tt.Advance(300 * time.Millisecond)
	if w.sideView != sideOutline || !w.explorerOpen {
		t.Fatalf("navigator toggle: sideView=%d open=%v", w.sideView, w.explorerOpen)
	}
	if !tt.HasText("first") || !tt.HasText("second") {
		t.Fatalf("outline rows: %v", tt.Texts())
	}

	// A tab row click activates its tab.
	row, ok := tt.Find("second")
	if !ok {
		t.Fatal("no second row")
	}
	tt.ClickAt(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()
	if w.Active != 1 {
		t.Fatalf("row click: active=%d", w.Active)
	}

	// Clicking the top bar's Inspector toggle opens the right Files/Git drawer.
	exBtn, ok := tt.Find(i18n.T("gotta.inspector.toggle"))
	if !ok {
		t.Fatalf("inspector toggle button missing: %v", tt.Texts())
	}
	tt.ClickAt(exBtn.X+exBtn.W/2, exBtn.Y+exBtn.H/2)
	tt.Frame()
	if !w.rightOpen {
		t.Fatalf("inspector drawer toggle did not open right drawer")
	}

	// Clicking the sidebar collapse toggle collapses the sidebar cleanly.
	colBtn, ok := tt.Find(i18n.T("gotta.sidebar.toggle"))
	if !ok {
		t.Fatalf("sidebar collapse button missing: %v", tt.Texts())
	}
	tt.ClickAt(colBtn.X+colBtn.W/2, colBtn.Y+colBtn.H/2)
	tt.Frame()
	if w.explorerOpen {
		t.Fatal("sidebar toggle did not collapse the sidebar")
	}
}

// Bottom-right status bar omits duplicate sidebar/settings utility buttons.
func TestStatusBarHasNoDuplicateUtilityButtons(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.explorerOpen = false

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()

	for _, dup := range []string{
		i18n.T("gotta.outline.title"),
		i18n.T("gotta.explorer.title"),
		i18n.T("gotta.git.title"),
		i18n.T("menu.settings"),
	} {
		if _, ok := tt.Find(dup); ok {
			t.Fatalf("unexpected duplicate status bar toggle %q when sidebar is closed", dup)
		}
	}
}
