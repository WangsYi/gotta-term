package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type mockPipeTransport struct {
	clientR *io.PipeReader
	clientW *io.PipeWriter
	serverR *io.PipeReader
	serverW *io.PipeWriter
	once    sync.Once
	done    chan struct{}
}

func newMockPipeTransport() *mockPipeTransport {
	cr, sw := io.Pipe()
	sr, cw := io.Pipe()
	return &mockPipeTransport{
		clientR: cr,
		clientW: cw,
		serverR: sr,
		serverW: sw,
		done:    make(chan struct{}),
	}
}

func (m *mockPipeTransport) Reader() io.Reader { return m.clientR }
func (m *mockPipeTransport) Writer() io.Writer { return m.clientW }
func (m *mockPipeTransport) Wait() error     { <-m.done; return nil }
func (m *mockPipeTransport) Close() error {
	m.once.Do(func() {
		_ = m.clientW.Close()
		_ = m.clientR.Close()
		_ = m.serverW.Close()
		_ = m.serverR.Close()
		close(m.done)
	})
	return nil
}

func (m *mockPipeTransport) sendJSON(v any) {
	b, _ := json.Marshal(v)
	_, _ = m.serverW.Write(append(b, '\n'))
}

func (m *mockPipeTransport) serve(fn func(req map[string]any, send func(any))) {
	go func() {
		sc := bufio.NewScanner(m.serverR)
		sc.Buffer(make([]byte, 4096), 4*1024*1024)
		for sc.Scan() {
			var req map[string]any
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				continue
			}
			fn(req, m.sendJSON)
		}
	}()
}

func waitForEvent(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", msg)
}

func TestCodex0179Features(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	var mu sync.Mutex
	var methods []string
	var lastTurnStart map[string]any
	var lastSteer map[string]any
	var lastCompactMethod string
	var lastInitParams map[string]any
	var lastForkParams map[string]any
	var lastReviewParams map[string]any
	var lastGoalSet map[string]any
	var lastRevert map[string]any
	var lastShell map[string]any
	var lastRename map[string]any
	var lastUserInputResp map[string]any
	var lastPermResp map[string]any

	tr.serve(func(req map[string]any, send func(any)) {
		method := strVal(req, "method")
		id := req["id"]
		params := mapVal(req, "params")
		if method != "" {
			mu.Lock()
			methods = append(methods, method)
			mu.Unlock()
		} else if id != nil {
			res := mapVal(req, "result")
			mu.Lock()
			if _, ok := res["answers"]; ok {
				lastUserInputResp = res
			} else if _, ok := res["permissions"]; ok {
				lastPermResp = res
			}
			mu.Unlock()
			return
		}
		switch method {
		case "initialize":
			mu.Lock()
			lastInitParams = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/start":
			send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-main"}}})
		case "model/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{
				map[string]any{"id": "gpt-5", "displayName": "GPT-5"},
			}}})
		case "collaborationMode/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "permissionProfile/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "skills/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{
				map[string]any{"cwd": ".", "skills": []any{
					map[string]any{"name": "mygo-maintenance", "description": "Maintain MyGo UI", "path": "/repo/.agents/skills/mygo-maintenance/SKILL.md", "enabled": true},
				}},
			}}})
		case "plugin/installed":
			send(map[string]any{"id": id, "result": map[string]any{"marketplaces": []any{
				map[string]any{"plugins": []any{
					map[string]any{"id": "linear@official", "name": "linear", "description": "Linear tracker", "enabled": true},
				}},
			}}})
		case "app/installed":
			send(map[string]any{"id": id, "result": map[string]any{"apps": []any{
				map[string]any{"id": "gh-app", "runtimeName": "github", "enabled": true},
			}}})
		case "thread/compact/start":
			mu.Lock()
			lastCompactMethod = method
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "turn/start":
			tid := strVal(params, "threadId")
			if tid == "th-btw" {
				send(map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "turn-btw"}}})
				go func() {
					send(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "th-btw", "delta": "Side "}})
					send(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "th-btw", "delta": "answer"}})
					send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "th-btw"}})
				}()
				return
			}
			mu.Lock()
			lastTurnStart = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "turn-1"}}})
		case "turn/steer":
			mu.Lock()
			lastSteer = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/fork":
			mu.Lock()
			lastForkParams = params
			mu.Unlock()
			if eph, _ := params["ephemeral"].(bool); eph {
				send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-btw"}}})
			} else {
				send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-forked"}}})
			}
		case "review/start":
			mu.Lock()
			lastReviewParams = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/goal/set":
			mu.Lock()
			lastGoalSet = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/goal/get":
			send(map[string]any{"id": id, "result": map[string]any{"objective": "Ship codex parity"}})
		case "thread/goal/clear":
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/revert":
			mu.Lock()
			lastRevert = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/shellCommand":
			mu.Lock()
			lastShell = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/name/set":
			mu.Lock()
			lastRename = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		default:
			if id != nil {
				send(map[string]any{"id": id, "result": map[string]any{}})
			}
		}
	})

	sess, err := NewSessionWithTransport(context.Background(), tr, SessionOpts{
		Cwd: ".",
	})
	_ = sess
	// Use direct codexDriver via explicit SessionOpts Agent.StructuredMode
	tr.Close()

	tr2 := newMockPipeTransport()
	defer tr2.Close()
	tr2.serve(func(req map[string]any, send func(any)) {
		method := strVal(req, "method")
		id := req["id"]
		params := mapVal(req, "params")
		if method != "" {
			mu.Lock()
			methods = append(methods, method)
			mu.Unlock()
		} else if id != nil {
			res := mapVal(req, "result")
			mu.Lock()
			if _, ok := res["answers"]; ok {
				lastUserInputResp = res
			} else if _, ok := res["permissions"]; ok {
				lastPermResp = res
			}
			mu.Unlock()
			return
		}
		switch method {
		case "initialize":
			mu.Lock()
			lastInitParams = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/start":
			send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-main"}}})
		case "model/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "collaborationMode/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "permissionProfile/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "skills/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{
				map[string]any{"cwd": ".", "skills": []any{
					map[string]any{"name": "mygo-maintenance", "description": "Maintain MyGo UI", "path": "/repo/.agents/skills/mygo-maintenance/SKILL.md", "enabled": true},
				}},
			}}})
		case "plugin/installed":
			send(map[string]any{"id": id, "result": map[string]any{"marketplaces": []any{
				map[string]any{"plugins": []any{
					map[string]any{"id": "linear@official", "name": "linear", "description": "Linear tracker", "enabled": true},
				}},
			}}})
		case "app/installed":
			send(map[string]any{"id": id, "result": map[string]any{"apps": []any{
				map[string]any{"id": "gh-app", "runtimeName": "github", "enabled": true},
			}}})
		case "thread/compact/start":
			mu.Lock()
			lastCompactMethod = method
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "turn/start":
			tid := strVal(params, "threadId")
			if tid == "th-btw" {
				send(map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "turn-btw"}}})
				go func() {
					send(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "th-btw", "delta": "Side "}})
					send(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "th-btw", "delta": "answer"}})
					send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "th-btw"}})
				}()
				return
			}
			mu.Lock()
			lastTurnStart = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "turn-1"}}})
		case "turn/steer":
			mu.Lock()
			lastSteer = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/fork":
			mu.Lock()
			lastForkParams = params
			mu.Unlock()
			if eph, _ := params["ephemeral"].(bool); eph {
				send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-btw"}}})
			} else {
				send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-forked"}}})
			}
		case "review/start":
			mu.Lock()
			lastReviewParams = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/goal/set":
			mu.Lock()
			lastGoalSet = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/goal/get":
			send(map[string]any{"id": id, "result": map[string]any{"objective": "Ship codex parity"}})
		case "thread/goal/clear":
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/revert":
			mu.Lock()
			lastRevert = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/shellCommand":
			mu.Lock()
			lastShell = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/name/set":
			mu.Lock()
			lastRename = params
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		default:
			if id != nil {
				send(map[string]any{"id": id, "result": map[string]any{}})
			}
		}
	})

	opts := SessionOpts{Cwd: "."}
	opts.Agent.ID = "codex"
	opts.Agent.Name = "Codex"
	opts.Agent.StructuredMode = "codex-rpc"
	s, err := NewSessionWithTransport(context.Background(), tr2, opts)
	if err != nil {
		t.Fatalf("NewSessionWithTransport failed: %v", err)
	}
	defer s.Close()

	// Wait for catalog ($skills, $plugins, $apps)
	waitForEvent(t, func() bool {
		return len(s.Snapshot().AvailableMentions) == 3
	}, "3 catalog mentions (skill, plugin, app)")

	// 1. Verify initialize sent experimentalApi: true
	mu.Lock()
	initCaps := mapVal(lastInitParams, "capabilities")
	mu.Unlock()
	if exp, _ := initCaps["experimentalApi"].(bool); !exp {
		t.Fatalf("expected experimentalApi=true in initialize, got %#v", lastInitParams)
	}

	// 2. Verify Compact calls thread/compact/start
	if err := s.Compact(context.Background()); err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
	mu.Lock()
	cm := lastCompactMethod
	mu.Unlock()
	if cm != "thread/compact/start" {
		t.Fatalf("expected thread/compact/start, got %q", cm)
	}

	// 3. Verify SendPrompt serializes $skill, $plugin, $app as structured UserInput items
	if err := s.SendPrompt(context.Background(), "Use $mygo-maintenance with $linear and $github"); err != nil {
		t.Fatalf("SendPrompt failed: %v", err)
	}
	waitForEvent(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return lastTurnStart != nil
	}, "turn/start captured")
	mu.Lock()
	inputs := sliceVal(lastTurnStart, "input")
	mu.Unlock()
	var sawSkill, sawPlugin, sawApp, sawText bool
	for _, raw := range inputs {
		im, _ := raw.(map[string]any)
		switch strVal(im, "type") {
		case "skill":
			if strVal(im, "name") == "mygo-maintenance" && strings.Contains(strVal(im, "path"), "SKILL.md") {
				sawSkill = true
			}
		case "mention":
			if strVal(im, "name") == "linear" && strVal(im, "path") == "plugin://linear@official" {
				sawPlugin = true
			}
			if strVal(im, "name") == "github" && strVal(im, "path") == "app://gh-app" {
				sawApp = true
			}
		case "text":
			sawText = true
		}
	}
	if !sawSkill || !sawPlugin || !sawApp || !sawText {
		t.Fatalf("expected skill+plugin+app+text inputs, got %#v", inputs)
	}

	// 4. Verify SendSteer calls turn/steer with expectedTurnId=turn-1
	if err := s.SendPromptWithOptions(context.Background(), "Actually use tests", nil, true); err != nil {
		t.Fatalf("SendSteer failed: %v", err)
	}
	waitForEvent(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return lastSteer != nil
	}, "turn/steer captured")
	mu.Lock()
	if strVal(lastSteer, "expectedTurnId") != "turn-1" {
		mu.Unlock()
		t.Fatalf("expected expectedTurnId=turn-1, got %#v", lastSteer)
	}
	mu.Unlock()

	// 5. Verify /btw AskSideQuestion uses ephemeral fork and doesn't pollute assistant messages
	ans, err := s.AskSideQuestion(context.Background(), "quick check?")
	if err != nil {
		t.Fatalf("AskSideQuestion failed: %v", err)
	}
	if ans != "Side answer" {
		t.Fatalf("expected 'Side answer', got %q", ans)
	}
	snap := s.Snapshot()
	var btwCard *ActivityCard
	for _, e := range snap.Entries {
		if e.Kind == EntryAssistant && strings.Contains(e.Text, "Side answer") {
			t.Fatalf("/btw leaked into main assistant timeline: %+v", e)
		}
		if e.Kind == EntryActivity && e.Activity != nil && e.Activity.Kind == "btw" {
			btwCard = e.Activity
		}
	}
	if btwCard == nil || btwCard.Output != "Side answer" || btwCard.Status != "done" {
		t.Fatalf("expected completed BTW card, got %+v", btwCard)
	}

	// 6. Verify native Fork, Review, Goal, Revert, Shell, Rename
	forkID, err := s.Fork(context.Background(), "")
	if err != nil || forkID != "th-forked" {
		t.Fatalf("Fork got id=%q err=%v", forkID, err)
	}
	mu.Lock()
	if eph, _ := lastForkParams["ephemeral"].(bool); eph {
		mu.Unlock()
		t.Fatalf("expected non-ephemeral fork, got %#v", lastForkParams)
	}
	mu.Unlock()

	if err := s.StartReview(context.Background(), "branch main"); err != nil {
		t.Fatalf("StartReview failed: %v", err)
	}
	if err := s.SetGoal(context.Background(), "Ship codex parity"); err != nil {
		t.Fatalf("SetGoal failed: %v", err)
	}
	if g, err := s.GetGoal(context.Background()); err != nil || g != "Ship codex parity" {
		t.Fatalf("GetGoal got %q err=%v", g, err)
	}
	if err := s.ClearGoal(context.Background()); err != nil {
		t.Fatalf("ClearGoal failed: %v", err)
	}
	if err := s.RevertTurn(context.Background(), ""); err != nil {
		t.Fatalf("RevertTurn failed: %v", err)
	}
	if _, err := s.RunShellCommand(context.Background(), "echo ok"); err != nil {
		t.Fatalf("RunShellCommand failed: %v", err)
	}
	if err := s.RenameSession(context.Background(), "My Thread"); err != nil {
		t.Fatalf("RenameSession failed: %v", err)
	}
	mu.Lock()
	if strVal(mapVal(lastReviewParams, "target"), "type") != "baseBranch" {
		mu.Unlock()
		t.Fatalf("expected baseBranch review target, got %#v", lastReviewParams)
	}
	if strVal(lastGoalSet, "objective") != "Ship codex parity" {
		mu.Unlock()
		t.Fatalf("expected goal objective, got %#v", lastGoalSet)
	}
	if strVal(lastRevert, "beforeTurnId") != "turn-1" {
		mu.Unlock()
		t.Fatalf("expected beforeTurnId=turn-1, got %#v", lastRevert)
	}
	if strVal(lastShell, "command") != "echo ok" {
		mu.Unlock()
		t.Fatalf("expected shell command, got %#v", lastShell)
	}
	if strVal(lastRename, "name") != "My Thread" {
		mu.Unlock()
		t.Fatalf("expected rename name, got %#v", lastRename)
	}
	mu.Unlock()

	// 7. Emit collabAgentToolCall, hook, review, userInput & permissions notifications
	tr2.sendJSON(map[string]any{
		"method": "item/started",
		"params": map[string]any{
			"threadId": "th-main",
			"item": map[string]any{
				"type":              "collabAgentToolCall",
				"id":                "col-1",
				"tool":              "spawnAgent",
				"status":            "running",
				"prompt":            "Audit driver_codex.go",
				"model":             "glm-5.3-flash",
				"reasoningEffort":   "high",
				"receiverThreadIds": []string{"sub-thread-123456"},
				"agentsStates": map[string]any{
					"sub-thread-123456": map[string]any{"status": "running", "message": "Reading schema"},
				},
			},
		},
	})
	tr2.sendJSON(map[string]any{
		"method": "hook/started",
		"params": map[string]any{
			"threadId": "th-main",
			"run":      map[string]any{"id": "hk-ok", "eventName": "PreToolUse", "source": "repo"},
		},
	})
	tr2.sendJSON(map[string]any{
		"method": "hook/completed",
		"params": map[string]any{
			"threadId": "th-main",
			"run":      map[string]any{"id": "hk-ok", "eventName": "PreToolUse", "source": "repo", "status": "completed"},
		},
	})
	tr2.sendJSON(map[string]any{
		"method": "hook/completed",
		"params": map[string]any{
			"threadId": "th-main",
			"run":      map[string]any{"id": "hk-fail", "eventName": "PreToolUse", "source": "repo", "status": "failed", "statusMessage": "lint failed"},
		},
	})
	tr2.sendJSON(map[string]any{
		"method": "item/started",
		"params": map[string]any{
			"threadId": "th-main",
			"item":     map[string]any{"type": "enteredReviewMode", "id": "rev-1", "review": "Reviewing branch main"},
		},
	})
	waitForEvent(t, func() bool {
		var sawSub, sawHook, sawRev bool
		for _, e := range s.Snapshot().Entries {
			if e.Activity == nil {
				continue
			}
			switch e.Activity.Kind {
			case "subagent":
				sawSub = e.Activity.Model == "glm-5.3-flash" && e.Activity.Effort == "high" && len(e.Activity.ThreadIDs) == 1
			case "hook":
				if e.Activity.ID == "hook-hk-ok" {
					t.Fatalf("routine successful hook should be suppressed from timeline: %+v", e.Activity)
				}
				sawHook = e.Activity.ID == "hook-hk-fail" && (e.Activity.Status == "error" || e.Activity.Status == "failed")
			case "review":
				sawRev = true
			}
		}
		return sawSub && sawHook && sawRev
	}, "subagent, hook, and review ActivityCards")

	// User input request -> respond
	tr2.sendJSON(map[string]any{
		"id":     991,
		"method": "item/tool/requestUserInput",
		"params": map[string]any{
			"threadId": "th-main", "turnId": "turn-1", "itemId": "ui-1", "isBlocking": true,
			"questions": []any{
				map[string]any{"id": "q1", "header": "Pick mode", "question": "Which?", "options": []any{
					map[string]any{"label": "Fast"}, map[string]any{"label": "Safe"},
				}},
			},
		},
	})
	waitForEvent(t, func() bool { return s.Snapshot().PendingApproval != nil }, "user input approval card")
	appID := s.Snapshot().PendingApproval.ApprovalID
	if err := s.RespondApproval(appID, "Fast", "Fast", true); err != nil {
		t.Fatalf("RespondApproval(userInput) failed: %v", err)
	}
	waitForEvent(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return lastUserInputResp != nil
	}, "userInput response")

	// Permissions approval -> respond
	tr2.sendJSON(map[string]any{
		"id":     992,
		"method": "item/permissions/requestApproval",
		"params": map[string]any{
			"threadId": "th-main", "turnId": "turn-1", "itemId": "pm-1", "cwd": ".",
			"reason": "Need network", "startedAtMs": 1, "permissions": map[string]any{"network": map[string]any{"enabled": true}},
		},
	})
	waitForEvent(t, func() bool { return s.Snapshot().PendingApproval != nil }, "permissions approval card")
	appID2 := s.Snapshot().PendingApproval.ApprovalID
	if err := s.RespondApproval(appID2, "session", "Allow (session)", true); err != nil {
		t.Fatalf("RespondApproval(perm) failed: %v", err)
	}
	waitForEvent(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return lastPermResp != nil
	}, "permissions response")
	mu.Lock()
	if strVal(lastPermResp, "scope") != "session" {
		mu.Unlock()
		t.Fatalf("expected session scope, got %#v", lastPermResp)
	}
	mu.Unlock()
}

func TestACPSubagentForkAndHints(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	tr.serve(func(req map[string]any, send func(any)) {
		method := strVal(req, "method")
		id := req["id"]
		switch method {
		case "initialize":
			send(map[string]any{"id": id, "result": map[string]any{
				"agentCapabilities": map[string]any{
					"sessionCapabilities": map[string]any{"fork": map[string]any{}, "list": map[string]any{}},
				},
			}})
		case "session/new":
			send(map[string]any{"id": id, "result": map[string]any{
				"sessionId": "acp-main",
				"availableCommands": []any{
					map[string]any{"name": "swarm", "description": "Spawn swarm", "input": map[string]any{"hint": "<task>"}},
					map[string]any{"name": "teamwork", "description": "Start team"},
				},
			}})
		case "session/fork":
			send(map[string]any{"id": id, "result": map[string]any{"sessionId": "acp-fork"}})
		case "session/prompt":
			params := mapVal(req, "params")
			if strVal(params, "sessionId") == "acp-fork" {
				send(map[string]any{"method": "session/update", "params": map[string]any{
					"sessionId": "acp-fork",
					"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "ACP btw ok"}},
				}})
			}
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "session/close":
			send(map[string]any{"id": id, "result": map[string]any{}})
		}
	})

	opts := SessionOpts{Cwd: "."}
	opts.Agent.ID = "agy"
	opts.Agent.StructuredMode = "acp"
	s, err := NewSessionWithTransport(context.Background(), tr, opts)
	if err != nil {
		t.Fatalf("acp start failed: %v", err)
	}
	defer s.Close()

	snap := s.Snapshot()
	if !snap.EffectiveCapabilities().Fork || !snap.EffectiveCapabilities().SideQuestion {
		t.Fatalf("expected Fork+SideQuestion caps from sessionCapabilities.fork, got %+v", snap.EffectiveCapabilities())
	}
	if len(snap.AvailableCommands) != 2 || snap.AvailableCommands[0].ArgsHint != "<task>" {
		t.Fatalf("expected ArgsHint preserved, got %+v", snap.AvailableCommands)
	}

	ans, err := s.AskSideQuestion(context.Background(), "side?")
	if err != nil || ans != "ACP btw ok" {
		t.Fatalf("ACP /btw got %q err=%v", ans, err)
	}

	tr.sendJSON(map[string]any{"method": "session/update", "params": map[string]any{
		"sessionId": "acp-main",
		"update": map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "tc-sub-1",
			"title":         "invoke_subagent",
			"status":        "running",
			"rawInput":      map[string]any{"Role": "Codebase Researcher", "Prompt": "Scan drivers", "Model": "flash"},
		},
	}})
	waitForEvent(t, func() bool {
		for _, e := range s.Snapshot().Entries {
			if e.Activity != nil && e.Activity.Kind == "subagent" && e.Activity.Role == "Codebase Researcher" && e.Activity.Model == "flash" {
				return true
			}
		}
		return false
	}, "ACP subagent ActivityCard")
}

func TestClaudeParentToolUseSubagentAndPiCommandSource(t *testing.T) {
	// Claude parent_tool_use_id nesting
	tr := newMockPipeTransport()
	defer tr.Close()
	opts := SessionOpts{Cwd: "."}
	opts.Agent.ID = "claude"
	opts.Agent.StructuredMode = "claude-stream"
	s, err := NewSessionWithTransport(context.Background(), tr, opts)
	if err != nil {
		t.Fatalf("claude start failed: %v", err)
	}
	defer s.Close()

	tr.sendJSON(map[string]any{
		"type": "assistant",
		"message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "id": "task-1", "name": "Task", "input": map[string]any{"description": "Verify UI", "subagent_type": "verifier", "prompt": "Check PNG"}},
		}},
	})
	tr.sendJSON(map[string]any{
		"type":               "assistant",
		"parent_tool_use_id": "task-1",
		"message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "id": "child-1", "name": "Read", "input": map[string]any{"path": "widgetcard.go"}},
		}},
	})
	tr.sendJSON(map[string]any{
		"type":               "user",
		"parent_tool_use_id": "task-1",
		"message": map[string]any{"content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "child-1", "content": "ok"},
		}},
	})
	tr.sendJSON(map[string]any{
		"type": "user",
		"message": map[string]any{"content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "task-1", "content": "All green"},
		}},
	})
	waitForEvent(t, func() bool {
		for _, e := range s.Snapshot().Entries {
			if e.Activity != nil && e.Activity.Kind == "subagent" && e.Activity.Status == "done" && len(e.Activity.Steps) == 1 && e.Activity.Steps[0].Status == "done" && e.Activity.Output == "All green" {
				return true
			}
		}
		return false
	}, "Claude nested subagent card")

	// Pi command source & subagent tool call
	trPi := newMockPipeTransport()
	defer trPi.Close()
	trPi.serve(func(req map[string]any, send func(any)) {
		typ := strVal(req, "type")
		id := strVal(req, "id")
		switch typ {
		case "get_state":
			send(map[string]any{"type": "response", "id": id, "command": "get_state", "success": true, "data": map[string]any{"model": "m1"}})
		case "get_available_models":
			send(map[string]any{"type": "response", "id": id, "command": "get_available_models", "success": true, "data": map[string]any{"models": []any{}}})
		case "get_commands":
			send(map[string]any{"type": "response", "id": id, "command": "get_commands", "success": true, "data": map[string]any{"commands": []any{
				map[string]any{"name": "skill:deploy", "description": "Deploy helper", "source": "skill"},
				map[string]any{"name": "ext:lint", "description": "Lint extension", "source": "extension"},
			}}})
		}
	})
	optsPi := SessionOpts{Cwd: "."}
	optsPi.Agent.ID = "pi"
	optsPi.Agent.StructuredMode = "pi-rpc"
	sPi, err := NewSessionWithTransport(context.Background(), trPi, optsPi)
	if err != nil {
		t.Fatalf("pi start failed: %v", err)
	}
	defer sPi.Close()

	waitForEvent(t, func() bool {
		cmds := sPi.Snapshot().AvailableCommands
		return len(cmds) == 2 && cmds[0].Kind == "skill" && cmds[1].Kind == "extension"
	}, "Pi command source mapped to Kind")

	trPi.sendJSON(map[string]any{"type": "tool_execution_start", "toolCallId": "p-sub-1", "toolName": "spawn_agent", "args": map[string]any{"prompt": "Run tests"}})
	waitForEvent(t, func() bool {
		for _, e := range sPi.Snapshot().Entries {
			if e.Activity != nil && e.Activity.Kind == "subagent" && e.Activity.ID == "sub-p-sub-1" {
				return true
			}
		}
		return false
	}, "Pi subagent ActivityCard")
}
