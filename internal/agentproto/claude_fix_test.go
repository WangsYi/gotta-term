package agentproto

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"gotta/internal/agentcfg"
	"gotta/internal/agentcli"
	"gotta/internal/gateway"
)

func TestClaudeInitStatusAssistantFallbackAndSetModel(t *testing.T) {
	tr := newMockPipeTransport()
	defer tr.Close()

	var mu sync.Mutex
	var gotSetModel string
	var gotCancelID string
	tr.serve(func(req map[string]any, send func(any)) {
		if strVal(req, "type") != "control_request" {
			return
		}
		reqID := strVal(req, "request_id")
		sub := strVal(mapVal(req, "request"), "subtype")
		switch sub {
		case "initialize":
			send(map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "success",
					"request_id": reqID,
					"response": map[string]any{
						"current_permission_mode": "default",
						"fast_mode_state":         "off",
						"commands": []any{
							map[string]any{"name": "compact", "description": "Compact context", "argumentHint": "[hint]"},
							map[string]any{"name": "review", "description": "Review diff"},
						},
						"models": []any{
							map[string]any{"value": "default", "displayName": "Default", "supportedEffortLevels": []any{"low", "medium", "high", "xhigh", "max"}},
							map[string]any{"value": "sonnet", "displayName": "Sonnet", "supportedEffortLevels": []any{"low", "medium", "high"}, "supportsFastMode": true},
						},
					},
				},
			})
		case "set_model":
			mdl := strVal(mapVal(req, "request"), "model")
			mu.Lock()
			gotSetModel = mdl
			mu.Unlock()
			send(map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "success",
					"request_id": reqID,
					"response":   map[string]any{"model": "claude-sonnet-5-6"},
				},
			})
		case "interrupt":
			mu.Lock()
			gotCancelID = reqID
			mu.Unlock()
			send(map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "success",
					"request_id": reqID,
					"response":   map[string]any{"still_queued": []any{}},
				},
			})
		}
	})

	preset, _ := agentcli.FindPreset("claude")
	sess, err := NewSessionWithTransport(context.Background(), tr, SessionOpts{Agent: preset, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	snap := waitSnap(t, sess, func(s Snapshot) bool {
		return len(s.AvailableCommands) == 2 && len(s.AvailableModels) == 2
	}, "claude initialize metadata")
	if len(snap.AvailableThinking) != 5 || snap.AvailableThinking[3] != "xhigh" {
		t.Fatalf("expected xhigh in AvailableThinking, got %v", snap.AvailableThinking)
	}

	// Status event must NOT wipe models, commands, or thinking levels.
	tr.sendJSON(map[string]any{"type": "system", "subtype": "status", "status": "requesting", "permissionMode": "plan"})
	snap = waitSnap(t, sess, func(s Snapshot) bool { return s.Mode == "plan" }, "status mode update")
	if len(snap.AvailableCommands) != 2 || len(snap.AvailableModels) != 2 {
		t.Fatalf("status frame wiped init metadata: cmds=%d models=%d", len(snap.AvailableCommands), len(snap.AvailableModels))
	}

	// Non-streamed assistant text block MUST be emitted; synthetic API error must NOT duplicate as assistant text.
	tr.sendJSON(map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"id":      "m-nonstream",
			"content": []any{map[string]any{"type": "text", "text": "Direct reply"}},
		},
	})
	tr.sendJSON(map[string]any{"type": "result", "stop_reason": "end_turn"})
	snap = waitSnap(t, sess, func(s Snapshot) bool {
		for _, e := range s.Entries {
			if e.Kind == EntryAssistant && strings.Contains(e.Text, "Direct reply") {
				return true
			}
		}
		return false
	}, "non-streamed assistant text")

	// SetModel must use control_request (not /model prompt) and update model from control_response.
	if err := sess.SetModel(context.Background(), "sonnet"); err != nil {
		t.Fatal(err)
	}
	waitSnap(t, sess, func(s Snapshot) bool { return s.Usage.Model == "claude-sonnet-5-6" }, "resolved model")
	mu.Lock()
	sm := gotSetModel
	mu.Unlock()
	if sm != "sonnet" {
		t.Fatalf("expected set_model control_request sonnet, got %q", sm)
	}

	// Cancel must send request_id.
	if err := sess.Cancel(); err != nil {
		t.Fatal(err)
	}
	waitForEvent(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return gotCancelID != ""
	}, "interrupt request_id")

	// Synthetic model from local slash commands (/effort, /fast) must NOT overwrite Usage.Model.
	tr.sendJSON(map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"id":      "m-synth",
			"model":   "<synthetic>",
			"content": []any{map[string]any{"type": "text", "text": "Set effort level to high"}},
		},
	})
	tr.sendJSON(map[string]any{"type": "result", "stop_reason": "end_turn"})
	snap = waitSnap(t, sess, func(s Snapshot) bool {
		for _, e := range s.Entries {
			if e.Kind == EntryAssistant && strings.Contains(e.Text, "Set effort level to high") {
				return true
			}
		}
		return false
	}, "synthetic assistant text")
	if snap.Usage.Model == "<synthetic>" {
		t.Fatalf("expected <synthetic> ignored for Usage.Model, got %q", snap.Usage.Model)
	}

	// Denying a tool approval on Claude must keep StateWorking until Claude emits its result frame.
	tr.sendJSON(map[string]any{
		"type":       "control_request",
		"request_id": "req-deny-1",
		"request": map[string]any{
			"subtype":   "can_use_tool",
			"tool_name": "Write",
			"input":     map[string]any{"file_path": "x.txt", "content": "no"},
		},
	})
	waitSnap(t, sess, func(s Snapshot) bool {
		return s.State == StateBlocked && s.PendingApproval != nil && s.PendingApproval.ApprovalID == "req-deny-1"
	}, "claude deny approval prompt")
	if err := sess.RespondApproval("req-deny-1", "deny", "Deny", false); err != nil {
		t.Fatal(err)
	}
	if cur := sess.Snapshot(); cur.State != StateWorking {
		t.Fatalf("expected Claude deny to remain StateWorking until result frame, got %s", cur.State)
	}
	tr.sendJSON(map[string]any{"type": "result", "stop_reason": "end_turn"})
	waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateDone }, "claude post-deny result")
}

func TestClaudeGitBashInjectionWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	preset, _ := agentcli.FindPreset("claude")
	t.Setenv("CLAUDE_CODE_GIT_BASH_PATH", "")
	env := sessionExtraEnv(SessionOpts{Agent: preset})
	found := ""
	for _, kv := range env {
		if strings.HasPrefix(kv, "CLAUDE_CODE_GIT_BASH_PATH=") {
			found = strings.TrimPrefix(kv, "CLAUDE_CODE_GIT_BASH_PATH=")
		}
	}
	if p := detectGitBashPath(); p != "" && found != p {
		t.Fatalf("sessionExtraEnv CLAUDE_CODE_GIT_BASH_PATH = %q, want %q", found, p)
	}
}

func TestLiveClaudeCodeIntegrationEndToEnd(t *testing.T) {
	if os.Getenv("GOTTA_LIVE_CLAUDE_TEST") != "1" {
		t.Skip("set GOTTA_LIVE_CLAUDE_TEST=1 to run live Claude Code CLI integration test")
	}
	bin, err := exec.LookPath("claude")
	if err != nil {
		t.Fatalf("claude not found on PATH: %v", err)
	}
	preset, ok := agentcli.FindPreset("claude")
	if !ok {
		t.Fatal("missing claude preset")
	}

	detCtx, detCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer detCancel()
	var foundClaude bool
	for _, da := range agentcli.DetectLocal(detCtx) {
		if da.Preset.ID == "claude" && da.Installed {
			foundClaude = true
			t.Logf("agentcli.Detect(claude): path=%q version=%q", da.Path, da.Version)
		}
	}
	if !foundClaude {
		t.Fatalf("expected agentcli.Detect to report claude installed")
	}

	workDir := t.TempDir()
	okPath := filepath.Join(workDir, "ok.txt")

	var mu sync.Mutex
	turn := 0
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Logf("mock HTTP %s %s", r.Method, r.URL.Path)
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		if strings.Contains(r.URL.Path, "count_tokens") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"input_tokens":10}`))
			return
		}
		if !strings.Contains(r.URL.Path, "/messages") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		mdl, _ := req["model"].(string)
		mu.Lock()
		turn++
		curTurn := turn
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		fl, _ := w.(http.Flusher)
		send := func(ev string, obj any) {
			b, _ := json.Marshal(obj)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev, b)
			if fl != nil {
				fl.Flush()
			}
		}
		send("message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id":      fmt.Sprintf("msg_%d", curTurn),
				"type":    "message",
				"role":    "assistant",
				"model":   mdl,
				"content": []any{},
				"usage":   map[string]any{"input_tokens": 10, "output_tokens": 0},
			},
		})
		if curTurn == 1 {
			send("content_block_start", map[string]any{
				"type":          "content_block_start",
				"index":         0,
				"content_block": map[string]any{"type": "text", "text": ""},
			})
			send("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": 0,
				"delta": map[string]any{"type": "text_delta", "text": "Checking. "},
			})
			send("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
			send("content_block_start", map[string]any{
				"type":          "content_block_start",
				"index":         1,
				"content_block": map[string]any{"type": "tool_use", "id": "tu_live_1", "name": "Write", "input": map[string]any{}},
			})
			rawIn, _ := json.Marshal(map[string]any{"file_path": okPath, "content": "live-ok-content"})
			send("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": 1,
				"delta": map[string]any{"type": "input_json_delta", "partial_json": string(rawIn)},
			})
			send("content_block_stop", map[string]any{"type": "content_block_stop", "index": 1})
			send("message_delta", map[string]any{
				"type":  "message_delta",
				"delta": map[string]any{"stop_reason": "tool_use"},
				"usage": map[string]any{"output_tokens": 6},
			})
		} else {
			send("content_block_start", map[string]any{
				"type":          "content_block_start",
				"index":         0,
				"content_block": map[string]any{"type": "text", "text": ""},
			})
			send("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": 0,
				"delta": map[string]any{"type": "text_delta", "text": "LIVE_OK"},
			})
			send("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
			send("message_delta", map[string]any{
				"type":  "message_delta",
				"delta": map[string]any{"stop_reason": "end_turn"},
				"usage": map[string]any{"output_tokens": 3},
			})
		}
		send("message_stop", map[string]any{"type": "message_stop"})
	}))
	defer mock.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := NewSession(ctx, SessionOpts{
		Agent:      preset,
		BinaryPath: bin,
		TargetID:   "local",
		Cwd:        workDir,
		ExtraEnv: []string{
			"ANTHROPIC_BASE_URL=" + mock.URL,
			"ANTHROPIC_AUTH_TOKEN=test-token",
			"ANTHROPIC_MODEL=claude-sonnet-5-6",
		},
	})
	if err != nil {
		t.Fatalf("NewSession(claude): %v", err)
	}
	defer sess.Close()

	initSnap := waitSnap(t, sess, func(s Snapshot) bool {
		return len(s.AvailableCommands) > 5 && len(s.AvailableModels) >= 4
	}, "live claude initialize metadata")
	t.Logf("live claude init: cmds=%d models=%d thinking=%v mode=%s", len(initSnap.AvailableCommands), len(initSnap.AvailableModels), initSnap.AvailableThinking, initSnap.Mode)

	if err := sess.SendPrompt(ctx, "write ok.txt"); err != nil {
		t.Fatal(err)
	}
	blk := waitSnap(t, sess, func(s Snapshot) bool {
		return s.State == StateBlocked && s.PendingApproval != nil
	}, "live claude Write permission prompt")
	if err := sess.RespondApproval(blk.PendingApproval.ApprovalID, "allow", "Allow", true); err != nil {
		t.Fatal(err)
	}
	done := waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateDone }, "live claude turn done")
	var full strings.Builder
	for _, e := range done.Entries {
		if e.Kind == EntryAssistant {
			full.WriteString(e.Text)
		}
	}
	mu.Lock()
	gotTurns := turn
	mu.Unlock()
	if !strings.Contains(full.String(), "Checking.") || !strings.Contains(full.String(), "LIVE_OK") {
		t.Fatalf("unexpected live assistant text: %q (turn=%d err=%q)", full.String(), gotTurns, done.Err)
	}
	// Verify streamed text was NOT duplicated by the assistant completion message.
	if strings.Count(full.String(), "LIVE_OK") != 1 || strings.Count(full.String(), "Checking.") != 1 {
		t.Fatalf("expected Checking. and LIVE_OK once (no duplicate), got %q", full.String())
	}
	if done.Usage.OutputTokens <= 0 {
		t.Fatalf("expected OutputTokens > 0, got %+v", done.Usage)
	}
	written, err := os.ReadFile(okPath)
	if err != nil || string(written) != "live-ok-content" {
		t.Fatalf("expected ok.txt created by claude.exe, got %q err=%v", string(written), err)
	}
	if err := sess.SetModel(ctx, "opus"); err != nil {
		t.Fatalf("SetModel(opus): %v", err)
	}
	if err := sess.SetMode(ctx, "plan"); err != nil {
		t.Fatalf("SetMode(plan): %v", err)
	}
	waitSnap(t, sess, func(s Snapshot) bool { return s.Mode == "plan" }, "live mode=plan")
	t.Logf("live claude SUCCESS: text=%q turns=%d usage=%+v", full.String(), gotTurns, done.Usage)
}

func TestLiveClaudeCodeThroughGottaGateway(t *testing.T) {
	if os.Getenv("GOTTA_LIVE_CLAUDE_TEST") != "1" {
		t.Skip("set GOTTA_LIVE_CLAUDE_TEST=1 to run live Claude Code through Gotta Gateway")
	}
	bin, err := exec.LookPath("claude")
	if err != nil {
		t.Fatalf("claude not found on PATH: %v", err)
	}
	preset, ok := agentcli.FindPreset("claude")
	if !ok {
		t.Fatal("missing claude preset")
	}

	oaiUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if stream, _ := body["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"GW_\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "chatcmpl_live",
			"choices": []map[string]any{{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "GW_OK"}}},
			"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 2},
		})
	}))
	defer oaiUp.Close()

	pool := &agentcfg.PoolConfig{
		DefaultModel: "mockoai/test-model",
		Gateway: agentcfg.GatewaySettings{
			Enabled: true,
			Port:    0,
			Token:   "gt-live-claude-tok",
		},
		Providers: []agentcfg.ProviderConfig{{
			ID:      "mockoai",
			BaseURL: oaiUp.URL + "/v1",
			APIKey:  "sk-mock",
			API:     "openai-completions",
			Models:  []agentcfg.ModelEntry{{ID: "test-model", ContextWindow: 128000}},
		}},
	}
	srv := gateway.New(pool)
	if err := srv.Apply(pool); err != nil {
		t.Fatalf("gateway Apply: %v", err)
	}
	defer srv.Stop()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := NewSession(ctx, SessionOpts{
		Agent:      preset,
		BinaryPath: bin,
		TargetID:   "local",
		Cwd:        t.TempDir(),
		ExtraEnv: []string{
			"ANTHROPIC_BASE_URL=" + srv.Addr(),
			"ANTHROPIC_AUTH_TOKEN=gt-live-claude-tok",
			"ANTHROPIC_MODEL=mockoai/test-model",
		},
	})
	if err != nil {
		t.Fatalf("NewSession(claude+gateway): %v", err)
	}
	defer sess.Close()

	waitSnap(t, sess, func(s Snapshot) bool { return len(s.AvailableModels) >= 4 }, "gateway claude init")
	if err := sess.SendPrompt(ctx, "say GW_OK"); err != nil {
		t.Fatal(err)
	}
	done := waitSnap(t, sess, func(s Snapshot) bool { return s.State == StateDone }, "gateway claude done")
	var full strings.Builder
	for _, e := range done.Entries {
		if e.Kind == EntryAssistant {
			full.WriteString(e.Text)
		}
	}
	if !strings.Contains(full.String(), "GW_OK") {
		t.Fatalf("expected GW_OK via Gotta Gateway, got %q (err=%q)", full.String(), done.Err)
	}
	t.Logf("live claude via Gotta Gateway SUCCESS: text=%q", full.String())
}

func TestLiveClaudeCodeThroughConfiguredGottaGateway(t *testing.T) {
	if os.Getenv("GOTTA_LIVE_REAL_GATEWAY_TEST") != "1" {
		t.Skip("set GOTTA_LIVE_REAL_GATEWAY_TEST=1 to run live Claude Code against configured Gotta Gateway providers")
	}
	bin, err := exec.LookPath("claude")
	if err != nil {
		t.Fatalf("claude not found on PATH: %v", err)
	}
	preset, ok := agentcli.FindPreset("claude")
	if !ok {
		t.Fatal("missing claude preset")
	}
	loaded, err := agentcfg.LoadPool()
	if err != nil {
		t.Fatalf("agentcfg.LoadPool: %v", err)
	}
	if len(loaded.Providers) == 0 {
		t.Fatalf("no providers configured in Gotta providers.json")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free port: %v", err)
	}
	freePort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	pool := loaded.Clone()
	pool.Gateway.Enabled = true
	pool.Gateway.Port = freePort
	pool.Gateway.Token = "gt-live-real-gw-test"
	pool.Normalize()

	srv := gateway.New(pool)
	if err := srv.Apply(pool); err != nil {
		t.Fatalf("gateway Apply: %v", err)
	}
	defer srv.Stop()
	gwAddr := srv.Addr()
	t.Logf("ephemeral gateway listening at %s (providers=%d models=%d default=%q)", gwAddr, len(pool.Providers), pool.TotalModels(), pool.DefaultModel)

	findModel := func(provID, wantModel string) string {
		for _, p := range pool.Providers {
			if !strings.EqualFold(p.ID, provID) {
				continue
			}
			for _, m := range p.Models {
				if m.ID == wantModel {
					return p.ID + "/" + m.ID
				}
			}
		}
		return ""
	}
	findFirstEndpointOnly := func(provID, wantEP string) string {
		for _, p := range pool.Providers {
			if !strings.EqualFold(p.ID, provID) {
				continue
			}
			for _, m := range p.Models {
				hasWant := false
				hasMsg := false
				for _, ep := range m.Endpoints {
					if ep == wantEP {
						hasWant = true
					}
					if ep == "/messages" {
						hasMsg = true
					}
				}
				if hasWant && (wantEP == "/messages" || !hasMsg) {
					return p.ID + "/" + m.ID
				}
			}
		}
		return ""
	}

	type testCase struct {
		name      string
		model     string
		replyMark string
	}
	var cases []testCase
	if m := findModel("kimi-code-plan-cn", "k3.2-flash"); m != "" {
		cases = append(cases, testCase{name: "kimi_k3_2_flash", model: m, replyMark: "REAL_KIMI_OK"})
	} else if pool.DefaultModel != "" {
		cases = append(cases, testCase{name: "default_model", model: pool.DefaultModel, replyMark: "REAL_DEFAULT_OK"})
	}
	if m := findModel("commandcode", "Qwen/Qwen3.7-Flash"); m != "" {
		cases = append(cases, testCase{name: "commandcode_chat", model: m, replyMark: "REAL_CC_CHAT_OK"})
	} else if m := findFirstEndpointOnly("commandcode", "/chat/completions"); m != "" {
		cases = append(cases, testCase{name: "commandcode_chat", model: m, replyMark: "REAL_CC_CHAT_OK"})
	}
	if m := findModel("commandcode", "claude-haiku-5-5"); m != "" {
		cases = append(cases, testCase{name: "commandcode_messages", model: m, replyMark: "REAL_CC_MSG_OK"})
	} else if m := findModel("commandcode", "claude-sonnet-5-6"); m != "" {
		cases = append(cases, testCase{name: "commandcode_messages", model: m, replyMark: "REAL_CC_MSG_OK"})
	} else if m := findFirstEndpointOnly("commandcode", "/messages"); m != "" {
		cases = append(cases, testCase{name: "commandcode_messages", model: m, replyMark: "REAL_CC_MSG_OK"})
	}

	if len(cases) == 0 {
		t.Fatal("no matching models found in configured pool")
	}

	dumpGatewayLogs := func(t *testing.T, startIdx int) {
		t.Helper()
		snap := srv.Snapshot()
		for i := startIdx; i < len(snap.RecentCalls); i++ {
			c := snap.RecentCalls[i]
			t.Logf("  gw[%d] %s %s model=%q prov=%q status=%d lat=%dms err=%q",
				i, c.Method, c.Path, c.Model, c.Provider, c.Status, c.LatencyMS, c.Error)
		}
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			logStart := len(srv.Snapshot().RecentCalls)
			workDir := t.TempDir()
			const probeContent = "gotta-gateway-probe-42"
			if err := os.WriteFile(filepath.Join(workDir, "hello.txt"), []byte(probeContent), 0o600); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()

			sess, err := NewSession(ctx, SessionOpts{
				Agent:      preset,
				BinaryPath: bin,
				TargetID:   "local",
				Cwd:        workDir,
				ExtraEnv: []string{
					"ANTHROPIC_BASE_URL=" + gwAddr,
					"ANTHROPIC_AUTH_TOKEN=gt-live-real-gw-test",
					"ANTHROPIC_MODEL=" + tc.model,
				},
			})
			if err != nil {
				t.Fatalf("NewSession(%s): %v", tc.model, err)
			}
			defer sess.Close()
			defer dumpGatewayLogs(t, logStart)

			waitSnap(t, sess, func(s Snapshot) bool {
				return len(s.AvailableModels) >= 1 && len(s.AvailableCommands) >= 1
			}, "claude init for "+tc.model)

			// Turn 1: simple reply
			if err := sess.SendPrompt(ctx, "Reply with exactly: "+tc.replyMark); err != nil {
				t.Fatalf("SendPrompt turn1: %v", err)
			}
			snap1 := waitSnap(t, sess, func(s Snapshot) bool {
				return s.State == StateDone || s.State == StateError || s.State == StateExited
			}, "turn1 done for "+tc.model)
			var text1 strings.Builder
			for _, e := range snap1.Entries {
				if e.Kind == EntryAssistant {
					text1.WriteString(e.Text)
				}
			}
			if snap1.State != StateDone || !strings.Contains(text1.String(), tc.replyMark) {
				t.Fatalf("turn1 FAILED model=%s state=%s err=%q text=%q entries=%d", tc.model, snap1.State, snap1.Err, text1.String(), len(snap1.Entries))
			}
			t.Logf("turn1 OK model=%s text=%q usage=%+v", tc.model, strings.TrimSpace(text1.String()), snap1.Usage)

			// Turn 2: real Read tool call + permission approval if prompted
			prevEntries := len(snap1.Entries)
			if err := sess.SendPrompt(ctx, "Use the Read tool to read hello.txt in the current directory, then reply with its exact contents."); err != nil {
				t.Fatalf("SendPrompt turn2: %v", err)
			}
			deadline := time.Now().Add(60 * time.Second)
			var snap2 Snapshot
			for {
				snap2 = sess.Snapshot()
				if snap2.State == StateBlocked && snap2.PendingApproval != nil {
					t.Logf("approving tool call: %s", snap2.PendingApproval.ToolName)
					if err := sess.RespondApproval(snap2.PendingApproval.ApprovalID, "allow", "Allow", true); err != nil {
						t.Fatalf("RespondApproval: %v", err)
					}
					time.Sleep(150 * time.Millisecond)
					continue
				}
				if (snap2.State == StateDone || snap2.State == StateError || snap2.State == StateExited) && len(snap2.Entries) > prevEntries {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("turn2 TIMEOUT model=%s state=%s err=%q", tc.model, snap2.State, snap2.Err)
				}
				time.Sleep(150 * time.Millisecond)
			}
			var text2 strings.Builder
			for i := prevEntries; i < len(snap2.Entries); i++ {
				if snap2.Entries[i].Kind == EntryAssistant {
					text2.WriteString(snap2.Entries[i].Text)
				}
			}
			if snap2.State != StateDone || !strings.Contains(text2.String(), probeContent) {
				t.Fatalf("turn2 FAILED model=%s state=%s err=%q text=%q", tc.model, snap2.State, snap2.Err, text2.String())
			}
			t.Logf("turn2 OK model=%s text=%q usage=%+v", tc.model, strings.TrimSpace(text2.String()), snap2.Usage)
		})
	}
}
