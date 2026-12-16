package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/termview"
)

// The split-pane hover controls: ⋯ carries the pane menu, × closes the
// pane (the context menu alone was not findable).
func TestPaneControls(t *testing.T) {
	testStore(t)
	w := realWS(t)
	w.OutlineOpen()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tb.LeafCount() != 2 {
		t.Fatalf("leaves %d", tb.LeafCount())
	}
	// Hover the right pane, then its top-center grip cue to expand the controls.
	tt.Move(900, 300)
	tt.Frame()
	grip, ok := tt.Find(i18n.T("gotta.pane.drag"))
	if !ok {
		t.Fatalf("pane drag grip missing: %v", tt.Texts())
	}
	tt.Move(grip.X+grip.W/2, grip.Y+grip.H/2)
	tt.Frame()
	moreR, ok := tt.Find(i18n.T("gotta.pane.menu"))
	if !ok {
		t.Fatalf("pane menu button missing: %v", tt.Texts())
	}
	tt.ClickAt(moreR.X+moreR.W/2, moreR.Y+moreR.H/2) // ⋯
	tt.Frame()
	for _, key := range []string{"terminal.menu.split_pane_right", "terminal.menu.close_pane"} {
		if want := i18n.T(key); !tt.HasText(want) {
			t.Fatalf("pane menu missing %q: %v", want, tt.Texts())
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	closeR, ok := tt.Find(i18n.T("terminal.menu.close_pane"))
	if !ok {
		t.Fatalf("pane close button missing: %v", tt.Texts())
	}
	tt.ClickAt(closeR.X+closeR.W/2, closeR.Y+closeR.H/2)
	tt.Frame()
	if tb.LeafCount() != 1 {
		t.Fatalf("close button left %d panes", tb.LeafCount())
	}
}

// Pinned tabs move into the leading pinned prefix; unpin leaves position.
func TestPinTab(t *testing.T) {
	testStore(t)
	w := realWS(t)
	w.OutlineOpen()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	if err := w.AddTab(""); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	pinned := w.Tabs[1]
	w.PinTab(1)
	if w.Tabs[0] != pinned || !w.Tabs[0].Pinned {
		t.Fatal("pin did not lead the tab list")
	}
	if w.Active != 0 {
		t.Fatalf("active %d", w.Active)
	}
	w.UnpinTab(0)
	if w.Tabs[0].Pinned {
		t.Fatal("still pinned")
	}
}

// Reopen Closed Session rebuilds the last closed tab with its layout.
func TestReopenClosedSession(t *testing.T) {
	testStore(t)
	w := realWS(t)
	w.OutlineOpen()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tb := w.ActiveTab()
	tb.Rename = "kept"
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	w.CloseTab(0)
	if len(w.Tabs) != 0 {
		t.Fatalf("close left %d tabs", len(w.Tabs))
	}
	w.ReopenClosedSession()
	if len(w.Tabs) != 1 {
		t.Fatalf("reopened %d tabs", len(w.Tabs))
	}
	if w.Tabs[0].Rename != "kept" {
		t.Fatalf("rename %q", w.Tabs[0].Rename)
	}
	if w.Tabs[0].LeafCount() != 2 {
		t.Fatalf("leaves %d", w.Tabs[0].LeafCount())
	}
	w.ReopenClosedSession()
	if len(w.Tabs) != 1 {
		t.Fatal("reopen with an empty stack added a tab")
	}
}

// The tab context menu carries pin, rename, move, copy and close items.
func TestTabMenu(t *testing.T) {
	testStore(t)
	w := realWS(t)
	w.OutlineOpen()
	w.explorerFor().frac = 1
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	if err := w.AddTab(""); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	w.Activate(0) // the first tab has a right neighbour to move past
	tt.Frame()
	r := w.ActiveTab().stripBounds
	tt.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	for _, key := range []string{
		"workspace.tab.pin_tab", "workspace.tab.rename_tab", "workspace.tab.move_tab_right",
		"workspace.tab.copy_tab_title", "workspace.tab.copy_working_directory",
		"workspace.tab.close_tab", "workspace.tab.close_tabs_to_the_right",
	} {
		if want := i18n.T(key); !tt.HasText(want) {
			t.Fatalf("tab menu missing %q: %v", want, tt.Texts())
		}
	}
}

// Synchronize inputs broadcasts a submit to the tab's terminal panes.
func TestSyncInputs(t *testing.T) {
	testStore(t)
	w := realWS(t)
	w.OutlineOpen()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	leaves := tb.Leaves()
	left := leaves[0].Leaf.(*termview.Pane)
	right := leaves[1].Leaf.(*termview.Pane)
	left.Focus()
	tt.Frame()
	w.syncInputs = true
	tt.Type("echo sync-check-9")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, func() bool {
		for _, b := range right.Sess.Blocks() {
			if b.Command == "echo sync-check-9" {
				return true
			}
		}
		return false
	}, "synced submit")
}
