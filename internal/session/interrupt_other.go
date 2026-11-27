//go:build !windows

package session

import "time"

// Interrupt sends SIGINT as a  byte: real PTYs turn it into the
// foreground process group's interrupt, unlike ConPTY.
func (s *Session) Interrupt() error {
	s.mu.Lock()
	s.lastInterrupt = time.Now()
	s.mu.Unlock()
	_, err := s.pty.Write([]byte{3})
	return err
}
