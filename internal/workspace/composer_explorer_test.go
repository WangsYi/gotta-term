package workspace

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/vfs"
)

func TestExplorerAutoFollowsAgentNewSessionAndSwarm(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	dirA := t.TempDir()
	dirB := t.TempDir()
	dirC := t.TempDir()

	w.OpenFilesDrawer()
	e := w.explorerFor()
	if !e.auto {
		t.Fatalf("expected explorer auto-follow to start ON by default")
	}

	// 1. Focus an AgentSessionPane -> explorer follows dirA
	sessA := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "agy",
		Protocol: "acp",
		TargetID: "local",
		Cwd:      dirA,
		State:    agentproto.StateIdle,
	})
	paneA := NewAgentSessionPane(w, sessA, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "agy",
		Cwd:      dirA,
	})
	w.pushTabIn(paneA, "agy", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Advance(250 * time.Millisecond)
	if e.root != vfs.Local.Clean(dirA) {
		t.Fatalf("explorer did not follow AgentSessionPane dirA: got %q, want %q", e.root, vfs.Local.Clean(dirA))
	}

	// 2. Focus a NewSessionPane bound to dirB -> explorer follows dirB
	w.OpenNewSession("local", dirB)
	tt.Frame()
	if e.root != vfs.Local.Clean(dirB) {
		t.Fatalf("explorer did not follow NewSessionPane dirB: got %q, want %q", e.root, vfs.Local.Clean(dirB))
	}

	// 3. Focus a SwarmPane rooted at dirC -> explorer follows dirC
	mgr := w.ensureSwarmMgr()
	sn := mgr.CreateSwarm("Verify dirC", dirC, "local", false)
	w.OpenSwarmPage()
	if sp, ok := w.ActiveTab().Focused.Leaf.(*SwarmPane); ok {
		sp.activeID = sn.ID
	}
	tt.Frame()
	if e.root != vfs.Local.Clean(dirC) {
		t.Fatalf("explorer did not follow SwarmPane dirC: got %q, want %q", e.root, vfs.Local.Clean(dirC))
	}
}

func TestAgentComposerMarkdownImageSlashAndToggles(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	w.OpenAgentDemo()
	pane, ok := w.ActiveTab().Focused.Leaf.(*AgentSessionPane)
	if !ok {
		t.Fatalf("expected *AgentSessionPane")
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	// Markdown heading, table content, embedded image caption, and composer buttons render cleanly.
	for _, want := range []string{
		"Windows Shim Fix Summary",
		"driver_acp.go",
		"ACP JSON-RPC",
		"Pipeline: Gotta Hub -> ACP / RPC -> Agent Session",
		i18n.T("gotta.composer.resume"),
		i18n.T("gotta.composer.ask_short"),
		"Gemini 2.5 Pro",
		i18n.T("gotta.composer.thinking") + ":medium",
	} {
		if !tt.HasText(want) {
			t.Fatalf("composer/markdown view missing %q: %v", want, tt.Texts())
		}
	}

	// Live YOLO toggle
	if err := tt.Click(i18n.T("gotta.composer.ask_short")); err != nil {
		t.Fatalf("click ask/yolo toggle failed: %v", err)
	}
	tt.Frame()
	if !pane.Sess.Snapshot().Yolo || !tt.HasText(i18n.T("gotta.composer.yolo_short")) {
		t.Fatalf("expected live YOLO toggle enabled: snap=%+v", pane.Sess.Snapshot())
	}

	// Inline "/" slash command popup + /compact execution
	pane.Prompt = "/com"
	tt.Frame()
	if !tt.HasText("/compact") || !tt.HasText(i18n.T("gotta.composer.cmd_compact")) {
		t.Fatalf("inline slash palette missing /compact: %v", tt.Texts())
	}
	if err := tt.Click("/compact"); err != nil {
		t.Fatalf("click /compact failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		found := false
		for _, e := range pane.Sess.Snapshot().Entries {
			if e.Kind == agentproto.EntrySystem {
				found = true
				break
			}
		}
		if found {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	if !tt.HasText("Context compaction requested (/compact)") {
		t.Fatalf("expected /compact system entry in timeline: %v", tt.Texts())
	}

	// Dynamic models populated (no fake hardcoded defaults); /model switches live; /model alone opens inline picker.
	pane.Prompt = "/model"
	pane.submitOrRunCommand()
	tt.Frame()
	if !pane.showModelPicker || !tt.HasText("Gemini 2.5 Flash") {
		t.Fatalf("expected inline model picker with Gemini 2.5 Flash: %v", tt.Texts())
	}
	pane.Prompt = "/model gemini-2.5-flash"
	pane.submitOrRunCommand()
	tt.Frame()
	if pane.Sess.Snapshot().Usage.Model != "gemini-2.5-flash" {
		t.Fatalf("expected model switched to gemini-2.5-flash, got %q", pane.Sess.Snapshot().Usage.Model)
	}

	// /think cycles thinking level (medium -> high).
	pane.Prompt = "/think"
	pane.submitOrRunCommand()
	tt.Frame()
	if pane.Sess.Snapshot().ThinkingLevel != "high" {
		t.Fatalf("expected /think cycle medium->high, got %q", pane.Sess.Snapshot().ThinkingLevel)
	}

	// /resume (no args) opens inline session picker.
	pane.Prompt = "/resume"
	pane.submitOrRunCommand()
	tt.Frame()
	if !pane.showResumePicker || !tt.HasText(i18n.T("gotta.composer.pick_session")) {
		t.Fatalf("expected /resume inline picker: %v", tt.Texts())
	}

	// /clear resets entries and logs confirmation.
	pane.Prompt = "/clear"
	pane.submitOrRunCommand()
	tt.Frame()
	if !tt.HasText("Started a new session (/clear)") {
		t.Fatalf("expected /clear system confirmation: %v", tt.Texts())
	}
}
