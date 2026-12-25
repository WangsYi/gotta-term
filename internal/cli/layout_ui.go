package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"gotta/internal/config"
	"gotta/internal/daemon"
)

func runFocus(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("focus", stderr)
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	target := strings.TrimSpace(fs.Arg(0))
	if target == "" {
		fmt.Fprintln(stderr, "usage: gotta focus <pane|next|prev|left|right|up|down>")
		return ExitUsage
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	act := daemon.UIAction{
		Kind:         "focus",
		SourcePaneID: os.Getenv("GOTTA_PANE"),
		Focus:        true,
	}
	switch strings.ToLower(target) {
	case "next", "prev", "left", "right", "up", "down":
		act.TargetPaneID = strings.ToLower(target)
	default:
		p, err := cli.InspectPane(ctx, target)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitCodeForError(err)
		}
		act.SessionID = p.SessionID
		act.PaneID = p.ID
		act.TargetPaneID = p.ID
	}

	if err := cli.EmitUIAction(ctx, act); err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, act)
	} else {
		fmt.Fprintln(stdout, act.TargetPaneID)
	}
	return ExitOK
}

func runZoom(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("zoom", stderr)
	on := fs.Bool("on", false, "enable zoom")
	off := fs.Bool("off", false, "disable zoom")
	paneFlag := fs.String("pane", "", "pane ID or label")
	shortPane := fs.String("b", "", "pane ID or label (shorthand)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	if *on && *off {
		fmt.Fprintln(stderr, "gotta zoom: --on and --off are mutually exclusive")
		return ExitUsage
	}
	mode := ""
	if *on {
		mode = "on"
	} else if *off {
		mode = "off"
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	target := firstNonEmpty(*shortPane, *paneFlag, fs.Arg(0), os.Getenv("GOTTA_PANE"))
	act := daemon.UIAction{
		Kind:     "zoom",
		ZoomMode: mode,
	}
	if target != "" {
		p, err := cli.InspectPane(ctx, target)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitCodeForError(err)
		}
		act.SessionID = p.SessionID
		act.PaneID = p.ID
	}

	if err := cli.EmitUIAction(ctx, act); err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, act)
	}
	return ExitOK
}

func runSwap(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("swap", stderr)
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	if fs.NArg() < 2 {
		fmt.Fprintln(stderr, "usage: gotta swap <pane1> <pane2>")
		return ExitUsage
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	p1, err := cli.InspectPane(ctx, fs.Arg(0))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	p2, err := cli.InspectPane(ctx, fs.Arg(1))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}

	act := daemon.UIAction{
		Kind:         "swap",
		SessionID:    p1.SessionID,
		PaneID:       p1.ID,
		SourcePaneID: p1.ID,
		TargetPaneID: p2.ID,
	}
	if err := cli.EmitUIAction(ctx, act); err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, act)
	} else {
		fmt.Fprintf(stdout, "swapped %s <-> %s\n", p1.ID, p2.ID)
	}
	return ExitOK
}

func runResize(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("resize", stderr)
	paneFlag := fs.String("pane", "", "pane ID or label")
	shortPane := fs.String("b", "", "pane ID or label (shorthand)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}

	target := firstNonEmpty(*shortPane, *paneFlag)
	pos := fs.Args()
	var colsStr, rowsStr string
	switch {
	case target != "" && len(pos) >= 2:
		colsStr, rowsStr = pos[0], pos[1]
	case target == "" && len(pos) >= 3:
		target, colsStr, rowsStr = pos[0], pos[1], pos[2]
	case target == "" && len(pos) == 2:
		target = os.Getenv("GOTTA_PANE")
		colsStr, rowsStr = pos[0], pos[1]
	}
	if target == "" || colsStr == "" || rowsStr == "" {
		fmt.Fprintln(stderr, "usage: gotta resize [-b|--pane target] <pane> <cols> <rows>")
		return ExitUsage
	}
	cols, err1 := strconv.Atoi(colsStr)
	rows, err2 := strconv.Atoi(rowsStr)
	if err1 != nil || err2 != nil || cols <= 0 || rows <= 0 {
		fmt.Fprintf(stderr, "invalid dimensions cols=%q rows=%q (must be positive integers)\n", colsStr, rowsStr)
		return ExitUsage
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	if err := cli.ResizePane(ctx, daemon.ResizeRequest{
		Target: target,
		Cols:   cols,
		Rows:   rows,
	}); err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"ok": true, "target": target, "cols": cols, "rows": rows})
	} else {
		fmt.Fprintf(stdout, "%s %dx%d\n", target, cols, rows)
	}
	return ExitOK
}

func runNotify(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("notify", stderr)
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(stderr, "usage: gotta notify <title> [body...]")
		return ExitUsage
	}
	title := fs.Arg(0)
	body := ""
	if fs.NArg() > 1 {
		body = strings.Join(fs.Args()[1:], " ")
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	act := daemon.UIAction{
		Kind:      "notify",
		SessionID: os.Getenv("GOTTA_SESSION"),
		PaneID:    os.Getenv("GOTTA_PANE"),
		Title:     title,
		Body:      body,
	}
	if err := cli.EmitUIAction(ctx, act); err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, act)
	}
	return ExitOK
}

func runOpen(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("open", stderr)
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(stderr, "usage: gotta open <url|path>")
		return ExitUsage
	}
	target := fs.Arg(0)

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	act := daemon.UIAction{
		Kind:      "open",
		SessionID: os.Getenv("GOTTA_SESSION"),
		PaneID:    os.Getenv("GOTTA_PANE"),
		URL:       target,
	}
	if err := cli.EmitUIAction(ctx, act); err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, act)
	}
	return ExitOK
}

func runWhoami(ctx context.Context, opts globalOpts, stdout, stderr io.Writer) int {
	info := struct {
		Version    string             `json:"version"`
		Host       string             `json:"host"`
		ServerAddr string             `json:"server_addr,omitempty"`
		SessionID  string             `json:"session_id,omitempty"`
		PaneID     string             `json:"pane_id,omitempty"`
		AgentID    string             `json:"agent_id,omitempty"`
		Connected  bool               `json:"connected"`
		Server     *daemon.ServerInfo `json:"server,omitempty"`
	}{
		Version:    config.CurrentVersion(),
		Host:       opts.server,
		ServerAddr: os.Getenv("GOTTA_SERVER"),
		SessionID:  os.Getenv("GOTTA_SESSION"),
		PaneID:     os.Getenv("GOTTA_PANE"),
		AgentID:    os.Getenv("GOTTA_AGENT"),
	}

	if cli, done, err := connectExisting(ctx, opts); err == nil {
		defer done()
		if si, serr := cli.ServerInfo(ctx); serr == nil {
			info.Connected = true
			info.Server = si
			if info.ServerAddr == "" {
				info.ServerAddr = si.Addr
			}
			if info.Host == "" || info.Host == "local" {
				info.Host = si.Host
			}
		}
	}

	if opts.jsonOut {
		writeJSON(stdout, info)
		return ExitOK
	}
	fmt.Fprintf(stdout, "version=%s host=%s connected=%v", info.Version, info.Host, info.Connected)
	if info.ServerAddr != "" {
		fmt.Fprintf(stdout, " server=%s", info.ServerAddr)
	}
	if info.SessionID != "" {
		fmt.Fprintf(stdout, " session=%s", info.SessionID)
	}
	if info.PaneID != "" {
		fmt.Fprintf(stdout, " pane=%s", info.PaneID)
	}
	if info.AgentID != "" {
		fmt.Fprintf(stdout, " agent=%s", info.AgentID)
	}
	fmt.Fprintln(stdout)
	return ExitOK
}
