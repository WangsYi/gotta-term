// Package editorpane is the code-editor pane: one pane hosts tabs of
// open files the way Warp's editor pane does, built on ui/editor.
package editorpane

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/lsp"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

const (
	maxEditableSize = 2 << 20 // >2 MiB opens read-only
	maxOpenSize     = 4 << 20 // >4 MiB opens in streaming less mode
	probeLen        = 8 << 10 // first 8 KiB sniffed for NULs
)

// File is one open document: buffer, saved-state bookkeeping and view
// state. LineEnd is normalized to \n in the buffer and restored on save.
// FS is the filesystem it lives on (local by default, an SSH host for
// remote files opened through the explorer).
// fileKind picks the preview the pane renders for a file.
type fileKind int

const (
	fileText   fileKind = iota
	fileImage           // decoded raster preview
	fileVideo           // streaming HTML5 video preview
	fileBinary          // hex dump of the head of the file
	fileLog             // paged viewer, files over maxOpenSize
	fileDiff            // a two-text comparison, the git panel's tabs
	fileMerge           // a conflict-resolution card list, git merge tool
)

type File struct {
	Path     string
	FS       vfs.FS
	Buf      *editor.Buffer
	St       *editor.State
	LineEnd  string // "\r\n" or "\n" as read
	ModTime  time.Time
	ReadOnly bool
	Conflict bool // the file changed on disk while dirty
	Preview  bool // markdown preview instead of the editor
	Loading  bool   // remote open in flight — body shows a spinner text
	OpenErr  string // the async probe failed

	Kind fileKind       // fileText unless the open picked a preview
	Diff *editor.DiffState // fileDiff's viewer state
	Merge *mergeDoc        // fileMerge's resolution state
	DiffTitle string       // the diff/merge tab's label
	Log  *logView       // fileLog's pager state
	CSV  *csvDoc        // spreadsheet table preview/editor state for CSV/TSV
	Img  ui.ImageSource // fileImage's raster, or a text file's SVG
	Vid  *ui.VideoPlayer // an animated GIF's player, nil for stills
	ImgW int            // decoded pixel size (0 for vector)
	ImgH int
	Bin  []byte // fileBinary's head bytes, hex-dumped
	Size int64  // size on disk, shown in the footer

	// Lazy HTML preview state (created only when Preview is toggled on).
	HTMLWeb    *mygo.WebView
	HTMLOff    func()
	HTMLWebErr string
	HTMLRev    uint64
	HTMLLoaded bool

	// Lazy video preview state (loopback HTTP Range server + WebView2).
	VideoSrv    *videoMediaServer
	VideoWeb    *mygo.WebView
	VideoOff    func()
	VideoWebErr string
	VideoLoaded bool

	// LSP per-document state (UI thread only unless guarded).
	lspOpened        bool
	lspDocVersion    int
	lastLSPVer       uint64
	lastVisFirst     int
	lastVisLast      int
	lspDiags         []lsp.Diagnostic
	symbols          []lsp.DocumentSymbol
	inlayHints       []lsp.InlayHint
	pullDiagResultID string
	completionSeq    uint64
	hoverSeq         uint64
	inlaySeq         uint64
	symbolSeq        uint64
	sigSeq           uint64
	diagSeq          uint64
	compPendingItems []lsp.CompletionItem
	compPendingSnap  string
	compPendingStart int
	compPendingOff   int
	compPendingVer   uint64

	// Code browsing state (UI thread only).
	docHighlights []editor.TextBackground
	refHighlights []editor.TextBackground
	lastCaretOff  int
	highlightSeq  uint64
	gitDiffLoaded bool
	fallbackSyms  bool
}

func (f *File) fs() vfs.FS {
	if f.FS == nil {
		return vfs.Local
	}
	return f.FS
}

func (f *File) Name() string {
	if f.FS != nil {
		return f.FS.Base(f.Path)
	}
	return filepath.Base(f.Path)
}
func (f *File) Dirty() bool { return f.Buf != nil && f.Buf.Modified() }

// Pane is a code editor leaf for the workspace's pane tree.
type Pane struct {
	files    []*File
	active   int
	th       *theme.Theme
	svc      ui.Services
	errMsg   string // transient notice (open refused, reload conflict)
	errSeq   int
	tabSize    int
	softWrap   bool
	lineNums   editor.LineNumbers
	fontFamily string
	fontSize   float32
	lineHeight float32
	tabsTop        bool // file tabs render in the host's title bar, not in-pane
	largeFileLimit int64
	openRes        chan openResult // remote probes landing, drained in View

	onChange func()
	onTitle  func(string)
	onExit   func()
	ask      func(title, msg, yes string, fn func()) // confirm dialog hook
	// OnTabMenu extends a file tab's context menu with the owner's
	// items (the workspace's "Move to new window").
	OnTabMenu func(m *ui.Menu, idx int)
	// OnMerged runs after a merge tab's "Save & Mark Resolved" — the
	// workspace's `git add` hook. Args: the file's fs and path.
	OnMerged func(fsys vfs.FS, path string)
	md       markdown.Options // preview state (image cache)

	// Optional lazy WebView host & external URL / file / remote-download handlers for HTML preview.
	webFactory         WebViewFactory
	htmlWebAvail       func() bool // nil defaults to mygo.WebViewAvailable
	onOpenURL          func(string)
	onOpenExternalFile func(localPath string)
	onLocateInExplorer func(fsys vfs.FS, path string)
	onRevealLocalPath  func(localPath string)
	onDownloadRemote   func(fsys vfs.FS, remotePath string, content []byte, saveAs bool, openAfter bool)

	// UI-thread work queue for off-thread LSP callbacks.
	workMu    sync.Mutex
	workQueue []func()

	// Lifecycle context cancelled on Pane.Close() to abort in-flight LSP calls.
	paneCtx    context.Context
	paneCancel context.CancelFunc

	// Debounce timers for document change sync, inlay refresh, and highlights.
	timerMu         sync.Mutex
	debounceTimers  map[*File]*time.Timer
	inlayTimers     map[*File]*time.Timer
	highlightTimers map[*File]*time.Timer

	// Navigation history stack (Alt+Left / Alt+Right).
	navBack     []navSpot
	navForward  []navSpot
	navSuppress bool

	// LSP integration state.
	lspMgr                 *lsp.Manager
	lspUnsub               func()
	lspEnabled             bool
	lspAutoStart           bool
	lspInlayHints          bool
	lspFormatOnSave        bool
	lspChangeDebounce      time.Duration
	onOpenLocation         func(path string, line, col int)
	onOpenLocationSide     func(fsys vfs.FS, path string, line, col int)
	onOpenWorkspaceSymbols func()
	onOpenConfig           func(path string)
	onCopyText             func(text string)
	projectTargetsFn       func(filePath string) []ProjectTargetOption
	onSelectProjectTarget  func(targetPath string)
	lspInstallCap          map[string]lspInstallCapability
	lspInstallProbing      map[string]bool
	lspInstallProgress     map[string]lsp.InstallProgress

	// Demo / probe state injected via ApplyDemoLSPState.
	demoActive bool
	demoStatus *lsp.ServerStatus
	demoDiags  map[string][]lsp.Diagnostic

	// Bottom dock state (Problems / References / Hierarchy / Outline).
	dockOpen          bool
	dockTab           dockTabKind
	dockH             float32
	dockDragging      bool
	dockDragStartY    float32
	dockDragStartH    float32
	dockProblemFilter int // 0 = all, 1 = errors only
	dockProblemQuery  string
	dockOutlineQuery  string
	refs              []refItem
	refsSymbol        string
	refsQuery         string
	refsCollapsed     map[string]bool
	refsSelected      int
	refsLoading       bool
	refsErr           string
	refsSeq           uint64
	refsCancel        context.CancelFunc
	refsLastPath      string
	refsLastPos       lsp.Position
	refsLastWord      string
	refsPreviewSt     *editor.State
	refsPreviewPath   string
	refsPreviewLine   int
	refsPreviewSeq    uint64
	navBusy           bool
	navBusyLabel      string

	// Call / Type Hierarchy state.
	hierMode    hierModeKind
	hierSymbol  string
	hierLoading bool
	hierErr     string
	hierNodes   []*hierNode
	hierSeq     uint64

	// Collapsible right-side Symbol Outline rail.
	sideOutlineOpen      bool
	sideOutlineQuery     string
	sideOutlineCollapsed map[string]bool

	// Inline Code Peek overlay (Alt+F12).
	peekOpen    bool
	peekTitle   string
	peekItems   []refItem
	peekSel     int
	peekLoading bool
	peekErr     string
	peekSt      *editor.State
	peekPath    string
	peekLine    int
	peekSeq     uint64

	// Breadcrumb sibling directory picker popover.
	bcDirOpen    bool
	bcDirPath    string
	bcDirFS      vfs.FS
	bcDirEntries []vfs.Entry
	bcDirLoading bool
	bcDirSeq     uint64

	// Signature help floating strip.
	sigHelp     *lsp.SignatureHelp
	sigHelpFile *File
	sigHelpLine int

	// Inline Rename bar state.
	renameOpen      bool
	renameFile      *File
	renamePos       lsp.Position
	renameOrig      string
	renameText      string
	renameWantFocus bool
	renameErr       string
	renameBusy      bool

	// Code Actions popover state.
	codeActionsOpen    bool
	codeActionsFile    *File
	codeActions        []lsp.CodeAction
	codeActionsSel     int
	codeActionsLoading bool
	codeActionsErr     string

	// Document Symbols quick-jump popover state.
	symJumpOpen      bool
	symJumpQuery     string
	symJumpSel       int
	symJumpWantFocus bool
}

// isMarkdown reports whether the file previews as rendered markdown.
func isMarkdown(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".md" || ext == ".markdown" || ext == ".mdown"
}

// isImageExt reports whether the extension can hold a raster preview;
// decode still validates the bytes.
func isImageExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".bmp", ".webp":
		return true
	}
	return false
}

// isSVG reports whether the file previews as a vector drawing.
func isSVG(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".svg")
}

// hexPreviewBytes caps how much of a binary file is dumped.
const hexPreviewBytes = 4 << 10

// New makes an empty editor pane.
func New(th *theme.Theme) *Pane {
	if th == nil {
		th = theme.Dark
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Pane{
		active:            -1,
		th:                th,
		tabSize:           4,
		lineNums:          editor.LineNumbersOn,
		fontFamily:        fonts.Stack,
		fontSize:          fonts.DefaultEditorSize,
		lineHeight:        fonts.DefaultEditorLineHeight,
		openRes:           make(chan openResult, 16),
		paneCtx:           ctx,
		paneCancel:        cancel,
		debounceTimers:       make(map[*File]*time.Timer),
		inlayTimers:          make(map[*File]*time.Timer),
		highlightTimers:      make(map[*File]*time.Timer),
		dockH:                184,
		sideOutlineCollapsed: make(map[string]bool),
		lspEnabled:           true,
		lspAutoStart:      true,
		lspInlayHints:     true,
		lspChangeDebounce: 150 * time.Millisecond,
	}
}

func (p *Pane) monoFamily() string {
	if p.fontFamily != "" {
		return p.fontFamily
	}
	return fonts.Stack
}

func (p *Pane) codeFontSize() float32 {
	if p.fontSize > 0 {
		return p.fontSize
	}
	return fonts.DefaultEditorSize
}

func (p *Pane) codeLineHeight() float32 {
	if p.lineHeight > 0 {
		return p.lineHeight
	}
	return fonts.DefaultEditorLineHeight
}

func (p *Pane) codeFont() ui.Font {
	return ui.Font{Family: p.monoFamily(), Size: p.codeFontSize()}
}

// ApplyFont live-applies the editor monospace font stack, size and line height.
func (p *Pane) ApplyFont(family string, size, lineHeight float32) {
	fam := fonts.MonoStack(family)
	if size <= 0 {
		size = fonts.DefaultEditorSize
	}
	if lineHeight <= 0 {
		lineHeight = fonts.DefaultEditorLineHeight
	}
	if p.fontFamily == fam && p.fontSize == size && p.lineHeight == lineHeight {
		return
	}
	p.fontFamily, p.fontSize, p.lineHeight = fam, size, lineHeight
	cf := ui.Font{Family: fam, Size: size}
	for _, f := range p.files {
		if f.St != nil {
			f.St.Font = cf
			f.St.LineHeight = lineHeight
		}
		if f.Diff != nil {
			f.Diff.Font = cf
			f.Diff.LineHeight = lineHeight
		}
	}
	p.invalidate()
}

// ApplyTheme re-themes the pane and every open editor.
func (p *Pane) ApplyTheme(th *theme.Theme) {
	p.th = th
	for _, f := range p.files {
		if f.St != nil {
			f.St.Theme = codeTheme(th)
		}
		if f.Diff != nil {
			f.Diff.Theme = codeTheme(th)
		}
	}
	p.invalidate()
}

// ApplyOptions live-applies the Editor page's settings.
func (p *Pane) ApplyOptions(tabSize int, softWrap bool, lineNumbers bool) {
	p.tabSize, p.softWrap = tabSize, softWrap
	p.lineNums = editor.LineNumbersOn
	if !lineNumbers {
		p.lineNums = editor.LineNumbersOff
	}
	for _, f := range p.files {
		if f.Diff != nil {
			f.Diff.TabSize, f.Diff.Wrap = tabSize, softWrap
		}
		if f.St != nil {
			f.St.TabSize, f.St.SoftWrap = tabSize, softWrap
			f.St.LineNumbers = p.lineNums
		}
	}
	p.invalidate()
}

// SetLargeFileLimit configures the byte threshold above which files open in
// streaming less mode (0 or negative falls back to maxOpenSize).
func (p *Pane) SetLargeFileLimit(bytes int64) {
	p.largeFileLimit = bytes
}

func (p *Pane) largeFileBytes() int64 {
	if p != nil && p.largeFileLimit > 0 {
		return p.largeFileLimit
	}
	return maxOpenSize
}

// SetError shows a transient notice (an open the pane refused).
func (p *Pane) SetError(msg string) { p.errMsg = msg; p.invalidate() }

// SetConfirm installs the workspace's confirm hook (unsaved changes).
func (p *Pane) SetConfirm(fn func(title, msg, yes string, fn func())) { p.ask = fn }

// OnExit registers the pane-closed callback (when its last file closes
// the pane itself goes away).
func (p *Pane) OnExit(fn func()) { p.onExit = fn }

// OpenFile loads path into a tab, focusing it if open already. It
// returns an error text for refused files (binary / too large).
func (p *Pane) OpenFile(path string, line, col int) error {
	return p.OpenFileFS(vfs.Local, path, line, col)
}

// OpenFileFS is OpenFile on an explicit filesystem — remote explorer
// trees pass their ssh handle so reads, saves and watches go over ssh.
func (p *Pane) OpenFileFS(fsys vfs.FS, path string, line, col int) error {
	if fsys == nil {
		fsys = vfs.Local
	}
	abs, err := fsys.Abs(path)
	if err != nil {
		return err
	}
	for i, f := range p.files {
		if f.Path == abs && f.fs() == fsys && f.Kind != fileDiff && f.Kind != fileMerge && f.DiffTitle == "" {
			if p.active != i || line > 0 {
				p.recordNav()
			}
			p.active = i
			if line > 0 && f.St != nil {
				f.St.GoTo(editor.Pos{Line: line - 1, Col: max(col-1, 0)})
			}
			p.invalidate()
			return nil
		}
	}
	p.recordNav()
	limit := p.largeFileBytes()
	if !fsys.Local() {
		// Remote probes are ssh round trips: open a loading tab at once
		// and fill it when the worker's reads land (drained in View).
		f := &File{Path: abs, FS: fsys, Loading: true}
		p.files = append(p.files, f)
		p.active = len(p.files) - 1
		p.invalidate()
		if p.onTitle != nil {
			p.onTitle(f.Name())
		}
		go func() {
			p.openRes <- openResult{f: f, pr: probeFile(fsys, abs, line, col, limit)}
			if p.onChange != nil {
				p.onChange()
			}
		}()
		return nil
	}
	f := &File{Path: abs, FS: fsys}
	pr := probeFile(fsys, abs, line, col, limit)
	p.finishOpen(f, pr, limit)
	if f.OpenErr != "" {
		return errors.New(f.OpenErr)
	}
	p.files = append(p.files, f)
	p.active = len(p.files) - 1
	p.invalidate()
	if p.onTitle != nil {
		p.onTitle(f.Name())
	}
	return nil
}

// openProbe is a remote open's I/O result, decoded on the UI thread.
type openProbe struct {
	fi   vfs.Entry
	head []byte // the file's head, when size > maxOpenSize
	data []byte // the whole file otherwise
	err  error
	line, col int
}

type openResult struct {
	f  *File
	pr openProbe
}

// probeFile does an open's reads: stat, head probe for files over the
// limit, the full read otherwise. Safe on a worker — it only talks fs.
func probeFile(fsys vfs.FS, abs string, line, col int, limit int64) openProbe {
	if limit <= 0 {
		limit = maxOpenSize
	}
	pr := openProbe{line: line, col: col}
	fi, err := fsys.Stat(abs)
	if err != nil {
		pr.err = err
		return pr
	}
	if fi.Dir {
		pr.err = fmt.Errorf("%s is a directory", abs)
		return pr
	}
	pr.fi = fi
	if isVideoExt(abs) {
		return pr
	}
	if fi.Size > limit {
		pr.head, pr.err = fsys.ReadRange(abs, 0, probeLen)
		return pr
	}
	pr.data, pr.err = fsys.Read(abs)
	return pr
}

// drainOpens applies worker probes, at the top of each build.
func (p *Pane) drainOpens() {
	for {
		select {
		case r := <-p.openRes:
			p.finishOpen(r.f, r.pr, p.largeFileBytes())
		default:
			return
		}
	}
}

// finishOpen fills a File from a probe — the UI-thread half of every
// open, remote (Loading placeholder) or local (fresh tab): binary and
// image previews, the paged log view over the limit, the text buffer.
func (p *Pane) finishOpen(f *File, pr openProbe, limit int64) {
	if limit <= 0 {
		limit = maxOpenSize
	}
	f.Loading = false
	if pr.err != nil {
		f.OpenErr = pr.err.Error()
		p.invalidate()
		return
	}
	fsys, abs := f.fs(), f.Path
	fi := pr.fi
	f.ModTime, f.Size = fi.ModTime, fi.Size
	if isVideoExt(abs) {
		f.Kind = fileVideo
		f.ReadOnly = true
		p.invalidate()
		return
	}
	if fi.Size > limit {
		f.ReadOnly = true
		if isBinary(pr.head) {
			f.Kind = fileBinary
			f.Bin = pr.head[:min(len(pr.head), hexPreviewBytes)]
		} else {
			f.Kind = fileLog
			f.Log = newLogView(fsys, abs, fi.Size, p.invalidate)
			if isCSV(fsys.Base(abs)) {
				f.Preview = true
			}
		}
		p.invalidate()
		return
	}
	data := pr.data
	if strings.EqualFold(filepath.Ext(abs), ".gif") {
		if dec, derr := ui.NewGIFDecoder(data); derr == nil {
			if vid, verr := ui.NewVideoPlayer(dec); verr == nil {
				f.Kind, f.Vid = fileImage, vid.SetLoop(true)
				f.ImgW, f.ImgH = vid.Size()
				p.invalidate()
				return
			}
		}
	}
	if isImageExt(abs) {
		if img, derr := ui.DecodeBitmap(data); derr == nil {
			f.Kind, f.Img = fileImage, img
			f.ImgW, f.ImgH = img.Size()
			p.invalidate()
			return
		}
	}
	// .svg stays a text file (XML source) but earns a preview toggle —
	// the vector image rides along in f.Img when it parses.
	if isSVG(abs) {
		if svg, serr := ui.ParseSVG(data); serr == nil {
			f.Img = svg
			f.Preview = true
		}
	}
	if isBinary(data) {
		f.Kind = fileBinary
		f.Bin = data[:min(len(data), hexPreviewBytes)]
		p.invalidate()
		return
	}
	buf := editor.NewBuffer(string(data)) // the buffer tracks CRLF
	buf.SetLanguage(detectLanguage(fsys.Base(abs), buf.String()))
	readOnly := fi.Size > maxEditableSize
	if fsys.Local() {
		if osfi, err := os.Stat(abs); err == nil {
			readOnly = readOnly || osfi.Mode().Perm()&0o200 == 0
		}
	}
	st := &editor.State{
		Buffer: buf, ReadOnly: readOnly,
		Font:        p.codeFont(),
		LineHeight:  p.codeLineHeight(),
		TabSize:     p.tabSize,
		SoftWrap:    p.softWrap,
		LineNumbers: p.lineNums,
		Theme:       codeTheme(p.th),
	}
	f.Buf, f.St, f.ReadOnly = buf, st, readOnly
	f.HTMLLoaded = false
	f.lastLSPVer = buf.Version()
	f.lastCaretOff = -1
	f.lspDocVersion = 1
	base := fsys.Base(abs)
	f.Preview = isMarkdown(base) || isCSV(base) || (isHTML(base) && p.canHTMLPreview())
	p.syncEditorHooks(f)
	// A new buffer's caret sits at its end; open at the top by default.
	st.GoTo(editor.Pos{Line: max(pr.line-1, 0), Col: max(pr.col-1, 0)})
	p.applyFallbackSymbolsIfEmpty(f)
	p.loadGitDiffBase(f)
	p.lspOpenFile(f)
	p.invalidate()
}

func isBinary(data []byte) bool {
	n := min(len(data), probeLen)
	probe := data[:n]
	if bytes.IndexByte(probe, 0) >= 0 {
		return true
	}
	if len(data) >= probeLen {
		probe = trimIncompleteUTF8Tail(probe)
	}
	return !utf8.Valid(probe)
}

// trimIncompleteUTF8Tail drops up to 3 trailing bytes when they form the
// prefix of a valid multi-byte UTF-8 rune split by a fixed-size probe slice.
func trimIncompleteUTF8Tail(b []byte) []byte {
	for i := 1; i <= 3 && i <= len(b); i++ {
		tail := b[len(b)-i:]
		if utf8.RuneStart(tail[0]) {
			if !utf8.FullRune(tail) {
				return b[:len(b)-i]
			}
			return b
		}
	}
	return b
}

// Save writes the active file back, preserving its line endings.
func (p *Pane) Save() error {
	f := p.Active()
	if f == nil || f.ReadOnly || f.Buf == nil {
		return nil
	}
	if p.lspFormatOnSave {
		p.formatBeforeSave(f)
	}
	var buf bytes.Buffer
	if _, err := f.Buf.WriteTo(&buf); err != nil { // writes CRLF back
		return err
	}
	if err := f.fs().Write(f.Path, buf.Bytes()); err != nil {
		return err
	}
	f.Buf.MarkSaved()
	if fi, err := f.fs().Stat(f.Path); err == nil {
		f.ModTime, f.Size = fi.ModTime, fi.Size
	}
	f.Conflict = false
	p.applyFallbackSymbolsIfEmpty(f)
	p.loadGitDiffBase(f)
	p.lspSaveFile(f)
	p.invalidate()
	return nil
}

// OpenDiff opens a read-only diff tab (the git panel's file diffs):
// path locates the worktree file for the tab's icon/tooltip and may be
// empty for commit diffs; title is the tab's text. A tab for the same
// title is replaced so re-clicking a change refreshes its diff.
func (p *Pane) OpenDiff(path, title string, fsys vfs.FS, oldText, newText string) {
	d := &editor.DiffState{
		Old:        editor.NewBuffer(oldText),
		New:        editor.NewBuffer(newText),
		Layout:     editor.DiffSplit,
		Inline:     editor.DiffInlineWord,
		Font:       p.codeFont(),
		LineHeight: p.codeLineHeight(),
		Theme:      codeTheme(p.th),
		TabSize:    p.tabSize,
		Wrap:       p.softWrap,
	}
	f := &File{Path: path, FS: fsys, Kind: fileDiff, ReadOnly: true, Diff: d, DiffTitle: title}
	for i, of := range p.files {
		if of.Kind == fileDiff && of.DiffTitle == title {
			p.files[i] = f
			p.active = i
			p.invalidate()
			return
		}
	}
	p.files = append(p.files, f)
	p.active = len(p.files) - 1
	p.invalidate()
}

// OpenText opens a read-only generated text (blame output, etc.) —
// an ordinary editor buffer, so find and highlight work.
func (p *Pane) OpenText(path, title, text string, fsys vfs.FS) {
	f := &File{Path: path, FS: fsys, Buf: editor.NewBuffer(text), ReadOnly: true, DiffTitle: title}
	f.Buf.SetLanguage(editor.LanguageFor(f.Name()))
	f.St = &editor.State{Buffer: f.Buf, ReadOnly: true,
		Font: p.codeFont(), LineHeight: p.codeLineHeight(),
		TabSize: p.tabSize, SoftWrap: p.softWrap, LineNumbers: p.lineNums,
		Theme: codeTheme(p.th)}
	for i, of := range p.files {
		if of.DiffTitle == title && of.Kind == fileText && of.ReadOnly {
			p.files[i] = f
			p.active = i
			p.invalidate()
			return
		}
	}
	p.files = append(p.files, f)
	p.active = len(p.files) - 1
	p.invalidate()
}

// Active returns the focused file.
func (p *Pane) Active() *File {
	if p.active < 0 || p.active >= len(p.files) {
		return nil
	}
	return p.files[p.active]
}

// CloseTab asks about a dirty file then drops it; the pane exits when
// its last file closes.
func (p *Pane) CloseTab(idx int) {
	if idx < 0 || idx >= len(p.files) {
		return
	}
	f := p.files[idx]
	if f.Dirty() && p.ask != nil {
		p.ask(i18n.T("gotta.editor.unsaved_title"), i18n.T("gotta.editor.unsaved_body", f.Name()), i18n.T("gotta.editor.close_anyway"), func() { p.dropFile(idx) })
		return
	}
	p.dropFile(idx)
}

// dropFile removes the file at idx, releasing its preview resources.
func (p *Pane) dropFile(idx int) {
	f := p.files[idx]
	p.cancelFileTimers(f)
	p.lspCloseFile(f)
	if p.renameFile == f {
		p.cancelRename()
	}
	if p.codeActionsFile == f {
		p.closeCodeActions()
	}
	if p.sigHelpFile == f {
		p.dismissSignatureHelp()
	}
	if f.Vid != nil {
		f.Vid.Close()
	}
	destroyHTMLWebView(f)
	destroyVideoPreview(f)
	p.files = append(p.files[:idx], p.files[idx+1:]...)
	if p.active >= len(p.files) {
		p.active = len(p.files) - 1
	}
	if len(p.files) == 0 {
		if p.onExit != nil {
			p.onExit()
		}
	}
	p.invalidate()
}

// CloseOthers closes every tab but idx's, confirming dirty files one
// at a time.
func (p *Pane) CloseOthers(idx int) {
	if idx < 0 || idx >= len(p.files) {
		return
	}
	keep := p.files[idx]
	p.closeWhere(func(f *File) bool { return f == keep })
}

// CloseRight closes the tabs after idx, confirming dirty files.
func (p *Pane) CloseRight(idx int) {
	keep := make(map[*File]bool, idx+1)
	for i := 0; i <= idx && i < len(p.files); i++ {
		keep[p.files[i]] = true
	}
	p.closeWhere(func(f *File) bool { return keep[f] })
}

// closeWhere drops the files keep rejects; a dirty file's confirm is
// chained so only one dialog shows at a time.
func (p *Pane) closeWhere(keep func(*File) bool) {
	var next func()
	next = func() {
		for i := len(p.files) - 1; i >= 0; i-- {
			f := p.files[i]
			if keep(f) {
				continue
			}
			if f.Dirty() && p.ask != nil {
				p.ask(i18n.T("gotta.editor.unsaved_title"), i18n.T("gotta.editor.unsaved_body", f.Name()), i18n.T("gotta.editor.close_anyway"), func() {
					if j := slices.Index(p.files, f); j >= 0 {
						p.dropFile(j)
					}
					next()
				})
				return
			}
			p.dropFile(i)
		}
	}
	next()
}

// FileAt returns the file at tab index idx, or nil.
func (p *Pane) FileAt(idx int) *File {
	if idx < 0 || idx >= len(p.files) {
		return nil
	}
	return p.files[idx]
}

// fileTip is a file's full location for the tab tooltip: an SSH file
// reads host:/path (with its -p args), local and WSL files their path.
func fileTip(f *File) string {
	if sh, ok := f.FS.(*vfs.SSHFS); ok {
		where := sh.Host
		if len(sh.Args) > 0 {
			where = strings.Join(sh.Args, " ") + " " + where
		}
		return where + ":" + f.Path
	}
	return f.Path
}

// CloseActive closes the focused tab (Ctrl+W semantics).
func (p *Pane) CloseActive() { p.CloseTab(p.active) }

// Close closes the pane at the owner's request. Dirty files are the
// caller's check (HasDirty); self-initiated exit goes through
// CloseTab's onExit instead.
func (p *Pane) Close() {
	if p.paneCancel != nil {
		p.paneCancel()
	}
	p.stopAllTimers()
	if p.lspUnsub != nil {
		p.lspUnsub()
		p.lspUnsub = nil
	}
	for _, f := range p.files {
		p.lspCloseFile(f)
		if f.Vid != nil {
			f.Vid.Close()
		}
		destroyHTMLWebView(f)
		destroyVideoPreview(f)
	}
	p.files, p.active = nil, -1
	p.invalidate()
}

// HasDirty reports whether any open file has unsaved changes.
func (p *Pane) HasDirty() bool {
	for _, f := range p.files {
		if f.Dirty() {
			return true
		}
	}
	return false
}

// Paths lists the open file paths, for session restore.
func (p *Pane) Paths() []string {
	var out []string
	for _, f := range p.files {
		if f.Kind == fileDiff || f.Kind == fileMerge {
			continue
		}
		out = append(out, f.Path)
	}
	return out
}

// ActivePath returns the active file's path, for restore.
func (p *Pane) ActivePath() string {
	if f := p.Active(); f != nil {
		return f.Path
	}
	return ""
}

// pollWatches reloads externally changed files: clean files silently,
// dirty ones flag a conflict notice. The view calls it each frame.
// Remote files skip the poll — a stat per file per tick is an ssh call.
func (p *Pane) pollWatches() {
	for _, f := range p.files {
		if f.Kind == fileDiff || f.Kind == fileMerge || !f.fs().Local() {
			continue
		}
		fi, err := f.fs().Stat(f.Path)
		if err != nil || (fi.ModTime.Equal(f.ModTime) && fi.Size == f.Size) {
			continue
		}
		if f.Kind == fileVideo {
			f.ModTime, f.Size = fi.ModTime, fi.Size
			continue
		}
		if !f.Dirty() {
			_ = f // reload below
			p.reload(f)
		} else {
			f.Conflict = true
		}
		f.ModTime, f.Size = fi.ModTime, fi.Size
	}
}

func (p *Pane) reload(f *File) {
	if f.Buf == nil {
		return
	}
	data, err := f.fs().Read(f.Path)
	if err != nil || isBinary(data) {
		return
	}
	pos := f.St.CursorPos()
	f.Buf.Reset(string(data))
	f.HTMLLoaded = false
	f.Buf.SetLanguage(detectLanguage(f.Name(), f.Buf.String()))
	maxLine := max(f.Buf.LineCount()-1, 0)
	f.St.GoTo(editor.Pos{Line: min(pos.Line, maxLine), Col: pos.Col})
	f.lastLSPVer = f.Buf.Version()
	p.applyFallbackSymbolsIfEmpty(f)
	p.loadGitDiffBase(f)
	p.lspNotifyImmediateChange(f)
}

// --- PaneContent -----------------------------------------------------------

// Title is the active file's name, or "Editor".
func (p *Pane) Title() string {
	if f := p.Active(); f != nil {
		return f.Name()
	}
	return "Editor"
}

// CWD returns the active file's directory (local files only — remote
// paths aren't a directory any local pane can cd to).
func (p *Pane) CWD() string {
	if f := p.Active(); f != nil && f.fs().Local() {
		return filepath.Dir(f.Path)
	}
	return ""
}

// Exited is always false: editor panes close via Close.
func (p *Pane) Exited() bool { return false }

// Focus focuses the editor.
func (p *Pane) Focus() { p.invalidate() }

// SetDim mirrors the terminal pane's inactive dimming hook (no-op: the
// workspace dims the whole leaf).
func (p *Pane) SetDim(bool)     {}
func (p *Pane) SetFocused(bool) {}

// SetInvalidate registers the repaint callback.
func (p *Pane) SetInvalidate(fn func()) {
	p.workMu.Lock()
	p.onChange = fn
	p.workMu.Unlock()
}

func (p *Pane) invalidate() {
	p.workMu.Lock()
	fn := p.onChange
	p.workMu.Unlock()
	if fn != nil {
		fn()
	}
}

// OnTitleUpdate registers the title-changed callback.
func (p *Pane) OnTitleUpdate(fn func(string)) { p.onTitle = fn }

func codeTheme(th *theme.Theme) *editor.Theme {
	if th == nil {
		th = theme.Dark
	}
	u := th.UI()
	return editor.DefaultTheme(u)
}

// View builds the pane element: a file-tab strip over the active editor
// and a footer (Warp's editor footer:
