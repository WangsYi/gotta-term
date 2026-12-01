package workspace

import (
	"os"

	"gotta/internal/hc"
	"gotta/internal/session"
	"gotta/internal/vfs"
)

// machineKind is how a herdr machine's files are reached.
type machineKind int

const (
	machineLocal machineKind = iota // the core on this machine
	machineWSL                      // a core inside a WSL distro
	machineSSH                      // a core over ssh, or on a machine the local core names
)

// machineMount answers the one question every pane of a herdr machine
// leads to — where do this machine's files live? The explorer's tree,
// the git panel's repo, and a paste's landing dir all ask it here, so
// the three cannot drift apart the way three separate switches did.
type machineMount struct {
	kind machineKind
	host string // ssh: the host; wsl: the distro
	base string // wsl: the // UNC root the distro's / shows as
	fs   vfs.FS // wsl: Posix over the UNC root; ssh: the SSHFS; local: nil
}

// sourceMount is the mount for a connection's options. A machine the
// local core reaches has no filesystem of its own here, so its name
// stands in as the ssh target it usually is — the same bet the
// explorer's mount and the git panel make.
func sourceMount(opts hc.Options) machineMount {
	switch {
	case opts.Wsl != "":
		base := "//wsl.localhost/" + opts.Wsl
		if _, err := os.Stat(base); err != nil {
			base = "//wsl$/" + opts.Wsl
		}
		return machineMount{kind: machineWSL, host: opts.Wsl, base: base, fs: vfs.Posix}
	case opts.Via != "":
		return machineMount{kind: machineSSH, host: opts.Via, fs: vfs.NewSSH(opts.Via, sshPath())}
	case opts.Machine != "":
		return machineMount{kind: machineSSH, host: opts.Machine, fs: vfs.NewSSH(opts.Machine, sshPath())}
	}
	return machineMount{kind: machineLocal}
}

// hcPasteDest is where a paste into a machine's terminal lands: the
// machine's /tmp, on the mount the explorer and the git panel share —
// pasting a %TEMP% path into a remote shell is the bug this closes. A
// local core's terminals are local shells, and nil keeps them local.
func hcPasteDest(opts hc.Options) *session.PasteDest {
	switch m := sourceMount(opts); m.kind {
	case machineWSL:
		return &session.PasteDest{FS: m.fs, Dir: m.base + "/tmp", Show: "/tmp", Upload: true, Async: true}
	case machineSSH:
		return &session.PasteDest{FS: m.fs, Dir: "/tmp", Show: "/tmp", Upload: true, Async: true}
	}
	return nil
}
