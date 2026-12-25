package editorpane

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gotta/internal/fonts"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

func TestOpenDirtySave(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "main.go")
	os.WriteFile(p, []byte("package main\r\n\r\nfunc main() {}\r\n"), 0o644)
	ep := New(theme.Dark)
	if err := ep.OpenFile(p, 0, 0); err != nil {
		t.Fatal(err)
	}
	f := ep.Active()
	if f == nil || f.Name() != "main.go" {
		t.Fatal("file not open")
	}
	if f.Dirty() {
		t.Fatal("fresh file dirty")
	}
	if f.Buf.LineEnding() != "\r\n" {
		t.Fatalf("EOL = %q", f.Buf.LineEnding())
	}

	f.Buf.Set("package main\n\nfunc main() { println(1) }\n")
	if !f.Dirty() {
		t.Fatal("edit not dirty")
	}
	if err := ep.Save(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	if !strings.Contains(string(data), "\r\n") || strings.Contains(string(data), "\n") != strings.HasPrefix(string(data), "package main\r\n") == false && strings.Contains(string(data), "\r\n") == false {
		t.Logf("saved: %q", data)
	}
	if !strings.Contains(string(data), "\r\n") {
		t.Fatalf("CRLF not preserved: %q", data)
	}
	if f.Dirty() {
		t.Fatal("still dirty after save")
	}
}

func TestBinaryAndDir(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "a.bin")
	os.WriteFile(bin, []byte{0, 1, 2, 3, 0, 9}, 0o644)
	ep := New(theme.Dark)
	// Binaries open a hex preview instead of refusing.
	if err := ep.OpenFile(bin, 0, 0); err != nil {
		t.Fatal(err)
	}
	f := ep.Active()
	if f.Kind != fileBinary || len(f.Bin) != 6 {
		t.Fatalf("kind=%v bin=%d", f.Kind, len(f.Bin))
	}
	if f.Buf != nil || f.Dirty() {
		t.Fatal("binary preview must not hold an editable buffer")
	}
	if err := ep.OpenFile(dir, 0, 0); err == nil {
		t.Fatal("directory opened")
	}
	// Over the cap opens the paged log viewer, not a buffer.
	big := filepath.Join(dir, "big.txt")
	os.WriteFile(big, []byte(strings.Repeat("x\n", maxOpenSize+2)), 0o644)
	if err := ep.OpenFile(big, 0, 0); err != nil {
		t.Fatal(err)
	}
	if f := ep.Active(); f.Kind != fileLog || f.Buf != nil {
		t.Fatalf("huge file kind=%v", f.Kind)
	}
	// A huge binary still previews as hex, from the head alone.
	bigbin := filepath.Join(dir, "big.bin")
	os.WriteFile(bigbin, append([]byte{0}, []byte(strings.Repeat("y", maxOpenSize))...), 0o644)
	if err := ep.OpenFile(bigbin, 0, 0); err != nil {
		t.Fatal(err)
	}
	if f := ep.Active(); f.Kind != fileBinary {
		t.Fatalf("huge binary kind=%v", f.Kind)
	}
}

func TestUTF8MultibyteBoundaryNotBinary(t *testing.T) {
	dir := t.TempDir()
	ep := New(theme.Dark)
	cases := []struct {
		name string
		rune string
		pad  int
	}{
		{"cjk_split_1", "中", probeLen - 1},
		{"cjk_split_2", "中", probeLen - 2},
		{"emoji_split_1", "🚀", probeLen - 1},
		{"emoji_split_2", "🚀", probeLen - 2},
		{"emoji_split_3", "🚀", probeLen - 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := "# 标题\n" + strings.Repeat("a", tc.pad-len("# 标题\n")) + tc.rune + "\n正文内容\n"
			if isBinary([]byte(content)) {
				t.Fatalf("isBinary misclassified valid UTF-8 markdown (%s) as binary", tc.name)
			}
			if isBinary([]byte(content)[:probeLen]) {
				t.Fatalf("isBinary misclassified truncated UTF-8 head (%s) as binary", tc.name)
			}
			p := filepath.Join(dir, tc.name+".md")
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := ep.OpenFile(p, 0, 0); err != nil {
				t.Fatalf("OpenFile(%s): %v", tc.name, err)
			}
			f := ep.Active()
			if f == nil || f.Kind != fileText || f.Buf == nil || !f.Preview {
				t.Fatalf("%s opened as kind=%v buf=%v preview=%v, want fileText+preview", tc.name, f.Kind, f.Buf != nil, f.Preview)
			}
		})
	}
	// Genuine NUL and invalid UTF-8 sequences must still be detected as binary.
	if !isBinary([]byte("hello\x00world")) {
		t.Fatal("NUL byte must be detected as binary")
	}
	if !isBinary([]byte{0xff, 0xfe, 0xfd}) {
		t.Fatal("invalid UTF-8 bytes must be detected as binary")
	}
	invalidLong := append(bytes.Repeat([]byte("a"), probeLen-2), 0xff, 0xfe, 'b')
	if !isBinary(invalidLong) {
		t.Fatal("invalid UTF-8 near probeLen must still be detected as binary")
	}
}

// An image extension with decodable bytes opens a raster preview; a
// non-image binary falls back to the hex dump.
func TestImagePreview(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "a.png")
	os.WriteFile(p, buf.Bytes(), 0o644)
	ep := New(theme.Dark)
	if err := ep.OpenFile(p, 0, 0); err != nil {
		t.Fatal(err)
	}
	f := ep.Active()
	if f.Kind != fileImage || f.ImgW != 8 || f.ImgH != 8 {
		t.Fatalf("kind=%v %dx%d", f.Kind, f.ImgW, f.ImgH)
	}
	if err := ep.Save(); err != nil {
		t.Fatal(err) // previews have nothing to save, no error
	}
}

// An animated GIF opens a looping video preview, a static one a still.
func TestGIFPreview(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	pal := color.Palette{color.Black, color.White}
	frame := image.NewPaletted(image.Rect(0, 0, 6, 4), pal)
	g := &gif.GIF{
		Image: []*image.Paletted{frame, frame},
		Delay: []int{5, 5},
	}
	if err := gif.EncodeAll(&buf, g); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "a.gif")
	os.WriteFile(p, buf.Bytes(), 0o644)
	ep := New(theme.Dark)
	if err := ep.OpenFile(p, 0, 0); err != nil {
		t.Fatal(err)
	}
	f := ep.Active()
	if f.Kind != fileImage || f.Vid == nil || !f.Vid.Loop() {
		t.Fatalf("kind=%v vid=%v", f.Kind, f.Vid)
	}
	if f.ImgW != 6 || f.ImgH != 4 {
		t.Fatalf("size %dx%d", f.ImgW, f.ImgH)
	}
	ep.Close()
	if f.Vid.Playing() {
		t.Fatal("player still running after close")
	}
}

func TestGoToLineAndReopen(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.go")
	os.WriteFile(p, []byte("a\nb\nc\nd\n"), 0o644)
	ep := New(theme.Dark)
	ep.OpenFile(p, 3, 0)
	if pos := ep.Active().St.CursorPos(); pos.Line != 2 {
		t.Fatalf("line = %d", pos.Line)
	}
	// reopening focuses the open tab instead of duplicating
	ep.OpenFile(p, 1, 0)
	if len(ep.Paths()) != 1 {
		t.Fatal("file duplicated")
	}
}

func TestExternalReload(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.go")
	os.WriteFile(p, []byte("one\n"), 0o644)
	ep := New(theme.Dark)
	ep.OpenFile(p, 0, 0)
	time.Sleep(20 * time.Millisecond)
	os.WriteFile(p, []byte("two\n"), 0o644)
	ep.pollWatches()
	if !strings.Contains(ep.Active().Buf.String(), "two") {
		t.Fatal("external change not reloaded")
	}
	// dirty file flags a conflict instead
	ep.Active().Buf.Set("dirty\n")
	os.WriteFile(p, []byte("three\n"), 0o644)
	ep.pollWatches()
	if !ep.Active().Conflict {
		t.Fatal("dirty external change not flagged")
	}
}

func TestApplyFontUpdatesOpenAndNewFiles(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "a.go")
	p2 := filepath.Join(dir, "b.go")
	os.WriteFile(p1, []byte("package a\n"), 0o644)
	os.WriteFile(p2, []byte("package b\n"), 0o644)

	ep := New(theme.Dark)
	if err := ep.OpenFile(p1, 0, 0); err != nil {
		t.Fatal(err)
	}
	ep.OpenDiff(p1, "diff", vfs.Local, "old\n", "new\n")
	if err := ep.OpenFile(p1, 0, 0); err != nil {
		t.Fatal(err)
	}
	ep.ApplyFont("Cascadia Mono", 16, 1.5)
	wantFam := fonts.MonoStack("Cascadia Mono")
	for _, f := range ep.files {
		if f.St != nil && (f.St.Font.Family != wantFam || f.St.Font.Size != 16 || f.St.LineHeight != 1.5) {
			t.Fatalf("open St font = %+v lh=%v, want %q 16 1.5", f.St.Font, f.St.LineHeight, wantFam)
		}
		if f.Diff != nil && (f.Diff.Font.Family != wantFam || f.Diff.Font.Size != 16 || f.Diff.LineHeight != 1.5) {
			t.Fatalf("open Diff font = %+v lh=%v, want %q 16 1.5", f.Diff.Font, f.Diff.LineHeight, wantFam)
		}
	}
	if err := ep.OpenFile(p2, 0, 0); err != nil {
		t.Fatal(err)
	}
	st := ep.Active().St
	if st.Font.Family != wantFam || st.Font.Size != 16 || st.LineHeight != 1.5 {
		t.Fatalf("new file St font = %+v lh=%v, want %q 16 1.5", st.Font, st.LineHeight, wantFam)
	}
}
