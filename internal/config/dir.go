// Package config locates Gotta's configuration directory and version metadata.
package config

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// Version is the fallback app release version (mygo.json "version").
// Built release binaries may override this via -ldflags "-X gotta/internal/config.Version=...".
var Version = "0.2.0-beta.11"

// Repo is the GitHub repository slug used for release checks and links.
const Repo = "WangsYi/gotta-term"

var runtimeVersion atomic.Value // string

// SetRuntimeVersion overrides the running version reported by CurrentVersion
// (typically from embedded mygo.json or mygo.App.Version at startup).
func SetRuntimeVersion(v string) {
	v = strings.TrimSpace(strings.TrimPrefix(v, "v"))
	if v != "" {
		runtimeVersion.Store(v)
	}
}

// CurrentVersion returns the active runtime version, falling back to Version.
func CurrentVersion() string {
	if v, ok := runtimeVersion.Load().(string); ok && v != "" {
		return v
	}
	return Version
}

// Dir returns the app's config directory, creating it when needed.
// Setting GOTTA_CONFIG_DIR overrides the platform default.
func Dir() (string, error) {
	dir := strings.TrimSpace(os.Getenv("GOTTA_CONFIG_DIR"))
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(base, "gotta")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}
