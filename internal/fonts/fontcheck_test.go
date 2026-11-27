package fonts

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestRegisterErrors(t *testing.T) {
	Register()
	found := false
	for _, f := range ui.FontFamilies() {
		if f.Name == Family {
			found = true
			if !f.Monospaced {
				t.Error("Hack not marked monospaced")
			}
		}
	}
	if !found {
		t.Fatal("Hack family not registered")
	}
}

func TestTypographyStandardsAndStacks(t *testing.T) {
	if got := PtToDIP(12); got != 16 {
		t.Fatalf("PtToDIP(12) = %v, want 16", got)
	}
	if DefaultTerminalSize != 16 {
		t.Fatalf("DefaultTerminalSize = %v, want 16 (Windows Terminal 12pt)", DefaultTerminalSize)
	}
	if DefaultUITextScale != 1 || DefaultUIZoom != 1 {
		t.Fatalf("default scales = (%v, %v), want (1, 1)", DefaultUITextScale, DefaultUIZoom)
	}
	ramp := []float32{SizeBadge, SizeCaption, SizeItem, SizeBody, SizeSubtitle, SizeTitle, SizeDisplay}
	for i := 1; i < len(ramp); i++ {
		if ramp[i-1] >= ramp[i] {
			t.Fatalf("typography ramp not strictly increasing at %d: %v", i, ramp)
		}
	}
	if got := MonoFamily(""); got != Family {
		t.Fatalf("MonoFamily(\"\") = %q, want %q", got, Family)
	}
	if got := MonoFamily("  Cascadia Mono  "); got != "Cascadia Mono" {
		t.Fatalf("MonoFamily trimmed = %q", got)
	}
	if got := MonoStack(""); got != Stack {
		t.Fatalf("MonoStack(\"\") = %q, want %q", got, Stack)
	}
	if got := MonoStack("Cascadia Mono"); got != "Cascadia Mono, "+Symbols {
		t.Fatalf("MonoStack custom = %q", got)
	}
	if got := MonoStack("Hack, " + Symbols); strings.Count(got, Symbols) != 1 {
		t.Fatalf("MonoStack duplicated symbols: %q", got)
	}
	if got := UIStack(""); got != DefaultUIFamily {
		t.Fatalf("UIStack(\"\") = %q, want %q", got, DefaultUIFamily)
	}
	if got := UIStack("Inter"); got != "Inter, "+DefaultUIFamily {
		t.Fatalf("UIStack custom = %q", got)
	}
}
