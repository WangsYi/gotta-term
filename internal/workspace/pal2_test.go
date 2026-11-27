package workspace

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/settings"
	"gotta/internal/theme"
)

func TestPaletteImg(t *testing.T) {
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
	f, err := os.Create(filepath.Join(t.TempDir(), "pal-tester.png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, tt.Image()); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tx := range tt.Texts()[:min(8, len(tt.Texts()))] {
		t.Log(tx)
	}
}
