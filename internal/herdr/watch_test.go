package herdr

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

// The live view is one ssh running a snapshot loop: every line that
// comes back is a snapshot, and the loop's own command is what makes
// that possible without a subscription.
func TestWatchStreamsSnapshots(t *testing.T) {
	var gotRemote string
	old := streamSSH
	t.Cleanup(func() { streamSSH = old })
	streamSSH = func(ctx context.Context, host, remote string) (io.ReadCloser, error) {
		gotRemote = remote
		body := strings.Join([]string{
			"",
			`{"result":{"snapshot":{"protocol":22,"focused_workspace_id":"w1","workspaces":[{"workspace_id":"w1","label":"demo"}]}}}`,
			"not json",
			`{"result":{"snapshot":{"protocol":22,"focused_workspace_id":"w2","workspaces":[{"workspace_id":"w2","label":"api"}]}}}`,
		}, "\n") + "\n"
		return io.NopCloser(strings.NewReader(body)), nil
	}

	var labels []string
	c := &Client{Host: "ubuntu-vm", Bin: "/home/dev/.local/bin/herdr"}
	err := c.Watch(context.Background(), 2*time.Second, func(s *Snapshot) {
		if len(s.Workspaces) > 0 {
			labels = append(labels, s.Workspaces[0].Label)
		}
	})
	if err != nil {
		t.Fatalf("watch: %v", err)
	}
	if strings.Join(labels, ",") != "demo,api" {
		t.Fatalf("snapshots = %v", labels)
	}
	// One line per snapshot: the CLI pretty-prints, tr undoes that, and
	// the sleep is what makes it a stream rather than a burst.
	for _, want := range []string{"'api' 'snapshot'", "tr -d '\\n'", "sleep 2", "while :"} {
		if !strings.Contains(gotRemote, want) {
			t.Fatalf("remote command missing %q: %q", want, gotRemote)
		}
	}
}

// A stream cut short is the caller's cue to reconnect, not a crash.
func TestWatchEndsWhenTheStreamDoes(t *testing.T) {
	old := streamSSH
	t.Cleanup(func() { streamSSH = old })
	streamSSH = func(ctx context.Context, host, remote string) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(`{"result":{"snapshot":{"protocol":22,"workspaces":[{"workspace_id":"w1"}]}}}`)), nil
	}
	n := 0
	c := &Client{Host: "ubuntu-vm"}
	if err := c.Watch(context.Background(), time.Second, func(*Snapshot) { n++ }); err != nil {
		t.Fatalf("watch: %v", err)
	}
	if n != 1 {
		t.Fatalf("snapshots = %d", n)
	}
}

func TestWatchClampsTinyIntervals(t *testing.T) {
	var remote string
	old := streamSSH
	t.Cleanup(func() { streamSSH = old })
	streamSSH = func(ctx context.Context, host, cmd string) (io.ReadCloser, error) {
		remote = cmd
		return io.NopCloser(strings.NewReader("")), nil
	}
	c := &Client{Host: "ubuntu-vm"}
	_ = c.Watch(context.Background(), time.Millisecond, func(*Snapshot) {})
	if !strings.Contains(remote, "sleep 1") {
		t.Fatalf("remote command = %q", remote)
	}
}
