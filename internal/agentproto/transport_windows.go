//go:build windows

package agentproto

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

const createNoWindow = 0x08000000

func hideWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}

func killProcessTree(proc *os.Process) {
	if proc == nil || proc.Pid <= 0 {
		return
	}
	k := exec.Command("taskkill", "/PID", strconv.Itoa(proc.Pid), "/T", "/F")
	hideWindow(k)
	if err := k.Run(); err != nil {
		_ = proc.Kill()
	}
}
