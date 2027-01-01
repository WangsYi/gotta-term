//go:build windows

package agentproto

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	maxShimFileSize = 64 << 10
	maxShimDepth    = 3
)

// ResolveWindowsShim unwraps common Windows .cmd / .bat CLI launchers
// (npm shims like codex.cmd/opencode.cmd, pi.cmd, and 2-level launchers like
// mcode.cmd) into a direct executable path + argument list, avoiding
// intermediate cmd.exe + conhost.exe processes. Returns ok=false for
// unrecognized scripts so callers fall back cleanly to cmd.exe /d /c.
func ResolveWindowsShim(bin string, args []string) (exe string, resolvedArgs []string, ok bool) {
	return resolveWindowsShimDepth(bin, args, 0)
}

func resolveWindowsShimDepth(bin string, args []string, depth int) (string, []string, bool) {
	if depth > maxShimDepth {
		return "", nil, false
	}
	lower := strings.ToLower(strings.TrimSpace(bin))
	if !strings.HasSuffix(lower, ".cmd") && !strings.HasSuffix(lower, ".bat") {
		return "", nil, false
	}
	absBin, err := filepath.Abs(bin)
	if err != nil {
		return "", nil, false
	}
	fi, err := os.Stat(absBin)
	if err != nil || fi.IsDir() || fi.Size() > maxShimFileSize {
		return "", nil, false
	}
	raw, err := os.ReadFile(absBin)
	if err != nil {
		return "", nil, false
	}

	dp0 := filepath.Dir(absBin) + string(filepath.Separator)
	vars := map[string]string{
		"dp0":   dp0,
		"_prog": "",
	}

	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	for _, rawLine := range lines {
		ln := strings.TrimSpace(rawLine)
		if ln == "" {
			continue
		}
		up := strings.ToUpper(ln)
		if strings.HasPrefix(up, "@ECHO") || strings.HasPrefix(up, "ECHO ") || up == "ECHO" ||
			strings.HasPrefix(up, "REM ") || up == "REM" || strings.HasPrefix(ln, "::") ||
			strings.HasPrefix(ln, ":") || strings.HasPrefix(up, "SETLOCAL") ||
			strings.HasPrefix(up, "GOTO ") || strings.HasPrefix(up, "EXIT ") {
			continue
		}
		if strings.HasPrefix(up, "SET ") {
			parseShimSetLine(ln[4:], dp0, vars)
			continue
		}
		if strings.HasPrefix(up, "IF ") {
			// Skip guard/branch checks, but recognize npm's `IF EXIST "%dp0%\node.exe"`.
			continue
		}
		if !strings.Contains(ln, "%*") {
			continue
		}

		// For npm-style compound lines (`endLocal & goto ... & "%_prog%" "%dp0%\..." %*`),
		// take the final `&`-separated segment that contains `%*`.
		seg := lastAmpersandSegmentWithArgs(ln)
		if seg == "" {
			continue
		}
		toks := splitShimTokens(seg)
		if len(toks) == 0 {
			continue
		}

		// Trim trailing `%*` and anything after it.
		starIdx := -1
		for i, tok := range toks {
			if tok == "%*" {
				starIdx = i
				break
			}
		}
		if starIdx <= 0 {
			continue
		}
		toks = toks[:starIdx]

		// Handle `CALL "<next.cmd>" %*` (e.g. mcode.cmd -> .mcode-launcher.cmd).
		if strings.EqualFold(toks[0], "CALL") {
			if len(toks) < 2 {
				continue
			}
			nextPath := normalizeShimPath(expandShimVars(toks[1], dp0, vars))
			if nextPath == "" {
				continue
			}
			var prefix []string
			for _, p := range toks[2:] {
				prefix = append(prefix, normalizeShimArg(expandShimVars(p, dp0, vars)))
			}
			nextArgs := append(prefix, args...)
			return resolveWindowsShimDepth(nextPath, nextArgs, depth+1)
		}

		// Resolve executable token.
		rawExe := expandShimVars(toks[0], dp0, vars)
		if rawExe == "" {
			rawExe = "node"
		}
		resolvedExe, ok := resolveShimExe(rawExe, dp0)
		if !ok {
			continue
		}

		// Expand and verify prefix script/exe args.
		prefixArgs := make([]string, 0, len(toks)-1)
		valid := true
		for _, tok := range toks[1:] {
			arg := normalizeShimArg(expandShimVars(tok, dp0, vars))
			if arg == "" {
				continue
			}
			lowArg := strings.ToLower(arg)
			if strings.HasSuffix(lowArg, ".js") || strings.HasSuffix(lowArg, ".mjs") ||
				strings.HasSuffix(lowArg, ".cjs") || strings.HasSuffix(lowArg, ".ts") ||
				strings.HasSuffix(lowArg, ".exe") {
				st, serr := os.Stat(arg)
				if serr != nil || st.IsDir() {
					valid = false
					break
				}
			}
			prefixArgs = append(prefixArgs, arg)
		}
		if !valid {
			continue
		}
		outArgs := make([]string, 0, len(prefixArgs)+len(args))
		outArgs = append(outArgs, prefixArgs...)
		outArgs = append(outArgs, args...)
		return resolvedExe, outArgs, true
	}
	return "", nil, false
}

func parseShimSetLine(rest, dp0 string, vars map[string]string) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return
	}
	up := strings.ToUpper(rest)
	// Handle `SET /P VAR=<"path"` (used by mcode.cmd to read current release name).
	if strings.HasPrefix(up, "/P ") {
		body := strings.TrimSpace(rest[3:])
		eq := strings.IndexByte(body, '=')
		if eq <= 0 {
			return
		}
		name := strings.ToLower(strings.TrimSpace(body[:eq]))
		rhs := strings.TrimSpace(body[eq+1:])
		if !strings.HasPrefix(rhs, "<") {
			return
		}
		fileRef := strings.Trim(strings.TrimSpace(rhs[1:]), `"`)
		fileRef = normalizeShimPath(expandShimVars(fileRef, dp0, vars))
		if fileRef == "" || strings.Contains(fileRef, "..") {
			return
		}
		fi, err := os.Stat(fileRef)
		if err != nil || fi.IsDir() || fi.Size() > 4096 {
			return
		}
		b, err := os.ReadFile(fileRef)
		if err != nil {
			return
		}
		val := strings.TrimSpace(strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")[0])
		if val == "" || strings.ContainsAny(val, `/\:*?"<>|`) || strings.Contains(val, "..") {
			return
		}
		vars[name] = val
		return
	}

	if strings.HasPrefix(rest, `"`) && strings.HasSuffix(rest, `"`) && len(rest) >= 2 {
		rest = rest[1 : len(rest)-1]
	}
	eq := strings.IndexByte(rest, '=')
	if eq <= 0 {
		return
	}
	name := strings.ToLower(strings.TrimSpace(rest[:eq]))
	if name == "pathext" {
		return
	}
	val := strings.TrimSpace(rest[eq+1:])
	val = expandShimVars(val, dp0, vars)
	vars[name] = val
}

func expandShimVars(s, dp0 string, vars map[string]string) string {
	out := strings.ReplaceAll(s, "%~dp0", dp0)
	out = strings.ReplaceAll(out, "%~DP0", dp0)
	// Expand %var% case-insensitively.
	var b strings.Builder
	for i := 0; i < len(out); {
		if out[i] == '%' {
			if end := strings.IndexByte(out[i+1:], '%'); end > 0 {
				name := strings.ToLower(out[i+1 : i+1+end])
				if name == "dp0" {
					b.WriteString(dp0)
					i += end + 2
					continue
				}
				if v, ok := vars[name]; ok {
					b.WriteString(v)
					i += end + 2
					continue
				}
				if envV, ok := os.LookupEnv(out[i+1 : i+1+end]); ok {
					b.WriteString(envV)
					i += end + 2
					continue
				}
			}
		}
		b.WriteByte(out[i])
		i++
	}
	return b.String()
}

func normalizeShimPath(p string) string {
	p = strings.TrimSpace(strings.Trim(p, `"`))
	if p == "" {
		return ""
	}
	return filepath.Clean(strings.ReplaceAll(p, `\\`, `\`))
}

func normalizeShimArg(a string) string {
	a = strings.TrimSpace(a)
	if strings.Contains(a, `\`) || strings.Contains(a, `/`) {
		low := strings.ToLower(a)
		if strings.HasSuffix(low, ".js") || strings.HasSuffix(low, ".mjs") ||
			strings.HasSuffix(low, ".cjs") || strings.HasSuffix(low, ".ts") ||
			strings.HasSuffix(low, ".exe") || strings.HasSuffix(low, ".cmd") ||
			strings.HasSuffix(low, ".bat") {
			return filepath.Clean(strings.ReplaceAll(a, `\\`, `\`))
		}
	}
	return a
}

func resolveShimExe(rawExe, dp0 string) (string, bool) {
	cand := normalizeShimPath(rawExe)
	if cand == "" {
		return "", false
	}
	low := strings.ToLower(cand)
	if low == "node" || low == "node.exe" {
		localNode := filepath.Join(dp0, "node.exe")
		if st, err := os.Stat(localNode); err == nil && !st.IsDir() {
			return localNode, true
		}
		if p, err := exec.LookPath("node.exe"); err == nil {
			if st, serr := os.Stat(p); serr == nil && !st.IsDir() {
				return p, true
			}
		}
		return "", false
	}
	if !strings.HasSuffix(low, ".exe") {
		if p, err := exec.LookPath(cand + ".exe"); err == nil {
			cand = p
			low = strings.ToLower(cand)
		} else {
			return "", false
		}
	}
	st, err := os.Stat(cand)
	if err != nil || st.IsDir() {
		return "", false
	}
	return cand, true
}

func lastAmpersandSegmentWithArgs(ln string) string {
	var segs []string
	inQuote := false
	start := 0
	for i := 0; i < len(ln); i++ {
		if ln[i] == '"' {
			inQuote = !inQuote
		} else if ln[i] == '&' && !inQuote {
			segs = append(segs, strings.TrimSpace(ln[start:i]))
			start = i + 1
		}
	}
	segs = append(segs, strings.TrimSpace(ln[start:]))
	for i := len(segs) - 1; i >= 0; i-- {
		if strings.Contains(segs[i], "%*") {
			return segs[i]
		}
	}
	return ""
}

func splitShimTokens(s string) []string {
	var out []string
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] == '"' {
			i++
			start := i
			for i < len(s) && s[i] != '"' {
				i++
			}
			out = append(out, s[start:i])
			if i < len(s) {
				i++
			}
			continue
		}
		start := i
		for i < len(s) && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		out = append(out, s[start:i])
	}
	return out
}
