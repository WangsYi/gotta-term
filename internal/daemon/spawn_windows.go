//go:build windows

package daemon

import (
	"os/exec"
	"syscall"
)

const (
	createNewProcessGroup  = 0x00000200
	detachedProcess        = 0x00000008
	createNoWindow         = 0x08000000
	createBreakawayFromJob = 0x01000000
)

func spawnDetachedProcess(bin string, args []string) error {
	cmd := exec.Command(bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: detachedProcess | createNewProcessGroup | createNoWindow | createBreakawayFromJob,
	}
	if err := cmd.Start(); err != nil {
		// Parent Job Objects sometimes disallow CREATE_BREAKAWAY_FROM_JOB.
		retry := exec.Command(bin, args...)
		retry.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: detachedProcess | createNewProcessGroup | createNoWindow,
		}
		return retry.Start()
	}
	return nil
}
