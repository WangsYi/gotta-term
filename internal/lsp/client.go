package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gotta/internal/config"
)

// ServerState represents the health/lifecycle state of an LSP server client.
type ServerState int

const (
	StateStopped ServerState = iota
	StateStarting
	StateReady
	StateIndexing
	StateError
	StateMissing
)

func (s ServerState) String() string {
	switch s {
	case StateStopped:
		return "stopped"
	case StateStarting:
		return "starting"
	case StateReady:
		return "ready"
	case StateIndexing:
		return "indexing"
	case StateError:
		return "error"
	case StateMissing:
		return "missing"
	default:
		return "unknown"
	}
}

// ProgressInfo tracks one active WorkDoneProgress token.
type ProgressInfo struct {
	Token      string
	Title      string
	Message    string
	Percentage *int
	seq        uint64
}

// ClientStatus is a snapshot of a client's current health and progress state.
type ClientStatus struct {
	ServerID    string
	ServerName  string
	RootPath    string
	State       ServerState
	Message     string
	Percent     *int
	Error       string
	InstallHint string
}

// PostInitFunc is an optional hook invoked immediately after initialize +
// initialized succeed (e.g. Roslyn solution/open or project/open).
type PostInitFunc func(ctx context.Context, c *Client) error

// ClientOptions configures a single LSP Client instance.
type ClientOptions struct {
	ServerID         string
	ServerName       string
	RootPath         string
	WorkspaceFolders []WorkspaceFolder
	InstallHint      string
	Launch           LaunchConfig
	TransportFactory TransportFactory
	InitOptions      any
	Settings         map[string]any
	PostInit         PostInitFunc

	OnDiagnostics func(uri string, version *int, diags []Diagnostic)
	OnStatus      func(status ClientStatus)
	OnLog         func(level MessageType, msg string)
	OnShowMessage func(level MessageType, msg string)
	OnApplyEdit   func(ctx context.Context, params ApplyWorkspaceEditParams) ApplyWorkspaceEditResult
	OnExit        func(err error)
}

type openDocState struct {
	uri        string
	languageID string
	version    int
	text       string
}

// Client is a full LSP 3.17 client managing one language server instance for a
// workspace root.
type Client struct {
	opts ClientOptions

	mu            sync.RWMutex
	transport     Transport
	conn          *Conn
	state         ServerState
	lastErr       string
	caps          ServerCapabilities
	serverInfo    *ServerInfo
	settings      map[string]any
	openDocs      map[string]*openDocState // key: NormalizeURI(uri)
	diagnostics   map[string][]Diagnostic  // key: NormalizeURI(uri)
	diagOrigURI   map[string]string        // key: NormalizeURI(uri) -> original URI
	progress      map[string]*ProgressInfo
	progressSeq   uint64
	registrations map[string]Registration
	stderrTail    []string
	stderrDone    chan struct{}
	shuttingDown  bool
	exitNotified  bool
}

// NewClient constructs an unstarted LSP client. Call Start(ctx) to launch and
// initialize the language server.
func NewClient(opts ClientOptions) *Client {
	if opts.TransportFactory == nil {
		opts.TransportFactory = LocalTransportFactory{}
	}
	if opts.ServerName == "" {
		opts.ServerName = opts.ServerID
	}
	settingsCopy := cloneMapAny(opts.Settings)
	if settingsCopy == nil {
		settingsCopy = make(map[string]any)
	}
	return &Client{
		opts:          opts,
		state:         StateStopped,
		settings:      settingsCopy,
		openDocs:      make(map[string]*openDocState),
		diagnostics:   make(map[string][]Diagnostic),
		diagOrigURI:   make(map[string]string),
		progress:      make(map[string]*ProgressInfo),
		registrations: make(map[string]Registration),
	}
}

// Start launches the server transport, completes the initialize/initialized
// handshake, sends initial configuration if provided, and runs any PostInit hook.
func (c *Client) Start(ctx context.Context) error {
	c.setState(StateStarting, "")

	launch := c.opts.Launch
	if launch.Dir == "" && c.opts.RootPath != "" {
		launch.Dir = c.opts.RootPath
	}
	tr, err := c.opts.TransportFactory.Start(ctx, launch)
	if err != nil {
		c.setState(StateError, err.Error())
		return err
	}

	conn := NewConn(tr, RPCHandlerFuncs{
		OnRequest:      c.handleServerRequest,
		OnNotification: c.handleServerNotification,
	})

	var stderrDone chan struct{}
	stderr := tr.Stderr()
	if stderr != nil {
		stderrDone = make(chan struct{})
	}

	c.mu.Lock()
	c.transport = tr
	c.conn = conn
	c.stderrTail = nil
	c.stderrDone = stderrDone
	c.shuttingDown = false
	c.exitNotified = false
	c.mu.Unlock()

	if stderr != nil {
		go c.drainStderr(stderr, stderrDone)
	}

	conn.Start()

	if err := c.initialize(ctx); err != nil {
		c.mu.Lock()
		c.shuttingDown = true
		c.mu.Unlock()
		_ = conn.Close()
		_ = tr.Close()
		c.waitStderrBrief(stderrDone)
		msg := err.Error()
		if tail := c.stderrSummary(); tail != "" {
			msg += ": " + tail
			err = fmt.Errorf("%w: %s", err, tail)
		}
		c.setState(StateError, msg)
		return err
	}

	// Send initial configuration if provided.
	c.mu.RLock()
	hasSettings := len(c.settings) > 0
	settingsSnap := cloneMapAny(c.settings)
	c.mu.RUnlock()
	if hasSettings {
		_ = c.DidChangeConfiguration(settingsSnap)
	}

	if c.opts.PostInit != nil {
		if err := c.opts.PostInit(ctx, c); err != nil {
			c.mu.Lock()
			c.shuttingDown = true
			c.mu.Unlock()
			_ = conn.Close()
			_ = tr.Close()
			c.waitStderrBrief(stderrDone)
			msg := err.Error()
			if tail := c.stderrSummary(); tail != "" {
				msg += ": " + tail
				err = fmt.Errorf("%w: %s", err, tail)
			}
			c.setState(StateError, msg)
			return err
		}
	}

	c.mu.Lock()
	if len(c.progress) > 0 {
		c.state = StateIndexing
	} else {
		c.state = StateReady
	}
	c.lastErr = ""
	status := c.statusLocked()
	c.mu.Unlock()
	c.emitStatus(status)

	go c.watchExit(conn, tr)
	return nil
}

func (c *Client) initialize(ctx context.Context) error {
	pid := os.Getpid()
	folders := c.workspaceFolders()
	rootURI := PathToURI(c.opts.RootPath)
	params := InitializeParams{
		ProcessID: &pid,
		ClientInfo: &ClientInfo{
			Name:    "Gotta",
			Version: config.CurrentVersion(),
		},
		RootPath:              c.opts.RootPath,
		RootURI:               rootURI,
		InitializationOptions: c.opts.InitOptions,
		Capabilities:          DefaultClientCapabilities(),
		WorkspaceFolders:      folders,
	}

	var res InitializeResult
	if err := c.CallRaw(ctx, "initialize", params, &res); err != nil {
		return fmt.Errorf("lsp: initialize %s: %w", c.opts.ServerID, err)
	}

	c.mu.Lock()
	c.caps = res.Capabilities
	c.serverInfo = res.ServerInfo
	c.mu.Unlock()

	if err := c.NotifyRaw("initialized", struct{}{}); err != nil {
		return fmt.Errorf("lsp: initialized %s: %w", c.opts.ServerID, err)
	}
	return nil
}

func (c *Client) watchExit(conn *Conn, tr Transport) {
	<-conn.Done()
	_ = tr.Close()
	waitErr := tr.Wait()
	rpcErr := conn.Err()

	c.mu.Lock()
	stderrDone := c.stderrDone
	shutting := c.shuttingDown
	alreadyNotified := c.exitNotified
	c.exitNotified = true
	if shutting {
		c.state = StateStopped
		c.progress = make(map[string]*ProgressInfo)
		status := c.statusLocked()
		c.mu.Unlock()
		c.emitStatus(status)
		return
	}
	c.mu.Unlock()

	c.waitStderrBrief(stderrDone)

	c.mu.Lock()
	exitErr := waitErr
	if exitErr == nil {
		exitErr = rpcErr
	}
	if exitErr == nil {
		exitErr = errors.New("language server exited unexpectedly")
	}
	if tail := c.stderrSummaryLocked(); tail != "" {
		exitErr = fmt.Errorf("%w: %s", exitErr, tail)
	}
	c.state = StateError
	c.lastErr = exitErr.Error()
	c.progress = make(map[string]*ProgressInfo)
	status := c.statusLocked()
	onExit := c.opts.OnExit
	c.mu.Unlock()

	c.emitStatus(status)
	if !alreadyNotified && onExit != nil {
		onExit(exitErr)
	}
}

func (c *Client) waitStderrBrief(done chan struct{}) {
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(30 * time.Millisecond):
	}
}

func (c *Client) drainStderr(r interface{ Read([]byte) (int, error) }, done chan struct{}) {
	if done != nil {
		defer close(done)
	}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 16*1024), 512*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		c.mu.Lock()
		c.stderrTail = append(c.stderrTail, line)
		if len(c.stderrTail) > 6 {
			c.stderrTail = append([]string(nil), c.stderrTail[len(c.stderrTail)-6:]...)
		}
		c.mu.Unlock()
		if c.opts.OnLog != nil {
			c.opts.OnLog(MessageLog, line)
		}
	}
}

func (c *Client) stderrSummary() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stderrSummaryLocked()
}

func (c *Client) stderrSummaryLocked() string {
	if len(c.stderrTail) == 0 {
		return ""
	}
	start := 0
	if len(c.stderrTail) > 3 {
		start = len(c.stderrTail) - 3
	}
	s := strings.Join(c.stderrTail[start:], " | ")
	runes := []rune(s)
	if len(runes) > 280 {
		s = string(runes[:279]) + "…"
	}
	return s
}

// Shutdown performs a graceful LSP shutdown/exit handshake and closes the
// transport.
func (c *Client) Shutdown(ctx context.Context) error {
	c.mu.Lock()
	if c.shuttingDown && c.conn == nil && c.transport == nil {
		c.mu.Unlock()
		return nil
	}
	c.shuttingDown = true
	conn := c.conn
	tr := c.transport
	c.conn = nil
	c.transport = nil
	c.progress = make(map[string]*ProgressInfo)
	c.mu.Unlock()

	if conn != nil {
		shutCtx := ctx
		var cancel context.CancelFunc
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			shutCtx, cancel = context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
		}
		_ = conn.Call(shutCtx, "shutdown", nil, nil)
		_ = conn.Notify("exit", nil)
		_ = conn.Close()
	}
	if tr != nil {
		_ = tr.Close()
	}
	c.setState(StateStopped, "")
	return nil
}

// CallRaw invokes an arbitrary JSON-RPC method on the active server.
func (c *Client) CallRaw(ctx context.Context, method string, params any, result any) error {
	c.mu.RLock()
	conn := c.conn
	c.mu.RUnlock()
	if conn == nil {
		return ErrConnClosed
	}
	return conn.Call(ctx, method, params, result)
}

// NotifyRaw sends an arbitrary JSON-RPC notification to the active server.
func (c *Client) NotifyRaw(method string, params any) error {
	c.mu.RLock()
	conn := c.conn
	c.mu.RUnlock()
	if conn == nil {
		return ErrConnClosed
	}
	return conn.Notify(method, params)
}

// Capabilities returns a copy of the server's advertised capabilities.
func (c *Client) Capabilities() ServerCapabilities {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.caps
}

// ServerInfo returns the ServerInfo reported during initialize, if any.
func (c *Client) ServerInfo() *ServerInfo {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.serverInfo == nil {
		return nil
	}
	cp := *c.serverInfo
	return &cp
}

// HasOpenDoc reports whether uri has been sent to the server via didOpen.
func (c *Client) HasOpenDoc(uri string) bool {
	key := NormalizeURI(uri)
	c.mu.RLock()
	_, ok := c.openDocs[key]
	c.mu.RUnlock()
	return ok
}

// State returns the current ServerState.
func (c *Client) State() ServerState {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state
}

// Status returns a full status snapshot including active progress info.
func (c *Client) Status() ClientStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.statusLocked()
}

func (c *Client) statusLocked() ClientStatus {
	st := ClientStatus{
		ServerID:    c.opts.ServerID,
		ServerName:  c.opts.ServerName,
		RootPath:    c.opts.RootPath,
		State:       c.state,
		Error:       c.lastErr,
		InstallHint: c.opts.InstallHint,
	}
	// Pick most recently updated active progress item for display.
	var latest *ProgressInfo
	for _, p := range c.progress {
		if latest == nil || p.seq > latest.seq {
			latest = p
		}
	}
	if latest != nil {
		if latest.Title != "" && latest.Message != "" {
			st.Message = latest.Title + ": " + latest.Message
		} else if latest.Message != "" {
			st.Message = latest.Message
		} else {
			st.Message = latest.Title
		}
		if latest.Percentage != nil {
			v := *latest.Percentage
			st.Percent = &v
		}
	}
	return st
}

func (c *Client) setState(state ServerState, errMsg string) {
	c.mu.Lock()
	c.state = state
	c.lastErr = errMsg
	status := c.statusLocked()
	c.mu.Unlock()
	c.emitStatus(status)
}

func (c *Client) emitStatus(status ClientStatus) {
	if c.opts.OnStatus != nil {
		c.opts.OnStatus(status)
	}
}

func (c *Client) workspaceFolders() []WorkspaceFolder {
	if len(c.opts.WorkspaceFolders) > 0 {
		return append([]WorkspaceFolder(nil), c.opts.WorkspaceFolders...)
	}
	if c.opts.RootPath == "" {
		return nil
	}
	name := filepath.Base(c.opts.RootPath)
	if name == "" || name == "." {
		name = c.opts.RootPath
	}
	return []WorkspaceFolder{{
		URI:  PathToURI(c.opts.RootPath),
		Name: name,
	}}
}

// Diagnostics returns the latest cached diagnostics for a document URI or path.
func (c *Client) Diagnostics(uriOrPath string) []Diagnostic {
	uri := uriOrPath
	if uri != "" && !strings.Contains(uri, "://") {
		uri = PathToURI(uri)
	}
	key := NormalizeURI(uri)
	c.mu.RLock()
	diags := c.diagnostics[key]
	c.mu.RUnlock()
	if len(diags) == 0 {
		return nil
	}
	out := make([]Diagnostic, len(diags))
	copy(out, diags)
	return out
}

// AllDiagnostics returns a snapshot map of URI -> []Diagnostic across all
// documents reported by this server.
func (c *Client) AllDiagnostics() map[string][]Diagnostic {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string][]Diagnostic, len(c.diagnostics))
	for k, diags := range c.diagnostics {
		if len(diags) == 0 {
			continue
		}
		uri := c.diagOrigURI[k]
		if uri == "" {
			uri = k
		}
		cp := make([]Diagnostic, len(diags))
		copy(cp, diags)
		out[uri] = cp
	}
	return out
}

// ---------------------------------------------------------------------------
// Document & Workspace Lifecycle Notifications
// ---------------------------------------------------------------------------

// DidOpen notifies the server that a document has been opened.
func (c *Client) DidOpen(uri, languageID string, version int, text string) error {
	key := NormalizeURI(uri)
	c.mu.Lock()
	c.openDocs[key] = &openDocState{
		uri:        uri,
		languageID: languageID,
		version:    version,
		text:       text,
	}
	c.mu.Unlock()

	return c.NotifyRaw("textDocument/didOpen", DidOpenTextDocumentParams{
		TextDocument: TextDocumentItem{
			URI:        uri,
			LanguageID: languageID,
			Version:    version,
			Text:       text,
		},
	})
}

// DidChange notifies the server of document text edits, automatically using
// incremental or full sync according to the server's advertised SyncKind.
func (c *Client) DidChange(uri string, version int, newText string) error {
	key := NormalizeURI(uri)
	c.mu.Lock()
	syncKind := c.caps.SyncKind()
	doc, exists := c.openDocs[key]
	var oldText string
	if exists {
		oldText = doc.text
		doc.version = version
		doc.text = newText
	} else {
		c.openDocs[key] = &openDocState{uri: uri, version: version, text: newText}
	}
	c.mu.Unlock()

	if syncKind == SyncNone {
		return nil
	}

	var changes []TextDocumentContentChangeEvent
	if syncKind == SyncIncremental && exists {
		changes = []TextDocumentContentChangeEvent{ComputeIncrementalChange(oldText, newText)}
	} else {
		changes = []TextDocumentContentChangeEvent{{Text: newText}}
	}

	return c.NotifyRaw("textDocument/didChange", DidChangeTextDocumentParams{
		TextDocument: VersionedTextDocumentIdentifier{
			URI:     uri,
			Version: version,
		},
		ContentChanges: changes,
	})
}

// DidChangeContent sends explicit content change events while keeping the
// client's internal document snapshot updated with newFullText.
func (c *Client) DidChangeContent(uri string, version int, changes []TextDocumentContentChangeEvent, newFullText string) error {
	key := NormalizeURI(uri)
	c.mu.Lock()
	syncKind := c.caps.SyncKind()
	if doc, ok := c.openDocs[key]; ok {
		doc.version = version
		doc.text = newFullText
	} else {
		c.openDocs[key] = &openDocState{uri: uri, version: version, text: newFullText}
	}
	c.mu.Unlock()

	if syncKind == SyncNone {
		return nil
	}
	if syncKind == SyncFull {
		changes = []TextDocumentContentChangeEvent{{Text: newFullText}}
	}
	return c.NotifyRaw("textDocument/didChange", DidChangeTextDocumentParams{
		TextDocument: VersionedTextDocumentIdentifier{
			URI:     uri,
			Version: version,
		},
		ContentChanges: changes,
	})
}

// DidSave notifies the server that a document was saved. Text is included only
// when text != nil and the server requested includeText (or sync save allows it).
func (c *Client) DidSave(uri string, text *string) error {
	c.mu.RLock()
	includeText := c.caps.TextDocumentSync != nil &&
		c.caps.TextDocumentSync.Save != nil &&
		c.caps.TextDocumentSync.Save.IncludeText
	c.mu.RUnlock()

	params := DidSaveTextDocumentParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
	}
	if includeText && text != nil {
		params.Text = text
	}
	return c.NotifyRaw("textDocument/didSave", params)
}

// DidClose notifies the server that a document was closed.
func (c *Client) DidClose(uri string) error {
	key := NormalizeURI(uri)
	c.mu.Lock()
	delete(c.openDocs, key)
	c.mu.Unlock()

	return c.NotifyRaw("textDocument/didClose", DidCloseTextDocumentParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
	})
}

// DidChangeWatchedFiles notifies the server of filesystem changes.
func (c *Client) DidChangeWatchedFiles(changes []FileEvent) error {
	if len(changes) == 0 {
		return nil
	}
	return c.NotifyRaw("workspace/didChangeWatchedFiles", DidChangeWatchedFilesParams{
		Changes: changes,
	})
}

// DidChangeConfiguration updates stored settings (used for workspace/configuration)
// and sends workspace/didChangeConfiguration to the server.
func (c *Client) DidChangeConfiguration(settings any) error {
	if m, ok := settings.(map[string]any); ok {
		c.mu.Lock()
		c.settings = cloneMapAny(m)
		c.mu.Unlock()
	}
	return c.NotifyRaw("workspace/didChangeConfiguration", DidChangeConfigurationParams{
		Settings: settings,
	})
}

// ---------------------------------------------------------------------------
// LSP 3.17 Language Intelligence Requests
// ---------------------------------------------------------------------------

// Completion requests completion items at pos. Handles both []CompletionItem
// and CompletionList server responses.
func (c *Client) Completion(ctx context.Context, uri string, pos Position, trigger *CompletionContext) (*CompletionList, error) {
	params := CompletionParams{
		TextDocumentPositionParams: TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     pos,
		},
		Context: trigger,
	}
	var raw json.RawMessage
	if err := c.CallRaw(ctx, "textDocument/completion", params, &raw); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return &CompletionList{}, nil
	}
	if trimmed[0] == '[' {
		var items []CompletionItem
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, fmt.Errorf("lsp: decode completion items: %w", err)
		}
		return &CompletionList{Items: items}, nil
	}
	var list CompletionList
	if err := json.Unmarshal(trimmed, &list); err != nil {
		return nil, fmt.Errorf("lsp: decode completion list: %w", err)
	}
	return &list, nil
}

// ResolveCompletion requests additional detail/documentation for a CompletionItem.
func (c *Client) ResolveCompletion(ctx context.Context, item CompletionItem) (*CompletionItem, error) {
	var resolved CompletionItem
	if err := c.CallRaw(ctx, "completionItem/resolve", item, &resolved); err != nil {
		return nil, err
	}
	return &resolved, nil
}

// Hover requests hover documentation at pos.
func (c *Client) Hover(ctx context.Context, uri string, pos Position) (*Hover, error) {
	params := TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     pos,
	}
	var raw json.RawMessage
	if err := c.CallRaw(ctx, "textDocument/hover", params, &raw); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var h Hover
	if err := json.Unmarshal(trimmed, &h); err != nil {
		return nil, fmt.Errorf("lsp: decode hover: %w", err)
	}
	return &h, nil
}

// Definition resolves go-to-definition targets at pos.
func (c *Client) Definition(ctx context.Context, uri string, pos Position) ([]Location, error) {
	return c.locationRequest(ctx, "textDocument/definition", uri, pos)
}

// TypeDefinition resolves go-to-type-definition targets at pos.
func (c *Client) TypeDefinition(ctx context.Context, uri string, pos Position) ([]Location, error) {
	return c.locationRequest(ctx, "textDocument/typeDefinition", uri, pos)
}

// Implementation resolves go-to-implementation targets at pos.
func (c *Client) Implementation(ctx context.Context, uri string, pos Position) ([]Location, error) {
	return c.locationRequest(ctx, "textDocument/implementation", uri, pos)
}

func (c *Client) locationRequest(ctx context.Context, method, uri string, pos Position) ([]Location, error) {
	params := TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     pos,
	}
	var raw json.RawMessage
	if err := c.CallRaw(ctx, method, params, &raw); err != nil {
		return nil, err
	}
	return decodeLocations(raw)
}

func decodeLocations(raw json.RawMessage) ([]Location, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '{' {
		var loc Location
		if err := json.Unmarshal(trimmed, &loc); err != nil {
			return nil, err
		}
		if loc.URI == "" {
			return nil, nil
		}
		return []Location{loc}, nil
	}
	if trimmed[0] == '[' {
		var elems []json.RawMessage
		if err := json.Unmarshal(trimmed, &elems); err != nil {
			return nil, err
		}
		out := make([]Location, 0, len(elems))
		for _, el := range elems {
			var probe struct {
				URI       string `json:"uri"`
				TargetURI string `json:"targetUri"`
			}
			if err := json.Unmarshal(el, &probe); err != nil {
				continue
			}
			if probe.TargetURI != "" {
				var link LocationLink
				if err := json.Unmarshal(el, &link); err == nil {
					rng := link.TargetSelectionRange
					if rng == (Range{}) {
						rng = link.TargetRange
					}
					out = append(out, Location{URI: link.TargetURI, Range: rng})
				}
			} else if probe.URI != "" {
				var loc Location
				if err := json.Unmarshal(el, &loc); err == nil {
					out = append(out, loc)
				}
			}
		}
		return out, nil
	}
	return nil, nil
}

// References finds all references to the symbol at pos.
func (c *Client) References(ctx context.Context, uri string, pos Position, includeDecl bool) ([]Location, error) {
	params := ReferenceParams{
		TextDocumentPositionParams: TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     pos,
		},
		Context: ReferenceContext{IncludeDeclaration: includeDecl},
	}
	var locs []Location
	if err := c.CallRaw(ctx, "textDocument/references", params, &locs); err != nil {
		return nil, err
	}
	return locs, nil
}

// DocumentSymbols returns the hierarchical symbol tree for a document
// (automatically adapting legacy flat SymbolInformation arrays).
func (c *Client) DocumentSymbols(ctx context.Context, uri string) ([]DocumentSymbol, error) {
	params := DocumentSymbolParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
	}
	var raw json.RawMessage
	if err := c.CallRaw(ctx, "textDocument/documentSymbol", params, &raw); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(trimmed, &elems); err != nil {
		return nil, fmt.Errorf("lsp: decode document symbols: %w", err)
	}
	if len(elems) == 0 {
		return nil, nil
	}
	var probe struct {
		Location       *Location `json:"location"`
		SelectionRange *Range    `json:"selectionRange"`
	}
	_ = json.Unmarshal(elems[0], &probe)
	if probe.Location != nil && probe.SelectionRange == nil {
		var flat []SymbolInformation
		if err := json.Unmarshal(trimmed, &flat); err != nil {
			return nil, fmt.Errorf("lsp: decode symbol information: %w", err)
		}
		out := make([]DocumentSymbol, 0, len(flat))
		for _, si := range flat {
			out = append(out, DocumentSymbol{
				Name:           si.Name,
				Detail:         si.ContainerName,
				Kind:           si.Kind,
				Tags:           si.Tags,
				Deprecated:     si.Deprecated,
				Range:          si.Location.Range,
				SelectionRange: si.Location.Range,
			})
		}
		return out, nil
	}
	var syms []DocumentSymbol
	if err := json.Unmarshal(trimmed, &syms); err != nil {
		return nil, fmt.Errorf("lsp: decode document symbols: %w", err)
	}
	return syms, nil
}

// WorkspaceSymbols searches workspace-wide symbols matching query.
func (c *Client) WorkspaceSymbols(ctx context.Context, query string) ([]SymbolInformation, error) {
	var syms []SymbolInformation
	if err := c.CallRaw(ctx, "workspace/symbol", WorkspaceSymbolParams{Query: query}, &syms); err != nil {
		return nil, err
	}
	return syms, nil
}

// SignatureHelp requests callable parameter signatures at pos.
func (c *Client) SignatureHelp(ctx context.Context, uri string, pos Position, helpCtx *SignatureHelpContext) (*SignatureHelp, error) {
	params := SignatureHelpParams{
		TextDocumentPositionParams: TextDocumentPositionParams{
			TextDocument: TextDocumentIdentifier{URI: uri},
			Position:     pos,
		},
		Context: helpCtx,
	}
	var raw json.RawMessage
	if err := c.CallRaw(ctx, "textDocument/signatureHelp", params, &raw); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var sh SignatureHelp
	if err := json.Unmarshal(trimmed, &sh); err != nil {
		return nil, fmt.Errorf("lsp: decode signature help: %w", err)
	}
	return &sh, nil
}

// PrepareRename validates whether the symbol at pos can be renamed and returns
// its range and placeholder text.
func (c *Client) PrepareRename(ctx context.Context, uri string, pos Position) (*PrepareRenameResult, error) {
	params := TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     pos,
	}
	var raw json.RawMessage
	if err := c.CallRaw(ctx, "textDocument/prepareRename", params, &raw); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var probe struct {
		Start           *Position `json:"start"`
		Range           *Range    `json:"range"`
		Placeholder     string    `json:"placeholder"`
		DefaultBehavior bool      `json:"defaultBehavior"`
	}
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		return nil, fmt.Errorf("lsp: decode prepareRename: %w", err)
	}
	if probe.Start != nil {
		var rng Range
		if err := json.Unmarshal(trimmed, &rng); err != nil {
			return nil, err
		}
		return &PrepareRenameResult{Range: rng}, nil
	}
	res := &PrepareRenameResult{
		Placeholder:     probe.Placeholder,
		DefaultBehavior: probe.DefaultBehavior,
	}
	if probe.Range != nil {
		res.Range = *probe.Range
	}
	return res, nil
}

// Rename computes a WorkspaceEdit renaming the symbol at pos to newName.
func (c *Client) Rename(ctx context.Context, uri string, pos Position, newName string) (*WorkspaceEdit, error) {
	params := RenameParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     pos,
		NewName:      newName,
	}
	var raw json.RawMessage
	if err := c.CallRaw(ctx, "textDocument/rename", params, &raw); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var we WorkspaceEdit
	if err := json.Unmarshal(trimmed, &we); err != nil {
		return nil, fmt.Errorf("lsp: decode rename WorkspaceEdit: %w", err)
	}
	return &we, nil
}

// CodeAction requests quick fixes and refactorings for rng. Automatically
// normalizes servers returning bare Command objects into CodeAction items.
func (c *Client) CodeAction(ctx context.Context, uri string, rng Range, diags []Diagnostic, only []string) ([]CodeAction, error) {
	if diags == nil {
		diags = []Diagnostic{}
	}
	params := CodeActionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Range:        rng,
		Context: CodeActionContext{
			Diagnostics: diags,
			Only:        only,
		},
	}
	var raw json.RawMessage
	if err := c.CallRaw(ctx, "textDocument/codeAction", params, &raw); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(trimmed, &elems); err != nil {
		return nil, fmt.Errorf("lsp: decode code actions: %w", err)
	}
	out := make([]CodeAction, 0, len(elems))
	for _, el := range elems {
		// Distinguish bare Command (command is string) from CodeAction (command is object or absent).
		var probe struct {
			Command json.RawMessage `json:"command"`
		}
		_ = json.Unmarshal(el, &probe)
		cmdTrim := bytes.TrimSpace(probe.Command)
		if len(cmdTrim) > 0 && cmdTrim[0] == '"' {
			var cmd Command
			if err := json.Unmarshal(el, &cmd); err == nil {
				out = append(out, CodeAction{
					Title:   cmd.Title,
					Command: &cmd,
				})
			}
			continue
		}
		var ca CodeAction
		if err := json.Unmarshal(el, &ca); err == nil {
			out = append(out, ca)
		}
	}
	return out, nil
}

// ExecuteCommand executes a server-registered workspace command.
func (c *Client) ExecuteCommand(ctx context.Context, command string, args []any) (any, error) {
	var res any
	err := c.CallRaw(ctx, "workspace/executeCommand", ExecuteCommandParams{
		Command:   command,
		Arguments: args,
	}, &res)
	return res, err
}

// Formatting requests whole-document formatting edits.
func (c *Client) Formatting(ctx context.Context, uri string, opts FormattingOptions) ([]TextEdit, error) {
	if opts.TabSize <= 0 {
		opts.TabSize = 4
	}
	var edits []TextEdit
	err := c.CallRaw(ctx, "textDocument/formatting", DocumentFormattingParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Options:      opts,
	}, &edits)
	return edits, err
}

// RangeFormatting requests formatting edits for a specific range.
func (c *Client) RangeFormatting(ctx context.Context, uri string, rng Range, opts FormattingOptions) ([]TextEdit, error) {
	if opts.TabSize <= 0 {
		opts.TabSize = 4
	}
	var edits []TextEdit
	err := c.CallRaw(ctx, "textDocument/rangeFormatting", DocumentRangeFormattingParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Range:        rng,
		Options:      opts,
	}, &edits)
	return edits, err
}

// InlayHints requests inline type and parameter hints for rng.
func (c *Client) InlayHints(ctx context.Context, uri string, rng Range) ([]InlayHint, error) {
	var hints []InlayHint
	err := c.CallRaw(ctx, "textDocument/inlayHint", InlayHintParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Range:        rng,
	}, &hints)
	return hints, err
}

// FoldingRanges requests collapsible folding ranges for uri.
func (c *Client) FoldingRanges(ctx context.Context, uri string) ([]FoldingRange, error) {
	var ranges []FoldingRange
	err := c.CallRaw(ctx, "textDocument/foldingRange", FoldingRangeParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
	}, &ranges)
	return ranges, err
}

// DocumentHighlights requests semantic same-symbol occurrence ranges at pos.
func (c *Client) DocumentHighlights(ctx context.Context, uri string, pos Position) ([]DocumentHighlight, error) {
	var highlights []DocumentHighlight
	err := c.CallRaw(ctx, "textDocument/documentHighlight", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     pos,
	}, &highlights)
	return highlights, err
}

// PrepareCallHierarchy resolves call hierarchy root item(s) at pos.
func (c *Client) PrepareCallHierarchy(ctx context.Context, uri string, pos Position) ([]CallHierarchyItem, error) {
	var items []CallHierarchyItem
	err := c.CallRaw(ctx, "textDocument/prepareCallHierarchy", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     pos,
	}, &items)
	return items, err
}

// IncomingCalls fetches callers invoking item.
func (c *Client) IncomingCalls(ctx context.Context, item CallHierarchyItem) ([]CallHierarchyIncomingCall, error) {
	var calls []CallHierarchyIncomingCall
	err := c.CallRaw(ctx, "callHierarchy/incomingCalls", CallHierarchyIncomingCallsParams{Item: item}, &calls)
	return calls, err
}

// OutgoingCalls fetches callees invoked by item.
func (c *Client) OutgoingCalls(ctx context.Context, item CallHierarchyItem) ([]CallHierarchyOutgoingCall, error) {
	var calls []CallHierarchyOutgoingCall
	err := c.CallRaw(ctx, "callHierarchy/outgoingCalls", CallHierarchyOutgoingCallsParams{Item: item}, &calls)
	return calls, err
}

// PrepareTypeHierarchy resolves type hierarchy root item(s) at pos.
func (c *Client) PrepareTypeHierarchy(ctx context.Context, uri string, pos Position) ([]TypeHierarchyItem, error) {
	var items []TypeHierarchyItem
	err := c.CallRaw(ctx, "textDocument/prepareTypeHierarchy", TextDocumentPositionParams{
		TextDocument: TextDocumentIdentifier{URI: uri},
		Position:     pos,
	}, &items)
	return items, err
}

// Supertypes fetches parent classes/interfaces of item.
func (c *Client) Supertypes(ctx context.Context, item TypeHierarchyItem) ([]TypeHierarchyItem, error) {
	var items []TypeHierarchyItem
	err := c.CallRaw(ctx, "typeHierarchy/supertypes", TypeHierarchySupertypesParams{Item: item}, &items)
	return items, err
}

// Subtypes fetches derived classes/implementations of item.
func (c *Client) Subtypes(ctx context.Context, item TypeHierarchyItem) ([]TypeHierarchyItem, error) {
	var items []TypeHierarchyItem
	err := c.CallRaw(ctx, "typeHierarchy/subtypes", TypeHierarchySubtypesParams{Item: item}, &items)
	return items, err
}

// PullDiagnostics performs an LSP 3.17 textDocument/diagnostic pull request
// (critical for servers such as Roslyn C# LS). When a full report is returned,
// cached diagnostics are updated and OnDiagnostics is invoked.
func (c *Client) PullDiagnostics(ctx context.Context, uri string, prevResultID string) (*DocumentDiagnosticReport, error) {
	c.mu.RLock()
	var identifier string
	if c.caps.DiagnosticProvider != nil {
		identifier = c.caps.DiagnosticProvider.Identifier
	}
	c.mu.RUnlock()

	params := DocumentDiagnosticParams{
		TextDocument:     TextDocumentIdentifier{URI: uri},
		Identifier:       identifier,
		PreviousResultID: prevResultID,
	}
	var report DocumentDiagnosticReport
	if err := c.CallRaw(ctx, "textDocument/diagnostic", params, &report); err != nil {
		return nil, err
	}
	if report.Kind == DiagnosticReportFull || (report.Kind == "" && report.Items != nil) {
		c.storeDiagnostics(uri, nil, report.Items)
	}
	return &report, nil
}

// ---------------------------------------------------------------------------
// Server -> Client Request & Notification Handlers
// ---------------------------------------------------------------------------

func (c *Client) handleServerRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "window/workDoneProgress/create":
		var p WorkDoneProgressCreateParams
		_ = json.Unmarshal(params, &p)
		return nil, nil

	case "client/registerCapability":
		var p RegistrationParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()}
		}
		c.registerCapabilities(p.Registrations)
		return nil, nil

	case "client/unregisterCapability":
		var p UnregistrationParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()}
		}
		c.mu.Lock()
		for _, u := range p.Unregistrations {
			delete(c.registrations, u.ID)
		}
		c.mu.Unlock()
		return nil, nil

	case "workspace/workspaceFolders":
		return c.workspaceFolders(), nil

	case "workspace/configuration":
		var p ConfigurationParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()}
		}
		c.mu.RLock()
		settings := c.settings
		out := make([]any, len(p.Items))
		for i, item := range p.Items {
			out[i] = lookupSettingSection(settings, item.Section)
		}
		c.mu.RUnlock()
		return out, nil

	case "workspace/applyEdit":
		var p ApplyWorkspaceEditParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: ErrCodeInvalidParams, Message: err.Error()}
		}
		if c.opts.OnApplyEdit != nil {
			return c.opts.OnApplyEdit(ctx, p), nil
		}
		return ApplyWorkspaceEditResult{
			Applied:       false,
			FailureReason: "client has no applyEdit handler configured",
		}, nil

	case "workspace/inlayHint/refresh", "workspace/diagnostic/refresh", "workspace/semanticTokens/refresh", "workspace/codeLens/refresh":
		return nil, nil

	case "window/showMessageRequest":
		return nil, nil

	default:
		return nil, &RPCError{Code: ErrCodeMethodNotFound, Message: "method not found: " + method}
	}
}

func (c *Client) registerCapabilities(regs []Registration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range regs {
		c.registrations[r.ID] = r
		switch r.Method {
		case "textDocument/diagnostic":
			var opts DiagnosticOptions
			if len(r.RegisterOptions) > 0 {
				_ = json.Unmarshal(r.RegisterOptions, &opts)
			}
			c.caps.DiagnosticProvider = &opts
		case "textDocument/inlayHint":
			c.caps.InlayHintProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/formatting":
			c.caps.DocumentFormattingProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/rangeFormatting":
			c.caps.DocumentRangeFormattingProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/foldingRange":
			c.caps.FoldingRangeProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/codeAction":
			c.caps.CodeActionProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/hover":
			c.caps.HoverProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/definition":
			c.caps.DefinitionProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/typeDefinition":
			c.caps.TypeDefinitionProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/implementation":
			c.caps.ImplementationProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/references":
			c.caps.ReferencesProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/rename":
			c.caps.RenameProvider.Enabled = true
			if len(r.RegisterOptions) > 0 {
				var opts struct {
					PrepareProvider bool `json:"prepareProvider"`
				}
				if json.Unmarshal(r.RegisterOptions, &opts) == nil {
					c.caps.RenameProvider.PrepareProvider = opts.PrepareProvider
				}
			}
		case "textDocument/signatureHelp":
			var opts SignatureHelpOptions
			if len(r.RegisterOptions) > 0 {
				_ = json.Unmarshal(r.RegisterOptions, &opts)
			}
			c.caps.SignatureHelpProvider = &opts
		case "workspace/symbol":
			c.caps.WorkspaceSymbolProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/documentHighlight":
			c.caps.DocumentHighlightProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/documentSymbol":
			c.caps.DocumentSymbolProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/prepareCallHierarchy":
			c.caps.CallHierarchyProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/prepareTypeHierarchy":
			c.caps.TypeHierarchyProvider = CapabilityFlag{Enabled: true, Raw: r.RegisterOptions}
		case "textDocument/completion":
			var opts CompletionOptions
			if len(r.RegisterOptions) > 0 {
				_ = json.Unmarshal(r.RegisterOptions, &opts)
			}
			c.caps.CompletionProvider = &opts
		}
	}
}

func (c *Client) handleServerNotification(method string, params json.RawMessage) {
	switch method {
	case "textDocument/publishDiagnostics":
		var p PublishDiagnosticsParams
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		c.storeDiagnostics(p.URI, p.Version, p.Diagnostics)

	case "$/progress":
		var p ProgressParams
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		c.handleProgress(p)

	case "window/showMessage":
		var p ShowMessageParams
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		if c.opts.OnShowMessage != nil {
			c.opts.OnShowMessage(p.Type, p.Message)
		}
		if c.opts.OnLog != nil {
			c.opts.OnLog(p.Type, p.Message)
		}

	case "window/logMessage":
		var p LogMessageParams
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		if c.opts.OnLog != nil {
			c.opts.OnLog(p.Type, p.Message)
		}

	case "workspace/projectInitializationComplete":
		c.mu.Lock()
		if c.state == StateIndexing || c.state == StateStarting {
			if len(c.progress) == 0 {
				c.state = StateReady
			}
		}
		status := c.statusLocked()
		c.mu.Unlock()
		c.emitStatus(status)
	}
}

func (c *Client) storeDiagnostics(uri string, version *int, diags []Diagnostic) {
	key := NormalizeURI(uri)
	cp := make([]Diagnostic, len(diags))
	copy(cp, diags)

	c.mu.Lock()
	if len(cp) == 0 {
		delete(c.diagnostics, key)
		delete(c.diagOrigURI, key)
	} else {
		c.diagnostics[key] = cp
		c.diagOrigURI[key] = uri
	}
	cb := c.opts.OnDiagnostics
	c.mu.Unlock()

	if cb != nil {
		cb(uri, version, cp)
	}
}

func (c *Client) handleProgress(p ProgressParams) {
	var val WorkDoneProgressValue
	if err := json.Unmarshal(p.Value, &val); err != nil {
		return
	}
	tok := fmt.Sprint(p.Token)

	c.mu.Lock()
	c.progressSeq++
	switch val.Kind {
	case "begin":
		var pct *int
		if val.Percentage != nil {
			v := *val.Percentage
			pct = &v
		}
		c.progress[tok] = &ProgressInfo{
			Token:      tok,
			Title:      val.Title,
			Message:    val.Message,
			Percentage: pct,
			seq:        c.progressSeq,
		}
		if c.state == StateReady {
			c.state = StateIndexing
		}
	case "report":
		info, ok := c.progress[tok]
		if !ok {
			info = &ProgressInfo{Token: tok}
			c.progress[tok] = info
		}
		if val.Message != "" {
			info.Message = val.Message
		}
		if val.Percentage != nil {
			v := *val.Percentage
			info.Percentage = &v
		}
		info.seq = c.progressSeq
		if c.state == StateReady {
			c.state = StateIndexing
		}
	case "end":
		delete(c.progress, tok)
		if len(c.progress) == 0 && c.state == StateIndexing {
			c.state = StateReady
		}
	default:
		c.mu.Unlock()
		return
	}
	status := c.statusLocked()
	c.mu.Unlock()
	c.emitStatus(status)
}

func lookupSettingSection(settings map[string]any, section string) any {
	if section == "" {
		if settings == nil {
			return map[string]any{}
		}
		return cloneMapAny(settings)
	}
	if settings == nil {
		return nil
	}
	if v, ok := settings[section]; ok {
		return cloneAny(v)
	}
	parts := strings.Split(section, ".")
	var cur any = settings
	for _, part := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		next, exists := m[part]
		if !exists {
			return nil
		}
		cur = next
	}
	return cloneAny(cur)
}

func cloneMapAny(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneAny(v)
	}
	return out
}

func cloneAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneMapAny(x)
	case []any:
		cp := make([]any, len(x))
		for i, elem := range x {
			cp[i] = cloneAny(elem)
		}
		return cp
	case []string:
		cp := make([]string, len(x))
		copy(cp, x)
		return cp
	default:
		return x
	}
}

func deepMergeMap(dst, src map[string]any) map[string]any {
	if dst == nil && src == nil {
		return nil
	}
	out := cloneMapAny(dst)
	if out == nil {
		out = make(map[string]any, len(src))
	}
	for k, v := range src {
		if srcMap, ok := v.(map[string]any); ok {
			if dstMap, ok := out[k].(map[string]any); ok {
				out[k] = deepMergeMap(dstMap, srcMap)
				continue
			}
		}
		out[k] = cloneAny(v)
	}
	return out
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
