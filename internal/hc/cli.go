package hc

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// BridgeArgs is the flag set of `gotta --hc-bridge`: the process a herdr
// client pane runs, carrying one core terminal's bytes to this pane and
// this pane's keyboard back to the program.
type BridgeArgs struct {
	Terminal string // hc address: t7, or box/t7
	Bin      string // local hc ("" = DefaultBin)
	Machine  string // run the core on another machine
	Session  string // named hc session
	History  int    // scrollback lines to paint first
	Observe  bool   // read-only viewer
	Cols     int
	Rows     int
}

// ParseBridgeArgs reads the pane's argv.
func ParseBridgeArgs(argv []string) (BridgeArgs, error) {
	var a BridgeArgs
	fs := flag.NewFlagSet("hc-bridge", flag.ContinueOnError)
	fs.StringVar(&a.Terminal, "terminal", "", "hc terminal address")
	fs.StringVar(&a.Bin, "bin", "", "local hc binary")
	fs.StringVar(&a.Machine, "machine", "", "machine to reach the core on")
	fs.StringVar(&a.Session, "session", "", "hc session name")
	fs.IntVar(&a.History, "history", 200, "scrollback lines to paint first")
	fs.BoolVar(&a.Observe, "observe", false, "watch only")
	fs.IntVar(&a.Cols, "cols", 0, "initial columns")
	fs.IntVar(&a.Rows, "rows", 0, "initial rows")
	if err := fs.Parse(argv); err != nil {
		return a, err
	}
	if a.Terminal == "" {
		return a, errors.New("hc-bridge: --terminal is required")
	}
	return a, nil
}

// RunBridgeCLI is the whole life of a herdr client pane: connect, take
// the keyboard raw, pump the stream, restore the console.
func RunBridgeCLI(argv []string) int {
	a, err := ParseBridgeArgs(argv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	cols, rows := a.Cols, a.Rows
	if c, r, ok := consoleSize(); ok {
		cols, rows = c, r // the pane's real size beats a stored one
	}
	if cols <= 0 || rows <= 0 {
		cols, rows = 120, 32
	}
	if err := runBridge(a, cols, rows); err != nil {
		fmt.Fprintf(os.Stderr, "\r\nhc: %v\r\n", err)
		return 1
	}
	return 0
}

// runBridge connects the pane to one core terminal until the program
// ends, the connection drops, or the pane goes away.
func runBridge(a BridgeArgs, cols, rows int) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c, err := Connect(ctx, Options{Bin: a.Bin, Machine: a.Machine, Session: a.Session})
	if err != nil {
		return err
	}
	defer c.Close()

	// Every frame is the program's own output: write it straight out,
	// one writer at a time, since the reader is a single goroutine.
	var outMu sync.Mutex
	out := func(b []byte) {
		outMu.Lock()
		defer outMu.Unlock()
		_, _ = os.Stdout.Write(b)
	}
	stream, _, err := c.Attach(ctx, a.Terminal, cols, rows, a.History, a.Observe, out)
	if err != nil {
		return err
	}
	closed := make(chan struct{})
	var closeOnce sync.Once
	stream.SetCloseHook(func(reason string) {
		if reason != "" && reason != "{}" {
			fmt.Fprintf(os.Stderr, "\r\nhc: %s\r\n", ReasonText(reason))
		}
		closeOnce.Do(func() { close(closed) })
	})

	restore := makeRaw()
	defer restore()

	// Keys out: raw bytes, exactly as typed.
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := os.Stdin.Read(buf)
			if n > 0 && !a.Observe {
				if _, werr := stream.Write(buf[:n]); werr != nil {
					return
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	// Size in: the pane is the viewer that owns the grid while it is
	// the one being typed into.
	stopSize := make(chan struct{})
	go watchSize(ctx, stream, cols, rows, stopSize)
	defer close(stopSize)
	_ = stream.Focus(true)
	defer stream.Focus(false)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)

	select {
	case <-closed:
		return nil
	case <-sig:
		return nil
	case <-ctx.Done():
		return nil
	}
}

// ReasonText turns a CLOSE payload into a sentence for the pane.
func ReasonText(payload string) string {
	var r struct {
		Reason   string `json:"reason"`
		ExitCode *int   `json:"exit_code"`
		Signal   *int   `json:"signal"`
	}
	if err := json.Unmarshal([]byte(payload), &r); err != nil || r.Reason == "" {
		return payload
	}
	switch {
	case r.ExitCode != nil:
		return fmt.Sprintf("program ended (%s, exit %d)", r.Reason, *r.ExitCode)
	case r.Signal != nil:
		return fmt.Sprintf("program ended (%s, signal %d)", r.Reason, *r.Signal)
	}
	return "program ended (" + r.Reason + ")"
}

// watchSize keeps the core's grid equal to the pane's.
func watchSize(ctx context.Context, s *Stream, cols, rows int, stop <-chan struct{}) {
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-t.C:
			c, r, ok := consoleSize()
			if !ok || (c == cols && r == rows) {
				continue
			}
			cols, rows = c, r
			_ = s.Resize(cols, rows)
		}
	}
}
