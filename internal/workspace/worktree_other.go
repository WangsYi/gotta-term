//go:build !windows

package workspace

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}
