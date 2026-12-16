//go:build windows

package cli

import (
	"os"
	"syscall"
)

const attachParentProcess = ^uint32(0) // (DWORD)-1

var (
	modKernel32       = syscall.NewLazyDLL("kernel32.dll")
	procAttachConsole = modKernel32.NewProc("AttachConsole")
	procGetStdHandle  = modKernel32.NewProc("GetStdHandle")
)

// AttachConsoleIfCLI attaches a GUI-subsystem Windows executable to its
// parent console when invoked with CLI subcommands so stdout/stderr appear in
// the caller terminal (no-op when handles are already redirected).
func AttachConsoleIfCLI() {
	const stdOutHandle = ^uintptr(11) + 1 // STD_OUTPUT_HANDLE = -11
	hOut, _, _ := procGetStdHandle.Call(stdOutHandle)
	if hOut != 0 && syscall.Handle(hOut) != syscall.InvalidHandle {
		if _, err := syscall.GetFileType(syscall.Handle(hOut)); err == nil {
			return // already has an attached or redirected stdout
		}
	}
	r, _, _ := procAttachConsole.Call(uintptr(attachParentProcess))
	if r == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout = f
		os.Stderr = f
	}
	if f, err := os.OpenFile("CONIN$", os.O_RDONLY, 0); err == nil {
		os.Stdin = f
	}
}
