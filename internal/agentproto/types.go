// Package agentproto provides Kettu-style structured coding-agent sessions over
// native stdio protocols: ACP (Agent Client Protocol JSON-RPC 2.0), Pi RPC,
// Claude Stream-JSON, and Codex App-Server.
package agentproto

import (
	"context"
	"io"
	"strings"
	"time"

	"gotta/internal/agentcli"
)

// State represents the coarse lifecycle state of a structured agent session,
// matching Gotta's semantic sidebar & overview buckets.
type State string

const (
	StateStarting State = "starting"
	StateIdle     State = "idle"
	StateWorking  State = "working"
	StateBlocked  State = "blocked"
	StateDone     State = "done"
	StateError    State = "error"
	StateExited   State = "exited"
)

// EntryKind classifies one timeline item rendered inside AgentSessionPane.
type EntryKind string

const (
	EntryUser      EntryKind = "user"
	EntryAssistant EntryKind = "assistant"
	EntryThought   EntryKind = "thought"
	EntryToolCall  EntryKind = "tool_call"
	EntryPlan      EntryKind = "plan"
	EntryApproval  EntryKind = "approval"
	EntrySystem    EntryKind = "system"
	EntryWidget    EntryKind = "widget"
	EntryActivity  EntryKind = "activity"
)

// MaxQueuedPrompts caps how many user prompts may wait in a session's local queue.
const MaxQueuedPrompts = 10

// ApprovalOption is one choice offered on a permission / confirmation prompt.
type ApprovalOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"` // "allow_once", "allow_always", "reject"
}

// QuestionOption is one selectable choice inside an interactive user question.
type QuestionOption struct {
	ID          string `json:"id,omitempty"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// UserQuestion represents one structured interactive question asked by an agent
// (e.g., Codex item/tool/requestUserInput, Claude AskUserQuestion, Pi select/input/editor).
type UserQuestion struct {
	ID           string           `json:"id"`
	Header       string           `json:"header,omitempty"`
	Question     string           `json:"question"`
	Placeholder  string           `json:"placeholder,omitempty"`
	DefaultValue string           `json:"default_value,omitempty"`
	Options      []QuestionOption `json:"options,omitempty"`
	MultiSelect  bool             `json:"multi_select,omitempty"`
	AllowOther   bool             `json:"allow_other,omitempty"`
	IsSecret     bool             `json:"is_secret,omitempty"`
	Multiline    bool             `json:"multiline,omitempty"`
}

// ApprovalRequest describes the structured metadata of a pending permission prompt.
type ApprovalRequest struct {
	ApprovalID  string           `json:"approval_id"`
	ToolName    string           `json:"tool_name,omitempty"`
	Text        string           `json:"text,omitempty"`
	ToolDetail  string           `json:"tool_detail,omitempty"`
	RiskLevel   string           `json:"risk_level,omitempty"` // "low"|"medium"|"high"|"destructive"
	Destructive bool             `json:"destructive,omitempty"`
	DiffText    string           `json:"diff_text,omitempty"`
	Command     string           `json:"command,omitempty"`
	TargetPath  string           `json:"target_path,omitempty"`
	Options     []ApprovalOption `json:"options,omitempty"`
	Questions   []UserQuestion   `json:"questions,omitempty"`
}

// PlanStep is one structured step inside an agent's live execution plan.
type PlanStep struct {
	Title  string `json:"title"`
	Status string `json:"status"` // "pending", "in_progress", "completed", "failed"
}

// SlashCommand describes one native slash command or $-mention (skill/plugin/app)
// advertised by the agent or host.
type SlashCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Hint        string `json:"hint,omitempty"`
	Kind        string `json:"kind,omitempty"`         // "host"|"agent"|"skill"|"plugin"|"app"|"extension"|"prompt"
	Prefix      string `json:"prefix,omitempty"`       // "/" (default) or "$"
	Path        string `json:"path,omitempty"`         // skill/plugin file path for structured protocol inputs
	DisplayName string `json:"display_name,omitempty"` // optional friendly display label
	ArgsHint    string `json:"args_hint,omitempty"`    // optional argument hint shown beside command
}

// ModelOption describes one model reported live by an agent protocol.
type ModelOption struct {
	ID             string   `json:"id"`
	Name           string   `json:"name,omitempty"`
	Provider       string   `json:"provider,omitempty"`
	ThinkingLevels []string `json:"thinking_levels,omitempty"`
	ContextWindow  int      `json:"context_window,omitempty"`
}

// DisplayName returns the human-friendly label for a ModelOption.
func (m ModelOption) DisplayName() string {
	if n := strings.TrimSpace(m.Name); n != "" {
		return n
	}
	return strings.TrimSpace(m.ID)
}

// ModeOption describes one execution / permission / steering mode exposed by an agent.
type ModeOption struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// DisplayName returns the human-friendly label for a ModeOption.
func (m ModeOption) DisplayName() string {
	if n := strings.TrimSpace(m.Name); n != "" {
		return n
	}
	return strings.TrimSpace(m.ID)
}

// ImageBlock captures an image returned natively by an agent protocol (ACP,
// Claude Stream-JSON, Pi RPC, Codex App-Server) or inline markdown.
type ImageBlock struct {
	Alt        string `json:"alt,omitempty"`
	MIMEType   string `json:"mime_type,omitempty"`
	DataBase64 string `json:"data_base64,omitempty"`
	Path       string `json:"path,omitempty"`
	URL        string `json:"url,omitempty"`
}

// Entry is a single timeline item inside a structured agent session.
type Entry struct {
	ID          string           `json:"id"`
	Kind        EntryKind        `json:"kind"`
	Timestamp   time.Time        `json:"timestamp"`
	Text        string           `json:"text,omitempty"`
	Images      []ImageBlock     `json:"images,omitempty"`
	ToolName    string           `json:"tool_name,omitempty"`
	ToolKind    string           `json:"tool_kind,omitempty"`
	ToolStatus  string           `json:"tool_status,omitempty"` // "running", "completed", "failed"
	ToolDetail  string           `json:"tool_detail,omitempty"`
	PlanSteps   []PlanStep       `json:"plan_steps,omitempty"`
	ApprovalID  string           `json:"approval_id,omitempty"`
	RiskLevel   string           `json:"risk_level,omitempty"` // "low"|"medium"|"high"|"destructive"
	Destructive bool             `json:"destructive,omitempty"`
	DiffText    string           `json:"diff_text,omitempty"`
	Command     string           `json:"command,omitempty"`
	TargetPath  string           `json:"target_path,omitempty"`
	Options         []ApprovalOption    `json:"options,omitempty"`
	Questions       []UserQuestion      `json:"questions,omitempty"`
	QuestionAnswers map[string][]string `json:"question_answers,omitempty"`
	Resolved        bool                `json:"resolved,omitempty"`
	ChosenLabel     string              `json:"chosen_label,omitempty"`
	Widget        *WidgetSpec      `json:"widget,omitempty"`
	Activity      *ActivityCard    `json:"activity,omitempty"`
	SubagentRunID string           `json:"subagent_run_id,omitempty"`
	TurnID        string           `json:"turn_id,omitempty"`
	Metrics       *TurnMetrics     `json:"metrics,omitempty"`
}

// ApprovalRequest projects an EntryApproval entry into an ApprovalRequest struct.
func (e Entry) ApprovalRequest() ApprovalRequest {
	return ApprovalRequest{
		ApprovalID:  e.ApprovalID,
		ToolName:    e.ToolName,
		Text:        e.Text,
		ToolDetail:  e.ToolDetail,
		RiskLevel:   e.RiskLevel,
		Destructive: e.Destructive,
		DiffText:    e.DiffText,
		Command:     e.Command,
		TargetPath:  e.TargetPath,
		Options:     append([]ApprovalOption(nil), e.Options...),
		Questions:   cloneUserQuestions(e.Questions),
	}
}

// Usage captures model and token metrics reported by the protocol.
type Usage struct {
	InputTokens      int     `json:"input_tokens,omitempty"`
	OutputTokens     int     `json:"output_tokens,omitempty"`
	ContextTokens    int     `json:"context_tokens,omitempty"`
	CacheReadTokens  int     `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int     `json:"cache_write_tokens,omitempty"`
	ContextPct       int     `json:"context_pct,omitempty"`
	CostUSD          float64 `json:"cost_usd,omitempty"`
	Model            string  `json:"model,omitempty"`
}

// SwarmMember represents one agent participating in an Antigravity /swarm.
type SwarmMember struct {
	Name           string `json:"name"`
	ConversationID string `json:"conversation_id,omitempty"`
	Role           string `json:"role,omitempty"`
	Model          string `json:"model,omitempty"`
	WorkspaceMode  string `json:"workspace_mode,omitempty"`
	Status         string `json:"status,omitempty"` // "working" | "waiting" | "stopped" | "killed"
	Task           string `json:"task,omitempty"`
	WaitSince      int    `json:"wait_since,omitempty"`
	LastReadSeq    int    `json:"last_read_seq,omitempty"`
	Killed         bool   `json:"killed,omitempty"`
}

// SwarmThread represents one high-level workstream from plan.json.
type SwarmThread struct {
	ID    string   `json:"id"`
	Title string   `json:"title"`
	Goal  string   `json:"goal,omitempty"`
	Tasks []string `json:"tasks,omitempty"`
}

// SwarmMessage represents one post on the shared swarm message board.
type SwarmMessage struct {
	Seq   int    `json:"seq"`
	Agent string `json:"agent"`
	Text  string `json:"text"`
	Time  string `json:"time,omitempty"`
	Kind  string `json:"kind,omitempty"`
}

// SwarmState is a normalized snapshot of an active Antigravity /swarm session.
type SwarmState struct {
	ID        string         `json:"id,omitempty"`
	Title     string         `json:"title,omitempty"`
	GoalTitle string         `json:"goal_title,omitempty"`
	GoalLine  string         `json:"goal_line,omitempty"`
	Backend   string         `json:"backend,omitempty"`
	CreatedAt string         `json:"created_at,omitempty"`
	Members   []SwarmMember  `json:"members,omitempty"`
	Threads   []SwarmThread  `json:"threads,omitempty"`
	Messages  []SwarmMessage `json:"messages,omitempty"`
}

func cloneSwarmState(s *SwarmState) *SwarmState {
	if s == nil {
		return nil
	}
	cp := *s
	if len(s.Members) > 0 {
		cp.Members = append([]SwarmMember(nil), s.Members...)
	}
	if len(s.Threads) > 0 {
		cp.Threads = make([]SwarmThread, len(s.Threads))
		for i, th := range s.Threads {
			cp.Threads[i] = th
			if len(th.Tasks) > 0 {
				cp.Threads[i].Tasks = append([]string(nil), th.Tasks...)
			}
		}
	}
	if len(s.Messages) > 0 {
		cp.Messages = append([]SwarmMessage(nil), s.Messages...)
	}
	return &cp
}

// QueuedPrompt is a user message waiting to be sent when the active turn finishes.
type QueuedPrompt struct {
	ID        string       `json:"id"`
	Text      string       `json:"text"`
	Images    []ImageBlock `json:"images,omitempty"`
	CreatedAt time.Time    `json:"created_at"`
}

// Snapshot is an immutable point-in-time view of a structured agent session
// safe to read directly from the UI thread without locking.
type Snapshot struct {
	AgentID           string         `json:"agent_id"`
	AgentName         string         `json:"agent_name"`
	Protocol          string         `json:"protocol"`
	TargetID          string         `json:"target_id"`
	Cwd               string         `json:"cwd"`
	SessionID         string         `json:"session_id,omitempty"`
	Title             string         `json:"title,omitempty"`
	ParentSessionID   string         `json:"parent_session_id,omitempty"`
	SessionFile       string         `json:"session_file,omitempty"`
	State             State          `json:"state"`
	Activity          string         `json:"activity,omitempty"`
	Yolo              bool           `json:"yolo,omitempty"`
	SupportsApproval  bool           `json:"supports_approval,omitempty"`
	Capabilities      Capabilities   `json:"capabilities,omitempty"`
	Mode                     string         `json:"mode,omitempty"`
	AvailableModes           []ModeOption   `json:"available_modes,omitempty"`
	PermissionMode           string         `json:"permission_mode,omitempty"`
	AvailablePermissionModes []ModeOption   `json:"available_permission_modes,omitempty"`
	FastMode          bool           `json:"fast_mode,omitempty"`
	SupportsFastMode  bool           `json:"supports_fast_mode,omitempty"`
	ThinkingLevel     string         `json:"thinking_level,omitempty"`
	AvailableThinking []string       `json:"available_thinking,omitempty"`
	AvailableModels   []ModelOption  `json:"available_models,omitempty"`
	AvailableCommands []SlashCommand `json:"available_commands,omitempty"`
	AvailableMentions []SlashCommand `json:"available_mentions,omitempty"`
	Goal              string         `json:"goal,omitempty"`
	DiffSummary       string         `json:"diff_summary,omitempty"`
	ContextWindow     int            `json:"context_window,omitempty"`
	Usage             Usage          `json:"usage,omitempty"`
	Entries           []Entry        `json:"entries"`
	QueuedPrompts     []QueuedPrompt `json:"queued_prompts,omitempty"`
	QueuePaused       bool           `json:"queue_paused,omitempty"`
	AllowAlwaysKeys   []string       `json:"allow_always_keys,omitempty"`
	Artifacts         []Artifact     `json:"artifacts,omitempty"`
	PendingApproval   *Entry         `json:"pending_approval,omitempty"`
	SharedState       map[string]any `json:"shared_state,omitempty"`
	StateVersion      int            `json:"state_version,omitempty"`
	StateChanges      []StateChange     `json:"state_changes,omitempty"`
	ClientStatePatch  []JSONPatchOp     `json:"client_state_patch,omitempty"`
	SideThreads       []SideThreadState `json:"side_threads,omitempty"`
	Swarm             *SwarmState       `json:"swarm,omitempty"`
	Err               string            `json:"err,omitempty"`
	StartedAt         time.Time    `json:"started_at"`
	TurnStartedAt     time.Time    `json:"turn_started_at,omitempty"`
	LastCacheWriteAt  time.Time    `json:"last_cache_write_at,omitempty"`
	CacheTTLSeconds   int          `json:"cache_ttl_seconds,omitempty"`
	CompactionCount   int          `json:"compaction_count,omitempty"`
	LastCompactedAt   time.Time    `json:"last_compacted_at,omitempty"`
	Metrics           *TurnMetrics `json:"metrics,omitempty"`
	PromptSuggestion  string       `json:"prompt_suggestion,omitempty"`
}

// EffectiveCapabilities returns the normalized feature capabilities for this
// snapshot, resolving explicit Capabilities, registered ProtocolSpec defaults,
// and legacy SupportsApproval/SupportsFastMode fields consistently.
func (s Snapshot) EffectiveCapabilities() Capabilities {
	var caps Capabilities
	if !s.Capabilities.isZero() {
		caps = s.Capabilities
	} else {
		caps = Capabilities{
			Permission:      PermissionToggle,
			Models:          true,
			Thinking:        true,
			Modes:           true,
			MultimodalImage: true,
			Compact:         true,
			Clear:           true,
			Resume:          true,
		}
		if spec, ok := LookupProtocol(s.Protocol); ok {
			caps = spec.Capabilities
		}
		if s.SupportsFastMode {
			caps.FastMode = true
		}
		if !s.SupportsApproval && s.Capabilities.isZero() {
			if _, ok := LookupProtocol(s.Protocol); !ok {
				caps.Permission = PermissionToggle
			}
		}
	}
	if caps.Permission == PermissionToggle && modesIncludePermission(s.AvailableModes) {
		caps.Permission = PermissionUnifiedMode
	}
	return caps
}

func modesIncludePermission(modes []ModeOption) bool {
	for _, m := range modes {
		id := strings.ToLower(strings.TrimSpace(m.ID))
		nm := strings.ToLower(strings.TrimSpace(m.Name))
		switch id {
		case "auto", "accept_edits", "acceptedits", "dontask", "dont_ask", "bypasspermissions", "bypass_permissions", "full-auto", "yolo", "turbo", "always-proceed", "on-request":
			return true
		}
		if strings.Contains(nm, "accept edit") || strings.Contains(nm, "bypass") || strings.Contains(nm, "full access") || strings.Contains(nm, "full auto") {
			return true
		}
	}
	return false
}

// EffectiveContextUsage returns (usedTokens, contextWindow, percent) derived
// from the best available context occupancy and cumulative usage signals.
func (s Snapshot) EffectiveContextUsage() (used, window, pct int) {
	window = s.ContextWindow
	used = s.Usage.ContextTokens
	if used <= 0 {
		used = s.Usage.InputTokens
	}
	pct = s.Usage.ContextPct
	if pct <= 0 && window > 0 && used > 0 {
		pct = used * 100 / window
		if pct > 100 {
			pct = 100
		}
	}
	if pct > 100 {
		pct = 100
	} else if pct < 0 {
		pct = 0
	}
	return used, window, pct
}

// ActivityOrApproval returns the most urgent concise status line for sidebars
// and the Overview dashboard.
func (s Snapshot) ActivityOrApproval() string {
	if s.PendingApproval != nil && !s.PendingApproval.Resolved {
		if t := strings.TrimSpace(s.PendingApproval.Text); t != "" {
			return t
		}
		if t := strings.TrimSpace(s.PendingApproval.ToolName); t != "" {
			return t
		}
	}
	if a := strings.TrimSpace(s.Activity); a != "" {
		return a
	}
	if e := strings.TrimSpace(s.Err); e != "" {
		return e
	}
	return ""
}

// SSHExecStarter starts a long-lived remote stdio command over a multiplexed SSH session.
type SSHExecStarter interface {
	StartExec(script string) (stdin io.WriteCloser, stdout, stderr io.Reader, wait func() error, closeFn func() error, err error)
}

// SessionOpts configures launching or attaching a structured agent session.
type SessionOpts struct {
	Agent           agentcli.Preset
	BinaryPath      string
	TargetID        string // "local", "wsl:<distro>", "ssh:<host>"
	Cwd             string
	Yolo            bool
	InitialPrompt   string
	InitialTitle    string
	ResumeSessionID string
	ParentSessionID string
	ContinueLatest  bool
	Model           string
	ThinkingLevel   string
	PriorEntries    []Entry          // carried timeline when switching agents mid-session
	HandoffContext  string           // structured transcript prepended transparently on first prompt
	HandoffNotice   string
	SSHStarter      SSHExecStarter   // optional multiplexed SSH client for ssh:* targets
	MCPServers      []map[string]any // optional MCP server entries for ACP session/new
	ClaudeMCPConfig string           // optional temp file path for claude --mcp-config
	ExtraEnv        []string         // optional KEY=VALUE env pairs (e.g. GOTTA_MCP_URL/TOKEN)
}

// Event is an internal normalized wire event emitted by a protocol Driver.
type Event struct {
	Kind             string
	State            State
	Text             string
	Cwd              string
	TurnID           string
	SessionID        string
	SessionFile      string
	Title            string
	TitleAuthoritative bool
	Model            string
	Models           []ModelOption
	Mode             string
	Modes            []ModeOption
	PermissionMode   string
	PermissionModes  []ModeOption
	FastMode         *bool
	SupportsFastMode *bool
	SupportsApproval *bool
	Capabilities     *Capabilities
	ThinkingLevel    string
	ThinkingLevels   []string
	ResetThinking    bool
	Entries          []Entry
	Swarm            *SwarmState
	ContextWindow    int
	ToolID           string
	ToolName         string
	ToolKind         string
	ToolStatus       string
	ToolDetail       string
	PlanSteps        []PlanStep
	ApprovalID       string
	RiskLevel        string
	Destructive      bool
	DiffText         string
	Command          string
	TargetPath       string
	Options          []ApprovalOption
	Questions        []UserQuestion
	Usage             *Usage
	UsagePerTurn      bool  // true when Usage holds per-step/per-turn deltas rather than cumulative session totals
	UsageCacheInInput bool  // true when Usage.InputTokens already includes CacheReadTokens (OpenAI/Codex convention)
	CacheTTLSeconds   int   // optional prompt cache TTL override (e.g. 300 for 5m, 3600 for 1h)
	APIDurationMs     int64 // optional provider-reported API duration (e.g. Claude duration_api_ms)
	TurnDurationMs    int64 // optional provider-reported wall duration (e.g. Claude duration_ms)
	PromptSuggestion string
	Commands         []SlashCommand
	Mentions         []SlashCommand
	Activity         *ActivityCard
	Goal             string
	HasGoal          bool
	Image            *ImageBlock
	Err              string
}

// Driver translates between one wire protocol (ACP, Pi RPC, Claude Stream,
// Codex App-Server) and normalized agentproto Events.
type Driver interface {
	Name() string
	Start(ctx context.Context, tr Transport, opts SessionOpts, emit func(Event)) error
	SendPrompt(ctx context.Context, text string) error
	RespondApproval(ctx context.Context, approvalID, optionID string, allow bool) error
	Cancel(ctx context.Context) error
	Close() error
}

// QuestionDriver is an optional interface implemented by drivers that natively
// handle multi-question / free-text interactive prompts from the agent.
type QuestionDriver interface {
	RespondQuestions(ctx context.Context, approvalID string, answers map[string][]string, submitted bool) error
}

// CommandDriver is an optional interface implemented by structured protocol
// drivers supporting live model, thinking, compaction, session reset, and YOLO toggles.
type CommandDriver interface {
	SetYolo(enabled bool)
	SetModel(ctx context.Context, model string) error
	SetThinking(ctx context.Context, level string) error
	Compact(ctx context.Context) error
	ClearSession(ctx context.Context) error
}

// ModeDriver is an optional interface implemented by drivers that support
// execution/permission/collaboration mode switching and/or Fast speed tier.
type ModeDriver interface {
	SetMode(ctx context.Context, mode string) error
	SetFastMode(ctx context.Context, enabled bool) error
}

// MultimodalDriver is an optional interface implemented by drivers supporting
// structured image blocks alongside user prompt text.
type MultimodalDriver interface {
	SendPromptWithImages(ctx context.Context, text string, images []ImageBlock) error
}

// SteerDriver is an optional interface implemented by drivers that support
// injecting a steering message into an active turn (e.g. Pi RPC "steer").
type SteerDriver interface {
	SendSteer(ctx context.Context, text string, images []ImageBlock) error
}

// SessionLister is an optional interface implemented by drivers that can query
// resumable sessions directly from the agent runtime (e.g. ACP session/list, Codex thread/list).
type SessionLister interface {
	ListSessions(ctx context.Context) ([]SavedSession, error)
}

// ForkDriver is an optional interface implemented by drivers supporting native
// conversation branching (e.g. Codex thread/fork, ACP session/fork).
type ForkDriver interface {
	ForkSession(ctx context.Context, lastTurnID string, ephemeral bool) (newSessionID string, err error)
}

// SideQuestionDriver is an optional interface for ephemeral /btw side questions
// that run on a forked/isolated context without polluting the main timeline.
type SideQuestionDriver interface {
	AskSideQuestion(ctx context.Context, question string, onDelta func(string)) (string, error)
}

// SideThreadDriver is an optional interface for persistent multi-turn /btw side
// conversations that keep an isolated forked thread open until closed.
type SideThreadDriver interface {
	OpenSideThread(ctx context.Context) (threadID string, err error)
	SendSideTurn(ctx context.Context, threadID, text string, onDelta func(string)) (string, error)
	CloseSideThread(ctx context.Context, threadID string)
}

// SubagentDriver is an optional interface for inspecting a subagent's real
// conversation transcript and/or sending direct follow-up turns to it.
type SubagentDriver interface {
	ReadSubagentThread(ctx context.Context, threadID string) ([]SideMessage, error)
	SendSubagentTurn(ctx context.Context, threadID, text string, onDelta func(string)) (string, error)
}

// ReviewDriver is an optional interface for native code review turns (e.g. Codex review/start).
type ReviewDriver interface {
	StartReview(ctx context.Context, target string) error
}

// GoalDriver is an optional interface for thread-level objective tracking (e.g. Codex thread/goal/*).
// GoalDriver is an optional interface for managing persistent session goals.
type GoalDriver interface {
	SetGoal(ctx context.Context, objective string) error
	ClearGoal(ctx context.Context) error
	GetGoal(ctx context.Context) (string, error)
}

// PermissionModeDriver is an optional interface implemented by drivers that
// expose an independent runtime permission mode selector (e.g. MiniMax Code
// ACP `_permission` configOption: default / acceptEdits / bypassPermissions /
// auto / off).
type PermissionModeDriver interface {
	SetPermissionMode(ctx context.Context, mode string) error
}

// RevertDriver is an optional interface for reverting the latest turn (e.g. Codex thread/revert).
type RevertDriver interface {
	RevertTurn(ctx context.Context, beforeTurnID string) error
}

// ShellDriver is an optional interface for running shell commands via the agent thread.
type ShellDriver interface {
	RunShellCommand(ctx context.Context, command string) (string, error)
}

// RenameDriver is an optional interface for renaming the active thread/session.
type RenameDriver interface {
	RenameSession(ctx context.Context, title string) error
}

// RefreshCatalogDriver is an optional interface for refreshing live skills/plugins/apps.
type RefreshCatalogDriver interface {
	RefreshCatalog(ctx context.Context) error
}

// BuildStructuredCommand constructs the CLI argv for launching opts.Agent in its
// structured protocol mode using any registered ProtocolSpec custom builder or
// declarative Preset.StructuredFlags.
func BuildStructuredCommand(opts SessionOpts) []string {
	if spec, ok := LookupProtocol(opts.Agent.StructuredMode); ok && spec.BuildArgv != nil {
		if argv := spec.BuildArgv(opts); len(argv) > 0 {
			return argv
		}
	}
	exe := strings.TrimSpace(opts.BinaryPath)
	if exe == "" && len(opts.Agent.Binaries) > 0 {
		exe = opts.Agent.Binaries[0]
	}
	argv := []string{exe}
	argv = append(argv, opts.Agent.StructuredArgs...)

	sf := opts.Agent.StructuredFlags
	if opts.Agent.StructuredYolo && opts.Yolo && len(opts.Agent.YoloArgs) > 0 {
		argv = append(argv, opts.Agent.YoloArgs...)
	}
	if rid := strings.TrimSpace(opts.ResumeSessionID); rid != "" && len(sf.ResumeFlag) > 0 {
		argv = append(argv, sf.ResumeFlag...)
		argv = append(argv, rid)
	} else if opts.ContinueLatest && len(sf.ContinueArgs) > 0 {
		argv = append(argv, sf.ContinueArgs...)
	}
	if mdl := strings.TrimSpace(opts.Model); mdl != "" && sf.ModelFlag != "" {
		argv = append(argv, sf.ModelFlag, mdl)
	}
	if th := strings.TrimSpace(opts.ThinkingLevel); th != "" && sf.ThinkingFlag != "" {
		argv = append(argv, sf.ThinkingFlag, th)
	}
	if cfg := strings.TrimSpace(opts.ClaudeMCPConfig); cfg != "" && sf.MCPConfigFlag != "" {
		argv = append(argv, sf.MCPConfigFlag, cfg)
	}
	return argv
}
