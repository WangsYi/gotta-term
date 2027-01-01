//go:build !windows

package daemon

import (
	"os/exec"
	"syscall"
)

// SpawnDetached launches a background daemon process detached in its own session.
func SpawnDetached(bin string, args []string) error {
	return spawnDetachedProcess(bin, args)
}

func resetConsoleCtrlHandler() {}

func spawnDetachedProcess(bin string, args []string) error {
	cmd := exec.Command(bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
