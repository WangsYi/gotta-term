//go:build windows

package daemon

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestDetachedDaemonPowerShellCtrlC(t *testing.T) {
	if _, err := exec.LookPath("powershell.exe"); err != nil {
		t.Skip("no powershell.exe")
	}

	dir := t.TempDir()
	binPath := filepath.Join(t.TempDir(), "gotta-daemon.exe")
	build := exec.Command("go", "build", "-o", binPath, "../../cmd/gotta-daemon")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build gotta-daemon: %v\n%s", err, out)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	cli, err := EnsureLocal(ctx, EnsureOpts{StateDir: dir, Bin: binPath})
	if err != nil {
		t.Fatalf("EnsureLocal: %v", err)
	}
	t.Cleanup(func() {
		sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		_ = cli.Shutdown(sctx)
		_ = cli.Close()
	})

	info, err := cli.CreatePane(ctx, CreatePaneRequest{
		Label: "ps-ctrlc",
		Shell: "powershell",
		Cols:  120,
		Rows:  32,
	})
	if err != nil {
		t.Fatalf("CreatePane: %v", err)
	}

	st, _, err := cli.Attach(ctx, info.ID, 120, 32, true)
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	defer st.Close()

	var mu sync.Mutex
	var out bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := st.Read(buf)
			if n > 0 {
				mu.Lock()
				out.Write(buf[:n])
				mu.Unlock()
			}
			if rerr != nil {
				return
			}
		}
	}()

	waitFor := func(timeout time.Duration, pred func([]byte) bool) bool {
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			mu.Lock()
			ok := pred(out.Bytes())
			mu.Unlock()
			if ok {
				return true
			}
			time.Sleep(50 * time.Millisecond)
		}
		return false
	}

	if !waitFor(10*time.Second, func(b []byte) bool { return bytes.Contains(b, []byte("PS ")) }) {
		mu.Lock()
		got := out.String()
		mu.Unlock()
		t.Fatalf("timed out waiting for PowerShell prompt; got=%q", got)
	}

	if _, err := st.Write([]byte("ping -n 30 127.0.0.1\r")); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	if !waitFor(8*time.Second, func(b []byte) bool {
		return bytes.Contains(b, []byte("TTL="))
	}) {
		mu.Lock()
		got := out.String()
		mu.Unlock()
		t.Fatalf("timed out waiting for ping TTL= output; got=%q", got)
	}

	mu.Lock()
	mark := out.Len()
	mu.Unlock()

	if _, err := st.Write([]byte{3}); err != nil {
		t.Fatalf("write Ctrl+C: %v", err)
	}
	if !waitFor(5*time.Second, func(b []byte) bool {
		if len(b) <= mark {
			return false
		}
		return bytes.Contains(b[mark:], []byte("PS "))
	}) {
		mu.Lock()
		tail := out.String()
		if len(tail) > mark {
			tail = tail[mark:]
		}
		mu.Unlock()
		t.Fatalf("detached daemon PowerShell did not return to prompt after Ctrl+C; tail=%q", tail)
	}
}
