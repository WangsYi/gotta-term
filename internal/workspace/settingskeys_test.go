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
		if !tt.HasText(i18n.T("gotta.keybindings.group."+g)) {
			t.Fatalf("missing group %q: %v", g, tt.Texts())
		}
	}
	if !tt.HasText(i18n.T("gotta.editor.save")) || !tt.HasText(i18n.T("common.copy")) {
		t.Fatalf("editor/terminal rows missing: %v", tt.Texts())
	}
}
