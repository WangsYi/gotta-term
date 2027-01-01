package filetree

import (
	"testing"
	"time"

	"gotta/internal/vfs"
)

func drainUntil(t *testing.T, tr *Tree, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tr.Drain()
		if len(tr.Visible()) >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	tr.Drain()
}

// A tree on a remote (non-local) filesystem walks POSIX paths through
// its FS — no os calls — and still sorts dirs-first and honors ignores.
func TestRemoteTree(t *testing.T) {
	fs := vfs.NewMemFS()
	fs.AddDir("/", vfs.Entry{Name: "home", Dir: true})
	fs.AddDir("/home", vfs.Entry{Name: "u", Dir: true})
	fs.AddDir("/home/u",
		vfs.Entry{Name: "src", Dir: true},
		vfs.Entry{Name: "z.txt"},
		vfs.Entry{Name: "a.txt"},
		vfs.Entry{Name: "skip.log"})
	fs.AddDir("/home/u/src", vfs.Entry{Name: "main.go"})
	fs.AddFile("/home/u/.gitignore", "*.log\n")

	tr := NewFS(fs, "/home/u")
	tr.Expand("/home/u")
	drainUntil(t, tr, 4)
	vis := tr.Visible()
	var names []string
	for _, e := range vis {
		names = append(names, e.Name)
	}
	if len(vis) != 5 || names[1] != "src" || names[2] != "a.txt" {
		t.Fatalf("vis %v", names)
	}
	var skip *Entry
	for _, e := range vis {
		if e.Name == "skip.log" {
			skip = e
		}
	}
	if skip == nil || !skip.Ignored {
		t.Fatal("remote .gitignore not applied")
	}
	tr.Expand("/home/u/src")
	deadline := time.Now().Add(5 * time.Second)
	for tr.Entry("/home/u/src") == nil || !tr.Entry("/home/u/src").Loaded {
		tr.Drain()
		if time.Now().After(deadline) {
			t.Fatal("nested dir never loaded")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if e := tr.Entry("/home/u/src/main.go"); e == nil || tr.DepthOf(e) != 2 {
		t.Fatal("nested posix path/depth wrong")
	}
}

func TestRootSlashDepthOf(t *testing.T) {
	// Verify POSIX VFS Rel handles root "/" and trailing slashes.
	for _, tc := range []struct {
		name string
		fsys vfs.FS
	}{
		{"posix", vfs.Posix},
		{"sshfs", &vfs.SSHFS{}},
		{"memfs", vfs.NewMemFS()},
	} {
		rel, err := tc.fsys.Rel("/", "/ep01/audio")
		if err != nil || rel != "ep01/audio" {
			t.Fatalf("%s Rel(/, /ep01/audio) = (%q, %v), want (ep01/audio, nil)", tc.name, rel, err)
		}
		if rel, err := tc.fsys.Rel("/home/u/", "/home/u/src/main.go"); err != nil || rel != "src/main.go" {
			t.Fatalf("%s Rel(/home/u/, /home/u/src/main.go) = (%q, %v), want (src/main.go, nil)", tc.name, rel, err)
		}
		if rel, err := tc.fsys.Rel("/", "/"); err != nil || rel != "." {
			t.Fatalf("%s Rel(/, /) = (%q, %v), want (., nil)", tc.name, rel, err)
		}
	}

	fs := vfs.NewMemFS()
	fs.AddDir("/", vfs.Entry{Name: "ep01", Dir: true})
	fs.AddDir("/ep01", vfs.Entry{Name: "keyframes", Dir: true})
	fs.AddFile("/ep01/keyframes/EP01.mp4", "video")

	tr := NewFS(fs, "/")
	tr.Expand("/")
	drainUntil(t, tr, 2)
	tr.Expand("/ep01")
	drainUntil(t, tr, 3)
	tr.Expand("/ep01/keyframes")
	drainUntil(t, tr, 4)

	for _, tc := range []struct {
		path string
		want int
	}{
		{"/", 0},
		{"/ep01", 1},
		{"/ep01/keyframes", 2},
		{"/ep01/keyframes/EP01.mp4", 3},
	} {
		e := tr.Entry(tc.path)
		if e == nil {
			t.Fatalf("missing entry %s", tc.path)
		}
		if got := tr.DepthOf(e); got != tc.want {
			t.Fatalf("DepthOf(%s) = %d, want %d (entry.Depth=%d)", tc.path, got, tc.want, e.Depth)
		}
	}
}
