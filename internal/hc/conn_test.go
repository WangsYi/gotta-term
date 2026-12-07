package hc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

type testWriteCloser struct {
	wrote chan struct{}
}

func (w *testWriteCloser) Write(p []byte) (int, error) {
	if w.wrote != nil {
		select {
		case w.wrote <- struct{}{}:
		default:
		}
	}
	return len(p), nil
}

func (*testWriteCloser) Close() error { return nil }

// A connection names where the core is, and the command line follows:
// the local hc, or hc on a machine reached over ssh or wsl — where our
// hc is not involved at all. The far lines carry the PATH prefix that
// makes ~/.local/bin, where DeployLinux installs, reachable at all.
func TestConnectCmdTargets(t *testing.T) {
	args := []string{"connect"}

	// This machine: the local hc.
	got := hcConnectCmd(Options{Bin: "my-hc"}, args)
	if len(got.Args) != 2 || got.Args[0] != "my-hc" || got.Args[1] != "connect" {
		t.Fatalf("local = %v", got.Args)
	}

	// A machine the core knows: the same hc, with the name along.
	got = hcConnectCmd(Options{Bin: "my-hc", Machine: "ubuntu-vm"}, args)
	if len(got.Args) != 2 {
		t.Fatalf("machine = %v", got.Args)
	}
	if env := strings.Join(got.Env, ";"); !strings.Contains(env, "HC_MACHINE=ubuntu-vm") {
		t.Fatalf("machine env = %v", got.Env)
	}

	// A hop over ssh: remote hc, our own is not started. ssh joins the
	// arguments into one line, so the shell runs it quoted.
	got = hcConnectCmd(Options{Via: "dev@box"}, args)
	remote := got.Args[len(got.Args)-1]
	if !strings.Contains(remote, "exec hc connect") || !strings.Contains(remote, "$HOME/.local/bin") {
		t.Fatalf("ssh = %v", got.Args)
	}

	// A WSL distro, the same way — as its own arguments.
	got = hcConnectCmd(Options{Wsl: "Ubuntu-22.04"}, args)
	line := got.Args[len(got.Args)-1]
	if !strings.Contains(line, "exec hc connect") || !strings.Contains(line, "$HOME/.local/bin") {
		t.Fatalf("wsl = %v", got.Args)
	}

	// The session is a flag on the far side too, and a name with a
	// space travels safely quoted inside SSHShCommand.
	got = hcConnectCmd(Options{Via: "box", Session: "my work"}, []string{"connect", "--session", "my work"})
	remote = got.Args[len(got.Args)-1]
	far := FarHCLine([]string{"connect", "--session", "my work"})
	if !strings.Contains(far, "--session 'my work'") || !strings.Contains(far, "HC_SESSION='my work'") {
		t.Fatalf("far = %q", far)
	}
	if want := SSHShCommand(far); remote != want {
		t.Fatalf("ssh session = %q, want %q", remote, want)
	}

	// The local hc is a console binary: spawned bare it opens a console
	// window for the moment it runs, twice on every start when a version
	// check comes with it. And the core it may start runs the shells, so
	// the shell crash guard travels in its environment.
	got = hcConnectCmd(Options{Bin: "my-hc"}, args)
	if got.SysProcAttr == nil {
		t.Fatal("the local hc runs with a visible console window")
	}
	if env := strings.Join(got.Env, ";"); !strings.Contains(env, "POWERSHELL_UPDATECHECK=Off") {
		t.Fatalf("local env = %v", got.Env)
	}
}

func TestHelloPlainHonorsContextWhileWaitingForLine(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	c := &Conn{in: &testWriteCloser{}}
	done := make(chan error, 1)
	go func() {
		done <- c.helloPlain(ctx, bufio.NewReader(r))
	}()

	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("hello error = %v, want context deadline", err)
		}
	case <-time.After(time.Second):
		t.Fatal("hello did not return after its context expired")
	}
}

// The core answers hello and starts framing in one write: the reply
// line and the first frames arrive together. helloPlain must hand br
// to readFrames with every framed byte intact — a line reader that
// keeps reading after the reply eats into the stream and desyncs it
// (the "frame payload over the limit" error).
func TestHelloPlainHandsFramedBytesIntactToReadFrames(t *testing.T) {
	reply := `{"jsonrpc":"2.0","id":1,"result":{"framed":true,"version":"test"}}` + "\n"
	var frame [frameHeaderSize + 3]byte
	binary.LittleEndian.PutUint32(frame[0:4], 7)
	frame[4] = 1
	binary.LittleEndian.PutUint32(frame[5:9], 3)
	copy(frame[frameHeaderSize:], "abc")

	r, w := io.Pipe()
	defer r.Close()
	go func() {
		var buf bytes.Buffer
		buf.WriteString(reply)
		buf.Write(frame[:])
		_, _ = w.Write(buf.Bytes())
	}()

	c := &Conn{in: &testWriteCloser{}}
	br := bufio.NewReader(r)
	if err := c.helloPlain(context.Background(), br); err != nil {
		t.Fatalf("hello: %v", err)
	}
	type got struct {
		hdr header
		err error
	}
	ch := make(chan got, 1)
	go func() {
		hdr, err := readHeader(br)
		ch <- got{hdr, err}
	}()
	var g got
	select {
	case g = <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("the first frame after hello never parsed: the line reader ate framed bytes")
	}
	if g.err != nil {
		t.Fatalf("frame header after hello: %v", g.err)
	}
	if g.hdr.channel != 7 || g.hdr.kind != 1 || g.hdr.length != 3 {
		t.Fatalf("header = %+v, want channel 7 kind 1 length 3", g.hdr)
	}
	payload := make([]byte, g.hdr.length)
	if _, err := io.ReadFull(br, payload); err != nil || string(payload) != "abc" {
		t.Fatalf("payload = %q err %v", payload, err)
	}
}

func TestReadHeaderRejectsOversizedPayload(t *testing.T) {
	var raw [frameHeaderSize]byte
	binary.LittleEndian.PutUint32(raw[5:], uint32(maxFramePayloadSize+1))
	if _, err := readHeader(bytes.NewReader(raw[:])); err == nil {
		t.Fatal("readHeader accepted a frame larger than the payload limit")
	}
}

func TestFarHCLineAutoStartAndQuoting(t *testing.T) {
	line := FarHCLine([]string{"connect", "--session", "it's a test"})
	for _, want := range []string{
		"command -v hc >/dev/null 2>&1",
		"hc server status --session 'it'\\''s a test' </dev/null >/dev/null 2>&1",
		"hc server start --session 'it'\\''s a test' </dev/null >/dev/null 2>&1 || hc server restart --session 'it'\\''s a test' </dev/null >/dev/null 2>&1",
		"HC_SESSION='it'\\''s a test'",
		"exec hc connect --session 'it'\\''s a test'",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("FarHCLine missing %q in:\n%s", want, line)
		}
	}
	shCmd := SSHShCommand(line)
	if !strings.HasPrefix(shCmd, "sh -c '") || !strings.HasSuffix(shCmd, "'") {
		t.Fatalf("SSHShCommand = %q", shCmd)
	}
}

func TestConnSetOnClose(t *testing.T) {
	c := &Conn{
		in:      &testWriteCloser{},
		pending: map[int64]chan response{},
		streams: map[uint32]*Stream{},
	}
	fired := make(chan error, 1)
	c.SetOnClose(func(err error) { fired <- err })
	c.terminate(errors.New("eof"))
	select {
	case err := <-fired:
		if err == nil || err.Error() != "eof" {
			t.Fatalf("onClose err = %v, want eof", err)
		}
	case <-time.After(time.Second):
		t.Fatal("SetOnClose did not fire on terminate")
	}

	// Registering after terminate fires immediately.
	late := make(chan error, 1)
	c.SetOnClose(func(err error) { late <- err })
	select {
	case err := <-late:
		if err == nil || err.Error() != "eof" {
			t.Fatalf("late onClose err = %v, want eof", err)
		}
	case <-time.After(time.Second):
		t.Fatal("SetOnClose did not fire when registered after close")
	}
}

func TestCloseFailsPendingCall(t *testing.T) {
	writer := &testWriteCloser{wrote: make(chan struct{}, 1)}
	c := &Conn{
		in:      writer,
		pending: map[int64]chan response{},
		streams: map[uint32]*Stream{},
	}
	result := make(chan error, 1)
	go func() {
		result <- c.Call(context.Background(), "pending", nil, nil)
	}()
	select {
	case <-writer.wrote:
	case <-time.After(time.Second):
		t.Fatal("call was not written")
	}
	if err := c.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("pending call succeeded after the connection closed")
		}
	case <-time.After(time.Second):
		t.Fatal("pending call did not return after the connection closed")
	}
}

func TestFarHCLineNoAutoStart(t *testing.T) {
	line := farHCLine([]string{"connect", "--session", "it's a test"}, false)
	for _, want := range []string{
		"hc server status --session 'it'\\''s a test' </dev/null >/dev/null 2>&1",
		`echo "hc server is not running" >&2; exit 1`,
		"exec hc connect --session 'it'\\''s a test'",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("farHCLine(autoStart=false) missing %q in:\n%s", want, line)
		}
	}
	for _, forbid := range []string{"hc server start", "hc server restart"} {
		if strings.Contains(line, forbid) {
			t.Fatalf("farHCLine(autoStart=false) must not contain %q in:\n%s", forbid, line)
		}
	}
	if !IsServerStopped(ErrServerStopped) {
		t.Fatal("IsServerStopped(ErrServerStopped) = false, want true")
	}
	if !IsServerStopped(fmt.Errorf("EOF (hc server is not running)")) {
		t.Fatal("IsServerStopped(wrapped message) = false, want true")
	}
	if IsServerStopped(errors.New("connection timeout")) {
		t.Fatal("IsServerStopped(timeout) = true, want false")
	}
}
