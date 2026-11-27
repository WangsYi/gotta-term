//go:build !windows

package workspace

import "gotta/internal/termview"

// Nested-ssh detection is Windows-only: unix builds keep the mark
// unset and the explorer stays local.
func watchInlineSSH(p *termview.Pane) {}

// procsUnder is the toolhelp probe's shape on builds without toolhelp:
// no process tree, so no pane ever reports a running command.
func procsUnder(pid int) map[string]bool { return nil }

func procsUnderFrom(pid int, self bool) map[string]bool { return nil }

func snapshotProcs() (map[int]int, map[int]string) { return nil, nil }

func agentUnderTree(int, map[int]int, map[int]string) string { return "" }
