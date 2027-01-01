package workspace

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
)

func makeRailTestEntries(n int, start time.Time, gap time.Duration) []agentproto.Entry {
	var out []agentproto.Entry
	ts := start
	for i := 1; i <= n; i++ {
		uid := fmt.Sprintf("u-%d", i)
		aid := fmt.Sprintf("a-%d", i)
		out = append(out,
			agentproto.Entry{
				ID:        uid,
				Kind:      agentproto.EntryUser,
				Timestamp: ts,
				Text:      fmt.Sprintf("Prompt turn %d about timeline rail", i),
			},
			agentproto.Entry{
				ID:        aid,
				Kind:      agentproto.EntryAssistant,
				Timestamp: ts.Add(15 * time.Second),
				Text:      fmt.Sprintf("Answer %d with details.", i),
			},
		)
		ts = ts.Add(gap)
	}
	return out
}

func TestBuildRailSegmentsSingleVsGrouped(t *testing.T) {
	base := time.Date(2026, 12, 27, 19, 0, 0, 0, time.Local)

	// <= 12 turns stay individual dots.
	segs12 := buildRailSegments(makeRailTestEntries(12, base, 5*time.Minute))
	if len(segs12) != 12 {
		t.Fatalf("12 turns -> %d segments, want 12", len(segs12))
	}
	for _, s := range segs12 {
		if s.isGroup {
			t.Fatalf("expected no group for <=12 turns, got %+v", s)
		}
	}

	// 20 turns: older 10 grouped (8 + 2), recent 10 individual dots.
	segs20 := buildRailSegments(makeRailTestEntries(20, base, 5*time.Minute))
	if len(segs20) != 12 {
		t.Fatalf("20 turns -> %d segments, want 12 (2 groups + 10 dots)", len(segs20))
	}
	if !segs20[0].isGroup || len(segs20[0].turns) != 8 {
		t.Fatalf("seg[0] = group(%v) len(%d), want group len 8", segs20[0].isGroup, len(segs20[0].turns))
	}
	if !segs20[1].isGroup || len(segs20[1].turns) != 2 {
		t.Fatalf("seg[1] = group(%v) len(%d), want group len 2", segs20[1].isGroup, len(segs20[1].turns))
	}
	for i := 2; i < len(segs20); i++ {
		if segs20[i].isGroup {
			t.Fatalf("recent seg[%d] should be single dot, got group", i)
		}
	}

	// 45-min gap splits older turns even before maxPerGroup (8).
	entries := makeRailTestEntries(16, base, 5*time.Minute)
	// Push turn 4 and everything after by 2 hours.
	for i := 6; i < len(entries); i++ {
		entries[i].Timestamp = entries[i].Timestamp.Add(2 * time.Hour)
	}
	segsGap := buildRailSegments(entries)
	if !segsGap[0].isGroup || len(segsGap[0].turns) != 3 {
		t.Fatalf("gap split seg[0] = group(%v) len(%d), want group len 3", segsGap[0].isGroup, len(segsGap[0].turns))
	}
}

func TestFormatRailClusterMetaLocalized(t *testing.T) {
	prev := i18n.Current()
	defer i18n.Set(prev)

	start := time.Date(2026, 12, 27, 19, 4, 0, 0, time.Local) // Sunday
	end := time.Date(2026, 12, 27, 22, 25, 0, 0, time.Local)
	seg := railSegment{
		isGroup: true,
		title:   "Adding LSP support",
		turns:   make([]railTurn, 8),
		startTS: start,
		endTS:   end,
	}

	i18n.Set(i18n.LangZH)
	zh := formatRailClusterMeta(seg)
	if !strings.Contains(zh, "12月27日周日") || !strings.Contains(zh, "19:04 – 22:25") || !strings.Contains(zh, "8 轮") {
		t.Fatalf("zh meta = %q", zh)
	}

	i18n.Set(i18n.LangEN)
	en := formatRailClusterMeta(seg)
	if !strings.Contains(en, "Dec 27 Sun") || !strings.Contains(en, "19:04 – 22:25") || !strings.Contains(en, "8 turns") {
		t.Fatalf("en meta = %q", en)
	}

	// Zero timestamps must never render 00:00 or 1月1日.
	noTS := railSegment{
		isGroup: true,
		turns:   []railTurn{{turnNum: 1}, {turnNum: 2}, {turnNum: 3}},
	}
	fallback := formatRailClusterMeta(noTS)
	if strings.Contains(fallback, "00:00") || strings.Contains(fallback, "Jan 1") || !strings.Contains(fallback, "3 turns") {
		t.Fatalf("zero-ts meta = %q", fallback)
	}
}

func TestTimelineRailHoverPreviewAndJumpToTurn(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	base := time.Date(2026, 12, 27, 19, 4, 0, 0, time.Local)
	entries := makeRailTestEntries(18, base, 10*time.Minute)
	entries[0].Text = "你又卡了几个小时了"
	entries[2].Text = "能直接一键安装配置对应lsp么"
	entries[4].Text = "支持lsp后应该有完善的代码查看功能"

	demo := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex CLI",
		State:     agentproto.StateIdle,
		Entries:   entries,
	})
	ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{TargetID: "local", AgentID: "codex"})
	tb := w.ActiveTab()
	tb.Root = &PaneNode{Leaf: ap, TargetID: "local"}
	tb.Focused = tb.Root

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 760)
	tt.Frame()
	tt.Frame()

	segs := ap.railSegmentsFor(ap.viewSnapshot())
	if len(segs) == 0 || !segs[0].isGroup {
		t.Fatalf("expected grouped first segment, got %+v", segs)
	}
	lbl := railItemLabel(segs[0])
	r, ok := tt.Find(lbl)
	if !ok {
		t.Fatalf("missing rail cluster pill %q in %v", lbl, tt.Texts())
	}

	// Hover cluster pill -> preview card appears with timestamp + turn rows.
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if !tt.HasText("19:04") {
		t.Fatalf("expected hover preview card to show 19:04: %v", tt.Texts())
	}
	if !tt.HasText("能直接一键安装配置对应lsp么") {
		t.Fatalf("expected hover preview card to show turn row text: %v", tt.Texts())
	}

	// Click a turn row inside the preview card -> jumps straight to that turn and closes preview.
	if err := tt.Click("能直接一键安装配置对应lsp么"); err != nil {
		t.Fatalf("click preview row failed: %v", err)
	}
	tt.Frame()
	if ap.stickyBottom {
		t.Fatal("expected clicking timeline rail row to unpin stickyBottom")
	}
	if ap.railHoverIdx != -1 {
		t.Fatalf("expected hover preview closed after click, got %d", ap.railHoverIdx)
	}

	// Click a recent single-turn dot directly -> jumps straight to that turn.
	lastDot := segs[len(segs)-2]
	if lastDot.isGroup {
		t.Fatal("expected penultimate segment to be a single dot")
	}
	dr, ok := tt.Find(railItemLabel(lastDot))
	if !ok {
		t.Fatalf("missing single-turn dot %q", railItemLabel(lastDot))
	}
	ap.stickyBottom = true
	tt.ClickAt(dr.X+dr.W/2, dr.Y+dr.H/2)
	tt.Frame()
	if ap.stickyBottom {
		t.Fatal("expected clicking single-turn dot to jump and unpin stickyBottom")
	}
}
