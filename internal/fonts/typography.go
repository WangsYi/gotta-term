package fonts

import (
	"math"
	"strings"
	"sync/atomic"
)

const (
	// Windows Terminal default is 12pt = 16 DIPs at 96 DPI (12 * 96 / 72).
	DefaultTerminalSize       float32 = 16
	DefaultTerminalLineHeight float32 = 1.0

	// Code editor / diff / log / hex monospace defaults.
	DefaultEditorSize       float32 = 14
	DefaultEditorLineHeight float32 = 1.45

	// Independent structured conversation body font size in DIPs (matches SizeItem).
	DefaultChatSize float32 = SizeItem

	// Native 100% scale; OS DPI and OS Accessibility TextScale apply natively.
	DefaultUITextScale float32 = 1.0
	DefaultUIZoom      float32 = 1.0

	// WinUI 3 / Fluent-aligned UI typography ramp in DIPs.
	SizeBadge    float32 = 11 // count chips, agent status words, RO tag, tiny markers
	SizeCaption  float32 = 12 // WinUI Caption: hints, footers, metadata, section captions
	SizeItem     float32 = 13 // dense list/tree rows, tab titles, file tabs
	SizeBody     float32 = 14 // WinUI Body & MyGo Theme.FontSize: labels, menus, dialogs, palette
	SizeSubtitle float32 = 16 // dialog titles, section headings, palette search input
	SizeTitle    float32 = 24 // settings page title
	SizeDisplay  float32 = 28 // About page brand header

	// Settings input bounds.
	MinTerminalSize float64 = 8
	MaxTerminalSize float64 = 36
	MinEditorSize   float64 = 8
	MaxEditorSize   float64 = 36
	MinChatSize     float64 = 10
	MaxChatSize     float64 = 28
	MinLineHeight   float64 = 0.8
	MaxLineHeight   float64 = 2.5
	MinUITextScale  float64 = 0.8
	MaxUITextScale  float64 = 1.6
	MinUIZoom       float64 = 0.75
	MaxUIZoom       float64 = 2.0
)

// PtToDIP converts typographic points (1/72 in) to 96-DPI DIPs (1/96 in).
func PtToDIP(pt float32) float32 { return pt * 96 / 72 }

var (
	textScaleBits atomic.Uint32
	chatSizeBits  atomic.Uint32
)

func init() {
	textScaleBits.Store(math.Float32bits(DefaultUITextScale))
	chatSizeBits.Store(math.Float32bits(DefaultChatSize))
}

// SetTextScale sets the UI text scale multiplier (clamped to [0.75, 2],
// defaulting to DefaultUITextScale for <=0 or NaN).
func SetTextScale(z float32) {
	if z <= 0 || math.IsNaN(float64(z)) {
		z = DefaultUITextScale
	}
	textScaleBits.Store(math.Float32bits(min(max(z, 0.75), 2)))
}

// TextScale returns the current UI text scale multiplier.
func TextScale() float32 { return math.Float32frombits(textScaleBits.Load()) }

// Scale multiplies a UI font size by TextScale.
func Scale(size float32) float32 { return size * TextScale() }

// SetChatFontSize sets the independent conversation body font size in DIPs
// (clamped to [MinChatSize, MaxChatSize], defaulting to DefaultChatSize for <=0 or NaN).
func SetChatFontSize(sz float32) {
	if sz <= 0 || math.IsNaN(float64(sz)) {
		sz = DefaultChatSize
	}
	chatSizeBits.Store(math.Float32bits(min(max(sz, float32(MinChatSize)), float32(MaxChatSize))))
}

// ChatFontSize returns the current independent conversation body font size in DIPs.
func ChatFontSize() float32 { return math.Float32frombits(chatSizeBits.Load()) }

// ChatScale scales a conversation content size proportionally to ChatFontSize
// (relative to DefaultChatSize) and multiplies by TextScale.
func ChatScale(size float32) float32 {
	return Scale(size * (ChatFontSize() / DefaultChatSize))
}

// MonoFamily returns the primary monospace family name, falling back to
// the bundled Family when name is empty.
func MonoFamily(name string) string {
	if name = strings.TrimSpace(name); name != "" {
		return name
	}
	return Family
}

// MonoStack returns the monospace font stack with the bundled prompt-symbol
// font appended for glyphs the primary face lacks.
func MonoStack(name string) string {
	fam := MonoFamily(name)
	for _, part := range strings.Split(fam, ",") {
		if strings.EqualFold(strings.TrimSpace(part), Symbols) {
			return fam
		}
	}
	return fam + ", " + Symbols
}

// UIStack returns the UI font stack, preferring name when non-empty and
// appending PlatformUIFallback for CJK and symbol fallback.
func UIStack(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, UIPrimary) {
		return DefaultUIFamily
	}
	if strings.Contains(strings.ToLower(name), strings.ToLower(PlatformUIFallback)) {
		return name
	}
	return name + ", " + PlatformUIFallback
}
