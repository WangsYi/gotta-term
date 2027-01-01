package daemon

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"gotta/internal/agentproto"
)

type questionFakeDriver struct {
	mu        sync.Mutex
	gotID     string
	gotAns    map[string][]string
	gotSubmit bool
	emit      func(agentproto.Event)
}

func (f *questionFakeDriver) Name() string { return "question-fake" }
func (f *questionFakeDriver) Start(_ context.Context, _ agentproto.Transport, _ agentproto.SessionOpts, emit func(agentproto.Event)) error {
	f.mu.Lock()
	f.emit = emit
	f.mu.Unlock()
	emit(agentproto.Event{Kind: "state", State: agentproto.StateIdle})
	emit(agentproto.Event{
		Kind:       "approval_request",
		ApprovalID: "q-rpc-1",
		ToolName:   "requestUserInput",
		Text:       "Choose mode",
		Questions: []agentproto.UserQuestion{
			{
				ID:       "q1",
				Header:   "Mode",
				Question: "Which mode?",
				Options: []agentproto.QuestionOption{
					{ID: "Fast", Label: "Fast"},
					{ID: "Safe", Label: "Safe"},
				},
			},
		},
	})
	return nil
}
func (f *questionFakeDriver) SendPrompt(context.Context, string) error                    { return nil }
func (f *questionFakeDriver) RespondApproval(context.Context, string, string, bool) error { return nil }
func (f *questionFakeDriver) RespondQuestions(_ context.Context, approvalID string, answers map[string][]string, submitted bool) error {
	f.mu.Lock()
	f.gotID = approvalID
	f.gotAns = answers
	f.gotSubmit = submitted
	f.mu.Unlock()
	return nil
}
func (f *questionFakeDriver) Cancel(context.Context) error { return nil }
func (f *questionFakeDriver) Close() error                 { return nil }

func TestDaemonRespondQuestionsActionRoundTrip(t *testing.T) {
	drv := &questionFakeDriver{}
	proto := "fake-daemon-questions"
	agentproto.RegisterProtocol(agentproto.ProtocolSpec{
		ID:        proto,
		NewDriver: func() agentproto.Driver { return drv },
	})

	srv, err := NewServer(Options{StateDir: t.TempDir(), Host: "q-host", Version: "0.2.0-test"})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	srv.SetAgentSessionFactory(func(ctx context.Context, opts agentproto.SessionOpts) (*agentproto.Session, error) {
		opts.Agent.StructuredMode = proto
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
		Label:   "q-codex",
		AgentID: "codex",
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

	wantAns := map[string][]string{"q1": {"Safe"}}
	if err := sess.RespondQuestions("q-rpc-1", wantAns, "Safe", true); err != nil {
		t.Fatalf("RespondQuestions proxy round-trip: %v", err)
	}

	drv.mu.Lock()
	defer drv.mu.Unlock()
	if drv.gotID != "q-rpc-1" || !drv.gotSubmit || !reflect.DeepEqual(drv.gotAns, wantAns) {
		t.Fatalf("unexpected driver payload: id=%q submitted=%v ans=%+v", drv.gotID, drv.gotSubmit, drv.gotAns)
	}
}
