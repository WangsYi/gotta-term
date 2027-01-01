package workspace

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/theme"
	"gotta/internal/vfs"
)

func TestExplorerNestedIndentationLayout(t *testing.T) {
	testStore(t)

	// Case 1: LocalFS rooted at a temp dir with 3 nested levels.
	root := t.TempDir()
	l2Dir := filepath.Join(root, "ep01_qwen_h3", "keyframes")
	if err := os.MkdirAll(l2Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l2Dir, "EP01.mp4"), []byte("v"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Case 2: POSIX MemFS rooted at "/" with 3 nested levels (SSH root scenario).
	mem := vfs.NewMemFS()
	mem.AddDir("/", vfs.Entry{Name: "ep01_qwen_h3", Dir: true})
	mem.AddDir("/ep01_qwen_h3", vfs.Entry{Name: "keyframes", Dir: true})
	mem.AddFile("/ep01_qwen_h3/keyframes/EP01.mp4", "v")

	cases := []struct {
		name   string
		fsys   vfs.FS
		root   string
		dir1   string
		dir2   string
		target int
	}{
		{
			name:   "local",
			fsys:   vfs.Local,
			root:   root,
			dir1:   filepath.Join(root, "ep01_qwen_h3"),
			dir2:   l2Dir,
			target: 4,
		},
		{
			name:   "posix_root_slash",
			fsys:   mem,
			root:   "/",
			dir1:   "/ep01_qwen_h3",
			dir2:   "/ep01_qwen_h3/keyframes",
			target: 4,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWS(t)
			e := w.newExplorer()
			e.auto = false
			e.newTree(tc.fsys, tc.root)
			w.explorer = e

			tt := ui.NewTester(func(c *ui.Context) { w.explorerView(c, theme.Dark.UI()) }, 300, 600)
			waitFor(t, tt, func() bool { return e.tree.Entry(tc.dir1) != nil }, "dir1 loaded")
			e.tree.Expand(tc.dir1)
			waitFor(t, tt, func() bool { return e.tree.Entry(tc.dir2) != nil }, "dir2 loaded")
			e.tree.Expand(tc.dir2)
			waitFor(t, tt, func() bool { return len(e.tree.Visible()) >= tc.target }, "file loaded")
			tt.Frame()

			r1, ok := tt.Find("ep01_qwen_h3")
			if !ok {
				t.Fatalf("missing ep01_qwen_h3 in %v", tt.Texts())
			}
			r2, ok := tt.Find("keyframes")
			if !ok {
				t.Fatalf("missing keyframes in %v", tt.Texts())
			}
			r3, ok := tt.Find("EP01.mp4")
			if !ok {
				t.Fatalf("missing EP01.mp4 in %v", tt.Texts())
			}

			step1 := r2.X - r1.X
			step2 := r3.X - r2.X
			if math.Abs(float64(step1-explorerIndentStep)) > 1.0 {
				t.Fatalf("level 1->2 indent step = %.2f (r1.X=%.2f, r2.X=%.2f), want %.2f", step1, r1.X, r2.X, explorerIndentStep)
			}
			if math.Abs(float64(step2-explorerIndentStep)) > 1.0 {
				t.Fatalf("level 2->3 indent step = %.2f (r2.X=%.2f, r3.X=%.2f), want %.2f", step2, r2.X, r3.X, explorerIndentStep)
			}
		})
	}
}
