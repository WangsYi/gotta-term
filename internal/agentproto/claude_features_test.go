package agentproto

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

func TestClaudeCapabilitiesForkAndArgv(t *testing.T) {
	spec, ok := LookupProtocol("claude-stream")
	if !ok {
		t.Fatal("claude-stream protocol not registered")
	}
	if !spec.Capabilities.Fork {
		t.Fatal("expected claude-stream Capabilities.Fork == true")
	}
	if !spec.Capabilities.SubagentInspect {
		t.Fatal("expected claude-stream Capabilities.SubagentInspect == true")
	}

	preset, _ := agentcli.FindPreset("claude")
	opts := SessionOpts{
		Agent:      preset,
		BinaryPath: "claude",
		Model:      "sonnet",
	}
	argv := buildClaudeForkArgv(opts, "sess-orig-1", false)
	for _, want := range []string{"--resume", "sess-orig-1", "--fork-session", "--model", "sonnet"} {
		if !slices.Contains(argv, want) {
			t.Fatalf("fork argv missing %q: %v", want, argv)
		}
	}
	if slices.Contains(argv, "--no-session-persistence") {
		t.Fatalf("non-ephemeral fork should not pass --no-session-persistence: %v", argv)
	}

	ephArgv := buildClaudeForkArgv(opts, "sess-orig-1", true)
	if !slices.Contains(ephArgv, "--no-session-persistence") {
		t.Fatalf("ephemeral fork argv missing --no-session-persistence: %v", ephArgv)
	}
	forkCount := 0
	for _, a := range buildClaudeForkArgv(SessionOpts{
		Agent: agentcli.Preset{
			ID:             "claude",
			StructuredMode: "claude-stream",
			StructuredArgs: []string{"-p", "--fork-session"},
		},
		BinaryPath: "claude",
	}, "sess-orig-2", false) {
		if a == "--fork-session" {
			forkCount++
		}
	}
	if forkCount != 1 {
		t.Fatalf("expected exactly one --fork-session flag, got %d", forkCount)
	}
}

func TestClaudeForkSessionWithFakeTransport(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	preset, _ := agentcli.FindPreset("claude")
	drv := &claudeDriver{}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := drv.Start(ctx, tr, SessionOpts{Agent: preset, BinaryPath: "claude", Cwd: t.TempDir()}, func(Event) {}); err != nil {
		t.Fatal(err)
	}

	// Fork before session_id is known must fail clearly.
	if _, err := drv.ForkSession(ctx, "", false); err == nil {
		t.Fatal("expected error before session_id is initialized")
	}

	tr.sendJSON(map[string]any{"type": "system", "subtype": "init", "session_id": "sess-base-42"})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		drv.mu.Lock()
		got := drv.sessionID
		drv.mu.Unlock()
		if got == "sess-base-42" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	var gotForkOpts SessionOpts
	drv.forkSpawn = func(_ context.Context, opts SessionOpts) (Transport, error) {
		gotForkOpts = opts
		forkTr := newMockPipeTransport()
		forkTr.serve(func(req map[string]any, send func(any)) {
			if strVal(req, "type") == "control_request" {
				send(map[string]any{
					"type":       "system",
					"subtype":    "init",
					"session_id": "sess-fork-99",
				})
			}
		})
		return forkTr, nil
	}

	newID, err := drv.ForkSession(ctx, "", false)
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	if newID != "sess-fork-99" {
		t.Fatalf("ForkSession id = %q, want sess-fork-99", newID)
	}
	if gotForkOpts.ResumeSessionID != "sess-base-42" {
		t.Fatalf("fork ResumeSessionID = %q, want sess-base-42", gotForkOpts.ResumeSessionID)
	}
	if !slices.Contains(gotForkOpts.Agent.StructuredArgs, "--fork-session") {
		t.Fatalf("fork StructuredArgs missing --fork-session: %v", gotForkOpts.Agent.StructuredArgs)
	}

	// Fork error response propagates.
	drv.forkSpawn = func(_ context.Context, _ SessionOpts) (Transport, error) {
		forkTr := newMockPipeTransport()
		forkTr.serve(func(req map[string]any, send func(any)) {
			if strVal(req, "type") == "control_request" {
				send(map[string]any{
					"type": "control_response",
					"response": map[string]any{
						"subtype": "error",
						"error":   "resume failed",
					},
				})
			}
		})
		return forkTr, nil
	}
	if _, err := drv.ForkSession(ctx, "", false); err == nil || !strings.Contains(err.Error(), "resume failed") {
		t.Fatalf("expected 'resume failed' error, got %v", err)
	}
}

func TestClaudeReadSubagentThreadAndBounds(t *testing.T) {
	projectsRoot := t.TempDir()
	subDir := filepath.Join(projectsRoot, "E--work-demo", "sess-parent-1", "subagents")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subPath := filepath.Join(subDir, "agent-sub123.jsonl")
	content := strings.Join([]string{
		`{"type":"user","timestamp":"2026-12-30T10:00:00Z","message":{"role":"user","content":"Audit parser.go"}}`,
		`{"type":"assistant","timestamp":"2026-12-30T10:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"Reading parser.go"},{"type":"tool_use","id":"tu-1","name":"Read","input":{"file_path":"parser.go"}}]}}`,
		`{"type":"user","timestamp":"2026-12-30T10:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu-1","is_error":false,"content":"ok"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-30T10:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"Looks clean."}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(subPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	drv := &claudeDriver{
		sessionID:          "sess-parent-1",
		claudeProjectsRoot: projectsRoot,
		subagents: map[string]*ActivityCard{
			"parent-tool-1": {
				ID:        "sub-parent-tool-1",
				ThreadIDs: []string{"sub123"},
			},
		},
	}

	msgs, err := drv.ReadSubagentThread(context.Background(), "sub123")
	if err != nil {
		t.Fatalf("ReadSubagentThread(sub123): %v", err)
	}
	if len(msgs) != 4 {
		t.Fatalf("expected 4 side messages, got %d: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != "user" || msgs[0].Text != "Audit parser.go" {
		t.Fatalf("msg[0] = %+v", msgs[0])
	}
	if msgs[1].Role != "tool" || msgs[1].ToolName != "Read" || msgs[1].Status != "done" {
		t.Fatalf("msg[1] = %+v", msgs[1])
	}
	if msgs[2].Role != "assistant" || msgs[2].Text != "Reading parser.go" {
		t.Fatalf("msg[2] = %+v", msgs[2])
	}
	if msgs[3].Role != "assistant" || msgs[3].Text != "Looks clean." {
		t.Fatalf("msg[3] = %+v", msgs[3])
	}

	// Resolving via parent tool use ID works through d.subagents ThreadIDs.
	msgsViaParent, err := drv.ReadSubagentThread(context.Background(), "sub-parent-tool-1")
	if err != nil || len(msgsViaParent) != 4 {
		t.Fatalf("ReadSubagentThread(sub-parent-tool-1): err=%v len=%d", err, len(msgsViaParent))
	}

	// Reject traversal & missing IDs.
	if _, err := drv.ReadSubagentThread(context.Background(), "../escape"); err == nil {
		t.Fatal("expected error for path traversal id")
	}
	if _, err := drv.ReadSubagentThread(context.Background(), "does-not-exist"); err == nil {
		t.Fatal("expected error for missing subagent transcript")
	}
	if _, err := drv.SendSubagentTurn(context.Background(), "sub123", "hi", nil); err == nil {
		t.Fatal("expected unsupported error from SendSubagentTurn")
	}

	// Large file (> claudeMaxSubagentTailB) reads bounded tail safely.
	bigPath := filepath.Join(subDir, "agent-bigtail.jsonl")
	var b strings.Builder
	filler := strings.Repeat("x", 1024)
	for i := 0; i < 320; i++ {
		b.WriteString(`{"type":"assistant","message":{"role":"assistant","content":"` + filler + `"}}` + "\n")
	}
	b.WriteString(`{"type":"assistant","message":{"role":"assistant","content":"TAIL_SENTINEL"}}` + "\n")
	if err := os.WriteFile(bigPath, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	bigMsgs, err := drv.ReadSubagentThread(context.Background(), "bigtail")
	if err != nil {
		t.Fatalf("ReadSubagentThread(bigtail): %v", err)
	}
	if len(bigMsgs) == 0 || len(bigMsgs) > claudeMaxSubagentMessages {
		t.Fatalf("expected bounded tail <= %d messages, got %d", claudeMaxSubagentMessages, len(bigMsgs))
	}
	if bigMsgs[len(bigMsgs)-1].Text != "TAIL_SENTINEL" {
		t.Fatalf("expected last message TAIL_SENTINEL, got %q", bigMsgs[len(bigMsgs)-1].Text)
	}
}
