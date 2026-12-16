package workspace

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/keymap"
	"gotta/internal/settings"
	"gotta/internal/shell"
	"gotta/internal/sshconfig"
	"gotta/internal/theme"
)

// paletteItem is one command-palette row.
type paletteItem struct {
	ID      string // action id, "settings:<page>", "theme:<name>"
	Title   string
	Hint    string          // keybinding chip or section note
	Section string          // "recent" etc. — a header opens over the first of a run
	Swatch  *theme.ThemeDef // theme-mode swatch
	// run performs the item.
	run func(w *Workspace)
}

// Palette renders the command palette overlay (Warp's command palette:
// 640 DIP wide, top-centered, 28-DIP rows, palette_styles.rs).
func Palette(c *ui.Context, w *Workspace, th *theme.Theme) {
	t := c.Theme()
	st := &w.pal
	if !st.init {
		st.init, st.idx = true, 0
		st.prevTheme = settings.Current().Values().Theme
	}
	query := st.query
	if st.mode == "" {
		st.items = paletteSearch(w, query)
	} else if st.mode == "files" {
		if st.fileCh != nil {
			select {
			case st.fileIdx = <-st.fileCh:
			default:
			}
		}
		st.items = fileSearchItems(w, query, st.fileIdx)
	}
	items := st.items
	ui.Overlay(c, func() {
		// dismiss on backdrop click or Escape
		ui.Box(c).Fill().HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown {
				w.ClosePalette()
				return true
			}
			return false
		}).Children(func() {
			ui.Row(c).Fill().AlignItems(ui.Start).Justify(ui.Center).Children(func() {
				col := ui.Column(c).Width(640).MaxHeight(464).Margin(80, 0, 0, 0)
				if !st.entered {
					col.Jump("in", 0.35)
					st.entered = true
				}
				v := col.AnimateTo("in", 1, easeIn)
				col = col.Opacity(v).Scale(0.97+0.03*v, 0.97+0.03*v).
					TransformOrigin(0.5, 0).
					Background(col.AnimateColor("bg", t.Surface, easeTheme)).
					Radius(10).Border(1, theme.CardBorder(t)).
					Shadow(0, 14, 36, 0, ui.RGBA(0, 0, 0, 0.48)).Clip()
				col.Children(func() {
					ui.Row(c).Padding(10, 14).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &st.query).FillWidth().Focus().FontSize(fonts.Scale(fonts.SizeSubtitle)).
							Radius(7).Background(theme.InputBg(t)).Border(1, theme.CardBorder(t)).
							OnSubmit(func() { w.paletteEnter() }).
							OnChange(func() { st.idx = 0 })
						if st.mode == "theme" {
							ui.Text(c, i18n.T("workspace.binding.open_theme_picker")).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).Padding(0, 8)
						}
						if st.mode == "files" {
							ui.Text(c, i18n.T("gotta.palette.files")).TextColor(t.TextMuted).FontSize(fonts.Scale(fonts.SizeCaption)).Padding(0, 8)
						}
					})
					ui.Box(c).FillWidth().Height(1).Background(theme.CardBorder(t))
					if len(items) == 0 {
						ui.Text(c, i18n.T("gotta.find.no_results")).TextColor(t.TextMuted).Padding(10, 14)
					}
					ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
						ui.Column(c).FillWidth().Padding(6, 8).Gap(2).Children(func() {
							for i, it := range items {
								row := ui.Row(c).Height(34).FillWidth().Padding(0, 10).AlignItems(ui.Center).Radius(7)
								if i == st.idx {
									row = row.Background(theme.PillActive(t))
								} else if row.Hovered() {
									row = row.Background(theme.PillHover(t))
								}
								row.Children(func() {
									if strings.HasPrefix(it.ID, "file:") {
										if svg, colored := icons.ForFile(it.Title, false, false); svg != nil {
											if colored {
												ui.Image(c, svg).Width(16).Height(16).Padding(0, 6)
											} else {
												ui.Icon(c, svg).Width(16).TextColor(t.TextMuted).Padding(0, 6)
											}
										}
									}
									// matched characters highlighted, Warp style
									ui.Text(c, it.Title).FontSize(fonts.Scale(fonts.SizeBody))
									ui.Spacer(c)
									if it.Hint != "" {
										ui.Row(c).Padding(2, 6).Radius(5).Background(theme.PillHover(t)).Children(func() {
											ui.Text(c, it.Hint).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
										})
									}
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
		if st.mode == "files" {
			st.mode, st.items, st.fileIdx = "", nil, nil
			return
		}
		w.ClosePalette()
	})
	c.OnShortcut(0, ui.KeyDown, func() {
		if len(st.items) > 0 {
			st.idx = (st.idx + 1) % len(st.items)
			w.palettePreview()
		}
	})
	c.OnShortcut(0, ui.KeyUp, func() {
		if len(st.items) > 0 {
			st.idx = (st.idx + len(st.items) - 1) % len(st.items)
			w.palettePreview()
		}
	})
	c.OnShortcut(0, ui.KeyEnter, w.paletteEnter)
}

// paletteState is the palette's transient state on the workspace.
type paletteState struct {
	init, open bool
	entered    bool   // entrance anim's Jump ran
	mode       string // "", "theme" or "files"
	query      string
	idx        int
	items      []paletteItem
	prevTheme  string
	fileIdx    []string      // walked file paths for the files mode
	fileCh     chan []string // the walk publishes here
}

// OpenPalette shows the overlay (command-palette action).
func (w *Workspace) PaletteFilesMode() { w.pal.mode = "files" }

func (w *Workspace) OpenPalette() {
	w.pal = paletteState{}
	w.paletteOpen = true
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
	var items []paletteItem
	for _, wt := range theme.All() {
		wt := wt
		items = append(items, paletteItem{ID: wt.Name, Title: wt.Name, Swatch: wt})
	}
	st.items = items
}

// enterFilesMode switches the palette to file search: the explorer
// root's files are walked off the UI thread, then fuzzy-scored per
// keystroke (Warp's palette file search, command_palette/files).
func (w *Workspace) enterFilesMode() {
	st := &w.pal
	st.mode, st.query, st.idx = "files", "", 0
	st.items = nil
	st.fileIdx = nil
	st.fileCh = make(chan []string, 1)
	root := w.focusedCWD()
	// A remote explorer root can't feed the local walk — keep file
	// search on the focused pane's directory instead.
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

// fileSearchItems fuzzy-scores the walked paths against the query.
func fileSearchItems(w *Workspace, query string, idx []string) []paletteItem {
	var items []paletteItem
	for _, rel := range idx {
		if fuzzyScore(query, rel) < 0 {
			continue
		}
		rel := rel
		items = append(items, paletteItem{
			ID: "file:" + rel, Title: rel,
			run: func(w *Workspace) {
				root := w.focusedCWD()
				if w.explorer != nil && w.explorer.root != "" && w.explorer.fs().Local() {
					root = w.explorer.root
				}
				_ = w.OpenPath(filepath.Join(root, rel), 0, 0)
				w.paletteOpen = false
			},
		})
		if len(items) >= 60 {
			break
		}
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
	for _, b := range keymap.Defaults {
		b := b
		if b.Action == "terminal:copy" {
			continue // no selection API to copy through; Ctrl+C does it
		}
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
	items = append(items,
		paletteItem{
			ID: "agent:launch", Title: i18n.T("gotta.palette.agent_launch"),
			run: func(w *Workspace) { w.paletteOpen = false; w.OpenAgentLaunchDialog() },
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
				if at := w.ActiveTab(); at != nil && at.Focused != nil && at.Focused.DaemonPaneID != "" {
					w.DetachPaneToBackground(at, at.Focused)
				}
			},
		},
	)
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
				it.Section = "Recent"
				out = append(out, it)
				seen[id] = true
			}
		}
		for _, it := range base {
			if !seen[it.ID] {
				it.Section = "Actions"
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
