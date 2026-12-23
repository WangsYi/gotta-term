package daemon

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"gotta/internal/agentproto"
)

type fakeSideDriver struct {
	mu      sync.Mutex
	emit    func(agentproto.Event)
	forkSeq int
	closed  []string
	turns   []string
	subSent []string
}

func (f *fakeSideDriver) Name() string { return "fake-side-rpc" }
func (f *fakeSideDriver) Capabilities() agentproto.Capabilities {
	return agentproto.Capabilities{
		Models:          true,
		Subagents:       true,
		SubagentInspect: true,
		SubagentChat:    true,
		SideQuestion:    true,
		SideChat:        true,
	}
}
func (f *fakeSideDriver) Start(_ context.Context, _ agentproto.Transport, _ agentproto.SessionOpts, emit func(agentproto.Event)) error {
	f.mu.Lock()
	f.emit = emit
	f.mu.Unlock()
	emit(agentproto.Event{Kind: "state", State: agentproto.StateIdle})
	return nil
}
func (f *fakeSideDriver) SendPrompt(context.Context, string) error                       { return nil }
func (f *fakeSideDriver) RespondApproval(context.Context, string, string, bool) error    { return nil }
func (f *fakeSideDriver) Cancel(context.Context) error                                   { return nil }
func (f *fakeSideDriver) Close() error                                                   { return nil }
func (f *fakeSideDriver) OpenSideThread(context.Context) (string, error) {
	f.mu.Lock()
	f.forkSeq++
	id := fmt.Sprintf("side-t-%d", f.forkSeq)
	f.mu.Unlock()
	return id, nil
}
func (f *fakeSideDriver) SendSideTurn(_ context.Context, tid, text string, onDelta func(string)) (string, error) {
	f.mu.Lock()
	f.turns = append(f.turns, tid+":"+text)
	f.mu.Unlock()
	ans := fmt.Sprintf("side[%s]:%s", tid, text)
	if onDelta != nil {
		onDelta(ans)
	}
	return ans, nil
}
func (f *fakeSideDriver) CloseSideThread(_ context.Context, tid string) {
	f.mu.Lock()
	f.closed = append(f.closed, tid)
	f.mu.Unlock()
}
func (f *fakeSideDriver) ReadSubagentThread(_ context.Context, tid string) ([]agentproto.SideMessage, error) {
	return []agentproto.SideMessage{
		{ID: "srv-1", Role: "user", Text: "audit " + tid},
		{ID: "srv-2", Role: "assistant", Text: "looks good"},
	}, nil
}
func (f *fakeSideDriver) SendSubagentTurn(_ context.Context, tid, text string, onDelta func(string)) (string, error) {
	f.mu.Lock()
	f.subSent = append(f.subSent, tid+":"+text)
	f.mu.Unlock()
	ans := "sub:" + text
	if onDelta != nil {
		onDelta(ans)
	}
	return ans, nil
}

func TestDaemonAgentSideThreadsEndToEnd(t *testing.T) {
	mode := "fake-side-daemon-test"
	var lastDrv *fakeSideDriver
	var drvMu sync.Mutex
	agentproto.RegisterProtocol(agentproto.ProtocolSpec{
		ID: mode,
		Capabilities: agentproto.Capabilities{
			Models:          true,
			Subagents:       true,
			SubagentInspect: true,
			SubagentChat:    true,
			SideQuestion:    true,
			SideChat:        true,
		},
		NewDriver: func() agentproto.Driver {
			d := &fakeSideDriver{}
			drvMu.Lock()
			lastDrv = d
			drvMu.Unlock()
			return d
		},
	})

	srv, err := NewServer(Options{StateDir: t.TempDir(), Host: "local", Version: "0.2.7-test"})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()
	srv.newAgentSessionFn = func(ctx context.Context, opts agentproto.SessionOpts) (*agentproto.Session, error) {
		opts.Agent.StructuredMode = mode
		pp := agentproto.NewPipePair()
		return agentproto.NewSessionWithTransport(ctx, pp.Client, opts)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, srv.Addr(), srv.Token())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	created, err := cli.CreateAgent(ctx, CreateAgentRequest{Label: "codex-d", AgentID: "codex", Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	sess, _, err := cli.AttachAgent(ctx, created.Info.ID)
	if err != nil {
		t.Fatalf("AttachAgent: %v", err)
	}
	if !sess.IsDaemonBacked() {
		t.Fatal("expected daemon-backed proxy session")
	}

	// Open 2 persistent BTW threads through daemon proxy and send multi-turn messages.
	b1, err := sess.OpenBTWThread(ctx, "")
	if err != nil || !b1.CanSend || b1.ThreadID == "" {
		t.Fatalf("OpenBTWThread b1 failed: %+v err=%v", b1, err)
	}
	b2, err := sess.OpenBTWThread(ctx, "")
	if err != nil || !b2.CanSend || b2.ThreadID == b1.ThreadID {
		t.Fatalf("OpenBTWThread b2 failed: %+v err=%v", b2, err)
	}
	if err := sess.SendBTWMessage(ctx, b1.ID, "first"); err != nil {
		t.Fatalf("SendBTWMessage b1-1: %v", err)
	}
	if err := sess.SendBTWMessage(ctx, b1.ID, "second"); err != nil {
		t.Fatalf("SendBTWMessage b1-2: %v", err)
	}
	if err := sess.SendBTWMessage(ctx, b2.ID, "other"); err != nil {
		t.Fatalf("SendBTWMessage b2-1: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		g1, ok1 := sess.SideThread(b1.ID)
		g2, ok2 := sess.SideThread(b2.ID)
		if ok1 && ok2 && len(g1.Messages) == 4 && len(g2.Messages) == 2 &&
			g1.Messages[3].Text == "side["+b1.ThreadID+"]:second" &&
			g2.Messages[1].Text == "side["+b2.ThreadID+"]:other" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	g1, _ := sess.SideThread(b1.ID)
	if len(g1.Messages) != 4 || g1.Messages[3].Text != "side["+b1.ThreadID+"]:second" {
		t.Fatalf("expected daemon-synced multi-turn BTW messages, got %+v", g1.Messages)
	}

	// Subagent refresh + direct send over daemon proxy.
	drvMu.Lock()
	drv := lastDrv
	drvMu.Unlock()
	drv.emit(agentproto.Event{Kind: "activity_upsert", Activity: &agentproto.ActivityCard{
		ID: "act-s1", Kind: "subagent", Title: "Sub 1", Status: "done", ThreadIDs: []string{"sub-t-1"},
	}})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := sess.SideThread("sub:sub-t-1"); ok {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := sess.RefreshSubagentThread(ctx, "sub:sub-t-1"); err != nil {
		t.Fatalf("RefreshSubagentThread: %v", err)
	}
	if err := sess.SendSubagentMessage(ctx, "sub:sub-t-1", "ping-sub"); err != nil {
		t.Fatalf("SendSubagentMessage: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st, ok := sess.SideThread("sub:sub-t-1"); ok && len(st.Messages) >= 4 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	gs, _ := sess.SideThread("sub:sub-t-1")
	if len(gs.Messages) < 4 || gs.Messages[len(gs.Messages)-1].Text != "sub:ping-sub" {
		t.Fatalf("unexpected daemon subagent transcript: %+v", gs.Messages)
	}

	// Close b1 via daemon proxy; b2 must survive detach + reattach.
	sess.CloseSideThread(b1.ID)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		drv.mu.Lock()
		nClosed := len(drv.closed)
		drv.mu.Unlock()
		if nClosed == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	sess.Close()

	sess2, _, err := cli.AttachAgent(ctx, created.Info.ID)
	if err != nil {
		t.Fatalf("AttachAgent 2: %v", err)
	}
	defer sess2.Close()
	if _, ok := sess2.SideThread(b1.ID); ok {
		t.Fatalf("closed b1 reappeared after reattach")
	}
	if got2, ok := sess2.SideThread(b2.ID); !ok || len(got2.Messages) != 2 {
		t.Fatalf("expected b2 preserved across detach/reattach, got ok=%v %+v", ok, got2)
	}
}
