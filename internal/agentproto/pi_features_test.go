package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

func TestPiCapabilitiesForkAndShell(t *testing.T) {
	spec, ok := LookupProtocol("pi-rpc")
	if !ok {
		t.Fatal("pi-rpc protocol not registered")
	}
	if !spec.Capabilities.Fork {
		t.Fatal("expected pi-rpc Capabilities.Fork == true")
	}
	if !spec.Capabilities.ShellCmd {
		t.Fatal("expected pi-rpc Capabilities.ShellCmd == true")
	}
}

func TestPiForkSessionAndRunShellCommand(t *testing.T) {
	pp := NewPipePair()
	preset, _ := agentcli.FindPreset("pi")

	var mu sync.Mutex
	var calls []string
	var forkEntryID string
	var bashCmd string
	sessionID := "pi-sess-orig"
	forkMessages := []map[string]any{
		{"entryId": "e-1", "text": "first prompt"},
		{"entryId": "e-2", "text": "second prompt"},
	}
	cancelFork := false
	cancelBash := false

	go func() {
		sc := bufio.NewScanner(pp.ServerReader)
		wr := &lineWriter{w: pp.ServerWriter}
		for sc.Scan() {
			var cmd map[string]any
			if json.Unmarshal(sc.Bytes(), &cmd) != nil {
				continue
			}
			typ := strVal(cmd, "type")
			id := strVal(cmd, "id")
			mu.Lock()
			calls = append(calls, typ)
			msgs := forkMessages
			sid := sessionID
			cf := cancelFork
			cb := cancelBash
			mu.Unlock()

			switch typ {
			case "get_state":
				_ = wr.writeJSON(map[string]any{
					"id": id, "type": "response", "command": "get_state", "success": true,
					"data": map[string]any{"sessionId": sid},
				})
			case "get_available_models", "get_commands", "get_messages", "get_session_stats":
				_ = wr.writeJSON(map[string]any{"id": id, "type": "response", "command": typ, "success": true, "data": map[string]any{}})
			case "get_fork_messages":
				_ = wr.writeJSON(map[string]any{
					"id": id, "type": "response", "command": "get_fork_messages", "success": true,
					"data": map[string]any{"messages": msgs},
				})
			case "fork":
				mu.Lock()
				forkEntryID = strVal(cmd, "entryId")
				if !cf {
					sessionID = "pi-sess-forked"
				}
				mu.Unlock()
				_ = wr.writeJSON(map[string]any{
					"id": id, "type": "response", "command": "fork", "success": true,
					"data": map[string]any{"text": "second prompt", "cancelled": cf},
				})
			case "clone":
				mu.Lock()
				sessionID = "pi-sess-cloned"
				mu.Unlock()
				_ = wr.writeJSON(map[string]any{
					"id": id, "type": "response", "command": "clone", "success": true,
					"data": map[string]any{"cancelled": false},
				})
			case "bash":
				mu.Lock()
				bashCmd = strVal(cmd, "command")
				mu.Unlock()
				_ = wr.writeJSON(map[string]any{
					"id": id, "type": "response", "command": "bash", "success": true,
					"data": map[string]any{
						"output":         "line1\nline2",
						"exitCode":       0,
						"cancelled":      cb,
						"truncated":      true,
						"fullOutputPath": "/tmp/full.log",
					},
				})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := NewSessionWithTransport(ctx, pp.Client, SessionOpts{Agent: preset, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	waitSnap(t, sess, func(s Snapshot) bool { return s.SessionID == "pi-sess-orig" }, "pi initial session")

	// 1. ForkSession with empty lastTurnID uses get_fork_messages -> last entryId -> fork -> get_state.
	forkedID, err := sess.Fork(ctx, "")
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if forkedID != "pi-sess-forked" {
		t.Fatalf("forkedID = %q, want pi-sess-forked", forkedID)
	}
	mu.Lock()
	if forkEntryID != "e-2" {
		t.Fatalf("fork entryId = %q, want e-2", forkEntryID)
	}
	mu.Unlock()

	// 2. ForkSession with explicit entryId calls fork directly.
	if _, err := sess.Fork(ctx, "e-1"); err != nil {
		t.Fatalf("ForkSession(e-1): %v", err)
	}
	mu.Lock()
	if forkEntryID != "e-1" {
		t.Fatalf("fork entryId = %q, want e-1", forkEntryID)
	}
	// 3. Empty fork messages falls back to clone.
	forkMessages = nil
	mu.Unlock()
	clonedID, err := sess.Fork(ctx, "")
	if err != nil || clonedID != "pi-sess-cloned" {
		t.Fatalf("ForkSession(clone fallback) id=%q err=%v", clonedID, err)
	}

	// 4. Cancelled fork returns error.
	mu.Lock()
	cancelFork = true
	mu.Unlock()
	if _, err := sess.Fork(ctx, "e-1"); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("expected cancelled fork error, got %v", err)
	}

	// 5. RunShellCommand executes Pi RPC bash and appends truncation hint.
	out, err := sess.RunShellCommand(ctx, "ls -la")
	if err != nil {
		t.Fatalf("RunShellCommand: %v", err)
	}
	if !strings.Contains(out, "line1\nline2") || !strings.Contains(out, "/tmp/full.log") {
		t.Fatalf("unexpected bash output: %q", out)
	}
	mu.Lock()
	gotBash := bashCmd
	cancelBash = true
	mu.Unlock()
	if gotBash != "ls -la" {
		t.Fatalf("bash command = %q, want ls -la", gotBash)
	}
	if _, err := sess.RunShellCommand(ctx, "sleep 10"); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("expected cancelled bash error, got %v", err)
	}
}
