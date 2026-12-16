package session

import (
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
)

// ProgramStatus is a program's own word for what it is doing, from the
// Program Status Protocol (OSC 7501, proposed 2026-10-06 and spoken by
// Codex, Claude Code, pi and others).
type ProgramStatus struct {
	// State is idle, working, done, blocked or error. "" is a program
	// that never said, which is not the same as idle.
	State string
	// App is the name the program gives itself ("codex"), which is how a
	// pane running inside node.exe still gets one.
	App string
	// Kind says what a blocked program is waiting on: permission,
	// question or auth. It comes with blocked and means nothing else.
	Kind string
	// Title and Msg are one line each, in the program's words: what it
	// is on, and what it needs.
	Title string
	Msg   string
	// Progress is 0..100, or -1 when the program did not say.
	Progress int
	// At is when the record was last written, for a host that wants to
	// say how stale a state is.
	At time.Time
}

// Said reports whether the program ever reported itself.
func (s ProgramStatus) Said() bool { return s.State != "" }

// PromptSnapshot holds the screen tail and OSC 133 prompt-marker state read
// atomically together for a pane.
type PromptSnapshot struct {
	Text      string
	HasMarks  bool
	InCommand bool
	AfterLast string
}

var (
	statusStates = []string{"idle", "working", "done", "blocked", "error"}
	statusKinds  = []string{"permission", "question", "auth"}
)

var statusReply = "\x1b]7501;?:states=" + strings.Join(statusStates, ",") +
	":kinds=" + strings.Join(statusKinds, ",") + "\x1b\\"

const maxStatusSeq = 8 << 10

const (
	leaveAltSeq    = "\x1b[?1049l\x1b[?1047l\x1b[?47l"
	resetLeakedSeq = "\x1b[?9l\x1b[?1000l\x1b[?1002l\x1b[?1003l" +
		"\x1b[?1005l\x1b[?1006l\x1b[?1015l\x1b[?1016l" +
		"\x1b[?1004l\x1b[?2026l\x1b[?2031l\x1b[?1l\x1b[?66l\x1b>" +
		"\x1b[?25h\x1b[<99u\x1b[=0;1u\x1b[>4;0m\x1b]22;\x1b\\"
)

type statusTrack struct {
	rec      ProgramStatus
	note     string
	noteAt   time.Time
	progress string
	prompt   promptMarks
}

type promptMarks struct {
	seen         bool
	inCommand    bool
	promptAnchor []string
	cmdAnchor    []string
}

// ProgramStatus returns what the running program said about itself, or the
// zero value — State "", Progress -1 — for one that never reported.
func (s *Session) ProgramStatus() ProgramStatus {
	if s == nil {
		return ProgramStatus{Progress: -1}
	}
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if s.status == nil {
		return ProgramStatus{Progress: -1}
	}
	return s.status.rec
}

// CommandState returns whether OSC 133 prompt markers have been seen on the
// session and whether a foreground command is currently executing.
func (s *Session) CommandState() (hasMarks, inCommand bool) {
	if s == nil {
		return false, false
	}
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if s.status == nil {
		return false, false
	}
	return s.status.prompt.seen, s.status.prompt.inCommand
}

// OscProgress returns the raw ConEmu/Windows Terminal OSC 9;4 payload ("4;...")
// last emitted by the running program, or "" when none was seen or the program
// exited.
func (s *Session) OscProgress() string {
	if s == nil {
		return ""
	}
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if s.status == nil {
		return ""
	}
	return s.status.progress
}

// PromptSnapshot returns the trailing tailLines of the bare/init terminal's text
// along with OSC 133 prompt-marker cuts.
func (s *Session) PromptSnapshot(tailLines int) PromptSnapshot {
	if s == nil {
		return PromptSnapshot{}
	}
	var full string
	if it := s.InitTerm(); it != nil {
		full = it.Text()
	}
	text := tailTextLines(full, tailLines)
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if s.status == nil || !s.status.prompt.seen {
		return PromptSnapshot{Text: text}
	}
	pm := &s.status.prompt
	var after string
	if pm.inCommand {
		after = tailTextLines(sliceAfterAnchor(full, pm.cmdAnchor), tailLines)
	} else {
		after = tailTextLines(sliceAfterAnchor(full, pm.promptAnchor), tailLines)
	}
	return PromptSnapshot{
		Text:      text,
		HasMarks:  true,
		InCommand: pm.inCommand,
		AfterLast: after,
	}
}

// Feed pushes raw bytes through the session stream parser and into the session's
// terminals. Intended for deterministic tests and simulation.
func (s *Session) Feed(chunk []byte) {
	if s == nil || len(chunk) == 0 {
		return
	}
	s.feed(chunk)
}

// ResetInput clears stuck alternate-screen and leaked input modes (mouse
// tracking, focus reporting, Kitty keyboard protocol, modifyOtherKeys,
// synchronized output, application cursor/keypad, hidden cursor, pointer shape)
// across the session's active terminals.
func (s *Session) ResetInput() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.alt = false
	if s.shifter != nil {
		s.shifter.alt = false
	}
	var terms []*terminal.Terminal
	if s.init != nil && s.init.Term != nil {
		terms = append(terms, s.init.Term)
	}
	if s.running != nil && s.running.Term != nil {
		terms = append(terms, s.running.Term)
	}
	s.mu.Unlock()
	seq := []byte(leaveAltSeq + resetLeakedSeq)
	for _, t := range terms {
		t.Feed(seq)
	}
}

func (s *Session) markPrompt(kind string) {
	if s == nil {
		return
	}
	var full string
	if it := s.InitTerm(); it != nil {
		full = it.Text()
	}
	alt := s.Alt()
	anchor := trailingAnchorLines(full, 3)

	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if s.status == nil {
		s.status = &statusTrack{rec: ProgramStatus{Progress: -1}}
	}
	pm := &s.status.prompt
	pm.seen = true
	clearRec := func() {
		if !alt {
			s.status.rec = ProgramStatus{Progress: -1}
			s.status.note, s.status.noteAt = "", time.Time{}
		}
	}
	switch {
	case kind == "A":
		pm.inCommand = false
		pm.promptAnchor = anchor
		s.status.progress = ""
		clearRec()
	case kind == "C":
		pm.inCommand = true
		pm.cmdAnchor = anchor
		s.status.progress = ""
	case kind == "D" || strings.HasPrefix(kind, "D;"):
		pm.inCommand = false
		s.status.progress = ""
		clearRec()
		if len(pm.promptAnchor) == 0 {
			pm.promptAnchor = anchor
		}
	}
}

func (s *Session) scanOSC(seq []byte) {
	payload, ok := oscPayload(seq)
	if !ok {
		return
	}
	if app, probe := strings.CutPrefix(payload, "7501;"); probe {
		if app == "?" {
			s.replyStatusProbe()
			return
		}
		s.statusMu.Lock()
		if s.status == nil {
			s.status = &statusTrack{rec: ProgramStatus{Progress: -1}}
		}
		s.status.report(app)
		s.statusMu.Unlock()
		return
	}
	if prog, ok := strings.CutPrefix(payload, "9;4;"); ok {
		s.statusMu.Lock()
		if s.status == nil {
			s.status = &statusTrack{rec: ProgramStatus{Progress: -1}}
		}
		s.status.progress = "4;" + strings.TrimRight(prog, "\x00")
		s.statusMu.Unlock()
		return
	}
	if text, ok := strings.CutPrefix(payload, "9;"); ok {
		s.statusMu.Lock()
		if s.status == nil {
			s.status = &statusTrack{rec: ProgramStatus{Progress: -1}}
		}
		s.status.note, s.status.noteAt = strings.TrimRight(text, "\x00"), time.Now()
		s.statusMu.Unlock()
	}
}

func (s *Session) replyStatusProbe() {
	if s.bare {
		if it := s.InitTerm(); it != nil {
			it.Send([]byte(statusReply))
			return
		}
	} else if r := s.Running(); r != nil && r.Term != nil {
		r.Term.Send([]byte(statusReply))
		return
	}
	if s.pty != nil {
		go s.SendInput([]byte(statusReply))
	}
}

func (s *Session) clearStatus() {
	if s == nil {
		return
	}
	s.statusMu.Lock()
	s.status = nil
	s.statusMu.Unlock()
}

func oscPayload(seq []byte) (string, bool) {
	if len(seq) < 3 || seq[0] != 0x1b || seq[1] != ']' {
		return "", false
	}
	body := seq[2:]
	if n := len(body); n > 0 && body[n-1] == '\a' {
		return string(body[:n-1]), true
	} else if n > 1 && body[n-2] == 0x1b && body[n-1] == '\\' {
		return string(body[:n-2]), true
	}
	return "", false
}

func (st *statusTrack) report(body string) {
	rec, ok := parseRecord(body, time.Now())
	if !ok {
		return
	}
	if rec.State == "clear" {
		st.rec = ProgramStatus{Progress: -1}
		return
	}
	if st.rec.State == rec.State {
		if rec.Msg == "" {
			rec.Msg = st.rec.Msg
		}
		if rec.Title == "" {
			rec.Title = st.rec.Title
		}
		if rec.App == "" {
			rec.App = st.rec.App
		}
		if rec.Kind == "" {
			rec.Kind = st.rec.Kind
		}
		if rec.Progress < 0 {
			rec.Progress = st.rec.Progress
		}
	}
	if rec.App == "codex" && rec.State == "idle" && st.rec.State == "working" {
		if text, fresh := st.takeNote(250 * time.Millisecond); fresh {
			if strings.HasPrefix(text, "Plan mode prompt:") {
				rec.State, rec.Kind = "blocked", "question"
			} else {
				rec.State = "done"
			}
			if rec.Msg == "" {
				rec.Msg = text
			}
		}
	}
	st.rec = rec
}

func (st *statusTrack) takeNote(within time.Duration) (string, bool) {
	if st.note == "" || time.Since(st.noteAt) > within {
		return "", false
	}
	note := st.note
	st.note, st.noteAt = "", time.Time{}
	return note, true
}

func parseRecord(body string, at time.Time) (ProgramStatus, bool) {
	rec := ProgramStatus{Progress: -1, At: at}
	other := false
	for _, f := range strings.Split(body, ":") {
		k, v, ok := strings.Cut(f, "=")
		if !ok {
			continue
		}
		switch k {
		case "state":
			rec.State = v
		case "app":
			rec.App = v
		case "kind":
			rec.Kind = v
		case "title":
			rec.Title = v
		case "msg":
			rec.Msg = decodeMsg(v)
		case "progress":
			if n, err := strconv.Atoi(v); err == nil {
				rec.Progress = min(max(n, 0), 100)
			}
		case "id":
			other = strings.Contains(v, "/")
		}
	}
	if rec.State == "" || other {
		return ProgramStatus{}, false
	}
	return rec, true
}

func decodeMsg(s string) string {
	if s == "" {
		return ""
	}
	if p := len(s) % 4; p != 0 {
		s += strings.Repeat("=", 4-p)
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(b), "\x00")
}

func trailingAnchorLines(text string, n int) []string {
	text = strings.TrimRight(text, "\r\n")
	if text == "" || n <= 0 {
		return nil
	}
	lines := strings.Split(text, "\n")
	var keep []string
	for i := len(lines) - 1; i >= 0 && len(keep) < n; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		keep = append(keep, strings.TrimRight(lines[i], "\r"))
	}
	for i, j := 0, len(keep)-1; i < j; i, j = i+1, j-1 {
		keep[i], keep[j] = keep[j], keep[i]
	}
	return keep
}

func sliceAfterAnchor(full string, anchor []string) string {
	if len(anchor) == 0 {
		return full
	}
	lines := strings.Split(full, "\n")
	type pos struct {
		idx int
		val string
	}
	var nonEmpty []pos
	for i, l := range lines {
		clean := strings.TrimRight(l, "\r")
		if strings.TrimSpace(clean) == "" {
			continue
		}
		nonEmpty = append(nonEmpty, pos{idx: i, val: clean})
	}
	for end := len(nonEmpty); end >= len(anchor); end-- {
		matched := true
		for j := 0; j < len(anchor); j++ {
			if nonEmpty[end-len(anchor)+j].val != anchor[j] {
				matched = false
				break
			}
		}
		if matched {
			cut := nonEmpty[end-1].idx + 1
			if cut >= len(lines) {
				return ""
			}
			return strings.Join(lines[cut:], "\n")
		}
	}
	last := anchor[len(anchor)-1]
	for end := len(nonEmpty); end >= 1; end-- {
		if nonEmpty[end-1].val == last {
			cut := nonEmpty[end-1].idx + 1
			if cut >= len(lines) {
				return ""
			}
			return strings.Join(lines[cut:], "\n")
		}
	}
	return full
}

func tailTextLines(s string, maxLines int) string {
	s = strings.TrimRight(s, "\r\n")
	if maxLines <= 0 || s == "" {
		return s
	}
	n := 0
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '\n' {
			n++
			if n >= maxLines {
				return s[i+1:]
			}
		}
	}
	return s
}
