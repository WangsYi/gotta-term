package workspace

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/session"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

func newWSView(t *testing.T) (*Workspace, *ui.Tester) {
	factory, _ := fakeFactory()
	w := &Workspace{NewPane: factory, Active: -1}
	if err := w.AddTab("d:\\one"); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	return w, tt
}

func waitFor(t *testing.T, tt *ui.Tester, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if cond() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	tt.Frame()
	if !cond() {
		t.Fatalf("timed out waiting for %s", what)
	}
}

func TestTabBarView(t *testing.T) {
	w, tt := newWSView(t)
	waitFor(t, tt, func() bool { return tt.HasText("one") }, "tab title")
	w.Run("tab:new")
	waitFor(t, tt, func() bool { return len(w.Tabs) == 2 }, "second tab")
	// Rename and color take effect in the bar.
	tb := w.ActiveTab()
	tb.Rename = "builds"
	tb.Color = "green"
	tt.Frame()
	if !tt.HasText("builds") {
		t.Fatalf("renamed tab missing: %v", tt.Texts())
	}
	w.Run("tab:rename")
	if !tb.editing {
		t.Fatal("rename edit not started")
	}
}

type focusableFakePane struct {
	fakePane
	focused bool
}

func (p *focusableFakePane) SetDim(bool)     {}
func (p *focusableFakePane) SetFocused(f bool) { p.focused = f }
func (p *focusableFakePane) View(c *ui.Context) ui.Element {
	box := ui.Box(c).Fill().Focusable()
	if p.focused {
		box.Focus()
	}
	return box.Children(func() { ui.Text(c, p.title) })
}

func TestTabRenameInlineEditSubmitCancelAndBlur(t *testing.T) {
	testStore(t)
	w := &Workspace{
		NewPane: func(sh, dir string) (PaneContent, error) {
			return &focusableFakePane{fakePane: fakePane{title: dir, cwd: dir}}, nil
		},
		Active: -1,
	}
	if err := w.AddTab(`d:\alpha`); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	waitFor(t, tt, func() bool { return tt.HasText("alpha") }, "tab title")

	// 1. Entering rename preserves the visible title and keeps focus in TextInput
	// instead of letting the terminal pane steal focus back on View.
	tb := w.ActiveTab()
	w.editTabName(tb)
	if !tb.editing || tb.editBuf != "alpha" {
		t.Fatalf("edit start: editing=%v buf=%q", tb.editing, tb.editBuf)
	}
	tt.Frame()
	if !tb.editing {
		t.Fatal("inline edit exited immediately on first frame")
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("custom")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if tb.editing || tb.Rename != "custom" || !tb.named || !tt.HasText("custom") {
		t.Fatalf("after submit: editing=%v rename=%q named=%v texts=%v", tb.editing, tb.Rename, tb.named, tt.Texts())
	}

	// 2. Escape cancels edits without overwriting existing tab name.
	w.editTabName(tb)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("ignored")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tb.editing || tb.Rename != "custom" {
		t.Fatalf("after escape: editing=%v rename=%q", tb.editing, tb.Rename)
	}

	// 3. Clicking outside exits edit mode and leaves an untouched dynamic title dynamic.
	if err := w.AddTab(`d:\beta`); err != nil {
		t.Fatal(err)
	}
	tb2 := w.ActiveTab()
	tt.Frame()
	w.editTabName(tb2)
	tt.Frame()
	tt.ClickAt(600, 400)
	tt.Frame()
	if tb2.editing || tb2.Rename != "" || tb2.named || !tt.HasText("beta") {
		t.Fatalf("after blur unchanged: editing=%v rename=%q named=%v", tb2.editing, tb2.Rename, tb2.named)
	}

	// 4. Editing text and clicking elsewhere commits the edited tab name.
	w.editTabName(tb2)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("gamma")
	tt.ClickAt(600, 400)
	tt.Frame()
	if tb2.editing || tb2.Rename != "gamma" || !tb2.named || !tt.HasText("gamma") {
		t.Fatalf("after blur edited: editing=%v rename=%q named=%v", tb2.editing, tb2.Rename, tb2.named)
	}
}

func TestSplitViewAndFocus(t *testing.T) {
	w, tt := newWSView(t)
	waitFor(t, tt, func() bool { return tt.HasText("d:\\one") }, "pane")
	w.Run("pane:split-right")
	waitFor(t, tt, func() bool { return w.ActiveTab().LeafCount() == 2 }, "split")
	w.Run("pane:split-down")
	waitFor(t, tt, func() bool { return w.ActiveTab().LeafCount() == 3 }, "split down")
	tt.Frame()
	// Focus navigation by keyboard action.
	w.Run("pane:focus-left")
	if w.ActiveTab().Focused != w.ActiveTab().Leaves()[0] {
		t.Fatal("focus-left")
	}
	w.Run("pane:focus-right")
	leaves := w.ActiveTab().Leaves()
	if w.ActiveTab().Focused != leaves[1] && w.ActiveTab().Focused != leaves[2] {
		t.Fatal("focus-right")
	}
	w.Run("pane:maximize")
	if !w.ActiveTab().Maxed {
		t.Fatal("maximize")
	}
	w.Run("pane:maximize")
	if w.ActiveTab().Maxed {
		t.Fatal("unmaximize")
	}
	// Click focuses: pointer down on the unfocused leaf's bounds.
	tb := w.ActiveTab()
	target := tb.Leaves()[0]
	tb.FocusPane(w, tb.Leaves()[1])
	tt.Frame()
	r := tb.bounds[target]
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if tb.Focused != target {
		t.Fatal("click did not focus pane")
	}
}

func TestExitClosesInView(t *testing.T) {
	w, tt := newWSView(t)
	waitFor(t, tt, func() bool { return tt.HasText("d:\\one") }, "pane")
	tab := w.ActiveTab()
	_ = tab.Split(w, DirH, true)
	right := tab.Focused.Leaf.(*fakePane)
	right.exit()
	w.drainWork()
	waitFor(t, tt, func() bool { return tab.LeafCount() == 1 }, "pane close")
	if len(w.Tabs) != 1 {
		t.Fatal("tab should remain")
	}
	gone := false
	w.OnLastTabClosed = func() { gone = true }
	tab.Leaves()[0].Leaf.(*fakePane).exit()
	w.drainWork()
	tt.Frame()
	if !gone {
		t.Fatal("window close not fired")
	}
}

// A split inherits the focused pane's shell and working directory: the
// second factory call must get the session's shellID, not the default.
func TestSplitInheritsShell(t *testing.T) {
	t.Setenv("GOTTA_SHELL", "powershell")
	var gotSh, gotDir string
	calls := 0
	w := &Workspace{Active: -1}
	w.NewPane = func(sh, dir string) (PaneContent, error) {
		calls++
		if calls == 2 {
			gotSh, gotDir = sh, dir
		}
		sess, err := session.NewAt(120, 32, sh, dir)
		if err != nil {
			return nil, err
		}
		return termview.NewOn(sess, theme.Dark)
	}
	if err := w.AddTabShell("powershell", ""); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, tb := range w.Tabs {
			for _, l := range tb.Leaves() {
				l.Leaf.Close()
			}
		}
	}()
	tb := w.ActiveTab()
	p := tb.Leaves()[0].Leaf.(*termview.Pane)
	deadline := time.Now().Add(20 * time.Second)
	for p.Sess.CWD() == "" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	if gotSh != "powershell" {
		t.Fatalf("split shell = %q, want the pane's shell powershell", gotSh)
	}
	if gotDir != p.Sess.CWD() {
		t.Fatalf("split dir = %q, want pane cwd %q", gotDir, p.Sess.CWD())
	}
}

// terminalFactory makes real powershell panes for the typing test.
func terminalFactory(t *testing.T) NewPaneFunc {
	t.Setenv("GOTTA_SHELL", "powershell")
	return func(sh, dir string) (PaneContent, error) {
		sess, err := session.NewAt(120, 32, sh, dir)
		if err != nil {
			return nil, err
		}
		return termview.NewOn(sess, theme.Dark)
	}
}

func TestFocusedPaneGetsKeys(t *testing.T) {
	w := &Workspace{NewPane: terminalFactory(t), Active: -1}
	if err := w.AddTab(""); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, tb := range w.Tabs {
			for _, l := range tb.Leaves() {
				l.Leaf.Close()
			}
		}
	}()
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	leaves := tb.Leaves()
	waitFor(t, tt, func() bool {
		p, ok := leaves[0].Leaf.(*termview.Pane)
		return ok && p.Sess.CWD() != ""
	}, "left pane prompt")
	waitFor(t, tt, func() bool {
		p, ok := leaves[1].Leaf.(*termview.Pane)
		return ok && p.Sess.CWD() != ""
	}, "right pane prompt")
	// Focus the left pane's editor directly: clicking the first
	// "Gotta input" label races the pane that ends up owning it.
	left := leaves[0].Leaf.(*termview.Pane)
	right := leaves[1].Leaf.(*termview.Pane)
	tb.FocusPane(w, leaves[0])
	left.Focus()
	tt.Frame()
	tt.Type("echo left-only")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, func() bool {
		for _, b := range left.Sess.Blocks() {
			if b.Command == "echo left-only" && !b.Running() {
				return true
			}
		}
		return false
	}, "left block done")
	for _, b := range right.Sess.Blocks() {
		if b.Command == "echo left-only" {
			t.Fatal("unfocused pane received the command")
		}
	}
}

func TestTopBarTabPositionsStayFixedAcrossTabSwitch(t *testing.T) {
	testStore(t)
	factory, _ := fakeFactory()
	w := &Workspace{NewPane: factory, Active: -1}
	defer w.CloseSources()
	for _, dir := range []string{`d:\alpha`, `d:\beta`, `d:\gamma`} {
		if err := w.AddTab(dir); err != nil {
			t.Fatal(err)
		}
	}
	openNewSessionTabForTest(w, "local", "")
	if len(w.Tabs) != 4 {
		t.Fatalf("tabs = %d, want 4", len(w.Tabs))
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)

	// Measure top-bar tab rects (with explorer collapsed so navProjects doesn't
	// overwrite tab.stripBounds) first on a terminal tab, then on NewSessionPane.
	w.explorerOpen = false
	w.Activate(2)
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	for _, tb := range w.Tabs {
		tb.stripBounds = ui.Rect{}
	}
	tt.Frame()

	before := make([]ui.Rect, len(w.Tabs))
	for i, tb := range w.Tabs {
		before[i] = tb.stripBounds
		if before[i].W <= 0 {
			t.Fatalf("tab %d before bounds invalid: %+v", i, before[i])
		}
	}

	w.Activate(3) // utility NewSessionPane tab
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	for _, tb := range w.Tabs {
		tb.stripBounds = ui.Rect{}
	}
	tt.Frame()

	for i, tb := range w.Tabs {
		after := tb.stripBounds
		if math.Abs(float64(after.X-before[i].X)) >= 0.5 || math.Abs(float64(after.W-before[i].W)) >= 0.5 {
			t.Fatalf("tab %d shifted when switching to utility tab: before=%+v after=%+v", i, before[i], after)
		}
	}
}
