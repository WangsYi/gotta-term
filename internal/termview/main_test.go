package termview

import (
	"os"
	"path/filepath"
	"testing"

	"gotta/internal/i18n"
)

// Tests assert English UI text regardless of the host locale.
func TestMain(m *testing.M) {
	i18n.Set("en")
	quarantineConfigDir()
	os.Exit(m.Run())
}

// quarantineConfigDir moves the config dir out of the person's way. A pane
// opens the command history from %APPDATA%\gotta, so every command a test
// typed landed in the real ↑ history — the hc files and the settings store
// redirect themselves per test; the history did not.
func quarantineConfigDir() {
	d, err := os.MkdirTemp("", "gotta-test-config")
	if err != nil {
		return
	}
	os.Setenv("APPDATA", d)                               // Windows
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(d, "cfg")) // unix
}
