package agentproto

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestTurnTrackerPerTurnExcludesToolsAndApprovals(t *testing.T) {
	var tr turnTracker
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	tr.start(t0)

	// Thought at +500ms, visible text at +800ms.
	tr.onDelta(t0.Add(500*time.Millisecond), "thinking...", false)
	tr.onDelta(t0.Add(800*time.Millisecond), "Hello ", true)
	tr.onDelta(t0.Add(1500*time.Millisecond), "world", true) // seg 1 = 1000ms (0.5s -> 1.5s)

	// Parallel tools overlap 1.5s..6.5s (5000ms total wall time, not double-counted).
	tr.onToolStart(t0.Add(1500*time.Millisecond), "t1")
	tr.onToolStart(t0.Add(2000*time.Millisecond), "t2")
	tr.onToolEnd(t0.Add(4000*time.Millisecond), "t1")
	tr.onToolEnd(t0.Add(6500*time.Millisecond), "t2")

	// Human approval blocks 6.5s..16.5s (10s).
	tr.onApprovalRequest(t0.Add(6500 * time.Millisecond))
	tr.onApprovalResolved(t0.Add(16500 * time.Millisecond))

	// Second streaming segment 16.5s..17.5s (1000ms).
	tr.onDelta(t0.Add(16500*time.Millisecond), "Done!", true)

	// Claude-style per-turn usage (non-cached input + cache read + cache write).
	tr.onUsage(Event{
		Kind:         "usage",
		UsagePerTurn: true,
		Usage: &Usage{
			InputTokens:      100,
			OutputTokens:     200,
			CacheReadTokens:  800,
			CacheWriteTokens: 100,
		},
	}, nil)

	m := tr.finish(t0.Add(17500*time.Millisecond), true)
	if m == nil {
		t.Fatal("expected metrics")
	}
	if m.TTFTMs != 500 || m.FirstTextMs != 800 {
		t.Fatalf("TTFT/FirstText = %d/%d, want 500/800", m.TTFTMs, m.FirstTextMs)
	}
	if m.ToolDurationMs != 5000 {
		t.Fatalf("ToolDurationMs = %d, want 5000", m.ToolDurationMs)
	}
	if m.GenDurationMs != 2000 {
		t.Fatalf("GenDurationMs = %d, want 2000 (excluding tools & approval)", m.GenDurationMs)
	}
	if m.DurationMs != 17500 {
		t.Fatalf("DurationMs = %d, want 17500", m.DurationMs)
	}
	if math.Abs(m.TPS-100.0) > 0.1 || m.TPSEstimated {
		t.Fatalf("TPS = %v (est=%v), want 100.0 exact", m.TPS, m.TPSEstimated)
	}
	if !m.HasCacheStats || m.CacheHitPct != 80 {
		t.Fatalf("cache hit = %d%% (has=%v), want 80%%", m.CacheHitPct, m.HasCacheStats)
	}
	if m.SampleTurns != 1 || math.Abs(m.AvgTPS-100.0) > 0.1 {
		t.Fatalf("avg = %v (%d), want 100 (1)", m.AvgTPS, m.SampleTurns)
	}
}

func TestTurnTrackerClaudeAPIDurationPreferred(t *testing.T) {
	var tr turnTracker
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	tr.start(t0)
	tr.onDelta(t0.Add(400*time.Millisecond), "ok", true)
	tr.onUsage(Event{
		Kind:           "usage",
		UsagePerTurn:   true,
		APIDurationMs:  2000,
		TurnDurationMs: 5000,
		Usage: &Usage{
			InputTokens:  50,
			OutputTokens: 150,
		},
	}, nil)
	m := tr.finish(t0.Add(5200*time.Millisecond), true)
	if m.DurationMs != 5000 || m.APIDurationMs != 2000 {
		t.Fatalf("durations = %d/%d, want 5000/2000", m.DurationMs, m.APIDurationMs)
	}
	if math.Abs(m.TPS-75.0) > 0.1 || m.TPSEstimated {
		t.Fatalf("TPS = %v, want 75.0 from api_duration_ms", m.TPS)
	}
}

func TestTurnTrackerCodexCumulativeDeltaAndPostDoneUpgrade(t *testing.T) {
	var tr turnTracker
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	// Turn 1: cumulative usage arrives before turn_done.
	tr.start(t0)
	tr.onDelta(t0.Add(300*time.Millisecond), "first answer", true)
	tr.onUsage(Event{
		Kind:              "usage",
		UsageCacheInInput: true,
		Usage: &Usage{
			InputTokens:     1000,
			OutputTokens:    100,
			CacheReadTokens: 750,
		},
	}, nil)
	m1 := tr.finish(t0.Add(2300*time.Millisecond), true)
	if m1.OutputTokens != 100 || math.Abs(m1.TPS-50.0) > 0.1 || m1.TPSEstimated {
		t.Fatalf("turn1 TPS = %v out=%d est=%v, want 50 exact", m1.TPS, m1.OutputTokens, m1.TPSEstimated)
	}
	if !m1.HasCacheStats || m1.CacheHitPct != 75 {
		t.Fatalf("turn1 cache = %d%% (has=%v), want 75%% (Codex input includes cache)", m1.CacheHitPct, m1.HasCacheStats)
	}

	// Turn 2: no usage before turn_done -> estimated; then cumulative update arrives late -> upgraded.
	t1 := t0.Add(10 * time.Second)
	tr.start(t1)
	tr.onDelta(t1.Add(200*time.Millisecond), strings.Repeat("word ", 20), true)
	m2 := tr.finish(t1.Add(1200*time.Millisecond), true)
	if !m2.TPSEstimated || m2.TPS <= 0 {
		t.Fatalf("turn2 before late usage: est=%v tps=%v, want estimated > 0", m2.TPSEstimated, m2.TPS)
	}
	upgraded := tr.onUsage(Event{
		Kind:              "usage",
		UsageCacheInInput: true,
		Usage: &Usage{
			InputTokens:     2000,
			OutputTokens:    180,
			CacheReadTokens: 1250,
		},
	}, m2)
	if !upgraded {
		t.Fatal("expected late cumulative usage to upgrade completed estimated turn")
	}
	m2 = tr.upgradeCompleted(m2)
	if m2.TPSEstimated || m2.OutputTokens != 80 || math.Abs(m2.TPS-80.0) > 0.1 {
		t.Fatalf("turn2 upgraded: est=%v out=%d tps=%v, want exact 80 tok/s", m2.TPSEstimated, m2.OutputTokens, m2.TPS)
	}
	if m2.SampleTurns != 2 || math.Abs(m2.AvgTPS-65.0) > 0.1 {
		t.Fatalf("avg = %v (%d), want 65 (2)", m2.AvgTPS, m2.SampleTurns)
	}
}

func TestTurnTrackerPiMultiStepAndPostTurnStatsNoDoubleCount(t *testing.T) {
	var tr turnTracker
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	// Baseline from init-stats.
	tr.onUsage(Event{Kind: "usage", Usage: &Usage{InputTokens: 500, OutputTokens: 100}}, nil)

	tr.start(t0)
	tr.onDelta(t0.Add(200*time.Millisecond), "step1", true)
	tr.onUsage(Event{Kind: "usage", UsagePerTurn: true, Usage: &Usage{InputTokens: 200, OutputTokens: 40, CacheReadTokens: 100}}, nil)
	tr.onToolStart(t0.Add(700*time.Millisecond), "grep")
	tr.onToolEnd(t0.Add(1700*time.Millisecond), "grep")
	tr.onDelta(t0.Add(1700*time.Millisecond), "step2", true)
	tr.onUsage(Event{Kind: "usage", UsagePerTurn: true, Usage: &Usage{InputTokens: 300, OutputTokens: 60, CacheReadTokens: 200}}, nil)

	m := tr.finish(t0.Add(2200*time.Millisecond), true)
	if m.OutputTokens != 100 || m.GenDurationMs != 1000 || math.Abs(m.TPS-100.0) > 0.1 {
		t.Fatalf("Pi multi-step = out=%d gen=%d tps=%v, want 100 / 1000 / 100", m.OutputTokens, m.GenDurationMs, m.TPS)
	}
	// Post-turn get_session_stats must NOT trigger an upgrade or overwrite completed turn.
	if tr.onUsage(Event{Kind: "usage", Usage: &Usage{InputTokens: 1000, OutputTokens: 200}}, m) {
		t.Fatal("post-turn cumulative stats must not overwrite exact Pi turn")
	}
}

func TestSessionSnapshotClonesMetrics(t *testing.T) {
	s := &Session{
		snap: Snapshot{
			Metrics: &TurnMetrics{TTFTMs: 500, TPS: 42.5, Completed: true},
		},
	}
	cp := s.Snapshot()
	cp.Metrics.TTFTMs = 9999
	if got := s.Snapshot().Metrics.TTFTMs; got != 500 {
		t.Fatalf("mutating snapshot mutated session metrics: got %d, want 500", got)
	}
}
