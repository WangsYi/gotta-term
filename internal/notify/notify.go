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

// Notification kind constants for structured agents, CLI agents, and terminal OSC notifications.
const (
	KindApproval = "approval"
	KindTurnDone = "turn_done"
	KindError    = "error"
	KindTerminal = "terminal"
	KindCLIAgent = "cli_agent"
)

// Notification urgency levels (aligned with Kitty OSC 99 urgency: 0=low, 1=normal, 2=critical).
const (
	UrgencyLow      = 0
	UrgencyNormal   = 1
	UrgencyCritical = 2
)

// Event describes one desktop notification request.
type Event struct {
	Kind    string // "approval", "turn_done", "error", "terminal", "cli_agent", ...
	Title   string
	Body    string
	Urgency int // 0=low/default, 1=normal, 2=critical
	Sound   bool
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
	if ev.Urgency < UrgencyLow {
		ev.Urgency = UrgencyLow
	} else if ev.Urgency > UrgencyCritical {
		ev.Urgency = UrgencyCritical
	}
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
