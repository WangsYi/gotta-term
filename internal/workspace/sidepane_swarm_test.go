package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
)

func TestAgySwarmHeaderButtonAndSwarmPanel(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	const workerConv = "worker-conv-42"
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "agy",
		AgentName: "Antigravity (agy)",
		Protocol:  "acp",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		State:     agentproto.StateIdle,
		Swarm: &agentproto.SwarmState{
			ID:        "coord-42",
			Title:     "xmovie swarm",
			GoalTitle: "Design xmovie media hub",
			GoalLine:  "Compare UI frameworks and cloud drives.",
			Members: []agentproto.SwarmMember{
				{Name: "coordinator", ConversationID: "coord-42", Role: "coordinator", Model: "gemini-4-neon-high", Status: "waiting"},
				{Name: "ui-researcher", ConversationID: workerConv, Role: "worker", Model: "gemini-4-neon-high", WorkspaceMode: "branch", Status: "working", Task: "Evaluate Go+mygo"},
			},
			Threads: []agentproto.SwarmThread{
				{ID: "t-ui", Title: "UI Stack Evaluation", Goal: "Pick desktop/TV UI", Tasks: []string{"ui-researcher"}},
			},
			Messages: []agentproto.SwarmMessage{
				{Seq: 1, Agent: "coordinator", Text: "@ui-researcher Evaluate mygo performance", Time: "2026-12-30 17:19:42", Kind: "brief"},
			},
		},
		SideThreads: []agentproto.SideThreadState{
			{
				ID:         "sub:" + workerConv,
				Kind:       "subagent",
				Title:      "ui-researcher",
				Role:       "worker",
				Model:      "gemini-4-neon-high",
				ThreadID:   workerConv,
				Status:     "working",
				CanInspect: true,
				Messages: []agentproto.SideMessage{
					{ID: "srv-u-0", Role: "user", Text: "Evaluate Go+mygo"},
					{ID: "srv-tc-1", Role: "tool", ToolName: "read_file", Text: "read_file — README.md", Status: "done"},
					{ID: "srv-a-1", Role: "assistant", Text: "MyGo renders natively with low memory."},
				},
			},
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{AgentID: "agy", TargetID: "local", Cwd: "."})
	w.pushTabIn(pane, "AgySwarm", w.curSpaceKey())

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 900)
	tt.Frame()
	if got := strings.Join(tt.Texts(), " | "); !strings.Contains(got, "Swarm · 2") {
		t.Fatalf("expected header Swarm pill 'Swarm · 2', got: %s", got)
	}

	// Open the Swarm & Subagents board pane and verify default Swarm overview renders.
	w.OpenSubagentsBoardPane(pane, true)
	tt.Frame()
	boardTexts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{
		"Design xmovie media hub",
		"UI Stack Evaluation",
		"ui-researcher",
		"Evaluate mygo performance",
	} {
		if !strings.Contains(boardTexts, want) {
			t.Fatalf("swarm panel missing %q: %s", want, boardTexts)
		}
	}

	// Clicking a worker switches into its live transcript tab view.
	var bp *SubagentsBoardPane
	for _, n := range w.ActiveTab().Leaves() {
		if p, ok := n.Leaf.(*SubagentsBoardPane); ok {
			bp = p
			break
		}
	}
	if bp == nil || bp.viewMode != "swarm" {
		t.Fatalf("expected SubagentsBoardPane in swarm view, got %+v", bp)
	}
	bp.openSwarmWorkerTranscript(workerConv, sess.SwarmSnapshot().Members, sess.SubagentThreads())
	tt.Frame()
	if bp.viewMode != "tabs" || bp.activeID != "sub:"+workerConv {
		t.Fatalf("expected switch to worker tabs view, got mode=%q active=%q", bp.viewMode, bp.activeID)
	}
	tabTexts := strings.Join(tt.Texts(), " | ")
	if !strings.Contains(tabTexts, "Evaluate Go+mygo") || !strings.Contains(tabTexts, "read_file") {
		t.Fatalf("expected worker prompt and tool step in tabs view, got: %s", tabTexts)
	}
	foundAst := false
	for _, blk := range bp.cachedBlocks["sub:"+workerConv] {
		if blk.msg != nil && blk.msg.Role == "assistant" && blk.msg.Text == "MyGo renders natively with low memory." {
			foundAst = true
		}
	}
	if !foundAst {
		t.Fatalf("expected assistant reply block for worker transcript, got %+v", bp.cachedBlocks["sub:"+workerConv])
	}
}

func TestStaleQueueEditAndSteerRaceDoNotShowNotFoundError(t *testing.T) {
	if !agentproto.IsQueuedPromptNotFound(fmt.Errorf("%w: %q", agentproto.ErrQueuedPromptNotFound, "q-134")) {
		t.Fatal("expected IsQueuedPromptNotFound to match wrapped sentinel")
	}
	if !agentproto.IsQueuedPromptNotFound(errors.New(`agentproto: queued prompt "q-134" not found`)) {
		t.Fatal("expected IsQueuedPromptNotFound to match serialized daemon RPC error")
	}
	if agentproto.IsQueuedPromptNotFound(errors.New("network timeout")) {
		t.Fatal("IsQueuedPromptNotFound should not match unrelated error")
	}

	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	// Use a live DemoSession whose queue has already flushed (empty).
	demo := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "agy",
		AgentName: "Antigravity (agy)",
		Protocol:  "acp",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		State:     agentproto.StateIdle,
	})
	pane := NewAgentSessionPane(w, demo, LaunchAgentRequest{AgentID: "agy", TargetID: "local", Cwd: "."})
	w.pushTabIn(pane, "QueueRace", w.curSpaceKey())

	// 1. Stale queueEditingID clears automatically on render when queue already flushed.
	pane.queueEditingID = "q-134"
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1024, 700)
	tt.Frame()
	if pane.queueEditingID != "" {
		t.Fatalf("expected stale queueEditingID to clear after render, got %q", pane.queueEditingID)
	}
	if pane.queueErr != "" {
		t.Fatalf("unexpected queueErr %q", pane.queueErr)
	}

	// 2. Submitting an edited prompt whose queued ID vanished falls through to normal send without showing error.
	pane.queueEditingID = "q-134"
	pane.Prompt = "follow up"
	pane.submitPromptWithSteer(false)
	if pane.queueErr != "" {
		t.Fatalf("expected no queueErr on already-flushed edit submit, got %q", pane.queueErr)
	}
	if pane.queueEditingID != "" {
		t.Fatalf("expected queueEditingID cleared, got %q", pane.queueEditingID)
	}
	if pane.Prompt != "" {
		t.Fatalf("expected prompt dispatched normally instead of dropped/left stale, got %q", pane.Prompt)
	}
	if pane.lastUserPrompt != "follow up" {
		t.Fatalf("expected 'follow up' to fall through to normal send, got lastUserPrompt=%q", pane.lastUserPrompt)
	}
}

func TestSwarmComposerMentionsRefreshAndSend(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	pp := agentproto.NewPipePair()
	preset, ok := agentcli.FindPreset("agy")
	if !ok {
		t.Fatal("missing agy preset")
	}
	promptCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		enc := json.NewEncoder(pp.ServerWriter)
		for sc.Scan() {
			var env struct {
				ID     any            `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if json.Unmarshal(sc.Bytes(), &env) != nil {
				continue
			}
			switch env.Method {
			case "initialize":
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{"sessionId": "coord-live-1"}})
			case "session/prompt":
				if blocks, ok := env.Params["prompt"].([]any); ok && len(blocks) > 0 {
					if m, ok := blocks[0].(map[string]any); ok {
						if txt, ok := m["text"].(string); ok {
							select {
							case promptCh <- txt:
							default:
							}
						}
					}
				}
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{"stopReason": "end_turn"}})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := agentproto.NewSessionWithTransport(ctx, pp.Client, agentproto.SessionOpts{
		Agent: preset,
		Cwd:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer sess.Close()

	// Seed a swarm with one coordinator, one active worker, and one killed worker.
	bp := NewSubagentsBoardPane(w, NewAgentSessionPane(w, sess, LaunchAgentRequest{AgentID: "agy", TargetID: "local", Cwd: "."}))
	w.pushTabIn(bp.Parent, "SwarmLive", w.curSpaceKey())
	w.OpenSubagentsBoardPane(bp.Parent, true)
	for _, n := range w.ActiveTab().Leaves() {
		if p, ok := n.Leaf.(*SubagentsBoardPane); ok {
			bp = p
			break
		}
	}

	// Verify mention chip insertion avoids duplicates and prepends cleanly.
	bp.swarmDraft = "check race conditions"
	bp.insertSwarmMention("ui-researcher")
	if bp.swarmDraft != "@ui-researcher check race conditions" {
		t.Fatalf("unexpected draft after mention insert: %q", bp.swarmDraft)
	}
	bp.insertSwarmMention("@ui-researcher")
	if bp.swarmDraft != "@ui-researcher check race conditions" {
		t.Fatalf("expected duplicate mention ignored, got %q", bp.swarmDraft)
	}
	if !bp.swarmWantFocus {
		t.Fatal("expected swarmWantFocus set after mention click")
	}

	// Verify refreshSwarm invalidates cached rev and signature.
	bp.cachedRev = 99
	bp.swarmLastSig = "stale"
	bp.refreshSwarm(nil)
	if bp.cachedRev != 0 || bp.swarmLastSig != "" {
		t.Fatalf("expected refreshSwarm to clear cache, got rev=%d sig=%q", bp.cachedRev, bp.swarmLastSig)
	}

	// Verify sendSwarmMessage dispatches to the main coordinator session without mutating Parent.Prompt.
	bp.Parent.Prompt = "main-draft-untouched"
	bp.sendSwarmMessage()
	select {
	case got := <-promptCh:
		if got != "@ui-researcher check race conditions" {
			t.Fatalf("coordinator received %q, want %q", got, "@ui-researcher check race conditions")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for session/prompt from swarm composer")
	}
	if bp.Parent.Prompt != "main-draft-untouched" {
		t.Fatalf("Parent.Prompt was mutated: %q", bp.Parent.Prompt)
	}
}

func TestSwarmComposerChipsAndKilledExclusion(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "agy",
		AgentName: "Antigravity (agy)",
		Protocol:  "acp",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		State:     agentproto.StateIdle,
		Swarm: &agentproto.SwarmState{
			ID:        "coord-chips",
			Title:     "chip swarm",
			GoalTitle: "Test chips",
			Members: []agentproto.SwarmMember{
				{Name: "coordinator", ConversationID: "coord-chips", Role: "coordinator", Status: "waiting"},
				{Name: "worker-a", ConversationID: "w-a", Role: "worker", Status: "working"},
				{Name: "worker-old", ConversationID: "w-old", Role: "worker", Status: "killed", Killed: true},
			},
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{AgentID: "agy", TargetID: "local", Cwd: "."})
	w.pushTabIn(pane, "ChipSwarm", w.curSpaceKey())
	w.OpenSubagentsBoardPane(pane, true)

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 900)
	tt.Frame()
	texts := strings.Join(tt.Texts(), " | ")
	for _, want := range []string{"@coordinator", "@worker-a", "@all"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("expected quick-mention chip %q in swarm panel, got: %s", want, texts)
		}
	}
	// Killed worker should still appear in roster as Ended, NOT as a clickable mention chip.
	var bp *SubagentsBoardPane
	for _, n := range w.ActiveTab().Leaves() {
		if p, ok := n.Leaf.(*SubagentsBoardPane); ok {
			bp = p
			break
		}
	}
	if bp == nil {
		t.Fatal("missing SubagentsBoardPane")
	}
	if strings.Contains(texts, "@worker-old") {
		t.Fatalf("expected killed member excluded from @mention chips, got: %s", texts)
	}
}
