//go:build windows

package updater

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gotta/internal/config"
	"gotta/internal/i18n"
)

const (
	createNewProcessGroup = 0x00000200
	createNoWindow        = 0x08000000
)

var procAllowSetForegroundWindow = syscall.NewLazyDLL("user32.dll").NewProc("AllowSetForegroundWindow")

func allowSetForegroundWindow() {
	// ASFW_ANY (-1) lets the detached helper / relaunched window take focus
	// after Gotta quits.
	_, _, _ = procAllowSetForegroundWindow.Call(^uintptr(0))
}

// DetectInstallMode inspects exePath's directory to identify whether Gotta was
// installed via the NSIS installer or is running as a portable exe.
func DetectInstallMode(exePath string) InstallMode {
	if real, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = real
	}
	dir := filepath.Dir(exePath)
	if fileExists(filepath.Join(dir, "Uninstall.exe")) {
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
			if !e.IsDir() || !strings.HasPrefix(e.Name(), "gotta-update-") || e.Name() == "gotta-update-cache" {
				continue
			}
			if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
				_ = os.RemoveAll(filepath.Join(tempDir, e.Name()))
			}
		}
	}
	cacheRoot := filepath.Join(tempDir, "gotta-update-cache")
	if entries, err := os.ReadDir(cacheRoot); err == nil {
		cacheCutoff := time.Now().Add(-7 * 24 * time.Hour)
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			if info, err := e.Info(); err == nil && info.ModTime().Before(cacheCutoff) {
				_ = os.RemoveAll(filepath.Join(cacheRoot, e.Name()))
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
	return launchInstallerHelperForPID(os.Getpid(), exePath, installerPath, workDir, version)
}

func launchInstallerHelperForPID(waitPID int, exePath, installerPath, workDir, version string) error {
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		return err
	}
	absInst, err := filepath.Abs(installerPath)
	if err != nil {
		return err
	}
	absWork, err := filepath.Abs(workDir)
	if err != nil {
		return err
	}
	installDir := filepath.Dir(absExe)
	silent := "0"
	if canWriteDir(installDir) {
		silent = "1"
	}

	scriptPath := filepath.Join(absWork, "update.ps1")
	if err := os.WriteFile(scriptPath, []byte(installerHelperScript()), 0o600); err != nil {
		return fmt.Errorf("write update helper script: %w", err)
	}

	psExe := "powershell.exe"
	if root := os.Getenv("SystemRoot"); root != "" {
		cand := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if fileExists(cand) {
			psExe = cand
		}
	}

	allowSetForegroundWindow()

	// Run from %TEMP% so the helper holds no directory handle on installDir
	// or workDir while updating or cleaning up. Avoid DETACHED_PROCESS (which
	// makes PowerShell 5.1 exit silently with code 0) and avoid
	// `-WindowStyle Hidden -EncodedCommand` (which triggers Windows Defender
	// Cloud Protection stalls/blocks from unsigned binaries); HideWindow +
	// CREATE_NO_WINDOW keeps the console completely hidden while reading the
	// helper script file directly.
	cmd := exec.Command(psExe,
		"-NoProfile",
		"-NonInteractive",
		"-ExecutionPolicy", "Bypass",
		"-Command", "& ([scriptblock]::Create([IO.File]::ReadAllText($env:GOTTA_UPD_SCRIPT)))",
	)
	cmd.Dir = os.TempDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNewProcessGroup | createNoWindow,
	}
	logCopy := ""
	if cfgDir, err := config.Dir(); err == nil {
		logCopy = filepath.Join(cfgDir, "last-update.log")
	}

	cmd.Env = append(os.Environ(),
		"GOTTA_UPD_PID="+strconv.Itoa(waitPID),
		"GOTTA_UPD_INSTALLER="+absInst,
		"GOTTA_UPD_DIR="+installDir,
		"GOTTA_UPD_EXE="+absExe,
		"GOTTA_UPD_WORKDIR="+absWork,
		"GOTTA_UPD_SCRIPT="+scriptPath,
		"GOTTA_UPD_VERSION="+version,
		"GOTTA_UPD_SILENT="+silent,
		"GOTTA_UPD_LANG="+i18n.Current(),
		"GOTTA_UPD_LOG_COPY="+logCopy,
	)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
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
$lang = $env:GOTTA_UPD_LANG
$logCopy = $env:GOTTA_UPD_LOG_COPY
$log = Join-Path $work 'update.log'
function Write-Log([string]$message) {
  Add-Content -LiteralPath $log -Value ((Get-Date -Format o) + ' ' + $message) -Encoding UTF8
}
function Save-LogCopy {
  if ($logCopy -and (Test-Path -LiteralPath $log)) {
    Copy-Item -LiteralPath $log -Destination $logCopy -Force -ErrorAction SilentlyContinue
  }
}
$script:updForm = $null
function Show-Progress {
  if ($skipRelaunch) { return }
  try {
    Add-Type -AssemblyName System.Windows.Forms
    Add-Type -AssemblyName System.Drawing
    $f = New-Object System.Windows.Forms.Form
    $f.Text = 'Gotta'
    $f.Size = New-Object System.Drawing.Size(380, 104)
    $f.StartPosition = 'CenterScreen'
    $f.FormBorderStyle = 'FixedDialog'
    $f.ControlBox = $false
    $f.TopMost = $true
    $f.ShowInTaskbar = $true
    $lbl = New-Object System.Windows.Forms.Label
    $lbl.Location = New-Object System.Drawing.Point(16, 16)
    $lbl.Size = New-Object System.Drawing.Size(344, 22)
    $verLabel = if ($expected) { ' v' + $expected.TrimStart('v') } else { '' }
    if ($lang -like 'zh*') {
      $lbl.Text = '正在安装 Gotta' + $verLabel + '，完成后将自动重启…'
    } else {
      $lbl.Text = 'Installing Gotta' + $verLabel + ', restarting automatically…'
    }
    $bar = New-Object System.Windows.Forms.ProgressBar
    $bar.Location = New-Object System.Drawing.Point(16, 44)
    $bar.Size = New-Object System.Drawing.Size(334, 16)
    $bar.Style = 'Marquee'
    $bar.MarqueeAnimationSpeed = 25
    $f.Controls.Add($lbl)
    $f.Controls.Add($bar)
    $f.Show()
    $f.Refresh()
    [System.Windows.Forms.Application]::DoEvents()
    $script:updForm = $f
  } catch {}
}
function Pump-UI {
  try {
    if ($script:updForm -and -not $script:updForm.IsDisposed) {
      [System.Windows.Forms.Application]::DoEvents()
    }
  } catch {}
}
function Close-Progress {
  try {
    if ($script:updForm -and -not $script:updForm.IsDisposed) {
      $script:updForm.Close()
      $script:updForm.Dispose()
    }
  } catch {}
  $script:updForm = $null
}
function Start-Relaunch {
  if (-not $skipRelaunch -and $exe -and (Test-Path -LiteralPath $exe)) {
    $wd = if ($dir) { $dir } else { Split-Path -Parent $exe }
    if ($wd) {
      Start-Process -FilePath $exe -WorkingDirectory $wd -WindowStyle Normal | Out-Null
    } else {
      Start-Process -FilePath $exe -WindowStyle Normal | Out-Null
    }
  }
}
$installed = $false
$stagedOld = $null
try {
  Write-Log ('starting update to ' + $expected + ' using ' + $inst)
  Show-Progress
  for ($i = 0; $i -lt 300; $i++) {
    if ($pidToWait -le 0 -or -not (Get-Process -Id $pidToWait -ErrorAction SilentlyContinue)) { break }
    Pump-UI
    Start-Sleep -Milliseconds 100
  }
  if (-not (Test-Path -LiteralPath $inst)) {
    throw ('downloaded installer is missing: ' + $inst)
  }
  if ($dir) {
    try {
      $dirPrefix = $dir.TrimEnd('\') + '\'
      $rem = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
        $_.ExecutablePath -and $_.ProcessId -ne $PID -and $_.ExecutablePath.StartsWith($dirPrefix, [StringComparison]::OrdinalIgnoreCase)
      })
      foreach ($p in $rem) {
        Write-Log ('remaining process in install dir: pid=' + $p.ProcessId + ' name=' + $p.Name + ' cmd=' + $p.CommandLine)
      }
    } catch {}
    Get-ChildItem -LiteralPath $dir -Filter '.gotta.exe.old-*' -Force -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue
  }
  if ($silent -and $exe -and (Test-Path -LiteralPath $exe)) {
    $backup = Join-Path $dir ('.' + (Split-Path -Leaf $exe) + '.old-' + $PID)
    try {
      Move-Item -LiteralPath $exe -Destination $backup -Force
      $stagedOld = $backup
      Write-Log ('moved existing executable aside to ' + $backup)
    } catch {
      Write-Log ('could not move existing executable aside: ' + $_.Exception.Message)
    }
  }
  $start = @{FilePath = $inst; PassThru = $true}
  if ($silent -and $dir) {
    $start.ArgumentList = "/S /D=$dir"
    $start.WindowStyle = 'Hidden'
  }
  Write-Log ('running installer for ' + $dir)
  $process = Start-Process @start
  $null = $process.Handle
  while (-not $process.WaitForExit(50)) {
    Pump-UI
  }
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
  if ($stagedOld -and (Test-Path -LiteralPath $stagedOld)) {
    Remove-Item -LiteralPath $stagedOld -Force -ErrorAction SilentlyContinue
  }
  $installed = $true
  Write-Log ('update installed successfully; version ' + $actual)
} catch {
  Write-Log ('update failed: ' + $_.Exception.Message)
  if ($stagedOld -and (Test-Path -LiteralPath $stagedOld)) {
    if (-not (Test-Path -LiteralPath $exe)) {
      try {
        Move-Item -LiteralPath $stagedOld -Destination $exe -Force
        Write-Log ('restored previous executable from ' + $stagedOld)
      } catch {
        Write-Log ('failed to restore previous executable: ' + $_.Exception.Message)
      }
    } else {
      Remove-Item -LiteralPath $stagedOld -Force -ErrorAction SilentlyContinue
    }
  }
  Close-Progress
  Save-LogCopy
  if (-not $skipRelaunch) {
    Start-Relaunch
    Add-Type -AssemblyName PresentationFramework
    [System.Windows.MessageBox]::Show(
      ('Gotta update failed.' + [Environment]::NewLine + [Environment]::NewLine + $_.Exception.Message + [Environment]::NewLine + [Environment]::NewLine + 'Log: ' + $log),
      'Gotta update',
      [System.Windows.MessageBoxButton]::OK,
      [System.Windows.MessageBoxImage]::Error) | Out-Null
  }
}
if ($installed) {
  Save-LogCopy
  Start-Relaunch
  if (-not $skipRelaunch) { Start-Sleep -Milliseconds 150 }
  Close-Progress
  if ($work -and (Test-Path -LiteralPath $work)) {
    Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
  }
}
`
}
