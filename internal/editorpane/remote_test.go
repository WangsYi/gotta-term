package editorpane

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/vfs"
)

// A remote file opens and saves through its filesystem, not os calls.
func TestOpenFileRemote(t *testing.T) {
	fs := vfs.NewMemFS()
	fs.AddFile("/home/u/notes.txt", "line one\nline two\n")
	p := New(nil)
	if err := p.OpenFileFS(fs, "/home/u/notes.txt", 0, 0); err != nil {
		t.Fatalf("open: %v", err)
	}
	waitPaneOpen(t, p) // remote opens land async
	f := p.Active()
	if f == nil || f.Name() != "notes.txt" || f.Buf.String() != "line one\nline two\n" {
		t.Fatalf("file %#v", f)
	}
	f.Buf.Edit(editor.Edit{Start: f.Buf.Len(), End: f.Buf.Len(), Text: "three"})
	if err := p.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	if got := string(fs.Files["/home/u/notes.txt"]); got != "line one\nline two\nthree" {
		t.Fatalf("remote write: %q", got)
	}
}

// A remote file's Loading placeholder must render without touching
// Buf — the footer panicked on Buf.LineEnding before the guard.
func TestRemoteLoadingRenders(t *testing.T) {
	fs := vfs.NewMemFS()
	fs.AddFile("/f.txt", "hi\n")
	p := New(nil)
	if err := p.OpenFileFS(fs, "/f.txt", 0, 0); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 800, 600)
	tt.Frame() // would panic dereferencing the nil Buf
	waitPaneOpen(t, p)
	tt.Frame()
	if f := p.Active(); f == nil || f.Buf == nil {
		t.Fatal("remote open never filled")
	}
}
