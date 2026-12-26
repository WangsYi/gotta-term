package daemon

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"gotta/internal/agentproto"
)

type fakeAgentDriver struct {
	mu      sync.Mutex
	emit    func(agentproto.Event)
	prompts []string
	closed  bool
}

func (f *fakeAgentDriver) Name() string { return "fake-rpc" }
func (f *fakeAgentDriver) Start(_ context.Context, _ agentproto.Transport, _ agentproto.SessionOpts, emit func(agentproto.Event)) error {
	f.mu.Lock()
	f.emit = emit
	f.mu.Unlock()
	emit(agentproto.Event{Kind: "state", State: agentproto.StateIdle})
	return nil
}
func (f *fakeAgentDriver) SendPrompt(_ context.Context, text string) error {
	f.mu.Lock()
	f.prompts = append(f.prompts, text)
	emit := f.emit
	f.mu.Unlock()
	go func() {
		emit(agentproto.Event{Kind: "state", State: agentproto.StateWorking})
		emit(agentproto.Event{Kind: "text_delta", Text: "echo:" + text})
		emit(agentproto.Event{Kind: "turn_done"})
	}()
	return nil
}
func (f *fakeAgentDriver) RespondApproval(context.Context, string, string, bool) error { return nil }
func (f *fakeAgentDriver) Cancel(context.Context) error                                { return nil }
func (f *fakeAgentDriver) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

func TestDaemonAgentPersistDetachReattachAndKill(t *testing.T) {
	mode := "fake-daemon-test"
	agentproto.RegisterProtocol(agentproto.ProtocolSpec{
		ID:        mode,
		NewDriver: func() agentproto.Driver { return &fakeAgentDriver{} },
	})

	dir := t.TempDir()
	srv, err := NewServer(Options{StateDir: dir, Host: "local", Version: "0.2.0-test"})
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

	created, err := cli.CreateAgent(ctx, CreateAgentRequest{
		Label:   "my-pi",
		AgentID: "pi",
		Cwd:     t.TempDir(),
	})
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	info, err := cli.ServerInfo(ctx)
	if err != nil {
		t.Fatalf("ServerInfo: %v", err)
	}
	if info.AgentSessions != 1 {
		t.Fatalf("ServerInfo.AgentSessions = %d, want 1", info.AgentSessions)
	}

	// Client 1 attaches, sends a prompt, waits for reply, then detaches.
	sess1, _, err := cli.AttachAgent(ctx, created.Info.ID)
	if err != nil {
		t.Fatalf("AttachAgent 1: %v", err)
	}
	if !sess1.IsDaemonBacked() {
		t.Fatal("expected sess1.IsDaemonBacked() == true")
	}
	if err := sess1.SendPrompt(ctx, "hello"); err != nil {
		t.Fatalf("SendPrompt 1: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := sess1.Snapshot()
		found := false
		for _, e := range snap.Entries {
			if e.Kind == agentproto.EntryAssistant && strings.Contains(e.Text, "echo:hello") {
				found = true
				break
			}
		}
		if found {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	// Detach client 1.
	sess1.Close()

	// Wait for unsubscribe on server.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		list, lerr := cli.ListAgents(ctx)
		if lerr == nil && len(list) == 1 && list[0].AttachedCount == 0 && list[0].Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	list, err := cli.ListAgents(ctx)
	if err != nil || len(list) != 1 || list[0].AttachedCount != 0 || !list[0].Running {
		t.Fatalf("after detach, ListAgents = %+v (err=%v), want 1 running detached agent", list, err)
	}

	// Client 2 reattaches and sees full prior conversation, then sends follow-up.
	sess2, _, err := cli.AttachAgent(ctx, created.Info.ID)
	if err != nil {
		t.Fatalf("AttachAgent 2: %v", err)
	}
	defer sess2.Close()

	snap2 := sess2.Snapshot()
	sawHello := false
	for _, e := range snap2.Entries {
		if e.Kind == agentproto.EntryAssistant && strings.Contains(e.Text, "echo:hello") {
			sawHello = true
			break
		}
	}
	if !sawHello {
		t.Fatalf("reattached session missing echo:hello: %+v", snap2.Entries)
	}
	if err := sess2.SendPrompt(ctx, "world"); err != nil {
		t.Fatalf("SendPrompt 2: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	sawWorld := false
	for time.Now().Before(deadline) {
		for _, e := range sess2.Snapshot().Entries {
			if e.Kind == agentproto.EntryAssistant && strings.Contains(e.Text, "echo:world") {
				sawWorld = true
				break
			}
		}
		if sawWorld {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !sawWorld {
		t.Fatalf("reattached session missing echo:world: %+v", sess2.Snapshot().Entries)
	}

	// Rename works and persists.
	if _, err := cli.RenameAgent(ctx, created.Info.ID, "renamed-pi"); err != nil {
		t.Fatalf("RenameAgent: %v", err)
	}
	list, err = cli.ListAgents(ctx)
	if err != nil || len(list) != 1 || list[0].Label != "renamed-pi" {
		t.Fatalf("after RenameAgent, ListAgents = %+v (err=%v)", list, err)
	}

	// Explicit kill removes it from daemon.
	if err := cli.KillAgent(ctx, created.Info.ID); err != nil {
		t.Fatalf("KillAgent: %v", err)
	}
	info, err = cli.ServerInfo(ctx)
	if err != nil || info.AgentSessions != 0 {
		t.Fatalf("after KillAgent, ServerInfo = %+v (err=%v), want AgentSessions=0", info, err)
	}
}

func TestDaemonSetNewAgentSessionFactoryHook(t *testing.T) {
	// Sanity check helper exists for workspace tests.
	srv, err := NewServer(Options{StateDir: t.TempDir(), Host: "local", Version: "0.2.0-test"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if srv.serverInfo().AgentSessions != 0 {
		t.Fatal("expected 0 initial agent sessions")
	}
}

func TestDaemonShutdownMarksAttachedAgentExited(t *testing.T) {
	mode := "fake-daemon-shutdown-test"
	agentproto.RegisterProtocol(agentproto.ProtocolSpec{
		ID:        mode,
		NewDriver: func() agentproto.Driver { return &fakeAgentDriver{} },
	})

	dir := t.TempDir()
	srv, err := NewServer(Options{StateDir: dir, Host: "dgx-head", Version: "0.2.25"})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.SetAgentSessionFactory(func(ctx context.Context, opts agentproto.SessionOpts) (*agentproto.Session, error) {
		opts.Agent.StructuredMode = mode
		pp := agentproto.NewPipePair()
		return agentproto.NewSessionWithTransport(ctx, pp.Client, opts)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, srv.Addr(), srv.Token())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer cli.Close()

	created, err := cli.CreateAgent(ctx, CreateAgentRequest{
		Label:   "Pi",
		AgentID: "pi",
		Cwd:     t.TempDir(),
	})
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	sess, _, err := cli.AttachAgent(ctx, created.Info.ID)
	if err != nil {
		t.Fatalf("AttachAgent: %v", err)
	}
	defer sess.Close()

	// Shutting down the daemon (as RestartRemoteDaemon does during upgrade)
	// must broadcast exit to attached proxy sessions so they transition cleanly.
	_ = srv.Close()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if sess.Meta().State == agentproto.StateExited {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := sess.Meta().State; got != agentproto.StateExited {
		t.Fatalf("state after daemon shutdown = %s, want exited", got)
	}
	err = sess.SendPrompt(ctx, "继续")
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "session closed") {
		t.Fatalf("SendPrompt after daemon shutdown = %v, want session closed error", err)
	}
}
