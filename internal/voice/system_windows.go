//go:build windows

package voice

import "syscall"

var (
	user32DLL      = syscall.NewLazyDLL("user32.dll")
	procKeybdEvent = user32DLL.NewProc("keybd_event")
)

const (
	vkLWin          = 0x5B
	vkH             = 0x48
	keyeventfKeyUp  = 0x0002
)

// TriggerSystemDictation launches Windows 10/11 built-in Voice Typing (Win+H)
// into the currently focused input box (zero API key, uses Windows default mic).
func TriggerSystemDictation() error {
	_, _, _ = procKeybdEvent.Call(vkLWin, 0, 0, 0)
	_, _, _ = procKeybdEvent.Call(vkH, 0, 0, 0)
	_, _, _ = procKeybdEvent.Call(vkH, 0, keyeventfKeyUp, 0)
	_, _, _ = procKeybdEvent.Call(vkLWin, 0, keyeventfKeyUp, 0)
	return nil
}
