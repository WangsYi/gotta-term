package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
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
	"gotta/internal/settings"
	"gotta/internal/workflow"
)

func newMockACPPipeSession(t *testing.T, cwd string, onPrompt func(sessNum, turnNum int, text string) (reply string, errMsg string)) (*agentproto.Session, int, *atomic.Bool) {
	t.Helper()
	preset, ok := agentcli.FindPreset("agy")
	if !ok {
		t.Fatalf("missing agy preset")
	}
	pp := agentproto.NewPipePair()
	wr := &testJSONLineWriter{w: pp.ServerWriter}
	closed := &atomic.Bool{}
	var turn atomic.Int32
	sessID := fmt.Sprintf("acp-sess-%d", time.Now().UnixNano())

	go func() {
		defer closed.Store(true)
		sc := bufio.NewScanner(pp.ServerReader)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			method, _ := cmd["method"].(string)
			id := cmd["id"]
			switch method {
			case "initialize":
				wr.write(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"result": map[string]any{
						"protocolVersion": 1,
						"agentInfo":       map[string]any{"name": "agy", "version": "1.6.1"},
					},
				})
			case "session/new":
				wr.write(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"result":  map[string]any{"sessionId": sessID},
				})
			case "session/prompt":
				n := int(turn.Add(1))
				params, _ := cmd["params"].(map[string]any)
				promptText := ""
				if blocks, ok := params["prompt"].([]any); ok {
					for _, b := range blocks {
						if bm, ok := b.(map[string]any); ok {
							if txt, _ := bm["text"].(string); txt != "" {
								promptText += txt
							}
						}
					}
				}
				reply, errMsg := onPrompt(0, n, promptText)
				if errMsg != "" {
					wr.write(map[string]any{
						"jsonrpc": "2.0",
						"id":      id,
						"error":   map[string]any{"code": -32000, "message": errMsg},
					})
					continue
				}
				wr.write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sessID,
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": reply},
						},
					},
				})
				wr.write(map[string]any{
					"jsonrpc": "2.0",
					"id":      id,
					"result":  map[string]any{"stopReason": "end_turn"},
				})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := agentproto.NewSessionWithTransport(ctx, pp.Client, agentproto.SessionOpts{
		Agent:    preset,
		TargetID: "local",
		Cwd:      cwd,
	})
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	return sess, 1, closed
}

func waitWorkflowRunStatus(t *testing.T, mgr *workflow.Manager, runID, want string) workflow.Run {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, ok := mgr.GetRun(runID)
		if ok && r.Status == want {
			return r
		}
		time.Sleep(10 * time.Millisecond)
	}
	r, _ := mgr.GetRun(runID)
	t.Fatalf("run %s status = %q, want %q (nodes=%+v)", runID, r.Status, want, r.NodeStates)
	return r
}

func TestWorkflowSessionPoolSequentialReuseAcrossGate(t *testing.T) {
	dir := t.TempDir()
	var created atomic.Int32
	var closedFlags []*atomic.Bool
	var mu sync.Mutex

	pool := newWorkflowSessionPool(func(ctx context.Context, agentID, cwd string) (*agentproto.Session, string, error) {
		idx := int(created.Add(1))
		sess, _, closed := newMockACPPipeSession(t, cwd, func(_ int, turn int, text string) (string, string) {
			return fmt.Sprintf("s%d-t%d:%s", idx, turn, text), ""
		})
		mu.Lock()
		closedFlags = append(closedFlags, closed)
		mu.Unlock()
		return sess, "", nil
	})
	defer pool.CloseAll()

	mgr := workflow.NewManager(filepath.Join(t.TempDir(), "wf.json"))
	defer mgr.Close()
	mgr.OnRunEnd(pool.CloseRun)
	mgr.SetAgentRunner(func(ctx context.Context, projectDir, agentID, prompt string) (string, error) {
		return pool.RunNode(ctx, workflow.RunIDFromContext(ctx), agentID, projectDir, prompt)
	})

	wf := mgr.SaveWorkflow(workflow.Workflow{
		Name:       "Sequential Reuse",
		ProjectDir: dir,
		Nodes: []workflow.Node{
			{ID: "step1", Title: "Step 1", Kind: workflow.NodeAgent, AgentID: "agy", Prompt: "first"},
			{ID: "gate", Title: "Gate", Kind: workflow.NodeGate, DependsOn: []string{"step1"}},
			{ID: "step2", Title: "Step 2", Kind: workflow.NodeAgent, AgentID: "agy", Prompt: "second", DependsOn: []string{"gate"}},
		},
	})

	run, err := mgr.StartRun(wf.ID)
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	waitWorkflowRunStatus(t, mgr, run.ID, workflow.RunWaitingGate)
	if err := mgr.ApproveGate(run.ID, "gate"); err != nil {
		t.Fatalf("ApproveGate: %v", err)
	}
	done := waitWorkflowRunStatus(t, mgr, run.ID, workflow.RunCompleted)

	if got := created.Load(); got != 1 {
		t.Fatalf("created sessions = %d, want 1 (sequential reuse)", got)
	}
	if done.NodeStates["step1"].Output != "s1-t1:first" {
		t.Fatalf("step1 output = %q, want s1-t1:first", done.NodeStates["step1"].Output)
	}
	if done.NodeStates["step2"].Output != "s1-t2:second" {
		t.Fatalf("step2 output = %q, want s1-t2:second", done.NodeStates["step2"].Output)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		allClosed := len(closedFlags) == 1 && closedFlags[0].Load()
		mu.Unlock()
		if allClosed {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pooled session was not closed after run completed")
}

func TestWorkflowSessionPoolParallelIsolationAndCleanup(t *testing.T) {
	dir := t.TempDir()
	var created atomic.Int32
	startedCh := make(chan struct{}, 2)
	releaseCh := make(chan struct{})
	var closedFlags []*atomic.Bool
	var mu sync.Mutex

	pool := newWorkflowSessionPool(func(ctx context.Context, agentID, cwd string) (*agentproto.Session, string, error) {
		idx := int(created.Add(1))
		sess, _, closed := newMockACPPipeSession(t, cwd, func(_ int, turn int, text string) (string, string) {
			startedCh <- struct{}{}
			<-releaseCh
			return fmt.Sprintf("s%d-t%d:%s", idx, turn, text), ""
		})
		mu.Lock()
		closedFlags = append(closedFlags, closed)
		mu.Unlock()
		return sess, "", nil
	})
	defer pool.CloseAll()

	mgr := workflow.NewManager(filepath.Join(t.TempDir(), "wf.json"))
	defer mgr.Close()
	mgr.OnRunEnd(pool.CloseRun)
	mgr.SetAgentRunner(func(ctx context.Context, projectDir, agentID, prompt string) (string, error) {
		return pool.RunNode(ctx, workflow.RunIDFromContext(ctx), agentID, projectDir, prompt)
	})

	wf := mgr.SaveWorkflow(workflow.Workflow{
		Name:       "Parallel Isolation",
		ProjectDir: dir,
		Nodes: []workflow.Node{
			{ID: "p1", Title: "P1", Kind: workflow.NodeAgent, AgentID: "agy", Prompt: "alpha"},
			{ID: "p2", Title: "P2", Kind: workflow.NodeAgent, AgentID: "agy", Prompt: "beta"},
		},
	})

	run, err := mgr.StartRun(wf.ID)
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-startedCh:
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for parallel node %d to start", i+1)
		}
	}
	close(releaseCh)

	done := waitWorkflowRunStatus(t, mgr, run.ID, workflow.RunCompleted)
	if got := created.Load(); got != 2 {
		t.Fatalf("created sessions = %d, want 2 (parallel isolation)", got)
	}
	if !strings.HasSuffix(done.NodeStates["p1"].Output, ":alpha") || !strings.HasSuffix(done.NodeStates["p2"].Output, ":beta") {
		t.Fatalf("unexpected parallel outputs: p1=%q p2=%q", done.NodeStates["p1"].Output, done.NodeStates["p2"].Output)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		ok := len(closedFlags) == 2 && closedFlags[0].Load() && closedFlags[1].Load()
		mu.Unlock()
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("parallel pooled sessions were not both closed on run end")
}

func TestWorkflowSessionPoolDiscardsErroredSession(t *testing.T) {
	dir := t.TempDir()
	var created atomic.Int32
	var firstClosed *atomic.Bool
	var mu sync.Mutex

	pool := newWorkflowSessionPool(func(ctx context.Context, agentID, cwd string) (*agentproto.Session, string, error) {
		idx := int(created.Add(1))
		sess, _, closed := newMockACPPipeSession(t, cwd, func(_ int, turn int, text string) (string, string) {
			if idx == 1 {
				return "", "boom"
			}
			return fmt.Sprintf("s%d:%s", idx, text), ""
		})
		mu.Lock()
		if idx == 1 {
			firstClosed = closed
		}
		mu.Unlock()
		return sess, "", nil
	})
	defer pool.CloseAll()

	if _, err := pool.RunNode(context.Background(), "run-1", "agy", dir, "fail me"); err == nil {
		t.Fatalf("expected error from first turn")
	}
	out, err := pool.RunNode(context.Background(), "run-1", "agy", dir, "retry")
	if err != nil {
		t.Fatalf("second turn failed: %v", err)
	}
	if out != "s2:retry" || created.Load() != 2 {
		t.Fatalf("expected fresh session after error: out=%q created=%d", out, created.Load())
	}
	pool.CloseRun("run-1")

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		closed := firstClosed != nil && firstClosed.Load()
		mu.Unlock()
		if closed {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("errored session was not closed upon discard")
}

func TestSessionMCPConfigOptInHubAndSettingsUI(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()
	w.mcpStore = mcphub.NewStore(filepath.Join(t.TempDir(), "mcp.json"))

	// Default: includeHub=false omits gotta-hub, does not start w.mcpHub, and returns empty claudeCfg.
	servers, claudeCfg, extraEnv := w.sessionMCPConfig("agy", "local", t.TempDir(), false)
	if len(servers) != 0 || claudeCfg != "" || len(extraEnv) != 0 {
		t.Fatalf("sessionMCPConfig(false) empty store = servers:%+v cfg:%q env:%+v", servers, claudeCfg, extraEnv)
	}
	if w.mcpHub != nil {
		t.Fatalf("expected w.mcpHub not to be eagerly started when includeHub=false")
	}

	// Add an enabled external MCP server; includeHub=false keeps external only.
	if err := w.mcpStore.AddOrUpdate(mcphub.ServerConfig{
		Name:      "context7",
		Transport: "stdio",
		Command:   "npx",
		Args:      []string{"-y", "@upstash/context7-mcp"},
		Enabled:   true,
	}); err != nil {
		t.Fatalf("AddOrUpdate: %v", err)
	}
	servers, claudeCfg, extraEnv = w.sessionMCPConfig("agy", "local", t.TempDir(), false)
	if claudeCfg != "" {
		mcphub.CleanupClaudeMCPConfig(claudeCfg)
	}
	if len(servers) != 1 || servers[0]["name"] != "context7" || len(extraEnv) != 0 {
		t.Fatalf("sessionMCPConfig(false) with external = servers:%+v env:%+v", servers, extraEnv)
	}
	if w.mcpHub != nil {
		t.Fatalf("expected w.mcpHub still nil when includeHub=false")
	}

	// Opt-in: includeHub=true starts gotta-hub and includes both gotta-hub + external + env vars.
	servers, claudeCfg, extraEnv = w.sessionMCPConfig("agy", "local", t.TempDir(), true)
	if claudeCfg != "" {
		mcphub.CleanupClaudeMCPConfig(claudeCfg)
	}
	if len(servers) != 2 || servers[0]["name"] != "gotta-hub" || servers[1]["name"] != "context7" || len(extraEnv) != 2 {
		t.Fatalf("sessionMCPConfig(true) = servers:%+v env:%+v", servers, extraEnv)
	}

	// Verify Settings -> Features toggle & MCP Hub scope pill.
	w.OpenSettingsPage("features")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	tt.Frame()
	lbl := i18n.T("gotta.features.agent_expose_swarm_mcp")
	if !tt.HasText(lbl) {
		t.Fatalf("Features page missing %q: %v", lbl, tt.Texts())
	}
	if err := tt.Click(lbl); err != nil {
		t.Fatalf("click expose_swarm_mcp checkbox: %v", err)
	}
	tt.Frame()
	if !settings.Current().Values().AgentExposeSwarmMCP {
		t.Fatalf("expected AgentExposeSwarmMCP=true after checkbox click")
	}

	// Reset to false and test MCP Hub scope pill toggle.
	settings.Current().Set(func(v *settings.Values) { v.AgentExposeSwarmMCP = false })
	w.OpenMCPHubPage()
	tt.Frame()
	swarmLbl := i18n.T("gotta.mcp.hub_scope_swarm")
	allLbl := i18n.T("gotta.mcp.hub_scope_all")
	if !tt.HasText(swarmLbl) {
		t.Fatalf("MCPHubPane missing default scope pill %q: %v", swarmLbl, tt.Texts())
	}
	if err := tt.Click(swarmLbl); err != nil {
		t.Fatalf("click hub scope pill: %v", err)
	}
	tt.Frame()
	if !settings.Current().Values().AgentExposeSwarmMCP || !tt.HasText(allLbl) {
		t.Fatalf("expected AgentExposeSwarmMCP=true and pill %q after click, got val=%v texts=%v", allLbl, settings.Current().Values().AgentExposeSwarmMCP, tt.Texts())
	}
}
