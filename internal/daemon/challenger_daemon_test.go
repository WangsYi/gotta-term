package daemon

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestChallenger_ConcurrentAttachDetachAndResize(t *testing.T) {
	dir := t.TempDir()
	srv, err := NewServer(Options{StateDir: dir, Host: "local"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cli, err := DialStateDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	p, err := cli.CreatePane(ctx, CreatePaneRequest{
		Label:   "conc-pane",
		Command: stayOpenCmd("CONC_READY"),
	})
	if err != nil {
		t.Fatal(err)
	}

	const workers = 6
	const iters = 4
	var wg sync.WaitGroup
	errs := make(chan error, workers*iters)

	for w := 0; w < workers; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				st, _, err := cli.Attach(ctx, p.ID, 80+w, 24+i, true)
				if err != nil {
					errs <- fmt.Errorf("attach w=%d i=%d: %w", w, i, err)
					return
				}
				_ = st.Resize(90+w, 25+i, 720, 400)
				_, _ = st.Write([]byte(""))
				_ = st.Close()
				// Second Close must be idempotent.
				_ = st.Close()
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	insp, err := cli.InspectPane(ctx, p.ID)
	if err != nil || !insp.Running {
		t.Fatalf("pane did not survive concurrent attach/detach: insp=%+v err=%v", insp, err)
	}
	_ = cli.KillPane(ctx, p.ID)
}

func TestChallenger_StaleAndMalformedStateRecovery(t *testing.T) {
	dir := t.TempDir()

	// Find an ephemeral port that is immediately closed (stale addr).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	// 1. Stale daemon.json pointing to dead PID + closed TCP port.
	if err := writeState(dir, DaemonState{
		Addr:  closedAddr,
		Token: "stale-tok",
		PID:   999999,
		Host:  "local",
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if cli, err := DialStateDir(ctx, dir); err == nil {
		_ = cli.Close()
		t.Fatalf("expected DialStateDir to fail against stale closed addr")
	}

	// 2. Starting NewServer overwrites stale daemon.json cleanly.
	srv, err := NewServer(Options{StateDir: dir, Host: "local"})
	if err != nil {
		t.Fatalf("NewServer over stale state: %v", err)
	}
	cli, err := DialStateDir(ctx, dir)
	if err != nil {
		srv.Close()
		t.Fatalf("DialStateDir after NewServer recovery: %v", err)
	}
	if err := cli.Ping(ctx); err != nil {
		cli.Close()
		srv.Close()
		t.Fatalf("Ping recovered server: %v", err)
	}
	cli.Close()

	// 3. removeStateIfOwned respects PID ownership.
	removeStateIfOwned(dir, 999999)
	if _, err := ReadState(dir); err != nil {
		srv.Close()
		t.Fatalf("removeStateIfOwned(wrongPID) deleted active server state: %v", err)
	}

	srv.Close()
	if _, err := os.Stat(filepath.Join(dir, stateFileName)); !os.IsNotExist(err) {
		t.Fatalf("expected srv.Close() to remove owned daemon.json, err=%v", err)
	}

	// 4. Malformed daemon.json fails ReadState/DialStateDir cleanly.
	if err := os.WriteFile(filepath.Join(dir, stateFileName), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadState(dir); err == nil {
		t.Fatalf("expected ReadState error on malformed JSON")
	}
	if _, err := DialStateDir(ctx, dir); err == nil {
		t.Fatalf("expected DialStateDir error on malformed JSON")
	}
}
