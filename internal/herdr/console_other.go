//go:build !windows

package herdr

// makeRaw is a no-op off Windows: those builds run the pane through a
// real PTY, which is already raw.
func makeRaw() func() { return func() {} }

// consoleSize reports nothing so the caller keeps its initial size.
func consoleSize() (cols, rows int, ok bool) { return 0, 0, false }
