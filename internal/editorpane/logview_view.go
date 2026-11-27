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
)

// logBody renders a fileLog: find bar + paged lines + footer status.
func (p *Pane) logBody(c *ui.Context, u *ui.Theme, f *File) {
	lv := f.Log
	lv.drain()
	lv.tick()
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

// key is the viewer's less-like command set. Navigation keys stay
// with the List itself; the bar's input keeps plain text keys.
func (lv *logView) key(ev ui.InputEvent) bool {
	if ev.Kind != ui.InputKeyDown || ev.Mods&^ui.Shift != 0 {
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
	case ui.KeyF:
		lv.follow = !lv.follow
	case ui.KeyEscape:
		lv.findOn = false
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
