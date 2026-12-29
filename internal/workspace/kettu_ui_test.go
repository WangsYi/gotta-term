package workspace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/mcphub"
)

func TestKettuUI_DestructiveConfirmGuardInAgentPaneAndOverview(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	var mu sync.Mutex
	var answered []string
	sess, wr := kettuPipeSession(t, "agy", func(cmd map[string]any, wr *testJSONLineWriter) {
		method, _ := cmd["method"].(string)
		id := cmd["id"]
		if method == "" && id != nil {
			if res, ok := cmd["result"].(map[string]any); ok {
				if out, ok := res["outcome"].(map[string]any); ok {
					optID, _ := out["optionId"].(string)
					mu.Lock()
					answered = append(answered, optID)
					mu.Unlock()
				}
			}
			return
		}
		switch method {
		case "initialize":
			_ = wr.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
		case "session/new":
			_ = wr.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "dest-guard-1"}})
		}
	})

	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: t.TempDir()})
	w.pushTabIn(pane, "DestGuard", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()

	// 1. Trigger destructive approval in AgentSessionPane.
	_ = wr.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      "dest-1",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "dest-guard-1",
			"toolCall": map[string]any{
				"toolCallId": "tc-dest-1",
				"title":      "Run rm -rf dist/",
				"kind":       "execute",
				"rawInput":   map[string]any{"command": "rm -rf dist/"},
			},
			"options": []map[string]any{
				{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "allow_always", "name": "Always allow", "kind": "allow_always"},
				{"optionId": "reject", "name": "Reject", "kind": "reject"},
			},
		},
	})
	waitFor(t, tt, func() bool {
		return sess.Snapshot().State == agentproto.StateBlocked && tt.HasText(i18n.T("gotta.agent.allow_once"))
	}, "destructive approval rendered in AgentSessionPane")

	// Empty-composer Enter must NOT auto-approve a destructive request.
	pane.Prompt = ""
	pane.wantFocus = true
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	mu.Lock()
	gotLen := len(answered)
	mu.Unlock()
	if gotLen != 0 || sess.Snapshot().State != agentproto.StateBlocked {
		t.Fatalf("empty-composer Enter must not auto-approve destructive command; answered=%v", answered)
	}

	// First click on Allow once arms the 2-step confirmation guard instead of executing immediately.
	if err := tt.Click(i18n.T("gotta.agent.allow_once")); err != nil {
		t.Fatalf("click Allow once: %v", err)
	}
	tt.Frame()
	if pane.approvalConfirmID == "" || !tt.HasText("Confirm destructive action") {
		t.Fatalf("expected 2-step destructive confirm prompt after 1st click: confirmID=%q texts=%v", pane.approvalConfirmID, tt.Texts())
	}
	mu.Lock()
	gotLen = len(answered)
	mu.Unlock()
	if gotLen != 0 {
		t.Fatalf("expected 0 approval responses before explicit 2nd confirmation, got %v", answered)
	}

	// Clicking "Confirm destructive action" executes the approval.
	if err := tt.Click("Confirm destructive action"); err != nil {
		t.Fatalf("click Confirm destructive action: %v", err)
	}
	waitFor(t, tt, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(answered) == 1 && answered[0] == "allow_once"
	}, "2nd destructive confirm dispatched approval")

	// 2. Trigger a second destructive approval and verify guard inside OverviewPane.
	_ = wr.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      "dest-2",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "dest-guard-1",
			"toolCall": map[string]any{
				"toolCallId": "tc-dest-2",
				"title":      "git reset --hard HEAD~3",
				"kind":       "execute",
				"rawInput":   map[string]any{"command": "git reset --hard HEAD~3"},
			},
			"options": []map[string]any{
				{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "allow_always", "name": "Always allow", "kind": "allow_always"},
				{"optionId": "reject", "name": "Reject", "kind": "reject"},
			},
		},
	})
	waitFor(t, tt, func() bool { return sess.Snapshot().State == agentproto.StateBlocked }, "2nd destructive approval")

	w.OpenOverviewPage()
	tt.Frame()
	ov, ok := w.ActiveTab().Focused.Leaf.(*OverviewPane)
	if !ok {
		t.Fatalf("expected OverviewPane")
	}
	// Destructive approval in Overview must NOT show Always allow button.
	if tt.HasText(i18n.T("gotta.agent.always_allow")) {
		t.Fatalf("Overview must hide Always allow for destructive approvals")
	}
	// Clicking Approve once arms Overview's inline confirm guard without executing.
	if err := tt.Click(i18n.T("gotta.overview.approve")); err != nil {
		t.Fatalf("click Overview Approve: %v", err)
	}
	tt.Frame()
	if ov.confirmApprovalID == "" || !tt.HasText("Confirm destructive action") {
		t.Fatalf("expected Overview destructive confirm guard, confirmID=%q texts=%v", ov.confirmApprovalID, tt.Texts())
	}
	mu.Lock()
	gotLen = len(answered)
	mu.Unlock()
	if gotLen != 1 {
		t.Fatalf("Overview 1st click must not execute destructive approval; answered=%v", answered)
	}
	if err := tt.Click("Confirm destructive action"); err != nil {
		t.Fatalf("click Overview Confirm destructive action: %v", err)
	}
	waitFor(t, tt, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(answered) == 2 && answered[1] == "allow_once"
	}, "Overview 2nd confirm dispatched destructive approval")
}

func TestKettuUI_EmptyComposerEnterApproval(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	var mu sync.Mutex
	var answered string
	sess, wr := kettuPipeSession(t, "agy", func(cmd map[string]any, wr *testJSONLineWriter) {
		method, _ := cmd["method"].(string)
		id := cmd["id"]
		if method == "" && id != nil {
			if res, ok := cmd["result"].(map[string]any); ok {
				if out, ok := res["outcome"].(map[string]any); ok {
					mu.Lock()
					answered, _ = out["optionId"].(string)
					mu.Unlock()
				}
			}
			return
		}
		switch method {
		case "initialize":
			_ = wr.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
		case "session/new":
			_ = wr.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "ent-ap-1"}})
		}
	})

	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: t.TempDir()})
	w.pushTabIn(pane, "EnterApprove", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	_ = wr.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      "ap-enter-1",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "ent-ap-1",
			"toolCall":  map[string]any{"toolCallId": "tc-e1", "title": "Read README.md", "kind": "read"},
			"options": []map[string]any{
				{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "reject", "name": "Reject", "kind": "reject"},
			},
		},
	})
	waitFor(t, tt, func() bool { return sess.Snapshot().State == agentproto.StateBlocked }, "non-destructive approval pending")

	// Composer is focused and empty -> single Enter approves!
	pane.Prompt = ""
	pane.wantFocus = true
	tt.Frame()
	if !pane.promptFocused {
		t.Fatalf("expected composer TextArea focused before Enter test")
	}
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return answered == "allow_once"
	}, "empty focused composer Enter approved non-destructive request")
}

type failingPromptProxy struct {
	err error
}

func (f *failingPromptProxy) Action(_ context.Context, req agentproto.ProxyActionRequest) (*agentproto.ProxyActionResult, error) {
	if req.Action == "send_prompt" {
		return nil, f.err
	}
	return &agentproto.ProxyActionResult{}, nil
}

func (f *failingPromptProxy) CloseStream() error { return nil }

func TestKettuUI_DraftAndAttachmentsPreservedOnSendError(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewProxySession(agentproto.Snapshot{
		AgentID:  "agy",
		Protocol: "acp",
		TargetID: "local",
		Cwd:      t.TempDir(),
		State:    agentproto.StateIdle,
	}, &failingPromptProxy{err: errors.New("upstream 503 unavailable")})
	defer sess.Close()

	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: t.TempDir()})
	w.pushTabIn(pane, "Preserve", w.curSpaceKey())

	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	pane.attachRawBytes("shot.png", "image/png", buf.Bytes())
	pane.Prompt = "important unsent prompt"

	pane.submitPromptWithSteer(false)
	// Prompt is optimistically cleared, then restored once SendPromptWithOptions returns error.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		w.drainWork()
		if pane.Prompt == "important unsent prompt" && len(pane.attachments) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pane.Prompt != "important unsent prompt" || len(pane.attachments) != 1 {
		t.Fatalf("expected draft & attachments restored on send failure: prompt=%q attachments=%d err=%q",
			pane.Prompt, len(pane.attachments), pane.queueErr)
	}
}

func TestKettuUI_AttachmentPreflight20MBAndImageCompression(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{AgentID: "claude", Protocol: "claude-stream", State: agentproto.StateIdle})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "claude", Cwd: t.TempDir()})

	// 1. Oversized local file (>16 MiB) warns via w.say instead of silently dropping.
	dir := t.TempDir()
	hugeFile := filepath.Join(dir, "huge.bin")
	f, err := os.Create(hugeFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(17 << 20); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	pane.attachLocalFiles([]string{hugeFile})
	if len(pane.attachments) != 0 {
		t.Fatalf("expected >16MB file rejected, got %d attachments", len(pane.attachments))
	}
	if !strings.Contains(w.notice, "16 MB") {
		t.Fatalf("expected w.say warning for >16MB file, got %q", w.notice)
	}

	// 2. Image auto-downscale (>2048px opaque PNG -> downscaled JPEG <= 2048px).
	bigOpaque := image.NewRGBA(image.Rect(0, 0, 2400, 1200))
	for y := 0; y < 1200; y++ {
		for x := 0; x < 2400; x++ {
			bigOpaque.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 120, A: 255})
		}
	}
	var opBuf bytes.Buffer
	if err := png.Encode(&opBuf, bigOpaque); err != nil {
		t.Fatal(err)
	}
	outMime, outData, ow, oh, comp := compressImageIfNeeded("image/png", opBuf.Bytes())
	if !comp || outMime != "image/jpeg" || ow != 2048 || oh != 1024 || len(outData) == 0 {
		t.Fatalf("opaque >2048px compress = (%q, %d bytes, %dx%d, comp=%v)", outMime, len(outData), ow, oh, comp)
	}

	// 3. Alpha PNG >2048px preserves PNG format & alpha channel while downscaling.
	bigAlpha := image.NewNRGBA(image.Rect(0, 0, 2200, 1100))
	bigAlpha.SetNRGBA(10, 10, color.NRGBA{R: 255, G: 0, B: 0, A: 128})
	var alBuf bytes.Buffer
	if err := png.Encode(&alBuf, bigAlpha); err != nil {
		t.Fatal(err)
	}
	aMime, aData, aw, ah, acomp := compressImageIfNeeded("image/png", alBuf.Bytes())
	if !acomp || aMime != "image/png" || aw != 2048 || ah != 1024 || len(aData) == 0 {
		t.Fatalf("alpha >2048px compress = (%q, %d bytes, %dx%d, comp=%v)", aMime, len(aData), aw, ah, acomp)
	}

	// 4. 20 MiB total payload preflight rejects combined attachments exceeding 20 MiB.
	pane.attachments = []*composerAttachment{
		{id: "a1", kind: "image", name: "one.jpg", mime: "image/jpeg", data: make([]byte, 11<<20), sizeBytes: 11 << 20},
		{id: "a2", kind: "image", name: "two.jpg", mime: "image/jpeg", data: make([]byte, 11<<20), sizeBytes: 11 << 20},
	}
	pane.Prompt = "send both"
	imgs, refs, waiting, perr := pane.collectSubmitAttachmentsChecked(pane.Prompt)
	if perr == nil || !strings.Contains(perr.Error(), "20 MB") || waiting || len(imgs) != 0 || len(refs) != 0 {
		t.Fatalf("expected 20 MB preflight error, got imgs=%d refs=%d waiting=%v err=%v", len(imgs), len(refs), waiting, perr)
	}
	// submitPromptWithSteer preserves Prompt & attachments on preflight error.
	pane.submitPromptWithSteer(false)
	if pane.Prompt != "send both" || len(pane.attachments) != 2 || !strings.Contains(pane.queueErr, "20 MB") {
		t.Fatalf("expected prompt & attachments preserved on 20 MB preflight error: prompt=%q att=%d err=%q",
			pane.Prompt, len(pane.attachments), pane.queueErr)
	}
}

func TestKettuUI_NonDestructivePickerEscAndDraftPreservingSlash(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "alpha.go"), []byte("package a"), 0o644)

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex",
		Protocol:  "codex-rpc",
		Cwd:       dir,
		State:     agentproto.StateIdle,
		AvailableCommands: []agentproto.SlashCommand{
			{Name: "custom-cmd", Description: "Custom command"},
		},
		AvailableMentions: []agentproto.SlashCommand{
			{Name: "my-skill", Description: "Skill desc", Kind: "skill"},
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "codex", Cwd: dir})
	w.pushTabIn(pane, "Picker", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	pane.Prompt = "/comp"
	pane.wantFocus = true
	tt.Frame()
	if !pane.hasActivePopup() {
		t.Fatalf("expected / slash popup active")
	}

	// Esc dismisses / popup WITHOUT clearing p.Prompt!
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pane.Prompt != "/comp" {
		t.Fatalf("Esc on / popup wiped prompt: got %q, want %q", pane.Prompt, "/comp")
	}
	if pane.hasActivePopup() {
		t.Fatalf("expected / popup dismissed after Esc")
	}
	// Changing prompt clears dismissedPickerToken and re-activates popup.
	pane.Prompt = "/compa"
	tt.Frame()
	if !pane.hasActivePopup() {
		t.Fatalf("expected / popup re-enabled after editing prompt")
	}

	// Esc on $ mention popup preserves typed $token!
	pane.Prompt = "use $my"
	pane.wantFocus = true
	tt.Frame()
	if !pane.hasActivePopup() {
		t.Fatalf("expected $ popup active")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pane.Prompt != "use $my" || pane.hasActivePopup() {
		t.Fatalf("Esc on $ popup: prompt=%q active=%v, want %q / false", pane.Prompt, pane.hasActivePopup(), "use $my")
	}

	// Esc on @ path popup preserves typed @token!
	pane.atCache = []atPathItem{{Rel: "alpha.go", Name: "alpha.go"}}
	pane.atCacheKey = pane.TargetID + "|" + dir
	pane.atCacheAt = time.Now()
	pane.Prompt = "inspect @alp"
	pane.wantFocus = true
	tt.Frame()
	if !pane.hasActivePopup() {
		t.Fatalf("expected @ popup active")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pane.Prompt != "inspect @alp" || pane.hasActivePopup() {
		t.Fatalf("Esc on @ popup: prompt=%q active=%v, want %q / false", pane.Prompt, pane.hasActivePopup(), "inspect @alp")
	}

	// Draft-preserving slash command execution: invoking /model while holding existing draft keeps draft!
	pane.Prompt = "refactor auth middleware"
	pane.executeSlashCommand("model")
	if !pane.showModelPicker || pane.Prompt != "refactor auth middleware" {
		t.Fatalf("expected /model to preserve existing draft: picker=%v prompt=%q", pane.showModelPicker, pane.Prompt)
	}
	pane.showModelPicker = false
	pane.executeSlashCommand("review")
	if pane.Prompt != "/review refactor auth middleware" {
		t.Fatalf("expected /review to prepend to draft, got %q", pane.Prompt)
	}
}

func TestKettuUI_DiffTintingAndDiffSummaryChip(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sampleDiff := "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1,3 +1,4 @@\n package main\n-oldCall()\n+newCall()\n+extraCall()"
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:     "codex",
		Protocol:    "codex-rpc",
		Cwd:         t.TempDir(),
		State:       agentproto.StateDone,
		DiffSummary: sampleDiff,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Text: "patch main.go"},
			{ID: "tc-diff", Kind: agentproto.EntryToolCall, ToolName: "apply_patch", ToolStatus: "completed", DiffText: sampleDiff},
			{ID: "a-diff", Kind: agentproto.EntryAssistant, Text: "Applied:\n```diff\n-before()\n+after()\n```"},
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "codex", Cwd: sess.Snapshot().Cwd})
	pane.expanded["tc-diff"] = true
	w.pushTabIn(pane, "DiffTest", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()

	// DiffSummary chip above composer displays file count & +2 / -1 stats.
	if !tt.HasText(i18n.T("gotta.editor.files_count", 1)) || !tt.HasText("+2") || !tt.HasText("-1") {
		t.Fatalf("expected DiffSummary chip with 1 file, +2, -1: %v", tt.Texts())
	}
	// Markdown ```diff block lines are rendered.
	if !tt.HasText("-before()") || !tt.HasText("+after()") {
		t.Fatalf("expected markdown diff fenced block lines: %v", tt.Texts())
	}

	// Expanding DiffSummary chip reveals tinted diff lines.
	if err := tt.Click(i18n.T("gotta.editor.files_count", 1)); err != nil {
		t.Fatalf("click DiffSummary chip: %v", err)
	}
	tt.Frame()
	if !pane.diffSummaryOpen || !tt.HasText("+newCall()") {
		t.Fatalf("expected DiffSummary preview expanded with +newCall(): open=%v texts=%v", pane.diffSummaryOpen, tt.Texts())
	}

	// Clicking Git jump icon on DiffSummary opens right Git drawer.
	if err := tt.Click(i18n.T("gotta.inspector.git")); err != nil {
		t.Fatalf("click Git drawer button: %v", err)
	}
	tt.Frame()
	if !w.rightOpen || w.rightPage != rightGit {
		t.Fatalf("expected Git drawer opened (open=%v page=%d)", w.rightOpen, w.rightPage)
	}

	// Code-block Copy icon micro-feedback switches to recently-copied Check state.
	if isCodeBlockRecentlyCopied(pane.imgCache, "-before()\n+after()") {
		t.Fatalf("expected code block not yet marked copied")
	}
	markCodeBlockCopied(pane.imgCache, "-before()\n+after()", w)
	if !isCodeBlockRecentlyCopied(pane.imgCache, "-before()\n+after()") {
		t.Fatalf("expected code block marked recently copied")
	}
}

func TestKettuUI_ArtifactsMCPVersioningAnnotationsAndFeedback(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	w.mcpStore = mcphub.NewStore(filepath.Join(t.TempDir(), "mcp.json"))
	hub := w.ensureMCPHub()

	dir := t.TempDir()
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "claude",
		Protocol: "claude-stream",
		TargetID: "local",
		Cwd:      dir,
		State:    agentproto.StateIdle,
	})
	bridge := newSessionUIBridge(w, hub)
	defer bridge.Close()
	bridge.BindSession(sess)

	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "claude", Cwd: dir})
	pane.uiBridge = bridge
	w.pushTabIn(pane, "ArtPane", w.curSpaceKey())

	// 1. ui_create_artifact over MCP loopback HTTP.
	out1, isErr := callSessionMCP(t, hub, bridge.sessionKey, "ui_create_artifact", map[string]any{
		"id":      "plan-1",
		"title":   "Migration Plan",
		"kind":    "markdown",
		"content": "# V1 Plan\nInitial draft body.",
		"summary": "Initial proposal",
	})
	if isErr || !strings.Contains(out1, `"version":1`) {
		t.Fatalf("ui_create_artifact = %q err=%v", out1, isErr)
	}

	// 2. ui_update_artifact appends v2.
	out2, isErr := callSessionMCP(t, hub, bridge.sessionKey, "ui_update_artifact", map[string]any{
		"id":      "plan-1",
		"content": "# V2 Plan\nRevised migration steps.",
		"summary": "Added rollback steps",
	})
	if isErr || !strings.Contains(out2, `"version":2`) {
		t.Fatalf("ui_update_artifact = %q err=%v", out2, isErr)
	}

	// Open Artifacts inspector drawer and render (advance past 320ms drawer animation).
	w.OpenArtifactsDrawer("plan-1")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	if w.rightPage != rightArtifacts || !tt.HasText("Migration Plan") || !tt.HasText("Revised migration steps.") {
		t.Fatalf("Artifacts drawer missing v2 content: page=%d texts=%v", w.rightPage, tt.Texts())
	}

	// Switch to v1 via version pill.
	if err := tt.Click("v1"); err != nil {
		t.Fatalf("click v1 pill: %v", err)
	}
	tt.Frame()
	if pane.selectedArtifactVer != 1 || !tt.HasText("Initial draft body.") {
		t.Fatalf("expected v1 preview after clicking v1 pill: ver=%d texts=%v", pane.selectedArtifactVer, tt.Texts())
	}

	// Add inline annotation & verify it renders.
	pane.artifactAnnLine = "2"
	pane.artifactAnnQuote = "Initial draft"
	pane.artifactAnnComment = "Add zero-downtime constraint"
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.artifact.annotate")); err != nil {
		t.Fatalf("click Annotate: %v", err)
	}
	tt.Frame()
	arts := sess.Artifacts()
	if len(arts) != 1 || len(arts[0].Annotations) != 1 || arts[0].Annotations[0].Line != 2 {
		t.Fatalf("expected annotation recorded on artifact: %+v", arts)
	}
	if !tt.HasText("Add zero-downtime constraint") {
		t.Fatalf("expected annotation comment rendered: %v", tt.Texts())
	}

	// 1-click "Send feedback to chat" injects structured review note into pane.Prompt!
	if err := tt.Click(i18n.T("gotta.artifact.send_feedback")); err != nil {
		t.Fatalf("click Send feedback: %v", err)
	}
	tt.Frame()
	if !strings.Contains(pane.Prompt, "[Artifact Review: Migration Plan (v1)]") ||
		!strings.Contains(pane.Prompt, "Add zero-downtime constraint") {
		t.Fatalf("expected structured artifact feedback in pane.Prompt, got %q", pane.Prompt)
	}

	// Export writes artifact file cleanly.
	expPath, err := w.exportArtifactToFile(pane, arts[0], 2, arts[0].Content)
	if err != nil {
		t.Fatalf("exportArtifactToFile: %v", err)
	}
	if data, rerr := os.ReadFile(expPath); rerr != nil || !strings.Contains(string(data), "Revised migration steps.") {
		t.Fatalf("exported artifact content mismatch: err=%v data=%q", rerr, string(data))
	}
}

func TestKettuUI_CacheExpiryRingCompactionMetricsAndAllowAlwaysInspector(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	now := time.Now()
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:          "claude",
		AgentName:        "Claude Code",
		Protocol:         "claude-stream",
		TargetID:         "local",
		Cwd:              t.TempDir(),
		State:            agentproto.StateDone,
		ContextWindow:    200000,
		LastCacheWriteAt: now.Add(-60 * time.Second),
		CacheTTLSeconds:  300,
		CompactionCount:  2,
		LastCompactedAt:  now.Add(-5 * time.Minute),
		Usage: agentproto.Usage{
			Model:           "claude-sonnet-4",
			InputTokens:     40000,
			OutputTokens:    8000,
			ContextTokens:   48000,
			CacheReadTokens: 20000,
			CostUSD:         0.24,
		},
		Entries: []agentproto.Entry{
			{ID: "u1", Kind: agentproto.EntryUser, Text: "Analyze module"},
			{
				ID:         "ap-aa-1",
				Kind:       agentproto.EntryApproval,
				ApprovalID: "perm-aa-1",
				ToolName:   "bash",
				Command:    "go test ./...",
				Options: []agentproto.ApprovalOption{
					{ID: "allow_always", Label: "Always allow", Kind: "allow_always"},
				},
			},
			{
				ID:         "ap-aa-2",
				Kind:       agentproto.EntryApproval,
				ApprovalID: "perm-aa-2",
				ToolName:   "edit_file",
				Options: []agentproto.ApprovalOption{
					{ID: "allow_always", Label: "Always allow", Kind: "allow_always"},
				},
			},
			{
				ID:   "a1",
				Kind: agentproto.EntryAssistant,
				Text: "Module analysis complete.",
				Metrics: &agentproto.TurnMetrics{
					TTFTMs:       450,
					TPS:          64.0,
					OutputTokens: 1200,
					CostUSD:      0.042,
					Completed:    true,
				},
			},
		},
	})
	// Record real Allow-Always rules via RespondApproval (populates internal map + AllowAlwaysKeys).
	_ = sess.RespondApproval("perm-aa-1", "allow_always", "Always allow", true)
	_ = sess.RespondApproval("perm-aa-2", "allow_always", "Always allow", true)
	if len(sess.Snapshot().AllowAlwaysKeys) != 2 {
		t.Fatalf("expected 2 AllowAlwaysKeys recorded, got %v", sess.Snapshot().AllowAlwaysKeys)
	}
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "claude", Cwd: sess.Snapshot().Cwd})
	w.pushTabIn(pane, "ClaudeStats", w.curSpaceKey())
	w.OpenInfoDrawer()

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	rem, frac, ok := promptCacheRemaining(sess.Snapshot(), now)
	if !ok || rem < 235*time.Second || frac <= 0.7 {
		t.Fatalf("promptCacheRemaining = (%v, %v, %v)", rem, frac, ok)
	}
	joined := strings.Join(tt.Texts(), " | ")
	firstRule := sess.Snapshot().AllowAlwaysKeys[0]
	secondRule := sess.Snapshot().AllowAlwaysKeys[1]
	for _, want := range []string{
		"Prompt cache:",
		"Compacted: 2×",
		"$0.24",
		"450ms · 64 t/s",
		firstRule,
		secondRule,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in UI texts:\n%s", want, joined)
		}
	}

	// Revoke single Allow-Always rule via Info tab icon button.
	if err := tt.Click("Revoke " + firstRule); err != nil {
		t.Fatalf("click Revoke %s: %v", firstRule, err)
	}
	tt.Frame()
	if len(sess.Snapshot().AllowAlwaysKeys) != 1 || sess.Snapshot().AllowAlwaysKeys[0] != secondRule {
		t.Fatalf("expected %s revoked, remaining: %v", firstRule, sess.Snapshot().AllowAlwaysKeys)
	}

	// Clear All Allow-Always rules via Info tab icon button.
	if err := tt.Click("Clear all"); err != nil {
		t.Fatalf("click Clear all: %v", err)
	}
	tt.Frame()
	if len(sess.Snapshot().AllowAlwaysKeys) != 0 {
		t.Fatalf("expected all AllowAlwaysKeys cleared, remaining: %v", sess.Snapshot().AllowAlwaysKeys)
	}
}

func TestPromptCacheHiddenWhenTTLUnreported(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	now := time.Now()
	// Even with a non-zero LastCacheWriteAt, TTL == 0 must hide the indicator.
	if rem, frac, ok := promptCacheRemaining(agentproto.Snapshot{
		LastCacheWriteAt: now.Add(-10 * time.Second),
		CacheTTLSeconds:  0,
	}, now); ok || rem != 0 || frac != 0 {
		t.Fatalf("expected promptCacheRemaining ok=false when TTL=0, got (%v, %v, %v)", rem, frac, ok)
	}

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:          "codex",
		AgentName:        "Codex",
		Protocol:         "codex-jsonrpc",
		TargetID:         "local",
		Cwd:              t.TempDir(),
		State:            agentproto.StateDone,
		ContextWindow:    200000,
		LastCacheWriteAt: now.Add(-10 * time.Second),
		CacheTTLSeconds:  0,
		Usage: agentproto.Usage{
			Model:           "gpt-5",
			InputTokens:     1000,
			OutputTokens:    200,
			ContextTokens:   1200,
			CacheReadTokens: 800,
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "codex", Cwd: sess.Snapshot().Cwd})
	w.pushTabIn(pane, "CodexNoCacheTTL", w.curSpaceKey())
	w.OpenInfoDrawer()

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	joined := strings.Join(tt.Texts(), " | ")
	if strings.Contains(joined, "Prompt cache:") {
		t.Fatalf("expected Prompt cache indicator hidden when TTL=0, got texts:\n%s", joined)
	}
}

func TestKettuUI_QueueReorderDrainAndStopSession(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	var cancelCalled atomic.Int32
	var drainedPrompt atomic.Value
	pp := agentproto.NewPipePair()
	preset, _ := agentcli.FindPreset("pi")
	turnGate := make(chan struct{})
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
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": "get_state", "success": true, "data": map[string]any{"sessionId": "q-reord-1"}})
			case "get_available_models", "get_commands", "get_messages", "get_session_stats":
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{}})
			case "prompt":
				msg, _ := cmd["message"].(string)
				drainedPrompt.Store(msg)
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true})
				_ = wr.write(map[string]any{"type": "agent_start"})
				if msg == "active-turn" {
					go func() {
						<-turnGate
						_ = wr.write(map[string]any{"type": "agent_end"})
					}()
				} else {
					_ = wr.write(map[string]any{"type": "agent_end"})
				}
			case "abort":
				cancelCalled.Add(1)
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": "abort", "success": true})
				select {
				case <-turnGate:
				default:
					close(turnGate)
				}
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := agentproto.NewSessionWithTransport(ctx, pp.Client, agentproto.SessionOpts{
		Agent: preset, TargetID: "local", Cwd: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: t.TempDir()})
	w.pushTabIn(pane, "QueueTest", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	// Start an active turn, then queue 2 prompts.
	_ = sess.SendPromptWithOptions(context.Background(), "active-turn", nil, false)
	waitFor(t, tt, func() bool { return sess.Snapshot().State == agentproto.StateWorking }, "active turn working")
	_ = sess.SendPromptWithOptions(context.Background(), "queued-alpha", nil, false)
	_ = sess.SendPromptWithOptions(context.Background(), "queued-beta", nil, false)
	waitFor(t, tt, func() bool { return len(sess.Snapshot().QueuedPrompts) == 2 }, "2 queued prompts")
	tt.Frame()

	// Move down on first queued prompt reorders to [queued-beta, queued-alpha].
	if err := tt.Click("Move down"); err != nil {
		t.Fatalf("click Move down: %v", err)
	}
	tt.Frame()
	qp := sess.Snapshot().QueuedPrompts
	if len(qp) != 2 || qp[0].Text != "queued-beta" || qp[1].Text != "queued-alpha" {
		t.Fatalf("expected reordered queue [queued-beta, queued-alpha], got %+v", qp)
	}

	// StopSession cancels the active turn and pauses the queue (QueuePaused=true).
	pane.StopSession()
	waitFor(t, tt, func() bool {
		return cancelCalled.Load() >= 1 && sess.Snapshot().QueuePaused
	}, "StopSession cancelled turn and paused queue")
	tt.Frame()

	if !tt.HasText("Drain queue") {
		t.Fatalf("expected Drain queue icon CTA when QueuePaused=true: %v", tt.Texts())
	}
	if err := tt.Click("Drain queue"); err != nil {
		t.Fatalf("click Drain queue: %v", err)
	}
	waitFor(t, tt, func() bool {
		v, _ := drainedPrompt.Load().(string)
		return v == "queued-beta" || v == "queued-alpha"
	}, "DrainQueue dispatched paused queued prompt")
}

func TestKettuUI_InChatOpenFindTurnOutlineAndAutoUnread(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "codex",
		Protocol: "codex-rpc",
		Cwd:      t.TempDir(),
		State:    agentproto.StateWorking,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Text: "Inspect needle alpha"},
			{ID: "a-1", Kind: agentproto.EntryAssistant, Text: "Found first needle in auth.go"},
			{ID: "u-2", Kind: agentproto.EntryUser, Text: "Check config"},
			{ID: "a-2", Kind: agentproto.EntryAssistant, Text: "Found second needle in config.go"},
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "codex", Cwd: sess.Snapshot().Cwd})
	w.pushTabIn(pane, "FindChat", w.curSpaceKey())
	chatTab := w.ActiveTab()

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	// OpenFind activates in-chat search bar and finds 3 matches for "needle".
	pane.OpenFind()
	pane.findQuery = "needle"
	tt.Frame()
	if !pane.findOpen || !tt.HasText(i18n.T("gotta.find.of", 1, 3)) {
		t.Fatalf("expected in-chat find bar showing '1 of 3': open=%v texts=%v", pane.findOpen, tt.Texts())
	}
	// Click Next match advances to 2 of 3.
	if err := tt.Click("Next match"); err != nil {
		t.Fatalf("click Next match: %v", err)
	}
	tt.Frame()
	if pane.findMatchIdx != 1 || !tt.HasText(i18n.T("gotta.find.of", 2, 3)) {
		t.Fatalf("expected match 2 of 3, idx=%d texts=%v", pane.findMatchIdx, tt.Texts())
	}
	// CloseFind closes bar.
	pane.CloseFind()
	tt.Frame()
	if pane.findOpen {
		t.Fatalf("expected CloseFind to close find bar")
	}

	// Turn Outline lists user & assistant turns cleanly.
	turns := pane.turnOutlineEntries(sess.Snapshot())
	if len(turns) != 4 {
		t.Fatalf("expected 4 outline entries, got %d", len(turns))
	}
	if !tt.HasText("Turn outline") {
		t.Fatalf("expected Turn outline icon button in action bar: %v", tt.Texts())
	}

	// Auto-Unread: switch to another tab, then transition Working -> Done on background tab.
	w.OpenOverviewPage()
	if chatTab.Unread {
		t.Fatalf("expected chatTab.Unread initially false")
	}
	doneSnap := sess.Snapshot()
	doneSnap.State = agentproto.StateDone
	sess.ApplyRemoteSnapshot(doneSnap)
	pane.checkStateNotify()
	if !chatTab.Unread {
		t.Fatalf("expected non-active tab marked Unread=true on Working -> Done transition")
	}
}

func TestKettuUI_OverviewKeyboardADBlockingFormRetryAndUsage(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	var mu sync.Mutex
	var answers []string
	sess, wr := kettuPipeSession(t, "agy", func(cmd map[string]any, wr *testJSONLineWriter) {
		method, _ := cmd["method"].(string)
		id := cmd["id"]
		if method == "" && id != nil {
			if res, ok := cmd["result"].(map[string]any); ok {
				if out, ok := res["outcome"].(map[string]any); ok {
					optID, _ := out["optionId"].(string)
					mu.Lock()
					answers = append(answers, optID)
					mu.Unlock()
				}
			}
			return
		}
		switch method {
		case "initialize":
			_ = wr.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
		case "session/new":
			_ = wr.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "ov-kb-1"}})
		}
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: t.TempDir()})
	w.pushTabIn(ap, "BlockedAgent", w.curSpaceKey())

	// Session with blocking ui_ask_form widget + usage metrics.
	formSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "claude",
		AgentName: "Claude Code",
		Protocol:  "claude-stream",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		SessionID: "form-usage-1",
		State:     agentproto.StateWorking,
		Usage: agentproto.Usage{
			Model:           "claude-sonnet-4",
			InputTokens:     12000,
			OutputTokens:    3000,
			CacheReadTokens: 6000,
			CostUSD:         0.15,
		},
		Metrics: &agentproto.TurnMetrics{AvgTPS: 52.0},
		Entries: []agentproto.Entry{
			{
				ID:   "wdg-1",
				Kind: agentproto.EntryWidget,
				Widget: &agentproto.WidgetSpec{
					ID:       "ask-deploy",
					Title:    "Confirm Deploy Target",
					Subtitle: "Choose production region",
					Status:   "active",
					Blocking: true,
				},
			},
		},
	})
	formPane := NewAgentSessionPane(w, formSess, LaunchAgentRequest{TargetID: "local", AgentID: "claude", Cwd: formSess.Snapshot().Cwd})
	w.pushTabIn(formPane, "FormAgent", w.curSpaceKey())

	// Errored session with lastUserPrompt for Retry button verification.
	errSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "pi",
		AgentName: "Pi",
		Protocol:  "pi-rpc",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		SessionID: "err-retry-1",
		State:     agentproto.StateError,
		Err:       "connection reset",
		Entries: []agentproto.Entry{
			{ID: "u-err", Kind: agentproto.EntryUser, Text: "retry me please"},
		},
	})
	errPane := NewAgentSessionPane(w, errSess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: errSess.Snapshot().Cwd})
	w.pushTabIn(errPane, "ErroredPi", w.curSpaceKey())

	// Push approval with command + diff + allow_always option.
	_ = wr.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      "ov-ad-1",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "ov-kb-1",
			"toolCall": map[string]any{
				"toolCallId": "tc-ad-1",
				"title":      "Edit app.go",
				"kind":       "edit",
				"rawInput":   map[string]any{"command": "edit app.go"},
			},
			"options": []map[string]any{
				{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "allow_always", "name": "Always allow", "kind": "allow_always"},
				{"optionId": "reject", "name": "Reject", "kind": "reject"},
			},
		},
	})

	w.OpenOverviewPage()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 920)
	waitFor(t, tt, func() bool {
		return sess.Snapshot().State == agentproto.StateBlocked && tt.HasText("BlockedAgent")
	}, "Overview shows blocked approval")

	// Verify Usage summary, Blocking Form, Allow Always, Expand preview, and Retry button!
	for _, want := range []string{
		i18n.T("gotta.usage.title") + " · " + i18n.T("gotta.usage.today"),
		"$0.15",
		"FormAgent · Confirm Deploy Target",
		i18n.T("gotta.agent.always_allow"),
		i18n.T("gotta.sidebar.retry"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("Overview missing %q: %v", want, tt.Texts())
		}
	}

	// Expand command preview on Overview approval card.
	if err := tt.Click(i18n.T("gotta.agent.expand_detail")); err != nil {
		t.Fatalf("click expand preview in Overview: %v", err)
	}
	tt.Frame()
	if !tt.HasText("edit app.go") {
		t.Fatalf("expected expanded command preview in Overview: %v", tt.Texts())
	}

	// Focus Overview scroll container (not sidebar!) & press 'A' to approve.
	ov := w.ActiveTab().Focused.Leaf.(*OverviewPane)
	ov.selectedIdx = 0
	tt.ClickAt(600, 120)
	tt.Frame()
	tt.Key(0, ui.KeyA)
	waitFor(t, tt, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(answers) == 1 && answers[0] == "allow_once"
	}, "Overview 'A' key approved pending request")

	// Trigger a second approval & press 'D' to deny.
	_ = wr.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      "ov-ad-2",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "ov-kb-1",
			"toolCall":  map[string]any{"toolCallId": "tc-ad-2", "title": "Edit other.go", "kind": "edit"},
			"options": []map[string]any{
				{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "reject", "name": "Reject", "kind": "reject"},
			},
		},
	})
	waitFor(t, tt, func() bool { return sess.Snapshot().State == agentproto.StateBlocked }, "2nd approval for D key")
	tt.ClickAt(600, 120)
	tt.Frame()
	tt.Key(0, ui.KeyD)
	waitFor(t, tt, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(answers) == 2 && answers[1] == "reject"
	}, "Overview 'D' key denied pending request")
}

func TestKettuUI_NarrowWidthComposerKeepsSendVisible(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:           "codex",
		AgentName:         "Codex",
		Protocol:          "codex-rpc",
		Cwd:               t.TempDir(),
		State:             agentproto.StateIdle,
		SupportsFastMode:  true,
		ThinkingLevel:     "high",
		AvailableThinking: []string{"low", "medium", "high"},
		Mode:              "default",
		AvailableModes: []agentproto.ModeOption{
			{ID: "default", Name: "Default"},
			{ID: "full-auto", Name: "Full Auto"},
		},
		Usage: agentproto.Usage{Model: "gpt-5-codex", ContextTokens: 12000, ContextPct: 12},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "codex", Cwd: sess.Snapshot().Cwd})
	pane.Prompt = "hello"

	// Render at narrow 380px split pane width: Send button must remain inside viewport bounds!
	tt := ui.NewTester(func(c *ui.Context) { pane.View(c) }, 380, 640)
	tt.Frame()
	tt.Frame() // 2nd frame uses measured composerHandle.Bounds(c).W (<480)
	r, ok := tt.Find(i18n.T("gotta.proto.send"))
	if !ok {
		t.Fatalf("expected Send button visible at narrow 380px width: %v", tt.Texts())
	}
	if r.X+r.W > 380.5 {
		t.Fatalf("Send button clipped outside 380px narrow viewport: rect=%+v", r)
	}
	_ = errors.New
}
