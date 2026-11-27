package history

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	h, err := OpenAt(path)
	if err != nil {
		t.Fatal(err)
	}
	h.Add(Entry{Command: "git status", Cwd: "/a", ExitCode: 0, Time: time.Now()})
	h.Add(Entry{Command: "git status", Cwd: "/a", ExitCode: 0, Time: time.Now()}) // consecutive dup
	h.Add(Entry{Command: "go build ./...", Cwd: "/a", ExitCode: 0, Time: time.Now()})
	h.Add(Entry{Command: "git status", Cwd: "/b", ExitCode: 0, Time: time.Now()})

	if n := len(h.Entries()); n != 3 {
		t.Fatalf("entries %d, want 3", n)
	}

	// Persisted and reloaded.
	h2, err := OpenAt(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(h2.Entries()); n != 3 {
		t.Fatalf("reloaded %d, want 3", n)
	}

	// Prefix suggestion: newest first.
	if e, ok := h2.Suggest("git"); !ok || e.Cwd != "/b" {
		t.Fatalf("suggest got %+v ok=%v", e, ok)
	}
	if _, ok := h2.Suggest(""); ok {
		t.Fatal("empty prefix suggested")
	}

	// Search: substring, newest first, deduped.
	r := h2.Search("git")
	if len(r) != 1 || r[0].Cwd != "/b" {
		t.Fatalf("search got %+v", r)
	}
	if len(h2.Search("build")) != 1 {
		t.Fatal("search missed substring")
	}
	if len(h2.Search("nomatch")) != 0 {
		t.Fatal("search matched nothing-query")
	}
}

func TestCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	f, _ := os.Create(path)
	for i := 0; i < 10050; i++ {
		f.WriteString(`{"cmd":"c` + itoa(i) + `","exit":0}` + "\n")
	}
	f.Close()
	h2, _ := OpenAt(path)
	if n := len(h2.Entries()); n != 10050 {
		t.Fatalf("load %d", n)
	}
	h2.Add(Entry{Command: "latest", ExitCode: 0, Time: time.Now()})
	es := h2.Entries()
	if len(es) != 10000 || es[len(es)-1].Command != "latest" {
		t.Fatalf("cap broken: %d", len(es))
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [8]byte
	n := 0
	for i > 0 {
		b[n] = byte('0' + i%10)
		i /= 10
		n++
	}
	out := make([]byte, n)
	for j := 0; j < n; j++ {
		out[j] = b[n-1-j]
	}
	return string(out)
}
