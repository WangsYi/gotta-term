package workspace

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/herdr"
)

// Two panes side by side become one horizontal split, the divider where
// the server drew it.
func TestHerdrSplitSideBySide(t *testing.T) {
	w := newWS(t)
	mk := func(id string) (PaneContent, error) { return &fakePane{title: id}, nil }
	root, err := herdrSplit([]herdr.LayoutPane{
		{PaneID: "w1:p1", Rect: herdr.Rect{X: 0, Y: 0, Width: 60, Height: 40}},
		{PaneID: "w1:p2", Rect: herdr.Rect{X: 60, Y: 0, Width: 60, Height: 40}},
	}, mk)
	if err != nil {
		t.Fatal(err)
	}
	if root.Leaf != nil || root.Dir != DirH || root.Percent != 50 {
		t.Fatalf("root = %+v", root)
	}
	if root.Ch[0].Leaf.Title() != "w1:p1" || root.Ch[1].Leaf.Title() != "w1:p2" {
		t.Fatalf("children = %q, %q", root.Ch[0].Leaf.Title(), root.Ch[1].Leaf.Title())
	}
	_ = w
}

// Left third, right two-thirds: the percentage follows the cut.
func TestHerdrSplitKeepsTheCutPosition(t *testing.T) {
	mk := func(id string) (PaneContent, error) { return &fakePane{title: id}, nil }
	root, err := herdrSplit([]herdr.LayoutPane{
		{PaneID: "left", Rect: herdr.Rect{X: 0, Y: 0, Width: 40, Height: 40}},
		{PaneID: "right", Rect: herdr.Rect{X: 40, Y: 0, Width: 80, Height: 40}},
	}, mk)
	if err != nil {
		t.Fatal(err)
	}
	if root.Dir != DirH || root.Percent < 33 || root.Percent > 34 {
		t.Fatalf("dir=%d pct=%v", root.Dir, root.Percent)
	}
}

// A left pane spanning both rows plus two stacked on the right nests:
// the first cut is horizontal, the right side stacks.
func TestHerdrSplitNests(t *testing.T) {
	mk := func(id string) (PaneContent, error) { return &fakePane{title: id}, nil }
	root, err := herdrSplit([]herdr.LayoutPane{
		{PaneID: "a", Rect: herdr.Rect{X: 0, Y: 0, Width: 60, Height: 40}},
		{PaneID: "b", Rect: herdr.Rect{X: 60, Y: 0, Width: 60, Height: 20}},
		{PaneID: "c", Rect: herdr.Rect{X: 60, Y: 20, Width: 60, Height: 20}},
	}, mk)
	if err != nil {
		t.Fatal(err)
	}
	if root.Dir != DirH {
		t.Fatalf("root dir = %d, want DirH", root.Dir)
	}
	right := root.Ch[1]
	if right.Dir != DirV {
		t.Fatalf("right dir = %d, want DirV", right.Dir)
	}
	if right.Ch[0].Leaf.Title() != "b" || right.Ch[1].Leaf.Title() != "c" {
		t.Fatalf("stack = %q, %q", right.Ch[0].Leaf.Title(), right.Ch[1].Leaf.Title())
	}
}

// Rects a client cannot read (all zero, as from a layout-less tab) must
// not produce a zero-width split: the panes stack instead.
func TestHerdrSplitWithoutGeometryStacks(t *testing.T) {
	mk := func(id string) (PaneContent, error) { return &fakePane{title: id}, nil }
	root, err := herdrSplit([]herdr.LayoutPane{{PaneID: "a"}, {PaneID: "b"}}, mk)
	if err != nil {
		t.Fatal(err)
	}
	if root.Dir != DirV || root.Ch[0].Leaf.Title() != "a" || root.Ch[1].Leaf.Title() != "b" {
		t.Fatalf("root = %+v", root)
	}
}

// Connecting takes the whole server over in one tab: the focused
// workspace's panes, and a navigator that switches to the others.
func TestOpenHerdrTakesTheServerInOneTab(t *testing.T) {
	testStore(t)
	w := newWS(t)

	snap := &herdr.Snapshot{
		FocusedWorkspaceID: "w1",
		Workspaces: []herdr.WorkspaceRecord{
			{ID: "w1", Label: "demo", ActiveTabID: "w1:t1"},
			{ID: "w2", Label: "api", ActiveTabID: "w2:t1"},
		},
		Tabs: []herdr.TabRecord{
			{ID: "w1:t1", WorkspaceID: "w1", Label: "1"},
			{ID: "w2:t1", WorkspaceID: "w2", Label: "1"},
		},
		Panes: []herdr.PaneRecord{
			{ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1"},
			{ID: "w2:p1", TabID: "w2:t1", WorkspaceID: "w2"},
		},
		Layouts: []herdr.LayoutRecord{
			{TabID: "w1:t1", Panes: []herdr.LayoutPane{{PaneID: "w1:p1"}}},
			{TabID: "w2:t1", Panes: []herdr.LayoutPane{{PaneID: "w2:p1"}}},
		},
	}
	oldFetch, oldPane := herdrFetch, herdrBridgePane
	t.Cleanup(func() { herdrFetch, herdrBridgePane = oldFetch, oldPane })
	herdrFetch = func(host, name string) (*herdr.Client, *herdr.Snapshot, error) {
		return &herdr.Client{Host: host, Session: name, Bin: "/home/dev/.local/bin/herdr"}, snap, nil
	}
	made := map[string]*fakePane{}
	herdrBridgePane = func(w *Workspace, c *herdr.Client, paneID string) (PaneContent, error) {
		p := &fakePane{title: paneID}
		made[paneID] = p
		return p, nil
	}

	before := len(w.Tabs)
	if err := w.OpenHerdr("ubuntu-vm", ""); err != nil {
		t.Fatal(err)
	}
	if len(w.Tabs) != before+1 {
		t.Fatalf("tabs = %d, want one for the whole server", len(w.Tabs)-before)
	}
	t1 := w.Tabs[before]
	if t1.Rename != "demo" || t1.Root.Leaf == nil || t1.Root.Leaf.Title() != "w1:p1" {
		t.Fatalf("tab = %q leaf %+v", t1.Rename, t1.Root.Leaf)
	}
	hu := w.herdrTabState(t1)
	if hu == nil {
		t.Fatal("the tab does not carry the server view")
	}

	// Switching workspace rebuilds the panes in the same tab and closes
	// the ones it replaced.
	w.herdrSwitch("w2", "")
	if t1.Root.Leaf.Title() != "w2:p1" {
		t.Fatalf("after switch leaf = %q", t1.Root.Leaf.Title())
	}
	if t1.Rename != "api" {
		t.Fatalf("title = %q", t1.Rename)
	}
	if !made["w1:p1"].closed {
		t.Fatal("the replaced pane was left running")
	}
	if w.Active != before {
		t.Fatalf("active = %d, want the server tab", w.Active)
	}
}

// The navigator lists the server's workspaces and switches on a click.
func TestHerdrBarListsAndSwitchesWorkspaces(t *testing.T) {
	testStore(t)
	w := newWS(t)
	snap := &herdr.Snapshot{
		FocusedWorkspaceID: "w1",
		Workspaces: []herdr.WorkspaceRecord{
			{ID: "w1", Label: "demo", ActiveTabID: "w1:t1"},
			{ID: "w2", Label: "api", ActiveTabID: "w2:t1"},
		},
		Tabs: []herdr.TabRecord{
			{ID: "w1:t1", WorkspaceID: "w1", Label: "1"},
			{ID: "w2:t1", WorkspaceID: "w2", Label: "1"},
		},
		Panes: []herdr.PaneRecord{
			{ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1"},
			{ID: "w2:p1", TabID: "w2:t1", WorkspaceID: "w2"},
		},
		Layouts: []herdr.LayoutRecord{
			{TabID: "w1:t1", Panes: []herdr.LayoutPane{{PaneID: "w1:p1"}}},
			{TabID: "w2:t1", Panes: []herdr.LayoutPane{{PaneID: "w2:p1"}}},
		},
	}
	oldFetch, oldPane := herdrFetch, herdrBridgePane
	t.Cleanup(func() { herdrFetch, herdrBridgePane = oldFetch, oldPane })
	herdrFetch = func(host, name string) (*herdr.Client, *herdr.Snapshot, error) {
		return &herdr.Client{Host: host}, snap, nil
	}
	herdrBridgePane = func(w *Workspace, c *herdr.Client, paneID string) (PaneContent, error) {
		return &fakePane{title: paneID}, nil
	}
	if err := w.OpenHerdr("ubuntu-vm", ""); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	texts := strings.Join(tt.Texts(), "|")
	if !strings.Contains(texts, "demo") || !strings.Contains(texts, "api") {
		t.Fatalf("navigator texts = %q", texts)
	}
	if err := tt.Click("api"); err != nil {
		t.Fatalf("click api: %v", err)
	}
	tt.Frame()
	if w.herdr.ws != "w2" {
		t.Fatalf("selected workspace = %q, want w2", w.herdr.ws)
	}
	if got := w.ActiveTab().Root.Leaf.Title(); got != "w2:p1" {
		t.Fatalf("pane = %q", got)
	}
}

// A server with nothing running is a message, not a blank window.
func TestOpenHerdrReportsAnEmptyServer(t *testing.T) {
	testStore(t)
	w := newWS(t)
	oldFetch := herdrFetch
	t.Cleanup(func() { herdrFetch = oldFetch })
	herdrFetch = func(host, name string) (*herdr.Client, *herdr.Snapshot, error) {
		return &herdr.Client{Host: host}, &herdr.Snapshot{}, nil
	}
	if err := w.OpenHerdr("ubuntu-vm", ""); err == nil {
		t.Fatal("an empty server connected silently")
	}
}
