package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gotta/internal/agentcfg"
)

func TestGatewayClaudeEndpointsAndUpstreamAuthRules(t *testing.T) {
	var officialAuth, officialXKey string
	offUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		officialAuth = r.Header.Get("Authorization")
		officialXKey = r.Header.Get("x-api-key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"msg_off","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer offUp.Close()

	// Directly verify setUpstreamAuth rules for official Anthropic vs relay vs CommandCode.
	reqOff, _ := http.NewRequest("POST", "https://api.anthropic.com/v1/messages", nil)
	setUpstreamAuth(reqOff, "anthropic-messages", "https://api.anthropic.com", "sk-ant-real-1", http.Header{"User-Agent": {"claude-cli/2.1.358"}})
	if reqOff.Header.Get("x-api-key") != "sk-ant-real-1" || reqOff.Header.Get("Authorization") != "" {
		t.Fatalf("official Anthropic should send x-api-key only: x=%q auth=%q", reqOff.Header.Get("x-api-key"), reqOff.Header.Get("Authorization"))
	}
	reqCC, _ := http.NewRequest("POST", "https://api.commandcode.ai/provider/v1/messages", nil)
	setUpstreamAuth(reqCC, "anthropic-messages", "https://api.commandcode.ai/provider/v1", "user_vp_123", nil)
	if reqCC.Header.Get("x-api-key") != "user_vp_123" || reqCC.Header.Get("Authorization") != "Bearer user_vp_123" || reqCC.Header.Get("CommandCode-Session-Id") != "gotta-gateway" {
		t.Fatalf("commandcode relay headers wrong: x=%q auth=%q sid=%q", reqCC.Header.Get("x-api-key"), reqCC.Header.Get("Authorization"), reqCC.Header.Get("CommandCode-Session-Id"))
	}
	reqRelay, _ := http.NewRequest("POST", "https://openrouter.ai/api/v1/messages", nil)
	setUpstreamAuth(reqRelay, "anthropic-messages", "https://openrouter.ai/api/v1", "sk-or-1", nil)
	if reqRelay.Header.Get("x-api-key") != "sk-or-1" || reqRelay.Header.Get("Authorization") != "Bearer sk-or-1" {
		t.Fatalf("non-anthropic relay should send both headers: x=%q auth=%q", reqRelay.Header.Get("x-api-key"), reqRelay.Header.Get("Authorization"))
	}

	pool := &agentcfg.PoolConfig{
		DefaultModel: "ant/claude-sonnet-5-6",
		Gateway:      agentcfg.GatewaySettings{Enabled: true, Port: 0, Token: "gt-multi-tok"},
		Providers: []agentcfg.ProviderConfig{{
			ID:      "ant",
			BaseURL: offUp.URL,
			APIKey:  "sk-ant-test",
			API:     "anthropic-messages",
			Models:  []agentcfg.ModelEntry{{ID: "claude-sonnet-5-6", Name: "Claude Sonnet 5.6", ContextWindow: 200000}},
		}},
	}
	srv := New(pool)
	if err := srv.Apply(pool); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	defer srv.Stop()

	// 1. /health reports supported endpoints.
	hr, err := http.Get(srv.Addr() + "/health")
	if err != nil || hr.StatusCode != 200 {
		t.Fatalf("/health failed: %v %+v", err, hr)
	}
	hRaw, _ := io.ReadAll(hr.Body)
	hr.Body.Close()
	for _, ep := range []string{"/v1/messages", "/v1/messages/count_tokens", "/v1/chat/completions", "/v1/responses", "/v1/models"} {
		if !strings.Contains(string(hRaw), ep) {
			t.Fatalf("/health missing endpoint %s: %s", ep, hRaw)
		}
	}

	// 2. HEAD and GET /api/hello work unauthenticated.
	req, _ := http.NewRequest("HEAD", srv.Addr()+"/api/hello", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("HEAD /api/hello failed: %v %+v", err, resp)
	}
	resp.Body.Close()
	resp, err = http.Get(srv.Addr() + "/api/hello")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/hello failed: %v %+v", err, resp)
	}
	resp.Body.Close()

	// 3. POST /api/event_logging/batch accepts api-key auth and returns 200.
	req, _ = http.NewRequest("POST", srv.Addr()+"/api/event_logging/batch", strings.NewReader(`{"events":[]}`))
	req.Header.Set("api-key", "gt-multi-tok")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /api/event_logging/batch failed: %v %+v", err, resp)
	}
	resp.Body.Close()

	// 4. GET /v1/models and /v1/models/<provider/model> expose OpenAI + Anthropic fields.
	req, _ = http.NewRequest("GET", srv.Addr()+"/v1/models/ant/claude-sonnet-5-6", nil)
	req.Header.Set("x-api-key", "gt-multi-tok")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /v1/models/ant/claude-sonnet-5-6 failed: %v %+v", err, resp)
	}
	mRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(mRaw), `"display_name":"Claude Sonnet 5.6"`) || !strings.Contains(string(mRaw), `"type":"model"`) {
		t.Fatalf("unexpected model detail: %s", mRaw)
	}
	req, _ = http.NewRequest("GET", srv.Addr()+"/v1/models/does/not-exist", nil)
	req.Header.Set("x-api-key", "gt-multi-tok")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 404 {
		t.Fatalf("expected 404 for unknown model, got %v %+v", err, resp)
	}
	resp.Body.Close()

	// 5. Passthrough with sk-ant- key omits Authorization header.
	req, _ = http.NewRequest("POST", srv.Addr()+"/v1/messages", strings.NewReader(`{"model":"ant/claude-sonnet-5-6","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("api-key", "gt-multi-tok")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("passthrough failed: %v %+v", err, resp)
	}
	resp.Body.Close()
	if officialXKey != "sk-ant-test" || officialAuth != "" {
		t.Fatalf("expected official x-api-key only for sk-ant-*, got x=%q auth=%q", officialXKey, officialAuth)
	}
}

func TestGatewayFull3x3ProtocolMatrix(t *testing.T) {
	var lastChatReq map[string]any
	chatUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastChatReq = nil
		_ = json.NewDecoder(r.Body).Decode(&lastChatReq)
		if stream, _ := lastChatReq["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi \"}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_c1\",\"function\":{\"name\":\"Read\",\"arguments\":\"{\\\"p\\\":\\\"a\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl_m",
			"choices": []map[string]any{{
				"finish_reason": "tool_calls",
				"message": map[string]any{
					"role":    "assistant",
					"content": "chat-ok",
					"tool_calls": []map[string]any{{
						"id":       "call_c1",
						"type":     "function",
						"function": map[string]any{"name": "Read", "arguments": `{"p":"a"}`},
					}},
				},
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
		})
	}))
	defer chatUp.Close()

	var lastRespReq map[string]any
	respUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastRespReq = nil
		_ = json.NewDecoder(r.Body).Decode(&lastRespReq)
		if stream, _ := lastRespReq["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"r1\"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"resp-hi\"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"fc_1\",\"call_id\":\"call_r1\",\"type\":\"function_call\",\"name\":\"Bash\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.function_call_arguments.delta\",\"item_id\":\"fc_1\",\"delta\":\"{\\\"cmd\\\":\\\"ls\\\"}\"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":21,\"output_tokens\":9}}}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "resp_1",
			"output": []map[string]any{
				{"type": "reasoning", "summary": []map[string]any{{"type": "summary_text", "text": "thinking"}}},
				{"type": "message", "role": "assistant", "content": []map[string]any{{"type": "output_text", "text": "resp-ok"}}},
				{"type": "function_call", "call_id": "call_r1", "name": "Bash", "arguments": `{"cmd":"ls"}`},
			},
			"usage": map[string]any{"input_tokens": 21, "output_tokens": 9},
		})
	}))
	defer respUp.Close()

	var lastAntReq map[string]any
	antUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastAntReq = nil
		_ = json.NewDecoder(r.Body).Decode(&lastAntReq)
		if stream, _ := lastAntReq["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":30}}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"t1\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ant-hi\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tu_1\",\"name\":\"Read\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"x\\\":1}\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":12}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"message_stop\"}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "msg_a1",
			"stop_reason": "tool_use",
			"content": []map[string]any{
				{"type": "thinking", "thinking": "th"},
				{"type": "text", "text": "ant-ok"},
				{"type": "tool_use", "id": "tu_1", "name": "Read", "input": map[string]any{"x": 1}},
			},
			"usage": map[string]any{"input_tokens": 30, "output_tokens": 12},
		})
	}))
	defer antUp.Close()

	pool := &agentcfg.PoolConfig{
		DefaultModel: "chat/m",
		Gateway:      agentcfg.GatewaySettings{Enabled: true, Port: 0, Token: "gt-3x3"},
		Providers: []agentcfg.ProviderConfig{
			{ID: "chat", BaseURL: chatUp.URL + "/v1", APIKey: "k1", API: "openai-completions", Models: []agentcfg.ModelEntry{{ID: "m"}}},
			{ID: "resp", BaseURL: respUp.URL + "/v1", APIKey: "k2", API: "openai-responses", Models: []agentcfg.ModelEntry{{ID: "m"}}},
			{ID: "ant", BaseURL: antUp.URL, APIKey: "sk-ant-k3", API: "anthropic-messages", Models: []agentcfg.ModelEntry{{ID: "m"}}},
		},
	}
	srv := New(pool)
	if err := srv.Apply(pool); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	defer srv.Stop()

	post := func(path, body string) string {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.Addr()+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer gt-3x3")
		r, err := http.DefaultClient.Do(req)
		if err != nil || r.StatusCode != 200 {
			raw, _ := io.ReadAll(r.Body)
			r.Body.Close()
			t.Fatalf("POST %s failed: err=%v status=%d body=%s", path, err, r.StatusCode, raw)
		}
		raw, _ := io.ReadAll(r.Body)
		r.Body.Close()
		return string(raw)
	}

	// 1. anthropic-messages -> openai-completions (image + tool_choice)
	_ = post("/v1/messages", `{"model":"chat/m","tool_choice":{"type":"any"},"messages":[{"role":"user","content":[{"type":"text","text":"look"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}]}]}`)
	if lastChatReq["tool_choice"] != "required" {
		t.Fatalf("tool_choice any->required failed: %#v", lastChatReq["tool_choice"])
	}
	msgs1, _ := lastChatReq["messages"].([]any)
	parts1, _ := msgs1[0].(map[string]any)["content"].([]any)
	if len(parts1) != 2 || parts1[1].(map[string]any)["type"] != "image_url" {
		t.Fatalf("anthropic image->openai image_url failed: %#v", parts1)
	}

	// 2. anthropic-messages -> openai-responses (non-stream & SSE)
	r2 := post("/v1/messages", `{"model":"resp/m","system":"sys","tools":[{"name":"Bash","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"go"}]}`)
	if !strings.Contains(r2, `"type":"tool_use"`) || !strings.Contains(r2, `"resp-ok"`) || !strings.Contains(r2, `"input_tokens":21`) {
		t.Fatalf("anthropic->responses non-stream bad: %s", r2)
	}
	r2s := post("/v1/messages", `{"model":"resp/m","stream":true,"messages":[{"role":"user","content":"go"}]}`)
	if !strings.Contains(r2s, `"thinking_delta"`) || !strings.Contains(r2s, `"resp-hi"`) || !strings.Contains(r2s, `"input_json_delta"`) || !strings.Contains(r2s, `"output_tokens":9`) {
		t.Fatalf("anthropic->responses SSE bad: %s", r2s)
	}

	// 3. openai-completions -> anthropic-messages (coalesced user tool_results + tools + SSE tool_use)
	r3 := post("/v1/chat/completions", `{"model":"ant/m","tools":[{"type":"function","function":{"name":"Read","parameters":{"type":"object"}}}],"messages":[{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"Read","arguments":"{\"p\":\"1\"}"}}]},{"role":"tool","tool_call_id":"c1","content":"res1"},{"role":"user","content":"next"}]}`)
	if antMsgs, _ := lastAntReq["messages"].([]any); len(antMsgs) != 2 {
		t.Fatalf("expected consecutive tool_result+user coalesced into 2 turns, got %#v", antMsgs)
	}
	if !strings.Contains(r3, `"tool_calls"`) || !strings.Contains(r3, `"reasoning_content":"th"`) || !strings.Contains(r3, `"finish_reason":"tool_calls"`) {
		t.Fatalf("chat->anthropic non-stream bad: %s", r3)
	}
	r3s := post("/v1/chat/completions", `{"model":"ant/m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if !strings.Contains(r3s, `"reasoning_content":"t1"`) || !strings.Contains(r3s, `"ant-hi"`) || !strings.Contains(r3s, `"tool_calls"`) || !strings.Contains(r3s, `"prompt_tokens":30`) || !strings.Contains(r3s, `"completion_tokens":12`) {
		t.Fatalf("chat->anthropic SSE bad: %s", r3s)
	}

	// 4. openai-completions -> openai-responses (non-stream & SSE)
	r4 := post("/v1/chat/completions", `{"model":"resp/m","messages":[{"role":"user","content":"hi"}]}`)
	if !strings.Contains(r4, `"resp-ok"`) || !strings.Contains(r4, `"tool_calls"`) || !strings.Contains(r4, `"prompt_tokens":21`) {
		t.Fatalf("chat->responses non-stream bad: %s", r4)
	}
	r4s := post("/v1/chat/completions", `{"model":"resp/m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	if !strings.Contains(r4s, `"resp-hi"`) || !strings.Contains(r4s, `"tool_calls"`) || !strings.Contains(r4s, `"finish_reason":"tool_calls"`) {
		t.Fatalf("chat->responses SSE bad: %s", r4s)
	}

	// 5. openai-responses -> openai-completions (non-stream & SSE with tool_calls)
	r5 := post("/v1/responses", `{"model":"chat/m","tools":[{"type":"function","name":"Read","parameters":{"type":"object"}}],"input":[{"type":"function_call","call_id":"c1","name":"Read","arguments":"{}"},{"type":"function_call_output","call_id":"c1","output":"ok"}]}`)
	if !strings.Contains(r5, `"type":"function_call"`) || !strings.Contains(r5, `"chat-ok"`) || !strings.Contains(r5, `"input_tokens":10`) {
		t.Fatalf("responses->chat non-stream bad: %s", r5)
	}
	r5s := post("/v1/responses", `{"model":"chat/m","stream":true,"input":"hi"}`)
	if !strings.Contains(r5s, `response.output_item.added`) || !strings.Contains(r5s, `response.function_call_arguments.delta`) || !strings.Contains(r5s, `"output_tokens":5`) {
		t.Fatalf("responses->chat SSE bad: %s", r5s)
	}

	// 6. openai-responses -> anthropic-messages (non-stream & SSE with tool_calls)
	r6 := post("/v1/responses", `{"model":"ant/m","instructions":"sys","input":"hi"}`)
	if !strings.Contains(r6, `"type":"function_call"`) || !strings.Contains(r6, `"ant-ok"`) || !strings.Contains(r6, `"input_tokens":30`) {
		t.Fatalf("responses->anthropic non-stream bad: %s", r6)
	}
	r6s := post("/v1/responses", `{"model":"ant/m","stream":true,"input":"hi"}`)
	if !strings.Contains(r6s, `response.reasoning_summary_text.delta`) || !strings.Contains(r6s, `response.output_text.delta`) || !strings.Contains(r6s, `response.function_call_arguments.delta`) || !strings.Contains(r6s, `"output_tokens":12`) {
		t.Fatalf("responses->anthropic SSE bad: %s", r6s)
	}
}
