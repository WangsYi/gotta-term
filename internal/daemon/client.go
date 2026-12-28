package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"gotta/internal/agentproto"
)

// DialFunc opens a transport connection to a daemon server's TCP addr.
type DialFunc func(ctx context.Context, addr string) (net.Conn, error)

// Client is a thread-safe RPC, event, and attach-stream client to a local or
// tunneled remote daemon.
type Client struct {
	addr  string
	token string
	host  string
	dial  DialFunc

	mu      sync.Mutex
	closed  bool
	conn    net.Conn
	pending map[uint64]chan rpcResp
	nextID  atomic.Uint64
}

// Dial connects to a local TCP daemon at addr using token.
func Dial(ctx context.Context, addr, token string) (*Client, error) {
	return DialWith(ctx, defaultDialer, addr, token, "local")
}

// DialWith connects to a daemon using custom dialer (e.g. sshconn.Client.DialTCP).
func DialWith(ctx context.Context, dial DialFunc, addr, token, host string) (*Client, error) {
	if dial == nil {
		dial = defaultDialer
	}
	if host == "" {
		host = "local"
	}
	c := &Client{
		addr:    addr,
		token:   token,
		host:    host,
		dial:    dial,
		pending: map[uint64]chan rpcResp{},
	}
	if err := c.ensureRPCConn(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

// DialStateDir reads daemon.json in stateDir and dials the daemon.
func DialStateDir(ctx context.Context, stateDir string) (*Client, error) {
	st, err := ReadState(stateDir)
	if err != nil {
		return nil, err
	}
	host := st.Host
	if host == "" {
		host = "local"
	}
	return DialWith(ctx, defaultDialer, st.Addr, st.Token, host)
}

func defaultDialer(ctx context.Context, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 3 * time.Second}
	return d.DialContext(ctx, "tcp", addr)
}

// Host returns the remote/local host label associated with this client.
func (c *Client) Host() string { return c.host }

// Addr returns the daemon TCP address.
func (c *Client) Addr() string { return c.addr }

// Close closes the RPC connection (never shuts down or kills daemon panes).
func (c *Client) Close() error {
	c.mu.Lock()
	c.closed = true
	conn := c.conn
	c.conn = nil
	pending := c.pending
	c.pending = map[uint64]chan rpcResp{}
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	for _, ch := range pending {
		select {
		case ch <- rpcResp{Error: "client closed"}:
		default:
		}
	}
	return nil
}

func (c *Client) ensureRPCConn(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("daemon client closed")
	}
	if c.conn != nil {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	conn, br, _, err := c.openModeConn(ctx, handshakeReq{
		Token: c.token,
		Mode:  "rpc",
	})
	if err != nil {
		return err
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = conn.Close()
		return errors.New("daemon client closed")
	}
	if c.conn != nil {
		c.mu.Unlock()
		_ = conn.Close()
		return nil
	}
	c.conn = conn
	c.mu.Unlock()

	go c.readRPCLoop(conn, br)
	return nil
}

func (c *Client) openModeConn(ctx context.Context, req handshakeReq) (net.Conn, *bufio.Reader, handshakeResp, error) {
	conn, err := c.dial(ctx, c.addr)
	if err != nil {
		return nil, nil, handshakeResp{}, err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if err := writeJSONLine(conn, req); err != nil {
		_ = conn.Close()
		return nil, nil, handshakeResp{}, err
	}
	br := bufio.NewReaderSize(conn, 64*1024)
	line, err := br.ReadBytes('\n')
	if err != nil {
		_ = conn.Close()
		return nil, nil, handshakeResp{}, err
	}
	_ = conn.SetDeadline(time.Time{})
	var resp handshakeResp
	if err := json.Unmarshal(line, &resp); err != nil {
		_ = conn.Close()
		return nil, nil, handshakeResp{}, err
	}
	if !resp.OK {
		_ = conn.Close()
		if resp.Error == "" {
			resp.Error = "handshake failed"
		}
		return nil, nil, handshakeResp{}, errors.New(resp.Error)
	}
	return conn, br, resp, nil
}

func (c *Client) readRPCLoop(conn net.Conn, br *bufio.Reader) {
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			c.dropConn(conn, err.Error())
			return
		}
		var resp rpcResp
		if json.Unmarshal(line, &resp) != nil {
			continue
		}
		c.mu.Lock()
		ch := c.pending[resp.ID]
		delete(c.pending, resp.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- resp
		}
	}
}

func (c *Client) dropConn(conn net.Conn, reason string) {
	_ = conn.Close()
	c.mu.Lock()
	if c.conn != conn {
		c.mu.Unlock()
		return
	}
	c.conn = nil
	pending := c.pending
	c.pending = map[uint64]chan rpcResp{}
	c.mu.Unlock()
	for _, ch := range pending {
		select {
		case ch <- rpcResp{Error: reason}:
		default:
		}
	}
}

func (c *Client) call(ctx context.Context, method string, params, out any) error {
	if err := c.ensureRPCConn(ctx); err != nil {
		return err
	}
	id := c.nextID.Add(1)
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}
	ch := make(chan rpcResp, 1)

	c.mu.Lock()
	if c.closed || c.conn == nil {
		c.mu.Unlock()
		return errors.New("daemon connection unavailable")
	}
	c.pending[id] = ch
	conn := c.conn
	err := writeJSONLine(conn, rpcReq{ID: id, Method: method, Params: rawParams})
	if err != nil {
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}
	c.mu.Unlock()

	select {
	case resp := <-ch:
		if resp.Error != "" {
			return errors.New(resp.Error)
		}
		if out != nil && resp.Result != nil {
			b, err := json.Marshal(resp.Result)
			if err != nil {
				return err
			}
			return json.Unmarshal(b, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

// Ping verifies daemon connectivity.
func (c *Client) Ping(ctx context.Context) error {
	return c.call(ctx, "ping", nil, nil)
}

// ServerInfo queries daemon metadata and counts.
func (c *Client) ServerInfo(ctx context.Context) (*ServerInfo, error) {
	var out ServerInfo
	if err := c.call(ctx, "server.info", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Shutdown asks the daemon server to terminate cleanly.
func (c *Client) Shutdown(ctx context.Context) error {
	return c.call(ctx, "server.shutdown", nil, nil)
}

// ListSessions lists active daemon sessions.
func (c *Client) ListSessions(ctx context.Context) ([]SessionInfo, error) {
	var out []SessionInfo
	return out, c.call(ctx, "session.list", nil, &out)
}

// CreateSession creates (or returns existing labeled) session.
func (c *Client) CreateSession(ctx context.Context, req CreateSessionRequest) (*SessionInfo, error) {
	var out SessionInfo
	return &out, c.call(ctx, "session.create", req, &out)
}

// RenameSession sets a session's label.
func (c *Client) RenameSession(ctx context.Context, target, label string) (*SessionInfo, error) {
	var out SessionInfo
	return &out, c.call(ctx, "session.rename", RenameRequest{Target: target, Label: label}, &out)
}

// KillSession kills all panes in a session and removes it.
func (c *Client) KillSession(ctx context.Context, target string) error {
	return c.call(ctx, "session.kill", TargetRequest{Target: target}, nil)
}

// ListPanes returns panes, optionally filtered to one session target.
func (c *Client) ListPanes(ctx context.Context, sessionTarget string) ([]PaneInfo, error) {
	var out []PaneInfo
	return out, c.call(ctx, "pane.list", ListPanesRequest{Session: sessionTarget}, &out)
}

// CreatePane spawns a new daemon-owned shell or command pane.
func (c *Client) CreatePane(ctx context.Context, req CreatePaneRequest) (*PaneInfo, error) {
	var out PaneInfo
	return &out, c.call(ctx, "pane.create", req, &out)
}

// InspectPane fetches current metadata and status for a pane target.
func (c *Client) InspectPane(ctx context.Context, target string) (*PaneInfo, error) {
	var out PaneInfo
	return &out, c.call(ctx, "pane.inspect", TargetRequest{Target: target}, &out)
}

// RenamePane assigns or clears a pane label.
func (c *Client) RenamePane(ctx context.Context, target, label string) (*PaneInfo, error) {
	var out PaneInfo
	return &out, c.call(ctx, "pane.rename", RenameRequest{Target: target, Label: label}, &out)
}

// Capture reads ANSI-stripped terminal output from a pane.
func (c *Client) Capture(ctx context.Context, req CaptureRequest) (*CaptureResult, error) {
	var out CaptureResult
	return &out, c.call(ctx, "pane.capture", req, &out)
}

// Send writes text (optionally followed by Enter) to a pane's PTY.
func (c *Client) Send(ctx context.Context, req SendRequest) error {
	return c.call(ctx, "pane.send", req, nil)
}

// SendKey injects named keys ("Enter", "Ctrl+C", "Esc", ...) into a pane.
func (c *Client) SendKey(ctx context.Context, target string, keys ...string) error {
	return c.call(ctx, "pane.send_key", SendKeyRequest{Target: target, Keys: keys}, nil)
}

// Wait blocks until target pane exits and returns its exit code.
func (c *Client) Wait(ctx context.Context, req WaitRequest) (*WaitResult, error) {
	var out WaitResult
	return &out, c.call(ctx, "pane.wait", req, &out)
}

// ResizePane resizes a daemon pane.
func (c *Client) ResizePane(ctx context.Context, req ResizeRequest) error {
	return c.call(ctx, "pane.resize", req, nil)
}

// KillPane terminates a daemon pane permanently.
func (c *Client) KillPane(ctx context.Context, target string) error {
	return c.call(ctx, "pane.kill", TargetRequest{Target: target}, nil)
}

// ListResumes lists persisted OSC 7577 Program Resume entries.
func (c *Client) ListResumes(ctx context.Context) ([]ResumeInfo, error) {
	var out []ResumeInfo
	return out, c.call(ctx, "resume.list", nil, &out)
}

// RestoreResumes restarts saved OSC 7577 programs.
func (c *Client) RestoreResumes(ctx context.Context, req RestoreResumeRequest) ([]PaneInfo, error) {
	var out []PaneInfo
	return out, c.call(ctx, "resume.restore", req, &out)
}

// ClearResume removes one (or all when id=="") persisted OSC 7577 entry.
func (c *Client) ClearResume(ctx context.Context, id string) error {
	return c.call(ctx, "resume.clear", TargetRequest{Target: id}, nil)
}

// EmitUIAction sends an advisory layout/UI request to any live GUI subscribing to events.
func (c *Client) EmitUIAction(ctx context.Context, act UIAction) error {
	return c.call(ctx, "ui.action", act, nil)
}

// ListAPI returns self-documenting schemas for all daemon RPC methods.
func (c *Client) ListAPI(ctx context.Context) ([]RPCMethodDoc, error) {
	var out []RPCMethodDoc
	return out, c.call(ctx, "api.list", nil, &out)
}

// DescribeAPI returns full documentation for one daemon RPC method.
func (c *Client) DescribeAPI(ctx context.Context, method string) (*RPCMethodDoc, error) {
	var out RPCMethodDoc
	return &out, c.call(ctx, "api.describe", APIDescribeRequest{Method: method}, &out)
}

// CallRaw invokes an arbitrary RPC method with raw JSON params and returns the
// raw JSON result payload (used by `gotta api call`).
func (c *Client) CallRaw(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	var raw any
	if len(params) > 0 {
		var tmp any
		if err := json.Unmarshal(params, &tmp); err != nil {
			return nil, fmt.Errorf("invalid json params: %w", err)
		}
		raw = tmp
	}
	var out json.RawMessage
	if err := c.call(ctx, method, raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SubscribeEvents opens a streaming event channel closed when ctx is canceled or
// the daemon disconnects.
func (c *Client) SubscribeEvents(ctx context.Context) (<-chan Event, error) {
	conn, br, _, err := c.openModeConn(ctx, handshakeReq{
		Token: c.token,
		Mode:  "events",
	})
	if err != nil {
		return nil, err
	}
	ch := make(chan Event, 64)
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()
	go func() {
		defer close(ch)
		defer conn.Close()
		for {
			line, rerr := br.ReadBytes('\n')
			if rerr != nil {
				return
			}
			var ev Event
			if json.Unmarshal(line, &ev) != nil {
				continue
			}
			select {
			case ch <- ev:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}

// Attach opens a live PTY stream implementing session.Stream for paneTarget.
// Closing the returned AttachStream ONLY detaches the client socket and leaves
// the underlying daemon process alive.
func (c *Client) Attach(ctx context.Context, paneTarget string, cols, rows int, replay bool) (*AttachStream, *PaneInfo, error) {
	conn, br, resp, err := c.openModeConn(ctx, handshakeReq{
		Token:  c.token,
		Mode:   "attach",
		PaneID: paneTarget,
		Cols:   cols,
		Rows:   rows,
		Replay: replay,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("attach %s: %w", paneTarget, err)
	}
	pid := 0
	if resp.Pane != nil {
		pid = resp.Pane.PID
	}
	st := newAttachStream(conn, br, pid)
	return st, resp.Pane, nil
}

// CreateAgent starts a persistent native structured agent session inside the daemon.
func (c *Client) CreateAgent(ctx context.Context, req CreateAgentRequest) (*CreateAgentResult, error) {
	var out CreateAgentResult
	return &out, c.call(ctx, "agent.create", req, &out)
}

// ListAgents returns all daemon-hosted native structured agent sessions.
func (c *Client) ListAgents(ctx context.Context) ([]AgentInfo, error) {
	var out []AgentInfo
	return out, c.call(ctx, "agent.list", nil, &out)
}

// InspectAgent fetches metadata and the full snapshot of one daemon-hosted agent session.
func (c *Client) InspectAgent(ctx context.Context, target string) (*InspectAgentResult, error) {
	var out InspectAgentResult
	return &out, c.call(ctx, "agent.inspect", TargetRequest{Target: target}, &out)
}

// AgentAction forwards a ProxyActionRequest to a daemon-hosted agent session.
func (c *Client) AgentAction(ctx context.Context, target string, req agentproto.ProxyActionRequest) (*agentproto.ProxyActionResult, error) {
	var out AgentActionResult
	if err := c.call(ctx, "agent.action", AgentActionRequest{Target: target, Req: req}, &out); err != nil {
		return nil, err
	}
	return &out.Res, nil
}

// RenameAgent updates the display label of a daemon-hosted agent session.
func (c *Client) RenameAgent(ctx context.Context, target, label string) (*AgentInfo, error) {
	var out AgentInfo
	return &out, c.call(ctx, "agent.rename", RenameRequest{Target: target, Label: label}, &out)
}

// KillAgent permanently terminates and removes a daemon-hosted agent session.
func (c *Client) KillAgent(ctx context.Context, target string) error {
	return c.call(ctx, "agent.kill", TargetRequest{Target: target}, nil)
}

type daemonAgentProxy struct {
	cli     *Client
	agentID string
	conn    net.Conn
	once    sync.Once
}

func (p *daemonAgentProxy) Action(ctx context.Context, req agentproto.ProxyActionRequest) (*agentproto.ProxyActionResult, error) {
	return p.cli.AgentAction(ctx, p.agentID, req)
}

func (p *daemonAgentProxy) CloseStream() error {
	var err error
	p.once.Do(func() {
		if p.conn != nil {
			err = p.conn.Close()
		}
	})
	return err
}

// AttachAgent attaches to a daemon-hosted native structured agent session.
// Closing the returned *agentproto.Session ONLY detaches the client socket and
// leaves the daemon-hosted agent running.
func (c *Client) AttachAgent(ctx context.Context, agentID string) (*agentproto.Session, *AgentInfo, error) {
	conn, br, resp, err := c.openModeConn(ctx, handshakeReq{
		Token:   c.token,
		Mode:    "agent_attach",
		AgentID: agentID,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("agent_attach %s: %w", agentID, err)
	}

	var initialSnap agentproto.Snapshot
	hasInitial := false
	// Read initial snapshot frame pushed immediately after handshake.
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	typ, payload, rerr := readFrame(br)
	_ = conn.SetReadDeadline(time.Time{})
	if rerr == nil && typ == frameSnapshot {
		if json.Unmarshal(payload, &initialSnap) == nil {
			hasInitial = true
		}
	}
	if !hasInitial {
		if insp, ierr := c.InspectAgent(ctx, agentID); ierr == nil && insp != nil {
			initialSnap = insp.Snapshot
			if resp.Agent == nil {
				cp := insp.Info
				resp.Agent = &cp
			}
		} else if rerr != nil {
			_ = conn.Close()
			return nil, nil, fmt.Errorf("agent_attach %s initial snapshot: %w", agentID, rerr)
		}
	}

	proxy := &daemonAgentProxy{
		cli:     c,
		agentID: agentID,
		conn:    conn,
	}
	sess := agentproto.NewProxySession(initialSnap, proxy)

	go func() {
		defer proxy.CloseStream()
		for {
			ftyp, fpayload, err := readFrame(br)
			if err != nil {
				sess.MarkRemoteDisconnected(err.Error())
				return
			}
			switch ftyp {
			case frameSnapshot:
				var snap agentproto.Snapshot
				if json.Unmarshal(fpayload, &snap) == nil {
					sess.ApplyRemoteSnapshot(snap)
				}
			case frameExited:
				sess.MarkRemoteExited(string(fpayload))
				return
			}
		}
	}()

	return sess, resp.Agent, nil
}
