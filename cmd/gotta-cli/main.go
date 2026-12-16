// Command gotta-cli is the console-subsystem companion binary for Gotta's
// Rex-style programmatic CLI (ideal for scripts, pipes, and coding agents).
package main

import (
	"context"
	"os"

	"gotta/internal/cli"
)

func main() {
	os.Exit(cli.Run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
