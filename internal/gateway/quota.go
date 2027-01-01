package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"gotta/internal/agentcfg"
)

const (
	quotaCacheTTL     = 60 * time.Second
	quotaQueryTimeout = 8 * time.Second
	quotaMaxBodyBytes = 1 << 20
	oneAPIQuotaPerUSD = 500000.0
)

// QuotaWindow represents one rolling/periodic quota bucket (e.g. 5h, Weekly, Monthly).
type QuotaWindow struct {
	Label       string    `json:"label"`
	Used        float64   `json:"used"`
	Limit       float64   `json:"limit"`
	Remaining   float64   `json:"remaining"`
	UsedPercent float64   `json:"used_percent"`
	Unit        string    `json:"unit,omitempty"`
	ResetAt     time.Time `json:"reset_at,omitempty"`
	Exceeded    bool      `json:"exceeded,omitempty"`
}

// ProviderQuota is a normalized, secret-free quota/balance snapshot for one pool provider.
type ProviderQuota struct {
	ProviderID   string        `json:"provider_id"`
	ProviderName string        `json:"provider_name,omitempty"`
	Adapter      string        `json:"adapter,omitempty"`
	Supported    bool          `json:"supported"`
	Available    bool          `json:"available"`
	Plan         string        `json:"plan,omitempty"`
	Balance      *float64      `json:"balance,omitempty"`
	TotalLimit   *float64      `json:"total_limit,omitempty"`
	TotalUsed    *float64      `json:"total_used,omitempty"`
	Currency     string        `json:"currency,omitempty"`
	Unlimited    bool          `json:"unlimited,omitempty"`
	Summary      string        `json:"summary,omitempty"`
	Windows      []QuotaWindow `json:"windows,omitempty"`
	FetchedAt    time.Time     `json:"fetched_at"`
	Error        string        `json:"error,omitempty"`
}

var unsupportedDirectHosts = map[string]bool{
	"api.openai.com":                    true,
	"api.anthropic.com":                 true,
	"generativelanguage.googleapis.com": true,
	"api.groq.com":                      true,
	"api.mistral.ai":                    true,
	"api.cohere.com":                    true,
	"api.together.xyz":                  true,
	"api.fireworks.ai":                  true,
	"api.perplexity.ai":                 true,
	"dashscope.aliyuncs.com":            true,
	"ark.cn-beijing.volces.com":         true,
	"api.x.ai":                          true,
	"api.cerebras.ai":                   true,
	"api.sambanova.ai":                  true,
}

// DetectQuotaAdapter selects the quota-query adapter for pr based on its
// BaseURL host/path and provider ID. Returns "" when a provider is known to
// have no API-key quota/balance endpoint.
func DetectQuotaAdapter(pr agentcfg.ProviderConfig) string {
	base := strings.TrimSpace(pr.BaseURL)
	id := strings.ToLower(strings.TrimSpace(pr.ID))
	var host, path string
	if base != "" {
		if u, err := url.Parse(base); err == nil {
			host = strings.ToLower(u.Hostname())
			path = strings.ToLower(u.Path)
		}
	}
	idLocal := host == "" || host == "127.0.0.1" || host == "localhost"
	switch {
	case (strings.Contains(host, "api.kimi.com") || strings.Contains(host, "api.kimi.ai")) && strings.Contains(path, "/coding"):
		return "kimi-coding"
	case strings.Contains(id, "kimi-code") || strings.Contains(id, "kimi-for-coding"):
		return "kimi-coding"
	case strings.Contains(host, "commandcode.ai") || strings.Contains(id, "commandcode"):
		return "commandcode"
	case strings.Contains(host, "api.deepseek.com") || (idLocal && id == "deepseek"):
		return "deepseek"
	case strings.Contains(host, "api.moonshot.cn") || strings.Contains(host, "api.moonshot.ai") || (idLocal && strings.HasPrefix(id, "moonshot")):
		return "moonshot"
	case strings.Contains(host, "openrouter.ai") || (idLocal && id == "openrouter"):
		return "openrouter"
	case strings.Contains(host, "siliconflow.cn") || strings.Contains(host, "siliconflow.com") || (idLocal && strings.Contains(id, "siliconflow")):
		return "siliconflow"
	case strings.Contains(host, "minimaxi.com") || strings.Contains(host, "minimax.io") || (idLocal && strings.HasPrefix(id, "minimax")):
		return "minimax-coding"
	case strings.Contains(host, "api.z.ai") || strings.Contains(host, "open.bigmodel.cn") || (idLocal && (strings.Contains(id, "zhipu") || strings.Contains(id, "bigmodel") || id == "glm" || id == "zai")):
		return "zhipu-coding"
	}
	if base == "" {
		return ""
	}
	if unsupportedDirectHosts[host] {
		return ""
	}
	return "relay-auto"
}

// FormatQuotaAmount renders a monetary or credit balance cleanly.
func FormatQuotaAmount(val float64, currency string) string {
	cur := strings.ToUpper(strings.TrimSpace(currency))
	switch cur {
	case "CNY", "RMB":
		return fmt.Sprintf("¥%.2f", val)
	case "USD":
		return fmt.Sprintf("$%.2f", val)
	case "CREDITS":
		return fmt.Sprintf("%.2f cr", val)
	case "":
		return fmt.Sprintf("%.2f", val)
	default:
		return fmt.Sprintf("%.2f %s", val, cur)
	}
}

func providerDisplayName(pr agentcfg.ProviderConfig) string {
	if n := strings.TrimSpace(pr.Name); n != "" {
		return n
	}
	return strings.TrimSpace(pr.ID)
}

func quotaOrigin(baseURL string) string {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(raw, "/")
	}
	return u.Scheme + "://" + u.Host
}

func defaultQuotaBase(adapter string, pr agentcfg.ProviderConfig) string {
	if o := quotaOrigin(pr.BaseURL); o != "" {
		return o
	}
	switch adapter {
	case "kimi-coding":
		return "https://api.kimi.com"
	case "commandcode":
		return "https://api.commandcode.ai"
	case "deepseek":
		return "https://api.deepseek.com"
	case "moonshot":
		return "https://api.moonshot.cn"
	case "openrouter":
		return "https://openrouter.ai"
	case "siliconflow":
		return "https://api.siliconflow.cn"
	case "minimax-coding":
		return "https://api.minimax.io"
	case "zhipu-coding":
		return "https://api.z.ai"
	default:
		return ""
	}
}

func ptrFloat(v float64) *float64 { return &v }

func flexFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, false
		}
		return x, true
	case json.Number:
		f, err := x.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	default:
		return 0, false
	}
}

func parseFlexTime(v any) time.Time {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return time.Time{}
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t
			}
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 {
			return epochToTime(f)
		}
	case float64:
		if x > 0 {
			return epochToTime(x)
		}
	case int64:
		if x > 0 {
			return epochToTime(float64(x))
		}
	case json.Number:
		if f, err := x.Float64(); err == nil && f > 0 {
			return epochToTime(f)
		}
	}
	return time.Time{}
}

func epochToTime(v float64) time.Time {
	if v > 1e12 {
		return time.UnixMilli(int64(v))
	}
	if v > 1e9 {
		return time.Unix(int64(v), 0)
	}
	return time.Time{}
}

func clampPct(p float64) float64 {
	if math.IsNaN(p) || math.IsInf(p, 0) {
		return 0
	}
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func asString(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func doQuotaGET(ctx context.Context, client *http.Client, endpoint, apiKey string, extraHeaders map[string]string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Gotta/0.2")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, quotaMaxBodyBytes))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

func shortQuotaHTTPError(status int, body []byte) string {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err == nil {
		if em := asMap(parsed["error"]); em != nil {
			if msg := asString(em["message"]); msg != "" {
				return fmt.Sprintf("HTTP %d: %s", status, truncErr(msg, 100))
			}
		}
		if msg := asString(parsed["message"]); msg != "" {
			return fmt.Sprintf("HTTP %d: %s", status, truncErr(msg, 100))
		}
		if msg := asString(parsed["msg"]); msg != "" {
			return fmt.Sprintf("HTTP %d: %s", status, truncErr(msg, 100))
		}
	}
	return fmt.Sprintf("HTTP %d", status)
}

func truncErr(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// QueryProviderQuotaWithClient queries a single provider's balance/quota using client.
// API keys and sensitive user identifiers are never stored in the returned snapshot.
func QueryProviderQuotaWithClient(ctx context.Context, client *http.Client, pr agentcfg.ProviderConfig) ProviderQuota {
	if client == nil {
		client = &http.Client{Timeout: quotaQueryTimeout}
	}
	q := ProviderQuota{
		ProviderID:   strings.TrimSpace(pr.ID),
		ProviderName: providerDisplayName(pr),
		Adapter:      DetectQuotaAdapter(pr),
		FetchedAt:    time.Now(),
	}
	if q.Adapter == "" {
		return q
	}
	key := agentcfg.ResolveAPIKey(pr)
	if key == "" {
		if q.Adapter == "relay-auto" {
			return q
		}
		q.Supported = true
		q.Error = "API key not set"
		return q
	}
	origin := defaultQuotaBase(q.Adapter, pr)
	if origin == "" {
		return q
	}
	qctx, cancel := context.WithTimeout(ctx, quotaQueryTimeout)
	defer cancel()

	switch q.Adapter {
	case "kimi-coding":
		q.Supported = true
		return queryKimiCodingQuota(qctx, client, origin, key, q)
	case "commandcode":
		q.Supported = true
		return queryCommandCodeQuota(qctx, client, origin, key, q)
	case "deepseek":
		q.Supported = true
		return queryDeepSeekQuota(qctx, client, origin, key, q)
	case "moonshot":
		q.Supported = true
		return queryMoonshotQuota(qctx, client, origin, key, q)
	case "openrouter":
		q.Supported = true
		return queryOpenRouterQuota(qctx, client, origin, key, q)
	case "siliconflow":
		q.Supported = true
		return querySiliconFlowQuota(qctx, client, origin, key, q)
	case "minimax-coding":
		q.Supported = true
		return queryMiniMaxCodingQuota(qctx, client, origin, key, q)
	case "zhipu-coding":
		q.Supported = true
		return queryZhipuCodingQuota(qctx, client, origin, key, q)
	case "relay-auto":
		return queryRelayAutoQuota(qctx, client, origin, key, q)
	default:
		return q
	}
}

func makeWindow(label string, used, limit, remaining float64, unit string, resetAt time.Time, exceeded bool) QuotaWindow {
	if limit > 0 {
		if remaining == 0 && used > 0 && used <= limit {
			remaining = limit - used
		} else if used == 0 && remaining > 0 && remaining <= limit {
			used = limit - remaining
		}
	}
	pct := 0.0
	if limit > 0 {
		pct = clampPct((used / limit) * 100)
	}
	return QuotaWindow{
		Label:       label,
		Used:        used,
		Limit:       limit,
		Remaining:   math.Max(0, remaining),
		UsedPercent: pct,
		Unit:        unit,
		ResetAt:     resetAt,
		Exceeded:    exceeded || (limit > 0 && remaining <= 0 && used >= limit),
	}
}

func formatKimiWindowLabel(dur float64, unit string) string {
	u := strings.ToUpper(strings.TrimSpace(unit))
	switch {
	case strings.Contains(u, "MINUTE") && dur > 0:
		if int(dur)%60 == 0 {
			return fmt.Sprintf("%dh", int(dur)/60)
		}
		return fmt.Sprintf("%dm", int(dur))
	case strings.Contains(u, "HOUR") && dur > 0:
		return fmt.Sprintf("%dh", int(dur))
	case strings.Contains(u, "DAY") && dur > 0:
		if int(dur) == 7 {
			return "Weekly"
		}
		return fmt.Sprintf("%dd", int(dur))
	default:
		return "Window"
	}
}

func queryKimiCodingQuota(ctx context.Context, client *http.Client, origin, key string, q ProviderQuota) ProviderQuota {
	status, body, err := doQuotaGET(ctx, client, origin+"/coding/v1/usages", key, map[string]string{
		"User-Agent": "KimiCLI/1.3",
	})
	if err != nil {
		q.Error = truncErr(err.Error(), 120)
		return q
	}
	if status >= 400 {
		q.Error = shortQuotaHTTPError(status, body)
		return q
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		q.Error = "invalid quota JSON"
		return q
	}
	if usr := asMap(root["user"]); usr != nil {
		if mem := asMap(usr["membership"]); mem != nil {
			q.Plan = asString(mem["level"])
		}
	}
	for _, raw := range asSlice(root["limits"]) {
		lm := asMap(raw)
		win := asMap(lm["window"])
		det := asMap(lm["detail"])
		if det == nil {
			continue
		}
		dur, _ := flexFloat(win["duration"])
		lbl := formatKimiWindowLabel(dur, asString(win["timeUnit"]))
		lim, _ := flexFloat(det["limit"])
		rem, hasRem := flexFloat(det["remaining"])
		used, hasUsed := flexFloat(det["used"])
		if !hasRem && hasUsed && lim > 0 {
			rem = lim - used
		}
		if !hasUsed && hasRem && lim > 0 {
			used = lim - rem
		}
		q.Windows = append(q.Windows, makeWindow(lbl, used, lim, rem, "%", parseFlexTime(det["resetTime"]), false))
	}
	if u := asMap(root["usage"]); u != nil {
		lim, _ := flexFloat(u["limit"])
		rem, hasRem := flexFloat(u["remaining"])
		used, hasUsed := flexFloat(u["used"])
		if !hasRem && hasUsed && lim > 0 {
			rem = lim - used
		}
		if !hasUsed && hasRem && lim > 0 {
			used = lim - rem
		}
		if lim > 0 {
			q.Windows = append(q.Windows, makeWindow("Weekly", used, lim, rem, "%", parseFlexTime(u["resetTime"]), false))
		}
	}
	q.Available = true
	if len(q.Windows) > 0 {
		var parts []string
		for _, w := range q.Windows {
			remPct := clampPct(100 - w.UsedPercent)
			parts = append(parts, fmt.Sprintf("%s %.0f%%", w.Label, remPct))
			if w.Exceeded {
				q.Available = false
			}
		}
		q.Summary = strings.Join(parts, " · ")
	}
	return q
}

func queryCommandCodeQuota(ctx context.Context, client *http.Client, origin, key string, q ProviderQuota) ProviderQuota {
	status, body, err := doQuotaGET(ctx, client, origin+"/alpha/billing/credits", key, map[string]string{
		"x-api-key": key,
	})
	if err != nil {
		q.Error = truncErr(err.Error(), 120)
		return q
	}
	if status >= 400 {
		q.Error = shortQuotaHTTPError(status, body)
		return q
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		q.Error = "invalid quota JSON"
		return q
	}
	credits := asMap(root["credits"])
	if credits == nil {
		q.Error = "missing credits payload"
		return q
	}
	monthly, _ := flexFloat(credits["monthlyCredits"])
	purchased, _ := flexFloat(credits["purchasedCredits"])
	free, _ := flexFloat(credits["freeCredits"])
	totalBal := monthly + purchased + free
	q.Balance = ptrFloat(totalBal)
	q.Currency = "credits"
	q.Available = totalBal > 0
	q.Summary = FormatQuotaAmount(totalBal, q.Currency)

	if wl := asMap(root["windowLimits"]); wl != nil {
		addCCWindow := func(label string, m map[string]any) {
			if m == nil {
				return
			}
			used, _ := flexFloat(m["used"])
			capVal, _ := flexFloat(m["cap"])
			exc, _ := m["exceeded"].(bool)
			rem := math.Max(0, capVal-used)
			q.Windows = append(q.Windows, makeWindow(label, used, capVal, rem, "credits", parseFlexTime(m["resetAt"]), exc))
			if exc {
				q.Available = false
			}
		}
		addCCWindow("5h", asMap(wl["fiveHour"]))
		addCCWindow("Weekly", asMap(wl["weekly"]))
	}
	return q
}

func queryDeepSeekQuota(ctx context.Context, client *http.Client, origin, key string, q ProviderQuota) ProviderQuota {
	status, body, err := doQuotaGET(ctx, client, origin+"/user/balance", key, nil)
	if err != nil {
		q.Error = truncErr(err.Error(), 120)
		return q
	}
	if status >= 400 {
		q.Error = shortQuotaHTTPError(status, body)
		return q
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		q.Error = "invalid quota JSON"
		return q
	}
	avail, _ := root["is_available"].(bool)
	q.Available = avail
	infos := asSlice(root["balance_infos"])
	var picked map[string]any
	for _, raw := range infos {
		m := asMap(raw)
		if m == nil {
			continue
		}
		if picked == nil {
			picked = m
		}
		if tb, ok := flexFloat(m["total_balance"]); ok && tb > 0 {
			picked = m
			break
		}
	}
	if picked != nil {
		bal, _ := flexFloat(picked["total_balance"])
		cur := asString(picked["currency"])
		if cur == "" {
			cur = "USD"
		}
		q.Balance = ptrFloat(bal)
		q.Currency = cur
		q.Summary = FormatQuotaAmount(bal, cur)
	}
	return q
}

func queryMoonshotQuota(ctx context.Context, client *http.Client, origin, key string, q ProviderQuota) ProviderQuota {
	status, body, err := doQuotaGET(ctx, client, origin+"/v1/users/me/balance", key, nil)
	if err != nil {
		q.Error = truncErr(err.Error(), 120)
		return q
	}
	if status >= 400 {
		q.Error = shortQuotaHTTPError(status, body)
		return q
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		q.Error = "invalid quota JSON"
		return q
	}
	data := asMap(root["data"])
	if data == nil {
		data = root
	}
	bal, ok := flexFloat(data["available_balance"])
	if !ok {
		bal, _ = flexFloat(data["cash_balance"])
	}
	cur := "CNY"
	if strings.Contains(strings.ToLower(origin), ".ai") {
		cur = "USD"
	}
	q.Balance = ptrFloat(bal)
	q.Currency = cur
	q.Available = bal > 0
	q.Summary = FormatQuotaAmount(bal, cur)
	return q
}

func queryOpenRouterQuota(ctx context.Context, client *http.Client, origin, key string, q ProviderQuota) ProviderQuota {
	status, body, err := doQuotaGET(ctx, client, origin+"/api/v1/key", key, nil)
	if err != nil {
		q.Error = truncErr(err.Error(), 120)
		return q
	}
	if status >= 400 {
		q.Error = shortQuotaHTTPError(status, body)
		return q
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		q.Error = "invalid quota JSON"
		return q
	}
	data := asMap(root["data"])
	if data == nil {
		data = root
	}
	q.Currency = "USD"
	disabled, _ := data["disabled"].(bool)
	q.Available = !disabled

	usage, hasUsage := flexFloat(data["usage"])
	limit, hasLimit := flexFloat(data["limit"])
	rem, hasRem := flexFloat(data["limit_remaining"])
	if hasUsage {
		q.TotalUsed = ptrFloat(usage)
	}
	if hasLimit && limit > 0 {
		q.TotalLimit = ptrFloat(limit)
		if !hasRem {
			rem = math.Max(0, limit-usage)
		}
		q.Balance = ptrFloat(rem)
		label := "Limit"
		if lr := strings.ToLower(asString(data["limit_reset"])); lr != "" {
			switch lr {
			case "daily":
				label = "Daily"
			case "weekly":
				label = "Weekly"
			case "monthly":
				label = "Monthly"
			}
		}
		q.Windows = append(q.Windows, makeWindow(label, usage, limit, rem, "USD", time.Time{}, false))
	} else {
		q.Unlimited = true
	}

	// Best-effort account-wide credits check (requires management/admin key).
	if cStatus, cBody, cErr := doQuotaGET(ctx, client, origin+"/api/v1/credits", key, nil); cErr == nil && cStatus == http.StatusOK {
		var cRoot map[string]any
		if json.Unmarshal(cBody, &cRoot) == nil {
			cd := asMap(cRoot["data"])
			if cd == nil {
				cd = cRoot
			}
			totalCredits, okC := flexFloat(cd["total_credits"])
			totalUsage, okU := flexFloat(cd["total_usage"])
			if okC {
				q.Unlimited = false
				q.TotalLimit = ptrFloat(totalCredits)
				if okU {
					q.TotalUsed = ptrFloat(totalUsage)
					q.Balance = ptrFloat(math.Max(0, totalCredits-totalUsage))
				} else {
					q.Balance = ptrFloat(totalCredits)
				}
			}
		}
	}

	switch {
	case q.Balance != nil:
		q.Summary = FormatQuotaAmount(*q.Balance, "USD")
	case q.TotalUsed != nil:
		q.Summary = "Used " + FormatQuotaAmount(*q.TotalUsed, "USD")
	}
	return q
}

func querySiliconFlowQuota(ctx context.Context, client *http.Client, origin, key string, q ProviderQuota) ProviderQuota {
	status, body, err := doQuotaGET(ctx, client, origin+"/v1/user/info", key, nil)
	if err != nil {
		q.Error = truncErr(err.Error(), 120)
		return q
	}
	if status >= 400 {
		q.Error = shortQuotaHTTPError(status, body)
		return q
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		q.Error = "invalid quota JSON"
		return q
	}
	data := asMap(root["data"])
	if data == nil {
		data = root
	}
	bal, ok := flexFloat(data["totalBalance"])
	if !ok {
		bal, _ = flexFloat(data["balance"])
	}
	cur := "USD"
	if strings.Contains(strings.ToLower(origin), ".cn") {
		cur = "CNY"
	}
	q.Balance = ptrFloat(bal)
	q.Currency = cur
	q.Available = bal > 0
	q.Summary = FormatQuotaAmount(bal, cur)
	return q
}

func queryMiniMaxCodingQuota(ctx context.Context, client *http.Client, origin, key string, q ProviderQuota) ProviderQuota {
	status, body, err := doQuotaGET(ctx, client, origin+"/v1/api/openplatform/coding_plan/remains", key, nil)
	if err == nil && status == http.StatusNotFound {
		status, body, err = doQuotaGET(ctx, client, origin+"/v1/token_plan/remains", key, nil)
	}
	if err != nil {
		q.Error = truncErr(err.Error(), 120)
		return q
	}
	if status >= 400 {
		q.Error = shortQuotaHTTPError(status, body)
		return q
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		q.Error = "invalid quota JSON"
		return q
	}
	data := asMap(root["data"])
	if data != nil {
		q.Plan = asString(data["plan_name"])
	}
	// Format A: model_remains[]
	for _, raw := range asSlice(root["model_remains"]) {
		m := asMap(raw)
		if m == nil {
			continue
		}
		lim, _ := flexFloat(m["current_interval_total_count"])
		used, _ := flexFloat(m["current_interval_usage_count"])
		rem, hasRem := flexFloat(m["current_interval_remaining_count"])
		if !hasRem && lim > 0 {
			rem = math.Max(0, lim-used)
		}
		lbl := asString(m["model_name"])
		if lbl == "" {
			lbl = "5h"
		}
		q.Windows = append(q.Windows, makeWindow(lbl, used, lim, rem, "", parseFlexTime(m["end_time"]), false))
	}
	// Format B: data.remains[]
	if data != nil {
		for _, raw := range asSlice(data["remains"]) {
			m := asMap(raw)
			if m == nil {
				continue
			}
			lim, _ := flexFloat(m["limit"])
			used, _ := flexFloat(m["current_interval_usage_count"])
			rem := math.Max(0, lim-used)
			lbl := asString(m["window_type"])
			if fam := asString(m["model_family"]); fam != "" && fam != "default" {
				lbl = fam + " " + lbl
			}
			if lbl == "" {
				lbl = "5h"
			}
			q.Windows = append(q.Windows, makeWindow(strings.TrimSpace(lbl), used, lim, rem, "", parseFlexTime(m["expired_time"]), false))
		}
	}
	if len(q.Windows) == 0 {
		q.Error = "unrecognized MiniMax quota payload"
		return q
	}
	q.Available = true
	var parts []string
	for _, w := range q.Windows {
		parts = append(parts, fmt.Sprintf("%s %.0f%%", w.Label, clampPct(100-w.UsedPercent)))
		if w.Exceeded {
			q.Available = false
		}
	}
	q.Summary = strings.Join(parts, " · ")
	return q
}

func queryZhipuCodingQuota(ctx context.Context, client *http.Client, origin, key string, q ProviderQuota) ProviderQuota {
	status, body, err := doQuotaGET(ctx, client, origin+"/api/monitor/usage/quota/limit", key, nil)
	if err != nil {
		q.Error = truncErr(err.Error(), 120)
		return q
	}
	if status >= 400 {
		q.Error = shortQuotaHTTPError(status, body)
		return q
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		q.Error = "invalid quota JSON"
		return q
	}
	data := asMap(root["data"])
	if data == nil {
		data = root
	}
	for _, raw := range asSlice(data["limits"]) {
		m := asMap(raw)
		if m == nil {
			continue
		}
		used, hasUsed := flexFloat(m["currentValue"])
		if !hasUsed {
			used, _ = flexFloat(m["usage"])
		}
		lim, hasLim := flexFloat(m["limitValue"])
		if !hasLim {
			lim, _ = flexFloat(m["number"])
		}
		pct, hasPct := flexFloat(m["percentage"])
		if lim == 0 && hasPct {
			lim = 100
			used = pct
		}
		rem := math.Max(0, lim-used)
		lbl := asString(m["rawType"])
		if lbl == "" {
			lbl = asString(m["type"])
		}
		var reset time.Time
		if tl := asMap(m["timeLimit"]); tl != nil {
			reset = parseFlexTime(tl["resetTime"])
			wt := strings.ToUpper(asString(tl["windowType"]))
			switch {
			case strings.Contains(wt, "5H"):
				lbl = "5h"
			case strings.Contains(wt, "WEEK"):
				lbl = "Weekly"
			case strings.Contains(wt, "MONTH"):
				lbl = "Monthly"
			}
		} else {
			reset = parseFlexTime(m["nextResetTime"])
		}
		if lbl == "" {
			lbl = "Quota"
		}
		win := makeWindow(lbl, used, lim, rem, "", reset, false)
		if hasPct {
			win.UsedPercent = clampPct(pct)
		}
		q.Windows = append(q.Windows, win)
	}
	if len(q.Windows) == 0 {
		q.Error = "unrecognized Zhipu quota payload"
		return q
	}
	q.Available = true
	var parts []string
	for _, w := range q.Windows {
		parts = append(parts, fmt.Sprintf("%s %.0f%%", w.Label, clampPct(100-w.UsedPercent)))
		if w.Exceeded {
			q.Available = false
		}
	}
	q.Summary = strings.Join(parts, " · ")
	return q
}

func queryRelayAutoQuota(ctx context.Context, client *http.Client, origin, key string, q ProviderQuota) ProviderQuota {
	// 1. Try New API / One API `/api/usage/token`.
	if status, body, err := doQuotaGET(ctx, client, origin+"/api/usage/token", key, nil); err == nil && status == http.StatusOK {
		var root map[string]any
		if json.Unmarshal(body, &root) == nil {
			data := asMap(root["data"])
			if data == nil {
				data = root
			}
			granted, hasG := flexFloat(data["total_granted"])
			used, hasU := flexFloat(data["total_used"])
			avail, hasA := flexFloat(data["total_available"])
			unlim, _ := data["unlimited_quota"].(bool)
			if hasG || hasA || unlim {
				q.Supported = true
				q.Adapter = "new-api"
				q.Currency = "USD"
				scale := 1.0
				if !strings.EqualFold(asString(data["unit"]), "USD") && (granted >= 10000 || avail >= 10000 || used >= 10000) {
					scale = oneAPIQuotaPerUSD
				}
				if unlim {
					q.Unlimited = true
					q.Available = true
					if hasU {
						q.TotalUsed = ptrFloat(used / scale)
					}
					q.Summary = "Unlimited"
					return q
				}
				if hasG {
					q.TotalLimit = ptrFloat(granted / scale)
				}
				if hasU {
					q.TotalUsed = ptrFloat(used / scale)
				}
				if hasA {
					q.Balance = ptrFloat(avail / scale)
					q.Available = avail > 0
				} else if hasG && hasU {
					rem := math.Max(0, granted-used) / scale
					q.Balance = ptrFloat(rem)
					q.Available = rem > 0
				}
				if q.Balance != nil {
					q.Summary = FormatQuotaAmount(*q.Balance, "USD")
				}
				if q.TotalLimit != nil && q.TotalUsed != nil && *q.TotalLimit > 0 {
					rem := math.Max(0, *q.TotalLimit-*q.TotalUsed)
					if q.Balance != nil {
						rem = *q.Balance
					}
					q.Windows = append(q.Windows, makeWindow("Quota", *q.TotalUsed, *q.TotalLimit, rem, "USD", time.Time{}, false))
				}
				return q
			}
		}
	}

	// 2. Try OpenAI-compatible `/v1/dashboard/billing/subscription` + `/usage`.
	if status, body, err := doQuotaGET(ctx, client, origin+"/v1/dashboard/billing/subscription", key, nil); err == nil && status == http.StatusOK {
		var sub map[string]any
		if json.Unmarshal(body, &sub) == nil {
			hardLimit, ok := flexFloat(sub["hard_limit_usd"])
			if !ok {
				hardLimit, ok = flexFloat(sub["system_hard_limit_usd"])
			}
			if ok && hardLimit > 0 {
				q.Supported = true
				q.Adapter = "openai-billing"
				q.Currency = "USD"
				q.TotalLimit = ptrFloat(hardLimit)
				now := time.Now().UTC()
				start := now.AddDate(0, 0, -90).Format("2006-01-02")
				end := now.AddDate(0, 0, 1).Format("2006-01-02")
				usedUSD := 0.0
				uURL := fmt.Sprintf("%s/v1/dashboard/billing/usage?start_date=%s&end_date=%s", origin, start, end)
				if uStatus, uBody, uErr := doQuotaGET(ctx, client, uURL, key, nil); uErr == nil && uStatus == http.StatusOK {
					var uObj map[string]any
					if json.Unmarshal(uBody, &uObj) == nil {
						if cents, uok := flexFloat(uObj["total_usage"]); uok {
							usedUSD = cents / 100.0
						}
					}
				}
				rem := math.Max(0, hardLimit-usedUSD)
				q.TotalUsed = ptrFloat(usedUSD)
				q.Balance = ptrFloat(rem)
				q.Available = rem > 0
				q.Summary = FormatQuotaAmount(rem, "USD")
				q.Windows = append(q.Windows, makeWindow("Quota", usedUSD, hardLimit, rem, "USD", time.Time{}, false))
				return q
			}
		}
	}

	// Unrecognized or non-quota host: mark unsupported quietly without error.
	q.Supported = false
	q.Error = ""
	return q
}

func (s *Server) clearQuotaCache() {
	s.quotaMu.Lock()
	s.quotaCache = nil
	s.quotaMu.Unlock()
}

// CachedQuotas returns the latest cached quota snapshot per configured provider.
func (s *Server) CachedQuotas() []ProviderQuota {
	s.mu.RLock()
	providers := append([]agentcfg.ProviderConfig(nil), s.cfg.Providers...)
	s.mu.RUnlock()

	s.quotaMu.RLock()
	defer s.quotaMu.RUnlock()
	out := make([]ProviderQuota, 0, len(providers))
	for _, pr := range providers {
		if q, ok := s.quotaCache[strings.ToLower(strings.TrimSpace(pr.ID))]; ok {
			out = append(out, q)
		}
	}
	return out
}

// QueryAllQuotas queries all configured providers concurrently (reusing entries
// fresher than quotaCacheTTL unless forceRefresh is true).
func (s *Server) QueryAllQuotas(ctx context.Context, forceRefresh bool) []ProviderQuota {
	s.mu.RLock()
	providers := append([]agentcfg.ProviderConfig(nil), s.cfg.Providers...)
	client := s.client
	s.mu.RUnlock()

	results := make([]ProviderQuota, len(providers))
	var wg sync.WaitGroup
	for i, pr := range providers {
		key := strings.ToLower(strings.TrimSpace(pr.ID))
		if !forceRefresh {
			s.quotaMu.RLock()
			cached, ok := s.quotaCache[key]
			s.quotaMu.RUnlock()
			if ok && time.Since(cached.FetchedAt) < quotaCacheTTL {
				results[i] = cached
				continue
			}
		}
		wg.Add(1)
		go func(idx int, p agentcfg.ProviderConfig, cacheKey string) {
			defer wg.Done()
			q := QueryProviderQuotaWithClient(ctx, client, p)
			results[idx] = q
			s.quotaMu.Lock()
			if s.quotaCache == nil {
				s.quotaCache = map[string]ProviderQuota{}
			}
			s.quotaCache[cacheKey] = q
			s.quotaMu.Unlock()
		}(i, pr, key)
	}
	wg.Wait()
	return results
}

// QueryProviderQuota queries a single configured provider by ID.
func (s *Server) QueryProviderQuota(ctx context.Context, providerID string, forceRefresh bool) ProviderQuota {
	want := strings.ToLower(strings.TrimSpace(providerID))
	s.mu.RLock()
	var found *agentcfg.ProviderConfig
	for i := range s.cfg.Providers {
		if strings.ToLower(strings.TrimSpace(s.cfg.Providers[i].ID)) == want {
			cp := s.cfg.Providers[i]
			found = &cp
			break
		}
	}
	client := s.client
	s.mu.RUnlock()
	if found == nil {
		return ProviderQuota{ProviderID: providerID, FetchedAt: time.Now()}
	}
	if !forceRefresh {
		s.quotaMu.RLock()
		cached, ok := s.quotaCache[want]
		s.quotaMu.RUnlock()
		if ok && time.Since(cached.FetchedAt) < quotaCacheTTL {
			return cached
		}
	}
	q := QueryProviderQuotaWithClient(ctx, client, *found)
	s.quotaMu.Lock()
	if s.quotaCache == nil {
		s.quotaCache = map[string]ProviderQuota{}
	}
	s.quotaCache[want] = q
	s.quotaMu.Unlock()
	return q
}
