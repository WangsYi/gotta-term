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
	providerID string,
	inProto, outProto, baseURL, apiKey, model string,
	clientHeaders http.Header,
	payload map[string]any,
	isStream bool,
) (int, error) {
	switch {
	case inProto == "anthropic-messages" && outProto == "openai-completions":
		upBody := anthropicToOpenAIChat(payload, model, isStream)
		return s.doOpenAIChatForAnthropic(ctx, w, providerID, baseURL, apiKey, clientHeaders, upBody, model, isStream)

	case inProto == "anthropic-messages" && outProto == "openai-responses":
		upBody := anthropicToOpenAIResponses(payload, model, isStream)
		return s.doOpenAIResponsesForAnthropic(ctx, w, providerID, baseURL, apiKey, clientHeaders, upBody, model, isStream)

	case inProto == "openai-completions" && outProto == "anthropic-messages":
		upBody := openAIChatToAnthropic(payload, model, isStream)
		return s.doAnthropicForOpenAIChat(ctx, w, providerID, baseURL, apiKey, clientHeaders, upBody, model, isStream)

	case inProto == "openai-completions" && outProto == "openai-responses":
		upBody := openAIChatToResponses(payload, model, isStream)
		return s.doOpenAIResponsesForChat(ctx, w, providerID, baseURL, apiKey, clientHeaders, upBody, model, isStream)

	case inProto == "openai-responses" && outProto == "openai-completions":
		upBody := openAIResponsesToChat(payload, model, isStream)
		return s.doOpenAIChatForResponses(ctx, w, providerID, baseURL, apiKey, clientHeaders, upBody, model, isStream)

	case inProto == "openai-responses" && outProto == "anthropic-messages":
		upBody := openAIResponsesToAnthropic(payload, model, isStream)
		return s.doAnthropicForResponses(ctx, w, providerID, baseURL, apiKey, clientHeaders, upBody, model, isStream)

	default:
		// Unsupported direct pair: fall back to sending bare model to upstream's native format.
		payload["model"] = model
		outBody, _ := json.Marshal(payload)
		return s.passthrough(ctx, w, providerID, joinUpstreamURL(baseURL, outProto), baseURL, outProto, apiKey, clientHeaders, outBody)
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
				var oaiParts []map[string]any
				hasImage := false
				var thinkingParts []string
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
							oaiParts = append(oaiParts, map[string]any{"type": "text", "text": t})
						}
					case "image":
						if src, ok := blk["source"].(map[string]any); ok {
							if url := anthropicImageSourceURL(src); url != "" {
								hasImage = true
								oaiParts = append(oaiParts, map[string]any{
									"type":      "image_url",
									"image_url": map[string]any{"url": url},
								})
							}
						}
					case "thinking":
						if th, _ := blk["thinking"].(string); th != "" {
							thinkingParts = append(thinkingParts, th)
						}
					case "tool_use":
						id, _ := blk["id"].(string)
						name, _ := blk["name"].(string)
						argsStr := "{}"
						if blk["input"] != nil {
							if argsBytes, err := json.Marshal(blk["input"]); err == nil && len(argsBytes) > 0 && string(argsBytes) != "null" {
								argsStr = string(argsBytes)
							}
						}
						toolCalls = append(toolCalls, map[string]any{
							"id":   id,
							"type": "function",
							"function": map[string]any{
								"name":      name,
								"arguments": argsStr,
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
				if len(textParts) > 0 || hasImage || len(toolCalls) > 0 {
					msg := map[string]any{"role": role}
					if hasImage {
						msg["content"] = oaiParts
					} else if len(textParts) > 0 {
						msg["content"] = strings.Join(textParts, "\n")
					}
					if len(toolCalls) > 0 {
						msg["tool_calls"] = toolCalls
						if len(thinkingParts) > 0 && strings.EqualFold(role, "assistant") {
							msg["reasoning_content"] = strings.Join(thinkingParts, "\n")
						}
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
	if stream {
		out["stream_options"] = map[string]any{"include_usage": true}
	}
	if v, ok := in["max_tokens"]; ok {
		out["max_tokens"] = v
	}
	if v, ok := in["temperature"]; ok {
		out["temperature"] = v
	}
	if stops, ok := in["stop_sequences"].([]any); ok && len(stops) > 0 {
		out["stop"] = stops
	}
	if tc := mapAnthropicToolChoiceToOpenAI(in["tool_choice"]); tc != nil {
		out["tool_choice"] = tc
	}
	if rawTools, ok := in["tools"].([]any); ok && len(rawTools) > 0 {
		var tools []map[string]any
		for _, rt := range rawTools {
			t, ok := rt.(map[string]any)
			if !ok {
				continue
			}
			name, _ := t["name"].(string)
			if strings.TrimSpace(name) == "" {
				continue
			}
			schema := t["input_schema"]
			if schema == nil {
				// Skip Anthropic built-in server tools (e.g. web_search_*) without input_schema.
				if tt, _ := t["type"].(string); tt != "" && tt != "custom" {
					continue
				}
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			fn := map[string]any{
				"name":       name,
				"parameters": schema,
			}
			if desc, _ := t["description"].(string); strings.TrimSpace(desc) != "" {
				fn["description"] = desc
			}
			tools = append(tools, map[string]any{
				"type":     "function",
				"function": fn,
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

func writeAnthropicError(w http.ResponseWriter, status int, raw []byte) {
	var parsed map[string]any
	if json.Unmarshal(raw, &parsed) == nil {
		if t, _ := parsed["type"].(string); t == "error" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(raw)
			return
		}
		if errObj, ok := parsed["error"].(map[string]any); ok {
			msg, _ := errObj["message"].(string)
			errType, _ := errObj["type"].(string)
			if errType == "" {
				errType = "api_error"
			}
			if msg == "" {
				msg = truncateErrorSnippet(raw)
			}
			writeJSON(w, status, map[string]any{
				"type": "error",
				"error": map[string]any{
					"type":    errType,
					"message": msg,
				},
			})
			return
		}
	}
	msg := truncateErrorSnippet(raw)
	if msg == "" {
		msg = http.StatusText(status)
	}
	writeJSON(w, status, map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    "api_error",
			"message": msg,
		},
	})
}

func (s *Server) doOpenAIChatForAnthropic(ctx context.Context, w http.ResponseWriter, providerID, baseURL, apiKey string, clientHeaders http.Header, upBody map[string]any, model string, stream bool) (int, error) {
	data, _ := json.Marshal(upBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(baseURL, "openai-completions"), bytes.NewReader(data))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	setUpstreamAuth(req, "openai-completions", baseURL, apiKey, clientHeaders)
	resp, err := s.client.Do(req)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		raw = annotateUpstreamError(providerID, raw)
		writeAnthropicError(w, resp.StatusCode, raw)
		if snip := truncateErrorSnippet(raw); snip != "" {
			return resp.StatusCode, fmt.Errorf("upstream status %d: %s", resp.StatusCode, snip)
		}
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
	msgID := nextGatewayID("msg_gotta")
	writeSSEEvent(w, fl, "message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":      msgID,
			"type":    "message",
			"role":    "assistant",
			"model":   model,
			"content": []any{},
			"usage":   map[string]any{"input_tokens": 0, "output_tokens": 0},
		},
	})
	openIdx := -1
	openKind := "" // "thinking" | "text" | "tool"
	openToolOAI := -1
	nextIdx := 0
	toolIdxMap := map[int]int{}
	stopReason := "end_turn"
	inTokens := 0
	outTokens := 0

	closeOpenBlock := func() {
		if openIdx >= 0 {
			writeSSEEvent(w, fl, "content_block_stop", map[string]any{
				"type":  "content_block_stop",
				"index": openIdx,
			})
			openIdx = -1
			openKind = ""
			openToolOAI = -1
		}
	}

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
		if u, ok := chunk["usage"].(map[string]any); ok {
			if pt := int(numVal(u["prompt_tokens"])); pt > 0 {
				inTokens = pt
			}
			if ct := int(numVal(u["completion_tokens"])); ct > 0 {
				outTokens = ct
			}
		}
		choices, _ := chunk["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		ch, _ := choices[0].(map[string]any)
		if u, ok := ch["usage"].(map[string]any); ok {
			if pt := int(numVal(u["prompt_tokens"])); pt > 0 {
				inTokens = pt
			}
			if ct := int(numVal(u["completion_tokens"])); ct > 0 {
				outTokens = ct
			}
		}
		if fr, _ := ch["finish_reason"].(string); fr != "" {
			stopReason = mapOpenAIFinishToAnthropic(fr)
		}
		delta, _ := ch["delta"].(map[string]any)
		reasoning, _ := delta["reasoning_content"].(string)
		if reasoning == "" {
			reasoning, _ = delta["reasoning"].(string)
		}
		if reasoning != "" {
			if openKind != "thinking" {
				closeOpenBlock()
				openIdx = nextIdx
				openKind = "thinking"
				nextIdx++
				writeSSEEvent(w, fl, "content_block_start", map[string]any{
					"type":          "content_block_start",
					"index":         openIdx,
					"content_block": map[string]any{"type": "thinking", "thinking": ""},
				})
			}
			writeSSEEvent(w, fl, "content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": openIdx,
				"delta": map[string]any{"type": "thinking_delta", "thinking": reasoning},
			})
		}
		if txt, _ := delta["content"].(string); txt != "" {
			if openKind != "text" {
				closeOpenBlock()
				openIdx = nextIdx
				openKind = "text"
				nextIdx++
				writeSSEEvent(w, fl, "content_block_start", map[string]any{
					"type":          "content_block_start",
					"index":         openIdx,
					"content_block": map[string]any{"type": "text", "text": ""},
				})
			}
			writeSSEEvent(w, fl, "content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": openIdx,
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
					closeOpenBlock()
					blkIdx = nextIdx
					nextIdx++
					toolIdxMap[oaiIdx] = blkIdx
					openIdx = blkIdx
					openKind = "tool"
					openToolOAI = oaiIdx
					id, _ := tc["id"].(string)
					if id == "" {
						id = nextGatewayID("toolu_gotta")
					}
					name, _ := fn["name"].(string)
					writeSSEEvent(w, fl, "content_block_start", map[string]any{
						"type":  "content_block_start",
						"index": blkIdx,
						"content_block": map[string]any{
							"type":  "tool_use",
							"id":    id,
							"name":  name,
							"input": map[string]any{},
						},
					})
				} else if openKind != "tool" || openToolOAI != oaiIdx {
					closeOpenBlock()
					openIdx = blkIdx
					openKind = "tool"
					openToolOAI = oaiIdx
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
	closeOpenBlock()
	msgUsage := map[string]any{"output_tokens": outTokens}
	if inTokens > 0 {
		msgUsage["input_tokens"] = inTokens
	}
	writeSSEEvent(w, fl, "message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stopReason},
		"usage": msgUsage,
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
		id = nextGatewayID("msg_gotta")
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

func mapAnthropicFinishToOpenAI(sr string) string {
	switch sr {
	case "tool_use":
		return "tool_calls"
	case "max_tokens":
		return "length"
	default:
		return "stop"
	}
}

func anthropicImageSourceURL(src map[string]any) string {
	switch t, _ := src["type"].(string); t {
	case "base64":
		mt, _ := src["media_type"].(string)
		if mt == "" {
			mt = "image/png"
		}
		data, _ := src["data"].(string)
		if data == "" {
			return ""
		}
		return "data:" + mt + ";base64," + data
	case "url":
		u, _ := src["url"].(string)
		return strings.TrimSpace(u)
	default:
		return ""
	}
}

func openAIImageURLToAnthropicBlock(urlStr string) map[string]any {
	u := strings.TrimSpace(urlStr)
	if u == "" {
		return nil
	}
	if strings.HasPrefix(u, "data:") {
		rest := strings.TrimPrefix(u, "data:")
		meta, data, ok := strings.Cut(rest, ",")
		if !ok || data == "" {
			return nil
		}
		mediaType := "image/png"
		if before, _, hasSemi := strings.Cut(meta, ";"); hasSemi && before != "" {
			mediaType = before
		} else if meta != "" {
			mediaType = meta
		}
		return map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mediaType,
				"data":       data,
			},
		}
	}
	return map[string]any{
		"type": "image",
		"source": map[string]any{
			"type": "url",
			"url":  u,
		},
	}
}

func mapAnthropicToolChoiceToOpenAI(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	switch t, _ := m["type"].(string); t {
	case "auto":
		return "auto"
	case "any":
		return "required"
	case "none":
		return "none"
	case "tool":
		if name, _ := m["name"].(string); name != "" {
			return map[string]any{
				"type":     "function",
				"function": map[string]any{"name": name},
			}
		}
	}
	return nil
}

func mapOpenAIToolChoiceToAnthropic(v any) any {
	switch x := v.(type) {
	case string:
		switch x {
		case "auto":
			return map[string]any{"type": "auto"}
		case "required":
			return map[string]any{"type": "any"}
		case "none":
			return map[string]any{"type": "none"}
		}
	case map[string]any:
		if fn, ok := x["function"].(map[string]any); ok {
			if name, _ := fn["name"].(string); name != "" {
				return map[string]any{"type": "tool", "name": name}
			}
		}
		if name, _ := x["name"].(string); name != "" {
			return map[string]any{"type": "tool", "name": name}
		}
	}
	return nil
}

func appendAnthropicMsg(msgs []map[string]any, role string, blocks []map[string]any) []map[string]any {
	if len(blocks) == 0 {
		return msgs
	}
	// Anthropic Messages requires alternating user/assistant turns; coalesce consecutive user blocks (e.g. multiple tool_results).
	if role == "user" && len(msgs) > 0 && msgs[len(msgs)-1]["role"] == "user" {
		if prev, ok := msgs[len(msgs)-1]["content"].([]map[string]any); ok {
			msgs[len(msgs)-1]["content"] = append(prev, blocks...)
			return msgs
		}
	}
	return append(msgs, map[string]any{"role": role, "content": blocks})
}

func parseJSONObjectOrEmpty(raw string) map[string]any {
	s := strings.TrimSpace(raw)
	if s == "" {
		return map[string]any{}
	}
	var obj map[string]any
	if json.Unmarshal([]byte(s), &obj) == nil && obj != nil {
		return obj
	}
	return map[string]any{}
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
			switch role {
			case "system", "developer":
				if cs := extractAnthropicText(m["content"]); cs != "" {
					sysParts = append(sysParts, cs)
				}
			case "tool":
				id, _ := m["tool_call_id"].(string)
				msgs = appendAnthropicMsg(msgs, "user", []map[string]any{{
					"type":        "tool_result",
					"tool_use_id": id,
					"content":     extractAnthropicText(m["content"]),
				}})
			case "assistant":
				var blocks []map[string]any
				if cs, ok := m["content"].(string); ok && cs != "" {
					blocks = append(blocks, map[string]any{"type": "text", "text": cs})
				} else if parts, ok := m["content"].([]any); ok {
					for _, pr := range parts {
						if pm, ok := pr.(map[string]any); ok {
							if t, _ := pm["text"].(string); t != "" {
								blocks = append(blocks, map[string]any{"type": "text", "text": t})
							}
						}
					}
				}
				if tcs, ok := m["tool_calls"].([]any); ok {
					for _, tcRaw := range tcs {
						tc, ok := tcRaw.(map[string]any)
						if !ok {
							continue
						}
						fn, _ := tc["function"].(map[string]any)
						id, _ := tc["id"].(string)
						name, _ := fn["name"].(string)
						argsStr, _ := fn["arguments"].(string)
						blocks = append(blocks, map[string]any{
							"type":  "tool_use",
							"id":    id,
							"name":  name,
							"input": parseJSONObjectOrEmpty(argsStr),
						})
					}
				}
				msgs = appendAnthropicMsg(msgs, "assistant", blocks)
			default:
				var blocks []map[string]any
				switch c := m["content"].(type) {
				case string:
					if c != "" {
						blocks = append(blocks, map[string]any{"type": "text", "text": c})
					}
				case []any:
					for _, pr := range c {
						pm, ok := pr.(map[string]any)
						if !ok {
							continue
						}
						switch pt, _ := pm["type"].(string); pt {
						case "text":
							if t, _ := pm["text"].(string); t != "" {
								blocks = append(blocks, map[string]any{"type": "text", "text": t})
							}
						case "image_url":
							u := ""
							if iu, ok := pm["image_url"].(map[string]any); ok {
								u, _ = iu["url"].(string)
							} else if us, ok := pm["image_url"].(string); ok {
								u = us
							}
							if blk := openAIImageURLToAnthropicBlock(u); blk != nil {
								blocks = append(blocks, blk)
							}
						}
					}
				}
				msgs = appendAnthropicMsg(msgs, "user", blocks)
			}
		}
	}
	maxTokens := int(numVal(in["max_tokens"]))
	if maxTokens <= 0 {
		maxTokens = int(numVal(in["max_completion_tokens"]))
	}
	if maxTokens <= 0 {
		maxTokens = 4096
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
	switch stop := in["stop"].(type) {
	case string:
		if stop != "" {
			out["stop_sequences"] = []string{stop}
		}
	case []any:
		if len(stop) > 0 {
			out["stop_sequences"] = stop
		}
	}
	if rawTools, ok := in["tools"].([]any); ok && len(rawTools) > 0 {
		var tools []map[string]any
		for _, rt := range rawTools {
			t, ok := rt.(map[string]any)
			if !ok {
				continue
			}
			fn, _ := t["function"].(map[string]any)
			if fn == nil {
				continue
			}
			name, _ := fn["name"].(string)
			if strings.TrimSpace(name) == "" {
				continue
			}
			schema := fn["parameters"]
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			at := map[string]any{
				"name":         name,
				"input_schema": schema,
			}
			if desc, _ := fn["description"].(string); strings.TrimSpace(desc) != "" {
				at["description"] = desc
			}
			tools = append(tools, at)
		}
		if len(tools) > 0 {
			out["tools"] = tools
		}
	}
	if tc := mapOpenAIToolChoiceToAnthropic(in["tool_choice"]); tc != nil {
		out["tool_choice"] = tc
	}
	return out
}

func (s *Server) doAnthropicForOpenAIChat(ctx context.Context, w http.ResponseWriter, providerID, baseURL, apiKey string, clientHeaders http.Header, upBody map[string]any, model string, stream bool) (int, error) {
	data, _ := json.Marshal(upBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(baseURL, "anthropic-messages"), bytes.NewReader(data))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	setUpstreamAuth(req, "anthropic-messages", baseURL, apiKey, clientHeaders)
	resp, err := s.client.Do(req)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		raw = annotateUpstreamError(providerID, raw)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(raw)
		if snip := truncateErrorSnippet(raw); snip != "" {
			return resp.StatusCode, fmt.Errorf("upstream status %d: %s", resp.StatusCode, snip)
		}
		return resp.StatusCode, fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	if !stream {
		var ant map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&ant); err != nil {
			writeJSONError(w, http.StatusBadGateway, "invalid upstream json")
			return http.StatusBadGateway, err
		}
		var textParts []string
		var thinkingParts []string
		var toolCalls []map[string]any
		if blks, ok := ant["content"].([]any); ok {
			for _, br := range blks {
				bm, ok := br.(map[string]any)
				if !ok {
					continue
				}
				switch bt, _ := bm["type"].(string); bt {
				case "text":
					if t, _ := bm["text"].(string); t != "" {
						textParts = append(textParts, t)
					}
				case "thinking":
					if th, _ := bm["thinking"].(string); th != "" {
						thinkingParts = append(thinkingParts, th)
					}
				case "tool_use":
					id, _ := bm["id"].(string)
					name, _ := bm["name"].(string)
					argsStr := "{}"
					if bm["input"] != nil {
						if b, err := json.Marshal(bm["input"]); err == nil && len(b) > 0 && string(b) != "null" {
							argsStr = string(b)
						}
					}
					toolCalls = append(toolCalls, map[string]any{
						"id":   id,
						"type": "function",
						"function": map[string]any{
							"name":      name,
							"arguments": argsStr,
						},
					})
				}
			}
		}
		msg := map[string]any{
			"role":    "assistant",
			"content": strings.Join(textParts, "\n"),
		}
		if len(thinkingParts) > 0 {
			msg["reasoning_content"] = strings.Join(thinkingParts, "\n")
		}
		if len(toolCalls) > 0 {
			msg["tool_calls"] = toolCalls
		}
		finish := "stop"
		if sr, _ := ant["stop_reason"].(string); sr != "" {
			finish = mapAnthropicFinishToOpenAI(sr)
		} else if len(toolCalls) > 0 {
			finish = "tool_calls"
		}
		inTok, outTok := 0, 0
		if u, ok := ant["usage"].(map[string]any); ok {
			inTok = int(numVal(u["input_tokens"]))
			outTok = int(numVal(u["output_tokens"]))
		}
		id, _ := ant["id"].(string)
		if id == "" {
			id = nextGatewayID("chatcmpl_gotta")
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":     id,
			"object": "chat.completion",
			"model":  model,
			"choices": []map[string]any{{
				"index":         0,
				"message":       msg,
				"finish_reason": finish,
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
	cmplID := nextGatewayID("chatcmpl_gotta")
	inTok, outTok := 0, 0
	finishReason := "stop"
	nextToolIdx := 0
	blkToToolIdx := map[int]int{}
	sawTool := false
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
		switch evType, _ := ev["type"].(string); evType {
		case "message_start":
			if msg, ok := ev["message"].(map[string]any); ok {
				if u, ok := msg["usage"].(map[string]any); ok {
					if pt := int(numVal(u["input_tokens"])); pt > 0 {
						inTok = pt
					}
				}
			}
		case "content_block_start":
			cb, ok := ev["content_block"].(map[string]any)
			if !ok {
				continue
			}
			if bt, _ := cb["type"].(string); bt == "tool_use" {
				sawTool = true
				blkIdx := int(numVal(ev["index"]))
				toolIdx := nextToolIdx
				nextToolIdx++
				blkToToolIdx[blkIdx] = toolIdx
				id, _ := cb["id"].(string)
				name, _ := cb["name"].(string)
				writeSSEData(w, fl, map[string]any{
					"id":     cmplID,
					"object": "chat.completion.chunk",
					"model":  model,
					"choices": []map[string]any{{
						"index": 0,
						"delta": map[string]any{
							"tool_calls": []map[string]any{{
								"index": toolIdx,
								"id":    id,
								"type":  "function",
								"function": map[string]any{
									"name":      name,
									"arguments": "",
								},
							}},
						},
					}},
				})
			}
		case "content_block_delta":
			delta, ok := ev["delta"].(map[string]any)
			if !ok {
				continue
			}
			switch dt, _ := delta["type"].(string); dt {
			case "text_delta":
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
			case "thinking_delta":
				if th, _ := delta["thinking"].(string); th != "" {
					writeSSEData(w, fl, map[string]any{
						"id":     "chatcmpl_gotta",
						"object": "chat.completion.chunk",
						"model":  model,
						"choices": []map[string]any{{
							"index": 0,
							"delta": map[string]any{"reasoning_content": th},
						}},
					})
				}
			case "input_json_delta":
				if part, _ := delta["partial_json"].(string); part != "" {
					blkIdx := int(numVal(ev["index"]))
					toolIdx, ok := blkToToolIdx[blkIdx]
					if !ok {
						toolIdx = nextToolIdx
						nextToolIdx++
						blkToToolIdx[blkIdx] = toolIdx
					}
					writeSSEData(w, fl, map[string]any{
						"id":     "chatcmpl_gotta",
						"object": "chat.completion.chunk",
						"model":  model,
						"choices": []map[string]any{{
							"index": 0,
							"delta": map[string]any{
								"tool_calls": []map[string]any{{
									"index":    toolIdx,
									"function": map[string]any{"arguments": part},
								}},
							},
						}},
					})
				}
			}
		case "message_delta":
			if d, ok := ev["delta"].(map[string]any); ok {
				if sr, _ := d["stop_reason"].(string); sr != "" {
					finishReason = mapAnthropicFinishToOpenAI(sr)
				}
			}
			if u, ok := ev["usage"].(map[string]any); ok {
				if ct := int(numVal(u["output_tokens"])); ct > 0 {
					outTok = ct
				}
				if pt := int(numVal(u["input_tokens"])); pt > 0 {
					inTok = pt
				}
			}
		}
	}
	if sawTool && finishReason == "stop" {
		finishReason = "tool_calls"
	}
	writeSSEData(w, fl, map[string]any{
		"id":     cmplID,
		"object": "chat.completion.chunk",
		"model":  model,
		"choices": []map[string]any{{
			"index":         0,
			"delta":         map[string]any{},
			"finish_reason": finishReason,
		}},
		"usage": map[string]any{
			"prompt_tokens":     inTok,
			"completion_tokens": outTok,
			"total_tokens":      inTok + outTok,
		},
	})
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if fl != nil {
		fl.Flush()
	}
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
