package editorpane

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

func TestCSVDetectAndParse(t *testing.T) {
	if !isCSV("data.csv") || !isCSV("REPORT.TSV") || isCSV("notes.md") {
		t.Fatal("isCSV mismatch")
	}
	if got := detectCSVDelimiter("a.tsv", "x,y,z\n1,2,3"); got != '\t' {
		t.Fatalf("tsv delim = %q, want tab", got)
	}
	if got := detectCSVDelimiter("a.csv", "name;age;city\nAlice;30;NY"); got != ';' {
		t.Fatalf("semicolon delim = %q, want ';'", got)
	}
	if got := detectCSVDelimiter("a.csv", "\"a;b\",c,d\n1,2,3"); got != ',' {
		t.Fatalf("quoted semicolon should still detect comma, got %q", got)
	}

	raw := "\xef\xbb\xbfname,score,note\nAlice,10,\"hello, \"\"world\"\"\"\nBob,2,\"line1\nline2\"\n"
	doc := parseCSVDoc("scores.csv", raw)
	if len(doc.headers) != 3 || doc.headers[0] != "name" {
		t.Fatalf("headers = %v", doc.headers)
	}
	if len(doc.rows) != 2 {
		t.Fatalf("rows len = %d, want 2", len(doc.rows))
	}
	if doc.rows[0][2] != "hello, \"world\"" {
		t.Fatalf("quoted cell = %q", doc.rows[0][2])
	}
	if doc.rows[1][2] != "line1\nline2" {
		t.Fatalf("multiline cell = %q", doc.rows[1][2])
	}
}

func TestCSVTablePreviewEditSortFilterAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "items.csv")
	initial := "name,price,qty\nApple,10,5\nBanana,2,12\nCherry,100,1\n"
	if err := os.WriteFile(path, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	ep := New(theme.Dark)
	if err := ep.OpenFile(path, 0, 0); err != nil {
		t.Fatal(err)
	}
	f := ep.Active()
	if !f.Preview {
		t.Fatal("expected CSV file to default to table preview mode")
	}

	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 960, 560)
	tt.Frame()
	for _, want := range []string{"name", "price", "qty", "Apple", "Banana", "Cherry"} {
		if !tt.HasText(want) {
			t.Fatalf("CSV table missing %q: texts=%v", want, tt.Texts())
		}
	}

	// Verify numeric sorting on price column: 2, 10, 100.
	d := f.CSV
	d.sort = ui.SortOrder{Column: "c1", Descending: false}
	d.rebuildView()
	if got := d.rows[d.viewIdx[0]][0]; got != "Banana" {
		t.Fatalf("numeric sort asc row 0 = %q, want Banana", got)
	}
	if got := d.rows[d.viewIdx[2]][0]; got != "Cherry" {
		t.Fatalf("numeric sort asc row 2 = %q, want Cherry", got)
	}

	// Filter rows.
	d.filter = "app"
	d.rebuildView()
	if len(d.viewIdx) != 1 || d.rows[d.viewIdx[0]][0] != "Apple" {
		t.Fatalf("filter 'app' got viewIdx=%v", d.viewIdx)
	}
	d.filter = ""
	d.sort = ui.SortOrder{}
	d.rebuildView()

	// Edit a cell -> marks buffer dirty and syncs to source text.
	d.startEdit(0, 1)
	d.editBuf = "15"
	d.commitEdit(f)
	if !f.Dirty() {
		t.Fatal("expected f.Dirty() after editing CSV cell")
	}
	if !strings.Contains(f.Buf.String(), "Apple,15,5") {
		t.Fatalf("buffer missing edited cell:\n%s", f.Buf.String())
	}

	// Add row, duplicate row, add col, rename col, delete col, delete row.
	d.addRow(f, -1)
	if len(d.rows) != 4 {
		t.Fatalf("addRow len=%d, want 4", len(d.rows))
	}
	d.duplicateRow(f, 0)
	if len(d.rows) != 5 {
		t.Fatalf("duplicateRow len=%d, want 5", len(d.rows))
	}
	d.addCol(f, -1)
	if len(d.headers) != 4 {
		t.Fatalf("addCol headers=%v", d.headers)
	}
	d.renameCol(f, 3, "note")
	if d.headers[3] != "note" {
		t.Fatalf("renameCol headers=%v", d.headers)
	}
	d.deleteCol(f, 3)
	if len(d.headers) != 3 {
		t.Fatalf("deleteCol headers=%v", d.headers)
	}
	d.deleteRow(f, 4)
	if len(d.rows) != 4 {
		t.Fatalf("deleteRow len=%d, want 4", len(d.rows))
	}

	// Toggle Source via top-right icon button without losing edits.
	srcRect, ok := tt.Find(i18n.T("gotta.editor.source"))
	if !ok || srcRect.Y > 80 {
		t.Fatalf("expected top-right source toggle for CSV, got ok=%v rect=%+v", ok, srcRect)
	}
	tt.ClickAt(srcRect.X+srcRect.W/2, srcRect.Y+srcRect.H/2)
	tt.Frame()
	if f.Preview {
		t.Fatal("expected CSV to switch to Source mode")
	}
	if !strings.Contains(f.Buf.String(), "Apple,15,5") {
		t.Fatal("source buffer lost CSV edit after toggle")
	}
}

func TestCSVStreamingLargeFileTablePreview(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("id,name,score\n")
	for i := 0; i < 400; i++ {
		sb.WriteString("1,Alice,99.5\n")
	}
	m := &vfs.MemFS{
		Files: map[string][]byte{"/huge.csv": []byte(sb.String())},
		Dirs:  map[string][]vfs.Entry{},
		Mtime: map[string]time.Time{},
	}
	ep := New(theme.Dark)
	ep.SetLargeFileLimit(1024) // force streaming less mode on this CSV
	if err := ep.OpenFileFS(m, "/huge.csv", 0, 0); err != nil {
		t.Fatal(err)
	}
	waitPaneOpen(t, ep)
	f := ep.Active()
	if f.Kind != fileLog || !f.Preview {
		t.Fatalf("expected large CSV to open as fileLog with Preview=true, got kind=%v preview=%v", f.Kind, f.Preview)
	}
	waitLog(t, f.Log, func() bool { return len(f.Log.lines) > 10 }, "large CSV load")

	tt := ui.NewTester(func(c *ui.Context) { ep.View(c) }, 960, 560)
	tt.Frame()
	for _, want := range []string{"id", "name", "score", "Alice", "99.5"} {
		if !tt.HasText(want) {
			t.Fatalf("streaming CSV table missing %q: %v", want, tt.Texts())
		}
	}
}
