// Command gotta-daemon runs Gotta's standalone persistent multiplexer daemon
// (used directly on remote Linux/macOS SSH hosts or locally in tests).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"gotta/internal/config"
	"gotta/internal/daemon"
)

func main() {
	var (
		stateDir   = flag.String("state-dir", "", "directory for daemon.json and resume.json")
		host       = flag.String("host", "", "host label reported by this daemon")
		autoResume = flag.Bool("auto-resume", false, "automatically restore saved OSC 7577 programs on startup")
		httpListen = flag.String("http-listen", "", "opt-in Companion HTTP+SSE listen address (e.g. 127.0.0.1:7500)")
		showVer    = flag.Bool("version", false, "print daemon version and exit")
	)
	flag.Parse()

	if *showVer {
		fmt.Println(config.CurrentVersion())
		return
	}

	h := *host
	if h == "" {
		if hn, err := os.Hostname(); err == nil && hn != "" {
			h = hn
		} else {
			h = "local"
		}
	}

	err := daemon.RunForeground(context.Background(), daemon.Options{
		StateDir:   *stateDir,
		Host:       h,
		Version:    config.CurrentVersion(),
		AutoResume: *autoResume,
		HTTPListen: *httpListen,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
