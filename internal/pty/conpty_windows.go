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
	"strings"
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

// EnsureConPTYLayout ensures dir holds Windows Terminal's ConPTY binaries in
// the layout herdr-core (x64) expects beside hc.exe:
// <dir>/conpty/conpty.dll and <dir>/conpty/x64/OpenConsole.exe.
// Existing non-empty files are left untouched.
func EnsureConPTYLayout(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("pty: conpty target directory is empty")
	}
	files := []struct {
		src string
		dst string
	}{
		{"conpty/x64/conpty.dll", filepath.Join(dir, "conpty", "conpty.dll")},
		{"conpty/x64/OpenConsole.exe", filepath.Join(dir, "conpty", "x64", "OpenConsole.exe")},
	}
	for _, f := range files {
		if err := extractEmbeddedFile(f.src, f.dst); err != nil {
			return err
		}
	}
	return nil
}

func extractConpty(dir, goarch string) error {
	arch := goarch
	if arch == "amd64" {
		arch = "x64"
	}
	for _, name := range []string{"conpty.dll", "OpenConsole.exe"} {
		if err := extractEmbeddedFile("conpty/"+arch+"/"+name, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func extractEmbeddedFile(src, dst string) error {
	if st, err := os.Stat(dst); err == nil && !st.IsDir() && st.Size() > 0 {
		return nil
	}
	data, err := conptyFS.ReadFile(src)
	if err != nil {
		return err
	}
	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(parent, ".conpty-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		if st, serr := os.Stat(dst); serr == nil && !st.IsDir() && st.Size() > 0 {
			return nil
		}
		return err
	}
	return nil
}
