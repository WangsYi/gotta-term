//go:build !windows

package hc

import (
	"os"
	"os/signal"
	"syscall"
)

// makeRaw stops the local terminal from echoing and line-buffering, and
// restores it when the pane closes.
func makeRaw() func() {
	fd := int(os.Stdin.Fd())
	old, err := getState(fd)
	if err != nil {
		return func() {}
	}
	if err := setRaw(fd, old); err != nil {
		return func() {}
	}
	signal.Ignore(syscall.SIGWINCH)
	return func() { _ = setState(fd, old) }
}

// consoleSize asks the OS for the terminal's window size.
func consoleSize() (cols, rows int, ok bool) {
	w, h, err := winSize(int(os.Stdout.Fd()))
	if err != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return w, h, true
}
