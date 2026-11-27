package termview

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// scrollPumpConn is a terminal conn that drains writes and lets the test
// push output in.
type scrollPumpConn struct {
	pr *io.PipeReader
	pw *io.PipeWriter
}

func newScrollPump() *scrollPumpConn {
	pr, pw := io.Pipe()
	return &scrollPumpConn{pr: pr, pw: pw}
}
func (c *scrollPumpConn) Read(p []byte) (int, error)  { return c.pr.Read(p) }
func (c *scrollPumpConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *scrollPumpConn) Close() error                { return c.pr.Close() }

// codexFrame is one full-screen TUI redraw, the stream codex/ink emit on
// every scroll tick: alt-screen enter, cursor home, styled rows.
func codexFrame(cols, rows int, tick int) string {
	var b strings.Builder
	b.WriteString("\x1b[H")
	for r := 0; r < rows; r++ {
		fmt.Fprintf(&b, "\x1b[%d;1H\x1b[36m%4d\x1b[0m · codex thinking about tokens %4d \x1b[35m(%d)\x1b[0m", r+1, r, tick, r)
	}
	return b.String()
}

// A scroll frame repaints every visible row; this counts the garbage
// each frame makes so we can see which layer churns.
func TestScrollFrameAllocs(t *testing.T) {
	conn := newScrollPump()
	term, err := terminal.New(terminal.Options{Conn: conn, Scrollback: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill() }, 1100, 720)
	tt.Frame()
	// Fill scrollback, then settle.
	for i := 0; i < 300; i++ {
		_, _ = conn.pw.Write([]byte(codexFrame(160, 50, i)))
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		break // drain frames until the conn's reader sees quiet
	}
	for i := 0; i < 40; i++ {
		tt.Frame()
	}
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	const frames = 120
	for i := 0; i < frames; i++ {
		dy := float32(-33)
		if i%2 == 1 {
			dy = 33
		}
		tt.Wheel(500, 300, 0, dy)
		tt.Frame()
	}
	runtime.ReadMemStats(&m1)
	delta := m1.TotalAlloc - m0.TotalAlloc
	t.Logf("%d scroll frames: %.1f KB alloc, %.1f KB/frame, %d mallocs/frame",
		frames, float64(delta)/1024, float64(delta)/1024/frames,
		(m1.Mallocs-m0.Mallocs)/frames)
}

// Codex's scroll is a full-screen redraw per wheel tick — the churn is
// in feeding+painting new content, not the scroll offset itself.
func TestRedrawFrameAllocs(t *testing.T) {
	conn := newScrollPump()
	term, err := terminal.New(terminal.Options{Conn: conn, Scrollback: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill() }, 1100, 720)
	tt.Frame()
	for i := 0; i < 20; i++ {
		_, _ = conn.pw.Write([]byte(codexFrame(160, 50, i)))
	}
	for i := 0; i < 10; i++ {
		tt.Frame()
	}
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	old := runtime.MemProfileRate
	runtime.MemProfileRate = 1
	if cf, err := os.Create(filepath.Join("..", "..", "test-artifacts", "cpu.pprof")); err == nil {
		_ = pprof.StartCPUProfile(cf)
	}
	const frames = 60
	start := time.Now()
	for i := 0; i < frames; i++ {
		_, _ = conn.pw.Write([]byte(codexFrame(160, 50, i)))
		tt.Frame()
	}
	pprof.StopCPUProfile()
	runtime.MemProfileRate = old
	if f, err := os.Create(filepath.Join("..", "..", "test-artifacts", "allocs.pprof")); err == nil {
		_ = pprof.Lookup("allocs").WriteTo(f, 0)
		f.Close()
	}
	runtime.ReadMemStats(&m1)
	delta := m1.TotalAlloc - m0.TotalAlloc
	t.Logf("%d redraw frames: %.1f KB alloc, %.1f KB/frame, %d mallocs/frame, %v total",
		frames, float64(delta)/1024, float64(delta)/1024/frames,
		(m1.Mallocs-m0.Mallocs)/frames, time.Since(start))
}
