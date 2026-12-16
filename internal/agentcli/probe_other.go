//go:build !windows

package agentcli

import "os/exec"

func hideWindow(cmd *exec.Cmd) {}
