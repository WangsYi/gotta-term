package agentproto

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestCodexRequestUserInputMultiQuestionAndSecretMask(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	var mu sync.Mutex
	var gotResp []map[string]any
	tr.serve(func(req map[string]any, send func(any)) {
		method := strVal(req, "method")
		id := req["id"]
		if method == "" && id != nil {
			if res := mapVal(req, "result"); res != nil {
				mu.Lock()
				gotResp = append(gotResp, res)
				mu.Unlock()
			}
			return
		}
		switch method {
		case "initialize":
			send(map[string]any{"id": id, "result": map[string]any{"userAgent": "codex-test"}})
		case "thread/start":
			send(map[string]any{"id": id, "result": map[string]any{"model": "gpt-5-codex", "thread": map[string]any{"id": "th-q1", "cwd": "."}}})
		case "model/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "collaborationMode/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "permissionProfile/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "skills/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "plugin/list":
			send(map[string]any{"id": id, "result": map[string]any{"marketplaces": []any{}}})
		case "app/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		}
	})

	opts := SessionOpts{Cwd: t.TempDir()}
	opts.Agent.ID = "codex"
	opts.Agent.Name = "Codex"
	opts.Agent.StructuredMode = "codex-rpc"
	sess, err := NewSessionWithTransport(context.Background(), tr, opts)
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer sess.Close()

	// Seed an allow_always rule matching requestUserInput; questions MUST NOT auto-approve.
	sess.RecordAllowAlways(sess.Snapshot().Cwd, "requestuserinput")

	tr.sendJSON(map[string]any{
		"id":     701,
		"method": "item/tool/requestUserInput",
		"params": map[string]any{
			"threadId": "th-q1", "turnId": "t1", "itemId": "ui-1", "isBlocking": true,
			"questions": []any{
				map[string]any{
					"id":       "mode",
					"header":   "Mode",
					"question": "Pick rollout strategy",
					"isOther":  true,
					"options": []any{
						map[string]any{"label": "Blue-Green", "description": "Zero downtime cutover"},
						map[string]any{"label": "Rolling", "description": "Gradual migration"},
					},
				},
				map[string]any{
					"id":       "token",
					"header":   "Token",
					"question": "Enter staging token",
					"isSecret": true,
				},
			},
		},
	})

	waitForEvent(t, func() bool {
		pa := sess.Snapshot().PendingApproval
		return pa != nil && len(pa.Questions) == 2
	}, "multi-question prompt pending")

	pa := sess.Snapshot().PendingApproval
	if !pa.Questions[0].AllowOther || len(pa.Questions[0].Options) != 2 || pa.Questions[0].Options[0].Description != "Zero downtime cutover" {
		t.Fatalf("unexpected Q0: %+v", pa.Questions[0])
	}
	if !pa.Questions[1].IsSecret || !pa.Questions[1].AllowOther {
		t.Fatalf("unexpected Q1: %+v", pa.Questions[1])
	}
	for _, opt := range pa.Options {
		if opt.Kind == "allow_once" {
			t.Fatalf("question fallback option must not use allow_once kind: %+v", opt)
		}
	}

	rawAnswers := map[string][]string{
		"mode":  {"Custom canary"},
		"token": {"super-secret-xyz"},
	}
	if err := sess.RespondQuestions(pa.ApprovalID, rawAnswers, "", true); err != nil {
		t.Fatalf("RespondQuestions: %v", err)
	}
	waitForEvent(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(gotResp) == 1
	}, "codex user input response sent")

	mu.Lock()
	wireAns := mapVal(gotResp[0], "answers")
	mu.Unlock()
	if modeAns := sliceVal(mapVal(wireAns, "mode"), "answers"); len(modeAns) != 1 || modeAns[0] != "Custom canary" {
		t.Fatalf("unexpected wire mode answer: %+v", wireAns)
	}
	if tokAns := sliceVal(mapVal(wireAns, "token"), "answers"); len(tokAns) != 1 || tokAns[0] != "super-secret-xyz" {
		t.Fatalf("expected raw secret sent to driver, got: %+v", wireAns)
	}

	// Secret MUST be masked in session snapshot.
	snap := sess.Snapshot()
	var resolved *Entry
	for i := range snap.Entries {
		if snap.Entries[i].ApprovalID == pa.ApprovalID {
			resolved = &snap.Entries[i]
		}
	}
	if resolved == nil || !resolved.Resolved {
		t.Fatalf("expected resolved question entry in snapshot")
	}
	if got := resolved.QuestionAnswers["token"]; !reflect.DeepEqual(got, []string{"••••••"}) {
		t.Fatalf("expected masked secret in snapshot, got %+v", got)
	}

	// Cancel sends empty answers object.
	tr.sendJSON(map[string]any{
		"id":     702,
		"method": "item/tool/requestUserInput",
		"params": map[string]any{
			"threadId": "th-q1", "turnId": "t1", "itemId": "ui-2", "isBlocking": true,
			"questions": []any{
				map[string]any{"id": "q", "header": "Confirm", "question": "Proceed?"},
			},
		},
	})
	waitForEvent(t, func() bool { return sess.Snapshot().PendingApproval != nil }, "second question pending")
	pa2 := sess.Snapshot().PendingApproval
	if err := sess.RespondQuestions(pa2.ApprovalID, nil, "Cancelled", false); err != nil {
		t.Fatalf("RespondQuestions cancel: %v", err)
	}
	waitForEvent(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(gotResp) == 2
	}, "codex cancel response sent")
	mu.Lock()
	cancelAns := mapVal(gotResp[1], "answers")
	mu.Unlock()
	if len(cancelAns) != 0 {
		t.Fatalf("expected empty answers on cancel, got %+v", cancelAns)
	}
}

func TestCodexCollaborationModeOnPlanToggle(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	var mu sync.Mutex
	var turnStarts []map[string]any
	tr.serve(func(req map[string]any, send func(any)) {
		method := strVal(req, "method")
		id := req["id"]
		switch method {
		case "initialize":
			send(map[string]any{"id": id, "result": map[string]any{"userAgent": "codex-test"}})
		case "thread/start":
			send(map[string]any{"id": id, "result": map[string]any{"model": "gpt-5-codex", "thread": map[string]any{"id": "th-cm", "cwd": "."}}})
		case "turn/start":
			mu.Lock()
			turnStarts = append(turnStarts, mapVal(req, "params"))
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "turn-1"}}})
		default:
			send(map[string]any{"id": id, "result": map[string]any{}})
		}
	})

	opts := SessionOpts{Cwd: t.TempDir()}
	opts.Agent.ID = "codex"
	opts.Agent.Name = "Codex"
	opts.Agent.StructuredMode = "codex-rpc"
	sess, err := NewSessionWithTransport(context.Background(), tr, opts)
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer sess.Close()

	if err := sess.SetMode(context.Background(), "plan"); err != nil {
		t.Fatalf("SetMode(plan): %v", err)
	}
	if err := sess.SendPrompt(context.Background(), "Plan this feature"); err != nil {
		t.Fatalf("SendPrompt plan: %v", err)
	}
	waitForEvent(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(turnStarts) == 1
	}, "first turn/start")
	tr.sendJSON(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "th-cm"}})
	waitForEvent(t, func() bool { return sess.Snapshot().State == StateDone }, "first turn done")

	if err := sess.SetMode(context.Background(), "default"); err != nil {
		t.Fatalf("SetMode(default): %v", err)
	}
	if err := sess.SendPrompt(context.Background(), "Now implement it"); err != nil {
		t.Fatalf("SendPrompt default: %v", err)
	}
	waitForEvent(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(turnStarts) == 2
	}, "second turn/start")

	mu.Lock()
	defer mu.Unlock()
	cm1 := mapVal(turnStarts[0], "collaborationMode")
	if cm1 == nil || strVal(cm1, "mode") != "plan" {
		t.Fatalf("expected collaborationMode=plan on turn 1, got %+v", turnStarts[0])
	}
	if s1 := mapVal(cm1, "settings"); strVal(s1, "model") != "gpt-5-codex" {
		t.Fatalf("expected settings.model=gpt-5-codex on turn 1, got %+v", cm1)
	}
	cm2 := mapVal(turnStarts[1], "collaborationMode")
	if cm2 == nil || strVal(cm2, "mode") != "default" {
		t.Fatalf("expected collaborationMode=default when leaving plan mode, got %+v", turnStarts[1])
	}
}

func TestClaudeAskUserQuestionInYoloMode(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	var mu sync.Mutex
	var gotResp map[string]any
	tr.serve(func(req map[string]any, send func(any)) {
		if strVal(req, "type") == "control_response" {
			mu.Lock()
			gotResp = req
			mu.Unlock()
		}
	})

	opts := SessionOpts{Cwd: t.TempDir(), Yolo: true}
	opts.Agent.ID = "claude"
	opts.Agent.Name = "Claude Code"
	opts.Agent.StructuredMode = "claude-stream"
	sess, err := NewSessionWithTransport(context.Background(), tr, opts)
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer sess.Close()

	qText := "Which database should we use?"
	tr.sendJSON(map[string]any{
		"type":       "control_request",
		"request_id": "req-ask-1",
		"request": map[string]any{
			"subtype":   "can_use_tool",
			"tool_name": "AskUserQuestion",
			"input": map[string]any{
				"questions": []any{
					map[string]any{
						"header":      "Database",
						"question":    qText,
						"multiSelect": true,
						"options": []any{
							map[string]any{"label": "Postgres", "description": "Primary OLTP"},
							map[string]any{"label": "SQLite", "description": "Embedded local"},
						},
					},
				},
			},
		},
	})

	waitForEvent(t, func() bool {
		pa := sess.Snapshot().PendingApproval
		return pa != nil && len(pa.Questions) == 1
	}, "claude AskUserQuestion NOT auto-approved in YOLO mode")

	pa := sess.Snapshot().PendingApproval
	if !pa.Questions[0].MultiSelect || !pa.Questions[0].AllowOther {
		t.Fatalf("unexpected claude question: %+v", pa.Questions[0])
	}
	if err := sess.RespondQuestions(pa.ApprovalID, map[string][]string{
		pa.Questions[0].ID: {"Postgres", "SQLite"},
	}, "", true); err != nil {
		t.Fatalf("RespondQuestions: %v", err)
	}
	waitForEvent(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return gotResp != nil
	}, "claude control_response sent")

	mu.Lock()
	defer mu.Unlock()
	inner := mapVal(mapVal(gotResp, "response"), "response")
	if strVal(inner, "behavior") != "allow" {
		t.Fatalf("expected allow behavior, got %+v", inner)
	}
	ans := mapVal(mapVal(inner, "updatedInput"), "answers")
	if got := strVal(ans, qText); got != "Postgres, SQLite" {
		t.Fatalf("expected updatedInput.answers[%q]=%q, got %+v", qText, "Postgres, SQLite", ans)
	}
}

func TestPiExtensionUIRequestsInYoloMode(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	var mu sync.Mutex
	var gotResps []map[string]any
	tr.serve(func(req map[string]any, send func(any)) {
		switch strVal(req, "type") {
		case "get_state":
			send(map[string]any{"type": "response", "id": req["id"], "success": true, "data": map[string]any{"sessionId": "pi-q1"}})
		case "get_available_models":
			send(map[string]any{"type": "response", "id": req["id"], "success": true, "data": map[string]any{"models": []any{}}})
		case "get_commands":
			send(map[string]any{"type": "response", "id": req["id"], "success": true, "data": map[string]any{"commands": []any{}}})
		case "get_messages":
			send(map[string]any{"type": "response", "id": req["id"], "success": true, "data": map[string]any{"messages": []any{}}})
		case "get_session_stats":
			send(map[string]any{"type": "response", "id": req["id"], "success": true, "data": map[string]any{}})
		case "extension_ui_response":
			mu.Lock()
			gotResps = append(gotResps, req)
			mu.Unlock()
		}
	})

	opts := SessionOpts{Cwd: t.TempDir(), Yolo: true}
	opts.Agent.ID = "pi"
	opts.Agent.Name = "Pi"
	opts.Agent.StructuredMode = "pi-rpc"
	sess, err := NewSessionWithTransport(context.Background(), tr, opts)
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer sess.Close()

	// 1. select
	tr.sendJSON(map[string]any{
		"type":    "extension_ui_request",
		"id":      "pi-sel-1",
		"method":  "select",
		"title":   "Pick target",
		"options": []any{"dev", "prod"},
	})
	waitForEvent(t, func() bool {
		pa := sess.Snapshot().PendingApproval
		return pa != nil && pa.ApprovalID == "pi-sel-1" && len(pa.Questions) == 1
	}, "pi select NOT swallowed in YOLO mode")
	if err := sess.RespondQuestions("pi-sel-1", map[string][]string{"value": {"prod"}}, "prod", true); err != nil {
		t.Fatalf("RespondQuestions select: %v", err)
	}

	// 2. input
	tr.sendJSON(map[string]any{
		"type":        "extension_ui_request",
		"id":          "pi-inp-1",
		"method":      "input",
		"title":       "Branch name",
		"placeholder": "feat/...",
	})
	waitForEvent(t, func() bool {
		pa := sess.Snapshot().PendingApproval
		return pa != nil && pa.ApprovalID == "pi-inp-1" && len(pa.Questions) == 1
	}, "pi input shown")
	if err := sess.RespondQuestions("pi-inp-1", map[string][]string{"value": {"feat/questions"}}, "", true); err != nil {
		t.Fatalf("RespondQuestions input: %v", err)
	}

	// 3. editor cancelled
	tr.sendJSON(map[string]any{
		"type":    "extension_ui_request",
		"id":      "pi-ed-1",
		"method":  "editor",
		"title":   "Release notes",
		"prefill": "Initial draft",
	})
	waitForEvent(t, func() bool {
		pa := sess.Snapshot().PendingApproval
		return pa != nil && pa.ApprovalID == "pi-ed-1" && len(pa.Questions) == 1 && pa.Questions[0].Multiline && pa.Questions[0].DefaultValue == "Initial draft"
	}, "pi editor shown with multiline & prefill")
	if err := sess.RespondQuestions("pi-ed-1", nil, "", false); err != nil {
		t.Fatalf("RespondQuestions editor cancel: %v", err)
	}

	waitForEvent(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(gotResps) == 3
	}, "all 3 pi extension_ui_response sent")

	mu.Lock()
	defer mu.Unlock()
	if strVal(gotResps[0], "value") != "prod" {
		t.Fatalf("select response mismatch: %+v", gotResps[0])
	}
	if strVal(gotResps[1], "value") != "feat/questions" {
		t.Fatalf("input response mismatch: %+v", gotResps[1])
	}
	if c, _ := gotResps[2]["cancelled"].(bool); !c {
		t.Fatalf("expected cancelled:true for editor cancel, got %+v", gotResps[2])
	}
}

func TestSessionAllowAlwaysNeverAutoApprovesQuestions(t *testing.T) {
	var emitFn func(Event)
	tr := newMockPipeTransport()
	defer tr.Close()
	tr.serve(func(req map[string]any, send func(any)) {
		method := strVal(req, "method")
		id := req["id"]
		switch method {
		case "initialize":
			send(map[string]any{"id": id, "result": map[string]any{"userAgent": "codex-test"}})
		case "thread/start":
			send(map[string]any{"id": id, "result": map[string]any{"model": "gpt-5-codex", "thread": map[string]any{"id": "th-guard", "cwd": "."}}})
		default:
			if id != nil {
				send(map[string]any{"id": id, "result": map[string]any{}})
			}
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	opts := SessionOpts{Cwd: t.TempDir()}
	opts.Agent.ID = "codex"
	opts.Agent.Name = "Codex"
	opts.Agent.StructuredMode = "codex-rpc"
	sess, err := NewSessionWithTransport(ctx, tr, opts)
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer sess.Close()
	sess.RecordAllowAlways(sess.Snapshot().Cwd, "askuserquestion")
	sess.RecordAllowAlways(sess.Snapshot().Cwd, "requestuserinput")
	emitFn = sess.applyEvent
	emitFn(Event{
		Kind:       "approval_request",
		ApprovalID: "q-guard-1",
		ToolName:   "AskUserQuestion",
		Text:       "Pick one",
		Questions:  []UserQuestion{{ID: "q1", Question: "Pick one", Options: []QuestionOption{{ID: "A", Label: "A"}}}},
	})
	if pa := sess.Snapshot().PendingApproval; pa == nil || pa.ApprovalID != "q-guard-1" {
		t.Fatalf("question was unexpectedly auto-approved by allow_always rule: %+v", pa)
	}
}
