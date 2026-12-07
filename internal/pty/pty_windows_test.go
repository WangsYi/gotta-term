package pty

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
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
