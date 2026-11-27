package workspace

// The paged log viewer end to end: a >16 MiB file opens without a
// buffer, / opens the bar, the query searches the whole file on a
// worker and the window jumps to the hit.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/editorpane"
)

func TestLogViewSearch(t *testing.T) {
	testStore(t)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	var sb strings.Builder
	for sb.Len() < 18<<20 {
		sb.WriteString("INFO  worker-3 processed request id=8842 latency=12ms\n")
	}
	sb.WriteString("UNIQUE_TAIL_ERROR needle\n")
	f := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(f, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.OpenPathFS(nil, f, 0, 0); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, func() bool { return tt.HasText("INFO  worker-3") }, "log loaded")
	logOf := func() (int64, int, bool) {
		for _, n := range w.ActiveTab().Leaves() {
			if ep, ok := n.Leaf.(*editorpane.Pane); ok {
				if f := ep.Active(); f != nil && f.Log != nil {
					return f.Log.Offset(), f.Log.Len(), true
				}
			}
		}
		return 0, 0, false
	}
	if _, n, ok := logOf(); !ok || n == 0 {
		t.Fatal("no log viewer")
	}
	tt.ClickAt(800, 300)
	tt.Frame()
	tt.TypeKey(0, ui.KeySlash, "/")
	tt.Frame()
	tt.Type("needle")
	tt.Key(0, ui.KeyEnter)
	// The hit is at the file's end: the window jumps there.
	waitFor(t, tt, func() bool {
		off, _, ok := logOf()
		return ok && off > 0
	}, "window at hit")
}
