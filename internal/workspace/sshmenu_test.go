package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gotta/internal/i18n"
	"gotta/internal/termview"
)

// The new-session menu lists ~/.ssh/config hosts; choosing one opens a
// tab whose session runs the ssh connect as a block.
func TestSSHMenu(t *testing.T) {
	testStore(t)
	cfg := filepath.Join(t.TempDir(), "config")
	os.WriteFile(cfg, []byte("Host prod\n    HostName 10.0.0.5\n    User deploy\n"), 0o644)
	t.Setenv("GOTTA_SSH_CONFIG", cfg)

	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()

	// The + button next to the space chip opens the new-session menu.
	if r, ok := tt.Find(i18n.T("gotta.conn.new")); !ok {
		t.Fatal("new connection button missing")
	} else {
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	}
	tt.Frame()
	// The hosts live in the SSH submenu: hovering it opens the list.
	r, ok := tt.Find(i18n.T("gotta.menu.ssh"))
	if !ok {
		t.Fatalf("ssh submenu not in menu: %v", tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if err := tt.Click("prod (deploy@10.0.0.5)"); err != nil {
		t.Fatalf("ssh item not in menu: %v (%v)", err, tt.Texts())
	}
	tt.Frame()
	if len(w.Tabs) != 2 {
		t.Fatalf("ssh choice left %d tabs", len(w.Tabs))
	}
	at := w.ActiveTab()
	if at.Rename != "ssh prod" {
		t.Fatalf("ssh tab not renamed: %q", at.Rename)
	}
	p, ok := at.Focused.Leaf.(*termview.Pane)
	if !ok {
		t.Fatal("active leaf is not a terminal pane")
	}
	if !p.Sess.Raw() {
		t.Fatal("ssh tab's session is not raw")
	}
	if blocks := p.Sess.Blocks(); len(blocks) != 0 {
		t.Fatalf("raw session made blocks: %d", len(blocks))
	}
	if b := p.Sess.Submit("ls"); b != nil {
		t.Fatal("submit accepted on a raw session")
	}
}

// The SSH submenu's "Connect to host…" opens a dialog; a typed
// user@host:port target connects with -p and, with Save checked,
// appends a Host block to the ssh config.
func TestSSHCustomDialog(t *testing.T) {
	testStore(t)
	cfg := filepath.Join(t.TempDir(), "config")
	t.Setenv("GOTTA_SSH_CONFIG", cfg)

	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()

	if r, ok := tt.Find(i18n.T("gotta.conn.new")); !ok {
		t.Fatal("new connection button missing")
	} else {
		tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	}
	tt.Frame()
	r, ok := tt.Find(i18n.T("gotta.menu.ssh"))
	if !ok {
		t.Fatalf("ssh submenu not in menu: %v", tt.Texts())
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if err := tt.Click(i18n.T("gotta.ssh.custom")); err != nil {
		t.Fatalf("custom item not in submenu: %v", err)
	}
	tt.Frame()
	if w.sshAsk == nil {
		t.Fatal("custom item did not open the dialog")
	}

	// A bad target flags the field and keeps the dialog up.
	w.sshAsk.target = "not a host"
	w.sshConnect()
	if w.sshAsk == nil || !w.sshAsk.bad {
		t.Fatal("bad target closed the dialog")
	}
	if len(w.Tabs) != 1 {
		t.Fatalf("bad target opened a tab: %d", len(w.Tabs))
	}

	// user@host:port connects with -p and saves a Host block.
	w.sshAsk.target = "deploy@10.9.9.9:2200"
	w.sshConnect()
	if len(w.Tabs) != 2 {
		t.Fatalf("connect left %d tabs", len(w.Tabs))
	}
	p, ok := w.ActiveTab().Focused.Leaf.(*termview.Pane)
	if !ok || !p.Sess.Raw() {
		t.Fatal("custom connect did not open a raw ssh pane")
	}
	if p.Sess.SSHHost != "deploy@10.9.9.9" || len(p.Sess.SSHArgs) != 2 || p.Sess.SSHArgs[1] != "2200" {
		t.Fatalf("session target %q args %v", p.Sess.SSHHost, p.Sess.SSHArgs)
	}
	b, err := os.ReadFile(cfg)
	if err != nil || !strings.Contains(string(b), "Host 10.9.9.9") || !strings.Contains(string(b), "User deploy") || !strings.Contains(string(b), "Port 2200") {
		t.Fatalf("config %q, err %v", b, err)
	}
}

// Save/Load round-trips an SSH pane's host and args, and Apply rebuilds
// it as an ssh session rather than a local shell.
func TestSSHRestore(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("LOCALAPPDATA", dir)
	w := realWS(t)
	w.ConnectSSH("deploy@10.9.9.9", "2200")
	if err := w.Save(); err != nil {
		t.Fatal(err)
	}
	s := Load()
	if s == nil {
		t.Fatal("no state")
	}
	st := s.Tabs[len(s.Tabs)-1].Root
	if st.SSHHost != "deploy@10.9.9.9" || len(st.SSHArgs) != 2 || st.SSHArgs[1] != "2200" {
		t.Fatalf("ssh leaf state %+v", st)
	}
	w2 := realWS(t)
	w2.Apply(s)
	lt := w2.Tabs[len(w2.Tabs)-1]
	p, ok := lt.Focused.Leaf.(*termview.Pane)
	if !ok || !p.Sess.Raw() {
		t.Fatal("restored ssh leaf is not a raw ssh pane")
	}
	if p.Sess.SSHHost != "deploy@10.9.9.9" || len(p.Sess.SSHArgs) != 2 {
		t.Fatalf("restored ssh target %q args %v", p.Sess.SSHHost, p.Sess.SSHArgs)
	}
}

// tab:new on an SSH pane reconnects to the same host with the same
// args — the + button inherits the pane's context, like Split does.
func TestSSHTabNewInheritsHost(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	t.Setenv("LOCALAPPDATA", dir)
	w := realWS(t)
	w.ConnectSSH("deploy@10.9.9.9", "2200")
	w.Run("tab:new")
	if len(w.Tabs) != 3 {
		t.Fatalf("tabs %d", len(w.Tabs))
	}
	p, ok := w.ActiveTab().Focused.Leaf.(*termview.Pane)
	if !ok || !p.Sess.Raw() {
		t.Fatal("new tab is not a raw ssh pane")
	}
	if p.Sess.SSHHost != "deploy@10.9.9.9" || len(p.Sess.SSHArgs) != 2 || p.Sess.SSHArgs[1] != "2200" {
		t.Fatalf("inherited %q %v", p.Sess.SSHHost, p.Sess.SSHArgs)
	}
}
