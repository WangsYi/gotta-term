//go:build windows

package workspace

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"gotta/internal/session"
	"gotta/internal/termview"
	"gotta/internal/theme"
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
	for _, n := range []string{
		"conhost.exe", "OpenConsole.exe", "CONPTY.EXE",
		"wslhost.exe", "WSLRELAY.EXE", "wslservice.exe", "wsl.exe",
	} {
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

type mockPromptStream struct {
	r    *io.PipeReader
	w    *io.PipeWriter
	done chan struct{}
}

func newMockPromptStream() *mockPromptStream {
	pr, pw := io.Pipe()
	return &mockPromptStream{r: pr, w: pw, done: make(chan struct{})}
}

func (m *mockPromptStream) Read(p []byte) (int, error)             { return m.r.Read(p) }
func (m *mockPromptStream) Write(p []byte) (int, error)            { return len(p), nil }
func (m *mockPromptStream) Resize(cols, rows, w, h int) error      { return nil }
func (m *mockPromptStream) Exited() <-chan struct{}                { return m.done }
func (m *mockPromptStream) Close() error {
	select {
	case <-m.done:
	default:
		close(m.done)
	}
	_ = m.w.Close()
	return m.r.Close()
}
func (m *mockPromptStream) Pid() int { return 0 }

func TestCommandRunningUsesPromptMarksForBareShell(t *testing.T) {
	ms := newMockPromptStream()
	sess, err := session.NewStream(ms, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	tp, err := termview.NewOn(sess, theme.Dark)
	if err != nil {
		t.Fatal(err)
	}
	if commandRunning(tp) {
		t.Fatal("fresh stream without prompt marks or pid should not count as running")
	}

	writeSeq := func(seq string, wantRunning bool) {
		_, _ = ms.w.Write([]byte(seq))
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if got := commandRunning(tp); got == wantRunning {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("after %q, commandRunning = %v, want %v", seq, commandRunning(tp), wantRunning)
	}
	writeSeq("\x1b]133;A\x07", false)
	writeSeq("\x1b]133;C\x07", true)
	writeSeq("\x1b]133;D;0\x07", false)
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
