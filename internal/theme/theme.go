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

// ChromeDivider returns a crisp architectural hairline for window seams
// (top bar, 3-column edges, pane headers, section hairlines).
func ChromeDivider(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.RGBA(255, 255, 255, 0.08)
	}
	if u.Dark {
		return blend(u.Text, 0.075, u.Background)
	}
	return blend(ui.Hex("#000000"), 0.08, u.Background)
}

// Canvas returns the outer frame backdrop behind Delta-style flush surfaces.
func Canvas(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#16171B")
	}
	if u.Dark {
		return u.Background
	}
	return ui.Hex("#FFFFFF")
}

// ChromeBg returns the quiet top context / tab strip surface matching Delta's
// calm obsidian header chrome.
func ChromeBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#141519")
	}
	if u.Dark {
		return blend(ui.Hex("#000000"), 0.22, u.Background)
	}
	return blend(ui.Hex("#000000"), 0.025, ui.Hex("#FFFFFF"))
}

// SidebarBg returns the Delta-inspired recessed left sidebar backdrop (#121316
// range on dark, #F4F5F7 on light).
func SidebarBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#121316")
	}
	if u.Dark {
		return blend(ui.Hex("#000000"), 0.34, u.Background)
	}
	return blend(ui.Hex("#000000"), 0.04, ui.Hex("#FFFFFF"))
}

// PaneCardBg returns the primary reading/working canvas surface.
func PaneCardBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#18191D")
	}
	if u.Dark {
		return u.Background
	}
	return ui.Hex("#FFFFFF")
}

// PaneCardBorder returns the crisp 1px edge framing elevated pane cards and
// the right workbench card.
func PaneCardBorder(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.RGBA(255, 255, 255, 0.08)
	}
	if u.Dark {
		return blend(u.Text, 0.085, u.Background)
	}
	return blend(ui.Hex("#000000"), 0.09, u.Background)
}

// ComposerBg returns the slightly lifted rounded surface for Kettu's inline
// New Session composer box.
func ComposerBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#202024")
	}
	if u.Dark {
		return blend(u.Text, 0.032, u.Background)
	}
	return blend(ui.Hex("#000000"), 0.018, ui.Hex("#FFFFFF"))
}

// ComposerBorder returns the border framing the New Session composer box.
func ComposerBorder(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.RGBA(255, 255, 255, 0.12)
	}
	if u.Dark {
		return blend(u.Text, 0.12, u.Background)
	}
	return blend(ui.Hex("#000000"), 0.11, u.Background)
}

// DrawerBg returns the right inspector drawer backdrop (Files & Git) so it
// sits cleanly between sidebar chrome and active editor/terminal canvas.
func DrawerBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#181A22")
	}
	if u.Dark {
		return blend(ui.Hex("#000000"), 0.16, u.Background)
	}
	return blend(ui.Hex("#000000"), 0.025, u.Background)
}

// PaneHeaderBg returns the Rex-style 28px per-pane header strip background,
// gently highlighting the currently focused pane in split layouts.
func PaneHeaderBg(u *ui.Theme, focused bool) ui.Color {
	if u == nil {
		if focused {
			return ui.Hex("#1E212B")
		}
		return ui.Hex("#161820")
	}
	if u.Dark {
		if focused {
			return blend(u.Text, 0.035, u.Background)
		}
		return blend(ui.Hex("#000000"), 0.18, u.Background)
	}
	if focused {
		return u.Background
	}
	return blend(ui.Hex("#000000"), 0.03, u.Background)
}

// CardBorder returns a crisp 1px rim framing dialogs, menus, and recessed
// controls without heavy wireframe contrast.
func CardBorder(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#272B36")
	}
	if u.Dark {
		return blend(u.Text, 0.09, u.Background)
	}
	return blend(ui.Hex("#000000"), 0.11, u.Background)
}

// TrayBg returns the subtly recessed capsule background behind segmented
// switcher controls.
func TrayBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#15171D")
	}
	if u.Dark {
		return blend(ui.Hex("#000000"), 0.24, u.Background)
	}
	return blend(ui.Hex("#000000"), 0.055, u.Background)
}

// TrayChip returns the lifted neutral chip surface for the active item inside
// a segmented capsule tray.
func TrayChip(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#2B303C")
	}
	if u.Dark {
		return blend(u.Text, 0.09, u.Background)
	}
	return u.Background
}

// PillActive returns the velvety accent-tinted surface for active pill tabs
// and selected rows.
func PillActive(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#223045")
	}
	if u.Dark {
		return blend(u.Accent, 0.15, u.Background)
	}
	return blend(u.Accent, 0.10, u.Background)
}

// PillActiveBorder returns a soft subtle edge for active pills where a crisp
// outline is desired (e.g. segmented controls).
func PillActiveBorder(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#2D405C")
	}
	return blend(u.Accent, 0.24, u.Background)
}

// PillHover returns a gentle theme-aware hover wash for icon buttons, inactive
// pill tabs, and list rows.
func PillHover(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#232730")
	}
	if u.Dark {
		return blend(u.Text, 0.055, u.Background)
	}
	return blend(ui.Hex("#000000"), 0.045, u.Background)
}

// Semantic agent/process status colors tuned for editorial legibility on both
// dark and light surfaces (≥4.5:1 contrast against the base background).
func StatusWorking(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#2563EB")
	}
	return ui.Hex("#4D9BF5")
}

func StatusBlocked(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#B45309")
	}
	return ui.Hex("#F07C2E")
}

func StatusDone(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#15803D")
	}
	return ui.Hex("#3CC47C")
}

func StatusError(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#DC2626")
	}
	return ui.Hex("#F87171")
}

func StatusIdle(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#64748B")
	}
	return ui.Hex("#94A3B8")
}

// InputBg returns the recessed fill for search and inline text inputs.
func InputBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#15171D")
	}
	if u.Dark {
		return blend(ui.Hex("#000000"), 0.22, u.Background)
	}
	return blend(ui.Hex("#000000"), 0.035, u.Background)
}

// BadgeTeal returns the refined teal badge fill/tint used for remote/SSH host,
// workspace, and protocol (e.g. ACP) chips.
func BadgeTeal(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#0F766E")
	}
	return ui.Hex("#6EC2BF")
}

// BadgeTealText returns the high-contrast foreground color paired with a solid
// BadgeTeal fill on both dark and light themes.
func BadgeTealText(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#FFFFFF")
	}
	return ui.Hex("#0D2426")
}

// Semantic diff hunk colors for inline and split diffs.
func DiffAddBg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#E6F7EC")
	}
	return ui.Hex("#1A3326")
}

func DiffAddFg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#166534")
	}
	return ui.Hex("#6EE7B7")
}

func DiffDelBg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#FDECEC")
	}
	return ui.Hex("#381E20")
}

func DiffDelFg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#991B1B")
	}
	return ui.Hex("#FCA5A5")
}

// Semantic risk colors for approval cards and action badges.
func RiskDestructiveBg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#FEE2E2")
	}
	return ui.Hex("#3B181A")
}

func RiskDestructiveFg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#B91C1C")
	}
	return ui.Hex("#FCA5A5")
}

func RiskCautionBg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#FEF3C7")
	}
	return ui.Hex("#3A2813")
}

func RiskCautionFg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#92400E")
	}
	return ui.Hex("#FCD34D")
}

// Semantic diagram palette for rendered flowcharts and architecture views.
func DiagramBg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#F8FAFC")
	}
	return ui.Hex("#14171E")
}

func DiagramBorder(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#CBD5E1")
	}
	return ui.Hex("#2E3442")
}

func DiagramNodeBg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#FFFFFF")
	}
	return ui.Hex("#222631")
}

func DiagramNodeBorder(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#94A3B8")
	}
	return ui.Hex("#475569")
}

func DiagramText(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#0F172A")
	}
	return ui.Hex("#E2E8F0")
}

func DiagramSubtext(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#475569")
	}
	return ui.Hex("#94A3B8")
}

func DiagramLine(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#64748B")
	}
	return ui.Hex("#7C8AA0")
}

// Semantic git file-status colors.
func GitAdded(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#15803D")
	}
	return ui.Hex("#4ADE80")
}

func GitModified(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#B45309")
	}
	return ui.Hex("#FBBF24")
}

func GitDeleted(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#DC2626")
	}
	return ui.Hex("#F87171")
}

func GitRenamed(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#1D4ED8")
	}
	return ui.Hex("#60A5FA")
}

func GitUntracked(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#64748B")
	}
	return ui.Hex("#94A3B8")
}

// HostBadgeBg and HostBadgeFg style remote/host chips with crisp contrast.
func HostBadgeBg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#E0F2FE")
	}
	return ui.Hex("#1C2A3B")
}

func HostBadgeFg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#0369A1")
	}
	return ui.Hex("#7DD3FC")
}

// Semantic syntax-highlighting tokens for lightweight code blocks and previews.
func SyntaxKeyword(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#7C3AED")
	}
	return ui.Hex("#C084FC")
}

func SyntaxString(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#15803D")
	}
	return ui.Hex("#86EFAC")
}

func SyntaxComment(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#64748B")
	}
	return ui.Hex("#94A3B8")
}

func SyntaxNumber(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#B45309")
	}
	return ui.Hex("#FDBA74")
}

func SyntaxType(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#0F766E")
	}
	return ui.Hex("#5EEAD4")
}

func SyntaxFunc(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#1D4ED8")
	}
	return ui.Hex("#93C5FD")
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
	if t.Dark {
		u.Surface = blend(t.Foreground, 0.035, t.Background)
	} else {
		u.Surface = blend(ui.Hex("#000000"), 0.025, t.Background)
	}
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
