//go:build windows

package workspace

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// The descendant scan finds an ssh.exe anywhere under the root pid —
// here a real client parked mid-connect two levels deep.
func TestSSHUnderDetects(t *testing.T) {
	bin := sshPath()
	if bin == "" {
		t.Skip("no ssh client")
	}
	cmd := exec.Command("cmd.exe", "/c", bin, "-o", "ConnectTimeout=30", "10.255.255.1")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		t.Skipf("spawn: %v", err)
	}
	defer cmd.Process.Kill()
	deadline := time.Now().Add(10 * time.Second)
	for !sshUnder(os.Getpid()) {
		if time.Now().After(deadline) {
			t.Fatal("nested ssh.exe not detected under the test pid")
		}
		time.Sleep(200 * time.Millisecond)
	}
	cmd.Process.Kill()
	time.Sleep(300 * time.Millisecond)
	if sshUnder(os.Getpid()) {
		t.Fatal("exited ssh still detected")
	}
}
