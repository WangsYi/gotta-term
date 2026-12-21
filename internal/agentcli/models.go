package agentcli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ProbedModel represents a real model reported by a coding-agent CLI on a
// specific machine (local, WSL, or SSH).
type ProbedModel struct {
	ID               string
	Name             string
	Provider         string
	ContextWindow    int
	SupportsThinking bool
}

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)

func stripANSI(s string) string {
	return ansiEscapeRe.ReplaceAllString(s, "")
}

// SupportsModelProbe reports whether agentID provides a non-interactive CLI
// command to enumerate available models on a machine.
func SupportsModelProbe(agentID string) bool {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "pi", "opencode":
		return true
	default:
		return false
	}
}

func modelProbeArgs(agentID string) (args []string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "pi":
		return []string{"--list-models"}, true
	case "opencode":
		return []string{"models"}, true
	default:
		return nil, false
	}
}

func parseModelsOutput(agentID, raw string) []ProbedModel {
	switch strings.ToLower(strings.TrimSpace(agentID)) {
	case "pi":
		return ParsePiListModels(raw)
	case "opencode":
		return ParseOpenCodeModels(raw)
	default:
		return nil
	}
}

func parseContextTokens(tok string) int {
	tok = strings.TrimSpace(strings.ToUpper(tok))
	if tok == "" || tok == "-" {
		return 0
	}
	mult := 1.0
	switch {
	case strings.HasSuffix(tok, "M"):
		mult = 1_000_000
		tok = strings.TrimSuffix(tok, "M")
	case strings.HasSuffix(tok, "K"):
		mult = 1_000
		tok = strings.TrimSuffix(tok, "K")
	}
	v, err := strconv.ParseFloat(tok, 64)
	if err != nil || v <= 0 {
		return 0
	}
	return int(math.Round(v * mult))
}

func isDividerLine(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		if r != '-' && r != '=' && r != '─' && r != ' ' && r != '\t' {
			return false
		}
	}
	return true
}

func isTokenIdent(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	// Reject obvious prose/error tokens ending in punctuation.
	if strings.HasSuffix(s, ":") || strings.HasSuffix(s, ".") {
		return false
	}
	return true
}

// ParsePiListModels parses the tabular stdout of `pi --list-models`:
//
//	provider         model                      context  max-out  thinking  images
//	litellm          glm-5.3-flash              524.3K   32.8K    yes       yes
func ParsePiListModels(raw string) []ProbedModel {
	clean := stripANSI(strings.ReplaceAll(raw, "\r\n", "\n"))
	var out []ProbedModel
	seen := make(map[string]bool)

	for _, line := range strings.Split(clean, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || isDividerLine(trimmed) {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		prov := fields[0]
		model := fields[1]
		if strings.EqualFold(prov, "provider") && strings.EqualFold(model, "model") {
			continue
		}
		// Skip warning/error lines (e.g. "Error: ...", "No models configured").
		lp := strings.ToLower(prov)
		if lp == "error:" || lp == "warning:" || lp == "warn:" || lp == "info:" || lp == "usage:" || lp == "no" {
			continue
		}
		if !isTokenIdent(prov) || !isTokenIdent(model) {
			continue
		}
		// Require tabular confirmation for short lines that might be noise:
		// real `pi --list-models` rows carry context/max-out/thinking/images columns.
		if len(fields) >= 3 && parseContextTokens(fields[2]) == 0 && fields[2] != "-" {
			continue
		}

		id := prov + "/" + model
		if seen[id] {
			continue
		}
		seen[id] = true

		pm := ProbedModel{
			ID:       id,
			Name:     model,
			Provider: prov,
		}
		if len(fields) >= 3 {
			pm.ContextWindow = parseContextTokens(fields[2])
		}
		if len(fields) >= 5 {
			th := strings.ToLower(fields[4])
			pm.SupportsThinking = th == "yes" || th == "true"
		}
		out = append(out, pm)
	}
	return out
}

// ParseOpenCodeModels parses the stdout of `opencode models`, which lists one
// `provider/model` identifier per line.
func ParseOpenCodeModels(raw string) []ProbedModel {
	clean := stripANSI(strings.ReplaceAll(raw, "\r\n", "\n"))
	var out []ProbedModel
	seen := make(map[string]bool)

	for _, line := range strings.Split(clean, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || isDividerLine(trimmed) {
			continue
		}
		// Real entries are a single whitespace-free `provider/model` token.
		if strings.ContainsAny(trimmed, " \t") {
			continue
		}
		slash := strings.IndexByte(trimmed, '/')
		if slash <= 0 || slash >= len(trimmed)-1 {
			continue
		}
		prov := trimmed[:slash]
		name := trimmed[slash+1:]
		if !isTokenIdent(prov) || !isTokenIdent(name) {
			continue
		}
		if seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		out = append(out, ProbedModel{
			ID:       trimmed,
			Name:     name,
			Provider: prov,
		})
	}
	return out
}

func posixSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func posixModelProbeScript(agentID, binPath string) (string, error) {
	args, ok := modelProbeArgs(agentID)
	if !ok {
		return "", fmt.Errorf("model probing not supported for %s", agentID)
	}
	id := strings.ToLower(strings.TrimSpace(agentID))
	var b strings.Builder
	b.WriteString(posixPathSetupScript())
	if bp := strings.TrimSpace(binPath); bp != "" {
		b.WriteString("_b=" + posixSingleQuote(bp) + `; `)
		b.WriteString(`if [ ! -x "$_b" ]; then _b=$(command -v ` + posixSingleQuote(id) + ` 2>/dev/null || true); fi; `)
	} else {
		b.WriteString(`_b=$(command -v ` + posixSingleQuote(id) + ` 2>/dev/null || true); `)
	}
	b.WriteString(`[ -n "$_b" ] || exit 127; `)
	var quotedArgs []string
	for _, a := range args {
		quotedArgs = append(quotedArgs, posixSingleQuote(a))
	}
	argStr := strings.Join(quotedArgs, " ")
	b.WriteString(`if command -v timeout >/dev/null 2>&1; then timeout 12 "$_b" ` + argStr + ` </dev/null; else "$_b" ` + argStr + ` </dev/null; fi`)
	return b.String(), nil
}

// ProbeLocalModels runs the agent CLI locally to enumerate available models.
func ProbeLocalModels(ctx context.Context, agentID, binPath string) ([]ProbedModel, error) {
	id := strings.ToLower(strings.TrimSpace(agentID))
	args, ok := modelProbeArgs(id)
	if !ok {
		return nil, fmt.Errorf("model probing not supported for %s", agentID)
	}
	bin := strings.TrimSpace(binPath)
	if bin == "" {
		var err error
		bin, err = exec.LookPath(id)
		if err != nil {
			return nil, err
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	lower := strings.ToLower(bin)
	if runtime.GOOS == "windows" && (strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")) {
		comspec := os.Getenv("COMSPEC")
		if comspec == "" {
			comspec = "cmd.exe"
		}
		cmdArgs := append([]string{"/c", bin}, args...)
		cmd = exec.CommandContext(pctx, comspec, cmdArgs...)
	} else {
		cmd = exec.CommandContext(pctx, bin, args...)
	}
	hideWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	models := parseModelsOutput(id, stdout.String())
	if len(models) > 0 {
		return models, nil
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return nil, nil
}

// ProbeWSLModels runs the agent CLI inside a WSL distro to enumerate available models.
func ProbeWSLModels(ctx context.Context, distro, agentID, binPath string) ([]ProbedModel, error) {
	distro = strings.TrimSpace(distro)
	if runtime.GOOS != "windows" || distro == "" {
		return nil, errors.New("wsl unavailable")
	}
	script, err := posixModelProbeScript(agentID, binPath)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(pctx, "wsl.exe", "-d", distro, "--", "sh", "-s")
	cmd.Stdin = strings.NewReader(script + "\n")
	hideWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	models := parseModelsOutput(agentID, stdout.String())
	if len(models) > 0 {
		return models, nil
	}
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("%w: %s", runErr, msg)
		}
		return nil, runErr
	}
	return nil, nil
}

// ProbeSSHModels runs the agent CLI over an existing SSHExecer to enumerate
// available models on a remote host.
func ProbeSSHModels(ctx context.Context, execer SSHExecer, agentID, binPath string) ([]ProbedModel, error) {
	if execer == nil {
		return nil, errors.New("not connected")
	}
	script, err := posixModelProbeScript(agentID, binPath)
	if err != nil {
		return nil, err
	}
	timeout := 15 * time.Second
	if ctx != nil {
		if dl, ok := ctx.Deadline(); ok {
			if d := time.Until(dl); d > 0 && d < timeout {
				timeout = d
			}
		}
	}
	out, runErr := execer.Exec(script, timeout)
	models := parseModelsOutput(agentID, string(out))
	if len(models) > 0 {
		return models, nil
	}
	if runErr != nil {
		return nil, runErr
	}
	return nil, nil
}
