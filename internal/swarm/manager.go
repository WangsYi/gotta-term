package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/mcphub"
)

// BoardMessage is a single post on a Swarm's shared message board.
type BoardMessage struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	From      string    `json:"from"`
	To        string    `json:"to,omitempty"` // "" = @all broadcast
	Body      string    `json:"body"`
	Kind      string    `json:"kind"` // "brief" | "chat" | "status" | "error"
}

// SpawnReq configures adding a worker to an existing Swarm.
type SpawnReq struct {
	Name       string `json:"name"`
	Role       string `json:"role"`
	AgentID    string `json:"agent_id"`
	BinaryPath string `json:"binary_path,omitempty"`
	Brief      string `json:"brief"`
	Worktree   bool   `json:"worktree"`
	Yolo       bool   `json:"yolo"`
}

// MemberSnapshot is a UI-safe immutable snapshot of one Swarm worker.
type MemberSnapshot struct {
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	Role           string           `json:"role"`
	AgentID        string           `json:"agent_id"`
	AgentName      string           `json:"agent_name"`
	Protocol       string           `json:"protocol"`
	TargetID       string           `json:"target_id"`
	Cwd            string           `json:"cwd"`
	WorktreeBranch string           `json:"worktree_branch,omitempty"`
	Brief          string           `json:"brief"`
	State          agentproto.State `json:"state"`
	Activity       string           `json:"activity,omitempty"`
}

// SwarmSnapshot is a UI-safe immutable snapshot of a Swarm room.
type SwarmSnapshot struct {
	ID           string           `json:"id"`
	Goal         string           `json:"goal"`
	RepoDir      string           `json:"repo_dir"`
	TargetID     string           `json:"target_id"`
	UseWorktrees bool             `json:"use_worktrees"`
	CreatedAt    time.Time        `json:"created_at"`
	Members      []MemberSnapshot `json:"members"`
	Messages     []BoardMessage   `json:"messages"`
}

type member struct {
	id             string
	name           string
	role           string
	agentID        string
	agentName      string
	protocol       string
	targetID       string
	cwd            string
	worktreePath   string
	worktreeBranch string
	brief          string
	state          agentproto.State
	activity       string
	sess           *agentproto.Session
	lastReported   agentproto.State
	lastReplyLen   int
}

type swarmRoom struct {
	id           string
	goal         string
	repoDir      string
	targetID     string
	useWorktrees bool
	createdAt    time.Time
	members      []*member
	messages     []BoardMessage
}

// Manager owns active Multi-Agent Swarms and exposes them to the UI and Loopback MCP.
type Manager struct {
	mu      sync.RWMutex
	hub     *mcphub.Server
	swarms  map[string]*swarmRoom
	order   []string
	nextSeq atomic.Int64
	onChg   []func()
}

// NewManager constructs a Swarm Manager optionally wired to hub for MCP injection.
func NewManager(hub *mcphub.Server) *Manager {
	return &Manager{
		hub:    hub,
		swarms: map[string]*swarmRoom{},
	}
}

// OnChange subscribes to swarm state or message-board updates.
func (m *Manager) OnChange(fn func()) {
	if m == nil || fn == nil {
		return
	}
	m.mu.Lock()
	m.onChg = append(m.onChg, fn)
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

func (m *Manager) nextID(prefix string) string {
	n := m.nextSeq.Add(1)
	return fmt.Sprintf("%s-%d", prefix, n)
}

// CreateSwarm creates a new Swarm room for goal rooted in repoDir/targetID.
func (m *Manager) CreateSwarm(goal, repoDir, targetID string, useWorktrees bool) SwarmSnapshot {
	goal = strings.TrimSpace(goal)
	if goal == "" {
		goal = "Multi-Agent Swarm"
	}
	if strings.TrimSpace(targetID) == "" {
		targetID = "local"
	}
	id := m.nextID("sw")
	rm := &swarmRoom{
		id:           id,
		goal:         goal,
		repoDir:      strings.TrimSpace(repoDir),
		targetID:     targetID,
		useWorktrees: useWorktrees,
		createdAt:    time.Now(),
		messages: []BoardMessage{
			{
				ID:        m.nextID("msg"),
				Timestamp: time.Now(),
				From:      "coordinator",
				Body:      "Swarm initialized: " + goal,
				Kind:      "status",
			},
		},
	}
	m.mu.Lock()
	m.swarms[id] = rm
	m.order = append(m.order, id)
	snap := snapshotRoomLocked(rm)
	m.mu.Unlock()
	m.notify()
	return snap
}

// ListSnapshots returns all active Swarm snapshots in creation order.
func (m *Manager) ListSnapshots() []SwarmSnapshot {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]SwarmSnapshot, 0, len(m.order))
	for _, id := range m.order {
		if rm, ok := m.swarms[id]; ok {
			out = append(out, snapshotRoomLocked(rm))
		}
	}
	return out
}

// GetSnapshot returns a snapshot for swarmID.
func (m *Manager) GetSnapshot(swarmID string) (SwarmSnapshot, bool) {
	if m == nil {
		return SwarmSnapshot{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	rm, ok := m.swarms[swarmID]
	if !ok {
		return SwarmSnapshot{}, false
	}
	return snapshotRoomLocked(rm), true
}

// ActiveWorkerCount returns the total number of workers in starting/working/blocked state.
func (m *Manager) ActiveWorkerCount() int {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cnt := 0
	for _, rm := range m.swarms {
		for _, mb := range rm.members {
			switch mb.state {
			case agentproto.StateStarting, agentproto.StateWorking, agentproto.StateBlocked:
				cnt++
			}
		}
	}
	return cnt
}

// MemberSession returns the live agentproto.Session backing a Swarm member, if any.
func (m *Manager) MemberSession(swarmID, name string) *agentproto.Session {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	rm, ok := m.swarms[swarmID]
	if !ok {
		return nil
	}
	for _, mb := range rm.members {
		if strings.EqualFold(mb.name, name) {
			return mb.sess
		}
	}
	return nil
}

// SpawnMember starts a live structured coding agent worker in swarmID.
func (m *Manager) SpawnMember(ctx context.Context, swarmID string, req SpawnReq) (MemberSnapshot, error) {
	return m.spawnMember(ctx, swarmID, req, nil)
}

// SpawnMemberWithTransport starts a worker over an explicit Transport (for tests).
func (m *Manager) SpawnMemberWithTransport(ctx context.Context, swarmID string, req SpawnReq, tr agentproto.Transport) (MemberSnapshot, error) {
	return m.spawnMember(ctx, swarmID, req, tr)
}

func (m *Manager) spawnMember(ctx context.Context, swarmID string, req SpawnReq, explicitTr agentproto.Transport) (MemberSnapshot, error) {
	m.mu.RLock()
	rm, ok := m.swarms[swarmID]
	if !ok {
		m.mu.RUnlock()
		return MemberSnapshot{}, fmt.Errorf("swarm %q not found", swarmID)
	}
	repoDir := rm.repoDir
	targetID := rm.targetID
	useWT := rm.useWorktrees || req.Worktree
	memberCount := len(rm.members)
	goal := rm.goal
	m.mu.RUnlock()

	agentID := strings.ToLower(strings.TrimSpace(req.AgentID))
	if agentID == "" {
		agentID = "claude"
	}
	preset, found := agentcli.FindPreset(agentID)
	if !found || !preset.SupportsStructured() {
		return MemberSnapshot{}, fmt.Errorf("agent %q does not support structured mode", agentID)
	}

	binPath := strings.TrimSpace(req.BinaryPath)
	if explicitTr == nil && targetID == "local" && binPath == "" {
		det, _ := agentcli.ResolvePreset(preset.ID)
		if !det.Installed {
			return MemberSnapshot{}, fmt.Errorf("%s not installed", preset.Name)
		}
		binPath = det.Path
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = fmt.Sprintf("worker-%d", memberCount+1)
	}
	role := strings.TrimSpace(req.Role)
	if role == "" {
		role = preset.Name
	}

	cwd := repoDir
	var wtPath, wtBranch string
	if useWT && targetID == "local" && IsGitRepo(repoDir) {
		if p, b, err := CreateWorktree(repoDir, swarmID, name); err == nil {
			wtPath, wtBranch, cwd = p, b, p
		}
	}

	var mcpServers []map[string]any
	var claudeCfg string
	var extraEnv []string
	if m.hub != nil {
		mcpServers = m.hub.ACPMCPServers()
		if cfgPath, err := m.hub.WriteClaudeMCPConfig(); err == nil {
			claudeCfg = cfgPath
		}
		extraEnv = append(m.hub.EnvVars(),
			"GOTTA_SWARM_ID="+swarmID,
			"GOTTA_SWARM_MEMBER="+name,
		)
	}

	initialPrompt := strings.TrimSpace(req.Brief)
	if initialPrompt != "" {
		initialPrompt = fmt.Sprintf("[Gotta Swarm %s | Goal: %s | Your role: %s (@%s)]\n%s",
			swarmID, goal, role, name, initialPrompt)
	}

	opts := agentproto.SessionOpts{
		Agent:           preset,
		BinaryPath:      binPath,
		TargetID:        targetID,
		Cwd:             cwd,
		Yolo:            req.Yolo,
		InitialPrompt:   initialPrompt,
		MCPServers:      mcpServers,
		ClaudeMCPConfig: claudeCfg,
		ExtraEnv:        extraEnv,
	}

	var sess *agentproto.Session
	var err error
	if explicitTr != nil {
		sess, err = agentproto.NewSessionWithTransport(ctx, explicitTr, opts)
	} else {
		sess, err = agentproto.NewSession(ctx, opts)
	}
	if err != nil {
		if wtPath != "" {
			_ = RemoveWorktree(repoDir, wtPath)
		}
		return MemberSnapshot{}, err
	}

	snap := sess.Snapshot()
	mb := &member{
		id:             m.nextID("mb"),
		name:           name,
		role:           role,
		agentID:        preset.ID,
		agentName:      preset.Name,
		protocol:       preset.ProtocolBadge(),
		targetID:       targetID,
		cwd:            cwd,
		worktreePath:   wtPath,
		worktreeBranch: wtBranch,
		brief:          strings.TrimSpace(req.Brief),
		state:          snap.State,
		activity:       snap.ActivityOrApproval(),
		sess:           sess,
	}

	m.mu.Lock()
	rm.members = append(rm.members, mb)
	if strings.TrimSpace(req.Brief) != "" {
		rm.messages = append(rm.messages, BoardMessage{
			ID:        m.nextID("msg"),
			Timestamp: time.Now(),
			From:      "coordinator",
			To:        name,
			Body:      fmt.Sprintf("@%s (%s): %s", name, preset.Name, strings.TrimSpace(req.Brief)),
			Kind:      "brief",
		})
	}
	ms := memberSnapshotLocked(mb)
	m.mu.Unlock()
	m.notify()

	sess.OnChange(func() {
		s := sess.Snapshot()
		m.mu.Lock()
		mb.state = s.State
		mb.activity = s.ActivityOrApproval()
		if (s.State == agentproto.StateDone || s.State == agentproto.StateError) && mb.lastReported != s.State {
			mb.lastReported = s.State
			note := latestAssistantSummary(s.Entries)
			if note == "" && s.Err != "" {
				note = s.Err
			}
			if note != "" {
				rm.messages = append(rm.messages, BoardMessage{
					ID:        m.nextID("msg"),
					Timestamp: time.Now(),
					From:      mb.name,
					Body:      note,
					Kind:      "status",
				})
			}
		}
		m.mu.Unlock()
		m.notify()
	})
	return ms, nil
}

// PostMessage appends a board message and forwards it to any @mentioned or
// explicitly targeted live worker sessions.
func (m *Manager) PostMessage(swarmID, from, to, body string) error {
	body = strings.TrimSpace(body)
	if body == "" {
		return nil
	}
	if strings.TrimSpace(from) == "" {
		from = "user"
	}

	var targets []*agentproto.Session
	m.mu.Lock()
	rm, ok := m.swarms[swarmID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("swarm %q not found", swarmID)
	}
	rm.messages = append(rm.messages, BoardMessage{
		ID:        m.nextID("msg"),
		Timestamp: time.Now(),
		From:      from,
		To:        to,
		Body:      body,
		Kind:      "chat",
	})
	lowerBody := strings.ToLower(body)
	for _, mb := range rm.members {
		if mb.sess == nil || mb.sess.Exited() {
			continue
		}
		if to != "" && strings.EqualFold(to, mb.name) {
			targets = append(targets, mb.sess)
			continue
		}
		if to == "" && (strings.Contains(lowerBody, "@"+strings.ToLower(mb.name)) || strings.Contains(lowerBody, "@all")) {
			targets = append(targets, mb.sess)
		}
	}
	m.mu.Unlock()
	m.notify()

	if len(targets) > 0 {
		msgPrompt := fmt.Sprintf("[Swarm Board from %s]: %s", from, body)
		for _, sess := range targets {
			s := sess
			go func() {
				_ = s.SendPrompt(context.Background(), msgPrompt)
			}()
		}
	}
	return nil
}

// StopMember terminates a worker's live session and cleans up its worktree if empty.
func (m *Manager) StopMember(swarmID, name string) error {
	m.mu.Lock()
	rm, ok := m.swarms[swarmID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("swarm %q not found", swarmID)
	}
	var sess *agentproto.Session
	var found bool
	for _, mb := range rm.members {
		if strings.EqualFold(mb.name, name) {
			sess = mb.sess
			mb.state = agentproto.StateExited
			mb.activity = "stopped"
			found = true
			break
		}
	}
	if found {
		rm.messages = append(rm.messages, BoardMessage{
			ID:        m.nextID("msg"),
			Timestamp: time.Now(),
			From:      "coordinator",
			Body:      fmt.Sprintf("Stopped @%s", name),
			Kind:      "status",
		})
	}
	m.mu.Unlock()
	if sess != nil {
		sess.Close()
	}
	m.notify()
	return nil
}

// Close shuts down every live worker session owned by the Manager.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	var sessions []*agentproto.Session
	for _, rm := range m.swarms {
		for _, mb := range rm.members {
			if mb.sess != nil {
				sessions = append(sessions, mb.sess)
			}
		}
	}
	m.mu.Unlock()
	for _, s := range sessions {
		s.Close()
	}
}

// SeedDemo ensures at least one rich Swarm exists in memory for scene capture & tests.
func (m *Manager) SeedDemo() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	if len(m.order) > 0 {
		id := m.order[0]
		m.mu.Unlock()
		return id
	}
	id := m.nextID("sw")
	rm := &swarmRoom{
		id:           id,
		goal:         "Refactor Auth & Verify Integration Tests",
		repoDir:      `E:\work\warp-go`,
		targetID:     "local",
		useWorktrees: true,
		createdAt:    time.Now().Add(-3 * time.Minute),
		members: []*member{
			{
				id:             "mb-demo-1",
				name:           "architect",
				role:           "Planner & Review",
				agentID:        "claude",
				agentName:      "Claude Code",
				protocol:       "Stream JSON",
				targetID:       "local",
				cwd:            `E:\work\warp-go`,
				worktreeBranch: "main",
				brief:          "Split token validation and assign backend + verifier tasks.",
				state:          agentproto.StateDone,
				activity:       "Assigned 2 slices via MCP swarm_spawn",
				sess: agentproto.NewDemoSession(agentproto.Snapshot{
					AgentID:   "claude",
					AgentName: "Claude Code",
					Protocol:  "claude-stream",
					TargetID:  "local",
					Cwd:       `E:\work\warp-go`,
					State:     agentproto.StateDone,
					Entries: []agentproto.Entry{
						{ID: "a1", Kind: agentproto.EntryAssistant, Text: "Split auth refactor into `backend-api` and `test-runner` slices."},
					},
				}),
			},
			{
				id:             "mb-demo-2",
				name:           "backend",
				role:           "API Implementation",
				agentID:        "codex",
				agentName:      "Codex CLI",
				protocol:       "Codex RPC",
				targetID:       "local",
				cwd:            `E:\work\warp-go\.gotta-worktrees\sw-1\backend`,
				worktreeBranch: "gotta/swarm-sw-1-backend",
				brief:          "Implement Bearer token middleware in isolated worktree.",
				state:          agentproto.StateWorking,
				activity:       "Editing internal/mcphub/server.go",
				sess: agentproto.NewDemoSession(agentproto.Snapshot{
					AgentID:   "codex",
					AgentName: "Codex CLI",
					Protocol:  "codex-rpc",
					TargetID:  "local",
					Cwd:       `E:\work\warp-go\.gotta-worktrees\sw-1\backend`,
					State:     agentproto.StateWorking,
					Activity:  "Editing internal/mcphub/server.go",
				}),
			},
			{
				id:             "mb-demo-3",
				name:           "verifier",
				role:           "QA & Verification",
				agentID:        "agy",
				agentName:      "Antigravity (agy)",
				protocol:       "ACP",
				targetID:       "local",
				cwd:            `E:\work\warp-go\.gotta-worktrees\sw-1\verifier`,
				worktreeBranch: "gotta/swarm-sw-1-verifier",
				brief:          "Run go test -race and report coverage back to board.",
				state:          agentproto.StateBlocked,
				activity:       "Run `go test -race ./internal/mcphub`?",
				sess: agentproto.NewDemoSession(agentproto.Snapshot{
					AgentID:   "agy",
					AgentName: "Antigravity (agy)",
					Protocol:  "acp",
					TargetID:  "local",
					Cwd:       `E:\work\warp-go\.gotta-worktrees\sw-1\verifier`,
					State:     agentproto.StateBlocked,
					Activity:  "Run `go test -race ./internal/mcphub`?",
				}),
			},
		},
		messages: []BoardMessage{
			{ID: "dm-1", Timestamp: time.Now().Add(-150 * time.Second), From: "coordinator", Body: "Swarm initialized: Refactor Auth & Verify Integration Tests", Kind: "status"},
			{ID: "dm-2", Timestamp: time.Now().Add(-110 * time.Second), From: "architect", To: "backend", Body: "@backend Implement Bearer token validation in isolated worktree `gotta/swarm-sw-1-backend`.", Kind: "brief"},
			{ID: "dm-3", Timestamp: time.Now().Add(-55 * time.Second), From: "backend", Body: "Bearer verification & 401 handler implemented cleanly. Passing off to @verifier.", Kind: "status"},
			{ID: "dm-4", Timestamp: time.Now().Add(-12 * time.Second), From: "verifier", Body: "Waiting user permission to run `go test -race ./internal/mcphub`.", Kind: "status"},
		},
	}
	m.swarms[id] = rm
	m.order = append(m.order, id)
	m.mu.Unlock()
	m.notify()
	return id
}

// RegisterMCPTools registers Gotta's Swarm orchestration tools onto hub so any
// connected coding agent (Claude, Codex, Pi, agy, Gemini...) can spawn and coordinate peers.
func (m *Manager) RegisterMCPTools(hub *mcphub.Server) {
	if m == nil || hub == nil {
		return
	}
	hub.RegisterTool(mcphub.ToolDef{
		Name:        "swarm_create",
		Description: "Create a new multi-agent Swarm room with optional Git worktree isolation.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"goal":          map[string]any{"type": "string"},
				"repo_dir":      map[string]any{"type": "string"},
				"target_id":     map[string]any{"type": "string"},
				"use_worktrees": map[string]any{"type": "boolean"},
			},
			"required": []string{"goal"},
		},
	}, func(ctx context.Context, args map[string]any) (string, error) {
		goal, _ := args["goal"].(string)
		repoDir, _ := args["repo_dir"].(string)
		targetID, _ := args["target_id"].(string)
		wt, _ := args["use_worktrees"].(bool)
		snap := m.CreateSwarm(goal, repoDir, targetID, wt)
		b, _ := json.MarshalIndent(snap, "", "  ")
		return string(b), nil
	})

	hub.RegisterTool(mcphub.ToolDef{
		Name:        "swarm_spawn",
		Description: "Spawn a coding agent worker (claude, codex, agy, pi, gemini, opencode, kimi, qwen...) into a Swarm.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"swarm_id": map[string]any{"type": "string"},
				"name":     map[string]any{"type": "string"},
				"role":     map[string]any{"type": "string"},
				"agent_id": map[string]any{"type": "string"},
				"brief":    map[string]any{"type": "string"},
				"worktree": map[string]any{"type": "boolean"},
				"yolo":     map[string]any{"type": "boolean"},
			},
			"required": []string{"swarm_id", "agent_id", "brief"},
		},
	}, func(ctx context.Context, args map[string]any) (string, error) {
		swID, _ := args["swarm_id"].(string)
		name, _ := args["name"].(string)
		role, _ := args["role"].(string)
		agID, _ := args["agent_id"].(string)
		brief, _ := args["brief"].(string)
		wt, _ := args["worktree"].(bool)
		yolo, _ := args["yolo"].(bool)
		ms, err := m.SpawnMember(ctx, swID, SpawnReq{
			Name:     name,
			Role:     role,
			AgentID:  agID,
			Brief:    brief,
			Worktree: wt,
			Yolo:     yolo,
		})
		if err != nil {
			return "", err
		}
		b, _ := json.MarshalIndent(ms, "", "  ")
		return string(b), nil
	})

	hub.RegisterTool(mcphub.ToolDef{
		Name:        "swarm_post",
		Description: "Post a message on the Swarm board, optionally targeting @member_name.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"swarm_id": map[string]any{"type": "string"},
				"from":     map[string]any{"type": "string"},
				"to":       map[string]any{"type": "string"},
				"body":     map[string]any{"type": "string"},
			},
			"required": []string{"swarm_id", "body"},
		},
	}, func(ctx context.Context, args map[string]any) (string, error) {
		swID, _ := args["swarm_id"].(string)
		from, _ := args["from"].(string)
		to, _ := args["to"].(string)
		body, _ := args["body"].(string)
		if err := m.PostMessage(swID, from, to, body); err != nil {
			return "", err
		}
		return "ok", nil
	})

	hub.RegisterTool(mcphub.ToolDef{
		Name:        "swarm_status",
		Description: "Inspect Swarm members, worktree branches, and board messages.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"swarm_id": map[string]any{"type": "string"},
			},
		},
	}, func(ctx context.Context, args map[string]any) (string, error) {
		swID, _ := args["swarm_id"].(string)
		if swID != "" {
			sn, ok := m.GetSnapshot(swID)
			if !ok {
				return "", fmt.Errorf("swarm %q not found", swID)
			}
			b, _ := json.MarshalIndent(sn, "", "  ")
			return string(b), nil
		}
		b, _ := json.MarshalIndent(m.ListSnapshots(), "", "  ")
		return string(b), nil
	})

	hub.RegisterTool(mcphub.ToolDef{
		Name:        "swarm_stop",
		Description: "Stop a Swarm worker by name.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"swarm_id": map[string]any{"type": "string"},
				"name":     map[string]any{"type": "string"},
			},
			"required": []string{"swarm_id", "name"},
		},
	}, func(ctx context.Context, args map[string]any) (string, error) {
		swID, _ := args["swarm_id"].(string)
		name, _ := args["name"].(string)
		if err := m.StopMember(swID, name); err != nil {
			return "", err
		}
		return "stopped", nil
	})
}

func snapshotRoomLocked(rm *swarmRoom) SwarmSnapshot {
	ms := make([]MemberSnapshot, 0, len(rm.members))
	for _, mb := range rm.members {
		ms = append(ms, memberSnapshotLocked(mb))
	}
	msgs := make([]BoardMessage, len(rm.messages))
	copy(msgs, rm.messages)
	return SwarmSnapshot{
		ID:           rm.id,
		Goal:         rm.goal,
		RepoDir:      rm.repoDir,
		TargetID:     rm.targetID,
		UseWorktrees: rm.useWorktrees,
		CreatedAt:    rm.createdAt,
		Members:      ms,
		Messages:     msgs,
	}
}

func memberSnapshotLocked(mb *member) MemberSnapshot {
	return MemberSnapshot{
		ID:             mb.id,
		Name:           mb.name,
		Role:           mb.role,
		AgentID:        mb.agentID,
		AgentName:      mb.agentName,
		Protocol:       mb.protocol,
		TargetID:       mb.targetID,
		Cwd:            mb.cwd,
		WorktreeBranch: mb.worktreeBranch,
		Brief:          mb.brief,
		State:          mb.state,
		Activity:       mb.activity,
	}
}

func latestAssistantSummary(entries []agentproto.Entry) string {
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Kind == agentproto.EntryAssistant {
			s := strings.TrimSpace(entries[i].Text)
			if len(s) > 220 {
				return s[:217] + "..."
			}
			return s
		}
	}
	return ""
}
