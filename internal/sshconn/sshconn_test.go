package sshconn

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"gotta/internal/vfs"
)

// fakeSSHServer runs an in-process password-authenticated SSH + SFTP + shell +
// exec server, counting every TCP connection accepted so tests can prove
// terminal + explorer + exec share ONE single SSH connection.
type fakeSSHServer struct {
	addr      string
	rootDir   string
	user      string
	password  string
	connCount atomic.Int32
	ln        net.Listener
}

func startFakeSSHServer(t *testing.T, user, password string) *fakeSSHServer {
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
	// Seed test files inside rootDir.
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("hello world\nsecond line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "nested.txt"), []byte("nested-data"), 0o644); err != nil {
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
	srv := &fakeSSHServer{
		addr:     ln.Addr().String(),
		rootDir:  root,
		user:     user,
		password: password,
		ln:       ln,
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			srv.connCount.Add(1)
			go srv.serveConn(nc, cfg)
		}
	}()
	return srv
}

func (s *fakeSSHServer) serveConn(nc net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		_ = nc.Close()
		return
	}
	defer sc.Close()

	go func() {
		for req := range reqs {
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		}
	}()

	for newChan := range chans {
		switch newChan.ChannelType() {
		case "session":
			ch, chReqs, err := newChan.Accept()
			if err != nil {
				continue
			}
			go s.serveSession(ch, chReqs)
		case "direct-tcpip":
			s.serveDirectTCPIP(newChan)
		default:
			_ = newChan.Reject(ssh.UnknownChannelType, "unknown")
		}
	}
}

func (s *fakeSSHServer) serveDirectTCPIP(newChan ssh.NewChannel) {
	var msg struct {
		DestAddr   string
		DestPort   uint32
		OriginAddr string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(newChan.ExtraData(), &msg); err != nil {
		_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	target := net.JoinHostPort(msg.DestAddr, stringInt(int(msg.DestPort)))
	remote, err := net.DialTimeout("tcp", target, 3*time.Second)
	if err != nil {
		_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := newChan.Accept()
	if err != nil {
		_ = remote.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	go func() {
		defer ch.Close()
		defer remote.Close()
		_, _ = io.Copy(ch, remote)
	}()
	go func() {
		defer ch.Close()
		defer remote.Close()
		_, _ = io.Copy(remote, ch)
	}()
}

func stringInt(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func (s *fakeSSHServer) serveSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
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
				_, _ = io.WriteString(ch, "welcome$ ")
				buf := make([]byte, 256)
				for {
					n, err := ch.Read(buf)
					if n > 0 {
						chunk := string(buf[:n])
						if strings.Contains(chunk, "exit") {
							_, _ = io.WriteString(ch, "bye\r\n")
							_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
							_ = ch.Close()
							return
						}
						_, _ = ch.Write([]byte("echo:" + chunk))
					}
					if err != nil {
						return
					}
				}
			}()
		case "subsystem":
			if len(req.Payload) >= 4 {
				n := binary.BigEndian.Uint32(req.Payload[:4])
				sub := string(req.Payload[4 : 4+n])
				if sub == "sftp" {
					if req.WantReply {
						_ = req.Reply(true, nil)
					}
					go func() {
						server, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(s.rootDir))
						if err == nil {
							_ = server.Serve()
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
			if len(req.Payload) < 4 {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			n := binary.BigEndian.Uint32(req.Payload[:4])
			cmd := string(req.Payload[4 : 4+n])
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			go func() {
				switch {
				case strings.Contains(cmd, "$HOME"):
					_, _ = io.WriteString(ch, "/home/testuser")
				case cmd == "cat-stdin":
					data, _ := io.ReadAll(ch)
					_, _ = ch.Write([]byte("got:" + string(data)))
				case cmd == "fail-stderr":
					_, _ = io.WriteString(ch.Stderr(), "boom error")
					_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, 1})
					_ = ch.Close()
					return
				default:
					_, _ = io.WriteString(ch, "ok:"+cmd)
				}
				_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
				_ = ch.Close()
			}()
		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func testClientForServer(srv *fakeSSHServer, strict string, kh string) *Client {
	host, port, _ := net.SplitHostPort(srv.addr)
	c := NewClient(srv.user+"@"+host, "", []string{"-p", port})
	c.cfgOverride = &ResolvedConfig{
		Target:                srv.user + "@" + host,
		HostName:              host,
		Port:                  port,
		User:                  srv.user,
		IdentitiesOnly:        true,
		StrictHostKeyChecking: strict,
		UserKnownHostsFiles:   []string{kh},
		ServerAliveInterval:   30 * time.Second,
		ServerAliveCountMax:   3,
		ConnectTimeout:        5 * time.Second,
	}
	return c
}

// TestPasswordSSHSharesSingleConnection proves that a password-authenticated
// SSH tab shares ONE single TCP/SSH connection across:
//  1. the interactive PTY shell (with password typed in the terminal),
//  2. SFTP filesystem operations via vfs.SSHFS (explorer & editor),
//  3. exec / exec-with-stdin channels (git panel & mux probes), and
//  4. a second shell channel (split pane / new tab on the same host).
func TestPasswordSSHSharesSingleConnection(t *testing.T) {
	srv := startFakeSSHServer(t, "alice", "s3cr3t!")
	kh := filepath.Join(t.TempDir(), "known_hosts")

	pool := NewPool()
	client := testClientForServer(srv, "ask", kh)
	pool.Register(client)

	// Open the first interactive shell stream (drives Dial + terminal prompts).
	stream := NewShellStream(client, 100, 30, true, nil)
	defer stream.Close()

	// Collect terminal output asynchronously.
	var outMu sync.Mutex
	var outBuf bytes.Buffer
	outStr := func() string {
		outMu.Lock()
		defer outMu.Unlock()
		return outBuf.String()
	}
	outCh := make(chan string, 64)
	go func() {
		buf := make([]byte, 512)
		for {
			n, err := stream.Read(buf)
			if n > 0 {
				s := string(buf[:n])
				outMu.Lock()
				outBuf.WriteString(s)
				outMu.Unlock()
				outCh <- s
			}
			if err != nil {
				close(outCh)
				return
			}
		}
	}()

	waitFor := func(substr string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		var acc string
		for {
			if strings.Contains(acc, substr) || strings.Contains(outStr(), substr) {
				return
			}
			select {
			case chunk, ok := <-outCh:
				if !ok {
					t.Fatalf("stream closed before %q; output=%q", substr, outStr())
				}
				acc += chunk
			case <-deadline:
				t.Fatalf("timeout waiting for %q; output=%q", substr, outStr())
			}
		}
	}

	// 1. Host key prompt -> answer "yes" (persisted to known_hosts).
	waitFor("continue connecting (yes/no)?")
	_, _ = stream.Write([]byte("yes\r"))

	// 2. Password prompt -> type password (with bracketed paste wrapper test!).
	waitFor("password:")
	_, _ = stream.Write([]byte("\x1b[200~s3cr3t!\x1b[201~\r"))

	// 3. Remote shell prompt arrives and client.Ready() closes with nil error.
	waitFor("welcome$ ")
	select {
	case <-client.Ready():
	case <-time.After(3 * time.Second):
		t.Fatal("client.Ready did not close")
	}
	if err := client.Err(); err != nil {
		t.Fatalf("client.Err = %v", err)
	}
	if !client.Alive() {
		t.Fatal("client not alive")
	}

	// Verify known_hosts recorded the host key.
	khData, err := os.ReadFile(kh)
	if err != nil || len(khData) == 0 {
		t.Fatalf("known_hosts not written: err=%v data=%q", err, khData)
	}

	// 4. Mount vfs.SSHFS over the SAME shared client (no second auth!).
	fsys := vfs.NewSSHWithBackend(client.Host, client.Args, client)
	rootPosix := filepath.ToSlash(srv.rootDir)
	if !strings.HasPrefix(rootPosix, "/") {
		rootPosix = "/" + rootPosix
	}

	ents, err := fsys.ReadDir(rootPosix)
	if err != nil {
		t.Fatalf("ReadDir over shared SSH failed: %v", err)
	}
	names := map[string]bool{}
	for _, e := range ents {
		names[e.Name] = e.Dir
	}
	if !names["sub"] || names["hello.txt"] {
		t.Fatalf("unexpected ReadDir entries: %+v", ents)
	}

	// Read, ReadRange, Write, Stat, MkdirAll, Rename, Remove, ReadTo, WriteFrom.
	helloPath := rootPosix + "/hello.txt"
	got, err := fsys.Read(helloPath)
	if err != nil || string(got) != "hello world\nsecond line\n" {
		t.Fatalf("Read = %q err=%v", got, err)
	}
	rng, err := fsys.ReadRange(helloPath, 6, 5)
	if err != nil || string(rng) != "world" {
		t.Fatalf("ReadRange = %q err=%v", rng, err)
	}
	newDir := rootPosix + "/created/dir"
	if err := fsys.MkdirAll(newDir); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	newFile := newDir + "/note.txt"
	if err := fsys.Write(newFile, []byte("from-editor")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	var dl bytes.Buffer
	if err := fsys.ReadTo(newFile, &dl); err != nil || dl.String() != "from-editor" {
		t.Fatalf("ReadTo = %q err=%v", dl.String(), err)
	}
	upFile := newDir + "/up.txt"
	if err := fsys.WriteFrom(upFile, strings.NewReader("uploaded-stream")); err != nil {
		t.Fatalf("WriteFrom: %v", err)
	}
	st, err := fsys.Stat(upFile)
	if err != nil || st.Size != int64(len("uploaded-stream")) {
		t.Fatalf("Stat = %+v err=%v", st, err)
	}
	renFile := newDir + "/renamed.txt"
	if err := fsys.Rename(upFile, renFile); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if err := fsys.Remove(rootPosix + "/created"); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	// 5. Exec and ExecStdin over the SAME shared client (git / mux).
	out, err := fsys.ExecStdin("cat-stdin", []byte("commit-msg"), 5*time.Second)
	if err != nil || string(out) != "got:commit-msg" {
		t.Fatalf("ExecStdin = %q err=%v", out, err)
	}
	if _, err := fsys.Exec("fail-stderr", 5*time.Second); err == nil || !strings.Contains(err.Error(), "boom error") {
		t.Fatalf("Exec stderr folding failed: %v", err)
	}

	// 6. Second shell channel on the SAME pooled client (split pane: no password!).
	gotPool := pool.Get(client.Host, client.Args)
	if gotPool != client {
		t.Fatalf("pool did not return live client")
	}
	stream2 := NewShellStream(gotPool, 80, 24, false, nil)
	defer stream2.Close()
	buf2 := make([]byte, 64)
	n2, err := stream2.Read(buf2)
	if err != nil || !strings.Contains(string(buf2[:n2]), "welcome$") {
		t.Fatalf("second shell channel failed: %q err=%v", buf2[:n2], err)
	}

	// 7. THE CORE INVARIANT: the server saw EXACTLY ONE TCP/SSH connection!
	if got := srv.connCount.Load(); got != 1 {
		t.Fatalf("server accepted %d SSH connections, want 1 (single shared connection)", got)
	}

	// Close pool cleanly.
	pool.CloseAll()
	if client.Alive() {
		t.Fatal("client still alive after CloseAll")
	}
}

// TestSilentDialReturnsErrAuthRequiredAndStaticPasswordConnects verifies the
// inline-SSH fallback flow: silent probe detects password auth is required,
// then StaticPasswordPrompter authenticates cleanly.
func TestSilentDialReturnsErrAuthRequiredAndStaticPasswordConnects(t *testing.T) {
	srv := startFakeSSHServer(t, "bob", "pw-42")
	kh := filepath.Join(t.TempDir(), "known_hosts")

	silent := testClientForServer(srv, "no", kh)
	err := silent.Dial(context.Background(), nil)
	if !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("silent dial err = %v, want ErrAuthRequired", err)
	}

	withPW := testClientForServer(srv, "no", kh)
	defer withPW.Close()
	if err := withPW.Dial(context.Background(), NewStaticPasswordPrompter("pw-42")); err != nil {
		t.Fatalf("static password dial failed: %v", err)
	}
	if !withPW.Alive() {
		t.Fatal("client not alive after password dial")
	}
	out, err := withPW.Exec("ping", 5*time.Second)
	if err != nil || string(out) != "ok:ping" {
		t.Fatalf("Exec = %q err=%v", out, err)
	}
}

func TestResolveFallbackConfigFlags(t *testing.T) {
	cfg := defaultConfig("deploy@10.0.0.5")
	applyFallbackConfig(cfg, "deploy@10.0.0.5", []string{"-p", "2222", "-J", "bastion", "-o", "StrictHostKeyChecking=no"})
	finalizeConfig(cfg)
	if cfg.User != "deploy" || cfg.HostName != "10.0.0.5" || cfg.Port != "2222" || cfg.ProxyJump != "bastion" || cfg.StrictHostKeyChecking != "no" {
		t.Fatalf("unexpected resolved config: %+v", cfg)
	}
	if cfg.Address() != "10.0.0.5:2222" {
		t.Fatalf("Address = %q", cfg.Address())
	}
}

func TestClientDialTCPTunnel(t *testing.T) {
	srv := startFakeSSHServer(t, "alice", "pw")
	kh := filepath.Join(t.TempDir(), "known_hosts")

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(nc net.Conn) {
				defer nc.Close()
				_, _ = io.Copy(nc, nc)
			}(c)
		}
	}()

	cli := testClientForServer(srv, "no", kh)
	defer cli.Close()
	if err := cli.Dial(context.Background(), NewStaticPasswordPrompter("pw")); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := cli.DialTCP(ctx, echoLn.Addr().String())
	if err != nil {
		t.Fatalf("DialTCP: %v", err)
	}
	defer conn.Close()

	if _, err := io.WriteString(conn, "ping-tunnel"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 32)
	n, err := conn.Read(buf)
	if err != nil || string(buf[:n]) != "ping-tunnel" {
		t.Fatalf("tunnel read = %q err=%v", buf[:n], err)
	}
}
