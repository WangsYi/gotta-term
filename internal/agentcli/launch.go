package agentcli

import (
	"runtime"
	"strings"
)

// LaunchOptions controls how an external coding-agent CLI invocation is built.
type LaunchOptions struct {
	Yolo            bool     `json:"yolo,omitempty"`
	Prompt          string   `json:"prompt,omitempty"`
	ResumeSessionID string   `json:"resume_session_id,omitempty"`
	ContinueLatest  bool     `json:"continue_latest,omitempty"`
	Model           string   `json:"model,omitempty"`
	ExtraArgs       []string `json:"extra_args,omitempty"`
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
	if rid := strings.TrimSpace(opts.ResumeSessionID); rid != "" {
		switch preset.ID {
		case "claude":
			argv = append(argv, "--resume", rid)
		case "codex":
			argv = append(argv, "resume", rid)
		case "pi":
			argv = append(argv, "--session", rid)
		case "gemini":
			argv = append(argv, "--resume", rid)
		}
	} else if opts.ContinueLatest {
		switch preset.ID {
		case "claude", "pi", "opencode":
			argv = append(argv, "--continue")
		case "codex":
			argv = append(argv, "resume", "--last")
		}
	}
	if m := strings.TrimSpace(opts.Model); m != "" {
		switch preset.ID {
		case "claude", "codex", "pi", "gemini", "opencode", "agy":
			argv = append(argv, "--model", m)
		}
	}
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

// WrapPosixLoginShell wraps argv so POSIX environments (WSL / SSH) execute the
// command inside the user's interactive login shell, picking up nvm/fnm/mise/
// volta/zsh PATH configuration before launching #!/usr/bin/env runtimes.
func WrapPosixLoginShell(argv []string) []string {
	line := BuildPosixShellLine(argv)
	if line == "" {
		return nil
	}
	script := `PATH="$PATH:$HOME/.pi/agent/bin:$HOME/.agy/bin:$HOME/.opencode/bin:$HOME/.claude/local:$HOME/.kimi-code/bin:$HOME/.bun/bin:$HOME/.volta/bin:$HOME/.local/share/pnpm:$HOME/.local/share/mise/shims:$HOME/.local/share/fnm/aliases/default/bin:$HOME/.asdf/shims:$HOME/.local/bin:$HOME/.npm-global/bin:$HOME/.cargo/bin:/opt/homebrew/bin:/usr/local/bin"; ` + line
	return []string{"sh", "-lc", `s=${SHELL:-/bin/sh}; exec "$s" -lic "$1"`, "_", script}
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
