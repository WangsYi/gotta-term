package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gotta/internal/config"
)

// ShellRunner executes a shell node command within projectDir.
type ShellRunner func(ctx context.Context, projectDir, command string) (string, error)

// AgentRunner executes an agent node prompt for agentID within projectDir.
type AgentRunner func(ctx context.Context, projectDir, agentID, prompt string) (string, error)

type persistedState struct {
	Workflows []Workflow `json:"workflows"`
	Runs      []Run      `json:"runs"`
}

type runIDContextKey struct{}

func withRunID(ctx context.Context, runID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, runIDContextKey{}, runID)
}

// RunIDFromContext returns the workflow run ID attached to ctx inside an
// AgentRunner or ShellRunner callback, or "" when absent.
func RunIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(runIDContextKey{}).(string)
	return id
}

// Manager stores workflow definitions, executes DAG runs, and handles approval gates.
type Manager struct {
	mu          sync.RWMutex
	path        string
	workflows   map[string]Workflow
	wfOrder     []string
	runs        map[string]Run
	runOrder    []string
	runCtxs     map[string]context.Context
	runCancels  map[string]context.CancelFunc
	runWFs      map[string]Workflow // frozen workflow snapshot per active run
	nextSeq     atomic.Int64
	onChg       []func()
	onRunEnd    []func(runID string)
	shellRunner ShellRunner
	agentRunner AgentRunner

	schedMu   sync.Mutex
	schedStop context.CancelFunc
	schedWG   sync.WaitGroup
	lastFired map[string]time.Time
}

// NewManager opens or initializes a workflow Manager backed by path
// (defaults to `<config.Dir()>/workflows.json`).
func NewManager(path string) *Manager {
	path = strings.TrimSpace(path)
	if path == "" {
		if dir, err := config.Dir(); err == nil {
			path = filepath.Join(dir, "workflows.json")
		}
	}
	m := &Manager{
		path:       path,
		workflows:  map[string]Workflow{},
		runs:       map[string]Run{},
		runCtxs:    map[string]context.Context{},
		runCancels: map[string]context.CancelFunc{},
		runWFs:     map[string]Workflow{},
		lastFired:  map[string]time.Time{},
	}
	_ = m.Load()
	return m
}

// StartScheduler starts a background cron polling loop for enabled Workflow.Schedule
// entries. Repeated calls are no-ops while already running.
func (m *Manager) StartScheduler(interval time.Duration) {
	if m == nil {
		return
	}
	if interval <= 0 {
		interval = 15 * time.Second
	}
	m.schedMu.Lock()
	if m.schedStop != nil {
		m.schedMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.schedStop = cancel
	m.schedWG.Add(1)
	m.schedMu.Unlock()

	go func() {
		defer m.schedWG.Done()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				m.tickSchedule(now)
			}
		}
	}()
}

func (m *Manager) tickSchedule(now time.Time) {
	type cand struct {
		wf        Workflow
		lastStart time.Time
	}
	m.mu.RLock()
	var cands []cand
	for _, id := range m.wfOrder {
		wf, ok := m.workflows[id]
		if !ok || wf.Schedule == nil || !wf.Schedule.Enabled || strings.TrimSpace(wf.Schedule.CronExpr) == "" {
			continue
		}
		var latest time.Time
		for i := len(m.runOrder) - 1; i >= 0; i-- {
			if r, ok := m.runs[m.runOrder[i]]; ok && r.WorkflowID == id {
				latest = r.StartedAt
				break
			}
		}
		cands = append(cands, cand{wf: cloneWorkflow(wf), lastStart: latest})
	}
	m.mu.RUnlock()

	anchor := now.Truncate(time.Minute).Add(-time.Second)
	for _, c := range cands {
		next, err := c.wf.Schedule.NextRun(anchor)
		if err != nil || next.After(now) {
			continue
		}
		m.schedMu.Lock()
		last := m.lastFired[c.wf.ID]
		if !c.lastStart.IsZero() && c.lastStart.After(last) {
			last = c.lastStart
		}
		if !last.Before(next) {
			m.schedMu.Unlock()
			continue
		}
		m.lastFired[c.wf.ID] = next
		m.schedMu.Unlock()
		_, _ = m.StartRun(c.wf.ID)
	}
}

// Close stops any active schedule poller and cancels all active workflow runs.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.schedMu.Lock()
	stop := m.schedStop
	m.schedStop = nil
	m.schedMu.Unlock()
	if stop != nil {
		stop()
	}
	m.schedWG.Wait()

	m.mu.Lock()
	var cancels []context.CancelFunc
	endedSet := map[string]bool{}
	var endedIDs []string
	for id, fn := range m.runCancels {
		if fn != nil {
			cancels = append(cancels, fn)
		}
		if !endedSet[id] {
			endedSet[id] = true
			endedIDs = append(endedIDs, id)
		}
		delete(m.runCancels, id)
		delete(m.runCtxs, id)
	}
	for id, r := range m.runs {
		if r.Status == RunRunning || r.Status == RunWaitingGate {
			if !endedSet[id] {
				endedSet[id] = true
				endedIDs = append(endedIDs, id)
			}
		}
	}
	m.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	for _, id := range endedIDs {
		m.notifyRunEnd(id)
	}
}

// SetShellRunner overrides shell node execution (useful for tests or custom shells).
func (m *Manager) SetShellRunner(fn ShellRunner) {
	m.mu.Lock()
	m.shellRunner = fn
	m.mu.Unlock()
}

// SetAgentRunner hooks agent node execution to a real agent backend.
func (m *Manager) SetAgentRunner(fn AgentRunner) {
	m.mu.Lock()
	m.agentRunner = fn
	m.mu.Unlock()
}

// OnChange subscribes to workflow and run state changes.
func (m *Manager) OnChange(fn func()) {
	if m == nil || fn == nil {
		return
	}
	m.mu.Lock()
	m.onChg = append(m.onChg, fn)
	m.mu.Unlock()
}

// OnRunEnd subscribes to workflow run termination (completed, failed, rejected,
// cancelled, or manager Close).
func (m *Manager) OnRunEnd(fn func(runID string)) {
	if m == nil || fn == nil {
		return
	}
	m.mu.Lock()
	m.onRunEnd = append(m.onRunEnd, fn)
	m.mu.Unlock()
}

func (m *Manager) notify() {
	m.mu.RLock()
	cbs := append([]func(){}, m.onChg...)
	m.mu.RUnlock()
	for _, fn := range cbs {
		fn()
	}
}

func (m *Manager) notifyRunEnd(runID string) {
	if m == nil || runID == "" {
		return
	}
	m.mu.RLock()
	cbs := append([]func(string){}, m.onRunEnd...)
	m.mu.RUnlock()
	for _, fn := range cbs {
		fn(runID)
	}
}

func (m *Manager) nextID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, m.nextSeq.Add(1))
}

// Templates returns the built-in workflow templates.
func (m *Manager) Templates() []Workflow {
	return Templates()
}

// CreateFromTemplate instantiates a built-in template for projectDir.
func (m *Manager) CreateFromTemplate(templateID, projectDir string) (Workflow, error) {
	var found *Workflow
	for _, tpl := range Templates() {
		if tpl.ID == templateID {
			cp := cloneWorkflow(tpl)
			found = &cp
			break
		}
	}
	if found == nil {
		return Workflow{}, fmt.Errorf("workflow: template %q not found", templateID)
	}
	wf := *found
	wf.ID = m.nextID("wf")
	wf.ProjectDir = strings.TrimSpace(projectDir)
	wf.UpdatedAt = time.Now().UTC()

	m.mu.Lock()
	m.workflows[wf.ID] = wf
	m.wfOrder = append(m.wfOrder, wf.ID)
	out := cloneWorkflow(wf)
	m.mu.Unlock()
	_ = m.Save()
	m.notify()
	return out, nil
}

// SaveWorkflow inserts or replaces a custom Workflow definition.
func (m *Manager) SaveWorkflow(wf Workflow) Workflow {
	if strings.TrimSpace(wf.ID) == "" {
		wf.ID = m.nextID("wf")
	}
	wf.UpdatedAt = time.Now().UTC()
	cp := cloneWorkflow(wf)
	m.mu.Lock()
	if _, exists := m.workflows[cp.ID]; !exists {
		m.wfOrder = append(m.wfOrder, cp.ID)
	}
	m.workflows[cp.ID] = cp
	out := cloneWorkflow(cp)
	m.mu.Unlock()
	_ = m.Save()
	m.notify()
	return out
}

// ListWorkflows returns all saved workflows.
func (m *Manager) ListWorkflows() []Workflow {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Workflow, 0, len(m.wfOrder))
	for _, id := range m.wfOrder {
		if wf, ok := m.workflows[id]; ok {
			out = append(out, cloneWorkflow(wf))
		}
	}
	return out
}

// ListRuns returns runs (filtered by wfID when non-empty), newest first.
func (m *Manager) ListRuns(wfID string) []Run {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	out := make([]Run, 0, len(m.runOrder))
	for i := len(m.runOrder) - 1; i >= 0; i-- {
		r, ok := m.runs[m.runOrder[i]]
		if !ok {
			continue
		}
		if wfID != "" && r.WorkflowID != wfID {
			continue
		}
		out = append(out, cloneRun(r))
	}
	m.mu.RUnlock()
	return out
}

// GetRun returns a single run snapshot by ID.
func (m *Manager) GetRun(runID string) (Run, bool) {
	if m == nil {
		return Run{}, false
	}
	m.mu.RLock()
	r, ok := m.runs[runID]
	m.mu.RUnlock()
	if !ok {
		return Run{}, false
	}
	return cloneRun(r), true
}

// DeleteWorkflow removes a workflow definition (and leaves historical runs untouched).
func (m *Manager) DeleteWorkflow(id string) error {
	m.mu.Lock()
	if _, ok := m.workflows[id]; !ok {
		m.mu.Unlock()
		return fmt.Errorf("workflow: %q not found", id)
	}
	delete(m.workflows, id)
	kept := m.wfOrder[:0]
	for _, wid := range m.wfOrder {
		if wid != id {
			kept = append(kept, wid)
		}
	}
	m.wfOrder = kept
	m.mu.Unlock()
	_ = m.Save()
	m.notify()
	return nil
}

// SeedDemo populates a demo workflow and run when the Manager has no workflows yet.
func (m *Manager) SeedDemo(projectDir string) {
	if m == nil {
		return
	}
	m.mu.RLock()
	empty := len(m.wfOrder) == 0
	m.mu.RUnlock()
	if !empty {
		return
	}
	dir := strings.TrimSpace(projectDir)
	if dir == "" {
		if wd, err := os.Getwd(); err == nil && wd != "" {
			dir = wd
		}
	}
	wf, err := m.CreateFromTemplate("tpl-pr-review", dir)
	if err != nil {
		return
	}
	_, _ = m.CreateFromTemplate("tpl-nightly-audit", dir)

	now := time.Now().UTC()
	runID := m.nextID("run")
	demoRun := Run{
		ID:         runID,
		WorkflowID: wf.ID,
		Status:     RunWaitingGate,
		StartedAt:  now.Add(-45 * time.Second),
		NodeStates: map[string]NodeRunState{
			"diff": {
				NodeID:     "diff",
				Status:     NodeCompleted,
				Output:     "M internal/swarm/manager.go\nM internal/mcphub/server.go",
				StartedAt:  now.Add(-45 * time.Second),
				FinishedAt: now.Add(-42 * time.Second),
			},
			"review": {
				NodeID:     "review",
				Status:     NodeCompleted,
				Output:     "Reviewed diff: clean lifecycle fixes, zero regressions spotted.",
				StartedAt:  now.Add(-42 * time.Second),
				FinishedAt: now.Add(-20 * time.Second),
			},
			"test": {
				NodeID:     "test",
				Status:     NodeCompleted,
				Output:     "ok  gotta/internal/swarm\nok  gotta/internal/mcphub",
				StartedAt:  now.Add(-42 * time.Second),
				FinishedAt: now.Add(-15 * time.Second),
			},
			"approve": {
				NodeID:    "approve",
				Status:    NodeWaitingGate,
				StartedAt: now.Add(-15 * time.Second),
			},
			"summary": {
				NodeID: "summary",
				Status: NodePending,
			},
		},
	}
	m.mu.Lock()
	m.runs[runID] = demoRun
	m.runOrder = append(m.runOrder, runID)
	m.runWFs[runID] = cloneWorkflow(wf)
	m.mu.Unlock()
	_ = m.Save()
	m.notify()
}

// StartRun validates the workflow DAG and starts executing ready nodes asynchronously.
func (m *Manager) StartRun(wfID string) (Run, error) {
	m.mu.Lock()
	wf, ok := m.workflows[wfID]
	if !ok {
		m.mu.Unlock()
		return Run{}, fmt.Errorf("workflow: %q not found", wfID)
	}
	if err := validateDAG(wf.Nodes); err != nil {
		m.mu.Unlock()
		return Run{}, err
	}
	wfCopy := cloneWorkflow(wf)
	runID := m.nextID("run")
	states := make(map[string]NodeRunState, len(wfCopy.Nodes))
	for _, n := range wfCopy.Nodes {
		states[n.ID] = NodeRunState{
			NodeID: n.ID,
			Status: NodePending,
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := Run{
		ID:         runID,
		WorkflowID: wfCopy.ID,
		Status:     RunRunning,
		NodeStates: states,
		StartedAt:  time.Now().UTC(),
	}
	m.runs[runID] = run
	m.runOrder = append(m.runOrder, runID)
	m.runCtxs[runID] = ctx
	m.runCancels[runID] = cancel
	m.runWFs[runID] = wfCopy
	out := cloneRun(run)
	m.mu.Unlock()

	_ = m.Save()
	m.notify()
	m.advanceRun(ctx, runID)
	return out, nil
}

// ApproveGate marks a waiting gate node completed and resumes downstream nodes.
func (m *Manager) ApproveGate(runID, nodeID string) error {
	m.mu.Lock()
	r, ok := m.runs[runID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("workflow: run %q not found", runID)
	}
	if r.Status == RunCancelled || r.Status == RunFailed || r.Status == RunCompleted {
		m.mu.Unlock()
		return fmt.Errorf("workflow: run %q is already %s", runID, r.Status)
	}
	ns, ok := r.NodeStates[nodeID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("workflow: node %q not found in run %q", nodeID, runID)
	}
	if ns.Status != NodeWaitingGate {
		m.mu.Unlock()
		return fmt.Errorf("workflow: node %q is %s, not waiting_gate", nodeID, ns.Status)
	}
	ns.Status = NodeCompleted
	ns.Output = "approved"
	ns.FinishedAt = time.Now().UTC()
	r.NodeStates[nodeID] = ns
	r.Status = RunRunning
	m.runs[runID] = r
	runCtx := m.runCtxs[runID]
	if runCtx == nil || runCtx.Err() != nil {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithCancel(context.Background())
		m.runCtxs[runID] = runCtx
		m.runCancels[runID] = cancel
	}
	m.mu.Unlock()

	_ = m.Save()
	m.notify()
	m.advanceRun(runCtx, runID)
	return nil
}

// RejectGate rejects a waiting gate node, skips downstream pending nodes, and fails the run.
func (m *Manager) RejectGate(runID, nodeID, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "rejected by user"
	}
	m.mu.Lock()
	r, ok := m.runs[runID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("workflow: run %q not found", runID)
	}
	ns, ok := r.NodeStates[nodeID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("workflow: node %q not found in run %q", nodeID, runID)
	}
	if ns.Status != NodeWaitingGate {
		m.mu.Unlock()
		return fmt.Errorf("workflow: node %q is %s, not waiting_gate", nodeID, ns.Status)
	}
	now := time.Now().UTC()
	ns.Status = NodeRejected
	ns.Error = reason
	ns.FinishedAt = now
	r.NodeStates[nodeID] = ns

	wf := m.runWFs[runID]
	if len(wf.Nodes) == 0 {
		wf = m.workflows[r.WorkflowID]
	}
	skipDownstreamLocked(&r, wf.Nodes, nodeID, now)

	hasActive := false
	for _, st := range r.NodeStates {
		if st.Status == NodeRunning || st.Status == NodeWaitingGate {
			hasActive = true
			break
		}
	}
	if !hasActive {
		r.Status = RunFailed
		r.FinishedAt = now
	}
	cancel := m.runCancels[runID]
	if !hasActive {
		delete(m.runCancels, runID)
		delete(m.runCtxs, runID)
	}
	m.runs[runID] = r
	m.mu.Unlock()

	if cancel != nil && !hasActive {
		cancel()
	}
	_ = m.Save()
	m.notify()
	if !hasActive {
		m.notifyRunEnd(runID)
	}
	return nil
}

// CancelRun cancels an active or waiting run and marks unfinished nodes cancelled.
func (m *Manager) CancelRun(runID string) error {
	m.mu.Lock()
	r, ok := m.runs[runID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("workflow: run %q not found", runID)
	}
	if r.Status == RunCompleted || r.Status == RunFailed || r.Status == RunCancelled {
		m.mu.Unlock()
		return nil
	}
	now := time.Now().UTC()
	r.Status = RunCancelled
	r.FinishedAt = now
	for id, ns := range r.NodeStates {
		if ns.Status == NodePending || ns.Status == NodeRunning || ns.Status == NodeWaitingGate {
			ns.Status = NodeCancelled
			ns.FinishedAt = now
			r.NodeStates[id] = ns
		}
	}
	m.runs[runID] = r
	cancel := m.runCancels[runID]
	delete(m.runCancels, runID)
	delete(m.runCtxs, runID)
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	_ = m.Save()
	m.notify()
	m.notifyRunEnd(runID)
	return nil
}

func (m *Manager) advanceRun(ctx context.Context, runID string) {
	type launchItem struct {
		node       Node
		projectDir string
		shellFn    ShellRunner
		agentFn    AgentRunner
	}

	var toLaunch []launchItem
	changed := false

	m.mu.Lock()
	r, ok := m.runs[runID]
	if !ok || r.Status == RunCancelled || r.Status == RunCompleted || r.Status == RunFailed {
		m.mu.Unlock()
		return
	}
	wf, ok := m.runWFs[runID]
	if !ok {
		wf, ok = m.workflows[r.WorkflowID]
		if !ok {
			m.mu.Unlock()
			return
		}
	}

	now := time.Now().UTC()
	// Propagate skips from failed/rejected/skipped dependencies until fixed point.
	for {
		progressed := false
		for _, n := range wf.Nodes {
			ns := r.NodeStates[n.ID]
			if ns.Status != NodePending {
				continue
			}
			for _, dep := range n.DependsOn {
				ds := r.NodeStates[dep].Status
				if ds == NodeFailed || ds == NodeRejected || ds == NodeSkipped || ds == NodeCancelled {
					ns.Status = NodeSkipped
					ns.FinishedAt = now
					r.NodeStates[n.ID] = ns
					progressed = true
					changed = true
					break
				}
			}
		}
		if !progressed {
			break
		}
	}

	// Launch ready pending nodes.
	for _, n := range wf.Nodes {
		ns := r.NodeStates[n.ID]
		if ns.Status != NodePending {
			continue
		}
		ready := true
		for _, dep := range n.DependsOn {
			if r.NodeStates[dep].Status != NodeCompleted {
				ready = false
				break
			}
		}
		if !ready {
			continue
		}
		if n.Kind == NodeGate {
			ns.Status = NodeWaitingGate
			ns.StartedAt = now
			r.NodeStates[n.ID] = ns
			changed = true
			continue
		}
		ns.Status = NodeRunning
		ns.StartedAt = now
		r.NodeStates[n.ID] = ns
		changed = true
		toLaunch = append(toLaunch, launchItem{
			node:       n,
			projectDir: wf.ProjectDir,
			shellFn:    m.shellRunner,
			agentFn:    m.agentRunner,
		})
	}

	// Recompute overall run status.
	var nRunning, nWaiting, nPending, nFailed int
	for _, st := range r.NodeStates {
		switch st.Status {
		case NodeRunning:
			nRunning++
		case NodeWaitingGate:
			nWaiting++
		case NodePending:
			nPending++
		case NodeFailed, NodeRejected:
			nFailed++
		}
	}
	prevStatus := r.Status
	endedRun := false
	if nRunning > 0 {
		r.Status = RunRunning
	} else if nWaiting > 0 {
		r.Status = RunWaitingGate
	} else if nPending == 0 {
		endedRun = true
		if nFailed > 0 {
			r.Status = RunFailed
		} else {
			r.Status = RunCompleted
		}
		r.FinishedAt = now
		if cancel := m.runCancels[runID]; cancel != nil {
			defer cancel()
			delete(m.runCancels, runID)
			delete(m.runCtxs, runID)
		}
	}
	if r.Status != prevStatus {
		changed = true
	}
	m.runs[runID] = r
	m.mu.Unlock()

	if changed {
		_ = m.Save()
		m.notify()
	}
	if endedRun {
		m.notifyRunEnd(runID)
	}

	runCtx := withRunID(ctx, runID)
	for _, item := range toLaunch {
		it := item
		go func() {
			out, err := executeNode(runCtx, it.projectDir, it.node, it.shellFn, it.agentFn)
			m.finishNode(ctx, runID, it.node.ID, out, err)
		}()
	}
}

func (m *Manager) finishNode(ctx context.Context, runID, nodeID, output string, err error) {
	m.mu.Lock()
	r, ok := m.runs[runID]
	if !ok || r.Status == RunCancelled {
		m.mu.Unlock()
		return
	}
	ns := r.NodeStates[nodeID]
	if ns.Status == NodeCancelled {
		m.mu.Unlock()
		return
	}
	ns.Output = strings.TrimSpace(output)
	ns.FinishedAt = time.Now().UTC()
	if err != nil {
		ns.Status = NodeFailed
		ns.Error = err.Error()
	} else {
		ns.Status = NodeCompleted
	}
	r.NodeStates[nodeID] = ns
	m.runs[runID] = r
	m.mu.Unlock()

	_ = m.Save()
	m.notify()
	m.advanceRun(ctx, runID)
}

func executeNode(ctx context.Context, projectDir string, n Node, shellFn ShellRunner, agentFn AgentRunner) (string, error) {
	switch n.Kind {
	case NodeShell:
		cmdStr := strings.TrimSpace(n.Command)
		if cmdStr == "" {
			return "", nil
		}
		if shellFn != nil {
			return shellFn(ctx, projectDir, cmdStr)
		}
		return defaultShellExec(ctx, projectDir, cmdStr)
	case NodeAgent:
		if agentFn != nil {
			return agentFn(ctx, projectDir, n.AgentID, n.Prompt)
		}
		agent := n.AgentID
		if agent == "" {
			agent = "agent"
		}
		return fmt.Sprintf("[%s] completed: %s", agent, strings.TrimSpace(n.Title)), nil
	default:
		return "", nil
	}
}

func defaultShellExec(ctx context.Context, projectDir, command string) (string, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd.exe", "/d", "/c", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	hideCmdWindow(cmd)
	if strings.TrimSpace(projectDir) != "" {
		if st, err := os.Stat(projectDir); err == nil && st.IsDir() {
			cmd.Dir = projectDir
		}
	}
	b, err := cmd.CombinedOutput()
	return string(b), err
}

func skipDownstreamLocked(r *Run, nodes []Node, rootID string, now time.Time) {
	adj := map[string][]string{}
	for _, n := range nodes {
		for _, dep := range n.DependsOn {
			adj[dep] = append(adj[dep], n.ID)
		}
	}
	queue := []string{rootID}
	seen := map[string]bool{rootID: true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, nxt := range adj[cur] {
			if seen[nxt] {
				continue
			}
			seen[nxt] = true
			ns := r.NodeStates[nxt]
			if ns.Status == NodePending {
				ns.Status = NodeSkipped
				ns.FinishedAt = now
				r.NodeStates[nxt] = ns
			}
			queue = append(queue, nxt)
		}
	}
}

func validateDAG(nodes []Node) error {
	byID := make(map[string]Node, len(nodes))
	for _, n := range nodes {
		if strings.TrimSpace(n.ID) == "" {
			return fmt.Errorf("workflow: node with empty ID")
		}
		if _, dup := byID[n.ID]; dup {
			return fmt.Errorf("workflow: duplicate node ID %q", n.ID)
		}
		byID[n.ID] = n
	}
	for _, n := range nodes {
		for _, dep := range n.DependsOn {
			if _, ok := byID[dep]; !ok {
				return fmt.Errorf("workflow: node %q depends on unknown node %q", n.ID, dep)
			}
		}
	}
	// 3-color DFS cycle check: 0=unvisited, 1=visiting, 2=visited.
	color := map[string]int{}
	var visit func(string) error
	visit = func(id string) error {
		switch color[id] {
		case 1:
			return fmt.Errorf("workflow: cycle detected involving node %q", id)
		case 2:
			return nil
		}
		color[id] = 1
		for _, dep := range byID[id].DependsOn {
			if err := visit(dep); err != nil {
				return err
			}
		}
		color[id] = 2
		return nil
	}
	for _, n := range nodes {
		if err := visit(n.ID); err != nil {
			return err
		}
	}
	return nil
}

var (
	pathLocksMu sync.Mutex
	pathLocks   = map[string]*sync.Mutex{}
)

func lockPath(p string) func() {
	key := filepath.Clean(strings.TrimSpace(p))
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	pathLocksMu.Lock()
	mu, ok := pathLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		pathLocks[key] = mu
	}
	pathLocksMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// Save atomically persists all workflows and run history to JSON.
func (m *Manager) Save() error {
	if m == nil || m.path == "" {
		return nil
	}
	unlockPath := lockPath(m.path)
	defer unlockPath()

	m.mu.RLock()
	ps := persistedState{
		Workflows: make([]Workflow, 0, len(m.wfOrder)),
		Runs:      make([]Run, 0, len(m.runOrder)),
	}
	for _, id := range m.wfOrder {
		if wf, ok := m.workflows[id]; ok {
			ps.Workflows = append(ps.Workflows, cloneWorkflow(wf))
		}
	}
	for _, id := range m.runOrder {
		if r, ok := m.runs[id]; ok {
			ps.Runs = append(ps.Runs, cloneRun(r))
		}
	}
	m.mu.RUnlock()

	dir := filepath.Dir(m.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(ps, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".workflows-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	var renameErr error
	for attempt := 0; attempt < 5; attempt++ {
		if renameErr = os.Rename(tmpPath, m.path); renameErr == nil {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = os.Remove(tmpPath)
	return renameErr
}

// Load restores workflows and run history from disk. Missing files are ignored.
func (m *Manager) Load() error {
	if m == nil || m.path == "" {
		return nil
	}
	unlockPath := lockPath(m.path)
	defer unlockPath()

	var b []byte
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		b, err = os.ReadFile(m.path)
		if err == nil || os.IsNotExist(err) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var ps persistedState
	if err := json.Unmarshal(b, &ps); err != nil {
		return err
	}

	var maxSeq int64
	bump := func(id string) {
		if idx := strings.LastIndexByte(id, '-'); idx >= 0 && idx+1 < len(id) {
			if n, err := strconv.ParseInt(id[idx+1:], 10, 64); err == nil && n > maxSeq {
				maxSeq = n
			}
		}
	}

	m.mu.Lock()
	m.workflows = make(map[string]Workflow, len(ps.Workflows))
	m.wfOrder = make([]string, 0, len(ps.Workflows))
	for _, wf := range ps.Workflows {
		if wf.ID == "" {
			continue
		}
		bump(wf.ID)
		m.workflows[wf.ID] = cloneWorkflow(wf)
		m.wfOrder = append(m.wfOrder, wf.ID)
	}
	sort.Strings(m.wfOrder)
	m.runs = make(map[string]Run, len(ps.Runs))
	m.runOrder = make([]string, 0, len(ps.Runs))
	now := time.Now().UTC()
	for _, r := range ps.Runs {
		if r.ID == "" {
			continue
		}
		bump(r.ID)
		rc := cloneRun(r)
		if wf, ok := m.workflows[rc.WorkflowID]; ok {
			m.runWFs[rc.ID] = cloneWorkflow(wf)
		}
		hasWaitingGate := false
		for nid, ns := range rc.NodeStates {
			switch ns.Status {
			case NodeRunning:
				ns.Status = NodeFailed
				if strings.TrimSpace(ns.Error) == "" {
					ns.Error = "interrupted by restart"
				}
				if ns.FinishedAt.IsZero() {
					ns.FinishedAt = now
				}
				rc.NodeStates[nid] = ns
				if wf, ok := m.runWFs[rc.ID]; ok {
					skipDownstreamLocked(&rc, wf.Nodes, nid, now)
				}
			case NodeWaitingGate:
				hasWaitingGate = true
			}
		}
		if rc.Status == RunRunning {
			if hasWaitingGate {
				rc.Status = RunWaitingGate
			} else {
				rc.Status = RunFailed
				if rc.FinishedAt.IsZero() {
					rc.FinishedAt = now
				}
			}
		}
		m.runs[rc.ID] = rc
		m.runOrder = append(m.runOrder, rc.ID)
	}
	for {
		cur := m.nextSeq.Load()
		if cur >= maxSeq || m.nextSeq.CompareAndSwap(cur, maxSeq) {
			break
		}
	}
	m.mu.Unlock()
	return nil
}
