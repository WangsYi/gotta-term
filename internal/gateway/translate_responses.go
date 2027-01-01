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

func marshalJSONStringOrEmpty(v any) string {
	if v == nil {
		return "{}"
	}
	if s, ok := v.(string); ok {
		if strings.TrimSpace(s) == "" {
			return "{}"
		}
		return s
	}
	b, err := json.Marshal(v)
	if err != nil || len(b) == 0 || string(b) == "null" {
		return "{}"
	}
	return string(b)
}

func extractResponsesToolChoice(v any) any {
	switch x := v.(type) {
	case string:
		return x
	case map[string]any:
		switch t, _ := x["type"].(string); t {
		case "auto", "required", "none":
			return t
		case "any":
			return "required"
		case "tool":
			if name, _ := x["name"].(string); name != "" {
				return map[string]any{"type": "function", "name": name}
			}
		case "function":
			if name, _ := x["name"].(string); name != "" {
				return map[string]any{"type": "function", "name": name}
			}
			if fn, ok := x["function"].(map[string]any); ok {
				if name, _ := fn["name"].(string); name != "" {
					return map[string]any{"type": "function", "name": name}
				}
			}
		}
	}
	return nil
}

func extractResponsesUsage(u map[string]any) (int, int) {
	if u == nil {
		return 0, 0
	}
	inTok := int(numVal(u["input_tokens"]))
	if inTok == 0 {
		inTok = int(numVal(u["prompt_tokens"]))
	}
	outTok := int(numVal(u["output_tokens"]))
	if outTok == 0 {
		outTok = int(numVal(u["completion_tokens"]))
	}
	return inTok, outTok
}

func extractResponsesItemText(content any) string {
	switch x := content.(type) {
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

func parseResponsesOutput(oai map[string]any) (textParts, thinkingParts []string, toolCalls []map[string]any, stopReason string, inTok, outTok int) {
	if outputs, ok := oai["output"].([]any); ok {
		for _, raw := range outputs {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			switch itype, _ := item["type"].(string); itype {
			case "message":
				if cs, ok := item["content"].([]any); ok {
					for _, cr := range cs {
						cm, ok := cr.(map[string]any)
						if !ok {
							continue
						}
						if ct, _ := cm["type"].(string); ct == "output_text" || ct == "text" {
							if t, _ := cm["text"].(string); t != "" {
								textParts = append(textParts, t)
							}
						}
					}
				}
			case "reasoning":
				if sum, ok := item["summary"].([]any); ok {
					for _, sr := range sum {
						if sm, ok := sr.(map[string]any); ok {
							if t, _ := sm["text"].(string); t != "" {
								thinkingParts = append(thinkingParts, t)
							}
						}
					}
				}
			case "function_call":
				callID, _ := item["call_id"].(string)
				if callID == "" {
					callID, _ = item["id"].(string)
				}
				name, _ := item["name"].(string)
				args := marshalJSONStringOrEmpty(item["arguments"])
				toolCalls = append(toolCalls, map[string]any{
					"id":        callID,
					"name":      name,
					"arguments": args,
				})
			}
		}
	}
	if len(textParts) == 0 {
		if ot, _ := oai["output_text"].(string); ot != "" {
			textParts = append(textParts, ot)
		}
	}
	stopReason = "end_turn"
	if len(toolCalls) > 0 {
		stopReason = "tool_use"
	} else if inc, ok := oai["incomplete_details"].(map[string]any); ok {
		if r, _ := inc["reason"].(string); r == "max_output_tokens" {
			stopReason = "max_tokens"
		}
	}
	if u, ok := oai["usage"].(map[string]any); ok {
		inTok, outTok = extractResponsesUsage(u)
	}
	return
}

// ---------------------------------------------------------------------------
// Anthropic Messages -> OpenAI Responses
// ---------------------------------------------------------------------------

func anthropicToOpenAIResponses(in map[string]any, model string, stream bool) map[string]any {
	var input []any
	if rawMsgs, ok := in["messages"].([]any); ok {
		for _, item := range rawMsgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := m["role"].(string)
			switch content := m["content"].(type) {
			case string:
				partType := "input_text"
				if role == "assistant" {
					partType = "output_text"
				}
				input = append(input, map[string]any{
					"role":    role,
					"content": []map[string]any{{"type": partType, "text": content}},
				})
			case []any:
				var parts []map[string]any
				flushParts := func() {
					if len(parts) > 0 {
						input = append(input, map[string]any{
							"role":    role,
							"content": parts,
						})
						parts = nil
					}
				}
				for _, blkRaw := range content {
					blk, ok := blkRaw.(map[string]any)
					if !ok {
						continue
					}
					switch bt, _ := blk["type"].(string); bt {
					case "text":
						if t, _ := blk["text"].(string); t != "" {
							pt := "input_text"
							if role == "assistant" {
								pt = "output_text"
							}
							parts = append(parts, map[string]any{"type": pt, "text": t})
						}
					case "image":
						if src, ok := blk["source"].(map[string]any); ok {
							if u := anthropicImageSourceURL(src); u != "" {
								parts = append(parts, map[string]any{"type": "input_image", "image_url": u})
							}
						}
					case "tool_use":
						flushParts()
						id, _ := blk["id"].(string)
						name, _ := blk["name"].(string)
						input = append(input, map[string]any{
							"type":      "function_call",
							"call_id":   id,
							"name":      name,
							"arguments": marshalJSONStringOrEmpty(blk["input"]),
						})
					case "tool_result":
						flushParts()
						id, _ := blk["tool_use_id"].(string)
						input = append(input, map[string]any{
							"type":    "function_call_output",
							"call_id": id,
							"output":  extractAnthropicText(blk["content"]),
						})
					}
				}
				flushParts()
			}
		}
	}
	out := map[string]any{
		"model":  model,
		"input":  input,
		"stream": stream,
	}
	if sys := extractAnthropicText(in["system"]); sys != "" {
		out["instructions"] = sys
	}
	if v, ok := in["max_tokens"]; ok {
		out["max_output_tokens"] = v
	}
	if v, ok := in["temperature"]; ok {
		out["temperature"] = v
	}
	if tc := extractResponsesToolChoice(in["tool_choice"]); tc != nil {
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
				if tt, _ := t["type"].(string); tt != "" && tt != "custom" {
					continue
				}
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			ft := map[string]any{
				"type":       "function",
				"name":       name,
				"parameters": schema,
			}
			if desc, _ := t["description"].(string); strings.TrimSpace(desc) != "" {
				ft["description"] = desc
			}
			tools = append(tools, ft)
		}
		if len(tools) > 0 {
			out["tools"] = tools
		}
	}
	return out
}

func (s *Server) doOpenAIResponsesForAnthropic(ctx context.Context, w http.ResponseWriter, providerID, baseURL, apiKey string, clientHeaders http.Header, upBody map[string]any, model string, stream bool) (int, error) {
	data, _ := json.Marshal(upBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(baseURL, "openai-responses"), bytes.NewReader(data))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	setUpstreamAuth(req, "openai-responses", baseURL, apiKey, clientHeaders)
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
		textParts, thinkingParts, toolCalls, stopReason, inTok, outTok := parseResponsesOutput(oai)
		var blocks []map[string]any
		for _, th := range thinkingParts {
			blocks = append(blocks, map[string]any{"type": "thinking", "thinking": th})
		}
		for _, txt := range textParts {
			blocks = append(blocks, map[string]any{"type": "text", "text": txt})
		}
		for _, tc := range toolCalls {
			argsStr, _ := tc["arguments"].(string)
			blocks = append(blocks, map[string]any{
				"type":  "tool_use",
				"id":    tc["id"],
				"name":  tc["name"],
				"input": parseJSONObjectOrEmpty(argsStr),
			})
		}
		id, _ := oai["id"].(string)
		if id == "" {
			id = nextGatewayID("msg_gotta")
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":          id,
			"type":        "message",
			"role":        "assistant",
			"model":       model,
			"content":     blocks,
			"stop_reason": stopReason,
			"usage":       map[string]any{"input_tokens": inTok, "output_tokens": outTok},
		})
		return http.StatusOK, nil
	}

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
	openKind := ""
	openToolID := ""
	nextIdx := 0
	toolIdxByKey := map[string]int{}
	sawTool := false
	stopReason := "end_turn"
	inTok, outTok := 0, 0
	closeOpen := func() {
		if openIdx >= 0 {
			writeSSEEvent(w, fl, "content_block_stop", map[string]any{"type": "content_block_stop", "index": openIdx})
			openIdx = -1
			openKind = ""
			openToolID = ""
		}
	}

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
		var ev map[string]any
		if json.Unmarshal([]byte(cs), &ev) != nil {
			continue
		}
		switch et, _ := ev["type"].(string); et {
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if th, _ := ev["delta"].(string); th != "" {
				if openKind != "thinking" {
					closeOpen()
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
					"delta": map[string]any{"type": "thinking_delta", "thinking": th},
				})
			}
		case "response.output_text.delta":
			if txt, _ := ev["delta"].(string); txt != "" {
				if openKind != "text" {
					closeOpen()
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
		case "response.output_item.added":
			item, ok := ev["item"].(map[string]any)
			if !ok {
				continue
			}
			if it, _ := item["type"].(string); it == "function_call" {
				sawTool = true
				closeOpen()
				blkIdx := nextIdx
				nextIdx++
				callID, _ := item["call_id"].(string)
				itemID, _ := item["id"].(string)
				if callID == "" {
					callID = itemID
				}
				if callID == "" {
					callID = fmt.Sprintf("toolu_gotta_%d", blkIdx)
				}
				if itemID != "" {
					toolIdxByKey[itemID] = blkIdx
				}
				toolIdxByKey[callID] = blkIdx
				openIdx = blkIdx
				openKind = "tool"
				openToolID = callID
				name, _ := item["name"].(string)
				writeSSEEvent(w, fl, "content_block_start", map[string]any{
					"type":  "content_block_start",
					"index": blkIdx,
					"content_block": map[string]any{
						"type":  "tool_use",
						"id":    callID,
						"name":  name,
						"input": map[string]any{},
					},
				})
			}
		case "response.function_call_arguments.delta":
			if part, _ := ev["delta"].(string); part != "" {
				key, _ := ev["item_id"].(string)
				if key == "" {
					key, _ = ev["call_id"].(string)
				}
				blkIdx, ok := toolIdxByKey[key]
				if !ok {
					if openKind == "tool" {
						blkIdx = openIdx
					} else {
						continue
					}
				} else if openKind != "tool" || openToolID != key {
					openIdx = blkIdx
					openKind = "tool"
					openToolID = key
				}
				writeSSEEvent(w, fl, "content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": blkIdx,
					"delta": map[string]any{"type": "input_json_delta", "partial_json": part},
				})
			}
		case "response.completed":
			if rObj, ok := ev["response"].(map[string]any); ok {
				if u, ok := rObj["usage"].(map[string]any); ok {
					pt, ct := extractResponsesUsage(u)
					if pt > 0 {
						inTok = pt
					}
					if ct > 0 {
						outTok = ct
					}
				}
				if inc, ok := rObj["incomplete_details"].(map[string]any); ok {
					if r, _ := inc["reason"].(string); r == "max_output_tokens" {
						stopReason = "max_tokens"
					}
				}
			}
		}
	}
	closeOpen()
	if sawTool && stopReason == "end_turn" {
		stopReason = "tool_use"
	}
	usage := map[string]any{"output_tokens": outTok}
	if inTok > 0 {
		usage["input_tokens"] = inTok
	}
	writeSSEEvent(w, fl, "message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stopReason},
		"usage": usage,
	})
	writeSSEEvent(w, fl, "message_stop", map[string]any{"type": "message_stop"})
	return http.StatusOK, sc.Err()
}

// ---------------------------------------------------------------------------
// OpenAI Chat Completions -> OpenAI Responses
// ---------------------------------------------------------------------------

func openAIChatToResponses(in map[string]any, model string, stream bool) map[string]any {
	var sysParts []string
	var input []any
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
				input = append(input, map[string]any{
					"type":    "function_call_output",
					"call_id": id,
					"output":  extractAnthropicText(m["content"]),
				})
			case "assistant":
				if cs := extractAnthropicText(m["content"]); cs != "" {
					input = append(input, map[string]any{
						"role":    "assistant",
						"content": []map[string]any{{"type": "output_text", "text": cs}},
					})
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
						input = append(input, map[string]any{
							"type":      "function_call",
							"call_id":   id,
							"name":      name,
							"arguments": marshalJSONStringOrEmpty(fn["arguments"]),
						})
					}
				}
			default:
				var parts []map[string]any
				switch c := m["content"].(type) {
				case string:
					if c != "" {
						parts = append(parts, map[string]any{"type": "input_text", "text": c})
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
								parts = append(parts, map[string]any{"type": "input_text", "text": t})
							}
						case "image_url":
							u := ""
							if iu, ok := pm["image_url"].(map[string]any); ok {
								u, _ = iu["url"].(string)
							} else if us, ok := pm["image_url"].(string); ok {
								u = us
							}
							if strings.TrimSpace(u) != "" {
								parts = append(parts, map[string]any{"type": "input_image", "image_url": u})
							}
						}
					}
				}
				if len(parts) > 0 {
					input = append(input, map[string]any{"role": "user", "content": parts})
				}
			}
		}
	}
	out := map[string]any{
		"model":  model,
		"input":  input,
		"stream": stream,
	}
	if len(sysParts) > 0 {
		out["instructions"] = strings.Join(sysParts, "\n")
	}
	maxTok := int(numVal(in["max_tokens"]))
	if maxTok <= 0 {
		maxTok = int(numVal(in["max_completion_tokens"]))
	}
	if maxTok > 0 {
		out["max_output_tokens"] = maxTok
	}
	if v, ok := in["temperature"]; ok {
		out["temperature"] = v
	}
	if tc := extractResponsesToolChoice(in["tool_choice"]); tc != nil {
		out["tool_choice"] = tc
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
			ft := map[string]any{
				"type":       "function",
				"name":       name,
				"parameters": schema,
			}
			if desc, _ := fn["description"].(string); strings.TrimSpace(desc) != "" {
				ft["description"] = desc
			}
			tools = append(tools, ft)
		}
		if len(tools) > 0 {
			out["tools"] = tools
		}
	}
	return out
}

func (s *Server) doOpenAIResponsesForChat(ctx context.Context, w http.ResponseWriter, providerID, baseURL, apiKey string, clientHeaders http.Header, upBody map[string]any, model string, stream bool) (int, error) {
	data, _ := json.Marshal(upBody)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, joinUpstreamURL(baseURL, "openai-responses"), bytes.NewReader(data))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	setUpstreamAuth(req, "openai-responses", baseURL, apiKey, clientHeaders)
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
		var oai map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&oai); err != nil {
			writeJSONError(w, http.StatusBadGateway, "invalid upstream json")
			return http.StatusBadGateway, err
		}
		textParts, thinkingParts, toolCalls, stopReason, inTok, outTok := parseResponsesOutput(oai)
		msg := map[string]any{
			"role":    "assistant",
			"content": strings.Join(textParts, "\n"),
		}
		if len(thinkingParts) > 0 {
			msg["reasoning_content"] = strings.Join(thinkingParts, "\n")
		}
		if len(toolCalls) > 0 {
			var oaiTCs []map[string]any
			for _, tc := range toolCalls {
				oaiTCs = append(oaiTCs, map[string]any{
					"id":   tc["id"],
					"type": "function",
					"function": map[string]any{
						"name":      tc["name"],
						"arguments": tc["arguments"],
					},
				})
			}
			msg["tool_calls"] = oaiTCs
		}
		id, _ := oai["id"].(string)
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
				"finish_reason": mapAnthropicFinishToOpenAI(stopReason),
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
	finish := "stop"
	sawTool := false
	nextToolIdx := 0
	toolIdxByKey := map[string]int{}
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
		var ev map[string]any
		if json.Unmarshal([]byte(cs), &ev) != nil {
			continue
		}
		switch et, _ := ev["type"].(string); et {
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if th, _ := ev["delta"].(string); th != "" {
				writeSSEData(w, fl, map[string]any{
					"id":      cmplID,
					"object":  "chat.completion.chunk",
					"model":   model,
					"choices": []map[string]any{{"index": 0, "delta": map[string]any{"reasoning_content": th}}},
				})
			}
		case "response.output_text.delta":
			if txt, _ := ev["delta"].(string); txt != "" {
				writeSSEData(w, fl, map[string]any{
					"id":      cmplID,
					"object":  "chat.completion.chunk",
					"model":   model,
					"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": txt}}},
				})
			}
		case "response.output_item.added":
			item, ok := ev["item"].(map[string]any)
			if !ok {
				continue
			}
			if it, _ := item["type"].(string); it == "function_call" {
				sawTool = true
				toolIdx := nextToolIdx
				nextToolIdx++
				callID, _ := item["call_id"].(string)
				itemID, _ := item["id"].(string)
				if callID == "" {
					callID = itemID
				}
				if itemID != "" {
					toolIdxByKey[itemID] = toolIdx
				}
				if callID != "" {
					toolIdxByKey[callID] = toolIdx
				}
				name, _ := item["name"].(string)
				writeSSEData(w, fl, map[string]any{
					"id":     cmplID,
					"object": "chat.completion.chunk",
					"model":  model,
					"choices": []map[string]any{{
						"index": 0,
						"delta": map[string]any{
							"tool_calls": []map[string]any{{
								"index":    toolIdx,
								"id":       callID,
								"type":     "function",
								"function": map[string]any{"name": name, "arguments": ""},
							}},
						},
					}},
				})
			}
		case "response.function_call_arguments.delta":
			if part, _ := ev["delta"].(string); part != "" {
				key, _ := ev["item_id"].(string)
				if key == "" {
					key, _ = ev["call_id"].(string)
				}
				toolIdx, ok := toolIdxByKey[key]
				if !ok {
					toolIdx = nextToolIdx
					nextToolIdx++
					if key != "" {
						toolIdxByKey[key] = toolIdx
					}
				}
				writeSSEData(w, fl, map[string]any{
					"id":     cmplID,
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
		case "response.completed":
			if rObj, ok := ev["response"].(map[string]any); ok {
				if u, ok := rObj["usage"].(map[string]any); ok {
					pt, ct := extractResponsesUsage(u)
					if pt > 0 {
						inTok = pt
					}
					if ct > 0 {
						outTok = ct
					}
				}
			}
		}
	}
	if sawTool {
		finish = "tool_calls"
	}
	writeSSEData(w, fl, map[string]any{
		"id":      cmplID,
		"object":  "chat.completion.chunk",
		"model":   model,
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": finish}},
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
			switch it, _ := m["type"].(string); it {
			case "function_call":
				callID, _ := m["call_id"].(string)
				if callID == "" {
					callID, _ = m["id"].(string)
				}
				name, _ := m["name"].(string)
				msgs = append(msgs, map[string]any{
					"role": "assistant",
					"tool_calls": []map[string]any{{
						"id":   callID,
						"type": "function",
						"function": map[string]any{
							"name":      name,
							"arguments": marshalJSONStringOrEmpty(m["arguments"]),
						},
					}},
				})
			case "function_call_output":
				callID, _ := m["call_id"].(string)
				msgs = append(msgs, map[string]any{
					"role":         "tool",
					"tool_call_id": callID,
					"content":      extractResponsesItemText(m["output"]),
				})
			default:
				role, _ := m["role"].(string)
				if role == "" {
					role = "user"
				}
				msgs = append(msgs, map[string]any{"role": role, "content": extractResponsesItemText(m["content"])})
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
	if v, ok := in["max_output_tokens"]; ok {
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
			name, _ := t["name"].(string)
			schema := t["parameters"]
			desc, _ := t["description"].(string)
			if fn, ok := t["function"].(map[string]any); ok {
				if name == "" {
					name, _ = fn["name"].(string)
				}
				if schema == nil {
					schema = fn["parameters"]
				}
				if desc == "" {
					desc, _ = fn["description"].(string)
				}
			}
			if strings.TrimSpace(name) == "" {
				continue
			}
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			fnObj := map[string]any{"name": name, "parameters": schema}
			if strings.TrimSpace(desc) != "" {
				fnObj["description"] = desc
			}
			tools = append(tools, map[string]any{"type": "function", "function": fnObj})
		}
		if len(tools) > 0 {
			out["tools"] = tools
		}
	}
	return out
}

func (s *Server) doOpenAIChatForResponses(ctx context.Context, w http.ResponseWriter, providerID, baseURL, apiKey string, clientHeaders http.Header, upBody map[string]any, model string, stream bool) (int, error) {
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
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(raw)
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
		text := ""
		var output []map[string]any
		if choices, ok := oai["choices"].([]any); ok && len(choices) > 0 {
			if ch, ok := choices[0].(map[string]any); ok {
				if msg, ok := ch["message"].(map[string]any); ok {
					text, _ = msg["content"].(string)
					if text != "" {
						output = append(output, map[string]any{
							"type":    "message",
							"role":    "assistant",
							"content": []map[string]any{{"type": "output_text", "text": text}},
						})
					}
					if tcs, ok := msg["tool_calls"].([]any); ok {
						for _, tcRaw := range tcs {
							tc, ok := tcRaw.(map[string]any)
							if !ok {
								continue
							}
							fn, _ := tc["function"].(map[string]any)
							id, _ := tc["id"].(string)
							name, _ := fn["name"].(string)
							output = append(output, map[string]any{
								"type":      "function_call",
								"call_id":   id,
								"name":      name,
								"arguments": marshalJSONStringOrEmpty(fn["arguments"]),
							})
						}
					}
				}
			}
		}
		if len(output) == 0 {
			output = []map[string]any{{
				"type":    "message",
				"role":    "assistant",
				"content": []map[string]any{{"type": "output_text", "text": text}},
			}}
		}
		inTok, outTok := 0, 0
		if u, ok := oai["usage"].(map[string]any); ok {
			inTok, outTok = extractResponsesUsage(u)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":          nextGatewayID("resp_gotta"),
			"object":      "response",
			"model":       model,
			"output":      output,
			"output_text": text,
			"usage": map[string]any{
				"input_tokens":  inTok,
				"output_tokens": outTok,
				"total_tokens":  inTok + outTok,
			},
		})
		return http.StatusOK, nil
	}

	fl := startSSE(w)
	respID := nextGatewayID("resp_gotta")
	writeSSEEvent(w, fl, "response.created", map[string]any{
		"type":     "response.created",
		"response": map[string]any{"id": respID, "object": "response", "model": model},
	})
	var full strings.Builder
	type streamTool struct {
		id   string
		name string
		args strings.Builder
	}
	var toolOrder []int
	tools := map[int]*streamTool{}
	inTok, outTok := 0, 0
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
		if u, ok := chunk["usage"].(map[string]any); ok {
			pt, ct := extractResponsesUsage(u)
			if pt > 0 {
				inTok = pt
			}
			if ct > 0 {
				outTok = ct
			}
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
		if tcs, ok := delta["tool_calls"].([]any); ok {
			for _, tcRaw := range tcs {
				tc, ok := tcRaw.(map[string]any)
				if !ok {
					continue
				}
				idx := int(numVal(tc["index"]))
				fn, _ := tc["function"].(map[string]any)
				st, exists := tools[idx]
				if !exists {
					id, _ := tc["id"].(string)
					if id == "" {
						id = fmt.Sprintf("call_gotta_%d", idx)
					}
					name, _ := fn["name"].(string)
					st = &streamTool{id: id, name: name}
					tools[idx] = st
					toolOrder = append(toolOrder, idx)
					writeSSEEvent(w, fl, "response.output_item.added", map[string]any{
						"type":         "response.output_item.added",
						"output_index": idx,
						"item": map[string]any{
							"id":        id,
							"call_id":   id,
							"type":      "function_call",
							"name":      name,
							"arguments": "",
						},
					})
				}
				if part, _ := fn["arguments"].(string); part != "" {
					st.args.WriteString(part)
					writeSSEEvent(w, fl, "response.function_call_arguments.delta", map[string]any{
						"type":    "response.function_call_arguments.delta",
						"item_id": st.id,
						"call_id": st.id,
						"delta":   part,
					})
				}
			}
		}
	}
	var output []map[string]any
	if full.Len() > 0 {
		output = append(output, map[string]any{
			"type":    "message",
			"role":    "assistant",
			"content": []map[string]any{{"type": "output_text", "text": full.String()}},
		})
	}
	for _, idx := range toolOrder {
		st := tools[idx]
		item := map[string]any{
			"id":        st.id,
			"call_id":   st.id,
			"type":      "function_call",
			"name":      st.name,
			"arguments": st.args.String(),
		}
		writeSSEEvent(w, fl, "response.output_item.done", map[string]any{
			"type":         "response.output_item.done",
			"output_index": idx,
			"item":         item,
		})
		output = append(output, item)
	}
	if len(output) == 0 {
		output = []map[string]any{{
			"type":    "message",
			"role":    "assistant",
			"content": []map[string]any{{"type": "output_text", "text": ""}},
		}}
	}
	writeSSEEvent(w, fl, "response.completed", map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":     respID,
			"object": "response",
			"model":  model,
			"output": output,
			"usage": map[string]any{
				"input_tokens":  inTok,
				"output_tokens": outTok,
				"total_tokens":  inTok + outTok,
			},
		},
	})
	return http.StatusOK, sc.Err()
}

// ---------------------------------------------------------------------------
// OpenAI Responses -> Anthropic Messages
// ---------------------------------------------------------------------------

func openAIResponsesToAnthropic(in map[string]any, model string, stream bool) map[string]any {
	var msgs []map[string]any
	switch inp := in["input"].(type) {
	case string:
		msgs = appendAnthropicMsg(msgs, "user", []map[string]any{{"type": "text", "text": inp}})
	case []any:
		for _, item := range inp {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch it, _ := m["type"].(string); it {
			case "function_call":
				callID, _ := m["call_id"].(string)
				if callID == "" {
					callID, _ = m["id"].(string)
				}
				name, _ := m["name"].(string)
				argsStr := marshalJSONStringOrEmpty(m["arguments"])
				msgs = appendAnthropicMsg(msgs, "assistant", []map[string]any{{
					"type":  "tool_use",
					"id":    callID,
					"name":  name,
					"input": parseJSONObjectOrEmpty(argsStr),
				}})
			case "function_call_output":
				callID, _ := m["call_id"].(string)
				msgs = appendAnthropicMsg(msgs, "user", []map[string]any{{
					"type":        "tool_result",
					"tool_use_id": callID,
					"content":     extractResponsesItemText(m["output"]),
				}})
			default:
				role, _ := m["role"].(string)
				if role == "" {
					role = "user"
				}
				if role == "system" || role == "developer" {
					continue
				}
				if txt := extractResponsesItemText(m["content"]); txt != "" {
					msgs = appendAnthropicMsg(msgs, role, []map[string]any{{"type": "text", "text": txt}})
				}
			}
		}
	}
	maxTokens := int(numVal(in["max_output_tokens"]))
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	out := map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
		"messages":   msgs,
		"stream":     stream,
	}
	if inst, _ := in["instructions"].(string); strings.TrimSpace(inst) != "" {
		out["system"] = inst
	}
	if v, ok := in["temperature"]; ok {
		out["temperature"] = v
	}
	if tc := mapOpenAIToolChoiceToAnthropic(in["tool_choice"]); tc != nil {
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
			schema := t["parameters"]
			desc, _ := t["description"].(string)
			if fn, ok := t["function"].(map[string]any); ok {
				if name == "" {
					name, _ = fn["name"].(string)
				}
				if schema == nil {
					schema = fn["parameters"]
				}
				if desc == "" {
					desc, _ = fn["description"].(string)
				}
			}
			if strings.TrimSpace(name) == "" {
				continue
			}
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			at := map[string]any{"name": name, "input_schema": schema}
			if strings.TrimSpace(desc) != "" {
				at["description"] = desc
			}
			tools = append(tools, at)
		}
		if len(tools) > 0 {
			out["tools"] = tools
		}
	}
	return out
}

func (s *Server) doAnthropicForResponses(ctx context.Context, w http.ResponseWriter, providerID, baseURL, apiKey string, clientHeaders http.Header, upBody map[string]any, model string, stream bool) (int, error) {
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
		var output []map[string]any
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
				case "tool_use":
					id, _ := bm["id"].(string)
					name, _ := bm["name"].(string)
					output = append(output, map[string]any{
						"type":      "function_call",
						"call_id":   id,
						"name":      name,
						"arguments": marshalJSONStringOrEmpty(bm["input"]),
					})
				}
			}
		}
		fullText := strings.Join(textParts, "\n")
		if fullText != "" || len(output) == 0 {
			output = append([]map[string]any{{
				"type":    "message",
				"role":    "assistant",
				"content": []map[string]any{{"type": "output_text", "text": fullText}},
			}}, output...)
		}
		inTok, outTok := 0, 0
		if u, ok := ant["usage"].(map[string]any); ok {
			inTok = int(numVal(u["input_tokens"]))
			outTok = int(numVal(u["output_tokens"]))
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":          nextGatewayID("resp_gotta"),
			"object":      "response",
			"model":       model,
			"output":      output,
			"output_text": fullText,
			"usage": map[string]any{
				"input_tokens":  inTok,
				"output_tokens": outTok,
				"total_tokens":  inTok + outTok,
			},
		})
		return http.StatusOK, nil
	}

	fl := startSSE(w)
	respID := nextGatewayID("resp_gotta")
	writeSSEEvent(w, fl, "response.created", map[string]any{
		"type":     "response.created",
		"response": map[string]any{"id": respID, "object": "response", "model": model},
	})
	var full strings.Builder
	type streamTool struct {
		id   string
		name string
		args strings.Builder
	}
	var toolOrder []int
	tools := map[int]*streamTool{}
	inTok, outTok := 0, 0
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
		switch et, _ := ev["type"].(string); et {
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
				idx := int(numVal(ev["index"]))
				id, _ := cb["id"].(string)
				name, _ := cb["name"].(string)
				tools[idx] = &streamTool{id: id, name: name}
				toolOrder = append(toolOrder, idx)
				writeSSEEvent(w, fl, "response.output_item.added", map[string]any{
					"type":         "response.output_item.added",
					"output_index": idx,
					"item": map[string]any{
						"id":        id,
						"call_id":   id,
						"type":      "function_call",
						"name":      name,
						"arguments": "",
					},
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
					full.WriteString(txt)
					writeSSEEvent(w, fl, "response.output_text.delta", map[string]any{
						"type":  "response.output_text.delta",
						"delta": txt,
					})
				}
			case "thinking_delta":
				if th, _ := delta["thinking"].(string); th != "" {
					writeSSEEvent(w, fl, "response.reasoning_summary_text.delta", map[string]any{
						"type":  "response.reasoning_summary_text.delta",
						"delta": th,
					})
				}
			case "input_json_delta":
				if part, _ := delta["partial_json"].(string); part != "" {
					idx := int(numVal(ev["index"]))
					if st, ok := tools[idx]; ok {
						st.args.WriteString(part)
						writeSSEEvent(w, fl, "response.function_call_arguments.delta", map[string]any{
							"type":    "response.function_call_arguments.delta",
							"item_id": st.id,
							"call_id": st.id,
							"delta":   part,
						})
					}
				}
			}
		case "message_delta":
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
	var output []map[string]any
	if full.Len() > 0 {
		output = append(output, map[string]any{
			"type":    "message",
			"role":    "assistant",
			"content": []map[string]any{{"type": "output_text", "text": full.String()}},
		})
	}
	for _, idx := range toolOrder {
		st := tools[idx]
		item := map[string]any{
			"id":        st.id,
			"call_id":   st.id,
			"type":      "function_call",
			"name":      st.name,
			"arguments": st.args.String(),
		}
		writeSSEEvent(w, fl, "response.output_item.done", map[string]any{
			"type":         "response.output_item.done",
			"output_index": idx,
			"item":         item,
		})
		output = append(output, item)
	}
	if len(output) == 0 {
		output = []map[string]any{{
			"type":    "message",
			"role":    "assistant",
			"content": []map[string]any{{"type": "output_text", "text": ""}},
		}}
	}
	writeSSEEvent(w, fl, "response.completed", map[string]any{
		"type": "response.completed",
		"response": map[string]any{
			"id":     respID,
			"object": "response",
			"model":  model,
			"output": output,
			"usage": map[string]any{
				"input_tokens":  inTok,
				"output_tokens": outTok,
				"total_tokens":  inTok + outTok,
			},
		},
	})
	return http.StatusOK, sc.Err()
}
