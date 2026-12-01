//go:build windows

package updater

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

const (
	createNewProcessGroup = 0x00000200
	detachedProcess       = 0x00000008
)

// DetectInstallMode inspects exePath's directory to identify whether Gotta was
// installed via the -with-hc installer, standalone installer, or portable exe.
func DetectInstallMode(exePath string) InstallMode {
	if real, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = real
	}
	dir := filepath.Dir(exePath)
	if fileExists(filepath.Join(dir, "Uninstall.exe")) {
		if fileExists(filepath.Join(dir, "hc.exe")) || fileExists(filepath.Join(dir, "herdr-core")) {
			return ModeInstallerWithHC
		}
		return ModeInstallerStandalone
	}
	return ModePortable
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// CleanupLeftovers removes stale backup binaries beside the executable and old
// temporary update directories older than 24 hours.
func CleanupLeftovers() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	cleanupLeftoversIn(filepath.Dir(exe), filepath.Base(exe), os.TempDir())
}

func cleanupLeftoversIn(dir, exeBase, tempDir string) {
	if entries, err := os.ReadDir(dir); err == nil {
		oldPfx := "." + exeBase + ".old-"
		newPfx := "." + exeBase + ".new-"
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, oldPfx) || strings.HasPrefix(name, newPfx) ||
				strings.HasPrefix(name, ".gotta.exe.old-") || strings.HasPrefix(name, ".gotta.exe.new-") {
				_ = os.Remove(filepath.Join(dir, name))
			}
		}
	}
	if entries, err := os.ReadDir(tempDir); err == nil {
		cutoff := time.Now().Add(-24 * time.Hour)
		for _, e := range entries {
			if !e.IsDir() || !strings.HasPrefix(e.Name(), "gotta-update-") {
				continue
			}
			if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
				_ = os.RemoveAll(filepath.Join(tempDir, e.Name()))
			}
		}
	}
}

// ApplyDownloaded applies a verified update artifact according to mode.
// Portable mode replaces the executable in place and requests relaunchSelf=true;
// installer modes spawn a hidden detached PowerShell helper and return false.
func ApplyDownloaded(mode InstallMode, exePath, downloadedPath, workDir, version string) (bool, error) {
	if real, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = real
	}
	if mode == ModePortable {
		if err := replacePortableExecutable(exePath, downloadedPath); err != nil {
			return false, err
		}
		return true, nil
	}
	if err := launchInstallerHelper(exePath, downloadedPath, workDir, version); err != nil {
		return false, err
	}
	return false, nil
}

func replacePortableExecutable(exePath, newBinaryPath string) error {
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		return err
	}
	dir := filepath.Dir(absExe)
	base := filepath.Base(absExe)
	pid := strconv.Itoa(os.Getpid())

	staged := filepath.Join(dir, "."+base+".new-"+pid)
	if err := copyExecutableFile(newBinaryPath, staged); err != nil {
		return fmt.Errorf("stage portable binary: %w", err)
	}

	backup := filepath.Join(dir, "."+base+".old-"+pid)
	hasOrig := fileExists(absExe)
	if hasOrig {
		if err := os.Rename(absExe, backup); err != nil {
			_ = os.Remove(staged)
			return fmt.Errorf("move current executable aside: %w", err)
		}
	}
	if err := os.Rename(staged, absExe); err != nil {
		_ = os.Remove(staged)
		if hasOrig {
			_ = os.Rename(backup, absExe)
		}
		return fmt.Errorf("swap portable executable: %w", err)
	}
	_ = os.Remove(backup)
	return nil
}

func copyExecutableFile(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(dstPath)
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		_ = os.Remove(dstPath)
		return err
	}
	return dst.Close()
}

func canWriteDir(dir string) bool {
	f, err := os.CreateTemp(dir, ".gotta-upd-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func launchInstallerHelper(exePath, installerPath, workDir, version string) error {
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		return err
	}
	absInst, err := filepath.Abs(installerPath)
	if err != nil {
		return err
	}
	installDir := filepath.Dir(absExe)
	silent := "0"
	if canWriteDir(installDir) {
		silent = "1"
	}

	psExe := "powershell.exe"
	if root := os.Getenv("SystemRoot"); root != "" {
		cand := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if fileExists(cand) {
			psExe = cand
		}
	}

	encoded := encodePowerShellUTF16LE(installerHelperScript())
	cmd := exec.Command(psExe,
		"-NoProfile",
		"-NonInteractive",
		"-WindowStyle", "Hidden",
		"-EncodedCommand", encoded,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNewProcessGroup | detachedProcess,
	}
	cmd.Env = append(os.Environ(),
		"GOTTA_UPD_PID="+strconv.Itoa(os.Getpid()),
		"GOTTA_UPD_INSTALLER="+absInst,
		"GOTTA_UPD_DIR="+installDir,
		"GOTTA_UPD_EXE="+absExe,
		"GOTTA_UPD_WORKDIR="+workDir,
		"GOTTA_UPD_VERSION="+version,
		"GOTTA_UPD_SILENT="+silent,
	)
	return cmd.Start()
}

func installerHelperScript() string {
	return `$ErrorActionPreference = 'Stop'
$pidToWait = [int]$env:GOTTA_UPD_PID
$inst = $env:GOTTA_UPD_INSTALLER
$dir = $env:GOTTA_UPD_DIR
$exe = $env:GOTTA_UPD_EXE
$work = $env:GOTTA_UPD_WORKDIR
$expected = $env:GOTTA_UPD_VERSION
$silent = $env:GOTTA_UPD_SILENT -eq '1'
$skipRelaunch = $env:GOTTA_UPD_SKIP_RELAUNCH -eq '1'
$log = Join-Path $work 'update.log'
function Write-Log([string]$message) {
  Add-Content -LiteralPath $log -Value ((Get-Date -Format o) + ' ' + $message) -Encoding UTF8
}
$installed = $false
try {
  Write-Log ('starting update to ' + $expected + ' using ' + $inst)
  for ($i = 0; $i -lt 300; $i++) {
    if ($pidToWait -le 0 -or -not (Get-Process -Id $pidToWait -ErrorAction SilentlyContinue)) { break }
    Start-Sleep -Milliseconds 100
  }
  if (-not (Test-Path -LiteralPath $inst)) {
    throw ('downloaded installer is missing: ' + $inst)
  }
  $start = @{FilePath = $inst; Wait = $true; PassThru = $true}
  if ($silent -and $dir) {
    $start.ArgumentList = "/S /D=$dir"
  }
  Write-Log ('running installer for ' + $dir)
  $process = Start-Process @start
  if ($process.ExitCode -ne 0) {
    throw ('installer exited with code ' + $process.ExitCode)
  }
  if (-not $exe -or -not (Test-Path -LiteralPath $exe)) {
    throw ('installed executable is missing: ' + $exe)
  }
  $actual = (Get-Item -LiteralPath $exe).VersionInfo.ProductVersion
  if ([string]::IsNullOrWhiteSpace($actual)) {
    throw 'installed executable has no product version'
  }
  $actual = $actual.Trim().TrimStart('v')
  if ($expected -and $actual -ne $expected.TrimStart('v')) {
    throw ('version after install is ' + $actual + ', expected ' + $expected)
  }
  $installed = $true
  Write-Log ('update installed successfully; version ' + $actual)
} catch {
  Write-Log ('update failed: ' + $_.Exception.Message)
  if (-not $skipRelaunch) {
    if ($exe -and (Test-Path -LiteralPath $exe)) {
      Start-Process -FilePath $exe | Out-Null
    }
    Add-Type -AssemblyName PresentationFramework
    [System.Windows.MessageBox]::Show(
      ('Gotta update failed.' + [Environment]::NewLine + [Environment]::NewLine + $_.Exception.Message + [Environment]::NewLine + [Environment]::NewLine + 'Log: ' + $log),
      'Gotta update',
      [System.Windows.MessageBoxButton]::OK,
      [System.Windows.MessageBoxImage]::Error) | Out-Null
  }
}
if ($installed) {
  if (-not $skipRelaunch -and $exe) {
    Start-Process -FilePath $exe | Out-Null
  }
  if ($work -and (Test-Path -LiteralPath $work)) {
    Remove-Item -LiteralPath $work -Recurse -Force
  }
}
`
}

func encodePowerShellUTF16LE(script string) string {
	u := utf16.Encode([]rune(script))
	raw := make([]byte, len(u)*2)
	for i, v := range u {
		raw[2*i] = byte(v)
		raw[2*i+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(raw)
}
