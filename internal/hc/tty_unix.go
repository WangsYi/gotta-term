//go:build !windows

package hc

import (
	"syscall"
	"unsafe"
)

// ioctl runs one terminal ioctl on fd.
func ioctl(fd int, req uintptr, arg uintptr) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, arg); errno != 0 {
		return errno
	}
	return nil
}

// getState reads the terminal's current settings (a termios).
func getState(fd int) (*syscall.Termios, error) {
	var t syscall.Termios
	if err := ioctl(fd, ioctlReadTermios, uintptr(unsafe.Pointer(&t))); err != nil {
		return nil, err
	}
	return &t, nil
}

// setState puts back what getState read.
func setState(fd int, t *syscall.Termios) error {
	return ioctl(fd, ioctlWriteTermios, uintptr(unsafe.Pointer(t)))
}

// setRaw turns off echo, canonical input and signal generation, keeping
// the output settings as they are.
func setRaw(fd int, t *syscall.Termios) error {
	raw := *t
	raw.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP |
		syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0
	return setState(fd, &raw)
}

// winSize asks for the window's columns and rows.
func winSize(fd int) (cols, rows int, err error) {
	var ws struct{ Row, Col, Xpixel, Ypixel uint16 }
	if err := ioctl(fd, syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&ws))); err != nil {
		return 0, 0, err
	}
	return int(ws.Col), int(ws.Row), nil
}
