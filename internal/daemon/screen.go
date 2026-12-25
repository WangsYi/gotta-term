package daemon

import (
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	maxScreenLines = 4000
	defaultScrCols = 120
	defaultScrRows = 32
)

type screenLine struct {
	text    string
	wrapped bool
}

type vtGrid struct {
	cols        int
	rows        int
	cells       [][]rune
	wrapped     []bool
	row         int
	col         int
	savedRow    int
	savedCol    int
	pendingWrap bool
	maxRowUsed  int
}

func newVTGrid(cols, rows int) *vtGrid {
	if cols <= 0 {
		cols = defaultScrCols
	}
	if rows <= 0 {
		rows = defaultScrRows
	}
	g := &vtGrid{
		cols:    cols,
		rows:    rows,
		cells:   make([][]rune, rows),
		wrapped: make([]bool, rows),
	}
	for r := range rows {
		g.cells[r] = makeBlankRow(cols)
	}
	return g
}

func makeBlankRow(cols int) []rune {
	row := make([]rune, cols)
	for i := range row {
		row[i] = ' '
	}
	return row
}

func (g *vtGrid) clearAll() {
	for r := range g.rows {
		g.cells[r] = makeBlankRow(g.cols)
		g.wrapped[r] = false
	}
	g.maxRowUsed = 0
	g.pendingWrap = false
}

func (g *vtGrid) resize(cols, rows int) {
	if cols <= 0 || rows <= 0 || (cols == g.cols && rows == g.rows) {
		return
	}
	next := make([][]rune, rows)
	nextWrap := make([]bool, rows)
	for r := range rows {
		next[r] = makeBlankRow(cols)
		if r < g.rows {
			n := min(cols, g.cols)
			copy(next[r][:n], g.cells[r][:n])
			nextWrap[r] = g.wrapped[r]
		}
	}
	g.cols = cols
	g.rows = rows
	g.cells = next
	g.wrapped = nextWrap
	if g.row >= rows {
		g.row = rows - 1
	}
	if g.col >= cols {
		g.col = cols - 1
	}
	if g.maxRowUsed >= rows {
		g.maxRowUsed = rows - 1
	}
	g.pendingWrap = false
}

func (g *vtGrid) lineText(r int) string {
	if g.wrapped[r] {
		return string(g.cells[r])
	}
	return strings.TrimRight(string(g.cells[r]), " ")
}

// ScreenBuffer maintains a headless VT cell grid and scrollback history of PTY
// output so `gotta capture` captures both normal scrolling logs and full-screen
// cursor-addressed TUIs cleanly without smearing.
type ScreenBuffer struct {
	mu         sync.Mutex
	scrollback []screenLine
	main       *vtGrid
	alt        *vtGrid
	inAlt      bool
	state      ansiState
	escBuf     []byte
	csiBuf     []byte
}

type ansiState int

const (
	ansiGround ansiState = iota
	ansiEsc
	ansiCharset
	ansiCSI
	ansiOSC
	ansiOSCEsc
	ansiString // DCS/PM/APC/SOS until ST or BEL
	ansiStringEsc
)

// NewScreenBuffer constructs a ScreenBuffer with default 120x32 viewport and
// 4,000-line scrollback cap.
func NewScreenBuffer() *ScreenBuffer {
	return NewScreenBufferSize(defaultScrCols, defaultScrRows)
}

// NewScreenBufferSize constructs a ScreenBuffer with the given initial viewport.
func NewScreenBufferSize(cols, rows int) *ScreenBuffer {
	return &ScreenBuffer{
		main: newVTGrid(cols, rows),
		alt:  newVTGrid(cols, rows),
	}
}

func (s *ScreenBuffer) activeGrid() *vtGrid {
	if s.inAlt {
		return s.alt
	}
	return s.main
}

// Resize updates the viewport dimensions of the ScreenBuffer.
func (s *ScreenBuffer) Resize(cols, rows int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.main.resize(cols, rows)
	s.alt.resize(cols, rows)
}

// Write feeds raw PTY bytes into the VT screen buffer.
func (s *ScreenBuffer) Write(p []byte) {
	if len(p) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.escBuf = append(s.escBuf, p...)
	for len(s.escBuf) > 0 {
		b := s.escBuf[0]
		switch s.state {
		case ansiGround:
			if b == 0x1b {
				s.state = ansiEsc
				s.escBuf = s.escBuf[1:]
				continue
			}
			if b < 0x80 {
				s.escBuf = s.escBuf[1:]
				s.putControlOrASCII(b)
				continue
			}
			if !utf8.FullRune(s.escBuf) {
				if len(s.escBuf) < utf8.UTFMax {
					return // wait for trailing UTF-8 bytes
				}
			}
			r, sz := utf8.DecodeRune(s.escBuf)
			s.escBuf = s.escBuf[sz:]
			if r != utf8.RuneError || sz == 1 {
				s.putRune(r)
			}
		case ansiEsc:
			s.escBuf = s.escBuf[1:]
			switch b {
			case '[':
				s.state = ansiCSI
				s.csiBuf = s.csiBuf[:0]
			case ']':
				s.state = ansiOSC
			case 'P', 'X', '^', '_':
				s.state = ansiString
			case '(', ')', '*', '+', '-', '.', '/':
				s.state = ansiCharset
			case '7': // DECSC save cursor
				g := s.activeGrid()
				g.savedRow, g.savedCol = g.row, g.col
				s.state = ansiGround
			case '8': // DECRC restore cursor
				g := s.activeGrid()
				g.row = clampInt(g.savedRow, 0, g.rows-1)
				g.col = clampInt(g.savedCol, 0, g.cols-1)
				g.pendingWrap = false
				s.state = ansiGround
			case 'D': // IND index
				s.lineFeed()
				s.state = ansiGround
			case 'E': // NEL next line
				s.activeGrid().col = 0
				s.activeGrid().pendingWrap = false
				s.lineFeed()
				s.state = ansiGround
			case 'M': // RI reverse index
				g := s.activeGrid()
				g.pendingWrap = false
				if g.row > 0 {
					g.row--
				} else {
					s.scrollDown(1)
				}
				s.state = ansiGround
			case 'c': // RIS full reset
				s.inAlt = false
				s.main.clearAll()
				s.main.row, s.main.col = 0, 0
				s.alt.clearAll()
				s.alt.row, s.alt.col = 0, 0
				s.scrollback = nil
				s.state = ansiGround
			default:
				s.state = ansiGround
			}
		case ansiCharset:
			s.escBuf = s.escBuf[1:]
			s.state = ansiGround
		case ansiCSI:
			s.escBuf = s.escBuf[1:]
			if b >= 0x40 && b <= 0x7E {
				s.execCSI(string(s.csiBuf), b)
				s.csiBuf = s.csiBuf[:0]
				s.state = ansiGround
			} else if b == 0x1b {
				s.csiBuf = s.csiBuf[:0]
				s.state = ansiEsc
			} else if len(s.csiBuf) < 128 {
				s.csiBuf = append(s.csiBuf, b)
			}
		case ansiOSC:
			s.escBuf = s.escBuf[1:]
			if b == 0x07 {
				s.state = ansiGround
			} else if b == 0x1b {
				s.state = ansiOSCEsc
			}
		case ansiOSCEsc:
			s.escBuf = s.escBuf[1:]
			if b == '\\' {
				s.state = ansiGround
			} else {
				s.state = ansiOSC
			}
		case ansiString:
			s.escBuf = s.escBuf[1:]
			if b == 0x07 {
				s.state = ansiGround
			} else if b == 0x1b {
				s.state = ansiStringEsc
			}
		case ansiStringEsc:
			s.escBuf = s.escBuf[1:]
			if b == '\\' {
				s.state = ansiGround
			} else {
				s.state = ansiString
			}
		}
	}
}

func (s *ScreenBuffer) putControlOrASCII(b byte) {
	g := s.activeGrid()
	switch b {
	case '\n', '\v', '\f':
		s.lineFeed()
	case '\r':
		g.col = 0
		g.pendingWrap = false
	case '\b':
		g.pendingWrap = false
		if g.col > 0 {
			g.col--
		}
	case '\t':
		g.pendingWrap = false
		spaces := 8 - (g.col % 8)
		for range spaces {
			if g.col < g.cols-1 {
				g.col++
			} else {
				break
			}
		}
	default:
		if b >= 0x20 && b != 0x7f {
			s.putRune(rune(b))
		}
	}
}

func (s *ScreenBuffer) putRune(r rune) {
	g := s.activeGrid()
	if g.pendingWrap {
		g.wrapped[g.row] = true
		g.pendingWrap = false
		g.col = 0
		s.lineFeed()
	}
	g.cells[g.row][g.col] = r
	if g.row > g.maxRowUsed {
		g.maxRowUsed = g.row
	}
	if g.col+1 >= g.cols {
		g.pendingWrap = true
	} else {
		g.col++
	}
}

func (s *ScreenBuffer) lineFeed() {
	g := s.activeGrid()
	g.pendingWrap = false
	if g.row+1 < g.rows {
		g.row++
		if g.row > g.maxRowUsed {
			g.maxRowUsed = g.row
		}
		return
	}
	s.scrollUp(1)
}

func (s *ScreenBuffer) scrollUp(n int) {
	g := s.activeGrid()
	if n <= 0 {
		return
	}
	if n > g.rows {
		n = g.rows
	}
	if !s.inAlt {
		for r := range n {
			s.pushScrollback(screenLine{
				text:    g.lineText(r),
				wrapped: g.wrapped[r],
			})
		}
	}
	copy(g.cells, g.cells[n:])
	copy(g.wrapped, g.wrapped[n:])
	for r := g.rows - n; r < g.rows; r++ {
		g.cells[r] = makeBlankRow(g.cols)
		g.wrapped[r] = false
	}
	g.maxRowUsed = g.rows - 1
}

func (s *ScreenBuffer) scrollDown(n int) {
	g := s.activeGrid()
	if n <= 0 {
		return
	}
	if n > g.rows {
		n = g.rows
	}
	for r := g.rows - 1; r >= n; r-- {
		g.cells[r] = g.cells[r-n]
		g.wrapped[r] = g.wrapped[r-n]
	}
	for r := range n {
		g.cells[r] = makeBlankRow(g.cols)
		g.wrapped[r] = false
	}
}

func (s *ScreenBuffer) pushScrollback(line screenLine) {
	s.scrollback = append(s.scrollback, line)
	if len(s.scrollback) > maxScreenLines {
		drop := len(s.scrollback) - maxScreenLines
		s.scrollback = append(s.scrollback[:0], s.scrollback[drop:]...)
	}
}

func (s *ScreenBuffer) execCSI(paramStr string, final byte) {
	g := s.activeGrid()
	if strings.HasPrefix(paramStr, "?") {
		s.execDECPrivateMode(paramStr[1:], final)
		return
	}
	// Ignore other private/intermediate CSI prefixes (e.g. `>`, `<`, `!`).
	if len(paramStr) > 0 && (paramStr[0] < '0' || paramStr[0] > '9') && paramStr[0] != ';' {
		return
	}
	params := parseCSIParams(paramStr)
	p := func(idx, def int) int {
		if idx < len(params) && params[idx] > 0 {
			return params[idx]
		}
		return def
	}
	pZero := func(idx int) int {
		if idx < len(params) && params[idx] >= 0 {
			return params[idx]
		}
		return 0
	}

	switch final {
	case 'H', 'f': // CUP / HVP cursor position (1-based)
		row := p(0, 1) - 1
		col := p(1, 1) - 1
		g.row = clampInt(row, 0, g.rows-1)
		g.col = clampInt(col, 0, g.cols-1)
		g.pendingWrap = false
		if g.row > g.maxRowUsed {
			g.maxRowUsed = g.row
		}
	case 'A': // CUU cursor up
		g.row = clampInt(g.row-p(0, 1), 0, g.rows-1)
		g.pendingWrap = false
	case 'B': // CUD cursor down
		g.row = clampInt(g.row+p(0, 1), 0, g.rows-1)
		g.pendingWrap = false
		if g.row > g.maxRowUsed {
			g.maxRowUsed = g.row
		}
	case 'C': // CUF cursor forward
		g.col = clampInt(g.col+p(0, 1), 0, g.cols-1)
		g.pendingWrap = false
	case 'D': // CUB cursor back
		g.col = clampInt(g.col-p(0, 1), 0, g.cols-1)
		g.pendingWrap = false
	case 'E': // CNL cursor next line
		g.row = clampInt(g.row+p(0, 1), 0, g.rows-1)
		g.col = 0
		g.pendingWrap = false
		if g.row > g.maxRowUsed {
			g.maxRowUsed = g.row
		}
	case 'F': // CPL cursor previous line
		g.row = clampInt(g.row-p(0, 1), 0, g.rows-1)
		g.col = 0
		g.pendingWrap = false
	case 'G', '`': // CHA cursor horizontal absolute
		g.col = clampInt(p(0, 1)-1, 0, g.cols-1)
		g.pendingWrap = false
	case 'd': // VPA vertical position absolute
		g.row = clampInt(p(0, 1)-1, 0, g.rows-1)
		g.pendingWrap = false
		if g.row > g.maxRowUsed {
			g.maxRowUsed = g.row
		}
	case 'J': // ED erase display
		g.pendingWrap = false
		switch pZero(0) {
		case 0: // cursor to end of screen
			for c := g.col; c < g.cols; c++ {
				g.cells[g.row][c] = ' '
			}
			g.wrapped[g.row] = false
			for r := g.row + 1; r < g.rows; r++ {
				g.cells[r] = makeBlankRow(g.cols)
				g.wrapped[r] = false
			}
		case 1: // start of screen to cursor
			for r := 0; r < g.row; r++ {
				g.cells[r] = makeBlankRow(g.cols)
				g.wrapped[r] = false
			}
			for c := 0; c <= g.col && c < g.cols; c++ {
				g.cells[g.row][c] = ' '
			}
		case 2: // entire screen
			g.clearAll()
		case 3: // entire screen + scrollback
			g.clearAll()
			if !s.inAlt {
				s.scrollback = nil
			}
		}
	case 'K': // EL erase line
		g.pendingWrap = false
		switch pZero(0) {
		case 0: // cursor to end of line
			for c := g.col; c < g.cols; c++ {
				g.cells[g.row][c] = ' '
			}
			g.wrapped[g.row] = false
		case 1: // start of line to cursor
			for c := 0; c <= g.col && c < g.cols; c++ {
				g.cells[g.row][c] = ' '
			}
		case 2: // entire line
			g.cells[g.row] = makeBlankRow(g.cols)
			g.wrapped[g.row] = false
		}
	case 'X': // ECH erase characters
		n := p(0, 1)
		for c := g.col; c < g.cols && c < g.col+n; c++ {
			g.cells[g.row][c] = ' '
		}
	case 'P': // DCH delete characters
		n := min(p(0, 1), g.cols-g.col)
		copy(g.cells[g.row][g.col:], g.cells[g.row][g.col+n:])
		for c := g.cols - n; c < g.cols; c++ {
			g.cells[g.row][c] = ' '
		}
	case '@': // ICH insert blank characters
		n := min(p(0, 1), g.cols-g.col)
		copy(g.cells[g.row][g.col+n:], g.cells[g.row][g.col:])
		for c := g.col; c < g.col+n; c++ {
			g.cells[g.row][c] = ' '
		}
	case 'L': // IL insert lines
		n := min(p(0, 1), g.rows-g.row)
		for r := g.rows - 1; r >= g.row+n; r-- {
			g.cells[r] = g.cells[r-n]
			g.wrapped[r] = g.wrapped[r-n]
		}
		for r := g.row; r < g.row+n; r++ {
			g.cells[r] = makeBlankRow(g.cols)
			g.wrapped[r] = false
		}
	case 'M': // DL delete lines
		n := min(p(0, 1), g.rows-g.row)
		for r := g.row; r < g.rows-n; r++ {
			g.cells[r] = g.cells[r+n]
			g.wrapped[r] = g.wrapped[r+n]
		}
		for r := g.rows - n; r < g.rows; r++ {
			g.cells[r] = makeBlankRow(g.cols)
			g.wrapped[r] = false
		}
	case 'S': // SU scroll up
		s.scrollUp(p(0, 1))
	case 'T': // SD scroll down
		s.scrollDown(p(0, 1))
	case 's': // SCOSC save cursor
		g.savedRow, g.savedCol = g.row, g.col
	case 'u': // SCORC restore cursor
		g.row = clampInt(g.savedRow, 0, g.rows-1)
		g.col = clampInt(g.savedCol, 0, g.cols-1)
		g.pendingWrap = false
	}
}

func (s *ScreenBuffer) execDECPrivateMode(paramStr string, final byte) {
	if final != 'h' && final != 'l' {
		return
	}
	enable := final == 'h'
	for _, tok := range strings.Split(paramStr, ";") {
		switch tok {
		case "1049", "1047", "47":
			if enable && !s.inAlt {
				s.inAlt = true
				s.alt.clearAll()
				s.alt.row, s.alt.col = 0, 0
			} else if !enable && s.inAlt {
				s.inAlt = false
			}
		}
	}
}

func parseCSIParams(s string) []int {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ";")
	out := make([]int, len(parts))
	for i, part := range parts {
		if part == "" {
			out[i] = -1
			continue
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			out[i] = -1
		} else {
			out[i] = n
		}
	}
	return out
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Capture returns the buffered plain-text lines. If lines > 0, at most the
// last lines non-trailing lines are returned. If trim is true, trailing blank
// lines and trailing whitespace are stripped.
func (s *ScreenBuffer) Capture(lines int, trim bool) string {
	return s.CaptureWithOptions(lines, trim, false)
}

// CaptureWithOptions returns buffered plain-text lines, optionally unwrapping
// soft-wrapped rows back into logical lines. Alt-screen TUIs return only the
// active viewport (no primary scrollback).
func (s *ScreenBuffer) CaptureWithOptions(lines int, trim, unwrap bool) string {
	s.mu.Lock()
	var raw []screenLine
	if s.inAlt {
		lastRow := -1
		for r := s.alt.rows - 1; r >= 0; r-- {
			if s.alt.lineText(r) != "" {
				lastRow = r
				break
			}
		}
		if lastRow < 0 && s.alt.maxRowUsed >= 0 {
			lastRow = s.alt.maxRowUsed
		}
		raw = make([]screenLine, 0, lastRow+1)
		for r := 0; r <= lastRow; r++ {
			raw = append(raw, screenLine{text: s.alt.lineText(r), wrapped: s.alt.wrapped[r]})
		}
	} else {
		raw = make([]screenLine, len(s.scrollback), len(s.scrollback)+s.main.rows)
		copy(raw, s.scrollback)
		lastRow := s.main.row
		for r := s.main.rows - 1; r > lastRow; r-- {
			if s.main.lineText(r) != "" {
				lastRow = r
				break
			}
		}
		for r := 0; r <= lastRow; r++ {
			raw = append(raw, screenLine{text: s.main.lineText(r), wrapped: s.main.wrapped[r]})
		}
	}
	s.mu.Unlock()

	var out []string
	if unwrap {
		for i := 0; i < len(raw); i++ {
			if raw[i].wrapped && i+1 < len(raw) {
				var sb strings.Builder
				sb.WriteString(raw[i].text)
				for raw[i].wrapped && i+1 < len(raw) {
					i++
					sb.WriteString(raw[i].text)
				}
				out = append(out, sb.String())
			} else {
				out = append(out, raw[i].text)
			}
		}
	} else {
		out = make([]string, len(raw))
		for i, l := range raw {
			out[i] = l.text
		}
	}

	if trim {
		for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			out = out[:len(out)-1]
		}
	}
	if lines > 0 && len(out) > lines {
		out = out[len(out)-lines:]
	}
	return strings.Join(out, "\n")
}
