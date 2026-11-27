package workspace

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
)

// Clicking a pane's terminal moves the keyboard to it. The terminal
// answers the pointer itself — a selection, a link, a program taking the
// mouse — so the box around it never sees the click; a herdr pane, which
// is one full-screen attach, had nothing else to click. Clicking the
// pane beside the focused one did nothing at all.
func TestHCLiveClickingAPaneMovesTheFocus(t *testing.T) {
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

	var addrs []string
	for i := 0; i < 2; i++ {
		res, err := c.Run(ctx, hc.RunParams{NoParent: true, Name: fmt.Sprintf("gotta-focus-e2e-%d", i)})
		if err != nil {
			t.Fatalf("run: %v", err)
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
		time.Sleep(50 * time.Millisecond)
	}
	if len(tb.Leaves()) != 2 {
		t.Fatalf("leaves = %d", len(tb.Leaves()))
	}
	left, right := tb.Leaves()[0], tb.Leaves()[1]
	t.Logf("left=%s right=%s focused=%s sel=%q", hu.ids[left.Leaf], hu.ids[right.Leaf], hu.ids[tb.Focused.Leaf], hu.sel)

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	time.Sleep(300 * time.Millisecond)
	tt.Frame()
	tt.ClickAt(300, 400)
	tt.Frame()
	t.Logf("after click: focused=%s sel=%q", hu.ids[tb.Focused.Leaf], hu.sel)
	if tb.Focused != left {
		t.Fatalf("click on the left pane focused %v", hu.ids[tb.Focused.Leaf])
	}
	if hu.sel != hu.ids[left.Leaf] {
		t.Fatalf("selection = %q, want the clicked terminal", hu.sel)
	}
}
