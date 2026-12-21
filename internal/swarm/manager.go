package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/config"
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
	WorktreePath   string           `json:"worktree_path,omitempty"`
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
	yolo           bool
	binPath        string
	state          agentproto.State
	activity       string
	sess           *agentproto.Session
	mcpConfigPath  string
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
	reserved     map[string]bool
}

type persistedState struct {
	Swarms []persistedSwarm `json:"swarms"`
}

type persistedSwarm struct {
	ID           string            `json:"id"`
	Goal         string            `json:"goal"`
	RepoDir      string            `json:"repo_dir"`
	TargetID     string            `json:"target_id"`
	UseWorktrees bool              `json:"use_worktrees"`
	CreatedAt    time.Time         `json:"created_at"`
	Members      []persistedMember `json:"members"`
	Messages     []BoardMessage    `json:"messages"`
}

type persistedMember struct {
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	Role           string           `json:"role"`
	AgentID        string           `json:"agent_id"`
	AgentName      string           `json:"agent_name"`
	Protocol       string           `json:"protocol"`
	TargetID       string           `json:"target_id"`
	Cwd            string           `json:"cwd"`
	WorktreePath   string           `json:"worktree_path,omitempty"`
	WorktreeBranch string           `json:"worktree_branch,omitempty"`
	Brief          string           `json:"brief"`
	Yolo           bool             `json:"yolo,omitempty"`
	BinaryPath     string           `json:"binary_path,omitempty"`
	State          agentproto.State `json:"state"`
	Activity       string           `json:"activity,omitempty"`
}

// Manager owns active Multi-Agent Swarms and exposes them to the UI and Loopback MCP.
type Manager struct {
	mu        sync.RWMutex
	hub       *mcphub.Server
	storePath string
	swarms    map[string]*swarmRoom
	order     []string
	nextSeq   atomic.Int64
	onChg     []func()
}

// DefaultStorePath returns `<config.Dir()>/swarms.json`.
func DefaultStorePath() string {
	dir, err := config.Dir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "swarms.json")
}

// NewManager constructs a Swarm Manager optionally wired to hub for MCP injection.
// Persistence auto-save is opt-in via SetStorePath (or explicit Save/Load calls).
func NewManager(hub *mcphub.Server) *Manager {
	return &Manager{
		hub:    hub,
		swarms: map[string]*swarmRoom{},
	}
}

// SetStorePath sets the JSON file path used for automatic best-effort persistence.
// Pass "" to disable automatic writes (useful in tests).
func (m *Manager) SetStorePath(path string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.storePath = strings.TrimSpace(path)
	m.mu.Unlock()
}

func (m *Manager) effectiveStorePath() string {
	m.mu.RLock()
	p := m.storePath
	m.mu.RUnlock()
	if p != "" {
		return p
	}
	return DefaultStorePath()
}

// Save atomically persists all swarm metadata and message boards to JSON.
func (m *Manager) Save() error {
	if m == nil {
		return nil
	}
	path := m.effectiveStorePath()
	if path == "" {
		return nil
	}
	return m.saveTo(path)
}

func (m *Manager) saveBestEffort() {
	if m == nil {
		return
	}
	m.mu.RLock()
	p := m.storePath
	m.mu.RUnlock()
	if p == "" {
		return
	}
	_ = m.saveTo(p)
}

func (m *Manager) saveTo(path string) error {
	m.mu.RLock()
	ps := persistedState{
		Swarms: make([]persistedSwarm, 0, len(m.order)),
	}
	for _, id := range m.order {
		rm, ok := m.swarms[id]
		if !ok {
			continue
		}
		pms := make([]persistedMember, 0, len(rm.members))
		for _, mb := range rm.members {
			pms = append(pms, persistedMember{
				ID:             mb.id,
				Name:           mb.name,
				Role:           mb.role,
				AgentID:        mb.agentID,
				AgentName:      mb.agentName,
				Protocol:       mb.protocol,
				TargetID:       mb.targetID,
				Cwd:            mb.cwd,
				WorktreePath:   mb.worktreePath,
				WorktreeBranch: mb.worktreeBranch,
				Brief:          mb.brief,
				Yolo:           mb.yolo,
				BinaryPath:     mb.binPath,
				State:          mb.state,
				Activity:       mb.activity,
			})
		}
		msgs := make([]BoardMessage, len(rm.messages))
		copy(msgs, rm.messages)
		ps.Swarms = append(ps.Swarms, persistedSwarm{
			ID:           rm.id,
			Goal:         rm.goal,
			RepoDir:      rm.repoDir,
			TargetID:     rm.targetID,
			UseWorktrees: rm.useWorktrees,
			CreatedAt:    rm.createdAt,
			Members:      pms,
			Messages:     msgs,
		})
	}
	m.mu.RUnlock()

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(ps, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".swarms-*.tmp")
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
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// Load restores swarm metadata and message boards from JSON if present.
// Previously active workers are marked StateExited since live child sessions
// do not survive process restarts.
func (m *Manager) Load() error {
	if m == nil {
		return nil
	}
	path := m.effectiveStorePath()
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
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
	bumpSeq := func(id string) {
		if idx := strings.LastIndexByte(id, '-'); idx >= 0 && idx+1 < len(id) {
			if n, err := strconv.ParseInt(id[idx+1:], 10, 64); err == nil && n > maxSeq {
				maxSeq = n
			}
		}
	}

	m.mu.Lock()
	m.swarms = make(map[string]*swarmRoom, len(ps.Swarms))
	m.order = make([]string, 0, len(ps.Swarms))
	for _, s := range ps.Swarms {
		bumpSeq(s.ID)
		rm := &swarmRoom{
			id:           s.ID,
			goal:         s.Goal,
			repoDir:      s.RepoDir,
			targetID:     s.TargetID,
			useWorktrees: s.UseWorktrees,
			createdAt:    s.CreatedAt,
			members:      make([]*member, 0, len(s.Members)),
			messages:     append([]BoardMessage(nil), s.Messages...),
		}
		for _, msg := range s.Messages {
			bumpSeq(msg.ID)
		}
		for _, pm := range s.Members {
			bumpSeq(pm.ID)
			st := pm.State
			switch st {
			case agentproto.StateStarting, agentproto.StateWorking, agentproto.StateBlocked:
				st = agentproto.StateExited
			}
			rm.members = append(rm.members, &member{
				id:             pm.ID,
				name:           pm.Name,
				role:           pm.Role,
				agentID:        pm.AgentID,
				agentName:      pm.AgentName,
				protocol:       pm.Protocol,
				targetID:       pm.TargetID,
				cwd:            pm.Cwd,
				worktreePath:   pm.WorktreePath,
				worktreeBranch: pm.WorktreeBranch,
				brief:          pm.Brief,
				yolo:           pm.Yolo,
				binPath:        pm.BinaryPath,
				state:          st,
				activity:       pm.Activity,
			})
		}
		m.swarms[rm.id] = rm
		m.order = append(m.order, rm.id)
	}
	for {
		cur := m.nextSeq.Load()
		if cur >= maxSeq || m.nextSeq.CompareAndSwap(cur, maxSeq) {
			break
		}
	}
	m.mu.Unlock()
	m.notify()
	return nil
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

func findMemberLocked(rm *swarmRoom, idOrName string) *member {
	for _, mb := range rm.members {
		if mb.id == idOrName {
			return mb
		}
	}
	for _, mb := range rm.members {
		if strings.EqualFold(mb.name, idOrName) {
			return mb
		}
	}
	return nil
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
	m.saveBestEffort()
	m.notify()
	return snap
}

// DeleteSwarm stops all live workers in swarmID, cleans up their temp MCP
// configs, and removes the swarm from the Manager.
func (m *Manager) DeleteSwarm(swarmID string) error {
	m.mu.Lock()
	rm, ok := m.swarms[swarmID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("swarm %q not found", swarmID)
	}
	delete(m.swarms, swarmID)
	kept := m.order[:0]
	for _, id := range m.order {
		if id != swarmID {
			kept = append(kept, id)
		}
	}
	m.order = kept
	repoDir := rm.repoDir
	var sessions []*agentproto.Session
	var cfgPaths []string
	var wtPaths []string
	for _, mb := range rm.members {
		if mb.sess != nil {
			sessions = append(sessions, mb.sess)
			mb.sess = nil
		}
		if mb.mcpConfigPath != "" {
			cfgPaths = append(cfgPaths, mb.mcpConfigPath)
		}
		if mb.worktreePath != "" {
			wtPaths = append(wtPaths, mb.worktreePath)
		}
	}
	m.mu.Unlock()

	for _, s := range sessions {
		s.Close()
	}
	for _, p := range cfgPaths {
		mcphub.CleanupClaudeMCPConfig(p)
	}
	for _, wt := range wtPaths {
		_ = RemoveWorktree(repoDir, wt)
	}
	if repoDir != "" {
		_ = m.CleanupStaleWorktrees(repoDir)
	}
	m.saveBestEffort()
	m.notify()
	return nil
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
	if mb := findMemberLocked(rm, name); mb != nil {
		return mb.sess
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
	agentID := strings.ToLower(strings.TrimSpace(req.AgentID))
	if agentID == "" {
		agentID = "claude"
	}
	preset, found := agentcli.FindPreset(agentID)
	if !found || !preset.SupportsStructured() {
		return MemberSnapshot{}, fmt.Errorf("agent %q does not support structured mode", agentID)
	}

	m.mu.Lock()
	rm, ok := m.swarms[swarmID]
	if !ok {
		m.mu.Unlock()
		return MemberSnapshot{}, fmt.Errorf("swarm %q not found", swarmID)
	}
	repoDir := rm.repoDir
	targetID := rm.targetID
	useWT := rm.useWorktrees || req.Worktree
	goal := rm.goal
	name := strings.TrimSpace(req.Name)
	if name == "" {
		used := make(map[string]bool, len(rm.members)+len(rm.reserved))
		for _, existing := range rm.members {
			used[strings.ToLower(existing.name)] = true
		}
		for k := range rm.reserved {
			used[k] = true
		}
		for idx := len(rm.members) + 1; ; idx++ {
			cand := fmt.Sprintf("worker-%d", idx)
			if !used[strings.ToLower(cand)] {
				name = cand
				break
			}
		}
	}
	if rm.reserved == nil {
		rm.reserved = map[string]bool{}
	}
	resKey := strings.ToLower(name)
	rm.reserved[resKey] = true
	m.mu.Unlock()

	releaseReservation := func() {
		m.mu.Lock()
		if rmCur, exists := m.swarms[swarmID]; exists && rmCur.reserved != nil {
			delete(rmCur.reserved, resKey)
		}
		m.mu.Unlock()
	}

	binPath := strings.TrimSpace(req.BinaryPath)
	if explicitTr == nil && targetID == "local" && binPath == "" {
		det, _ := agentcli.ResolvePreset(preset.ID)
		if !det.Installed {
			releaseReservation()
			return MemberSnapshot{}, fmt.Errorf("%s not installed", preset.Name)
		}
		binPath = det.Path
	}

	role := strings.TrimSpace(req.Role)
	if role == "" {
		role = preset.Name
	}

	cwd := repoDir
	var wtPath, wtBranch string
	if useWT && targetID == "local" && IsGitRepo(repoDir) {
		p, b, err := CreateWorktree(repoDir, swarmID, name)
		if err != nil {
			m.mu.Lock()
			if rmCur, ok := m.swarms[swarmID]; ok {
				if rmCur.reserved != nil {
					delete(rmCur.reserved, resKey)
				}
				rmCur.messages = append(rmCur.messages, BoardMessage{
					ID:        m.nextID("msg"),
					Timestamp: time.Now(),
					From:      "coordinator",
					To:        name,
					Body:      fmt.Sprintf("Failed to create worktree for @%s: %v", name, err),
					Kind:      "error",
				})
			}
			m.mu.Unlock()
			m.saveBestEffort()
			m.notify()
			return MemberSnapshot{}, fmt.Errorf("create worktree for %s: %w", name, err)
		}
		wtPath, wtBranch, cwd = p, b, p
	}

	var mcpServers []map[string]any
	var claudeCfg string
	var extraEnv []string
	if m.hub != nil {
		mcpServers = m.hub.ACPMCPServersFor(preset.ID, cwd)
		if cfgPath, err := m.hub.WriteClaudeMCPConfigFor(preset.ID, cwd); err == nil {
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
		releaseReservation()
		mcphub.CleanupClaudeMCPConfig(claudeCfg)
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
		yolo:           req.Yolo,
		binPath:        binPath,
		state:          snap.State,
		activity:       snap.ActivityOrApproval(),
		sess:           sess,
		mcpConfigPath:  claudeCfg,
	}

	m.mu.Lock()
	rmCur, ok := m.swarms[swarmID]
	if !ok {
		m.mu.Unlock()
		sess.Close()
		mcphub.CleanupClaudeMCPConfig(claudeCfg)
		if wtPath != "" {
			_ = RemoveWorktree(repoDir, wtPath)
		}
		return MemberSnapshot{}, fmt.Errorf("swarm %q deleted", swarmID)
	}
	if rmCur.reserved != nil {
		delete(rmCur.reserved, resKey)
	}
	rmCur.members = append(rmCur.members, mb)
	if strings.TrimSpace(req.Brief) != "" {
		rmCur.messages = append(rmCur.messages, BoardMessage{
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
	m.saveBestEffort()
	m.notify()

	m.attachMemberObserver(rmCur, mb, sess)
	return ms, nil
}

func (m *Manager) attachMemberObserver(rm *swarmRoom, mb *member, sess *agentproto.Session) {
	syncNow := func() {
		s := sess.Snapshot()
		shouldSave := false
		changed := false
		m.mu.Lock()
		// Ignore stale callbacks from a replaced session.
		if mb.sess != sess {
			m.mu.Unlock()
			return
		}
		if mb.state != s.State || mb.activity != s.ActivityOrApproval() {
			changed = true
		}
		mb.state = s.State
		mb.activity = s.ActivityOrApproval()
		if s.State == agentproto.StateWorking || s.State == agentproto.StateStarting {
			mb.lastReported = ""
		}
		if (s.State == agentproto.StateDone || s.State == agentproto.StateError) && mb.lastReported != s.State {
			mb.lastReported = s.State
			note := latestAssistantSummary(s.Entries)
			if note == "" && s.Err != "" {
				note = s.Err
			}
			if note != "" {
				kind := "status"
				if s.State == agentproto.StateError {
					kind = "error"
				}
				rm.messages = append(rm.messages, BoardMessage{
					ID:        m.nextID("msg"),
					Timestamp: time.Now(),
					From:      mb.name,
					Body:      note,
					Kind:      kind,
				})
				shouldSave = true
				changed = true
			}
		}
		m.mu.Unlock()
		if shouldSave {
			m.saveBestEffort()
		}
		if changed {
			m.notify()
		}
	}
	sess.OnChange(syncNow)
	// Reconcile immediately in case Turn 1 finished before OnChange registered.
	syncNow()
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
		if to != "" && (strings.EqualFold(to, mb.name) || to == mb.id) {
			targets = append(targets, mb.sess)
			continue
		}
		if to == "" && (strings.Contains(lowerBody, "@"+strings.ToLower(mb.name)) || strings.Contains(lowerBody, "@all")) {
			targets = append(targets, mb.sess)
		}
	}
	m.mu.Unlock()
	m.saveBestEffort()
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

// StopMember terminates a worker's live session and removes its temp MCP config file.
func (m *Manager) StopMember(swarmID, name string) error {
	m.mu.Lock()
	rm, ok := m.swarms[swarmID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("swarm %q not found", swarmID)
	}
	var sess *agentproto.Session
	var cfgPath string
	mb := findMemberLocked(rm, name)
	if mb != nil {
		sess = mb.sess
		mb.sess = nil
		cfgPath = mb.mcpConfigPath
		mb.mcpConfigPath = ""
		mb.state = agentproto.StateExited
		mb.activity = "stopped"
		rm.messages = append(rm.messages, BoardMessage{
			ID:        m.nextID("msg"),
			Timestamp: time.Now(),
			From:      "coordinator",
			Body:      fmt.Sprintf("Stopped @%s", mb.name),
			Kind:      "status",
		})
	}
	m.mu.Unlock()
	if sess != nil {
		sess.Close()
	}
	mcphub.CleanupClaudeMCPConfig(cfgPath)
	m.saveBestEffort()
	m.notify()
	return nil
}

// RetryMember restarts a stopped/errored worker using its existing configuration and worktree.
func (m *Manager) RetryMember(swarmID, memberID string) error {
	m.mu.Lock()
	rm, ok := m.swarms[swarmID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("swarm %q not found", swarmID)
	}
	mb := findMemberLocked(rm, memberID)
	if mb == nil {
		m.mu.Unlock()
		return fmt.Errorf("member %q not found in swarm %q", memberID, swarmID)
	}
	oldSess := mb.sess
	oldCfg := mb.mcpConfigPath
	mb.mcpConfigPath = ""
	repoDir := rm.repoDir
	goal := rm.goal
	useWT := rm.useWorktrees
	name := mb.name
	role := mb.role
	agentID := mb.agentID
	targetID := mb.targetID
	cwd := mb.cwd
	wtPath := mb.worktreePath
	wtBranch := mb.worktreeBranch
	brief := mb.brief
	yolo := mb.yolo
	binPath := mb.binPath
	m.mu.Unlock()

	if oldSess != nil {
		oldSess.Close()
	}
	mcphub.CleanupClaudeMCPConfig(oldCfg)

	preset, found := agentcli.FindPreset(agentID)
	if !found || !preset.SupportsStructured() {
		return fmt.Errorf("agent %q does not support structured mode", agentID)
	}
	if targetID == "local" && binPath == "" {
		det, _ := agentcli.ResolvePreset(preset.ID)
		if !det.Installed {
			return fmt.Errorf("%s not installed", preset.Name)
		}
		binPath = det.Path
	}

	if useWT && targetID == "local" && IsGitRepo(repoDir) {
		if wtPath == "" {
			p, b, err := CreateWorktree(repoDir, swarmID, name)
			if err != nil {
				return fmt.Errorf("create worktree for %s: %w", name, err)
			}
			wtPath, wtBranch, cwd = p, b, p
		} else if _, err := os.Stat(wtPath); err != nil {
			p, b, err := CreateWorktree(repoDir, swarmID, name)
			if err != nil {
				return fmt.Errorf("recreate worktree for %s: %w", name, err)
			}
			wtPath, wtBranch, cwd = p, b, p
		}
	}

	var mcpServers []map[string]any
	var claudeCfg string
	var extraEnv []string
	if m.hub != nil {
		mcpServers = m.hub.ACPMCPServersFor(preset.ID, cwd)
		if cfgPath, err := m.hub.WriteClaudeMCPConfigFor(preset.ID, cwd); err == nil {
			claudeCfg = cfgPath
		}
		extraEnv = append(m.hub.EnvVars(),
			"GOTTA_SWARM_ID="+swarmID,
			"GOTTA_SWARM_MEMBER="+name,
		)
	}

	initialPrompt := strings.TrimSpace(brief)
	if initialPrompt != "" {
		initialPrompt = fmt.Sprintf("[Gotta Swarm %s | Goal: %s | Your role: %s (@%s)]\n%s",
			swarmID, goal, role, name, initialPrompt)
	}

	sess, err := agentproto.NewSession(context.Background(), agentproto.SessionOpts{
		Agent:           preset,
		BinaryPath:      binPath,
		TargetID:        targetID,
		Cwd:             cwd,
		Yolo:            yolo,
		InitialPrompt:   initialPrompt,
		MCPServers:      mcpServers,
		ClaudeMCPConfig: claudeCfg,
		ExtraEnv:        extraEnv,
	})
	if err != nil {
		mcphub.CleanupClaudeMCPConfig(claudeCfg)
		return err
	}

	snap := sess.Snapshot()
	m.mu.Lock()
	rmCur, ok := m.swarms[swarmID]
	if !ok || findMemberLocked(rmCur, memberID) != mb {
		m.mu.Unlock()
		sess.Close()
		mcphub.CleanupClaudeMCPConfig(claudeCfg)
		return fmt.Errorf("member %q removed during retry", memberID)
	}
	mb.cwd = cwd
	mb.worktreePath = wtPath
	mb.worktreeBranch = wtBranch
	mb.binPath = binPath
	mb.sess = sess
	mb.mcpConfigPath = claudeCfg
	mb.lastReported = ""
	mb.state = snap.State
	mb.activity = snap.ActivityOrApproval()
	rmCur.messages = append(rmCur.messages, BoardMessage{
		ID:        m.nextID("msg"),
		Timestamp: time.Now(),
		From:      "coordinator",
		To:        mb.name,
		Body:      fmt.Sprintf("Retried @%s", mb.name),
		Kind:      "status",
	})
	m.mu.Unlock()
	m.attachMemberObserver(rmCur, mb, sess)
	m.saveBestEffort()
	m.notify()
	return nil
}

// DiffMember returns the git diff and short status for memberID's worktree.
func (m *Manager) DiffMember(swarmID, memberID string) (string, error) {
	m.mu.RLock()
	rm, ok := m.swarms[swarmID]
	if !ok {
		m.mu.RUnlock()
		return "", fmt.Errorf("swarm %q not found", swarmID)
	}
	mb := findMemberLocked(rm, memberID)
	if mb == nil {
		m.mu.RUnlock()
		return "", fmt.Errorf("member %q not found in swarm %q", memberID, swarmID)
	}
	repoDir := rm.repoDir
	wtPath := mb.worktreePath
	if wtPath == "" {
		wtPath = mb.cwd
	}
	branch := mb.worktreeBranch
	m.mu.RUnlock()
	return WorktreeDiff(repoDir, wtPath, branch)
}

// MergeMember merges memberID's isolated worktree branch back into the swarm's repoDir.
func (m *Manager) MergeMember(swarmID, memberID string) (string, error) {
	m.mu.RLock()
	rm, ok := m.swarms[swarmID]
	if !ok {
		m.mu.RUnlock()
		return "", fmt.Errorf("swarm %q not found", swarmID)
	}
	mb := findMemberLocked(rm, memberID)
	if mb == nil {
		m.mu.RUnlock()
		return "", fmt.Errorf("member %q not found in swarm %q", memberID, swarmID)
	}
	repoDir := rm.repoDir
	branch := mb.worktreeBranch
	mbName := mb.name
	m.mu.RUnlock()

	out, err := MergeWorktreeBranch(repoDir, branch)
	m.mu.Lock()
	if rmCur, ok := m.swarms[swarmID]; ok {
		kind := "status"
		body := fmt.Sprintf("Merged branch %s from @%s", branch, mbName)
		if err != nil {
			kind = "error"
			body = fmt.Sprintf("Merge failed for @%s (%s): %v", mbName, branch, err)
		}
		rmCur.messages = append(rmCur.messages, BoardMessage{
			ID:        m.nextID("msg"),
			Timestamp: time.Now(),
			From:      "coordinator",
			Body:      body,
			Kind:      kind,
		})
	}
	m.mu.Unlock()
	m.saveBestEffort()
	m.notify()
	return out, err
}

// CleanupWorktree removes memberID's isolated Git worktree directory.
func (m *Manager) CleanupWorktree(swarmID, memberID string) error {
	m.mu.Lock()
	rm, ok := m.swarms[swarmID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("swarm %q not found", swarmID)
	}
	mb := findMemberLocked(rm, memberID)
	if mb == nil {
		m.mu.Unlock()
		return fmt.Errorf("member %q not found in swarm %q", memberID, swarmID)
	}
	repoDir := rm.repoDir
	wtPath := mb.worktreePath
	m.mu.Unlock()

	if wtPath == "" {
		return nil
	}
	if err := RemoveWorktree(repoDir, wtPath); err != nil {
		return err
	}
	m.mu.Lock()
	mb.worktreePath = ""
	if repoDir != "" {
		mb.cwd = repoDir
	}
	m.mu.Unlock()
	m.saveBestEffort()
	m.notify()
	return nil
}

// CleanupStaleWorktrees prunes git worktree metadata and removes orphaned
// worktree folders under <repoDir>/.gotta-worktrees not owned by any active member.
func (m *Manager) CleanupStaleWorktrees(repoDir string) error {
	active := map[string]bool{}
	m.mu.RLock()
	for _, rm := range m.swarms {
		for _, mb := range rm.members {
			if mb.worktreePath != "" {
				active[normWorktreeKey(mb.worktreePath)] = true
			}
		}
	}
	m.mu.RUnlock()
	return PruneStaleWorktrees(repoDir, active)
}

// Close shuts down every live worker session and cleans up temp MCP configs owned by Manager.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	var sessions []*agentproto.Session
	var cfgPaths []string
	for _, rm := range m.swarms {
		for _, mb := range rm.members {
			if mb.sess != nil {
				sessions = append(sessions, mb.sess)
				mb.sess = nil
			}
			if mb.state == agentproto.StateStarting || mb.state == agentproto.StateWorking || mb.state == agentproto.StateBlocked {
				mb.state = agentproto.StateExited
			}
			if mb.mcpConfigPath != "" {
				cfgPaths = append(cfgPaths, mb.mcpConfigPath)
				mb.mcpConfigPath = ""
			}
		}
	}
	m.mu.Unlock()
	for _, s := range sessions {
		s.Close()
	}
	for _, p := range cfgPaths {
		mcphub.CleanupClaudeMCPConfig(p)
	}
}

// SeedDemo ensures at least one rich Swarm exists in memory for scene capture & tests.
// repoDir is optional (variadic for backwards compatibility); when omitted it falls back to os.Getwd().
func (m *Manager) SeedDemo(repoDir ...string) string {
	if m == nil {
		return ""
	}
	dir := ""
	if len(repoDir) > 0 {
		dir = strings.TrimSpace(repoDir[0])
	}
	if dir == "" {
		if wd, err := os.Getwd(); err == nil && wd != "" {
			dir = wd
		} else {
			dir = "."
		}
	}

	const demoGoal = "Refactor Auth & Verify Integration Tests"
	m.mu.Lock()
	for _, existingID := range m.order {
		if existing, ok := m.swarms[existingID]; ok && existing.goal == demoGoal {
			m.mu.Unlock()
			return existingID
		}
	}
	id := m.nextID("sw")
	backendWT := filepath.Join(dir, ".gotta-worktrees", "sw-1", "backend")
	verifierWT := filepath.Join(dir, ".gotta-worktrees", "sw-1", "verifier")
	rm := &swarmRoom{
		id:           id,
		goal:         "Refactor Auth & Verify Integration Tests",
		repoDir:      dir,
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
				cwd:            dir,
				worktreeBranch: "main",
				brief:          "Split token validation and assign backend + verifier tasks.",
				state:          agentproto.StateDone,
				activity:       "Assigned 2 slices via MCP swarm_spawn",
				sess: agentproto.NewDemoSession(agentproto.Snapshot{
					AgentID:   "claude",
					AgentName: "Claude Code",
					Protocol:  "claude-stream",
					TargetID:  "local",
					Cwd:       dir,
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
				cwd:            backendWT,
				worktreePath:   backendWT,
				worktreeBranch: "gotta/swarm-sw-1-backend",
				brief:          "Implement Bearer token middleware in isolated worktree.",
				state:          agentproto.StateWorking,
				activity:       "Editing internal/mcphub/server.go",
				sess: agentproto.NewDemoSession(agentproto.Snapshot{
					AgentID:   "codex",
					AgentName: "Codex CLI",
					Protocol:  "codex-rpc",
					TargetID:  "local",
					Cwd:       backendWT,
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
				cwd:            verifierWT,
				worktreePath:   verifierWT,
				worktreeBranch: "gotta/swarm-sw-1-verifier",
				brief:          "Run go test -race and report coverage back to board.",
				state:          agentproto.StateBlocked,
				activity:       "Run `go test -race ./internal/mcphub`?",
				sess: agentproto.NewDemoSession(agentproto.Snapshot{
					AgentID:   "agy",
					AgentName: "Antigravity (agy)",
					Protocol:  "acp",
					TargetID:  "local",
					Cwd:       verifierWT,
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
		WorktreePath:   mb.worktreePath,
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
			r := []rune(s)
			if len(r) > 220 {
				return string(r[:217]) + "..."
			}
			return s
		}
	}
	return ""
}
