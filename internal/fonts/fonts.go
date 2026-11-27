// Package fonts embeds the bundled Hack font, and a symbol-only subset
// of a Nerd Font for the prompt glyphs Hack lacks, and registers them
// under the family names "Hack" and "Gotta Symbols". See LICENSE.md
// (Bitstream Vera + Hack license) and LICENSE-SYMBOLS.md (Nerd Fonts,
// Cascadia Code, SIL OFL 1.1).
package fonts

import (
	_ "embed"
	"sync"

	"github.com/egoist/mygo/ui"
)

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


//go:embed LICENSE.md
var License string

//go:embed LICENSE-SYMBOLS.md
var SymbolsLicense string

// Family is the registered name of the font.
const Family = "Hack"

// Symbols is the family of the prompt-glyph font: the Powerline and Nerd
// icon codepoints Hack has no glyphs for. It rides after Family in a
// font stack, so only the glyphs the main font lacks come from it.
const Symbols = "Gotta Symbols"

// Stack is the terminal's font stack: the monospace face first, the
// prompt glyphs for what it lacks.
const Stack = Family + ", " + Symbols

// UIFamily is the UI's default font family, matching Windows Terminal /
// WinUI 3 native system UI typography with CJK fallback.
const UIFamily = DefaultUIFamily

var once sync.Once

// Register installs Hack with ui.RegisterFont. Safe to call repeatedly.
func Register() {
	once.Do(func() {
		for _, d := range [][]byte{regular, bold, italic, boldItalic} {
			_ = ui.RegisterFont(d, Family)
		}
		_ = ui.RegisterFont(symbols, Symbols)
	})
}
