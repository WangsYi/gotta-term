package editorpane

import (
	"bytes"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/vfs"
)

func TestChallenger_LogViewSizeBoundariesAndEmptyFile(t *testing.T) {
	p := New(nil)
	m := &vfs.MemFS{
		Files: map[string][]byte{
			"/empty.txt":   []byte{},
			"/tiny.txt":    []byte("hello\nworld\n"),
			"/exact.txt":   bytes.Repeat([]byte("a"), maxOpenSize),
			"/over1.log":   append(bytes.Repeat([]byte("a"), maxOpenSize), '\n'),
		},
		Dirs:  map[string][]vfs.Entry{},
		Mtime: map[string]time.Time{},
	}

	// Empty file opens as fileText, not fileLog.
	if err := p.OpenFileFS(m, "/empty.txt", 1, 1); err != nil {
		t.Fatal(err)
	}
	waitPaneOpen(t, p)
	if f := p.Active(); f == nil || f.Kind != fileText {
		t.Fatalf("empty file kind = %v, want fileText", f)
	}

	// Tiny file opens as fileText.
	if err := p.OpenFileFS(m, "/tiny.txt", 1, 1); err != nil {
		t.Fatal(err)
	}
	waitPaneOpen(t, p)
	if f := p.Active(); f == nil || f.Kind != fileText {
		t.Fatalf("tiny file kind = %v, want fileText", f)
	}

	// Exact maxOpenSize opens as fileText (read-only since > maxEditableSize).
	if err := p.OpenFileFS(m, "/exact.txt", 1, 1); err != nil {
		t.Fatal(err)
	}
	waitPaneOpen(t, p)
	if f := p.Active(); f == nil || f.Kind != fileText || !f.ReadOnly {
		t.Fatalf("exact maxOpenSize kind=%v ro=%v, want fileText+ReadOnly", f.Kind, f.ReadOnly)
	}

	// maxOpenSize + 1 opens as fileLog.
	if err := p.OpenFileFS(m, "/over1.log", 1, 1); err != nil {
		t.Fatal(err)
	}
	waitPaneOpen(t, p)
	if f := p.Active(); f == nil || f.Kind != fileLog || f.Log == nil {
		t.Fatalf("maxOpenSize+1 kind=%v, want fileLog", f)
	}

	// Direct logView on 0-byte file: should NOT stay stuck showing "Loading...".
	pEmpty := New(nil)
	lvEmpty := newLogView(m, "/empty.txt", 0, nil)
	waitLog(t, lvEmpty, func() bool { return !lvEmpty.loading }, "empty logView load")
	pEmpty.files = append(pEmpty.files, &File{
		Path: "/empty.txt",
		FS:   m,
		Kind: fileLog,
		Size: 0,
		Log:  lvEmpty,
	})
	pEmpty.active = 0
	tt := ui.NewTester(func(c *ui.Context) { pEmpty.View(c) }, 800, 600)
	tt.Frame()
	t.Logf("0-byte logView texts=%v status=%q", tt.Texts(), lvEmpty.status)
	if tt.HasText(i18n.T("gotta.explorer.remote_loading")) {
		t.Errorf("0-byte logView permanently displays loading text: %v", tt.Texts())
	}
}

func TestChallenger_ScanLogBackwardAbsentDoesNotHang(t *testing.T) {
	m := &vfs.MemFS{
		Files: map[string][]byte{
			"/small.log": []byte("alpha\nbeta\ngamma\n"),
		},
		Dirs:  map[string][]vfs.Entry{},
		Mtime: map[string]time.Time{},
	}

	type res struct {
		off   int64
		found bool
		err   error
	}
	ch := make(chan res, 1)
	go func() {
		off, found, err := scanLog(m, "/small.log", int64(len(m.Files["/small.log"])), []byte("zzz"), false, int64(len(m.Files["/small.log"])), false, func() bool { return true })
		ch <- res{off, found, err}
	}()

	select {
	case r := <-ch:
		if r.found || r.err != nil {
			t.Fatalf("unexpected backward absent result: %+v", r)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatalf("scanLog backward with absent needle hung in infinite loop (end = s + len(pat) when s == 0)")
	}
}

func TestChallenger_LogViewSearchCaseStripSlashAndFollowTruncate(t *testing.T) {
	m := &vfs.MemFS{
		Files: map[string][]byte{
			"/app.log": []byte("info first\nerror lowercase\nERROR UPPER\n"),
		},
		Dirs:  map[string][]vfs.Entry{},
		Mtime: map[string]time.Time{},
	}
	lv := newLogView(m, "/app.log", int64(len(m.Files["/app.log"])), nil)
	waitLog(t, lv, func() bool { return len(lv.lines) == 3 }, "initial load")

	// stripSlash removes leading '/' once and smart-case uppercase only matches UPPER.
	lv.stripSlash = true
	lv.query = "/ERROR"
	lv.searchNext()
	waitLog(t, lv, func() bool { return !lv.scan && !lv.loading }, "smartcase search")
	if lv.cur != 27 { // offset of "ERROR UPPER"
		t.Fatalf("smartcase cur = %d, want 27 (ERROR UPPER)", lv.cur)
	}

	// Follow mode: truncate file while lv.off == 0.
	lv.follow = true
	m.Files["/app.log"] = []byte("rotated line\n")
	lv.pollAt = time.Now().Add(-time.Hour)
	lv.tick()
	// Wait for stat + grow to land (use shorter check since grow(13) at off==0 may ignore truncation!)
	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		lv.drain()
		if len(lv.lines) == 1 && lv.lines[0] == "rotated line" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(lv.lines) != 1 || lv.lines[0] != "rotated line" {
		t.Errorf("follow failed to reload truncated file at off==0: size=%d lines=%v", lv.size, lv.lines)
	}
}
