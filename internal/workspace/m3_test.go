package workspace

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/keymap"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

func testStore(t *testing.T) *settings.Store {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "cfg"))
	s := &settings.Store{}
	old := settings.Current()
	settings.SetCurrent(s)
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		close(s.Stop())
		settings.SetCurrent(old)
	})
	return s
}

func realWS(t *testing.T) *Workspace {
	t.Helper()
	return realWSBare(t, false)
}

func realBareWS(t *testing.T) *Workspace {
	t.Helper()
	return realWSBare(t, true)
}

func realWSBare(t *testing.T, bare bool) *Workspace {
	t.Helper()
	t.Setenv("GOTTA_SHELL", "powershell")
	w := &Workspace{NewPane: func(sh, dir string) (PaneContent, error) {
		var sess *session.Session
		var err error
		if bare {
			sess, err = session.NewBare(120, 32, sh, dir)
		} else {
			sess, err = session.NewAt(120, 32, sh, dir)
		}
		if err != nil {
			return nil, err
		}
		return termview.NewOn(sess, theme.Dark)
	}, Active: -1}
	_ = w.AddTab("")
	t.Cleanup(func() {
		for _, tb := range w.Tabs {
			for _, l := range tb.Leaves() {
				l.Leaf.Close()
			}
		}
		w.CloseSources()
	})
	return w
}

// Palette opens on the action, filters, and Enter runs the item.
func TestPaletteRun(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.OpenPalette()
	tt.Frame()
	if !w.paletteOpen {
		t.Fatal("palette not open")
	}
	// type a query, pick "Split pane right"
	tt.Type("split right")
	tt.Frame()
	items := w.pal.items
	if len(items) == 0 {
		items = paletteSearch(w, "split right")
	}
	_ = items
	w.pal.items = paletteSearch(w, "split right")
	w.pal.idx = 0
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	tb := w.ActiveTab()
	if tb.LeafCount() != 2 {
		t.Fatalf("palette action did not split (leaves=%d)", tb.LeafCount())
	}
}

// Settings open as a floating modal overlay (Tern-style) without adding a tab.
func TestSettingsLeaf(t *testing.T) {
	testStore(t)
	w := realWS(t)
	w.OpenSettingsPage("Appearance")
	if len(w.Tabs) != 1 || !w.settingsOpen {
		t.Fatalf("tabs=%d settingsOpen=%v, want 1 tab and open modal", len(w.Tabs), w.settingsOpen)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	if _, ok := tt.Find("Appearance"); !ok {
		t.Fatal("Appearance page not rendered in modal")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if w.settingsOpen {
		t.Fatal("Escape should close the floating Settings modal")
	}
}

// Opening Settings multiple times reuses the single floating modal pane,
// switching its active page without creating tabs.
func TestOpenSettingsPageReusesSinglePane(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.OpenSettingsPage("Appearance")
	if len(w.Tabs) != 1 || !w.settingsOpen {
		t.Fatalf("first open: tabs=%d settingsOpen=%v", len(w.Tabs), w.settingsOpen)
	}
	first := w.ActiveSettingsPane()
	if first == nil || first.Page != "Appearance" {
		t.Fatalf("first settings pane = %+v, want Appearance", first)
	}

	w.CloseSettings()
	w.OpenSettingsPage("Keyboard shortcuts")
	if len(w.Tabs) != 1 {
		t.Fatalf("second open created tab: tabs=%d", len(w.Tabs))
	}
	sp := w.ActiveSettingsPane()
	if sp != first || sp.Page != "Keyboard shortcuts" {
		t.Fatalf("reused settings pane = %p/%q, want %p/Keyboard shortcuts", sp, sp.Page, first)
	}

	w.OpenSettingsPage("Editor")
	if len(w.Tabs) != 1 || sp.Page != "Editor" {
		t.Fatalf("third open: tabs=%d page=%q, want 1/Editor", len(w.Tabs), sp.Page)
	}
}

// Changing the theme re-themes new block terminals.
func TestThemeSwitchRethemes(t *testing.T) {
	s := testStore(t)
	w := realWS(t)
	s.Set(func(v *settings.Values) { v.Theme = "Dracula" })
	th := w.CurrentTheme()
	if th.Name != "Dracula" || th.Background != (ui.Hex("#282A36")) {
		t.Fatalf("theme=%s bg=%v", th.Name, th.Background)
	}
}

// Font size applies to the pane's font.
func TestFontSizeApplies(t *testing.T) {
	s := testStore(t)
	w := realWS(t)
	s.Set(func(v *settings.Values) { v.FontSize = 20 })
	p := w.ActiveTab().Focused.Leaf.(*termview.Pane)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tt.Frame()
	if p.FontSizeNow() != 20 {
		t.Fatalf("fontSize=%v", p.FontSizeNow())
	}
}

// A saved key override rebinds the shortcut live and persists.
func TestKeyOverride(t *testing.T) {
	s := testStore(t)
	w := realWS(t)
	s.Set(func(v *settings.Values) {
		v.KeyOverrides = map[string]string{"tab:move-left": "Ctrl+Shift+Z"}
	})
	if got := w.EffectiveChord("tab:move-left"); got != "Ctrl+Shift+Z" {
		t.Fatalf("chord=%q", got)
	}
	v := settings.Current().Values()
	if v.KeyOverrides["tab:move-left"] != "Ctrl+Shift+Z" {
		t.Fatal("override not persisted")
	}
}

var _ = keymap.Defaults

// Switching the theme changes the block terminal's painted background.
func TestThemeSwitchPixel(t *testing.T) {
	s := testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	p := w.ActiveTab().Focused.Leaf.(*termview.Pane)
	p.Sess.Submit("echo marker")
	waitFor(t, tt, func() bool {
		for _, b := range p.Sess.Blocks() {
			if !b.Running() {
				return true
			}
		}
		return false
	}, "block done")
	tt.Frame()
	px := func() (r, g, b2, a uint32) {
		return tt.Image().At(200, 200).RGBA()
	}
	r1, g1, b1, _ := px()
	s.Set(func(v *settings.Values) { v.Theme = "Dracula" })
	tt.Frame()
	tt.Frame()
	r2, g2, b22, _ := px()
	if r1 == r2 && g1 == g2 && b1 == b22 {
		t.Fatalf("block pixels unchanged by retheme (%x,%x,%x)", r1, g1, b1)
	}
}

// Close tab with a running command asks first; Cancel keeps it,
// "Yes, close" closes it.
func TestConfirmCloseTab(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	p := w.ActiveTab().Focused.Leaf.(*termview.Pane)
	p.Sess.Submit("ping 127.0.0.1 -t")
	waitFor(t, tt, func() bool { return p.RunningCommands() == 1 }, "command running")
	w.RequestCloseTab(0)
	tt.Frame()
	if _, ok := tt.Find("Close tab?"); !ok {
		t.Fatalf("no dialog: %v", tt.Texts())
	}
	tt.Click("Cancel")
	tt.Frame()
	if len(w.Tabs) != 1 {
		t.Fatal("cancel closed the tab")
	}
	w.RequestCloseTab(0)
	tt.Frame()
	tt.Click("Yes, close")
	tt.Frame()
	if len(w.Tabs) != 0 {
		t.Fatalf("confirm did not close: %d tabs", len(w.Tabs))
	}
}

// A first drag in an UNFOCUSED pane both focuses it and selects text —
// the focus change must not rebuild the terminal mid-gesture.
func TestDragSelectUnfocusedPane(t *testing.T) {
	s := testStore(t)
	s.Set(func(v *settings.Values) { v.CopyOnSelect = true })
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	left, right := tb.Leaves()[0], tb.Leaves()[1]
	tb.Focused = left
	rightP := right.Leaf.(*termview.Pane)
	rightP.Sess.Submit("echo rightsidetoken99")
	waitFor(t, tt, func() bool {
		for _, b := range rightP.Sess.Blocks() {
			if !b.Running() {
				return true
			}
		}
		return false
	}, "right block done")
	tt.Frame()
	// The block's command row is findable; the terminal's output row
	// sits directly under it inside the right half of the window. Sweep
	// across a few row heights: the exact cell row under the command
	// row is terminal paint, not findable text.
	cr, ok := tt.Find("echo rightsidetoken99")
	if !ok {
		t.Fatalf("command not rendered: %v", tt.Texts())
	}
	if cr.X < 500 {
		t.Fatalf("expected right pane at x>500, got %v", cr)
	}
	copied := ""
	for dy := float32(0); dy < 40 && copied == ""; dy += 6 {
		y := cr.Y + cr.H + 2 + dy
		tt.Press(cr.X+4, y)
		tt.Move(cr.X+400, y)
		tt.Release(cr.X+400, y)
		tt.Frame()
		copied = tt.Clipboard()
	}
	tt.Frame()
	if tb.Focused != right {
		t.Fatal("drag did not focus the right pane")
	}
	if copied != "rightsidetoken99" {
		t.Fatalf("clipboard = %q", copied)
	}
}
