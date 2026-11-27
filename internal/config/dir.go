// Package config locates Gotta's configuration directory.
package config

import (
	"os"
	"path/filepath"
)

// Version is the app release version (mygo.json "version").
const Version = "0.1.5"

// Dir returns the app's config directory, creating it when needed.
func Dir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "gotta")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}
