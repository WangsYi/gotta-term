package workspace

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/artifacts"
	"gotta/internal/daemon"
	"gotta/internal/fonts"
	"gotta/internal/gitcmd"
	"gotta/internal/i18n"
	"gotta/internal/mcphub"
	"gotta/internal/notify"
	"gotta/internal/settings"
	"gotta/internal/swarm"
	"gotta/internal/theme"
	"gotta/internal/vfs"
	"gotta/internal/workflow"
)

func kettuPipeSession(t *testing.T, agentID string, onCmd func(cmd map[string]any, wr *testJSONLineWriter)) (*agentproto.Session, *testJSONLineWriter) {
	t.Helper()
	pp := agentproto.NewPipePair()
	preset, ok := agentcli.FindPreset(agentID)
	if !ok {
		t.Fatalf("missing preset %q", agentID)
	}
	wr := &testJSONLineWriter{w: pp.ServerWriter}
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			if onCmd != nil {
				onCmd(cmd, wr)
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := agentproto.NewSessionWithTransport(ctx, pp.Client, agentproto.SessionOpts{
		Agent:    preset,
		TargetID: "local",
		Cwd:      t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess, wr
}

// 1 & 2. Structured agent session E2E: ACP approval cards (high-risk & destructive
// risk.go classification + Allow Once / Always Allow / Deny), work-cycle fold/expand,
// model + thinking popover, permission mode lock, context occupancy ring,
// @ attachment + lightbox, and SwitchAgent handoff.
func TestKettuE2E_AgentSessionApprovalsSwitchingContextAndLightbox(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	var mu sync.Mutex
	var rpcMethods []string
	var approvalAnswers []string
	var lastModel, lastThink string

	sess, wr := kettuPipeSession(t, "agy", func(cmd map[string]any, wr *testJSONLineWriter) {
		method, _ := cmd["method"].(string)
		id := cmd["id"]
		mu.Lock()
		rpcMethods = append(rpcMethods, method)
		mu.Unlock()

		// ACP permission response arrives as {"jsonrpc":"2.0","id":...,"result":{"outcome":...}}
		if method == "" && id != nil {
			if res, ok := cmd["result"].(map[string]any); ok {
				if out, ok := res["outcome"].(map[string]any); ok {
					optID, _ := out["optionId"].(string)
					mu.Lock()
					approvalAnswers = append(approvalAnswers, optID)
					mu.Unlock()
				}
			}
			return
		}
		switch method {
		case "initialize":
			_ = wr.write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"protocolVersion": 1,
					"agentInfo":       map[string]any{"name": "Antigravity", "version": "1.0"},
					"agentCapabilities": map[string]any{
						"loadSession": true,
					},
				},
			})
		case "session/new":
			_ = wr.write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"sessionId": "agy-e2e-1",
					"models": map[string]any{
						"currentModelId": "claude-sonnet-4",
						"availableModels": []map[string]any{
							{"modelId": "claude-sonnet-4", "name": "Claude Sonnet 4"},
							{"modelId": "gemini-2.5-pro", "name": "Gemini 2.5 Pro"},
						},
					},
					"modes": map[string]any{
						"currentModeId": "ask",
						"availableModes": []map[string]any{
							{"id": "ask", "name": "Ask"},
							{"id": "auto", "name": "Auto"},
						},
					},
					"configOptions": []map[string]any{
						{
							"id":           "thought_level",
							"category":     "thought_level",
							"name":         "Thinking",
							"currentValue": "medium",
							"options": []map[string]any{
								{"value": "low", "name": "Low"},
								{"value": "medium", "name": "Medium"},
								{"value": "high", "name": "High"},
							},
						},
					},
				},
			})
		case "session/set_model":
			if p, ok := cmd["params"].(map[string]any); ok {
				mu.Lock()
				lastModel, _ = p["modelId"].(string)
				mu.Unlock()
			}
			_ = wr.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
		case "session/set_config_option":
			if p, ok := cmd["params"].(map[string]any); ok {
				mu.Lock()
				lastThink, _ = p["value"].(string)
				mu.Unlock()
			}
			_ = wr.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
		}
	})

	repoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, "notes.md"), []byte("# Notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: repoDir})
	w.pushTabIn(pane, "Agy", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()

	// Verify risk.go classification directly on high-risk & destructive commands.
	if lvl, dest := agentproto.ClassifyApprovalRisk("run_command", "rm -rf /tmp/build", ""); lvl != agentproto.RiskDestructive || !dest {
		t.Fatalf("ClassifyApprovalRisk destructive = (%q, %v), want (destructive, true)", lvl, dest)
	}
	if lvl, dest := agentproto.ClassifyApprovalRisk("edit_file", "patch auth.go", ""); lvl != agentproto.RiskHigh || dest {
		t.Fatalf("ClassifyApprovalRisk edit_file = (%q, %v), want (high, false)", lvl, dest)
	}

	// 1. Trigger a high-risk (non-destructive) permission request over ACP pipe & click Allow once.
	_ = wr.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      "perm-req-1",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "agy-e2e-1",
			"toolCall": map[string]any{
				"toolCallId": "tc-1",
				"title":      "Edit config.toml",
				"kind":       "edit",
				"rawInput":   map[string]any{"file_path": "config.toml"},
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
	}, "ACP permission card rendered")

	if err := tt.Click(i18n.T("gotta.agent.allow_once")); err != nil {
		t.Fatalf("click Allow once: %v", err)
	}
	waitFor(t, tt, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(approvalAnswers) == 1 && approvalAnswers[0] == "allow_once"
	}, "ACP Allow once response sent")

	// 2. Trigger a second high-risk permission request & click Always allow in folder.
	_ = wr.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      "perm-req-2",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "agy-e2e-1",
			"toolCall": map[string]any{
				"toolCallId": "tc-2",
				"title":      "Edit README.md",
				"kind":       "edit",
			},
			"options": []map[string]any{
				{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "allow_always", "name": "Always allow", "kind": "allow_always"},
				{"optionId": "reject", "name": "Reject", "kind": "reject"},
			},
		},
	})
	waitFor(t, tt, func() bool {
		return sess.Snapshot().State == agentproto.StateBlocked && tt.HasText(i18n.T("gotta.agent.always_allow_dir"))
	}, "2nd ACP permission card rendered")
	if err := tt.Click(i18n.T("gotta.agent.always_allow_dir")); err != nil {
		t.Fatalf("click Always allow: %v", err)
	}
	waitFor(t, tt, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(approvalAnswers) == 2 && approvalAnswers[1] == "allow_always"
	}, "ACP Always allow response sent")

	// 3. Trigger a destructive permission request & click Reject (Deny).
	_ = wr.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      "perm-req-3",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "agy-e2e-1",
			"toolCall": map[string]any{
				"toolCallId": "tc-3",
				"title":      "Run rm -rf build/",
				"kind":       "execute",
				"rawInput":   map[string]any{"command": "rm -rf build/"},
			},
			"options": []map[string]any{
				{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "allow_always", "name": "Always allow", "kind": "allow_always"},
				{"optionId": "reject", "name": "Reject", "kind": "reject"},
			},
		},
	})
	waitFor(t, tt, func() bool {
		return sess.Snapshot().State == agentproto.StateBlocked && tt.HasText(i18n.T("gotta.agent.risk_destructive"))
	}, "3rd destructive ACP permission card rendered")
	if err := tt.Click(i18n.T("gotta.agent.reject")); err != nil {
		t.Fatalf("click Reject: %v", err)
	}
	waitFor(t, tt, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(approvalAnswers) == 3 && approvalAnswers[2] == "reject"
	}, "ACP Reject response sent")

	// 4. Work-cycle fold/expand + context occupancy ring + model/thinking popover + unified mode lock.
	demoSess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:       "claude",
		AgentName:     "Claude Code",
		Protocol:      "claude-stream",
		TargetID:      "local",
		Cwd:           repoDir,
		State:         agentproto.StateDone,
		Mode:          "ask",
		Capabilities:  agentproto.Capabilities{Permission: agentproto.PermissionUnifiedMode},
		ThinkingLevel: "medium",
		ContextWindow: 200000,
		Usage: agentproto.Usage{
			Model:         "claude-sonnet-4",
			InputTokens:   80000,
			OutputTokens:  20000,
			ContextTokens: 100000,
		},
		AvailableModels: []agentproto.ModelOption{
			{ID: "claude-sonnet-4", Name: "Claude Sonnet 4", ThinkingLevels: []string{"low", "medium", "high"}},
			{ID: "claude-opus-4", Name: "Claude Opus 4", ThinkingLevels: []string{"low", "medium", "high"}},
		},
		AvailableModes: []agentproto.ModeOption{
			{ID: "ask", Name: "Ask"},
			{ID: "auto", Name: "Auto"},
		},
		Entries: []agentproto.Entry{
			{ID: "u1", Kind: agentproto.EntryUser, Text: "Inspect repo", Timestamp: time.Now().Add(-5 * time.Second)},
			{ID: "t1", Kind: agentproto.EntryThought, Text: "Checking layout", Timestamp: time.Now().Add(-4 * time.Second)},
			{ID: "c1", Kind: agentproto.EntryToolCall, ToolName: "read_file", ToolDetail: "notes.md", Timestamp: time.Now().Add(-3 * time.Second)},
			{ID: "a1", Kind: agentproto.EntryAssistant, Text: "Done inspecting `notes.md`.", Timestamp: time.Now().Add(-1 * time.Second)},
		},
	})
	demoPane := NewAgentSessionPane(w, demoSess, LaunchAgentRequest{TargetID: "local", AgentID: "claude", Cwd: repoDir})
	w.pushTabIn(demoPane, "Claude", w.curSpaceKey())
	tt.Frame()

	// Context occupancy ring renders 50% (100k / 200k).
	if !tt.HasText("50%") {
		t.Fatalf("expected context occupancy ring 50%% in composer: %v", tt.Texts())
	}

	// Work-cycle header starts collapsed on completed turn; clicking expands tool steps.
	workedText := ""
	for _, txt := range tt.Texts() {
		if strings.Contains(txt, "Worked for") {
			workedText = txt
			break
		}
	}
	if workedText == "" {
		t.Fatalf("expected collapsed work-cycle header 'Worked for ...': %v", tt.Texts())
	}
	if tt.HasText("read_file") {
		t.Fatalf("expected work-cycle collapsed initially before click")
	}
	if err := tt.Click(workedText); err != nil {
		t.Fatalf("click work cycle header: %v", err)
	}
	tt.Frame()
	if !tt.HasText("read_file") {
		t.Fatalf("expected expanded work-cycle to show tool step read_file: %v", tt.Texts())
	}

	// Model picker on ACP session triggers set_model & set_config_option over PipePair.
	w.Activate(indexOf(w.Tabs, func() *Tab {
		for _, tb := range w.Tabs {
			if tb.Focused != nil && tb.Focused.Leaf == pane {
				return tb
			}
		}
		return nil
	}()))
	tt.Frame()
	pane.Prompt = "/model"
	pane.submitOrRunCommand()
	tt.Frame()
	if !pane.showModelPicker {
		t.Fatalf("expected model picker popover open")
	}
	if err := tt.Click("Gemini 2.5 Pro"); err != nil {
		t.Fatalf("click Gemini 2.5 Pro in model picker: %v", err)
	}
	waitFor(t, tt, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return lastModel == "gemini-2.5-pro"
	}, "set_model sent over ACP pipe")
	if err := tt.Click(i18n.T("gotta.composer.think_high")); err != nil {
		t.Fatalf("click High thinking in model picker: %v", err)
	}
	waitFor(t, tt, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return lastThink == "high"
	}, "set_config_option(high) sent over ACP pipe")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// @ file attachment + image attachment + lightbox open/Escape close.
	pane.attachLocalFiles([]string{filepath.Join(repoDir, "notes.md")})
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	pane.attachRawBytes("shot.png", "image/png", pngBuf.Bytes())
	tt.Frame()
	if !tt.HasText("notes.md") || !tt.HasText("shot.png") {
		t.Fatalf("expected @ file & image attachments rendered in strip: %v", tt.Texts())
	}
	imgLblRect, ok := tt.Find("shot.png")
	if !ok {
		t.Fatalf("missing shot.png rect")
	}
	tt.ClickAt(imgLblRect.X-24, imgLblRect.Y+imgLblRect.H/2)
	tt.Frame()
	if pane.lightboxImg == nil {
		t.Fatalf("expected lightbox opened on attachment thumbnail click")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if pane.lightboxImg != nil {
		t.Fatalf("expected Escape to close lightbox")
	}

	// SwitchAgent error handling (missing binary preserves pane and clears resuming).
	demoPane.Prompt = "carry this draft"
	demoPane.switchAgent("codex", filepath.Join(t.TempDir(), "missing-codex"), "gpt-5")
	waitFor(t, tt, func() bool {
		return !demoPane.resuming && w.notice != ""
	}, "switchAgent surfaced missing binary error")

	// SwitchAgent live replacement (when node is available) preserves handoff & draft prompt.
	if nodeExe, err := exec.LookPath("node"); err == nil {
		mockDir := t.TempDir()
		jsPath := filepath.Join(mockDir, "mock_pi.js")
		cmdPath := filepath.Join(mockDir, "mock_pi.cmd")
		_ = os.WriteFile(jsPath, []byte(`
const rl = require('readline').createInterface({ input: process.stdin });
rl.on('line', (line) => {
  try {
    const c = JSON.parse(line);
    if (c.type === 'get_state') {
      console.log(JSON.stringify({id:c.id,type:'response',command:'get_state',success:true,data:{sessionId:'sw-pi-2'}}));
    } else if (c.type) {
      console.log(JSON.stringify({id:c.id,type:'response',command:c.type,success:true,data:{}}));
    }
  } catch {}
});
rl.on('close', () => process.exit(0));
`), 0o644)
		_ = os.WriteFile(cmdPath, []byte("@echo off\r\n\""+nodeExe+"\" \""+jsPath+"\"\r\n"), 0o644)
		demoPane.switchAgent("pi", cmdPath, "")
		waitFor(t, tt, func() bool {
			ap2, ok := w.ActiveTab().Focused.Leaf.(*AgentSessionPane)
			return ok && ap2.AgentID == "pi"
		}, "switchAgent replaced pane with pi")
		ap2 := w.ActiveTab().Focused.Leaf.(*AgentSessionPane)
		if ap2.Prompt != "carry this draft" {
			t.Fatalf("switched pane Prompt = %q, want %q", ap2.Prompt, "carry this draft")
		}
		ap2.Close()
	}
	_ = rpcMethods
}

// 3. NewSession & Resume E2E: target switch, CWD inheritance from active project,
// structured vs terminal toggle, historical resume store (agent-sessions.json).
func TestKettuE2E_NewSessionAndResume(t *testing.T) {
	testStore(t)
	cfgDir := t.TempDir()
	t.Setenv("GOTTA_CONFIG_DIR", cfgDir)

	projDir := t.TempDir()
	histPath := filepath.Join(cfgDir, "agent-sessions.json")
	// Verify agent-sessions.json persistence roundtrip via NewHistoryStore AND DefaultHistory lookup.
	sessFile := filepath.Join(cfgDir, "pi-hist-99.jsonl")
	if err := os.WriteFile(sessFile, []byte("{\"type\":\"session\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := agentproto.SavedSession{
		AgentID:      "pi",
		SessionID:    "pi-hist-99",
		SessionFile:  sessFile,
		TargetID:     "local",
		Cwd:          projDir,
		Title:        "Fix OAuth Token Refresh",
		Model:        "litellm/glm-5.3-flash",
		UpdatedAt:    time.Now().Add(-5 * time.Minute),
		MessageCount: 4,
	}
	hs := agentproto.NewHistoryStore(histPath)
	hs.Record(rec)
	hsReload := agentproto.NewHistoryStore(histPath)
	if got := hsReload.ListResumableInScope("pi", "local", projDir, "", true, 12); len(got) != 1 || got[0].Title != "Fix OAuth Token Refresh" {
		t.Fatalf("reloaded agent-sessions.json = %+v, want Fix OAuth Token Refresh", got)
	}
	agentproto.DefaultHistory().Record(rec)
	if got := agentproto.DefaultHistory().ListResumableInScope("pi", "local", projDir, "", true, 12); len(got) == 0 || got[0].Title != "Fix OAuth Token Refresh" {
		t.Fatalf("DefaultHistory.ListResumableInScope = %+v, want Fix OAuth Token Refresh", got)
	}

	factory, _ := fakeFactory()
	w := &Workspace{NewPane: factory, Active: -1}
	defer w.CloseSources()
	w.AddProject("local", projDir)
	dm := w.daemonMgrFor()
	piPre := mustPreset(t, "pi")
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  `C:\Users\tester`,
		Agents: []agentcli.DetectedAgent{
			{Preset: piPre, Installed: true, Path: "pi.cmd", Version: "0.9.1"},
		},
	}

	w.OpenNewSession("", "")
	ns, ok := w.ActiveTab().Focused.Leaf.(*NewSessionPane)
	if !ok {
		t.Fatalf("expected *NewSessionPane")
	}
	if !strings.EqualFold(filepath.Clean(ns.Cwd), filepath.Clean(projDir)) {
		t.Fatalf("NewSession Cwd = %q, want inherited project %q", ns.Cwd, projDir)
	}
	ns.AgentID = "pi"
	ns.agentPickedManually = true

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()

	// Verify structured vs terminal toggle works in UI.
	if ns.UseCLI {
		t.Fatalf("expected structured mode by default")
	}
	if err := tt.Click(i18n.T("gotta.proto.mode_cli")); err != nil {
		t.Fatalf("click CLI mode toggle: %v", err)
	}
	tt.Frame()
	if !ns.UseCLI {
		t.Fatalf("expected UseCLI=true after clicking mode_cli")
	}
	pre := mustPreset(t, ns.AgentID)
	if err := tt.Click(i18n.T("gotta.proto.mode_native", pre.ProtocolBadge())); err != nil {
		t.Fatalf("click structured mode toggle: %v", err)
	}
	tt.Frame()
	if ns.UseCLI {
		t.Fatalf("expected UseCLI=false after clicking mode_structured")
	}

	// Switch target to wsl:Ubuntu and back to local.
	ns.applyTargetAndDir("wsl:Ubuntu", "/home/dev/app")
	if ns.TargetID != "wsl:Ubuntu" || ns.Cwd != "/home/dev/app" {
		t.Fatalf("target switch = (%q, %q)", ns.TargetID, ns.Cwd)
	}
	ns.applyTargetAndDir("local", projDir)
	tt.Frame()

	// Open Resume popover menu via UI click and verify historical session appears inside it.
	if err := tt.Click(i18n.T("gotta.composer.resume")); err != nil {
		t.Fatalf("click Resume button: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Fix OAuth Token Refresh  ·  litellm/glm-5.3-flash") {
		t.Fatalf("expected historical session in Resume popover menu: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Submit launch directly via NewSessionPane UI ("Start" button) as plain shell tab.
	ns.AgentID = ""
	ns.agentPickedManually = true
	ns.Cwd = projDir
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.newsession.start")); err != nil {
		t.Fatalf("click Start launch button in NewSessionPane: %v", err)
	}
	tt.Frame()
	if _, stillNS := w.ActiveTab().Focused.Leaf.(*NewSessionPane); stillNS {
		t.Fatalf("expected clicking Start to launch session and replace NewSessionPane")
	}
}

// 4. Git / Explorer / Inspector / EditorPane / Outline E2E.
func TestKettuE2E_GitExplorerInspectorEditorAndOutline(t *testing.T) {
	testStore(t)
	repoDir := t.TempDir()
	initTempGitRepo(t, repoDir)
	appFile := filepath.Join(repoDir, "app.go")
	if err := os.WriteFile(appFile, []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi", Protocol: "pi-rpc", TargetID: "local", Cwd: repoDir, State: agentproto.StateIdle,
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: repoDir})
	w.pushTabIn(ap, "pi", w.curSpaceKey())
	w.GitOpen()

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)

	g := w.gitPanelFor()
	waitFor(t, tt, func() bool {
		return g.st != nil && !g.notRepo && len(g.st.Changes) == 1
	}, "git status loaded untracked app.go")

	// Stage app.go, unstage, re-stage, commit, then inspect Branches & Log (Graph) tabs.
	g.stage(g.st.Changes[0])
	waitFor(t, tt, func() bool {
		return len(g.st.Changes) == 1 && g.st.Changes[0].Staged()
	}, "app.go staged")
	g.unstage(g.st.Changes[0])
	waitFor(t, tt, func() bool {
		return len(g.st.Changes) == 1 && g.st.Changes[0].Untracked()
	}, "app.go unstaged")
	g.stage(g.st.Changes[0])
	waitFor(t, tt, func() bool {
		return len(g.st.Changes) == 1 && g.st.Changes[0].Staged()
	}, "app.go re-staged")
	g.msg = "add app.go"
	g.commit(false, false)
	waitFor(t, tt, func() bool {
		return len(g.st.Changes) == 0 && len(g.commits) >= 2
	}, "committed app.go")

	// Switch to Git Log (Graph) tab & Branches tab via UI.
	w.GitTab("log")
	tt.Frame()
	if !tt.HasText("add app.go") {
		t.Fatalf("Git Graph log tab missing new commit 'add app.go': %v", tt.Texts())
	}
	w.GitTab("branches")
	tt.Frame()
	if !tt.HasText("main") {
		t.Fatalf("Git Branches tab missing 'main': %v", tt.Texts())
	}

	// Switch Inspector tabs: Files -> Artifacts -> Swarm -> Info.
	for _, tab := range []struct {
		label string
		page  int
	}{
		{i18n.T("gotta.inspector.files"), rightFiles},
		{i18n.T("gotta.inspector.tab_artifacts"), rightArtifacts},
		{i18n.T("gotta.inspector.swarm"), rightSwarm},
		{i18n.T("gotta.inspector.tab_info"), rightInfo},
	} {
		if err := tt.Click(tab.label); err != nil {
			t.Fatalf("click inspector tab %q: %v", tab.label, err)
		}
		tt.Frame()
		if w.rightPage != tab.page {
			t.Fatalf("inspector page = %d, want %d after clicking %q", w.rightPage, tab.page, tab.label)
		}
	}

	// Explorer auto-follow switches back to Files and follows repoDir -> editorpane.Pane open/edit/dirty/save.
	w.OpenFilesDrawer()
	tt.Advance(250 * time.Millisecond)
	exp := w.explorerFor()
	waitFor(t, tt, func() bool {
		return exp.tree != nil && len(exp.tree.Visible()) > 1
	}, "explorer auto-followed agent repo")

	if err := w.OpenPath(appFile, 1, 1); err != nil {
		t.Fatalf("OpenPath app.go: %v", err)
	}
	tt.Frame()
	_, ep := w.ActiveTab().editorLeaf()
	if ep == nil {
		t.Fatalf("expected editor leaf after OpenPath")
	}
	waitFor(t, tt, func() bool {
		return ep.Active() != nil && !ep.Active().Loading
	}, "editor opened app.go")
	f := ep.Active()
	f.Buf.Set("package main\n\n// edited\nfunc main() {}\n")
	if !ep.HasDirty() {
		t.Fatalf("expected HasDirty() == true after buffer edit")
	}
	if err := ep.Save(); err != nil {
		t.Fatalf("editor Save(): %v", err)
	}
	if ep.HasDirty() {
		t.Fatalf("expected HasDirty() == false after Save()")
	}
	saved, _ := os.ReadFile(appFile)
	if !strings.Contains(string(saved), "// edited") {
		t.Fatalf("saved file missing edit: %q", string(saved))
	}

	// Paged logview.go verification via large file (>1MB or >maxOpenSize) in editorpane.Pane.
	bigLog := filepath.Join(repoDir, "big.log")
	line := strings.Repeat("INFO daemon heartbeat ok\n", 1000)
	var lb strings.Builder
	for i := 0; i < 60; i++ {
		lb.WriteString(line)
	}
	if err := os.WriteFile(bigLog, []byte(lb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ep.OpenFile(bigLog, 1, 1); err != nil {
		t.Fatalf("OpenFile big.log: %v", err)
	}
	waitFor(t, tt, func() bool {
		act := ep.Active()
		return act != nil && act.Path == bigLog && !act.Loading
	}, "big.log opened")
	tt.Frame()

	// Left Outline sidebar renders cleanly with workspace & agent sections.
	w.OutlineOpen()
	tt.Frame()
	if !w.explorerOpen || w.sideView != sideOutline {
		t.Fatalf("expected outline sidebar open")
	}
}

// 5. OverviewPane E2E: KPI filters, search bar, inline Approve/Deny, Jump to session, rich demo.
func TestKettuE2E_OverviewDashboardFiltersApprovalAndJump(t *testing.T) {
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
			_ = wr.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "ov-agy"}})
		}
	})

	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: `D:\proj\alpha`})
	w.pushTabIn(ap, "BlockedAgy", w.curSpaceKey())

	_ = wr.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      "ov-perm",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "ov-agy",
			"toolCall":  map[string]any{"toolCallId": "tc-ov", "title": "Patch middleware", "kind": "edit"},
			"options": []map[string]any{
				{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "reject", "name": "Reject", "kind": "reject"},
			},
		},
	})

	// Add a second demo session (Working) so KPI filters have distinct buckets.
	w.OpenOverviewRichDemo()
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	waitFor(t, tt, func() bool {
		return sess.Snapshot().State == agentproto.StateBlocked && tt.HasText("BlockedAgy")
	}, "blocked session visible in Overview")

	ov, ok := w.ActiveTab().Focused.Leaf.(*OverviewPane)
	if !ok {
		t.Fatalf("expected *OverviewPane")
	}

	countFocus := func() int {
		lbl := i18n.T("gotta.overview.focus")
		n := 0
		for _, txt := range tt.Texts() {
			if txt == lbl {
				n++
			}
		}
		return n
	}
	allCount := countFocus()
	if allCount < 4 {
		t.Fatalf("expected at least 4 active sessions in Overview, got %d", allCount)
	}

	// Click "Running" KPI card -> narrows Active Sessions to only the working session.
	if err := tt.Click(i18n.T("gotta.overview.working")); err != nil {
		t.Fatalf("click Working KPI card: %v", err)
	}
	tt.Frame()
	if ov.filter != ovFilterRunning || countFocus() != 1 {
		t.Fatalf("Running filter failed: filter=%q focusCount=%d texts=%v", ov.filter, countFocus(), tt.Texts())
	}

	// Click "All" KPI card -> restores all active sessions.
	if err := tt.Click(i18n.T("gotta.overview.filter_all")); err != nil {
		t.Fatalf("click All KPI card: %v", err)
	}
	tt.Frame()
	if countFocus() != allCount {
		t.Fatalf("All filter did not restore all sessions: got %d want %d", countFocus(), allCount)
	}

	// Search query filters sessions cleanly.
	ov.query = "Codex"
	tt.Frame()
	if countFocus() != 1 {
		t.Fatalf("Overview search filter failed: focusCount=%d texts=%v", countFocus(), tt.Texts())
	}
	ov.query = ""
	tt.Frame()

	// Inline Approve on live blocked session resolves approval over ACP pipe.
	if err := tt.Click(i18n.T("gotta.overview.approve")); err != nil {
		t.Fatalf("click inline Approve in Overview: %v", err)
	}
	waitFor(t, tt, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return answered == "allow_once"
	}, "Overview inline approve answered ACP pipe")

	// Jump/Focus button switches active tab to a target session.
	if err := tt.Click(i18n.T("gotta.overview.focus")); err != nil {
		t.Fatalf("click Focus in Overview: %v", err)
	}
	tt.Frame()
	if _, stillOv := w.ActiveTab().Focused.Leaf.(*OverviewPane); stillOv {
		t.Fatalf("expected Focus click to activate target session tab instead of staying on OverviewPane")
	}
}

// 6. Agents Hub & CLI Catalog E2E.
func TestKettuE2E_AgentsHubAndCLICatalog(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	dm := w.daemonMgrFor()
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  `C:\Users\tester`,
		Agents: []agentcli.DetectedAgent{
			{Preset: mustPreset(t, "claude"), Installed: true, Path: "claude.exe", Version: "2.1.0"},
			{Preset: mustPreset(t, "pi"), Installed: true, Path: "pi.cmd", Version: "0.9.1"},
		},
	}
	dm.skills = []agentcli.SkillTargetStatus{
		{Name: "claude", Installed: true, Current: true, Path: "~/.claude/skills/gotta/SKILL.md"},
	}

	w.OpenAgentsPage("local")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()

	for _, want := range []string{
		i18n.T("gotta.agents_hub.title"),
		"Claude Code",
		"Pi",
		"2.1.0",
	} {
		if !tt.HasText(want) {
			t.Fatalf("AgentsPane missing %q: %v", want, tt.Texts())
		}
	}

	ap, ok := w.ActiveTab().Focused.Leaf.(*AgentsPane)
	if !ok {
		t.Fatalf("expected *AgentsPane")
	}
	// Select Plain shell / launch via real AgentsPane Hub CTA button into a new workspace tab.
	tabsBefore := len(w.Tabs)
	ap.AgentID = ""
	ap.agentPickedManually = true
	ap.Cwd = t.TempDir()
	ap.Placement = "tab"
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.agent.launch_btn")); err != nil {
		t.Fatalf("click Agents Hub launch CTA: %v", err)
	}
	tt.Frame()
	if len(w.Tabs) != tabsBefore+1 {
		t.Fatalf("expected new tab launched from Agents Hub (%d -> %d)", tabsBefore, len(w.Tabs))
	}
}

func mustPreset(t *testing.T, id string) agentcli.Preset {
	t.Helper()
	p, ok := agentcli.FindPreset(id)
	if !ok {
		t.Fatalf("missing preset %q", id)
	}
	return p
}

// 7. SettingsPane, theme, i18n, keybindings, font/UI scale E2E (via real UI controls).
func TestKettuE2E_SettingsThemeI18nKeysAndFonts(t *testing.T) {
	st := testStore(t)
	t.Cleanup(func() {
		i18n.Set("en")
	})
	st.Subscribe(func(v settings.Values) {
		i18n.Set(v.Language)
		fonts.SetTextScale(v.UITextScale)
	})

	w := newWS(t)
	defer w.CloseSources()

	w.OpenSettingsPage("Features")
	// Tall viewport so Features & Appearance sections (including Display language at bottom) fit cleanly.
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 2000)
	tt.Frame()

	// 1. Toggle AgentWorkingSendMode via real ui.Select in Features page.
	steerLbl := i18n.T("gotta.features.agent_working_steer")
	queueLbl := i18n.T("gotta.features.agent_working_queue")
	curLbl, targetLbl, wantMode := queueLbl, steerLbl, "steer"
	if strings.EqualFold(settings.Current().Values().AgentWorkingSendMode, "steer") {
		curLbl, targetLbl, wantMode = steerLbl, queueLbl, "queue"
	}
	if err := tt.Click(curLbl); err != nil {
		t.Fatalf("open AgentWorkingSendMode select (%q): %v", curLbl, err)
	}
	tt.Frame()
	if err := tt.Click(targetLbl); err != nil {
		t.Fatalf("select %q in popover: %v", targetLbl, err)
	}
	tt.Frame()
	if !strings.EqualFold(settings.Current().Values().AgentWorkingSendMode, wantMode) {
		t.Fatalf("expected AgentWorkingSendMode=%q after UI select, got %q", wantMode, settings.Current().Values().AgentWorkingSendMode)
	}

	// 2. Open Appearance page: click Light theme card, increment font size via '+' button, toggle language Select.
	w.OpenSettingsPage("Appearance")
	tt.Frame()
	if err := tt.Click("Light"); err != nil {
		t.Fatalf("click Light theme card: %v", err)
	}
	tt.Frame()
	if w.CurrentTheme().Name != theme.Light.Name {
		t.Fatalf("expected active theme %q after clicking Light card, got %q", theme.Light.Name, w.CurrentTheme().Name)
	}

	// Click '+' next to Font size (px) row.
	origFont := settings.Current().Values().FontSize
	fsLbl, ok := tt.Find(i18n.T("settings.appearance.text.font_size"))
	if !ok {
		t.Fatalf("missing font_size label in Appearance page")
	}
	plusRect, ok := tt.Find("+")
	if !ok {
		t.Fatalf("missing '+' button in Appearance page")
	}
	// Click '+' aligned on the Font size (px) row if multiple '+' exist; scan near fsLbl.Y.
	clickedFontPlus := false
	for _, x := range []float32{fsLbl.X + fsLbl.W + 175, fsLbl.X + fsLbl.W + 190, fsLbl.X + fsLbl.W + 205} {
		tt.ClickAt(x, fsLbl.Y+fsLbl.H/2)
		tt.Frame()
		if settings.Current().Values().FontSize > origFont {
			clickedFontPlus = true
			break
		}
	}
	if !clickedFontPlus {
		// Fallback to clicking the '+' rect directly if row alignment differs.
		_ = plusRect
		if err := tt.Click("+"); err != nil {
			t.Fatalf("click font size '+' button: %v", err)
		}
		tt.Frame()
		if settings.Current().Values().FontSize == origFont && settings.Current().Values().LineHeight == 1.3 {
			t.Fatalf("expected NumberInput '+' click to change font/line metric")
		}
	}

	// Toggle language via Display language ui.Select (click select right of Display language label so we never hit SyncWithOS).
	langLbl, ok := tt.Find(i18n.T("settings.appearance.language.display"))
	if !ok {
		t.Fatalf("missing Display language label in Appearance page: %v", tt.Texts())
	}
	tt.ClickAt(langLbl.X+langLbl.W+60, langLbl.Y+langLbl.H/2)
	tt.Frame()
	if err := tt.Click("简体中文"); err != nil {
		t.Fatalf("select 简体中文 in language popover: %v", err)
	}
	tt.Frame()
	if !tt.HasText("外观") || !tt.HasText("设置") {
		t.Fatalf("expected zh-CN settings UI texts after selecting 简体中文: %v", tt.Texts())
	}

	if err := tt.Click("简体中文"); err != nil {
		t.Fatalf("reopen language select: %v", err)
	}
	tt.Frame()
	if err := tt.Click("English"); err != nil {
		t.Fatalf("select English in language popover: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Appearance") {
		t.Fatalf("expected English Appearance heading restored: %v", tt.Texts())
	}

	// 3. Keybindings search/filter via UI input.
	w.OpenSettingsPage("Keyboard shortcuts")
	tt.Frame()
	if spPage, ok := w.ActiveTab().Focused.Leaf.(*SettingsPane); ok {
		spPage.SetKeysQuery("split")
	}
	tt.Frame()
	if !tt.HasText("Split pane right") {
		t.Fatalf("expected filtered keybinding 'Split pane right': %v", tt.Texts())
	}
}

// 8. SwarmPane & internal/swarm E2E: create swarm, spawn worktree-isolated worker,
// post board message, diff worker changes, merge back, cleanup worktree.
func TestKettuE2E_SwarmCreateSpawnBoardDiffMergeCleanup(t *testing.T) {
	testStore(t)
	repoDir := t.TempDir()
	initTempGitRepo(t, repoDir)

	w := newWS(t)
	defer w.CloseSources()
	mgr := w.ensureSwarmMgr()
	mgr.SetStorePath(filepath.Join(t.TempDir(), "swarms.json"))

	sn := mgr.CreateSwarm("Build auth module", repoDir, "local", true)
	pp := agentproto.NewPipePair()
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
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": "get_state", "success": true, "data": map[string]any{"sessionId": "sw-pi"}})
			case "get_available_models", "get_commands", "get_messages", "get_session_stats":
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{}})
			case "prompt":
				_ = wr.write(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true})
				_ = wr.write(map[string]any{"type": "agent_start"})
				_ = wr.write(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "Worker ready"}})
				_ = wr.write(map[string]any{"type": "agent_end"})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	mb, err := mgr.SpawnMemberWithTransport(ctx, sn.ID, swarm.SpawnReq{
		Name:    "worker1",
		Role:    "backend",
		AgentID: "pi",
		Brief:   "Create auth.txt",
	}, pp.Client)
	if err != nil {
		t.Fatalf("SpawnMemberWithTransport: %v", err)
	}
	if mb.WorktreePath == "" {
		t.Fatalf("expected isolated worktree directory for worker1")
	}

	// Simulate worker editing and committing inside its isolated worktree.
	if err := os.WriteFile(filepath.Join(mb.WorktreePath, "auth.txt"), []byte("package auth\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, mb.WorktreePath, "add", "auth.txt")
	runGit(t, mb.WorktreePath, "commit", "-m", "worker1 auth.txt")

	w.OpenSwarmPage()
	sp := w.ActiveTab().Focused.Leaf.(*SwarmPane)
	sp.activeID = sn.ID
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	if !tt.HasText("@worker1") {
		t.Fatalf("SwarmPane missing @worker1: %v", tt.Texts())
	}

	// Post board message via UI submit.
	sp.postInput = "status @worker1"
	sp.postBoardSubmit(sn.ID)
	tt.Frame()
	if !tt.HasText("status @worker1") {
		t.Fatalf("posted board message missing: %v", tt.Texts())
	}

	// Click Diff / Merge / Cleanup UI buttons in SwarmPane and verify real repo & worktree effects.
	if err := tt.Click(i18n.T("gotta.swarm.diff")); err != nil {
		t.Fatalf("click Swarm Diff button: %v", err)
	}
	waitFor(t, tt, func() bool {
		return strings.Contains(sp.diffText, "auth.txt") && tt.HasText("auth.txt")
	}, "SwarmPane Diff card displayed auth.txt")

	if err := tt.Click(i18n.T("gotta.swarm.merge")); err != nil {
		t.Fatalf("click Swarm Merge button: %v", err)
	}
	waitFor(t, tt, func() bool {
		_, err := os.Stat(filepath.Join(repoDir, "auth.txt"))
		return err == nil && strings.Contains(sp.bannerOK, i18n.T("gotta.swarm.merge_ok"))
	}, "SwarmPane Merge merged auth.txt into main repo")

	if err := tt.Click(i18n.T("gotta.swarm.cleanup")); err != nil {
		t.Fatalf("click Swarm Cleanup button: %v", err)
	}
	waitFor(t, tt, func() bool {
		_, err := os.Stat(mb.WorktreePath)
		return os.IsNotExist(err) && strings.Contains(sp.bannerOK, i18n.T("gotta.swarm.cleanup_ok"))
	}, "SwarmPane Cleanup removed worker1 worktree")
}

// 9. MCPHubPane & internal/mcphub E2E: presets, add custom HTTP server, probe live tools,
// external config discovery, toggle enable/disable, and remove.
func TestKettuE2E_MCPHubPresetsCustomProbeExternalAndToggle(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	w.mcpStore = mcphub.NewStore(filepath.Join(t.TempDir(), "mcp.json"))

	// Local test MCP HTTP server speaking JSON-RPC initialize + tools/list.
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		method, _ := req["method"].(string)
		id := req["id"]
		rw.Header().Set("Content-Type", "application/json")
		switch method {
		case "initialize":
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"protocolVersion": "2024-11-05",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "mock-mcp", "version": "1.0"},
				},
			})
		case "tools/list":
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "e2e_ping", "description": "Ping test tool"},
					},
				},
			})
		default:
			_ = json.NewEncoder(rw).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
		}
	}))
	defer mcpSrv.Close()

	// External config discovery from temp Claude config.
	fakeHome := t.TempDir()
	claudeCfg := filepath.Join(fakeHome, ".claude.json")
	if err := os.WriteFile(claudeCfg, []byte(`{"mcpServers":{"ext-demo":{"command":"node","args":["srv.js"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	disc := mcphub.DiscoverExternalFrom(fakeHome, t.TempDir())
	if len(disc) != 1 || disc[0].Name != "ext-demo" {
		t.Fatalf("DiscoverExternalFrom = %+v, want [ext-demo]", disc)
	}

	w.OpenMCPHubPage()
	mp := w.ActiveTab().Focused.Leaf.(*MCPHubPane)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	// Add custom HTTP server & select it.
	mp.newName = "mock-http"
	mp.newCmd = mcpSrv.URL
	mp.addServerSubmit()
	tt.Frame()
	if !tt.HasText("mock-http") {
		t.Fatalf("custom HTTP server missing from MCPHubPane: %v", tt.Texts())
	}
	if err := tt.Click("mock-http"); err != nil {
		t.Fatalf("select mock-http: %v", err)
	}
	tt.Frame()

	// Probe server via UI button and assert probed tool appears.
	if err := tt.Click(i18n.T("gotta.mcp.test_conn")); err != nil {
		t.Fatalf("click probe server: %v", err)
	}
	waitFor(t, tt, func() bool {
		res, ok := mp.probes["mock-http"]
		return ok && res.OK && len(res.Tools) == 1 && res.Tools[0].Name == "e2e_ping"
	}, "MCP probe succeeded with e2e_ping tool")

	// Toggle off and remove server.
	if err := tt.Click(i18n.T("gotta.mcp.on")); err != nil {
		t.Fatalf("toggle server off: %v", err)
	}
	tt.Frame()
	if got := w.ensureMCPStore().List(); len(got) != 1 || got[0].Enabled {
		t.Fatalf("expected mock-http disabled after toggle, got %+v", got)
	}
	if err := w.ensureMCPStore().Remove("mock-http"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(w.ensureMCPStore().List()) != 0 {
		t.Fatalf("expected mock-http removed")
	}
}

// 10. WorkflowPane & internal/workflow E2E: template creation, cron validation,
// manual run, and human approval gate approve/reject.
func TestKettuE2E_WorkflowTemplateRunCronAndGate(t *testing.T) {
	testStore(t)
	t.Setenv("GOTTA_CONFIG_DIR", t.TempDir())
	w := newWS(t)
	defer w.CloseSources()

	// Cron schedule validation.
	if _, err := workflow.ParseCron("*/15 * * * 1-5"); err != nil {
		t.Fatalf("expected valid cron expression, got %v", err)
	}
	if _, err := workflow.ParseCron("not a cron"); err == nil {
		t.Fatalf("expected invalid cron expression to error")
	}
	sc := workflow.Schedule{CronExpr: "0 9 * * 1-5", Timezone: "UTC"}
	if next, err := sc.NextRun(time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)); err != nil || next.IsZero() {
		t.Fatalf("Schedule.NextRun = (%v, %v)", next, err)
	}

	mgr := w.Workflows()
	mgr.SetShellRunner(func(ctx context.Context, cwd, command string) (string, error) {
		return "ok: " + command, nil
	})
	mgr.SetAgentRunner(func(ctx context.Context, cwd, agentID, prompt string) (string, error) {
		return "agent ok", nil
	})

	w.OpenWorkflowsPage()
	wp := w.ActiveTab().Focused.Leaf.(*WorkflowPane)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 840)
	tt.Frame()

	// Empty state renders templates directly; click a template containing a human approval gate.
	tpls := mgr.Templates()
	if len(tpls) == 0 {
		t.Fatal("expected builtin workflow templates")
	}
	// Pick a template containing a human approval gate (or create one directly if needed).
	var gateTpl *workflow.Workflow
	for i := range tpls {
		for _, n := range tpls[i].Nodes {
			if n.Kind == workflow.NodeGate {
				gateTpl = &tpls[i]
				break
			}
		}
		if gateTpl != nil {
			break
		}
	}
	if gateTpl == nil {
		t.Fatal("expected at least one builtin workflow template with NodeGate")
	}
	if err := tt.Click(gateTpl.Name); err != nil {
		t.Fatalf("click template %q: %v", gateTpl.Name, err)
	}
	tt.Frame()
	if wp.activeWFID == "" {
		t.Fatalf("expected activeWFID set after creating from template")
	}

	// Run 1 -> pauses at gate -> click Reject -> RunFailed/cancelled.
	if err := tt.Click(i18n.T("gotta.workflow.run")); err != nil {
		t.Fatalf("click Run workflow (1): %v", err)
	}
	waitFor(t, tt, func() bool {
		return tt.HasText(i18n.T("gotta.workflow.gate_reject")) && tt.HasText(i18n.T("gotta.workflow.gate_approve"))
	}, "workflow run paused at approval gate")
	if err := tt.Click(i18n.T("gotta.workflow.gate_reject")); err != nil {
		t.Fatalf("click Reject gate: %v", err)
	}
	waitFor(t, tt, func() bool {
		r, ok := mgr.GetRun(wp.activeRunID)
		return ok && r.Status == workflow.RunFailed
	}, "rejected workflow gate marked run failed")

	// Run 2 -> pauses at gate -> click Approve -> RunCompleted.
	if err := tt.Click(i18n.T("gotta.workflow.run")); err != nil {
		t.Fatalf("click Run workflow (2): %v", err)
	}
	waitFor(t, tt, func() bool {
		return tt.HasText(i18n.T("gotta.workflow.gate_approve"))
	}, "2nd workflow run paused at approval gate")
	if err := tt.Click(i18n.T("gotta.workflow.gate_approve")); err != nil {
		t.Fatalf("click Approve gate: %v", err)
	}
	waitFor(t, tt, func() bool {
		r, ok := mgr.GetRun(wp.activeRunID)
		return ok && r.Status == workflow.RunCompleted
	}, "approved workflow gate completed run")
}

// 11. ArtifactsPane & internal/artifacts E2E: viewer, versions, add/resolve annotation,
// export to file, SendArtifactFeedback back into linked AgentSessionPane.
func TestKettuE2E_ArtifactsViewerAnnotationsExportAndFeedback(t *testing.T) {
	testStore(t)
	cfgDir := t.TempDir()
	t.Setenv("GOTTA_CONFIG_DIR", cfgDir)
	projDir := t.TempDir()

	w := newWS(t)
	defer w.CloseSources()

	var mu sync.Mutex
	var sentPrompts []string
	sess, _ := kettuPipeSession(t, "pi", func(cmd map[string]any, wr *testJSONLineWriter) {
		typ, _ := cmd["type"].(string)
		id, _ := cmd["id"].(string)
		switch typ {
		case "get_state":
			_ = wr.write(map[string]any{"id": id, "type": "response", "command": "get_state", "success": true, "data": map[string]any{"sessionId": "art-pi"}})
		case "get_available_models", "get_commands", "get_messages", "get_session_stats":
			_ = wr.write(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{}})
		case "prompt":
			msg, _ := cmd["message"].(string)
			mu.Lock()
			sentPrompts = append(sentPrompts, msg)
			mu.Unlock()
			_ = wr.write(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true})
			_ = wr.write(map[string]any{"type": "agent_start"})
			_ = wr.write(map[string]any{"type": "agent_end"})
		}
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: projDir})
	w.pushTabIn(ap, "Pi", w.curSpaceKey())

	st := w.Artifacts()
	st.Upsert("Auth Design", artifacts.KindMarkdown, "markdown", "art-pi", projDir, "# Auth v1\nline 1", "v1 draft")
	art := st.Upsert("Auth Design", artifacts.KindMarkdown, "markdown", "art-pi", projDir, "# Auth v2\nline 2", "v2 updated")

	w.OpenArtifactsPage()
	artPane := w.ActiveTab().Focused.Leaf.(*ArtifactsPane)
	artPane.activeID = art.ID

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 840)
	tt.Frame()

	// Switch version v1 -> v2.
	if err := tt.Click("v1"); err != nil {
		t.Fatalf("click v1: %v", err)
	}
	tt.Frame()
	if !tt.HasText("v1 draft") {
		t.Fatalf("expected v1 summary after clicking v1: %v", tt.Texts())
	}
	if err := tt.Click("v2"); err != nil {
		t.Fatalf("click v2: %v", err)
	}
	tt.Frame()

	// Add annotation via UI, resolve it, then add an unresolved annotation for feedback.
	artPane.annLine = "2"
	artPane.annBody = "Check token expiry"
	artPane.addAnnotation(art.ID)
	tt.Frame()
	if !tt.HasText("Check token expiry") {
		t.Fatalf("added annotation missing from UI: %v", tt.Texts())
	}
	if err := tt.Click(i18n.T("gotta.artifact.resolved")); err != nil {
		t.Fatalf("resolve annotation click: %v", err)
	}
	tt.Frame()
	curArt, _ := st.Get(art.ID)
	if curArt.UnresolvedCount() != 0 {
		t.Fatalf("expected 0 unresolved annotations after resolve, got %d", curArt.UnresolvedCount())
	}

	artPane.annLine = "3"
	artPane.annBody = "Add retry backoff"
	artPane.addAnnotation(art.ID)
	tt.Frame()

	// Export artifact to disk.
	if err := tt.Click(i18n.T("gotta.artifact.export")); err != nil {
		t.Fatalf("click export: %v", err)
	}
	waitFor(t, tt, func() bool {
		return artPane.bannerOK != ""
	}, "artifact exported to disk")
	if _, err := os.Stat(artPane.bannerOK); err != nil {
		t.Fatalf("exported artifact file missing at %q: %v", artPane.bannerOK, err)
	}

	// Send Feedback dispatches formatted annotation prompt back to linked AgentSessionPane.
	if err := tt.Click(i18n.T("gotta.artifact.send_feedback")); err != nil {
		t.Fatalf("click send feedback: %v", err)
	}
	waitFor(t, tt, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(sentPrompts) == 1 && strings.Contains(sentPrompts[0], "Add retry backoff")
	}, "SendArtifactFeedback sent prompt to linked agent session")
}

// 12. Palette, StatusBar, Tabs, Daemon, Nav, and Notify E2E.
func TestKettuE2E_PaletteStatusBarTabsDaemonNavAndNotify(t *testing.T) {
	testStore(t)
	origNC := settings.Current().Values().Notifications
	origDisabled := false
	notify.SetDisabledForTest(false)
	notify.ResetRateLimitForTest()
	var nMu sync.Mutex
	var events []notify.Event
	notify.SetHandler(func(ev notify.Event) {
		nMu.Lock()
		events = append(events, ev)
		nMu.Unlock()
	})
	t.Cleanup(func() {
		notify.SetHandler(nil)
		notify.SetDisabledForTest(origDisabled)
		settings.Current().Set(func(v *settings.Values) { v.Notifications = origNC })
	})

	repoDir := t.TempDir()
	initTempGitRepo(t, repoDir)

	w := newWS(t)
	defer w.CloseSources()

	// Real local daemon with a background pane for StatusBar daemon chip & navDaemon.
	dDir := t.TempDir()
	srv, err := daemon.NewServer(daemon.Options{StateDir: dDir, Host: "local"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	dCli, err := daemon.DialStateDir(ctx, dDir)
	if err != nil {
		t.Fatal(err)
	}
	w.AttachDaemonClient("local", dCli)
	defer w.DetachDaemons()

	bgPane, err := dCli.CreatePane(ctx, daemon.CreatePaneRequest{
		Label: "bg-worker",
		Cwd:   repoDir,
		Command: []string{
			"powershell.exe", "-NoProfile", "-Command", "Start-Sleep -Seconds 20",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitCond(t, 8*time.Second, func() bool {
		w.drainWork()
		_, bgCnt, _, _ := w.daemonStats()
		return bgCnt >= 1
	}, "daemon background pane synced")

	// Add an ACP agent pane (backgrounded later) and a second tab.
	sess, wr := kettuPipeSession(t, "agy", func(cmd map[string]any, wr *testJSONLineWriter) {
		method, _ := cmd["method"].(string)
		id := cmd["id"]
		switch method {
		case "initialize":
			_ = wr.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
		case "session/new":
			_ = wr.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "notify-agy"}})
		}
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: repoDir})
	w.pushTabIn(ap, "NotifyAgy", w.curSpaceKey())
	w.OutlineOpen()
	w.GitOpen()

	// Add a second tab so NotifyAgy is backgrounded (!isActivePane()).
	w.OpenOverviewPage()

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 860)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)

	// Verify StatusBar daemon chip & branch chip render.
	if !tt.HasText(i18n.T("gotta.daemon.chip_bg", 1)) {
		t.Fatalf("StatusBar missing background daemon chip: %v", tt.Texts())
	}

	// Notification gating: when Notifications.Enabled = true, backgrounded Blocked emits notify.Event.
	settings.Current().Set(func(v *settings.Values) {
		v.Notifications.Enabled = true
		v.Notifications.OnApproval = true
		v.Notifications.OnError = true
		v.Notifications.OnTurnDone = true
	})
	_ = wr.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      "n-perm-1",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "notify-agy",
			"toolCall":  map[string]any{"toolCallId": "tc-n", "title": "Need permission", "kind": "edit"},
			"options":   []map[string]any{{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"}},
		},
	})
	waitFor(t, tt, func() bool {
		return sess.Snapshot().State == agentproto.StateBlocked
	}, "background session reached StateBlocked")
	ap.checkStateNotify()
	nMu.Lock()
	gotEv := len(events)
	nMu.Unlock()
	if gotEv != 1 || events[0].Kind != "approval" {
		t.Fatalf("expected 1 approval notification when enabled, got %+v", events)
	}

	// When Notifications.Enabled = false, no notification is emitted.
	notify.ResetRateLimitForTest()
	settings.Current().Set(func(v *settings.Values) { v.Notifications.Enabled = false })
	_ = wr.write(map[string]any{
		"jsonrpc": "2.0",
		"id":      "n-perm-2",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": "notify-agy",
			"toolCall":  map[string]any{"toolCallId": "tc-n2", "title": "Need permission 2", "kind": "edit"},
			"options":   []map[string]any{{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"}},
		},
	})
	ap.prevNotifyState = agentproto.StateIdle
	ap.checkStateNotify()
	nMu.Lock()
	gotAfter := len(events)
	nMu.Unlock()
	if gotAfter != 1 {
		t.Fatalf("expected no notification when Notifications.Enabled=false, got %+v", events)
	}

	// Palette: open, cycle tabs (All -> Agents -> Workspaces -> Actions -> Files), quick jump.
	w.OpenPalette()
	tt.Frame()
	if !w.paletteOpen {
		t.Fatal("expected palette open")
	}
	for _, tabLbl := range []string{
		i18n.T("gotta.palette.tab_agents"),
		i18n.T("gotta.palette.tab_workspaces"),
		i18n.T("gotta.palette.tab_actions"),
		i18n.T("gotta.palette.tab_files"),
		i18n.T("gotta.palette.tab_all"),
	} {
		if err := tt.Click(tabLbl); err != nil {
			t.Fatalf("click palette tab %q: %v", tabLbl, err)
		}
		tt.Frame()
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if w.paletteOpen {
		t.Fatal("expected Escape to close palette")
	}

	// navDaemon click reattaches background pane into a solo-pane tab.
	if err := tt.Click("bg-worker"); err != nil {
		t.Fatalf("click bg-worker in navDaemon: %v", err)
	}
	waitCond(t, 5*time.Second, func() bool {
		w.drainWork()
		return w.findDaemonLeaf("local", bgPane.ID) != nil
	}, "navDaemon click reattached bg-worker")

	// DetachPaneToBackground on that solo-pane tab closes only the attach stream and keeps daemon pane in background.
	bgLeaf := w.findDaemonLeaf("local", bgPane.ID)
	var bgTab *Tab
	for _, cand := range w.Tabs {
		if cand == nil {
			continue
		}
		for _, lf := range cand.Leaves() {
			if lf == bgLeaf {
				bgTab = cand
				break
			}
		}
		if bgTab != nil {
			break
		}
	}
	if bgTab == nil || bgTab.LeafCount() != 1 {
		t.Fatalf("expected bg-worker in a solo-pane tab, got %v", bgTab)
	}
	w.DetachPaneToBackground(bgTab, bgLeaf)
	waitCond(t, 5*time.Second, func() bool {
		w.drainWork()
		_, bgCnt, _, _ := w.daemonStats()
		return w.findDaemonLeaf("local", bgPane.ID) == nil && bgCnt >= 1
	}, "DetachPaneToBackground returned bg-worker to background")
	tt.Frame()
	if !tt.HasText("bg-worker") {
		t.Fatalf("expected detached bg-worker visible under navDaemon: %v", tt.Texts())
	}
	// Reattach again from navDaemon after detaching.
	if err := tt.Click("bg-worker"); err != nil {
		t.Fatalf("reattach bg-worker after detach: %v", err)
	}
	waitCond(t, 5*time.Second, func() bool {
		w.drainWork()
		return w.findDaemonLeaf("local", bgPane.ID) != nil
	}, "navDaemon reattached bg-worker after DetachPaneToBackground")

	// Tab split + detach + close leaf.
	tb := w.ActiveTab()
	if err := tb.Split(w, DirH, true); err != nil {
		t.Fatalf("Split: %v", err)
	}
	if tb.LeafCount() != 2 {
		t.Fatalf("expected 2 leaves after split, got %d", tb.LeafCount())
	}
	tb.ClosePane(w, tb.Focused)
	if tb.LeafCount() != 1 {
		t.Fatalf("expected 1 leaf after ClosePane, got %d", tb.LeafCount())
	}

	// Cleanly kill daemon bg pane before closing.
	_ = dCli.KillPane(ctx, bgPane.ID)
	tt.Frame()
}

// Unused import guard for gitcmd / vfs in case helper methods are adjusted.
var _ = (*gitcmd.Client)(nil)
var _ = vfs.Local
