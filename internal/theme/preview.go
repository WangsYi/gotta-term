package theme

import (
	"bytes"
	"image"
	"image/color"
	"os"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

// Theme cards in Settings show a background thumbnail, not the full-size
// backdrop. Decoding large background images on the UI thread stalls the
// first settings frame, so thumbnails are built in the background:
// Preview answers nil until one is ready and the caller repaints.

const (
	previewW, previewH = 240, 112
)

var (
	previewMu      sync.Mutex
	previewCache   = map[string]*ui.Bitmap{}
	previewPending = map[string]bool{}
)

// Preview returns the theme's background, box-filtered down to a card
// thumbnail. settled reports whether the build is over: false means
// "still working, ask again later", true with a nil bitmap means the
// theme has no bundled image (or it failed to decode).
func Preview(name string) (b *ui.Bitmap, settled bool) {
	if name == "" {
		return nil, true
	}
	previewMu.Lock()
	if b, ok := previewCache[name]; ok {
		previewMu.Unlock()
		return b, true
	}
	start := !previewPending[name]
	previewPending[name] = true
	previewMu.Unlock()
	if start {
		go buildInto(name)
	}
	return nil, false
}

// buildInto decodes one thumbnail on the calling goroutine and settles
// the name Preview marked pending (a nil bitmap included).
func buildInto(name string) {
	b := buildPreview(name)
	previewMu.Lock()
	previewCache[name] = b
	delete(previewPending, name)
	previewMu.Unlock()
}

// WarmPreviews builds every built-in theme's thumbnail before the user
// opens Settings. One at a time, and only after the first frames: a
// burst of decodes at startup would just move the stutter.
func WarmPreviews() {
	go func() {
		time.Sleep(1200 * time.Millisecond)
		for _, d := range All() {
			if d.Image == "" {
				continue
			}
			previewMu.Lock()
			_, done := previewCache[d.Image]
			pending := previewPending[d.Image]
			if !done && !pending {
				previewPending[d.Image] = true
			}
			previewMu.Unlock()
			if !done && !pending {
				buildInto(d.Image)
			}
		}
	}()
}

func buildPreview(path string) *ui.Bitmap {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	return ui.NewBitmap(thumbnail(img, previewW, previewH))
}

// thumbnail box-filters src down to w×h. Averaging a whole 1080p block
// per pixel costs ~60 ms a card — the sampler takes four points inside
// the block instead, which a 240-pixel-wide card can't tell apart.
func thumbnail(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	dx, dy := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy0 := b.Min.Y + y*dy/h
		sy1 := b.Min.Y + (y+1)*dy/h - 1
		if sy1 < sy0 {
			sy1 = sy0
		}
		if sy1 >= b.Max.Y {
			sy1 = b.Max.Y - 1
		}
		for x := 0; x < w; x++ {
			sx0 := b.Min.X + x*dx/w
			sx1 := b.Min.X + (x+1)*dx/w - 1
			if sx1 < sx0 {
				sx1 = sx0
			}
			if sx1 >= b.Max.X {
				sx1 = b.Max.X - 1
			}
			var r, g, bl, a uint64
			for _, pt := range [4][2]int{{sx0, sy0}, {sx1, sy0}, {sx0, sy1}, {sx1, sy1}} {
				cr, cg, cb, ca := src.At(pt[0], pt[1]).RGBA()
				r, g, bl, a = r+uint64(cr), g+uint64(cg), bl+uint64(cb), a+uint64(ca)
			}
			dst.SetRGBA(x, y, color.RGBA{
				R: uint8(r / 4 >> 8),
				G: uint8(g / 4 >> 8),
				B: uint8(bl / 4 >> 8),
				A: uint8(a / 4 >> 8),
			})
		}
	}
	return dst
}
