package session

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32               = syscall.NewLazyDLL("kernel32.dll") // a KnownDLL
	procToolhelp32Snapshot = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32First     = kernel32.NewProc("Process32FirstW")
	procProcess32Next      = kernel32.NewProc("Process32NextW")
	procOpenProcess        = kernel32.NewProc("OpenProcess")
	procTerminateProcess   = kernel32.NewProc("TerminateProcess")
	procCloseHandle        = kernel32.NewProc("CloseHandle")
)

const (
	th32csSnapProcess = 0x00000002
	processTerminate  = 0x0001
)

type processEntry32 struct {
	size        uint32
	usage       uint32
	pid         uint32
	defaultHeap uintptr
	moduleID    uint32
	threads     uint32
	ppid        uint32
	priClass    int32
	flags       uint32
	exeFile     [260]uint16
}

// win32CtrlC is Ctrl+C as win32-input-mode key events: ConPTY sets
// ESC[?9001h at startup, which makes its input pipe take keys as
// ESC[Vk;Sc;Uc;Kd;Cs;Rc_, the format Windows Terminal uses.
var win32CtrlC = []byte{
	0x1b, '[', '1', '7', ';', '2', '9', ';', '0', ';', '1', ';', '8', ';', '1', '_',
	0x1b, '[', '6', '7', ';', '4', '6', ';', '3', ';', '1', ';', '8', ';', '1', '_',
	0x1b, '[', '6', '7', ';', '4', '6', ';', '3', ';', '0', ';', '8', ';', '1', '_',
	0x1b, '[', '1', '7', ';', '2', '9', ';', '0', ';', '0', ';', '0', ';', '1', '_',
}

// Interrupt sends Ctrl+C as win32-input-mode key events. Shells that
// leave the console in processed-input mode off (pwsh does) swallow the
// control event: a second Interrupt within 2s while a block still runs
// escalates to killing the shell's process tree, which the shell
// survives and re-prompts from.
func (s *Session) Interrupt() error {
	s.mu.Lock()
	last := s.lastInterrupt
	s.lastInterrupt = time.Now()
	escalate := time.Since(last) < 2*time.Second && s.running != nil
	s.mu.Unlock()
	if escalate {
		return s.killTree()
	}
	if s.pty == nil {
		return nil
	}
	if s.pty.Pid() == 0 {
		// Remote/stream sessions (e.g. native SSH) expect plain ETX, not
		// ConPTY's win32-input-mode escape sequence.
		_, err := s.pty.Write([]byte{3})
		return err
	}
	_, err := s.pty.Write(win32CtrlC)
	return err
}

// killTree terminates every descendant of the shell process.
func (s *Session) killTree() error {
	root := uint32(s.pty.Pid())
	if root == 0 {
		return nil
	}
	snap, _, err := procToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snap == ^uintptr(0) {
		return err
	}
	defer procCloseHandle.Call(snap)
	// pid -> ppid
	parents := map[uint32]uint32{}
	var e processEntry32
	e.size = uint32(unsafe.Sizeof(e))
	r, _, _ := procProcess32First.Call(snap, uintptr(unsafe.Pointer(&e)))
	for r != 0 {
		parents[e.pid] = e.ppid
		r, _, _ = procProcess32Next.Call(snap, uintptr(unsafe.Pointer(&e)))
	}
	// Descendants of the shell pid: walk up from each pid to the root.
	// The hop bound keeps a ppid cycle (a reused parent pid linking a
	// chain back into itself) from hanging Interrupt forever.
	isChild := func(pid uint32) bool {
		for p, hops := pid, 0; p != 0 && hops < 32; hops++ {
			pp, ok := parents[p]
			if !ok {
				return false
			}
			if pp == root {
				return true
			}
			p = pp
		}
		return false
	}
	for pid := range parents {
		if pid == root || !isChild(pid) {
			continue
		}
		h, _, _ := procOpenProcess.Call(processTerminate, 0, uintptr(pid))
		if h == 0 {
			continue
		}
		procTerminateProcess.Call(h, 1)
		procCloseHandle.Call(h)
	}
	return nil
}
