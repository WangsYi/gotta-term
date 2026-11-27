package theme

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The settings grid asks for a card preview every frame; the build must
// happen off that path and settle: a nil bitmap that never settles
// would repaint the page forever.
func TestPreviewSettles(t *testing.T) {
	imgPath := filepath.Join(t.TempDir(), "bg.png")
	src := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 32, G: 96, B: 160, A: 255})
		}
	}
	f, err := os.Create(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, src); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	if b := waitPreview(t, imgPath); b == nil {
		t.Fatalf("%s: no preview built", imgPath)
	} else if w, h := b.Size(); w != previewW || h != previewH {
		t.Fatalf("preview is %dx%d, want %dx%d", w, h, previewW, previewH)
	}

	// A theme whose image path is missing settles with no bitmap: the card
	// falls back to its gradient and the page stops repainting.
	if b := waitPreview(t, filepath.Join(t.TempDir(), "no_such_asset_xyz.png")); b != nil {
		t.Fatal("a missing asset produced a bitmap")
	}
	// An anonymous theme asks for nothing at all.
	if b, settled := Preview(""); b != nil || !settled {
		t.Fatalf("empty name: %v %v", b, settled)
	}
}

func waitPreview(t *testing.T, name string) *ui.Bitmap {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if b, settled := Preview(name); settled {
			return b
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s: the preview never settled", name)
	return nil
}
