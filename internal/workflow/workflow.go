// Package workflow provides Gotta's DAG-based multi-step workflow and scheduled
// routine engine supporting agent, shell, and human-in-the-loop approval gate nodes.
package workflow

import "time"

// Node kind constants.
const (
	NodeAgent = "agent"
	NodeShell = "shell"
	NodeGate  = "gate"
)

// Run status constants.
const (
	RunRunning     = "running"
	RunWaitingGate = "waiting_gate"
	RunCompleted   = "completed"
	RunFailed      = "failed"
	RunCancelled   = "cancelled"
)

// Node execution state constants.
const (
	NodePending     = "pending"
	NodeRunning     = "running"
	NodeWaitingGate = "waiting_gate"
	NodeCompleted   = "completed"
	NodeFailed      = "failed"
	NodeRejected    = "rejected"
	NodeCancelled   = "cancelled"
	NodeSkipped     = "skipped"
)

// Schedule defines a recurring 5-field cron trigger evaluated in an IANA timezone.
type Schedule struct {
	Enabled  bool   `json:"enabled"`
	CronExpr string `json:"cron_expr"`
	Timezone string `json:"timezone,omitempty"`
}

// Node represents a single step in a Workflow DAG.
type Node struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Kind      string   `json:"kind"` // "agent" | "shell" | "gate"
	AgentID   string   `json:"agent_id,omitempty"`
	Prompt    string   `json:"prompt,omitempty"`
	Command   string   `json:"command,omitempty"`
	DependsOn []string `json:"depends_on,omitempty"`
}

// Workflow is a reusable DAG definition with optional cron schedule.
type Workflow struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	ProjectDir  string    `json:"project_dir,omitempty"`
	Nodes       []Node    `json:"nodes"`
	Schedule    *Schedule `json:"schedule,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// NodeRunState tracks the runtime state of one Node within a Run.
type NodeRunState struct {
	NodeID     string    `json:"node_id"`
	Status     string    `json:"status"`
	Output     string    `json:"output,omitempty"`
	Error      string    `json:"error,omitempty"`
	StartedAt  time.Time `json:"started_at,omitempty"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
}

// Run captures a single execution instance of a Workflow.
type Run struct {
	ID         string                  `json:"id"`
	WorkflowID string                  `json:"workflow_id"`
	Status     string                  `json:"status"` // "running" | "waiting_gate" | "completed" | "failed" | "cancelled"
	NodeStates map[string]NodeRunState `json:"node_states"`
	StartedAt  time.Time               `json:"started_at"`
	FinishedAt time.Time               `json:"finished_at,omitempty"`
}

func cloneWorkflow(wf Workflow) Workflow {
	out := wf
	if wf.Nodes != nil {
		out.Nodes = make([]Node, len(wf.Nodes))
		for i, n := range wf.Nodes {
			cp := n
			if n.DependsOn != nil {
				cp.DependsOn = append([]string(nil), n.DependsOn...)
			}
			out.Nodes[i] = cp
		}
	}
	if wf.Schedule != nil {
		sc := *wf.Schedule
		out.Schedule = &sc
	}
	return out
}

func cloneRun(r Run) Run {
	out := r
	if r.NodeStates != nil {
		out.NodeStates = make(map[string]NodeRunState, len(r.NodeStates))
		for k, v := range r.NodeStates {
			out.NodeStates[k] = v
		}
	}
	return out
}

// Templates returns built-in workflow templates that users can instantiate per project.
func Templates() []Workflow {
	return []Workflow{
		{
			ID:          "tpl-pr-review",
			Name:        "PR Review & Verify",
			Description: "Inspect diff, run test suite, gate on approval, then summarize review findings.",
			Nodes: []Node{
				{
					ID:    "diff",
					Title: "Collect Diff",
					Kind:  NodeShell,
					Command: "git status --short && git diff --stat",
				},
				{
					ID:        "review",
					Title:     "Agent Code Review",
					Kind:      NodeAgent,
					AgentID:   "claude",
					Prompt:    "Review the current repository diff for bugs, regressions, and edge cases.",
					DependsOn: []string{"diff"},
				},
				{
					ID:        "test",
					Title:     "Run Tests",
					Kind:      NodeShell,
					Command:   "go test ./...",
					DependsOn: []string{"diff"},
				},
				{
					ID:        "approve",
					Title:     "Approval Gate",
					Kind:      NodeGate,
					DependsOn: []string{"review", "test"},
				},
				{
					ID:        "summary",
					Title:     "Draft PR Summary",
					Kind:      NodeAgent,
					AgentID:   "claude",
					Prompt:    "Produce a concise PR summary including test results and review verdict.",
					DependsOn: []string{"approve"},
				},
			},
		},
		{
			ID:          "tpl-nightly-audit",
			Name:        "Nightly Repo Audit",
			Description: "Scheduled static checks, dependency audit, and report generation.",
			Schedule: &Schedule{
				Enabled:  false,
				CronExpr: "0 2 * * 1-5",
				Timezone: "UTC",
			},
			Nodes: []Node{
				{
					ID:      "vet",
					Title:   "Run go vet",
					Kind:    NodeShell,
					Command: "go vet ./...",
				},
				{
					ID:        "audit",
					Title:     "Audit Findings",
					Kind:      NodeAgent,
					AgentID:   "codex",
					Prompt:    "Analyze static check results and propose prioritized fixes.",
					DependsOn: []string{"vet"},
				},
			},
		},
		{
			ID:          "tpl-release-prep",
			Name:        "Release Preparation",
			Description: "Run tests, generate release notes, pause for human sign-off, then tag.",
			Nodes: []Node{
				{
					ID:      "tests",
					Title:   "Verify Test Suite",
					Kind:    NodeShell,
					Command: "go test -count=1 ./...",
				},
				{
					ID:        "notes",
					Title:     "Draft Release Notes",
					Kind:      NodeAgent,
					AgentID:   "claude",
					Prompt:    "Draft release notes from commits since the last tag.",
					DependsOn: []string{"tests"},
				},
				{
					ID:        "signoff",
					Title:     "Release Sign-Off",
					Kind:      NodeGate,
					DependsOn: []string{"notes"},
				},
			},
		},
		{
			ID:          "tpl-refactor-verify",
			Name:        "Refactor & Verify",
			Description: "Plan a refactor, apply changes with an agent, gate on diff review, and run tests.",
			Nodes: []Node{
				{
					ID:      "plan",
					Title:   "Plan Refactor",
					Kind:    NodeAgent,
					AgentID: "claude",
					Prompt:  "Design a minimal, safe refactor plan with clear file boundaries.",
				},
				{
					ID:        "approve-plan",
					Title:     "Approve Plan",
					Kind:      NodeGate,
					DependsOn: []string{"plan"},
				},
				{
					ID:        "apply",
					Title:     "Apply Refactor",
					Kind:      NodeAgent,
					AgentID:   "codex",
					Prompt:    "Implement the approved refactor plan and keep changes scoped.",
					DependsOn: []string{"approve-plan"},
				},
				{
					ID:        "verify",
					Title:     "Verify Build & Tests",
					Kind:      NodeShell,
					Command:   "go test ./...",
					DependsOn: []string{"apply"},
				},
			},
		},
	}
}
