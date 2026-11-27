// The bundled ConPTY is Gotta's patched Windows Terminal build
// (internal/pty/conpty, LICENSE-WINDOWS-TERMINAL). It understands the
// private reset-grid OSC (ESC]9279) the shell integration emits, which
// the inbox conhost lacks. Extract it once into the user cache (the DLL
// is in the binary via go:embed) and load it from there; fall back to
// the inbox kernel32 ConPTY when extraction or loading fails.
package pty

import (
	"crypto/sha256"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
)

//go:embed conpty/x64/conpty.dll conpty/x64/OpenConsole.exe conpty/arm64/conpty.dll conpty/arm64/OpenConsole.exe
var conptyFS embed.FS

var (
	procCreatePseudoConsole   *syscall.Proc
	procResizePseudoConsole   *syscall.Proc
	procClosePseudoConsole    *syscall.Proc
	procShowHidePseudoConsole *syscall.Proc
	procReleasePseudoConsole  *syscall.Proc
	conptyOnce                sync.Once
	conptyLoadErr             error
)

// kernelProc resolves name against kernel32 eagerly so its shape matches
// the conpty.dll procs.
func kernelProc(name string) *syscall.Proc {
	k, err := syscall.LoadDLL("kernel32.dll")
	if err != nil {
		conptyLoadErr = err
		return nil
	}
	p, err := k.FindProc(name)
	if err != nil {
		conptyLoadErr = err
	}
	return p
}

func loadConpty() {
	var conptyMod *syscall.DLL
	if arch := runtime.GOARCH; arch == "amd64" || arch == "arm64" {
		dir := conptyDir()
		if err := extractConpty(dir, arch); err == nil {
			if mod, err := syscall.LoadDLL(filepath.Join(dir, "conpty.dll")); err == nil {
				conptyMod = mod
			} else {
				conptyLoadErr = err
			}
		} else {
			conptyLoadErr = err
		}
	}
	if conptyMod != nil {
		get := func(name string) *syscall.Proc {
			p, err := conptyMod.FindProc(name)
			if err != nil {
				conptyLoadErr = err
			}
			return p
		}
		procCreatePseudoConsole = get("CreatePseudoConsole")
		procResizePseudoConsole = get("ResizePseudoConsole")
		procClosePseudoConsole = get("ClosePseudoConsole")
		procShowHidePseudoConsole = get("ConptyShowHidePseudoConsole")
		procReleasePseudoConsole = get("ConptyReleasePseudoConsole")
		return
	}
	procCreatePseudoConsole = kernelProc("CreatePseudoConsole")
	procResizePseudoConsole = kernelProc("ResizePseudoConsole")
	procClosePseudoConsole = kernelProc("ClosePseudoConsole")
}

// conptyDir is the cache dir the embedded binaries extract to, keyed by
// their content so new builds land in a fresh path.
func conptyDir() string {
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	b, _ := conptyFS.ReadFile("conpty/" + arch + "/conpty.dll")
	sum := sha256.Sum256(b)
	cache, _ := os.UserCacheDir()
	return filepath.Join(cache, "gotta", fmt.Sprintf("conpty-%x", sum[:6]))
}

func extractConpty(dir, goarch string) error {
	arch := goarch
	if arch == "amd64" {
		arch = "x64"
	}
	for _, name := range []string{"conpty.dll", "OpenConsole.exe"} {
		src := "conpty/" + arch + "/" + name
		dst := filepath.Join(dir, name)
		if st, err := os.Stat(dst); err == nil && st.Size() > 0 {
			continue
		}
		data, err := conptyFS.ReadFile(src)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}
