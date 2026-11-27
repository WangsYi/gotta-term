package workspace

import (
	"context"
	"testing"
	"time"

	"gotta/internal/hc"
)

// TestHCLiveNewTabSurvivesAnImmediateSync starts a terminal on a real
// core and syncs before the core has reported it — the exact window
// that used to close the window.
func TestHCLiveNewTabSurvivesAnImmediateSync(t *testing.T) {
	bin := liveHCBin(t)
	testStore(t)
	w := newWS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c, err := hc.Connect(ctx, hc.Options{Bin: bin})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	sub, err := c.Subscribe(ctx, hc.SubscribeParams{})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	hu := newHCUI()
	hu.c, hu.sub = c, sub
	hu.opts = hc.Options{Bin: bin}
	tb := w.Tabs[0]
	hu.on = tb
	w.hcSet(tb, hu)
	w.hcFillInitial(tb, hu)
	windows := len(w.Tabs)
	before := len(hu.tabs)

	res, err := c.Run(ctx, hc.RunParams{NoParent: true, Name: "gotta-sync-probe"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	addr := res.Address
	t.Cleanup(func() {
		_ = c.Kill(context.Background(), addr)
		_ = c.Rm(context.Background(), addr)
	})

	if err := w.hcMountInNewTabNamed(tb, hu, addr, true, "probe"); err != nil {
		t.Fatalf("mount: %v", err)
	}
	if got := len(hu.tabs); got != before+1 {
		t.Fatalf("tabs = %d, want %d", got, before+1)
	}
	// The worst moment: the core has not sent its change event yet.
	w.hcSync(hu, hc.Event{Type: "status"})

	if len(w.Tabs) != windows {
		t.Fatalf("window tabs = %d, want %d: the window tab was closed", len(w.Tabs), windows)
	}
	if got := len(hu.tabs); got != before+1 {
		t.Fatalf("herdr tabs = %d, want %d: the new tab was dropped", got, before+1)
	}
	if tb.Focused == nil || hu.ids[tb.Focused.Leaf] != addr {
		t.Fatalf("the new pane is not the one on screen: %v", hu.ids)
	}
}
