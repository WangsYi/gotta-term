package editorpane

import (
	"fmt"
	"hash/fnv"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

// WebViewFactory creates a lazily-mounted native web view owned by the host
// window. When unset (e.g. headless unit tests), HTML preview renders an inline
// fallback notice without spawning any browser engine process.
type WebViewFactory func(opts mygo.WebViewOptions) (*mygo.WebView, error)

// IsHTMLPath reports whether name refers to an HTML document.
func IsHTMLPath(name string) bool { return isHTML(name) }

// isHTML reports whether the file supports live HTML preview.
func isHTML(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".html" || ext == ".htm" || ext == ".xhtml"
}

// SetWebViewFactory attaches the host window's lazy WebView creator for HTML preview.
func (p *Pane) SetWebViewFactory(fn WebViewFactory) { p.webFactory = fn }

// SetOnOpenURL registers the handler for external links clicked inside HTML previews.
func (p *Pane) SetOnOpenURL(fn func(string)) { p.onOpenURL = fn }

// SetOnOpenExternalFile registers the handler that opens a local file (e.g. .html)
// in the operating system's default application/browser.
func (p *Pane) SetOnOpenExternalFile(fn func(localPath string)) { p.onOpenExternalFile = fn }

// SetOnLocateInExplorer registers the handler that opens the right sidebar
// file explorer and reveals the given local or remote path.
func (p *Pane) SetOnLocateInExplorer(fn func(fsys vfs.FS, path string)) { p.onLocateInExplorer = fn }

// SetOnRevealLocalPath registers the handler that opens a local folder or
// reveals a local file in the OS file manager (Windows Explorer).
func (p *Pane) SetOnRevealLocalPath(fn func(localPath string)) { p.onRevealLocalPath = fn }

// SetOnDownloadRemote registers the handler for downloading remote files and
// optionally opening them in the system default browser.
func (p *Pane) SetOnDownloadRemote(fn func(fsys vfs.FS, remotePath string, content []byte, saveAs bool, openAfter bool)) {
	p.onDownloadRemote = fn
}

// SetActivePreview sets preview mode on the active file when previewable.
func (p *Pane) SetActivePreview(on bool) {
	f := p.Active()
	if f == nil || !hasPreviewMode(f) {
		return
	}
	f.Preview = on
	if !on {
		destroyHTMLWebView(f)
	}
	p.invalidate()
}

func (p *Pane) canHTMLPreview() bool {
	if p == nil || p.webFactory == nil {
		return false
	}
	if p.htmlWebAvail != nil {
		return p.htmlWebAvail()
	}
	return mygo.WebViewAvailable()
}

func (p *Pane) openHTMLInDefaultBrowser(f *File) {
	if f == nil || p.onOpenExternalFile == nil {
		return
	}
	if !f.fs().Local() || f.Path == "" {
		return
	}
	if !f.Dirty() {
		p.onOpenExternalFile(f.Path)
		return
	}
	if f.Buf == nil {
		p.onOpenExternalFile(f.Path)
		return
	}
	dir := filepath.Join(os.TempDir(), "gotta-html-preview")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		p.SetError(err.Error())
		return
	}
	base := filepath.Base(f.Path)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if ext == "" {
		ext = ".html"
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(f.Path))
	dst := filepath.Join(dir, fmt.Sprintf("%s-%08x%s", stem, h.Sum32(), ext))
	if err := os.WriteFile(dst, []byte(f.Buf.String()), 0o644); err != nil {
		p.SetError(err.Error())
		return
	}
	p.onOpenExternalFile(dst)
}

func (p *Pane) triggerRemoteHTML(f *File, saveAs, openAfter bool) {
	if f == nil || p.onDownloadRemote == nil {
		return
	}
	var content []byte
	if f.Buf != nil {
		content = []byte(f.Buf.String())
	}
	p.onDownloadRemote(f.fs(), f.Path, content, saveAs, openAfter)
}

func (p *Pane) htmlActionMenu(m *ui.Menu, f *File) {
	if f == nil {
		return
	}
	if !f.Preview {
		if m.Item(i18n.T("gotta.html.builtin_preview")).Chosen() {
			f.Preview = true
			p.invalidate()
		}
	} else {
		if m.Item(i18n.T("gotta.editor.source")).Chosen() {
			f.Preview = false
			destroyHTMLWebView(f)
			p.invalidate()
		}
	}
	if f.fs().Local() {
		if p.onOpenExternalFile != nil && f.Path != "" {
			m.Separator()
			if m.Item(i18n.T("gotta.html.open_default_browser")).Chosen() {
				p.openHTMLInDefaultBrowser(f)
			}
		}
		return
	}
	if p.onDownloadRemote != nil {
		m.Separator()
		if m.Item(i18n.T("gotta.html.download_open_browser")).Chosen() {
			p.triggerRemoteHTML(f, false, true)
		}
		if m.Item(i18n.T("gotta.html.save_as_open_browser")).Chosen() {
			p.triggerRemoteHTML(f, true, true)
		}
		m.Separator()
		if m.Item(i18n.T("gotta.html.download_local")).Chosen() {
			p.triggerRemoteHTML(f, true, false)
		}
	}
}

func (p *Pane) htmlBrowserControlBtn(c *ui.Context, u *ui.Theme, f *File) {
	if f == nil {
		ui.Box(c).Size(0, 0)
		return
	}
	if f.fs().Local() {
		if p.onOpenExternalFile == nil || f.Path == "" {
			ui.Box(c).Size(0, 0)
			return
		}
		tip := i18n.T("gotta.html.open_default_browser")
		btn := ui.Box(c).Size(20, 18).Radius(4).Center().Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip).Label(tip)
		if btn.Hovered() {
			btn = btn.Background(theme.PillHover(u))
		}
		col := u.TextMuted
		if btn.Hovered() {
			col = u.Text
		}
		btn.ContextMenu(func(m *ui.Menu) {
			p.htmlActionMenu(m, f)
		}).OnClick(func() {
			p.openHTMLInDefaultBrowser(f)
		}).Children(func() {
			ui.Icon(c, iconExternalLink).Size(11, 11).TextColor(col)
		})
		return
	}
	if p.onDownloadRemote == nil {
		ui.Box(c).Size(0, 0)
		return
	}
	tip := i18n.T("gotta.html.download_open_browser")
	btn := ui.Box(c).Size(20, 18).Radius(4).Center().Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip).Label(tip)
	if btn.Hovered() {
		btn = btn.Background(theme.PillHover(u))
	}
	col := u.TextMuted
	if btn.Hovered() {
		col = u.Text
	}
	btn.PopoverMenuButton(func(m *ui.Menu) {
		p.htmlActionMenu(m, f)
	}).Children(func() {
		ui.Icon(c, iconExternalLink).Size(11, 11).TextColor(col)
	})
}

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
	f.HTMLLoaded = false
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
	f.HTMLLoaded = false
}

func htmlNeedsLoad(f *File) (uint64, bool) {
	if f == nil || f.Buf == nil {
		return 0, false
	}
	ver := f.Buf.Version()
	if !f.HTMLLoaded || f.HTMLRev != ver {
		return ver, true
	}
	return ver, false
}

func (p *Pane) htmlPreviewBody(c *ui.Context, u *ui.Theme, f *File) {
	p.ensureHTMLWebView(f)
	if f.HTMLWeb != nil && !f.HTMLWeb.IsDestroyed() && f.Buf != nil {
		if ver, need := htmlNeedsLoad(f); need {
			f.HTMLLoaded = true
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
				SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			if !f.fs().Local() {
				ui.Row(c).Padding(1, 5).Radius(4).Background(theme.PillActive(u)).Shrink(0).Children(func() {
					ui.Text(c, i18n.T("gotta.html.remote_badge")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						FontWeight(600).TextColor(u.Accent).SingleLine()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Spacer(c)
			p.iconBtn(c, u, icons.Refresh, i18n.T("gotta.browser.reload"), false, func() {
				if f.HTMLWeb != nil && !f.HTMLWeb.IsDestroyed() && f.Buf != nil {
					f.HTMLLoaded = true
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
			p.htmlBrowserControlBtn(c, u, f)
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
					if f.fs().Local() {
						if p.onOpenExternalFile != nil && f.Path != "" {
							ui.Button(c, i18n.T("gotta.html.open_default_browser")).OnClick(func() {
								p.openHTMLInDefaultBrowser(f)
							})
						}
					} else if p.onDownloadRemote != nil {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Button(c, i18n.T("gotta.html.download_open_browser")).OnClick(func() {
								p.triggerRemoteHTML(f, false, true)
							})
							ui.Button(c, i18n.T("gotta.html.save_as_open_browser")).OnClick(func() {
								p.triggerRemoteHTML(f, true, true)
							})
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
