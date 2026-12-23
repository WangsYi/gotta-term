package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

func promptSuggestMode() string {
	switch strings.ToLower(strings.TrimSpace(settings.Current().Values().PromptSuggestions)) {
	case "off", "false", "0":
		return "off"
	case "llm":
		return "llm"
	default:
		return "auto"
	}
}

func (p *AgentSessionPane) currentSuggestTurnKey(snap agentproto.Snapshot) string {
	if len(snap.Entries) == 0 {
		return ""
	}
	last := snap.Entries[len(snap.Entries)-1]
	return fmt.Sprintf("%s:%d:%s:%d", snap.State, len(snap.Entries), last.ID, len(last.Text))
}

func (p *AgentSessionPane) activePromptSuggestion(snap agentproto.Snapshot) string {
	mode := promptSuggestMode()
	if mode == "off" || strings.TrimSpace(p.Prompt) != "" {
		return ""
	}
	switch snap.State {
	case agentproto.StateWorking, agentproto.StateStarting, agentproto.StateBlocked, agentproto.StateExited:
		return ""
	}
	key := p.currentSuggestTurnKey(snap)
	if key == "" || p.suggestDismissedKey == key {
		return ""
	}
	// 1. Native agent-authored suggestion (e.g. Claude Code prompt_suggestion).
	if s := strings.TrimSpace(snap.PromptSuggestion); s != "" {
		return s
	}
	// 2. Optional lightweight LLM suggestion (when mode == "llm" and ready for this turn).
	if mode == "llm" && p.suggestTurnKey == key && strings.TrimSpace(p.suggestLLMText) != "" {
		return strings.TrimSpace(p.suggestLLMText)
	}
	// 3. Zero-cost local heuristic fallback.
	return computeLocalPromptSuggestion(snap)
}

func computeLocalPromptSuggestion(snap agentproto.Snapshot) string {
	if len(snap.Entries) == 0 {
		return ""
	}
	if snap.State == agentproto.StateError || strings.TrimSpace(snap.Err) != "" {
		return i18n.T("gotta.suggest.fix_error")
	}

	// Inspect only the most recent turn (after the last user message).
	start := 0
	for i := len(snap.Entries) - 1; i >= 0; i-- {
		if snap.Entries[i].Kind == agentproto.EntryUser {
			start = i + 1
			break
		}
	}
	var (
		hasFailedTool bool
		editedFiles   bool
		ranTests      bool
		testsPassed   bool
		lastAsst      string
		pendingPlan   bool
	)
	for _, ent := range snap.Entries[start:] {
		switch ent.Kind {
		case agentproto.EntryToolCall:
			if strings.EqualFold(ent.ToolStatus, "failed") || strings.EqualFold(ent.ToolStatus, "error") {
				hasFailedTool = true
			}
			nm := strings.ToLower(ent.ToolName + " " + ent.ToolKind)
			det := strings.ToLower(ent.ToolDetail + " " + ent.Command)
			if strings.Contains(nm, "edit") || strings.Contains(nm, "write") || strings.Contains(nm, "patch") || ent.DiffText != "" {
				editedFiles = true
			}
			if strings.Contains(det, "go test") || strings.Contains(det, "pytest") || strings.Contains(det, "npm test") ||
				strings.Contains(det, "vitest") || strings.Contains(det, "cargo test") {
				ranTests = true
				if strings.EqualFold(ent.ToolStatus, "completed") && !strings.Contains(det, "fail") {
					testsPassed = true
				}
			}
		case agentproto.EntryPlan:
			for _, st := range ent.PlanSteps {
				if st.Status != "completed" {
					pendingPlan = true
					break
				}
			}
		case agentproto.EntryAssistant:
			if t := strings.TrimSpace(ent.Text); t != "" {
				lastAsst = t
			}
		}
	}

	if hasFailedTool {
		return i18n.T("gotta.suggest.fix_error")
	}
	if editedFiles && !ranTests {
		return i18n.T("gotta.suggest.run_tests")
	}
	if ranTests && testsPassed {
		return i18n.T("gotta.suggest.review_diff")
	}
	if pendingPlan {
		return i18n.T("gotta.suggest.next_step")
	}
	if lastAsst != "" {
		tail := lastAsst
		if utf8.RuneCountInString(tail) > 120 {
			r := []rune(tail)
			tail = string(r[len(r)-120:])
		}
		if strings.ContainsAny(tail, "?？") {
			return i18n.T("gotta.suggest.proceed")
		}
	}
	return ""
}

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// maybeFetchLLMSuggestion queries the user's lightweight OpenAI-compatible LLM
// (reusing voice polish credentials) over ONLY the last 1-2 turns (~500 tokens),
// avoiding prompt-cache invalidation on the main agent session.
func (p *AgentSessionPane) maybeFetchLLMSuggestion(snap agentproto.Snapshot) {
	if promptSuggestMode() != "llm" || p.suggestFetching || p.W == nil {
		return
	}
	if strings.TrimSpace(snap.PromptSuggestion) != "" {
		return
	}
	switch snap.State {
	case agentproto.StateWorking, agentproto.StateStarting, agentproto.StateBlocked, agentproto.StateExited:
		return
	}
	key := p.currentSuggestTurnKey(snap)
	if key == "" || p.suggestTurnKey == key || p.suggestDismissedKey == key {
		return
	}
	v := settings.Current().Values()
	baseURL := strings.TrimRight(strings.TrimSpace(v.VoicePolishBaseURL), "/")
	apiKey := strings.TrimSpace(v.VoicePolishAPIKey)
	model := strings.TrimSpace(v.VoicePolishModel)
	if baseURL == "" || apiKey == "" {
		return
	}
	if model == "" {
		model = "gpt-4o-mini"
	}

	var lastUser, lastAsst string
	for i := len(snap.Entries) - 1; i >= 0; i-- {
		e := snap.Entries[i]
		if lastAsst == "" && e.Kind == agentproto.EntryAssistant && strings.TrimSpace(e.Text) != "" {
			lastAsst = truncateRunes(e.Text, 600)
		} else if lastUser == "" && e.Kind == agentproto.EntryUser && strings.TrimSpace(e.Text) != "" {
			lastUser = truncateRunes(e.Text, 300)
		}
		if lastUser != "" && lastAsst != "" {
			break
		}
	}
	if lastAsst == "" {
		return
	}

	p.suggestFetching = true
	p.suggestTurnKey = key
	p.suggestLLMText = ""
	w := p.W
	go func() {
		defer func() {
			w.post(func() { p.suggestFetching = false })
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		endpoint := baseURL + "/chat/completions"
		body, _ := json.Marshal(map[string]any{
			"model":       model,
			"max_tokens":  40,
			"temperature": 0.2,
			"messages": []map[string]string{
				{
					"role":    "system",
					"content": "Predict the user's single most likely next short message (<=15 Chinese characters or <=8 English words) for a coding assistant session. Output ONLY the suggested message with no quotes or explanation.",
				},
				{
					"role":    "user",
					"content": fmt.Sprintf("User: %s\nAssistant: %s", lastUser, lastAsst),
				},
			},
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+apiKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
		if err != nil || resp.StatusCode >= 300 {
			return
		}
		var parsed struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if json.Unmarshal(raw, &parsed) != nil || len(parsed.Choices) == 0 {
			return
		}
		sug := strings.TrimSpace(parsed.Choices[0].Message.Content)
		sug = strings.Trim(sug, "\"'`「」")
		sug = strings.Split(sug, "\n")[0]
		if sug == "" || utf8.RuneCountInString(sug) > 64 {
			return
		}
		w.post(func() {
			if p.suggestTurnKey == key {
				p.suggestLLMText = sug
				w.changed()
			}
		})
	}()
}
