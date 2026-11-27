package workspace

import (
	"context"
	"encoding/json"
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

// muxChild is one selectable row under a pane in the outline: a herdr
// workspace/tab/pane, an agent inside one, or a tmux window/pane —
// whatever the multiplexer the pane's terminal is attached to offers.
type muxChild struct {
	Kind       string // "workspace", "tab", "pane", "agent", "window", "session"
	ID         string // the focus command's target; "" for info-only rows
	WsID       string // the herdr workspace a tab/pane/agent belongs to
	TabID      string // a pane's owning tab, for "focus its tab" jumps
	Label      string
	Agent      string // canonical agent name reported by the mux ("codex", "claude", ...)
	State      string // "", or herdr's idle/working/blocked/done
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

// muxFetch probes the pane's context for a multiplexer — herdr first
// (its api snapshot answers the whole tree including agent states in
// one call), then tmux, then zellij — and the agent binaries running
// under it. prefer, the previous poll's kind, is tried first so a hit
// costs one exec on refreshes. The presence map reports which mux
// clients still exist so a transient fetch failure can keep the last
// state instead of dropping the sub-tree.
func muxFetch(tp *termview.Pane, prefer string) (*muxState, map[string]bool) {
	var st *muxState
	fetchers := map[string]func(*termview.Pane) *muxState{
		"herdr":  muxFetchHerdr,
		"tmux":   muxFetchTmux,
		"zellij": muxFetchZellij,
	}
	order := []string{"herdr", "tmux", "zellij"}
	if prefer != "" {
		order = append([]string{prefer}, slices.DeleteFunc(slices.Clone(order), func(s string) bool { return s == prefer })...)
	}
	vv := settings.Current().Values()
	enabled := map[string]bool{"herdr": vv.MuxHerdr, "tmux": vv.MuxTmux, "zellij": vv.MuxZellij}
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
			for _, kind := range []string{"herdr", "tmux", "zellij"} {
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
		case "herdr":
			if !strings.Contains(p.args, " server") { // herdr server is headless
				kind = "herdr"
			}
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

func muxFetchHerdr(tp *termview.Pane) *muxState {
	out, err := muxExec(tp, []string{"herdr", "api", "snapshot"})
	if err != nil {
		return nil
	}
	if ch, rects := parseHerdrSnapshot(out); len(ch) > 0 {
		return &muxState{Kind: "herdr", Children: ch, Rects: rects}
	}
	return nil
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

// --- herdr ---

// parseHerdrSnapshot maps `herdr api snapshot` JSON into outline rows:
// workspaces → their tabs → panes, each pane carrying its agent_status
// and focused flags from the snapshot. Field names are read tolerantly
// — result.snapshot is the 0.9.x envelope, plainer shapes still parse.
func parseHerdrSnapshot(out string) ([]muxChild, map[string][4]int) {
	var root map[string]any
	if json.Unmarshal([]byte(out), &root) != nil {
		return nil, nil
	}
	res, _ := root["result"].(map[string]any)
	if res == nil {
		res = root
	}
	if snap, _ := res["snapshot"].(map[string]any); snap != nil {
		res = snap
	}
	agentsByPane := map[string][]muxChild{}
	for _, a := range recs(res, "agents") {
		state := realState(a)
		if state == "" || boolOf(a, "exited") || boolOf(a, "dead") || boolOf(a, "closed") || boolOf(a, "finished") {
			continue
		}
		id := strOf(a, "name", "agent_name", "id")
		agField := strOf(a, "agent", "display_agent")
		label := strOf(a, "name", "label", "agent", "display_agent", "id")
		agName := agField
		if agName == "" {
			agName = label
		}
		msg := herdrRecordMsg(a, agName, "")
		ag := muxChild{
			Kind:       "agent",
			ID:         id,
			Label:      label,
			Agent:      agField,
			State:      state,
			Msg:        msg,
			TerminalID: strOf(a, "terminal_id"),
			Focused:    boolOf(a, "focused"),
		}
		if p := strOf(a, "pane_id", "pane"); p != "" {
			agentsByPane[p] = append(agentsByPane[p], ag)
		}
	}
	tabsByWs := map[string][]map[string]any{}
	for _, t := range recs(res, "tabs") {
		ws := strOf(t, "workspace_id", "workspace")
		tabsByWs[ws] = append(tabsByWs[ws], t)
	}
	panesByTab := map[string][]map[string]any{}
	for _, p := range recs(res, "panes") {
		tid := strOf(p, "tab_id", "tab")
		panesByTab[tid] = append(panesByTab[tid], p)
	}
	rects := map[string][4]int{} // layouts[].panes[].rect by pane_id
	for _, lay := range recs(res, "layouts") {
		for _, lp := range recs(lay, "panes") {
			if r, ok := lp["rect"].(map[string]any); ok {
				rects[strOf(lp, "pane_id", "id")] = [4]int{
					numOf(r, "x"), numOf(r, "y"), numOf(r, "width"), numOf(r, "height")}
			}
		}
	}
	var ch []muxChild
	for _, ws := range recs(res, "workspaces") {
		wsid := strOf(ws, "workspace_id", "id")
		label := strOf(ws, "label", "name")
		if label == "" {
			label = wsid
		}
		ch = append(ch, muxChild{
			Kind: "workspace", ID: wsid, Label: stripANSI(label),
			State: realState(ws), Focused: boolOf(ws, "focused"), Depth: 1,
		})
		for _, tb := range tabsByWs[wsid] {
			tid := strOf(tb, "tab_id", "id")
			tl := strOf(tb, "label", "name", "title")
			if tl == "" {
				tl = tid
			}
			ch = append(ch, muxChild{
				Kind: "tab", ID: tid, WsID: wsid, Label: stripANSI(tl),
				State: realState(tb), Focused: boolOf(tb, "focused"), Depth: 2,
			})
			for _, pn := range panesByTab[tid] {
				pid := strOf(pn, "pane_id", "id")
				cwd := strOf(pn, "cwd")
				pl := strOf(pn, "label", "name", "title", "terminal_title_stripped", "terminal_title")
				if pl == "" {
					pl = baseOf(cwd)
				}
				pc := muxChild{
					Kind:       "pane",
					ID:         pid,
					PaneID:     pid,
					TabID:      tid,
					WsID:       wsid,
					TerminalID: strOf(pn, "terminal_id"),
					Label:      stripANSI(pl),
					Depth:      3,
					Rect:       rects[pid],
				}
				if pc.Label == "" {
					pc.Label = pid
				}
				ags := agentsByPane[pid]
				if len(ags) > 0 {
					ag := ags[0]
					pc.Kind = "agent"
					if ag.ID != "" {
						pc.ID = ag.ID
					}
					pc.Agent = ag.Agent
					agSubject := pc.Agent
					if agSubject == "" {
						agSubject = ag.Label
					}
					pc.State = ag.State
					if pc.State == "" {
						pc.State = realState(pn)
					}
					pc.Msg = ag.Msg
					if pc.Msg == "" {
						pc.Msg = herdrRecordMsg(pn, agSubject, cwd)
					}
					if pc.TerminalID == "" {
						pc.TerminalID = ag.TerminalID
					}
					if ag.Label != "" {
						pc.Label = ag.Label + " · " + pc.Label
					}
					pc.Focused = ag.Focused || boolOf(pn, "focused")
				} else if pnState := realState(pn); pnState != "" {
					pnAgent := strOf(pn, "agent", "display_agent")
					pc.Kind = "agent"
					pc.Agent = pnAgent
					agSubject := pnAgent
					if agSubject == "" {
						agSubject = pc.Label
					}
					pc.State = pnState
					pc.Msg = herdrRecordMsg(pn, agSubject, cwd)
					if pc.Agent != "" && !strings.EqualFold(pc.Agent, pc.Label) {
						pc.Label = pc.Agent + " · " + pc.Label
					}
					pc.Focused = boolOf(pn, "focused")
				} else {
					pc.State = realState(pn)
					pc.Focused = boolOf(pn, "focused")
				}
				ch = append(ch, pc)
				for i := 1; i < len(ags); i++ {
					extra := ags[i]
					extra.WsID, extra.TabID, extra.PaneID = wsid, tid, pid
					extra.Rect = rects[pid]
					extra.Depth = 4
					if extra.Msg == "" {
						extraSubject := extra.Agent
						if extraSubject == "" {
							extraSubject = extra.Label
						}
						extra.Msg = herdrRecordMsg(pn, extraSubject, cwd)
					}
					ch = append(ch, extra)
				}
			}
		}
	}
	return ch, rects
}

func herdrRecordMsg(rec map[string]any, agentName, cwd string) string {
	for _, k := range []string{"status_msg", "message", "msg"} {
		if s := stripANSI(strOf(rec, k)); s != "" {
			if msg := usefulTermTitle(s, agentName, baseOf(cwd)); msg != "" {
				return msg
			}
		}
	}
	for _, k := range []string{"terminal_title_stripped", "title", "terminal_title"} {
		if s := stripANSI(strOf(rec, k)); s != "" {
			if msg := usefulTermTitle(s, agentName, baseOf(cwd)); msg != "" {
				return msg
			}
		}
	}
	return ""
}

// realState is the record's herdr status minus non-active placeholders.
func realState(rec map[string]any) string {
	raw := strOf(rec, "agent_status", "state", "status")
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "unknown", "none", "clear", "cleared", "exited", "stopped", "finished", "dead", "closed", "inactive":
		return ""
	default:
		return raw
	}
}

func boolOf(m map[string]any, key string) bool {
	b, _ := m[key].(bool)
	return b
}

func recs(m map[string]any, key string) []map[string]any {
	raw, _ := m[key].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if rec, ok := r.(map[string]any); ok {
			out = append(out, rec)
		}
	}
	return out
}

func numOf(m map[string]any, key string) int {
	f, _ := m[key].(float64)
	return int(f)
}

func strOf(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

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
// pane's own context: herdr needs workspace then tab then agent —
// `tab focus` alone does not move a client viewing another workspace.
func muxJumpCmds(kind string, ch muxChild) [][]string {
	switch kind {
	case "herdr":
		cmds := [][]string{}
		if ch.WsID != "" && ch.Kind != "workspace" {
			cmds = append(cmds, []string{"herdr", "workspace", "focus", ch.WsID})
		}
		switch ch.Kind {
		case "workspace":
			cmds = append(cmds, []string{"herdr", "workspace", "focus", ch.ID})
		case "tab":
			cmds = append(cmds, []string{"herdr", "tab", "focus", ch.ID})
		case "agent":
			if ch.TabID != "" {
				cmds = append(cmds, []string{"herdr", "tab", "focus", ch.TabID})
			}
			if ch.ID != "" && ch.ID != ch.PaneID {
				cmds = append(cmds, []string{"herdr", "agent", "focus", ch.ID})
			}
		default: // a plain pane: focus its tab
			cmds = append(cmds, []string{"herdr", "tab", "focus", ch.TabID})
		}
		return cmds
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

// muxHerdrPaneClick clicks the target pane where the TUI draws it: an
// SGR mouse press+release at the layout rect's center reaches the
// multiplexer exactly like a real click, which is how its users focus
// panes — one shot, no direction walking.
func muxHerdrPaneClick(tp *termview.Pane, ch muxChild) bool {
	if ch.Rect == [4]int{} {
		return false
	}
	col := ch.Rect[0] + ch.Rect[2]/2 + 1 // SGR coords are 1-based cells
	row := ch.Rect[1] + ch.Rect[3]/2 + 1
	tp.Sess.SendInput([]byte(fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<0;%d;%dm", col, row, col, row)))
	return true
}

// muxHerdrPaneWalk moves the client's focused pane toward the target by
// following its layout direction — herdr only offers directional pane
// focus, so a jump is a bounded walk: read the current pane, step the
// way its rect points, repeat until we arrive or stop making progress.
// Rects come from a fresh snapshot — the polled state may predate the
// workspace/tab focus the jump just issued, and layouts only cover
// panes in the focused workspace.
func muxHerdrPaneWalk(tp *termview.Pane, ch muxChild) error {
	paneID := ch.PaneID
	if paneID == "" {
		paneID = ch.ID
	}
	if paneID == "" {
		return nil
	}
	var rects map[string][4]int
	if out, err := muxExec(tp, []string{"herdr", "api", "snapshot"}); err == nil {
		_, rects = parseHerdrSnapshot(out)
	}
	target := ch.Rect
	if r, ok := rects[paneID]; ok && r != [4]int{} {
		target = r
	}
	if target == [4]int{} {
		return nil // no layout to navigate by; tab focus already ran
	}
	prev := ""
	for i := 0; i < 8; i++ {
		out, err := muxExec(tp, []string{"herdr", "pane", "current"})
		if err != nil {
			return err
		}
		cur := herdrCurrentPane(out)
		if cur == paneID {
			return nil
		}
		if cur == prev {
			return fmt.Errorf("pane focus stuck at %s", cur)
		}
		prev = cur
		dir := navDir(rects[cur], target)
		if dir == "" {
			return fmt.Errorf("no rect for %s", cur)
		}
		if _, err := muxExec(tp, []string{"herdr", "pane", "focus", "--direction", dir}); err != nil {
			return err
		}
	}
	return fmt.Errorf("pane focus did not reach %s", ch.ID)
}

// herdrCurrentPane is the pane_id in `herdr pane current`'s envelope.
func herdrCurrentPane(out string) string {
	var root map[string]any
	if json.Unmarshal([]byte(out), &root) != nil {
		return ""
	}
	if res, ok := root["result"].(map[string]any); ok {
		root = res
	}
	if p, ok := root["pane"].(map[string]any); ok {
		return strOf(p, "pane_id", "id")
	}
	return strOf(root, "pane_id", "id")
}

// navDir picks the direction from the current pane's rect toward the
// target's — center-to-center, dominant axis wins.
func navDir(cur, tgt [4]int) string {
	dx := (tgt[0] + tgt[2]/2) - (cur[0] + cur[2]/2)
	dy := (tgt[1] + tgt[3]/2) - (cur[1] + cur[3]/2)
	if cur == [4]int{} {
		if dy <= 0 {
			return "down"
		}
		return "up"
	}
	if abs(dx) >= abs(dy) {
		if dx > 0 {
			return "right"
		}
		return "left"
	}
	if dy > 0 {
		return "down"
	}
	return "up"
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
