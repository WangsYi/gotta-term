//go:build !windows

package voice

import "os/exec"

func hideConsoleWindow(*exec.Cmd) {}

func ProbeRC003() RemoteStatus {
	return RemoteStatus{Detail: "RC003 Bluetooth probing is currently supported on Windows"}
}
