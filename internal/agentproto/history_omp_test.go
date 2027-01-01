package agentproto

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gotta/internal/agentcli"
)

func TestOmpSessionScannerAndHistoryStore(t *testing.T) {
	home := t.TempDir()

	// Missing directory returns empty without error.
	hs := NewHistoryStore(filepath.Join(t.TempDir(), "agent-sessions.json"))
	if got := hs.listWithHome("omp", "local", home, home, 10); len(got) != 0 {
		t.Fatalf("expected empty list for missing ~/.omp/agent/sessions, got %+v", got)
	}

	projCwd := filepath.Join(home, "repo-alpha")
	sessDir := filepath.Join(home, ".omp", "agent", "sessions", "--repo-alpha--")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1) Session with populated omp padded header title + session v3 + thinking + model + messages.
	f1 := filepath.Join(sessDir, "2026-12-30T10-00-00-000Z_01a2c6af-0001-7000-8000-000000000001.jsonl")
	body1 := strings.Join([]string{
		`{"type":"title","v":1,"title":"Fix ACP shutdown race","updatedAt":"2026-12-30T10:01:00.000Z","pad":"                                "}`,
		`{"type":"session","version":3,"id":"01a2c6af-0001-7000-8000-000000000001","timestamp":"2026-12-30T10:00:00.000Z","cwd":` + jsonQuote(projCwd) + `}`,
		`{"type":"thinking_level_change","id":"t1","parentId":null,"timestamp":"2026-12-30T10:00:01.000Z","runtime":{"version":"19.8.9"},"thinkingLevel":"high","configured":null}`,
		`{"type":"model_change","provider":"anthropic","modelId":"claude-sonnet-4"}`,
		`{"type":"message","message":{"role":"user","content":"Investigate shutdown hang in acp"}}`,
		`{"type":"message","message":{"role":"assistant","provider":"anthropic","model":"claude-sonnet-4","content":[{"type":"text","text":"Checking close path."}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(f1, []byte(body1), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2) Session with empty header title falling back to first user message.
	f2 := filepath.Join(sessDir, "2026-12-30T10-05-00-000Z_01a2c6af-0002-7000-8000-000000000002.jsonl")
	body2 := strings.Join([]string{
		`{"type":"title","v":1,"title":"","updatedAt":"2026-12-30T10:05:00.000Z","pad":"            "}`,
		`{"type":"session","version":3,"id":"01a2c6af-0002-7000-8000-000000000002","cwd":` + jsonQuote(projCwd) + `}`,
		`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"Add unit tests for scanner"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(f2, []byte(body2), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3) Session with session_info name overriding user message preview when header title is empty.
	f3 := filepath.Join(sessDir, "2026-12-30T10-10-00-000Z_01a2c6af-0003-7000-8000-000000000003.jsonl")
	body3 := strings.Join([]string{
		`{"type":"title","v":1,"title":"","updatedAt":"2026-12-30T10:10:00.000Z"}`,
		`{"type":"session","version":3,"id":"01a2c6af-0003-7000-8000-000000000003","cwd":` + jsonQuote(projCwd) + `}`,
		`{"type":"message","message":{"role":"user","content":"initial prompt"}}`,
		`{"type":"session_info","name":"Renamed via session_info"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(f3, []byte(body3), 0o644); err != nil {
		t.Fatal(err)
	}

	// 4) Empty session (title="", 0 messages) must be ignored.
	fEmpty := filepath.Join(sessDir, "2026-12-30T10-15-00-000Z_empty.jsonl")
	bodyEmpty := strings.Join([]string{
		`{"type":"title","v":1,"title":"","updatedAt":"2026-12-30T10:15:00.000Z"}`,
		`{"type":"session","version":3,"id":"01a2c6af-empty","cwd":` + jsonQuote(projCwd) + `}`,
		`{"type":"thinking_level_change","thinkingLevel":"high"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(fEmpty, []byte(bodyEmpty), 0o644); err != nil {
		t.Fatal(err)
	}

	got := hs.listWithHome("omp", "local", projCwd, home, 10)
	if len(got) != 3 {
		t.Fatalf("expected 3 omp sessions, got %d: %+v", len(got), got)
	}
	byID := map[string]SavedSession{}
	for _, s := range got {
		byID[s.SessionID] = s
	}

	s1 := byID["01a2c6af-0001-7000-8000-000000000001"]
	if s1.AgentID != "omp" || s1.Source != "omp" || s1.Title != "Fix ACP shutdown race" ||
		s1.Model != "anthropic/claude-sonnet-4" || s1.MessageCount != 2 || s1.Cwd != projCwd ||
		s1.ResumeToken() != s1.SessionID {
		t.Fatalf("unexpected s1: %+v", s1)
	}
	s2 := byID["01a2c6af-0002-7000-8000-000000000002"]
	if s2.Title != "Add unit tests for scanner" || s2.MessageCount != 1 {
		t.Fatalf("unexpected s2: %+v", s2)
	}
	s3 := byID["01a2c6af-0003-7000-8000-000000000003"]
	if s3.Title != "Renamed via session_info" || s3.MessageCount != 1 {
		t.Fatalf("unexpected s3: %+v", s3)
	}

	// Updating file size/mtime invalidates the per-file scan cache.
	updated := strings.Replace(body1, "Fix ACP shutdown race", "Updated omp header title here", 1)
	if err := os.WriteFile(f1, []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(f1, future, future)
	after := scanOmpSessions(sessDir, 10)
	var foundUpdated bool
	for _, s := range after {
		if s.SessionID == s1.SessionID && s.Title == "Updated omp header title here" {
			foundUpdated = true
		}
	}
	if !foundUpdated {
		t.Fatalf("expected cache invalidation for updated omp title, got %+v", after)
	}
}

func TestOmpSessionScannerBoundedReads(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "big.jsonl")
	var b strings.Builder
	b.WriteString(`{"type":"title","v":1,"title":"","updatedAt":"2026-12-30T10:00:00.000Z"}` + "\n")
	b.WriteString(`{"type":"session","version":3,"id":"omp-big-1","cwd":"E:/repo"}` + "\n")
	for i := 0; i < 150; i++ {
		b.WriteString(`{"type":"message","message":{"role":"user","content":"turn message payload padding padding padding padding"}}` + "\n")
	}
	b.WriteString(`{"type":"model_change","provider":"openai","modelId":"gpt-5.2"}` + "\n")
	b.WriteString(`{"type":"session_info","name":"Tail Title"}` + "\n")
	if err := os.WriteFile(fp, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	got := scanOmpSessions(dir, 10)
	if len(got) != 1 {
		t.Fatalf("expected 1 session, got %+v", got)
	}
	s := got[0]
	if s.SessionID != "omp-big-1" || s.Cwd != "E:/repo" || s.Title != "Tail Title" || s.Model != "openai/gpt-5.2" {
		t.Fatalf("unexpected bounded scan result: %+v", s)
	}
	if s.MessageCount > ompHeadLines {
		t.Fatalf("MessageCount = %d exceeded head read bound %d", s.MessageCount, ompHeadLines)
	}
}

func findOmpBinary() string {
	if p, err := exec.LookPath("omp"); err == nil {
		return p
	}
	if lad := os.Getenv("LOCALAPPDATA"); lad != "" {
		cand := filepath.Join(lad, "Tern", "omp", "bin", "omp.exe")
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, rel := range []string{
			filepath.Join(".omp", "bin", "omp.exe"),
			filepath.Join(".omp", "bin", "omp"),
		} {
			cand := filepath.Join(home, rel)
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return cand
			}
		}
	}
	return ""
}

func TestOmpACPLiveSmoke(t *testing.T) {
	bin := findOmpBinary()
	if bin == "" {
		t.Skip("omp binary not installed; skipping live ACP smoke test")
	}
	preset, ok := agentcli.FindPreset("omp")
	if !ok {
		t.Fatal("missing omp preset in agentcli catalog")
	}
	if preset.StructuredMode != "acp" {
		t.Fatalf("omp StructuredMode = %q, want acp", preset.StructuredMode)
	}

	cwd := t.TempDir()
	sessDir := t.TempDir()
	// Direct omp's session file into a temp dir so the test never pollutes ~/.omp/agent/sessions.
	preset.StructuredArgs = append(append([]string(nil), preset.StructuredArgs...), "--session-dir", sessDir)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	sess, err := NewSession(ctx, SessionOpts{
		Agent:      preset,
		BinaryPath: bin,
		Cwd:        cwd,
	})
	if err != nil {
		t.Fatalf("NewSession(omp acp): %v", err)
	}
	defer sess.Close()

	snap := waitSnap(t, sess, func(s Snapshot) bool {
		return s.SessionID != "" && s.State == StateIdle
	}, "omp ACP session ready")
	if snap.AgentID != "omp" {
		t.Fatalf("snap.AgentID = %q, want omp", snap.AgentID)
	}
	if snap.Protocol != "ACP" {
		t.Fatalf("snap.Protocol = %q, want ACP", snap.Protocol)
	}
	if !snap.Capabilities.MultimodalImage {
		t.Fatalf("expected omp ACP MultimodalImage capability true, got %+v", snap.Capabilities)
	}
	if len(snap.AvailableModes) == 0 {
		t.Fatalf("expected omp ACP AvailableModes populated, got %+v", snap.AvailableModes)
	}
}
