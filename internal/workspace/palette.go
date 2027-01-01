package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/ui"

	"gotta/internal/editorpane"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/keymap"
	"gotta/internal/lsp"
	"gotta/internal/settings"
	"gotta/internal/shell"
	"gotta/internal/sshconfig"
	"gotta/internal/theme"
)

const (
	palTabAll = iota
	palTabAgents
	palTabWorkspaces
	palTabActions
	palTabFiles
	palTabSymbols
)

// paletteItem is one command-palette / unified-search row.
type paletteItem struct {
	ID      string // action id, "settings:<page>", "theme:<name>", "agent:<...>", "ws:<...>"
	Title   string
	Hint    string          // keybinding chip or status word
	Section string          // section badge/group
	Kind    string          // "agent", "workspace", "action", "file", "theme"
	Status  string          // semantic agent status ("working", "blocked", "done", "error")
	Swatch  *theme.ThemeDef // theme-mode swatch
	// run performs the item.
	run func(w *Workspace)
}

// Palette renders the Orchbee-style Unified Search & Command Palette modal.
func Palette(c *ui.Context, w *Workspace, th *theme.Theme) {
	t := c.Theme()
	st := &w.pal
	if !st.init {
		st.init, st.idx = true, 0
		st.wantFocus = true
		st.prevTheme = settings.Current().Values().Theme
	}
	if st.fileCh != nil {
		select {
		case files := <-st.fileCh:
			st.fileIdx = files
			st.fileLoading = false
			st.fileDone = true
		default:
		}
	}
	if st.symCh != nil {
		select {
		case res := <-st.symCh:
			if res.seq == st.symSeq {
				st.symResults = res.syms
				st.symLoading = false
			}
		default:
		}
	}
	query := st.query
	// Typing "#" in the default command palette transparently switches to
	// Workspace Symbol search (VS Code / Zed convention).
	hashQuery := ""
	isHashMode := lspFeatureEnabled && st.mode != "theme" && strings.HasPrefix(strings.TrimSpace(query), "#")
	if isHashMode {
		hashQuery = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(query), "#"))
	}
	switch {
	case st.mode == "theme":
		st.items = themeSearchItems(query)
	case lspFeatureEnabled && (st.mode == "symbols" || st.tab == palTabSymbols || isHashMode):
		sq := query
		if isHashMode {
			sq = hashQuery
		}
		w.ensureWorkspaceSymbolSearch(sq)
		st.items = workspaceSymbolSearchItems(w, sq, st.symResults)
	case st.mode == "files":
		st.tab = palTabFiles
		st.items = fileSearchItems(w, query, st.fileIdx)
	default:
		st.items = unifiedSearch(w, st, query)
	}
	items := st.items
	if st.idx >= len(items) && len(items) > 0 {
		st.idx = 0
	}
	ui.Overlay(c, func() {
		// Layer 1 (in-flow): optional backdrop blur controlled by appearance.window.modal_blur.
		modalBackdrop(c, func() {
			// Layer 2 (Absolute #1): dim scrim + click-outside-to-close.
			ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Background(ui.RGBA(0, 0, 0, modalScrimAlpha(0.36))).
				HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown {
						w.ClosePalette()
						return true
					}
					return false
				})
			// Layer 3 (Absolute #2): sharp unblurred palette card centered above scrim.
			ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				AlignItems(ui.Start).Justify(ui.Center).PassThrough().Children(func() {
				col := ui.Column(c).Width(640).MaxHeight(500).Margin(72, 0, 0, 0)
				if !st.entered {
					col.Jump("in", 0)
					st.entered = true
				}
				v := col.AnimateTo("in", 1, animModal)
				col = col.Opacity(0.25+0.75*v).
					Translate(0, -8*(1-v)).
					Scale(0.975+0.025*v, 0.975+0.025*v).
					TransformOrigin(0.5, 0).
					Background(col.AnimateColor("bg", t.Surface, easeTheme)).
					Radius(16).Border(1, theme.CardBorder(t)).
					Shadow(0, 20, 48, 0, ui.RGBA(0, 0, 0, 0.52)).Clip()
				col.HandleInput(func(ev ui.InputEvent) bool {
					return ev.Kind == ui.InputPointerDown
				}).Children(func() {
					// Search input row
					ui.Row(c).Padding(10, 14).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icons.Search).Size(15, 15).TextColor(t.TextMuted).Shrink(0)
						ph := i18n.T("gotta.sidebar.search") + "…"
						if st.mode == "goto" {
							ph = i18n.T("gotta.goto.placeholder")
						} else if st.mode == "symbols" || st.tab == palTabSymbols {
							ph = i18n.T("gotta.palette.symbols_placeholder")
						}
						inp := ui.TextInput(c, &st.query).Grow(1).FontSize(fonts.Scale(fonts.SizeSubtitle)).
							Radius(7).Background(theme.InputBg(t)).Border(1, theme.CardBorder(t)).
							Placeholder(ph).
							OnSubmit(func() { w.paletteEnter() }).
							OnChange(func() {
								st.idx = 0
								st.scroll.Y = 0
							})
						if st.wantFocus {
							inp.Focus()
							st.wantFocus = false
						}
					})
					// Category filter tabs (All | Agents | Workspaces | Actions | Files)
					if st.mode != "theme" {
						ui.Row(c).FillWidth().Padding(0, 14, 8, 14).Gap(4).AlignItems(ui.Center).Children(func() {
							tabs := []struct {
								id  int
								key string
							}{
								{palTabAll, "gotta.palette.tab_all"},
								{palTabAgents, "gotta.palette.tab_agents"},
								{palTabWorkspaces, "gotta.palette.tab_workspaces"},
								{palTabActions, "gotta.palette.tab_actions"},
								{palTabFiles, "gotta.palette.tab_files"},
							}
							if lspFeatureEnabled {
								tabs = append(tabs, struct {
									id  int
									key string
								}{palTabSymbols, "gotta.palette.tab_symbols"})
							}
							for _, tb := range tabs {
								tb := tb
								active := st.tab == tb.id
								chip := ui.Row(c).Padding(4, 10).Radius(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
								fg := t.TextMuted
								wt := 500
								if active {
									chip = chip.Background(theme.PillActive(t)).Border(1, theme.PillActiveBorder(t))
									fg = t.Accent
									wt = 600
								} else if chip.Hovered() {
									chip = chip.Background(theme.PillHover(t))
									fg = t.Text
								}
								chip.OnClick(func() {
									st.tab = tb.id
									st.idx = 0
									switch tb.id {
									case palTabFiles:
										st.mode = "files"
										w.startPaletteFileWalk()
									case palTabSymbols:
										st.mode = "symbols"
										w.ensureWorkspaceSymbolSearch(st.query)
									default:
										if st.mode == "files" || st.mode == "symbols" {
											st.mode = ""
										}
									}
									w.changed()
								}).Children(func() {
									ui.Text(c, i18n.T(tb.key)).FontSize(fonts.Scale(fonts.SizeCaption)).
										FontWeight(wt).TextColor(fg).SingleLine()
								})
							}
						})
					}
					ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(t)).Shrink(0)
					if st.mode == "files" && st.fileLoading && len(items) == 0 {
						ui.Box(c).Padding(18, 16).Children(func() {
							ui.Text(c, i18n.T("gotta.palette.files_loading")).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeItem))
						})
					} else if (st.mode == "symbols" || st.tab == palTabSymbols || isHashMode) && st.symLoading && len(items) == 0 {
						ui.Box(c).Padding(18, 16).Children(func() {
							ui.Text(c, i18n.T("gotta.palette.symbols_loading")).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeItem))
						})
					} else if len(items) == 0 {
						emptyMsg := i18n.T("gotta.find.no_results")
						if st.mode == "goto" {
							emptyMsg = i18n.T("gotta.goto.empty")
						} else if st.mode == "symbols" || st.tab == palTabSymbols || isHashMode {
							emptyMsg = i18n.T("gotta.palette.symbols_empty")
						}
						ui.Box(c).Padding(18, 16).Children(func() {
							ui.Text(c, emptyMsg).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeItem))
						})
					}
					ui.Box(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
						ui.Scroll(c).TrackScroll(&st.scroll).Fill().Children(func() {
							ui.Column(c).FillWidth().Padding(6, 8, 20, 8).Gap(2).Children(func() {
								lastSec := ""
								for i, it := range items {
									if it.Section != "" && it.Section != lastSec {
										lastSec = it.Section
										ui.Row(c).Padding(6, 10, 2, 10).Children(func() {
											ui.Text(c, it.Section).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
												TextColor(t.TextMuted).SingleLine()
										})
									}
									sel := i == st.idx
									row := ui.Row(c).Height(36).FillWidth().Padding(0, 10).Gap(10).AlignItems(ui.Center).Radius(8)
									if !sel && row.Hovered() {
										row = row.Background(theme.PillHover(t))
									}
									row.Children(func() {
										if sel {
											ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Radius(8).
												PassThrough().Background(theme.PillActive(t)).
												Transition(matchPlate(palSelMatchKey{}))
										} else {
											ui.Box(c).Size(0, 0)
										}
										ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
											Padding(0, 10).Gap(10).AlignItems(ui.Center).PassThrough().Children(func() {
											switch {
											case it.Kind == "symbol":
												glyph := it.Status
												if glyph == "" {
													glyph = "•"
												}
												ui.Text(c, glyph).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeCaption)).Bold().
													TextColor(t.Accent).Width(15).Shrink(0)
											case it.Kind == "file" || strings.HasPrefix(it.ID, "file:"):
												if svg, colored := icons.ForFile(it.Title, false, false); svg != nil {
													if colored {
														ui.Image(c, svg).Width(15).Height(15)
													} else {
														ui.Icon(c, svg).Width(15).TextColor(t.TextMuted)
													}
												}
											case it.Kind == "agent":
												dotCol, ok := semanticStatusColor(t, it.Status)
												if !ok {
													dotCol = t.Accent
												}
												ui.Box(c).Size(7, 7).Radius(4).Background(dotCol).Shrink(0)
											case it.Kind == "workspace":
												ui.Icon(c, icons.Terminal).Size(13, 13).TextColor(t.TextMuted)
											case it.Swatch != nil:
												ui.Box(c).Size(12, 12).Radius(3).Background(it.Swatch.Background.From).Border(1, theme.CardBorder(t)).Shrink(0)
											default:
												ui.Icon(c, icons.Chevron).Size(12, 12).TextColor(t.TextMuted.Alpha(0.7))
											}
											ui.Text(c, it.Title).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(t.Text).
												SingleLine().Ellipsis("…").Grow(1).MinWidth(48)
											if it.Hint != "" {
												pillBg := theme.PillHover(t)
												pillFg := t.TextMuted
												if dotCol, ok := semanticStatusColor(t, it.Status); ok && it.Kind == "agent" {
													pillBg = dotCol.Alpha(0.14)
													pillFg = dotCol
												}
												ui.Row(c).Padding(2, 6).Radius(5).Background(pillBg).Shrink(0).Children(func() {
													ui.Text(c, it.Hint).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
														TextColor(pillFg).SingleLine()
												})
											}
										})
									})
									it2 := it
									row.Cursor(ui.CursorPointer).HandleInput(func(ev ui.InputEvent) bool {
										if ev.Kind == ui.InputPointerDown {
											it2.run(w)
											return true
										}
										return false
									})
								}
							})
						})
						ui.Box(c).Absolute().Bottom(0).Left(0).Right(0).Height(22).PassThrough().
							Material(glass.ScrollEdge{Bottom: true, Background: t.Surface})
					})
					ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(t)).Shrink(0)
					ui.Row(c).Height(28).FillWidth().Shrink(0).Padding(0, 14).AlignItems(ui.Center).
						Background(theme.ChromeBg(t)).Children(func() {
						ui.Text(c, i18n.T("gotta.palette.legend")).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(t.TextMuted).SingleLine()
					})
				})
			})
		})
	})
}

// paletteKeys registers the palette's window-level keys. They must live
// on the window, not the palette's subtree: the TextInput in the overlay
// would eat the arrows and Enter first.
func (w *Workspace) paletteKeys(c *ui.Context) {
	st := &w.pal
	c.OnShortcut(0, ui.KeyEscape, func() {
		if st.mode == "theme" {
			st.mode = ""
			if st.prevTheme != "" {
				settings.Current().Set(func(v *settings.Values) { v.Theme = st.prevTheme })
			}
			st.items = nil
			return
		}
		if st.mode == "files" || st.mode == "symbols" {
			st.mode, st.items, st.fileIdx = "", nil, nil
			st.tab = palTabAll
			st.fileCh = nil
			st.fileLoading = false
			st.symCh = nil
			st.symLoading = false
			return
		}
		w.ClosePalette()
	})
	c.OnShortcut(0, ui.KeyDown, func() {
		if len(st.items) > 0 {
			st.idx = (st.idx + 1) % len(st.items)
			keepPaletteRowInView(&st.scroll, st.idx)
			w.palettePreview()
		}
	})
	c.OnShortcut(0, ui.KeyUp, func() {
		if len(st.items) > 0 {
			st.idx = (st.idx + len(st.items) - 1) % len(st.items)
			keepPaletteRowInView(&st.scroll, st.idx)
			w.palettePreview()
		}
	})
	c.OnShortcut(0, ui.KeyEnter, w.paletteEnter)
	c.OnShortcut(0, ui.KeyTab, func() {
		if st.mode != "theme" {
			n := 5
			if lspFeatureEnabled {
				n = 6
			}
			st.tab = (st.tab + 1) % n
			st.idx = 0
			switch st.tab {
			case palTabFiles:
				st.mode = "files"
				w.startPaletteFileWalk()
			case palTabSymbols:
				st.mode = "symbols"
				w.ensureWorkspaceSymbolSearch(st.query)
			default:
				if st.mode == "files" || st.mode == "symbols" {
					st.mode = ""
				}
			}
		}
	})
	c.OnShortcut(ui.Shift, ui.KeyTab, func() {
		if st.mode != "theme" {
			n := 5
			if lspFeatureEnabled {
				n = 6
			}
			st.tab = (st.tab + n - 1) % n
			st.idx = 0
			switch st.tab {
			case palTabFiles:
				st.mode = "files"
				w.startPaletteFileWalk()
			case palTabSymbols:
				st.mode = "symbols"
				w.ensureWorkspaceSymbolSearch(st.query)
			default:
				if st.mode == "files" || st.mode == "symbols" {
					st.mode = ""
				}
			}
		}
	})
}

type palSymResult struct {
	seq  uint64
	syms []lsp.SymbolInformation
}

// paletteState is the palette's transient state on the workspace.
type paletteState struct {
	init, open   bool
	entered      bool // entrance anim's Jump ran
	wantFocus    bool
	mode         string // "", "theme", "files", "symbols", or "goto"
	tab          int    // palTabAll..palTabSymbols
	query        string
	idx          int
	scroll       ui.ScrollState
	items        []paletteItem
	prevTheme    string
	fileIdx      []string      // walked file paths for the files mode
	fileCh       chan []string // the walk publishes here
	fileLoading  bool
	fileDone     bool
	symResults   []lsp.SymbolInformation
	symCh        chan palSymResult
	symSeq       uint64
	symLastQuery string
	symQueried   bool
	symLoading   bool
}

func keepPaletteRowInView(st *ui.ScrollState, idx int) {
	const rowH = float32(36)
	const viewH = float32(300)
	top := float32(idx) * rowH
	bottom := top + rowH
	if top < st.Y {
		st.Y = top
	} else if bottom > st.Y+viewH {
		st.Y = bottom - viewH
	}
}

func themeSearchItems(query string) []paletteItem {
	type scored struct {
		it paletteItem
		sc int
	}
	var hits []scored
	for _, wt := range theme.All() {
		wt := wt
		sc := fuzzyScore(query, wt.Name)
		if query != "" && sc < 0 {
			continue
		}
		hits = append(hits, scored{
			it: paletteItem{ID: wt.Name, Title: wt.Name, Swatch: wt},
			sc: sc,
		})
	}
	if query != "" {
		sort.SliceStable(hits, func(i, j int) bool { return hits[i].sc > hits[j].sc })
	}
	out := make([]paletteItem, len(hits))
	for i, h := range hits {
		out[i] = h.it
	}
	return out
}

// OpenPalette shows the overlay (command-palette action).
func (w *Workspace) PaletteFilesMode() { w.pal.mode = "files" }

func (w *Workspace) OpenPalette() {
	w.pal = paletteState{wantFocus: true}
	w.paletteOpen = true
	if w.invalidate != nil {
		w.invalidate()
	}
}

// OpenGoToPalette opens the Palette directly in Quick Switcher ("goto") mode
// prioritizing agents, tabs, panes, background daemon sessions, and files.
func (w *Workspace) OpenGoToPalette() {
	w.pal = paletteState{wantFocus: true, mode: "goto", tab: palTabAll}
	w.paletteOpen = true
	w.startPaletteFileWalk()
	if w.invalidate != nil {
		w.invalidate()
	}
}

// OpenWorkspaceSymbolsPalette opens the Unified Palette directly in Workspace
// Symbol search mode (Ctrl+T), querying active LSP servers + open buffers.
func (w *Workspace) OpenWorkspaceSymbolsPalette() {
	if !lspFeatureEnabled {
		return
	}
	w.pal = paletteState{wantFocus: true, mode: "symbols", tab: palTabSymbols}
	w.paletteOpen = true
	w.ensureWorkspaceSymbolSearch("")
	if w.invalidate != nil {
		w.invalidate()
	}
}

func (w *Workspace) ensureWorkspaceSymbolSearch(query string) {
	st := &w.pal
	q := strings.TrimSpace(query)
	if st.symQueried && st.symLastQuery == q {
		return
	}
	st.symQueried = true
	st.symLastQuery = q
	st.symSeq++
	seq := st.symSeq
	ch := make(chan palSymResult, 1)
	st.symCh = ch
	st.symLoading = true
	mgr := w.lspManager()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		syms := mgr.WorkspaceSymbols(ctx, q)
		ch <- palSymResult{seq: seq, syms: syms}
		w.post(func() { w.changed() })
	}()
}

func paletteSymbolGlyph(k lsp.SymbolKind) string {
	switch k {
	case lsp.SymbolFunction, lsp.SymbolConstructor:
		return "ƒ"
	case lsp.SymbolMethod:
		return "m"
	case lsp.SymbolClass, lsp.SymbolStruct:
		return "T"
	case lsp.SymbolInterface:
		return "I"
	case lsp.SymbolEnum:
		return "E"
	case lsp.SymbolField, lsp.SymbolProperty:
		return "p"
	case lsp.SymbolVariable:
		return "v"
	case lsp.SymbolConstant, lsp.SymbolEnumMember:
		return "c"
	case lsp.SymbolModule, lsp.SymbolNamespace, lsp.SymbolPackage:
		return "N"
	default:
		return "•"
	}
}

func workspaceSymbolSearchItems(w *Workspace, query string, lspSyms []lsp.SymbolInformation) []paletteItem {
	// Merge LSP workspace/symbol results with instant symbols from open editor buffers.
	all := make([]lsp.SymbolInformation, 0, len(lspSyms)+32)
	seen := make(map[string]bool, len(lspSyms)+32)
	add := func(s lsp.SymbolInformation) {
		p := lsp.URIToPath(s.Location.URI)
		if p == "" {
			return
		}
		key := fmt.Sprintf("%s|%s|%d", s.Name, lsp.NormalizePath(p), s.Location.Range.Start.Line)
		if seen[key] {
			return
		}
		seen[key] = true
		all = append(all, s)
	}
	for _, s := range lspSyms {
		add(s)
	}
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if ep, ok := n.Leaf.(*editorpane.Pane); ok {
				for _, s := range ep.OpenSymbolsSnapshot() {
					add(s)
				}
			}
		}
	}
	for _, d := range w.detached {
		if d != nil && !d.docked && !d.exited && d.pane != nil {
			for _, s := range d.pane.OpenSymbolsSnapshot() {
				add(s)
			}
		}
	}

	q := strings.TrimSpace(query)
	type scored struct {
		sym lsp.SymbolInformation
		sc  int
	}
	var hits []scored
	for _, s := range all {
		hay := s.Name
		if s.ContainerName != "" {
			hay += " " + s.ContainerName
		}
		sc := 0
		if q != "" {
			sc = fuzzyScore(q, hay)
			if sc < 0 {
				continue
			}
		}
		hits = append(hits, scored{sym: s, sc: sc})
	}
	if q != "" {
		sort.SliceStable(hits, func(i, j int) bool { return hits[i].sc > hits[j].sc })
	}
	if len(hits) > 80 {
		hits = hits[:80]
	}
	sec := i18n.T("gotta.palette.symbols_section")
	out := make([]paletteItem, 0, len(hits))
	for i, h := range hits {
		s := h.sym
		path := lsp.URIToPath(s.Location.URI)
		line := s.Location.Range.Start.Line + 1
		col := s.Location.Range.Start.Character + 1
		title := s.Name
		if s.ContainerName != "" {
			title = s.ContainerName + "." + s.Name
		}
		hint := fmt.Sprintf("%s:%d", filepath.Base(path), line)
		out = append(out, paletteItem{
			ID:      fmt.Sprintf("sym:%d:%s:%d", i, path, line),
			Title:   title,
			Hint:    hint,
			Section: sec,
			Kind:    "symbol",
			Status:  paletteSymbolGlyph(s.Kind),
			run: func(w *Workspace) {
				w.paletteOpen = false
				_ = w.OpenPath(path, line, col)
			},
		})
	}
	return out
}

// OpenFilesPalette opens the Palette directly in Files search mode.
func (w *Workspace) OpenFilesPalette() {
	w.OpenPalette()
	w.enterFilesMode()
	if w.invalidate != nil {
		w.invalidate()
	}
}

// ClosePalette dismisses it.
func (w *Workspace) ClosePalette() {
	st := &w.pal
	if st.mode == "theme" && st.prevTheme != "" {
		settings.Current().Set(func(v *settings.Values) { v.Theme = st.prevTheme })
	}
	w.paletteOpen = false
	if w.invalidate != nil {
		w.invalidate()
	}
}

// paletteEnter runs the selected item.
func (w *Workspace) paletteEnter() {
	st := &w.pal
	if st.idx >= len(st.items) {
		return
	}
	it := st.items[st.idx]
	if st.mode == "theme" {
		settings.Current().Set(func(v *settings.Values) { v.Theme = it.ID })
		settings.Current().Set(func(v *settings.Values) {
			v.PaletteRecents = pushRecent(v.PaletteRecents, "palette:theme:"+it.ID)
		})
		w.paletteOpen = false
		if w.invalidate != nil {
			w.invalidate()
		}
		return
	}
	settings.Current().Set(func(v *settings.Values) {
		v.PaletteRecents = pushRecent(v.PaletteRecents, it.ID)
	})
	it.run(w)
}

// palettePreview applies the hovered theme live in the theme sub-list.
func (w *Workspace) palettePreview() {
	st := &w.pal
	if st.mode != "theme" || st.idx >= len(st.items) {
		return
	}
	settings.Current().Set(func(v *settings.Values) { v.Theme = st.items[st.idx].ID })
}

// enterThemeMode switches the palette to the theme sub-list, previewing.
func (w *Workspace) enterThemeMode() {
	st := &w.pal
	st.mode = "theme"
	st.query = ""
	st.idx = 0
	st.scroll.Y = 0
	st.wantFocus = true
	st.items = themeSearchItems("")
}

// enterFilesMode switches the palette to file search: the explorer
// root's files are walked off the UI thread, then fuzzy-scored per
// keystroke (Warp's palette file search, command_palette/files).
func (w *Workspace) enterFilesMode() {
	st := &w.pal
	st.mode, st.query, st.idx = "files", "", 0
	st.tab = palTabFiles
	st.scroll.Y = 0
	st.wantFocus = true
	st.items = nil
	st.fileIdx = nil
	st.fileCh = nil
	st.fileDone = false
	w.startPaletteFileWalk()
}

func (w *Workspace) startPaletteFileWalk() {
	st := &w.pal
	if st.fileCh != nil {
		return
	}
	st.fileCh = make(chan []string, 1)
	st.fileLoading = true
	st.fileDone = false
	root := w.focusedCWD()
	if w.explorer != nil && w.explorer.root != "" && w.explorer.fs().Local() {
		root = w.explorer.root
	}
	go func() {
		var files []string
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == ".git" || len(files) > 4000 {
					return filepath.SkipDir
				}
				return nil
			}
			if rel, err := filepath.Rel(root, p); err == nil {
				files = append(files, rel)
			}
			return nil
		})
		st.fileCh <- files
		w.changed()
	}()
}

// fileSearchItems fuzzy-scores the walked paths against the query and sorts descending.
func fileSearchItems(w *Workspace, query string, idx []string) []paletteItem {
	type scoredFile struct {
		rel string
		sc  int
	}
	hits := make([]scoredFile, 0, min(len(idx), 256))
	for _, rel := range idx {
		sc := fuzzyScore(query, rel)
		if sc < 0 {
			continue
		}
		hits = append(hits, scoredFile{rel: rel, sc: sc})
	}
	if query != "" {
		sort.SliceStable(hits, func(i, j int) bool {
			if hits[i].sc != hits[j].sc {
				return hits[i].sc > hits[j].sc
			}
			return len(hits[i].rel) < len(hits[j].rel)
		})
	}
	if len(hits) > 60 {
		hits = hits[:60]
	}
	items := make([]paletteItem, 0, len(hits))
	for _, h := range hits {
		rel := h.rel
		items = append(items, paletteItem{
			ID: "file:" + rel, Title: rel, Kind: "file",
			run: func(w *Workspace) {
				root := w.focusedCWD()
				if w.explorer != nil && w.explorer.root != "" && w.explorer.fs().Local() {
					root = w.explorer.root
				}
				_ = w.OpenPath(filepath.Join(root, rel), 0, 0)
				w.paletteOpen = false
			},
		})
	}
	return items
}

func pushRecent(recs []string, id string) []string {
	out := []string{id}
	for _, r := range recs {
		if r != id && len(out) < 12 {
			out = append(out, r)
		}
	}
	return out
}

// fuzzyScore matches the query as a subsequence of the candidate
// (case-insensitive); higher scores for consecutive and word-start hits.
// -1 = no match.
func fuzzyScore(query, cand string) int {
	if query == "" {
		return 0
	}
	q, c := strings.ToLower(query), strings.ToLower(cand)
	score, qi, streak := 0, 0, 0
	for i := 0; i < len(c) && qi < len(q); i++ {
		if c[i] == q[qi] {
			streak++
			score += 1 + streak*2
			if i == 0 || c[i-1] == ' ' || c[i-1] == '-' || c[i-1] == ':' {
				score += 4
			}
			qi++
		} else {
			streak = 0
		}
	}
	if qi < len(q) {
		return -1
	}
	return score
}

// paletteItems builds the base item list: recents, keymap actions,
// settings toggles, "Open settings" pages, "Switch theme…", tabs.
func paletteItems(w *Workspace) []paletteItem {
	var items []paletteItem
	v := settings.Current().Values()
	seenAction := map[string]bool{}
	for _, b := range keymap.Defaults {
		b := b
		if b.Action == "terminal:copy" {
			continue // no selection API to copy through; Ctrl+C does it
		}
		if !lspFeatureEnabled && isLSPOnlyAction(b.Action) {
			continue
		}
		seenAction[b.Action] = true
		items = append(items, paletteItem{
			ID: b.Action, Title: b.Label(), Hint: keymap.Display(w.EffectiveChord(b.Action)),
			run: func(w *Workspace) { w.Run(b.Action); w.paletteOpen = false },
		})
	}
	for _, pg := range settingPages {
		pg := pg
		items = append(items, paletteItem{
			ID: "settings:" + pg, Title: i18n.T("gotta.palette.open_settings", pg),
			run: func(w *Workspace) {
				w.OpenSettingsPage(pg)
				w.paletteOpen = false
			},
		})
	}
	items = append(items, paletteItem{
		ID: "palette:theme", Title: i18n.T("gotta.palette.theme") + "…",
		run: func(w *Workspace) { w.enterThemeMode() },
	})
	items = append(items, paletteItem{
		ID: "palette:files", Title: i18n.T("gotta.palette.files") + "…",
		run: func(w *Workspace) { w.enterFilesMode() },
	})
	for i, t := range w.Tabs {
		i := i
		items = append(items, paletteItem{
			ID: "tab:" + strconv.Itoa(i), Title: i18n.T("gotta.palette.switch_to_tab", i+1) + ": " + t.Title(),
			run: func(w *Workspace) { w.Activate(i); w.paletteOpen = false },
		})
	}
	for _, tog := range settingToggles {
		tog := tog
		on := tog.get(&v)
		name := i18n.T("gotta.palette.enable", tog.name)
		if on {
			name = i18n.T("gotta.palette.disable", tog.name)
		}
		items = append(items, paletteItem{
			ID: "toggle:" + tog.name, Title: name,
			run: func(w *Workspace) {
				settings.Current().Set(func(v *settings.Values) { tog.set(v, !tog.get(v)) })
				w.paletteOpen = false
			},
		})
	}
	for _, sh := range shell.Available() {
		sh := sh
		items = append(items, paletteItem{
			ID: "split-right:" + sh.ID, Title: i18n.T("gotta.palette.split_right_env", sh.Name),
			run: func(w *Workspace) { _ = w.SplitShell(DirH, sh.ID); w.paletteOpen = false },
		})
		items = append(items, paletteItem{
			ID: "split-down:" + sh.ID, Title: i18n.T("gotta.palette.split_down_env", sh.Name),
			run: func(w *Workspace) { _ = w.SplitShell(DirV, sh.ID); w.paletteOpen = false },
		})
	}
	for _, h := range sshconfig.Hosts(sshconfig.ConfigFile()) {
		h := h
		lbl := "ssh:" + h.Alias
		items = append(items, paletteItem{
			ID: "split-right:" + lbl, Title: i18n.T("gotta.palette.split_right_env", lbl),
			run: func(w *Workspace) { _ = w.SplitSSH(DirH, h.Alias); w.paletteOpen = false },
		})
		items = append(items, paletteItem{
			ID: "split-down:" + lbl, Title: i18n.T("gotta.palette.split_down_env", lbl),
			run: func(w *Workspace) { _ = w.SplitSSH(DirV, h.Alias); w.paletteOpen = false },
		})
	}
	if !seenAction["session:new"] {
		items = append(items, paletteItem{
			ID: "session:new", Title: i18n.T("gotta.newsession.title"),
			run: func(w *Workspace) { w.paletteOpen = false; w.OpenNewSession("", "") },
		})
	}
	if !seenAction["workspace:overview"] {
		items = append(items, paletteItem{
			ID: "workspace:overview", Title: i18n.T("gotta.palette.overview"),
			run: func(w *Workspace) { w.paletteOpen = false; w.OpenOverviewPage() },
		})
	}
	items = append(items,
		paletteItem{
			ID: "tab:pin", Title: i18n.T("workspace.tab.pin_tab"),
			run: func(w *Workspace) { w.paletteOpen = false; w.Run("tab:pin") },
		},
		paletteItem{
			ID: "session:stop", Title: i18n.T("gotta.proto.stop"),
			run: func(w *Workspace) { w.paletteOpen = false; w.Run("session:stop") },
		},
		paletteItem{
			ID: "workspace:mcp", Title: i18n.T("gotta.palette.open_mcp"),
			run: func(w *Workspace) { w.paletteOpen = false; w.OpenSettingsPage("MCP") },
		},
		paletteItem{
			ID: "app:memory-diagnostics", Title: i18n.T("gotta.memdiag.title"),
			run: func(w *Workspace) { w.paletteOpen = false; w.OpenMemoryDiagnostics() },
		},
		paletteItem{
			ID: "agents:manage", Title: i18n.T("gotta.palette.agents_manage"),
			run: func(w *Workspace) { w.paletteOpen = false; w.OpenMachinesSettings("") },
		},
		paletteItem{
			ID: "daemon:connect-ssh", Title: i18n.T("gotta.palette.daemon_ssh"),
			run: func(w *Workspace) { w.paletteOpen = false; w.OpenRemoteDaemonDialog() },
		},
		paletteItem{
			ID: "skill:setup", Title: i18n.T("gotta.palette.skill_setup"),
			run: func(w *Workspace) { w.paletteOpen = false; w.RunSkillSetup(nil) },
		},
		paletteItem{
			ID: "daemon:resume-all", Title: i18n.T("gotta.palette.daemon_resume"),
			run: func(w *Workspace) {
				w.paletteOpen = false
				if w.daemon != nil {
					for _, host := range w.daemon.hosts {
						w.RestoreDaemonResumes(host, "")
					}
				}
			},
		},
		paletteItem{
			ID: "pane:set-label", Title: i18n.T("gotta.palette.pane_label"),
			run: func(w *Workspace) {
				w.paletteOpen = false
				if at := w.ActiveTab(); at != nil && at.Focused != nil && at.Focused.DaemonPaneID != "" {
					w.PromptPaneLabel(at, at.Focused)
				}
			},
		},
		paletteItem{
			ID: "pane:detach", Title: i18n.T("gotta.palette.pane_detach"),
			run: func(w *Workspace) {
				w.paletteOpen = false
				if at := w.ActiveTab(); at != nil && at.Focused != nil && (at.Focused.DaemonPaneID != "" || at.Focused.DaemonAgentID != "") {
					w.DetachPaneToBackground(at, at.Focused)
				}
			},
		},
		paletteItem{
			ID: "project:refresh", Title: i18n.T("gotta.project.refresh"),
			run: func(w *Workspace) {
				w.paletteOpen = false
				w.RefreshActiveProject()
			},
		},
	)
	if lspFeatureEnabled {
		items = append(items,
			paletteItem{
				ID: "editor:install-lsp", Title: i18n.T("gotta.editor.install_lsp"),
				run: func(w *Workspace) {
					w.paletteOpen = false
					w.Run("editor:install-lsp")
				},
			},
			paletteItem{
				ID: "lsp:open-config", Title: i18n.T("gotta.lsp.open_config"),
				run: func(w *Workspace) {
					w.paletteOpen = false
					w.OpenLSPConfig()
				},
			},
		)
	}
	if proj := w.ActiveProject(); proj != nil {
		for _, tk := range w.orderedProjectTasks(proj) {
			tk := tk
			pCopy := proj
			items = append(items, paletteItem{
				ID:    "project-task:" + proj.ID + ":" + tk.ID,
				Title: i18n.T("gotta.project.run_subtask", tk.Name),
				Hint:  tk.CommandLine(),
				run: func(w *Workspace) {
					w.paletteOpen = false
					w.RunProjectTask(pCopy, tk)
				},
			})
		}
	}
	_ = v
	return items
}

// paletteSearch scores the base items and orders by score; recents
// (persisted ids) come first on an empty query.
func paletteSearch(w *Workspace, query string) []paletteItem {
	base := paletteItems(w)
	if query == "" {
		// Recently used items first under a "Recent" header, as Warp's
		// zero state does.
		v := settings.Current().Values()
		byID := map[string]paletteItem{}
		for _, it := range base {
			byID[it.ID] = it
		}
		var out []paletteItem
		seen := map[string]bool{}
		for _, id := range v.PaletteRecents {
			if it, ok := byID[id]; ok && !seen[id] {
				it.Section = i18n.T("gotta.palette.recent")
				out = append(out, it)
				seen[id] = true
			}
		}
		for _, it := range base {
			if !seen[it.ID] {
				it.Section = i18n.T("gotta.palette.actions")
				out = append(out, it)
			}
		}
		return out
	}
	type scored struct {
		it paletteItem
		sc int
	}
	var hits []scored
	for _, it := range base {
		if sc := fuzzyScore(query, it.Title); sc >= 0 {
			hits = append(hits, scored{it, sc})
		}
	}
	for i := 0; i < len(hits); i++ {
		for j := i + 1; j < len(hits); j++ {
			if hits[j].sc > hits[i].sc {
				hits[i], hits[j] = hits[j], hits[i]
			}
		}
	}
	out := make([]paletteItem, len(hits))
	for i, h := range hits {
		out[i] = h.it
	}
	return out
}

func agentSearchItems(w *Workspace, query string) []paletteItem {
	entries := w.navAgentEntries()
	var out []paletteItem
	for idx, r := range entries {
		r := r
		title := navAgentRowTitle(r)
		hay := title + " " + r.name + " " + r.state + " " + r.where + " " + r.msg
		if query != "" && fuzzyScore(query, hay) < 0 {
			continue
		}
		hint := agentStateLabel(r.state)
		if hint == "" && r.state != "" {
			hint = r.state
		}
		if r.where != "" {
			if hint != "" {
				hint += " · " + r.where
			} else {
				hint = r.where
			}
		}
		sec := i18n.T("gotta.palette.agents_section")
		if idx == 0 && (r.state == "blocked" || r.state == "working") {
			sec = i18n.T("gotta.palette.top_hit")
		}
		out = append(out, paletteItem{
			ID:      "agent:" + strconv.Itoa(idx) + ":" + r.name,
			Title:   title,
			Hint:    hint,
			Section: sec,
			Kind:    "agent",
			Status:  r.state,
			run: func(w *Workspace) {
				switch {
				case r.daemonAgentID != "":
					w.ReattachBackgroundAgent(r.daemonHost, r.daemonAgentID)
				case r.daemonPaneID != "":
					w.ReattachBackgroundPane(r.daemonHost, r.daemonPaneID)
				case r.tab != nil:
					w.Activate(r.ti)
					r.tab.Focused = r.node
				}
				w.paletteOpen = false
			},
		})
	}
	return out
}

func workspaceSearchItems(w *Workspace, query string) []paletteItem {
	var out []paletteItem
	attached := map[string]bool{}
	for ti, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		ti := ti
		tabTitle := tb.Title()
		for pi, n := range tb.Leaves() {
			n := n
			if n.DaemonPaneID != "" {
				h := n.DaemonHost
				if h == "" {
					h = "local"
				}
				attached[h+"\x00"+n.DaemonPaneID] = true
			}
			lbl := n.paneLabel()
			if n.DaemonLabel != "" {
				lbl = n.DaemonLabel
			}
			title := tabTitle
			if len(tb.Leaves()) > 1 && lbl != "" && lbl != tabTitle {
				title = tabTitle + " / " + lbl
			}
			cwd := ""
			if n.Leaf != nil {
				cwd = shortHeaderPath(n.Leaf.CWD())
			}
			hay := title + " " + lbl + " " + cwd
			if query != "" && fuzzyScore(query, hay) < 0 {
				continue
			}
			out = append(out, paletteItem{
				ID:      "ws:" + strconv.Itoa(ti) + ":" + strconv.Itoa(pi),
				Title:   title,
				Hint:    cwd,
				Section: i18n.T("gotta.palette.workspaces_section"),
				Kind:    "workspace",
				run: func(w *Workspace) {
					w.Activate(ti)
					tb.Focused = n
					w.paletteOpen = false
				},
			})
		}
	}
	if w.daemon != nil {
		for _, host := range w.daemon.hosts {
			snap, ok := w.daemon.snaps[host]
			if !ok || !snap.Connected {
				continue
			}
			for _, p := range snap.Panes {
				if attached[host+"\x00"+p.ID] {
					continue
				}
				p := p
				h := host
				title := firstNonEmpty(p.Label, p.Title, p.ID)
				hint := i18n.T("gotta.sidebar.bg_badge")
				if h != "" && h != "local" {
					hint += " · " + h
				}
				hay := title + " " + p.Cwd + " " + p.ID + " " + h
				if query != "" && fuzzyScore(query, hay) < 0 {
					continue
				}
				out = append(out, paletteItem{
					ID:      "bgpane:" + h + ":" + p.ID,
					Title:   title,
					Hint:    hint,
					Section: i18n.T("gotta.palette.workspaces_section"),
					Kind:    "workspace",
					run: func(w *Workspace) {
						w.ReattachBackgroundPane(h, p.ID)
						w.paletteOpen = false
					},
				})
			}
		}
	}
	return out
}

func unifiedSearch(w *Workspace, st *paletteState, query string) []paletteItem {
	switch st.tab {
	case palTabAgents:
		return agentSearchItems(w, query)
	case palTabWorkspaces:
		return workspaceSearchItems(w, query)
	case palTabActions:
		return paletteSearch(w, query)
	case palTabFiles:
		w.startPaletteFileWalk()
		return fileSearchItems(w, query, st.fileIdx)
	}
	var out []paletteItem
	out = append(out, agentSearchItems(w, query)...)
	out = append(out, workspaceSearchItems(w, query)...)
	if st.mode == "goto" || query != "" {
		w.startPaletteFileWalk()
		files := fileSearchItems(w, query, st.fileIdx)
		limit := 8
		if st.mode == "goto" {
			limit = 12
		}
		if len(files) > limit {
			files = files[:limit]
		}
		for i := range files {
			files[i].Kind = "file"
			files[i].Section = i18n.T("gotta.palette.files_header")
		}
		out = append(out, files...)
	}
	if st.mode != "goto" {
		out = append(out, paletteSearch(w, query)...)
	}
	return out
}

// Scene/test hooks.
func (w *Workspace) SetPaletteQuery(q string) {
	w.pal.query = q
	if w.invalidate != nil {
		w.invalidate()
	}
}

func (w *Workspace) EnterThemeMode() { w.enterThemeMode() }

// EnterFilesMode exposes the palette's file search for tests/scenes.
func (w *Workspace) EnterFilesMode() { w.enterFilesMode() }

func (w *Workspace) PaletteDown() {
	if len(w.pal.items) > 0 {
		w.pal.idx = (w.pal.idx + 1) % len(w.pal.items)
		w.palettePreview()
	}
	if w.invalidate != nil {
		w.invalidate()
	}
}
