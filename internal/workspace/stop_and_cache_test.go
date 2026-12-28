package workspace

import (
	"context"
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
)

type errCancelProxy struct {
	err error
}

func (e errCancelProxy) Action(_ context.Context, _ agentproto.ProxyActionRequest) (*agentproto.ProxyActionResult, error) {
	return nil, e.err
}

func (e errCancelProxy) CloseStream() error { return nil }

func TestStopSessionDisconnectClearsWorking(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	sess := agentproto.NewProxySession(agentproto.Snapshot{
		AgentID:  "opencode",
		Protocol: "ACP",
		TargetID: "local",
		State:    agentproto.StateWorking,
		Activity: "Running grep",
	}, errCancelProxy{err: errors.New("daemon client closed")})
	defer sess.Close()

	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "opencode",
	})
	w.pushTabIn(pane, "StopTest", w.curSpaceKey())
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
	pane.StopSession()

	waitFor(t, tt, func() bool {
		return sess.Snapshot().State == agentproto.StateError && pane.pendingOp == ""
	}, "StopSession cleared working state after daemon client closed")

	snap := sess.Snapshot()
	if snap.State != agentproto.StateError {
		t.Fatalf("State = %s, want %s after daemon client closed stop", snap.State, agentproto.StateError)
	}
	if snap.Activity != "" {
		t.Fatalf("Activity = %q, want empty", snap.Activity)
	}
	if pane.pendingOp != "" {
		t.Fatalf("pendingOp = %q, want cleared", pane.pendingOp)
	}
}

func TestMarkdownInlineAndCodeTokenCaches(t *testing.T) {
	if got := parseInlineRuns(""); got != nil {
		t.Fatalf("expected nil for empty inline text, got %+v", got)
	}
	in := "See `foo()` and **bold** at https://example.com"
	r1 := parseInlineRuns(in)
	r2 := parseInlineRuns(in)
	if len(r1) == 0 || len(r1) != len(r2) {
		t.Fatalf("inline runs mismatch: len1=%d len2=%d", len(r1), len(r2))
	}
	if &r1[0] != &r2[0] {
		t.Fatalf("expected parseInlineRuns to return cached slice")
	}

	if got := tokenizeCodeLine("", "go"); got != nil {
		t.Fatalf("expected nil for empty code line, got %+v", got)
	}
	ln := `func main() { return "hi" }`
	t1 := tokenizeCodeLine(ln, "go")
	t2 := tokenizeCodeLine(ln, "go")
	if len(t1) == 0 || len(t1) != len(t2) {
		t.Fatalf("code tokens mismatch: len1=%d len2=%d", len(t1), len(t2))
	}
	if &t1[0] != &t2[0] {
		t.Fatalf("expected tokenizeCodeLine to return cached slice")
	}
}
