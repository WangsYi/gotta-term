package editorpane

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"gotta/internal/gitcmd"
	"gotta/internal/lsp"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

// ---------------------------------------------------------------------------
// Navigation History (Back / Forward: Alt+Left / Alt+Right)
// ---------------------------------------------------------------------------

const maxNavHistory = 64

type navSpot struct {
	FS   vfs.FS
	Path string
	Line int // 1-based
	Col  int // 1-based
}

func (s navSpot) samePlace(o navSpot) bool {
	if s.Path == "" || o.Path == "" {
		return false
	}
	if s.FS != o.FS && ((s.FS != nil && !s.FS.Local()) || (o.FS != nil && !o.FS.Local())) {
		return false
	}
	if lsp.NormalizePath(s.Path) != lsp.NormalizePath(o.Path) {
		return false
	}
	d := s.Line - o.Line
	if d < 0 {
		d = -d
	}
	return d <= 2
}

func (p *Pane) currentNavSpot() (navSpot, bool) {
	f := p.Active()
	if f == nil || f.Kind != fileText || f.Buf == nil || f.St == nil || f.DiffTitle != "" || f.Path == "" {
		return navSpot{}, false
	}
	pos := f.St.CursorPos()
	return navSpot{
		FS:   f.FS,
		Path: f.Path,
		Line: pos.Line + 1,
		Col:  pos.Col + 1,
	}, true
}

func (p *Pane) recordNav() {
	if p.navSuppress {
		return
	}
	spot, ok := p.currentNavSpot()
	if !ok {
		return
	}
	if n := len(p.navBack); n > 0 && p.navBack[n-1].samePlace(spot) {
		p.navBack[n-1] = spot
		return
	}
	p.navBack = append(p.navBack, spot)
	if len(p.navBack) > maxNavHistory {
		p.navBack = p.navBack[len(p.navBack)-maxNavHistory:]
	}
	p.navForward = p.navForward[:0]
}

// CanNavigateBack reports whether there is a previous jump location to return to.
func (p *Pane) CanNavigateBack() bool { return len(p.navBack) > 0 }

// CanNavigateForward reports whether there is a forward jump location to revisit.
func (p *Pane) CanNavigateForward() bool { return len(p.navForward) > 0 }

func (p *Pane) navBackTip() string {
	base := tr("Go Back (Alt+←)", "后退 (Alt+←)")
	if n := len(p.navBack); n > 0 {
		s := p.navBack[n-1]
		return fmt.Sprintf("%s · %s:%d", base, filepath.Base(s.Path), s.Line)
	}
	return base
}

func (p *Pane) navForwardTip() string {
	base := tr("Go Forward (Alt+→)", "前进 (Alt+→)")
	if n := len(p.navForward); n > 0 {
		s := p.navForward[n-1]
		return fmt.Sprintf("%s · %s:%d", base, filepath.Base(s.Path), s.Line)
	}
	return base
}

// NavigateBack jumps back to the previous recorded code navigation spot.
func (p *Pane) NavigateBack() {
	if len(p.navBack) == 0 {
		return
	}
	target := p.navBack[len(p.navBack)-1]
	p.navBack = p.navBack[:len(p.navBack)-1]
	if cur, ok := p.currentNavSpot(); ok {
		if n := len(p.navForward); n == 0 || !p.navForward[n-1].samePlace(cur) {
			p.navForward = append(p.navForward, cur)
			if len(p.navForward) > maxNavHistory {
				p.navForward = p.navForward[len(p.navForward)-maxNavHistory:]
			}
		}
	}
	p.jumpToNavSpot(target)
}

// NavigateForward jumps forward to a previously navigated spot.
func (p *Pane) NavigateForward() {
	if len(p.navForward) == 0 {
		return
	}
	target := p.navForward[len(p.navForward)-1]
	p.navForward = p.navForward[:len(p.navForward)-1]
	if cur, ok := p.currentNavSpot(); ok {
		if n := len(p.navBack); n == 0 || !p.navBack[n-1].samePlace(cur) {
			p.navBack = append(p.navBack, cur)
			if len(p.navBack) > maxNavHistory {
				p.navBack = p.navBack[len(p.navBack)-maxNavHistory:]
			}
		}
	}
	p.jumpToNavSpot(target)
}

func (p *Pane) jumpToNavSpot(spot navSpot) {
	p.navSuppress = true
	defer func() { p.navSuppress = false }()
	if spot.FS != nil && !spot.FS.Local() {
		if err := p.OpenFileFS(spot.FS, spot.Path, spot.Line, spot.Col); err != nil {
			p.SetError(err.Error())
		}
		return
	}
	p.jumpToFilePos(spot.Path, spot.Line, spot.Col)
}

// SetOnOpenLocationSide registers the workspace callback for "Open to the Side"
// (true dual-pane code comparison).
func (p *Pane) SetOnOpenLocationSide(fn func(fsys vfs.FS, path string, line, col int)) {
	p.onOpenLocationSide = fn
}

// SetOnOpenWorkspaceSymbols registers the workspace callback that opens
// Workspace Symbol Search (Ctrl+T / # in palette).
func (p *Pane) SetOnOpenWorkspaceSymbols(fn func()) {
	p.onOpenWorkspaceSymbols = fn
}

// OpenActiveToSide opens the active file (at its current cursor line) in a
// side-by-side split editor pane when wired by the workspace.
func (p *Pane) OpenActiveToSide() {
	f := p.Active()
	if f == nil || f.Path == "" || p.onOpenLocationSide == nil {
		return
	}
	line, col := 1, 1
	if f.St != nil {
		pos := f.St.CursorPos()
		line, col = pos.Line+1, pos.Col+1
	}
	p.onOpenLocationSide(f.FS, f.Path, line, col)
}

// OpenPathToSide opens path:line:col in a side-by-side split editor pane.
func (p *Pane) OpenPathToSide(fsys vfs.FS, path string, line, col int) {
	if path == "" {
		return
	}
	if p.onOpenLocationSide != nil {
		p.onOpenLocationSide(fsys, path, line, col)
		return
	}
	p.jumpToFilePos(path, line, col)
}

// ---------------------------------------------------------------------------
// Semantic Document Highlights (textDocument/documentHighlight + word fallback)
// ---------------------------------------------------------------------------

func (p *Pane) syncTextBackgrounds(f *File) {
	if f == nil || f.St == nil {
		return
	}
	if len(f.refHighlights) == 0 && len(f.docHighlights) == 0 {
		if len(f.St.TextBackgrounds) > 0 {
			f.St.TextBackgrounds = nil
		}
		return
	}
	merged := make([]editor.TextBackground, 0, len(f.docHighlights)+len(f.refHighlights))
	merged = append(merged, f.docHighlights...)
	merged = append(merged, f.refHighlights...)
	f.St.TextBackgrounds = merged
}

func (p *Pane) scheduleDocumentHighlight(f *File) {
	if p.demoActive || f == nil || f.Buf == nil || f.St == nil || f.Kind != fileText {
		return
	}
	delay := 160 * time.Millisecond
	if p.lspChangeDebounce > 0 && p.lspChangeDebounce < delay {
		delay = p.lspChangeDebounce
	}
	p.timerMu.Lock()
	if p.highlightTimers == nil {
		p.highlightTimers = make(map[*File]*time.Timer)
	}
	if prev, ok := p.highlightTimers[f]; ok {
		prev.Stop()
	}
	p.highlightTimers[f] = time.AfterFunc(delay, func() {
		p.post(func() {
			if p.demoActive || !p.hasFile(f) || f != p.Active() || f.Buf == nil || f.St == nil {
				return
			}
			p.refreshDocumentHighlights(f)
		})
	})
	p.timerMu.Unlock()
}

func (p *Pane) refreshDocumentHighlights(f *File) {
	if f == nil || f.Buf == nil || f.St == nil || f.Kind != fileText {
		return
	}
	sel := f.St.Selection()
	if sel.Anchor != sel.Head {
		if len(f.docHighlights) > 0 {
			f.docHighlights = nil
			p.syncTextBackgrounds(f)
			p.invalidate()
		}
		return
	}
	snap := f.Buf.Snapshot()
	text := snap.String()
	off := sel.Head
	word := wordAtOffset(text, off)
	if len(word) < 2 || isCommonNoiseWord(word) {
		if len(f.docHighlights) > 0 {
			f.docHighlights = nil
			p.syncTextBackgrounds(f)
			p.invalidate()
		}
		return
	}
	u := p.th.UI()
	readCol := u.Accent.Alpha(0.14)
	writeCol := theme.StatusBlocked(u).Alpha(0.24)

	// Prefer semantic LSP textDocument/documentHighlight when supported.
	if p.lspActiveForFile(f) {
		if client, ok := p.lspMgr.ClientForFile(f.Path); ok && client.Capabilities().DocumentHighlightProvider.Enabled {
			f.highlightSeq++
			seq := f.highlightSeq
			ver := f.Buf.Version()
			pos := lsp.UTF8OffsetToPosition(text, off)
			uri := lsp.PathToURI(f.Path)
			ctx := p.baseCtx()
			go func() {
				reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				hls, err := client.DocumentHighlights(reqCtx, uri, pos)
				p.post(func() {
					if !p.hasFile(f) || f.Buf == nil || f.St == nil || f.highlightSeq != seq || f.Buf.Version() != ver {
						return
					}
					if err != nil || len(hls) == 0 {
						f.docHighlights = computeWordHighlights(f.Buf.String(), word, readCol)
					} else {
						curText := f.Buf.String()
						bgs := make([]editor.TextBackground, 0, len(hls))
						for _, h := range hls {
							s, e := lsp.LSPRangeToUTF8Offsets(curText, h.Range)
							if e <= s {
								continue
							}
							col := readCol
							if h.Kind == lsp.HighlightWrite {
								col = writeCol
							}
							bgs = append(bgs, editor.TextBackground{Start: s, End: e, Color: col})
						}
						f.docHighlights = bgs
					}
					p.syncTextBackgrounds(f)
					p.invalidate()
				})
			}()
			return
		}
	}

	// Fast whole-word local fallback for files without LSP / remote files.
	f.docHighlights = computeWordHighlights(text, word, readCol)
	p.syncTextBackgrounds(f)
	p.invalidate()
}

func isCommonNoiseWord(w string) bool {
	switch w {
	case "if", "in", "of", "to", "or", "is", "as", "by", "do", "go", "no", "on", "at", "an", "be", "it":
		return true
	}
	return false
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func computeWordHighlights(text, word string, col ui.Color) []editor.TextBackground {
	if len(word) < 2 || len(text) == 0 || len(text) > 512*1024 {
		return nil
	}
	const maxMatches = 120
	var out []editor.TextBackground
	start := 0
	for start < len(text) {
		idx := strings.Index(text[start:], word)
		if idx < 0 {
			break
		}
		abs := start + idx
		end := abs + len(word)
		leftOK := abs == 0 || !isIdentByte(text[abs-1])
		rightOK := end == len(text) || !isIdentByte(text[end])
		if leftOK && rightOK {
			out = append(out, editor.TextBackground{Start: abs, End: end, Color: col})
			if len(out) >= maxMatches {
				break
			}
		}
		start = end
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// ---------------------------------------------------------------------------
// Git Diff Gutter (editor.State.DiffBase via HEAD)
// ---------------------------------------------------------------------------

func (p *Pane) loadGitDiffBase(f *File) {
	if p.demoActive || f == nil || f.Kind != fileText || f.St == nil || !f.fs().Local() || f.Path == "" {
		return
	}
	path := f.Path
	ctx := p.baseCtx()
	go func() {
		qCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer cancel()
		cli := gitcmd.Local(filepath.Dir(path))
		root, err := cli.Root(qCtx)
		if err != nil || root == "" {
			return
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || strings.HasPrefix(rel, "..") {
			return
		}
		out, err := cli.Query(qCtx, "show", "HEAD:"+filepath.ToSlash(rel))
		if err != nil {
			return
		}
		baseText := string(out)
		p.post(func() {
			if !p.hasFile(f) || f.St == nil || p.demoActive {
				return
			}
			f.St.DiffBase = editor.NewBuffer(baseText)
			f.gitDiffLoaded = true
			p.invalidate()
		})
	}()
}

// ---------------------------------------------------------------------------
// Code Folding & View Ergonomics (LSP FoldingRanges + Editor Folds + Word Wrap)
// ---------------------------------------------------------------------------

// FoldAll collapses top-level foldable regions (using LSP folding ranges when
// available, plus editor block/import folding fallback).
func (p *Pane) FoldAll() {
	f := p.Active()
	if f == nil || f.St == nil || f.Buf == nil || f.Kind != fileText {
		return
	}
	if p.lspActiveForFile(f) {
		if client, ok := p.lspMgr.ClientForFile(f.Path); ok && client.Capabilities().FoldingRangeProvider.Enabled {
			uri := lsp.PathToURI(f.Path)
			ctx := p.baseCtx()
			go func() {
				reqCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
				defer cancel()
				ranges, err := client.FoldingRanges(reqCtx, uri)
				p.post(func() {
					if !p.hasFile(f) || f.St == nil {
						return
					}
					if err == nil && len(ranges) > 0 {
						// Fold imports and top-level non-nested ranges first.
						sort.Slice(ranges, func(i, j int) bool {
							if ranges[i].StartLine != ranges[j].StartLine {
								return ranges[i].StartLine < ranges[j].StartLine
							}
							return ranges[i].EndLine > ranges[j].EndLine
						})
						coveredUntil := -1
						for _, r := range ranges {
							if r.EndLine <= r.StartLine {
								continue
							}
							if r.StartLine <= coveredUntil {
								continue
							}
							f.St.Fold(r.StartLine)
							coveredUntil = r.EndLine
						}
						p.invalidate()
						return
					}
					p.foldAllFallback(f)
				})
			}()
			return
		}
	}
	p.foldAllFallback(f)
}

func (p *Pane) foldAllFallback(f *File) {
	if f == nil || f.St == nil || f.Buf == nil {
		return
	}
	f.St.FoldImports()
	if len(f.symbols) > 0 {
		for _, sym := range f.symbols {
			if sym.Range.End.Line > sym.Range.Start.Line+1 {
				f.St.Fold(sym.Range.Start.Line)
			}
		}
	} else {
		// Fold top-level lines ending with '{'.
		n := f.Buf.LineCount()
		for i := 0; i < n; i++ {
			ln := f.Buf.Line(i)
			if len(ln) > 0 && ln[0] != ' ' && ln[0] != '\t' && strings.HasSuffix(strings.TrimSpace(ln), "{") {
				f.St.Fold(i)
			}
		}
	}
	p.invalidate()
}

// UnfoldAll expands every folded region in the active editor.
func (p *Pane) UnfoldAll() {
	f := p.Active()
	if f == nil || f.St == nil {
		return
	}
	folded := f.St.Folded()
	for i := len(folded) - 1; i >= 0; i-- {
		f.St.Unfold(folded[i])
	}
	p.invalidate()
}

// FoldImports folds the import block of the active file.
func (p *Pane) FoldImports() {
	f := p.Active()
	if f == nil || f.St == nil {
		return
	}
	f.St.FoldImports()
	p.invalidate()
}

// ToggleWordWrap toggles soft wrapping across open editors in this pane.
func (p *Pane) ToggleWordWrap() {
	p.softWrap = !p.softWrap
	for _, f := range p.files {
		if f.St != nil {
			f.St.SoftWrap = p.softWrap
		}
		if f.Diff != nil {
			f.Diff.Wrap = p.softWrap
		}
	}
	p.invalidate()
}

// ToggleSideOutline toggles the collapsible right-side symbol outline rail.
func (p *Pane) ToggleSideOutline() {
	p.sideOutlineOpen = !p.sideOutlineOpen
	if p.sideOutlineOpen {
		if f := p.Active(); f != nil && p.lspActiveForFile(f) && !p.demoActive {
			p.refreshDocumentSymbols(f)
		}
	}
	p.invalidate()
}

// ---------------------------------------------------------------------------
// Zero-LSP Structural Outline Fallback (Go / Rust / Python / C# / JS-TS / MD)
// ---------------------------------------------------------------------------

var (
	reGoFunc      = regexp.MustCompile(`^func\s+(?:\(([^)]+)\)\s+)?([A-Za-z_]\w*)\s*\(`)
	reGoType      = regexp.MustCompile(`^type\s+([A-Za-z_]\w*)\s+(struct|interface|\S+)`)
	reRustItem    = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(fn|struct|enum|trait|impl|mod)\s+([A-Za-z_]\w*(?:<[^>]+>)?)`)
	rePyItem      = regexp.MustCompile(`^(\s*)(?:async\s+)?(class|def)\s+([A-Za-z_]\w*)`)
	reCSDecl      = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|static|sealed|abstract|partial|readonly|virtual|override|async|extern|file|ref)\s+)*(namespace|class|struct|interface|record\s+class|record\s+struct|record|enum)\s+([A-Za-z_]\w*(?:<[^>]+>)?)`)
	reCSMethod    = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|static|virtual|override|abstract|async|sealed|new|partial)\s+)+[\w<>\[\]?.,\s()]+\s+([A-Za-z_]\w*(?:<[^>]+>)?)\s*\([^;]*$`)
	reCSProp      = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|static|virtual|override|abstract|sealed|new|required|readonly)\s+)+[\w<>\[\]?.,\s]+\s+([A-Za-z_]\w*)\s*\{\s*(?:get|set|init)\b`)
	reTSClass     = regexp.MustCompile(`^\s*(?:export\s+(?:default\s+)?)?(?:abstract\s+)?(class|interface|type|enum)\s+([A-Za-z_]\w*)`)
	reTSFunc      = regexp.MustCompile(`^\s*(?:export\s+(?:default\s+)?)?(?:async\s+)?function\s+([A-Za-z_]\w*)\s*\(`)
	reTSArrowFunc = regexp.MustCompile(`^\s*(?:export\s+)?const\s+([A-Za-z_]\w*)\s*=\s*(?:async\s*)?\([^)]*\)\s*(?::[^=]+)?=>`)
	reMDHeading   = regexp.MustCompile(`^(#{1,4})\s+(.+?)\s*$`)
)

// extractFallbackSymbols parses structural headings/declarations directly from
// source text so Breadcrumb symbols, Side Outline, and Ctrl+Alt+O work even
// over remote SSH or before an LSP server finishes indexing.
func extractFallbackSymbols(filename, text string) []lsp.DocumentSymbol {
	if text == "" || len(text) > 1024*1024 {
		return nil
	}
	ext := strings.ToLower(filepath.Ext(filename))
	lines := strings.Split(text, "\n")

	makeSym := func(name, detail string, kind lsp.SymbolKind, line int) lsp.DocumentSymbol {
		lnLen := len(strings.TrimRight(lines[line], "\r"))
		r := lsp.Range{
			Start: lsp.Position{Line: line, Character: 0},
			End:   lsp.Position{Line: line, Character: lnLen},
		}
		return lsp.DocumentSymbol{
			Name:           name,
			Detail:         detail,
			Kind:           kind,
			Range:          r,
			SelectionRange: r,
		}
	}

	var out []lsp.DocumentSymbol
	switch ext {
	case ".go":
		for i, raw := range lines {
			ln := strings.TrimRight(raw, "\r")
			if m := reGoFunc.FindStringSubmatch(ln); m != nil {
				kind := lsp.SymbolFunction
				detail := ""
				if recv := strings.TrimSpace(m[1]); recv != "" {
					kind = lsp.SymbolMethod
					detail = "(" + recv + ")"
				}
				out = append(out, makeSym(m[2], detail, kind, i))
			} else if m := reGoType.FindStringSubmatch(ln); m != nil {
				kind := lsp.SymbolStruct
				if m[2] == "interface" {
					kind = lsp.SymbolInterface
				}
				out = append(out, makeSym(m[1], m[2], kind, i))
			}
		}
	case ".rs":
		for i, raw := range lines {
			ln := strings.TrimRight(raw, "\r")
			if m := reRustItem.FindStringSubmatch(ln); m != nil {
				kind := lsp.SymbolFunction
				switch m[1] {
				case "struct":
					kind = lsp.SymbolStruct
				case "enum":
					kind = lsp.SymbolEnum
				case "trait":
					kind = lsp.SymbolInterface
				case "impl":
					kind = lsp.SymbolClass
				case "mod":
					kind = lsp.SymbolModule
				}
				out = append(out, makeSym(m[2], m[1], kind, i))
			}
		}
	case ".py", ".pyi", ".pyw":
		var lastClass *lsp.DocumentSymbol
		lastClassIndent := -1
		for i, raw := range lines {
			ln := strings.TrimRight(raw, "\r")
			if m := rePyItem.FindStringSubmatch(ln); m != nil {
				indent := len(m[1])
				if m[2] == "class" {
					sym := makeSym(m[3], "class", lsp.SymbolClass, i)
					out = append(out, sym)
					lastClass = &out[len(out)-1]
					lastClassIndent = indent
				} else {
					kind := lsp.SymbolFunction
					if lastClass != nil && indent > lastClassIndent {
						kind = lsp.SymbolMethod
						lastClass.Children = append(lastClass.Children, makeSym(m[3], "", kind, i))
					} else {
						lastClass = nil
						out = append(out, makeSym(m[3], "", kind, i))
					}
				}
			}
		}
	case ".cs", ".csx", ".cake":
		var lastType *lsp.DocumentSymbol
		for i, raw := range lines {
			ln := strings.TrimRight(raw, "\r")
			if m := reCSDecl.FindStringSubmatch(ln); m != nil {
				kind := lsp.SymbolClass
				switch m[1] {
				case "namespace":
					kind = lsp.SymbolNamespace
				case "struct", "record", "record struct", "record class":
					kind = lsp.SymbolStruct
				case "interface":
					kind = lsp.SymbolInterface
				case "enum":
					kind = lsp.SymbolEnum
				}
				sym := makeSym(m[2], m[1], kind, i)
				out = append(out, sym)
				if kind != lsp.SymbolNamespace {
					lastType = &out[len(out)-1]
				}
			} else if m := reCSMethod.FindStringSubmatch(ln); m != nil && !isControlKeyword(m[1]) {
				sym := makeSym(m[1], "", lsp.SymbolMethod, i)
				if lastType != nil {
					lastType.Children = append(lastType.Children, sym)
				} else {
					out = append(out, sym)
				}
			} else if m := reCSProp.FindStringSubmatch(ln); m != nil && !isControlKeyword(m[1]) {
				sym := makeSym(m[1], "", lsp.SymbolProperty, i)
				if lastType != nil {
					lastType.Children = append(lastType.Children, sym)
				} else {
					out = append(out, sym)
				}
			}
		}
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
		for i, raw := range lines {
			ln := strings.TrimRight(raw, "\r")
			if m := reTSClass.FindStringSubmatch(ln); m != nil {
				kind := lsp.SymbolClass
				switch m[1] {
				case "interface":
					kind = lsp.SymbolInterface
				case "enum":
					kind = lsp.SymbolEnum
				case "type":
					kind = lsp.SymbolStruct
				}
				out = append(out, makeSym(m[2], m[1], kind, i))
			} else if m := reTSFunc.FindStringSubmatch(ln); m != nil {
				out = append(out, makeSym(m[1], "function", lsp.SymbolFunction, i))
			} else if m := reTSArrowFunc.FindStringSubmatch(ln); m != nil {
				out = append(out, makeSym(m[1], "const", lsp.SymbolFunction, i))
			}
		}
	case ".md", ".markdown", ".mdown":
		for i, raw := range lines {
			ln := strings.TrimRight(raw, "\r")
			if m := reMDHeading.FindStringSubmatch(ln); m != nil {
				out = append(out, makeSym(strings.TrimSpace(m[2]), m[1], lsp.SymbolModule, i))
			}
		}
	}

	// Assign approximate Range.End to the line before the next sibling symbol so
	// breadcrumb enclosing-symbol tracking highlights the active symbol as you move!
	assignApproxRanges(out, max(0, len(lines)-1))
	return out
}

func isControlKeyword(s string) bool {
	switch s {
	case "if", "for", "foreach", "while", "switch", "catch", "using", "lock", "fixed", "return", "throw", "new":
		return true
	}
	return false
}

func assignApproxRanges(syms []lsp.DocumentSymbol, maxLine int) {
	for i := range syms {
		endLine := maxLine
		if i+1 < len(syms) && syms[i+1].Range.Start.Line > syms[i].Range.Start.Line {
			endLine = syms[i+1].Range.Start.Line - 1
		}
		if endLine > syms[i].Range.End.Line {
			syms[i].Range.End = lsp.Position{Line: endLine, Character: 10000}
		}
		if len(syms[i].Children) > 0 {
			assignApproxRanges(syms[i].Children, endLine)
		}
	}
}

func (p *Pane) applyFallbackSymbolsIfEmpty(f *File) {
	if f == nil || f.Buf == nil || f.Kind != fileText || p.demoActive {
		return
	}
	if len(f.symbols) > 0 && !f.fallbackSyms {
		return
	}
	syms := extractFallbackSymbols(f.Name(), f.Buf.String())
	if len(syms) > 0 {
		f.symbols = syms
		f.fallbackSyms = true
	}
}

// ---------------------------------------------------------------------------
// Breadcrumb Sibling Directory Picker
// ---------------------------------------------------------------------------

func (p *Pane) openBreadcrumbDir(fsys vfs.FS, dirPath string) {
	if fsys == nil {
		fsys = vfs.Local
	}
	dirPath = strings.TrimSpace(dirPath)
	if dirPath == "" {
		return
	}
	if p.bcDirOpen && p.bcDirPath == dirPath && p.bcDirFS == fsys {
		p.closeBreadcrumbDir()
		return
	}
	p.bcDirSeq++
	seq := p.bcDirSeq
	p.bcDirOpen = true
	p.bcDirPath = dirPath
	p.bcDirFS = fsys
	p.bcDirEntries = nil
	p.bcDirLoading = true
	p.invalidate()

	go func() {
		ents, err := fsys.ReadDir(dirPath)
		p.post(func() {
			if p.bcDirSeq != seq || !p.bcDirOpen {
				return
			}
			p.bcDirLoading = false
			if err != nil {
				p.bcDirEntries = nil
			} else {
				sort.Slice(ents, func(i, j int) bool {
					if ents[i].Dir != ents[j].Dir {
						return ents[i].Dir
					}
					return strings.ToLower(ents[i].Name) < strings.ToLower(ents[j].Name)
				})
				p.bcDirEntries = ents
			}
			p.invalidate()
		})
	}()
}

func (p *Pane) closeBreadcrumbDir() {
	if !p.bcDirOpen {
		return
	}
	p.bcDirOpen = false
	p.bcDirPath = ""
	p.bcDirEntries = nil
	p.bcDirLoading = false
	p.invalidate()
}

// ---------------------------------------------------------------------------
// Inline Code Peek (Alt+F12 — Peek Definition / Implementations / References)
// ---------------------------------------------------------------------------

// PeekDefinition queries LSP definition(s) at the caret and displays them in
// an inline syntax-highlighted Peek card without leaving the current file.
func (p *Pane) PeekDefinition() {
	f := p.Active()
	if f == nil || f.St == nil || f.Buf == nil {
		return
	}
	p.peekAt(f, f.St.Cursor(), locDefinition)
}

// PeekReferences queries LSP references at the caret and displays them in the
// inline Peek card.
func (p *Pane) PeekReferences() {
	f := p.Active()
	if f == nil || f.St == nil || f.Buf == nil {
		return
	}
	if p.demoActive && len(p.refs) > 0 {
		p.openPeekWithItems(tr("References", "引用")+" · "+p.refsSymbol, p.refs)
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
	path := f.Path
	uri := lsp.PathToURI(path)
	mgr := p.lspMgr
	ctx := p.baseCtx()
	openBufs := p.snapshotOpenBuffers()

	p.peekSeq++
	seq := p.peekSeq
	p.peekOpen = true
	p.peekTitle = tr("Peek References", "速览引用") + " · " + word
	p.peekLoading = true
	p.peekErr = ""
	p.peekItems = nil
	p.peekSt = nil
	p.invalidate()

	go func() {
		serverName := p.serverDisplayNameForFile(path)
		client, err := mgr.EnsureDocumentOpen(ctx, path, text, 1)
		if err != nil || client == nil {
			msg := friendlyLSPError(err, serverName)
			if msg == "" {
				msg = tr("Language server not ready", "语言服务未就绪")
			}
			p.post(func() {
				if p.peekSeq != seq {
					return
				}
				p.peekLoading = false
				p.peekErr = msg
				p.invalidate()
			})
			return
		}
		timeout := p.lspQueryTimeout(client, 30*time.Second, 60*time.Second)
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		locs, err := client.References(reqCtx, uri, pos, true)
		items := buildRefItems(locs, openBufs)
		p.post(func() {
			if p.peekSeq != seq || !p.peekOpen {
				return
			}
			p.peekLoading = false
			if err != nil {
				p.peekErr = friendlyLSPError(err, serverName)
				p.invalidate()
				return
			}
			if len(items) == 0 {
				p.peekErr = tr("No references found", "未找到引用")
				p.invalidate()
				return
			}
			p.peekItems = items
			p.selectPeekItem(0)
		})
	}()
}

func (p *Pane) peekAt(f *File, offset int, kind locKind) {
	if f == nil || f.Buf == nil || f.St == nil {
		return
	}
	if p.demoActive && len(p.refs) > 0 {
		p.openPeekWithItems(tr("Peek Definition", "速览定义")+" · "+p.refsSymbol, p.refs)
		return
	}
	if !p.lspActiveForFile(f) {
		return
	}
	snap := f.Buf.Snapshot()
	text := snap.String()
	pos := lsp.UTF8OffsetToPosition(text, offset)
	word := wordAtOffset(text, offset)
	path := f.Path
	uri := lsp.PathToURI(path)
	mgr := p.lspMgr
	ctx := p.baseCtx()
	openBufs := p.snapshotOpenBuffers()

	p.peekSeq++
	seq := p.peekSeq
	p.peekOpen = true
	titlePrefix := tr("Peek Definition", "速览定义")
	if kind == locTypeDefinition {
		titlePrefix = tr("Peek Type Definition", "速览类型定义")
	} else if kind == locImplementation {
		titlePrefix = tr("Peek Implementation", "速览实现")
	}
	if word != "" {
		p.peekTitle = titlePrefix + " · " + word
	} else {
		p.peekTitle = titlePrefix
	}
	p.peekLoading = true
	p.peekErr = ""
	p.peekItems = nil
	p.peekSt = nil
	p.invalidate()

	go func() {
		serverName := p.serverDisplayNameForFile(path)
		client, err := mgr.EnsureDocumentOpen(ctx, path, text, 1)
		if err != nil || client == nil {
			msg := friendlyLSPError(err, serverName)
			if msg == "" {
				msg = tr("Language server not ready", "语言服务未就绪")
			}
			p.post(func() {
				if p.peekSeq != seq {
					return
				}
				p.peekLoading = false
				p.peekErr = msg
				p.invalidate()
			})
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
		items := buildRefItems(locs, openBufs)
		p.post(func() {
			if p.peekSeq != seq || !p.peekOpen {
				return
			}
			p.peekLoading = false
			if err != nil {
				p.peekErr = friendlyLSPError(err, serverName)
				p.invalidate()
				return
			}
			if len(items) == 0 {
				p.peekErr = tr("No definition found", "未找到定义")
				p.invalidate()
				return
			}
			p.peekItems = items
			p.selectPeekItem(0)
		})
	}()
}

// openPeekWithItems opens the Peek overlay directly with precomputed refItems.
func (p *Pane) openPeekWithItems(title string, items []refItem) {
	if len(items) == 0 {
		return
	}
	p.peekSeq++
	p.peekOpen = true
	p.peekTitle = title
	p.peekLoading = false
	p.peekErr = ""
	p.peekItems = append([]refItem(nil), items...)
	p.selectPeekItem(0)
}

func (p *Pane) closePeek() {
	if !p.peekOpen {
		return
	}
	p.peekOpen = false
	p.peekLoading = false
	p.peekErr = ""
	p.peekItems = nil
	p.peekSt = nil
	p.peekPath = ""
	p.peekLine = 0
	p.invalidate()
}

func (p *Pane) selectPeekItem(idx int) {
	if idx < 0 || idx >= len(p.peekItems) {
		return
	}
	p.peekSel = idx
	it := p.peekItems[idx]
	p.loadPreviewInto(&p.peekSt, &p.peekPath, &p.peekLine, it.Path, it.Line, it.Col, &p.peekSeq)
}

func (p *Pane) openPeekCurrent(side bool) {
	if p.peekSel < 0 || p.peekSel >= len(p.peekItems) {
		return
	}
	it := p.peekItems[p.peekSel]
	p.closePeek()
	if side {
		p.OpenPathToSide(nil, it.Path, it.Line, it.Col)
		return
	}
	p.recordNav()
	p.openLSPLocation(it.Loc)
}

func (p *Pane) loadPreviewInto(stSlot **editor.State, pathSlot *string, lineSlot *int, path string, line, col int, seqPtr *uint64) {
	if path == "" {
		return
	}
	applyText := func(text string) {
		buf := editor.NewBuffer(text)
		buf.SetLanguage(detectLanguage(filepath.Base(path), text))
		targetLine := max(0, line-1)
		u := p.th.UI()
		st := &editor.State{
			Buffer:          buf,
			ReadOnly:        true,
			Font:            p.codeFont(),
			LineHeight:      p.codeLineHeight(),
			TabSize:         p.tabSize,
			SoftWrap:        false,
			LineNumbers:     editor.LineNumbersOn,
			NoScrollPastEnd: true,
			Theme:           codeTheme(p.th),
			LineBackgrounds: []editor.LineBackground{
				{First: targetLine, Last: targetLine, Color: u.Accent.Alpha(0.16)},
			},
		}
		st.GoTo(editor.Pos{Line: targetLine, Col: max(0, col-1)})
		*stSlot = st
		*pathSlot = path
		*lineSlot = line
		p.invalidate()
	}

	// Fast path: check already-open buffer first.
	norm := lsp.NormalizePath(path)
	for _, of := range p.files {
		if of.Buf != nil && of.fs().Local() && lsp.NormalizePath(of.Path) == norm {
			applyText(of.Buf.String())
			return
		}
	}

	*seqPtr++
	seq := *seqPtr
	go func() {
		data, err := os.ReadFile(path)
		if err != nil {
			return
		}
		text := string(data)
		p.post(func() {
			if *seqPtr != seq {
				return
			}
			applyText(text)
		})
	}()
}

// ---------------------------------------------------------------------------
// Call Hierarchy & Type Hierarchy (LSP 3.17)
// ---------------------------------------------------------------------------

type hierModeKind int

const (
	hierIncoming hierModeKind = iota
	hierOutgoing
	hierSupertypes
	hierSubtypes
)

type hierNode struct {
	Name      string
	Detail    string
	Kind      lsp.SymbolKind
	Path      string
	Line      int // 1-based (call-site or definition)
	Col       int // 1-based
	CallItem  *lsp.CallHierarchyItem
	TypeItem  *lsp.TypeHierarchyItem
	Expanded  bool
	Loading   bool
	Loaded    bool
	Children  []*hierNode
}

// ShowCallHierarchy opens the Hierarchy dock showing incoming callers of the
// function/method under the caret (switchable to outgoing calls in one click).
func (p *Pane) ShowCallHierarchy() {
	p.openHierarchyAt(hierIncoming)
}

// ShowTypeHierarchy opens the Hierarchy dock showing supertypes/subtypes of
// the class/struct/interface under the caret.
func (p *Pane) ShowTypeHierarchy() {
	p.openHierarchyAt(hierSupertypes)
}

func (p *Pane) openHierarchyAt(mode hierModeKind) {
	f := p.Active()
	if f == nil || f.Buf == nil || f.St == nil {
		return
	}
	if p.demoActive && len(p.hierNodes) > 0 {
		p.hierMode = mode
		p.dockOpen = true
		p.dockTab = dockHierarchy
		p.invalidate()
		return
	}
	if !p.lspActiveForFile(f) {
		p.dockOpen = true
		p.dockTab = dockHierarchy
		p.hierMode = mode
		p.hierNodes = nil
		p.hierErr = tr("Language server not active for this file", "当前文件未启用语言服务")
		p.invalidate()
		return
	}

	snap := f.Buf.Snapshot()
	text := snap.String()
	off := f.St.Cursor()
	pos := lsp.UTF8OffsetToPosition(text, off)
	word := wordAtOffset(text, off)
	path := f.Path
	uri := lsp.PathToURI(path)
	mgr := p.lspMgr
	ctx := p.baseCtx()

	p.hierSeq++
	seq := p.hierSeq
	p.hierMode = mode
	p.hierSymbol = word
	p.hierLoading = true
	p.hierErr = ""
	p.hierNodes = nil
	p.dockOpen = true
	p.dockTab = dockHierarchy
	p.invalidate()

	go func() {
		serverName := p.serverDisplayNameForFile(path)
		client, err := mgr.EnsureDocumentOpen(ctx, path, text, 1)
		if err != nil || client == nil {
			msg := friendlyLSPError(err, serverName)
			if msg == "" {
				msg = tr("Language server not ready", "语言服务未就绪")
			}
			p.post(func() {
				if p.hierSeq != seq {
					return
				}
				p.hierLoading = false
				p.hierErr = msg
				p.invalidate()
			})
			return
		}
		timeout := p.lspQueryTimeout(client, 30*time.Second, 60*time.Second)
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		var nodes []*hierNode
		if mode == hierIncoming || mode == hierOutgoing {
			items, perr := client.PrepareCallHierarchy(reqCtx, uri, pos)
			if perr != nil {
				err = perr
			} else {
				for i := range items {
					it := items[i]
					n := callItemToNode(&it, it.SelectionRange.Start)
					n.Expanded = true
					nodes = append(nodes, n)
				}
				// Auto-expand first root immediately so users see callers/callees in one click!
				if len(nodes) > 0 {
					children, cerr := fetchCallChildren(reqCtx, client, *nodes[0].CallItem, mode)
					if cerr == nil {
						nodes[0].Children = children
						nodes[0].Loaded = true
					}
				}
			}
		} else {
			items, perr := client.PrepareTypeHierarchy(reqCtx, uri, pos)
			if perr != nil {
				err = perr
			} else {
				for i := range items {
					it := items[i]
					n := typeItemToNode(&it)
					n.Expanded = true
					nodes = append(nodes, n)
				}
				if len(nodes) > 0 {
					children, cerr := fetchTypeChildren(reqCtx, client, *nodes[0].TypeItem, mode)
					if cerr == nil {
						nodes[0].Children = children
						nodes[0].Loaded = true
					}
				}
			}
		}

		p.post(func() {
			if p.hierSeq != seq {
				return
			}
			p.hierLoading = false
			if err != nil {
				p.hierErr = err.Error()
			} else if len(nodes) == 0 {
				p.hierErr = tr("No hierarchy available at cursor", "当前符号无可用层级信息")
			} else {
				p.hierNodes = nodes
			}
			p.invalidate()
		})
	}()
}

func (p *Pane) setHierarchyMode(mode hierModeKind) {
	if p.hierMode == mode && len(p.hierNodes) > 0 {
		return
	}
	// If switching between Incoming<->Outgoing or Super<->Sub on existing root,
	// reuse the existing root item and reload children cleanly!
	sameFamily := (mode == hierIncoming || mode == hierOutgoing) == (p.hierMode == hierIncoming || p.hierMode == hierOutgoing)
	p.hierMode = mode
	if sameFamily && len(p.hierNodes) > 0 && !p.demoActive {
		for _, root := range p.hierNodes {
			root.Children = nil
			root.Loaded = false
			root.Expanded = true
		}
		p.loadHierarchyChildren(p.hierNodes[0])
		p.invalidate()
		return
	}
	p.openHierarchyAt(mode)
}

func (p *Pane) toggleHierarchyNode(node *hierNode) {
	if node == nil {
		return
	}
	if node.Expanded {
		node.Expanded = false
		p.invalidate()
		return
	}
	node.Expanded = true
	if !node.Loaded && !node.Loading && !p.demoActive {
		p.loadHierarchyChildren(node)
	}
	p.invalidate()
}

func (p *Pane) loadHierarchyChildren(node *hierNode) {
	if node == nil || node.Loading || p.lspMgr == nil {
		return
	}
	path := node.Path
	if path == "" {
		if f := p.Active(); f != nil {
			path = f.Path
		}
	}
	if path == "" {
		return
	}
	node.Loading = true
	mode := p.hierMode
	mgr := p.lspMgr
	ctx := p.baseCtx()
	seq := p.hierSeq

	go func() {
		client, ok := mgr.ClientForFile(path)
		if !ok {
			p.post(func() {
				if p.hierSeq != seq {
					return
				}
				node.Loading = false
				node.Loaded = true
				p.invalidate()
			})
			return
		}
		reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		var children []*hierNode
		if node.CallItem != nil {
			children, _ = fetchCallChildren(reqCtx, client, *node.CallItem, mode)
		} else if node.TypeItem != nil {
			children, _ = fetchTypeChildren(reqCtx, client, *node.TypeItem, mode)
		}
		p.post(func() {
			if p.hierSeq != seq {
				return
			}
			node.Loading = false
			node.Loaded = true
			node.Children = children
			p.invalidate()
		})
	}()
}

func callItemToNode(it *lsp.CallHierarchyItem, jumpPos lsp.Position) *hierNode {
	cp := *it
	return &hierNode{
		Name:     cp.Name,
		Detail:   cp.Detail,
		Kind:     cp.Kind,
		Path:     lsp.URIToPath(cp.URI),
		Line:     jumpPos.Line + 1,
		Col:      jumpPos.Character + 1,
		CallItem: &cp,
	}
}

func typeItemToNode(it *lsp.TypeHierarchyItem) *hierNode {
	cp := *it
	return &hierNode{
		Name:     cp.Name,
		Detail:   cp.Detail,
		Kind:     cp.Kind,
		Path:     lsp.URIToPath(cp.URI),
		Line:     cp.SelectionRange.Start.Line + 1,
		Col:      cp.SelectionRange.Start.Character + 1,
		TypeItem: &cp,
	}
}

func fetchCallChildren(ctx context.Context, client *lsp.Client, item lsp.CallHierarchyItem, mode hierModeKind) ([]*hierNode, error) {
	if mode == hierOutgoing {
		calls, err := client.OutgoingCalls(ctx, item)
		if err != nil {
			return nil, err
		}
		out := make([]*hierNode, 0, len(calls))
		for i := range calls {
			c := calls[i]
			pos := c.To.SelectionRange.Start
			out = append(out, callItemToNode(&c.To, pos))
		}
		return out, nil
	}
	calls, err := client.IncomingCalls(ctx, item)
	if err != nil {
		return nil, err
	}
	out := make([]*hierNode, 0, len(calls))
	for i := range calls {
		c := calls[i]
		pos := c.From.SelectionRange.Start
		if len(c.FromRanges) > 0 {
			pos = c.FromRanges[0].Start
		}
		out = append(out, callItemToNode(&c.From, pos))
	}
	return out, nil
}

func fetchTypeChildren(ctx context.Context, client *lsp.Client, item lsp.TypeHierarchyItem, mode hierModeKind) ([]*hierNode, error) {
	var (
		items []lsp.TypeHierarchyItem
		err   error
	)
	if mode == hierSubtypes {
		items, err = client.Subtypes(ctx, item)
	} else {
		items, err = client.Supertypes(ctx, item)
	}
	if err != nil {
		return nil, err
	}
	out := make([]*hierNode, 0, len(items))
	for i := range items {
		it := items[i]
		out = append(out, typeItemToNode(&it))
	}
	return out, nil
}

// selectReferenceRow updates the inline syntax-highlighted preview in the
// References bottom dock tab.
func (p *Pane) selectReferenceRow(idx int) {
	if idx < 0 || idx >= len(p.refs) {
		return
	}
	p.refsSelected = idx
	it := p.refs[idx]
	p.loadPreviewInto(&p.refsPreviewSt, &p.refsPreviewPath, &p.refsPreviewLine, it.Path, it.Line, it.Col, &p.refsPreviewSeq)
}

// OpenSymbolsSnapshot returns flat SymbolInformation entries across all open
// text buffers (from LSP or structural fallback), giving Workspace Symbol
// Search instant results even before an LSP server finishes indexing.
func (p *Pane) OpenSymbolsSnapshot() []lsp.SymbolInformation {
	var out []lsp.SymbolInformation
	for _, f := range p.files {
		if f == nil || f.Kind != fileText || f.Path == "" || len(f.symbols) == 0 {
			continue
		}
		uri := lsp.PathToURI(f.Path)
		for _, fs := range flattenDocumentSymbols(f.symbols, 0, "") {
			rng := fs.Sym.SelectionRange
			if rng == (lsp.Range{}) {
				rng = fs.Sym.Range
			}
			out = append(out, lsp.SymbolInformation{
				Name:          fs.Sym.Name,
				Kind:          fs.Sym.Kind,
				ContainerName: fs.Container,
				Location:      lsp.Location{URI: uri, Range: rng},
			})
		}
	}
	return out
}

// Keep unused unicode import guard clean if helpers expand.
var _ = unicode.IsLetter
