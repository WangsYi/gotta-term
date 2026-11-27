//go:build windows

package session

import "syscall"

var messageBeep = syscall.NewLazyDLL("user32.dll").NewProc("MessageBeep")

// systemBeep is the Windows default-beep; it is async and silent when the
// system volume is muted.
func systemBeep() {
	_, _, _ = messageBeep.Call(0)
}
