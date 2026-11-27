package session

import (
	"bytes"
	"testing"
)

// A scroll burst: ~64KB dense with CSI sequences, like a TUI redraw.
func BenchmarkFeedCSI(b *testing.B) {
	s := &Session{raw: true}
	chunk := bytes.Repeat([]byte("\x1b[1;35Hsome text"), 6500) // ~100KB, escape every 15 bytes
	b.ResetTimer()
	b.SetBytes(int64(len(chunk)))
	for i := 0; i < b.N; i++ {
		s.feed(chunk)
	}
}
