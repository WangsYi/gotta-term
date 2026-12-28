package browserpane

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestNormalizeURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "about:blank"},
		{"   ", "about:blank"},
		{"about:blank", "about:blank"},
		{"http://localhost:3000", "http://localhost:3000"},
		{"https://example.com/path", "https://example.com/path"},
		{"localhost:3000", "http://localhost:3000"},
		{"localhost:5173/app", "http://localhost:5173/app"},
		{"127.0.0.1:8080/health", "http://127.0.0.1:8080/health"},
		{"[::1]:9000", "http://[::1]:9000"},
		{"go.dev/doc", "https://go.dev/doc"},
		{"example.com", "https://example.com"},
		{"hello world", "https://duckduckgo.com/?q=hello+world"},
	}
	for _, tc := range cases {
		if got := NormalizeURL(tc.in); got != tc.want {
			t.Errorf("NormalizeURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsSafeBrowserURL(t *testing.T) {
	for _, okURL := range []string{
		"http://localhost:3000",
		"https://example.com",
		"file:///C:/temp/index.html",
		"about:blank",
	} {
		if !IsSafeBrowserURL(okURL) {
			t.Errorf("expected %q to be safe", okURL)
		}
	}
	for _, badURL := range []string{
		"",
		"javascript:alert(1)",
		"vbscript:msgbox(1)",
		"data:text/html,<script>alert(1)</script>",
		"about:settings",
	} {
		if IsSafeBrowserURL(badURL) {
			t.Errorf("expected %q to be rejected", badURL)
		}
	}
}

func TestLazyStartPageDoesNotCreateWebView(t *testing.T) {
	calls := 0
	p := New(nil, func(mygo.WebViewOptions) (*mygo.WebView, error) {
		calls++
		return nil, nil
	}, "")
	defer p.Close()

	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 900, 600)
	tt.Frame()
	if calls != 0 {
		t.Fatalf("expected 0 WebView factory calls on start page, got %d", calls)
	}
	if p.HasWebView() {
		t.Fatal("expected HasWebView() == false on start page")
	}

	p.Navigate("javascript:alert(1)")
	tt.Frame()
	if calls != 0 {
		t.Fatalf("expected 0 WebView factory calls for unsafe URL, got %d", calls)
	}

	p.Unload()
	if p.Exited() {
		t.Fatal("Unload should not close pane")
	}
	p.Close()
	if !p.Exited() {
		t.Fatal("Close should mark pane exited")
	}
}
