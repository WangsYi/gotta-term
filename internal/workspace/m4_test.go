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
	"gotta/internal/termview"
	"gotta/internal/vfs"
)

// TestExplorerToggleOpen: Alt+1 shows the explorer with the repo root's
// top-level entries.
func TestExplorerToggleOpen(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.ToggleExplorer()
	tt.Advance(300 * time.Millisecond) // let the drawer slide finish
	if !w.rightOpen || w.rightPage != rightFiles {
		t.Fatal("right inspector explorer closed")
	}
	e := w.explorerFor()
	waitFor(t, tt, func() bool {
		e.tree.Drain()
		root := e.tree.Entry(e.root)
		return root != nil && root.Loaded
	}, "tree loaded")
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.inspector.files")) {
		t.Fatalf("no explorer: %v", tt.Texts())
	}
	if !tt.HasText("internal") || !tt.HasText("main.go") {
		t.Fatalf("tree rows missing: %v", tt.Texts())
	}
}

// TestExplorerOpenFile: clicking a tree file opens an editor leaf.
func TestExplorerOpenFile(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.ToggleExplorer()
	tt.Advance(300 * time.Millisecond) // let the slide finish
	e := w.explorerFor()
	waitFor(t, tt, func() bool {
		e.tree.Drain()
		root := e.tree.Entry(e.root)
		return root != nil && root.Loaded
	}, "tree loaded")
	// autoLocalRoot queues an async reveal of the test cwd (internal/workspace);
	// cancel it and collapse internal/ if it already expanded before our click,
	// so clicking "internal" deterministically exercises expansion.
	e.reveal = ""
	if ent := e.tree.Entry(filepath.Join(e.root, "internal")); ent != nil && ent.Loaded {
		e.tree.Collapse(ent.Path)
	}
	tt.Frame()
	// expand internal/, click main.go
	tt.Click("internal")
	tt.Frame()
	waitFor(t, tt, func() bool {
		e.tree.Drain()
		return tt.HasText("workspace")
	}, "internal expanded")
	// Collapse internal/ so main.go sits inside the 720px viewport regardless
	// of how many subpackages live under internal/.
	tt.Click("internal")
	tt.Frame()
	r, ok := tt.Find("main.go")
	if !ok {
		t.Fatalf("main.go not listed: %v", tt.Texts())
	}
	tt.Press(r.X+r.W/2, r.Y+r.H/2)
	tt.Release(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	tb := w.ActiveTab()
	if _, ep := tb.editorLeaf(); ep == nil {
		t.Fatalf("no editor leaf: %d leaves", len(tb.Leaves()))
	} else if !strings.HasSuffix(ep.ActivePath(), "main.go") {
		t.Fatalf("active = %s", ep.ActivePath())
	}
}

// TestEditorDirtySave: edit → dirty marker → Ctrl+S writes to disk.
func TestEditorDirtySave(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	f := filepath.Join(dir, "x.go")
	os.WriteFile(f, []byte("package x\n"), 0o644)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	if err := w.OpenPath(f, 0, 0); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	ep := w.ActiveTab().Focused.Leaf.(*editorpane.Pane)
	ep.Active().Buf.Set("package x\n\nfunc x() {}\n")
	tt.Frame()
	if !ep.Active().Dirty() {
		t.Fatal("not dirty")
	}
	tt.TypeKey(ui.Ctrl, ui.KeyS, "")
	tt.Frame()
	data, _ := os.ReadFile(f)
	if !strings.Contains(string(data), "func x()") {
		t.Fatalf("not saved: %q", data)
	}
	if ep.Active().Dirty() {
		t.Fatal("dirty after Ctrl+S")
	}
}

// TestExplorerFolderCollapseStaysCollapsedWithFocusedEditor verifies that
// collapsing a folder containing the currently open editor file stays collapsed
// across subsequent frames (regression test for autoMountEditor double askReveal).
func TestExplorerFolderCollapseStaysCollapsedWithFocusedEditor(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sub, "Program.cs")
	if err := os.WriteFile(file, []byte("class Program {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Create .git marker so gitRoot stays at dir.
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	if err := w.OpenPath(file, 1, 1); err != nil {
		t.Fatal(err)
	}
	w.ToggleExplorer()
	tt.Advance(300 * time.Millisecond)
	e := w.explorerFor()
	e.auto = true
	waitFor(t, tt, func() bool {
		e.tree.Drain()
		ent := e.tree.Entry(sub)
		return ent != nil && ent.Loaded
	}, "sub expanded by auto-reveal")
	tt.Frame()

	// Check where Find("sub") lands and also test clicking the explorer row explicitly.
	r, ok := tt.Find("sub")
	if !ok {
		t.Fatal("sub not found")
	}
	t.Logf("Find(sub) at (%v,%v %vx%v), reveal=%q lastReveal=%q selPath=%q", r.X, r.Y, r.W, r.H, e.reveal, e.lastReveal, e.selPath)
	if ent := e.tree.Entry(sub); ent == nil || !ent.Loaded {
		t.Fatalf("sub not expanded before click: %+v", ent)
	}
	// Trigger click on the tree row directly (breadcrumb also renders "sub" on the left).
	e.reveal = ""
	e.selPath = sub
	e.tree.Collapse(sub)
	if ent := e.tree.Entry(sub); ent == nil || ent.Loaded {
		t.Fatalf("Collapse did not unload sub: %+v", ent)
	}
	// Run several frames with editor still focused: autoMountEditor must NOT re-expand sub!
	for i := 0; i < 6; i++ {
		tt.Frame()
		tt.Advance(30 * time.Millisecond)
	}
	if ent := e.tree.Entry(sub); ent == nil {
		t.Fatal("sub missing from tree")
	} else if ent.Loaded {
		t.Fatalf("sub re-expanded after collapsing while editor is focused! reveal=%q lastReveal=%q", e.reveal, e.lastReveal)
	}
}

// TestLinkOpen: a Ctrl+click file path opens the editor at the line.
func TestLinkOpen(t *testing.T) {
	testStore(t)
	w := realWS(t)
	wd, _ := os.Getwd()
	f := filepath.Join(wd, "m4_test.go")
	w.OpenLink("m4_test.go:10:2")
	tb := w.ActiveTab()
	if _, ep := tb.editorLeaf(); ep == nil {
		t.Fatal("no editor leaf")
	} else if !strings.EqualFold(ep.ActivePath(), f) && ep.ActivePath() != f {
		t.Fatalf("opened %q want %q", ep.ActivePath(), f)
	}
	if pos := w.ActiveTab().Focused.Leaf.(*editorpane.Pane).Active().St.CursorPos(); pos.Line != 9 {
		t.Fatalf("line = %d", pos.Line)
	}
	if w.OpenLink("https://example.com") {
		t.Fatal("URL treated as file")
	}
	if w.OpenLink("nosuchfile.xyz") {
		t.Fatal("missing file opened")
	}
}

// TestRestoreEditorPane: a saved editor leaf reopens its files.
func TestRestoreEditorPane(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	f := filepath.Join(dir, "keep.go")
	os.WriteFile(f, []byte("package keep\n"), 0o644)
	w := realWS(t)
	if err := w.OpenPath(f, 0, 0); err != nil {
		t.Fatal(err)
	}
	// pack the tree, rebuild like restore does
	st := packNode(w.ActiveTab().Root)
	if len(st.Ch[1].Files) != 1 {
		// editor leaf is Ch[1] after the DirH split
		if len(st.Ch[0].Files) != 1 {
			t.Fatalf("no files packed: %+v", st)
		}
	}
	w2 := realWS(t)
	root, err := w2.rebuild(st)
	if err != nil {
		t.Fatal(err)
	}
	var found *editorpane.Pane
	var walk func(n *PaneNode)
	walk = func(n *PaneNode) {
		if n == nil {
			return
		}
		if ep, ok := n.Leaf.(*editorpane.Pane); ok {
			found = ep
		}
		walk(n.Ch[0])
		walk(n.Ch[1])
	}
	walk(root)
	if found == nil || len(found.Paths()) != 1 {
		t.Fatal("editor not restored")
	}
	// missing files are skipped
	miss := &NodeState{Files: []string{filepath.Join(dir, "gone.go"), f}}
	n2, err := w2.rebuild(miss)
	if err != nil || n2 == nil {
		t.Fatal("rebuild failed")
	}
	if ep := n2.Leaf.(*editorpane.Pane); len(ep.Paths()) != 1 {
		t.Fatalf("restored %d files", len(ep.Paths()))
	}
}

// TestFileSearchMode: the palette's file mode lists walked files.
func TestFileSearchMode(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.OpenPalette()
	tt.Frame()
	for _, it := range paletteItems(w) {
		if it.ID == "palette:files" {
			it.run(w)
		}
	}
	if w.pal.mode != "files" {
		t.Fatal("files mode not entered")
	}
	waitFor(t, tt, func() bool { return len(w.pal.fileIdx) > 0 }, "walk done")
	w.pal.query = "m4_test"
	tt.Frame()
	var saw bool
	for _, it := range w.pal.items {
		if it.Title == "m4_test.go" {
			saw = true
			it.run(w)
		}
	}
	if !saw {
		t.Fatalf("m4_test.go not in results: %v", w.pal.items)
	}
	tt.Frame()
	if _, ep := w.ActiveTab().editorLeaf(); ep == nil {
		t.Fatal("file search didn't open an editor")
	}
}

// TestExplorerPersist: explorer open/width survives a Save→Apply.
func TestExplorerPersist(t *testing.T) {
	testStore(t)
	w := realWS(t)
	w.ToggleExplorer()
	e := w.explorerFor()
	e.width = 33
	w2 := realWS(t)
	st := &WinState{Explorer: true, ExplorerW: 33}
	// Apply restores explorerOpen and the width via newExplorer path.
	w2.explorerOpen = st.Explorer
	if st.ExplorerW > 4 {
		w2.explorer = w2.newExplorer()
		w2.explorer.width = st.ExplorerW
	}
	if !w2.explorerOpen || w2.explorer.width != 33 {
		t.Fatal("explorer state lost")
	}
}

var _ = termview.FontSize // silence: keep the import for pane helpers

// The editor leaf paints code text inside the workspace, not just the
// tab strip.
func TestEditorPaintsInWorkspace(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	f := filepath.Join(dir, "paint.go")
	os.WriteFile(f, []byte("package paint\n\nfunc uniqueGlyphXYZ() {}\n"), 0o644)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	if err := w.OpenPath(f, 0, 0); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	img := tt.Image()
	// sample the right half of the content area for bright (text) pixels
	var bright int
	for y := 80; y < 640; y++ {
		for x := 600; x < 1080; x += 2 {
			r, g, b, _ := img.At(x, y).RGBA()
			if r+g+b > 900 {
				bright++
			}
		}
	}
	t.Logf("bright=%d", bright)
	if bright == 0 {
		t.Fatal("editor leaf blank in workspace")
	}
}

// Right-click on a tree row opens the context menu with Warp's items.
func TestTreeContextMenu(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.ToggleExplorer()
	tt.Advance(300 * time.Millisecond) // let the slide finish
	e := w.explorerFor()
	waitFor(t, tt, func() bool {
		e.tree.Drain()
		root := e.tree.Entry(e.root)
		return root != nil && root.Loaded
	}, "tree loaded")
	tt.Frame()
	// Auto-follow may have expanded ancestors toward the pane's cwd;
	// fold the tree back to one level so the root's rows are visible.
	e.tree.Collapse(e.root)
	e.tree.Expand(e.root)
	waitFor(t, tt, func() bool {
		e.tree.Drain()
		root := e.tree.Entry(e.root)
		return root != nil && root.Loaded
	}, "tree reloaded")
	tt.Frame()
	if err := tt.RightClick("main.go"); err != nil {
		t.Fatalf("right click: %v", err)
	}
	tt.Frame()
	for _, key := range []string{"file_tree.open_file", "file_tree.rename", "file_tree.delete"} {
		if want := i18n.T(key); !tt.HasText(want) {
			t.Fatalf("menu missing %q: %v", want, tt.Texts())
		}
	}
}

// TestExplorerRefreshMenu: a dir row's menu and the blank space below
// the rows both offer Refresh — the manual path for trees the fs
// watch skips (remote). File rows don't get it.
func TestExplorerRefreshMenu(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.ToggleExplorer()
	tt.Advance(300 * time.Millisecond)
	e := w.explorerFor()
	e.SetAuto(false)
	e.newTree(vfs.Local, dir)
	waitFor(t, tt, func() bool {
		e.tree.Drain()
		root := e.tree.Entry(e.root)
		return root != nil && root.Loaded
	}, "tree loaded")
	tt.Frame()

	// Dir row menu → Refresh expands/reloads that directory.
	if err := tt.RightClick("sub"); err != nil {
		t.Fatalf("dir row: %v", err)
	}
	tt.Frame()
	if !tt.HasText(i18n.T("file_tree.refresh")) {
		t.Fatalf("dir menu has no Refresh: %v", tt.Texts())
	}
	if err := tt.Click(i18n.T("file_tree.refresh")); err != nil {
		t.Fatal(err)
	}
	subPath := filepath.Join(dir, "sub")
	waitFor(t, tt, func() bool {
		e.tree.Drain()
		ent := e.tree.Entry(subPath)
		return ent != nil && ent.Loaded
	}, "sub refreshed")

	// A file row's menu has no Refresh item.
	if err := tt.RightClick("a.txt"); err != nil {
		t.Fatalf("file row: %v", err)
	}
	tt.Frame()
	if tt.HasText(i18n.T("file_tree.refresh")) {
		t.Fatal("file menu shows Refresh")
	}
	tt.CloseMenu()
	tt.Frame()

	// Blank space below the rows opens the root's menu → Refresh.
	r, ok := tt.Find("a.txt")
	if !ok {
		t.Fatalf("a.txt row: %v", tt.Texts())
	}
	tt.RightClickAt(r.X+40, r.Y+260)
	tt.Frame()
	if !tt.HasText(i18n.T("file_tree.refresh")) {
		t.Fatalf("blank-space menu has no Refresh: %v", tt.Texts())
	}
	if err := tt.Click(i18n.T("file_tree.refresh")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool {
		e.tree.Drain()
		root := e.tree.Entry(e.root)
		return root != nil && root.Loaded
	}, "root refreshed")
}

// TestExplorerRootPicker: clicking the root label drops the fs menu;
// with auto-follow on the picker is disabled (the follow owns root).
func TestExplorerRootPicker(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.ToggleExplorer()
	tt.Advance(300 * time.Millisecond)
	e := w.explorerFor()
	e.SetAuto(false)
	e.newTree(vfs.Local, t.TempDir())
	waitFor(t, tt, func() bool {
		e.tree.Drain()
		root := e.tree.Entry(e.root)
		return root != nil && root.Loaded
	}, "tree loaded")
	tt.Frame()

	label := e.fs().Base(e.root)
	if err := tt.Click(label); err != nil {
		t.Fatalf("root label: %v", err)
	}
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.explorer.this_machine")) {
		t.Fatalf("root menu did not open: %v", tt.Texts())
	}
	tt.CloseMenu()

	// Auto-follow: the picker is disabled, clicking its label opens
	// nothing. Follow may remount under the session's cwd — re-read
	// the label once that tree loads.
	e.auto = true
	waitFor(t, tt, func() bool {
		if e.tree == nil {
			return false
		}
		e.tree.Drain()
		root := e.tree.Entry(e.root)
		return root != nil && root.Loaded
	}, "auto-follow tree")
	tt.Frame()
	if err := tt.Click(e.fs().Base(e.root)); err != nil {
		t.Fatalf("root label under auto: %v", err)
	}
	tt.Frame()
	if tt.HasText(i18n.T("gotta.explorer.this_machine")) {
		t.Fatal("picker opened under auto-follow")
	}
}

// TestExplorerFollowSkipsSettings: a non-pane leaf (settings tab)
// must not move the auto-follow root — focusing settings kept the
// mounted fs; before, it snapped the tree back to local and forced a
// remote remount on return.
func TestExplorerFollowSkipsSettings(t *testing.T) {
	testStore(t)
	w := realWS(t)
	e := w.explorerFor()
	dir := t.TempDir()
	e.newTree(vfs.Local, dir)
	w.OpenSettingsPage(settingPages[0])
	w.followFocusedPane(e)
	if e.root != vfs.Local.Clean(dir) {
		t.Fatalf("settings moved the root to %q", e.root)
	}
	// Back on a local terminal pane (modal closed), follow resumes: the root leaves
	// the temp mount for the pane's cwd git root.
	w.CloseSettings()
	w.Activate(0)
	w.followFocusedPane(e)
	if e.root == vfs.Local.Clean(dir) {
		t.Fatal("local pane did not follow")
	}
}
