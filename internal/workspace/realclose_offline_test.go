package workspace

import (
	"context"
	"fmt"
	"testing"
	"time"

	"gotta/internal/hc"
)

// Closing a document tab of a named-session herdr source ends its
// terminals and drops the document entry like any other machine: the
// session suffix lives in the source key, not in the space half that
// closeSourceTab looks the source up by.
func TestClosingASessionTabsEndsItsTerminals(t *testing.T) {
	testStore(t)
	w := newWS(t)
	core := &realcloseCore{terms: []hc.Terminal{
		{Address: "box-01/t1", State: "live", CreatedMS: 1, Cwd: "/srv/api"},
		{Address: "box-01/t2", State: "live", CreatedMS: 2, Cwd: "/srv/api"},
	}}
	src := newHerdrSource(hc.Options{Machine: "box-01", Session: "work"}, core.conn(), &fakeHC{terms: core.terms})
	l := docLayout()
	qualifyLayoutTerminals(&l, "box-01")
	src.layout = l
	src.lver = 1
	w.srcs.add(src)

	oldBridge := hcBridgePane
	t.Cleanup(func() { hcBridgePane = oldBridge })
	hcBridgePane = func(ws *Workspace, opts hc.Options, addr string, cols, rows int) (PaneContent, error) {
		return &fakePane{title: addr, hc: addr}, nil
	}
	tb := w.openSourceEntry(src, Ref{Group: "sp1", Entry: "tb1"}, "")
	if tb == nil || len(tb.Leaves()) != 2 {
		t.Fatalf("the document's tab opened as %d panes, want two", len(tb.Leaves()))
	}

	w.CloseTab(indexOfTab(w.Tabs, tb))

	untilReal(t, "the terminals to end and the document to drop the tab", func() bool {
		k := core.kills()
		sp := core.lastDoc().SpaceOf("sp1")
		return len(k) == 2 && sp != nil && len(sp.Tabs) == 0
	})
}

// A close that lands while the machine's link is down used to vanish:
// the window dropped the tab, the machine never heard about it, and the
// next read of the document brought the tab — and its still-running
// agent — back into the agent list. The close is remembered now and a
// later link performs it.
func TestCloseWhileOfflineKillsOnReconnect(t *testing.T) {
	w, src, core, tb := machineReady(t)

	// The link drops before the close: nothing the window sends reaches
	// the machine.
	src.setLink(nil, nil)
	w.CloseTab(indexOfTab(w.Tabs, tb))

	untilReal(t, "the failed close to queue", func() bool {
		src.mu.Lock()
		defer src.mu.Unlock()
		return len(src.pendKills) == 2 && len(src.pendRemoves) == 1
	})
	if k := core.kills(); len(k) != 0 {
		t.Fatalf("the machine heard %v kills while the link was down", k)
	}
	if n := core.docCount(); n != 0 {
		t.Fatalf("the machine heard %d document writes while the link was down", n)
	}

	// A fresh link: the queued close is performed before any space opens
	// the tabs the document forgot.
	src.setLink(core.conn(), &fakeHC{terms: core.terms})
	src.flushPending()

	untilReal(t, "the queued close to land", func() bool {
		k := core.kills()
		sp := core.lastDoc().SpaceOf("sp1")
		src.mu.Lock()
		defer src.mu.Unlock()
		return len(k) == 2 && sp != nil && len(sp.Tabs) == 0 &&
			len(src.pendKills) == 0 && len(src.pendRemoves) == 0
	})
}

// KillTerm used to swear the terminal ended no matter what: a failed kill
// read as success, and the agent list kept a live agent whose tab was
// gone. An rm that keeps refusing after the kill is a failure now.
func TestKillTermAdmitsAFailedKill(t *testing.T) {
	c := &hc.Conn{
		KillFunc: func(ctx context.Context, addr string) error {
			return fmt.Errorf("no such process")
		},
		RmFunc: func(ctx context.Context, addr string) error {
			return fmt.Errorf("live: %s is still running (kill it first: hc kill %s)", addr, addr)
		},
	}
	s := &herdrSource{c: c}
	start := time.Now()
	if err := s.KillTerm("box-01/t1"); err == nil {
		t.Fatal("a kill rm kept refusing read as success")
	}
	if d := time.Since(start); d < 1500*time.Millisecond {
		t.Fatalf("gave up after %v; the rm retry window is what covers the core recording an exit", d)
	}
}
