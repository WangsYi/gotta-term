package workspace

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/vfs"
)

// muxChild is one selectable row under a pane in the outline: a tmux
// window/pane or zellij tab — whatever multiplexer the pane's terminal
// is attached to offers.
type muxChild struct {
	Kind       string // "tab", "pane", "agent", "window", "session"
	ID         string // the focus command's target; "" for info-only rows
	WsID       string
	TabID      string // a pane's owning tab, for "focus its tab" jumps
	Label      string
	Agent      string // canonical agent name reported by the mux ("codex", "claude", ...)
	State      string // "", or idle/working/blocked/done
	Msg        string // current status/title reported by the mux for this agent
	TerminalID string // herdr terminal_id, when reported by snapshot
	Focused    bool   // the mux server's focused row
	Depth      int    // indent level under the pane row
	Rect       [4]int // herdr pane's x,y,w,h from the layout snapshot
	PaneID     string // the pane a herdr row lives in (agent rows differ
	// from ID, which is the agent's name for `agent focus`)
}

// muxState is what the last probe found under a pane.
type muxState struct {
	Kind     string // "herdr", "tmux", "zellij"
	Children []muxChild
	Loading  bool
	Fetched  time.Time
	Rects    map[string][4]int // herdr pane_id → layout rect
}

func muxSSH(s *session.Session) (host string, args []string, ok bool) {
	if s.SSHHost != "" {
		return s.SSHHost, s.SSHArgs, true
	}
	if ih := s.InlineSSH(); ih != nil {
		return ih.Host, ih.Args, true
	}
	return "", nil, false
}

// muxExec runs a command in the pane's context: on the SSH host, inside
// the WSL distro, or locally. Never on the UI thread.
func muxExec(tp *termview.Pane, argv []string) (string, error) {
	s := tp.Sess
	if s.SSHFS != nil && s.SSHFS.Backend != nil {
		if s.SSHHost != "" || (s.InlineSSH() != nil && s.InlineSSH().Host == s.SSHFS.Host) {
			if !s.SSHFS.Backend.Alive() {
				return "", errors.New("ssh not connected")
			}
			out, err := s.SSHFS.Exec(shJoin(argv), 15*time.Second)
			return string(out), err
		}
	}
	if host, args, ssh := muxSSH(s); ssh {
		if host == "" {
			return "", errors.New("ssh host unknown")
		}
		f := &vfs.SSHFS{Host: host, Bin: sshPath(), Args: args}
		out, err := f.Exec(shJoin(argv), 15*time.Second)
		return string(out), err
	}
	if strings.HasPrefix(s.ShellID(), "wsl:") {
		args := []string{"-d", s.ShellID()[4:], "--exec", "sh", "-c", shJoin(argv)}
		return hideRun("wsl.exe", args, 15*time.Second)
	}
	return hideRun(argv[0], argv[1:], 15*time.Second)
}

// hideRun executes a local command without flashing a console window.
func hideRun(name string, args []string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.Output()
	return string(out), err
}

// shJoin shell-quotes argv into one remote command line.
func shJoin(argv []string) string {
	var b strings.Builder
	for i, a := range argv {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString("'" + strings.ReplaceAll(a, "'", `'\''`) + "'")
	}
	return b.String()
}

// muxFetch probes the pane's context for a multiplexer (tmux, zellij).
// prefer, the previous poll's kind, is tried first so a hit costs one exec
// on refreshes. The presence map reports which mux clients still exist so a
// transient fetch failure can keep the last state instead of dropping the sub-tree.
func muxFetch(tp *termview.Pane, prefer string) (*muxState, map[string]bool) {
	var st *muxState
	fetchers := map[string]func(*termview.Pane) *muxState{
		"tmux":   muxFetchTmux,
		"zellij": muxFetchZellij,
	}
	order := []string{"tmux", "zellij"}
	if prefer != "" {
		order = append([]string{prefer}, slices.DeleteFunc(slices.Clone(order), func(s string) bool { return s == prefer })...)
	}
	vv := settings.Current().Values()
	enabled := map[string]bool{"tmux": vv.MuxTmux, "zellij": vv.MuxZellij}
	present := muxProcsPresent(tp)
	for _, kind := range order {
		if !enabled[kind] || !present[kind] {
			continue
		}
		if st = fetchers[kind](tp); st != nil {
			return st, present
		}
	}
	return nil, present
}

// muxProcsPresent reports which multiplexers have an attached client on
// the pane's side — locally, one descendant scan answers exactly what
// the pane runs. Remotely, a mux server merely existing on the host is
// not enough: a client must sit in an interactive ssh session (tty
// bound, sshd@pts ancestor) — panes on the same host that aren't inside
// a mux then stay clean.
func muxProcsPresent(tp *termview.Pane) map[string]bool {
	out := map[string]bool{}
	s := tp.Sess
	host, _, ssh := muxSSH(s)
	if !ssh && !strings.HasPrefix(s.ShellID(), "wsl:") {
		for name := range descendantNames(s.Pid()) {
			for _, kind := range []string{"tmux", "zellij"} {
				if strings.EqualFold(name, kind+".exe") {
					out[kind] = true
				}
			}
		}
		return out
	}
	if ssh && host == "" {
		return out
	}
	res, err := muxExec(tp, []string{"sh", "-c", "ps eww -eo pid,ppid,tty,comm,args"})
	if err != nil {
		return out
	}
	for kind := range remoteMuxClients(res, s.Nonce(), ssh) {
		out[kind] = true
	}
	return out
}

// remoteMuxClients parses `ps eww -eo pid,ppid,tty,comm,args` into the
// set of multiplexers running inside the pane's own shell: a client
// whose environment carries the session nonce (GOTTA_NONCE via WSLENV
// in wsl, GOTTA_SID from the OSC 7 bootstrap over ssh) is provably a
// descendant of that shell — nothing else on the host matches. When no
// process carries the marker (a remote that never got the bootstrap),
// the ssh fallback keeps the previous signal — a tty-bearing client
// under an interactive sshd@pts; for wsl it settles for any tty client.
func remoteMuxClients(ps, nonce string, ssh bool) map[string]bool {
	type proc struct {
		ppid int
		tty  string
		comm string
		args string
		env  bool // env tail carries the pane's nonce
	}
	procs := map[int]proc{}
	sshds := map[int]bool{}
	for _, line := range strings.Split(ps, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		var p proc
		var pid int
		fmt.Sscanf(f[0], "%d", &pid)
		fmt.Sscanf(f[1], "%d", &p.ppid)
		p.tty, p.comm = f[2], f[3]
		p.args = strings.Join(f[4:], " ")
		p.env = nonce != "" && strings.Contains(line, nonce)
		procs[pid] = p
		if p.comm == "sshd" && strings.Contains(p.args, "@pts/") {
			sshds[pid] = true
		}
	}
	out := map[string]bool{}
	for pid, p := range procs {
		kind := ""
		switch p.comm {
		case "tmux", "zellij":
			kind = p.comm
		}
		if kind == "" {
			continue
		}
		if nonce != "" {
			// The pane's shell was marker-injected: only env-marked
			// clients are provably its descendants — a host without
			// the marker means the pane's shell is not involved.
			if p.env {
				out[kind] = true
			}
			continue
		}
		if p.tty == "?" || p.tty == "" {
			continue // daemons and detached servers have no tty
		}
		if !ssh {
			out[kind] = true
			continue
		}
		for q, hops := pid, 0; q != 0 && hops < 32; hops++ {
			if _, ok := sshds[q]; ok {
				out[kind] = true
				break
			}
			up, ok := procs[q]
			if !ok {
				break
			}
			q = up.ppid
		}
	}
	return out
}

func muxFetchTmux(tp *termview.Pane) *muxState {
	const fmt_ = "#{session_name}\x1f#{session_attached}\x1f#{window_index}\x1f#{window_name}\x1f#{window_active}\x1f#{pane_index}\x1f#{pane_id}\x1f#{pane_active}\x1f#{pane_current_command}\x1f#{pane_current_path}"
	out, err := muxExec(tp, []string{"tmux", "list-panes", "-a", "-F", fmt_})
	if err != nil {
		return nil
	}
	if ch := parseTmuxPanes(out); len(ch) > 0 {
		return &muxState{Kind: "tmux", Children: ch}
	}
	return nil
}

// muxFetchZellij enumerates zellij sessions and, when the pane's own
// client context is queryable, its tabs. `zellij list-sessions` colors
// names and appends "[Created ...]" — ANSI goes first.
func muxFetchZellij(tp *termview.Pane) *muxState {
	out, err := muxExec(tp, []string{"zellij", "list-sessions", "-s"})
	if err != nil || strings.TrimSpace(out) == "" {
		out, err = muxExec(tp, []string{"zellij", "list-sessions"})
	}
	if err != nil || strings.TrimSpace(out) == "" {
		return nil
	}
	st := &muxState{Kind: "zellij"}
	for _, line := range strings.Split(stripANSI(out), "\n") {
		name := strings.Fields(line)
		if len(name) == 0 {
			continue
		}
		st.Children = append(st.Children, muxChild{Kind: "session", Label: name[0], Depth: 1})
	}
	if tabs, err := muxExec(tp, []string{"zellij", "action", "query-tab-names"}); err == nil {
		for i, name := range strings.Split(strings.TrimSpace(stripANSI(tabs)), "\n") {
			if name == "" {
				continue
			}
			st.Children = append(st.Children, muxChild{Kind: "tab", ID: name, Label: name, Depth: 2, Focused: i == 0})
		}
	}
	if len(st.Children) == 0 {
		return nil
	}
	return st
}

// stripANSI drops terminal escape sequences from mux CLI output.
func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			for i < len(s) && s[i] != 'm' && s[i] != '\\' {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// descendantNames is the mux probe's share of the Toolhelp32 snapshot:
// image names of every process under pid.
func descendantNames(pid int) map[string]bool { return procsUnder(pid) }

// --- tmux ---

// parseTmuxPanes maps `tmux list-panes -a` rows (unit-separated fields)
// into session → window → pane children.
func parseTmuxPanes(out string) []muxChild {
	seenWin := map[string]bool{}
	var ch []muxChild
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, "\x1f")
		if len(f) < 10 {
			continue
		}
		sess, widx, wact := f[0], f[2], f[4]
		wname := stripANSI(f[3])
		pidx, pid, pact, pcmd, ppath := f[5], f[6], f[7], stripANSI(f[8]), f[9]
		wkey := sess + ":" + widx
		if !seenWin[wkey] {
			seenWin[wkey] = true
			label := sess + ":" + widx + " " + wname
			ch = append(ch, muxChild{Kind: "window", ID: wkey, Label: label, Focused: wact == "1", Depth: 1})
		}
		label := pidx + " " + pcmd
		if base := baseOf(ppath); base != "" && base != pcmd {
			label += " · " + base
		}
		ch = append(ch, muxChild{Kind: "pane", ID: pid, TabID: wkey, Label: label, Focused: pact == "1", Depth: 2})
	}
	return ch
}

func baseOf(p string) string {
	p = strings.TrimRight(p, "/\\")
	if i := strings.LastIndexAny(p, "/\\"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// --- jump ---

// muxJumpCmds is the focus chain for a child row, run in order in the
// pane's own context.
func muxJumpCmds(kind string, ch muxChild) [][]string {
	switch kind {
	case "tmux":
		if ch.Kind == "window" {
			return [][]string{{"tmux", "select-window", "-t", ch.ID}}
		}
		return [][]string{{"tmux", "select-window", "-t", ch.TabID, ";", "select-pane", "-t", ch.ID}}
	case "zellij":
		if ch.Kind == "tab" {
			return [][]string{{"zellij", "action", "go-to-tab-name", ch.ID}}
		}
	}
	return nil
}
