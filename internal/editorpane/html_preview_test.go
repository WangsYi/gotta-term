package editorpane

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestIsHTML(t *testing.T) {
	for _, p := range []string{"index.html", "PAGE.HTM", "doc.xhtml"} {
		if !isHTML(p) {
			t.Errorf("isHTML(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"main.go", "README.md", "icon.svg", "style.css"} {
		if isHTML(p) {
			t.Errorf("isHTML(%q) = true, want false", p)
		}
	}
}

func TestHTMLPreviewDefaultSourceAndFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "demo.html")
	if err := os.WriteFile(path, []byte("<!doctype html><html><body><h1>Hi</h1></body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := New(nil)
	defer p.Close()

	if err := p.OpenFile(path, 0, 0); err != nil {
		t.Fatal(err)
	}
	f := p.Active()
	if f == nil {
		t.Fatal("expected active file")
	}
	// HTML opens in Source mode by default (zero WebView2 overhead).
	if f.Preview {
		t.Fatal("expected HTML file to default to Source mode (Preview=false)")
	}
	if f.HTMLWeb != nil {
		t.Fatal("expected no WebView created in Source mode")
	}

	// Toggling Preview with no factory renders fallback cleanly without panicking.
	f.Preview = true
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 900, 600)
	tt.Frame()
	if f.HTMLWeb != nil {
		t.Fatal("expected HTMLWeb to remain nil without factory")
	}
	if f.HTMLWebErr == "" {
		t.Fatal("expected fallback error message when factory is nil")
	}

	destroyHTMLWebView(f)
	if f.HTMLWebErr != "" {
		t.Fatal("expected destroyHTMLWebView to clear error state")
	}
}

func TestHTMLBaseURLAndFileToURL(t *testing.T) {
	u := fileToURL(filepath.Join(t.TempDir(), "a b.html"))
	if !strings.HasPrefix(u, "file:///") || !strings.HasSuffix(u, "a%20b.html") {
		t.Fatalf("unexpected fileToURL result: %q", u)
	}
}
