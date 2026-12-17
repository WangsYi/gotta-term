package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/editorpane"
	"gotta/internal/i18n"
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

	// Clicking thinking dot stop "high" updates Snapshot.ThinkingLevel cleanly.
	if err := tt.Click("high"); err != nil {
		t.Fatalf("click thinking dot 'high' failed: %v", err)
	}
	tt.Frame()
	if pane.Sess.Snapshot().ThinkingLevel != "high" {
		t.Fatalf("expected thinking level 'high' after dot-slider click, got %q", pane.Sess.Snapshot().ThinkingLevel)
	}

	// Unified search filters across current agent models AND cached cross-agent models.
	pane.modelPickerQuery = "gpt-5"
	tt.Frame()
	if !tt.HasText("GPT-5 Codex") || tt.HasText("DeepSeek V4 Pro") {
		t.Fatalf("expected unified search 'gpt-5' to match GPT-5 Codex and hide DeepSeek V4 Pro: %v", tt.Texts())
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
	if tt.HasText("DeepSeek V4 Pro") || tt.HasText("GPT-5 Codex") {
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
