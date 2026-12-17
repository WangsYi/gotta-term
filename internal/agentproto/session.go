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
	mu              sync.Mutex
	driver          Driver
	snap            Snapshot
	closed          bool
	onChg           []func()
	onExit          []func()
	seq             int
	toolIdx         map[string]int
	pendingHandoff  string
	recordedHistory bool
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
		pendingHandoff: strings.TrimSpace(opts.HandoffContext),
		snap: Snapshot{
			AgentID:          opts.Agent.ID,
			AgentName:        opts.Agent.Name,
			Protocol:         drv.Name(),
			TargetID:         opts.TargetID,
			Cwd:              opts.Cwd,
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
	return s, nil
}

// NewDemoSession creates a purely in-memory populated Session for GUI testing
// and screenshot verification without spawning an external process.
func NewDemoSession(snap Snapshot) *Session {
	caps := snap.EffectiveCapabilities()
	snap.Capabilities = caps
	snap.SupportsApproval = caps.Permission != PermissionNone
	snap.SupportsFastMode = caps.FastMode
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
	cp.AvailableModes = append([]ModeOption(nil), s.snap.AvailableModes...)
	cp.AvailableThinking = append([]string(nil), s.snap.AvailableThinking...)
	cp.AvailableModels = cloneModelOptions(s.snap.AvailableModels)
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
	return s.SendPromptWithAttachments(ctx, text, nil)
}

// SendPromptWithAttachments appends a user message (plus optional image blocks)
// and dispatches it over MultimodalDriver when supported, else falling back to
// referencing attached image file paths in text.
func (s *Session) SendPromptWithAttachments(ctx context.Context, text string, images []ImageBlock) error {
	text = strings.TrimSpace(text)
	if text == "" && len(images) == 0 {
		return nil
	}
	s.mu.Lock()
	if s.closed || s.driver == nil {
		s.mu.Unlock()
		return fmt.Errorf("agentproto: session closed")
	}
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
	s.snap.Activity = ""
	s.snap.TurnStartedAt = time.Now()
	s.snap.Err = ""
	drv := s.driver
	sid := s.snap.SessionID
	sfile := s.snap.SessionFile
	agID := s.snap.AgentID
	tgt := s.snap.TargetID
	cwd := s.snap.Cwd
	mdl := s.snap.Usage.Model
	shouldRecord := !s.recordedHistory
	if sid != "" && shouldRecord {
		s.recordedHistory = true
	}
	wireText := text
	if wireText == "" && len(images) > 0 {
		wireText = "Analyze the attached image."
	}
	if s.pendingHandoff != "" {
		wireText = s.pendingHandoff + "\n\n---\nUser's next message (continue directly from the conversation above):\n" + wireText
		s.pendingHandoff = ""
	}
	s.mu.Unlock()
	if sid != "" && shouldRecord {
		titleSrc := text
		if titleSrc == "" && len(images) > 0 {
			titleSrc = "[Image] " + images[0].Alt
		}
		DefaultHistory().Record(SavedSession{
			AgentID:      agID,
			SessionID:    sid,
			SessionFile:  sfile,
			TargetID:     tgt,
			Cwd:          cwd,
			Title:        extractTextPreview(titleSrc, 64),
			Model:        mdl,
			MessageCount: 1,
			Source:       "gotta",
		})
	}
	s.notifyChange()
	if ctx == nil {
		ctx = context.Background()
	}
	if len(images) > 0 {
		if md, ok := drv.(MultimodalDriver); ok {
			return md.SendPromptWithImages(ctx, wireText, images)
		}
		var refs []string
		for _, ib := range images {
			if p := strings.TrimSpace(ib.Path); p != "" {
				refs = append(refs, "@"+p)
			}
		}
		if len(refs) > 0 {
			wireText = strings.Join(refs, " ") + "\n" + wireText
		}
	}
	return drv.SendPrompt(ctx, wireText)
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
	model = strings.TrimSpace(model)
	if s == nil || model == "" {
		return nil
	}
	s.mu.Lock()
	s.snap.Usage.Model = model
	if opt, ok := findModelOption(s.snap.AvailableModels, model); ok {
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
	drv := s.driver
	s.mu.Unlock()
	s.notifyChange()
	if cd, ok := drv.(CommandDriver); ok {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := cd.SetModel(ctx, model); err != nil {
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
func (s *Session) SetMode(ctx context.Context, mode string) error {
	mode = strings.TrimSpace(mode)
	if s == nil || mode == "" {
		return nil
	}
	s.mu.Lock()
	s.snap.Mode = mode
	drv := s.driver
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
	return nil
}

// SetFastMode toggles fast speed tier on supported agents (e.g. Codex serviceTier=fast, Claude /fast).
func (s *Session) SetFastMode(ctx context.Context, enabled bool) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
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
		if err := cd.Compact(ctx); err != nil {
			s.recordSystemError(err)
			return err
		}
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
	s.seq++
	s.snap.Entries = append(s.snap.Entries, Entry{
		ID:        fmt.Sprintf("sys-%d", s.seq),
		Kind:      EntrySystem,
		Timestamp: time.Now(),
		Text:      "Started a new session (/clear)",
	})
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
		if s.driver != nil && ev.SessionID != "" && len(s.snap.Entries) > 0 {
			cp := SavedSession{
				AgentID:      s.snap.AgentID,
				SessionID:    ev.SessionID,
				SessionFile:  s.snap.SessionFile,
				TargetID:     s.snap.TargetID,
				Cwd:          s.snap.Cwd,
				Model:        s.snap.Usage.Model,
				MessageCount: len(s.snap.Entries),
				Source:       "gotta",
			}
			recordSess = &cp
		}
	case "session_file":
		s.snap.SessionFile = ev.SessionFile
		if s.driver != nil && s.snap.SessionID != "" && ev.SessionFile != "" && len(s.snap.Entries) > 0 {
			cp := SavedSession{
				AgentID:      s.snap.AgentID,
				SessionID:    s.snap.SessionID,
				SessionFile:  ev.SessionFile,
				TargetID:     s.snap.TargetID,
				Cwd:          s.snap.Cwd,
				Model:        s.snap.Usage.Model,
				MessageCount: len(s.snap.Entries),
				Source:       "gotta",
			}
			recordSess = &cp
		}
	case "commands":
		s.snap.AvailableCommands = append([]SlashCommand(nil), ev.Commands...)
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
		}
		if len(ev.Modes) > 0 {
			s.snap.AvailableModes = append([]ModeOption(nil), ev.Modes...)
		}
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
		if ev.Usage != nil {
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
			if ev.Usage.ContextPct > 0 {
				s.snap.Usage.ContextPct = ev.Usage.ContextPct
			} else if s.snap.ContextWindow > 0 && s.snap.Usage.ContextTokens > 0 {
				pct := s.snap.Usage.ContextTokens * 100 / s.snap.ContextWindow
				if pct > 100 {
					pct = 100
				}
				s.snap.Usage.ContextPct = pct
			}
			if ev.Usage.Model != "" {
				s.snap.Usage.Model = ev.Usage.Model
			}
		}
	case "state":
		if s.snap.State != StateExited {
			s.snap.State = ev.State
		}
		if ev.SupportsApproval != nil {
			s.snap.SupportsApproval = *ev.SupportsApproval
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
	case "text_delta":
		s.snap.State = StateWorking
		if s.runningToolNameLocked() == "" {
			s.snap.Activity = "__responding__"
		}
		s.appendTextDeltaLocked(EntryAssistant, ev.Text)
	case "thought_delta":
		s.snap.State = StateWorking
		if s.runningToolNameLocked() == "" {
			s.snap.Activity = "__thinking__"
		}
		s.appendTextDeltaLocked(EntryThought, ev.Text)
	case "tool_start":
		s.snap.State = StateWorking
		if ev.ToolName != "" {
			s.snap.Activity = ev.ToolName
		}
		s.upsertToolLocked(ev)
	case "tool_update":
		s.upsertToolLocked(ev)
	case "tool_end":
		if ev.ToolStatus == "" {
			ev.ToolStatus = "completed"
		}
		s.upsertToolLocked(ev)
		s.snap.Activity = s.runningToolNameLocked()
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
		for i := len(s.snap.Entries) - 1; i >= 0; i-- {
			e := &s.snap.Entries[i]
			if e.Kind == EntryUser {
				break
			}
			if e.Kind == EntryToolCall && e.ToolStatus == "running" {
				e.ToolStatus = "completed"
			}
		}
		if s.snap.State != StateExited {
			s.snap.State = StateDone
		}
		s.snap.Activity = ""
	case "error":
		if s.snap.State != StateExited {
			if ev.State != "" {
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
		if len(out[i].PlanSteps) > 0 {
			out[i].PlanSteps = append([]PlanStep(nil), out[i].PlanSteps...)
		}
	}
	return out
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
	// Match bare model ID without provider prefix (e.g. "infernix-qwen4-nvfp4" matches "litellm/infernix-qwen4-nvfp4").
	for _, m := range models {
		if _, after, ok := strings.Cut(m.ID, "/"); ok && strings.EqualFold(after, q) {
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
