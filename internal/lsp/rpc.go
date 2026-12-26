package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Standard JSON-RPC 2.0 & LSP error codes.
const (
	ErrCodeParseError           = -32700
	ErrCodeInvalidRequest       = -32600
	ErrCodeMethodNotFound       = -32601
	ErrCodeInvalidParams        = -32602
	ErrCodeInternalError        = -32603
	ErrCodeServerNotInitialized = -32002
	ErrCodeRequestFailed        = -32803
	ErrCodeServerCancelled      = -32802
	ErrCodeContentModified      = -32801
	ErrCodeRequestCancelled     = -32800
)

// ErrConnClosed is returned when an RPC call cannot complete because the
// underlying JSON-RPC connection closed.
var ErrConnClosed = errors.New("lsp: json-rpc connection closed")

const maxRPCMessageBytes = 256 << 20 // 256 MiB safety cap

// RPCError represents a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("lsp rpc error %d: %s", e.Code, e.Message)
}

// RPCHandler handles incoming server->client JSON-RPC requests and notifications.
type RPCHandler interface {
	HandleRequest(ctx context.Context, method string, params json.RawMessage) (any, error)
	HandleNotification(method string, params json.RawMessage)
}

// RPCHandlerFuncs adapts functions into an RPCHandler.
type RPCHandlerFuncs struct {
	OnRequest      func(ctx context.Context, method string, params json.RawMessage) (any, error)
	OnNotification func(method string, params json.RawMessage)
}

func (h RPCHandlerFuncs) HandleRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if h.OnRequest == nil {
		return nil, &RPCError{Code: ErrCodeMethodNotFound, Message: "method not found: " + method}
	}
	return h.OnRequest(ctx, method, params)
}

func (h RPCHandlerFuncs) HandleNotification(method string, params json.RawMessage) {
	if h.OnNotification != nil {
		h.OnNotification(method, params)
	}
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type rpcOutboundRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcOutboundNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcOutboundResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type rpcResponse struct {
	result json.RawMessage
	err    error
}

type queuedNotification struct {
	method string
	params json.RawMessage
}

// Conn implements concurrent JSON-RPC 2.0 multiplexing with LSP Content-Length
// framing over any io.ReadWriteCloser.
type Conn struct {
	rwc     io.ReadWriteCloser
	reader  *bufio.Reader
	handler RPCHandler

	writeMu sync.Mutex

	nextID    atomic.Int64
	pendingMu sync.Mutex
	pending   map[int64]chan rpcResponse
	closed    bool

	incomingMu     sync.Mutex
	incomingCancel map[string]context.CancelFunc

	notifMu    sync.Mutex
	notifQueue []queuedNotification
	notifWake  chan struct{}
	notifStop  chan struct{}
	notifDone  chan struct{}

	connCtx    context.Context
	connCancel context.CancelFunc

	startOnce sync.Once
	closeOnce sync.Once
	done      chan struct{}
	errMu     sync.RWMutex
	closeErr  error
}

// NewConn creates a new JSON-RPC 2.0 connection over rwc. Call Start to begin
// reading incoming frames.
func NewConn(rwc io.ReadWriteCloser, handler RPCHandler) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	return &Conn{
		rwc:            rwc,
		reader:         bufio.NewReaderSize(rwc, 64*1024),
		handler:        handler,
		pending:        make(map[int64]chan rpcResponse),
		incomingCancel: make(map[string]context.CancelFunc),
		notifWake:      make(chan struct{}, 1),
		notifStop:      make(chan struct{}),
		notifDone:      make(chan struct{}),
		connCtx:        ctx,
		connCancel:     cancel,
		done:           make(chan struct{}),
	}
}

// Start launches the background read loop and ordered notification dispatcher.
func (c *Conn) Start() {
	c.startOnce.Do(func() {
		go c.notifLoop()
		go c.readLoop()
	})
}

// Done is closed when the read loop exits.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err returns the read error that terminated the connection, if any.
func (c *Conn) Err() error {
	c.errMu.RLock()
	defer c.errMu.RUnlock()
	return c.closeErr
}

// Close closes the underlying stream and wakes all pending calls.
func (c *Conn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.connCancel()
		err = c.rwc.Close()
		c.failAllPending(ErrConnClosed)
	})
	return err
}

// Call sends a JSON-RPC request and waits for the matching response, honoring
// ctx cancellation (sending $/cancelRequest when ctx expires).
func (c *Conn) Call(ctx context.Context, method string, params any, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := c.nextID.Add(1)
	ch := make(chan rpcResponse, 1)

	c.pendingMu.Lock()
	if c.closed {
		c.pendingMu.Unlock()
		return ErrConnClosed
	}
	c.pending[id] = ch
	c.pendingMu.Unlock()

	req := rpcOutboundRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}
	payload, err := json.Marshal(req)
	if err != nil {
		c.removePending(id)
		return fmt.Errorf("lsp: marshal %s params: %w", method, err)
	}
	if err := c.writeFrame(payload); err != nil {
		c.removePending(id)
		return err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			if cerr := c.Err(); cerr != nil {
				return cerr
			}
			return ErrConnClosed
		}
		if resp.err != nil {
			return resp.err
		}
		if result != nil && len(resp.result) > 0 && !bytes.Equal(bytes.TrimSpace(resp.result), []byte("null")) {
			if err := json.Unmarshal(resp.result, result); err != nil {
				return fmt.Errorf("lsp: unmarshal %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.removePending(id)
		// Send $/cancelRequest asynchronously so a wedged server never blocks
		// cancellation from returning promptly.
		go func() {
			_ = c.Notify("$/cancelRequest", map[string]any{"id": id})
		}()
		return ctx.Err()
	case <-c.done:
		c.removePending(id)
		if cerr := c.Err(); cerr != nil {
			return cerr
		}
		return ErrConnClosed
	}
}

// Notify sends a JSON-RPC notification (no id, no response expected).
func (c *Conn) Notify(method string, params any) error {
	c.pendingMu.Lock()
	closed := c.closed
	c.pendingMu.Unlock()
	if closed {
		return ErrConnClosed
	}

	notif := rpcOutboundNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}
	payload, err := json.Marshal(notif)
	if err != nil {
		return fmt.Errorf("lsp: marshal notification %s: %w", method, err)
	}
	return c.writeFrame(payload)
}

func (c *Conn) removePending(id int64) {
	c.pendingMu.Lock()
	delete(c.pending, id)
	c.pendingMu.Unlock()
}

func (c *Conn) failAllPending(err error) {
	c.pendingMu.Lock()
	if c.closed {
		c.pendingMu.Unlock()
		return
	}
	c.closed = true
	pending := c.pending
	c.pending = make(map[int64]chan rpcResponse)
	c.pendingMu.Unlock()

	for _, ch := range pending {
		select {
		case ch <- rpcResponse{err: err}:
		default:
		}
		close(ch)
	}
}

func (c *Conn) writeFrame(payload []byte) error {
	var buf bytes.Buffer
	buf.Grow(len(payload) + 32)
	fmt.Fprintf(&buf, "Content-Length: %d\r\n\r\n", len(payload))
	buf.Write(payload)

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err := c.rwc.Write(buf.Bytes())
	return err
}

func (c *Conn) readLoop() {
	defer func() {
		c.connCancel()
		c.failAllPending(ErrConnClosed)
		close(c.notifStop)
		<-c.notifDone
		close(c.done)
	}()

	for {
		payload, err := ReadRPCMessage(c.reader)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				c.errMu.Lock()
				c.closeErr = err
				c.errMu.Unlock()
			}
			return
		}
		c.dispatchRaw(payload)
	}
}

func (c *Conn) dispatchRaw(payload []byte) {
	var env rpcEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return
	}

	hasID := len(env.ID) > 0 && !bytes.Equal(bytes.TrimSpace(env.ID), []byte("null"))
	if env.Method != "" {
		if hasID {
			c.dispatchRequest(env.ID, env.Method, env.Params)
		} else {
			c.dispatchNotification(env.Method, env.Params)
		}
		return
	}

	// Response to one of our outgoing requests.
	if hasID {
		id, err := parseNumericID(env.ID)
		if err != nil {
			return
		}
		c.pendingMu.Lock()
		ch, ok := c.pending[id]
		if ok {
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
		if !ok {
			return
		}
		var resp rpcResponse
		if env.Error != nil {
			resp.err = env.Error
		} else {
			resp.result = env.Result
		}
		ch <- resp
	}
}

func (c *Conn) dispatchRequest(rawID json.RawMessage, method string, params json.RawMessage) {
	idKey := canonicalIDKey(rawID)
	reqCtx, cancel := context.WithCancel(c.connCtx)

	c.incomingMu.Lock()
	c.incomingCancel[idKey] = cancel
	c.incomingMu.Unlock()

	go func() {
		defer func() {
			cancel()
			c.incomingMu.Lock()
			delete(c.incomingCancel, idKey)
			c.incomingMu.Unlock()
		}()

		var (
			res any
			err error
		)
		if c.handler == nil {
			err = &RPCError{Code: ErrCodeMethodNotFound, Message: "method not found: " + method}
		} else {
			res, err = c.handler.HandleRequest(reqCtx, method, params)
		}

		// Build JSON-RPC 2.0 response explicitly preserving null result when
		// res == nil and err == nil.
		var payload []byte
		if err != nil {
			var rpcErr *RPCError
			if !errors.As(err, &rpcErr) {
				if errors.Is(err, context.Canceled) {
					rpcErr = &RPCError{Code: ErrCodeRequestCancelled, Message: "request cancelled"}
				} else {
					rpcErr = &RPCError{Code: ErrCodeInternalError, Message: err.Error()}
				}
			}
			payload, _ = json.Marshal(rpcOutboundResponse{
				JSONRPC: "2.0",
				ID:      rawID,
				Error:   rpcErr,
			})
		} else {
			// Ensure "result": null is present when res == nil per JSON-RPC 2.0 spec.
			resJSON, merr := json.Marshal(res)
			if merr != nil {
				payload, _ = json.Marshal(rpcOutboundResponse{
					JSONRPC: "2.0",
					ID:      rawID,
					Error:   &RPCError{Code: ErrCodeInternalError, Message: merr.Error()},
				})
			} else {
				respObj := struct {
					JSONRPC string          `json:"jsonrpc"`
					ID      json.RawMessage `json:"id"`
					Result  json.RawMessage `json:"result"`
				}{
					JSONRPC: "2.0",
					ID:      rawID,
					Result:  resJSON,
				}
				payload, _ = json.Marshal(respObj)
			}
		}
		if len(payload) > 0 {
			_ = c.writeFrame(payload)
		}
	}()
}

func (c *Conn) dispatchNotification(method string, params json.RawMessage) {
	if method == "$/cancelRequest" {
		var p struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err == nil && len(p.ID) > 0 {
			idKey := canonicalIDKey(p.ID)
			c.incomingMu.Lock()
			cancel := c.incomingCancel[idKey]
			c.incomingMu.Unlock()
			if cancel != nil {
				cancel()
			}
		}
		return
	}

	if c.handler == nil {
		return
	}
	c.notifMu.Lock()
	c.notifQueue = append(c.notifQueue, queuedNotification{method: method, params: params})
	c.notifMu.Unlock()
	select {
	case c.notifWake <- struct{}{}:
	default:
	}
}

func (c *Conn) notifLoop() {
	defer close(c.notifDone)
	for {
		c.notifMu.Lock()
		if len(c.notifQueue) == 0 {
			c.notifMu.Unlock()
			select {
			case <-c.notifWake:
				continue
			case <-c.notifStop:
				// Drain any final queued notifications before exiting.
				c.drainNotifications()
				return
			}
		}
		batch := c.notifQueue
		c.notifQueue = nil
		c.notifMu.Unlock()

		for _, item := range batch {
			c.handler.HandleNotification(item.method, item.params)
		}
	}
}

func (c *Conn) drainNotifications() {
	c.notifMu.Lock()
	batch := c.notifQueue
	c.notifQueue = nil
	c.notifMu.Unlock()
	for _, item := range batch {
		c.handler.HandleNotification(item.method, item.params)
	}
}

// ReadRPCMessage reads one Content-Length framed JSON-RPC message from r.
func ReadRPCMessage(r *bufio.Reader) ([]byte, error) {
	contentLen := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			if contentLen < 0 {
				// Ignore stray blank lines before headers if any, or error?
				// Per LSP spec headers precede empty line; tolerate leading empty lines.
				continue
			}
			break
		}
		key, val, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || n < 0 || n > maxRPCMessageBytes {
				return nil, fmt.Errorf("lsp: invalid Content-Length %q", val)
			}
			contentLen = n
		}
	}
	if contentLen < 0 {
		return nil, errors.New("lsp: missing Content-Length header")
	}
	body := make([]byte, contentLen)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

// WriteRPCMessage writes one Content-Length framed JSON-RPC message to w.
func WriteRPCMessage(w io.Writer, payload []byte) error {
	var buf bytes.Buffer
	buf.Grow(len(payload) + 32)
	fmt.Fprintf(&buf, "Content-Length: %d\r\n\r\n", len(payload))
	buf.Write(payload)
	_, err := w.Write(buf.Bytes())
	return err
}

func parseNumericID(raw json.RawMessage) (int64, error) {
	trimmed := strings.TrimSpace(string(raw))
	if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return n, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strconv.ParseInt(s, 10, 64)
	}
	return 0, fmt.Errorf("lsp: non-numeric response id %s", trimmed)
}

func canonicalIDKey(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) >= 2 && trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return "s:" + s
		}
	}
	return "n:" + trimmed
}
