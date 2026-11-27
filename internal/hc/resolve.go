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
	"sync"
	"time"
)

// Where a resolved hc came from, in the order Resolve tries them.
const (
	// SourceExplicit is a binary the user named (a connection's own hc).
	SourceExplicit = "explicit"
	// SourceCustom is the local hc binary path selected by the user.
	SourceCustom = "custom"
	// SourcePath is an hc on PATH, installed system-wide.
	SourcePath = "path"
	// SourceDefault is where hc's own installer puts it when PATH does
	// not have it: %LOCALAPPDATA%\Programs\herdr-core on Windows,
	// ~/.local/bin elsewhere.
	SourceDefault = "default"
	// SourceManaged is a herdr-core downloaded/managed by Gotta itself.
	SourceManaged = "managed"
	// SourceBundled is the hc that ships inside the app: the one the
	// installer laid next to the executable.
	SourceBundled = "bundled"
)

// Resolution modes controlling which hc binary Gotta prefers.
const (
	ModeAuto    = "auto"
	ModeSystem  = "system"
	ModeManaged = "managed"
	ModeCustom  = "custom"
)

// ErrNoBin is what Resolve returns when no hc exists anywhere: not on
// PATH, not where hc's installer puts it, and not bundled with the app.
var ErrNoBin = errors.New("hc: no hc binary found")

// ErrNotInPath is returned in ModeSystem when no `hc` exists on PATH.
var ErrNotInPath = errors.New("hc: hc not found in system PATH")

// ErrCustomPathEmpty is returned in ModeCustom when no local path was set.
var ErrCustomPathEmpty = errors.New("hc: custom hc path is not configured")

// Config configures how Gotta chooses a local hc binary when a connection
// does not specify an explicit per-connection binary.
type Config struct {
	Mode       string
	CustomPath string
}

var (
	configMu     sync.RWMutex
	activeConfig = Config{Mode: ModeAuto}
)

// NormalizeMode coerces any mode string into one of the four supported values.
func NormalizeMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ModeSystem:
		return ModeSystem
	case ModeManaged:
		return ModeManaged
	case ModeCustom:
		return ModeCustom
	default:
		return ModeAuto
	}
}

// cleanBinaryPath trims whitespace and accidental surrounding quotes pasted
// from Explorer's "Copy as path".
func cleanBinaryPath(p string) string {
	p = strings.TrimSpace(p)
	if len(p) >= 2 {
		if (p[0] == '"' && p[len(p)-1] == '"') || (p[0] == '\'' && p[len(p)-1] == '\'') {
			p = strings.TrimSpace(p[1 : len(p)-1])
		}
	}
	return p
}

// SetConfig updates the process-wide hc resolution preference.
func SetConfig(cfg Config) {
	cfg.Mode = NormalizeMode(cfg.Mode)
	cfg.CustomPath = cleanBinaryPath(cfg.CustomPath)
	configMu.Lock()
	activeConfig = cfg
	configMu.Unlock()
}

// CurrentConfig returns the active process-wide hc resolution config.
func CurrentConfig() Config {
	configMu.RLock()
	cfg := activeConfig
	configMu.RUnlock()
	cfg.Mode = NormalizeMode(cfg.Mode)
	cfg.CustomPath = cleanBinaryPath(cfg.CustomPath)
	return cfg
}

func binName() string {
	if runtime.GOOS == "windows" {
		return "hc.exe"
	}
	return "hc"
}

func isRegularFile(p string) bool {
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// ManagedDir returns the directory where Gotta stores downloaded/managed
// herdr-core binaries (%LOCALAPPDATA%\gotta\herdr-core on Windows, or
// GOTTA_HC_DIR when set).
func ManagedDir() string {
	if p := strings.TrimSpace(os.Getenv("GOTTA_HC_DIR")); p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		if base := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); base != "" {
			return filepath.Join(base, "gotta", "herdr-core")
		}
		if home := strings.TrimSpace(os.Getenv("USERPROFILE")); home != "" {
			return filepath.Join(home, "AppData", "Local", "gotta", "herdr-core")
		}
	} else if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "gotta", "herdr-core")
	} else if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".local", "share", "gotta", "herdr-core")
	}
	if dir, err := os.UserCacheDir(); err == nil && dir != "" {
		return filepath.Join(dir, "gotta", "herdr-core")
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "gotta", "herdr-core")
	}
	return ""
}

// ManagedBin returns the Gotta-managed local hc executable path, or "" if
// none has been installed yet.
func ManagedBin() string {
	dir := ManagedDir()
	if dir == "" {
		return ""
	}
	p := filepath.Join(dir, binName())
	if isRegularFile(p) {
		return p
	}
	return ""
}

// ManagedLinux returns a Gotta-managed Linux herdr-core binary for arch
// ("amd64" or "arm64"), or "" if absent.
func ManagedLinux(arch string) string {
	dir := ManagedDir()
	if dir == "" {
		return ""
	}
	name := "x86_64"
	if arch == "arm64" {
		name = "aarch64"
	}
	p := filepath.Join(dir, "linux-"+name)
	if isRegularFile(p) {
		return p
	}
	return ""
}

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

// SystemPathBin returns `hc` resolved from the system PATH, or "".
func SystemPathBin() string { return lookPath() }

// InstallDirBin returns `hc` resolved from herdr-core's default install
// directory, or "".
func InstallDirBin() string { return installDirBin() }

// Resolve picks the hc for a connection using the current Config.
func Resolve(ctx context.Context, explicit string) (Resolved, error) {
	return ResolveWith(ctx, explicit, CurrentConfig())
}

// ResolveWith picks the hc for a connection under cfg. An explicit binary on
// the connection always wins regardless of mode.
func ResolveWith(ctx context.Context, explicit string, cfg Config) (Resolved, error) {
	explicit = cleanBinaryPath(explicit)
	if explicit != "" {
		st, err := os.Stat(explicit)
		if err != nil {
			return Resolved{}, fmt.Errorf("hc: %s: %w", explicit, err)
		}
		if st.IsDir() {
			return Resolved{}, fmt.Errorf("hc: %s is a directory", explicit)
		}
		return Resolved{Bin: explicit, Source: SourceExplicit, Version: Version(ctx, explicit)}, nil
	}

	switch NormalizeMode(cfg.Mode) {
	case ModeCustom:
		p := cleanBinaryPath(cfg.CustomPath)
		if p == "" {
			return Resolved{}, ErrCustomPathEmpty
		}
		st, err := os.Stat(p)
		if err != nil {
			return Resolved{}, fmt.Errorf("hc: %s: %w", p, err)
		}
		if st.IsDir() {
			return Resolved{}, fmt.Errorf("hc: %s is a directory", p)
		}
		return Resolved{Bin: p, Source: SourceCustom, Version: Version(ctx, p)}, nil

	case ModeSystem:
		p := lookPath()
		if p == "" {
			return Resolved{}, ErrNotInPath
		}
		return Resolved{Bin: p, Source: SourcePath, Version: Version(ctx, p)}, nil

	case ModeManaged:
		for _, cand := range []struct {
			bin    string
			source string
		}{
			{ManagedBin(), SourceManaged},
			{BundledBin(), SourceBundled},
		} {
			if cand.bin == "" {
				continue
			}
			return Resolved{Bin: cand.bin, Source: cand.source, Version: Version(ctx, cand.bin)}, nil
		}
		return Resolved{}, ErrNoBin

	default: // ModeAuto
		for _, cand := range []struct {
			bin    string
			source string
		}{
			{lookPath(), SourcePath},
			{installDirBin(), SourceDefault},
			{ManagedBin(), SourceManaged},
			{BundledBin(), SourceBundled},
		} {
			if cand.bin == "" {
				continue
			}
			return Resolved{Bin: cand.bin, Source: cand.source, Version: Version(ctx, cand.bin)}, nil
		}
		return Resolved{}, ErrNoBin
	}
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
