//go:build !windows

package workspace

// DropWindowPos has no display to measure here: a torn-out window is
// placed where the platform puts it.
func DropWindowPos(px, py int32, w, h int) (int, int) { return 0, 0 }
