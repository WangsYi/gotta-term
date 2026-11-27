package complete

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPathComplete(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "my dir"), 0o755)
	os.WriteFile(filepath.Join(dir, "my file.txt"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "other.go"), nil, 0o644)

	r := Complete("cd my", 5, dir)
	if r == nil {
		t.Fatal("no result")
	}
	if r.Start != 3 {
		t.Fatalf("start %d", r.Start)
	}
	var texts []string
	for _, it := range r.Items {
		texts = append(texts, it.Text)
	}
	wantDir := "'my dir" + string(filepath.Separator) + "'"
	if !contains(texts, wantDir) && !contains(texts, "'my dir/'") {
		t.Fatalf("want quoted 'my dir' dir completion, got %v", texts)
	}
	if !contains(texts, "'my file.txt'") {
		t.Fatalf("want quoted file, got %v", texts)
	}

	// Subdirectory token keeps the dir prefix.
	r = Complete("echo o", 6, dir)
	if !containsFunc(r.Items, "other.go") {
		t.Fatalf("frag completion wrong: %+v", r.Items)
	}
	// A quoted token completes a dir containing a space.
	r = Complete("cat 'my", 7, dir)
	if len(r.Items) != 2 {
		t.Fatalf("want 2 path items for quoted token, got %+v", r.Items)
	}
}

func TestCommandComplete(t *testing.T) {
	// First word completes commands from PATH.
	probe := "go"
	r := Complete(probe, len(probe), ".")
	found := false
	for _, it := range r.Items {
		if strings.HasPrefix(strings.ToLower(it.Text), "go") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no PATH command completions for %q", probe)
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func containsFunc(items []Item, frag string) bool {
	for _, it := range items {
		if strings.Contains(it.Text, frag) {
			return true
		}
	}
	return false
}
