// Package gateway implements Gotta's optional Magpie-style local loopback
// reverse proxy for centralized multi-provider LLM routing and protocol
// translation (OpenAI Chat Completions, OpenAI Responses, Anthropic Messages).
package gateway

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gotta/internal/agentcfg"
)

const maxRequestLogEntries = 30

// RequestLog records one proxied request without any API keys or prompts.
type RequestLog struct {
	At        time.Time `json:"at"`
	Method    string    `json:"method"`
	Path      string    `json:"path"`
	Model     string    `json:"model,omitempty"`
	Provider  string    `json:"provider,omitempty"`
	Status    int       `json:"status"`
	LatencyMS int64     `json:"latency_ms"`
	Error     string    `json:"error,omitempty"`
}

// Snapshot is a safe point-in-time status summary for the GUI.
type Snapshot struct {
	Running     bool         `json:"running"`
	Port        int          `json:"port"`
	Origin      string       `json:"origin"`
	Providers   int          `json:"providers"`
	Models      int          `json:"models"`
	TotalReqs   int64        `json:"total_reqs"`
	ErrorReqs   int64        `json:"error_reqs"`
	ActiveReqs  int64        `json:"active_reqs"`
	LastError   string       `json:"last_error,omitempty"`
	RecentCalls []RequestLog `json:"recent_calls,omitempty"`
}

// Server is a concurrency-safe local loopback reverse proxy managed by Workspace.
type Server struct {
	mu          sync.RWMutex
	cfg         *agentcfg.PoolConfig
	httpSrv     *http.Server
	ln          net.Listener
	port        int
	running     bool
	lastErr     string
	logs        []RequestLog
	startedAt   time.Time
	client      *http.Client
	quotaMu     sync.RWMutex
	quotaCache  map[string]ProviderQuota
	totalReqs   atomic.Int64
	errorReqs   atomic.Int64
	activeReqs  atomic.Int64
}

// New constructs a stopped Server configured with pool (may be nil).
func New(pool *agentcfg.PoolConfig) *Server {
	var cp *agentcfg.PoolConfig
	if pool != nil {
		cp = pool.Clone()
		cp.Normalize()
	} else {
		cp = &agentcfg.PoolConfig{}
		cp.Normalize()
	}
	return &Server{
		cfg: cp,
		client: &http.Client{
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
				MaxIdleConns:          64,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   15 * time.Second,
				ResponseHeaderTimeout: 120 * time.Second,
			},
		},
	}
}

// Apply atomically updates the pool config and starts, restarts (if port
// changed), or stops the loopback listener to match cfg.Gateway.Enabled.
func (s *Server) Apply(pool *agentcfg.PoolConfig) error {
	var cp *agentcfg.PoolConfig
	if pool != nil {
		cp = pool.Clone()
	} else {
		cp = &agentcfg.PoolConfig{}
	}
	cp.Normalize()

	s.mu.Lock()
	s.cfg = cp
	wantRun := cp.Gateway.Enabled
	wantPort := cp.Gateway.Port
	curRun := s.running
	curPort := s.port
	s.mu.Unlock()
	s.clearQuotaCache()

	if !wantRun {
		return s.Stop()
	}
	if curRun && curPort == wantPort {
		return nil
	}
	_ = s.Stop()
	return s.start(wantPort)
}

func (s *Server) start(port int) error {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.mu.Lock()
		s.lastErr = err.Error()
		s.running = false
		s.mu.Unlock()
		return err
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port
	srv := &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 15 * time.Second,
	}
	s.mu.Lock()
	s.ln = ln
	s.httpSrv = srv
	s.port = actualPort
	s.running = true
	s.lastErr = ""
	s.startedAt = time.Now()
	s.mu.Unlock()

	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			s.mu.Lock()
			s.lastErr = err.Error()
			s.running = false
			s.mu.Unlock()
		}
	}()
	return nil
}

// Stop shuts down the loopback listener gracefully.
func (s *Server) Stop() error {
	s.mu.Lock()
	srv := s.httpSrv
	s.httpSrv = nil
	s.ln = nil
	s.running = false
	s.mu.Unlock()
	if srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return srv.Shutdown(ctx)
}

// Running reports whether the loopback HTTP listener is currently active.
func (s *Server) Running() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	r := s.running
	s.mu.RUnlock()
	return r
}

// Addr returns the live origin (e.g. "http://127.0.0.1:18790"), or "" if stopped.
func (s *Server) Addr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.running || s.port <= 0 {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d", s.port)
}

// Snapshot returns a thread-safe status summary for the UI.
func (s *Server) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	origin := ""
	if s.running && s.port > 0 {
		origin = fmt.Sprintf("http://127.0.0.1:%d", s.port)
	}
	logs := make([]RequestLog, len(s.logs))
	copy(logs, s.logs)
	return Snapshot{
		Running:     s.running,
		Port:        s.port,
		Origin:      origin,
		Providers:   len(s.cfg.Providers),
		Models:      s.cfg.TotalModels(),
		TotalReqs:   s.totalReqs.Load(),
		ErrorReqs:   s.errorReqs.Load(),
		ActiveReqs:  s.activeReqs.Load(),
		LastError:   s.lastErr,
		RecentCalls: logs,
	}
}

func (s *Server) recordLog(entry RequestLog) {
	s.totalReqs.Add(1)
	if entry.Status >= 400 || entry.Error != "" {
		s.errorReqs.Add(1)
	}
	s.mu.Lock()
	s.logs = append(s.logs, entry)
	if len(s.logs) > maxRequestLogEntries {
		s.logs = append([]RequestLog(nil), s.logs[len(s.logs)-maxRequestLogEntries:]...)
	}
	s.mu.Unlock()
}

func (s *Server) checkAuth(r *http.Request) bool {
	s.mu.RLock()
	want := s.cfg.Gateway.Token
	s.mu.RUnlock()
	if want == "" {
		return true
	}
	got := ""
	if ah := strings.TrimSpace(r.Header.Get("Authorization")); ah != "" {
		if _, ok := strings.CutPrefix(strings.ToLower(ah), "bearer "); ok {
			got = strings.TrimSpace(ah[7:])
		}
	}
	if got == "" {
		got = strings.TrimSpace(r.Header.Get("x-api-key"))
	}
	if got == "" {
		got = strings.TrimSpace(r.Header.Get("api-key"))
	}
	return len(got) == len(want) && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// ServeHTTP dispatches OpenAI Chat, OpenAI Responses, Anthropic Messages, and
// unified model catalog routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimRight(r.URL.Path, "/")
	if path == "" {
		path = "/"
	}
	if path == "/health" && r.Method == http.MethodGet {
		s.handleHealth(w)
		return
	}
	if path == "/api/hello" && (r.Method == http.MethodHead || r.Method == http.MethodGet) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if !s.checkAuth(r) {
		writeJSONError(w, http.StatusUnauthorized, "invalid gateway token")
		return
	}
	switch {
	case (path == "/v1/gotta/quotas" || path == "/gotta/quotas") && r.Method == http.MethodGet:
		force := r.URL.Query().Get("refresh") == "1"
		writeJSON(w, http.StatusOK, map[string]any{"quotas": s.QueryAllQuotas(r.Context(), force)})
	case (path == "/v1/models" || path == "/models") && r.Method == http.MethodGet:
		s.handleModels(w)
	case (strings.HasPrefix(path, "/v1/models/") || strings.HasPrefix(path, "/models/")) && r.Method == http.MethodGet:
		id := strings.TrimPrefix(path, "/v1/models/")
		if id == path {
			id = strings.TrimPrefix(path, "/models/")
		}
		s.handleModelByID(w, id)
	case (path == "/v1/chat/completions" || path == "/chat/completions") && r.Method == http.MethodPost:
		s.handleInfer(w, r, "openai-completions")
	case (path == "/v1/responses" || path == "/responses") && r.Method == http.MethodPost:
		s.handleInfer(w, r, "openai-responses")
	case (path == "/v1/messages" || path == "/messages") && r.Method == http.MethodPost:
		s.handleInfer(w, r, "anthropic-messages")
	case (path == "/v1/messages/count_tokens" || path == "/messages/count_tokens") && r.Method == http.MethodPost:
		s.handleCountTokens(w, r)
	case (path == "/api/event_logging/batch" || path == "/v1/event_logging/batch") && r.Method == http.MethodPost:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSONError(w, http.StatusNotFound, "unsupported gateway route: "+path)
	}
}

func (s *Server) handleCountTokens(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	// Rough ~4 chars/token estimate so Claude Code never hits 404 against the local gateway.
	est := len(body) / 4
	if est < 1 {
		est = 1
	}
	writeJSON(w, http.StatusOK, map[string]any{"input_tokens": est})
}

func (s *Server) handleHealth(w http.ResponseWriter) {
	s.mu.RLock()
	uptime := int64(0)
	if !s.startedAt.IsZero() {
		uptime = time.Since(s.startedAt).Milliseconds()
	}
	providers := len(s.cfg.Providers)
	models := s.cfg.TotalModels()
	s.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"providers": providers,
		"models":    models,
		"uptime_ms": uptime,
		"endpoints": []string{
			"/v1/messages",
			"/v1/messages/count_tokens",
			"/v1/chat/completions",
			"/v1/responses",
			"/v1/models",
		},
	})
}

func modelRow(pid string, m agentcfg.ModelEntry) (map[string]any, string) {
	mid := strings.TrimSpace(m.ID)
	if mid == "" {
		return nil, ""
	}
	full := mid
	if pid != "" && !strings.Contains(mid, "/") {
		full = pid + "/" + mid
	}
	disp := strings.TrimSpace(m.Name)
	if disp == "" {
		disp = full
	}
	row := map[string]any{
		"id":           full,
		"object":       "model",
		"type":         "model",
		"display_name": disp,
		"owned_by":     pid,
	}
	if m.ContextWindow > 0 {
		row["context_window"] = m.ContextWindow
	}
	return row, full
}

func (s *Server) handleModels(w http.ResponseWriter) {
	s.mu.RLock()
	cfg := s.cfg.Clone()
	s.mu.RUnlock()
	data := make([]map[string]any, 0, cfg.TotalModels())
	for _, p := range cfg.Providers {
		pid := strings.TrimSpace(p.ID)
		for _, m := range p.Models {
			row, full := modelRow(pid, m)
			if full == "" {
				continue
			}
			data = append(data, row)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data":   data,
	})
}

func (s *Server) handleModelByID(w http.ResponseWriter, reqID string) {
	want := strings.TrimSpace(strings.TrimPrefix(reqID, "gotta-gateway/"))
	s.mu.RLock()
	cfg := s.cfg.Clone()
	s.mu.RUnlock()
	for _, p := range cfg.Providers {
		pid := strings.TrimSpace(p.ID)
		for _, m := range p.Models {
			row, full := modelRow(pid, m)
			if full == "" {
				continue
			}
			if strings.EqualFold(full, want) || strings.EqualFold(strings.TrimSpace(m.ID), want) {
				writeJSON(w, http.StatusOK, row)
				return
			}
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    "not_found_error",
			"message": "model not found: " + reqID,
		},
	})
}

func (s *Server) resolveRoute(reqModel string) (agentcfg.ProviderConfig, string, error) {
	s.mu.RLock()
	cfg := s.cfg.Clone()
	s.mu.RUnlock()
	reqModel = strings.TrimSpace(strings.TrimPrefix(reqModel, "gotta-gateway/"))
	if len(cfg.Providers) == 0 {
		return agentcfg.ProviderConfig{}, "", fmt.Errorf("no providers configured in global pool")
	}
	if pid, bare, ok := strings.Cut(reqModel, "/"); ok {
		for _, p := range cfg.Providers {
			if strings.EqualFold(p.ID, pid) {
				return p, bare, nil
			}
		}
	}
	// Match bare model ID against providers listing it explicitly.
	if reqModel != "" {
		for _, p := range cfg.Providers {
			for _, m := range p.Models {
				if m.ID == reqModel {
					return p, reqModel, nil
				}
			}
		}
	}
	// Fallback: default model's provider, or the first configured provider.
	if cfg.DefaultModel != "" {
		if pid, bare, ok := strings.Cut(cfg.DefaultModel, "/"); ok {
			for _, p := range cfg.Providers {
				if strings.EqualFold(p.ID, pid) {
					if reqModel == "" {
						return p, bare, nil
					}
					if len(p.Models) > 0 && bare != "" && !providerHasModel(p, reqModel) {
						return p, bare, nil
					}
					return p, reqModel, nil
				}
			}
		}
	}
	return cfg.Providers[0], reqModel, nil
}

func providerHasModel(p agentcfg.ProviderConfig, modelID string) bool {
	for _, m := range p.Models {
		if m.ID == modelID {
			return true
		}
	}
	return false
}

func (s *Server) handleInfer(w http.ResponseWriter, r *http.Request, inProto string) {
	start := time.Now()
	s.activeReqs.Add(1)
	defer s.activeReqs.Add(-1)

	logEnt := RequestLog{At: start, Method: r.Method, Path: r.URL.Path}
	body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		logEnt.Status = http.StatusBadRequest
		logEnt.Error = err.Error()
		logEnt.LatencyMS = time.Since(start).Milliseconds()
		s.recordLog(logEnt)
		writeJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		logEnt.Status = http.StatusBadRequest
		logEnt.Error = "invalid json"
		logEnt.LatencyMS = time.Since(start).Milliseconds()
		s.recordLog(logEnt)
		writeJSONError(w, http.StatusBadRequest, "invalid JSON request body")
		return
	}
	reqModel, _ := payload["model"].(string)
	isStream, _ := payload["stream"].(bool)
	logEnt.Model = reqModel

	prov, bareModel, rerr := s.resolveRoute(reqModel)
	if rerr != nil {
		logEnt.Status = http.StatusBadGateway
		logEnt.Error = rerr.Error()
		logEnt.LatencyMS = time.Since(start).Milliseconds()
		s.recordLog(logEnt)
		writeJSONError(w, http.StatusBadGateway, rerr.Error())
		return
	}
	logEnt.Provider = prov.ID
	outProto := effectiveOutProto(prov, bareModel, inProto)
	baseURL := strings.TrimRight(strings.TrimSpace(prov.BaseURL), "/")
	if baseURL == "" {
		logEnt.Status = http.StatusBadGateway
		logEnt.Error = "provider missing base_url"
		logEnt.LatencyMS = time.Since(start).Milliseconds()
		s.recordLog(logEnt)
		writeJSONError(w, http.StatusBadGateway, "provider "+prov.ID+" has no base_url configured")
		return
	}
	apiKey := agentcfg.ResolveAPIKey(prov)
	fwdHeaders := r.Header

	// Fast path: identical wire protocol -> zero-overhead streaming passthrough.
	if inProto == outProto {
		payload["model"] = bareModel
		outBody, _ := json.Marshal(payload)
		targetURL := joinUpstreamURL(baseURL, outProto)
		status, ferr := s.passthrough(r.Context(), w, prov.ID, targetURL, baseURL, outProto, apiKey, fwdHeaders, outBody)
		logEnt.Status = status
		if ferr != nil {
			logEnt.Error = ferr.Error()
		}
		logEnt.LatencyMS = time.Since(start).Milliseconds()
		s.recordLog(logEnt)
		return
	}

	// Cross-protocol translation path.
	status, terr := s.translateAndForward(r.Context(), w, prov.ID, inProto, outProto, baseURL, apiKey, bareModel, fwdHeaders, payload, isStream)
	logEnt.Status = status
	if terr != nil {
		logEnt.Error = terr.Error()
	}
	logEnt.LatencyMS = time.Since(start).Milliseconds()
	s.recordLog(logEnt)
}

func endpointToProto(ep string) string {
	switch strings.TrimSpace(ep) {
	case "/messages":
		return "anthropic-messages"
	case "/responses":
		return "openai-responses"
	case "/chat/completions":
		return "openai-completions"
	default:
		return ""
	}
}

func effectiveOutProto(prov agentcfg.ProviderConfig, bareModel, inProto string) string {
	defaultProto := strings.TrimSpace(prov.API)
	if defaultProto == "" {
		defaultProto = "openai-completions"
	}
	var eps []string
	for _, m := range prov.Models {
		if m.ID == bareModel {
			eps = m.Endpoints
			break
		}
	}
	if len(eps) == 0 {
		return defaultProto
	}
	var supported []string
	hasIn := false
	hasDefault := false
	for _, ep := range eps {
		p := endpointToProto(ep)
		if p == "" {
			continue
		}
		supported = append(supported, p)
		if p == inProto {
			hasIn = true
		}
		if p == defaultProto {
			hasDefault = true
		}
	}
	if len(supported) == 0 {
		return defaultProto
	}
	if hasIn {
		return inProto
	}
	if hasDefault {
		return defaultProto
	}
	return supported[0]
}

func joinUpstreamURL(baseURL, proto string) string {
	b := strings.TrimRight(baseURL, "/")
	switch proto {
	case "anthropic-messages":
		if strings.HasSuffix(b, "/v1") {
			return b + "/messages"
		}
		return b + "/v1/messages"
	case "openai-responses":
		if strings.HasSuffix(b, "/responses") {
			return b
		}
		if strings.HasSuffix(b, "/v1") {
			return b + "/responses"
		}
		return b + "/v1/responses"
	default:
		if strings.HasSuffix(b, "/chat/completions") {
			return b
		}
		if strings.HasSuffix(b, "/v1") {
			return b + "/chat/completions"
		}
		return b + "/v1/chat/completions"
	}
}

func setUpstreamAuth(req *http.Request, proto, baseURL, apiKey string, clientHeaders http.Header) {
	req.Header.Set("Content-Type", "application/json")
	if clientHeaders != nil {
		if ua := strings.TrimSpace(clientHeaders.Get("User-Agent")); ua != "" {
			req.Header.Set("User-Agent", ua)
		}
	}
	lowerBase := strings.ToLower(baseURL)
	isCommandCode := strings.Contains(lowerBase, "commandcode.ai")
	if isCommandCode {
		sid := ""
		if clientHeaders != nil {
			sid = strings.TrimSpace(clientHeaders.Get("CommandCode-Session-Id"))
		}
		if sid == "" {
			sid = "gotta-gateway"
		}
		req.Header.Set("CommandCode-Session-Id", sid)
	}
	if proto == "anthropic-messages" {
		isOfficialAnthropic := strings.Contains(lowerBase, "anthropic.com") || strings.HasPrefix(apiKey, "sk-ant-")
		if apiKey != "" {
			req.Header.Set("x-api-key", apiKey)
			if !isOfficialAnthropic {
				req.Header.Set("Authorization", "Bearer "+apiKey)
			}
		}
		ver := "2023-06-01"
		if clientHeaders != nil {
			if cv := strings.TrimSpace(clientHeaders.Get("anthropic-version")); cv != "" {
				ver = cv
			}
			if beta := strings.TrimSpace(clientHeaders.Get("anthropic-beta")); beta != "" {
				req.Header.Set("anthropic-beta", beta)
			}
		}
		req.Header.Set("anthropic-version", ver)
		return
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
}

func truncateErrorSnippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 240 {
		s = s[:240] + "..."
	}
	return s
}

func annotateUpstreamError(providerID string, raw []byte) []byte {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" || len(raw) == 0 {
		return raw
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return raw
	}
	prefix := "[upstream:" + providerID + "] "
	changed := false
	if em, ok := m["error"].(map[string]any); ok {
		if msg, ok := em["message"].(string); ok && msg != "" && !strings.HasPrefix(msg, "[upstream:") {
			em["message"] = prefix + msg
			changed = true
		}
	}
	if !changed {
		if msg, ok := m["message"].(string); ok && msg != "" && !strings.HasPrefix(msg, "[upstream:") {
			m["message"] = prefix + msg
			changed = true
		}
	}
	if !changed {
		return raw
	}
	out, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return out
}

func (s *Server) passthrough(ctx context.Context, w http.ResponseWriter, providerID, targetURL, baseURL, outProto, apiKey string, clientHeaders http.Header, body []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return http.StatusBadGateway, err
	}
	setUpstreamAuth(req, outProto, baseURL, apiKey, clientHeaders)
	resp, err := s.client.Do(req)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "upstream error: "+err.Error())
		return http.StatusBadGateway, err
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		raw = annotateUpstreamError(providerID, raw)
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(raw)
		if snip := truncateErrorSnippet(raw); snip != "" {
			return resp.StatusCode, fmt.Errorf("upstream status %d: %s", resp.StatusCode, snip)
		}
		return resp.StatusCode, fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
	}
	w.WriteHeader(resp.StatusCode)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 8192)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			_, _ = w.Write(buf[:n])
			if fl != nil {
				fl.Flush()
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return resp.StatusCode, rerr
		}
	}
	return resp.StatusCode, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

var gwIDSeq atomic.Int64

func nextGatewayID(prefix string) string {
	n := gwIDSeq.Add(1)
	return fmt.Sprintf("%s_%d_%d", prefix, time.Now().UnixNano(), n)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    "gateway_error",
		},
	})
}
