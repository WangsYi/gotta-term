package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"gotta/internal/agentproto"
	"gotta/internal/config"
	"gotta/internal/daemon"
)

func exitCodeCmd(code int) []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd.exe", "/d", "/c", "exit /b " + string(rune('0'+code))}
	}
	return []string{"sh", "-c", "exit " + string(rune('0'+code))}
}

func osc7501DoneCmd() []string {
	if runtime.GOOS == "windows" {
		return []string{"powershell.exe", "-NoProfile", "-Command", `Start-Sleep -Milliseconds 120; [Console]::Write("$([char]27)]7501;state=done:app=claude$([char]7)"); Start-Sleep -Seconds 5`}
	}
	return []string{"sh", "-c", `sleep 0.12; printf '\033]7501;state=done:app=claude\007'; sleep 5`}
}

func patternDelayedCmd(tok string) []string {
	if runtime.GOOS == "windows" {
		return []string{"powershell.exe", "-NoProfile", "-Command", `Start-Sleep -Milliseconds 120; Write-Host "` + tok + `"; Start-Sleep -Seconds 5`}
	}
	return []string{"sh", "-c", `sleep 0.12; printf '%s\n' '` + tok + `'; sleep 5`}
}

func TestIsCLICommandExtended(t *testing.T) {
	for _, cmd := range []string{
		"events", "focus", "zoom", "swap", "resize", "notify", "open",
		"whoami", "api", "hosts", "forward", "-q", "--quiet", "--all",
	} {
		if !IsCLICommand(cmd) {
			t.Fatalf("IsCLICommand(%q) = false, want true", cmd)
		}
	}
}

func TestRexExitCodes(t *testing.T) {
	// Exit 2: usage error / unknown subcommand.
	var out, errBuf bytes.Buffer
	if code := Run(context.Background(), []string{"no-such-cmd"}, nil, &out, &errBuf); code != ExitUsage {
		t.Fatalf("unknown cmd exit = %d, want %d", code, ExitUsage)
	}

	// Exit 4: daemon unreachable.
	emptyDir := t.TempDir()
	out.Reset()
	errBuf.Reset()
	if code := Run(context.Background(), []string{"--state-dir", emptyDir, "status"}, nil, &out, &errBuf); code != ExitUnreachable {
		t.Fatalf("unreachable daemon status exit = %d, want %d", code, ExitUnreachable)
	}

	srv, err := daemon.NewServer(daemon.Options{StateDir: emptyDir, Host: "local", Version: config.CurrentVersion()})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	runCLI := func(ctx context.Context, args ...string) (int, string, string) {
		var o, e bytes.Buffer
		full := append([]string{"--state-dir", emptyDir}, args...)
		c := Run(ctx, full, strings.NewReader(""), &o, &e)
		return c, o.String(), e.String()
	}

	// Exit 3: target not found.
	if code, _, _ := runCLI(context.Background(), "inspect", "does-not-exist"); code != ExitNotFound {
		t.Fatalf("not found inspect exit = %d, want %d", code, ExitNotFound)
	}
	if code, _, _ := runCLI(context.Background(), "focus", "does-not-exist"); code != ExitNotFound {
		t.Fatalf("not found focus exit = %d, want %d", code, ExitNotFound)
	}

	// Child actual exit code propagated by run --wait.
	args := append([]string{"run", "--label", "fail7", "--wait", "--"}, exitCodeCmd(7)...)
	if code, _, errOut := runCLI(context.Background(), args...); code != 7 {
		t.Fatalf("run --wait child exit = %d (err=%q), want 7", code, errOut)
	}

	// Exit 130 on canceled context during events.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if code, _, _ := runCLI(cctx, "events", "--json"); code != ExitInterrupted && code != ExitUnreachable {
		// Note: if Dial fails immediately with context.Canceled, exitCodeForError returns ExitInterrupted (130).
		t.Fatalf("canceled events exit = %d, want %d", code, ExitInterrupted)
	}
}

func TestRexCLIWaitPatternStatusEventsLayoutAPIAndLogs(t *testing.T) {
	dir := t.TempDir()
	srv, err := daemon.NewServer(daemon.Options{StateDir: dir, Host: "local", Version: config.CurrentVersion()})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	runCLI := func(ctx context.Context, args ...string) (int, string, string) {
		var o, e bytes.Buffer
		full := append([]string{"--state-dir", dir}, args...)
		c := Run(ctx, full, strings.NewReader(""), &o, &e)
		return c, o.String(), e.String()
	}

	// 1. run with --env and --shell none and --split left --ratio 0.35
	var envCmd []string
	if runtime.GOOS == "windows" {
		envCmd = []string{"cmd.exe", "/d", "/c", "echo %MY_REX_VAR%"}
	} else {
		envCmd = []string{"sh", "-c", "echo $MY_REX_VAR"}
	}
	code, out, errOut := runCLI(context.Background(), append([]string{"run", "--label", "envjob", "--env", "MY_REX_VAR=HELLO_ENV", "--shell", "none", "--keep-open", "--wait", "--"}, envCmd...)...)
	if code != 0 {
		t.Fatalf("run --env failed (%d): %s", code, errOut)
	}
	code, out, errOut = runCLI(context.Background(), "capture", "envjob", "--trim", "--format", "text", "--unwrap")
	if code != 0 || !strings.Contains(out, "HELLO_ENV") {
		t.Fatalf("capture --env failed (%d): out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI(context.Background(), "capture", "envjob", "--format", "vt")
	if code != 0 || !strings.Contains(out, "HELLO_ENV") {
		t.Fatalf("capture --format vt failed (%d): out=%q err=%q", code, out, errOut)
	}

	// 2. wait --pattern with --for and --json
	code, _, errOut = runCLI(context.Background(), append([]string{"run", "--label", "srv1", "--"}, patternDelayedCmd("READY_PORT_8080")...)...)
	if code != 0 {
		t.Fatalf("run srv1 failed (%d): %s", code, errOut)
	}
	code, out, errOut = runCLI(context.Background(), "--json", "wait", "srv1", "--pattern", "READY_PORT_[0-9]+", "--for", "8s")
	if code != 0 || !strings.Contains(out, `"pattern.matched"`) || !strings.Contains(out, "READY_PORT_8080") {
		t.Fatalf("wait --pattern failed (%d): out=%q err=%q", code, out, errOut)
	}
	// wait timeout exits 1.
	if code, _, _ := runCLI(context.Background(), "wait", "srv1", "--pattern", "NEVER_APPEARS", "--for", "120ms"); code != ExitFailure {
		t.Fatalf("wait timeout exit = %d, want %d", code, ExitFailure)
	}

	// 3. wait --status done
	code, _, errOut = runCLI(context.Background(), append([]string{"run", "--label", "st1", "--"}, osc7501DoneCmd()...)...)
	if code != 0 {
		t.Fatalf("run st1 failed (%d): %s", code, errOut)
	}
	code, out, errOut = runCLI(context.Background(), "--json", "wait", "st1", "--status", "done", "--for", "8s")
	if code != 0 || !strings.Contains(out, `"pane.status"`) || !strings.Contains(out, `"done"`) {
		t.Fatalf("wait --status done failed (%d): out=%q err=%q", code, out, errOut)
	}

	// 4. ls -q returns IDs only
	code, out, errOut = runCLI(context.Background(), "-q", "ls")
	if code != 0 || len(strings.Fields(out)) < 3 {
		t.Fatalf("ls -q = (%d) %q err=%q", code, out, errOut)
	}

	// 5. events --json NDJSON stream receives ui.action from focus/zoom/swap/notify/open
	evCtx, evCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer evCancel()
	var evOut, evErr bytes.Buffer
	evDone := make(chan int, 1)
	go func() {
		evDone <- Run(evCtx, []string{"--state-dir", dir, "--json", "events", "--all"}, nil, &evOut, &evErr)
	}()
	time.Sleep(120 * time.Millisecond)

	if code, _, errOut := runCLI(context.Background(), "focus", "srv1"); code != 0 {
		t.Fatalf("focus failed: %s", errOut)
	}
	if code, _, errOut := runCLI(context.Background(), "zoom", "--on", "srv1"); code != 0 {
		t.Fatalf("zoom failed: %s", errOut)
	}
	if code, _, errOut := runCLI(context.Background(), "swap", "srv1", "st1"); code != 0 {
		t.Fatalf("swap failed: %s", errOut)
	}
	if code, _, errOut := runCLI(context.Background(), "resize", "srv1", "100", "40"); code != 0 {
		t.Fatalf("resize failed: %s", errOut)
	}
	if code, _, errOut := runCLI(context.Background(), "notify", "Build Done", "All green"); code != 0 {
		t.Fatalf("notify failed: %s", errOut)
	}
	if code, _, errOut := runCLI(context.Background(), "open", "https://example.com"); code != 0 {
		t.Fatalf("open failed: %s", errOut)
	}
	if code, _, errOut := runCLI(context.Background(), "send", "srv1", "hello", "--submit"); code != 0 {
		t.Fatalf("send --submit failed: %s", errOut)
	}
	time.Sleep(150 * time.Millisecond)
	evCancel()
	<-evDone

	evText := evOut.String()
	for _, want := range []string{`"kind":"focus"`, `"kind":"zoom"`, `"kind":"swap"`, `"kind":"notify"`, `"kind":"open"`} {
		if !strings.Contains(evText, want) {
			t.Fatalf("events stream missing %s; got:\n%s", want, evText)
		}
	}

	// 6. whoami --json
	code, out, errOut = runCLI(context.Background(), "--json", "whoami")
	if code != 0 || !strings.Contains(out, `"connected": true`) {
		t.Fatalf("whoami failed (%d): out=%q err=%q", code, out, errOut)
	}

	// 7. api list / describe / call
	code, out, errOut = runCLI(context.Background(), "--json", "api", "list")
	if code != 0 || !strings.Contains(out, `"pane.capture"`) {
		t.Fatalf("api list failed (%d): out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI(context.Background(), "api", "describe", "pane.capture")
	if code != 0 || !strings.Contains(out, "unwrap") {
		t.Fatalf("api describe failed (%d): out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI(context.Background(), "api", "call", "server.info")
	if code != 0 || !strings.Contains(out, `"host": "local"`) {
		t.Fatalf("api call failed (%d): out=%q err=%q", code, out, errOut)
	}

	// 8. server logs
	code, out, errOut = runCLI(context.Background(), "server", "logs", "--lines", "20")
	if code != 0 || !strings.Contains(out, "daemon.started") {
		t.Fatalf("server logs failed (%d): out=%q err=%q", code, out, errOut)
	}

	// 9. skill show + remote dry-run
	code, out, errOut = runCLI(context.Background(), "skill", "show")
	if code != 0 || !strings.Contains(out, "<!-- gotta-skill-v2 -->") {
		t.Fatalf("skill show failed (%d): out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI(context.Background(), "--json", "skill", "setup", "--server", "devbox", "--dry-run", "--agent", "claude")
	if code != 0 || !strings.Contains(out, `"host": "devbox"`) {
		t.Fatalf("skill setup remote dry-run failed (%d): out=%q err=%q", code, out, errOut)
	}

	// Clean up background panes.
	_, _, _ = runCLI(context.Background(), "kill", "srv1")
	_, _, _ = runCLI(context.Background(), "kill", "st1")
}

type cliFakeAgentDriver struct {
	mu          sync.Mutex
	emit        func(agentproto.Event)
	prompts     []string
	approved    bool
	canceled    bool
}

func (f *cliFakeAgentDriver) Name() string { return "cli-fake-agent" }
func (f *cliFakeAgentDriver) Start(_ context.Context, _ agentproto.Transport, _ agentproto.SessionOpts, emit func(agentproto.Event)) error {
	f.mu.Lock()
	f.emit = emit
	f.mu.Unlock()
	emit(agentproto.Event{
		Kind:       "approval_request",
		ApprovalID: "ap-42",
		ToolName:   "Bash",
		Text:       "Run tests?",
		Options: []agentproto.ApprovalOption{
			{ID: "allow-1", Label: "Allow", Kind: "allow_once"},
			{ID: "deny-1", Label: "Deny", Kind: "reject"},
		},
	})
	return nil
}
func (f *cliFakeAgentDriver) SendPrompt(_ context.Context, text string) error {
	f.mu.Lock()
	f.prompts = append(f.prompts, text)
	emit := f.emit
	f.mu.Unlock()
	if emit != nil {
		emit(agentproto.Event{Kind: "text_delta", Text: "reply:" + text})
		emit(agentproto.Event{Kind: "turn_done"})
	}
	return nil
}
func (f *cliFakeAgentDriver) RespondApproval(_ context.Context, _ string, _ string, allow bool) error {
	f.mu.Lock()
	f.approved = allow
	emit := f.emit
	f.mu.Unlock()
	if emit != nil {
		emit(agentproto.Event{Kind: "state", State: agentproto.StateIdle})
	}
	return nil
}
func (f *cliFakeAgentDriver) Cancel(context.Context) error {
	f.mu.Lock()
	f.canceled = true
	f.mu.Unlock()
	return nil
}
func (f *cliFakeAgentDriver) Close() error { return nil }

func TestCLIStructuredAgentCommands(t *testing.T) {
	drv := &cliFakeAgentDriver{}
	mode := "cli-fake-structured"
	agentproto.RegisterProtocol(agentproto.ProtocolSpec{
		ID:        mode,
		NewDriver: func() agentproto.Driver { return drv },
	})

	dir := t.TempDir()
	srv, err := daemon.NewServer(daemon.Options{StateDir: dir, Host: "local"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	srv.SetAgentSessionFactory(func(ctx context.Context, opts agentproto.SessionOpts) (*agentproto.Session, error) {
		opts.Agent.StructuredMode = mode
		pp := agentproto.NewPipePair()
		return agentproto.NewSessionWithTransport(ctx, pp.Client, opts)
	})

	ctx := context.Background()
	dcli, err := daemon.Dial(ctx, srv.Addr(), srv.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer dcli.Close()

	created, err := dcli.CreateAgent(ctx, daemon.CreateAgentRequest{
		AgentID: "pi",
		Label:   "reviewer",
		Cwd:     t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}

	runCLI := func(args ...string) (int, string, string) {
		var o, e bytes.Buffer
		full := append([]string{"--state-dir", dir}, args...)
		c := Run(ctx, full, strings.NewReader(""), &o, &e)
		return c, o.String(), e.String()
	}

	// agent ls --live --json
	code, out, errOut := runCLI("--json", "agent", "ls", "--live")
	if code != 0 || !strings.Contains(out, created.Info.ID) {
		t.Fatalf("agent ls --live failed (%d): out=%q err=%q", code, out, errOut)
	}
	// agent ls --json keeps presets ("id": "codex") AND live agents.
	code, out, errOut = runCLI("--json", "agent", "ls")
	if code != 0 || !strings.Contains(out, created.Info.ID) || !strings.Contains(out, `"id": "codex"`) {
		t.Fatalf("agent ls --json failed (%d): out=%q err=%q", code, out, errOut)
	}
	// agent inspect
	code, out, errOut = runCLI("--json", "agent", "inspect", "reviewer")
	if code != 0 || !strings.Contains(out, `"ap-42"`) {
		t.Fatalf("agent inspect failed (%d): out=%q err=%q", code, out, errOut)
	}
	// agent approve
	code, out, errOut = runCLI("--json", "agent", "approve", "reviewer", "allow")
	if code != 0 || !strings.Contains(out, `"allow": true`) {
		t.Fatalf("agent approve failed (%d): out=%q err=%q", code, out, errOut)
	}
	// agent send
	code, _, errOut = runCLI("agent", "send", "reviewer", "check diff")
	if code != 0 {
		t.Fatalf("agent send failed (%d): %s", code, errOut)
	}
	// agent stop
	code, _, errOut = runCLI("agent", "stop", "reviewer")
	if code != 0 {
		t.Fatalf("agent stop failed (%d): %s", code, errOut)
	}
	// agent rename
	code, out, errOut = runCLI("agent", "rename", "reviewer", "lead-reviewer")
	if code != 0 || !strings.Contains(out, "lead-reviewer") {
		t.Fatalf("agent rename failed (%d): out=%q err=%q", code, out, errOut)
	}
	// agent kill
	code, _, errOut = runCLI("agent", "kill", "lead-reviewer")
	if code != 0 {
		t.Fatalf("agent kill failed (%d): %s", code, errOut)
	}

	drv.mu.Lock()
	approved, canceled, prompts := drv.approved, drv.canceled, drv.prompts
	drv.mu.Unlock()
	if !approved || !canceled || len(prompts) != 1 || prompts[0] != "check diff" {
		t.Fatalf("driver state mismatch: approved=%v canceled=%v prompts=%v", approved, canceled, prompts)
	}
}

func TestHostsListAndForwardParsingAndProxy(t *testing.T) {
	// 1. hosts ls reads GOTTA_SSH_CONFIG.
	cfgPath := filepath.Join(t.TempDir(), "ssh_config")
	err := os.WriteFile(cfgPath, []byte("Host prod\n  HostName 10.0.0.5\n  User deploy\n  Port 2222\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOTTA_SSH_CONFIG", cfgPath)

	var out, errBuf bytes.Buffer
	code := Run(context.Background(), []string{"--json", "hosts", "ls"}, nil, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), `"Alias": "prod"`) || !strings.Contains(out.String(), `"Port": "2222"`) {
		t.Fatalf("hosts ls failed (%d): out=%q err=%q", code, out.String(), errBuf.String())
	}

	// 2. parseLocalForwardSpec
	sp, err := parseLocalForwardSpec("8080:127.0.0.1:3000")
	if err != nil || sp.BindAddr != "127.0.0.1:8080" || sp.RemoteAddr != "127.0.0.1:3000" {
		t.Fatalf("parseLocalForwardSpec 3-part = %+v err=%v", sp, err)
	}
	sp, err = parseLocalForwardSpec("0.0.0.0:9000:localhost:9001")
	if err != nil || sp.BindAddr != "0.0.0.0:9000" || sp.RemoteAddr != "localhost:9001" {
		t.Fatalf("parseLocalForwardSpec 4-part = %+v err=%v", sp, err)
	}
	if _, err := parseLocalForwardSpec("bad-spec"); err == nil {
		t.Fatal("expected error for invalid forward spec")
	}

	// 3. End-to-end TCP forward with fake tunnel.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, aerr := echoLn.Accept()
			if aerr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	origFactory := forwardDialerFactory
	defer func() { forwardDialerFactory = origFactory }()
	forwardDialerFactory = func(ctx context.Context, host string) (forwardTunnel, error) {
		return &fakeFwdTunnel{done: make(chan struct{})}, nil
	}

	_, remotePort, _ := net.SplitHostPort(echoLn.Addr().String())
	fctx, fcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer fcancel()

	var fwdOut, fwdErr syncBuffer
	doneCh := make(chan int, 1)
	go func() {
		doneCh <- Run(fctx, []string{"--json", "-S", "prod", "forward", "-L", "127.0.0.1:0:127.0.0.1:" + remotePort}, nil, &fwdOut, &fwdErr)
	}()

	// Wait for local bind address from JSON output.
	var localAddr string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		line := strings.TrimSpace(fwdOut.String())
		if line != "" {
			var rec map[string]string
			if json.Unmarshal([]byte(line), &rec) == nil && rec["local"] != "" {
				localAddr = rec["local"]
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if localAddr == "" {
		t.Fatalf("forward did not report bound addr: out=%q err=%q", fwdOut.String(), fwdErr.String())
	}

	conn, err := net.DialTimeout("tcp", localAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial forwarded addr %s: %v", localAddr, err)
	}
	_, _ = conn.Write([]byte("PING_FWD"))
	buf := make([]byte, 16)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := conn.Read(buf)
	_ = conn.Close()
	if err != nil || string(buf[:n]) != "PING_FWD" {
		t.Fatalf("forward echo = %q err=%v", string(buf[:n]), err)
	}
	fcancel()
	if code := <-doneCh; code != ExitInterrupted {
		t.Fatalf("forward cancel exit = %d, want %d", code, ExitInterrupted)
	}
}

type fakeFwdTunnel struct {
	done chan struct{}
	once sync.Once
}

func (f *fakeFwdTunnel) DialTCP(ctx context.Context, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", addr)
}
func (f *fakeFwdTunnel) Done() <-chan struct{} { return f.done }
func (f *fakeFwdTunnel) Close() error {
	f.once.Do(func() { close(f.done) })
	return nil
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
