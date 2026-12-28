package editorpane

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/lsp"
	"gotta/internal/vfs"
)

func TestCodeBrowse_NavHistoryBackForward(t *testing.T) {
	dir := t.TempDir()
	fA := filepath.Join(dir, "a.go")
	fB := filepath.Join(dir, "b.go")
	_ = os.WriteFile(fA, []byte("package demo\n\nfunc Alpha() {}\n\nfunc Beta() {}\n"), 0o644)
	_ = os.WriteFile(fB, []byte("package demo\n\nfunc Gamma() {}\n\nfunc Delta() {}\n"), 0o644)

	ep := New(nil)
	if err := ep.OpenFile(fA, 3, 1); err != nil {
		t.Fatalf("OpenFile a: %v", err)
	}
	if ep.CanNavigateBack() || ep.CanNavigateForward() {
		t.Fatal("fresh pane should have empty nav stacks")
	}

	// Jump to b.go:5 -> navBack records a.go:3.
	ep.jumpToFilePos(fB, 5, 1)
	if !ep.CanNavigateBack() || ep.CanNavigateForward() {
		t.Fatalf("expected back=true forward=false after jump, got back=%v fwd=%v", ep.CanNavigateBack(), ep.CanNavigateForward())
	}
	if ep.Active().Path != fB || ep.Active().St.CursorPos().Line != 4 {
		t.Fatalf("expected b.go line 5, got %s:%d", ep.Active().Path, ep.Active().St.CursorPos().Line+1)
	}

	// NavigateBack returns to a.go:3 and pushes b.go:5 onto forward stack.
	ep.NavigateBack()
	if ep.Active().Path != fA || ep.Active().St.CursorPos().Line != 2 {
		t.Fatalf("NavigateBack got %s:%d, want a.go:3", ep.Active().Path, ep.Active().St.CursorPos().Line+1)
	}
	if !ep.CanNavigateForward() {
		t.Fatal("expected forward=true after NavigateBack")
	}

	// NavigateForward returns to b.go:5.
	ep.NavigateForward()
	if ep.Active().Path != fB || ep.Active().St.CursorPos().Line != 4 {
		t.Fatalf("NavigateForward got %s:%d, want b.go:5", ep.Active().Path, ep.Active().St.CursorPos().Line+1)
	}
}

func TestCodeBrowse_FallbackStructuralOutlineAcrossLanguages(t *testing.T) {
	cases := []struct {
		name  string
		src   string
		wants []string
	}{
		{"main.go", "package main\ntype Order struct{}\nfunc (o *Order) Total() int { return 0 }\nfunc main() {}\n", []string{"Order", "Total", "main"}},
		{"lib.rs", "pub struct Engine {}\npub trait Runner {}\npub fn start() {}\n", []string{"Engine", "Runner", "start"}},
		{"app.py", "class Service:\n    def run(self):\n        pass\ndef helper():\n    pass\n", []string{"Service", "run", "helper"}},
		{"Order.cs", "namespace Demo;\npublic class OrderService {\n    public void Process() {}\n}\n", []string{"Demo", "OrderService", "Process"}},
		{"index.ts", "export interface Config {}\nexport function boot() {}\n", []string{"Config", "boot"}},
		{"README.md", "# Title\n## Architecture\n### Details\n", []string{"Title", "Architecture", "Details"}},
	}
	for _, tc := range cases {
		syms := extractFallbackSymbols(tc.name, tc.src)
		flat := flattenDocumentSymbols(syms, 0, "")
		gotNames := make([]string, 0, len(flat))
		for _, fs := range flat {
			gotNames = append(gotNames, fs.Sym.Name)
		}
		joined := strings.Join(gotNames, ",")
		for _, want := range tc.wants {
			if !strings.Contains(joined, want) {
				t.Errorf("%s: fallback symbols %v missing %q", tc.name, gotNames, want)
			}
		}
	}
}

func TestCodeBrowse_WordHighlightsFoldingPeekSideOutlineAndHierarchyUI(t *testing.T) {
	dir := t.TempDir()
	fMain := filepath.Join(dir, "main.go")
	fPeer := filepath.Join(dir, "peer.go")
	src := strings.Join([]string{
		"package demo",
		"",
		"import (",
		`	"fmt"`,
		`	"os"`,
		")",
		"",
		"type Calculator struct{}",
		"",
		"func (c *Calculator) Compute(value int) int {",
		"	total := value + 1",
		"	fmt.Println(total, os.Args)",
		"	return total",
		"}",
	}, "\n")
	_ = os.WriteFile(fMain, []byte(src), 0o644)
	_ = os.WriteFile(fPeer, []byte("package demo\n\nfunc PeerFunc() {}\n"), 0o644)

	ep := New(nil)
	var openedSidePath string
	ep.SetOnOpenLocationSide(func(_ vfs.FS, path string, line, col int) {
		openedSidePath = path
	})
	if err := ep.OpenFile(fMain, 10, 1); err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	f := ep.Active()

	// Fallback structural outline populates automatically without any LSP server.
	if len(f.symbols) < 2 || !f.fallbackSyms {
		t.Fatalf("expected fallback symbols populated automatically, got %+v", f.symbols)
	}
	if snap := ep.OpenSymbolsSnapshot(); len(snap) < 2 {
		t.Fatalf("expected OpenSymbolsSnapshot >= 2, got %d", len(snap))
	}

	// Whole-word highlight on "total" highlights both occurrences via TextBackgrounds.
	totalOff := strings.Index(src, "total")
	f.St.Select(totalOff+1, totalOff+1)
	ep.refreshDocumentHighlights(f)
	if len(f.docHighlights) != 3 || len(f.St.TextBackgrounds) != 3 {
		t.Fatalf("expected 3 occurrences of 'total' highlighted, got doc=%d total=%d", len(f.docHighlights), len(f.St.TextBackgrounds))
	}

	// Folding + Word Wrap toggles work cleanly.
	ep.FoldAll()
	if len(f.St.Folded()) == 0 {
		t.Fatal("expected FoldAll to fold at least one region")
	}
	ep.UnfoldAll()
	if len(f.St.Folded()) != 0 {
		t.Fatalf("expected UnfoldAll to clear all folds, got %v", f.St.Folded())
	}
	wasWrap := ep.softWrap
	ep.ToggleWordWrap()
	if ep.softWrap == wasWrap || f.St.SoftWrap != ep.softWrap {
		t.Fatal("ToggleWordWrap did not flip editor SoftWrap")
	}

	// Render with Side Outline Rail, Code Peek Overlay, Hierarchy Dock, and Breadcrumb Dir Popover.
	ep.ToggleSideOutline()
	ep.openPeekWithItems("Peek · PeerFunc", []refItem{
		{Path: fPeer, Line: 3, Col: 6, Preview: "func PeerFunc() {}", Loc: lsp.Location{URI: lsp.PathToURI(fPeer), Range: lsp.Range{Start: lsp.Position{Line: 2, Character: 5}}}},
		{Path: fMain, Line: 10, Col: 6, Preview: "func (c *Calculator) Compute", Loc: lsp.Location{URI: lsp.PathToURI(fMain), Range: lsp.Range{Start: lsp.Position{Line: 9, Character: 5}}}},
	})
	ep.hierNodes = []*hierNode{{
		Name:     "Compute",
		Kind:     lsp.SymbolMethod,
		Path:     fMain,
		Line:     10,
		Col:      22,
		Expanded: true,
		Loaded:   true,
		Children: []*hierNode{{Name: "PeerFunc", Kind: lsp.SymbolFunction, Path: fPeer, Line: 3, Col: 6}},
	}}
	ep.dockOpen = true
	ep.dockTab = dockHierarchy

	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 1280, 820)
	tt.Frame()
	if !tt.HasText("Calculator") || !tt.HasText("Compute") {
		t.Fatalf("expected Side Outline / Breadcrumb symbols rendered: %v", tt.Texts())
	}
	if !tt.HasText("Peek · PeerFunc") || !tt.HasText("1/2") {
		t.Fatalf("expected Code Peek overlay with multi-target pager rendered: %v", tt.Texts())
	}
	if !tt.HasText("PeerFunc") {
		t.Fatalf("expected Hierarchy child node rendered: %v", tt.Texts())
	}

	// Open-to-side from Peek invokes onOpenLocationSide cleanly.
	ep.openPeekCurrent(true)
	if openedSidePath != fPeer {
		t.Fatalf("openPeekCurrent(side=true) opened %q, want %q", openedSidePath, fPeer)
	}
	if ep.peekOpen {
		t.Fatal("expected Peek overlay closed after opening target")
	}

	// Breadcrumb sibling directory popover lists peer.go asynchronously.
	ep.openBreadcrumbDir(vfs.Local, dir)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if tt.HasText("peer.go") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !tt.HasText("peer.go") {
		t.Fatalf("expected breadcrumb sibling dir popover to list peer.go, got %v", tt.Texts())
	}
	ep.closeBreadcrumbDir()
	_ = editor.Pos{}
}
