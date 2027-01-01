package editorpane

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/i18n"
	"gotta/internal/lsp"
)

// ProjectTargetOption describes one selectable solution (.sln/.slnx) or
// project (.csproj) target that can be loaded into the C# LSP server.
type ProjectTargetOption struct {
	Path    string
	RelPath string
	Label   string
	Kind    string // "solution" or "project"
	Active  bool
}

type lspInstallCapability struct {
	canInstall bool
	method     string
}

type dockTabKind int

const (
	dockProblems dockTabKind = iota
	dockReferences
	dockHierarchy
	dockOutline
)

type locKind int

const (
	locDefinition locKind = iota
	locTypeDefinition
	locImplementation
)

type refItem struct {
	Loc     lsp.Location
	Path    string
	Line    int // 1-based
	Col     int // 1-based
	Preview string
}

type problemItem struct {
	Path string
	Diag lsp.Diagnostic
	Line int // 1-based
	Col  int // 1-based
}

// detectLanguage resolves the editor syntax highlighter for filename and text,
// ensuring C#, Python, Go, Rust, config/project files, scripts, and shebang
// scripts pick a sensible highlighter.
func detectLanguage(name, text string) *editor.Language {
	if l := editor.LanguageForText(name, text); l != nil {
		return l
	}
	base := strings.ToLower(filepath.Base(name))
	ext := strings.ToLower(filepath.Ext(name))
	if strings.HasPrefix(base, ".env.") {
		return editor.LanguageFor("config.toml")
	}
	if strings.HasPrefix(base, "dockerfile") {
		return editor.LanguageFor("Dockerfile")
	}
	switch base {
	case "go.mod", "go.work", "go.sum":
		return editor.LanguageFor("main.go")
	case ".env", ".gitignore", ".dockerignore", ".gitattributes":
		return editor.LanguageFor("config.toml")
	}
	switch ext {
	case ".cake":
		return editor.LanguageFor("script.cs")
	case ".csproj", ".props", ".targets", ".fsproj", ".vbproj", ".slnx", ".xaml", ".axaml", ".config", ".nuspec", ".resx":
		return editor.LanguageFor("project.xml")
	case ".razor", ".cshtml", ".aspx", ".jsp":
		return editor.LanguageFor("index.html")
	case ".ps1", ".psm1", ".psd1", ".bat", ".cmd":
		return editor.LanguageFor("script.sh")
	case ".env", ".gitignore", ".dockerignore", ".gitattributes", ".sln", ".conf", ".cfg", ".ini", ".cnf", ".nsh":
		return editor.LanguageFor("config.toml")
	}
	return nil
}

// ---------------------------------------------------------------------------
// UI-thread work queue & lifecycle helpers
// ---------------------------------------------------------------------------

// post enqueues fn to run on the UI thread during the next View pass and
// schedules a repaint. Safe from any goroutine.
func (p *Pane) post(fn func()) {
	if fn == nil {
		return
	}
	p.workMu.Lock()
	p.workQueue = append(p.workQueue, fn)
	p.workMu.Unlock()
	p.invalidate()
}

// drainWork executes all pending UI-thread callbacks. Called at the top of View.
func (p *Pane) drainWork() {
	for {
		p.workMu.Lock()
		if len(p.workQueue) == 0 {
			p.workMu.Unlock()
			return
		}
		batch := p.workQueue
		p.workQueue = nil
		p.workMu.Unlock()
		for _, fn := range batch {
			fn()
		}
	}
}

func (p *Pane) baseCtx() context.Context {
	if p.paneCtx != nil {
		return p.paneCtx
	}
	return context.Background()
}

func (p *Pane) changeDebounce() time.Duration {
	if p.lspChangeDebounce > 0 {
		return p.lspChangeDebounce
	}
	return 150 * time.Millisecond
}

func (p *Pane) cancelFileTimers(f *File) {
	p.timerMu.Lock()
	defer p.timerMu.Unlock()
	if t, ok := p.debounceTimers[f]; ok {
		t.Stop()
		delete(p.debounceTimers, f)
	}
	if t, ok := p.inlayTimers[f]; ok {
		t.Stop()
		delete(p.inlayTimers, f)
	}
	if t, ok := p.highlightTimers[f]; ok {
		t.Stop()
		delete(p.highlightTimers, f)
	}
}

func (p *Pane) stopAllTimers() {
	p.timerMu.Lock()
	defer p.timerMu.Unlock()
	for f, t := range p.debounceTimers {
		t.Stop()
		delete(p.debounceTimers, f)
	}
	for f, t := range p.inlayTimers {
		t.Stop()
		delete(p.inlayTimers, f)
	}
	for f, t := range p.highlightTimers {
		t.Stop()
		delete(p.highlightTimers, f)
	}
}

func (p *Pane) hasFile(f *File) bool {
	return f != nil && slices.Contains(p.files, f)
}

// ---------------------------------------------------------------------------
// Public LSP Contract on *Pane
// ---------------------------------------------------------------------------

// SetLSPManager attaches (or detaches when nil) the shared LSP Manager.
// Safe to call before or after OpenFile; idempotent when m is unchanged.
func (p *Pane) SetLSPManager(m *lsp.Manager) {
	if p.lspMgr == m {
		return
	}
	if p.lspUnsub != nil {
		p.lspUnsub()
		p.lspUnsub = nil
	}
	if p.lspMgr != nil {
		for _, f := range p.files {
			p.lspCloseFile(f)
		}
	}
	p.lspMgr = m
	p.lspInstallCap = nil
	p.lspInstallProbing = nil
	p.lspInstallProgress = nil
	if m != nil {
		if statuses := m.AllInstallStatuses(); len(statuses) > 0 {
			p.lspInstallProgress = statuses
		}
		var notifyPending atomic.Bool
		p.lspUnsub = m.Subscribe(func() {
			if notifyPending.CompareAndSwap(false, true) {
				p.post(func() {
					notifyPending.Store(false)
					p.onLSPManagerEvent()
				})
			}
		})
	}
	for _, f := range p.files {
		p.syncEditorHooks(f)
		if m != nil && p.lspEnabled {
			p.lspOpenFile(f)
		} else if f.St != nil {
			f.lspDiags = nil
			f.symbols = nil
			f.inlayHints = nil
			f.St.SetDiagnostics(f.Buf.Version(), nil)
			f.St.SetInlays(nil)
		}
	}
	p.invalidate()
}

// SetLSPConfig live-applies LSP toggle settings. Idempotent fast path when
// called per frame by workspace settings sync.
func (p *Pane) SetLSPConfig(enabled, inlayHints, formatOnSave bool) {
	if p.lspEnabled == enabled && p.lspInlayHints == inlayHints && p.lspFormatOnSave == formatOnSave {
		return
	}
	prevEnabled := p.lspEnabled
	prevInlays := p.lspInlayHints
	p.lspEnabled = enabled
	p.lspInlayHints = inlayHints
	p.lspFormatOnSave = formatOnSave

	if !enabled && prevEnabled {
		p.cancelRename()
		p.closeCodeActions()
		p.dismissSignatureHelp()
		for _, f := range p.files {
			p.cancelFileTimers(f)
			p.lspCloseFile(f)
			f.lspDiags = nil
			f.symbols = nil
			f.inlayHints = nil
			if f.St != nil && f.Buf != nil {
				f.St.SetDiagnostics(f.Buf.Version(), nil)
				f.St.SetInlays(nil)
			}
			p.syncEditorHooks(f)
		}
	} else if enabled && !prevEnabled {
		for _, f := range p.files {
			p.syncEditorHooks(f)
			p.lspOpenFile(f)
		}
	} else if enabled && inlayHints != prevInlays {
		if !inlayHints {
			for _, f := range p.files {
				f.inlayHints = nil
				if f.St != nil {
					f.St.SetInlays(nil)
				}
			}
		} else if f := p.Active(); f != nil {
			p.refreshInlayHints(f)
		}
	}
	p.invalidate()
}

// SetLSPAutoStart controls whether opening a supported file automatically
// spawns its language server (default true). When false, open files attach
// only if a matching server is already running; users can explicitly start
// the server via RestartLSP(). Idempotent when autoStart is unchanged.
func (p *Pane) SetLSPAutoStart(autoStart bool) {
	if p.lspAutoStart == autoStart {
		return
	}
	p.lspAutoStart = autoStart
	if autoStart && p.lspEnabled && p.lspMgr != nil && !p.demoActive {
		for _, f := range p.files {
			if !f.lspOpened && p.lspActiveForFile(f) {
				p.lspOpenFile(f)
			}
		}
	}
	p.invalidate()
}

// SetOnOpenLocation registers the callback invoked when jumping to a file
// location (1-based line and col). When nil, locations open in this pane.
func (p *Pane) SetOnOpenLocation(fn func(path string, line, col int)) {
	p.onOpenLocation = fn
}

// SetOnOpenConfig registers the callback invoked when the user chooses
// "Open lsp.toml" from the LSP status menu.
func (p *Pane) SetOnOpenConfig(fn func(path string)) {
	p.onOpenConfig = fn
}

// SetOnCopyText registers the callback invoked when copying install commands
// or diagnostic messages. Falls back to ui.Services.WriteClipboard when nil.
func (p *Pane) SetOnCopyText(fn func(text string)) {
	p.onCopyText = fn
}

// GotoDefinition jumps to the definition of the symbol under the caret.
func (p *Pane) GotoDefinition() {
	f := p.Active()
	if f == nil || f.St == nil || f.Buf == nil {
		return
	}
	p.gotoLocationAt(f, f.St.Cursor(), locDefinition)
}

// GotoTypeDefinition jumps to the type definition of the symbol under the caret.
func (p *Pane) GotoTypeDefinition() {
	f := p.Active()
	if f == nil || f.St == nil || f.Buf == nil {
		return
	}
	p.gotoLocationAt(f, f.St.Cursor(), locTypeDefinition)
}

// GotoImplementation jumps to implementations of the symbol under the caret.
func (p *Pane) GotoImplementation() {
	f := p.Active()
	if f == nil || f.St == nil || f.Buf == nil {
		return
	}
	p.gotoLocationAt(f, f.St.Cursor(), locImplementation)
}

// SetProjectTargetsProvider registers a callback returning selectable solution
// and project targets (e.g. .sln, .slnx, .csproj) for the given file.
func (p *Pane) SetProjectTargetsProvider(fn func(filePath string) []ProjectTargetOption) {
	p.projectTargetsFn = fn
}

// SetOnSelectProjectTarget registers a callback invoked when the user chooses
// a solution/project target to load into LSP from the editor banner or footer.
func (p *Pane) SetOnSelectProjectTarget(fn func(targetPath string)) {
	p.onSelectProjectTarget = fn
}

func (p *Pane) projectTargetsFor(filePath string) []ProjectTargetOption {
	if p.projectTargetsFn == nil || filePath == "" {
		return nil
	}
	return p.projectTargetsFn(filePath)
}

func (p *Pane) lspQueryTimeout(client *lsp.Client, base, indexing time.Duration) time.Duration {
	if client != nil {
		switch client.State() {
		case lsp.StateStarting, lsp.StateIndexing:
			return indexing
		}
	}
	return base
}

func friendlyLSPError(err error, serverName string) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		if serverName != "" {
			return tr(
				fmt.Sprintf("Request timed out — %s may still be indexing the solution.", serverName),
				fmt.Sprintf("请求超时 — %s 可能仍在索引解决方案，请稍后重试。", serverName),
			)
		}
		return tr(
			"Request timed out — language server may still be indexing the solution.",
			"请求超时 — 语言服务可能仍在索引解决方案，请稍后重试。",
		)
	}
	return err.Error()
}

func (p *Pane) serverDisplayNameForFile(path string) string {
	if p.lspMgr != nil && p.lspMgr.Registry() != nil {
		if spec, ok := p.lspMgr.Registry().MatchFile(path); ok && spec.Name != "" {
			return spec.Name
		}
	}
	return ""
}

// FindReferences queries LSP references at the caret and opens the References dock.
func (p *Pane) FindReferences() {
	f := p.Active()
	if f == nil || f.St == nil || f.Buf == nil {
		return
	}
	if p.demoActive && len(p.refs) > 0 {
		p.dockOpen = true
		p.dockTab = dockReferences
		p.invalidate()
		return
	}
	if p.demoActive || !p.lspActiveForFile(f) {
		return
	}
	snap := f.Buf.Snapshot()
	text := snap.String()
	off := f.St.Cursor()
	pos := lsp.UTF8OffsetToPosition(text, off)
	word := wordAtOffset(text, off)
	p.runFindReferences(f.Path, text, max(1, f.lspDocVersion), pos, word)
}

func (p *Pane) retryFindReferences() {
	if p.refsLastPath == "" {
		return
	}
	text := ""
	docVer := 1
	for _, f := range p.files {
		if f.Buf != nil && f.fs().Local() && lsp.NormalizePath(f.Path) == lsp.NormalizePath(p.refsLastPath) {
			text = f.Buf.Snapshot().String()
			docVer = max(1, f.lspDocVersion)
			break
		}
	}
	if text == "" {
		if data, err := os.ReadFile(p.refsLastPath); err == nil {
			text = string(data)
		}
	}
	p.runFindReferences(p.refsLastPath, text, docVer, p.refsLastPos, p.refsLastWord)
}

func (p *Pane) cancelFindReferences() {
	if p.refsCancel != nil {
		p.refsCancel()
		p.refsCancel = nil
	}
	if p.refsLoading {
		p.refsLoading = false
		p.invalidate()
	}
}

func (p *Pane) runFindReferences(path, text string, docVer int, pos lsp.Position, word string) {
	if p.lspMgr == nil {
		return
	}
	if p.refsCancel != nil {
		p.refsCancel()
		p.refsCancel = nil
	}
	reqCtx, cancel := context.WithCancel(p.baseCtx())
	p.refsSeq++
	seq := p.refsSeq
	p.refsCancel = cancel
	p.refsLoading = true
	p.refsErr = ""
	p.refsSymbol = word
	p.refs = nil
	p.refsPreviewSt = nil
	p.refsPreviewPath = ""
	p.refsPreviewLine = 0
	p.refsLastPath = path
	p.refsLastPos = pos
	p.refsLastWord = word
	p.dockOpen = true
	p.dockTab = dockReferences
	p.invalidate()

	uri := lsp.PathToURI(path)
	mgr := p.lspMgr
	openBufs := p.snapshotOpenBuffers()
	serverName := p.serverDisplayNameForFile(path)

	go func() {
		defer cancel()
		client, err := mgr.EnsureDocumentOpen(reqCtx, path, text, docVer)
		if err != nil || client == nil {
			if errors.Is(err, context.Canceled) {
				p.post(func() {
					if p.refsSeq == seq {
						p.refsLoading = false
						p.refsCancel = nil
					}
				})
				return
			}
			msg := friendlyLSPError(err, serverName)
			if msg == "" {
				msg = tr("Language server not ready", "语言服务未就绪")
			}
			p.post(func() {
				if p.refsSeq == seq {
					p.refsLoading = false
					p.refsCancel = nil
					p.refsErr = msg
				}
			})
			return
		}
		timeout := p.lspQueryTimeout(client, 30*time.Second, 60*time.Second)
		qCtx, qCancel := context.WithTimeout(reqCtx, timeout)
		defer qCancel()
		locs, err := client.References(qCtx, uri, pos, true)
		if err != nil {
			if errors.Is(err, context.Canceled) && reqCtx.Err() != nil {
				p.post(func() {
					if p.refsSeq == seq {
						p.refsLoading = false
						p.refsCancel = nil
					}
				})
				return
			}
			msg := friendlyLSPError(err, serverName)
			p.post(func() {
				if p.refsSeq == seq {
					p.refsLoading = false
					p.refsCancel = nil
					p.refsErr = msg
				}
			})
			return
		}
		items := buildRefItems(locs, openBufs)
		p.post(func() {
			if p.refsSeq != seq {
				return
			}
			p.refsLoading = false
			p.refsCancel = nil
			p.refsErr = ""
			p.refs = items
			if f := p.Active(); f != nil && f.fs().Local() && lsp.NormalizePath(f.Path) == lsp.NormalizePath(path) {
				p.applyReferenceHighlights(f, locs)
			}
			if len(items) > 0 {
				p.selectReferenceRow(0)
			}
		})
	}()
}

// StartRename validates renameability via PrepareRename (when advertised) and
// opens the inline Rename bar pre-filled with the symbol under the caret.
func (p *Pane) StartRename() {
	f := p.Active()
	if f == nil || f.St == nil || f.Buf == nil || f.ReadOnly {
		return
	}
	snap := f.Buf.Snapshot()
	text := snap.String()
	off := f.St.Cursor()
	pos := lsp.UTF8OffsetToPosition(text, off)
	word := wordAtOffset(text, off)

	if p.demoActive && p.lspMgr == nil {
		p.openRenameBar(f, pos, word)
		return
	}
	if p.demoActive || !p.lspActiveForFile(f) {
		return
	}
	path := f.Path
	uri := lsp.PathToURI(path)
	mgr := p.lspMgr
	ctx := p.baseCtx()

	client, ok := mgr.ClientForFile(path)
	if !ok {
		go func() {
			cl, err := mgr.EnsureClientForFile(ctx, path)
			if err != nil || cl == nil {
				return
			}
			p.prepareAndOpenRename(ctx, cl, f, uri, pos, text, word)
		}()
		return
	}
	if !client.Capabilities().RenameProvider.PrepareProvider {
		p.openRenameBar(f, pos, word)
		return
	}
	go p.prepareAndOpenRename(ctx, client, f, uri, pos, text, word)
}

func (p *Pane) prepareAndOpenRename(ctx context.Context, client *lsp.Client, f *File, uri string, pos lsp.Position, text, fallbackWord string) {
	if !client.Capabilities().RenameProvider.PrepareProvider {
		p.post(func() {
			if p.hasFile(f) {
				p.openRenameBar(f, pos, fallbackWord)
			}
		})
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := client.PrepareRename(reqCtx, uri, pos)
	if err != nil {
		p.post(func() {
			p.errMsg = err.Error()
		})
		return
	}
	if res == nil {
		p.post(func() {
			p.errMsg = tr("Symbol cannot be renamed here", "此处符号无法重命名")
		})
		return
	}
	placeholder := res.Placeholder
	if placeholder == "" && res.Range != (lsp.Range{}) {
		a, b := lsp.LSPRangeToUTF8Offsets(text, res.Range)
		if b > a && b <= len(text) {
			placeholder = text[a:b]
		}
	}
	if placeholder == "" {
		placeholder = fallbackWord
	}
	p.post(func() {
		if p.hasFile(f) {
			p.openRenameBar(f, pos, placeholder)
		}
	})
}

func (p *Pane) openRenameBar(f *File, pos lsp.Position, initial string) {
	p.closeCodeActions()
	p.closeSymJump()
	p.renameOpen = true
	p.renameFile = f
	p.renamePos = pos
	p.renameOrig = initial
	p.renameText = initial
	p.renameWantFocus = true
	p.renameErr = ""
	p.renameBusy = false
	p.invalidate()
}

func (p *Pane) cancelRename() {
	p.renameOpen = false
	p.renameFile = nil
	p.renameErr = ""
	p.renameBusy = false
	p.invalidate()
}

func (p *Pane) commitRename() {
	if !p.renameOpen || p.renameBusy {
		return
	}
	f := p.renameFile
	newName := strings.TrimSpace(p.renameText)
	if f == nil || !p.hasFile(f) || newName == "" || newName == p.renameOrig {
		p.cancelRename()
		return
	}
	if p.lspMgr == nil || !p.lspEnabled {
		p.cancelRename()
		return
	}
	path := f.Path
	uri := lsp.PathToURI(path)
	pos := p.renamePos
	docVer := max(1, f.lspDocVersion)
	text := ""
	if f.Buf != nil {
		text = f.Buf.Snapshot().String()
	}
	mgr := p.lspMgr
	ctx := p.baseCtx()
	p.renameBusy = true
	p.renameErr = ""
	p.invalidate()

	go func() {
		client, err := mgr.EnsureDocumentOpen(ctx, path, text, docVer)
		if err != nil || client == nil {
			p.post(func() {
				p.renameBusy = false
				if err != nil {
					p.renameErr = friendlyLSPError(err, p.serverDisplayNameForFile(path))
				}
			})
			return
		}
		timeout := p.lspQueryTimeout(client, 30*time.Second, 60*time.Second)
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		we, err := client.Rename(reqCtx, uri, pos, newName)
		if err != nil {
			p.post(func() {
				p.renameBusy = false
				p.renameErr = friendlyLSPError(err, p.serverDisplayNameForFile(path))
			})
			return
		}
		if we == nil {
			p.post(func() {
				p.cancelRename()
			})
			return
		}
		p.post(func() {
			p.cancelRename()
			p.applyWorkspaceEdit(*we)
		})
	}()
}

// OpenCodeActions queries LSP code actions at the caret/selection and opens
// the compact quick-fix popover.
func (p *Pane) OpenCodeActions() {
	f := p.Active()
	if f == nil || f.St == nil || f.Buf == nil {
		return
	}
	if p.demoActive || !p.lspActiveForFile(f) {
		return
	}
	p.cancelRename()
	p.closeSymJump()

	snap := f.Buf.Snapshot()
	text := snap.String()
	sel := f.St.Selection()
	a, b := min(sel.Anchor, sel.Head), max(sel.Anchor, sel.Head)
	rng := lsp.UTF8RangeToLSPRange(text, a, b)

	// Collect diagnostics overlapping the cursor/selection.
	var matching []lsp.Diagnostic
	for _, d := range f.lspDiags {
		if rangesIntersect(d.Range, rng) {
			matching = append(matching, d)
		}
	}
	// If caret is collapsed on a diagnostic, widen query range to that diagnostic.
	if a == b && len(matching) > 0 {
		rng = matching[0].Range
	}

	p.codeActionsOpen = true
	p.codeActionsFile = f
	p.codeActions = nil
	p.codeActionsSel = 0
	p.codeActionsLoading = true
	p.codeActionsErr = ""
	p.invalidate()

	path := f.Path
	uri := lsp.PathToURI(path)
	docVer := max(1, f.lspDocVersion)
	mgr := p.lspMgr
	ctx := p.baseCtx()

	go func() {
		client, err := mgr.EnsureDocumentOpen(ctx, path, text, docVer)
		if err != nil || client == nil {
			p.post(func() {
				p.codeActionsLoading = false
				if err != nil {
					p.codeActionsErr = friendlyLSPError(err, p.serverDisplayNameForFile(path))
				}
			})
			return
		}
		timeout := p.lspQueryTimeout(client, 15*time.Second, 30*time.Second)
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		actions, err := client.CodeAction(reqCtx, uri, rng, matching, nil)
		if err != nil {
			p.post(func() {
				p.codeActionsLoading = false
				p.codeActionsErr = friendlyLSPError(err, p.serverDisplayNameForFile(path))
			})
			return
		}
		sort.SliceStable(actions, func(i, j int) bool {
			if actions[i].IsPreferred != actions[j].IsPreferred {
				return actions[i].IsPreferred
			}
			return false
		})
		p.post(func() {
			if !p.codeActionsOpen || p.codeActionsFile != f {
				return
			}
			p.codeActions = actions
			p.codeActionsSel = 0
			p.codeActionsLoading = false
			p.codeActionsErr = ""
		})
	}()
}

func (p *Pane) closeCodeActions() {
	p.codeActionsOpen = false
	p.codeActionsFile = nil
	p.codeActions = nil
	p.codeActionsSel = 0
	p.codeActionsLoading = false
	p.codeActionsErr = ""
	p.invalidate()
}

func (p *Pane) executeCodeAction(idx int) {
	if idx < 0 || idx >= len(p.codeActions) {
		return
	}
	act := p.codeActions[idx]
	if act.Disabled != nil {
		return
	}
	f := p.codeActionsFile
	p.closeCodeActions()

	if act.Edit != nil {
		p.applyWorkspaceEdit(*act.Edit)
	}
	if act.Command != nil && f != nil && p.lspMgr != nil && p.lspEnabled {
		cmd := *act.Command
		path := f.Path
		mgr := p.lspMgr
		ctx := p.baseCtx()
		go func() {
			client, ok := mgr.ClientForFile(path)
			if !ok {
				return
			}
			reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if _, err := client.ExecuteCommand(reqCtx, cmd.Command, cmd.Arguments); err != nil {
				p.post(func() {
					p.errMsg = err.Error()
				})
			}
		}()
	}
}

// FormatDocument formats the active file via LSP textDocument/formatting,
// falling back to built-in stdlib formatting (.go/.json/.jsonc) when no LSP
// formatter is active.
func (p *Pane) FormatDocument() {
	f := p.Active()
	if f == nil || f.Buf == nil || f.ReadOnly {
		return
	}
	if p.lspActiveForFile(f) {
		path := f.Path
		uri := lsp.PathToURI(path)
		opts := p.formattingOptions(f)
		snapVer := f.Buf.Version()
		mgr := p.lspMgr
		ctx := p.baseCtx()

		if client, ok := mgr.ClientForFile(path); ok {
			if client.Capabilities().DocumentFormattingProvider.Enabled {
				go func() {
					reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
					defer cancel()
					edits, err := client.Formatting(reqCtx, uri, opts)
					p.post(func() {
						if !p.hasFile(f) || f.Buf == nil {
							return
						}
						if err != nil {
							p.formatOfflineFallback(f, err)
							return
						}
						if len(edits) == 0 || f.Buf.Version() != snapVer {
							return
						}
						p.applyTextEditsToBuffer(f, edits)
					})
				}()
				return
			}
		} else if p.lspAutoStart && !formattable(f.Name()) {
			go func() {
				cl, err := mgr.EnsureClientForFile(ctx, path)
				if err != nil || cl == nil || !cl.Capabilities().DocumentFormattingProvider.Enabled {
					return
				}
				reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
				defer cancel()
				edits, err := cl.Formatting(reqCtx, uri, opts)
				p.post(func() {
					if !p.hasFile(f) || f.Buf == nil {
						return
					}
					if err != nil {
						p.errMsg = err.Error()
						return
					}
					if len(edits) == 0 || f.Buf.Version() != snapVer {
						return
					}
					p.applyTextEditsToBuffer(f, edits)
				})
			}()
			return
		}
	}
	p.formatOfflineFallback(f, nil)
}

func (p *Pane) formatOfflineFallback(f *File, lspErr error) {
	if formattable(f.Name()) {
		out, err := formatSource(f.Name(), f.Buf.String())
		if err != nil {
			p.errMsg = err.Error()
			p.invalidate()
			return
		}
		if out != f.Buf.String() {
			f.Buf.Set(out)
			f.lastLSPVer = f.Buf.Version()
			p.lspNotifyImmediateChange(f)
		}
		p.invalidate()
		return
	}
	if lspErr != nil {
		p.errMsg = lspErr.Error()
		p.invalidate()
	}
}

func (p *Pane) formatBeforeSave(f *File) {
	if f == nil || f.Buf == nil || f.ReadOnly {
		return
	}
	if p.lspActiveForFile(f) {
		if client, ok := p.lspMgr.ClientForFile(f.Path); ok && client.Capabilities().DocumentFormattingProvider.Enabled {
			reqCtx, cancel := context.WithTimeout(p.baseCtx(), 1500*time.Millisecond)
			edits, err := client.Formatting(reqCtx, lsp.PathToURI(f.Path), p.formattingOptions(f))
			cancel()
			if err == nil && len(edits) > 0 {
				p.applyTextEditsToBuffer(f, edits)
				return
			}
		}
	}
	if formattable(f.Name()) {
		if out, err := formatSource(f.Name(), f.Buf.String()); err == nil && out != f.Buf.String() {
			f.Buf.Set(out)
			f.lastLSPVer = f.Buf.Version()
			p.lspNotifyImmediateChange(f)
		}
	}
}

func (p *Pane) formattingOptions(f *File) lsp.FormattingOptions {
	tabSize := p.tabSize
	if tabSize <= 0 {
		tabSize = 4
	}
	hardTabs := false
	if f != nil && f.Buf != nil {
		if lang := f.Buf.Language(); lang != nil {
			if lang.TabSize > 0 && p.tabSize <= 0 {
				tabSize = lang.TabSize
			}
			hardTabs = lang.HardTabs
		}
	}
	return lsp.FormattingOptions{
		TabSize:                tabSize,
		InsertSpaces:           !hardTabs,
		TrimTrailingWhitespace: true,
		InsertFinalNewline:     true,
	}
}

// OpenDocumentSymbols opens the Document Symbols quick-jump popover for the
// active file (refreshing symbols from LSP when connected).
func (p *Pane) OpenDocumentSymbols() {
	f := p.Active()
	if f == nil || f.Buf == nil || f.St == nil {
		return
	}
	p.cancelRename()
	p.closeCodeActions()
	p.symJumpOpen = true
	p.symJumpQuery = ""
	p.symJumpSel = 0
	p.symJumpWantFocus = true
	if p.lspActiveForFile(f) && !p.demoActive {
		p.refreshDocumentSymbols(f)
	}
	p.invalidate()
}

func (p *Pane) closeSymJump() {
	p.symJumpOpen = false
	p.symJumpQuery = ""
	p.symJumpSel = 0
	p.symJumpWantFocus = false
	p.invalidate()
}

// NextDiagnostic moves the caret to the next diagnostic in the active file
// (wrapping around), or to the next problem in the workspace.
func (p *Pane) NextDiagnostic() { p.stepDiagnostic(1) }

// PrevDiagnostic moves the caret to the previous diagnostic in the active file
// (wrapping around), or to the previous problem in the workspace.
func (p *Pane) PrevDiagnostic() { p.stepDiagnostic(-1) }

func (p *Pane) stepDiagnostic(dir int) {
	f := p.Active()
	if f != nil && f.Buf != nil && f.St != nil && len(f.lspDiags) > 0 {
		text := f.Buf.String()
		cur := lsp.UTF8OffsetToPosition(text, f.St.Cursor())
		sorted := slices.Clone(f.lspDiags)
		sort.SliceStable(sorted, func(i, j int) bool {
			return sorted[i].Range.Start.Compare(sorted[j].Range.Start) < 0
		})
		targetIdx := -1
		if dir > 0 {
			for i, d := range sorted {
				if d.Range.Start.Compare(cur) > 0 {
					targetIdx = i
					break
				}
			}
			if targetIdx < 0 {
				targetIdx = 0
			}
		} else {
			for i := len(sorted) - 1; i >= 0; i-- {
				if sorted[i].Range.Start.Compare(cur) < 0 {
					targetIdx = i
					break
				}
			}
			if targetIdx < 0 {
				targetIdx = len(sorted) - 1
			}
		}
		d := sorted[targetIdx]
		off := lsp.PositionToUTF8Offset(text, d.Range.Start)
		f.St.GoTo(f.Buf.Pos(off))
		p.invalidate()
		return
	}
	probs := p.allProblems()
	if len(probs) == 0 {
		return
	}
	target := probs[0]
	if dir < 0 {
		target = probs[len(probs)-1]
	}
	p.jumpToFilePos(target.Path, target.Line, target.Col)
}

// RestartLSP restarts the language server associated with the active file.
func (p *Pane) RestartLSP() {
	if p.lspMgr == nil || !p.lspEnabled {
		return
	}
	f := p.Active()
	if f == nil || !f.fs().Local() {
		return
	}
	spec, ok := p.lspMgr.Registry().MatchFile(f.Path)
	if !ok {
		return
	}
	root := p.lspMgr.ResolveRootForFile(spec, f.Path)
	mgr := p.lspMgr
	ctx := p.baseCtx()

	go func() {
		reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if err := mgr.RestartServer(reqCtx, root, spec.ID); err != nil {
			p.post(func() {
				p.errMsg = err.Error()
			})
			return
		}
		p.post(func() {
			for _, of := range p.files {
				if !of.lspOpened && p.lspActiveForFile(of) {
					p.lspOpenFile(of)
				}
			}
			p.onLSPManagerEvent()
			if cur := p.Active(); cur != nil && p.lspActiveForFile(cur) {
				p.refreshDocumentSymbols(cur)
				if p.lspInlayHints {
					p.refreshInlayHints(cur)
				}
				p.refreshPullDiagnostics(cur)
			}
		})
	}()
}

// InstallLSP installs the language server for the active file off the UI
// thread, streaming InstallProgress updates back to the UI and auto-attaching
// open documents once verified.
func (p *Pane) InstallLSP() {
	if p.demoActive || p.lspMgr == nil || !p.lspEnabled {
		return
	}
	f := p.Active()
	if f == nil || !f.fs().Local() || f.Kind != fileText || f.DiffTitle != "" {
		return
	}
	spec, ok := p.lspMgr.Registry().MatchFile(f.Path)
	if !ok {
		return
	}
	if p.lspMgr.InstallStatus(spec.ID).State == lsp.InstallRunning {
		return
	}
	mgr := p.lspMgr
	ctx := p.baseCtx()
	serverID := spec.ID
	displayName := spec.Name
	if displayName == "" {
		displayName = serverID
	}

	if p.lspInstallProgress == nil {
		p.lspInstallProgress = make(map[string]lsp.InstallProgress)
	}
	p.lspInstallProgress[serverID] = lsp.InstallProgress{
		ServerID: serverID,
		State:    lsp.InstallRunning,
		Step:     i18n.T("gotta.lsp.installing"),
		Percent:  -1,
	}
	p.invalidate()

	go func() {
		var lastPost time.Time
		var lastPct = -2
		var lastStep string
		onProgress := func(prog lsp.InstallProgress) {
			now := time.Now()
			if prog.State == lsp.InstallRunning && prog.Percent == lastPct && prog.Step == lastStep && now.Sub(lastPost) < 50*time.Millisecond {
				return
			}
			lastPost = now
			lastPct = prog.Percent
			lastStep = prog.Step
			snap := prog.Clone()
			p.post(func() {
				if p.demoActive || p.lspMgr != mgr {
					return
				}
				if p.lspInstallProgress == nil {
					p.lspInstallProgress = make(map[string]lsp.InstallProgress)
				}
				p.lspInstallProgress[serverID] = snap
			})
		}

		installCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		finalProg, err := mgr.InstallServer(installCtx, serverID, onProgress)
		p.post(func() {
			if p.demoActive || p.lspMgr != mgr {
				return
			}
			if p.lspInstallProgress == nil {
				p.lspInstallProgress = make(map[string]lsp.InstallProgress)
			}
			p.lspInstallProgress[serverID] = finalProg.Clone()
			if err != nil {
				if !errors.Is(err, context.Canceled) && !errors.Is(err, lsp.ErrInstallInProgress) {
					p.errMsg = i18n.T("gotta.lsp.install_failed_msg", displayName, err.Error())
				}
				p.invalidate()
				return
			}

			p.errMsg = ""
			if p.lspInstallCap != nil {
				delete(p.lspInstallCap, serverID)
			}
			needManualStart := false
			if cur := p.Active(); cur != nil && cur.fs().Local() && cur.Kind == fileText && cur.DiffTitle == "" {
				if curSpec, ok := mgr.Registry().MatchFile(cur.Path); ok && curSpec.ID == serverID {
					if _, running := mgr.ClientForFile(cur.Path); !running {
						needManualStart = true
					}
				}
			}
			for _, of := range p.files {
				if !of.lspOpened && p.lspActiveForFile(of) {
					p.lspOpenFile(of)
				}
			}
			p.onLSPManagerEvent()
			if needManualStart {
				p.RestartLSP()
				return
			}
			if cur := p.Active(); cur != nil && p.lspActiveForFile(cur) {
				p.refreshDocumentSymbols(cur)
				if p.lspInlayHints {
					p.refreshInlayHints(cur)
				}
				p.refreshPullDiagnostics(cur)
			}
			p.invalidate()
		})
	}()
}

// CancelInstallLSP cancels any in-flight language server installation for the
// active file.
func (p *Pane) CancelInstallLSP() {
	if p.demoActive || p.lspMgr == nil {
		return
	}
	f := p.Active()
	if f == nil || !f.fs().Local() || f.Kind != fileText || f.DiffTitle != "" {
		return
	}
	spec, ok := p.lspMgr.Registry().MatchFile(f.Path)
	if !ok {
		return
	}
	p.lspMgr.CancelInstall(spec.ID)
	p.invalidate()
}

func (p *Pane) serverInstallProgress(serverID string) lsp.InstallProgress {
	if p.demoActive || p.lspMgr == nil || serverID == "" {
		return lsp.InstallProgress{ServerID: serverID, State: lsp.InstallIdle, Percent: -1}
	}
	live := p.lspMgr.InstallStatus(serverID)
	if live.State != lsp.InstallIdle {
		return live
	}
	if cached, ok := p.lspInstallProgress[serverID]; ok {
		return cached
	}
	return live
}

func (p *Pane) serverInstallCapability(serverID string) (lspInstallCapability, bool) {
	if p.demoActive || p.lspMgr == nil || serverID == "" {
		return lspInstallCapability{}, false
	}
	if capInfo, ok := p.lspInstallCap[serverID]; ok {
		return capInfo, true
	}
	p.ensureLSPInstallCapProbe(serverID)
	return lspInstallCapability{}, false
}

func (p *Pane) ensureLSPInstallCapProbe(serverID string) {
	if p.demoActive || p.lspMgr == nil || serverID == "" {
		return
	}
	if _, ok := p.lspInstallCap[serverID]; ok {
		return
	}
	if p.lspInstallProbing[serverID] {
		return
	}
	if p.lspInstallProbing == nil {
		p.lspInstallProbing = make(map[string]bool)
	}
	p.lspInstallProbing[serverID] = true
	mgr := p.lspMgr
	ctx := p.baseCtx()

	go func() {
		var capInfo lspInstallCapability
		if spec, ok := mgr.Registry().Get(serverID); ok && !spec.Disabled && len(spec.Installers) > 0 {
			probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			if strat, found := lsp.SelectInstallStrategy(probeCtx, spec); found {
				capInfo.canInstall = true
				if strat.Label != "" {
					capInfo.method = strat.Label
				} else {
					capInfo.method = strat.ID
				}
			}
			cancel()
		}
		p.post(func() {
			if p.demoActive || p.lspMgr != mgr {
				return
			}
			if p.lspInstallProbing != nil {
				delete(p.lspInstallProbing, serverID)
			}
			if p.lspInstallCap == nil {
				p.lspInstallCap = make(map[string]lspInstallCapability)
			}
			p.lspInstallCap[serverID] = capInfo
		})
	}()
}

// ToggleInlayHints toggles inline type/parameter inlay hints.
func (p *Pane) ToggleInlayHints() {
	p.SetLSPConfig(p.lspEnabled, !p.lspInlayHints, p.lspFormatOnSave)
}

// ToggleProblemsPanel toggles the collapsible bottom dock on the Problems tab.
func (p *Pane) ToggleProblemsPanel() {
	if p.dockOpen && p.dockTab == dockProblems {
		p.dockOpen = false
	} else {
		p.dockOpen = true
		p.dockTab = dockProblems
	}
	p.invalidate()
}

// ToggleOutlinePanel toggles the collapsible bottom dock on the Outline tab.
func (p *Pane) ToggleOutlinePanel() {
	if p.dockOpen && p.dockTab == dockOutline {
		p.dockOpen = false
	} else {
		p.dockOpen = true
		p.dockTab = dockOutline
		if f := p.Active(); f != nil && p.lspActiveForFile(f) && !p.demoActive {
			p.refreshDocumentSymbols(f)
		}
	}
	p.invalidate()
}

// ApplyDemoLSPState injects deterministic LSP diagnostics, symbols, references,
// inlay hints, and server status into the pane without spawning external server
// binaries (used by visual probes and scene scripts).
func (p *Pane) ApplyDemoLSPState(status lsp.ServerStatus, diags []lsp.Diagnostic, symbols []lsp.DocumentSymbol, refs []lsp.Location, inlays []lsp.InlayHint) {
	if status == (lsp.ServerStatus{}) && len(diags) == 0 && len(symbols) == 0 && len(refs) == 0 && len(inlays) == 0 {
		p.demoActive = false
		p.demoStatus = nil
		p.demoDiags = nil
		p.refs = nil
		for _, f := range p.files {
			f.lspDiags = nil
			f.symbols = nil
			f.inlayHints = nil
			if f.St != nil && f.Buf != nil {
				f.St.SetDiagnostics(f.Buf.Version(), nil)
				f.St.SetInlays(nil)
			}
			p.syncEditorHooks(f)
		}
		p.invalidate()
		return
	}

	p.demoActive = true
	p.stopAllTimers()
	stCopy := status
	if status.Percent != nil {
		v := *status.Percent
		stCopy.Percent = &v
	}
	p.demoStatus = &stCopy
	if p.demoDiags == nil {
		p.demoDiags = make(map[string][]lsp.Diagnostic)
	}

	if f := p.Active(); f != nil && f.Buf != nil && f.St != nil {
		text := f.Buf.String()
		f.lspDiags = slices.Clone(diags)
		p.demoDiags[lsp.NormalizePath(f.Path)] = slices.Clone(diags)
		f.St.SetDiagnostics(f.Buf.Version(), convertDiagnostics(text, diags))

		f.symbols = cloneDocumentSymbols(symbols)
		f.inlayHints = slices.Clone(inlays)
		if p.lspInlayHints {
			f.St.SetInlays(convertInlayHints(text, inlays))
		} else {
			f.St.SetInlays(nil)
		}
		p.syncEditorHooks(f)
		p.applyReferenceHighlights(f, refs)
	}
	p.refs = buildRefItems(refs, p.snapshotOpenBuffers())
	if len(p.refs) > 0 {
		p.selectReferenceRow(0)
	}
	p.invalidate()
}

// ---------------------------------------------------------------------------
// Internal LSP Bridge Plumbing
// ---------------------------------------------------------------------------

func (p *Pane) lspSupportsFile(f *File) bool {
	if f == nil || f.Kind != fileText || f.Buf == nil || f.St == nil || f.DiffTitle != "" || !f.fs().Local() {
		return false
	}
	if p.lspMgr == nil || p.lspMgr.Registry() == nil {
		return false
	}
	_, ok := p.lspMgr.Registry().MatchFile(f.Path)
	return ok
}

func (p *Pane) lspActiveForFile(f *File) bool {
	return p.lspEnabled && p.lspSupportsFile(f)
}

func (p *Pane) fileHasLSPUI(f *File) bool {
	if f == nil || f.Kind != fileText || f.Buf == nil || f.St == nil || f.DiffTitle != "" {
		return false
	}
	return p.lspActiveForFile(f) || p.demoActive
}

// syncEditorHooks installs or clears MyGo editor.State LSP callbacks and
// context menu items according to whether LSP is active for f.
func (p *Pane) syncEditorHooks(f *File) {
	if f == nil || f.St == nil || f.Buf == nil {
		return
	}
	st := f.St
	if p.fileHasLSPUI(f) {
		st.OnCompletion = func(req editor.CompletionRequest) {
			p.handleCompletionRequest(f, req)
		}
		st.OnHover = func(req editor.HoverRequest) {
			p.handleHoverRequest(f, req)
		}
		st.OnDefinition = func(offset int) {
			p.gotoLocationAt(f, offset, locDefinition)
		}
		st.OnInput = func(ev ui.InputEvent) bool {
			return p.handleEditorInput(f, ev)
		}
		st.ContextMenu = func(m *ui.Menu) {
			p.buildLSPContextMenu(m, f)
		}
		return
	}

	st.OnCompletion = nil
	st.OnHover = nil
	st.OnDefinition = nil
	st.OnInput = func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEscape {
			if p.bcDirOpen {
				p.closeBreadcrumbDir()
				return true
			}
			if p.symJumpOpen {
				p.closeSymJump()
				return true
			}
		}
		return false
	}
	st.ContextMenu = func(m *ui.Menu) {
		hasTop := false
		if formattable(f.Name()) {
			if m.Item(formatMenuLabel()).Disabled(f.ReadOnly).Chosen() {
				p.FormatDocument()
			}
			hasTop = true
		}
		if hasTop {
			m.Separator()
		}
		if m.Item(tr("Document Symbols", "文档符号")).Chosen() {
			p.OpenDocumentSymbols()
		}
		if m.Item(tr("Toggle Side Outline", "切换侧边大纲")).Checked(p.sideOutlineOpen).Chosen() {
			p.ToggleSideOutline()
		}
		if p.onOpenLocationSide != nil && f.Path != "" {
			m.Separator()
			if m.Item(tr("Open to the Side", "在右侧分屏打开")).Chosen() {
				p.OpenActiveToSide()
			}
		}
	}
}

func (p *Pane) lspOpenFile(f *File) {
	if p.demoActive || !p.lspActiveForFile(f) || f.lspOpened {
		return
	}
	if !p.lspAutoStart {
		if _, running := p.lspMgr.ClientForFile(f.Path); !running {
			return
		}
	}
	f.lspOpened = true
	f.lastLSPVer = f.Buf.Version()
	if f.lspDocVersion <= 0 {
		f.lspDocVersion = 1
	}
	snap := f.Buf.Snapshot()
	text := snap.String()
	path := f.Path
	docVer := f.lspDocVersion
	mgr := p.lspMgr
	ctx := p.baseCtx()

	go func() {
		client, err := mgr.OpenDocument(ctx, path, text, docVer)
		p.post(func() {
			if !p.hasFile(f) || p.demoActive {
				return
			}
			p.syncEditorHooks(f)
			if err != nil || client == nil {
				var missingErr *lsp.ServerMissingError
				if errors.As(err, &missingErr) && missingErr.ServerID != "" {
					p.ensureLSPInstallCapProbe(missingErr.ServerID)
				}
				return
			}
			p.syncDiagnosticsForFile(f)
			p.refreshDocumentSymbols(f)
			if p.lspInlayHints {
				p.refreshInlayHints(f)
			}
			if client.Capabilities().SupportsPullDiagnostics() {
				p.refreshPullDiagnostics(f)
			}
		})
	}()
}

func (p *Pane) lspCloseFile(f *File) {
	if f == nil || !f.lspOpened {
		return
	}
	f.lspOpened = false
	if p.lspMgr == nil {
		return
	}
	path := f.Path
	mgr := p.lspMgr
	go func() {
		_ = mgr.CloseDocument(path)
	}()
}

func (p *Pane) lspSaveFile(f *File) {
	if !p.lspActiveForFile(f) || f.Buf == nil {
		return
	}
	snap := f.Buf.Snapshot()
	text := snap.String()
	path := f.Path
	mgr := p.lspMgr

	go func() {
		_ = mgr.SaveDocument(path, &text)
		p.post(func() {
			if !p.hasFile(f) {
				return
			}
			p.refreshDocumentSymbols(f)
			if p.lspInlayHints {
				p.refreshInlayHints(f)
			}
			p.refreshPullDiagnostics(f)
		})
	}()
}

func (p *Pane) lspNotifyImmediateChange(f *File) {
	if !p.lspActiveForFile(f) || f.Buf == nil {
		return
	}
	p.cancelFileTimers(f)
	snap := f.Buf.Snapshot()
	text := snap.String()
	f.lspDocVersion++
	docVer := f.lspDocVersion
	path := f.Path
	mgr := p.lspMgr

	go func() {
		_ = mgr.ChangeDocument(path, text, docVer)
		p.post(func() {
			if !p.hasFile(f) {
				return
			}
			p.refreshDocumentSymbols(f)
			if p.lspInlayHints {
				p.refreshInlayHints(f)
			}
			p.refreshPullDiagnostics(f)
		})
	}()
}

// lspCheckChanges polls buffer version and viewport changes on the active file
// during View, debouncing textDocument/didChange and inlay hint refreshes.
func (p *Pane) lspCheckChanges(f *File) {
	if f == nil || f.Buf == nil || f.St == nil || f.Kind != fileText {
		return
	}
	// Dismiss signature help if caret moved off its line.
	if p.sigHelp != nil && p.sigHelpFile == f {
		if f.St.CursorPos().Line != p.sigHelpLine {
			p.dismissSignatureHelp()
		}
	}

	// Track caret offset for semantic same-symbol highlighting (works both with
	// LSP textDocument/documentHighlight and whole-word local fallback).
	if !p.demoActive {
		if curOff := f.St.Cursor(); curOff != f.lastCaretOff {
			f.lastCaretOff = curOff
			p.scheduleDocumentHighlight(f)
		}
	}

	curVer := f.Buf.Version()
	if curVer != f.lastLSPVer && f.fallbackSyms {
		p.applyFallbackSymbolsIfEmpty(f)
	}

	if p.demoActive || !p.lspActiveForFile(f) {
		if curVer != f.lastLSPVer {
			f.lastLSPVer = curVer
		}
		return
	}
	if !f.lspOpened {
		p.lspOpenFile(f)
	}

	if curVer != f.lastLSPVer {
		f.lastLSPVer = curVer
		// If a completion with additionalTextEdits was just accepted, apply them.
		p.maybeApplyPendingCompletionExtras(f, curVer)
		p.scheduleDebouncedChange(f)
	}

	// Refresh inlay hints when scrolled to a new visible line window.
	if p.lspInlayHints {
		first, last := f.St.VisibleLines()
		if last > first && (first != f.lastVisFirst || last != f.lastVisLast) {
			f.lastVisFirst, f.lastVisLast = first, last
			p.scheduleDebouncedInlays(f)
		}
	}
}

func (p *Pane) scheduleDebouncedChange(f *File) {
	delay := p.changeDebounce()
	p.timerMu.Lock()
	if prev, ok := p.debounceTimers[f]; ok {
		prev.Stop()
	}
	p.debounceTimers[f] = time.AfterFunc(delay, func() {
		p.post(func() {
			if p.demoActive || !p.hasFile(f) || f.Buf == nil || !p.lspActiveForFile(f) {
				return
			}
			snap := f.Buf.Snapshot()
			text := snap.String()
			f.lspDocVersion++
			docVer := f.lspDocVersion
			path := f.Path
			mgr := p.lspMgr
			go func() {
				_ = mgr.ChangeDocument(path, text, docVer)
				p.post(func() {
					if p.demoActive || !p.hasFile(f) || !p.lspActiveForFile(f) {
						return
					}
					p.refreshDocumentSymbols(f)
					if p.lspInlayHints {
						p.refreshInlayHints(f)
					}
					p.refreshPullDiagnostics(f)
				})
			}()
		})
	})
	p.timerMu.Unlock()
}

func (p *Pane) scheduleDebouncedInlays(f *File) {
	delay := p.changeDebounce()
	p.timerMu.Lock()
	if prev, ok := p.inlayTimers[f]; ok {
		prev.Stop()
	}
	p.inlayTimers[f] = time.AfterFunc(delay, func() {
		p.post(func() {
			if p.demoActive || !p.hasFile(f) || !p.lspActiveForFile(f) || !p.lspInlayHints {
				return
			}
			p.refreshInlayHints(f)
		})
	})
	p.timerMu.Unlock()
}

func (p *Pane) onLSPManagerEvent() {
	if p.demoActive || p.lspMgr == nil || !p.lspEnabled {
		return
	}
	// Sync live install statuses so installs initiated from Settings reflect
	// immediately in the editor footer pill and auto-refresh on completion.
	var completedIDs []string
	if all := p.lspMgr.AllInstallStatuses(); len(all) > 0 {
		if p.lspInstallProgress == nil {
			p.lspInstallProgress = make(map[string]lsp.InstallProgress, len(all))
		}
		for id, prog := range all {
			prev := p.lspInstallProgress[id]
			p.lspInstallProgress[id] = prog
			if prev.State != lsp.InstallDone && prog.State == lsp.InstallDone {
				completedIDs = append(completedIDs, id)
			}
		}
	}
	for _, f := range p.files {
		if f.Kind == fileText && f.Buf != nil && f.St != nil && f.fs().Local() {
			p.syncDiagnosticsForFile(f)
			p.syncEditorHooks(f)
		}
	}
	if len(completedIDs) > 0 {
		if cur := p.Active(); cur != nil && p.lspActiveForFile(cur) {
			if spec, ok := p.lspMgr.Registry().MatchFile(cur.Path); ok && slices.Contains(completedIDs, spec.ID) {
				if p.lspInstallCap != nil {
					delete(p.lspInstallCap, spec.ID)
				}
				p.refreshDocumentSymbols(cur)
				if p.lspInlayHints {
					p.refreshInlayHints(cur)
				}
				p.refreshPullDiagnostics(cur)
			}
		}
	}
	p.invalidate()
}

func (p *Pane) syncDiagnosticsForFile(f *File) {
	if p.demoActive || f == nil || f.Buf == nil || f.St == nil || p.lspMgr == nil {
		return
	}
	diags := p.lspMgr.DiagnosticsForFile(f.Path)
	f.lspDiags = slices.Clone(diags)
	snap := f.Buf.Snapshot()
	f.St.SetDiagnostics(snap.Version(), convertDiagnostics(snap.String(), diags))
}

func (p *Pane) refreshPullDiagnostics(f *File) {
	if p.demoActive || !p.lspActiveForFile(f) || f.Buf == nil {
		return
	}
	client, ok := p.lspMgr.ClientForFile(f.Path)
	if !ok || !client.Capabilities().SupportsPullDiagnostics() {
		return
	}
	f.diagSeq++
	seq := f.diagSeq
	uri := lsp.PathToURI(f.Path)
	prevID := f.pullDiagResultID
	ctx := p.baseCtx()

	go func() {
		timeout := p.lspQueryTimeout(client, 10*time.Second, 20*time.Second)
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		rep, err := client.PullDiagnostics(reqCtx, uri, prevID)
		if err != nil || rep == nil {
			return
		}
		p.post(func() {
			if p.demoActive || !p.hasFile(f) || f.diagSeq != seq {
				return
			}
			if rep.ResultID != "" {
				f.pullDiagResultID = rep.ResultID
			}
			if rep.Kind == lsp.DiagnosticReportFull || (rep.Kind == "" && rep.Items != nil) {
				f.lspDiags = slices.Clone(rep.Items)
				snap := f.Buf.Snapshot()
				f.St.SetDiagnostics(snap.Version(), convertDiagnostics(snap.String(), rep.Items))
			}
		})
	}()
}

func (p *Pane) refreshDocumentSymbols(f *File) {
	if p.demoActive || !p.lspActiveForFile(f) || f.Buf == nil {
		return
	}
	client, ok := p.lspMgr.ClientForFile(f.Path)
	if !ok || !client.Capabilities().DocumentSymbolProvider.Enabled {
		return
	}
	f.symbolSeq++
	seq := f.symbolSeq
	uri := lsp.PathToURI(f.Path)
	ctx := p.baseCtx()

	go func() {
		timeout := p.lspQueryTimeout(client, 10*time.Second, 20*time.Second)
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		syms, err := client.DocumentSymbols(reqCtx, uri)
		if err != nil {
			return
		}
		p.post(func() {
			if p.demoActive || !p.hasFile(f) || f.symbolSeq != seq {
				return
			}
			f.symbols = cloneDocumentSymbols(syms)
			f.fallbackSyms = false
			if len(f.symbols) == 0 {
				p.applyFallbackSymbolsIfEmpty(f)
			}
		})
	}()
}

func (p *Pane) refreshInlayHints(f *File) {
	if p.demoActive || !p.lspActiveForFile(f) || !p.lspInlayHints || f.Buf == nil || f.St == nil {
		return
	}
	client, ok := p.lspMgr.ClientForFile(f.Path)
	if !ok || !client.Capabilities().InlayHintProvider.Enabled {
		return
	}
	snap := f.Buf.Snapshot()
	lineCount := snap.LineCount()
	if lineCount <= 0 {
		return
	}
	first, last := f.St.VisibleLines()
	if last <= first {
		first = 0
		last = min(lineCount-1, 200)
	} else {
		first = max(0, first-30)
		last = min(lineCount-1, last+30)
	}
	rng := lsp.Range{
		Start: lsp.Position{Line: first, Character: 0},
		End:   lsp.Position{Line: last, Character: lsp.UTF16Len(snap.Line(last))},
	}
	f.inlaySeq++
	seq := f.inlaySeq
	uri := lsp.PathToURI(f.Path)
	ctx := p.baseCtx()

	go func() {
		timeout := p.lspQueryTimeout(client, 10*time.Second, 20*time.Second)
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		hints, err := client.InlayHints(reqCtx, uri, rng)
		if err != nil {
			return
		}
		p.post(func() {
			if p.demoActive || !p.hasFile(f) || f.Buf == nil || f.St == nil || f.inlaySeq != seq || !p.lspInlayHints {
				return
			}
			f.inlayHints = slices.Clone(hints)
			f.St.SetInlays(convertInlayHints(f.Buf.String(), hints))
		})
	}()
}

// ---------------------------------------------------------------------------
// Completion, Hover, SignatureHelp & Input Hook
// ---------------------------------------------------------------------------

func (p *Pane) handleEditorInput(f *File, ev ui.InputEvent) bool {
	if ev.Kind == ui.InputKeyDown {
		// Keyboard navigation for open popovers (Code Actions) or Escape dismissal.
		if p.codeActionsOpen {
			switch ev.Key {
			case ui.KeyEscape:
				p.closeCodeActions()
				return true
			case ui.KeyUp:
				if len(p.codeActions) > 0 {
					p.codeActionsSel = (p.codeActionsSel - 1 + len(p.codeActions)) % len(p.codeActions)
					p.invalidate()
				}
				return true
			case ui.KeyDown:
				if len(p.codeActions) > 0 {
					p.codeActionsSel = (p.codeActionsSel + 1) % len(p.codeActions)
					p.invalidate()
				}
				return true
			case ui.KeyEnter:
				p.executeCodeAction(p.codeActionsSel)
				return true
			}
		}
		if p.peekOpen {
			switch ev.Key {
			case ui.KeyEscape:
				p.closePeek()
				return true
			case ui.KeyUp:
				if len(p.peekItems) > 1 {
					p.selectPeekItem((p.peekSel - 1 + len(p.peekItems)) % len(p.peekItems))
				}
				return true
			case ui.KeyDown:
				if len(p.peekItems) > 1 {
					p.selectPeekItem((p.peekSel + 1) % len(p.peekItems))
				}
				return true
			case ui.KeyEnter:
				p.openPeekCurrent(false)
				return true
			}
		}
		if ev.Key == ui.KeyEscape {
			if p.bcDirOpen {
				p.closeBreadcrumbDir()
				return true
			}
			if p.renameOpen {
				p.cancelRename()
				return true
			}
			if p.symJumpOpen {
				p.closeSymJump()
				return true
			}
			if p.sigHelp != nil {
				p.dismissSignatureHelp()
				return true
			}
			if p.refsLoading {
				p.cancelFindReferences()
				return true
			}
		}
		return false
	}

	if ev.Kind == ui.InputText && ev.Text != "" && p.lspActiveForFile(f) {
		ch := ev.Text
		if ch == ")" {
			p.dismissSignatureHelp()
			return false
		}
		// Trigger SignatureHelp after '(' or ',' (or server-advertised trigger chars).
		if p.isSignatureTrigger(f, ch) {
			retrigger := p.sigHelp != nil && p.sigHelpFile == f
			p.post(func() {
				if p.hasFile(f) {
					p.requestSignatureHelp(f, ch, retrigger)
				}
			})
		}
		// Trigger Completion for extra server trigger chars not handled natively by MyGo (".:>").
		if p.isExtraCompletionTrigger(f, ch) {
			p.post(func() {
				if p.hasFile(f) && f.St != nil {
					f.St.Run(editor.ShowCompletions)
				}
			})
		}
	}
	return false
}

func (p *Pane) isSignatureTrigger(f *File, ch string) bool {
	if ch == "(" || ch == "," {
		return true
	}
	if p.lspMgr == nil {
		return false
	}
	client, ok := p.lspMgr.ClientForFile(f.Path)
	if !ok {
		return false
	}
	caps := client.Capabilities()
	if slices.Contains(caps.SignatureTriggerCharacters(), ch) {
		return true
	}
	if caps.SignatureHelpProvider != nil && slices.Contains(caps.SignatureHelpProvider.RetriggerCharacters, ch) {
		return true
	}
	return false
}

func (p *Pane) isExtraCompletionTrigger(f *File, ch string) bool {
	if ch == "" || strings.ContainsAny(ch, ".:>") {
		return false
	}
	if p.lspMgr == nil {
		return false
	}
	client, ok := p.lspMgr.ClientForFile(f.Path)
	if !ok {
		return false
	}
	return slices.Contains(client.Capabilities().CompletionTriggerCharacters(), ch)
}

func (p *Pane) requestSignatureHelp(f *File, triggerChar string, retrigger bool) {
	if !p.lspActiveForFile(f) || f.Buf == nil || f.St == nil {
		return
	}
	client, ok := p.lspMgr.ClientForFile(f.Path)
	if !ok || client.Capabilities().SignatureHelpProvider == nil {
		return
	}
	snap := f.Buf.Snapshot()
	text := snap.String()
	off := f.St.Cursor()
	pos := lsp.UTF8OffsetToPosition(text, off)
	line := f.St.CursorPos().Line
	f.sigSeq++
	seq := f.sigSeq
	uri := lsp.PathToURI(f.Path)

	helpCtx := &lsp.SignatureHelpContext{
		TriggerKind:         lsp.SignatureTriggerInvoked,
		IsRetrigger:         retrigger,
		ActiveSignatureHelp: p.sigHelp,
	}
	if triggerChar != "" {
		helpCtx.TriggerKind = lsp.SignatureTriggerTriggerCharacter
		helpCtx.TriggerCharacter = triggerChar
	}
	ctx := p.baseCtx()

	go func() {
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		sh, err := client.SignatureHelp(reqCtx, uri, pos, helpCtx)
		p.post(func() {
			if !p.hasFile(f) || f.sigSeq != seq {
				return
			}
			if err != nil || sh == nil || len(sh.Signatures) == 0 {
				p.dismissSignatureHelp()
				return
			}
			p.sigHelp = sh
			p.sigHelpFile = f
			p.sigHelpLine = line
		})
	}()
}

func (p *Pane) dismissSignatureHelp() {
	if p.sigHelp == nil {
		return
	}
	p.sigHelp = nil
	p.sigHelpFile = nil
	p.invalidate()
}

func (p *Pane) handleCompletionRequest(f *File, req editor.CompletionRequest) {
	if !p.lspActiveForFile(f) || f.Buf == nil || f.St == nil {
		return
	}
	snap := f.Buf.Snapshot()
	text := snap.String()
	pos := lsp.UTF8OffsetToPosition(text, req.Offset)

	trigCtx := &lsp.CompletionContext{TriggerKind: lsp.TriggerInvoked}
	if !req.Explicit && req.Offset > 0 && req.Offset <= len(text) {
		r, _ := utf8.DecodeLastRuneInString(text[:req.Offset])
		ch := string(r)
		isTrig := strings.ContainsAny(ch, ".:>")
		if !isTrig && p.lspMgr != nil {
			if cl, ok := p.lspMgr.ClientForFile(f.Path); ok {
				isTrig = slices.Contains(cl.Capabilities().CompletionTriggerCharacters(), ch)
			}
		}
		if isTrig {
			trigCtx.TriggerKind = lsp.TriggerTriggerCharacter
			trigCtx.TriggerCharacter = ch
		}
	}

	f.completionSeq++
	seq := f.completionSeq
	path := f.Path
	uri := lsp.PathToURI(path)
	start := max(0, req.Offset-len(req.Prefix))
	mgr := p.lspMgr
	autoStart := p.lspAutoStart
	ctx := p.baseCtx()

	go func() {
		client, ok := mgr.ClientForFile(path)
		if !ok {
			if !autoStart {
				return
			}
			var err error
			client, err = mgr.EnsureClientForFile(ctx, path)
			if err != nil || client == nil {
				return
			}
		}
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		list, err := client.Completion(reqCtx, uri, pos, trigCtx)
		if err != nil || list == nil {
			return
		}
		rawItems := slices.Clone(list.Items)
		sortCompletionItems(rawItems)
		compStart, edItems := convertCompletionItems(text, start, req.Offset, rawItems)

		p.post(func() {
			if !p.hasFile(f) || f.Buf == nil || f.St == nil || f.completionSeq != seq {
				return
			}
			// Stale check: drop reply if cursor moved away or buffer was reset.
			if f.Buf.Version() < req.Version {
				return
			}
			f.compPendingItems = rawItems
			f.compPendingSnap = text
			f.compPendingStart = compStart
			f.compPendingOff = req.Offset
			f.compPendingVer = f.Buf.Version()
			f.St.ShowCompletions(compStart, edItems)
		})
	}()
}

func sortCompletionItems(items []lsp.CompletionItem) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Preselect != items[j].Preselect {
			return items[i].Preselect
		}
		si := items[i].SortText
		if si == "" {
			si = items[i].Label
		}
		sj := items[j].SortText
		if sj == "" {
			sj = items[j].Label
		}
		return si < sj
	})
}

func convertCompletionItems(docText string, defaultStart, reqOffset int, items []lsp.CompletionItem) (int, []editor.Completion) {
	compStart := defaultStart
	if len(items) > 0 && items[0].TextEdit != nil {
		es, _ := lsp.LSPRangeToUTF8Offsets(docText, items[0].TextEdit.Range)
		if es >= 0 && es <= reqOffset {
			compStart = es
		}
	}
	out := make([]editor.Completion, 0, len(items))
	for _, it := range items {
		detail := it.Detail
		if detail == "" && it.LabelDetails != nil {
			detail = strings.TrimSpace(it.LabelDetails.Detail + " " + it.LabelDetails.Description)
		}
		rawInsert := it.Label
		if it.TextEdit != nil {
			rawInsert = it.TextEdit.NewText
		} else if it.InsertText != "" {
			rawInsert = it.InsertText
		}

		edItem := editor.Completion{
			Label:         it.Label,
			Detail:        detail,
			Kind:          mapCompletionKind(it.Kind),
			Documentation: formatHoverMarkdown(it.DocumentationText()),
			FilterText:    it.FilterText,
		}
		if it.InsertTextFormat == lsp.InsertTextFormatSnippet {
			if snip, err := editor.ParseSnippet(rawInsert); err == nil {
				edItem.Snippet = snip
				edItem.Insert = snip.Text()
			} else {
				// Safe fallback to plain Insert on unsupported snippet syntax.
				edItem.Snippet = nil
				edItem.Insert = rawInsert
			}
		} else {
			edItem.Insert = rawInsert
		}
		out = append(out, edItem)
	}
	return compStart, out
}

func mapCompletionKind(k lsp.CompletionItemKind) editor.CompletionKind {
	switch k {
	case lsp.CompletionKindKeyword:
		return editor.CompletionKeyword
	case lsp.CompletionKindFunction, lsp.CompletionKindConstructor:
		return editor.CompletionFunction
	case lsp.CompletionKindMethod:
		return editor.CompletionMethod
	case lsp.CompletionKindVariable:
		return editor.CompletionVariable
	case lsp.CompletionKindField, lsp.CompletionKindProperty:
		return editor.CompletionField
	case lsp.CompletionKindClass, lsp.CompletionKindInterface, lsp.CompletionKindStruct, lsp.CompletionKindEnum, lsp.CompletionKindTypeParameter:
		return editor.CompletionType
	case lsp.CompletionKindModule:
		return editor.CompletionModule
	case lsp.CompletionKindConstant, lsp.CompletionKindEnumMember, lsp.CompletionKindValue:
		return editor.CompletionConstant
	case lsp.CompletionKindSnippet:
		return editor.CompletionSnippet
	default:
		return editor.CompletionText
	}
}

// maybeApplyPendingCompletionExtras checks if a completion item with
// AdditionalTextEdits (e.g. auto-imports) was just accepted and applies those
// edits cleanly in a single buffer edit.
func (p *Pane) maybeApplyPendingCompletionExtras(f *File, curVer uint64) {
	if len(f.compPendingItems) == 0 || curVer <= f.compPendingVer || f.Buf == nil {
		return
	}
	items := f.compPendingItems
	preSnap := f.compPendingSnap
	compStart := f.compPendingStart
	compOff := f.compPendingOff
	f.compPendingItems = nil
	f.compPendingSnap = ""

	curText := f.Buf.String()
	for _, it := range items {
		hasSuffixTrim := false
		if it.TextEdit != nil {
			_, editEnd := lsp.LSPRangeToUTF8Offsets(preSnap, it.TextEdit.Range)
			hasSuffixTrim = editEnd > compOff
		}
		if len(it.AdditionalTextEdits) == 0 && !hasSuffixTrim {
			continue
		}
		expected := completionInsertedText(it)
		if expected == "" {
			continue
		}
		if compStart >= 0 && compStart+len(expected) <= len(curText) && curText[compStart:compStart+len(expected)] == expected {
			applyCompletionAdditionalEdits(f, it, preSnap, compStart, compOff, len(expected))
			f.lastLSPVer = f.Buf.Version()
			return
		}
	}
}

func completionInsertedText(it lsp.CompletionItem) string {
	raw := it.Label
	if it.TextEdit != nil {
		raw = it.TextEdit.NewText
	} else if it.InsertText != "" {
		raw = it.InsertText
	}
	if it.InsertTextFormat == lsp.InsertTextFormatSnippet {
		if snip, err := editor.ParseSnippet(raw); err == nil {
			return snip.Text()
		}
	}
	return raw
}

// applyCompletionAdditionalEdits translates TextEdit suffix replacement and
// AdditionalTextEdits from pre-completion coordinates into the post-completion
// buffer and applies them atomically.
func applyCompletionAdditionalEdits(f *File, item lsp.CompletionItem, preSnap string, insertStart, insertOldEnd, insertedLen int) {
	if f == nil || f.Buf == nil {
		return
	}
	delta := insertedLen - (insertOldEnd - insertStart)
	bufLen := f.Buf.Len()
	edEdits := make([]editor.Edit, 0, len(item.AdditionalTextEdits)+1)
	if item.TextEdit != nil {
		_, editEnd := lsp.LSPRangeToUTF8Offsets(preSnap, item.TextEdit.Range)
		if editEnd > insertOldEnd {
			extra := editEnd - insertOldEnd
			s := max(0, min(insertStart+insertedLen, bufLen))
			e := max(s, min(s+extra, bufLen))
			if e > s {
				edEdits = append(edEdits, editor.Edit{Start: s, End: e, Text: ""})
			}
		}
	}
	for _, te := range item.AdditionalTextEdits {
		s, e := lsp.LSPRangeToUTF8Offsets(preSnap, te.Range)
		if s >= insertOldEnd {
			s += delta
			e += delta
		} else if e > insertStart {
			// Skip edits overlapping the already-replaced completion span.
			continue
		}
		s = max(0, min(s, bufLen))
		e = max(s, min(e, bufLen))
		edEdits = append(edEdits, editor.Edit{Start: s, End: e, Text: te.NewText})
	}
	if len(edEdits) > 0 {
		f.Buf.Edit(edEdits...)
	}
}

func (p *Pane) handleHoverRequest(f *File, req editor.HoverRequest) {
	if !p.lspActiveForFile(f) || f.Buf == nil || f.St == nil {
		return
	}
	snap := f.Buf.Snapshot()
	text := snap.String()
	pos := lsp.UTF8OffsetToPosition(text, req.Offset)
	f.hoverSeq++
	seq := f.hoverSeq
	path := f.Path
	uri := lsp.PathToURI(path)
	mgr := p.lspMgr
	ctx := p.baseCtx()

	go func() {
		client, ok := mgr.ClientForFile(path)
		if !ok {
			return
		}
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		h, err := client.Hover(reqCtx, uri, pos)
		if err != nil || h == nil {
			return
		}
		rawMD := h.Contents.Value
		rendered := formatHoverMarkdown(rawMD)
		if rendered == "" {
			return
		}
		start, end := wordRangeAtOffset(text, req.Offset)
		if h.Range != nil {
			start, end = lsp.LSPRangeToUTF8Offsets(text, *h.Range)
		}
		reqOff := req.Offset
		p.post(func() {
			if !p.hasFile(f) || f.St == nil || f.hoverSeq != seq {
				return
			}
			f.St.ShowHover(start, end, rendered, p.buildRichHoverActions(f, rendered, reqOff))
		})
	}()
}

// ---------------------------------------------------------------------------
// Navigation & WorkspaceEdit Application
// ---------------------------------------------------------------------------

func (p *Pane) gotoLocationAt(f *File, offset int, kind locKind) {
	if f == nil || f.Buf == nil || f.St == nil || !p.lspActiveForFile(f) {
		return
	}
	snap := f.Buf.Snapshot()
	text := snap.String()
	docVer := max(1, f.lspDocVersion)
	pos := lsp.UTF8OffsetToPosition(text, offset)
	word := wordAtOffset(text, offset)
	path := f.Path
	uri := lsp.PathToURI(path)
	mgr := p.lspMgr
	ctx := p.baseCtx()
	openBufs := p.snapshotOpenBuffers()
	serverName := p.serverDisplayNameForFile(path)

	p.navBusy = true
	p.navBusyLabel = word
	p.invalidate()

	go func() {
		defer p.post(func() {
			if p.navBusyLabel == word {
				p.navBusy = false
				p.navBusyLabel = ""
			}
		})
		client, err := mgr.EnsureDocumentOpen(ctx, path, text, docVer)
		if err != nil || client == nil {
			if err != nil {
				msg := friendlyLSPError(err, serverName)
				p.post(func() { p.errMsg = msg })
			}
			return
		}
		timeout := p.lspQueryTimeout(client, 20*time.Second, 45*time.Second)
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		var locs []lsp.Location
		switch kind {
		case locTypeDefinition:
			locs, err = client.TypeDefinition(reqCtx, uri, pos)
		case locImplementation:
			locs, err = client.Implementation(reqCtx, uri, pos)
		default:
			locs, err = client.Definition(reqCtx, uri, pos)
		}
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				msg := friendlyLSPError(err, serverName)
				p.post(func() { p.errMsg = msg })
			}
			return
		}
		if len(locs) == 0 {
			return
		}
		var refItems []refItem
		if len(locs) > 1 {
			refItems = buildRefItems(locs, openBufs)
		}
		p.post(func() {
			p.openLSPLocation(locs[0])
			if len(locs) > 1 {
				p.refs = refItems
				p.refsSymbol = word
				p.refsLoading = false
				p.refsErr = ""
				p.dockOpen = true
				p.dockTab = dockReferences
			}
		})
	}()
}

func (p *Pane) openLSPLocation(loc lsp.Location) {
	path := lsp.URIToPath(loc.URI)
	if path == "" {
		return
	}
	line := loc.Range.Start.Line + 1
	col := loc.Range.Start.Character + 1
	// Convert UTF-16 column to UTF-8 byte column when target buffer is open.
	norm := lsp.NormalizePath(path)
	for _, f := range p.files {
		if f.Buf != nil && f.fs().Local() && lsp.NormalizePath(f.Path) == norm {
			off := lsp.PositionToUTF8Offset(f.Buf.String(), loc.Range.Start)
			edPos := f.Buf.Pos(off)
			line = edPos.Line + 1
			col = edPos.Col + 1
			break
		}
	}
	p.jumpToFilePos(path, line, col)
}

func (p *Pane) jumpToFilePos(path string, line, col int) {
	if path == "" {
		return
	}
	if line < 1 {
		line = 1
	}
	if col < 1 {
		col = 1
	}
	// If already active file in this pane, jump directly unless an external
	// handler should also observe it.
	p.recordNav()
	if f := p.Active(); f != nil && f.St != nil && f.fs().Local() && lsp.NormalizePath(f.Path) == lsp.NormalizePath(path) {
		f.St.GoTo(editor.Pos{Line: line - 1, Col: col - 1})
		if p.onOpenLocation != nil {
			p.onOpenLocation(path, line, col)
		}
		p.invalidate()
		return
	}
	if p.onOpenLocation != nil {
		p.onOpenLocation(path, line, col)
		return
	}
	if err := p.OpenFile(path, line, col); err != nil {
		p.SetError(err.Error())
	}
}

// applyWorkspaceEdit applies an LSP WorkspaceEdit across BOTH open editor
// buffers (using f.Buf.Edit(...) on the UI thread for undo safety) AND closed
// files on disk via lsp.ApplyWorkspaceEdit.
func (p *Pane) applyWorkspaceEdit(we lsp.WorkspaceEdit) error {
	openFiles := make(map[string]*File, len(p.files))
	openSnaps := make(map[string]string, len(p.files))
	for _, f := range p.files {
		if f.Kind == fileText && f.Buf != nil && f.fs().Local() {
			k := lsp.NormalizePath(f.Path)
			openFiles[k] = f
			openSnaps[k] = f.Buf.String()
		}
	}

	res, err := lsp.ApplyWorkspaceEdit(we, lsp.ApplyWorkspaceEditOptions{
		ReadBuffer: func(path string) (string, bool) {
			txt, ok := openSnaps[lsp.NormalizePath(path)]
			return txt, ok
		},
		WriteDisk: true,
	})
	if err != nil {
		p.SetError(err.Error())
		return err
	}

	// Handle renamed open tabs.
	for oldPath, newPath := range res.RenamedFiles {
		if f, ok := openFiles[lsp.NormalizePath(oldPath)]; ok {
			p.lspCloseFile(f)
			f.Path = newPath
			p.lspOpenFile(f)
		}
	}

	// Apply granular edits to open buffers via f.Buf.Edit(...) on UI thread.
	for _, plan := range res.Plans {
		if len(plan.Edits) == 0 {
			continue
		}
		key := lsp.NormalizePath(plan.Path)
		f, isOpen := openFiles[key]
		if !isOpen || f.Buf == nil {
			continue
		}
		preSnap := openSnaps[key]
		if f.Buf.String() == preSnap {
			p.applyTextEditsToBuffer(f, plan.Edits)
		} else if updated, ok := res.UpdatedBuffers[plan.Path]; ok {
			f.Buf.Set(updated)
			f.lastLSPVer = f.Buf.Version()
			p.lspNotifyImmediateChange(f)
		}
	}

	// Notify LSP of disk files modified directly outside open buffers.
	if p.lspMgr != nil && len(res.ModifiedDiskFiles) > 0 {
		p.notifyDiskChanges(res.ModifiedDiskFiles)
	}
	p.invalidate()
	return nil
}

func (p *Pane) applyTextEditsToBuffer(f *File, edits []lsp.TextEdit) {
	if f == nil || f.Buf == nil || len(edits) == 0 {
		return
	}
	text := f.Buf.String()
	// Convert to byte offsets and sort ascending (preserving original index for ties
	// since Buffer.Edit uses stable ascending sort).
	type byteEdit struct {
		idx   int
		start int
		end   int
		text  string
	}
	resolved := make([]byteEdit, len(edits))
	for i, te := range edits {
		s, e := lsp.LSPRangeToUTF8Offsets(text, te.Range)
		resolved[i] = byteEdit{idx: i, start: s, end: e, text: te.NewText}
	}
	sort.Slice(resolved, func(i, j int) bool {
		if resolved[i].start != resolved[j].start {
			return resolved[i].start < resolved[j].start
		}
		if resolved[i].end != resolved[j].end {
			return resolved[i].end < resolved[j].end
		}
		return resolved[i].idx < resolved[j].idx
	})
	edEdits := make([]editor.Edit, len(resolved))
	for i, r := range resolved {
		edEdits[i] = editor.Edit{Start: r.start, End: r.end, Text: r.text}
	}
	f.Buf.Edit(edEdits...)
	f.lastLSPVer = f.Buf.Version()
	p.lspNotifyImmediateChange(f)
}

func (p *Pane) notifyDiskChanges(paths []string) {
	if p.lspMgr == nil {
		return
	}
	eventsByClient := make(map[*lsp.Client][]lsp.FileEvent)
	for _, path := range paths {
		if cl, ok := p.lspMgr.ClientForFile(path); ok {
			eventsByClient[cl] = append(eventsByClient[cl], lsp.FileEvent{
				URI:  lsp.PathToURI(path),
				Type: lsp.FileChanged,
			})
		}
	}
	for cl, evs := range eventsByClient {
		cl, evs := cl, evs
		go func() {
			_ = cl.DidChangeWatchedFiles(evs)
		}()
	}
}

// ---------------------------------------------------------------------------
// Conversion, Formatting & Query Helpers
// ---------------------------------------------------------------------------

func convertDiagnostics(text string, diags []lsp.Diagnostic) []editor.Diagnostic {
	if len(diags) == 0 {
		return nil
	}
	out := make([]editor.Diagnostic, 0, len(diags))
	for _, d := range diags {
		s, e := lsp.LSPRangeToUTF8Offsets(text, d.Range)
		if e == s && s < len(text) {
			_, sz := utf8.DecodeRuneInString(text[s:])
			if sz > 0 {
				e = s + sz
			}
		}
		msg := d.Message
		if code := d.CodeString(); code != "" {
			msg = fmt.Sprintf("[%s] %s", code, msg)
		}
		out = append(out, editor.Diagnostic{
			Start:    s,
			End:      e,
			Severity: mapSeverity(d.Severity),
			Message:  msg,
			Source:   d.Source,
		})
	}
	return out
}

func mapSeverity(s lsp.DiagnosticSeverity) editor.Severity {
	switch s {
	case lsp.SeverityWarning:
		return editor.SeverityWarning
	case lsp.SeverityInformation:
		return editor.SeverityInfo
	case lsp.SeverityHint:
		return editor.SeverityHint
	default:
		return editor.SeverityError
	}
}

func convertInlayHints(text string, hints []lsp.InlayHint) []editor.Inlay {
	if len(hints) == 0 {
		return nil
	}
	out := make([]editor.Inlay, 0, len(hints))
	for _, h := range hints {
		lbl := h.LabelText()
		if lbl == "" {
			continue
		}
		if h.PaddingLeft && !strings.HasPrefix(lbl, " ") {
			lbl = " " + lbl
		}
		if h.PaddingRight && !strings.HasSuffix(lbl, " ") {
			lbl += " "
		}
		off := lsp.PositionToUTF8Offset(text, h.Position)
		out = append(out, editor.Inlay{
			Offset: off,
			Text:   lbl,
		})
	}
	return out
}

func cloneDocumentSymbols(syms []lsp.DocumentSymbol) []lsp.DocumentSymbol {
	if len(syms) == 0 {
		return nil
	}
	out := make([]lsp.DocumentSymbol, len(syms))
	for i, s := range syms {
		cp := s
		cp.Children = cloneDocumentSymbols(s.Children)
		out[i] = cp
	}
	return out
}

// activeServerStatus resolves the best matching ServerStatus for the active file
// (including demo state or an unstarted matching server spec).
func (p *Pane) activeServerStatus() (lsp.ServerStatus, bool) {
	if p.demoActive && p.demoStatus != nil {
		return *p.demoStatus, true
	}
	if !p.lspEnabled || p.lspMgr == nil {
		return lsp.ServerStatus{}, false
	}
	f := p.Active()
	if f == nil || !f.fs().Local() || f.Kind != fileText || f.DiffTitle != "" {
		return lsp.ServerStatus{}, false
	}
	spec, ok := p.lspMgr.Registry().MatchFile(f.Path)
	if !ok {
		return lsp.ServerStatus{}, false
	}
	root := p.lspMgr.ResolveRootForFile(spec, f.Path)
	normRoot := lsp.NormalizePath(root)
	for _, st := range p.lspMgr.Statuses() {
		if st.ServerID == spec.ID && lsp.NormalizePath(st.RootPath) == normRoot {
			return st, true
		}
	}
	return lsp.ServerStatus{
		RootPath:    root,
		ServerID:    spec.ID,
		ServerName:  spec.Name,
		State:       lsp.StateStopped,
		InstallHint: spec.InstallHint,
	}, true
}

func (p *Pane) allProblems() []problemItem {
	byPath := make(map[string][]lsp.Diagnostic)
	origPath := make(map[string]string)

	if p.demoActive {
		for _, f := range p.files {
			if len(f.lspDiags) > 0 {
				k := lsp.NormalizePath(f.Path)
				byPath[k] = append(byPath[k], f.lspDiags...)
				origPath[k] = f.Path
			}
		}
	} else if p.lspMgr != nil && p.lspEnabled {
		for uri, diags := range p.lspMgr.AllDiagnostics() {
			path := lsp.URIToPath(uri)
			k := lsp.NormalizePath(path)
			byPath[k] = diags
			origPath[k] = path
		}
		// Ensure active open files with pull diagnostics are included.
		for _, f := range p.files {
			if len(f.lspDiags) > 0 {
				k := lsp.NormalizePath(f.Path)
				if _, exists := byPath[k]; !exists {
					byPath[k] = f.lspDiags
					origPath[k] = f.Path
				}
			}
		}
	}

	var out []problemItem
	for k, diags := range byPath {
		path := origPath[k]
		for _, d := range diags {
			out = append(out, problemItem{
				Path: path,
				Diag: d,
				Line: d.Range.Start.Line + 1,
				Col:  d.Range.Start.Character + 1,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		si, sj := out[i].Diag.Severity, out[j].Diag.Severity
		if si == 0 {
			si = lsp.SeverityError
		}
		if sj == 0 {
			sj = lsp.SeverityError
		}
		if si != sj {
			return si < sj
		}
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Col < out[j].Col
	})
	return out
}

func (p *Pane) diagnosticCounts() (errCount, warnCount int) {
	for _, item := range p.allProblems() {
		switch item.Diag.Severity {
		case 0, lsp.SeverityError:
			errCount++
		case lsp.SeverityWarning:
			warnCount++
		}
	}
	return errCount, warnCount
}

func (p *Pane) snapshotOpenBuffers() map[string]string {
	out := make(map[string]string, len(p.files))
	for _, f := range p.files {
		if f.Buf != nil && f.fs().Local() {
			out[lsp.NormalizePath(f.Path)] = f.Buf.String()
		}
	}
	return out
}

func buildRefItems(locs []lsp.Location, openBufs map[string]string) []refItem {
	if len(locs) == 0 {
		return nil
	}
	// Cache open buffer lines and read closed disk files once per path.
	fileLines := make(map[string][]string, len(openBufs))
	for k, txt := range openBufs {
		fileLines[k] = strings.Split(txt, "\n")
	}

	items := make([]refItem, 0, len(locs))
	for _, loc := range locs {
		path := lsp.URIToPath(loc.URI)
		norm := lsp.NormalizePath(path)
		lines, ok := fileLines[norm]
		if !ok && path != "" {
			if data, err := os.ReadFile(path); err == nil {
				lines = strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
			}
			fileLines[norm] = lines
		}
		preview := ""
		if loc.Range.Start.Line >= 0 && loc.Range.Start.Line < len(lines) {
			preview = strings.TrimSpace(lines[loc.Range.Start.Line])
		}
		items = append(items, refItem{
			Loc:     loc,
			Path:    path,
			Line:    loc.Range.Start.Line + 1,
			Col:     loc.Range.Start.Character + 1,
			Preview: preview,
		})
	}
	return items
}

func (p *Pane) applyReferenceHighlights(f *File, locs []lsp.Location) {
	if f == nil || f.Buf == nil || f.St == nil {
		return
	}
	norm := lsp.NormalizePath(f.Path)
	text := f.Buf.String()
	u := p.th.UI()
	hl := u.Accent.Alpha(0.18)
	var bgs []editor.TextBackground
	for _, loc := range locs {
		if lsp.NormalizePath(lsp.URIToPath(loc.URI)) != norm {
			continue
		}
		s, e := lsp.LSPRangeToUTF8Offsets(text, loc.Range)
		if e > s {
			bgs = append(bgs, editor.TextBackground{Start: s, End: e, Color: hl})
		}
	}
	f.refHighlights = bgs
	p.syncTextBackgrounds(f)
}

func (p *Pane) copyText(text string) {
	if text == "" {
		return
	}
	if p.onCopyText != nil {
		p.onCopyText(text)
		return
	}
	p.svc.WriteClipboard(text)
}

func (p *Pane) openLSPConfig() {
	cfgPath, err := lsp.ConfigPath()
	if err != nil || cfgPath == "" {
		if err != nil {
			p.SetError(err.Error())
		}
		return
	}
	// Ensure a starter template exists when opening directly in-pane if missing.
	if p.onOpenConfig != nil {
		p.onOpenConfig(cfgPath)
		return
	}
	if _, statErr := os.Stat(cfgPath); errors.Is(statErr, os.ErrNotExist) {
		_ = os.MkdirAll(filepath.Dir(cfgPath), 0o755)
		starter := "# Gotta Language Server Configuration\n# Example:\n# [servers.go]\n# disabled = false\n"
		_ = os.WriteFile(cfgPath, []byte(starter), 0o644)
	}
	if err := p.OpenFile(cfgPath, 1, 1); err != nil {
		p.SetError(err.Error())
	}
}

// enclosingSymbols finds the nested DocumentSymbol chain containing pos.
func enclosingSymbols(syms []lsp.DocumentSymbol, pos lsp.Position) []lsp.DocumentSymbol {
	for _, s := range syms {
		if posInRange(pos, s.Range) {
			chain := []lsp.DocumentSymbol{s}
			if sub := enclosingSymbols(s.Children, pos); len(sub) > 0 {
				chain = append(chain, sub...)
			}
			return chain
		}
	}
	return nil
}

func posInRange(pos lsp.Position, r lsp.Range) bool {
	return pos.Compare(r.Start) >= 0 && pos.Compare(r.End) <= 0
}

func rangesIntersect(a, b lsp.Range) bool {
	return a.Start.Compare(b.End) <= 0 && b.Start.Compare(a.End) <= 0
}

func wordRangeAtOffset(text string, off int) (int, int) {
	if off < 0 {
		off = 0
	}
	if off > len(text) {
		off = len(text)
	}
	isWord := func(r rune) bool {
		return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
	}
	start := off
	for start > 0 {
		r, sz := utf8.DecodeLastRuneInString(text[:start])
		if !isWord(r) {
			break
		}
		start -= sz
	}
	end := off
	for end < len(text) {
		r, sz := utf8.DecodeRuneInString(text[end:])
		if !isWord(r) {
			break
		}
		end += sz
	}
	return start, end
}

func wordAtOffset(text string, off int) string {
	s, e := wordRangeAtOffset(text, off)
	if e <= s {
		return ""
	}
	return text[s:e]
}

// formatHoverMarkdown cleans LSP Markdown hover/doc payloads into crisp,
// readable text for editor.State.ShowHover.
func formatHoverMarkdown(md string) string {
	md = strings.TrimSpace(strings.ReplaceAll(md, "\r\n", "\n"))
	if md == "" {
		return ""
	}
	lines := strings.Split(md, "\n")
	var out []string
	inFence := false
	for _, raw := range lines {
		trim := strings.TrimSpace(raw)
		if strings.HasPrefix(trim, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			out = append(out, raw)
			continue
		}
		if trim == "---" || trim == "***" || trim == "___" {
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			continue
		}
		// Strip markdown heading prefixes (#, ##, ...)
		cleaned := raw
		if strings.HasPrefix(trim, "#") {
			cleaned = strings.TrimSpace(strings.TrimLeft(trim, "#"))
		}
		cleaned = stripInlineMarkdown(cleaned)
		out = append(out, cleaned)
	}
	// Collapse excessive blank lines.
	var compact []string
	prevBlank := false
	for _, l := range out {
		blank := strings.TrimSpace(l) == ""
		if blank && prevBlank {
			continue
		}
		compact = append(compact, l)
		prevBlank = blank
	}
	return strings.TrimSpace(strings.Join(compact, "\n"))
}

func stripInlineMarkdown(s string) string {
	// Convert [label](url) -> label
	for {
		lb := strings.IndexByte(s, '[')
		if lb < 0 {
			break
		}
		rb := strings.Index(s[lb:], "](")
		if rb < 0 {
			break
		}
		rb += lb
		rp := strings.IndexByte(s[rb+2:], ')')
		if rp < 0 {
			break
		}
		rp += rb + 2
		s = s[:lb] + s[lb+1:rb] + s[rp+1:]
	}
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "`", "")
	return s
}
