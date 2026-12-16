package workspace

import (
	"slices"
	"testing"
)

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
`
	got := remoteMuxClients(ps, "", true)
	if !got["tmux"] {
		t.Fatalf("attached clients missed: %v", got)
	}
	if got["zellij"] {
		t.Fatal("zellij has a tty but no sshd@pts ancestor — must stay hidden")
	}
	if got := remoteMuxClients(ps, "", false); !got["zellij"] {
		t.Fatal("wsl accepts tty-bearing clients")
	}
	// The pane's nonce marks only its own tree: the tmux client carries
	// it, the unrelated zellij does not.
	got = remoteMuxClients(ps, "abc123", true)
	if !got["tmux"] || got["zellij"] {
		t.Fatalf("nonce-gated clients: %v", got)
	}
	// A foreign nonce matches nothing on this host.
	if got := remoteMuxClients(ps, "zzz999", true); len(got) != 0 {
		t.Fatalf("foreign nonce leaked: %v", got)
	}
}
