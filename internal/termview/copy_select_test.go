package termview

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/session"
	"gotta/internal/theme"
)

type bareCopyTestStream struct {
	exited chan struct{}
}

func (s *bareCopyTestStream) Read([]byte) (int, error)          { <-s.exited; return 0, io.EOF }
func (s *bareCopyTestStream) Write(p []byte) (int, error)       { return len(p), nil }
func (s *bareCopyTestStream) Resize(int, int, int, int) error { return nil }
func (s *bareCopyTestStream) Close() error {
	select {
	case <-s.exited:
	default:
		close(s.exited)
	}
	return nil
}
func (s *bareCopyTestStream) Exited() <-chan struct{} { return s.exited }
func (s *bareCopyTestStream) Pid() int                { return 0 }

func newBareCopyTester(t *testing.T, onBlankSentinel string) (*Pane, *ui.Tester) {
	t.Helper()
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
	if onBlankSentinel != "" {
		p.OnBlank = func(m *ui.Menu) { m.Item(onBlankSentinel) }
	}
	sess.InitTerm().Feed([]byte("alpha-token-one\r\nbeta-token-two\r\ngamma-token-three\r\n"))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(sess.InitTerm().Text(), "gamma-token-three") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(sess.InitTerm().Text(), "gamma-token-three") {
		t.Fatalf("terminal did not receive fed text: %q", sess.InitTerm().Text())
	}

	// Host the pane inside a smaller region of the 800x400 window so tests can
	// drag a selection completely outside both the Terminal view and the pane.
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Fill().Children(func() {
			ui.Box(c).Width(600).Height(300).Children(func() {
				p.View(c)
			})
		})
	}, 800, 400)
	tt.Frame()
	return p, tt
}

// Copy-on-select: ApplyStyle flips CopyOnSelect, and a selection
// dragged in a block terminal lands on the clipboard.
func TestCopyOnSelect(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	p.Sess.ApplyStyle(session.Style{Theme: nil, CopyOnSelect: terminal.CopyOnSelectClipboard})
	runCmd(t, p, tt, "echo selectmetoken")
	tt.Frame()
	r, ok := tt.Find("Terminal")
	if !ok {
		t.Fatalf("no terminal")
	}
	tt.Press(r.X+2, r.Y+4)
	tt.Move(r.X+r.W/2, r.Y+4)
	tt.Release(r.X+r.W/2, r.Y+4)
	tt.Frame()
	t.Logf("clip=%q", tt.Clipboard())
	if tt.Clipboard() == "" {
		t.Fatal("nothing copied")
	}
}

func TestRightClickCopyAfterOutOfBoundsDragSelect(t *testing.T) {
	_, tt := newBareCopyTester(t, "Split Right")
	r, ok := tt.Find("Terminal")
	if !ok {
		t.Fatal("no Terminal")
	}

	// Drag from top-left of Terminal out past both Terminal and pane bounds,
	// then release outside Terminal so ObserveInput misses InputPointerUp.
	tt.Press(r.X+2, r.Y+6)
	tt.Move(r.X+r.W+60, r.Y+r.H+60)
	tt.Release(r.X+r.W+60, r.Y+r.H+60)
	tt.Frame()

	tt.RightClickAt(r.X+40, r.Y+20)
	tt.Frame()
	if err := tt.ChooseMenuItem("Copy"); err != nil {
		t.Fatalf("right-click Copy failed after out-of-bounds drag (menu=%v): %v", tt.Menu(), err)
	}
	got := tt.Clipboard()
	if !strings.Contains(got, "alpha-token-one") || !strings.Contains(got, "gamma-token-three") {
		t.Fatalf("copied = %q, want full multiline selection", got)
	}
}

func TestRightClickCopyAfterSelectAllAndRepeatedCopy(t *testing.T) {
	_, tt := newBareCopyTester(t, "Split Right")
	r, ok := tt.Find("Terminal")
	if !ok {
		t.Fatal("no Terminal")
	}

	// Focus the terminal and press Ctrl+Shift+A (ActionSelectAll).
	tt.ClickAt(r.X+20, r.Y+20)
	tt.Frame()
	tt.Key(ui.Ctrl|ui.Shift, ui.KeyA)
	tt.Frame()

	tt.RightClickAt(r.X+40, r.Y+20)
	tt.Frame()
	if err := tt.ChooseMenuItem("Copy"); err != nil {
		t.Fatalf("first right-click Copy after Select All failed (menu=%v): %v", tt.Menu(), err)
	}
	if !strings.Contains(tt.Clipboard(), "beta-token-two") {
		t.Fatalf("first Copy clipboard = %q, want beta-token-two", tt.Clipboard())
	}

	// Copy from the context menu leaves the selection active, so right-clicking
	// Copy a second time must remain enabled.
	tt.SetClipboard("")
	tt.RightClickAt(r.X+40, r.Y+20)
	tt.Frame()
	if err := tt.ChooseMenuItem("Copy"); err != nil {
		t.Fatalf("second right-click Copy failed (menu=%v): %v", tt.Menu(), err)
	}
	if !strings.Contains(tt.Clipboard(), "beta-token-two") {
		t.Fatalf("second Copy clipboard = %q, want beta-token-two", tt.Clipboard())
	}
}

func TestShiftClickExtendKeepsRightClickCopy(t *testing.T) {
	p, tt := newBareCopyTester(t, "Split Right")
	r, ok := tt.Find("Terminal")
	if !ok {
		t.Fatal("no Terminal")
	}

	// Select part of the first line, then Shift+click on the second line to extend.
	tt.Press(r.X+2, r.Y+8)
	tt.Move(r.X+80, r.Y+8)
	tt.Release(r.X+80, r.Y+8)
	tt.Frame()

	rowH := p.cellH
	if rowH <= 0 {
		rowH = 20
	}
	tt.ClickAtWith(ui.Shift, r.X+120, r.Y+8+rowH)
	tt.Frame()

	tt.RightClickAt(r.X+40, r.Y+8)
	tt.Frame()
	if err := tt.ChooseMenuItem("Copy"); err != nil {
		t.Fatalf("right-click Copy after Shift+click extend failed (menu=%v): %v", tt.Menu(), err)
	}
	got := tt.Clipboard()
	if !strings.Contains(got, "alpha-token-one") || !strings.Contains(got, "beta-token-two") {
		t.Fatalf("extended copied = %q, want alpha-token-one and beta-token-two", got)
	}
}

func TestSingleClickAfterDragRestoresPaneMenu(t *testing.T) {
	_, tt := newBareCopyTester(t, "Split Right")
	r, ok := tt.Find("Terminal")
	if !ok {
		t.Fatal("no Terminal")
	}

	tt.Press(r.X+2, r.Y+6)
	tt.Move(r.X+r.W+60, r.Y+r.H+60)
	tt.Release(r.X+r.W+60, r.Y+r.H+60)
	tt.Frame()

	// Single click without dragging clears the selection in Terminal and must
	// restore the pane's overlay menu containing OnBlank actions.
	tt.ClickAt(r.X+20, r.Y+20)
	tt.Frame()

	tt.RightClickAt(r.X+40, r.Y+20)
	tt.Frame()
	menu := tt.Menu()
	found := false
	for _, item := range menu {
		if item == "Split Right" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("pane menu missing Split Right after clearing selection: menu=%v", menu)
	}
}
