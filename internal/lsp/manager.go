package lsp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrNoServerForFile is returned when no enabled language server in the
// Registry matches the requested file path.
var ErrNoServerForFile = errors.New("lsp: no language server registered for file")

// ErrManagerStopped is returned when operations are attempted after StopAll.
var ErrManagerStopped = errors.New("lsp: manager stopped")

// ServerMissingError indicates a matching language server was configured but
// its binary was not found on PATH or standard tool locations.
type ServerMissingError struct {
	ServerID    string
	ServerName  string
	InstallHint string
}

func (e *ServerMissingError) Error() string {
	if e.InstallHint != "" {
		return fmt.Sprintf("lsp: %s language server not found (install: %s)", e.ServerName, e.InstallHint)
	}
	return fmt.Sprintf("lsp: %s language server not found", e.ServerName)
}

// ServerStatus reports the live status of one (RootPath, ServerID) pool entry.
type ServerStatus struct {
	RootPath     string
	ServerID     string
	ServerName   string
	ActiveTarget string
	State        ServerState
	Message      string
	Percent      *int
	Error        string
	InstallHint  string
	Restarts     int
}

// ManagerOptions configures a multi-workspace LSP Manager.
type ManagerOptions struct {
	Registry         *Registry
	TransportFactory TransportFactory
	// DetectFunc optionally overrides server binary detection (useful for tests
	// or remote transports).
	DetectFunc func(spec ServerSpec, rootPath string) DetectedServer
	// ManagedBinDir optionally overrides ManagedBinDir() (<configDir>/lsp-bin)
	// for archive installs and binary detection (useful for deterministic tests).
	ManagedBinDir string
	// HTTPClient optionally overrides the HTTP client used by archive installers
	// (useful for offline tests or custom proxies).
	HTTPClient *http.Client

	MaxRestarts     int
	BaseBackoff     time.Duration
	MaxBackoff      time.Duration
	StabilityWindow time.Duration
	InitTimeout     time.Duration

	OnDiagnostics func(rootPath, serverID, uri string, version *int, diags []Diagnostic)
	OnLog         func(rootPath, serverID string, level MessageType, msg string)
	OnShowMessage func(rootPath, serverID string, level MessageType, msg string)
	OnApplyEdit   func(ctx context.Context, rootPath, serverID string, params ApplyWorkspaceEditParams) ApplyWorkspaceEditResult
}

type clientKey struct {
	rootNorm string
	serverID string
}

type trackedDoc struct {
	filePath   string
	uri        string
	languageID string
	version    int
	text       string
}

type managedEntry struct {
	key        clientKey
	rootPath   string
	spec       ServerSpec
	client     *Client
	status     ServerStatus
	starting   chan struct{} // non-nil while Start is in flight
	startErr   error
	restarts   int
	startedAt  time.Time
	stopping   bool
	stopTimer  chan struct{} // closed to cancel any pending restart backoff timer
	generation uint64
}

type activeInstall struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Manager coordinates a lazy pool of LSP Clients keyed by (rootPath, serverID),
// handling document tracking, crash auto-restart with exponential backoff,
// one-click server installation, and UI subscriber notifications.
type Manager struct {
	opts ManagerOptions
	reg  *Registry

	mu              sync.RWMutex
	entries         map[clientKey]*managedEntry
	targetOverrides map[clientKey]string // (rootNorm, serverID) -> explicit .sln/.slnx/.csproj path
	targetRootPaths map[clientKey]string // (rootNorm, serverID) -> original rootPath spelling
	docs            map[string]*trackedDoc // key: NormalizePath(filePath)
	docKey          map[string]clientKey   // key: NormalizePath(filePath) -> owner clientKey
	subs            map[uint64]func()
	nextSubID       uint64
	stopped         bool
	stopCh          chan struct{}
	restartWg       sync.WaitGroup

	installMu      sync.Mutex
	installs       map[string]InstallProgress
	activeInstalls map[string]*activeInstall
}

// NewManager creates a new multi-workspace LSP Manager.
func NewManager(opts ManagerOptions) *Manager {
	if opts.Registry == nil {
		reg, _ := DefaultRegistryWithUserConfig()
		opts.Registry = reg
	}
	if opts.TransportFactory == nil {
		opts.TransportFactory = LocalTransportFactory{}
	}
	if opts.DetectFunc == nil {
		if managedDir := strings.TrimSpace(opts.ManagedBinDir); managedDir != "" {
			opts.DetectFunc = func(spec ServerSpec, rootPath string) DetectedServer {
				return detectServerForRootWithExtra(spec, rootPath, managedBinSubdirs(managedDir)...)
			}
		} else {
			opts.DetectFunc = DetectServerForRoot
		}
	}
	if opts.MaxRestarts <= 0 {
		opts.MaxRestarts = 5
	}
	if opts.BaseBackoff <= 0 {
		opts.BaseBackoff = 1 * time.Second
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = 30 * time.Second
	}
	if opts.StabilityWindow <= 0 {
		opts.StabilityWindow = 60 * time.Second
	}
	if opts.InitTimeout <= 0 {
		opts.InitTimeout = 60 * time.Second
	}
	return &Manager{
		opts:            opts,
		reg:             opts.Registry,
		entries:         make(map[clientKey]*managedEntry),
		targetOverrides: make(map[clientKey]string),
		targetRootPaths: make(map[clientKey]string),
		docs:            make(map[string]*trackedDoc),
		docKey:          make(map[string]clientKey),
		subs:            make(map[uint64]func()),
		stopCh:          make(chan struct{}),
		installs:        make(map[string]InstallProgress),
		activeInstalls:  make(map[string]*activeInstall),
	}
}

// Registry returns the Manager's ServerSpec Registry.
func (m *Manager) Registry() *Registry { return m.reg }

// Subscribe registers a callback invoked whenever server health, progress,
// restarts, or diagnostics change. Call the returned function to unsubscribe.
func (m *Manager) Subscribe(fn func()) (unsubscribe func()) {
	if fn == nil {
		return func() {}
	}
	m.mu.Lock()
	m.nextSubID++
	id := m.nextSubID
	m.subs[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.subs, id)
		m.mu.Unlock()
	}
}

func (m *Manager) notifySubscribers() {
	m.mu.RLock()
	fns := make([]func(), 0, len(m.subs))
	for _, fn := range m.subs {
		fns = append(fns, fn)
	}
	m.mu.RUnlock()
	for _, fn := range fns {
		fn()
	}
}

// AvailableServers probes all non-disabled registered servers and returns
// detection status, install hints, viable one-click install method, and live
// install progress. Optional rootPath enables project-local virtualenv /
// node_modules probing.
func (m *Manager) AvailableServers(rootPath ...string) []DetectedServer {
	root := ""
	if len(rootPath) > 0 {
		root = rootPath[0]
	}
	specs := m.reg.All()
	out := make([]DetectedServer, 0, len(specs))

	for _, spec := range specs {
		if spec.Disabled {
			continue
		}
		det := m.opts.DetectFunc(spec, root)
		if !det.CanInstall && det.InstallMethod == "" && len(spec.Installers) > 0 {
			probeCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			if strat, ok := SelectInstallStrategy(probeCtx, spec); ok {
				det.CanInstall = true
				if strat.Label != "" {
					det.InstallMethod = strat.Label
				} else {
					det.InstallMethod = strat.ID
				}
			}
			cancel()
		}
		if prog := m.InstallStatus(spec.ID); prog.State != InstallIdle {
			cp := prog.Clone()
			det.InstallProgress = &cp
		}
		out = append(out, det)
	}
	return out
}

// InstallServer runs the highest-priority viable InstallStrategy for serverID,
// streaming live InstallProgress updates to onProgress and Manager subscribers.
// Only one installation per serverID may run at a time; concurrent calls return
// (currentProgress, ErrInstallInProgress). Upon completion, InstallServer
// verifies the binary via DetectFunc and automatically restarts/starts any open
// workspaces matching serverID so open editor documents attach immediately.
func (m *Manager) InstallServer(ctx context.Context, serverID string, onProgress func(InstallProgress)) (InstallProgress, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.RLock()
	stopped := m.stopped
	m.mu.RUnlock()
	if stopped {
		return InstallProgress{ServerID: serverID, State: InstallIdle, Percent: -1}, ErrManagerStopped
	}

	spec, ok := m.reg.Get(serverID)
	if !ok {
		return InstallProgress{ServerID: serverID, State: InstallError, Percent: -1, Err: fmt.Sprintf("unknown server id %q", serverID)}, fmt.Errorf("lsp: unknown server id %q", serverID)
	}
	if spec.Disabled {
		err := fmt.Errorf("lsp: server %q is disabled", serverID)
		return InstallProgress{ServerID: serverID, State: InstallError, Percent: -1, Err: err.Error()}, err
	}

	m.installMu.Lock()
	if _, running := m.activeInstalls[serverID]; running {
		cur := m.installStatusLocked(serverID)
		m.installMu.Unlock()
		return cur, ErrInstallInProgress
	}
	installCtx, cancel := context.WithCancel(ctx)
	active := &activeInstall{
		cancel: cancel,
		done:   make(chan struct{}),
	}
	m.activeInstalls[serverID] = active
	initial := InstallProgress{
		ServerID:  serverID,
		State:     InstallRunning,
		Step:      "Selecting installation method",
		Percent:   -1,
		UpdatedAt: time.Now(),
	}
	m.installs[serverID] = initial
	m.installMu.Unlock()

	emit := func(mutate func(*InstallProgress)) InstallProgress {
		m.installMu.Lock()
		cur := m.installs[serverID]
		if mutate != nil {
			mutate(&cur)
		}
		cur.UpdatedAt = time.Now()
		m.installs[serverID] = cur
		snap := cur.Clone()
		m.installMu.Unlock()

		if onProgress != nil {
			onProgress(snap)
		}
		m.notifySubscribers()
		return snap
	}

	defer func() {
		cancel()
		m.installMu.Lock()
		delete(m.activeInstalls, serverID)
		close(active.done)
		m.installMu.Unlock()
	}()

	if onProgress != nil {
		onProgress(initial.Clone())
	}
	m.notifySubscribers()

	strat, ok := SelectInstallStrategy(installCtx, spec)
	if !ok {
		err := ErrNoInstallStrategy
		if installCtx.Err() != nil {
			err = installCtx.Err()
		}
		snap := emit(func(p *InstallProgress) {
			p.State = InstallError
			p.Step = "No installation method available"
			p.Err = err.Error()
			p.appendLog(err.Error())
		})
		return snap, err
	}

	label := strat.Label
	if label == "" {
		label = strat.ID
	}
	emit(func(p *InstallProgress) {
		p.StrategyID = strat.ID
		p.StrategyLabel = label
		p.Step = "Installing via " + label
		p.appendLog("Selected installer: " + label)
	})

	var runErr error
	switch strat.Kind {
	case InstallKindCommand:
		runErr = runCommandInstall(installCtx, *strat, func(line string) {
			emit(func(p *InstallProgress) {
				p.appendLog(line)
			})
		})
	case InstallKindArchive:
		managedRoot, err := m.managedBinDir()
		if err != nil {
			runErr = err
		} else {
			runErr = runArchiveInstall(installCtx, serverID, *strat, managedRoot, m.opts.HTTPClient, func(step string, percent int, logLine string) {
				emit(func(p *InstallProgress) {
					if step != "" {
						p.Step = step
					}
					p.Percent = percent
					if logLine != "" {
						p.appendLog(logLine)
					}
				})
			})
		}
	default:
		runErr = fmt.Errorf("lsp: unsupported install strategy kind %q", strat.Kind)
	}

	if runErr != nil {
		step := "Installation failed"
		if errors.Is(runErr, context.Canceled) || errors.Is(installCtx.Err(), context.Canceled) {
			step = "Installation cancelled"
		}
		snap := emit(func(p *InstallProgress) {
			p.State = InstallError
			p.Step = step
			p.Err = runErr.Error()
			p.appendLog(runErr.Error())
		})
		return snap, runErr
	}

	if err := installCtx.Err(); err != nil {
		snap := emit(func(p *InstallProgress) {
			p.State = InstallError
			p.Step = "Installation cancelled"
			p.Err = err.Error()
			p.appendLog(err.Error())
		})
		return snap, err
	}

	emit(func(p *InstallProgress) {
		p.Step = "Verifying installation"
		p.Percent = 100
		p.appendLog("Verifying installed binary...")
	})

	detected := m.detectInstalledServer(spec)
	if !detected.Found {
		err := fmt.Errorf("lsp: %s installed via %s, but server binary was not detected", spec.Name, label)
		snap := emit(func(p *InstallProgress) {
			p.State = InstallError
			p.Step = "Verification failed"
			p.Err = err.Error()
			p.appendLog(err.Error())
		})
		return snap, err
	}

	emit(func(p *InstallProgress) {
		p.ResolvedPath = detected.Command
		p.Step = "Activating workspaces"
		p.appendLog("Verified binary: " + detected.Command)
	})

	// Automatically clear any cached missing state and restart/start open
	// workspaces for serverID so open editor documents attach right away.
	restartErr := m.RestartServersByID(installCtx, serverID)
	if installCtx.Err() != nil {
		err := installCtx.Err()
		snap := emit(func(p *InstallProgress) {
			p.State = InstallError
			p.Step = "Installation cancelled"
			p.Err = err.Error()
			p.appendLog(err.Error())
		})
		return snap, err
	}

	snap := emit(func(p *InstallProgress) {
		p.State = InstallDone
		p.Step = "Installed"
		p.Percent = 100
		p.ResolvedPath = detected.Command
		p.Err = ""
		if restartErr != nil {
			p.appendLog("Installed binary; workspace activation note: " + restartErr.Error())
		} else {
			p.appendLog("Installation complete")
		}
	})
	return snap, nil
}

// CancelInstall cancels any in-flight installation for serverID.
func (m *Manager) CancelInstall(serverID string) {
	m.installMu.Lock()
	active := m.activeInstalls[serverID]
	m.installMu.Unlock()
	if active != nil {
		active.cancel()
	}
}

// InstallStatus returns a snapshot of the latest InstallProgress for serverID.
// When no installation has run for serverID, State is InstallIdle.
func (m *Manager) InstallStatus(serverID string) InstallProgress {
	m.installMu.Lock()
	defer m.installMu.Unlock()
	return m.installStatusLocked(serverID)
}

func (m *Manager) installStatusLocked(serverID string) InstallProgress {
	if prog, ok := m.installs[serverID]; ok {
		return prog.Clone()
	}
	return InstallProgress{
		ServerID: serverID,
		State:    InstallIdle,
		Percent:  -1,
	}
}

// AllInstallStatuses returns a copy of the latest InstallProgress for every
// server that has been installed or attempted during this Manager's lifetime.
func (m *Manager) AllInstallStatuses() map[string]InstallProgress {
	m.installMu.Lock()
	defer m.installMu.Unlock()
	out := make(map[string]InstallProgress, len(m.installs))
	for id, prog := range m.installs {
		out[id] = prog.Clone()
	}
	return out
}

// RestartServersByID clears any missing/errored state and restarts or starts
// all workspaces tracked by this Manager for serverID, re-opening all tracked
// editor documents.
func (m *Manager) RestartServersByID(ctx context.Context, serverID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.RLock()
	if m.stopped {
		m.mu.RUnlock()
		return ErrManagerStopped
	}
	spec, ok := m.reg.Get(serverID)
	if !ok {
		m.mu.RUnlock()
		return fmt.Errorf("lsp: unknown server id %q", serverID)
	}

	rootsByNorm := make(map[string]string)
	for key, entry := range m.entries {
		if key.serverID == serverID {
			rootsByNorm[key.rootNorm] = entry.rootPath
		}
	}
	for docNorm, owner := range m.docKey {
		if owner.serverID != serverID {
			continue
		}
		if _, exists := rootsByNorm[owner.rootNorm]; exists {
			continue
		}
		if doc, hasDoc := m.docs[docNorm]; hasDoc && doc != nil {
			root := m.ResolveRootForFile(spec, doc.filePath)
			rootsByNorm[NormalizePath(root)] = root
		}
	}
	m.mu.RUnlock()

	if len(rootsByNorm) == 0 {
		return nil
	}
	roots := make([]string, 0, len(rootsByNorm))
	for _, root := range rootsByNorm {
		roots = append(roots, root)
	}
	sort.Strings(roots)

	var errs []error
	for _, root := range roots {
		if err := m.RestartServer(ctx, root, serverID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) managedBinDir() (string, error) {
	if d := strings.TrimSpace(m.opts.ManagedBinDir); d != "" {
		return d, nil
	}
	return ManagedBinDir()
}

func (m *Manager) detectInstalledServer(spec ServerSpec) DetectedServer {
	det := m.opts.DetectFunc(spec, "")
	if det.Found {
		return det
	}
	// Also probe any tracked workspace roots for project-local installs (e.g. .venv).
	m.mu.RLock()
	roots := make([]string, 0)
	seen := make(map[string]bool)
	for key, entry := range m.entries {
		if key.serverID == spec.ID && !seen[key.rootNorm] {
			seen[key.rootNorm] = true
			roots = append(roots, entry.rootPath)
		}
	}
	m.mu.RUnlock()
	for _, root := range roots {
		if cand := m.opts.DetectFunc(spec, root); cand.Found {
			return cand
		}
	}
	return det
}

// ResolveRootForFile resolves the workspace root for filePath under spec,
// preferring the deepest explicitly overridden root (from SetWorkspaceTarget)
// that encloses filePath before falling back to Registry.FindRoot.
func (m *Manager) ResolveRootForFile(spec ServerSpec, filePath string) string {
	normFile := NormalizePath(filePath)
	m.mu.RLock()
	bestRoot := ""
	bestNormLen := -1
	for k, origRoot := range m.targetRootPaths {
		if k.serverID != spec.ID {
			continue
		}
		if pathWithinNormRoot(normFile, k.rootNorm) && len(k.rootNorm) > bestNormLen {
			bestRoot = origRoot
			bestNormLen = len(k.rootNorm)
		}
	}
	m.mu.RUnlock()
	if bestRoot != "" {
		return bestRoot
	}
	return m.reg.FindRoot(spec, filePath)
}

func pathWithinNormRoot(normFile, normRoot string) bool {
	if normFile == "" || normRoot == "" {
		return false
	}
	if normFile == normRoot {
		return true
	}
	if strings.HasSuffix(normRoot, "/") || strings.HasSuffix(normRoot, `\`) {
		return strings.HasPrefix(normFile, normRoot)
	}
	if strings.HasPrefix(normFile, normRoot) && len(normFile) > len(normRoot) {
		next := normFile[len(normRoot)]
		return next == '/' || next == '\\'
	}
	return false
}

// WorkspaceTarget returns the explicitly configured target path (e.g. a
// .sln/.slnx/.csproj file) for (rootPath, serverID), if any.
func (m *Manager) WorkspaceTarget(rootPath, serverID string) string {
	key := clientKey{rootNorm: NormalizePath(rootPath), serverID: serverID}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.targetOverrides[key]
}

// SetWorkspaceTarget binds an explicit workspace target (e.g. a .sln, .slnx,
// or .csproj path) to (rootPath, serverID), stops any existing servers for
// serverID at or nested inside rootPath, remaps tracked open documents under
// rootPath, starts the server with the new target, and re-opens those docs.
func (m *Manager) SetWorkspaceTarget(ctx context.Context, rootPath, serverID, targetPath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	spec, ok := m.reg.Get(serverID)
	if !ok {
		return fmt.Errorf("lsp: unknown server id %q", serverID)
	}
	rootNorm := NormalizePath(rootPath)
	key := clientKey{rootNorm: rootNorm, serverID: serverID}
	targetPath = strings.TrimSpace(targetPath)

	var nestedRoots []string
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return ErrManagerStopped
	}
	if targetPath == "" {
		delete(m.targetOverrides, key)
		delete(m.targetRootPaths, key)
	} else {
		m.targetOverrides[key] = targetPath
		m.targetRootPaths[key] = rootPath
	}
	for ek, entry := range m.entries {
		if ek.serverID == serverID && pathWithinNormRoot(ek.rootNorm, rootNorm) {
			nestedRoots = append(nestedRoots, entry.rootPath)
		}
	}
	for docNorm, doc := range m.docs {
		if doc == nil || !pathWithinNormRoot(docNorm, rootNorm) {
			continue
		}
		if matched, ok := m.reg.MatchFile(doc.filePath); ok && matched.ID == serverID {
			m.docKey[docNorm] = key
		}
	}
	m.mu.Unlock()

	for _, nr := range nestedRoots {
		_ = m.StopServer(ctx, nr, serverID)
	}

	m.mu.Lock()
	if e, exists := m.entries[key]; exists {
		e.restarts = 0
		e.stopping = false
		e.status.ActiveTarget = targetPath
	}
	m.mu.Unlock()

	client, err := m.ensureClient(ctx, rootPath, spec)
	if err != nil {
		return err
	}
	m.reopenTrackedDocs(key, client)
	return nil
}

// EnsureDocumentOpen guarantees the matching language server is running and
// has received textDocument/didOpen for filePath before semantic queries run.
func (m *Manager) EnsureDocumentOpen(ctx context.Context, filePath, text string, version int) (*Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	spec, ok := m.reg.MatchFile(filePath)
	if !ok {
		return nil, ErrNoServerForFile
	}
	root := m.ResolveRootForFile(spec, filePath)
	uri := PathToURI(filePath)
	if cl, running := m.Client(root, spec.ID); running && cl != nil {
		st := cl.State()
		if st == StateReady || st == StateIndexing || st == StateStarting {
			if cl.HasOpenDoc(uri) {
				return cl, nil
			}
		}
	}
	return m.OpenDocument(ctx, filePath, text, version)
}

// OpenDocument tracks an open editor document, lazily starts the matching
// language server for its workspace root, and sends textDocument/didOpen.
func (m *Manager) OpenDocument(ctx context.Context, filePath, text string, version int) (*Client, error) {
	spec, ok := m.reg.MatchFile(filePath)
	if !ok {
		return nil, ErrNoServerForFile
	}
	root := m.ResolveRootForFile(spec, filePath)
	key := clientKey{rootNorm: NormalizePath(root), serverID: spec.ID}
	docNorm := NormalizePath(filePath)
	uri := PathToURI(filePath)
	langID := spec.ResolveLanguageID(filePath)

	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return nil, ErrManagerStopped
	}
	m.docs[docNorm] = &trackedDoc{
		filePath:   filePath,
		uri:        uri,
		languageID: langID,
		version:    version,
		text:       text,
	}
	m.docKey[docNorm] = key
	m.mu.Unlock()

	client, err := m.ensureClient(ctx, root, spec)
	if err != nil {
		return nil, err
	}
	if err := client.DidOpen(uri, langID, version, text); err != nil {
		return client, err
	}
	return client, nil
}

// ChangeDocument updates the tracked document snapshot and sends
// textDocument/didChange to the active client (if running).
func (m *Manager) ChangeDocument(filePath, newText string, version int) error {
	docNorm := NormalizePath(filePath)
	m.mu.Lock()
	doc, ok := m.docs[docNorm]
	if ok {
		doc.text = newText
		doc.version = version
	}
	key, hasKey := m.docKey[docNorm]
	var client *Client
	if hasKey {
		if e, exists := m.entries[key]; exists {
			client = e.client
		}
	}
	m.mu.Unlock()

	if client == nil {
		return nil
	}
	uri := PathToURI(filePath)
	if ok {
		uri = doc.uri
	}
	return client.DidChange(uri, version, newText)
}

// SaveDocument sends textDocument/didSave to the active client (if running).
func (m *Manager) SaveDocument(filePath string, text *string) error {
	docNorm := NormalizePath(filePath)
	m.mu.Lock()
	doc, ok := m.docs[docNorm]
	if ok && text != nil {
		doc.text = *text
	}
	key, hasKey := m.docKey[docNorm]
	var client *Client
	if hasKey {
		if e, exists := m.entries[key]; exists {
			client = e.client
		}
	}
	m.mu.Unlock()

	if client == nil {
		return nil
	}
	uri := PathToURI(filePath)
	if ok {
		uri = doc.uri
	}
	return client.DidSave(uri, text)
}

// CloseDocument untracks the document and sends textDocument/didClose to the
// active client (if running).
func (m *Manager) CloseDocument(filePath string) error {
	docNorm := NormalizePath(filePath)
	m.mu.Lock()
	doc := m.docs[docNorm]
	key, hasKey := m.docKey[docNorm]
	delete(m.docs, docNorm)
	delete(m.docKey, docNorm)
	var client *Client
	if hasKey {
		if e, exists := m.entries[key]; exists {
			client = e.client
		}
	}
	m.mu.Unlock()

	if client == nil {
		return nil
	}
	uri := PathToURI(filePath)
	if doc != nil {
		uri = doc.uri
	}
	return client.DidClose(uri)
}

// ClientForFile returns the currently active Client for filePath without
// starting a new server.
func (m *Manager) ClientForFile(filePath string) (*Client, bool) {
	docNorm := NormalizePath(filePath)
	m.mu.RLock()
	if key, ok := m.docKey[docNorm]; ok {
		if e, exists := m.entries[key]; exists && e.client != nil {
			c := e.client
			m.mu.RUnlock()
			return c, true
		}
	}
	m.mu.RUnlock()

	spec, ok := m.reg.MatchFile(filePath)
	if !ok {
		return nil, false
	}
	root := m.ResolveRootForFile(spec, filePath)
	return m.Client(root, spec.ID)
}

// EnsureClientForFile resolves the language server for filePath and lazily
// starts it if not already running.
func (m *Manager) EnsureClientForFile(ctx context.Context, filePath string) (*Client, error) {
	spec, ok := m.reg.MatchFile(filePath)
	if !ok {
		return nil, ErrNoServerForFile
	}
	root := m.ResolveRootForFile(spec, filePath)
	return m.ensureClient(ctx, root, spec)
}

// Client returns the active Client for (rootPath, serverID) if present.
func (m *Manager) Client(rootPath, serverID string) (*Client, bool) {
	key := clientKey{rootNorm: NormalizePath(rootPath), serverID: serverID}
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.entries[key]
	if !ok || e.client == nil {
		return nil, false
	}
	return e.client, true
}

func (m *Manager) ensureClient(ctx context.Context, rootPath string, spec ServerSpec) (*Client, error) {
	key := clientKey{rootNorm: NormalizePath(rootPath), serverID: spec.ID}

	for {
		m.mu.Lock()
		if m.stopped {
			m.mu.Unlock()
			return nil, ErrManagerStopped
		}
		entry, exists := m.entries[key]
		if exists {
			// If another goroutine is currently starting this server, wait for it.
			if entry.starting != nil {
				waitCh := entry.starting
				m.mu.Unlock()
				select {
				case <-waitCh:
					continue
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			// If client is already running and healthy, reuse it.
			if entry.client != nil {
				st := entry.client.State()
				if st == StateReady || st == StateIndexing || st == StateStarting {
					c := entry.client
					m.mu.Unlock()
					return c, nil
				}
			}
		}

		// Create or reset entry and claim the startup token.
		if !exists {
			entry = &managedEntry{
				key:      key,
				rootPath: rootPath,
				spec:     spec.Clone(),
			}
			m.entries[key] = entry
		} else {
			entry.spec = spec.Clone()
			entry.stopping = false
			if entry.stopTimer != nil {
				close(entry.stopTimer)
				entry.stopTimer = nil
			}
		}
		entry.generation++
		gen := entry.generation
		startCh := make(chan struct{})
		entry.starting = startCh
		entry.startErr = nil
		entry.status = ServerStatus{
			RootPath:     rootPath,
			ServerID:     spec.ID,
			ServerName:   spec.Name,
			ActiveTarget: m.targetOverrides[key],
			State:        StateStarting,
			InstallHint:  spec.InstallHint,
			Restarts:     entry.restarts,
		}
		m.mu.Unlock()
		m.notifySubscribers()

		client, err := m.startEntryClient(ctx, entry, gen)

		m.mu.Lock()
		entry.starting = nil
		entry.startErr = err
		close(startCh)
		m.mu.Unlock()
		m.notifySubscribers()

		return client, err
	}
}

func (m *Manager) startEntryClient(ctx context.Context, entry *managedEntry, gen uint64) (*Client, error) {
	detected := m.opts.DetectFunc(entry.spec, entry.rootPath)
	if !detected.Found {
		m.mu.Lock()
		if entry.generation == gen {
			entry.client = nil
			entry.status = ServerStatus{
				RootPath:     entry.rootPath,
				ServerID:     entry.spec.ID,
				ServerName:   entry.spec.Name,
				ActiveTarget: m.targetOverrides[entry.key],
				State:        StateMissing,
				Error:        "server binary not found",
				InstallHint:  entry.spec.InstallHint,
				Restarts:     entry.restarts,
			}
		}
		m.mu.Unlock()
		return nil, &ServerMissingError{
			ServerID:    entry.spec.ID,
			ServerName:  entry.spec.Name,
			InstallHint: entry.spec.InstallHint,
		}
	}

	m.mu.RLock()
	overrideTarget := m.targetOverrides[entry.key]
	m.mu.RUnlock()

	adj := LaunchAdjustment{
		Command: CommandCandidate{
			Command: detected.Command,
			Args:    append([]string(nil), detected.Args...),
		},
		Dir:             entry.rootPath,
		WorkspaceTarget: overrideTarget,
		Env:             cloneStringMap(entry.spec.Env),
		InitOptions:     cloneMapAny(entry.spec.InitOptions),
		Settings:        cloneMapAny(entry.spec.Settings),
	}
	if entry.spec.PrepareLaunch != nil {
		adj = entry.spec.PrepareLaunch(entry.rootPath, adj.Command, adj)
	}
	launchDir := adj.Dir
	if launchDir == "" {
		launchDir = entry.rootPath
	}
	activeTarget := adj.WorkspaceTarget
	if activeTarget == "" {
		activeTarget = overrideTarget
	}
	m.mu.Lock()
	if entry.generation == gen {
		entry.status.ActiveTarget = activeTarget
	}
	m.mu.Unlock()

	rootPath := entry.rootPath
	serverID := entry.spec.ID

	client := NewClient(ClientOptions{
		ServerID:         serverID,
		ServerName:       entry.spec.Name,
		RootPath:         rootPath,
		InstallHint:      entry.spec.InstallHint,
		TransportFactory: m.opts.TransportFactory,
		Launch: LaunchConfig{
			Command: adj.Command.Command,
			Args:    adj.Command.Args,
			Dir:     launchDir,
			Env:     adj.Env,
		},
		InitOptions: adj.InitOptions,
		Settings:    adj.Settings,
		PostInit:    adj.PostInit,
		OnDiagnostics: func(uri string, version *int, diags []Diagnostic) {
			if m.opts.OnDiagnostics != nil {
				m.opts.OnDiagnostics(rootPath, serverID, uri, version, diags)
			}
			m.notifySubscribers()
		},
		OnStatus: func(cs ClientStatus) {
			m.mu.Lock()
			if entry.generation == gen {
				entry.status = ServerStatus{
					RootPath:     cs.RootPath,
					ServerID:     cs.ServerID,
					ServerName:   cs.ServerName,
					ActiveTarget: activeTarget,
					State:        cs.State,
					Message:      cs.Message,
					Percent:      cs.Percent,
					Error:        cs.Error,
					InstallHint:  cs.InstallHint,
					Restarts:     entry.restarts,
				}
			}
			m.mu.Unlock()
			m.notifySubscribers()
		},
		OnLog: func(level MessageType, msg string) {
			if m.opts.OnLog != nil {
				m.opts.OnLog(rootPath, serverID, level, msg)
			}
		},
		OnShowMessage: func(level MessageType, msg string) {
			if m.opts.OnShowMessage != nil {
				m.opts.OnShowMessage(rootPath, serverID, level, msg)
			}
		},
		OnApplyEdit: func(cbCtx context.Context, params ApplyWorkspaceEditParams) ApplyWorkspaceEditResult {
			if m.opts.OnApplyEdit != nil {
				return m.opts.OnApplyEdit(cbCtx, rootPath, serverID, params)
			}
			return ApplyWorkspaceEditResult{
				Applied:       false,
				FailureReason: "manager has no OnApplyEdit handler",
			}
		},
		OnExit: func(exitErr error) {
			m.handleUnexpectedExit(entry, gen, exitErr)
		},
	})

	startCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		startCtx, cancel = context.WithTimeout(ctx, m.opts.InitTimeout)
		defer cancel()
	}

	if err := client.Start(startCtx); err != nil {
		m.mu.Lock()
		if entry.generation == gen {
			entry.client = nil
			entry.status.State = StateError
			entry.status.Error = err.Error()
		}
		m.mu.Unlock()
		return nil, err
	}

	m.mu.Lock()
	if entry.generation != gen || m.stopped || entry.stopping {
		m.mu.Unlock()
		_ = client.Shutdown(context.Background())
		return nil, ErrManagerStopped
	}
	entry.client = client
	entry.startedAt = time.Now()
	cs := client.Status()
	entry.status = ServerStatus{
		RootPath:     cs.RootPath,
		ServerID:     cs.ServerID,
		ServerName:   cs.ServerName,
		ActiveTarget: entry.status.ActiveTarget,
		State:        cs.State,
		Message:      cs.Message,
		Percent:      cs.Percent,
		Error:        cs.Error,
		InstallHint:  cs.InstallHint,
		Restarts:     entry.restarts,
	}
	m.mu.Unlock()
	return client, nil
}

func (m *Manager) handleUnexpectedExit(entry *managedEntry, gen uint64, exitErr error) {
	m.mu.Lock()
	if m.stopped || entry.stopping || entry.generation != gen {
		m.mu.Unlock()
		return
	}
	if !entry.startedAt.IsZero() && time.Since(entry.startedAt) >= m.opts.StabilityWindow {
		entry.restarts = 0
	}
	if entry.restarts >= m.opts.MaxRestarts {
		entry.client = nil
		entry.status.State = StateError
		entry.status.Error = fmt.Sprintf("server crashed (%v); max restarts (%d) exceeded", exitErr, m.opts.MaxRestarts)
		entry.status.Restarts = entry.restarts
		m.mu.Unlock()
		m.notifySubscribers()
		return
	}

	entry.restarts++
	attempt := entry.restarts
	delay := m.opts.BaseBackoff
	for i := 1; i < attempt; i++ {
		delay *= 2
		if delay >= m.opts.MaxBackoff {
			delay = m.opts.MaxBackoff
			break
		}
	}
	if delay > m.opts.MaxBackoff {
		delay = m.opts.MaxBackoff
	}

	if entry.stopTimer != nil {
		close(entry.stopTimer)
	}
	timerCancel := make(chan struct{})
	entry.stopTimer = timerCancel
	entry.client = nil
	entry.status.State = StateError
	entry.status.Error = exitErr.Error()
	entry.status.Message = fmt.Sprintf("restarting (%d/%d) in %s", attempt, m.opts.MaxRestarts, delay)
	entry.status.Restarts = attempt
	m.restartWg.Add(1)
	m.mu.Unlock()

	m.notifySubscribers()

	go func() {
		defer m.restartWg.Done()
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-timerCancel:
			return
		case <-m.stopCh:
			return
		}

		m.mu.Lock()
		if m.stopped || entry.stopping || entry.generation != gen {
			m.mu.Unlock()
			return
		}
		// Refresh spec from registry in case config changed.
		if fresh, ok := m.reg.Get(entry.spec.ID); ok && !fresh.Disabled {
			entry.spec = fresh
		}
		entry.generation++
		newGen := entry.generation
		startCh := make(chan struct{})
		entry.starting = startCh
		entry.status.State = StateStarting
		entry.status.Message = fmt.Sprintf("restarting (%d/%d)", attempt, m.opts.MaxRestarts)
		m.mu.Unlock()
		m.notifySubscribers()

		restartCtx, cancel := context.WithTimeout(context.Background(), m.opts.InitTimeout)
		client, err := m.startEntryClient(restartCtx, entry, newGen)
		cancel()

		m.mu.Lock()
		entry.starting = nil
		entry.startErr = err
		close(startCh)
		m.mu.Unlock()
		m.notifySubscribers()

		if err == nil && client != nil {
			m.reopenTrackedDocs(entry.key, client)
		} else if err != nil {
			// Chain backoff if restart itself failed immediately.
			m.handleUnexpectedExit(entry, newGen, err)
		}
	}()
}

func (m *Manager) reopenTrackedDocs(key clientKey, client *Client) {
	m.mu.RLock()
	var docs []*trackedDoc
	for docNorm, owner := range m.docKey {
		if owner == key {
			if d, ok := m.docs[docNorm]; ok {
				cp := *d
				docs = append(docs, &cp)
			}
		}
	}
	m.mu.RUnlock()

	for _, d := range docs {
		_ = client.DidOpen(d.uri, d.languageID, d.version, d.text)
	}
}

// RestartServer shuts down the server for (rootPath, serverID), resets its
// crash backoff counter, starts a fresh instance, and re-opens all tracked
// documents belonging to that workspace.
func (m *Manager) RestartServer(ctx context.Context, rootPath, serverID string) error {
	spec, ok := m.reg.Get(serverID)
	if !ok {
		return fmt.Errorf("lsp: unknown server id %q", serverID)
	}
	if err := m.StopServer(ctx, rootPath, serverID); err != nil {
		return err
	}

	key := clientKey{rootNorm: NormalizePath(rootPath), serverID: serverID}
	m.mu.Lock()
	if e, exists := m.entries[key]; exists {
		e.restarts = 0
		e.stopping = false
	}
	m.mu.Unlock()

	client, err := m.ensureClient(ctx, rootPath, spec)
	if err != nil {
		return err
	}
	m.reopenTrackedDocs(key, client)
	return nil
}

// StopServer cleanly shuts down the language server for (rootPath, serverID).
func (m *Manager) StopServer(ctx context.Context, rootPath, serverID string) error {
	key := clientKey{rootNorm: NormalizePath(rootPath), serverID: serverID}
	m.mu.Lock()
	entry, ok := m.entries[key]
	if !ok {
		m.mu.Unlock()
		return nil
	}
	entry.stopping = true
	entry.generation++
	if entry.stopTimer != nil {
		close(entry.stopTimer)
		entry.stopTimer = nil
	}
	client := entry.client
	waitStart := entry.starting
	entry.client = nil
	entry.status.State = StateStopped
	entry.status.Message = ""
	entry.status.Percent = nil
	entry.status.Error = ""
	m.mu.Unlock()

	if waitStart != nil {
		select {
		case <-waitStart:
		case <-ctx.Done():
		}
	}
	var err error
	if client != nil {
		err = client.Shutdown(ctx)
	}
	m.notifySubscribers()
	return err
}

// StopAll shuts down all managed language servers and cancels any pending
// restart backoff timers.
func (m *Manager) StopAll(ctx context.Context) error {
	m.mu.Lock()
	if !m.stopped {
		m.stopped = true
		close(m.stopCh)
	}
	clients := make([]*Client, 0, len(m.entries))
	waitStarts := make([]chan struct{}, 0)
	for _, entry := range m.entries {
		entry.stopping = true
		entry.generation++
		if entry.stopTimer != nil {
			close(entry.stopTimer)
			entry.stopTimer = nil
		}
		if entry.starting != nil {
			waitStarts = append(waitStarts, entry.starting)
		}
		if entry.client != nil {
			clients = append(clients, entry.client)
			entry.client = nil
		}
		entry.status.State = StateStopped
		entry.status.Message = ""
		entry.status.Percent = nil
	}
	m.mu.Unlock()

	// Cancel any in-flight installations and wait briefly for cleanup.
	m.installMu.Lock()
	activeCancels := make([]context.CancelFunc, 0, len(m.activeInstalls))
	activeDones := make([]chan struct{}, 0, len(m.activeInstalls))
	for _, ai := range m.activeInstalls {
		activeCancels = append(activeCancels, ai.cancel)
		activeDones = append(activeDones, ai.done)
	}
	m.installMu.Unlock()
	for _, cancel := range activeCancels {
		cancel()
	}
	for _, done := range activeDones {
		select {
		case <-done:
		case <-ctx.Done():
		}
	}

	for _, ch := range waitStarts {
		select {
		case <-ch:
		case <-ctx.Done():
		}
	}

	var wg sync.WaitGroup
	var firstErr error
	var errMu sync.Mutex
	for _, c := range clients {
		wg.Add(1)
		go func(cl *Client) {
			defer wg.Done()
			if err := cl.Shutdown(ctx); err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
			}
		}(c)
	}
	wg.Wait()
	m.restartWg.Wait()
	m.notifySubscribers()
	return firstErr
}

// Statuses returns a deterministic snapshot of all managed server instances.
func (m *Manager) Statuses() []ServerStatus {
	m.mu.RLock()
	out := make([]ServerStatus, 0, len(m.entries))
	for _, e := range m.entries {
		st := e.status
		if st.Percent != nil {
			v := *st.Percent
			st.Percent = &v
		}
		out = append(out, st)
	}
	m.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].ServerID != out[j].ServerID {
			return out[i].ServerID < out[j].ServerID
		}
		return out[i].RootPath < out[j].RootPath
	})
	return out
}

// DiagnosticsForFile returns cached diagnostics for filePath from its active
// language server (if any).
func (m *Manager) DiagnosticsForFile(filePath string) []Diagnostic {
	client, ok := m.ClientForFile(filePath)
	if !ok {
		return nil
	}
	return client.Diagnostics(filePath)
}

// ActiveClients returns a snapshot of all currently live language server clients.
func (m *Manager) ActiveClients() []*Client {
	m.mu.RLock()
	clients := make([]*Client, 0, len(m.entries))
	for _, e := range m.entries {
		if e.client != nil && (e.status.State == StateReady || e.status.State == StateIndexing) {
			clients = append(clients, e.client)
		}
	}
	m.mu.RUnlock()
	return clients
}

// WorkspaceSymbols queries all active language servers for workspace symbols
// matching query and returns deduplicated results.
func (m *Manager) WorkspaceSymbols(ctx context.Context, query string) []SymbolInformation {
	clients := m.ActiveClients()
	if len(clients) == 0 {
		return nil
	}
	type result struct {
		syms []SymbolInformation
	}
	ch := make(chan result, len(clients))
	for _, c := range clients {
		c := c
		go func() {
			qCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			syms, err := c.WorkspaceSymbols(qCtx, query)
			if err != nil {
				ch <- result{}
				return
			}
			ch <- result{syms: syms}
		}()
	}
	var merged []SymbolInformation
	seen := make(map[string]bool)
	for range clients {
		r := <-ch
		for _, s := range r.syms {
			key := fmt.Sprintf("%s|%s|%d:%d", s.Name, NormalizeURI(s.Location.URI), s.Location.Range.Start.Line, s.Location.Range.Start.Character)
			if seen[key] {
				continue
			}
			seen[key] = true
			merged = append(merged, s)
		}
	}
	return merged
}

// AllDiagnostics aggregates cached diagnostics across all active language
// servers, keyed by document URI.
func (m *Manager) AllDiagnostics() map[string][]Diagnostic {
	m.mu.RLock()
	clients := make([]*Client, 0, len(m.entries))
	for _, e := range m.entries {
		if e.client != nil {
			clients = append(clients, e.client)
		}
	}
	m.mu.RUnlock()

	merged := make(map[string][]Diagnostic)
	for _, c := range clients {
		for uri, diags := range c.AllDiagnostics() {
			merged[uri] = append(merged[uri], diags...)
		}
	}
	return merged
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
