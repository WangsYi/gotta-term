package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"gotta/internal/i18n"
)

// Tests assert English UI text regardless of the host locale.
func TestMain(m *testing.M) {
	i18n.Set("en")
	if d, err := os.MkdirTemp("", "gotta-test-config"); err == nil {
		os.Setenv("APPDATA", d)                               // Windows
		os.Setenv("XDG_CONFIG_HOME", filepath.Join(d, "cfg")) // unix
	}
	os.Exit(m.Run())
}
