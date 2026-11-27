package editorpane

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/vfs"
)

func waitLog(t *testing.T, lv *logView, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		lv.drain()
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

// waitPaneOpen drains async remote opens until the active file filled.
func waitPaneOpen(t *testing.T, p *Pane) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p.drainOpens()
		if f := p.Active(); f == nil || !f.Loading {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("remote open never landed")
}

func TestDecodeLog(t *testing.T) {
	ls, os, end := decodeLog([]byte("aa\nbb\ncc"), 100, false)
	if len(ls) != 2 || ls[0] != "aa" || ls[1] != "bb" {
		t.Fatalf("lines %v", ls)
	}
	if os[1] != 103 || end != 106 {
		t.Fatalf("offs %v end %d", os, end)
	}
	// At EOF the tail line counts; CRLF strips.
	ls, _, end = decodeLog([]byte("x\r\ny"), 0, true)
	if len(ls) != 2 || ls[0] != "x" || ls[1] != "y" || end != 4 {
		t.Fatalf("eof lines %v end %d", ls, end)
	}
}

func TestScanLog(t *testing.T) {
	m := &vfs.MemFS{Files: map[string][]byte{}, Dirs: map[string][]vfs.Entry{}, Mtime: map[string]time.Time{}}
	body := strings.Repeat("a", 1000) + "needle" + strings.Repeat("b", 1000)
	m.Files["/f"] = []byte(body)
	alive := func() bool { return true }
	off, found, err := scanLog(m, "/f", int64(len(body)), []byte("needle"), false, 0, true, alive)
	if err != nil || !found || off != 1000 {
		t.Fatalf("fwd %d %v %v", off, found, err)
	}
	off, found, _ = scanLog(m, "/f", int64(len(body)), []byte("needle"), true, 0, true, alive)
	if !found || off != 1000 {
		t.Fatalf("insens %d %v", off, found)
	}
	// Backward finds the match before start.
	off, found, _ = scanLog(m, "/f", int64(len(body)), []byte("needle"), false, int64(len(body)), false, alive)
	if !found || off != 1000 {
		t.Fatalf("bwd %d %v", off, found)
	}
	// And nothing when the query isn't there.
	if _, found, _ = scanLog(m, "/f", int64(len(body)), []byte("zzz"), false, 0, true, alive); found {
		t.Fatal("found absent needle")
	}
}

// A needle straddling the scan-chunk boundary still matches — the
// reads overlap by the needle's length.
func TestScanLogBoundary(t *testing.T) {
	m := &vfs.MemFS{Files: map[string][]byte{}, Dirs: map[string][]vfs.Entry{}, Mtime: map[string]time.Time{}}
	pat := "XXNEEDLEXX"
	m.Files["/f"] = []byte(strings.Repeat("a", scanChunk-4) + pat + "tail")
	off, found, _ := scanLog(m, "/f", int64(len(m.Files["/f"])), []byte(pat), false, 0, true, func() bool { return true })
	if !found || off != int64(scanChunk-4) {
		t.Fatalf("boundary %d %v", off, found)
	}
}

func memLog(t *testing.T, size int) (*logView, *vfs.MemFS) {
	t.Helper()
	m := &vfs.MemFS{Files: map[string][]byte{}, Dirs: map[string][]vfs.Entry{}, Mtime: map[string]time.Time{}}
	var sb strings.Builder
	for sb.Len() < size {
		sb.WriteString("log line 0123456789abcdef\n")
	}
	m.Files["/big.log"] = []byte(sb.String())
	return newLogView(m, "/big.log", int64(sb.Len()), nil), m
}

// The first load fills the window; ensure() extends as the view
// scrolls down and prepends going back up.
func TestLogViewFlow(t *testing.T) {
	lv, _ := memLog(t, 4*logChunk)
	waitLog(t, lv, func() bool { return len(lv.lines) > 0 }, "first load")
	end0 := lv.end
	lv.ensure(0, len(lv.lines)-5) // near the bottom → append
	waitLog(t, lv, func() bool { return lv.end > end0 }, "append")
	off0 := lv.off
	lv.ensure(0, 10) // near the top → prepend
	waitLog(t, lv, func() bool { return lv.off < off0 || lv.off == 0 }, "prepend")
	if lv.off != 0 {
		t.Fatalf("prepend off %d", lv.off)
	}
}

// A search hit jumps the window to it; n continues from there.
func TestLogViewSearch(t *testing.T) {
	lv, m := memLog(t, 3*logChunk)
	waitLog(t, lv, func() bool { return len(lv.lines) > 0 }, "first load")
	// A needle past the loaded window.
	hitAt := int64(len(m.Files["/big.log"]) - 100)
	m.Files["/big.log"] = append(m.Files["/big.log"][:hitAt], append([]byte("FINDME\n"), m.Files["/big.log"][hitAt:]...)...)
	lv.size = int64(len(m.Files["/big.log"]))
	lv.query = "findme"
	lv.search(0, true)
	waitLog(t, lv, func() bool { return lv.cur == hitAt }, "hit")
	waitLog(t, lv, func() bool {
		for _, o := range lv.loffs {
			if o <= hitAt && o+200 > hitAt {
				return true
			}
		}
		return false
	}, "window at hit")
	if lv.scrollRow < 0 {
		t.Fatal("no reveal queued")
	}
}

// Follow: a grown file extends the window toward the new end.
func TestLogViewFollow(t *testing.T) {
	lv, m := memLog(t, logChunk)
	waitLog(t, lv, func() bool { return len(lv.lines) > 0 && lv.end > 0 }, "first load")
	lv.follow = true
	m.Files["/big.log"] = append(m.Files["/big.log"], []byte("new line at the tail\n")...)
	lv.pollAt = time.Now().Add(-time.Hour) // force the tick
	lv.tick()
	waitLog(t, lv, func() bool { return lv.size > int64(logChunk) }, "stat")
	waitLog(t, lv, func() bool {
		for _, l := range lv.lines {
			if strings.Contains(l, "new line at the tail") {
				return true
			}
		}
		return false
	}, "tail line")
}

// Over maxOpenSize opens the paged kind rather than refusing.
func TestOpenLargeFile(t *testing.T) {
	p := New(nil)
	var sb strings.Builder
	for sb.Len() < maxOpenSize+1<<20 {
		sb.WriteString("payload line\n")
	}
	m := &vfs.MemFS{Files: map[string][]byte{"/big.log": []byte(sb.String())}, Dirs: map[string][]vfs.Entry{}, Mtime: map[string]time.Time{}}
	if err := p.OpenFileFS(m, "/big.log", 0, 0); err != nil {
		t.Fatal(err)
	}
	waitPaneOpen(t, p)
	f := p.Active()
	if f == nil || f.Kind != fileLog || f.Log == nil {
		t.Fatalf("kind %v", f)
	}
	if f.Buf != nil {
		t.Fatal("big file loaded a buffer")
	}
}

// Long log lines expose a horizontal scroll width even at wide/maximized views.
func TestLogViewHorizontalScroll(t *testing.T) {
	longLine := strings.Repeat("X", 400) + "\n"
	m := &vfs.MemFS{
		Files: map[string][]byte{"/wide.log": []byte(longLine + "short\n")},
		Dirs:  map[string][]vfs.Entry{},
		Mtime: map[string]time.Time{},
	}
	p := New(nil)
	p.files = append(p.files, &File{
		Path: "/wide.log",
		FS:   m,
		Kind: fileLog,
		Size: int64(len(m.Files["/wide.log"])),
		Log:  newLogView(m, "/wide.log", int64(len(m.Files["/wide.log"])), p.invalidate),
	})
	p.active = 0
	waitLog(t, p.Active().Log, func() bool { return len(p.Active().Log.lines) > 0 }, "log load")
	if p.Active().Log.maxCols != 400 {
		t.Fatalf("maxCols = %d, want 400", p.Active().Log.maxCols)
	}
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 1920, 1080)
	tt.Frame()
	before, ok := tt.Find(strings.Repeat("X", 400))
	if !ok {
		t.Fatalf("long log line not rendered: %v", tt.Texts())
	}
	tt.Scroll(500, 200, 200, 0)
	tt.Frame()
	after, _ := tt.Find(strings.Repeat("X", 400))
	if after.X >= before.X {
		t.Fatalf("horizontal scroll did not shift log line: before=%v after=%v", before.X, after.X)
	}
}
