//go:build !windows

package herdr

import "os/exec"

// hideWindow is a no-op where a child has no window to hide.
func hideWindow(*exec.Cmd) {}
