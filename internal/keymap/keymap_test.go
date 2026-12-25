package keymap

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestChord(t *testing.T) {
	for _, c := range []struct {
		s    string
		mods ui.Modifiers
		key  ui.Key
	}{
		{"Ctrl+Shift+T", ui.Ctrl | ui.Shift, ui.KeyT},
		{"Ctrl+PageDown", ui.Ctrl, ui.KeyPageDown},
		{"Ctrl+Shift+PageUp", ui.Ctrl | ui.Shift, ui.KeyPageUp},
		{"Ctrl+Alt+Left", ui.Ctrl | ui.Alt, ui.KeyLeft},
		{"Ctrl+Shift+]", ui.Ctrl | ui.Shift, ui.KeyBracketRight},
		{"Ctrl+9", ui.Ctrl, ui.Key9},
	} {
		m, k, err := Chord(c.s)
		if err != nil || m != c.mods || k != c.key {
			t.Fatalf("%q: %v %v %v", c.s, m, k, err)
		}
	}
	if _, _, err := Chord("Ctrl+Nope"); err == nil {
		t.Fatal("unknown key accepted")
	}
	// Every default with a chord parses.
	seen := map[string]string{}
	for _, b := range Defaults {
		if b.Win == "" {
			continue
		}
		if _, _, err := Chord(b.Win); err != nil {
			t.Fatalf("%s %q: %v", b.Action, b.Win, err)
		}
		// Two actions on one chord would fight over the key: only one
		// would ever fire, and the settings page would show both.
		if prev, ok := seen[b.Win]; ok {
			t.Fatalf("%s and %s both claim %s", prev, b.Action, b.Win)
		}
		seen[b.Win] = b.Action
	}
}

func TestRexParityBindingsPresent(t *testing.T) {
	want := map[string]string{
		"terminal:find":           "Ctrl+Shift+F",
		"terminal:copy-mode":      "Ctrl+Shift+M",
		"agent:next-attention":    "Alt+A",
		"workspace:overview":      "Alt+O",
		"workspace:activity-mode": "Ctrl+.",
		"tab:toggle-unread":       "Alt+U",
		"pane:go-to":              "Ctrl+P",
	}
	found := map[string]string{}
	for _, b := range Defaults {
		if _, ok := want[b.Action]; ok {
			found[b.Action] = b.Win
		}
	}
	for action, chord := range want {
		got, ok := found[action]
		if !ok {
			t.Fatalf("missing default binding %q", action)
		}
		if got != chord {
			t.Fatalf("binding %q chord = %q, want %q", action, got, chord)
		}
		if _, _, err := Chord(got); err != nil {
			t.Fatalf("binding %q chord %q failed to parse: %v", action, got, err)
		}
	}
}
