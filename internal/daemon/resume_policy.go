package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const resumePolicyFileName = "resume_policy.toml"

var defaultDangerousFlags = []string{
	"--dangerously-skip-permissions",
	"--dangerously-bypass-approvals-and-sandbox",
	"--yolo",
	"--full-auto",
	"--allow-all",
}

// ProgramResumeRule defines trust constraints for restoring a specific program
// recorded via OSC 7577.
type ProgramResumeRule struct {
	Enabled             bool     `json:"enabled"`
	AllowedDirs         []string `json:"allowed_dirs,omitempty"`
	TrustedFlags        []string `json:"trusted_flags,omitempty"`
	StripDangerousFlags *bool    `json:"strip_dangerous_flags,omitempty"` // nil inherits policy default
}

// ResumePolicy gates OSC 7577 Program Resume restoration with an explicit
// per-program allow-list, optional directory scoping, and dangerous-flag stripping.
type ResumePolicy struct {
	AllowUnlisted       bool                         `json:"allow_unlisted"`
	StripDangerousFlags bool                         `json:"strip_dangerous_flags"`
	DangerousFlags      []string                     `json:"dangerous_flags,omitempty"`
	Programs            map[string]ProgramResumeRule `json:"programs"`
}

// DefaultResumePolicy returns Gotta's Rex-style built-in trust policy:
// trusts common coding agents & editors (claude, codex, pi, opencode, nvim, vim)
// and strips unattended/YOLO flags unless explicitly trusted.
func DefaultResumePolicy() ResumePolicy {
	progs := map[string]ProgramResumeRule{}
	for _, name := range []string{"claude", "codex", "pi", "opencode", "nvim", "vim"} {
		progs[name] = ProgramResumeRule{Enabled: true}
	}
	return ResumePolicy{
		AllowUnlisted:       false,
		StripDangerousFlags: true,
		DangerousFlags:      append([]string(nil), defaultDangerousFlags...),
		Programs:            progs,
	}
}

// Clone returns a deep copy of ResumePolicy.
func (p ResumePolicy) Clone() ResumePolicy {
	cp := ResumePolicy{
		AllowUnlisted:       p.AllowUnlisted,
		StripDangerousFlags: p.StripDangerousFlags,
		DangerousFlags:      append([]string(nil), p.DangerousFlags...),
		Programs:            make(map[string]ProgramResumeRule, len(p.Programs)),
	}
	for k, v := range p.Programs {
		rc := ProgramResumeRule{
			Enabled:      v.Enabled,
			AllowedDirs:  append([]string(nil), v.AllowedDirs...),
			TrustedFlags: append([]string(nil), v.TrustedFlags...),
		}
		if v.StripDangerousFlags != nil {
			b := *v.StripDangerousFlags
			rc.StripDangerousFlags = &b
		}
		cp.Programs[k] = rc
	}
	return cp
}

// LoadResumePolicy loads resume_policy.toml from stateDir (falling back to the
// user config directory if absent in stateDir) overlaid onto DefaultResumePolicy.
func LoadResumePolicy(stateDir string) ResumePolicy {
	pol := DefaultResumePolicy()
	candidates := []string{}
	if strings.TrimSpace(stateDir) != "" {
		candidates = append(candidates, filepath.Join(stateDir, resumePolicyFileName))
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		candidates = append(candidates, filepath.Join(cfgDir, "gotta", resumePolicyFileName))
	}
	for _, path := range candidates {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if parsed, perr := ParseResumePolicyTOML(string(b), pol); perr == nil {
			return parsed
		}
		break
	}
	return pol
}

// ParseResumePolicyTOML parses a minimal TOML policy document on top of base.
// Supported structure:
//
//	allow_unlisted = false
//	strip_dangerous_flags = true
//	dangerous_flags = ["--dangerously-skip-permissions", "--yolo"]
//
//	[programs.claude]
//	enabled = true
//	allowed_dirs = ["/work/repo", "E:\\work"]
//	trusted_flags = ["--dangerously-skip-permissions"]
//	strip_dangerous_flags = true
func ParseResumePolicyTOML(text string, base ResumePolicy) (ResumePolicy, error) {
	pol := base.Clone()
	if pol.Programs == nil {
		pol.Programs = map[string]ProgramResumeRule{}
	}
	curProg := ""
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for lineNo, raw := range lines {
		line := stripTOMLComment(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sec := strings.TrimSpace(line[1 : len(line)-1])
			if name, ok := strings.CutPrefix(sec, "programs."); ok {
				name = normalizeProgramName(strings.Trim(name, `"' `))
				if name == "" {
					return pol, fmt.Errorf("resume_policy.toml:%d: empty program section", lineNo+1)
				}
				curProg = name
				if _, exists := pol.Programs[curProg]; !exists {
					pol.Programs[curProg] = ProgramResumeRule{Enabled: true}
				}
				continue
			}
			if sec == "resume" || sec == "policy" {
				curProg = ""
				continue
			}
			return pol, fmt.Errorf("resume_policy.toml:%d: unsupported section [%s]", lineNo+1, sec)
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return pol, fmt.Errorf("resume_policy.toml:%d: expected key = value", lineNo+1)
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if curProg == "" {
			switch k {
			case "allow_unlisted":
				b, err := strconv.ParseBool(v)
				if err != nil {
					return pol, fmt.Errorf("resume_policy.toml:%d: invalid bool for %s", lineNo+1, k)
				}
				pol.AllowUnlisted = b
			case "strip_dangerous_flags":
				b, err := strconv.ParseBool(v)
				if err != nil {
					return pol, fmt.Errorf("resume_policy.toml:%d: invalid bool for %s", lineNo+1, k)
				}
				pol.StripDangerousFlags = b
			case "dangerous_flags":
				arr, err := parseTOMLStringArray(v)
				if err != nil {
					return pol, fmt.Errorf("resume_policy.toml:%d: %w", lineNo+1, err)
				}
				pol.DangerousFlags = arr
			}
			continue
		}
		rule := pol.Programs[curProg]
		switch k {
		case "enabled":
			b, err := strconv.ParseBool(v)
			if err != nil {
				return pol, fmt.Errorf("resume_policy.toml:%d: invalid bool for enabled", lineNo+1)
			}
			rule.Enabled = b
		case "allowed_dirs", "dirs":
			arr, err := parseTOMLStringArray(v)
			if err != nil {
				return pol, fmt.Errorf("resume_policy.toml:%d: %w", lineNo+1, err)
			}
			rule.AllowedDirs = arr
		case "trusted_flags", "flags":
			arr, err := parseTOMLStringArray(v)
			if err != nil {
				return pol, fmt.Errorf("resume_policy.toml:%d: %w", lineNo+1, err)
			}
			rule.TrustedFlags = arr
		case "strip_dangerous_flags":
			b, err := strconv.ParseBool(v)
			if err != nil {
				return pol, fmt.Errorf("resume_policy.toml:%d: invalid bool for strip_dangerous_flags", lineNo+1)
			}
			rule.StripDangerousFlags = &b
		}
		pol.Programs[curProg] = rule
	}
	return pol, nil
}

// Evaluate checks whether argv in cwd is allowed by p and returns the sanitized
// argv (with untrusted dangerous flags stripped), whether restoration is
// permitted, and a human-readable denial reason when rejected.
func (p ResumePolicy) Evaluate(argv []string, cwd string) (sanitized []string, allowed bool, reason string) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return nil, false, "empty argv"
	}
	prog := normalizeProgramName(argv[0])
	rule, listed := p.lookupProgram(prog)
	if listed {
		if !rule.Enabled {
			return nil, false, fmt.Sprintf("program %q is disabled by resume policy", prog)
		}
	} else if !p.AllowUnlisted {
		return nil, false, fmt.Sprintf("program %q is not in resume policy allow-list", prog)
	}

	if len(rule.AllowedDirs) > 0 && !dirAllowed(cwd, rule.AllowedDirs) {
		return nil, false, fmt.Sprintf("cwd %q is outside allowed_dirs for %q", cwd, prog)
	}

	strip := p.StripDangerousFlags
	if rule.StripDangerousFlags != nil {
		strip = *rule.StripDangerousFlags
	}
	if !strip {
		return append([]string(nil), argv...), true, ""
	}

	dangerous := p.DangerousFlags
	if len(dangerous) == 0 {
		dangerous = defaultDangerousFlags
	}
	dangerSet := make(map[string]bool, len(dangerous))
	for _, f := range dangerous {
		if f = strings.ToLower(strings.TrimSpace(f)); f != "" {
			dangerSet[f] = true
		}
	}
	trustSet := make(map[string]bool, len(rule.TrustedFlags))
	for _, f := range rule.TrustedFlags {
		if f = strings.ToLower(strings.TrimSpace(f)); f != "" {
			trustSet[f] = true
		}
	}

	out := make([]string, 0, len(argv))
	out = append(out, argv[0])
	for _, arg := range argv[1:] {
		norm := strings.ToLower(strings.TrimSpace(arg))
		flagKey := norm
		if k, _, hasEq := strings.Cut(norm, "="); hasEq {
			flagKey = k
		}
		if dangerSet[flagKey] && !trustSet[flagKey] && !trustSet[norm] {
			continue
		}
		out = append(out, arg)
	}
	return out, true, ""
}

func (p ResumePolicy) lookupProgram(normName string) (ProgramResumeRule, bool) {
	if p.Programs == nil {
		return ProgramResumeRule{}, false
	}
	if r, ok := p.Programs[normName]; ok {
		return r, true
	}
	for k, r := range p.Programs {
		if normalizeProgramName(k) == normName {
			return r, true
		}
	}
	return ProgramResumeRule{}, false
}

func normalizeProgramName(bin string) string {
	s := strings.TrimSpace(bin)
	if s == "" {
		return ""
	}
	// Handle both POSIX and Windows separators regardless of host OS.
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	s = strings.ToLower(s)
	for _, ext := range []string{".exe", ".cmd", ".bat", ".ps1", ".sh"} {
		s = strings.TrimSuffix(s, ext)
	}
	return s
}

func dirAllowed(cwd string, allowedDirs []string) bool {
	if strings.TrimSpace(cwd) == "" {
		return false
	}
	cleanCwd := normalizePathForScope(cwd)
	for _, d := range allowedDirs {
		cleanDir := normalizePathForScope(d)
		if cleanDir == "" {
			continue
		}
		if cleanCwd == cleanDir {
			return true
		}
		prefix := strings.TrimRight(cleanDir, "/") + "/"
		if strings.HasPrefix(cleanCwd, prefix) {
			return true
		}
	}
	return false
}

func normalizePathForScope(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "~/") || p == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				p = home
			} else {
				p = filepath.Join(home, p[2:])
			}
		}
	}
	p = strings.ReplaceAll(p, `\`, "/")
	p = filepath.ToSlash(filepath.Clean(p))
	if runtime.GOOS == "windows" || (len(p) >= 2 && p[1] == ':') {
		p = strings.ToLower(p)
	}
	return strings.TrimRight(p, "/")
}

func stripTOMLComment(line string) string {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return strings.TrimSpace(line[:i])
		}
	}
	return strings.TrimSpace(line)
}

func parseTOMLStringArray(s string) ([]string, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil, fmt.Errorf("expected string array [...]")
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil, nil
	}
	var out []string
	i := 0
	for i < len(inner) {
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == ',') {
			i++
		}
		if i >= len(inner) {
			break
		}
		quote := inner[i]
		if quote != '"' && quote != '\'' {
			return nil, fmt.Errorf("expected quoted string in array")
		}
		i++
		var sb strings.Builder
		closed := false
		for i < len(inner) {
			c := inner[i]
			i++
			if quote == '"' && c == '\\' && i < len(inner) {
				esc := inner[i]
				i++
				switch esc {
				case '\\', '"':
					sb.WriteByte(esc)
				case 'n':
					sb.WriteByte('\n')
				case 't':
					sb.WriteByte('\t')
				default:
					sb.WriteByte(esc)
				}
				continue
			}
			if c == quote {
				closed = true
				break
			}
			sb.WriteByte(c)
		}
		if !closed {
			return nil, fmt.Errorf("unterminated string in array")
		}
		out = append(out, sb.String())
	}
	return out, nil
}
