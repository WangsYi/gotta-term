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

func TestDecodeLogLongSingleLine(t *testing.T) {
	// A minified/single-line chunk larger than maxLogLineBytes with multi-byte
	// UTF-8 runes still emits displayable slices on rune boundaries.
	body := strings.Repeat("你", maxLogLineBytes)
	ls, offs, end := decodeLog([]byte(body), 0, false)
	if len(ls) == 0 || end <= 0 {
		t.Fatalf("expected non-empty split lines for long single-line input, got len=%d end=%d", len(ls), end)
	}
	if offs[0] != 0 {
		t.Fatalf("offs[0] = %d, want 0", offs[0])
	}
	for i, s := range ls {
		if len(s) > maxLogLineBytes {
			t.Fatalf("line %d exceeds maxLogLineBytes: %d", i, len(s))
		}
	}
}

// virtualBigFS simulates a 4 GiB file without allocating RAM or disk space.
type virtualBigFS struct {
	vfs.MemFS
	size int64
}

func (v *virtualBigFS) Local() bool { return true }
func (v *virtualBigFS) Abs(p string) (string, error) {
	return p, nil
}
func (v *virtualBigFS) Clean(p string) string { return p }
func (v *virtualBigFS) Base(p string) string  { return "giant.log" }
func (v *virtualBigFS) Dir(p string) string   { return "/" }
func (v *virtualBigFS) Stat(p string) (vfs.Entry, error) {
	return vfs.Entry{Name: "giant.log", Size: v.size}, nil
}
func (v *virtualBigFS) ReadRange(p string, off, n int64) ([]byte, error) {
	if off >= v.size {
		return nil, nil
	}
	if off+n > v.size {
		n = v.size - off
	}
	const rec = "0123456789abcdef0123456789abcde\n" // 32 bytes
	out := make([]byte, n)
	for i := int64(0); i < n; i++ {
		out[i] = rec[(off+i)%int64(len(rec))]
	}
	return out, nil
}

func TestLogViewMultiGBSparseSeekAndInstantOpen(t *testing.T) {
	const fourGB = int64(4) << 30
	if got := humanSize(fourGB); got != "4.0 GB" {
		t.Fatalf("humanSize(4 GiB) = %q, want 4.0 GB", got)
	}
	if got := humanSize(int64(2) << 40); got != "2.0 TB" {
		t.Fatalf("humanSize(2 TiB) = %q, want 2.0 TB", got)
	}

	fsys := &virtualBigFS{size: fourGB}
	p := New(nil)
	t0 := time.Now()
	if err := p.OpenFileFS(fsys, "/giant.log", 0, 0); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(t0); elapsed > 200*time.Millisecond {
		t.Fatalf("4 GiB file open took %v, expected instant open (<200ms)", elapsed)
	}
	f := p.Active()
	if f == nil || f.Kind != fileLog || f.Log == nil {
		t.Fatalf("expected fileLog for 4 GiB file, got %+v", f)
	}
	lv := f.Log
	waitLog(t, lv, func() bool { return len(lv.lines) > 0 }, "initial 4GB window")

	// Seek to 50% (~2 GiB offset).
	lv.jumpPercent(50)
	waitLog(t, lv, func() bool { return lv.off >= (int64(2)<<30)-1024 && lv.off <= (int64(2)<<30)+1024 }, "50% seek")

	// Seek to 100% (near 4 GiB end).
	lv.jumpEnd()
	waitLog(t, lv, func() bool { return lv.end >= fourGB-64 }, "end seek")
}
