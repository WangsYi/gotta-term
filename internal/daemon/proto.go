package daemon

import (
	"encoding/binary"
	"encoding/json"
	"io"
)

// Binary attach frame types.
const (
	frameOutput byte = 0x01
	frameInput  byte = 0x02
	frameResize byte = 0x03
	frameExited byte = 0x04
)

type handshakeReq struct {
	Token  string `json:"token"`
	Mode   string `json:"mode"` // "rpc", "events", "attach"
	PaneID string `json:"pane_id,omitempty"`
	Cols   int    `json:"cols,omitempty"`
	Rows   int    `json:"rows,omitempty"`
	Replay bool   `json:"replay,omitempty"`
}

type handshakeResp struct {
	OK    bool      `json:"ok"`
	Error string    `json:"error,omitempty"`
	Pane  *PaneInfo `json:"pane,omitempty"`
}

type rpcReq struct {
	ID     uint64          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type rpcResp struct {
	ID     uint64 `json:"id"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

// CreateSessionRequest creates a named or unnamed daemon workspace session.
type CreateSessionRequest struct {
	Label string `json:"label,omitempty"`
	Cwd   string `json:"cwd,omitempty"`
}

// RenameRequest assigns a new label to a session or pane resolved by target.
type RenameRequest struct {
	Target string `json:"target"`
	Label  string `json:"label"`
}

// TargetRequest addresses one session or pane by ID, exact label, or unique prefix.
type TargetRequest struct {
	Target string `json:"target"`
}

// ListPanesRequest optionally filters panes to one session target.
type ListPanesRequest struct {
	Session string `json:"session,omitempty"`
}

// CreatePaneRequest spawns a shell or explicit command inside a daemon pane.
type CreatePaneRequest struct {
	Session  string   `json:"session,omitempty"`
	Label    string   `json:"label,omitempty"`
	Shell    string   `json:"shell,omitempty"`
	Command  []string `json:"command,omitempty"`
	Cwd      string   `json:"cwd,omitempty"`
	Cols     int      `json:"cols,omitempty"`
	Rows     int      `json:"rows,omitempty"`
	KeepOpen bool     `json:"keep_open,omitempty"`
	Env      []string `json:"env,omitempty"`
}

// CaptureRequest retrieves ANSI-stripped screen/scrollback text from a pane.
type CaptureRequest struct {
	Target string `json:"target"`
	Lines  int    `json:"lines,omitempty"`
	Trim   bool   `json:"trim,omitempty"`
}

// CaptureResult holds the captured pane text.
type CaptureResult struct {
	PaneID string `json:"pane_id"`
	Text   string `json:"text"`
}

// SendRequest writes raw text or bytes to a pane's PTY input.
type SendRequest struct {
	Target string `json:"target"`
	Text   string `json:"text"`
	Enter  bool   `json:"enter,omitempty"`
}

// SendKeyRequest sends one or more named keys to a pane's PTY input.
type SendKeyRequest struct {
	Target string   `json:"target"`
	Keys   []string `json:"keys"`
}

// WaitRequest blocks until the target pane exits (or ctx expires).
type WaitRequest struct {
	Target    string `json:"target"`
	TimeoutMs int64  `json:"timeout_ms,omitempty"`
}

// WaitResult reports a waited pane's exit code.
type WaitResult struct {
	PaneID   string `json:"pane_id"`
	ExitCode int    `json:"exit_code"`
}

// ResizeRequest updates a pane's PTY dimensions.
type ResizeRequest struct {
	Target string `json:"target"`
	Cols   int    `json:"cols"`
	Rows   int    `json:"rows"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// RestoreResumeRequest restarts one or all persisted OSC 7577 programs.
type RestoreResumeRequest struct {
	ID      string `json:"id,omitempty"`      // empty + All=true restores all
	All     bool   `json:"all,omitempty"`
	Session string `json:"session,omitempty"`
}

func writeFrame(w io.Writer, typ byte, payload []byte) error {
	var hdr [5]byte
	hdr[0] = typ
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	if n > 16<<20 {
		return 0, nil, io.ErrShortBuffer
	}
	var payload []byte
	if n > 0 {
		payload = make([]byte, n)
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
	}
	return hdr[0], payload, nil
}
