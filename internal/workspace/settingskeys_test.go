package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/keymap"
	"gotta/internal/settings"
)

// The keyboard page's Edit takes the next chord pressed and binds it:
// the capture layer must hold the focus, or key events never reach it.
func TestKeysPageCapturesChord(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.OpenSettingsPage("Keyboard shortcuts")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 900)
	tt.Frame()
	if err := tt.Click("Edit"); err != nil {
		t.Fatalf("edit: %v", err)
	}
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyJ)
	tt.Frame()

	ov := settings.Current().Values().KeyOverrides
	if len(ov) != 1 {
		t.Fatalf("overrides = %v, want the one chord captured", ov)
	}
	for action, chord := range ov {
		if action == "" || chord != "Ctrl+Shift+J" {
			t.Fatalf("captured %q for %q", chord, action)
		}
	}
}

// Escape gives up the capture without binding anything.
func TestKeysPageEscapeCancels(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.OpenSettingsPage("Keyboard shortcuts")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 900)
	tt.Frame()
	if err := tt.Click("Edit"); err != nil {
		t.Fatalf("edit: %v", err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if ov := settings.Current().Values().KeyOverrides; len(ov) != 0 {
		t.Fatalf("escape bound %v", ov)
	}
}

// The keys page sections by surface: the editor's keys, the terminal's
// and the tabs' each list under their own header, so an editor chord is
// never mistaken for a terminal one.
func TestKeysPageGroupsBySurface(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.OpenSettingsPage("Keyboard shortcuts")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 900)
	tt.Frame()
	for _, g := range keymap.Groups {
		if !tt.HasText(i18n.T("gotta.keybindings.group." + g)) {
			t.Fatalf("missing group %q: %v", g, tt.Texts())
		}
	}
	if !tt.HasText(i18n.T("gotta.editor.save")) || !tt.HasText(i18n.T("common.copy")) {
		t.Fatalf("editor/terminal rows missing: %v", tt.Texts())
	}
}

func TestSettingsNotificationsPageAndTabTitle(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.OpenSettingsPage("Notifications")
	sp := w.ActiveSettingsPane()
	if sp == nil {
		t.Fatal("expected active SettingsPane")
	}
	if got := sp.Title(); got != i18n.T("gotta.settings.tab_title") {
		t.Fatalf("Title() = %q, want %q", got, i18n.T("gotta.settings.tab_title"))
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 900)
	tt.Frame()
	for _, key := range []string{
		"gotta.settings.page_notifications",
		"gotta.settings.notify_enable",
		"gotta.settings.notify_approval",
		"gotta.settings.notify_done",
		"gotta.settings.notify_error",
		"gotta.settings.notify_sound",
	} {
		if !tt.HasText(i18n.T(key)) {
			t.Fatalf("Notifications page missing %q: %v", i18n.T(key), tt.Texts())
		}
	}
	if err := tt.Click(i18n.T("gotta.settings.notify_sound")); err != nil {
		t.Fatalf("click notify_sound: %v", err)
	}
	tt.Frame()
	if !settings.Current().Values().Notifications.Sound {
		t.Fatal("expected Notifications.Sound to toggle true")
	}
}

func TestSettingsKeysQueryIsPerInstance(t *testing.T) {
	testStore(t)
	w1 := newWS(t)
	w2 := newWS(t)
	s1 := NewSettingsPane(w1, "Keyboard shortcuts")
	s2 := NewSettingsPane(w2, "Keyboard shortcuts")
	s1.SetKeysQuery("split")
	if s2.KeysQuery() != "" {
		t.Fatalf("s2.KeysQuery() leaked from s1: %q", s2.KeysQuery())
	}
}

func TestSettingsThemeGridRendersAdeberryFullWidth(t *testing.T) {
	testStore(t)
	w := newWS(t)
	w.OpenSettingsPage("appearance") // lowercase must resolve case-insensitively
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 1100)
	tt.Frame()
	tt.Frame() // second frame after themesHnd layout measurement

	b, ok := tt.Find("Adeberry")
	if !ok {
		t.Fatalf("21st theme Adeberry missing: %v", tt.Texts())
	}
	if b.W < 40 {
		t.Fatalf("Adeberry label squeezed to width %.1f (sliver regression)", b.W)
	}
}
