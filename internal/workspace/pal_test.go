package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/settings"
	"gotta/internal/theme"
)

func TestPaletteLayout(t *testing.T) {
	s := &settings.Store{}
	settings.SetCurrent(s)
	_ = s.Init(t.TempDir())
	defer close(s.Stop())
	w := &Workspace{NewPane: nil, Active: -1}
	w.paletteOpen = true
	w.pal.query = "split right"
	tt := ui.NewTester(func(c *ui.Context) {
		th := theme.Dark
		c.SetTheme(th.UI())
		Palette(c, w, th)
	}, 1100, 720)
	tt.Frame()
	r, ok := tt.Find("Split pane right")
	t.Logf("row at %v ok=%v", r, ok)
	img := tt.Image()
	// sample palette card bounds via non-bg pixel scan near top-center
	for _, p := range [][2]int{{550, 100}, {550, 200}, {800, 200}, {200, 200}} {
		t.Logf("px %v = %v", p, img.RGBAAt(p[0], p[1]))
	}
}
