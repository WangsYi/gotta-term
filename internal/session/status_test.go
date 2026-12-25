package session

import (
	"bytes"
	"encoding/base64"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func oscRec(fields ...string) string {
	return "\x1b]7501;" + strings.Join(fields, ":") + "\x1b\\"
}

func oscBel(fields ...string) string {
	return "\x1b]7501;" + strings.Join(fields, ":") + "\a"
}

func b64(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

type mockStream struct {
	mu      sync.Mutex
	written bytes.Buffer
	exited  chan struct{}
}

func newMockStream() *mockStream {
	return &mockStream{exited: make(chan struct{})}
}

func (m *mockStream) Read([]byte) (int, error)          { <-m.exited; return 0, io.EOF }
func (m *mockStream) Write(p []byte) (int, error)       { m.mu.Lock(); defer m.mu.Unlock(); return m.written.Write(p) }
func (m *mockStream) Resize(cols, rows, w, h int) error { return nil }
func (m *mockStream) Close() error {
	select {
	case <-m.exited:
	default:
		close(m.exited)
	}
	return nil
}
func (m *mockStream) Exited() <-chan struct{} { return m.exited }
func (m *mockStream) Pid() int                { return 0 }

func (m *mockStream) take() string {
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		s := m.written.String()
		if s != "" {
			m.written.Reset()
			m.mu.Unlock()
			return s
		}
		m.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	return ""
}

func newBareTestSession(t *testing.T) (*Session, *mockStream) {
	t.Helper()
	st := newMockStream()
	s := &Session{
		pty:     st,
		cols:    80,
		rows:    24,
		bare:    true,
		shifter: newCupShifter(80),
		done:    make(chan struct{}),
	}
	s.makeInit()
	t.Cleanup(s.Close)
	return s, st
}

func TestARecordSaysWhatTheProgramIsDoing(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte("working on it" + oscRec("state=blocked", "kind=permission",
		"app=codex", "title=Apply?", "msg="+b64("Apply 3 to add?"), "progress=40")))
	st := s.ProgramStatus()
	if st.State != "blocked" || st.App != "codex" || st.Kind != "permission" ||
		st.Title != "Apply?" || st.Msg != "Apply 3 to add?" || st.Progress != 40 {
		t.Fatalf("read the wrong record: %+v", st)
	}
	if !st.Said() || st.At.IsZero() {
		t.Fatalf("a program that spoke should say so: %+v", st)
	}
}

func TestEitherTerminatorEndsARecord(t *testing.T) {
	for name, seq := range map[string]string{
		"ST":  oscRec("state=working", "app=pi"),
		"BEL": oscBel("state=working", "app=pi"),
	} {
		s, _ := newBareTestSession(t)
		s.Feed([]byte(seq))
		if st := s.ProgramStatus(); st.State != "working" || st.App != "pi" {
			t.Fatalf("%s terminator: %+v", name, st)
		}
	}
}

func TestARecordSplitAcrossReadsStillArrives(t *testing.T) {
	s, _ := newBareTestSession(t)
	full := "echo hi\r\n" + oscRec("state=blocked", "app=codex", "msg="+b64("approve?"))
	for _, part := range []string{full[:20], full[20:31], full[31:52], full[52:]} {
		s.Feed([]byte(part))
	}
	if st := s.ProgramStatus(); st.State != "blocked" || st.Msg != "approve?" {
		t.Fatalf("a record cut in half was lost: %+v", st)
	}
}

func TestALateReportFillsInWhatCameLate(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte(oscRec("state=done", "app=claude-code")))
	s.Feed([]byte(oscRec("state=done", "app=claude-code", "msg="+b64(`replied "pong"`))))
	if st := s.ProgramStatus(); st.Msg != `replied "pong"` {
		t.Fatalf("a late message did not land: %+v", st)
	}
	s.Feed([]byte(oscRec("state=working", "app=claude-code")))
	if st := s.ProgramStatus(); st.State != "working" || st.Msg != "" {
		t.Fatalf("the last turn's words survived it: %+v", st)
	}
}

func TestAChildRecordRollsUpAndCoexistsWithRoot(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte(oscRec("state=working", "app=claude-code")))
	s.Feed([]byte(oscRec("state=blocked", "kind=permission", "app=claude-code", "id=agent/2",
		"msg="+b64("review waiting"))))
	st := s.ProgramStatus()
	if st.State != "blocked" || st.ID != "agent/2" || st.Msg != "review waiting" {
		t.Fatalf("urgency rollup did not surface blocked child: %+v", st)
	}
	all := s.ProgramStatuses()
	if len(all) != 2 || all[0].ID != "" || all[0].State != "working" || all[1].ID != "agent/2" || all[1].State != "blocked" {
		t.Fatalf("ProgramStatuses = %+v, want [root working, agent/2 blocked]", all)
	}
}

func TestClearTakesTheWordBack(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte(oscRec("state=done", "app=pi", "msg="+b64("shipped"))))
	s.Feed([]byte(oscRec("state=clear")))
	if st := s.ProgramStatus(); st.Said() || st.Msg != "" || st.Progress != -1 {
		t.Fatalf("a cleared record kept its words: %+v", st)
	}
}

func TestTheProbeGetsOneAnswer(t *testing.T) {
	s, mock := newBareTestSession(t)
	s.Feed([]byte("\x1b]7501;?\x1b\\"))
	got := mock.take()
	if got != statusReply {
		t.Fatalf("answered %q, want %q", got, statusReply)
	}
	if !strings.Contains(got, "states=idle,working,done,blocked,error") ||
		!strings.Contains(got, "kinds=permission,question,auth") {
		t.Fatalf("the answer does not say what we understand: %q", got)
	}
	s.Feed([]byte("\x1b]2;a title\x07" + oscRec("state=working", "app=pi")))
	time.Sleep(30 * time.Millisecond)
	mock.mu.Lock()
	again := mock.written.String()
	mock.mu.Unlock()
	if again != "" {
		t.Fatalf("answered something that never asked: %q", again)
	}
	if st := s.ProgramStatus(); st.State != "working" {
		t.Fatalf("a record after a title was missed: %+v", st)
	}
}

func TestAWordlessCodexTurnEndsAndACancelDoesNot(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte(oscRec("state=working", "app=codex")))
	s.Feed([]byte("\x1b]9;pong\x1b\\"))
	s.Feed([]byte(oscRec("state=idle", "app=codex")))
	if st := s.ProgramStatus(); st.State != "done" || st.Msg != "pong" {
		t.Fatalf("a finished turn read as something else: %+v", st)
	}
	s.Feed([]byte(oscRec("state=working", "app=codex")))
	s.Feed([]byte(oscRec("state=idle", "app=codex")))
	if st := s.ProgramStatus(); st.State != "idle" {
		t.Fatalf("a cancel claimed a finished turn: %+v", st)
	}
	s.Feed([]byte(oscRec("state=working", "app=codex")))
	s.Feed([]byte("\x1b]9;Plan mode prompt: Implement this plan?\x1b\\"))
	s.Feed([]byte(oscRec("state=idle", "app=codex")))
	if st := s.ProgramStatus(); st.State != "blocked" || st.Kind != "question" {
		t.Fatalf("a plan prompt read as a finished turn: %+v", st)
	}
}

func TestANotificationTooOldToBelongIsIgnored(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte("\x1b]9;pong\x1b\\" + oscRec("state=working", "app=codex")))
	time.Sleep(300 * time.Millisecond)
	s.Feed([]byte(oscRec("state=idle", "app=codex")))
	if st := s.ProgramStatus(); st.State != "idle" {
		t.Fatalf("an old notification decided this turn: %+v", st)
	}
}

func TestAProgramThatNeverSaidIsNotIdle(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte("a shell at a prompt\r\n"))
	st := s.ProgramStatus()
	if st.Said() || st.Progress != -1 {
		t.Fatalf("silence read as a state: %+v", st)
	}
}

func TestUndecodableTextIsDroppedRatherThanShown(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte(oscRec("state=blocked", "app=codex", "msg="+strings.TrimRight(b64("approve?"), "="))))
	if st := s.ProgramStatus(); st.Msg != "approve?" {
		t.Fatalf("unpadded msg: %q", st.Msg)
	}
	s.Feed([]byte(oscRec("state=clear")))
	s.Feed([]byte(oscRec("state=blocked", "app=codex", "msg=not base64!!")))
	if st := s.ProgramStatus(); st.Msg != "" {
		t.Fatalf("base64 garbage was kept as text: %q", st.Msg)
	}
}

func TestAFieldThisTerminalPredatesIsIgnored(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte(oscRec("state=working", "app=pi", "future=whatever", "progress=75")))
	if st := s.ProgramStatus(); st.State != "working" || st.Progress != 75 {
		t.Fatalf("an unknown field spoiled a valid record: %+v", st)
	}
}

func TestOSC7501StrictAtomicValidation(t *testing.T) {
	s, _ := newBareTestSession(t)
	// Seed a valid baseline record; every malformed sequence below must be
	// dropped atomically without mutating the existing record.
	s.Feed([]byte(oscRec("state=working", "app=codex", "title="+b64("Build app"), "progress=25")))
	if st := s.ProgramStatus(); st.State != "working" || st.Title != "Build app" || st.Progress != 25 {
		t.Fatalf("baseline record failed: %+v", st)
	}

	malformed := []string{
		oscRec("state=working", "progress=250"),                      // progress > 100
		oscRec("state=working", "progress=-1"),                       // negative progress
		oscRec("state=working", "progress=abc"),                      // non-numeric progress
		oscRec("state=done", "progress=50"),                          // progress invalid on done
		oscRec("state=idle", "progress=10"),                          // progress invalid on idle
		oscRec("state=error", "progress=10"),                         // progress invalid on error
		oscRec("state=working", "kind=permission"),                   // kind invalid outside blocked
		oscRec("state=blocked", "kind=unknown"),                      // unknown kind
		oscRec("state=bogus"),                                        // unknown state
		oscRec("app=codex"),                                          // missing state
		oscRec("state=working", "app=bad app!"),                      // invalid app chars
		oscRec("state=working", "app="+strings.Repeat("a", 33)),      // app > 32B
		oscRec("state=working", "id=a/b/c/d/e/f/g/h/i"),              // depth 9 > 8
		oscRec("state=working", "id=a//b"),                           // empty segment
		oscRec("state=working", "id=/leading"),                       // leading slash
		oscRec("state=working", "id="+strings.Repeat("x", 33)),       // segment > 32B
		oscRec("state=working", "id="+strings.Repeat("a/", 64)+"bb"), // id > 128B
		oscRec("state=working", "msg=not valid base64!!"),            // invalid base64 msg
		oscRec("state=working", "msg="+b64(strings.Repeat("a", 2049))),
		oscRec("state=working", "title="+strings.Repeat("t", 257)),
		oscRec("state=working", "malformed_without_equals"),
		"\x1b]7501;state=working:extra=" + strings.Repeat("x", maxOSC7501Seq) + "\x1b\\", // > 4096B
	}
	for i, seq := range malformed {
		s.Feed([]byte(seq))
		st := s.ProgramStatus()
		if st.State != "working" || st.App != "codex" || st.Title != "Build app" || st.Progress != 25 {
			t.Fatalf("case %d corrupted baseline record: got %+v", i, st)
		}
	}
}

func TestOSC7501HierarchyCascadingClearAndRollup(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte(oscRec("state=idle", "app=claude-code")))
	s.Feed([]byte(oscRec("state=done", "id=task1")))
	if st := s.ProgramStatus(); st.State != "done" || st.ID != "task1" || st.App != "claude-code" {
		t.Fatalf("done should outrank idle and inherit app: %+v", st)
	}
	s.Feed([]byte(oscRec("state=working", "id=task1/sub", "progress=30")))
	if st := s.ProgramStatus(); st.State != "working" || st.ID != "task1/sub" || st.App != "claude-code" {
		t.Fatalf("working should outrank done: %+v", st)
	}
	s.Feed([]byte(oscRec("state=error", "id=task2")))
	if st := s.ProgramStatus(); st.State != "error" || st.ID != "task2" {
		t.Fatalf("error should outrank working: %+v", st)
	}
	s.Feed([]byte(oscRec("state=blocked", "kind=question", "id=task1/sub/deep", "progress=60")))
	if st := s.ProgramStatus(); st.State != "blocked" || st.ID != "task1/sub/deep" || st.Kind != "question" {
		t.Fatalf("blocked should outrank error: %+v", st)
	}

	// Cascading clear on task1 removes task1, task1/sub, and task1/sub/deep.
	s.Feed([]byte(oscRec("state=clear", "id=task1")))
	all := s.ProgramStatuses()
	if len(all) != 2 || all[0].ID != "" || all[1].ID != "task2" {
		t.Fatalf("cascading clear left unexpected records: %+v", all)
	}
	if st := s.ProgramStatus(); st.State != "error" || st.ID != "task2" {
		t.Fatalf("after clearing task1, error should be top rollup: %+v", st)
	}

	// Clearing root clears all remaining records.
	s.Feed([]byte(oscRec("state=clear")))
	if st := s.ProgramStatus(); st.Said() || len(s.ProgramStatuses()) != 0 {
		t.Fatalf("root clear left records: status=%+v all=%+v", st, s.ProgramStatuses())
	}
}

func TestProgressCombinesOSC94AndOSC7501(t *testing.T) {
	s, _ := newBareTestSession(t)
	if st, pct := s.Progress(); st != ProgressHidden || pct != -1 {
		t.Fatalf("initial Progress = (%d, %d), want (0, -1)", st, pct)
	}
	s.Feed([]byte("\x1b]9;4;1;65\x1b\\"))
	if st, pct := s.Progress(); st != ProgressNormal || pct != 65 {
		t.Fatalf("normal Progress = (%d, %d), want (1, 65)", st, pct)
	}
	s.Feed([]byte("\x1b]9;4;2;30\a"))
	if st, pct := s.Progress(); st != ProgressError || pct != 30 {
		t.Fatalf("error Progress = (%d, %d), want (2, 30)", st, pct)
	}
	s.Feed([]byte("\x1b]9;4;3;0\x1b\\"))
	if st, pct := s.Progress(); st != ProgressIndeterminate || pct != -1 {
		t.Fatalf("indeterminate Progress = (%d, %d), want (3, -1)", st, pct)
	}
	s.Feed([]byte("\x1b]9;4;4;80\x1b\\"))
	if st, pct := s.Progress(); st != ProgressPaused || pct != 80 {
		t.Fatalf("paused Progress = (%d, %d), want (4, 80)", st, pct)
	}
	s.Feed([]byte("\x1b]9;4;0\x1b\\"))
	if st, pct := s.Progress(); st != ProgressHidden || pct != -1 {
		t.Fatalf("cleared Progress = (%d, %d), want (0, -1)", st, pct)
	}

	// OSC 7501 progress integrates cleanly.
	s.Feed([]byte(oscRec("state=working", "app=codex", "progress=42")))
	if st, pct := s.Progress(); st != ProgressNormal || pct != 42 {
		t.Fatalf("OSC 7501 working Progress = (%d, %d), want (1, 42)", st, pct)
	}
	s.Feed([]byte(oscRec("state=blocked", "app=codex", "kind=permission", "progress=40")))
	if st, pct := s.Progress(); st != ProgressPaused || pct != 40 {
		t.Fatalf("OSC 7501 blocked Progress = (%d, %d), want (4, 40)", st, pct)
	}
	s.Feed([]byte(oscRec("state=done", "app=codex")))
	if st, pct := s.Progress(); st != ProgressHidden || pct != -1 {
		t.Fatalf("OSC 7501 done Progress = (%d, %d), want (0, -1)", st, pct)
	}
}

func TestDesktopNotificationsOSC9OSC777OSC99(t *testing.T) {
	s, _ := newBareTestSession(t)
	type note struct {
		title, body string
		urgency     int
	}
	var mu sync.Mutex
	var got []note
	s.SetOnNotify(func(title, body string, urgency int) {
		mu.Lock()
		got = append(got, note{title: title, body: body, urgency: urgency})
		mu.Unlock()
	})

	// Standalone OSC 9 emits once; OSC 9;4 (progress) and OSC 9;9 (cwd) do not emit.
	s.Feed([]byte("\x1b]9;Build passed\x1b\\\x1b]9;4;1;50\x1b\\\x1b]9;9;/tmp\x1b\\"))
	// OSC 777;notify emits once.
	s.Feed([]byte("\x1b]777;notify;Deploy;Production OK\a"))
	// Direct terminal feed exercises wired terminal.Options.OnNotify too.
	s.InitTerm().Feed([]byte("\x1b]777;notify;Direct;FromTerm\x1b\\"))
	// OSC 99 single-shot.
	s.Feed([]byte("\x1b]99;;Quick alert\x1b\\"))
	// OSC 99 multi-chunk with base64 title/body + critical urgency.
	s.Feed([]byte("\x1b]99;i=job1:d=0:p=title:u=2:e=1;" + b64("Agent Blocked") + "\x1b\\"))
	s.Feed([]byte("\x1b]99;i=job1:d=0:p=body;Approve \x1b\\"))
	s.Feed([]byte("\x1b]99;i=job1:d=1:p=body:e=1;" + b64("rm -rf /tmp/test") + "\x1b\\"))
	// OSC 99 query & closed unfinished chunks must not emit.
	s.Feed([]byte("\x1b]99;p=?;query\x1b\\"))
	s.Feed([]byte("\x1b]99;i=drop:d=0:p=title;Never shown\x1b\\\x1b]99;i=drop:p=close;\x1b\\"))

	mu.Lock()
	defer mu.Unlock()
	want := []note{
		{title: "", body: "Build passed", urgency: NotifyUrgencyNormal},
		{title: "Deploy", body: "Production OK", urgency: NotifyUrgencyNormal},
		{title: "Direct", body: "FromTerm", urgency: NotifyUrgencyNormal},
		{title: "Quick alert", body: "", urgency: NotifyUrgencyNormal},
		{title: "Agent Blocked", body: "Approve rm -rf /tmp/test", urgency: NotifyUrgencyCritical},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d notifications %+v, want %d %+v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("notification[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestOutputWithoutATerminatorDoesNotSwallowTheNextRecord(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte("\x1b]9;" + strings.Repeat("x", maxStatusSeq+10)))
	s.Feed([]byte(oscRec("state=working", "app=pi")))
	if st := s.ProgramStatus(); st.State != "working" {
		t.Fatalf("a runaway sequence muted the record after it: %+v", st)
	}
}

func TestTheWordsGoWithTheProgram(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte(oscRec("state=working", "app=codex", "msg="+b64("thinking"))))
	s.clearStatus()
	if st := s.ProgramStatus(); st.Said() {
		t.Fatalf("a pane back at its shell still lists an agent: %+v", st)
	}
}

func TestOscProgressDoesNotClobberNotification(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte(oscRec("state=working", "app=codex")))
	s.Feed([]byte("\x1b]9;pong\x1b\\"))
	s.Feed([]byte("\x1b]9;4;3;0\x1b\\"))
	if got := s.OscProgress(); got != "4;3;0" {
		t.Fatalf("OscProgress = %q, want 4;3;0", got)
	}
	s.Feed([]byte(oscRec("state=idle", "app=codex")))
	if st := s.ProgramStatus(); st.State != "done" || st.Msg != "pong" {
		t.Fatalf("progress sequence clobbered notification: %+v", st)
	}
	s.Feed([]byte("\x1b]9;4;0;0\a"))
	if got := s.OscProgress(); got != "4;0;0" {
		t.Fatalf("OscProgress after clear = %q, want 4;0;0", got)
	}
	s.clearStatus()
	if got := s.OscProgress(); got != "" {
		t.Fatalf("OscProgress after exit = %q, want empty", got)
	}
}

func TestPromptMarksCutAfterLastCommandAndClearOnReturn(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte("old: allow command?\r\n\x1b]133;A\aPS> codex\r\n\x1b]133;B\a\x1b]133;C\a\x1b]9;4;3;0\aWorking now\r\n"))
	snap := s.PromptSnapshot(24)
	if !snap.HasMarks || !snap.InCommand {
		t.Fatalf("PromptSnapshot marks = %+v, want HasMarks && InCommand", snap)
	}
	if strings.Contains(snap.AfterLast, "old: allow command?") {
		t.Fatalf("AfterLast leaked pre-command scrollback: %q", snap.AfterLast)
	}
	if !strings.Contains(snap.AfterLast, "Working now") {
		t.Fatalf("AfterLast dropped running command output: %q", snap.AfterLast)
	}

	s.Feed([]byte("\x1b]133;D;0\a\x1b]133;A\aPS> \x1b]133;B\a"))
	snap = s.PromptSnapshot(24)
	if !snap.HasMarks || snap.InCommand {
		t.Fatalf("PromptSnapshot after D/A = %+v, want !InCommand", snap)
	}
	if strings.Contains(snap.AfterLast, "Working now") {
		t.Fatalf("AfterLast leaked exited command output: %q", snap.AfterLast)
	}
	if got := s.OscProgress(); got != "" {
		t.Fatalf("OscProgress leaked past command exit: %q", got)
	}
}

func TestPromptReturnClearsStaleProgramStatus(t *testing.T) {
	s, _ := newBareTestSession(t)
	s.Feed([]byte("\x1b]133;A\a$ \x1b]133;B\a\x1b]133;C\a"))
	s.Feed([]byte("\x1b[?1049h" + oscRec("state=working", "app=codex")))
	// Inner prompt marks emitted while alt-screen is still active must not wipe status.
	s.markPrompt("A")
	if st := s.ProgramStatus(); !st.Said() || st.App != "codex" {
		t.Fatalf("alt-screen inner prompt mark wiped active status: %+v", st)
	}
	s.Feed([]byte("\x1b[?1049l\x1b]133;D;130\a\x1b]133;A\a"))
	if st := s.ProgramStatus(); st.Said() || st.App != "" || st.Progress != -1 {
		t.Fatalf("prompt return kept dead agent after Ctrl+C: %+v", st)
	}
}

func TestPromptReturnResetsLeakedMouseAndFocusModes(t *testing.T) {
	s, mock := newBareTestSession(t)
	term := s.InitTerm()
	tt := ui.NewTester(func(c *ui.Context) {
		terminal.View(c, term).Fill().AutoFocus()
	}, 400, 200)
	tt.Frame()

	s.Feed([]byte("\x1b]133;A\aPS> \x1b]133;B\a\x1b]133;C\a" +
		"\x1b[?1003h\x1b[?1006h\x1b[?1004h\x1b[?2026h\x1b[?1h\x1b[?25l" +
		"\x1b[>1u\x1b[>4;2m\x1b]22;pointer\x1b\\tui running\r\n"))
	tt.Frame()

	s.Feed([]byte("\x1b]133;D;1\a\x1b]133;A\aPS> "))
	tt.Frame()
	mock.mu.Lock()
	mock.written.Reset()
	mock.mu.Unlock()

	tt.Move(40, 20)
	time.Sleep(30 * time.Millisecond)
	mock.mu.Lock()
	got := mock.written.String()
	mock.mu.Unlock()
	if got != "" {
		t.Fatalf("mouse move after prompt return sent %q, want empty", got)
	}
}

func TestAltScreenExitResetsLeakedMouseAndFocusModes(t *testing.T) {
	s, mock := newBareTestSession(t)
	s.raw = true
	term := s.InitTerm()
	tt := ui.NewTester(func(c *ui.Context) {
		terminal.View(c, term).Fill().AutoFocus()
	}, 400, 200)
	tt.Frame()

	s.Feed([]byte("\x1b[?1049h\x1b[?1003h\x1b[?1006h\x1b[?1004hTUI"))
	tt.Frame()
	s.Feed([]byte("\x1b[?1049l$ "))
	tt.Frame()
	mock.mu.Lock()
	mock.written.Reset()
	mock.mu.Unlock()

	tt.Move(40, 20)
	time.Sleep(30 * time.Millisecond)
	mock.mu.Lock()
	got := mock.written.String()
	mock.mu.Unlock()
	if got != "" {
		t.Fatalf("mouse move after ?1049l sent %q, want empty", got)
	}
}

func TestResetInputClearsStuckAltScreenAndModes(t *testing.T) {
	s, mock := newBareTestSession(t)
	term := s.InitTerm()
	tt := ui.NewTester(func(c *ui.Context) {
		terminal.View(c, term).Fill().AutoFocus()
	}, 400, 200)
	s.Feed([]byte("prompt> hello world\r\n"))
	tt.Frame()

	s.Feed([]byte("\x1b[?1049h\x1b[?1003h\x1b[?1006h\x1b[?1004h\x1b[>1ustuck"))
	tt.Frame()
	if !s.Alt() {
		t.Fatal("expected alt active before ResetInput")
	}
	tt.Press(20, 10)
	time.Sleep(20 * time.Millisecond)
	mock.mu.Lock()
	mock.written.Reset()
	mock.mu.Unlock()

	s.ResetInput()
	tt.Frame()
	time.Sleep(20 * time.Millisecond)
	mock.mu.Lock()
	mock.written.Reset()
	mock.mu.Unlock()

	if s.Alt() {
		t.Fatal("alt remained active after ResetInput")
	}
	if strings.Contains(term.Text(), "stuck") {
		t.Fatalf("alt-screen content survived ResetInput: %q", term.Text())
	}

	tt.Move(60, 10)
	tt.Release(60, 10)
	time.Sleep(30 * time.Millisecond)
	mock.mu.Lock()
	got := mock.written.String()
	mock.mu.Unlock()
	if got != "" {
		t.Fatalf("pointer after ResetInput sent %q, want empty", got)
	}
}
