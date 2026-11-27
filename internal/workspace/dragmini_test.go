package workspace

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestDragDropMini(t *testing.T) {
	var got string
	var over bool
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Absolute().Left(0).Top(0).Width(50).Height(50).Drag("hello").
			HandleInput(func(ev ui.InputEvent) bool { return ev.Kind == ui.InputPointerDown })
		dst := ui.Box(c).Absolute().Left(100).Top(100).Width(100).Height(100)
		if v, ok := ui.Drop[string](dst); ok {
			got = v
		}
		if _, ok := ui.DragOver[string](dst); ok {
			over = true
		}
	}, 400, 300)
	tt.Frame()
	tt.Press(25, 25)
	for i := 1; i <= 6; i++ {
		tt.Move(25+float32(i)*20, 25+float32(i)*20)
		tt.Frame()
	}
	if !over {
		t.Error("no DragOver")
	}
	tt.Release(145, 145)
	tt.Frame()
	if got != "hello" {
		t.Fatalf("drop got %q", got)
	}
}
