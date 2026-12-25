package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"gotta/internal/agentcli"
	"gotta/internal/config"
	"gotta/internal/daemon"
	"gotta/internal/sshconfig"
	"gotta/internal/sshconn"
)

// --- api list | describe | call ---

func runAPI(ctx context.Context, opts globalOpts, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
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
		docs, err := cli.ListAPI(ctx)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitCodeForError(err)
		}
		if opts.quiet {
			for _, d := range docs {
				fmt.Fprintln(stdout, d.Name)
			}
			return ExitOK
		}
		if opts.jsonOut {
			writeJSON(stdout, docs)
			return ExitOK
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "METHOD\tCATEGORY\tSUMMARY")
		for _, d := range docs {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", d.Name, d.Category, d.Summary)
		}
		_ = tw.Flush()
		return ExitOK

	case "describe":
		if len(rest) == 0 {
			fmt.Fprintln(stderr, "usage: gotta api describe <method>")
			return ExitUsage
		}
		doc, err := cli.DescribeAPI(ctx, rest[0])
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitCodeForError(err)
		}
		if opts.jsonOut {
			writeJSON(stdout, doc)
			return ExitOK
		}
		fmt.Fprintf(stdout, "%s (%s)\n%s\n", doc.Name, doc.Category, doc.Summary)
		if len(doc.Params) > 0 {
			fmt.Fprintln(stdout, "\nParams:")
			tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
			for _, p := range doc.Params {
				req := ""
				if p.Required {
					req = "required"
				}
				fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", p.Name, p.Type, req, p.Description)
			}
			_ = tw.Flush()
		}
		if doc.ResultType != "" {
			fmt.Fprintf(stdout, "\nResult: %s\n", doc.ResultType)
		}
		if len(doc.ResultFields) > 0 {
			tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
			for _, f := range doc.ResultFields {
				fmt.Fprintf(tw, "  %s\t%s\t%s\n", f.Name, f.Type, f.Description)
			}
			_ = tw.Flush()
		}
		return ExitOK

	case "call":
		if len(rest) == 0 {
			fmt.Fprintln(stderr, "usage: gotta api call <method> [json-args]")
			return ExitUsage
		}
		method := rest[0]
		var rawParams json.RawMessage
		if len(rest) > 1 {
			arg := strings.TrimSpace(strings.Join(rest[1:], " "))
			if arg == "-" && stdin != nil {
				b, rerr := io.ReadAll(stdin)
				if rerr != nil {
					fmt.Fprintln(stderr, rerr)
					return ExitFailure
				}
				arg = strings.TrimSpace(string(b))
			}
			if arg != "" {
				if !json.Valid([]byte(arg)) {
					fmt.Fprintf(stderr, "invalid JSON arguments: %s\n", arg)
					return ExitUsage
				}
				rawParams = json.RawMessage(arg)
			}
		}
		res, err := cli.CallRaw(ctx, method, rawParams)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitCodeForError(err)
		}
		if len(res) == 0 {
			fmt.Fprintln(stdout, "null")
			return ExitOK
		}
		var pretty any
		if json.Unmarshal(res, &pretty) == nil {
			writeJSON(stdout, pretty)
		} else {
			fmt.Fprintln(stdout, string(res))
		}
		return ExitOK

	default:
		fmt.Fprintf(stderr, "unknown `gotta api` subcommand %q (want list|describe|call)\n", sub)
		return ExitUsage
	}
}

// --- hosts ls | check ---

type hostCheckResult struct {
	Host          string `json:"host"`
	SSHOK         bool   `json:"ssh_ok"`
	DaemonOK      bool   `json:"daemon_ok"`
	DaemonVersion string `json:"daemon_version,omitempty"`
	Panes         int    `json:"panes,omitempty"`
	LatencyMs     int64  `json:"latency_ms"`
	Error         string `json:"error,omitempty"`
}

func runHosts(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	sub := "ls"
	var rest []string
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	switch sub {
	case "ls", "list":
		hosts := sshconfig.Hosts(sshconfig.ConfigFile())
		if opts.quiet {
			for _, h := range hosts {
				fmt.Fprintln(stdout, h.Alias)
			}
			return ExitOK
		}
		if opts.jsonOut {
			if hosts == nil {
				hosts = []sshconfig.Host{}
			}
			writeJSON(stdout, hosts)
			return ExitOK
		}
		if len(hosts) == 0 {
			fmt.Fprintln(stdout, "(no hosts found in ~/.ssh/config)")
			return ExitOK
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ALIAS\tHOSTNAME\tUSER\tPORT")
		for _, h := range hosts {
			hn := firstNonEmpty(h.HostName, h.Alias)
			u := firstNonEmpty(h.User, "-")
			p := firstNonEmpty(h.Port, "22")
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", h.Alias, hn, u, p)
		}
		_ = tw.Flush()
		return ExitOK

	case "check":
		fs := newFlagSet("hosts check", stderr)
		timeoutStr := fs.String("timeout", "8s", "per-host dial timeout")
		if err := parseFlagsFlexible(fs, rest); err != nil {
			return ExitUsage
		}
		timeout, err := time.ParseDuration(strings.TrimSpace(*timeoutStr))
		if err != nil || timeout <= 0 {
			fmt.Fprintf(stderr, "invalid --timeout %q\n", *timeoutStr)
			return ExitUsage
		}
		targets := fs.Args()
		if len(targets) == 0 {
			for _, h := range sshconfig.Hosts(sshconfig.ConfigFile()) {
				targets = append(targets, h.Alias)
			}
		}
		if len(targets) == 0 {
			if opts.jsonOut {
				writeJSON(stdout, []hostCheckResult{})
			} else {
				fmt.Fprintln(stdout, "(no hosts to check)")
			}
			return ExitOK
		}

		results := make([]hostCheckResult, len(targets))
		var wg sync.WaitGroup
		sem := make(chan struct{}, 6)
		for i, host := range targets {
			wg.Add(1)
			go func(idx int, h string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				results[idx] = checkOneHost(ctx, h, timeout)
			}(i, host)
		}
		wg.Wait()

		allOK := true
		for _, r := range results {
			if !r.SSHOK {
				allOK = false
			}
		}
		if opts.jsonOut {
			writeJSON(stdout, results)
		} else {
			tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "HOST\tSSH\tDAEMON\tVERSION\tLATENCY\tERROR")
			for _, r := range results {
				sshSt := "fail"
				if r.SSHOK {
					sshSt = "ok"
				}
				dSt := "no"
				if r.DaemonOK {
					dSt = "ok"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%dms\t%s\n",
					r.Host, sshSt, dSt, firstNonEmpty(r.DaemonVersion, "-"), r.LatencyMs, r.Error)
			}
			_ = tw.Flush()
		}
		if !allOK {
			return ExitFailure
		}
		return ExitOK

	default:
		fmt.Fprintf(stderr, "unknown `gotta hosts` subcommand %q (want ls|check)\n", sub)
		return ExitUsage
	}
}

func checkOneHost(ctx context.Context, host string, timeout time.Duration) hostCheckResult {
	start := time.Now()
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	res := hostCheckResult{Host: host}
	sc := sshconn.NewClient(host, "", nil)
	defer sc.Close()
	if err := sc.Dial(cctx, nil); err != nil {
		res.LatencyMs = time.Since(start).Milliseconds()
		res.Error = err.Error()
		return res
	}
	res.SSHOK = true
	cli, derr := daemon.ConnectSSH(cctx, sc, daemon.RemoteOptions{
		Host:       host,
		AutoDeploy: false,
		Version:    config.CurrentVersion(),
	})
	if derr == nil {
		res.DaemonOK = true
		if info, ierr := cli.ServerInfo(cctx); ierr == nil {
			res.DaemonVersion = info.Version
			res.Panes = info.Panes
		}
		_ = cli.Close()
	}
	res.LatencyMs = time.Since(start).Milliseconds()
	return res
}

// --- forward -L [bind:]port:host:port | forward open <port> ---

type localForwardSpec struct {
	BindAddr   string
	RemoteAddr string
}

func parseLocalForwardSpec(spec string) (localForwardSpec, error) {
	parts := strings.Split(strings.TrimSpace(spec), ":")
	switch len(parts) {
	case 3:
		lport, rhost, rport := parts[0], parts[1], parts[2]
		if !validPort(lport) || strings.TrimSpace(rhost) == "" || !validPort(rport) {
			return localForwardSpec{}, fmt.Errorf("invalid forward spec %q (want [bind:]port:host:port)", spec)
		}
		return localForwardSpec{
			BindAddr:   net.JoinHostPort("127.0.0.1", lport),
			RemoteAddr: net.JoinHostPort(rhost, rport),
		}, nil
	case 4:
		bind, lport, rhost, rport := parts[0], parts[1], parts[2], parts[3]
		if bind == "" {
			bind = "127.0.0.1"
		}
		if !validPort(lport) || strings.TrimSpace(rhost) == "" || !validPort(rport) {
			return localForwardSpec{}, fmt.Errorf("invalid forward spec %q (want [bind:]port:host:port)", spec)
		}
		return localForwardSpec{
			BindAddr:   net.JoinHostPort(bind, lport),
			RemoteAddr: net.JoinHostPort(rhost, rport),
		}, nil
	default:
		return localForwardSpec{}, fmt.Errorf("invalid forward spec %q (want [bind:]port:host:port)", spec)
	}
}

func validPort(p string) bool {
	n, err := strconv.Atoi(strings.TrimSpace(p))
	return err == nil && n >= 0 && n <= 65535
}

type forwardTunnel interface {
	DialTCP(ctx context.Context, addr string) (net.Conn, error)
	Done() <-chan struct{}
	Close() error
}

// forwardDialerFactory is injectable for unit tests.
var forwardDialerFactory = func(ctx context.Context, host string) (forwardTunnel, error) {
	sc := sshconn.NewClient(host, "", nil)
	if err := sc.Dial(ctx, nil); err != nil {
		_ = sc.Close()
		return nil, err
	}
	return sc, nil
}

func runForward(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "open" {
		return runForwardOpen(ctx, opts, args[1:], stdout, stderr)
	}
	fs := newFlagSet("forward", stderr)
	var specs stringSliceFlag
	fs.Var(&specs, "L", "local port forward [bind:]port:host:port (repeatable)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	if len(specs) == 0 {
		fmt.Fprintln(stderr, "usage: gotta forward -L [bind:]port:host:port [-S <ssh-host>]  |  gotta forward open <port> [-S <ssh-host>]")
		return ExitUsage
	}
	if opts.server == "" || opts.server == "local" {
		fmt.Fprintln(stderr, "gotta forward requires a remote SSH host via -S/--server <ssh-host>")
		return ExitUsage
	}
	parsed := make([]localForwardSpec, 0, len(specs))
	for _, s := range specs {
		sp, err := parseLocalForwardSpec(s)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return ExitUsage
		}
		parsed = append(parsed, sp)
	}
	return serveLocalForwards(ctx, opts, parsed, false, stdout, stderr)
}

func runForwardOpen(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("forward open", stderr)
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(stderr, "usage: gotta forward open <port> [-S <ssh-host>]")
		return ExitUsage
	}
	port := strings.TrimSpace(fs.Arg(0))
	if !validPort(port) || port == "0" {
		fmt.Fprintf(stderr, "invalid port %q\n", port)
		return ExitUsage
	}
	if opts.server == "" || opts.server == "local" {
		fmt.Fprintln(stderr, "gotta forward open requires a remote SSH host via -S/--server <ssh-host>")
		return ExitUsage
	}
	spec := localForwardSpec{
		BindAddr:   net.JoinHostPort("127.0.0.1", port),
		RemoteAddr: net.JoinHostPort("127.0.0.1", port),
	}
	return serveLocalForwards(ctx, opts, []localForwardSpec{spec}, true, stdout, stderr)
}

func serveLocalForwards(ctx context.Context, opts globalOpts, specs []localForwardSpec, openBrowser bool, stdout, stderr io.Writer) int {
	listeners := make([]net.Listener, 0, len(specs))
	defer func() {
		for _, ln := range listeners {
			_ = ln.Close()
		}
	}()
	bound := make([]localForwardSpec, len(specs))
	for i, sp := range specs {
		ln, err := net.Listen("tcp", sp.BindAddr)
		if err != nil && openBrowser {
			// Fall back to an ephemeral local port if the same port is already busy locally.
			ln, err = net.Listen("tcp", "127.0.0.1:0")
		}
		if err != nil {
			fmt.Fprintf(stderr, "forward listen %s: %v\n", sp.BindAddr, err)
			return ExitFailure
		}
		listeners = append(listeners, ln)
		bound[i] = localForwardSpec{BindAddr: ln.Addr().String(), RemoteAddr: sp.RemoteAddr}
	}

	var (
		tunMu sync.Mutex
		tun   forwardTunnel
	)
	getTunnel := func(dctx context.Context) (forwardTunnel, error) {
		tunMu.Lock()
		cur := tun
		tunMu.Unlock()
		if cur != nil {
			select {
			case <-cur.Done():
			default:
				return cur, nil
			}
		}
		next, err := forwardDialerFactory(dctx, opts.server)
		if err != nil {
			return nil, err
		}
		tunMu.Lock()
		if tun != nil {
			_ = tun.Close()
		}
		tun = next
		tunMu.Unlock()
		return next, nil
	}

	firstTun, err := getTunnel(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "ssh dial %s: %v\n", opts.server, err)
		return ExitUnreachable
	}
	defer func() {
		tunMu.Lock()
		if tun != nil {
			_ = tun.Close()
		}
		tunMu.Unlock()
	}()

	// Background auto-reconnect loop when SSH drops.
	go func() {
		cur := firstTun
		backoff := time.Second
		for {
			select {
			case <-ctx.Done():
				return
			case <-cur.Done():
				for {
					if ctx.Err() != nil {
						return
					}
					rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
					next, rerr := forwardDialerFactory(rctx, opts.server)
					cancel()
					if rerr == nil {
						tunMu.Lock()
						tun = next
						tunMu.Unlock()
						cur = next
						backoff = time.Second
						break
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(backoff):
						if backoff < 8*time.Second {
							backoff *= 2
						}
					}
				}
			}
		}
	}()

	for _, b := range bound {
		if opts.jsonOut {
			_ = writeNDJSON(stdout, map[string]string{
				"host":   opts.server,
				"local":  b.BindAddr,
				"remote": b.RemoteAddr,
			})
		} else {
			fmt.Fprintf(stdout, "forwarding %s -> %s:%s\n", b.BindAddr, opts.server, b.RemoteAddr)
		}
	}

	if openBrowser && len(bound) > 0 {
		u := "http://" + bound[0].BindAddr
		opened := false
		if cli, done, err := connectExisting(ctx, globalOpts{server: "local", stateDir: opts.stateDir}); err == nil {
			if cli.EmitUIAction(ctx, daemon.UIAction{Kind: "open", URL: u}) == nil {
				opened = true
			}
			done()
		}
		if !opened {
			_ = openURLOS(u)
		}
	}

	var wg sync.WaitGroup
	go func() {
		<-ctx.Done()
		for _, ln := range listeners {
			_ = ln.Close()
		}
	}()

	for i, ln := range listeners {
		wg.Add(1)
		go func(l net.Listener, remote string) {
			defer wg.Done()
			for {
				localConn, aerr := l.Accept()
				if aerr != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
					t, terr := getTunnel(dctx)
					if terr != nil {
						cancel()
						return
					}
					remoteConn, derr := t.DialTCP(dctx, remote)
					cancel()
					if derr != nil {
						return
					}
					defer remoteConn.Close()
					doneCopy := make(chan struct{}, 2)
					go func() { _, _ = io.Copy(remoteConn, c); doneCopy <- struct{}{} }()
					go func() { _, _ = io.Copy(c, remoteConn); doneCopy <- struct{}{} }()
					<-doneCopy
				}(localConn)
			}
		}(ln, bound[i].RemoteAddr)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ExitInterrupted
	}
	return ExitOK
}

func openURLOS(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	case "darwin":
		cmd = exec.Command("open", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}

// --- server status | start | stop | connect | logs | install ---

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
			return exitCodeForError(err)
		}
		defer done()
		info, _ := cli.ServerInfo(ctx)
		if opts.jsonOut {
			writeJSON(stdout, info)
		} else if info != nil {
			fmt.Fprintf(stdout, "started (%s) pid=%d addr=%s\n", info.Host, info.PID, info.Addr)
		}
		return ExitOK
	case "stop":
		cli, done, err := connectExisting(ctx, opts)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitCodeForError(err)
		}
		defer done()
		if err := cli.Shutdown(ctx); err != nil {
			fmt.Fprintln(stderr, err)
			return exitCodeForError(err)
		}
		if opts.jsonOut {
			writeJSON(stdout, map[string]bool{"stopped": true})
		} else {
			fmt.Fprintln(stdout, "stopped")
		}
		return ExitOK
	case "connect":
		if len(rest) == 0 {
			fmt.Fprintln(stderr, "usage: gotta server connect <ssh-host>")
			return ExitUsage
		}
		opts.server = rest[0]
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cli, done, err := connectRemote(cctx, opts)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return ExitUnreachable
		}
		defer done()
		info, _ := cli.ServerInfo(cctx)
		if opts.jsonOut {
			writeJSON(stdout, info)
		} else if info != nil {
			fmt.Fprintf(stdout, "connected %s pid=%d panes=%d\n", info.Host, info.PID, info.Panes)
		}
		return ExitOK
	case "logs":
		return runServerLogs(ctx, opts, rest, stdout, stderr)
	case "install":
		return runServerInstall(ctx, opts, rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown `gotta server` subcommand %q (want status|start|stop|logs|connect|install)\n", sub)
		return ExitUsage
	}
}

func runServerLogs(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("server logs", stderr)
	lines := fs.Int("lines", 100, "number of trailing log lines (0 = all)")
	follow := fs.Bool("follow", false, "follow appended log lines")
	shortFollow := fs.Bool("f", false, "follow appended log lines (shorthand)")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	doFollow := *follow || *shortFollow

	if opts.server != "" && opts.server != "local" {
		sc := sshconn.NewClient(opts.server, "", nil)
		defer sc.Close()
		if err := sc.Dial(ctx, nil); err != nil {
			fmt.Fprintf(stderr, "ssh dial %s: %v\n", opts.server, err)
			return ExitUnreachable
		}
		script := `log="$HOME/.local/state/gotta/daemon/daemon.log"; [ -f "$log" ] && tail -n ` + strconv.Itoa(max(*lines, 1)) + ` "$log" || true`
		if *lines <= 0 {
			script = `log="$HOME/.local/state/gotta/daemon/daemon.log"; [ -f "$log" ] && cat "$log" || true`
		}
		out, err := sc.Exec(script, 10*time.Second)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return ExitFailure
		}
		_, _ = stdout.Write(out)
		return ExitOK
	}

	logPath := daemon.LogFilePath(opts.stateDir)
	raw, err := os.ReadFile(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Fprintf(stderr, "no daemon log at %s\n", logPath)
			return ExitNotFound
		}
		fmt.Fprintln(stderr, err)
		return ExitFailure
	}
	text := string(raw)
	if *lines > 0 {
		all := strings.Split(strings.TrimRight(text, "\n"), "\n")
		if len(all) > *lines {
			all = all[len(all)-*lines:]
		}
		text = strings.Join(all, "\n") + "\n"
	}
	_, _ = io.WriteString(stdout, text)
	if !doFollow {
		return ExitOK
	}

	offset := int64(len(raw))
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ExitInterrupted
		case <-ticker.C:
			f, oerr := os.Open(logPath)
			if oerr != nil {
				continue
			}
			fi, serr := f.Stat()
			if serr == nil {
				if fi.Size() < offset {
					offset = 0
				}
				if fi.Size() > offset {
					_, _ = f.Seek(offset, io.SeekStart)
					n, _ := io.Copy(stdout, f)
					offset += n
				}
			}
			_ = f.Close()
		}
	}
}

func runServerInstall(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("server install", stderr)
	autoResume := fs.Bool("auto-resume", false, "start remote daemon with --auto-resume")
	if err := parseFlagsFlexible(fs, args); err != nil {
		return ExitUsage
	}
	host := firstNonEmpty(fs.Arg(0), opts.server)
	if host == "" || host == "local" {
		fmt.Fprintln(stderr, "usage: gotta server install <ssh-host> [--auto-resume]")
		return ExitUsage
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	sc := sshconn.NewClient(host, "", nil)
	defer sc.Close()
	if err := sc.Dial(cctx, nil); err != nil {
		fmt.Fprintf(stderr, "ssh dial %s: %v\n", host, err)
		return ExitUnreachable
	}
	cli, err := daemon.ConnectSSH(cctx, sc, daemon.RemoteOptions{
		Host:       host,
		AutoDeploy: true,
		AutoResume: *autoResume,
		Version:    config.CurrentVersion(),
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return ExitFailure
	}
	defer cli.Close()

	info, err := cli.ServerInfo(cctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitCodeForError(err)
	}
	if opts.jsonOut {
		writeJSON(stdout, info)
	} else {
		fmt.Fprintf(stdout, "installed & running on %s pid=%d addr=%s version=%s\n",
			info.Host, info.PID, info.Addr, info.Version)
	}
	return ExitOK
}

// --- skill status | show | setup [--server <ssh-host>] ---

func runSkill(ctx context.Context, opts globalOpts, args []string, stdout, stderr io.Writer) int {
	sub := "status"
	var rest []string
	if len(args) > 0 {
		sub = args[0]
		rest = args[1:]
	}
	switch sub {
	case "show":
		md := agentcli.GottaSkillMarkdown()
		if opts.jsonOut {
			writeJSON(stdout, map[string]string{"markdown": md})
		} else {
			_, _ = io.WriteString(stdout, md)
		}
		return ExitOK

	case "status":
		st := agentcli.SkillStatus("")
		if opts.jsonOut {
			writeJSON(stdout, st)
			return ExitOK
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "AGENT\tNAME\tINSTALLED\tCURRENT\tPATH")
		for _, s := range st {
			fmt.Fprintf(tw, "%s\t%s\t%v\t%v\t%s\n", s.Agent, s.Name, s.Installed, s.Current, s.Path)
		}
		_ = tw.Flush()
		return ExitOK

	case "setup":
		fs := newFlagSet("skill setup", stderr)
		agentList := fs.String("agent", "all", "comma-separated agent ids or all")
		dryRun := fs.Bool("dry-run", false, "preview changes without writing files")
		uninstall := fs.Bool("uninstall", false, "remove installed Gotta skills")
		noHook := fs.Bool("no-hook", false, "skip Claude Code SessionStart hook setup")
		serverOverride := fs.String("server", "", "deploy skills to a remote SSH host")
		if err := parseFlagsFlexible(fs, rest); err != nil {
			return ExitUsage
		}
		agents := strings.Split(*agentList, ",")
		targetHost := firstNonEmpty(*serverOverride, opts.server)
		if targetHost != "" && targetHost != "local" {
			return runRemoteSkillSetup(ctx, opts, targetHost, agents, *dryRun, *uninstall, stdout, stderr)
		}

		res, err := agentcli.SetupSkills("", agentcli.SkillSetupOptions{
			Agents:         agents,
			DryRun:         *dryRun,
			Uninstall:      *uninstall,
			SkipClaudeHook: *noHook,
		})
		if err != nil {
			fmt.Fprintln(stderr, err)
			return ExitFailure
		}
		if opts.jsonOut {
			writeJSON(stdout, res)
			return ExitOK
		}
		for _, r := range res {
			extra := ""
			if r.HookAction != "" {
				extra = fmt.Sprintf(" (claude-hook:%s)", r.HookAction)
			}
			fmt.Fprintf(stdout, "%-10s %-10s %s%s\n", r.Agent, r.Action, r.Path, extra)
		}
		return ExitOK

	default:
		fmt.Fprintf(stderr, "unknown `gotta skill` subcommand %q (want setup|status|show)\n", sub)
		return ExitUsage
	}
}

func runRemoteSkillSetup(ctx context.Context, opts globalOpts, host string, agents []string, dryRun, uninstall bool, stdout, stderr io.Writer) int {
	if dryRun {
		script := agentcli.SetupPosixSkillsScript(agents)
		if uninstall {
			script = agentcli.UninstallPosixSkillsScript(agents)
		}
		if opts.jsonOut {
			writeJSON(stdout, map[string]any{"host": host, "dry_run": true, "uninstall": uninstall, "script": script})
		} else {
			fmt.Fprintf(stdout, "dry-run remote skill setup on %s (%d bytes script)\n", host, len(script))
		}
		return ExitOK
	}

	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	sc := sshconn.NewClient(host, "", nil)
	defer sc.Close()
	if err := sc.Dial(cctx, nil); err != nil {
		fmt.Fprintf(stderr, "ssh dial %s: %v\n", host, err)
		return ExitUnreachable
	}
	var err error
	if uninstall {
		_, err = sc.Exec(agentcli.UninstallPosixSkillsScript(agents), 10*time.Second)
	} else {
		err = agentcli.SetupSSHSkills(sc, agents)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return ExitFailure
	}
	if opts.jsonOut {
		writeJSON(stdout, map[string]any{"ok": true, "host": host, "uninstall": uninstall})
	} else {
		act := "installed"
		if uninstall {
			act = "removed"
		}
		fmt.Fprintf(stdout, "remote skills %s on %s\n", act, host)
	}
	return ExitOK
}
