//go:build windows

package updater

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDetectInstallMode(t *testing.T) {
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

func TestInstallerHelperScriptContents(t *testing.T) {
	script := installerHelperScript()
	for _, want := range []string{
		`$start.ArgumentList = "/S /D=$dir"`,
		`WaitForExit(50)`,
		`$process.ExitCode -ne 0`,
		`VersionInfo.ProductVersion`,
		`GOTTA_UPD_VERSION`,
		`GOTTA_UPD_LANG`,
		`GOTTA_UPD_LOG_COPY`,
		`update.log`,
		`Start-Relaunch`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("helper script missing %q:\n%s", want, script)
		}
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
	// Snapshot and restore the real HKCU uninstall registry entry and Start Menu
	// shortcut so running the real NSIS installer against t.TempDir() never
	// leaves subsequent interactive installs defaulting to a deleted test folder.
	const uninstKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\com.example.gotta`
	backupDir := t.TempDir()
	regBackup := filepath.Join(backupDir, "uninstall-backup.reg")
	hadReg := exec.Command("reg.exe", "export", uninstKey, regBackup, "/y").Run() == nil

	var shortcutPath string
	var shortcutBytes []byte
	hadShortcut := false
	if appData := os.Getenv("APPDATA"); appData != "" {
		shortcutPath = filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "gotta.lnk")
		if b, rerr := os.ReadFile(shortcutPath); rerr == nil {
			shortcutBytes = b
			hadShortcut = true
		}
	}
	t.Cleanup(func() {
		_ = exec.Command("reg.exe", "delete", uninstKey, "/f").Run()
		if hadReg {
			_ = exec.Command("reg.exe", "import", regBackup).Run()
		}
		if shortcutPath != "" {
			if hadShortcut {
				_ = os.WriteFile(shortcutPath, shortcutBytes, 0o644)
			} else {
				_ = os.Remove(shortcutPath)
			}
		}
	})

	dir := filepath.Join(t.TempDir(), "installed gotta")
	exe := filepath.Join(dir, "gotta.exe")
	work := t.TempDir()
	scriptPath := filepath.Join(work, "update.ps1")
	if err := os.WriteFile(scriptPath, []byte(installerHelperScript()), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOTTA_UPD_PID", "0")
	t.Setenv("GOTTA_UPD_INSTALLER", installer)
	t.Setenv("GOTTA_UPD_DIR", dir)
	t.Setenv("GOTTA_UPD_EXE", exe)
	t.Setenv("GOTTA_UPD_WORKDIR", work)
	t.Setenv("GOTTA_UPD_SCRIPT", scriptPath)
	t.Setenv("GOTTA_UPD_VERSION", version)
	t.Setenv("GOTTA_UPD_SILENT", "1")
	t.Setenv("GOTTA_UPD_SKIP_RELAUNCH", "1")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive",
		"-ExecutionPolicy", "Bypass",
		"-Command", "& ([scriptblock]::Create([IO.File]::ReadAllText($env:GOTTA_UPD_SCRIPT)))").CombinedOutput()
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

func testSystemCmdExe(t *testing.T) (cmdExe, productVer string) {
	t.Helper()
	cmdExe = os.Getenv("ComSpec")
	if cmdExe == "" {
		cmdExe = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
	// Copy outside System32 so Windows does not resolve a system .mui
	// version resource different from the standalone copied gotta.exe.
	probeCopy := filepath.Join(t.TempDir(), "probe.exe")
	if err := copyExecutableFile(cmdExe, probeCopy); err != nil {
		t.Fatalf("copy %s for version probe: %v", cmdExe, err)
	}
	t.Setenv("GOTTA_TEST_VER_EXE", probeCopy)
	out, err := exec.Command("powershell.exe", "-NoProfile", "-Command",
		`(Get-Item -LiteralPath $env:GOTTA_TEST_VER_EXE).VersionInfo.ProductVersion`).Output()
	if err != nil {
		t.Fatalf("read ProductVersion of %s: %v", probeCopy, err)
	}
	ver := strings.TrimPrefix(strings.TrimSpace(string(out)), "v")
	if ver == "" {
		t.Fatalf("empty ProductVersion on %s", probeCopy)
	}
	return cmdExe, ver
}

func TestLaunchInstallerHelperRunsAndCleansWorkDir(t *testing.T) {
	cmdExe, expectedVer := testSystemCmdExe(t)
	installDir := filepath.Join(t.TempDir(), "installed gotta")
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetExe := filepath.Join(installDir, "gotta.exe")
	argsFile := filepath.Join(t.TempDir(), "installer-args.txt")

	workDir, err := os.MkdirTemp("", "gotta-update-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(workDir) })

	stub := filepath.Join(workDir, "fake-setup.cmd")
	script := fmt.Sprintf("@echo off\r\n> \"%s\" echo %%*\r\ncopy /y \"%s\" \"%s\" >nul\r\n",
		argsFile, cmdExe, targetExe)
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	appData := t.TempDir()
	t.Setenv("APPDATA", appData)
	t.Setenv("GOTTA_UPD_SKIP_RELAUNCH", "1")
	if err := launchInstallerHelperForPID(0, targetExe, stub, workDir, expectedVer); err != nil {
		t.Fatalf("launchInstallerHelperForPID: %v", err)
	}

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(workDir); os.IsNotExist(err) {
			break
		}
		if b, err := os.ReadFile(filepath.Join(workDir, "update.log")); err == nil &&
			strings.Contains(string(b), "update failed:") {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := os.Stat(workDir); !os.IsNotExist(err) {
		logData, _ := os.ReadFile(filepath.Join(workDir, "update.log"))
		t.Fatalf("helper did not finish and clean %s within timeout (stat err=%v)\nlog:\n%s",
			workDir, err, logData)
	}
	if b, err := os.ReadFile(filepath.Join(appData, "gotta", "last-update.log")); err != nil || !strings.Contains(string(b), "update installed successfully") {
		t.Fatalf("last-update.log missing success entry (err=%v): %s", err, b)
	}

	if _, err := os.Stat(targetExe); err != nil {
		t.Fatalf("target executable missing after stub install: %v", err)
	}
	rawArgs, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read recorded stub args: %v", err)
	}
	wantArg := "/S /D=" + installDir
	if !strings.Contains(string(rawArgs), wantArg) {
		t.Fatalf("installer args = %q, want substring %q", strings.TrimSpace(string(rawArgs)), wantArg)
	}
}

func TestLaunchInstallerHelperLogsFailureWhenInstallerFails(t *testing.T) {
	installDir := filepath.Join(t.TempDir(), "installed gotta")
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetExe := filepath.Join(installDir, "gotta.exe")

	workDir, err := os.MkdirTemp("", "gotta-update-fail-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(workDir) })

	stub := filepath.Join(workDir, "failing-setup.cmd")
	if err := os.WriteFile(stub, []byte("@exit /b 7\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("GOTTA_UPD_SKIP_RELAUNCH", "1")
	if err := launchInstallerHelperForPID(0, targetExe, stub, workDir, "9.9.9"); err != nil {
		t.Fatalf("launchInstallerHelperForPID: %v", err)
	}

	logPath := filepath.Join(workDir, "update.log")
	var logText string
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(logPath); err == nil {
			logText = string(b)
			if strings.Contains(logText, "update failed: installer exited with code 7") {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(logText, "starting update to 9.9.9") {
		t.Fatalf("update.log missing startup entry:\n%s", logText)
	}
	if !strings.Contains(logText, "update failed: installer exited with code 7") {
		t.Fatalf("update.log missing expected failure entry:\n%s", logText)
	}
}
