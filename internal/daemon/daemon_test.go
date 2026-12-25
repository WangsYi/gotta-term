package daemon

import (
	"context"
	"encoding/base64"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func echoExitCmd(text string, code int) []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd.exe", "/d", "/c", "echo " + text + " & exit /b " + itoa(code)}
	}
	return []string{"sh", "-c", "printf '%s\\n' '" + text + "'; exit " + itoa(code)}
}

func stayOpenCmd(marker string) []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd.exe", "/d", "/k", "echo " + marker}
	}
	return []string{"sh", "-c", "printf '%s\\n' '" + marker + "'; exec cat"}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func TestRingBufferAndScreenBuffer(t *testing.T) {
	rb := NewRingBuffer(16)
	rb.Write([]byte("0123456789"))
	rb.Write([]byte("abcdefghij")) // total 20 -> retains last 16: "456789abcdefghij"
	if got := string(rb.Snapshot()); got != "456789abcdefghij" {
		t.Fatalf("ring snapshot = %q, want %q", got, "456789abcdefghij")
	}

	sb := NewScreenBuffer()
	sb.Write([]byte("\x1b]0;my-title\x07\x1b[32mline1\x1b[0m\r\nline2\r\nline3\r\n\r\n"))
	if got := sb.Capture(0, true); got != "line1\nline2\nline3" {
		t.Fatalf("trimmed capture = %q", got)
	}
	if got := sb.Capture(2, true); got != "line2\nline3" {
		t.Fatalf("tail(2) capture = %q", got)
	}
}

func TestOSC7501ParsingAndProbe(t *testing.T) {
	var (
		probed bool
		gotSt  ProgramStatus
		gotCwd string
		gotTit string
	)
	now := time.Unix(1795543200, 0)
	sc := newOSCScanner(oscCallbacks{
		now:      func() time.Time { return now },
		onProbe:  func() { probed = true },
		onStatus: func(st ProgramStatus) { gotSt = st },
		onCwd:    func(cwd string) { gotCwd = cwd },
		onTitle:  func(title string) { gotTit = title },
	})
	sc.Feed([]byte("\x1b]7501;?\x1b\\"))
	if !probed {
		t.Fatal("expected OSC 7501 probe callback")
	}
	msgB64 := base64.StdEncoding.EncodeToString([]byte("Approve git push?"))
	// Split across chunks to verify incremental state machine.
	payload := "\x1b]7501;state=blocked:app=codex:kind=permission:msg=" + msgB64 + ":progress=50\x07"
	sc.Feed([]byte(payload[:15]))
	sc.Feed([]byte(payload[15:]))
	if gotSt.State != "blocked" || gotSt.App != "codex" || gotSt.Kind != "permission" || gotSt.Msg != "Approve git push?" || gotSt.Progress != 50 {
		t.Fatalf("unexpected 7501 status: %+v", gotSt)
	}

	// Child subagent records (id=agent/2) must NOT overwrite pane status.
	sc.Feed([]byte("\x1b]7501;state=error:id=agent/2\x07"))
	if gotSt.State != "blocked" {
		t.Fatalf("child id overwrote status: %+v", gotSt)
	}

	sc.Feed([]byte("\x1b]0;codex - work\x1b\\\x1b]7;file:///C:/work/repo\x07"))
	if gotTit != "codex - work" {
		t.Fatalf("title = %q", gotTit)
	}
	if gotCwd != "C:/work/repo" {
		t.Fatalf("cwd = %q", gotCwd)
	}

	sc.Feed([]byte("\x1b]7501;state=clear\x07"))
	if gotSt.State != "" || gotSt.Progress != -1 {
		t.Fatalf("clear did not reset status: %+v", gotSt)
	}
}

func TestOSC7577SigningVerificationAndPersistence(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1795543200, 0)
	token := "deadbeef0123456789abcdef0123456789abcdef01234567"

	var lastResume *ResumeInfo
	calls := 0
	sc := newOSCScanner(oscCallbacks{
		token: token,
		now:   func() time.Time { return now },
		onResume: func(spec *ResumeInfo) {
			calls++
			lastResume = spec
		},
	})

	validSeq := SignOSC7577Report(74877, now, []string{"claude", "--resume", "abc"}, `E:\work\repo`, token)
	sc.Feed([]byte(validSeq))
	if calls != 1 || lastResume == nil {
		t.Fatalf("expected valid 7577 callback, calls=%d resume=%v", calls, lastResume)
	}
	if len(lastResume.Argv) != 3 || lastResume.Argv[0] != "claude" || lastResume.Cwd != `E:\work\repo` {
		t.Fatalf("unexpected parsed resume: %+v", lastResume)
	}

	// Verify persistence omits any token and reloads cleanly.
	store := loadResumeStore(dir)
	cp := *lastResume
	cp.ID = "p-1"
	cp.PaneID = "p-1"
	cp.SessionID = "default"
	store.Set(cp)
	rawBytes, err := os.ReadFile(filepath.Join(dir, resumeFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawBytes), token) {
		t.Fatal("resume.json leaked secret OSC7577_TOKEN")
	}
	reloaded := loadResumeStore(dir)
	if got, ok := reloaded.Get("p-1"); !ok || len(got.Argv) != 3 {
		t.Fatalf("reloaded resume missing: ok=%v got=%+v", ok, got)
	}

	// Security checks: forged MAC, stale timestamp, oversized, control chars must reject.
	badCases := []string{
		strings.Replace(validSeq, ":mac=", ":pid=99:mac=", 1),
		strings.ToUpper(validSeq),
		SignOSC7577Report(1, now.Add(-120*time.Second), []string{"claude"}, "", token),
		SignOSC7577Report(1, now, []string{"claude\nrm"}, "", token),
		"\x1b]7577;" + strings.Repeat("a", maxOSC7577Bytes+10) + ":mac=" + strings.Repeat("0", 64) + "\x1b\\",
	}
	beforeCalls := calls
	for i, bad := range badCases {
		sc.Feed([]byte(bad))
		if calls != beforeCalls {
			t.Fatalf("bad case %d unexpectedly accepted", i)
		}
	}

	// Clear sequence wipes stored spec.
	sc.Feed([]byte(SignOSC7577Clear(token)))
	if calls != beforeCalls+1 || lastResume != nil {
		t.Fatalf("expected clear=1 callback, calls=%d resume=%+v", calls, lastResume)
	}
}

func TestDaemonLifecycleDetachReattachWaitCapture(t *testing.T) {
	dir := t.TempDir()
	srv, err := NewServer(Options{StateDir: dir, Host: "local", Version: "0.1.15-test"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	cli, err := DialStateDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	info, err := cli.ServerInfo(ctx)
	if err != nil || info.Host != "local" {
		t.Fatalf("server info: %+v err=%v", info, err)
	}

	// 1. Wait + Capture + KeepOpen by label.
	exiting, err := cli.CreatePane(ctx, CreatePaneRequest{
		Label:    "tests",
		Command:  echoExitCmd("DONE_CODE_7", 7),
		KeepOpen: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	wres, err := cli.Wait(ctx, WaitRequest{Target: "tests"})
	if err != nil {
		t.Fatal(err)
	}
	if wres.PaneID != exiting.ID || wres.ExitCode != 7 {
		t.Fatalf("wait result = %+v, want exit 7", wres)
	}
	capRes, err := cli.Capture(ctx, CaptureRequest{Target: "tests", Trim: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(capRes.Text, "DONE_CODE_7") {
		t.Fatalf("capture missing output: %q", capRes.Text)
	}

	// 2. Detach (AttachStream.Close) must NOT kill daemon PTY.
	live, err := cli.CreatePane(ctx, CreatePaneRequest{
		Label:   "worker",
		Command: stayOpenCmd("HELLO_PERSIST"),
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, _ := cli.Capture(ctx, CaptureRequest{Target: "worker", Trim: true})
		if c != nil && strings.Contains(c.Text, "HELLO_PERSIST") {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	st, _, err := cli.Attach(ctx, "worker", 100, 30, true)
	if err != nil {
		t.Fatal(err)
	}
	// Detach immediately.
	_ = st.Close()

	insp, err := cli.InspectPane(ctx, live.ID)
	if err != nil || !insp.Running {
		t.Fatalf("pane died on AttachStream.Close: insp=%+v err=%v", insp, err)
	}

	// Send input while detached, then reattach with replay.
	if err := cli.Send(ctx, SendRequest{Target: "worker", Text: "echo REATTACH_OK", Enter: true}); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, _ := cli.Capture(ctx, CaptureRequest{Target: "worker", Trim: true})
		if c != nil && strings.Contains(c.Text, "REATTACH_OK") {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	st2, _, err := cli.Attach(ctx, "worker", 100, 30, true)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 8192)
	_ = st2.Resize(90, 28, 720, 448)
	n, rerr := st2.Read(buf)
	if rerr != nil && rerr != io.EOF {
		t.Fatal(rerr)
	}
	if !strings.Contains(string(buf[:n]), "HELLO_PERSIST") {
		t.Fatalf("reattach replay missing initial marker: %q", string(buf[:n]))
	}
	_ = st2.Close()

	// 3. Events + UIAction delivery.
	evCh, err := cli.SubscribeEvents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.EmitUIAction(ctx, UIAction{
		Kind:         "split",
		SourcePaneID: exiting.ID,
		PaneID:       live.ID,
		SplitDir:     "right",
		Focus:        true,
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-evCh:
		if ev.Type != "ui.action" || ev.Action == nil || ev.Action.SplitDir != "right" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ui.action event")
	}

	// Explicit KillPane ends it.
	if err := cli.KillPane(ctx, "worker"); err != nil {
		t.Fatal(err)
	}
}

func TestDaemonResumeRestoreEndToEnd(t *testing.T) {
	dir := t.TempDir()
	pol := DefaultResumePolicy()
	pol.Programs["cmd"] = ProgramResumeRule{Enabled: true}
	pol.Programs["sh"] = ProgramResumeRule{Enabled: true}
	srv, err := NewServer(Options{StateDir: dir, Host: "local", ResumePolicy: &pol})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	srv.resumes.Set(ResumeInfo{
		ID:         "p-old",
		SessionID:  "default",
		PaneID:     "p-old",
		Label:      "resumed-job",
		PID:        1234,
		Time:       time.Now().Unix(),
		Argv:       echoExitCmd("RESUMED_OK", 0),
		VerifiedAt: time.Now().UTC(),
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cli, err := DialStateDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	panes, err := cli.RestoreResumes(ctx, RestoreResumeRequest{All: true})
	if err != nil || len(panes) != 1 {
		t.Fatalf("RestoreResumes = %+v err=%v", panes, err)
	}
	res, err := cli.Wait(ctx, WaitRequest{Target: panes[0].ID})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("resumed wait = %+v err=%v", res, err)
	}
	capRes, err := cli.Capture(ctx, CaptureRequest{Target: panes[0].ID, Trim: true})
	if err != nil || !strings.Contains(capRes.Text, "RESUMED_OK") {
		t.Fatalf("resumed capture = %+v err=%v", capRes, err)
	}
}

func TestKillPaneClearsResumeAndRestoreDeduplicates(t *testing.T) {
	dir := t.TempDir()
	pol := DefaultResumePolicy()
	pol.Programs["cmd"] = ProgramResumeRule{Enabled: true}
	pol.Programs["sh"] = ProgramResumeRule{Enabled: true}
	srv, err := NewServer(Options{StateDir: dir, Host: "local", ResumePolicy: &pol})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cli, err := DialStateDir(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	cmd := []string{"cmd.exe", "/c", "ping -n 30 127.0.0.1 >nul"}
	if runtime.GOOS != "windows" {
		cmd = []string{"sh", "-c", "sleep 30"}
	}
	p, err := cli.CreatePane(ctx, CreatePaneRequest{Label: "bg-pi", Command: cmd})
	if err != nil {
		t.Fatal(err)
	}
	srv.resumes.Set(ResumeInfo{
		ID:         p.ID,
		SessionID:  p.SessionID,
		PaneID:     p.ID,
		Label:      "bg-pi",
		PID:        p.PID,
		Time:       time.Now().Unix(),
		Argv:       []string{"pi", "--session", "sess-kill-test"},
		Cwd:        dir,
		VerifiedAt: time.Now().UTC(),
	})

	if err := cli.KillPane(ctx, p.ID); err != nil {
		t.Fatalf("KillPane: %v", err)
	}
	reloaded := loadResumeStore(dir)
	if _, ok := reloaded.Get(p.ID); ok {
		t.Fatalf("KillPane left resume entry %q persisted on disk", p.ID)
	}

	// Duplicate (cwd, argv) records must restore only one pane and clear both.
	argv := echoExitCmd("DEDUP_OK", 0)
	srv.resumes.Set(ResumeInfo{
		ID: "dup-1", SessionID: "default", PaneID: "dup-1", Label: "pi",
		Argv: argv, Cwd: dir, VerifiedAt: time.Now().UTC(),
	})
	srv.resumes.Set(ResumeInfo{
		ID: "dup-2", SessionID: "default", PaneID: "dup-2", Label: "pi",
		Argv: argv, Cwd: strings.ToUpper(dir), VerifiedAt: time.Now().UTC(),
	})
	panes, err := cli.RestoreResumes(ctx, RestoreResumeRequest{All: true})
	if err != nil {
		t.Fatalf("RestoreResumes: %v", err)
	}
	if len(panes) != 1 {
		t.Fatalf("RestoreResumes spawned %d panes for duplicate records, want 1", len(panes))
	}
	if rem := loadResumeStore(dir).List(); len(rem) != 0 {
		t.Fatalf("expected all duplicate resume records cleared, remaining=%+v", rem)
	}
}

func TestEnsureLocalSpawnsDetachedDaemon(t *testing.T) {
	dir := t.TempDir()
	binName := "gotta-daemon"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	build := exec.Command("go", "build", "-o", binPath, "../../cmd/gotta-daemon")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build gotta-daemon: %v\n%s", err, out)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	cli, err := EnsureLocal(ctx, EnsureOpts{StateDir: dir, Bin: binPath})
	if err != nil {
		t.Fatal(err)
	}
	info, err := cli.ServerInfo(ctx)
	if err != nil || info.PID <= 0 {
		_ = cli.Shutdown(ctx)
		_ = cli.Close()
		t.Fatalf("ServerInfo = %+v err=%v", info, err)
	}
	p, err := cli.CreatePane(ctx, CreatePaneRequest{
		Label:   "detached-smoke",
		Command: echoExitCmd("DAEMON_SPAWN_OK", 0),
	})
	if err != nil {
		_ = cli.Shutdown(ctx)
		_ = cli.Close()
		t.Fatal(err)
	}
	wres, err := cli.Wait(ctx, WaitRequest{Target: p.ID})
	if err != nil || wres.ExitCode != 0 {
		_ = cli.Shutdown(ctx)
		_ = cli.Close()
		t.Fatalf("Wait = %+v err=%v", wres, err)
	}
	capRes, err := cli.Capture(ctx, CaptureRequest{Target: p.ID, Trim: true})
	if err != nil || !strings.Contains(capRes.Text, "DAEMON_SPAWN_OK") {
		_ = cli.Shutdown(ctx)
		_ = cli.Close()
		t.Fatalf("Capture = %+v err=%v", capRes, err)
	}

	if err := cli.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	_ = cli.Close()
}

func TestStartDirFallbackOnInvalidPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	valid := t.TempDir()
	if got := startDir(valid); got != valid {
		t.Fatalf("startDir(valid) = %q, want %q", got, valid)
	}
	if got := startDir("/home/wangs"); got != home {
		t.Fatalf("startDir(/home/wangs) = %q, want home %q", got, home)
	}
	if got := startDir(filepath.Join(valid, "missing-dir")); got != home {
		t.Fatalf("startDir(missing) = %q, want home %q", got, home)
	}
	if runtime.GOOS == "windows" && len(valid) >= 3 && valid[1] == ':' {
		drive := strings.ToLower(valid[:1])
		rest := filepath.ToSlash(valid[2:])
		mnt := "/mnt/" + drive + rest
		if got := startDir(mnt); !strings.EqualFold(got, valid) {
			t.Fatalf("startDir(%q) = %q, want %q", mnt, got, valid)
		}
	}
}

func TestPaneRevisionAndEpochFencing(t *testing.T) {
	srv, err := NewServer(Options{StateDir: t.TempDir(), Host: "test"})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	if srv.Epoch() == 0 {
		t.Fatalf("expected non-zero server epoch")
	}
	info1 := srv.serverInfo()
	if info1.Epoch != srv.Epoch() {
		t.Fatalf("ServerInfo epoch = %d, want %d", info1.Epoch, srv.Epoch())
	}

	p, err := srv.createPane(CreatePaneRequest{
		Label:   "fence-1",
		Command: stayOpenCmd("fence"),
	})
	if err != nil {
		t.Fatalf("createPane: %v", err)
	}
	if p.Epoch != srv.Epoch() || p.Revision == 0 {
		t.Fatalf("created pane missing fencing fields: epoch=%d rev=%d", p.Epoch, p.Revision)
	}

	p2, err := srv.renamePane(RenameRequest{Target: p.ID, Label: "fence-2"})
	if err != nil {
		t.Fatalf("renamePane: %v", err)
	}
	if !p2.IsNewerThan(*p) {
		t.Fatalf("expected renamed pane (%d/%d) newer than created (%d/%d)", p2.Epoch, p2.Revision, p.Epoch, p.Revision)
	}
	if p.IsNewerThan(*p2) {
		t.Fatalf("stale pane must not be newer than updated pane")
	}

	// Higher epoch always wins even with smaller revision.
	future := PaneInfo{Epoch: p2.Epoch + 1, Revision: 1}
	if !future.IsNewerThan(*p2) {
		t.Fatalf("higher epoch must beat lower epoch")
	}
}
