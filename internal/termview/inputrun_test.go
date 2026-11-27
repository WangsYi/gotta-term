package termview

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/theme"
)

// While a program runs, the input editor unmounts so the program's UI
// owns the pane; it remounts when the command ends.
func TestInputHiddenWhileRunning(t *testing.T) {
	s, err := session.NewWith("cmd", []string{"/c", "ping", "-t", "127.0.0.1"}, 120, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := NewOn(s, theme.Dark)
	if err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 800, 500)
	tt.Frame()
	label := i18n.T("gotta.input.label")
	if !tt.HasText(label) {
		t.Fatalf("input missing before run: %v", tt.Texts())
	}
	if s.Submit("unused") == nil {
		t.Fatal("submit ignored")
	}
	tt.Frame()
	if tt.HasText(label) {
		t.Fatalf("input still mounted while running: %v", tt.Texts())
	}
	s.Close()
	for deadline := time.Now().Add(5 * time.Second); s.Running() != nil && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	tt.Frame()
	if !tt.HasText(label) {
		t.Fatalf("input did not come back after exit: %v", tt.Texts())
	}
}
