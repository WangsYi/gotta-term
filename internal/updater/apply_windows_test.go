//go:build windows

package updater

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"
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
	for _, want := range []string{
		`$start.ArgumentList = "/S /D=$dir"`,
		`$process.ExitCode -ne 0`,
		`VersionInfo.ProductVersion`,
		`GOTTA_UPD_VERSION`,
		`update.log`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("helper script missing %q:\n%s", want, script)
		}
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

func TestInstallerHelperInstallsExpectedVersion(t *testing.T) {
	installer := os.Getenv("GOTTA_TEST_INSTALLER")
	version := os.Getenv("GOTTA_TEST_INSTALL_VERSION")
	if installer == "" || version == "" {
		t.Skip("set GOTTA_TEST_INSTALLER and GOTTA_TEST_INSTALL_VERSION to run the real NSIS update flow")
	}
	installer, err := filepath.Abs(installer)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "installed gotta")
	exe := filepath.Join(dir, "gotta.exe")
	work := t.TempDir()
	t.Setenv("GOTTA_UPD_PID", "0")
	t.Setenv("GOTTA_UPD_INSTALLER", installer)
	t.Setenv("GOTTA_UPD_DIR", dir)
	t.Setenv("GOTTA_UPD_EXE", exe)
	t.Setenv("GOTTA_UPD_WORKDIR", work)
	t.Setenv("GOTTA_UPD_VERSION", version)
	t.Setenv("GOTTA_UPD_SILENT", "1")
	t.Setenv("GOTTA_UPD_SKIP_RELAUNCH", "1")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive",
		"-EncodedCommand", encodePowerShellUTF16LE(installerHelperScript())).CombinedOutput()
	if err != nil {
		log, _ := os.ReadFile(filepath.Join(work, "update.log"))
		t.Fatalf("installer helper failed: %v\n%s\nlog:\n%s", err, out, log)
	}
	t.Setenv("GOTTA_TEST_EXE", exe)
	got, err := exec.Command("powershell.exe", "-NoProfile", "-Command",
		`(Get-Item -LiteralPath $env:GOTTA_TEST_EXE).VersionInfo.ProductVersion`).Output()
	if err != nil {
		t.Fatal(err)
	}
	if actual := strings.TrimSpace(string(got)); actual != version {
		log, _ := os.ReadFile(filepath.Join(work, "update.log"))
		t.Fatalf("installed version = %q, want %q\nlog:\n%s", actual, version, log)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Fatalf("successful update kept its work directory: %v", err)
	}
}
