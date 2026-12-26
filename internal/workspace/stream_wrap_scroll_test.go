package workspace

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
)

func TestStreamingPartialMarkdownPrefixTableAndProgression(t *testing.T) {
	// Direct unit table for isPartialStreamingBlockPrefix.
	for _, wantTrue := range []string{
		"-", "*", "+", "`", "``", ">",
		"#", "##", "###", "####", "#####", "######",
		"1.", "9.", "12.", "999.",
	} {
		if !isPartialStreamingBlockPrefix(wantTrue) {
			t.Fatalf("isPartialStreamingBlockPrefix(%q) = false, want true", wantTrue)
		}
	}
	for _, wantFalse := range []string{
		"", "#######", "1000.", "a.", ".", "1", "hello", "- item", "## title", "```", "1. item",
	} {
		if isPartialStreamingBlockPrefix(wantFalse) {
			t.Fatalf("isPartialStreamingBlockPrefix(%q) = true, want false", wantFalse)
		}
	}

	// Mid-document lines (not the final trailing line) must NOT trigger streaming split.
	mid := parseMarkdownBlocks("第一行\n-\n第三行")
	if len(mid) != 1 || mid[0].text != "第一行 - 第三行" {
		t.Fatalf("non-trailing '-' should remain normal paragraph join, got %+v", mid)
	}

	// Token-by-token streaming progression: block 0 ("总结：") must NEVER absorb
	// partial prefixes ("-", "1.", "`", "``", "##") before they complete.
	steps := []string{
		"总结：",
		"总结：\n",
		"总结：\n-",
		"总结：\n- ",
		"总结：\n- 第一项",
		"总结：\n- 第一项\n1.",
		"总结：\n- 第一项\n1. ",
		"总结：\n- 第一项\n1. 第二项",
		"总结：\n- 第一项\n1. 第二项\n#",
		"总结：\n- 第一项\n1. 第二项\n##",
		"总结：\n- 第一项\n1. 第二项\n## 小节",
		"总结：\n- 第一项\n1. 第二项\n## 小节\n`",
		"总结：\n- 第一项\n1. 第二项\n## 小节\n``",
		"总结：\n- 第一项\n1. 第二项\n## 小节\n```go\nfmt.Println(1)\n```",
	}
	for idx, src := range steps {
		blks := parseMarkdownBlocks(src)
		if len(blks) == 0 {
			t.Fatalf("step %d (%q): got 0 blocks", idx, src)
		}
		if blks[0].kind != mdParagraph || blks[0].text != "总结：" {
			t.Fatalf("step %d (%q): block 0 polluted = %+v, want paragraph '总结：'", idx, src, blks[0])
		}
	}
}

func TestStreamingLineWrapScrollEdgeCasesAndVirtualization(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	// 1. Crossing from non-scrollable (MaxY == 0) to scrollable (MaxY > 0) on a wrap
	// must land directly at scroll.Y == scroll.MaxY on the SAME frame.
	snap := agentproto.Snapshot{
		AgentID:   "pi",
		AgentName: "Pi",
		Protocol:  "Pi RPC",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		State:     agentproto.StateWorking,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Text: "写一段说明"},
			{ID: "a-1", Kind: agentproto.EntryAssistant, Text: "开场第一行。"},
		},
	}
	sess := agentproto.NewProxySession(snap, stubProxyBackend{})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "pi",
		Cwd:      snap.Cwd,
	})
	tt := ui.NewTester(func(c *ui.Context) { pane.View(c) }, 720, 420)
	tt.Frame()
	if pane.scroll.MaxY != 0 {
		t.Fatalf("expected short initial conversation non-scrollable, got MaxY=%v", pane.scroll.MaxY)
	}

	// Stream incrementally until MaxY crosses > 0 and keeps wrapping line by line.
	crossed := false
	for i := 0; i < 18; i++ {
		snap.Entries[1].Text += "这是一段持续流式输出的中文换行文本内容，用于验证换行瞬间不会出现视口跳动。"
		sess.ApplyRemoteSnapshot(snap)
		tt.Frame()
		if pane.scroll.MaxY > 0 {
			crossed = true
		}
		if pane.scroll.Y != pane.scroll.MaxY {
			t.Fatalf("wrap frame %d: scroll.Y=%v != MaxY=%v (1-frame jump!)", i, pane.scroll.Y, pane.scroll.MaxY)
		}
		// Second settled frame without new data must also hold exact same scroll position (no oscillation).
		prevY := pane.scroll.Y
		tt.Frame()
		if pane.scroll.Y != pane.scroll.MaxY || pane.scroll.Y != prevY {
			t.Fatalf("settled frame %d oscillated: prevY=%v curY=%v MaxY=%v", i, prevY, pane.scroll.Y, pane.scroll.MaxY)
		}
	}
	if !crossed {
		t.Fatal("expected streaming output to exceed viewport height")
	}

	// 2. Composer TextArea growth (1 line -> multi-line) while stickyBottom=true
	// keeps timeline glued to the bottom on the very same frame.
	pane.Prompt = strings.Repeat("多行输入框换行测试内容 ", 28)
	tt.Frame()
	if pane.scroll.Y != pane.scroll.MaxY {
		t.Fatalf("composer wrap caused timeline desync: scroll.Y=%v != MaxY=%v", pane.scroll.Y, pane.scroll.MaxY)
	}

	// 3. When user explicitly scrolls up, neither streaming wraps nor composer typing
	// may yank scroll.Y back to bottom.
	pane.stickyBottom = true
	pane.prevMaxY = pane.scroll.MaxY
	pane.scroll.Y = 12
	tt.Frame()
	if pane.stickyBottom {
		t.Fatal("expected stickyBottom=false after scrolling up to Y=12")
	}
	savedY := pane.scroll.Y
	snap.Entries[1].Text += "\n\n" + strings.Repeat("用户已上滚时追加的新输出段落。", 10)
	sess.ApplyRemoteSnapshot(snap)
	pane.Prompt += "\n继续输入新行"
	tt.Frame()
	if pane.stickyBottom {
		t.Fatal("streaming/typing while scrolled up must not re-enable stickyBottom")
	}
	if pane.scroll.Y > savedY+1 {
		t.Fatalf("scrolled-up viewport yanked down: got Y=%v, want <= %v", pane.scroll.Y, savedY)
	}
}

func TestStreamingWrapStabilityUnderLongChatVirtualization(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	now := time.Now()
	entries := make([]agentproto.Entry, 0, 64)
	for i := 0; i < 30; i++ {
		entries = append(entries,
			agentproto.Entry{
				ID:        fmt.Sprintf("u-%d", i),
				Kind:      agentproto.EntryUser,
				Timestamp: now.Add(time.Duration(i*2) * time.Second),
				Text:      fmt.Sprintf("User message %d with enough text to occupy vertical space.", i),
			},
			agentproto.Entry{
				ID:        fmt.Sprintf("a-%d", i),
				Kind:      agentproto.EntryAssistant,
				Timestamp: now.Add(time.Duration(i*2+1) * time.Second),
				Text:      fmt.Sprintf("Assistant reply %d:\n\n> quoted %s\n\n- bullet %s", i, strings.Repeat("token", 12), strings.Repeat("word", 14)),
			},
		)
	}
	snap := agentproto.Snapshot{
		AgentID:   "pi",
		AgentName: "Pi",
		Protocol:  "Pi RPC",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		State:     agentproto.StateWorking,
		Entries:   entries,
	}
	sess := agentproto.NewProxySession(snap, stubProxyBackend{})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "pi",
		Cwd:      snap.Cwd,
	})
	tt := ui.NewTester(func(c *ui.Context) { pane.View(c) }, 760, 440)
	tt.Frame()
	tt.Frame()
	tt.Frame()

	if pane.virtSkippedCount == 0 {
		t.Fatalf("expected long-chat virtualization active (virtSkippedCount > 0), got 0")
	}
	if pane.scroll.Y != pane.scroll.MaxY {
		t.Fatalf("initial virtualized scroll.Y=%v != MaxY=%v", pane.scroll.Y, pane.scroll.MaxY)
	}

	// Stream new lines into the final assistant entry while virtualization is active.
	lastIdx := len(snap.Entries) - 1
	for step := 0; step < 6; step++ {
		snap.Entries[lastIdx].Text += "\n\n" + strings.Repeat("长对话虚拟化流式换行输出测试。", 8)
		sess.ApplyRemoteSnapshot(snap)
		tt.Frame()
		if pane.scroll.Y != pane.scroll.MaxY {
			t.Fatalf("virtualized wrap step %d: scroll.Y=%v != MaxY=%v", step, pane.scroll.Y, pane.scroll.MaxY)
		}
	}
}

func TestLongUnbreakableTokensWrapInsideMarkdownAndEntryRows(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	longTok := strings.Repeat("VeryLongUnbreakableIdentifierSegment", 8)
	snap := agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex",
		Protocol:  "Codex RPC",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		State:     agentproto.StateIdle,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Text: longTok},
			{ID: "th-1", Kind: agentproto.EntryThought, Text: longTok},
			{
				ID:   "pl-1",
				Kind: agentproto.EntryPlan,
				PlanSteps: []agentproto.PlanStep{
					{Title: longTok, Status: "in_progress"},
				},
			},
			{
				ID:   "a-1",
				Kind: agentproto.EntryAssistant,
				Text: "> " + longTok + "\n\n- " + longTok,
			},
		},
	}
	pane := NewAgentSessionPane(w, agentproto.NewDemoSession(snap), LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "codex",
		Cwd:      snap.Cwd,
	})
	pane.expanded["th-1"] = true
	pane.expanded["pl-1"] = true
	pane.cycleOpen["cyc-th-1"] = true

	tt := ui.NewTester(func(c *ui.Context) { pane.View(c) }, 420, 640)
	tt.Frame()
	if !tt.HasText(longTok) {
		t.Fatalf("expected long token rendered cleanly inside narrow pane")
	}
}
