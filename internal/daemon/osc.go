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
)

const (
	// statusCapabilityReply answers OSC 7501 capability probes when headless.
	statusCapabilityReply = "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth\x1b\\"

	maxOSC7501Bytes = 8 << 10
	maxOSC7577Bytes = 2048
	maxOSC7577Argv  = 64
	maxOSC7577Skew  = 60 * time.Second
)

// oscCallbacks receives parsed OSC events from a PTY output stream.
type oscCallbacks struct {
	token    string
	now      func() time.Time
	onTitle  func(title string)
	onCwd    func(cwd string)
	onProbe  func()
	onStatus func(st ProgramStatus)
	onResume func(spec *ResumeInfo) // nil means clear=1 was verified
}

// oscScanner incrementally extracts OSC sequences across arbitrary PTY chunks.
type oscScanner struct {
	cb oscCallbacks

	inESC  bool
	inOSC  bool
	oscESC bool
	buf    []byte

	lastNote   string
	lastNoteAt time.Time
	curStatus  ProgramStatus
}

func newOSCScanner(cb oscCallbacks) *oscScanner {
	if cb.now == nil {
		cb.now = time.Now
	}
	return &oscScanner{
		cb:        cb,
		curStatus: ProgramStatus{Progress: -1},
	}
}

func (s *oscScanner) Feed(chunk []byte) {
	for _, b := range chunk {
		if s.inOSC {
			if s.oscESC {
				s.oscESC = false
				if b == '\\' {
					s.dispatch(string(s.buf))
					s.resetOSC()
					continue
				}
				if len(s.buf) < maxOSC7501Bytes {
					s.buf = append(s.buf, 0x1b, b)
				}
				continue
			}
			switch b {
			case 0x07:
				s.dispatch(string(s.buf))
				s.resetOSC()
			case 0x1b:
				s.oscESC = true
			default:
				if len(s.buf) < maxOSC7501Bytes {
					s.buf = append(s.buf, b)
				} else {
					// Oversized OSC: discard remainder until terminator arrives.
					if len(s.buf) == maxOSC7501Bytes {
						s.buf = append(s.buf, 0)
					}
				}
			}
			continue
		}
		if s.inESC {
			s.inESC = false
			if b == ']' {
				s.inOSC = true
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
	s.buf = s.buf[:0]
}

func (s *oscScanner) dispatch(payload string) {
	if len(payload) > maxOSC7501Bytes {
		return
	}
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
	if body, ok := strings.CutPrefix(payload, "7501;"); ok {
		s.handle7501(body)
		return
	}
	if body, ok := strings.CutPrefix(payload, "7577;"); ok {
		s.handle7577(body)
		return
	}
	if text, ok := strings.CutPrefix(payload, "9;"); ok {
		if !strings.HasPrefix(text, "4;") {
			s.lastNote = strings.TrimRight(text, "\x00")
			s.lastNoteAt = s.cb.now()
		}
		return
	}
}

func (s *oscScanner) emitTitle(title string) {
	title = strings.TrimSpace(strings.TrimRight(title, "\x00"))
	if title != "" && s.cb.onTitle != nil {
		s.cb.onTitle(title)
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
		s.curStatus = ProgramStatus{Progress: -1}
		if s.cb.onStatus != nil {
			s.cb.onStatus(s.curStatus)
		}
		return
	}
	if s.curStatus.State == rec.State {
		if rec.Msg == "" {
			rec.Msg = s.curStatus.Msg
		}
		if rec.Title == "" {
			rec.Title = s.curStatus.Title
		}
		if rec.App == "" {
			rec.App = s.curStatus.App
		}
		if rec.Kind == "" {
			rec.Kind = s.curStatus.Kind
		}
		if rec.Progress < 0 {
			rec.Progress = s.curStatus.Progress
		}
	}
	if rec.App == "codex" && rec.State == "idle" && s.curStatus.State == "working" {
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
	s.curStatus = rec
	if s.cb.onStatus != nil {
		s.cb.onStatus(rec)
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
			rec.Msg = decodeBase64(v)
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
	u, err := url.Parse(strings.TrimRight(uri, "\x00"))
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

func decodeBase64(s string) string {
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

func decodeBase64Strict(s string) (string, error) {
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
