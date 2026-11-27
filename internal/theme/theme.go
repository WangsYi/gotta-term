// Package theme carries Gotta's built-in themes as data and maps them
// to MyGo's ui.Theme for widgets and terminal.Theme for block terminals.
// Custom themes load from <config dir>/themes/*.yaml in Warp-compatible
// YAML theme format.
package theme

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
)

// Fill is a theme background or accent fill: a solid color or a two-color
// gradient (vertical or horizontal).
type Fill struct {
	From, To   ui.Color
	Horizontal bool // gradient direction; false = vertical
	IsGradient bool
}

func solid(c ui.Color) Fill    { return Fill{From: c} }
func vgrad(a, b ui.Color) Fill { return Fill{From: a, To: b, IsGradient: true} }
func hgrad(a, b ui.Color) Fill { return Fill{From: a, To: b, IsGradient: true, Horizontal: true} }

// Gradient returns the fill as a ui.LinearGradient (vertical = angle 180,
// horizontal = 90).
func (f Fill) Gradient() ui.LinearGradient {
	a := float32(180)
	if f.Horizontal {
		a = 90
	}
	return ui.LinearGradient{From: f.From, To: f.To, Angle: a}
}

// ThemeDef is one theme's raw definition.
type ThemeDef struct {
	Name        string
	DarkDetails bool // darker vs lighter sub-surfaces
	Background  Fill
	Foreground  ui.Color
	Accent      Fill
	// Image names an optional background image file path, opacity 0-100.
	Image string
	// ImageOpacity is the image's opacity (percent).
	ImageOpacity int
	Normal       [8]ui.Color
	Bright       [8]ui.Color
}

// Theme is a resolved theme: the UI colors derived from the theme's
// background/foreground/details plus its 16 ANSI colors.
type Theme struct {
	Name       string
	Dark       bool
	Background ui.Color
	BgFill     Fill // original fill (gradient when set)
	Foreground ui.Color
	Accent     ui.Color
	// Surface, Border and Muted derive from the theme's Details the way
	// Warp's appearance computes them: for Darker surfaces the foreground
	// is blended over the background at low opacity; for Lighter it is
	// darkened instead.
	Surface ui.Color
	Border  ui.Color
	Muted   ui.Color
	// Error is the failed-block red (normal ANSI red); Success the green.
	Error        ui.Color
	Success      ui.Color
	Normal       [8]ui.Color
	Bright       [8]ui.Color
	Image        *ui.Bitmap
	ImageOpacity float32
	// DividerColor paints split dividers (zero: the border color) and
	// DividerWidth is their thickness in DIPs (0: one).
	DividerColor ui.Color
	DividerWidth float32
	// UIFont optionally overrides the UI font stack (empty uses
	// fonts.DefaultUIFamily).
	UIFont string
}

// ParseColor reads a hex color the way the settings and themes write one:
// "#rgb", "#rgba", "#rrggbb" or "#rrggbbaa", the # optional. An empty or
// malformed string is not a color.
func ParseColor(s string) (ui.Color, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return ui.Color{}, false
	}
	h := strings.TrimPrefix(s, "#")
	switch len(h) {
	case 3, 4, 6, 8:
	default:
		return ui.Color{}, false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return ui.Color{}, false
		}
	}
	return ui.Hex("#" + h), true
}

// DividerDefault is the line a split draws when the user has not named
// a color: the foreground blended far enough into the background to stay
// visible between panes full of text, where Border's 12% disappears —
// but faint, the way VS Code's panel border is.
func DividerDefault(t *Theme) ui.Color {
	return blend(t.Foreground, 0.14, t.Background)
}

// ChromeDivider returns a quiet hairline for window chrome and sidebars
// (activity rail seam, sidebar splitters, section hairlines, inactive tab
// separators), much softer than Border and DividerDefault so structural edges
// stay crisp without competing with content.
func ChromeDivider(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.RGBA(255, 255, 255, 0.065)
	}
	fg := u.Text
	if !u.Dark {
		fg = ui.Hex("#000000")
	}
	return blend(fg, 0.065, u.Background)
}

// HexOf returns c as "#rrggbb", or "#rrggbbaa" when it is not opaque.
func HexOf(c ui.Color) string {
	if c.A == 255 {
		return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
	}
	return fmt.Sprintf("#%02x%02x%02x%02x", c.R, c.G, c.B, c.A)
}

// Palette returns the 16 ANSI colors.
func (t *Theme) Palette() [16]ui.Color {
	var p [16]ui.Color
	copy(p[:8], t.Normal[:])
	copy(p[8:], t.Bright[:])
	return p
}

// Terminal returns the terminal plugin's theme. Terminals render
// transparent (Options.Transparent); the leaf paints this Background (or
// the BgFill/Image) behind them.
func (t *Theme) Terminal() *terminal.Theme {
	return &terminal.Theme{
		Foreground: t.Foreground,
		Background: t.Background,
		Cursor:     t.Foreground,
		Selection:  ui.RGBA(118, 167, 250, 0.4),
		Palette:    t.Palette(),
	}
}

// UI returns a MyGo ui.Theme (dark or light base) with the theme's colors.
func (t *Theme) UI() *ui.Theme {
	base := ui.DarkTheme()
	if !t.Dark {
		base = ui.LightTheme()
	}
	u := *base
	u.Dark = t.Dark
	u.Background = t.Background
	u.Text = t.Foreground
	u.Accent = t.Accent
	u.AccentText = ui.Hex("#ffffff")
	u.Surface = t.Surface
	u.SurfaceHover = t.Surface.Alpha(0.85)
	u.Border = t.Border
	u.TextMuted = t.Muted
	u.Danger = t.Error
	u.Success = t.Success
	// The UI's own face follows Windows Terminal / WinUI 3 native UI
	// typography (with user override when set) and scaled Body size.
	u.Font = fonts.UIStack(t.UIFont)
	u.FontSize = fonts.Scale(fonts.SizeBody)
	return &u
}

// blend mixes a over b (Warp's Blend): `b` with `a` painted at `a`'s alpha.
func blend(a ui.Color, alpha float32, b ui.Color) ui.Color {
	return a.Alpha(alpha).Over(b)
}

// Resolve converts a ThemeDef into a Theme with derived UI colors.
// Dark details paint sub-surfaces with the foreground at low opacity
// over the background; Light details darken them slightly.
func (w *ThemeDef) Resolve() *Theme {
	bg := w.Background.From // solid color or the gradient's first stop
	fg := w.Foreground
	var surface, border, muted ui.Color
	if w.DarkDetails {
		surface = blend(fg, 0.045, bg)
		border = blend(fg, 0.12, bg)
		muted = blend(fg, 0.62, bg)
	} else {
		surface = blend(ui.Hex("#000000"), 0.04, bg)
		border = blend(ui.Hex("#000000"), 0.12, bg)
		muted = blend(ui.Hex("#000000"), 0.55, bg)
	}
	t := &Theme{
		Name:       w.Name,
		Dark:       w.DarkDetails,
		Background: bg,
		BgFill:     w.Background,
		Foreground: fg,
		Accent:     w.Accent.From,
		Surface:    surface,
		Border:     border,
		Muted:      muted,
		Error:      w.Normal[1],
		Success:    w.Normal[2],
		Normal:     w.Normal,
		Bright:     w.Bright,
	}
	if w.Image != "" {
		t.Image = imageAsset(w.Image)
		t.ImageOpacity = float32(w.ImageOpacity) / 100
	}
	return t
}

func ansi(codes ...string) (a [8]ui.Color) {
	for i, c := range codes {
		a[i] = ui.Hex(c)
	}
	return a
}
