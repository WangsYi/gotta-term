package daemon

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"gotta/internal/config"
	"gotta/internal/pty"
)

type daemonSession struct {
	id        string
	label     string
	cwd       string
	createdAt time.Time

	mu    sync.Mutex
	panes []*daemonPane
}

func (s *daemonSession) info() SessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SessionInfo{
		ID:        s.id,
		Label:     s.label,
		Cwd:       s.cwd,
		CreatedAt: s.createdAt,
		PaneCount: len(s.panes),
	}
}

type daemonPane struct {
	srv       *Server
	id        string
	sessionID string
	shell     string
	command   []string
	keepOpen  bool
	createdAt time.Time
	token7577 string

	pty    *pty.PTY
	pid    int
	ring   *RingBuffer
	screen *ScreenBuffer
	osc    *oscScanner

	mu            sync.Mutex
	label         string
	title         string
	cwd           string
	cols          int
	rows          int
	running       bool
	killed        bool
	exitCode      int
	exitedAt      *time.Time
	epoch         uint64
	revision      uint64
	status        ProgramStatus
	subStatuses   map[string]ProgramStatus
	progressState int
	progress      int
	resume        *ResumeInfo

	subsMu sync.Mutex
	subs   map[uint64]chan []byte
	nextID uint64

	exited chan struct{}
}

type spawnPaneParams struct {
	sessionID  string
	label      string
	shell      string
	command    []string
	cwd        string
	cols       int
	rows       int
	keepOpen   bool
	extraEnv   []string
	hostLabel  string
	serverName string
}

func spawnDaemonPane(srv *Server, p spawnPaneParams) (*daemonPane, error) {
	if p.cols <= 0 {
		p.cols = 120
	}
	if p.rows <= 0 {
		p.rows = 32
	}
	path, args, shEnv, resolvedDir, err := resolveCommand(p.shell, p.command, p.cwd)
	if err != nil {
		return nil, err
	}

	paneID := "p-" + randomHex(4)
	token7577 := randomHex(24)

	env := buildPaneEnv(shEnv, p.extraEnv, []string{
		"TERM_PROGRAM=Gotta",
		"TERM_PROGRAM_VERSION=" + config.CurrentVersion(),
		"WT_SESSION=" + paneGUID(),
		"GOTTA_BARE=1",
		"GOTTA_SERVER=" + p.serverName,
		"GOTTA_HOST=" + p.hostLabel,
		"GOTTA_SESSION=" + p.sessionID,
		"GOTTA_PANE=" + paneID,
		"GOTTA_PANE_LABEL=" + p.label,
		"OSC7577_TOKEN=" + token7577,
	})

	dp := &daemonPane{
		srv:       srv,
		id:        paneID,
		sessionID: p.sessionID,
		shell:     p.shell,
		command:   append([]string(nil), p.command...),
		keepOpen:  p.keepOpen,
		createdAt: time.Now().UTC(),
		token7577: token7577,
		label:     p.label,
		cwd:       resolvedDir,
		cols:      p.cols,
		rows:      p.rows,
		running:   true,
		epoch:     srv.epoch,
		revision:  srv.nextRevision(),
		status:    ProgramStatus{Progress: -1},
		progress:  -1,
		ring:      NewRingBuffer(defaultRingSize),
		screen:    NewScreenBufferSize(p.cols, p.rows),
		subs:      map[uint64]chan []byte{},
		exited:    make(chan struct{}),
	}

	dp.osc = newOSCScanner(oscCallbacks{
		token: token7577,
		onTitle: func(title string) {
			dp.mu.Lock()
			changed := dp.title != title
			dp.title = title
			if changed {
				dp.revision = srv.nextRevision()
			}
			dp.mu.Unlock()
			if changed {
				srv.emit(Event{Type: "pane.updated", Host: srv.host, SessionID: dp.sessionID, PaneID: dp.id, Pane: dp.infoPtr()})
			}
		},
		onCwd: func(cwd string) {
			dp.mu.Lock()
			changed := dp.cwd != cwd
			dp.cwd = cwd
			if changed {
				dp.revision = srv.nextRevision()
			}
			dp.mu.Unlock()
			if changed {
				srv.emit(Event{Type: "pane.updated", Host: srv.host, SessionID: dp.sessionID, PaneID: dp.id, Pane: dp.infoPtr()})
			}
		},
		onProbe: func() {
			// Only reply when no UI AttachStream is currently attached; otherwise
			// Session.NewStream on the attached GUI handles the capability probe.
			if dp.subscriberCount() == 0 {
				go func() { _, _ = dp.Write([]byte(statusCapabilityReply)) }()
			}
		},
		onSubState: func(st ProgramStatus, subs map[string]ProgramStatus) {
			dp.mu.Lock()
			dp.status = st
			dp.subStatuses = cloneSubStatuses(subs)
			dp.revision = srv.nextRevision()
			dp.mu.Unlock()
			srv.emit(Event{Type: "pane.status", Host: srv.host, SessionID: dp.sessionID, PaneID: dp.id, Pane: dp.infoPtr()})
		},
		onProgress: func(state, progress int) {
			dp.mu.Lock()
			dp.progressState = state
			dp.progress = progress
			dp.revision = srv.nextRevision()
			dp.mu.Unlock()
			srv.emit(Event{Type: "pane.progress", Host: srv.host, SessionID: dp.sessionID, PaneID: dp.id, Pane: dp.infoPtr()})
		},
		onNotify: func(note PaneNotify) {
			cp := note
			srv.emit(Event{
				Type:      "pane.notify",
				Host:      srv.host,
				SessionID: dp.sessionID,
				PaneID:    dp.id,
				Pane:      dp.infoPtr(),
				Notify:    &cp,
			})
		},
		onResume: func(spec *ResumeInfo) {
			dp.mu.Lock()
			if dp.killed {
				dp.mu.Unlock()
				return
			}
			if spec == nil {
				dp.resume = nil
			} else {
				cp := *spec
				cp.ID = dp.id
				cp.SessionID = dp.sessionID
				cp.PaneID = dp.id
				cp.Label = dp.label
				dp.resume = &cp
				spec = &cp
			}
			dp.revision = srv.nextRevision()
			dp.mu.Unlock()
			if spec == nil {
				srv.resumes.Delete(dp.id)
			} else {
				srv.resumes.Set(*spec)
			}
			srv.emit(Event{Type: "resume.updated", Host: srv.host, SessionID: dp.sessionID, PaneID: dp.id, Resume: spec, Pane: dp.infoPtr()})
		},
	})

	pt, err := pty.Start(pty.Options{
		Path:   path,
		Args:   args,
		Dir:    resolvedDir,
		Env:    env,
		Cols:   p.cols,
		Rows:   p.rows,
		Width:  p.cols * 8,
		Height: p.rows * 16,
	})
	if err != nil {
		return nil, err
	}
	dp.pty = pt
	dp.pid = pt.Pid()

	go dp.readLoop()
	go dp.waitLoop()
	return dp, nil
}

func (p *daemonPane) readLoop() {
	buf := make([]byte, 32*1024)
	for {
		n, err := p.pty.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			p.ring.Write(chunk)
			p.screen.Write(chunk)
			p.osc.Feed(chunk)
			p.broadcast(chunk)
		}
		if err != nil {
			return
		}
	}
}

func (p *daemonPane) waitLoop() {
	code, err := p.pty.Wait()
	if err != nil && code == 0 {
		code = 1
	}
	now := time.Now().UTC()
	p.mu.Lock()
	p.running = false
	p.exitCode = code
	p.exitedAt = &now
	if p.status.State == "working" || p.status.State == "blocked" {
		p.status = ProgramStatus{Progress: -1}
	}
	for k, st := range p.subStatuses {
		if st.State == "working" || st.State == "blocked" {
			delete(p.subStatuses, k)
		}
	}
	if len(p.subStatuses) == 0 {
		p.subStatuses = nil
	}
	if p.progressState != 0 {
		p.progressState = 0
		p.progress = -1
	}
	hadResume := p.resume != nil
	if code == 0 && hadResume {
		p.resume = nil
	}
	p.revision = p.srv.nextRevision()
	p.mu.Unlock()

	if code == 0 && hadResume {
		p.srv.resumes.Delete(p.id)
	}
	p.srv.logf("pane.exited id=%s label=%q exit=%d", p.id, p.label, code)
	close(p.exited)
	p.closeAllSubs()

	p.srv.emit(Event{
		Type:      "pane.exited",
		Host:      p.srv.host,
		SessionID: p.sessionID,
		PaneID:    p.id,
		Pane:      p.infoPtr(),
	})
}

func (p *daemonPane) broadcast(chunk []byte) {
	p.subsMu.Lock()
	for id, ch := range p.subs {
		select {
		case ch <- chunk:
		default:
			// Slow/wedged attach stream drops rather than blocking PTY reads;
			// close channel so the client reconnects cleanly from ringbuf.
			close(ch)
			delete(p.subs, id)
		}
	}
	p.subsMu.Unlock()
}

func (p *daemonPane) closeAllSubs() {
	p.subsMu.Lock()
	for id, ch := range p.subs {
		close(ch)
		delete(p.subs, id)
	}
	p.subsMu.Unlock()
}

func (p *daemonPane) addSub(replay bool) (id uint64, snapshot []byte, ch chan []byte) {
	// Capture snapshot before registering subscriber? No, hold subsMu briefly?
	// Even better: lock subsMu, snapshot ringbuf under Lock so ordering matches.
	p.subsMu.Lock()
	p.nextID++
	id = p.nextID
	ch = make(chan []byte, 256)
	select {
	case <-p.exited:
		if replay {
			snapshot = p.ring.Snapshot()
		}
		close(ch)
		p.subsMu.Unlock()
		return id, snapshot, ch
	default:
	}
	if replay {
		snapshot = p.ring.Snapshot()
	}
	p.subs[id] = ch
	p.subsMu.Unlock()
	return id, snapshot, ch
}

func (p *daemonPane) removeSub(id uint64) {
	p.subsMu.Lock()
	if ch, ok := p.subs[id]; ok {
		close(ch)
		delete(p.subs, id)
	}
	p.subsMu.Unlock()
}

func (p *daemonPane) subscriberCount() int {
	p.subsMu.Lock()
	n := len(p.subs)
	p.subsMu.Unlock()
	return n
}

func (p *daemonPane) Write(b []byte) (int, error) {
	return p.pty.Write(b)
}

func (p *daemonPane) Resize(cols, rows, width, height int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	p.mu.Lock()
	if p.cols != cols || p.rows != rows {
		p.cols = cols
		p.rows = rows
		p.revision = p.srv.nextRevision()
	}
	running := p.running
	p.mu.Unlock()
	p.screen.Resize(cols, rows)
	if !running {
		return nil
	}
	return p.pty.Resize(cols, rows, width, height)
}

func (p *daemonPane) Kill() error {
	_ = p.pty.Kill()
	return p.pty.Close()
}

func (p *daemonPane) Wait(ctx context.Context) (int, error) {
	select {
	case <-p.exited:
		p.mu.Lock()
		code := p.exitCode
		p.mu.Unlock()
		return code, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (p *daemonPane) info() PaneInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	var resCopy *ResumeInfo
	if p.resume != nil {
		cp := *p.resume
		cp.Argv = append([]string(nil), cp.Argv...)
		resCopy = &cp
	}
	return PaneInfo{
		ID:            p.id,
		SessionID:     p.sessionID,
		Label:         p.label,
		Title:         p.title,
		Cwd:           p.cwd,
		Shell:         p.shell,
		Command:       append([]string(nil), p.command...),
		Cols:          p.cols,
		Rows:          p.rows,
		PID:           p.pid,
		Running:       p.running,
		ExitCode:      p.exitCode,
		KeepOpen:      p.keepOpen,
		CreatedAt:     p.createdAt,
		ExitedAt:      p.exitedAt,
		AttachedCount: p.subscriberCount(),
		Epoch:         p.epoch,
		Revision:      p.revision,
		Status:        p.status,
		SubStatuses:   cloneSubStatuses(p.subStatuses),
		ProgressState: p.progressState,
		Progress:      p.progress,
		Resume:        resCopy,
	}
}

func cloneSubStatuses(in map[string]ProgramStatus) map[string]ProgramStatus {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]ProgramStatus, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (p *daemonPane) infoPtr() *PaneInfo {
	v := p.info()
	return &v
}

// KeyBytes maps a Rex-style named key ("Enter", "Ctrl+C", "Esc", "Up", ...)
// to its terminal byte sequence.
func KeyBytes(key string) ([]byte, error) {
	k := strings.TrimSpace(key)
	switch strings.ToLower(k) {
	case "enter", "return", "cr":
		return []byte{'\r'}, nil
	case "lf", "newline":
		return []byte{'\n'}, nil
	case "tab":
		return []byte{'\t'}, nil
	case "shift+tab", "s-tab", "backtab":
		return []byte("\x1b[Z"), nil
	case "esc", "escape":
		return []byte{0x1b}, nil
	case "space":
		return []byte{' '}, nil
	case "backspace", "bs":
		return []byte{0x7f}, nil
	case "delete", "del":
		return []byte("\x1b[3~"), nil
	case "up":
		return []byte("\x1b[A"), nil
	case "down":
		return []byte("\x1b[B"), nil
	case "right":
		return []byte("\x1b[C"), nil
	case "left":
		return []byte("\x1b[D"), nil
	case "home":
		return []byte("\x1b[H"), nil
	case "end":
		return []byte("\x1b[F"), nil
	case "pgup", "pageup":
		return []byte("\x1b[5~"), nil
	case "pgdn", "pagedown":
		return []byte("\x1b[6~"), nil
	}
	lower := strings.ToLower(k)
	for _, prefix := range []string{"ctrl+", "ctrl-", "c-"} {
		if rest, ok := strings.CutPrefix(lower, prefix); ok && len(rest) == 1 {
			ch := rest[0]
			if ch >= 'a' && ch <= 'z' {
				return []byte{ch - 'a' + 1}, nil
			}
			switch ch {
			case '[':
				return []byte{0x1b}, nil
			case '\\':
				return []byte{0x1c}, nil
			case ']':
				return []byte{0x1d}, nil
			}
		}
	}
	return nil, fmt.Errorf("unknown key %q", key)
}

func startDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir != "" {
		if runtime.GOOS == "windows" {
			if win := translateWSLDrivePath(dir); win != "" {
				if st, err := os.Stat(win); err == nil && st.IsDir() {
					return win
				}
			}
		}
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			return dir
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return ""
}

func translateWSLDrivePath(dir string) string {
	if !strings.HasPrefix(dir, "/mnt/") || len(dir) < 6 {
		return ""
	}
	d := dir[5]
	if !(('a' <= d && d <= 'z') || ('A' <= d && d <= 'Z')) {
		return ""
	}
	if len(dir) > 6 && dir[6] != '/' {
		return ""
	}
	rest := ""
	if len(dir) > 6 {
		rest = filepath.FromSlash(dir[6:])
	} else {
		rest = `\`
	}
	return strings.ToUpper(string(d)) + ":" + rest
}

func buildPaneEnv(groups ...[]string) []string {
	var out []string
	for _, kv := range os.Environ() {
		name, _, ok := strings.Cut(kv, "=")
		if !ok || dropDaemonEnvName(name) {
			continue
		}
		out = append(out, kv)
	}
	for _, g := range groups {
		for _, kv := range g {
			name, _, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			kept := out[:0]
			for _, cur := range out {
				cname, _, _ := strings.Cut(cur, "=")
				if !envKeyEqual(cname, name) {
					kept = append(kept, cur)
				}
			}
			out = append(kept, kv)
		}
	}
	return out
}

func dropDaemonEnvName(name string) bool {
	upper := strings.ToUpper(name)
	if strings.HasPrefix(upper, "GOTTA_") || strings.HasPrefix(upper, "WARP_GO_") {
		return true
	}
	switch upper {
	case "OSC7577_TOKEN", "TERM_PROGRAM", "TERM_PROGRAM_VERSION", "WT_SESSION", "WT_PROFILE_ID", "VTE_VERSION":
		return true
	}
	return false
}

func paneGUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("{%X-%X-%X-%X-%X}", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
