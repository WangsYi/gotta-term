//go:build windows

package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gotta/internal/shell"
)

func resolveCommand(sh string, command []string, dir string) (path string, args []string, extraEnv []string, resolvedDir string, err error) {
	if len(command) == 0 {
		path, args, extraEnv, err = shell.CommandFor(sh)
		if err != nil {
			return "", nil, nil, "", err
		}
		if strings.HasPrefix(sh, "wsl:") {
			if dir == "" {
				dir = "~"
			}
			args = wslDirArg(args, dir)
			return path, args, extraEnv, "", nil
		}
		return path, args, extraEnv, startDir(dir), nil
	}

	resolvedDir = startDir(dir)
	exe := command[0]
	if _, statErr := os.Stat(exe); statErr != nil {
		if p, lookErr := exec.LookPath(exe); lookErr == nil {
			exe = p
		} else {
			return "", nil, nil, "", fmt.Errorf("daemon: command %q not found: %w", command[0], lookErr)
		}
	}
	lower := strings.ToLower(exe)
	if strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat") {
		comspec := os.Getenv("COMSPEC")
		if comspec == "" {
			comspec = "cmd.exe"
		}
		if p, lookErr := exec.LookPath(comspec); lookErr == nil {
			comspec = p
		}
		cmdArgs := make([]string, 0, len(command)+3)
		cmdArgs = append(cmdArgs, filepath.Base(comspec), "/d", "/c", exe)
		cmdArgs = append(cmdArgs, command[1:]...)
		return comspec, cmdArgs, nil, resolvedDir, nil
	}
	outArgs := make([]string, len(command))
	outArgs[0] = filepath.Base(exe)
	copy(outArgs[1:], command[1:])
	return exe, outArgs, nil, resolvedDir, nil
}

func wslDirArg(args []string, dir string) []string {
	out := make([]string, 0, len(args)+2)
	for _, a := range args {
		if a == "--exec" {
			out = append(out, "--cd", dir)
		}
		out = append(out, a)
	}
	return out
}

func envKeyEqual(a, b string) bool {
	return strings.EqualFold(a, b)
}
