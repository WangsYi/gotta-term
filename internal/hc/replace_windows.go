//go:build windows

package hc

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// replaceBinary swaps stagedPath into dstPath safely on Windows. If dstPath is
// currently running (for instance `hc.exe` serving terminals), Windows still
// permits renaming it aside before moving the new binary into place.
func replaceBinary(dstPath, stagedPath string) error {
	absDst, err := filepath.Abs(dstPath)
	if err != nil {
		return err
	}
	dir := filepath.Dir(absDst)
	base := filepath.Base(absDst)
	suffix := strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	backup := filepath.Join(dir, "."+base+".old-"+suffix)

	hadOrig := isRegularFile(absDst)
	if hadOrig {
		if err := os.Rename(absDst, backup); err != nil {
			_ = os.Remove(stagedPath)
			return fmt.Errorf("move existing binary aside: %w", err)
		}
	}
	if err := os.Rename(stagedPath, absDst); err != nil {
		_ = os.Remove(stagedPath)
		if hadOrig {
			_ = os.Rename(backup, absDst)
		}
		return fmt.Errorf("install new binary: %w", err)
	}
	// If hc.exe is running, Windows denies deleting backup until it exits;
	// CleanupManagedLeftovers removes it on a future startup.
	_ = os.Remove(backup)
	return nil
}

// CleanupManagedLeftovers removes stale backup or temporary files in ManagedDir
// and its ConPTY subdirectories.
func CleanupManagedLeftovers() {
	dir := ManagedDir()
	if dir == "" {
		return
	}
	for _, sub := range []string{
		dir,
		filepath.Join(dir, "conpty"),
		filepath.Join(dir, "conpty", "x64"),
	} {
		cleanupLeftoversInDir(sub)
	}
}

func cleanupLeftoversInDir(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".hc.exe.old-") ||
			strings.HasPrefix(name, ".hc.exe.new-") ||
			strings.HasPrefix(name, ".hc.old-") ||
			strings.HasPrefix(name, ".hc.new-") ||
			strings.HasPrefix(name, ".conpty.dll.old-") ||
			strings.HasPrefix(name, ".conpty.dll.new-") ||
			strings.HasPrefix(name, ".OpenConsole.exe.old-") ||
			strings.HasPrefix(name, ".OpenConsole.exe.new-") ||
			strings.HasPrefix(name, ".dl-") ||
			strings.HasPrefix(name, ".stage-") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}
