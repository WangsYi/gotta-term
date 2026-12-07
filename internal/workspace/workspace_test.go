package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"gotta/internal/hc"
)

// fakePane is a PaneContent for model tests — no session, no terminal.
type fakePane struct {
	title, cwd string
	hc         string // the core terminal it streams, "" for a shell
	blank      func(*ui.Menu)
	exited     bool
	closed     bool
	onExit     func()
}

func (p *fakePane) View(c *ui.Context) ui.Element {
	box := ui.Box(c).Fill()
	if p.blank != nil {
		box = box.PopoverMenu(p.blank)
	}
	return box.Children(func() { ui.Text(c, p.title) })
}
func (p *fakePane) Title() string   { return p.title }
func (p *fakePane) CWD() string     { return p.cwd }
func (p *fakePane) Close()          { p.closed = true }
func (p *fakePane) Exited() bool    { return p.exited }
func (p *fakePane) OnExit(f func()) { p.onExit = f }

// HCTerminalAddr is what a pane dragged between windows carries.
func (p *fakePane) HCTerminalAddr() string { return p.hc }
func (p *fakePane) exit() {
	p.exited = true
	if p.onExit != nil {
		p.onExit()
	}
}

var panes = map[*fakePane]bool{}

func fakeFactory() (NewPaneFunc, *int) {
	n := 0
	return func(sh, dir string) (PaneContent, error) {
		n++
		p := &fakePane{title: dir, cwd: dir}
		panes[p] = true
		return p, nil
	}, &n
}

func newWS(t *testing.T) *Workspace {
	factory, _ := fakeFactory()
	w := &Workspace{NewPane: factory, Active: -1}
	if err := w.AddTab("d:\\one"); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestSplitAndCloseCollapse(t *testing.T) {
	w := newWS(t)
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	if tb.LeafCount() != 2 {
		t.Fatalf("leaves=%d", tb.LeafCount())
	}
	leaves := tb.Leaves()
	// Focused is the new (right) pane.
	if tb.Focused != leaves[1] {
		t.Fatal("new pane not focused")
	}
	if tb.Root.Dir != DirH || tb.Root.Ch[1] != leaves[1] {
		t.Fatal("tree shape wrong")
	}
	// Split down inside the right pane.
	if err := tb.Split(w, DirV, true); err != nil {
		t.Fatal(err)
	}
	if tb.LeafCount() != 3 {
		t.Fatalf("leaves=%d", tb.LeafCount())
	}
	// Close the focused (bottom-right) pane: parent collapses.
	foc := tb.Focused
	tb.ClosePane(w, foc)
	if !foc.Leaf.Exited() && !foc.Leaf.(*fakePane).closed {
		t.Fatal("leaf not closed")
	}
	if tb.LeafCount() != 2 {
		t.Fatalf("after close leaves=%d", tb.LeafCount())
	}
	if tb.Root.Dir != DirH {
		t.Fatal("root no longer horizontal split")
	}
	// Close the last two leaves one at a time (Leaves() re-walks — a
	// stale node from the earlier list would be orphaned by collapse).
	for len(w.Tabs) > 0 && tb.LeafCount() > 0 {
		tb.ClosePane(w, tb.Leaves()[0])
	}
	if len(w.Tabs) != 0 {
		t.Fatalf("tabs=%d after last pane closed", len(w.Tabs))
	}
}

func TestNavigateGeometry(t *testing.T) {
	w := newWS(t)
	tb := w.ActiveTab()
	_ = tb.Split(w, DirH, true) // A | B
	tb.FocusPane(w, tb.Leaves()[0])
	_ = tb.Split(w, DirV, true) // A over A2 | B
	leaves := tb.Leaves()
	// Fabricate bounds: A top-left, A2 bottom-left, B right.
	tb.bounds[leaves[0]] = ui.Rect{X: 0, Y: 0, W: 100, H: 50}
	tb.bounds[leaves[1]] = ui.Rect{X: 0, Y: 60, W: 100, H: 50}
	tb.bounds[leaves[2]] = ui.Rect{X: 110, Y: 0, W: 100, H: 110}
	tb.FocusPane(w, leaves[0])
	tb.NavigatePane(w, 1) // right → B
	if tb.Focused != leaves[2] {
		t.Fatal("right nav failed")
	}
	tb.NavigatePane(w, 0) // left → A
	if tb.Focused != leaves[0] {
		t.Fatal("left nav failed")
	}
	tb.NavigatePane(w, 3) // down → A2
	if tb.Focused != leaves[1] {
		t.Fatal("down nav failed")
	}
	tb.NavigatePane(w, 2) // up → A
	if tb.Focused != leaves[0] {
		t.Fatal("up nav failed")
	}
	// DFS order for next/prev.
	w.NavNext()
	if tb.Focused != leaves[1] {
		t.Fatal("nav next")
	}
	w.NavPrev()
	if tb.Focused != leaves[0] {
		t.Fatal("nav prev")
	}
}

func TestTabOps(t *testing.T) {
	w := newWS(t)
	_ = w.AddTab("d:\\two")
	_ = w.AddTab("d:\\three")
	_ = w.AddTab("d:\\four")
	if len(w.Tabs) != 4 || w.Active != 3 {
		t.Fatalf("tabs=%d active=%d", len(w.Tabs), w.Active)
	}
	w.MoveTab(3, 1)
	if w.Tabs[1].FocusedCWD() != "d:\\four" || w.Active != 1 {
		t.Fatalf("move: %+v", w.Tabs)
	}
	w.CloseTabsRight(1)
	if len(w.Tabs) != 2 {
		t.Fatalf("close right: %d", len(w.Tabs))
	}
	w.Activate(0)
	w.CloseOtherTabs(0)
	if len(w.Tabs) != 1 || w.Tabs[0].FocusedCWD() != "d:\\one" {
		t.Fatalf("close others: %+v", w.Tabs)
	}
	// Closing the last tab fires OnLastTabClosed.
	closed := false
	w.OnLastTabClosed = func() { closed = true }
	w.CloseTab(0)
	if !closed {
		t.Fatal("OnLastTabClosed not fired")
	}
}

func TestClosingLastTabOfOneWorkspaceKeepsWindowOpenWhileOtherWorkspacesExist(t *testing.T) {
	testStore(t)

	// 1. User-created second workspace exists while local/main has 0 tabs:
	// closing the second workspace's only tab must not quit the app.
	w := newWS(t)
	closed := 0
	w.OnLastTabClosed = func() { closed++ }
	sp := w.addOwnSpace("", "second")
	w.CloseTab(0) // close initial tab in default so default now has 0 tabs
	w.pushTabIn(&fakePane{title: "s2", cwd: "~"}, "", sp.Key)
	if closed != 0 {
		t.Fatalf("closing default's tab while second workspace exists fired OnLastTabClosed (%d)", closed)
	}
	w.CloseTab(0) // now len(w.Tabs) == 0, but both default and second exist
	if closed != 0 || w.Active != -1 {
		t.Fatalf("emptying second workspace quit or mis-indexed: closed=%d active=%d", closed, w.Active)
	}

	// Closing the user-created workspace itself via closeOwnSpace falls back
	// to default without quitting the app.
	w.pushTabIn(&fakePane{title: "s2", cwd: "~"}, "", sp.Key)
	w.closeOwnSpace(sp)
	if closed != 0 || w.curSpaceKey() != spaceKey("", localSpaceID) {
		t.Fatalf("closeOwnSpace quit or stayed on deleted space: closed=%d space=%q", closed, w.curSpaceKey())
	}

	// 2. A connected herdr source workspace exists while local/main has 0 tabs:
	// closing the herdr space's last tab keeps the window open.
	w2 := newWS(t)
	closed2 := 0
	w2.OnLastTabClosed = func() { closed2++ }
	src := newHerdrSource(hc.Options{Machine: "box-01"}, nil, &fakeHC{terms: boxTerms()})
	w2.srcs.add(src)
	w2.pushTabIn(&fakePane{title: "hc-tab", cwd: "~"}, "", spaceKey(src.Key(), "_"))
	w2.CloseTab(0) // close default tab
	w2.CloseTab(0) // close last tab of herdr workspace
	if closed2 != 0 {
		t.Fatalf("emptying herdr workspace quit while default workspace exists: closed=%d", closed2)
	}

	// 3. Closing the last tab of one Workspace-First group while another group
	// still has tabs switches to the remaining group instead of quitting.
	w3 := newWS(t)
	closed3 := 0
	w3.OnLastTabClosed = func() { closed3++ }
	work := w3.addOwnSpace("", "work")
	w3.pushTabIn(&fakePane{title: "wsl", cwd: "~"}, "wsl", work.Key)
	w3.CloseTab(1) // empty "work" group while default /main keeps tab 0
	if closed3 != 0 {
		t.Fatalf("emptying user group quit while another group exists: closed=%d", closed3)
	}
}

func TestExitClosesPaneAndTab(t *testing.T) {
	w := newWS(t)
	tb := w.ActiveTab()
	_ = tb.Split(w, DirH, true)
	left, right := tb.Leaves()[0], tb.Leaves()[1]
	right.Leaf.(*fakePane).exit()
	w.drainWork()
	if tb.LeafCount() != 1 || tb.Focused.Leaf != left.Leaf {
		t.Fatal("exited pane not closed")
	}
	gone := false
	w.OnLastTabClosed = func() { gone = true }
	left.Leaf.(*fakePane).exit()
	w.drainWork()
	if !gone {
		t.Fatal("last pane exit did not close the tab")
	}
}

func TestTitleAndMaximize(t *testing.T) {
	w := newWS(t)
	tb := w.ActiveTab()
	tb.Rename = "work"
	if tb.Title() != "work" {
		t.Fatal("rename wins")
	}
	tb.Rename = ""
	if tb.Title() != "one" {
		t.Fatalf("title %q", tb.Title())
	}
	_ = tb.Split(w, DirH, true)
	w.ToggleMaximize()
	if !tb.Maxed {
		t.Fatal("not maxed")
	}
	w.ToggleMaximize()
	if tb.Maxed {
		t.Fatal("still maxed")
	}
}

func TestRestoreRoundtrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("LOCALAPPDATA", dir)
	w := newWS(t)
	tb := w.ActiveTab()
	tb.Rename = "work"
	tb.Color = "red"
	_ = tb.Split(w, DirH, true)
	tb.Root.Percent = 40
	_ = w.AddTab("d:\\two")
	w.Active = 0
	if err := w.Save(); err != nil {
		t.Fatal(err)
	}
	s := Load()
	if s == nil {
		t.Fatal("no state")
	}
	if len(s.Tabs) != 2 || s.Active != 0 {
		t.Fatalf("state %+v", s)
	}
	if s.Tabs[0].Rename != "work" || s.Tabs[0].Color != "red" {
		t.Fatal("rename/color lost")
	}
	root := s.Tabs[0].Root
	if root == nil || root.Dir != DirH || root.Percent != 40 {
		t.Fatalf("root %+v", root)
	}
	if root.Ch[0].Cwd != "d:\\one" || root.Ch[1].Cwd != "d:\\one" {
		t.Fatalf("cwds %+v", root.Ch)
	}
	// Rebuild into a fresh workspace. The startup tab is replaced, not
	// kept next to the restored ones.
	w3, _ := New(func(sh, d string) (PaneContent, error) {
		return &fakePane{cwd: d, title: d}, nil
	}, "")
	w3.Apply(s)
	if len(w3.Tabs) != 2 || w3.ActiveTab().LeafCount() != 2 {
		t.Fatalf("apply: %d tabs", len(w3.Tabs))
	}
	if w3.Tabs[0].Title() != "work" {
		t.Fatal("apply: title")
	}
	// Corrupt file → nil.
	p, _ := file()
	os.WriteFile(p, []byte("{bad"), 0o644)
	if Load() != nil {
		t.Fatal("corrupt file loaded")
	}
	var js WinState
	if b, err := os.ReadFile(filepath.Join(dir, "gotta", "workspace.json")); err == nil {
		_ = json.Unmarshal(b, &js)
	}
}
