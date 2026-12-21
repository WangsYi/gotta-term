// Package notify delivers rate-limited, non-blocking OS desktop notifications
// for agent events (approval prompts, completed turns, and errors).
package notify

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Event describes one desktop notification request.
type Event struct {
	Kind  string // "approval", "turn_done", "error", ...
	Title string
	Body  string
	Sound bool
}

const minIntervalPerKind = 1500 * time.Millisecond

var (
	disabled atomic.Bool

	mu       sync.Mutex
	handler  func(Event)
	lastSent = map[string]time.Time{}
	minGap   = minIntervalPerKind
)

// SetDisabledForTest toggles notification suppression. When disabled, Send is
// a no-op and never invokes handlers or OS notification backends.
func SetDisabledForTest(v bool) {
	disabled.Store(v)
}

// SetHandler installs a custom notification handler (replacing the default OS
// backend when non-nil). Passing nil restores the OS backend.
func SetHandler(fn func(Event)) {
	mu.Lock()
	handler = fn
	mu.Unlock()
}

// ResetRateLimitForTest clears per-kind rate-limit timestamps (for unit tests).
func ResetRateLimitForTest() {
	mu.Lock()
	lastSent = map[string]time.Time{}
	mu.Unlock()
}

// Send dispatches ev without blocking the caller. Duplicate kinds sent within
// the rate-limit window are dropped. Under `go test`, the default OS backend
// is always a safe no-op.
func Send(ev Event) {
	if disabled.Load() {
		return
	}
	ev.Kind = strings.TrimSpace(ev.Kind)
	ev.Title = strings.TrimSpace(ev.Title)
	ev.Body = strings.TrimSpace(ev.Body)
	if ev.Title == "" && ev.Body == "" {
		return
	}

	now := time.Now()
	key := strings.ToLower(ev.Kind)
	mu.Lock()
	if last, ok := lastSent[key]; ok && now.Sub(last) < minGap {
		mu.Unlock()
		return
	}
	lastSent[key] = now
	fn := handler
	mu.Unlock()

	if fn != nil {
		fn(ev)
		return
	}
	if testing.Testing() {
		return
	}
	sendPlatform(ev)
}
