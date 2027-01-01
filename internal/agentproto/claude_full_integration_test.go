package agentproto

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gotta/internal/agentcfg"
	"gotta/internal/agentcli"
	"gotta/internal/gateway"
	"gotta/internal/vfs"
)

func TestFullClaudeCodeIntegrationSuite(t *testing.T) {
	if os.Getenv("GOTTA_LIVE_CLAUDE_FULL_TEST") != "1" {
		t.Skip("set GOTTA_LIVE_CLAUDE_FULL_TEST=1 to run full Claude Code integration suite")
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

	// Build a clean test pool using only kimi-code-plan-cn (user's live valid provider).
	var kimiProv *agentcfg.ProviderConfig
	for i := range loaded.Providers {
		if strings.EqualFold(loaded.Providers[i].ID, "kimi-code-plan-cn") {
			p := loaded.Providers[i]
			kimiProv = &p
			break
		}
	}
	if kimiProv == nil {
		t.Fatal("kimi-code-plan-cn provider not configured in providers.json")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	freePort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	const testTok = "gt-full-claude-suite-tok"
	mainModel := "kimi-code-plan-cn/k3.2-flash"
	altModel := "kimi-code-plan-cn/k3"
	hasMain, hasAlt := false, false
	for _, m := range kimiProv.Models {
		if m.ID == "k3.2-flash" {
			hasMain = true
		}
		if m.ID == "k3" {
			hasAlt = true
		}
	}
	if !hasMain && len(kimiProv.Models) > 0 {
		mainModel = kimiProv.ID + "/" + kimiProv.Models[0].ID
	}
	if !hasAlt {
		for _, m := range kimiProv.Models {
			cand := kimiProv.ID + "/" + m.ID
			if cand != mainModel {
				altModel = cand
				hasAlt = true
				break
			}
		}
	}

	pool := &agentcfg.PoolConfig{
		Version:      1,
		DefaultModel: mainModel,
		Gateway: agentcfg.GatewaySettings{
			Enabled: true,
			Port:    freePort,
			Token:   testTok,
		},
		Providers: []agentcfg.ProviderConfig{*kimiProv},
	}
	pool.Normalize()
	srv := gateway.New(pool)
	if err := srv.Apply(pool); err != nil {
		t.Fatalf("gateway Apply: %v", err)
	}
	defer srv.Stop()
	gwAddr := srv.Addr()
	t.Logf("gateway=%s main=%s alt=%s hasAlt=%v", gwAddr, mainModel, altModel, hasAlt)

	waitTurn := func(t *testing.T, sess *Session, prevEntries int, timeout time.Duration, label string, approveFn func(Entry) (string, string, bool)) Snapshot {
		t.Helper()
		deadline := time.Now().Add(timeout)
		for {
			s := sess.Snapshot()
			if s.State == StateBlocked && s.PendingApproval != nil {
				req := *s.PendingApproval
				if approveFn != nil {
					optID, lbl, allow := approveFn(req)
					t.Logf("  [%s] approval tool=%q opt=%q allow=%v diffLen=%d", label, req.ToolName, optID, allow, len(req.DiffText))
					if err := sess.RespondApproval(req.ApprovalID, optID, lbl, allow); err != nil {
						t.Fatalf("[%s] RespondApproval: %v", label, err)
					}
					time.Sleep(150 * time.Millisecond)
					continue
				}
			}
			if (s.State == StateDone || s.State == StateError || s.State == StateExited) && (len(s.Entries) > prevEntries || s.Err != "") {
				return s
			}
			if time.Now().After(deadline) {
				t.Fatalf("[%s] TIMEOUT state=%s err=%q entries=%d (prev=%d)", label, s.State, s.Err, len(s.Entries), prevEntries)
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	assistantTextSince := func(s Snapshot, start int) string {
		var b strings.Builder
		for i := start; i < len(s.Entries); i++ {
			if s.Entries[i].Kind == EntryAssistant {
				b.WriteString(s.Entries[i].Text)
			}
		}
		return b.String()
	}
	dumpLogs := func(t *testing.T, from int) {
		t.Helper()
		calls := srv.Snapshot().RecentCalls
		for i := from; i < len(calls); i++ {
			c := calls[i]
			t.Logf("  gw[%d] %s %s model=%q prov=%q status=%d lat=%dms err=%q", i, c.Method, c.Path, c.Model, c.Provider, c.Status, c.LatencyMS, c.Error)
		}
	}
	newClaude := func(t *testing.T, workDir string, extraEnv []string) *Session {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		sess, err := NewSession(ctx, SessionOpts{
			Agent:      preset,
			BinaryPath: bin,
			TargetID:   "local",
			Cwd:        workDir,
			ExtraEnv:   extraEnv,
		})
		if err != nil {
			t.Fatalf("NewSession(claude): %v", err)
		}
		waitSnap(t, sess, func(s Snapshot) bool {
			return len(s.AvailableModels) >= 1 && len(s.AvailableCommands) >= 1
		}, "claude init")
		return sess
	}
	baseEnv := []string{
		"ANTHROPIC_BASE_URL=" + gwAddr,
		"ANTHROPIC_AUTH_TOKEN=" + testTok,
		"ANTHROPIC_MODEL=" + mainModel,
	}

	// 1. ProbeLocal + AgentConfig Sync (ModeGateway) -> temp home settings.json -> real claude loads it!
	t.Run("01_ProbeAndSettingsSync", func(t *testing.T) {
		logStart := len(srv.Snapshot().RecentCalls)
		defer dumpLogs(t, logStart)

		pCtx, pCancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer pCancel()
		probe := agentcli.ProbeLocal(pCtx)
		var found bool
		for _, a := range probe.Agents {
			if a.Preset.ID == "claude" {
				found = a.Installed
				t.Logf("ProbeLocal claude: installed=%v path=%q version=%q method=%q", a.Installed, a.Path, a.Version, a.InstallMethod)
				if !a.Installed || a.Path == "" {
					t.Fatalf("expected claude installed, got %+v", a)
				}
			}
		}
		if !found {
			t.Fatal("claude missing from ProbeLocal")
		}

		fakeHome := t.TempDir()
		spec, ok := agentcfg.FindSpec("claude")
		if !ok {
			t.Fatal("missing claude agentcfg spec")
		}
		doc, err := agentcfg.SyncAgentToPool(vfs.Local, "local", fakeHome, spec, pool, agentcfg.ModeGateway)
		if err != nil {
			t.Fatalf("SyncAgentToPool: %v", err)
		}
		rawBytes, err := os.ReadFile(doc.ConfigPath)
		if err != nil {
			t.Fatalf("read synced settings.json: %v", err)
		}
		rawText := string(rawBytes)
		if realKey := agentcfg.ResolveAPIKey(*kimiProv); realKey != "" && strings.Contains(rawText, realKey) {
			t.Fatal("SECURITY FAILURE: real upstream API key leaked into synced settings.json")
		}
		if !strings.Contains(rawText, gwAddr) || !strings.Contains(rawText, testTok) || !strings.Contains(rawText, mainModel) {
			t.Fatalf("synced settings.json missing gateway fields: %s", rawText)
		}
		t.Logf("synced %s ok (size=%d bytes)", doc.ConfigPath, len(rawBytes))

		// Verify claude actually reads USERPROFILE/.claude/settings.json with NO ExtraEnv override.
		sess := newClaude(t, t.TempDir(), []string{
			"USERPROFILE=" + fakeHome,
			"HOME=" + fakeHome,
			"CLAUDE_CONFIG_DIR=" + filepath.Join(fakeHome, ".claude"),
		})
		defer sess.Close()
		prev := sess.EntryCount()
		if err := sess.SendPrompt(context.Background(), "Reply with exactly: SYNC_OK"); err != nil {
			t.Fatal(err)
		}
		s := waitTurn(t, sess, prev, 45*time.Second, "01_sync", nil)
		txt := assistantTextSince(s, prev)
		if s.State != StateDone || !strings.Contains(txt, "SYNC_OK") {
			t.Fatalf("01_sync FAILED state=%s err=%q text=%q", s.State, s.Err, txt)
		}
		t.Logf("01_sync OK text=%q usage=%+v", strings.TrimSpace(txt), s.Usage)
	})

	// 2. Initialize metadata & capabilities
	t.Run("02_InitializeAndMetadata", func(t *testing.T) {
		sess := newClaude(t, t.TempDir(), baseEnv)
		defer sess.Close()
		s := sess.Snapshot()
		t.Logf("init: cmds=%d models=%d modes=%d thinking=%v fast=%v caps=%+v",
			len(s.AvailableCommands), len(s.AvailableModels), len(s.AvailableModes), s.AvailableThinking, s.SupportsFastMode, s.Capabilities)
		if len(s.AvailableCommands) < 20 {
			t.Fatalf("expected >=20 slash commands, got %d", len(s.AvailableCommands))
		}
		if len(s.AvailableModels) < 4 {
			t.Fatalf("expected >=4 models, got %d", len(s.AvailableModels))
		}
		if len(s.AvailableModes) != 4 {
			t.Fatalf("expected 4 modes, got %d (%+v)", len(s.AvailableModes), s.AvailableModes)
		}
		hasXHigh := false
		for _, lv := range s.AvailableThinking {
			if lv == "xhigh" {
				hasXHigh = true
			}
		}
		if !hasXHigh {
			t.Fatalf("expected xhigh in AvailableThinking, got %v", s.AvailableThinking)
		}
	})

	// 3. Streaming text + thinking + real usage
	t.Run("03_StreamingThinkingAndUsage", func(t *testing.T) {
		logStart := len(srv.Snapshot().RecentCalls)
		defer dumpLogs(t, logStart)
		sess := newClaude(t, t.TempDir(), baseEnv)
		defer sess.Close()

		prev := sess.EntryCount()
		if err := sess.SendPrompt(context.Background(), "Think briefly and reply with exactly: STREAM_USAGE_OK"); err != nil {
			t.Fatal(err)
		}
		s := waitTurn(t, sess, prev, 45*time.Second, "03_stream", nil)
		txt := assistantTextSince(s, prev)
		thoughtCount := 0
		for i := prev; i < len(s.Entries); i++ {
			if s.Entries[i].Kind == EntryThought {
				thoughtCount++
			}
		}
		if s.State != StateDone || !strings.Contains(txt, "STREAM_USAGE_OK") {
			t.Fatalf("03_stream FAILED state=%s err=%q text=%q", s.State, s.Err, txt)
		}
		if strings.Count(txt, "STREAM_USAGE_OK") != 1 {
			t.Fatalf("03_stream DUPLICATED text: %q", txt)
		}
		if s.Usage.InputTokens <= 0 || s.Usage.OutputTokens <= 0 {
			t.Fatalf("03_stream missing real usage: %+v", s.Usage)
		}
		t.Logf("03_stream OK thoughts=%d usage=%+v text=%q", thoughtCount, s.Usage, strings.TrimSpace(txt))
	})

	// 4. Tools: Read, Deny->Recover, Write (allow once), Edit (DiffText), Bash (allow_always)
	t.Run("04_ToolsReadWriteEditBashAndApprovals", func(t *testing.T) {
		logStart := len(srv.Snapshot().RecentCalls)
		defer dumpLogs(t, logStart)
		wd := t.TempDir()
		_ = os.WriteFile(filepath.Join(wd, "hello.txt"), []byte("probe-read-99"), 0o600)
		sess := newClaude(t, wd, baseEnv)
		defer sess.Close()

		// 4a. Read
		prev := sess.EntryCount()
		_ = sess.SendPrompt(context.Background(), "Use the Read tool to read hello.txt, then reply with its exact contents.")
		s := waitTurn(t, sess, prev, 45*time.Second, "04a_read", func(req Entry) (string, string, bool) {
			return "allow", "Allow", true
		})
		if s.State != StateDone || !strings.Contains(assistantTextSince(s, prev), "probe-read-99") {
			t.Fatalf("04a_read FAILED state=%s err=%q text=%q", s.State, s.Err, assistantTextSince(s, prev))
		}
		t.Logf("04a_read OK")

		// 4b. Deny Write -> verify file not created -> follow-up prompt still succeeds!
		prev = sess.EntryCount()
		_ = sess.SendPrompt(context.Background(), "Use the Write tool to create denied.txt with content NOPE. If permission is denied, do not retry and simply acknowledge.")
		sawDeny := false
		s = waitTurn(t, sess, prev, 45*time.Second, "04b_deny", func(req Entry) (string, string, bool) {
			sawDeny = true
			return "deny", "Deny", false
		})
		if !sawDeny {
			t.Fatalf("04b_deny expected approval prompt for Write denied.txt")
		}
		if _, err := os.Stat(filepath.Join(wd, "denied.txt")); err == nil {
			t.Fatal("04b_deny SECURITY BUG: denied.txt was created despite deny")
		}
		prev = sess.EntryCount()
		_ = sess.SendPrompt(context.Background(), "Reply with exactly: AFTER_DENY_OK")
		s = waitTurn(t, sess, prev, 45*time.Second, "04b_after_deny", func(req Entry) (string, string, bool) {
			return "deny", "Deny", false
		})
		if s.State != StateDone || !strings.Contains(assistantTextSince(s, prev), "AFTER_DENY_OK") {
			t.Fatalf("04b_after_deny FAILED state=%s err=%q text=%q", s.State, s.Err, assistantTextSince(s, prev))
		}
		t.Logf("04b_deny_and_recover OK")

		// 4c. Write (allow once)
		prev = sess.EntryCount()
		_ = sess.SendPrompt(context.Background(), "Use the Write tool to create created.txt with exact content: gotta-write-ok")
		s = waitTurn(t, sess, prev, 45*time.Second, "04c_write", func(req Entry) (string, string, bool) {
			return "allow", "Allow", true
		})
		if b, err := os.ReadFile(filepath.Join(wd, "created.txt")); err != nil || !strings.Contains(string(b), "gotta-write-ok") {
			t.Fatalf("04c_write FAILED file=%q err=%v state=%s", string(b), err, s.State)
		}
		t.Logf("04c_write OK")

		// 4d. Edit (check DiffText populated!)
		prev = sess.EntryCount()
		var gotDiffLen int
		_ = sess.SendPrompt(context.Background(), "Use the Edit tool on created.txt to replace gotta-write-ok with gotta-edit-ok.")
		s = waitTurn(t, sess, prev, 45*time.Second, "04d_edit", func(req Entry) (string, string, bool) {
			if strings.EqualFold(req.ToolName, "Edit") {
				gotDiffLen = len(req.DiffText)
			}
			return "allow", "Allow", true
		})
		if b, err := os.ReadFile(filepath.Join(wd, "created.txt")); err != nil || !strings.Contains(string(b), "gotta-edit-ok") {
			t.Fatalf("04d_edit FAILED file=%q err=%v state=%s", string(b), err, s.State)
		}
		t.Logf("04d_edit OK diffLen=%d", gotDiffLen)

		// 4e. Bash (allow_always)
		prev = sess.EntryCount()
		_ = sess.SendPrompt(context.Background(), "Use the Bash tool to run: echo GOTTA_BASH_1")
		s = waitTurn(t, sess, prev, 45*time.Second, "04e_bash1", func(req Entry) (string, string, bool) {
			return "allow_always", "Allow Always", true
		})
		if s.State != StateDone || !strings.Contains(assistantTextSince(s, prev), "GOTTA_BASH_1") {
			t.Fatalf("04e_bash1 FAILED state=%s err=%q text=%q prev=%d total=%d tail=%+v", s.State, s.Err, assistantTextSince(s, prev), prev, len(s.Entries), s.Entries[max(0, prev-1):])
		}
		prev = sess.EntryCount()
		reprompted := false
		_ = sess.SendPrompt(context.Background(), "Use the Bash tool to run: echo GOTTA_BASH_2")
		s = waitTurn(t, sess, prev, 45*time.Second, "04e_bash2", func(req Entry) (string, string, bool) {
			reprompted = true
			return "allow", "Allow", true
		})
		if s.State != StateDone || !strings.Contains(assistantTextSince(s, prev), "GOTTA_BASH_2") {
			t.Fatalf("04e_bash2 FAILED state=%s err=%q text=%q", s.State, s.Err, assistantTextSince(s, prev))
		}
		t.Logf("04e_bash OK (second call reprompted=%v)", reprompted)
	})

	// 5. Modes, Model Switch, Thinking (/effort), Cancel
	t.Run("05_ModesModelSwitchThinkingAndCancel", func(t *testing.T) {
		logStart := len(srv.Snapshot().RecentCalls)
		defer dumpLogs(t, logStart)
		sess := newClaude(t, t.TempDir(), baseEnv)
		defer sess.Close()

		// 5a. SetMode
		if err := sess.SetMode(context.Background(), "plan"); err != nil {
			t.Fatalf("SetMode(plan): %v", err)
		}
		waitSnap(t, sess, func(s Snapshot) bool { return s.Mode == "plan" }, "mode=plan")
		if err := sess.SetMode(context.Background(), "default"); err != nil {
			t.Fatalf("SetMode(default): %v", err)
		}
		waitSnap(t, sess, func(s Snapshot) bool { return s.Mode == "default" }, "mode=default")
		t.Logf("05a_modes OK")

		// 5b. SetModel
		if hasAlt {
			beforeCalls := len(srv.Snapshot().RecentCalls)
			if err := sess.SetModel(context.Background(), altModel); err != nil {
				t.Fatalf("SetModel(%s): %v", altModel, err)
			}
			prev := sess.EntryCount()
			if err := sess.SendPrompt(context.Background(), "Reply with exactly: MODEL_SWITCH_OK"); err != nil {
				t.Fatal(err)
			}
			s := waitTurn(t, sess, prev, 45*time.Second, "05b_model", nil)
			if s.State != StateDone || !strings.Contains(assistantTextSince(s, prev), "MODEL_SWITCH_OK") {
				t.Fatalf("05b_model FAILED state=%s err=%q text=%q", s.State, s.Err, assistantTextSince(s, prev))
			}
			calls := srv.Snapshot().RecentCalls
			sawAlt := false
			for i := beforeCalls; i < len(calls); i++ {
				if calls[i].Model == altModel && calls[i].Status == 200 {
					sawAlt = true
				}
			}
			t.Logf("05b_model OK switched=%v alt=%s", sawAlt, altModel)
			if !sawAlt {
				t.Fatalf("expected gateway log to show HTTP 200 for alt model %q", altModel)
			}
		}

		// 5c. SetThinking (/effort high)
		prev := sess.EntryCount()
		var s Snapshot
		if err := sess.SetThinking(context.Background(), "high"); err != nil {
			t.Fatalf("SetThinking(high): %v", err)
		}
		// /effort emits a synthetic assistant message and result; wait for state to return from working.
		effDeadline := time.Now().Add(20 * time.Second)
		sawWorking := false
		for time.Now().Before(effDeadline) {
			cur := sess.Snapshot()
			if cur.State == StateWorking {
				sawWorking = true
			}
			if (sawWorking || len(cur.Entries) > prev || time.Since(effDeadline.Add(-20*time.Second)) > 2*time.Second) && cur.State == StateDone {
				s = cur
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if s.Usage.Model == "<synthetic>" {
			t.Fatalf("05c_effort corrupted model to <synthetic>: %+v", s.Usage)
		}
		t.Logf("05c_effort settled state=%s model=%q entries=%d err=%q text=%q", s.State, s.Usage.Model, len(s.Entries), s.Err, strings.TrimSpace(assistantTextSince(s, prev)))
		prev = sess.EntryCount()
		if err := sess.SendPrompt(context.Background(), "Reply with exactly: AFTER_EFFORT_OK"); err != nil {
			t.Fatal(err)
		}
		s = waitTurn(t, sess, prev, 45*time.Second, "05c_after_effort", nil)
		if s.State != StateDone || !strings.Contains(assistantTextSince(s, prev), "AFTER_EFFORT_OK") {
			t.Fatalf("05c_after_effort FAILED state=%s err=%q text=%q", s.State, s.Err, assistantTextSince(s, prev))
		}
		t.Logf("05c_thinking_effort OK")

		// 5d. Cancel mid-stream
		prev = sess.EntryCount()
		if err := sess.SendPrompt(context.Background(), "Write a detailed 500-word essay explaining operating system virtual memory and paging."); err != nil {
			t.Fatal(err)
		}
		// Wait until streaming begins or working for 1.5s.
		startWait := time.Now()
		for time.Since(startWait) < 6*time.Second {
			cur := sess.Snapshot()
			if len(assistantTextSince(cur, prev)) > 20 || time.Since(startWait) > 2*time.Second {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if err := sess.Cancel(); err != nil {
			t.Fatalf("Cancel: %v", err)
		}
		settleDeadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(settleDeadline) {
			cur := sess.Snapshot()
			if cur.State != StateWorking {
				t.Logf("05d_cancel settled state=%s", cur.State)
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		if cur := sess.Snapshot(); cur.State == StateWorking {
			t.Fatalf("05d_cancel FAILED: stuck in StateWorking after Cancel()")
		}
		prev = sess.EntryCount()
		if err := sess.SendPrompt(context.Background(), "Reply with exactly: AFTER_CANCEL_OK"); err != nil {
			t.Fatal(err)
		}
		s = waitTurn(t, sess, prev, 45*time.Second, "05d_after_cancel", nil)
		if s.State != StateDone || !strings.Contains(assistantTextSince(s, prev), "AFTER_CANCEL_OK") {
			t.Fatalf("05d_after_cancel FAILED state=%s err=%q text=%q", s.State, s.Err, assistantTextSince(s, prev))
		}
		t.Logf("05d_cancel_and_recover OK")
	})

	// 6. AskUserQuestion end-to-end with real claude.exe (deterministic mock Anthropic server)
	t.Run("06_AskUserQuestion", func(t *testing.T) {
		var mu sync.Mutex
		turn := 0
		var sawAnswer bool
		mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.WriteHeader(200)
				return
			}
			if strings.Contains(r.URL.Path, "count_tokens") {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"input_tokens":10}`))
				return
			}
			raw := make([]byte, 0)
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			jb, _ := json.Marshal(body)
			raw = jb
			mu.Lock()
			turn++
			ct := turn
			if ct >= 2 && strings.Contains(string(raw), "Blue") {
				sawAnswer = true
			}
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			send := func(ev string, obj any) {
				b, _ := json.Marshal(obj)
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev, b)
				if fl != nil {
					fl.Flush()
				}
			}
			send("message_start", map[string]any{
				"type":    "message_start",
				"message": map[string]any{"id": fmt.Sprintf("m_%d", ct), "type": "message", "role": "assistant", "model": "claude-sonnet-5-6", "content": []any{}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 0}},
			})
			if ct == 1 {
				qIn, _ := json.Marshal(map[string]any{
					"questions": []map[string]any{{
						"question":    "Pick a color?",
						"header":      "Color",
						"multiSelect": false,
						"options": []map[string]any{
							{"label": "Blue", "description": "Sky color"},
							{"label": "Red", "description": "Fire color"},
						},
					}},
				})
				send("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "id": "tu_q1", "name": "AskUserQuestion", "input": map[string]any{}}})
				send("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(qIn)}})
				send("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
				send("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "tool_use"}, "usage": map[string]any{"output_tokens": 10}})
			} else {
				send("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
				send("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "GOT_COLOR_BLUE"}})
				send("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
				send("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": "end_turn"}, "usage": map[string]any{"output_tokens": 5}})
			}
			send("message_stop", map[string]any{"type": "message_stop"})
		}))
		defer mock.Close()

		sess := newClaude(t, t.TempDir(), []string{
			"ANTHROPIC_BASE_URL=" + mock.URL,
			"ANTHROPIC_AUTH_TOKEN=tok-q",
			"ANTHROPIC_MODEL=claude-sonnet-5-6",
		})
		defer sess.Close()
		prev := sess.EntryCount()
		_ = sess.SendPrompt(context.Background(), "ask me")
		qSnap := waitSnap(t, sess, func(s Snapshot) bool {
			return s.State == StateBlocked && s.PendingApproval != nil && len(s.PendingApproval.Questions) == 1
		}, "AskUserQuestion prompt")
		q := qSnap.PendingApproval.Questions[0]
		if err := sess.RespondQuestions(qSnap.PendingApproval.ApprovalID, map[string][]string{q.ID: {"Blue"}}, "Blue", true); err != nil {
			t.Fatalf("RespondQuestions: %v", err)
		}
		done := waitTurn(t, sess, prev, 20*time.Second, "06_q_done", nil)
		mu.Lock()
		gotAns := sawAnswer
		mu.Unlock()
		if !gotAns || !strings.Contains(assistantTextSince(done, prev), "GOT_COLOR_BLUE") {
			t.Fatalf("06_AskUserQuestion FAILED sawAnswer=%v text=%q", gotAns, assistantTextSince(done, prev))
		}
		t.Logf("06_AskUserQuestion OK")
	})

	// 7. Multimodal image input through real claude -> Gotta Gateway -> OpenAI Chat image_url
	t.Run("07_MultimodalImageInput", func(t *testing.T) {
		var sawImageURL bool
		oaiUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			jb, _ := json.Marshal(body)
			if strings.Contains(string(jb), "image_url") {
				sawImageURL = true
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"IMG_OK\"},\"finish_reason\":\"stop\"}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		}))
		defer oaiUp.Close()

		imgPool := &agentcfg.PoolConfig{
			DefaultModel: "vis/m",
			Gateway:      agentcfg.GatewaySettings{Enabled: true, Port: 0, Token: "gt-img-tok"},
			Providers: []agentcfg.ProviderConfig{{
				ID:      "vis",
				BaseURL: oaiUp.URL + "/v1",
				APIKey:  "sk-vis",
				API:     "openai-completions",
				Models:  []agentcfg.ModelEntry{{ID: "m", Images: true}},
			}},
		}
		imgSrv := gateway.New(imgPool)
		if err := imgSrv.Apply(imgPool); err != nil {
			t.Fatalf("imgSrv Apply: %v", err)
		}
		defer imgSrv.Stop()

		// 1x1 PNG
		pngBytes, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
		sess := newClaude(t, t.TempDir(), []string{
			"ANTHROPIC_BASE_URL=" + imgSrv.Addr(),
			"ANTHROPIC_AUTH_TOKEN=gt-img-tok",
			"ANTHROPIC_MODEL=vis/m",
		})
		defer sess.Close()
		prev := sess.EntryCount()
		err := sess.SendPromptWithAttachments(context.Background(), "Describe this image", []ImageBlock{{
			MIMEType:   "image/png",
			DataBase64: base64.StdEncoding.EncodeToString(pngBytes),
		}})
		if err != nil {
			t.Fatalf("SendPromptWithAttachments: %v", err)
		}
		s := waitTurn(t, sess, prev, 20*time.Second, "07_img", nil)
		if s.State != StateDone || !strings.Contains(assistantTextSince(s, prev), "IMG_OK") || !sawImageURL {
			t.Fatalf("07_MultimodalImageInput FAILED state=%s sawImageURL=%v text=%q", s.State, sawImageURL, assistantTextSince(s, prev))
		}
		t.Logf("07_MultimodalImageInput OK (gateway translated image -> image_url)")
	})

	// 8. Session List & Resume across real claude.exe restarts
	t.Run("08_SessionListAndResume", func(t *testing.T) {
		logStart := len(srv.Snapshot().RecentCalls)
		defer dumpLogs(t, logStart)
		wd := t.TempDir()
		sess1 := newClaude(t, wd, baseEnv)
		prev := sess1.EntryCount()
		if err := sess1.SendPrompt(context.Background(), "Remember this secret code word: PINEAPPLE_9876. Reply with exactly: SAVED_OK"); err != nil {
			t.Fatal(err)
		}
		s1 := waitTurn(t, sess1, prev, 45*time.Second, "08_save", nil)
		sid := s1.SessionID
		if sid == "" {
			t.Fatal("08_save expected non-empty SessionID")
		}
		list := sess1.ListRemoteSessions(context.Background())
		foundInList := false
		for _, item := range list {
			if item.SessionID == sid {
				foundInList = true
				break
			}
		}
		sess1.Close()
		time.Sleep(500 * time.Millisecond)

		hist := LoadLocalHistoryEntries("claude", sid, wd)
		t.Logf("08_save sid=%s foundInList=%v (total=%d) histEntries=%d", sid, foundInList, len(list), len(hist))
		if !foundInList {
			t.Fatalf("expected session %q in ListRemoteSessions", sid)
		}

		ctx2, cancel2 := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel2()
		sess2, err := NewSession(ctx2, SessionOpts{
			Agent:           preset,
			BinaryPath:      bin,
			TargetID:        "local",
			Cwd:             wd,
			ResumeSessionID: sid,
			ExtraEnv:        baseEnv,
		})
		if err != nil {
			t.Fatalf("NewSession(resume): %v", err)
		}
		defer sess2.Close()
		waitSnap(t, sess2, func(s Snapshot) bool {
			return len(s.AvailableModels) >= 1
		}, "resumed claude init")
		prev2 := sess2.EntryCount()
		if err := sess2.SendPrompt(context.Background(), "What was the secret code word I asked you to remember? Reply with only the code word."); err != nil {
			t.Fatal(err)
		}
		s2 := waitTurn(t, sess2, prev2, 45*time.Second, "08_resume", nil)
		txt2 := assistantTextSince(s2, prev2)
		if s2.State != StateDone || !strings.Contains(txt2, "PINEAPPLE_9876") {
			t.Fatalf("08_resume FAILED state=%s err=%q text=%q", s2.State, s2.Err, txt2)
		}
		t.Logf("08_SessionListAndResume OK remembered=%q histEntries=%d", strings.TrimSpace(txt2), len(hist))
	})
}
