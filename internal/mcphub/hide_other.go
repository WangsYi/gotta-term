//go:build !windows

package mcphub

import "os/exec"

func hideCmdWindow(cmd *exec.Cmd) {}
