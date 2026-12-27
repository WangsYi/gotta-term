package sshconn

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestClientConnectingAndGetClientWaitsForInFlightDial(t *testing.T) {
	// 1. Fresh undialed client must NOT report Connecting() and must fail fast
	// without waiting 15s.
	undialed := NewClient("demo-host", "ssh", nil)
	if undialed.Connecting() {
		t.Fatalf("undialed client reported Connecting()=true, want false")
	}
	if undialed.DialStarted() {
		t.Fatalf("undialed client reported DialStarted()=true, want false")
	}
	start := time.Now()
	if _, err := undialed.getClient(); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("undialed getClient err = %v, want ssh: not connected", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("undialed getClient blocked %v, want immediate return", time.Since(start))
	}

	// 2. Client with in-flight Dial (dialStarted=true, ready open) must report
	// Connecting()=true and getClient() must wait until Dial finishes instead
	// of prematurely racing with "ssh: not connected".
	dialing := NewClient("demo-host", "ssh", nil)
	dialing.mu.Lock()
	dialing.dialStarted = true
	dialing.mu.Unlock()
	if !dialing.Connecting() {
		t.Fatalf("in-flight client reported Connecting()=false, want true")
	}

	wantErr := errors.New("dial handshake failed")
	go func() {
		time.Sleep(40 * time.Millisecond)
		dialing.finishReady(wantErr)
	}()

	_, err := dialing.getClient()
	if !errors.Is(err, wantErr) {
		t.Fatalf("in-flight getClient err = %v, want %v", err, wantErr)
	}
	if dialing.Connecting() {
		t.Fatalf("finished client still reported Connecting()=true")
	}
}
