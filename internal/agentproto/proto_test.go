package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

func waitSnap(t *testing.T, s *Session, pred func(Snapshot) bool, desc string) Snapshot {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		snap := s.Snapshot()
		if pred(snap) {
			return snap
		}
		time.Sleep(15 * time.Millisecond)
	}
	snap := s.Snapshot()
	t.Fatalf("timed out waiting for %s: snap=%+v", desc, snap)
	return snap
}

func TestACPDriverLifecycleAndPermissionApproval(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("agy")

	// Simulated ACP server speaking initialize -> session/new -> session/prompt -> update + request_permission.
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		var promptID json.RawMessage
		for sc.Scan() {
			var req rpcEnvelope
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"protocolVersion": 1},
				})
			case "session/new":
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"sessionId": "acp-sess-1"},
				})
			case "session/prompt":
				promptID = append(json.RawMessage(nil), req.ID...)
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "acp-sess-1",
						"update": map[string]any{
							"sessionUpdate": "agent_thought_chunk",
							"content":       map[string]any{"type": "text", "text": "Checking files"},
						},
					},
				})
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "acp-sess-1",
						"update": map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "tc-1",
							"title":         "Edit main.go",
							"kind":          "edit",
							"status":        "running",
						},
					},
				})
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      99,
					"method":  "session/request_permission",
					"params": map[string]any{
						"sessionId": "acp-sess-1",
						"toolCall":  map[string]any{"title": "Allow editing main.go?"},
						"options": []map[string]any{
							{"optionId": "allow_once", "name": "Allow Once", "kind": "allow_once"},
							{"optionId": "reject", "name": "Reject", "kind": "reject"},
						},
					},
				})
			default:
				if req.Method == "" && len(req.ID) > 0 && string(req.ID) == "99" {
					_ = wr.writeJSON(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"update": map[string]any{
								"sessionUpdate": "tool_call_update",
								"toolCallId":    "tc-1",
								"status":        "completed",
								"rawOutput":     "Updated 1 line",
							},
						},
					})
					_ = wr.writeJSON(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"type": "text", "text": "Fixed main.go."},
							},
						},
					})
					_ = wr.writeJSON(map[string]any{
						"jsonrpc": "2.0",
						"id":      promptID,
						"result":  map[string]any{"stopReason": "end_turn"},
					})
					return
				}
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{
		Agent:    preset,
		TargetID: "local",
		Cwd:      `D:\code\demo`,
	})
	if err != nil {
		t.Fatalf("NewSessionWithTransport(ACP): %v", err)
	}
	defer sess.Close()

	if err := sess.SendPrompt(ctx, "fix bug"); err != nil {
		t.Fatal(err)
	}
	snap := waitSnap(t, sess, func(s Snapshot) bool {
		return s.State == StateBlocked && s.PendingApproval != nil
	}, "blocked permission prompt")
	if snap.PendingApproval.Text != "Allow editing main.go?" {
		t.Fatalf("unexpected approval prompt: %+v", snap.PendingApproval)
	}

	if err := sess.RespondApproval(snap.PendingApproval.ApprovalID, "allow_once", "Allow Once", true); err != nil {
		t.Fatal(err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool {
		return s.State == StateDone
	}, "turn done after approval")

	if snap.SessionID != "acp-sess-1" {
		t.Fatalf("sessionID = %q, want acp-sess-1", snap.SessionID)
	}
	var gotThought, gotToolDone, gotAssistant bool
	for _, e := range snap.Entries {
		switch e.Kind {
		case EntryThought:
			if strings.Contains(e.Text, "Checking files") {
				gotThought = true
			}
		case EntryToolCall:
			if e.ToolName == "Edit main.go" && e.ToolStatus == "completed" {
				gotToolDone = true
			}
		case EntryAssistant:
			if strings.Contains(e.Text, "Fixed main.go.") {
				gotAssistant = true
			}
		}
	}
	if !gotThought || !gotToolDone || !gotAssistant {
		t.Fatalf("missing timeline items in ACP snapshot: %+v", snap.Entries)
	}
	<-done
}

func TestPiRPCDriverStreamingAndTools(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("pi")

	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var cmd map[string]any
			if err := json.Unmarshal(sc.Bytes(), &cmd); err != nil {
				continue
			}
			switch strVal(cmd, "type") {
			case "get_state":
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"success": true,
					"data":    map[string]any{"sessionId": "pi-1", "model": "gemini-4"},
				})
			case "prompt":
				_ = wr.writeJSON(map[string]any{"type": "agent_start"})
				_ = wr.writeJSON(map[string]any{
					"type":       "tool_execution_start",
					"toolCallId": "call-1",
					"toolName":   "bash",
					"args":       map[string]any{"command": "go test ./..."},
				})
				_ = wr.writeJSON(map[string]any{
					"type":       "tool_execution_end",
					"toolCallId": "call-1",
					"toolName":   "bash",
					"isError":    false,
					"result":     "PASS",
				})
				_ = wr.writeJSON(map[string]any{
					"type": "message_update",
					"assistantMessageEvent": map[string]any{
						"type":  "text_delta",
						"delta": "All tests pass.",
					},
				})
				_ = wr.writeJSON(map[string]any{
					"type":    "turn_end",
					"message": map[string]any{"usage": map[string]any{"input": 120, "output": 45}},
				})
				_ = wr.writeJSON(map[string]any{"type": "agent_settled"})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{
		Agent:    preset,
		TargetID: "wsl:archlinux",
		Cwd:      "/home/wangs/proj",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if err := sess.SendPrompt(ctx, "run tests"); err != nil {
		t.Fatal(err)
	}
	snap := waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateDone }, "pi settled")
	if snap.Usage.Model != "gemini-4" || snap.Usage.InputTokens != 120 || snap.Usage.OutputTokens != 45 {
		t.Fatalf("unexpected usage/model: %+v", snap.Usage)
	}
	if len(snap.Entries) < 3 {
		t.Fatalf("expected user, tool, assistant entries; got %+v", snap.Entries)
	}
}

func TestClaudeStreamDriverPermissionAndUsage(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("claude")

	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				continue
			}
			switch strVal(m, "type") {
			case "user":
				_ = wr.writeJSON(map[string]any{"type": "system", "session_id": "cl-9", "model": "claude-sonnet-4"})
				_ = wr.writeJSON(map[string]any{
					"type":       "control_request",
					"request_id": "cr-1",
					"request":    map[string]any{"tool_name": "Bash", "input": map[string]any{"command": "rm -rf build"}},
				})
			case "control_response":
				_ = wr.writeJSON(map[string]any{
					"type": "stream_event",
					"event": map[string]any{
						"type":  "content_block_delta",
						"delta": map[string]any{"type": "text_delta", "text": "Cleaned."},
					},
				})
				_ = wr.writeJSON(map[string]any{
					"type":  "result",
					"usage": map[string]any{"input_tokens": 500, "output_tokens": 80},
				})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{Agent: preset, Cwd: `D:\repo`})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	_ = sess.SendPrompt(ctx, "clean build")

	snap := waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateBlocked }, "claude control_request")
	_ = sess.RespondApproval(snap.PendingApproval.ApprovalID, "allow", "Allow", true)
	snap = waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateDone }, "claude done")
	if snap.Usage.Model != "claude-sonnet-4" || snap.Usage.OutputTokens != 80 {
		t.Fatalf("unexpected claude snapshot: %+v", snap)
	}
}

func TestCodexRPCDriverHandshakeAndDelta(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("codex")

	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var env rpcEnvelope
			if err := json.Unmarshal(sc.Bytes(), &env); err != nil {
				continue
			}
			switch env.Method {
			case "initialize":
				_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{}})
			case "thread/start":
				_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{"thread": map[string]any{"id": "thr-1"}}})
			case "turn/start":
				_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{"turn": map[string]any{"id": "turn-1"}}})
				_ = wr.writeJSON(map[string]any{
					"method": "item/agentMessage/delta",
					"params": map[string]any{"delta": "Done refactoring."},
				})
				_ = wr.writeJSON(map[string]any{
					"method": "turn/completed",
					"params": map[string]any{},
				})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{Agent: preset, Cwd: `D:\repo`})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	_ = sess.SendPrompt(ctx, "refactor")
	snap := waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateDone }, "codex turn completed")
	if snap.SessionID != "thr-1" {
		t.Fatalf("threadID = %q, want thr-1", snap.SessionID)
	}
	if got := snap.Entries[len(snap.Entries)-1].Text; got != "Done refactoring." {
		t.Fatalf("last entry = %q", got)
	}
}

func TestRealAgyACPWhenRequested(t *testing.T) {
	if os.Getenv("GOTTA_REAL_ACP") == "" {
		t.Skip("set GOTTA_REAL_ACP=1 to run live agy acp initialize + session/new check")
	}
	det, ok := agentcli.ResolvePreset("agy")
	if !ok || !det.Installed {
		t.Skip("agy CLI not installed on this machine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	sess, err := NewSession(ctx, SessionOpts{
		Agent:      det.Preset,
		BinaryPath: det.Path,
		TargetID:   "local",
		Cwd:        `E:\work\warp-go`,
	})
	if err != nil {
		t.Fatalf("NewSession(agy acp) failed: %v", err)
	}
	defer sess.Close()
	snap := sess.Snapshot()
	if snap.SessionID == "" || snap.State != StateIdle {
		t.Fatalf("unexpected live ACP snapshot: %+v", snap)
	}
	fmt.Printf("LIVE AGY ACP SESSION: id=%s state=%s\n", snap.SessionID, snap.State)
}
