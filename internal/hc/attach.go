package hc

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
)

// Stream is one attach channel: the core's terminal bytes arrive on it,
// and what the viewer types goes back as DATA on the same channel.
//
// The first bytes are the first paint (screen, optional history, status
// and title); everything after is the program's own output.
type Stream struct {
	c    *Conn
	ch   uint32
	term string

	onData   func([]byte)
	onResize func(cols, rows int)
	onClose  func(reason string)

	mu     sync.Mutex
	closed bool
	hook   func(reason string)
}

// SetCloseHook installs the function called when the stream ends; a
// bridge uses it to say why its pane is closing.
func (s *Stream) SetCloseHook(fn func(reason string)) {
	s.mu.Lock()
	s.hook = fn
	s.mu.Unlock()
}

// Channel is the stream's channel number.
func (s *Stream) Channel() uint32 { return s.ch }

// Terminal is the address the stream is attached to.
func (s *Stream) Terminal() string { return s.term }

// Write sends input bytes to the program, exactly as a terminal would:
// keys, pastes and mouse reports are all just bytes here.
func (s *Stream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return 0, errors.New("hc: stream closed")
	}
	if err := s.c.writeFrame(s.ch, kindData, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Resize tells the core this viewer's size. The last active viewer owns
// the size, so typing into a pane makes it the one the program sees.
func (s *Stream) Resize(cols, rows int) error {
	if cols < 1 || rows < 1 {
		return nil
	}
	return s.c.writeFrame(s.ch, kindResize, resizePayload(cols, rows))
}

// Focus reports whether this viewer has the user's attention.
func (s *Stream) Focus(gained bool) error {
	var b byte
	if gained {
		b = 1
	}
	return s.c.writeFrame(s.ch, kindFocus, []byte{b})
}

// Close detaches: the core answers with a CLOSE and the program keeps
// running without this viewer.
func (s *Stream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	s.c.unregister(s.ch)
	return s.c.writeFrame(s.ch, kindClose, nil)
}

func (s *Stream) data(b []byte) {
	if s.onData != nil {
		s.onData(b)
	}
}

func (s *Stream) close(reason string) {
	s.mu.Lock()
	s.closed = true
	hook := s.hook
	onClose := s.onClose
	s.mu.Unlock()
	if onClose != nil {
		onClose(reason)
	}
	if hook != nil {
		hook(reason)
	}
}

// Attach opens a live view of one terminal. observe makes it read-only:
// the core never lets an observer type or resize.
func (c *Conn) Attach(ctx context.Context, terminal string, cols, rows, history int, observe bool, onData func([]byte)) (*Stream, AttachResult, error) {
	if cols < 1 || rows < 1 {
		cols, rows = 120, 32
	}
	params := map[string]any{
		"terminal": terminal,
		"cols":     cols,
		"rows":     rows,
		"history":  history,
		"observe":  observe,
	}
	var res AttachResult
	if err := c.Call(ctx, "terminal.attach", params, &res); err != nil {
		return nil, res, err
	}
	s := &Stream{c: c, ch: res.Channel, term: terminal, onData: onData}
	s.onClose = s.close
	c.register(res.Channel, s)
	return s, res, nil
}

// ReadResult is `terminal.read`: the rendered screen, maybe with
// history stitched above it (a full-screen app is read by scrolling).
type ReadResult struct {
	Text     string `json:"text"`
	Complete bool   `json:"complete"`
	How      string `json:"how"` // screen, history or stitched
	Why      *string `json:"why"`
}

// Read prints what a terminal shows without attaching to it.
func (c *Conn) Read(ctx context.Context, terminal string, lines int) (ReadResult, error) {
	var res ReadResult
	err := c.Call(ctx, "terminal.read", map[string]any{"terminal": terminal, "lines": lines}, &res)
	return res, err
}

// List is `terminal.list`: every terminal here and on connected machines.
func (c *Conn) List(ctx context.Context, all bool) (ListResult, error) {
	var res ListResult
	err := c.Call(ctx, "terminal.list", map[string]any{"all": all}, &res)
	return res, err
}

// Machines is `machine.list`: the machines this core is connected to,
// besides itself. A client tab shows one machine, so this is how the
// picker learns which ones exist.
func (c *Conn) Machines(ctx context.Context) ([]MachineView, error) {
	var res struct {
		Machines []MachineView `json:"machines"`
	}
	err := c.Call(ctx, "machine.list", map[string]any{}, &res)
	return res.Machines, err
}

// HasMethod reports whether the core advertised a method: an older core
// without machine.list still opens a client on this machine.
func (c *Conn) HasMethod(name string) bool {
	for _, m := range c.hello.Methods {
		if m == name {
			return true
		}
	}
	return false
}

// Get is `terminal.get`: one record, fresh.
func (c *Conn) Get(ctx context.Context, terminal string) (Terminal, error) {
	var t Terminal
	err := c.Call(ctx, "terminal.get", map[string]any{"terminal": terminal}, &t)
	return t, err
}

// Send pastes text into a terminal and presses Enter.
func (c *Conn) Send(ctx context.Context, terminal, text string, force bool) error {
	return c.Call(ctx, "terminal.send", map[string]any{
		"terminal": terminal, "text": text, "force": force,
	}, nil)
}

// Keys presses named keys: enter, esc, up, ctrl+c, alt+x, f5, a.
func (c *Conn) Keys(ctx context.Context, terminal string, keys ...string) error {
	return c.Call(ctx, "terminal.keys", map[string]any{"terminal": terminal, "keys": keys}, nil)
}

// Kill ends a terminal's program.
func (c *Conn) Kill(ctx context.Context, terminal string) error {
	if c.KillFunc != nil {
		return c.KillFunc(ctx, terminal)
	}
	return c.Call(ctx, "terminal.kill", map[string]any{"terminal": terminal}, nil)
}

// Rm removes a terminal from the core, ending its program.
func (c *Conn) Rm(ctx context.Context, terminal string) error {
	if c.RmFunc != nil {
		return c.RmFunc(ctx, terminal)
	}
	return c.Call(ctx, "terminal.rm", map[string]any{"terminal": terminal}, nil)
}

// Keep asks for a lost program to be replaced by a shell, in place.
func (c *Conn) Keep(ctx context.Context, terminal string, keep bool) error {
	if c.KeepFunc != nil {
		return c.KeepFunc(ctx, terminal, keep)
	}
	return c.Call(ctx, "terminal.keep", map[string]any{"terminal": terminal, "keep": keep}, nil)
}

// Label sets labels; an empty value removes one.
func (c *Conn) Label(ctx context.Context, terminal string, labels map[string]string) error {
	return c.Call(ctx, "terminal.label", map[string]any{"terminal": terminal, "labels": labels}, nil)
}

// RunParams start a terminal. Zero values leave the core's defaults.
type RunParams struct {
	Argv     []string          `json:"argv,omitempty"`
	Line     string            `json:"line,omitempty"`
	Name     string            `json:"name,omitempty"`
	Cwd      string            `json:"cwd,omitempty"`
	On       string            `json:"on,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
	Parent   string            `json:"parent,omitempty"`
	Keep     bool              `json:"keep,omitempty"`
	NoParent bool              `json:"no_parent,omitempty"`
	Size     *InitialSize      `json:"size,omitempty"`
	Wait     bool              `json:"wait,omitempty"`
}

// InitialSize is a new terminal's grid before its program starts.
type InitialSize struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

// RunResult is what `terminal.run` answers: the new terminal's record,
// flattened, plus its output when the call waited for it.
type RunResult struct {
	Terminal
	Output *string `json:"output"`
	// FirstMessage reports whether a template's first message went in.
	FirstMessage json.RawMessage `json:"first_message"`
}

// Run starts a program (or the machine's shell) in a new terminal.
func (c *Conn) Run(ctx context.Context, p RunParams) (RunResult, error) {
	if c.RunFunc != nil {
		return c.RunFunc(ctx, p)
	}
	params := map[string]any{}
	if len(p.Argv) > 0 {
		params["argv"] = p.Argv
	}
	if p.Line != "" {
		params["line"] = p.Line
	}
	if p.Name != "" {
		params["name"] = p.Name
	}
	if p.Cwd != "" {
		params["cwd"] = p.Cwd
	}
	if p.On != "" {
		params["on"] = p.On
	}
	if len(p.Env) > 0 {
		params["env"] = p.Env
	}
	if len(p.Labels) > 0 {
		params["labels"] = p.Labels
	}
	if p.Parent != "" {
		params["parent"] = p.Parent
	}
	if p.Size != nil {
		params["size"] = p.Size
	}
	if p.Keep {
		params["keep"] = true
	}
	if p.NoParent {
		params["no_parent"] = true
	}
	if p.Wait {
		params["wait"] = true
	}
	var res RunResult
	if err := c.Call(ctx, "terminal.run", params, &res); err != nil {
		return res, err
	}
	return res, nil
}

// Templates lists the templates a core offers.
func (c *Conn) Templates(ctx context.Context) ([]TemplateInfo, error) {
	var res struct {
		Templates []TemplateInfo `json:"templates"`
	}
	err := c.Call(ctx, "templates.list", map[string]any{}, &res)
	return res.Templates, err
}

// TemplateInfo is one reusable program+role.
type TemplateInfo struct {
	Name  string `json:"name"`
	About string `json:"about"`
}
