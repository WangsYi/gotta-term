package theme

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The settings write a color as hex; only a whole one is a color, so a
// half-typed value must not reach ui.Hex, which panics.
func TestParseColor(t *testing.T) {
	for _, s := range []string{"#ff8800", "ff8800", "#f80", "#f80a", "#ff8800aa", " #FF8800 "} {
		if _, ok := ParseColor(s); !ok {
			t.Fatalf("%q did not parse", s)
		}
	}
	for _, s := range []string{"", "#", "#ff888", "#gg0000", "red", "#12345"} {
		if _, ok := ParseColor(s); ok {
			t.Fatalf("%q parsed as a color", s)
		}
	}
	if c, _ := ParseColor("#ff8800"); c != ui.Hex("#ff8800") {
		t.Fatalf("parsed %v, want ff8800", c)
	}
}

// The default line is its own color, not Border's 12%: a divider between
// panes full of text must be visible without a color of its own.
func TestDividerDefaultIsVisible(t *testing.T) {
	th := *Dark
	d := DividerDefault(&th)
	if d.A == 0 {
		t.Fatal("the default divider is transparent")
	}
	if d == th.Border {
		t.Fatal("the default divider is the border color")
	}
	if HexOf(d) == "" || HexOf(d) == HexOf(th.Border) {
		t.Fatalf("default divider hex = %q", HexOf(d))
	}
}

// The app theme holds the resolved divider settings that pane splits read.
func TestTheUICarriesTheDivider(t *testing.T) {
	th := *Dark
	th.DividerColor = ui.Hex("#ff0000")
	th.DividerWidth = 3
	if th.DividerColor != ui.Hex("#ff0000") || th.DividerWidth != 3 {
		t.Fatalf("theme divider = %v/%v, want ff0000/3", th.DividerColor, th.DividerWidth)
	}
	if u := th.UI(); u.Background != th.Background {
		t.Fatalf("ui theme background = %v, want %v", u.Background, th.Background)
	}
}

// ChromeDivider stays softer than Border on both dark and light themes so
// sidebar and rail edges recede while remaining opaque against the background.
func TestChromeDividerIsSofterThanBorder(t *testing.T) {
	for _, tc := range []struct {
		name string
		th   *Theme
	}{
		{"dark", Builtins[0].Resolve()},
		{"light", Builtins[1].Resolve()},
	} {
		u := tc.th.UI()
		c := ChromeDivider(u)
		if c.A != 255 {
			t.Fatalf("%s chrome divider alpha = %d, want opaque 255", tc.name, c.A)
		}
		if c == u.Border {
			t.Fatalf("%s chrome divider equals Border %v", tc.name, c)
		}
		dist := func(a, b ui.Color) int {
			d := func(x, y uint8) int {
				if x > y {
					return int(x - y)
				}
				return int(y - x)
			}
			return d(a.R, b.R) + d(a.G, b.G) + d(a.B, b.B)
		}
		if dist(c, u.Background) >= dist(u.Border, u.Background) {
			t.Fatalf("%s chrome divider %v is not closer to background %v than Border %v",
				tc.name, c, u.Background, u.Border)
		}
	}
}
