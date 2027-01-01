package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

func TestAgySwarmDiscoveryBoardAndTranscript(t *testing.T) {
	brainRoot := t.TempDir()
	prevRoot := getAgyBrainRootOverride()
	prevPoll := getAgySwarmPollInterval()
	agyBrainRootOverride.Store(brainRoot)
	agySwarmPollInterval.Store(int64(40 * time.Millisecond))
	t.Cleanup(func() {
		agyBrainRootOverride.Store(prevRoot)
		agySwarmPollInterval.Store(int64(prevPoll))
	})

	const (
		coordID  = "coord-1111"
		workerID = "worker-2222"
		soloID   = "solo-3333"
	)

	swarmDir := filepath.Join(brainRoot, coordID, ".system_generated", "swarm")
	subDir := filepath.Join(brainRoot, coordID, ".system_generated", "subagents")
	workerLogDir := filepath.Join(brainRoot, workerID, ".system_generated", "logs")
	for _, d := range []string{swarmDir, subDir, workerLogDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeJSONFile := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeJSONFile(filepath.Join(swarmDir, "swarm.json"), `{"version":1,"backend":"local","swarm_id":"`+coordID+`","created_at":"2026-12-30T09:19:41Z"}`)
	writeJSONFile(filepath.Join(swarmDir, "members.json"), `{
		"title": "xmovie architecture swarm",
		"members": {
			"ui-researcher": {
				"conversation_id": "`+workerID+`",
				"role": "worker",
				"model": "gemini-4-neon-high",
				"applied_model": "gemini-4-neon-high",
				"workspace_mode": "branch",
				"phase": "RUNNING",
				"wake_mode": "working",
				"wait_since": 1,
				"last_read_seq": 1,
				"killed": false
			},
			"coordinator": {
				"conversation_id": "`+coordID+`",
				"role": "coordinator",
				"model": "gemini-4-neon-high",
				"workspace_mode": "inherit",
				"phase": "RUNNING",
				"wake_mode": "mentions",
				"wait_since": 1,
				"last_read_seq": 1,
				"killed": false
			}
		}
	}`)
	writeJSONFile(filepath.Join(swarmDir, "plan.json"), `{
		"goal": {"title": "Design xmovie", "line": "Evaluate UI and cloud stacks."},
		"tasks": {"ui-researcher": "Evaluate Go+mygo stack"},
		"threads": [{"id": "t-ui", "title": "UI Stack", "goal": "Pick desktop/TV UI", "tasks": ["ui-researcher"]}]
	}`)
	writeJSONFile(filepath.Join(swarmDir, "board.jsonl"), `{"seq":1,"agent":"coordinator","text":"@ui-researcher Start evaluating mygo","time":"2026-12-30 17:19:42","kind":"brief"}`+"\n")

	// Standalone subagent (not in members.json).
	writeJSONFile(filepath.Join(subDir, soloID+".json"), `{"conversationId":"`+soloID+`","subagentDescriptor":{"typeName":"research","role":"Codebase Researcher"},"state":"SUBAGENT_STATE_ALIVE"}`)

	// Worker transcript with XML-wrapped USER_INPUT, tool_call, and assistant reply.
	transcript := strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-30T09:19:44Z","content":"<USER_REQUEST>\nEvaluate mygo performance\n</USER_REQUEST>\n<ADDITIONAL_METADATA>ignored</ADDITIONAL_METADATA>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-30T09:19:45Z","content":"Checking mygo docs.","tool_calls":[{"name":"read_file","args":{"Path":"\"e:\\work\\mygo\\README.md\""}}]}`,
	}, "\n") + "\n"
	writeJSONFile(filepath.Join(workerLogDir, "transcript.jsonl"), transcript)

	// Fake agy ACP server returning sessionId = coordID.
	pp := NewPipePair()
	preset, ok := agentcli.FindPreset("agy")
	if !ok {
		t.Fatal("missing agy preset")
	}
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var env rpcEnvelope
			if json.Unmarshal(sc.Bytes(), &env) != nil {
				continue
			}
			switch env.Method {
			case "initialize":
				_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{"sessionId": coordID}})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{Agent: preset, Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer sess.Close()

	// 1. Wait for swarm state + both subagents (swarm worker + standalone subagent).
	waitSnap(t, sess, func(s Snapshot) bool {
		return s.Swarm != nil && len(s.Swarm.Members) == 2 && len(s.Swarm.Messages) == 1 && sess.SubagentCount() == 2
	}, "agy swarm and subagents discovered")

	sw := sess.SwarmSnapshot()
	if sw.Title != "xmovie architecture swarm" || sw.GoalTitle != "Design xmovie" {
		t.Fatalf("unexpected swarm metadata: %+v", sw)
	}
	if len(sw.Members) != 2 || sw.Members[0].Name != "coordinator" || sw.Members[1].Name != "ui-researcher" {
		t.Fatalf("expected coordinator sorted first, got %+v", sw.Members)
	}
	if sw.Members[1].Status != "working" || sw.Members[1].Task != "Evaluate Go+mygo stack" {
		t.Fatalf("unexpected worker member state: %+v", sw.Members[1])
	}
	if len(sw.Threads) != 1 || sw.Threads[0].Title != "UI Stack" {
		t.Fatalf("unexpected swarm threads: %+v", sw.Threads)
	}

	// 2. Load worker live transcript via RefreshSubagentThread.
	if err := sess.RefreshSubagentThread(ctx, "sub:"+workerID); err != nil {
		t.Fatalf("RefreshSubagentThread: %v", err)
	}
	ts, ok := sess.SideThread("sub:" + workerID)
	if !ok {
		t.Fatalf("missing subagent thread sub:%s", workerID)
	}
	var gotUser, gotTool, gotAst bool
	for _, m := range ts.Messages {
		switch m.Role {
		case "user":
			if m.Text == "Evaluate mygo performance" {
				gotUser = true
			}
		case "tool":
			if m.ToolName == "read_file" {
				gotTool = true
			}
		case "assistant":
			if m.Text == "Checking mygo docs." {
				gotAst = true
			}
		}
	}
	if !gotUser || !gotTool || !gotAst {
		t.Fatalf("worker transcript missing expected turns (u=%v t=%v a=%v): %+v", gotUser, gotTool, gotAst, ts.Messages)
	}

	// 3. Mutate members.json (working -> waiting) and append to board.jsonl -> watcher picks up live updates.
	writeJSONFile(filepath.Join(swarmDir, "members.json"), `{
		"title": "xmovie architecture swarm",
		"members": {
			"ui-researcher": {
				"conversation_id": "`+workerID+`",
				"role": "worker",
				"model": "gemini-4-neon-high",
				"workspace_mode": "branch",
				"phase": "RUNNING",
				"wake_mode": "mentions",
				"killed": false
			},
			"coordinator": {
				"conversation_id": "`+coordID+`",
				"role": "coordinator",
				"model": "gemini-4-neon-high",
				"workspace_mode": "inherit",
				"phase": "RUNNING",
				"wake_mode": "mentions",
				"killed": false
			}
		}
	}`)
	f, err := os.OpenFile(filepath.Join(swarmDir, "board.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"seq":2,"agent":"ui-researcher","text":"MyGo benchmark complete.","time":"2026-12-30 17:20:10"}` + "\n")
	_ = f.Close()

	waitSnap(t, sess, func(s Snapshot) bool {
		if s.Swarm == nil || len(s.Swarm.Messages) != 2 {
			return false
		}
		for _, m := range s.Swarm.Members {
			if m.Name == "ui-researcher" && m.Status == "waiting" {
				return true
			}
		}
		return false
	}, "swarm watcher reflects updated member status and new board message")
}

func TestACPAgySteerQueuedPromptInterruptsAndSendsImmediately(t *testing.T) {
	pp := NewPipePair()
	preset, ok := agentcli.FindPreset("agy")
	if !ok {
		t.Fatal("missing agy preset")
	}

	cancelCh := make(chan struct{}, 2)
	prompt2Ch := make(chan string, 2)
	promptSeq := 0

	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var env rpcEnvelope
			if json.Unmarshal(sc.Bytes(), &env) != nil {
				continue
			}
			switch env.Method {
			case "initialize":
				_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{"sessionId": "agy-steer-1"}})
			case "session/prompt":
				promptSeq++
				seq := promptSeq
				reqID := append(json.RawMessage(nil), env.ID...)
				var p struct {
					Prompt []struct {
						Text string `json:"text"`
					} `json:"prompt"`
				}
				_ = json.Unmarshal(env.Params, &p)
				txt := ""
				if len(p.Prompt) > 0 {
					txt = p.Prompt[0].Text
				}
				if seq == 1 {
					go func() {
						<-cancelCh
						// Real ACP servers respond to cancelled session/prompt with JSON-RPC -32800.
						_ = wr.writeJSON(map[string]any{
							"id":    reqID,
							"error": map[string]any{"code": -32800, "message": "Request cancelled"},
						})
					}()
				} else {
					prompt2Ch <- txt
					_ = wr.writeJSON(map[string]any{
						"method": "session/update",
						"params": map[string]any{
							"sessionId": "agy-steer-1",
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "handled: " + txt},
							},
						},
					})
					_ = wr.writeJSON(map[string]any{"id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
				}
			case "session/cancel":
				cancelCh <- struct{}{}
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{Agent: preset, Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer sess.Close()
	waitSnap(t, sess, func(s Snapshot) bool { return s.SessionID == "agy-steer-1" && s.State == StateIdle }, "agy ready")

	// Start turn #1 (blocks until cancelled).
	if err := sess.SendPrompt(ctx, "slow first task"); err != nil {
		t.Fatalf("SendPrompt 1: %v", err)
	}
	waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateWorking }, "turn 1 working")

	// Queue prompt #2 while turn #1 is running.
	if err := sess.SendPrompt(ctx, "urgent second task"); err != nil {
		t.Fatalf("SendPrompt 2 (queue): %v", err)
	}
	snap := waitSnap(t, sess, func(s Snapshot) bool { return len(s.QueuedPrompts) == 1 }, "prompt 2 queued")
	qid := snap.QueuedPrompts[0].ID

	// Clicking "Steer now" / "Send now" on agy (no native Steer) must cancel turn #1 and immediately dispatch prompt #2.
	if err := sess.SteerQueuedPrompt(qid); err != nil {
		t.Fatalf("SteerQueuedPrompt: %v", err)
	}
	select {
	case got := <-prompt2Ch:
		if got != "urgent second task" {
			t.Fatalf("dispatched prompt 2 = %q, want 'urgent second task'", got)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for queued prompt to be dispatched immediately after cancel")
	}

	snap = waitSnap(t, sess, func(s Snapshot) bool {
		return len(s.QueuedPrompts) == 0 && s.State == StateDone
	}, "prompt 2 completed cleanly and queue emptied")
	if snap.Err != "" {
		t.Fatalf("unexpected session error after steer-interrupt: %q", snap.Err)
	}
}
