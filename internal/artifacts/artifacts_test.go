package artifacts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArtifactsLifecycleAndPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "artifacts.json")
	st := NewStore(path)

	a1 := st.Upsert("Auth Design", KindMarkdown, "", "sess-1", `/repo/app`, "# Auth v1\nInitial draft.", "Initial draft")
	if a1.ID == "" || len(a1.Versions) != 1 || a1.Versions[0].Num != 1 {
		t.Fatalf("unexpected v1 artifact: %+v", a1)
	}

	// Upsert same title+kind+project appends version 2.
	a2 := st.Upsert("Auth Design", KindMarkdown, "", "sess-1", `/repo/app`, "# Auth v2\nAdded JWT rotation.", "JWT rotation")
	if a2.ID != a1.ID {
		t.Fatalf("expected same ID on upsert: got %q want %q", a2.ID, a1.ID)
	}
	if len(a2.Versions) != 2 || a2.Versions[1].Num != 2 {
		t.Fatalf("expected 2 versions, got %+v", a2.Versions)
	}

	// Separate project directory stays filtered properly.
	_ = st.Upsert("Other Spec", KindHTML, "html", "sess-2", `/repo/other`, "<h1>Hi</h1>", "init")
	if got := st.List(`/repo/app`); len(got) != 1 || got[0].ID != a1.ID {
		t.Fatalf("List(/repo/app) = %+v", got)
	}
	if got := st.List(""); len(got) != 2 {
		t.Fatalf("List(all) = %d, want 2", len(got))
	}

	// Annotations + FormatFeedbackPrompt + Resolve.
	ann1, err := st.AddAnnotation(a1.ID, 12, "JWT rotation", "Use asymmetric Ed25519 keys.")
	if err != nil {
		t.Fatalf("AddAnnotation 1: %v", err)
	}
	ann2, err := st.AddAnnotation(a1.ID, 25, "", "Document refresh TTL.")
	if err != nil {
		t.Fatalf("AddAnnotation 2: %v", err)
	}

	prompt := st.FormatFeedbackPrompt(a1.ID)
	if !strings.Contains(prompt, "Line 12") || !strings.Contains(prompt, "Ed25519") || !strings.Contains(prompt, "Document refresh TTL.") {
		t.Fatalf("unexpected feedback prompt:\n%s", prompt)
	}

	if err := st.ResolveAnnotation(a1.ID, ann1.ID); err != nil {
		t.Fatalf("ResolveAnnotation: %v", err)
	}
	promptAfter := st.FormatFeedbackPrompt(a1.ID)
	if strings.Contains(promptAfter, "Ed25519") || !strings.Contains(promptAfter, "Document refresh TTL.") {
		t.Fatalf("resolved annotation leaked into prompt:\n%s", promptAfter)
	}

	// Export latest version content.
	exportPath := filepath.Join(dir, "out", "auth.md")
	if err := st.ExportToFile(a1.ID, exportPath); err != nil {
		t.Fatalf("ExportToFile: %v", err)
	}
	data, err := os.ReadFile(exportPath)
	if err != nil || string(data) != "# Auth v2\nAdded JWT rotation." {
		t.Fatalf("exported content = %q err=%v", string(data), err)
	}

	// Reload from disk and verify persistence + sequence advancement.
	st2 := NewStore(path)
	got, ok := st2.Get(a1.ID)
	if !ok || len(got.Versions) != 2 || len(got.Annotations) != 2 {
		t.Fatalf("reloaded artifact mismatch: ok=%v art=%+v", ok, got)
	}
	if !got.Annotations[0].Resolved || got.Annotations[1].ID != ann2.ID {
		t.Fatalf("reloaded annotations mismatch: %+v", got.Annotations)
	}

	// Delete removes artifact and persists.
	if err := st2.Delete(a1.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := st2.Get(a1.ID); ok {
		t.Fatalf("deleted artifact still present")
	}
	st3 := NewStore(path)
	if len(st3.List("")) != 1 {
		t.Fatalf("expected 1 artifact after reload delete, got %d", len(st3.List("")))
	}
}
