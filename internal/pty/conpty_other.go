//go:build !windows

package pty

// EnsureConPTYLayout is a no-op off Windows.
func EnsureConPTYLayout(string) error { return nil }
