package daemon

import (
	"bufio"
	"encoding/json"
	"net"
	"testing"
	"time"

	"gotta/internal/agentproto"
)

func TestHandleAgentAttachCoalescesStreamingSnapshotsAndFlushesUrgent(t *testing.T) {
	srv := &Server{
		host:  "local",
		epoch: 1,
	}
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "codex",
		State:   agentproto.StateWorking,
		Title:   "stream-test",
	})
	da := newDaemonAgent(srv, "ag-1", "ag-1", "codex", "local", sess)
	srv.agents = map[string]*daemonAgent{"ag-1": da}

	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		da.srv.handleAgentAttach(sConn, bufio.NewReader(sConn), handshakeReq{AgentID: "ag-1"})
	}()

	br := bufio.NewReader(cConn)
	// Handshake OK line.
	if _, err := br.ReadBytes('\n'); err != nil {
		t.Fatalf("read handshake: %v", err)
	}
	// Initial snapshot frame.
	ft, _, err := readFrame(br)
	if err != nil || ft != frameSnapshot {
		t.Fatalf("initial frame: type=%d err=%v", ft, err)
	}

	// Burst 20 StateWorking snapshots synchronously within <5ms.
	for i := 1; i <= 20; i++ {
		da.broadcastSnapshot(agentproto.Snapshot{
			AgentID: "codex",
			State:   agentproto.StateWorking,
			Entries: []agentproto.Entry{{ID: "a-1", Kind: agentproto.EntryAssistant, Text: string(rune('a' + i%20))}},
		})
	}
	// Should receive coalesced trailing snapshot after ~100ms, NOT 20 separate frames.
	_ = cConn.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
	ft, payload, err := readFrame(br)
	if err != nil || ft != frameSnapshot {
		t.Fatalf("expected coalesced working frame: type=%d err=%v", ft, err)
	}
	var got agentproto.Snapshot
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatalf("unmarshal coalesced: %v", err)
	}
	if len(got.Entries) != 1 || got.Entries[0].Text != string(rune('a'+20%20)) {
		t.Fatalf("expected latest snapshot text %q, got %+v", string(rune('a'+20%20)), got.Entries)
	}

	// Urgent StateDone transition must flush immediately (even right after last send).
	start := time.Now()
	da.broadcastSnapshot(agentproto.Snapshot{
		AgentID: "codex",
		State:   agentproto.StateDone,
		Entries: []agentproto.Entry{{ID: "a-1", Kind: agentproto.EntryAssistant, Text: "final"}},
	})
	_ = cConn.SetReadDeadline(time.Now().Add(60 * time.Millisecond))
	ft, payload, err = readFrame(br)
	if err != nil || ft != frameSnapshot {
		t.Fatalf("expected urgent StateDone flushed immediately (elapsed=%v): err=%v", time.Since(start), err)
	}
	got = agentproto.Snapshot{}
	_ = json.Unmarshal(payload, &got)
	if got.State != agentproto.StateDone {
		t.Fatalf("expected StateDone, got %s", got.State)
	}

	_ = cConn.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handleAgentAttach did not exit after client close")
	}
}
