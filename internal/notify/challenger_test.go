package notify

import (
	"sync"
	"testing"
)

func TestChallenger_NotifyDisabledVsEnabledAndConcurrentSend(t *testing.T) {
	var mu sync.Mutex
	var got []Event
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

	// Disabled drops all events without touching rate limit timestamps.
	ResetRateLimitForTest()
	SetDisabledForTest(true)
	Send(Event{Kind: "approval", Title: "Need approval", Body: "Run rm"})
	mu.Lock()
	if len(got) != 0 {
		t.Fatalf("disabled notify delivered %+v", got)
	}
	mu.Unlock()

	// Re-enabling immediately delivers "approval" (was not rate-limited while disabled).
	SetDisabledForTest(false)
	Send(Event{Kind: "approval", Title: "Need approval", Body: "Run rm"})
	mu.Lock()
	if len(got) != 1 {
		t.Fatalf("re-enabled notify got %d events, want 1", len(got))
	}
	mu.Unlock()

	// Case-insensitive kind rate limiting: "APPROVAL" shares bucket with "approval".
	Send(Event{Kind: "APPROVAL", Title: "Dup", Body: "Dup"})
	mu.Lock()
	if len(got) != 1 {
		t.Fatalf("case-variant kind bypassed rate limit: %+v", got)
	}
	mu.Unlock()

	// Concurrent Send stress across mixed kinds.
	ResetRateLimitForTest()
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			Send(Event{Kind: "turn_done", Title: "T", Body: "B"})
			if i%2 == 0 {
				Send(Event{Kind: "error", Title: "E", Body: "B"})
			}
		}()
	}
	wg.Wait()
	mu.Lock()
	// 1 approval + 1 turn_done + 1 error = 3
	if len(got) != 3 {
		t.Errorf("concurrent Send delivered %d events, want 3: %+v", len(got), got)
	}
	mu.Unlock()
}
