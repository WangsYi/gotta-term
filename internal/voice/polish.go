package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Polish runs an optional lightweight LLM post-edit pass over raw ASR output
// to strip filler words, restore punctuation, and normalize coding identifiers
// matching contextHints. On any failure or missing config, it safely returns rawText.
func Polish(ctx context.Context, cfg Config, rawText, contextHints string) (string, error) {
	rawText = strings.TrimSpace(rawText)
	if !cfg.PolishEnabled || rawText == "" {
		return rawText, nil
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.PolishBaseURL), "/")
	key := strings.TrimSpace(cfg.PolishAPIKey)
	mdl := strings.TrimSpace(cfg.PolishModel)
	if base == "" || key == "" || mdl == "" {
		return rawText, nil
	}
	sys := "Clean up this speech-to-text transcript for a coding prompt. Remove filler words (um, uh, 嗯, 那个, 就是), fix punctuation, preserve original language, and fix technical identifiers when matching the hints. Return ONLY the cleaned text."
	if h := strings.TrimSpace(contextHints); h != "" {
		sys += "\nHints: " + h
	}
	payload := map[string]any{
		"model":       mdl,
		"temperature": 0,
		"messages": []map[string]string{
			{"role": "system", "content": sys},
			{"role": "user", "content": rawText},
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return rawText, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(b))
	if err != nil {
		return rawText, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	cli := &http.Client{Timeout: 12 * time.Second}
	resp, err := cli.Do(req)
	if err != nil {
		return rawText, fmt.Errorf("polish request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return rawText, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return rawText, fmt.Errorf("polish HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return rawText, err
	}
	if len(parsed.Choices) == 0 {
		return rawText, nil
	}
	cleaned := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if cleaned == "" {
		return rawText, nil
	}
	return cleaned, nil
}
