package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/termview"
)

// The top-center pull-tab controls: hidden until the pointer enters a
// pane, when a bare top-center grip icon appears without a background
// box; hovering that cue expands symmetrically into split, drag grip,
// ⋯ menu and × close.
func TestPaneControls(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tb := w.ActiveTab()

	// Before hovering any pane (pointer on tab bar), even the cue icon stays hidden.
	tt.Move(500, 10)
	tt.Frame()
	if _, ok := tt.Find(i18n.T("gotta.pane.drag")); ok {
		t.Fatal("cue icon visible when pointer is outside pane")
	}

	// Lone pane: hovering the body shows the bare cue icon, while keeping
	// action buttons collapsed; hovering top-right also keeps buttons collapsed.
	lone := tb.Leaves()[0]
	lr := tb.bounds[lone]
	if lr.W == 0 {
		t.Fatal("lone pane has no committed bounds")
	}
	tt.Move(lr.X+lr.W/2, lr.Y+lr.H/2)
	tt.Frame()
	if _, ok := tt.Find(i18n.T("gotta.pane.drag")); !ok {
		t.Fatal("body hover did not show cue icon")
	}
	if _, ok := tt.Find(i18n.T("gotta.pane.menu")); ok {
		t.Fatal("body hover expanded pane controls")
	}
	tt.Move(lr.X+lr.W-20, lr.Y+28)
	tt.Frame()
	if _, ok := tt.Find(i18n.T("terminal.menu.close_pane")); ok {
		t.Fatal("top-right hover expanded pane controls")
	}

	// Hovering the lone pane's top-center cue expands all controls, and
	// clicking split_pane_right splits into 2 panes.
	tt.Move(lr.X+lr.W/2, lr.Y+8)
	tt.Frame()
	for _, key := range []string{
		"terminal.menu.split_pane_right",
		"terminal.menu.split_pane_down",
		"gotta.pane.drag",
		"gotta.pane.menu",
		"terminal.menu.close_pane",
	} {
		if _, ok := tt.Find(i18n.T(key)); !ok {
			t.Fatalf("expanded pull-tab missing %q", key)
		}
	}
	if err := tt.Click(i18n.T("terminal.menu.split_pane_right")); err != nil {
		t.Fatalf("click split right: %v", err)
	}
	tt.Frame()
	if tb.LeafCount() != 2 {
		t.Fatalf("leaves %d", tb.LeafCount())
	}

	// Split right pane: hovering its body or top-right does NOT expand controls.
	right := tb.Leaves()[1]
	rr := tb.bounds[right]
	if rr.W == 0 {
		t.Fatal("right pane has no committed bounds")
	}
	tt.Move(rr.X+rr.W/2, rr.Y+rr.H/2)
	tt.Frame()
	if _, ok := tt.Find(i18n.T("gotta.pane.menu")); ok {
		t.Fatal("split pane body hover expanded controls")
	}
	tt.Move(rr.X+rr.W-20, rr.Y+28)
	tt.Frame()
	if _, ok := tt.Find(i18n.T("terminal.menu.close_pane")); ok {
		t.Fatal("split pane top-right hover expanded controls")
	}

	// Hover the right pane's top-center cue, open ⋯ menu, then close via Escape.
	tt.Move(rr.X+rr.W/2, rr.Y+8)
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.pane.menu")); err != nil {
		t.Fatalf("click ⋯: %v", err)
	}
	tt.Frame()
	for _, key := range []string{"terminal.menu.split_pane_right", "terminal.menu.close_pane"} {
		if want := i18n.T(key); !tt.HasText(want) {
			t.Fatalf("pane menu missing %q: %v", want, tt.Texts())
		}
	}
	tt.Move(rr.X+rr.W/2, rr.Y+rr.H/2)
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, ok := tt.Find(i18n.T("terminal.menu.close_pane")); ok {
		t.Fatal("pull-tab stayed expanded after Escape + pointer leave")
	}

	// Hover the right pane's top-center cue again and click × to close it.
	tt.Move(rr.X+rr.W/2, rr.Y+8)
	tt.Frame()
	if err := tt.Click(i18n.T("terminal.menu.close_pane")); err != nil {
		t.Fatalf("click ×: %v", err)
	}
	tt.Frame()
	if tb.LeafCount() != 1 {
		t.Fatalf("close button left %d panes", tb.LeafCount())
	}
}

// Pinned tabs move into the leading pinned prefix; unpin leaves position.
func TestPinTab(t *testing.T) {
	testStore(t)
	w := realWS(t)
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
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	if err := w.AddTab(""); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	r := w.Tabs[0].stripBounds
	if r.W == 0 {
		t.Fatal("tab 0 has no strip bounds")
	}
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
