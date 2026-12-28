package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

func (s *Server) translateAndForward(
	ctx context.Context,
	w http.ResponseWriter,
	inProto, outProto, baseURL, apiKey, model string,
	payload map[string]any,
	isStream bool,
) (int, error) {
	switch {
	case inProto == "anthropic-messages" && outProto == "openai-completions":
		upBody := anthropicToOpenAIChat(payload, model, isStream)
		return s.doOpenAIChatForAnthropic(ctx, w, baseURL, apiKey, upBody, model, isStream)

	case inProto == "openai-completions" && outProto == "anthropic-messages":
		upBody := openAIChatToAnthropic(payload, model, isStream)
		return s.doAnthropicForOpenAIChat(ctx, w, baseURL, apiKey, upBody, model, isStream)

	case inProto == "openai-responses" && outProto == "openai-completions":
		upBody := openAIResponsesToChat(payload, model, isStream)
		return s.doOpenAIChatForResponses(ctx, w, baseURL, apiKey, upBody, model, isStream)

	default:
		// Unsupported direct pair: fall back to sending bare model to upstream's native format.
		payload["model"] = model
		outBody, _ := json.Marshal(payload)
		return s.passthrough(ctx, w, joinUpstreamURL(baseURL, outProto), outProto, apiKey, outBody)
	}
}

// ---------------------------------------------------------------------------
// Anthropic Messages -> OpenAI Chat Completions
// ---------------------------------------------------------------------------

func anthropicToOpenAIChat(in map[string]any, model string, stream bool) map[string]any {
	var msgs []map[string]any
	if sys := extractAnthropicText(in["system"]); sys != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": sys})
	}
	if rawMsgs, ok := in["messages"].([]any); ok {
		for _, item := range rawMsgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := m["role"].(string)
			switch content := m["content"].(type) {
			case string:
				msgs = append(msgs, map[string]any{"role": role, "content": content})
			case []any:
				var textParts []string
				var toolCalls []map[string]any
				var toolResults []map[string]any
				for _, blkRaw := range content {
					blk, ok := blkRaw.(map[string]any)
					if !ok {
						continue
					}
					btype, _ := blk["type"].(string)
					switch btype {
					case "text":
						if t, _ := blk["text"].(string); t != "" {
							textParts = append(textParts, t)
						}
					case "tool_use":
						id, _ := blk["id"].(string)
						name, _ := blk["name"].(string)
						argsBytes, _ := json.Marshal(blk["input"])
						toolCalls = append(toolCalls, map[string]any{
							"id":   id,
							"type": "function",
							"function": map[string]any{
								"name":      name,
								"arguments": string(argsBytes),
							},
						})
					case "tool_result":
						id, _ := blk["tool_use_id"].(string)
						toolResults = append(toolResults, map[string]any{
							"role":         "tool",
							"tool_call_id": id,
							"content":      extractAnthropicText(blk["content"]),
						})
					}
				}
				if len(toolResults) > 0 {
					msgs = append(msgs, toolResults...)
				}
				if len(textParts) > 0 || len(toolCalls) > 0 {
					msg := map[string]any{"role": role}
					if len(textParts) > 0 {
						msg["content"] = strings.Join(textParts, "\n")
					}
					if len(toolCalls) > 0 {
						msg["tool_calls"] = toolCalls
					}
					msgs = append(msgs, msg)
				}
			}
		}
	}
	out := map[string]any{
		"model":    model,
		"messages": msgs,
		"stream":   stream,
	}
	if v, ok := in["max_tokens"]; ok {
		out["max_tokens"] = v
	}
	if v, ok := in["temperature"]; ok {
		out["temperature"] = v
	}
	if rawTools, ok := in["tools"].([]any); ok && len(rawTools) > 0 {
		var tools []map[string]any
		for _, rt := range rawTools {
			t, ok := rt.(map[string]any)
			if !ok {
				continue
			}
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t["name"],
					"description": t["description"],
					"parameters":  t["input_schema"],
				},
			})
		}
		if len(tools) > 0 {
			out["tools"] = tools
		}
	}
	return out
}

func extractAnthropicText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var parts []string
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				if t, _ := m["text"].(string); t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func (s *Server) doOpenAIChatForAnthropic(ctx context.Context, w http.ResponseWriter, baseURL, apiKey string, upBody map[string]any, model string, stream bool) (int, error) {
	data, _ := json.Marshal(upBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(baseURL, "openai-completions"), bytes.NewReader(data))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	setUpstreamAuth(req, "openai-completions", apiKey)
	resp, err := s.client.Do(req)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(resp.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(raw)
		return resp.StatusCode, fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	if !stream {
		var oai map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&oai); err != nil {
			writeJSONError(w, http.StatusBadGateway, "invalid upstream json")
			return http.StatusBadGateway, err
		}
		writeJSON(w, http.StatusOK, openAIChatRespToAnthropic(oai, model))
		return http.StatusOK, nil
	}

	// Streaming SSE: OpenAI chunks -> Anthropic Messages events
	fl := startSSE(w)
	writeSSEEvent(w, fl, "message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":      "msg_gotta",
			"type":    "message",
			"role":    "assistant",
			"model":   model,
			"content": []any{},
			"usage":   map[string]any{"input_tokens": 0, "output_tokens": 0},
		},
	})
	textOpened := false
	nextIdx := 0
	toolIdxMap := map[int]int{}
	stopReason := "end_turn"

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		chunkStr := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if chunkStr == "[DONE]" {
			break
		}
		var chunk map[string]any
		if json.Unmarshal([]byte(chunkStr), &chunk) != nil {
			continue
		}
		choices, _ := chunk["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		ch, _ := choices[0].(map[string]any)
		if fr, _ := ch["finish_reason"].(string); fr != "" {
			stopReason = mapOpenAIFinishToAnthropic(fr)
		}
		delta, _ := ch["delta"].(map[string]any)
		if txt, _ := delta["content"].(string); txt != "" {
			if !textOpened {
				textOpened = true
				writeSSEEvent(w, fl, "content_block_start", map[string]any{
					"type":          "content_block_start",
					"index":         nextIdx,
					"content_block": map[string]any{"type": "text", "text": ""},
				})
				nextIdx++
			}
			writeSSEEvent(w, fl, "content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": 0,
				"delta": map[string]any{"type": "text_delta", "text": txt},
			})
		}
		if tcs, ok := delta["tool_calls"].([]any); ok {
			for _, tcRaw := range tcs {
				tc, ok := tcRaw.(map[string]any)
				if !ok {
					continue
				}
				oaiIdx := int(numVal(tc["index"]))
				fn, _ := tc["function"].(map[string]any)
				blkIdx, exists := toolIdxMap[oaiIdx]
				if !exists {
					blkIdx = nextIdx
					nextIdx++
					toolIdxMap[oaiIdx] = blkIdx
					writeSSEEvent(w, fl, "content_block_start", map[string]any{
						"type":  "content_block_start",
						"index": blkIdx,
						"content_block": map[string]any{
							"type":  "tool_use",
							"id":    tc["id"],
							"name":  fn["name"],
							"input": map[string]any{},
						},
					})
				}
				if args, _ := fn["arguments"].(string); args != "" {
					writeSSEEvent(w, fl, "content_block_delta", map[string]any{
						"type":  "content_block_delta",
						"index": blkIdx,
						"delta": map[string]any{"type": "input_json_delta", "partial_json": args},
					})
				}
			}
		}
	}
	for i := 0; i < nextIdx; i++ {
		writeSSEEvent(w, fl, "content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": i,
		})
	}
	writeSSEEvent(w, fl, "message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stopReason},
		"usage": map[string]any{"output_tokens": 0},
	})
	writeSSEEvent(w, fl, "message_stop", map[string]any{"type": "message_stop"})
	return http.StatusOK, sc.Err()
}

func openAIChatRespToAnthropic(oai map[string]any, model string) map[string]any {
	var blocks []map[string]any
	stopReason := "end_turn"
	if choices, ok := oai["choices"].([]any); ok && len(choices) > 0 {
		ch, _ := choices[0].(map[string]any)
		if fr, _ := ch["finish_reason"].(string); fr != "" {
			stopReason = mapOpenAIFinishToAnthropic(fr)
		}
		if msg, ok := ch["message"].(map[string]any); ok {
			if txt, _ := msg["content"].(string); txt != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": txt})
			}
			if tcs, ok := msg["tool_calls"].([]any); ok {
				for _, tcRaw := range tcs {
					tc, ok := tcRaw.(map[string]any)
					if !ok {
						continue
					}
					fn, _ := tc["function"].(map[string]any)
					var inputObj any = map[string]any{}
					if argsStr, ok := fn["arguments"].(string); ok && strings.TrimSpace(argsStr) != "" {
						_ = json.Unmarshal([]byte(argsStr), &inputObj)
					}
					blocks = append(blocks, map[string]any{
						"type":  "tool_use",
						"id":    tc["id"],
						"name":  fn["name"],
						"input": inputObj,
					})
				}
			}
		}
	}
	usage := map[string]any{"input_tokens": 0, "output_tokens": 0}
	if u, ok := oai["usage"].(map[string]any); ok {
		usage["input_tokens"] = int(numVal(u["prompt_tokens"]))
		usage["output_tokens"] = int(numVal(u["completion_tokens"]))
	}
	id, _ := oai["id"].(string)
	if id == "" {
		id = "msg_gotta"
	}
	return map[string]any{
		"id":          id,
		"type":        "message",
		"role":        "assistant",
		"model":       model,
		"content":     blocks,
		"stop_reason": stopReason,
		"usage":       usage,
	}
}

func mapOpenAIFinishToAnthropic(fr string) string {
	switch fr {
	case "tool_calls":
		return "tool_use"
	case "length":
		return "max_tokens"
	default:
		return "end_turn"
	}
}

// ---------------------------------------------------------------------------
// OpenAI Chat Completions -> Anthropic Messages
// ---------------------------------------------------------------------------

func openAIChatToAnthropic(in map[string]any, model string, stream bool) map[string]any {
	var sysParts []string
	var msgs []map[string]any
	if rawMsgs, ok := in["messages"].([]any); ok {
		for _, item := range rawMsgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := m["role"].(string)
			contentStr, _ := m["content"].(string)
			switch role {
			case "system", "developer":
				if contentStr != "" {
					sysParts = append(sysParts, contentStr)
				}
			case "tool":
				id, _ := m["tool_call_id"].(string)
				msgs = append(msgs, map[string]any{
					"role": "user",
					"content": []map[string]any{{
						"type":        "tool_result",
						"tool_use_id": id,
						"content":     contentStr,
					}},
				})
			default:
				if contentStr != "" {
					msgs = append(msgs, map[string]any{"role": role, "content": contentStr})
				}
			}
		}
	}
	maxTokens := 4096
	if v := int(numVal(in["max_tokens"])); v > 0 {
		maxTokens = v
	}
	out := map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
		"messages":   msgs,
		"stream":     stream,
	}
	if len(sysParts) > 0 {
		out["system"] = strings.Join(sysParts, "\n")
	}
	if v, ok := in["temperature"]; ok {
		out["temperature"] = v
	}
	return out
}

func (s *Server) doAnthropicForOpenAIChat(ctx context.Context, w http.ResponseWriter, baseURL, apiKey string, upBody map[string]any, model string, stream bool) (int, error) {
	data, _ := json.Marshal(upBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(baseURL, "anthropic-messages"), bytes.NewReader(data))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	setUpstreamAuth(req, "anthropic-messages", apiKey)
	resp, err := s.client.Do(req)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(resp.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(raw)
		return resp.StatusCode, fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	if !stream {
		var ant map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&ant); err != nil {
			writeJSONError(w, http.StatusBadGateway, "invalid upstream json")
			return http.StatusBadGateway, err
		}
		text := extractAnthropicText(ant["content"])
		inTok, outTok := 0, 0
		if u, ok := ant["usage"].(map[string]any); ok {
			inTok = int(numVal(u["input_tokens"]))
			outTok = int(numVal(u["output_tokens"]))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":     "chatcmpl_gotta",
			"object": "chat.completion",
			"model":  model,
			"choices": []map[string]any{{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": text},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens":     inTok,
				"completion_tokens": outTok,
				"total_tokens":      inTok + outTok,
			},
		})
		return http.StatusOK, nil
	}

	fl := startSSE(w)
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ev) != nil {
			continue
		}
		if ev["type"] == "content_block_delta" {
			if delta, ok := ev["delta"].(map[string]any); ok && delta["type"] == "text_delta" {
				if txt, _ := delta["text"].(string); txt != "" {
					writeSSEData(w, fl, map[string]any{
						"id":     "chatcmpl_gotta",
						"object": "chat.completion.chunk",
						"model":  model,
						"choices": []map[string]any{{
							"index": 0,
							"delta": map[string]any{"content": txt},
						}},
					})
				}
			}
		}
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if fl != nil {
		fl.Flush()
	}
	return http.StatusOK, sc.Err()
}

// ---------------------------------------------------------------------------
// OpenAI Responses -> OpenAI Chat Completions
// ---------------------------------------------------------------------------

func openAIResponsesToChat(in map[string]any, model string, stream bool) map[string]any {
	var msgs []map[string]any
	if inst, _ := in["instructions"].(string); strings.TrimSpace(inst) != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": inst})
	}
	switch inp := in["input"].(type) {
	case string:
		msgs = append(msgs, map[string]any{"role": "user", "content": inp})
	case []any:
		for _, item := range inp {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := m["role"].(string)
			if role == "" {
				role = "user"
			}
			msgs = append(msgs, map[string]any{"role": role, "content": extractAnthropicText(m["content"])})
		}
	}
	out := map[string]any{
		"model":    model,
		"messages": msgs,
		"stream":   stream,
	}
	if v, ok := in["max_output_tokens"]; ok {
		out["max_tokens"] = v
	}
	if v, ok := in["temperature"]; ok {
		out["temperature"] = v
	}
	return out
}

func (s *Server) doOpenAIChatForResponses(ctx context.Context, w http.ResponseWriter, baseURL, apiKey string, upBody map[string]any, model string, stream bool) (int, error) {
	data, _ := json.Marshal(upBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(baseURL, "openai-completions"), bytes.NewReader(data))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	setUpstreamAuth(req, "openai-completions", apiKey)
	resp, err := s.client.Do(req)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(resp.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(raw)
		return resp.StatusCode, fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	if !stream {
		var oai map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&oai); err != nil {
			writeJSONError(w, http.StatusBadGateway, "invalid upstream json")
			return http.StatusBadGateway, err
		}
		text := ""
		if choices, ok := oai["choices"].([]any); ok && len(choices) > 0 {
			if ch, ok := choices[0].(map[string]any); ok {
				if msg, ok := ch["message"].(map[string]any); ok {
					text, _ = msg["content"].(string)
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":     "resp_gotta",
			"object": "response",
			"model":  model,
			"output": []map[string]any{{
				"type": "message",
				"role": "assistant",
				"content": []map[string]any{{
					"type": "output_text",
					"text": text,
				}},
			}},
			"output_text": text,
		})
		return http.StatusOK, nil
	}

	fl := startSSE(w)
	writeSSEEvent(w, fl, "response.created", map[string]any{
		"type":     "response.created",
		"response": map[string]any{"id": "resp_gotta", "object": "response", "model": model},
	})
	var full strings.Builder
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		cs := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if cs == "[DONE]" {
			break
		}
		var chunk map[string]any
		if json.Unmarshal([]byte(cs), &chunk) != nil {
			continue
		}
		choices, _ := chunk["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		ch, _ := choices[0].(map[string]any)
		delta, _ := ch["delta"].(map[string]any)
		if txt, _ := delta["content"].(string); txt != "" {
			full.WriteString(txt)
			writeSSEEvent(w, fl, "response.output_text.delta", map[string]any{
				"type":  "response.output_text.delta",
				"delta": txt,
			})
		}
	}
	writeSSEEvent(w, fl, "response.completed", map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":     "resp_gotta",
			"object": "response",
			"model":  model,
			"output": []map[string]any{{
				"type": "message",
				"role": "assistant",
				"content": []map[string]any{{
					"type": "output_text",
					"text": full.String(),
				}},
			}},
		},
	})
	return http.StatusOK, sc.Err()
}

func startSSE(w http.ResponseWriter) http.Flusher {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	return fl
}

func writeSSEEvent(w http.ResponseWriter, fl http.Flusher, event string, v any) {
	b, _ := json.Marshal(v)
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
	if fl != nil {
		fl.Flush()
	}
}

func writeSSEData(w http.ResponseWriter, fl http.Flusher, v any) {
	b, _ := json.Marshal(v)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	if fl != nil {
		fl.Flush()
	}
}

func numVal(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	default:
		return 0
	}
}
