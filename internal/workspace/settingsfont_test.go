package workspace

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/settings"
)

// The Appearance page's font picker offers what the machine has, not a
// fixed few: opening it lists the system's families next to the bundled
// one, and choosing one applies it as the terminal font.
func TestFontPickerListsSystemFonts(t *testing.T) {
	testStore(t)
	w := realWS(t)
	w.OpenSettingsPage("Appearance")
	// Tall enough that the Text section, at the page's bottom, is on
	// screen for the click.
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 1200)
	tt.Frame()
	<-fonts.Listed()
	tt.Frame()
	if got := settings.Current().Values().FontName; got != "" {
		t.Fatalf("opening settings unexpectedly wrote FontName=%q", got)
	}
	if _, ok := tt.Find("Terminal font"); !ok {
		t.Fatal("no Terminal font row")
	}
	// The field holds an editor, whose choice is no text node: click in
	// it, right of the label, then Down opens every choice.
	lab, _ := tt.Find("Terminal font")
	tt.ClickAt(lab.X+lab.W+60, lab.Y+lab.H/2)
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	choices := fonts.Choices()
	if len(choices) < 2 {
		t.Skip("no system fonts to list")
	}
	texts := tt.Texts()
	shown := 0
	for _, name := range choices[1:] {
		if slices.Contains(texts, name) {
			shown++
		}
	}
	if shown < 2 {
		t.Fatalf("picker shows %d system fonts, want several; choices %q", shown, choices[:min(len(choices), 6)])
	}
	// The first option is the first monospaced family: choosing it
	// applies it as the terminal font.
	want := choices[1]
	if err := tt.Click(want); err != nil {
		t.Fatalf("choose %q: %v", want, err)
	}
	tt.Frame()
	if got := settings.Current().Values().FontName; got != want {
		t.Fatalf("FontName=%q, want %q", got, want)
	}
}
