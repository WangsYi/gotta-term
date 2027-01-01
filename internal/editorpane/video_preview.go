package editorpane

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

var iconFilm = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect width="18" height="18" x="3" y="3" rx="2"/><path d="M7 3v18"/><path d="M3 7.5h4"/><path d="M3 12h18"/><path d="M3 16.5h4"/><path d="M17 3v18"/><path d="M17 7.5h4"/><path d="M17 16.5h4"/></svg>`))

const videoRemoteChunkSize = 256 << 10 // 256 KiB read-ahead window for remote range streams

// IsVideoPath reports whether name refers to a previewable video file.
// Note: .ts is intentionally excluded because it conflicts with TypeScript.
func IsVideoPath(name string) bool { return isVideoExt(name) }

func isVideoExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".m4v", ".webm", ".mov", ".ogv", ".mkv", ".avi", ".wmv", ".flv", ".3gp":
		return true
	}
	return false
}

func videoMIME(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	case ".ogv":
		return "video/ogg"
	case ".mkv":
		return "video/x-matroska"
	case ".avi":
		return "video/x-msvideo"
	case ".wmv":
		return "video/x-ms-wmv"
	case ".flv":
		return "video/x-flv"
	case ".3gp":
		return "video/3gpp"
	default:
		return "application/octet-stream"
	}
}

// vfsReadSeeker adapts a remote vfs.FS file into an io.ReadSeeker for
// http.ServeContent so Chromium range probes and seeking stream chunks on
// demand instead of buffering multi-GB videos in memory.
type vfsReadSeeker struct {
	fsys     vfs.FS
	path     string
	size     int64
	off      int64
	buf      []byte
	bufStart int64
}

func (r *vfsReadSeeker) Seek(offset int64, whence int) (int64, error) {
	var target int64
	switch whence {
	case io.SeekStart:
		target = offset
	case io.SeekCurrent:
		target = r.off + offset
	case io.SeekEnd:
		target = r.size + offset
	default:
		return 0, errors.New("invalid whence")
	}
	if target < 0 {
		return 0, errors.New("negative position")
	}
	r.off = target
	return target, nil
}

func (r *vfsReadSeeker) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.off >= r.size {
		return 0, io.EOF
	}
	if r.off >= r.bufStart && r.off < r.bufStart+int64(len(r.buf)) {
		n := copy(p, r.buf[r.off-r.bufStart:])
		r.off += int64(n)
		return n, nil
	}
	want := min(int64(videoRemoteChunkSize), r.size-r.off)
	chunk, err := r.fsys.ReadRange(r.path, r.off, want)
	if len(chunk) == 0 {
		if err != nil {
			return 0, err
		}
		return 0, io.EOF
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, err
	}
	r.bufStart = r.off
	r.buf = chunk
	n := copy(p, chunk)
	r.off += int64(n)
	return n, nil
}

type videoMediaServer struct {
	ln       net.Listener
	srv      *http.Server
	token    string
	baseURL  string
	mediaURL string
	closed   atomic.Bool
}

func newVideoMediaServer(f *File, bgHex, fgHex, mutedHex, unsupportedMsg string) (*videoMediaServer, error) {
	var tokBytes [16]byte
	if _, err := rand.Read(tokBytes[:]); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(tokBytes[:])
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	fsys := f.fs()
	filePath := f.Path
	fileName := f.Name()
	fileSize := f.Size
	modTime := f.ModTime
	mime := videoMIME(fileName)
	prefix := "/" + token + "/"
	mediaPrefix := prefix + "media/"
	escapedName := url.PathEscape(fileName)
	baseURL := fmt.Sprintf("http://%s%s", ln.Addr().String(), prefix)
	mediaURL := baseURL + "media/" + escapedName

	playerHTML := buildVideoPlayerHTML(
		"media/"+escapedName,
		mime,
		bgHex,
		fgHex,
		mutedHex,
		unsupportedMsg,
	)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !strings.HasPrefix(r.URL.Path, prefix) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.URL.Path == prefix {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, playerHTML)
			}
			return
		}
		if strings.HasPrefix(r.URL.Path, mediaPrefix) {
			w.Header().Set("Content-Type", mime)
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Cache-Control", "no-store")
			if fsys.Local() {
				osFile, oerr := os.Open(filePath)
				if oerr != nil {
					http.Error(w, oerr.Error(), http.StatusNotFound)
					return
				}
				defer osFile.Close()
				http.ServeContent(w, r, fileName, modTime, osFile)
				return
			}
			size := fileSize
			if size <= 0 {
				if st, serr := fsys.Stat(filePath); serr == nil {
					size = st.Size
					modTime = st.ModTime
				}
			}
			rs := &vfsReadSeeker{fsys: fsys, path: filePath, size: size}
			http.ServeContent(w, r, fileName, modTime, rs)
			return
		}
		http.NotFound(w, r)
	})

	srv := &http.Server{Handler: handler}
	vs := &videoMediaServer{
		ln:       ln,
		srv:      srv,
		token:    token,
		baseURL:  baseURL,
		mediaURL: mediaURL,
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	return vs, nil
}

func (s *videoMediaServer) Close() {
	if s == nil {
		return
	}
	if s.closed.CompareAndSwap(false, true) {
		_ = s.srv.Close()
	}
}

func buildVideoPlayerHTML(relSrc, mime, bgHex, fgHex, mutedHex, unsupportedMsg string) string {
	escSrc := html.EscapeString(relSrc)
	escMIME := html.EscapeString(mime)
	escBg := html.EscapeString(bgHex)
	escFg := html.EscapeString(fgHex)
	escMuted := html.EscapeString(mutedHex)
	escMsg := html.EscapeString(unsupportedMsg)
	return fmt.Sprintf(`<!doctype html>
<html>
<head>
<meta charset="utf-8">
<style>
html, body {
  margin: 0;
  padding: 0;
  width: 100%%;
  height: 100%%;
  overflow: hidden;
  background: %s;
  color: %s;
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  display: flex;
  align-items: center;
  justify-content: center;
}
video {
  width: 100%%;
  height: 100%%;
  max-width: 100%%;
  max-height: 100%%;
  background: #000;
  outline: none;
}
#err {
  display: none;
  max-width: 440px;
  padding: 18px 22px;
  border-radius: 10px;
  background: rgba(24, 24, 27, 0.92);
  border: 1px solid rgba(255, 255, 255, 0.12);
  color: %s;
  font-size: 13px;
  line-height: 1.5;
  text-align: center;
}
</style>
</head>
<body>
<video id="v" controls playsinline preload="metadata">
  <source id="s" src="%s" type="%s">
</video>
<div id="err">%s</div>
<script>
(function () {
  var v = document.getElementById('v');
  var s = document.getElementById('s');
  var err = document.getElementById('err');
  function showErr() {
    v.style.display = 'none';
    err.style.display = 'block';
  }
  v.addEventListener('error', showErr);
  s.addEventListener('error', showErr);
})();
</script>
</body>
</html>`, escBg, escFg, escMuted, escSrc, escMIME, escMsg)
}

func destroyVideoPreview(f *File) {
	if f == nil {
		return
	}
	if f.VideoOff != nil {
		f.VideoOff()
		f.VideoOff = nil
	}
	if f.VideoWeb != nil {
		wv := f.VideoWeb
		f.VideoWeb = nil
		if !wv.IsDestroyed() {
			wv.Destroy()
		}
	}
	if f.VideoSrv != nil {
		f.VideoSrv.Close()
		f.VideoSrv = nil
	}
	f.VideoWebErr = ""
	f.VideoLoaded = false
}

func (p *Pane) triggerRemoteVideo(f *File, saveAs, openAfter bool) {
	if f == nil || p.onDownloadRemote == nil {
		return
	}
	p.onDownloadRemote(f.fs(), f.Path, nil, saveAs, openAfter)
}

func (p *Pane) ensureVideoWebView(f *File) {
	if f == nil || f.VideoWeb != nil || f.VideoWebErr != "" {
		return
	}
	if !p.canHTMLPreview() {
		f.VideoWebErr = i18n.T("gotta.browser.unavailable")
		return
	}
	bg, fg, muted := "#18181b", "#f4f4f5", "#a1a1aa"
	if p.th != nil {
		if u := p.th.UI(); u != nil {
			bg = fmt.Sprintf("#%02x%02x%02x", u.Background.R, u.Background.G, u.Background.B)
			fg = fmt.Sprintf("#%02x%02x%02x", u.Text.R, u.Text.G, u.Text.B)
			muted = fmt.Sprintf("#%02x%02x%02x", u.TextMuted.R, u.TextMuted.G, u.TextMuted.B)
		}
	}
	if f.VideoSrv == nil {
		srv, err := newVideoMediaServer(f, bg, fg, muted, i18n.T("gotta.video.codec_unsupported"))
		if err != nil {
			f.VideoWebErr = err.Error()
			return
		}
		f.VideoSrv = srv
	}
	wv, err := p.webFactory(mygo.WebViewOptions{
		BackgroundColor: bg,
		Page: mygo.PageOptions{
			Untrusted: true,
			DevTools:  mygo.DevToolsEnabled,
		},
	})
	if err != nil {
		f.VideoWebErr = err.Error()
		return
	}
	pg := wv.Page()
	pg.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if ui.SafeToOpen(req.URL) && p.onOpenURL != nil {
			p.onOpenURL(req.URL)
		}
		return nil
	})
	baseURL := f.VideoSrv.baseURL
	off := pg.OnWillNavigate(func(e *mygo.NavigateEvent) {
		low := strings.ToLower(strings.TrimSpace(e.URL))
		if strings.HasPrefix(low, "about:") || strings.HasPrefix(e.URL, baseURL) {
			return
		}
		if e.UserInitiated && ui.SafeToOpen(e.URL) && p.onOpenURL != nil {
			e.PreventDefault()
			p.onOpenURL(e.URL)
			return
		}
		e.PreventDefault()
	})
	f.VideoWeb = wv
	f.VideoOff = off
	f.VideoLoaded = false
}

func (p *Pane) videoActionMenu(m *ui.Menu, f *File) {
	if f == nil {
		return
	}
	if f.fs().Local() {
		if p.onOpenExternalFile != nil && f.Path != "" {
			if m.Item(i18n.T("gotta.video.open_default_player")).Chosen() {
				p.onOpenExternalFile(f.Path)
			}
		}
		if p.onRevealLocalPath != nil && f.Path != "" {
			if m.Item(i18n.T("file_tree.reveal_explorer")).Chosen() {
				p.onRevealLocalPath(f.Path)
			}
		}
		return
	}
	if p.onDownloadRemote != nil {
		if m.Item(i18n.T("gotta.video.download_open_player")).Chosen() {
			p.triggerRemoteVideo(f, false, true)
		}
		if m.Item(i18n.T("gotta.video.save_as_open_player")).Chosen() {
			p.triggerRemoteVideo(f, true, true)
		}
		m.Separator()
		if m.Item(i18n.T("gotta.html.download_local")).Chosen() {
			p.triggerRemoteVideo(f, true, false)
		}
	}
}

func (p *Pane) videoControlBtn(c *ui.Context, u *ui.Theme, f *File) {
	if f == nil {
		ui.Box(c).Size(0, 0)
		return
	}
	if f.fs().Local() {
		if p.onOpenExternalFile == nil || f.Path == "" {
			ui.Box(c).Size(0, 0)
			return
		}
		tip := i18n.T("gotta.video.open_default_player")
		btn := ui.Box(c).Size(20, 18).Radius(4).Center().Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip).Label(tip)
		if btn.Hovered() {
			btn = btn.Background(theme.PillHover(u))
		}
		col := u.TextMuted
		if btn.Hovered() {
			col = u.Text
		}
		btn.ContextMenu(func(m *ui.Menu) {
			p.videoActionMenu(m, f)
		}).OnClick(func() {
			p.onOpenExternalFile(f.Path)
		}).Children(func() {
			ui.Icon(c, iconExternalLink).Size(11, 11).TextColor(col)
		})
		return
	}
	if p.onDownloadRemote == nil {
		ui.Box(c).Size(0, 0)
		return
	}
	tip := i18n.T("gotta.video.download_open_player")
	btn := ui.Box(c).Size(20, 18).Radius(4).Center().Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip).Label(tip)
	if btn.Hovered() {
		btn = btn.Background(theme.PillHover(u))
	}
	col := u.TextMuted
	if btn.Hovered() {
		col = u.Text
	}
	btn.PopoverMenuButton(func(m *ui.Menu) {
		p.videoActionMenu(m, f)
	}).Children(func() {
		ui.Icon(c, iconExternalLink).Size(11, 11).TextColor(col)
	})
}

func (p *Pane) videoPreviewBody(c *ui.Context, u *ui.Theme, f *File) {
	p.ensureVideoWebView(f)
	if f.VideoWeb != nil && !f.VideoWeb.IsDestroyed() && f.VideoSrv != nil && !f.VideoLoaded {
		f.VideoLoaded = true
		f.VideoWeb.Page().LoadURL(f.VideoSrv.baseURL)
	}

	ui.Column(c).Grow(1).FillWidth().Children(func() {
		// Compact icon-first preview bar with stable child count.
		ui.Row(c).FillWidth().Height(26).Padding(0, 8).Gap(4).
			Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconFilm).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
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
				if f.VideoWeb != nil && !f.VideoWeb.IsDestroyed() && f.VideoSrv != nil {
					f.VideoLoaded = true
					f.VideoWeb.Page().LoadURL(f.VideoSrv.baseURL)
				} else {
					destroyVideoPreview(f)
					p.invalidate()
				}
			})
			p.videoControlBtn(c, u, f)
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		if f.VideoWebErr != "" || f.VideoWeb == nil || f.VideoWeb.IsDestroyed() {
			msg := f.VideoWebErr
			if msg == "" {
				msg = i18n.T("gotta.browser.unavailable")
			}
			ui.Box(c).Grow(1).FillWidth().Center().Padding(20).Children(func() {
				ui.Column(c).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iconFilm).Size(24, 24).TextColor(u.TextMuted)
					ui.Text(c, msg).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
					if f.fs().Local() {
						if p.onOpenExternalFile != nil && f.Path != "" {
							ui.Button(c, i18n.T("gotta.video.open_default_player")).OnClick(func() {
								p.onOpenExternalFile(f.Path)
							})
						}
					} else if p.onDownloadRemote != nil {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Button(c, i18n.T("gotta.video.download_open_player")).OnClick(func() {
								p.triggerRemoteVideo(f, false, true)
							})
							ui.Button(c, i18n.T("gotta.video.save_as_open_player")).OnClick(func() {
								p.triggerRemoteVideo(f, true, true)
							})
						})
					}
				})
			})
			return
		}
		ui.WebView(c, f.VideoWeb).Grow(1).FillWidth()
	})
}
