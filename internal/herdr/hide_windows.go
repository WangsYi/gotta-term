//go:build windows

package herdr

import (
	"os/exec"
	"syscall"
)

// hideWindow keeps an ssh child off the screen: the same console-window
// rule that makes `hc connect` pop a terminal applies to every helper a
// client runs in the background.
func hideWindow(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
