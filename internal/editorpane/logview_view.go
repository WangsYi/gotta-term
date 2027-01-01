package editorpane

// The log viewer's UI: a find bar over a virtual List of the loaded
// window's lines. Scrolling near an edge extends the window (the
// worker reads land through drain); FollowEnd pins the bottom when
// following a growing log.

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// logBody renders a fileLog: streaming toolbar + find bar + paged lines (or
// streaming CSV table preview for huge CSV/TSV files).
func (p *Pane) logBody(c *ui.Context, u *ui.Theme, f *File) {
	lv := f.Log
	lv.drain()
	lv.tick()
	p.logToolbar(c, u, f)
	if lv.findOn {
		p.logFindBar(c, u, lv)
	} else {
		lv.findFocus = false
	}
	if len(lv.lines) == 0 {
		ui.Box(c).Grow(1).Center().Children(func() {
			msg := lv.status
			if msg == "" {
				msg = i18n.T("gotta.explorer.remote_loading")
			}
			ui.Text(c, msg).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeItem))
		})
		return
	}
	if f.Preview && isCSV(f.Name()) {
		p.csvLogBody(c, u, f)
		return
	}
	// Last frame's visible range steers the window's edge loads.
	first, last := lv.list.Visible()
	lv.ensure(first, last)
	st := &lv.list
	st.Key = func(i int) any { return lv.loffs[i] }
	st.FollowEnd = lv.follow
	if lv.scrollRow >= 0 {
		// Keep asking until the row is actually on screen — a fresh
		// window's first layouts may not have it measured yet.
		if first <= lv.scrollRow && lv.scrollRow <= last {
			lv.scrollRow = -1
		} else {
			st.ScrollTo(lv.scrollRow, lv.scrollTo)
		}
	}
	// The box owns the keys: command letters land in key(); nav keys
	// fall through to the engine's scroll handling for the list.
	ui.Box(c).Grow(1).Focusable().HandleInput(lv.key).Children(func() {
		list := ui.List(c, st, len(lv.lines), func(i int) { p.logRow(c, u, lv, i) }).Fill()
		if lv.maxCols > 0 {
			list.RowWidth(72 + float32(lv.maxCols)*(p.codeFontSize()*0.62) + 24)
		}
	})
}

func (p *Pane) logToolbar(c *ui.Context, u *ui.Theme, f *File) {
	lv := f.Log
	ui.Column(c).Key("log-toolbar").FillWidth().Children(func() {
		ui.Row(c).FillWidth().Height(26).Padding(0, 8).Gap(6).
			Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
			ui.Text(c, f.Name()).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
				TextColor(u.Text).SingleLine().Shrink(1).Ellipsis("…")
			ui.Row(c).Padding(1, 5).Radius(4).Background(theme.PillActive(u)).Shrink(0).Children(func() {
				ui.Text(c, fmt.Sprintf("%s · less", humanSize(f.Size))).
					FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.Accent).SingleLine()
			})
			ui.Spacer(c)
			pct := float64(lv.percent())
			ui.Slider(c, &pct, 0, 100).Width(110).Tooltip(i18n.T("gotta.log.seek_tip")).OnChange(func() {
				lv.jumpPercent(pct)
				p.invalidate()
			})
			ui.Text(c, fmt.Sprintf("%d%%", int(pct+0.5))).Width(32).TextAlign(ui.End).
				FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Shrink(0)
			if isCSV(f.Name()) {
				svg, tip := iconTable, i18n.T("gotta.csv.table_view")
				if f.Preview {
					svg, tip = iconCode, i18n.T("gotta.editor.source")
				}
				p.iconBtn(c, u, svg, tip, f.Preview, func() {
					f.Preview = !f.Preview
					p.invalidate()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			p.iconBtn(c, u, icons.Search, tr("Find (/ or Ctrl+F)", "搜索 (/ 或 Ctrl+F)"), lv.findOn, func() {
				lv.findOn = !lv.findOn
				p.invalidate()
			})
			p.iconBtn(c, u, iconJumpTop, i18n.T("gotta.log.jump_top"), false, func() {
				lv.jumpTop()
				p.invalidate()
			})
			p.iconBtn(c, u, iconJumpEnd, i18n.T("gotta.log.jump_end"), false, func() {
				lv.jumpEnd()
				p.invalidate()
			})
			p.iconBtn(c, u, icons.Refresh, i18n.T("gotta.log.follow"), lv.follow, func() {
				lv.follow = !lv.follow
				p.invalidate()
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
	})
}

// key is the viewer's less-like command set. Navigation keys stay
// with the List itself; the bar's input keeps plain text keys.
func (lv *logView) key(ev ui.InputEvent) bool {
	if ev.Kind != ui.InputKeyDown {
		return false
	}
	if ev.Mods == ui.Ctrl && ev.Key == ui.KeyF {
		lv.findOn = true
		return true
	}
	if ev.Mods&^ui.Shift != 0 {
		return false
	}
	shift := ev.Mods&ui.Shift != 0
	switch ev.Key {
	case ui.KeySlash:
		if !shift {
			lv.findOn = true
		}
	case ui.KeyN:
		if shift {
			lv.searchPrev()
		} else {
			lv.searchNext()
		}
	case ui.KeyG:
		if shift {
			lv.jumpEnd()
		} else {
			lv.jumpTop()
		}
	case ui.KeyHome:
		lv.jumpTop()
	case ui.KeyEnd:
		lv.jumpEnd()
	case ui.KeyF:
		lv.follow = !lv.follow
	case ui.KeyEscape:
		if lv.scan {
			lv.cancelSearch()
		} else {
			lv.findOn = false
		}
	default:
		return false
	}
	return true
}

// logRow renders one line: a gutter number (absolute while known,
// "·" after a byte jump) and the line with query matches tinted.
func (p *Pane) logRow(c *ui.Context, u *ui.Theme, lv *logView, i int) {
	mono := p.monoFamily()
	sz := p.codeFontSize()
	ui.Row(c).FillWidth().Children(func() {
		num := "·"
		if lv.line0 >= 0 {
			num = strconv.FormatInt(lv.line0+int64(i)+1, 10)
		}
		ui.Text(c, num).TextColor(u.TextMuted).Font(mono).FontSize(sz).
			Width(72).TextAlign(ui.End).Padding(0, 10, 0, 0)
		line := lv.lines[i]
		if lv.query == "" {
			ui.Text(c, line).Font(mono).FontSize(sz).TextColor(u.Text).SingleLine()
			return
		}
		sp := lv.spans(line)
		if len(sp) == 1 && !sp[0].hit {
			ui.Text(c, line).Font(mono).FontSize(sz).TextColor(u.Text).SingleLine()
			return
		}
		parts := make([]ui.Span, 0, len(sp))
		for _, s := range sp {
			part := ui.Span{Text: s.text}
			if s.hit {
				part.Background = ui.Hex("#6b5b1f")
			}
			parts = append(parts, part)
		}
		ui.RichText(c, parts...).Font(mono).FontSize(sz).TextColor(u.Text).SingleLine()
	})
}

// logFindBar is the '/': query input, prev/next, follow toggle, the
// transient status and a close.
func (p *Pane) logFindBar(c *ui.Context, u *ui.Theme, lv *logView) {
	ui.Row(c).Gap(8).Padding(4, 10).Background(u.Surface).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "/").TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeItem))
		if !lv.findFocus {
			// The '/' that opened the bar lands in the input a beat
			// later — strip a leading slash once when it does.
			lv.findFocus, lv.stripSlash = true, true
			lv.findH.Focus(c)
		}
		if lv.stripSlash && strings.HasPrefix(lv.query, "/") {
			lv.stripSlash = false
			lv.query = lv.query[1:]
		}
		ui.TextInput(c, &lv.query).Bind(&lv.findH).OnSubmit(lv.searchNext)
		btn := func(svg *ui.SVG, tip string, fn func()) {
			ui.Icon(c, svg).Size(14, 14).TextColor(u.TextMuted).Cursor(ui.CursorPointer).Tooltip(tip).OnClick(fn)
		}
		btn(icons.Chevron, i18n.T("gotta.find.prev"), lv.searchPrev)
		btn(icons.ChevDown, i18n.T("gotta.find.next"), lv.searchNext)
		fol := u.TextMuted
		if lv.follow {
			fol = u.Accent
		}
		ui.Icon(c, icons.Refresh).Size(14, 14).TextColor(fol).Cursor(ui.CursorPointer).
			Tooltip(i18n.T("gotta.log.follow")).OnClick(func() { lv.follow = !lv.follow })
		if lv.status != "" {
			ui.Text(c, lv.status).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
		}
		if lv.scan {
			ui.Icon(c, icons.Close).Size(12, 12).TextColor(u.Danger).Cursor(ui.CursorPointer).
				Tooltip(i18n.T("gotta.log.cancel_search")).OnClick(lv.cancelSearch)
		}
		ui.Spacer(c)
		ui.Text(c, "✕").TextColor(u.TextMuted).Cursor(ui.CursorPointer).OnClick(func() { lv.findOn = false })
	})
}

// logFooter is the paged view's status: position %, size, FOLLOW.
func (p *Pane) logFooter(c *ui.Context, u *ui.Theme, f *File) {
	lv := f.Log
	ui.Text(c, fmt.Sprintf("%d%%", lv.percent())).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
	ui.Text(c, humanSize(f.Size)).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
	if lv.follow {
		ui.Text(c, "F").TextColor(u.Accent).FontSize(fonts.Scale(fonts.SizeCaption)).Bold()
	}
	ui.Text(c, i18n.T("gotta.log.hint")).TextColor(u.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
}
