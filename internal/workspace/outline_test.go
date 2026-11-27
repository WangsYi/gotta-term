package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"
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
	w.Active = 0

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()

	// Open the outline through the activity rail's first item (top of the
	// outline leads, its spaces drive the tab group.
	tt.ClickAt(16, 15)
	tt.Frame()
	// Explorer off, outline on: tab and pane titles listed.
	if w.sideView != sideOutline || !w.explorerOpen {
		t.Fatalf("activity item: sideView=%d open=%v", w.sideView, w.explorerOpen)
	}
	if !tt.HasText("first") || !tt.HasText("two") {
		t.Fatalf("outline rows: %v", tt.Texts())
	}

	// A tab row click activates its tab.
	row, ok := tt.Find("two")
	if !ok {
		t.Fatal("no two row")
	}
	tt.ClickAt(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()
	if w.Active != 1 {
		t.Fatalf("row click: active=%d", w.Active)
	}

	// Clicking the active activity item collapses the sidebar.
	tt.ClickAt(16, 15)
	tt.Frame()
	if w.explorerOpen {
		t.Fatal("active item did not collapse the sidebar")
	}
	// And the explorer item still opens its own page.
	tt.ClickAt(16, 45)
	tt.Frame()
	if w.sideView != sideExplorer || !w.explorerOpen {
		t.Fatalf("explorer item: sideView=%d open=%v", w.sideView, w.explorerOpen)
	}
}
