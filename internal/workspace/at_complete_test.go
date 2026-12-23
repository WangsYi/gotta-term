package workspace

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
)

func TestAtTokenAtEnd(t *testing.T) {
	cases := []struct {
		in    string
		ok    bool
		start int
		q     string
	}{
		{"@", true, 0, ""},
		{"check @internal/work", true, 6, "internal/work"},
		{"请查看：@side", true, len("请查看："), "side"},
		{"(@src\\a.go", true, 1, "src/a.go"},
		{"/review @foo", true, 8, "foo"},
		{"/rev", false, 0, ""},
		{"email a@b.com", false, 0, ""},
		{"plain text", false, 0, ""},
	}
	for _, tc := range cases {
		s, q, ok := atTokenAtEnd(tc.in)
		if ok != tc.ok || s != tc.start || q != tc.q {
			t.Fatalf("atTokenAtEnd(%q) = (%d,%q,%v), want (%d,%q,%v)", tc.in, s, q, ok, tc.start, tc.q, tc.ok)
		}
	}
}

func TestAtPathAutocompletePopupAndDrillDown(t *testing.T) {
	testStore(t)
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "internal", "workspace"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "node_modules", "pkg"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "internal", "workspace", "sidepane.go"), []byte("package workspace"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "node_modules", "pkg", "index.js"), []byte(""), 0o644)

	w := newWS(t)
	defer w.CloseSources()
	sess := agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "codex", AgentName: "Codex", Protocol: "codex-rpc", Cwd: dir})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{AgentID: "codex", TargetID: "local", Cwd: dir})
	w.pushTabIn(pane, "Codex", w.curSpaceKey())

	pane.Prompt = "检查 @"
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	waitFor(t, tt, func() bool { return len(pane.atCache) > 0 }, "at index populated")
	tt.Frame()
	if !tt.HasText("internal/") || !tt.HasText("README.md") {
		t.Fatalf("expected root entries in @ popup: %v", tt.Texts())
	}
	if tt.HasText("node_modules/") {
		t.Fatalf("skipped dir node_modules leaked into @ popup: %v", tt.Texts())
	}

	// Fuzzy nested match.
	pane.Prompt = "检查 @sidepane"
	tt.Frame()
	if !tt.HasText("sidepane.go") || !tt.HasText("internal/workspace") {
		t.Fatalf("expected nested fuzzy hit sidepane.go: %v", tt.Texts())
	}

	// Directory drill-down keeps no trailing space; file insert adds trailing space.
	pane.applyAtPath(len("检查 "), atPathItem{Rel: "internal", Name: "internal", IsDir: true})
	if pane.Prompt != "检查 @internal/" {
		t.Fatalf("expected dir drill-down without trailing space, got %q", pane.Prompt)
	}
	tt.Frame()
	if !tt.HasText("workspace/") {
		t.Fatalf("expected child dir workspace/ after drill-down: %v", tt.Texts())
	}
	pane.applyAtPath(len("检查 "), atPathItem{Rel: "internal/workspace/sidepane.go", Name: "sidepane.go", Dir: "internal/workspace"})
	if pane.Prompt != "检查 @internal/workspace/sidepane.go " {
		t.Fatalf("expected file insert with trailing space, got %q", pane.Prompt)
	}
	_ = time.Second
}
