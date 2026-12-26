package workspace

import (
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"

	"gotta/internal/icons"
	"gotta/internal/settings"
)

// Motion tokens modeled directly on Tern's Geist motion system
// (stencil-hq/tern: --ease, --out, --ease-drawer, --st-dur-*, --st-stagger).
// MyGo automatically collapses motion when the OS requests ReduceMotion.
var (
	ternEase       = ui.CubicBezier(0.2, 0.7, 0.2, 1)
	ternEaseOut    = ui.CubicBezier(0.16, 1, 0.3, 1)
	ternEaseDrawer = ui.CubicBezier(0.32, 0.72, 0, 1)

	animPress  = ui.Animation{Duration: 120 * time.Millisecond, Ease: ternEaseOut}
	animHover  = ui.Animation{Duration: 160 * time.Millisecond, Ease: ternEase, NonMotion: true}
	animFade   = ui.Animation{Duration: 150 * time.Millisecond, Ease: ternEase, NonMotion: true}
	animPop    = ui.Animation{Duration: 160 * time.Millisecond, Ease: ternEaseOut}
	animSheet  = ui.Animation{Duration: 190 * time.Millisecond, Ease: ternEaseOut}
	animModal  = ui.Animation{Duration: 220 * time.Millisecond, Ease: ternEaseOut}
	animDrawer = ui.Animation{Duration: 300 * time.Millisecond, Ease: ternEaseDrawer}

	// Critically-damped snappy spring for sliding shared-element active plates
	// aligned with Sunbeam's 220ms indicator rhythm.
	springSlide = ui.Animation{
		Spring: ui.SpringOptions{
			Duration: 220 * time.Millisecond,
			Bounce:   0.06,
		},
	}
)

// Shared-element Match identity types (one per chrome region so plates glide
// independently without colliding across regions).
type (
	navActiveMatchKey        struct{}
	tabActiveMatchKey        struct{}
	nsModeMatchKey           struct{}
	envRailMatchKey          struct{}
	palSelMatchKey           struct{}
	settingsNavMatchKey      struct{}
	inspectorTabMatchKey     struct{}
	inspectorIconTabMatchKey struct{}
	resumeScopeMatchKey      struct{}
	modelAgentRailMatchKey   struct{}
	overviewFilterMatchKey   struct{}
	artifactChipMatchKey     struct{}
	artifactVerMatchKey      struct{}
)

// matchPlate returns an ElementTransition that smoothly glides an active
// selection plate in position, size, and color between elements sharing key.
func matchPlate(key any) ui.ElementTransition {
	return ui.ElementTransition{
		Animation: &springSlide,
		Match:     key,
	}
}

// sheetTransition returns a smooth slide + fade transition for top/inline
// expandable bars (in-chat Find bar, banners) without collapsing frame-0 hit
// area or animating horizontal width changes during window/split resizes.
func sheetTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Animation:    &animSheet,
		ExitDuration: 130 * time.Millisecond,
		Colors:       true,
		Enter:        &ui.Motion{Opacity: 0, Y: -8},
		Exit:         &ui.Motion{Opacity: 0, Y: -8},
	}
}

// collapsibleBodyTransition animates user-toggled disclosure bodies (work-cycle
// traces, tool details, reasoning traces, plan steps, diff summary drawer) with
// a crisp slide + fade on toggle while keeping frame-0 clickability intact and
// live height updates instantaneous during active streaming.
func collapsibleBodyTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Animation:    &animPop,
		ExitDuration: 130 * time.Millisecond,
		Colors:       true,
		Enter:        &ui.Motion{Opacity: 0, Y: -6},
		Exit:         &ui.Motion{Opacity: 0, Y: -4},
	}
}

// popSheetTransition animates inline composer popups (slash commands, $/@
// mentions, resume picker) popping smoothly up from the composer edge.
func popSheetTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Animation:    &animPop,
		ExitDuration: 110 * time.Millisecond,
		Colors:       true,
		Enter:        &ui.Motion{Y: 6, Opacity: 0, Scale: 0.985},
		Exit:         &ui.Motion{Y: 5, Opacity: 0, Scale: 0.985},
	}
}

// floatingPillTransition animates transient floating pills & chips (jump-to-
// bottom pill, pending-op pill, goal chip, notice footer).
func floatingPillTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Animation:    &animPop,
		ExitDuration: 120 * time.Millisecond,
		Colors:       true,
		Enter:        &ui.Motion{Y: 8, Opacity: 0, Scale: 0.92},
		Exit:         &ui.Motion{Y: 8, Opacity: 0, Scale: 0.92},
	}
}

// popoverTransition animates anchored popovers (e.g. Model Picker) with
// automatic direction flipping when attached above vs below its anchor.
func popoverTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Animation:    &animPop,
		ExitDuration: 110 * time.Millisecond,
		Colors:       true,
		Enter:        &ui.Motion{Y: 8, Opacity: 0, Scale: 0.96, Flip: true},
		Exit:         &ui.Motion{Y: 6, Opacity: 0, Scale: 0.96, Flip: true},
	}
}

// modalCardTransition animates dialog and lightbox cards entering/exiting with
// a restrained scale + upward settle.
func modalCardTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Animation:    &animModal,
		ExitDuration: 140 * time.Millisecond,
		Colors:       true,
		Enter:        &ui.Motion{Y: 10, Opacity: 0, Scale: 0.96},
		Exit:         &ui.Motion{Y: 8, Opacity: 0, Scale: 0.96},
	}
}

// pageFadeTransition smoothly fades and settles switched tab/drawer pages.
func pageFadeTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Animation: &animPop,
		Colors:    true,
		Enter:     &ui.Motion{Y: 5, Opacity: 0},
	}
}

// numericRollTransition enables SwiftUI-style rolling digit transitions on
// single-line counters, percentages, and badges.
func numericRollTransition() ui.ContentTransition {
	return ui.ContentTransition{
		Numeric:   true,
		Animation: &animPop,
	}
}

// contentFadeTransition cross-fades text or icon changes smoothly in place.
func contentFadeTransition() ui.ContentTransition {
	return ui.ContentTransition{
		Animation: &animPop,
	}
}

// modalBackdrop renders the full-overlay backdrop container with optional
// frosted glass blur controlled by appearance.window.modal_blur (off by default
// to avoid full-screen Gaussian blur overhead on every animation frame).
func modalBackdrop(c *ui.Context, children func()) {
	box := ui.Box(c).Fill()
	if settings.Current().Values().ModalBlur {
		box = box.Material(glass.Blur{Radius: 2.0})
	}
	box.Children(children)
}

func modalScrimAlpha(withBlur float32) float32 {
	if settings.Current().Values().ModalBlur {
		return withBlur
	}
	a := withBlur + 0.12
	if a > 0.58 {
		a = 0.58
	}
	return a
}

// animHoverBg smoothly interpolates an element's background fill between rest,
// hover, and active states so controls glide rather than snapping in 1 frame.
func animHoverBg(el ui.Element, key string, target ui.Color) ui.Element {
	return el.Background(el.AnimateColor(key, target, animHover))
}

// animOpacity smoothly fades an element's opacity (honors ReduceMotion cleanly
// since animFade marks NonMotion: true).
func animOpacity(el ui.Element, key string, target float32) ui.Element {
	return el.Opacity(el.AnimateTo(key, target, animFade))
}

// animPressScale applies subtle tactile press-down feedback (0.94 on press)
// to primary action controls without shifting layout.
func animPressScale(el ui.Element, key string, enabled bool) ui.Element {
	target := float32(1)
	if enabled && el.Pressed() {
		target = 0.94
	}
	s := el.AnimateTo(key, target, animPress)
	if s != 1 {
		el = el.Scale(s, s)
	}
	return el
}

// animChevron renders a right-pointing chevron that rotates smoothly 0° ↔ 90°
// around its center as disclosure state toggles, avoiding icon swaps and jitter.
func animChevron(c *ui.Context, open bool, size float32, col ui.Color) ui.Element {
	deg := float32(0)
	if open {
		deg = 90
	}
	ic := ui.Icon(c, icons.Chevron).Size(size, size).TextColor(col).Shrink(0)
	return ic.Rotate(ic.AnimateTo("rot", deg, animPop))
}

// animFlipChevron renders a downward chevron that flips smoothly 0° ↔ 180°
// when an attached dropdown/popover opens or closes.
func animFlipChevron(c *ui.Context, open bool, size float32, col ui.Color) ui.Element {
	deg := float32(0)
	if open {
		deg = 180
	}
	ic := ui.Icon(c, icons.ChevDown).Size(size, size).TextColor(col).Shrink(0)
	return ic.Rotate(ic.AnimateTo("rot", deg, animPop))
}
