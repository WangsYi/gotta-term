// Command gotta-cli is the console-subsystem companion binary for Gotta's
// Rex-style programmatic CLI (ideal for scripts, pipes, and coding agents).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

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
		_ = fs.Parse(args[1:])
		if err := daemon.RunForeground(context.Background(), daemon.Options{
			StateDir:   *stateDir,
			Host:       *host,
			Version:    config.CurrentVersion(),
			AutoResume: *autoResume,
		}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(cli.Run(context.Background(), args, os.Stdin, os.Stdout, os.Stderr))
}
