package agentproto

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gotta/internal/agentcli"
)

func TestExtraScannersRegisteredAndMissingDirsGraceful(t *testing.T) {
	emptyHome := t.TempDir()
	for _, agentID := range []string{"kimi", "opencode", "minimax", "gemini"} {
		sessions := runSessionScanners(agentID, emptyHome)
		if len(sessions) != 0 {
			t.Fatalf("expected 0 sessions for %s in empty home, got %+v", agentID, sessions)
		}
	}
}

func TestHistoryKimiScanner(t *testing.T) {
	home := t.TempDir()
	s1Dir := filepath.Join(home, ".kimi-code", "sessions", "wm_1", "session_1")
	s2Dir := filepath.Join(home, ".kimi-code", "sessions", "wm_1", "session_2")
	s3Dir := filepath.Join(home, ".kimi-code", "sessions", "wm_2", "session_3")
	for _, d := range []string{s1Dir, s2Dir, s3Dir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	idx := strings.Join([]string{
		`{"sessionId":"session_1","sessionDir":"` + filepath.ToSlash(s1Dir) + `","workDir":"E:/repo/a"}`,
		`{"sessionId":"session_2","sessionDir":"` + filepath.ToSlash(s2Dir) + `","workDir":"E:/repo/b"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(home, ".kimi-code", "session_index.jsonl"), []byte(idx), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(s1Dir, "state.json"), []byte(`{"id":"session_1","cwd":"E:/repo/a","title":"Fix CRLF","updatedAt":1796107766357,"archived":false}`), 0o600)
	_ = os.WriteFile(filepath.Join(s2Dir, "state.json"), []byte(`{"id":"session_2","cwd":"E:/repo/b","title":"Archived","updatedAt":1796107766999,"archived":true}`), 0o600)
	_ = os.WriteFile(filepath.Join(s3Dir, "state.json"), []byte(`{"id":"session_3","cwd":"E:/repo/c","lastPrompt":"Walk fallback","updatedAt":1796200000000}`), 0o600)

	got := runSessionScanners("kimi", home)
	if len(got) != 2 {
		t.Fatalf("expected 2 non-archived kimi sessions, got %d: %+v", len(got), got)
	}
	if got[0].SessionID != "session_3" || got[0].Title != "Walk fallback" {
		t.Fatalf("got[0] = %+v", got[0])
	}
	if got[1].SessionID != "session_1" || got[1].Title != "Fix CRLF" || got[1].Cwd != "E:/repo/a" {
		t.Fatalf("got[1] = %+v", got[1])
	}
}

func TestHistoryOpencodeScannerAndDBParser(t *testing.T) {
	home := t.TempDir()
	jsonDir := filepath.Join(home, ".local", "share", "opencode", "storage", "session", "proj-1")
	if err := os.MkdirAll(jsonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(jsonDir, "ses_1.json"), []byte(`{
		"id":"ses_1",
		"directory":"D:/code/app",
		"title":"Refactor router",
		"model":{"providerID":"anthropic","id":"claude-sonnet-4"},
		"time":{"updated":1797838418290}
	}`), 0o600)

	got := runSessionScanners("opencode", home)
	if len(got) != 1 || got[0].SessionID != "ses_1" || got[0].Model != "anthropic/claude-sonnet-4" {
		t.Fatalf("unexpected opencode sessions: %+v", got)
	}

	dbRows := parseOpencodeDBRows([]map[string]any{
		{
			"id":                "ses_db_1",
			"directory":         "D:/code/minimerge",
			"title":             "UI redesign",
			"model":             `{"id":"k3.1-pro","providerID":"kimi-code-plan-cn"}`,
			"cost":              0.42,
			"tokens_input":      float64(1000),
			"tokens_output":     float64(250),
			"tokens_cache_read": float64(5000),
			"time_updated":      float64(1797838418290),
		},
	}, "/tmp/opencode.db")
	if len(dbRows) != 1 || dbRows[0].Model != "kimi-code-plan-cn/k3.1-pro" || dbRows[0].InputTokens != 1000 || dbRows[0].CostUSD != 0.42 {
		t.Fatalf("unexpected parsed opencode DB rows: %+v", dbRows)
	}
}

func TestHistoryMinimaxScannerAndDBParser(t *testing.T) {
	home := t.TempDir()
	sessDir := filepath.Join(home, ".minimax", "v2", "sessions")
	obsDir := filepath.Join(sessDir, "observability")
	if err := os.MkdirAll(obsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(sessDir, "mm-1.json"), []byte(`{
		"session_id":"mm-1",
		"workspace_dir":"E:/proj/mm",
		"title":"Add ACP tests",
		"updated_at_ms":1798472185923
	}`), 0o600)
	_ = os.WriteFile(filepath.Join(obsDir, "mcode-observability-1.jsonl"), []byte(`{"session_id":"noise","title":"should skip"}`+"\n"), 0o600)

	got := runSessionScanners("minimax", home)
	if len(got) != 1 || got[0].SessionID != "mm-1" || got[0].Title != "Add ACP tests" {
		t.Fatalf("unexpected minimax sessions: %+v", got)
	}

	dbRows := parseMinimaxDBRows([]map[string]any{
		{
			"session_id":        "mm-db-1",
			"parent_session_id": "mm-parent",
			"workspace_dir":     "E:/proj/a",
			"title":             "DB Session",
			"updated_at_ms":     float64(1798472185923),
		},
	}, "/tmp/runtime-state.sqlite")
	if len(dbRows) != 1 || dbRows[0].SessionID != "mm-db-1" || dbRows[0].ParentSessionID != "mm-parent" {
		t.Fatalf("unexpected parsed minimax DB rows: %+v", dbRows)
	}
}

func TestHistoryGeminiScannerAndLargeFile(t *testing.T) {
	home := t.TempDir()
	projDir := filepath.Join(home, ".gemini", "tmp", "abc123")
	chatsDir := filepath.Join(projDir, "chats")
	if err := os.MkdirAll(chatsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(projDir, ".project_root"), []byte("E:/work/gemini-proj\n"), 0o600)
	_ = os.WriteFile(filepath.Join(chatsDir, "session-2026-12-30.json"), []byte(`{
		"sessionId":"gem-1",
		"lastUpdated":"2026-12-30T10:11:12Z",
		"messages":[
			{"type":"user","content":[{"text":"Explain goroutines"}]},
			{"type":"gemini","model":"gemini-2.5-pro","content":[{"text":"Sure"}]}
		]
	}`), 0o600)
	_ = os.WriteFile(filepath.Join(chatsDir, "session-jsonl.jsonl"), []byte(
		`{"sessionId":"gem-2","type":"user","content":"Check tests"}`+"\n"+
			`{"sessionId":"gem-2","type":"gemini","model":"gemini-2.5-flash","content":"Done"}`+"\n",
	), 0o600)

	// Large JSON file > extraScanMaxGeminiB uses bounded streaming decoder.
	bigPath := filepath.Join(chatsDir, "session-big.json")
	bigJSON := `{"sessionId":"gem-big","summary":"Big summary","lastUpdated":"2026-12-30T11:00:00Z","messages":[{"type":"user","content":"` +
		strings.Repeat("a", extraScanMaxGeminiB+1024) + `"}]}`
	_ = os.WriteFile(bigPath, []byte(bigJSON), 0o600)

	got := runSessionScanners("gemini", home)
	if len(got) != 3 {
		t.Fatalf("expected 3 gemini sessions, got %d: %+v", len(got), got)
	}
	byID := map[string]SavedSession{}
	for _, s := range got {
		byID[s.SessionID] = s
	}
	if byID["gem-1"].Title != "Explain goroutines" || byID["gem-1"].Model != "gemini-2.5-pro" || byID["gem-1"].Cwd != "E:/work/gemini-proj" {
		t.Fatalf("gem-1 = %+v", byID["gem-1"])
	}
	if byID["gem-2"].Title != "Check tests" || byID["gem-2"].Model != "gemini-2.5-flash" {
		t.Fatalf("gem-2 = %+v", byID["gem-2"])
	}
	if byID["gem-big"].Title != "Big summary" || byID["gem-big"].Cwd != "E:/work/gemini-proj" {
		t.Fatalf("gem-big = %+v", byID["gem-big"])
	}
}

func TestMiniMaxACPBuildArgvFlags(t *testing.T) {
	mm, ok := agentcli.FindPreset("minimax")
	if !ok {
		t.Fatal("minimax preset not found")
	}
	// Conflicting --ptc / --no-ptc deduplicates to last one; --mode is dropped on mcode acp; --profile preserved.
	mm.StructuredArgs = []string{"acp", "--ptc", "--mode", "lightweight", "--no-ptc", "--profile", "work"}
	argv := buildACPArgv(SessionOpts{Agent: mm, BinaryPath: "mcode"})
	want := []string{"mcode", "acp", "--no-ptc", "--profile", "work"}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("buildACPArgv(minimax) = %v, want %v", argv, want)
	}

	// Non-minimax ACP agent keeps --mode flag intact.
	other := agentcli.Preset{
		ID:             "custom-acp",
		StructuredMode: "acp",
		StructuredArgs: []string{"--mode", "acp"},
		StructuredFlags: agentcli.CLIFlags{
			ModeFlag: "--mode",
		},
	}
	argvOther := buildACPArgv(SessionOpts{Agent: other, BinaryPath: "omp"})
	wantOther := []string{"omp", "--mode", "acp"}
	if !reflect.DeepEqual(argvOther, wantOther) {
		t.Fatalf("buildACPArgv(other) = %v, want %v", argvOther, wantOther)
	}
}

func TestHistoryGeminiLargeSessionReadsFieldsAfterMessages(t *testing.T) {
	home := t.TempDir()
	chatsDir := filepath.Join(home, ".gemini", "tmp", "proj", "chats")
	if err := os.MkdirAll(chatsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var msgs strings.Builder
	msgs.WriteString(`[`)
	for i := 0; i < 25; i++ {
		if i > 0 {
			msgs.WriteByte(',')
		}
		if i == 0 {
			msgs.WriteString(`{"type":"user","content":"first user msg"}`)
		} else if i == 1 {
			msgs.WriteString(`{"type":"gemini","model":"gemini-2.5-pro","content":"reply"}`)
		} else {
			msgs.WriteString(`{"type":"user","content":"follow up"}`)
		}
	}
	msgs.WriteString(`]`)

	path := filepath.Join(chatsDir, "session-after-msgs.json")
	content := `{"sessionId":"gem-after","messages":` + msgs.String() +
		`,"summary":"Trailing summary","lastUpdated":"2026-12-30T12:34:56Z","cwd":"E:/work/trailing-cwd","padding":"` +
		strings.Repeat("x", extraScanMaxGeminiB+1024) + `"}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	got := runSessionScanners("gemini", home)
	if len(got) != 1 {
		t.Fatalf("expected 1 gemini session, got %d: %+v", len(got), got)
	}
	s := got[0]
	if s.SessionID != "gem-after" {
		t.Fatalf("SessionID = %q, want gem-after", s.SessionID)
	}
	if s.Title != "Trailing summary" {
		t.Fatalf("Title = %q, want Trailing summary", s.Title)
	}
	if s.Cwd != "E:/work/trailing-cwd" {
		t.Fatalf("Cwd = %q, want E:/work/trailing-cwd", s.Cwd)
	}
	if s.Model != "gemini-2.5-pro" {
		t.Fatalf("Model = %q, want gemini-2.5-pro", s.Model)
	}
	if s.MessageCount != 20 {
		t.Fatalf("MessageCount = %d, want 20", s.MessageCount)
	}
	wantTime := "2026-12-30T12:34:56Z"
	if s.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z") != wantTime {
		t.Fatalf("UpdatedAt = %s, want %s", s.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"), wantTime)
	}
}
