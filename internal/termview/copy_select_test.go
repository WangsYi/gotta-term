package termview

import (
	"testing"

	"github.com/egoist/mygo/plugins/terminal"

	"gotta/internal/session"
)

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
