package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRPCFraming(t *testing.T) {
	body := `{"jsonrpc":"2.0","method":"test","params":{"a":"世界🚀"}}`
	wire := fmt.Sprintf("Content-Type: application/vscode-jsonrpc; charset=utf-8\r\ncontent-length: %d\r\n\r\n%s", len(body), body)
	r := bufio.NewReader(strings.NewReader(wire))

	got, err := ReadRPCMessage(r)
	if err != nil {
		t.Fatalf("ReadRPCMessage: %v", err)
	}
	if string(got) != body {
		t.Fatalf("ReadRPCMessage = %q, want %q", string(got), body)
	}

	var buf bytes.Buffer
	if err := WriteRPCMessage(&buf, []byte(body)); err != nil {
		t.Fatalf("WriteRPCMessage: %v", err)
	}
	back, err := ReadRPCMessage(bufio.NewReader(&buf))
	if err != nil || string(back) != body {
		t.Fatalf("Write/Read roundtrip = %q, err=%v", string(back), err)
	}
}

func TestRPCConn_ConcurrentMultiplexingAndOrder(t *testing.T) {
	clientEnd, serverEnd := NewPipePair()

	var (
		notifMu sync.Mutex
		notifs  []int
		notifWg sync.WaitGroup
	)
	const totalNotifs = 40
	notifWg.Add(totalNotifs)

	clientConn := NewConn(clientEnd, RPCHandlerFuncs{
		OnRequest: func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			if method == "client/echo" {
				var p map[string]string
				_ = json.Unmarshal(params, &p)
				return map[string]string{"echoed": p["msg"]}, nil
			}
			if method == "client/nilResult" {
				return nil, nil
			}
			return nil, &RPCError{Code: ErrCodeMethodNotFound, Message: "unknown"}
		},
		OnNotification: func(method string, params json.RawMessage) {
			if method == "seq/event" {
				var p struct {
					Seq int `json:"seq"`
				}
				_ = json.Unmarshal(params, &p)
				notifMu.Lock()
				notifs = append(notifs, p.Seq)
				notifMu.Unlock()
				notifWg.Done()
			}
		},
	})
	serverConn := NewConn(serverEnd, RPCHandlerFuncs{
		OnRequest: func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			if method == "math/square" {
				var p struct {
					N     int `json:"n"`
					Delay int `json:"delay"`
				}
				_ = json.Unmarshal(params, &p)
				// Reverse delay so responses return out-of-order.
				time.Sleep(time.Duration(p.Delay) * time.Millisecond)
				return map[string]int{"val": p.N * p.N}, nil
			}
			if method == "fail/me" {
				return nil, &RPCError{Code: ErrCodeInvalidParams, Message: "bad input"}
			}
			return nil, &RPCError{Code: ErrCodeMethodNotFound, Message: "no such method"}
		},
	})

	clientConn.Start()
	serverConn.Start()
	defer func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	}()

	// 1. Concurrent client -> server requests returning out-of-order.
	const N = 20
	var wg sync.WaitGroup
	for i := 1; i <= N; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			var res struct {
				Val int `json:"val"`
			}
			err := clientConn.Call(context.Background(), "math/square", map[string]int{
				"n":     n,
				"delay": (N - n) % 5,
			}, &res)
			if err != nil {
				t.Errorf("square(%d) err: %v", n, err)
				return
			}
			if res.Val != n*n {
				t.Errorf("square(%d) = %d, want %d", n, res.Val, n*n)
			}
		}(i)
	}
	wg.Wait()

	// 2. RPC error propagation.
	err := clientConn.Call(context.Background(), "fail/me", nil, nil)
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != ErrCodeInvalidParams {
		t.Fatalf("expected RPCError(%d), got %v", ErrCodeInvalidParams, err)
	}

	// 3. Server -> client requests (including nil result).
	var echoRes map[string]string
	if err := serverConn.Call(context.Background(), "client/echo", map[string]string{"msg": "ping"}, &echoRes); err != nil {
		t.Fatalf("server->client echo: %v", err)
	}
	if echoRes["echoed"] != "ping" {
		t.Fatalf("echoRes = %+v", echoRes)
	}
	if err := serverConn.Call(context.Background(), "client/nilResult", nil, nil); err != nil {
		t.Fatalf("server->client nilResult: %v", err)
	}

	// 4. Ordered notification delivery.
	for i := 0; i < totalNotifs; i++ {
		if err := serverConn.Notify("seq/event", map[string]int{"seq": i}); err != nil {
			t.Fatalf("Notify(%d): %v", i, err)
		}
	}
	notifWg.Wait()
	notifMu.Lock()
	if len(notifs) != totalNotifs {
		t.Fatalf("got %d notifs, want %d", len(notifs), totalNotifs)
	}
	for i := 0; i < totalNotifs; i++ {
		if notifs[i] != i {
			t.Fatalf("out-of-order notification at index %d: got %d", i, notifs[i])
		}
	}
	notifMu.Unlock()
}

func TestRPCConn_CancellationAndClose(t *testing.T) {
	clientEnd, serverEnd := NewPipePair()

	cancelledCh := make(chan struct{}, 1)
	startedCh := make(chan struct{}, 1)

	serverConn := NewConn(serverEnd, RPCHandlerFuncs{
		OnRequest: func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			if method == "slow/op" {
				startedCh <- struct{}{}
				<-ctx.Done()
				cancelledCh <- struct{}{}
				return nil, ctx.Err()
			}
			return nil, nil
		},
	})
	clientConn := NewConn(clientEnd, nil)
	serverConn.Start()
	clientConn.Start()

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- clientConn.Call(ctx, "slow/op", nil, nil)
	}()

	<-startedCh
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cancelled Call to return")
	}

	// Server's handler ctx must have been cancelled via $/cancelRequest!
	select {
	case <-cancelledCh:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive $/cancelRequest cancellation")
	}

	// Closing serverEnd wakes pending calls cleanly.
	pendingErrCh := make(chan error, 1)
	go func() {
		pendingErrCh <- clientConn.Call(context.Background(), "slow/op", nil, nil)
	}()
	<-startedCh
	_ = serverConn.Close()

	select {
	case err := <-pendingErrCh:
		if err == nil {
			t.Fatal("expected error when peer closes connection")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending Call hung after peer closed")
	}
	_ = clientConn.Close()
}
