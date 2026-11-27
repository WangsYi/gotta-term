package hc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// BundledLinux returns the managed or bundled linux hc for a machine of arch
// ("amd64" or "arm64"; anything else is read as amd64, the release this
// app shipped with first), "" when this install carries none.
func BundledLinux(arch string) string {
	if p := ManagedLinux(arch); p != "" {
		return p
	}
	name := "x86_64"
	if arch == "arm64" {
		name = "aarch64"
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	dir := filepath.Dir(exe)
	for _, p := range []string{
		filepath.Join(dir, "herdr-core", "linux-"+name),
		filepath.Join(dir, "herdr-core", "herdr-core-linux-"+name),
		filepath.Join(dir, "hc-linux-"+name),
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// RemoteArch is the far machine's architecture, named the way the
// bundled cores are: "amd64" or "arm64", "" when it cannot say.
func (h Hop) RemoteArch(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := h.sh(ctx, "uname -m").Output()
	if err != nil {
		return ""
	}
	switch strings.TrimSpace(string(out)) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	}
	return ""
}

// Hop reaches a core on a machine without a local one: a WSL distro, or
// an ssh target. Exactly one of the two is set.
type Hop struct {
	Wsl string
	Via string
}

// HopOf is the connection's way in, when it is a hop at all: false for
// a core this machine runs itself.
func HopOf(opts Options) (Hop, bool) {
	switch {
	case opts.Wsl != "":
		return Hop{Wsl: opts.Wsl}, true
	case opts.Via != "":
		return Hop{Via: opts.Via}, true
	}
	return Hop{}, false
}

// sh runs one shell line on the far side. WSL takes the arguments as
// they are; ssh joins its own into one command string, so the line
// travels quoted.
func (h Hop) sh(ctx context.Context, line string) *exec.Cmd {
	if h.Wsl != "" {
		cmd := exec.CommandContext(ctx, "wsl.exe", "-d", h.Wsl, "sh", "-c", line)
		hideWindow(cmd)
		return cmd
	}
	cmd := exec.CommandContext(ctx, "ssh", h.Via, "sh -c '"+line+"'")
	hideWindow(cmd)
	return cmd
}

// RemoteHasHC reports whether the far machine has an hc: one on PATH,
// or the one DeployLinux puts in ~/.local/bin, which the non-interactive
// shells here and on the far side may not have on PATH at all.
func (h Hop) RemoteHasHC(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := h.sh(ctx, `export PATH="$HOME/.local/bin:$PATH"; command -v hc >/dev/null 2>&1`)
	return cmd.Run() == nil
}

// RemoteVersion is the hc the far machine answers with: the one on PATH,
// or the one DeployLinux installs, which non-interactive shells here may
// not have on PATH. "" when the machine has none that runs.
func (h Hop) RemoteVersion(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := h.sh(ctx, `export PATH="$HOME/.local/bin:$PATH"; hc --version 2>/dev/null`)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	// "hc 0.1.17" — the last field is the version, the way Version
	// reads a local one, so the two are comparable.
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return ""
	}
	return fields[len(fields)-1]
}

// RemoteRunning reports whether a core is up on the far machine. A core
// that runs holds its binary open: writing over it fails with "text file
// busy" until it stops.
func (h Hop) RemoteRunning(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := h.sh(ctx, `export PATH="$HOME/.local/bin:$PATH"; hc server status >/dev/null 2>&1`)
	return cmd.Run() == nil
}

// remoteStop and remoteStart are the two halves of replacing a binary a
// running core holds open. Stopping parks the terminals a core was told
// to keep and ends the rest — which is why the caller asks first.
func (h Hop) remoteStop(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_ = h.sh(ctx, `export PATH="$HOME/.local/bin:$PATH"; hc server stop >/dev/null 2>&1`).Run()
}

func (h Hop) remoteStart(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_ = h.sh(ctx, `export PATH="$HOME/.local/bin:$PATH"; hc server start >/dev/null 2>&1`).Run()
}

// DeployLinux installs the bundled linux hc on the far machine, into
// ~/.local/bin: one write over stdin, then made executable. The binary
// is streamed rather than copied from a path, so it works whether or
// not the far side can see this machine's files.
//
// A core that is running holds its own binary open, and Linux refuses to
// write over a file that is being executed. So a running core is stopped
// first and started again afterwards — the same thing `hc update` does.
func (h Hop) DeployLinux(ctx context.Context, binPath string) error {
	data, err := os.ReadFile(binPath)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return errors.New("hc: the bundled linux hc is empty")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	wasRunning := h.RemoteRunning(ctx)
	if wasRunning {
		h.remoteStop(ctx)
	}
	if err := h.writeBinary(ctx, data); err != nil {
		// A core that came up between the check and the write holds the
		// file again: stop once more, then let the error stand.
		if strings.Contains(err.Error(), "busy") {
			h.remoteStop(ctx)
			err = h.writeBinary(ctx, data)
		}
		if err != nil {
			if wasRunning {
				h.remoteStart(ctx)
			}
			return err
		}
	}
	// It is installed when it answers with its version, from the place
	// it was written to: nothing on the far side has refreshed its
	// PATH for us.
	ver := h.sh(ctx, `"$HOME/.local/bin/hc" --version`)
	if out, err := ver.Output(); err != nil || len(bytes.TrimSpace(out)) == 0 {
		return errors.New("hc: the install landed, but the binary does not run")
	}
	// Start the core, the last step the official installer takes: a
	// fresh machine has the binary but no server, and the first
	// attach that comes looking finds nothing.
	h.remoteStart(ctx)
	return nil
}

// writeBinary streams the bytes into ~/.local/bin/hc and makes them
// executable. One command, so the file is never half-written and half
// running.
func (h Hop) writeBinary(ctx context.Context, data []byte) error {
	cmd := h.sh(ctx, `mkdir -p ~/.local/bin && cat > ~/.local/bin/hc.new && chmod +x ~/.local/bin/hc.new && mv -f ~/.local/bin/hc.new ~/.local/bin/hc`)
	cmd.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := bytes.TrimSpace(stderr.Bytes()); len(msg) > 0 {
			return errors.New(string(msg))
		}
		return err
	}
	return nil
}

// InstallLine is the one line to install herdr core by hand on the far
// side, for when this install bundled nothing to copy over.
func InstallLine() string {
	if runtime.GOOS == "windows" {
		return "irm https://releases.herdr.dev/core/install.ps1 | iex"
	}
	return "curl -fsSL https://releases.herdr.dev/core/install.sh | sh"
}

// FarInstallLine is the same for a machine reached over ssh or wsl:
// Linux there, whatever this machine runs.
func FarInstallLine() string {
	return "curl -fsSL https://releases.herdr.dev/core/install.sh | sh"
}
