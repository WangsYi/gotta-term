package agentproto

import (
	"context"
	"strings"
	"testing"
)

func TestCodexTurnNoPhantomToolsAndNoStatusRegression(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	tr.serve(func(req map[string]any, send func(any)) {
		id := req["id"]
		switch strVal(req, "method") {
		case "initialize":
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/start":
			send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-main"}}})
		case "model/list", "collaborationMode/list", "permissionProfile/list", "skills/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "plugin/installed":
			send(map[string]any{"id": id, "result": map[string]any{"marketplaces": []any{}}})
		case "app/installed":
			send(map[string]any{"id": id, "result": map[string]any{"apps": []any{}}})
		case "turn/start":
			send(map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "turn-1"}}})
			go func() {
				// Non-tool items (userMessage, reasoning, agentMessage, plan) must NEVER fabricate phantom tool calls.
				send(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": "th-main", "turn": map[string]any{"id": "turn-1"}}})
				send(map[string]any{"method": "item/started", "params": map[string]any{"threadId": "th-main", "item": map[string]any{"id": "u-1", "type": "userMessage"}}})
				send(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "th-main", "item": map[string]any{"id": "u-1", "type": "userMessage"}}})
				send(map[string]any{"method": "item/reasoning/summaryTextDelta", "params": map[string]any{"threadId": "th-main", "delta": "Checking files..."}})
				send(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "th-main", "item": map[string]any{"id": "r-1", "type": "reasoning"}}})

				// Multi-line commandExecution -> single-line sanitized ToolName, full Command/Detail.
				send(map[string]any{"method": "item/started", "params": map[string]any{
					"threadId": "th-main",
					"item": map[string]any{
						"id":      "cmd-1",
						"type":    "commandExecution",
						"command": "pwsh -NoProfile -Command \"Get-ChildItem\nWrite-Host line2\nWrite-Host line3\"",
					},
				}})
				send(map[string]any{"method": "item/commandExecution/outputDelta", "params": map[string]any{"threadId": "th-main", "itemId": "cmd-1", "delta": "line1\n"}})
				send(map[string]any{"method": "item/completed", "params": map[string]any{
					"threadId": "th-main",
					"item": map[string]any{
						"id":               "cmd-1",
						"type":             "commandExecution",
						"command":          "pwsh -NoProfile -Command \"Get-ChildItem\nWrite-Host line2\nWrite-Host line3\"",
						"status":           "declined",
						"aggregatedOutput": "denied by policy",
					},
				}})
				// Late outputDelta after completion must NOT revert status back to running or overwrite detail.
				send(map[string]any{"method": "item/commandExecution/outputDelta", "params": map[string]any{"threadId": "th-main", "itemId": "cmd-1", "delta": "late chunk"}})

				// Unknown item/completed without prior tool_start must be ignored.
				send(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "th-main", "item": map[string]any{"id": "ghost-1", "type": "mysteryItem"}}})

				// fileChange with changes slice summarizes name, targetPath, and diff detail.
				send(map[string]any{"method": "item/completed", "params": map[string]any{
					"threadId": "th-main",
					"item": map[string]any{
						"id":     "fc-1",
						"type":   "fileChange",
						"status": "completed",
						"changes": []any{
							map[string]any{"path": "internal/agentproto/driver_codex.go", "diff": "+line\n-old"},
						},
					},
				}})

				// Two plan updates in the same turn must collapse into a single EntryPlan updated in place.
				send(map[string]any{"method": "turn/plan/updated", "params": map[string]any{
					"threadId": "th-main",
					"plan":     []any{map[string]any{"step": "Inspect", "status": "in_progress"}},
				}})
				send(map[string]any{"method": "turn/plan/updated", "params": map[string]any{
					"threadId": "th-main",
					"plan":     []any{map[string]any{"step": "Inspect", "status": "completed"}, map[string]any{"step": "Fix", "status": "completed"}},
				}})

				// Final assistant message + item/completed must NOT add trailing tool call.
				send(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "th-main", "delta": "All done."}})
				send(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "th-main", "item": map[string]any{"id": "a-1", "type": "agentMessage", "text": "All done."}}})
				send(map[string]any{"method": "item/completed", "params": map[string]any{"threadId": "th-main", "item": map[string]any{"id": "p-1", "type": "plan"}}})
				send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "th-main"}})
			}()
		default:
			if id != nil {
				send(map[string]any{"id": id, "result": map[string]any{}})
			}
		}
	})

	opts := SessionOpts{Cwd: "."}
	opts.Agent.ID = "codex"
	opts.Agent.StructuredMode = "codex-rpc"
	sess, err := NewSessionWithTransport(context.Background(), tr, opts)
	if err != nil {
		t.Fatalf("codex start failed: %v", err)
	}
	defer sess.Close()

	if err := sess.SendPrompt(context.Background(), "run turn"); err != nil {
		t.Fatalf("SendPrompt failed: %v", err)
	}
	snap := waitSnap(t, sess, func(sn Snapshot) bool {
		return sn.State == StateDone
	}, "codex turn done")

	var tools []Entry
	var plans []Entry
	for _, e := range snap.Entries {
		switch e.Kind {
		case EntryToolCall:
			tools = append(tools, e)
		case EntryPlan:
			plans = append(plans, e)
		}
	}
	if len(tools) != 2 {
		t.Fatalf("expected exactly 2 real tool calls (got %d): %+v", len(tools), tools)
	}
	cmdTool := tools[0]
	if strings.Contains(cmdTool.ToolName, "\n") {
		t.Fatalf("ToolName must be single-line sanitized, got %q", cmdTool.ToolName)
	}
	if !strings.Contains(cmdTool.Command, "\n") {
		t.Fatalf("expected full multiline Command preserved, got %q", cmdTool.Command)
	}
	if cmdTool.ToolStatus != "failed" {
		t.Fatalf("declined commandExecution should normalize to failed and ignore late delta, got %q", cmdTool.ToolStatus)
	}
	if cmdTool.ToolDetail != "denied by policy" {
		t.Fatalf("late outputDelta overwrote completed detail: got %q", cmdTool.ToolDetail)
	}
	fcTool := tools[1]
	if !strings.Contains(fcTool.ToolName, "driver_codex.go") || fcTool.TargetPath == "" || !strings.Contains(fcTool.ToolDetail, "+line") {
		t.Fatalf("fileChange summary/detail incomplete: %+v", fcTool)
	}
	if len(plans) != 1 || len(plans[0].PlanSteps) != 2 || plans[0].PlanSteps[0].Status != "completed" {
		t.Fatalf("expected 1 updated EntryPlan with 2 completed steps, got %+v", plans)
	}
}

func TestCodexSubagentStripsInheritedMainTurnsAndGuardsMainThread(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	tr.serve(func(req map[string]any, send func(any)) {
		id := req["id"]
		params := mapVal(req, "params")
		switch strVal(req, "method") {
		case "initialize":
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "thread/start":
			send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-main"}}})
		case "model/list", "collaborationMode/list", "permissionProfile/list", "skills/list":
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "plugin/installed":
			send(map[string]any{"id": id, "result": map[string]any{"marketplaces": []any{}}})
		case "app/installed":
			send(map[string]any{"id": id, "result": map[string]any{"apps": []any{}}})
		case "turn/start":
			send(map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "t-main-1"}}})
			go func() {
				send(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": "th-main", "turn": map[string]any{"id": "t-main-1"}}})
				send(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "th-main", "delta": "Main answer"}})
				send(map[string]any{"method": "item/started", "params": map[string]any{
					"threadId": "th-main",
					"item": map[string]any{
						"id":                "col-1",
						"type":              "collabAgentToolCall",
						"tool":              "spawnAgent",
						"prompt":            "Audit driver_codex.go",
						"receiverThreadIds": []string{"th-main", "th-sub-fork"},
						"status":            "completed",
					},
				}})
				send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "th-main"}})
			}()
		case "thread/read":
			tid := strVal(params, "threadId")
			incTurns, _ := params["includeTurns"].(bool)
			if tid == "th-main" && incTurns {
				t.Errorf("ReadSubagentThread must never call thread/read(includeTurns=true) for main thread %q", tid)
				send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-main"}}})
				return
			}
			if tid == "th-main" {
				send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-main", "title": "Main"}}})
				return
			}
			send(map[string]any{"id": id, "result": map[string]any{
				"thread": map[string]any{
					"id": tid,
					"turns": []any{
						map[string]any{
							"id": "t-main-1",
							"items": []any{
								map[string]any{"id": "mu-1", "type": "userMessage", "content": []any{map[string]any{"type": "text", "text": "Main question"}}},
								map[string]any{"id": "ma-1", "type": "agentMessage", "text": "Main answer"},
							},
						},
						map[string]any{
							"id": "t-sub-1",
							"items": []any{
								map[string]any{"id": "su-1", "type": "userMessage", "content": []any{map[string]any{"type": "text", "text": "Audit driver_codex.go"}}},
								map[string]any{"id": "sc-1", "type": "commandExecution", "command": []string{"go", "test", "./..."}, "aggregatedOutput": "ok 中文测试", "status": "completed"},
								map[string]any{"id": "sa-1", "type": "agentMessage", "text": "Subagent finished."},
							},
						},
					},
				},
			}})
		default:
			if id != nil {
				send(map[string]any{"id": id, "result": map[string]any{}})
			}
		}
	})

	opts := SessionOpts{Cwd: "."}
	opts.Agent.ID = "codex"
	opts.Agent.StructuredMode = "codex-rpc"
	sess, err := NewSessionWithTransport(context.Background(), tr, opts)
	if err != nil {
		t.Fatalf("codex start failed: %v", err)
	}
	defer sess.Close()

	if err := sess.SendPrompt(context.Background(), "Main question"); err != nil {
		t.Fatalf("SendPrompt failed: %v", err)
	}
	waitSnap(t, sess, func(sn Snapshot) bool {
		return sn.State == StateDone && len(sn.SideThreads) > 0
	}, "subagent spawned")

	subs := sess.SubagentThreads()
	if len(subs) != 1 {
		t.Fatalf("expected 1 subagent thread, got %d", len(subs))
	}
	if subs[0].ThreadID != "th-sub-fork" {
		t.Fatalf("expected main thread filtered out, got ThreadID=%q", subs[0].ThreadID)
	}
	if err := sess.RefreshSubagentThread(context.Background(), subs[0].ID); err != nil {
		t.Fatalf("RefreshSubagentThread failed: %v", err)
	}
	got, _ := sess.SideThread(subs[0].ID)
	if len(got.Messages) != 3 {
		t.Fatalf("expected 3 subagent-only messages (main turn stripped), got %+v", got.Messages)
	}
	for _, m := range got.Messages {
		if strings.Contains(m.Text, "Main question") || strings.Contains(m.Text, "Main answer") {
			t.Fatalf("inherited main session leaked into subagent messages: %+v", got.Messages)
		}
	}

	// Guard main thread ID directly.
	drv := sess.driver.(SubagentDriver)
	mainMsgs, err := drv.ReadSubagentThread(context.Background(), "th-main")
	if err != nil || len(mainMsgs) != 0 {
		t.Fatalf("ReadSubagentThread(th-main) = (%+v, %v), want empty nil", mainMsgs, err)
	}
}

func TestStripInheritedMainSessionMessagesFallbacks(t *testing.T) {
	inherited := []SideMessage{
		{ID: "u1", Role: "user", Text: "Main prompt"},
		{ID: "a1", Role: "assistant", Text: "Main reply"},
		{ID: "u2", Role: "user", Text: "Inspect foo.go carefully"},
		{ID: "a2", Role: "assistant", Text: "Sub reply"},
	}

	// Match by subPrompt when mainEntries is empty.
	byPrompt := stripInheritedMainSessionMessages(inherited, "Inspect foo.go carefully", nil)
	if len(byPrompt) != 2 || byPrompt[0].Text != "Inspect foo.go carefully" {
		t.Fatalf("subPrompt strip failed: %+v", byPrompt)
	}

	// Match by mainEntries when subPrompt is empty.
	mainEntries := []Entry{{ID: "me-1", Kind: EntryUser, Text: "Main prompt"}}
	byMain := stripInheritedMainSessionMessages(inherited, "", mainEntries)
	if len(byMain) != 2 || byMain[0].Text != "Inspect foo.go carefully" {
		t.Fatalf("mainEntries strip failed: %+v", byMain)
	}
}
