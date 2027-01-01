package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

func TestACPSetModelResolvesCustomProviderWireID(t *testing.T) {
	pp := NewPipePair()
	preset, ok := agentcli.FindPreset("minimax")
	if !ok {
		t.Fatal("missing minimax preset")
	}

	var mu sync.Mutex
	var gotValues []string

	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		const wireDeepSeek = "custom_provider:gotta-gateway/deepseek/deepseek-v4.1-flash"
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
						"sessionId": "mvs-test-1",
						"models": map[string]any{
							"currentModelId": "minimax/MiniMax-M4",
							"availableModels": []map[string]any{
								{"modelId": "minimax/MiniMax-M4", "name": "M4"},
								{"modelId": wireDeepSeek, "name": "deepseek/deepseek-v4.1-flash"},
							},
						},
						"configOptions": []map[string]any{
							{
								"id":           "model",
								"category":     "model",
								"currentValue": "minimax/MiniMax-M4",
								"options": []map[string]any{
									{"value": "minimax/MiniMax-M4", "name": "M4"},
									{"value": wireDeepSeek, "name": "deepseek/deepseek-v4.1-flash"},
								},
							},
						},
					},
				})
			case "session/set_config_option":
				var p map[string]any
				_ = json.Unmarshal(env.Params, &p)
				val := strVal(p, "value")
				mu.Lock()
				gotValues = append(gotValues, val)
				mu.Unlock()
				if val != wireDeepSeek && val != "minimax/MiniMax-M4" {
					_ = wr.writeJSON(map[string]any{
						"id":    env.ID,
						"error": map[string]any{"code": -32602, "message": "Invalid params: Model selection is not advertised."},
					})
					continue
				}
				_ = wr.writeJSON(map[string]any{
					"id": env.ID,
					"result": map[string]any{
						"configOptions": []map[string]any{
							{
								"id":           "model",
								"category":     "model",
								"currentValue": val,
							},
						},
					},
				})
			case "session/set_model":
				_ = wr.writeJSON(map[string]any{
					"id":    env.ID,
					"error": map[string]any{"code": -32602, "message": "Invalid params: Model selection is not advertised."},
				})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	// Start with plain config ID (without custom_provider: prefix).
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{
		Agent: preset,
		Cwd:   t.TempDir(),
		Model: "gotta-gateway/deepseek/deepseek-v4.1-flash",
	})
	if err != nil {
		t.Fatalf("NewSessionWithTransport failed: %v", err)
	}
	defer sess.Close()

	const wantWire = "custom_provider:gotta-gateway/deepseek/deepseek-v4.1-flash"
	waitSnap(t, sess, func(s Snapshot) bool {
		return s.SessionID == "mvs-test-1" && s.Usage.Model == wantWire
	}, "startup model resolved to custom_provider wire ID")

	// Switch away and switch back at runtime using plain config ID.
	if err := sess.SetModel(ctx, "minimax/MiniMax-M4"); err != nil {
		t.Fatalf("SetModel(M4): %v", err)
	}
	if err := sess.SetModel(ctx, "gotta-gateway/deepseek/deepseek-v4.1-flash"); err != nil {
		t.Fatalf("SetModel(plain deepseek): %v", err)
	}
	waitSnap(t, sess, func(s Snapshot) bool {
		return s.Usage.Model == wantWire
	}, "runtime SetModel resolved to custom_provider wire ID")

	mu.Lock()
	vals := append([]string(nil), gotValues...)
	mu.Unlock()
	if len(vals) < 3 {
		t.Fatalf("expected at least 3 set_config_option calls, got %v", vals)
	}
	for i, v := range vals {
		if strings.HasPrefix(v, "gotta-gateway/") {
			t.Fatalf("call %d sent unprefixed wire ID %q", i, v)
		}
	}
}

type failingModelDriver struct {
	fakeMultimodalDriver
	err error
}

func (f *failingModelDriver) SetModel(context.Context, string) error {
	return f.err
}

func TestSessionSetModelRollsBackOnDriverError(t *testing.T) {
	sess := &Session{
		driver: &failingModelDriver{err: errors.New("model not advertised")},
		snap: Snapshot{
			AgentID:  "minimax",
			Protocol: "acp",
			State:    StateIdle,
			Usage:    Usage{Model: "minimax/MiniMax-M4"},
			AvailableModels: []ModelOption{
				{ID: "minimax/MiniMax-M4", Name: "M4", ContextWindow: 400000, ThinkingLevels: []string{"low", "high"}},
				{ID: "gotta-gateway/bad-model", Name: "Bad", ContextWindow: 100000},
			},
			AvailableThinking: []string{"low", "high"},
			ThinkingLevel:     "high",
			ContextWindow:     400000,
		},
	}
	err := sess.SetModel(context.Background(), "gotta-gateway/bad-model")
	if err == nil {
		t.Fatal("expected error from failing driver")
	}
	snap := sess.Snapshot()
	if snap.Usage.Model != "minimax/MiniMax-M4" {
		t.Fatalf("Usage.Model = %q, want rollback to minimax/MiniMax-M4", snap.Usage.Model)
	}
	if snap.ContextWindow != 400000 {
		t.Fatalf("ContextWindow = %d, want rollback to 400000", snap.ContextWindow)
	}
	if snap.ThinkingLevel != "high" || len(snap.AvailableThinking) != 2 {
		t.Fatalf("thinking state not rolled back: level=%q opts=%v", snap.ThinkingLevel, snap.AvailableThinking)
	}
}

func TestACPAgyTurboModeInjectionAndLiveToggle(t *testing.T) {
	pp := NewPipePair()
	preset, ok := agentcli.FindPreset("agy")
	if !ok {
		t.Fatal("missing agy preset")
	}

	var mu sync.Mutex
	var gotModes []string
	approvedCh := make(chan string, 4)
	permRespCh := make(chan struct{}, 4)

	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		permSeq := 0
		for sc.Scan() {
			var env rpcEnvelope
			if json.Unmarshal(sc.Bytes(), &env) != nil {
				continue
			}
			// Handle client response to session/request_permission.
			if env.Method == "" && len(env.Result) > 0 {
				var res struct {
					Outcome struct {
						Outcome  string `json:"outcome"`
						OptionID string `json:"optionId"`
					} `json:"outcome"`
				}
				if json.Unmarshal(env.Result, &res) == nil && res.Outcome.Outcome != "" {
					approvedCh <- res.Outcome.Outcome + ":" + res.Outcome.OptionID
					permRespCh <- struct{}{}
				}
				continue
			}
			switch env.Method {
			case "initialize":
				_ = wr.writeJSON(map[string]any{
					"id":     env.ID,
					"result": map[string]any{"protocolVersion": 1},
				})
			case "session/new":
				_ = wr.writeJSON(map[string]any{
					"id": env.ID,
					"result": map[string]any{
						"sessionId": "agy-test-1",
						"modes": map[string]any{
							"currentModeId": "auto",
							"availableModes": []map[string]any{
								{"id": "default", "name": "Default", "description": "Ask before edits and commands"},
								{"id": "acceptEdits", "name": "Accept edits", "description": "Approve file edits"},
								{"id": "auto", "name": "Auto", "description": "Approve edits and safe commands"},
								{"id": "plan", "name": "Plan", "description": "Plan carefully"},
							},
						},
					},
				})
			case "session/set_mode":
				var p map[string]any
				_ = json.Unmarshal(env.Params, &p)
				mid := strVal(p, "modeId")
				mu.Lock()
				gotModes = append(gotModes, mid)
				mu.Unlock()
				_ = wr.writeJSON(map[string]any{"id": env.ID, "result": map[string]any{}})
				// Echo current_mode_update like real agy acp does.
				_ = wr.writeJSON(map[string]any{
					"method": "session/update",
					"params": map[string]any{
						"sessionId": "agy-test-1",
						"update": map[string]any{
							"sessionUpdate": "current_mode_update",
							"currentModeId": mid,
						},
					},
				})
			case "session/prompt":
				permSeq++
				reqID := append(json.RawMessage(nil), env.ID...)
				seq := permSeq
				go func() {
					_ = wr.writeJSON(map[string]any{
						"id":     json.RawMessage(`"perm-` + string(rune('0'+seq)) + `"`),
						"method": "session/request_permission",
						"params": map[string]any{
							"sessionId": "agy-test-1",
							"toolCall":  map[string]any{"kind": "execute", "title": "echo hi"},
							"options": []map[string]any{
								{"optionId": "allow_once", "name": "Allow", "kind": "allow_once"},
								{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
							},
						},
					})
					<-permRespCh
					_ = wr.writeJSON(map[string]any{"id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
				}()
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{
		Agent: preset,
		Cwd:   t.TempDir(),
		Yolo:  true,
	})
	if err != nil {
		t.Fatalf("NewSessionWithTransport failed: %v", err)
	}
	defer sess.Close()

	snap := waitSnap(t, sess, func(s Snapshot) bool {
		return s.SessionID == "agy-test-1" && s.Mode == "yolo" && len(s.AvailableModes) == 5
	}, "agy startup with Yolo=true reflects Turbo mode and injects yolo option")

	// Check order: default, acceptEdits, auto, yolo, plan.
	var ids []string
	for _, m := range snap.AvailableModes {
		ids = append(ids, m.ID)
	}
	if strings.Join(ids, ",") != "default,acceptEdits,auto,yolo,plan" {
		t.Fatalf("AvailableModes order = %v, want [default acceptEdits auto yolo plan]", ids)
	}
	if !snap.Yolo {
		t.Fatal("expected snap.Yolo=true when started in Turbo mode")
	}

	// 1. Incoming permission request in Turbo mode auto-approves without PendingApproval.
	if err := sess.SendPrompt(ctx, "step 1"); err != nil {
		t.Fatalf("SendPrompt 1: %v", err)
	}
	select {
	case got := <-approvedCh:
		if got != "selected:allow_once" {
			t.Fatalf("Turbo auto-approve got %q, want selected:allow_once", got)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for Turbo auto-approval")
	}
	waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateIdle || s.State == StateDone }, "turn 1 done")

	// 2. Switch to default (Request Review) -> clears Yolo and prompts user.
	if err := sess.SetMode(ctx, "default"); err != nil {
		t.Fatalf("SetMode(default): %v", err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool { return s.Mode == "default" && !s.Yolo }, "switched to default")
	if err := sess.SendPrompt(ctx, "step 2"); err != nil {
		t.Fatalf("SendPrompt 2: %v", err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool { return s.PendingApproval != nil && !s.PendingApproval.Resolved }, "default mode prompts PendingApproval")
	if err := sess.RespondApproval(snap.PendingApproval.ApprovalID, "allow_once", "Allow", true); err != nil {
		t.Fatalf("RespondApproval: %v", err)
	}
	<-approvedCh
	waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateIdle || s.State == StateDone }, "turn 2 done")

	// 3. Switch back to yolo (Turbo) -> forwards "auto", ignores "auto" echo, keeps Mode=="yolo" & auto-approves.
	if err := sess.SetMode(ctx, "yolo"); err != nil {
		t.Fatalf("SetMode(yolo): %v", err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool { return s.Mode == "yolo" && s.Yolo }, "switched back to yolo")
	// Give echo a brief moment to prove it does not clobber Mode back to auto.
	time.Sleep(50 * time.Millisecond)
	if got := sess.Snapshot().Mode; got != "yolo" {
		t.Fatalf("auto echo clobbered Mode to %q, want yolo", got)
	}
	if err := sess.SendPrompt(ctx, "step 3"); err != nil {
		t.Fatalf("SendPrompt 3: %v", err)
	}
	select {
	case got := <-approvedCh:
		if got != "selected:allow_once" {
			t.Fatalf("Turbo re-enabled auto-approve got %q, want selected:allow_once", got)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for Turbo re-enabled auto-approval")
	}

	mu.Lock()
	modesSent := append([]string(nil), gotModes...)
	mu.Unlock()
	if strings.Join(modesSent, ",") != "default,auto" {
		t.Fatalf("ACP session/set_mode calls = %v, want [default auto]", modesSent)
	}
}

func TestMiniMaxACPMetaThinkingLevelsAndInitSync(t *testing.T) {
	pp := NewPipePair()
	preset, ok := agentcli.FindPreset("minimax")
	if !ok {
		t.Fatal("missing minimax preset")
	}

	const wireModel = "custom_provider:gotta-gateway/deepseek/deepseek-v4.1-flash"
	var mu sync.Mutex
	var gotModelCalls []string
	var gotThinkingCalls []string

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
						"protocolVersion":   1,
						"agentCapabilities": map[string]any{},
					},
				})
			case "session/new":
				// Simulate mcode acp omitting thinkingEffort on session/new even though
				// _meta["minimax-code/model"].thinking.effortOptions is present.
				_ = wr.writeJSON(map[string]any{
					"id": env.ID,
					"result": map[string]any{
						"sessionId": "mm-meta-1",
						"configOptions": []map[string]any{
							{
								"id":           "model",
								"category":     "model",
								"currentValue": wireModel,
								"options": []map[string]any{
									{
										"value": wireModel,
										"name":  "deepseek/deepseek-v4.1-flash",
										"_meta": map[string]any{
											"minimax-code/model": map[string]any{
												"contextLimit": 1000000,
												"thinking": map[string]any{
													"effortOptions": []string{"default", "low", "medium", "high", "xhigh", "max"},
													"defaultEffort": "default",
												},
											},
										},
									},
								},
							},
						},
					},
				})
			case "session/set_config_option":
				var params map[string]any
				_ = json.Unmarshal(env.Params, &params)
				cid, _ := params["configId"].(string)
				val, _ := params["value"].(string)
				curThought := "default"
				mu.Lock()
				if cid == "model" {
					gotModelCalls = append(gotModelCalls, val)
				} else if cid == "thinkingEffort" {
					gotThinkingCalls = append(gotThinkingCalls, val)
					curThought = val
				}
				mu.Unlock()
				_ = wr.writeJSON(map[string]any{
					"id": env.ID,
					"result": map[string]any{
						"configOptions": []map[string]any{
							{
								"id":           "model",
								"category":     "model",
								"currentValue": wireModel,
								"options": []map[string]any{
									{"value": wireModel, "name": "deepseek/deepseek-v4.1-flash"},
								},
							},
							{
								"id":           "thinkingEffort",
								"category":     "thought_level",
								"currentValue": curThought,
								"options": []map[string]any{
									{"value": "default", "name": "Default"},
									{"value": "low", "name": "Low"},
									{"value": "medium", "name": "Medium"},
									{"value": "high", "name": "High"},
									{"value": "xhigh", "name": "Xhigh"},
									{"value": "max", "name": "Max"},
								},
							},
						},
					},
				})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{
		Agent: preset,
		Cwd:   t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer sess.Close()

	snap := waitSnap(t, sess, func(s Snapshot) bool {
		return len(s.AvailableThinking) == 6 && s.ThinkingLevel == "default"
	}, "auto-sync attaches thinkingEffort")
	if len(snap.AvailableModels) != 1 || snap.AvailableModels[0].ContextWindow != 1000000 || len(snap.AvailableModels[0].ThinkingLevels) != 6 {
		t.Fatalf("expected _meta contextLimit and ThinkingLevels parsed, got %+v", snap.AvailableModels)
	}
	if err := sess.SetThinking(ctx, "high"); err != nil {
		t.Fatalf("SetThinking(high): %v", err)
	}
	snap = waitSnap(t, sess, func(s Snapshot) bool { return s.ThinkingLevel == "high" }, "thinking updated to high")

	mu.Lock()
	defer mu.Unlock()
	if strings.Join(gotModelCalls, ",") != wireModel {
		t.Fatalf("expected single auto-sync SetModel call [%s], got %v", wireModel, gotModelCalls)
	}
	if strings.Join(gotThinkingCalls, ",") != "high" {
		t.Fatalf("expected thinkingEffort call [high], got %v", gotThinkingCalls)
	}
}
