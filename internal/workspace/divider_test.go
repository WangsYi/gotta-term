package workspace

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/settings"
	"gotta/internal/theme"
)

// The pane-divider settings reach the split widgets through the theme:
// a color of the user's, or the theme's border, and a thickness the
// split layout can share.
func TestTheDividerSettingReachesTheTheme(t *testing.T) {
	st := testStore(t)
	w := newWS(t)
	st.Set(func(v *settings.Values) {
		v.PaneDividerColor = "#ff8800"
		v.PaneDividerWidth = 3
	})

	th := w.CurrentTheme()
	if th.DividerColor != ui.Hex("#ff8800") || th.DividerWidth != 3 {
		t.Fatalf("theme divider = %v/%v, want ff8800/3", th.DividerColor, th.DividerWidth)
	}

	// A malformed color falls back to the visible default; the width is
	// clamped to what a split can share.
	st.Set(func(v *settings.Values) {
		v.PaneDividerColor = "nope"
		v.PaneDividerWidth = 99
	})
	th = w.CurrentTheme()
	if th.DividerColor != theme.DividerDefault(th) {
		t.Fatalf("a malformed color became %v, want the default line", th.DividerColor)
	}
	if th.DividerColor == th.Border {
		t.Fatal("the default divider is the border color, which disappears between text")
	}
	if th.DividerWidth != 8 {
		t.Fatalf("width = %v, want the clamp at 8", th.DividerWidth)
	}

	st.Set(func(v *settings.Values) { v.PaneDividerWidth = 0 })
	if got := w.CurrentTheme().DividerWidth; got != 1 {
		t.Fatalf("width = %v, want 1 for an unset one", got)
	}
}

// Sidebar splitters keep a 1-DIP chrome hairline regardless of the user's
// PaneDividerWidth/Color setting, while terminal/editor pane splits inside the
// tab still follow PaneDividerWidth.
func TestSidebarSplitsIgnorePaneDividerSetting(t *testing.T) {
	st := testStore(t)
	w := newWS(t)
	w.OutlineOpen()
	e := w.explorerFor()
	e.frac = 1
	if err := w.Tabs[0].Split(w, DirH, true); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	leaves := w.Tabs[0].Leaves()
	if len(leaves) != 2 {
		t.Fatalf("leaves = %d, want 2", len(leaves))
	}
	baseX := w.Tabs[0].bounds[leaves[0]].X
	if baseX <= 33 {
		t.Fatalf("expected sidebar open before workspace canvas, got leaf X = %v", baseX)
	}

	st.Set(func(v *settings.Values) {
		v.PaneDividerColor = "#ff8800"
		v.PaneDividerWidth = 8
	})
	tt.Frame()
	// Sidebar divider stays 1 DIP wide so the workspace left edge does not shift.
	if got := w.Tabs[0].bounds[leaves[0]].X; math.Abs(float64(got-baseX)) > 0.5 {
		t.Fatalf("sidebar split shifted right edge from %v to %v under PaneDividerWidth=8", baseX, got)
	}
	// Meanwhile the two split leaves inside the tab carry the configured 8-DIP gap.
	b0, b1 := w.Tabs[0].bounds[leaves[0]], w.Tabs[0].bounds[leaves[1]]
	if gap := b1.X - (b0.X + b0.W); math.Abs(float64(gap-8)) > 0.5 {
		t.Fatalf("pane split gap = %v, want 8 (b0=%+v b1=%+v)", gap, b0, b1)
	}
}

// Dragging the local split divider resizes both horizontal and vertical splits.
func TestLocalSplitDividerDragResizesPanes(t *testing.T) {
	st := testStore(t)
	st.Set(func(v *settings.Values) {
		v.PaneDividerColor = "#ff8800"
		v.PaneDividerWidth = 6
	})

	for _, dir := range []int{DirH, DirV} {
		w := newWS(t)
		if err := w.Tabs[0].Split(w, dir, true); err != nil {
			t.Fatal(err)
		}
		tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 800, 600)
		tt.Frame()
		leaves := w.Tabs[0].Leaves()
		b0, b1 := w.Tabs[0].bounds[leaves[0]], w.Tabs[0].bounds[leaves[1]]
		pctBefore := w.Tabs[0].Root.Percent
		if dir == DirH {
			midX := (b0.X + b0.W + b1.X) / 2
			midY := b0.Y + b0.H/2
			tt.Press(midX, midY)
			tt.Move(midX+80, midY)
			tt.Release(midX+80, midY)
		} else {
			midX := b0.X + b0.W/2
			midY := (b0.Y + b0.H + b1.Y) / 2
			tt.Press(midX, midY)
			tt.Move(midX, midY+60)
			tt.Release(midX, midY+60)
		}
		tt.Frame()
		if w.Tabs[0].Root.Percent <= pctBefore {
			t.Fatalf("dir=%d Percent = %v after drag, want > %v", dir, w.Tabs[0].Root.Percent, pctBefore)
		}
	}
}
