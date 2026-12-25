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
	Version    string    `json:"version"`
	Host       string    `json:"host"`
	Addr       string    `json:"addr"`
	PID        int       `json:"pid"`
	AutoResume bool      `json:"auto_resume"`
	Epoch      uint64    `json:"epoch"`
	Revision   uint64    `json:"revision"`
	StartedAt  time.Time `json:"started_at"`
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
	State    string    `json:"state,omitempty"`
	App      string    `json:"app,omitempty"`
	Kind     string    `json:"kind,omitempty"`
	Title    string    `json:"title,omitempty"`
	Msg      string    `json:"msg,omitempty"`
	Progress int       `json:"progress"`
	At       time.Time `json:"at,omitempty"`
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
	ID            string        `json:"id"`
	SessionID     string        `json:"session_id"`
	Label         string        `json:"label,omitempty"`
	Title         string        `json:"title,omitempty"`
	Cwd           string        `json:"cwd,omitempty"`
	Shell         string        `json:"shell,omitempty"`
	Command       []string      `json:"command,omitempty"`
	Cols          int           `json:"cols"`
	Rows          int           `json:"rows"`
	PID           int           `json:"pid"`
	Running       bool          `json:"running"`
	ExitCode      int           `json:"exit_code"`
	KeepOpen      bool          `json:"keep_open"`
	CreatedAt     time.Time     `json:"created_at"`
	ExitedAt      *time.Time    `json:"exited_at,omitempty"`
	AttachedCount int           `json:"attached_count"`
	Epoch         uint64        `json:"epoch"`
	Revision      uint64        `json:"revision"`
	Status        ProgramStatus `json:"status"`
	Resume        *ResumeInfo   `json:"resume,omitempty"`
}

// IsNewerThan reports whether p represents a strictly newer fenced snapshot
// than prev (higher Epoch, or equal Epoch with higher Revision).
func (p PaneInfo) IsNewerThan(prev PaneInfo) bool {
	if p.Epoch != prev.Epoch {
		return p.Epoch > prev.Epoch
	}
	return p.Revision > prev.Revision
}

// UIAction is an advisory layout event sent by CLI automation (`gotta split`,
// `gotta run --split`) so any attached Gotta GUI opens and attaches the pane live.
type UIAction struct {
	Kind         string `json:"kind"` // "split", "tab", "focus"
	Host         string `json:"host,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	PaneID       string `json:"pane_id"`
	SourcePaneID string `json:"source_pane_id,omitempty"`
	SplitDir     string `json:"split_dir,omitempty"` // "right", "below"
	Focus        bool   `json:"focus"`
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
}
