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
	Pack        string // optional design-system pack id (e.g. "sunbeam", "fluent")
	DarkDetails bool   // darker vs lighter sub-surfaces
	Background  Fill
	Foreground  ui.Color
	Accent      Fill
	// Optional design-system overrides (zero value uses derived defaults).
	AccentText ui.Color
	Surface    ui.Color
	Border     ui.Color
	Muted      ui.Color
	Radius     float32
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
	Pack       string
	Dark       bool
	Background ui.Color
	BgFill     Fill // original fill (gradient when set)
	Foreground ui.Color
	Accent     ui.Color
	AccentText ui.Color
	Radius     float32
	// Surface, Border and Muted derive from the theme's Details the way
	// Warp's appearance computes them: for Darker surfaces the foreground
	// is blended over the background at low opacity; for Lighter it is
	// darkened instead. Design-system packs may supply exact overrides.
	Surface      ui.Color
	customSurf   bool
	Border       ui.Color
	Muted        ui.Color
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

// Canvas returns the outer frame backdrop behind flush surfaces.
func Canvas(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#110F0D")
	}
	return u.Background
}

// ChromeBg returns the quiet top context / tab strip surface following
// Sunbeam's warm flat chrome.
func ChromeBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#0D0B09")
	}
	if u.Dark {
		return blend(ui.Hex("#000000"), 0.28, u.Background)
	}
	return blend(u.Text, 0.025, u.Background)
}

// SidebarBg returns the recessed left sidebar backdrop (#090807 range on
// Sunbeam dark, #F2EFEA warm paper on Sunbeam light).
func SidebarBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#090706")
	}
	if u.Dark {
		return blend(ui.Hex("#000000"), 0.45, u.Background)
	}
	return blend(u.Text, 0.035, u.Background)
}

// PaneCardBg returns the primary reading/working canvas surface.
func PaneCardBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#110F0D")
	}
	return u.Background
}

// PaneCardBorder returns the crisp 1px edge framing elevated pane cards and
// the right workbench card.
func PaneCardBorder(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.RGBA(255, 255, 255, 0.09)
	}
	if u.Dark {
		return blend(u.Text, 0.11, u.Background)
	}
	return blend(u.Text, 0.10, u.Background)
}

// ComposerBg returns the lifted rounded surface for inline composer and
// content cards (Sunbeam --art-cell dark / --card white light).
func ComposerBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#181514")
	}
	if u.Dark {
		return blend(u.Text, 0.04, u.Background)
	}
	return ui.Hex("#FFFFFF")
}

// ComposerBorder returns the warm 1px border framing composer boxes.
func ComposerBorder(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#322D29")
	}
	if u.Dark {
		return blend(u.Text, 0.13, u.Background)
	}
	return blend(u.Text, 0.12, u.Background)
}

// DrawerBg returns the right inspector drawer backdrop (Files & Git).
func DrawerBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#0E0C0B")
	}
	if u.Dark {
		return blend(ui.Hex("#000000"), 0.20, u.Background)
	}
	return blend(u.Text, 0.025, u.Background)
}

// PaneHeaderBg returns a pane header strip background, gently highlighting
// the currently focused pane in split layouts.
func PaneHeaderBg(u *ui.Theme, focused bool) ui.Color {
	if u == nil {
		if focused {
			return ui.Hex("#1E1A17")
		}
		return ui.Hex("#141210")
	}
	if u.Dark {
		if focused {
			return blend(u.Text, 0.04, u.Background)
		}
		return blend(ui.Hex("#000000"), 0.20, u.Background)
	}
	if focused {
		return ui.Hex("#FFFFFF")
	}
	return blend(u.Text, 0.03, u.Background)
}

// CardBorder returns a crisp warm 1px rim framing dialogs, menus, and
// recessed controls.
func CardBorder(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#322D29")
	}
	if u.Dark {
		return blend(u.Text, 0.11, u.Background)
	}
	return blend(u.Text, 0.11, u.Background)
}

// TrayBg returns the subtly recessed well behind segmented switcher controls.
func TrayBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#181514")
	}
	if u.Dark {
		return blend(u.Text, 0.06, u.Background)
	}
	return blend(u.Text, 0.055, u.Background)
}

// TrayChip returns the lifted neutral chip surface for the active item inside
// a segmented capsule tray (Sunbeam --flat-thumb).
func TrayChip(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#413D3A")
	}
	if u.Dark {
		return blend(u.Text, 0.16, u.Background)
	}
	return ui.Hex("#FFFFFF")
}

// PillActive returns Sunbeam's warm accent-tinted surface for active pill tabs
// and selected rows.
func PillActive(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#382D0A")
	}
	if u.Dark {
		return blend(u.Accent, 0.16, u.Background)
	}
	return blend(u.Accent, 0.13, u.Background)
}

// PillActiveBorder returns a soft subtle edge for active pills where a crisp
// outline is desired (e.g. top tabs and segmented controls).
func PillActiveBorder(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#5E4B0A")
	}
	return blend(u.Accent, 0.28, u.Background)
}

// PillHover returns a gentle theme-aware hover wash for icon buttons, inactive
// pill tabs, and list rows.
func PillHover(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#24201C")
	}
	if u.Dark {
		return blend(u.Text, 0.07, u.Background)
	}
	return blend(u.Text, 0.045, u.Background)
}

// Semantic agent/process status colors harmonized with Sunbeam's warm ink and
// verified for ≥4.5:1 WCAG AA contrast on both dark and light surfaces.
func StatusWorking(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#254EDB")
	}
	return ui.Hex("#6B92FF")
}

func StatusBlocked(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#9A5800")
	}
	return ui.Hex("#F5A623")
}

func StatusDone(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#157A47")
	}
	return ui.Hex("#38C172")
}

func StatusError(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#C43215")
	}
	return ui.Hex("#F26344")
}

func StatusIdle(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#6C6660")
	}
	return ui.Hex("#9E958C")
}

// InputBg returns the warm recessed fill for search and inline text inputs.
func InputBg(u *ui.Theme) ui.Color {
	if u == nil {
		return ui.Hex("#181514")
	}
	if u.Dark {
		return blend(ui.Hex("#000000"), 0.25, u.Background)
	}
	return blend(u.Text, 0.04, u.Background)
}

// BadgeTeal returns the refined warm-teal badge fill/tint used for protocols
// and secondary technical markers.
func BadgeTeal(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#1D6F66")
	}
	return ui.Hex("#7EC4B6")
}

// BadgeTealText returns the high-contrast foreground color paired with a solid
// BadgeTeal fill on both dark and light themes.
func BadgeTealText(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#FFFFFF")
	}
	return ui.Hex("#111F1D")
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
		return ui.Hex("#F5F3EF")
	}
	return ui.Hex("#181514")
}

func DiagramBorder(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#DFDAD3")
	}
	return ui.Hex("#38322E")
}

func DiagramNodeBg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#FFFFFF")
	}
	return ui.Hex("#221E1B")
}

func DiagramNodeBorder(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#B8B0A4")
	}
	return ui.Hex("#534C46")
}

func DiagramText(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#14110F")
	}
	return ui.Hex("#FAF8F5")
}

func DiagramSubtext(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#6C6660")
	}
	return ui.Hex("#C0B9AF")
}

func DiagramLine(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#6C6660")
	}
	return ui.Hex("#988F86")
}

// Semantic git file-status colors.
func GitAdded(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#157A47")
	}
	return ui.Hex("#38C172")
}

func GitModified(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#8A6700")
	}
	return ui.Hex("#FFCC00")
}

func GitDeleted(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#C43215")
	}
	return ui.Hex("#F26344")
}

func GitRenamed(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#254EDB")
	}
	return ui.Hex("#6B92FF")
}

func GitUntracked(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#6C6660")
	}
	return ui.Hex("#9E958C")
}

// HostBadgeBg and HostBadgeFg style remote/host chips in Sunbeam's warm
// accent pair with crisp contrast.
func HostBadgeBg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#FFF3C2")
	}
	return ui.Hex("#382D0A")
}

func HostBadgeFg(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#7A5B00")
	}
	return ui.Hex("#FFDA47")
}

// Semantic syntax-highlighting tokens for lightweight code blocks and previews.
func SyntaxKeyword(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#7A3E9D")
	}
	return ui.Hex("#D494E8")
}

func SyntaxString(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#157A47")
	}
	return ui.Hex("#63D693")
}

func SyntaxComment(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#6C6660")
	}
	return ui.Hex("#9E958C")
}

func SyntaxNumber(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#8A6700")
	}
	return ui.Hex("#FFDA47")
}

func SyntaxType(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#1D6F66")
	}
	return ui.Hex("#7EC4B6")
}

func SyntaxFunc(u *ui.Theme) ui.Color {
	if u != nil && !u.Dark {
		return ui.Hex("#254EDB")
	}
	return ui.Hex("#94B2FF")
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
		Cursor:     t.Accent,
		Selection:  t.Accent.Alpha(0.32),
		Palette:    t.Palette(),
	}
}

func accentTextFor(accent ui.Color) ui.Color {
	// Bright accents (e.g. Sunbeam Yellow #FFCC00) need dark warm ink (#14110F)
	// for WCAG AA readability; darker accents keep white foreground text.
	luma := 0.2126*float64(accent.R) + 0.7152*float64(accent.G) + 0.0722*float64(accent.B)
	if luma > 155 {
		return ui.Hex("#14110F")
	}
	return ui.Hex("#FFFFFF")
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
	u.AccentHover = blend(t.Foreground, 0.12, t.Accent)
	u.AccentPressed = blend(t.Foreground, 0.20, t.Accent)
	if t.AccentText.A != 0 {
		u.AccentText = t.AccentText
	} else {
		u.AccentText = accentTextFor(t.Accent)
	}
	u.Focus = t.Accent
	u.Selection = t.Accent.Alpha(0.32)
	switch {
	case t.customSurf:
		u.Surface = t.Surface
	case t.Dark:
		u.Surface = blend(t.Foreground, 0.065, t.Background)
	default:
		u.Surface = ui.Hex("#FFFFFF")
	}
	u.SurfaceHover = blend(t.Foreground, 0.04, u.Surface)
	u.Border = t.Border
	u.TextMuted = t.Muted
	u.Danger = t.Error
	u.Success = t.Success
	st := StyleForPack(t.Pack)
	if t.Pack != "" {
		u.Radius = st.ControlRadius
	} else if t.Radius > 0 {
		u.Radius = t.Radius
	} else {
		u.Radius = st.ControlRadius
	}
	if st.UISpacing > 0 {
		u.Spacing = st.UISpacing
	}
	if st.ScrollbarWidth > 0 {
		u.ScrollbarWidth = st.ScrollbarWidth
	}
	// The UI's own face follows the user override when set, otherwise the
	// active design-system pack's preferred font (e.g. Segoe UI Variable on
	// Fluent 2) or bundled Geist with refined CJK fallback.
	if t.UIFont != "" {
		u.Font = fonts.UIStack(t.UIFont)
	} else if st.UIFont != "" {
		u.Font = fonts.UIStack(st.UIFont)
	} else {
		u.Font = fonts.DefaultUIFamily
	}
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
	customSurf := w.Surface.A != 0
	if customSurf {
		surface = w.Surface
	}
	if w.Border.A != 0 {
		border = w.Border
	}
	if w.Muted.A != 0 {
		muted = w.Muted
	}
	t := &Theme{
		Name:       w.Name,
		Pack:       w.Pack,
		Dark:       w.DarkDetails,
		Background: bg,
		BgFill:     w.Background,
		Foreground: fg,
		Accent:     w.Accent.From,
		AccentText: w.AccentText,
		Radius:     w.Radius,
		Surface:    surface,
		customSurf: customSurf,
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
