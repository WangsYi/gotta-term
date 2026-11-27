//go:build darwin || freebsd || netbsd || openbsd

package hc

import "syscall"

const (
	ioctlReadTermios  = syscall.TIOCGETA
	ioctlWriteTermios = syscall.TIOCSETA
)
