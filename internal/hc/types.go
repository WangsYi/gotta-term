package hc

import (
	"encoding/json"
	"errors"
	"strings"
)

// Terminal is one terminal a core runs (the API's `Terminal` record):
// this machine's, or another machine's as `machine/t7`.
type Terminal struct {
	Address    string            `json:"address"`
	Argv       []string          `json:"argv"`
	Cols       int               `json:"cols"`
	Rows       int               `json:"rows"`
	Cwd        string            `json:"cwd"`
	CreatedMS  int64             `json:"created_ms"`
	State      string            `json:"state"` // live or finished
	Name       *string           `json:"name"`
	Labels     map[string]string `json:"labels"`
	Parent     *string           `json:"parent"`
	Title      string            `json:"title"`
	Identity   string            `json:"identity"`
	Status     *Status           `json:"status"`
	StatusMS   *int64            `json:"status_ms"`
	Records    map[string]Status `json:"records"`
	Reported   bool              `json:"reported"`
	Turn       int               `json:"turn"`
	Foreground *Foreground       `json:"foreground"`
	PID        *int              `json:"pid"`
	Keep       bool              `json:"keep"`
	Reason     *string           `json:"reason"`
	ExitCode   *int              `json:"exit_code"`
	Signal     *int              `json:"signal"`
	FinishedMS *int64            `json:"finished_ms"`
	Notify     bool              `json:"notify"`
	Rm         bool              `json:"rm"`
	Screen     string            `json:"screen"`
}

// Status is the program's own word for what it is doing (OSC 7501):
// the runtime never guesses from the screen.
type Status struct {
	State    string  `json:"state"` // idle, working, done, blocked, error
	App      string  `json:"app"`
	Title    string  `json:"title"`
	Msg      string  `json:"msg"`
	Kind     *string `json:"kind"` // permission, question or auth
	Progress *int    `json:"progress"`
}

// Foreground is what runs in a terminal now.
type Foreground struct {
	PID  int      `json:"pid"`
	Name string   `json:"name"`
	Argv []string `json:"argv"`
	Cwd  string   `json:"cwd"`
}

// MachineView is what `terminal.list` says about a connected machine.
type MachineView struct {
	Name    string  `json:"name"`
	Target  string  `json:"target"`
	ID      string  `json:"id"`
	Host    string  `json:"host"`
	Version string  `json:"version"`
	Session *string `json:"session"`
	State   string  `json:"state"` // connecting, connected, needs_login, unreachable
	SinceMS *int64  `json:"since_ms"`
	Via     bool    `json:"via"`
}

// ListResult is `terminal.list`.
type ListResult struct {
	Terminals      []Terminal    `json:"terminals"`
	HiddenFinished int           `json:"hidden_finished"`
	Machines       []MachineView `json:"machines"`
}

// AttachResult is `terminal.attach`: the stream channel and the record.
type AttachResult struct {
	Channel             uint32   `json:"channel"`
	Terminal            Terminal `json:"terminal"`
	ResizeNotifications bool     `json:"resize_notifications"`
	AutomaticInput      bool     `json:"automatic_input"`
}

// SubscribeResult is `events.subscribe`: a snapshot, then events on the
// channel (framed) or on the connection (plain).
type SubscribeResult struct {
	Seq       int64      `json:"seq"`
	Channel   *uint32    `json:"channel"`
	Terminals []Terminal `json:"terminals"`
}

// HelloResult is the handshake's answer.
type HelloResult struct {
	Generation int      `json:"generation"`
	Version    string   `json:"version"`
	Framed     bool     `json:"framed"`
	Methods    []string `json:"methods"`
	Features   []string `json:"features"`
	Core       struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"core"`
}

// Event is one notification from `events.subscribe`; Data is the
// type-specific patch, applied to the snapshot the record came with.
type Event struct {
	Seq      int64           `json:"seq"`
	Type     string          `json:"type"`
	Terminal string          `json:"terminal"`
	Data     json.RawMessage `json:"data"`
}

// HasFeature reports whether the core advertised a capability.
func (h HelloResult) HasFeature(name string) bool {
	for _, f := range h.Features {
		if f == name {
			return true
		}
	}
	return false
}

// DisplayName is what a picker shows for a terminal: its name, else its
// title, else its address.
func (t *Terminal) DisplayName() string {
	if t == nil {
		return ""
	}
	if t.Name != nil && *t.Name != "" {
		return *t.Name
	}
	if title := strings.TrimSpace(t.Title); title != "" {
		return title
	}
	if t.Foreground != nil && t.Foreground.Name != "" {
		return t.Foreground.Name
	}
	return t.Address
}

// AgentName is the program the status came from, or the foreground
// program when it never reported: the closest thing to "which agent".
func (t *Terminal) AgentName() string {
	if t.Status != nil && t.Status.App != "" {
		return t.Status.App
	}
	if t.Foreground != nil && t.Foreground.Name != "" {
		return t.Foreground.Name
	}
	if len(t.Argv) > 0 {
		return baseName(t.Argv[0])
	}
	return ""
}

// StatusMsg is the program's own note about what it is doing, "" when it
// said nothing — the line an agent list shows under the name.
func (t *Terminal) StatusMsg() string {
	if t.Status == nil {
		return ""
	}
	return t.Status.Msg
}

// StatusTitle is the agent's own line about the task it is on, "" when it
// never sent one. A terminal can be reported and still carry no status at
// all — the program cleared it (Ctrl+C does that) — so every reader asks
// here rather than reaching into a field that may not be there.
func (t *Terminal) StatusTitle() string {
	if t.Status == nil {
		return ""
	}
	return t.Status.Title
}

// StatusWord is the status state normalised for display: idle, working,
// done, blocked, error, or "" when the program has not reported.
func (t *Terminal) StatusWord() string {
	if t.Status == nil {
		return ""
	}
	return t.Status.State
}

func baseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// MachineOf splits an address into its machine and local part: "box/t7"
// is terminal t7 on machine box, "t7" is here.
func MachineOf(address string) (machine, local string) {
	if i := strings.IndexByte(address, '/'); i >= 0 {
		return address[:i], address[i+1:]
	}
	return "", address
}

// errCode pulls the JSON-RPC error out of a response.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    struct {
		Kind string `json:"kind"`
		Hint string `json:"hint"`
	} `json:"data"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	msg := e.Message
	if e.Data.Kind != "" {
		msg = e.Data.Kind + ": " + msg
	}
	if e.Data.Hint != "" {
		msg += " (" + e.Data.Hint + ")"
	}
	return strings.TrimSpace(msg)
}

// KindOf reports the stable error kind a core answered with, so a
// caller can act on not_found / blocked / conflict without matching text.
func KindOf(err error) string {
	var e *rpcError
	if errors.As(err, &e) {
		return e.Data.Kind
	}
	return ""
}
