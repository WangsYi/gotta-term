package theme

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

func relLuminance(c ui.Color) float64 {
	chanLum := func(v uint8) float64 {
		s := float64(v) / 255.0
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*chanLum(c.R) + 0.7152*chanLum(c.G) + 0.0722*chanLum(c.B)
}

func contrastRatio(a, b ui.Color) float64 {
	la, lb := relLuminance(a), relLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func TestSemanticPaletteContrast(t *testing.T) {
	themes := []struct {
		name string
		th   *Theme
	}{
		{"Dark", Dark},
		{"Light", Light},
	}
	for _, pk := range Packs() {
		if pk.ID == "sunbeam" {
			continue
		}
		themes = append(themes,
			struct {
				name string
				th   *Theme
			}{pk.Dark.Name, pk.Dark.Resolve()},
			struct {
				name string
				th   *Theme
			}{pk.Light.Name, pk.Light.Resolve()},
		)
	}
	for _, tc := range themes {
		t.Run(tc.name, func(t *testing.T) {
			u := tc.th.UI()
			nonZero := []struct {
				name string
				col  ui.Color
			}{
				{"StatusWorking", StatusWorking(u)},
				{"StatusBlocked", StatusBlocked(u)},
				{"StatusDone", StatusDone(u)},
				{"StatusError", StatusError(u)},
				{"StatusIdle", StatusIdle(u)},
				{"BadgeTeal", BadgeTeal(u)},
				{"BadgeTealText", BadgeTealText(u)},
				{"DiffAddBg", DiffAddBg(u)},
				{"DiffAddFg", DiffAddFg(u)},
				{"DiffDelBg", DiffDelBg(u)},
				{"DiffDelFg", DiffDelFg(u)},
				{"RiskDestructiveBg", RiskDestructiveBg(u)},
				{"RiskDestructiveFg", RiskDestructiveFg(u)},
				{"RiskCautionBg", RiskCautionBg(u)},
				{"RiskCautionFg", RiskCautionFg(u)},
				{"DiagramBg", DiagramBg(u)},
				{"DiagramBorder", DiagramBorder(u)},
				{"DiagramNodeBg", DiagramNodeBg(u)},
				{"DiagramNodeBorder", DiagramNodeBorder(u)},
				{"DiagramText", DiagramText(u)},
				{"DiagramSubtext", DiagramSubtext(u)},
				{"DiagramLine", DiagramLine(u)},
				{"GitAdded", GitAdded(u)},
				{"GitModified", GitModified(u)},
				{"GitDeleted", GitDeleted(u)},
				{"GitRenamed", GitRenamed(u)},
				{"GitUntracked", GitUntracked(u)},
				{"HostBadgeBg", HostBadgeBg(u)},
				{"HostBadgeFg", HostBadgeFg(u)},
				{"SyntaxKeyword", SyntaxKeyword(u)},
				{"SyntaxString", SyntaxString(u)},
				{"SyntaxComment", SyntaxComment(u)},
				{"SyntaxNumber", SyntaxNumber(u)},
				{"SyntaxType", SyntaxType(u)},
				{"SyntaxFunc", SyntaxFunc(u)},
			}
			for _, item := range nonZero {
				if item.col.A == 0 {
					t.Errorf("%s: transparent/zero color %+v", item.name, item.col)
				}
			}

			// Text/foreground pairs must meet WCAG AA (4.5:1).
			pairs := []struct {
				name   string
				fg, bg ui.Color
				minCR  float64
			}{
				{"StatusWorking on bg", StatusWorking(u), u.Background, 4.5},
				{"StatusBlocked on bg", StatusBlocked(u), u.Background, 4.5},
				{"StatusDone on bg", StatusDone(u), u.Background, 4.5},
				{"StatusError on bg", StatusError(u), u.Background, 4.5},
				{"StatusIdle on bg", StatusIdle(u), u.Background, 4.5},
				{"BadgeTeal on bg", BadgeTeal(u), u.Background, 4.5},
				{"BadgeTealText on BadgeTeal", BadgeTealText(u), BadgeTeal(u), 4.5},
				{"DiffAddFg on DiffAddBg", DiffAddFg(u), DiffAddBg(u), 4.5},
				{"DiffDelFg on DiffDelBg", DiffDelFg(u), DiffDelBg(u), 4.5},
				{"RiskDestructiveFg on RiskDestructiveBg", RiskDestructiveFg(u), RiskDestructiveBg(u), 4.5},
				{"RiskCautionFg on RiskCautionBg", RiskCautionFg(u), RiskCautionBg(u), 4.5},
				{"DiagramText on DiagramNodeBg", DiagramText(u), DiagramNodeBg(u), 4.5},
				{"DiagramSubtext on DiagramNodeBg", DiagramSubtext(u), DiagramNodeBg(u), 4.5},
				{"DiagramLine on DiagramBg", DiagramLine(u), DiagramBg(u), 3.0},
				{"GitAdded on bg", GitAdded(u), u.Background, 4.5},
				{"GitModified on bg", GitModified(u), u.Background, 4.5},
				{"GitDeleted on bg", GitDeleted(u), u.Background, 4.5},
				{"GitRenamed on bg", GitRenamed(u), u.Background, 4.5},
				{"GitUntracked on bg", GitUntracked(u), u.Background, 4.5},
				{"HostBadgeFg on HostBadgeBg", HostBadgeFg(u), HostBadgeBg(u), 4.5},
				{"SyntaxKeyword on bg", SyntaxKeyword(u), u.Background, 4.5},
				{"SyntaxString on bg", SyntaxString(u), u.Background, 4.5},
				{"SyntaxComment on bg", SyntaxComment(u), u.Background, 4.5},
				{"SyntaxNumber on bg", SyntaxNumber(u), u.Background, 4.5},
				{"SyntaxType on bg", SyntaxType(u), u.Background, 4.5},
				{"SyntaxFunc on bg", SyntaxFunc(u), u.Background, 4.5},
				{"Accent on bg", u.Accent, u.Background, 4.5},
				{"AccentText on Accent", u.AccentText, u.Accent, 4.5},
			}
			for _, p := range pairs {
				cr := contrastRatio(p.fg, p.bg)
				if cr < p.minCR {
					t.Errorf("%s: contrast %.2f < %.2f (fg=%s bg=%s)",
						p.name, cr, p.minCR, HexOf(p.fg), HexOf(p.bg))
				}
			}

			// Verify subtle surface separation for diagram and diff backgrounds.
			if DiagramBorder(u) == DiagramBg(u) {
				t.Errorf("DiagramBorder matches DiagramBg (%s)", HexOf(DiagramBg(u)))
			}
			if DiagramNodeBorder(u) == DiagramNodeBg(u) {
				t.Errorf("DiagramNodeBorder matches DiagramNodeBg (%s)", HexOf(DiagramNodeBg(u)))
			}
		})
	}
	// Ensure nil theme never panics and returns opaque dark defaults.
	if BadgeTeal(nil).A == 0 || BadgeTealText(nil).A == 0 || StatusIdle(nil).A == 0 {
		t.Fatal("nil theme returned transparent color")
	}
}

// TestBuiltinValues checks built-in theme definitions and resolution.
func TestBuiltinValues(t *testing.T) {
	d := Find("Dracula")
	if d == nil {
		t.Fatal("Dracula missing")
	}
	if d.Background.From != ui.Hex("#282A36") || d.Foreground != ui.Hex("#F8F8F2") {
		t.Fatalf("dracula colors off")
	}
	if d.Normal[1] != ui.Hex("#FF5555") || d.Bright[0] != ui.Hex("#555555") {
		t.Fatalf("dracula ansi off")
	}
	dk := Find("Dark")
	if dk == nil || !dk.DarkDetails || dk.Background.From != ui.Hex("#110F0D") || dk.Accent.From != ui.Hex("#FFCC00") {
		t.Fatalf("sunbeam dark theme off: %+v", dk)
	}
	if dk.Resolve().UI().AccentText != ui.Hex("#14110F") {
		t.Fatalf("sunbeam dark AccentText = %s, want #14110f", HexOf(dk.Resolve().UI().AccentText))
	}
	l := Find("Light")
	if l == nil || l.DarkDetails || l.Background.From != ui.Hex("#FAF8F5") || l.Accent.From != ui.Hex("#8A6700") {
		t.Fatalf("sunbeam light theme off: %+v", l)
	}
	if l.Resolve().UI().AccentText != ui.Hex("#FFFFFF") {
		t.Fatalf("sunbeam light AccentText = %s, want #ffffff", HexOf(l.Resolve().UI().AccentText))
	}
	cw := Find("Cyber Wave")
	if cw == nil || !cw.Background.IsGradient || cw.Background.Horizontal {
		t.Fatalf("cyber wave gradient off")
	}
	if cw.Background.To != ui.Hex("#000000") {
		t.Fatalf("cyber wave bottom off")
	}
	ph := Find("Phenomenon")
	if ph == nil || !ph.Background.IsGradient || ph.Image != "" {
		t.Fatalf("phenomenon gradient off: %+v", ph)
	}
	if ph.Resolve().Image != nil {
		t.Fatalf("phenomenon unexpectedly resolved a bundled image")
	}
	for _, b := range Builtins {
		if b.Image != "" {
			t.Fatalf("built-in theme %q still references image asset %q", b.Name, b.Image)
		}
	}
}

func TestThemePacksComplete(t *testing.T) {
	packs := Packs()
	if len(packs) != 8 {
		t.Fatalf("len(Packs()) = %d, want 8", len(packs))
	}
	seen := map[string]bool{}
	for _, pk := range packs {
		if pk.ID == "" || pk.Label == "" || pk.Dark == nil || pk.Light == nil {
			t.Fatalf("incomplete pack: %+v", pk)
		}
		if seen[pk.ID] {
			t.Fatalf("duplicate pack id %q", pk.ID)
		}
		seen[pk.ID] = true
		if !pk.Dark.DarkDetails || pk.Light.DarkDetails {
			t.Fatalf("pack %q polarity mismatch: dark=%v light=%v", pk.ID, pk.Dark.DarkDetails, pk.Light.DarkDetails)
		}
		got, ok := PackForTheme(pk.Dark.Name)
		if !ok || got.ID != pk.ID {
			t.Fatalf("PackForTheme(%q) = %+v, %v", pk.Dark.Name, got, ok)
		}
		got, ok = PackForTheme(pk.Light.Name)
		if !ok || got.ID != pk.ID {
			t.Fatalf("PackForTheme(%q) = %+v, %v", pk.Light.Name, got, ok)
		}
	}
}

func TestParseYAML(t *testing.T) {
	w, err := ParseYAML([]byte(`---
background: "#20a5ba"
accent: "#20a5ba"
foreground: "#20a5ba"
details: darker
terminal_colors:
  normal:
    black: "#616161"
    red: "#ff8272"
  bright:
    black: "#8e8e8e"
name: test_theme
`))
	if err != nil {
		t.Fatal(err)
	}
	if w.Name != "test_theme" || !w.DarkDetails {
		t.Fatalf("%+v", w)
	}
	if w.Background.From != ui.Hex("#20a5ba") || w.Foreground != ui.Hex("#20a5ba") {
		t.Fatalf("colors: %+v", w)
	}
	if w.Normal[1] != ui.Hex("#ff8272") || w.Bright[0] != ui.Hex("#8e8e8e") {
		t.Fatalf("ansi: %+v", w)
	}
}
