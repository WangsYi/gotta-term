package workspace

import (
	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/theme"
)

func cardShadowAlpha(u *ui.Theme, st theme.Style) float32 {
	if st.CardShadowAlpha <= 0 {
		return 0
	}
	if u != nil && !u.Dark {
		return st.CardShadowAlpha * 0.42
	}
	return st.CardShadowAlpha
}

func controlShadowAlpha(u *ui.Theme, st theme.Style) float32 {
	if st.ControlShadow <= 0 {
		return 0
	}
	if u != nil && !u.Dark {
		return st.ControlShadow * 0.55
	}
	return st.ControlShadow
}

// applyCardChrome styles a container card using the active theme pack's radius,
// border weight (0 on borderless tonal MD3), and elevation shadow.
func applyCardChrome(el ui.Element, u *ui.Theme, st theme.Style, bg ui.Color) ui.Element {
	el = el.Radius(st.CardRadius).Background(bg)
	if st.CardBorderWidth > 0 {
		el = el.Border(st.CardBorderWidth, theme.CardBorder(u))
	}
	if a := cardShadowAlpha(u, st); a > 0 {
		el = el.Shadow(0, 2, 10, 0, ui.RGBA(0, 0, 0, a))
	}
	return el
}

// applyControlChrome styles an interactive control container (button, picker,
// input shell) with the active theme pack's geometry and optional lift.
func applyControlChrome(el ui.Element, u *ui.Theme, st theme.Style, bg, bd ui.Color) ui.Element {
	el = el.Radius(st.ControlRadius).Background(bg)
	if st.ControlBorderW > 0 && bd.A > 0 {
		el = el.Border(st.ControlBorderW, bd)
	} else if st.ControlBorderW == 0 && bd == u.Accent {
		el = el.Border(1.5, bd)
	}
	if a := controlShadowAlpha(u, st); a > 0 {
		el = el.Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, a))
	}
	return el
}

// renderActiveTabPlate draws the active top-bar tab indicator matching the
// active design system (pill, bottom underline bar, left rail, tonal pill, or elevated chip).
func renderActiveTabPlate(c *ui.Context, u *ui.Theme, st theme.Style, matchKey any) {
	switch st.Tab {
	case theme.TabUnderline:
		bg := u.Text.Alpha(0.05)
		if !u.Dark {
			bg = ui.Hex("#FFFFFF")
		}
		ui.Box(c).Key("tab-active-plate").Absolute().Top(0).Bottom(0).Left(0).Right(0).
			Radius(st.ControlRadius).Background(bg).PassThrough().
			Transition(matchPlate(matchKey)).Children(func() {
			ui.Box(c).Absolute().Bottom(0).Left(6).Right(6).Height(2).
				Radius(1).Background(u.Accent).PassThrough()
		})
	case theme.TabRail:
		ui.Box(c).Key("tab-active-plate").Absolute().Top(0).Bottom(0).Left(0).Right(0).
			Radius(st.ControlRadius).Background(theme.PillActive(u)).
			Border(1, u.Accent.Alpha(0.45)).PassThrough().
			Transition(matchPlate(matchKey)).Children(func() {
			ui.Box(c).Absolute().Left(0).Top(3).Bottom(3).Width(2).
				Background(u.Accent).PassThrough()
		})
	case theme.TabTonalPill:
		ui.Box(c).Key("tab-active-plate").Absolute().Top(0).Bottom(0).Left(0).Right(0).
			Radius(st.PillRadius).Background(theme.PillActive(u)).PassThrough().
			Transition(matchPlate(matchKey))
	case theme.TabElevated:
		bg := u.Surface
		if !u.Dark {
			bg = ui.Hex("#FFFFFF")
		}
		plate := ui.Box(c).Key("tab-active-plate").Absolute().Top(0).Bottom(0).Left(0).Right(0).
			Radius(st.ControlRadius).Background(bg).Border(1, theme.CardBorder(u)).PassThrough().
			Transition(matchPlate(matchKey))
		if a := controlShadowAlpha(u, st); a > 0 {
			plate.Shadow(0, 1, 4, 0, ui.RGBA(0, 0, 0, a))
		}
	default:
		ui.Box(c).Key("tab-active-plate").Absolute().Top(0).Bottom(0).Left(0).Right(0).
			Radius(st.ControlRadius).PassThrough().
			Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u)).
			Transition(matchPlate(matchKey))
	}
}

// renderActiveNavPlate draws the active plate for vertical navigation rails
// (Settings left rail, sidebar highlights).
func renderActiveNavPlate(c *ui.Context, u *ui.Theme, st theme.Style, matchKey any) {
	switch st.Tab {
	case theme.TabUnderline:
		bg := u.Text.Alpha(0.06)
		if !u.Dark {
			bg = ui.Hex("#FFFFFF")
		}
		ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Radius(st.ControlRadius).
			Background(bg).PassThrough().Transition(matchPlate(matchKey)).Children(func() {
			ui.Box(c).Absolute().Left(0).Top(7).Bottom(7).Width(3).Radius(2).
				Background(u.Accent).PassThrough()
		})
	case theme.TabRail:
		ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Radius(st.ControlRadius).
			Background(theme.PillActive(u)).Border(1, u.Accent.Alpha(0.42)).PassThrough().
			Transition(matchPlate(matchKey)).Children(func() {
			ui.Box(c).Absolute().Left(0).Top(2).Bottom(2).Width(2).
				Background(u.Accent).PassThrough()
		})
	case theme.TabTonalPill:
		ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Radius(st.PillRadius).
			Background(theme.PillActive(u)).PassThrough().Transition(matchPlate(matchKey))
	case theme.TabElevated:
		bg := u.Surface
		if !u.Dark {
			bg = ui.Hex("#FFFFFF")
		}
		plate := ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Radius(st.ControlRadius).
			Background(bg).Border(1, theme.CardBorder(u)).PassThrough().
			Transition(matchPlate(matchKey))
		if a := controlShadowAlpha(u, st); a > 0 {
			plate.Shadow(0, 1, 4, 0, ui.RGBA(0, 0, 0, a))
		}
	default:
		ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Radius(st.ControlRadius).
			PassThrough().Background(u.Surface).Border(1, theme.CardBorder(u)).
			Transition(matchPlate(matchKey))
	}
}

// styledSegment renders a segmented control whose geometry adapts to the active
// theme pack (Tray, Fluent Underline, Frostyard Box, MD3/Mint Pill, shadcn/Nuxt Clean).
func styledSegment(c *ui.Context, t *ui.Theme, options []string, activeIdx int, onPick func(int)) {
	st := theme.CurrentStyle()
	outerBg := theme.TrayBg(t)
	outerRad := st.ControlRadius + 2
	outerBd := theme.CardBorder(t)
	outerBdW := float32(1)
	itemRad := st.ControlRadius
	pad := float32(2)
	h := float32(30)

	switch st.Segment {
	case theme.SegmentPill:
		outerRad = 999
		itemRad = 999
		outerBg = t.Surface
		if st.ControlBorderW == 0 {
			outerBdW = 0
			outerBg = t.Text.Alpha(0.08)
		}
		h = 32
		pad = 3
	case theme.SegmentBox:
		outerRad = 2
		itemRad = 1
		outerBg = t.Background
		h = 28
		pad = 2
	case theme.SegmentLine:
		outerRad = 4
		itemRad = 3
		outerBg = t.Background
		h = 30
		pad = 2
	case theme.SegmentClean:
		outerRad = st.ControlRadius + 1
		itemRad = st.ControlRadius - 1
		if itemRad < 3 {
			itemRad = 3
		}
		outerBg = t.Text.Alpha(0.06)
		h = 30
		pad = 2
	}

	box := ui.Row(c).Height(h).Padding(pad).Radius(outerRad).Background(outerBg).AlignItems(ui.Center)
	if outerBdW > 0 {
		box = box.Border(outerBdW, outerBd)
	}
	box.Children(func() {
		for i, lbl := range options {
			i := i
			active := i == activeIdx
			btn := ui.Row(c).FillHeight().Padding(0, 11).Radius(itemRad).
				AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
			fg := t.TextMuted
			weight := 400
			if active {
				weight = 600
				switch st.Segment {
				case theme.SegmentBox:
					btn = btn.Background(t.Accent)
					fg = t.AccentText
				case theme.SegmentPill:
					btn = btn.Background(theme.PillActive(t))
					fg = t.Text
					if st.ControlBorderW > 0 {
						btn = btn.Background(t.Surface).Border(1, theme.CardBorder(t))
						if a := controlShadowAlpha(t, st); a > 0 {
							btn = btn.Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, a))
						}
					}
				case theme.SegmentLine:
					btn = btn.Background(t.Surface)
					fg = t.Text
				case theme.SegmentClean:
					chipBg := t.Background
					if !t.Dark {
						chipBg = ui.Hex("#FFFFFF")
					}
					btn = btn.Background(chipBg).Border(1, theme.CardBorder(t))
					fg = t.Text
					if a := controlShadowAlpha(t, st); a > 0 {
						btn = btn.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, a))
					}
				default:
					btn = btn.Background(t.Surface).Border(1, theme.CardBorder(t))
					fg = t.Text
				}
			} else if btn.Hovered() {
				btn = btn.Background(theme.PillHover(t))
				fg = t.Text
			}
			btn.OnClick(func() {
				onPick(i)
			}).Children(func() {
				if active && st.Segment == theme.SegmentLine {
					ui.Box(c).Absolute().Bottom(1).Left(8).Right(8).Height(2).
						Radius(1).Background(t.Accent).PassThrough()
				}
				ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(weight).
					TextColor(fg).SingleLine()
			})
		}
	})
}

// styledSwitch renders an animated toggle switch whose physical shape adapts
// to the active design-system pack (Pill, Fluent outlined, Frostyard square box,
// Material 3 oversized growing thumb, or shadcn crisp minimal monochrome).
func styledSwitch(c *ui.Context, t *ui.Theme, checked, disabled bool, onToggle func(bool)) {
	st := theme.CurrentStyle()
	tw := st.SwitchWidth
	th := st.SwitchHeight
	if tw <= 0 {
		tw = 34
	}
	if th <= 0 {
		th = 20
	}
	trackRad := th / 2
	if st.Switch == theme.SwitchBox {
		trackRad = 2
	}

	target := float32(0)
	if checked {
		target = 1
	}
	alpha := float32(1)
	if disabled {
		alpha = 0.45
	}

	var targetBg, targetBd, thumbCol ui.Color
	bdW := float32(0)
	thumbOff, thumbOn := th-6, th-6

	switch st.Switch {
	case theme.SwitchFluent:
		bdW = 1
		if checked {
			targetBg = t.Accent
			targetBd = t.Accent
			thumbCol = t.AccentText
		} else {
			targetBg = ui.Transparent
			targetBd = t.TextMuted.Alpha(0.7)
			thumbCol = t.TextMuted
		}
		thumbOff, thumbOn = 12, 12
	case theme.SwitchBox:
		bdW = 1
		if checked {
			targetBg = t.Accent
			targetBd = t.Accent
			thumbCol = t.AccentText
		} else {
			targetBg = t.Background
			targetBd = theme.CardBorder(t)
			thumbCol = t.TextMuted
		}
		thumbOff, thumbOn = th-6, th-6
	case theme.SwitchMD3:
		bdW = 2
		if checked {
			targetBg = t.Accent
			targetBd = t.Accent
			thumbCol = t.AccentText
		} else {
			targetBg = t.Text.Alpha(0.08)
			targetBd = t.TextMuted.Alpha(0.75)
			thumbCol = t.TextMuted
		}
		thumbOff, thumbOn = 14, 20
	case theme.SwitchMinimal:
		bdW = 1
		if checked {
			targetBg = t.Accent
			targetBd = t.Accent
			thumbCol = t.AccentText
		} else {
			targetBg = t.Text.Alpha(0.14)
			targetBd = theme.CardBorder(t)
			thumbCol = ui.Hex("#FFFFFF")
			if !t.Dark {
				thumbCol = ui.Hex("#FFFFFF")
			}
		}
		thumbOff, thumbOn = th-4, th-4
	default:
		if checked {
			targetBg = t.Accent
			thumbCol = t.AccentText
		} else {
			targetBg = t.TextMuted.Alpha(0.28)
			thumbCol = ui.Hex("#FFFFFF")
		}
		thumbOff, thumbOn = th-6, th-6
	}

	track := ui.Box(c).Size(tw, th).Radius(trackRad).Shrink(0).Opacity(alpha)
	if !disabled {
		track = track.Cursor(ui.CursorPointer)
	}
	pos := track.AnimateTo("pos", target, animPop)
	bg := track.AnimateColor("bg", targetBg, animPop)
	track = track.Background(bg)
	if bdW > 0 {
		bd := track.AnimateColor("bd", targetBd, animPop)
		track = track.Border(bdW, bd)
	}
	if !disabled {
		track.OnClick(func() {
			onToggle(!checked)
		})
	}
	thumbSize := thumbOff + (thumbOn-thumbOff)*pos
	padOff := (th - thumbOff) / 2
	padOn := (th - thumbOn) / 2
	leftOff := padOff
	leftOn := tw - thumbOn - padOn
	if st.Switch == theme.SwitchMD3 {
		leftOff = 6
		leftOn = tw - thumbOn - 4
	}
	thumbLeft := leftOff + (leftOn-leftOff)*pos
	thumbTop := (th - thumbSize) / 2
	thumbRad := thumbSize / 2
	if st.Switch == theme.SwitchBox {
		thumbRad = 1
	}
	track.Children(func() {
		tb := ui.Box(c).Absolute().Top(thumbTop).Left(thumbLeft).
			Size(thumbSize, thumbSize).Radius(thumbRad).
			Background(thumbCol).PassThrough()
		if st.Switch == theme.SwitchMinimal || st.Switch == theme.SwitchPill {
			tb.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.25))
		}
	})
}

// renderPackMiniPreview draws a tiny control-style wireframe inside a theme
// pack swatch half so users can tell corner radii, border/tonal style, switch
// shape, and tab indicator before clicking the pack.
func renderPackMiniPreview(c *ui.Context, def *theme.ThemeDef, pkStyle theme.Style) {
	bg := def.Background.From
	fg := def.Foreground
	acc := def.Accent.From
	surf := def.Surface
	if surf.A == 0 {
		surf = fg.Alpha(0.08).Over(bg)
	}
	bd := def.Border
	if bd.A == 0 {
		bd = fg.Alpha(0.18).Over(bg)
	}
	cardRad := pkStyle.CardRadius
	if cardRad > 8 {
		cardRad = 8
	}
	swRad := float32(6)
	thumbRad := float32(4)
	if pkStyle.Switch == theme.SwitchBox {
		swRad = 1
		thumbRad = 1
	}
	btnRad := pkStyle.ControlRadius
	if btnRad > 6 {
		btnRad = 6
	}
	if pkStyle.Tab == theme.TabTonalPill {
		btnRad = 6
	}

	ui.Box(c).Grow(1).FillHeight().Background(bg).Children(func() {
		// Mini card silhouette showing radius + bordered vs borderless tonal.
		card := ui.Column(c).Absolute().Top(8).Left(7).Right(7).Bottom(7).
			Radius(cardRad).Background(surf).Padding(5, 5).Gap(4)
		if pkStyle.CardBorderWidth > 0 {
			card = card.Border(1, bd)
		}
		card.Children(func() {
			// Top row: tab indicator silhouette + mini switch silhouette.
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				if pkStyle.Tab == theme.TabUnderline {
					ui.Box(c).Width(14).Height(2).Radius(1).Background(acc)
				} else if pkStyle.Tab == theme.TabRail {
					ui.Box(c).Width(2).Height(8).Background(acc)
					ui.Box(c).Width(2)
					ui.Box(c).Width(12).Height(6).Radius(1).Background(acc.Alpha(0.32))
				} else {
					ui.Box(c).Width(15).Height(6).Radius(btnRad).Background(acc.Alpha(0.32))
				}
				ui.Spacer(c)
				// Mini switch (ON) matching pack shape.
				swW, swH := float32(16), float32(9)
				if pkStyle.Switch == theme.SwitchMD3 {
					swW, swH = 18, 10
				}
				ui.Box(c).Size(swW, swH).Radius(swRad).Background(acc).Children(func() {
					ts := swH - 3
					ui.Box(c).Absolute().Top(1.5).Right(1.5).Size(ts, ts).Radius(thumbRad).Background(def.AccentText)
				})
			})
			ui.Spacer(c)
			// Bottom row: "Aa" glyph + mini button pill/box.
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Aa").TextColor(fg).FontSize(fonts.Scale(10)).FontWeight(600).SingleLine()
				ui.Spacer(c)
				ui.Box(c).Size(16, 8).Radius(btnRad).Background(acc)
			})
		})
	})
}
