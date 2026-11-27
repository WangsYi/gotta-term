//go:build windows

package updater

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestDetectInstallMode(t *testing.T) {
	dirWithHC := t.TempDir()
	_ = os.WriteFile(filepath.Join(dirWithHC, "gotta.exe"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(dirWithHC, "Uninstall.exe"), []byte("u"), 0o644)
	_ = os.WriteFile(filepath.Join(dirWithHC, "hc.exe"), []byte("h"), 0o644)
	if got := DetectInstallMode(filepath.Join(dirWithHC, "gotta.exe")); got != ModeInstallerWithHC {
		t.Fatalf("with-hc dir mode = %v, want %v", got, ModeInstallerWithHC)
	}

	dirStd := t.TempDir()
	_ = os.WriteFile(filepath.Join(dirStd, "gotta.exe"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(dirStd, "Uninstall.exe"), []byte("u"), 0o644)
	if got := DetectInstallMode(filepath.Join(dirStd, "gotta.exe")); got != ModeInstallerStandalone {
		t.Fatalf("standalone dir mode = %v, want %v", got, ModeInstallerStandalone)
	}

	dirPort := t.TempDir()
	_ = os.WriteFile(filepath.Join(dirPort, "gotta.exe"), []byte("x"), 0o644)
	if got := DetectInstallMode(filepath.Join(dirPort, "gotta.exe")); got != ModePortable {
		t.Fatalf("portable dir mode = %v, want %v", got, ModePortable)
	}
}

func TestReplacePortableExecutableAndCleanup(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "gotta.exe")
	newBin := filepath.Join(t.TempDir(), "gotta.exe")
	_ = os.WriteFile(exe, []byte("old-binary"), 0o755)
	_ = os.WriteFile(newBin, []byte("new-binary-v2"), 0o755)

	if err := replacePortableExecutable(exe, newBin); err != nil {
		t.Fatalf("replacePortableExecutable: %v", err)
	}
	got, err := os.ReadFile(exe)
	if err != nil || string(got) != "new-binary-v2" {
		t.Fatalf("replaced exe = %q, err=%v", got, err)
	}

	// Verify stale leftover backups and aged temp dirs are removed.
	staleOld := filepath.Join(dir, ".gotta.exe.old-99999")
	staleNew := filepath.Join(dir, ".gotta.exe.new-99999")
	_ = os.WriteFile(staleOld, []byte("x"), 0o644)
	_ = os.WriteFile(staleNew, []byte("y"), 0o644)

	tempRoot := t.TempDir()
	oldTemp := filepath.Join(tempRoot, "gotta-update-old")
	freshTemp := filepath.Join(tempRoot, "gotta-update-fresh")
	_ = os.MkdirAll(oldTemp, 0o755)
	_ = os.MkdirAll(freshTemp, 0o755)
	past := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(oldTemp, past, past)

	cleanupLeftoversIn(dir, "gotta.exe", tempRoot)
	if _, err := os.Stat(staleOld); !os.IsNotExist(err) {
		t.Fatalf("stale .old file was not removed")
	}
	if _, err := os.Stat(staleNew); !os.IsNotExist(err) {
		t.Fatalf("stale .new file was not removed")
	}
	if _, err := os.Stat(oldTemp); !os.IsNotExist(err) {
		t.Fatalf("aged gotta-update temp dir was not removed")
	}
	if _, err := os.Stat(freshTemp); err != nil {
		t.Fatalf("fresh gotta-update temp dir should stay: %v", err)
	}
}

func TestInstallerHelperScriptEncoding(t *testing.T) {
	script := installerHelperScript()
	if !strings.Contains(script, `"/S /D=$dir"`) {
		t.Fatalf("helper script missing silent NSIS /S /D=$dir argument:\n%s", script)
	}
	b64 := encodePowerShellUTF16LE(script)
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw)%2 != 0 {
		t.Fatalf("invalid base64 UTF-16LE output: err=%v len=%d", err, len(raw))
	}
	u16 := make([]uint16, len(raw)/2)
	for i := range u16 {
		u16[i] = uint16(raw[2*i]) | uint16(raw[2*i+1])<<8
	}
	if decoded := string(utf16.Decode(u16)); decoded != script {
		t.Fatalf("roundtrip UTF-16LE mismatch")
	}
}
