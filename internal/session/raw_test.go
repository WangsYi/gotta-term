package session

import (
	"strings"
	"testing"
	"time"
)

func TestRawSSH(t *testing.T) {
	s, err := NewRaw(`C:\Windows\System32\OpenSSH\ssh.exe`, []string{"ssh", "10.0.0.5"}, 120, 32)
	if err != nil {
		t.Fatalf("NewRaw: %v", err)
	}
	defer s.Close()
	time.Sleep(4 * time.Second)
	if s.InitTerm() == nil {
		t.Fatal("no init term")
	}
	if s.Exited() {
		t.Fatal("ssh exited early")
	}
	if s.Submit("ls") != nil {
		t.Fatal("submit accepted on a raw session")
	}
}

// A bare shell session (NewBare) keeps its integration marks — cwd
// still arrives — but refuses blocks like a raw one.
func TestBareShell(t *testing.T) {
	t.Setenv("GOTTA_SHELL", "powershell")
	s, err := NewBare(120, 32, "", "")
	if err != nil {
		t.Fatalf("NewBare: %v", err)
	}
	defer s.Close()
	if !s.Bare() || s.Raw() {
		t.Fatal("bare shell should be bare, not raw")
	}
	if s.InitTerm() == nil {
		t.Fatal("bare session has no live terminal")
	}
	if b := s.Submit("ls"); b != nil {
		t.Fatal("submit accepted on a bare session")
	}
	deadline := time.Now().Add(15 * time.Second)
	for s.CWD() == "" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if s.CWD() == "" {
		t.Fatal("bare shell's cwd mark never arrived")
	}
}

// Output and exit both surface on a raw session (ssh -V prints and
// ends right away).
func TestRawOutAndExit(t *testing.T) {
	s, err := NewRaw(`C:\Windows\System32\OpenSSH\ssh.exe`, []string{"ssh", "-V"}, 120, 32)
	if err != nil {
		t.Fatalf("NewRaw: %v", err)
	}
	defer s.Close()
	deadline := time.Now().Add(10 * time.Second)
	for !s.Exited() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if !s.Exited() {
		t.Fatal("ssh -V still running")
	}
	txt := s.InitTerm().Text()
	if !strings.Contains(txt, "OpenSSH") {
		t.Fatalf("init text %q", txt)
	}
}
