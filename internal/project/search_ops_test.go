package project

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gotta/internal/vfs"
)

func TestSearch_ModesGitignoreBinaryBuildDirsAndMaxResults(t *testing.T) {
	fsys := vfs.NewMemFS()
	root := "/proj"
	fsys.AddDir(root,
		vfs.Entry{Name: "src", Dir: true},
		vfs.Entry{Name: "bin", Dir: true},
		vfs.Entry{Name: "node_modules", Dir: true},
		vfs.Entry{Name: ".git", Dir: true},
		vfs.Entry{Name: "ignored_dir", Dir: true},
	)
	fsys.AddDir(root+"/src", vfs.Entry{Name: "nested", Dir: true})
	fsys.AddDir(root + "/src/nested")
	fsys.AddDir(root + "/bin")
	fsys.AddDir(root + "/node_modules")
	fsys.AddDir(root + "/.git")
	fsys.AddDir(root + "/ignored_dir")

	fsys.AddFile(root+"/.gitignore", "*.log\n!keep.log\nignored_dir/\n")
	fsys.AddFile(root+"/src/main.go", "package main\n// TODO: Alpha alpha\nfunc Hello() { println(\"你好 Alpha\") }\n")
	fsys.AddFile(root+"/src/main_test.go", "package main\n// alphaTest and alpha\n")
	fsys.AddFile(root+"/src/nested/.gitignore", "secret.txt\n")
	fsys.AddFile(root+"/src/nested/secret.txt", "alpha secret\n")
	fsys.AddFile(root+"/src/nested/visible.cs", "class AlphaService { /* ALPHA */ }\n")
	fsys.AddFile(root+"/debug.log", "alpha in ignored log\n")
	fsys.AddFile(root+"/keep.log", "alpha in negated keep log\n")
	fsys.AddFile(root+"/ignored_dir/file.txt", "alpha in ignored dir\n")
	fsys.AddFile(root+"/bin/out.txt", "alpha in build dir\n")
	fsys.AddFile(root+"/node_modules/pkg.js", "alpha in node_modules\n")
	fsys.AddFile(root+"/.git/config", "alpha in .git\n")
	fsys.AddFile(root+"/src/blob.dat", "alpha\x00binary\x00payload")
	fsys.AddFile(root+"/src/logo.png", "alpha fake png")

	// 1. Default plain case-insensitive search respects .gitignore, nested .gitignore, binary skip, and build dir skip.
	res, err := Search(context.Background(), fsys, root, SearchOptions{Query: "alpha"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	gotFiles := map[string]FileMatch{}
	for _, fm := range res.Files {
		gotFiles[fm.RelPath] = fm
	}
	for _, shouldSkip := range []string{
		"debug.log",
		"ignored_dir/file.txt",
		"src/nested/secret.txt",
		"bin/out.txt",
		"node_modules/pkg.js",
		".git/config",
		"src/blob.dat",
		"src/logo.png",
	} {
		if _, found := gotFiles[shouldSkip]; found {
			t.Errorf("expected %s to be skipped, but found matches", shouldSkip)
		}
	}
	if _, ok := gotFiles["keep.log"]; !ok {
		t.Errorf("expected negated !keep.log to be searched, got files %v", gotFiles)
	}

	// Verify exact 1-based line and UTF-8 rune column on src/main.go.
	mainFM, ok := gotFiles["src/main.go"]
	if !ok {
		t.Fatalf("expected matches in src/main.go")
	}
	if len(mainFM.Matches) != 3 {
		t.Fatalf("expected 3 matches in src/main.go, got %+v", mainFM.Matches)
	}
	// Line 2: "// TODO: Alpha alpha" -> "Alpha" at col 10..15, "alpha" at col 16..21.
	if mainFM.Matches[0].Line != 2 || mainFM.Matches[0].Col != 10 || mainFM.Matches[0].EndCol != 15 {
		t.Errorf("unexpected first match span: %+v", mainFM.Matches[0])
	}
	if mainFM.Matches[1].Line != 2 || mainFM.Matches[1].Col != 16 || mainFM.Matches[1].EndCol != 21 {
		t.Errorf("unexpected second match span: %+v", mainFM.Matches[1])
	}
	// Line 3 has multi-byte UTF-8 "你好 " before "Alpha": verify rune column matches []rune slice!
	m3 := mainFM.Matches[2]
	runes := []rune(m3.LineText)
	if gotSub := string(runes[m3.Col-1 : m3.EndCol-1]); gotSub != "Alpha" {
		t.Errorf("UTF-8 rune column mismatch: slice=%q match=%+v", gotSub, m3)
	}

	// 2. Case-sensitive search.
	csRes, err := Search(context.Background(), fsys, root, SearchOptions{
		Query:         "ALPHA",
		CaseSensitive: true,
	})
	if err != nil {
		t.Fatalf("case-sensitive Search: %v", err)
	}
	if csRes.TotalMatches != 1 || len(csRes.Files) != 1 || csRes.Files[0].RelPath != "src/nested/visible.cs" {
		t.Errorf("expected only visible.cs to match uppercase ALPHA, got %+v", csRes)
	}

	// 3. WholeWord search skips "alphaTest" but matches "alpha".
	wwRes, err := Search(context.Background(), fsys, root, SearchOptions{
		Query:     "alpha",
		WholeWord: true,
		Include:   []string{"*_test.go"},
	})
	if err != nil {
		t.Fatalf("whole-word Search: %v", err)
	}
	if wwRes.TotalMatches != 1 {
		t.Errorf("expected 1 whole-word match in main_test.go, got %+v", wwRes)
	}

	// 4. Regex search + Include/Exclude globs.
	reRes, err := Search(context.Background(), fsys, root, SearchOptions{
		Query:   `Alpha[A-Za-z]+`,
		Regex:   true,
		Include: []string{"src/**/*.cs", "*.go"},
		Exclude: []string{"*_test.go"},
	})
	if err != nil {
		t.Fatalf("regex Search: %v", err)
	}
	if reRes.TotalMatches != 1 || reRes.Files[0].RelPath != "src/nested/visible.cs" {
		t.Errorf("unexpected regex+glob result: %+v", reRes)
	}

	// Invalid regex returns error.
	if _, err := Search(context.Background(), fsys, root, SearchOptions{Query: "[unclosed", Regex: true}); err == nil {
		t.Errorf("expected error for invalid regex")
	}

	// 5. MaxResults cap sets Truncated accurately.
	capped, err := Search(context.Background(), fsys, root, SearchOptions{
		Query:      "alpha",
		MaxResults: 2,
		Workers:    2,
	})
	if err != nil {
		t.Fatalf("capped Search: %v", err)
	}
	if capped.TotalMatches != 2 || !capped.Truncated {
		t.Errorf("expected TotalMatches=2 and Truncated=true, got total=%d truncated=%v", capped.TotalMatches, capped.Truncated)
	}

	// 6. SkipGitIgnore includes debug.log and ignored_dir.
	noIG, err := Search(context.Background(), fsys, root, SearchOptions{
		Query:         "alpha",
		SkipGitIgnore: true,
	})
	if err != nil {
		t.Fatalf("SkipGitIgnore Search: %v", err)
	}
	foundDebug := false
	for _, fm := range noIG.Files {
		if fm.RelPath == "debug.log" {
			foundDebug = true
		}
	}
	if !foundDebug {
		t.Errorf("expected debug.log when SkipGitIgnore=true")
	}

	// 7. Cancelled context returns context.Canceled.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Search(ctx, fsys, root, SearchOptions{Query: "alpha"}); !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled, got %v", err)
	}
}

func TestSearch_LocalTempDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*.tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg", "hello.go"), []byte("package pkg\nconst Greeting = \"Hello Gotta\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pkg", "skip.tmp"), []byte("Hello Gotta\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Search(context.Background(), vfs.Local, dir, SearchOptions{Query: "Gotta"})
	if err != nil {
		t.Fatalf("local Search: %v", err)
	}
	if res.TotalMatches != 1 || res.Truncated || len(res.Files) != 1 || res.Files[0].RelPath != "pkg/hello.go" {
		t.Fatalf("unexpected local Search result: %+v", res)
	}
}

func TestValidateName(t *testing.T) {
	valid := []string{"main.go", ".gitignore", ".env", "My File (1).cs", "README"}
	for _, name := range valid {
		if err := ValidateName(name); err != nil {
			t.Errorf("expected %q valid, got %v", name, err)
		}
	}

	invalid := []string{
		"", "   ", ".", "..", "a/b", `a\b`, "bad:name", "bad*name", "bad?name",
		`bad"name`, "bad<name>", "bad|name", "trail.", "trail ", "CON", "con.txt", "NUL", "COM1", "LPT9.log", "a\x00b", "a\nb",
	}
	for _, name := range invalid {
		if err := ValidateName(name); !errors.Is(err, ErrInvalidName) {
			t.Errorf("expected ErrInvalidName for %q, got %v", name, err)
		}
	}
}

func TestOps_PathTraversalGuards(t *testing.T) {
	fsys := vfs.NewMemFS()
	root := "/proj"
	fsys.AddDir(root)

	badPaths := []string{
		"../outside.txt",
		"sub/../../outside.txt",
		`sub\..\..\outside.txt`,
		"/etc/passwd",
		`\Windows\System32`,
		`C:\Windows\win.ini`,
		"ok\x00evil.txt",
	}
	for _, p := range badPaths {
		if _, err := CreateFile(fsys, root, p, []byte("x")); !errors.Is(err, ErrPathTraversal) {
			t.Errorf("CreateFile(%q): expected ErrPathTraversal, got %v", p, err)
		}
		if err := Delete(fsys, root, p); !errors.Is(err, ErrPathTraversal) {
			t.Errorf("Delete(%q): expected ErrPathTraversal, got %v", p, err)
		}
	}

	// Refuses deleting, renaming, or duplicating root itself.
	if err := Delete(fsys, root, "."); !errors.Is(err, ErrPathTraversal) {
		t.Errorf("Delete root: expected ErrPathTraversal, got %v", err)
	}
	if _, err := Rename(fsys, root, ".", "other"); !errors.Is(err, ErrPathTraversal) {
		t.Errorf("Rename root: expected ErrPathTraversal, got %v", err)
	}
	if _, err := Duplicate(fsys, root, "."); !errors.Is(err, ErrPathTraversal) {
		t.Errorf("Duplicate root: expected ErrPathTraversal, got %v", err)
	}
}

func TestOps_CRUD_LocalTempDir(t *testing.T) {
	root := t.TempDir()

	// CreateDir & CreateFile.
	if _, err := CreateDir(vfs.Local, root, "src/pkg"); err != nil {
		t.Fatalf("CreateDir: %v", err)
	}
	if _, err := CreateDir(vfs.Local, root, "src/pkg"); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate CreateDir: expected ErrAlreadyExists, got %v", err)
	}

	fPath, err := CreateFile(vfs.Local, root, "src/pkg/app.go", []byte("package pkg\n"))
	if err != nil {
		t.Fatalf("CreateFile: %v", err)
	}
	if _, err := CreateFile(vfs.Local, root, "src/pkg/app.go", []byte("dup")); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate CreateFile: expected ErrAlreadyExists, got %v", err)
	}
	if b, err := os.ReadFile(fPath); err != nil || string(b) != "package pkg\n" {
		t.Fatalf("unexpected file contents: %q (%v)", string(b), err)
	}

	// Duplicate file twice to test copy / copy 2 naming.
	dup1, err := Duplicate(vfs.Local, root, "src/pkg/app.go")
	if err != nil {
		t.Fatalf("Duplicate 1: %v", err)
	}
	if filepath.Base(dup1) != "app copy.go" {
		t.Errorf("expected app copy.go, got %q", filepath.Base(dup1))
	}
	dup2, err := Duplicate(vfs.Local, root, "src/pkg/app.go")
	if err != nil {
		t.Fatalf("Duplicate 2: %v", err)
	}
	if filepath.Base(dup2) != "app copy 2.go" {
		t.Errorf("expected app copy 2.go, got %q", filepath.Base(dup2))
	}

	// Duplicate dotfile preserves name properly.
	if _, err := CreateFile(vfs.Local, root, ".env", []byte("A=1\n")); err != nil {
		t.Fatal(err)
	}
	envDup, err := Duplicate(vfs.Local, root, ".env")
	if err != nil {
		t.Fatalf("Duplicate .env: %v", err)
	}
	if filepath.Base(envDup) != ".env copy" {
		t.Errorf("expected '.env copy', got %q", filepath.Base(envDup))
	}

	// Duplicate directory recursively (including nested subdirectory).
	if _, err := CreateFile(vfs.Local, root, "src/pkg/sub/nested.txt", []byte("deep\n")); err != nil {
		t.Fatal(err)
	}
	dirDup, err := Duplicate(vfs.Local, root, "src/pkg")
	if err != nil {
		t.Fatalf("Duplicate dir: %v", err)
	}
	if filepath.Base(dirDup) != "pkg copy" {
		t.Errorf("expected 'pkg copy', got %q", filepath.Base(dirDup))
	}
	if _, err := os.Stat(filepath.Join(dirDup, "app.go")); err != nil {
		t.Errorf("expected app.go inside duplicated directory: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(dirDup, "sub", "nested.txt")); err != nil || string(b) != "deep\n" {
		t.Errorf("expected nested.txt copied recursively, got %q (%v)", string(b), err)
	}

	// Rename (move across directories).
	moved, err := Rename(vfs.Local, root, "src/pkg/app.go", "internal/main.go")
	if err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if !strings.HasSuffix(filepath.ToSlash(moved), "/internal/main.go") {
		t.Errorf("unexpected moved path: %q", moved)
	}
	if _, err := os.Stat(fPath); !os.IsNotExist(err) {
		t.Errorf("old file should no longer exist")
	}

	// Delete file and directory.
	if err := Delete(vfs.Local, root, "internal/main.go"); err != nil {
		t.Fatalf("Delete file: %v", err)
	}
	if err := Delete(vfs.Local, root, "internal/main.go"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete missing: expected ErrNotFound, got %v", err)
	}
	if err := Delete(vfs.Local, root, "src"); err != nil {
		t.Fatalf("Delete dir: %v", err)
	}
}

func TestOps_CRUD_MemFS(t *testing.T) {
	fsys := vfs.NewMemFS()
	root := "/remote/app"
	fsys.AddDir(root)

	created, err := CreateFile(fsys, root, "hello.txt", []byte("hi remote"))
	if err != nil {
		t.Fatalf("MemFS CreateFile: %v", err)
	}
	if created != "/remote/app/hello.txt" {
		t.Fatalf("unexpected path: %q", created)
	}
	dup, err := Duplicate(fsys, root, "hello.txt")
	if err != nil {
		t.Fatalf("MemFS Duplicate: %v", err)
	}
	if dup != "/remote/app/hello copy.txt" {
		t.Errorf("unexpected dup path: %q", dup)
	}
	renamed, err := Rename(fsys, root, "hello copy.txt", "greeting.txt")
	if err != nil {
		t.Fatalf("MemFS Rename: %v", err)
	}
	if renamed != "/remote/app/greeting.txt" {
		t.Errorf("unexpected rename path: %q", renamed)
	}
	if b, err := fsys.Read(renamed); err != nil || string(b) != "hi remote" {
		t.Errorf("unexpected content after rename: %q (%v)", string(b), err)
	}
	if err := Delete(fsys, root, "greeting.txt"); err != nil {
		t.Fatalf("MemFS Delete: %v", err)
	}
	if _, err := fsys.Stat(renamed); err == nil {
		t.Errorf("expected greeting.txt deleted")
	}
}
