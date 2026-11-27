package session

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
)

// feedLog replays a GOTTA_RAW log (each line: "<n> "<bytes>"") through a
// session parser the way the route goroutine would, then returns block
// output texts.
func feedLog(t *testing.T, path string, chunkByChunk bool) []*Block {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Skip("no golden:", err)
	}
	defer f.Close()
	var chunks []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		i := strings.IndexByte(line, ' ')
		if i < 0 {
			continue
		}
		q, err := strconv.Unquote(strings.TrimSpace(line[i+1:]))
		if err != nil {
			continue
		}
		chunks = append(chunks, q)
	}
	var nonce string
	for _, c := range chunks {
		if i := strings.Index(c, "gotta="); i >= 0 {
			nonce = c[i+6 : i+22]
			break
		}
	}
	s := &Session{nonce: nonce, shifter: newCupShifter(120)}
	nextID := 0
	feed := func(b []byte) {
		if chunkByChunk {
			s.feed(b)
			return
		}
		for _, c := range b {
			s.feed([]byte{c})
		}
	}
	// s.event is a method; intercept via a helper that checks for our C
	// We can't override methods — instead pre-scan each chunk for the C
	// mark and create the block first.
	mkBlock := func() {
		nextID++
		b := &Block{ID: nextID}
		b.mu.Lock()
		b.running = true
		b.rows = 30
		b.mu.Unlock()
		conn := &blockConn{sess: s}
		conn.pr, conn.pw = io.Pipe()
		conn.running.Store(true)
		b.conn = conn

		term, err := terminal.New(terminal.Options{Conn: conn})
		if err != nil {
			t.Fatal(err)
		}
		b.Term = term
		s.blocks = append(s.blocks, b)
		s.running = b
		s.shifter.Reset()
		s.shifter.base = 0
	}
	for _, c := range chunks {
		if strings.Contains(c, "133;C;gotta="+nonce) {
			mkBlock()
		}
		feed([]byte(c))
		time.Sleep(5 * time.Millisecond) // let terminal reads run
	}
	time.Sleep(400 * time.Millisecond)
	return s.blocks
}

func TestGoldenGUI(t *testing.T) {
	for _, chunked := range []bool{false, true} {
		blocks := feedLog(t, filepath.Join("testdata", "gui-raw.log"), chunked)
		if len(blocks) != 3 {
			t.Fatalf("chunked=%v: %d blocks", chunked, len(blocks))
		}
		blocks[0].Settle()
		blocks[1].Settle()
		blocks[2].Settle()
		out0 := blocks[0].Output()
		t.Logf("chunked=%v b0=%q", chunked, out0)
		if !strings.Contains(out0, "hello-warp") {
			t.Fatalf("chunked=%v: b0 out %q", chunked, out0)
		}
		out2 := blocks[2].Output()
		t.Logf("chunked=%v b2=%q", chunked, out2[:min(200, len(out2))])
		if !strings.Contains(out2, "Mode") || !strings.Contains(out2, "gotta.exe") {
			t.Fatalf("chunked=%v: dir missing rows: %q", chunked, out2)
		}
		if strings.Contains(out2, "PS D:") {
			t.Fatalf("chunked=%v: prompt leaked: %q", chunked, out2)
		}
		if !strings.HasPrefix(out2, "    ") && !strings.HasPrefix(out2, "Mode") {
			// first row must be the directory header, not a blank
			if !strings.Contains(out2, strings.Repeat(" ", 4)+"DIR") && !strings.Contains(out2[:60], "Mode") {
				t.Fatalf("chunked=%v: leading content wrong: %q", chunked, out2[:60])
			}
		}
		if blocks[0].DisplayRows() != 1 {
			t.Fatalf("chunked=%v: b0 rows %d", chunked, blocks[0].DisplayRows())
		}
		if blocks[1].DisplayRows() != 0 {
			t.Fatalf("chunked=%v: b1 rows %d", chunked, blocks[1].DisplayRows())
		}
	}
}

func TestGoldenRealShell(t *testing.T) {
	for _, chunked := range []bool{false, true} {
		blocks := feedLog(t, filepath.Join("testdata", "realshell-raw.log"), chunked)
		if len(blocks) != 3 {
			t.Fatalf("chunked=%v: %d blocks", chunked, len(blocks))
		}
		for _, b := range blocks {
			b.Settle()
		}
		for i, want := range []string{"a1", "a2", ""} {
			if want == "" {
				continue
			}
			out := strings.TrimSpace(blocks[i].Output())
			if out != want {
				t.Fatalf("chunked=%v b%d=%q want %q", chunked, i, out, want)
			}
		}
		if !strings.Contains(blocks[2].Output(), "Mode") || !strings.Contains(blocks[2].Output(), "session.go") {
			t.Fatalf("chunked=%v: dir missing rows: %q", chunked, blocks[2].Output())
		}
		if strings.Contains(blocks[0].Output(), "PS ") {
			t.Fatalf("chunked=%v: prompt leaked", chunked)
		}
	}
}
