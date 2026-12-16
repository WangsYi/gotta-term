package daemon

import (
	"strings"
	"sync"
	"unicode/utf8"
)

const maxScreenLines = 4000

// ScreenBuffer maintains an ANSI-stripped line history of PTY output so headless
// `gotta capture` calls work accurately without a live terminal emulator UI.
type ScreenBuffer struct {
	mu      sync.Mutex
	lines   []string
	cur     []rune
	col     int
	state   ansiState
	escBuf  []byte
}

type ansiState int

const (
	ansiGround ansiState = iota
	ansiEsc
	ansiCSI
	ansiOSC
	ansiOSCEsc
	ansiString // DCS/PM/APC/SOS until ST or BEL
	ansiStringEsc
)

// NewScreenBuffer constructs a ScreenBuffer capped at 4,000 lines.
func NewScreenBuffer() *ScreenBuffer {
	return &ScreenBuffer{}
}

// Write feeds raw PTY bytes into the line tracker.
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
			case ']':
				s.state = ansiOSC
			case 'P', 'X', '^', '_':
				s.state = ansiString
			case '(', ')', '*', '+', '-', '.', '/':
				// 3-byte charset designator: consume next byte if available later;
				// keep simple ground transition for harmless stray suffixes.
				s.state = ansiGround
			default:
				s.state = ansiGround
			}
		case ansiCSI:
			s.escBuf = s.escBuf[1:]
			if b >= 0x40 && b <= 0x7E {
				s.state = ansiGround
			} else if b == 0x1b {
				s.state = ansiEsc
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
	switch b {
	case '\n':
		s.commitLine()
	case '\r':
		s.col = 0
	case '\b':
		if s.col > 0 {
			s.col--
		}
	case '\t':
		spaces := 8 - (s.col % 8)
		for range spaces {
			s.putRune(' ')
		}
	default:
		if b >= 0x20 && b != 0x7f {
			s.putRune(rune(b))
		}
	}
}

func (s *ScreenBuffer) putRune(r rune) {
	for len(s.cur) < s.col {
		s.cur = append(s.cur, ' ')
	}
	if s.col == len(s.cur) {
		s.cur = append(s.cur, r)
	} else {
		s.cur[s.col] = r
	}
	s.col++
}

func (s *ScreenBuffer) commitLine() {
	line := strings.TrimRight(string(s.cur), " ")
	s.lines = append(s.lines, line)
	if len(s.lines) > maxScreenLines {
		drop := len(s.lines) - maxScreenLines
		s.lines = append(s.lines[:0], s.lines[drop:]...)
	}
	s.cur = s.cur[:0]
	s.col = 0
}

// Capture returns the buffered plain-text lines. If lines > 0, at most the
// last lines non-trailing lines are returned. If trim is true, trailing blank
// lines and trailing whitespace are stripped.
func (s *ScreenBuffer) Capture(lines int, trim bool) string {
	s.mu.Lock()
	out := make([]string, len(s.lines), len(s.lines)+1)
	copy(out, s.lines)
	if len(s.cur) > 0 {
		out = append(out, strings.TrimRight(string(s.cur), " "))
	}
	s.mu.Unlock()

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
