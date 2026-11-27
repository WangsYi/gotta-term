package theme

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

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
	l := Find("Light")
	if l == nil || l.DarkDetails || l.Background.From != ui.Hex("#ffffff") {
		t.Fatalf("light theme off")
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
