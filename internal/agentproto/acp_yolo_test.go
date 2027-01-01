package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

func TestMiniMaxModesKeepPermissionToggle(t *testing.T) {
	snapMM := Snapshot{
		Protocol: "acp",
		AvailableModes: []ModeOption{
			{ID: "default", Name: "Default"},
			{ID: "plan", Name: "Plan"},
		},
		Capabilities: Capabilities{Permission: PermissionToggle, Modes: true},
	}
	if got := snapMM.EffectiveCapabilities().Permission; got != PermissionToggle {
		t.Fatalf("minimax [default, plan] permission = %q, want %q", got, PermissionToggle)
	}

	snapUnified := Snapshot{
		Protocol: "acp",
		AvailableModes: []ModeOption{
			{ID: "default", Name: "Default"},
			{ID: "yolo", Name: "Turbo"},
			{ID: "plan", Name: "Plan"},
		},
		Capabilities: Capabilities{Permission: PermissionToggle, Modes: true},
	}
	if got := snapUnified.EffectiveCapabilities().Permission; got != PermissionUnifiedMode {
		t.Fatalf("agy [default, yolo, plan] permission = %q, want %q", got, PermissionUnifiedMode)
	}
}

func TestACPSetYoloAutoApprovesPendingAndFuturePermissions(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("minimax")

	permOutcomes := make(chan string, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		permSeq := 0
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
							"sessionCapabilities": map[string]any{},
						},
					},
				})
			case "session/new":
				_ = wr.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"sessionId": "mm-yolo-1",
						"modes": map[string]any{
							"currentModeId": "default",
							"availableModes": []map[string]any{
								{"id": "default", "name": "Default"},
								{"id": "plan", "name": "Plan"},
							},
						},
					},
				})
			case "session/prompt":
				promptID := append(json.RawMessage(nil), req.ID...)
				permSeq++
				pID := permSeq
				go func() {
					_ = wr.writeJSON(map[string]any{
						"jsonrpc": "2.0",
						"id":      100 + pID,
						"method":  "session/request_permission",
						"params": map[string]any{
							"toolCall": map[string]any{"title": "execute", "kind": "execute"},
							"options": []map[string]any{
								{"optionId": "allow-once", "name": "Allow once", "kind": "allow_once"},
								{"optionId": "reject-once", "name": "Deny", "kind": "reject_once"},
							},
						},
					})
					<-permOutcomes
					_ = wr.writeJSON(map[string]any{
						"jsonrpc": "2.0",
						"id":      promptID,
						"result":  map[string]any{"stopReason": "end_turn"},
					})
				}()
			default:
				if len(req.ID) > 0 && req.Method == "" {
					var resp struct {
						Outcome struct {
							Outcome  string `json:"outcome"`
							OptionID string `json:"optionId"`
						} `json:"outcome"`
					}
					if json.Unmarshal(req.Result, &resp) == nil && resp.Outcome.OptionID != "" {
						permOutcomes <- resp.Outcome.OptionID
					}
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
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer sess.Close()

	// Turn 1: blocks on permission approval.
	if err := sess.SendPrompt(ctx, "run check"); err != nil {
		t.Fatal(err)
	}
	snap := waitSnap(t, sess, func(s Snapshot) bool {
		return s.State == StateBlocked && s.PendingApproval != nil
	}, "pending permission card")
	if got := snap.EffectiveCapabilities().Permission; got != PermissionToggle {
		t.Fatalf("live minimax permission = %q, want %q", got, PermissionToggle)
	}

	// Enabling YOLO immediately approves the pending card and completes turn 1.
	sess.SetYolo(true)
	waitSnap(t, sess, func(s Snapshot) bool {
		return s.State == StateDone && s.Yolo && s.PendingApproval == nil
	}, "pending card auto-approved by SetYolo(true)")

	// Turn 2: future permission requests auto-approve without blocking.
	if err := sess.SendPrompt(ctx, "run again"); err != nil {
		t.Fatal(err)
	}
	waitSnap(t, sess, func(s Snapshot) bool {
		return s.State == StateDone && s.PendingApproval == nil
	}, "turn 2 auto-approved under YOLO")
}
