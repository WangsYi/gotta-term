package workflow

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestCronScheduleNextRun(t *testing.T) {
	// Weekday 09:30 UTC
	s := Schedule{Enabled: true, CronExpr: "30 9 * * 1-5", Timezone: "UTC"}
	from := time.Date(2026, time.December, 18, 9, 30, 0, 0, time.UTC) // Friday
	nxt, err := s.NextRun(from)
	if err != nil {
		t.Fatalf("NextRun: %v", err)
	}
	want := time.Date(2026, time.December, 21, 9, 30, 0, 0, time.UTC) // Monday
	if !nxt.Equal(want) {
		t.Fatalf("NextRun = %v, want %v", nxt, want)
	}

	// Step expression with IANA timezone.
	loc, err := time.LoadLocation("America/New_York")
	if err == nil {
		s2 := Schedule{Enabled: true, CronExpr: "*/15 * * * *", Timezone: "America/New_York"}
		from2 := time.Date(2026, time.January, 15, 10, 7, 0, 0, loc)
		nxt2, err := s2.NextRun(from2)
		if err != nil {
			t.Fatalf("NextRun NY: %v", err)
		}
		want2 := time.Date(2026, time.January, 15, 10, 15, 0, 0, loc)
		if !nxt2.Equal(want2) {
			t.Fatalf("NextRun NY = %v, want %v", nxt2, want2)
		}
	}

	// Invalid cron rejected.
	if _, err := (Schedule{CronExpr: "bad cron"}).NextRun(from); err == nil {
		t.Fatalf("expected error for invalid cron")
	}
	// Invalid timezone rejected.
	if _, err := (Schedule{CronExpr: "* * * * *", Timezone: "No/Such_Zone"}).NextRun(from); err == nil {
		t.Fatalf("expected error for invalid timezone")
	}
}

func waitRunStatus(t *testing.T, m *Manager, runID, want string) Run {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		r, ok := m.GetRun(runID)
		if ok && r.Status == want {
			return r
		}
		time.Sleep(10 * time.Millisecond)
	}
	r, _ := m.GetRun(runID)
	t.Fatalf("run %s status = %q, want %q (nodes=%+v)", runID, r.Status, want, r.NodeStates)
	return r
}

func TestWorkflowRunGateApproveRejectCancelAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflows.json")
	m := NewManager(path)
	m.SetShellRunner(func(ctx context.Context, dir, cmd string) (string, error) {
		return "ok:" + cmd, nil
	})
	m.SetAgentRunner(func(ctx context.Context, dir, agentID, prompt string) (string, error) {
		return "agent:" + agentID, nil
	})

	tpls := m.Templates()
	if len(tpls) < 3 {
		t.Fatalf("expected at least 3 templates, got %d", len(tpls))
	}

	wf, err := m.CreateFromTemplate("tpl-pr-review", t.TempDir())
	if err != nil {
		t.Fatalf("CreateFromTemplate: %v", err)
	}

	// Start run -> reaches approval gate.
	run, err := m.StartRun(wf.ID)
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}
	waiting := waitRunStatus(t, m, run.ID, RunWaitingGate)
	if waiting.NodeStates["approve"].Status != NodeWaitingGate {
		t.Fatalf("approve node status = %q", waiting.NodeStates["approve"].Status)
	}

	// Approve gate -> summary runs -> completed.
	if err := m.ApproveGate(run.ID, "approve"); err != nil {
		t.Fatalf("ApproveGate: %v", err)
	}
	done := waitRunStatus(t, m, run.ID, RunCompleted)
	if done.NodeStates["summary"].Status != NodeCompleted {
		t.Fatalf("summary node status = %q", done.NodeStates["summary"].Status)
	}

	// Reject gate -> summary skipped -> run failed.
	run2, err := m.StartRun(wf.ID)
	if err != nil {
		t.Fatalf("StartRun 2: %v", err)
	}
	waitRunStatus(t, m, run2.ID, RunWaitingGate)
	if err := m.RejectGate(run2.ID, "approve", "needs tests"); err != nil {
		t.Fatalf("RejectGate: %v", err)
	}
	failed := waitRunStatus(t, m, run2.ID, RunFailed)
	if failed.NodeStates["approve"].Status != NodeRejected || failed.NodeStates["summary"].Status != NodeSkipped {
		t.Fatalf("reject states = %+v", failed.NodeStates)
	}

	// Cancel waiting run.
	run3, err := m.StartRun(wf.ID)
	if err != nil {
		t.Fatalf("StartRun 3: %v", err)
	}
	waitRunStatus(t, m, run3.ID, RunWaitingGate)
	if err := m.CancelRun(run3.ID); err != nil {
		t.Fatalf("CancelRun: %v", err)
	}
	cancelled := waitRunStatus(t, m, run3.ID, RunCancelled)
	if cancelled.NodeStates["approve"].Status != NodeCancelled {
		t.Fatalf("cancelled node = %+v", cancelled.NodeStates)
	}

	// Cycle detection.
	bad := m.SaveWorkflow(Workflow{
		Name: "Cycle",
		Nodes: []Node{
			{ID: "a", Kind: NodeShell, DependsOn: []string{"b"}},
			{ID: "b", Kind: NodeShell, DependsOn: []string{"a"}},
		},
	})
	if _, err := m.StartRun(bad.ID); err == nil {
		t.Fatalf("expected cycle error")
	}

	// Reload persisted state.
	m2 := NewManager(path)
	if len(m2.ListWorkflows()) != 2 {
		t.Fatalf("reloaded workflows = %d, want 2", len(m2.ListWorkflows()))
	}
	if len(m2.ListRuns(wf.ID)) != 3 {
		t.Fatalf("reloaded runs = %d, want 3", len(m2.ListRuns(wf.ID)))
	}

	// DeleteWorkflow.
	if err := m2.DeleteWorkflow(bad.ID); err != nil {
		t.Fatalf("DeleteWorkflow: %v", err)
	}
	if len(m2.ListWorkflows()) != 1 {
		t.Fatalf("expected 1 workflow after delete")
	}

	// SeedDemo only seeds if empty.
	mEmpty := NewManager(filepath.Join(t.TempDir(), "empty.json"))
	mEmpty.SeedDemo(t.TempDir())
	if len(mEmpty.ListWorkflows()) == 0 || len(mEmpty.ListRuns("")) == 0 {
		t.Fatalf("SeedDemo did not populate empty manager")
	}
}

func TestRunIDContextAndOnRunEnd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflows.json")
	m := NewManager(path)

	var mu sync.Mutex
	seenCtxIDs := map[string][]string{}
	ended := map[string]int{}
	m.OnRunEnd(func(runID string) {
		mu.Lock()
		ended[runID]++
		mu.Unlock()
	})
	m.SetAgentRunner(func(ctx context.Context, dir, agentID, prompt string) (string, error) {
		rid := RunIDFromContext(ctx)
		mu.Lock()
		seenCtxIDs[rid] = append(seenCtxIDs[rid], prompt)
		mu.Unlock()
		if prompt == "block" {
			<-ctx.Done()
			return "", ctx.Err()
		}
		return "ok:" + prompt, nil
	})

	wfGate := m.SaveWorkflow(Workflow{
		Name: "Gate Flow",
		Nodes: []Node{
			{ID: "a1", Title: "A1", Kind: NodeAgent, AgentID: "agy", Prompt: "p1"},
			{ID: "g", Title: "Gate", Kind: NodeGate, DependsOn: []string{"a1"}},
			{ID: "a2", Title: "A2", Kind: NodeAgent, AgentID: "agy", Prompt: "p2", DependsOn: []string{"g"}},
		},
	})

	// 1. Normal completion across approval gate.
	r1, err := m.StartRun(wfGate.ID)
	if err != nil {
		t.Fatalf("StartRun r1: %v", err)
	}
	waitRunStatus(t, m, r1.ID, RunWaitingGate)
	if err := m.ApproveGate(r1.ID, "g"); err != nil {
		t.Fatalf("ApproveGate r1: %v", err)
	}
	waitRunStatus(t, m, r1.ID, RunCompleted)

	// 2. RejectGate ends the run.
	r2, err := m.StartRun(wfGate.ID)
	if err != nil {
		t.Fatalf("StartRun r2: %v", err)
	}
	waitRunStatus(t, m, r2.ID, RunWaitingGate)
	if err := m.RejectGate(r2.ID, "g", "no"); err != nil {
		t.Fatalf("RejectGate r2: %v", err)
	}
	waitRunStatus(t, m, r2.ID, RunFailed)

	// 3. CancelRun ends the run.
	r3, err := m.StartRun(wfGate.ID)
	if err != nil {
		t.Fatalf("StartRun r3: %v", err)
	}
	waitRunStatus(t, m, r3.ID, RunWaitingGate)
	if err := m.CancelRun(r3.ID); err != nil {
		t.Fatalf("CancelRun r3: %v", err)
	}
	waitRunStatus(t, m, r3.ID, RunCancelled)

	// 4. Close() notifies OnRunEnd for active runs.
	wfBlock := m.SaveWorkflow(Workflow{
		Name: "Block Flow",
		Nodes: []Node{
			{ID: "b1", Title: "B1", Kind: NodeAgent, AgentID: "agy", Prompt: "block"},
		},
	})
	r4, err := m.StartRun(wfBlock.ID)
	if err != nil {
		t.Fatalf("StartRun r4: %v", err)
	}
	waitRunStatus(t, m, r4.ID, RunRunning)
	m.Close()

	mu.Lock()
	defer mu.Unlock()
	if got := seenCtxIDs[r1.ID]; len(got) != 2 || got[0] != "p1" || got[1] != "p2" {
		t.Fatalf("r1 RunIDFromContext prompts = %v, want [p1 p2]", got)
	}
	for _, id := range []string{r1.ID, r2.ID, r3.ID, r4.ID} {
		if ended[id] == 0 {
			t.Fatalf("expected OnRunEnd for run %s, got map=%v", id, ended)
		}
	}
}
