//go:build windows

package agentproto

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const createNoWindow = 0x08000000

func hideWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}

func killProcessTree(proc *os.Process) {
	if proc == nil || proc.Pid <= 0 {
		return
	}
	k := exec.Command("taskkill", "/PID", strconvItoa(proc.Pid), "/T", "/F")
	hideWindow(k)
	if err := k.Run(); err != nil {
		_ = proc.Kill()
	}
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func isUsableGitBash(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	low := strings.ToLower(filepath.Clean(p))
	if strings.Contains(low, `\windowsapps\`) || strings.Contains(low, `\system32\`) || strings.Contains(low, `\syswow64\`) {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// detectGitBashPath locates Git for Windows' bash.exe (excluding WSL's
// WindowsApps/System32 bash shims) so Claude Code gets full Bash/AskUserQuestion
// support when spawned on Windows.
func detectGitBashPath() string {
	var cands []string
	if gitExe, err := exec.LookPath("git"); err == nil && gitExe != "" {
		dir := filepath.Dir(gitExe)
		parent := filepath.Dir(dir)
		cands = append(cands,
			filepath.Join(parent, "bin", "bash.exe"),
			filepath.Join(parent, "usr", "bin", "bash.exe"),
		)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cands = append(cands,
			filepath.Join(home, "scoop", "apps", "git", "current", "bin", "bash.exe"),
			filepath.Join(home, "scoop", "apps", "git", "current", "usr", "bin", "bash.exe"),
		)
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		cands = append(cands,
			filepath.Join(local, "Programs", "Git", "bin", "bash.exe"),
			filepath.Join(local, "Programs", "Git", "usr", "bin", "bash.exe"),
		)
	}
	for _, pf := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), `C:\Program Files`, `C:\Program Files (x86)`} {
		if pf != "" {
			cands = append(cands, filepath.Join(pf, "Git", "bin", "bash.exe"))
		}
	}
	for _, c := range cands {
		if isUsableGitBash(c) {
			return filepath.Clean(c)
		}
	}
	return ""
}
