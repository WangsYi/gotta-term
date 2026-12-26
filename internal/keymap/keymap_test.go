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

func TestFunctionKeysAndEditorProjectBindings(t *testing.T) {
	fkeys := []struct {
		chord string
		mods  ui.Modifiers
		key   ui.Key
	}{
		{"F1", 0, ui.KeyF1},
		{"F2", 0, ui.KeyF2},
		{"F3", 0, ui.KeyF3},
		{"F4", 0, ui.KeyF4},
		{"F5", 0, ui.KeyF5},
		{"F6", 0, ui.KeyF6},
		{"F7", 0, ui.KeyF7},
		{"F8", 0, ui.KeyF8},
		{"F9", 0, ui.KeyF9},
		{"F10", 0, ui.KeyF10},
		{"F11", 0, ui.KeyF11},
		{"F12", 0, ui.KeyF12},
		{"Shift+F12", ui.Shift, ui.KeyF12},
		{"Ctrl+F12", ui.Ctrl, ui.KeyF12},
		{"Shift+F8", ui.Shift, ui.KeyF8},
		{"Alt+Enter", ui.Alt, ui.KeyEnter},
		{"Shift+Alt+F", ui.Shift | ui.Alt, ui.KeyF},
		{"Ctrl+Alt+O", ui.Ctrl | ui.Alt, ui.KeyO},
		{"Ctrl+Alt+M", ui.Ctrl | ui.Alt, ui.KeyM},
		{"Ctrl+Alt+F", ui.Ctrl | ui.Alt, ui.KeyF},
		{"Ctrl+Shift+B", ui.Ctrl | ui.Shift, ui.KeyB},
	}
	for _, tc := range fkeys {
		mods, key, err := Chord(tc.chord)
		if err != nil || mods != tc.mods || key != tc.key {
			t.Fatalf("Chord(%q) = (%v, %v, %v), want (%v, %v, nil)", tc.chord, mods, key, err, tc.mods, tc.key)
		}
	}

	wantActions := map[string]string{
		"editor:goto-definition":  "F12",
		"editor:find-references":  "Shift+F12",
		"editor:rename-symbol":    "F2",
		"editor:code-actions":     "Alt+Enter",
		"editor:format":           "Shift+Alt+F",
		"editor:document-symbols": "Ctrl+Alt+O",
		"editor:next-diagnostic":  "F8",
		"editor:prev-diagnostic":  "Shift+F8",
		"editor:toggle-problems":  "Ctrl+Alt+M",
		"editor:restart-lsp":      "",
		"project:search":          "Ctrl+Alt+F",
		"project:run-task":        "Ctrl+Shift+B",
	}
	found := map[string]Binding{}
	for _, b := range Defaults {
		found[b.Action] = b
	}
	for action, wantChord := range wantActions {
		b, ok := found[action]
		if !ok {
			t.Fatalf("missing default binding %q", action)
		}
		if b.Win != wantChord {
			t.Fatalf("binding %q chord = %q, want %q", action, b.Win, wantChord)
		}
		if b.Win != "" {
			if _, _, err := Chord(b.Win); err != nil {
				t.Fatalf("binding %q chord %q failed to parse: %v", action, b.Win, err)
			}
		}
	}
}
