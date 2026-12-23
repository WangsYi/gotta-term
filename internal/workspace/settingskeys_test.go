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

	// Classic & custom themes are folded by default since v0.2.2; expand first.
	if err := tt.Click(i18n.T("gotta.theme.more")); err != nil {
		t.Fatalf("expand Classic & custom themes failed: %v", err)
	}
	tt.Frame()

	b, ok := tt.Find("Adeberry")
	if !ok {
		t.Fatalf("21st theme Adeberry missing: %v", tt.Texts())
	}
	if b.W < 40 {
		t.Fatalf("Adeberry label squeezed to width %.1f (sliver regression)", b.W)
	}
}

func TestSettingsRefactorPagesAndBufferSync(t *testing.T) {
	testStore(t)
	w := newWS(t)

	// Legacy "Features" resolves to "Agents".
	if got := canonicalSettingPage("Features"); got != "Agents" {
		t.Fatalf("canonicalSettingPage(Features) = %q, want Agents", got)
	}
	if len(settingPages) != 9 {
		t.Fatalf("settingPages = %v, want 9 pages", settingPages)
	}

	// All 9 pages render cleanly without panic.
	w.OpenSettingsPage("Appearance")
	sp := w.ActiveSettingsPane()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 2000)
	for _, pg := range settingPages {
		sp.Page = pg
		tt.Frame()
		if !tt.HasText(pageLabel(pg)) {
			t.Fatalf("page %q missing heading %q", pg, pageLabel(pg))
		}
	}

	// Buffer sync picks up external settings mutations cleanly.
	settings.Current().Set(func(v *settings.Values) {
		v.FontSize = 18
		v.UpdateMirror = "https://mirror.example"
		v.DefaultAgent = "codex"
	})
	sp.Page = "Appearance"
	tt.Frame()
	if sp.fontBuf != 18 || sp.mirrorBuf != "https://mirror.example" {
		t.Fatalf("buffers not synced: fontBuf=%v mirrorBuf=%q", sp.fontBuf, sp.mirrorBuf)
	}

	// Terminal page no longer duplicates update controls; About owns them.
	sp.Page = "Terminal"
	tt.Frame()
	if tt.HasText(i18n.T("gotta.update.auto_check")) {
		t.Fatal("Terminal page must not duplicate AutoCheckUpdates control")
	}
	sp.Page = "About"
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.update.auto_check")) {
		t.Fatal("About page missing AutoCheckUpdates control")
	}

	// Expanded keyName coverage.
	for k, want := range map[ui.Key]string{
		ui.KeySpace:     "Space",
		ui.KeyBackspace: "Backspace",
		ui.KeyDelete:    "Delete",
		ui.KeyHome:      "Home",
		ui.KeyEnd:       "End",
		ui.KeyF5:        "F5",
		ui.KeySlash:     "/",
		ui.KeySemicolon: ";",
		ui.KeyQuote:     "'",
		ui.KeyBackslash: `\`,
		ui.KeyBackquote: "`",
	} {
		if got := keyName(k); got != want {
			t.Fatalf("keyName(%v) = %q, want %q", k, got, want)
		}
	}

	// Scroll modal down and verify Display language select opens on click.
	sp.Page = "Appearance"
	tt.Frame()
	tt.Scroll(750, 1000, 0, 1800)
	tt.Frame()
	langLbl, ok := tt.Find(i18n.T("settings.appearance.language.display"))
	if !ok {
		t.Fatal("missing Display language label")
	}
	tt.ClickAt(langLbl.X+langLbl.W+60, langLbl.Y+langLbl.H/2)
	tt.Frame()
	if !tt.HasText("简体中文") {
		t.Fatalf("expected Display language popover to show 简体中文: %v", tt.Texts())
	}
}
