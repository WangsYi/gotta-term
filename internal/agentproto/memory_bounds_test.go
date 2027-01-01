package agentproto

import (
	"fmt"
	"strings"
	"testing"
)

func TestCapToolDetailAndTrimEntriesReindexesTools(t *testing.T) {
	huge := strings.Repeat("a", maxToolDetailBytes*2)
	capped := capToolDetail(huge)
	if len(capped) >= len(huge) || !strings.Contains(capped, "truncated") {
		t.Fatalf("expected huge ToolDetail truncated, len=%d", len(capped))
	}

	// UTF-8 multibyte safety.
	hugeCJK := strings.Repeat("中", (maxToolDetailBytes/3)+5000)
	cappedCJK := capToolDetail(hugeCJK)
	if !strings.Contains(cappedCJK, "truncated") {
		t.Fatalf("expected huge CJK ToolDetail truncated")
	}

	// Test trimming drops oldest entries while shifting toolIdx and keeping unresolved PendingApproval.
	s := NewDemoSession(Snapshot{AgentID: "codex", State: StateWorking})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.toolIdx = map[string]int{}
	s.widgetIdx = map[string]int{}
	s.activityIdx = map[string]int{}
	total := maxSessionEntries + 80
	s.snap.Entries = nil
	for i := 0; i < total; i++ {
		s.upsertToolLocked(Event{
			Kind:       "tool_start",
			ToolID:     fmt.Sprintf("t-%d", i),
			ToolName:   "Bash",
			ToolStatus: "completed",
			ToolDetail: huge,
		})
	}
	// Verify ToolDetail was capped on insert.
	if len(s.snap.Entries[0].ToolDetail) >= len(huge) {
		t.Fatalf("expected upsertToolLocked to cap ToolDetail")
	}
	s.trimEntriesLocked()
	if len(s.snap.Entries) != maxSessionEntries {
		t.Fatalf("after trim len=%d, want %d", len(s.snap.Entries), maxSessionEntries)
	}
	// Dropped tool must be evicted from toolIdx.
	if _, ok := s.toolIdx["t-0"]; ok {
		t.Fatalf("expected dropped tool t-0 removed from toolIdx")
	}
	// Last tool must point to the last slot after shifting.
	lastID := fmt.Sprintf("t-%d", total-1)
	if idx, ok := s.toolIdx[lastID]; !ok || idx != maxSessionEntries-1 {
		t.Fatalf("toolIdx[%s] = (%d,%v), want (%d,true)", lastID, idx, ok, maxSessionEntries-1)
	}

	// Unresolved PendingApproval near head must not be dropped.
	s.snap.Entries = nil
	s.toolIdx = map[string]int{}
	pending := Entry{
		ID:         "app-keep",
		Kind:       EntryApproval,
		ApprovalID: "keep-me",
		ToolName:   "Bash",
	}
	s.snap.Entries = append(s.snap.Entries, pending)
	cp := pending
	s.snap.PendingApproval = &cp
	for i := 0; i < maxSessionEntries+80; i++ {
		s.snap.Entries = append(s.snap.Entries, Entry{ID: fmt.Sprintf("e-%d", i), Kind: EntryAssistant, Text: "ok"})
	}
	s.trimEntriesLocked()
	if s.snap.Entries[0].ApprovalID != "keep-me" {
		t.Fatalf("expected unresolved PendingApproval preserved, got first entry %+v", s.snap.Entries[0])
	}
}

func TestProxySessionSanitizesRemoteSnapshot(t *testing.T) {
	huge := strings.Repeat("x", maxToolDetailBytes*2)
	makeSnap := func(total int) Snapshot {
		entries := make([]Entry, 0, total)
		for i := 0; i < total; i++ {
			entries = append(entries, Entry{
				ID:         fmt.Sprintf("r-%d", i),
				Kind:       EntryToolCall,
				ToolDetail: huge,
				DiffText:   huge,
				Images: []ImageBlock{
					{Path: "/tmp/a.png", DataBase64: "AAAA"},
					{DataBase64: "KEEP"},
				},
			})
		}
		return Snapshot{
			AgentID: "codex",
			State:   StateIdle,
			Entries: entries,
			PendingApproval: &Entry{
				ApprovalID: "pa-1",
				ToolDetail: huge,
				DiffText:   huge,
			},
		}
	}

	ps := NewProxySession(makeSnap(maxSessionEntries+50), nil)
	got := ps.Snapshot()
	if len(got.Entries) != maxSessionEntries {
		t.Fatalf("NewProxySession len=%d, want %d", len(got.Entries), maxSessionEntries)
	}
	if len(got.Entries[0].ToolDetail) >= len(huge) || len(got.Entries[0].DiffText) >= len(huge) {
		t.Fatalf("expected ToolDetail and DiffText truncated in NewProxySession")
	}
	if got.Entries[0].Images[0].DataBase64 != "" {
		t.Fatalf("expected redundant DataBase64 cleared when Path is present")
	}
	if got.Entries[0].Images[1].DataBase64 != "KEEP" {
		t.Fatalf("expected inline-only DataBase64 preserved when Path/URL absent")
	}
	if len(got.PendingApproval.ToolDetail) >= len(huge) || len(got.PendingApproval.DiffText) >= len(huge) {
		t.Fatalf("expected PendingApproval strings truncated in NewProxySession")
	}

	ps.ApplyRemoteSnapshot(makeSnap(maxSessionEntries + 80))
	got2 := ps.Snapshot()
	if len(got2.Entries) != maxSessionEntries {
		t.Fatalf("ApplyRemoteSnapshot len=%d, want %d", len(got2.Entries), maxSessionEntries)
	}
	if got2.Entries[len(got2.Entries)-1].ID != fmt.Sprintf("r-%d", maxSessionEntries+79) {
		t.Fatalf("expected newest entries retained after ApplyRemoteSnapshot trim, got last=%s", got2.Entries[len(got2.Entries)-1].ID)
	}
	if len(got2.Entries[0].DiffText) >= len(huge) || got2.Entries[0].Images[0].DataBase64 != "" {
		t.Fatalf("expected ApplyRemoteSnapshot entries sanitized")
	}
	if ps.EntryCount() != maxSessionEntries {
		t.Fatalf("EntryCount() = %d, want %d", ps.EntryCount(), maxSessionEntries)
	}
}
