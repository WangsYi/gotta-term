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
