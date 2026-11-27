package settings

import (
	"strings"
	"testing"

	"gotta/internal/fonts"
)

// The UI text scale starts at 1.0 (native Windows/OS scale) by default,
// and a value the person chose survives a settings round trip.
func TestUITextScaleRoundTrip(t *testing.T) {
	if d := Default(); d.UITextScale != fonts.DefaultUITextScale {
		t.Fatalf("default UI text scale = %v, want %v", d.UITextScale, fonts.DefaultUITextScale)
	}
	dir := t.TempDir()
	s := &Store{subs: map[int]func(Values){}}
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	s.Set(func(v *Values) { v.UITextScale = 1.3 })

	s2 := &Store{subs: map[int]func(Values){}}
	if err := s2.Init(dir); err != nil {
		t.Fatal(err)
	}
	if got := s2.Values().UITextScale; got != 1.3 {
		t.Fatalf("scale after reload = %v, want 1.3", got)
	}
	if !strings.Contains(s2.marshal(), "ui_text_scale = 1.3") {
		t.Fatalf("the scale is not written: %s", s2.marshal())
	}
}
