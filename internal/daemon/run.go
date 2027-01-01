package daemon

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gotta/internal/config"
)

// EnsureOpts configures EnsureLocal when discovering or starting the local daemon.
type EnsureOpts struct {
	StateDir   string
	AutoResume bool
	Bin        string // overrides os.Executable() when specified
}

// EnsureLocal connects to an already-running local daemon if healthy, or spawns a
// detached `--daemon` process and waits until it accepts connections.
func EnsureLocal(ctx context.Context, opts EnsureOpts) (*Client, error) {
	if opts.StateDir == "" {
		opts.StateDir = DefaultStateDir()
	}
	if cli, err := DialStateDir(ctx, opts.StateDir); err == nil {
		if pingErr := cli.Ping(ctx); pingErr == nil {
			wantVer := strings.TrimSpace(config.CurrentVersion())
			if info, ierr := cli.ServerInfo(ctx); ierr == nil &&
				wantVer != "" && info.Version != "" && info.Version != wantVer &&
				info.Panes == 0 && info.AgentSessions == 0 {
				_ = cli.Shutdown(ctx)
				_ = cli.Close()
				time.Sleep(200 * time.Millisecond)
			} else {
				return cli, nil
			}
		} else {
			_ = cli.Close()
		}
	}

	bin := strings.TrimSpace(opts.Bin)
	if bin == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("daemon: resolve executable: %w", err)
		}
		bin = exe
	}
	args := buildSpawnArgs(bin, opts.StateDir, opts.AutoResume)
	if err := spawnDetachedProcess(bin, args); err != nil {
		return nil, fmt.Errorf("daemon: spawn: %w", err)
	}

	deadline := time.Now().Add(6 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if cli, err := DialStateDir(ctx, opts.StateDir); err == nil {
			if pingErr := cli.Ping(ctx); pingErr == nil {
				return cli, nil
			} else {
				lastErr = pingErr
				_ = cli.Close()
			}
		} else {
			lastErr = err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, fmt.Errorf("daemon: timed out waiting for local daemon (%v)", lastErr)
}

func buildSpawnArgs(bin, stateDir string, autoResume bool) []string {
	var args []string
	base := strings.ToLower(filepath.Base(bin))
	if !strings.HasPrefix(base, "gotta-daemon") {
		args = append(args, "--daemon")
	}
	args = append(args, "--state-dir", stateDir)
	if autoResume {
		args = append(args, "--auto-resume")
	}
	return args
}

// RunForeground runs a daemon server in the foreground until ctx cancels,
// SIGINT/SIGTERM arrives, or server.shutdown RPC is invoked.
func RunForeground(ctx context.Context, opts Options) error {
	resetConsoleCtrlHandler()
	srv, err := NewServer(opts)
	if err != nil {
		return err
	}
	defer srv.Close()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case <-ctx.Done():
	case <-sigCh:
	case <-srv.ShutdownWait():
	}
	return nil
}
