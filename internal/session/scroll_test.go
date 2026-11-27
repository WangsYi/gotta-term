package session

import (
	"image"
	"io"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// glyphPx counts pixels unlike the background in an image region.
func glyphPx(img image.Image, x0, y0, x1, y1 int) int {
	n := 0
	for y := y0; y < y1 && y < img.Bounds().Dy(); y++ {
		for x := x0; x < x1 && x < img.Bounds().Dx(); x++ {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			if int(cr>>8)+int(cg>>8)+int(cb>>8) > 90 {
				n++
			}
		}
	}
	return n
}

// TestShrinkKeepsContent guards the fix for the real-GUI blank row:
// output ends with the cursor on the row below; Block.finish feeds
// ESC[H first so that when the finished block's view shrinks to
// DisplayRows, the terminal keeps the content row on screen rather than
// pushing it into scrollback for a blank-looking block.
func TestShrinkKeepsContent(t *testing.T) {
	pr, pw := io.Pipe()
	conn := &blockConn{sess: &Session{}}
	conn.pr = pr
	conn.pw = pw
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	pw.Write([]byte("hello-warp\r\n"))
	time.Sleep(300 * time.Millisecond)
	term.Feed([]byte("\x1b[H\x1b[?25l")) // what Block.finish feeds
	term.Resize(120, 1)
	time.Sleep(200 * time.Millisecond)

	tt := ui.NewTester(func(c *ui.Context) {
		terminal.View(c, term).FillWidth().Height(24)
	}, 600, 60)
	img := tt.Image()
	if img == nil {
		t.Fatal("no image")
	}
	if got := glyphPx(img, 0, 0, 400, 30); got <= 30 {
		t.Fatalf("homed+shrunk render painted %d px — content lost", got)
	}
}
