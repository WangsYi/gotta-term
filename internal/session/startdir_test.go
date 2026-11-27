package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A shell asked for no folder starts in the account's own, whatever
// folder this app runs from: a window launched from a shortcut runs in
// its install directory, and every terminal it opened started there.
func TestStartDirIsHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home: %v", err)
	}
	if got := startDir(""); got != home {
		t.Fatalf("startDir(\"\") = %q, want %q", got, home)
	}
	// A named folder still wins: splits and new tabs take the focused
	// pane's cwd.
	if got := startDir("C:/work/gotta"); got != "C:/work/gotta" {
		t.Fatalf("startDir kept %q", got)
	}
}

// The same, through a real shell: the cwd the integration reports must
// be home, not this test binary's directory.
func TestShellWithoutFolderStartsInHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home: %v", err)
	}
	t.Setenv("GOTTA_SHELL", "powershell")
	// The Windows shell lives in a folder that is not always on PATH
	// (this sandbox strips it); the app resolves it the same way.
	if _, err := exec.LookPath("powershell.exe"); err != nil {
		if root := os.Getenv("SystemRoot"); root != "" {
			t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+
				filepath.Join(root, "System32", "WindowsPowerShell", "v1.0"))
		}
	}
	s, err := NewBare(120, 32, "", "")
	if err != nil {
		t.Skipf("no shell: %v", err)
	}
	defer s.Close()
	deadline := time.Now().Add(20 * time.Second)
	for s.CWD() == "" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	got := s.CWD()
	if got == "" {
		t.Skip("shell prompt not reachable")
	}
	if !strings.EqualFold(filepath.Clean(got), filepath.Clean(home)) {
		t.Fatalf("shell started in %q, want %q", got, home)
	}
}
