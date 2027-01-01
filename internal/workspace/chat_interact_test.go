package workspace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/editorpane"
	"gotta/internal/i18n"
	"gotta/internal/settings"
	"gotta/internal/theme"
)

func TestUnifiedModelPickerPopoverAndThinkingSlider(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	// Deterministically register installed structured agents in local envProbe
	// so the test does not depend on which CLIs happen to be on the host PATH.
	var probeAgents []agentcli.DetectedAgent
	for _, id := range []string{"pi", "codex", "claude", "agy"} {
		if pre, ok := agentcli.FindPreset(id); ok {
			probeAgents = append(probeAgents, agentcli.DetectedAgent{
				Preset:    pre,
				Path:      pre.ID,
				Installed: true,
			})
		}
	}
	w.daemonMgrFor().envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Agents:   probeAgents,
	}

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:          "pi",
		AgentName:        "Pi",
		Protocol:         "pi-rpc",
		TargetID:         "local",
		Cwd:              `E:\work\warp-go`,
		State:            agentproto.StateIdle,
		SupportsFastMode: false,
		ThinkingLevel:    "medium",
		AvailableModels: []agentproto.ModelOption{
			{ID: "deepseek/v41-flash", Name: "DeepSeek V4.1 Flash", Provider: "deepseek", ThinkingLevels: []string{"off", "low", "medium", "high"}},
			{ID: "deepseek/v4-pro", Name: "DeepSeek V4 Pro", Provider: "deepseek", ThinkingLevels: []string{"off", "low", "medium", "high"}},
			{ID: "kimi-coding/k3", Name: "Kimi K3", Provider: "kimi-coding"},
		},
		AvailableThinking: []string{"off", "low", "medium", "high"},
		ContextWindow:     128000,
		Usage:             agentproto.Usage{Model: "deepseek/v41-flash", ContextTokens: 32000, ContextPct: 25},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: `E:\work\warp-go`})
	w.pushTabIn(pane, "Pi", w.curSpaceKey())

	// Pre-populate cached real models for codex in this workspace (e.g. from earlier turn).
	w.CacheAgentModels("local", "codex", []agentproto.ModelOption{
		{ID: "gpt-5-codex", Name: "GPT-5 Codex", Provider: "openai", ContextWindow: 258000},
	})

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	// Clicking model trigger opens the 2-column Agent+Model+Thinking popover.
	if err := tt.Click("DeepSeek V4.1 Flash"); err != nil {
		t.Fatalf("click model trigger failed: %v", err)
	}
	tt.Frame()
	if !pane.showModelPicker {
		t.Fatalf("expected 2-column model picker popover to open")
	}
	for _, want := range []string{"DeepSeek V4 Pro", "Kimi K3", i18n.T("gotta.composer.think_medium")} {
		if !tt.HasText(want) {
			t.Fatalf("2-column popover missing %q: %v", want, tt.Texts())
		}
	}

	// Clicking a model on the SAME agent updates Usage.Model and keeps the popover open
	// so the user can immediately tune thinking effort below before dismissing.
	if err := tt.Click("DeepSeek V4 Pro"); err != nil {
		t.Fatalf("click same-agent model 'DeepSeek V4 Pro' failed: %v", err)
	}
	tt.Frame()
	if pane.Sess.Snapshot().Usage.Model != "deepseek/v4-pro" {
		t.Fatalf("expected active model deepseek/v4-pro, got %q", pane.Sess.Snapshot().Usage.Model)
	}
	if !pane.showModelPicker {
		t.Fatalf("expected model picker popover to stay open after selecting same-agent model")
	}

	// Clicking thinking dot stop "high" updates Snapshot.ThinkingLevel cleanly and still stays open.
	if err := tt.Click(i18n.T("gotta.composer.think_high")); err != nil {
		t.Fatalf("click thinking dot 'high' failed: %v", err)
	}
	tt.Frame()
	if pane.Sess.Snapshot().ThinkingLevel != "high" {
		t.Fatalf("expected thinking level 'high' after dot-slider click, got %q", pane.Sess.Snapshot().ThinkingLevel)
	}
	if !pane.showModelPicker {
		t.Fatalf("expected model picker popover to stay open after tuning thinking dot")
	}

	// Unified search filters across current agent models AND cached cross-agent models.
	pane.modelPickerQuery = "gpt-5"
	tt.Frame()
	if !tt.HasText("GPT-5 Codex") || tt.HasText("DeepSeek V4.1 Flash") || tt.HasText("Kimi K3") {
		t.Fatalf("expected unified search 'gpt-5' to match GPT-5 Codex and filter out non-matching models: %v", tt.Texts())
	}

	// Clearing search and selecting another agent rail shows its switch CTA + cached models ONLY (no fake models).
	pane.modelPickerQuery = ""
	pane.modelPickerAgentID = "codex"
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.composer.switch_agent_ctx", "Codex CLI")) || !tt.HasText("GPT-5 Codex") {
		t.Fatalf("expected Codex rail view to show switch CTA + cached GPT-5 Codex: %v", tt.Texts())
	}
	pane.modelPickerAgentID = "claude"
	tt.Frame()
	if tt.HasText("DeepSeek V4.1 Flash") || tt.HasText("GPT-5 Codex") {
		t.Fatalf("uncached agent must never fabricate fake models: %v", tt.Texts())
	}

	// Escape closes popover and restores composer state.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pane.showModelPicker {
		t.Fatalf("expected Escape to close 2-column model picker")
	}
}

func TestCircularSendAndStopButtonStates(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "agy",
		Protocol: "acp",
		TargetID: "local",
		Cwd:      `E:\work\warp-go`,
		State:    agentproto.StateWorking,
		Usage:    agentproto.Usage{Model: "gemini-2.5-pro"},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: `E:\work\warp-go`})
	w.pushTabIn(pane, "Agy", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	sendLbl := i18n.T("gotta.proto.send")
	stopLbl := i18n.T("gotta.proto.stop")

	// 1. Working + empty prompt -> Stop button only (no text label on circular button; uses accessibility Label).
	if _, ok := tt.Find(stopLbl); !ok {
		t.Fatalf("expected Stop button while working with empty prompt")
	}
	if _, ok := tt.Find(sendLbl); ok {
		t.Fatalf("did not expect Send button while working with empty prompt")
	}

	// 2. Working + typed prompt -> BOTH circular Send and circular Stop buttons mounted side-by-side.
	pane.Prompt = "Next task"
	tt.Frame()
	if _, ok := tt.Find(sendLbl); !ok {
		t.Fatalf("expected Send button alongside Stop when typing while working")
	}
	if _, ok := tt.Find(stopLbl); !ok {
		t.Fatalf("expected Stop button to remain alongside Send while working")
	}

	// 3. Idle + empty prompt -> Send button (no Stop button).
	pane.Prompt = ""
	sess = agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "agy",
		Protocol: "acp",
		TargetID: "local",
		Cwd:      `E:\work\warp-go`,
		State:    agentproto.StateIdle,
		Usage:    agentproto.Usage{Model: "gemini-2.5-pro"},
	})
	pane.Sess = sess
	tt.Frame()
	if _, ok := tt.Find(stopLbl); ok {
		t.Fatalf("did not expect Stop button when idle")
	}
	if _, ok := tt.Find(sendLbl); !ok {
		t.Fatalf("expected Send button when idle")
	}
}

func TestChatMarkdownLinksFileRefsAndImageLightbox(t *testing.T) {
	// 1. Pure parser tests: bare URLs and Windows/POSIX path:line parsing.
	runs := parseInlineRuns("See https://en.wikipedia.org/wiki/Go_(programming_language) and https://example.com/a?b=1。")
	var urls []string
	for _, r := range runs {
		if r.url != "" {
			urls = append(urls, r.url)
		}
	}
	if len(urls) != 2 || urls[0] != "https://en.wikipedia.org/wiki/Go_(programming_language)" || urls[1] != "https://example.com/a?b=1" {
		t.Fatalf("unexpected bare URL runs: %+v", runs)
	}

	if p, ln, col, ok := parseFileRef("internal/agentproto/transport_windows.go:1-64"); !ok || p != "internal/agentproto/transport_windows.go" || ln != 1 || col != 0 {
		t.Fatalf("parseFileRef range failed: path=%q ln=%d col=%d ok=%v", p, ln, col, ok)
	}
	if p, ln, col, ok := parseFileRef(`E:\work\warp-go\main.go:42:5`); !ok || p != `E:\work\warp-go\main.go` || ln != 42 || col != 5 {
		t.Fatalf("parseFileRef windows path failed: path=%q ln=%d col=%d ok=%v", p, ln, col, ok)
	}
	if p, ln, _, ok := parseFileRef("file:///E:/work/warp-go/main.go#L15-L30"); !ok || p != "E:/work/warp-go/main.go" || ln != 15 {
		t.Fatalf("parseFileRef file:// failed: path=%q ln=%d ok=%v", p, ln, ok)
	}
	if _, _, _, ok := parseFileRef("--verbose"); ok {
		t.Fatalf("parseFileRef must reject CLI flags")
	}
	if p, _, _, ok := parseFileRef("</xx/xx/xx.html>"); !ok || p != "/xx/xx/xx.html" {
		t.Fatalf("parseFileRef angle posix failed: path=%q ok=%v", p, ok)
	}
	if p, _, _, ok := parseFileRef("</home/user/my docs/report (1).html>"); !ok || p != "/home/user/my docs/report (1).html" {
		t.Fatalf("parseFileRef angle spaces/parens failed: path=%q ok=%v", p, ok)
	}
	if p, _, _, ok := parseFileRef("</E:/work/warp-go/demo.html>"); !ok || p != "E:/work/warp-go/demo.html" {
		t.Fatalf("parseFileRef angle windows drive failed: path=%q ok=%v", p, ok)
	}
	if _, _, _, ok := parseFileRef("hello world.txt"); ok {
		t.Fatalf("parseFileRef must still reject bare strings containing spaces")
	}

	// 2. End-to-end UI interactions in Workspace: file click -> EditorPane, URL click -> openExternalURL, image click -> Lightbox.
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	var openedURL string
	w.onOpenURL = func(u string) { openedURL = u }

	dir := t.TempDir()
	sampleFile := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(sampleFile, []byte("package main\nfunc line2() {}\nfunc line3() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Override demo CWD to a temp dir with a real file so resolveChatFileRef succeeds cleanly.
	const tinyPNG = `<svg xmlns="http://www.w3.org/2000/svg" width="120" height="60"><rect width="120" height="60" fill="#3B82F6"/></svg>`
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "agy",
		Protocol: "acp",
		TargetID: "local",
		Cwd:      dir,
		State:    agentproto.StateDone,
		Entries: []agentproto.Entry{
			{
				ID:         "tc-1",
				Kind:       agentproto.EntryToolCall,
				ToolName:   "read_file",
				ToolKind:   "read",
				ToolStatus: "completed",
				ToolDetail: "sample.go:2",
			},
			{
				ID:   "a-1",
				Kind: agentproto.EntryAssistant,
				Text: "Inspect `sample.go:3` or read https://agentclientprotocol.com for details.",
				Images: []agentproto.ImageBlock{
					{Alt: "Test Diagram", MIMEType: "image/svg+xml", URL: "data:image/svg+xml;utf8," + tinyPNG},
				},
			},
		},
	})
	// Use base64-encoded SVG in DataBase64 for instant sync decode in test.
	snap := sess.Snapshot()
	snap.Entries[1].Images[0] = agentproto.ImageBlock{
		Alt:        "Test Diagram",
		MIMEType:   "image/svg+xml",
		DataBase64: "PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHdpZHRoPSIxMjAiIGhlaWdodD0iNjAiPjxyZWN0IHdpZHRoPSIxMjAiIGhlaWdodD0iNjAiIGZpbGw9IiMzQjgyRjYiLz48L3N2Zz4=",
	}
	sess = agentproto.NewDemoSession(snap)
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: dir})
	w.pushTabIn(pane, "Agy", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	// Click external URL in assistant message -> invokes w.onOpenURL.
	if err := tt.Click("https://agentclientprotocol.com"); err != nil {
		t.Fatalf("click bare URL failed: %v", err)
	}
	if openedURL != "https://agentclientprotocol.com" {
		t.Fatalf("expected openedURL https://agentclientprotocol.com, got %q", openedURL)
	}

	// Click inline file ref -> opens sample.go in Gotta's editor pane!
	if err := tt.Click("sample.go:3"); err != nil {
		t.Fatalf("click inline file ref failed: %v", err)
	}
	tt.Frame()
	var openedEd *editorpane.Pane
	for _, tb := range w.Tabs {
		for _, lf := range tb.Leaves() {
			if ep, ok := lf.Leaf.(*editorpane.Pane); ok {
				openedEd = ep
			}
		}
	}
	if openedEd == nil || openedEd.Active() == nil || !strings.EqualFold(filepath.Clean(openedEd.Active().Path), filepath.Clean(sampleFile)) {
		t.Fatalf("expected sample.go opened in editor pane after clicking inline file ref")
	}

	// Quote text into prompt.
	pane.quoteToPrompt("quoted text")
	if !strings.Contains(pane.Prompt, "> quoted text") {
		t.Fatalf("expected quoteToPrompt to populate blockquote, got %q", pane.Prompt)
	}

	// Open Lightbox via scene/image click helper and test zoom + Escape close.
	pane.OpenLightboxForScene()
	tt.Frame()
	if pane.lightboxImg == nil || !tt.HasText("Test Diagram") {
		t.Fatalf("expected lightbox overlay open with caption 'Test Diagram': %v", tt.Texts())
	}
	if err := tt.Click("100%"); err != nil {
		t.Fatalf("click lightbox zoom '100%%' failed: %v", err)
	}
	tt.Frame()
	if pane.lightboxImg == nil || pane.lightboxImg.scale != 1.0 {
		t.Fatalf("expected lightbox zoom scale == 1.0 after '100%%', got %+v", pane.lightboxImg)
	}
	if err := tt.Click("Zoom in"); err != nil {
		t.Fatalf("click lightbox 'Zoom in' failed: %v", err)
	}
	tt.Frame()
	if pane.lightboxImg == nil || pane.lightboxImg.scale <= 1.0 {
		t.Fatalf("expected lightbox zoom scale > 1.0 after 'Zoom in', got %+v", pane.lightboxImg)
	}
	if err := tt.Click("Zoom out"); err != nil {
		t.Fatalf("click lightbox 'Zoom out' failed: %v", err)
	}
	tt.Frame()
	if pane.lightboxImg == nil || pane.lightboxImg.scale != 1.0 {
		t.Fatalf("expected lightbox zoom scale == 1.0 after 'Zoom out', got %+v", pane.lightboxImg)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pane.lightboxImg != nil {
		t.Fatalf("expected Escape to close image lightbox overlay")
	}
}

func TestMultiLevelWorkCycleFolding(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	now := time.Now()
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "pi",
		Protocol: "pi-rpc",
		TargetID: "local",
		Cwd:      `D:\repo`,
		State:    agentproto.StateWorking,
		Activity: "__thinking__",
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Timestamp: now.Add(-50 * time.Second), Text: "First task"},
			{ID: "th-1", Kind: agentproto.EntryThought, Timestamp: now.Add(-45 * time.Second), Text: "Done step reasoning."},
			{ID: "tc-1", Kind: agentproto.EntryToolCall, Timestamp: now.Add(-40 * time.Second), ToolName: "bash", ToolStatus: "completed", ToolDetail: "echo step1"},
			{ID: "a-1", Kind: agentproto.EntryAssistant, Timestamp: now.Add(-30 * time.Second), Text: "Completed first task."},
			{ID: "u-2", Kind: agentproto.EntryUser, Timestamp: now.Add(-20 * time.Second), Text: "Second task"},
			{ID: "th-2", Kind: agentproto.EntryThought, Timestamp: now.Add(-12 * time.Second), Text: "Active reasoning text"},
			{ID: "tc-2", Kind: agentproto.EntryToolCall, Timestamp: now.Add(-8 * time.Second), ToolName: "bash", ToolStatus: "running", ToolDetail: "go test ./..."},
			{ID: "th-3", Kind: agentproto.EntryThought, Timestamp: now.Add(-2 * time.Second), Text: "Follow-up reasoning"},
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: `D:\repo`})
	w.pushTabIn(pane, "Pi", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	// Completed cycle defaults collapsed ("echo step1" hidden), active trailing cycle defaults expanded ("go test ./..." visible).
	if tt.HasText("echo step1") {
		t.Fatalf("completed cycle steps should start collapsed: %v", tt.Texts())
	}
	if !tt.HasText("go test ./...") {
		t.Fatalf("active trailing cycle should start expanded: %v", tt.Texts())
	}
	if !tt.HasText(i18n.T("gotta.proto.thinking_active")) {
		t.Fatalf("expected mapped live thinking activity in UI: %v", tt.Texts())
	}

	// Level 2 toggle on active cycle hides nested steps while keeping Level 1 open.
	if !pane.cycleOpen["cyc-th-2"] && !pane.cycleOpen["cyc-u-2"] {
		// cyc-th-2 isn't stored in map yet (defaults true); subGroup "cyc-th-2:g0" defaults true.
	}
	if err := tt.Click(i18n.T("gotta.proto.steps_count", 3)); err != nil {
		t.Fatalf("click level-2 sub-group failed: %v", err)
	}
	tt.Frame()
	if tt.HasText("Follow-up reasoning") || tt.HasText("Active reasoning text") {
		t.Fatalf("collapsing Level 2 sub-group should hide nested steps: %v", tt.Texts())
	}

	// Re-open Level 2 sub-group and verify Level 3 detail toggle on th-3.
	if err := tt.Click(i18n.T("gotta.proto.steps_count", 3)); err != nil {
		t.Fatalf("re-expand level-2 sub-group failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Follow-up reasoning"); err != nil {
		t.Fatalf("click Level 3 nested reasoning preview failed: %v", err)
	}
	tt.Frame()
	if !pane.expanded["th-3"] {
		t.Fatalf("expected Level 3 reasoning th-3 to expand on click")
	}
}

func TestComposerPromptHistoryUpDown(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "pi",
		Protocol: "pi-rpc",
		State:    agentproto.StateIdle,
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: `D:\repo`})
	w.pushTabIn(pane, "Pi", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	pane.Prompt = "first prompt"
	pane.submitOrRunCommand()
	pane.Prompt = "second prompt"
	pane.submitOrRunCommand()
	pane.Prompt = "wip draft"
	tt.Frame()

	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if pane.Prompt != "second prompt" {
		t.Fatalf("1st KeyUp prompt = %q, want 'second prompt'", pane.Prompt)
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if pane.Prompt != "first prompt" {
		t.Fatalf("2nd KeyUp prompt = %q, want 'first prompt'", pane.Prompt)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if pane.Prompt != "second prompt" {
		t.Fatalf("1st KeyDown prompt = %q, want 'second prompt'", pane.Prompt)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if pane.Prompt != "wip draft" {
		t.Fatalf("2nd KeyDown prompt = %q, want restored draft 'wip draft'", pane.Prompt)
	}

	// Open slash popup -> Up/Down must control popup index instead of overwriting "/".
	pane.Prompt = "/"
	tt.Frame()
	prevIdx := pane.slashIdx
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if pane.Prompt != "/" || pane.slashIdx == prevIdx {
		t.Fatalf("expected KeyDown with open slash popup to move slashIdx (%d->%d) without changing Prompt %q", prevIdx, pane.slashIdx, pane.Prompt)
	}
}

func TestComposerStatusStripNoDuplicateContextAndApprovalGating(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	// 1. ACP demo: "18%" appears ONCE in composer (not duplicated in bottom status strip),
	// and Ask toggle is present because SupportsApproval=true & ACP modes are non-permission modes.
	w.OpenAgentDemo()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	pctCount := 0
	for _, txt := range tt.Texts() {
		if txt == "18%" || strings.Contains(txt, "18%") {
			pctCount++
		}
	}
	if pctCount != 1 {
		t.Fatalf("expected context percentage '18%%' exactly once in UI, found %d times in %v", pctCount, tt.Texts())
	}
	if !tt.HasText(i18n.T("gotta.composer.ask_short")) {
		t.Fatalf("expected Ask permission pill on ACP pane")
	}

	// 2. Pi pane: SupportsApproval=false -> Ask/YOLO pill must NOT appear, /yolo prints unsupported notice.
	piSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:          "pi",
		Protocol:         "pi-rpc",
		State:            agentproto.StateIdle,
		Mode:             "followUp",
		AvailableModes:   []agentproto.ModeOption{{ID: "followUp", Name: "Follow-up"}},
		SupportsApproval: false,
	})
	piPane := NewAgentSessionPane(w, piSess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: `D:\repo`})
	w.pushTabIn(piPane, "Pi", w.curSpaceKey())
	tt.Frame()

	if tt.HasText(i18n.T("gotta.composer.ask_short")) || tt.HasText(i18n.T("gotta.composer.yolo_short")) {
		t.Fatalf("Pi pane must not render Ask/YOLO permission toggle: %v", tt.Texts())
	}
	piPane.Prompt = "/yolo"
	piPane.submitOrRunCommand()
	if piPane.Sess.Snapshot().Yolo {
		t.Fatalf("/yolo should be rejected on Pi where SupportsApproval=false")
	}

	// 3. Codex pane: SupportsApproval=true + permission AvailableModes -> unified permission+mode pill, NO duplicate Ask pill.
	cxSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:          "codex",
		Protocol:         "codex-rpc",
		State:            agentproto.StateIdle,
		Mode:             "default",
		SupportsApproval: true,
		AvailableModes: []agentproto.ModeOption{
			{ID: "default", Name: "Default"},
			{ID: "full-auto", Name: "Full Auto"},
			{ID: "yolo", Name: "YOLO"},
		},
	})
	cxPane := NewAgentSessionPane(w, cxSess, LaunchAgentRequest{TargetID: "local", AgentID: "codex", Cwd: `D:\repo`})
	w.pushTabIn(cxPane, "Codex", w.curSpaceKey())
	tt.Frame()

	if tt.HasText(i18n.T("gotta.composer.ask_short")) {
		t.Fatalf("Codex pane should unify permission+mode instead of showing duplicate Ask pill: %v", tt.Texts())
	}
	if !tt.HasText("Default") {
		t.Fatalf("expected Codex unified permission/mode pill 'Default': %v", tt.Texts())
	}
}

func TestComposerPasteImageAndFileAttachmentsLocalAndRemote(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	var pngBuf bytes.Buffer
	im := image.NewRGBA(image.Rect(0, 0, 4, 4))
	im.Set(0, 0, color.RGBA{R: 0x4d, G: 0x9b, B: 0xf5, A: 0xff})
	if err := png.Encode(&pngBuf, im); err != nil {
		t.Fatal(err)
	}
	samplePNG := pngBuf.Bytes()

	dir := t.TempDir()
	localTxt := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(localTxt, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	origClip := agentClipRead
	origUpload := agentUploadRemote
	defer func() {
		agentClipRead = origClip
		agentUploadRemote = origUpload
	}()

	// 1. Test SSH remote paste of clipboard PNG -> async upload -> preview chip -> upload wait guard -> ready -> lightbox click
	uploadedCh := make(chan string, 1)
	releaseUpload := make(chan struct{})
	agentUploadRemote = func(p *AgentSessionPane, remoteName string, data []byte) (string, error) {
		<-releaseUpload
		uploadedCh <- remoteName
		return remoteName, nil
	}
	agentClipRead = func(ui.Services) ([]string, []byte) {
		return nil, samplePNG
	}

	sshSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "opencode",
		Protocol: "acp",
		TargetID: "ssh:dgx-head",
		Cwd:      "/home/wangs/proj",
		State:    agentproto.StateIdle,
	})
	pane := NewAgentSessionPane(w, sshSess, LaunchAgentRequest{TargetID: "ssh:dgx-head", AgentID: "opencode", Cwd: "/home/wangs/proj"})
	w.pushTabIn(pane, "Remote OC", w.curSpaceKey())
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	if !pane.handleComposerPaste(ui.Services{}) {
		t.Fatalf("expected handleComposerPaste to handle PNG image")
	}
	// While upload is in flight, submit must block with uploading notice instead of dropping image.
	pane.Prompt = "analyze"
	pane.submitPrompt()
	if len(pane.attachments) != 1 || pane.Prompt != "analyze" {
		t.Fatalf("expected submit to wait while attachment is still uploading")
	}
	close(releaseUpload)
	upPath := <-uploadedCh
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && pane.attachments[0].uploading {
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
	if pane.attachments[0].uploading || pane.attachments[0].remotePath != upPath {
		t.Fatalf("expected uploaded remotePath %q, got %+v", upPath, pane.attachments[0])
	}
	if pane.attachments[0].img == nil {
		t.Fatalf("expected pasted PNG bytes to decode into thumbnail ui.ImageSource")
	}

	// Paste a local file onto the remote pane too.
	agentClipRead = func(ui.Services) ([]string, []byte) {
		return []string{localTxt}, nil
	}
	agentUploadRemote = func(p *AgentSessionPane, remoteName string, data []byte) (string, error) {
		return fmt.Sprintf("/tmp/gotta-paste/%s", filepath.Base(remoteName)), nil
	}
	if !pane.handleComposerPaste(ui.Services{}) {
		t.Fatalf("expected handleComposerPaste to handle copied file list")
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && pane.attachments[1].uploading {
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.HasPrefix(pane.attachments[1].remotePath, "/tmp/gotta-paste/") {
		t.Fatalf("expected remote uploaded file path, got %q", pane.attachments[1].remotePath)
	}

	tt.Frame()
	if !tt.HasText("@notes.txt") {
		t.Fatalf("expected remote file attachment chip '@notes.txt': %v", tt.Texts())
	}

	imgs, refs, waiting := pane.collectSubmitAttachments()
	if waiting || len(imgs) != 1 || len(refs) != 1 || !strings.Contains(refs[0], "/tmp/gotta-paste/") {
		t.Fatalf("unexpected collectSubmitAttachments result: imgs=%d refs=%v waiting=%v", len(imgs), refs, waiting)
	}
}

func TestAgentPaneRendersFromCapabilitiesOnly(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "synthetic-agent",
		AgentName: "Synthetic Agent",
		Protocol:  "synthetic-wire",
		TargetID:  "local",
		Cwd:       `D:\repo`,
		State:     agentproto.StateIdle,
		Capabilities: agentproto.Capabilities{
			Permission:      agentproto.PermissionUnifiedMode,
			Models:          true,
			Thinking:        true,
			Modes:           true,
			FastMode:        true,
			MultimodalImage: true,
			Compact:         true,
			Clear:           true,
			Resume:          true,
		},
		Mode: "auto-edit",
		AvailableModes: []agentproto.ModeOption{
			{ID: "plan", Name: "Plan"},
			{ID: "auto-edit", Name: "Auto Edit"},
		},
		ThinkingLevel:     "high",
		AvailableThinking: []string{"low", "high"},
		Usage:             agentproto.Usage{Model: "synth-pro", ContextPct: 33},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "synthetic-agent", Cwd: `D:\repo`})
	w.pushTabIn(pane, "Synthetic", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	for _, want := range []string{"synth-pro", "33%", i18n.T("gotta.composer.fast_mode"), "Auto Edit", "synthetic-wire"} {
		if !tt.HasText(want) {
			t.Fatalf("synthetic capability-driven pane missing %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText(i18n.T("gotta.composer.ask_short")) {
		t.Fatalf("PermissionUnifiedMode synthetic pane should not render duplicate Ask pill: %v", tt.Texts())
	}

	// ACP agent with permission-semantic modes (like Antigravity Default/Accept edits/Auto/Plan)
	// must unify permission into the Mode selector instead of showing a duplicate Ask/YOLO pill.
	agySess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "agy",
		Protocol: "acp",
		TargetID: "local",
		Cwd:      `D:\repo`,
		State:    agentproto.StateIdle,
		Mode:     "auto",
		AvailableModes: []agentproto.ModeOption{
			{ID: "default", Name: "Default"},
			{ID: "acceptEdits", Name: "Accept edits"},
			{ID: "auto", Name: "Auto"},
			{ID: "plan", Name: "Plan"},
		},
		Usage: agentproto.Usage{Model: "gemini-4-neon"},
	})
	agyPane := NewAgentSessionPane(w, agySess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: `D:\repo`})
	w.pushTabIn(agyPane, "AgyPerm", w.curSpaceKey())
	tt.Frame()
	if tt.HasText(i18n.T("gotta.composer.ask_short")) || !tt.HasText("Auto") {
		t.Fatalf("ACP pane with permission modes should unify Ask/YOLO into Auto pill: %v", tt.Texts())
	}
}

func newTestPiRPCSession(t *testing.T, cmds []agentproto.SlashCommand, turnGate chan struct{}) (
	sess *agentproto.Session,
	prompts chan string,
	steers chan string,
	compacts chan struct{},
	clears chan struct{},
) {
	t.Helper()
	pp := agentproto.NewPipePair()
	preset, ok := agentcli.FindPreset("pi")
	if !ok {
		t.Fatalf("missing pi preset")
	}
	prompts = make(chan string, 16)
	steers = make(chan string, 16)
	compacts = make(chan struct{}, 4)
	clears = make(chan struct{}, 4)

	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &testJSONLineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			typ, _ := cmd["type"].(string)
			id, _ := cmd["id"].(string)
			switch typ {
			case "get_state":
				_ = wr.write(map[string]any{
					"id": id, "type": "response", "command": "get_state", "success": true,
					"data": map[string]any{
						"sessionId":     "pi-ui-1",
						"thinkingLevel": "medium",
						"steeringMode":  "all",
						"model": map[string]any{
							"id": "glm-5.3-flash", "name": "GLM-5.3-Flash", "provider": "litellm",
							"reasoning": true, "contextWindow": 128000,
						},
					},
				})
			case "get_available_models":
				_ = wr.write(map[string]any{
					"id": id, "type": "response", "command": "get_available_models", "success": true,
					"data": map[string]any{
						"models": []map[string]any{
							{"id": "glm-5.3-flash", "name": "GLM-5.3-Flash", "provider": "litellm", "reasoning": true, "contextWindow": 128000},
							{"id": "claude-sonnet-4-5", "name": "Claude Sonnet 4.5", "provider": "anthropic", "reasoning": true, "contextWindow": 200000},
						},
					},
				})
			case "get_commands":
				var rawCmds []map[string]any
				for _, c := range cmds {
					rawCmds = append(rawCmds, map[string]any{"name": c.Name, "description": c.Description})
				}
				_ = wr.write(map[string]any{
					"id": id, "type": "response", "command": "get_commands", "success": true,
					"data": map[string]any{"commands": rawCmds},
				})
			case "get_messages":
				_ = wr.write(map[string]any{
					"id": id, "type": "response", "command": "get_messages", "success": true,
					"data": map[string]any{"messages": []any{}},
				})
			case "get_session_stats":
				_ = wr.write(map[string]any{
					"id": id, "type": "response", "command": "get_session_stats", "success": true,
					"data": map[string]any{},
				})
			case "prompt":
				msg, _ := cmd["message"].(string)
				prompts <- msg
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true, "data": map[string]any{"disposition": "started"}})
				_ = wr.write(map[string]any{"type": "agent_start"})
				if turnGate != nil {
					<-turnGate
				}
				_ = wr.write(map[string]any{
					"type": "message_update",
					"assistantMessageEvent": map[string]any{
						"type":  "text_delta",
						"delta": "ack:" + msg,
					},
				})
				_ = wr.write(map[string]any{"type": "agent_end"})
			case "steer":
				msg, _ := cmd["message"].(string)
				steers <- msg
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": "steer", "success": true})
			case "compact":
				compacts <- struct{}{}
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": "compact", "success": true})
			case "new_session":
				clears <- struct{}{}
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": "new_session", "success": true})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var err error
	sess, err = agentproto.NewSessionWithTransport(ctx, pp.Client, agentproto.SessionOpts{
		Agent:    preset,
		TargetID: "local",
		Cwd:      `E:\work\warp-go`,
	})
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess, prompts, steers, compacts, clears
}

type testJSONLineWriter struct {
	w interface{ Write([]byte) (int, error) }
}

func (w *testJSONLineWriter) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.w.Write(append(b, '\n'))
	return err
}

func TestComposerRealTextAreaInputSendSteerQueueAndButtons(t *testing.T) {
	testStore(t)
	origMode := settings.Current().Values().AgentWorkingSendMode
	t.Cleanup(func() {
		settings.Current().Set(func(v *settings.Values) { v.AgentWorkingSendMode = origMode })
	})
	settings.Current().Set(func(v *settings.Values) { v.AgentWorkingSendMode = "steer" })

	w := newWS(t)
	defer w.CloseSources()

	gate := make(chan struct{})
	gateOpen := true
	// Controlled gate: block only when gateOpen is false.
	var gateMu sync.Mutex
	turnGate := make(chan struct{})
	close(turnGate)

	pp := agentproto.NewPipePair()
	preset, _ := agentcli.FindPreset("pi")
	prompts := make(chan string, 16)
	steers := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &testJSONLineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			typ, _ := cmd["type"].(string)
			id, _ := cmd["id"].(string)
			switch typ {
			case "get_state":
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": "get_state", "success": true, "data": map[string]any{"sessionId": "pi-real-1", "steeringMode": "all"}})
			case "get_available_models", "get_commands", "get_messages", "get_session_stats":
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{}})
			case "prompt":
				msg, _ := cmd["message"].(string)
				prompts <- msg
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true})
				_ = wr.write(map[string]any{"type": "agent_start"})
				gateMu.Lock()
				g := turnGate
				open := gateOpen
				gateMu.Unlock()
				finishPrompt := func(m string) {
					_ = wr.write(map[string]any{
						"type": "message_update",
						"assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "reply:" + m},
					})
					_ = wr.write(map[string]any{"type": "agent_end"})
				}
				if open {
					finishPrompt(msg)
				} else {
					go func(m string, ch chan struct{}) {
						<-ch
						finishPrompt(m)
					}(msg, g)
				}
			case "steer":
				msg, _ := cmd["message"].(string)
				steers <- msg
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": "steer", "success": true})
			}
		}
	}()
	_ = gate
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := agentproto.NewSessionWithTransport(ctx, pp.Client, agentproto.SessionOpts{
		Agent: preset, TargetID: "local", Cwd: `E:\work\warp-go`,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: `E:\work\warp-go`})
	w.pushTabIn(pane, "Pi", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	// 1. Plain Enter after real tt.Type() dispatches prompt and clears composer.
	tt.Type("hello world")
	tt.Key(0, ui.KeyEnter)
	select {
	case got := <-prompts:
		if got != "hello world" {
			t.Fatalf("plain Enter prompt = %q, want 'hello world'", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for plain Enter prompt")
	}
	if pane.Prompt != "" {
		t.Fatalf("expected composer cleared after send, got %q", pane.Prompt)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && sess.Snapshot().State != agentproto.StateDone {
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	if !tt.HasText("reply:hello world") {
		t.Fatalf("expected streamed reply in timeline: %v", tt.Texts())
	}

	// 2. Shift+Enter preserves multiline \n without submitting; Enter submits full multiline text.
	tt.Type("line1")
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Type("line2")
	tt.Frame()
	if pane.Prompt != "line1\nline2" {
		t.Fatalf("Shift+Enter multiline = %q, want %q", pane.Prompt, "line1\nline2")
	}
	select {
	case extra := <-prompts:
		t.Fatalf("Shift+Enter unexpectedly submitted %q", extra)
	default:
	}
	tt.Key(0, ui.KeyEnter)
	select {
	case got := <-prompts:
		if got != "line1\nline2" {
			t.Fatalf("multiline Enter prompt = %q, want %q", got, "line1\nline2")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for multiline Enter")
	}
	for time.Now().Before(time.Now().Add(2*time.Second)) && sess.Snapshot().State != agentproto.StateDone {
		time.Sleep(10 * time.Millisecond)
	}

	// 3. Clicking Send button immediately after tt.Type(...) sends prompt and clears composer.
	tt.Type("via button")
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.proto.send")); err != nil {
		t.Fatalf("click Send button failed: %v", err)
	}
	select {
	case got := <-prompts:
		if got != "via button" {
			t.Fatalf("Send button prompt = %q, want 'via button'", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for Send button prompt")
	}
	tt.Frame()
	if pane.Prompt != "" {
		t.Fatalf("expected composer cleared after Send button click, got %q", pane.Prompt)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && sess.Snapshot().State != agentproto.StateDone {
		time.Sleep(10 * time.Millisecond)
	}

	// 4. While StateWorking: Ctrl+Enter steers immediately; Queue mode + Enter queues locally.
	gateMu.Lock()
	turnGate = make(chan struct{})
	gateOpen = false
	gateMu.Unlock()

	pane.wantFocus = true
	tt.Frame()
	tt.Type("busy turn")
	tt.Key(0, ui.KeyEnter)
	select {
	case <-prompts:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for busy turn")
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && sess.Snapshot().State != agentproto.StateWorking {
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()

	// Ctrl+Enter forces Steer even in queue mode.
	settings.Current().Set(func(v *settings.Values) { v.AgentWorkingSendMode = "queue" })
	tt.Type("steer override")
	tt.Key(ui.Ctrl, ui.KeyEnter)
	select {
	case got := <-steers:
		if got != "steer override" {
			t.Fatalf("Ctrl+Enter steer = %q, want 'steer override'", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for Ctrl+Enter steer")
	}
	if pane.Prompt != "" {
		t.Fatalf("expected composer cleared after Ctrl+Enter steer, got %q", pane.Prompt)
	}

	// Plain Enter while working in "queue" mode queues locally.
	tt.Type("queued one")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, func() bool {
		qp := sess.Snapshot().QueuedPrompts
		return len(qp) == 1 && qp[0].Text == "queued one"
	}, "1st queued prompt")
	if pane.Prompt != "" {
		t.Fatalf("expected composer cleared after queueing, got %q", pane.Prompt)
	}

	// Send button while working in "queue" mode also queues.
	tt.Type("queued two")
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.proto.send")); err != nil {
		t.Fatalf("click Send while working failed: %v", err)
	}
	waitFor(t, tt, func() bool {
		qp := sess.Snapshot().QueuedPrompts
		return len(qp) == 2 && qp[1].Text == "queued two"
	}, "2nd queued prompt")

	// Release turnGate so all queued turns finish.
	gateMu.Lock()
	gateOpen = true
	close(turnGate)
	gateMu.Unlock()
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && (sess.Snapshot().State != agentproto.StateDone || len(sess.Snapshot().QueuedPrompts) != 0) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(sess.Snapshot().QueuedPrompts) != 0 {
		t.Fatalf("expected queued prompts flushed after turn completed, got %+v", sess.Snapshot().QueuedPrompts)
	}

	// 5. Real Up/Down history navigation via OnTextKey.
	pane.wantFocus = true
	tt.Frame()
	tt.Type("draft wip")
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if pane.Prompt != "queued two" {
		t.Fatalf("1st Up via OnTextKey = %q, want 'queued two'", pane.Prompt)
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if pane.Prompt != "queued one" {
		t.Fatalf("2nd Up via OnTextKey = %q, want 'queued one'", pane.Prompt)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if pane.Prompt != "queued two" {
		t.Fatalf("1st Down via OnTextKey = %q, want 'queued two'", pane.Prompt)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if pane.Prompt != "draft wip" {
		t.Fatalf("2nd Down via OnTextKey = %q, want restored 'draft wip'", pane.Prompt)
	}
}

func TestComposerIMEGuardSlashCaretOverlayAndDraftPreservation(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess, prompts, _, compacts, clears := newTestPiRPCSession(t, []agentproto.SlashCommand{
		{Name: "websearch", Description: "Search web"},
	}, nil)
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: `E:\work\warp-go`})
	pane.remoteSessions = []agentproto.SavedSession{
		{AgentID: "pi", SessionID: "s-cur", TargetID: "local", Cwd: `E:\work\warp-go`, Title: "Cur Pi Session", UpdatedAt: time.Now()},
		{AgentID: "pi", SessionID: "s-other", TargetID: "local", Cwd: `D:\other`, Title: "Other Pi Session", UpdatedAt: time.Now()},
	}
	w.pushTabIn(pane, "Pi", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	// 1. IME preedit guard: Up/Tab/Enter while Composing() must not submit or jump history.
	pane.recordPromptHistory("earlier prompt")
	tt.Type("abc")
	tt.Compose("ni", 2)
	tt.Frame()
	if !pane.promptComposing {
		t.Fatalf("expected promptComposing=true during IME preedit")
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if pane.historyIdx != -1 || pane.Prompt != "abc" {
		t.Fatalf("KeyUp during IME composition jumped history: idx=%d prompt=%q", pane.historyIdx, pane.Prompt)
	}
	tt.Type("你")
	tt.Frame()
	if pane.promptComposing || pane.Prompt != "abc你" {
		t.Fatalf("expected promptComposing=false and exact committed text 'abc你', got composing=%v prompt=%q", pane.promptComposing, pane.Prompt)
	}
	tt.Key(0, ui.KeyEnter)
	select {
	case got := <-prompts:
		if got != "abc你" {
			t.Fatalf("expected committed IME prompt 'abc你', got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for IME committed send")
	}
	waitFor(t, tt, func() bool { return sess.Snapshot().State == agentproto.StateDone }, "IME turn done")

	// Enter during active preedit must NOT submit to prompts.
	pane.wantFocus = true
	tt.Frame()
	tt.Type("xyz")
	tt.Compose("ma", 2)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	select {
	case got := <-prompts:
		t.Fatalf("Enter during IME preedit must not submit %q", got)
	case <-time.After(60 * time.Millisecond):
	}
	pane.Prompt = ""
	tt.Frame()

	// 2. Non-host slash command selection places caret AFTER trailing space.
	tt.Type("/web")
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if pane.Prompt != "/websearch " {
		t.Fatalf("slash Tab completion = %q, want %q", pane.Prompt, "/websearch ")
	}
	tt.Type("golang")
	tt.Frame()
	if pane.Prompt != "/websearch golang" {
		t.Fatalf("typing after slash completion = %q, want %q (caret must be after trailing space)", pane.Prompt, "/websearch golang")
	}
	pane.Prompt = ""
	tt.Frame()

	// 3. Host slash commands via typing + Enter (/compact, /clear, /model).
	tt.Type("/compact")
	tt.Key(0, ui.KeyEnter)
	select {
	case <-compacts:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for /compact")
	}
	if pane.Prompt != "" {
		t.Fatalf("expected /compact to clear prompt, got %q", pane.Prompt)
	}

	tt.Type("/clear")
	tt.Key(0, ui.KeyEnter)
	select {
	case <-clears:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for /clear")
	}
	if pane.Prompt != "" {
		t.Fatalf("expected /clear to clear prompt, got %q", pane.Prompt)
	}

	tt.Type("/model")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !pane.showModelPicker || pane.Prompt != "" {
		t.Fatalf("expected /model to open model picker with empty prompt; show=%v prompt=%q", pane.showModelPicker, pane.Prompt)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pane.showModelPicker {
		t.Fatalf("expected Escape to close model picker")
	}

	// 4. Overlay keyboard trap prevention: /resume while TextArea is focused.
	pane.BinPath = filepath.Join(t.TempDir(), "missing-pi")
	pane.wantFocus = true
	tt.Frame()
	tt.Type("/resume")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !pane.showResumePicker || !pane.promptFocused || pane.Prompt != "" {
		t.Fatalf("expected /resume picker open with TextArea still focused; show=%v focused=%v prompt=%q",
			pane.showResumePicker, pane.promptFocused, pane.Prompt)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if pane.resumeIdx != 1 || pane.Prompt != "" {
		t.Fatalf("KeyDown in resume picker with focused TextArea: idx=%d prompt=%q", pane.resumeIdx, pane.Prompt)
	}
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if !pane.resumeAllDirs || pane.Prompt != "" {
		t.Fatalf("KeyTab in resume picker with focused TextArea: allDirs=%v prompt=%q", pane.resumeAllDirs, pane.Prompt)
	}
	// Enter while TextArea is focused confirms/acts on resume picker without inserting '\n'.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if pane.Prompt != "" {
		t.Fatalf("KeyEnter in resume picker must not insert newline into Prompt, got %q", pane.Prompt)
	}
	if pane.showResumePicker {
		t.Fatalf("KeyEnter in resume picker should have closed picker")
	}

	// Lightbox overlay while TextArea is focused must not insert '\n' on Enter/Up/Down and closes on Escape.
	pane.lightboxImg = &lightboxState{img: agentproto.ImageBlock{Alt: "shot"}}
	pane.wantFocus = true
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if pane.Prompt != "" {
		t.Fatalf("Enter/Down while lightbox open must not insert newline into Prompt, got %q", pane.Prompt)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pane.lightboxImg != nil {
		t.Fatalf("expected Escape to close lightbox while TextArea focused")
	}

	// 5. Draft preservation when attachment is uploading.
	pane.wantFocus = true
	tt.Frame()
	pane.attachments = []*composerAttachment{{name: "img.png", uploading: true}}
	tt.Type("keep draft while uploading")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if pane.Prompt != "keep draft while uploading" {
		t.Fatalf("expected draft preserved while uploading, got %q", pane.Prompt)
	}
	pane.attachments = nil

	// Long unbroken error/system text wraps inside viewport width without clipping off-screen.
	long429 := `429: {"message":"No deployments available for selected model. All deployments for selected model are in cooldown."}`
	errSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "pi",
		Protocol: "pi-rpc",
		TargetID: "local",
		Cwd:      `E:\work\warp-go`,
		State:    agentproto.StateError,
		Err:      long429,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Text: "hi"},
			{ID: "sys-1", Kind: agentproto.EntrySystem, Text: long429},
		},
	})
	errPane := NewAgentSessionPane(w, errSess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: `E:\work\warp-go`})
	w.pushTabIn(errPane, "Long429", w.curSpaceKey())
	tt.Frame()
	if r, ok := tt.Find(long429); !ok {
		t.Fatalf("expected long 429 system entry rendered")
	} else if r.W > 780 || r.X+r.W > 1280 {
		t.Fatalf("long 429 system entry overflowed viewport width: %+v", r)
	}

	// 6. Draft preservation on ErrQueueFull + StateStarting circular buttons.
	var fullQ []agentproto.QueuedPrompt
	for i := 0; i < agentproto.MaxQueuedPrompts; i++ {
		fullQ = append(fullQ, agentproto.QueuedPrompt{ID: fmt.Sprintf("q-%d", i), Text: "q"})
	}
	startSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:       "pi",
		Protocol:      "pi-rpc",
		TargetID:      "local",
		Cwd:           `E:\work\warp-go`,
		State:         agentproto.StateStarting,
		QueuedPrompts: fullQ,
	})
	startPane := NewAgentSessionPane(w, startSess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: `E:\work\warp-go`})
	w.pushTabIn(startPane, "Starting", w.curSpaceKey())
	tt.Frame()

	// StateStarting with empty prompt mounts Stop button.
	if _, ok := tt.Find(i18n.T("gotta.proto.stop")); !ok {
		t.Fatalf("expected Stop button while StateStarting")
	}
	settings.Current().Set(func(v *settings.Values) { v.AgentWorkingSendMode = "queue" })
	defer settings.Current().Set(func(v *settings.Values) { v.AgentWorkingSendMode = "steer" })
	tt.Type("overflow draft")
	tt.Frame()
	// StateStarting with draft mounts both Send and Stop buttons.
	if _, ok := tt.Find(i18n.T("gotta.proto.send")); !ok {
		t.Fatalf("expected Send button alongside Stop while StateStarting with draft")
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if startPane.Prompt != "overflow draft" || startPane.queueErr == "" {
		t.Fatalf("expected draft preserved and queueErr set on full queue; prompt=%q err=%q", startPane.Prompt, startPane.queueErr)
	}
}

func TestParseInlineRunsAngleBracketAndNestedLinks(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []inlineRun
	}{
		{
			name: "plain angle-bracket html link",
			in:   "[xxx](</xx/xx/xx.html>)",
			want: []inlineRun{{text: "xxx", url: "/xx/xx/xx.html"}},
		},
		{
			name: "bold wrapping angle-bracket link",
			in:   "**[xxx](</xx/xx/xx.html>)**",
			want: []inlineRun{{text: "xxx", url: "/xx/xx/xx.html", bold: true}},
		},
		{
			name: "italic wrapping angle-bracket link",
			in:   "*[xxx](</xx/xx/xx.html>)*",
			want: []inlineRun{{text: "xxx", url: "/xx/xx/xx.html", italic: true}},
		},
		{
			name: "code label inside angle-bracket link",
			in:   "[`xxx`](</xx/xx/xx.html>)",
			want: []inlineRun{{text: "xxx", url: "/xx/xx/xx.html", code: true}},
		},
		{
			name: "earlier bracket does not swallow link",
			in:   "[Step 1] 查看 [xxx](</xx/xx/xx.html>)",
			want: []inlineRun{
				{text: "[Step 1] 查看 "},
				{text: "xxx", url: "/xx/xx/xx.html"},
			},
		},
		{
			name: "stray math asterisks and parens inside angle brackets",
			in:   "结果 * 2，见 [xxx](</xx/xx/foo (1).html>)，其他 * 3",
			want: []inlineRun{
				{text: "结果 * 2，见 "},
				{text: "xxx", url: "/xx/xx/foo (1).html"},
				{text: "，其他 * 3"},
			},
		},
		{
			name: "angle-bracket web url with space",
			in:   "[docs](<https://example.com/a b>)",
			want: []inlineRun{{text: "docs", url: "https://example.com/a b"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseInlineRuns(tc.in)
			if len(got) != len(tc.want) {
				t.Fatalf("parseInlineRuns(%q) got %d runs %+v, want %d runs %+v", tc.in, len(got), got, len(tc.want), tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("run[%d] = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestRenderMarkdownAngleBracketLinkClickableInChat(t *testing.T) {
	var opened []string
	cb := mdCallbacks{
		resolveRef: func(raw string) (string, int, int, bool) {
			p, ln, col, ok := parseFileRef(raw)
			return p, ln, col, ok
		},
		openFile: func(abs string, ln, col int) {
			opened = append(opened, abs)
		},
	}
	md := "**[report.html](</srv/out/report.html>)**\n\n[Step 1] 查看 [demo.html](</srv/out/my dir/demo (1).html>)"
	tt := ui.NewTester(func(c *ui.Context) {
		renderMarkdown(c, theme.Dark.UI(), md, nil, cb)
	}, 900, 300)
	tt.Frame()

	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "](") {
			t.Fatalf("found unparsed raw markdown link syntax %q in %v", txt, tt.Texts())
		}
	}
	if !tt.HasText("report.html") || !tt.HasText("demo.html") {
		t.Fatalf("expected clean link labels in rendered texts: %v", tt.Texts())
	}
	r1, ok1 := tt.Find("report.html")
	if !ok1 {
		t.Fatalf("missing report.html bounds")
	}
	// A single-link line's RichText container spans the full row width and shares
	// the child's accessible name, so click on the actual link text position.
	tt.ClickAt(r1.X+20, r1.Y+r1.H/2)
	tt.Frame()
	r2, ok2 := tt.Find("demo.html")
	if !ok2 {
		t.Fatalf("missing demo.html bounds")
	}
	tt.ClickAt(r2.X+r2.W/2, r2.Y+r2.H/2)
	tt.Frame()
	if len(opened) != 2 || opened[0] != "/srv/out/report.html" || opened[1] != "/srv/out/my dir/demo (1).html" {
		t.Fatalf("opened files = %v (r1=%+v r2=%+v), want [/srv/out/report.html, /srv/out/my dir/demo (1).html]", opened, r1, r2)
	}
}
