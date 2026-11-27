package herdr

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// sshBinary finds OpenSSH. A GUI app does not inherit a shell's PATH,
// so the Windows system copy is the fallback that actually exists.
func sshBinary() string {
	if p, err := exec.LookPath("ssh"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		if root := os.Getenv("SystemRoot"); root != "" {
			p := filepath.Join(root, "System32", "OpenSSH", "ssh.exe")
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		return "ssh.exe"
	}
	return "ssh"
}
