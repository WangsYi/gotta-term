package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/editorpane"
	"gotta/internal/i18n"
	"gotta/internal/settings"
	"gotta/internal/vfs"
)

// openTestFile gives an editor pane a real file so Title/CWD work.
func openTestFile(t *testing.T, ep interface {
	OpenFile(string, int, int) error
}) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ep.OpenFile(p, 0, 0); err != nil {
		t.Fatal(err)
	}
}

// Detaching a split leaf removes it from the tree without closing it;
// docking puts it back into its home tab as a split.
func TestDetachDockSplitLeaf(t *testing.T) {
	w := realWS(t)
	t1 := w.ActiveTab()
	ep := w.newEditorPane()
	openTestFile(t, ep)
	t1.SplitContent(w, DirH, ep, true)
	if got := t1.LeafCount(); got != 2 {
		t.Fatalf("leaves = %d", got)
	}
	var node *PaneNode
	for _, n := range t1.Leaves() {
		if n.Leaf == ep {
			node = n
		}
	}
	d := w.detachLeaf(t1, node, ep)
	if d == nil {
		t.Fatal("detach refused")
	}
	if t1.LeafCount() != 1 {
		t.Fatalf("tab leaves = %d after detach", t1.LeafCount())
	}
	if len(w.detached) != 1 {
		t.Fatal("pane not tracked as detached")
	}
	w.dockEditor(d)
	if len(w.detached) != 0 {
		t.Fatal("pane still detached")
	}
	if t1.LeafCount() != 2 {
		t.Fatalf("tab leaves = %d after dock", t1.LeafCount())
	}
	found := false
	for _, n := range t1.Leaves() {
		if n.Leaf == ep {
			found = true
		}
	}
	if !found {
		t.Fatal("pane not re-embedded")
	}
}

// Detaching the only leaf of a tab swaps in a fresh shell pane so the
// window keeps a live tab.
func TestDetachOnlyLeaf(t *testing.T) {
	w := realWS(t)
	t1 := w.ActiveTab()
	ep := w.newEditorPane()
	// The tab holds just the editor: replace its root leaf.
	t1.Root = &PaneNode{Leaf: ep}
	t1.Focused = t1.Root
	d := w.detachLeaf(t1, t1.Root, ep)
	if d == nil {
		t.Fatal("detach refused")
	}
	if t1.Root.Leaf == ep {
		t.Fatal("root leaf not replaced")
	}
	if t1.LeafCount() != 1 {
		t.Fatalf("tab leaves = %d", t1.LeafCount())
	}
	w.dockEditor(d)
	if t1.LeafCount() != 2 {
		t.Fatalf("tab leaves = %d after dock", t1.LeafCount())
	}
}

// When the home tab is gone the pane docks as a tab of its own.
func TestDockAfterTabClosed(t *testing.T) {
	w := realWS(t)
	t1 := w.ActiveTab()
	ep := w.newEditorPane()
	openTestFile(t, ep)
	t1.SplitContent(w, DirH, ep, true)
	var node *PaneNode
	for _, n := range t1.Leaves() {
		if n.Leaf == ep {
			node = n
		}
	}
	d := w.detachLeaf(t1, node, ep)
	d.home = nil // home tab closed while detached
	tabs := len(w.Tabs)
	w.dockEditor(d)
	if len(w.Tabs) != tabs+1 {
		t.Fatalf("tabs = %d, want %d", len(w.Tabs), tabs+1)
	}
	if w.ActiveTab().Focused.Leaf != ep {
		t.Fatal("docked pane not in a new active tab")
	}
}

// Hovering an unfocused split editor pane reveals its corner chip;
// clicking ⋯ keeps the menu live while the pointer moves off the pane
// and "Move to new window" detaches that editor pane — even when the
// tab belongs to a herdr client (hc).
func TestPaneToolsMenuDetachesEditorEvenWithoutFocus(t *testing.T) {
	testStore(t)
	w := realWS(t)
	w.onDetached = func(*detached) {}
	dir := t.TempDir()
	f := filepath.Join(dir, "a.go")
	if err := os.WriteFile(f, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.OpenPath(f, 0, 0); err != nil {
		t.Fatal(err)
	}
	t1 := w.ActiveTab()
	t1.Focused = t1.Leaves()[0] // leave focus on the sibling terminal pane
	// Also simulate an hc-backed tab so blankPaneMenu cannot swallow editor actions.
	w.hcSet(t1, &hcUI{on: t1})
	_, ep := t1.editorLeaf()
	if ep == nil {
		t.Fatal("no editor leaf")
	}
	var edNode *PaneNode
	for _, n := range t1.Leaves() {
		if n.Leaf == ep {
			edNode = n
		}
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	r := t1.bounds[edNode]
	if r.W == 0 {
		t.Fatalf("editor bounds missing")
	}
	// Moving inside the editor body must not expand the top-center pull-tab.
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if _, ok := tt.Find(i18n.T("gotta.pane.menu")); ok {
		t.Fatalf("body hover unexpectedly expanded pane tools")
	}
	// Hovering the top-center pull-tab expands ⋯ (without clicking to focus).
	tt.Move(r.X+r.W/2, r.Y+8)
	tt.Frame()
	moreR, ok := tt.Find(i18n.T("gotta.pane.menu"))
	if !ok {
		t.Fatalf("pane menu icon not found: %v", tt.Texts())
	}
	tt.ClickAt(moreR.X+moreR.W/2, moreR.Y+moreR.H/2)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.editor.move_to_window")) {
		t.Fatalf("pane chip menu missing move_to_window: %v", tt.Texts())
	}
	if err := tt.Click(i18n.T("gotta.editor.move_to_window")); err != nil {
		t.Fatalf("click move_to_window: %v", err)
	}
	tt.Frame()
	if len(w.detached) != 1 || w.detached[0].pane != ep {
		t.Fatalf("editor was not detached: detached=%v leaves=%d", len(w.detached), t1.LeafCount())
	}
	if _, rem := t1.editorLeaf(); rem != nil {
		t.Fatal("editor leaf still present in source tab")
	}
}

	// Also verify with non-1.0 UIZoom (matching user settings ui_zoom = 1.2).
func TestPaneToolsMenuDetachesEditorAtZoom(t *testing.T) {
	testStore(t)
	settings.Current().Set(func(v *settings.Values) { v.UIZoom = 1.2 })
	defer settings.Current().Set(func(v *settings.Values) { v.UIZoom = 1.0 })
	w := realWS(t)
	w.onDetached = func(*detached) {}
	dir := t.TempDir()
	f := filepath.Join(dir, "a.go")
	if err := os.WriteFile(f, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.OpenPath(f, 0, 0); err != nil {
		t.Fatal(err)
	}
	t1 := w.ActiveTab()
	t1.Focused = t1.Leaves()[0]
	_, ep := t1.editorLeaf()
	var edNode *PaneNode
	for _, n := range t1.Leaves() {
		if n.Leaf == ep {
			edNode = n
		}
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	r := t1.bounds[edNode]
	// r is in content DIPs; pointer events to Tester take window DIPs (content * zoom).
	z := float32(1.2)
	tt.Move((r.X+r.W/2)*z, (r.Y+8)*z)
	tt.Frame()
	moreR, ok := tt.Find(i18n.T("gotta.pane.menu"))
	if !ok {
		t.Fatalf("pane menu icon not found: %v", tt.Texts())
	}
	tt.ClickAt(moreR.X+moreR.W/2, moreR.Y+moreR.H/2)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.editor.move_to_window")) {
		t.Fatalf("menu missing move_to_window at zoom 1.2: %v (moreR=%+v)", tt.Texts(), moreR)
	}
	mvR, _ := tt.Find(i18n.T("gotta.editor.move_to_window"))
	tt.ClickAt(mvR.X+mvR.W/2, mvR.Y+mvR.H/2)
	tt.Frame()
	if len(w.detached) != 1 || w.detached[0].pane != ep {
		t.Fatalf("editor was not detached at zoom 1.2: detached=%d", len(w.detached))
	}
}

// Once a window's editor pane is detached into its own window, opening
// another file, diff, split-open, or blame text — even from another tab
// in the same workspace — adds tabs to that detached window rather than
// opening a second editor pane in the main window.
func TestDetachedEditorOwnsNewOpensAcrossTabs(t *testing.T) {
	testStore(t)
	w := realWS(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a.go")
	b := filepath.Join(dir, "b.go")
	c := filepath.Join(dir, "c.go")
	dFile := filepath.Join(dir, "d.go")
	for _, p := range []string{a, b, c, dFile} {
		if err := os.WriteFile(p, []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.OpenPath(a, 0, 0); err != nil {
		t.Fatal(err)
	}
	t1 := w.ActiveTab()
	n, ep := t1.editorLeaf()
	d := w.detachLeaf(t1, n, ep)
	if d == nil {
		t.Fatal("detachLeaf failed")
	}
	// Switch to a new tab in the same main window before opening more files/diffs.
	if err := w.AddTabShell("", dir); err != nil {
		t.Fatal(err)
	}
	t2 := w.ActiveTab()
	if t2 == t1 {
		t.Fatal("did not switch to new tab")
	}

	if err := w.OpenPath(b, 0, 0); err != nil {
		t.Fatalf("OpenPath b: %v", err)
	}
	w.openDiffFS(nil, c, "c.go (diff)", "old\n", "new\n")
	w.openTextFS(nil, c, "blame:c.go", "blame text\n")
	w.OpenPathSplit(dFile)
	if err := w.OpenPath(c, 0, 0); err != nil {
		t.Fatalf("OpenPath c: %v", err)
	}

	if _, ep1 := t1.editorLeaf(); ep1 != nil {
		t.Fatal("t1 unexpectedly got a new editor leaf")
	}
	if _, ep2 := t2.editorLeaf(); ep2 != nil {
		t.Fatal("t2 unexpectedly got a new editor leaf")
	}
	if len(w.detached) != 1 {
		t.Fatalf("detached count = %d, want 1", len(w.detached))
	}
	// Paths() includes non-diff/non-merge tabs: a, b, blame:c, d, c (5);
	// plus the c.go diff tab in the same detached pane (active is c.go text).
	if got := len(d.pane.Paths()); got != 5 {
		t.Fatalf("detached editor non-diff tabs = %d (%v), want 5", got, d.pane.Paths())
	}
	if got := d.pane.Active(); got == nil || got.Diff != nil || got.Path != c {
		t.Fatalf("expected c.go text tab active, got %+v", got)
	}
}

// Opening a file in another tab while an editor pane is already docked
// moves that single editor pane instead of creating a second one.
func TestOneEditorPanePerWindowDockedAcrossTabs(t *testing.T) {
	testStore(t)
	w := realWS(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a.go")
	b := filepath.Join(dir, "b.go")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.OpenPath(a, 0, 0); err != nil {
		t.Fatal(err)
	}
	t1 := w.ActiveTab()
	if err := w.AddTabShell("", dir); err != nil {
		t.Fatal(err)
	}
	t2 := w.ActiveTab()
	if err := w.OpenPath(b, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, ep1 := t1.editorLeaf(); ep1 != nil {
		t.Fatal("t1 still holds an editor pane after t2 opened a file")
	}
	_, ep2 := t2.editorLeaf()
	if ep2 == nil || len(ep2.Paths()) != 2 {
		t.Fatalf("t2 editor pane missing prior tab: %v", ep2)
	}
}

// When the current space has zero panes/tabs (showing emptySpacePage),
// clicking or double-clicking a file in the explorer opens a new editor
// pane tab in that space rather than silently doing nothing.
func TestExplorerDoubleClickOpensFileInEmptySpace(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	hello := filepath.Join(dir, "hello.go")
	if err := os.WriteFile(hello, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := newWS(t)
	empty := w.addOwnSpace("", "Empty")
	if w.ActiveTab() != nil {
		t.Fatalf("expected empty active tab after switching to empty space, got %+v", w.ActiveTab())
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	w.ToggleExplorer()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	e := w.explorerFor()
	w.mountExplorerTree(vfs.Local, dir, "")
	tt.Frame()
	waitFor(t, tt, func() bool {
		e.tree.Drain()
		return tt.HasText("hello.go")
	}, "explorer shows hello.go")

	r, ok := tt.Find("hello.go")
	if !ok {
		t.Fatalf("hello.go missing in explorer: %v", tt.Texts())
	}
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	// Double-click the file row in the explorer while the current space has no panes.
	tt.ClickAt(cx, cy)
	tt.Frame()
	tt.ClickAt(cx, cy)
	tt.Frame()

	tb := w.ActiveTab()
	if tb == nil {
		t.Fatal("ActiveTab remained nil after double-clicking file in empty space")
	}
	if got := w.tabSpace(tb); got != empty.Key {
		t.Fatalf("tab space = %q, want empty space %q", got, empty.Key)
	}
	_, ep := tb.editorLeaf()
	if ep == nil || !strings.HasSuffix(ep.ActivePath(), "hello.go") {
		t.Fatalf("editor pane = %+v, want hello.go active", ep)
	}
}

func TestOpenFileAcrossEmptyAndNonEmptySpacesKeepsOneEditorPane(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a.go")
	b := filepath.Join(dir, "b.go")
	c := filepath.Join(dir, "c.go")
	dFile := filepath.Join(dir, "d.go")
	for _, p := range []string{a, b, c, dFile} {
		if err := os.WriteFile(p, []byte("package x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w := newWS(t)
	var dets []*detached
	w.onDetached = func(d *detached) { dets = append(dets, d) }

	tA := w.ActiveTab()
	spA := w.tabSpace(tA)
	spB := w.addOwnSpace("", "B")
	spC := w.addOwnSpace("", "C")

	// Empty space B -> open a.go -> gets editor-only tab in B.
	w.enterSpace(spB.Key)
	if w.ActiveTab() != nil {
		t.Fatal("expected nil ActiveTab in empty space B")
	}
	if err := w.OpenPath(a, 0, 0); err != nil {
		t.Fatal(err)
	}
	tB := w.ActiveTab()
	if tB == nil || w.tabSpace(tB) != spB.Key {
		t.Fatalf("tB = %+v, want space %q", tB, spB.Key)
	}
	if _, ep := tB.editorLeaf(); ep == nil || len(tB.Leaves()) != 1 {
		t.Fatalf("expected single editor leaf in tB, got %+v", tB.Leaves())
	}

	// Switch to empty space C -> open b.go -> moves editor-only tab without spawning phantom shell in B.
	w.enterSpace(spC.Key)
	if err := w.OpenPath(b, 0, 0); err != nil {
		t.Fatal(err)
	}
	if got := len(w.spaceTabs(spB.Key)); got != 0 {
		t.Fatalf("space B retained %d phantom tabs after editor moved", got)
	}
	tC := w.ActiveTab()
	if tC == nil || w.tabSpace(tC) != spC.Key {
		t.Fatalf("tC = %+v, want space %q", tC, spC.Key)
	}

	// Switch back to space A (has terminal tA) -> open c.go -> docks single editor pane into tA.
	w.enterSpace(spA)
	if err := w.OpenPath(c, 0, 0); err != nil {
		t.Fatal(err)
	}
	if got := len(w.spaceTabs(spC.Key)); got != 0 {
		t.Fatalf("space C retained %d phantom tabs after editor docked to A", got)
	}
	_, ep := tA.editorLeaf()
	if ep == nil || len(ep.Paths()) != 3 {
		t.Fatalf("tA editor = %v, want 3 open paths", ep)
	}

	// Detach editor, switch back to empty space B, open d.go -> opens in detached window!
	w.DetachEditor(ep)
	if len(dets) != 1 {
		t.Fatalf("detached count = %d, want 1", len(dets))
	}
	w.enterSpace(spB.Key)
	if w.ActiveTab() != nil {
		t.Fatal("expected nil ActiveTab in empty space B")
	}
	if err := w.OpenPath(dFile, 0, 0); err != nil {
		t.Fatal(err)
	}
	if w.ActiveTab() != nil {
		t.Fatalf("opening file with detached editor spawned unexpected tab in empty space B: %+v", w.ActiveTab())
	}
	var count int
	for _, tb := range w.Tabs {
		for _, n := range tb.Leaves() {
			if _, ok := n.Leaf.(*editorpane.Pane); ok {
				count++
			}
		}
	}
	if count != 0 || len(dets[0].pane.Paths()) != 4 {
		t.Fatalf("docked editors = %d, detached files = %v, want 0 and 4", count, dets[0].pane.Paths())
	}
}
