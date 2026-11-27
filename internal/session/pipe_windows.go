package session

import (
	"encoding/base64"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	procCreateNamedPipe        = kernel32.NewProc("CreateNamedPipeW")
	procConnectNamedPipe       = kernel32.NewProc("ConnectNamedPipe")
	procCreateEvent            = kernel32.NewProc("CreateEventW")
	procSetEvent               = kernel32.NewProc("SetEvent")
	procResetEvent             = kernel32.NewProc("ResetEvent")
	procWaitForMultipleObjects = kernel32.NewProc("WaitForMultipleObjects")
	procGetOverlappedResult    = kernel32.NewProc("GetOverlappedResult")
)

const (
	pipeAccessOutbound = 0x00000002
	errorPipeConnected = 0x00000217
)

// winPipe coordinates clean teardown of the overlapped named-pipe goroutine.
// Passing a synchronous named-pipe handle to os.NewFile causes Go's poll.FD.Close
// to call CancelIoEx while ConnectNamedPipe holds the NPFS synchronous lock,
// deadlocking teardown; an overlapped handle + stop event cancels cleanly.
type winPipe struct {
	mu     sync.Mutex
	stopEv syscall.Handle
	closed bool
	done   <-chan struct{}
}

func (p *winPipe) Close() error {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		if p.stopEv != 0 {
			procSetEvent.Call(uintptr(p.stopEv))
		}
	}
	p.mu.Unlock()
	if p.done != nil {
		select {
		case <-p.done:
		case <-time.After(2 * time.Second):
		}
	}
	return nil
}

func (p *winPipe) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func (p *winPipe) release() {
	p.mu.Lock()
	ev := p.stopEv
	p.stopEv = 0
	p.mu.Unlock()
	if ev != 0 {
		_ = syscall.CloseHandle(ev)
	}
}

func createManualEvent() (syscall.Handle, error) {
	h, _, err := procCreateEvent.Call(0, 1, 0, 0)
	if h == 0 {
		return 0, fmt.Errorf("CreateEvent: %w", err)
	}
	return syscall.Handle(h), nil
}

// startPipe serves the command channel at \\.\pipe\gotta-<nonce>: the
// shell integration's PSConsoleHostReadLine connects and reads one
// base64-encoded command per line. Typing nothing into the console keeps
// ConPTY's async line repaint out of block output.
func (s *Session) startPipe() {
	s.pipeReady = make(chan struct{})
	s.cmdCh = make(chan string, 64)
	name := `\\.\pipe\gotta-` + s.nonce

	name16, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		s.mu.Lock()
		s.pipeErr = err
		s.mu.Unlock()
		close(s.pipeReady)
		return
	}
	h, _, err := procCreateNamedPipe.Call(
		uintptr(unsafe.Pointer(name16)),
		pipeAccessOutbound|syscall.FILE_FLAG_OVERLAPPED,
		0, 1, 8192, 8192, 0, 0)
	if h == uintptr(syscall.InvalidHandle) {
		s.mu.Lock()
		s.pipeErr = fmt.Errorf("CreateNamedPipe: %w", err)
		s.mu.Unlock()
		close(s.pipeReady)
		return
	}
	pipeH := syscall.Handle(h)

	ioEv, err := createManualEvent()
	if err != nil {
		_ = syscall.CloseHandle(pipeH)
		s.mu.Lock()
		s.pipeErr = err
		s.mu.Unlock()
		close(s.pipeReady)
		return
	}
	stopEv, err := createManualEvent()
	if err != nil {
		_ = syscall.CloseHandle(ioEv)
		_ = syscall.CloseHandle(pipeH)
		s.mu.Lock()
		s.pipeErr = err
		s.mu.Unlock()
		close(s.pipeReady)
		return
	}

	wp := &winPipe{stopEv: stopEv, done: s.pipeReady}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = syscall.CloseHandle(pipeH)
		_ = syscall.CloseHandle(ioEv)
		wp.release()
		close(s.pipeReady)
		return
	}
	s.pipe = wp
	s.mu.Unlock()

	go func() {
		// LIFO defers: release handles and stopEv before signaling pipeReady.
		defer close(s.pipeReady)
		defer wp.release()
		defer syscall.CloseHandle(ioEv)
		defer syscall.CloseHandle(pipeH)

		if wp.isClosed() {
			return
		}

		procResetEvent.Call(uintptr(ioEv))
		ov := syscall.Overlapped{HEvent: ioEv}
		r, _, err := procConnectNamedPipe.Call(uintptr(pipeH), uintptr(unsafe.Pointer(&ov)))
		if r == 0 {
			errno, _ := err.(syscall.Errno)
			switch errno {
			case errorPipeConnected:
			case syscall.ERROR_IO_PENDING:
				_, stopped, werr := waitOverlapped(pipeH, &ov, ioEv, stopEv)
				if stopped {
					return
				}
				if werr != nil {
					s.mu.Lock()
					s.pipeErr = fmt.Errorf("ConnectNamedPipe: %w", werr)
					s.mu.Unlock()
					return
				}
			default:
				s.mu.Lock()
				s.pipeErr = fmt.Errorf("ConnectNamedPipe: %w", err)
				s.mu.Unlock()
				return
			}
		}

		// Queued commands go out in order. A dead pipe drops them, so a
		// Submit on the UI thread never stalls on a write.
		dead := false
		for {
			select {
			case <-s.done:
				return
			case cmd := <-s.cmdCh:
				if wp.isClosed() {
					return
				}
				if dead {
					continue
				}
				data := []byte(base64.StdEncoding.EncodeToString([]byte(cmd)) + "\n")
				for len(data) > 0 {
					n, stopped, werr := writePipeOverlapped(pipeH, data, ioEv, stopEv)
					if stopped {
						return
					}
					if werr != nil {
						s.mu.Lock()
						s.pipeErr = werr
						s.mu.Unlock()
						dead = true
						break
					}
					if n == 0 {
						dead = true
						break
					}
					data = data[n:]
				}
			}
		}
	}()
}

func writePipeOverlapped(h syscall.Handle, data []byte, ioEv, stopEv syscall.Handle) (int, bool, error) {
	procResetEvent.Call(uintptr(ioEv))
	ov := syscall.Overlapped{HEvent: ioEv}
	var written uint32
	err := syscall.WriteFile(h, data, &written, &ov)
	if err == nil {
		return int(written), false, nil
	}
	if err != syscall.ERROR_IO_PENDING {
		return 0, false, err
	}
	n, stopped, werr := waitOverlapped(h, &ov, ioEv, stopEv)
	runtime.KeepAlive(data)
	return int(n), stopped, werr
}

func waitOverlapped(h syscall.Handle, ov *syscall.Overlapped, ioEv, stopEv syscall.Handle) (uint32, bool, error) {
	handles := [2]syscall.Handle{ioEv, stopEv}
	w, _, err := procWaitForMultipleObjects.Call(2, uintptr(unsafe.Pointer(&handles[0])), 0, syscall.INFINITE)
	var n uint32
	switch w {
	case syscall.WAIT_OBJECT_0:
		r, _, gerr := procGetOverlappedResult.Call(uintptr(h), uintptr(unsafe.Pointer(ov)), uintptr(unsafe.Pointer(&n)), 1)
		if r == 0 {
			return 0, false, gerr
		}
		return n, false, nil
	case syscall.WAIT_OBJECT_0 + 1:
		_ = syscall.CancelIoEx(h, ov)
		procGetOverlappedResult.Call(uintptr(h), uintptr(unsafe.Pointer(ov)), uintptr(unsafe.Pointer(&n)), 1)
		return 0, true, nil
	default:
		_ = syscall.CancelIoEx(h, ov)
		procGetOverlappedResult.Call(uintptr(h), uintptr(unsafe.Pointer(ov)), uintptr(unsafe.Pointer(&n)), 1)
		return 0, false, err
	}
}

func (s *Session) writeCommand(cmd string) error {
	if s.cmdCh == nil {
		// Sessions on explicit commands (NewWith) have no channel.
		_, err := s.pty.Write([]byte(cmd + "\r"))
		return err
	}
	select {
	case s.cmdCh <- cmd:
		return nil
	case <-s.done:
		return fmt.Errorf("session: closed")
	}
}
