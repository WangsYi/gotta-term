//go:build !windows

package voice

import (
	"fmt"
	"os/exec"
)

func hideConsoleWindow(*exec.Cmd) {}

func ProbeRC003() RemoteStatus {
	return RemoteStatus{Detail: "RC003 Bluetooth probing is currently supported on Windows"}
}

type RC003Listener struct{}

func (l *RC003Listener) Path() string     { return "" }
func (l *RC003Listener) StopRecording()   {}
func (l *RC003Listener) CancelRecording() {}
func (l *RC003Listener) Close() error     { return nil }

func OpenRC003ATVV(string, ATVVCallbacks) (*RC003Listener, error) {
	return nil, fmt.Errorf("RC003 BLE ATVV is currently supported on Windows")
}
