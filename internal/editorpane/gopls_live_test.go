package editorpane

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/lsp"
	"gotta/internal/theme"
)

func TestLiveGopls_EditorPaneEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live gopls editorpane test in -short mode")
	}
	if !lsp.DetectServer(lsp.GoServerSpec()).Found {
		t.Skip("gopls not installed on this machine")
	}

	root := t.TempDir()
	calcDir := filepath.Join(root, "pkg", "calc")
	if err := os.MkdirAll(calcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	calcSrc := `package calc

// Add returns a + b.
func Add(a, b int) int {
	return a + b
}
`
	mainSrc := `package main

import (
	"fmt"

	"example.com/edlive/pkg/calc"
)

func main() {
	fmt.Println(calc.Add(2, 3))
}
`
	goModPath := filepath.Join(root, "go.mod")
	calcPath := filepath.Join(calcDir, "calc.go")
	mainPath := filepath.Join(root, "main.go")
	if err := os.WriteFile(goModPath, []byte("module example.com/edlive\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(calcPath, []byte(calcSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := lsp.NewManager(lsp.ManagerOptions{InitTimeout: 45 * time.Second})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = mgr.StopAll(ctx)
	})

	ep := New(theme.Dark)
	t.Cleanup(ep.Close)
	ep.SetLSPManager(mgr)
	ep.SetLSPConfig(true, true, false)
	ep.SetLSPAutoStart(true)

	if err := ep.OpenFile(mainPath, 1, 1); err != nil {
		t.Fatalf("OpenFile(main.go): %v", err)
	}

	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 1200, 800)

	// 1. Wait for live gopls Ready & real LSP DocumentSymbols.
	waitUntil(t, 30*time.Second, func() bool {
		tt.Frame()
		st, ok := ep.activeServerStatus()
		return ok && st.State == lsp.StateReady
	}, "live gopls reached StateReady")

	waitUntil(t, 15*time.Second, func() bool {
		tt.Frame()
		f := ep.Active()
		return f != nil && len(f.symbols) > 0 && !f.fallbackSyms
	}, "real LSP DocumentSymbols populated on main.go")

	// Move cursor onto "Add" in main.go.
	mainFile := ep.Active()
	addIdx := strings.Index(mainSrc, "Add(2, 3)")
	if addIdx < 0 {
		t.Fatal("Add call not found")
	}
	mainFile.St.GoTo(mainFile.Buf.Pos(addIdx))
	tt.Frame()

	// 2. PeekDefinition
	ep.PeekDefinition()
	waitUntil(t, 20*time.Second, func() bool {
		tt.Frame()
		return ep.peekOpen && !ep.peekLoading
	}, "PeekDefinition completed")
	if ep.peekErr != "" || len(ep.peekItems) == 0 || ep.peekSt == nil {
		t.Fatalf("PeekDefinition failed: err=%q items=%d st=%v", ep.peekErr, len(ep.peekItems), ep.peekSt != nil)
	}
	ep.closePeek()
	tt.Frame()

	// 3. FindReferences
	ep.FindReferences()
	waitUntil(t, 25*time.Second, func() bool {
		tt.Frame()
		return ep.dockOpen && ep.dockTab == dockReferences && !ep.refsLoading
	}, "FindReferences completed")
	if ep.refsErr != "" || len(ep.refs) < 2 {
		t.Fatalf("FindReferences failed: err=%q refs=%d", ep.refsErr, len(ep.refs))
	}
	waitUntil(t, 5*time.Second, func() bool {
		tt.Frame()
		return ep.refsPreviewSt != nil
	}, "FindReferences preview loaded")

	// 4. GotoDefinition navigates to calc.go
	ep.GotoDefinition()
	waitUntil(t, 20*time.Second, func() bool {
		tt.Frame()
		return lsp.NormalizePath(ep.ActivePath()) == lsp.NormalizePath(calcPath)
	}, "GotoDefinition navigated to calc.go")

	// 5. ShowCallHierarchy on Add definition in calc.go
	calcFile := ep.Active()
	calcDefIdx := strings.Index(calcSrc, "Add(a, b")
	if calcDefIdx < 0 {
		t.Fatal("Add def not found")
	}
	calcFile.St.GoTo(editor.Pos{Line: calcFile.Buf.Pos(calcDefIdx).Line, Col: calcFile.Buf.Pos(calcDefIdx).Col})
	tt.Frame()
	ep.ShowCallHierarchy()
	waitUntil(t, 20*time.Second, func() bool {
		tt.Frame()
		return ep.dockOpen && ep.dockTab == dockHierarchy && !ep.hierLoading
	}, "ShowCallHierarchy completed")
	if ep.hierErr != "" || len(ep.hierNodes) == 0 {
		t.Fatalf("ShowCallHierarchy failed: err=%q nodes=%d", ep.hierErr, len(ep.hierNodes))
	}
}
