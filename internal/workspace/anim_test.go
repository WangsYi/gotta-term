package workspace

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The explorer slides in: frac eases 0→1 over ~200 ms, then back out.
func TestExplorerSlide(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.explorerOpen = true
	tt.Frame()
	e := w.Explorer()
	if e.frac > 0.5 {
		t.Fatalf("open frame already at %v — Jump did not seed", e.frac)
	}
	tt.Advance(300 * time.Millisecond)
	if e.frac < 0.99 {
		t.Fatalf("explorer did not finish sliding in: %v", e.frac)
	}
	w.explorerOpen = false
	tt.Frame() // retarget the channel to 0
	tt.Advance(100 * time.Millisecond)
	if e.frac >= 0.99 {
		t.Fatal("close did not start sliding out")
	}
	tt.Advance(300 * time.Millisecond)
	if e.frac > 0.02 {
		t.Fatalf("explorer did not finish sliding out: %v", e.frac)
	}
	// Reopen replays the slide.
	w.explorerOpen = true
	tt.Frame()
	if e.frac > 0.5 {
		t.Fatal("reopen did not restart the slide")
	}
}
