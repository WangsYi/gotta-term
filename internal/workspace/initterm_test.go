package workspace

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/termview"
	"gotta/internal/theme"
)

func TestInitTermResize(t *testing.T) {
	s, err := session.NewBare(120, 32, "pwsh", t.TempDir())
	if err != nil {
		t.Skip(err)
	}
	defer s.Close()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if tm := s.InitTerm(); tm != nil && strings.Contains(tm.Text(), "PS ") {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	s.Resize(100, 30) // pane mounting asks for its real size
	time.Sleep(1200 * time.Millisecond)
	t.Logf("after resize:\n%s", s.InitTerm().Text())
}

// Reproduces a real pwsh/ConPTY TUI crash that enables ?1049h + ?1003h + ?1006h
// + ?1004h and exits without teardown: returning to the prompt must clear
// leaked mouse/focus modes so moving the pointer never types garbage into PSReadLine.
func TestBareRealPwshCrashCleansLeakedMouseAndFocus(t *testing.T) {
	s, err := session.NewBare(120, 32, "pwsh", t.TempDir())
	if err != nil {
		t.Skip(err)
	}
	defer s.Close()
	p, err := termview.NewOn(s, theme.Dark)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 900, 600)
	tt.Frame()

	waitText := func(needle string, limit time.Duration) bool {
		deadline := time.Now().Add(limit)
		for time.Now().Before(deadline) {
			tt.Frame()
			if tm := s.InitTerm(); tm != nil && strings.Contains(tm.Text(), needle) {
				return true
			}
			time.Sleep(100 * time.Millisecond)
		}
		return false
	}
	if !waitText("PS ", 20*time.Second) {
		t.Skip("pwsh prompt did not appear in time")
	}

	// Child enables all-motion SGR mouse + focus reporting + alt screen and crashes.
	s.SendInput([]byte("pwsh -NoProfile -Command \"[Console]::Write(\\\"`e[?1049h`e[?1003h`e[?1006h`e[?1004hCRASH_TUI\\\"); [Environment]::Exit(1)\"; echo AFTER_CRASH\r"))
	if !waitText("AFTER_CRASH", 20*time.Second) {
		text := ""
		if tm := s.InitTerm(); tm != nil {
			text = tm.Text()
		}
		t.Fatalf("did not recover to shell prompt after crash; screen:\n%s", text)
	}

	// Move mouse repeatedly across the terminal view and run another command.
	for x := float32(150); x <= 450; x += 60 {
		tt.Move(x, 220)
		tt.Frame()
	}
	s.SendInput([]byte("echo CLEAN_AFTER_MOVE\r"))
	if !waitText("CLEAN_AFTER_MOVE", 10*time.Second) {
		t.Fatalf("post-crash echo failed; screen:\n%s", s.InitTerm().Text())
	}
	text := s.InitTerm().Text()
	for _, leak := range []string{"35;", "555;", "[I", "[O", "digit-argument"} {
		if strings.Contains(text, leak) {
			t.Fatalf("mouse/focus garbage %q leaked into shell after crash:\n%s", leak, text)
		}
	}
	if s.Alt() {
		t.Fatal("alternate screen stayed active after crash prompt return")
	}
}

// Verifies the manual escape-hatch action (terminal:reset) and menu label
// unwind stuck alt-screen/modes when a remote shell offers no OSC 133 marks.
func TestTerminalResetActionClearsStuckModes(t *testing.T) {
	testStore(t)
	t.Setenv("GOTTA_SHELL", "powershell")
	w := &Workspace{NewPane: func(sh, dir string) (PaneContent, error) {
		sess, err := session.NewBare(120, 32, sh, dir)
		if err != nil {
			return nil, err
		}
		return termview.NewOn(sess, theme.Dark)
	}, Active: -1}
	if err := w.AddTab(""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, tb := range w.Tabs {
			for _, l := range tb.Leaves() {
				l.Leaf.Close()
			}
		}
	})
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()

	tp := w.focusedTerm()
	if tp == nil {
		t.Fatal("expected bare terminal pane")
	}
	deadline := time.Now().Add(15 * time.Second)
	for (tp.Sess.InitTerm() == nil || !tp.Sess.Started()) && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(20 * time.Millisecond)
	}
	if tp.Sess.InitTerm() == nil || !tp.Sess.Started() {
		t.Fatal("expected bare terminal with settled startup prompt")
	}
	tp.Sess.Feed([]byte("\x1b[?1049h\x1b[?1003h\x1b[?1006h\x1b[?1004hstuck tui"))
	tt.Frame()
	if !tp.Sess.Alt() || !strings.Contains(tp.Sess.InitTerm().Text(), "stuck tui") {
		t.Fatalf("expected alt screen active before reset: alt=%v text=%q", tp.Sess.Alt(), tp.Sess.InitTerm().Text())
	}

	w.Run("terminal:reset")
	tt.Frame()
	if tp.Sess.Alt() || strings.Contains(tp.Sess.InitTerm().Text(), "stuck tui") {
		t.Fatalf("terminal:reset did not leave stuck alternate screen: alt=%v text=%q", tp.Sess.Alt(), tp.Sess.InitTerm().Text())
	}
	if got := i18n.T("terminal.menu.reset_terminal"); got == "terminal.menu.reset_terminal" {
		t.Fatal("missing i18n translation for terminal.menu.reset_terminal")
	}
}
