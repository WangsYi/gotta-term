//go:build windows

package herdr

import (
	"syscall"
	"unsafe"
)

var (
	kernel32   = syscall.NewLazyDLL("kernel32.dll")
	procStd    = kernel32.NewProc("GetStdHandle")
	procGetMod = kernel32.NewProc("GetConsoleMode")
	procSetMod = kernel32.NewProc("SetConsoleMode")
	procInfo   = kernel32.NewProc("GetConsoleScreenBufferInfo")
)

const (
	stdOutHandle = ^uintptr(10) // -11
	stdInHandle  = ^uintptr(9)  // -10

	enableProcessedInput = 0x0001
	enableLineInput      = 0x0002
	enableEchoInput      = 0x0004
	enableVTInput        = 0x0200
)

type coord struct{ X, Y int16 }

type smallRect struct{ Left, Top, Right, Bottom int16 }

type consoleInfo struct {
	size   coord
	cursor coord
	attr   uint16
	window smallRect
	maxWin coord
}

func handle(kind uintptr) uintptr {
	h, _, _ := procStd.Call(kind)
	return h
}

// makeRaw puts the pane's console into raw input: no line buffering, no
// echo, no Ctrl+C interception — the keys go to the remote terminal
// exactly as typed, which is what a terminal client owes its server.
// The returned func restores the previous mode.
func makeRaw() func() {
	in := handle(stdInHandle)
	if in == 0 || in == ^uintptr(0) {
		return func() {}
	}
	var mode uint32
	if r, _, _ := procGetMod.Call(in, uintptr(unsafe.Pointer(&mode))); r == 0 {
		return func() {}
	}
	old := mode
	mode &^= enableProcessedInput | enableLineInput | enableEchoInput
	mode |= enableVTInput
	if r, _, _ := procSetMod.Call(in, uintptr(mode)); r == 0 {
		return func() {}
	}
	return func() { procSetMod.Call(in, uintptr(old)) }
}

// consoleSize is the pane's viewport in cells.
func consoleSize() (cols, rows int, ok bool) {
	out := handle(stdOutHandle)
	if out == 0 || out == ^uintptr(0) {
		return 0, 0, false
	}
	var ci consoleInfo
	if r, _, _ := procInfo.Call(out, uintptr(unsafe.Pointer(&ci))); r == 0 {
		return 0, 0, false
	}
	cols = int(ci.window.Right-ci.window.Left) + 1
	rows = int(ci.window.Bottom-ci.window.Top) + 1
	if cols <= 0 || rows <= 0 {
		return 0, 0, false
	}
	return cols, rows, true
}
