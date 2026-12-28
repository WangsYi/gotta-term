package agentproto

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

func TestCancelRollsBackStoppingOnTransientError(t *testing.T) {
	b := &blockingProxyBackend{retErr: errors.New("temporary rpc glitch")}
	sess := NewProxySession(Snapshot{
		AgentID:  "opencode",
		Protocol: "ACP",
		State:    StateWorking,
		Activity: "Running grep",
	}, b)
	defer sess.Close()

	err := sess.Cancel()
	if err == nil {
		t.Fatal("expected cancel error")
	}
	snap := sess.Snapshot()
	if snap.Activity != "Running grep" {
		t.Fatalf("Activity = %q, want previous activity %q after transient cancel error", snap.Activity, "Running grep")
	}
	if snap.State != StateWorking {
		t.Fatalf("State = %s, want %s after transient cancel error", snap.State, StateWorking)
	}
}

func TestCancelClearsWorkingOnDaemonClientClosed(t *testing.T) {
	b := &blockingProxyBackend{retErr: errors.New("daemon client closed")}
	sess := NewProxySession(Snapshot{
		AgentID:  "opencode",
		Protocol: "ACP",
		State:    StateWorking,
		Activity: "Running grep",
	}, b)
	defer sess.Close()

	err := sess.Cancel()
	if err == nil {
		t.Fatal("expected daemon client closed error")
	}
	snap := sess.Snapshot()
	if snap.State != StateError {
		t.Fatalf("State = %s, want %s when daemon client closed", snap.State, StateError)
	}
	if snap.Activity != "" {
		t.Fatalf("Activity = %q, want empty after fatal cancel error", snap.Activity)
	}
	if !strings.Contains(snap.Err, "daemon client closed") {
		t.Fatalf("Err = %q, want daemon client closed", snap.Err)
	}
}

func TestMarkRemoteDisconnectedClearsWorkingAndIgnoresClosed(t *testing.T) {
	b := &blockingProxyBackend{}
	sess := NewProxySession(Snapshot{
		AgentID:  "opencode",
		Protocol: "ACP",
		State:    StateWorking,
		Activity: "__stopping__",
	}, b)

	sess.MarkRemoteDisconnected("EOF")
	snap := sess.Snapshot()
	if snap.State != StateError {
		t.Fatalf("State = %s, want %s", snap.State, StateError)
	}
	if snap.Activity != "" {
		t.Fatalf("Activity = %q, want empty", snap.Activity)
	}
	if !strings.Contains(snap.Err, "daemon stream disconnected") {
		t.Fatalf("Err = %q, want daemon stream disconnected prefix", snap.Err)
	}

	// Explicit Close makes subsequent MarkRemoteDisconnected a no-op.
	b2 := &blockingProxyBackend{}
	sess2 := NewProxySession(Snapshot{
		AgentID:  "opencode",
		Protocol: "ACP",
		State:    StateWorking,
	}, b2)
	sess2.Close()
	sess2.MarkRemoteDisconnected("EOF")
	if got := sess2.Snapshot().State; got != StateWorking {
		t.Fatalf("closed session State changed to %s, want unchanged %s", got, StateWorking)
	}
}

func TestACPCancelGracePeriodUnblocksHungPrompt(t *testing.T) {
	orig := acpCancelGrace
	acpCancelGrace = 50 * time.Millisecond
	defer func() { acpCancelGrace = orig }()

	tr := newMockPipeTransport()
	defer tr.Close()

	gotCancel := make(chan struct{}, 1)
	tr.serve(func(req map[string]any, send func(any)) {
		method, _ := req["method"].(string)
		switch method {
		case "initialize":
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      req["id"],
				"result":  map[string]any{"protocolVersion": 1},
			})
		case "session/new":
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      req["id"],
				"result":  map[string]any{"sessionId": "s-hang"},
			})
		case "session/prompt":
			// Deliberately never respond (simulates hung OpenCode subprocess / tool call).
		case "session/cancel":
			select {
			case gotCancel <- struct{}{}:
			default:
			}
		}
	})

	sess, err := NewSessionWithTransport(context.Background(), tr, SessionOpts{
		Agent: agentcli.Preset{
			ID:             "opencode",
			Name:           "OpenCode",
			StructuredMode: "acp",
		},
		Cwd: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer sess.Close()

	if err := sess.SendPrompt(context.Background(), "run grep"); err != nil {
		t.Fatalf("SendPrompt: %v", err)
	}
	waitSnap(t, sess, func(sn Snapshot) bool { return sn.State == StateWorking }, "working")

	if err := sess.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	select {
	case <-gotCancel:
	case <-time.After(time.Second):
		t.Fatal("expected session/cancel notification to be sent")
	}

	waitSnap(t, sess, func(sn Snapshot) bool { return sn.State == StateDone && sn.Activity == "" }, "done with empty activity after cancel grace period")
}
