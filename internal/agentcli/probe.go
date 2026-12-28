package agentcli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	EnvLocal = "local"
	EnvWSL   = "wsl"
	EnvSSH   = "ssh"
)

// EnvProbeResult captures the OS metadata, installed coding-agent CLIs with
// versions, and Gotta SKILL.md state for one environment (local, WSL, or SSH).
type EnvProbeResult struct {
	TargetID string          `json:"target_id"`
	Kind     string          `json:"kind"`
	HomeDir  string          `json:"home_dir,omitempty"`
	OS       string          `json:"os,omitempty"`
	Arch     string          `json:"arch,omitempty"`
	Agents   []DetectedAgent `json:"agents"`
	ProbedAt time.Time       `json:"probed_at"`
	Err      string          `json:"err,omitempty"`
}

// SSHExecer runs a one-shot shell script over an existing SSH session.
type SSHExecer interface {
	Exec(script string, timeout time.Duration) ([]byte, error)
}

var semverRe = regexp.MustCompile(`v?(\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?)`)

// ParseVersionOutput extracts a clean version string from a CLI `--version`
// output line (e.g. "claude 1.0.52 (Claude Code)" -> "1.0.52").
func ParseVersionOutput(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if m := semverRe.FindStringSubmatch(s); len(m) == 2 {
		return m[1]
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	tok := strings.TrimPrefix(fields[len(fields)-1], "v")
	if len(tok) > 24 {
		tok = tok[:24]
	}
	return tok
}

// ProbeLocal scans the local machine for installed coding-agent CLIs, probes
// their versions concurrently without flashing console windows, and reads
// local Gotta SKILL.md statuses.
func ProbeLocal(ctx context.Context) EnvProbeResult {
	home, _ := os.UserHomeDir()
	res := EnvProbeResult{
		TargetID: "local",
		Kind:     EnvLocal,
		HomeDir:  home,
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		Agents:   DetectLocal(ctx),
		ProbedAt: time.Now(),
	}
	skills := map[string]SkillTargetStatus{}
	for _, st := range SkillStatus(home) {
		skills[st.Agent] = st
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for i := range res.Agents {
		if st, ok := skills[res.Agents[i].Preset.ID]; ok {
			res.Agents[i].SkillInstalled = st.Installed
			res.Agents[i].SkillCurrent = st.Current
		}
		if !res.Agents[i].Installed || res.Agents[i].Path == "" {
			continue
		}
		wg.Add(1)
		go func(idx int, bin string, preset Preset) {
			defer wg.Done()
			ver := probeLocalBinaryVersion(ctx, bin)
			method, pkg, realPath := InspectLocalInstall(preset, bin)
			mu.Lock()
			if ver != "" {
				res.Agents[idx].Version = ver
			}
			res.Agents[idx].InstallMethod = method
			res.Agents[idx].InstallPackage = pkg
			res.Agents[idx].RealPath = realPath
			mu.Unlock()
		}(i, res.Agents[i].Path, res.Agents[i].Preset)
	}
	wg.Wait()
	return res
}

func probeLocalBinaryVersion(ctx context.Context, bin string) string {
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	var cmd *exec.Cmd
	lower := strings.ToLower(bin)
	if runtime.GOOS == "windows" && (strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")) {
		comspec := os.Getenv("COMSPEC")
		if comspec == "" {
			comspec = "cmd.exe"
		}
		cmd = exec.CommandContext(pctx, comspec, "/c", bin, "--version")
	} else {
		cmd = exec.CommandContext(pctx, bin, "--version")
	}
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil && out.Len() == 0 {
		return ""
	}
	return ParseVersionOutput(out.String())
}

// PosixPathSetupScript returns a POSIX sh snippet that enriches PATH with the
// user's login-shell PATH and common CLI/node version-manager directories.
func PosixPathSetupScript() string {
	var b strings.Builder
	// Pull the user's login interactive shell PATH (nvm/fnm/mise/volta/custom RC)
	// wrapped in sentinels so banner/motd output on noisy profiles never pollutes PATH.
	b.WriteString(`if [ -n "$SHELL" ] && [ -x "$SHELL" ]; then `)
	b.WriteString(`if command -v timeout >/dev/null 2>&1; then _sp=$(DISABLE_AUTO_UPDATE=true ZSH_DISABLE_COMPFIX=true timeout 2 "$SHELL" -lic 'printf "__GOTTA_P0__%s__GOTTA_P1__" "$PATH"' </dev/null 2>/dev/null || true); `)
	b.WriteString(`else _sp=$(DISABLE_AUTO_UPDATE=true ZSH_DISABLE_COMPFIX=true "$SHELL" -lic 'printf "__GOTTA_P0__%s__GOTTA_P1__" "$PATH"' </dev/null 2>/dev/null || true); fi; `)
	b.WriteString(`case "$_sp" in *__GOTTA_P0__*__GOTTA_P1__*) _sp="${_sp#*__GOTTA_P0__}"; _sp="${_sp%%__GOTTA_P1__*}"; [ -n "$_sp" ] && PATH="$_sp:$PATH";; esac; `)
	b.WriteString(`fi; `)
	b.WriteString(`PATH="$PATH:$HOME/.pi/agent/bin:$HOME/.agy/bin:$HOME/.opencode/bin:$HOME/.claude/local:$HOME/.kimi-code/bin:$HOME/.minimax/bin:$HOME/.bun/bin:$HOME/.volta/bin:$HOME/.local/share/pnpm:$HOME/.local/share/mise/shims:$HOME/.local/share/fnm/aliases/default/bin:$HOME/.asdf/shims:$HOME/.local/bin:$HOME/.npm-global/bin:$HOME/.cargo/bin:/opt/homebrew/bin:/usr/local/bin"; `)
	b.WriteString(`for d in "$HOME"/.nvm/versions/node/*/bin /usr/share/nvm/versions/node/*/bin "$HOME"/.local/share/fnm/node-versions/*/installation/bin "$HOME"/.local/share/pi-node/*/bin; do [ -d "$d" ] && PATH="$PATH:$d"; done; `)
	b.WriteString(`export PATH; `)
	return b.String()
}

// PosixProbeScript builds a POSIX sh script that reports HOME, OS/Arch,
// installed catalog agents, versions, and SKILL.md states in a single roundtrip.
func PosixProbeScript() string {
	var b strings.Builder
	b.WriteString(PosixPathSetupScript())
	b.WriteString(`printf 'META\t%s\t%s\t%s\n' "$HOME" "$(uname -s 2>/dev/null)" "$(uname -m 2>/dev/null)"; `)
	for _, p := range Catalog() {
		if len(p.Binaries) == 0 || p.Binaries[0] == "" {
			continue
		}
		b.WriteString(`p=""; for _b in ` + strings.Join(p.Binaries, " ") + `; do _c=$(command -v "$_b" 2>/dev/null || true); case "$_c" in /*) if [ -x "$_c" ] && [ ! -d "$_c" ]; then p="$_c"; break; fi;; esac; done; `)
		skillExpr := `sk="none"`
		if p.SkillRelPath != "" {
			sf := `"$HOME/` + p.SkillRelPath + `"`
			skillExpr = `sk="none"; if [ -f ` + sf + ` ]; then if grep -q "` + skillVersionMarker + `" ` + sf + ` 2>/dev/null; then sk="ok"; else sk="old"; fi; fi`
		}
		b.WriteString(skillExpr + `; ver=""; rp=""; pk=""; `)
		b.WriteString(`if [ -n "$p" ]; then `)
		b.WriteString(`if command -v timeout >/dev/null 2>&1; then ver=$(timeout 2 "$p" --version 2>/dev/null | head -n 1); else ver=$("$p" --version 2>/dev/null | head -n 1); fi; `)
		b.WriteString(`rp=$(readlink -f "$p" 2>/dev/null || realpath "$p" 2>/dev/null || printf '%s' "$p"); `)
		b.WriteString(`pd=$(dirname "$p" 2>/dev/null || true); `)
		b.WriteString(`if [ -n "$pd" ] && [ -f "$pd/pi-launcher.js" ]; then pk=$(sed -n "s/.*packageName[[:space:]]*=[[:space:]]*[\"']\([^\"']*\)[\"'].*/\1/p" "$pd/pi-launcher.js" 2>/dev/null | head -n 1); fi; `)
		b.WriteString(`if [ -z "$pk" ]; then case "$rp" in */node_modules/*) _nm="${rp##*/node_modules/}"; case "$_nm" in @*/*) pk=$(printf '%s' "$_nm" | cut -d/ -f1,2);; *) pk=$(printf '%s' "$_nm" | cut -d/ -f1);; esac;; esac; fi; `)
		b.WriteString(`fi; `)
		b.WriteString(`ver=$(printf '%s' "$ver" | tr '\t\r\n' '   '); rp=$(printf '%s' "$rp" | tr '\t\r\n' '   '); pk=$(printf '%s' "$pk" | tr '\t\r\n' '   '); `)
		b.WriteString(fmt.Sprintf(`printf 'AGENT\t%s\t%%s\t%%s\t%%s\t%%s\t%%s\n' "$p" "$sk" "$ver" "$rp" "$pk"; `, p.ID))
	}
	return b.String()
}

// ParsePosixProbeOutput parses the stdout emitted by PosixProbeScript.
func ParsePosixProbeOutput(raw string) EnvProbeResult {
	cat := Catalog()
	agents := make([]DetectedAgent, len(cat))
	byID := make(map[string]int, len(cat))
	for i, p := range cat {
		agents[i] = DetectedAgent{Preset: p}
		byID[p.ID] = i
	}
	res := EnvProbeResult{
		Agents:   agents,
		ProbedAt: time.Now(),
	}
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if line == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		switch cols[0] {
		case "META":
			if len(cols) >= 4 {
				res.HomeDir = strings.TrimSpace(cols[1])
				res.OS = strings.TrimSpace(cols[2])
				res.Arch = strings.TrimSpace(cols[3])
			}
		case "AGENT":
			if len(cols) >= 5 {
				id := strings.TrimSpace(cols[1])
				idx, ok := byID[id]
				if !ok {
					continue
				}
				binPath := strings.TrimSpace(cols[2])
				if !strings.HasPrefix(binPath, "/") {
					binPath = ""
				}
				sk := strings.TrimSpace(cols[3])
				ver := ParseVersionOutput(cols[4])
				res.Agents[idx].Installed = binPath != ""
				res.Agents[idx].Path = binPath
				res.Agents[idx].Version = ver
				res.Agents[idx].SkillInstalled = sk == "ok" || sk == "old"
				res.Agents[idx].SkillCurrent = sk == "ok"
				if binPath != "" {
					var realPath, pkgName string
					if len(cols) >= 6 {
						realPath = strings.TrimSpace(cols[5])
					}
					if len(cols) >= 7 {
						pkgName = strings.TrimSpace(cols[6])
					}
					method, pkg := DetectInstallMethod(res.Agents[idx].Preset, binPath, realPath, "", pkgName)
					res.Agents[idx].RealPath = realPath
					res.Agents[idx].InstallMethod = method
					res.Agents[idx].InstallPackage = pkg
				}
			}
		}
	}
	return res
}

// ProbeWSL probes installed coding-agent CLIs inside a Windows WSL distro.
func ProbeWSL(ctx context.Context, distro string) EnvProbeResult {
	distro = strings.TrimSpace(distro)
	targetID := "wsl:" + distro
	if runtime.GOOS != "windows" || distro == "" {
		return EnvProbeResult{
			TargetID: targetID,
			Kind:     EnvWSL,
			Agents:   emptyCatalogDetected(),
			ProbedAt: time.Now(),
			Err:      "wsl unavailable",
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	// Pipe PosixProbeScript over stdin (`sh -s`) so wsl.exe never mangles nested
	// quotes, globs, or backslash escapes across Windows CreateProcess -> Linux.
	cmd := exec.CommandContext(pctx, "wsl.exe", "-d", distro, "--", "sh", "-s")
	cmd.Stdin = strings.NewReader(PosixProbeScript() + "\n")
	hideWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	parsed := ParsePosixProbeOutput(stdout.String())
	parsed.TargetID = targetID
	parsed.Kind = EnvWSL
	if err != nil && parsed.HomeDir == "" {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		parsed.Err = msg
	}
	return parsed
}

// ProbeSSH probes installed coding-agent CLIs on a remote SSH host over an
// existing SSH connection.
func ProbeSSH(ctx context.Context, host string, execer SSHExecer) EnvProbeResult {
	targetID := "ssh:" + strings.TrimSpace(host)
	if execer == nil {
		return EnvProbeResult{
			TargetID: targetID,
			Kind:     EnvSSH,
			Agents:   emptyCatalogDetected(),
			ProbedAt: time.Now(),
			Err:      "not connected",
		}
	}
	timeout := 10 * time.Second
	if ctx != nil {
		if dl, ok := ctx.Deadline(); ok {
			if d := time.Until(dl); d > 0 && d < timeout {
				timeout = d
			}
		}
	}
	out, err := execer.Exec(PosixProbeScript(), timeout)
	parsed := ParsePosixProbeOutput(string(out))
	parsed.TargetID = targetID
	parsed.Kind = EnvSSH
	if err != nil && parsed.HomeDir == "" {
		parsed.Err = err.Error()
	}
	return parsed
}

// SetupPosixSkillsScript builds a POSIX sh script that writes Gotta's
// SKILL.md to each requested agent's skill directory under $HOME.
func SetupPosixSkillsScript(agents []string) string {
	sel := map[string]bool{}
	all := len(agents) == 0
	for _, a := range agents {
		id := strings.ToLower(strings.TrimSpace(a))
		if id == "" || id == "all" {
			all = true
			continue
		}
		sel[id] = true
	}
	content := GottaSkillMarkdown()
	var b strings.Builder
	b.WriteString("set -e\n")
	for _, p := range Catalog() {
		if p.SkillRelPath == "" {
			continue
		}
		if !all && !sel[p.ID] {
			continue
		}
		target := `"$HOME/` + p.SkillRelPath + `"`
		dir := `"$HOME/` + p.SkillRelPath[:strings.LastIndex(p.SkillRelPath, "/")] + `"`
		b.WriteString("mkdir -p " + dir + "\n")
		b.WriteString("cat <<'__GOTTA_SKILL_EOF__' > " + target + "\n")
		b.WriteString(content)
		if !strings.HasSuffix(content, "\n") {
			b.WriteByte('\n')
		}
		b.WriteString("__GOTTA_SKILL_EOF__\n")
	}
	return b.String()
}

// SetupWSLSkills installs Gotta's SKILL.md inside a WSL distro's $HOME.
func SetupWSLSkills(ctx context.Context, distro string, agents []string) error {
	if runtime.GOOS != "windows" {
		return fmt.Errorf("agentcli: wsl is only available on windows")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, "wsl.exe", "-d", distro, "--", "sh", "-s")
	cmd.Stdin = strings.NewReader(SetupPosixSkillsScript(agents) + "\n")
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("wsl skill setup: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SetupSSHSkills installs Gotta's SKILL.md on a remote host via SSH.
func SetupSSHSkills(execer SSHExecer, agents []string) error {
	if execer == nil {
		return fmt.Errorf("agentcli: ssh client is nil")
	}
	_, err := execer.Exec(SetupPosixSkillsScript(agents), 10*time.Second)
	return err
}

func emptyCatalogDetected() []DetectedAgent {
	cat := Catalog()
	out := make([]DetectedAgent, len(cat))
	for i, p := range cat {
		out[i] = DetectedAgent{Preset: p}
	}
	return out
}
