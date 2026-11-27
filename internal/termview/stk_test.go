package termview

import (
	"github.com/egoist/mygo/ui"
	"testing"
)

func TestStickyReal(t *testing.T) {
	p, _ := newPane(t)
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 1100, 720)
	waitPrompt(t, p, tt)
	b := runCmd(t, p, tt, "1..40 | % { echo \"row-$_\" }")
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	p.ScrollY(180)
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	t.Logf("tops=%v bots=%v scrollY=%v listH=%v sticky=%v",
		p.blockTops[b], p.blockBottoms[b], p.scroll.Y, p.listH.Bounds(nil), p.sticky)
	sb := p.stickyBlock()
	if sb != b {
		t.Fatalf("stickyBlock=%v", sb)
	}
	texts := tt.Texts()
	t.Logf("%v", texts)
}
