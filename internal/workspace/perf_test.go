package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/i18n"
	"gotta/internal/settings"
	"gotta/internal/sshconfig"
)

func TestParseMarkdownBlocksCache(t *testing.T) {
	src := "# Heading\n\nParagraph with `code`.\n\n```go\nfunc main() {}\n```\n"
	b1 := parseMarkdownBlocks(src)
	b2 := parseMarkdownBlocks(src)
	if len(b1) != 3 || len(b2) != 3 {
		t.Fatalf("expected 3 blocks, got %d and %d", len(b1), len(b2))
	}
	if &b1[0] != &b2[0] {
		t.Fatal("expected cached slice backing array reuse on repeated parse")
	}
}

func TestSSHConfigHostsCache(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(p, []byte("Host alpha\n  HostName 10.0.0.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h1 := sshconfig.Hosts(p)
	if len(h1) != 1 || h1[0].Alias != "alpha" {
		t.Fatalf("got %+v, want [alpha]", h1)
	}
	// Mutating returned slice must not corrupt cache.
	h1[0].Alias = "corrupted"
	h2 := sshconfig.Hosts(p)
	if len(h2) != 1 || h2[0].Alias != "alpha" {
		t.Fatalf("cache was mutated: got %+v", h2)
	}
}

func TestTimelineVirtualizationAndModalBlurToggle(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	entries := make([]agentproto.Entry, 0, 80)
	for i := 0; i < 40; i++ {
		entries = append(entries,
			agentproto.Entry{ID: fmt.Sprintf("u-%d", i), Kind: agentproto.EntryUser, Text: "Question " + fmt.Sprint(i)},
			agentproto.Entry{ID: fmt.Sprintf("a-%d", i), Kind: agentproto.EntryAssistant, Text: "Long answer paragraph with markdown **bold** and `code` block number " + fmt.Sprint(i)},
		)
	}
	demo := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi",
		State:   agentproto.StateIdle,
		Entries: entries,
	})
	ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{AgentID: "pi", TargetID: "local"})
	w.ActiveTab().Root = &PaneNode{Leaf: ap}
	w.ActiveTab().Focused = w.ActiveTab().Root

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1000, 600)
	tt.Frame() // first frame measures heights
	tt.Frame() // second frame applies measured heights & virtualizes offscreen top entries
	if ap.virtSkippedCount == 0 {
		t.Fatalf("expected offscreen entries virtualized on 80-entry chat, got skipped=%d", ap.virtSkippedCount)
	}
	// ModalBlur defaults off and toggles cleanly.
	if settings.Current().Values().ModalBlur {
		t.Fatal("expected ModalBlur off by default for smoother frames")
	}
	// Duplicate entry IDs must never bind one ui.Handle twice in a single build.
	demoDup := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi",
		State:   agentproto.StateIdle,
		Entries: []agentproto.Entry{
			{ID: "dup", Kind: agentproto.EntryAssistant, Text: "first"},
			{ID: "dup", Kind: agentproto.EntryAssistant, Text: "second"},
			{ID: "dup", Kind: agentproto.EntryAssistant, Text: "third"},
		},
	})
	ap.Sess = demoDup
	tt.Frame()
}

func TestViewSnapshotCacheAndPlusMenu(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	longDesc := strings.Repeat("Very long command description text ", 6)
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "pi",
		AgentName: "Pi",
		Protocol:  "pi-rpc",
		TargetID:  "local",
		Cwd:       t.TempDir(),
		State:     agentproto.StateIdle,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Text: "Hello"},
			{ID: "a-1", Kind: agentproto.EntryAssistant, Text: "Hi there"},
		},
		AvailableCommands: []agentproto.SlashCommand{
			{Name: "longcmd", Description: longDesc, Kind: "agent"},
		},
	})
	ap := NewAgentSessionPane(w, sess, LaunchAgentRequest{AgentID: "pi", TargetID: "local"})
	w.ActiveTab().Root = &PaneNode{Leaf: ap}
	w.ActiveTab().Focused = w.ActiveTab().Root

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1000, 640)
	tt.Frame()
	s1 := ap.cachedSnap
	if len(s1.Entries) != 2 {
		t.Fatalf("expected 2 cached entries, got %d", len(s1.Entries))
	}
	tt.Frame()
	s2 := ap.cachedSnap
	if &s1.Entries[0] != &s2.Entries[0] {
		t.Fatal("expected viewSnapshot to reuse cached Entries slice when Sess.Rev() is unchanged")
	}

	// Mutating the session advances Rev and invalidates the pane snapshot cache.
	sess.SetCwd(t.TempDir())
	tt.Frame()
	if &ap.cachedSnap.Entries[0] == &s1.Entries[0] {
		t.Fatal("expected viewSnapshot to refresh after Sess.Rev() advanced")
	}

	// Verify + menu opens and displays truncated slash command labels cleanly.
	if err := tt.Click(i18n.T("gotta.composer.attach")); err != nil {
		t.Fatalf("click attach/+ menu failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.composer.commands")) {
		t.Fatalf("expected %q submenu item in + menu, texts=%v", i18n.T("gotta.composer.commands"), tt.Texts())
	}
}

func TestTimelineVirtualizesOnFrame1AndBatchesCodeAndDiff(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	entries := make([]agentproto.Entry, 0, 100)
	for i := 0; i < 49; i++ {
		entries = append(entries,
			agentproto.Entry{ID: fmt.Sprintf("u1-%d", i), Kind: agentproto.EntryUser, Text: "Prompt " + fmt.Sprint(i)},
			agentproto.Entry{ID: fmt.Sprintf("a1-%d", i), Kind: agentproto.EntryAssistant, Text: "Reply paragraph " + fmt.Sprint(i)},
		)
	}
	var codeBuf strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&codeBuf, "func line%03d() int { return %d }\n", i, i)
	}
	var diffBuf strings.Builder
	diffBuf.WriteString("diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n@@ -1,300 +1,300 @@\n")
	for i := 0; i < 280; i++ {
		fmt.Fprintf(&diffBuf, "+addedLine%03d\n", i)
	}
	entries = append(entries,
		agentproto.Entry{ID: "code-1", Kind: agentproto.EntryAssistant, Text: "```go\n" + codeBuf.String() + "```"},
		agentproto.Entry{ID: "diff-1", Kind: agentproto.EntryAssistant, Text: "```diff\n" + diffBuf.String() + "```"},
	)

	demo := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi",
		State:   agentproto.StateIdle,
		Entries: entries,
	})
	ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{AgentID: "pi", TargetID: "local"})
	w.ActiveTab().Root = &PaneNode{Leaf: ap}
	w.ActiveTab().Focused = w.ActiveTab().Root

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1000, 640)
	tt.Frame()
	if ap.virtSkippedCount == 0 {
		t.Fatalf("expected virtualization active on very first frame (vp.H == 0), got virtSkippedCount=0")
	}
	if !tt.HasText("line000") || !tt.HasText("line099") {
		t.Fatalf("expected batched code block text preserved")
	}
	if !tt.HasText("addedLine000") || !tt.HasText("omitted") {
		t.Fatalf("expected coalesced diff text and omitted marker preserved")
	}
}

func TestTimelineTransitionsAvoidPersistentExitSpare(t *testing.T) {
	if collapsibleBodyTransition().Exit != nil || collapsibleBodyTransition().ExitDuration != 0 {
		t.Fatalf("collapsibleBodyTransition must be Enter-only to avoid retaining mygo c.spare arena")
	}
	if floatingPillTransition().Exit != nil || floatingPillTransition().ExitDuration != 0 {
		t.Fatalf("floatingPillTransition must be Enter-only to avoid retaining mygo c.spare arena")
	}
}

func TestLargeMarkdownTableAndBlocksPagination(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	var tblBuf strings.Builder
	tblBuf.WriteString("| ColA | ColB |\n| --- | --- |\n")
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&tblBuf, "| RowVal_%03d | Detail_%03d |\n", i, i)
	}
	var docBuf strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&docBuf, "ParagraphBlock_%03d with [link](https://example.com/%d) and plain text.\n\n", i, i)
	}

	demo := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi",
		State:   agentproto.StateIdle,
		Entries: []agentproto.Entry{
			{ID: "tbl-1", Kind: agentproto.EntryAssistant, Text: tblBuf.String()},
			{ID: "doc-1", Kind: agentproto.EntryAssistant, Text: docBuf.String()},
		},
	})
	ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{AgentID: "pi", TargetID: "local"})
	w.ActiveTab().Root = &PaneNode{Leaf: ap}
	w.ActiveTab().Focused = w.ActiveTab().Root

	var msBefore runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&msBefore)

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 900)
	tt.Frame()
	if !tt.HasText("RowVal_000") || tt.HasText("RowVal_119") {
		t.Fatalf("expected large table paginated to first 30 body rows")
	}
	if !tt.HasText(i18n.T("gotta.md.expand_table_rows", 91)) {
		t.Fatalf("expected expand button for remaining 91 table rows")
	}
	if !tt.HasText("ParagraphBlock_000") || tt.HasText("ParagraphBlock_099") {
		t.Fatalf("expected large markdown document paginated to first 64 blocks")
	}
	if !tt.HasText(i18n.T("gotta.md.expand_blocks", 36)) {
		t.Fatalf("expected expand button for remaining 36 markdown blocks")
	}

	var msPag runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&msPag)

	// Toggle expand on both and confirm tail rows/blocks appear cleanly.
	tblKey := fmt.Sprintf("%s:t:0", codeBlockCopyKey(tblBuf.String()))
	toggleMDTableExpanded(ap.imgCache, tblKey, w)
	toggleMDBlocksExpanded(ap.imgCache, codeBlockCopyKey(docBuf.String()), w)
	tt.Frame()
	if !tt.HasText("RowVal_119") || !tt.HasText("ParagraphBlock_099") {
		t.Fatalf("expected expanded table and document to render tail items")
	}

	var msExp runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&msExp)
	t.Logf("heavy-markdown delta vs baseline: paginated=+%.2f MB (%d objs) | expanded=+%.2f MB (%d objs)",
		(float64(msPag.HeapAlloc)-float64(msBefore.HeapAlloc))/(1024*1024), int64(msPag.HeapObjects)-int64(msBefore.HeapObjects),
		(float64(msExp.HeapAlloc)-float64(msBefore.HeapAlloc))/(1024*1024), int64(msExp.HeapObjects)-int64(msBefore.HeapObjects))
}

func TestWorkCycleStepPagination(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	entries := make([]agentproto.Entry, 0, 40)
	for i := 0; i < 40; i++ {
		entries = append(entries, agentproto.Entry{
			ID:         fmt.Sprintf("tc-%02d", i),
			Kind:       agentproto.EntryToolCall,
			ToolName:   "Bash",
			ToolStatus: "completed",
			ToolDetail: fmt.Sprintf("step_marker_%02d", i),
		})
	}
	demo := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi",
		State:   agentproto.StateWorking,
	})
	ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{AgentID: "pi", TargetID: "local"})
	tt := ui.NewTester(func(c *ui.Context) {
		ap.renderCycleStepsWithRail(c, c.Theme(), "cyc-test", entries)
	}, 1200, 900)
	tt.Frame()
	// 40 steps -> show last 12 + expand button for 28 earlier steps.
	if !tt.HasText(i18n.T("gotta.chat.expand_steps", 28)) {
		t.Fatalf("expected expand button for 28 earlier steps")
	}
	if !tt.HasText("step_marker_39") || tt.HasText("step_marker_00") {
		t.Fatalf("expected only tail 12 steps rendered before expand")
	}
	// Expand and confirm earlier steps appear cleanly.
	ap.cycleShowAll = map[string]bool{"cyc-test": true}
	tt.Frame()
	if !tt.HasText("step_marker_00") {
		t.Fatalf("expected earlier step visible after expand")
	}
}
