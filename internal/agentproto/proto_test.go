package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"gotta/internal/agentcli"
	"gotta/internal/sshconn"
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
					"result": map[string]any{
						"protocolVersion": 1,
						"agentCapabilities": map[string]any{
							"sessionCapabilities": map[string]any{
								"list": map[string]any{},
							},
						},
					},
				})
			case "session/new":
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"sessionId": "acp-sess-1",
						"models": map[string]any{
							"currentModelId": "gemini-2.5-pro",
							"availableModels": []map[string]any{
								{"modelId": "gemini-2.5-pro", "name": "Gemini 2.5 Pro"},
								{"modelId": "gemini-2.5-flash", "name": "Gemini 2.5 Flash"},
							},
						},
						"modes": map[string]any{
							"currentModeId": "code",
							"availableModes": []map[string]any{
								{"id": "code", "name": "Code"},
								{"id": "plan", "name": "Plan"},
							},
						},
						"configOptions": []map[string]any{
							{
								"id":           "thought_level",
								"category":     "thought_level",
								"currentValue": "medium",
								"options": []map[string]any{
									{"value": "low"},
									{"value": "medium"},
									{"value": "high"},
								},
							},
						},
					},
				})
			case "session/list":
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"sessions": []map[string]any{
							{"sessionId": "acp-old-9", "title": "Prior ACP architecture review", "cwd": `D:\code\demo`},
						},
					},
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
						"method":  "session/update",
						"params": map[string]any{
							"update": map[string]any{
								"sessionUpdate": "usage_update",
								"used":          42000,
								"size":          200000,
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

	snap := sess.Snapshot()
	if len(snap.AvailableModels) != 2 || snap.Usage.Model != "gemini-2.5-pro" {
		t.Fatalf("expected ACP session/new models populated: %+v", snap)
	}
	if snap.Mode != "code" || len(snap.AvailableModes) != 3 ||
		snap.AvailableModes[0].ID != "code" || snap.AvailableModes[1].ID != "yolo" || snap.AvailableModes[2].ID != "plan" {
		t.Fatalf("expected ACP modes [code yolo plan] with agy Turbo injected: mode=%q modes=%+v", snap.Mode, snap.AvailableModes)
	}
	if snap.ThinkingLevel != "medium" || len(snap.AvailableThinking) != 3 {
		t.Fatalf("expected ACP configOptions thinking populated: %+v", snap)
	}
	remote := sess.ListRemoteSessions(ctx)
	if len(remote) != 1 || remote[0].SessionID != "acp-old-9" {
		t.Fatalf("ACP ListRemoteSessions = %+v, want acp-old-9", remote)
	}

	if err := sess.SendPrompt(ctx, "fix bug"); err != nil {
		t.Fatal(err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool {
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
	if used, win, pct := snap.EffectiveContextUsage(); used != 42000 || win != 200000 || pct != 21 {
		t.Fatalf("ACP EffectiveContextUsage = (%d, %d, %d), want (42000, 200000, 21)", used, win, pct)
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
		steeringMode := "all"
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
					"command": "get_state",
					"success": true,
					"data": map[string]any{
						"sessionId":     "pi-1",
						"sessionFile":   `/tmp/pi-1.jsonl`,
						"thinkingLevel": "high",
						"steeringMode":  steeringMode,
						"model": map[string]any{
							"id":            "gemini-4",
							"name":          "Gemini 4",
							"provider":      "google-ai",
							"contextWindow": 1000000,
							"thinkingLevelMap": map[string]any{
								"off":    0,
								"low":    1024,
								"medium": 4096,
								"high":   16384,
							},
						},
					},
				})
			case "get_available_models":
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"command": "get_available_models",
					"success": true,
					"data": map[string]any{
						"models": []map[string]any{
							{"id": "gemini-4", "name": "Gemini 4", "provider": "google-ai", "reasoning": true, "contextWindow": 1000000},
							{"id": "k3", "name": "Kimi K3", "provider": "kimi-coding", "reasoning": false, "contextWindow": 262144},
						},
					},
				})
			case "get_commands":
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"command": "get_commands",
					"success": true,
					"data": map[string]any{
						"commands": []map[string]any{
							{"name": "websearch", "description": "Search web"},
							{"name": "skill:ui-audit", "description": "UI audit skill"},
						},
					},
				})
			case "get_messages":
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"command": "get_messages",
					"success": true,
					"data": map[string]any{
						"messages": []map[string]any{
							{"role": "user", "content": "Prior prompt in resumed pi session"},
							{"role": "assistant", "content": []map[string]any{
								{"type": "thinking", "thinking": "Checking prior state"},
								{"type": "text", "text": "Resumed answer ready."},
							}},
						},
					},
				})
			case "get_session_stats":
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"command": "get_session_stats",
					"success": true,
					"data": map[string]any{
						"tokens":       map[string]any{"input": 120, "output": 45, "cacheRead": 500},
						"contextUsage": map[string]any{"tokens": 120000, "contextWindow": 1000000, "percent": 12},
					},
				})
			case "set_model":
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"command": "set_model",
					"success": true,
					"data":    map[string]any{"id": "k3", "name": "Kimi K3", "provider": "kimi-coding", "contextWindow": 262144},
				})
			case "set_thinking_level":
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"command": "set_thinking_level",
					"success": false,
					"error":   "Reasoning disabled for Kimi K3",
				})
			case "set_steering_mode":
				if mode := strVal(cmd, "mode"); mode != "" {
					steeringMode = mode
				}
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"command": "set_steering_mode",
					"success": true,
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
	snap := waitSnap(t, sess, func(s Snapshot) bool {
		return len(s.AvailableModels) == 2 && len(s.AvailableCommands) == 2 && len(s.Entries) >= 3
	}, "pi metadata & history")
	if snap.Usage.Model != "google-ai/gemini-4" || snap.SessionFile != `/tmp/pi-1.jsonl` || snap.ThinkingLevel != "high" || snap.Mode != "all" || len(snap.AvailableModes) != 2 {
		t.Fatalf("unexpected initial pi snapshot: %+v", snap)
	}
	if err := sess.SetMode(ctx, "one-at-a-time"); err != nil {
		t.Fatal(err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool { return s.Mode == "one-at-a-time" }, "pi set_steering_mode")
	if err := sess.SetModel(ctx, "kimi-coding/k3"); err != nil {
		t.Fatal(err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool { return s.Usage.Model == "kimi-coding/k3" }, "pi set_model")
	_ = sess.SetThinking(ctx, "low")
	snap = waitSnap(t, sess, func(s Snapshot) bool {
		for _, e := range s.Entries {
			if e.Kind == EntrySystem && strings.Contains(e.Text, "Reasoning disabled") {
				return true
			}
		}
		return false
	}, "pi command error system note")
	if snap.State != StateIdle {
		t.Fatalf("expected StateIdle after non-fatal command error, got %s", snap.State)
	}

	if err := sess.SendPrompt(ctx, "run tests"); err != nil {
		t.Fatal(err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateDone }, "pi settled")
	if snap.Usage.InputTokens != 120 || snap.Usage.OutputTokens != 45 || snap.ContextWindow == 0 || snap.Usage.ContextTokens != 120000 {
		t.Fatalf("unexpected usage/context: %+v", snap)
	}
	if len(snap.Entries) < 6 {
		t.Fatalf("expected hydrated history + command feedback + turn entries; got %+v", snap.Entries)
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
				_ = wr.writeJSON(map[string]any{
					"type":           "system",
					"session_id":     "cl-9",
					"model":          "claude-sonnet-4",
					"slash_commands": []string{"cost", "doctor"},
				})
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
					"usage": map[string]any{"input_tokens": 500, "output_tokens": 80, "cache_read_input_tokens": 12000},
					"modelUsage": map[string]any{
						"claude-sonnet-4": map[string]any{"contextWindow": 200000},
					},
				})
			case "control_request":
				req := mapVal(m, "request")
				if strVal(req, "subtype") == "set_permission_mode" && strVal(req, "mode") == "plan" {
					_ = wr.writeJSON(map[string]any{"type": "system", "subtype": "ack", "session_id": "cl-9", "permissionMode": "plan"})
				}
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
	if snap.Usage.Model != "claude-sonnet-4" || snap.Usage.OutputTokens != 80 || len(snap.AvailableModels) < 4 || len(snap.AvailableCommands) != 2 || !snap.SupportsFastMode {
		t.Fatalf("unexpected claude snapshot: %+v", snap)
	}
	if used, win, pct := snap.EffectiveContextUsage(); used != 12500 || win != 200000 || pct != 6 {
		t.Fatalf("claude EffectiveContextUsage = (%d, %d, %d), want (12500, 200000, 6)", used, win, pct)
	}
	if err := sess.SetMode(ctx, "plan"); err != nil {
		t.Fatal(err)
	}
	if s := sess.Snapshot(); s.Mode != "plan" {
		t.Fatalf("claude mode after SetMode(plan) = %q", s.Mode)
	}
}

func TestCodexRPCDriverHandshakeAndDelta(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("codex")

	fastTurnCh := make(chan string, 1)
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
			case "model/list":
				_ = wr.writeJSON(map[string]any{
					"id": env.ID,
					"result": map[string]any{
						"data": []map[string]any{
							{"id": "gpt-5-codex", "displayName": "GPT-5 Codex", "supportedReasoningEfforts": []string{"low", "medium", "high"}},
						},
					},
				})
			case "collaborationMode/list":
				_ = wr.writeJSON(map[string]any{
					"id": env.ID,
					"result": map[string]any{
						"data": []map[string]any{
							{"mode": "pair", "name": "Pair", "description": "Collaborative pairing"},
						},
					},
				})
			case "thread/list":
				_ = wr.writeJSON(map[string]any{
					"id": env.ID,
					"result": map[string]any{
						"data": []map[string]any{
							{"id": "thr-prev", "preview": "Previous codex bugfix", "cwd": `D:\repo`},
						},
					},
				})
			case "turn/start":
				var p map[string]any
				_ = json.Unmarshal(env.Params, &p)
				fastTurnCh <- strVal(p, "serviceTier")
				_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{"turn": map[string]any{"id": "turn-1"}}})
				_ = wr.writeJSON(map[string]any{
					"method": "thread/tokenUsage/updated",
					"params": map[string]any{
						"tokenUsage": map[string]any{
							"modelContextWindow": 258000,
							"last":               map[string]any{"totalTokens": 51600},
							"total":              map[string]any{"inputTokens": 48000, "outputTokens": 3600},
						},
					},
				})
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
	snapInit := waitSnap(t, sess, func(s Snapshot) bool {
		return len(s.AvailableModels) == 1 && len(s.AvailableModes) >= 5
	}, "codex model/list + collaborationMode/list")
	if !snapInit.SupportsFastMode {
		t.Fatalf("expected codex SupportsFastMode=true")
	}
	if err := sess.SetFastMode(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := sess.SetMode(ctx, "plan"); err != nil {
		t.Fatal(err)
	}
	if threads := sess.ListRemoteSessions(ctx); len(threads) != 1 || threads[0].SessionID != "thr-prev" {
		t.Fatalf("codex ListRemoteSessions = %+v, want thr-prev", threads)
	}
	_ = sess.SendPrompt(ctx, "refactor")
	if tier := <-fastTurnCh; tier != "fast" {
		t.Fatalf("expected codex turn/start serviceTier=fast, got %q", tier)
	}
	snap := waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateDone }, "codex turn completed")
	if snap.SessionID != "thr-1" || snap.Mode != "plan" || !snap.FastMode {
		t.Fatalf("unexpected codex state: id=%q mode=%q fast=%v", snap.SessionID, snap.Mode, snap.FastMode)
	}
	if used, win, pct := snap.EffectiveContextUsage(); used != 51600 || win != 258000 || pct != 20 {
		t.Fatalf("codex EffectiveContextUsage = (%d, %d, %d), want (51600, 258000, 20)", used, win, pct)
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

func TestRealPiRPCWhenRequested(t *testing.T) {
	if os.Getenv("GOTTA_REAL_PI") == "" {
		t.Skip("set GOTTA_REAL_PI=1 to run live pi --mode rpc verification")
	}
	det, ok := agentcli.ResolvePreset("pi")
	if !ok || !det.Installed {
		t.Skip("pi CLI not installed on this machine")
	}
	home, _ := os.UserHomeDir()
	var resumeFile string
	if home != "" {
		for _, ss := range scanPiSessions(filepath.Join(home, ".pi", "agent", "sessions"), 20) {
			if ss.MessageCount > 0 && ss.SessionFile != "" {
				resumeFile = ss.SessionFile
				break
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := NewSession(ctx, SessionOpts{
		Agent:           det.Preset,
		BinaryPath:      det.Path,
		TargetID:        "local",
		Cwd:             `E:\work\warp-go`,
		ResumeSessionID: resumeFile,
	})
	if err != nil {
		t.Fatalf("NewSession(pi rpc) failed: %v", err)
	}
	defer sess.Close()

	snap := waitSnap(t, sess, func(s Snapshot) bool {
		return len(s.AvailableModels) > 0 && len(s.AvailableCommands) > 0 && len(s.AvailableModes) > 0 && s.ContextWindow > 0 && (resumeFile == "" || len(s.Entries) > 0)
	}, "live pi metadata + modes + context + resumed history")
	if snap.SessionID == "" || snap.Usage.Model == "" || len(snap.AvailableModels) == 0 || len(snap.AvailableCommands) == 0 || snap.ContextWindow <= 0 {
		t.Fatalf("unexpected live pi snapshot: %+v", snap)
	}
	if resumeFile != "" && len(snap.Entries) == 0 {
		t.Fatalf("resumed %s but Entries stayed empty", resumeFile)
	}
	used, win, pct := snap.EffectiveContextUsage()
	t.Logf("LIVE PI RPC: id=%s model=%s mode=%s thinking=%s models=%d cmds=%d ctx=%d/%d (%d%%) entries=%d",
		snap.SessionID, snap.Usage.Model, snap.Mode, snap.ThinkingLevel, len(snap.AvailableModels), len(snap.AvailableCommands), used, win, pct, len(snap.Entries))

	// Also verify resuming a huge real session (>3 MB if present) returns history + models,
	// and resuming a nonexistent session fails cleanly instead of silently opening an empty pane.
	if home != "" {
		for _, ss := range scanPiSessions(filepath.Join(home, ".pi", "agent", "sessions"), 40) {
			if st, err := os.Stat(ss.SessionFile); err == nil && st.Size() > 3*1024*1024 {
				bigCtx, bigCancel := context.WithTimeout(context.Background(), 25*time.Second)
				bigSess, berr := NewSession(bigCtx, SessionOpts{
					Agent:           det.Preset,
					BinaryPath:      det.Path,
					TargetID:        "local",
					Cwd:             ss.Cwd,
					ResumeSessionID: ss.SessionFile,
				})
				bigCancel()
				if berr != nil {
					t.Fatalf("resume large session %s failed: %v", ss.SessionFile, berr)
				}
				bigSnap := waitSnap(t, bigSess, func(s Snapshot) bool {
					return len(s.AvailableModels) > 0 && len(s.Entries) > 0
				}, "large pi session models + history")
				bigSess.Close()
				t.Logf("LARGE LIVE PI RPC (%d KB): models=%d entries=%d", st.Size()/1024, len(bigSnap.AvailableModels), len(bigSnap.Entries))
				break
			}
		}
	}
	badCtx, badCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer badCancel()
	badSess, berr := NewSession(badCtx, SessionOpts{
		Agent:           det.Preset,
		BinaryPath:      det.Path,
		TargetID:        "local",
		Cwd:             `E:\work\warp-go`,
		ResumeSessionID: "00000000-0000-0000-0000-nonexistent",
	})
	if badSess != nil {
		badSess.Close()
	}
	if berr == nil {
		t.Fatalf("expected error when resuming nonexistent Pi session ID")
	}
	t.Logf("NONEXISTENT PI RESUME ERROR (expected): %v", berr)
}

func TestPiRPCLargeMessagesOver6MBAndEarlyExitError(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("pi")

	// 1. Over-6MB single-line get_messages response (>4MB bufio.Scanner cap) must succeed.
	bigText := strings.Repeat("x", 6*1024*1024+1024)
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			switch strVal(cmd, "type") {
			case "get_state":
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"command": "get_state",
					"success": true,
					"data":    map[string]any{"sessionId": "pi-big", "model": map[string]any{"id": "qwen4", "provider": "litellm"}},
				})
			case "get_available_models":
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"command": "get_available_models",
					"success": true,
					"data":    map[string]any{"models": []map[string]any{{"id": "qwen4", "provider": "litellm"}}},
				})
			case "get_messages":
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"command": "get_messages",
					"success": true,
					"data": map[string]any{
						"messages": []map[string]any{
							{"role": "user", "content": "large prompt"},
							{"role": "assistant", "content": bigText},
						},
					},
				})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{Agent: preset, Cwd: `D:\repo`})
	if err != nil {
		t.Fatalf("NewSessionWithTransport(big pi) failed: %v", err)
	}
	snap := waitSnap(t, sess, func(s Snapshot) bool {
		return len(s.AvailableModels) == 1 && len(s.Entries) == 2
	}, "over-6MB get_messages + models")
	sess.Close()
	if snap.Entries[0].Text != "large prompt" || len(snap.Entries[1].Text) < 6*1024*1024 {
		t.Fatalf("unexpected big history lengths: e0=%q len(e1)=%d", snap.Entries[0].Text, len(snap.Entries[1].Text))
	}

	// 2. Early EOF without answering init-state must return a startup error.
	ppErr := NewPipePair()
	go func() {
		_ = ppErr.ServerWriter.Close()
		_ = ppErr.ServerReader.Close()
	}()
	badCtx, badCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer badCancel()
	if bad, err := NewSessionWithTransport(badCtx, ppErr.Client, SessionOpts{Agent: preset, Cwd: `D:\repo`}); err == nil {
		if bad != nil {
			bad.Close()
		}
		t.Fatalf("expected startup error on immediate EOF before init-state response")
	}
}

func TestBuildHandoffContextAndTransparentFirstTurnInjection(t *testing.T) {
	// 1. Empty or system-only snapshots produce no noisy handoff block.
	if got := BuildHandoffContext(Snapshot{AgentName: "Pi"}); got != "" {
		t.Fatalf("expected empty handoff for empty snapshot, got %q", got)
	}
	if got := BuildHandoffContext(Snapshot{
		AgentName: "Pi",
		Entries:   []Entry{{ID: "s-1", Kind: EntrySystem, Text: "system notice only"}},
	}); got != "" {
		t.Fatalf("expected empty handoff for system-only snapshot, got %q", got)
	}

	// 2. Populated snapshot formats user, assistant, tool, and plan turns and trims oldest entries within rune budget.
	huge := strings.Repeat("A", 3500)
	prev := Snapshot{
		AgentID:   "pi",
		AgentName: "Pi",
		Cwd:       `E:\work\warp-go`,
		Entries: []Entry{
			{ID: "u-old0", Kind: EntryUser, Text: "OLD_TURN_SHOULD_TRIM " + huge},
			{ID: "a-old0", Kind: EntryAssistant, Text: "OLD_REPLY " + huge},
			{ID: "u-old1", Kind: EntryUser, Text: "OLD_TURN_1 " + huge},
			{ID: "a-old1", Kind: EntryAssistant, Text: "OLD_REPLY_1 " + huge},
			{ID: "u-old2", Kind: EntryUser, Text: "OLD_TURN_2 " + huge},
			{ID: "a-old2", Kind: EntryAssistant, Text: "OLD_REPLY_2 " + huge},
			{ID: "u-1", Kind: EntryUser, Text: "Check transport_windows.go"},
			{ID: "th-1", Kind: EntryThought, Text: "internal thought should stay out"},
			{ID: "tc-1", Kind: EntryToolCall, ToolName: "read_file", ToolStatus: "completed", ToolDetail: "internal/agentproto/transport_windows.go:1-64"},
			{ID: "pl-1", Kind: EntryPlan, PlanSteps: []PlanStep{{Title: "Patch wrapper", Status: "completed"}}},
			{ID: "a-1", Kind: EntryAssistant, Text: "Patched SpawnTransport for .cmd shims."},
		},
	}
	handoff := BuildHandoffContext(prev)
	if !strings.Contains(handoff, "<session-handoff>") || !strings.Contains(handoff, "transferred from Pi") {
		t.Fatalf("missing handoff header: %q", handoff)
	}
	if !strings.Contains(handoff, "Check transport_windows.go") || !strings.Contains(handoff, "Patched SpawnTransport") || !strings.Contains(handoff, "read_file [completed]") {
		t.Fatalf("missing recent turns in handoff: %q", handoff)
	}
	if strings.Contains(handoff, "internal thought should stay out") {
		t.Fatalf("thought entries must not bloat handoff context")
	}
	if !strings.Contains(handoff, "Earlier conversation turns omitted") {
		t.Fatalf("expected omission marker when huge old turns exceed budget")
	}
	if utf8.RuneCountInString(handoff) > 12000 {
		t.Fatalf("handoff exceeded rune budget: %d", utf8.RuneCountInString(handoff))
	}

	// 3. NewSessionWithTransport preserves prior entries + notice divider and injects handoff ONLY on first wire prompt.
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("pi")
	var mu sync.Mutex
	var wirePrompts []string
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			switch strVal(cmd, "type") {
			case "get_state":
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"command": "get_state",
					"success": true,
					"data":    map[string]any{"sessionId": "pi-handoff", "model": map[string]any{"id": "qwen4", "provider": "litellm"}},
				})
			case "get_available_models":
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"command": "get_available_models",
					"success": true,
					"data":    map[string]any{"models": []map[string]any{{"id": "qwen4", "provider": "litellm"}}},
				})
			case "get_messages":
				_ = wr.writeJSON(map[string]any{
					"id":      strVal(cmd, "id"),
					"type":    "response",
					"command": "get_messages",
					"success": true,
					"data":    map[string]any{"messages": []any{}},
				})
			case "prompt":
				mu.Lock()
				wirePrompts = append(wirePrompts, strVal(cmd, "message"))
				mu.Unlock()
				_ = wr.writeJSON(map[string]any{"type": "agent_start"})
				_ = wr.writeJSON(map[string]any{"type": "turn_end", "message": map[string]any{}})
				_ = wr.writeJSON(map[string]any{"type": "agent_settled"})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{
		Agent:          preset,
		TargetID:       "local",
		Cwd:            `E:\work\warp-go`,
		PriorEntries:   prev.Entries,
		HandoffContext: handoff,
		HandoffNotice:  "Switched from Claude Code to Pi — conversation context carried",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	snap := waitSnap(t, sess, func(s Snapshot) bool {
		return s.SessionID == "pi-handoff" && len(s.Entries) == len(prev.Entries)+1
	}, "handoff prior entries preserved")
	lastEnt := snap.Entries[len(snap.Entries)-1]
	if lastEnt.Kind != EntrySystem || !strings.Contains(lastEnt.Text, "Switched from Claude Code to Pi") {
		t.Fatalf("expected EntrySystem handoff notice, got %+v", lastEnt)
	}

	if err := sess.SendPrompt(ctx, "Now run go test"); err != nil {
		t.Fatal(err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool {
		mu.Lock()
		n := len(wirePrompts)
		mu.Unlock()
		return n == 1 && s.State == StateDone
	}, "first handoff prompt settled")

	// Clean UI entry, full handoff context on wire!
	firstUser := snap.Entries[len(snap.Entries)-1]
	if firstUser.Kind != EntryUser || firstUser.Text != "Now run go test" {
		t.Fatalf("expected clean EntryUser text, got %+v", firstUser)
	}

	if err := sess.SendPrompt(ctx, "Second turn message"); err != nil {
		t.Fatal(err)
	}
	waitSnap(t, sess, func(s Snapshot) bool {
		mu.Lock()
		n := len(wirePrompts)
		mu.Unlock()
		return n == 2
	}, "second wire prompt sent")

	mu.Lock()
	p1, p2 := wirePrompts[0], wirePrompts[1]
	mu.Unlock()
	if !strings.Contains(p1, "<session-handoff>") || !strings.HasSuffix(p1, "Now run go test") {
		t.Fatalf("first wire prompt missing transparent handoff: %q", p1)
	}
	if strings.Contains(p2, "<session-handoff>") || p2 != "Second turn message" {
		t.Fatalf("second wire prompt should NOT re-inject handoff, got %q", p2)
	}
}

func TestPosixCdExprExpandTildeAndAgentExecScript(t *testing.T) {
	if got := posixCdExpr("~"); got != `"$HOME"` {
		t.Fatalf("posixCdExpr(~) = %q, want %q", got, `"$HOME"`)
	}
	if got := posixCdExpr("~/llm"); got != `"$HOME/"'llm'` {
		t.Fatalf("posixCdExpr(~/llm) = %q", got)
	}
	if got := posixCdExpr("~/my dir/a'b"); got != `"$HOME/"'my dir/a'\''b'` {
		t.Fatalf("posixCdExpr(~/my dir/a'b) = %q", got)
	}
	if got := posixCdExpr("/opt/work"); got != `'/opt/work'` {
		t.Fatalf("posixCdExpr(/opt/work) = %q", got)
	}

	if got := ExpandPosixTilde("~/llm", "/home/wangs"); got != "/home/wangs/llm" {
		t.Fatalf("ExpandPosixTilde(~/llm) = %q", got)
	}
	if got := ExpandPosixTilde("~", "/home/wangs/"); got != "/home/wangs" {
		t.Fatalf("ExpandPosixTilde(~) = %q", got)
	}
	if got := ExpandPosixTilde("/var/log", "/home/wangs"); got != "/var/log" {
		t.Fatalf("ExpandPosixTilde(/var/log) = %q", got)
	}

	script := buildPosixAgentExecScript([]string{"opencode", "acp"}, "~/llm")
	// Interactive login-shell PATH is required for agents whose node runtime is
	// configured from .bashrc/.zshrc; sentinels + redirected stdio keep it quiet.
	for _, want := range []string{`"$SHELL" -lic`, `__GOTTA_P0__`, `</dev/null 2>/dev/null`, `"$HOME"/.local/share/pi-node`} {
		if !strings.Contains(script, want) {
			t.Fatalf("exec script missing safe interactive PATH probe %q: %s", want, script)
		}
	}
	if strings.Contains(script, `exec "$s" -lic`) {
		t.Fatalf("exec script must not run agent under interactive -lic shell: %s", script)
	}
	if !strings.Contains(script, `cd "$HOME/"'llm' && exec opencode acp`) {
		t.Fatalf("exec script missing tilde-expanded cd + exec: %s", script)
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

type failingStderrTransport struct {
	r      io.Reader
	w      io.WriteCloser
	stderr string
	waitFn func() error
}

func (f *failingStderrTransport) Reader() io.Reader  { return f.r }
func (f *failingStderrTransport) Writer() io.Writer  { return f.w }
func (f *failingStderrTransport) Close() error       { return nil }
func (f *failingStderrTransport) Wait() error        { return f.waitFn() }
func (f *failingStderrTransport) StderrTail() string { return f.stderr }

func TestACPTransportClosedSurfacesStderr(t *testing.T) {
	preset, _ := agentcli.FindPreset("opencode")
	tr := &failingStderrTransport{
		r:      strings.NewReader(""),
		w:      nopWriteCloser{io.Discard},
		stderr: "sh: 1: cd: can't cd to ~/llm",
		waitFn: func() error { return errors.New("exit status 2") },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := NewSessionWithTransport(ctx, tr, SessionOpts{
		Agent:    preset,
		TargetID: "ssh:dgx-head",
		Cwd:      "~/llm",
	})
	if err == nil || !strings.Contains(err.Error(), "sh: 1: cd: can't cd to ~/llm") {
		t.Fatalf("expected stderr detail surfaced in error, got: %v", err)
	}
}

type fakeSSHStarter struct {
	script string
}

func (f *fakeSSHStarter) StartExec(script string) (io.WriteCloser, io.Reader, io.Reader, func() error, func() error, error) {
	f.script = script
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	errR := strings.NewReader("")
	go func() {
		sc := bufio.NewScanner(c2sR)
		wr := &lineWriter{w: s2cW}
		for sc.Scan() {
			var req rpcEnvelope
			if json.Unmarshal(sc.Bytes(), &req) != nil {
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
					"result": map[string]any{
						"sessionId": "ssh-acp-1",
						"models": map[string]any{
							"availableModels": []map[string]any{
								{"modelId": "opencode/deepseek-v4.1-flash-free", "name": "OpenCode / DeepSeek V4.1 Flash"},
							},
							"currentModelId": "opencode/deepseek-v4.1-flash-free",
						},
					},
				})
			}
		}
		_ = s2cW.Close()
	}()
	closeFn := func() error {
		_ = c2sW.Close()
		_ = s2cR.Close()
		return nil
	}
	return c2sW, s2cR, errR, func() error { return nil }, closeFn, nil
}

func TestSpawnTransportUsesInjectedSSHStarter(t *testing.T) {
	preset, _ := agentcli.FindPreset("opencode")
	fs := &fakeSSHStarter{}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := NewSession(ctx, SessionOpts{
		Agent:      preset,
		TargetID:   "ssh:dgx-head",
		Cwd:        "~/llm",
		SSHStarter: fs,
	})
	if err != nil {
		t.Fatalf("NewSession over SSHStarter failed: %v (script=%q)", err, fs.script)
	}
	defer sess.Close()
	if !strings.Contains(fs.script, `sh -c `) || !strings.Contains(fs.script, `"$HOME/"`) || !strings.Contains(fs.script, `llm`) {
		t.Fatalf("unexpected SSH StartExec script: %q", fs.script)
	}
	snap := waitSnap(t, sess, func(s Snapshot) bool {
		return s.SessionID == "ssh-acp-1" && len(s.AvailableModels) == 1
	}, "ssh acp metadata")
	if snap.Usage.Model != "opencode/deepseek-v4.1-flash-free" {
		t.Fatalf("unexpected model over SSH ACP: %q", snap.Usage.Model)
	}
}

func TestLiveSSHOpencodeACPWhenRequested(t *testing.T) {
	host := strings.TrimSpace(os.Getenv("GOTTA_REAL_SSH_HOST"))
	if host == "" {
		t.Skip("set GOTTA_REAL_SSH_HOST=<alias> to run live SSH ACP integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	sc := sshconn.NewClient(host, "", nil)
	if err := sc.Dial(ctx, nil); err != nil {
		t.Fatalf("ssh Dial(%s) failed: %v", host, err)
	}
	defer sc.Close()

	home, err := sc.Home()
	if err != nil {
		t.Fatalf("ssh Home(%s) failed: %v", host, err)
	}
	cwd := ExpandPosixTilde("~/llm", home)
	agentID := strings.TrimSpace(os.Getenv("GOTTA_REAL_SSH_AGENT"))
	if agentID == "" {
		agentID = "opencode"
	}
	preset, ok := agentcli.FindPreset(agentID)
	if !ok {
		t.Fatalf("unknown GOTTA_REAL_SSH_AGENT %q", agentID)
	}
	sess, err := NewSession(ctx, SessionOpts{
		Agent:      preset,
		TargetID:   "ssh:" + host,
		Cwd:        cwd,
		SSHStarter: sc,
	})
	if err != nil {
		t.Fatalf("live SSH NewSession(%s, %s) failed: %v", host, cwd, err)
	}
	defer sess.Close()

	snap := waitSnap(t, sess, func(s Snapshot) bool {
		return s.SessionID != "" && s.State == StateIdle
	}, "live SSH opencode session/new")
	t.Logf("LIVE SSH %s: host=%s cwd=%s sid=%s model=%s models=%d cmds=%d",
		agentID, host, cwd, snap.SessionID, snap.Usage.Model, len(snap.AvailableModels), len(snap.AvailableCommands))
}

func TestThinkingClearsStaleToolActivity(t *testing.T) {
	sess := NewDemoSession(Snapshot{
		AgentID:  "pi",
		Protocol: "pi-rpc",
		State:    StateIdle,
	})
	sess.applyEvent(Event{Kind: "user_text", Text: "run test"})
	sess.applyEvent(Event{Kind: "tool_start", ToolID: "t1", ToolName: "bash", ToolStatus: "running"})
	if act := sess.Snapshot().Activity; act != "bash" {
		t.Fatalf("after tool_start, Activity = %q, want bash", act)
	}
	// While bash is running, thought_delta must NOT clobber the active tool indicator.
	sess.applyEvent(Event{Kind: "thought_delta", Text: "waiting for bash..."})
	if act := sess.Snapshot().Activity; act != "bash" {
		t.Fatalf("while tool running, Activity = %q, want bash", act)
	}
	// Once tool_end finishes (even with empty ToolStatus), Activity must clear so thinking/responding can take over.
	sess.applyEvent(Event{Kind: "tool_end", ToolID: "t1", ToolName: "bash"})
	if act := sess.Snapshot().Activity; act != "" {
		t.Fatalf("after tool_end, Activity = %q, want empty", act)
	}
	sess.applyEvent(Event{Kind: "thought_delta", Text: "analyzing output..."})
	if act := sess.Snapshot().Activity; act != "__thinking__" {
		t.Fatalf("after thought_delta post-tool_end, Activity = %q, want __thinking__", act)
	}
	sess.applyEvent(Event{Kind: "text_delta", Text: "All good."})
	if act := sess.Snapshot().Activity; act != "__responding__" {
		t.Fatalf("after text_delta, Activity = %q, want __responding__", act)
	}
	sess.applyEvent(Event{Kind: "turn_done"})
	if snap := sess.Snapshot(); snap.Activity != "" || snap.State != StateDone {
		t.Fatalf("after turn_done, state=%s activity=%q", snap.State, snap.Activity)
	}
}

func TestMultimodalSendPromptWithImagesAcrossDrivers(t *testing.T) {
	img := ImageBlock{
		Alt:        "screen.png",
		MIMEType:   "image/png",
		Path:       `/tmp/gotta-paste/screen.png`,
		DataBase64: "iVBORw0KGgo=",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	// 1. ACP multimodal prompt
	t.Run("ACP", func(t *testing.T) {
		pp := NewPipePair()
		preset, _ := agentcli.FindPreset("agy")
		gotPrompt := make(chan []any, 1)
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
					_ = wr.writeJSON(map[string]any{
						"id": env.ID,
						"result": map[string]any{
							"protocolVersion": 1,
							"agentCapabilities": map[string]any{
								"promptCapabilities": map[string]any{"image": true},
							},
						},
					})
				case "session/new":
					_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{"sessionId": "acp-mm-1"}})
				case "session/prompt":
					var p map[string]any
					_ = json.Unmarshal(env.Params, &p)
					arr, _ := p["prompt"].([]any)
					gotPrompt <- arr
					_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{"stopReason": "end_turn"}})
				}
			}
		}()
		sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{Agent: preset, Cwd: `D:\repo`})
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		waitSnap(t, sess, func(s Snapshot) bool { return s.SessionID == "acp-mm-1" }, "acp ready")
		if err := sess.SendPromptWithAttachments(ctx, "inspect image", []ImageBlock{img}); err != nil {
			t.Fatal(err)
		}
		arr := <-gotPrompt
		if len(arr) != 2 {
			t.Fatalf("acp multimodal prompt len = %d, want 2: %+v", len(arr), arr)
		}
		if b0, _ := arr[0].(map[string]any); strVal(b0, "type") != "image" || strVal(b0, "data") != img.DataBase64 {
			t.Fatalf("acp image block = %+v", b0)
		}
		if b1, _ := arr[1].(map[string]any); strVal(b1, "type") != "text" || strVal(b1, "text") != "inspect image" {
			t.Fatalf("acp text block = %+v", b1)
		}
	})

	// 2. Pi RPC multimodal prompt + SupportsApproval == false
	t.Run("PiRPC", func(t *testing.T) {
		pp := NewPipePair()
		preset, _ := agentcli.FindPreset("pi")
		gotMsg := make(chan map[string]any, 1)
		go func() {
			sc := bufio.NewScanner(pp.ServerReader)
			wr := &lineWriter{w: pp.ServerWriter}
			for sc.Scan() {
				var m map[string]any
				if json.Unmarshal(sc.Bytes(), &m) != nil {
					continue
				}
				switch strVal(m, "type") {
				case "get_state":
					_ = wr.writeJSON(map[string]any{"id": m["id"], "type": "response", "command": "get_state", "success": true, "data": map[string]any{"sessionId": "pi-mm-1"}})
				case "get_available_models", "get_commands":
					_ = wr.writeJSON(map[string]any{"id": m["id"], "type": "response", "command": strVal(m, "type"), "success": true, "data": map[string]any{}})
				case "prompt":
					gotMsg <- m
					_ = wr.writeJSON(map[string]any{"type": "agent_end"})
				}
			}
		}()
		sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{Agent: preset, Cwd: `D:\repo`})
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		snap := waitSnap(t, sess, func(s Snapshot) bool { return s.SessionID == "pi-mm-1" }, "pi ready")
		if snap.SupportsApproval {
			t.Fatalf("expected Pi SupportsApproval == false")
		}
		if err := sess.SendPromptWithAttachments(ctx, "what is this", []ImageBlock{img}); err != nil {
			t.Fatal(err)
		}
		m := <-gotMsg
		imgs, _ := m["images"].([]any)
		if strVal(m, "message") != "what is this" || len(imgs) != 1 {
			t.Fatalf("pi multimodal payload = %+v", m)
		}
	})

	// 3. Claude Stream-JSON multimodal prompt
	t.Run("ClaudeStream", func(t *testing.T) {
		pp := NewPipePair()
		preset, _ := agentcli.FindPreset("claude")
		gotMsg := make(chan map[string]any, 1)
		go func() {
			sc := bufio.NewScanner(pp.ServerReader)
			wr := &lineWriter{w: pp.ServerWriter}
			for sc.Scan() {
				var m map[string]any
				if json.Unmarshal(sc.Bytes(), &m) != nil {
					continue
				}
				if strVal(m, "type") == "user" {
					gotMsg <- m
					_ = wr.writeJSON(map[string]any{"type": "result", "usage": map[string]any{"input_tokens": 10, "output_tokens": 2}})
				}
			}
		}()
		sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{Agent: preset, Cwd: `D:\repo`})
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		if err := sess.SendPromptWithAttachments(ctx, "check screenshot", []ImageBlock{img}); err != nil {
			t.Fatal(err)
		}
		m := <-gotMsg
		msg := mapVal(m, "message")
		content, _ := msg["content"].([]any)
		if len(content) != 2 {
			t.Fatalf("claude multimodal content len = %d, want 2: %+v", len(content), msg)
		}
	})

	// 4. Codex App-Server multimodal prompt
	t.Run("CodexRPC", func(t *testing.T) {
		pp := NewPipePair()
		preset, _ := agentcli.FindPreset("codex")
		gotInput := make(chan []any, 1)
		go func() {
			sc := bufio.NewScanner(pp.ServerReader)
			wr := &lineWriter{w: pp.ServerWriter}
			for sc.Scan() {
				var env rpcEnvelope
				if json.Unmarshal(sc.Bytes(), &env) != nil {
					continue
				}
				switch env.Method {
				case "initialize", "thread/start", "model/list", "collaborationMode/list", "thread/list":
					res := map[string]any{}
					if env.Method == "thread/start" {
						res = map[string]any{"thread": map[string]any{"id": "thr-mm"}}
					}
					_ = wr.writeJSON(map[string]any{"id": env.ID, "result": res})
				case "turn/start":
					var p map[string]any
					_ = json.Unmarshal(env.Params, &p)
					in, _ := p["input"].([]any)
					gotInput <- in
					_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{"turn": map[string]any{"id": "t-1"}}})
					_ = wr.writeJSON(map[string]any{"method": "turn/completed", "params": map[string]any{}})
				}
			}
		}()
		sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{Agent: preset, Cwd: `D:\repo`})
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		waitSnap(t, sess, func(s Snapshot) bool { return s.SessionID == "thr-mm" }, "codex ready")
		if err := sess.SendPromptWithAttachments(ctx, "fix bug", []ImageBlock{img}); err != nil {
			t.Fatal(err)
		}
		in := <-gotInput
		if len(in) != 2 {
			t.Fatalf("codex multimodal input len = %d, want 2: %+v", len(in), in)
		}
		if b0, _ := in[0].(map[string]any); strVal(b0, "type") != "image" || !strings.HasPrefix(strVal(b0, "url"), "data:image/png;base64,") {
			t.Fatalf("codex image input = %+v", b0)
		}
	})
}

func TestACPSetModelRefreshesConfigOptionsAndNoBogusThoughtLevelFallback(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("opencode")

	seenConfigIDs := make(chan string, 8)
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
				_ = wr.writeJSON(map[string]any{
					"id": env.ID,
					"result": map[string]any{
						"protocolVersion": 1,
					},
				})
			case "session/new":
				_ = wr.writeJSON(map[string]any{
					"id": env.ID,
					"result": map[string]any{
						"sessionId": "oc-acp-1",
						"configOptions": []map[string]any{
							{
								"id":           "model",
								"category":     "model",
								"currentValue": "google-ai-plan/gemini-4-hydrogen",
								"options": []map[string]any{
									{"value": "google-ai-plan/gemini-4-hydrogen", "name": "Gemini 4 Hydrogen"},
									{"value": "opencode/deepseek-v4.1-flash-free", "name": "DeepSeek V4.1 Flash"},
									{"value": "opencode/big-pickle", "name": "Big Pickle"},
								},
							},
							{
								"id":           "effort",
								"category":     "thought_level",
								"currentValue": "default",
								"options": []map[string]any{
									{"value": "low", "name": "Low"},
									{"value": "medium", "name": "Medium"},
									{"value": "high", "name": "High"},
									{"value": "xhigh", "name": "Xhigh"},
									{"value": "default", "name": "Default"},
								},
							},
						},
					},
				})
			case "session/set_config_option":
				var p map[string]any
				_ = json.Unmarshal(env.Params, &p)
				cid := strVal(p, "configId")
				val := strVal(p, "value")
				seenConfigIDs <- cid + "=" + val
				switch cid {
				case "model":
					if val == "opencode/deepseek-v4.1-flash-free" {
						_ = wr.writeJSON(map[string]any{
							"id": env.ID,
							"result": map[string]any{
								"configOptions": []map[string]any{
									{"id": "model", "category": "model", "currentValue": val},
									{
										"id":           "effort",
										"category":     "thought_level",
										"currentValue": "default",
										"options": []map[string]any{
											{"value": "low", "name": "Low"},
											{"value": "high", "name": "High"},
											{"value": "max", "name": "Max"},
											{"value": "default", "name": "Default"},
										},
									},
								},
							},
						})
					} else if val == "opencode/big-pickle" {
						_ = wr.writeJSON(map[string]any{
							"id": env.ID,
							"result": map[string]any{
								"configOptions": []map[string]any{
									{"id": "model", "category": "model", "currentValue": val},
								},
							},
						})
					}
				case "effort":
					if val == "invalid" {
						_ = wr.writeJSON(map[string]any{
							"id":    env.ID,
							"error": map[string]any{"code": -32602, "message": "Invalid params: effort not found: invalid"},
						})
					} else {
						_ = wr.writeJSON(map[string]any{
							"id": env.ID,
							"result": map[string]any{
								"configOptions": []map[string]any{
									{"id": "effort", "category": "thought_level", "currentValue": val},
								},
							},
						})
					}
				default:
					_ = wr.writeJSON(map[string]any{
						"id":    env.ID,
						"error": map[string]any{"code": -32602, "message": "Invalid params: unknown config option: " + cid},
					})
				}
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
	snap := waitSnap(t, sess, func(s Snapshot) bool { return s.SessionID == "oc-acp-1" && len(s.AvailableThinking) == 5 }, "initial acp configOptions")

	// Switching to DeepSeek refreshes AvailableThinking from set_config_option response.
	if err := sess.SetModel(ctx, "opencode/deepseek-v4.1-flash-free"); err != nil {
		t.Fatal(err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool {
		return s.Usage.Model == "opencode/deepseek-v4.1-flash-free" && len(s.AvailableThinking) == 4
	}, "deepseek effort refresh")
	if strings.Join(snap.AvailableThinking, ",") != "low,high,max,default" {
		t.Fatalf("unexpected deepseek thinking options: %v", snap.AvailableThinking)
	}

	// Setting valid effort uses configId=effort and updates ThinkingLevel.
	if err := sess.SetThinking(ctx, "high"); err != nil {
		t.Fatal(err)
	}
	if s := sess.Snapshot(); s.ThinkingLevel != "high" {
		t.Fatalf("ThinkingLevel = %q, want high", s.ThinkingLevel)
	}

	// Server error must fail cleanly WITHOUT falling back to bogus "thought_level", and must roll back ThinkingLevel.
	if err := sess.SetThinking(ctx, "invalid"); err == nil {
		t.Fatalf("expected error on invalid effort")
	}
	if s := sess.Snapshot(); s.ThinkingLevel != "high" {
		t.Fatalf("expected ThinkingLevel rollback to high, got %q", s.ThinkingLevel)
	}

	// Switching to a model with no effort option clears AvailableThinking and rejects SetThinking locally without calling wire.
	if err := sess.SetModel(ctx, "opencode/big-pickle"); err != nil {
		t.Fatal(err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool {
		return s.Usage.Model == "opencode/big-pickle" && len(s.AvailableThinking) == 0 && s.ThinkingLevel == ""
	}, "clear thinking on non-reasoning model")
	if err := sess.SetThinking(ctx, "low"); err == nil {
		t.Fatalf("expected SetThinking error when model advertises no thought option")
	}

	close(seenConfigIDs)
	for entry := range seenConfigIDs {
		if strings.HasPrefix(entry, "thought_level=") {
			t.Fatalf("bogus configId 'thought_level' was sent: %s", entry)
		}
	}
}

type customRegDriver struct {
	wr   *lineWriter
	emit func(Event)
}

func (d *customRegDriver) Name() string { return "Custom Proto" }
func (d *customRegDriver) Capabilities() Capabilities {
	return Capabilities{
		Permission:      PermissionUnifiedMode,
		Models:          true,
		Thinking:        true,
		Modes:           true,
		FastMode:        true,
		MultimodalImage: true,
		Compact:         true,
		Clear:           true,
		Resume:          true,
	}
}
func (d *customRegDriver) Start(_ context.Context, tr Transport, _ SessionOpts, emit func(Event)) error {
	d.wr = &lineWriter{w: tr.Writer()}
	d.emit = emit
	emit(Event{Kind: "session_id", SessionID: "custom-1"})
	emit(Event{Kind: "state", State: StateIdle})
	return nil
}
func (d *customRegDriver) SendPrompt(_ context.Context, text string) error {
	return d.wr.writeJSON(map[string]any{"prompt": text})
}
func (d *customRegDriver) RespondApproval(context.Context, string, string, bool) error { return nil }
func (d *customRegDriver) Cancel(context.Context) error                                { return nil }
func (d *customRegDriver) Close() error                                                { return nil }

func TestProtocolRegistryCustomDriverAndScanner(t *testing.T) {
	const protoID = "custom-test-rpc"
	const agentID = "custom-test-agent"
	RegisterProtocol(ProtocolSpec{
		ID:    protoID,
		Badge: "Custom Proto",
		Capabilities: Capabilities{
			Permission: PermissionUnifiedMode,
			FastMode:   true,
			Compact:    true,
		},
		NewDriver: func() Driver { return &customRegDriver{} },
	})
	agentcli.RegisterPreset(agentcli.Preset{
		ID:             agentID,
		Name:           "Custom Agent",
		Aliases:        []string{"custom-alias"},
		Binaries:       []string{"custom-bin"},
		StructuredMode: protoID,
		StructuredArgs: []string{"--serve"},
		StructuredFlags: agentcli.CLIFlags{
			ModelFlag:    "--m",
			ThinkingFlag: "--t",
		},
	})
	RegisterSessionScanner(agentID, func(home string) []SavedSession {
		return []SavedSession{{
			AgentID:      agentID,
			SessionID:    "scan-sess-1",
			Title:        "Scanned custom session",
			MessageCount: 2,
			UpdatedAt:    time.Now(),
		}}
	})

	pre, ok := agentcli.FindPreset("custom-alias")
	if !ok || pre.ID != agentID {
		t.Fatalf("FindPreset alias failed: ok=%v pre=%+v", ok, pre)
	}
	if b := ProtocolBadge(protoID); b != "Custom Proto" {
		t.Fatalf("ProtocolBadge = %q, want Custom Proto", b)
	}
	argv := BuildStructuredCommand(SessionOpts{Agent: pre, Model: "m1", ThinkingLevel: "high"})
	if strings.Join(argv, " ") != "custom-bin --serve --m m1 --t high" {
		t.Fatalf("BuildStructuredCommand = %v", argv)
	}

	pp := NewPipePair()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{Agent: pre, Cwd: `D:\repo`})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	snap := waitSnap(t, sess, func(s Snapshot) bool { return s.SessionID == "custom-1" }, "custom session ready")
	caps := snap.EffectiveCapabilities()
	if caps.Permission != PermissionUnifiedMode || !caps.FastMode || !snap.SupportsApproval {
		t.Fatalf("custom session capabilities = %+v (SupportsApproval=%v)", caps, snap.SupportsApproval)
	}

	hs := NewHistoryStore("")
	found := hs.listWithHomeOpts(agentID, "local", `D:\repo`, t.TempDir(), "", false, 10)
	if len(found) != 1 || found[0].SessionID != "scan-sess-1" {
		t.Fatalf("custom scanner missing from HistoryStore: %+v", found)
	}
}

func TestLiveLocalOpencodeACPWhenRequested(t *testing.T) {
	if strings.TrimSpace(os.Getenv("GOTTA_REAL_OPENCODE")) == "" {
		t.Skip("set GOTTA_REAL_OPENCODE=1 to run live opencode ACP verification")
	}
	preset, _ := agentcli.FindPreset("opencode")
	det, _ := agentcli.ResolvePreset(preset.ID)
	if !det.Installed {
		t.Skip("opencode binary not installed on host")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := NewSession(ctx, SessionOpts{
		Agent:      preset,
		BinaryPath: det.Path,
		TargetID:   "local",
		Cwd:        `E:\work\warp-go`,
	})
	if err != nil {
		t.Fatalf("live opencode NewSession failed: %v", err)
	}
	defer sess.Close()
	snap := waitSnap(t, sess, func(s Snapshot) bool {
		return s.SessionID != "" && len(s.AvailableModels) > 0
	}, "live opencode ready")
	if err := sess.SetModel(ctx, "opencode/deepseek-v4.1-flash-free"); err != nil {
		t.Fatalf("live opencode SetModel(deepseek) failed: %v", err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool {
		return s.Usage.Model == "opencode/deepseek-v4.1-flash-free" && len(s.AvailableThinking) > 0
	}, "live opencode deepseek effort refresh")
	if err := sess.SetThinking(ctx, "high"); err != nil {
		t.Fatalf("live opencode SetThinking(high) failed: %v", err)
	}
	if s := sess.Snapshot(); s.Err != "" || s.ThinkingLevel != "high" {
		t.Fatalf("unexpected error or thinking level after SetThinking(high): err=%q lvl=%q", s.Err, s.ThinkingLevel)
	}
	if err := sess.SetModel(ctx, "opencode/big-pickle"); err != nil {
		t.Fatalf("live opencode SetModel(big-pickle) failed: %v", err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool {
		return s.Usage.Model == "opencode/big-pickle" && len(s.AvailableThinking) == 0
	}, "live opencode big-pickle clear thinking")
	t.Logf("LIVE OPENCODE ACP VERIFIED: sid=%s finalModel=%s entries=%d", snap.SessionID, snap.Usage.Model, len(snap.Entries))
}

func TestACPBusySendQueuesAndFlushesSequentially(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("opencode")

	releaseFirst := make(chan struct{})
	var mu sync.Mutex
	var inFlight int
	var overlapErr bool
	var prompts []string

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
				_ = wr.writeJSON(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				_ = wr.writeJSON(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{"sessionId": "acp-q-1"}})
			case "session/prompt":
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
				mu.Lock()
				if inFlight > 0 {
					overlapErr = true
				}
				inFlight++
				prompts = append(prompts, txt)
				n := len(prompts)
				mu.Unlock()

				if n == 1 {
					<-releaseFirst
				}
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": "reply:" + txt},
						},
					},
				})
				mu.Lock()
				inFlight--
				mu.Unlock()
				_ = wr.writeJSON(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": map[string]any{"stopReason": "end_turn"}})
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
	waitSnap(t, sess, func(s Snapshot) bool { return s.SessionID == "acp-q-1" }, "acp ready")

	if err := sess.SendPromptWithOptions(ctx, "first", nil, true); err != nil {
		t.Fatal(err)
	}
	// Even with steer=true, ACP does not support steer so the 2nd prompt must queue locally.
	if err := sess.SendPromptWithOptions(ctx, "second", nil, true); err != nil {
		t.Fatal(err)
	}
	snap := sess.Snapshot()
	if len(snap.QueuedPrompts) != 1 || snap.QueuedPrompts[0].Text != "second" {
		t.Fatalf("expected 'second' queued while first is running, got %+v", snap.QueuedPrompts)
	}

	close(releaseFirst)
	snap = waitSnap(t, sess, func(s Snapshot) bool {
		return s.State == StateDone && len(s.QueuedPrompts) == 0 && strings.Contains(s.Entries[len(s.Entries)-1].Text, "reply:second")
	}, "second queued prompt auto-flushed and completed")

	mu.Lock()
	defer mu.Unlock()
	if overlapErr {
		t.Fatalf("ACP server received overlapping session/prompt calls")
	}
	if strings.Join(prompts, ",") != "first,second" {
		t.Fatalf("ACP prompts = %v, want [first second]", prompts)
	}
}

func TestPiBusySendSteerVsQueue(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("pi")

	releaseFirst := make(chan struct{})
	gotSteer := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			switch strVal(cmd, "type") {
			case "get_state":
				_ = wr.writeJSON(map[string]any{"id": cmd["id"], "type": "response", "command": "get_state", "success": true, "data": map[string]any{"sessionId": "pi-st-1"}})
			case "get_available_models", "get_commands", "get_messages", "get_session_stats":
				_ = wr.writeJSON(map[string]any{"id": cmd["id"], "type": "response", "command": strVal(cmd, "type"), "success": true, "data": map[string]any{}})
			case "prompt":
				_ = wr.writeJSON(map[string]any{"type": "agent_start"})
				go func() {
					<-releaseFirst
					_ = wr.writeJSON(map[string]any{"type": "agent_settled"})
				}()
			case "steer":
				gotSteer <- strVal(cmd, "message")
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
	waitSnap(t, sess, func(s Snapshot) bool { return s.SessionID == "pi-st-1" }, "pi ready")

	if err := sess.SendPromptWithOptions(ctx, "initial", nil, false); err != nil {
		t.Fatal(err)
	}
	// Steer=true on Pi sends "steer" immediately without queueing.
	if err := sess.SendPromptWithOptions(ctx, "change direction", nil, true); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-gotSteer:
		if msg != "change direction" {
			t.Fatalf("steer message = %q, want 'change direction'", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for pi steer command")
	}
	if len(sess.Snapshot().QueuedPrompts) != 0 {
		t.Fatalf("steer should not leave local queued prompts: %+v", sess.Snapshot().QueuedPrompts)
	}
	close(releaseFirst)
}

type startingMockDriver struct {
	mu   sync.Mutex
	sent []string
	emit func(Event)
}

func (d *startingMockDriver) Name() string { return "mock-starting" }
func (d *startingMockDriver) Start(_ context.Context, _ Transport, _ SessionOpts, emit func(Event)) error {
	d.mu.Lock()
	d.emit = emit
	d.mu.Unlock()
	return nil
}
func (d *startingMockDriver) SendPrompt(_ context.Context, text string) error {
	d.mu.Lock()
	d.sent = append(d.sent, text)
	d.mu.Unlock()
	return nil
}
func (d *startingMockDriver) RespondApproval(context.Context, string, string, bool) error { return nil }
func (d *startingMockDriver) Cancel(context.Context) error                                { return nil }
func (d *startingMockDriver) Close() error                                                { return nil }

func TestSessionStateStartingQueuesAndFlushesOnIdle(t *testing.T) {
	drv := &startingMockDriver{}
	s := &Session{
		driver:  drv,
		toolIdx: map[string]int{},
		snap: Snapshot{
			AgentID: "mock",
			State:   StateStarting,
		},
	}
	if err := s.SendPromptWithOptions(context.Background(), "queued during start", nil, false); err != nil {
		t.Fatal(err)
	}
	if qp := s.Snapshot().QueuedPrompts; len(qp) != 1 || qp[0].Text != "queued during start" {
		t.Fatalf("expected prompt queued while StateStarting, got %+v", qp)
	}
	s.applyEvent(Event{Kind: "state", State: StateIdle})
	waitSnap(t, s, func(sn Snapshot) bool {
		drv.mu.Lock()
		n := len(drv.sent)
		drv.mu.Unlock()
		return len(sn.QueuedPrompts) == 0 && sn.State == StateWorking && n == 1
	}, "queued prompt flushed when StateStarting->StateIdle")
	drv.mu.Lock()
	defer drv.mu.Unlock()
	if len(drv.sent) != 1 || drv.sent[0] != "queued during start" {
		t.Fatalf("sent = %v, want [queued during start]", drv.sent)
	}
}

func TestPiPromptErrorResetsActiveTurn(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("pi")

	prompts := make(chan string, 4)
	call := 0
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			typ := strVal(cmd, "type")
			id := strVal(cmd, "id")
			switch typ {
			case "get_state":
				_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": "get_state", "success": true, "data": map[string]any{"sessionId": "pi-err-1"}})
			case "get_available_models", "get_commands", "get_messages", "get_session_stats":
				_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{}})
			case "prompt":
				call++
				prompts <- strVal(cmd, "message")
				if call == 1 {
					_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": "prompt", "success": false, "error": "rate limited"})
				} else {
					_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true})
					_ = wr.writeJSON(map[string]any{"type": "agent_start"})
					_ = wr.writeJSON(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "recovered"}})
					_ = wr.writeJSON(map[string]any{"type": "agent_end"})
				}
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

	if err := sess.SendPrompt(ctx, "first fail"); err != nil {
		t.Fatal(err)
	}
	<-prompts
	waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateError }, "pi prompt error")

	// Next prompt must dispatch directly instead of getting stuck in queue.
	if err := sess.SendPrompt(ctx, "second ok"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-prompts:
		if got != "second ok" {
			t.Fatalf("2nd prompt = %q, want 'second ok'", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("2nd prompt stayed stuck in queue after prompt error")
	}
	waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateDone }, "pi recovered")
}

func TestLivePiRPCIntegration(t *testing.T) {
	det, _ := agentcli.ResolvePreset("pi")
	if !det.Installed || det.Path == "" {
		t.Skip("pi binary not found in PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	cwd, err := os.Getwd()
	if err != nil {
		cwd = t.TempDir()
	}
	sess, err := NewSession(ctx, SessionOpts{
		Agent:      det.Preset,
		BinaryPath: det.Path,
		TargetID:   "local",
		Cwd:        cwd,
	})
	if err != nil {
		t.Fatalf("NewSession(pi --mode rpc): %v", err)
	}
	defer sess.Close()

	snap := sess.Snapshot()
	if snap.State != StateIdle && snap.State != StateWorking {
		t.Fatalf("unexpected initial state after pi Start: %s (err=%q)", snap.State, snap.Err)
	}
	// Wait briefly for init-models and prefer fast glm-5.3-flash with minimal thinking if available.
	for i := 0; i < 20 && len(sess.Snapshot().AvailableModels) == 0; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	for _, mo := range sess.Snapshot().AvailableModels {
		if strings.EqualFold(mo.ID, "litellm/glm-5.3-flash") {
			_ = sess.SetModel(ctx, "litellm/glm-5.3-flash")
			_ = sess.SetThinking(ctx, "minimal")
			waitSnap(t, sess, func(s Snapshot) bool {
				return strings.EqualFold(s.Usage.Model, "litellm/glm-5.3-flash")
			}, "pi set model glm-5.3-flash")
			break
		}
	}
	if err := sess.SendPromptWithOptions(ctx, "Reply with only the word OK.", nil, false); err != nil {
		t.Fatalf("SendPromptWithOptions: %v", err)
	}

	deadline := time.Now().Add(35 * time.Second)
	for time.Now().Before(deadline) {
		snap = sess.Snapshot()
		if snap.State == StateDone || snap.State == StateIdle {
			if len(snap.Entries) >= 2 {
				break
			}
		}
		if snap.State == StateError || snap.State == StateExited {
			errLow := strings.ToLower(snap.Err)
			if os.Getenv("GOTTA_LIVE_LLM") != "1" && (strings.Contains(errLow, "429") ||
				strings.Contains(errLow, "500") ||
				strings.Contains(errLow, "502") ||
				strings.Contains(errLow, "503") ||
				strings.Contains(errLow, "cooldown") ||
				strings.Contains(errLow, "internalservererror") ||
				strings.Contains(errLow, "connection error") ||
				strings.Contains(errLow, "rate limit")) {
				t.Skipf("skipping live LLM assertion on transient upstream provider error (set GOTTA_LIVE_LLM=1 to enforce): %s", snap.Err)
			}
			t.Fatalf("pi session entered %s: err=%q entries=%+v", snap.State, snap.Err, snap.Entries)
		}
		time.Sleep(50 * time.Millisecond)
	}
	snap = sess.Snapshot()
	if snap.State != StateDone && snap.State != StateIdle {
		t.Fatalf("timed out waiting for pi turn completion; state=%s entries=%+v", snap.State, snap.Entries)
	}
	var gotAssistant bool
	for _, ent := range snap.Entries {
		if ent.Kind == EntryAssistant && strings.TrimSpace(ent.Text) != "" {
			gotAssistant = true
			t.Logf("live pi reply: %q", strings.TrimSpace(ent.Text))
		}
	}
	if !gotAssistant {
		t.Fatalf("expected non-empty assistant entry from live pi RPC, entries=%+v", snap.Entries)
	}
}

func TestPiQueuedTurnIgnoresDuplicateAgentSettledAndSurfacesTurnError(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("pi")

	prompts := make(chan string, 4)
	releaseSecond := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		call := 0
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			typ := strVal(cmd, "type")
			id := strVal(cmd, "id")
			switch typ {
			case "get_state":
				_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": "get_state", "success": true, "data": map[string]any{"sessionId": "pi-dup-1"}})
			case "get_available_models", "get_commands", "get_messages", "get_session_stats":
				_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{}})
			case "prompt":
				call++
				msg := strVal(cmd, "message")
				prompts <- msg
				_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true})
				_ = wr.writeJSON(map[string]any{"type": "agent_start"})
				if call == 1 {
					go func() {
						// Wait briefly so 2nd prompt gets queued before turn 1 ends.
						time.Sleep(40 * time.Millisecond)
						_ = wr.writeJSON(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "first-ok"}})
						_ = wr.writeJSON(map[string]any{"type": "agent_end"})
						// Real pi emits agent_settled right after agent_end.
						_ = wr.writeJSON(map[string]any{"type": "agent_settled", "aborted": false})
					}()
				} else {
					go func() {
						<-releaseSecond
						_ = wr.writeJSON(map[string]any{
							"type": "turn_end",
							"message": map[string]any{
								"role":         "assistant",
								"stopReason":   "error",
								"errorMessage": "500 upstream error",
							},
						})
						_ = wr.writeJSON(map[string]any{"type": "agent_end"})
						_ = wr.writeJSON(map[string]any{"type": "agent_settled", "aborted": false})
					}()
				}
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

	if err := sess.SendPrompt(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	if err := sess.SendPromptWithOptions(ctx, "second", nil, false); err != nil {
		t.Fatal(err)
	}
	if got := <-prompts; got != "first" {
		t.Fatalf("1st prompt = %q", got)
	}
	if got := <-prompts; got != "second" {
		t.Fatalf("2nd prompt = %q", got)
	}
	// Give duplicate agent_settled a chance to arrive; 2nd turn must STILL be StateWorking.
	time.Sleep(60 * time.Millisecond)
	if st := sess.Snapshot().State; st != StateWorking {
		t.Fatalf("expected 2nd turn to stay StateWorking despite Turn 1 agent_settled, got %s", st)
	}

	close(releaseSecond)
	snap := waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateError }, "2nd turn error surfaced")
	if !strings.Contains(snap.Err, "500 upstream error") {
		t.Fatalf("expected surfaced error message, got %q", snap.Err)
	}
}

func TestSessionNonFatalErrorPreservesWorkingAndSteerRequiresActiveWorking(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("pi")

	var steerCalls int
	var mu sync.Mutex
	releaseTurn := make(chan struct{})
	go func() {
		br := bufio.NewReaderSize(pp.ServerReader, 64*1024)
		wr := &lineWriter{w: pp.ServerWriter}
		for {
			line, err := br.ReadBytes('\n')
			if len(line) > 0 {
				var cmd map[string]any
				if json.Unmarshal(line, &cmd) == nil {
					typ := strVal(cmd, "type")
					id := strVal(cmd, "id")
					switch typ {
					case "get_state":
						_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": "get_state", "success": true, "data": map[string]any{"sessionId": "pi-act-1"}})
					case "get_available_models", "get_commands", "get_messages", "get_session_stats":
						_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{}})
					case "prompt":
						_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true})
						_ = wr.writeJSON(map[string]any{"type": "agent_start"})
						go func() {
							<-releaseTurn
							_ = wr.writeJSON(map[string]any{"type": "agent_end"})
						}()
					case "steer":
						mu.Lock()
						steerCalls++
						mu.Unlock()
					case "set_thinking_level":
						_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": "set_thinking_level", "success": false, "error": "cannot change mid-turn"})
					}
				}
			}
			if err != nil {
				break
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

	// 1. Steer while StateBlocked (approval pending) must queue instead of calling SendSteer.
	sess.applyEvent(Event{Kind: "approval_request", ApprovalID: "ap-1", ToolName: "bash", Text: "run?"})
	if err := sess.SendPromptWithOptions(ctx, "blocked followup", nil, true); err != nil {
		t.Fatal(err)
	}
	if qp := sess.Snapshot().QueuedPrompts; len(qp) != 1 || qp[0].Text != "blocked followup" {
		t.Fatalf("expected prompt queued while StateBlocked even with steer=true, got %+v", qp)
	}
	mu.Lock()
	if steerCalls != 0 {
		t.Fatalf("expected 0 steer calls while StateBlocked, got %d", steerCalls)
	}
	mu.Unlock()

	// Reset to idle and start a working turn; non-fatal error (StateIdle) during activeTurn must preserve StateWorking.
	sess.ClearQueue()
	sess.applyEvent(Event{Kind: "state", State: StateIdle})
	if err := sess.SendPrompt(ctx, "active turn"); err != nil {
		t.Fatal(err)
	}
	waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateWorking }, "working")
	_ = sess.SetThinking(ctx, "high")
	waitSnap(t, sess, func(s Snapshot) bool {
		for _, e := range s.Entries {
			if e.Kind == EntrySystem && strings.Contains(e.Text, "cannot change mid-turn") {
				return true
			}
		}
		return false
	}, "mid-turn error note")
	if got := sess.Snapshot().State; got != StateWorking {
		t.Fatalf("expected StateWorking preserved after non-fatal error mid-turn, got %s", got)
	}
	close(releaseTurn)
}
