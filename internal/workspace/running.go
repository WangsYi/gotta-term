package workspace

import (
	"strings"
	"sync"
	"time"

	"gotta/internal/termview"
)

// A plain-terminal pane has no blocks, so the block count can't say
// whether a command is running. Its shell's child processes can: a
// shell sitting at a prompt owns nothing but the console host, while a
// running command (or an ssh session, a build, a ping) is a child.

// consolePlumbing names what a shell owns while it is idle.
func consolePlumbing(name string) bool {
	switch strings.ToLower(name) {
	case "conhost.exe", "openconsole.exe", "conpty.exe", "conptysrv.exe",
		"wslhost.exe", "wslrelay.exe", "wslservice.exe", "wsl.exe":
		return true
	}
	return false
}

// commandRunning reports whether a bare pane's shell holds a live foreground
// command — combining alt-screen, OSC 7501, OSC 133 prompt markers (reliable
// across WSL bash/zsh), and child-process inspection for local shells.
func commandRunning(tp *termview.Pane) bool {
	if tp == nil || !tp.Sess.Bare() || tp.Sess.Exited() {
		return false
	}
	if tp.Sess.Alt() {
		return true
	}
	ps := tp.Sess.ProgramStatus()
	if ps.State == "working" || ps.State == "blocked" {
		return true
	}
	if hasMarks, inCmd := tp.Sess.CommandState(); hasMarks {
		return inCmd
	}
	if strings.HasPrefix(strings.ToLower(tp.Sess.ShellID()), "wsl:") {
		return false
	}
	return liveChild(tp.Sess.Pid())
}

// liveChild answers "does pid hold a child?", cached: the outline asks
// once a frame and a toolhelp snapshot is far too costly for that.
func liveChild(pid int) bool {
	if pid <= 0 {
		return false
	}
	now := time.Now()
	probeMu.Lock()
	e, ok := probed[pid]
	probeMu.Unlock()
	if ok && now.Sub(e.at) < probeTTL {
		return e.v
	}
	v := false
	for name := range procsUnderFrom(pid, false) {
		if !consolePlumbing(name) {
			v = true
			break
		}
	}
	probeMu.Lock()
	probed[pid] = probeEntry{at: now, v: v}
	probeMu.Unlock()
	return v
}

const probeTTL = 700 * time.Millisecond

type probeEntry struct {
	at time.Time
	v  bool
}

var (
	probeMu sync.Mutex
	probed  = map[int]probeEntry{}
)
