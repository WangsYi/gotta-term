package session

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"gotta/internal/shell"
)

func TestWSLBashIntegrationStartsWithoutCRLFErrors(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL test runs on Windows")
	}
	distro := ""
	for _, d := range shell.WslDistros() {
		if exec.Command("wsl.exe", "-d", d, "--exec", "sh", "-c", "command -v bash").Run() == nil {
			distro = d
			break
		}
	}
	if distro == "" {
		t.Skip("no WSL distro with bash installed")
	}

	t.Setenv("APPDATA", t.TempDir())
	_, args, _, err := shell.CommandFor("wsl:" + distro)
	if err != nil {
		t.Fatal(err)
	}
	args = []string{"wsl.exe", "-d", distro, "--cd", "~", "--exec", "bash", "--rcfile", args[6], "-i"}
	s, err := NewRaw("wsl.exe", args, 120, 30)
	if err != nil {
		t.Fatalf("start WSL bash: %v", err)
	}
	defer s.Close()

	s.SendInput([]byte("printf 'GOTTA_BASH_%s\\n' OK\r"))
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(s.InitTerm().Text(), "GOTTA_BASH_OK") && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	text := s.InitTerm().Text()
	if !strings.Contains(text, "GOTTA_BASH_OK") {
		t.Fatalf("bash never accepted a command; screen=%q", text)
	}
	for _, bad := range []string{"command not found", "syntax error", "No such file or directory", "$'\\r'"} {
		if strings.Contains(text, bad) {
			t.Fatalf("WSL bash startup reported %q; screen=%q", bad, text)
		}
	}
}

// TestWSLBareHonorsZshLoginShellAndOSC7 verifies against a real WSL distro whose
// login shell is zsh (e.g. archlinux) that Gotta launches zsh rather than bash,
// restores ZDOTDIR after startup, and receives OSC 7 working-directory updates.
func TestWSLBareHonorsZshLoginShellAndOSC7(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL test runs on Windows")
	}
	distro := ""
	for _, d := range shell.WslDistros() {
		out, err := exec.Command("wsl.exe", "-d", d, "--exec", "sh", "-c", `getent passwd "$(id -un)" | cut -d: -f7`).Output()
		if err != nil {
			continue
		}
		if strings.HasSuffix(strings.TrimSpace(string(out)), "/zsh") {
			distro = d
			break
		}
	}
	if distro == "" {
		t.Skip("no WSL distro with zsh login shell installed")
	}

	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("DISABLE_AUTO_UPDATE", "true")
	if cur := os.Getenv("WSLENV"); cur != "" {
		t.Setenv("WSLENV", cur+":DISABLE_AUTO_UPDATE")
	} else {
		t.Setenv("WSLENV", "DISABLE_AUTO_UPDATE")
	}
	s, err := NewBare(120, 30, "wsl:"+distro, "")
	if err != nil {
		t.Fatalf("NewBare(wsl:%s): %v", distro, err)
	}
	defer s.Close()

	deadline := time.Now().Add(20 * time.Second)
	for s.CWD() == "" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if s.CWD() == "" {
		t.Fatalf("zsh initial OSC 7 CWD never arrived; screen=%q", s.InitTerm().Text())
	}

	s.SendInput([]byte("printf 'GOTTA_%s=%s|%s|%s\\n' CHECK \"$ZSH_VERSION\" \"$SHELL\" \"${ZDOTDIR-UNSET}\"\r"))
	deadline = time.Now().Add(15 * time.Second)
	var line string
	for time.Now().Before(deadline) {
		txt := s.InitTerm().Text()
		for _, ln := range strings.Split(txt, "\n") {
			ln = strings.TrimSpace(ln)
			if strings.HasPrefix(ln, "GOTTA_CHECK=") {
				line = ln
				break
			}
		}
		if line != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if line == "" {
		t.Fatalf("timed out waiting for GOTTA_CHECK; screen=%q", s.InitTerm().Text())
	}
	parts := strings.Split(strings.TrimPrefix(line, "GOTTA_CHECK="), "|")
	if len(parts) != 3 || parts[0] == "" || !strings.HasSuffix(parts[1], "/zsh") || parts[2] != "UNSET" {
		t.Fatalf("unexpected zsh check output %q (want <ver>|.../zsh|UNSET)", line)
	}

	s.SendInput([]byte("cd /tmp\r"))
	deadline = time.Now().Add(10 * time.Second)
	for s.CWD() != "/tmp" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if s.CWD() != "/tmp" {
		t.Fatalf("cwd after cd /tmp = %q, want /tmp; screen=%q", s.CWD(), s.InitTerm().Text())
	}
	for _, bad := range []string{"command not found", "syntax error", "No such file or directory"} {
		if strings.Contains(s.InitTerm().Text(), bad) {
			t.Fatalf("WSL startup reported %q; screen=%q", bad, s.InitTerm().Text())
		}
	}
}
