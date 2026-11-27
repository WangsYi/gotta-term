package editorpane

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	_ "github.com/egoist/mygo/locales/zh-Hans"

	"gotta/internal/i18n"
)

// The editor's context menu ends with Format document for formattable
// types, choosing it reindents the buffer as one undo step; and under
// zh-CN — with MYGO_LOCALE standing in for the app's locale — both our
// item and the engine's own commands come out in Chinese.
func TestEditorContextMenuFormat(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.json")
	os.WriteFile(p, []byte(`{"b":[1,2],"a":{"x":1}}`), 0o644)
	ep := New(nil)
	if err := ep.OpenFile(p, 0, 0); err != nil {
		t.Fatal(err)
	}
	prev := i18n.Current()
	i18n.Set(i18n.LangZH)
	t.Cleanup(func() { i18n.Set(prev) })
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)
	tt.SetLocale("zh-Hans") // the tester's engine locale, as App.SetLocale's
	tt.Frame()
	tt.RightClickAt(400, 250)
	labels := tt.Menu()
	if !slices.Contains(labels, "格式化文档") {
		t.Fatalf("menu %q lacks the format item", labels)
	}
	for _, want := range []string{"剪切", "复制", "粘贴"} {
		if !slices.Contains(labels, want) {
			t.Fatalf("engine menu not localized: %q lacks %q", labels, want)
		}
	}
	if err := tt.ChooseMenuItem("格式化文档"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := ep.Active().Buf.String(); !strings.Contains(got, "\n  \"b\": [") {
		t.Fatalf("format did not apply: %q", got)
	}
}

// Formats the menu doesn't offer on unsupported types.
func TestEditorContextMenuNoFormat(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")
	os.WriteFile(p, []byte("plain text\n"), 0o644)
	ep := New(nil)
	if err := ep.OpenFile(p, 0, 0); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 900, 500)
	tt.Frame()
	tt.RightClickAt(400, 250)
	labels := tt.Menu()
	if slices.Contains(labels, "Format document") || slices.Contains(labels, "格式化文档") {
		t.Fatalf("format offered for txt: %q", labels)
	}
	if labels[len(labels)-1] == "-" {
		t.Fatalf("menu ends on a stray separator: %q", labels)
	}
}
