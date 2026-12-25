//go:build !windows

package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func resolveCommand(sh string, command []string, dir string) (path string, args []string, extraEnv []string, resolvedDir string, err error) {
	resolvedDir = startDir(dir)
	shTrim := strings.TrimSpace(sh)
	if len(command) == 0 {
		if strings.EqualFold(shTrim, "none") {
			return "", nil, nil, "", fmt.Errorf("daemon: --shell none requires a command")
		}
		bin := shTrim
		if bin == "" {
			bin = strings.TrimSpace(os.Getenv("SHELL"))
		}
		if bin == "" {
			bin = "/bin/sh"
		}
		if !strings.ContainsRune(bin, '/') {
			if p, lookErr := exec.LookPath(bin); lookErr == nil {
				bin = p
			}
		}
		base := filepath.Base(bin)
		return bin, []string{base, "-l", "-i"}, nil, resolvedDir, nil
	}

	if shTrim != "" && !strings.EqualFold(shTrim, "none") {
		bin := shTrim
		if !strings.ContainsRune(bin, '/') {
			if p, lookErr := exec.LookPath(bin); lookErr == nil {
				bin = p
			} else {
				return "", nil, nil, "", fmt.Errorf("daemon: shell %q not found: %w", shTrim, lookErr)
			}
		}
		outArgs := make([]string, 0, len(command)+4)
		outArgs = append(outArgs, filepath.Base(bin), "-c", `exec "$@"`, "_")
		outArgs = append(outArgs, command...)
		return bin, outArgs, nil, resolvedDir, nil
	}

	exe := command[0]
	if !strings.ContainsRune(exe, '/') {
		p, lookErr := exec.LookPath(exe)
		if lookErr != nil {
			return "", nil, nil, "", fmt.Errorf("daemon: command %q not found: %w", exe, lookErr)
		}
		exe = p
	}
	outArgs := make([]string, len(command))
	outArgs[0] = filepath.Base(exe)
	copy(outArgs[1:], command[1:])
	return exe, outArgs, nil, resolvedDir, nil
}

func envKeyEqual(a, b string) bool {
	return a == b
}
