package theme

import "sync/atomic"

// SwitchStyle chooses the physical geometry and visual treatment of toggle switches.
type SwitchStyle uint8

const (
	SwitchPill    SwitchStyle = iota // Filled rounded capsule + round knob (Sunbeam, Tern, Nuxt, Mint)
	SwitchFluent                     // WinUI 3: outlined hollow capsule when off, filled when on
	SwitchBox                        // Frostyard: sharp rectangular track + square thumb
	SwitchMD3                        // Material 3: tall pill, 2px outline off, growing thumb on
	SwitchMinimal                    // shadcn: stark monochrome bordered pill
)

// TabStyle chooses the active indicator style for tab strips and navigation rails.
type TabStyle uint8

const (
	TabPill      TabStyle = iota // Accent-tinted rounded pill with subtle rim (Sunbeam, Tern)
	TabUnderline                 // Flat tab with crisp bottom (or rail left) accent bar (Fluent 2, Nuxt)
	TabRail                      // Sharp bordered plate with left accent rail (Frostyard)
	TabTonalPill                 // Full-pill borderless tonal container (Material 3)
	TabElevated                  // Crisp lifted surface plate with border/shadow (shadcn, Mint)
)

// SegmentStyle chooses the geometry of segmented controls.
type SegmentStyle uint8

const (
	SegmentTray  SegmentStyle = iota // Recessed tray + lifted bordered chip (Sunbeam, Tern)
	SegmentLine                      // Rectangular strip + bottom accent underline (Fluent 2)
	SegmentBox                       // Sharp boxed strip + solid accent active segment (Frostyard)
	SegmentPill                      // Full-pill container + tonal/floating active pill (Material 3, Mint)
	SegmentClean                     // Crisp hairline track + elevated inverted/white chip (shadcn, Nuxt)
)

// Style holds the non-color control geometry, elevation, spacing, and widget
// archetype tokens for a design-system theme pack.
type Style struct {
	Pack string

	// Corner radii in DIPs.
	ModalRadius   float32
	CardRadius    float32
	ControlRadius float32
	PillRadius    float32
	BadgeRadius   float32

	// Borders & elevation.
	CardBorderWidth  float32 // 0 = borderless tonal elevation (Material 3)
	ControlBorderW   float32 // 0 = borderless tonal control
	ModalBorderW     float32
	CardShadowAlpha  float32 // 0 = flat; >0 = subtle drop shadow on cards
	ControlShadow    float32 // subtle lift on active chips / buttons / tabs
	BottomEdgeAccent bool    // WinUI 3 bottom edge emphasis on controls
	FlatChrome       bool    // flat architectural chrome with crisp hairlines

	// Built-in MyGo ui.Theme metrics.
	UISpacing      float32
	ScrollbarWidth float32
	SwitchWidth    float32
	SwitchHeight   float32
	UIFont         string // optional per-pack preferred UI font when user has no override

	// Control archetypes.
	Switch  SwitchStyle
	Tab     TabStyle
	Segment SegmentStyle
}

var (
	defaultStyle = StyleForPack("sunbeam")
	activeStyle  atomic.Pointer[Style]
)

func init() {
	s := defaultStyle
	activeStyle.Store(&s)
}

// StyleForPack returns the control-style specification for a design-system pack id.
// Unknown or classic theme packs fall back to Sunbeam's balanced flat editorial geometry.
func StyleForPack(pack string) Style {
	switch pack {
	case "fluent":
		return Style{
			Pack:             "fluent",
			ModalRadius:      8,
			CardRadius:       6,
			ControlRadius:    4,
			PillRadius:       4,
			BadgeRadius:      3,
			CardBorderWidth:  1,
			ControlBorderW:   1,
			ModalBorderW:     1,
			CardShadowAlpha:  0.22,
			ControlShadow:    0.14,
			BottomEdgeAccent: true,
			UISpacing:        3.75,
			ScrollbarWidth:   5,
			SwitchWidth:      40,
			SwitchHeight:     20,
			UIFont:           "Segoe UI Variable Text, Inter",
			Switch:           SwitchFluent,
			Tab:              TabUnderline,
			Segment:          SegmentLine,
		}
	case "frostyard":
		return Style{
			Pack:            "frostyard",
			ModalRadius:     4,
			CardRadius:      3,
			ControlRadius:   2,
			PillRadius:      2,
			BadgeRadius:     2,
			CardBorderWidth: 1,
			ControlBorderW:  1,
			ModalBorderW:    1,
			FlatChrome:      true,
			UISpacing:       3.25,
			ScrollbarWidth:  5,
			SwitchWidth:     36,
			SwitchHeight:    18,
			Switch:          SwitchBox,
			Tab:             TabRail,
			Segment:         SegmentBox,
		}
	case "md3":
		return Style{
			Pack:            "md3",
			ModalRadius:     28,
			CardRadius:      18,
			ControlRadius:   12,
			PillRadius:      999,
			BadgeRadius:     999,
			CardBorderWidth: 0,
			ControlBorderW:  0,
			ModalBorderW:    0,
			CardShadowAlpha: 0.20,
			ControlShadow:   0.12,
			UISpacing:       4.5,
			ScrollbarWidth:  6,
			SwitchWidth:     48,
			SwitchHeight:    28,
			Switch:          SwitchMD3,
			Tab:             TabTonalPill,
			Segment:         SegmentPill,
		}
	case "shadcn":
		return Style{
			Pack:            "shadcn",
			ModalRadius:     10,
			CardRadius:      8,
			ControlRadius:   6,
			PillRadius:      6,
			BadgeRadius:     4,
			CardBorderWidth: 1,
			ControlBorderW:  1,
			ModalBorderW:    1,
			CardShadowAlpha: 0.16,
			ControlShadow:   0.10,
			UISpacing:       3.75,
			ScrollbarWidth:  6,
			SwitchWidth:     36,
			SwitchHeight:    20,
			Switch:          SwitchMinimal,
			Tab:             TabElevated,
			Segment:         SegmentClean,
		}
	case "nuxt":
		return Style{
			Pack:            "nuxt",
			ModalRadius:     12,
			CardRadius:      10,
			ControlRadius:   6,
			PillRadius:      999,
			BadgeRadius:     5,
			CardBorderWidth: 1,
			ControlBorderW:  1,
			ModalBorderW:    1,
			CardShadowAlpha: 0.18,
			ControlShadow:   0.08,
			UISpacing:       4.0,
			ScrollbarWidth:  6,
			SwitchWidth:     36,
			SwitchHeight:    20,
			Switch:          SwitchPill,
			Tab:             TabUnderline,
			Segment:         SegmentClean,
		}
	case "mint":
		return Style{
			Pack:            "mint",
			ModalRadius:     20,
			CardRadius:      14,
			ControlRadius:   10,
			PillRadius:      999,
			BadgeRadius:     999,
			CardBorderWidth: 1,
			ControlBorderW:  1,
			ModalBorderW:    1,
			CardShadowAlpha: 0.24,
			ControlShadow:   0.14,
			UISpacing:       4.25,
			ScrollbarWidth:  7,
			SwitchWidth:     40,
			SwitchHeight:    22,
			Switch:          SwitchPill,
			Tab:             TabElevated,
			Segment:         SegmentPill,
		}
	case "tern":
		return Style{
			Pack:            "tern",
			ModalRadius:     16,
			CardRadius:      12,
			ControlRadius:   8,
			PillRadius:      8,
			BadgeRadius:     5,
			CardBorderWidth: 1,
			ControlBorderW:  1,
			ModalBorderW:    1,
			CardShadowAlpha: 0.30,
			ControlShadow:   0.10,
			UISpacing:       4.0,
			ScrollbarWidth:  6,
			SwitchWidth:     34,
			SwitchHeight:    20,
			Switch:          SwitchPill,
			Tab:             TabPill,
			Segment:         SegmentTray,
		}
	default:
		// Sunbeam (AstraFoundry) — warm flat editorial chrome.
		return Style{
			Pack:            "sunbeam",
			ModalRadius:     14,
			CardRadius:      8,
			ControlRadius:   6,
			PillRadius:      999,
			BadgeRadius:     4,
			CardBorderWidth: 1,
			ControlBorderW:  1,
			ModalBorderW:    1,
			FlatChrome:      true,
			UISpacing:       4.0,
			ScrollbarWidth:  6,
			SwitchWidth:     34,
			SwitchHeight:    20,
			Switch:          SwitchPill,
			Tab:             TabPill,
			Segment:         SegmentTray,
		}
	}
}

// Style returns the resolved theme's control style tokens.
func (t *Theme) Style() Style {
	if t == nil {
		return StyleForPack("sunbeam")
	}
	return StyleForPack(t.Pack)
}

// SetActivePack updates the process-wide active UI control style atomically
// (called on the UI thread at the start of each frame alongside SetTheme).
func SetActivePack(pack string) {
	s := StyleForPack(pack)
	if cur := activeStyle.Load(); cur != nil && cur.Pack == s.Pack {
		return
	}
	activeStyle.Store(&s)
}

// CurrentStyle returns the active control-style specification.
func CurrentStyle() Style {
	if p := activeStyle.Load(); p != nil {
		return *p
	}
	return defaultStyle
}
