// Copyright (c) 2026 MyGo contributors
// SPDX-License-Identifier: MIT
// Vendored from github.com/egoist/mygo/plugins/terminal/internal/pty (see LICENSE in
// github.com/egoist/mygo): an internal package cannot be imported across modules.

package pty

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	kernel32                              = syscall.NewLazyDLL("kernel32.dll") // a KnownDLL
	procInitializeProcThreadAttributeList = kernel32.NewProc("InitializeProcThreadAttributeList")
	procUpdateProcThreadAttribute         = kernel32.NewProc("UpdateProcThreadAttribute")
	procDeleteProcThreadAttributeList     = kernel32.NewProc("DeleteProcThreadAttributeList")
	procRtlGetVersion                     = syscall.NewLazyDLL("ntdll.dll").NewProc("RtlGetVersion") // a KnownDLL
	procCreateJobObject                   = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject           = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject          = kernel32.NewProc("AssignProcessToJobObject")
	procIsProcessInJob                    = kernel32.NewProc("IsProcessInJob")
	procSetConsoleCtrlHandler             = kernel32.NewProc("SetConsoleCtrlHandler")
)

const (
	procThreadAttributePseudoConsole = 0x00020016
	extendedStartupInfoPresent       = 0x00080000
	createUnicodeEnvironment         = 0x00000400
	createNewProcessGroup            = 0x00000200

	jobObjectExtendedLimitInformation = 9
	jobObjectLimitKillOnJobClose      = 0x00002000
)

// jobExtendedLimit is JOBOBJECT_EXTENDED_LIMIT_INFORMATION (x64
// layout), with only LimitFlags set.
type jobExtendedLimit struct {
	perProcess, perJob uint64
	limitFlags         uint32
	_                  uint32 // pad for SIZE_T
	minWS, maxWS       uintptr
	active             uint32
	_                  uint32 // pad
	affinity           uintptr
	priority, sched    uint32
	io                 [6]uint64 // IO_COUNTERS
	procMem, jobMem    uintptr
	peakProc, peakJob  uintptr
}

// job holds every shell/console process we spawn; Windows kills them
// all when the last handle to it closes — a crashed or force-killed app
// takes its pwsh, wsl, ssh and conhost children with it instead of
// leaking them (the way Windows Terminal reaps its tree).
var job = sync.OnceValue(func() syscall.Handle {
	h, _, _ := procCreateJobObject.Call(0, 0)
	if h == 0 {
		return 0
	}
	var inf jobExtendedLimit
	inf.limitFlags = jobObjectLimitKillOnJobClose
	procSetInformationJobObject.Call(h, jobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&inf)), unsafe.Sizeof(inf))
	return syscall.Handle(h)
})

// assignJob puts the process in the app's job; a failure is silent —
// the child still works, it just may outlive us.
func assignJob(hProcess syscall.Handle) {
	if h := job(); h != 0 {
		procAssignProcessToJobObject.Call(uintptr(h), uintptr(hProcess))
	}
}

type startupInfoEx struct {
	syscall.StartupInfo
	attributes uintptr
}

type sys struct {
	mu      sync.Mutex
	console uintptr // the HPCON, 0 once closed
	in      *os.File
	out     *os.File
	process syscall.Handle
	pid     int
}

func (p *PTY) start(o Options) error {
	conptyOnce.Do(loadConpty)
	if procCreatePseudoConsole == nil {
		return fmt.Errorf("pty: CreatePseudoConsole unavailable: %w", conptyLoadErr)
	}
	// The console reads what is typed from inR and writes the output to
	// outW; this side writes to inW and reads outR.
	var inR, inW, outR, outW syscall.Handle
	if err := syscall.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return fmt.Errorf("pty: %w", err)
	}
	if err := syscall.CreatePipe(&outR, &outW, nil, 0); err != nil {
		syscall.CloseHandle(inR)
		syscall.CloseHandle(inW)
		return fmt.Errorf("pty: %w", err)
	}
	var console uintptr
	r, _, _ := procCreatePseudoConsole.Call(coord(o.Cols, o.Rows), uintptr(inR), uintptr(outW), 0, uintptr(unsafe.Pointer(&console)))
	// The console has its own copies of its ends.
	syscall.CloseHandle(inR)
	syscall.CloseHandle(outW)
	if r != 0 {
		syscall.CloseHandle(inW)
		syscall.CloseHandle(outR)
		return fmt.Errorf("pty: CreatePseudoConsole: %w", syscall.Errno(r&0xFFFF))
	}
	p.console = console
	// No visibility signal to the patched host. ConptyShowHidePseudoConsole
	// writes a show/hide code down the console's signal pipe, and sending
	// it on either side of the flag correlated with console hosts that
	// answered in error dialogs; the host keeps whatever state it starts
	// with. SetHostVisible exists for a deliberate show when debugging.
	p.in, p.out = os.NewFile(uintptr(inW), "conpty-in"), os.NewFile(uintptr(outR), "conpty-out")
	if err := p.spawn(o); err != nil {
		p.Close()
		p.out.Close()
		return err
	}
	return nil
}

func (p *PTY) spawn(o Options) error {
	var size uintptr
	procInitializeProcThreadAttributeList.Call(0, 1, 0, uintptr(unsafe.Pointer(&size)))
	list := make([]byte, size)
	if r, _, err := procInitializeProcThreadAttributeList.Call(uintptr(unsafe.Pointer(&list[0])), 1, 0, uintptr(unsafe.Pointer(&size))); r == 0 {
		return fmt.Errorf("pty: InitializeProcThreadAttributeList: %w", err)
	}
	defer procDeleteProcThreadAttributeList.Call(uintptr(unsafe.Pointer(&list[0])))
	if r, _, err := procUpdateProcThreadAttribute.Call(uintptr(unsafe.Pointer(&list[0])), 0, procThreadAttributePseudoConsole, p.console, unsafe.Sizeof(p.console), 0, 0); r == 0 {
		return fmt.Errorf("pty: UpdateProcThreadAttribute: %w", err)
	}
	si := startupInfoEx{attributes: uintptr(unsafe.Pointer(&list[0]))}
	si.Cb = uint32(unsafe.Sizeof(si))
	// The console's own standard handles: without invalid ones, a child of
	// a process whose output is redirected would write there instead.
	si.Flags = syscall.STARTF_USESTDHANDLES | syscall.STARTF_USESHOWWINDOW
	si.ShowWindow = syscall.SW_HIDE
	si.StdInput, si.StdOutput, si.StdErr = syscall.InvalidHandle, syscall.InvalidHandle, syscall.InvalidHandle

	// Ensure IGNORE_CTRL_C is cleared before spawning so the child shell
	// receives CTRL_C_EVENT even if this process was started with
	// CREATE_NEW_PROCESS_GROUP by an outer launcher.
	_, _, _ = procSetConsoleCtrlHandler.Call(0, 0)

	cmdline, err := syscall.UTF16PtrFromString(commandLine(o.Path, o.Args))
	if err != nil {
		return err
	}
	var dir *uint16
	if o.Dir != "" {
		if dir, err = syscall.UTF16PtrFromString(o.Dir); err != nil {
			return err
		}
	}
	var env *uint16
	if o.Env != nil {
		block := environmentBlock(o.Env)
		env = &block[0]
	}
	var pi syscall.ProcessInformation
	err = syscall.CreateProcess(nil, cmdline, nil, nil, false, extendedStartupInfoPresent|createUnicodeEnvironment, env, dir, &si.StartupInfo, &pi)
	if err != nil {
		return fmt.Errorf("pty: starting %s: %w", o.Path, err)
	}
	syscall.CloseHandle(pi.Thread)
	p.process, p.pid = pi.Process, int(pi.ProcessId)
	assignJob(pi.Process)
	return nil
}

func (p *PTY) wait() (int, error) {
	if _, err := syscall.WaitForSingleObject(p.process, syscall.INFINITE); err != nil {
		return 0, err
	}
	var code uint32
	err := syscall.GetExitCodeProcess(p.process, &code)
	syscall.CloseHandle(p.process)
	return int(code), err
}

// Read reads the output of the process; it returns io.EOF after Close, once
// the console wrote what it had.
func (p *PTY) Read(b []byte) (int, error) { return p.out.Read(b) }

// Write types b into the terminal.
func (p *PTY) Write(b []byte) (int, error) {
	n, err := p.in.Write(b)
	if errors.Is(err, os.ErrClosed) {
		err = ErrClosed
	}
	return n, err
}

// Resize sets the size of the terminal.
func (p *PTY) Resize(cols, rows, width, height int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.console == 0 {
		return ErrClosed
	}
	if r, _, _ := procResizePseudoConsole.Call(p.console, coord(cols, rows)); r != 0 {
		return fmt.Errorf("pty: ResizePseudoConsole: %w", syscall.Errno(r&0xFFFF))
	}
	return nil
}

// ClearScreen tells the console that the terminal cleared its screen, as
// Windows Terminal's ClearPseudoConsole does: the console clears its
// buffer and repaints with the cursor's line at the top. Without it, the
// console keeps the prompt on its old row and, as it redraws with
// absolute cursor moves (PSReadLine's predictions), takes the cursor back
// down there. It does nothing before Windows 11 24H2, whose console may
// shut down on a signal it doesn't know, or once the console is closed.
func (p *PTY) ClearScreen() error {
	if windowsBuild() < 26100 {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.console == 0 {
		return nil
	}
	// kernel32 doesn't export ClearPseudoConsole. The HPCON points at the
	// console's handles, first the pipe of its signals, which take a
	// 16-bit code: PTY_SIGNAL_CLEAR_WINDOW is 2.
	signals := **(**syscall.Handle)(unsafe.Pointer(&p.console))
	var n uint32
	if err := syscall.WriteFile(signals, []byte{2, 0}, &n, nil); err != nil {
		return fmt.Errorf("pty: clearing the console: %w", err)
	}
	return nil
}

// windowsBuild returns the build of Windows 10 or 11, the maximum on a
// later major version. RtlGetVersion tells the version whatever the
// executable's manifest declares.
var windowsBuild = sync.OnceValue(func() uint32 {
	var v struct {
		size, major, minor, build, platform uint32
		servicePack                         [128]uint16
	}
	v.size = uint32(unsafe.Sizeof(v))
	procRtlGetVersion.Call(uintptr(unsafe.Pointer(&v)))
	switch {
	case v.major > 10:
		return ^uint32(0)
	case v.major < 10:
		return 0
	}
	return v.build
})

// Pid returns the process's ID.
func (p *PTY) Pid() int { return p.pid }

// Close closes the console, which ends the processes attached to it. Read
// returns io.EOF once it wrote what it had. On 24H2 and later closing the
// console no longer ends the client, so it is terminated too.
func (p *PTY) Close() error {
	p.mu.Lock()
	console := p.console
	process := p.process
	p.console = 0
	p.mu.Unlock()
	if console == 0 {
		return nil
	}
	p.in.Close()
	// ClosePseudoConsole waits for the output to be read on Windows
	// before 11 24H2: Read keeps reading meanwhile, until the end of the
	// output, then the pipe goes.
	go func() {
		procClosePseudoConsole.Call(console)
		// Terminate the client before closing p.out so no live child keeps
		// the ConPTY output pipe open while p.out.Close cancels reads.
		// The wait goroutine owns the process handle: closing the handle
		// itself here would leave WaitForSingleObject on an invalid handle,
		// which corrupts the Go scheduler's events (semawakeup crashes).
		if process != 0 {
			syscall.TerminateProcess(process, 0)
		}
		p.out.Close()
	}()
	return nil
}

// SetHostVisible tells the patched console host to show or hide its
// window: a signal of its own (code 1, flag 1/0) over the console's
// signal pipe. The host's window is hidden by default; showing it is
// for debugging a pane that draws nothing.
func (p *PTY) SetHostVisible(show bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.console == 0 || procShowHidePseudoConsole == nil {
		return ErrClosed
	}
	var v uintptr
	if show {
		v = 1
	}
	if r, _, _ := procShowHidePseudoConsole.Call(p.console, v); r != 0 {
		return fmt.Errorf("pty: ConptyShowHidePseudoConsole: %w", syscall.Errno(r&0xFFFF))
	}
	return nil
}

// Kill kills the process.
func (p *PTY) Kill() error { return syscall.TerminateProcess(p.process, 1) }

// coord packs a COORD, which ConPTY takes by value.
func coord(cols, rows int) uintptr {
	return uintptr(uint16(max(1, min(cols, 0x7FFF)))) | uintptr(uint16(max(1, min(rows, 0x7FFF))))<<16
}

// commandLine joins a program and its arguments as the C runtime splits
// them; args[0] is the program's name.
func commandLine(path string, args []string) string {
	parts := []string{syscall.EscapeArg(path)}
	if len(args) > 1 {
		for _, a := range args[1:] {
			parts = append(parts, syscall.EscapeArg(a))
		}
	}
	return strings.Join(parts, " ")
}

// environmentBlock encodes env as CreateProcess takes it: NUL-terminated
// UTF-16 strings, then another NUL.
func environmentBlock(env []string) []uint16 {
	var b []uint16
	for _, kv := range env {
		b = append(b, utf16.Encode([]rune(kv))...)
		b = append(b, 0)
	}
	if len(b) == 0 {
		b = append(b, 0)
	}
	return append(b, 0)
}
