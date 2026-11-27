package workspace

import (
	"slices"
	"testing"
)

func TestParseHerdrSnapshot(t *testing.T) {
	// The real 0.9.x envelope: result.snapshot.{workspaces,tabs,panes,agents}.
	snap := `{"id":"cli:api:snapshot","result":{"snapshot":{
		"focused_pane_id":"w1:t2:p1","focused_tab_id":"w1:t2","focused_workspace_id":"w1",
		"workspaces":[{"workspace_id":"w1","label":"api","focused":true,"agent_status":"unknown"}],
		"tabs":[{"tab_id":"w1:t1","workspace_id":"w1","label":"main","agent_status":"unknown"},
			{"tab_id":"w1:t2","workspace_id":"w1","label":"review","focused":true}],
		"panes":[{"pane_id":"w1:t1:p1","tab_id":"w1:t1","cwd":"D:\\proj","agent_status":"unknown"},
			{"pane_id":"w1:t2:p1","tab_id":"w1:t2","cwd":"D:\\repo","agent_status":"working","focused":true}],
		"layouts":[{"tab_id":"w1:t1","panes":[{"pane_id":"w1:t1:p1","rect":{"x":0,"y":0,"width":120,"height":60}}]},
			{"tab_id":"w1:t2","panes":[{"pane_id":"w1:t2:p1","rect":{"x":120,"y":0,"width":120,"height":60}}]}],
		"agents":[{"name":"reviewer","pane_id":"w1:t2:p1","state":"working"}]
	},"type":"session_snapshot"}}`
	ch, rects := parseHerdrSnapshot(snap)
	want := []muxChild{
		{Kind: "workspace", ID: "w1", Label: "api", Focused: true, Depth: 1},
		{Kind: "tab", ID: "w1:t1", WsID: "w1", Label: "main", Depth: 2},
		{Kind: "pane", ID: "w1:t1:p1", PaneID: "w1:t1:p1", TabID: "w1:t1", WsID: "w1", Label: "proj", Depth: 3, Rect: [4]int{0, 0, 120, 60}},
		{Kind: "tab", ID: "w1:t2", WsID: "w1", Label: "review", Focused: true, Depth: 2},
		{Kind: "agent", ID: "reviewer", PaneID: "w1:t2:p1", TabID: "w1:t2", WsID: "w1", Label: "reviewer · repo", State: "working", Focused: true, Depth: 3, Rect: [4]int{120, 0, 120, 60}},
	}
	if rects["w1:t2:p1"] != [4]int{120, 0, 120, 60} {
		t.Fatalf("layout rects %v", rects)
	}
	if len(ch) != len(want) {
		t.Fatalf("children %v", ch)
	}
	for i, wc := range want {
		if ch[i] != wc {
			t.Fatalf("child %d: %+v != %+v", i, ch[i], wc)
		}
	}
	if c, _ := parseHerdrSnapshot("not json"); c != nil {
		t.Fatal("junk input parsed")
	}
	if c, _ := parseHerdrSnapshot(`{"result":{}}`); c != nil {
		t.Fatal("empty snapshot must not yield children")
	}
}

func TestParseHerdrSnapshotSkipsClearedOrExitedAgents(t *testing.T) {
	snap := `{"result":{"snapshot":{
		"workspaces":[{"workspace_id":"w1","label":"work","focused":true}],
		"tabs":[{"tab_id":"w1:t1","workspace_id":"w1","label":"main","focused":true}],
		"panes":[{"pane_id":"w1:t1:p1","tab_id":"w1:t1","agent":"codex","agent_status":"unknown","terminal_title":"codex","focused":true}],
		"agents":[{"name":"codex-main","agent":"codex","pane_id":"w1:t1:p1","agent_status":"exited","exited":true}]
	}}}`
	ch, _ := parseHerdrSnapshot(snap)
	for _, c := range ch {
		if c.Kind == "agent" {
			t.Fatalf("cleared/exited herdr agent stayed in snapshot children: %+v", ch)
		}
	}
}

func TestNavDir(t *testing.T) {
	// center-to-center, dominant axis wins
	if got := navDir([4]int{0, 0, 100, 50}, [4]int{100, 0, 100, 50}); got != "right" {
		t.Fatal(got)
	}
	if got := navDir([4]int{100, 0, 100, 50}, [4]int{0, 0, 100, 50}); got != "left" {
		t.Fatal(got)
	}
	if got := navDir([4]int{0, 0, 100, 50}, [4]int{0, 50, 100, 50}); got != "down" {
		t.Fatal(got)
	}
	if got := navDir([4]int{0, 50, 100, 50}, [4]int{0, 0, 100, 50}); got != "up" {
		t.Fatal(got)
	}
	if got := herdrCurrentPane(`{"result":{"pane":{"pane_id":"w1:p2"}}}`); got != "w1:p2" {
		t.Fatal(got)
	}
}

func TestParseTmuxPanes(t *testing.T) {
	out := "main\x1f1\x1f0\x1fwork\x1f1\x1f0\x1f%1\x1f1\x1fnvim\x1f/home/u/proj\n" +
		"main\x1f1\x1f0\x1fwork\x1f1\x1f1\x1f%2\x1f0\x1fbash\x1f/home/u/proj\n" +
		"main\x1f1\x1f1\x1flogs\x1f0\x1f0\x1f%3\x1f1\x1ftail\x1f/var/log\n"
	ch := parseTmuxPanes(out)
	if len(ch) != 5 {
		t.Fatalf("children %v", ch)
	}
	if ch[0] != (muxChild{Kind: "window", ID: "main:0", Label: "main:0 work", Focused: true, Depth: 1}) {
		t.Fatalf("window row %+v", ch[0])
	}
	if ch[1].ID != "%1" || ch[1].Kind != "pane" || ch[1].TabID != "main:0" || !ch[1].Focused {
		t.Fatalf("pane row %+v", ch[1])
	}
	if ch[2].ID != "%2" || ch[2].Label != "1 bash · proj" {
		t.Fatalf("pane label %+v", ch[2])
	}
	if ch[3].ID != "main:1" || ch[3].Kind != "window" {
		t.Fatalf("second window %+v", ch[3])
	}
}

func TestMuxJumpCmds(t *testing.T) {
	eq := func(kind string, ch muxChild, want [][]string) {
		got := muxJumpCmds(kind, ch)
		if len(got) != len(want) {
			t.Fatalf("%s %+v: %v != %v", kind, ch, got, want)
		}
		for i := range want {
			if !slices.Equal(got[i], want[i]) {
				t.Fatalf("%s %+v cmd %d: %v != %v", kind, ch, i, got[i], want[i])
			}
		}
	}
	eq("herdr", muxChild{Kind: "workspace", ID: "w1"},
		[][]string{{"herdr", "workspace", "focus", "w1"}})
	eq("herdr", muxChild{Kind: "tab", ID: "w2:t2", WsID: "w2"},
		[][]string{{"herdr", "workspace", "focus", "w2"}, {"herdr", "tab", "focus", "w2:t2"}})
	eq("herdr", muxChild{Kind: "agent", ID: "reviewer", WsID: "w2", TabID: "w2:t2"},
		[][]string{{"herdr", "workspace", "focus", "w2"}, {"herdr", "tab", "focus", "w2:t2"}, {"herdr", "agent", "focus", "reviewer"}})
	eq("herdr", muxChild{Kind: "pane", WsID: "w1", TabID: "w1:t1"},
		[][]string{{"herdr", "workspace", "focus", "w1"}, {"herdr", "tab", "focus", "w1:t1"}})
	eq("tmux", muxChild{Kind: "window", ID: "main:1"},
		[][]string{{"tmux", "select-window", "-t", "main:1"}})
	eq("tmux", muxChild{Kind: "pane", ID: "%5", TabID: "main:1"},
		[][]string{{"tmux", "select-window", "-t", "main:1", ";", "select-pane", "-t", "%5"}})
	eq("zellij", muxChild{Kind: "tab", ID: "logs"},
		[][]string{{"zellij", "action", "go-to-tab-name", "logs"}})
	eq("zellij", muxChild{Kind: "session", Label: "s1"}, nil)
}

func TestStripANSI(t *testing.T) {
	in := "\x1b[32;1mgotta\x1b[m [Created 2026-10-30]\n\x1b[31mdead\x1b[m"
	got := stripANSI(in)
	if got != "gotta [Created 2026-10-30]\ndead" {
		t.Fatalf("%q", got)
	}
}

// A mux client under an interactive sshd is present; a detached server
// or a mux under a different session's sshd... same sshd is what the
// check binds. With the pane's nonce in env, only marked clients count.
func TestRemoteMuxClients(t *testing.T) {
	ps := `  PID  PPID TTY      COMMAND
    1     0 ?        init
  100     1 ?        sshd  sshd: dev [listener]
  200   100 pts/2    sshd  sshd: dev@pts/2
  210   200 pts/2    bash  -bash GOTTA_SID=abc123
  300   210 pts/2    tmux  tmux attach -t main GOTTA_SID=abc123
  400     1 ?        tmux  tmux
  500     1 pts/9    zellij zellij attach work
  600   500 pts/9    zellij zellij
  700     1 ?        herdr  herdr server
  800   200 pts/2    herdr  herdr
`
	got := remoteMuxClients(ps, "", true)
	if !got["tmux"] || !got["herdr"] {
		t.Fatalf("attached clients missed: %v", got)
	}
	if got["zellij"] {
		t.Fatal("zellij has a tty but no sshd@pts ancestor — must stay hidden")
	}
	if got := remoteMuxClients(ps, "", false); !got["zellij"] {
		t.Fatal("wsl accepts tty-bearing clients")
	}
	// The pane's nonce marks only its own tree: the tmux client carries
	// it, the unrelated zellij and server do not.
	got = remoteMuxClients(ps, "abc123", true)
	if !got["tmux"] || got["zellij"] || got["herdr"] {
		t.Fatalf("nonce-gated clients: %v", got)
	}
	// A foreign nonce matches nothing on this host.
	if got := remoteMuxClients(ps, "zzz999", true); len(got) != 0 {
		t.Fatalf("foreign nonce leaked: %v", got)
	}
}
