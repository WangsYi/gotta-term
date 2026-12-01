package workspace

import (
	"strings"
	"testing"

	"gotta/internal/hc"
	"gotta/internal/vfs"
)

// A paste into a machine's terminal lands on the machine, in its /tmp:
// the pane's process is local, but its shell is the machine's.
func TestAMachinesTerminalPastesIntoItsTmp(t *testing.T) {
	dest := hcPasteDest(hc.Options{Machine: "ubuntu-vm"})
	if dest == nil {
		t.Fatal("a machine terminal has no paste destination")
	}
	if !dest.Upload {
		t.Error("local paths must upload: the machine cannot read C:\\…")
	}
	if !dest.Async {
		t.Error("an upload is an ssh call: it cannot block the UI thread")
	}
	if dest.Dir != "/tmp" || dest.Show != "/tmp" {
		t.Errorf("paste lands in %q shown as %q, want the machine's /tmp", dest.Dir, dest.Show)
	}
	fs, ok := dest.FS.(*vfs.SSHFS)
	if !ok || fs.Host != "ubuntu-vm" {
		t.Errorf("paste rides %T, want the machine's SSHFS", dest.FS)
	}
}

// A hop's terminals paste over the hop, not to the machine name.
func TestAHopTerminalPastesOverTheHop(t *testing.T) {
	dest := hcPasteDest(hc.Options{Via: "box-01"})
	if dest == nil {
		t.Fatal("a hop terminal has no paste destination")
	}
	fs, ok := dest.FS.(*vfs.SSHFS)
	if !ok || fs.Host != "box-01" {
		t.Errorf("paste rides %T, want the hop's SSHFS", dest.FS)
	}
}

// A distro core's terminals paste into the distro's /tmp through the
// // UNC root — no ssh involved in a distro this machine can read.
func TestADistroTerminalPastesIntoTheDistrosTmp(t *testing.T) {
	dest := hcPasteDest(hc.Options{Wsl: "Ubuntu"})
	if dest == nil {
		t.Fatal("a distro terminal has no paste destination")
	}
	if dest.FS != vfs.Posix {
		t.Errorf("paste rides %T, want Posix over the //wsl root", dest.FS)
	}
	if !strings.HasPrefix(dest.Dir, "//wsl") || !strings.HasSuffix(dest.Dir, "/tmp") {
		t.Errorf("paste lands in %q, want the distro's /tmp under //wsl", dest.Dir)
	}
	if dest.Show != "/tmp" || !dest.Upload || !dest.Async {
		t.Errorf("the shell sees %q with upload=%v async=%v", dest.Show, dest.Upload, dest.Async)
	}
}

// The local core's terminals are local shells: %TEMP% is right where
// they read, and nil keeps the pane pasting that way.
func TestALocalCoreTerminalKeepsPastingLocally(t *testing.T) {
	if hcPasteDest(hc.Options{}) != nil {
		t.Fatal("a local terminal must keep the local paste destination")
	}
}

// The explorer, the git panel, and pastes ask one mount: this is the
// answer they share, per connection shape.
func TestOneMountAnswersEveryConsumer(t *testing.T) {
	cases := []struct {
		opts hc.Options
		kind machineKind
		host string
	}{
		{hc.Options{}, machineLocal, ""},
		{hc.Options{Wsl: "Ubuntu"}, machineWSL, "Ubuntu"},
		{hc.Options{Via: "box-01"}, machineSSH, "box-01"},
		{hc.Options{Machine: "ubuntu-vm"}, machineSSH, "ubuntu-vm"},
	}
	for _, c := range cases {
		m := sourceMount(c.opts)
		if m.kind != c.kind || m.host != c.host {
			t.Errorf("sourceMount(%+v) = kind %d host %q, want kind %d host %q",
				c.opts, m.kind, m.host, c.kind, c.host)
		}
	}
}
