package hc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Where a resolved hc came from, in the order Resolve tries them.
const (
	// SourceExplicit is a binary the user named (a connection's own hc).
	SourceExplicit = "explicit"
	// SourcePath is an hc on PATH, installed system-wide.
	SourcePath = "path"
	// SourceDefault is where hc's own installer puts it when PATH does
	// not have it: %LOCALAPPDATA%\Programs\herdr-core on Windows,
	// ~/.local/bin elsewhere.
	SourceDefault = "default"
	// SourceBundled is the hc that ships inside the app: the one the
	// installer laid next to the executable.
	SourceBundled = "bundled"
)

// ErrNoBin is what Resolve returns when no hc exists anywhere: not on
// PATH, not where hc's installer puts it, and not bundled with the app.
var ErrNoBin = errors.New("hc: no hc binary found")

// BundledBin is the hc that ships inside the app, "" when the install
// does not have one. It sits next to the executable, where the app's
// resources are installed (mygo's resources/windows-amd64/hc.exe
// becomes hc.exe beside gotta.exe).
func BundledBin() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	dir := filepath.Dir(exe)
	name := "hc"
	if runtime.GOOS == "windows" {
		name = "hc.exe"
	}
	for _, p := range []string{
		filepath.Join(dir, name),
		filepath.Join(dir, "herdr-core", name),
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// installDirBin is where hc's own installer puts the binary: the same
// DefaultBin falls back to, named for what it is.
func installDirBin() string {
	if runtime.GOOS == "windows" {
		if base := os.Getenv("LOCALAPPDATA"); base != "" {
			p := filepath.Join(base, "Programs", "herdr-core", "hc.exe")
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		if home := os.Getenv("USERPROFILE"); home != "" {
			p := filepath.Join(home, "AppData", "Local", "Programs", "herdr-core", "hc.exe")
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		return ""
	}
	p := filepath.Join(os.Getenv("HOME"), ".local", "bin", "hc")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return ""
}

// Version runs `bin --version` and returns the version it prints
// ("0.1.17"), "" when it cannot be had. A binary that does not run is
// not a version to compare, so the caller treats "" as unknown.
func Version(ctx context.Context, bin string) string {
	if bin == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--version")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	// "hc 0.1.17" — the last field is the version.
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return ""
	}
	return fields[len(fields)-1]
}

// Resolved is the hc a connection will use, and where it came from.
type Resolved struct {
	Bin     string
	Source  string
	Version string
}

// Resolve picks the hc for a connection: the one it names, else PATH,
// else hc's own install dir, else the copy bundled with the app. The
// bundled copy is the last resort so a user's own hc — which they
// update on their own schedule — wins by default.
func Resolve(ctx context.Context, explicit string) (Resolved, error) {
	if explicit != "" {
		if _, err := os.Stat(explicit); err != nil {
			return Resolved{}, fmt.Errorf("hc: %s: %w", explicit, err)
		}
		return Resolved{Bin: explicit, Source: SourceExplicit, Version: Version(ctx, explicit)}, nil
	}
	for _, cand := range []struct {
		bin    string
		source string
	}{
		{lookPath(), SourcePath},
		{installDirBin(), SourceDefault},
		{BundledBin(), SourceBundled},
	} {
		if cand.bin == "" {
			continue
		}
		return Resolved{Bin: cand.bin, Source: cand.source, Version: Version(ctx, cand.bin)}, nil
	}
	return Resolved{}, ErrNoBin
}

func lookPath() string {
	if p, err := exec.LookPath("hc"); err == nil {
		return p
	}
	return ""
}

// SameVersion reports whether two hc versions are the same release. An
// empty version is unknown: it counts as the same, since a binary that
// will not say its version is not a reason to nag the user.
func SameVersion(a, b string) bool {
	if a == "" || b == "" {
		return true
	}
	return strings.TrimSpace(a) == strings.TrimSpace(b)
}
