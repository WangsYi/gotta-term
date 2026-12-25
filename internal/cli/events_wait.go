package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"gotta/internal/daemon"
)

func runEvents(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("events", stderr)
	sessFlag := fs.String("session", "", "filter events to session ID or label")
	shortSess := fs.String("s", "", "filter events to session ID or label (shorthand)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	sessFilter := firstNonEmpty(*shortSess, *sessFlag)
	if opts.all {
		sessFilter = ""
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	resolvedSessID := ""
	if sessFilter != "" {
		sessions, serr := cli.ListSessions(ctx)
		if serr != nil {
			fmt.Fprintln(stderr, serr)
			return exitCodeForError(serr)
		}
		var matches []string
		for _, s := range sessions {
			if s.ID == sessFilter || (s.Label != "" && s.Label == sessFilter) {
				matches = []string{s.ID}
				break
			}
			if strings.HasPrefix(s.ID, sessFilter) {
				matches = append(matches, s.ID)
			}
		}
		if len(matches) == 0 {
			fmt.Fprintf(stderr, "session %q not found\n", sessFilter)
			return ExitNotFound
		}
		if len(matches) > 1 {
			fmt.Fprintf(stderr, "session target %q is ambiguous\n", sessFilter)
			return ExitNotFound
		}
		resolvedSessID = matches[0]
	}

	evCh, err := cli.SubscribeEvents(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}

	for {
		select {
		case <-ctx.Done():
			return ExitInterrupted
		case ev, ok := <-evCh:
			if !ok {
				if ctx.Err() != nil {
					return ExitInterrupted
				}
				return ExitOK
			}
			if resolvedSessID != "" && ev.SessionID != resolvedSessID {
				continue
			}
			if opts.jsonOut {
				_ = writeNDJSON(stdout, ev)
			} else {
				fmt.Fprintln(stdout, formatEventLine(ev))
			}
		}
	}
}

func formatEventLine(ev daemon.Event) string {
	ts := time.Now().Format("15:04:05")
	id := firstNonEmpty(ev.PaneID, ev.AgentID, ev.SessionID, ev.Host)
	detail := ""
	switch {
	case ev.Type == "pane.status" && ev.Pane != nil:
		st := ev.Pane.Status
		detail = fmt.Sprintf("state=%s app=%s kind=%s msg=%q", st.State, st.App, st.Kind, st.Msg)
	case ev.Type == "pane.progress" && ev.Pane != nil:
		detail = fmt.Sprintf("progress_state=%d progress=%d", ev.Pane.ProgressState, ev.Pane.Progress)
	case ev.Type == "pane.notify" && ev.Notify != nil:
		detail = fmt.Sprintf("urgency=%d title=%q body=%q", ev.Notify.Urgency, ev.Notify.Title, ev.Notify.Body)
	case ev.Type == "pane.exited" && ev.Pane != nil:
		detail = fmt.Sprintf("exit=%d", ev.Pane.ExitCode)
	case ev.Type == "ui.action" && ev.Action != nil:
		detail = fmt.Sprintf("kind=%s split=%s target=%s", ev.Action.Kind, ev.Action.SplitDir, ev.Action.TargetPaneID)
	case ev.Agent != nil:
		detail = fmt.Sprintf("state=%s approval=%v label=%q", ev.Agent.State, ev.Agent.HasPendingApproval, ev.Agent.Label)
	}
	if detail != "" {
		return fmt.Sprintf("%s %s %s %s", ts, ev.Type, id, detail)
	}
	return fmt.Sprintf("%s %s %s", ts, ev.Type, id)
}

func runWait(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("wait", stderr)
	paneFlag := fs.String("pane", "", "pane ID or label")
	shortPane := fs.String("b", "", "pane ID or label (shorthand)")
	forDur := fs.String("for", "", "timeout as Go duration (e.g. 30s, 5m)")
	timeoutSec := fs.Int("timeout", 0, "timeout in seconds (0 = unlimited)")
	pattern := fs.String("pattern", "", "wait until captured pane output matches regex")
	statusSpec := fs.String("status", "", "wait until OSC 7501 status matches state(s): idle|working|done|blocked|error")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	target := firstNonEmpty(*shortPane, *paneFlag, fs.Arg(0), os.Getenv("GOTTA_PANE"))
	if target == "" {
		fmt.Fprintln(stderr, "usage: gotta wait [-b|--pane] <target> [--for DUR] [--pattern REGEX] [--status STATE]")
		return ExitUsage
	}
	timeout, err := parseWaitTimeout(*forDur, *timeoutSec)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return ExitUsage
	}
	if *pattern != "" && *statusSpec != "" {
		fmt.Fprintln(stderr, "gotta wait: --pattern and --status cannot be combined")
		return ExitUsage
	}

	var re *regexp.Regexp
	if *pattern != "" {
		re, err = regexp.Compile(*pattern)
		if err != nil {
			fmt.Fprintf(stderr, "invalid --pattern regex %q: %v\n", *pattern, err)
			return ExitUsage
		}
	}

	var wantStates map[string]bool
	if *statusSpec != "" {
		wantStates, err = parseStatusFilter(*statusSpec)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return ExitUsage
		}
	}

	cli, done, err := connectExisting(ctx, opts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	defer done()

	wctx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		wctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	if re != nil {
		return waitForPattern(wctx, opts, cli, target, *pattern, re, stdout, stderr)
	}
	if wantStates != nil {
		return waitForStatus(wctx, opts, cli, target, wantStates, stdout, stderr)
	}

	res, err := cli.Wait(wctx, daemon.WaitRequest{Target: target, TimeoutMs: timeout.Milliseconds()})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		_ = writeNDJSON(stdout, map[string]any{
			"event":     "pane.exited",
			"pane_id":   res.PaneID,
			"exit_code": res.ExitCode,
		})
	} else {
		fmt.Fprintf(stdout, "%s exit=%d\n", res.PaneID, res.ExitCode)
	}
	return res.ExitCode
}

func parseStatusFilter(spec string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, tok := range strings.Split(spec, ",") {
		st := strings.ToLower(strings.TrimSpace(tok))
		if st == "" {
			continue
		}
		switch st {
		case "idle", "working", "done", "blocked", "error":
			out[st] = true
		default:
			return nil, fmt.Errorf("invalid --status %q (want idle|working|done|blocked|error)", st)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty --status filter")
	}
	return out, nil
}

func waitForPattern(ctx context.Context, opts globalOpts, cli *daemon.Client, target, rawPattern string, re *regexp.Regexp, stdout, stderr io.Writer) int {
	pane, err := cli.InspectPane(ctx, target)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	evCh, _ := cli.SubscribeEvents(ctx)
	paneExited := !pane.Running

	check := func() (string, bool, error) {
		capRes, cerr := cli.Capture(ctx, daemon.CaptureRequest{Target: pane.ID, Trim: true})
		if cerr != nil {
			return "", false, cerr
		}
		if m := re.FindString(capRes.Text); m != "" {
			return m, true, nil
		}
		return "", false, nil
	}

	if match, ok, cerr := check(); ok {
		return emitPatternMatch(opts, stdout, pane.ID, rawPattern, match)
	} else if cerr != nil {
		fmt.Fprintln(stderr, cerr)
		return exitCodeForError(cerr)
	}
	if paneExited {
		fmt.Fprintf(stderr, "pane %s exited without matching pattern %q\n", pane.ID, rawPattern)
		return ExitFailure
	}

	ticker := time.NewTicker(60 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			fmt.Fprintln(stderr, ctx.Err())
			return exitCodeForError(ctx.Err())
		case ev, open := <-evCh:
			if !open {
				evCh = nil
				continue
			}
			if ev.PaneID == pane.ID && (ev.Type == "pane.exited" || ev.Type == "pane.killed") {
				if match, ok, _ := check(); ok {
					return emitPatternMatch(opts, stdout, pane.ID, rawPattern, match)
				}
				fmt.Fprintf(stderr, "pane %s exited without matching pattern %q\n", pane.ID, rawPattern)
				return ExitFailure
			}
		case <-ticker.C:
			match, ok, cerr := check()
			if cerr != nil {
				fmt.Fprintln(stderr, cerr)
				return exitCodeForError(cerr)
			}
			if ok {
				return emitPatternMatch(opts, stdout, pane.ID, rawPattern, match)
			}
		}
	}
}

func emitPatternMatch(opts globalOpts, stdout io.Writer, paneID, rawPattern, match string) int {
	if opts.jsonOut {
		_ = writeNDJSON(stdout, map[string]any{
			"event":   "pattern.matched",
			"pane_id": paneID,
			"pattern": rawPattern,
			"match":   match,
		})
	} else {
		fmt.Fprintf(stdout, "%s matched %q\n", paneID, match)
	}
	return ExitOK
}

func waitForStatus(ctx context.Context, opts globalOpts, cli *daemon.Client, target string, want map[string]bool, stdout, stderr io.Writer) int {
	// Subscribe before inspecting so status transitions between inspect and wait are never missed.
	evCh, err := cli.SubscribeEvents(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	pane, err := cli.InspectPane(ctx, target)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if want[pane.Status.State] {
		return emitStatusMatch(opts, stdout, pane.ID, pane.Status)
	}
	if !pane.Running {
		fmt.Fprintf(stderr, "pane %s exited before reaching requested status\n", pane.ID)
		return ExitFailure
	}

	for {
		select {
		case <-ctx.Done():
			fmt.Fprintln(stderr, ctx.Err())
			return exitCodeForError(ctx.Err())
		case ev, open := <-evCh:
			if !open {
				fmt.Fprintln(stderr, "daemon event stream closed")
				return ExitUnreachable
			}
			if ev.PaneID != pane.ID {
				continue
			}
			if ev.Pane != nil && want[ev.Pane.Status.State] {
				return emitStatusMatch(opts, stdout, pane.ID, ev.Pane.Status)
			}
			if ev.Type == "pane.exited" || ev.Type == "pane.killed" {
				fmt.Fprintf(stderr, "pane %s exited before reaching requested status\n", pane.ID)
				return ExitFailure
			}
		}
	}
}

func emitStatusMatch(opts globalOpts, stdout io.Writer, paneID string, st daemon.ProgramStatus) int {
	if opts.jsonOut {
		_ = writeNDJSON(stdout, map[string]any{
			"event":   "pane.status",
			"pane_id": paneID,
			"status":  st,
		})
	} else {
		fmt.Fprintf(stdout, "%s status=%s\n", paneID, st.State)
	}
	return ExitOK
}
