package session

import (
	"encoding/base64"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/terminal"
)

// Progress states returned by Session.Progress, matching ConEmu / Windows
// Terminal / Rex OSC 9;4 semantics.
const (
	ProgressHidden        = 0
	ProgressNormal        = 1
	ProgressError         = 2
	ProgressIndeterminate = 3
	ProgressPaused        = 4
)

// Notification urgency levels delivered to Session.OnNotify / SetOnNotify,
// matching Kitty OSC 99 urgency semantics.
const (
	NotifyUrgencyLow      = 0
	NotifyUrgencyNormal   = 1
	NotifyUrgencyCritical = 2
)

// ProgramStatus is a program's own word for what it is doing, from the
// Program Status Protocol (OSC 7501, Rex spec — spoken by Codex, Claude Code,
// pi and others).
type ProgramStatus struct {
	// ID is the optional hierarchical record identifier (e.g. "build/test"),
	// or "" for the root pane record.
	ID string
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

const (
	maxStatusSeq         = 8 << 10 // general OSC framing cap in Session.feed
	maxOSC7501Seq        = 4096    // Rex OSC 7501 hard sequence cap (ESC]..ST)
	maxOSC7501IDBytes    = 128
	maxOSC7501IDDepth    = 8
	maxOSC7501IDSegBytes = 32
	maxOSC7501AppBytes   = 32
	maxOSC7501TitleEnc   = 256
	maxOSC7501TitleDec   = 192
	maxOSC7501MsgEnc     = 2732
	maxOSC7501MsgDec     = 2048
	maxOSC99Pending      = 32
	maxOSC99Bytes        = 16 << 10
)

const (
	leaveAltSeq    = "\x1b[?1049l\x1b[?1047l\x1b[?47l"
	resetLeakedSeq = "\x1b[?9l\x1b[?1000l\x1b[?1002l\x1b[?1003l" +
		"\x1b[?1005l\x1b[?1006l\x1b[?1015l\x1b[?1016l" +
		"\x1b[?1004l\x1b[?2026l\x1b[?2031l\x1b[?1l\x1b[?66l\x1b>" +
		"\x1b[?25h\x1b[<99u\x1b[=0;1u\x1b[>4;0m\x1b]22;\x1b\\"
)

type osc99Buf struct {
	title   string
	body    string
	urgency int
	at      time.Time
}

type statusTrack struct {
	records      map[string]ProgramStatus
	note         string
	noteAt       time.Time
	progress     string
	osc94State   int
	osc94Pct     int
	osc94At      time.Time
	prompt       promptMarks
	osc99Pending map[string]*osc99Buf
}

func newStatusTrack() *statusTrack {
	return &statusTrack{
		records:  map[string]ProgramStatus{},
		osc94Pct: -1,
	}
}

type promptMarks struct {
	seen         bool
	inCommand    bool
	promptAnchor []string
	cmdAnchor    []string
}

// SetOnNotify registers a callback fired when a program emits a terminal
// desktop notification via OSC 9, OSC 777, or OSC 99. Safe from any goroutine.
func (s *Session) SetOnNotify(fn func(title, body string, urgency int)) {
	if s == nil {
		return
	}
	s.statusMu.Lock()
	s.onNotify = fn
	s.statusMu.Unlock()
}

func (s *Session) emitNotify(title, body string, urgency int) {
	if s == nil || (title == "" && body == "") {
		return
	}
	if urgency < NotifyUrgencyLow {
		urgency = NotifyUrgencyLow
	} else if urgency > NotifyUrgencyCritical {
		urgency = NotifyUrgencyCritical
	}
	s.statusMu.Lock()
	fn := s.onNotify
	if fn == nil {
		fn = s.OnNotify
	}
	s.statusMu.Unlock()
	if fn != nil {
		fn(title, body, urgency)
	}
}

// ProgramStatus returns the rolled-up highest-urgency OSC 7501 record across
// root and hierarchical child IDs (blocked > error > working > done > idle),
// or the zero value — State "", Progress -1 — when no program reported.
func (s *Session) ProgramStatus() ProgramStatus {
	if s == nil {
		return ProgramStatus{Progress: -1}
	}
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if s.status == nil {
		return ProgramStatus{Progress: -1}
	}
	return s.status.rolledUp()
}

// ProgramStatuses returns a deterministic snapshot of all active OSC 7501
// records (root "" first, followed by hierarchical child IDs sorted ascending).
func (s *Session) ProgramStatuses() []ProgramStatus {
	if s == nil {
		return nil
	}
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if s.status == nil || len(s.status.records) == 0 {
		return nil
	}
	return s.status.allRecords()
}

// Progress returns the active progress indicator state (0=hidden, 1=normal,
// 2=error, 3=indeterminate, 4=paused) and percentage (-1 when unspecified or
// indeterminate, else 0..100), combining OSC 9;4 and OSC 7501 progress.
func (s *Session) Progress() (state int, pct int) {
	if s == nil {
		return ProgressHidden, -1
	}
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if s.status == nil {
		return ProgressHidden, -1
	}
	st := s.status
	rec := st.rolledUp()
	has7501 := (rec.State == "working" || rec.State == "blocked") && rec.Progress >= 0
	has94 := st.osc94State != ProgressHidden

	if has7501 && has94 {
		if st.osc94At.After(rec.At) {
			return st.osc94State, st.osc94Pct
		}
		if rec.State == "blocked" {
			return ProgressPaused, rec.Progress
		}
		return ProgressNormal, rec.Progress
	}
	if has94 {
		return st.osc94State, st.osc94Pct
	}
	if has7501 {
		if rec.State == "blocked" {
			return ProgressPaused, rec.Progress
		}
		return ProgressNormal, rec.Progress
	}
	return ProgressHidden, -1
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
		s.status = newStatusTrack()
	}
	pm := &s.status.prompt
	pm.seen = true
	clearRec := func() {
		if !alt {
			clear(s.status.records)
			s.status.note, s.status.noteAt = "", time.Time{}
		}
	}
	clearProg := func() {
		s.status.progress = ""
		s.status.osc94State = ProgressHidden
		s.status.osc94Pct = -1
		s.status.osc94At = time.Time{}
	}
	switch {
	case kind == "A":
		pm.inCommand = false
		pm.promptAnchor = anchor
		clearProg()
		clearRec()
	case kind == "C":
		pm.inCommand = true
		pm.cmdAnchor = anchor
		clearProg()
	case kind == "D" || strings.HasPrefix(kind, "D;"):
		pm.inCommand = false
		clearProg()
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
		if len(seq) > maxOSC7501Seq {
			return
		}
		s.statusMu.Lock()
		if s.status == nil {
			s.status = newStatusTrack()
		}
		changed := s.status.report(app)
		s.statusMu.Unlock()
		if changed {
			s.changed()
		}
		return
	}
	if prog, ok := strings.CutPrefix(payload, "9;4;"); ok {
		clean := strings.TrimRight(prog, "\x00")
		s.statusMu.Lock()
		if s.status == nil {
			s.status = newStatusTrack()
		}
		s.status.progress = "4;" + clean
		s.status.setOsc94(clean, time.Now())
		s.statusMu.Unlock()
		s.changed()
		return
	}
	if strings.HasPrefix(payload, "9;9;") {
		// ConEmu CWD notification — not a desktop notification.
		return
	}
	if text, ok := strings.CutPrefix(payload, "9;"); ok {
		clean := strings.TrimRight(text, "\x00")
		s.statusMu.Lock()
		if s.status == nil {
			s.status = newStatusTrack()
		}
		s.status.note, s.status.noteAt = clean, time.Now()
		s.statusMu.Unlock()
		if clean != "" {
			s.emitNotify("", clean, NotifyUrgencyNormal)
		}
		return
	}
	if rest, ok := strings.CutPrefix(payload, "777;notify;"); ok {
		title, body, _ := strings.Cut(strings.TrimRight(rest, "\x00"), ";")
		if title != "" || body != "" {
			s.emitNotify(title, body, NotifyUrgencyNormal)
		}
		return
	}
	if rest, ok := strings.CutPrefix(payload, "99;"); ok {
		s.statusMu.Lock()
		if s.status == nil {
			s.status = newStatusTrack()
		}
		title, body, urgency, fire := s.status.handleOSC99(rest, time.Now())
		s.statusMu.Unlock()
		if fire {
			s.emitNotify(title, body, urgency)
		}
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

func (st *statusTrack) setOsc94(clean string, now time.Time) {
	stPart, pctPart, hasPct := strings.Cut(clean, ";")
	stateVal, err := strconv.Atoi(strings.TrimSpace(stPart))
	if err != nil || stateVal < ProgressHidden || stateVal > ProgressPaused {
		return
	}
	pctVal := -1
	if hasPct && strings.TrimSpace(pctPart) != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(pctPart)); err == nil {
			pctVal = min(max(n, 0), 100)
		}
	}
	switch stateVal {
	case ProgressHidden, ProgressIndeterminate:
		pctVal = -1
	}
	st.osc94State = stateVal
	st.osc94Pct = pctVal
	st.osc94At = now
}

func (st *statusTrack) handleOSC99(rest string, now time.Time) (title, body string, urgency int, fire bool) {
	meta, rawPayload, hasSep := strings.Cut(rest, ";")
	if !hasSep {
		return "", "", 0, false
	}
	id := ""
	part := "title"
	urg := NotifyUrgencyNormal
	hasUrg := false
	done := true
	encoded := false

	if meta != "" {
		for _, tok := range strings.Split(meta, ":") {
			if tok == "" {
				continue
			}
			k, v, ok := strings.Cut(tok, "=")
			if !ok {
				continue
			}
			switch k {
			case "i":
				id = v
			case "p":
				part = v
			case "u":
				if n, err := strconv.Atoi(v); err == nil && n >= NotifyUrgencyLow && n <= NotifyUrgencyCritical {
					urg = n
					hasUrg = true
				}
			case "d":
				if v == "0" {
					done = false
				} else if v == "1" {
					done = true
				}
			case "e":
				if v == "1" {
					encoded = true
				} else if v == "0" {
					encoded = false
				}
			}
		}
	}

	if part == "?" || part == "alive" {
		return "", "", 0, false
	}
	if part == "close" {
		if st.osc99Pending != nil {
			delete(st.osc99Pending, id)
		}
		return "", "", 0, false
	}

	payload := strings.TrimRight(rawPayload, "\x00")
	if encoded && payload != "" {
		dec, ok := decodeStrictBase64(payload)
		if !ok || !utf8.ValidString(dec) {
			return "", "", 0, false
		}
		payload = dec
	}

	if st.osc99Pending == nil {
		st.osc99Pending = map[string]*osc99Buf{}
	}
	buf := st.osc99Pending[id]
	if buf == nil {
		if !done && len(st.osc99Pending) >= maxOSC99Pending {
			// Evict oldest pending notification to keep memory bounded.
			var oldestKey string
			var oldestAt time.Time
			for k, v := range st.osc99Pending {
				if oldestAt.IsZero() || v.at.Before(oldestAt) {
					oldestKey, oldestAt = k, v.at
				}
			}
			delete(st.osc99Pending, oldestKey)
		}
		buf = &osc99Buf{urgency: NotifyUrgencyNormal, at: now}
	}
	buf.at = now
	if hasUrg {
		buf.urgency = urg
	}
	if len(buf.title)+len(buf.body)+len(payload) <= maxOSC99Bytes {
		switch part {
		case "title":
			buf.title += payload
		case "body":
			buf.body += payload
		}
	}
	if !done {
		st.osc99Pending[id] = buf
		return "", "", 0, false
	}
	delete(st.osc99Pending, id)
	if buf.title == "" && buf.body == "" {
		return "", "", 0, false
	}
	return buf.title, buf.body, buf.urgency, true
}

func (st *statusTrack) report(body string) bool {
	rec, ok := parseRecord(body, time.Now())
	if !ok {
		return false
	}
	if st.records == nil {
		st.records = map[string]ProgramStatus{}
	}
	if rec.State == "clear" {
		if rec.ID == "" {
			clear(st.records)
			return true
		}
		delete(st.records, rec.ID)
		prefix := rec.ID + "/"
		for k := range st.records {
			if strings.HasPrefix(k, prefix) {
				delete(st.records, k)
			}
		}
		return true
	}

	// Inherit app from nearest ancestor when a child record omits app.
	if rec.App == "" && rec.ID != "" {
		parent := rec.ID
		for {
			if idx := strings.LastIndexByte(parent, '/'); idx >= 0 {
				parent = parent[:idx]
			} else {
				parent = ""
			}
			if pRec, exists := st.records[parent]; exists && pRec.App != "" {
				rec.App = pRec.App
				break
			}
			if parent == "" {
				break
			}
		}
	}

	prev, hasPrev := st.records[rec.ID]
	if hasPrev && prev.State == rec.State {
		if rec.Msg == "" {
			rec.Msg = prev.Msg
		}
		if rec.Title == "" {
			rec.Title = prev.Title
		}
		if rec.App == "" {
			rec.App = prev.App
		}
		if rec.Kind == "" {
			rec.Kind = prev.Kind
		}
		if rec.Progress < 0 {
			rec.Progress = prev.Progress
		}
	}
	if rec.App == "codex" && rec.State == "idle" && hasPrev && prev.State == "working" {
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
	st.records[rec.ID] = rec
	return true
}

func statusUrgency(state string) int {
	switch state {
	case "blocked":
		return 5
	case "error":
		return 4
	case "working":
		return 3
	case "done":
		return 2
	case "idle":
		return 1
	default:
		return 0
	}
}

func (st *statusTrack) rolledUp() ProgramStatus {
	if len(st.records) == 0 {
		return ProgramStatus{Progress: -1}
	}
	best := ProgramStatus{Progress: -1}
	bestUrg := -1
	for _, rec := range st.records {
		urg := statusUrgency(rec.State)
		better := false
		switch {
		case urg > bestUrg:
			better = true
		case urg == bestUrg:
			switch {
			case rec.ID == "" && best.ID != "":
				better = true
			case rec.ID != "" && best.ID == "":
				better = false
			case rec.At.After(best.At):
				better = true
			case rec.At.Equal(best.At) && rec.ID < best.ID:
				better = true
			}
		}
		if better {
			best = rec
			bestUrg = urg
		}
	}
	return best
}

func (st *statusTrack) allRecords() []ProgramStatus {
	out := make([]ProgramStatus, 0, len(st.records))
	for _, rec := range st.records {
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID < out[j].ID
	})
	return out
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
	if body == "" {
		return ProgramStatus{}, false
	}
	rec := ProgramStatus{Progress: -1, At: at}
	hasKind := false
	hasProgress := false
	for _, f := range strings.Split(body, ":") {
		k, v, ok := strings.Cut(f, "=")
		if !ok || k == "" {
			return ProgramStatus{}, false
		}
		switch k {
		case "state":
			if !validStatusState(v) {
				return ProgramStatus{}, false
			}
			rec.State = v
		case "app":
			if !validIdent(v, maxOSC7501AppBytes) {
				return ProgramStatus{}, false
			}
			rec.App = v
		case "kind":
			if !validStatusKind(v) {
				return ProgramStatus{}, false
			}
			rec.Kind = v
			hasKind = true
		case "title":
			t, ok := decodeTitle(v)
			if !ok {
				return ProgramStatus{}, false
			}
			rec.Title = t
		case "msg":
			m, ok := decodeMsgStrict(v)
			if !ok {
				return ProgramStatus{}, false
			}
			rec.Msg = m
		case "progress":
			n, ok := parseProgressInt(v)
			if !ok {
				return ProgramStatus{}, false
			}
			rec.Progress = n
			hasProgress = true
		case "id":
			if !validHierarchicalID(v) {
				return ProgramStatus{}, false
			}
			rec.ID = v
		}
	}
	if rec.State == "" {
		return ProgramStatus{}, false
	}
	if hasKind && rec.State != "blocked" {
		return ProgramStatus{}, false
	}
	if hasProgress && rec.State != "working" && rec.State != "blocked" {
		return ProgramStatus{}, false
	}
	return rec, true
}

func validStatusState(v string) bool {
	switch v {
	case "idle", "working", "done", "blocked", "error", "clear":
		return true
	}
	return false
}

func validStatusKind(v string) bool {
	switch v {
	case "permission", "question", "auth":
		return true
	}
	return false
}

func validIdent(v string, maxBytes int) bool {
	if len(v) == 0 || len(v) > maxBytes {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '.' || c == '+' || c == '-') {
			return false
		}
	}
	return true
}

func validHierarchicalID(v string) bool {
	if len(v) == 0 || len(v) > maxOSC7501IDBytes {
		return false
	}
	segs := strings.Split(v, "/")
	if len(segs) > maxOSC7501IDDepth {
		return false
	}
	for _, seg := range segs {
		if !validIdent(seg, maxOSC7501IDSegBytes) {
			return false
		}
	}
	return true
}

func parseProgressInt(v string) (int, bool) {
	if len(v) == 0 || len(v) > 3 {
		return 0, false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 100 {
		return 0, false
	}
	return n, true
}

func decodeStrictBase64(s string) (string, bool) {
	if s == "" {
		return "", true
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isB64 := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '+' || c == '/' || c == '='
		if !isB64 {
			return "", false
		}
	}
	if p := len(s) % 4; p == 1 {
		return "", false
	} else if p != 0 {
		if strings.ContainsRune(s, '=') {
			return "", false
		}
		s += strings.Repeat("=", 4-p)
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return "", false
	}
	return strings.TrimRight(string(b), "\x00"), true
}

func decodeMsgStrict(s string) (string, bool) {
	if s == "" {
		return "", true
	}
	if len(s) > maxOSC7501MsgEnc {
		return "", false
	}
	dec, ok := decodeStrictBase64(s)
	if !ok || len(dec) > maxOSC7501MsgDec || !utf8.ValidString(dec) {
		return "", false
	}
	return dec, true
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}

// decodeTitle validates and decodes OSC 7501 title: accepts Rex-spec Base64
// UTF-8 (max 256B encoded / 192B decoded) while staying backward-compatible
// with plain UTF-8 titles (e.g. "Apply?").
func decodeTitle(s string) (string, bool) {
	if s == "" {
		return "", true
	}
	if len(s) > maxOSC7501TitleEnc || !utf8.ValidString(s) || hasControlChars(s) {
		return "", false
	}
	if dec, ok := decodeStrictBase64(s); ok && len(dec) <= maxOSC7501TitleDec &&
		utf8.ValidString(dec) && !hasControlChars(dec) && looksLikeBase64Title(s, dec) {
		return dec, true
	}
	if len(s) > maxOSC7501TitleDec {
		return "", false
	}
	return s, true
}

func looksLikeBase64Title(raw, dec string) bool {
	if dec == "" {
		return false
	}
	hasAlphaNum := false
	for _, r := range dec {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			hasAlphaNum = true
			break
		}
	}
	if !hasAlphaNum {
		return false
	}
	if strings.HasSuffix(raw, "=") || strings.ContainsAny(raw, "+/") {
		return true
	}
	// Check for Base64-like interior uppercase or digits mixed with letters.
	hasUpperAfter0, hasLower, hasDigit := false, false, false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c >= 'A' && c <= 'Z' && i > 0 {
			hasUpperAfter0 = true
		} else if c >= 'a' && c <= 'z' {
			hasLower = true
		} else if c >= '0' && c <= '9' {
			hasDigit = true
		}
	}
	return (hasUpperAfter0 && hasLower) || (hasDigit && (hasLower || hasUpperAfter0))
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
