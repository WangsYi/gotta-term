package session

import (
	"testing"
	"time"
)

func TestShellExit(t *testing.T) {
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
	s.Submit("exit")
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-s.pty.Exited():
			t.Log("pty exited")
			time.Sleep(2 * time.Second)
			if !s.Exited() {
				t.Error("pty exited but session.exited false")
			}
			return
		default:
		}
		if s.Exited() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("session never exited")
}
