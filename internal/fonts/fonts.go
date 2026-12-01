// Package fonts embeds the bundled Plus Jakarta Sans UI font (SIL OFL 1.1),
// the bundled Hack monospace font, and a symbol-only subset of a Nerd Font
// for the prompt glyphs Hack lacks, registering them under
// "Plus Jakarta Sans", "Hack", and "Gotta Symbols". See
// LICENSE-PLUS-JAKARTA-SANS.md (Plus Jakarta Sans, SIL OFL 1.1), LICENSE.md
// (Bitstream Vera + Hack license), and LICENSE-SYMBOLS.md (Nerd Fonts,
// Cascadia Code, SIL OFL 1.1).
package fonts

import (
	_ "embed"
	"sync"

	"github.com/egoist/mygo/ui"
)

//go:embed PlusJakartaSans-Regular.ttf
var uiRegular []byte

//go:embed PlusJakartaSans-Italic.ttf
var uiItalic []byte

//go:embed PlusJakartaSans-Medium.ttf
var uiMedium []byte

//go:embed PlusJakartaSans-SemiBold.ttf
var uiSemiBold []byte

//go:embed PlusJakartaSans-Bold.ttf
var uiBold []byte

//go:embed Hack-Regular.ttf
var regular []byte

//go:embed Hack-Bold.ttf
var bold []byte

//go:embed Hack-Italic.ttf
var italic []byte

//go:embed Hack-BoldItalic.ttf
var boldItalic []byte

//go:embed GottaSymbols.ttf
var symbols []byte

//go:embed LICENSE-PLUS-JAKARTA-SANS.md
var PlusJakartaSansLicense string

//go:embed LICENSE.md
var License string

//go:embed LICENSE-SYMBOLS.md
var SymbolsLicense string

// UIPrimary is the registered name of the bundled proportional UI font.
const UIPrimary = "Plus Jakarta Sans"

// Family is the registered name of the bundled monospace font.
const Family = "Hack"

// Symbols is the family of the prompt-glyph font: the Powerline and Nerd
// icon codepoints Hack has no glyphs for. It rides after Family in a
// font stack, so only the glyphs the main font lacks come from it.
const Symbols = "Gotta Symbols"

// Stack is the terminal's font stack: the monospace face first, the
// prompt glyphs for what it lacks.
const Stack = Family + ", " + Symbols

// UIFamily is the UI's default font family: bundled Plus Jakarta Sans for
// Latin and numeric UI typography with native platform and CJK fallback.
const UIFamily = DefaultUIFamily

var once sync.Once

// Register installs Plus Jakarta Sans, Hack, and Gotta Symbols with
// ui.RegisterFont. Safe to call repeatedly.
func Register() {
	once.Do(func() {
		for _, d := range [][]byte{uiRegular, uiItalic, uiMedium, uiSemiBold, uiBold} {
			_ = ui.RegisterFont(d, UIPrimary)
		}
		for _, d := range [][]byte{regular, bold, italic, boldItalic} {
			_ = ui.RegisterFont(d, Family)
		}
		_ = ui.RegisterFont(symbols, Symbols)
	})
}
