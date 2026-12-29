package filetree

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mkfile := func(rel, body string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mkfile("src/main.go", "package main\n")
	mkfile("src/util.go", "package main\n")
	mkfile("node_modules/x/index.js", "x\n")
	mkfile("build.log", "log\n")
	mkfile(".hidden", "h\n")
	mkfile(".gitignore", "node_modules/\n*.log\n")
	return dir
}

func waitLoaded(t *testing.T, tr *Tree, path string) *Entry {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tr.Drain()
		if e := tr.Entry(path); e != nil && e.Loaded {
			return e
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s never loaded", path)
	return nil
}

func TestLazyLoadAndIgnore(t *testing.T) {
	dir := fixture(t)
	tr := New(dir)
	tr.ShowHidden = true
	tr.Expand(dir)
	e := waitLoaded(t, tr, dir)
	var names = map[string]*Entry{}
	for _, k := range e.Children {
		names[k.Name] = k
	}
	if names["src"] == nil || !names["src"].Dir {
		t.Fatal("src missing")
	}
	if names["node_modules"] == nil || !names["node_modules"].Ignored {
		t.Fatal("node_modules should be ignored")
	}
	if names["build.log"] == nil || !names["build.log"].Ignored {
		t.Fatal("build.log should match *.log")
	}
	// dirs come before files
	first := e.Children[0]
	if !first.Dir {
		t.Fatalf("dirs should sort first, got %s", first.Name)
	}
	// nested expand
	tr.Expand(names["src"].Path)
	s := waitLoaded(t, tr, names["src"].Path)
	if len(s.Children) != 2 {
		t.Fatalf("src children = %d", len(s.Children))
	}
}

func TestHiddenFilter(t *testing.T) {
	dir := fixture(t)
	tr := New(dir)
	tr.ShowHidden = false
	tr.Expand(dir)
	e := waitLoaded(t, tr, dir)
	for _, k := range e.Children {
		if k.Name == ".hidden" || k.Name == ".gitignore" {
			t.Fatalf("hidden %s shown with ShowHidden=false", k.Name)
		}
	}
}

func TestCollapse(t *testing.T) {
	dir := fixture(t)
	tr := New(dir)
	tr.ShowHidden = true
	tr.Expand(dir)
	waitLoaded(t, tr, dir)
	src := tr.Entry(filepath.Join(dir, "src"))
	tr.Expand(src.Path)
	waitLoaded(t, tr, src.Path)
	tr.Collapse(dir)
	if e := tr.Entry(dir); e.Loaded {
		t.Fatal("collapse left root loaded")
	}
	if tr.Entry(filepath.Join(dir, "src", "main.go")) != nil {
		t.Fatal("collapsed children still indexed")
	}
}

func TestVisibleOrder(t *testing.T) {
	dir := fixture(t)
	tr := New(dir)
	tr.ShowHidden = true
	tr.Expand(dir)
	waitLoaded(t, tr, dir)
	src := tr.Entry(filepath.Join(dir, "src"))
	tr.Expand(src.Path)
	waitLoaded(t, tr, src.Path)
	vis := tr.Visible()
	// main.go appears right after src in the flattened view
	for i, e := range vis {
		if e.Path == src.Path {
			if i+1 >= len(vis) || vis[i+1].Name != "main.go" {
				t.Fatalf("flat order broken: %v", names(vis))
			}
			return
		}
	}
	t.Fatal("src not in visible list")
}

func names(es []*Entry) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Name)
	}
	return out
}

func TestMatcherAnchored(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("/root.txt\nsub\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "root.txt"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	os.MkdirAll(filepath.Join(dir, "deep", "sub"), 0o755)
	os.WriteFile(filepath.Join(dir, "deep", "sub", "a.txt"), []byte("x"), 0o644)
	m := LoadIgnores(dir)
	if !m.Match(filepath.Join(dir, "root.txt"), false) {
		t.Fatal("anchored /root.txt not ignored")
	}
	if !m.Match(filepath.Join(dir, "sub"), true) {
		t.Fatal("unanchored dir 'sub' not ignored")
	}
	if m.Match(filepath.Join(dir, "deep", "sub"), true) == false {
		// 'sub' pattern is unanchored: it matches at any depth
	}
	if !m.Match(filepath.Join(dir, "deep", "sub"), true) {
		t.Fatal("unanchored 'sub' should ignore deep/sub")
	}
}

func TestTreeCollapseCancelsInFlightExpand(t *testing.T) {
	dir := fixture(t)
	tr := New(dir)
	tr.ShowHidden = true
	tr.Expand(dir)
	waitLoaded(t, tr, dir)
	src := tr.Entry(filepath.Join(dir, "src"))
	// Enqueue Expand and immediately Collapse before Drain runs.
	tr.Expand(src.Path)
	tr.Collapse(src.Path)
	time.Sleep(50 * time.Millisecond)
	tr.Drain()
	if e := tr.Entry(src.Path); e == nil || e.Loaded {
		t.Fatalf("stale in-flight Expand re-expanded collapsed folder: %+v", e)
	}
}

func TestTreeCollapseAll(t *testing.T) {
	dir := fixture(t)
	tr := New(dir)
	tr.ShowHidden = true
	tr.Expand(dir)
	waitLoaded(t, tr, dir)
	src := tr.Entry(filepath.Join(dir, "src"))
	nm := tr.Entry(filepath.Join(dir, "node_modules"))
	tr.Expand(src.Path)
	tr.Expand(nm.Path)
	waitLoaded(t, tr, src.Path)
	waitLoaded(t, tr, nm.Path)
	tr.CollapseAll()
	if !tr.Entry(dir).Loaded {
		t.Fatal("CollapseAll should keep Root loaded")
	}
	if tr.Entry(src.Path).Loaded || tr.Entry(nm.Path).Loaded {
		t.Fatal("CollapseAll left child directories expanded")
	}
}
