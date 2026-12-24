package workspace

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
)

func TestPerfPanelTabSortAndRestore(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 800)
	tt.Frame()

	// TogglePerf opens right inspector directly on rightPerf.
	w.Run("perf:toggle")
	if !w.rightOpen || w.rightPage != rightPerf {
		t.Fatalf("perf:toggle failed: open=%v page=%d, want true/%d", w.rightOpen, w.rightPage, rightPerf)
	}

	// Populate deterministic DGX GB10 metrics.
	w.PerfDemo()
	tt.Advance(250 * time.Millisecond)

	// The Brain/State icon tab stays hidden when no session has shared state.
	if tt.HasText(i18n.T("gotta.inspector.tab_state")) {
		t.Fatalf("expected %q tab to stay hidden when no shared state exists", i18n.T("gotta.inspector.tab_state"))
	}

	for _, want := range []string{
		i18n.T("gotta.inspector.files"),
		i18n.T("gotta.inspector.git"),
		i18n.T("gotta.inspector.perf"),
		"NVIDIA GB10",
		i18n.T("gotta.perf.unified_mem"),
		"vllm",
		"gotta-daemon",
		"49.2%",
		"75.4%",
	} {
		if !tt.HasText(want) {
			t.Fatalf("PerfPanel missing %q, texts=%v", want, tt.Texts())
		}
	}

	// Switching sort pill to MEM keeps vllm (64G) first and opencode (512M) ahead of gotta-daemon (142M).
	if err := tt.Click("sort-mem"); err != nil {
		t.Fatalf("click sort-mem pill failed: %v", err)
	}
	if w.perf.sortBy != "mem" {
		t.Fatalf("sortBy = %q, want mem", w.perf.sortBy)
	}
	texts := strings.Join(tt.Texts(), "\n")
	if strings.Index(texts, "opencode") > strings.Index(texts, "gotta-daemon") {
		t.Fatalf("expected MEM sort to place opencode (512M) before gotta-daemon (142M)")
	}

	// Persistence: Apply preserves rightPerf.
	w2 := newWS(t)
	defer w2.CloseSources()
	w2.Apply(&WinState{RightOpen: true, RightPage: rightPerf})
	if !w2.rightOpen || w2.rightPage != rightPerf {
		t.Fatalf("Apply failed to restore rightPerf: open=%v page=%d", w2.rightOpen, w2.rightPage)
	}

	// Second TogglePerf closes drawer.
	w.TogglePerf()
	if w.rightOpen {
		t.Fatal("second TogglePerf should close drawer")
	}
}
