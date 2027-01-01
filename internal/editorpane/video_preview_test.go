package editorpane

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/vfs"
)

func TestIsVideoPathAndMIME(t *testing.T) {
	yes := []struct {
		name string
		mime string
	}{
		{"clip.mp4", "video/mp4"},
		{"CLIP.M4V", "video/mp4"},
		{"demo.webm", "video/webm"},
		{"movie.mov", "video/quicktime"},
		{"sample.ogv", "video/ogg"},
		{"film.mkv", "video/x-matroska"},
		{"old.avi", "video/x-msvideo"},
		{"clip.wmv", "video/x-ms-wmv"},
		{"clip.flv", "video/x-flv"},
		{"phone.3gp", "video/3gpp"},
	}
	for _, tc := range yes {
		if !IsVideoPath(tc.name) {
			t.Errorf("IsVideoPath(%q) = false, want true", tc.name)
		}
		if got := videoMIME(tc.name); got != tc.mime {
			t.Errorf("videoMIME(%q) = %q, want %q", tc.name, got, tc.mime)
		}
	}
	for _, no := range []string{"app.ts", "view.tsx", "main.go", "index.html", "photo.png", "song.mp3", "notes.md"} {
		if IsVideoPath(no) {
			t.Errorf("IsVideoPath(%q) = true, want false", no)
		}
	}
}

type noFullReadRemoteFS struct {
	*vfs.MemFS
	fakeSize  int64
	readCalls int
}

func (f *noFullReadRemoteFS) Local() bool { return false }

func (f *noFullReadRemoteFS) Stat(path string) (vfs.Entry, error) {
	return vfs.Entry{Name: f.Base(path), Dir: false, Size: f.fakeSize, ModTime: time.Now()}, nil
}

func (f *noFullReadRemoteFS) Read(path string) ([]byte, error) {
	f.readCalls++
	return nil, errors.New("unexpected full Read on video file")
}

func (f *noFullReadRemoteFS) ReadRange(path string, off, n int64) ([]byte, error) {
	f.readCalls++
	return nil, errors.New("unexpected ReadRange during probe")
}

func TestVideoOpensWithoutFullReadEvenOverMaxOpenSize(t *testing.T) {
	dir := t.TempDir()
	localPath := filepath.Join(dir, "big.mp4")
	// Write a small valid local file, pass small limit to prove video intercepts before maxOpenSize/fileLog.
	if err := os.WriteFile(localPath, []byte("0123456789abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := New(nil)
	defer p.Close()
	p.SetLargeFileLimit(4)
	if err := p.OpenFile(localPath, 0, 0); err != nil {
		t.Fatal(err)
	}
	f := p.Active()
	if f == nil || f.Kind != fileVideo || f.Log != nil || f.Buf != nil || !f.ReadOnly {
		t.Fatalf("expected local video to open as read-only fileVideo without fileLog/Buf, got %+v", f)
	}

	// Remote >4 MiB video must never invoke Read or ReadRange during open probe.
	rfs := &noFullReadRemoteFS{MemFS: vfs.NewMemFS(), fakeSize: 16 << 20}
	if err := p.OpenFileFS(rfs, "/srv/videos/huge.mp4", 0, 0); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 900, 600)
	for i := 0; i < 40 && p.Active().Loading; i++ {
		time.Sleep(10 * time.Millisecond)
		tt.Frame()
	}
	rf := p.Active()
	if rf == nil || rf.Kind != fileVideo || rf.Log != nil || rf.Buf != nil {
		t.Fatalf("expected remote video to open as fileVideo without fileLog/Buf, got %+v", rf)
	}
	if rfs.readCalls != 0 {
		t.Fatalf("expected 0 read calls during remote video open probe, got %d", rfs.readCalls)
	}
}

func TestVideoMediaServerLocalAndRemoteRange(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789abcdefghijklmnopqrstuvwxyz"), 200)
	dir := t.TempDir()
	localPath := filepath.Join(dir, "sample.mp4")
	if err := os.WriteFile(localPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	mem := vfs.NewMemFS()
	mem.AddFile("/srv/sample.mp4", string(payload))

	cases := []struct {
		name string
		file *File
	}{
		{
			name: "local",
			file: &File{Path: localPath, FS: vfs.Local, Size: int64(len(payload)), ModTime: time.Now()},
		},
		{
			name: "remote_memfs",
			file: &File{Path: "/srv/sample.mp4", FS: mem, Size: int64(len(payload)), ModTime: time.Now()},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, err := newVideoMediaServer(tc.file, "#18181b", "#f4f4f5", "#a1a1aa", "unsupported <format>")
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close()

			// 1. Player HTML page.
			resp, err := http.Get(srv.baseURL)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET player status = %d, want 200", resp.StatusCode)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
				t.Fatalf("GET player Content-Type = %q", ct)
			}
			htmlStr := string(body)
			if !strings.Contains(htmlStr, "<video") || !strings.Contains(htmlStr, "media/") || !strings.Contains(htmlStr, "unsupported &lt;format&gt;") {
				t.Fatalf("unexpected player HTML: %s", htmlStr)
			}

			// 2. Range request (206 Partial Content).
			req, _ := http.NewRequest(http.MethodGet, srv.mediaURL, nil)
			req.Header.Set("Range", "bytes=10-29")
			resp, err = http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			chunk, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusPartialContent {
				t.Fatalf("Range status = %d, want 206", resp.StatusCode)
			}
			if ct := resp.Header.Get("Content-Type"); ct != "video/mp4" {
				t.Fatalf("Range Content-Type = %q, want video/mp4", ct)
			}
			if cr := resp.Header.Get("Content-Range"); !strings.HasPrefix(cr, "bytes 10-29/") {
				t.Fatalf("Range Content-Range = %q", cr)
			}
			if !bytes.Equal(chunk, payload[10:30]) {
				t.Fatalf("Range payload = %q, want %q", chunk, payload[10:30])
			}

			// 3. Invalid token rejected with 403.
			badURL := strings.Replace(srv.mediaURL, "/"+srv.token+"/", "/wrongtoken/", 1)
			resp, err = http.Get(badURL)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("wrong token status = %d, want 403", resp.StatusCode)
			}

			// 4. POST rejected with 405.
			resp, err = http.Post(srv.baseURL, "text/plain", nil)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusMethodNotAllowed {
				t.Fatalf("POST status = %d, want 405", resp.StatusCode)
			}

			// 5. Close shuts down listener cleanly.
			srv.Close()
			srv.Close() // idempotent
			if _, err := http.Get(srv.baseURL); err == nil {
				t.Fatalf("expected GET after Close to fail")
			}
		})
	}
}

func TestVideoPreviewUIAndFallbackControls(t *testing.T) {
	dir := t.TempDir()
	localPath := filepath.Join(dir, "demo.mp4")
	if err := os.WriteFile(localPath, []byte("fake mp4 bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	p := New(nil)
	defer p.Close()
	p.SetWebViewFactory(func(mygo.WebViewOptions) (*mygo.WebView, error) {
		return nil, errors.New("headless stub")
	})
	p.htmlWebAvail = func() bool { return true }

	var openedExternal string
	p.SetOnOpenExternalFile(func(path string) { openedExternal = path })
	type dlCall struct {
		path      string
		saveAs    bool
		openAfter bool
	}
	var dlCalls []dlCall
	p.SetOnDownloadRemote(func(_ vfs.FS, remotePath string, _ []byte, saveAs, openAfter bool) {
		dlCalls = append(dlCalls, dlCall{path: remotePath, saveAs: saveAs, openAfter: openAfter})
	})

	// Local video fallback button opens system default player.
	if err := p.OpenFile(localPath, 0, 0); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 900, 600)
	tt.Frame()

	btnLbl := i18n.T("gotta.video.open_default_player")
	r, ok := tt.Find(btnLbl)
	if !ok {
		t.Fatalf("missing local player button %q in %v", btnLbl, tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if openedExternal != localPath {
		t.Fatalf("onOpenExternalFile got %q, want %q", openedExternal, localPath)
	}
	localFile := p.Active()
	if localFile.VideoSrv == nil {
		t.Fatal("expected VideoSrv started before WebView error fallback")
	}
	srv := localFile.VideoSrv
	p.CloseTab(0)
	if !srv.closed.Load() {
		t.Fatal("expected CloseTab to close VideoSrv")
	}

	// Remote video shows Remote badge and download/open player popover menu.
	if err := p.OpenFileFS(fakeRemoteHTMLFS{}, localPath, 0, 0); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40 && p.Active().Loading; i++ {
		time.Sleep(10 * time.Millisecond)
		tt.Frame()
	}
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.html.remote_badge")) {
		t.Fatalf("expected Remote badge for remote video in %v", tt.Texts())
	}
	dlBtn := i18n.T("gotta.video.download_open_player")
	br, ok := tt.Find(dlBtn)
	if !ok {
		t.Fatalf("missing remote video action button %q in %v", dlBtn, tt.Texts())
	}
	tt.ClickAt(br.X+br.W/2, br.Y+br.H/2)
	tt.Frame()
	menu := tt.Menu()
	for _, want := range []string{
		i18n.T("gotta.video.download_open_player"),
		i18n.T("gotta.video.save_as_open_player"),
		i18n.T("gotta.html.download_local"),
	} {
		if !slices.Contains(menu, want) {
			t.Fatalf("remote video menu %v missing %q", menu, want)
		}
	}
	if err := tt.ChooseMenuItem(i18n.T("gotta.video.download_open_player")); err != nil {
		t.Fatal(err)
	}
	if len(dlCalls) != 1 || dlCalls[0].saveAs || !dlCalls[0].openAfter {
		t.Fatalf("unexpected dlCalls: %+v", dlCalls)
	}
}

func TestEditorMarkdownPreviewLinkMenuLocalOnly(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "assets")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(targetFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	mdPath := filepath.Join(dir, "README.md")
	mdContent := "See [notes](notes.txt), [folder](assets), and [web](https://example.com)."
	if err := os.WriteFile(mdPath, []byte(mdContent), 0o644); err != nil {
		t.Fatal(err)
	}

	var revealed []string
	var located []string
	p := New(nil)
	defer p.Close()
	p.SetOnRevealLocalPath(func(localPath string) {
		revealed = append(revealed, localPath)
	})
	p.SetOnLocateInExplorer(func(_ vfs.FS, path string) {
		located = append(located, path)
	})
	if err := p.OpenFile(mdPath, 0, 0); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 900, 600)
	tt.Frame()

	openPathLbl := i18n.T("gotta.chat.open_path")
	locateLbl := i18n.T("gotta.chat.locate_in_files")

	// Local file link -> has both Locate in Files and Open in Explorer.
	if err := tt.RightClick("notes"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(tt.Menu(), locateLbl) || !slices.Contains(tt.Menu(), openPathLbl) {
		t.Fatalf("local file link menu %v missing expected items (%q, %q)", tt.Menu(), locateLbl, openPathLbl)
	}
	if err := tt.ChooseMenuItem(openPathLbl); err != nil {
		t.Fatal(err)
	}
	if err := tt.RightClick("notes"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(locateLbl); err != nil {
		t.Fatal(err)
	}

	// Local folder link -> has both Locate in Files and Open in Explorer.
	if err := tt.RightClick("folder"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(tt.Menu(), locateLbl) || !slices.Contains(tt.Menu(), openPathLbl) {
		t.Fatalf("local folder link menu %v missing expected items (%q, %q)", tt.Menu(), locateLbl, openPathLbl)
	}
	if err := tt.ChooseMenuItem(openPathLbl); err != nil {
		t.Fatal(err)
	}

	wantRevealed := []string{targetFile, subDir}
	if !slices.Equal(revealed, wantRevealed) {
		t.Fatalf("revealed = %v, want %v", revealed, wantRevealed)
	}

	// Web link -> must NOT have Locate in Files or Open in Explorer.
	if err := tt.RightClick("web"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(tt.Menu(), openPathLbl) || slices.Contains(tt.Menu(), locateLbl) {
		t.Fatalf("web link menu %v unexpectedly contained file reveal items", tt.Menu())
	}
	tt.CloseMenu()

	// Remote markdown preview -> HAS Locate in Files, must NOT have Open in Explorer.
	p2 := New(nil)
	defer p2.Close()
	p2.SetOnRevealLocalPath(func(localPath string) {
		t.Errorf("unexpected revealLocalPath on remote file: %q", localPath)
	})
	p2.SetOnLocateInExplorer(func(_ vfs.FS, path string) {
		located = append(located, "remote:"+path)
	})
	if err := p2.OpenFileFS(fakeRemoteHTMLFS{}, mdPath, 0, 0); err != nil {
		t.Fatal(err)
	}
	tt2 := ui.NewTester(func(c *ui.Context) { p2.View(c) }, 900, 600)
	for i := 0; i < 40 && p2.Active().Loading; i++ {
		time.Sleep(10 * time.Millisecond)
		tt2.Frame()
	}
	tt2.Frame()
	if err := tt2.RightClick("notes"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(tt2.Menu(), openPathLbl) {
		t.Fatalf("remote markdown link menu %v unexpectedly contained %q", tt2.Menu(), openPathLbl)
	}
	if !slices.Contains(tt2.Menu(), locateLbl) {
		t.Fatalf("remote markdown link menu %v missing %q", tt2.Menu(), locateLbl)
	}
	if err := tt2.ChooseMenuItem(locateLbl); err != nil {
		t.Fatal(err)
	}
	wantLocated := []string{targetFile, "remote:" + targetFile}
	if !slices.Equal(located, wantLocated) {
		t.Fatalf("located = %v, want %v", located, wantLocated)
	}
}
