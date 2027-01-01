package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/theme"
)

func TestScanInlineCodeURL(t *testing.T) {
	cases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080", true},
		{"http://127.0.0.1:18080", "http://127.0.0.1:18080", true},
		{" http://127.0.0.1:8080/api?a=1 ", "http://127.0.0.1:8080/api?a=1", true},
		{"http://a", "http://a", true},
		{"https://su.quark.cn/s/abc123...", "https://su.quark.cn/s/abc123", true},
		{"https://su.quark.cn/s/abc123…", "https://su.quark.cn/s/abc123", true},
		{"https://su.quark.cn/...", "https://su.quark.cn/", true},
		{"https://example.com/path,", "https://example.com/path", true},
		{"https://en.wikipedia.org/wiki/Go_(programming_language)", "https://en.wikipedia.org/wiki/Go_(programming_language)", true},
		{"https://example.com/foo)", "https://example.com/foo", true},
		{"https://example.com/foo。", "https://example.com/foo", true},
		{"https://", "", false},
		{"http://", "", false},
		{"curl http://127.0.0.1:8080", "", false},
		{"http://127.0.0.1:8080 && echo hi", "", false},
		{"http://127.0.0.1:8080/a b", "", false},
		{"javascript:alert(1)", "", false},
		{"D:\\code\\xmovie\\.xmovie-data", "", false},
		{"", "", false},
	}

	for _, tc := range cases {
		got, ok := scanInlineCodeURL(tc.in)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("scanInlineCodeURL(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestScanMarkdownLinkWindowsPaths(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []inlineRun
	}{
		{
			name: "angle bracket windows dir trailing backslash",
			in:   `[data](<D:\code\xmovie\>)`,
			want: []inlineRun{{text: "data", url: `D:\code\xmovie\`}},
		},
		{
			name: "bare windows dir trailing backslash",
			in:   `[data](D:\code\xmovie\)`,
			want: []inlineRun{{text: "data", url: `D:\code\xmovie\`}},
		},
		{
			name: "angle bracket windows dir with spaces",
			in:   `[docs](<D:\code\my docs\.xmovie-data>)`,
			want: []inlineRun{{text: "docs", url: `D:\code\my docs\.xmovie-data`}},
		},
		{
			name: "windows dir dot segment",
			in:   `[data](D:\code\xmovie\.xmovie-data)`,
			want: []inlineRun{{text: "data", url: `D:\code\xmovie\.xmovie-data`}},
		},
		{
			name: "code wrapped url link",
			in:   "[`http://127.0.0.1:8080`](http://127.0.0.1:8080)",
			want: []inlineRun{{text: "http://127.0.0.1:8080", url: "http://127.0.0.1:8080", code: true}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseInlineRuns(tc.in)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("parseInlineRuns(%q) = %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}

func TestRenderMarkdownLinksClickableInsideSelectable(t *testing.T) {
	var openedURLs []string
	var openedFiles []string
	cb := mdCallbacks{
		openURL: func(u string) {
			openedURLs = append(openedURLs, u)
		},
		resolveRef: func(raw string) (string, int, int, bool) {
			return parseFileRef(raw)
		},
		openFile: func(abs string, ln, col int) {
			openedFiles = append(openedFiles, abs)
		},
	}

	md := "" +
		"Web UI: `http://127.0.0.1:8080` and API: `http://127.0.0.1:18080`\n\n" +
		"Share: `https://su.quark.cn/s/abc123...` or `https://su.quark.cn/s/def456…`\n\n" +
		"Bare: https://example.com/bare and [named](https://example.com/named)\n\n" +
		"Non-link command: `curl http://127.0.0.1:9999`\n\n" +
		"Dir: `D:\\code\\xmovie\\.xmovie-data` and [dirlink](<D:\\code\\xmovie\\sub dir\\>)\n\n" +
		"Posix: `/srv/app/main.go` and [posix](</srv/my app/index.html>)"

	// Wrap in a Selectable() column just like AgentSessionPane assistant messages.
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Padding(8).Selectable().Children(func() {
			renderMarkdown(c, theme.Dark.UI(), md, nil, cb)
		})
	}, 960, 600)
	tt.Frame()

	clickExact := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("could not find %q in rendered texts: %v", label, tt.Texts())
		}
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt.Frame()
	}

	clickExact("http://127.0.0.1:8080")
	clickExact("http://127.0.0.1:18080")
	clickExact("https://su.quark.cn/s/abc123...")
	clickExact("https://su.quark.cn/s/def456…")
	clickExact("https://example.com/bare")
	clickExact("named")
	// Non-link inline code command must NOT be emitted as an interactive child element.
	if _, ok := tt.Find("curl http://127.0.0.1:9999"); ok {
		t.Fatalf("expected non-link inline code command not to be interactive")
	}
	if !tt.HasText("curl http://127.0.0.1:9999") {
		t.Fatalf("expected non-link inline code text still rendered")
	}

	wantURLs := []string{
		"http://127.0.0.1:8080",
		"http://127.0.0.1:18080",
		"https://su.quark.cn/s/abc123",
		"https://su.quark.cn/s/def456",
		"https://example.com/bare",
		"https://example.com/named",
	}
	if !slices.Equal(openedURLs, wantURLs) {
		t.Fatalf("openedURLs = %v, want %v", openedURLs, wantURLs)
	}

	clickExact(`D:\code\xmovie\.xmovie-data`)
	clickExact("dirlink")
	clickExact("/srv/app/main.go")
	clickExact("posix")

	wantFiles := []string{
		`D:\code\xmovie\.xmovie-data`,
		`D:\code\xmovie\sub dir\`,
		"/srv/app/main.go",
		"/srv/my app/index.html",
	}
	if !slices.Equal(openedFiles, wantFiles) {
		t.Fatalf("openedFiles = %v, want %v", openedFiles, wantFiles)
	}
}

func TestAgentSessionPaneInlineCodeURLClickable(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	var openedURLs []string
	w.onOpenURL = func(u string) { openedURLs = append(openedURLs, u) }

	dir := t.TempDir()
	dataDir := filepath.Join(dir, ".xmovie-data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sampleFile := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(sampleFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Confirm parseFileRef still rejects bare non-path words.
	for _, bad := range []string{"hello", "status", "localhost", "127.0.0.1:8080", "--flag"} {
		if _, _, _, ok := parseFileRef(bad); ok {
			t.Fatalf("parseFileRef(%q) unexpectedly matched as file ref", bad)
		}
	}

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "agy",
		Protocol: "acp",
		TargetID: "local",
		Cwd:      dir,
		State:    agentproto.StateDone,
		Entries: []agentproto.Entry{
			{
				ID:   "a-1",
				Kind: agentproto.EntryAssistant,
				Text: "Server: `http://127.0.0.1:8080` and API: `http://127.0.0.1:18080` and link [open](https://su.quark.cn/s/xyz) and file `sample.go` and dir `" + dataDir + "`",
			},
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: dir})
	w.pushTabIn(pane, "Agy", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	for _, target := range []string{"http://127.0.0.1:8080", "http://127.0.0.1:18080", "open"} {
		if err := tt.Click(target); err != nil {
			t.Fatalf("click %q failed: %v", target, err)
		}
		tt.Frame()
	}

	want := []string{"http://127.0.0.1:8080", "http://127.0.0.1:18080", "https://su.quark.cn/s/xyz"}
	if !slices.Equal(openedURLs, want) {
		t.Fatalf("openedURLs = %v, want %v", openedURLs, want)
	}

	// Verify resolveChatFileRef accepts the real local directory path and rejects bare non-path words.
	if got, _, _, ok := pane.resolveChatFileRef(dataDir); !ok || filepath.Clean(got) != filepath.Clean(dataDir) {
		t.Fatalf("resolveChatFileRef(%q) = (%q, %v), want (%q, true)", dataDir, got, ok, dataDir)
	}
	if _, _, _, ok := pane.resolveChatFileRef("notapath"); ok {
		t.Fatalf("resolveChatFileRef(notapath) unexpectedly succeeded")
	}

	// Click the inline-code directory path -> opens and pins it in Explorer via OpenProjectInExplorer.
	rDir, okDir := tt.Find(dataDir)
	if !okDir {
		t.Fatalf("could not find directory link %q in texts: %v", dataDir, tt.Texts())
	}
	tt.ClickAt(rDir.X+rDir.W/2, rDir.Y+rDir.H/2)
	exp := w.Explorer()
	if exp == nil || !w.rightOpen || w.rightPage != rightFiles {
		t.Fatalf("expected files inspector open after clicking dir link (rightOpen=%v rightPage=%v exp=%v rDir=%+v)", w.rightOpen, w.rightPage, exp != nil, rDir)
	}
	if exp.auto {
		t.Fatalf("expected explorer auto-follow disabled after OpenProjectInExplorer")
	}
	if filepath.Clean(exp.root) != filepath.Clean(dataDir) {
		t.Fatalf("expected explorer rooted at %q after clicking dir link, got %q (lastReveal=%q)", dataDir, exp.root, exp.lastReveal)
	}
	tt.Frame()
	if exp.auto || filepath.Clean(exp.root) != filepath.Clean(dataDir) {
		t.Fatalf("expected explorer root to stay pinned at %q after frame, got %q (auto=%v)", dataDir, exp.root, exp.auto)
	}
}

func TestRightClickFileAndFolderLinksLocalOnly(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	var revealed []string
	w.onRevealLocalPath = func(p string) {
		revealed = append(revealed, filepath.Clean(p))
	}

	dir := t.TempDir()
	dataDir := filepath.Join(dir, "clips")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sampleFile := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(sampleFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	openPathLbl := i18n.T("gotta.chat.open_path")

	// Local session: file link, folder link, tool-call chip have Open in Explorer; web link does not.
	localSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "agy",
		Protocol: "acp",
		TargetID: "local",
		Cwd:      dir,
		State:    agentproto.StateDone,
		Entries: []agentproto.Entry{
			{
				ID:         "tc-1",
				Kind:       agentproto.EntryToolCall,
				ToolName:   "Read",
				ToolStatus: "done",
				ToolDetail: sampleFile,
			},
			{
				ID:   "a-1",
				Kind: agentproto.EntryAssistant,
				Text: "File `sample.go`, folder `" + dataDir + "`, and web [site](https://example.com).",
			},
		},
	})
	localPane := NewAgentSessionPane(w, localSess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: dir})
	w.pushTabIn(localPane, "LocalAgy", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	// Right-click inline file link.
	rFile, ok := tt.Find("sample.go")
	if !ok {
		t.Fatalf("missing file link sample.go in %v", tt.Texts())
	}
	tt.RightClickAt(rFile.X+rFile.W/2, rFile.Y+rFile.H/2)
	tt.Frame()
	if !slices.Contains(tt.Menu(), openPathLbl) {
		t.Fatalf("local file link menu %v missing %q", tt.Menu(), openPathLbl)
	}
	if err := tt.ChooseMenuItem(openPathLbl); err != nil {
		t.Fatal(err)
	}

	// Right-click inline folder link.
	rDir, ok := tt.Find(dataDir)
	if !ok {
		t.Fatalf("missing folder link %q in %v", dataDir, tt.Texts())
	}
	tt.RightClickAt(rDir.X+rDir.W/2, rDir.Y+rDir.H/2)
	tt.Frame()
	if !slices.Contains(tt.Menu(), openPathLbl) {
		t.Fatalf("local folder link menu %v missing %q", tt.Menu(), openPathLbl)
	}
	if err := tt.ChooseMenuItem(openPathLbl); err != nil {
		t.Fatal(err)
	}

	// Right-click web link -> must NOT offer Open in Explorer.
	rWeb, ok := tt.Find("site")
	if !ok {
		t.Fatalf("missing web link site in %v", tt.Texts())
	}
	tt.RightClickAt(rWeb.X+rWeb.W/2, rWeb.Y+rWeb.H/2)
	tt.Frame()
	if slices.Contains(tt.Menu(), openPathLbl) {
		t.Fatalf("web link menu %v unexpectedly contained %q", tt.Menu(), openPathLbl)
	}
	tt.CloseMenu()

	// Also verify tool-call file chip menu directly via local & remote sessions.
	localChipMenu := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Size(120, 30).Label("chip").ContextMenu(func(m *ui.Menu) {
			localPane.chatFileChipMenu(m, sampleFile, 12, 1)
		})
	}, 240, 120)
	localChipMenu.Frame()
	if err := localChipMenu.RightClick("chip"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(localChipMenu.Menu(), openPathLbl) {
		t.Fatalf("local tool-call chip menu %v missing %q", localChipMenu.Menu(), openPathLbl)
	}
	if err := localChipMenu.ChooseMenuItem(openPathLbl); err != nil {
		t.Fatal(err)
	}

	wantRevealed := []string{filepath.Clean(sampleFile), filepath.Clean(dataDir), filepath.Clean(sampleFile)}
	if !slices.Equal(revealed, wantRevealed) {
		t.Fatalf("revealed = %v, want %v", revealed, wantRevealed)
	}

	// Remote SSH session: file and folder links must NOT offer Open in Explorer.
	w2 := newWS(t)
	defer w2.CloseSources()
	w2.onRevealLocalPath = func(p string) {
		t.Errorf("unexpected revealLocalPath on SSH session: %q", p)
	}
	remoteSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "agy",
		Protocol: "acp",
		TargetID: "ssh:devbox",
		Cwd:      "/srv/app",
		State:    agentproto.StateDone,
		Entries: []agentproto.Entry{
			{
				ID:   "ra-1",
				Kind: agentproto.EntryAssistant,
				Text: "Remote file `/srv/app/main.go` and folder `/srv/app/clips/`.",
			},
		},
	})
	remotePane := NewAgentSessionPane(w2, remoteSess, LaunchAgentRequest{TargetID: "ssh:devbox", AgentID: "agy", Cwd: "/srv/app"})
	w2.pushTabIn(remotePane, "RemoteAgy", w2.curSpaceKey())

	tt2 := ui.NewTester(func(c *ui.Context) { w2.View(c) }, 1280, 820)
	tt2.Frame()
	for _, target := range []string{"/srv/app/main.go", "/srv/app/clips/"} {
		r, ok := tt2.Find(target)
		if !ok {
			t.Fatalf("missing remote link %q in %v", target, tt2.Texts())
		}
		tt2.RightClickAt(r.X+r.W/2, r.Y+r.H/2)
		tt2.Frame()
		menu := tt2.Menu()
		if slices.Contains(menu, openPathLbl) {
			t.Fatalf("remote link %q menu %v unexpectedly contained %q", target, menu, openPathLbl)
		}
		if !slices.Contains(menu, i18n.T("gotta.chat.open_file")) || !slices.Contains(menu, i18n.T("gotta.chat.copy_path")) {
			t.Fatalf("remote link %q menu %v missing expected items", target, menu)
		}
		tt2.CloseMenu()
	}

	// Verify remote tool-call chip menu omits Open in Explorer but includes Locate in Files.
	locateLbl := i18n.T("gotta.chat.locate_in_files")
	remoteChipMenu := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Size(120, 30).Label("rchip").ContextMenu(func(m *ui.Menu) {
			remotePane.chatFileChipMenu(m, "/srv/app/main.go", 1, 1)
		})
	}, 240, 120)
	remoteChipMenu.Frame()
	if err := remoteChipMenu.RightClick("rchip"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(remoteChipMenu.Menu(), openPathLbl) {
		t.Fatalf("remote tool-call chip menu %v unexpectedly contained %q", remoteChipMenu.Menu(), openPathLbl)
	}
	if !slices.Contains(remoteChipMenu.Menu(), locateLbl) {
		t.Fatalf("remote tool-call chip menu %v missing %q", remoteChipMenu.Menu(), locateLbl)
	}
}

func TestRightClickLocateInRightExplorer(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	dir := t.TempDir()
	nestedDir := filepath.Join(dir, "nested", "sub")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	nestedFile := filepath.Join(nestedDir, "item.go")
	if err := os.WriteFile(nestedFile, []byte("package sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hiddenDir := filepath.Join(dir, ".xmovie-data")
	if err := os.MkdirAll(hiddenDir, 0o755); err != nil {
		t.Fatal(err)
	}

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "agy",
		Protocol: "acp",
		TargetID: "local",
		Cwd:      dir,
		State:    agentproto.StateDone,
		Entries: []agentproto.Entry{
			{
				ID:   "a-1",
				Kind: agentproto.EntryAssistant,
				Text: "Inspect `nested/sub/item.go` and hidden `" + hiddenDir + "`.",
			},
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: dir})
	w.pushTabIn(pane, "LocateAgy", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	locateLbl := i18n.T("gotta.chat.locate_in_files")

	// 1. Right-click nested file link -> Locate in Files opens right sidebar, expands parents, selects item.go.
	rFile, ok := tt.Find("nested/sub/item.go")
	if !ok {
		t.Fatalf("missing nested file link in %v", tt.Texts())
	}
	tt.RightClickAt(rFile.X+rFile.W/2, rFile.Y+rFile.H/2)
	tt.Frame()
	if !slices.Contains(tt.Menu(), locateLbl) {
		t.Fatalf("local file menu %v missing %q", tt.Menu(), locateLbl)
	}
	if err := tt.ChooseMenuItem(locateLbl); err != nil {
		t.Fatal(err)
	}
	exp := w.Explorer()
	if exp == nil || !w.rightOpen || w.rightPage != rightFiles {
		t.Fatalf("expected right Files inspector open (rightOpen=%v rightPage=%v exp=%v)", w.rightOpen, w.rightPage, exp != nil)
	}
	if exp.auto {
		t.Fatal("expected explorer auto-follow disabled after Locate in Files")
	}
	wantFile := filepath.Clean(nestedFile)
	for i := 0; i < 60 && exp.selPath != wantFile; i++ {
		time.Sleep(10 * time.Millisecond)
		tt.Frame()
	}
	if exp.selPath != wantFile {
		t.Fatalf("exp.selPath = %q, want %q (root=%q reveal=%q)", exp.selPath, wantFile, exp.root, exp.reveal)
	}

	// 2. Right-click hidden directory link -> enables ShowHidden, reloads, selects .xmovie-data.
	rHidden, ok := tt.Find(hiddenDir)
	if !ok {
		t.Fatalf("missing hidden dir link %q in %v", hiddenDir, tt.Texts())
	}
	tt.RightClickAt(rHidden.X+rHidden.W/2, rHidden.Y+rHidden.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem(locateLbl); err != nil {
		t.Fatal(err)
	}
	wantHidden := filepath.Clean(hiddenDir)
	for i := 0; i < 60 && exp.selPath != wantHidden; i++ {
		time.Sleep(10 * time.Millisecond)
		tt.Frame()
	}
	if exp.selPath != wantHidden {
		t.Fatalf("exp.selPath = %q, want hidden dir %q (showHidden=%v root=%q)", exp.selPath, wantHidden, exp.tree.ShowHidden, exp.root)
	}
}

func TestWindowsExplorerPath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"E:/work/foo/bar.go", `E:\work\foo\bar.go`},
		{"//wsl.localhost/Ubuntu/home/u/proj", `\\wsl.localhost\Ubuntu\home\u\proj`},
	}
	for _, tc := range cases {
		if got := windowsExplorerPath(tc.in); got != tc.want {
			t.Errorf("windowsExplorerPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
