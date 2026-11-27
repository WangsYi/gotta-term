package fonts

import (
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

// The system's font families, as Choices offers them.
var systemFonts struct {
	mu    sync.Mutex
	mono  []string // monospaced families, sorted without regard to case
	other []string // the rest, sorted the same way
	ready bool
}

var warm struct {
	once sync.Once
	done chan struct{}
}

// Warm lists the system's font families in the background. The first
// FontFamilies call walks the whole font collection, tens of milliseconds
// with hundreds of fonts installed, too long to hold up a frame: the app
// calls this at startup and Choices reports the list once it is there.
func Warm() {
	warm.once.Do(func() {
		warm.done = make(chan struct{})
		go func() {
			families := ui.FontFamilies()
			var mono, other []string
			for _, f := range families {
				if f.Name == "" || strings.EqualFold(f.Name, Family) {
					continue
				}
				if f.Monospaced {
					mono = append(mono, f.Name)
				} else {
					other = append(other, f.Name)
				}
			}
			sortNames(mono)
			sortNames(other)
			systemFonts.mu.Lock()
			systemFonts.mono, systemFonts.other = mono, other
			systemFonts.ready = true
			systemFonts.mu.Unlock()
			close(warm.done)
		}()
	})
}

// Listed returns a channel closed once Warm's listing finished, which a
// pane can wait on to repaint with the families.
func Listed() <-chan struct{} {
	Warm()
	return warm.done
}

// Ready reports whether Warm's listing finished.
func Ready() bool {
	Warm()
	systemFonts.mu.Lock()
	defer systemFonts.mu.Unlock()
	return systemFonts.ready
}

// Choices returns the families a terminal font picker offers: the bundled
// Family first, then the system's monospaced families, then the others.
// A proportional font breaks a terminal's columns, so it comes last but
// stays choosable. The first call lists the system's fonts if Warm was
// never called, and the returned slice is fresh and safe to keep.
func Choices() []string {
	Warm()
	systemFonts.mu.Lock()
	mono, other := systemFonts.mono, systemFonts.other
	systemFonts.mu.Unlock()
	out := make([]string, 0, 1+len(mono)+len(other))
	out = append(out, Family)
	out = append(out, mono...)
	return append(out, other...)
}

// UIChoices returns the families a UI font picker offers: defaultLabel
// first (representing the platform default stack), then proportional UI
// families, then the bundled and system monospaced families.
func UIChoices(defaultLabel string) []string {
	Warm()
	systemFonts.mu.Lock()
	mono, other := systemFonts.mono, systemFonts.other
	systemFonts.mu.Unlock()
	out := make([]string, 0, 2+len(other)+len(mono))
	if defaultLabel != "" {
		out = append(out, defaultLabel)
	}
	out = append(out, other...)
	out = append(out, Family)
	return append(out, mono...)
}

func sortNames(names []string) {
	slices.SortFunc(names, func(a, b string) int {
		if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
}
