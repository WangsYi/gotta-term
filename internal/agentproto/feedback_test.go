package agentproto

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

type blockingProxyBackend struct {
	blockCh chan struct{}
	retErr  error
	actions []string
}

func (b *blockingProxyBackend) Action(_ context.Context, req ProxyActionRequest) (*ProxyActionResult, error) {
	b.actions = append(b.actions, req.Action)
	if b.blockCh != nil {
		<-b.blockCh
	}
	return &ProxyActionResult{}, b.retErr
}

func (b *blockingProxyBackend) CloseStream() error { return nil }

func TestProxyOptimisticSendRollbackAndSentinels(t *testing.T) {
	b := &blockingProxyBackend{blockCh: make(chan struct{})}
	sess := NewProxySession(Snapshot{
		AgentID:   "codex",
		AgentName: "Codex CLI",
		Protocol:  "codex-rpc",
		TargetID:  "ssh:dgx-head",
		State:     StateIdle,
	}, b)
	defer sess.Close()

	done := make(chan error, 1)
	go func() {
		done <- sess.SendPromptWithOptions(context.Background(), "hello world", nil, false)
	}()

	// Before RPC returns, optimistic user entry + StateWorking + __sending__ must appear immediately.
	deadline := time.Now().Add(time.Second)
	var snap Snapshot
	for time.Now().Before(deadline) {
		snap = sess.Snapshot()
		if snap.State == StateWorking && snap.Activity == "__sending__" && len(snap.Entries) == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if snap.State != StateWorking || snap.Activity != "__sending__" || len(snap.Entries) != 1 || snap.Entries[0].Text != "hello world" {
		t.Fatalf("expected optimistic working/__sending__ entry before RPC return, got %+v", snap)
	}

	// Cancel sets __stopping__ immediately.
	b2 := &blockingProxyBackend{}
	sess2 := NewProxySession(Snapshot{AgentID: "codex", Protocol: "codex-rpc", State: StateWorking}, b2)
	_ = sess2.Cancel()
	if got := sess2.Meta().Activity; got != "__stopping__" {
		t.Fatalf("Cancel() activity = %q, want __stopping__", got)
	}

	// Release RPC with error -> optimistic entry & state must roll back cleanly.
	b.retErr = errors.New("rpc timeout")
	close(b.blockCh)
	if err := <-done; err == nil {
		t.Fatal("expected rpc timeout error")
	}
	afterErr := sess.Snapshot()
	if afterErr.State != StateIdle || len(afterErr.Entries) != 0 {
		t.Fatalf("expected rollback to idle with 0 entries after RPC error, got state=%s entries=%d", afterErr.State, len(afterErr.Entries))
	}

	// Authoritative remote snapshot replaces optimistic entry cleanly without duplication.
	b3 := &blockingProxyBackend{blockCh: make(chan struct{})}
	sess3 := NewProxySession(Snapshot{AgentID: "pi", Protocol: "pi-rpc", State: StateIdle}, b3)
	go func() { _ = sess3.SendPromptWithOptions(context.Background(), "hi", nil, false) }()
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if len(sess3.Snapshot().Entries) == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	sess3.ApplyRemoteSnapshot(Snapshot{
		AgentID:  "pi",
		Protocol: "pi-rpc",
		State:    StateWorking,
		Activity: "__thinking__",
		Entries:  []Entry{{ID: "u-real-1", Kind: EntryUser, Text: "hi"}},
	})
	close(b3.blockCh)
	got3 := sess3.Snapshot()
	if len(got3.Entries) != 1 || got3.Entries[0].ID != "u-real-1" || got3.Activity != "__thinking__" {
		t.Fatalf("ApplyRemoteSnapshot should replace optimistic entry cleanly, got %+v", got3)
	}
}

func TestPiDriverCapabilitiesAndListSessions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	piDir := filepath.Join(home, ".pi", "agent", "sessions")
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := strings.Join([]string{
		`{"type":"session","id":"pi-remote-1","cwd":"/home/wangs/llm"}`,
		`{"type":"message","message":{"role":"user","content":"Tune kernel"}}`,
		`{"type":"session_info","name":"Kernel Tuning"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(piDir, "s1.jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	spec, ok := LookupProtocol("pi-rpc")
	if !ok {
		t.Fatal("missing pi-rpc protocol spec")
	}
	if !spec.Capabilities.Rename || !spec.Capabilities.ListSessions {
		t.Fatalf("pi-rpc capabilities should include Rename & ListSessions, got %+v", spec.Capabilities)
	}
	drv := &piDriver{opts: SessionOpts{TargetID: "ssh:dgx-head"}}
	list, err := drv.ListSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Title != "Kernel Tuning" || list[0].TargetID != "ssh:dgx-head" {
		t.Fatalf("piDriver.ListSessions = %+v, want Kernel Tuning on ssh:dgx-head", list)
	}
}

func TestCodexClearSessionResetsAuthTitleAndSentinels(t *testing.T) {
	tr := newFakePipeTransport()
	defer tr.Close()

	calls := 0
	go func() {
		dec := json.NewDecoder(tr.inR)
		enc := json.NewEncoder(tr.inW)
		for {
			var req map[string]any
			if err := dec.Decode(&req); err != nil {
				return
			}
			method, _ := req["method"].(string)
			id := req["id"]
			switch method {
			case "initialize":
				_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{}})
			case "thread/start":
				calls++
				if calls == 1 {
					_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "t-1", "name": "Old Title"}}})
				} else {
					_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "t-2"}}})
				}
			case "thread/read":
				_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{"thread": map[string]any{"id": "t-2", "name": "New Thread Title"}}})
			default:
				if id != nil {
					_ = enc.Encode(map[string]any{"id": id, "result": map[string]any{"data": []any{}}})
				}
			}
		}
	}()

	pre, _ := agentcli.FindPreset("codex")
	sess, err := NewSessionWithTransport(context.Background(), tr, SessionOpts{Agent: pre, TargetID: "local", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if got := sess.Meta().Title; got != "Old Title" {
		t.Fatalf("initial title = %q, want Old Title", got)
	}
	if err := sess.Clear(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := sess.Meta().Title; got != "" {
		t.Fatalf("title after Clear = %q, want empty", got)
	}
}
