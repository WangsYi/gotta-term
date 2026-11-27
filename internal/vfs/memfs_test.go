package vfs

import (
	"testing"
)

// MemFS is the FS contract's test double: posix paths, dirs and files.
func TestMemFS(t *testing.T) {
	fs := NewMemFS()
	fs.AddDir("/", Entry{Name: "home", Dir: true})
	fs.AddDir("/home", Entry{Name: "u", Dir: true})
	if err := fs.MkdirAll("/home/u/deep"); err != nil {
		t.Fatal(err)
	}
	ents, err := fs.ReadDir("/")
	if err != nil || len(ents) != 1 || ents[0].Name != "home" {
		t.Fatalf("root: %v %v", ents, err)
	}
	if err := fs.Write("/home/u/f.txt", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if b, err := fs.Read("/home/u/f.txt"); err != nil || string(b) != "x" {
		t.Fatalf("read %q %v", b, err)
	}
	e, err := fs.Stat("/home/u/f.txt")
	if err != nil || e.Dir || e.Size != 1 {
		t.Fatalf("stat %+v %v", e, err)
	}
	if rel, err := fs.Rel("/home", "/home/u/f.txt"); err != nil || rel != "u/f.txt" {
		t.Fatalf("rel %q %v", rel, err)
	}
	if err := fs.Rename("/home/u/f.txt", "/home/u/g.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Read("/home/u/f.txt"); err == nil {
		t.Fatal("rename left source")
	}
	if err := fs.Remove("/home/u"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat("/home/u/g.txt"); err == nil {
		t.Fatal("remove kept file")
	}
}

// posixClean preserves the leading // of //wsl.localhost paths that
// path.Clean would collapse.
func TestPosixClean(t *testing.T) {
	for _, c := range [][2]string{
		{"//wsl.localhost/archlinux//a/../b", "//wsl.localhost/archlinux/b"},
		{"//wsl.localhost/archlinux/", "//wsl.localhost/archlinux"},
		{"/a/./b", "/a/b"},
		{"a/./b", "a/b"},
	} {
		if got := posixClean(c[0]); got != c[1] {
			t.Errorf("posixClean(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}
