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
		i18n.T("gotta.composer.think_medium"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("composer/markdown view missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText(i18n.T("gotta.composer.thinking") + ":medium") {
		t.Fatalf("duplicate right-side Thinking picker must not render alongside unified model picker: %v", tt.Texts())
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

	// Seed resumable sessions in two directories (current dir vs another dir) & test keyboard navigation.
	pane.remoteSessions = []agentproto.SavedSession{
		{
			AgentID:      "agy",
			SessionID:    "sess-cur-1",
			TargetID:     "local",
			Cwd:          `E:\work\warp-go`,
			Title:        "CurrentDir Session Alpha",
			Model:        "gemini-2.5-pro",
			MessageCount: 4,
			UpdatedAt:    time.Now().Add(-2 * time.Minute),
		},
		{
			AgentID:      "agy",
			SessionID:    "sess-other-2",
			TargetID:     "local",
			Cwd:          `D:\other\project`,
			Title:        "OtherDir Session Beta",
			Model:        "gemini-2.5-flash",
			MessageCount: 4,
			UpdatedAt:    time.Now().Add(-1 * time.Minute),
		},
	}

	// /model + Up/Down/Enter keyboard selection
	pane.Prompt = "/model"
	pane.submitOrRunCommand()
	tt.Frame()
	if !pane.showModelPicker || !tt.HasText("Gemini 2.5 Flash") {
		t.Fatalf("expected inline model picker with Gemini 2.5 Flash: %v", tt.Texts())
	}
	startIdx := pane.modelIdx
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if pane.modelIdx == startIdx {
		t.Fatalf("expected KeyDown to move modelIdx from %d", startIdx)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !pane.showModelPicker || pane.Sess.Snapshot().Usage.Model != "gemini-2.5-flash" {
		t.Fatalf("expected Enter in model picker to switch to gemini-2.5-flash and keep popover open, show=%v model=%q",
			pane.showModelPicker, pane.Sess.Snapshot().Usage.Model)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pane.showModelPicker {
		t.Fatalf("expected Escape to dismiss model picker after adjustment")
	}

	// /think cycles thinking level (medium -> high).
	pane.Prompt = "/think"
	pane.submitOrRunCommand()
	tt.Frame()
	if pane.Sess.Snapshot().ThinkingLevel != "high" {
		t.Fatalf("expected /think cycle medium->high, got %q", pane.Sess.Snapshot().ThinkingLevel)
	}

	// /resume (no args) defaults to current directory only, excluding OtherDir Session Beta.
	pane.Prompt = "/resume"
	pane.submitOrRunCommand()
	tt.Frame()
	if !pane.showResumePicker || !tt.HasText(i18n.T("gotta.composer.pick_session")) {
		t.Fatalf("expected /resume inline picker: %v", tt.Texts())
	}
	if !tt.HasText("CurrentDir Session Alpha") || tt.HasText("OtherDir Session Beta") {
		t.Fatalf("expected only current-dir sessions by default; alpha=%v beta=%v",
			tt.HasText("CurrentDir Session Alpha"), tt.HasText("OtherDir Session Beta"))
	}

	// Up/Down moves resumeIdx across [Continue latest, CurrentDir Session Alpha].
	if pane.resumeIdx != 0 {
		t.Fatalf("initial resumeIdx = %d, want 0", pane.resumeIdx)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if pane.resumeIdx != 1 {
		t.Fatalf("resumeIdx after KeyDown = %d, want 1", pane.resumeIdx)
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if pane.resumeIdx != 0 {
		t.Fatalf("resumeIdx after KeyUp = %d, want 0", pane.resumeIdx)
	}

	// Tab toggles scope to All directories, revealing OtherDir Session Beta.
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if !pane.resumeAllDirs || !tt.HasText("OtherDir Session Beta") {
		t.Fatalf("expected KeyTab to toggle resumeAllDirs and reveal Beta: all=%v texts=%v",
			pane.resumeAllDirs, tt.Texts())
	}

	// Escape closes the resume picker.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pane.showResumePicker {
		t.Fatalf("expected KeyEscape to close resume picker")
	}

	// Slash popup Up/Down + Escape.
	pane.Prompt = "/"
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if pane.slashIdx != 1 {
		t.Fatalf("slashIdx after KeyDown = %d, want 1", pane.slashIdx)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pane.Prompt != "" {
		t.Fatalf("expected KeyEscape to clear slash prompt, got %q", pane.Prompt)
	}

	// Context occupancy pill and Mode picker render cleanly; Fast pill stays hidden when SupportsFastMode=false.
	for _, want := range []string{"18%", "Code"} {
		if !tt.HasText(want) {
			t.Fatalf("composer/status view missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText(i18n.T("gotta.composer.fast_mode")) {
		t.Fatalf("expected Fast pill hidden on ACP demo when SupportsFastMode=false: %v", tt.Texts())
	}
	pane.Prompt = "/mode plan"
	pane.submitOrRunCommand()
	tt.Frame()
	if pane.Sess.Snapshot().Mode != "plan" || !tt.HasText("Plan") {
		t.Fatalf("expected /mode plan update: snap=%+v texts=%v", pane.Sess.Snapshot(), tt.Texts())
	}
	pane.Prompt = "/fast"
	pane.submitOrRunCommand()
	tt.Frame()
	if pane.Sess.Snapshot().FastMode {
		t.Fatalf("expected /fast ignored when agent does not support fast mode")
	}

	// /clear resets entries and logs confirmation.
	pane.Prompt = "/clear"
	pane.submitOrRunCommand()
	tt.Frame()
	if !tt.HasText("Started a new session (/clear)") {
		t.Fatalf("expected /clear system confirmation: %v", tt.Texts())
	}
}

func TestComposerCapabilityGatingPerAgent(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	// 1. Pi pane: no Fast mode; switching from reasoning model to non-reasoning model hides Thinking controls & /think.
	piSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:          "pi",
		AgentName:        "Pi",
		Protocol:         "pi-rpc",
		TargetID:         "local",
		Cwd:              `E:\work\warp-go`,
		State:            agentproto.StateIdle,
		SupportsFastMode: false,
		ThinkingLevel:    "xhigh",
		AvailableModels: []agentproto.ModelOption{
			{ID: "litellm/qwen4", Name: "Qwen4", Provider: "litellm", ThinkingLevels: []string{"low", "high", "xhigh"}},
			{ID: "kimi-coding/k3", Name: "Kimi K3", Provider: "kimi-coding"},
		},
		AvailableThinking: []string{"low", "high", "xhigh"},
		Usage:             agentproto.Usage{Model: "litellm/qwen4"},
	})
	piPane := NewAgentSessionPane(w, piSess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: `E:\work\warp-go`})
	w.pushTabIn(piPane, "Pi", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	if tt.HasText(i18n.T("gotta.composer.fast_mode")) {
		t.Fatalf("Pi should not display Fast toggle: %v", tt.Texts())
	}
	if tt.HasText(i18n.T("gotta.composer.thinking") + ":") {
		t.Fatalf("Pi should not duplicate right-side Thinking picker: %v", tt.Texts())
	}
	// Effort is shown compactly inside the model selector and inside the unified popover.
	if !tt.HasText(i18n.T("gotta.composer.think_xhigh")) {
		t.Fatalf("Pi reasoning model should display effort tag inside model trigger: %v", tt.Texts())
	}
	for _, cmd := range piPane.allSlashCommands(piPane.Sess.Snapshot()) {
		if cmd.Name == "fast" {
			t.Fatalf("Pi slash commands must not advertise /fast")
		}
	}

	piPane.Prompt = "/model k3"
	piPane.submitOrRunCommand()
	tt.Frame()
	if tt.HasText("· " + i18n.T("gotta.composer.think_xhigh")) {
		t.Fatalf("Pi non-reasoning model k3 should hide effort tag: %v", tt.Texts())
	}
	for _, cmd := range piPane.allSlashCommands(piPane.Sess.Snapshot()) {
		if cmd.Name == "think" {
			t.Fatalf("non-reasoning model slash commands must not advertise /think")
		}
	}

	// 2. Codex pane: supports Fast toggle, Mode picker, Thinking picker, and /fast+/mode+/think commands.
	cxSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex CLI",
		Protocol:  "codex-rpc",
		TargetID:  "local",
		Cwd:       `E:\work\warp-go`,
		State:     agentproto.StateIdle,
		Mode:      "default",
		AvailableModes: []agentproto.ModeOption{
			{ID: "default", Name: "Default"},
			{ID: "plan", Name: "Plan"},
		},
		SupportsFastMode:  true,
		ThinkingLevel:     "medium",
		AvailableThinking: []string{"low", "medium", "high", "xhigh"},
		ContextWindow:     258000,
		Usage:             agentproto.Usage{Model: "gpt-5-codex", ContextTokens: 51600, ContextPct: 20},
	})
	cxPane := NewAgentSessionPane(w, cxSess, LaunchAgentRequest{TargetID: "local", AgentID: "codex", Cwd: `E:\work\warp-go`})
	w.pushTabIn(cxPane, "Codex", w.curSpaceKey())
	tt.Frame()
	for _, want := range []string{"20%", "Default", i18n.T("gotta.composer.think_medium"), i18n.T("gotta.composer.fast_mode")} {
		if !tt.HasText(want) {
			t.Fatalf("Codex pane missing %q: %v", want, tt.Texts())
		}
	}
	if err := tt.Click(i18n.T("gotta.composer.fast_mode")); err != nil {
		t.Fatalf("click Codex fast toggle failed: %v", err)
	}
	tt.Frame()
	if !cxPane.Sess.Snapshot().FastMode {
		t.Fatalf("expected Codex FastMode=true after toggle")
	}
}
