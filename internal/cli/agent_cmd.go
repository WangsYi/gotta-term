package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/daemon"
)

func runAgent(ctx context.Context, opts globalOpts, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	sub := "list"
	var rest []string
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	switch sub {
	case "presets":
		return runAgentPresets(ctx, opts, stdout)
	case "list", "ls":
		return runAgentList(ctx, opts, rest, stdout, stderr)
	case "inspect":
		return runAgentInspect(ctx, opts, rest, stdout, stderr)
	case "send":
		return runAgentSend(ctx, opts, rest, stdin, stdout, stderr)
	case "approve":
		return runAgentApprove(ctx, opts, rest, stdout, stderr)
	case "stop":
		return runAgentStop(ctx, opts, rest, stdout, stderr)
	case "rename":
		return runAgentRename(ctx, opts, rest, stdout, stderr)
	case "kill", "close":
		return runAgentKill(ctx, opts, rest, stdout, stderr)
	case "run":
		return runAgentLaunch(ctx, opts, rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown `gotta agent` subcommand %q\n", sub)
		return ExitUsage
	}
}

func runAgentPresets(ctx context.Context, opts globalOpts, stdout io.Writer) int {
	list := agentcli.DetectLocal(ctx)
	if opts.quiet {
		for _, a := range list {
			fmt.Fprintln(stdout, a.Preset.ID)
		}
		return ExitOK
	}
	if opts.jsonOut {
		writeJSON(stdout, list)
		return ExitOK
	}
	printPresetsTable(stdout, list)
	return ExitOK
}

func runAgentList(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("agent ls", stderr)
	onlyPresets := fs.Bool("presets", false, "show local preset catalog only")
	onlyLive := fs.Bool("live", false, "show live daemon structured agents only")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	if *onlyPresets {
		return runAgentPresets(ctx, opts, stdout)
	}

	var live []daemon.AgentInfo
	cli, done, connErr := connectExisting(ctx, opts)
	if connErr == nil {
		defer done()
		if list, lerr := cli.ListAgents(ctx); lerr == nil {
			live = list
		}
	} else if *onlyLive {
		fmt.Fprintln(stderr, connErr)
		return exitCodeForError(connErr)
	}
	if live == nil {
		live = []daemon.AgentInfo{}
	}

	if *onlyLive {
		if opts.quiet {
			for _, a := range live {
				fmt.Fprintln(stdout, a.ID)
			}
			return ExitOK
		}
		if opts.jsonOut {
			writeJSON(stdout, live)
			return ExitOK
		}
		if len(live) == 0 {
			fmt.Fprintln(stdout, "(no active daemon agents)")
			return ExitOK
		}
		printLiveAgentsTable(stdout, live)
		return ExitOK
	}

	presets := agentcli.DetectLocal(ctx)
	if opts.quiet {
		for _, a := range live {
			fmt.Fprintln(stdout, a.ID)
		}
		return ExitOK
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{
			"agents":  live,
			"presets": presets,
		})
		return ExitOK
	}
	if len(live) > 0 {
		fmt.Fprintln(stdout, "LIVE DAEMON AGENTS:")
		printLiveAgentsTable(stdout, live)
		fmt.Fprintln(stdout)
	}
	fmt.Fprintln(stdout, "AGENT PRESETS:")
	printPresetsTable(stdout, presets)
	return ExitOK
}

func printLiveAgentsTable(stdout io.Writer, live []daemon.AgentInfo) {
	tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tLABEL\tAGENT\tSTATE\tAPPROVAL\tMODEL\tCWD")
	for _, a := range live {
		lbl := firstNonEmpty(a.Label, a.Title, "-")
		mdl := firstNonEmpty(a.Model, "-")
		appr := "-"
		if a.HasPendingApproval {
			appr = "pending"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			a.ID, lbl, a.AgentID, a.State, appr, mdl, a.Cwd)
	}
	_ = tw.Flush()
}

func printPresetsTable(stdout io.Writer, list []agentcli.DetectedAgent) {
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
}

func runAgentInspect(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("agent inspect", stderr)
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	target := firstNonEmpty(fs.Arg(0), os.Getenv("GOTTA_AGENT"))
	if target == "" {
		fmt.Fprintln(stderr, "usage: gotta agent inspect <id>")
		return ExitUsage
	}
	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	res, err := cli.InspectAgent(ctx, target)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, res)
		return ExitOK
	}
	a := res.Info
	fmt.Fprintf(stdout, "id=%s label=%q agent=%s protocol=%s state=%s model=%q running=%v cwd=%q\n",
		a.ID, a.Label, a.AgentID, a.Protocol, a.State, a.Model, a.Running, a.Cwd)
	if a.Activity != "" {
		fmt.Fprintf(stdout, "activity: %s\n", a.Activity)
	}
	if pa := res.Snapshot.PendingApproval; pa != nil {
		fmt.Fprintf(stdout, "pending_approval: id=%s tool=%s text=%q\n", pa.ApprovalID, pa.ToolName, pa.Text)
	}
	return ExitOK
}

func runAgentSend(ctx context.Context, opts globalOpts, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("agent send", stderr)
	steer := fs.Bool("steer", false, "send as steering message during active turn")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	pos := fs.Args()
	var target, prompt string
	switch {
	case len(pos) >= 2:
		target = pos[0]
		prompt = strings.Join(pos[1:], " ")
	case len(pos) == 1:
		target = pos[0]
		if stdin != nil {
			if b, err := io.ReadAll(stdin); err == nil {
				prompt = strings.TrimSpace(string(b))
			}
		}
	}
	if target == "" || prompt == "" {
		fmt.Fprintln(stderr, "usage: gotta agent send <id> <prompt>")
		return ExitUsage
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	if _, err := cli.AgentAction(ctx, target, agentproto.ProxyActionRequest{
		Action: "send_prompt",
		Text:   prompt,
		Steer:  *steer,
	}); err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"ok": true, "target": target})
	}
	return ExitOK
}

func runAgentApprove(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("agent approve", stderr)
	optionID := fs.String("option", "", "explicit approval option ID")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(stderr, "usage: gotta agent approve <id> [allow|deny]")
		return ExitUsage
	}
	target := fs.Arg(0)
	allow := true
	if fs.NArg() >= 2 {
		switch strings.ToLower(strings.TrimSpace(fs.Arg(1))) {
		case "allow", "yes", "y", "approve", "true":
			allow = true
		case "deny", "no", "n", "reject", "false":
			allow = false
		default:
			fmt.Fprintf(stderr, "invalid approval decision %q (want allow or deny)\n", fs.Arg(1))
			return ExitUsage
		}
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	insp, err := cli.InspectAgent(ctx, target)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if insp.Snapshot.PendingApproval == nil {
		fmt.Fprintf(stderr, "agent %s has no pending approval\n", insp.Info.ID)
		return ExitFailure
	}
	pa := insp.Snapshot.PendingApproval
	optID := strings.TrimSpace(*optionID)
	label := "Allow"
	if !allow {
		label = "Deny"
	}
	if optID == "" {
		for _, opt := range pa.Options {
			if allow && (opt.Kind == "allow_once" || opt.Kind == "allow_always") {
				optID = opt.ID
				if opt.Label != "" {
					label = opt.Label
				}
				break
			}
			if !allow && opt.Kind == "reject" {
				optID = opt.ID
				if opt.Label != "" {
					label = opt.Label
				}
				break
			}
		}
	}

	if _, err := cli.AgentAction(ctx, insp.Info.ID, agentproto.ProxyActionRequest{
		Action:     "respond_approval",
		ApprovalID: pa.ApprovalID,
		OptionID:   optID,
		Label:      label,
		Allow:      allow,
	}); err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"ok": true, "agent_id": insp.Info.ID, "approval_id": pa.ApprovalID, "allow": allow})
	} else {
		fmt.Fprintf(stdout, "%s approval=%s allow=%v\n", insp.Info.ID, pa.ApprovalID, allow)
	}
	return ExitOK
}

func runAgentStop(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("agent stop", stderr)
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	target := firstNonEmpty(fs.Arg(0), os.Getenv("GOTTA_AGENT"))
	if target == "" {
		fmt.Fprintln(stderr, "usage: gotta agent stop <id>")
		return ExitUsage
	}
	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	if _, err := cli.AgentAction(ctx, target, agentproto.ProxyActionRequest{Action: "cancel"}); err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"ok": true, "target": target})
	}
	return ExitOK
}

func runAgentRename(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("agent rename", stderr)
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	if fs.NArg() < 2 {
		fmt.Fprintln(stderr, "usage: gotta agent rename <id> <title>")
		return ExitUsage
	}
	target := fs.Arg(0)
	title := strings.Join(fs.Args()[1:], " ")

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	info, err := cli.RenameAgent(ctx, target, title)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, info)
	} else {
		fmt.Fprintf(stdout, "%s label=%s\n", info.ID, info.Label)
	}
	return ExitOK
}

func runAgentKill(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("agent kill", stderr)
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	target := firstNonEmpty(fs.Arg(0), os.Getenv("GOTTA_AGENT"))
	if target == "" {
		fmt.Fprintln(stderr, "usage: gotta agent kill <id>")
		return ExitUsage
	}
	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	if err := cli.KillAgent(ctx, target); err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"ok": true, "target": target})
	}
	return ExitOK
}

func runAgentLaunch(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("agent run", stderr)
	cwd := fs.String("cwd", "", "working directory")
	label := fs.String("label", "", "pane label")
	sess := fs.String("session", "", "session ID or label")
	splitDir := fs.String("split", "", "open live GUI split: left|right|above|below")
	ratio := fs.Float64("ratio", 0, "split ratio in [0.1, 0.9]")
	yolo := fs.Bool("yolo", false, "pass preset YOLO/unattended flags")
	prompt := fs.String("prompt", "", "initial prompt to pass to the agent")
	focus := fs.Bool("focus", true, "focus split pane")
	var envs stringSliceFlag
	fs.Var(&envs, "env", "extra environment variable KEY=VALUE (repeatable)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(stderr, "usage: gotta agent run <preset> [--cwd DIR] [--label NAME] [--yolo] [--prompt ...]")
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

	presetID := fs.Arg(0)
	det, ok := agentcli.ResolvePreset(presetID)
	if !ok {
		fmt.Fprintf(stderr, "unknown agent preset %q\n", presetID)
		return ExitUsage
	}
	if opts.server == "local" && !det.Installed {
		fmt.Fprintf(stderr, "%s (%s) is not installed locally\n", det.Preset.Name, det.Preset.ID)
		return ExitFailure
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
		return exitCodeForError(err)
	}
	defer done()

	p, err := cli.CreatePane(ctx, daemon.CreatePaneRequest{
		Session: *sess,
		Label:   *label,
		Command: cmd,
		Cwd:     *cwd,
		Env:     envs,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if *splitDir != "" {
		_ = cli.EmitUIAction(ctx, daemon.UIAction{
			Kind:         "split",
			SessionID:    p.SessionID,
			PaneID:       p.ID,
			SourcePaneID: os.Getenv("GOTTA_PANE"),
			SplitDir:     *splitDir,
			Ratio:        *ratio,
			Focus:        *focus,
		})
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
