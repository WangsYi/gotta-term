package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

func TestShortcutFromFocusedPane(t *testing.T) {
	t.Setenv("GOTTA_SHELL", "powershell")
	w := &Workspace{NewPane: func(sh, dir string) (PaneContent, error) {
		sess, err := session.NewAt(120, 32, sh, dir)
		if err != nil {
			return nil, err
		}
		return termview.NewOn(sess, theme.Dark)
	}, Active: -1}
	_ = w.AddTab("")
	defer func() {
		for _, tb := range w.Tabs {
			for _, l := range tb.Leaves() {
				l.Leaf.Close()
			}
		}
	}()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	// Focus the pane's editor, then fire Ctrl+Shift+T (new tab),
	// Ctrl+Shift+D (split right), Ctrl+1 (activate tab 1).
	_ = tt.Click(i18n.T("gotta.input.label"))
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyT)
	tt.Frame()
	if len(w.Tabs) != 2 {
		t.Fatalf("Ctrl+Shift+T did not open a tab (tabs=%d)", len(w.Tabs))
	}
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyD)
	tt.Frame()
	if w.ActiveTab().LeafCount() != 2 {
		t.Fatalf("Ctrl+Shift+D did not split (leaves=%d)", w.ActiveTab().LeafCount())
	}
	tt.Key(ui.Ctrl|ui.Alt, ui.KeyLeft)
	tt.Frame()
	if w.ActiveTab().Focused != w.ActiveTab().Leaves()[0] {
		t.Fatal("Ctrl+Alt+Left did not move focus")
	}
	tt.Key(ui.Ctrl, ui.Key1)
	tt.Frame()
	if w.Active != 0 {
		t.Fatalf("Ctrl+1 active=%d", w.Active)
	}
}

// The input editor must stay at the bottom of its own pane when a
// vertical split leaves the top pane only a little room: the pane's
// content is clipped to its split slot and the editor bounds stay inside
// the leaf's bounds.
func TestVerticalSplitInputInsidePane(t *testing.T) {
	t.Setenv("GOTTA_SHELL", "powershell")
	w := &Workspace{NewPane: func(sh, dir string) (PaneContent, error) {
		sess, err := session.NewAt(120, 32, sh, dir)
		if err != nil {
			return nil, err
		}
		return termview.NewOn(sess, theme.Dark)
	}, Active: -1}
	_ = w.AddTab("")
	defer func() {
		for _, tb := range w.Tabs {
			for _, l := range tb.Leaves() {
				l.Leaf.Close()
			}
		}
	}()
	tb := w.ActiveTab()
	if err := tb.Split(w, DirV, false); err != nil {
		t.Fatal(err)
	}
	// Shrink the top pane to the split's minimum.
	tb.Root.Percent = 0.1
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tt.Frame()
	leaves := tb.Leaves()
	top := leaves[0].Leaf.(*termview.Pane)
	lr := tb.bounds[leaves[0]]
	ir := top.InputRect()
	if ir.H == 0 {
		t.Fatal("input editor never rendered")
	}
	if lr.W == 0 {
		t.Fatal("top leaf has no recorded bounds")
	}
	if ir.Y < lr.Y || ir.Y+ir.H > lr.Y+lr.H+1 {
		t.Fatalf("input %v escapes its pane %v", ir, lr)
	}
}
