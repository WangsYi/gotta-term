//go:build windows

package hc

import (
	"os/exec"
	"syscall"
)

// hideWindow keeps a child off the screen.
//
// A GUI app that starts a console program — `hc connect` here — gets a
// console window for it on Windows 11, because the default terminal host
// opens one. A client that holds a connection per window would then
// spray terminal windows across the desktop. CREATE_NO_WINDOW gives the
// child a console with no window at all, which is what a background
// helper wants; HideWindow covers hosts that ignore the flag's window.
func hideWindow(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
