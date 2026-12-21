package agentproto

import (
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

func approvalToolKey(toolName, text, command string) string {
	if t := strings.ToLower(strings.TrimSpace(toolName)); t != "" {
		return t
	}
	if c := strings.TrimSpace(command); c != "" {
		fields := strings.Fields(c)
		if len(fields) > 0 {
			return strings.ToLower(fields[0])
		}
	}
	if tx := strings.TrimSpace(text); tx != "" {
		fields := strings.Fields(tx)
		if len(fields) > 0 {
			return strings.ToLower(fields[0])
		}
	}
	return ""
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
