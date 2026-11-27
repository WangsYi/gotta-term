package workspace

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
	"gotta/internal/i18n"
	"gotta/internal/termview"
)

// The end-to-end path behind a client pane has one job: run the core's
// own attach inside a real pty and keep it alive. Every other test
// stubs the pane out; this one does not, because the bug it catches —
// an attach that exits the moment it starts — is invisible to stubs.

// waitAlive reports whether the pane's process is still running after d.
func waitAlive(p *termview.Pane, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if p.Sess.Exited() {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	return !p.Sess.Exited()
}

// A real pane on a real core: run a terminal the way "split" does, put
// the core's attach under it, and the pane must still be there when the
// dust settles — this is the "new terminal exits at once" complaint,
// reproduced or cleared against the machine's own core.
func TestHCLiveRealPaneAttaches(t *testing.T) {
	bin := liveHCBin(t)
	testStore(t)
	w := newWS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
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

	// A new terminal, the way split asks for one.
	res, err := c.Run(ctx, hc.RunParams{NoParent: true, Name: "gotta-e2e"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	addr := res.Address
	if addr == "" {
		t.Fatal("run returned no address")
	}
	t.Cleanup(func() {
		_ = c.Kill(context.Background(), addr)
		_ = c.Rm(context.Background(), addr)
	})

	// Mount it with the real pane builder: a real process in a real
	// ConPTY. No stubs stand between the two.
	if err := w.hcMount(tb, hu, addr, false, DirH); err != nil {
		t.Fatalf("mount: %v", err)
	}
	if len(tb.Leaves()) != 1 {
		t.Fatalf("leaves = %d, want the pane mounted", len(tb.Leaves()))
	}
	p, ok := tb.Leaves()[0].Leaf.(*termview.Pane)
	if !ok {
		t.Fatalf("pane is %T, want a real terminal pane", tb.Leaves()[0].Leaf)
	}
	if p.HCTerminal != addr {
		t.Fatalf("pane streams %q, want %q", p.HCTerminal, addr)
	}

	// THE check no unit test made before: the attach lives.
	if !waitAlive(p, 3*time.Second) {
		t.Fatalf("the attach exited at once: %s", p.Sess.LastError())
	}

	// Typing reaches the terminal through the stream.
	p.Sess.SendInput([]byte("echo E2E_OK\r"))
	deadline := time.Now().Add(10 * time.Second)
	saw := ""
	for time.Now().Before(deadline) {
		rr, err := c.Read(ctx, addr, 20)
		if err == nil && strings.Contains(rr.Text, "E2E_OK") {
			saw = rr.Text
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !strings.Contains(saw, "E2E_OK") {
		t.Fatalf("typing never arrived, screen:\n%s", saw)
	}

	// Closing the pane ends the stream but not the terminal: the
	// program keeps running on the core, the way a client expects.
	node := tb.Leaves()[0]
	hu.expectLost(node.Leaf)
	hu.unbind(node.Leaf)
	node.Leaf.Close()
	got := sub.Get(addr)
	if got == nil {
		t.Fatal("the terminal vanished with its pane")
	}
	if got.State != "live" {
		t.Fatalf("terminal state = %q, want live after the pane closed", got.State)
	}
}

// An attach to a terminal that is not there exits at once — the pane
// closes itself before anyone sees why. This is what a hop's pane does
// when the address is not on the far core, so the shape of the failure
// is pinned here: the process ends, quickly, with a reason.
func TestHCLiveAttachToMissingTerminalExits(t *testing.T) {
	bin := liveHCBin(t)
	testStore(t)
	w := newWS(t)

	p, err := w.newHCPane(hc.Options{}, bin, []string{bin, "attach", "t-no-such-terminal", "--history", "200"})
	if err != nil {
		t.Fatalf("spawn attach: %v", err)
	}
	tp := p.(*termview.Pane)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if tp.Sess.Exited() {
			return // the documented failure: gone at once
		}
		time.Sleep(50 * time.Millisecond)
	}
	tp.Close()
	t.Fatal("attach to a missing terminal stayed alive")
}

// The hop's pane runs "sh -c <FarHCLine attach>" on the far side. Run
// that exact line under a real POSIX sh in a real pty — the same spawn
// path a WSL pane takes, minus wsl.exe itself — and the attach must
// live. This is the quoting and the PATH prefix under a real shell.
func TestHCLiveFarAttachLineRuns(t *testing.T) {
	bin := liveHCBin(t)
	sh := `C:/Program Files\Git\bin\sh.exe`
	if _, err := os.Stat(sh); err != nil {
		t.Skip("no POSIX sh to run the far line under")
	}
	testStore(t)
	w := newWS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	c, err := hc.Connect(ctx, hc.Options{Bin: bin})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	res, err := c.Run(ctx, hc.RunParams{NoParent: true, Name: "gotta-e2e-far"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	addr := res.Address
	t.Cleanup(func() {
		_ = c.Kill(context.Background(), addr)
		_ = c.Rm(context.Background(), addr)
	})

	// The line a hop pane runs — built by the same code that builds it
	// for wsl/ssh — but with this machine's hc on the PATH it sets up.
	line := hc.FarHCLine([]string{"attach", addr, "--history", "200"})
	if !strings.Contains(line, "exec hc attach "+addr) {
		t.Fatalf("far line = %q", line)
	}
	// Point the far PATH at this machine's hc: the prefix keeps
	// ~/.local/bin first; the bin dir goes in behind it.
	line = strings.Replace(line, `exec hc attach`, `exec "`+bin+`" attach`, 1)

	p, err := w.newHCPane(hc.Options{}, sh, []string{sh, "-c", line})
	if err != nil {
		t.Fatalf("spawn far attach: %v", err)
	}
	tp := p.(*termview.Pane)
	t.Cleanup(func() { tp.Close() })
	if !waitAlive(tp, 3*time.Second) {
		t.Fatalf("the far attach exited at once: %s", tp.Sess.LastError())
	}
}

// A pane that dies at once leaves its words behind: the tab says why,
// and the tab itself stays — a whole client closing on its own is what
// made this bug a mystery in the first place.
func TestHCLivePaneDeathIsWrittenOnTheTab(t *testing.T) {
	bin := liveHCBin(t)
	testStore(t)
	w := newWS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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

	// A pane whose attach cannot start: the address is not on the core.
	if err := w.hcMount(tb, hu, "t-not-here", false, DirH); err != nil {
		t.Fatalf("mount: %v", err)
	}
	// It dies on its own, and the loss callback reports it once as a
	// transient notice — not as a lasting "cannot reach the core" error.
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		w.drainWork()
		if hu.notice != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if hu.notice == "" {
		t.Fatal("the dead attach said nothing on the tab")
	}
	if hu.err != "" {
		t.Fatalf("an ended pane left a lasting error: %q", hu.err)
	}
	// The tab is still here with its notice, not closed under the user.
	found := false
	for _, x := range w.Tabs {
		if x == tb {
			found = true
		}
	}
	if !found {
		t.Fatal("the tab closed itself when the pane died")
	}
}

// "New terminal" means a terminal: a shell that stays. The prompt that
// used to sit behind it ran whatever was typed as a command — a name
// typed into it exited at once and the pane vanished with it.
func TestHCLiveNewTerminalIsAShell(t *testing.T) {
	bin := liveHCBin(t)
	testStore(t)
	w := newWS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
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

	w.hcNewTerminal(hu)
	var addr string
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		w.drainWork()
		if hu.sel != "" {
			addr = hu.sel
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if addr == "" {
		t.Fatalf("no terminal was opened: %s", hu.err)
	}
	t.Cleanup(func() {
		_ = c.Kill(context.Background(), addr)
		_ = c.Rm(context.Background(), addr)
	})
	// A shell, not a command: still live seconds later, still on screen.
	time.Sleep(2 * time.Second)
	term := sub.Get(addr)
	if term == nil {
		t.Fatal("the terminal is gone from the core")
	}
	if term.State != "live" {
		t.Fatalf("the new terminal is %q (exit %v) — a shell must not exit", term.State, term.ExitCode)
	}
	// A shell, not a command: still live seconds later, still on screen
	// in a pane of its own — the pane already there keeps its terminal.
	if w.hcNode(tb, hu, addr) == nil {
		t.Fatalf("leaves = %d, the new terminal has no pane", len(tb.Leaves()))
	}
}

// A command that runs and exits leaves its screen behind: the pane
// stays, the way a terminal keeps the output of the program that just
// ended. Dropping the pane is what read as "the panel closed".
func TestHCLiveFinishedTerminalKeepsItsPane(t *testing.T) {
	bin := liveHCBin(t)
	testStore(t)
	w := newWS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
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

	// The old prompt's payload: one line that runs and exits.
	res, err := c.Run(ctx, hc.RunParams{NoParent: true, Line: `echo GOTTA_ENDED`})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	addr := res.Address
	t.Cleanup(func() { _ = c.Rm(context.Background(), addr) })
	if err := w.hcMount(tb, hu, addr, false, DirH); err != nil {
		t.Fatalf("mount: %v", err)
	}

	// It finishes; the pane must outlive it and keep its screen.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		w.drainWork()
		if term := sub.Get(addr); term != nil && term.State != "live" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	// The pane stays, and it shows what the program left behind.
	var final string
	deadline = time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		w.drainWork()
		if got := len(tb.Leaves()); got == 1 {
			if p, ok := tb.Leaves()[0].Leaf.(*termview.Pane); ok {
				final = p.Sess.InitTerm().Text()
				if strings.Contains(final, "GOTTA_ENDED") {
					return
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got := len(tb.Leaves()); got != 1 {
		t.Fatalf("leaves = %d, the finished terminal took its pane with it", got)
	}
	t.Fatalf("the final screen is gone: %q", final)
}

// Right-clicking a client pane shows one menu, whichever pane it is:
// the terminal's copy, paste and clear, and then the pane's own actions.
// The pane that holds the keyboard used to answer with the terminal's
// menu alone, so the splits were only reachable on the pane beside it.
func TestHCLiveTerminalMenuCarriesThePaneActions(t *testing.T) {
	bin := liveHCBin(t)
	testStore(t)
	w := newWS(t)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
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

	run := func(name string) string {
		res, err := c.Run(ctx, hc.RunParams{NoParent: true, Name: name})
		if err != nil {
			t.Fatalf("run %s: %v", name, err)
		}
		addr := res.Address
		t.Cleanup(func() {
			_ = c.Kill(context.Background(), addr)
			_ = c.Rm(context.Background(), addr)
		})
		return addr
	}
	// Two panes: one holds the keyboard, the other is merely shaded, and
	// a right-click must read the same on both.
	first := run("gotta-menu-e2e-1")
	if err := w.hcMount(tb, hu, first, false, DirH); err != nil {
		t.Fatalf("mount: %v", err)
	}
	second := run("gotta-menu-e2e-2")
	if err := w.hcMount(tb, hu, second, true, DirH); err != nil {
		t.Fatalf("mount: %v", err)
	}
	if tb.LeafCount() != 2 {
		t.Fatalf("leaves = %d, want 2", tb.LeafCount())
	}

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1200, 760)
	tt.Frame()
	for _, tc := range []struct {
		name string
		x, y float32
	}{
		{"focused", 400, 400},
		{"shaded", 900, 400},
	} {
		// Focus the left pane first, so the right one is the shaded one.
		tb.Focused = tb.Root.Ch[0]
		tt.Frame()
		tt.RightClickAt(tc.x, tc.y)
		tt.Frame()
		if !tt.HasText(i18n.T("terminal.menu.split_pane_right")) {
			t.Fatalf("the %s pane's menu has no split: %v", tc.name, tt.Texts())
		}
		// The terminal's own actions stay: the pane adds to that menu,
		// it does not replace it.
		if !tt.HasText("Copy") && !tt.HasText("复制") {
			t.Fatalf("the %s pane lost the terminal's menu: %v", tc.name, tt.Texts())
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
	}
}
