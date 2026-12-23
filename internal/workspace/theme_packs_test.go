package workspace

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/settings"
	"gotta/internal/theme"
)

func TestThemePackPickerSwitching(t *testing.T) {
	testStore(t)
	settings.Current().Set(func(v *settings.Values) {
		v.Theme = "Dark"
		v.SelectedDarkTheme = "Dark"
		v.SelectedLightTheme = "Light"
		v.SyncWithOS = false
	})
	w := newWS(t)
	defer w.CloseSources()
	w.OpenSettingsPage("appearance")

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	tt.Advance(350 * time.Millisecond)
	tt.Frame()

	for _, pk := range theme.Packs() {
		if !tt.HasText(pk.Label) {
			t.Fatalf("Settings Appearance missing theme pack %q: %v", pk.Label, tt.Texts())
		}
	}

	// Switch to Fluent 2 while in dark mode.
	if err := tt.Click("Fluent 2"); err != nil {
		t.Fatalf("click Fluent 2 pack failed: %v", err)
	}
	tt.Frame()
	v := settings.Current().Values()
	if v.Theme != "Fluent 2 Dark" || v.SelectedDarkTheme != "Fluent 2 Dark" || v.SelectedLightTheme != "Fluent 2 Light" {
		t.Fatalf("unexpected settings after Fluent 2 click: %+v", v)
	}
	th := w.CurrentTheme()
	if th.Background != ui.Hex("#202020") || th.UI().Radius != 4 {
		t.Fatalf("unexpected Fluent 2 Dark theme: bg=%s radius=%v", theme.HexOf(th.Background), th.UI().Radius)
	}
	if st := theme.CurrentStyle(); st.Pack != "fluent" || st.Switch != theme.SwitchFluent || st.Tab != theme.TabUnderline || st.Segment != theme.SegmentLine {
		t.Fatalf("unexpected Fluent 2 control style: %+v", st)
	}

	// Switch to Material 3 -> borderless tonal cards + oversized pill switch + tonal pill tabs.
	if err := tt.Click("Material 3"); err != nil {
		t.Fatalf("click Material 3 pack failed: %v", err)
	}
	tt.Frame()
	if st := theme.CurrentStyle(); st.Pack != "md3" || st.CardBorderWidth != 0 || st.Switch != theme.SwitchMD3 || st.Tab != theme.TabTonalPill {
		t.Fatalf("unexpected Material 3 control style: %+v", st)
	}

	// Switch to Frostyard -> sharp rectangular box switch + left rail tabs.
	if err := tt.Click("Frostyard"); err != nil {
		t.Fatalf("click Frostyard pack failed: %v", err)
	}
	tt.Frame()
	if st := theme.CurrentStyle(); st.Pack != "frostyard" || st.Switch != theme.SwitchBox || st.Tab != theme.TabRail || st.Segment != theme.SegmentBox {
		t.Fatalf("unexpected Frostyard control style: %+v", st)
	}

	// Switch back to Fluent 2 for the remaining polarity checks.
	if err := tt.Click("Fluent 2"); err != nil {
		t.Fatalf("click Fluent 2 pack failed: %v", err)
	}
	tt.Frame()

	// Flip mode toggle to Light -> switches to Fluent 2 Light.
	if err := tt.Click(i18n.T("gotta.theme.light")); err != nil {
		t.Fatalf("click Light mode failed: %v", err)
	}
	tt.Frame()
	v = settings.Current().Values()
	if v.Theme != "Fluent 2 Light" || v.SyncWithOS {
		t.Fatalf("unexpected settings after Light mode click: %+v", v)
	}
	if w.CurrentTheme().Background != ui.Hex("#F3F3F3") {
		t.Fatalf("unexpected Fluent 2 Light bg: %s", theme.HexOf(w.CurrentTheme().Background))
	}

	// Pick Nuxt UI while in light mode -> switches to Nuxt Light.
	if err := tt.Click("Nuxt UI"); err != nil {
		t.Fatalf("click Nuxt UI pack failed: %v", err)
	}
	tt.Frame()
	v = settings.Current().Values()
	if v.Theme != "Nuxt Light" || v.SelectedDarkTheme != "Nuxt Dark" || v.SelectedLightTheme != "Nuxt Light" {
		t.Fatalf("unexpected settings after Nuxt UI click: %+v", v)
	}
	if w.CurrentTheme().Accent != ui.Hex("#007A55") {
		t.Fatalf("unexpected Nuxt Light accent: %s", theme.HexOf(w.CurrentTheme().Accent))
	}

	// Pick System mode -> enables SyncWithOS.
	if err := tt.Click(i18n.T("gotta.theme.mode_system")); err != nil {
		t.Fatalf("click System mode failed: %v", err)
	}
	tt.Frame()
	if !settings.Current().Values().SyncWithOS {
		t.Fatal("expected SyncWithOS = true after clicking System mode")
	}

	// Expand Classic & custom disclosure -> shows Dracula.
	if err := tt.Click(i18n.T("gotta.theme.more")); err != nil {
		t.Fatalf("click Classic & custom disclosure failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Dracula") {
		t.Fatalf("expected Dracula after expanding classic themes: %v", tt.Texts())
	}
}
