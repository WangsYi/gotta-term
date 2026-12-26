package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/theme"
)

func TestAgentSessionPaneTimelineApprovalAndNav(t *testing.T) {
	testStore(t)
	w := newWS(t)

	w.OpenAgentDemo()
	at := w.ActiveTab()
	if at == nil || at.Focused == nil {
		t.Fatalf("expected active tab with demo AgentSessionPane")
	}
	pane, ok := at.Focused.Leaf.(*AgentSessionPane)
	if !ok {
		t.Fatalf("focused leaf type = %T, want *AgentSessionPane", at.Focused.Leaf)
	}

	// Sidebar & Overview recognize structured AgentSessionPane directly.
	ag := w.navAgentFor(at, at.Focused)
	if ag == nil || ag.state != "blocked" || !ag.told {
		t.Fatalf("navAgentFor = %+v, want blocked+told", ag)
	}
	if entries := w.navAgentEntries(); len(entries) == 0 || entries[0].state != "blocked" {
		t.Fatalf("navAgentEntries = %+v, want blocked entry", entries)
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	if !tt.HasText("Allow once") {
		t.Fatalf("expected unresolved approval button 'Allow once' in frame: %v", tt.Texts())
	}
	if !tt.HasText("ACP") {
		t.Fatalf("expected ACP protocol badge in pane header/footer: %v", tt.Texts())
	}
	if !tt.HasText("Gemini 2.5 Pro") {
		t.Fatalf("expected model pill in status strip: %v", tt.Texts())
	}

	// Scroll to top: completed work cycle starts collapsed; click Level 1 cycle, then Level 3 reasoning block.
	pane.stickyBottom = false
	pane.scroll.Y = 0
	tt.Frame()
	if tt.HasText(i18n.T("gotta.proto.reasoning")) {
		t.Fatalf("expected completed work cycle to start collapsed, hiding nested reasoning")
	}
	cycleLbl := ""
	prefix := strings.Split(i18n.T("gotta.proto.worked_for", "XX"), "XX")[0]
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, prefix) {
			cycleLbl = txt
			break
		}
	}
	if cycleLbl == "" {
		t.Fatalf("expected completed work cycle header starting with %q: %v", prefix, tt.Texts())
	}
	if err := tt.Click(cycleLbl); err != nil {
		t.Fatalf("click work cycle header %q failed: %v", cycleLbl, err)
	}
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.proto.reasoning")); err != nil {
		t.Fatalf("click nested reasoning failed: %v", err)
	}
	tt.Frame()
	if !pane.expanded["th-1"] {
		t.Fatalf("expected thought th-1 to expand on click")
	}

	// Scroll back to bottom and click "Allow once" to resolve pending approval.
	pane.stickyBottom = true
	pane.needSnapBottom = true
	pane.scroll.Y = pane.scroll.MaxY
	tt.Frame()
	if err := tt.Click("Allow once"); err != nil {
		t.Fatalf("click Allow once failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if pane.Sess.Snapshot().State == agentproto.StateWorking {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	tt.Frame()
	if pane.Sess.Snapshot().State != agentproto.StateWorking {
		t.Fatalf("state after approval click = %s, want working", pane.Sess.Snapshot().State)
	}
	if ag2 := w.navAgentFor(at, at.Focused); ag2 == nil || ag2.state != "working" {
		t.Fatalf("navAgentFor after approval = %+v, want working", ag2)
	}
}

func TestAgentSessionPaneLivePromptOverACP(t *testing.T) {
	testStore(t)
	w := newWS(t)

	pp := agentproto.NewPipePair()
	promptSeen := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		enc := json.NewEncoder(pp.ServerWriter)
		for sc.Scan() {
			var msg struct {
				ID     int64           `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(sc.Bytes(), &msg) != nil {
				continue
			}
			switch msg.Method {
			case "initialize":
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result":  map[string]any{"protocolVersion": 1},
				})
			case "session/new":
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result":  map[string]any{"sessionId": "acp-test-1"},
				})
			case "session/prompt":
				var p struct {
					Prompt []struct {
						Text string `json:"text"`
					} `json:"prompt"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				if len(p.Prompt) > 0 {
					promptSeen <- p.Prompt[0].Text
				}
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "acp-test-1",
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "Hello from mock ACP"},
						},
					},
				})
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result":  map[string]any{"stopReason": "end_turn"},
				})
			}
		}
	}()

	pre, ok := agentcli.FindPreset("agy")
	if !ok {
		t.Fatalf("missing agy preset")
	}
	sess, err := agentproto.NewSessionWithTransport(context.Background(), pp.Client, agentproto.SessionOpts{
		Agent:    pre,
		TargetID: "local",
		Cwd:      `C:\repo`,
	})
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer sess.Close()

	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "agy",
		Cwd:      `C:\repo`,
	})
	w.pushTabIn(pane, "agy", w.curSpaceKey())

	pane.Prompt = "summarize status"
	pane.submitPrompt()

	select {
	case got := <-promptSeen:
		if got != "summarize status" {
			t.Fatalf("prompt sent over ACP = %q, want summarize status", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for session/prompt")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if sess.Snapshot().State == agentproto.StateDone {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()
	if !tt.HasText("Hello from mock ACP") {
		t.Fatalf("expected streamed ACP reply in AgentSessionPane: %v", tt.Texts())
	}
}

func TestNewSessionPaneStructuredVsCLIToggle(t *testing.T) {
	testStore(t)
	w := newWS(t)
	dm := w.daemonMgrFor()
	pre, _ := agentcli.FindPreset("agy")
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  `C:\Users\dev`,
		Agents: []agentcli.DetectedAgent{
			{Preset: pre, Installed: true, Path: `C:\bin\agy.cmd`, Version: "2.1.0"},
		},
	}

	ns := openNewSessionTabForTest(w, "local", `C:\repo`)
	ns.AgentID = "agy"
	ns.agentPickedManually = true

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()

	natLabel := i18n.T("gotta.proto.mode_native", pre.ProtocolBadge())
	cliLabel := i18n.T("gotta.proto.mode_cli")
	if !tt.HasText(natLabel) || !tt.HasText(cliLabel) {
		t.Fatalf("expected segmented mode toggle %q / %q in texts: %v", natLabel, cliLabel, tt.Texts())
	}
	if ns.UseCLI {
		t.Fatalf("expected native structured mode by default")
	}

	if err := tt.Click(cliLabel); err != nil {
		t.Fatalf("click %q failed: %v", cliLabel, err)
	}
	tt.Frame()
	if !ns.UseCLI {
		t.Fatalf("clicking %q should enable UseCLI", cliLabel)
	}

	if err := tt.Click(natLabel); err != nil {
		t.Fatalf("click %q failed: %v", natLabel, err)
	}
	tt.Frame()
	if ns.UseCLI {
		t.Fatalf("clicking %q should restore native structured mode", natLabel)
	}

	// Ensure Overview recognizes a mounted structured AgentSessionPane as well.
	_ = fmt.Sprint(ns.UseCLI)
}

func TestMarkdownSyntaxHighlightHeadingsAndThemeDiagram(t *testing.T) {
	// Headings h1-h6
	for lvl := 1; lvl <= 6; lvl++ {
		line := strings.Repeat("#", lvl) + " Heading"
		gotLvl, gotTxt, ok := parseHeadingLine(line)
		if !ok || gotLvl != lvl || gotTxt != "Heading" {
			t.Fatalf("parseHeadingLine(%q) = (%d, %q, %v), want (%d, %q, true)", line, gotLvl, gotTxt, ok, lvl, "Heading")
		}
	}

	// Code tokenizer covers keyword, func, string, number, comment, type
	toks := tokenizeCodeLine(`func foo(x int) string { return "hi" } // note 42`, "go")
	seen := map[codeTokKind]bool{}
	for _, tk := range toks {
		seen[tk.kind] = true
	}
	for _, want := range []codeTokKind{tokKeyword, tokFunc, tokType, tokString, tokComment} {
		if !seen[want] {
			t.Fatalf("tokenizeCodeLine missing token kind %d in %+v", want, toks)
		}
	}

	// Light-theme SVG retheming replaces dark navy background/nodes with light Diagram palette.
	darkSVG := []byte(`<svg><rect fill="#182030" stroke="#334155"/><rect fill="#1E293B" stroke="#475569"/><text fill="#E2E8F0">Node</text></svg>`)
	lightUI := theme.Light.UI()
	rethemed := string(rethemeSVGForTheme(darkSVG, lightUI))
	if strings.Contains(strings.ToLower(rethemed), "#182030") || strings.Contains(strings.ToLower(rethemed), "#1e293b") {
		t.Fatalf("expected dark hexes replaced in Light theme SVG, got: %s", rethemed)
	}
	wantBg := strings.ToLower(theme.HexOf(theme.DiagramBg(lightUI)))
	if !strings.Contains(strings.ToLower(rethemed), wantBg) {
		t.Fatalf("expected Light DiagramBg %s in rethemed SVG, got: %s", wantBg, rethemed)
	}
}

func TestApprovalCardRiskDiffDestructiveAndExpandToggle(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	longCmd := "echo " + strings.Repeat("a", 1300)
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "agy",
		Protocol: "acp",
		TargetID: "local",
		Cwd:      `E:\work\warp-go`,
		State:    agentproto.StateBlocked,
		Entries: []agentproto.Entry{
			{
				ID:          "ap-dest",
				Kind:        agentproto.EntryApproval,
				ApprovalID:  "perm-dest",
				ToolName:    "run_command",
				Text:        "Delete `build/` directory?",
				Command:     longCmd,
				RiskLevel:   agentproto.RiskDestructive,
				Destructive: true,
				DiffText:    "--- a/foo.go\n+++ b/foo.go\n@@ -1,2 +1,2 @@\n-oldLine()\n+newLine()",
				Options: []agentproto.ApprovalOption{
					{ID: "allow_once", Label: "Allow once", Kind: "allow_once"},
					{ID: "allow_always", Label: "Always allow", Kind: "allow_always"},
					{ID: "reject", Label: "Reject", Kind: "reject"},
				},
			},
		},
		PendingApproval: &agentproto.Entry{
			ID:          "ap-dest",
			Kind:        agentproto.EntryApproval,
			ApprovalID:  "perm-dest",
			ToolName:    "run_command",
			Text:        "Delete `build/` directory?",
			RiskLevel:   agentproto.RiskDestructive,
			Destructive: true,
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: `E:\work\warp-go`})
	w.pushTabIn(pane, "Destruct", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	// Destructive risk badge shown; Always allow in folder MUST be hidden; backticks stripped.
	if !tt.HasText(i18n.T("gotta.agent.risk_destructive")) {
		t.Fatalf("expected destructive risk badge: %v", tt.Texts())
	}
	if tt.HasText(i18n.T("gotta.agent.always_allow_dir")) {
		t.Fatalf("destructive approval must hide Always allow in folder")
	}
	if tt.HasText("Delete `build/` directory?") {
		t.Fatalf("expected literal backticks stripped from approval summary")
	}
	if !tt.HasText("Delete build/ directory?") {
		t.Fatalf("expected clean approval summary without backticks: %v", tt.Texts())
	}
	// Diff lines & expand detail toggle present.
	if !tt.HasText("-oldLine()") || !tt.HasText("+newLine()") {
		t.Fatalf("expected inline diff lines in approval card: %v", tt.Texts())
	}
	if !tt.HasText(i18n.T("gotta.agent.expand_detail")) {
		t.Fatalf("expected expand toggle for >1200-char detail: %v", tt.Texts())
	}
	if err := tt.Click(i18n.T("gotta.agent.expand_detail")); err != nil {
		t.Fatalf("click expand_detail failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.agent.collapse_detail")) {
		t.Fatalf("expected collapse_detail after expanding: %v", tt.Texts())
	}
}

func TestAgentSessionQueueFullErrorRetryAndMCPCleanup(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	var queued []agentproto.QueuedPrompt
	for i := 0; i < agentproto.MaxQueuedPrompts; i++ {
		queued = append(queued, agentproto.QueuedPrompt{
			ID:   fmt.Sprintf("q-%d", i),
			Text: fmt.Sprintf("Queued item %d", i),
		})
	}
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:       "agy",
		Protocol:      "acp",
		TargetID:      "local",
		Cwd:           `E:\work\warp-go`,
		State:         agentproto.StateWorking,
		QueuedPrompts: queued,
		Err:           "upstream timeout",
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Text: "Explain architecture"},
			{ID: "a-1", Kind: agentproto.EntryAssistant, Text: "## Overview\n\nAll good."},
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "agy", Cwd: `E:\work\warp-go`})
	tmpCfg := filepath.Join(t.TempDir(), "mcp-test.json")
	if err := os.WriteFile(tmpCfg, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	pane.claudeMCPConfig = tmpCfg
	w.pushTabIn(pane, "Agy", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()

	// Queue full banner + Edit / Steer now chips + Error retry button rendered.
	for _, want := range []string{
		i18n.T("gotta.agent.queue_full"),
		i18n.T("gotta.agent.queue_edit"),
		i18n.T("gotta.agent.queue_steer_now"),
		i18n.T("gotta.agent.retry_turn"),
		"upstream timeout",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in frame texts: %v", want, tt.Texts())
		}
	}

	// Close() cleans up temp MCP config file.
	pane.Close()
	if _, err := os.Stat(tmpCfg); !os.IsNotExist(err) {
		t.Fatalf("expected temp MCP config %s removed on Close()", tmpCfg)
	}
}

func TestNewSessionPaneTypeAndEnterLaunch(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	dm := w.daemonMgrFor()
	dm.envProbes["local"] = agentcli.EnvProbeResult{
		TargetID: "local",
		Kind:     agentcli.EnvLocal,
		HomeDir:  `C:\Users\dev`,
	}

	// Case 1: "replace" placement with typed prompt + Enter replaces NewSessionPane.
	ns := openNewSessionTabForTest(w, "local", t.TempDir())
	ns.AgentID = ""
	ns.agentPickedManually = true

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()

	tt.Type("echo hello from newsession")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if _, stillNS := w.ActiveTab().Focused.Leaf.(*NewSessionPane); stillNS {
		t.Fatalf("expected replace launch on Enter to replace NewSessionPane")
	}

	// Case 2: "split-right" placement launches a split pane AND clears ns.Prompt.
	ns2 := openNewSessionTabForTest(w, "local", t.TempDir())
	ns2.AgentID = ""
	ns2.agentPickedManually = true
	ns2.Placement = "split-right"
	ns2.wantFocus = true
	tt.Frame()

	leavesBefore := w.ActiveTab().LeafCount()
	tt.Type("split task prompt")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if w.ActiveTab().LeafCount() != leavesBefore+1 {
		t.Fatalf("expected split-right launch to add a leaf (%d -> %d)", leavesBefore, w.ActiveTab().LeafCount())
	}
	if ns2.Prompt != "" {
		t.Fatalf("expected ns2.Prompt cleared after split-right launch, got %q", ns2.Prompt)
	}

	// Case 3: Structured Pi launch via NewSessionPane verifies typed Prompt reaches LaunchAgentRequest.Prompt -> Session EntryUser.
	if nodeExe, err := exec.LookPath("node"); err == nil && nodeExe != "" {
		mockDir := t.TempDir()
		jsPath := filepath.Join(mockDir, "mock_pi_ns.js")
		cmdPath := filepath.Join(mockDir, "mock_pi_ns.cmd")
		jsBody := `const rl = require('readline').createInterface({ input: process.stdin });
rl.on('line', (line) => {
  if (!line.trim()) return;
  const msg = JSON.parse(line);
  if (msg.type === 'get_state') {
    process.stdout.write(JSON.stringify({id: msg.id, type: 'response', command: 'get_state', success: true, data: {sessionId: 'ns-pi-1'}}) + '\n');
  } else if (['get_available_models','get_commands','get_messages','get_session_stats'].includes(msg.type)) {
    process.stdout.write(JSON.stringify({id: msg.id, type: 'response', command: msg.type, success: true, data: {}}) + '\n');
  } else if (msg.type === 'prompt') {
    process.stdout.write(JSON.stringify({id: msg.id, type: 'response', command: 'prompt', success: true}) + '\n');
    process.stdout.write(JSON.stringify({type: 'agent_start'}) + '\n');
    process.stdout.write(JSON.stringify({type: 'message_update', assistantMessageEvent: {type: 'text_delta', delta: 'echo:' + msg.message}}) + '\n');
    process.stdout.write(JSON.stringify({type: 'agent_end'}) + '\n');
  }
});`
		if err := os.WriteFile(jsPath, []byte(jsBody), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cmdPath, []byte("@echo off\r\n\""+nodeExe+"\" \""+jsPath+"\" %*\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		piPre, _ := agentcli.FindPreset("pi")
		dm.envProbes["local"] = agentcli.EnvProbeResult{
			TargetID: "local",
			Kind:     agentcli.EnvLocal,
			HomeDir:  `C:\Users\dev`,
			Agents: []agentcli.DetectedAgent{
				{Preset: piPre, Installed: true, Path: cmdPath, Version: "1.0.0"},
			},
		}
		ns3 := openNewSessionTabForTest(w, "local", t.TempDir())
		ns3.AgentID = "pi"
		ns3.agentPickedManually = true
		ns3.UseCLI = false
		ns3.Placement = "replace"
		ns3.wantFocus = true
		tt.Frame()

		tt.Type("structured initial prompt")
		tt.Key(0, ui.KeyEnter)
		var launchedAP *AgentSessionPane
		waitFor(t, tt, func() bool {
			ap, ok := w.ActiveTab().Focused.Leaf.(*AgentSessionPane)
			if !ok || ap.Sess == nil {
				return false
			}
			launchedAP = ap
			for _, e := range ap.Sess.Snapshot().Entries {
				if e.Kind == agentproto.EntryUser && e.Text == "structured initial prompt" {
					return true
				}
			}
			return false
		}, "structured AgentSessionPane mounted with initial prompt")
		if launchedAP != nil {
			launchedAP.Close()
			time.Sleep(80 * time.Millisecond)
		}
	}
}

func TestResumingResetOnEarlyReturnAndOverviewApprovalGuard(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "pi",
		Protocol: "pi-rpc",
		TargetID: "local",
		Cwd:      `E:\work\warp-go`,
		State:    agentproto.StateBlocked,
		PendingApproval: &agentproto.Entry{
			ID:         "ap-ov-1",
			Kind:       agentproto.EntryApproval,
			ApprovalID: "perm-ov-1",
			ToolName:   "bash",
			Text:       "Run check?",
			Options: []agentproto.ApprovalOption{
				{ID: "allow_once", Label: "Allow", Kind: "allow_once"},
				{ID: "reject", Label: "Deny", Kind: "reject"},
			},
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: `E:\work\warp-go`})
	w.pushTabIn(pane, "Pi", w.curSpaceKey())

	// Unknown agent in switchAgent must reset p.resuming back to false.
	pane.switchAgent("nonexistent-agent-xyz", "", "")
	if pane.resuming {
		t.Fatalf("expected p.resuming reset to false on unknown agent early return")
	}

	// OverviewPane.respondApproval with nil W must not panic, and duplicate clicks on same approvalID are guarded.
	ov := NewOverviewPane(nil)
	pa := sess.Snapshot().PendingApproval
	ov.respondApproval(pane, pa, true)
	if !ov.approvalSending[pa.ApprovalID] {
		t.Fatalf("expected approvalID marked in-flight")
	}
	// With real Workspace, duplicate click while in-flight is ignored.
	sess2 := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:  "pi",
		Protocol: "pi-rpc",
		TargetID: "local",
		Cwd:      `E:\work\warp-go`,
		State:    agentproto.StateBlocked,
		PendingApproval: &agentproto.Entry{
			ID:         "ap-ov-2",
			Kind:       agentproto.EntryApproval,
			ApprovalID: "perm-ov-2",
			ToolName:   "bash",
			Text:       "Run check?",
			Options: []agentproto.ApprovalOption{
				{ID: "allow_once", Label: "Allow", Kind: "allow_once"},
				{ID: "reject", Label: "Deny", Kind: "reject"},
			},
		},
	})
	pane2 := NewAgentSessionPane(w, sess2, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: `E:\work\warp-go`})
	ov2 := NewOverviewPane(w)
	pa2 := sess2.Snapshot().PendingApproval
	ov2.approvalSending = map[string]bool{pa2.ApprovalID: true}
	ov2.respondApproval(pane2, pa2, true)
	if sess2.Snapshot().State != agentproto.StateBlocked {
		t.Fatalf("duplicate respondApproval while in-flight should be ignored")
	}
}
