package pty

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"unsafe"
)

// Spawned shells join the app's job: a crashed or killed app takes
// them out with it instead of leaking pwsh/conhost orphans.
func TestSpawnJoinsJob(t *testing.T) {
	path, err := exec.LookPath("pwsh.exe")
	if err != nil {
		t.Skip("no pwsh")
	}
	p, err := Start(Options{Path: path, Args: []string{path, "-NoProfile", "-Command", "sleep 30"}, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Kill()
	defer p.Close()
	var inJob int32
	if h := job(); h != 0 {
		r, _, _ := procIsProcessInJob.Call(uintptr(p.process), uintptr(h), uintptr(unsafe.Pointer(&inJob)))
		if r == 0 || inJob == 0 {
			t.Fatalf("child %d not in the job", p.Pid())
		}
	}
}

func TestEnsureConPTYLayout(t *testing.T) {
	dir := t.TempDir()
	if err := EnsureConPTYLayout(dir); err != nil {
		t.Fatalf("EnsureConPTYLayout: %v", err)
	}
	dllPath := filepath.Join(dir, "conpty", "conpty.dll")
	exePath := filepath.Join(dir, "conpty", "x64", "OpenConsole.exe")
	for _, p := range []string{dllPath, exePath} {
		st, err := os.Stat(p)
		if err != nil || st.IsDir() || st.Size() == 0 {
			t.Fatalf("expected non-empty %s: st=%v err=%v", p, st, err)
		}
	}

	// Second call must preserve already-present non-empty files rather than overwriting.
	sentinel := []byte("keep-existing-conpty")
	if err := os.WriteFile(dllPath, sentinel, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureConPTYLayout(dir); err != nil {
		t.Fatalf("second EnsureConPTYLayout: %v", err)
	}
	got, err := os.ReadFile(dllPath)
	if err != nil || !bytes.Equal(got, sentinel) {
		t.Fatalf("EnsureConPTYLayout overwrote existing non-empty file: got=%q err=%v", got, err)
	}
}

func TestStartResetsIgnoreCtrlC(t *testing.T) {
	psPath, err := exec.LookPath("powershell.exe")
	if err != nil {
		t.Skip("no powershell.exe")
	}
	// Simulate an outer launcher that set IGNORE_CTRL_C (e.g. CREATE_NEW_PROCESS_GROUP).
	procSetConsoleCtrlHandler.Call(0, 1)
	defer procSetConsoleCtrlHandler.Call(0, 0)

	p, err := Start(Options{
		Path: psPath,
		Args: []string{"powershell.exe", "-NoLogo", "-NoProfile"},
		Cols: 120,
		Rows: 32,
	})
	if err != nil {
		t.Fatalf("pty.Start: %v", err)
	}
	defer func() {
		_ = p.Kill()
		_ = p.Close()
	}()

	var mu sync.Mutex
	var out bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := p.Read(buf)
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

	if _, err := p.Write([]byte("ping -n 30 127.0.0.1\r")); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	if !waitFor(8*time.Second, func(b []byte) bool {
		return bytes.Contains(b, []byte("127.0.0.1")) && bytes.Contains(b, []byte("TTL="))
	}) {
		mu.Lock()
		got := out.String()
		mu.Unlock()
		t.Fatalf("timed out waiting for ping TTL= output; got=%q", got)
	}

	mu.Lock()
	mark := out.Len()
	mu.Unlock()

	if _, err := p.Write([]byte{3}); err != nil {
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
		t.Fatalf("PowerShell did not return to prompt after Ctrl+C (IGNORE_CTRL_C leaked); tail=%q", tail)
	}
}
