// Package shell picks the user's shell and installs the integration
// scripts that emit OSC 133 prompt marks and OSC 7 working-directory
// reports, which the session router splits blocks on.
package shell

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"

	"gotta/internal/config"
)

//go:embed pwsh.ps1
var pwshIntegration string

//go:embed bash.sh
var bashIntegration string

//go:embed zsh.sh
var zshIntegration string

//go:embed zshenv.sh
var zshenvIntegration string

//go:embed zprofile.sh
var zprofileIntegration string

//go:embed wsl.sh
var wslLauncher string

// Command returns the program and arguments for an interactive shell with
// the integration installed. On Windows: pwsh from PATH, else
// powershell.exe. Elsewhere: $SHELL, falling back to /bin/sh.
// User profiles are loaded — the integration wraps whatever prompt the
// profile defines.
func Command() (path string, args []string, env []string, err error) {
	return CommandFor(os.Getenv("GOTTA_SHELL"))
}

// CommandFor is Command on a named shell from the new-session menu: "pwsh",
// "powershell", "gitbash", "wsl:<distro>"; "" resolves like Command.
func CommandFor(name string) (path string, args []string, env []string, err error) {
	if runtime.GOOS == "windows" {
		return windowsCommand(name)
	}
	return unixCommand()
}

func windowsCommand(name string) (path string, args []string, env []string, err error) {
	switch {
	case name == "gitbash":
		path = cachedGitBash()
		if path == "" {
			return "", nil, nil, fmt.Errorf("shell: Git Bash not found")
		}
		rc, err := writeScript("bash.sh", bashIntegration)
		if err != nil {
			return "", nil, nil, err
		}
		return path, []string{"bash", "--rcfile", winToMsys(rc), "-i"},
			[]string{"GOTTA_CONPTY=1"}, nil
	case strings.HasPrefix(name, "wsl:"):
		distro := name[4:]
		boot, err := writeScript("wsl.sh", wslLauncher)
		if err != nil {
			return "", nil, nil, err
		}
		rc, err := writeScript("bash.sh", bashIntegration)
		if err != nil {
			return "", nil, nil, err
		}
		zdot, err := zshDir()
		if err != nil {
			return "", nil, nil, err
		}
		// WSLENV propagates the named vars into Linux; merge with any
		// existing list rather than duplicating the variable.
		wslenv := "GOTTA_NONCE:GOTTA_CONPTY"
		if have := os.Getenv("WSLENV"); have != "" {
			wslenv = strings.TrimSuffix(have, ":") + ":" + wslenv
		}
		return "wsl.exe", []string{"wsl.exe", "-d", distro, "--exec", "sh",
				winToWsl(boot), winToWsl(rc), winToWsl(zdot)},
			[]string{"WSLENV=" + wslenv}, nil
	}
	script, err := writeScript("integration.ps1", pwshIntegration)
	if err != nil {
		return "", nil, nil, err
	}
	want := "pwsh"
	if name != "" {
		want = name
	}
	path, err = exec.LookPath(want)
	if err != nil && want == "pwsh" {
		path, err = exec.LookPath("powershell.exe")
	}
	if err != nil {
		return "", nil, nil, fmt.Errorf("shell: %q not on PATH: %w", want, err)
	}
	if want == "pwsh" && strings.Contains(strings.ToLower(path), "windowsapps") {
		// The Store AppExecutionAlias can stall CreateProcess while the
		// AppX runtime is busy; the package's real exe does not.
		if real := cachedRealPwsh(); real != "" {
			path = real
		}
	}
	cmd := ". '" + script + "'"
	if extra := os.Getenv("GOTTA_EXTRA_PROFILE"); extra != "" {
		// Test hook: dot-source a profile stand-in before ours, as if
		// the user's profile had installed its own integration.
		cmd = ". '" + extra + "'; " + cmd
	}
	// POWERSHELL_UPDATECHECK=Off: pwsh 7.6.6/7.6.7 lay out their
	// "update available" banner with PadRight lengths computed from the
	// English template, and the zh-Hans third line is longer than the
	// first: PadRight(-17) throws, FailFast ends the shell before the
	// prompt, and Windows answers with the "unknown hard error" dialog
	// (PowerShell/PowerShell#28239). No banner, no crash.
	return path, []string{filepath.Base(path), "-NoLogo", "-NoExit", "-Command", cmd},
		[]string{"POWERSHELL_UPDATECHECK=Off"}, nil
}

func unixCommand() (path string, args []string, env []string, err error) {
	var sh string
	sh = os.Getenv("SHELL")
	if sh == "" {
		sh = "/bin/sh"
	}
	base := filepath.Base(sh)
	switch base {
	case "zsh":
		// A shadow ZDOTDIR whose startup scripts restore the real one and then
		// install the integration, so the user's zsh startup files still run.
		dir, err := zshDir()
		if err != nil {
			return "", nil, nil, err
		}
		env := []string{"__GOTTA_SHADOW_ZDOTDIR=" + dir, "ZDOTDIR=" + dir}
		if orig, ok := os.LookupEnv("ZDOTDIR"); ok {
			env = append(env, "__GOTTA_ORIG_ZDOTDIR="+orig, "__GOTTA_ORIG_ZDOTDIR_SET=1")
		}
		return sh, []string{base, "-i"}, env, nil
	case "bash":
		rc, err := writeScript("bash.sh", bashIntegration)
		if err != nil {
			return "", nil, nil, err
		}
		return sh, []string{base, "--rcfile", rc, "-i"}, nil, nil
	default:
		return sh, []string{base, "-l", "-i"}, nil, nil
	}
}

// cachedRealPwsh, cachedGitBash and cachedWslDistros memoize probes that
// spawn helper processes — a Windows PowerShell for the AppX install
// location, wsl.exe for the distro list — which once took most of every
// session start and every new-session menu open.
var (
	cachedRealPwsh   = sync.OnceValue(realPwsh)
	cachedGitBash    = sync.OnceValue(gitBash)
	cachedWslDistros = sync.OnceValue(wslDistros)
)

// createNoWindow is the CreateProcess flag that keeps a console child
// from getting a console window of its own.
const createNoWindow = 0x08000000

// hidden keeps a console binary (powershell, wsl, ssh) from flashing
// a console window when a GUI app spawns it. HideWindow alone hides the
// window Windows makes; CREATE_NO_WINDOW stops it from being made at
// all, which is what keeps a fast probe from showing a frame at all.
func hidden(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	return cmd
}

func realPwsh() string {
	out, err := hidden(exec.Command("powershell.exe", "-NoProfile", "-Command",
		"(Get-AppxPackage Microsoft.PowerShell).InstallLocation")).Output()
	if err != nil {
		return ""
	}
	p := filepath.Join(strings.TrimSpace(string(out)), "pwsh.exe")
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

func writeScriptFile(p, contents string) error {
	if strings.HasSuffix(p, ".sh") || strings.Contains(filepath.Base(p), ".zsh") || filepath.Base(p) == ".zprofile" {
		contents = strings.ReplaceAll(contents, "\r\n", "\n")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if b, err := os.ReadFile(p); err == nil && string(b) == contents {
		return nil // unchanged across sessions: skip the write
	}
	return os.WriteFile(p, []byte(contents), 0o644)
}

func writeScript(name, contents string) (string, error) {
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, "shell", name)
	if err := writeScriptFile(p, contents); err != nil {
		return "", err
	}
	return p, nil
}

func zshDir() (string, error) {
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	d := filepath.Join(dir, "shell", "zdotdir")
	for _, f := range []struct {
		name, body string
	}{
		{".zshenv", zshenvIntegration},
		{".zprofile", zprofileIntegration},
		{".zshrc", zshIntegration},
	} {
		if err := writeScriptFile(filepath.Join(d, f.name), f.body); err != nil {
			return "", err
		}
	}
	return d, nil
}

// Shell is a launchable shell for the new-session menu.
type Shell struct {
	ID   string // "pwsh", "powershell", "gitbash", "wsl:<distro>"
	Name string
	Path string
}

var (
	availOnce  sync.Once
	availCache []Shell
)

// Available returns the shells on this machine that take our integration
// (cmd.exe cannot do blocks and is out). Memoized so UI frames never walk PATH.
func Available() []Shell {
	availOnce.Do(func() {
		var out []Shell
		if runtime.GOOS != "windows" {
			if sh := os.Getenv("SHELL"); sh != "" {
				out = append(out, Shell{ID: filepath.Base(sh), Name: filepath.Base(sh), Path: sh})
			}
			availCache = out
			return
		}
		if p, err := pwshPath(); err == nil && p != "" {
			out = append(out, Shell{ID: "pwsh", Name: "PowerShell 7", Path: p})
		}
		if p, err := exec.LookPath("powershell.exe"); err == nil {
			out = append(out, Shell{ID: "powershell", Name: "Windows PowerShell", Path: p})
		}
		if p := cachedGitBash(); p != "" {
			out = append(out, Shell{ID: "gitbash", Name: "Git Bash", Path: p})
		}
		for _, d := range cachedWslDistros() {
			out = append(out, Shell{ID: "wsl:" + d, Name: "WSL " + d, Path: "wsl.exe"})
		}
		availCache = out
	})
	return append([]Shell(nil), availCache...)
}

func pwshPath() (string, error) {
	p, err := exec.LookPath("pwsh")
	if err != nil {
		return "", err
	}
	if strings.Contains(strings.ToLower(p), "windowsapps") {
		if real := cachedRealPwsh(); real != "" {
			return real, nil
		}
	}
	return p, nil
}

// gitBash finds Git for Windows' bash: beside git.exe or in Program Files.
func gitBash() string {
	if p, err := exec.LookPath("git.exe"); err == nil {
		// <Git>\cmd\git.exe → <Git>\bin\bash.exe
		if b := filepath.Join(filepath.Dir(filepath.Dir(p)), "bin", "bash.exe"); fileExists(b) {
			return b
		}
	}
	for _, dir := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)")} {
		if b := filepath.Join(dir, "Git", "bin", "bash.exe"); fileExists(b) {
			return b
		}
	}
	return ""
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// WslDistros lists the WSL distributions installed here, memoized:
// wsl.exe takes a moment to answer, and the list changes rarely.
func WslDistros() []string {
	return cachedWslDistros()
}

// wslDistros parses `wsl.exe -l -q`: UTF-16 lines, one distro each,
// optionally with a " (Default)" marker the list command appends.
func wslDistros() []string {
	out, err := hidden(exec.Command("wsl.exe", "-l", "-q")).Output()
	if err != nil {
		return nil
	}
	return ParseWSLList(out)
}

// ParseWSLList parses `wsl.exe -l -q` output (UTF-16LE, no BOM, or UTF-8).
func ParseWSLList(b []byte) []string {
	var s string
	if len(b) >= 2 && b[1] == 0 {
		u := make([]uint16, 0, len(b)/2)
		for i := 0; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
		}
		s = string(utf16.Decode(u))
	} else {
		s = string(b)
	}
	var out []string
	for _, line := range strings.FieldsFunc(s, func(r rune) bool { return r == '\r' || r == '\n' || r == 0 }) {
		line = strings.TrimSpace(line)
		if i := strings.Index(line, " ("); i > 0 {
			line = strings.TrimSpace(line[:i])
		}
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// winToMsys converts C:\a\b to /c/a/b for Git Bash (MSYS) arguments.
func winToMsys(p string) string {
	p = filepath.ToSlash(p)
	if len(p) > 1 && p[1] == ':' {
		return "/" + strings.ToLower(p[:1]) + p[2:]
	}
	return p
}

// winToWsl converts C:\a\b to /mnt/c/a/b for WSL arguments.
func winToWsl(p string) string {
	p = filepath.ToSlash(p)
	if len(p) > 1 && p[1] == ':' {
		return "/mnt/" + strings.ToLower(p[:1]) + p[2:]
	}
	return p
}
