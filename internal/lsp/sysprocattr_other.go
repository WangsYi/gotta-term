//go:build !windows

package lsp

import "os/exec"

func hideWindow(cmd *exec.Cmd)      {}
func applyHideWindow(cmd *exec.Cmd) {}
