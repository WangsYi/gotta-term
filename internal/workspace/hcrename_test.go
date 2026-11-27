package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
	"gotta/internal/i18n"
)

// menuHas reports whether the menu on screen offers an item, reading the
// labels the host drew: the workspace paints its menus in the scene, so
// the tester's platform menu is never the one shown.
func menuHas(t *testing.T, tt *ui.Tester, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if want := i18n.T(key); !tt.HasText(want) {
			t.Fatalf("the menu is missing %q: %v", want, tt.Texts())
		}
	}
}

// A pane in a herdr tab is a core terminal, and a person may name it.
// The machine view — the tab with its own strip, where the name once
// showed — is retired: herdr tabs are window tabs now, and their panes
// are named the way any pane is. What stays here is the machinery the
// pane menus still share.

// Right-clicking the terminal itself is how a person splits without
// leaving it: the menu is the pane menu, and its split asks the core for
// another terminal rather than opening a local shell in a client tab.
func TestHCTerminalMenuSplitsOnTheCore(t *testing.T) {
	w, hu, tb, core := newHCCore(t, liveTerm("t1", `C:\work`, 1))
	if err := w.hcMount(tb, hu, "t1", false, DirH); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	// The terminal fills the content area, right of the sidebar.
	tt.RightClickAt(900, 400)
	tt.Frame()
	menuHas(t, tt, "terminal.menu.split_pane_right", "terminal.menu.split_pane_down",
		"terminal.menu.rename_pane", "terminal.menu.close_pane")
	if err := tt.Click(i18n.T("terminal.menu.split_pane_right")); err != nil {
		t.Fatalf("split: %v", err)
	}
	pump(w)
	runs := core.runs()
	if len(runs) != 1 {
		t.Fatalf("the core ran %d terminals, want 1", len(runs))
	}
	if runs[0].On != hu.machine {
		t.Fatalf("the new terminal runs on %q, want this tab's machine %q", runs[0].On, hu.machine)
	}
	if tb.LeafCount() != 2 {
		t.Fatalf("the split left %d panes", tb.LeafCount())
	}
}

// A local pane's name is the window's own: the terminal's title belongs
// to the program inside it, so the name lives on the node and follows
// the layout — a split keeps it.
func TestLocalPaneRename(t *testing.T) {
	w := newWS(t)
	tb := w.ActiveTab()
	n := tb.Focused
	leaf := n.Leaf
	n.Leaf.(*fakePane).title = "shell"

	w.renamePane(tb, n)
	if w.askText == nil || !w.askText.open {
		t.Fatal("rename opened no dialog")
	}
	w.askText.open = false
	w.askText.onYes("build")
	if n.Name != "build" {
		t.Fatalf("name = %q", n.Name)
	}
	if tb.Title() != "build" {
		t.Fatalf("tab title = %q, want the pane's name", tb.Title())
	}
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	var kept *PaneNode
	for _, l := range tb.Leaves() {
		if l.Leaf == leaf {
			kept = l
		}
	}
	if kept == nil || kept.Name != "build" {
		t.Fatalf("the split lost the name: %+v", kept)
	}
	w.setPaneName(tb, kept, "")
	if got := kept.paneLabel(); got != "shell" {
		t.Fatalf("after reset = %q, want the terminal's own title", got)
	}
}
func TestHCTabRenameAndReset(t *testing.T) {
	w, hu, tb := newHCFixture(t)
	w.hcSelect(hu, "t1")
	tb.Rename = hcTabTitle(hu)
	w.resetTabName(tb)
	if tb.Rename != "herdr · local" {
		t.Fatalf("reset title = %q, want the mode and machine", tb.Rename)
	}
	tb.Rename, tb.named = "mine", true
	if got := hu.title(); got != "mine" {
		t.Fatalf("client title = %q, want the name the user gave", got)
	}
	// A status change re-titles the tab; a typed name survives it.
	w.hcSync(hu, hc.Event{Type: "status", Terminal: "t1"})
	if tb.Rename != "mine" {
		t.Fatalf("a sync overwrote the name: %q", tb.Rename)
	}
}
