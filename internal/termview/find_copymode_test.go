package termview

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/theme"
)

func newBareTestPaneWithContent(t *testing.T, content string) (*Pane, *ui.Tester) {
	t.Helper()
	i18n.Set("en")
	fonts.Register()
	st := &bareCopyTestStream{exited: make(chan struct{})}
	sess, err := session.NewStream(st, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sess.Close)
	p, err := NewOn(sess, theme.Dark)
	if err != nil {
		t.Fatal(err)
	}
	sess.InitTerm().Feed([]byte(content))
	// Wait for InitTerm to reflect the last non-empty line.
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(content, "\r\n", "\n")), "\n")
	sentinel := lines[len(lines)-1]
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(sess.InitTerm().Text(), sentinel) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(sess.InitTerm().Text(), sentinel) {
		t.Fatalf("terminal did not receive content %q: got %q", sentinel, sess.InitTerm().Text())
	}
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 800, 480)
	tt.Frame()
	return p, tt
}

func TestBarePaneFindBarSearchStepAndEscape(t *testing.T) {
	p, tt := newBareTestPaneWithContent(t,
		"first needle alpha\r\nmiddle line\r\nsecond needle beta\r\nthird needle gamma\r\n")

	p.OpenFind()
	tt.Frame()
	if !p.FindOpen() {
		t.Fatal("expected FindOpen() == true")
	}

	p.OpenFindQ("needle")
	var sel, total int
	for i := 0; i < 20; i++ {
		tt.Frame()
		sel, total = p.FindStatus()
		if total == 3 && !p.Sess.InitTerm().SearchStatus().Searching {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if total != 3 || sel < 1 || sel > 3 {
		t.Fatalf("FindStatus() = (%d, %d), want sel in 1..3, total=3", sel, total)
	}
	if !tt.HasText(i18n.T("gotta.find.of", sel, total)) {
		t.Fatalf("find bar missing counter %q in %v", i18n.T("gotta.find.of", sel, total), tt.Texts())
	}

	// Enter advances to next match; Shift+Enter steps back.
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	selNext, _ := p.FindStatus()
	if selNext == sel {
		t.Fatalf("Enter did not step match: before=%d after=%d", sel, selNext)
	}
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Frame()
	selBack, _ := p.FindStatus()
	if selBack != sel {
		t.Fatalf("Shift+Enter did not return to previous match: got=%d want=%d", selBack, sel)
	}

	// Escape closes find bar and ends terminal search.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if p.FindOpen() {
		t.Fatal("Escape did not close find bar")
	}
	if st := p.Sess.InitTerm().SearchStatus(); st.Text != "" || st.Total != 0 {
		t.Fatalf("terminal search remained active after close: %+v", st)
	}
}

func TestBarePaneFindNoMatches(t *testing.T) {
	p, tt := newBareTestPaneWithContent(t, "hello world\r\nsecond line\r\n")
	p.OpenFindQ("unmatched-xyz-999")
	for i := 0; i < 10; i++ {
		tt.Frame()
		if !p.Sess.InitTerm().SearchStatus().Searching {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	sel, total := p.FindStatus()
	if sel != 0 || total != 0 {
		t.Fatalf("FindStatus = (%d, %d), want (0, 0)", sel, total)
	}
	if !tt.HasText(i18n.T("gotta.find.no_matches")) {
		t.Fatalf("expected %q in find bar texts: %v", i18n.T("gotta.find.no_matches"), tt.Texts())
	}
	p.CloseFind()
}

func TestCopyModeToggleEnterExitAndCancel(t *testing.T) {
	p, tt := newBareTestPaneWithContent(t, "line one\r\nline two\r\nline three\r\n")
	copied := ""
	p.OnCopy = func(text string) { copied = text }

	p.ToggleCopyMode()
	tt.Frame()
	if !p.InCopyMode() {
		t.Fatal("expected InCopyMode() == true after ToggleCopyMode")
	}
	if !tt.HasText(i18n.T("gotta.copymode.mode_copy")) {
		t.Fatalf("expected COPY badge in %v", tt.Texts())
	}

	// 'q' exits without copying.
	p.CopyModeHandleKey(0, ui.KeyQ)
	tt.Frame()
	if p.InCopyMode() || copied != "" {
		t.Fatalf("q should exit without copying: inCopy=%v copied=%q", p.InCopyMode(), copied)
	}

	// Esc also exits without copying.
	p.EnterCopyMode()
	tt.Frame()
	p.CopyModeHandleKey(0, ui.KeyEscape)
	tt.Frame()
	if p.InCopyMode() || copied != "" {
		t.Fatalf("Esc should exit without copying: inCopy=%v copied=%q", p.InCopyMode(), copied)
	}
}

func TestCopyModeVimMotions(t *testing.T) {
	content := strings.Join([]string{
		"alpha beta gamma",
		"  indented foo-bar baz",
		"row03", "row04", "row05", "row06", "row07", "row08", "row09", "row10",
		"row11", "row12", "row13", "row14", "row15", "row16", "row17", "row18",
	}, "\r\n") + "\r\n"
	p, _ := newBareTestPaneWithContent(t, content)
	p.EnterCopyMode()
	p.copyMode.viewRows = 6

	// 'g' jumps to top (0, 0).
	p.CopyModeHandleKey(0, ui.KeyG)
	if r, c := p.CopyModeCursor(); r != 0 || c != 0 {
		t.Fatalf("after g: (%d,%d), want (0,0)", r, c)
	}
	// 'l', Right, 'h', Left.
	p.CopyModeHandleKey(0, ui.KeyL)
	p.CopyModeHandleKey(0, ui.KeyRight)
	if r, c := p.CopyModeCursor(); r != 0 || c != 2 {
		t.Fatalf("after l/Right: (%d,%d), want (0,2)", r, c)
	}
	p.CopyModeHandleKey(0, ui.KeyH)
	p.CopyModeHandleKey(0, ui.KeyLeft)
	if r, c := p.CopyModeCursor(); r != 0 || c != 0 {
		t.Fatalf("after h/Left: (%d,%d), want (0,0)", r, c)
	}
	// 'w' advances word starts: alpha -> beta -> gamma.
	p.CopyModeHandleKey(0, ui.KeyW)
	if r, c := p.CopyModeCursor(); r != 0 || c != 6 {
		t.Fatalf("after 1st w: (%d,%d), want (0,6)", r, c)
	}
	p.CopyModeHandleKey(0, ui.KeyW)
	if r, c := p.CopyModeCursor(); r != 0 || c != 11 {
		t.Fatalf("after 2nd w: (%d,%d), want (0,11)", r, c)
	}
	// 'e' moves to end of word ("gamma" ends at col 15).
	p.CopyModeHandleKey(0, ui.KeyE)
	if r, c := p.CopyModeCursor(); r != 0 || c != 15 {
		t.Fatalf("after e: (%d,%d), want (0,15)", r, c)
	}
	// 'b' moves back to start of "gamma" (col 11), then "beta" (col 6).
	p.CopyModeHandleKey(0, ui.KeyB)
	if r, c := p.CopyModeCursor(); r != 0 || c != 11 {
		t.Fatalf("after 1st b: (%d,%d), want (0,11)", r, c)
	}
	p.CopyModeHandleKey(0, ui.KeyB)
	if r, c := p.CopyModeCursor(); r != 0 || c != 6 {
		t.Fatalf("after 2nd b: (%d,%d), want (0,6)", r, c)
	}
	// '$' goes to line end (15), '0' returns to col 0.
	p.CopyModeHandleKey(ui.Shift, ui.Key4)
	if r, c := p.CopyModeCursor(); r != 0 || c != 15 {
		t.Fatalf("after $: (%d,%d), want (0,15)", r, c)
	}
	p.CopyModeHandleKey(0, ui.Key0)
	if r, c := p.CopyModeCursor(); r != 0 || c != 0 {
		t.Fatalf("after 0: (%d,%d), want (0,0)", r, c)
	}
	// 'j' moves down to row 1, '^' moves to first non-space (col 2).
	p.CopyModeHandleKey(0, ui.KeyJ)
	p.CopyModeHandleKey(ui.Shift, ui.Key6)
	if r, c := p.CopyModeCursor(); r != 1 || c != 2 {
		t.Fatalf("after j/^: (%d,%d), want (1,2)", r, c)
	}
	// 'k' moves back up to row 0.
	p.CopyModeHandleKey(0, ui.KeyK)
	if r, _ := p.CopyModeCursor(); r != 0 {
		t.Fatalf("after k: row=%d, want 0", r)
	}
	// Ctrl+d moves half-page down (3 rows), Ctrl+u moves half-page up.
	p.CopyModeHandleKey(ui.Ctrl, ui.KeyD)
	if r, _ := p.CopyModeCursor(); r != 3 {
		t.Fatalf("after Ctrl+d: row=%d, want 3", r)
	}
	p.CopyModeHandleKey(ui.Ctrl, ui.KeyU)
	if r, _ := p.CopyModeCursor(); r != 0 {
		t.Fatalf("after Ctrl+u: row=%d, want 0", r)
	}
	// PgDn moves down viewRows-1 (5), PgUp moves back up.
	p.CopyModeHandleKey(0, ui.KeyPageDown)
	if r, _ := p.CopyModeCursor(); r != 5 {
		t.Fatalf("after PgDn: row=%d, want 5", r)
	}
	p.CopyModeHandleKey(0, ui.KeyPageUp)
	if r, _ := p.CopyModeCursor(); r != 0 {
		t.Fatalf("after PgUp: row=%d, want 0", r)
	}
	// 'G' jumps to bottom row (17).
	p.CopyModeHandleKey(ui.Shift, ui.KeyG)
	if r, _ := p.CopyModeCursor(); r != 17 {
		t.Fatalf("after G: row=%d, want 17", r)
	}
}

func TestCopyModeVisualCharLineAndCurrentLineYank(t *testing.T) {
	p, tt := newBareTestPaneWithContent(t, "hello world\r\nsecond line here\r\nthird line end\r\n")
	var got string
	p.OnCopy = func(text string) { got = text }

	// 1. No selection + Enter copies current line and exits.
	p.EnterCopyMode()
	tt.Frame()
	p.CopyModeHandleKey(0, ui.KeyG)     // row 0 ("hello world")
	p.CopyModeHandleKey(0, ui.KeyEnter) // yank line
	tt.Frame()
	if p.InCopyMode() || got != "hello world" || tt.Clipboard() != "hello world" {
		t.Fatalf("no-sel Enter: inCopy=%v onCopy=%q clip=%q", p.InCopyMode(), got, tt.Clipboard())
	}

	// 2. Character visual selection ('v') + 'w' + 'e' + 'y'.
	got = ""
	p.EnterCopyMode()
	tt.Frame()
	p.CopyModeHandleKey(0, ui.KeyG) // (0, 0)
	p.CopyModeHandleKey(0, ui.KeyW) // (0, 6) -> 'w' of "world"
	p.CopyModeHandleKey(0, ui.KeyV) // start char visual
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.copymode.mode_visual")) {
		t.Fatalf("expected VISUAL badge in %v", tt.Texts())
	}
	p.CopyModeHandleKey(0, ui.KeyE) // (0, 10) -> 'd' of "world"
	p.CopyModeHandleKey(0, ui.KeyY) // yank
	tt.Frame()
	if p.InCopyMode() || got != "world" || tt.Clipboard() != "world" {
		t.Fatalf("char visual y: inCopy=%v onCopy=%q clip=%q", p.InCopyMode(), got, tt.Clipboard())
	}

	// 3. Multi-line character visual selection across rows 0..1.
	got = ""
	p.EnterCopyMode()
	p.CopyModeHandleKey(0, ui.KeyG) // (0, 0)
	p.CopyModeHandleKey(0, ui.KeyW) // (0, 6) "world"
	p.CopyModeHandleKey(0, ui.KeyV)
	p.CopyModeHandleKey(0, ui.KeyJ) // (1, 6) -> ' ' after "second"
	p.CopyModeHandleKey(0, ui.KeyH) // (1, 5) -> 'd' of "second"
	p.CopyModeHandleKey(0, ui.KeyY)
	if got != "world\nsecond" {
		t.Fatalf("multiline char visual = %q, want %q", got, "world\nsecond")
	}

	// 4. Line visual selection ('V' / Shift+V) across rows 1..2.
	got = ""
	p.EnterCopyMode()
	tt.Frame()
	p.CopyModeHandleKey(0, ui.KeyG)
	p.CopyModeHandleKey(0, ui.KeyJ)         // row 1
	p.CopyModeHandleKey(ui.Shift, ui.KeyV)  // line select
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.copymode.mode_line")) {
		t.Fatalf("expected LINE badge in %v", tt.Texts())
	}
	p.CopyModeHandleKey(0, ui.KeyJ) // extend to row 2
	p.CopyModeHandleKey(0, ui.KeyY)
	tt.Frame()
	want := "second line here\nthird line end"
	if p.InCopyMode() || got != want || tt.Clipboard() != want {
		t.Fatalf("line visual y: inCopy=%v onCopy=%q clip=%q want=%q", p.InCopyMode(), got, tt.Clipboard(), want)
	}
}

func TestCopyModeForwardSearchAndNextPrev(t *testing.T) {
	p, tt := newBareTestPaneWithContent(t,
		"alpha target1 one\r\nbeta two\r\ngamma target2 three\r\ndelta target3 four\r\n")
	var got string
	p.OnCopy = func(text string) { got = text }

	p.EnterCopyMode()
	p.CopyModeHandleKey(0, ui.KeyG) // top
	tt.Frame()

	// Press '/' to start forward search, enter "target", press Enter to confirm.
	p.CopyModeHandleKey(0, ui.KeySlash)
	tt.Frame()
	if !p.copyMode.searching {
		t.Fatal("expected copyMode.searching == true after '/'")
	}
	p.copyMode.searchQuery = "target"
	p.copyMode.updateSearch()
	if len(p.copyMode.matches) != 3 {
		t.Fatalf("matches = %d, want 3", len(p.copyMode.matches))
	}
	if r, c := p.CopyModeCursor(); r != 0 || c != 6 {
		t.Fatalf("1st match cursor = (%d,%d), want (0,6)", r, c)
	}

	// Commit search with Enter in search bar and cycle via 'n' / 'N'.
	p.copyMode.searching = false
	p.CopyModeHandleKey(0, ui.KeyN) // next -> row 2, col 6 ("target2")
	if r, c := p.CopyModeCursor(); r != 2 || c != 6 {
		t.Fatalf("after n: (%d,%d), want (2,6)", r, c)
	}
	p.CopyModeHandleKey(0, ui.KeyN) // next -> row 3, col 6 ("target3")
	if r, c := p.CopyModeCursor(); r != 3 || c != 6 {
		t.Fatalf("after 2nd n: (%d,%d), want (3,6)", r, c)
	}
	p.CopyModeHandleKey(ui.Shift, ui.KeyN) // prev -> row 2, col 6 ("target2")
	if r, c := p.CopyModeCursor(); r != 2 || c != 6 {
		t.Fatalf("after N: (%d,%d), want (2,6)", r, c)
	}
	// Select matched word with v + e + y.
	p.CopyModeHandleKey(0, ui.KeyV)
	p.CopyModeHandleKey(0, ui.KeyE)
	p.CopyModeHandleKey(0, ui.KeyY)
	if got != "target2" {
		t.Fatalf("yanked matched word = %q, want %q", got, "target2")
	}
}
