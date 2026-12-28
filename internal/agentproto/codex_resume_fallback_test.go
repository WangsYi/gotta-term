package agentproto

import (
	"strings"
	"testing"
)

func TestResumeFallbackEventCarriesHandoffAndWarnsUser(t *testing.T) {
	s := NewDemoSession(Snapshot{
		AgentID:   "codex",
		AgentName: "Codex CLI",
		Entries: []Entry{
			{ID: "u-1", Kind: EntryUser, Text: "Remember the secret token ALPHA-42"},
			{ID: "a-1", Kind: EntryAssistant, Text: "Understood, I will remember ALPHA-42."},
		},
	})
	s.seq = 2

	s.applyEvent(Event{
		Kind: "resume_fallback",
		Text: "未能恢复原 Codex 会话 (old-tid): file not found — 已开启新会话，下一条消息将自动附带历史上下文摘要。",
	})

	if !strings.Contains(s.pendingHandoff, "ALPHA-42") {
		t.Fatalf("expected pendingHandoff to carry prior transcript, got: %q", s.pendingHandoff)
	}
	snap := s.Snapshot()
	if len(snap.Entries) != 3 || snap.Entries[2].Kind != EntrySystem || !strings.Contains(snap.Entries[2].Text, "old-tid") {
		t.Fatalf("expected visible EntrySystem warning appended, got: %+v", snap.Entries)
	}
}
