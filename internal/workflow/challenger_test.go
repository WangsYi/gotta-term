package workflow

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestChallenger_InvalidAndBoundaryCronExpressions(t *testing.T) {
	badExprs := []string{
		"",
		"   ",
		"* * * *",
		"* * * * * *",
		"60 * * * *",
		"-1 * * * *",
		"0 24 * * *",
		"0 0 0 * *",
		"0 0 32 * *",
		"0 0 1 0 *",
		"0 0 1 13 *",
		"0 0 * * 8",
		"5-1 * * * *",
		"*/0 * * * *",
		"*/-2 * * * *",
		"1, * * * *",
		",1 * * * *",
		"1,,2 * * * *",
		"foo * * * *",
		"0 0 * JANX *",
		"0 0 * * SUNX",
	}
	for _, expr := range badExprs {
		if _, err := ParseCron(expr); err == nil {
			t.Errorf("ParseCron(%q) succeeded, expected error", expr)
		}
	}

	// Valid boundary cases: Sunday as 7, named ranges, step from value.
	goodExprs := []string{
		"0 0 * * 7",
		"0 9 * * MON-FRI",
		"0 0 1 JAN,DEC 0-7",
		"5/15 * * * *",
	}
	for _, expr := range goodExprs {
		if _, err := ParseCron(expr); err != nil {
			t.Errorf("ParseCron(%q) failed unexpectedly: %v", expr, err)
		}
	}

	// Impossible calendar date (Feb 31) returns bounded error instead of hanging.
	c, err := ParseCron("0 0 31 2 *")
	if err != nil {
		t.Fatalf("ParseCron feb 31: %v", err)
	}
	if _, err := c.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)); err == nil {
		t.Errorf("expected error for Feb 31 Next()")
	}
}

func TestChallenger_ConcurrentRunTriggers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflows.json")
	m := NewManager(path)
	m.SetShellRunner(func(ctx context.Context, dir, cmd string) (string, error) {
		time.Sleep(5 * time.Millisecond)
		return "done:" + cmd, nil
	})
	wf := m.SaveWorkflow(Workflow{
		Name: "Parallel safe",
		Nodes: []Node{
			{ID: "a", Title: "A", Kind: NodeShell, Command: "echo a"},
			{ID: "b", Title: "B", Kind: NodeShell, Command: "echo b", DependsOn: []string{"a"}},
		},
	})

	const n = 12
	var wg sync.WaitGroup
	runIDs := make(chan string, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := m.StartRun(wf.ID)
			if err != nil {
				errs <- err
				return
			}
			runIDs <- r.ID
		}()
	}
	wg.Wait()
	close(errs)
	close(runIDs)

	for err := range errs {
		t.Fatalf("concurrent StartRun error: %v", err)
	}

	var ids []string
	for id := range runIDs {
		ids = append(ids, id)
	}
	for _, id := range ids {
		waitRunStatus(t, m, id, RunCompleted)
	}

	// Reload from disk and verify all N runs survived without Save() races dropping runs.
	m2 := NewManager(path)
	reloaded := m2.ListRuns(wf.ID)
	if len(reloaded) != n {
		t.Errorf("reloaded run count = %d, want %d (concurrent Save race)", len(reloaded), n)
	}
}

func TestChallenger_ApproveGateThenCancelCancelsDownstreamNode(t *testing.T) {
	m := NewManager("")
	downstreamStarted := make(chan struct{}, 1)
	downstreamCtxCancelled := make(chan bool, 1)

	m.SetShellRunner(func(ctx context.Context, dir, cmd string) (string, error) {
		if cmd == "slow" {
			downstreamStarted <- struct{}{}
			select {
			case <-ctx.Done():
				downstreamCtxCancelled <- true
				return "", ctx.Err()
			case <-time.After(1500 * time.Millisecond):
				downstreamCtxCancelled <- false
				return "finished-uncancelled", nil
			}
		}
		return "ok", nil
	})

	wf := m.SaveWorkflow(Workflow{
		Name: "Gate then slow",
		Nodes: []Node{
			{ID: "g", Title: "Gate", Kind: NodeGate},
			{ID: "s", Title: "Slow", Kind: NodeShell, Command: "slow", DependsOn: []string{"g"}},
		},
	})

	run, err := m.StartRun(wf.ID)
	if err != nil {
		t.Fatal(err)
	}
	waitRunStatus(t, m, run.ID, RunWaitingGate)

	if err := m.ApproveGate(run.ID, "g"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-downstreamStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("downstream node never started after ApproveGate")
	}

	if err := m.CancelRun(run.ID); err != nil {
		t.Fatal(err)
	}
	cancelled := <-downstreamCtxCancelled
	if !cancelled {
		t.Errorf("CancelRun after ApproveGate did NOT cancel downstream node's context (ApproveGate passes context.Background())")
	}
}

func TestChallenger_GateErrorsAndPersistenceReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflows.json")
	m := NewManager(path)
	m.SetShellRunner(func(ctx context.Context, dir, cmd string) (string, error) {
		return "ok", nil
	})
	wf := m.SaveWorkflow(Workflow{
		Name: "Reload test",
		Nodes: []Node{
			{ID: "g", Title: "Gate", Kind: NodeGate},
			{ID: "after", Title: "After", Kind: NodeShell, Command: "echo hi", DependsOn: []string{"g"}},
		},
	})
	run, err := m.StartRun(wf.ID)
	if err != nil {
		t.Fatal(err)
	}
	waitRunStatus(t, m, run.ID, RunWaitingGate)

	// RejectGate on non-waiting node returns error.
	if err := m.RejectGate(run.ID, "after", "no"); err == nil {
		t.Errorf("expected error rejecting non-waiting node")
	}
	if err := m.ApproveGate("missing-run", "g"); err == nil {
		t.Errorf("expected error approving missing run")
	}

	// Reload persisted waiting_gate run into fresh Manager and approve it.
	m2 := NewManager(path)
	m2.SetShellRunner(func(ctx context.Context, dir, cmd string) (string, error) {
		return "resumed-ok", nil
	})
	if err := m2.ApproveGate(run.ID, "g"); err != nil {
		t.Fatalf("ApproveGate after reload: %v", err)
	}
	done := waitRunStatus(t, m2, run.ID, RunCompleted)
	if done.NodeStates["after"].Output != "resumed-ok" {
		t.Fatalf("after output = %q, want resumed-ok", done.NodeStates["after"].Output)
	}

	// Corrupt workflows.json returns error from Load() without crashing.
	badPath := filepath.Join(t.TempDir(), "workflows.json")
	_ = os.WriteFile(badPath, []byte("{corrupt"), 0o600)
	mBad := NewManager(badPath)
	if err := mBad.Load(); err == nil {
		t.Errorf("expected Load error on corrupt JSON")
	}
}
