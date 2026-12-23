package workspace

import (
	"strings"
	"testing"

	"gotta/internal/agentproto"
)

func TestFormatTurnMetricsSummary(t *testing.T) {
	if lbl, tip := formatTurnMetricsSummary(nil); lbl != "" || tip != "" {
		t.Fatalf("nil metrics = (%q, %q), want empty", lbl, tip)
	}
	lbl, tip := formatTurnMetricsSummary(&agentproto.TurnMetrics{
		TTFTMs:         820,
		FirstTextMs:    1240,
		DurationMs:     9400,
		GenDurationMs:  6200,
		ToolDurationMs: 3200,
		OutputTokens:   310,
		TPS:            50.0,
		CacheHitPct:    68,
		HasCacheStats:  true,
		AvgTPS:         47.5,
		SampleTurns:    3,
		Completed:      true,
	})
	if lbl != "820ms · 50 t/s" {
		t.Fatalf("exact label = %q, want %q", lbl, "820ms · 50 t/s")
	}
	for _, want := range []string{"820ms", "1.2s", "50.0 tok/s", "310 tok", "9.4s", "6.2s", "3.2s", "68%", "47.5 tok/s"} {
		if !strings.Contains(tip, want) {
			t.Fatalf("tooltip missing %q:\n%s", want, tip)
		}
	}
	estLbl, estTip := formatTurnMetricsSummary(&agentproto.TurnMetrics{
		TTFTMs:       1500,
		TPS:          38.4,
		TPSEstimated: true,
	})
	if estLbl != "1.5s · ~38 t/s" {
		t.Fatalf("est label = %q, want %q", estLbl, "1.5s · ~38 t/s")
	}
	if !strings.Contains(estTip, "~38.4 tok/s") {
		t.Fatalf("est tooltip missing estimate marker:\n%s", estTip)
	}
}
