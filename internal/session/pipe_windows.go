package session

import (
	"encoding/base64"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var (
	procCreateNamedPipe  = kernel32.NewProc("CreateNamedPipeW")
	procConnectNamedPipe = kernel32.NewProc("ConnectNamedPipe")
)

const pipeAccessOutbound = 0x00000002

// startPipe serves the command channel at \\.\pipe\gotta-<nonce>: the
// shell integration's PSConsoleHostReadLine connects and reads one
// base64-encoded command per line. Typing nothing into the console keeps
// ConPTY's async line repaint out of block output.
func (s *Session) startPipe() {
	s.pipeReady = make(chan struct{})
	s.cmdCh = make(chan string, 64)
	name := `\\.\pipe\gotta-` + s.nonce
	go func() {
		defer close(s.pipeReady)
		name16, err := syscall.UTF16PtrFromString(name)
		if err != nil {
			s.pipeErr = err
			return
		}
		h, _, err := procCreateNamedPipe.Call(
			uintptr(unsafe.Pointer(name16)),
			pipeAccessOutbound, 0, 1, 8192, 8192, 0, 0)
		if h == uintptr(^uintptr(0)) {
			s.pipeErr = fmt.Errorf("CreateNamedPipe: %w", err)
			return
		}
		f := os.NewFile(h, name)
		s.mu.Lock()
		s.pipe = f
		s.mu.Unlock()
		// ConnectNamedPipe blocks until the shell connects; ERROR_PIPE_CONNECTED
		// means it beat us to it.
		if r, _, err := procConnectNamedPipe.Call(h, 0); r == 0 && err.(syscall.Errno) != 0x217 {
			s.pipeErr = fmt.Errorf("ConnectNamedPipe: %w", err)
			return
		}
		// Queued commands go out in order. A dead pipe drops them, so a
		// Submit on the UI thread never stalls on a write.
		for {
			select {
			case <-s.done:
				return
			case cmd := <-s.cmdCh:
				data := []byte(base64.StdEncoding.EncodeToString([]byte(cmd)) + "\n")
				for len(data) > 0 {
					n, err := f.Write(data)
					if err != nil {
						s.pipeErr = err
						break
					}
					data = data[n:]
				}
			}
		}
	}()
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
