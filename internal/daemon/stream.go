package daemon

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"sync"
)

// AttachStream bridges a daemon pane over an attach socket and implements
// session.Stream. Close() detaches ONLY the client stream — the daemon PTY
// continues running uninterrupted in the background.
type AttachStream struct {
	conn net.Conn
	pid  int

	pr *io.PipeReader
	pw *io.PipeWriter

	writeMu   sync.Mutex
	closeOnce sync.Once
	exitOnce  sync.Once
	exited    chan struct{}
}

func newAttachStream(conn net.Conn, br *bufio.Reader, pid int) *AttachStream {
	pr, pw := io.Pipe()
	st := &AttachStream{
		conn:   conn,
		pid:    pid,
		pr:     pr,
		pw:     pw,
		exited: make(chan struct{}),
	}
	go st.readLoop(br)
	return st
}

func (s *AttachStream) readLoop(br *bufio.Reader) {
	defer s.pw.Close()
	for {
		typ, payload, err := readFrame(br)
		if err != nil {
			// Ensure session.watchExit never leaks goroutines after a local Close().
			s.markExited()
			return
		}
		switch typ {
		case frameOutput:
			if len(payload) > 0 {
				if _, werr := s.pw.Write(payload); werr != nil {
					return
				}
			}
		case frameExited:
			s.markExited()
			return
		}
	}
}

func (s *AttachStream) markExited() {
	s.exitOnce.Do(func() { close(s.exited) })
}

// Read reads terminal output bytes replayed or streamed from the daemon PTY.
func (s *AttachStream) Read(b []byte) (int, error) {
	return s.pr.Read(b)
}

// Write forwards user keystrokes to the daemon PTY.
func (s *AttachStream) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	s.writeMu.Lock()
	err := writeFrame(s.conn, frameInput, b)
	s.writeMu.Unlock()
	if err != nil {
		return 0, err
	}
	return len(b), nil
}

// Resize sends new cell/pixel dimensions to the daemon PTY.
func (s *AttachStream) Resize(cols, rows, width, height int) error {
	var payload [8]byte
	binary.BigEndian.PutUint16(payload[0:2], uint16(max(0, min(cols, 0xFFFF))))
	binary.BigEndian.PutUint16(payload[2:4], uint16(max(0, min(rows, 0xFFFF))))
	binary.BigEndian.PutUint16(payload[4:6], uint16(max(0, min(width, 0xFFFF))))
	binary.BigEndian.PutUint16(payload[6:8], uint16(max(0, min(height, 0xFFFF))))
	s.writeMu.Lock()
	err := writeFrame(s.conn, frameResize, payload[:])
	s.writeMu.Unlock()
	return err
}

// Close detaches this stream from the daemon without terminating the PTY.
func (s *AttachStream) Close() error {
	s.closeOnce.Do(func() {
		_ = s.pr.Close()
		_ = s.pw.Close()
		_ = s.conn.Close()
		s.markExited()
	})
	return nil
}

// Exited closes when the remote daemon pane exits or the stream closes.
func (s *AttachStream) Exited() <-chan struct{} {
	return s.exited
}

// Pid returns the daemon child process ID reported at attach time.
func (s *AttachStream) Pid() int {
	return s.pid
}
