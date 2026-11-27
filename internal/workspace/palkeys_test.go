package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPaletteKeys(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.OpenPalette()
	tt.Frame()
	if len(w.pal.items) == 0 {
		t.Fatal("no items")
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if w.pal.idx != 1 {
		t.Fatalf("Down did not move selection: idx=%d", w.pal.idx)
	}
}
