package workspace

import (
	"time"

	"github.com/egoist/mygo/ui"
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
	animPop    = ui.Animation{Duration: 180 * time.Millisecond, Ease: ternEaseOut}
	animModal  = ui.Animation{Duration: 260 * time.Millisecond, Ease: ternEaseOut}
	animDrawer = ui.Animation{Duration: 300 * time.Millisecond, Ease: ternEaseDrawer}

	// Critically-damped snappy spring for sliding shared-element active plates
	// (tabs, sidebar nav, segmented toggles, rails, command palette selection).
	springSlide = ui.Animation{
		Spring: ui.SpringOptions{
			Duration: 260 * time.Millisecond,
			Bounce:   0.08,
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

// Keep motion presets referenced cleanly as interactive sites adopt them.
var (
	_ = animPress
	_ = animHover
)
