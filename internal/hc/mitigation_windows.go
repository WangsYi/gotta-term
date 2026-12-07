//go:build windows

package hc

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	envCleanRelaunch   = "GOTTA_CLEAN_RELAUNCH"
	envNoCleanRelaunch = "GOTTA_NO_CLEAN_RELAUNCH"

	processRedirectionTrustPolicy  = 16
	processCreateProcess           = 0x0080
	processQueryLimitedInformation = 0x1000
	procThreadAttributeParentProc  = 0x00020000
	extendedStartupInfoPresent     = 0x00080000
	createUnicodeEnvironment       = 0x00000400
	asfwAny                        = ^uintptr(0)
)

var (
	kernel32Mod                        = syscall.NewLazyDLL("kernel32.dll")
	user32Mod                          = syscall.NewLazyDLL("user32.dll")
	procGetCurrentProcess              = kernel32Mod.NewProc("GetCurrentProcess")
	procOpenProcess                    = kernel32Mod.NewProc("OpenProcess")
	procGetProcessMitigationPolicy     = kernel32Mod.NewProc("GetProcessMitigationPolicy")
	procInitializeProcThreadAttributes = kernel32Mod.NewProc("InitializeProcThreadAttributeList")
	procUpdateProcThreadAttribute      = kernel32Mod.NewProc("UpdateProcThreadAttribute")
	procDeleteProcThreadAttributes     = kernel32Mod.NewProc("DeleteProcThreadAttributeList")
	procCreateProcessW                 = kernel32Mod.NewProc("CreateProcessW")
	procGetShellWindow                 = user32Mod.NewProc("GetShellWindow")
	procGetWindowThreadProcessId       = user32Mod.NewProc("GetWindowThreadProcessId")
	procAllowSetForegroundWindow       = user32Mod.NewProc("AllowSetForegroundWindow")

	warnedPoisonedMu  sync.Mutex
	warnedPoisonedPID = map[int]bool{}
)

type startupInfoEx struct {
	syscall.StartupInfo
	attributes uintptr
}

// ProcessRedirectionTrustEnforced reports whether pid (or the current process
// when pid <= 0) has Windows ProcessRedirectionTrustPolicy (EnforceRedirectionTrust)
// enabled, which blocks following non-admin NTFS junctions such as Scoop's
// "current" directories.
func ProcessRedirectionTrustEnforced(pid int) bool {
	if pid <= 0 {
		h, _, _ := procGetCurrentProcess.Call()
		if h == 0 {
			return false
		}
		return processRedirectionTrustEnforcedHandle(syscall.Handle(h))
	}
	h, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(uint32(pid)))
	if h == 0 {
		return false
	}
	defer syscall.CloseHandle(syscall.Handle(h))
	return processRedirectionTrustEnforcedHandle(syscall.Handle(h))
}

func processRedirectionTrustEnforcedHandle(h syscall.Handle) bool {
	if h == 0 {
		return false
	}
	var val uint32
	r1, _, _ := procGetProcessMitigationPolicy.Call(
		uintptr(h),
		processRedirectionTrustPolicy,
		uintptr(unsafe.Pointer(&val)),
		unsafe.Sizeof(val),
	)
	return r1 != 0 && (val&1) != 0
}

// RedirectionTrustEnforced reports whether the current process has
// ProcessRedirectionTrustPolicy enforced.
func RedirectionTrustEnforced() bool {
	return ProcessRedirectionTrustEnforced(0)
}

// RelaunchCleanViaShell relaunches the current executable as a child of the
// clean desktop shell (explorer.exe) when this process inherited
// EnforceRedirectionTrust (for example from NSIS 3.10+'s Finish page), so
// neither Gotta nor a freshly started `hc serve` keeps the mitigation policy.
// Returns true if a clean child was spawned and the caller should exit.
func RelaunchCleanViaShell() bool {
	if os.Getenv(envCleanRelaunch) == "1" {
		_ = os.Unsetenv(envCleanRelaunch)
		return false
	}
	if os.Getenv(envNoCleanRelaunch) == "1" {
		return false
	}
	if !RedirectionTrustEnforced() {
		return false
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return false
	}
	cwd, _ := os.Getwd()
	hShell, ok := openCleanShellParent()
	if !ok {
		return false
	}
	defer syscall.CloseHandle(hShell)

	_, _, _ = procAllowSetForegroundWindow.Call(asfwAny)
	hProc, err := spawnWithParentProcess(hShell, exe, os.Args[1:], cwd, os.Environ(), envCleanRelaunch, "1", 0)
	if err != nil {
		return false
	}
	_ = syscall.CloseHandle(hProc)
	return true
}

func openCleanShellParent() (syscall.Handle, bool) {
	hwnd, _, _ := procGetShellWindow.Call()
	if hwnd == 0 {
		return 0, false
	}
	var shellPID uint32
	_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&shellPID)))
	if shellPID == 0 {
		return 0, false
	}
	h, _, _ := procOpenProcess.Call(processCreateProcess|processQueryLimitedInformation, 0, uintptr(shellPID))
	if h == 0 {
		return 0, false
	}
	parent := syscall.Handle(h)
	if processRedirectionTrustEnforcedHandle(parent) {
		_ = syscall.CloseHandle(parent)
		return 0, false
	}
	return parent, true
}

func buildCommandLine(exe string, args []string) string {
	parts := make([]string, 0, 1+len(args))
	parts = append(parts, syscall.EscapeArg(exe))
	for _, a := range args {
		parts = append(parts, syscall.EscapeArg(a))
	}
	return strings.Join(parts, " ")
}

func buildUnicodeEnvBlock(env []string, setKey, setVal string) []uint16 {
	var out []uint16
	for _, e := range env {
		eq := strings.IndexByte(e, '=')
		if eq <= 0 {
			continue
		}
		key := e[:eq]
		if strings.EqualFold(key, envCleanRelaunch) {
			continue
		}
		if setKey != "" && strings.EqualFold(key, setKey) {
			continue
		}
		clean := strings.ReplaceAll(e, "\x00", "")
		out = append(out, utf16.Encode([]rune(clean))...)
		out = append(out, 0)
	}
	if setKey != "" {
		entry := strings.ReplaceAll(setKey+"="+setVal, "\x00", "")
		out = append(out, utf16.Encode([]rune(entry))...)
		out = append(out, 0)
	}
	if len(out) == 0 {
		return []uint16{0, 0}
	}
	return append(out, 0)
}

func spawnWithParentProcess(parent syscall.Handle, exe string, args []string, cwd string, env []string, setKey, setVal string, creationFlags uint32) (syscall.Handle, error) {
	exePtr, err := syscall.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	cmdSlice, err := syscall.UTF16FromString(buildCommandLine(exe, args))
	if err != nil {
		return 0, err
	}
	envBlock := buildUnicodeEnvBlock(env, setKey, setVal)
	var cwdSlice []uint16
	var cwdPtr *uint16
	if cwd != "" {
		cwdSlice, err = syscall.UTF16FromString(cwd)
		if err != nil {
			return 0, err
		}
		cwdPtr = &cwdSlice[0]
	}

	var attrSize uintptr
	_, _, _ = procInitializeProcThreadAttributes.Call(0, 1, 0, uintptr(unsafe.Pointer(&attrSize)))
	if attrSize == 0 {
		return 0, fmt.Errorf("InitializeProcThreadAttributeList size=0")
	}
	attrBuf := make([]byte, attrSize)
	r1, _, callErr := procInitializeProcThreadAttributes.Call(
		uintptr(unsafe.Pointer(&attrBuf[0])),
		1,
		0,
		uintptr(unsafe.Pointer(&attrSize)),
	)
	if r1 == 0 {
		return 0, fmt.Errorf("InitializeProcThreadAttributeList: %w", callErr)
	}
	defer procDeleteProcThreadAttributes.Call(uintptr(unsafe.Pointer(&attrBuf[0])))

	parentVal := parent
	r1, _, callErr = procUpdateProcThreadAttribute.Call(
		uintptr(unsafe.Pointer(&attrBuf[0])),
		0,
		procThreadAttributeParentProc,
		uintptr(unsafe.Pointer(&parentVal)),
		unsafe.Sizeof(parentVal),
		0,
		0,
	)
	if r1 == 0 {
		return 0, fmt.Errorf("UpdateProcThreadAttribute: %w", callErr)
	}

	var si startupInfoEx
	si.Cb = uint32(unsafe.Sizeof(si))
	si.attributes = uintptr(unsafe.Pointer(&attrBuf[0]))
	var pi syscall.ProcessInformation
	flags := uint32(extendedStartupInfoPresent|createUnicodeEnvironment) | creationFlags
	r1, _, callErr = procCreateProcessW.Call(
		uintptr(unsafe.Pointer(exePtr)),
		uintptr(unsafe.Pointer(&cmdSlice[0])),
		0,
		0,
		0,
		uintptr(flags),
		uintptr(unsafe.Pointer(&envBlock[0])),
		uintptr(unsafe.Pointer(cwdPtr)),
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	runtime.KeepAlive(exePtr)
	runtime.KeepAlive(cmdSlice)
	runtime.KeepAlive(envBlock)
	runtime.KeepAlive(cwdSlice)
	runtime.KeepAlive(parentVal)
	runtime.KeepAlive(attrBuf)
	if r1 == 0 {
		return 0, fmt.Errorf("CreateProcessW: %w", callErr)
	}
	_ = syscall.CloseHandle(pi.Thread)
	return pi.Process, nil
}

// healLocalServerIfRedirectionTrust restarts an idle local hc server when
// it is running under EnforceRedirectionTrust (e.g. left over from an
// NSIS-launched process) while this process is clean. When live terminals exist
// it preserves them and logs a diagnostic once per server PID.
func healLocalServerIfRedirectionTrust(ctx context.Context, opts Options, bin string) {
	if opts.Wsl != "" || opts.Via != "" || ctx.Err() != nil || RedirectionTrustEnforced() || !isRegularFile(bin) {
		return
	}
	run := func(timeout time.Duration, sub ...string) ([]byte, error) {
		if opts.Session != "" {
			sub = append(sub, "--session", opts.Session)
		}
		rctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		cmd := exec.CommandContext(rctx, bin, sub...)
		hideWindow(cmd)
		if home, err := os.UserHomeDir(); err == nil {
			cmd.Dir = home
		}
		env := append(os.Environ(), "POWERSHELL_UPDATECHECK=Off")
		if opts.Session != "" {
			env = append(env, "HC_SESSION="+opts.Session)
		}
		cmd.Env = env
		return cmd.Output()
	}

	out, err := run(3*time.Second, "server", "status", "--json")
	if err != nil || len(out) == 0 {
		return
	}
	var st struct {
		PID    int `json:"pid"`
		Live   int `json:"live"`
		Holder struct {
			PID int `json:"pid"`
		} `json:"holder"`
		Holders []struct {
			PID int `json:"pid"`
		} `json:"holders"`
	}
	if json.Unmarshal(out, &st) != nil {
		return
	}
	poisoned := (st.PID > 0 && ProcessRedirectionTrustEnforced(st.PID)) ||
		(st.Holder.PID > 0 && ProcessRedirectionTrustEnforced(st.Holder.PID))
	if !poisoned {
		for _, h := range st.Holders {
			if h.PID > 0 && ProcessRedirectionTrustEnforced(h.PID) {
				poisoned = true
				break
			}
		}
	}
	if !poisoned {
		return
	}
	if st.Live > 0 {
		warnedPoisonedMu.Lock()
		seen := warnedPoisonedPID[st.PID]
		warnedPoisonedPID[st.PID] = true
		warnedPoisonedMu.Unlock()
		if !seen {
			log.Printf("hc: local server pid=%d has EnforceRedirectionTrust with %d live terminal(s); run 'hc server restart' from a clean shell to clear", st.PID, st.Live)
		}
		return
	}
	if _, err := run(8*time.Second, "server", "restart"); err == nil {
		log.Printf("hc: restarted idle local server pid=%d to clear EnforceRedirectionTrust", st.PID)
	}
}
