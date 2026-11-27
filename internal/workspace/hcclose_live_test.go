package workspace

import (
	"context"
	"fmt"
	"testing"
	"time"

	"gotta/internal/hc"
	"gotta/internal/settings"
)

// Closing a herdr pane takes the view away and leaves the program: the
// terminal is the core's, and the window is only watching it. The
// address is remembered as not-to-mount, or the sync that mirrors the
// core would put the pane straight back — it looked like the pane could
// not be closed at all.
func TestHCLiveClosePaneKeepsTheTerminal(t *testing.T) {
	bin := liveHCBin(t)
	s := testStore(t)
	s.Set(func(v *settings.Values) { v.ConfirmCloseSession = false })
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
	hu.home = c.Home()
	tb := w.Tabs[0]
	hu.on = tb
	w.hcSet(tb, hu)

	var addrs []string
	for i := 0; i < 2; i++ {
		res, err := c.Run(ctx, hc.RunParams{NoParent: true, Name: fmt.Sprintf("gotta-close-live-%d", i)})
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		addrs = append(addrs, res.Address)
	}
	t.Cleanup(func() {
		for _, a := range addrs {
			_ = c.Kill(context.Background(), a)
			_ = c.Rm(context.Background(), a)
		}
	})
	if err := w.hcMount(tb, hu, addrs[0], false, DirH); err != nil {
		t.Fatalf("mount: %v", err)
	}
	if err := w.hcMount(tb, hu, addrs[1], true, DirH); err != nil {
		t.Fatalf("mount: %v", err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && len(tb.Leaves()) < 2 {
		w.drainWork()
		time.Sleep(20 * time.Millisecond)
	}
	if len(tb.Leaves()) != 2 {
		t.Fatalf("%d panes, want 2", len(tb.Leaves()))
	}
	focused := hu.ids[tb.Focused.Leaf]

	w.hcClosePane(tb, hu)
	for i := 0; i < 200 && len(tb.Leaves()) > 1; i++ {
		w.drainWork()
		time.Sleep(20 * time.Millisecond)
	}
	if n := len(tb.Leaves()); n != 1 {
		t.Fatalf("%d panes after closing one (err=%q)", n, hu.err)
	}
	if hu.err != "" {
		t.Fatalf("the close reported %q", hu.err)
	}
	// The program is still on the core: closing the pane only stopped
	// looking at it, which is what a core is for.
	term := sub.Get(focused)
	if term == nil {
		t.Fatalf("terminal %s was ended by closing its pane", focused)
	}
	if term.State != "live" {
		t.Fatalf("terminal %s is %q, want live", focused, term.State)
	}
	if !hu.nomount[focused] {
		t.Fatalf("%s would be mounted again", focused)
	}
	if term := sub.Get(addrs[0]); term == nil {
		t.Fatalf("the other terminal %s went with it", addrs[0])
	}
}
