package icons

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestGlyphFilesLoaded(t *testing.T) {
	for file, ptr := range glyphFiles {
		if ptr == nil || *ptr == nil {
			t.Fatalf("%s failed to load", file)
		}
		if w, h := (*ptr).Size(); w <= 0 || h <= 0 {
			t.Fatalf("%s invalid size %gx%g", file, w, h)
		}
	}
}

func TestForAgent(t *testing.T) {
	def := ForAgent("unknown-agent")
	if def == nil {
		t.Fatal("default agent icon is nil")
	}
	if w, h := def.Size(); w <= 0 || h <= 0 {
		t.Fatalf("default agent icon invalid size %gx%g", w, h)
	}

	rulesDir := filepath.Join("..", "agentrules", "rules")
	entries, err := os.ReadDir(rulesDir)
	if err != nil {
		t.Fatalf("read rules dir: %v", err)
	}
	for _, ent := range entries {
		if !strings.HasSuffix(ent.Name(), ".toml") {
			continue
		}
		name := strings.TrimSuffix(ent.Name(), ".toml")
		s := ForAgent(name)
		if s == nil {
			t.Fatalf("ForAgent(%q) returned nil", name)
		}
		if w, h := s.Size(); w <= 0 || h <= 0 {
			t.Fatalf("ForAgent(%q) invalid size %gx%g", name, w, h)
		}
	}

	distinct := []string{
		"claude", "codex", "gemini", "pi", "cursor",
		"github-copilot", "opencode", "kimi", "qwen",
	}
	seen := map[*ui.SVG]string{}
	for _, name := range distinct {
		s := ForAgent(name)
		if s == def {
			t.Fatalf("ForAgent(%q) collapsed to default icon", name)
		}
		if prev, ok := seen[s]; ok {
			t.Fatalf("ForAgent(%q) and ForAgent(%q) share icon", name, prev)
		}
		seen[s] = name
	}

	for _, tc := range []struct {
		alias, base string
	}{
		{"claude-code", "claude"},
		{"Claude.exe", "claude"},
		{"openai", "codex"},
		{"copilot", "github-copilot"},
		{"π", "pi"},
		{"agy", "antigravity"},
		{"agy.exe", "antigravity"},
	} {
		if got, want := ForAgent(tc.alias), ForAgent(tc.base); got != want {
			t.Fatalf("ForAgent(%q) != ForAgent(%q)", tc.alias, tc.base)
		}
	}
	if ForAgent("") != def {
		t.Fatal("ForAgent(\"\") did not return default icon")
	}
}
