package voice

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

const defaultSherpaIdleTTL = 5 * time.Minute

type sherpaServer struct {
	key        string
	binPath    string
	args       []string
	addr       string
	cmd        *exec.Cmd
	lastUsed   time.Time
	idleTimer  *time.Timer
	mu         sync.Mutex
	starting   bool
	waiters    []chan struct{}
}

var (
	sherpaPoolMu sync.Mutex
	sherpaPool   = map[string]*sherpaServer{}
)

// StopAllSherpaServers terminates all warm resident sherpa-onnx WebSocket sidecars.
func StopAllSherpaServers() {
	sherpaPoolMu.Lock()
	servers := make([]*sherpaServer, 0, len(sherpaPool))
	for k, s := range sherpaPool {
		servers = append(servers, s)
		delete(sherpaPool, k)
	}
	sherpaPoolMu.Unlock()
	for _, s := range servers {
		s.stop()
	}
}

func (s *sherpaServer) stop() {
	s.mu.Lock()
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	cmd := s.cmd
	s.cmd = nil
	s.addr = ""
	s.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}
}

func ensureSherpaServer(key, binPath string, baseArgs []string) (string, error) {
	sherpaPoolMu.Lock()
	srv, ok := sherpaPool[key]
	if !ok {
		srv = &sherpaServer{key: key, binPath: binPath, args: append([]string(nil), baseArgs...)}
		sherpaPool[key] = srv
	}
	sherpaPoolMu.Unlock()

	srv.mu.Lock()
	// Fast path: already running and listening.
	if srv.cmd != nil && srv.addr != "" {
		if srv.cmd.ProcessState == nil {
			srv.lastUsed = time.Now()
			srv.resetIdleLocked()
			addr := srv.addr
			srv.mu.Unlock()
			if conn, err := net.DialTimeout("tcp", addr, 250*time.Millisecond); err == nil {
				_ = conn.Close()
				return addr, nil
			}
			// Dead socket — fall through to restart.
			srv.mu.Lock()
			if srv.cmd != nil && srv.cmd.Process != nil {
				_ = srv.cmd.Process.Kill()
				_, _ = srv.cmd.Process.Wait()
			}
			srv.cmd = nil
			srv.addr = ""
		} else {
			srv.cmd = nil
			srv.addr = ""
		}
	}

	// Wait if another goroutine is currently launching the server.
	if srv.starting {
		ch := make(chan struct{})
		srv.waiters = append(srv.waiters, ch)
		srv.mu.Unlock()
		<-ch
		srv.mu.Lock()
		addr := srv.addr
		srv.mu.Unlock()
		if addr == "" {
			return "", fmt.Errorf("sherpa-onnx server failed to start")
		}
		return addr, nil
	}

	srv.starting = true
	srv.mu.Unlock()

	finish := func(addr string, err error) (string, error) {
		srv.mu.Lock()
		srv.starting = false
		if err == nil {
			srv.addr = addr
			srv.lastUsed = time.Now()
			srv.resetIdleLocked()
		} else {
			if srv.cmd != nil && srv.cmd.Process != nil {
				_ = srv.cmd.Process.Kill()
				_, _ = srv.cmd.Process.Wait()
			}
			srv.cmd = nil
			srv.addr = ""
		}
		waiters := srv.waiters
		srv.waiters = nil
		srv.mu.Unlock()
		for _, ch := range waiters {
			close(ch)
		}
		return addr, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return finish("", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	args := append(append([]string(nil), baseArgs...), fmt.Sprintf("--port=%d", port))
	cmd := exec.Command(binPath, args...)
	hideConsoleWindow(cmd)
	var errBuf strings.Builder
	cmd.Stderr = &limitedWriter{buf: &errBuf, max: 4096}
	if err := cmd.Start(); err != nil {
		return finish("", err)
	}
	srv.mu.Lock()
	srv.cmd = cmd
	srv.mu.Unlock()

	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()

	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			return finish("", fmt.Errorf("sherpa-onnx server exited early: %s", strings.TrimSpace(errBuf.String())))
		default:
		}
		if conn, derr := net.DialTimeout("tcp", addr, 150*time.Millisecond); derr == nil {
			_ = conn.Close()
			return finish(addr, nil)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return finish("", fmt.Errorf("timed out waiting for sherpa-onnx server on %s", addr))
}

func (s *sherpaServer) resetIdleLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
	}
	key := s.key
	s.idleTimer = time.AfterFunc(defaultSherpaIdleTTL, func() {
		sherpaPoolMu.Lock()
		cur := sherpaPool[key]
		if cur != s {
			sherpaPoolMu.Unlock()
			return
		}
		s.mu.Lock()
		idle := time.Since(s.lastUsed) >= defaultSherpaIdleTTL
		s.mu.Unlock()
		if !idle {
			sherpaPoolMu.Unlock()
			return
		}
		delete(sherpaPool, key)
		sherpaPoolMu.Unlock()
		s.stop()
	})
}

type limitedWriter struct {
	buf *strings.Builder
	max int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if rem := w.max - w.buf.Len(); rem > 0 {
		if len(p) > rem {
			w.buf.Write(p[:rem])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

// --- Minimal zero-dep RFC 6455 loopback WebSocket client ---

type wsConn struct {
	conn net.Conn
	br   *bufio.Reader
	mu   sync.Mutex
}

func dialLocalWS(addr string, timeout time.Duration) (*wsConn, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, err
	}
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	var keyBytes [16]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		_ = conn.Close()
		return nil, err
	}
	secKey := base64.StdEncoding.EncodeToString(keyBytes[:])
	req := fmt.Sprintf("GET / HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", addr, secKey)
	if _, err := conn.Write([]byte(req)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket handshake HTTP %d", resp.StatusCode)
	}
	h := sha1.Sum([]byte(secKey + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	wantAccept := base64.StdEncoding.EncodeToString(h[:])
	if got := strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Accept")); got != wantAccept {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket bad accept header")
	}
	_ = conn.SetDeadline(time.Time{})
	return &wsConn{conn: conn, br: br}, nil
}

func (w *wsConn) Close() error {
	return w.conn.Close()
}

func (w *wsConn) sendFrame(opcode byte, payload []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	var hdr [14]byte
	hdr[0] = 0x80 | opcode
	n := len(payload)
	hl := 2
	switch {
	case n < 126:
		hdr[1] = 0x80 | byte(n)
	case n <= 0xFFFF:
		hdr[1] = 0x80 | 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		hl = 4
	default:
		hdr[1] = 0x80 | 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		hl = 10
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	copy(hdr[hl:hl+4], mask[:])
	hl += 4

	if _, err := w.conn.Write(hdr[:hl]); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ mask[i&3]
	}
	_, err := w.conn.Write(masked)
	return err
}

func (w *wsConn) SendBinary(p []byte) error { return w.sendFrame(0x2, p) }
func (w *wsConn) SendText(s string) error   { return w.sendFrame(0x1, []byte(s)) }

func (w *wsConn) ReadText(timeout time.Duration) (string, error) {
	if timeout > 0 {
		_ = w.conn.SetReadDeadline(time.Now().Add(timeout))
	} else {
		_ = w.conn.SetReadDeadline(time.Time{})
	}
	var msgBuf []byte
	for {
		var h2 [2]byte
		if _, err := io.ReadFull(w.br, h2[:]); err != nil {
			return "", err
		}
		fin := h2[0]&0x80 != 0
		op := h2[0] & 0x0F
		masked := h2[1]&0x80 != 0
		plen := int64(h2[1] & 0x7F)
		switch plen {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(w.br, ext[:]); err != nil {
				return "", err
			}
			plen = int64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(w.br, ext[:]); err != nil {
				return "", err
			}
			plen = int64(binary.BigEndian.Uint64(ext[:]))
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(w.br, mask[:]); err != nil {
				return "", err
			}
		}
		data := make([]byte, plen)
		if plen > 0 {
			if _, err := io.ReadFull(w.br, data); err != nil {
				return "", err
			}
			if masked {
				for i := range data {
					data[i] ^= mask[i&3]
				}
			}
		}
		switch op {
		case 0x9: // Ping -> Pong
			_ = w.sendFrame(0xA, data)
		case 0xA: // Pong
			continue
		case 0x8: // Close
			return "", io.EOF
		case 0x1, 0x2, 0x0:
			msgBuf = append(msgBuf, data...)
			if fin {
				return string(msgBuf), nil
			}
		}
	}
}

// pcm16ToFloat32Bytes converts mono PCM16 into little-endian float32 [-1, 1],
// linearly resampling when srcRate differs from dstRate.
func pcm16ToFloat32Bytes(pcm []int16, srcRate, dstRate int) []byte {
	if len(pcm) == 0 {
		return nil
	}
	if srcRate <= 0 {
		srcRate = DefaultSampleRate
	}
	if dstRate <= 0 {
		dstRate = srcRate
	}
	if srcRate == dstRate {
		out := make([]byte, len(pcm)*4)
		for i, s := range pcm {
			binary.LittleEndian.PutUint32(out[i*4:], math.Float32bits(float32(s)/32768.0))
		}
		return out
	}
	ratio := float64(srcRate) / float64(dstRate)
	dstLen := int(math.Round(float64(len(pcm)) / ratio))
	if dstLen < 1 {
		dstLen = 1
	}
	out := make([]byte, dstLen*4)
	for i := 0; i < dstLen; i++ {
		pos := float64(i) * ratio
		idx := int(pos)
		frac := float32(pos - float64(idx))
		s0 := float32(pcm[min(idx, len(pcm)-1)]) / 32768.0
		s1 := float32(pcm[min(idx+1, len(pcm)-1)]) / 32768.0
		v := s0 + (s1-s0)*frac
		binary.LittleEndian.PutUint32(out[i*4:], math.Float32bits(v))
	}
	return out
}

// findSherpaBinary locates a sherpa-onnx executable under dir, preferring
// newer versioned subdirectories (e.g. sherpa-onnx-v2.0.4-... over v1.10.46-...).
func findSherpaBinary(dir, baseName string) string {
	exe := baseName
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	var cands []string
	if matches, _ := filepath.Glob(filepath.Join(dir, "sherpa-onnx-*", "bin", exe)); len(matches) > 0 {
		sort.Slice(matches, func(i, j int) bool {
			return strings.ToLower(matches[i]) > strings.ToLower(matches[j])
		})
		cands = append(cands, matches...)
	}
	cands = append(cands, filepath.Join(dir, "bin", exe), filepath.Join(dir, exe))
	for _, c := range cands {
		if pathExistsFile(c) {
			return c
		}
	}
	return ""
}

func pathExistsFile(p string) bool {
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func parseSherpaJSONText(raw string) (text string, segment int, hasSegment bool, ok bool) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "{") {
		return "", 0, false, false
	}
	var obj struct {
		Text    string `json:"text"`
		Segment *int   `json:"segment"`
	}
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return "", 0, false, false
	}
	if obj.Segment != nil {
		return strings.TrimSpace(obj.Text), *obj.Segment, true, true
	}
	return strings.TrimSpace(obj.Text), 0, false, true
}
