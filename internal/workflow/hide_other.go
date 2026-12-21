//go:build !windows

package workflow

import "os/exec"

func hideCmdWindow(cmd *exec.Cmd) {}
