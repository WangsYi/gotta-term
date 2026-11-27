package session

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestPipeImmediateCloseBeforeConnect(t *testing.T) {
	for i := 0; i < 20; i++ {
		s := &Session{
			nonce: fmt.Sprintf("test-%d-%d", time.Now().UnixNano(), i),
			done:  make(chan struct{}),
		}
		s.startPipe()

		closed := make(chan struct{})
		go func() {
			s.Close()
			close(closed)
		}()

		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatalf("iteration %d: Session.Close hung before pipe connect", i)
		}
		select {
		case <-s.pipeReady:
		case <-time.After(5 * time.Second):
			t.Fatalf("iteration %d: pipeReady did not close", i)
		}
	}
}

func TestPipeWriteAndClose(t *testing.T) {
	s := &Session{
		nonce: fmt.Sprintf("write-%d", time.Now().UnixNano()),
		done:  make(chan struct{}),
	}
	s.startPipe()

	client, err := os.Open(`\\.\pipe\gotta-` + s.nonce)
	if err != nil {
		s.Close()
		t.Fatalf("open named pipe client: %v", err)
	}

	if err := s.writeCommand("echo hello"); err != nil {
		_ = client.Close()
		s.Close()
		t.Fatalf("writeCommand: %v", err)
	}

	lineCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(client)
		if sc.Scan() {
			lineCh <- sc.Text()
			return
		}
		if err := sc.Err(); err != nil {
			errCh <- err
			return
		}
		errCh <- fmt.Errorf("unexpected EOF")
	}()

	var rawLine string
	select {
	case rawLine = <-lineCh:
	case err := <-errCh:
		_ = client.Close()
		s.Close()
		t.Fatalf("read from pipe client: %v", err)
	case <-time.After(5 * time.Second):
		_ = client.Close()
		s.Close()
		t.Fatal("timed out waiting for command on named pipe")
	}

	decoded, err := base64.StdEncoding.DecodeString(rawLine)
	if err != nil {
		_ = client.Close()
		s.Close()
		t.Fatalf("decode base64 line %q: %v", rawLine, err)
	}
	if string(decoded) != "echo hello" {
		_ = client.Close()
		s.Close()
		t.Fatalf("decoded command = %q, want %q", decoded, "echo hello")
	}

	_ = client.Close()
	closed := make(chan struct{})
	go func() {
		s.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Session.Close hung after client closed")
	}
	select {
	case <-s.pipeReady:
	case <-time.After(5 * time.Second):
		t.Fatal("pipeReady did not close after Session.Close")
	}
}

func TestSessionImmediateCloseDoesNotHang(t *testing.T) {
	for i := 0; i < 3; i++ {
		s, err := New(80, 24)
		if err != nil {
			t.Fatalf("iteration %d: session.New: %v", i, err)
		}
		done := make(chan struct{})
		go func() {
			s.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("iteration %d: Session.Close hung on immediate teardown", i)
		}
	}
}
