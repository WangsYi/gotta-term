package workspace

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/editorpane"
	"gotta/internal/keymap"
)

func TestCodeBrowse_WorkspaceSymbolsPaletteAndSideBySideSplit(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	dir := t.TempDir()
	f1 := filepath.Join(dir, "alpha.go")
	f2 := filepath.Join(dir, "beta.go")
	_ = os.WriteFile(f1, []byte("package demo\n\ntype AlphaService struct{}\n\nfunc HandleAlpha() {}\n"), 0o644)
	_ = os.WriteFile(f2, []byte("package demo\n\ntype BetaRepo struct{}\n\nfunc FetchBeta() {}\n"), 0o644)

	if err := w.OpenPath(f1, 1, 1); err != nil {
		t.Fatalf("OpenPath f1: %v", err)
	}

	// 1. True side-by-side split creates a second editor leaf horizontally beside the first.
	if err := w.OpenPathToSideFS(nil, f2, 5, 1); err != nil {
		t.Fatalf("OpenPathToSideFS f2: %v", err)
	}
	edCount := 0
	for _, n := range w.ActiveTab().Leaves() {
		if _, ok := n.Leaf.(*editorpane.Pane); ok {
			edCount++
		}
	}
	if edCount != 2 {
		t.Fatalf("expected 2 side-by-side editor panes, got %d", edCount)
	}

	// Subsequent OpenPathToSideFS reuses the sibling editor pane instead of proliferating splits.
	if err := w.OpenPathToSideFS(nil, f1, 5, 1); err != nil {
		t.Fatalf("second OpenPathToSideFS: %v", err)
	}
	edCount = 0
	for _, n := range w.ActiveTab().Leaves() {
		if _, ok := n.Leaf.(*editorpane.Pane); ok {
			edCount++
		}
	}
	if edCount != 2 {
		t.Fatalf("expected OpenPathToSideFS to keep 2 side-by-side editor panes, got %d", edCount)
	}

	// 2. Ctrl+T Workspace Symbols Palette surfaces symbols across open buffers and jumps on Enter.
	if lspFeatureEnabled {
		w.Run("editor:workspace-symbols")
		if !w.paletteOpen || w.pal.mode != "symbols" {
			t.Fatalf("expected palette open in symbols mode, got open=%v mode=%q", w.paletteOpen, w.pal.mode)
		}
		w.SetPaletteQuery("FetchBeta")
		tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			tt.Frame()
			if tt.HasText("FetchBeta") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if !tt.HasText("FetchBeta") {
			t.Fatalf("expected Workspace Symbols palette to show FetchBeta, got %v", tt.Texts())
		}

		// Verify typing "#" in normal palette activates workspace symbol search too.
		w.OpenPalette()
		w.SetPaletteQuery("#HandleAlpha")
		tt.Frame()
		if !tt.HasText("HandleAlpha") {
			t.Fatalf("expected # prefix in palette to find HandleAlpha, got %v", tt.Texts())
		}
		w.ClosePalette()
	}

	// 3. Verify all new code-viewing chords parse cleanly.
	for _, action := range []string{
		"editor:navigate-back",
		"editor:navigate-forward",
		"editor:peek-definition",
		"editor:workspace-symbols",
		"editor:call-hierarchy",
	} {
		chord := w.EffectiveChord(action)
		if chord == "" {
			t.Fatalf("expected default chord for %s", action)
		}
		if _, _, err := keymap.Chord(chord); err != nil {
			t.Fatalf("invalid chord %q for %s: %v", chord, action, err)
		}
	}
}
