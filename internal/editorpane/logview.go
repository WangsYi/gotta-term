package editorpane

// A less-style paged viewer for files too large to load: a sliding
// byte window over ReadRange, / n N search scanned off-thread, g/G
// jumps and F follow. Absolute line numbers exist only while the
// window has never byte-jumped (line0 >= 0).

import (
	"bytes"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"gotta/internal/i18n"
	"gotta/internal/vfs"
)

const (
	logChunk        = 256 << 10  // bytes per extend
	logPrepend      = 64 << 10   // smaller steps keep List's key search in range
	logWinMax       = 1536 << 10 // resident window cap
	scanChunk       = 512 << 10  // bytes per remote search-scan read
	localScanChunk  = 4 << 20    // bytes per local search-scan read
	maxLogLineBytes = 64 << 10   // split ultra-long/minified lines on UTF-8 boundaries
)

const (
	loadReplace = iota // jump: window centers a byte offset
	loadAppend         // extend at end
	loadPrepend        // extend at off
)

// logLoad is one finished window read. The worker decodes lines so
// applying them on the UI thread is trivial.
type logLoad struct {
	seq    int64
	kind   int
	off    int64 // aligned offset of ls[0]
	ls     []string
	os     []int64
	end    int64 // offset just past the last full line
	target int64 // byte offset to reveal after applying; -1 = keep
	err    error
}

type logHit struct {
	seq   int64
	off   int64
	found bool
	err   error
}

type logScanProg struct {
	seq int64
	pct int
}

type logStat struct {
	size int64
}

type logCSVHead struct {
	delim   rune
	headers []string
}

// logView pages one huge file. The window's invariants: off is 0 or
// points at a line start; os[i] is lines[i]'s byte offset; end is one
// byte past the last full line's \n.
type logView struct {
	fsys vfs.FS
	path string
	size int64

	off   int64
	end   int64
	lines []string
	loffs []int64
	line0 int64 // absolute line of lines[0]; -1 = unknown after a jump
	list  ui.ListState
	first int // the view's last visible range, for ensure/capWindow
	last  int
	maxCols int // widest line in the loaded window, for horizontal scroll

	findOn     bool
	findFocus  bool     // the bar's input got Focus already
	stripSlash bool     // the opener key's own '/' may still sneak into query
	findH      ui.Handle
	query      string
	cur    int64 // byte offset of the current hit; -1 = none
	curRow int   // its row in the window, for the current tint; -1
	status string
	follow bool
	scan   bool
	pollAt time.Time

	loading   bool
	wantLoad  bool // a load was requested while one ran — re-request
	wantKind  int
	wantOff   int64
	wantTarg  int64
	scrollRow int     // a row the view should ScrollTo next frame; -1 = none
	scrollTo  ui.Align

	seq     atomic.Int64 // bumped on every request; stale results drop
	results chan any     // logLoad | logHit | logScanProg | logStat | logCSVHead
	onDirty func()

	// Cached CSV header & current-window parsed rows for streaming table view.
	csvDelim    rune
	csvHeader   []string
	csvRows     [][]string
	csvCols     []ui.TableColumn
	csvCacheOff int64
	csvCacheEnd int64
	csvCacheLen int
}

func newLogView(fsys vfs.FS, path string, size int64, onDirty func()) *logView {
	lv := &logView{
		fsys: fsys, path: path, size: size,
		cur: -1, curRow: -1, scrollRow: -1,
		csvCacheOff: -1,
		results:     make(chan any, 16),
		onDirty:     onDirty,
	}
	lv.line0 = 0
	if isCSV(path) {
		go lv.fetchCSVHeader()
	}
	lv.request(loadReplace, 0, 0)
	return lv
}

func (lv *logView) fetchCSVHeader() {
	n := min(int64(probeLen), lv.size)
	if n <= 0 {
		return
	}
	b, err := lv.fsys.ReadRange(lv.path, 0, n)
	if err != nil && len(b) == 0 {
		return
	}
	line := string(b)
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = line[:idx]
	}
	line = strings.TrimSuffix(line, "\r")
	delim := detectCSVDelimiter(lv.path, line)
	headers := parseCSVLine(line, delim)
	lv.results <- logCSVHead{delim: delim, headers: headers}
	lv.poke()
}

// Status is the find bar's transient note ("searching…", "no match"),
// also handy for tests asserting a search ran.
func (lv *logView) Status() string { return lv.status }

// Offset is the window's byte offset — tests watch it jump on finds.
func (lv *logView) Offset() int64 { return lv.off }

// Visible is the list's last-frame row range — for tests.
func (lv *logView) Visible() (int, int) { return lv.list.Visible() }

// Len is the loaded window's line count — for tests.
func (lv *logView) Len() int { return len(lv.lines) }

// percent is the view's position in the file for the footer.
func (lv *logView) percent() int {
	if lv.size == 0 || len(lv.loffs) == 0 {
		return 0
	}
	row := min(max(lv.first, 0), len(lv.loffs)-1)
	return int(lv.loffs[row] * 100 / lv.size)
}

// ---------- workers ----------

// request queues a window read, coalescing bursts: while one load is
// in flight only the newest request survives and it fires when the
// load lands — a fast scrollbar drag reads once, not per notch.
func (lv *logView) request(kind int, off, target int64) {
	if lv.loading {
		lv.wantLoad, lv.wantKind, lv.wantOff, lv.wantTarg = true, kind, off, target
		return
	}
	lv.loading = true
	lv.fire(kind, off, target)
}

func (lv *logView) fire(kind int, off, target int64) {
	seq := lv.seq.Add(1)
	fsys, path, size := lv.fsys, lv.path, lv.size
	go func() {
		n := int64(logChunk)
		if kind == loadPrepend {
			n = logPrepend
		}
		data, err := fsys.ReadRange(path, off, min(n, max(size-off, 0)))
		if err != nil && len(data) == 0 {
			lv.results <- logLoad{seq: seq, err: err}
			lv.poke()
			return
		}
		if off > 0 { // align to the first full line unless line exceeds maxLogLineBytes
			skip := bytes.IndexByte(data, '\n')
			if skip >= 0 && skip < maxLogLineBytes {
				data, off = data[skip+1:], off+int64(skip+1)
			}
		}
		atEOF := off+int64(len(data)) >= size
		ls, os, end := decodeLog(data, off, atEOF)
		lv.results <- logLoad{seq: seq, kind: kind, off: off, ls: ls, os: os, end: end, target: target, err: err}
		lv.poke()
	}()
}

// decodeLog splits a chunk into full lines with their byte offsets.
// Segments longer than maxLogLineBytes are split on UTF-8 rune boundaries so
// single-line multi-GB minified/JSON files display immediately. Trailing bytes
// without a newline are cut unless atEOF or the line exceeds maxLogLineBytes.
func decodeLog(b []byte, base int64, atEOF bool) (lines []string, offs []int64, end int64) {
	emitLong := func(seg []byte, segBase int64, flushTail bool) int {
		pos := 0
		for len(seg)-pos > maxLogLineBytes {
			cut := pos + maxLogLineBytes
			for cut > pos && !utf8.RuneStart(seg[cut]) {
				cut--
			}
			if cut == pos {
				cut = pos + maxLogLineBytes
			}
			lines = append(lines, string(seg[pos:cut]))
			offs = append(offs, segBase+int64(pos))
			pos = cut
		}
		if flushTail && pos < len(seg) {
			lines = append(lines, string(bytes.TrimSuffix(seg[pos:], []byte{'\r'})))
			offs = append(offs, segBase+int64(pos))
			return len(seg)
		}
		return pos
	}

	start := 0
	for i := 0; i < len(b); i++ {
		if b[i] != '\n' {
			continue
		}
		seg := bytes.TrimSuffix(b[start:i], []byte{'\r'})
		if len(seg) > maxLogLineBytes {
			emitLong(seg, base+int64(start), true)
		} else {
			lines = append(lines, string(seg))
			offs = append(offs, base+int64(start))
		}
		start = i + 1
	}
	end = base + int64(start)
	if start < len(b) {
		rem := b[start:]
		if atEOF || len(rem) > maxLogLineBytes {
			consumed := emitLong(rem, base+int64(start), atEOF)
			end = base + int64(start+consumed)
		}
	}
	return lines, offs, end
}

// ---------- drain: apply worker results on the UI thread ----------

func (lv *logView) drain() {
	for {
		select {
		case r := <-lv.results:
			lv.apply(r)
		default:
			return
		}
	}
}

func (lv *logView) apply(r any) {
	switch r := r.(type) {
	case logLoad:
		// One load is in flight at a time, so it always lands — a
		// stale seq still frees `loading` for the coalesced wantLoad.
		lv.loading = false
		if r.seq == lv.seq.Load() {
			if r.err != nil {
				lv.status = r.err.Error()
			} else {
				switch r.kind {
				case loadReplace:
					lv.off, lv.end, lv.lines, lv.loffs = r.off, r.end, r.ls, r.os
					if r.off == 0 {
						lv.line0 = 0
					} else {
						lv.line0 = -1
					}
				case loadAppend:
					lv.lines, lv.loffs = append(lv.lines, r.ls...), append(lv.loffs, r.os...)
					lv.end = r.end
				case loadPrepend:
					lv.lines = append(r.ls, lv.lines...)
					lv.loffs = append(r.os, lv.loffs...)
					lv.off = r.off
					add := len(r.ls)
					if lv.line0 >= 0 {
						lv.line0 -= int64(add)
					}
					if lv.curRow >= 0 {
						lv.curRow += add
					}
					if lv.scrollRow >= 0 {
						lv.scrollRow += add // the target stays the same row
					}
				}
				lv.capWindow()
				lv.refreshCols()
				if r.target >= 0 {
					lv.reveal(r.target)
				}
			}
		}
		if lv.wantLoad {
			k, o, t := lv.wantKind, lv.wantOff, lv.wantTarg
			lv.wantLoad = false
			lv.request(k, o, t)
		}
	case logHit:
		if r.seq != lv.seq.Load() {
			return
		}
		lv.scan = false
		switch {
		case r.err != nil:
			lv.status = r.err.Error()
		case !r.found:
			lv.status = i18n.T("gotta.find.no_results")
			lv.cur, lv.curRow = -1, -1
		default:
			lv.cur = r.off
			lv.status = ""
			lv.jumpReveal(r.off)
		}
	case logScanProg:
		if r.seq == lv.seq.Load() && lv.scan {
			lv.status = fmt.Sprintf("%s %d%%", i18n.T("gotta.log.searching"), r.pct)
		}
	case logCSVHead:
		if len(lv.csvHeader) == 0 && len(r.headers) > 0 {
			lv.csvDelim = r.delim
			lv.csvHeader = r.headers
			lv.csvCacheOff = -1
		}
	case logStat:
		// A bare size can't go stale — dropping it would only lose a
		// follow tick, while bumping seq for it would kill a load.
		lv.grow(r.size)
	}
}

// refreshCols records the widest display line in the loaded window so
// the list enables sideways scrolling when lines exceed the viewport.
func (lv *logView) refreshCols() {
	maxC := 0
	for _, s := range lv.lines {
		cols := 0
		for _, r := range s {
			if r == '\t' {
				cols += 4 - cols%4
			} else {
				cols++
			}
		}
		if cols > maxC {
			maxC = cols
		}
	}
	lv.maxCols = maxC
}

// capWindow drops the far side of an over-large window in bounded
// steps so List's key search keeps the anchor row.
func (lv *logView) capWindow() {
	for lv.end-lv.off > logWinMax {
		drop := min(600, len(lv.lines)/4)
		if drop == 0 {
			return
		}
		if lv.first > len(lv.lines)/2 {
			lv.lines, lv.loffs = lv.lines[drop:], lv.loffs[drop:]
			lv.off = lv.loffs[0]
			if lv.line0 >= 0 {
				lv.line0 += int64(drop)
			}
			if lv.curRow >= 0 {
				lv.curRow -= drop
			}
			if lv.scrollRow >= 0 {
				lv.scrollRow -= drop
			}
		} else {
			lv.lines, lv.loffs = lv.lines[:len(lv.lines)-drop], lv.loffs[:len(lv.loffs)-drop]
			lv.end = lv.loffs[len(lv.loffs)-1] + int64(len(lv.lines[len(lv.lines)-1])) + 1
			if lv.curRow >= len(lv.lines) {
				lv.curRow = -1
			}
		}
	}
}

// ---------- navigation ----------

// ensure asks for more data where the view scrolled to last frame. An
// inverted range is the list reporting nothing visible yet — right
// after a window load — not a scroll to the top.
func (lv *logView) ensure(first, last int) {
	lv.first, lv.last = first, last
	if len(lv.lines) == 0 || last < first {
		return
	}
	if last > len(lv.lines)-30 && lv.end < lv.size {
		lv.request(loadAppend, lv.end, -1)
		return
	}
	if first < 30 && lv.off > 0 {
		lv.request(loadPrepend, max(0, lv.off-logPrepend), -1)
	}
}

func (lv *logView) jumpTop() {
	lv.cur = -1
	lv.request(loadReplace, 0, 0)
	lv.scrollTo = ui.Start
}

func (lv *logView) jumpEnd() {
	lv.cur = -1
	lv.request(loadReplace, max(0, lv.size-logChunk), max(0, lv.size-1))
	lv.scrollTo = ui.End
}

// jumpPercent seeks straight to a byte offset proportional to pct (0..100).
func (lv *logView) jumpPercent(pct float64) {
	if lv.size <= 0 {
		return
	}
	if pct <= 0 {
		lv.jumpTop()
		return
	}
	if pct >= 100 {
		lv.jumpEnd()
		return
	}
	lv.cur = -1
	off := int64(pct / 100.0 * float64(lv.size))
	off = min(max(off, 0), max(0, lv.size-1))
	lv.request(loadReplace, off, off)
	lv.scrollTo = ui.Start
}

// cancelSearch aborts any running background scan worker.
func (lv *logView) cancelSearch() {
	if !lv.scan {
		return
	}
	lv.seq.Add(1)
	lv.scan = false
	lv.status = ""
}

// jumpReveal centers a byte offset: a replace whose target it is.
func (lv *logView) jumpReveal(off int64) {
	lv.request(loadReplace, max(0, off-logChunk/2), off)
	lv.scrollTo = ui.Center
}

// reveal scrolls the row holding target into view (the view reads
// scrollRow and calls list.ScrollTo), marking it current when it's
// the search hit.
func (lv *logView) reveal(target int64) {
	i := sort.Search(len(lv.loffs), func(i int) bool { return lv.loffs[i] >= target })
	if i > 0 && (i >= len(lv.loffs) || lv.loffs[i] != target) {
		i--
	}
	lv.scrollRow = i
	lv.curRow = -1
	if target == lv.cur && i < len(lv.loffs) {
		lv.curRow = i
	}
}

// ---------- search ----------

// smartCase folds the needle when the query is all lowercase. The
// armed stripSlash drops the '/' the opener key snuck into the query —
// the search reads the query before the next build would.
func (lv *logView) needle() (pat []byte, insens bool) {
	if lv.stripSlash && strings.HasPrefix(lv.query, "/") {
		lv.stripSlash = false
		lv.query = lv.query[1:]
	}
	q := lv.query
	insens = strings.ToLower(q) == q
	if insens {
		q = strings.ToLower(q)
	}
	return []byte(q), insens
}

// searchNext searches forward from the current hit (or the view top),
// n; searchPrev searches back, N.
func (lv *logView) searchNext() {
	start := int64(0)
	switch {
	case lv.cur >= 0:
		start = lv.cur + 1
	case len(lv.loffs) > 0:
		start = lv.loffs[min(max(lv.first, 0), len(lv.loffs)-1)]
	}
	lv.search(start, true)
}

func (lv *logView) searchPrev() {
	start := lv.size
	switch {
	case lv.cur >= 0:
		start = lv.cur
	case len(lv.loffs) > 0:
		start = lv.loffs[min(max(lv.first, 0), len(lv.loffs)-1)]
	}
	lv.search(start, false)
}

// search kicks a worker scanning for the query from start; fwd false
// scans back. seq stales any worker still running when it's bumped.
func (lv *logView) search(start int64, fwd bool) {
	pat, insens := lv.needle()
	if len(pat) == 0 {
		return
	}
	seq := lv.seq.Add(1)
	lv.scan = true
	lv.status = i18n.T("gotta.log.searching")
	fsys, path, size := lv.fsys, lv.path, lv.size
	go func() {
		var lastProg time.Time
		prog := func(pos int64) {
			if size <= 0 || time.Since(lastProg) < 120*time.Millisecond {
				return
			}
			lastProg = time.Now()
			pct := int(min(max(pos*100/size, 0), 100))
			select {
			case lv.results <- logScanProg{seq: seq, pct: pct}:
				lv.poke()
			default:
			}
		}
		off, found, err := scanLogProgress(fsys, path, size, pat, insens, start, fwd, func() bool {
			return lv.seq.Load() == seq
		}, prog)
		lv.results <- logHit{seq: seq, off: off, found: found, err: err}
		lv.poke()
	}()
}

// scanLog streams the file for pat. Forward reads overlap by the
// needle's length so a match spanning chunks still lands; a backward
// scan returns the LAST match before start. alive lets a stale search
// stop early instead of reading the rest of the file.
func scanLog(fsys vfs.FS, path string, size int64, pat []byte, insens bool, start int64, fwd bool, alive func() bool) (int64, bool, error) {
	return scanLogProgress(fsys, path, size, pat, insens, start, fwd, alive, nil)
}

func scanLogProgress(fsys vfs.FS, path string, size int64, pat []byte, insens bool, start int64, fwd bool, alive func() bool, onProg func(int64)) (int64, bool, error) {
	fold := func(b []byte) []byte {
		if !insens {
			return b
		}
		return bytes.ToLower(b)
	}
	chunk := int64(scanChunk)
	var reader func(off, n int64) ([]byte, error)
	if fsys.Local() {
		if f, err := os.Open(path); err == nil {
			defer f.Close()
			chunk = localScanChunk
			buf := make([]byte, chunk)
			reader = func(off, n int64) ([]byte, error) {
				if n > int64(len(buf)) {
					buf = make([]byte, n)
				}
				m, rerr := f.ReadAt(buf[:n], off)
				return buf[:m], rerr
			}
		}
	}
	if reader == nil {
		reader = func(off, n int64) ([]byte, error) {
			return fsys.ReadRange(path, off, n)
		}
	}
	if fwd {
		pos := max(start, 0)
		for pos < size && alive() {
			if onProg != nil {
				onProg(pos)
			}
			b, err := reader(pos, min(chunk, size-pos))
			if len(b) == 0 {
				return 0, false, err
			}
			if i := bytes.Index(fold(b), pat); i >= 0 {
				return pos + int64(i), true, nil
			}
			step := int64(len(b) - len(pat))
			if step <= 0 {
				step = int64(len(b))
			}
			pos += step
		}
		return 0, false, nil
	}
	end := min(start, size)
	for end > 0 && alive() {
		if onProg != nil {
			onProg(end)
		}
		s := max(0, end-chunk)
		b, err := reader(s, end-s)
		if len(b) == 0 {
			return 0, false, err
		}
		if i := bytes.LastIndex(fold(b), pat); i >= 0 {
			return s + int64(i), true, nil
		}
		if s == 0 {
			break
		}
		next := s + int64(len(pat)) - 1
		if next >= end || next < s {
			next = s
		}
		end = next
	}
	return 0, false, nil
}

// ---------- follow ----------

// tick re-stats the file while following; a grown file extends the
// window (the list's FollowEnd pins the bottom), a shrunk one reloads.
func (lv *logView) tick() {
	if !lv.follow || lv.loading {
		return
	}
	iv := 1500 * time.Millisecond
	if !lv.fsys.Local() {
		iv = 3 * time.Second // a remote stat is an ssh call
	}
	if time.Since(lv.pollAt) < iv {
		return
	}
	lv.pollAt = time.Now()
	fsys, path := lv.fsys, lv.path
	go func() {
		fi, err := fsys.Stat(path)
		if err != nil {
			return
		}
		lv.results <- logStat{size: fi.Size}
		lv.poke()
	}()
}

func (lv *logView) grow(size int64) {
	if size <= lv.size {
		if size < lv.off || size < lv.end || size < lv.size { // rotated/truncated: start over
			lv.size = size
			lv.lines, lv.loffs = nil, nil
			lv.off, lv.end = 0, 0
			lv.line0 = 0
			lv.cur, lv.curRow = -1, -1
			lv.request(loadReplace, 0, 0)
		}
		return
	}
	lv.size = size
	if !lv.loading {
		lv.request(loadAppend, lv.end, -1)
	}
}

// ---------- rendering helpers ----------

// spans splits a line around query matches: hit spans get the search
// tint; matching keeps byte offsets (ASCII case-fold only — lowering
// invalid UTF-8 would corrupt them).
type logSpan struct {
	text string
	hit  bool
}

func (lv *logView) spans(line string) []logSpan {
	pat, insens := lv.needle()
	if len(pat) == 0 {
		return []logSpan{{text: line}}
	}
	hay := []byte(line)
	fold := hay
	if insens {
		fold = bytes.ToLower(hay)
	}
	var parts []logSpan
	for at := 0; at <= len(hay); {
		i := bytes.Index(fold[at:], pat)
		if i < 0 {
			if at < len(hay) {
				parts = append(parts, logSpan{text: string(hay[at:])})
			}
			return parts
		}
		i += at
		if i > at {
			parts = append(parts, logSpan{text: string(hay[at:i])})
		}
		end := min(len(hay), i+len(pat))
		for end < len(hay) && !utf8.RuneStart(hay[end]) {
			end++
		}
		parts = append(parts, logSpan{text: string(hay[i:end]), hit: true})
		at = end
	}
	return parts
}

func (lv *logView) poke() {
	if lv.onDirty != nil {
		lv.onDirty()
	}
}
