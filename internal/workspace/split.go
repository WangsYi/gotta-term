package workspace

import "github.com/egoist/mygo/ui"

type splitState struct {
	cont      ui.Handle
	first     ui.Handle
	div       ui.Handle
	overshoot float32
}

type splitOpts struct {
	vertical bool
	width    float32
	color    ui.Color
}

// uiSplitPercent lays out first and second separated by a draggable divider
// whose thickness and idle color come from opts, storing first's percentage
// in *pct.
func uiSplitPercent(c *ui.Context, pct *float32, st *splitState, opts splitOpts, first, second func()) ui.Element {
	u := c.Theme()
	minPane := u.Space(10)
	if opts.vertical && minPane < 72 {
		minPane = 72
	}
	divW := opts.width
	if divW <= 0 {
		divW = 1
	}
	idleColor := opts.color
	if idleColor == (ui.Color{}) {
		idleColor = u.Border
	}

	stack := func() ui.Element {
		if opts.vertical {
			return ui.Column(c)
		}
		return ui.Row(c)
	}
	length := func(el ui.Element, v float32) {
		if opts.vertical {
			el.Height(v)
		} else {
			el.Width(v)
		}
	}
	minLength := func(el ui.Element, v float32) {
		if opts.vertical {
			el.MinHeight(v)
		} else {
			el.MinWidth(v)
		}
	}

	outer := stack().AlignItems(ui.Stretch)
	outer.Children(func() {
		in := stack().Grow(1).AlignItems(ui.Stretch).Bind(&st.cont)
		minLength(in, 0)

		contR := st.cont.Bounds(c)
		divR := st.div.Bounds(c)
		total := contR.W
		if opts.vertical {
			total = contR.H
		}

		share := min(max(*pct, 0), 100) / 100
		fit := func(v float32) float32 {
			if total > divW {
				v = min(v, max(total-divW-minPane, minPane))
			}
			return max(v, minPane)
		}
		shown := *pct
		if total > divW {
			shown = fit(share * (total - divW))
		}
		set := func(v float32) bool {
			v = fit(v)
			if total <= divW {
				return false
			}
			next := min(max(v*100/(total-divW), 0), 100)
			if next != *pct {
				*pct = next
				return true
			}
			return false
		}

		in.Children(func() {
			a := ui.Box(c).Shrink(1).Clip().Grow(share).Bind(&st.first)
			minLength(a, minPane)
			a.Children(first)

			div := ui.Box(c).Shrink(0).Focusable().FocusRing(false).Role(ui.RoleSplitter).Label("Divider").Bind(&st.div)
			length(div, divW)

			b := ui.Box(c).Grow(1 - share).Shrink(1).Clip()
			minLength(b, minPane)
			b.Children(second)

			pos := shown
			if contR.W > 0 && divR.W > 0 {
				if opts.vertical {
					pos = divR.Y - contR.Y
				} else {
					pos = divR.X - contR.X
				}
			}
			grip := max(u.Space(1.5), divW)
			handle := ui.Box(c).Absolute()
			offset := pos - (grip-divW)/2
			if opts.vertical {
				handle.Left(0).Right(0).Top(offset).Height(grip).Cursor(ui.CursorResizeNS)
			} else {
				handle.Top(0).Bottom(0).Left(offset).Width(grip).Cursor(ui.CursorResizeEW)
			}

			dx, dy, held := handle.Dragged()
			hov := handle.Hovered()
			focused := div.FocusVisible()
			changed := false

			back, forth := ui.KeyLeft, ui.KeyRight
			if opts.vertical {
				back, forth = ui.KeyUp, ui.KeyDown
			} else if c.Direction() == ui.RightToLeft {
				back, forth = ui.KeyRight, ui.KeyLeft
			}
			if div.Shortcut(0, back) {
				changed = set(shown - u.Space(2.5))
			}
			if div.Shortcut(0, forth) {
				changed = set(shown + u.Space(2.5))
			}

			if !held {
				st.overshoot = 0
			} else {
				st.div.Focus()
				if dx != 0 || dy != 0 {
					delta := dx
					if opts.vertical {
						delta = dy
					} else if c.Direction() == ui.RightToLeft {
						delta = -dx
					}
					want := shown + delta + st.overshoot
					st.overshoot = want - fit(want)
					if set(want) {
						changed = true
					}
				}
			}

			if changed {
				newShare := min(max(*pct, 0), 100) / 100
				a.Grow(newShare)
				b.Grow(1 - newShare)
				c.Invalidate()
			}

			active := held || hov || focused
			div.Draw(func(p *ui.Painter, r ui.Rect) {
				line := idleColor
				if active {
					line = u.Accent
				}
				p.Fill(r, line, 0)
			})
		})
	})
	return outer
}
