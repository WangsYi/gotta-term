package notify

import (
	"sync"
	"testing"
)

func TestNotifyHandlerRateLimitAndDisable(t *testing.T) {
	var mu sync.Mutex
	var got []Event
	SetDisabledForTest(false)
	ResetRateLimitForTest()
	SetHandler(func(ev Event) {
		mu.Lock()
		got = append(got, ev)
		mu.Unlock()
	})
	defer func() {
		SetHandler(nil)
		SetDisabledForTest(false)
		ResetRateLimitForTest()
	}()

	// First send delivers.
	Send(Event{Kind: "approval", Title: "Approval needed", Body: "Run go test", Sound: true})
	// Immediate duplicate of same kind is rate-limited.
	Send(Event{Kind: "approval", Title: "Approval needed 2", Body: "Run ls"})
	// Different kind delivers immediately.
	Send(Event{Kind: "turn_done", Title: "Done", Body: "Finished"})

	mu.Lock()
	if len(got) != 2 {
		t.Fatalf("got %d events, want 2: %+v", len(got), got)
	}
	if got[0].Kind != "approval" || !got[0].Sound || got[1].Kind != "turn_done" {
		t.Fatalf("unexpected events: %+v", got)
	}
	mu.Unlock()

	// Empty title & body is ignored.
	Send(Event{Kind: "error"})
	mu.Lock()
	if len(got) != 2 {
		t.Fatalf("empty event should be ignored: %+v", got)
	}
	mu.Unlock()

	// Disabled suppresses even with handler installed.
	ResetRateLimitForTest()
	SetDisabledForTest(true)
	Send(Event{Kind: "error", Title: "Err", Body: "Boom"})
	mu.Lock()
	if len(got) != 2 {
		t.Fatalf("disabled notify should drop events: %+v", got)
	}
	mu.Unlock()

	// Default OS backend under go test is a safe no-op.
	SetDisabledForTest(false)
	SetHandler(nil)
	Send(Event{Kind: "error", Title: "Safe", Body: "No toast in tests"})
}
