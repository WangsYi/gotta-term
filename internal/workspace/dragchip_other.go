//go:build !windows

package workspace

// The drag chip is a Windows-only popup: elsewhere a tab drag shows the
// preview inside the window it started in.
func dragChipFollow(title string, sx, sy int32) {}

func dragChipHide() {}
