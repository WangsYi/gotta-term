package artifacts

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func TestChallenger_ConcurrentAnnotationsAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifacts.json")
	st := NewStore(path)
	art := st.Upsert("Concurrent Doc", KindMarkdown, "markdown", "s-1", `/repo`, "# Doc\nline1\nline2", "v1")

	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, n*2)
	annIDs := make(chan string, n)

	for i := 0; i < n; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			ann, err := st.AddAnnotation(art.ID, i+1, "", fmt.Sprintf("note-%d", i))
			if err != nil {
				errs <- err
				return
			}
			annIDs <- ann.ID
			if i%2 == 0 {
				if err := st.ResolveAnnotation(art.ID, ann.ID); err != nil {
					errs <- err
				}
			}
		}()
	}
	// Also run concurrent Upsert + Get + List while annotations are mutated.
	for i := 0; i < 4; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = st.Upsert("Concurrent Doc", KindMarkdown, "markdown", "s-1", `/repo`, fmt.Sprintf("# Doc v%d", i+2), "update")
			_, _ = st.Get(art.ID)
			_ = st.List(`/repo`)
		}()
	}
	wg.Wait()
	close(errs)
	close(annIDs)

	for err := range errs {
		t.Fatalf("concurrent annotation error: %v", err)
	}

	got, ok := st.Get(art.ID)
	if !ok {
		t.Fatal("artifact missing after concurrent updates")
	}
	if len(got.Annotations) != n {
		t.Errorf("in-memory annotations = %d, want %d", len(got.Annotations), n)
	}
	if got.UnresolvedCount() != n/2 {
		t.Errorf("in-memory unresolved = %d, want %d", got.UnresolvedCount(), n/2)
	}

	// Reload from disk to verify concurrent Save() did not overwrite newer state with older state!
	st2 := NewStore(path)
	reloaded, ok := st2.Get(art.ID)
	if !ok {
		t.Fatal("reloaded artifact missing")
	}
	if len(reloaded.Annotations) != n || len(reloaded.Versions) != 5 {
		t.Errorf("reloaded state lost updates due to Save() race: annotations=%d (want %d), versions=%d (want 5)",
			len(reloaded.Annotations), n, len(reloaded.Versions))
	}
}

func TestChallenger_ExportPathEdgeCasesAndCJK(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(filepath.Join(dir, "artifacts.json"))
	cjkBody := "# 设计文档\n\n中文内容与 emoji ✅"
	art := st.Upsert("设计文档 Spec", KindMarkdown, "markdown", "s-1", dir, cjkBody, "中文摘要")

	// 1. CJK directory and filename export succeeds and preserves UTF-8 content.
	cjkPath := filepath.Join(dir, "导出目录", "设计文档-最终版.md")
	if err := st.ExportToFile(art.ID, cjkPath); err != nil {
		t.Fatalf("ExportToFile CJK path: %v", err)
	}
	gotBytes, err := os.ReadFile(cjkPath)
	if err != nil || string(gotBytes) != cjkBody {
		t.Fatalf("CJK exported content = %q err=%v, want %q", string(gotBytes), err, cjkBody)
	}

	// 2. Empty / whitespace export path returns error.
	if err := st.ExportToFile(art.ID, "   "); err == nil {
		t.Errorf("expected error for blank export path")
	}

	// 3. Missing artifact returns error.
	if err := st.ExportToFile("art-missing", filepath.Join(dir, "out.md")); err == nil {
		t.Errorf("expected error for missing artifact")
	}

	// 4. Existing directory as dstPath fails cleanly.
	if err := st.ExportToFile(art.ID, dir); err == nil {
		t.Errorf("expected error exporting onto existing directory")
	}

	// 5. Windows invalid filename chars fail cleanly instead of panicking.
	if runtime.GOOS == "windows" {
		badName := filepath.Join(dir, "bad<name>:test|?.md")
		if err := st.ExportToFile(art.ID, badName); err == nil {
			t.Errorf("expected error for Windows invalid filename %q", badName)
		}
	}
}
