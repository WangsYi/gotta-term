package workspace

import (
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/hc"
)

var errFlapMount = errors.New("attach refused")

// newFlapCore is a client whose panes can be killed from the test: the
// bridge hands back fake panes and remembers them, so a stream that
// dies can be staged exactly when the test wants one.
func newFlapCore(t *testing.T, terms ...hc.Terminal) (*Workspace, *hcUI, *Tab, *[]*fakePane) {
	t.Helper()
	testStore(t)
	w := newWS(t)
	core := &hcFakeCore{ns: terms}
	hu := newHCUI()
	hu.sub = core
	opts := hc.Options{}
	hu.opts = opts
	tb := &Tab{bounds: map[*PaneNode]ui.Rect{}, HCOpts: &opts}
	hu.on = tb

	made := &[]*fakePane{}
	old := hcBridgePane
	t.Cleanup(func() { hcBridgePane = old })
	hcBridgePane = func(w *Workspace, o hc.Options, addr string, c, r int) (PaneContent, error) {
		p := &fakePane{title: addr, hc: addr}
		p.blank = func(m *ui.Menu) {}
		*made = append(*made, p)
		return p, nil
	}

	w.hcFillInitial(tb, hu)
	w.hcSet(tb, hu)
	w.Tabs = append(w.Tabs, tb)
	w.Active = 0
	return w, hu, tb, made
}

// A stream that cannot stay attached used to add a herdr tab per event:
// the pane died, the reattach died too, the pane was dropped, and the
// sync saw a live terminal with no pane and hung a fresh tab on the
// strip. An ssh machine whose attach keeps failing therefore built tabs
// until the window was useless.
func TestHCFlappingStreamDoesNotGrowTabs(t *testing.T) {
	w, hu, _, made := newFlapCore(t,
		liveTerm("t1", `C:/work`, 1),
		liveTerm("t2", `C:/work`, 2),
	)
	tabs := len(hu.tabs)

	counts := make([]int, 0, 6)
	for round := 0; round < 6; round++ {
		for _, p := range *made {
			if !p.exited {
				p.exit()
			}
		}
		for i := 0; i < 30; i++ {
			w.drainWork()
		}
		w.hcSync(hu, hc.Event{Type: "status", Terminal: "t1"})
		counts = append(counts, len(*made))
	}

	if len(hu.tabs) != tabs {
		t.Fatalf("herdr tabs = %d, want %d: a dying stream added a tab", len(hu.tabs), tabs)
	}
	// And the retrying itself stops: the last rounds add no pane, so a
	// machine whose attach never works is not a busy loop.
	if counts[len(counts)-1] != counts[len(counts)-2] {
		t.Fatalf("panes made per round = %v: the client keeps remounting a stream that dies", counts)
	}
}

// The strip must not gain a tab for a terminal the client could not
// mount: a failure is answered once, not once per event.
func TestHCUnmountableTerminalGetsNoTabPerEvent(t *testing.T) {
	testStore(t)
	w := newWS(t)
	core := &hcFakeCore{ns: []hc.Terminal{liveTerm("t1", `C:/work`, 1)}}
	hu := newHCUI()
	hu.sub = core
	tb := &Tab{bounds: map[*PaneNode]ui.Rect{}}
	hu.on = tb

	old := hcBridgePane
	t.Cleanup(func() { hcBridgePane = old })
	hcBridgePane = func(w *Workspace, o hc.Options, addr string, c, r int) (PaneContent, error) {
		return nil, errFlapMount
	}

	w.hcFillInitial(tb, hu)
	w.hcSet(tb, hu)
	w.Tabs = append(w.Tabs, tb)
	w.Active = 0
	before := len(hu.tabs)

	for i := 0; i < 5; i++ {
		w.hcSync(hu, hc.Event{Type: "status", Terminal: "t1"})
	}
	if len(hu.tabs) != before {
		t.Fatalf("herdr tabs = %d, want %d after five events", len(hu.tabs), before)
	}
}

// A herdr tab whose only stream died is not left behind as a blank tab
// on the strip: the pane goes, and the tab with it. Left alone, every
// failed attach added a tab that showed nothing — the 标签x a person
// could not explain.
func TestHCSyncDropsATabWhoseStreamDied(t *testing.T) {
	w, hu, _, _ := newFlapCore(t,
		liveTerm("t1", `C:/work`, 1),
		liveTerm("t2", `C:/work`, 2),
	)
	if len(hu.tabs) != 2 {
		t.Fatalf("setup has %d tabs, want 2", len(hu.tabs))
	}
	hu.sub.(*hcFakeCore).finish("t2")

	w.hcSync(hu, hc.Event{Type: "exit", Terminal: "t2"})

	if n := len(hu.tabs); n != 1 {
		t.Fatalf("tabs = %d after the background stream died, want 1: a blank tab stayed", n)
	}
	if hu.paneFor("t2") != nil {
		t.Fatal("the dead pane is still bound to t2")
	}
	if hu.cur != 0 {
		t.Fatalf("cur = %d, want the tab on screen to stay in front", hu.cur)
	}
}
