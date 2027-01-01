package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gotta/internal/agentcfg"
)

func TestGatewayAuthModelsAndProtocolTranslation(t *testing.T) {
	// Fake OpenAI Chat Completions upstream (supports stream & non-stream + tool calls).
	var gotOpenAIAuth string
	var gotOpenAIModel string
	oaiUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotOpenAIAuth = r.Header.Get("Authorization")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotOpenAIModel, _ = body["model"].(string)
		if stream, _ := body["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello \"}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"world!\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl_1",
			"choices": []map[string]any{{
				"finish_reason": "tool_calls",
				"message": map[string]any{
					"role":    "assistant",
					"content": "Checking...",
					"tool_calls": []map[string]any{{
						"id":   "call_1",
						"type": "function",
						"function": map[string]any{
							"name":      "read_file",
							"arguments": `{"path":"a.go"}`,
						},
					}},
				},
			}},
			"usage": map[string]any{"prompt_tokens": 11, "completion_tokens": 7},
		})
	}))
	defer oaiUp.Close()

	// Fake Anthropic Messages upstream (supports stream & non-stream).
	var gotAntKey string
	antUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAntKey = r.Header.Get("x-api-key")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if stream, _ := body["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"From Claude!\"}}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": []map[string]any{{"type": "text", "text": "Anthropic OK"}},
			"usage":   map[string]any{"input_tokens": 5, "output_tokens": 3},
		})
	}))
	defer antUp.Close()

	pool := &agentcfg.PoolConfig{
		DefaultModel: "ds/deepseek-chat",
		Gateway: agentcfg.GatewaySettings{
			Enabled: true,
			Port:    0, // ephemeral test port
			Token:   "gt-test-virtual-token",
		},
		Providers: []agentcfg.ProviderConfig{
			{
				ID:      "ds",
				BaseURL: oaiUp.URL + "/v1",
				APIKey:  "sk-super-secret-oai",
				API:     "openai-completions",
				Models:  []agentcfg.ModelEntry{{ID: "deepseek-chat", ContextWindow: 128000}},
			},
			{
				ID:      "cl",
				BaseURL: antUp.URL,
				APIKey:  "sk-super-secret-ant",
				API:     "anthropic-messages",
				Models:  []agentcfg.ModelEntry{{ID: "claude-sonnet"}},
			},
		},
	}

	srv := New(pool)
	if err := srv.Apply(pool); err != nil {
		t.Fatalf("Apply start: %v", err)
	}
	defer srv.Stop()
	origin := srv.Addr()
	if origin == "" {
		t.Fatal("expected live gateway addr")
	}

	// 1. /health works unauthenticated.
	resp, err := http.Get(origin + "/health")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("/health failed: %v %+v", err, resp)
	}
	resp.Body.Close()

	// 2. /v1/models rejects wrong token.
	req, _ := http.NewRequest("GET", origin+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 with bad token, got %v %+v", err, resp)
	}
	resp.Body.Close()

	// 3. /v1/models lists both providers' models.
	req, _ = http.NewRequest("GET", origin+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer gt-test-virtual-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("/v1/models failed: %v %+v", err, resp)
	}
	modelsRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(modelsRaw), "ds/deepseek-chat") || !strings.Contains(string(modelsRaw), "cl/claude-sonnet") {
		t.Fatalf("missing expected models in %s", modelsRaw)
	}

	// 4. Anthropic Messages -> OpenAI Chat (non-streaming + tool_use).
	antReq := `{"model":"ds/deepseek-chat","max_tokens":128,"system":"sys","messages":[{"role":"user","content":"hi"}]}`
	req, _ = http.NewRequest("POST", origin+"/v1/messages", strings.NewReader(antReq))
	req.Header.Set("x-api-key", "gt-test-virtual-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /v1/messages failed: %v %+v", err, resp)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if gotOpenAIAuth != "Bearer sk-super-secret-oai" || gotOpenAIModel != "deepseek-chat" {
		t.Fatalf("bad upstream rewrite: auth=%q model=%q", gotOpenAIAuth, gotOpenAIModel)
	}
	if !strings.Contains(string(bodyBytes), `"type":"tool_use"`) || !strings.Contains(string(bodyBytes), `"stop_reason":"tool_use"`) {
		t.Fatalf("expected translated tool_use response, got %s", bodyBytes)
	}

	// 5. Anthropic Messages -> OpenAI Chat (streaming SSE).
	antStream := `{"model":"ds/deepseek-chat","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	req, _ = http.NewRequest("POST", origin+"/v1/messages", strings.NewReader(antStream))
	req.Header.Set("x-api-key", "gt-test-virtual-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /v1/messages stream failed: %v %+v", err, resp)
	}
	sseBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(sseBytes), "event: message_start") || !strings.Contains(string(sseBytes), "world!") || !strings.Contains(string(sseBytes), "event: message_stop") {
		t.Fatalf("bad translated Anthropic SSE: %s", sseBytes)
	}

	// 6. OpenAI Chat -> Anthropic Messages (non-stream + stream).
	oaiReq := `{"model":"cl/claude-sonnet","messages":[{"role":"user","content":"hi"}]}`
	req, _ = http.NewRequest("POST", origin+"/v1/chat/completions", bytes.NewBufferString(oaiReq))
	req.Header.Set("Authorization", "Bearer gt-test-virtual-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /v1/chat/completions -> anthropic failed: %v %+v", err, resp)
	}
	oaiOut, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if gotAntKey != "sk-super-secret-ant" || !strings.Contains(string(oaiOut), "Anthropic OK") {
		t.Fatalf("bad OpenAI<-Anthropic translation: key=%q body=%s", gotAntKey, oaiOut)
	}

	oaiStream := `{"model":"cl/claude-sonnet","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	req, _ = http.NewRequest("POST", origin+"/v1/chat/completions", bytes.NewBufferString(oaiStream))
	req.Header.Set("Authorization", "Bearer gt-test-virtual-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /v1/chat/completions stream failed: %v %+v", err, resp)
	}
	oaiSSE, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(oaiSSE), "From Claude!") || !strings.Contains(string(oaiSSE), "[DONE]") {
		t.Fatalf("bad OpenAI<-Anthropic SSE: %s", oaiSSE)
	}

	// 7. OpenAI Responses -> OpenAI Chat (streaming SSE).
	respReq := `{"model":"ds/deepseek-chat","stream":true,"input":"hi"}`
	req, _ = http.NewRequest("POST", origin+"/v1/responses", strings.NewReader(respReq))
	req.Header.Set("Authorization", "Bearer gt-test-virtual-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /v1/responses failed: %v %+v", err, resp)
	}
	respSSE, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(respSSE), "response.output_text.delta") || !strings.Contains(string(respSSE), "response.completed") {
		t.Fatalf("bad Responses SSE translation: %s", respSSE)
	}

	// 8. Snapshot tracks calls with ZERO secret leakage.
	snap := srv.Snapshot()
	if snap.TotalReqs < 5 {
		t.Fatalf("expected >= 5 logged requests, got %d", snap.TotalReqs)
	}
	dump := fmt.Sprintf("%+v", snap)
	if strings.Contains(dump, "sk-super-secret") || strings.Contains(dump, "gt-test-virtual-token") {
		t.Fatalf("SECRET LEAKED in gateway snapshot: %s", dump)
	}
}

func TestGatewayEffectiveOutProtoPerModelEndpoints(t *testing.T) {
	prov := agentcfg.ProviderConfig{
		ID:  "commandcode",
		API: "openai-completions",
		Models: []agentcfg.ModelEntry{
			{ID: "claude-sonnet-5-6", Endpoints: []string{"/messages"}},
			{ID: "deepseek/deepseek-v4.1-flash", Endpoints: []string{"/chat/completions", "/responses", "/messages"}},
			{ID: "legacy-no-ep"},
		},
	}
	if got := effectiveOutProto(prov, "claude-sonnet-5-6", "openai-completions"); got != "anthropic-messages" {
		t.Fatalf("claude-sonnet-5-6 from openai-completions = %q, want anthropic-messages", got)
	}
	if got := effectiveOutProto(prov, "claude-sonnet-5-6", "anthropic-messages"); got != "anthropic-messages" {
		t.Fatalf("claude-sonnet-5-6 from anthropic-messages = %q, want anthropic-messages", got)
	}
	if got := effectiveOutProto(prov, "deepseek/deepseek-v4.1-flash", "anthropic-messages"); got != "anthropic-messages" {
		t.Fatalf("multi-endpoint model should prefer passthrough inProto, got %q", got)
	}
	if got := effectiveOutProto(prov, "deepseek/deepseek-v4.1-flash", "openai-responses"); got != "openai-responses" {
		t.Fatalf("multi-endpoint model should prefer openai-responses passthrough, got %q", got)
	}
	if got := effectiveOutProto(prov, "legacy-no-ep", "anthropic-messages"); got != "openai-completions" {
		t.Fatalf("model without endpoints should fall back to provider API, got %q", got)
	}

	// Verify real /v1/chat/completions call to a /messages-only model on an
	// openai-completions provider actually hits /provider/v1/messages.
	var hitPath string
	var buf bytes.Buffer
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPath = r.URL.Path
		buf.Reset()
		_, _ = io.Copy(&buf, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": []map[string]any{{"type": "text", "text": "ok"}},
			"usage":   map[string]any{"input_tokens": 1, "output_tokens": 1},
		})
	}))
	defer up.Close()

	pool := &agentcfg.PoolConfig{
		DefaultModel: "commandcode/claude-sonnet-5-6",
		Gateway:      agentcfg.GatewaySettings{Enabled: true, Port: 19466, Token: "gt-ep-test"},
		Providers: []agentcfg.ProviderConfig{{
			ID:      "commandcode",
			BaseURL: up.URL + "/provider/v1",
			APIKey:  "sk-ep",
			API:     "openai-completions",
			Models:  prov.Models,
		}},
	}
	srv := New(pool)
	if err := srv.Apply(pool); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	defer srv.Stop()

	req, _ := http.NewRequest("POST", srv.Addr()+"/v1/chat/completions", strings.NewReader(`{"model":"commandcode/claude-sonnet-5-6","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer gt-ep-test")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("chat->messages failed: err=%v resp=%+v", err, resp)
	}
	resp.Body.Close()
	if hitPath != "/provider/v1/messages" {
		t.Fatalf("expected /provider/v1/messages, got %q", hitPath)
	}
}

func TestGatewayAnthropicCountTokensAndToolBeforeTextSSE(t *testing.T) {
	oaiUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// Tool call arrives FIRST (block index 0), followed by text (must be block index 1).
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_t0\",\"function\":{\"name\":\"Read\",\"arguments\":\"{\\\"path\\\":\\\"a.go\\\"}\"}}]}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"After tool\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer oaiUp.Close()

	pool := &agentcfg.PoolConfig{
		DefaultModel: "ds/deepseek-chat",
		Gateway:      agentcfg.GatewaySettings{Enabled: true, Port: 0, Token: "gt-ct-tok"},
		Providers: []agentcfg.ProviderConfig{{
			ID:      "ds",
			BaseURL: oaiUp.URL + "/v1",
			APIKey:  "sk-ct",
			API:     "openai-completions",
			Models:  []agentcfg.ModelEntry{{ID: "deepseek-chat"}},
		}},
	}
	srv := New(pool)
	if err := srv.Apply(pool); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	defer srv.Stop()

	// 1. /v1/messages/count_tokens returns 200 with input_tokens > 0.
	ctReq, _ := http.NewRequest("POST", srv.Addr()+"/v1/messages/count_tokens", strings.NewReader(`{"model":"ds/deepseek-chat","messages":[{"role":"user","content":"hello world count me"}]}`))
	ctReq.Header.Set("Authorization", "Bearer gt-ct-tok")
	ctResp, err := http.DefaultClient.Do(ctReq)
	if err != nil || ctResp.StatusCode != http.StatusOK {
		t.Fatalf("count_tokens failed: err=%v resp=%+v", err, ctResp)
	}
	var ctOut struct {
		InputTokens int `json:"input_tokens"`
	}
	_ = json.NewDecoder(ctResp.Body).Decode(&ctOut)
	ctResp.Body.Close()
	if ctOut.InputTokens <= 0 {
		t.Fatalf("expected input_tokens > 0, got %+v", ctOut)
	}

	// 2. Streaming text_delta after a tool_call must use index=1, not hardcoded 0.
	req, _ := http.NewRequest("POST", srv.Addr()+"/v1/messages", strings.NewReader(`{"model":"ds/deepseek-chat","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("x-api-key", "gt-ct-tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/messages failed: err=%v resp=%+v", err, resp)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	sse := string(raw)
	if !strings.Contains(sse, `"delta":{"text":"After tool","type":"text_delta"},"index":1`) {
		t.Fatalf("expected text_delta at block index 1, got SSE:\n%s", sse)
	}
}

func TestGatewayAnthropicTranslationHardeningAndHeaders(t *testing.T) {
	var gotUA string
	var gotBeta string
	var gotVer string
	var gotOAIReq map[string]any
	var returnErr bool
	var errStatus int
	var errBody string

	oaiUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotOAIReq = nil
		_ = json.NewDecoder(r.Body).Decode(&gotOAIReq)
		if returnErr {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(errStatus)
			_, _ = io.WriteString(w, errBody)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"think step\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Answer\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"Read\",\"arguments\":\"{\\\"file_path\\\":\"}}]}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"a.txt\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":123,\"completion_tokens\":45}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer oaiUp.Close()

	antUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotBeta = r.Header.Get("anthropic-beta")
		gotVer = r.Header.Get("anthropic-version")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"bad key"}}`)
	}))
	defer antUp.Close()

	pool := &agentcfg.PoolConfig{
		DefaultModel: "km/k3.2-flash",
		Gateway:      agentcfg.GatewaySettings{Enabled: true, Port: 0, Token: "gt-harden-tok"},
		Providers: []agentcfg.ProviderConfig{
			{
				ID:      "km",
				BaseURL: oaiUp.URL + "/v1",
				APIKey:  "sk-km",
				API:     "openai-completions",
				Models:  []agentcfg.ModelEntry{{ID: "k3.2-flash"}},
			},
			{
				ID:      "ant",
				BaseURL: antUp.URL,
				APIKey:  "sk-ant",
				API:     "anthropic-messages",
				Models:  []agentcfg.ModelEntry{{ID: "claude-sonnet"}},
			},
		},
	}
	srv := New(pool)
	if err := srv.Apply(pool); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	defer srv.Stop()

	// 1. resolveRoute falls back to default bare model for unlisted internal aliases.
	prov, bare, err := srv.resolveRoute("claude-haiku-5-5")
	if err != nil || prov.ID != "km" || bare != "k3.2-flash" {
		t.Fatalf("resolveRoute(claude-haiku-5-5) = (%q, %q, %v), want (km, k3.2-flash, nil)", prov.ID, bare, err)
	}

	// 2. Request translation: server tools skipped, nil tool_use input -> "{}", thinking -> reasoning_content,
	// stop_sequences -> stop, stream_options.include_usage=true, sequential SSE blocks & final usage chunk.
	antPayload := `{
		"model":"claude-haiku-5-5",
		"stream":true,
		"stop_sequences":["STOP_HERE"],
		"tools":[
			{"type":"web_search_20250305","name":"web_search"},
			{"name":"Read","input_schema":{"type":"object","properties":{"file_path":{"type":"string"}}}}
		],
		"messages":[
			{"role":"user","content":"read a.txt"},
			{"role":"assistant","content":[
				{"type":"thinking","thinking":"plan read"},
				{"type":"tool_use","id":"tu1","name":"Ping","input":null}
			]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"pong"}]}
		]
	}`
	req, _ := http.NewRequest("POST", srv.Addr()+"/v1/messages", strings.NewReader(antPayload))
	req.Header.Set("x-api-key", "gt-harden-tok")
	req.Header.Set("User-Agent", "claude-cli/2.1.358 (test)")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/messages failed: err=%v resp=%+v", err, resp)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if gotUA != "claude-cli/2.1.358 (test)" {
		t.Fatalf("User-Agent not forwarded: %q", gotUA)
	}
	if so, _ := gotOAIReq["stream_options"].(map[string]any); so == nil || so["include_usage"] != true {
		t.Fatalf("expected stream_options.include_usage=true, got %#v", gotOAIReq["stream_options"])
	}
	if gotTools, _ := gotOAIReq["tools"].([]any); len(gotTools) != 1 {
		t.Fatalf("expected 1 tool (server tool skipped), got %#v", gotTools)
	}
	if gotStop, _ := gotOAIReq["stop"].([]any); len(gotStop) != 1 || gotStop[0] != "STOP_HERE" {
		t.Fatalf("expected stop=[STOP_HERE], got %#v", gotOAIReq["stop"])
	}
	gotMsgs, _ := gotOAIReq["messages"].([]any)
	asstMsg := gotMsgs[1].(map[string]any)
	if asstMsg["reasoning_content"] != "plan read" {
		t.Fatalf("expected reasoning_content preserved, got %#v", asstMsg)
	}
	tcs := asstMsg["tool_calls"].([]any)
	fn := tcs[0].(map[string]any)["function"].(map[string]any)
	if fn["arguments"] != "{}" {
		t.Fatalf("expected nil tool_use input serialized as {}, got %#v", fn["arguments"])
	}

	sse := string(raw)
	posStop0 := strings.Index(sse, `"index":0,"type":"content_block_stop"`)
	posStart1 := strings.Index(sse, `"content_block":{"text":"","type":"text"},"index":1,"type":"content_block_start"`)
	posStop1 := strings.Index(sse, `"index":1,"type":"content_block_stop"`)
	posStart2 := strings.Index(sse, `"index":2,"type":"content_block_start"`)
	if !(posStop0 >= 0 && posStart1 > posStop0 && posStop1 > posStart1 && posStart2 > posStop1) {
		t.Fatalf("SSE blocks not closed sequentially before starting next block:\n%s", sse)
	}
	if !strings.Contains(sse, `"thinking_delta"`) || !strings.Contains(sse, `"input_tokens":123`) || !strings.Contains(sse, `"output_tokens":45`) {
		t.Fatalf("expected thinking_delta and final usage tokens in SSE:\n%s", sse)
	}

	// 3. Non-Anthropic upstream error wrapped into Anthropic error envelope + logged snippet.
	returnErr = true
	errStatus = http.StatusBadRequest
	errBody = `{"error":{"message":"bad param foo","type":"invalid_request_error"}}`
	req, _ = http.NewRequest("POST", srv.Addr()+"/v1/messages", strings.NewReader(`{"model":"km/k3.2-flash","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("x-api-key", "gt-harden-tok")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 wrapped error, got err=%v resp=%+v", err, resp)
	}
	ewRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(ewRaw), `"type":"error"`) || !strings.Contains(string(ewRaw), `"bad param foo"`) {
		t.Fatalf("expected Anthropic error envelope, got %s", ewRaw)
	}
	snap := srv.Snapshot()
	if last := snap.RecentCalls[len(snap.RecentCalls)-1]; !strings.Contains(last.Error, "bad param foo") {
		t.Fatalf("expected error snippet in gateway log, got %+v", last)
	}

	// 4. Passthrough forwards User-Agent, anthropic-beta, anthropic-version & records error snippet.
	req, _ = http.NewRequest("POST", srv.Addr()+"/v1/messages", strings.NewReader(`{"model":"ant/claude-sonnet","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("x-api-key", "gt-harden-tok")
	req.Header.Set("User-Agent", "claude-cli/2.1.358 (passthrough)")
	req.Header.Set("anthropic-beta", "prompt-caching-2024-07-31")
	req.Header.Set("anthropic-version", "2024-01-01")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 passthrough, got err=%v resp=%+v", err, resp)
	}
	resp.Body.Close()
	if gotUA != "claude-cli/2.1.358 (passthrough)" || gotBeta != "prompt-caching-2024-07-31" || gotVer != "2024-01-01" {
		t.Fatalf("passthrough headers lost: ua=%q beta=%q ver=%q", gotUA, gotBeta, gotVer)
	}
	snap = srv.Snapshot()
	if last := snap.RecentCalls[len(snap.RecentCalls)-1]; !strings.Contains(last.Error, "bad key") {
		t.Fatalf("expected passthrough error snippet in gateway log, got %+v", last)
	}

	// 5. Unique message IDs across consecutive streaming responses (prevents Claude Code turn merging).
	id1 := nextGatewayID("msg_gotta")
	id2 := nextGatewayID("msg_gotta")
	if id1 == id2 || !strings.HasPrefix(id1, "msg_gotta_") || !strings.HasPrefix(id2, "msg_gotta_") {
		t.Fatalf("expected distinct msg_gotta_* IDs, got %q and %q", id1, id2)
	}
}

func TestAnnotateUpstreamErrorIncludesProviderID(t *testing.T) {
	oa := annotateUpstreamError("commandcode", []byte(`{"error":{"message":"Invalid 'Authorization' header or token.","type":"authentication_error"}}`))
	if !strings.Contains(string(oa), `[upstream:commandcode] Invalid 'Authorization' header or token.`) {
		t.Fatalf("expected annotated openai error, got %s", oa)
	}
	// Idempotent when already annotated.
	oa2 := annotateUpstreamError("commandcode", oa)
	if strings.Count(string(oa2), "[upstream:") != 1 {
		t.Fatalf("expected single upstream prefix, got %s", oa2)
	}
	// Non-JSON body passes through unchanged.
	raw := []byte("plain 401 unauthorized")
	if got := annotateUpstreamError("commandcode", raw); string(got) != string(raw) {
		t.Fatalf("expected raw body unchanged, got %s", got)
	}
	// Top-level message field also annotated.
	top := annotateUpstreamError("kimi", []byte(`{"message":"token expired"}`))
	if !strings.Contains(string(top), `[upstream:kimi] token expired`) {
		t.Fatalf("expected annotated top-level message, got %s", top)
	}
}
