//go:build !windows

package daemon

import (
	"os/exec"
	"syscall"
)

func spawnDetachedProcess(bin string, args []string) error {
	cmd := exec.Command(bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
