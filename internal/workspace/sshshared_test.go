package workspace

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"gotta/internal/i18n"
	"gotta/internal/session"
	"gotta/internal/termview"
	"gotta/internal/vfs"
)

type wsTestSSHServer struct {
	host      string
	port      string
	rootDir   string
	connCount atomic.Int32
}

func startWSTestSSHServer(t *testing.T, user, password string) *wsTestSSHServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "readme.txt"), []byte("remote content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == user && string(pass) == password {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("permission denied")
		},
	}
	cfg.AddHostKey(hostKey)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	h, p, _ := net.SplitHostPort(ln.Addr().String())
	srv := &wsTestSSHServer{host: h, port: p, rootDir: root}

	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			srv.connCount.Add(1)
			go func(nc net.Conn) {
				sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					_ = nc.Close()
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for newChan := range chans {
					if newChan.ChannelType() != "session" {
						_ = newChan.Reject(ssh.UnknownChannelType, "unknown")
						continue
					}
					ch, chReqs, err := newChan.Accept()
					if err != nil {
						continue
					}
					go func(ch ssh.Channel, reqs <-chan *ssh.Request) {
						defer ch.Close()
						for req := range reqs {
							switch req.Type {
							case "pty-req", "window-change", "env":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
							case "shell":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
								go func() {
									_, _ = io.WriteString(ch, "remote$ ")
									buf := make([]byte, 256)
									for {
										if _, err := ch.Read(buf); err != nil {
											return
										}
									}
								}()
							case "subsystem":
								if len(req.Payload) >= 4 {
									n := binary.BigEndian.Uint32(req.Payload[:4])
									if string(req.Payload[4:4+n]) == "sftp" {
										if req.WantReply {
											_ = req.Reply(true, nil)
										}
										go func() {
											s, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(root))
											if err == nil {
												_ = s.Serve()
											}
											_ = ch.Close()
										}()
										continue
									}
								}
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							case "exec":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
								go func() {
									_, _ = io.WriteString(ch, filepath.ToSlash(root))
									_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
									_ = ch.Close()
								}()
							default:
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							}
						}
					}(ch, chReqs)
				}
			}(nc)
		}
	}()
	return srv
}

// TestExplorerSharesSSHPasswordConnection verifies the end-to-end password-auth
// SSH flow: while the terminal waits for the password, Explorer stays in
// loading state without attempting a second connection; once the user types the
// password in the terminal, Explorer, Git and Paste all reuse that exact same
// single SSH connection (connCount == 1).
func TestExplorerSharesSSHPasswordConnection(t *testing.T) {
	testStore(t)
	srv := startWSTestSSHServer(t, "alice", "pass-999")

	w := newWS(t)
	t.Cleanup(func() { w.CloseSources() })

	target := "alice@" + srv.host
	args := []string{
		"-p", srv.port,
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=none",
		"-o", "IdentitiesOnly=yes",
	}
	pane, err := w.makeSSHPane(target, args)
	if err != nil {
		t.Fatal(err)
	}
	tp := pane.(*termview.Pane)
	w.pushTab(pane, "ssh "+target)

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	w.explorerOpen = true
	w.sideView = sideExplorer
	tt.Advance(300 * time.Millisecond) // let the sidebar slide open
	e := w.explorerFor()
	e.auto = true
	tt.Frame()

	// Wait until the terminal shows the password prompt.
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if it := tp.Sess.InitTerm(); it != nil && strings.Contains(it.Text(), "password:") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if it := tp.Sess.InitTerm(); it == nil || !strings.Contains(it.Text(), "password:") {
		t.Fatalf("terminal did not show password prompt; text=%q", func() string {
			if it != nil {
				return it.Text()
			}
			return ""
		}())
	}

	// BEFORE password is typed: Explorer must NOT have errored or opened a 2nd SSH connection.
	if e.mountErr != "" {
		t.Fatalf("explorer errored while waiting for terminal password: %q", e.mountErr)
	}
	if got := srv.connCount.Load(); got != 1 {
		t.Fatalf("connections during password prompt = %d, want 1", got)
	}

	// Type password into the terminal pane.
	tp.Sess.SendInput([]byte("pass-999\r"))

	// Explorer should mount automatically over the SAME shared SSH connection.
	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if e.tree != nil && len(e.tree.Visible()) >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if e.mountErr != "" {
		t.Fatalf("explorer mount error after login: %q", e.mountErr)
	}
	if e.tree == nil {
		t.Fatal("explorer tree did not mount after terminal login")
	}
	if e.fsys != vfs.FS(tp.Sess.SSHFS) {
		t.Fatal("explorer did not share the terminal session's SSHFS")
	}
	if gt := w.gitTarget(); gt == nil || gt.sh != tp.Sess.SSHFS {
		t.Fatalf("git target did not share the terminal session's SSHFS: %+v", gt)
	}

	// Verify remote files actually loaded through SFTP over that single connection.
	foundFile := false
	for _, ent := range e.tree.Visible() {
		if ent.Name == "readme.txt" {
			foundFile = true
			break
		}
	}
	if !foundFile {
		t.Fatalf("remote readme.txt not listed in explorer: %+v", e.tree.Visible())
	}
	if got := srv.connCount.Load(); got != 1 {
		t.Fatalf("total SSH connections = %d, want 1 (terminal + explorer + git must share one connection)", got)
	}

	// Closing the SSH tab prunes the unused pooled client cleanly.
	idx := indexOfTab(w.Tabs, w.ActiveTab())
	w.CloseTab(idx)
	if tp.Sess.SSHFS.Backend.Alive() {
		t.Fatal("shared SSH client remained alive after closing its only tab")
	}
}

// TestExplorerInlineSSHOffersPasswordAuthAndConnects verifies that when a user
// runs `ssh` inline inside a local shell against a password-only server,
// Explorer offers the password auth button and connects via the password modal
// into the shared pool instead of failing with a dead BatchMode error.
func TestExplorerInlineSSHOffersPasswordAuthAndConnects(t *testing.T) {
	testStore(t)
	srv := startWSTestSSHServer(t, "bob", "inline-pw")

	w := newWS(t)
	t.Cleanup(func() { w.CloseSources() })

	localSess := &session.Session{}
	target := "bob@" + srv.host
	args := []string{
		"-p", srv.port,
		"-o", "StrictHostKeyChecking=no",
		"-o", "UserKnownHostsFile=none",
		"-o", "IdentitiesOnly=yes",
	}
	localSess.SetInlineSSH(&session.InlineSSH{Host: target, Args: args})
	p, err := termview.NewOn(localSess, w.CurrentTheme())
	if err != nil {
		t.Fatal(err)
	}
	w.ActiveTab().Focused.Leaf = p

	tt := ui.NewTester(func(c *ui.Context) { w.View(c) }, 1100, 720)
	w.explorerOpen = true
	w.sideView = sideExplorer
	tt.Advance(300 * time.Millisecond) // let the sidebar slide open
	e := w.explorerFor()
	e.auto = true
	tt.Frame()

	// Silent key/agent probe fails with ErrAuthRequired -> shows password button.
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if e.sshAuthHost == target {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if e.sshAuthHost != target {
		t.Fatalf("explorer did not offer password auth: mountErr=%q sshAuthHost=%q", e.mountErr, e.sshAuthHost)
	}
	if !tt.HasText(i18n.T("gotta.explorer.ssh_enter_pw")) {
		t.Fatalf("explorer missing password button: %v", tt.Texts())
	}

	// Authenticate through the Explorer password modal.
	w.openSSHAuthDialog(target, args, "")
	w.sshAuthAsk.password = "inline-pw"
	w.submitSSHAuth()

	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if e.tree != nil && len(e.tree.Visible()) >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if e.tree == nil || e.mountErr != "" {
		t.Fatalf("explorer failed to mount after password modal: tree=%v err=%q", e.tree, e.mountErr)
	}
	if w.pool().Get(target, args) == nil {
		t.Fatal("authenticated SSH client was not registered in workspace pool")
	}
}
