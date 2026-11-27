package herdr

import (
	"context"
	"errors"
	"io"
	"sync"
)

// Bridge joins one herdr terminal session to one local terminal: the
// frames a server sends are rendered by writing their bytes out, and
// what the user types goes back as control commands.
//
// It is deliberately transport-agnostic — the CLI hands it an ssh
// process' stdio, a test hands it pipes — so the protocol stays
// testable without a server.
type Bridge struct {
	// Frames is the session stream (control or observe mode's stdout).
	Frames io.Reader
	// Out receives the rendered bytes: the pane's terminal.
	Out io.Writer
	// Keys is the local keyboard. Ignored when Ctrl is nil.
	Keys io.Reader
	// Ctrl drives a control session; nil makes this a read-only
	// observer, which still drains Keys so nothing echoes locally.
	Ctrl *Controller
	// OnFrame sees each frame before it is written — the CLI uses it to
	// learn the server's viewport and to log the close reason.
	OnFrame func(Frame)
}

// Run streams frames into Out and keys into the controller until the
// server closes the session or ctx is cancelled. It returns nil for a
// clean close: herdr ending a session is not a failure.
func (b *Bridge) Run(ctx context.Context) error {
	if b.Out == nil {
		return errors.New("herdr: bridge has no terminal to render into")
	}
	var keys sync.WaitGroup
	if b.Keys != nil {
		keys.Add(1)
		go func() {
			defer keys.Done()
			b.pumpKeys()
		}()
	}
	err := ReadFrames(b.Frames, func(f Frame) error {
		if b.OnFrame != nil {
			b.OnFrame(f)
		}
		if f.Type != FrameTerminal {
			return nil
		}
		if _, werr := b.Out.Write(f.Data); werr != nil {
			return werr
		}
		return nil
	})
	if b.Ctrl != nil {
		_ = b.Ctrl.Release()
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("herdr: session stream ended without closing")
	}
	return err
}

// pumpKeys forwards local input to the server, one write at a time so a
// fast typist cannot interleave half a key sequence across commands.
func (b *Bridge) pumpKeys() {
	buf := make([]byte, 4096)
	for {
		n, err := b.Keys.Read(buf)
		if n > 0 && b.Ctrl != nil {
			_ = b.Ctrl.Input(buf[:n])
		}
		if err != nil {
			return
		}
	}
}
