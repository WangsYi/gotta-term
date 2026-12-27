package workspace

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/editorpane"
	"gotta/internal/sshconn"
	"gotta/internal/vfs"
)

func TestSSHFSForIgnoresUndialedPoolClientAndPrunePreservesAgentHost(t *testing.T) {
	testStore(t)
	w := newWS(t)

	// Acquire an undialed client (simulating a stale pool entry where Dial was never called).
	c, _ := w.pool().Acquire("dgx-head", "ssh", nil)
	if sh := w.sshFSFor("dgx-head", nil, nil); sh != nil {
		t.Fatalf("sshFSFor returned %+v for undialed pooled client, want nil", sh)
	}

	// Attach a remote SSH AgentSessionPane referencing dgx-head; pruneSSHClients must keep c.
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "opencode",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/code/demo",
		State:    agentproto.StateIdle,
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "ssh:dgx-head",
		AgentID:  "opencode",
		Cwd:      "/home/wangs/code/demo",
	})
	w.pushTabIn(ap, "OpenCode", w.curSpaceKey())

	w.pruneSSHClients()
	if got := w.pool().GetByHost("dgx-head"); got != c {
		t.Fatalf("pruneSSHClients evicted SSH client for active remote AgentSessionPane")
	}
	_ = c.Close()
}

func TestRemoteChatFileLinkResolvesTildeOpensFileDirectsDirAndHandlesMissing(t *testing.T) {
	testStore(t)
	w := newWS(t)

	mem := vfs.NewMemFS()
	mem.AddDir("/home/wangs/code/demo")
	mem.AddFile("/home/wangs/code/demo/HANDOFF.md", "# Handoff\nLine 2\n")
	mem.AddFile("/home/wangs/.config/magpie/config.toml", "theme = \"dark\"\n")

	dialCalls := 0
	w.testSSHFSFn = func(ctx context.Context, host string) (vfs.FS, error) {
		dialCalls++
		if host != "dgx-head" {
			return nil, os.ErrNotExist
		}
		return mem, nil
	}

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "opencode",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/code/demo",
		State:    agentproto.StateIdle,
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "ssh:dgx-head",
		AgentID:  "opencode",
		Cwd:      "/home/wangs/code/demo",
	})
	w.pushTabIn(ap, "OpenCode", w.curSpaceKey())

	// Ensure resolveChatFileRef handles absolute, relative, and tilde remote paths.
	if abs, _, _, ok := ap.resolveChatFileRef("~/.config/magpie/config.toml"); !ok || abs != "~/.config/magpie/config.toml" {
		t.Fatalf("resolveChatFileRef(~) = (%q, %v), want (~/.config/magpie/config.toml, true)", abs, ok)
	}
	if abs, _, _, ok := ap.resolveChatFileRef("/home/wangs/code/demo"); !ok || abs != "/home/wangs/code/demo" {
		t.Fatalf("resolveChatFileRef(abs) = (%q, %v), want (/home/wangs/code/demo, true)", abs, ok)
	}
	if abs, ln, _, ok := ap.resolveChatFileRef("HANDOFF.md:2"); !ok || abs != "/home/wangs/code/demo/HANDOFF.md" || ln != 2 {
		t.Fatalf("resolveChatFileRef(rel) = (%q, %d, %v), want (/home/wangs/code/demo/HANDOFF.md, 2, true)", abs, ln, ok)
	}

	drainUntil := func(cond func() bool) bool {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			w.drainWork()
			if cond() {
				return true
			}
			time.Sleep(15 * time.Millisecond)
		}
		return false
	}

	// 1. Clicking a remote directory (/home/wangs/code/demo) opens Files Explorer instead of an error editor tab.
	ap.openChatFile("/home/wangs/code/demo", 0, 0)
	if !drainUntil(func() bool { return w.rightOpen && w.rightPage == rightFiles }) {
		t.Fatalf("expected clicking remote dir to open Files drawer (rightOpen=%v rightPage=%d notice=%q)", w.rightOpen, w.rightPage, w.notice)
	}
	if w.focusedEditor() != nil {
		t.Fatalf("expected remote dir click NOT to open an editor tab")
	}

	// 2. Clicking a non-existent remote path sets a clean status notice without opening a broken editor tab.
	w.notice = ""
	ap.openChatFile("/home/wangs/code/demo/cmd/magpie", 0, 0)
	if !drainUntil(func() bool { return w.notice != "" }) {
		t.Fatalf("expected clean notice for missing remote path")
	}
	for _, leaf := range w.ActiveTab().Leaves() {
		if _, isEd := leaf.Leaf.(*editorpane.Pane); isEd {
			t.Fatalf("expected missing remote path NOT to open an error editor pane")
		}
	}

	// 3. Clicking an existing remote file opens it in the editor pane with zero "ssh: not connected" error.
	ap.openChatFile("/home/wangs/code/demo/HANDOFF.md", 2, 1)
	var ed *editorpane.Pane
	if !drainUntil(func() bool {
		for _, leaf := range w.ActiveTab().Leaves() {
			if ep, ok := leaf.Leaf.(*editorpane.Pane); ok && ep.Active() != nil {
				ed = ep
				return true
			}
		}
		return false
	}) {
		t.Fatalf("expected remote file click to open editor pane (notice=%q)", w.notice)
	}
	tester := ui.NewTester(func(c *ui.Context) { ed.View(c) }, 1200, 800)
	waitLoaded := func(wantPath string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			w.drainWork()
			tester.Frame()
			if f := ed.Active(); f != nil && f.Path == wantPath && !f.Loading {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %q to finish loading (active=%+v notice=%q)", wantPath, ed.Active(), w.notice)
	}
	waitLoaded("/home/wangs/code/demo/HANDOFF.md")
	if ed.Active().OpenErr != "" {
		t.Fatalf("unexpected OpenErr: %q", ed.Active().OpenErr)
	}
	if ed.Active().Buf == nil || !strings.Contains(ed.Active().Buf.String(), "# Handoff") {
		t.Fatalf("expected HANDOFF.md content to load cleanly")
	}

	// 4. Clicking a remote ~/ file resolves against knownHomeForTarget (or SSHFS.Home) and opens cleanly.
	w.daemonMgrFor().envProbes["ssh:dgx-head"] = agentcli.EnvProbeResult{HomeDir: "/home/wangs"}
	ap.openChatFile("~/.config/magpie/config.toml", 1, 1)
	waitLoaded("/home/wangs/.config/magpie/config.toml")
	if ed.Active().OpenErr != "" {
		t.Fatalf("unexpected OpenErr on ~/.config/magpie/config.toml: %q", ed.Active().OpenErr)
	}
	if ed.Active().Buf == nil || !strings.Contains(ed.Active().Buf.String(), `theme = "dark"`) {
		t.Fatalf("expected config.toml content to load cleanly")
	}
	if dialCalls < 4 {
		t.Fatalf("expected ensureConnectedSSHFS to be called for each remote click, got %d", dialCalls)
	}
	// Verify sshconn.ErrAuthRequired surfaces cleanly without panic.
	w.testSSHFSFn = func(ctx context.Context, host string) (vfs.FS, error) {
		return nil, sshconn.ErrAuthRequired
	}
	w.notice = ""
	ap.openChatFile("/home/wangs/code/demo/HANDOFF.md", 1, 1)
	if !drainUntil(func() bool { return strings.Contains(w.notice, "authentication required") }) {
		t.Fatalf("expected auth required notice, got %q", w.notice)
	}
}
