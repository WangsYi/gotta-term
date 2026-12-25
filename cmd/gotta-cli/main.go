// Command gotta-cli is the console-subsystem companion binary for Gotta's
// Rex-style programmatic CLI (ideal for scripts, pipes, and coding agents).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"gotta/internal/cli"
	"gotta/internal/config"
	"gotta/internal/daemon"
)

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "--daemon" {
		fs := flag.NewFlagSet("gotta-cli --daemon", flag.ExitOnError)
		stateDir := fs.String("state-dir", "", "daemon state directory")
		host := fs.String("host", "local", "host label")
		autoResume := fs.Bool("auto-resume", false, "auto-resume saved programs")
		httpListen := fs.String("http-listen", "", "opt-in Companion HTTP+SSE listen address")
		_ = fs.Parse(args[1:])
		if err := daemon.RunForeground(context.Background(), daemon.Options{
			StateDir:   *stateDir,
			Host:       *host,
			Version:    config.CurrentVersion(),
			AutoResume: *autoResume,
			HTTPListen: *httpListen,
		}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(cli.Run(ctx, args, os.Stdin, os.Stdout, os.Stderr))
}
