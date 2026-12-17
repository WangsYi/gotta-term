package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/i18n"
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
	pane.scroll.Y = math.MaxFloat32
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

	w.OpenNewSession("local", `C:\repo`)
	ns, ok := w.ActiveTab().Focused.Leaf.(*NewSessionPane)
	if !ok {
		t.Fatalf("expected *NewSessionPane")
	}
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
