package hc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// SameVersion treats an unknown version as the same: a binary that will
// not say its version is not a reason to nag the user.
func TestSameVersion(t *testing.T) {
	if !SameVersion("0.1.17", "0.1.17") {
		t.Fatal("equal versions are not the same")
	}
	if SameVersion("0.1.17", "0.1.10") {
		t.Fatal("different versions are the same")
	}
	if !SameVersion("", "") {
		t.Fatal("two unknowns should not count as different")
	}
	if !SameVersion("0.1.17", "") {
		t.Fatal("one unknown should not count as different")
	}
	if !SameVersion(" 0.1.17 ", "0.1.17") {
		t.Fatal("surrounding space should not matter")
	}
}

// Resolve names the binary a connection was given, and says so: an
// explicit hc is the user's word, whatever else exists. (The version is
// whatever that binary prints; a fake one on Windows prints nothing.)
func TestResolveExplicitWins(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "my-hc")
	if err := os.WriteFile(bin, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := Resolve(context.Background(), bin)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if r.Bin != bin || r.Source != SourceExplicit {
		t.Fatalf("resolved = %+v", r)
	}
}

// A connection's hc that is not there is an error, not a silent fall
// back to another binary: the user named this one.
func TestResolveExplicitMissing(t *testing.T) {
	if _, err := Resolve(context.Background(), filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("a missing explicit hc resolved anyway")
	}
}

// On a machine with an installed hc, Resolve finds one and reads its
// version; the bundled copy is only reported when it exists.
func TestLiveResolveFindsAnInstalledHC(t *testing.T) {
	bin := liveBin(t)
	r, err := Resolve(context.Background(), "")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if r.Bin == "" {
		t.Fatal("resolved to nothing")
	}
	if r.Source != SourcePath && r.Source != SourceDefault && r.Source != SourceBundled {
		t.Fatalf("source = %q", r.Source)
	}
	if r.Version == "" {
		t.Fatalf("no version from %s", r.Bin)
	}
	// The version is what the binary itself prints, not a guess.
	if got := Version(context.Background(), bin); got != r.Version && r.Bin == bin {
		t.Fatalf("version = %q, the binary says %q", r.Version, got)
	}
}

// The bundled hc is the last resort, after the user's own install.
func TestBundledBinIsOptional(t *testing.T) {
	// Wherever it is, it either exists as a file or is "": an install
	// without the bundled core is a normal install.
	if p := BundledBin(); p != "" {
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			t.Fatalf("bundled = %q, not a file", p)
		}
	}
}

// The bundled linux cores are optional — the plain installer bundles
// none — and when they are there, they are files.
func TestBundledLinuxIsOptional(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64", ""} {
		if p := BundledLinux(arch); p != "" {
			if st, err := os.Stat(p); err != nil || st.IsDir() {
				t.Fatalf("bundled linux hc (%s) = %q, not a file", arch, p)
			}
		}
	}
}

// HopOf is how a connection says which side runs the core: this
// machine, a WSL distro, or an ssh target.
func TestHopOf(t *testing.T) {
	if _, ok := HopOf(Options{}); ok {
		t.Fatal("the local core is not a hop")
	}
	if _, ok := HopOf(Options{Machine: "ubuntu-vm"}); ok {
		t.Fatal("a machine the core knows is not a hop")
	}
	h, ok := HopOf(Options{Wsl: "archlinux"})
	if !ok || h.Wsl != "archlinux" {
		t.Fatalf("wsl hop = %+v", h)
	}
	h, ok = HopOf(Options{Via: "me@box"})
	if !ok || h.Via != "me@box" {
		t.Fatalf("ssh hop = %+v", h)
	}
}

// DeployLinux reads the binary before it runs anything: a path that is
// not there is the caller's mistake, told plainly.
func TestDeployLinuxNeedsABinary(t *testing.T) {
	err := Hop{Wsl: "archlinux"}.DeployLinux(context.Background(), "/tmp/no-such-hc")
	if err == nil {
		t.Fatal("deployed from a missing file")
	}
}
