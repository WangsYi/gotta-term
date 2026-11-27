package vfs

import (
	"testing"
)

// Remote path helpers are POSIX regardless of the host OS.
func TestSSHFSPaths(t *testing.T) {
	f := NewSSH("h", "ssh")
	if got := f.Join("/home/u", "a", "b.txt"); got != "/home/u/a/b.txt" {
		t.Fatal(got)
	}
	if got := f.Base("/home/u/a.txt"); got != "a.txt" {
		t.Fatal(got)
	}
	if got := f.Dir("/home/u/a.txt"); got != "/home/u" {
		t.Fatal(got)
	}
	if rel, err := f.Rel("/home/u", "/home/u/a/b.txt"); err != nil || rel != "a/b.txt" {
		t.Fatalf("rel %q err %v", rel, err)
	}
	if _, err := f.Rel("/home/u", "/etc/passwd"); err == nil {
		t.Fatal("outside path should not relativize")
	}
	if !f.IsAbs("/x") || f.IsAbs("x") {
		t.Fatal("IsAbs")
	}
	if f.Local() {
		t.Fatal("ssh fs reports local")
	}
}

// Quote must escape single quotes for remote shell commands.
func TestSSHQuote(t *testing.T) {
	if got := quote("/it's a/file"); got != `'/it'\''s a/file'` {
		t.Fatalf("quote: %s", got)
	}
}

// statEntry reads 'stat -c %A|...' — the mode string's first char is
// the type, unlike %F whose words are localized on non-English remotes.
func TestStatEntry(t *testing.T) {
	cases := []struct {
		line string
		dir  bool
		ok   bool
	}{
		{"drwxr-xr-x|4096|1730000000|subdir", true, true},
		{"-rw-r--r--|123|1730000000|a.txt", false, true},
		{"lrwxrwxrwx|7|1730000000|link", false, false}, // links skipped
		{"bad line", false, false},
		{"", false, false},
	}
	for _, c := range cases {
		e, ok := statEntry(c.line)
		if ok != c.ok || (ok && e.Dir != c.dir) {
			t.Errorf("statEntry(%q) = %+v %v, want dir=%v ok=%v", c.line, e, ok, c.dir, c.ok)
		}
	}
	if e, ok := statEntry("drwxr-xr-x|4096|1730000000|sub dir"); !ok || e.Name != "sub dir" || e.Size != 4096 {
		t.Fatalf("name/size: %+v %v", e, ok)
	}
}
