//go:build !windows

package session

// Command channel is a named pipe on Windows only; other platforms write
// the command line to the PTY, whose line echo is synchronous.
func (s *Session) startPipe() {}

func (s *Session) writeCommand(cmd string) error {
	_, err := s.pty.Write([]byte(cmd + "\r"))
	return err
}
