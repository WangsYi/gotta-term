package workspace

import (
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"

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
	animHover  = ui.Animation{Duration: 160 * time.Millisecond, Ease: ternEase}
	animPop    = ui.Animation{Duration: 160 * time.Millisecond, Ease: ternEaseOut}
	animModal  = ui.Animation{Duration: 240 * time.Millisecond, Ease: ternEaseOut}
	animDrawer = ui.Animation{Duration: 320 * time.Millisecond, Ease: ternEaseDrawer}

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
	navActiveMatchKey struct{}
	tabActiveMatchKey struct{}
	nsModeMatchKey    struct{}
	envRailMatchKey     struct{}
	palSelMatchKey      struct{}
	settingsNavMatchKey struct{}
)

// matchPlate returns an ElementTransition that smoothly glides an active
// selection plate in position, size, and color between elements sharing key.
func matchPlate(key any) ui.ElementTransition {
	return ui.ElementTransition{
		Animation: &springSlide,
		Match:     key,
	}
}

// sheetTransition returns a smooth vertical collapse + fade transition for
// inline expandable drawers/pickers (matching Tern's sheet rhythm).
func sheetTransition() ui.ElementTransition {
	return ui.ElementTransition{
		Animation: &animDrawer,
		Enter:     &ui.Motion{Collapse: true, Opacity: 0, Y: -6},
		Exit:      &ui.Motion{Collapse: true, Opacity: 0, Y: -6},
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

// Keep motion presets referenced cleanly as interactive sites adopt them.
var _ = animPress
