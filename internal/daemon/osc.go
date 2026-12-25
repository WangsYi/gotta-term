package daemon

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// statusCapabilityReply answers OSC 7501 capability probes when headless.
	statusCapabilityReply = "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\"

	maxOSCScanBytes      = 16 << 10
	maxOSC7501Bytes      = 4096
	maxOSC7501AppBytes   = 32
	maxOSC7501TitleEnc   = 256
	maxOSC7501TitleDec   = 192
	maxOSC7501MsgEnc     = 2732
	maxOSC7501MsgDec     = 2048
	maxOSC7501IDBytes    = 128
	maxOSC7501IDSegments = 8
	maxOSC7501IDSegBytes = 32

	maxOSC7577Bytes = 2048
	maxOSC7577Argv  = 64
	maxOSC7577Skew  = 60 * time.Second

	maxPendingOSC99 = 32
)

// oscCallbacks receives parsed OSC events from a PTY output stream.
type oscCallbacks struct {
	token      string
	now        func() time.Time
	onTitle    func(title string)
	onCwd      func(cwd string)
	onProbe    func()
	onStatus   func(st ProgramStatus)
	onSubState func(st ProgramStatus, subs map[string]ProgramStatus)
	onProgress func(state, progress int)
	onNotify   func(note PaneNotify)
	onResume   func(spec *ResumeInfo) // nil means clear=1 was verified
}

type pendingOSC99 struct {
	id      string
	title   string
	body    string
	urgency int
}

// oscScanner incrementally extracts OSC sequences across arbitrary PTY chunks.
type oscScanner struct {
	cb oscCallbacks

	inESC     bool
	inOSC     bool
	oscESC    bool
	oversized bool
	buf       []byte

	lastNote   string
	lastNoteAt time.Time

	records   map[string]ProgramStatus // "" = root, "a/b" = child
	curStatus ProgramStatus

	osc99 map[string]*pendingOSC99
}

func newOSCScanner(cb oscCallbacks) *oscScanner {
	if cb.now == nil {
		cb.now = time.Now
	}
	return &oscScanner{
		cb:        cb,
		records:   map[string]ProgramStatus{},
		curStatus: ProgramStatus{Progress: -1},
		osc99:     map[string]*pendingOSC99{},
	}
}

func (s *oscScanner) Feed(chunk []byte) {
	for _, b := range chunk {
		if s.inOSC {
			if s.oscESC {
				s.oscESC = false
				if b == '\\' {
					if !s.oversized {
						// Total raw sequence length: ESC ] (2) + payload + ESC \ (2).
						s.dispatch(string(s.buf), len(s.buf)+4)
					}
					s.resetOSC()
					continue
				}
				if len(s.buf)+2 <= maxOSCScanBytes {
					s.buf = append(s.buf, 0x1b, b)
				} else {
					s.oversized = true
				}
				continue
			}
			switch b {
			case 0x07:
				if !s.oversized {
					// Total raw sequence length: ESC ] (2) + payload + BEL (1).
					s.dispatch(string(s.buf), len(s.buf)+3)
				}
				s.resetOSC()
			case 0x1b:
				s.oscESC = true
			default:
				if len(s.buf) < maxOSCScanBytes {
					s.buf = append(s.buf, b)
				} else {
					s.oversized = true
				}
			}
			continue
		}
		if s.inESC {
			s.inESC = false
			if b == ']' {
				s.inOSC = true
				s.oversized = false
				s.buf = s.buf[:0]
			}
			continue
		}
		if b == 0x1b {
			s.inESC = true
		}
	}
}

func (s *oscScanner) resetOSC() {
	s.inOSC = false
	s.oscESC = false
	s.oversized = false
	s.buf = s.buf[:0]
}

func (s *oscScanner) dispatch(payload string, totalSeqBytes int) {
	if title, ok := strings.CutPrefix(payload, "0;"); ok {
		s.emitTitle(title)
		return
	}
	if title, ok := strings.CutPrefix(payload, "2;"); ok {
		s.emitTitle(title)
		return
	}
	if uri, ok := strings.CutPrefix(payload, "7;"); ok {
		if cwd := parseOSC7Cwd(uri); cwd != "" && s.cb.onCwd != nil {
			s.cb.onCwd(cwd)
		}
		return
	}
	if body, ok := strings.CutPrefix(payload, "133;"); ok {
		s.handle133(body)
		return
	}
	if body, ok := strings.CutPrefix(payload, "7501;"); ok {
		if totalSeqBytes > maxOSC7501Bytes {
			return
		}
		s.handle7501(body)
		return
	}
	if body, ok := strings.CutPrefix(payload, "7577;"); ok {
		s.handle7577(body)
		return
	}
	if rest, ok := strings.CutPrefix(payload, "9;"); ok {
		if prog, isProg := strings.CutPrefix(rest, "4;"); isProg {
			s.handleOSC9Progress(prog)
			return
		}
		s.handleOSC9Notify(rest)
		return
	}
	if rest, ok := strings.CutPrefix(payload, "777;"); ok {
		s.handleOSC777(rest)
		return
	}
	if rest, ok := strings.CutPrefix(payload, "99;"); ok {
		s.handleOSC99(rest)
		return
	}
}

func (s *oscScanner) emitTitle(title string) {
	title = strings.TrimSpace(strings.TrimRight(title, "\x00"))
	if title != "" && s.cb.onTitle != nil {
		s.cb.onTitle(title)
	}
}

func (s *oscScanner) handle133(body string) {
	// OSC 133;A marks shell prompt return: automatically drop transient states
	// (working, blocked) while preserving terminal states (done, error, idle).
	if body == "A" || strings.HasPrefix(body, "A;") {
		s.dropTransientStates()
	}
}

// dropTransientStates clears working/blocked records while preserving done/error/idle.
func (s *oscScanner) dropTransientStates() {
	changed := false
	for k, rec := range s.records {
		if rec.State == "working" || rec.State == "blocked" {
			delete(s.records, k)
			changed = true
		}
	}
	if changed {
		s.emitRolledUpStatus()
	}
}

func (s *oscScanner) handle7501(body string) {
	if body == "?" {
		if s.cb.onProbe != nil {
			s.cb.onProbe()
		}
		return
	}
	rec, ok := parseOSC7501Record(body, s.cb.now())
	if !ok {
		return
	}
	if rec.State == "clear" {
		if rec.ID == "" {
			clear(s.records)
		} else {
			delete(s.records, rec.ID)
			prefix := rec.ID + "/"
			for k := range s.records {
				if strings.HasPrefix(k, prefix) {
					delete(s.records, k)
				}
			}
		}
		s.emitRolledUpStatus()
		return
	}

	prev, hasPrev := s.records[rec.ID]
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

	// Inherit app from nearest ancestor if omitted on a child record.
	if rec.App == "" && rec.ID != "" {
		rec.App = s.inheritApp(rec.ID)
	}

	if rec.ID == "" && rec.App == "codex" && rec.State == "idle" && prev.State == "working" {
		if s.lastNote != "" && s.cb.now().Sub(s.lastNoteAt) <= 250*time.Millisecond {
			text := s.lastNote
			s.lastNote, s.lastNoteAt = "", time.Time{}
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

	s.records[rec.ID] = rec
	s.emitRolledUpStatus()
}

func (s *oscScanner) inheritApp(id string) string {
	cur := id
	for {
		idx := strings.LastIndexByte(cur, '/')
		if idx < 0 {
			break
		}
		cur = cur[:idx]
		if parent, ok := s.records[cur]; ok && parent.App != "" {
			return parent.App
		}
	}
	if root, ok := s.records[""]; ok && root.App != "" {
		return root.App
	}
	return ""
}

func (s *oscScanner) emitRolledUpStatus() {
	rolled, subs := rollupOSC7501(s.records)
	s.curStatus = rolled
	if s.cb.onSubState != nil {
		s.cb.onSubState(rolled, subs)
	}
	if s.cb.onStatus != nil {
		s.cb.onStatus(rolled)
	}
}

// statusUrgency ranks OSC 7501 states: blocked > error > working > done > idle.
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

func rollupOSC7501(records map[string]ProgramStatus) (ProgramStatus, map[string]ProgramStatus) {
	if len(records) == 0 {
		return ProgramStatus{Progress: -1}, nil
	}
	var (
		bestKey string
		best    ProgramStatus
		hasBest bool
		subs    map[string]ProgramStatus
	)
	for k, rec := range records {
		if k != "" {
			if subs == nil {
				subs = make(map[string]ProgramStatus, len(records))
			}
			subs[k] = rec
		}
		if !hasBest {
			bestKey, best, hasBest = k, rec, true
			continue
		}
		bu := statusUrgency(best.State)
		ru := statusUrgency(rec.State)
		if ru > bu {
			bestKey, best = k, rec
			continue
		}
		if ru < bu {
			continue
		}
		// Equal urgency: prefer root record over child records, then newer timestamp, then lex key.
		if bestKey != "" && k == "" {
			bestKey, best = k, rec
		} else if bestKey != "" && k != "" {
			if rec.At.After(best.At) || (rec.At.Equal(best.At) && k < bestKey) {
				bestKey, best = k, rec
			}
		}
	}
	return best, subs
}

func (s *oscScanner) handleOSC9Progress(raw string) {
	raw = strings.TrimRight(raw, "\x00")
	stateStr, progStr, hasProg := strings.Cut(raw, ";")
	state, err := strconv.Atoi(strings.TrimSpace(stateStr))
	if err != nil || state < 0 || state > 4 {
		return
	}
	progress := -1
	if state == 0 {
		progress = -1
	} else if hasProg && strings.TrimSpace(progStr) != "" {
		// Some emitters append extra `;` fields; take the first segment.
		if cut, _, ok := strings.Cut(progStr, ";"); ok {
			progStr = cut
		}
		n, perr := strconv.Atoi(strings.TrimSpace(progStr))
		if perr != nil {
			return
		}
		if n < 0 {
			n = 0
		} else if n > 100 {
			n = 100
		}
		progress = n
	}
	if s.cb.onProgress != nil {
		s.cb.onProgress(state, progress)
	}
}

func (s *oscScanner) handleOSC9Notify(text string) {
	msg := strings.TrimRight(text, "\x00")
	s.lastNote = msg
	s.lastNoteAt = s.cb.now()
	if strings.TrimSpace(msg) == "" {
		return
	}
	if s.cb.onNotify != nil {
		s.cb.onNotify(PaneNotify{
			Body:    msg,
			Urgency: 1,
			At:      s.cb.now().UTC(),
		})
	}
}

func (s *oscScanner) handleOSC777(rest string) {
	// OSC 777;notify;<title>;<body>
	sub, ok := strings.CutPrefix(rest, "notify;")
	if !ok {
		return
	}
	title, body, _ := strings.Cut(sub, ";")
	title = strings.TrimRight(title, "\x00")
	body = strings.TrimRight(body, "\x00")
	if strings.TrimSpace(title) == "" && strings.TrimSpace(body) == "" {
		return
	}
	if s.cb.onNotify != nil {
		s.cb.onNotify(PaneNotify{
			Title:   title,
			Body:    body,
			Urgency: 1,
			At:      s.cb.now().UTC(),
		})
	}
}

func (s *oscScanner) handleOSC99(rest string) {
	// Kitty Desktop Notification Protocol: OSC 99;<meta>;<payload>
	metaRaw, payloadRaw, hasSemi := strings.Cut(rest, ";")
	if !hasSemi {
		return
	}
	var (
		id      string
		part    = "title"
		urgency = 1
		hasUrg  bool
		done    = true
		encoded = false
	)
	if metaRaw != "" {
		for _, tok := range strings.Split(metaRaw, ":") {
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
				if v != "" {
					part = v
				}
			case "u":
				if u, err := strconv.Atoi(v); err == nil && u >= 0 && u <= 2 {
					urgency = u
					hasUrg = true
				}
			case "d":
				done = v != "0"
			case "e":
				encoded = v == "1"
			}
		}
	}
	// Query/close control frames don't emit a notification.
	if part == "close" || part == "alive" || part == "?" {
		if id != "" {
			delete(s.osc99, id)
		}
		return
	}

	payload := strings.TrimRight(payloadRaw, "\x00")
	if encoded && payload != "" {
		dec, err := decodeBase64Strict(payload)
		if err != nil || !utf8.ValidString(dec) {
			return
		}
		payload = dec
	}

	var cur *pendingOSC99
	if id != "" {
		cur = s.osc99[id]
		if cur == nil {
			if len(s.osc99) >= maxPendingOSC99 {
				// Evict one arbitrary entry to prevent unbounded growth.
				for k := range s.osc99 {
					delete(s.osc99, k)
					break
				}
			}
			cur = &pendingOSC99{id: id, urgency: 1}
			s.osc99[id] = cur
		}
	} else {
		cur = &pendingOSC99{urgency: 1}
	}
	if hasUrg {
		cur.urgency = urgency
	}
	switch part {
	case "title":
		cur.title += payload
	case "body":
		cur.body += payload
	}

	if !done {
		return
	}
	if id != "" {
		delete(s.osc99, id)
	}
	if strings.TrimSpace(cur.title) == "" && strings.TrimSpace(cur.body) == "" {
		return
	}
	if s.cb.onNotify != nil {
		s.cb.onNotify(PaneNotify{
			ID:      cur.id,
			Title:   cur.title,
			Body:    cur.body,
			Urgency: cur.urgency,
			At:      s.cb.now().UTC(),
		})
	}
}

func (s *oscScanner) handle7577(body string) {
	if s.cb.token == "" || s.cb.onResume == nil {
		return
	}
	spec, isClear, ok := parseAndVerifyOSC7577(body, s.cb.token, s.cb.now())
	if !ok {
		return
	}
	if isClear {
		s.cb.onResume(nil)
		return
	}
	s.cb.onResume(spec)
}

func parseOSC7501Record(body string, at time.Time) (ProgramStatus, bool) {
	if body == "" || len(body) > maxOSC7501Bytes {
		return ProgramStatus{}, false
	}
	rec := ProgramStatus{Progress: -1, At: at}
	hasKind := false
	hasProgress := false
	seenKeys := make(map[string]bool, 8)

	for _, f := range strings.Split(body, ":") {
		k, v, ok := strings.Cut(f, "=")
		if !ok || k == "" {
			return ProgramStatus{}, false
		}
		if seenKeys[k] {
			return ProgramStatus{}, false
		}
		seenKeys[k] = true

		switch k {
		case "state":
			switch v {
			case "idle", "working", "blocked", "done", "error", "clear":
				rec.State = v
			default:
				return ProgramStatus{}, false
			}
		case "app":
			if !validOSC7501Ident(v, maxOSC7501AppBytes) {
				return ProgramStatus{}, false
			}
			rec.App = v
		case "kind":
			switch v {
			case "permission", "question", "auth":
				rec.Kind = v
				hasKind = true
			default:
				return ProgramStatus{}, false
			}
		case "title":
			if len(v) > maxOSC7501TitleEnc {
				return ProgramStatus{}, false
			}
			dec, err := decodeBase64Strict(v)
			if err != nil || len(dec) > maxOSC7501TitleDec || !utf8.ValidString(dec) {
				return ProgramStatus{}, false
			}
			rec.Title = strings.TrimRight(dec, "\x00")
		case "msg":
			if len(v) > maxOSC7501MsgEnc {
				return ProgramStatus{}, false
			}
			dec, err := decodeBase64Strict(v)
			if err != nil || len(dec) > maxOSC7501MsgDec || !utf8.ValidString(dec) {
				return ProgramStatus{}, false
			}
			rec.Msg = strings.TrimRight(dec, "\x00")
		case "progress":
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > 100 {
				return ProgramStatus{}, false
			}
			rec.Progress = n
			hasProgress = true
		case "id":
			if !validOSC7501ID(v) {
				return ProgramStatus{}, false
			}
			rec.ID = v
		default:
			// Unknown key -> discard atomically per strict validation spec.
			return ProgramStatus{}, false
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
	if rec.State == "clear" && (rec.App != "" || rec.Title != "" || rec.Msg != "" || hasKind || hasProgress) {
		return ProgramStatus{}, false
	}
	return rec, true
}

func validOSC7501Ident(s string, maxBytes int) bool {
	if len(s) == 0 || len(s) > maxBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '_' || c == '.' || c == '+' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

func validOSC7501ID(id string) bool {
	if len(id) == 0 || len(id) > maxOSC7501IDBytes {
		return false
	}
	if strings.HasPrefix(id, "/") || strings.HasSuffix(id, "/") {
		return false
	}
	segs := strings.Split(id, "/")
	if len(segs) > maxOSC7501IDSegments {
		return false
	}
	for _, seg := range segs {
		if !validOSC7501Ident(seg, maxOSC7501IDSegBytes) {
			return false
		}
	}
	return true
}

// parseAndVerifyOSC7577 validates a signed OSC 7577 payload against token and clock.
// Format:
//   Report: pid=<PID>:time=<UNIX>:argv=<B64_1>,<B64_2>[:cwd=<B64_CWD>]:mac=<SHA256_HEX>
//   Clear:  clear=1:mac=<SHA256_HEX>
func parseAndVerifyOSC7577(body, token string, now time.Time) (spec *ResumeInfo, isClear bool, ok bool) {
	if len(body) == 0 || len(body) > maxOSC7577Bytes || token == "" {
		return nil, false, false
	}
	beforeMac, macHex, found := strings.Cut(body, ":mac=")
	if !found || strings.Contains(macHex, ":") || len(macHex) != 64 {
		return nil, false, false
	}
	macBytes, err := hex.DecodeString(macHex)
	if err != nil || macHex != strings.ToLower(macHex) {
		return nil, false, false
	}
	sum := sha256.Sum256([]byte(beforeMac + ":" + token))
	if !hmac.Equal(sum[:], macBytes) {
		return nil, false, false
	}

	var (
		pidVal   int
		hasPID   bool
		timeVal  int64
		hasTime  bool
		argvRaw  string
		cwdRaw   string
		clearVal string
	)
	for _, field := range strings.Split(beforeMac, ":") {
		k, v, hasEq := strings.Cut(field, "=")
		if !hasEq {
			return nil, false, false
		}
		switch k {
		case "clear":
			clearVal = v
		case "pid":
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				return nil, false, false
			}
			pidVal = n
			hasPID = true
		case "time":
			ts, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return nil, false, false
			}
			timeVal = ts
			hasTime = true
		case "argv":
			argvRaw = v
		case "cwd":
			cwdRaw = v
		}
	}

	if clearVal == "1" {
		return nil, true, true
	}
	if !hasPID || !hasTime || argvRaw == "" {
		return nil, false, false
	}
	diff := now.Sub(time.Unix(timeVal, 0))
	if diff < 0 {
		diff = -diff
	}
	if diff > maxOSC7577Skew {
		return nil, false, false
	}

	parts := strings.Split(argvRaw, ",")
	if len(parts) == 0 || len(parts) > maxOSC7577Argv {
		return nil, false, false
	}
	argv := make([]string, 0, len(parts))
	for _, enc := range parts {
		if enc == "" {
			return nil, false, false
		}
		dec, err := decodeBase64Strict(enc)
		if err != nil || dec == "" || hasControlChar(dec) {
			return nil, false, false
		}
		argv = append(argv, dec)
	}
	cwd := ""
	if cwdRaw != "" {
		dec, err := decodeBase64Strict(cwdRaw)
		if err != nil || hasControlChar(dec) {
			return nil, false, false
		}
		cwd = dec
	}

	return &ResumeInfo{
		PID:        pidVal,
		Time:       timeVal,
		Argv:       argv,
		Cwd:        cwd,
		VerifiedAt: now.UTC(),
	}, false, true
}

// SignOSC7577Report formats a signed OSC 7577 report sequence for argv/cwd.
func SignOSC7577Report(pid int, now time.Time, argv []string, cwd, token string) string {
	encArgv := make([]string, len(argv))
	for i, a := range argv {
		encArgv[i] = base64.StdEncoding.EncodeToString([]byte(a))
	}
	body := fmt.Sprintf("pid=%d:time=%d:argv=%s", pid, now.Unix(), strings.Join(encArgv, ","))
	if cwd != "" {
		body += ":cwd=" + base64.StdEncoding.EncodeToString([]byte(cwd))
	}
	sum := sha256.Sum256([]byte(body + ":" + token))
	return "\x1b]7577;" + body + ":mac=" + hex.EncodeToString(sum[:]) + "\x1b\\"
}

// SignOSC7577Clear formats a signed OSC 7577 clear sequence.
func SignOSC7577Clear(token string) string {
	body := "clear=1"
	sum := sha256.Sum256([]byte(body + ":" + token))
	return "\x1b]7577;" + body + ":mac=" + hex.EncodeToString(sum[:]) + "\x1b\\"
}

func parseOSC7Cwd(uri string) string {
	uri = strings.TrimRight(uri, "\x00")
	if i := strings.Index(uri, ";gotta="); i >= 0 {
		uri = uri[:i]
	}
	u, err := url.Parse(uri)
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return ""
	}
	p, err := url.PathUnescape(u.Path)
	if err != nil {
		p = u.Path
	}
	if p == "" {
		return ""
	}
	// Trim leading slash before Windows drive letter: /C:/work -> C:/work.
	if len(p) >= 3 && p[0] == '/' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) && p[2] == ':' {
		p = p[1:]
	}
	return p
}

func decodeBase64Strict(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	if p := len(s) % 4; p != 0 {
		s += strings.Repeat("=", 4-p)
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
