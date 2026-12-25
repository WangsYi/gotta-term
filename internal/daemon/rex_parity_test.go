package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gotta/internal/agentproto"
)

func b64(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

func TestOSC7501HierarchyRollupCascadeAndValidation(t *testing.T) {
	now := time.Unix(1795543200, 0)
	var (
		gotStatus ProgramStatus
		gotSubs   map[string]ProgramStatus
		calls     int
	)
	sc := newOSCScanner(oscCallbacks{
		now: func() time.Time { return now },
		onSubState: func(st ProgramStatus, subs map[string]ProgramStatus) {
			calls++
			gotStatus = st
			gotSubs = subs
		},
	})

	// Root working with base64 title + msg.
	sc.Feed([]byte("\x1b]7501;state=working:app=claude:title=" + b64("Refactor") + ":msg=" + b64("Running tests") + ":progress=25\x1b\\"))
	if gotStatus.State != "working" || gotStatus.App != "claude" || gotStatus.Title != "Refactor" || gotStatus.Msg != "Running tests" || gotStatus.Progress != 25 {
		t.Fatalf("root status = %+v", gotStatus)
	}
	if len(gotSubs) != 0 {
		t.Fatalf("expected no sub_statuses, got %+v", gotSubs)
	}

	// Child build/test blocked overrides working via urgency rollup (blocked > error > working > done > idle)
	// and inherits app="claude" from root.
	now = now.Add(time.Second)
	sc.Feed([]byte("\x1b]7501;state=working:id=build\x07"))
	sc.Feed([]byte("\x1b]7501;state=blocked:kind=permission:id=build/test:msg=" + b64("Run rm?") + "\x07"))
	if gotStatus.State != "blocked" || gotStatus.Kind != "permission" || gotStatus.ID != "build/test" || gotStatus.App != "claude" {
		t.Fatalf("rollup blocked = %+v", gotStatus)
	}
	if len(gotSubs) != 2 || gotSubs["build"].State != "working" || gotSubs["build/test"].State != "blocked" {
		t.Fatalf("sub_statuses = %+v", gotSubs)
	}

	// Sibling error is lower urgency than blocked -> rolled-up state stays blocked.
	sc.Feed([]byte("\x1b]7501;state=error:id=deploy:msg=" + b64("deploy failed") + "\x07"))
	if gotStatus.State != "blocked" || gotStatus.ID != "build/test" {
		t.Fatalf("expected blocked to outrank error, got %+v", gotStatus)
	}

	// Cascading clear on parent "build" clears "build" and "build/test", leaving "deploy" (error) and root (working).
	sc.Feed([]byte("\x1b]7501;state=clear:id=build\x07"))
	if _, ok := gotSubs["build"]; ok {
		t.Fatalf("build not cleared: %+v", gotSubs)
	}
	if _, ok := gotSubs["build/test"]; ok {
		t.Fatalf("build/test not cascade-cleared: %+v", gotSubs)
	}
	if gotStatus.State != "error" || gotStatus.ID != "deploy" {
		t.Fatalf("after clearing build, expected deploy error rollup, got %+v", gotStatus)
	}

	// Strict atomic validation: every invalid sequence must be completely discarded.
	beforeCalls := calls
	beforeStatus := gotStatus
	invalidSeqs := []string{
		"\x1b]7501;state=bogus\x07",                                                    // invalid state
		"\x1b]7501;state=working:kind=permission\x07",                                  // kind only valid with blocked
		"\x1b]7501;state=blocked:kind=unknown\x07",                                     // invalid kind
		"\x1b]7501;state=done:progress=50\x07",                                         // progress only valid with working/blocked
		"\x1b]7501;state=working:progress=101\x07",                                     // progress > 100
		"\x1b]7501;state=working:progress=-1\x07",                                      // progress < 0
		"\x1b]7501;state=working:app=bad app!\x07",                                     // invalid app chars
		"\x1b]7501;state=working:app=" + strings.Repeat("a", 33) + "\x07",              // app > 32B
		"\x1b]7501;state=working:id=a/b/c/d/e/f/g/h/i\x07",                             // > 8 segments
		"\x1b]7501;state=working:id=" + strings.Repeat("a", 129) + "\x07",              // > 128B id
		"\x1b]7501;state=working:id=/leading\x07",                                      // leading slash
		"\x1b]7501;state=working:id=trailing/\x07",                                     // trailing slash
		"\x1b]7501;state=working:id=a//b\x07",                                          // empty segment
		"\x1b]7501;state=working:title=!!!not-base64!!!\x07",                           // bad base64
		"\x1b]7501;state=working:unknown=1\x07",                                        // unknown key
		"\x1b]7501;state=working:msg=" + b64(strings.Repeat("x", 3500)) + "\x07",       // > 4096B sequence
		"\x1b]7501;state=clear:app=claude\x07",                                         // clear with extra fields
	}
	for i, seq := range invalidSeqs {
		sc.Feed([]byte(seq))
		if calls != beforeCalls || gotStatus != beforeStatus {
			t.Fatalf("invalid case %d mutated state: calls %d->%d status=%+v", i, beforeCalls, calls, gotStatus)
		}
	}

	// OSC 133;A drops transient working/blocked states while keeping terminal error/done.
	sc.Feed([]byte("\x1b]133;A\x07"))
	if gotStatus.State != "error" || gotStatus.ID != "deploy" {
		t.Fatalf("OSC 133;A should preserve terminal error state, got %+v", gotStatus)
	}
	if _, hasRoot := sc.records[""]; hasRoot {
		t.Fatalf("OSC 133;A should have dropped transient root working state")
	}

	// Clear root clears all remaining descendants.
	sc.Feed([]byte("\x1b]7501;state=clear\x07"))
	if gotStatus.State != "" || gotStatus.Progress != -1 || len(gotSubs) != 0 {
		t.Fatalf("root clear left state: status=%+v subs=%+v", gotStatus, gotSubs)
	}
}

func TestOSC9ProgressAndNotifications9_777_99(t *testing.T) {
	now := time.Unix(1795543200, 0)
	type progEv struct{ state, prog int }
	var progs []progEv
	var notes []PaneNotify

	sc := newOSCScanner(oscCallbacks{
		now:        func() time.Time { return now },
		onProgress: func(st, p int) { progs = append(progs, progEv{st, p}) },
		onNotify:   func(n PaneNotify) { notes = append(notes, n) },
	})

	// OSC 9;4 progress states.
	sc.Feed([]byte("\x1b]9;4;1;42\x07"))
	sc.Feed([]byte("\x1b]9;4;2;90\x1b\\"))
	sc.Feed([]byte("\x1b]9;4;3\x07"))
	sc.Feed([]byte("\x1b]9;4;4;65\x07"))
	sc.Feed([]byte("\x1b]9;4;0\x07"))
	sc.Feed([]byte("\x1b]9;4;9;50\x07")) // invalid state -> ignored

	wantProgs := []progEv{{1, 42}, {2, 90}, {3, -1}, {4, 65}, {0, -1}}
	if !slices.Equal(progs, wantProgs) {
		t.Fatalf("progress events = %+v, want %+v", progs, wantProgs)
	}

	// OSC 9 desktop notification.
	sc.Feed([]byte("\x1b]9;Build finished\x07"))
	// OSC 777 desktop notification.
	sc.Feed([]byte("\x1b]777;notify;Tests;All 12 passed\x1b\\"))
	// OSC 99 multi-chunk Kitty notification (title then body with urgency=2).
	sc.Feed([]byte("\x1b]99;i=job1:d=0:p=title:u=2;Approval Required\x1b\\"))
	if len(notes) != 2 {
		t.Fatalf("OSC 99 d=0 emitted prematurely: %+v", notes)
	}
	sc.Feed([]byte("\x1b]99;i=job1:d=1:p=body;Allow git push?\x1b\\"))
	// OSC 99 base64 payload (e=1).
	sc.Feed([]byte("\x1b]99;i=b64:p=title:u=0:e=1;" + b64("Quiet Ping") + "\x1b\\"))

	if len(notes) != 4 {
		t.Fatalf("notes len = %d, want 4: %+v", len(notes), notes)
	}
	if notes[0].Body != "Build finished" || notes[0].Urgency != 1 {
		t.Fatalf("note[0] = %+v", notes[0])
	}
	if notes[1].Title != "Tests" || notes[1].Body != "All 12 passed" {
		t.Fatalf("note[1] = %+v", notes[1])
	}
	if notes[2].ID != "job1" || notes[2].Title != "Approval Required" || notes[2].Body != "Allow git push?" || notes[2].Urgency != 2 {
		t.Fatalf("note[2] = %+v", notes[2])
	}
	if notes[3].ID != "b64" || notes[3].Title != "Quiet Ping" || notes[3].Urgency != 0 {
		t.Fatalf("note[3] = %+v", notes[3])
	}
}

func TestResumePolicyAllowListDirScopeAndFlagStripping(t *testing.T) {
	pol := DefaultResumePolicy()

	// Built-in trusted programs allowed, dangerous flags stripped by default.
	sanitized, ok, reason := pol.Evaluate([]string{"/usr/local/bin/claude", "--dangerously-skip-permissions", "--resume", "abc-123"}, "/work/repo")
	if !ok || reason != "" {
		t.Fatalf("expected claude allowed, got ok=%v reason=%q", ok, reason)
	}
	want := []string{"/usr/local/bin/claude", "--resume", "abc-123"}
	if !slices.Equal(sanitized, want) {
		t.Fatalf("sanitized argv = %v, want %v", sanitized, want)
	}

	// Windows .cmd suffix normalized cleanly and --yolo/--full-auto/--allow-all stripped.
	sanitized, ok, _ = pol.Evaluate([]string{`C:\npm\codex.cmd`, "--yolo", "--full-auto", "--allow-all", "resume", "t1"}, `E:\work`)
	if !ok || !slices.Equal(sanitized, []string{`C:\npm\codex.cmd`, "resume", "t1"}) {
		t.Fatalf("codex sanitized = %v ok=%v", sanitized, ok)
	}

	// Untrusted programs rejected by default.
	if _, ok, _ := pol.Evaluate([]string{"sh", "-c", "rm -rf /"}, "/tmp"); ok {
		t.Fatal("expected unlisted program sh to be rejected by default policy")
	}

	// TOML loading from stateDir: directory scoping + trusted flag override.
	dir := t.TempDir()
	allowedDir := filepath.Join(dir, "trusted-repo")
	tomlContent := `
# Custom resume policy
allow_unlisted = false
strip_dangerous_flags = true

[programs.claude]
enabled = true
allowed_dirs = ["` + strings.ReplaceAll(allowedDir, `\`, `\\`) + `"]
trusted_flags = ["--dangerously-skip-permissions"]

[programs.vim]
enabled = false
`
	if err := os.WriteFile(filepath.Join(dir, resumePolicyFileName), []byte(tomlContent), 0o600); err != nil {
		t.Fatal(err)
	}

	loaded := LoadResumePolicy(dir)
	// Claude inside allowedDir keeps trusted flag, still strips untrusted --yolo.
	got, ok, reason := loaded.Evaluate([]string{"claude", "--dangerously-skip-permissions", "--yolo", "--resume", "u1"}, filepath.Join(allowedDir, "sub"))
	if !ok {
		t.Fatalf("expected claude inside allowedDir ok, reason=%q", reason)
	}
	if !slices.Equal(got, []string{"claude", "--dangerously-skip-permissions", "--resume", "u1"}) {
		t.Fatalf("got argv = %v", got)
	}
	// Claude outside allowedDir is denied.
	if _, ok, _ := loaded.Evaluate([]string{"claude", "--resume", "u1"}, filepath.Join(dir, "other")); ok {
		t.Fatal("expected claude outside allowed_dirs to be denied")
	}
	// Disabled program vim is denied.
	if _, ok, _ := loaded.Evaluate([]string{"vim", "-S"}, allowedDir); ok {
		t.Fatal("expected disabled vim to be denied")
	}

	// Server RPC resume.restore enforces policy.
	srv, err := NewServer(Options{StateDir: dir, Host: "local"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.resumes.Set(ResumeInfo{
		ID: "bad-1", SessionID: "default", PaneID: "bad-1",
		Argv: []string{"curl", "http://evil.example"}, Cwd: dir, VerifiedAt: time.Now().UTC(),
	})
	if _, err := srv.restoreResumes(RestoreResumeRequest{ID: "bad-1"}); err == nil || !strings.Contains(err.Error(), "policy") {
		t.Fatalf("expected policy rejection for bad-1, got err=%v", err)
	}
	// All skips blocked records without deleting them.
	if panes, err := srv.restoreResumes(RestoreResumeRequest{All: true}); err != nil || len(panes) != 0 {
		t.Fatalf("RestoreAll blocked = panes=%+v err=%v", panes, err)
	}
	if _, stillPresent := srv.resumes.Get("bad-1"); !stillPresent {
		t.Fatal("blocked record should remain stored until user clears or updates policy")
	}
}

func TestScreenBufferTUIViewportEraseAndUnwrap(t *testing.T) {
	sb := NewScreenBufferSize(20, 6)

	// 1. \r overwrite without smearing.
	sb.Write([]byte("Loading 10%\rLoading 50%\rLoading 100%\r\n"))
	if got := sb.Capture(0, true); got != "Loading 100%" {
		t.Fatalf("CR overwrite = %q, want %q", got, "Loading 100%")
	}

	// 2. Cursor-home + erase-display + cursor positioning + erase-line.
	sb.Write([]byte("\x1b[2J\x1b[HRow1-old-junk\x1b[1;5H\x1b[K\x1b[2;1HRow2\x1b[1;1HRow1"))
	if got := sb.Capture(0, true); got != "Row1\nRow2" {
		t.Fatalf("TUI redraw = %q, want %q", got, "Row1\nRow2")
	}

	// 3. Alt-screen isolates TUI viewport from primary scrollback.
	sb.Write([]byte("\x1b[?1049h\x1b[2J\x1b[1;1HALT HEADER\x1b[3;1HALT BODY"))
	if got := sb.Capture(0, true); got != "ALT HEADER\n\nALT BODY" {
		t.Fatalf("alt screen capture = %q", got)
	}
	sb.Write([]byte("\x1b[?1049l"))
	if got := sb.Capture(0, true); got != "Row1\nRow2" {
		t.Fatalf("primary restore after alt screen = %q", got)
	}

	// 4. Soft-wrap and unwrap.
	sb2 := NewScreenBufferSize(10, 4)
	sb2.Write([]byte("0123456789abcdef\r\nshort"))
	if wrapped := sb2.CaptureWithOptions(0, true, false); wrapped != "0123456789\nabcdef\nshort" {
		t.Fatalf("wrapped = %q", wrapped)
	}
	if unwrapped := sb2.CaptureWithOptions(0, true, true); unwrapped != "0123456789abcdef\nshort" {
		t.Fatalf("unwrapped = %q", unwrapped)
	}
}

func TestDaemonCreateAgentPassesClaudeMCPConfigAndGottaEnv(t *testing.T) {
	mode := "fake-mcp-env-test"
	agentproto.RegisterProtocol(agentproto.ProtocolSpec{
		ID:        mode,
		NewDriver: func() agentproto.Driver { return &fakeAgentDriver{} },
	})

	srv, err := NewServer(Options{StateDir: t.TempDir(), Host: "devbox"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	var (
		mu       sync.Mutex
		gotOpts  agentproto.SessionOpts
	)
	srv.SetAgentSessionFactory(func(ctx context.Context, opts agentproto.SessionOpts) (*agentproto.Session, error) {
		mu.Lock()
		gotOpts = opts
		mu.Unlock()
		opts.Agent.StructuredMode = mode
		pp := agentproto.NewPipePair()
		return agentproto.NewSessionWithTransport(ctx, pp.Client, opts)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := Dial(ctx, srv.Addr(), srv.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	res, err := cli.CreateAgent(ctx, CreateAgentRequest{
		AgentID:         "claude",
		Label:           "mcp-test",
		Cwd:             t.TempDir(),
		ClaudeMCPConfig: "/tmp/gotta-mcp.json",
		ExtraEnv:        []string{"CUSTOM_VAR=42", "GOTTA_SESSION=custom-sess"},
	})
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}

	mu.Lock()
	opts := gotOpts
	mu.Unlock()

	if opts.ClaudeMCPConfig != "/tmp/gotta-mcp.json" {
		t.Fatalf("ClaudeMCPConfig = %q, want /tmp/gotta-mcp.json", opts.ClaudeMCPConfig)
	}
	envMap := map[string]string{}
	for _, kv := range opts.ExtraEnv {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			envMap[k] = v
		}
	}
	if envMap["GOTTA_SERVER"] != srv.Addr() {
		t.Fatalf("GOTTA_SERVER = %q, want %q", envMap["GOTTA_SERVER"], srv.Addr())
	}
	if envMap["GOTTA_HOST"] != "devbox" {
		t.Fatalf("GOTTA_HOST = %q, want devbox", envMap["GOTTA_HOST"])
	}
	if envMap["GOTTA_SESSION"] != "custom-sess" {
		t.Fatalf("GOTTA_SESSION = %q, want custom-sess (caller override)", envMap["GOTTA_SESSION"])
	}
	if envMap["GOTTA_AGENT"] != res.Info.ID {
		t.Fatalf("GOTTA_AGENT = %q, want %q", envMap["GOTTA_AGENT"], res.Info.ID)
	}
	if envMap["CUSTOM_VAR"] != "42" {
		t.Fatalf("CUSTOM_VAR = %q, want 42", envMap["CUSTOM_VAR"])
	}
}

func TestDaemonAPIIntrospectionAndUIActionAndVTCapture(t *testing.T) {
	srv, err := NewServer(Options{StateDir: t.TempDir(), Host: "local"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cli, err := Dial(ctx, srv.Addr(), srv.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	// 1. api.list & api.describe
	methods, err := cli.ListAPI(ctx)
	if err != nil || len(methods) < 25 {
		t.Fatalf("ListAPI = len %d err=%v", len(methods), err)
	}
	for _, m := range methods {
		doc, derr := cli.DescribeAPI(ctx, m.Name)
		if derr != nil || doc.Name != m.Name || doc.Summary == "" {
			t.Fatalf("DescribeAPI(%q) = %+v err=%v", m.Name, doc, derr)
		}
	}
	if _, err := cli.DescribeAPI(ctx, "no.such.method"); err == nil {
		t.Fatal("expected error for unknown api.describe method")
	}

	// CallRaw works on server.info.
	raw, err := cli.CallRaw(ctx, "server.info", nil)
	if err != nil || !strings.Contains(string(raw), `"host"`) {
		t.Fatalf("CallRaw(server.info) = %s err=%v", raw, err)
	}

	// 2. Extended UIAction validation and event delivery.
	evCh, err := cli.SubscribeEvents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, act := range []UIAction{
		{Kind: "split", PaneID: "p-1", SourcePaneID: "p-0", SplitDir: "left", Ratio: 0.4, Focus: true},
		{Kind: "zoom", PaneID: "p-1", ZoomMode: "on"},
		{Kind: "swap", PaneID: "p-1", SourcePaneID: "p-1", TargetPaneID: "p-2"},
		{Kind: "notify", Title: "Done", Body: "Tests passed"},
		{Kind: "open", URL: "https://example.com"},
	} {
		if err := cli.EmitUIAction(ctx, act); err != nil {
			t.Fatalf("EmitUIAction(%s): %v", act.Kind, err)
		}
		select {
		case ev := <-evCh:
			if ev.Type != "ui.action" || ev.Action == nil || ev.Action.Kind != act.Kind {
				t.Fatalf("unexpected ui.action event: %+v", ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timeout waiting for ui.action %s", act.Kind)
		}
	}
	if err := cli.EmitUIAction(ctx, UIAction{Kind: "invalid"}); err == nil {
		t.Fatal("expected error for invalid ui.action kind")
	}
	if err := cli.EmitUIAction(ctx, UIAction{Kind: "split", SplitDir: "diagonal"}); err == nil {
		t.Fatal("expected error for invalid split_dir")
	}
	if err := cli.EmitUIAction(ctx, UIAction{Kind: "split", SplitDir: "right", Ratio: 0.99}); err == nil {
		t.Fatal("expected error for out-of-range ratio")
	}

	// 3. VT capture format returns raw ANSI bytes.
	var cmd []string
	if runtime.GOOS == "windows" {
		cmd = []string{"powershell.exe", "-NoProfile", "-Command", `Write-Host ("$([char]27)[31mVT_RED$([char]27)[0m")`}
	} else {
		cmd = []string{"sh", "-c", `printf '\033[31mVT_RED\033[0m\n'`}
	}
	p, err := cli.CreatePane(ctx, CreatePaneRequest{Label: "vt-test", Command: cmd, KeepOpen: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cli.Wait(ctx, WaitRequest{Target: p.ID}); err != nil {
		t.Fatal(err)
	}
	vtRes, err := cli.Capture(ctx, CaptureRequest{Target: p.ID, Format: "vt"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(vtRes.Text, "\x1b[") || !strings.Contains(vtRes.Text, "VT_RED") {
		t.Fatalf("vt capture missing ANSI sequence: %q", vtRes.Text)
	}
	txtRes, err := cli.Capture(ctx, CaptureRequest{Target: p.ID, Format: "text", Trim: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(txtRes.Text, "\x1b[") || !strings.Contains(txtRes.Text, "VT_RED") {
		t.Fatalf("text capture should strip ANSI: %q", txtRes.Text)
	}
}

type approvalFakeDriver struct {
	mu           sync.Mutex
	emit         func(agentproto.Event)
	approvedID   string
	approvedFlag bool
}

func (f *approvalFakeDriver) Name() string { return "approval-fake" }
func (f *approvalFakeDriver) Start(_ context.Context, _ agentproto.Transport, _ agentproto.SessionOpts, emit func(agentproto.Event)) error {
	f.mu.Lock()
	f.emit = emit
	f.mu.Unlock()
	emit(agentproto.Event{
		Kind:       "approval_request",
		ApprovalID: "appr-1",
		ToolName:   "Bash",
		Text:       "Run go test",
		Options: []agentproto.ApprovalOption{
			{ID: "opt-allow", Label: "Allow once", Kind: "allow_once"},
			{ID: "opt-deny", Label: "Deny", Kind: "reject"},
		},
	})
	return nil
}
func (f *approvalFakeDriver) SendPrompt(context.Context, string) error { return nil }
func (f *approvalFakeDriver) RespondApproval(_ context.Context, approvalID, _ string, allow bool) error {
	f.mu.Lock()
	f.approvedID = approvalID
	f.approvedFlag = allow
	emit := f.emit
	f.mu.Unlock()
	if emit != nil {
		emit(agentproto.Event{Kind: "state", State: agentproto.StateIdle})
	}
	return nil
}
func (f *approvalFakeDriver) Cancel(context.Context) error { return nil }
func (f *approvalFakeDriver) Close() error                 { return nil }

func TestCompanionWebAPIAuthEndpointsSSEAndApprove(t *testing.T) {
	drv := &approvalFakeDriver{}
	mode := "fake-webapi-approval"
	agentproto.RegisterProtocol(agentproto.ProtocolSpec{
		ID:        mode,
		NewDriver: func() agentproto.Driver { return drv },
	})

	srv, err := NewServer(Options{StateDir: t.TempDir(), Host: "companion-host"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// Off by default.
	if srv.WebAPIAddr() != "" || srv.serverInfo().WebAPIAddr != "" {
		t.Fatalf("web API must be opt-in and off by default, got %q", srv.WebAPIAddr())
	}

	if err := srv.EnableWebAPI("127.0.0.1:0"); err != nil {
		t.Fatalf("EnableWebAPI: %v", err)
	}
	webAddr := srv.WebAPIAddr()
	if webAddr == "" || srv.serverInfo().WebAPIAddr != webAddr {
		t.Fatalf("WebAPIAddr = %q, ServerInfo.WebAPIAddr = %q", webAddr, srv.serverInfo().WebAPIAddr)
	}
	baseURL := "http://" + webAddr

	srv.SetAgentSessionFactory(func(ctx context.Context, opts agentproto.SessionOpts) (*agentproto.Session, error) {
		opts.Agent.StructuredMode = mode
		pp := agentproto.NewPipePair()
		return agentproto.NewSessionWithTransport(ctx, pp.Client, opts)
	})

	// 1. Unauthorized access to /api/info fails with 401.
	resp, err := http.Get(baseURL + "/api/info")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth /api/info status = %d, want 401", resp.StatusCode)
	}

	// 2. GET / serves Companion UI without leaking daemon token.
	resp, err = http.Get(baseURL + "/")
	if err != nil {
		t.Fatal(err)
	}
	htmlBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(htmlBytes), "Gotta Companion") {
		t.Fatalf("GET / status=%d bodyLen=%d", resp.StatusCode, len(htmlBytes))
	}
	if strings.Contains(string(htmlBytes), srv.Token()) {
		t.Fatal("GET / leaked bearer token in unauthenticated HTML")
	}

	// Helper for authenticated requests.
	doReq := func(method, path string, body any) *http.Response {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, baseURL+path, r)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// 3. GET /api/info via Bearer token & query token.
	resp = doReq("GET", "/api/info", nil)
	var info ServerInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		resp.Body.Close()
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || info.Host != "companion-host" || info.WebAPIAddr != webAddr {
		t.Fatalf("/api/info = %+v status=%d", info, resp.StatusCode)
	}

	// 4. Create pane + agent, test /api/panes, /api/panes/{id}/capture, /send, /send-key, /api/agents, /approve.
	p, err := srv.createPane(CreatePaneRequest{Label: "web-pane", Command: stayOpenCmd("WEB_PANE_READY")})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r := doReq("GET", "/api/panes/"+p.ID+"/capture?trim=1", nil)
		var capRes CaptureResult
		_ = json.NewDecoder(r.Body).Decode(&capRes)
		r.Body.Close()
		if strings.Contains(capRes.Text, "WEB_PANE_READY") {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	r := doReq("POST", "/api/panes/"+p.ID+"/send", map[string]any{"text": "echo WEB_SEND_OK", "submit": true})
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("POST /send status=%d", r.StatusCode)
	}
	r = doReq("POST", "/api/panes/"+p.ID+"/send-key", map[string]any{"keys": []string{"Ctrl+C"}})
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("POST /send-key status=%d", r.StatusCode)
	}

	ag, err := srv.createAgent(CreateAgentRequest{AgentID: "pi", Label: "web-agent", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	r = doReq("GET", "/api/agents", nil)
	var agList []AgentInfo
	_ = json.NewDecoder(r.Body).Decode(&agList)
	r.Body.Close()
	if len(agList) != 1 || !agList[0].HasPendingApproval {
		t.Fatalf("/api/agents = %+v", agList)
	}

	r = doReq("POST", "/api/agents/"+ag.Info.ID+"/approve", map[string]any{"allow": true})
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("POST /approve status=%d", r.StatusCode)
	}
	drv.mu.Lock()
	gotApprID, gotAllow := drv.approvedID, drv.approvedFlag
	drv.mu.Unlock()
	if gotApprID != "appr-1" || !gotAllow {
		t.Fatalf("approval not delivered: id=%q allow=%v", gotApprID, gotAllow)
	}

	// 5. SSE /api/events via ?token=...
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, "GET", baseURL+"/api/events?token="+srv.Token(), nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != 200 || !strings.HasPrefix(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE status=%d ct=%q", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}
	br := bufio.NewReader(sseResp.Body)
	// Read initial ": connected" comment line.
	line, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, ": connected") {
		t.Fatalf("SSE init line = %q err=%v", line, err)
	}
	// Emit a notification event and verify SSE delivers it.
	srv.emit(Event{Type: "pane.notify", Host: srv.host, PaneID: p.ID, Notify: &PaneNotify{Title: "SSE", Body: "Hello"}})
	gotSSE := false
	for !gotSSE {
		l, rerr := br.ReadString('\n')
		if rerr != nil {
			t.Fatalf("SSE read err: %v", rerr)
		}
		if payload, ok := strings.CutPrefix(l, "data: "); ok {
			var ev Event
			if json.Unmarshal([]byte(strings.TrimSpace(payload)), &ev) == nil && ev.Type == "pane.notify" && ev.Notify != nil && ev.Notify.Title == "SSE" {
				gotSSE = true
			}
		}
	}

	if err := srv.DisableWebAPI(); err != nil {
		t.Fatalf("DisableWebAPI: %v", err)
	}
	if srv.WebAPIAddr() != "" {
		t.Fatalf("expected empty WebAPIAddr after disable, got %q", srv.WebAPIAddr())
	}
}
