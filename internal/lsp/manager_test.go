package lsp

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestManager_MultiWorkspacePoolAndSingleflight(t *testing.T) {
	ws1 := t.TempDir()
	ws2 := t.TempDir()
	mustWriteFile(t, filepath.Join(ws1, "go.mod"), "module example.com/ws1\n")
	mustWriteFile(t, filepath.Join(ws2, "go.mod"), "module example.com/ws2\n")
	f1a := filepath.Join(ws1, "a.go")
	f1b := filepath.Join(ws1, "b.go")
	f2a := filepath.Join(ws2, "a.go")
	mustWriteFile(t, f1a, "package a\n")
	mustWriteFile(t, f1b, "package a\n")
	mustWriteFile(t, f2a, "package b\n")

	var (
		starts  atomic.Int32
		srvMu   sync.Mutex
		servers []*mockLSPServer
	)

	mgr := NewManager(ManagerOptions{
		Registry: DefaultRegistry(),
		DetectFunc: func(spec ServerSpec, rootPath string) DetectedServer {
			return DetectedServer{
				Spec:    spec,
				Found:   true,
				Command: spec.ID + "-mock",
			}
		},
		TransportFactory: TransportFactoryFunc(func(ctx context.Context, cfg LaunchConfig) (Transport, error) {
			starts.Add(1)
			// Brief delay so concurrent OpenDocument calls race on startup.
			time.Sleep(15 * time.Millisecond)
			cEnd, sEnd := NewPipePair()
			srv := newMockLSPServer(sEnd, SyncIncremental)
			srvMu.Lock()
			servers = append(servers, srv)
			srvMu.Unlock()
			return NewStreamTransport(cEnd, nil), nil
		}),
	})
	defer func() {
		_ = mgr.StopAll(context.Background())
		srvMu.Lock()
		for _, s := range servers {
			s.Close()
		}
		srvMu.Unlock()
	}()

	var subHits atomic.Int32
	unsub := mgr.Subscribe(func() { subHits.Add(1) })
	defer unsub()

	ctx := context.Background()

	// Concurrently open two files in ws1 -> must spawn ONLY ONE gopls client!
	var wg sync.WaitGroup
	var c1a, c1b *Client
	var e1a, e1b error
	wg.Add(2)
	go func() {
		defer wg.Done()
		c1a, e1a = mgr.OpenDocument(ctx, f1a, "package a\n", 1)
	}()
	go func() {
		defer wg.Done()
		c1b, e1b = mgr.OpenDocument(ctx, f1b, "package a\n", 1)
	}()
	wg.Wait()
	if e1a != nil || e1b != nil {
		t.Fatalf("concurrent OpenDocument errors: %v, %v", e1a, e1b)
	}
	if c1a != c1b {
		t.Fatal("two files in same workspace received different Client instances")
	}
	if got := starts.Load(); got != 1 {
		t.Fatalf("expected exactly 1 server start for ws1, got %d", got)
	}

	// Open file in ws2 -> spawns a second isolated client.
	c2a, err := mgr.OpenDocument(ctx, f2a, "package b\n", 1)
	if err != nil {
		t.Fatalf("OpenDocument(ws2): %v", err)
	}
	if c2a == c1a {
		t.Fatal("separate workspaces must not share the same Client instance")
	}
	if got := starts.Load(); got != 2 {
		t.Fatalf("expected 2 total server starts across 2 workspaces, got %d", got)
	}

	// Verify ClientForFile, ChangeDocument, SaveDocument, CloseDocument, Statuses.
	if got, ok := mgr.ClientForFile(f1a); !ok || got != c1a {
		t.Fatal("ClientForFile(f1a) mismatch")
	}
	if err := mgr.ChangeDocument(f1a, "package a\nvar X = 1\n", 2); err != nil {
		t.Fatalf("ChangeDocument: %v", err)
	}
	saved := "package a\nvar X = 1\n"
	if err := mgr.SaveDocument(f1a, &saved); err != nil {
		t.Fatalf("SaveDocument: %v", err)
	}
	if err := mgr.CloseDocument(f1b); err != nil {
		t.Fatalf("CloseDocument: %v", err)
	}

	statuses := mgr.Statuses()
	if len(statuses) != 2 {
		t.Fatalf("Statuses() len = %d, want 2", len(statuses))
	}
	for _, st := range statuses {
		if st.State != StateReady {
			t.Errorf("status %s (%s) = %v, want Ready", st.ServerID, st.RootPath, st.State)
		}
	}
	if subHits.Load() == 0 {
		t.Error("expected subscriber notifications")
	}

	// Unsupported file returns ErrNoServerForFile.
	if _, err := mgr.OpenDocument(ctx, filepath.Join(ws1, "README.txt"), "hi", 1); !errors.Is(err, ErrNoServerForFile) {
		t.Fatalf("expected ErrNoServerForFile, got %v", err)
	}
}

func TestManager_MissingServerStatusAndError(t *testing.T) {
	ws := t.TempDir()
	csFile := filepath.Join(ws, "Program.cs")
	mustWriteFile(t, csFile, "class P {}")

	mgr := NewManager(ManagerOptions{
		Registry: DefaultRegistry(),
		DetectFunc: func(spec ServerSpec, rootPath string) DetectedServer {
			return DetectedServer{
				Spec:        spec,
				Found:       false,
				InstallHint: spec.InstallHint,
			}
		},
	})
	defer mgr.StopAll(context.Background())

	_, err := mgr.OpenDocument(context.Background(), csFile, "class P {}", 1)
	var missErr *ServerMissingError
	if !errors.As(err, &missErr) {
		t.Fatalf("expected *ServerMissingError, got %v", err)
	}
	if missErr.ServerID != "csharp" || missErr.InstallHint == "" {
		t.Errorf("unexpected ServerMissingError: %+v", missErr)
	}

	statuses := mgr.Statuses()
	if len(statuses) != 1 || statuses[0].State != StateMissing {
		t.Fatalf("Statuses = %+v, want 1 StateMissing entry", statuses)
	}

	avail := mgr.AvailableServers(ws)
	if len(avail) != 4 {
		t.Fatalf("AvailableServers len = %d, want 4 built-ins", len(avail))
	}
}

func TestManager_CrashAutoRestartWithBackoffAndReopen(t *testing.T) {
	ws := t.TempDir()
	mustWriteFile(t, filepath.Join(ws, "go.mod"), "module example.com/crash\n")
	goFile := filepath.Join(ws, "main.go")
	mustWriteFile(t, goFile, "package main\n")
	goURI := PathToURI(goFile)

	var (
		srvMu   sync.Mutex
		servers []*mockLSPServer
	)

	mgr := NewManager(ManagerOptions{
		Registry:    DefaultRegistry(),
		BaseBackoff: 15 * time.Millisecond,
		MaxBackoff:  60 * time.Millisecond,
		MaxRestarts: 2,
		DetectFunc: func(spec ServerSpec, rootPath string) DetectedServer {
			return DetectedServer{Spec: spec, Found: true, Command: "gopls"}
		},
		TransportFactory: TransportFactoryFunc(func(ctx context.Context, cfg LaunchConfig) (Transport, error) {
			cEnd, sEnd := NewPipePair()
			srv := newMockLSPServer(sEnd, SyncIncremental)
			srvMu.Lock()
			servers = append(servers, srv)
			srvMu.Unlock()
			return NewStreamTransport(cEnd, nil), nil
		}),
	})
	defer func() {
		_ = mgr.StopAll(context.Background())
		srvMu.Lock()
		for _, s := range servers {
			s.Close()
		}
		srvMu.Unlock()
	}()

	ctx := context.Background()
	c1, err := mgr.OpenDocument(ctx, goFile, "package main\n", 1)
	if err != nil {
		t.Fatalf("OpenDocument: %v", err)
	}
	// Edit document before crash so we verify latest buffer is re-opened on restart.
	latestText := "package main\nfunc afterEdit() {}\n"
	if err := mgr.ChangeDocument(goFile, latestText, 2); err != nil {
		t.Fatalf("ChangeDocument: %v", err)
	}

	// Simulate crash #1 by abruptly closing server #1's pipe.
	srvMu.Lock()
	firstSrv := servers[0]
	srvMu.Unlock()
	firstSrv.Close()

	// Wait for manager to auto-restart and become Ready with a new Client.
	var c2 *Client
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cur, ok := mgr.ClientForFile(goFile); ok && cur != c1 && cur.State() == StateReady {
			c2 = cur
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if c2 == nil {
		t.Fatalf("manager did not auto-restart crashed server; statuses=%+v", mgr.Statuses())
	}

	// Sync barrier via Hover on restarted client, then confirm doc was re-opened with latest text!
	if _, err := c2.Hover(ctx, goURI, Position{0, 0}); err != nil {
		t.Fatalf("Hover on restarted client: %v", err)
	}
	srvMu.Lock()
	secondSrv := servers[len(servers)-1]
	srvMu.Unlock()
	if got := secondSrv.docText(goURI); got != latestText {
		t.Fatalf("restarted server did not re-open latest doc: got %q, want %q", got, latestText)
	}

	statuses := mgr.Statuses()
	if len(statuses) != 1 || statuses[0].Restarts != 1 {
		t.Fatalf("expected Restarts=1, got %+v", statuses)
	}

	// Manual RestartServer resets backoff counter and launches a fresh server.
	if err := mgr.RestartServer(ctx, ws, "go"); err != nil {
		t.Fatalf("RestartServer: %v", err)
	}
	statuses = mgr.Statuses()
	if len(statuses) != 1 || statuses[0].Restarts != 0 || statuses[0].State != StateReady {
		t.Fatalf("after RestartServer status = %+v", statuses)
	}
}

func TestManager_CustomLanguageFromTOML(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("GOTTA_CONFIG_DIR", cfgDir)
	tomlCfg := `
[servers.zig]
name = "Zig"
language_ids = ["zig"]
extensions = [".zig"]
root_markers = ["build.zig"]
command = "zls"
args = ["--stdio"]
install_hint = "install zls"
`
	mustWriteFile(t, filepath.Join(cfgDir, ConfigFileName), tomlCfg)

	reg, err := DefaultRegistryWithUserConfig()
	if err != nil {
		t.Fatalf("DefaultRegistryWithUserConfig: %v", err)
	}

	ws := t.TempDir()
	mustWriteFile(t, filepath.Join(ws, "build.zig"), "")
	zigFile := filepath.Join(ws, "src", "main.zig")
	mustMkdirAll(t, filepath.Dir(zigFile))
	mustWriteFile(t, zigFile, "pub fn main() void {}\n")

	var launchedCmd string
	var srv *mockLSPServer
	mgr := NewManager(ManagerOptions{
		Registry: reg,
		DetectFunc: func(spec ServerSpec, rootPath string) DetectedServer {
			return DetectedServer{Spec: spec, Found: true, Command: spec.Commands[0].Command, Args: spec.Commands[0].Args}
		},
		TransportFactory: TransportFactoryFunc(func(ctx context.Context, cfg LaunchConfig) (Transport, error) {
			launchedCmd = cfg.Command
			cEnd, sEnd := NewPipePair()
			srv = newMockLSPServer(sEnd, SyncIncremental)
			return NewStreamTransport(cEnd, nil), nil
		}),
	})
	defer func() {
		_ = mgr.StopAll(context.Background())
		if srv != nil {
			srv.Close()
		}
	}()

	ctx := context.Background()
	c, err := mgr.OpenDocument(ctx, zigFile, "pub fn main() void {}\n", 1)
	if err != nil {
		t.Fatalf("OpenDocument(.zig): %v", err)
	}
	if launchedCmd != "zls" {
		t.Fatalf("launchedCmd = %q, want zls", launchedCmd)
	}
	h, err := c.Hover(ctx, PathToURI(zigFile), Position{0, 7})
	if err != nil || h == nil {
		t.Fatalf("Hover on custom zig server failed: %+v, err=%v", h, err)
	}
}

func TestManager_MaxRestartsCapAndDiagnosticsAggregation(t *testing.T) {
	ws := t.TempDir()
	mustWriteFile(t, filepath.Join(ws, "go.mod"), "module example.com/cap\n")
	goFile := filepath.Join(ws, "main.go")
	mustWriteFile(t, goFile, "package main\n")

	var (
		starts  atomic.Int32
		srvMu   sync.Mutex
		servers []*mockLSPServer
	)

	mgr := NewManager(ManagerOptions{
		Registry:    DefaultRegistry(),
		BaseBackoff: 10 * time.Millisecond,
		MaxBackoff:  20 * time.Millisecond,
		MaxRestarts: 2,
		DetectFunc: func(spec ServerSpec, rootPath string) DetectedServer {
			return DetectedServer{Spec: spec, Found: true, Command: "gopls"}
		},
		TransportFactory: TransportFactoryFunc(func(ctx context.Context, cfg LaunchConfig) (Transport, error) {
			n := starts.Add(1)
			cEnd, sEnd := NewPipePair()
			srv := newMockLSPServer(sEnd, SyncIncremental)
			srvMu.Lock()
			servers = append(servers, srv)
			srvMu.Unlock()
			// Crash restarts #2 and #3 shortly after init.
			if n >= 2 {
				go func() {
					time.Sleep(25 * time.Millisecond)
					srv.Close()
				}()
			}
			return NewStreamTransport(cEnd, nil), nil
		}),
	})
	defer func() {
		_ = mgr.StopAll(context.Background())
		srvMu.Lock()
		for _, s := range servers {
			s.Close()
		}
		srvMu.Unlock()
	}()

	ctx := context.Background()
	if _, err := mgr.OpenDocument(ctx, goFile, "package main\n", 1); err != nil {
		t.Fatalf("OpenDocument: %v", err)
	}

	// Push diagnostic from initial server and verify Manager aggregation.
	srvMu.Lock()
	firstSrv := servers[0]
	srvMu.Unlock()
	_ = firstSrv.conn.Notify("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI: PathToURI(goFile),
		Diagnostics: []Diagnostic{{
			Range:    Range{Start: Position{0, 0}, End: Position{0, 7}},
			Severity: SeverityError,
			Message:  "boom",
		}},
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(mgr.DiagnosticsForFile(goFile)) == 1 && len(mgr.AllDiagnostics()) == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := mgr.DiagnosticsForFile(goFile); len(got) != 1 || got[0].Message != "boom" {
		t.Fatalf("DiagnosticsForFile = %+v", got)
	}

	// Trigger crash loop; should stop after MaxRestarts=2 (total starts = 1 initial + 2 restarts = 3).
	firstSrv.Close()

	deadline = time.Now().Add(3 * time.Second)
	hitCap := false
	for time.Now().Before(deadline) {
		sts := mgr.Statuses()
		if len(sts) == 1 && sts[0].State == StateError && sts[0].Restarts == 2 && starts.Load() == 3 {
			hitCap = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !hitCap {
		t.Fatalf("did not hit MaxRestarts cap cleanly: starts=%d statuses=%+v", starts.Load(), mgr.Statuses())
	}
	// Confirm no extra restarts happen after hitting cap.
	time.Sleep(60 * time.Millisecond)
	if got := starts.Load(); got != 3 {
		t.Fatalf("expected starts to stay capped at 3, got %d", got)
	}
}
