package editorpane

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/i18n"
	"gotta/internal/vfs"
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

type fakeRemoteHTMLFS struct {
	vfs.LocalFS
}

func (fakeRemoteHTMLFS) Local() bool { return false }

func TestHTMLPreviewDefaultsOnWithFactoryAndLocalBrowserOpen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "index.html")
	html := "<!doctype html><html><body><h1>Hello</h1></body></html>"
	if err := os.WriteFile(path, []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	p := New(nil)
	defer p.Close()
	p.SetWebViewFactory(func(mygo.WebViewOptions) (*mygo.WebView, error) {
		return nil, errors.New("headless stub")
	})
	p.htmlWebAvail = func() bool { return true }
	var openedLocal string
	p.SetOnOpenExternalFile(func(localPath string) { openedLocal = localPath })

	if err := p.OpenFile(path, 0, 0); err != nil {
		t.Fatal(err)
	}
	f := p.Active()
	if f == nil || !f.Preview {
		t.Fatalf("expected HTML to default to Preview=true when WebView is available, got %+v", f)
	}

	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 900, 600)
	tt.Frame()

	// Fallback button opens local file directly in OS default browser (not via SafeToOpen file://).
	btnLbl := i18n.T("gotta.html.open_default_browser")
	r, ok := tt.Find(btnLbl)
	if !ok {
		t.Fatalf("missing default browser button %q in %v", btnLbl, tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if openedLocal != path {
		t.Fatalf("onOpenExternalFile got %q, want %q", openedLocal, path)
	}

	// Top-right Source toggle switches back to code view and clears WebView state.
	srcTip := i18n.T("gotta.editor.source")
	sr, ok := tt.Find(srcTip)
	if !ok {
		t.Fatalf("missing source toggle button %q in %v", srcTip, tt.Texts())
	}
	tt.ClickAt(sr.X+sr.W/2, sr.Y+sr.H/2)
	tt.Frame()
	if f.Preview {
		t.Fatal("expected clicking Source toggle to set Preview=false")
	}
	if f.HTMLWebErr != "" {
		t.Fatalf("expected toggling to source to clear HTMLWebErr, got %q", f.HTMLWebErr)
	}
}

func TestRemoteHTMLPreviewDownloadAndBrowserMenu(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "report.html")
	html := "<!doctype html><html><body><h2>Remote Report</h2></body></html>"
	if err := os.WriteFile(path, []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	p := New(nil)
	defer p.Close()
	p.SetWebViewFactory(func(mygo.WebViewOptions) (*mygo.WebView, error) {
		return nil, errors.New("headless stub")
	})
	p.htmlWebAvail = func() bool { return true }

	type call struct {
		path      string
		content   string
		saveAs    bool
		openAfter bool
	}
	var calls []call
	p.SetOnDownloadRemote(func(fsys vfs.FS, remotePath string, content []byte, saveAs, openAfter bool) {
		calls = append(calls, call{path: remotePath, content: string(content), saveAs: saveAs, openAfter: openAfter})
	})

	if err := p.OpenFileFS(fakeRemoteHTMLFS{}, path, 0, 0); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 900, 600)
	// Remote files load asynchronously; pump frames until buffer arrives.
	for i := 0; i < 40 && p.Active().Loading; i++ {
		time.Sleep(15 * time.Millisecond)
		tt.Frame()
	}
	tt.Frame()

	if !tt.HasText(i18n.T("gotta.html.remote_badge")) {
		t.Fatalf("expected Remote badge in preview bar: %v", tt.Texts())
	}

	// Open breadcrumb remote browser popover menu.
	tip := i18n.T("gotta.html.download_open_browser")
	br, ok := tt.Find(tip)
	if !ok {
		t.Fatalf("missing remote download/open button %q in %v", tip, tt.Texts())
	}
	tt.ClickAt(br.X+br.W/2, br.Y+br.H/2)
	tt.Frame()
	menu := tt.Menu()
	for _, key := range []string{
		"gotta.html.download_open_browser",
		"gotta.html.save_as_open_browser",
		"gotta.html.download_local",
	} {
		want := i18n.T(key)
		found := false
		for _, it := range menu {
			if it == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("remote HTML menu missing %q: %v", want, menu)
		}
	}

	if err := tt.ChooseMenuItem(i18n.T("gotta.html.download_open_browser")); err != nil {
		t.Fatalf("ChooseMenuItem(download_open_browser) failed: %v", err)
	}
	tt.Frame()
	if len(calls) != 1 || calls[0].saveAs || !calls[0].openAfter || calls[0].content != html {
		t.Fatalf("unexpected download_open_browser call: %+v", calls)
	}

	// Trigger save_as_open_browser from menu too.
	tt.ClickAt(br.X+br.W/2, br.Y+br.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem(i18n.T("gotta.html.save_as_open_browser")); err != nil {
		t.Fatalf("ChooseMenuItem(save_as_open_browser) failed: %v", err)
	}
	tt.Frame()
	if len(calls) != 2 || !calls[1].saveAs || !calls[1].openAfter {
		t.Fatalf("unexpected save_as_open_browser call: %+v", calls)
	}

	// Trigger download_local from menu too.
	tt.ClickAt(br.X+br.W/2, br.Y+br.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem(i18n.T("gotta.html.download_local")); err != nil {
		t.Fatalf("ChooseMenuItem(download_local) failed: %v", err)
	}
	tt.Frame()
	if len(calls) != 3 || !calls[2].saveAs || calls[2].openAfter {
		t.Fatalf("unexpected download_local call: %+v", calls)
	}
}

func TestHTMLPreviewLoadsOnceAcrossFramesWhenBufferVersionIsZero(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "static.html")
	html1 := "<!doctype html><html><body><h1>V1</h1></body></html>"
	html2 := "<!doctype html><html><body><h1>V2</h1></body></html>"
	if err := os.WriteFile(path, []byte(html1), 0o644); err != nil {
		t.Fatal(err)
	}
	p := New(nil)
	defer p.Close()
	if err := p.OpenFileFS(fakeRemoteHTMLFS{}, path, 0, 0); err != nil {
		t.Fatal(err)
	}
	// Pump async remote load completion.
	for i := 0; i < 40 && p.Active().Loading; i++ {
		time.Sleep(15 * time.Millisecond)
		p.drainOpens()
	}
	f := p.Active()
	if f == nil || f.Buf == nil {
		t.Fatal("expected remote HTML file loaded with buffer")
	}
	if f.Buf.Version() != 0 {
		t.Fatalf("expected fresh Buffer.Version() == 0, got %d", f.Buf.Version())
	}

	// Initial frame must load once.
	ver, need := htmlNeedsLoad(f)
	if !need || ver != 0 {
		t.Fatalf("expected initial htmlNeedsLoad=(0,true), got (%d,%v)", ver, need)
	}
	f.HTMLLoaded = true
	f.HTMLRev = ver

	// Repeated frames with unchanged Version()==0 must NOT reload.
	for i := 0; i < 5; i++ {
		if v2, need2 := htmlNeedsLoad(f); need2 {
			t.Fatalf("frame %d: expected no reload for unchanged Version()==0, got (%d,%v)", i, v2, need2)
		}
	}

	// Mutating the buffer bumps Version() and triggers exactly one reload.
	f.Buf.Edit(editor.Edit{Start: 0, End: 0, Text: "<!-- edited -->\n"})
	ver, need = htmlNeedsLoad(f)
	if !need || ver == 0 {
		t.Fatalf("expected reload after edit, got (%d,%v)", ver, need)
	}
	f.HTMLLoaded = true
	f.HTMLRev = ver
	if _, need2 := htmlNeedsLoad(f); need2 {
		t.Fatal("expected no repeated reload after applying edit version")
	}

	// External disk reload resets HTMLLoaded so WebView refreshes once.
	if err := os.WriteFile(path, []byte(html2), 0o644); err != nil {
		t.Fatal(err)
	}
	p.reload(f)
	if f.HTMLLoaded {
		t.Fatal("expected reload(f) to clear HTMLLoaded")
	}
	if _, need3 := htmlNeedsLoad(f); !need3 {
		t.Fatal("expected reload(f) to trigger HTML preview reload")
	}
}
