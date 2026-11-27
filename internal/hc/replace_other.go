//go:build !windows

package hc

import (
	"os"
	"path/filepath"
	"strings"
)

func replaceBinary(dstPath, stagedPath string) error {
	if err := os.Chmod(stagedPath, 0o755); err != nil {
		_ = os.Remove(stagedPath)
		return err
	}
	if err := os.Rename(stagedPath, dstPath); err != nil {
		_ = os.Remove(stagedPath)
		return err
	}
	return nil
}

// CleanupManagedLeftovers removes stale temporary files in ManagedDir.
func CleanupManagedLeftovers() {
	dir := ManagedDir()
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".hc.old-") ||
			strings.HasPrefix(name, ".hc.new-") ||
			strings.HasPrefix(name, ".dl-") ||
			strings.HasPrefix(name, ".stage-") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}
