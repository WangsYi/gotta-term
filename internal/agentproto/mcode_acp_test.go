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

type mcodePipeTransport struct {
	pr  *io.PipeReader
	pw  *io.PipeWriter
	r   *io.PipeReader
	w   *io.PipeWriter
	err chan error
}

func newMCodePipeTransport() (*mcodePipeTransport, *io.PipeReader, *io.PipeWriter) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	return &mcodePipeTransport{
		pr:  c2sR,
		pw:  s2cW,
		r:   s2cR,
		w:   c2sW,
		err: make(chan error, 1),
	}, c2sR, s2cW
}

func (p *mcodePipeTransport) Reader() io.Reader { return p.r }
func (p *mcodePipeTransport) Writer() io.Writer { return p.w }
func (p *mcodePipeTransport) Wait() error {
	if e, ok := <-p.err; ok {
		return e
	}
	return nil
}
func (p *mcodePipeTransport) Close() error {
	_ = p.w.Close()
	_ = p.r.Close()
	select {
	case p.err <- nil:
	default:
	}
	return nil
}

func TestMiniMaxACPExtensionsAndPermissionMode(t *testing.T) {
	tr, srvR, srvW := newMCodePipeTransport()
	var mu sync.Mutex
	var methods []string
	var lastPermVal string
	var lastSteerText string
	var activeGoal string

	send := func(v any) {
		b, _ := json.Marshal(v)
		mu.Lock()
		_, _ = srvW.Write(append(b, '\n'))
		mu.Unlock()
	}

	go func() {
		sc := bufio.NewScanner(srvR)
		for sc.Scan() {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params map[string]any  `json:"params"`
			}
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				continue
			}
			mu.Lock()
			methods = append(methods, req.Method)
			mu.Unlock()

			switch req.Method {
			case "initialize":
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"protocolVersion": 1,
						"agentCapabilities": map[string]any{
							"promptCapabilities":  map[string]any{"image": true},
							"sessionCapabilities": map[string]any{"list": map[string]any{}, "fork": map[string]any{}},
						},
						"_meta": map[string]any{
							"sideQuestion":   map[string]any{"supported": true},
							"promptQueueing": map[string]any{"supported": true},
							"minimax-code/extensions": map[string]any{
								"version": 1,
								"methods": []string{
									"mcode/session/steer",
									"mcode/session/btw",
									"mcode/session/goal/get",
									"mcode/session/goal/create",
									"mcode/session/goal/patch",
									"mcode/session/goal/clear",
									"mcode/session/delegation/get",
								},
							},
						},
					},
				})
			case "session/new":
				send(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"sessionId": "mm-s1",
						"modes": map[string]any{
							"currentModeId": "default",
							"availableModes": []map[string]any{
								{"id": "default", "name": "Default"},
								{"id": "plan", "name": "Plan"},
							},
						},
						"configOptions": []map[string]any{
							{
								"id":           "perm-opt",
								"category":     "_permission",
								"currentValue": "default",
								"options": []map[string]any{
									{"value": "default", "name": "Default"},
									{"value": "acceptEdits", "name": "Accept Edits"},
									{"value": "bypassPermissions", "name": "Bypass"},
									{"value": "auto", "name": "Auto"},
									{"value": "off", "name": "Off"},
								},
							},
						},
					},
				})
			case "session/set_config_option":
				if strVal(req.Params, "configId") == "perm-opt" {
					lastPermVal = strVal(req.Params, "value")
				}
				send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			case "mcode/session/btw":
				send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"answer": "side-answer-ok"}})
			case "mcode/session/steer":
				lastSteerText = strVal(req.Params, "text")
				send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"mode": "steered"}})
			case "mcode/session/goal/create":
				activeGoal = strVal(req.Params, "objective")
				send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"goal": map[string]any{"objective": activeGoal}}})
			case "mcode/session/goal/get":
				send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"goal": map[string]any{"objective": activeGoal}}})
			case "mcode/session/goal/clear":
				activeGoal = ""
				send(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"cleared": true}})
			}
		}
	}()

	var events []Event
	var evMu sync.Mutex
	drv := &acpDriver{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := drv.Start(ctx, tr, SessionOpts{Cwd: "."}, func(ev Event) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	}); err != nil {
		t.Fatalf("acp Start: %v", err)
	}
	defer func() {
		drv.mu.Lock()
		drv.closed = true
		drv.mu.Unlock()
		_ = tr.Close()
		_ = srvW.Close()
	}()

	// Verify capabilities & _permission configOption parsed.
	evMu.Lock()
	var caps *Capabilities
	var permModes []ModeOption
	for _, ev := range events {
		if ev.Kind == "capabilities" && ev.Capabilities != nil {
			caps = ev.Capabilities
		}
		if ev.Kind == "permission_mode" && len(ev.PermissionModes) > 0 {
			permModes = ev.PermissionModes
		}
	}
	evMu.Unlock()
	if caps == nil || !caps.Steer || !caps.Goal || !caps.SideQuestion {
		t.Fatalf("expected Steer/Goal/SideQuestion capabilities true, got %+v", caps)
	}
	if len(permModes) != 5 {
		t.Fatalf("expected 5 permission modes, got %+v", permModes)
	}

	if err := drv.SetPermissionMode(ctx, "bypassPermissions"); err != nil {
		t.Fatalf("SetPermissionMode: %v", err)
	}
	if lastPermVal != "bypassPermissions" {
		t.Fatalf("lastPermVal = %q, want bypassPermissions", lastPermVal)
	}

	ans, err := drv.AskSideQuestion(ctx, "quick q", nil)
	if err != nil || ans != "side-answer-ok" {
		t.Fatalf("AskSideQuestion err=%v ans=%q", err, ans)
	}
	for _, m := range methods {
		if m == "session/fork" {
			t.Fatal("expected mcode/session/btw used directly instead of session/fork")
		}
	}

	if err := drv.SendSteer(ctx, "focus tests", nil); err != nil || lastSteerText != "focus tests" {
		t.Fatalf("SendSteer err=%v text=%q", err, lastSteerText)
	}

	if err := drv.SetGoal(ctx, "ship v0.2.41"); err != nil {
		t.Fatalf("SetGoal: %v", err)
	}
	if g, err := drv.GetGoal(ctx); err != nil || g != "ship v0.2.41" {
		t.Fatalf("GetGoal err=%v got=%q", err, g)
	}
	if err := drv.ClearGoal(ctx); err != nil {
		t.Fatalf("ClearGoal: %v", err)
	}

	// Send delegation_update & goal_update notifications and verify events arrive.
	send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "mcode/session/delegation_update",
		"params": map[string]any{
			"sessionId": "mm-s1",
			"snapshot": map[string]any{
				"members": []map[string]any{
					{"sessionId": "sub-1", "agentName": "coder", "status": "running", "task": "edit main.go"},
				},
			},
		},
	})
	send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "mcode/session/goal_update",
		"params": map[string]any{
			"sessionId": "mm-s1",
			"goal":      map[string]any{"objective": "pushed-goal"},
		},
	})

	deadline := time.Now().Add(2 * time.Second)
	sawSub, sawGoal := false, false
	for time.Now().Before(deadline) && (!sawSub || !sawGoal) {
		evMu.Lock()
		for _, ev := range events {
			if ev.Kind == "activity_upsert" && ev.Activity != nil && ev.Activity.ID == "sub-1" && ev.Activity.Status == "running" {
				sawSub = true
			}
			if ev.Kind == "goal" && strings.TrimSpace(ev.Goal) == "pushed-goal" {
				sawGoal = true
			}
		}
		evMu.Unlock()
		time.Sleep(15 * time.Millisecond)
	}
	if !sawSub || !sawGoal {
		t.Fatalf("missing push notifications sawSub=%v sawGoal=%v", sawSub, sawGoal)
	}
}
