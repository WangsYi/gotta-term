//go:build !windows

package session

// systemBeep is a no-op off Windows.
func systemBeep() {}
