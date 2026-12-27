//go:build windows

package lsp

import (
	"os/exec"
	"syscall"
)

func hideWindow(cmd *exec.Cmd) {
	applyHideWindow(cmd)
}

func applyHideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}
