package agentproto

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCodexPersistentBTWAndSubagentThread(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	var mu sync.Mutex
	var forkParams []map[string]any
	var turnParams []map[string]any
	var readParams []map[string]any

	tr.serve(func(req map[string]any, send func(any)) {
		method := strVal(req, "method")
		id := req["id"]
		params := mapVal(req, "params")
		switch method {
		case "initialize":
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
			send(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
		case "plugin/installed":
			send(map[string]any{"id": id, "result": map[string]any{"marketplaces": []any{}}})
		case "app/installed":
			send(map[string]any{"id": id, "result": map[string]any{"apps": []any{}}})
		case "thread/fork":
			mu.Lock()
			forkParams = append(forkParams, params)
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "th-btw-persist"}}})
		case "turn/start":
			mu.Lock()
			turnParams = append(turnParams, params)
			n := len(turnParams)
			mu.Unlock()
			tid := strVal(params, "threadId")
			send(map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "turn-" + tid}}})
			go func() {
				reply := "reply-1"
				if tid == "th-btw-persist" && n >= 2 {
					reply = "reply-2-followup"
				} else if tid == "th-sub-1" {
					reply = "subagent-direct-reply"
				}
				send(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": tid, "delta": reply}})
				send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": tid}})
			}()
		case "thread/read":
			mu.Lock()
			readParams = append(readParams, params)
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{
				"thread": map[string]any{
					"id": "th-sub-1",
					"turns": []any{
						map[string]any{
							"items": []any{
								map[string]any{"id": "u1", "type": "userMessage", "content": []any{map[string]any{"type": "text", "text": "Audit RPC handlers"}}},
								map[string]any{"id": "c1", "type": "commandExecution", "command": "go test ./...", "aggregatedOutput": "ok", "status": "completed"},
								map[string]any{"id": "f1", "type": "fileChange", "path": "driver_codex.go", "status": "completed"},
								map[string]any{"id": "a1", "type": "agentMessage", "text": "All handlers look clean."},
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

	caps := sess.Snapshot().EffectiveCapabilities()
	if !caps.SideChat || !caps.SubagentInspect || !caps.SubagentChat {
		t.Fatalf("expected codex SideChat+SubagentInspect+SubagentChat, got %+v", caps)
	}

	// Open persistent /btw thread without initial question, then send 2 turns.
	st, err := sess.OpenBTWThread(context.Background(), "")
	if err != nil {
		t.Fatalf("OpenBTWThread failed: %v", err)
	}
	if !st.CanSend || st.ThreadID != "th-btw-persist" {
		t.Fatalf("unexpected BTW state: %+v", st)
	}
	if err := sess.SendBTWMessage(context.Background(), st.ID, "first side Q"); err != nil {
		t.Fatalf("first SendBTWMessage failed: %v", err)
	}
	if err := sess.SendBTWMessage(context.Background(), st.ID, "second side Q"); err != nil {
		t.Fatalf("second SendBTWMessage failed: %v", err)
	}

	mu.Lock()
	if len(forkParams) != 1 {
		mu.Unlock()
		t.Fatalf("expected single thread/fork reused across turns, got %d", len(forkParams))
	}
	if eph, _ := forkParams[0]["ephemeral"].(bool); !eph {
		mu.Unlock()
		t.Fatalf("expected ephemeral=true on BTW fork, got %+v", forkParams[0])
	}
	if exc, _ := forkParams[0]["excludeTurns"].(bool); !exc {
		mu.Unlock()
		t.Fatalf("expected excludeTurns=true on BTW fork, got %+v", forkParams[0])
	}
	if len(turnParams) != 2 || strVal(turnParams[0], "threadId") != "th-btw-persist" || strVal(turnParams[1], "threadId") != "th-btw-persist" {
		mu.Unlock()
		t.Fatalf("expected 2 BTW turns on same side threadId, got %+v", turnParams)
	}
	for i, tp := range turnParams {
		if strVal(tp, "approvalPolicy") != "never" || strVal(mapVal(tp, "sandboxPolicy"), "type") != "readOnly" {
			mu.Unlock()
			t.Fatalf("expected readOnly/never sandbox on BTW turn %d, got %+v", i, tp)
		}
	}
	mu.Unlock()

	gotBTW, ok := sess.SideThread(st.ID)
	if !ok || len(gotBTW.Messages) != 4 || gotBTW.Messages[1].Text != "reply-1" || gotBTW.Messages[3].Text != "reply-2-followup" {
		t.Fatalf("unexpected persistent BTW messages: ok=%v %+v", ok, gotBTW.Messages)
	}
	sess.CloseSideThread(st.ID)
	if _, ok := sess.SideThread(st.ID); ok {
		t.Fatalf("expected closed BTW thread removed from SideThreads")
	}

	// Subagent inspect + backend turn parsing + direct reply.
	sub := sess.OpenSubagentView(ActivityCard{
		ID:        "act-sub-1",
		Kind:      "subagent",
		Title:     "Audit RPC",
		Status:    "running",
		ThreadIDs: []string{"th-sub-1"},
	}, "th-sub-1")
	if !sub.CanInspect || !sub.CanSend {
		t.Fatalf("expected codex subagent CanInspect+CanSend, got %+v", sub)
	}
	if sess.SubagentCount() != 1 {
		t.Fatalf("expected SubagentCount=1, got %d", sess.SubagentCount())
	}
	if err := sess.RefreshSubagentThread(context.Background(), sub.ID); err != nil {
		t.Fatalf("RefreshSubagentThread failed: %v", err)
	}
	mu.Lock()
	if len(readParams) != 1 || strVal(readParams[0], "threadId") != "th-sub-1" || readParams[0]["includeTurns"] != true {
		mu.Unlock()
		t.Fatalf("unexpected thread/read params: %+v", readParams)
	}
	mu.Unlock()

	gotSub, _ := sess.SideThread(sub.ID)
	if len(gotSub.Messages) != 4 || gotSub.Messages[0].Role != "user" || gotSub.Messages[1].Role != "tool" || gotSub.Messages[2].Role != "tool" || gotSub.Messages[3].Text != "All handlers look clean." {
		t.Fatalf("unexpected parsed subagent transcript: %+v", gotSub.Messages)
	}
	// Updating ActivityCard after backend turns loaded must NOT overwrite real transcript.
	sess.mu.Lock()
	sess.syncSubagentFromActivityLocked(ActivityCard{
		ID:        "act-sub-1",
		Kind:      "subagent",
		Title:     "Audit RPC",
		Status:    "done",
		ThreadIDs: []string{"th-sub-1"},
		Output:    "stale summary",
	})
	sess.mu.Unlock()
	gotSub, _ = sess.SideThread(sub.ID)
	if gotSub.Status != "done" || len(gotSub.Messages) != 4 || gotSub.Messages[3].Text != "All handlers look clean." {
		t.Fatalf("activity sync clobbered backend transcript: %+v", gotSub)
	}
	if err := sess.SendSubagentMessage(context.Background(), sub.ID, "check error paths too"); err != nil {
		t.Fatalf("SendSubagentMessage failed: %v", err)
	}
	mu.Lock()
	lastTurn := turnParams[len(turnParams)-1]
	mu.Unlock()
	if strVal(lastTurn, "threadId") != "th-sub-1" {
		t.Fatalf("expected direct message on subagent thread th-sub-1, got %+v", lastTurn)
	}
	if _, hasSandbox := lastTurn["sandboxPolicy"]; hasSandbox {
		t.Fatalf("subagent direct turn should not force readOnly sandbox: %+v", lastTurn)
	}
	gotSub, _ = sess.SideThread(sub.ID)
	if last := gotSub.Messages[len(gotSub.Messages)-1]; last.Role != "assistant" || last.Text != "subagent-direct-reply" {
		t.Fatalf("expected subagent direct reply appended, got %+v", gotSub.Messages)
	}
	// Closing a subagent view preserves its state for reopening.
	sess.CloseSideThread(sub.ID)
	if _, ok := sess.SideThread(sub.ID); !ok {
		t.Fatalf("CloseSideThread must preserve subagent state")
	}
}

func TestCodexMultipleBTWSessionsIsolatedAndOrdered(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	var mu sync.Mutex
	forkIdx := 0
	var turnTIDs []string

	tr.serve(func(req map[string]any, send func(any)) {
		method := strVal(req, "method")
		id := req["id"]
		params := mapVal(req, "params")
		switch method {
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
		case "thread/fork":
			mu.Lock()
			forkIdx++
			tid := "th-btw-" + string(rune('0'+forkIdx))
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": tid}}})
		case "turn/start":
			tid := strVal(params, "threadId")
			var txt string
			for _, in := range sliceVal(params, "input") {
				if im, ok := in.(map[string]any); ok {
					txt += strVal(im, "text")
				}
			}
			mu.Lock()
			turnTIDs = append(turnTIDs, tid+":"+txt)
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{"turn": map[string]any{"id": "turn-" + tid}}})
			go func() {
				send(map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": tid, "delta": "ans(" + tid + "):" + txt}})
				send(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": tid}})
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

	b1, err := sess.OpenBTWThread(context.Background(), "")
	if err != nil {
		t.Fatalf("open btw 1: %v", err)
	}
	b2, err := sess.OpenBTWThread(context.Background(), "")
	if err != nil {
		t.Fatalf("open btw 2: %v", err)
	}
	b3, err := sess.OpenBTWThread(context.Background(), "")
	if err != nil {
		t.Fatalf("open btw 3: %v", err)
	}
	if b1.ID == b2.ID || b2.ID == b3.ID || b1.ThreadID == b2.ThreadID || b2.ThreadID == b3.ThreadID {
		t.Fatalf("expected distinct BTW IDs and ThreadIDs: %+v %+v %+v", b1, b2, b3)
	}
	if sess.BTWCount() != 3 {
		t.Fatalf("expected BTWCount=3, got %d", sess.BTWCount())
	}

	// Interleave turns across the 3 independent BTW threads.
	if err := sess.SendBTWMessage(context.Background(), b1.ID, "q1"); err != nil {
		t.Fatalf("b1 turn 1: %v", err)
	}
	if err := sess.SendBTWMessage(context.Background(), b3.ID, "q3"); err != nil {
		t.Fatalf("b3 turn 1: %v", err)
	}
	if err := sess.SendBTWMessage(context.Background(), b2.ID, "q2"); err != nil {
		t.Fatalf("b2 turn 1: %v", err)
	}
	if err := sess.SendBTWMessage(context.Background(), b1.ID, "q1-follow"); err != nil {
		t.Fatalf("b1 turn 2: %v", err)
	}

	// Stable creation order even though b1 was updated most recently.
	list := sess.BTWThreads()
	if len(list) != 3 || list[0].ID != b1.ID || list[1].ID != b2.ID || list[2].ID != b3.ID {
		t.Fatalf("expected stable creation order [b1,b2,b3], got %+v", list)
	}
	if list[0].Messages[3].Text != "ans(th-btw-1):q1-follow" || list[1].Messages[1].Text != "ans(th-btw-2):q2" || list[2].Messages[1].Text != "ans(th-btw-3):q3" {
		t.Fatalf("isolated BTW replies mismatched: %+v", list)
	}

	// Closing BTW #2 removes only BTW #2; #1 and #3 remain live.
	sess.CloseSideThread(b2.ID)
	if sess.BTWCount() != 2 {
		t.Fatalf("expected BTWCount=2 after closing b2, got %d", sess.BTWCount())
	}
	if _, ok := sess.SideThread(b2.ID); ok {
		t.Fatalf("b2 should be closed")
	}
	if err := sess.SendBTWMessage(context.Background(), b3.ID, "q3-follow"); err != nil {
		t.Fatalf("b3 should stay usable after closing b2: %v", err)
	}
	g3, ok := sess.SideThread(b3.ID)
	if !ok || len(g3.Messages) != 4 || g3.Messages[3].Text != "ans(th-btw-3):q3-follow" {
		t.Fatalf("unexpected b3 follow-up state: ok=%v %+v", ok, g3.Messages)
	}
}

func TestACPPersistentBTWAndReadOnlySubagentGating(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	var mu sync.Mutex
	var closedIDs []string
	var forkPrompts int

	tr.serve(func(req map[string]any, send func(any)) {
		method := strVal(req, "method")
		id := req["id"]
		params := mapVal(req, "params")
		switch method {
		case "initialize":
			send(map[string]any{"id": id, "result": map[string]any{
				"agentCapabilities": map[string]any{
					"sessionCapabilities": map[string]any{"fork": map[string]any{}},
				},
			}})
		case "session/new":
			send(map[string]any{"id": id, "result": map[string]any{"sessionId": "acp-main"}})
		case "session/fork":
			send(map[string]any{"id": id, "result": map[string]any{"sessionId": "acp-side-1"}})
		case "session/prompt":
			if strVal(params, "sessionId") == "acp-side-1" {
				mu.Lock()
				forkPrompts++
				n := forkPrompts
				mu.Unlock()
				txt := "acp-turn-1"
				if n == 2 {
					txt = "acp-turn-2"
				}
				send(map[string]any{"method": "session/update", "params": map[string]any{
					"sessionId": "acp-side-1",
					"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": txt}},
				}})
			}
			send(map[string]any{"id": id, "result": map[string]any{}})
		case "session/close":
			mu.Lock()
			closedIDs = append(closedIDs, strVal(params, "sessionId"))
			mu.Unlock()
			send(map[string]any{"id": id, "result": map[string]any{}})
		}
	})

	opts := SessionOpts{Cwd: "."}
	opts.Agent.ID = "agy"
	opts.Agent.StructuredMode = "acp"
	sess, err := NewSessionWithTransport(context.Background(), tr, opts)
	if err != nil {
		t.Fatalf("acp start failed: %v", err)
	}
	defer sess.Close()

	caps := sess.Snapshot().EffectiveCapabilities()
	if !caps.SideChat || !caps.SubagentInspect || caps.SubagentChat {
		t.Fatalf("unexpected ACP side/subagent caps: %+v", caps)
	}

	st, err := sess.OpenBTWThread(context.Background(), "")
	if err != nil {
		t.Fatalf("ACP OpenBTWThread failed: %v", err)
	}
	if err := sess.SendBTWMessage(context.Background(), st.ID, "q1"); err != nil {
		t.Fatalf("ACP turn 1 failed: %v", err)
	}
	if err := sess.SendBTWMessage(context.Background(), st.ID, "q2"); err != nil {
		t.Fatalf("ACP turn 2 failed: %v", err)
	}
	mu.Lock()
	if len(closedIDs) != 0 {
		mu.Unlock()
		t.Fatalf("expected forkID kept open across turns, closed early: %v", closedIDs)
	}
	mu.Unlock()

	sess.CloseSideThread(st.ID)
	mu.Lock()
	if len(closedIDs) != 1 || closedIDs[0] != "acp-side-1" {
		mu.Unlock()
		t.Fatalf("expected session/close on acp-side-1, got %v", closedIDs)
	}
	mu.Unlock()

	// ACP subagent is inspectable read-only (SubagentChat=false).
	sub := sess.OpenSubagentView(ActivityCard{
		ID:        "acp-sub-1",
		Kind:      "subagent",
		Title:     "Scanner",
		Prompt:    "Scan repo",
		Status:    "done",
		Output:    "Clean scan",
		ThreadIDs: []string{"ext-1"},
	}, "ext-1")
	if !sub.CanInspect || sub.CanSend {
		t.Fatalf("expected ACP subagent CanInspect=true, CanSend=false, got %+v", sub)
	}
	err = sess.SendSubagentMessage(context.Background(), sub.ID, "hello?")
	if err == nil || !strings.Contains(err.Error(), "does not support") {
		t.Fatalf("expected unsupported error for read-only subagent send, got %v", err)
	}
}

func TestSubagentThreadsStableOrderAndChangeAwareRefresh(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	var mu sync.Mutex
	turnStep := 0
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
		case "thread/read":
			mu.Lock()
			step := turnStep
			mu.Unlock()
			items := []any{
				map[string]any{"id": "i1", "type": "userMessage", "content": []any{map[string]any{"type": "text", "text": "audit"}}},
			}
			if step >= 1 {
				items = append(items, map[string]any{"id": "i2", "type": "agentMessage", "text": "finished audit"})
			}
			send(map[string]any{
				"id": id,
				"result": map[string]any{
					"thread": map[string]any{
						"id":    "th-sub-a",
						"turns": []any{map[string]any{"id": "t1", "items": items}},
					},
				},
			})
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

	base := time.Now().Add(-10 * time.Second)
	s1 := sess.OpenSubagentView(ActivityCard{ID: "a1", Kind: "subagent", Title: "Sub A", Status: "running", ThreadIDs: []string{"th-sub-a"}, StartedAt: base, UpdatedAt: base}, "th-sub-a")
	s2 := sess.OpenSubagentView(ActivityCard{ID: "a2", Kind: "subagent", Title: "Sub B", Status: "done", ThreadIDs: []string{"th-sub-b"}, StartedAt: base.Add(time.Second), UpdatedAt: base.Add(5 * time.Second)}, "th-sub-b")

	// Even after refreshing Sub A (newer UpdatedAt), SubagentThreads keeps creation order [A, B].
	var changes atomic.Int32
	sess.OnChange(func() { changes.Add(1) })
	if err := sess.RefreshSubagentThread(context.Background(), s1.ID); err != nil {
		t.Fatalf("first refresh failed: %v", err)
	}
	afterFirst, _ := sess.SideThread(s1.ID)
	if len(afterFirst.Messages) != 1 || afterFirst.Messages[0].Text != "audit" {
		t.Fatalf("expected 1 message 'audit' after first refresh, got %+v", afterFirst.Messages)
	}
	t1 := afterFirst.UpdatedAt

	// Identical transcript must NOT bump UpdatedAt (change-aware refresh).
	time.Sleep(15 * time.Millisecond)
	if err := sess.RefreshSubagentThread(context.Background(), s1.ID); err != nil {
		t.Fatalf("second identical refresh failed: %v", err)
	}
	afterSecond, _ := sess.SideThread(s1.ID)
	if !afterSecond.UpdatedAt.Equal(t1) {
		t.Fatalf("expected UpdatedAt unchanged on identical transcript refresh: %v -> %v", t1, afterSecond.UpdatedAt)
	}

	// New message updates transcript, bumps UpdatedAt, fires OnChange, and preserves creation order.
	beforeThirdChanges := changes.Load()
	mu.Lock()
	turnStep = 1
	mu.Unlock()
	if err := sess.RefreshSubagentThread(context.Background(), s1.ID); err != nil {
		t.Fatalf("third refresh failed: %v", err)
	}
	afterThird, _ := sess.SideThread(s1.ID)
	if len(afterThird.Messages) != 2 || afterThird.Messages[1].Text != "finished audit" {
		t.Fatalf("expected 2 messages after third refresh, got %+v", afterThird.Messages)
	}
	if !afterThird.UpdatedAt.After(t1) {
		t.Fatalf("expected UpdatedAt to advance on new message: %v -> %v", t1, afterThird.UpdatedAt)
	}
	if changes.Load() <= beforeThirdChanges {
		t.Fatalf("expected OnChange on new message, before=%d after=%d", beforeThirdChanges, changes.Load())
	}
	list := sess.SubagentThreads()
	if len(list) != 2 || list[0].ID != s1.ID || list[1].ID != s2.ID {
		t.Fatalf("expected stable creation order [A, B], got %+v", list)
	}
}
