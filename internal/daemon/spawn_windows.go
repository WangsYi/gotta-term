//go:build windows

package daemon

import (
	"os/exec"
	"syscall"
)

const (
	createNoWindow         = 0x08000000
	createBreakawayFromJob = 0x01000000
)

var procSetConsoleCtrlHandler = syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler")

// SpawnDetached launches a background daemon process without flashing a
// console window and without disabling Ctrl+C inheritance for its ConPTY children.
func SpawnDetached(bin string, args []string) error {
	return spawnDetachedProcess(bin, args)
}

// resetConsoleCtrlHandler clears any inherited IGNORE_CTRL_C attribute
// (e.g. if an outer launcher used CREATE_NEW_PROCESS_GROUP) so child shells
// spawned under ConPTY receive CTRL_C_EVENT normally.
func resetConsoleCtrlHandler() {
	_, _, _ = procSetConsoleCtrlHandler.Call(0, 0)
}

func spawnDetachedProcess(bin string, args []string) error {
	// Do NOT pass CREATE_NEW_PROCESS_GROUP: it implicitly calls
	// SetConsoleCtrlHandler(NULL, TRUE), which child PowerShell/console
	// processes inherit and silently drop Ctrl+C events.
	// Do NOT combine DETACHED_PROCESS with CREATE_NO_WINDOW: the flags are
	// mutually exclusive on Windows and can trigger Windows 11 Default Terminal
	// delegation flashes on console-subsystem binaries.
	cmd := exec.Command(bin, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow | createBreakawayFromJob,
	}
	if err := cmd.Start(); err != nil {
		// Parent Job Objects sometimes disallow CREATE_BREAKAWAY_FROM_JOB.
		retry := exec.Command(bin, args...)
		retry.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: createNoWindow,
		}
		return retry.Start()
	}
	return nil
}
