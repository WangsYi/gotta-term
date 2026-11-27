package session

import (
	"fmt"
	"strconv"
	"strings"
)

// cupShifter rewrites absolute row references in a block's output stream
// so row 1 of the block's grid is wherever ConPTY's cursor stood at the C
// mark, hiding the console's absolute addressing. It also tracks the
// deepest row written, the block's content height: the emulator's Text()
// cannot give it, since it counts scrollback too.
type cupShifter struct {
	pend   []byte
	cols   int
	base   int // console row at the first absolute row ref, -1 unknown
	alt    bool
	col    int
	row    int
	maxRow int
}

func newCupShifter(cols int) *cupShifter {
	return &cupShifter{base: -1, col: 1, row: 1, maxRow: 1, cols: max(cols, 1)}
}

func (s *cupShifter) Reset() {
	s.pend, s.base = nil, -1
	s.col, s.row, s.maxRow = 1, 1, 1
}

// MaxRow is the deepest row the stream has written, in shifted rows.
func (s *cupShifter) MaxRow() int { return s.maxRow }

func (s *cupShifter) at(row, col int) {
	if row > 0 {
		s.row = row
	}
	if col > 0 {
		s.col = col
	}
	if s.row > s.maxRow {
		s.maxRow = s.row
	}
}

// Feed rewrites CSI sequences: CUP (H), HVP (f) and VPA (d) get their row
// argument reduced by base. Other bytes move the tracked cursor: \n and
// wraps (at cols) advance it.
func (s *cupShifter) Feed(data []byte) []byte {
	data = append(s.pend, data...)
	s.pend = nil
	out := make([]byte, 0, len(data))
	i := 0
	for i < len(data) {
		b := data[i]
		if b != 0x1b || i+1 >= len(data) || data[i+1] != '[' {
			if b == 0x1b && i+1 >= len(data) {
				s.pend = append(s.pend, b)
			} else {
				out = append(out, b)
				s.trackByte(b)
			}
			i++
			continue
		}
		end := -1
		for k := i + 2; k < len(data); k++ {
			if data[k] >= 0x40 && data[k] <= 0x7e {
				end = k
				break
			}
		}
		if end < 0 {
			s.pend = append(s.pend, data[i:]...)
			break
		}
		seq := data[i : end+1]
		i = end + 1
		final := seq[len(seq)-1]
		params := string(seq[2 : len(seq)-1])
		args := parseParams(params)
		arg := func(i, def int) int {
			if i < len(args) && args[i] > 0 {
				return args[i]
			}
			return def
		}
		switch final {
		case 'H', 'f':
			row, col := arg(0, 1), arg(1, 1)
			if len(args) > 0 && !s.alt {
				if s.base < 0 {
					s.base = max(row-1, 0)
				}
				row = max(row-s.base, 1)
				seq = []byte(fmt.Sprintf("\x1b[%d;%d%c", row, col, final))
			}
			s.at(row, col)
		case 'd':
			row := arg(0, 1)
			if len(args) > 0 && !s.alt {
				if s.base < 0 {
					s.base = max(row-1, 0)
				}
				row = max(row-s.base, 1)
				seq = []byte(fmt.Sprintf("\x1b[%dd", row))
			}
			s.at(row, 0)
		case 'A':
			s.at(s.row-arg(0, 1), 0)
		case 'B', 'e':
			s.at(s.row+arg(0, 1), 0)
		case 'E':
			s.at(s.row+arg(0, 1), 1)
		case 'F':
			s.at(s.row-arg(0, 1), 1)
		case 'C':
			s.at(0, s.col+arg(0, 1))
		case 'D':
			s.at(0, s.col-arg(0, 1))
		case 'G', '`':
			s.at(0, arg(0, 1))
		}
		out = append(out, seq...)
	}
	return out
}

// trackByte advances the tracked cursor for one non-sequence byte.
func (s *cupShifter) trackByte(b byte) {
	switch {
	case b == '\n':
		s.row++
		if s.row > s.maxRow {
			s.maxRow = s.row
		}
	case b == '\r' || b == 0:
		s.col = 1
	case b == '\b':
		s.col = max(s.col-1, 1)
	case b < 0x20 || b == 0x7f || (b&0xc0) == 0x80:
		// controls and UTF-8 continuations take no column
	default:
		s.col++
		if s.col > s.cols {
			s.col = 1
			s.row++
			if s.row > s.maxRow {
				s.maxRow = s.row
			}
		}
	}
}

func parseParams(s string) []int {
	if s == "" || s == "?" {
		return nil
	}
	s = strings.TrimPrefix(s, "?")
	var out []int
	for _, p := range strings.Split(s, ";") {
		v, _ := strconv.Atoi(p)
		out = append(out, v)
	}
	return out
}
