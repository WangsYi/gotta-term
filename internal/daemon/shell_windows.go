//go:build windows

package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gotta/internal/agentproto"
	"gotta/internal/shell"
)

func resolveCommand(sh string, command []string, dir string) (path string, args []string, extraEnv []string, resolvedDir string, err error) {
	shTrim := strings.TrimSpace(sh)
	if len(command) == 0 {
		if strings.EqualFold(shTrim, "none") {
			return "", nil, nil, "", fmt.Errorf("daemon: --shell none requires a command")
		}
		path, args, extraEnv, err = shell.CommandFor(shTrim)
		if err != nil {
			return "", nil, nil, "", err
		}
		if strings.HasPrefix(shTrim, "wsl:") {
			if dir == "" {
				dir = "~"
			}
			args = wslDirArg(args, dir)
			return path, args, extraEnv, "", nil
		}
		return path, args, extraEnv, startDir(dir), nil
	}

	resolvedDir = startDir(dir)
	if shTrim != "" && !strings.EqualFold(shTrim, "none") {
		if distro, ok := strings.CutPrefix(shTrim, "wsl:"); ok {
			wslBin := "wsl.exe"
			if p, lookErr := exec.LookPath(wslBin); lookErr == nil {
				wslBin = p
			}
			wslArgs := []string{"wsl.exe"}
			if distro != "" {
				wslArgs = append(wslArgs, "-d", distro)
			}
			if dir != "" {
				wslArgs = append(wslArgs, "--cd", dir)
			}
			wslArgs = append(wslArgs, "--exec")
			wslArgs = append(wslArgs, command...)
			return wslBin, wslArgs, nil, "", nil
		}
		shPath, _, shEnv, shErr := shell.CommandFor(shTrim)
		if shErr == nil && shPath != "" {
			base := strings.ToLower(filepath.Base(shPath))
			switch {
			case base == "cmd.exe" || base == "cmd":
				cmdArgs := make([]string, 0, len(command)+3)
				cmdArgs = append(cmdArgs, filepath.Base(shPath), "/d", "/c")
				cmdArgs = append(cmdArgs, command...)
				return shPath, cmdArgs, shEnv, resolvedDir, nil
			case strings.Contains(base, "bash") || base == "sh.exe" || base == "sh":
				cmdArgs := make([]string, 0, len(command)+4)
				cmdArgs = append(cmdArgs, filepath.Base(shPath), "-lc", `exec "$@"`, "_")
				cmdArgs = append(cmdArgs, command...)
				return shPath, cmdArgs, shEnv, resolvedDir, nil
			case strings.Contains(base, "pwsh") || strings.Contains(base, "powershell"):
				var quoted []string
				for _, a := range command {
					quoted = append(quoted, "'"+strings.ReplaceAll(a, "'", "''")+"'")
				}
				cmdArgs := []string{filepath.Base(shPath), "-NoLogo", "-Command", "& " + strings.Join(quoted, " ")}
				return shPath, cmdArgs, shEnv, resolvedDir, nil
			}
		}
	}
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
		if resolvedExe, resolvedArgs, ok := agentproto.ResolveWindowsShim(exe, command[1:]); ok {
			outArgs := make([]string, 0, len(resolvedArgs)+1)
			outArgs = append(outArgs, filepath.Base(resolvedExe))
			outArgs = append(outArgs, resolvedArgs...)
			return resolvedExe, outArgs, nil, resolvedDir, nil
		}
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
