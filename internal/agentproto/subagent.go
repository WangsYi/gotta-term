package agentproto

import "strings"

// isSubagentToolName reports whether a tool call name represents delegating work
// to a child/subagent, swarm, or teamwork orchestrator.
func isSubagentToolName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return false
	}
	switch n {
	case "task", "agent", "invoke_subagent", "browser_subagent", "spawn_agent",
		"run_subagent", "subagent", "delegate", "swarm", "teamwork", "run_workflow":
		return true
	}
	return strings.Contains(n, "subagent") ||
		strings.Contains(n, "spawn_agent") ||
		strings.Contains(n, "invoke_subagent") ||
		strings.HasPrefix(n, "swarm:") ||
		strings.Contains(n, "swarm worker")
}

func normalizeActivityStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "completed", "done", "succeeded", "success", "finished":
		return "done"
	case "failed", "error", "errored", "interrupted", "cancelled", "canceled":
		return "error"
	case "pending", "pendinginit", "pending_init", "running", "in_progress", "started", "interacted":
		return "running"
	case "shutdown", "closed", "notfound", "not_found":
		return "done"
	default:
		if s == "" {
			return "running"
		}
		return s
	}
}

func shortThreadID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) <= 10 {
		return id
	}
	return id[len(id)-8:]
}

// buildSubagentCardFromTool builds an ActivityCard for a subagent-style tool call
// across ACP, Claude Stream-JSON, and Pi RPC.
func buildSubagentCardFromTool(id, toolName, status, detail string, rawInput map[string]any) ActivityCard {
	role := strings.TrimSpace(toolName)
	title := role
	prompt := ""
	model := ""
	effort := ""
	if rawInput != nil {
		if r := strVal(rawInput, "Role", "role", "subagent_type", "TypeName", "type_name", "name"); r != "" {
			role = r
		}
		if d := strVal(rawInput, "description", "title", "brief"); d != "" {
			title = d
		} else if role != "" && !strings.EqualFold(role, toolName) {
			title = role
		}
		prompt = strVal(rawInput, "Prompt", "prompt", "brief", "task", "instructions", "message")
		model = strVal(rawInput, "Model", "model")
		effort = strVal(rawInput, "effort", "reasoningEffort", "reasoning_effort")
	}
	if title == "" {
		title = "Subagent"
	}
	card := ActivityCard{
		ID:     "sub-" + strings.TrimSpace(id),
		Kind:   "subagent",
		Title:  title,
		Role:   role,
		Model:  model,
		Effort: effort,
		Prompt: prompt,
		Status: normalizeActivityStatus(status),
	}
	if detail != "" {
		if card.Status == "running" && card.Prompt == "" {
			card.Prompt = detail
		} else if card.Status != "running" {
			card.Output = detail
		} else {
			card.Detail = detail
		}
	}
	return card
}
