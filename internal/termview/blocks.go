package termview

// Block surfaces: selection, bookmarks, filters, the find bar, the
// sticky header, banners and notifications.

import (
	"regexp"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/session"
)

// blockFilter is one block's output-filter spec (Warp's block filter).
type blockFilter struct {
	Query  string
	Case   bool
	Regex  bool
	Invert bool
	Active bool
}

// match reports whether a line survives the filter.
func (f *blockFilter) match(line string) bool {
	if f.Query == "" {
		return true
	}
	if f.Regex {
		re, err := f.re()
		if err != nil {
			return true
		}
		m := re.MatchString(line)
		if f.Invert {
			return !m
		}
		return m
	}
	l, q := line, f.Query
	if !f.Case {
		l, q = strings.ToLower(l), strings.ToLower(q)
	}
	m := strings.Contains(l, q)
	if f.Invert {
		return !m
	}
	return m
}

func (f *blockFilter) re() (*regexp.Regexp, error) {
	q := f.Query
	if !f.Case {
		q = "(?i)" + q
	}
	return regexp.Compile(q)
}

// filteredLines splits output into kept and omitted counts.
func (f *blockFilter) filtered(out string) (lines []string, omitted int) {
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if f.match(l) {
			lines = append(lines, l)
		} else {
			omitted++
		}
	}
	return lines, omitted
}

// --- selection --------------------------------------------------------------

// blockList is the current block slice (tests swap it).
func (p *Pane) blockList() []*session.Block {
	if p.blocksOf != nil {
		return p.blocksOf()
	}
	return p.Sess.Blocks()
}

// selBlocks returns the multi-selection in block order (or just sel).
func (p *Pane) selBlocks() []*session.Block {
	bs := p.blockList()
	if len(p.selSet) == 0 {
		if p.sel != nil {
			return []*session.Block{p.sel}
		}
		return nil
	}
	var out []*session.Block
	for _, b := range bs {
		if p.selSet[b] {
			out = append(out, b)
		}
	}
	return out
}

func (p *Pane) selContains(b *session.Block) bool {
	if len(p.selSet) == 0 {
		return p.sel == b
	}
	return p.selSet[b]
}

// clickBlock applies click modifiers: Shift extends the anchor range,
// Ctrl toggles the block in the set (Warp's block selection model).
func (p *Pane) clickBlock(b *session.Block, mods ui.Modifiers) {
	bs := p.blockList()
	if p.selSet == nil {
		p.selSet = map[*session.Block]bool{}
	}
	if mods&ui.Shift != 0 && p.selAnchor != nil {
		i0, i1 := -1, -1
		for i, x := range bs {
			if x == p.selAnchor {
				i0 = i
			}
			if x == b {
				i1 = i
			}
		}
		if i0 >= 0 && i1 >= 0 {
			if i0 > i1 {
				i0, i1 = i1, i0
			}
			p.selSet = map[*session.Block]bool{}
			for _, x := range bs[i0 : i1+1] {
				p.selSet[x] = true
			}
			p.sel = b
			return
		}
	}
	if mods&ui.Ctrl != 0 {
		if p.selSet[b] {
			delete(p.selSet, b)
		} else {
			p.selSet[b] = true
		}
		p.sel = b
		return
	}
	p.selSet = map[*session.Block]bool{b: true}
	p.selAnchor = b
	p.sel = b
}

// expandSel moves the focused edge of the selection by d blocks
// (Shift+Up/Down, Warp's expand_selected_blocks).
func (p *Pane) expandSel(d int) {
	bs := p.blockList()
	if len(bs) == 0 {
		return
	}
	if p.sel == nil {
		p.sel = bs[len(bs)-1]
		p.selAnchor = bs[len(bs)-1]
		p.selSet = map[*session.Block]bool{p.sel: true}
		return
	}
	i := indexOfBlock(bs, p.sel) + d
	i = max(0, min(i, len(bs)-1))
	p.sel = bs[i]
	if p.selAnchor == nil {
		p.selAnchor = p.sel
	}
	p.selSet = map[*session.Block]bool{}
	a, b := indexOfBlock(bs, p.selAnchor), i
	if a > b {
		a, b = b, a
	}
	for _, x := range bs[a : b+1] {
		p.selSet[x] = true
	}
}

// selectAllBlocks selects every block (Warp's select_all_blocks).
func (p *Pane) selectAllBlocks() {
	p.selSet = map[*session.Block]bool{}
	for _, b := range p.blockList() {
		p.selSet[b] = true
	}
}

func indexOfBlock(bs []*session.Block, b *session.Block) int {
	for i, x := range bs {
		if x == b {
			return i
		}
	}
	return -1
}

// --- scrolling ---------------------------------------------------------------

// blockTop records a block's content-space Y each frame for scroll-to.
func (p *Pane) scrollToBlock(b *session.Block, bottom bool) {
	y, ok := p.blockTops[b]
	if !ok {
		return
	}
	if bottom {
		y = p.blockBottoms[b] - p.listH.Bounds(nil).H
	}
	p.scroll.Y = max(0, y)
	p.invalidate()
}

// scrollBy scrolls the block list by dy (lines or pages of the view).
func (p *Pane) scrollBy(dy float32) {
	p.scroll.Y = max(0, min(p.scroll.Y+dy, p.scroll.MaxY))
	p.invalidate()
}

// --- bookmarks -----------------------------------------------------------------

func (p *Pane) toggleBookmark(b *session.Block) {
	if p.bookmarks == nil {
		p.bookmarks = map[*session.Block]bool{}
	}
	if p.bookmarks[b] {
		delete(p.bookmarks, b)
	} else {
		p.bookmarks[b] = true
	}
	p.invalidate()
}

// bookmarkNav scrolls to the closest bookmarked block in direction d
// (-1 up, +1 down; Alt+Up/Down, Warp's select_bookmark_*).
func (p *Pane) bookmarkNav(d int) {
	bs := p.blockList()
	cur := indexOfBlock(bs, p.sel)
	if cur < 0 {
		cur = 0
	}
	for i := cur + d; i >= 0 && i < len(bs); i += d {
		if p.bookmarks[bs[i]] {
			p.sel = bs[i]
			p.selSet = map[*session.Block]bool{bs[i]: true}
			p.scrollToBlock(bs[i], false)
			return
		}
	}
}

// --- copying / reinput -----------------------------------------------------------

// selText is the selection's text in a kind ("command"|"output"|
// "filtered"|"block"), also backing Insert into input.
func (p *Pane) selText(kind string) string {
	bs := p.selBlocks()
	if len(bs) == 0 {
		return ""
	}
	var parts []string
	for _, b := range bs {
		switch kind {
		case "command":
			parts = append(parts, b.Command)
		case "output":
			parts = append(parts, b.Output())
		case "filtered":
			out := b.Output()
			if f := p.filters[b]; f != nil && f.Active {
				lines, _ := f.filtered(out)
				out = strings.Join(lines, "\n")
			}
			parts = append(parts, out)
		default: // block: command + output
			parts = append(parts, b.Command+"\n"+b.Output())
		}
	}
	return strings.Join(parts, "\n")
}

// copySelection copies the selected blocks' commands and/or outputs,
// as Warp's block menu items do.
func (p *Pane) copySelection(kind string) {
	if t := p.selText(kind); t != "" {
		p.writeClip(t)
	}
}

// reinput puts the selected commands into the input editor.
func (p *Pane) reinput() {
	bs := p.selBlocks()
	var cmds []string
	for _, b := range bs {
		cmds = append(cmds, b.Command)
	}
	p.ed.Buffer.Set(strings.Join(cmds, "\n"))
	p.inputH.Focus()
	p.invalidate()
}

// --- find bar -------------------------------------------------------------------

// OpenFind opens the in-terminal find bar on either bare/daemon panes
// (searching InitTerm) or block-mode panes.
func (p *Pane) OpenFind() {
	if p.Sess != nil && p.Sess.Bare() {
		p.openFind(nil)
		return
	}
	p.openFind(p.sel)
}

// CloseFind closes the find bar, clears highlights, and restores terminal focus.
func (p *Pane) CloseFind() { p.closeFind() }

// FindNext jumps to the next search match.
func (p *Pane) FindNext() { p.findStep(false) }

// FindPrev jumps to the previous search match.
func (p *Pane) FindPrev() { p.findStep(true) }

// FindStatus returns the current match index (1-based, 0 if none) and total match count.
func (p *Pane) FindStatus() (selected, total int) { return p.findTotals() }

// openFind shows the find bar; scope nil searches every block (or InitTerm when bare).
func (p *Pane) openFind(scope *session.Block) {
	if p.InCopyMode() {
		p.copyMode.active = false
	}
	p.findOpen = true
	p.findScope = scope
	if scope != nil && scope != p.sel {
		p.sel = scope
	}
	if p.findQ != "" {
		p.applyFind()
	}
	p.findInputH.Focus()
	p.invalidate()
}

// applyFind pushes the query to the active terminal(s)' own Search.
func (p *Pane) applyFind() {
	if p.Sess == nil {
		return
	}
	if p.Sess.Bare() {
		if it := p.Sess.InitTerm(); it != nil {
			if p.findQ == "" {
				it.EndSearch()
			} else {
				it.Search(p.findQ)
			}
		}
		p.invalidate()
		return
	}
	for _, b := range p.Sess.Blocks() {
		if p.findScope != nil && b != p.findScope {
			b.Term.EndSearch()
			continue
		}
		if p.findQ == "" {
			b.Term.EndSearch()
		} else {
			b.Term.Search(p.findQ)
		}
	}
}

// findTotals aggregates SearchStatus for "N of M".
func (p *Pane) findTotals() (sel, total int) {
	if p.Sess == nil {
		return 0, 0
	}
	if p.Sess.Bare() {
		if it := p.Sess.InitTerm(); it != nil {
			st := it.SearchStatus()
			return st.Selected, st.Total
		}
		return 0, 0
	}
	for _, b := range p.Sess.Blocks() {
		if p.findScope != nil && b != p.findScope {
			continue
		}
		st := b.Term.SearchStatus()
		total += st.Total
		sel += st.Selected
	}
	return sel, total
}

func (p *Pane) findStep(back bool) {
	if p.Sess == nil {
		return
	}
	if p.Sess.Bare() {
		if it := p.Sess.InitTerm(); it != nil {
			if back {
				it.SearchPrevious()
			} else {
				it.SearchNext()
			}
			p.invalidate()
		}
		return
	}
	b := p.sel
	if b == nil || (p.findScope != nil && b != p.findScope) {
		bs := p.Sess.Blocks()
		if p.findScope != nil {
			b = p.findScope
		} else if len(bs) > 0 {
			b = bs[len(bs)-1]
		}
	}
	if b == nil {
		return
	}
	if back {
		b.Term.SearchPrevious()
	} else {
		b.Term.SearchNext()
	}
}

func (p *Pane) findNext(back bool) { p.findStep(back) }

// findBar is the in-terminal find bar: query, match counter, Enter/Shift+Enter, Esc closes.
func (p *Pane) findBar(c *ui.Context, t *ui.Theme) {
	ui.Row(c).FillWidth().Gap(8).Padding(5, 10).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icons.Search).Size(13, 13).TextColor(t.TextMuted)
		ui.TextInput(c, &p.findQ).Width(240).Bind(&p.findInputH).Focus().
			Label(i18n.T("terminal.keybinding.find_in_terminal")).
			Placeholder(i18n.T("gotta.find.placeholder")).
			OnChange(func() { p.applyFind() }).
			HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind != ui.InputKeyDown {
					return false
				}
				switch {
				case ev.Key == ui.KeyEscape:
					p.closeFind()
					return true
				case ev.Key == ui.KeyEnter:
					p.findStep(ev.Mods&ui.Shift != 0)
					return true
				case ev.Key == ui.KeyF3:
					p.findStep(ev.Mods&ui.Shift != 0)
					return true
				}
				return false
			})
		sel, total := p.findTotals()
		if p.findQ == "" {
			ui.Text(c, "").FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
		} else if total == 0 {
			ui.Text(c, i18n.T("gotta.find.no_matches")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
		} else {
			ui.Text(c, i18n.T("gotta.find.of", sel, total)).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
		}
		ui.Icon(c, icons.ArrowUp).Size(13, 13).TextColor(t.TextMuted).
			OnClick(func() { p.findStep(true) }).Tooltip(i18n.T("gotta.find.prev")).Cursor(ui.CursorPointer)
		ui.Icon(c, icons.JumpDown).Size(13, 13).TextColor(t.TextMuted).
			OnClick(func() { p.findStep(false) }).Tooltip(i18n.T("gotta.find.next")).Cursor(ui.CursorPointer)
		ui.Spacer(c)
		ui.Icon(c, icons.Close).Size(13, 13).TextColor(t.TextMuted).
			OnClick(func() { p.closeFind() }).Tooltip(i18n.T("gotta.find.close")).Cursor(ui.CursorPointer)
	}).Background(t.Surface).BorderWidth(0, 0, 0, 1).BorderColor(t.Border)
}

func (p *Pane) closeFind() {
	p.findOpen, p.findScope = false, nil
	p.findQ = ""
	p.applyFind()
	p.Focus()
	p.invalidate()
}

// --- filter editor ------------------------------------------------------------------

// filterEditor is the per-block output filter row (Warp's block filter
// editor: query + regex/case/invert toggles).
func (p *Pane) filterEditor(c *ui.Context, t *ui.Theme, b *session.Block) {
	f := p.filters[b]
	ui.Row(c).FillWidth().Gap(8).Padding(4, 12).AlignItems(ui.Center).Children(func() {
		ui.TextInput(c, &f.Query).Grow(1).Label(i18n.T("gotta.block.filter_placeholder")).Focus().
			OnChange(func() { f.Active = true; p.invalidate() })
		ui.Text(c, i18n.T("gotta.block.filter_case")).FontSize(fonts.Scale(fonts.SizeCaption)).
			TextColor(tog(t, f.Case)).OnClick(func() { f.Case = !f.Case; p.invalidate() }).Cursor(ui.CursorPointer)
		ui.Text(c, i18n.T("gotta.block.filter_regex")).FontSize(fonts.Scale(fonts.SizeCaption)).
			TextColor(tog(t, f.Regex)).OnClick(func() { f.Regex = !f.Regex; p.invalidate() }).Cursor(ui.CursorPointer)
		ui.Text(c, "NOT").FontSize(fonts.Scale(fonts.SizeCaption)).
			TextColor(tog(t, f.Invert)).OnClick(func() { f.Invert = !f.Invert; p.invalidate() }).Cursor(ui.CursorPointer)
		ui.Text(c, "✕").FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted).OnClick(func() {
			f.Active = false
			f.Query = ""
			p.filterOpen = nil
			p.invalidate()
		}).Cursor(ui.CursorPointer)
	}).Background(t.Surface).BorderWidth(0, 0, 0, 1).BorderColor(t.Border)
}

func tog(t *ui.Theme, on bool) ui.Color {
	if on {
		return t.Accent
	}
	return t.TextMuted
}

// --- sticky header --------------------------------------------------------------

// stickyBlock is the block whose command scrolled above the viewport but
// whose output still shows (Warp's sticky command header).
func (p *Pane) stickyBlock() *session.Block {
	if !p.sticky {
		return nil
	}
	for _, b := range p.blockList() {
		top, ok1 := p.blockTops[b]
		bot, ok2 := p.blockBottoms[b]
		if !ok1 || !ok2 || !hasOutput(b) {
			continue
		}
		// the command row scrolled above the list top, output still shows
		if top+28 < p.scroll.Y && bot > p.scroll.Y+60 {
			return b
		}
	}
	return nil
}

// stickyBar renders the pinned header (command + cwd) when stickyBlock
// reports one. Rendered over the scroll list's top.
func (p *Pane) stickyBar(c *ui.Context, t *ui.Theme, b *session.Block) {
	ui.Box(c).FillWidth().Background(p.Th.UI().Background).Children(func() {
		ui.Column(c).Children(func() {
			ui.Row(c).FillWidth().Gap(10).Padding(4, 12, 2, 12).AlignItems(ui.Baseline).Children(func() {
				ui.Icon(c, icons.Folder).Size(12, 12).TextColor(t.TextMuted)
				ui.Text(c, shortHome(b.Cwd())).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption))
				ui.Spacer(c)
			})
			ui.Text(c, b.Command).Font(p.monoFont()).FontSize(p.fontSize).Bold().Padding(1, 12)
		})
	}).BorderWidth(0, 0, 0, 1).BorderColor(t.Border)
}

// --- banners ----------------------------------------------------------------------

// banner is one dismissible notice row (Warp's block-list banners).
type banner struct {
	kind    string // "shell-exited" | "slow-start" | "clipboard"
	text    string
	actions []bannerAction
}

type bannerAction struct {
	label string
	run   func()
}

// addBanner queues a banner (deduped by kind+text); rendered above the
// block list.
func (p *Pane) addBanner(b banner) {
	for _, x := range p.banners {
		if x.kind == b.kind && x.text == b.text {
			return
		}
	}
	p.banners = append(p.banners, b)
	p.invalidate()
}

func (p *Pane) bannerView(c *ui.Context, t *ui.Theme, b banner, i int) {
	ui.Row(c).FillWidth().Gap(10).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, b.text).FontSize(fonts.Scale(fonts.SizeItem)).Grow(1)
		for _, a := range b.actions {
			a := a
			ui.Text(c, a.label).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.Accent).
				OnClick(func() { a.run(); p.banners = append(p.banners[:i], p.banners[i+1:]...); p.invalidate() }).
				Cursor(ui.CursorPointer)
		}
		ui.Text(c, "✕").FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted).
			OnClick(func() { p.banners = append(p.banners[:i], p.banners[i+1:]...); p.invalidate() }).
			Cursor(ui.CursorPointer)
	}).Background(t.Surface).BorderWidth(0, 0, 0, 1).BorderColor(t.Border)
}

// --- notifications ------------------------------------------------------------------

// notifyDuration is the long-command threshold (seconds); -1 disables.
func (p *Pane) notifyDuration() int { return p.notifySecs }

// checkDone fires a desktop notification for a long block that finished
// while the window was unfocused (Warp's notifications setting).
func (p *Pane) checkDone(b *session.Block) {
	if p.notified == nil {
		p.notified = map[*session.Block]bool{}
	}
	if p.notified[b] || p.notifySecs <= 0 {
		return
	}
	d := b.Duration()
	if d < time.Duration(p.notifySecs)*time.Second {
		return
	}
	p.notified[b] = true
	if p.winFocused == nil || p.winFocused() {
		return
	}
	status := i18n.T("terminal.notification.finished")
	if code := b.ExitCode(); code != 0 {
		status = i18n.T("terminal.notification.failed")
	}
	n := mygo.NewNotification(mygo.NotificationOptions{
		Title: b.Command + status,
		Body:  i18n.T("terminal.notification.finished_after", shortHome(b.Cwd()), int(d.Seconds())),
	})
	_ = n.Show()
}

// onBlockDone runs on the UI thread via doneCh; the session goroutine
// already recorded history.
func (p *Pane) onBlockDone(b *session.Block) { p.checkDone(b) }

// --- exported commands (workspace keymap dispatch) ----------------------------

// CmdBookmark toggles the selected block's bookmark (Ctrl+Shift+B).
func (p *Pane) CmdBookmark() {
	if p.sel != nil {
		p.toggleBookmark(p.sel)
	}
}

// CmdSelectAll selects every block.
func (p *Pane) CmdSelectAll() { p.selectAllBlocks() }

// CmdExpandSel extends the block selection by d.
func (p *Pane) CmdExpandSel(d int) { p.expandSel(d) }

// CmdMoveSel moves the block focus by d (Ctrl+Up/Down).
func (p *Pane) CmdMoveSel(d int) {
	p.moveSel(d)
	if p.sel != nil {
		p.selSet = map[*session.Block]bool{p.sel: true}
		p.selAnchor = p.sel
	}
}

// CmdScrollSel scrolls to the selected block's top/bottom.
func (p *Pane) CmdScrollSel(bottom bool) {
	if p.sel != nil {
		p.scrollToBlock(p.sel, bottom)
	}
}

// CmdOpenFind opens the find bar (Ctrl+Shift+F).
func (p *Pane) CmdOpenFind() { p.OpenFind() }

// CmdBookmarkNav selects the closest bookmark in direction d (Alt+Up/Down).
func (p *Pane) CmdBookmarkNav(d int) { p.bookmarkNav(d) }

// CmdScrollLine scrolls by one row-height unit; CmdScrollPage by the view.
func (p *Pane) CmdScrollLine(d float32) { p.scrollBy(d * p.cellH) }
func (p *Pane) CmdScrollPage(d float32) { p.scrollBy(d * p.listH.Bounds(nil).H) }

// CmdReinput puts the selected commands into the input.
func (p *Pane) CmdReinput() { p.reinput() }

// CmdCopyBlock copies the selection ("command"|"output"|"filtered"|"block").
func (p *Pane) CmdCopyBlock(kind string) { p.copySelection(kind) }

// CmdSticky toggles the sticky command header.
func (p *Pane) CmdSticky() { p.sticky = !p.sticky; p.invalidate() }

// FindOpen reports whether the find bar shows (tests + scenes).
func (p *Pane) FindOpen() bool { return p.findOpen }

// SetWinFocused sets the unfocused-window check for notifications.
func (p *Pane) SetWinFocused(fn func() bool) { p.winFocused = fn }

// SelCount returns the multi-selection size (tests).
func (p *Pane) SelCount() int {
	if len(p.selSet) == 0 {
		if p.sel == nil {
			return 0
		}
		return 1
	}
	return len(p.selSet)
}

// Bookmarked reports whether b is bookmarked (tests).
func (p *Pane) Bookmarked(b *session.Block) bool { return p.bookmarks[b] }

// FilterFor returns the block's filter (tests).
func (p *Pane) FilterFor(b *session.Block) *blockFilter { return p.filters[b] }

// CmdToggleFilter opens the selected/last block's filter editor.
func (p *Pane) CmdToggleFilter() {
	b := p.sel
	if b == nil {
		if bs := p.Sess.Blocks(); len(bs) > 0 {
			b = bs[len(bs)-1]
		}
	}
	if b != nil {
		p.toggleFilter(b)
	}
}

// openLink resolves a link the way the pane's link hook does, falling
// back to the system handler.
func (p *Pane) openLink(lnk string) {
	if p.OnOpenLink != nil && p.OnOpenLink(lnk) {
		return
	}
	p.svcMu.Lock()
	svc := p.svc
	p.svcMu.Unlock()
	if svc != (ui.Services{}) {
		svc.OpenURL(lnk)
	}
}

// dirOf is the containing directory of a path (Windows or POSIX).
func dirOf(p string) string {
	if i := strings.LastIndexAny(p, "/\\"); i > 0 {
		return p[:i]
	}
	return p
}

// showInExplorer reveals the file in the OS file manager.
func (p *Pane) showInExplorer(path string) {
	p.svcMu.Lock()
	svc := p.svc
	p.svcMu.Unlock()
	if svc != (ui.Services{}) {
		svc.OpenURL("file:///" + dirOf(path))
	}
}

// --- scene/test accessors ----------------------------------------------------

// ClickBlock selects blocks[i] with the given modifiers.
func (p *Pane) ClickBlock(i int, mods ui.Modifiers) {
	bs := p.blockList()
	if i >= 0 && i < len(bs) {
		p.clickBlock(bs[i], mods)
		p.invalidate()
	}
}

// BookmarkIdx toggles blocks[i]'s bookmark.
func (p *Pane) BookmarkIdx(i int) {
	bs := p.blockList()
	if i >= 0 && i < len(bs) {
		p.toggleBookmark(bs[i])
	}
}

// SetFilterQ sets blocks[i]'s filter query (active when non-empty).
func (p *Pane) SetFilterQ(i int, q string) {
	bs := p.blockList()
	if i >= 0 && i < len(bs) {
		if p.filters == nil {
			p.filters = map[*session.Block]*blockFilter{}
		}
		f := p.filters[bs[i]]
		if f == nil {
			f = &blockFilter{}
			p.filters[bs[i]] = f
		}
		f.Query, f.Active = q, q != ""
		p.invalidate()
	}
}

// OpenFindQ opens the find bar preset with q.
func (p *Pane) OpenFindQ(q string) {
	p.openFind(nil)
	p.findQ = q
	p.applyFind()
}

// ScrollY sets the block-list scroll offset.
func (p *Pane) ScrollY(y float32) { p.scroll.Y = y; p.invalidate() }
