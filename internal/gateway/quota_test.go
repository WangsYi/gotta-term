package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gotta/internal/agentcfg"
)

func TestDetectQuotaAdapter(t *testing.T) {
	cases := []struct {
		pr   agentcfg.ProviderConfig
		want string
	}{
		{agentcfg.ProviderConfig{ID: "kimi-code-plan-cn", BaseURL: "https://api.kimi.com/coding/v1"}, "kimi-coding"},
		{agentcfg.ProviderConfig{ID: "kimi-code", BaseURL: "https://api.kimi.ai/coding/v1"}, "kimi-coding"},
		{agentcfg.ProviderConfig{ID: "commandcode", BaseURL: "https://api.commandcode.ai/provider/v1"}, "commandcode"},
		{agentcfg.ProviderConfig{ID: "deepseek", BaseURL: "https://api.deepseek.com/v1"}, "deepseek"},
		{agentcfg.ProviderConfig{ID: "moonshotai-cn", BaseURL: "https://api.moonshot.cn/v1"}, "moonshot"},
		{agentcfg.ProviderConfig{ID: "openrouter", BaseURL: "https://openrouter.ai/api/v1"}, "openrouter"},
		{agentcfg.ProviderConfig{ID: "siliconflow-cn", BaseURL: "https://api.siliconflow.cn/v1"}, "siliconflow"},
		{agentcfg.ProviderConfig{ID: "minimax", BaseURL: "https://api.minimaxi.com/v1"}, "minimax-coding"},
		{agentcfg.ProviderConfig{ID: "zhipu", BaseURL: "https://api.z.ai/api/paas/v4"}, "zhipu-coding"},
		{agentcfg.ProviderConfig{ID: "my-relay", BaseURL: "https://relay.example.com/v1"}, "relay-auto"},
		{agentcfg.ProviderConfig{ID: "openai", BaseURL: "https://api.openai.com/v1"}, ""},
		{agentcfg.ProviderConfig{ID: "anthropic", BaseURL: "https://api.anthropic.com"}, ""},
		{agentcfg.ProviderConfig{ID: "empty"}, ""},
	}
	for _, tc := range cases {
		if got := DetectQuotaAdapter(tc.pr); got != tc.want {
			t.Errorf("DetectQuotaAdapter(%+v) = %q, want %q", tc.pr, got, tc.want)
		}
	}
}

func TestQuotaAdapters(t *testing.T) {
	ctx := context.Background()

	t.Run("kimi-coding", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/coding/v1/usages" {
				t.Errorf("unexpected path %q", r.URL.Path)
			}
			if r.Header.Get("User-Agent") != "KimiCLI/1.3" {
				t.Errorf("unexpected UA %q", r.Header.Get("User-Agent"))
			}
			_, _ = io.WriteString(w, `{
				"user":{"membership":{"level":"LEVEL_ADVANCED"}},
				"usage":{"limit":"100","remaining":"80","resetTime":"2027-01-06T00:00:00Z"},
				"limits":[{"window":{"duration":300,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"limit":"100","used":"25","remaining":"75","resetTime":"2027-01-01T05:00:00Z"}}]
			}`)
		}))
		defer srv.Close()
		q := QueryProviderQuotaWithClient(ctx, srv.Client(), agentcfg.ProviderConfig{
			ID: "kimi-code-plan-cn", BaseURL: srv.URL + "/coding/v1", APIKey: "sk-kimi",
		})
		if !q.Supported || !q.Available || q.Error != "" || q.Plan != "LEVEL_ADVANCED" {
			t.Fatalf("unexpected kimi quota: %+v", q)
		}
		if len(q.Windows) != 2 || q.Windows[0].Label != "5h" || q.Windows[0].UsedPercent != 25 || q.Windows[1].Label != "Weekly" || q.Windows[1].UsedPercent != 20 {
			t.Fatalf("unexpected kimi windows: %+v", q.Windows)
		}
	})

	t.Run("commandcode", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/alpha/billing/credits" || r.Header.Get("x-api-key") != "cc-key" || r.Header.Get("Authorization") != "Bearer cc-key" {
				t.Errorf("unexpected request: path=%q auth=%q x-api-key=%q", r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("x-api-key"))
			}
			_, _ = io.WriteString(w, `{
				"credits":{"monthlyCredits":66.5,"purchasedCredits":1.5,"freeCredits":0.25},
				"windowLimits":{
					"fiveHour":{"used":2.5,"cap":10,"exceeded":false,"resetAt":1800000000000},
					"weekly":{"used":5,"cap":40,"exceeded":false,"resetAt":1800500000000}
				}
			}`)
		}))
		defer srv.Close()
		q := QueryProviderQuotaWithClient(ctx, srv.Client(), agentcfg.ProviderConfig{
			ID: "commandcode", BaseURL: srv.URL + "/provider/v1", APIKey: "cc-key",
		})
		if !q.Supported || !q.Available || q.Balance == nil || *q.Balance != 68.25 || q.Summary != "68.25 cr" {
			t.Fatalf("unexpected commandcode quota: %+v", q)
		}
		if len(q.Windows) != 2 || q.Windows[0].Label != "5h" || q.Windows[0].UsedPercent != 25 || q.Windows[1].Label != "Weekly" {
			t.Fatalf("unexpected commandcode windows: %+v", q.Windows)
		}
	})

	t.Run("deepseek", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"110.50"}]}`)
		}))
		defer srv.Close()
		q := QueryProviderQuotaWithClient(ctx, srv.Client(), agentcfg.ProviderConfig{
			ID: "deepseek", BaseURL: srv.URL, APIKey: "sk-ds",
		})
		if !q.Supported || !q.Available || q.Summary != "¥110.50" {
			t.Fatalf("unexpected deepseek quota: %+v", q)
		}
	})

	t.Run("moonshot", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"data":{"available_balance":42.1,"cash_balance":42.1}}`)
		}))
		defer srv.Close()
		q := QueryProviderQuotaWithClient(ctx, srv.Client(), agentcfg.ProviderConfig{
			ID: "moonshotai-cn", BaseURL: srv.URL, APIKey: "sk-ms",
		})
		if !q.Supported || !q.Available || q.Balance == nil || *q.Balance != 42.1 {
			t.Fatalf("unexpected moonshot quota: %+v", q)
		}
	})

	t.Run("openrouter", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/key":
				_, _ = io.WriteString(w, `{"data":{"limit":100,"limit_remaining":74.5,"usage":25.5,"limit_reset":"monthly","disabled":false}}`)
			case "/api/v1/credits":
				http.Error(w, "forbidden", http.StatusForbidden)
			}
		}))
		defer srv.Close()
		q := QueryProviderQuotaWithClient(ctx, srv.Client(), agentcfg.ProviderConfig{
			ID: "openrouter", BaseURL: srv.URL + "/api/v1", APIKey: "sk-or",
		})
		if !q.Supported || !q.Available || q.Balance == nil || *q.Balance != 74.5 || q.Summary != "$74.50" {
			t.Fatalf("unexpected openrouter quota: %+v", q)
		}
		if len(q.Windows) != 1 || q.Windows[0].Label != "Monthly" {
			t.Fatalf("unexpected openrouter windows: %+v", q.Windows)
		}
	})

	t.Run("siliconflow", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"code":20000,"status":true,"data":{"totalBalance":"88.88","balance":"0.88"}}`)
		}))
		defer srv.Close()
		q := QueryProviderQuotaWithClient(ctx, srv.Client(), agentcfg.ProviderConfig{
			ID: "siliconflow-cn", BaseURL: srv.URL + "/v1", APIKey: "sk-sf",
		})
		if !q.Supported || !q.Available || q.Balance == nil || *q.Balance != 88.88 {
			t.Fatalf("unexpected siliconflow quota: %+v", q)
		}
	})

	t.Run("minimax-coding-fallback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/api/openplatform/coding_plan/remains" {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, `{"data":{"plan_name":"Token Plan Plus","remains":[{"model_family":"default","window_type":"5h","limit":1000,"current_interval_usage_count":250}]}}`)
		}))
		defer srv.Close()
		q := QueryProviderQuotaWithClient(ctx, srv.Client(), agentcfg.ProviderConfig{
			ID: "minimax", BaseURL: srv.URL + "/v1", APIKey: "sk-mm",
		})
		if !q.Supported || !q.Available || q.Plan != "Token Plan Plus" || len(q.Windows) != 1 || q.Windows[0].UsedPercent != 25 {
			t.Fatalf("unexpected minimax quota: %+v", q)
		}
	})

	t.Run("zhipu-coding", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"data":{"limits":[{"rawType":"TOKENS_LIMIT","percentage":40,"currentValue":400,"limitValue":1000,"timeLimit":{"windowType":"ROLLING_5H","resetTime":"2027-01-01T08:00:00Z"}}]}}`)
		}))
		defer srv.Close()
		q := QueryProviderQuotaWithClient(ctx, srv.Client(), agentcfg.ProviderConfig{
			ID: "zhipu-coding", BaseURL: srv.URL, APIKey: "sk-zp",
		})
		if !q.Supported || !q.Available || len(q.Windows) != 1 || q.Windows[0].Label != "5h" || q.Windows[0].UsedPercent != 40 {
			t.Fatalf("unexpected zhipu quota: %+v", q)
		}
	})

	t.Run("relay-newapi", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/usage/token" {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, `{"code":true,"data":{"total_granted":5000000,"total_used":1000000,"total_available":4000000,"unlimited_quota":false}}`)
		}))
		defer srv.Close()
		q := QueryProviderQuotaWithClient(ctx, srv.Client(), agentcfg.ProviderConfig{
			ID: "my-relay", BaseURL: srv.URL + "/v1", APIKey: "sk-relay",
		})
		if !q.Supported || q.Adapter != "new-api" || q.Balance == nil || *q.Balance != 8 || q.Summary != "$8.00" {
			t.Fatalf("unexpected new-api quota: %+v", q)
		}
	})

	t.Run("relay-openai-billing", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/dashboard/billing/subscription":
				_, _ = io.WriteString(w, `{"hard_limit_usd":50}`)
			case "/v1/dashboard/billing/usage":
				_, _ = io.WriteString(w, `{"total_usage":1250}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		q := QueryProviderQuotaWithClient(ctx, srv.Client(), agentcfg.ProviderConfig{
			ID: "my-oai-relay", BaseURL: srv.URL + "/v1", APIKey: "sk-oai",
		})
		if !q.Supported || q.Adapter != "openai-billing" || q.Balance == nil || *q.Balance != 37.5 || q.Summary != "$37.50" {
			t.Fatalf("unexpected openai-billing quota: %+v", q)
		}
	})

	t.Run("relay-unsupported-quiet", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		defer srv.Close()
		q := QueryProviderQuotaWithClient(ctx, srv.Client(), agentcfg.ProviderConfig{
			ID: "custom", BaseURL: srv.URL + "/v1", APIKey: "sk-custom",
		})
		if q.Supported || q.Error != "" {
			t.Fatalf("expected unsupported quiet result, got %+v", q)
		}
	})
}

func TestGatewayQuotasEndpointAndCaching(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, `{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"12.34"}]}`)
	}))
	defer up.Close()

	pool := &agentcfg.PoolConfig{
		Gateway: agentcfg.GatewaySettings{Enabled: false, Token: "gw-secret-tok"},
		Providers: []agentcfg.ProviderConfig{
			{ID: "deepseek", Name: "DeepSeek", BaseURL: up.URL, APIKey: "sk-up"},
		},
	}
	srv := New(pool)

	// Unauthorized request rejected.
	reqUnauth := httptest.NewRequest(http.MethodGet, "/v1/gotta/quotas", nil)
	recUnauth := httptest.NewRecorder()
	srv.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", recUnauth.Code)
	}

	// First authorized call queries upstream.
	req := httptest.NewRequest(http.MethodGet, "/v1/gotta/quotas", nil)
	req.Header.Set("Authorization", "Bearer gw-secret-tok")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Quotas []ProviderQuota `json:"quotas"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Quotas) != 1 || payload.Quotas[0].Summary != "$12.34" || hits.Load() != 1 {
		t.Fatalf("unexpected payload=%+v hits=%d", payload, hits.Load())
	}

	// Second call reuses cache.
	rec2 := httptest.NewRecorder()
	srv.ServeHTTP(rec2, req)
	if hits.Load() != 1 {
		t.Fatalf("expected cache hit (hits=1), got %d", hits.Load())
	}

	// refresh=1 bypasses cache.
	reqRef := httptest.NewRequest(http.MethodGet, "/v1/gotta/quotas?refresh=1", nil)
	reqRef.Header.Set("Authorization", "Bearer gw-secret-tok")
	rec3 := httptest.NewRecorder()
	srv.ServeHTTP(rec3, reqRef)
	if hits.Load() != 2 || !strings.Contains(rec3.Body.String(), "$12.34") {
		t.Fatalf("expected refresh to hit upstream (hits=2), got %d", hits.Load())
	}
}
