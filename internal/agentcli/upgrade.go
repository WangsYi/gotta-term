package agentcli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	defaultUpgradeTimeout = 120 * time.Second
	maxUpgradeOutputBytes = 16 * 1024
)

// UpgradePlan describes the exact command required to upgrade an installed
// coding-agent CLI in its detected package manager or native updater.
type UpgradePlan struct {
	Supported  bool     `json:"supported"`
	Method     string   `json:"method"`
	Command    []string `json:"command,omitempty"`
	DisplayCmd string   `json:"display_cmd,omitempty"`
	ShellCmd   string   `json:"shell_cmd,omitempty"`
	Reason     string   `json:"reason,omitempty"`
}

// UpgradeResult captures the outcome of running an UpgradePlan.
type UpgradeResult struct {
	Command string
	Output  string
	Err     error
}

// BuildUpgradePlan computes the upgrade command for ag based on its detected
// InstallMethod and InstallPackage (falling back to preset metadata).
func BuildUpgradePlan(ag DetectedAgent) UpgradePlan {
	method := ag.InstallMethod
	if method == "" {
		method, _ = DetectInstallMethod(ag.Preset, ag.Path, ag.RealPath, "", ag.InstallPackage)
	}
	pkg := strings.TrimSpace(ag.InstallPackage)

	var cmd []string
	switch method {
	case InstallNative:
		if len(ag.Preset.Install.NativeUpdateArgs) == 0 {
			return UpgradePlan{
				Supported: false,
				Method:    method,
				Reason:    "no native update command declared",
			}
		}
		bin := firstNonEmpty(ag.Path, firstBinary(ag.Preset))
		cmd = append([]string{bin}, ag.Preset.Install.NativeUpdateArgs...)
	case InstallNPM:
		target := firstNonEmpty(pkg, ag.Preset.Install.NpmPkg)
		if target == "" {
			return UpgradePlan{Supported: false, Method: method, Reason: "unknown npm package"}
		}
		cmd = []string{"npm", "install", "-g", target + "@latest"}
	case InstallPNPM:
		target := firstNonEmpty(pkg, ag.Preset.Install.NpmPkg)
		if target == "" {
			return UpgradePlan{Supported: false, Method: method, Reason: "unknown pnpm package"}
		}
		cmd = []string{"pnpm", "add", "-g", target + "@latest"}
	case InstallYarn:
		target := firstNonEmpty(pkg, ag.Preset.Install.NpmPkg)
		if target == "" {
			return UpgradePlan{Supported: false, Method: method, Reason: "unknown yarn package"}
		}
		cmd = []string{"yarn", "global", "add", target + "@latest"}
	case InstallBun:
		target := firstNonEmpty(pkg, ag.Preset.Install.NpmPkg)
		if target == "" {
			return UpgradePlan{Supported: false, Method: method, Reason: "unknown bun package"}
		}
		cmd = []string{"bun", "add", "-g", target + "@latest"}
	case InstallScoop:
		target := firstNonEmpty(pkg, ag.Preset.Install.ScoopApp, firstBinary(ag.Preset))
		if target == "" {
			return UpgradePlan{Supported: false, Method: method, Reason: "unknown scoop app"}
		}
		cmd = []string{"scoop", "update", target}
	case InstallBrew:
		target := firstNonEmpty(pkg, ag.Preset.Install.BrewFormula, firstBinary(ag.Preset))
		if target == "" {
			return UpgradePlan{Supported: false, Method: method, Reason: "unknown brew formula"}
		}
		cmd = []string{"brew", "upgrade", target}
	case InstallUV:
		target := firstNonEmpty(pkg, ag.Preset.Install.PyPIPkg)
		if target == "" {
			return UpgradePlan{Supported: false, Method: method, Reason: "unknown uv tool package"}
		}
		cmd = []string{"uv", "tool", "upgrade", target}
	case InstallPipx:
		target := firstNonEmpty(pkg, ag.Preset.Install.PyPIPkg)
		if target == "" {
			return UpgradePlan{Supported: false, Method: method, Reason: "unknown pipx package"}
		}
		cmd = []string{"pipx", "upgrade", target}
	case InstallPip:
		target := firstNonEmpty(pkg, ag.Preset.Install.PyPIPkg)
		if target == "" {
			return UpgradePlan{Supported: false, Method: method, Reason: "unknown pip package"}
		}
		cmd = []string{"pip", "install", "-U", target}
	case InstallCargo:
		target := firstNonEmpty(pkg, ag.Preset.Install.CargoCrate, firstBinary(ag.Preset))
		if target == "" {
			return UpgradePlan{Supported: false, Method: method, Reason: "unknown cargo crate"}
		}
		cmd = []string{"cargo", "install", target}
	default:
		return UpgradePlan{
			Supported: false,
			Method:    firstNonEmpty(method, InstallManual),
			Reason:    "manual installation",
		}
	}

	displayParts := make([]string, len(cmd))
	shellParts := make([]string, len(cmd))
	for i, part := range cmd {
		displayParts[i] = part
		if strings.ContainsAny(part, " \t") {
			displayParts[i] = `"` + part + `"`
		}
		shellParts[i] = shellQuoteSingle(part)
	}
	return UpgradePlan{
		Supported:  true,
		Method:     method,
		Command:    cmd,
		DisplayCmd: strings.Join(displayParts, " "),
		ShellCmd:   strings.Join(shellParts, " "),
	}
}

func shellQuoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func posixBinDirPrefix(binPath string) string {
	if !strings.HasPrefix(binPath, "/") {
		return ""
	}
	dir := path.Dir(binPath)
	if dir == "" || dir == "/" || dir == "." {
		return ""
	}
	return "PATH=" + shellQuoteSingle(dir) + `:"$PATH"; export PATH; `
}

// UpgradeLocal executes ag's upgrade plan on the local machine without flashing
// a console window, streaming trimmed output lines to onLine.
func UpgradeLocal(ctx context.Context, ag DetectedAgent, onLine func(string)) UpgradeResult {
	plan := BuildUpgradePlan(ag)
	if !plan.Supported {
		return UpgradeResult{Err: fmt.Errorf("%s", plan.Reason)}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDL := ctx.Deadline(); !hasDL {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultUpgradeTimeout)
		defer cancel()
	}

	cmd := buildLocalUpgradeCmd(ctx, plan.Command)
	if ag.Path != "" {
		dir := filepath.Dir(ag.Path)
		if dir != "" && dir != "." {
			env := os.Environ()
			found := false
			for i, kv := range env {
				k, v, ok := strings.Cut(kv, "=")
				if ok && strings.EqualFold(k, "PATH") {
					env[i] = k + "=" + dir + string(os.PathListSeparator) + v
					found = true
					break
				}
			}
			if !found {
				env = append(env, "PATH="+dir)
			}
			cmd.Env = env
		}
	}
	hideWindow(cmd)
	out, err := runStreamingCmd(cmd, onLine)
	return UpgradeResult{
		Command: plan.DisplayCmd,
		Output:  out,
		Err:     err,
	}
}

func buildLocalUpgradeCmd(ctx context.Context, argv []string) *exec.Cmd {
	exe := argv[0]
	args := argv[1:]
	if runtime.GOOS != "windows" {
		return exec.CommandContext(ctx, exe, args...)
	}
	lower := strings.ToLower(exe)
	if strings.HasSuffix(lower, ".ps1") {
		psArgs := append([]string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", exe}, args...)
		return exec.CommandContext(ctx, "powershell.exe", psArgs...)
	}
	needCmd := strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")
	if !needCmd {
		switch lower {
		case "npm", "pnpm", "yarn", "scoop", "npx":
			needCmd = true
		default:
			if resolved, err := exec.LookPath(exe); err == nil {
				rl := strings.ToLower(resolved)
				if strings.HasSuffix(rl, ".cmd") || strings.HasSuffix(rl, ".bat") {
					needCmd = true
				}
			}
		}
	}
	if needCmd {
		comspec := os.Getenv("COMSPEC")
		if comspec == "" {
			comspec = "cmd.exe"
		}
		cmdArgs := append([]string{"/c", exe}, args...)
		return exec.CommandContext(ctx, comspec, cmdArgs...)
	}
	return exec.CommandContext(ctx, exe, args...)
}

// UpgradeWSL executes ag's upgrade plan inside a Windows WSL distro.
func UpgradeWSL(ctx context.Context, distro string, ag DetectedAgent, onLine func(string)) UpgradeResult {
	plan := BuildUpgradePlan(ag)
	if !plan.Supported {
		return UpgradeResult{Err: fmt.Errorf("%s", plan.Reason)}
	}
	if runtime.GOOS != "windows" || strings.TrimSpace(distro) == "" {
		return UpgradeResult{Command: plan.DisplayCmd, Err: fmt.Errorf("wsl unavailable")}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDL := ctx.Deadline(); !hasDL {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultUpgradeTimeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, "wsl.exe", "-d", strings.TrimSpace(distro), "--", "sh", "-s")
	cmd.Stdin = strings.NewReader(PosixPathSetupScript() + posixBinDirPrefix(ag.Path) + plan.ShellCmd + "\n")
	hideWindow(cmd)
	out, err := runStreamingCmd(cmd, onLine)
	return UpgradeResult{
		Command: plan.DisplayCmd,
		Output:  out,
		Err:     err,
	}
}

// UpgradeSSH executes ag's upgrade plan on a remote SSH host via execer.
func UpgradeSSH(ctx context.Context, execer SSHExecer, ag DetectedAgent) UpgradeResult {
	plan := BuildUpgradePlan(ag)
	if !plan.Supported {
		return UpgradeResult{Err: fmt.Errorf("%s", plan.Reason)}
	}
	if execer == nil {
		return UpgradeResult{Command: plan.DisplayCmd, Err: fmt.Errorf("ssh client unavailable")}
	}
	timeout := defaultUpgradeTimeout
	if ctx != nil {
		if dl, ok := ctx.Deadline(); ok {
			if d := time.Until(dl); d > 0 && d < timeout {
				timeout = d
			}
		}
	}
	out, err := execer.Exec(PosixPathSetupScript()+posixBinDirPrefix(ag.Path)+plan.ShellCmd, timeout)
	text := trimTailBytes(stripANSI(string(out)), maxUpgradeOutputBytes)
	return UpgradeResult{
		Command: plan.DisplayCmd,
		Output:  strings.TrimSpace(text),
		Err:     err,
	}
}

func runStreamingCmd(cmd *exec.Cmd, onLine func(string)) (string, error) {
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return "", err
	}

	var (
		mu  sync.Mutex
		buf strings.Builder
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 0, 4096), 64*1024)
		for sc.Scan() {
			line := strings.TrimSpace(stripANSI(sc.Text()))
			if line == "" {
				continue
			}
			mu.Lock()
			if buf.Len() > 0 {
				buf.WriteByte('\n')
			}
			buf.WriteString(line)
			if buf.Len() > maxUpgradeOutputBytes*2 {
				tail := trimTailBytes(buf.String(), maxUpgradeOutputBytes)
				buf.Reset()
				buf.WriteString(tail)
			}
			mu.Unlock()
			if onLine != nil {
				onLine(line)
			}
		}
	}()

	runErr := cmd.Wait()
	_ = pw.Close()
	<-done
	_ = pr.Close()

	mu.Lock()
	out := strings.TrimSpace(trimTailBytes(buf.String(), maxUpgradeOutputBytes))
	mu.Unlock()
	return out, runErr
}

func trimTailBytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return s[len(s)-maxBytes:]
}
