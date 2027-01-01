package editorpane

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/theme"
)

func TestEditorViewPixels(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.go")
	os.WriteFile(p, []byte("package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n"), 0o644)
	ep := New(nil)
	if err := ep.OpenFile(p, 0, 0); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)
	tt.Frame()
	img := tt.Image()
	var bright int
	for y := 60; y < 490; y++ {
		for x := 10; x < 880; x += 2 {
			r, g, b, _ := img.At(x, y).RGBA()
			if r+g+b > 900 {
				bright++
			}
		}
	}
	t.Logf("bright px = %d texts=%v", bright, tt.Texts())
	if bright == 0 {
		t.Fatal("editor body blank")
	}
}

// An image file renders its pixels centered, and the footer shows the
// dimensions, not cursor position.
func TestImagePreviewView(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	src := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for x := 0; x < 40; x++ {
		for y := 0; y < 20; y++ {
			src.Set(x, y, color.RGBA{200, 40, 40, 255})
		}
	}
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "red.png")
	os.WriteFile(p, buf.Bytes(), 0o644)
	ep := New(nil)
	if err := ep.OpenFile(p, 0, 0); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)
	tt.Frame()
	img := tt.Image()
	var red int
	for y := 40; y < 470; y++ {
		for x := 40; x < 870; x += 3 {
			r, g, b, _ := img.At(x, y).RGBA()
			if r > 40000 && g < 16000 && b < 16000 {
				red++
			}
		}
	}
	if red == 0 {
		t.Fatalf("no image pixels, texts=%v", tt.Texts())
	}
	if !tt.HasText("40×20") {
		t.Fatalf("footer dims missing: %v", tt.Texts())
	}
}

// A non-image binary file shows a hex dump of its head.
func TestBinaryPreviewView(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.bin")
	os.WriteFile(p, []byte{0xde, 0xad, 0xbe, 0xef, 0, 1, 2, 3, 0}, 0o644)
	ep := New(nil)
	if err := ep.OpenFile(p, 0, 0); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)
	tt.Frame()
	texts := tt.Texts()
	if !tt.HasText("Binary") {
		t.Fatalf("binary footer missing: %v", texts)
	}
	found := false
	for _, s := range texts {
		if strings.Contains(s, "de ad be ef") {
			found = true
		}
	}
	if !found {
		t.Fatalf("hex dump missing: %v", texts)
	}
}

// Markdown files open in the rendered preview; the top-right toolbar icon
// button switches between Preview and Source (with no duplicate text toggle
// in the footer).
func TestMarkdownPreview(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "README.md")
	os.WriteFile(p, []byte("# Big Title\n\nSome **bold** words.\n\n- one\n- two\n"), 0o644)
	ep := New(theme.Dark)
	if err := ep.OpenFile(p, 0, 0); err != nil {
		t.Fatal(err)
	}
	f := ep.Active()
	if !f.Preview {
		t.Fatal("md file did not default to preview")
	}
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)
	tt.Frame()
	if !tt.HasText("Big Title") {
		t.Fatalf("preview empty: %v", tt.Texts())
	}
	// Source toggle lives in the top-right breadcrumb toolbar (Y < 80), NOT the footer.
	srcRect, ok := tt.Find(i18n.T("gotta.editor.source"))
	if !ok {
		t.Fatalf("toolbar lacks the source icon toggle: %v", tt.Texts())
	}
	if srcRect.Y > 80 {
		t.Fatalf("source toggle should be in the top-right toolbar, got rect=%+v", srcRect)
	}
	if srcRect.X < 600 {
		t.Fatalf("source toggle should be on the right side of the toolbar, got rect=%+v", srcRect)
	}
	tt.ClickAt(srcRect.X+srcRect.W/2, srcRect.Y+srcRect.H/2)
	tt.Frame()
	if f.Preview {
		t.Fatal("clicking top-right source icon did not switch to Source mode")
	}
	prevRect, ok := tt.Find(i18n.T("gotta.editor.preview"))
	if !ok {
		t.Fatalf("toolbar lacks the preview icon toggle in source mode: %v", tt.Texts())
	}
	if prevRect.Y > 80 || prevRect.X < 600 {
		t.Fatalf("preview toggle should be in top-right toolbar, got rect=%+v", prevRect)
	}
	tt.ClickAt(prevRect.X+prevRect.W/2, prevRect.Y+prevRect.H/2)
	tt.Frame()
	if !f.Preview {
		t.Fatal("clicking top-right preview icon did not switch back to Preview mode")
	}
}

func TestMarkdownLocalFileLinks(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	readme := filepath.Join(dir, "README.md")
	notes := filepath.Join(dir, "notes.md")
	codeFile := filepath.Join(subDir, "hello.go")
	spaced := filepath.Join(dir, "my doc.md")
	other := filepath.Join(dir, "other.go")

	_ = os.WriteFile(notes, []byte("# Notes\n"), 0o644)
	_ = os.WriteFile(codeFile, []byte("package sub\n\nfunc Hi() {}\n"), 0o644)
	_ = os.WriteFile(spaced, []byte("# Spaced\n"), 0o644)
	_ = os.WriteFile(other, []byte("package main\n\nfunc A() {}\nfunc B() {}\n"), 0o644)
	_ = os.WriteFile(readme, []byte("# Home\n\n[notes](notes.md)\n"), 0o644)

	ep := New(theme.Dark)
	if err := ep.OpenFile(readme, 0, 0); err != nil {
		t.Fatal(err)
	}
	handler := ep.mdLinkHandler(ep.Active())

	// 1. Relative markdown link
	handler("notes.md")
	if ep.ActivePath() != notes {
		t.Fatalf("relative notes.md opened %q, want %q", ep.ActivePath(), notes)
	}

	// 2. Relative link with GitHub #L3 fragment
	handler("./sub/hello.go#L3")
	if ep.ActivePath() != codeFile {
		t.Fatalf("./sub/hello.go#L3 opened %q, want %q", ep.ActivePath(), codeFile)
	}
	if got := ep.Active().St.CursorPos().Line + 1; got != 3 {
		t.Fatalf("expected caret on line 3, got %d", got)
	}

	// 3. URL-encoded space in filename
	handler("my%20doc.md")
	if ep.ActivePath() != spaced {
		t.Fatalf("my%%20doc.md opened %q, want %q", ep.ActivePath(), spaced)
	}

	// 4. Relative link with :line:col
	handler("other.go:4:6")
	if ep.ActivePath() != other {
		t.Fatalf("other.go:4:6 opened %q, want %q", ep.ActivePath(), other)
	}
	if pos := ep.Active().St.CursorPos(); pos.Line+1 != 4 || pos.Col+1 != 6 {
		t.Fatalf("expected caret 4:6, got %d:%d", pos.Line+1, pos.Col+1)
	}

	// 5. file:/// URL
	handler(fileToURL(notes))
	if ep.ActivePath() != notes {
		t.Fatalf("file:// URL opened %q, want %q", ep.ActivePath(), notes)
	}

	// 6. External https URL routes to onOpenURL, not OpenFileFS
	var gotURL string
	ep.SetOnOpenURL(func(u string) { gotURL = u })
	handler("https://example.com/docs")
	if gotURL != "https://example.com/docs" {
		t.Fatalf("external URL = %q, want https://example.com/docs", gotURL)
	}
}

// The file tab's context menu carries path copies and close variants;
// choosing one acts on that tab.
func TestFileTabMenu(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"a.go", "b.go", "c.go"} {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte("package main\n"), 0o644)
		paths = append(paths, p)
	}
	ep := New(nil)
	for _, p := range paths {
		if err := ep.OpenFile(p, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)
	tt.Frame()
	if err := tt.RightClick("b.go"); err != nil {
		t.Fatalf("right click tab: %v", err)
	}
	for _, key := range []string{
		"terminal.menu.copy_path", "gotta.editor.copy_name",
		"gotta.editor.close_file", "gotta.editor.close_others", "gotta.editor.close_right",
	} {
		if want := i18n.T(key); !tt.HasText(want) {
			t.Fatalf("tab menu missing %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click(i18n.T("gotta.editor.close_right")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(ep.Paths()) != 2 || ep.Paths()[1] != paths[1] {
		t.Fatalf("close-right left %v", ep.Paths())
	}
	// Copy path puts the file's full location on the clipboard.
	if err := tt.RightClick("b.go"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(i18n.T("terminal.menu.copy_path")); err != nil {
		t.Fatal(err)
	}
	if got := ep.svc.ReadClipboard(); got != paths[1] {
		t.Fatalf("clipboard %q, want %q", got, paths[1])
	}
}

// Localized strings render in ZH-CN, error/conflict banners use u.Danger, and
// clicking a tab's close button closes it (confirming with localized copy when dirty).
func TestEditorLocalizedAndCloseBtn(t *testing.T) {
	i18n.Set(i18n.LangZH)
	defer i18n.Set(i18n.LangEN)

	dir := t.TempDir()
	p1 := filepath.Join(dir, "main.go")
	os.WriteFile(p1, []byte("package main\n"), 0o644)
	ep := New(theme.Light)
	if err := ep.OpenFile(p1, 0, 0); err != nil {
		t.Fatal(err)
	}
	ep.Active().Conflict = true
	ep.Active().Buf.Set("package main // dirty\n")
	var gotTitle, gotMsg, gotYes string
	ep.SetConfirm(func(title, msg, yes string, fn func()) {
		gotTitle, gotMsg, gotYes = title, msg, yes
		fn()
	})
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.editor.reload")) {
		t.Fatalf("missing localized reload: %v", tt.Texts())
	}
	if !tt.HasText(i18n.T("gotta.editor.files_count", 1)) {
		t.Fatalf("missing localized files_count: %v", tt.Texts())
	}
	if !tt.HasText(i18n.T("gotta.editor.ln_col", 2, 1)) {
		t.Fatalf("missing localized ln_col: %v", tt.Texts())
	}
	if err := tt.Click("×"); err != nil {
		t.Fatalf("click close btn: %v", err)
	}
	if gotTitle != i18n.T("gotta.editor.unsaved_title") ||
		gotMsg != i18n.T("gotta.editor.unsaved_body", "main.go") ||
		gotYes != i18n.T("gotta.editor.close_anyway") {
		t.Fatalf("unexpected confirm dialog: title=%q msg=%q yes=%q", gotTitle, gotMsg, gotYes)
	}
	if len(ep.Paths()) != 0 {
		t.Fatalf("tab not closed, remaining=%v", ep.Paths())
	}
}
