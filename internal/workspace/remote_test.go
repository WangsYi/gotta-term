package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/editorpane"
	"gotta/internal/filetree"
	"gotta/internal/i18n"
	"gotta/internal/keymap"
	"gotta/internal/session"
	"gotta/internal/settings"
	"gotta/internal/termview"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

// mountExplorerTree pins the explorer on a remote filesystem: auto mode
// off, posix-path tree, remote label in the header.
func TestExplorerRemoteRoot(t *testing.T) {
	w := realWS(t)
	fs := vfs.NewMemFS()
	fs.AddDir("/home", vfs.Entry{Name: "u", Dir: true})
	fs.AddDir("/home/u", vfs.Entry{Name: "notes.txt"})
	w.mountExplorerTree(fs, "/home/u", "ssh:prod")
	e := w.Explorer()
	if e == nil || e.auto || e.fsLabel != "ssh:prod" || e.fs() != fs {
		t.Fatalf("explorer %#v", e)
	}
	if e.tree == nil || e.tree.Root != "/home/u" {
		t.Fatalf("tree %#v", e.tree)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(e.tree.Visible()) < 2 && time.Now().Before(deadline) {
		e.tree.Drain()
		time.Sleep(5 * time.Millisecond)
	}
	if got := len(e.tree.Visible()); got < 2 {
		t.Fatalf("remote tree children: %d", got)
	}
	// Back to local: auto restores cwd-following.
	e.auto, e.fsys, e.fsLabel = true, nil, ""
	e.root, e.tree = "", nil
	e2 := w.explorerFor()
	if e2.tree == nil || !e2.tree.FS.Local() {
		t.Fatal("local tree not rebuilt")
	}
}

// The explorer header's chevron menu is the root picker: this machine,
// WSL distros and configured SSH hosts.
func TestExplorerRootMenu(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config")
	os.WriteFile(cfg, []byte("Host prod\n    HostName 10.0.0.5\n    User deploy\n"), 0o644)
	t.Setenv("GOTTA_SSH_CONFIG", cfg)
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.OpenFilesDrawer()
	tt.Advance(300 * time.Millisecond) // let the slide finish
	w.explorer.SetAuto(false)
	tt.Frame()
	// The root label is a chip in the header — clicking it drops the menu.
	r, ok := tt.Find(w.explorer.fs().Base(w.explorer.root))
	if !ok {
		t.Fatal("root name not found")
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if !tt.HasText(i18n.T("gotta.explorer.this_machine")) {
		t.Fatalf("menu missing local item: %v", tt.Texts())
	}
	var hasWSL, hasSSH bool
	for _, it := range tt.Texts() {
		if len(it) > 5 && it[:5] == "WSL  " {
			hasWSL = true
		}
		if len(it) > 5 && it[:5] == "SSH  " {
			hasSSH = true
		}
	}
	if !hasSSH {
		t.Fatalf("menu missing ssh items: %v", tt.Texts())
	}
	_ = hasWSL // machine-dependent
	// Choosing the local item mounts this machine's cwd once, without
	// touching the auto-follow toggle.
	if err := tt.Click(i18n.T("gotta.explorer.this_machine")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if e := w.Explorer(); e == nil || e.fsys != nil || e.fsLabel != "" {
		t.Fatal("local item did not mount this machine")
	}
}

// Clicking a tree row marks it selected.
func TestExplorerSelection(t *testing.T) {
	w := realWS(t)
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.OpenFilesDrawer()
	tt.Advance(300 * time.Millisecond) // let the slide finish
	e := w.explorerFor()
	wait := time.Now().Add(5 * time.Second)
	for len(e.tree.Visible()) < 2 && time.Now().Before(wait) {
		e.tree.Drain()
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	// The root dir's mtime shifts while tests write files and watchTick
	// re-loads the tree — poll for a rendered row instead of a deadline.
	wait = time.Now().Add(8 * time.Second)
	var r ui.Rect
	var file *filetree.Entry
	for time.Now().Before(wait) {
		e.tree.Drain()
		tt.Frame()
		for _, ent := range e.tree.Visible() {
			if ent.Dir && ent.Path != e.tree.Root {
				if r2, ok := tt.Find(ent.Name); ok {
					file, r = ent, r2
				}
				break
			}
		}
		if file != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if file == nil {
		t.Fatal("no rendered dir row")
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if e.selPath != file.Path {
		t.Fatalf("selection %q want %q", e.selPath, file.Path)
	}
}

// The explorer follows an ssh tab to its remote filesystem: a pane
// whose session carries SSHHost mounts ssh:<host> automatically.
func TestExplorerFollowsSSH(t *testing.T) {
	testStore(t)
	w := realWS(t)
	sess := &session.Session{SSHHost: "prod"}
	p, err := termview.NewOn(sess, theme.Dark)
	if err != nil {
		t.Fatal(err)
	}
	t2 := w.ActiveTab()
	orig := t2.Focused.Leaf
	t2.Focused.Leaf = p
	e := w.explorerFor()
	e.auto = true // the one-shot mount already followed; keep following
	w.explorerFor()
	e = w.Explorer()
	if e == nil || e.fsLabel != "ssh:prod" {
		t.Fatalf("explorer did not follow ssh pane: %v", e)
	}
	// Back on a local pane the tree returns to the local fs.
	t2.Focused.Leaf = orig
	w.explorerFor()
	if e2 := w.Explorer(); e2.fsLabel == "ssh:prod" {
		t.Fatal("explorer stuck on ssh after refocus")
	}
}

// Focusing an editor whose file came from the remote tree keeps that
// tree mounted instead of snapping back to the local filesystem.
func TestExplorerFollowsEditorKeepsRemote(t *testing.T) {
	w := realWS(t)
	fs := vfs.NewMemFS()
	fs.AddDir("/", vfs.Entry{Name: "home", Dir: true})
	fs.AddDir("/home", vfs.Entry{Name: "u", Dir: true})
	fs.AddFile("/home/u/a.txt", "hi")
	w.mountExplorerTree(fs, "/home/u", "ssh:prod")
	e := w.Explorer()
	e.auto = true

	ep := editorpane.New(theme.Dark)
	if err := ep.OpenFileFS(fs, "/home/u/a.txt", 0, 0); err != nil {
		t.Fatal(err)
	}
	w.ActiveTab().Focused.Leaf = ep
	w.explorerFor()
	if e.fsys != vfs.FS(fs) || e.fsLabel != "ssh:prod" || e.root != "/home/u" {
		t.Fatalf("explorer remounted: fsys=%v label=%q root=%q", e.fsys, e.fsLabel, e.root)
	}
}

// A remote file opened through a different fs instance mounts the
// explorer at the file's directory.
func TestExplorerFollowsEditorNewRemote(t *testing.T) {
	w := realWS(t)
	e := w.explorerFor()
	e.auto = true

	fs := vfs.NewMemFS()
	fs.AddDir("/", vfs.Entry{Name: "home", Dir: true})
	fs.AddDir("/home", vfs.Entry{Name: "u", Dir: true})
	fs.AddFile("/home/u/a.txt", "hi")
	ep := editorpane.New(theme.Dark)
	if err := ep.OpenFileFS(fs, "/home/u/a.txt", 0, 0); err != nil {
		t.Fatal(err)
	}
	w.ActiveTab().Focused.Leaf = ep
	w.explorerFor()
	if e.fsys != vfs.FS(fs) || e.root != "/home/u" {
		t.Fatalf("explorer did not follow editor file: fsys=%v root=%q", e.fsys, e.root)
	}
}

// WSL panes mount their distro's UNC root: no cwd → the root itself.
func TestExplorerFollowsWSL(t *testing.T) {
	w := realWS(t)
	e := w.explorerFor()
	w.autoMountWSL(e, &session.Session{}, "archlinux")
	if e.fsys == nil || e.fsLabel != "wsl:archlinux" {
		t.Fatalf("wsl mount failed: %v", e.fsLabel)
	}
	if !strings.HasPrefix(e.root, "//wsl") {
		t.Fatalf("wsl root %q", e.root)
	}
}

// Right-clicking a row selects it before opening its menu.
func TestExplorerRightSelect(t *testing.T) {
	w := realWS(t)
	fs := vfs.NewMemFS()
	fs.AddDir("/", vfs.Entry{Name: "home", Dir: true})
	fs.AddDir("/home", vfs.Entry{Name: "u", Dir: true})
	fs.AddDir("/home/u", vfs.Entry{Name: "a.txt"})
	fs.AddDir("/home/u", vfs.Entry{Name: "b.txt"})
	w.mountExplorerTree(fs, "/home/u", "ssh:prod")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.OpenFilesDrawer()
	tt.Advance(300 * time.Millisecond)
	e := w.Explorer()
	for i := 0; i < 40; i++ {
		if err := tt.RightClick("b.txt"); err == nil {
			break
		}
		tt.Frame()
		if i == 39 {
			t.Fatalf("row not found: %v", tt.Texts())
		}
	}
	if e.selPath != "/home/u/b.txt" {
		t.Fatalf("right-click did not select: %q", e.selPath)
	}
}

func TestMntDrive(t *testing.T) {
	for _, c := range []struct {
		in, drive, rest string
		ok              bool
	}{
		{"/mnt/d/work/gotta", "D", `work\gotta`, true},
		{"/mnt/c/Users", "C", `Users`, true},
		{"/mnt/d", "", "", false},
		{"/home/u", "", "", false},
		{"", "", "", false},
		{"/mnt", "", "", false},
	} {
		d, r, ok := mntDrive(c.in)
		if d != c.drive || r != c.rest || ok != c.ok {
			t.Errorf("mntDrive(%q) = %q %q %v", c.in, d, r, ok)
		}
	}
}

// Builtin chords (Ctrl+C copy, Ctrl+V paste) register no window
// shortcut — the terminal binds them — but a user override does.
func TestBuiltinChords(t *testing.T) {
	s := testStore(t)
	w := realWS(t)
	var copyB, pasteB, tabB keymap.Binding
	for _, b := range keymap.Defaults {
		switch b.Action {
		case "terminal:copy":
			copyB = b
		case "terminal:paste":
			pasteB = b
		case "tab:new":
			tabB = b
		}
	}
	if got := w.shortcutable(copyB); got != "" {
		t.Fatalf("Ctrl+C claimed as a shortcut: %q", got)
	}
	if got := w.shortcutable(pasteB); got != "" {
		t.Fatalf("Ctrl+V claimed as a shortcut: %q", got)
	}
	if got := w.shortcutable(tabB); got == "" {
		t.Fatal("tab:new not claimed")
	}
	// A user's own Ctrl+C override still registers.
	s.Set(func(v *settings.Values) {
		v.KeyOverrides = map[string]string{"terminal:copy": "Ctrl+Shift+Insert"}
	})
	if got := w.shortcutable(copyB); got != "Ctrl+Shift+Insert" {
		t.Fatalf("user chord skipped: %q", got)
	}
}

// Ctrl+S saves only while an editor holds the focus. A terminal keeps
// the chord for the program it runs — kimi-code binds it too — so the
// window must not claim it there, or the key never reaches the PTY.
func TestEditorSaveChordFollowsFocus(t *testing.T) {
	testStore(t)
	w := newWS(t)
	var saveB keymap.Binding
	for _, b := range keymap.Defaults {
		if b.Action == "editor:save" {
			saveB = b
		}
	}
	if saveB.Win == "" {
		t.Fatal("editor:save unbound")
	}
	// A terminal pane has the focus: the chord is the program's.
	if got := w.shortcutable(saveB); got != "" {
		t.Fatalf("Ctrl+S claimed with a terminal focused: %q", got)
	}
	// An editor pane has it: the chord saves again.
	ep := editorpane.New(theme.Dark)
	defer ep.Close()
	old := w.ActiveTab().Focused.Leaf
	w.ActiveTab().Focused.Leaf = ep
	if got := w.shortcutable(saveB); got != "Ctrl+S" {
		t.Fatalf("editor focused, chord = %q, want Ctrl+S", got)
	}
	w.ActiveTab().Focused.Leaf = old
	// The editor's other chords follow the same rule (Ctrl+G).
	var gotoB keymap.Binding
	for _, b := range keymap.Defaults {
		if b.Action == "editor:goto-line" {
			gotoB = b
		}
	}
	if got := w.shortcutable(gotoB); got != "" {
		t.Fatalf("Ctrl+G claimed with a terminal focused: %q", got)
	}
	w.ActiveTab().Focused.Leaf = ep
	if got := w.shortcutable(gotoB); got != "Ctrl+G" {
		t.Fatalf("editor focused, chord = %q, want Ctrl+G", got)
	}
	w.ActiveTab().Focused.Leaf = old

	// The mirror rule: a rebound terminal chord is the terminal's, and
	// an editor holding the focus keeps it for its own keys.
	testStore(t).Set(func(v *settings.Values) {
		v.KeyOverrides = map[string]string{"terminal:paste": "Ctrl+Shift+Insert"}
	})
	var pasteB keymap.Binding
	for _, b := range keymap.Defaults {
		if b.Action == "terminal:paste" {
			pasteB = b
		}
	}
	if got := w.shortcutable(pasteB); got != "" {
		t.Fatalf("terminal chord claimed with an editor focused: %q", got)
	}
}

// Dropping Explorer files on a remote tree dir uploads them with a
// progress transfer; the dir reloads after.
func TestExplorerDropUpload(t *testing.T) {
	w := realWS(t)
	fs := vfs.NewMemFS()
	fs.AddDir("/home", vfs.Entry{Name: "u", Dir: true})
	fs.AddDir("/home/u", vfs.Entry{Name: "inbox", Dir: true})
	w.mountExplorerTree(fs, "/home/u", "ssh:prod")
	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	tt.Frame()
	w.OpenFilesDrawer()
	tt.Advance(300 * time.Millisecond) // let the slide finish
	e := w.Explorer()
	wait := time.Now().Add(5 * time.Second)
	for len(e.tree.Visible()) < 2 && time.Now().Before(wait) {
		e.tree.Drain()
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	local := filepath.Join(t.TempDir(), "note.txt")
	os.WriteFile(local, []byte("dropped bytes"), 0o644)
	r, ok := tt.Find("inbox")
	if !ok {
		t.Fatal("inbox dir row not found")
	}
	if !tt.DropFiles(r.X+r.W/2, r.Y+r.H/2, local) {
		t.Fatal("dir row did not take dropped files")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		t2 := lastXfer(e)
		if t2 != nil {
			_, _, err, fin := t2.state()
			if fin {
				if err != "" {
					t.Fatalf("upload failed: %s", err)
				}
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("upload never finished")
		}
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
	if got := string(fs.Files["/home/u/inbox/note.txt"]); got != "dropped bytes" {
		t.Fatalf("uploaded content: %q", got)
	}
	t2 := lastXfer(e)
	done, total, err, fin := t2.state()
	if !fin || err != "" || done != total || done != int64(len("dropped bytes")) {
		t.Fatalf("xfer state %d/%d err=%q fin=%v", done, total, err, fin)
	}
}

// Auto-follow reveals the focused shell's cwd inside the repo-rooted
// tree: cd'ing into a repo subdir expands the chain and selects it.
func TestExplorerRevealCWD(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, ".git"), 0o755)
	sub := filepath.Join(dir, "sub", "deep")
	os.MkdirAll(sub, 0o755)
	testStore(t)
	w := realWS(t)
	e := w.newExplorer()
	w.explorer = e
	e.auto = true
	w.autoLocalRoot(e, sub)
	if e.root != dir {
		t.Fatalf("root %q, want repo root %q", e.root, dir)
	}
	for i := 0; i < 50 && e.selPath != filepath.Clean(sub); i++ {
		e.tree.Drain()
		e.stepReveal()
		time.Sleep(20 * time.Millisecond)
	}
	if e.selPath != filepath.Clean(sub) {
		t.Fatalf("cwd not revealed: selPath %q", e.selPath)
	}
	// A second cd re-reveals; an unchanged one doesn't re-pin selPath.
	w.autoLocalRoot(e, sub)
	if e.reveal != "" {
		t.Fatal("same cwd re-armed the reveal")
	}
}

// The transfer list keeps rows until dismissed; clearDone drops only
// finished ones.
func TestXferListClear(t *testing.T) {
	e := &explorer{}
	a := e.newXfer("done.zip", 10)
	a.finish(nil)
	b := e.newXfer("running.iso", 10)
	if xs := e.xfersList(); len(xs) != 2 || xs[0] != a || xs[1] != b {
		t.Fatalf("list %v", xs)
	}
	e.clearDone()
	if xs := e.xfersList(); len(xs) != 1 || xs[0] != b {
		t.Fatalf("clearDone left %v", xs)
	}
	e.dropXfer(b)
	if len(e.xfersList()) != 0 {
		t.Fatal("dropXfer did not remove the row")
	}
}

// lastXfer returns the newest transfer row, for tests.
func lastXfer(e *explorer) *xfer {
	if xs := e.xfersList(); len(xs) > 0 {
		return xs[len(xs)-1]
	}
	return nil
}

// sshFollow keeps the mounted root while the reported remote cwd is
// inside it, remounting when the shell cds elsewhere.
func TestSSHFollowCWD(t *testing.T) {
	fs := vfs.NewMemFS()
	fs.AddDir("/home/u", vfs.Entry{Name: "proj", Dir: true})
	fs.AddDir("/home/u/proj", vfs.Entry{Name: "a.go", Dir: false})
	fs.AddDir("/etc", vfs.Entry{Name: "hosts", Dir: false})
	e := &explorer{}
	e.fsys, e.fsLabel = fs, "ssh:prod"
	e.newTree(fs, "/home/u")

	// A cd under the root reveals instead of remounting.
	e.sshFollow(fs, "/home/u/proj")
	for i := 0; i < 50 && e.selPath != "/home/u/proj"; i++ {
		e.tree.Drain()
		e.stepReveal()
		time.Sleep(10 * time.Millisecond)
	}
	if e.root != "/home/u" {
		t.Fatalf("remounted on an inside cd: %q", e.root)
	}
	if e.selPath != "/home/u/proj" {
		t.Fatalf("cwd not revealed: %q", e.selPath)
	}

	// Leaving the root remounts at the new cwd.
	e.sshFollow(fs, "/etc")
	if e.root != "/etc" {
		t.Fatalf("did not follow outside cd: %q", e.root)
	}
}

// The prompt detector takes a shell prompt but not login, password or
// auth prompts — mistyping the bootstrap as a password is the hazard.
func TestSSHAtPrompt(t *testing.T) {
	for in, want := range map[string]bool{
		"user@host:~$ ":                                    true,
		"[root@box /etc]# ":                                true,
		"user@host /opt/app ❯ ":                            true,
		"~/src/project > ":                                 true,
		"Last login: Wed Oct 29\nuser@h:~$ ":               true,
		"password: ":                                       false,
		"deploy@10.0.0.1's password: ":                     false,
		"Enter passphrase for key 'id_rsa': ":              false,
		"Permission denied, please try again.\npassword: ": false,
		"total 42\ndrwxr-xr-x 2 u u 4096 Oct 29 data":      false,
		"Are you sure you want to continue connecting (yes/no/[fingerprint])? ": false,
	} {
		if got := sshAtPrompt(in); got != want {
			t.Errorf("sshAtPrompt(%q) = %v, want %v", in, got, want)
		}
	}
}

// The injector waits for a shell-looking prompt and then types the
// OSC 7 bootstrap — verified end-to-end against a local cmd, whose
// prompt also ends in '>'.
func TestSSHIntegrateTypesAtPrompt(t *testing.T) {
	s, err := session.NewRaw("cmd.exe", []string{"cmd.exe", "/q"}, 80, 24)
	if err != nil {
		t.Skipf("cmd spawn: %v", err)
	}
	defer s.Close()
	go sshIntegrate(s, "", nil)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		// Only 'stty -echo' echoes; the hook itself types silently.
		if tm := s.InitTerm(); tm != nil && strings.Contains(tm.Text(), "stty -echo") {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("bootstrap never typed: %q", s.InitTerm().Text())
}

// The scrollback parser recovers the ssh target and its connection
// flags, dropping behavioral ones.
func TestParseSSHLine(t *testing.T) {
	cases := []struct {
		line string
		host string
		args []string
	}{
		{"PS D:\\w> ssh dgx-head", "dgx-head", nil},
		{"PS D:\\w> tssh dgx-head", "dgx-head", nil},
		{"tssh -p 2200 gpu@dgx-1", "gpu@dgx-1", []string{"-p", "2200"}},
		{"ssh -p 2222 deploy@10.9.9.9", "deploy@10.9.9.9", []string{"-p", "2222"}},
		{"ssh -i ~/.ssh/k -l root box -t", "box", []string{"-i", "~/.ssh/k", "-l", "root"}},
		{"ssh -v -o StrictHostKeyChecking=no s1 cmd", "s1", []string{"-o", "StrictHostKeyChecking=no"}},
		{"user@h:~$ cd /tmp", "", nil},
		{"fish #", "", nil},
		{"ssh", "", nil},
		{"ssh -v", "", nil},
	}
	for _, c := range cases {
		host, args, ok := parseSSHLine(c.line)
		if host != c.host || !slices.Equal(args, c.args) || ok != (c.host != "") {
			t.Errorf("parseSSHLine(%q) = %q %v %v", c.line, host, args, ok)
		}
	}
}
