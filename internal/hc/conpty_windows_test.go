//go:build windows

package hc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureLocalConPTYSeedsManagedDirOnly(t *testing.T) {
	managed := filepath.Join(t.TempDir(), "managed-core")
	if err := os.MkdirAll(managed, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOTTA_HC_DIR", managed)

	managedBin := filepath.Join(managed, "hc.exe")
	if err := os.WriteFile(managedBin, []byte("hc"), 0o755); err != nil {
		t.Fatal(err)
	}
	ensureLocalConPTY(managedBin)

	for _, p := range []string{
		filepath.Join(managed, "conpty", "conpty.dll"),
		filepath.Join(managed, "conpty", "x64", "OpenConsole.exe"),
	} {
		st, err := os.Stat(p)
		if err != nil || st.IsDir() || st.Size() == 0 {
			t.Fatalf("managed %s missing or empty: st=%v err=%v", p, st, err)
		}
	}

	other := filepath.Join(t.TempDir(), "other-core")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	otherBin := filepath.Join(other, "hc.exe")
	if err := os.WriteFile(otherBin, []byte("hc"), 0o755); err != nil {
		t.Fatal(err)
	}
	ensureLocalConPTY(otherBin)

	if _, err := os.Stat(filepath.Join(other, "conpty")); !os.IsNotExist(err) {
		t.Fatalf("ensureLocalConPTY unexpectedly touched unrelated directory %s (err=%v)", other, err)
	}
}
