package session

import (
	"strings"
	"testing"
	"time"
)

// win32-input-mode key events for Ctrl+C: ConPTY switched input to
// VT mode with ESC[?9001h, which takes keys as ESC[Vk;Sc;Uc;Kd;Cs;Rc_.
var ctrlCSeq = []byte{
	0x1b, '[', '1', '7', ';', '2', '9', ';', '0', ';', '1', ';', '8', ';', '1', '_', // Ctrl down
	0x1b, '[', '6', '7', ';', '4', '6', ';', '3', ';', '1', ';', '8', ';', '1', '_', // C down (Uc=3)
	0x1b, '[', '6', '7', ';', '4', '6', ';', '3', ';', '0', ';', '8', ';', '1', '_', // C up
	0x1b, '[', '1', '7', ';', '2', '9', ';', '0', ';', '0', ';', '0', ';', '1', '_', // Ctrl up
}

func TestCtrlCWin32Mode(t *testing.T) {
	t.Setenv("GOTTA_SHELL", "powershell")
	s, err := New(120, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	deadline := time.Now().Add(20 * time.Second)
	for !s.Exited() && time.Now().Before(deadline) {
		s.mu.Lock()
		ready := s.region == regionInput
		s.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, cmd := range []string{"ping -n 100 127.0.0.1", "Start-Sleep 60", "cmd /c ping -n 100 127.0.0.1"} {
		s.Submit(cmd)
		deadline = time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if r := s.Running(); r != nil && len(r.Output()) > 0 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		s.pty.Write(ctrlCSeq)
		start := time.Now()
		deadline = time.Now().Add(8 * time.Second)
		done := false
		for time.Now().Before(deadline) {
			if s.Running() == nil {
				done = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Logf("%-38q interrupted=%v in %s", cmd, done, time.Since(start).Truncate(time.Millisecond))
	}
}

// Do win32-input-mode keys reach a reading program? Sends "hi\n".
func TestWin32ModeKeys(t *testing.T) {
	t.Setenv("GOTTA_SHELL", "powershell")
	s, err := New(120, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		ready := s.region == regionInput
		s.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.Submit("$n = Read-Host name; echo \"got-$n\"")
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if r := s.Running(); r != nil && strings.Contains(r.Output(), "name") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	keys := []byte{
		0x1b, '[', '7', '2', ';', '3', '5', ';', '1', '0', '4', ';', '1', ';', '0', ';', '1', '_', // h down
		0x1b, '[', '7', '2', ';', '3', '5', ';', '1', '0', '4', ';', '0', ';', '0', ';', '1', '_', // h up
		0x1b, '[', '7', '3', ';', '2', '3', ';', '1', '0', '5', ';', '1', ';', '0', ';', '1', '_', // i down
		0x1b, '[', '7', '3', ';', '2', '3', ';', '1', '0', '5', ';', '0', ';', '0', ';', '1', '_', // i up
		0x1b, '[', '1', '3', ';', '2', '8', ';', '1', '3', ';', '1', ';', '0', ';', '1', '_', // Enter down
		0x1b, '[', '1', '3', ';', '2', '8', ';', '1', '3', ';', '0', ';', '0', ';', '1', '_', // Enter up
	}
	s.pty.Write(keys)
	deadline = time.Now().Add(8 * time.Second)
	got := false
	for time.Now().Before(deadline) {
		if r := s.Running(); r == nil {
			got = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	b := s.Blocks()[len(s.Blocks())-1]
	t.Logf("interrupted/read=%v out=%q", got, b.Output())
	if !strings.Contains(b.Output(), "got-hi") {
		t.Error("win32-mode keys did not reach Read-Host")
	}
}
