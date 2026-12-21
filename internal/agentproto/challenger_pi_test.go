package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

func TestChallengerPiLargeJSONFrameUTF8AndMultiline(t *testing.T) {
	pp := NewPipePair()
	preset, ok := agentcli.FindPreset("pi")
	if !ok {
		t.Fatal("missing pi preset")
	}

	gotPrompts := make(chan string, 4)
	hugeText := strings.Repeat("中文日志🚀", 220000) // ~2.6MB UTF-8 JSON frame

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
						_ = wr.writeJSON(map[string]any{
							"id": id, "type": "response", "command": "get_state", "success": true,
							"data": map[string]any{"sessionId": "pi-utf8-1", "steeringMode": "all"},
						})
					case "get_available_models", "get_commands", "get_messages", "get_session_stats":
						_ = wr.writeJSON(map[string]any{
							"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{},
						})
					case "prompt":
						msg := strVal(cmd, "message")
						gotPrompts <- msg
						_ = wr.writeJSON(map[string]any{
							"id": id, "type": "response", "command": "prompt", "success": true,
							"data": map[string]any{"disposition": "started"},
						})
						_ = wr.writeJSON(map[string]any{"type": "agent_start"})
						_ = wr.writeJSON(map[string]any{
							"type": "message_update",
							"assistantMessageEvent": map[string]any{
								"type":  "text_delta",
								"delta": hugeText,
							},
						})
						_ = wr.writeJSON(map[string]any{"type": "agent_end"})
					}
				}
			}
			if err != nil {
				break
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	initPrompt := "第一行：请检查 E:\\work\\warp-go\n第二行：测试 UTF-8 与 emoji 🚀"
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{
		Agent:         preset,
		TargetID:      "local",
		Cwd:           `E:\work\warp-go`,
		InitialPrompt: initPrompt,
	})
	if err != nil {
		t.Fatalf("NewSessionWithTransport: %v", err)
	}
	defer sess.Close()

	select {
	case p := <-gotPrompts:
		if p != initPrompt {
			t.Fatalf("initial multiline UTF-8 prompt mismatch:\ngot:  %q\nwant: %q", p, initPrompt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for multiline initial prompt")
	}

	snap := waitSnap(t, sess, func(sn Snapshot) bool { return sn.State == StateDone }, "large >2MB frame done")
	var found bool
	for _, ent := range snap.Entries {
		if ent.Kind == EntryAssistant && len(ent.Text) == len(hugeText) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected >2MB assistant text_delta intact in entries, got entries=%d", len(snap.Entries))
	}
}

func TestChallengerPiCancelMidStreamAndCloseRace(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("pi")

	aborted := make(chan struct{}, 2)
	streamGate := make(chan struct{})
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
						_ = wr.writeJSON(map[string]any{
							"id": id, "type": "response", "command": "get_state", "success": true,
							"data": map[string]any{"sessionId": "pi-cancel-1", "steeringMode": "all"},
						})
					case "get_available_models", "get_commands", "get_messages", "get_session_stats":
						_ = wr.writeJSON(map[string]any{
							"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{},
						})
					case "prompt":
						_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": "prompt", "success": true})
						_ = wr.writeJSON(map[string]any{"type": "agent_start"})
						_ = wr.writeJSON(map[string]any{
							"type": "message_update",
							"assistantMessageEvent": map[string]any{"type": "text_delta", "delta": "partial "},
						})
						close(streamGate)
					case "abort":
						select {
						case aborted <- struct{}{}:
						default:
						}
						_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": "abort", "success": true})
						_ = wr.writeJSON(map[string]any{
							"type":    "turn_end",
							"message": map[string]any{"role": "assistant", "stopReason": "aborted"},
						})
						_ = wr.writeJSON(map[string]any{"type": "agent_end"})
					}
				}
			}
			if err != nil {
				break
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{
		Agent: preset, TargetID: "local", Cwd: `E:\work\warp-go`,
	})
	if err != nil {
		t.Fatal(err)
	}

	var exitCalls atomic.Int32
	sess.OnExit(func() { exitCalls.Add(1) })

	if err := sess.SendPrompt(ctx, "stream then cancel"); err != nil {
		t.Fatal(err)
	}
	<-streamGate
	waitSnap(t, sess, func(sn Snapshot) bool { return sn.State == StateWorking }, "working mid-stream")

	// Queue a prompt while working, then Cancel() mid-stream -> queued prompt must NOT auto-flush.
	if err := sess.SendPromptWithOptions(ctx, "queued while working", nil, false); err != nil {
		t.Fatal(err)
	}
	if err := sess.Cancel(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-aborted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for abort command")
	}
	snap := waitSnap(t, sess, func(sn Snapshot) bool { return sn.State == StateDone }, "done after abort")
	if len(snap.QueuedPrompts) != 1 {
		t.Fatalf("expected queued prompt suppressed after Cancel(), got %+v", snap.QueuedPrompts)
	}

	// Concurrent Close() while driver events are still arriving must keep StateExited and fire OnExit once.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			sess.applyEvent(Event{Kind: "text_delta", Text: "late-chunk"})
			time.Sleep(time.Millisecond)
		}
	}()
	go func() {
		defer wg.Done()
		time.Sleep(5 * time.Millisecond)
		sess.Close()
	}()
	wg.Wait()

	if !sess.Exited() {
		t.Fatal("expected sess.Exited() == true after Close()")
	}
	if got := sess.Snapshot().State; got != StateExited {
		t.Errorf("BUG R1-C: Session.Snapshot().State after Close() + late text_delta = %q, want %q", got, StateExited)
	}
	if c := exitCalls.Load(); c != 1 {
		t.Errorf("expected OnExit called exactly once, got %d", c)
	}
}

func TestChallengerSessionSteerDuringStateStartingAndDispatchError(t *testing.T) {
	// 1. Steer during StateStarting against Pi driver that rejects steer when no turn is active.
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("pi")
	var sawSteer atomic.Bool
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
						_ = wr.writeJSON(map[string]any{
							"id": id, "type": "response", "command": "get_state", "success": true,
							"data": map[string]any{"sessionId": "pi-start-1"},
						})
					case "get_available_models", "get_commands", "get_messages", "get_session_stats":
						_ = wr.writeJSON(map[string]any{
							"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{},
						})
					case "steer":
						sawSteer.Store(true)
						_ = wr.writeJSON(map[string]any{
							"id": id, "type": "response", "command": "steer", "success": false,
							"error": "No active turn to steer",
						})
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
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{
		Agent: preset, TargetID: "local", Cwd: `E:\work\warp-go`,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Force StateStarting to probe Ctrl+Enter / steer during startup.
	sess.applyEvent(Event{Kind: "state", State: StateStarting})
	if err := sess.SendPromptWithOptions(ctx, "steer during starting", nil, true); err != nil {
		t.Fatalf("SendPromptWithOptions during StateStarting: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if sawSteer.Load() {
		sn := sess.Snapshot()
		t.Logf("DIAGNOSTIC: SendPromptWithOptions(steer=true) during StateStarting sent steer over wire and left State=%q (activeTurn=%v)", sn.State, sess.activeTurn)
		if sn.State == StateWorking {
			t.Errorf("BUG R1-A: failed steer during StateStarting left session stuck in StateWorking")
		}
	}

	// 2. Dispatch error on SendPrompt (broken pipe) should not leave snap.State stuck at StateWorking.
	errDrv := &failingSendDriver{sendErr: io.ErrClosedPipe}
	s2 := &Session{
		driver:  errDrv,
		toolIdx: map[string]int{},
		snap: Snapshot{
			AgentID:  "pi",
			Protocol: "pi-rpc",
			State:    StateIdle,
		},
	}
	sendErr := s2.SendPrompt(ctx, "will fail")
	if !errors.Is(sendErr, io.ErrClosedPipe) {
		t.Fatalf("expected ErrClosedPipe, got %v", sendErr)
	}
	if st := s2.Snapshot().State; st == StateWorking {
		t.Errorf("BUG R1-B: failed SendPrompt left Session.Snapshot().State stuck at StateWorking")
	}
}

type failingSendDriver struct {
	sendErr error
}

func (f *failingSendDriver) Name() string { return "failing" }
func (f *failingSendDriver) Start(context.Context, Transport, SessionOpts, func(Event)) error {
	return nil
}
func (f *failingSendDriver) SendPrompt(context.Context, string) error { return f.sendErr }
func (f *failingSendDriver) RespondApproval(context.Context, string, string, bool) error {
	return nil
}
func (f *failingSendDriver) Cancel(context.Context) error { return nil }
func (f *failingSendDriver) Close() error                 { return nil }
