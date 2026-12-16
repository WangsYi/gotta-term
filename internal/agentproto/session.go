package agentproto

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Session owns the lifecycle and timeline state of one native structured coding
// agent session (ACP, Pi RPC, Claude Stream-JSON, or Codex App-Server).
type Session struct {
	mu      sync.Mutex
	driver  Driver
	snap    Snapshot
	closed  bool
	onChg   []func()
	onExit  []func()
	seq     int
	toolIdx map[string]int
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
	s := &Session{
		driver:  drv,
		toolIdx: map[string]int{},
		snap: Snapshot{
			AgentID:       opts.Agent.ID,
			AgentName:     opts.Agent.Name,
			Protocol:      drv.Name(),
			TargetID:      opts.TargetID,
			Cwd:           opts.Cwd,
			State:         StateStarting,
			Yolo:          opts.Yolo,
			ThinkingLevel: opts.ThinkingLevel,
			Usage:         Usage{Model: opts.Model},
			StartedAt:     time.Now(),
		},
	}
	if s.snap.TargetID == "" {
		s.snap.TargetID = "local"
	}
	if s.snap.AgentName == "" {
		s.snap.AgentName = opts.Agent.ID
	}

	if err := drv.Start(ctx, tr, opts, s.applyEvent); err != nil {
		_ = drv.Close()
		return nil, err
	}
	if prompt := strings.TrimSpace(opts.InitialPrompt); prompt != "" {
		_ = s.SendPrompt(ctx, prompt)
	}
	return s, nil
}

// NewDemoSession creates a purely in-memory populated Session for GUI testing
// and screenshot verification without spawning an external process.
func NewDemoSession(snap Snapshot) *Session {
	return &Session{
		snap:    snap,
		toolIdx: map[string]int{},
	}
}

// Snapshot returns a thread-safe deep copy of the session's current state and
// conversation timeline.
func (s *Session) Snapshot() Snapshot {
	if s == nil {
		return Snapshot{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.snap
	cp.Entries = append([]Entry(nil), s.snap.Entries...)
	for i := range cp.Entries {
		if len(cp.Entries[i].Images) > 0 {
			cp.Entries[i].Images = append([]ImageBlock(nil), cp.Entries[i].Images...)
		}
	}
	cp.AvailableCommands = append([]SlashCommand(nil), s.snap.AvailableCommands...)
	if s.snap.PendingApproval != nil {
		pa := *s.snap.PendingApproval
		pa.Options = append([]ApprovalOption(nil), pa.Options...)
		cp.PendingApproval = &pa
	}
	return cp
}

// SendPrompt appends a user message and dispatches the turn to the protocol driver.
func (s *Session) SendPrompt(ctx context.Context, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	s.mu.Lock()
	if s.closed || s.driver == nil {
		s.mu.Unlock()
		return fmt.Errorf("agentproto: session closed")
	}
	s.seq++
	s.snap.Entries = append(s.snap.Entries, Entry{
		ID:        fmt.Sprintf("u-%d", s.seq),
		Kind:      EntryUser,
		Timestamp: time.Now(),
		Text:      text,
	})
	s.snap.State = StateWorking
	s.snap.TurnStartedAt = time.Now()
	s.snap.Err = ""
	drv := s.driver
	sid := s.snap.SessionID
	agID := s.snap.AgentID
	tgt := s.snap.TargetID
	cwd := s.snap.Cwd
	mdl := s.snap.Usage.Model
	isFirstPrompt := len(s.snap.Entries) == 1
	s.mu.Unlock()
	if sid != "" && isFirstPrompt {
		DefaultHistory().Record(SavedSession{
			AgentID:   agID,
			SessionID: sid,
			TargetID:  tgt,
			Cwd:       cwd,
			Title:     extractTextPreview(text, 64),
			Model:     mdl,
			Source:    "gotta",
		})
	}
	s.notifyChange()
	if ctx == nil {
		ctx = context.Background()
	}
	return drv.SendPrompt(ctx, text)
}

// RespondApproval resolves a pending permission/approval prompt on the session.
func (s *Session) RespondApproval(approvalID, optionID, chosenLabel string, allow bool) error {
	s.mu.Lock()
	if s.driver == nil && s.snap.PendingApproval != nil && s.snap.PendingApproval.ApprovalID == approvalID {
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
		if allow {
			s.snap.State = StateWorking
		} else {
			s.snap.State = StateDone
		}
	}
}

// SetYolo toggles auto-approval of permissions for this session.
func (s *Session) SetYolo(enabled bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.snap.Yolo = enabled
	drv := s.driver
	s.mu.Unlock()
	if cd, ok := drv.(CommandDriver); ok {
		cd.SetYolo(enabled)
	}
	s.notifyChange()
}

// SetModel updates the active model via the underlying structured driver.
func (s *Session) SetModel(ctx context.Context, model string) error {
	if s == nil || strings.TrimSpace(model) == "" {
		return nil
	}
	s.mu.Lock()
	s.snap.Usage.Model = strings.TrimSpace(model)
	drv := s.driver
	s.mu.Unlock()
	s.notifyChange()
	if cd, ok := drv.(CommandDriver); ok {
		if ctx == nil {
			ctx = context.Background()
		}
		return cd.SetModel(ctx, strings.TrimSpace(model))
	}
	return nil
}

// SetThinking updates reasoning/thinking depth (off|low|medium|high).
func (s *Session) SetThinking(ctx context.Context, level string) error {
	if s == nil || strings.TrimSpace(level) == "" {
		return nil
	}
	s.mu.Lock()
	s.snap.ThinkingLevel = strings.TrimSpace(level)
	drv := s.driver
	s.mu.Unlock()
	s.notifyChange()
	if cd, ok := drv.(CommandDriver); ok {
		if ctx == nil {
			ctx = context.Background()
		}
		return cd.SetThinking(ctx, strings.TrimSpace(level))
	}
	return nil
}

// Compact triggers context compaction on drivers that support it (Pi/Claude/Codex/ACP).
func (s *Session) Compact(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	drv := s.driver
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
		return cd.Compact(ctx)
	}
	return nil
}

// Clear resets the conversation inside the active structured session.
func (s *Session) Clear(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	drv := s.driver
	s.snap.Entries = nil
	s.snap.PendingApproval = nil
	s.toolIdx = map[string]int{}
	s.snap.State = StateIdle
	s.snap.Activity = ""
	s.mu.Unlock()
	s.notifyChange()
	if cd, ok := drv.(CommandDriver); ok {
		if ctx == nil {
			ctx = context.Background()
		}
		return cd.ClearSession(ctx)
	}
	return nil
}

// Cancel interrupts the active agent turn.
func (s *Session) Cancel() error {
	s.mu.Lock()
	drv := s.driver
	s.mu.Unlock()
	if drv == nil {
		return nil
	}
	return drv.Cancel(context.Background())
}

// Close shuts down the underlying agent transport and releases resources.
func (s *Session) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	drv := s.driver
	if s.snap.State != StateExited {
		s.snap.State = StateExited
	}
	exits := append([]func(){}, s.onExit...)
	s.mu.Unlock()
	if drv != nil {
		_ = drv.Close()
	}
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
	s.mu.Lock()
	cbs := append([]func(){}, s.onChg...)
	s.mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
}

func (s *Session) applyEvent(ev Event) {
	s.mu.Lock()
	var fireExits []func()
	var recordSess *SavedSession
	switch ev.Kind {
	case "session_id":
		s.snap.SessionID = ev.SessionID
		if s.driver != nil && ev.SessionID != "" {
			cp := SavedSession{
				AgentID:   s.snap.AgentID,
				SessionID: ev.SessionID,
				TargetID:  s.snap.TargetID,
				Cwd:       s.snap.Cwd,
				Model:     s.snap.Usage.Model,
				Source:    "gotta",
			}
			recordSess = &cp
		}
	case "commands":
		s.snap.AvailableCommands = append([]SlashCommand(nil), ev.Commands...)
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
				})
			}
		}
	case "model":
		if ev.Model != "" {
			s.snap.Usage.Model = ev.Model
		}
	case "usage":
		if ev.Usage != nil {
			if ev.Usage.InputTokens > 0 {
				s.snap.Usage.InputTokens = ev.Usage.InputTokens
			}
			if ev.Usage.OutputTokens > 0 {
				s.snap.Usage.OutputTokens = ev.Usage.OutputTokens
			}
			if ev.Usage.ContextPct > 0 {
				s.snap.Usage.ContextPct = ev.Usage.ContextPct
			}
			if ev.Usage.Model != "" {
				s.snap.Usage.Model = ev.Usage.Model
			}
		}
	case "state":
		if s.snap.State != StateExited {
			s.snap.State = ev.State
		}
	case "activity":
		s.snap.Activity = ev.Text
	case "text_delta":
		s.snap.State = StateWorking
		s.appendTextDeltaLocked(EntryAssistant, ev.Text)
	case "thought_delta":
		s.snap.State = StateWorking
		s.appendTextDeltaLocked(EntryThought, ev.Text)
	case "tool_start":
		s.snap.State = StateWorking
		if ev.ToolName != "" {
			s.snap.Activity = ev.ToolName
		}
		s.upsertToolLocked(ev)
	case "tool_update", "tool_end":
		s.upsertToolLocked(ev)
	case "plan":
		if len(ev.PlanSteps) > 0 {
			s.seq++
			s.snap.Entries = append(s.snap.Entries, Entry{
				ID:        fmt.Sprintf("plan-%d", s.seq),
				Kind:      EntryPlan,
				Timestamp: time.Now(),
				PlanSteps: append([]PlanStep(nil), ev.PlanSteps...),
			})
		}
	case "approval_request":
		s.snap.State = StateBlocked
		s.snap.Activity = ev.Text
		s.seq++
		ent := Entry{
			ID:         fmt.Sprintf("app-%d", s.seq),
			Kind:       EntryApproval,
			Timestamp:  time.Now(),
			Text:       ev.Text,
			ToolDetail: ev.ToolDetail,
			ApprovalID: ev.ApprovalID,
			Options:    append([]ApprovalOption(nil), ev.Options...),
		}
		s.snap.Entries = append(s.snap.Entries, ent)
		cp := ent
		s.snap.PendingApproval = &cp
	case "turn_done":
		if s.snap.State != StateExited {
			s.snap.State = StateDone
		}
		s.snap.Activity = ""
	case "error":
		if s.snap.State != StateExited {
			s.snap.State = StateError
		}
		s.snap.Err = ev.Err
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
		s.snap.State = StateExited
		fireExits = append([]func(){}, s.onExit...)
		s.onExit = nil
	}
	s.mu.Unlock()
	if recordSess != nil {
		DefaultHistory().Record(*recordSess)
	}
	s.notifyChange()
	for _, fn := range fireExits {
		if fn != nil {
			fn()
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
		return
	}
	s.seq++
	s.snap.Entries = append(s.snap.Entries, Entry{
		ID:        fmt.Sprintf("%s-%d", kind, s.seq),
		Kind:      kind,
		Timestamp: time.Now(),
		Text:      delta,
	})
}

func (s *Session) upsertToolLocked(ev Event) {
	if ev.ToolID != "" {
		if idx, ok := s.toolIdx[ev.ToolID]; ok && idx >= 0 && idx < len(s.snap.Entries) {
			if ev.ToolName != "" {
				s.snap.Entries[idx].ToolName = ev.ToolName
			}
			if ev.ToolStatus != "" {
				s.snap.Entries[idx].ToolStatus = ev.ToolStatus
			}
			if ev.ToolDetail != "" {
				s.snap.Entries[idx].ToolDetail = ev.ToolDetail
			}
			return
		}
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
		ToolDetail: ev.ToolDetail,
	}
	idx := len(s.snap.Entries)
	s.snap.Entries = append(s.snap.Entries, ent)
	if ev.ToolID != "" {
		s.toolIdx[ev.ToolID] = idx
	}
}
