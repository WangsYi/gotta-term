package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirEnvOverride(t *testing.T) {
	override := filepath.Join(t.TempDir(), "custom-gotta-cfg")
	t.Setenv("GOTTA_CONFIG_DIR", override)

	got, err := Dir()
	if err != nil {
		t.Fatalf("Dir() err = %v", err)
	}
	if got != override {
		t.Fatalf("Dir() = %q, want %q", got, override)
	}
	if st, err := os.Stat(override); err != nil || !st.IsDir() {
		t.Fatalf("expected override directory created, err=%v", err)
	}
}
