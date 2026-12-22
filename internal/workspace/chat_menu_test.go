package workspace

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/settings"
)

// TestChatSelectionContextMenuStaysAtCursor guards against the MyGo v0.10.0
// ScrollState.Y = math.MaxFloat32 bug where laidOutOrigin subtracts the
// unclamped scrollY and throws right-click context menus to the top of the
// window (y≈4+padding).
func TestChatSelectionContextMenuStaysAtCursor(t *testing.T) {
	testStore(t)
	defer settings.Current().Set(func(v *settings.Values) {
		v.UIZoom = 1.0
	})

	sysText := "Cannot find module '/home/wangs/.local/share/pi-node/node-v22.23.2-linux-arm64/lib/node_modules/@earendil-works/pi-coding-agent/dist/bundle/chunks/openai-completions-EGSHEVYD.js'"
	asstText := "Pong — ready. Current model: `qwen38-flash-next-tp1` (provider: dgx). Working dir: `/home/wangs/llm`."
	asstFind := "Pong — ready. Current model: qwen38-flash-next-tp1 (provider: dgx). Working dir: /home/wangs/llm."

	checkMenuNear := func(t *testing.T, label string, clickY, itemY, zoom float32) {
		t.Helper()
		minY := clickY - 12*zoom
		maxY := clickY + 40*zoom
		if itemY < minY || itemY > maxY {
			t.Fatalf("%s (zoom=%.1f): menu item Y=%.1f jumped away from cursor Y=%.1f (want [%.1f, %.1f])",
				label, zoom, itemY, clickY, minY, maxY)
		}
	}

	for _, zoom := range []float32{1.0, 1.2} {
		t.Run(fmt.Sprintf("short_zoom_%.1f", zoom), func(t *testing.T) {
			settings.Current().Set(func(v *settings.Values) { v.UIZoom = zoom })
			w := newWS(t)
			defer w.CloseSources()
			sess := agentproto.NewDemoSession(agentproto.Snapshot{
				AgentID:   "pi",
				AgentName: "Pi",
				Protocol:  "pi-rpc",
				TargetID:  "dgx-head",
				Cwd:       "/home/wangs/llm",
				State:     agentproto.StateIdle,
				Entries: []agentproto.Entry{
					{ID: "u1", Kind: agentproto.EntryUser, Text: "ping"},
					{ID: "a1", Kind: agentproto.EntryAssistant, Text: asstText},
					{ID: "s1", Kind: agentproto.EntrySystem, Text: sysText},
				},
			})
			pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "dgx-head", AgentID: "pi", Cwd: "/home/wangs/llm"})
			w.pushTabIn(pane, "Pi", w.curSpaceKey())

			tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
			tt.Frame()
			tt.Frame()

			// Select text inside EntrySystem (default edit menu: Copy / Select All).
			rs, ok := tt.Find(sysText)
			if !ok {
				t.Fatalf("EntrySystem text not found")
			}
			clickX, clickY := rs.X+80*zoom, rs.Y+10*zoom
			tt.Move(rs.X+20*zoom, clickY)
			tt.Press(rs.X+20*zoom, clickY)
			tt.Move(rs.X+140*zoom, clickY)
			tt.Release(rs.X+140*zoom, clickY)
			tt.Frame()
			tt.RightClickAt(clickX, clickY)
			tt.Frame()
			tt.Frame()
			cp, ok := tt.Find("Copy")
			if !ok {
				t.Fatalf("EntrySystem Copy menu item missing: %v", tt.Menu())
			}
			checkMenuNear(t, "EntrySystem", clickY, cp.Y, zoom)
			tt.ClickAt(10, 10)
			tt.Frame()

			// Select text inside EntryAssistant (custom ContextMenu + EditItems).
			ra, ok := tt.Find(asstFind)
			if !ok {
				t.Fatalf("EntryAssistant text not found")
			}
			ax, ay := ra.X+80*zoom, ra.Y+8*zoom
			tt.Move(ra.X+20*zoom, ay)
			tt.Press(ra.X+20*zoom, ay)
			tt.Move(ra.X+140*zoom, ay)
			tt.Release(ra.X+140*zoom, ay)
			tt.Frame()
			tt.RightClickAt(ax, ay)
			tt.Frame()
			tt.Frame()
			cm, ok := tt.Find("Copy Markdown")
			if !ok {
				t.Fatalf("EntryAssistant Copy Markdown menu item missing: %v", tt.Menu())
			}
			checkMenuNear(t, "EntryAssistant", ay, cm.Y, zoom)
		})
	}

	t.Run("tall_timeline_pinned_bottom", func(t *testing.T) {
		settings.Current().Set(func(v *settings.Values) { v.UIZoom = 1.0 })
		w := newWS(t)
		defer w.CloseSources()
		var entries []agentproto.Entry
		for i := 0; i < 25; i++ {
			entries = append(entries,
				agentproto.Entry{ID: fmt.Sprintf("u%d", i), Kind: agentproto.EntryUser, Text: fmt.Sprintf("prompt %d", i)},
				agentproto.Entry{ID: fmt.Sprintf("a%d", i), Kind: agentproto.EntryAssistant, Text: fmt.Sprintf("reply %d line content", i)},
			)
		}
		entries = append(entries, agentproto.Entry{ID: "last", Kind: agentproto.EntrySystem, Text: sysText})
		sess := agentproto.NewDemoSession(agentproto.Snapshot{
			AgentID:   "pi",
			AgentName: "Pi",
			Protocol:  "pi-rpc",
			TargetID:  "local",
			Cwd:       "/tmp",
			State:     agentproto.StateIdle,
			Entries:   entries,
		})
		pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{TargetID: "local", AgentID: "pi", Cwd: "/tmp"})
		w.pushTabIn(pane, "Pi", w.curSpaceKey())

		tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1280, 820)
		tt.Frame()
		tt.Frame()
		if pane.scroll.MaxY <= 0 || pane.scroll.Y < pane.scroll.MaxY-2 {
			t.Fatalf("expected tall timeline pinned to bottom: Y=%v MaxY=%v", pane.scroll.Y, pane.scroll.MaxY)
		}
		rs, ok := tt.Find(sysText)
		if !ok {
			t.Fatalf("last EntrySystem text not visible after auto-scroll")
		}
		clickX, clickY := rs.X+80, rs.Y+10
		tt.RightClickAt(clickX, clickY)
		tt.Frame()
		tt.Frame()
		cp, ok := tt.Find("Copy")
		if !ok {
			t.Fatalf("Copy menu item missing: %v", tt.Menu())
		}
		checkMenuNear(t, "TallTimelineEntrySystem", clickY, cp.Y, 1.0)
	})
}
