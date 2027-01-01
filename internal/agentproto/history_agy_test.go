package agentproto

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAgyHistoryScannerDiscoversSessionsAndFiltersWorkers(t *testing.T) {
	home := t.TempDir()
	cliRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	altRoot := filepath.Join(home, ".gemini", "antigravity")

	writeFile := func(path, content string, mtime time.Time) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if !mtime.IsZero() {
			if err := os.Chtimes(path, mtime, mtime); err != nil {
				t.Fatal(err)
			}
		}
	}

	now := time.Now().Truncate(time.Second)

	// 1. Top-level session with annotation title (takes priority), history cwd, and model.
	const idAnn = "conv-ann-1"
	writeFile(
		filepath.Join(cliRoot, "annotations", idAnn+".pbtxt"),
		`title: "Design \"xmovie\" hub"`+"\n",
		now,
	)
	writeFile(
		filepath.Join(cliRoot, "brain", idAnn, ".system_generated", "logs", "transcript.jsonl"),
		strings.Join([]string{
			`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-30T09:00:00Z","content":"<USER_REQUEST>\nFallback prompt title\n</USER_REQUEST>\n<ADDITIONAL_METADATA>ignored</ADDITIONAL_METADATA>"}`,
			`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-30T09:01:00Z","model":"gemini-4-neon-high","content":"Working on it."}`,
		}, "\n")+"\n",
		now.Add(-2*time.Minute),
	)

	// 2. Top-level session without annotation -> title comes from cleaned USER_INPUT.
	const idPrompt = "conv-prompt-2"
	writeFile(
		filepath.Join(cliRoot, "brain", idPrompt, ".system_generated", "logs", "transcript.jsonl"),
		strings.Join([]string{
			`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-30T09:05:00Z","content":"<USER_REQUEST>\nRefactor payment retry logic\n</USER_REQUEST>\n<ADDITIONAL_METADATA>meta</ADDITIONAL_METADATA>"}`,
			`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-30T09:06:00Z","model":"gemini-4-hydrogen","content":"Done."}`,
		}, "\n")+"\n",
		now.Add(-1*time.Minute),
	)

	// 3. Session in fallback .gemini/antigravity root with history-only title fallback.
	const idAlt = "conv-alt-3"
	writeFile(
		filepath.Join(altRoot, "brain", idAlt, ".system_generated", "logs", "transcript.jsonl"),
		strings.Join([]string{
			`{"step_index":0,"type":"SYSTEM_MESSAGE","created_at":"2026-12-30T08:00:00Z","content":"boot"}`,
			`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-30T08:01:00Z","model":"gemini-4-neon-low","content":"Ready."}`,
		}, "\n")+"\n",
		now.Add(-5*time.Minute),
	)
	writeFile(
		filepath.Join(altRoot, "history.jsonl"),
		fmt.Sprintf(`{"display":"/help","timestamp":%d,"workspace":"D:\\code\\alt","type":"slash_command","conversationId":"%s"}`+"\n", now.UnixMilli(), idAlt)+
			fmt.Sprintf(`{"display":"Alt root session","timestamp":%d,"workspace":"D:\\code\\alt","conversationId":"%s"}`+"\n", now.Add(-30*time.Second).UnixMilli(), idAlt),
		now,
	)

	// 4. Internal swarm worker session (SYSTEM_MESSAGE only, no annotation, no history) -> MUST be skipped.
	const idWorker = "worker-skip-4"
	writeFile(
		filepath.Join(cliRoot, "brain", idWorker, ".system_generated", "logs", "transcript.jsonl"),
		strings.Join([]string{
			`{"step_index":0,"type":"SYSTEM_MESSAGE","created_at":"2026-12-30T09:10:00Z","content":"You are a worker"}`,
			`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-30T09:11:00Z","model":"gemini-4-neon-high","content":"Report"}`,
		}, "\n")+"\n",
		now,
	)

	histTS := now.Add(5 * time.Second).UnixMilli()
	writeFile(
		filepath.Join(cliRoot, "history.jsonl"),
		fmt.Sprintf(`{"display":"/model","timestamp":%d,"workspace":"E:\\work\\warp-go","type":"slash_command"}`+"\n", histTS)+
			fmt.Sprintf(`{"display":"Ignored slash cmd","timestamp":%d,"workspace":"E:\\work\\warp-go","type":"slash_command","conversationId":"%s"}`+"\n", histTS, idAnn)+
			fmt.Sprintf(`{"display":"History prompt","timestamp":%d,"workspace":"E:\\work\\warp-go","conversationId":"%s"}`+"\n", histTS, idAnn),
		now,
	)

	// Run through the registered scanner registry (verifies init() registration).
	got := runSessionScanners("agy", home)
	byID := map[string]SavedSession{}
	for _, s := range got {
		byID[s.SessionID] = s
	}

	if _, leaked := byID[idWorker]; leaked {
		t.Fatalf("expected internal worker %q to be filtered out, got %+v", idWorker, byID[idWorker])
	}
	if len(byID) != 3 {
		t.Fatalf("expected 3 agy sessions, got %d: %+v", len(byID), got)
	}

	s1, ok := byID[idAnn]
	if !ok {
		t.Fatalf("missing %s", idAnn)
	}
	if s1.AgentID != "agy" || s1.Source != "agy" {
		t.Fatalf("unexpected agent/source: %+v", s1)
	}
	if s1.Title != `Design "xmovie" hub` {
		t.Fatalf("s1.Title = %q, want annotation title", s1.Title)
	}
	if s1.Cwd != `E:\work\warp-go` {
		t.Fatalf("s1.Cwd = %q, want E:\\work\\warp-go", s1.Cwd)
	}
	if s1.Model != "gemini-4-neon-high" {
		t.Fatalf("s1.Model = %q", s1.Model)
	}
	if s1.MessageCount != 2 {
		t.Fatalf("s1.MessageCount = %d, want 2", s1.MessageCount)
	}
	if !s1.UpdatedAt.Equal(time.UnixMilli(histTS)) {
		t.Fatalf("s1.UpdatedAt = %v, want %v", s1.UpdatedAt, time.UnixMilli(histTS))
	}

	s2 := byID[idPrompt]
	if s2.Title != "Refactor payment retry logic" || s2.Model != "gemini-4-hydrogen" {
		t.Fatalf("unexpected s2: %+v", s2)
	}

	s3 := byID[idAlt]
	if s3.Title != "Alt root session" || s3.Cwd != `D:\code\alt` || s3.Model != "gemini-4-neon-low" {
		t.Fatalf("unexpected s3: %+v", s3)
	}

	// Verify HistoryStore integration with home.
	store := &HistoryStore{}
	listed := store.listWithHome("agy", "local", `E:\work\warp-go`, home, 10)
	if len(listed) == 0 || listed[0].SessionID != idAnn {
		t.Fatalf("expected %s prioritized for matching cwd, got %+v", idAnn, listed)
	}
}

func TestAgyHistoryScannerHandlesEmptyAndBoundedFiles(t *testing.T) {
	emptyHome := t.TempDir()
	if got := scanAgySessions(emptyHome, 10); len(got) != 0 {
		t.Fatalf("expected empty scan, got %+v", got)
	}

	home := t.TempDir()
	cliRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	const cid = "conv-large-1"
	trPath := filepath.Join(cliRoot, "brain", cid, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(trPath), 0o755); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString(`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-30T10:00:00Z","content":"<USER_REQUEST>\nHuge log session\n</USER_REQUEST>"}` + "\n")
	for i := 1; i <= 200; i++ {
		fmt.Fprintf(&b, `{"step_index":%d,"type":"PLANNER_RESPONSE","created_at":"2026-12-30T10:01:00Z","model":"gemini-4-neon-high","content":"%s"}`+"\n", i, strings.Repeat("x", 256))
	}
	if err := os.WriteFile(trPath, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	// Oversized annotation file (> agyAnnMaxBytes) should not crash or hang.
	annPath := filepath.Join(cliRoot, "annotations", cid+".pbtxt")
	if err := os.MkdirAll(filepath.Dir(annPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(annPath, []byte(`title: "`+strings.Repeat("a", agyAnnMaxBytes+500)+`"`), 0o600); err != nil {
		t.Fatal(err)
	}

	got := scanAgySessions(home, 10)
	if len(got) != 1 || got[0].SessionID != cid {
		t.Fatalf("expected 1 session %s, got %+v", cid, got)
	}
	if got[0].Title != "Huge log session" {
		t.Fatalf("expected fallback USER_INPUT title when annotation truncated, got %q", got[0].Title)
	}
	if got[0].MessageCount != agyScanHeadLines {
		t.Fatalf("expected bounded MessageCount=%d, got %d", agyScanHeadLines, got[0].MessageCount)
	}
}
