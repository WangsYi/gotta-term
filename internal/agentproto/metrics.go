package agentproto

import (
	"strings"
	"time"
	"unicode/utf8"
)

const maxMetricSamples = 20

// TurnMetrics holds timing and throughput statistics for a turn (live or completed).
type TurnMetrics struct {
	TTFTMs         int64   `json:"ttft_ms,omitempty"`          // send -> first thought or text delta
	FirstTextMs    int64   `json:"first_text_ms,omitempty"`    // send -> first visible text delta
	DurationMs     int64   `json:"duration_ms,omitempty"`      // total turn wall time (send -> now / turn_done)
	GenDurationMs  int64   `json:"gen_duration_ms,omitempty"`  // active streaming model time (excludes tools & approval wait)
	ToolDurationMs int64   `json:"tool_duration_ms,omitempty"` // summed wall time waiting on running tools
	APIDurationMs  int64   `json:"api_duration_ms,omitempty"`  // provider-reported API duration (e.g. Claude duration_api_ms)
	InputTokens    int     `json:"input_tokens,omitempty"`     // per-turn input tokens when known
	OutputTokens   int     `json:"output_tokens,omitempty"`    // per-turn output tokens (exact or cumulative delta)
	CacheReadTok   int     `json:"cache_read_tokens,omitempty"`
	CacheWriteTok  int     `json:"cache_write_tokens,omitempty"`
	TPS            float64 `json:"tps,omitempty"`             // output tokens / sec
	TPSEstimated   bool    `json:"tps_estimated,omitempty"`   // true when derived from streamed chars rather than usage tokens
	CacheHitPct    int     `json:"cache_hit_pct,omitempty"`   // 0..100 when cache denominator > 0
	HasCacheStats  bool    `json:"has_cache_stats,omitempty"` // true when cache read/write counts were reported
	CostUSD        float64 `json:"cost_usd,omitempty"`        // per-turn cost in USD (driver-reported or estimated)
	AvgTPS         float64 `json:"avg_tps,omitempty"`         // rolling mean TPS over completed turns in this session
	SampleTurns    int     `json:"sample_turns,omitempty"`    // number of completed turns in AvgTPS
	Live           bool    `json:"live,omitempty"`            // true while the turn is active
	Completed      bool    `json:"completed,omitempty"`       // true after turn_done
}

type modelTokenRates struct {
	inPerM         float64
	outPerM        float64
	cacheReadPerM  float64
	cacheWritePerM float64
}

// EstimateTurnCostUSD computes a fallback USD cost estimate for token usage u
// on model using published per-million-token pricing when a protocol driver
// does not report cost directly. Returns 0 for unrecognized/local models.
func EstimateTurnCostUSD(model string, u Usage) float64 {
	if strings.TrimSpace(model) == "" {
		model = u.Model
	}
	rates, ok := lookupModelTokenRates(model)
	if !ok {
		return 0
	}
	inTok := max(u.InputTokens, 0)
	outTok := max(u.OutputTokens, 0)
	cacheRead := max(u.CacheReadTokens, 0)
	cacheWrite := max(u.CacheWriteTokens, 0)
	if inTok == 0 && outTok == 0 && cacheRead == 0 && cacheWrite == 0 {
		return 0
	}
	return (float64(inTok)*rates.inPerM +
		float64(outTok)*rates.outPerM +
		float64(cacheRead)*rates.cacheReadPerM +
		float64(cacheWrite)*rates.cacheWritePerM) / 1_000_000.0
}

func lookupModelTokenRates(model string) (modelTokenRates, bool) {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return modelTokenRates{}, false
	}
	if _, after, ok := strings.Cut(m, "/"); ok && after != "" {
		m = after
	}
	switch {
	// Anthropic Claude
	case strings.Contains(m, "opus-4-5") || strings.Contains(m, "opus-4.5") ||
		strings.Contains(m, "opus-4-6") || strings.Contains(m, "opus-4.6"):
		return modelTokenRates{inPerM: 5.0, outPerM: 25.0, cacheReadPerM: 0.50, cacheWritePerM: 6.25}, true
	case strings.Contains(m, "opus"):
		return modelTokenRates{inPerM: 15.0, outPerM: 75.0, cacheReadPerM: 1.50, cacheWritePerM: 18.75}, true
	case strings.Contains(m, "sonnet"):
		return modelTokenRates{inPerM: 3.0, outPerM: 15.0, cacheReadPerM: 0.30, cacheWritePerM: 3.75}, true
	case strings.Contains(m, "haiku-4-5") || strings.Contains(m, "haiku-4.5"):
		return modelTokenRates{inPerM: 1.0, outPerM: 5.0, cacheReadPerM: 0.10, cacheWritePerM: 1.25}, true
	case strings.Contains(m, "haiku"):
		return modelTokenRates{inPerM: 0.80, outPerM: 4.0, cacheReadPerM: 0.08, cacheWritePerM: 1.0}, true

	// OpenAI / Codex
	case strings.Contains(m, "gpt-5") || strings.Contains(m, "codex"):
		switch {
		case strings.Contains(m, "nano"):
			return modelTokenRates{inPerM: 0.10, outPerM: 0.40, cacheReadPerM: 0.01, cacheWritePerM: 0.10}, true
		case strings.Contains(m, "mini"):
			return modelTokenRates{inPerM: 0.25, outPerM: 2.0, cacheReadPerM: 0.025, cacheWritePerM: 0.25}, true
		case strings.Contains(m, "pro"):
			return modelTokenRates{inPerM: 15.0, outPerM: 120.0, cacheReadPerM: 1.50, cacheWritePerM: 15.0}, true
		default:
			return modelTokenRates{inPerM: 1.25, outPerM: 10.0, cacheReadPerM: 0.125, cacheWritePerM: 1.25}, true
		}
	case strings.Contains(m, "gpt-4.1"):
		switch {
		case strings.Contains(m, "nano"):
			return modelTokenRates{inPerM: 0.10, outPerM: 0.40, cacheReadPerM: 0.025, cacheWritePerM: 0.10}, true
		case strings.Contains(m, "mini"):
			return modelTokenRates{inPerM: 0.40, outPerM: 1.60, cacheReadPerM: 0.10, cacheWritePerM: 0.40}, true
		default:
			return modelTokenRates{inPerM: 2.0, outPerM: 8.0, cacheReadPerM: 0.50, cacheWritePerM: 2.0}, true
		}
	case strings.Contains(m, "gpt-4o"):
		if strings.Contains(m, "mini") {
			return modelTokenRates{inPerM: 0.15, outPerM: 0.60, cacheReadPerM: 0.075, cacheWritePerM: 0.15}, true
		}
		return modelTokenRates{inPerM: 2.50, outPerM: 10.0, cacheReadPerM: 1.25, cacheWritePerM: 2.50}, true
	case strings.HasPrefix(m, "o4-mini") || strings.HasPrefix(m, "o3-mini"):
		return modelTokenRates{inPerM: 1.10, outPerM: 4.40, cacheReadPerM: 0.275, cacheWritePerM: 1.10}, true
	case strings.HasPrefix(m, "o3"):
		return modelTokenRates{inPerM: 2.0, outPerM: 8.0, cacheReadPerM: 0.50, cacheWritePerM: 2.0}, true
	case strings.HasPrefix(m, "o1"):
		return modelTokenRates{inPerM: 15.0, outPerM: 60.0, cacheReadPerM: 7.50, cacheWritePerM: 15.0}, true

	// Google Gemini
	case strings.Contains(m, "gemini"):
		switch {
		case strings.Contains(m, "flash-lite"):
			return modelTokenRates{inPerM: 0.075, outPerM: 0.30, cacheReadPerM: 0.019, cacheWritePerM: 0.075}, true
		case strings.Contains(m, "flash"):
			return modelTokenRates{inPerM: 0.15, outPerM: 0.60, cacheReadPerM: 0.0375, cacheWritePerM: 0.15}, true
		default:
			return modelTokenRates{inPerM: 1.25, outPerM: 10.0, cacheReadPerM: 0.31, cacheWritePerM: 1.25}, true
		}

	// Other common coding-agent providers
	case strings.Contains(m, "deepseek"):
		return modelTokenRates{inPerM: 0.27, outPerM: 1.10, cacheReadPerM: 0.07, cacheWritePerM: 0.27}, true
	case strings.Contains(m, "kimi") || strings.Contains(m, "moonshot"):
		return modelTokenRates{inPerM: 0.60, outPerM: 2.50, cacheReadPerM: 0.15, cacheWritePerM: 0.60}, true
	case strings.Contains(m, "qwen"):
		return modelTokenRates{inPerM: 0.40, outPerM: 1.20, cacheReadPerM: 0.10, cacheWritePerM: 0.40}, true
	case strings.Contains(m, "glm"):
		return modelTokenRates{inPerM: 0.50, outPerM: 2.0, cacheReadPerM: 0.12, cacheWritePerM: 0.50}, true
	case strings.Contains(m, "minimax"):
		if strings.Contains(m, "flash") {
			return modelTokenRates{inPerM: 0.15, outPerM: 0.60, cacheReadPerM: 0.04, cacheWritePerM: 0.15}, true
		}
		return modelTokenRates{inPerM: 0.30, outPerM: 1.20, cacheReadPerM: 0.06, cacheWritePerM: 0.30}, true
	default:
		return modelTokenRates{}, false
	}
}

// clone returns a shallow copy of m (or nil if m is nil).
func (m *TurnMetrics) clone() *TurnMetrics {
	if m == nil {
		return nil
	}
	cp := *m
	return &cp
}

type tpsSample struct {
	tps       float64
	estimated bool
}

// turnTracker maintains per-turn timing, streaming segment duration, tool/approval
// pauses, and token usage baselines for one Session (protected by Session.mu).
type turnTracker struct {
	active        bool
	startedAt     time.Time
	firstDeltaAt  time.Time
	firstTextAt   time.Time
	lastDeltaAt   time.Time
	segStart      time.Time
	genDur        time.Duration
	toolStart     time.Time
	toolDur       time.Duration
	activeTools   map[string]bool
	approvalStart time.Time
	approvalDur   time.Duration

	streamEstToks float64

	// Provider-reported durations for the active/last turn.
	apiDurMs  int64
	wallDurMs int64

	// Latest known cumulative session counters (for delta-based drivers).
	lastCumIn         int
	lastCumOut        int
	lastCumCacheRead  int
	lastCumCacheWrite int
	lastCumCost       float64

	// Cumulative counters captured at turn start.
	baseCumIn         int
	baseCumOut        int
	baseCumCacheRead  int
	baseCumCacheWrite int
	baseCumCost       float64

	// Per-turn exact deltas accumulated from per-turn usage events (Pi / Claude).
	hasTurnUsage   bool
	turnIn         int
	turnOut        int
	turnCacheRead  int
	turnCacheWrite int
	turnCost       float64

	// Per-turn deltas derived from cumulative usage events (Codex / ACP).
	hasCumDelta   bool
	cumIn         int
	cumOut        int
	cumCacheRead  int
	cumCacheWrite int
	cumCost       float64

	cacheInInput bool
	model        string

	samples []tpsSample
}

func (t *turnTracker) setModel(model string) {
	if m := strings.TrimSpace(model); m != "" {
		t.model = m
	}
}

func (t *turnTracker) start(now time.Time) {
	t.active = true
	t.startedAt = now
	t.firstDeltaAt = time.Time{}
	t.firstTextAt = time.Time{}
	t.lastDeltaAt = time.Time{}
	t.segStart = time.Time{}
	t.genDur = 0
	t.toolStart = time.Time{}
	t.toolDur = 0
	clear(t.activeTools)
	t.approvalStart = time.Time{}
	t.approvalDur = 0
	t.streamEstToks = 0
	t.apiDurMs = 0
	t.wallDurMs = 0

	t.baseCumIn = t.lastCumIn
	t.baseCumOut = t.lastCumOut
	t.baseCumCacheRead = t.lastCumCacheRead
	t.baseCumCacheWrite = t.lastCumCacheWrite
	t.baseCumCost = t.lastCumCost

	t.hasTurnUsage = false
	t.turnIn, t.turnOut, t.turnCacheRead, t.turnCacheWrite, t.turnCost = 0, 0, 0, 0, 0
	t.hasCumDelta = false
	t.cumIn, t.cumOut, t.cumCacheRead, t.cumCacheWrite, t.cumCost = 0, 0, 0, 0, 0
	t.cacheInInput = false
}

func (t *turnTracker) closeSeg(now time.Time) {
	if !t.segStart.IsZero() {
		if d := now.Sub(t.segStart); d > 0 {
			t.genDur += d
		}
		t.segStart = time.Time{}
	}
}

func (t *turnTracker) onDelta(now time.Time, text string, visible bool) {
	if !t.active || text == "" {
		return
	}
	if t.firstDeltaAt.IsZero() {
		t.firstDeltaAt = now
	}
	if visible && t.firstTextAt.IsZero() {
		t.firstTextAt = now
	}
	t.lastDeltaAt = now
	if t.segStart.IsZero() && len(t.activeTools) == 0 && t.approvalStart.IsZero() {
		t.segStart = now
	}
	t.streamEstToks += estimateTokenWeight(text)
}

func (t *turnTracker) onToolStart(now time.Time, id string) {
	if !t.active {
		return
	}
	t.closeSeg(now)
	if id == "" {
		id = "_anon"
	}
	if t.activeTools == nil {
		t.activeTools = map[string]bool{}
	}
	wasEmpty := len(t.activeTools) == 0
	t.activeTools[id] = true
	if wasEmpty && t.toolStart.IsZero() {
		t.toolStart = now
	}
}

func (t *turnTracker) onToolEnd(now time.Time, id string) {
	if !t.active || len(t.activeTools) == 0 {
		return
	}
	if id == "" {
		id = "_anon"
	}
	delete(t.activeTools, id)
	if len(t.activeTools) == 0 && !t.toolStart.IsZero() {
		if d := now.Sub(t.toolStart); d > 0 {
			t.toolDur += d
		}
		t.toolStart = time.Time{}
	}
}

func (t *turnTracker) onApprovalRequest(now time.Time) {
	if !t.active {
		return
	}
	t.closeSeg(now)
	if t.approvalStart.IsZero() {
		t.approvalStart = now
	}
}

func (t *turnTracker) onApprovalResolved(now time.Time) {
	if !t.approvalStart.IsZero() {
		if d := now.Sub(t.approvalStart); d > 0 {
			t.approvalDur += d
		}
		t.approvalStart = time.Time{}
	}
}

// onUsage records usage emitted by a driver. Returns true when a post-turn
// cumulative usage event arrived that can upgrade a just-completed estimated turn.
func (t *turnTracker) onUsage(ev Event, last *TurnMetrics) bool {
	if ev.APIDurationMs > 0 {
		t.apiDurMs = ev.APIDurationMs
	}
	if ev.TurnDurationMs > 0 {
		t.wallDurMs = ev.TurnDurationMs
	}
	if ev.UsageCacheInInput {
		t.cacheInInput = true
	}
	if ev.Usage == nil {
		return false
	}
	u := ev.Usage
	if u.Model != "" {
		t.model = u.Model
	}
	if ev.UsagePerTurn {
		t.hasTurnUsage = true
		t.turnIn += u.InputTokens
		t.turnOut += u.OutputTokens
		t.turnCacheRead += u.CacheReadTokens
		t.turnCacheWrite += u.CacheWriteTokens
		if u.CostUSD > 0 {
			t.turnCost += u.CostUSD
		}
		return false
	}
	// Cumulative counters (default for Codex, ACP, Pi get_session_stats).
	prevOut := t.lastCumOut
	if u.InputTokens > 0 {
		t.lastCumIn = u.InputTokens
	}
	if u.OutputTokens > 0 {
		t.lastCumOut = u.OutputTokens
	}
	if u.CacheReadTokens > 0 {
		t.lastCumCacheRead = u.CacheReadTokens
	}
	if u.CacheWriteTokens > 0 {
		t.lastCumCacheWrite = u.CacheWriteTokens
	}
	if u.CostUSD > 0 {
		t.lastCumCost = u.CostUSD
	}
	if t.active {
		if u.OutputTokens > 0 && u.OutputTokens >= t.baseCumOut {
			t.hasCumDelta = true
			t.cumOut = u.OutputTokens - t.baseCumOut
			if u.InputTokens >= t.baseCumIn {
				t.cumIn = u.InputTokens - t.baseCumIn
			}
			if u.CacheReadTokens >= t.baseCumCacheRead {
				t.cumCacheRead = u.CacheReadTokens - t.baseCumCacheRead
			}
			if u.CacheWriteTokens >= t.baseCumCacheWrite {
				t.cumCacheWrite = u.CacheWriteTokens - t.baseCumCacheWrite
			}
			if u.CostUSD > 0 && u.CostUSD >= t.baseCumCost {
				t.cumCost = u.CostUSD - t.baseCumCost
			}
		} else if u.OutputTokens > 0 && u.OutputTokens < t.baseCumOut {
			// Session counters reset mid-turn.
			t.baseCumIn, t.baseCumOut, t.baseCumCacheRead, t.baseCumCacheWrite, t.baseCumCost = 0, 0, 0, 0, 0
			t.hasCumDelta = true
			t.cumIn = u.InputTokens
			t.cumOut = u.OutputTokens
			t.cumCacheRead = u.CacheReadTokens
			t.cumCacheWrite = u.CacheWriteTokens
			if u.CostUSD > 0 {
				t.cumCost = u.CostUSD
			}
		}
		return false
	}
	// If a cumulative update arrives right after turn_done (e.g. Codex race)
	// and our completed turn only had an estimated TPS, upgrade it in place.
	if last != nil && last.Completed && last.TPSEstimated && u.OutputTokens > prevOut && u.OutputTokens >= t.baseCumOut {
		t.hasCumDelta = true
		t.cumOut = u.OutputTokens - t.baseCumOut
		if u.InputTokens >= t.baseCumIn {
			t.cumIn = u.InputTokens - t.baseCumIn
		}
		if u.CacheReadTokens >= t.baseCumCacheRead {
			t.cumCacheRead = u.CacheReadTokens - t.baseCumCacheRead
		}
		if u.CacheWriteTokens >= t.baseCumCacheWrite {
			t.cumCacheWrite = u.CacheWriteTokens - t.baseCumCacheWrite
		}
		if u.CostUSD > 0 && u.CostUSD >= t.baseCumCost {
			t.cumCost = u.CostUSD - t.baseCumCost
		}
		return true
	}
	return false
}

func (t *turnTracker) snapshot(now time.Time, completed bool) *TurnMetrics {
	if t.startedAt.IsZero() {
		return nil
	}
	gen := t.genDur
	if t.active && !t.segStart.IsZero() {
		if d := now.Sub(t.segStart); d > 0 {
			gen += d
		}
	}
	tool := t.toolDur
	if t.active && !t.toolStart.IsZero() {
		if d := now.Sub(t.toolStart); d > 0 {
			tool += d
		}
	}
	app := t.approvalDur
	if t.active && !t.approvalStart.IsZero() {
		if d := now.Sub(t.approvalStart); d > 0 {
			app += d
		}
	}

	wallMs := t.wallDurMs
	if wallMs <= 0 {
		wallMs = max(now.Sub(t.startedAt).Milliseconds(), 0)
	}
	m := &TurnMetrics{
		DurationMs:     wallMs,
		GenDurationMs:  max(gen.Milliseconds(), 0),
		ToolDurationMs: max(tool.Milliseconds(), 0),
		APIDurationMs:  t.apiDurMs,
		Live:           t.active,
		Completed:      completed,
	}
	if !t.firstDeltaAt.IsZero() {
		m.TTFTMs = max(t.firstDeltaAt.Sub(t.startedAt).Milliseconds(), 0)
	}
	if !t.firstTextAt.IsZero() {
		m.FirstTextMs = max(t.firstTextAt.Sub(t.startedAt).Milliseconds(), 0)
	}

	inTok, outTok, cacheRead, cacheWrite := 0, 0, 0, 0
	turnCost := 0.0
	exactOut := false
	switch {
	case t.hasTurnUsage:
		inTok, outTok, cacheRead, cacheWrite = t.turnIn, t.turnOut, t.turnCacheRead, t.turnCacheWrite
		turnCost = t.turnCost
		exactOut = outTok > 0
	case t.hasCumDelta:
		inTok, outTok, cacheRead, cacheWrite = t.cumIn, t.cumOut, t.cumCacheRead, t.cumCacheWrite
		turnCost = t.cumCost
		exactOut = outTok > 0
	}
	m.InputTokens = inTok
	m.OutputTokens = outTok
	m.CacheReadTok = cacheRead
	m.CacheWriteTok = cacheWrite
	if turnCost > 0 {
		m.CostUSD = turnCost
	} else if inTok > 0 || outTok > 0 || cacheRead > 0 || cacheWrite > 0 {
		costIn := inTok
		if t.cacheInInput && cacheRead > 0 {
			costIn = max(inTok-cacheRead, 0)
		}
		m.CostUSD = EstimateTurnCostUSD(t.model, Usage{
			InputTokens:      costIn,
			OutputTokens:     outTok,
			CacheReadTokens:  cacheRead,
			CacheWriteTokens: cacheWrite,
		})
	}

	if cacheRead > 0 || cacheWrite > 0 {
		denom := inTok + cacheRead + cacheWrite
		if t.cacheInInput {
			denom = inTok
			if denom < cacheRead {
				denom = cacheRead
			}
		}
		if denom > 0 {
			pct := cacheRead * 100 / denom
			if pct > 100 {
				pct = 100
			}
			m.CacheHitPct = pct
			m.HasCacheStats = true
		}
	}

	// Denominator: prefer provider API duration when exact tokens exist; otherwise
	// active streaming duration (excluding tool execution & human approval waits).
	var denomMs int64
	if exactOut && t.apiDurMs > 0 {
		denomMs = t.apiDurMs
	} else if m.GenDurationMs >= 100 {
		denomMs = m.GenDurationMs
	} else if rem := wallMs - m.ToolDurationMs - max(app.Milliseconds(), 0); rem >= 100 {
		denomMs = rem
	}
	if exactOut && denomMs > 0 {
		m.TPS = float64(outTok) / (float64(denomMs) / 1000.0)
		m.TPSEstimated = false
	} else if t.streamEstToks >= 4 && m.GenDurationMs >= 250 {
		m.TPS = t.streamEstToks / (float64(m.GenDurationMs) / 1000.0)
		m.TPSEstimated = true
	}

	avg, n := t.rollingAvg()
	m.AvgTPS = avg
	m.SampleTurns = n
	return m
}

func (t *turnTracker) finish(now time.Time, completed bool) *TurnMetrics {
	if !t.active && t.startedAt.IsZero() {
		return nil
	}
	t.closeSeg(now)
	if !t.toolStart.IsZero() {
		if d := now.Sub(t.toolStart); d > 0 {
			t.toolDur += d
		}
		t.toolStart = time.Time{}
	}
	clear(t.activeTools)
	t.onApprovalResolved(now)
	t.active = false

	m := t.snapshot(now, completed)
	if completed && m != nil && m.TPS > 0 {
		t.recordSample(tpsSample{tps: m.TPS, estimated: m.TPSEstimated})
		avg, n := t.rollingAvg()
		m.AvgTPS = avg
		m.SampleTurns = n
	}
	return m
}

func (t *turnTracker) upgradeCompleted(last *TurnMetrics) *TurnMetrics {
	if last == nil || !last.Completed {
		return nil
	}
	// Recompute using stored durations + newly arrived cumulative token delta.
	m := *last
	m.InputTokens = t.cumIn
	m.OutputTokens = t.cumOut
	m.CacheReadTok = t.cumCacheRead
	m.CacheWriteTok = t.cumCacheWrite
	if t.cumCost > 0 {
		m.CostUSD = t.cumCost
	} else if m.InputTokens > 0 || m.OutputTokens > 0 || m.CacheReadTok > 0 || m.CacheWriteTok > 0 {
		costIn := m.InputTokens
		if t.cacheInInput && m.CacheReadTok > 0 {
			costIn = max(m.InputTokens-m.CacheReadTok, 0)
		}
		m.CostUSD = EstimateTurnCostUSD(t.model, Usage{
			InputTokens:      costIn,
			OutputTokens:     m.OutputTokens,
			CacheReadTokens:  m.CacheReadTok,
			CacheWriteTokens: m.CacheWriteTok,
		})
	}
	if m.CacheReadTok > 0 || m.CacheWriteTok > 0 {
		denom := m.InputTokens + m.CacheReadTok + m.CacheWriteTok
		if t.cacheInInput {
			denom = m.InputTokens
			if denom < m.CacheReadTok {
				denom = m.CacheReadTok
			}
		}
		if denom > 0 {
			m.CacheHitPct = min(m.CacheReadTok*100/denom, 100)
			m.HasCacheStats = true
		}
	}
	var denomMs int64
	if m.APIDurationMs > 0 {
		denomMs = m.APIDurationMs
	} else if m.GenDurationMs >= 100 {
		denomMs = m.GenDurationMs
	} else if rem := m.DurationMs - m.ToolDurationMs; rem >= 100 {
		denomMs = rem
	}
	if m.OutputTokens > 0 && denomMs > 0 {
		m.TPS = float64(m.OutputTokens) / (float64(denomMs) / 1000.0)
		m.TPSEstimated = false
		if n := len(t.samples); n > 0 && t.samples[n-1].estimated {
			t.samples[n-1] = tpsSample{tps: m.TPS, estimated: false}
		} else {
			t.recordSample(tpsSample{tps: m.TPS, estimated: false})
		}
		avg, cnt := t.rollingAvg()
		m.AvgTPS = avg
		m.SampleTurns = cnt
	}
	return &m
}

func (t *turnTracker) recordSample(s tpsSample) {
	t.samples = append(t.samples, s)
	if len(t.samples) > maxMetricSamples {
		t.samples = t.samples[len(t.samples)-maxMetricSamples:]
	}
}

func (t *turnTracker) rollingAvg() (float64, int) {
	if len(t.samples) == 0 {
		return 0, 0
	}
	var exactSum, allSum float64
	var exactN int
	for _, s := range t.samples {
		allSum += s.tps
		if !s.estimated {
			exactSum += s.tps
			exactN++
		}
	}
	if exactN > 0 {
		return exactSum / float64(exactN), exactN
	}
	return allSum / float64(len(t.samples)), len(t.samples)
}

// estimateTokenWeight approximates BPE token count for live streaming estimates
// when a backend has not emitted usage tokens yet.
func estimateTokenWeight(s string) float64 {
	var total float64
	for _, r := range s {
		if r < utf8.RuneSelf {
			total += 0.25
		} else {
			total += 0.7
		}
	}
	return total
}
