package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestEditorFindBar(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	f := filepath.Join(t.TempDir(), "a.go")
	os.WriteFile(f, []byte("package a\nfunc main() {}\n"), 0o644)
	if err := w.OpenPathFS(nil, f, 0, 0); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// Click inside the editor to focus it, then Ctrl+F.
	tt.ClickAt(700, 300)
	tt.Frame()
	tt.Key(ui.Ctrl, ui.KeyF)
	tt.Frame()
	// The built-in find bar: match options + prev/next + replace + close.
	for _, want := range []string{"Find", "Match case", "Next match"} {
		if !tt.HasText(want) {
			t.Fatalf("find bar missing %q; texts %v", want, tt.Texts())
		}
	}
}
