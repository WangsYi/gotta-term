package agentcli

import (
	"runtime"
	"strings"
)

// LaunchOptions controls how an external coding-agent CLI invocation is built.
type LaunchOptions struct {
	Yolo      bool     `json:"yolo,omitempty"`
	Prompt    string   `json:"prompt,omitempty"`
	ExtraArgs []string `json:"extra_args,omitempty"`
}

// BuildCommand returns the argv slice for executing preset via daemon.CreatePane
// (starting with resolvedPath when non-empty, else preset.Binaries[0]).
func BuildCommand(preset Preset, resolvedPath string, opts LaunchOptions) []string {
	exe := strings.TrimSpace(resolvedPath)
	if exe == "" && len(preset.Binaries) > 0 {
		exe = preset.Binaries[0]
	}
	argv := []string{exe}
	argv = append(argv, preset.DefaultArgs...)
	if opts.Yolo {
		argv = append(argv, preset.YoloArgs...)
	}
	argv = append(argv, opts.ExtraArgs...)
	if prompt := strings.TrimSpace(opts.Prompt); prompt != "" {
		if preset.PromptFlag != "" {
			argv = append(argv, preset.PromptFlag, prompt)
		} else {
			argv = append(argv, prompt)
		}
	}
	return argv
}

// BuildShellLine formats argv as a command line suitable for pasting into an
// interactive PowerShell or POSIX shell.
func BuildShellLine(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	parts := make([]string, len(argv))
	if runtime.GOOS == "windows" {
		for i, a := range argv {
			parts[i] = psQuote(a)
		}
		if len(parts) == 1 && (strings.ContainsAny(argv[0], " \t") || strings.Contains(argv[0], `\`)) {
			return "& " + parts[0]
		}
		if strings.ContainsAny(argv[0], " \t\\/") {
			return "& " + strings.Join(parts, " ")
		}
		return strings.Join(parts, " ")
	}
	for i, a := range argv {
		parts[i] = posixQuote(a)
	}
	return strings.Join(parts, " ")
}

// BuildPosixShellLine formats argv using POSIX shell quoting regardless of
// host OS (used when starting commands inside WSL distros or over SSH).
func BuildPosixShellLine(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = posixQuote(a)
	}
	return strings.Join(parts, " ")
}

func psQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t'\"`$&|;()<>[]{}") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func posixQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t'\"\\$&|;()<>[]{}") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
