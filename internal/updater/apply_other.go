//go:build !windows

package updater

import "errors"

// DetectInstallMode falls back to ModePortable on non-Windows platforms.
func DetectInstallMode(string) InstallMode { return ModePortable }

// CleanupLeftovers is a no-op on non-Windows platforms.
func CleanupLeftovers() {}

// ApplyDownloaded reports that in-app auto-update is currently Windows-only.
func ApplyDownloaded(InstallMode, string, string, string, string) (bool, error) {
	return false, errors.New("updater: in-app updates are only supported on Windows")
}
