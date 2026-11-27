package hc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// liveBin finds an installed hc, or skips: these tests run against a
// real core, which a machine without herdr-core simply does not have.
func liveBin(t *testing.T) string {
	t.Helper()
	bin := DefaultBin()
	if _, err := os.Stat(bin); err == nil {
		return bin
	}
	if p, err := exec.LookPath(bin); err == nil {
		return p
	}
	t.Skipf("no hc installed (looked for %q)", bin)
	return ""
}

func liveConn(t *testing.T) *Conn {
	t.Helper()
	c, err := Connect(context.Background(), Options{Bin: liveBin(t)})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if c.Hello().Generation < 1 {
		t.Fatalf("hello = %+v", c.Hello())
	}
	return c
}

func liveShell() []string {
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath("pwsh.exe"); err == nil {
			return []string{p, "-NoLogo", "-NoProfile"}
		}
		return []string{"cmd.exe"}
	}
	return []string{"/bin/sh"}
}

// The whole reason this package exists: start a program, watch its
// screen, type into it, and see the program answer.
func TestLiveRunAttachAndType(t *testing.T) {
	c := liveConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	run, err := c.Run(ctx, RunParams{
		Argv:     liveShell(),
		Name:     uniqueName("gotta-live"),
		Labels:   map[string]string{"gotta-test": "1"},
		NoParent: true,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	addr := run.Address
	t.Logf("terminal %s (%s)", addr, strings.Join(run.Argv, " "))
	t.Cleanup(func() {
		kctx, kcancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer kcancel()
		_ = c.Kill(kctx, addr)
		_ = c.Rm(kctx, addr)
	})

	var mu sync.Mutex
	var screen []byte
	stream, res, err := c.Attach(ctx, addr, 100, 30, 200, false, func(b []byte) {
		mu.Lock()
		screen = append(screen, b...)
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	defer stream.Close()
	if res.Channel == 0 {
		t.Fatalf("attach channel = 0: %+v", res)
	}
	if res.Terminal.Address != addr {
		t.Fatalf("attach terminal = %q", res.Terminal.Address)
	}

	// The first paint arrives without anyone typing.
	waitScreen(t, &mu, &screen, func(s string) bool { return len(s) > 0 }, "first paint")

	// Typing goes in as bytes, exactly as a terminal sends them.
	if _, err := stream.Write([]byte("echo GOTTA_LIVE_OK\r")); err != nil {
		t.Fatalf("write: %v", err)
	}
	waitScreen(t, &mu, &screen, func(s string) bool {
		return strings.Contains(s, "GOTTA_LIVE_OK")
	}, "the program to answer")

	// A resize is accepted and the core reports the new size.
	if err := stream.Resize(80, 24); err != nil {
		t.Fatalf("resize: %v", err)
	}
	got, err := c.Get(ctx, addr)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Cols != 80 || got.Rows != 24 {
		t.Fatalf("size after resize = %dx%d", got.Cols, got.Rows)
	}
}

// Listing gives the same records the UI builds its tree from, with
// parents, labels and status.
func TestLiveListAndSubscribe(t *testing.T) {
	c := liveConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	run, err := c.Run(ctx, RunParams{
		Argv:     liveShell(),
		Name:     uniqueName("gotta-sub"),
		Labels:   map[string]string{"gotta-test": "1"},
		NoParent: true,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	addr := run.Address
	t.Cleanup(func() {
		kctx, kcancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer kcancel()
		_ = c.Kill(kctx, addr)
		_ = c.Rm(kctx, addr)
	})

	list, err := c.List(ctx, true)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	found := false
	for _, term := range list.Terminals {
		if term.Address == addr {
			found = true
			if term.Labels["gotta-test"] != "1" {
				t.Fatalf("labels = %v", term.Labels)
			}
		}
	}
	if !found {
		t.Fatalf("terminal %s is not in the list", addr)
	}

	sub, err := c.Subscribe(ctx, SubscribeParams{Labels: map[string]string{"gotta-test": "1"}})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer sub.Close()
	if sub.Get(addr) == nil {
		t.Fatalf("snapshot has %d terminals, none is %s", len(sub.Terminals()), addr)
	}

	// Renaming a terminal is a `labels` event; a title change is `title`.
	if err := c.Label(ctx, addr, map[string]string{"gotta-test": "2"}); err != nil {
		t.Fatalf("label: %v", err)
	}
	waitTerm(t, sub, addr, func(term *Terminal) bool { return term.Labels["gotta-test"] == "2" }, "the label event")
}

// The machine list is what a client tab chooses between: this machine
// plus every machine the core is connected to, and the terminals each
// of them holds — addressed with the machine, which is how a client
// tells them apart.
func TestLiveMachines(t *testing.T) {
	c := liveConn(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	if c.Hello().Core.Name == "" {
		t.Fatal("hello did not name this machine")
	}
	if !c.HasMethod("machine.list") {
		t.Skip("this core has no machine.list")
	}
	ms, err := c.Machines(ctx)
	if err != nil {
		t.Fatalf("machines: %v", err)
	}
	list, err := c.List(ctx, false)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	// Every terminal is either this machine's (a bare address) or one
	// of the listed machines' (machine/address): nothing falls outside.
	known := map[string]bool{"": true}
	for _, m := range ms {
		known[m.Name] = true
	}
	for _, term := range list.Terminals {
		machine, _ := MachineOf(term.Address)
		if !known[machine] {
			t.Fatalf("terminal %s is on unknown machine %q", term.Address, machine)
		}
	}
	// The core's own machine list agrees with what the list reports.
	if len(ms) != len(list.Machines) {
		t.Fatalf("machine.list = %d, terminal.list = %d", len(ms), len(list.Machines))
	}
	for i, m := range ms {
		if m.Name != list.Machines[i].Name {
			t.Fatalf("machine %d = %q, list says %q", i, m.Name, list.Machines[i].Name)
		}
	}
}

func waitScreen(t *testing.T, mu *sync.Mutex, screen *[]byte, ok func(string) bool, what string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		s := string(*screen)
		mu.Unlock()
		if ok(s) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	s := string(*screen)
	mu.Unlock()
	t.Fatalf("timed out waiting for %s; screen so far: %q", what, truncate(s, 400))
}

func waitTerm(t *testing.T, sub *Subscription, addr string, ok func(*Terminal) bool, what string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if term := sub.Get(addr); term != nil && ok(term) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// uniqueName keeps parallel runs of the tests from colliding: the core
// refuses a name another live terminal already holds.
func uniqueName(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano()%1_000_000)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
