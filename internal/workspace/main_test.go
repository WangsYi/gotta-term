package workspace

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gotta/internal/herdr"
	"gotta/internal/i18n"
)

// Tests assert English UI text regardless of the host locale.
func TestMain(m *testing.M) {
	i18n.Set("en")
	// A pane opens the person's real command history from %APPDATA%\gotta,
	// so a test that typed a command left it in their ↑ history. The config
	// dir goes to the run's own temp dir; the hc files and the settings
	// store already redirect themselves per test, the history did not.
	if d, err := os.MkdirTemp("", "gotta-test-config"); err == nil {
		os.Setenv("APPDATA", d)                               // Windows
		os.Setenv("XDG_CONFIG_HOME", filepath.Join(d, "cfg")) // unix
	}
	// No test dials a server: the live stream is a seam, and an
	// unstubbed one would spawn ssh from whatever test connected.
	herdrWatch = func(*herdr.Client, time.Duration, func(*herdr.Snapshot), func(error)) func() {
		return func() {}
	}
	os.Exit(m.Run())
}
