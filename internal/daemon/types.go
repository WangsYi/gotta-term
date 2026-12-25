// Package daemon implements Gotta's persistent client-server terminal multiplexer,
// owning PTY sessions, scrollback buffers, OSC 7501 status tracking, OSC 7577
// MAC-signed Program Resume records, and programmatic agent control RPCs.
package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gotta/internal/agentproto"
)

// DefaultStateDir returns the directory used to store daemon.json and resume.json.
// GOTTA_DAEMON_STATE overrides the default OS-specific location (used for tests).
func DefaultStateDir() string {
	if env := strings.TrimSpace(os.Getenv("GOTTA_DAEMON_STATE")); env != "" {
		return env
	}
	if runtime.GOOS == "windows" {
		if dir, err := os.UserCacheDir(); err == nil && dir != "" {
			return filepath.Join(dir, "gotta", "daemon")
		}
		if base := os.Getenv("LOCALAPPDATA"); base != "" {
			return filepath.Join(base, "gotta", "daemon")
		}
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdg != "" {
		return filepath.Join(xdg, "gotta", "daemon")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".local", "state", "gotta", "daemon")
	}
	return filepath.Join(os.TempDir(), "gotta-daemon")
}

// ServerInfo describes a running daemon instance.
type ServerInfo struct {
	Version       string    `json:"version"`
	Host          string    `json:"host"`
	Addr          string    `json:"addr"`
	WebAPIAddr    string    `json:"web_api_addr,omitempty"`
	PID           int       `json:"pid"`
	AutoResume    bool      `json:"auto_resume"`
	Epoch         uint64    `json:"epoch"`
	Revision      uint64    `json:"revision"`
	StartedAt     time.Time `json:"started_at"`
	Sessions      int       `json:"sessions"`
	Panes         int       `json:"panes"`
	AgentSessions int       `json:"agent_sessions,omitempty"`
	Resumes       int       `json:"resumes"`
}

// SessionInfo describes one daemon workspace/session container.
type SessionInfo struct {
	ID        string    `json:"id"`
	Label     string    `json:"label,omitempty"`
	Cwd       string    `json:"cwd,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	PaneCount int       `json:"pane_count"`
}

// ProgramStatus holds an agent's self-reported state via OSC 7501.
type ProgramStatus struct {
	ID       string    `json:"id,omitempty"`
	State    string    `json:"state,omitempty"`
	App      string    `json:"app,omitempty"`
	Kind     string    `json:"kind,omitempty"`
	Title    string    `json:"title,omitempty"`
	Msg      string    `json:"msg,omitempty"`
	Progress int       `json:"progress"`
	At       time.Time `json:"at,omitempty"`
}

// PaneNotify describes a desktop notification emitted by a pane via OSC 9, 777, or 99.
type PaneNotify struct {
	ID      string    `json:"id,omitempty"`
	Title   string    `json:"title,omitempty"`
	Body    string    `json:"body,omitempty"`
	Urgency int       `json:"urgency,omitempty"` // 0=low, 1=normal, 2=critical
	At      time.Time `json:"at,omitempty"`
}

// ResumeInfo holds an authenticated OSC 7577 Program Resume record (never any secret token).
type ResumeInfo struct {
	ID         string    `json:"id"`
	SessionID  string    `json:"session_id,omitempty"`
	PaneID     string    `json:"pane_id,omitempty"`
	Label      string    `json:"label,omitempty"`
	PID        int       `json:"pid"`
	Time       int64     `json:"time"`
	Argv       []string  `json:"argv"`
	Cwd        string    `json:"cwd,omitempty"`
	VerifiedAt time.Time `json:"verified_at"`
}

// PaneInfo describes one daemon-owned terminal pane (Rex "block").
type PaneInfo struct {
	ID            string                   `json:"id"`
	SessionID     string                   `json:"session_id"`
	Label         string                   `json:"label,omitempty"`
	Title         string                   `json:"title,omitempty"`
	Cwd           string                   `json:"cwd,omitempty"`
	Shell         string                   `json:"shell,omitempty"`
	Command       []string                 `json:"command,omitempty"`
	Cols          int                      `json:"cols"`
	Rows          int                      `json:"rows"`
	PID           int                      `json:"pid"`
	Running       bool                     `json:"running"`
	ExitCode      int                      `json:"exit_code"`
	KeepOpen      bool                     `json:"keep_open"`
	CreatedAt     time.Time                `json:"created_at"`
	ExitedAt      *time.Time               `json:"exited_at,omitempty"`
	AttachedCount int                      `json:"attached_count"`
	Epoch         uint64                   `json:"epoch"`
	Revision      uint64                   `json:"revision"`
	Status        ProgramStatus            `json:"status"`
	SubStatuses   map[string]ProgramStatus `json:"sub_statuses,omitempty"`
	ProgressState int                      `json:"progress_state,omitempty"` // 0=hidden,1=normal,2=error,3=indeterminate,4=paused
	Progress      int                      `json:"progress"`                 // -1 when unset, else 0..100
	Resume        *ResumeInfo              `json:"resume,omitempty"`
}

// IsNewerThan reports whether p represents a strictly newer fenced snapshot
// than prev (higher Epoch, or equal Epoch with higher Revision).
func (p PaneInfo) IsNewerThan(prev PaneInfo) bool {
	if p.Epoch != prev.Epoch {
		return p.Epoch > prev.Epoch
	}
	return p.Revision > prev.Revision
}

// UIAction is an advisory layout/UI event sent by CLI automation (`gotta split`,
// `gotta focus`, `gotta zoom`, `gotta swap`, `gotta notify`, `gotta open`) so
// any attached Gotta GUI acts on it live.
type UIAction struct {
	Kind         string  `json:"kind"` // "split", "tab", "focus", "zoom", "swap", "notify", "open"
	Host         string  `json:"host,omitempty"`
	SessionID    string  `json:"session_id,omitempty"`
	PaneID       string  `json:"pane_id,omitempty"`
	SourcePaneID string  `json:"source_pane_id,omitempty"`
	TargetPaneID string  `json:"target_pane_id,omitempty"`
	SplitDir     string  `json:"split_dir,omitempty"` // "left", "right", "above", "below"
	Ratio        float64 `json:"ratio,omitempty"`
	Focus        bool    `json:"focus,omitempty"`
	ZoomMode     string  `json:"zoom_mode,omitempty"` // "", "on", "off"
	Title        string  `json:"title,omitempty"`
	Body         string  `json:"body,omitempty"`
	URL          string  `json:"url,omitempty"`
}

// AgentInfo describes one daemon-hosted native structured agent session.
type AgentInfo struct {
	ID                 string           `json:"id"`
	Label              string           `json:"label,omitempty"`
	Title              string           `json:"title,omitempty"`
	AgentID            string           `json:"agent_id"`
	AgentName          string           `json:"agent_name,omitempty"`
	Protocol           string           `json:"protocol,omitempty"`
	TargetID           string           `json:"target_id,omitempty"`
	Cwd                string           `json:"cwd,omitempty"`
	Model              string           `json:"model,omitempty"`
	State              agentproto.State `json:"state"`
	Activity           string           `json:"activity,omitempty"`
	HasPendingApproval bool             `json:"has_pending_approval,omitempty"`
	SessionID          string           `json:"session_id,omitempty"`
	Running            bool             `json:"running"`
	CreatedAt          time.Time        `json:"created_at"`
	AttachedCount      int              `json:"attached_count"`
	Epoch              uint64           `json:"epoch"`
	Revision           uint64           `json:"revision"`
}

// IsNewerThan reports whether a represents a strictly newer fenced snapshot
// than prev (higher Epoch, or equal Epoch with higher Revision).
func (a AgentInfo) IsNewerThan(prev AgentInfo) bool {
	if a.Epoch != prev.Epoch {
		return a.Epoch > prev.Epoch
	}
	return a.Revision > prev.Revision
}

// Event is pushed over the daemon's "events" stream to attached GUIs/watchers.
type Event struct {
	Type      string       `json:"type"`
	Host      string       `json:"host,omitempty"`
	SessionID string       `json:"session_id,omitempty"`
	PaneID    string       `json:"pane_id,omitempty"`
	AgentID   string       `json:"agent_id,omitempty"`
	Session   *SessionInfo `json:"session,omitempty"`
	Pane      *PaneInfo    `json:"pane,omitempty"`
	Agent     *AgentInfo   `json:"agent,omitempty"`
	Resume    *ResumeInfo  `json:"resume,omitempty"`
	Action    *UIAction    `json:"action,omitempty"`
	Notify    *PaneNotify  `json:"notify,omitempty"`
}

// RPCParamField documents one JSON parameter or result field of a daemon RPC method.
type RPCParamField struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Required    bool   `json:"required,omitempty"`
	Description string `json:"description"`
}

// RPCMethodDoc describes one daemon RPC method for self-documenting introspection.
type RPCMethodDoc struct {
	Name         string          `json:"name"`
	Category     string          `json:"category"`
	Summary      string          `json:"summary"`
	Params       []RPCParamField `json:"params,omitempty"`
	ResultType   string          `json:"result_type,omitempty"`
	ResultFields []RPCParamField `json:"result_fields,omitempty"`
}
