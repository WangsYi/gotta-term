package editorpane

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/i18n"
	"gotta/internal/lsp"
	"gotta/internal/theme"
)

func TestLSPUI_DemoStateBreadcrumbsDockAndFooter(t *testing.T) {
	prevLang := i18n.Current()
	i18n.Set(i18n.LangEN)
	t.Cleanup(func() { i18n.Set(prevLang) })

	dir := t.TempDir()
	csFile := filepath.Join(dir, "src", "Service.cs")
	_ = os.MkdirAll(filepath.Dir(csFile), 0o755)
	code := "namespace Demo;\n\npublic class OrderService {\n    public int Total(int count) {\n        return count * 2;\n    }\n}\n"
	_ = os.WriteFile(csFile, []byte(code), 0o644)

	ep := New(theme.Dark)
	defer ep.Close()
	if err := ep.OpenFile(csFile, 5, 10); err != nil {
		t.Fatal(err)
	}

	var copiedText, openedConfig string
	var jumpedPath string
	var jumpedLine, jumpedCol int
	ep.SetOnCopyText(func(text string) { copiedText = text })
	ep.SetOnOpenConfig(func(path string) { openedConfig = path })
	ep.SetOnOpenLocation(func(path string, line, col int) {
		jumpedPath, jumpedLine, jumpedCol = path, line, col
	})

	pct := 65
	ep.ApplyDemoLSPState(
		lsp.ServerStatus{
			RootPath:    dir,
			ServerID:    "csharp",
			ServerName:  "csharp-ls",
			State:       lsp.StateIndexing,
			Message:     "Loading workspace",
			Percent:     &pct,
			InstallHint: "dotnet tool install --global csharp-ls",
		},
		[]lsp.Diagnostic{
			{
				Range:    lsp.Range{Start: lsp.Position{Line: 4, Character: 15}, End: lsp.Position{Line: 4, Character: 20}},
				Severity: lsp.SeverityError,
				Code:     "CS0103",
				Source:   "csharp-ls",
				Message:  "Unresolved identifier 'count'",
			},
			{
				Range:    lsp.Range{Start: lsp.Position{Line: 2, Character: 13}, End: lsp.Position{Line: 2, Character: 25}},
				Severity: lsp.SeverityWarning,
				Code:     "IDE0040",
				Source:   "csharp-ls",
				Message:  "Accessibility modifiers required",
			},
		},
		[]lsp.DocumentSymbol{
			{
				Name:           "OrderService",
				Detail:         "class",
				Kind:           lsp.SymbolClass,
				Range:          lsp.Range{Start: lsp.Position{Line: 2, Character: 0}, End: lsp.Position{Line: 6, Character: 1}},
				SelectionRange: lsp.Range{Start: lsp.Position{Line: 2, Character: 13}, End: lsp.Position{Line: 2, Character: 25}},
				Children: []lsp.DocumentSymbol{
					{
						Name:           "Total",
						Detail:         "(int) -> int",
						Kind:           lsp.SymbolMethod,
						Range:          lsp.Range{Start: lsp.Position{Line: 3, Character: 4}, End: lsp.Position{Line: 5, Character: 5}},
						SelectionRange: lsp.Range{Start: lsp.Position{Line: 3, Character: 15}, End: lsp.Position{Line: 3, Character: 20}},
					},
				},
			},
		},
		[]lsp.Location{
			{URI: lsp.PathToURI(csFile), Range: lsp.Range{Start: lsp.Position{Line: 3, Character: 15}, End: lsp.Position{Line: 3, Character: 20}}},
			{URI: lsp.PathToURI(csFile), Range: lsp.Range{Start: lsp.Position{Line: 4, Character: 15}, End: lsp.Position{Line: 4, Character: 20}}},
		},
		[]lsp.InlayHint{
			{Position: lsp.Position{Line: 4, Character: 20}, Label: ": int", Kind: lsp.InlayHintType},
		},
	)

	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 1000, 620)
	tt.Frame()

	// 1. Breadcrumb bar shows relative path segments + enclosing symbol chain OrderService > Total!
	for _, want := range []string{"src", "Service.cs", "OrderService", "Total"} {
		if !tt.HasText(want) {
			t.Fatalf("breadcrumb missing %q; texts=%v", want, tt.Texts())
		}
	}

	// 2. Footer shows LSP status pill ("csharp-ls", "65%") & diagnostic counters ("✕ 1", "⚠ 1")!
	for _, want := range []string{"csharp-ls", "65%", "✕ 1", "⚠ 1"} {
		if !tt.HasText(want) {
			t.Fatalf("footer missing %q; texts=%v", want, tt.Texts())
		}
	}

	// 3. Clicking diagnostic counter toggles Problems dock!
	if err := tt.Click("✕ 1"); err != nil {
		t.Fatalf("click diagnostic counter: %v", err)
	}
	tt.Frame()
	if !ep.dockOpen || ep.dockTab != dockProblems {
		t.Fatalf("Problems dock not opened: open=%v tab=%v", ep.dockOpen, ep.dockTab)
	}
	if !tt.HasText("Unresolved identifier 'count'") || !tt.HasText("Accessibility modifiers required") {
		t.Fatalf("Problems dock rows missing; texts=%v", tt.Texts())
	}

	// Clicking a problem row jumps to file:line:col!
	if err := tt.Click("Unresolved identifier 'count'"); err != nil {
		t.Fatalf("click problem row: %v", err)
	}
	tt.Frame()
	if lsp.NormalizePath(jumpedPath) != lsp.NormalizePath(csFile) || jumpedLine != 5 || jumpedCol != 16 {
		t.Fatalf("problem click jumped to %s:%d:%d, want %s:5:16", jumpedPath, jumpedLine, jumpedCol, csFile)
	}

	// 4. Switch dock to References tab and verify grouped file + preview!
	if err := tt.Click("References"); err != nil {
		t.Fatalf("click References tab: %v", err)
	}
	tt.Frame()
	if ep.dockTab != dockReferences {
		t.Fatalf("dock tab = %v, want dockReferences", ep.dockTab)
	}
	if !tt.HasText("return count * 2;") {
		t.Fatalf("References preview missing; texts=%v", tt.Texts())
	}

	// 5. Switch dock to Outline tab and click "OrderService" to jump!
	if err := tt.Click("Outline"); err != nil {
		t.Fatalf("click Outline tab: %v", err)
	}
	tt.Frame()
	if ep.dockTab != dockOutline {
		t.Fatalf("dock tab = %v, want dockOutline", ep.dockTab)
	}
	ep.Active().St.GoTo(editor.Pos{Line: 0, Col: 0})
	// Open Document Symbols quick-jump popover, filter, and click to jump!
	ep.OpenDocumentSymbols()
	tt.Frame()
	if !ep.symJumpOpen {
		t.Fatal("Document Symbols quick-jump popover did not open")
	}
	ep.symJumpQuery = "Total"
	tt.Frame()
	if !tt.HasText(":4") {
		t.Fatalf("filtered symbol line :4 missing; texts=%v", tt.Texts())
	}
	if err := tt.Click(":4"); err != nil {
		t.Fatalf("click symbol in quick-jump popover: %v", err)
	}
	tt.Frame()
	if ep.symJumpOpen {
		t.Fatal("Document Symbols popover did not close after jump")
	}
	if got := ep.Active().St.CursorPos().Line; got != 3 {
		t.Fatalf("symbol jump landed on line %d, want 3", got)
	}

	// 6. Click LSP Status Pill to open popover menu and invoke Copy Install Command + Open lsp.toml!
	if err := tt.Click("csharp-ls"); err != nil {
		t.Fatalf("click LSP status pill: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Restart LSP") || !tt.HasText("Inlay Hints") || !tt.HasText("Open lsp.toml") || !tt.HasText("Copy Install Command") {
		t.Fatalf("LSP status popover menu missing items; texts=%v", tt.Texts())
	}
	if err := tt.Click("Copy Install Command"); err != nil {
		t.Fatalf("click Copy Install Command: %v", err)
	}
	tt.Frame()
	if copiedText != "dotnet tool install --global csharp-ls" {
		t.Fatalf("copiedText = %q, want install command", copiedText)
	}

	if err := tt.Click("csharp-ls"); err != nil {
		t.Fatalf("re-open LSP status pill: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Open lsp.toml"); err != nil {
		t.Fatalf("click Open lsp.toml: %v", err)
	}
	tt.Frame()
	if !strings.HasSuffix(openedConfig, "lsp.toml") {
		t.Fatalf("openedConfig = %q, want *lsp.toml", openedConfig)
	}

	// 7. Rich Editor Context Menu includes all LSP navigation & refactor actions!
	ep.dockOpen = false
	tt.Frame()
	tt.RightClickAt(450, 260)
	labels := tt.Menu()
	for _, want := range []string{
		"Go to Definition",
		"Go to Type Definition",
		"Go to Implementation",
		"Find References",
		"Rename Symbol",
		"Code Actions",
		"Format document",
		"Document Symbols",
		"Toggle Problems",
	} {
		if !slices.Contains(labels, want) {
			t.Fatalf("rich LSP context menu missing %q; got %v", want, labels)
		}
	}

	// 8. Verify Missing server state visual & Light theme switching render cleanly!
	ep.ApplyDemoLSPState(
		lsp.ServerStatus{
			RootPath:    dir,
			ServerID:    "csharp",
			ServerName:  "csharp-ls",
			State:       lsp.StateMissing,
			Error:       "server binary not found",
			InstallHint: "dotnet tool install --global csharp-ls",
		},
		nil, nil, nil, nil,
	)
	ep.ApplyTheme(theme.Light)
	ep.StartRename()
	tt.Frame()
	if !ep.renameOpen || !tt.HasText("Rename") || !tt.HasText("!") {
		t.Fatalf("missing state or inline rename bar not rendered; texts=%v", tt.Texts())
	}
	ep.cancelRename()
	tt.Frame()
}

func TestLSPUI_SolutionBannerAndReferencesErrorRetry(t *testing.T) {
	prevLang := i18n.Current()
	i18n.Set(i18n.LangEN)
	t.Cleanup(func() { i18n.Set(prevLang) })

	dir := t.TempDir()
	slnx := filepath.Join(dir, "App.slnx")
	if err := os.WriteFile(slnx, []byte("<Solution/>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ep := New(theme.Dark)
	var selected string
	ep.SetProjectTargetsProvider(func(filePath string) []ProjectTargetOption {
		return []ProjectTargetOption{
			{Path: slnx, RelPath: "App.slnx", Label: "App.slnx", Kind: "solution", Active: selected == slnx},
		}
	})
	ep.SetOnSelectProjectTarget(func(targetPath string) {
		selected = targetPath
	})
	if err := ep.OpenFile(slnx, 1, 1); err != nil {
		t.Fatal(err)
	}

	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 1000, 700)
	tt.Frame()
	if !tt.HasText("Load in C# LSP") {
		t.Fatalf("expected solution banner button, texts=%v", tt.Texts())
	}
	if err := tt.Click("Load in C# LSP"); err != nil {
		t.Fatalf("click Load in C# LSP: %v", err)
	}
	tt.Frame()
	if selected != slnx {
		t.Fatalf("selected = %q, want %q", selected, slnx)
	}
	if !tt.HasText("Loaded in C# LSP for code navigation") {
		t.Fatalf("expected active loaded banner text, texts=%v", tt.Texts())
	}

	// Verify friendly timeout error renders inside References dock with Retry button.
	ep.refsErr = friendlyLSPError(context.DeadlineExceeded, "C#")
	ep.dockOpen = true
	ep.dockTab = dockReferences
	ep.refsLastPath = slnx
	tt.Frame()
	if !tt.HasText("Retry") || !strings.Contains(strings.Join(tt.Texts(), " "), "timed out") {
		t.Fatalf("expected friendly timeout & Retry in References dock, texts=%v", tt.Texts())
	}
}

func TestLSPUI_CodeActionsPopoverOutlineClickAndZHLocalization(t *testing.T) {
	prevLang := i18n.Current()
	i18n.Set(i18n.LangEN)
	t.Cleanup(func() { i18n.Set(prevLang) })

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/ui\n"), 0o644)
	goFile := filepath.Join(dir, "app.go")
	_ = os.WriteFile(goFile, []byte("package main\n\nfunc run() {\n\tx := 1\n}\n"), 0o644)

	mgr, getSrv, _ := newTestLSPManager(t, func(srv *paneMockLSP) {
		srv.codeActions = []lsp.CodeAction{
			{
				Title:       "Remove unused variable x",
				Kind:        lsp.CodeActionQuickFix,
				IsPreferred: true,
				Edit: &lsp.WorkspaceEdit{
					DocumentChanges: []lsp.DocumentChange{
						{
							TextDocumentEdit: &lsp.TextDocumentEdit{
								TextDocument: lsp.OptionalVersionedTextDocumentIdentifier{URI: lsp.PathToURI(goFile)},
								Edits: []lsp.TextEdit{
									{Range: lsp.Range{Start: lsp.Position{Line: 3, Character: 0}, End: lsp.Position{Line: 4, Character: 0}}, NewText: ""},
								},
							},
						},
					},
				},
			},
		}
		srv.symbols = []lsp.DocumentSymbol{
			{
				Name:           "run",
				Detail:         "func()",
				Kind:           lsp.SymbolFunction,
				Range:          lsp.Range{Start: lsp.Position{Line: 2, Character: 0}, End: lsp.Position{Line: 4, Character: 1}},
				SelectionRange: lsp.Range{Start: lsp.Position{Line: 2, Character: 5}, End: lsp.Position{Line: 2, Character: 8}},
			},
		}
	})

	ep := New(theme.Dark)
	ep.SetLSPManager(mgr)
	defer ep.Close()
	if err := ep.OpenFile(goFile, 4, 2); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 960, 560)
	waitUntil(t, 3*1e9, func() bool {
		tt.Frame()
		return getSrv() != nil && len(ep.Active().symbols) == 1
	}, "symbols loaded")

	// Clicking breadcrumb symbol "run" opens Document Symbols quick-jump popover.
	if err := tt.Click("run"); err != nil {
		t.Fatalf("click breadcrumb symbol: %v", err)
	}
	tt.Frame()
	if !ep.symJumpOpen {
		t.Fatal("clicking breadcrumb symbol did not open Document Symbols popover")
	}
	ep.closeSymJump()
	tt.Frame()

	// Open Code Actions popover and click the quick-fix item!
	ep.OpenCodeActions()
	waitUntil(t, 3*1e9, func() bool {
		tt.Frame()
		return ep.codeActionsOpen && !ep.codeActionsLoading && tt.HasText("★ Remove unused variable x")
	}, "code action popover rendered")
	if err := tt.Click("★ Remove unused variable x"); err != nil {
		t.Fatalf("click code action: %v", err)
	}
	tt.Frame()
	if ep.codeActionsOpen {
		t.Fatal("code actions popover did not close after click")
	}
	if strings.Contains(ep.Active().Buf.String(), "x := 1") {
		t.Fatalf("code action DocumentChanges edit not applied: %q", ep.Active().Buf.String())
	}

	// Open Outline dock, jump cursor away, then click Outline row to jump back!
	ep.ToggleOutlinePanel()
	ep.Active().St.GoTo(editor.Pos{Line: 0, Col: 0})
	tt.Frame()
	if !ep.dockOpen || ep.dockTab != dockOutline {
		t.Fatal("Outline dock did not open")
	}
	if err := tt.Click("func()"); err != nil {
		t.Fatalf("click outline row: %v", err)
	}
	tt.Frame()
	if got := ep.Active().St.CursorPos().Line; got != 2 {
		t.Fatalf("outline click jumped to line %d, want 2", got)
	}

	// Switch to ZH-CN and verify localized dock tabs render cleanly!
	i18n.Set(i18n.LangZH)
	tt.Frame()
	for _, want := range []string{"问题", "引用", "大纲"} {
		if !tt.HasText(want) {
			t.Fatalf("ZH dock missing %q; texts=%v", want, tt.Texts())
		}
	}
}

func makeTestArchiveZip(t *testing.T, binaryName string, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{
		Name:   binaryName,
		Method: zip.Deflate,
	}
	hdr.SetMode(0o755)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLSPUI_OneClickInstallFlowProgressCancelAndAutoRestart(t *testing.T) {
	prevLang := i18n.Current()
	i18n.Set(i18n.LangEN)
	t.Cleanup(func() { i18n.Set(prevLang) })

	binName := "mock-install-lsp"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	zipData := makeTestArchiveZip(t, binName, bytes.Repeat([]byte("FAKEBIN"), 2048))
	half := len(zipData) / 2

	gateHalf := make(chan struct{})
	releaseDownload := make(chan struct{})
	var halfOnce sync.Once

	blockCancelStarted := make(chan struct{})
	var blockOnce sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mock-lsp.zip":
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Length", strconv.Itoa(len(zipData)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zipData[:half])
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			halfOnce.Do(func() { close(gateHalf) })
			select {
			case <-releaseDownload:
				_, _ = w.Write(zipData[half:])
			case <-r.Context().Done():
			}
		case "/slow-lsp.zip":
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Length", strconv.Itoa(len(zipData)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zipData[:16])
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			blockOnce.Do(func() { close(blockCancelStarted) })
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	managedDir := t.TempDir()
	reg := lsp.NewRegistry()
	reg.Register(lsp.ServerSpec{
		ID:          "mocklang",
		Name:        "MockLang",
		LanguageIDs: []string{"mocklang"},
		Extensions:  []string{".mlang"},
		RootMarkers: []string{"mock.root"},
		Commands:    []lsp.CommandCandidate{{Command: "mock-install-lsp"}},
		InstallHint: "install mock-install-lsp",
		Installers: []lsp.InstallStrategy{
			{
				ID:    "mock-archive",
				Label: "Download MockLang",
				Kind:  lsp.InstallKindArchive,
				ResolveArchive: func(_ context.Context, _, _ string) (lsp.ArchiveDownload, error) {
					return lsp.ArchiveDownload{
						URL:           srv.URL + "/mock-lsp.zip",
						Format:        "zip",
						BinaryRelPath: binName,
						BinaryName:    binName,
					}, nil
				},
			},
		},
	})
	reg.Register(lsp.ServerSpec{
		ID:          "slowlang",
		Name:        "SlowLang",
		LanguageIDs: []string{"slowlang"},
		Extensions:  []string{".slang"},
		RootMarkers: []string{"mock.root"},
		Commands:    []lsp.CommandCandidate{{Command: "slow-install-lsp"}},
		InstallHint: "install slow-install-lsp",
		Installers: []lsp.InstallStrategy{
			{
				ID:    "slow-archive",
				Label: "Download SlowLang",
				Kind:  lsp.InstallKindArchive,
				ResolveArchive: func(_ context.Context, _, _ string) (lsp.ArchiveDownload, error) {
					return lsp.ArchiveDownload{
						URL:           srv.URL + "/slow-lsp.zip",
						Format:        "zip",
						BinaryRelPath: binName,
						BinaryName:    binName,
					}, nil
				},
			},
		},
	})

	var (
		mu      sync.Mutex
		allSrvs []*paneMockLSP
		starts  atomic.Int32
	)
	mgr := lsp.NewManager(lsp.ManagerOptions{
		Registry:      reg,
		ManagedBinDir: managedDir,
		HTTPClient:    srv.Client(),
		TransportFactory: lsp.TransportFactoryFunc(func(ctx context.Context, cfg lsp.LaunchConfig) (lsp.Transport, error) {
			starts.Add(1)
			cEnd, sEnd := lsp.NewPipePair()
			mockSrv := newPaneMockLSP(sEnd)
			mockSrv.symbols = []lsp.DocumentSymbol{
				{
					Name:           "InstalledFn",
					Detail:         "fn()",
					Kind:           lsp.SymbolFunction,
					Range:          lsp.Range{Start: lsp.Position{Line: 0, Character: 0}, End: lsp.Position{Line: 0, Character: 20}},
					SelectionRange: lsp.Range{Start: lsp.Position{Line: 0, Character: 3}, End: lsp.Position{Line: 0, Character: 14}},
				},
			}
			mu.Lock()
			allSrvs = append(allSrvs, mockSrv)
			mu.Unlock()
			return lsp.NewStreamTransport(cEnd, nil), nil
		}),
	})
	t.Cleanup(func() {
		_ = mgr.StopAll(context.Background())
		mu.Lock()
		for _, s := range allSrvs {
			s.Close()
		}
		mu.Unlock()
	})

	projDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(projDir, "mock.root"), []byte(""), 0o644)
	mockFile := filepath.Join(projDir, "hello.mlang")
	_ = os.WriteFile(mockFile, []byte("fn InstalledFn() {}\n"), 0o644)

	ep := New(theme.Dark)
	ep.SetLSPManager(mgr)
	defer ep.Close()

	if err := ep.OpenFile(mockFile, 1, 1); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 1000, 600)

	// 1. Wait for initial StateMissing and async capability probe.
	waitUntil(t, 4*time.Second, func() bool {
		tt.Frame()
		st, ok := ep.activeServerStatus()
		capInfo, capKnown := ep.lspInstallCap["mocklang"]
		return ok && st.State == lsp.StateMissing && capKnown && capInfo.canInstall
	}, "StateMissing and CanInstall probe ready")

	// 2. Click footer LSP pill -> popover shows One-Click Install & Start right at top!
	if err := tt.Click("MockLang"); err != nil {
		t.Fatalf("click footer LSP pill: %v", err)
	}
	tt.Frame()
	wantInstallItem := i18n.T("gotta.lsp.install_and_start_via", "MockLang", "Download MockLang")
	if !tt.HasText(wantInstallItem) {
		t.Fatalf("LSP popover missing %q; texts=%v", wantInstallItem, tt.Texts())
	}

	// 3. Click One-Click Install & Start -> streams progress into footer pill!
	if err := tt.Click(wantInstallItem); err != nil {
		t.Fatalf("click One-Click Install item: %v", err)
	}
	select {
	case <-gateHalf:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for mock download to reach midpoint")
	}

	waitUntil(t, 4*time.Second, func() bool {
		tt.Frame()
		for _, txt := range tt.Texts() {
			if strings.HasPrefix(txt, "MockLang ") && strings.HasSuffix(txt, "%") {
				return true
			}
		}
		return false
	}, "footer pill shows live download percentage while installing")

	// Opening pill while installing shows Cancel installation action.
	var pillText string
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, "MockLang ") && strings.HasSuffix(txt, "%") {
			pillText = txt
			break
		}
	}
	if err := tt.Click(pillText); err != nil {
		t.Fatalf("click installing pill %q: %v", pillText, err)
	}
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.lsp.install_cancel")) {
		t.Fatalf("installing popover missing Cancel installation; texts=%v", tt.Texts())
	}
	// Close popover by clicking outside before releasing download.
	tt.ClickAt(500, 200)
	tt.Frame()

	// 4. Release download -> verifies binary, auto-starts mock LSP server, attaches doc & loads symbols!
	close(releaseDownload)
	waitUntil(t, 5*time.Second, func() bool {
		tt.Frame()
		st, ok := ep.activeServerStatus()
		return ok && st.State == lsp.StateReady && starts.Load() >= 1 && len(ep.Active().symbols) == 1
	}, "server installed, verified, auto-restarted to Ready, and loaded symbols")

	// 5. Cancel installation path on a second file with blocked server download.
	slowFile := filepath.Join(projDir, "wait.slang")
	_ = os.WriteFile(slowFile, []byte("fn slow() {}\n"), 0o644)
	if err := ep.OpenFile(slowFile, 1, 1); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 4*time.Second, func() bool {
		tt.Frame()
		st, ok := ep.activeServerStatus()
		return ok && st.State == lsp.StateMissing
	}, "slowlang reached StateMissing")

	ep.InstallLSP()
	select {
	case <-blockCancelStarted:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for slow download to start")
	}
	waitUntil(t, 4*time.Second, func() bool {
		tt.Frame()
		return mgr.InstallStatus("slowlang").State == lsp.InstallRunning
	}, "slowlang install running")

	ep.CancelInstallLSP()
	waitUntil(t, 4*time.Second, func() bool {
		tt.Frame()
		return mgr.InstallStatus("slowlang").State == lsp.InstallError
	}, "slowlang install cancelled cleanly")

	// 6. Demo guard: ApplyDemoLSPState prevents InstallLSP/CancelInstallLSP from overwriting demo state.
	ep.ApplyDemoLSPState(
		lsp.ServerStatus{RootPath: projDir, ServerID: "slowlang", ServerName: "DemoServer", State: lsp.StateReady},
		nil, nil, nil, nil,
	)
	ep.InstallLSP()
	ep.CancelInstallLSP()
	tt.Frame()
	if st, ok := ep.activeServerStatus(); !ok || st.ServerName != "DemoServer" || st.State != lsp.StateReady {
		t.Fatalf("demo state was overwritten: ok=%v st=%+v", ok, st)
	}
}

func TestDetectLanguageExpandedFormats(t *testing.T) {
	cases := []struct {
		name string
		text string
	}{
		{"App.csproj", "<Project></Project>"},
		{"Directory.Build.props", "<Project></Project>"},
		{"Demo.slnx", "<Solution></Solution>"},
		{"MainView.xaml", "<Window></Window>"},
		{"Index.razor", "<h1>Hi</h1>"},
		{"build.ps1", "Write-Host 'hi'"},
		{"run.cmd", "@echo off"},
		{".env", "FOO=bar"},
		{".env.production", "FOO=prod"},
		{".gitignore", "build/"},
		{"nginx.conf", "server {}"},
		{"app.ini", "[main]"},
		{"installer.nsh", "Section"},
		{"build.cake", "Task(\"Build\");"},
		{"go.mod", "module demo"},
		{"go.work", "go 1.24"},
		{"go.sum", "example.com/a v1.0.0 h1:abc"},
		{"Dockerfile.dev", "FROM alpine"},
		{"Demo.sln", "Microsoft Visual Studio Solution File"},
	}
	for _, tc := range cases {
		if l := detectLanguage(tc.name, tc.text); l == nil {
			t.Errorf("detectLanguage(%q) = nil, expected highlighter", tc.name)
		}
	}
}
