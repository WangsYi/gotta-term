//go:build !windows

package swarm

import "os/exec"

func hideCmdWindow(*exec.Cmd) {}
