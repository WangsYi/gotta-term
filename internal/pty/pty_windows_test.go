package pty

import (
	"os/exec"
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
