package agentproto

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	maxToolDetailBytes = 24 << 10
	maxSessionEntries  = 300
)

// SessionMeta is a lightweight, allocation-free snapshot of scalar session
// metadata and collection counts for hot UI paths (sidebar rows, headers,
// status bars, explorer/git target resolution).
type SessionMeta struct {
	AgentID               string
	AgentName             string
	Protocol              string
	TargetID              string
	Cwd                   string
	SessionID             string
	Title                 string
	State                 State
	Activity              string
	Err                   string
	ActivityOrApproval    string
	SharedStateCount      int
	ClientStatePatchCount int
	QueuedPromptCount     int
	ArtifactCount         int
}

// Session owns the lifecycle and timeline state of one native structured coding
// agent session (ACP, Pi RPC, Claude Stream-JSON, or Codex App-Server).
type Session struct {
	mu              sync.Mutex
	rev             atomic.Uint64
	driver          Driver
	proxy              ProxyBackend
	remoteExited       bool
	remoteDisconnected bool
	snap               Snapshot
	closed          bool
	onChg           []func()
	onExit          []func()
	seq                 int
	toolIdx             map[string]int
	widgetIdx           map[string]int
	activityIdx         map[string]int
	sideThreads         map[string]*SideThreadState
	stateUndoStack      []map[string]any
	pendingHandoff      string
	recordedHistory     bool
	activeTurn           bool
	cancelSuppressFlush  bool
	interruptFlushQueued bool
	queue                []QueuedPrompt
	allowAlways         map[string]map[string]bool
	lastRuleCwd         string
	titleAuthoritative  bool
	currentTurnID       string
	compactEventCount   int
	compactPreCounted   bool
	hasExplicitCost     bool
	metrics             turnTracker
}

// NewSession spawns the agent binary via SpawnTransport and connects using the
// preset's structured protocol driver.
func NewSession(ctx context.Context, opts SessionOpts) (*Session, error) {
	tr, err := SpawnTransport(ctx, opts)
	if err != nil {
		return nil, err
	}
	return NewSessionWithTransport(ctx, tr, opts)
}

// NewSessionWithTransport starts a Session over an explicit Transport (used by
// both production spawning and deterministic unit tests).
func NewSessionWithTransport(ctx context.Context, tr Transport, opts SessionOpts) (*Session, error) {
	drv, err := NewDriver(opts.Agent.StructuredMode)
	if err != nil {
		_ = tr.Close()
		return nil, err
	}
	var caps Capabilities
	if spec, ok := LookupProtocol(opts.Agent.StructuredMode); ok {
		caps = spec.Capabilities
	}
	if cd, ok := drv.(CapableDriver); ok {
		caps = cd.Capabilities()
	}
	if caps.Permission == "" {
		caps.Permission = PermissionToggle
	}
	s := &Session{
		driver:         drv,
		toolIdx:        map[string]int{},
		widgetIdx:      map[string]int{},
		activityIdx:    map[string]int{},
		pendingHandoff: strings.TrimSpace(opts.HandoffContext),
		lastRuleCwd:    normalizeRuleCwd(opts.Cwd),
		snap: Snapshot{
			AgentID:          opts.Agent.ID,
			AgentName:        opts.Agent.Name,
			Protocol:         drv.Name(),
			TargetID:         opts.TargetID,
			Cwd:              opts.Cwd,
			Title:            SanitizeSessionTitle(opts.InitialTitle, 64),
			ParentSessionID:  opts.ParentSessionID,
			State:            StateStarting,
			Yolo:             opts.Yolo,
			SupportsApproval: caps.Permission != PermissionNone,
			SupportsFastMode: caps.FastMode,
			Capabilities:     caps,
			ThinkingLevel:    opts.ThinkingLevel,
			Usage:            Usage{Model: opts.Model},
			StartedAt:        time.Now(),
		},
	}
	if s.snap.TargetID == "" {
		s.snap.TargetID = "local"
	}
	if s.snap.AgentName == "" {
		s.snap.AgentName = opts.Agent.ID
	}
	s.metrics.setModel(opts.Model)
	if len(opts.PriorEntries) > 0 {
		s.snap.Entries = cloneEntries(opts.PriorEntries)
		s.seq = len(s.snap.Entries)
		notice := strings.TrimSpace(opts.HandoffNotice)
		if notice == "" && s.pendingHandoff != "" {
			notice = fmt.Sprintf("Switched to %s — conversation context carried", s.snap.AgentName)
		}
		if notice != "" {
			s.seq++
			s.snap.Entries = append(s.snap.Entries, Entry{
				ID:        fmt.Sprintf("sys-handoff-%d", s.seq),
				Kind:      EntrySystem,
				Timestamp: time.Now(),
				Text:      notice,
			})
		}
	}

	if err := drv.Start(ctx, tr, opts, s.applyEvent); err != nil {
		_ = drv.Close()
		return nil, err
	}
	if prompt := strings.TrimSpace(opts.InitialPrompt); prompt != "" {
		_ = s.SendPrompt(ctx, prompt)
	}
	s.rev.Add(1)
	return s, nil
}

// NewDemoSession creates a purely in-memory populated Session for GUI testing
// and screenshot verification without spawning an external process.
func NewDemoSession(snap Snapshot) *Session {
	sanitizeSnapshot(&snap)
	caps := snap.EffectiveCapabilities()
	snap.Capabilities = caps
	snap.SupportsApproval = caps.Permission != PermissionNone
	snap.SupportsFastMode = caps.FastMode
	s := &Session{
		snap:        snap,
		toolIdx:     map[string]int{},
		widgetIdx:   map[string]int{},
		activityIdx: map[string]int{},
		sideThreads: map[string]*SideThreadState{},
	}
	s.syncSideThreadsFromSnapshotLocked(snap.SideThreads)
	s.rev.Store(1)
	return s
}

// Rev returns a monotonically increasing revision counter that advances on any
// mutation to the session's snapshot state.
func (s *Session) Rev() uint64 {
	if s == nil {
		return 0
	}
	return s.rev.Load()
}

// Meta returns scalar metadata and counts from the session without cloning
// timeline entries, attachments, commands, or shared state maps.
func (s *Session) Meta() SessionMeta {
	if s == nil {
		return SessionMeta{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return SessionMeta{
		AgentID:               s.snap.AgentID,
		AgentName:             s.snap.AgentName,
		Protocol:              s.snap.Protocol,
		TargetID:              s.snap.TargetID,
		Cwd:                   s.snap.Cwd,
		SessionID:             s.snap.SessionID,
		Title:                 s.snap.Title,
		State:                 s.snap.State,
		Activity:              s.snap.Activity,
		Err:                   s.snap.Err,
		ActivityOrApproval:    s.snap.ActivityOrApproval(),
		SharedStateCount:      len(s.snap.SharedState),
		ClientStatePatchCount: len(s.snap.ClientStatePatch),
		QueuedPromptCount:     len(s.snap.QueuedPrompts),
		ArtifactCount:         len(s.snap.Artifacts),
	}
}

// Snapshot returns a thread-safe deep copy of the session's current state and
// conversation timeline.
// EntryCount returns the number of timeline entries without cloning the Snapshot.
func (s *Session) EntryCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	n := len(s.snap.Entries)
	s.mu.Unlock()
	return n
}

// SwarmSnapshot returns a cloned snapshot of the active swarm state, or nil.
func (s *Session) SwarmSnapshot() *SwarmState {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneSwarmState(s.snap.Swarm)
}

// HasSwarm reports whether the session currently has an active swarm state.
func (s *Session) HasSwarm() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snap.Swarm != nil
}

func (s *Session) Snapshot() Snapshot {
	if s == nil {
		return Snapshot{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.snap
	cp.Entries = cloneEntries(s.snap.Entries)
	cp.Metrics = s.snap.Metrics.clone()
	if s.snap.SharedState != nil {
		cp.SharedState = DeepCloneJSONMap(s.snap.SharedState)
	}
	if len(s.snap.StateChanges) > 0 {
		cp.StateChanges = append([]StateChange(nil), s.snap.StateChanges...)
	}
	if len(s.snap.ClientStatePatch) > 0 {
		cp.ClientStatePatch = append([]JSONPatchOp(nil), s.snap.ClientStatePatch...)
	}
	cp.SideThreads = s.sideThreadsSnapshotLocked()
	cp.Swarm = cloneSwarmState(s.snap.Swarm)
	cp.AvailableModes = append([]ModeOption(nil), s.snap.AvailableModes...)
	cp.AvailablePermissionModes = append([]ModeOption(nil), s.snap.AvailablePermissionModes...)
	cp.AvailableThinking = append([]string(nil), s.snap.AvailableThinking...)
	cp.AvailableModels = cloneModelOptions(s.snap.AvailableModels)
	cp.AvailableCommands = append([]SlashCommand(nil), s.snap.AvailableCommands...)
	cp.AvailableMentions = append([]SlashCommand(nil), s.snap.AvailableMentions...)
	if len(s.snap.AllowAlwaysKeys) > 0 {
		cp.AllowAlwaysKeys = append([]string(nil), s.snap.AllowAlwaysKeys...)
	}
	cp.Artifacts = cloneArtifacts(s.snap.Artifacts)
	if len(s.snap.QueuedPrompts) > 0 {
		cp.QueuedPrompts = make([]QueuedPrompt, len(s.snap.QueuedPrompts))
		for i, qp := range s.snap.QueuedPrompts {
			cp.QueuedPrompts[i] = qp
			if len(qp.Images) > 0 {
				cp.QueuedPrompts[i].Images = append([]ImageBlock(nil), qp.Images...)
			}
		}
	}
	if s.snap.PendingApproval != nil {
		pa := *s.snap.PendingApproval
		pa.Options = append([]ApprovalOption(nil), pa.Options...)
		pa.Questions = cloneUserQuestions(pa.Questions)
		pa.QuestionAnswers = cloneAnswerMap(pa.QuestionAnswers)
		cp.PendingApproval = &pa
	}
	return cp
}

// SendPrompt appends a user message and dispatches the turn to the protocol driver.
func (s *Session) SendPrompt(ctx context.Context, text string) error {
	return s.SendPromptWithAttachments(ctx, text, nil)
}

// SendPromptWithAttachments appends a user message (plus optional image blocks)
// and dispatches it over MultimodalDriver when supported, else falling back to
// referencing attached image file paths in text. When a turn is already active,
// the prompt is queued locally and dispatched automatically once the turn finishes.
func (s *Session) SendPromptWithAttachments(ctx context.Context, text string, images []ImageBlock) error {
	return s.SendPromptWithOptions(ctx, text, images, false)
}

// SendPromptWithOptions dispatches a user prompt. If a turn is already active:
//   - when steer is true and the driver supports SteerDriver, it steers immediately;
//   - otherwise the prompt is queued locally and flushed when the active turn ends.
func (s *Session) SendPromptWithOptions(ctx context.Context, text string, images []ImageBlock, steer bool) error {
	text = strings.TrimSpace(text)
	if text == "" && len(images) == 0 {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		closed := s.closed || s.remoteExited
		if closed {
			s.mu.Unlock()
			return fmt.Errorf("agentproto: session closed")
		}
		var (
			optEntID   string
			optQueueID string
		)
		prevState := s.snap.State
		prevActivity := s.snap.Activity
		prevTurnStarted := s.snap.TurnStartedAt
		prevActiveTurn := s.activeTurn
		busy := s.activeTurn || s.snap.State == StateWorking || s.snap.State == StateBlocked || s.snap.State == StateStarting
		now := time.Now()
		if !busy {
			optEntID = fmt.Sprintf("opt-u-%d", now.UnixNano())
			ent := Entry{
				ID:        optEntID,
				Kind:      EntryUser,
				Timestamp: now,
				Text:      text,
			}
			if len(images) > 0 {
				ent.Images = append([]ImageBlock(nil), images...)
			}
			s.snap.Entries = append(s.snap.Entries, ent)
			s.snap.State = StateWorking
			s.snap.Activity = "__sending__"
			s.snap.TurnStartedAt = now
			s.snap.Err = ""
			s.activeTurn = true
		} else if !(steer && s.snap.EffectiveCapabilities().Steer && s.snap.State == StateWorking) && len(s.snap.QueuedPrompts) < MaxQueuedPrompts {
			optQueueID = fmt.Sprintf("opt-q-%d", now.UnixNano())
			qp := QueuedPrompt{
				ID:        optQueueID,
				Text:      text,
				CreatedAt: now,
			}
			if len(images) > 0 {
				qp.Images = append([]ImageBlock(nil), images...)
			}
			s.snap.QueuedPrompts = append(s.snap.QueuedPrompts, qp)
		}
		s.mu.Unlock()
		s.notifyChange()
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := pr.Action(ctx, ProxyActionRequest{
			Action: "send_prompt",
			Text:   text,
			Images: images,
			Steer:  steer,
		})
		if err != nil {
			s.mu.Lock()
			if optEntID != "" {
				removed := false
				for i := len(s.snap.Entries) - 1; i >= 0; i-- {
					if s.snap.Entries[i].ID == optEntID {
						s.snap.Entries = append(s.snap.Entries[:i], s.snap.Entries[i+1:]...)
						removed = true
						break
					}
				}
				if removed && s.snap.State == StateWorking && s.snap.Activity == "__sending__" {
					s.snap.State = prevState
					s.snap.Activity = prevActivity
					s.snap.TurnStartedAt = prevTurnStarted
					s.activeTurn = prevActiveTurn
				}
			}
			if optQueueID != "" {
				for i := len(s.snap.QueuedPrompts) - 1; i >= 0; i-- {
					if s.snap.QueuedPrompts[i].ID == optQueueID {
						s.snap.QueuedPrompts = append(s.snap.QueuedPrompts[:i], s.snap.QueuedPrompts[i+1:]...)
						break
					}
				}
			}
			s.mu.Unlock()
			s.notifyChange()
		}
		return err
	}
	if s.closed || s.driver == nil {
		s.mu.Unlock()
		return fmt.Errorf("agentproto: session closed")
	}
	s.cancelSuppressFlush = false
	s.syncQueueLocked()
	busy := s.activeTurn || s.snap.State == StateWorking || s.snap.State == StateBlocked || s.snap.State == StateStarting
	if busy {
		sd, canSteer := s.driver.(SteerDriver)
		if steer && canSteer && s.snap.EffectiveCapabilities().Steer && s.activeTurn && s.snap.State == StateWorking {
			s.seq++
			entID := fmt.Sprintf("u-%d", s.seq)
			ent := Entry{
				ID:        entID,
				Kind:      EntryUser,
				Timestamp: time.Now(),
				Text:      text,
			}
			if len(images) > 0 {
				ent.Images = append([]ImageBlock(nil), images...)
			}
			s.snap.Entries = append(s.snap.Entries, ent)
			wireText := text
			if wireText == "" && len(images) > 0 {
				wireText = "Analyze the attached image."
			}
			s.mu.Unlock()
			s.notifyChange()
			if ctx == nil {
				ctx = context.Background()
			}
			if err := sd.SendSteer(ctx, wireText, images); err != nil {
				s.rollbackEntry(entID)
				return err
			}
			return nil
		}
		if len(s.queue) >= MaxQueuedPrompts {
			s.mu.Unlock()
			return fmt.Errorf("agentproto: prompt queue is full (max %d)", MaxQueuedPrompts)
		}
		s.seq++
		qp := QueuedPrompt{
			ID:        fmt.Sprintf("q-%d", s.seq),
			Text:      text,
			CreatedAt: time.Now(),
		}
		if len(images) > 0 {
			qp.Images = append([]ImageBlock(nil), images...)
		}
		s.queue = append(s.queue, qp)
		s.syncQueueLocked()
		s.mu.Unlock()
		s.notifyChange()
		return nil
	}

	drv, wireText, rec := s.prepareDispatchLocked(text, images)
	s.mu.Unlock()
	if rec != nil {
		DefaultHistory().Record(*rec)
	}
	s.notifyChange()
	return s.dispatchToDriver(ctx, drv, wireText, images)
}

func (s *Session) syncQueueLocked() {
	if len(s.queue) == 0 {
		s.snap.QueuedPrompts = nil
		s.snap.QueuePaused = false
		return
	}
	out := make([]QueuedPrompt, len(s.queue))
	for i, qp := range s.queue {
		out[i] = qp
		if len(qp.Images) > 0 {
			out[i].Images = append([]ImageBlock(nil), qp.Images...)
		}
	}
	s.snap.QueuedPrompts = out
	s.snap.QueuePaused = s.cancelSuppressFlush && len(s.queue) > 0
}

func (s *Session) rollbackEntry(id string) {
	s.mu.Lock()
	changed := false
	for i := len(s.snap.Entries) - 1; i >= 0; i-- {
		if s.snap.Entries[i].ID == id {
			s.snap.Entries = append(s.snap.Entries[:i], s.snap.Entries[i+1:]...)
			changed = true
			break
		}
	}
	s.mu.Unlock()
	if changed {
		s.notifyChange()
	}
}

// ErrQueuedPromptNotFound is returned when a queued prompt ID has already been
// flushed, steered, or removed before an edit/steer action ran.
var ErrQueuedPromptNotFound = errors.New("agentproto: queued prompt not found")

// IsQueuedPromptNotFound reports whether err represents a missing/already-flushed
// queued prompt (including serialized daemon JSON-RPC error strings).
func IsQueuedPromptNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrQueuedPromptNotFound) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "queued prompt") && strings.Contains(low, "not found")
}

// EditQueuedPrompt updates the text of a queued prompt identified by id.
func (s *Session) EditQueuedPrompt(id, text string) error {
	if s == nil || id == "" {
		return ErrQueuedPromptNotFound
	}
	text = strings.TrimSpace(text)
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		_, err := pr.Action(context.Background(), ProxyActionRequest{
			Action:  "edit_queued",
			QueueID: id,
			Text:    text,
		})
		return err
	}
	idx := -1
	for i := range s.queue {
		if s.queue[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrQueuedPromptNotFound, id)
	}
	if text == "" && len(s.queue[idx].Images) == 0 {
		s.mu.Unlock()
		return fmt.Errorf("agentproto: queued prompt text cannot be empty")
	}
	s.queue[idx].Text = text
	s.syncQueueLocked()
	s.mu.Unlock()
	s.notifyChange()
	return nil
}

// SteerQueuedPrompt promotes a queued prompt:
//   - if a turn is active and steer is supported, it steers immediately (rolling
//     back the entry and restoring the prompt to the front of the queue on error);
//   - if a turn is active without steer support, it moves the prompt to the front
//     of the queue so it runs immediately next;
//   - if idle, it dispatches the prompt immediately.
func (s *Session) SteerQueuedPrompt(id string) error {
	if s == nil || id == "" {
		return ErrQueuedPromptNotFound
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		closed := s.closed || s.remoteExited
		s.mu.Unlock()
		if closed {
			return fmt.Errorf("agentproto: session closed")
		}
		_, err := pr.Action(context.Background(), ProxyActionRequest{
			Action:  "steer_queued",
			QueueID: id,
		})
		return err
	}
	if s.closed || s.driver == nil {
		s.mu.Unlock()
		return fmt.Errorf("agentproto: session closed")
	}
	idx := -1
	for i := range s.queue {
		if s.queue[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return fmt.Errorf("%w: %q", ErrQueuedPromptNotFound, id)
	}
	qp := s.queue[idx]
	busy := s.activeTurn || s.snap.State == StateWorking || s.snap.State == StateBlocked || s.snap.State == StateStarting
	if busy {
		sd, canSteer := s.driver.(SteerDriver)
		if canSteer && s.snap.EffectiveCapabilities().Steer && s.activeTurn && s.snap.State == StateWorking {
			s.queue = append(s.queue[:idx], s.queue[idx+1:]...)
			s.syncQueueLocked()
			s.seq++
			entID := fmt.Sprintf("u-%d", s.seq)
			ent := Entry{
				ID:        entID,
				Kind:      EntryUser,
				Timestamp: time.Now(),
				Text:      qp.Text,
			}
			if len(qp.Images) > 0 {
				ent.Images = append([]ImageBlock(nil), qp.Images...)
			}
			s.snap.Entries = append(s.snap.Entries, ent)
			wireText := qp.Text
			if wireText == "" && len(qp.Images) > 0 {
				wireText = "Analyze the attached image."
			}
			s.cancelSuppressFlush = false
			s.syncQueueLocked()
			s.mu.Unlock()
			s.notifyChange()
			if err := sd.SendSteer(context.Background(), wireText, qp.Images); err != nil {
				s.mu.Lock()
				for i := len(s.snap.Entries) - 1; i >= 0; i-- {
					if s.snap.Entries[i].ID == entID {
						s.snap.Entries = append(s.snap.Entries[:i], s.snap.Entries[i+1:]...)
						break
					}
				}
				s.queue = append([]QueuedPrompt{qp}, s.queue...)
				s.syncQueueLocked()
				s.mu.Unlock()
				s.notifyChange()
				return err
			}
			return nil
		}
		if idx > 0 {
			s.queue = append(s.queue[:idx], s.queue[idx+1:]...)
			s.queue = append([]QueuedPrompt{qp}, s.queue...)
		}
		s.cancelSuppressFlush = false
		if s.activeTurn || s.snap.State == StateWorking || s.snap.State == StateBlocked {
			s.interruptFlushQueued = true
			prevActivity := s.snap.Activity
			s.snap.Activity = "__stopping__"
			drv := s.driver
			s.syncQueueLocked()
			s.rev.Add(1)
			s.mu.Unlock()
			s.notifyChange()
			err := drv.Cancel(context.Background())
			if err != nil {
				s.mu.Lock()
				s.interruptFlushQueued = false
				if !s.closed && s.snap.Activity == "__stopping__" {
					s.snap.Activity = prevActivity
				}
				s.rev.Add(1)
				s.mu.Unlock()
				s.notifyChange()
				return err
			}
			return nil
		}
		s.syncQueueLocked()
		s.mu.Unlock()
		s.notifyChange()
		return nil
	}

	s.queue = append(s.queue[:idx], s.queue[idx+1:]...)
	s.cancelSuppressFlush = false
	s.syncQueueLocked()
	drv, wireText, rec := s.prepareDispatchLocked(qp.Text, qp.Images)
	s.mu.Unlock()
	if rec != nil {
		DefaultHistory().Record(*rec)
	}
	s.notifyChange()
	return s.dispatchToDriver(context.Background(), drv, wireText, qp.Images)
}

// MoveQueuedPrompt reorders a queued prompt by delta positions (negative moves
// earlier / up, positive moves later / down), clamping to queue bounds.
// Returns true if the prompt moved.
func (s *Session) MoveQueuedPrompt(id string, delta int) bool {
	if s == nil || id == "" || delta == 0 {
		return false
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		res, err := pr.Action(context.Background(), ProxyActionRequest{
			Action:  "move_queued",
			QueueID: id,
			IntVal:  delta,
		})
		return err == nil && res != nil && res.BoolVal
	}
	idx := -1
	for i := range s.queue {
		if s.queue[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return false
	}
	target := idx + delta
	if target < 0 {
		target = 0
	} else if target >= len(s.queue) {
		target = len(s.queue) - 1
	}
	if target == idx {
		s.mu.Unlock()
		return false
	}
	qp := s.queue[idx]
	if target < idx {
		copy(s.queue[target+1:idx+1], s.queue[target:idx])
	} else {
		copy(s.queue[idx:target], s.queue[idx+1:target+1])
	}
	s.queue[target] = qp
	s.syncQueueLocked()
	s.mu.Unlock()
	s.notifyChange()
	return true
}

// DrainQueue clears post-cancel auto-flush suppression and immediately
// dispatches the head queued prompt if the session is currently idle.
func (s *Session) DrainQueue() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		closed := s.closed || s.remoteExited
		s.mu.Unlock()
		if closed {
			return fmt.Errorf("agentproto: session closed")
		}
		_, err := pr.Action(context.Background(), ProxyActionRequest{
			Action: "drain_queue",
		})
		return err
	}
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("agentproto: session closed")
	}
	wasPaused := s.cancelSuppressFlush
	s.cancelSuppressFlush = false
	busy := s.activeTurn || s.snap.State == StateWorking || s.snap.State == StateBlocked || s.snap.State == StateStarting
	if !busy && s.driver != nil && len(s.queue) > 0 {
		next := s.queue[0]
		s.queue = s.queue[1:]
		s.syncQueueLocked()
		drv, wireText, rec := s.prepareDispatchLocked(next.Text, next.Images)
		s.mu.Unlock()
		if rec != nil {
			DefaultHistory().Record(*rec)
		}
		s.notifyChange()
		return s.dispatchToDriver(context.Background(), drv, wireText, next.Images)
	}
	s.syncQueueLocked()
	s.mu.Unlock()
	if wasPaused {
		s.notifyChange()
	}
	return nil
}

// RemoveQueuedPrompt removes one pending prompt from the local queue by ID.
func (s *Session) RemoveQueuedPrompt(id string) {
	if s == nil || id == "" {
		return
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		_, _ = pr.Action(context.Background(), ProxyActionRequest{
			Action:  "remove_queued",
			QueueID: id,
		})
		return
	}
	changed := false
	for i := range s.queue {
		if s.queue[i].ID == id {
			s.queue = append(s.queue[:i], s.queue[i+1:]...)
			s.syncQueueLocked()
			changed = true
			break
		}
	}
	s.mu.Unlock()
	if changed {
		s.notifyChange()
	}
}

// ClearQueue drops all queued prompts waiting for the current turn.
func (s *Session) ClearQueue() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		_, _ = pr.Action(context.Background(), ProxyActionRequest{
			Action: "clear_queue",
		})
		return
	}
	changed := len(s.queue) > 0
	s.queue = nil
	s.syncQueueLocked()
	s.mu.Unlock()
	if changed {
		s.notifyChange()
	}
}

func (s *Session) prepareDispatchLocked(text string, images []ImageBlock) (Driver, string, *SavedSession) {
	s.seq++
	ent := Entry{
		ID:        fmt.Sprintf("u-%d", s.seq),
		Kind:      EntryUser,
		Timestamp: time.Now(),
		Text:      text,
	}
	if len(images) > 0 {
		ent.Images = append([]ImageBlock(nil), images...)
	}
	s.snap.Entries = append(s.snap.Entries, ent)
	s.snap.State = StateWorking
	s.snap.Activity = "__waiting__"
	now := time.Now()
	s.snap.TurnStartedAt = now
	s.snap.Err = ""
	s.snap.PromptSuggestion = ""
	s.activeTurn = true
	s.currentTurnID = ""
	s.compactPreCounted = false
	s.metrics.setModel(s.snap.Usage.Model)
	s.metrics.start(now)
	s.snap.Metrics = s.metrics.snapshot(now, false)
	drv := s.driver
	if s.snap.Title == "" && !s.titleAuthoritative {
		if t := SanitizeSessionTitle(text, 64); t != "" {
			s.snap.Title = t
		}
	}
	var rec *SavedSession
	if s.snap.SessionID != "" && !s.recordedHistory {
		s.recordedHistory = true
		recTitle := s.snap.Title
		if recTitle == "" {
			titleSrc := text
			if titleSrc == "" && len(images) > 0 {
				titleSrc = "[Image] " + images[0].Alt
			}
			recTitle = SanitizeSessionTitle(titleSrc, 64)
		}
		cp := s.buildSavedSessionLocked(recTitle, 1)
		rec = &cp
	}
	wireText := text
	if wireText == "" && len(images) > 0 {
		wireText = "Analyze the attached image."
	}
	if s.pendingHandoff != "" {
		wireText = s.pendingHandoff + "\n\n---\nUser's next message (continue directly from the conversation above):\n" + wireText
		s.pendingHandoff = ""
	}
	return drv, wireText, rec
}

func (s *Session) dispatchToDriver(ctx context.Context, drv Driver, wireText string, images []ImageBlock) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var err error
	if len(images) > 0 {
		if md, ok := drv.(MultimodalDriver); ok {
			err = md.SendPromptWithImages(ctx, wireText, images)
		} else {
			var refs []string
			for _, ib := range images {
				if p := strings.TrimSpace(ib.Path); p != "" {
					refs = append(refs, "@"+p)
				}
			}
			if len(refs) > 0 {
				wireText = strings.Join(refs, " ") + "\n" + wireText
			}
			err = drv.SendPrompt(ctx, wireText)
		}
	} else {
		err = drv.SendPrompt(ctx, wireText)
	}
	if err != nil {
		s.mu.Lock()
		s.activeTurn = false
		if !s.closed && s.snap.State != StateExited {
			if s.snap.State == StateWorking {
				s.snap.State = StateError
			}
			s.snap.Err = err.Error()
			s.seq++
			s.snap.Entries = append(s.snap.Entries, Entry{
				ID:        fmt.Sprintf("err-%d", s.seq),
				Kind:      EntrySystem,
				Timestamp: time.Now(),
				Text:      err.Error(),
			})
		}
		s.mu.Unlock()
		s.notifyChange()
	}
	return err
}

// SetCwd updates the session's working directory and clears cached per-directory
// Allow Always rules whenever the normalized directory changes.
func (s *Session) SetCwd(cwd string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	changed := s.setCwdLocked(cwd)
	if changed {
		s.rev.Add(1)
	}
	s.mu.Unlock()
	if changed {
		s.notifyChange()
	}
}

func (s *Session) setCwdLocked(cwd string) bool {
	norm := normalizeRuleCwd(cwd)
	changed := s.snap.Cwd != cwd
	cwdSwitched := norm != s.lastRuleCwd
	s.snap.Cwd = cwd
	if cwdSwitched {
		s.lastRuleCwd = norm
		s.allowAlways = nil
		s.syncAllowAlwaysLocked()
		changed = true
	}
	return changed
}

func (s *Session) syncAllowAlwaysLocked() {
	if len(s.allowAlways) == 0 {
		s.snap.AllowAlwaysKeys = nil
		return
	}
	seen := map[string]bool{}
	var keys []string
	for _, tools := range s.allowAlways {
		for tool, ok := range tools {
			if ok && !seen[tool] {
				seen[tool] = true
				keys = append(keys, tool)
			}
		}
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		s.snap.AllowAlwaysKeys = nil
		return
	}
	s.snap.AllowAlwaysKeys = keys
}

func (s *Session) buildSavedSessionLocked(title string, minMessages int) SavedSession {
	msgCount := len(s.snap.Entries)
	if msgCount < minMessages {
		msgCount = minMessages
	}
	return SavedSession{
		AgentID:         s.snap.AgentID,
		SessionID:       s.snap.SessionID,
		ParentSessionID: s.snap.ParentSessionID,
		SessionFile:     s.snap.SessionFile,
		TargetID:        s.snap.TargetID,
		Cwd:             s.snap.Cwd,
		Title:           title,
		Model:           s.snap.Usage.Model,
		MessageCount:    msgCount,
		InputTokens:     s.snap.Usage.InputTokens,
		OutputTokens:    s.snap.Usage.OutputTokens,
		CacheReadTokens: s.snap.Usage.CacheReadTokens,
		CostUSD:         s.snap.Usage.CostUSD,
		Source:          "gotta",
	}
}

// AllowAlwaysRule reports whether (cwd, toolKey) has an active Allow Always rule.
func (s *Session) AllowAlwaysRule(cwd, toolKey string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isAllowedAlwaysLocked(cwd, toolKey)
}

func (s *Session) isAllowedAlwaysLocked(cwd, toolKey string) bool {
	normCwd := normalizeRuleCwd(cwd)
	normTool := strings.ToLower(strings.TrimSpace(toolKey))
	if normTool == "" || len(s.allowAlways) == 0 {
		return false
	}
	if normCwd != s.lastRuleCwd && s.lastRuleCwd != "" {
		return false
	}
	return s.allowAlways[normCwd][normTool]
}

// RecordAllowAlways saves a per-directory Allow Always rule for non-destructive
// approvals keyed by (normalizedCWD, toolKey).
func (s *Session) RecordAllowAlways(cwd, toolKey string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		_, _ = pr.Action(context.Background(), ProxyActionRequest{
			Action:  "record_allow_always",
			Cwd:     cwd,
			ToolKey: toolKey,
		})
		return
	}
	changed := s.recordAllowAlwaysLocked(cwd, toolKey)
	s.mu.Unlock()
	if changed {
		s.notifyChange()
	}
}

func (s *Session) recordAllowAlwaysLocked(cwd, toolKey string) bool {
	normCwd := normalizeRuleCwd(cwd)
	normTool := strings.ToLower(strings.TrimSpace(toolKey))
	if normTool == "" {
		return false
	}
	if normCwd != s.lastRuleCwd {
		s.lastRuleCwd = normCwd
		s.allowAlways = nil
	}
	if s.allowAlways == nil {
		s.allowAlways = map[string]map[string]bool{}
	}
	if s.allowAlways[normCwd] == nil {
		s.allowAlways[normCwd] = map[string]bool{}
	}
	if s.allowAlways[normCwd][normTool] {
		return false
	}
	s.allowAlways[normCwd][normTool] = true
	s.syncAllowAlwaysLocked()
	return true
}

// RevokeAllowAlways removes one cached Allow Always rule by key.
func (s *Session) RevokeAllowAlways(key string) {
	if s == nil {
		return
	}
	normTool := strings.ToLower(strings.TrimSpace(key))
	if normTool == "" {
		return
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		_, _ = pr.Action(context.Background(), ProxyActionRequest{
			Action:  "revoke_allow_always",
			ToolKey: normTool,
		})
		return
	}
	changed := false
	for dir, tools := range s.allowAlways {
		if tools[normTool] {
			delete(tools, normTool)
			changed = true
			if len(tools) == 0 {
				delete(s.allowAlways, dir)
			}
		}
	}
	if len(s.allowAlways) == 0 {
		s.allowAlways = nil
	}
	if changed {
		s.syncAllowAlwaysLocked()
		s.rev.Add(1)
	}
	s.mu.Unlock()
	if changed {
		s.notifyChange()
	}
}

// ClearAllowAlways removes all cached per-directory Allow Always rules.
func (s *Session) ClearAllowAlways() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		_, _ = pr.Action(context.Background(), ProxyActionRequest{
			Action: "clear_allow_always",
		})
		return
	}
	had := len(s.allowAlways) > 0 || len(s.snap.AllowAlwaysKeys) > 0
	s.allowAlways = nil
	s.syncAllowAlwaysLocked()
	if had {
		s.rev.Add(1)
	}
	s.mu.Unlock()
	if had {
		s.notifyChange()
	}
}

// ActiveAllowAlwaysKeys returns a sorted copy of the currently active Allow
// Always rule keys for this session's working directory.
func (s *Session) ActiveAllowAlwaysKeys() []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.snap.AllowAlwaysKeys) == 0 {
		return nil
	}
	return append([]string(nil), s.snap.AllowAlwaysKeys...)
}

// AllowAlwaysRules returns a snapshot copy of active per-directory rules.
func (s *Session) AllowAlwaysRules() map[string][]string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.allowAlways) == 0 {
		if len(s.snap.AllowAlwaysKeys) == 0 {
			return nil
		}
		dir := normalizeRuleCwd(s.snap.Cwd)
		return map[string][]string{dir: append([]string(nil), s.snap.AllowAlwaysKeys...)}
	}
	out := make(map[string][]string, len(s.allowAlways))
	for dir, tools := range s.allowAlways {
		for tool, ok := range tools {
			if ok {
				out[dir] = append(out[dir], tool)
			}
		}
		sort.Strings(out[dir])
	}
	return out
}

// RespondApproval resolves a pending permission/approval prompt on the session.
func (s *Session) RespondApproval(approvalID, optionID, chosenLabel string, allow bool) error {
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		closed := s.closed || s.remoteExited
		s.mu.Unlock()
		if closed {
			return fmt.Errorf("agentproto: session closed")
		}
		_, err := pr.Action(context.Background(), ProxyActionRequest{
			Action:     "respond_approval",
			ApprovalID: approvalID,
			OptionID:   optionID,
			Label:      chosenLabel,
			Allow:      allow,
		})
		return err
	}
	var pending Entry
	hasPending := false
	if s.snap.PendingApproval != nil && s.snap.PendingApproval.ApprovalID == approvalID {
		pending = *s.snap.PendingApproval
		pending.Options = append([]ApprovalOption(nil), s.snap.PendingApproval.Options...)
		hasPending = true
	} else {
		for i := len(s.snap.Entries) - 1; i >= 0; i-- {
			if s.snap.Entries[i].Kind == EntryApproval && s.snap.Entries[i].ApprovalID == approvalID {
				pending = s.snap.Entries[i]
				pending.Options = append([]ApprovalOption(nil), s.snap.Entries[i].Options...)
				hasPending = true
				break
			}
		}
	}
	if allow && hasPending && !pending.Destructive && isAllowAlwaysChoice(optionID, chosenLabel, pending.Options) {
		if tk := approvalToolKey(pending.ToolName, pending.Text, pending.Command); tk != "" {
			s.recordAllowAlwaysLocked(s.snap.Cwd, tk)
		}
	}
	if s.driver == nil && hasPending {
		// In-memory demo mode.
		s.markApprovalResolvedLocked(approvalID, chosenLabel, allow)
		s.mu.Unlock()
		s.notifyChange()
		return nil
	}
	if s.closed || s.driver == nil {
		s.mu.Unlock()
		return fmt.Errorf("agentproto: session closed")
	}
	s.markApprovalResolvedLocked(approvalID, chosenLabel, allow)
	drv := s.driver
	s.mu.Unlock()
	s.notifyChange()
	return drv.RespondApproval(context.Background(), approvalID, optionID, allow)
}

func (s *Session) markApprovalResolvedLocked(approvalID, chosenLabel string, allow bool) {
	if s.snap.PendingApproval != nil && s.snap.PendingApproval.ApprovalID == approvalID {
		s.snap.PendingApproval.Resolved = true
		s.snap.PendingApproval.ChosenLabel = chosenLabel
		s.snap.PendingApproval = nil
	}
	for i := len(s.snap.Entries) - 1; i >= 0; i-- {
		if s.snap.Entries[i].Kind == EntryApproval && s.snap.Entries[i].ApprovalID == approvalID {
			s.snap.Entries[i].Resolved = true
			s.snap.Entries[i].ChosenLabel = chosenLabel
			break
		}
	}
	if s.snap.State == StateBlocked {
		s.metrics.onApprovalResolved(time.Now())
		_, isClaude := s.driver.(*claudeDriver)
		if allow || isClaude {
			s.snap.State = StateWorking
		} else {
			s.snap.State = StateDone
		}
	}
}

// RespondQuestions resolves a pending interactive multi-question prompt on the session.
// Raw answers are delivered to the driver while any secret question values are masked
// inside the stored session snapshot.
func (s *Session) RespondQuestions(approvalID string, answers map[string][]string, chosenLabel string, submitted bool) error {
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		closed := s.closed || s.remoteExited
		s.mu.Unlock()
		if closed {
			return fmt.Errorf("agentproto: session closed")
		}
		_, err := pr.Action(context.Background(), ProxyActionRequest{
			Action:     "respond_questions",
			ApprovalID: approvalID,
			Answers:    cloneAnswerMap(answers),
			Label:      chosenLabel,
			Allow:      submitted,
		})
		return err
	}
	var pending Entry
	hasPending := false
	if s.snap.PendingApproval != nil && s.snap.PendingApproval.ApprovalID == approvalID {
		pending = *s.snap.PendingApproval
		pending.Questions = cloneUserQuestions(s.snap.PendingApproval.Questions)
		hasPending = true
	} else {
		for i := len(s.snap.Entries) - 1; i >= 0; i-- {
			if s.snap.Entries[i].Kind == EntryApproval && s.snap.Entries[i].ApprovalID == approvalID {
				pending = s.snap.Entries[i]
				pending.Questions = cloneUserQuestions(s.snap.Entries[i].Questions)
				hasPending = true
				break
			}
		}
	}
	displayAnswers := cloneAnswerMap(answers)
	if submitted && displayAnswers != nil {
		for _, q := range pending.Questions {
			if !q.IsSecret {
				continue
			}
			if vals := displayAnswers[q.ID]; len(vals) > 0 {
				masked := make([]string, len(vals))
				for i, v := range vals {
					if strings.TrimSpace(v) != "" {
						masked[i] = "••••••"
					}
				}
				displayAnswers[q.ID] = masked
			}
		}
	}
	if strings.TrimSpace(chosenLabel) == "" {
		if !submitted {
			chosenLabel = "Cancelled"
		} else {
			var parts []string
			for _, q := range pending.Questions {
				for _, v := range displayAnswers[q.ID] {
					if tv := strings.TrimSpace(v); tv != "" {
						parts = append(parts, tv)
					}
				}
			}
			if len(parts) > 0 {
				chosenLabel = strings.Join(parts, ", ")
			} else {
				chosenLabel = "Submitted"
			}
		}
	}
	if s.driver == nil && hasPending {
		s.markQuestionsResolvedLocked(approvalID, displayAnswers, chosenLabel, submitted, len(pending.Questions) > 0)
		s.mu.Unlock()
		s.notifyChange()
		return nil
	}
	if s.closed || s.driver == nil {
		s.mu.Unlock()
		return fmt.Errorf("agentproto: session closed")
	}
	s.markQuestionsResolvedLocked(approvalID, displayAnswers, chosenLabel, submitted, len(pending.Questions) > 0)
	drv := s.driver
	s.mu.Unlock()
	s.notifyChange()
	if qd, ok := drv.(QuestionDriver); ok {
		return qd.RespondQuestions(context.Background(), approvalID, answers, submitted)
	}
	firstVal := ""
	for _, q := range pending.Questions {
		if vals := answers[q.ID]; len(vals) > 0 && strings.TrimSpace(vals[0]) != "" {
			firstVal = strings.TrimSpace(vals[0])
			break
		}
	}
	if firstVal == "" {
		for _, vals := range answers {
			if len(vals) > 0 && strings.TrimSpace(vals[0]) != "" {
				firstVal = strings.TrimSpace(vals[0])
				break
			}
		}
	}
	return drv.RespondApproval(context.Background(), approvalID, firstVal, submitted)
}

func (s *Session) markQuestionsResolvedLocked(approvalID string, displayAnswers map[string][]string, chosenLabel string, submitted, isQuestion bool) {
	if s.snap.PendingApproval != nil && s.snap.PendingApproval.ApprovalID == approvalID {
		s.snap.PendingApproval.Resolved = true
		s.snap.PendingApproval.ChosenLabel = chosenLabel
		s.snap.PendingApproval.QuestionAnswers = cloneAnswerMap(displayAnswers)
		s.snap.PendingApproval = nil
	}
	for i := len(s.snap.Entries) - 1; i >= 0; i-- {
		if s.snap.Entries[i].Kind == EntryApproval && s.snap.Entries[i].ApprovalID == approvalID {
			s.snap.Entries[i].Resolved = true
			s.snap.Entries[i].ChosenLabel = chosenLabel
			s.snap.Entries[i].QuestionAnswers = cloneAnswerMap(displayAnswers)
			break
		}
	}
	if s.snap.State == StateBlocked {
		s.metrics.onApprovalResolved(time.Now())
		if submitted || (isQuestion && s.activeTurn) {
			s.snap.State = StateWorking
		} else {
			s.snap.State = StateDone
		}
	}
}

func pickAutoAllowOption(opts []ApprovalOption) (optID, label string, ok bool) {
	for _, o := range opts {
		k := strings.ToLower(strings.TrimSpace(o.Kind))
		if k == "allow_once" || k == "allow_always" {
			return o.ID, o.Label, true
		}
	}
	for _, o := range opts {
		k := strings.ToLower(strings.TrimSpace(o.Kind))
		if !strings.Contains(k, "reject") && !strings.Contains(k, "deny") && !strings.Contains(k, "cancel") {
			return o.ID, o.Label, true
		}
	}
	return "", "", false
}

func isModeYoloName(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "yolo", "turbo", "always-proceed", "bypasspermissions", "bypass_permissions":
		return true
	}
	return false
}

// SetYolo toggles auto-approval of permissions for this session.
func (s *Session) SetYolo(enabled bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.snap.Yolo = enabled
		s.mu.Unlock()
		s.notifyChange()
		_, _ = pr.Action(context.Background(), ProxyActionRequest{
			Action:  "set_yolo",
			BoolVal: enabled,
		})
		return
	}
	s.snap.Yolo = enabled
	drv := s.driver
	var pendingID, pendingOptID, pendingLabel string
	var approvePending bool
	if enabled && s.snap.PendingApproval != nil {
		pendingID = s.snap.PendingApproval.ApprovalID
		pendingOptID, pendingLabel, approvePending = pickAutoAllowOption(s.snap.PendingApproval.Options)
	}
	s.mu.Unlock()
	if cd, ok := drv.(CommandDriver); ok {
		cd.SetYolo(enabled)
	}
	s.notifyChange()
	if approvePending && pendingID != "" {
		_ = s.RespondApproval(pendingID, pendingOptID, pendingLabel, true)
	}
}

// SetModel updates the active model via the underlying structured driver.
func (s *Session) SetModel(ctx context.Context, model string) error {
	model = strings.TrimSpace(model)
	if s == nil || model == "" {
		return nil
	}
	s.mu.Lock()
	prevModel := s.snap.Usage.Model
	prevThinking := append([]string(nil), s.snap.AvailableThinking...)
	prevThinkLvl := s.snap.ThinkingLevel
	prevCtxWin := s.snap.ContextWindow

	wireModel := model
	if opt, ok := findModelOption(s.snap.AvailableModels, model); ok {
		if opt.ID != "" {
			wireModel = opt.ID
		}
		if len(opt.ThinkingLevels) > 0 {
			s.snap.AvailableThinking = append([]string(nil), opt.ThinkingLevels...)
		} else if modelsTrackThinking(s.snap.AvailableModels, s.snap.Protocol) {
			s.snap.AvailableThinking = nil
			s.snap.ThinkingLevel = ""
		}
		if opt.ContextWindow > 0 {
			s.snap.ContextWindow = opt.ContextWindow
		}
	}
	s.snap.Usage.Model = wireModel
	s.metrics.setModel(wireModel)
	rollback := func() {
		s.mu.Lock()
		if s.snap.Usage.Model == wireModel {
			s.snap.Usage.Model = prevModel
			s.metrics.setModel(prevModel)
			s.snap.AvailableThinking = prevThinking
			s.snap.ThinkingLevel = prevThinkLvl
			s.snap.ContextWindow = prevCtxWin
		}
		s.mu.Unlock()
		s.notifyChange()
	}
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		s.notifyChange()
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := pr.Action(ctx, ProxyActionRequest{
			Action: "set_model",
			StrVal: wireModel,
		})
		if err != nil {
			rollback()
			return err
		}
		return nil
	}
	drv := s.driver
	s.mu.Unlock()
	s.notifyChange()
	if cd, ok := drv.(CommandDriver); ok {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := cd.SetModel(ctx, wireModel); err != nil {
			rollback()
			s.recordSystemError(err)
			return err
		}
	}
	return nil
}

// SetThinking updates reasoning/thinking depth (off|low|medium|high|xhigh...).
func (s *Session) SetThinking(ctx context.Context, level string) error {
	level = strings.TrimSpace(level)
	if s == nil || level == "" {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		prev := s.snap.ThinkingLevel
		s.snap.ThinkingLevel = level
		s.mu.Unlock()
		s.notifyChange()
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := pr.Action(ctx, ProxyActionRequest{
			Action: "set_thinking",
			StrVal: level,
		})
		if err != nil {
			s.mu.Lock()
			if s.snap.ThinkingLevel == level {
				s.snap.ThinkingLevel = prev
			}
			s.mu.Unlock()
			s.notifyChange()
		}
		return err
	}
	prev := s.snap.ThinkingLevel
	s.snap.ThinkingLevel = level
	drv := s.driver
	s.mu.Unlock()
	s.notifyChange()
	if cd, ok := drv.(CommandDriver); ok {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := cd.SetThinking(ctx, level); err != nil {
			s.mu.Lock()
			if s.snap.ThinkingLevel == level {
				s.snap.ThinkingLevel = prev
			}
			s.mu.Unlock()
			s.notifyChange()
			s.recordSystemError(err)
			return err
		}
	}
	return nil
}

// SetMode switches the active execution, permission, or collaboration mode.
// SetPermissionMode updates the session's runtime permission mode when
// supported by the driver (e.g. MiniMax Code ACP `_permission` configOption).
func (s *Session) SetPermissionMode(ctx context.Context, mode string) error {
	mode = strings.TrimSpace(mode)
	if s == nil || mode == "" {
		return nil
	}
	s.mu.Lock()
	drv := s.driver
	s.mu.Unlock()
	pd, ok := drv.(PermissionModeDriver)
	if !ok {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := pd.SetPermissionMode(ctx, mode); err != nil {
		return err
	}
	s.mu.Lock()
	s.snap.PermissionMode = mode
	s.mu.Unlock()
	s.notifyChange()
	return nil
}

func syncAgyYoloForMode(snap *Snapshot, mode string) {
	if strings.EqualFold(snap.AgentID, "agy") && mode != "" {
		snap.Yolo = strings.EqualFold(mode, "yolo") || strings.EqualFold(mode, "turbo") || strings.EqualFold(mode, "always-proceed")
	}
}

// SetMode switches the active execution, permission, or collaboration mode.
func (s *Session) SetMode(ctx context.Context, mode string) error {
	mode = strings.TrimSpace(mode)
	if s == nil || mode == "" {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.snap.Mode = mode
		syncAgyYoloForMode(&s.snap, mode)
		s.mu.Unlock()
		s.notifyChange()
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := pr.Action(ctx, ProxyActionRequest{
			Action: "set_mode",
			StrVal: mode,
		})
		return err
	}
	s.snap.Mode = mode
	syncAgyYoloForMode(&s.snap, mode)
	drv := s.driver
	var pendingID, pendingOptID, pendingLabel string
	var approvePending bool
	if isModeYoloName(mode) && s.snap.PendingApproval != nil {
		pendingID = s.snap.PendingApproval.ApprovalID
		pendingOptID, pendingLabel, approvePending = pickAutoAllowOption(s.snap.PendingApproval.Options)
	}
	s.mu.Unlock()
	s.notifyChange()
	if md, ok := drv.(ModeDriver); ok {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := md.SetMode(ctx, mode); err != nil {
			s.recordSystemError(err)
			return err
		}
	}
	if approvePending && pendingID != "" {
		_ = s.RespondApproval(pendingID, pendingOptID, pendingLabel, true)
	}
	return nil
}

// SetFastMode toggles fast speed tier on supported agents (e.g. Codex serviceTier=fast, Claude /fast).
func (s *Session) SetFastMode(ctx context.Context, enabled bool) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.snap.FastMode = enabled
		s.mu.Unlock()
		s.notifyChange()
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := pr.Action(ctx, ProxyActionRequest{
			Action:  "set_fast_mode",
			BoolVal: enabled,
		})
		return err
	}
	s.snap.FastMode = enabled
	drv := s.driver
	s.mu.Unlock()
	s.notifyChange()
	if md, ok := drv.(ModeDriver); ok {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := md.SetFastMode(ctx, enabled); err != nil {
			s.recordSystemError(err)
			return err
		}
	}
	return nil
}

// Compact triggers context compaction on drivers that support it (Pi/Claude/Codex/ACP).
func (s *Session) Compact(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.snap.Activity = "__compacting__"
		s.mu.Unlock()
		s.notifyChange()
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := pr.Action(ctx, ProxyActionRequest{
			Action: "compact",
		})
		return err
	}
	drv := s.driver
	genBefore := s.compactEventCount
	s.snap.Activity = "__compacting__"
	s.seq++
	s.snap.Entries = append(s.snap.Entries, Entry{
		ID:        fmt.Sprintf("sys-%d", s.seq),
		Kind:      EntrySystem,
		Timestamp: time.Now(),
		Text:      "Context compaction requested (/compact)",
	})
	s.mu.Unlock()
	s.notifyChange()
	if cd, ok := drv.(CommandDriver); ok {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := cd.Compact(ctx); err != nil {
			s.recordSystemError(err)
			return err
		}
	}
	s.mu.Lock()
	if !s.closed && s.compactEventCount == genBefore {
		s.snap.CompactionCount++
		s.snap.LastCompactedAt = time.Now()
		s.compactPreCounted = true
		if drv == nil && s.snap.Activity == "__compacting__" {
			s.snap.Activity = ""
		}
		s.rev.Add(1)
	}
	s.mu.Unlock()
	s.notifyChange()
	return nil
}

// Clear resets the conversation inside the active structured session.
func (s *Session) Clear(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.snap.Activity = "__clearing__"
		s.snap.Title = ""
		s.mu.Unlock()
		s.notifyChange()
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := pr.Action(ctx, ProxyActionRequest{
			Action: "clear",
		})
		return err
	}
	drv := s.driver
	s.snap.Entries = nil
	s.snap.PendingApproval = nil
	s.toolIdx = map[string]int{}
	s.widgetIdx = map[string]int{}
	s.activityIdx = map[string]int{}
	s.activeTurn = false
	s.currentTurnID = ""
	s.compactPreCounted = false
	s.hasExplicitCost = false
	s.cancelSuppressFlush = false
	s.queue = nil
	s.syncQueueLocked()
	s.snap.Artifacts = nil
	s.snap.CompactionCount = 0
	s.snap.LastCompactedAt = time.Time{}
	s.snap.LastCacheWriteAt = time.Time{}
	s.snap.CacheTTLSeconds = 0
	s.snap.Usage.CostUSD = 0
	s.snap.State = StateIdle
	s.snap.Activity = ""
	s.snap.Title = ""
	s.titleAuthoritative = false
	s.seq++
	s.snap.Entries = append(s.snap.Entries, Entry{
		ID:        fmt.Sprintf("sys-%d", s.seq),
		Kind:      EntrySystem,
		Timestamp: time.Now(),
		Text:      "Started a new session (/clear)",
	})
	s.trimEntriesLocked()
	s.rev.Add(1)
	s.mu.Unlock()
	s.notifyChange()
	if cd, ok := drv.(CommandDriver); ok {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := cd.ClearSession(ctx); err != nil {
			s.recordSystemError(err)
			return err
		}
	}
	return nil
}

// ListRemoteSessions asks drivers implementing SessionLister for recent sessions.
func (s *Session) ListRemoteSessions(ctx context.Context) []SavedSession {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := pr.Action(ctx, ProxyActionRequest{
			Action: "list_remote_sessions",
		})
		if err == nil && res != nil {
			return res.RemoteSessions
		}
		return nil
	}
	drv := s.driver
	s.mu.Unlock()
	if sl, ok := drv.(SessionLister); ok {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := sl.ListSessions(ctx)
		if err == nil {
			return res
		}
	}
	return nil
}

// Fork branches the active conversation natively on drivers implementing ForkDriver
// (e.g. Codex thread/fork, ACP session/fork) and returns the new session ID.
func (s *Session) Fork(ctx context.Context, lastTurnID string) (string, error) {
	if s == nil {
		return "", fmt.Errorf("session is nil")
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := pr.Action(ctx, ProxyActionRequest{Action: "fork", StrVal: lastTurnID})
		if err != nil {
			return "", err
		}
		if res != nil {
			return res.StrVal, nil
		}
		return "", nil
	}
	drv := s.driver
	s.mu.Unlock()
	fd, ok := drv.(ForkDriver)
	if !ok {
		return "", fmt.Errorf("native fork not supported by this agent")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return fd.ForkSession(ctx, lastTurnID, false)
}

// AskSideQuestion runs an ephemeral /btw side question against the current context
// and streams the response into a collapsible BTW ActivityCard without altering
// the main conversation turn.
func (s *Session) AskSideQuestion(ctx context.Context, question string) (string, error) {
	question = strings.TrimSpace(question)
	if s == nil || question == "" {
		return "", nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := pr.Action(ctx, ProxyActionRequest{Action: "btw", Text: question})
		if err != nil {
			return "", err
		}
		if res != nil {
			return res.StrVal, nil
		}
		return "", nil
	}
	drv := s.driver
	s.mu.Unlock()
	sq, ok := drv.(SideQuestionDriver)
	if !ok {
		return "", fmt.Errorf("/btw side question is not supported by this agent")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cardID := fmt.Sprintf("btw-%d", time.Now().UnixNano())
	card := ActivityCard{
		ID:        cardID,
		Kind:      "btw",
		Title:     "BTW",
		Status:    "running",
		Prompt:    question,
		StartedAt: time.Now(),
	}
	s.UpsertActivity(card)
	var buf strings.Builder
	ans, err := sq.AskSideQuestion(ctx, question, func(delta string) {
		if delta == "" {
			return
		}
		buf.WriteString(delta)
		card.Output = buf.String()
		card.UpdatedAt = time.Now()
		s.UpsertActivity(card)
	})
	if err != nil {
		card.Status = "error"
		if ans != "" {
			card.Output = ans
		} else {
			card.Detail = err.Error()
		}
		card.UpdatedAt = time.Now()
		s.UpsertActivity(card)
		return "", err
	}
	if ans != "" {
		card.Output = ans
	} else {
		card.Output = buf.String()
	}
	card.Status = "done"
	card.UpdatedAt = time.Now()
	s.UpsertActivity(card)
	return card.Output, nil
}

// StartReview launches a native code review turn (e.g. Codex review/start).
func (s *Session) StartReview(ctx context.Context, target string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := pr.Action(ctx, ProxyActionRequest{Action: "review", StrVal: target})
		return err
	}
	drv := s.driver
	s.mu.Unlock()
	rd, ok := drv.(ReviewDriver)
	if !ok {
		return fmt.Errorf("native /review is not supported by this agent")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := rd.StartReview(ctx, target); err != nil {
		s.recordSystemError(err)
		return err
	}
	return nil
}

// SetGoal sets the thread's active objective on drivers implementing GoalDriver.
func (s *Session) SetGoal(ctx context.Context, objective string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := pr.Action(ctx, ProxyActionRequest{Action: "set_goal", StrVal: objective})
		return err
	}
	drv := s.driver
	s.mu.Unlock()
	gd, ok := drv.(GoalDriver)
	if !ok {
		return fmt.Errorf("/goal tracking is not supported by this agent")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := gd.SetGoal(ctx, objective); err != nil {
		s.recordSystemError(err)
		return err
	}
	return nil
}

// ClearGoal clears the thread's active objective on drivers implementing GoalDriver.
func (s *Session) ClearGoal(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := pr.Action(ctx, ProxyActionRequest{Action: "clear_goal"})
		return err
	}
	drv := s.driver
	s.mu.Unlock()
	gd, ok := drv.(GoalDriver)
	if !ok {
		return fmt.Errorf("/goal tracking is not supported by this agent")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := gd.ClearGoal(ctx); err != nil {
		s.recordSystemError(err)
		return err
	}
	return nil
}

// GetGoal returns the thread's active objective from drivers implementing GoalDriver.
func (s *Session) GetGoal(ctx context.Context) (string, error) {
	if s == nil {
		return "", nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := pr.Action(ctx, ProxyActionRequest{Action: "get_goal"})
		if err != nil {
			return "", err
		}
		if res != nil {
			return res.StrVal, nil
		}
		return "", nil
	}
	drv := s.driver
	s.mu.Unlock()
	gd, ok := drv.(GoalDriver)
	if !ok {
		return "", fmt.Errorf("/goal tracking is not supported by this agent")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return gd.GetGoal(ctx)
}

// RevertTurn reverts the conversation to before the given turn (or the latest turn when empty).
func (s *Session) RevertTurn(ctx context.Context, beforeTurnID string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := pr.Action(ctx, ProxyActionRequest{Action: "revert", StrVal: beforeTurnID})
		return err
	}
	drv := s.driver
	s.mu.Unlock()
	rd, ok := drv.(RevertDriver)
	if !ok {
		return fmt.Errorf("/revert is not supported by this agent")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := rd.RevertTurn(ctx, beforeTurnID); err != nil {
		s.recordSystemError(err)
		return err
	}
	return nil
}

// RunShellCommand executes a shell command directly in the agent's thread context.
func (s *Session) RunShellCommand(ctx context.Context, command string) (string, error) {
	command = strings.TrimSpace(command)
	if s == nil || command == "" {
		return "", nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := pr.Action(ctx, ProxyActionRequest{Action: "shell", StrVal: command})
		if err != nil {
			return "", err
		}
		if res != nil {
			return res.StrVal, nil
		}
		return "", nil
	}
	drv := s.driver
	s.mu.Unlock()
	sd, ok := drv.(ShellDriver)
	if !ok {
		return "", fmt.Errorf("/shell is not supported by this agent")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	out, err := sd.RunShellCommand(ctx, command)
	if err != nil {
		s.recordSystemError(err)
		return "", err
	}
	return out, nil
}

// RenameSession renames the active session/thread natively on drivers implementing RenameDriver.
func (s *Session) RenameSession(ctx context.Context, title string) error {
	title = strings.TrimSpace(title)
	if s == nil || title == "" {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := pr.Action(ctx, ProxyActionRequest{Action: "rename", StrVal: title})
		return err
	}
	drv := s.driver
	s.mu.Unlock()
	rd, ok := drv.(RenameDriver)
	if !ok {
		return fmt.Errorf("native /rename is not supported by this agent")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	err := rd.RenameSession(ctx, title)
	if err == nil {
		s.applyEvent(Event{Kind: "session_title", Title: title, TitleAuthoritative: true})
	}
	return err
}

// RefreshCatalog refreshes live skills, plugins, and apps from the active driver.
func (s *Session) RefreshCatalog(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := pr.Action(ctx, ProxyActionRequest{Action: "refresh_catalog"})
		return err
	}
	drv := s.driver
	s.mu.Unlock()
	rd, ok := drv.(RefreshCatalogDriver)
	if !ok {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return rd.RefreshCatalog(ctx)
}

// DismissActivity hides a dismissible inline card (such as a BTW side-question).
func (s *Session) DismissActivity(id string) {
	id = strings.TrimSpace(id)
	if s == nil || id == "" {
		return
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		_, _ = pr.Action(context.Background(), ProxyActionRequest{Action: "dismiss_activity", StrVal: id})
		return
	}
	if idx, ok := s.activityIdx[id]; ok && idx >= 0 && idx < len(s.snap.Entries) && s.snap.Entries[idx].Activity != nil {
		cp := cloneActivityCard(s.snap.Entries[idx].Activity)
		cp.Dismissed = true
		s.snap.Entries[idx].Activity = cp
	}
	s.mu.Unlock()
	s.notifyChange()
}

func (s *Session) recordSystemError(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	s.seq++
	s.snap.Entries = append(s.snap.Entries, Entry{
		ID:        fmt.Sprintf("err-%d", s.seq),
		Kind:      EntrySystem,
		Timestamp: time.Now(),
		Text:      err.Error(),
	})
	s.mu.Unlock()
	s.notifyChange()
}

func isCancelDisconnectErr(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "daemon client closed") ||
		strings.Contains(low, "daemon connection unavailable") ||
		strings.Contains(low, "ssh: not connected") ||
		strings.Contains(low, "use of closed network connection") ||
		strings.Contains(low, "broken pipe") ||
		strings.Contains(low, "connection reset") ||
		strings.Contains(low, "session closed") ||
		strings.Contains(low, "not found")
}

// Cancel interrupts the active agent turn and suppresses auto-flushing the next
// queued prompt on the resulting turn_done until the next explicit user send.
func (s *Session) Cancel() error {
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		prevActivity := s.snap.Activity
		s.snap.Activity = "__stopping__"
		s.rev.Add(1)
		s.mu.Unlock()
		s.notifyChange()
		_, err := pr.Action(context.Background(), ProxyActionRequest{
			Action: "cancel",
		})
		if err != nil {
			s.mu.Lock()
			if !s.closed {
				if isCancelDisconnectErr(err) {
					s.activeTurn = false
					if s.snap.State != StateExited {
						s.snap.State = StateError
					}
					if s.snap.Activity == "__stopping__" {
						s.snap.Activity = ""
					}
					s.snap.Err = err.Error()
				} else if s.snap.Activity == "__stopping__" {
					s.snap.Activity = prevActivity
				}
				s.rev.Add(1)
			}
			s.mu.Unlock()
			s.notifyChange()
		}
		return err
	}
	prevActivity := s.snap.Activity
	s.cancelSuppressFlush = true
	s.interruptFlushQueued = false
	s.syncQueueLocked()
	s.snap.Activity = "__stopping__"
	drv := s.driver
	s.trimEntriesLocked()
	s.rev.Add(1)
	s.mu.Unlock()
	s.notifyChange()
	if drv == nil {
		s.mu.Lock()
		if !s.closed && s.snap.Activity == "__stopping__" {
			s.snap.Activity = prevActivity
			s.rev.Add(1)
		}
		s.mu.Unlock()
		s.notifyChange()
		return nil
	}
	err := drv.Cancel(context.Background())
	if err != nil {
		s.mu.Lock()
		if !s.closed {
			if s.snap.Activity == "__stopping__" {
				s.snap.Activity = prevActivity
			}
			if isCancelDisconnectErr(err) {
				s.activeTurn = false
				if s.snap.State != StateExited {
					s.snap.State = StateError
				}
				s.snap.Err = err.Error()
			}
			s.rev.Add(1)
		}
		s.mu.Unlock()
		s.notifyChange()
	}
	return err
}

// Close shuts down the underlying agent transport (or detaches only the
// stream for a daemon-backed session, keeping the agent alive).
func (s *Session) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if s.proxy != nil {
		s.closed = true
		pr := s.proxy
		s.mu.Unlock()
		_ = pr.CloseStream()
		return
	}
	s.closed = true
	s.activeTurn = false
	s.cancelSuppressFlush = false
	s.queue = nil
	s.syncQueueLocked()
	drv := s.driver
	if s.snap.State != StateExited {
		s.snap.State = StateExited
	}
	exits := append([]func(){}, s.onExit...)
	s.trimEntriesLocked()
	s.rev.Add(1)
	s.mu.Unlock()
	if drv != nil {
		_ = drv.Close()
	}
	s.notifyChange()
	for _, fn := range exits {
		if fn != nil {
			fn()
		}
	}
}

// Exited reports whether the session has exited or been closed.
func (s *Session) Exited() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proxy != nil {
		return s.remoteExited || s.snap.State == StateExited
	}
	return s.closed || s.snap.State == StateExited
}

// OnChange subscribes to timeline or status changes (runs on background goroutines).
func (s *Session) OnChange(fn func()) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	s.onChg = append(s.onChg, fn)
	s.mu.Unlock()
}

// OnExit subscribes to process exit.
func (s *Session) OnExit(fn func()) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	already := s.closed || s.snap.State == StateExited
	if !already {
		s.onExit = append(s.onExit, fn)
	}
	s.mu.Unlock()
	if already {
		fn()
	}
}

func (s *Session) notifyChange() {
	s.rev.Add(1)
	s.mu.Lock()
	cbs := append([]func(){}, s.onChg...)
	s.mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
}

func (s *Session) applyEvent(ev Event) {
	s.mu.Lock()
	if s.closed || s.snap.State == StateExited {
		s.mu.Unlock()
		return
	}
	var fireExits []func()
	var recordSess *SavedSession
	var flushDrv Driver
	var flushText string
	var flushImgs []ImageBlock
	var autoApproveDrv Driver
	var autoApproveID string
	var autoApproveOpt string
	switch ev.Kind {
	case "session_id":
		s.snap.SessionID = ev.SessionID
		if s.driver != nil && ev.SessionID != "" && len(s.snap.Entries) > 0 {
			cp := s.buildSavedSessionLocked(s.snap.Title, 0)
			recordSess = &cp
		}
	case "resume_fallback":
		if s.pendingHandoff == "" && len(s.snap.Entries) > 0 {
			s.pendingHandoff = BuildHandoffContext(s.snap)
		}
		if msg := strings.TrimSpace(ev.Text); msg != "" {
			s.seq++
			s.snap.Entries = append(s.snap.Entries, Entry{
				ID:        fmt.Sprintf("sys-resume-fallback-%d", s.seq),
				Kind:      EntrySystem,
				Timestamp: time.Now(),
				Text:      msg,
			})
		}
	case "cwd":
		if c := strings.TrimSpace(ev.Cwd); c != "" {
			s.setCwdLocked(c)
		}
	case "turn_start":
		if tid := strings.TrimSpace(ev.TurnID); tid != "" {
			s.currentTurnID = tid
			for i := len(s.snap.Entries) - 1; i >= 0; i-- {
				if s.snap.Entries[i].TurnID == "" {
					s.snap.Entries[i].TurnID = tid
				}
				if s.snap.Entries[i].Kind == EntryUser {
					break
				}
			}
		}
	case "compacted":
		now := time.Now()
		s.compactEventCount++
		if s.compactPreCounted {
			s.compactPreCounted = false
		} else {
			s.snap.CompactionCount++
		}
		s.snap.LastCompactedAt = now
		if s.snap.Activity == "__compacting__" {
			s.snap.Activity = ""
		}
		txt := strings.TrimSpace(ev.Text)
		if txt == "" {
			txt = "Context compacted"
		}
		s.seq++
		s.snap.Entries = append(s.snap.Entries, Entry{
			ID:        fmt.Sprintf("sys-%d", s.seq),
			Kind:      EntrySystem,
			Timestamp: now,
			Text:      txt,
			TurnID:    s.currentTurnID,
		})
	case "session_title":
		raw := strings.TrimSpace(ev.Title)
		if raw == "" && ev.TitleAuthoritative {
			s.snap.Title = ""
			s.titleAuthoritative = false
		} else if t := SanitizeSessionTitle(raw, 64); t != "" {
			if ev.TitleAuthoritative || !s.titleAuthoritative || s.snap.Title == "" {
				s.snap.Title = t
				if ev.TitleAuthoritative {
					s.titleAuthoritative = true
				}
				if s.driver != nil && s.snap.SessionID != "" {
					cp := s.buildSavedSessionLocked(t, 0)
					recordSess = &cp
				}
			}
		}
	case "session_file":
		s.snap.SessionFile = ev.SessionFile
		if s.driver != nil && s.snap.SessionID != "" && ev.SessionFile != "" && len(s.snap.Entries) > 0 {
			cp := s.buildSavedSessionLocked(s.snap.Title, 0)
			recordSess = &cp
		}
	case "commands":
		s.snap.AvailableCommands = append([]SlashCommand(nil), ev.Commands...)
	case "mentions":
		s.snap.AvailableMentions = append([]SlashCommand(nil), ev.Mentions...)
	case "activity_upsert":
		if ev.Activity != nil {
			s.upsertActivityLocked(*ev.Activity)
		}
	case "goal":
		s.snap.Goal = ev.Goal
	case "diff":
		s.snap.DiffSummary = ev.DiffText
	case "models":
		s.snap.AvailableModels = cloneModelOptions(ev.Models)
		if opt, ok := findModelOption(s.snap.AvailableModels, s.snap.Usage.Model); ok {
			if len(s.snap.AvailableThinking) == 0 && len(opt.ThinkingLevels) > 0 {
				s.snap.AvailableThinking = append([]string(nil), opt.ThinkingLevels...)
			}
			if s.snap.ContextWindow == 0 && opt.ContextWindow > 0 {
				s.snap.ContextWindow = opt.ContextWindow
			}
		}
	case "mode":
		if ev.Mode != "" {
			s.snap.Mode = ev.Mode
			syncAgyYoloForMode(&s.snap, ev.Mode)
		}
		if len(ev.Modes) > 0 {
			s.snap.AvailableModes = append([]ModeOption(nil), ev.Modes...)
		}
	case "permission_mode":
		if ev.PermissionMode != "" {
			s.snap.PermissionMode = ev.PermissionMode
		}
		if len(ev.PermissionModes) > 0 {
			s.snap.AvailablePermissionModes = append([]ModeOption(nil), ev.PermissionModes...)
		}
	case "swarm_update":
		s.snap.Swarm = cloneSwarmState(ev.Swarm)
	case "fast_mode":
		if ev.FastMode != nil {
			s.snap.FastMode = *ev.FastMode
		}
		if ev.SupportsFastMode != nil {
			s.snap.SupportsFastMode = *ev.SupportsFastMode
			s.snap.Capabilities.FastMode = *ev.SupportsFastMode
		}
	case "thinking":
		if ev.ResetThinking {
			s.snap.ThinkingLevel = ev.ThinkingLevel
			s.snap.AvailableThinking = append([]string(nil), ev.ThinkingLevels...)
		} else {
			if ev.ThinkingLevel != "" {
				s.snap.ThinkingLevel = ev.ThinkingLevel
			}
			if len(ev.ThinkingLevels) > 0 {
				s.snap.AvailableThinking = append([]string(nil), ev.ThinkingLevels...)
			}
		}
	case "history":
		if len(ev.Entries) > 0 {
			hist := cloneEntries(ev.Entries)
			s.snap.Entries = append(hist, s.snap.Entries...)
			s.toolIdx = map[string]int{}
			for i, ent := range s.snap.Entries {
				if ent.Kind == EntryToolCall && ent.ID != "" {
					s.toolIdx[ent.ID] = i
				}
			}
			if s.snap.Title == "" && !s.titleAuthoritative {
				if t := firstRealUserTitleFromEntries(s.snap.Entries, 64); t != "" {
					s.snap.Title = t
				}
			}
		}
	case "system":
		if ev.Text != "" {
			s.seq++
			s.snap.Entries = append(s.snap.Entries, Entry{
				ID:        fmt.Sprintf("sys-%d", s.seq),
				Kind:      EntrySystem,
				Timestamp: time.Now(),
				Text:      ev.Text,
			})
		}
	case "user_text":
		s.appendTextDeltaLocked(EntryUser, ev.Text)
		if s.snap.Title == "" && !s.titleAuthoritative {
			if t := firstRealUserTitleFromEntries(s.snap.Entries, 64); t != "" {
				s.snap.Title = t
			}
		}
	case "image":
		if ev.Image != nil {
			n := len(s.snap.Entries)
			if n > 0 && s.snap.Entries[n-1].Kind == EntryAssistant {
				s.snap.Entries[n-1].Images = append(s.snap.Entries[n-1].Images, *ev.Image)
			} else {
				s.seq++
				s.snap.Entries = append(s.snap.Entries, Entry{
					ID:        fmt.Sprintf("img-%d", s.seq),
					Kind:      EntryAssistant,
					Timestamp: time.Now(),
					Images:    []ImageBlock{*ev.Image},
					TurnID:    s.currentTurnID,
				})
			}
		}
	case "model":
		if ev.Model != "" {
			s.snap.Usage.Model = ev.Model
			s.metrics.setModel(ev.Model)
			if opt, ok := findModelOption(s.snap.AvailableModels, ev.Model); ok {
				if len(opt.ThinkingLevels) > 0 {
					s.snap.AvailableThinking = append([]string(nil), opt.ThinkingLevels...)
				} else if modelsTrackThinking(s.snap.AvailableModels, s.snap.Protocol) {
					s.snap.AvailableThinking = nil
					s.snap.ThinkingLevel = ""
				}
				if opt.ContextWindow > 0 {
					s.snap.ContextWindow = opt.ContextWindow
				}
			}
		}
	case "usage":
		if ev.ContextWindow > 0 {
			s.snap.ContextWindow = ev.ContextWindow
		}
		prevCacheRead := s.snap.Usage.CacheReadTokens
		prevCacheWrite := s.snap.Usage.CacheWriteTokens
		cacheTouched := false
		if ev.Usage != nil {
			if ev.Usage.Model != "" {
				s.snap.Usage.Model = ev.Usage.Model
				s.metrics.setModel(ev.Usage.Model)
			}
			if ev.Usage.InputTokens > 0 {
				s.snap.Usage.InputTokens = ev.Usage.InputTokens
			}
			if ev.Usage.OutputTokens > 0 {
				s.snap.Usage.OutputTokens = ev.Usage.OutputTokens
			}
			if ev.Usage.ContextTokens > 0 {
				s.snap.Usage.ContextTokens = ev.Usage.ContextTokens
			}
			if ev.Usage.CacheReadTokens > 0 {
				s.snap.Usage.CacheReadTokens = ev.Usage.CacheReadTokens
			}
			if ev.Usage.CacheWriteTokens > 0 {
				s.snap.Usage.CacheWriteTokens = ev.Usage.CacheWriteTokens
			}
			if ev.Usage.ContextPct > 0 {
				s.snap.Usage.ContextPct = ev.Usage.ContextPct
			} else if s.snap.ContextWindow > 0 && s.snap.Usage.ContextTokens > 0 {
				pct := s.snap.Usage.ContextTokens * 100 / s.snap.ContextWindow
				if pct > 100 {
					pct = 100
				}
				s.snap.Usage.ContextPct = pct
			}
			modelForCost := s.snap.Usage.Model
			if ev.UsagePerTurn {
				cacheTouched = ev.Usage.CacheReadTokens > 0 || ev.Usage.CacheWriteTokens > 0
				if ev.Usage.CostUSD > 0 {
					s.hasExplicitCost = true
					s.snap.Usage.CostUSD += ev.Usage.CostUSD
				} else {
					costUsage := *ev.Usage
					if ev.UsageCacheInInput && costUsage.CacheReadTokens > 0 {
						costUsage.InputTokens = max(costUsage.InputTokens-costUsage.CacheReadTokens, 0)
					}
					if est := EstimateTurnCostUSD(modelForCost, costUsage); est > 0 {
						s.snap.Usage.CostUSD += est
					}
				}
			} else {
				cacheTouched = ev.Usage.CacheReadTokens > prevCacheRead || ev.Usage.CacheWriteTokens > prevCacheWrite
				if ev.Usage.CostUSD > 0 {
					s.hasExplicitCost = true
					s.snap.Usage.CostUSD = ev.Usage.CostUSD
				} else if !s.hasExplicitCost {
					costUsage := s.snap.Usage
					if ev.UsageCacheInInput && costUsage.CacheReadTokens > 0 {
						costUsage.InputTokens = max(costUsage.InputTokens-costUsage.CacheReadTokens, 0)
					}
					if est := EstimateTurnCostUSD(modelForCost, costUsage); est > 0 {
						s.snap.Usage.CostUSD = est
					}
				}
			}
		}
		if ev.CacheTTLSeconds > 0 {
			s.snap.CacheTTLSeconds = ev.CacheTTLSeconds
			if cacheTouched {
				s.snap.LastCacheWriteAt = time.Now()
			}
		} else if cacheTouched && s.snap.CacheTTLSeconds > 0 {
			s.snap.LastCacheWriteAt = time.Now()
		}
		if s.metrics.onUsage(ev, s.snap.Metrics) {
			s.snap.Metrics = s.metrics.upgradeCompleted(s.snap.Metrics)
			s.stampTurnMetricsLocked(s.snap.Metrics)
		} else if s.activeTurn {
			s.snap.Metrics = s.metrics.snapshot(time.Now(), false)
		}
	case "state":
		if s.snap.State != StateExited {
			s.snap.State = ev.State
		}
		if ev.SupportsApproval != nil {
			s.snap.SupportsApproval = *ev.SupportsApproval
		}
		if ev.State == StateIdle && !s.activeTurn && !s.closed && !s.cancelSuppressFlush && s.driver != nil && len(s.queue) > 0 {
			next := s.queue[0]
			s.queue = s.queue[1:]
			s.syncQueueLocked()
			var rec *SavedSession
			flushDrv, flushText, rec = s.prepareDispatchLocked(next.Text, next.Images)
			flushImgs = next.Images
			if rec != nil {
				recordSess = rec
			}
		}
	case "approval_cap":
		if ev.SupportsApproval != nil {
			s.snap.SupportsApproval = *ev.SupportsApproval
			if !*ev.SupportsApproval {
				s.snap.Capabilities.Permission = PermissionNone
			} else if s.snap.Capabilities.Permission == PermissionNone || s.snap.Capabilities.Permission == "" {
				s.snap.Capabilities.Permission = PermissionToggle
			}
		}
	case "capabilities":
		if ev.Capabilities != nil {
			s.snap.Capabilities = *ev.Capabilities
			s.snap.SupportsApproval = s.snap.Capabilities.Permission != PermissionNone
			s.snap.SupportsFastMode = s.snap.Capabilities.FastMode
		}
	case "activity":
		s.snap.Activity = ev.Text
	case "prompt_suggestion":
		s.snap.PromptSuggestion = strings.TrimSpace(ev.PromptSuggestion)
	case "text_delta":
		s.snap.State = StateWorking
		if s.runningToolNameLocked() == "" {
			s.snap.Activity = "__responding__"
		}
		now := time.Now()
		s.metrics.onDelta(now, ev.Text, true)
		s.snap.Metrics = s.metrics.snapshot(now, false)
		s.appendTextDeltaLocked(EntryAssistant, ev.Text)
	case "thought_delta":
		s.snap.State = StateWorking
		if s.runningToolNameLocked() == "" {
			s.snap.Activity = "__thinking__"
		}
		now := time.Now()
		s.metrics.onDelta(now, ev.Text, false)
		s.snap.Metrics = s.metrics.snapshot(now, false)
		s.appendTextDeltaLocked(EntryThought, ev.Text)
	case "tool_start":
		if c := strings.TrimSpace(ev.Cwd); c != "" {
			s.setCwdLocked(c)
		}
		s.snap.State = StateWorking
		if ev.ToolName != "" {
			s.snap.Activity = ev.ToolName
		}
		s.metrics.onToolStart(time.Now(), ev.ToolID)
		s.upsertToolLocked(ev)
	case "tool_update":
		if c := strings.TrimSpace(ev.Cwd); c != "" {
			s.setCwdLocked(c)
		}
		s.upsertToolLocked(ev)
	case "tool_end":
		if c := strings.TrimSpace(ev.Cwd); c != "" {
			s.setCwdLocked(c)
		}
		if ev.ToolStatus == "" {
			ev.ToolStatus = "completed"
		}
		s.metrics.onToolEnd(time.Now(), ev.ToolID)
		s.upsertToolLocked(ev)
		s.snap.Activity = s.runningToolNameLocked()
	case "plan":
		if len(ev.PlanSteps) > 0 {
			steps := append([]PlanStep(nil), ev.PlanSteps...)
			updated := false
			for i := len(s.snap.Entries) - 1; i >= 0; i-- {
				if s.snap.Entries[i].Kind == EntryUser {
					break
				}
				if s.snap.Entries[i].Kind == EntryPlan {
					s.snap.Entries[i].PlanSteps = steps
					s.snap.Entries[i].Timestamp = time.Now()
					updated = true
					break
				}
			}
			if !updated {
				s.seq++
				s.snap.Entries = append(s.snap.Entries, Entry{
					ID:        fmt.Sprintf("plan-%d", s.seq),
					Kind:      EntryPlan,
					Timestamp: time.Now(),
					PlanSteps: steps,
					TurnID:    s.currentTurnID,
				})
			}
		}
	case "approval_request":
		if c := strings.TrimSpace(ev.Cwd); c != "" {
			s.setCwdLocked(c)
		}
		risk := ev.RiskLevel
		destructive := ev.Destructive
		if risk == "" {
			detailForRisk := ev.ToolDetail
			if ev.Command != "" {
				detailForRisk = ev.Command + " " + detailForRisk
			}
			if ev.TargetPath != "" {
				detailForRisk = detailForRisk + " " + ev.TargetPath
			}
			risk, destructive = ClassifyApprovalRisk(ev.ToolName, ev.Text, detailForRisk)
		}
		toolKey := approvalToolKey(ev.ToolName, ev.Text, ev.Command)
		s.seq++
		ent := Entry{
			ID:          fmt.Sprintf("app-%d", s.seq),
			Kind:        EntryApproval,
			Timestamp:   time.Now(),
			ToolName:    ev.ToolName,
			Text:        ev.Text,
			ToolDetail:  capToolDetail(ev.ToolDetail),
			ApprovalID:  ev.ApprovalID,
			RiskLevel:   risk,
			Destructive: destructive,
			DiffText:    capToolDetail(ev.DiffText),
			Command:     ev.Command,
			TargetPath:  ev.TargetPath,
			Options:     append([]ApprovalOption(nil), ev.Options...),
			Questions:   cloneUserQuestions(ev.Questions),
			TurnID:      s.currentTurnID,
		}
		if len(ev.Questions) == 0 && !destructive && s.driver != nil && s.isAllowedAlwaysLocked(s.snap.Cwd, toolKey) {
			ent.Resolved = true
			ent.ChosenLabel = "Allowed always (directory rule)"
			s.snap.Entries = append(s.snap.Entries, ent)
			if s.snap.State == StateBlocked {
				s.snap.State = StateWorking
			}
			autoApproveDrv = s.driver
			autoApproveID = ev.ApprovalID
			autoApproveOpt = pickAllowOptionID(ev.Options)
		} else {
			s.metrics.onApprovalRequest(time.Now())
			s.snap.State = StateBlocked
			s.snap.Activity = ev.Text
			s.snap.Entries = append(s.snap.Entries, ent)
			cp := ent
			s.snap.PendingApproval = &cp
		}
	case "turn_done":
		for i := len(s.snap.Entries) - 1; i >= 0; i-- {
			e := &s.snap.Entries[i]
			if e.Kind == EntryUser {
				break
			}
			if e.Kind == EntryToolCall && e.ToolStatus == "running" {
				e.ToolStatus = "completed"
			}
		}
		s.activeTurn = false
		if m := s.metrics.finish(time.Now(), true); m != nil {
			s.snap.Metrics = m
			s.stampTurnMetricsLocked(m)
		}
		s.currentTurnID = ""
		if s.snap.State != StateExited {
			s.snap.State = StateDone
		}
		s.snap.Activity = ""
		if s.driver != nil && s.snap.SessionID != "" && len(s.snap.Entries) > 0 {
			cp := s.buildSavedSessionLocked(s.snap.Title, 0)
			recordSess = &cp
		}
		if !s.closed && !s.cancelSuppressFlush && s.driver != nil && len(s.queue) > 0 {
			next := s.queue[0]
			s.queue = s.queue[1:]
			s.syncQueueLocked()
			var rec *SavedSession
			flushDrv, flushText, rec = s.prepareDispatchLocked(next.Text, next.Images)
			flushImgs = next.Images
			if rec != nil {
				recordSess = rec
			}
		}
		s.interruptFlushQueued = false
	case "error":
		if s.interruptFlushQueued && !s.closed && !s.cancelSuppressFlush && s.driver != nil && len(s.queue) > 0 && ev.State != StateIdle {
			s.interruptFlushQueued = false
			s.activeTurn = false
			s.currentTurnID = ""
			next := s.queue[0]
			s.queue = s.queue[1:]
			s.syncQueueLocked()
			var rec *SavedSession
			flushDrv, flushText, rec = s.prepareDispatchLocked(next.Text, next.Images)
			flushImgs = next.Images
			if rec != nil {
				recordSess = rec
			}
			break
		}
		if ev.State != StateIdle {
			s.interruptFlushQueued = false
			s.activeTurn = false
			s.currentTurnID = ""
			if m := s.metrics.finish(time.Now(), false); m != nil {
				s.snap.Metrics = m
			}
		}
		if s.snap.State != StateExited {
			if ev.State == StateIdle && s.activeTurn {
				s.snap.State = StateWorking
			} else if ev.State != "" {
				s.snap.State = ev.State
			} else {
				s.snap.State = StateError
			}
		}
		if ev.State != StateIdle {
			s.snap.Err = ev.Err
		}
		if ev.Err != "" {
			s.seq++
			s.snap.Entries = append(s.snap.Entries, Entry{
				ID:        fmt.Sprintf("err-%d", s.seq),
				Kind:      EntrySystem,
				Timestamp: time.Now(),
				Text:      ev.Err,
			})
		}
	case "exited":
		s.activeTurn = false
		s.queue = nil
		s.syncQueueLocked()
		s.snap.State = StateExited
		fireExits = append([]func(){}, s.onExit...)
		s.onExit = nil
	}
	s.trimEntriesLocked()
	s.rev.Add(1)
	s.mu.Unlock()
	if recordSess != nil {
		DefaultHistory().Record(*recordSess)
	}
	s.notifyChange()
	if autoApproveDrv != nil {
		go func() {
			if err := autoApproveDrv.RespondApproval(context.Background(), autoApproveID, autoApproveOpt, true); err != nil {
				s.recordSystemError(err)
			}
		}()
	}
	if flushDrv != nil {
		go func() {
			if err := s.dispatchToDriver(context.Background(), flushDrv, flushText, flushImgs); err != nil {
				s.recordSystemError(err)
			}
		}()
	}
	for _, fn := range fireExits {
		if fn != nil {
			fn()
		}
	}
}

func (s *Session) runningToolNameLocked() string {
	for i := len(s.snap.Entries) - 1; i >= 0; i-- {
		e := s.snap.Entries[i]
		if e.Kind == EntryUser {
			break
		}
		if e.Kind == EntryToolCall && e.ToolStatus == "running" {
			if name := strings.TrimSpace(e.ToolName); name != "" {
				return name
			}
			return "tool"
		}
	}
	return ""
}

func (s *Session) stampTurnMetricsLocked(m *TurnMetrics) {
	if m == nil {
		return
	}
	for i := len(s.snap.Entries) - 1; i >= 0; i-- {
		e := &s.snap.Entries[i]
		if e.Kind == EntryUser {
			break
		}
		if e.Kind == EntryAssistant {
			e.Metrics = m.clone()
			return
		}
	}
}

func (s *Session) appendTextDeltaLocked(kind EntryKind, delta string) {
	if delta == "" {
		return
	}
	n := len(s.snap.Entries)
	if n > 0 && s.snap.Entries[n-1].Kind == kind {
		s.snap.Entries[n-1].Text += delta
		if s.snap.Entries[n-1].TurnID == "" && s.currentTurnID != "" {
			s.snap.Entries[n-1].TurnID = s.currentTurnID
		}
		return
	}
	s.seq++
	s.snap.Entries = append(s.snap.Entries, Entry{
		ID:        fmt.Sprintf("%s-%d", kind, s.seq),
		Kind:      kind,
		Timestamp: time.Now(),
		Text:      delta,
		TurnID:    s.currentTurnID,
	})
}

func (s *Session) upsertToolLocked(ev Event) {
	if ev.ToolID != "" {
		if idx, ok := s.toolIdx[ev.ToolID]; ok && idx >= 0 && idx < len(s.snap.Entries) {
			cur := &s.snap.Entries[idx]
			if ev.ToolName != "" {
				cur.ToolName = ev.ToolName
			}
			if ev.ToolStatus != "" {
				curTerminal := cur.ToolStatus == "completed" || cur.ToolStatus == "failed"
				if !(ev.Kind == "tool_update" && curTerminal && ev.ToolStatus == "running") {
					cur.ToolStatus = ev.ToolStatus
				}
			}
			if ev.ToolDetail != "" {
				cur.ToolDetail = capToolDetail(ev.ToolDetail)
			}
			if ev.TargetPath != "" {
				cur.TargetPath = ev.TargetPath
			}
			if ev.Command != "" {
				cur.Command = ev.Command
			}
			if ev.DiffText != "" {
				cur.DiffText = capToolDetail(ev.DiffText)
			}
			return
		}
	}
	if ev.Kind == "tool_update" && strings.TrimSpace(ev.ToolName) == "" {
		return
	}
	s.seq++
	st := ev.ToolStatus
	if st == "" {
		st = "running"
	}
	ent := Entry{
		ID:         fmt.Sprintf("tc-%d", s.seq),
		Kind:       EntryToolCall,
		Timestamp:  time.Now(),
		ToolName:   ev.ToolName,
		ToolKind:   ev.ToolKind,
		ToolStatus: st,
		ToolDetail: capToolDetail(ev.ToolDetail),
		TargetPath: ev.TargetPath,
		Command:    ev.Command,
		DiffText:   capToolDetail(ev.DiffText),
		TurnID:     s.currentTurnID,
	}
	idx := len(s.snap.Entries)
	s.snap.Entries = append(s.snap.Entries, ent)
	if ev.ToolID != "" {
		s.toolIdx[ev.ToolID] = idx
	}
}

func capToolDetail(s string) string {
	if len(s) <= maxToolDetailBytes {
		return s
	}
	const headBudget = 16 << 10
	const tailBudget = 6 << 10
	headEnd := headBudget
	for headEnd > 0 && !utf8.RuneStart(s[headEnd]) {
		headEnd--
	}
	tailStart := len(s) - tailBudget
	for tailStart < len(s) && !utf8.RuneStart(s[tailStart]) {
		tailStart++
	}
	droppedKB := (tailStart - headEnd) / 1024
	if droppedKB < 1 {
		droppedKB = 1
	}
	return fmt.Sprintf("%s\n… [truncated %d KB] …\n%s", s[:headEnd], droppedKB, s[tailStart:])
}

func capEntryStrings(e *Entry) {
	if e == nil {
		return
	}
	e.ToolDetail = capToolDetail(e.ToolDetail)
	e.DiffText = capToolDetail(e.DiffText)
	for i := range e.Images {
		if (e.Images[i].Path != "" || e.Images[i].URL != "") && e.Images[i].DataBase64 != "" {
			e.Images[i].DataBase64 = ""
		}
	}
}

func sanitizeSnapshot(snap *Snapshot) {
	if snap == nil {
		return
	}
	if len(snap.Entries) > maxSessionEntries {
		drop := len(snap.Entries) - maxSessionEntries
		if snap.PendingApproval != nil && !snap.PendingApproval.Resolved {
			pid := snap.PendingApproval.ApprovalID
			for i := 0; i < drop && i < len(snap.Entries); i++ {
				if snap.Entries[i].Kind == EntryApproval && snap.Entries[i].ApprovalID == pid {
					drop = i
					break
				}
			}
		}
		if drop > 0 {
			kept := make([]Entry, len(snap.Entries)-drop)
			copy(kept, snap.Entries[drop:])
			snap.Entries = kept
		}
	}
	for i := range snap.Entries {
		capEntryStrings(&snap.Entries[i])
	}
	if snap.PendingApproval != nil {
		snap.PendingApproval.ToolDetail = capToolDetail(snap.PendingApproval.ToolDetail)
		snap.PendingApproval.DiffText = capToolDetail(snap.PendingApproval.DiffText)
	}
}

func (s *Session) trimEntriesLocked() {
	if len(s.snap.Entries) <= maxSessionEntries+64 {
		return
	}
	drop := len(s.snap.Entries) - maxSessionEntries
	// Never drop an unresolved PendingApproval entry.
	if s.snap.PendingApproval != nil && !s.snap.PendingApproval.Resolved {
		pid := s.snap.PendingApproval.ApprovalID
		for i := 0; i < drop && i < len(s.snap.Entries); i++ {
			if s.snap.Entries[i].Kind == EntryApproval && s.snap.Entries[i].ApprovalID == pid {
				drop = i
				break
			}
		}
	}
	if drop <= 0 {
		return
	}
	kept := make([]Entry, len(s.snap.Entries)-drop)
	copy(kept, s.snap.Entries[drop:])
	s.snap.Entries = kept
	shiftIndexMap := func(m map[string]int) {
		for k, idx := range m {
			if idx < drop {
				delete(m, k)
			} else {
				m[k] = idx - drop
			}
		}
	}
	shiftIndexMap(s.toolIdx)
	shiftIndexMap(s.widgetIdx)
	shiftIndexMap(s.activityIdx)
}

func cloneModelOptions(src []ModelOption) []ModelOption {
	if len(src) == 0 {
		return nil
	}
	out := make([]ModelOption, len(src))
	for i, m := range src {
		out[i] = m
		if len(m.ThinkingLevels) > 0 {
			out[i].ThinkingLevels = append([]string(nil), m.ThinkingLevels...)
		}
	}
	return out
}

func cloneEntries(src []Entry) []Entry {
	if len(src) == 0 {
		return nil
	}
	out := append([]Entry(nil), src...)
	for i := range out {
		if len(out[i].Images) > 0 {
			out[i].Images = append([]ImageBlock(nil), out[i].Images...)
		}
		if len(out[i].Options) > 0 {
			out[i].Options = append([]ApprovalOption(nil), out[i].Options...)
		}
		if len(out[i].Questions) > 0 {
			out[i].Questions = cloneUserQuestions(out[i].Questions)
		}
		if len(out[i].QuestionAnswers) > 0 {
			out[i].QuestionAnswers = cloneAnswerMap(out[i].QuestionAnswers)
		}
		if len(out[i].PlanSteps) > 0 {
			out[i].PlanSteps = append([]PlanStep(nil), out[i].PlanSteps...)
		}
		if out[i].Widget != nil {
			out[i].Widget = cloneWidgetSpec(out[i].Widget)
		}
		if out[i].Activity != nil {
			out[i].Activity = cloneActivityCard(out[i].Activity)
		}
		if out[i].Metrics != nil {
			out[i].Metrics = out[i].Metrics.clone()
		}
	}
	return out
}

func cloneUserQuestions(src []UserQuestion) []UserQuestion {
	if len(src) == 0 {
		return nil
	}
	out := make([]UserQuestion, len(src))
	for i, q := range src {
		out[i] = q
		if len(q.Options) > 0 {
			out[i].Options = append([]QuestionOption(nil), q.Options...)
		}
	}
	return out
}

func cloneAnswerMap(src map[string][]string) map[string][]string {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string][]string, len(src))
	for k, v := range src {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// SetCapabilities updates the session's live capability flags (e.g. when a
// per-session gotta-ui MCP bridge binds to the session).
func (s *Session) SetCapabilities(fn func(*Capabilities)) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	caps := s.snap.EffectiveCapabilities()
	fn(&caps)
	s.snap.Capabilities = caps
	s.snap.SupportsApproval = caps.Permission != PermissionNone
	s.snap.SupportsFastMode = caps.FastMode
	s.mu.Unlock()
	s.notifyChange()
}

// UpsertWidget inserts or updates a whitelisted Generative UI widget card in
// the session timeline, returning the normalized widget ID.
func (s *Session) UpsertWidget(spec WidgetSpec) string {
	if s == nil {
		return ""
	}
	norm := NormalizeWidgetSpec(spec)
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		res, err := pr.Action(context.Background(), ProxyActionRequest{
			Action: "upsert_widget",
			Widget: &norm,
		})
		if err == nil && res != nil {
			return res.StrVal
		}
		return ""
	}
	if s.widgetIdx == nil {
		s.widgetIdx = map[string]int{}
	}
	if idx, ok := s.widgetIdx[norm.ID]; ok && idx >= 0 && idx < len(s.snap.Entries) {
		s.snap.Entries[idx].Widget = &norm
		s.snap.Entries[idx].Timestamp = time.Now()
	} else {
		s.seq++
		if norm.ID == "widget" {
			norm.ID = fmt.Sprintf("w-%d", s.seq)
		}
		ent := Entry{
			ID:        fmt.Sprintf("wdg-%d", s.seq),
			Kind:      EntryWidget,
			Timestamp: time.Now(),
			Widget:    &norm,
		}
		s.widgetIdx[norm.ID] = len(s.snap.Entries)
		s.snap.Entries = append(s.snap.Entries, ent)
	}
	id := norm.ID
	s.mu.Unlock()
	s.notifyChange()
	return id
}

// ResolveWidget marks a Generative UI widget card as submitted or dismissed and
// stores its result payload.
func (s *Session) ResolveWidget(widgetID, status string, result map[string]any) bool {
	if s == nil || strings.TrimSpace(widgetID) == "" {
		return false
	}
	if status != "submitted" && status != "dismissed" {
		status = "submitted"
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		res, err := pr.Action(context.Background(), ProxyActionRequest{
			Action:       "resolve_widget",
			WidgetID:     widgetID,
			WidgetStatus: status,
			WidgetResult: result,
		})
		return err == nil && res != nil && res.BoolVal
	}
	idx, ok := -1, false
	if s.widgetIdx != nil {
		idx, ok = s.widgetIdx[widgetID]
	}
	if !ok || idx < 0 || idx >= len(s.snap.Entries) || s.snap.Entries[idx].Widget == nil {
		for i := len(s.snap.Entries) - 1; i >= 0; i-- {
			if s.snap.Entries[i].Widget != nil && s.snap.Entries[i].Widget.ID == widgetID {
				idx = i
				ok = true
				break
			}
		}
	}
	if !ok {
		s.mu.Unlock()
		return false
	}
	cp := cloneWidgetSpec(s.snap.Entries[idx].Widget)
	cp.Status = status
	if result != nil {
		cp.Result = DeepCloneJSONMap(result)
	}
	s.snap.Entries[idx].Widget = cp
	s.mu.Unlock()
	s.notifyChange()
	return true
}

// UpsertActivity inserts or updates an inline AG-UI activity / subagent card.
func (s *Session) UpsertActivity(act ActivityCard) string {
	if s == nil {
		return ""
	}
	now := time.Now()
	cp := act
	cp.ID = strings.TrimSpace(cp.ID)
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = now
	}
	if len(act.Steps) > 0 {
		cp.Steps = append([]WidgetStep(nil), act.Steps...)
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		res, err := pr.Action(context.Background(), ProxyActionRequest{
			Action:   "upsert_activity",
			Activity: &cp,
		})
		if err == nil && res != nil {
			return res.StrVal
		}
		return ""
	}
	if s.activityIdx == nil {
		s.activityIdx = map[string]int{}
	}
	id := s.upsertActivityLocked(cp)
	s.mu.Unlock()
	s.notifyChange()
	return id
}

func (s *Session) upsertActivityLocked(act ActivityCard) string {
	now := time.Now()
	cp := *cloneActivityCard(&act)
	cp.ID = strings.TrimSpace(cp.ID)
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = now
	}
	if s.activityIdx == nil {
		s.activityIdx = map[string]int{}
	}
	if cp.ID != "" {
		if idx, ok := s.activityIdx[cp.ID]; ok && idx >= 0 && idx < len(s.snap.Entries) {
			if prev := s.snap.Entries[idx].Activity; prev != nil {
				if cp.StartedAt.IsZero() {
					cp.StartedAt = prev.StartedAt
				}
				if cp.Kind == "" {
					cp.Kind = prev.Kind
				}
				if cp.Title == "" {
					cp.Title = prev.Title
				}
				if cp.Role == "" {
					cp.Role = prev.Role
				}
				if cp.Model == "" {
					cp.Model = prev.Model
				}
				if cp.Effort == "" {
					cp.Effort = prev.Effort
				}
				if cp.Prompt == "" {
					cp.Prompt = prev.Prompt
				}
				if len(cp.ThreadIDs) == 0 && len(prev.ThreadIDs) > 0 {
					cp.ThreadIDs = append([]string(nil), prev.ThreadIDs...)
				}
				if cp.Output == "" && prev.Output != "" && cp.Status != "running" {
					cp.Output = prev.Output
				}
				if len(cp.Steps) == 0 && len(prev.Steps) > 0 {
					cp.Steps = append([]WidgetStep(nil), prev.Steps...)
				}
				if prev.Dismissed {
					cp.Dismissed = true
				}
			}
			s.snap.Entries[idx].Activity = &cp
			s.snap.Entries[idx].SubagentRunID = cp.ID
			s.syncSubagentFromActivityLocked(cp)
			return cp.ID
		}
	}
	s.seq++
	if cp.ID == "" {
		cp.ID = fmt.Sprintf("act-%d", s.seq)
	}
	if cp.StartedAt.IsZero() {
		cp.StartedAt = now
	}
	ent := Entry{
		ID:            fmt.Sprintf("act-%d", s.seq),
		Kind:          EntryActivity,
		Timestamp:     now,
		Activity:      &cp,
		SubagentRunID: cp.ID,
		TurnID:        s.currentTurnID,
	}
	s.activityIdx[cp.ID] = len(s.snap.Entries)
	s.snap.Entries = append(s.snap.Entries, ent)
	s.syncSubagentFromActivityLocked(cp)
	return cp.ID
}

// SetSharedStateSnapshot replaces the session's shared state map (STATE_SNAPSHOT).
func (s *Session) SetSharedStateSnapshot(state map[string]any) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		_, _ = pr.Action(context.Background(), ProxyActionRequest{
			Action:      "set_shared_state",
			SharedState: state,
		})
		return
	}
	s.snap.SharedState = DeepCloneJSONMap(state)
	s.snap.StateVersion++
	s.snap.StateChanges = []StateChange{{Path: "/", Op: "replace", NewValue: DeepCloneJSONMap(state)}}
	s.snap.ClientStatePatch = nil
	s.stateUndoStack = nil
	s.trimEntriesLocked()
	s.rev.Add(1)
	s.mu.Unlock()
	s.notifyChange()
}

// PatchSharedState applies RFC 6902 patch ops to SharedState. When fromUser is
// true, the prior state is saved for Undo and ops are queued in ClientStatePatch
// to be synced back to the agent on the next prompt (or immediately).
func (s *Session) PatchSharedState(ops []JSONPatchOp, fromUser bool) (int, error) {
	if s == nil {
		return 0, nil
	}
	if len(ops) == 0 {
		s.mu.Lock()
		v := s.snap.StateVersion
		s.mu.Unlock()
		return v, nil
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		ver := s.snap.StateVersion
		s.mu.Unlock()
		res, err := pr.Action(context.Background(), ProxyActionRequest{
			Action:   "patch_shared_state",
			PatchOps: ops,
			FromUser: fromUser,
		})
		if res != nil {
			ver = res.IntVal
		}
		return ver, err
	}
	prev := DeepCloneJSONMap(s.snap.SharedState)
	next, changes, err := ApplyJSONPatch(s.snap.SharedState, ops)
	if err != nil {
		s.mu.Unlock()
		return s.snap.StateVersion, err
	}
	if fromUser {
		if len(s.stateUndoStack) >= 20 {
			s.stateUndoStack = append([]map[string]any(nil), s.stateUndoStack[len(s.stateUndoStack)-19:]...)
		}
		s.stateUndoStack = append(s.stateUndoStack, prev)
		// Compact pending ClientStatePatch by path (last write wins).
		for _, op := range ops {
			replaced := false
			for i := range s.snap.ClientStatePatch {
				if s.snap.ClientStatePatch[i].Path == op.Path {
					s.snap.ClientStatePatch[i] = JSONPatchOp{
						Op:    op.Op,
						Path:  op.Path,
						Value: deepCloneJSONValue(op.Value),
					}
					replaced = true
					break
				}
			}
			if !replaced {
				s.snap.ClientStatePatch = append(s.snap.ClientStatePatch, JSONPatchOp{
					Op:    op.Op,
					Path:  op.Path,
					Value: deepCloneJSONValue(op.Value),
				})
			}
		}
	}
	s.snap.SharedState = next
	s.snap.StateVersion++
	s.snap.StateChanges = append(s.snap.StateChanges, changes...)
	if len(s.snap.StateChanges) > 50 {
		s.snap.StateChanges = append([]StateChange(nil), s.snap.StateChanges[len(s.snap.StateChanges)-50:]...)
	}
	ver := s.snap.StateVersion
	s.mu.Unlock()
	s.notifyChange()
	return ver, nil
}

// UndoClientState reverts the most recent user-initiated SharedState edit.
func (s *Session) UndoClientState() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		res, err := pr.Action(context.Background(), ProxyActionRequest{
			Action: "undo_client_state",
		})
		return err == nil && res != nil && res.BoolVal
	}
	if len(s.stateUndoStack) == 0 {
		s.mu.Unlock()
		return false
	}
	prev := s.stateUndoStack[len(s.stateUndoStack)-1]
	s.stateUndoStack = s.stateUndoStack[:len(s.stateUndoStack)-1]
	s.snap.SharedState = prev
	s.snap.StateVersion++
	if len(s.snap.ClientStatePatch) > 0 {
		s.snap.ClientStatePatch = s.snap.ClientStatePatch[:len(s.snap.ClientStatePatch)-1]
	}
	if len(s.stateUndoStack) == 0 {
		s.snap.ClientStatePatch = nil
	}
	s.mu.Unlock()
	s.notifyChange()
	return true
}

// ConsumeClientStateContext formats and clears pending user edits to SharedState.
func (s *Session) ConsumeClientStateContext() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		res, err := pr.Action(context.Background(), ProxyActionRequest{
			Action: "consume_client_state",
		})
		if err == nil && res != nil {
			return res.StrVal
		}
		return ""
	}
	if len(s.snap.ClientStatePatch) == 0 {
		s.mu.Unlock()
		return ""
	}
	ops := append([]JSONPatchOp(nil), s.snap.ClientStatePatch...)
	st := DeepCloneJSONMap(s.snap.SharedState)
	s.snap.ClientStatePatch = nil
	s.stateUndoStack = nil
	s.trimEntriesLocked()
	s.rev.Add(1)
	s.mu.Unlock()
	s.notifyChange()
	return FormatStatePatchContext(ops, st)
}

func modelsTrackThinking(models []ModelOption, proto string) bool {
	if spec, ok := LookupProtocol(proto); ok && spec.Capabilities.ModelsTrackThinking {
		return true
	}
	for _, m := range models {
		if len(m.ThinkingLevels) > 0 {
			return true
		}
	}
	return false
}

func stripCustomProviderPrefix(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= len("custom_provider:") && strings.EqualFold(s[:len("custom_provider:")], "custom_provider:") {
		return strings.TrimSpace(s[len("custom_provider:"):])
	}
	return s
}

func findModelOption(models []ModelOption, query string) (ModelOption, bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return ModelOption{}, false
	}
	for _, m := range models {
		if strings.EqualFold(m.ID, q) || strings.EqualFold(m.Name, q) {
			return m, true
		}
	}
	// Match after stripping custom_provider: prefix (e.g. MiniMax Code ACP
	// advertises "custom_provider:gotta-gateway/deepseek/deepseek-v4.1-flash").
	qStripped := stripCustomProviderPrefix(q)
	for _, m := range models {
		if strings.EqualFold(stripCustomProviderPrefix(m.ID), qStripped) {
			return m, true
		}
	}
	// Match bare model ID without provider prefix (e.g. "infernix-qwen4-nvfp4" matches "litellm/infernix-qwen4-nvfp4").
	for _, m := range models {
		if _, after, ok := strings.Cut(stripCustomProviderPrefix(m.ID), "/"); ok && strings.EqualFold(after, qStripped) {
			return m, true
		}
	}
	return ModelOption{}, false
}

// BuildHandoffContext distills a previous agent session snapshot into a compact,
// self-contained conversation handoff block so a newly switched coding agent can
// continue the conversation seamlessly with full prior context.
func BuildHandoffContext(prev Snapshot) string {
	hasTurn := false
	var turns []string
	for _, ent := range prev.Entries {
		switch ent.Kind {
		case EntryUser:
			if t := strings.TrimSpace(ent.Text); t != "" {
				hasTurn = true
				turns = append(turns, "User:\n"+trimHandoffRunes(t, 2000))
			}
		case EntryAssistant:
			if t := strings.TrimSpace(ent.Text); t != "" {
				hasTurn = true
				turns = append(turns, "Assistant:\n"+trimHandoffRunes(t, 3200))
			}
		case EntryToolCall:
			name := strings.TrimSpace(ent.ToolName)
			if name == "" {
				name = "tool"
			}
			st := strings.TrimSpace(ent.ToolStatus)
			if st == "" {
				st = "completed"
			}
			line := fmt.Sprintf("Tool %s [%s]", name, st)
			if detail := strings.Join(strings.Fields(ent.ToolDetail), " "); detail != "" {
				line += ": " + trimHandoffRunes(detail, 240)
			}
			turns = append(turns, line)
		case EntryPlan:
			if len(ent.PlanSteps) > 0 {
				var sb strings.Builder
				sb.WriteString("Plan:")
				for _, ps := range ent.PlanSteps {
					fmt.Fprintf(&sb, "\n- [%s] %s", ps.Status, ps.Title)
				}
				turns = append(turns, sb.String())
			}
		}
	}
	if !hasTurn || len(turns) == 0 {
		return ""
	}

	const maxBodyRunes = 10500
	var kept []string
	used := 0
	trimmedEarlier := false
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		n := len([]rune(t)) + 2
		if len(kept) > 0 && used+n > maxBodyRunes {
			trimmedEarlier = true
			break
		}
		if len(kept) == 0 && n > maxBodyRunes {
			t = trimHandoffRunes(t, maxBodyRunes-64)
			trimmedEarlier = i > 0
		}
		kept = append(kept, t)
		used += n
	}
	for l, r := 0, len(kept)-1; l < r; l, r = l+1, r-1 {
		kept[l], kept[r] = kept[r], kept[l]
	}

	prevName := strings.TrimSpace(prev.AgentName)
	if prevName == "" {
		prevName = strings.TrimSpace(prev.AgentID)
	}
	if prevName == "" {
		prevName = "previous agent"
	}

	var b strings.Builder
	b.WriteString("<session-handoff>\n")
	fmt.Fprintf(&b, "You are continuing an ongoing conversation transferred from %s", prevName)
	if cwd := strings.TrimSpace(prev.Cwd); cwd != "" {
		fmt.Fprintf(&b, " in workspace %s", cwd)
	}
	b.WriteString(".\nUse the history below as established context and continue directly with the user's next message without repeating completed work.\n")
	if trimmedEarlier {
		b.WriteString("\n[Earlier conversation turns omitted for brevity]\n")
	}
	b.WriteString("\n")
	b.WriteString(strings.Join(kept, "\n\n"))
	b.WriteString("\n</session-handoff>")
	return b.String()
}

// BuildForkContext produces a clean structured context block from this session
// up to and including upToEntryID (or the entire session when upToEntryID is
// empty), summarizing turn counts, files touched, and recent turns for a forked
// child session.
func (s *Session) BuildForkContext(upToEntryID string) string {
	if s == nil {
		return ""
	}
	return BuildForkContextFromSnapshot(s.Snapshot(), upToEntryID)
}

// BuildForkContextFromSnapshot formats a fork context block from snap up to and
// including upToEntryID (or all entries when upToEntryID is empty). Returns ""
// if upToEntryID is non-empty and not found, or if there are no prior turns.
func BuildForkContextFromSnapshot(snap Snapshot, upToEntryID string) string {
	entries := snap.Entries
	upTo := strings.TrimSpace(upToEntryID)
	if upTo != "" {
		idx := -1
		for i, ent := range entries {
			if ent.ID == upTo {
				idx = i
				break
			}
		}
		if idx < 0 {
			return ""
		}
		entries = entries[:idx+1]
	}

	var turns []string
	var files []string
	seenFile := map[string]bool{}
	addFile := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || seenFile[p] {
			return
		}
		seenFile[p] = true
		files = append(files, p)
	}
	userCount, assistantCount, toolCount := 0, 0, 0
	for _, ent := range entries {
		if ent.TargetPath != "" {
			addFile(ent.TargetPath)
		}
		switch ent.Kind {
		case EntryUser:
			if t := strings.TrimSpace(ent.Text); t != "" {
				userCount++
				turns = append(turns, "User:\n"+trimHandoffRunes(t, 2000))
			}
		case EntryAssistant:
			if t := strings.TrimSpace(ent.Text); t != "" {
				assistantCount++
				turns = append(turns, "Assistant:\n"+trimHandoffRunes(t, 3200))
			}
		case EntryToolCall:
			toolCount++
			name := strings.TrimSpace(ent.ToolName)
			if name == "" {
				name = "tool"
			}
			st := strings.TrimSpace(ent.ToolStatus)
			if st == "" {
				st = "completed"
			}
			line := fmt.Sprintf("Tool %s [%s]", name, st)
			if ent.TargetPath != "" {
				line += " (" + ent.TargetPath + ")"
			}
			if detail := strings.Join(strings.Fields(ent.ToolDetail), " "); detail != "" {
				line += ": " + trimHandoffRunes(detail, 240)
			}
			turns = append(turns, line)
		case EntryPlan:
			if len(ent.PlanSteps) > 0 {
				var sb strings.Builder
				sb.WriteString("Plan:")
				for _, ps := range ent.PlanSteps {
					fmt.Fprintf(&sb, "\n- [%s] %s", ps.Status, ps.Title)
				}
				turns = append(turns, sb.String())
			}
		}
	}
	if len(turns) == 0 {
		return ""
	}

	const maxBodyRunes = 10500
	var kept []string
	used := 0
	trimmedEarlier := false
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		n := len([]rune(t)) + 2
		if len(kept) > 0 && used+n > maxBodyRunes {
			trimmedEarlier = true
			break
		}
		if len(kept) == 0 && n > maxBodyRunes {
			t = trimHandoffRunes(t, maxBodyRunes-64)
			trimmedEarlier = i > 0
		}
		kept = append(kept, t)
		used += n
	}
	for l, r := 0, len(kept)-1; l < r; l, r = l+1, r-1 {
		kept[l], kept[r] = kept[r], kept[l]
	}

	var b strings.Builder
	b.WriteString("<session-fork>\n")
	if snap.SessionID != "" {
		fmt.Fprintf(&b, "Forked from session %s", snap.SessionID)
	} else {
		b.WriteString("Forked from prior session")
	}
	if name := strings.TrimSpace(snap.AgentName); name != "" {
		fmt.Fprintf(&b, " (%s)", name)
	}
	if cwd := strings.TrimSpace(snap.Cwd); cwd != "" {
		fmt.Fprintf(&b, " in %s", cwd)
	}
	b.WriteString(".\n")
	fmt.Fprintf(&b, "Summary: %d user message(s), %d assistant message(s), %d tool call(s).\n", userCount, assistantCount, toolCount)
	if len(files) > 0 {
		b.WriteString("Files touched:\n")
		for _, f := range files {
			fmt.Fprintf(&b, "- %s\n", f)
		}
	}
	if trimmedEarlier {
		b.WriteString("\n[Earlier conversation turns omitted for brevity]\n")
	}
	b.WriteString("\n")
	b.WriteString(strings.Join(kept, "\n\n"))
	b.WriteString("\n</session-fork>")
	return b.String()
}

func trimHandoffRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes-1]) + "…"
}
