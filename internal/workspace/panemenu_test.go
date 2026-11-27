package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
)

// A plain terminal answers the right-click with the pane's own items: a
// split, a rename, a close. The menu belongs to the pane under the
// pointer, so it also moves the keyboard there — splitting "whichever
// pane was focused last" would split the wrong one.
func TestPlainTerminalRightClickHasPaneItems(t *testing.T) {
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatalf("split: %v", err)
	}
	tt.Frame()
	if len(tb.Leaves()) != 2 {
		t.Fatalf("the tab holds %d panes, want 2", len(tb.Leaves()))
	}
	left, right := tb.Leaves()[0], tb.Leaves()[1]
	tb.Focused = left
	tt.Frame()

	r, ok := tb.bounds[right]
	if !ok || r.W == 0 {
		t.Skip("the right pane was not drawn in this environment")
	}
	tt.RightClickAt(r.X+r.W/2, r.Y+min(r.H/2, 30))
	tt.Frame()

	if _, ok := tt.Find(i18n.T("terminal.menu.split_pane_right")); !ok {
		t.Fatalf("the plain terminal's menu has no pane items: %v", tt.Texts())
	}
	if tb.Focused != right {
		t.Fatal("the menu did not move the keyboard to the pane that was clicked")
	}
}

// The pane a split creates is wired like any other: it answers the
// right-click with the same items. This is the case that used to leave a
// split pane with only copy and paste.
func TestSplitPaneAnswersTheRightClick(t *testing.T) {
	w := realWS(t)
	tb := w.ActiveTab()
	if err := tb.Split(w, DirV, true); err != nil {
		t.Fatalf("split: %v", err)
	}
	second := tb.Leaves()[1]
	tp, ok := leafTerm(second)
	if !ok {
		t.Fatalf("the split pane is not a terminal: %T", second.Leaf)
	}
	if tp.OnBlank == nil {
		t.Fatal("the split pane has no pane menu: its right-click is copy and paste only")
	}
	if tp.OnOpenLink == nil {
		t.Fatal("the split pane does not open links")
	}
}
