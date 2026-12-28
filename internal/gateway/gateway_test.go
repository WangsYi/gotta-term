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
