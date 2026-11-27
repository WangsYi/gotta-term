//go:build windows

package workspace

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A plain-terminal pane reports a running command by its shell's child
// process: the toolhelp walk must see the child and leave the console
// host out, or the quit/close confirmations never fire (or always do).
func TestLiveChildFollowsACommand(t *testing.T) {
	if got := liveChild(os.Getpid()); got {
		t.Skip("this test binary already holds a child process")
	}
	cmd := exec.Command("cmd", "/c", "ping -n 20 127.0.0.1 > nul")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot spawn a child here: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})

	// The cache holds an answer for probeTTL, so the first check after
	// spawning may still read the old one.
	deadline := time.Now().Add(10 * time.Second)
	seen := false
	for time.Now().Before(deadline) {
		if names := procsUnderFrom(os.Getpid(), false); hasName(names, "ping.exe") {
			seen = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !seen {
		t.Fatal("the toolhelp walk never saw ping.exe under the test process")
	}

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if liveChild(os.Getpid()) {
			return
		}
		time.Sleep(probeTTL / 2)
	}
	t.Fatal("liveChild stayed false with a command running")
}

func hasName(names map[string]bool, want string) bool {
	for n := range names {
		if strings.EqualFold(n, want) {
			return true
		}
	}
	return false
}

// The shell itself never counts as its own command, and the console
// host is what an idle shell owns — neither says "a command is running".
func TestConsolePlumbingAndSelfAreNotCommands(t *testing.T) {
	for _, n := range []string{"conhost.exe", "OpenConsole.exe", "CONPTY.EXE"} {
		if !consolePlumbing(n) {
			t.Fatalf("%q should count as console plumbing", n)
		}
	}
	for _, n := range []string{"powershell.exe", "ping.exe", "ssh.exe"} {
		if consolePlumbing(n) {
			t.Fatalf("%q is a command, not console plumbing", n)
		}
	}
	if hasName(procsUnderFrom(os.Getpid(), false), selfName()) {
		t.Fatal("procsUnderFrom counted the process itself")
	}
}

func selfName() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if i := strings.LastIndexAny(exe, `\/`); i >= 0 {
		return exe[i+1:]
	}
	return exe
}
