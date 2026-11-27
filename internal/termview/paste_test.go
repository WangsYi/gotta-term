package termview

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/theme"
	"gotta/internal/vfs"

	"path/filepath"
)

func transferData(descriptor []byte) transfer.Data {
	return transfer.New(transfer.NewItem(transfer.Bytes("FileGroupDescriptorW", descriptor)))
}

func newBarePane(t *testing.T) *Pane {
	p, err := NewOn(&session.Session{}, theme.Dark)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func stubClip(t *testing.T, paths []string, files []clipFile) {
	t.Helper()
	old := clipRead
	clipRead = func() ([]string, []clipFile) { return paths, files }
	t.Cleanup(func() { clipRead = old })
}

// Copied files paste as shell-quoted paths, not their contents.
func TestPasteFilePaths(t *testing.T) {
	p := newBarePane(t)
	stubClip(t, []string{`C:\dir with space\a.txt`, `D:\b.png`}, nil)
	p.Paste()
	want := `'C:\dir with space\a.txt' 'D:\b.png'`
	if got := p.ed.Buffer.String(); got != want {
		t.Fatalf("pasted %q, want %q", got, want)
	}
}

// A copied image materializes to a temp file and pastes its path.
func TestPasteImage(t *testing.T) {
	p := newBarePane(t)
	png := []byte{0x89, 'P', 'N', 'G', 1, 2, 3}
	stubClip(t, nil, []clipFile{{name: "shot.png", data: png}})
	p.Paste()
	got := p.ed.Buffer.String()
	if !strings.HasPrefix(got, "'") || !strings.HasSuffix(got, "shot.png'") {
		t.Fatalf("pasted %q, want a quoted temp .png path", got)
	}
	path := strings.Trim(got, "'")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("materialized file unreadable: %v", err)
	}
	if string(b) != string(png) {
		t.Fatalf("materialized %d bytes", len(b))
	}
	t.Cleanup(func() { os.Remove(path) })
}

// A virtual file (descriptor + contents, no path) materializes under
// its advertised name.
func TestPasteVirtualFile(t *testing.T) {
	p := newBarePane(t)
	stubClip(t, nil, []clipFile{{name: "report.docx", data: []byte("doc")}})
	p.Paste()
	got := p.ed.Buffer.String()
	if !strings.HasSuffix(got, "report.docx'") {
		t.Fatalf("pasted %q, want a quoted report.docx path", got)
	}
	t.Cleanup(func() { os.Remove(strings.Trim(got, "'")) })
}

func TestQuotePathFor(t *testing.T) {
	for _, c := range [][3]string{
		{"pwsh", `C:\a b\f.txt`, `'C:\a b\f.txt'`},
		{"pwsh", `C:\it's.txt`, `'C:\it''s.txt'`},
		{"wsl:Ubuntu", `C:\a b\f.txt`, `'/mnt/c/a b/f.txt'`},
		{"gitbash", `D:\x\y`, `'/d/x/y'`},
		{"", `C:\f`, `'C:\f'`},
	} {
		if got := quotePathFor(c[0], c[1]); got != c[2] {
			t.Errorf("quotePathFor(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

// The input editor's context menu: MyGo edit items plus the pane extra hook.
func TestInputMenu(t *testing.T) {
	s := &settings.Store{}
	old := settings.Current()
	settings.SetCurrent(s)
	if err := s.Init(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		close(s.Stop())
		settings.SetCurrent(old)
	})
	p, _ := newPane(t)
	p.OnBlank = func(m *ui.Menu) {
		m.Item("Pane extra")
	}
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 1100, 720)
	waitPrompt(t, p, tt)

	p.ed.Buffer.Set("echo abc")
	p.ed.Select(0, 4)
	tt.Frame()
	if err := tt.RightClick(i18n.T("gotta.input.label")); err != nil {
		t.Fatalf("right click input: %v", err)
	}
	tt.Frame()
	for _, want := range []string{"Cut", "Copy", "Paste", "Select All", "Pane extra"} {
		if !tt.HasText(want) {
			t.Fatalf("input menu missing %q: %v", want, tt.Texts())
		}
	}
}

// Insert into input puts the block selection's output at the caret.
func TestInsertIntoInput(t *testing.T) {
	p, _ := newPane(t)
	tt := ui.NewTester(func(c *ui.Context) { p.View(c) }, 1100, 720)
	waitPrompt(t, p, tt)
	b := runCmd(t, p, tt, "echo ins-token42")
	p.ed.Buffer.Set("run ")
	p.clickBlock(b, 0)
	if err := tt.RightClick("echo ins-token42"); err != nil {
		t.Fatalf("right click: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Insert into input") {
		t.Fatalf("menu missing insert: %v", tt.Texts())
	}
	if err := tt.Click("Insert into input"); err != nil {
		t.Fatalf("choose: %v", err)
	}
	tt.Frame()
	if got := p.ed.Buffer.String(); !strings.Contains(got, "ins-token42") {
		t.Fatalf("input %q, want the block output", got)
	}
}

// Dropped files insert their quoted paths into the input.
func TestDropFiles(t *testing.T) {
	p, tt := newPaneTester(t)
	waitPrompt(t, p, tt)
	tt.DropFiles(500, 300, `C:\a b\f.txt`, `D:\x.png`)
	tt.Frame()
	want := `'C:\a b\f.txt' 'D:\x.png'`
	if got := p.ed.Buffer.String(); got != want {
		t.Fatalf("dropped paths %q, want %q", got, want)
	}
}

// The OnPaste hook materializes a copied image under the session's
// paste destination and pastes the shell-quoted remote path.
func TestPasteHookImage(t *testing.T) {
	p := newBarePane(t)
	fs := vfs.NewMemFS()
	p.Sess.PasteDest = &session.PasteDest{FS: fs, Dir: "/tmp", Show: "/tmp", Upload: true}
	d := transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, []byte("\x89PNG-img"))))
	var got string
	if !p.onPaste(d, func(s string) { got = s }) {
		t.Fatal("paste not taken")
	}
	if !strings.HasPrefix(got, "'/tmp/gotta-paste/") || !strings.HasSuffix(got, "pasted.png'") {
		t.Fatalf("pasted %q, want a quoted /tmp path", got)
	}
	var found []byte
	for path, b := range fs.Files {
		if strings.HasSuffix(path, "pasted.png") {
			found = b
		}
	}
	if string(found) != "\x89PNG-img" {
		t.Fatalf("remote wrote %q", found)
	}
}

// A copied local file uploads over SSH (Upload dests read+put paths).
func TestPasteHookFileUpload(t *testing.T) {
	p := newBarePane(t)
	fs := vfs.NewMemFS()
	p.Sess.PasteDest = &session.PasteDest{FS: fs, Dir: "/tmp", Show: "/tmp", Upload: true}
	local := filepath.Join(t.TempDir(), "note.txt")
	os.WriteFile(local, []byte("clip file"), 0o644)
	u := "file:///" + strings.ReplaceAll(filepath.ToSlash(local), " ", "%20")
	d := transfer.New(transfer.NewItem(transfer.Bytes(transfer.FileList, []byte(u))))
	var got string
	if !p.onPaste(d, func(s string) { got = s }) {
		t.Fatal("paste not taken")
	}
	if !strings.HasSuffix(got, "-note.txt'") {
		t.Fatalf("pasted %q, want a quoted /tmp path", got)
	}
	var found []byte
	for path, b := range fs.Files {
		if strings.HasSuffix(path, "-note.txt") {
			found = b
		}
	}
	if string(found) != "clip file" {
		t.Fatalf("uploaded %q", found)
	}
}

// A local/WSL dest keeps file paths as paths (no upload).
func TestPasteHookFileNoUpload(t *testing.T) {
	p := newBarePane(t)
	u := "file:///C:/dir%20x/a.txt"
	d := transfer.New(transfer.NewItem(transfer.Bytes(transfer.FileList, []byte(u))))
	var got string
	if !p.onPaste(d, func(s string) { got = s }) {
		t.Fatal("paste not taken")
	}
	if got != `'C:\dir x\a.txt'` {
		t.Fatalf("pasted %q", got)
	}
}

// Text-only pastes fall through to the terminal's normal path.
func TestPasteHookTextPasses(t *testing.T) {
	p := newBarePane(t)
	d := transfer.New(transfer.NewItem(transfer.Bytes(transfer.Text, []byte("hello"))))
	if p.onPaste(d, func(s string) {}) {
		t.Fatal("text paste was taken")
	}
}

// capConn is a terminal.Conn capturing what the program would get; its
// read side blocks like a real PTY (an instant EOF ends the terminal).
type capConn struct {
	buf bytes.Buffer
	pr  *io.PipeReader
	pw  *io.PipeWriter
}

func newCapConn() *capConn {
	c := &capConn{}
	c.pr, c.pw = io.Pipe()
	return c
}

func (c *capConn) Write(b []byte) (int, error) { return c.buf.Write(b) }
func (c *capConn) Read(b []byte) (int, error)  { return c.pr.Read(b) }
func (c *capConn) Close() error {
	c.pr.Close()
	c.pw.Close()
	return nil
}

// Ctrl+C with no selection encodes ^C into the program — the workspace
// no longer claims it for a dead "copy" shortcut.
func TestCtrlCReachesConn(t *testing.T) {
	conn := newCapConn()
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, term).Fill() }, 640, 480)
	tt.Frame()
	tt.ClickAt(300, 200) // focus the terminal
	tt.Key(ui.Ctrl, ui.KeyC)
	tt.Frame()
	time.Sleep(150 * time.Millisecond)
	if !strings.Contains(conn.buf.String(), "\x03") {
		t.Fatalf("conn got %q, want a ^C", conn.buf.String())
	}
}

func TestDescriptorName(t *testing.T) {
	// FILEGROUPDESCRIPTORW: cItems(4) + FILEDESCRIPTORW where cFileName
	// (UTF-16, at offset 40 of the 560-byte descriptor) is "note.txt".
	b := make([]byte, 4+560)
	b[0] = 1
	name := "note.txt"
	for i, r := range name {
		b[4+40+i*2] = byte(r)
	}
	d := transferData(b)
	if got := descriptorName(d); got != name {
		t.Fatalf("descriptorName %q, want %q", got, name)
	}
	if got := descriptorName(transferData(nil)); got != "pasted.bin" {
		t.Fatalf("empty descriptor %q", got)
	}
}
