package browserpane

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"

	"github.com/egoist/mygo"

	"gotta/internal/i18n"
	"gotta/internal/theme"
)

// WebViewFactory creates a lazily-mounted native web view owned by the host
// window. Returning an error displays it inline without panicking.
type WebViewFactory func(opts mygo.WebViewOptions) (*mygo.WebView, error)

// Pane is a lightweight, lazy-initialized browser leaf for Gotta's pane tree.
// No browser engine process is spawned until the user navigates to a real URL,
// and closing (or unloading) the pane immediately calls WebView.Destroy().
type Pane struct {
	mu      sync.Mutex
	th      *theme.Theme
	factory WebViewFactory

	wv        *mygo.WebView
	wvOffs    []func()
	url       string
	addrInput string
	title     string
	loading   bool
	canBack   bool
	canFwd    bool
	errMsg    string
	closed    bool
	unloaded  bool
	wantFocus bool

	// Agent collaborative control state (default full agent access when attached).
	agentAttached  bool
	userTookOver   bool
	takeoverReason string

	onChange func()
	onTitle  func(string)
	onExit   func()
	onOpen   func(string)
	copyFn   func(string)
}

// New creates a browser pane. No WebView2 / WebKit process is started here.
func New(th *theme.Theme, factory WebViewFactory, initialURL string) *Pane {
	if th == nil {
		th = theme.Dark
	}
	norm := ""
	if strings.TrimSpace(initialURL) != "" {
		norm = NormalizeURL(initialURL)
	}
	return &Pane{
		th:        th,
		factory:   factory,
		url:       norm,
		addrInput: norm,
		wantFocus: norm == "",
	}
}

// SetOnChange registers a repaint callback triggered on navigation/state updates.
func (p *Pane) SetOnChange(fn func()) { p.onChange = fn }

// SetOnTitle registers a callback triggered when the page title changes.
func (p *Pane) SetOnTitle(fn func(string)) { p.onTitle = fn }

// SetOnOpenExternal registers a callback to open URLs in the system browser.
func (p *Pane) SetOnOpenExternal(fn func(string)) { p.onOpen = fn }

// SetClipboard sets the optional clipboard writer for Copy URL.
func (p *Pane) SetClipboard(fn func(string)) { p.copyFn = fn }

func (p *Pane) setClip(s string) {
	if p.copyFn != nil && s != "" {
		p.copyFn(s)
	}
}

// CWD implements workspace.PaneContent (browsers have no filesystem cwd).
func (p *Pane) CWD() string { return "" }

// Title implements workspace.PaneContent.
func (p *Pane) Title() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if strings.TrimSpace(p.title) != "" {
		return p.title
	}
	if p.url != "" && p.url != "about:blank" {
		if u, err := url.Parse(p.url); err == nil && u.Host != "" {
			return u.Host
		}
		return p.url
	}
	return i18n.T("gotta.browser.title")
}

// URL returns the currently loaded or pending URL.
func (p *Pane) URL() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.url
}

// HasWebView reports whether a native web view instance is currently alive.
func (p *Pane) HasWebView() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.wv != nil && !p.wv.IsDestroyed()
}

// Exited implements workspace.PaneContent.
func (p *Pane) Exited() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// OnExit implements workspace.PaneContent.
func (p *Pane) OnExit(fn func()) { p.onExit = fn }

// Close destroys the underlying WebView immediately so no engine process lingers.
func (p *Pane) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.mu.Unlock()
	p.destroyWebView()
	p.invalidate()
}

// Unload destroys the underlying WebView to reclaim memory while keeping the
// tab and current URL intact so Reload can reopen it on demand.
func (p *Pane) Unload() {
	p.destroyWebView()
	p.mu.Lock()
	p.unloaded = true
	p.loading = false
	p.canBack = false
	p.canFwd = false
	p.mu.Unlock()
	p.invalidate()
}

func (p *Pane) destroyWebView() {
	p.mu.Lock()
	wv := p.wv
	offs := p.wvOffs
	p.wv = nil
	p.wvOffs = nil
	p.mu.Unlock()
	for _, off := range offs {
		if off != nil {
			off()
		}
	}
	if wv != nil && !wv.IsDestroyed() {
		wv.Destroy()
	}
}

func (p *Pane) invalidate() {
	if p.onChange != nil {
		p.onChange()
	}
}

// Navigate validates/normalizes raw input and loads it lazily in the WebView.
func (p *Pane) Navigate(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "about:blank" {
		p.destroyWebView()
		p.mu.Lock()
		p.url = ""
		p.addrInput = ""
		p.title = ""
		p.errMsg = ""
		p.loading = false
		p.canBack = false
		p.canFwd = false
		p.unloaded = false
		p.wantFocus = true
		p.mu.Unlock()
		p.invalidate()
		return
	}
	target := NormalizeURL(raw)
	if !IsSafeBrowserURL(target) {
		p.mu.Lock()
		p.errMsg = i18n.T("gotta.browser.unsupported_scheme")
		p.mu.Unlock()
		p.invalidate()
		return
	}
	p.mu.Lock()
	p.url = target
	p.addrInput = target
	p.errMsg = ""
	p.unloaded = false
	p.loading = true
	wv := p.wv
	p.mu.Unlock()

	if wv != nil && !wv.IsDestroyed() {
		_ = wv.Page().LoadURL(target)
	}
	p.invalidate()
}

// ensureWebView creates the native WebView on demand when a real URL is active.
func (p *Pane) ensureWebView() {
	p.mu.Lock()
	if p.closed || p.unloaded || p.url == "" || p.url == "about:blank" || p.wv != nil || p.errMsg != "" {
		p.mu.Unlock()
		return
	}
	factory := p.factory
	target := p.url
	bg := "#18181b"
	if p.th != nil {
		if u := p.th.UI(); u != nil {
			bg = fmt.Sprintf("#%02x%02x%02x", u.Background.R, u.Background.G, u.Background.B)
		}
	}
	p.mu.Unlock()

	if factory == nil {
		p.mu.Lock()
		p.errMsg = i18n.T("gotta.browser.unavailable")
		p.loading = false
		p.mu.Unlock()
		return
	}
	if !mygo.WebViewAvailable() {
		p.mu.Lock()
		p.errMsg = i18n.T("gotta.browser.unavailable")
		p.loading = false
		p.mu.Unlock()
		return
	}

	wv, err := factory(mygo.WebViewOptions{
		URL:             target,
		BackgroundColor: bg,
		Page: mygo.PageOptions{
			Untrusted: true,
			DevTools:  mygo.DevToolsEnabled,
		},
	})
	if err != nil {
		p.mu.Lock()
		p.errMsg = err.Error()
		p.loading = false
		p.mu.Unlock()
		return
	}

	pg := wv.Page()
	var offs []func()
	pg.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if IsSafeBrowserURL(req.URL) {
			p.Navigate(req.URL)
		}
		return nil
	})
	offs = append(offs, pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if !IsSafeBrowserURL(e.URL) {
			e.PreventDefault()
			return
		}
		// Allow normal http/https/file browsing even with Untrusted: true.
		p.mu.Lock()
		p.loading = true
		p.errMsg = ""
		p.mu.Unlock()
		p.invalidate()
	}))
	offs = append(offs, pg.OnDidNavigate(func(u string) {
		p.mu.Lock()
		p.url = u
		p.addrInput = u
		p.canBack = pg.CanGoBack()
		p.canFwd = pg.CanGoForward()
		p.mu.Unlock()
		p.invalidate()
	}))
	offs = append(offs, pg.OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		e.PreventDefault()
		t := strings.TrimSpace(e.Title)
		p.mu.Lock()
		p.title = t
		p.mu.Unlock()
		if p.onTitle != nil {
			p.onTitle(t)
		}
		p.invalidate()
	}))
	offs = append(offs, pg.OnDidFinishLoad(func() {
		p.mu.Lock()
		p.loading = false
		p.canBack = pg.CanGoBack()
		p.canFwd = pg.CanGoForward()
		p.mu.Unlock()
		p.invalidate()
	}))
	offs = append(offs, pg.OnDidFailLoad(func(err *mygo.LoadError) {
		msg := ""
		if err != nil {
			msg = err.Description
			if msg == "" {
				msg = fmt.Sprintf("Load failed (%d)", err.Code)
			}
		}
		p.mu.Lock()
		p.loading = false
		if msg != "" {
			p.errMsg = msg
		}
		p.mu.Unlock()
		p.invalidate()
	}))

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		for _, off := range offs {
			if off != nil {
				off()
			}
		}
		wv.Destroy()
		return
	}
	p.wv = wv
	p.wvOffs = offs
	p.mu.Unlock()
}

// NormalizeURL turns user-typed address bar strings into loadable URLs.
func NormalizeURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "about:blank") {
		return "about:blank"
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "http://") ||
		strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "file://") ||
		strings.HasPrefix(low, "about:") {
		return s
	}
	// Strip whitespace-bearing queries straight to search.
	if strings.ContainsAny(s, " \t\n") {
		return "https://duckduckgo.com/?q=" + url.QueryEscape(s)
	}
	hostPart := s
	if idx := strings.IndexByte(hostPart, '/'); idx >= 0 {
		hostPart = hostPart[:idx]
	}
	// Local loopback / explicit port -> http://
	if strings.HasPrefix(low, "localhost") ||
		strings.HasPrefix(hostPart, "127.") ||
		strings.HasPrefix(hostPart, "[::1]") ||
		strings.HasPrefix(hostPart, "0.0.0.0") {
		return "http://" + s
	}
	if h, port, err := net.SplitHostPort(hostPart); err == nil && h != "" && port != "" {
		if h == "localhost" || net.ParseIP(h) != nil {
			return "http://" + s
		}
		return "https://" + s
	}
	if strings.Contains(hostPart, ".") {
		return "https://" + s
	}
	return "https://duckduckgo.com/?q=" + url.QueryEscape(s)
}

// IsSafeBrowserURL restricts browser navigation to safe standard schemes.
func IsSafeBrowserURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "file":
		return true
	case "about":
		return strings.EqualFold(u.Opaque, "blank")
	default:
		return false
	}
}
