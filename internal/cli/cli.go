// Package cli implements Gotta's Rex-style programmatic command-line interface
// (`status`, `ls`, `new`, `run`, `split`, `capture`, `wait`, `send`, `send-key`,
// `inspect`, `rename`, `close`, `kill`, `resume`, `agent`, `skill`, `server`).
package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"gotta/internal/agentcli"
	"gotta/internal/config"
	"gotta/internal/daemon"
	"gotta/internal/settings"
	"gotta/internal/sshconn"
)

type globalOpts struct {
	server   string
	jsonOut  bool
	stateDir string
}

// IsCLICommand reports whether argv[1] invokes a programmatic CLI subcommand
// rather than launching the GUI window.
func IsCLICommand(arg string) bool {
	switch arg {
	case "-h", "--help", "-v", "--version",
		"-S", "--server", "--json", "--state-dir",
		"status", "ls", "ps", "new", "run", "split",
		"capture", "wait", "send", "send-key", "inspect",
		"rename", "close", "kill", "resume",
		"agent", "skill", "server", "version", "help":
		return true
	}
	return strings.HasPrefix(arg, "--server=") || strings.HasPrefix(arg, "--state-dir=")
}

// Run executes the programmatic Gotta CLI and returns a process exit code.
func Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	opts, sub, rest, err := parseGlobal(args)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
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
		return 0
	case "version", "-v", "--version":
		if opts.jsonOut {
			writeJSON(stdout, map[string]string{"version": config.CurrentVersion()})
		} else {
			fmt.Fprintf(stdout, "gotta v%s\n", config.CurrentVersion())
		}
		return 0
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
	case "resume":
		return runResume(ctx, opts, rest, stdout, stderr)
	case "agent":
		return runAgent(ctx, opts, rest, stdout, stderr)
	case "skill":
		return runSkill(opts, rest, stdout, stderr)
	case "server":
		return runServer(ctx, opts, rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "gotta: unknown command %q (try `gotta help`)\n", sub)
		return 2
	}
}

func parseGlobal(args []string) (opts globalOpts, sub string, rest []string, err error) {
	var rem []string
	afterDash := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			afterDash = true
			rem = append(rem, args[i:]...)
			break
		}
		if afterDash {
			rem = append(rem, a)
			continue
		}
		switch {
		case a == "--json":
			opts.jsonOut = true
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

func connectExisting(ctx context.Context, opts globalOpts) (*daemon.Client, func(), error) {
	if opts.server == "" || opts.server == "local" {
		cli, err := daemon.DialStateDir(ctx, opts.stateDir)
		if err != nil {
			return nil, nil, err
		}
		return cli, func() { _ = cli.Close() }, nil
	}
	return connectRemote(ctx, opts)
}

func ensureClient(ctx context.Context, opts globalOpts) (*daemon.Client, func(), error) {
	if opts.server == "" || opts.server == "local" {
		autoResume := settings.Current().Values().DaemonAutoResume
		cli, err := daemon.EnsureLocal(ctx, daemon.EnsureOpts{
			StateDir:   opts.stateDir,
			AutoResume: autoResume,
		})
		if err != nil {
			return nil, nil, err
		}
		return cli, func() { _ = cli.Close() }, nil
	}
	return connectRemote(ctx, opts)
}

func connectRemote(ctx context.Context, opts globalOpts) (*daemon.Client, func(), error) {
	sc := sshconn.NewClient(opts.server, "", nil)
	if err := sc.Dial(ctx, nil); err != nil {
		_ = sc.Close()
		return nil, nil, fmt.Errorf("ssh dial %s: %w", opts.server, err)
	}
	autoDeploy := true
	if dir, err := config.Dir(); err == nil && dir != "" {
		// Read current setting when initialized, otherwise default true.
		_ = dir
	}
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

func runStatus(ctx context.Context, opts globalOpts, stdout, stderr io.Writer) int {
	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		if opts.jsonOut {
			writeJSON(stdout, map[string]any{"running": false, "host": opts.server, "error": err.Error()})
			return 0
		}
		fmt.Fprintf(stdout, "daemon (%s): stopped (%v)\n", opts.server, err)
		return 1
	}
	defer done()
	info, err := cli.ServerInfo(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"running": true, "server": info})
		return 0
	}
	fmt.Fprintf(stdout, "daemon (%s): running pid=%d addr=%s sessions=%d panes=%d resumes=%d version=%s\n",
		info.Host, info.PID, info.Addr, info.Sessions, info.Panes, info.Resumes, info.Version)
	return 0
}

func runList(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("ls", stderr)
	sessFilter := fs.String("session", "", "filter by session ID or label")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		if opts.jsonOut {
			writeJSON(stdout, []daemon.PaneInfo{})
			return 0
		}
		fmt.Fprintln(stderr, "daemon not running (run `gotta server start` or `gotta new`)")
		return 1
	}
	defer done()

	panes, err := cli.ListPanes(ctx, *sessFilter)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if opts.jsonOut {
		if panes == nil {
			panes = []daemon.PaneInfo{}
		}
		writeJSON(stdout, panes)
		return 0
	}
	if len(panes) == 0 {
		fmt.Fprintln(stdout, "(no panes)")
		return 0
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
	return 0
}

func runNew(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("new", stderr)
	cwd := fs.String("cwd", "", "working directory")
	sh := fs.String("shell", "", "shell name (pwsh, powershell, gitbash, wsl:<distro>, or binary)")
	sess := fs.String("session", "", "session ID or label")
	label := fs.String("label", "", "pane label")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *label == "" && fs.NArg() > 0 {
		*label = fs.Arg(0)
	}
	cli, done, err := ensureClient(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer done()

	p, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
		Session: *sess,
		Label:   *label,
		Shell:   *sh,
		Cwd:     *cwd,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if opts.jsonOut {
		writeJSON(stdout, p)
	} else {
		fmt.Fprintln(stdout, p.ID)
	}
	return 0
}

func runExec(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("run", stderr)
	label := fs.String("label", "", "label to assign to the created pane")
	sess := fs.String("session", "", "session ID or label")
	splitDir := fs.String("split", "", "open live GUI split next to source pane: right|below")
	sourcePane := fs.String("pane", "", "source pane ID/label for --split (defaults to $GOTTA_PANE)")
	cwd := fs.String("cwd", "", "working directory")
	focus := fs.Bool("focus", true, "focus the split pane in GUI")
	keepOpen := fs.Bool("keep-open", false, "keep pane metadata/capture after process exits")
	waitExit := fs.Bool("wait", false, "wait for command completion")
	timeoutSec := fs.Int("timeout", 0, "wait timeout in seconds (0 = unlimited)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cmdArgs := fs.Args()
	if len(cmdArgs) == 0 {
		fmt.Fprintln(stderr, "usage: gotta run [flags] [--] <command...>")
		return 2
	}
	if *splitDir != "" && *splitDir != "right" && *splitDir != "below" {
		fmt.Fprintf(stderr, "invalid --split %q (want right or below)\n", *splitDir)
		return 2
	}

	cli, done, err := ensureClient(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer done()

	p, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
		Session:  *sess,
		Label:    *label,
		Command:  cmdArgs,
		Cwd:      *cwd,
		KeepOpen: *keepOpen,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}

	if *splitDir != "" {
		src := *sourcePane
		if src == "" {
			src = os.Getenv("GOTTA_PANE")
		}
		_ = cli.EmitUIAction(ctx, daemon.UIAction{
			Kind:         "split",
			SessionID:    p.SessionID,
			PaneID:       p.ID,
			SourcePaneID: src,
			SplitDir:     *splitDir,
			Focus:        *focus,
		})
	}

	if *waitExit {
		var timeoutMs int64
		if *timeoutSec > 0 {
			timeoutMs = int64(*timeoutSec) * 1000
		}
		wres, werr := cli.Wait(ctx, daemon.WaitRequest{Target: p.ID, TimeoutMs: timeoutMs})
		if werr != nil {
			fmt.Fprintln(stderr, werr)
			return 1
		}
		if opts.jsonOut {
			insp, _ := cli.InspectPane(ctx, p.ID)
			writeJSON(stdout, map[string]any{"pane": insp, "exit_code": wres.ExitCode})
		} else {
			fmt.Fprintf(stdout, "%s exit=%d\n", p.ID, wres.ExitCode)
		}
		return wres.ExitCode
	}

	if opts.jsonOut {
		writeJSON(stdout, p)
	} else {
		fmt.Fprintln(stdout, p.ID)
	}
	return 0
}

func runSplit(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("split", stderr)
	splitDir := fs.String("split", "right", "split direction: right|below")
	label := fs.String("label", "", "label for the new pane")
	sess := fs.String("session", "", "session ID or label")
	sourcePane := fs.String("pane", "", "source pane ID/label (defaults to $GOTTA_PANE)")
	cwd := fs.String("cwd", "", "working directory")
	sh := fs.String("shell", "", "shell name")
	focus := fs.Bool("focus", true, "focus the split pane")
	keepOpen := fs.Bool("keep-open", false, "keep pane after exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *splitDir != "right" && *splitDir != "below" {
		fmt.Fprintf(stderr, "invalid --split %q (want right or below)\n", *splitDir)
		return 2
	}

	cli, done, err := ensureClient(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer done()

	src := *sourcePane
	if src == "" {
		src = os.Getenv("GOTTA_PANE")
	}
	sessionTarget := *sess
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
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}

	_ = cli.EmitUIAction(ctx, daemon.UIAction{
		Kind:         "split",
		SessionID:    p.SessionID,
		PaneID:       p.ID,
		SourcePaneID: src,
		SplitDir:     *splitDir,
		Focus:        *focus,
	})

	if opts.jsonOut {
		writeJSON(stdout, p)
	} else {
		fmt.Fprintln(stdout, p.ID)
	}
	return 0
}

func runCapture(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("capture", stderr)
	paneFlag := fs.String("pane", "", "pane ID or label")
	shortPane := fs.String("b", "", "pane ID or label (shorthand)")
	lines := fs.Int("lines", 0, "number of trailing lines (0 = all)")
	trim := fs.Bool("trim", false, "trim trailing blank lines")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	target := firstNonEmpty(*shortPane, *paneFlag, fs.Arg(0), os.Getenv("GOTTA_PANE"))

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer done()

	res, err := cli.Capture(ctx, daemon.CaptureRequest{
		Target: target,
		Lines:  *lines,
		Trim:   *trim,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if opts.jsonOut {
		writeJSON(stdout, res)
		return 0
	}
	if res.Text != "" {
		fmt.Fprintln(stdout, res.Text)
	}
	return 0
}

func runWait(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("wait", stderr)
	paneFlag := fs.String("pane", "", "pane ID or label")
	shortPane := fs.String("b", "", "pane ID or label (shorthand)")
	timeoutSec := fs.Int("timeout", 0, "timeout in seconds (0 = unlimited)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	target := firstNonEmpty(*shortPane, *paneFlag, fs.Arg(0))
	if target == "" {
		fmt.Fprintln(stderr, "usage: gotta wait [-b|--pane] <target> [--timeout sec]")
		return 2
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer done()

	var timeoutMs int64
	if *timeoutSec > 0 {
		timeoutMs = int64(*timeoutSec) * 1000
	}
	res, err := cli.Wait(ctx, daemon.WaitRequest{Target: target, TimeoutMs: timeoutMs})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if opts.jsonOut {
		writeJSON(stdout, res)
	} else {
		fmt.Fprintf(stdout, "%s exit=%d\n", res.PaneID, res.ExitCode)
	}
	return res.ExitCode
}

func runSend(ctx context.Context, opts globalOpts, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("send", stderr)
	paneFlag := fs.String("pane", "", "pane ID or label")
	shortPane := fs.String("b", "", "pane ID or label (shorthand)")
	enter := fs.Bool("enter", false, "append Enter (CR) after text")
	if err := fs.Parse(args); err != nil {
		return 2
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
		fmt.Fprintln(stderr, "usage: gotta send [-b|--pane target] <text> [--enter]")
		return 2
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer done()

	if err := cli.Send(ctx, daemon.SendRequest{Target: target, Text: text, Enter: *enter}); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"ok": true, "target": target})
	}
	return 0
}

func runSendKey(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("send-key", stderr)
	paneFlag := fs.String("pane", "", "pane ID or label")
	shortPane := fs.String("b", "", "pane ID or label (shorthand)")
	if err := fs.Parse(args); err != nil {
		return 2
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
		return 2
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer done()

	if err := cli.SendKey(ctx, target, keys...); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"ok": true, "target": target, "keys": keys})
	}
	return 0
}

func runInspect(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("inspect", stderr)
	paneFlag := fs.String("pane", "", "pane ID or label")
	shortPane := fs.String("b", "", "pane ID or label (shorthand)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	target := firstNonEmpty(*shortPane, *paneFlag, fs.Arg(0), os.Getenv("GOTTA_PANE"))

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer done()

	p, err := cli.InspectPane(ctx, target)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if opts.jsonOut {
		writeJSON(stdout, p)
		return 0
	}
	fmt.Fprintf(stdout, "id=%s label=%q session=%s pid=%d running=%v exit=%d cwd=%q title=%q\n",
		p.ID, p.Label, p.SessionID, p.PID, p.Running, p.ExitCode, p.Cwd, p.Title)
	if p.Status.State != "" {
		fmt.Fprintf(stdout, "status: state=%s app=%s kind=%s msg=%q\n",
			p.Status.State, p.Status.App, p.Status.Kind, p.Status.Msg)
	}
	if p.Resume != nil {
		fmt.Fprintf(stdout, "resume: argv=%v cwd=%q\n", p.Resume.Argv, p.Resume.Cwd)
	}
	return 0
}

func runRename(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("rename", stderr)
	isSess := fs.Bool("session", false, "rename session instead of pane")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 2 {
		fmt.Fprintln(stderr, "usage: gotta rename [--session] <target> <new-label>")
		return 2
	}
	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer done()

	if *isSess {
		s, err := cli.RenameSession(ctx, fs.Arg(0), fs.Arg(1))
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if opts.jsonOut {
			writeJSON(stdout, s)
		} else {
			fmt.Fprintf(stdout, "%s label=%s\n", s.ID, s.Label)
		}
		return 0
	}
	p, err := cli.RenamePane(ctx, fs.Arg(0), fs.Arg(1))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if opts.jsonOut {
		writeJSON(stdout, p)
	} else {
		fmt.Fprintf(stdout, "%s label=%s\n", p.ID, p.Label)
	}
	return 0
}

func runKill(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("kill", stderr)
	isSess := fs.Bool("session", false, "kill session instead of pane")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	target := firstNonEmpty(fs.Arg(0), os.Getenv("GOTTA_PANE"))
	if target == "" {
		fmt.Fprintln(stderr, "usage: gotta kill [--session] <target>")
		return 2
	}
	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer done()

	if *isSess {
		err = cli.KillSession(ctx, target)
	} else {
		err = cli.KillPane(ctx, target)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"ok": true, "target": target})
	}
	return 0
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
		return 1
	}
	defer done()

	switch sub {
	case "list", "ls":
		list, err := cli.ListResumes(ctx)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if opts.jsonOut {
			if list == nil {
				list = []daemon.ResumeInfo{}
			}
			writeJSON(stdout, list)
			return 0
		}
		if len(list) == 0 {
			fmt.Fprintln(stdout, "(no saved OSC 7577 resume records)")
			return 0
		}
		for _, r := range list {
			fmt.Fprintf(stdout, "%s\tlabel=%q\tcwd=%q\targv=%v\n", r.ID, r.Label, r.Cwd, r.Argv)
		}
		return 0
	case "clear":
		id := ""
		if len(rest) > 0 {
			id = rest[0]
		}
		if err := cli.ClearResume(ctx, id); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if opts.jsonOut {
			writeJSON(stdout, map[string]bool{"ok": true})
		}
		return 0
	default:
		req := daemon.RestoreResumeRequest{All: sub == "all"}
		if !req.All {
			req.ID = sub
		}
		panes, err := cli.RestoreResumes(ctx, req)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if opts.jsonOut {
			writeJSON(stdout, panes)
		} else {
			for _, p := range panes {
				fmt.Fprintf(stdout, "resumed %s label=%q\n", p.ID, p.Label)
			}
		}
		return 0
	}
}

func runAgent(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	sub := "list"
	var rest []string
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	switch sub {
	case "list", "ls":
		list := agentcli.DetectLocal(ctx)
		if opts.jsonOut {
			writeJSON(stdout, list)
			return 0
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tINSTALLED\tOSC7501\tPATH")
		for _, a := range list {
			p := a.Path
			if p == "" {
				p = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%v\t%v\t%s\n", a.Preset.ID, a.Preset.Name, a.Installed, a.Preset.SupportsOSC7501, p)
		}
		_ = tw.Flush()
		return 0
	case "run":
		fs := newFlagSet("agent run", stderr)
		cwd := fs.String("cwd", "", "working directory")
		label := fs.String("label", "", "pane label")
		sess := fs.String("session", "", "session ID or label")
		splitDir := fs.String("split", "", "open live GUI split: right|below")
		yolo := fs.Bool("yolo", false, "pass preset YOLO/unattended flags")
		prompt := fs.String("prompt", "", "initial prompt to pass to the agent")
		focus := fs.Bool("focus", true, "focus split pane")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		if fs.NArg() == 0 {
			fmt.Fprintln(stderr, "usage: gotta agent run <preset> [--cwd DIR] [--label NAME] [--yolo] [--prompt ...]")
			return 2
		}
		presetID := fs.Arg(0)
		det, ok := agentcli.ResolvePreset(presetID)
		if !ok {
			fmt.Fprintf(stderr, "unknown agent preset %q\n", presetID)
			return 2
		}
		if opts.server == "local" && !det.Installed {
			fmt.Fprintf(stderr, "%s (%s) is not installed locally\n", det.Preset.Name, det.Preset.ID)
			return 1
		}
		cmd := agentcli.BuildCommand(det.Preset, det.Path, agentcli.LaunchOptions{
			Yolo:      *yolo,
			Prompt:    *prompt,
			ExtraArgs: fs.Args()[1:],
		})
		if *label == "" {
			*label = det.Preset.ID
		}
		cli, done, err := ensureClient(ctx, opts)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		defer done()

		p, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
			Session: *sess,
			Label:   *label,
			Command: cmd,
			Cwd:     *cwd,
		})
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if *splitDir != "" {
			_ = cli.EmitUIAction(ctx, daemon.UIAction{
				Kind:         "split",
				SessionID:    p.SessionID,
				PaneID:       p.ID,
				SourcePaneID: os.Getenv("GOTTA_PANE"),
				SplitDir:     *splitDir,
				Focus:        *focus,
			})
		}
		if opts.jsonOut {
			writeJSON(stdout, p)
		} else {
			fmt.Fprintln(stdout, p.ID)
		}
		return 0
	default:
		fmt.Fprintf(stderr, "unknown `gotta agent` subcommand %q\n", sub)
		return 2
	}
}

func runSkill(opts globalOpts, args []string, stdout, stderr io.Writer) int {
	sub := "status"
	var rest []string
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	switch sub {
	case "status":
		st := agentcli.SkillStatus("")
		if opts.jsonOut {
			writeJSON(stdout, st)
			return 0
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "AGENT\tNAME\tINSTALLED\tCURRENT\tPATH")
		for _, s := range st {
			fmt.Fprintf(tw, "%s\t%s\t%v\t%v\t%s\n", s.Agent, s.Name, s.Installed, s.Current, s.Path)
		}
		_ = tw.Flush()
		return 0
	case "setup":
		fs := newFlagSet("skill setup", stderr)
		agentList := fs.String("agent", "all", "comma-separated agent ids or all")
		dryRun := fs.Bool("dry-run", false, "preview changes without writing files")
		uninstall := fs.Bool("uninstall", false, "remove installed Gotta skills")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		res, err := agentcli.SetupSkills("", agentcli.SkillSetupOptions{
			Agents:    strings.Split(*agentList, ","),
			DryRun:    *dryRun,
			Uninstall: *uninstall,
		})
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if opts.jsonOut {
			writeJSON(stdout, res)
			return 0
		}
		for _, r := range res {
			fmt.Fprintf(stdout, "%-10s %-10s %s\n", r.Agent, r.Action, r.Path)
		}
		return 0
	default:
		fmt.Fprintf(stderr, "unknown `gotta skill` subcommand %q (want setup|status)\n", sub)
		return 2
	}
}

func runServer(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	sub := "status"
	var rest []string
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	switch sub {
	case "status":
		return runStatus(ctx, opts, stdout, stderr)
	case "start":
		cli, done, err := ensureClient(ctx, opts)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		defer done()
		info, _ := cli.ServerInfo(ctx)
		if opts.jsonOut {
			writeJSON(stdout, info)
		} else if info != nil {
			fmt.Fprintf(stdout, "started (%s) pid=%d addr=%s\n", info.Host, info.PID, info.Addr)
		}
		return 0
	case "stop":
		cli, done, err := connectExisting(ctx, opts)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		defer done()
		if err := cli.Shutdown(ctx); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if opts.jsonOut {
			writeJSON(stdout, map[string]bool{"stopped": true})
		} else {
			fmt.Fprintln(stdout, "stopped")
		}
		return 0
	case "connect":
		if len(rest) == 0 {
			fmt.Fprintln(stderr, "usage: gotta server connect <ssh-host>")
			return 2
		}
		opts.server = rest[0]
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cli, done, err := connectRemote(cctx, opts)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		defer done()
		info, _ := cli.ServerInfo(cctx)
		if opts.jsonOut {
			writeJSON(stdout, info)
		} else if info != nil {
			fmt.Fprintf(stdout, "connected %s pid=%d panes=%d\n", info.Host, info.PID, info.Panes)
		}
		return 0
	default:
		fmt.Fprintf(stderr, "unknown `gotta server` subcommand %q\n", sub)
		return 2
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

func printHelp(w io.Writer) {
	fmt.Fprint(w, `gotta - Rex-style persistent terminal multiplexer & agent control CLI

Usage:
  gotta [global flags] <command> [args...]

Global flags:
  -S, --server <host>     Target host ("local" or SSH host; defaults to $GOTTA_HOST or local)
      --state-dir <dir>   Override daemon state directory
      --json              Emit machine-readable JSON output

Commands:
  status                  Show daemon server status
  ls, ps                  List active and background panes
  new [label]             Create a new persistent shell pane
  run [flags] [--] cmd    Run command in a daemon pane (supports --label, --split, --wait)
  split [flags] [-- cmd]  Split a pane live in attached GUI and daemon
  capture [target]        Read plain-text screen and scrollback output
  wait [target]           Wait until a pane exits and return its exit code
  send [target] <text>    Send text (optional --enter) to a pane
  send-key [target] keys  Send named keys (Enter, Ctrl+C, Esc, Up, Down, ...)
  inspect [target]        Inspect pane metadata, OSC 7501 status, and OSC 7577 resume
  rename <target> <label> Assign or update a pane (or --session) label
  kill, close <target>    Terminate a pane (or --session)
  resume [list|all|id]    List or restore saved OSC 7577 programs
  agent list|run          Detect external coding-agent CLIs or launch one
  skill setup|status      Install or inspect Gotta SKILL.md for Claude/Codex/Gemini/OpenCode/Pi
  server start|stop|status|connect <host>
  version                 Print version
`)
}
