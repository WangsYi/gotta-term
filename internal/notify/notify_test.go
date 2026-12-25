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

func TestNotifyTerminalAndCLIAgentKindsWithUrgency(t *testing.T) {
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

	Send(Event{Kind: KindTerminal, Title: "Build", Body: "Done", Urgency: UrgencyNormal})
	Send(Event{Kind: KindCLIAgent, Title: "Codex", Body: "Needs approval", Urgency: UrgencyCritical, Sound: true})
	// Out-of-range urgency is clamped to [UrgencyLow, UrgencyCritical].
	Send(Event{Kind: KindError, Title: "Crash", Body: "OOM", Urgency: 99})
	Send(Event{Kind: KindTurnDone, Title: "Low", Body: "Quiet", Urgency: -5})

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 4 {
		t.Fatalf("got %d events, want 4: %+v", len(got), got)
	}
	if got[0].Kind != KindTerminal || got[0].Urgency != UrgencyNormal {
		t.Fatalf("event 0 = %+v", got[0])
	}
	if got[1].Kind != KindCLIAgent || got[1].Urgency != UrgencyCritical || !got[1].Sound {
		t.Fatalf("event 1 = %+v", got[1])
	}
	if got[2].Urgency != UrgencyCritical {
		t.Fatalf("high urgency not clamped: %+v", got[2])
	}
	if got[3].Urgency != UrgencyLow {
		t.Fatalf("negative urgency not clamped: %+v", got[3])
	}
}
