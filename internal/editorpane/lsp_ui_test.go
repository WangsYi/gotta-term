package editorpane

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
