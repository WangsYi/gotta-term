// Package cli implements Gotta's Rex-style programmatic command-line interface
// (`status`, `ls`, `new`, `run`, `split`, `capture`, `wait`, `send`, `send-key`,
// `events`, `inspect`, `rename`, `close`, `kill`, `focus`, `zoom`, `swap`,
// `resize`, `notify`, `open`, `whoami`, `resume`, `agent`, `api`, `hosts`,
// `forward`, `skill`, `server`).
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"gotta/internal/config"
	"gotta/internal/daemon"
	"gotta/internal/settings"
	"gotta/internal/sshconn"
)

// Rex-compatible process exit codes.
const (
	ExitOK          = 0
	ExitFailure     = 1
	ExitUsage       = 2
	ExitNotFound    = 3
	ExitUnreachable = 4
	ExitInterrupted = 130
)

type globalOpts struct {
	server   string
	jsonOut  bool
	quiet    bool
	all      bool
	stateDir string
}

// stringSliceFlag implements flag.Value for repeatable flags (e.g. --env K=V, -L spec).
type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// IsCLICommand reports whether argv[1] invokes a programmatic CLI subcommand
// rather than launching the GUI window.
func IsCLICommand(arg string) bool {
	switch arg {
	case "-h", "--help", "-v", "--version",
		"-S", "--server", "--json", "--state-dir", "-q", "--quiet", "--all",
		"status", "ls", "ps", "new", "run", "split",
		"capture", "wait", "send", "send-key", "events", "inspect",
		"rename", "close", "kill", "resume",
		"focus", "zoom", "swap", "resize", "notify", "open", "whoami",
		"agent", "api", "hosts", "forward", "skill", "server",
		"version", "help":
		return true
	}
	return strings.HasPrefix(arg, "--server=") || strings.HasPrefix(arg, "--state-dir=")
}

// Run executes the programmatic Gotta CLI and returns a Rex-compatible exit code.
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	opts, sub, rest, err := parseGlobal(args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return ExitUsage
	}
	if opts.server == "" {
		if env := strings.TrimSpace(os.Getenv("GOTTA_HOST")); env != "" && env != "local" {
			opts.server = env
		} else {
			opts.server = "local"
		}
	}
	if opts.stateDir == "" {
		opts.stateDir = daemon.DefaultStateDir()
	}

	switch sub {
	case "", "help", "-h", "--help":
		printHelp(stdout)
		return ExitOK
	case "version", "-v", "--version":
		if opts.jsonOut {
			writeJSON(stdout, map[string]string{"version": config.CurrentVersion()})
		} else {
			fmt.Fprintf(stdout, "gotta v%s\n", config.CurrentVersion())
		}
		return ExitOK
	case "status":
		return runStatus(ctx, opts, stdout, stderr)
	case "ls", "ps":
		return runList(ctx, opts, rest, stdout, stderr)
	case "new":
		return runNew(ctx, opts, rest, stdout, stderr)
	case "run":
		return runExec(ctx, opts, rest, stdout, stderr)
	case "split":
		return runSplit(ctx, opts, rest, stdout, stderr)
	case "capture":
		return runCapture(ctx, opts, rest, stdout, stderr)
	case "wait":
		return runWait(ctx, opts, rest, stdout, stderr)
	case "events":
		return runEvents(ctx, opts, rest, stdout, stderr)
	case "send":
		return runSend(ctx, opts, rest, stdin, stdout, stderr)
	case "send-key":
		return runSendKey(ctx, opts, rest, stdout, stderr)
	case "inspect":
		return runInspect(ctx, opts, rest, stdout, stderr)
	case "rename":
		return runRename(ctx, opts, rest, stdout, stderr)
	case "close", "kill":
		return runKill(ctx, opts, rest, stdout, stderr)
	case "focus":
		return runFocus(ctx, opts, rest, stdout, stderr)
	case "zoom":
		return runZoom(ctx, opts, rest, stdout, stderr)
	case "swap":
		return runSwap(ctx, opts, rest, stdout, stderr)
	case "resize":
		return runResize(ctx, opts, rest, stdout, stderr)
	case "notify":
		return runNotify(ctx, opts, rest, stdout, stderr)
	case "open":
		return runOpen(ctx, opts, rest, stdout, stderr)
	case "whoami":
		return runWhoami(ctx, opts, stdout, stderr)
	case "resume":
		return runResume(ctx, opts, rest, stdout, stderr)
	case "agent":
		return runAgent(ctx, opts, rest, stdin, stdout, stderr)
	case "api":
		return runAPI(ctx, opts, rest, stdin, stdout, stderr)
	case "hosts":
		return runHosts(ctx, opts, rest, stdout, stderr)
	case "forward":
		return runForward(ctx, opts, rest, stdout, stderr)
	case "skill":
		return runSkill(ctx, opts, rest, stdout, stderr)
	case "server":
		return runServer(ctx, opts, rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "gotta: unknown command %q (try `gotta help`)\n", sub)
		return ExitUsage
	}
}

func parseGlobal(args []string) (opts globalOpts, sub string, rest []string, err error) {
	var rem []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rem = append(rem, args[i:]...)
			break
		}
		switch {
		case a == "--json":
			opts.jsonOut = true
		case a == "-q" || a == "--quiet":
			opts.quiet = true
		case a == "--all":
			opts.all = true
		case a == "-S" || a == "--server":
			if i+1 >= len(args) {
				return opts, "", nil, fmt.Errorf("%s requires a host value", a)
			}
			i++
			opts.server = args[i]
		case strings.HasPrefix(a, "--server="):
			opts.server = strings.TrimPrefix(a, "--server=")
		case a == "--state-dir":
			if i+1 >= len(args) {
				return opts, "", nil, fmt.Errorf("--state-dir requires a path")
			}
			i++
			opts.stateDir = args[i]
		case strings.HasPrefix(a, "--state-dir="):
			opts.stateDir = strings.TrimPrefix(a, "--state-dir=")
		default:
			rem = append(rem, a)
		}
	}
	if len(rem) == 0 {
		return opts, "", nil, nil
	}
	return opts, rem[0], rem[1:], nil
}

// parseFlagsFlexible reorders known flag tokens before positional args up to
// `--` so invocations like `gotta capture job1 --trim` and `gotta send p "hi" --submit`
// parse flags identically to flag-first invocations.
func parseFlagsFlexible(fs *flag.FlagSet, args []string) error {
	var flagArgs []string
	var posArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posArgs = append(posArgs, args[i:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' {
			raw := strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-")
			name, _, hasEq := strings.Cut(raw, "=")
			if f := fs.Lookup(name); f != nil {
				flagArgs = append(flagArgs, a)
				if !hasEq && !isBoolFlag(f) && i+1 < len(args) {
					i++
					flagArgs = append(flagArgs, args[i])
				}
				continue
			}
			// Let fs.Parse reject unknown flags when before positionals, or keep
			// flag-like tokens if no positionals exist yet.
			if len(posArgs) == 0 {
				flagArgs = append(flagArgs, a)
				continue
			}
		}
		posArgs = append(posArgs, a)
	}
	combined := append(flagArgs, posArgs...)
	return fs.Parse(combined)
}

func isBoolFlag(f *flag.Flag) bool {
	type boolFlagger interface {
		IsBoolFlag() bool
	}
	bf, ok := f.Value.(boolFlagger)
	return ok && bf.IsBoolFlag()
}

type unreachableError struct{ err error }

func (e unreachableError) Error() string { return e.err.Error() }
func (e unreachableError) Unwrap() error { return e.err }

func exitCodeForError(err error) int {
	if err == nil {
		return ExitOK
	}
	if errors.Is(err, context.Canceled) {
		return ExitInterrupted
	}
	var ue unreachableError
	if errors.As(err, &ue) {
		return ExitUnreachable
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ExitFailure
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "not found") ||
		strings.Contains(msg, "is ambiguous") ||
		strings.Contains(msg, "ambiguous ") ||
		strings.Contains(msg, "no panes available") ||
		strings.Contains(msg, "empty session target") ||
		strings.Contains(msg, "agent target is empty") {
		return ExitNotFound
	}
	if strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "daemon connection unavailable") ||
		strings.Contains(msg, "ssh dial") {
		return ExitUnreachable
	}
	return ExitFailure
}

func connectExisting(ctx context.Context, opts globalOpts) (*daemon.Client, func(), error) {
	if opts.server == "" || opts.server == "local" {
		cli, err := daemon.DialStateDir(ctx, opts.stateDir)
		if err != nil {
			return nil, nil, unreachableError{err: err}
		}
		return cli, func() { _ = cli.Close() }, nil
	}
	cli, done, err := connectRemote(ctx, opts)
	if err != nil {
		return nil, nil, unreachableError{err: err}
	}
	return cli, done, nil
}

func ensureClient(ctx context.Context, opts globalOpts) (*daemon.Client, func(), error) {
	if opts.server == "" || opts.server == "local" {
		autoResume := settings.Current().Values().DaemonAutoResume
		cli, err := daemon.EnsureLocal(ctx, daemon.EnsureOpts{
			StateDir:   opts.stateDir,
			AutoResume: autoResume,
		})
		if err != nil {
			return nil, nil, unreachableError{err: err}
		}
		return cli, func() { _ = cli.Close() }, nil
	}
	cli, done, err := connectRemote(ctx, opts)
	if err != nil {
		return nil, nil, unreachableError{err: err}
	}
	return cli, done, nil
}

func connectRemote(ctx context.Context, opts globalOpts) (*daemon.Client, func(), error) {
	sc := sshconn.NewClient(opts.server, "", nil)
	if err := sc.Dial(ctx, nil); err != nil {
		_ = sc.Close()
		return nil, nil, fmt.Errorf("ssh dial %s: %w", opts.server, err)
	}
	autoDeploy := true
	v := settings.Current().Values()
	if v.SchemaVersion != 0 {
		autoDeploy = v.RemoteDaemonAutoDeploy
	}
	cli, err := daemon.ConnectSSH(ctx, sc, daemon.RemoteOptions{
		Host:       opts.server,
		AutoDeploy: autoDeploy,
		AutoResume: v.DaemonAutoResume,
		Version:    config.CurrentVersion(),
	})
	if err != nil {
		_ = sc.Close()
		return nil, nil, err
	}
	cleanup := func() {
		_ = cli.Close()
		_ = sc.Close()
	}
	return cli, cleanup, nil
}

func validateSplitDir(dir string) bool {
	switch dir {
	case "left", "right", "above", "below":
		return true
	}
	return false
}

func validateEnvPairs(pairs []string) error {
	for _, kv := range pairs {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return fmt.Errorf("invalid --env %q (expected KEY=VALUE)", kv)
		}
	}
	return nil
}

func parseWaitTimeout(forDur string, timeoutSec int) (time.Duration, error) {
	if strings.TrimSpace(forDur) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(forDur))
		if err != nil || d <= 0 {
			return 0, fmt.Errorf("invalid --for duration %q", forDur)
		}
		return d, nil
	}
	if timeoutSec > 0 {
		return time.Duration(timeoutSec) * time.Second, nil
	}
	return 0, nil
}

func runStatus(ctx context.Context, opts globalOpts, stdout, stderr io.Writer) int {
	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		if opts.jsonOut {
			writeJSON(stdout, map[string]any{"running": false, "host": opts.server, "error": err.Error()})
			return ExitUnreachable
		}
		fmt.Fprintf(stdout, "daemon (%s): stopped (%v)\n", opts.server, err)
		return ExitUnreachable
	}
	defer done()
	info, err := cli.ServerInfo(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"running": true, "server": info})
		return ExitOK
	}
	extra := ""
	if info.WebAPIAddr != "" {
		extra = " web=" + info.WebAPIAddr
	}
	fmt.Fprintf(stdout, "daemon (%s): running pid=%d addr=%s%s sessions=%d panes=%d agents=%d resumes=%d version=%s\n",
		info.Host, info.PID, info.Addr, extra, info.Sessions, info.Panes, info.AgentSessions, info.Resumes, info.Version)
	return ExitOK
}

func runList(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("ls", stderr)
	sessFilter := fs.String("session", "", "filter by session ID or label")
	shortSess := fs.String("s", "", "filter by session ID or label (shorthand)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	filter := firstNonEmpty(*shortSess, *sessFilter)
	if opts.all {
		filter = ""
	}
	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		if opts.jsonOut {
			writeJSON(stdout, []daemon.PaneInfo{})
			return ExitUnreachable
		}
		fmt.Fprintln(stderr, "daemon not running (run `gotta server start` or `gotta new`)")
		return ExitUnreachable
	}
	defer done()

	panes, err := cli.ListPanes(ctx, filter)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.quiet {
		for _, p := range panes {
			fmt.Fprintln(stdout, p.ID)
		}
		return ExitOK
	}
	if opts.jsonOut {
		if panes == nil {
			panes = []daemon.PaneInfo{}
		}
		writeJSON(stdout, panes)
		return ExitOK
	}
	if len(panes) == 0 {
		fmt.Fprintln(stdout, "(no panes)")
		return ExitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tLABEL\tSESSION\tSTATE\tAGENT\tPID\tCWD\tTITLE")
	for _, p := range panes {
		state := fmt.Sprintf("exit:%d", p.ExitCode)
		if p.Running {
			state = "running"
		}
		ag := "-"
		if p.Status.State != "" {
			if p.Status.App != "" {
				ag = p.Status.App + ":" + p.Status.State
			} else {
				ag = p.Status.State
			}
			if p.Status.Progress >= 0 {
				ag += fmt.Sprintf("(%d%%)", p.Status.Progress)
			}
		} else if p.ProgressState > 0 && p.Progress >= 0 {
			ag = fmt.Sprintf("prog:%d%%", p.Progress)
		}
		lbl := p.Label
		if lbl == "" {
			lbl = "-"
		}
		title := p.Title
		if title == "" && len(p.Command) > 0 {
			title = strings.Join(p.Command, " ")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n",
			p.ID, lbl, p.SessionID, state, ag, p.PID, p.Cwd, title)
	}
	_ = tw.Flush()
	return ExitOK
}

func runNew(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("new", stderr)
	cwd := fs.String("cwd", "", "working directory")
	sh := fs.String("shell", "", "shell name (pwsh, powershell, gitbash, wsl:<distro>, none, or binary)")
	sess := fs.String("session", "", "session ID or label")
	shortSess := fs.String("s", "", "session ID or label (shorthand)")
	label := fs.String("label", "", "pane label")
	keepOpen := fs.Bool("keep-open", false, "keep pane metadata/capture after exit")
	var envs stringSliceFlag
	fs.Var(&envs, "env", "extra environment variable KEY=VALUE (repeatable)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	if err := validateEnvPairs(envs); err != nil {
		fmt.Fprintln(stderr, err)
		return ExitUsage
	}
	pos := fs.Args()
	var cmdArgs []string
	if *label == "" && len(pos) > 0 && !strings.HasPrefix(pos[0], "-") {
		// If `--` was used to pass a command directly, check raw args.
		if idx := indexOfArg(args, "--"); idx >= 0 {
			cmdArgs = args[idx+1:]
		} else {
			*label = pos[0]
			if len(pos) > 1 {
				cmdArgs = pos[1:]
			}
		}
	} else if len(pos) > 0 {
		cmdArgs = pos
	}
	if strings.EqualFold(strings.TrimSpace(*sh), "none") && len(cmdArgs) == 0 {
		fmt.Fprintln(stderr, "--shell none requires a command")
		return ExitUsage
	}
	cli, done, err := ensureClient(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	p, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
		Session:  firstNonEmpty(*shortSess, *sess),
		Label:    *label,
		Shell:    *sh,
		Command:  cmdArgs,
		Cwd:      *cwd,
		KeepOpen: *keepOpen,
		Env:      envs,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.quiet {
		fmt.Fprintln(stdout, p.ID)
		return ExitOK
	}
	if opts.jsonOut {
		writeJSON(stdout, p)
	} else {
		fmt.Fprintln(stdout, p.ID)
	}
	return ExitOK
}

func indexOfArg(args []string, needle string) int {
	for i, a := range args {
		if a == needle {
			return i
		}
	}
	return -1
}

func runExec(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("run", stderr)
	label := fs.String("label", "", "label to assign to the created pane")
	sess := fs.String("session", "", "session ID or label")
	shortSess := fs.String("s", "", "session ID or label (shorthand)")
	splitDir := fs.String("split", "", "open live GUI split next to source pane: left|right|above|below")
	ratio := fs.Float64("ratio", 0, "split ratio in [0.1, 0.9]")
	sourcePane := fs.String("pane", "", "source pane ID/label for --split (defaults to $GOTTA_PANE)")
	shortPane := fs.String("b", "", "source pane ID/label (shorthand)")
	cwd := fs.String("cwd", "", "working directory")
	sh := fs.String("shell", "", "shell override or none")
	focus := fs.Bool("focus", true, "focus the split pane in GUI")
	keepOpen := fs.Bool("keep-open", false, "keep pane metadata/capture after process exits")
	waitExit := fs.Bool("wait", false, "wait for command completion")
	forDur := fs.String("for", "", "wait timeout as Go duration (e.g. 30s, 5m)")
	timeoutSec := fs.Int("timeout", 0, "wait timeout in seconds (0 = unlimited)")
	var envs stringSliceFlag
	fs.Var(&envs, "env", "extra environment variable KEY=VALUE (repeatable)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	cmdArgs := fs.Args()
	if len(cmdArgs) == 0 {
		fmt.Fprintln(stderr, "usage: gotta run [flags] [--] <command...>")
		return ExitUsage
	}
	if *splitDir != "" && !validateSplitDir(*splitDir) {
		fmt.Fprintf(stderr, "invalid --split %q (want left|right|above|below)\n", *splitDir)
		return ExitUsage
	}
	if *ratio != 0 && (*ratio < 0.1 || *ratio > 0.9) {
		fmt.Fprintf(stderr, "invalid --ratio %v (want 0.1..0.9)\n", *ratio)
		return ExitUsage
	}
	if err := validateEnvPairs(envs); err != nil {
		fmt.Fprintln(stderr, err)
		return ExitUsage
	}
	waitDur, err := parseWaitTimeout(*forDur, *timeoutSec)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return ExitUsage
	}

	cli, done, err := ensureClient(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	p, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
		Session:  firstNonEmpty(*shortSess, *sess),
		Label:    *label,
		Shell:    *sh,
		Command:  cmdArgs,
		Cwd:      *cwd,
		KeepOpen: *keepOpen,
		Env:      envs,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}

	if *splitDir != "" {
		src := firstNonEmpty(*shortPane, *sourcePane, os.Getenv("GOTTA_PANE"))
		_ = cli.EmitUIAction(ctx, daemon.UIAction{
			Kind:         "split",
			SessionID:    p.SessionID,
			PaneID:       p.ID,
			SourcePaneID: src,
			SplitDir:     *splitDir,
			Ratio:        *ratio,
			Focus:        *focus,
		})
	}

	if *waitExit {
		wres, werr := cli.Wait(ctx, daemon.WaitRequest{Target: p.ID, TimeoutMs: waitDur.Milliseconds()})
		if werr != nil {
			fmt.Fprintln(stderr, werr)
			return exitCodeForError(werr)
		}
		if opts.quiet {
			fmt.Fprintln(stdout, p.ID)
		} else if opts.jsonOut {
			insp, _ := cli.InspectPane(ctx, p.ID)
			writeJSON(stdout, map[string]any{"pane": insp, "exit_code": wres.ExitCode})
		} else {
			fmt.Fprintf(stdout, "%s exit=%d\n", p.ID, wres.ExitCode)
		}
		return wres.ExitCode
	}

	if opts.quiet {
		fmt.Fprintln(stdout, p.ID)
	} else if opts.jsonOut {
		writeJSON(stdout, p)
	} else {
		fmt.Fprintln(stdout, p.ID)
	}
	return ExitOK
}

func runSplit(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("split", stderr)
	splitDir := fs.String("split", "right", "split direction: left|right|above|below")
	ratio := fs.Float64("ratio", 0, "split ratio in [0.1, 0.9]")
	label := fs.String("label", "", "label for the new pane")
	sess := fs.String("session", "", "session ID or label")
	shortSess := fs.String("s", "", "session ID or label (shorthand)")
	sourcePane := fs.String("pane", "", "source pane ID/label (defaults to $GOTTA_PANE)")
	shortPane := fs.String("b", "", "source pane ID/label (shorthand)")
	cwd := fs.String("cwd", "", "working directory")
	sh := fs.String("shell", "", "shell name or none")
	focus := fs.Bool("focus", true, "focus the split pane")
	keepOpen := fs.Bool("keep-open", false, "keep pane after exit")
	waitExit := fs.Bool("wait", false, "wait for command completion")
	forDur := fs.String("for", "", "wait timeout as Go duration (e.g. 30s, 5m)")
	timeoutSec := fs.Int("timeout", 0, "wait timeout in seconds")
	var envs stringSliceFlag
	fs.Var(&envs, "env", "extra environment variable KEY=VALUE (repeatable)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	if !validateSplitDir(*splitDir) {
		fmt.Fprintf(stderr, "invalid --split %q (want left|right|above|below)\n", *splitDir)
		return ExitUsage
	}
	if *ratio != 0 && (*ratio < 0.1 || *ratio > 0.9) {
		fmt.Fprintf(stderr, "invalid --ratio %v (want 0.1..0.9)\n", *ratio)
		return ExitUsage
	}
	if err := validateEnvPairs(envs); err != nil {
		fmt.Fprintln(stderr, err)
		return ExitUsage
	}
	if strings.EqualFold(strings.TrimSpace(*sh), "none") && len(fs.Args()) == 0 {
		fmt.Fprintln(stderr, "--shell none requires a command")
		return ExitUsage
	}
	waitDur, err := parseWaitTimeout(*forDur, *timeoutSec)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return ExitUsage
	}

	cli, done, err := ensureClient(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	src := firstNonEmpty(*shortPane, *sourcePane, os.Getenv("GOTTA_PANE"))
	sessionTarget := firstNonEmpty(*shortSess, *sess)
	dir := *cwd
	if src != "" && (sessionTarget == "" || dir == "") {
		if sp, ierr := cli.InspectPane(ctx, src); ierr == nil {
			if sessionTarget == "" {
				sessionTarget = sp.SessionID
			}
			if dir == "" {
				dir = sp.Cwd
			}
		}
	}

	p, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
		Session:  sessionTarget,
		Label:    *label,
		Shell:    *sh,
		Command:  fs.Args(),
		Cwd:      dir,
		KeepOpen: *keepOpen,
		Env:      envs,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}

	_ = cli.EmitUIAction(ctx, daemon.UIAction{
		Kind:         "split",
		SessionID:    p.SessionID,
		PaneID:       p.ID,
		SourcePaneID: src,
		SplitDir:     *splitDir,
		Ratio:        *ratio,
		Focus:        *focus,
	})

	if *waitExit {
		wres, werr := cli.Wait(ctx, daemon.WaitRequest{Target: p.ID, TimeoutMs: waitDur.Milliseconds()})
		if werr != nil {
			fmt.Fprintln(stderr, werr)
			return exitCodeForError(werr)
		}
		if opts.quiet {
			fmt.Fprintln(stdout, p.ID)
		} else if opts.jsonOut {
			insp, _ := cli.InspectPane(ctx, p.ID)
			writeJSON(stdout, map[string]any{"pane": insp, "exit_code": wres.ExitCode})
		} else {
			fmt.Fprintf(stdout, "%s exit=%d\n", p.ID, wres.ExitCode)
		}
		return wres.ExitCode
	}

	if opts.quiet {
		fmt.Fprintln(stdout, p.ID)
	} else if opts.jsonOut {
		writeJSON(stdout, p)
	} else {
		fmt.Fprintln(stdout, p.ID)
	}
	return ExitOK
}

func runCapture(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("capture", stderr)
	paneFlag := fs.String("pane", "", "pane ID or label")
	shortPane := fs.String("b", "", "pane ID or label (shorthand)")
	lines := fs.Int("lines", 0, "number of trailing lines (0 = all)")
	trim := fs.Bool("trim", false, "trim trailing blank lines")
	unwrap := fs.Bool("unwrap", false, "join soft-wrapped lines")
	format := fs.String("format", "text", "output format: text|vt")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	fmtNorm := strings.ToLower(strings.TrimSpace(*format))
	if fmtNorm != "" && fmtNorm != "text" && fmtNorm != "vt" {
		fmt.Fprintf(stderr, "invalid --format %q (want text or vt)\n", *format)
		return ExitUsage
	}
	target := firstNonEmpty(*shortPane, *paneFlag, fs.Arg(0), os.Getenv("GOTTA_PANE"))

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	res, err := cli.Capture(ctx, daemon.CaptureRequest{
		Target: target,
		Lines:  *lines,
		Trim:   *trim,
		Format: fmtNorm,
		Unwrap: *unwrap,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, res)
		return ExitOK
	}
	if res.Text != "" {
		fmt.Fprintln(stdout, res.Text)
	}
	return ExitOK
}

func runSend(ctx context.Context, opts globalOpts, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("send", stderr)
	paneFlag := fs.String("pane", "", "pane ID or label")
	shortPane := fs.String("b", "", "pane ID or label (shorthand)")
	enter := fs.Bool("enter", false, "append Enter (CR) after text")
	submit := fs.Bool("submit", false, "paste + CR unified submit for coding agents")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}

	target := firstNonEmpty(*shortPane, *paneFlag)
	var text string
	pos := fs.Args()
	switch {
	case target != "" && len(pos) > 0:
		text = strings.Join(pos, " ")
	case target == "" && len(pos) >= 2:
		target = pos[0]
		text = strings.Join(pos[1:], " ")
	case target == "" && len(pos) == 1:
		target = os.Getenv("GOTTA_PANE")
		if target == "" {
			target = pos[0]
		} else {
			text = pos[0]
		}
	}
	if text == "" && stdin != nil {
		if b, rerr := io.ReadAll(stdin); rerr == nil {
			text = string(b)
		}
	}
	if target == "" {
		fmt.Fprintln(stderr, "usage: gotta send [-b|--pane target] <text> [--enter|--submit]")
		return ExitUsage
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	if err := cli.Send(ctx, daemon.SendRequest{
		Target: target,
		Text:   text,
		Enter:  *enter,
		Submit: *submit,
	}); err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"ok": true, "target": target, "submit": *submit})
	}
	return ExitOK
}

func runSendKey(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("send-key", stderr)
	paneFlag := fs.String("pane", "", "pane ID or label")
	shortPane := fs.String("b", "", "pane ID or label (shorthand)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}

	target := firstNonEmpty(*shortPane, *paneFlag)
	keys := fs.Args()
	if target == "" && len(keys) >= 2 {
		target = keys[0]
		keys = keys[1:]
	} else if target == "" {
		target = os.Getenv("GOTTA_PANE")
	}
	if target == "" || len(keys) == 0 {
		fmt.Fprintln(stderr, "usage: gotta send-key [-b|--pane target] <key...>")
		return ExitUsage
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	if err := cli.SendKey(ctx, target, keys...); err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"ok": true, "target": target, "keys": keys})
	}
	return ExitOK
}

func runInspect(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("inspect", stderr)
	paneFlag := fs.String("pane", "", "pane ID or label")
	shortPane := fs.String("b", "", "pane ID or label (shorthand)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	target := firstNonEmpty(*shortPane, *paneFlag, fs.Arg(0), os.Getenv("GOTTA_PANE"))

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	p, err := cli.InspectPane(ctx, target)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, p)
		return ExitOK
	}
	fmt.Fprintf(stdout, "id=%s label=%q session=%s pid=%d running=%v exit=%d cols=%d rows=%d cwd=%q title=%q\n",
		p.ID, p.Label, p.SessionID, p.PID, p.Running, p.ExitCode, p.Cols, p.Rows, p.Cwd, p.Title)
	if p.Status.State != "" {
		fmt.Fprintf(stdout, "status: state=%s app=%s kind=%s title=%q msg=%q progress=%d\n",
			p.Status.State, p.Status.App, p.Status.Kind, p.Status.Title, p.Status.Msg, p.Status.Progress)
	}
	if len(p.SubStatuses) > 0 {
		for k, st := range p.SubStatuses {
			fmt.Fprintf(stdout, "  sub[%s]: state=%s app=%s kind=%s msg=%q\n", k, st.State, st.App, st.Kind, st.Msg)
		}
	}
	if p.ProgressState > 0 {
		fmt.Fprintf(stdout, "progress: state=%d value=%d\n", p.ProgressState, p.Progress)
	}
	if p.Resume != nil {
		fmt.Fprintf(stdout, "resume: argv=%v cwd=%q\n", p.Resume.Argv, p.Resume.Cwd)
	}
	return ExitOK
}

func runRename(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("rename", stderr)
	isSess := fs.Bool("session", false, "rename session instead of pane")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	if fs.NArg() < 2 {
		fmt.Fprintln(stderr, "usage: gotta rename [--session] <target> <new-label>")
		return ExitUsage
	}
	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	if *isSess {
		s, err := cli.RenameSession(ctx, fs.Arg(0), fs.Arg(1))
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitCodeForError(err)
		}
		if opts.jsonOut {
			writeJSON(stdout, s)
		} else {
			fmt.Fprintf(stdout, "%s label=%s\n", s.ID, s.Label)
		}
		return ExitOK
	}
	p, err := cli.RenamePane(ctx, fs.Arg(0), fs.Arg(1))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, p)
	} else {
		fmt.Fprintf(stdout, "%s label=%s\n", p.ID, p.Label)
	}
	return ExitOK
}

func runKill(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("kill", stderr)
	isSess := fs.Bool("session", false, "kill session instead of pane")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	target := firstNonEmpty(fs.Arg(0), os.Getenv("GOTTA_PANE"))
	if target == "" {
		fmt.Fprintln(stderr, "usage: gotta kill [--session] <target>")
		return ExitUsage
	}
	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	if *isSess {
		err = cli.KillSession(ctx, target)
	} else {
		err = cli.KillPane(ctx, target)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"ok": true, "target": target})
	}
	return ExitOK
}

func runResume(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	sub := "list"
	var rest []string
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	switch sub {
	case "list", "ls":
		list, err := cli.ListResumes(ctx)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitCodeForError(err)
		}
		if opts.quiet {
			for _, r := range list {
				fmt.Fprintln(stdout, r.ID)
			}
			return ExitOK
		}
		if opts.jsonOut {
			if list == nil {
				list = []daemon.ResumeInfo{}
			}
			writeJSON(stdout, list)
			return ExitOK
		}
		if len(list) == 0 {
			fmt.Fprintln(stdout, "(no saved OSC 7577 resume records)")
			return ExitOK
		}
		for _, r := range list {
			fmt.Fprintf(stdout, "%s\tlabel=%q\tcwd=%q\targv=%v\n", r.ID, r.Label, r.Cwd, r.Argv)
		}
		return ExitOK
	case "clear":
		id := ""
		if len(rest) > 0 {
			id = rest[0]
		}
		if err := cli.ClearResume(ctx, id); err != nil {
			fmt.Fprintln(stderr, err)
			return exitCodeForError(err)
		}
		if opts.jsonOut {
			writeJSON(stdout, map[string]bool{"ok": true})
		}
		return ExitOK
	default:
		req := daemon.RestoreResumeRequest{All: sub == "all"}
		if !req.All {
			req.ID = sub
		}
		panes, err := cli.RestoreResumes(ctx, req)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitCodeForError(err)
		}
		if opts.jsonOut {
			writeJSON(stdout, panes)
		} else {
			for _, p := range panes {
				fmt.Fprintf(stdout, "resumed %s label=%q\n", p.ID, p.Label)
			}
		}
		return ExitOK
	}
}

func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeNDJSON(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	_, err = w.Write(b)
	return err
}

func printHelp(w io.Writer) {
	fmt.Fprint(w, `gotta - Rex-parity persistent terminal multiplexer & agent control CLI

Usage:
  gotta [global flags] <command> [args...]

Global flags:
  -S, --server <host>     Target host ("local" or SSH host; defaults to $GOTTA_HOST or local)
      --state-dir <dir>   Override daemon state directory
      --json              Emit machine-readable JSON output
  -q, --quiet             Print resource IDs only
      --all               Include all sessions/events

Exit codes:
  0 success | 1 failure/timeout | 2 usage error | 3 not found/ambiguous | 4 daemon unreachable | 130 SIGINT

Commands:
  status                        Show daemon server status
  ls, ps                        List active and background panes
  new [label]                   Create a new persistent shell pane
  run [flags] [--] cmd          Run command in a daemon pane (--split left|right|above|below, --ratio, --env, --shell, --wait, --for)
  split [flags] [-- cmd]        Split a pane live in attached GUI and daemon
  capture [target]              Read VT screen/scrollback (--format text|vt, --unwrap, --trim, --lines N)
  wait [target]                 Wait for exit, --pattern <regex>, or --status <state> (--for DUR, --json)
  events                        Stream real-time daemon events (-s/--session, --all, --json NDJSON)
  send [target] <text>          Send literal text (--enter or --submit) to a pane
  send-key [target] <keys...>   Send named keys (Enter, Ctrl+C, Esc, Tab, Up, Down, ...)
  inspect [target]              Inspect pane metadata, OSC 7501 status hierarchy, progress, and OSC 7577 resume
  rename [--session] <t> <lbl>  Assign or update a pane or session label
  kill, close [--session] <t>   Terminate a pane or session
  focus <pane|next|prev|dir>    Focus a pane or direction in attached GUI
  zoom [--on|--off] [pane]      Toggle or set pane zoom in attached GUI
  swap <pane1> <pane2>          Swap two panes in attached GUI
  resize <pane> <cols> <rows>   Resize a pane PTY & screen buffer
  notify <title> [body]         Send a desktop notification via attached GUI
  open <url|path>               Open a URL or file path on the attached client
  whoami                        Show current server, host, session, pane, agent, and version context
  resume [list|all|id|clear]    List, clear, or policy-restore saved OSC 7577 programs
  agent ls|presets|inspect|send|approve|stop|rename|kill|run
  api list|describe|call        Self-documenting daemon RPC introspection & raw calls
  hosts ls|check [host...]      List ~/.ssh/config hosts and probe SSH/daemon reachability
  forward -L ... | open <port>  Auto-reconnecting SSH TCP port forwarding
  skill status|show|setup       Install, show, or remotely deploy Gotta SKILL.md & Claude hook
  server status|start|stop|logs|connect|install
  version                       Print version
`)
}
