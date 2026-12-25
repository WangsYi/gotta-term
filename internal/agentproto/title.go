package agentproto

import (
	"strings"
)

var nonTitlePrefixes = []string{
	"# agents.md instructions",
	"<instructions>",
	"<environment_context>",
	"<permissions instructions>",
	"<user_instructions>",
	"<collaboration_mode>",
	"<skills_instructions>",
	"<multi_agent_role>",
	"<multi_agent_mode>",
	"<system-reminder>",
	"<local-command-caveat>",
	"<command-name>",
	"<command-message>",
	"<turn_aborted>",
}

// SanitizeSessionTitle normalizes raw agent/user text into a clean single-line
// session title, rejecting injected instruction wrappers and bare slash commands.
func SanitizeSessionTitle(raw string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 64
	}
	s := strings.Join(strings.Fields(raw), " ")
	if s == "" {
		return ""
	}
	// Strip surrounding inline backticks once if wrapped cleanly.
	if len(s) >= 2 && strings.HasPrefix(s, "`") && strings.HasSuffix(s, "`") {
		s = strings.TrimSpace(s[1 : len(s)-1])
		if s == "" {
			return ""
		}
	}
	lower := strings.ToLower(s)
	for _, pfx := range nonTitlePrefixes {
		if strings.HasPrefix(lower, pfx) {
			return ""
		}
	}
	// Reject bare slash commands with no topic (e.g. "/clear", "/model").
	if strings.HasPrefix(s, "/") && !strings.Contains(s, " ") {
		return ""
	}
	// Strip leading markdown heading markers (e.g. "# Title").
	for strings.HasPrefix(s, "#") {
		trimmed := strings.TrimPrefix(s, "#")
		if strings.HasPrefix(trimmed, " ") {
			s = strings.TrimSpace(trimmed)
		} else {
			break
		}
	}
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) > maxRunes {
		if maxRunes <= 1 {
			return string(r[:maxRunes])
		}
		return string(r[:maxRunes-1]) + "…"
	}
	return s
}

func firstRealUserTitleFromEntries(entries []Entry, maxRunes int) string {
	for _, ent := range entries {
		if ent.Kind != EntryUser {
			continue
		}
		if t := SanitizeSessionTitle(ent.Text, maxRunes); t != "" {
			return t
		}
	}
	return ""
}
