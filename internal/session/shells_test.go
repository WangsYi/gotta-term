package session

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestGitBashIntegration(t *testing.T) {
	s, err := NewAt(120, 30, "gitbash", "")
	if err != nil {
		t.Skip("no git bash:", err)
	}
	defer s.Close()
	deadline := time.Now().Add(30 * time.Second)
	for len(s.CWD()) == 0 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if s.CWD() == "" {
		t.Skip("git bash prompt not reachable")
	}
	b := s.Submit("echo gb-ok")
	if b == nil {
		t.Fatal("submit rejected")
	}
	for b.Running() {
		time.Sleep(50 * time.Millisecond)
	}
	if strings.TrimSpace(b.Output()) != "gb-ok" || b.ExitCode() != 0 {
		t.Fatalf("out=%q exit=%d", b.Output(), b.ExitCode())
	}
}

func TestWSLIntegration(t *testing.T) {
	t.Setenv("DISABLE_AUTO_UPDATE", "true")
	if cur := os.Getenv("WSLENV"); cur != "" {
		t.Setenv("WSLENV", cur+":DISABLE_AUTO_UPDATE")
	} else {
		t.Setenv("WSLENV", "DISABLE_AUTO_UPDATE")
	}
	s, err := NewAt(120, 30, "wsl:archlinux", "")
	if err != nil {
		t.Skip("no wsl:", err)
	}
	defer s.Close()
	deadline := time.Now().Add(30 * time.Second)
	for len(s.CWD()) == 0 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if s.CWD() == "" {
		t.Skip("wsl prompt not reachable")
	}
	b := s.Submit("echo wsl-ok")
	if b == nil {
		t.Fatal("submit rejected")
	}
	for b.Running() {
		time.Sleep(50 * time.Millisecond)
	}
	out := strings.TrimSpace(b.Output())
	// A distro whose login shell is zsh can leave its PROMPT_EOL_MARK after
	// the output; it is prompt rendering, not part of the command's result.
	if (out != "wsl-ok" && out != "wsl-ok\n%") || b.ExitCode() != 0 {
		t.Fatalf("out=%q exit=%d", b.Output(), b.ExitCode())
	}
}
