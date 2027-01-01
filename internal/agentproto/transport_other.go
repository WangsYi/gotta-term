//go:build !windows

package agentproto

import (
	"os"
	"os/exec"
)

func hideWindow(*exec.Cmd) {}

func killProcessTree(proc *os.Process) {
	if proc != nil {
		_ = proc.Kill()
	}
}

func detectGitBashPath() string { return "" }
