package settings

import (
	"strings"
	"testing"
)

// The interface zoom starts at native size and a value the person
// chose survives a settings round trip.
func TestUIZoomRoundTrip(t *testing.T) {
	if d := Default(); d.UIZoom != 1 {
		t.Fatalf("default zoom = %v, want 1 (native)", d.UIZoom)
	}
	dir := t.TempDir()
	s := &Store{subs: map[int]func(Values){}}
	if err := s.Init(dir); err != nil {
		t.Fatal(err)
	}
	s.Set(func(v *Values) { v.UIZoom = 1.25 })

	s2 := &Store{subs: map[int]func(Values){}}
	if err := s2.Init(dir); err != nil {
		t.Fatal(err)
	}
	if got := s2.Values().UIZoom; got != 1.25 {
		t.Fatalf("zoom after reload = %v, want 1.25", got)
	}
	if !strings.Contains(s2.marshal(), "ui_zoom = 1.25") {
		t.Fatalf("the zoom is not written: %s", s2.marshal())
	}
}
