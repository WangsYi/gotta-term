package daemon

import "sync"

const defaultRingSize = 256 << 10 // 256 KiB ANSI replay buffer per pane

// RingBuffer stores the most recent bytes written by a PTY so clients attaching
// or reattaching to a running pane can replay its recent terminal output.
type RingBuffer struct {
	mu   sync.Mutex
	buf  []byte
	pos  int
	full bool
}

// NewRingBuffer creates a RingBuffer with capacity size (defaulting to 256 KiB).
func NewRingBuffer(size int) *RingBuffer {
	if size <= 0 {
		size = defaultRingSize
	}
	return &RingBuffer{buf: make([]byte, size)}
}

// Write appends p to the ring buffer, overwriting the oldest bytes when full.
func (r *RingBuffer) Write(p []byte) {
	if len(p) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	capN := len(r.buf)
	if len(p) >= capN {
		copy(r.buf, p[len(p)-capN:])
		r.pos = 0
		r.full = true
		return
	}
	first := min(len(p), capN-r.pos)
	copy(r.buf[r.pos:], p[:first])
	rem := len(p) - first
	if rem > 0 {
		copy(r.buf[0:], p[first:])
	}
	next := r.pos + len(p)
	if next >= capN {
		r.full = true
		next %= capN
	}
	r.pos = next
}

// Snapshot returns a linear copy of the buffered bytes from oldest to newest.
func (r *RingBuffer) Snapshot() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.full {
		out := make([]byte, r.pos)
		copy(out, r.buf[:r.pos])
		return out
	}
	out := make([]byte, len(r.buf))
	n := copy(out, r.buf[r.pos:])
	copy(out[n:], r.buf[:r.pos])
	return out
}
