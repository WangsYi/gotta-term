package agentproto

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Approval risk levels assigned by ClassifyApprovalRisk.
const (
	RiskLow         = "low"
	RiskMedium      = "medium"
	RiskHigh        = "high"
	RiskDestructive = "destructive"
)

var (
	destructivePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\brm\s+(?:-[a-z]*r[a-z]*f|-[a-z]*f[a-z]*r|--recursive\s+--force|--force\s+--recursive|-r\s+-f|-f\s+-r)\b`),
		regexp.MustCompile(`(?i)\bgit\s+reset\s+--hard\b`),
		regexp.MustCompile(`(?i)\bgit\s+push\s+(?:--force(?:-with-lease)?|-f)\b`),
		regexp.MustCompile(`(?i)\bgit\s+clean\s+-[a-z]*f`),
		regexp.MustCompile(`(?i)\bdrop\s+(?:table|database|schema)\b`),
		regexp.MustCompile(`(?i)\btruncate\s+table\b`),
		regexp.MustCompile(`(?i)\bdel\s+/[a-z]*f`),
		regexp.MustCompile(`(?i)\b(?:rmdir|rd)\s+/[a-z]*s`),
		regexp.MustCompile(`(?i)(?:^|[\s;&|])dd\s+if=`),
		regexp.MustCompile(`(?i)\bmkfs(?:\.[a-z0-9]+)?\b`),
		regexp.MustCompile(`(?i)\b(?:fdisk|diskpart|parted)\b`),
		regexp.MustCompile(`(?i)\bformat\s+[a-z]:`),
		regexp.MustCompile(`(?i)\bchmod\s+(?:-r\s+)?0?777\b`),
		regexp.MustCompile(`(?i)\bkill\s+-9\s+-1\b`),
		regexp.MustCompile(`(?i)\b(?:shutdown|reboot|poweroff|halt)\b`),
		regexp.MustCompile(`(?i)(?:>|tee\s+|cp\s+.*|mv\s+.*|write.*)\s*(?:/etc/|/usr/|/bin/|/sbin/|/boot/|/sys/|/proc/|c:[\\/]windows[\\/]|system32)`),
	}

	systemPathPattern = regexp.MustCompile(`(?i)(?:^|[\s"'=])(?:/etc/|/usr/|/bin/|/sbin/|/boot/|/sys/|/proc/|c:[\\/]windows[\\/]|.*system32[\\/])`)

	highToolHints = []string{
		"bash", "shell", "exec", "command", "run_command", "powershell", "pwsh",
		"terminal", "cmd", "write", "edit", "patch", "apply_patch", "str_replace",
		"filechange", "file_change", "create_file", "delete", "remove", "unlink",
		"rm ", "mv ", "chmod", "chown", "curl", "wget", "npm install", "pip install",
		"git push", "git commit", "git rebase", "git checkout", "git merge",
	}

	lowToolHints = []string{
		"read", "view", "search", "grep", "glob", "list", "ls", "find",
		"inspect", "get_", "status", "diff", "cat", "web_search", "lookup",
	}
)

// ClassifyApprovalRisk evaluates the risk level and destructiveness of a tool
// approval request from its tool name, human summary, and raw detail text.
// Returned risk is one of RiskLow, RiskMedium, RiskHigh, or RiskDestructive.
func ClassifyApprovalRisk(toolName, summary, detail string) (risk string, destructive bool) {
	tool := strings.ToLower(strings.TrimSpace(toolName))
	sum := strings.ToLower(strings.TrimSpace(summary))
	det := strings.ToLower(strings.TrimSpace(detail))
	combined := strings.Join([]string{tool, sum, det}, " ")

	for _, re := range destructivePatterns {
		if re.MatchString(combined) {
			return RiskDestructive, true
		}
	}
	// PowerShell Remove-Item with both -Recurse and -Force (any order).
	if strings.Contains(combined, "remove-item") && strings.Contains(combined, "-recurse") && strings.Contains(combined, "-force") {
		return RiskDestructive, true
	}
	// Check writes/edits/deletes targeting OS system directories directly.
	if isMutatingTool(tool, sum) && systemPathPattern.MatchString(combined) {
		return RiskDestructive, true
	}

	// Read-only tools stay low unless they matched a destructive rule above.
	if isLowRiskOnly(tool, sum) && !containsAny(sum, highToolHints) {
		return RiskLow, false
	}

	if containsAny(tool, highToolHints) || containsAny(sum, highToolHints) {
		return RiskHigh, false
	}
	if containsAny(tool, lowToolHints) || containsAny(sum, lowToolHints) {
		return RiskLow, false
	}
	return RiskMedium, false
}

func isMutatingTool(tool, sum string) bool {
	mut := []string{"write", "edit", "patch", "delete", "remove", "unlink", "filechange", "file_change", "create_file", "bash", "shell", "exec", "command"}
	return containsAny(tool, mut) || containsAny(sum, mut)
}

func isLowRiskOnly(tool, sum string) bool {
	if tool == "" {
		return false
	}
	for _, h := range highToolHints {
		if strings.Contains(tool, h) {
			return false
		}
	}
	for _, l := range lowToolHints {
		if strings.Contains(tool, l) {
			return true
		}
	}
	_ = sum
	return false
}

func containsAny(s string, subs []string) bool {
	if s == "" {
		return false
	}
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func normalizeRuleCwd(cwd string) string {
	return normSessPath(cwd)
}

var (
	shellCommandTools = map[string]bool{
		"bash": true, "shell": true, "sh": true, "zsh": true, "fish": true,
		"cmd": true, "cmd.exe": true, "powershell": true, "pwsh": true,
		"terminal": true, "exec": true, "execute": true, "command": true,
		"commandexecution": true, "command_execution": true,
		"run_command": true, "run_shell_command": true, "exec_command": true,
		"local_shell": true, "shell_command": true,
	}

	subcommandExecutables = map[string]bool{
		"go": true, "git": true, "npm": true, "pnpm": true, "yarn": true, "bun": true,
		"cargo": true, "docker": true, "docker-compose": true, "podman": true,
		"kubectl": true, "helm": true, "terraform": true, "gh": true, "glab": true,
		"uv": true, "poetry": true, "pip": true, "pip3": true, "dotnet": true,
		"aws": true, "gcloud": true, "az": true, "brew": true, "apt": true,
		"apt-get": true, "systemctl": true, "rustup": true, "flutter": true,
		"dart": true, "swift": true, "zig": true, "mix": true, "conda": true,
		"mamba": true, "jj": true, "hg": true, "svn": true, "gotta": true,
		"npx": true, "composer": true, "bundle": true, "nix": true,
	}

	gitFlagsWithArg = map[string]bool{
		"-c": true, "-C": true, "--git-dir": true, "--work-tree": true,
		"--namespace": true, "--config-env": true,
	}
)

func isShellCommandTool(normTool string) bool {
	if normTool == "" {
		return false
	}
	if shellCommandTools[normTool] {
		return true
	}
	for _, sub := range []string{"bash", "shell", "powershell", "pwsh", "terminal", "commandexecution", "run_command", "exec_command"} {
		if strings.Contains(normTool, sub) {
			return true
		}
	}
	return false
}

// ApprovalToolKey returns the normalized Allow Always rule key for an approval
// request. For shell/command tools, it binds the executable (and subcommand for
// multi-subcommand CLIs) alongside the tool name so allowing e.g. `go test`
// never silently authorizes unrelated commands like `rm` or `go vet`.
func ApprovalToolKey(toolName, text, command string) string {
	return approvalToolKey(toolName, text, command)
}

func approvalToolKey(toolName, text, command string) string {
	normTool := strings.ToLower(strings.TrimSpace(toolName))
	if normTool != "" && !isShellCommandTool(normTool) {
		return normTool
	}
	cmdSrc := strings.TrimSpace(command)
	if cmdSrc == "" && text != "" && !strings.EqualFold(strings.TrimSpace(text), normTool) {
		cmdSrc = strings.TrimSpace(text)
	}
	prefix := extractCommandPrefix(cmdSrc)
	if normTool != "" {
		if prefix != "" {
			return normTool + ":" + prefix
		}
		return normTool
	}
	return prefix
}

// extractCommandPrefix derives a normalized executable/subcommand signature
// from a shell command line. Chained/piped commands keep every segment's prefix
// (joined by ';') and command substitution / output redirection carry a marker
// so compound commands never accidentally match a simple single-command rule.
func extractCommandPrefix(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return ""
	}
	// Unwrap outer shell wrappers like `bash -lc "go test ./..."` or `pwsh -Command "..."`.
	for i := 0; i < 3; i++ {
		inner, ok := unwrapShellWrapper(cmd)
		if !ok || inner == cmd {
			break
		}
		cmd = strings.TrimSpace(inner)
	}
	hasSubshellOrRedir := hasUnsafeShellMeta(cmd)
	segments := splitShellSegments(cmd)
	var parts []string
	for _, seg := range segments {
		if p := extractSingleSegmentPrefix(seg); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	sig := strings.Join(parts, ";")
	if hasSubshellOrRedir {
		sig += ";<meta>"
	}
	return sig
}

func unwrapShellWrapper(cmd string) (string, bool) {
	toks := tokenizeShell(cmd)
	if len(toks) < 3 {
		return "", false
	}
	exe := normalizeExeName(toks[0])
	switch exe {
	case "bash", "sh", "zsh", "dash", "ksh", "fish":
		for i := 1; i < len(toks)-1; i++ {
			t := toks[i]
			if t == "-c" || t == "-lc" || t == "-cl" || t == "-ic" || t == "-ci" || (strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--") && strings.ContainsRune(t, 'c')) {
				return strings.TrimSpace(toks[i+1]), true
			}
			if !strings.HasPrefix(t, "-") {
				return "", false
			}
		}
	case "cmd":
		for i := 1; i < len(toks)-1; i++ {
			low := strings.ToLower(toks[i])
			if low == "/c" || low == "/k" {
				return strings.TrimSpace(strings.Join(toks[i+1:], " ")), true
			}
			if !strings.HasPrefix(low, "/") {
				return "", false
			}
		}
	case "powershell", "pwsh":
		for i := 1; i < len(toks)-1; i++ {
			low := strings.ToLower(toks[i])
			if low == "-command" || low == "-c" {
				return strings.TrimSpace(strings.Join(toks[i+1:], " ")), true
			}
			if !strings.HasPrefix(low, "-") {
				return "", false
			}
		}
	}
	return "", false
}

func hasUnsafeShellMeta(s string) bool {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
		if inSingle {
			continue
		}
		if ch == '`' {
			return true
		}
		if ch == '$' && i+1 < len(s) && s[i+1] == '(' {
			return true
		}
		if !inDouble && ch == '>' {
			// Allow benign stderr-to-stdout merge like 2>&1, reject file redirections.
			if i+2 < len(s) && s[i+1] == '&' && (s[i+2] == '1' || s[i+2] == '2') {
				continue
			}
			return true
		}
	}
	return false
}

func splitShellSegments(s string) []string {
	var segs []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false
	flush := func() {
		if t := strings.TrimSpace(cur.String()); t != "" {
			segs = append(segs, t)
		}
		cur.Reset()
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && !inDouble {
			if ch == ';' || ch == '\n' || ch == '\r' {
				flush()
				continue
			}
			if ch == '|' {
				if i+1 < len(s) && s[i+1] == '|' {
					i++
				}
				flush()
				continue
			}
			if ch == '&' && i+1 < len(s) && s[i+1] == '&' {
				i++
				flush()
				continue
			}
		}
		cur.WriteByte(ch)
	}
	flush()
	return segs
}

func tokenizeShell(s string) []string {
	var out []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false
	hasTok := false
	flush := func() {
		if hasTok {
			out = append(out, cur.String())
			cur.Reset()
			hasTok = false
		}
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			cur.WriteByte(ch)
			hasTok = true
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			// On Windows paths like C:\foo\bar, only treat backslash as escape
			// before quote or whitespace or backslash.
			if i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\'' || s[i+1] == ' ' || s[i+1] == '\\') {
				escaped = true
				continue
			}
			cur.WriteByte(ch)
			hasTok = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			hasTok = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			hasTok = true
			continue
		}
		if !inSingle && !inDouble && (ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r') {
			flush()
			continue
		}
		cur.WriteByte(ch)
		hasTok = true
	}
	flush()
	return out
}

func isEnvAssignToken(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := tok[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_' || (i > 0 && c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return true
}

func normalizeExeName(raw string) string {
	t := strings.TrimSpace(raw)
	t = strings.TrimLeft(t, "(")
	t = strings.TrimRight(t, ")")
	if t == "" {
		return ""
	}
	low := strings.ToLower(t)
	// Strip absolute directory prefix (/usr/bin/git, C:\Go\bin\go.exe) while
	// preserving relative script paths (./scripts/foo.sh) distinctly.
	if strings.HasPrefix(low, "/") || (len(low) >= 3 && low[1] == ':' && (low[2] == '\\' || low[2] == '/')) {
		slash := strings.ReplaceAll(low, `\`, `/`)
		low = path.Base(slash)
	}
	for _, ext := range []string{".exe", ".cmd", ".bat"} {
		if strings.HasSuffix(low, ext) && len(low) > len(ext) {
			low = strings.TrimSuffix(low, ext)
			break
		}
	}
	return low
}

func isSubcommandToken(tok string) bool {
	if tok == "" || strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "/") || strings.HasPrefix(tok, ".") || strings.HasPrefix(tok, "~") {
		return false
	}
	if strings.ContainsAny(tok, `/\=:;*?<>|"'`) {
		return false
	}
	for _, r := range tok {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func extractSingleSegmentPrefix(seg string) string {
	toks := tokenizeShell(seg)
	i := 0
	for i < len(toks) {
		t := toks[i]
		if t == "" || isEnvAssignToken(t) {
			i++
			continue
		}
		if strings.EqualFold(t, "env") {
			i++
			continue
		}
		break
	}
	if i >= len(toks) {
		return ""
	}
	exe := normalizeExeName(toks[i])
	if exe == "" {
		return ""
	}
	if !subcommandExecutables[exe] {
		return exe
	}
	// Find subcommand token, skipping global flags (e.g. `git -C repo status`).
	for j := i + 1; j < len(toks); j++ {
		tok := toks[j]
		if strings.HasPrefix(tok, "-") {
			if exe == "git" && gitFlagsWithArg[tok] {
				j++ // skip flag argument
			}
			continue
		}
		if isSubcommandToken(tok) {
			return exe + " " + strings.ToLower(tok)
		}
		break
	}
	return exe
}

// extractShellCdTarget detects an explicit `cd <dir>` (or PowerShell `Set-Location <dir>`)
// command and resolves it against currentCwd. When allowCompound is false, only a
// standalone directory change (or `cd <dir> && pwd`) matches so transient one-liners
// like `cd subdir && make` do not falsely move stateless shells.
func extractShellCdTarget(cmd, currentCwd string, allowCompound bool) string {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return ""
	}
	// Ignore explicit subshell grouping `(cd foo && ...)`.
	if strings.HasPrefix(cmd, "(") {
		return ""
	}
	segs := splitShellSegments(cmd)
	if len(segs) == 0 {
		return ""
	}
	if !allowCompound && len(segs) > 1 {
		// Allow `cd <dir> && pwd` only; skip general multi-step commands for stateless shells.
		if len(segs) != 2 || !strings.EqualFold(strings.TrimSpace(segs[1]), "pwd") {
			return ""
		}
	}
	resolved := strings.TrimSpace(currentCwd)
	changed := false
	for _, seg := range segs {
		toks := tokenizeShell(seg)
		if len(toks) < 2 {
			continue
		}
		exe := normalizeExeName(toks[0])
		if exe != "cd" && exe != "set-location" && exe != "sl" && exe != "chdir" {
			continue
		}
		target := ""
		for j := 1; j < len(toks); j++ {
			t := strings.TrimSpace(toks[j])
			if t == "" || t == "--" {
				continue
			}
			if strings.HasPrefix(t, "-") {
				if t == "-" {
					target = ""
					break
				}
				continue
			}
			target = t
			break
		}
		if target == "" || target == "-" || strings.Contains(target, "$") || strings.Contains(target, "%") || strings.HasPrefix(target, "~") {
			continue
		}
		next := resolveDirPath(resolved, target)
		if next != "" {
			resolved = next
			changed = true
		}
	}
	if !changed {
		return ""
	}
	return resolved
}

func resolveDirPath(base, target string) string {
	t := strings.TrimSpace(target)
	if t == "" {
		return ""
	}
	isWinAbs := len(t) >= 3 && ((t[0] >= 'a' && t[0] <= 'z') || (t[0] >= 'A' && t[0] <= 'Z')) && t[1] == ':' && (t[2] == '\\' || t[2] == '/')
	if isWinAbs {
		return filepath.Clean(t)
	}
	if strings.HasPrefix(t, "/") {
		return path.Clean(t)
	}
	if base == "" {
		return ""
	}
	// Preserve path separator style of base (Windows drive vs POSIX).
	baseIsWin := len(base) >= 2 && ((base[0] >= 'a' && base[0] <= 'z') || (base[0] >= 'A' && base[0] <= 'Z')) && base[1] == ':'
	if baseIsWin {
		return filepath.Clean(base + `\` + strings.ReplaceAll(t, `/`, `\`))
	}
	return path.Clean(strings.TrimRight(base, "/") + "/" + strings.ReplaceAll(t, `\`, `/`))
}

func isAllowAlwaysChoice(optionID, chosenLabel string, opts []ApprovalOption) bool {
	oid := strings.ToLower(strings.TrimSpace(optionID))
	for _, o := range opts {
		if strings.EqualFold(o.ID, optionID) && strings.EqualFold(o.Kind, "allow_always") {
			return true
		}
	}
	switch oid {
	case "allow_always", "acceptforsession", "accept_for_session", "always", "always_allow":
		return true
	}
	if strings.Contains(oid, "always") {
		return true
	}
	lbl := strings.ToLower(strings.TrimSpace(chosenLabel))
	return strings.Contains(lbl, "always")
}

func pickAllowOptionID(opts []ApprovalOption) string {
	for _, o := range opts {
		if strings.EqualFold(o.Kind, "allow_once") && o.ID != "" {
			return o.ID
		}
	}
	for _, o := range opts {
		if strings.EqualFold(o.Kind, "allow_always") && o.ID != "" {
			return o.ID
		}
	}
	for _, o := range opts {
		if !strings.EqualFold(o.Kind, "reject") && o.ID != "" {
			return o.ID
		}
	}
	return ""
}
