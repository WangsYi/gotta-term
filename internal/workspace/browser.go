package workspace

import (
	"errors"
	"strings"

	"github.com/egoist/mygo"

	"gotta/internal/browserpane"
)

func (w *Workspace) webViewFactory() func(opts mygo.WebViewOptions) (*mygo.WebView, error) {
	return func(opts mygo.WebViewOptions) (*mygo.WebView, error) {
		if w == nil || w.Win == nil {
			return nil, errors.New("browser: no native window available")
		}
		return w.Win.NewWebView(opts)
	}
}

func (w *Workspace) newBrowserPane(initialURL string) *browserpane.Pane {
	bp := browserpane.New(w.CurrentTheme(), w.webViewFactory(), initialURL)
	bp.SetOnChange(func() { w.post(func() { w.changed() }) })
	bp.SetOnTitle(func(string) { w.post(func() { w.changed() }) })
	bp.SetOnOpenExternal(func(raw string) { w.post(func() { w.openExternalURL(raw) }) })
	bp.SetClipboard(func(s string) { w.writeClip(s) })
	return bp
}

// OpenBrowser opens a lightweight lazy WebView browser as a new tab.
// When initialURL is empty, no browser engine process is started until the user navigates.
func (w *Workspace) OpenBrowser(initialURL string) *browserpane.Pane {
	bp := w.newBrowserPane(strings.TrimSpace(initialURL))
	w.pushTabIn(bp, bp.Title(), w.curSpaceKey())
	w.changed()
	return bp
}

// OpenBrowserSplit opens a lightweight lazy WebView browser in a right horizontal split.
func (w *Workspace) OpenBrowserSplit(initialURL string) *browserpane.Pane {
	t := w.ActiveTab()
	if t == nil {
		return w.OpenBrowser(initialURL)
	}
	bp := w.newBrowserPane(strings.TrimSpace(initialURL))
	t.SplitContent(w, DirH, bp, true)
	w.changed()
	return bp
}
