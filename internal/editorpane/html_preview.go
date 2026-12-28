package editorpane

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// WebViewFactory creates a lazily-mounted native web view owned by the host
// window. When unset (e.g. headless unit tests), HTML preview renders an inline
// fallback notice without spawning any browser engine process.
type WebViewFactory func(opts mygo.WebViewOptions) (*mygo.WebView, error)

// isHTML reports whether the file supports live HTML preview.
func isHTML(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".html" || ext == ".htm" || ext == ".xhtml"
}

// SetWebViewFactory attaches the host window's lazy WebView creator for HTML preview.
func (p *Pane) SetWebViewFactory(fn WebViewFactory) { p.webFactory = fn }

// SetOnOpenURL registers the handler for external links clicked inside HTML previews.
func (p *Pane) SetOnOpenURL(fn func(string)) { p.onOpenURL = fn }

func destroyHTMLWebView(f *File) {
	if f == nil {
		return
	}
	if f.HTMLOff != nil {
		f.HTMLOff()
		f.HTMLOff = nil
	}
	if f.HTMLWeb != nil {
		wv := f.HTMLWeb
		f.HTMLWeb = nil
		if !wv.IsDestroyed() {
			wv.Destroy()
		}
	}
	f.HTMLWebErr = ""
	f.HTMLRev = 0
}

func htmlBaseURL(f *File) string {
	if f == nil || f.Path == "" || !f.fs().Local() {
		return ""
	}
	dir := filepath.ToSlash(filepath.Dir(f.Path))
	if !strings.HasPrefix(dir, "/") {
		dir = "/" + dir
	}
	if !strings.HasSuffix(dir, "/") {
		dir += "/"
	}
	u := url.URL{Scheme: "file", Path: dir}
	return u.String()
}

func (p *Pane) ensureHTMLWebView(f *File) {
	if f == nil || f.Buf == nil || f.HTMLWeb != nil || f.HTMLWebErr != "" {
		return
	}
	if p.webFactory == nil || !mygo.WebViewAvailable() {
		f.HTMLWebErr = i18n.T("gotta.browser.unavailable")
		return
	}
	bg := "#18181b"
	if p.th != nil {
		if u := p.th.UI(); u != nil {
			bg = fmt.Sprintf("#%02x%02x%02x", u.Background.R, u.Background.G, u.Background.B)
		}
	}
	wv, err := p.webFactory(mygo.WebViewOptions{
		BackgroundColor: bg,
		Page: mygo.PageOptions{
			Untrusted: true,
			DevTools:  mygo.DevToolsEnabled,
		},
	})
	if err != nil {
		f.HTMLWebErr = err.Error()
		return
	}
	pg := wv.Page()
	pg.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if ui.SafeToOpen(req.URL) && p.onOpenURL != nil {
			p.onOpenURL(req.URL)
		}
		return nil
	})
	off := pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
		low := strings.ToLower(strings.TrimSpace(e.URL))
		if strings.HasPrefix(low, "about:") || strings.HasPrefix(low, "data:") || strings.HasPrefix(low, "file:") {
			return
		}
		if e.UserInitiated && ui.SafeToOpen(e.URL) && p.onOpenURL != nil {
			e.PreventDefault()
			p.onOpenURL(e.URL)
			return
		}
		e.PreventDefault()
	})
	f.HTMLWeb = wv
	f.HTMLOff = off
	f.HTMLRev = 0
}

func (p *Pane) htmlPreviewBody(c *ui.Context, u *ui.Theme, f *File) {
	p.ensureHTMLWebView(f)
	if f.HTMLWeb != nil && !f.HTMLWeb.IsDestroyed() && f.Buf != nil {
		ver := f.Buf.Version()
		if f.HTMLRev == 0 || f.HTMLRev != ver {
			f.HTMLRev = ver
			f.HTMLWeb.Page().LoadHTML(f.Buf.String(), htmlBaseURL(f))
		}
	}

	ui.Column(c).Grow(1).FillWidth().Children(func() {
		// Compact icon-first preview bar.
		ui.Row(c).FillWidth().Height(26).Padding(0, 8).Gap(4).
			Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Globe).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
			ui.Text(c, f.Name()).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).
				SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			p.iconBtn(c, u, icons.Refresh, i18n.T("gotta.browser.reload"), false, func() {
				if f.HTMLWeb != nil && !f.HTMLWeb.IsDestroyed() && f.Buf != nil {
					f.HTMLRev = f.Buf.Version()
					f.HTMLWeb.Page().LoadHTML(f.Buf.String(), htmlBaseURL(f))
				} else {
					f.HTMLWebErr = ""
					p.invalidate()
				}
			})
			if f.HTMLWeb != nil && !f.HTMLWeb.IsDestroyed() {
				p.iconBtn(c, u, icons.More, i18n.T("gotta.browser.devtools"), false, func() {
					f.HTMLWeb.Page().OpenDevTools()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			if p.onOpenURL != nil && f.Path != "" && f.fs().Local() {
				p.iconBtn(c, u, icons.Locate, i18n.T("gotta.browser.open_external"), false, func() {
					p.onOpenURL(fileToURL(f.Path))
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		if f.HTMLWebErr != "" || f.HTMLWeb == nil || f.HTMLWeb.IsDestroyed() {
			msg := f.HTMLWebErr
			if msg == "" {
				msg = i18n.T("gotta.browser.unavailable")
			}
			ui.Box(c).Grow(1).FillWidth().Center().Padding(20).Children(func() {
				ui.Column(c).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.Globe).Size(24, 24).TextColor(u.TextMuted)
					ui.Text(c, msg).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
					if p.onOpenURL != nil && f.Path != "" && f.fs().Local() {
						ui.Button(c, i18n.T("gotta.browser.open_external")).OnClick(func() {
							p.onOpenURL(fileToURL(f.Path))
						})
					}
				})
			})
			return
		}
		ui.WebView(c, f.HTMLWeb).Grow(1).FillWidth()
	})
}

func fileToURL(path string) string {
	norm := filepath.ToSlash(path)
	if !strings.HasPrefix(norm, "/") {
		norm = "/" + norm
	}
	u := url.URL{Scheme: "file", Path: norm}
	return u.String()
}
