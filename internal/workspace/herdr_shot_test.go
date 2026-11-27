package workspace

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/herdr"
)

// A rendered frame of a mirrored server, for looking at the navigator
// without a server to mirror: HERDR_SHOT=1 go test -run TestHerdrShot.
func TestHerdrShot(t *testing.T) {
	if os.Getenv("HERDR_SHOT") == "" {
		t.Skip("set HERDR_SHOT=1 to write test-artifacts/herdr-bar.png")
	}
	snap := twoWorkspaceSnap()
	snap.Workspaces[0].AgentStatus = "working"
	snap.Workspaces[1].AgentStatus = "blocked"
	snap.Tabs = append(snap.Tabs,
		herdr.TabRecord{ID: "w1:t2", WorkspaceID: "w1", Label: "logs", AgentStatus: "done"},
	)
	snap.Panes = append(snap.Panes, herdr.PaneRecord{ID: "w1:p2", TabID: "w1:t2", WorkspaceID: "w1"})
	f := newHerdrFixture(t, snap)
	f.hu.notice, f.hu.noticeAt = "⚠ api is waiting for you", time.Now()
	f.tab.Rename = herdrTitle(f.hu, f.hu.ws, f.hu.tab)
	tt := ui.NewTester(func(c *ui.Context) { f.w.View(c) }, 1100, 720)
	tt.Frame()

	out := filepath.Join("..", "..", "test-artifacts", "herdr-bar.png")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := png.Encode(file, tt.Image()); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s", out)
}
