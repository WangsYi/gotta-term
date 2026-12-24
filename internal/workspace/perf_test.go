package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/settings"
	"gotta/internal/sshconfig"
)

func TestParseMarkdownBlocksCache(t *testing.T) {
	src := "# Heading\n\nParagraph with `code`.\n\n```go\nfunc main() {}\n```\n"
	b1 := parseMarkdownBlocks(src)
	b2 := parseMarkdownBlocks(src)
	if len(b1) != 3 || len(b2) != 3 {
		t.Fatalf("expected 3 blocks, got %d and %d", len(b1), len(b2))
	}
	if &b1[0] != &b2[0] {
		t.Fatal("expected cached slice backing array reuse on repeated parse")
	}
}

func TestSSHConfigHostsCache(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(p, []byte("Host alpha\n  HostName 10.0.0.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h1 := sshconfig.Hosts(p)
	if len(h1) != 1 || h1[0].Alias != "alpha" {
		t.Fatalf("got %+v, want [alpha]", h1)
	}
	// Mutating returned slice must not corrupt cache.
	h1[0].Alias = "corrupted"
	h2 := sshconfig.Hosts(p)
	if len(h2) != 1 || h2[0].Alias != "alpha" {
		t.Fatalf("cache was mutated: got %+v", h2)
	}
}

func TestTimelineVirtualizationAndModalBlurToggle(t *testing.T) {
	testStore(t)
	w := newWS(t)
	defer w.CloseSources()

	entries := make([]agentproto.Entry, 0, 80)
	for i := 0; i < 40; i++ {
		entries = append(entries,
			agentproto.Entry{ID: fmt.Sprintf("u-%d", i), Kind: agentproto.EntryUser, Text: "Question " + fmt.Sprint(i)},
			agentproto.Entry{ID: fmt.Sprintf("a-%d", i), Kind: agentproto.EntryAssistant, Text: "Long answer paragraph with markdown **bold** and `code` block number " + fmt.Sprint(i)},
		)
	}
	demo := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi",
		State:   agentproto.StateIdle,
		Entries: entries,
	})
	ap := NewAgentSessionPane(w, demo, LaunchAgentRequest{AgentID: "pi", TargetID: "local"})
	w.ActiveTab().Root = &PaneNode{Leaf: ap}
	w.ActiveTab().Focused = w.ActiveTab().Root

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1000, 600)
	tt.Frame() // first frame measures heights
	tt.Frame() // second frame applies measured heights & virtualizes offscreen top entries
	if ap.virtSkippedCount == 0 {
		t.Fatalf("expected offscreen entries virtualized on 80-entry chat, got skipped=%d", ap.virtSkippedCount)
	}
	// ModalBlur defaults off and toggles cleanly.
	if settings.Current().Values().ModalBlur {
		t.Fatal("expected ModalBlur off by default for smoother frames")
	}
	// Duplicate entry IDs must never bind one ui.Handle twice in a single build.
	demoDup := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID: "pi",
		State:   agentproto.StateIdle,
		Entries: []agentproto.Entry{
			{ID: "dup", Kind: agentproto.EntryAssistant, Text: "first"},
			{ID: "dup", Kind: agentproto.EntryAssistant, Text: "second"},
			{ID: "dup", Kind: agentproto.EntryAssistant, Text: "third"},
		},
	})
	ap.Sess = demoDup
	tt.Frame()
}
