//go:build windows

package sshconn

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/crypto/ssh/agent"
)

func hideCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}

const defaultWindowsAgentPipe = `\\.\pipe\openssh-ssh-agent`

// dialSSHAgent connects to Windows' native OpenSSH authentication agent
// named pipe (\\.\pipe\openssh-ssh-agent, or SSH_AUTH_SOCK if it names a
// Windows named pipe). Pure Go, zero cgo.
func dialSSHAgent() (agent.ExtendedAgent, io.Closer, error) {
	pipePath := defaultWindowsAgentPipe
	if env := strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK")); strings.HasPrefix(env, `\\.\pipe\`) {
		pipePath = env
	}
	p16, err := syscall.UTF16PtrFromString(pipePath)
	if err != nil {
		return nil, nil, err
	}
	h, err := syscall.CreateFile(
		p16,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		0,
		nil,
		syscall.OPEN_EXISTING,
		0,
		0,
	)
	if err != nil {
		return nil, nil, err
	}
	// Ensure byte-stream read mode on the pipe (harmless if already set).
	var mode uint32 = 0 // PIPE_READMODE_BYTE
	_, _, _ = procSetNamedPipeHandleState.Call(uintptr(h), uintptr(unsafe.Pointer(&mode)), 0, 0)
	f := os.NewFile(uintptr(h), pipePath)
	return agent.NewClient(f), f, nil
}

var (
	kernel32DLL                 = syscall.NewLazyDLL("kernel32.dll")
	procSetNamedPipeHandleState = kernel32DLL.NewProc("SetNamedPipeHandleState")
)
