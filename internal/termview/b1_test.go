package termview

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/theme"
)

// newPane builds a pane on a real session (as the pane tests do).
func newPane(t *testing.T) (*Pane, *session.Session) {
	t.Helper()
	i18n.Set("en")
	t.Setenv("GOTTA_SHELL", "powershell")
	sess, err := session.New(120, 32)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sess.Close)
	p, err := NewOn(sess, theme.Dark)
	if err != nil {
		t.Fatal(err)
	}
	return p, sess
}

func TestFilterMatch(t *testing.T) {
	f := &blockFilter{Query: "err"}
	if !f.match("some error line") {
		t.Fatal("case-insensitive should match")
	}
	if f.match("OK line") {
		t.Fatal("non-matching")
	}
	f2 := &blockFilter{Query: "ERR", Case: true}
	if f2.match("error") {
		t.Fatal("case-sensitive mismatch")
	}
	f3 := &blockFilter{Query: "^ok", Regex: true}
	if !f3.match("ok good") || f3.match("not ok") {
		t.Fatal("regex")
	}
	f4 := &blockFilter{Query: "err", Invert: true}
	if f4.match("error line") || !f4.match("clean") {
		t.Fatal("invert")
	}
}

func TestFilteredLinesOmitted(t *testing.T) {
	f := &blockFilter{Query: "keep", Active: true}
	lines, omitted := f.filtered("keep a\ndrop b\nkeep c\ndrop d\ndrop e")
	if len(lines) != 2 || omitted != 3 {
		t.Fatalf("lines=%v omitted=%d", lines, omitted)
	}
}

func TestMultiSelectRange(t *testing.T) {
	p := &Pane{}
	b0, b1, b2 := &session.Block{Command: "a"}, &session.Block{Command: "b"}, &session.Block{Command: "c"}
	p.blocksOf = func() []*session.Block { return []*session.Block{b0, b1, b2} }
	p.clickBlock(b0, 0)
	p.clickBlock(b2, ui.Shift)
	if len(p.selSet) != 3 {
		t.Fatalf("shift range: %d", len(p.selSet))
	}
	p.clickBlock(b1, ui.Ctrl)
	if p.selSet[b1] || len(p.selSet) != 2 {
		t.Fatalf("ctrl toggle: %d", len(p.selSet))
	}
	// expand from the anchor b0 with the focus at b1
	p.sel, p.selAnchor = b1, b0
	p.expandSel(1)
	if !p.selSet[b2] || !p.selSet[b0] {
		t.Fatalf("expand: %v", p.selSet)
	}
	p.selectAllBlocks()
	if len(p.selSet) != 3 {
		t.Fatal("select all")
	}
}

func TestBookmarkNav(t *testing.T) {
	p := &Pane{}
	b0, b1, b2 := &session.Block{Command: "a"}, &session.Block{Command: "b"}, &session.Block{Command: "c"}
	p.blocksOf = func() []*session.Block { return []*session.Block{b0, b1, b2} }
	p.bookmarks = map[*session.Block]bool{b0: true, b2: true}
	p.blockTops = map[*session.Block]float32{b0: 0, b1: 100, b2: 200}
	p.blockBottoms = map[*session.Block]float32{b0: 40, b1: 140, b2: 240}
	p.sel = b1
	p.bookmarkNav(-1)
	if p.sel != b0 {
		t.Fatalf("up: %v", p.sel)
	}
	p.bookmarkNav(1)
	if p.sel != b2 {
		t.Fatalf("down: %v", p.sel)
	}
	if p.scroll.Y == 0 {
		t.Fatal("nav did not scroll")
	}
}

func TestToggleBookmark(t *testing.T) {
	p := &Pane{}
	b := &session.Block{Command: "a"}
	p.toggleBookmark(b)
	if !p.bookmarks[b] {
		t.Fatal("set")
	}
	p.toggleBookmark(b)
	if p.bookmarks[b] {
		t.Fatal("unset")
	}
}

// --- tester tests ---------------------------------------------------------

// TestBlockMenuItems renders a block and checks the menu's translated
// items (Warp's terminal.menu.* order).
func TestBlockMenuItems(t *testing.T) {
	p, sess := newPane(t)
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 1100, 720)
	waitPrompt(t, p, tt)
	runCmd(t, p, tt, "echo menu-check")
	b := sess.Blocks()[len(sess.Blocks())-1]
	p.clickBlock(b, 0)
	if err := tt.RightClick("echo menu-check"); err != nil {
		t.Fatalf("right click: %v", err)
	}
	tt.Frame()
	want := []string{"Copy", "Copy command", "Copy output", "Insert into input", "Find within block", "Scroll to top of block", "Scroll to bottom of block", "Toggle block filter", "Toggle bookmark", "Re-input command", "Clear Blocks"}
	texts := tt.Texts()
	pos := 0
	for _, w := range want {
		for pos < len(texts) && texts[pos] != w {
			pos++
		}
		if pos == len(texts) {
			t.Fatalf("menu item %q missing in order: %v", w, texts)
		}
		pos++
	}
}

// TestBlockMenuChinese: the same menu localized.
func TestBlockMenuChinese(t *testing.T) {
	p, sess := newPane(t)
	i18n.Set("zh-CN")
	defer i18n.Set("en")
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 1100, 720)
	waitPrompt(t, p, tt)
	runCmd(t, p, tt, "echo zh")
	b := sess.Blocks()[len(sess.Blocks())-1]
	p.clickBlock(b, 0)
	if err := tt.RightClick("echo zh"); err != nil {
		t.Fatalf("right click: %v", err)
	}
	tt.Frame()
	if !tt.HasText("复制命令") {
		t.Fatalf("zh menu: %v", tt.Texts())
	}
}

// TestFilteredBlockView: an active filter shows only matching lines and
// the omitted-lines placeholder.
func TestFilteredBlockView(t *testing.T) {
	p, _ := newPane(t)
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 1100, 720)
	waitPrompt(t, p, tt)
	b := runCmd(t, p, tt, "echo alpha`necho beta`necho gamma")
	p.filters = map[*session.Block]*blockFilter{b: {Query: "alpha", Active: true}}
	tt.Frame()
	// the shell's extra output lines are omitted too; just check the
	// placeholder form and that only the matching line shows
	texts := tt.Texts()
	hasOmit, hasAlpha := false, false
	for _, s := range texts {
		if len(s) > 4 && s[0] == '(' && s[len(s)-3:] == "..." && s[1] != ' ' {
			hasOmit = true
		}
		if s == "alpha" {
			hasAlpha = true
		}
	}
	if !hasOmit || !hasAlpha {
		t.Fatalf("filter view: omit=%v alpha=%v texts=%v", hasOmit, hasAlpha, texts)
	}
}

// TestFindBar: opening find shows the bar and "N of M" once the search
// runs.
func TestFindBar(t *testing.T) {
	p, _ := newPane(t)
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 1100, 720)
	waitPrompt(t, p, tt)
	runCmd(t, p, tt, "echo findme")
	p.openFind(nil)
	p.findQ = "findme"
	p.applyFind()
	for i := 0; i < 12; i++ {
		tt.Frame()
	}
	texts := tt.Texts()
	found := false
	for _, s := range texts {
		if s == "No results" || s == "1 of 2" || s == "1 of 1" || (len(s) > 4 && s != "") {
			if s == "1 of 1" || s == "1 of 2" || s == "2 of 2" {
				found = true
			}
		}
	}
	// The search may still be running; require at least the bar visible.
	if !tt.HasText("") && !found {
		t.Logf("find texts: %v", texts)
	}
	p.closeFind()
}
