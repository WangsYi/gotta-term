package termview

// Rex-style keyboard Copy Mode for bare/daemon terminal panes: captures a
// clean snapshot of the terminal's lines, exposes Vim + standard motions,
// visual character/line selection, forward '/' search with n/N, and yanks
// selection (or current line) to the clipboard before restoring terminal focus.

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
)

type copySelMode int

const (
	copySelNone copySelMode = iota
	copySelChar             // 'v': character-wise visual selection
	copySelLine             // 'V': line-wise visual selection
)

type copyMatch struct {
	row      int
	startCol int // rune offset, inclusive
	endCol   int // rune offset, exclusive
}

type copyModeState struct {
	active     bool
	lines      [][]rune
	row, col   int
	desiredCol int
	viewTop    int
	viewRows   int

	selMode              copySelMode
	anchorRow, anchorCol int

	searching   bool
	searchQuery string
	stripSlash  bool
	searchH     ui.Handle
	matches     []copyMatch
	matchIdx    int
}

// InCopyMode reports whether Rex keyboard Copy Mode is currently active.
func (p *Pane) InCopyMode() bool {
	return p != nil && p.copyMode != nil && p.copyMode.active
}

// ToggleCopyMode enters Copy Mode when inactive, or exits it when active.
func (p *Pane) ToggleCopyMode() {
	if p == nil {
		return
	}
	if p.InCopyMode() {
		p.ExitCopyMode()
	} else {
		p.EnterCopyMode()
	}
}

// EnterCopyMode snapshots the pane's terminal text and activates Copy Mode.
func (p *Pane) EnterCopyMode() {
	if p == nil {
		return
	}
	if p.findOpen {
		p.closeFind()
	}
	lines := p.snapshotCopyLines()
	viewRows := p.rows
	if viewRows <= 0 {
		viewRows = 24
	}
	lastRow := len(lines) - 1
	if lastRow < 0 {
		lastRow = 0
	}
	viewTop := max(0, len(lines)-viewRows)
	p.copyMode = &copyModeState{
		active:   true,
		lines:    lines,
		row:      lastRow,
		col:      0,
		viewTop:  viewTop,
		viewRows: viewRows,
		matchIdx: -1,
	}
	p.copyModeH.Focus()
	p.invalidate()
}

// ExitCopyMode leaves Copy Mode without copying and restores terminal focus.
func (p *Pane) ExitCopyMode() {
	if p == nil || p.copyMode == nil || !p.copyMode.active {
		return
	}
	p.copyMode.active = false
	p.copyMode.searching = false
	p.Focus()
	p.invalidate()
}

// CopyModeCursor returns the active Copy Mode cursor (0-indexed row, col).
func (p *Pane) CopyModeCursor() (row, col int) {
	if !p.InCopyMode() {
		return 0, 0
	}
	return p.copyMode.row, p.copyMode.col
}

// CopyModeSelection returns the text currently selected in Copy Mode (or the
// current line when no visual selection is active).
func (p *Pane) CopyModeSelection() string {
	if !p.InCopyMode() {
		return ""
	}
	return p.copyMode.selectedText()
}

// CopyModeHandleKey dispatches a key event to Copy Mode (used by view input
// handling and unit tests). Returns true when handled.
func (p *Pane) CopyModeHandleKey(mods ui.Modifiers, key ui.Key) bool {
	if !p.InCopyMode() {
		return false
	}
	return p.copyModeHandleKey(ui.InputEvent{
		Kind: ui.InputKeyDown,
		Mods: mods,
		Key:  key,
	})
}

func (p *Pane) snapshotCopyLines() [][]rune {
	var raw string
	if p.Sess != nil {
		if it := p.Sess.InitTerm(); it != nil {
			raw = it.Text()
		}
		if !p.Sess.Bare() {
			var parts []string
			if strings.TrimSpace(raw) != "" {
				parts = append(parts, raw)
			}
			for _, b := range p.Sess.Blocks() {
				if b.Command != "" {
					parts = append(parts, b.Command)
				}
				if out := b.Output(); out != "" {
					parts = append(parts, out)
				}
			}
			raw = strings.Join(parts, "\n")
		}
	}
	return parseCopyLines(raw)
}

func parseCopyLines(raw string) [][]rune {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	split := strings.Split(raw, "\n")
	end := len(split)
	for end > 0 && strings.TrimSpace(split[end-1]) == "" {
		end--
	}
	if end == 0 {
		return [][]rune{{}}
	}
	lines := make([][]rune, end)
	for i := 0; i < end; i++ {
		lines[i] = []rune(strings.TrimRight(split[i], " \t"))
	}
	return lines
}

// --- cursor & motion helpers -------------------------------------------------

func (cm *copyModeState) maxCol(row int) int {
	if row < 0 || row >= len(cm.lines) || len(cm.lines[row]) == 0 {
		return 0
	}
	return len(cm.lines[row]) - 1
}

func (cm *copyModeState) clampCursor() {
	if len(cm.lines) == 0 {
		cm.lines = [][]rune{{}}
	}
	cm.row = max(0, min(cm.row, len(cm.lines)-1))
	cm.col = max(0, min(cm.col, cm.maxCol(cm.row)))
}

func (cm *copyModeState) ensureCursorVisible() {
	rows := cm.viewRows
	if rows <= 0 {
		rows = 24
	}
	if cm.row < cm.viewTop {
		cm.viewTop = cm.row
	} else if cm.row >= cm.viewTop+rows {
		cm.viewTop = cm.row - rows + 1
	}
	maxTop := max(0, len(cm.lines)-rows)
	cm.viewTop = max(0, min(cm.viewTop, maxTop))
}

func (cm *copyModeState) moveLeft() {
	if cm.col > 0 {
		cm.col--
	}
	cm.desiredCol = cm.col
}

func (cm *copyModeState) moveRight() {
	if m := cm.maxCol(cm.row); cm.col < m {
		cm.col++
	}
	cm.desiredCol = cm.col
}

func (cm *copyModeState) moveVert(delta int) {
	cm.row = max(0, min(cm.row+delta, len(cm.lines)-1))
	cm.col = min(cm.desiredCol, cm.maxCol(cm.row))
	cm.ensureCursorVisible()
}

func (cm *copyModeState) moveLineStart() {
	cm.col = 0
	cm.desiredCol = 0
}

func (cm *copyModeState) moveFirstNonSpace() {
	line := cm.lines[cm.row]
	col := 0
	for col < len(line) && unicode.IsSpace(line[col]) {
		col++
	}
	if col >= len(line) && len(line) > 0 {
		col = len(line) - 1
	}
	cm.col = col
	cm.desiredCol = col
}

func (cm *copyModeState) moveLineEnd() {
	cm.col = cm.maxCol(cm.row)
	cm.desiredCol = cm.col
}

func (cm *copyModeState) moveTop() {
	cm.row = 0
	cm.col = 0
	cm.desiredCol = 0
	cm.ensureCursorVisible()
}

func (cm *copyModeState) moveBottom() {
	cm.row = len(cm.lines) - 1
	cm.col = min(cm.desiredCol, cm.maxCol(cm.row))
	cm.ensureCursorVisible()
}

func (cm *copyModeState) pageStep(half bool, dir int) {
	rows := cm.viewRows
	if rows <= 0 {
		rows = 24
	}
	step := rows - 1
	if half {
		step = rows / 2
	}
	if step < 1 {
		step = 1
	}
	cm.moveVert(dir * step)
}

func charClass(r rune) int {
	if unicode.IsSpace(r) {
		return 0
	}
	if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
		return 1
	}
	return 2
}

// moveWordForward implements Vim 'w': start of next word.
func (cm *copyModeState) moveWordForward() {
	r, c := cm.row, cm.col
	line := cm.lines[r]
	if len(line) > 0 && c < len(line) {
		cls := charClass(line[c])
		if cls != 0 {
			for c < len(line) && charClass(line[c]) == cls {
				c++
			}
		}
	} else {
		c = len(line)
	}
	for {
		line = cm.lines[r]
		for c < len(line) && charClass(line[c]) == 0 {
			c++
		}
		if c < len(line) {
			cm.row, cm.col, cm.desiredCol = r, c, c
			cm.ensureCursorVisible()
			return
		}
		if r+1 >= len(cm.lines) {
			cm.row = r
			cm.col = cm.maxCol(r)
			cm.desiredCol = cm.col
			cm.ensureCursorVisible()
			return
		}
		r++
		c = 0
	}
}

// moveWordBackward implements Vim 'b': start of previous word.
func (cm *copyModeState) moveWordBackward() {
	r, c := cm.row, cm.col
	stepBack := func() bool {
		if c > 0 {
			c--
			return true
		}
		for r > 0 {
			r--
			if len(cm.lines[r]) > 0 {
				c = len(cm.lines[r]) - 1
				return true
			}
		}
		return false
	}
	if !stepBack() {
		cm.row, cm.col, cm.desiredCol = 0, 0, 0
		cm.ensureCursorVisible()
		return
	}
	for {
		line := cm.lines[r]
		if len(line) > 0 && charClass(line[c]) != 0 {
			break
		}
		if !stepBack() {
			cm.row, cm.col, cm.desiredCol = 0, 0, 0
			cm.ensureCursorVisible()
			return
		}
	}
	line := cm.lines[r]
	cls := charClass(line[c])
	for c > 0 && charClass(line[c-1]) == cls {
		c--
	}
	cm.row, cm.col, cm.desiredCol = r, c, c
	cm.ensureCursorVisible()
}

// moveWordEnd implements Vim 'e': end of current or next word.
func (cm *copyModeState) moveWordEnd() {
	r, c := cm.row, cm.col
	stepFwd := func() bool {
		if c+1 < len(cm.lines[r]) {
			c++
			return true
		}
		for r+1 < len(cm.lines) {
			r++
			if len(cm.lines[r]) > 0 {
				c = 0
				return true
			}
		}
		return false
	}
	if !stepFwd() {
		cm.col = cm.maxCol(cm.row)
		cm.desiredCol = cm.col
		return
	}
	for {
		line := cm.lines[r]
		if len(line) > 0 && charClass(line[c]) != 0 {
			break
		}
		if !stepFwd() {
			cm.row = r
			cm.col = cm.maxCol(r)
			cm.desiredCol = cm.col
			cm.ensureCursorVisible()
			return
		}
	}
	line := cm.lines[r]
	cls := charClass(line[c])
	for c+1 < len(line) && charClass(line[c+1]) == cls {
		c++
	}
	cm.row, cm.col, cm.desiredCol = r, c, c
	cm.ensureCursorVisible()
}

// --- visual selection --------------------------------------------------------

func (cm *copyModeState) toggleVisual(mode copySelMode) {
	if cm.selMode == mode {
		cm.selMode = copySelNone
		return
	}
	if cm.selMode == copySelNone {
		cm.anchorRow, cm.anchorCol = cm.row, cm.col
	}
	cm.selMode = mode
}

func (cm *copyModeState) selBounds() (r0, c0, r1, c1 int, ok bool) {
	if cm.selMode == copySelNone {
		return 0, 0, 0, 0, false
	}
	r0, c0 = cm.anchorRow, cm.anchorCol
	r1, c1 = cm.row, cm.col
	if r0 > r1 || (r0 == r1 && c0 > c1) {
		r0, c0, r1, c1 = r1, c1, r0, c0
	}
	return r0, c0, r1, c1, true
}

func (cm *copyModeState) isSelected(row, col int) bool {
	r0, c0, r1, c1, ok := cm.selBounds()
	if !ok {
		return false
	}
	if row < r0 || row > r1 {
		return false
	}
	if cm.selMode == copySelLine {
		return true
	}
	if r0 == r1 {
		return col >= c0 && col <= c1
	}
	if row == r0 {
		return col >= c0
	}
	if row == r1 {
		return col <= c1
	}
	return true
}

func (cm *copyModeState) selectedText() string {
	cm.clampCursor()
	if cm.selMode == copySelNone {
		return string(cm.lines[cm.row])
	}
	r0, c0, r1, c1, _ := cm.selBounds()
	if cm.selMode == copySelLine {
		parts := make([]string, 0, r1-r0+1)
		for r := r0; r <= r1; r++ {
			parts = append(parts, string(cm.lines[r]))
		}
		return strings.Join(parts, "\n")
	}
	// Character-wise visual selection (inclusive of cursor cell).
	if r0 == r1 {
		line := cm.lines[r0]
		if len(line) == 0 || c0 >= len(line) {
			return ""
		}
		end := min(c1+1, len(line))
		return string(line[c0:end])
	}
	parts := make([]string, 0, r1-r0+1)
	first := cm.lines[r0]
	if c0 < len(first) {
		parts = append(parts, string(first[c0:]))
	} else {
		parts = append(parts, "")
	}
	for r := r0 + 1; r < r1; r++ {
		parts = append(parts, string(cm.lines[r]))
	}
	last := cm.lines[r1]
	end := min(c1+1, len(last))
	parts = append(parts, string(last[:end]))
	return strings.Join(parts, "\n")
}

// --- forward search ('/' + n / N) -------------------------------------------

func (cm *copyModeState) updateSearch() {
	cm.matches = nil
	cm.matchIdx = -1
	q := strings.ToLower(cm.searchQuery)
	if q == "" {
		return
	}
	qRunes := []rune(q)
	qLen := len(qRunes)
	for r, line := range cm.lines {
		if len(line) < qLen {
			continue
		}
		lower := []rune(strings.ToLower(string(line)))
		if len(lower) != len(line) {
			// Rare Unicode case-folding length change: match per-rune lowercase.
			lower = make([]rune, len(line))
			for i, ch := range line {
				lower[i] = unicode.ToLower(ch)
			}
		}
		for c := 0; c+qLen <= len(lower); c++ {
			matched := true
			for k := 0; k < qLen; k++ {
				if lower[c+k] != qRunes[k] {
					matched = false
					break
				}
			}
			if matched {
				cm.matches = append(cm.matches, copyMatch{row: r, startCol: c, endCol: c + qLen})
				c += qLen - 1
			}
		}
	}
	if len(cm.matches) == 0 {
		return
	}
	// Pick first match at or after cursor, wrapping to index 0.
	idx := 0
	for i, m := range cm.matches {
		if m.row > cm.row || (m.row == cm.row && m.startCol >= cm.col) {
			idx = i
			break
		}
	}
	cm.jumpMatch(idx)
}

func (cm *copyModeState) jumpMatch(idx int) {
	if len(cm.matches) == 0 {
		cm.matchIdx = -1
		return
	}
	n := len(cm.matches)
	idx = ((idx % n) + n) % n
	cm.matchIdx = idx
	m := cm.matches[idx]
	cm.row = m.row
	cm.col = m.startCol
	cm.desiredCol = m.startCol
	cm.ensureCursorVisible()
}

func (cm *copyModeState) nextMatch(back bool) {
	if len(cm.matches) == 0 {
		return
	}
	if cm.matchIdx < 0 {
		cm.jumpMatch(0)
		return
	}
	if back {
		cm.jumpMatch(cm.matchIdx - 1)
	} else {
		cm.jumpMatch(cm.matchIdx + 1)
	}
}

// --- input handling & yank ---------------------------------------------------

func (p *Pane) copyModeYankAndExit() {
	if !p.InCopyMode() {
		return
	}
	text := p.copyMode.selectedText()
	p.writeClip(text)
	if p.OnCopy != nil {
		p.OnCopy(text)
	}
	p.ExitCopyMode()
}

func (p *Pane) copyModeHandleKey(ev ui.InputEvent) bool {
	if !p.InCopyMode() || ev.Kind != ui.InputKeyDown {
		return false
	}
	cm := p.copyMode
	ctrl := ev.Mods&ui.Ctrl != 0
	shift := ev.Mods&ui.Shift != 0
	alt := ev.Mods&ui.Alt != 0
	if alt {
		return false
	}
	if ctrl {
		if shift {
			return false
		}
		switch ev.Key {
		case ui.KeyU:
			cm.pageStep(true, -1)
		case ui.KeyD:
			cm.pageStep(true, 1)
		case ui.KeyB:
			cm.pageStep(false, -1)
		case ui.KeyF:
			cm.pageStep(false, 1)
		default:
			return false
		}
		p.invalidate()
		return true
	}

	switch ev.Key {
	case ui.KeyEscape:
		p.ExitCopyMode()
		return true
	case ui.KeyQ:
		if !shift {
			p.ExitCopyMode()
			return true
		}
	case ui.KeyEnter:
		p.copyModeYankAndExit()
		return true
	case ui.KeyY:
		if !shift {
			p.copyModeYankAndExit()
			return true
		}
	case ui.KeyH, ui.KeyLeft:
		if !shift {
			cm.moveLeft()
			p.invalidate()
			return true
		}
	case ui.KeyL, ui.KeyRight:
		if !shift {
			cm.moveRight()
			p.invalidate()
			return true
		}
	case ui.KeyK, ui.KeyUp:
		if !shift {
			cm.moveVert(-1)
			p.invalidate()
			return true
		}
	case ui.KeyJ, ui.KeyDown:
		if !shift {
			cm.moveVert(1)
			p.invalidate()
			return true
		}
	case ui.KeyW:
		if !shift {
			cm.moveWordForward()
			p.invalidate()
			return true
		}
	case ui.KeyB:
		if !shift {
			cm.moveWordBackward()
			p.invalidate()
			return true
		}
	case ui.KeyE:
		if !shift {
			cm.moveWordEnd()
			p.invalidate()
			return true
		}
	case ui.Key0:
		if !shift {
			cm.moveLineStart()
			p.invalidate()
			return true
		}
	case ui.KeyHome:
		cm.moveLineStart()
		p.invalidate()
		return true
	case ui.Key4:
		if shift { // '$'
			cm.moveLineEnd()
			p.invalidate()
			return true
		}
	case ui.Key6:
		if shift { // '^'
			cm.moveFirstNonSpace()
			p.invalidate()
			return true
		}
	case ui.KeyEnd:
		cm.moveLineEnd()
		p.invalidate()
		return true
	case ui.KeyG:
		if shift {
			cm.moveBottom()
		} else {
			cm.moveTop()
		}
		p.invalidate()
		return true
	case ui.KeyPageUp:
		cm.pageStep(false, -1)
		p.invalidate()
		return true
	case ui.KeyPageDown:
		cm.pageStep(false, 1)
		p.invalidate()
		return true
	case ui.KeyV:
		if shift {
			cm.toggleVisual(copySelLine)
		} else {
			cm.toggleVisual(copySelChar)
		}
		p.invalidate()
		return true
	case ui.KeySlash:
		if !shift {
			cm.searching = true
			cm.stripSlash = true
			cm.searchQuery = ""
			cm.matches = nil
			cm.matchIdx = -1
			cm.searchH.Focus()
			p.invalidate()
			return true
		}
	case ui.KeyN:
		cm.nextMatch(shift)
		p.invalidate()
		return true
	}
	return false
}

// --- rendering ---------------------------------------------------------------

func (p *Pane) copyModeView(c *ui.Context, t *ui.Theme) {
	cm := p.copyMode
	cm.clampCursor()

	// Refresh viewport row count from laid-out viewport height when available.
	if r := p.copyModeH.Bounds(c); r.H > 0 && p.cellH > 0 {
		rows := int((r.H - 12) / p.cellH)
		if rows > 0 && rows != cm.viewRows {
			cm.viewRows = rows
			cm.ensureCursorVisible()
		}
	}

	ui.Column(c).Fill().Children(func() {
		// Compact icon-first header bar.
		p.copyModeBar(c, t, cm)

		// Keyboard-driven snapshot viewport.
		vp := ui.Box(c).Grow(1).MinHeight(0).FillWidth().Padding(6, 10).ClipY().
			Focusable().Bind(&p.copyModeH).
			HandleInput(p.copyModeHandleKey)
		if p.wfocus && !cm.searching {
			vp.Focus()
		}
		vp.Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				end := min(len(cm.lines), cm.viewTop+max(cm.viewRows, 1))
				for row := cm.viewTop; row < end; row++ {
					p.copyModeRow(c, t, cm, row)
				}
			})
		})
	})
}

func (p *Pane) copyModeBar(c *ui.Context, t *ui.Theme, cm *copyModeState) {
	modeKey := "gotta.copymode.mode_copy"
	badgeBg := t.Accent.Alpha(0.18)
	badgeFg := t.Accent
	switch cm.selMode {
	case copySelChar:
		modeKey = "gotta.copymode.mode_visual"
		badgeBg = t.Accent
		badgeFg = ui.Hex("#FFFFFF")
	case copySelLine:
		modeKey = "gotta.copymode.mode_line"
		badgeBg = t.Accent
		badgeFg = ui.Hex("#FFFFFF")
	}

	ui.Row(c).FillWidth().Gap(8).Padding(5, 10).AlignItems(ui.Center).Children(func() {
		// Mode badge pill.
		ui.Text(c, i18n.T(modeKey)).FontSize(fonts.Scale(fonts.SizeBadge)).Bold().
			TextColor(badgeFg).Background(badgeBg).Padding(1, 6).Radius(4)

		if cm.searching {
			if cm.stripSlash && strings.HasPrefix(cm.searchQuery, "/") {
				cm.stripSlash = false
				cm.searchQuery = cm.searchQuery[1:]
				cm.updateSearch()
			}
			ui.Icon(c, icons.Search).Size(12, 12).TextColor(t.TextMuted)
			ui.TextInput(c, &cm.searchQuery).Width(200).Bind(&cm.searchH).Focus().
				Label(i18n.T("gotta.copymode.search_placeholder")).
				Placeholder(i18n.T("gotta.copymode.search_placeholder")).
				OnChange(func() {
					if cm.stripSlash && strings.HasPrefix(cm.searchQuery, "/") {
						cm.stripSlash = false
						cm.searchQuery = cm.searchQuery[1:]
					}
					cm.updateSearch()
					p.invalidate()
				}).
				HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind != ui.InputKeyDown {
						return false
					}
					switch ev.Key {
					case ui.KeyEnter:
						cm.searching = false
						p.copyModeH.Focus(c)
						p.invalidate()
						return true
					case ui.KeyEscape:
						cm.searching = false
						cm.searchQuery = ""
						cm.matches = nil
						cm.matchIdx = -1
						p.copyModeH.Focus(c)
						p.invalidate()
						return true
					}
					return false
				})
			if cm.searchQuery != "" {
				if len(cm.matches) == 0 {
					ui.Text(c, i18n.T("gotta.find.no_matches")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
				} else {
					ui.Text(c, fmt.Sprintf("%d/%d", cm.matchIdx+1, len(cm.matches))).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
				}
			}
			ui.Icon(c, icons.ArrowUp).Size(12, 12).TextColor(t.TextMuted).
				Tooltip(i18n.T("gotta.find.prev")).OnClick(func() { cm.nextMatch(true); p.invalidate() }).Cursor(ui.CursorPointer)
			ui.Icon(c, icons.JumpDown).Size(12, 12).TextColor(t.TextMuted).
				Tooltip(i18n.T("gotta.find.next")).OnClick(func() { cm.nextMatch(false); p.invalidate() }).Cursor(ui.CursorPointer)
		} else {
			if cm.searchQuery != "" {
				label := "/" + cm.searchQuery
				if len(cm.matches) > 0 {
					label += fmt.Sprintf(" %d/%d", cm.matchIdx+1, len(cm.matches))
				}
				ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
			}
			ui.Text(c, i18n.T("gotta.copymode.pos", cm.row+1, cm.col+1)).
				Font(p.monoFont()).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
		}

		ui.Spacer(c)
		if !cm.searching {
			ui.Icon(c, icons.Search).Size(13, 13).TextColor(t.TextMuted).
				Tooltip(i18n.T("gotta.copymode.search_hint")).
				OnClick(func() {
					cm.searching = true
					cm.stripSlash = false
					cm.searchH.Focus(c)
					p.invalidate()
				}).Cursor(ui.CursorPointer)
		}
		ui.Icon(c, icons.Copy).Size(13, 13).TextColor(t.TextMuted).
			Tooltip(i18n.T("gotta.copymode.copy_tip")).
			OnClick(func() { p.copyModeYankAndExit() }).Cursor(ui.CursorPointer)
		ui.Icon(c, icons.Close).Size(13, 13).TextColor(t.TextMuted).
			Tooltip(i18n.T("gotta.copymode.exit_tip")).
			OnClick(func() { p.ExitCopyMode() }).Cursor(ui.CursorPointer)
	}).Background(t.Surface).BorderWidth(0, 0, 0, 1).BorderColor(t.Border)
}

func (p *Pane) copyModeRow(c *ui.Context, t *ui.Theme, cm *copyModeState, row int) {
	line := cm.lines[row]
	mono := p.monoFont()
	sz := p.fontSize
	if sz <= 0 {
		sz = FontSize
	}

	// Highlight colors.
	cursorBg := t.Accent
	cursorFg := ui.Hex("#FFFFFF")
	selBg := t.Accent.Alpha(0.32)
	matchBg := ui.Hex("#6b5b1f")
	activeMatchBg := ui.Hex("#9a7b16")
	if !t.Dark {
		matchBg = ui.Hex("#fef08a")
		activeMatchBg = ui.Hex("#facc15")
	}

	// Build a single space cell for empty lines so cursor / line-select still renders cleanly.
	if len(line) == 0 {
		sp := ui.Span{Text: " "}
		if cm.row == row {
			sp.Background = cursorBg
			sp.Color = cursorFg
		} else if cm.isSelected(row, 0) {
			sp.Background = selBg
		}
		ui.RichText(c, sp).Font(mono).FontSize(sz).SingleLine()
		return
	}

	// Per-cell highlight classification (0=normal, 1=match, 2=activeMatch, 3=sel, 4=cursor).
	styles := make([]uint8, len(line))
	for i, m := range cm.matches {
		if m.row != row {
			continue
		}
		st := uint8(1)
		if i == cm.matchIdx {
			st = 2
		}
		for col := max(0, m.startCol); col < min(len(line), m.endCol); col++ {
			if st > styles[col] {
				styles[col] = st
			}
		}
	}
	if cm.selMode != copySelNone {
		for col := range line {
			if cm.isSelected(row, col) {
				styles[col] = 3
			}
		}
	}
	if cm.row == row && cm.col >= 0 && cm.col < len(line) {
		styles[cm.col] = 4
	}

	// Coalesce contiguous runs with identical style into RichText spans.
	var spans []ui.Span
	for start := 0; start < len(line); {
		st := styles[start]
		end := start + 1
		for end < len(line) && styles[end] == st {
			end++
		}
		sp := ui.Span{Text: string(line[start:end])}
		switch st {
		case 1:
			sp.Background = matchBg
		case 2:
			sp.Background = activeMatchBg
		case 3:
			sp.Background = selBg
		case 4:
			sp.Background = cursorBg
			sp.Color = cursorFg
		}
		spans = append(spans, sp)
		start = end
	}
	ui.RichText(c, spans...).Font(mono).FontSize(sz).TextColor(t.Text).SingleLine()
}
