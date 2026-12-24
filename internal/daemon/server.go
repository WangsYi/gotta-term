package daemon

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gotta/internal/config"
)

// Options configures a daemon Server.
type Options struct {
	StateDir   string
	Host       string
	Version    string
	AutoResume bool
	Token      string
}

// Server owns persistent daemon sessions, panes, scrollback, and RPC listeners.
type Server struct {
	stateDir   string
	host       string
	version    string
	autoResume bool
	token      string
	startedAt  time.Time
	pid        int
	epoch      uint64
	rev        atomic.Uint64

	ln      net.Listener
	resumes *ResumeStore

	mu       sync.Mutex
	closed   bool
	sessions          map[string]*daemonSession
	sesOrder          []string // session IDs in creation order
	panes             map[string]*daemonPane
	paneOrd           []string // pane IDs in creation order
	agents            map[string]*daemonAgent
	agentOrd          []string // agent IDs in creation order
	newAgentSessionFn agentSessionFactory

	evMu   sync.Mutex
	evSubs map[uint64]chan Event
	evNext uint64

	shutdownOnce sync.Once
	shutdownCh   chan struct{}
}

// NewServer binds 127.0.0.1:0, writes daemon.json, and begins accepting connections.
func NewServer(opts Options) (*Server, error) {
	if opts.StateDir == "" {
		opts.StateDir = DefaultStateDir()
	}
	if opts.Host == "" {
		opts.Host = "local"
	}
	if opts.Version == "" {
		opts.Version = config.CurrentVersion()
	}
	if opts.Token == "" {
		opts.Token = randomHex(24)
	}
	if err := os.MkdirAll(opts.StateDir, 0o700); err != nil {
		return nil, fmt.Errorf("daemon: state dir: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("daemon: listen: %w", err)
	}
	s := &Server{
		stateDir:   opts.StateDir,
		host:       opts.Host,
		version:    opts.Version,
		autoResume: opts.AutoResume,
		token:      opts.Token,
		startedAt:  time.Now().UTC(),
		pid:        os.Getpid(),
		epoch:      uint64(time.Now().UTC().UnixNano()),
		ln:         ln,
		resumes:    loadResumeStore(opts.StateDir),
		sessions:   map[string]*daemonSession{},
		panes:      map[string]*daemonPane{},
		agents:     map[string]*daemonAgent{},
		evSubs:     map[uint64]chan Event{},
		shutdownCh: make(chan struct{}),
	}
	if err := writeState(s.stateDir, DaemonState{
		Addr:      ln.Addr().String(),
		Token:     s.token,
		PID:       s.pid,
		Version:   s.version,
		Host:      s.host,
		StartedAt: s.startedAt.Format(time.RFC3339),
	}); err != nil {
		_ = ln.Close()
		return nil, err
	}
	if s.autoResume {
		_, _ = s.restoreResumes(RestoreResumeRequest{All: true})
	}
	go s.acceptLoop()
	return s, nil
}

// Addr returns the daemon's bound TCP address (127.0.0.1:<port>).
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Token returns the bearer token required by clients.
func (s *Server) Token() string { return s.token }

// Host returns the configured host label.
func (s *Server) Host() string { return s.host }

// StateDir returns the directory holding daemon.json and resume.json.
func (s *Server) StateDir() string { return s.stateDir }

// Epoch returns the daemon instance's monotonic fencing epoch.
func (s *Server) Epoch() uint64 { return s.epoch }

// Revision returns the latest monotonic snapshot revision issued by the server.
func (s *Server) Revision() uint64 { return s.rev.Load() }

func (s *Server) nextRevision() uint64 { return s.rev.Add(1) }

// ShutdownWait blocks until the server is shut down via Shutdown() or RPC.
func (s *Server) ShutdownWait() <-chan struct{} { return s.shutdownCh }

// Close shuts down the listener, kills all daemon-owned PTYs, and cleans up daemon.json.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	panes := make([]*daemonPane, 0, len(s.panes))
	for _, p := range s.panes {
		panes = append(panes, p)
	}
	agents := make([]*daemonAgent, 0, len(s.agents))
	for _, a := range s.agents {
		agents = append(agents, a)
	}
	s.sessions = map[string]*daemonSession{}
	s.sesOrder = nil
	s.panes = map[string]*daemonPane{}
	s.paneOrd = nil
	s.agents = map[string]*daemonAgent{}
	s.agentOrd = nil
	s.mu.Unlock()

	_ = s.ln.Close()
	for _, p := range panes {
		_ = p.Kill()
	}
	for _, a := range agents {
		a.close()
	}

	s.evMu.Lock()
	for id, ch := range s.evSubs {
		close(ch)
		delete(s.evSubs, id)
	}
	s.evMu.Unlock()

	removeStateIfOwned(s.stateDir, s.pid)
	s.shutdownOnce.Do(func() { close(s.shutdownCh) })
	return nil
}

func (s *Server) emit(ev Event) {
	s.evMu.Lock()
	for _, ch := range s.evSubs {
		select {
		case ch <- ev:
		default:
			// Drop if an observer fell behind rather than blocking daemon state.
		}
	}
	s.evMu.Unlock()
}

func (s *Server) addEventSub() (uint64, chan Event) {
	s.evMu.Lock()
	s.evNext++
	id := s.evNext
	ch := make(chan Event, 128)
	s.evSubs[id] = ch
	s.evMu.Unlock()
	return id, ch
}

func (s *Server) removeEventSub(id uint64) {
	s.evMu.Lock()
	if ch, ok := s.evSubs[id]; ok {
		close(ch)
		delete(s.evSubs, id)
	}
	s.evMu.Unlock()
}

func (s *Server) acceptLoop() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *Server) handleConn(conn net.Conn) {
	defer conn.Close()
	br := bufio.NewReaderSize(conn, 64*1024)
	line, err := br.ReadBytes('\n')
	if err != nil {
		return
	}
	var req handshakeReq
	if err := json.Unmarshal(line, &req); err != nil {
		writeJSONLine(conn, handshakeResp{OK: false, Error: "invalid handshake"})
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(s.token)) != 1 {
		writeJSONLine(conn, handshakeResp{OK: false, Error: "unauthorized"})
		return
	}
	switch req.Mode {
	case "", "rpc":
		if err := writeJSONLine(conn, handshakeResp{OK: true}); err != nil {
			return
		}
		s.handleRPC(conn, br)
	case "events":
		if err := writeJSONLine(conn, handshakeResp{OK: true}); err != nil {
			return
		}
		s.handleEvents(conn, br)
	case "attach":
		s.handleAttach(conn, br, req)
	case "agent_attach":
		s.handleAgentAttach(conn, br, req)
	default:
		writeJSONLine(conn, handshakeResp{OK: false, Error: "unknown mode"})
	}
}

func (s *Server) handleEvents(conn net.Conn, br *bufio.Reader) {
	id, ch := s.addEventSub()
	defer s.removeEventSub(id)

	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 64)
		for {
			if _, err := br.Read(buf); err != nil {
				return
			}
		}
	}()

	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := writeJSONLine(conn, ev); err != nil {
				return
			}
		case <-done:
			return
		}
	}
}

func (s *Server) handleAttach(conn net.Conn, br *bufio.Reader, req handshakeReq) {
	dp, err := s.resolvePane(req.PaneID)
	if err != nil {
		writeJSONLine(conn, handshakeResp{OK: false, Error: err.Error()})
		return
	}
	if req.Cols > 0 && req.Rows > 0 {
		_ = dp.Resize(req.Cols, req.Rows, 0, 0)
	}
	subID, snap, ch := dp.addSub(req.Replay)
	defer dp.removeSub(subID)

	if err := writeJSONLine(conn, handshakeResp{OK: true, Pane: dp.infoPtr()}); err != nil {
		return
	}

	var writeMu sync.Mutex
	send := func(typ byte, payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return writeFrame(conn, typ, payload)
	}

	if len(snap) > 0 {
		if err := send(frameOutput, snap); err != nil {
			return
		}
	}

	inDone := make(chan struct{})
	go func() {
		defer close(inDone)
		for {
			typ, payload, rerr := readFrame(br)
			if rerr != nil {
				return
			}
			switch typ {
			case frameInput:
				if len(payload) > 0 {
					_, _ = dp.Write(payload)
				}
			case frameResize:
				if len(payload) == 8 {
					cols := int(binary.BigEndian.Uint16(payload[0:2]))
					rows := int(binary.BigEndian.Uint16(payload[2:4]))
					w := int(binary.BigEndian.Uint16(payload[4:6]))
					h := int(binary.BigEndian.Uint16(payload[6:8]))
					_ = dp.Resize(cols, rows, w, h)
				}
			}
		}
	}()

	for {
		select {
		case chunk, ok := <-ch:
			if !ok {
				dp.mu.Lock()
				code := dp.exitCode
				dp.mu.Unlock()
				var exitPayload [4]byte
				binary.BigEndian.PutUint32(exitPayload[:], uint32(int32(code)))
				_ = send(frameExited, exitPayload[:])
				return
			}
			if err := send(frameOutput, chunk); err != nil {
				return
			}
		case <-inDone:
			return
		}
	}
}

func (s *Server) handleRPC(conn net.Conn, br *bufio.Reader) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var writeMu sync.Mutex
	var wg sync.WaitGroup
	defer wg.Wait()

	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			cancel()
			return
		}
		var req rpcReq
		if err := json.Unmarshal(line, &req); err != nil {
			writeMu.Lock()
			_ = writeJSONLine(conn, rpcResp{Error: "invalid rpc request"})
			writeMu.Unlock()
			continue
		}
		wg.Add(1)
		go func(r rpcReq) {
			defer wg.Done()
			res, rerr := s.dispatchRPC(ctx, r.Method, r.Params)
			resp := rpcResp{ID: r.ID, Result: res}
			if rerr != nil {
				resp.Error = rerr.Error()
				resp.Result = nil
			}
			writeMu.Lock()
			_ = writeJSONLine(conn, resp)
			writeMu.Unlock()
		}(req)
	}
}

func (s *Server) dispatchRPC(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "ping":
		return map[string]any{"pong": true, "host": s.host, "pid": s.pid}, nil
	case "server.info":
		return s.serverInfo(), nil
	case "server.shutdown":
		go func() {
			time.Sleep(30 * time.Millisecond)
			_ = s.Close()
		}()
		return map[string]bool{"ok": true}, nil
	case "session.list":
		return s.listSessions(), nil
	case "session.create":
		var req CreateSessionRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		return s.createSession(req)
	case "session.rename":
		var req RenameRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		return s.renameSession(req)
	case "session.kill":
		var req TargetRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		return nil, s.killSession(req.Target)
	case "pane.list":
		var req ListPanesRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		return s.listPanes(req.Session)
	case "pane.create":
		var req CreatePaneRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		return s.createPane(req)
	case "pane.inspect":
		var req TargetRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		dp, err := s.resolvePane(req.Target)
		if err != nil {
			return nil, err
		}
		return dp.info(), nil
	case "pane.rename":
		var req RenameRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		return s.renamePane(req)
	case "pane.capture":
		var req CaptureRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		dp, err := s.resolvePane(req.Target)
		if err != nil {
			return nil, err
		}
		return CaptureResult{PaneID: dp.id, Text: dp.screen.Capture(req.Lines, req.Trim)}, nil
	case "pane.send":
		var req SendRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		dp, err := s.resolvePane(req.Target)
		if err != nil {
			return nil, err
		}
		payload := req.Text
		if req.Enter {
			payload += "\r"
		}
		_, err = dp.Write([]byte(payload))
		return map[string]bool{"ok": err == nil}, err
	case "pane.send_key":
		var req SendKeyRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		dp, err := s.resolvePane(req.Target)
		if err != nil {
			return nil, err
		}
		var out []byte
		for _, k := range req.Keys {
			b, kerr := KeyBytes(k)
			if kerr != nil {
				return nil, kerr
			}
			out = append(out, b...)
		}
		_, err = dp.Write(out)
		return map[string]bool{"ok": err == nil}, err
	case "pane.wait":
		var req WaitRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		dp, err := s.resolvePane(req.Target)
		if err != nil {
			return nil, err
		}
		wctx := ctx
		var cancel context.CancelFunc
		if req.TimeoutMs > 0 {
			wctx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutMs)*time.Millisecond)
			defer cancel()
		}
		code, werr := dp.Wait(wctx)
		if werr != nil {
			return nil, werr
		}
		return WaitResult{PaneID: dp.id, ExitCode: code}, nil
	case "pane.resize":
		var req ResizeRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		dp, err := s.resolvePane(req.Target)
		if err != nil {
			return nil, err
		}
		return nil, dp.Resize(req.Cols, req.Rows, req.Width, req.Height)
	case "pane.kill", "pane.close":
		var req TargetRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		return nil, s.killPane(req.Target)
	case "resume.list":
		list := s.resumes.List()
		sort.Slice(list, func(i, j int) bool {
			return list[i].VerifiedAt.After(list[j].VerifiedAt)
		})
		return list, nil
	case "resume.restore":
		var req RestoreResumeRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		return s.restoreResumes(req)
	case "resume.clear":
		var req TargetRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		if req.Target == "" {
			for _, r := range s.resumes.List() {
				s.resumes.Delete(r.ID)
			}
		} else {
			s.resumes.Delete(req.Target)
		}
		return map[string]bool{"ok": true}, nil
	case "agent.create":
		var req CreateAgentRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		return s.createAgent(req)
	case "agent.list":
		return s.listAgents(), nil
	case "agent.inspect":
		var req TargetRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		return s.inspectAgent(req.Target)
	case "agent.action":
		var req AgentActionRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		return s.agentAction(req)
	case "agent.rename":
		var req RenameRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		return s.renameAgent(req.Target, req.Label)
	case "agent.kill", "agent.close":
		var req TargetRequest
		if err := unmarshalParams(raw, &req); err != nil {
			return nil, err
		}
		return nil, s.killAgent(req.Target)
	case "ui.action":
		var act UIAction
		if err := unmarshalParams(raw, &act); err != nil {
			return nil, err
		}
		act.Host = s.host
		s.emit(Event{Type: "ui.action", Host: s.host, SessionID: act.SessionID, PaneID: act.PaneID, Action: &act})
		return map[string]bool{"ok": true}, nil
	default:
		return nil, fmt.Errorf("unknown rpc method %q", method)
	}
}

func (s *Server) serverInfo() ServerInfo {
	s.mu.Lock()
	sessN := len(s.sessions)
	paneN := len(s.panes)
	agentN := len(s.agents)
	s.mu.Unlock()
	return ServerInfo{
		Version:       s.version,
		Host:          s.host,
		Addr:          s.Addr(),
		PID:           s.pid,
		AutoResume:    s.autoResume,
		Epoch:         s.epoch,
		Revision:      s.rev.Load(),
		StartedAt:     s.startedAt,
		Sessions:      sessN,
		Panes:         paneN,
		AgentSessions: agentN,
		Resumes:       len(s.resumes.List()),
	}
}

func (s *Server) listSessions() []SessionInfo {
	s.mu.Lock()
	order := append([]string(nil), s.sesOrder...)
	sessMap := make(map[string]*daemonSession, len(s.sessions))
	for k, v := range s.sessions {
		sessMap[k] = v
	}
	s.mu.Unlock()

	out := make([]SessionInfo, 0, len(order))
	for _, id := range order {
		if ds := sessMap[id]; ds != nil {
			out = append(out, ds.info())
		}
	}
	return out
}

func (s *Server) createSession(req CreateSessionRequest) (*SessionInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("daemon closed")
	}
	if req.Label != "" {
		for _, ds := range s.sessions {
			if ds.label == req.Label {
				info := ds.info()
				return &info, nil
			}
		}
	}
	ds := &daemonSession{
		id:        "s-" + randomHex(4),
		label:     strings.TrimSpace(req.Label),
		cwd:       req.Cwd,
		createdAt: time.Now().UTC(),
	}
	s.sessions[ds.id] = ds
	s.sesOrder = append(s.sesOrder, ds.id)
	info := ds.info()
	go s.emit(Event{Type: "session.created", Host: s.host, SessionID: ds.id, Session: &info})
	return &info, nil
}

func (s *Server) ensureSessionLocked(target, cwd string) *daemonSession {
	if target != "" {
		if ds, err := s.resolveSessionLocked(target); err == nil {
			return ds
		}
	} else {
		if ds, ok := s.sessions["default"]; ok {
			return ds
		}
		if len(s.sesOrder) > 0 {
			return s.sessions[s.sesOrder[0]]
		}
	}
	id := "s-" + randomHex(4)
	label := strings.TrimSpace(target)
	if target == "" {
		id = "default"
		label = "default"
	}
	ds := &daemonSession{
		id:        id,
		label:     label,
		cwd:       cwd,
		createdAt: time.Now().UTC(),
	}
	s.sessions[ds.id] = ds
	s.sesOrder = append(s.sesOrder, ds.id)
	info := ds.info()
	go s.emit(Event{Type: "session.created", Host: s.host, SessionID: ds.id, Session: &info})
	return ds
}

func (s *Server) renameSession(req RenameRequest) (*SessionInfo, error) {
	s.mu.Lock()
	ds, err := s.resolveSessionLocked(req.Target)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	ds.label = strings.TrimSpace(req.Label)
	s.mu.Unlock()
	info := ds.info()
	s.emit(Event{Type: "session.updated", Host: s.host, SessionID: ds.id, Session: &info})
	return &info, nil
}

func (s *Server) killSession(target string) error {
	s.mu.Lock()
	ds, err := s.resolveSessionLocked(target)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	ds.mu.Lock()
	panes := append([]*daemonPane(nil), ds.panes...)
	ds.panes = nil
	ds.mu.Unlock()

	delete(s.sessions, ds.id)
	s.sesOrder = deleteString(s.sesOrder, ds.id)
	for _, p := range panes {
		delete(s.panes, p.id)
		s.paneOrd = deleteString(s.paneOrd, p.id)
	}
	s.mu.Unlock()

	for _, p := range panes {
		_ = p.Kill()
	}
	s.emit(Event{Type: "session.killed", Host: s.host, SessionID: ds.id})
	return nil
}

func (s *Server) listPanes(sessionTarget string) ([]PaneInfo, error) {
	s.mu.Lock()
	var filterID string
	if sessionTarget != "" {
		ds, err := s.resolveSessionLocked(sessionTarget)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		filterID = ds.id
	}
	ord := append([]string(nil), s.paneOrd...)
	pm := make(map[string]*daemonPane, len(s.panes))
	for k, v := range s.panes {
		pm[k] = v
	}
	s.mu.Unlock()

	out := make([]PaneInfo, 0, len(ord))
	for _, id := range ord {
		dp := pm[id]
		if dp == nil {
			continue
		}
		if filterID != "" && dp.sessionID != filterID {
			continue
		}
		out = append(out, dp.info())
	}
	return out, nil
}

func (s *Server) createPane(req CreatePaneRequest) (*PaneInfo, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("daemon closed")
	}
	ds := s.ensureSessionLocked(req.Session, req.Cwd)
	s.mu.Unlock()

	dp, err := spawnDaemonPane(s, spawnPaneParams{
		sessionID:  ds.id,
		label:      strings.TrimSpace(req.Label),
		shell:      req.Shell,
		command:    req.Command,
		cwd:        req.Cwd,
		cols:       req.Cols,
		rows:       req.Rows,
		keepOpen:   req.KeepOpen,
		extraEnv:   req.Env,
		hostLabel:  s.host,
		serverName: s.Addr(),
	})
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = dp.Kill()
		return nil, errors.New("daemon closed")
	}
	ds.mu.Lock()
	ds.panes = append(ds.panes, dp)
	ds.mu.Unlock()
	s.panes[dp.id] = dp
	s.paneOrd = append(s.paneOrd, dp.id)
	s.mu.Unlock()

	info := dp.info()
	s.emit(Event{Type: "pane.created", Host: s.host, SessionID: ds.id, PaneID: dp.id, Pane: &info})
	return &info, nil
}

func (s *Server) renamePane(req RenameRequest) (*PaneInfo, error) {
	dp, err := s.resolvePane(req.Target)
	if err != nil {
		return nil, err
	}
	dp.mu.Lock()
	dp.label = strings.TrimSpace(req.Label)
	dp.revision = s.nextRevision()
	dp.mu.Unlock()
	info := dp.info()
	s.emit(Event{Type: "pane.updated", Host: s.host, SessionID: dp.sessionID, PaneID: dp.id, Pane: &info})
	return &info, nil
}

func (s *Server) killPane(target string) error {
	s.mu.Lock()
	dp, err := s.resolvePaneLocked(target)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	delete(s.panes, dp.id)
	s.paneOrd = deleteString(s.paneOrd, dp.id)
	if ds := s.sessions[dp.sessionID]; ds != nil {
		ds.mu.Lock()
		kept := ds.panes[:0]
		for _, p := range ds.panes {
			if p.id != dp.id {
				kept = append(kept, p)
			}
		}
		ds.panes = kept
		ds.mu.Unlock()
	}
	s.mu.Unlock()

	dp.mu.Lock()
	dp.killed = true
	dp.resume = nil
	dp.mu.Unlock()
	s.resumes.Delete(dp.id)

	_ = dp.Kill()
	s.emit(Event{Type: "pane.killed", Host: s.host, SessionID: dp.sessionID, PaneID: dp.id})
	return nil
}

func (s *Server) restoreResumes(req RestoreResumeRequest) ([]PaneInfo, error) {
	var targets []ResumeInfo
	if req.All || req.ID == "" {
		targets = s.resumes.List()
	} else if r, ok := s.resumes.Get(req.ID); ok {
		targets = []ResumeInfo{r}
	} else {
		return nil, fmt.Errorf("resume record %q not found", req.ID)
	}
	seen := make(map[string]bool, len(targets))
	out := make([]PaneInfo, 0, len(targets))
	for _, r := range targets {
		if len(r.Argv) == 0 {
			continue
		}
		dedupKey := strings.ToLower(strings.TrimSpace(r.Cwd)) + "\x00" + strings.Join(r.Argv, "\x00")
		if seen[dedupKey] {
			s.resumes.Delete(r.ID)
			continue
		}
		seen[dedupKey] = true
		sess := req.Session
		if sess == "" {
			sess = r.SessionID
		}
		info, err := s.createPane(CreatePaneRequest{
			Session: sess,
			Label:   r.Label,
			Command: r.Argv,
			Cwd:     r.Cwd,
		})
		if err != nil {
			continue
		}
		s.resumes.Delete(r.ID)
		out = append(out, *info)
	}
	return out, nil
}

func (s *Server) resolvePane(target string) (*daemonPane, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resolvePaneLocked(target)
}

func (s *Server) resolvePaneLocked(target string) (*daemonPane, error) {
	t := strings.TrimSpace(target)
	if t == "" {
		if n := len(s.paneOrd); n > 0 {
			return s.panes[s.paneOrd[n-1]], nil
		}
		return nil, errors.New("no panes available")
	}
	if p, ok := s.panes[t]; ok {
		return p, nil
	}
	// Exact label match, preferring the most recently created pane.
	for i := len(s.paneOrd) - 1; i >= 0; i-- {
		if p := s.panes[s.paneOrd[i]]; p != nil {
			p.mu.Lock()
			lbl := p.label
			p.mu.Unlock()
			if lbl != "" && lbl == t {
				return p, nil
			}
		}
	}
	// Unique ID prefix match.
	var match *daemonPane
	for _, id := range s.paneOrd {
		if strings.HasPrefix(id, t) {
			if match != nil {
				return nil, fmt.Errorf("pane target %q is ambiguous", target)
			}
			match = s.panes[id]
		}
	}
	if match != nil {
		return match, nil
	}
	return nil, fmt.Errorf("pane %q not found", target)
}

func (s *Server) resolveSessionLocked(target string) (*daemonSession, error) {
	t := strings.TrimSpace(target)
	if t == "" {
		return nil, errors.New("empty session target")
	}
	if ds, ok := s.sessions[t]; ok {
		return ds, nil
	}
	for i := len(s.sesOrder) - 1; i >= 0; i-- {
		if ds := s.sessions[s.sesOrder[i]]; ds != nil && ds.label != "" && ds.label == t {
			return ds, nil
		}
	}
	var match *daemonSession
	for _, id := range s.sesOrder {
		if strings.HasPrefix(id, t) {
			if match != nil {
				return nil, fmt.Errorf("session target %q is ambiguous", target)
			}
			match = s.sessions[id]
		}
	}
	if match != nil {
		return match, nil
	}
	return nil, fmt.Errorf("session %q not found", target)
}

func unmarshalParams(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func writeJSONLine(conn net.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = conn.Write(b)
	return err
}

func deleteString(list []string, target string) []string {
	out := list[:0]
	for _, s := range list {
		if s != target {
			out = append(out, s)
		}
	}
	return out
}
