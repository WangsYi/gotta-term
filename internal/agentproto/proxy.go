package agentproto

import (
	"context"
	"strings"
)

// ProxyActionRequest carries one mutating or query operation from a daemon-backed
// proxy Session to the owning daemonAgent in gotta-daemon.
type ProxyActionRequest struct {
	Action       string         `json:"action"`
	Text         string         `json:"text,omitempty"`
	Images       []ImageBlock   `json:"images,omitempty"`
	Steer        bool           `json:"steer,omitempty"`
	QueueID      string         `json:"queue_id,omitempty"`
	ApprovalID   string              `json:"approval_id,omitempty"`
	OptionID     string              `json:"option_id,omitempty"`
	Label        string              `json:"label,omitempty"`
	Allow        bool                `json:"allow,omitempty"`
	Answers      map[string][]string `json:"answers,omitempty"`
	BoolVal      bool           `json:"bool_val,omitempty"`
	IntVal       int            `json:"int_val,omitempty"`
	StrVal       string         `json:"str_val,omitempty"`
	Cwd          string         `json:"cwd,omitempty"`
	ToolKey      string         `json:"tool_key,omitempty"`
	Widget       *WidgetSpec    `json:"widget,omitempty"`
	WidgetID     string         `json:"widget_id,omitempty"`
	WidgetStatus string         `json:"widget_status,omitempty"`
	WidgetResult map[string]any `json:"widget_result,omitempty"`
	Activity     *ActivityCard  `json:"activity,omitempty"`
	Artifact     *Artifact      `json:"artifact,omitempty"`
	ArtifactID   string         `json:"artifact_id,omitempty"`
	AnnotationID string         `json:"annotation_id,omitempty"`
	Quote        string         `json:"quote,omitempty"`
	SharedState  map[string]any `json:"shared_state,omitempty"`
	PatchOps     []JSONPatchOp  `json:"patch_ops,omitempty"`
	FromUser     bool           `json:"from_user,omitempty"`
	Ephemeral    bool           `json:"ephemeral,omitempty"`
}

// ProxyActionResult carries the response of a ProxyActionRequest.
type ProxyActionResult struct {
	StrVal         string              `json:"str_val,omitempty"`
	IntVal         int                 `json:"int_val,omitempty"`
	BoolVal        bool                `json:"bool_val,omitempty"`
	RemoteSessions []SavedSession      `json:"remote_sessions,omitempty"`
	SideThread     *SideThreadState    `json:"side_thread,omitempty"`
	Artifact       *Artifact           `json:"artifact,omitempty"`
	Annotation     *ArtifactAnnotation `json:"annotation,omitempty"`
}

// ProxyBackend abstracts a remote daemon RPC + detach-safe stream backing a
// persistent native agent Session.
type ProxyBackend interface {
	Action(ctx context.Context, req ProxyActionRequest) (*ProxyActionResult, error)
	CloseStream() error
}

// NewProxySession constructs a Session whose lifecycle and state live inside a
// persistent gotta-daemon. Closing the returned Session detaches only the
// stream without terminating the underlying agent process.
func NewProxySession(initial Snapshot, backend ProxyBackend) *Session {
	sanitizeSnapshot(&initial)
	caps := initial.EffectiveCapabilities()
	initial.Capabilities = caps
	initial.SupportsApproval = caps.Permission != PermissionNone
	initial.SupportsFastMode = caps.FastMode
	s := &Session{
		proxy:       backend,
		snap:        initial,
		activeTurn:  initial.State == StateWorking || initial.State == StateBlocked || initial.State == StateStarting,
		toolIdx:     map[string]int{},
		widgetIdx:   map[string]int{},
		activityIdx: map[string]int{},
		sideThreads: map[string]*SideThreadState{},
	}
	s.syncSideThreadsFromSnapshotLocked(initial.SideThreads)
	s.rev.Store(1)
	return s
}

// IsDaemonBacked reports whether this Session is proxied to a persistent
// gotta-daemon agent session (so Close detaches rather than killing the agent).
func (s *Session) IsDaemonBacked() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	ok := s.proxy != nil
	s.mu.Unlock()
	return ok
}

// ApplyRemoteSnapshot replaces the proxy session's cached Snapshot with the
// latest state pushed by gotta-daemon and notifies UI listeners.
func (s *Session) ApplyRemoteSnapshot(snap Snapshot) {
	if s == nil {
		return
	}
	sanitizeSnapshot(&snap)
	caps := snap.EffectiveCapabilities()
	snap.Capabilities = caps
	snap.SupportsApproval = caps.Permission != PermissionNone
	snap.SupportsFastMode = caps.FastMode

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	wasExited := s.remoteExited || s.snap.State == StateExited
	s.remoteDisconnected = false
	s.snap = snap
	s.snap.Swarm = cloneSwarmState(snap.Swarm)
	s.syncSideThreadsFromSnapshotLocked(snap.SideThreads)
	s.activeTurn = snap.State == StateWorking || snap.State == StateBlocked || snap.State == StateStarting
	s.queue = append([]QueuedPrompt(nil), snap.QueuedPrompts...)
	nowExited := snap.State == StateExited
	if nowExited {
		s.remoteExited = true
	}
	var exits []func()
	if nowExited && !wasExited {
		exits = append([]func(){}, s.onExit...)
	}
	s.rev.Add(1)
	s.mu.Unlock()

	s.notifyChange()
	for _, fn := range exits {
		if fn != nil {
			fn()
		}
	}
}

// MarkRemoteExited records that the daemon-hosted agent exited (not merely
// detached) and fires registered OnExit callbacks once.
func (s *Session) MarkRemoteExited(errMsg string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	wasExited := s.remoteExited || s.snap.State == StateExited
	s.remoteExited = true
	s.activeTurn = false
	s.snap.State = StateExited
	if msg := strings.TrimSpace(errMsg); msg != "" {
		s.snap.Err = msg
	}
	var exits []func()
	if !wasExited {
		exits = append([]func(){}, s.onExit...)
	}
	s.rev.Add(1)
	s.mu.Unlock()

	s.notifyChange()
	for _, fn := range exits {
		if fn != nil {
			fn()
		}
	}
}

// IsDisconnected reports whether the daemon proxy event stream broke
// unexpectedly without a subsequent snapshot or explicit Close().
func (s *Session) IsDisconnected() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remoteDisconnected
}

// MarkRemoteDisconnected records that the proxy event stream broke unexpectedly
// (without an explicit Close() or frameExited). It clears activeTurn /
// "__stopping__" and moves any in-flight state to StateError so the UI stops
// spinning forever and surfaces the disconnect clearly.
func (s *Session) MarkRemoteDisconnected(errMsg string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed || s.remoteExited || s.snap.State == StateExited {
		s.mu.Unlock()
		return
	}
	s.remoteDisconnected = true
	if s.snap.State == StateWorking || s.snap.State == StateStarting || s.snap.State == StateBlocked {
		s.snap.State = StateError
	}
	s.activeTurn = false
	if s.snap.Activity == "__stopping__" || s.snap.Activity == "__sending__" || s.snap.State == StateError {
		s.snap.Activity = ""
	}
	msg := strings.TrimSpace(errMsg)
	if msg == "" {
		msg = "daemon stream disconnected"
	} else if !strings.Contains(strings.ToLower(msg), "daemon") {
		msg = "daemon stream disconnected: " + msg
	}
	s.snap.Err = msg
	s.rev.Add(1)
	s.mu.Unlock()

	s.notifyChange()
}
