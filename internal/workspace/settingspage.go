package workspace

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/config"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/keymap"
	"gotta/internal/settings"
	"gotta/internal/theme"
	"gotta/internal/updater"
)

// settingPages is the left-nav order (Warp's logged-out Settings nav;
// Account/AI/Drive/Privacy need Warp's servers and are omitted).
var settingPages = []string{"Appearance", "Features", "Keyboard shortcuts", "Editor", "About"}

// settingToggle is a boolean setting that also appears in the palette as
// "Enable/Disable <name>" (Warp's AGENTS.md convention).
type settingToggle struct {
	name   string
	search string
	get    func(*settings.Values) bool
	set    func(*settings.Values, bool)
}

var settingToggles = []settingToggle{
	{"Sync with OS appearance", "appearance themes system theme sync os", func(v *settings.Values) bool { return v.SyncWithOS }, func(v *settings.Values, b bool) { v.SyncWithOS = b }},
	{"Dim inactive panes", "appearance panes dim inactive panes", func(v *settings.Values) bool { return v.DimInactivePanes }, func(v *settings.Values, b bool) { v.DimInactivePanes = b }},
	{"Blinking cursor", "appearance cursor blinking", func(v *settings.Values) bool { return v.CursorBlink }, func(v *settings.Values, b bool) { v.CursorBlink = b }},
	{"Restore session on startup", "features general restore session startup", func(v *settings.Values) bool { return v.RestoreSession }, func(v *settings.Values, b bool) { v.RestoreSession = b }},
	{"Warn before quitting", "features general show warning before quitting quit", func(v *settings.Values) bool { return v.ConfirmQuit }, func(v *settings.Values, b bool) { v.ConfirmQuit = b }},
	{"Confirm close running session", "features session confirm close running command", func(v *settings.Values) bool { return v.ConfirmCloseSession }, func(v *settings.Values, b bool) { v.ConfirmCloseSession = b }},
	{"Automatically check for updates", "features general about auto check updates 自动检查更新", func(v *settings.Values) bool { return v.AutoCheckUpdates }, func(v *settings.Values, b bool) { v.AutoCheckUpdates = b }},
	{"Copy on select", "terminal copy on select", func(v *settings.Values) bool { return v.CopyOnSelect }, func(v *settings.Values, b bool) { v.CopyOnSelect = b }},
	{"Audible bell", "terminal use audible bell", func(v *settings.Values) bool { return v.AudibleBell }, func(v *settings.Values, b bool) { v.AudibleBell = b }},
	{"Explorer hidden files", "editor project explorer hidden files", func(v *settings.Values) bool { return v.EditorShowHiddenFiles }, func(v *settings.Values, b bool) { v.EditorShowHiddenFiles = b }},
	{"Explorer file sizes", "editor project explorer file sizes", func(v *settings.Values) bool { return v.EditorShowFileSizes }, func(v *settings.Values, b bool) { v.EditorShowFileSizes = b }},
	{"Editor soft wrap", "editor code soft wrap", func(v *settings.Values) bool { return v.EditorSoftWrap }, func(v *settings.Values, b bool) { v.EditorSoftWrap = b }},
	{"Editor line numbers", "editor code line numbers gutter", func(v *settings.Values) bool { return v.EditorLineNumbers }, func(v *settings.Values, b bool) { v.EditorLineNumbers = b }},
	{"Multiplexer integration (tmux)", "features mux tmux outline", func(v *settings.Values) bool { return v.MuxTmux }, func(v *settings.Values, b bool) { v.MuxTmux = b }},
	{"Multiplexer integration (zellij)", "features mux zellij outline", func(v *settings.Values) bool { return v.MuxZellij }, func(v *settings.Values, b bool) { v.MuxZellij = b }},
}

// SettingsPane is the Settings surface as a PaneContent leaf, so it can
// live anywhere in a tab's pane tree like Warp's settings pane.
type SettingsPane struct {
	W         *Workspace
	Page      string
	query     string
	fontBuf   float64
	lineBuf   float64
	edFontBuf float64
	edLineBuf float64
	uiBuf     float64
	zoomBuf   float64
	// divColor and divOpen are the divider color picker: the color the
	// split draws (the theme's default when the setting is empty) and
	// whether its popover is open. divWidBuf edits the thickness.
	divColor  ui.Color
	divOpen   bool
	divWidBuf float64
	// capturing is the action whose chord the next press binds, and
	// conflict the warning a clashing chord leaves on the page.
	capturing string
	conflict  string
}

// NewSettingsPane returns the leaf.
func NewSettingsPane(w *Workspace, page string) *SettingsPane {
	v := settings.Current().Values()
	return &SettingsPane{W: w, Page: page, fontBuf: float64(v.FontSize),
		lineBuf: float64(v.LineHeight), edFontBuf: float64(v.EditorFontSize),
		edLineBuf: float64(v.EditorLineHeight), uiBuf: float64(v.UITextScale),
		zoomBuf: float64(v.UIZoom), divWidBuf: float64(v.PaneDividerWidth)}
}

// SetQuery sets the settings search text (tests and the scene hook).
func (s *SettingsPane) SetQuery(q string) { s.query = q }

// Query returns the current filter text.
func (s *SettingsPane) Query() string { return s.query }

func (s *SettingsPane) Title() string { return "Settings" }
func (s *SettingsPane) CWD() string   { return "" }
func (s *SettingsPane) Close()        {}
func (s *SettingsPane) Exited() bool  { return false }
func (s *SettingsPane) OnExit(func()) {}

// OpenSettingsPage opens Settings at page, or focuses and updates the single
// existing Settings pane when one is already open.
func (w *Workspace) OpenSettingsPage(page string) {
	for i, t := range w.Tabs {
		for _, n := range t.Leaves() {
			if sp, ok := n.Leaf.(*SettingsPane); ok {
				if page != "" {
					sp.Page = page
				}
				t.Focused = n
				w.Activate(i)
				return
			}
		}
	}
	t := NewTabWith(NewSettingsPane(w, page))
	t.Space = w.spaceForTab(w.curSpaceKey(), t)
	w.Tabs = append(w.Tabs, t)
	w.Activate(len(w.Tabs) - 1)
	if w.invalidate != nil {
		w.invalidate()
	}
}

// widgetMatch is Warp's settings search: every whitespace-separated word
// of the query must appear (case-insensitive substring) in the widget's
// terms.
func widgetMatch(terms, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	t := strings.ToLower(terms)
	for _, word := range strings.Fields(q) {
		if !strings.Contains(t, word) {
			return false
		}
	}
	return true
}

func (s *SettingsPane) View(c *ui.Context) ui.Element {
	t := c.Theme()
	v := settings.Current().Values()
	page := s.Page
	return ui.Row(c).FillHeight().FillWidth().Children(func() {
		// Nav rail: search box + pages; a non-matching page drops out of
		// the nav (Warp's filtered_pages behavior).
		ui.Column(c).Width(220).FillHeight().Background(theme.SidebarBg(t)).
			BorderEndWidth(1).BorderColor(theme.ChromeDivider(t)).
			Padding(14, 10).Gap(2).ClipY().Children(func() {
			ui.Box(c).Height(34).Children(func() {
				ui.TextInput(c, &s.query).Fill().Placeholder(i18n.T("gotta.settings.search")).
					Radius(7).Background(theme.InputBg(t)).Border(1, theme.CardBorder(t))
			})
			ui.Box(c).Height(10)
			for _, pg := range settingPages {
				if s.query != "" && !s.pageMatches(pg, v) {
					continue
				}
				it := pg
				row := ui.Row(c).Height(34).FillWidth().Padding(0, 12).AlignItems(ui.Center).Radius(7)
				if pg == page {
					row = row.Background(theme.PillActive(t))
				} else if row.Hovered() {
					row = row.Background(theme.PillHover(t))
				}
				row.Children(func() {
					weight := 400
					col := t.TextMuted
					if pg == page {
						weight = 500
						col = t.Text
					}
					ui.Text(c, pageLabel(pg)).FontSize(fonts.Scale(fonts.SizeBody)).FontWeight(weight).TextColor(col)
				}).Cursor(ui.CursorPointer).HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown {
						s.Page = it
						return true
					}
					return false
				})
			}
		})
		ui.Scroll(c).Grow(1).FillHeight().Children(func() {
			ui.Column(c).FillWidth().Padding(20, 28).Children(func() {
				s.renderPage(c, t, v)
			})
		})
	})
}

// pageLabel is the nav/title label of a settings page.
func pageLabel(pg string) string {
	switch pg {
	case "Appearance":
		return i18n.T("gotta.nav.appearance")
	case "Features":
		return i18n.T("gotta.nav.features")
	case "Keyboard shortcuts":
		return i18n.T("gotta.nav.keyboard")
	case "Editor":
		return i18n.T("gotta.nav.editor")
	case "About":
		return i18n.T("gotta.nav.about")
	}
	return pg
}

// pageMatches reports whether any widget on the page survives the query.
func (s *SettingsPane) pageMatches(pg string, v settings.Values) bool {
	for _, wgt := range s.widgets(pg, v) {
		if widgetMatch(wgt.terms, s.query) {
			return true
		}
	}
	return false
}

// editorWidgets is the Editor page (Warp's code.editor.* settings that
// apply here: app/src/settings/code.rs).
func (s *SettingsPane) editorWidgets(v settings.Values) []widget {
	return []widget{{
		terms:  "editor code project explorer hidden files file sizes",
		header: i18n.T("settings.appearance.tools_panel.project_explorer"),
		render: func(c *ui.Context) {
			s.toggleRow(c, i18n.T("settings.editor.show_hidden_files"), &v, func(vv *settings.Values, b bool) { vv.EditorShowHiddenFiles = b }, v.EditorShowHiddenFiles)
			s.toggleRow(c, i18n.T("gotta.editor.show_file_sizes"), &v, func(vv *settings.Values, b bool) { vv.EditorShowFileSizes = b }, v.EditorShowFileSizes)
		},
	}, {
		terms:  "editor code text font family size line height tab size soft wrap line numbers 编辑器字体",
		header: i18n.T("gotta.nav.editor"),
		render: func(c *ui.Context) {
			t := c.Theme()
			s.ensureFontsListed()
			ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("gotta.editor.font")).FontSize(fonts.Scale(fonts.SizeBody))
				followLabel := i18n.T("gotta.editor.font_follow_terminal")
				fam := v.EditorFontName
				if fam == "" {
					fam = followLabel
				}
				opts := append([]string{followLabel}, fonts.Choices()...)
				ui.Combobox(c, &fam, opts).Width(300)
				next := fam
				if next == followLabel {
					next = ""
				}
				if next != v.EditorFontName {
					settings.Current().Set(func(vv *settings.Values) { vv.EditorFontName = next })
				}
			})
			ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("gotta.editor.font_size")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(t.TextMuted)
				ui.NumberInput(c, &s.edFontBuf, fonts.MinEditorSize, fonts.MaxEditorSize, 1).OnChange(func() {
					settings.Current().Set(func(vv *settings.Values) { vv.EditorFontSize = float32(s.edFontBuf) })
				})
			})
			ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("gotta.editor.line_height")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(t.TextMuted)
				ui.NumberInput(c, &s.edLineBuf, fonts.MinLineHeight, fonts.MaxLineHeight, 0.05).OnChange(func() {
					settings.Current().Set(func(vv *settings.Values) { vv.EditorLineHeight = float32(s.edLineBuf) })
				})
			})
			ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("gotta.editor.tab_size_label")).FontSize(fonts.Scale(fonts.SizeBody))
				n := float64(v.EditorTabSize)
				ui.Slider(c, &n, 2, 8).OnChange(func() {
					settings.Current().Set(func(vv *settings.Values) { vv.EditorTabSize = int(n + 0.5) })
				}).Width(160)
				ui.Text(c, fmt.Sprintf("%d", int(n+0.5))).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
			})
			s.toggleRow(c, i18n.T("gotta.editor.soft_wrap"), &v, func(vv *settings.Values, b bool) { vv.EditorSoftWrap = b }, v.EditorSoftWrap)
			s.toggleRow(c, i18n.T("settings.editor.line_numbers"), &v, func(vv *settings.Values, b bool) { vv.EditorLineNumbers = b }, v.EditorLineNumbers)
		},
	}}
}

// widget is one searchable unit of a page (a category in Warp's
// categorized pages).
type widget struct {
	terms  string
	header string
	render func(c *ui.Context)
}

// widgets returns the page's widget list.
func (s *SettingsPane) widgets(pg string, v settings.Values) []widget {
	switch pg {
	case "Appearance":
		return s.appearanceWidgets(v)
	case "Features":
		return s.featuresWidgets(v)
	case "Keyboard shortcuts":
		return []widget{s.keysWidget(v)}
	case "Editor":
		return s.editorWidgets(v)
	case "About":
		return []widget{s.aboutWidget(v)}
	}
	return nil
}

func (s *SettingsPane) renderPage(c *ui.Context, t *ui.Theme, v settings.Values) {
	if s.Page != "Keyboard shortcuts" {
		s.capturing, s.conflict = "", "" // leaving the page drops a capture
	}
	ui.Text(c, pageLabel(s.Page)).FontSize(fonts.Scale(fonts.SizeTitle)).Bold().Padding(0, 0, 14, 0)
	any := false
	for _, wgt := range s.widgets(s.Page, v) {
		if !widgetMatch(wgt.terms, s.query) {
			continue
		}
		any = true
		ui.Column(c).FillWidth().Margin(0, 0, 12, 0).Padding(14, 18).
			Radius(10).Background(t.Surface).Border(1, theme.CardBorder(t)).Children(func() {
			if wgt.header != "" {
				ui.Text(c, wgt.header).FontSize(fonts.Scale(fonts.SizeSubtitle)).Bold().Padding(0, 0, 8, 0)
			}
			wgt.render(c)
		})
	}
	if !any {
		ui.Text(c, i18n.T("gotta.settings.no_match", s.query)).TextColor(t.TextMuted)
	}
}

func (s *SettingsPane) appearanceWidgets(v settings.Values) []widget {
	return []widget{
		{terms: "appearance themes theme picker colors light dark", header: i18n.T("settings.appearance.category.themes"), render: s.themesSection},
		{terms: "appearance text terminal ui font family size line height zoom scale 界面字体 终端字体", header: i18n.T("settings.appearance.category.text"), render: s.textSection},
		{terms: "appearance panes dim inactive divider color width thickness 分隔线", header: i18n.T("settings.appearance.category.panes"), render: s.panesSection},
		{terms: "appearance cursor blink", header: i18n.T("settings.appearance.category.cursor"), render: func(c *ui.Context) {
			s.toggleRow(c, i18n.T("settings.appearance.cursor.blinking"), &v, func(vv *settings.Values, b bool) { vv.CursorBlink = b }, v.CursorBlink)
		}},
		{terms: "window opacity transparency 窗口不透明度 blur radius acrylic mica", header: i18n.T("settings.appearance.category.window"), render: s.windowSection},
		{terms: "appearance language display 界面语言", header: i18n.T("settings.appearance.category.language"), render: func(c *ui.Context) {
			ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("settings.appearance.language.display")).FontSize(fonts.Scale(fonts.SizeBody))
				opts := []string{"system", "en", "zh-CN"}
				labels := map[string]string{
					"system": i18n.T("gotta.language.system"),
					"en":     "English",
					"zh-CN":  "简体中文",
				}
				cur := v.Language
				sel := labels[cur]
				if sel == "" {
					sel = labels["system"]
				}
				pick := []string{labels["system"], labels["en"], labels["zh-CN"]}
				ui.Select(c, &sel, pick).OnChange(func() {
					for _, o := range opts {
						if labels[o] == sel {
							settings.Current().Set(func(v *settings.Values) { v.Language = o })
						}
					}
				})
			})
		}},
	}
}

// themesSection renders the current-theme card, the picker grid and the
// OS-sync pickers.
func (s *SettingsPane) themesSection(c *ui.Context) {
	t := c.Theme()
	v := settings.Current().Values()
	wt := theme.Find(s.W.CurrentTheme().Name)
	all := theme.All()
	// Picker grid: preview cards with bg (solid or gradient), accent swatch
	// and sample text, as Warp's theme cards.
	const cols = 4
	for row := 0; row*cols < len(all); row++ {
		ui.Row(c).Gap(10).Padding(4, 0).Children(func() {
			for i := 0; i < cols; i++ {
				idx := row*cols + i
				if idx >= len(all) {
					ui.Spacer(c).Width(136)
					continue
				}
				w := all[idx]
				w2 := w
				card := ui.Column(c).Width(136).Height(92).Radius(6).Clip().Border(1, t.Border)
				if w.Name == func() string {
					if wt != nil {
						return wt.Name
					}
					return ""
				}() {
					card = card.BorderColor(t.Accent).BorderWidth(2)
				}
				card.Children(func() {
					// preview: bg fill, accent swatch, sample "Aa"
					pv := ui.Box(c).Height(60).FillWidth()
					if w.Background.IsGradient {
						pv = pv.LinearGradient(w.Background.Gradient())
					} else {
						pv = pv.Background(w.Background.From)
					}
					pv.Children(func() {
						// Thumbnails, not the full backdrops: decoding
						// fifteen 1080p JPEGs here cost the first frame
						// half a second. A nil preview means "still
						// building" — repaint until it lands.
						if img, settled := theme.Preview(w.Image); img != nil {
							ui.Image(c, img).Fill().Fit(ui.Cover).Opacity(float32(w.ImageOpacity) / 100)
						} else if !settled {
							c.After(80 * time.Millisecond)
						}
						ui.Box(c).Absolute().Right(6).Top(6).Size(12, 12).Radius(3).Background(w.Accent.From)
						ui.Text(c, "Aa").Absolute().Left(8).Top(28).TextColor(w.Foreground).FontSize(fonts.Scale(fonts.SizeSubtitle))
					})
					ui.Box(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Text(c, w.Name).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().MaxWidth(124)
					})
				})
				card.Cursor(ui.CursorPointer).HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind == ui.InputPointerDown {
						settings.Current().Set(func(v *settings.Values) {
							v.Theme = w2.Name
							v.SyncWithOS = false
						})
						return true
					}
					return false
				})
			}
		})
	}
	ui.Row(c).Gap(8).Padding(10, 0, 2, 0).AlignItems(ui.Center).Children(func() {
		b := v.SyncWithOS
		ui.Checkbox(c, &b, i18n.T("settings.appearance.theme.sync_with_os")).OnChange(func() {
			settings.Current().Set(func(vv *settings.Values) { vv.SyncWithOS = b })
		})
	})
	ui.Row(c).Gap(8).Padding(2, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("gotta.theme.light")+":").FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
		sel := v.SelectedLightTheme
		ui.Select(c, &sel, themeNames(true))
		if sel != v.SelectedLightTheme {
			settings.Current().Set(func(v *settings.Values) { v.SelectedLightTheme = sel })
		}
		ui.Text(c, i18n.T("gotta.theme.dark")+":").FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
		sel2 := v.SelectedDarkTheme
		ui.Select(c, &sel2, themeNames(false))
		if sel2 != v.SelectedDarkTheme {
			settings.Current().Set(func(v *settings.Values) { v.SelectedDarkTheme = sel2 })
		}
	})
}

func themeNames(light bool) []string {
	var out []string
	for _, w := range theme.All() {
		if w.DarkDetails != light {
			out = append(out, w.Name)
		}
	}
	return out
}

// panesSection draws the pane look: dimming, and the split divider's
// color and width. The color is a hex string — empty follows the theme's
// border — and a half-typed one stays in the field without being stored.
func (s *SettingsPane) panesSection(c *ui.Context) {
	t := c.Theme()
	v := settings.Current().Values()
	s.toggleRow(c, i18n.T("settings.appearance.panes.dim_inactive"), &v,
		func(vv *settings.Values, b bool) { vv.DimInactivePanes = b }, v.DimInactivePanes)
	// The swatch shows the line the split draws: the theme's default when
	// the setting is empty. While the picker is open it belongs to the
	// picker; closing it resyncs to what the setting now says.
	if !s.divOpen {
		if s.W != nil {
			s.divColor = s.W.CurrentTheme().DividerColor
		} else {
			s.divColor = t.Border
		}
	}
	ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("settings.appearance.panes.divider_color")).FontSize(fonts.Scale(fonts.SizeBody))
		sw := ui.Box(c).Width(22).Height(22).Radius(5).Border(1, t.Border).
			Background(s.divColor).Cursor(ui.CursorPointer).
			Tooltip(i18n.T("settings.appearance.panes.divider_color_hint"))
		sw.OnClick(func() { s.divOpen = !s.divOpen })
		ui.Popover(c, sw, &s.divOpen, func() {
			before := s.divColor
			ui.ColorPicker(c, &s.divColor)
			if s.divColor != before {
				settings.Current().Set(func(vv *settings.Values) {
					vv.PaneDividerColor = theme.HexOf(s.divColor)
				})
			}
		})
		ui.Text(c, theme.HexOf(s.divColor)).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
		if v.PaneDividerColor != "" {
			if ui.Button(c, i18n.T("settings.appearance.panes.divider_follow_theme")).Clicked() {
				settings.Current().Set(func(vv *settings.Values) { vv.PaneDividerColor = "" })
			}
		}
	})
	ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("settings.appearance.panes.divider_width")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(t.TextMuted)
		ui.NumberInput(c, &s.divWidBuf, 1, 8, 1).OnChange(func() {
			settings.Current().Set(func(v *settings.Values) { v.PaneDividerWidth = float32(s.divWidBuf) })
		})
	})
}

func (s *SettingsPane) ensureFontsListed() {
	if !fonts.Ready() {
		// The system's fonts come from a background listing: repaint once
		// it lands so the picker fills without a restart.
		go func() {
			<-fonts.Listed()
			if s.W.invalidate != nil {
				s.W.invalidate()
			}
		}()
	}
}

func (s *SettingsPane) textSection(c *ui.Context) {
	t := c.Theme()
	v := settings.Current().Values()
	s.ensureFontsListed()
	// The picker lists every family the machine has, so it gets a row of
	// its own; size and line height share the next.
	ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("settings.appearance.text.terminal_font")).FontSize(fonts.Scale(fonts.SizeBody))
		fam := fontChoice(v.FontName)
		ui.Combobox(c, &fam, fonts.Choices()).Width(300)
		if fam != fonts.MonoFamily(v.FontName) {
			settings.Current().Set(func(v *settings.Values) { v.FontName = fam })
		}
	})
	ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("settings.appearance.text.font_size")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(t.TextMuted)
		ui.NumberInput(c, &s.fontBuf, fonts.MinTerminalSize, fonts.MaxTerminalSize, 1).OnChange(func() {
			settings.Current().Set(func(v *settings.Values) { v.FontSize = float32(s.fontBuf) })
		})
	})
	ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("settings.appearance.text.line_height")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(t.TextMuted)
		ui.NumberInput(c, &s.lineBuf, fonts.MinLineHeight, fonts.MaxLineHeight, 0.1).OnChange(func() {
			settings.Current().Set(func(v *settings.Values) { v.LineHeight = float32(s.lineBuf) })
		})
	})
	ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("settings.appearance.text.ui_font")).FontSize(fonts.Scale(fonts.SizeBody))
		sysLabel := i18n.T("settings.appearance.text.ui_font_system")
		uiFam := v.UIFontName
		if uiFam == "" {
			uiFam = sysLabel
		}
		ui.Combobox(c, &uiFam, fonts.UIChoices(sysLabel)).Width(300)
		next := uiFam
		if next == sysLabel {
			next = ""
		}
		if next != v.UIFontName {
			settings.Current().Set(func(vv *settings.Values) { vv.UIFontName = next })
		}
	})
	// The UI's own text has one scale, separate from the terminal font:
	// bigger labels, menus and dialogs without bigger shell glyphs.
	ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("settings.appearance.text.ui_scale")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(t.TextMuted)
		ui.NumberInput(c, &s.uiBuf, fonts.MinUITextScale, fonts.MaxUITextScale, 0.02).OnChange(func() {
			settings.Current().Set(func(v *settings.Values) { v.UITextScale = float32(s.uiBuf) })
		})
		ui.Text(c, i18n.T("settings.appearance.text.ui_scale_hint")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
	})
	// A browser-style zoom scales everything on screen, terminal grid
	// included. The text-only scale above stays independent of it.
	ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("settings.appearance.text.ui_zoom")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(t.TextMuted)
		ui.NumberInput(c, &s.zoomBuf, fonts.MinUIZoom, fonts.MaxUIZoom, 0.05).OnChange(func() {
			settings.Current().Set(func(v *settings.Values) { v.UIZoom = float32(s.zoomBuf) })
		})
		ui.Text(c, i18n.T("settings.appearance.text.ui_zoom_hint")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
	})
	// Preview in the chosen font: a proportional one makes the digits and
	// the box-drawing columns drift, which is what the sample shows.
	ui.Row(c).Gap(8).Padding(4, 0, 2, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "0123456789  go build ./...  ←→↑↓  ├─┼─┤").Font(fonts.MonoStack(v.FontName)).FontSize(v.FontSize).TextColor(t.TextMuted).SingleLine()
	})
}

// fontChoice is the family a picker shows for the stored setting: an
// empty one means the bundled font, which the picker lists by name.
func fontChoice(name string) string {
	return fonts.MonoFamily(name)
}

// windowSection renders Warp's window opacity and blur sliders; the
// settings apply through Window.SetOpacity / SetVibrancy on each window.
func (s *SettingsPane) windowSection(c *ui.Context) {
	t := c.Theme()
	v := settings.Current().Values()
	ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("settings.appearance.window.opacity")).FontSize(fonts.Scale(fonts.SizeBody))
		op := float64(v.WindowOpacity)
		ui.Slider(c, &op, 20, 100).OnChange(func() {
			settings.Current().Set(func(v *settings.Values) { v.WindowOpacity = float32(op) })
		})
		ui.Text(c, fmt.Sprintf("%.0f%%", op)).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
	})
	ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
		// The material is on or off: MyGo has one backdrop (acrylic), so
		// a 0-100 slider would promise a strength it cannot give.
		blur := v.WindowBlur > 0
		ui.Checkbox(c, &blur, i18n.T("settings.appearance.window.backdrop")).OnChange(func() {
			settings.Current().Set(func(v *settings.Values) {
				if blur {
					v.WindowBlur = 100
				} else {
					v.WindowBlur = 0
				}
			})
		})
	})
}

func (s *SettingsPane) featuresWidgets(v settings.Values) []widget {
	return []widget{
		{terms: "features general session startup restore warn quit update 自动检查更新", header: i18n.T("settings.features.category.general"), render: func(c *ui.Context) {
			s.toggleRow(c, i18n.T("settings.features.session.restore"), &v, func(vv *settings.Values, b bool) { vv.RestoreSession = b }, v.RestoreSession)
			s.toggleRow(c, i18n.T("settings.features.quit_warning"), &v, func(vv *settings.Values, b bool) { vv.ConfirmQuit = b }, v.ConfirmQuit)
			s.toggleRow(c, i18n.T("gotta.update.auto_check"), &v, func(vv *settings.Values, b bool) { vv.AutoCheckUpdates = b }, v.AutoCheckUpdates)
		}},
		{terms: "features session confirm close running command", header: i18n.T("settings.features.category.session"), render: func(c *ui.Context) {
			s.toggleRow(c, i18n.T("gotta.features.confirm_close_running"), &v, func(vv *settings.Values, b bool) { vv.ConfirmCloseSession = b }, v.ConfirmCloseSession)
		}},
		{terms: "features terminal copy on select audible bell", header: i18n.T("settings.features.category.terminal"), render: func(c *ui.Context) {
			s.toggleRow(c, i18n.T("settings.features.copy_on_select"), &v, func(vv *settings.Values, b bool) { vv.CopyOnSelect = b }, v.CopyOnSelect)
			s.toggleRow(c, i18n.T("settings.features.bell.audible"), &v, func(vv *settings.Values, b bool) { vv.AudibleBell = b }, v.AudibleBell)
		}},
		{terms: "features multiplexer mux tmux zellij outline 多路复用", header: i18n.T("gotta.features.category.mux"), render: func(c *ui.Context) {
			s.toggleRow(c, i18n.T("gotta.features.mux_tmux"), &v, func(vv *settings.Values, b bool) { vv.MuxTmux = b }, v.MuxTmux)
			s.toggleRow(c, i18n.T("gotta.features.mux_zellij"), &v, func(vv *settings.Values, b bool) { vv.MuxZellij = b }, v.MuxZellij)
		}},
		s.daemonAndSkillsWidget(v),
	}
}

func (s *SettingsPane) daemonAndSkillsWidget(v settings.Values) widget {
	return widget{
		terms:  "daemon persistent background osc 7577 resume remote ssh cli agent skill setup claude codex gemini opencode pi 持久化 守护 技能",
		header: i18n.T("gotta.features.category.daemon"),
		render: func(c *ui.Context) {
			t := c.Theme()
			s.toggleRow(c, i18n.T("gotta.features.daemon_enabled"), &v, func(vv *settings.Values, b bool) { vv.DaemonEnabled = b }, v.DaemonEnabled)
			s.toggleRow(c, i18n.T("gotta.features.daemon_auto_resume"), &v, func(vv *settings.Values, b bool) { vv.DaemonAutoResume = b }, v.DaemonAutoResume)
			s.toggleRow(c, i18n.T("gotta.features.daemon_remote_deploy"), &v, func(vv *settings.Values, b bool) { vv.RemoteDaemonAutoDeploy = b }, v.RemoteDaemonAutoDeploy)

			localUp, bgCount, remoteHosts, resumeCount := s.W.daemonStats()
			statLine := i18n.T("gotta.daemon.status_offline")
			if localUp {
				dm := s.W.daemonMgrFor()
				snap := dm.snaps["local"]
				statLine = i18n.T("gotta.daemon.status_running", snap.Info.PID, bgCount, remoteHosts, resumeCount)
			}
			ui.Row(c).FillWidth().Padding(6, 0).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, statLine).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).Grow(1)
				if ui.Button(c, i18n.T("gotta.skill.setup_btn")).Clicked() {
					s.W.RunSkillSetup(nil)
				}
			})
			dm := s.W.daemonMgrFor()
			for _, st := range dm.skills {
				tag := i18n.T("gotta.skill.missing")
				col := t.TextMuted
				if st.Current {
					tag = i18n.T("gotta.skill.installed")
					col = t.Success
				} else if st.Installed {
					tag = i18n.T("gotta.skill.outdated")
					col = t.Warning
				}
				ui.Row(c).FillWidth().Padding(2, 0).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, st.Name).Width(130).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Text)
					ui.Text(c, tag).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(col).Width(72)
					ui.Text(c, st.Path).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).SingleLine().Ellipsis("…").Grow(1)
				})
			}
		},
	}
}

// toggleRow renders one labeled checkbox bound to a settings field.
func (s *SettingsPane) toggleRow(c *ui.Context, label string, _ *settings.Values, set func(*settings.Values, bool), cur bool) {
	b := cur
	ui.Checkbox(c, &b, label).OnChange(func() {
		settings.Current().Set(func(v *settings.Values) { set(v, b) })
	})
}

// --- Keyboard shortcuts page -------------------------------------------------

// keysQuery filters the rows of the keyboard page (the settings search
// filters which widgets show; this box filters binding rows inside the
// page, as Warp's keyboard-shortcuts page does).
var keysQuery string

// SetKeysQuery sets the keys-page row filter (scene hook).
func SetKeysQuery(q string) { keysQuery = q }

func (s *SettingsPane) keysWidget(v settings.Values) widget {
	return widget{
		terms:  "keyboard shortcuts keybindings keymap keys edit reset general tabs panes editor terminal window 分组",
		header: "",
		render: func(c *ui.Context) {
			t := c.Theme()
			ui.Row(c).Gap(8).Padding(0, 0, 6, 0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("settings.keybindings.search_placeholder")).FontSize(fonts.Scale(fonts.SizeBody))
				ui.TextInput(c, &keysQuery)
			})
			q := strings.ToLower(keysQuery)
			vv := settings.Current().Values()
			// The list sections by surface — an editor key, a terminal
			// key and a tab key read differently, and the section header
			// is where a person looks first. A group the filter empties
			// drops out whole.
			for _, g := range keymap.Groups {
				var rows []keymap.Binding
				for _, b := range keymap.Defaults {
					if b.Group != g {
						continue
					}
					if q != "" && !strings.Contains(strings.ToLower(b.Desc+" "+b.Action), q) {
						continue
					}
					rows = append(rows, b)
				}
				if len(rows) == 0 {
					continue
				}
				ui.Text(c, i18n.T("gotta.keybindings.group."+g)).FontSize(fonts.Scale(fonts.SizeBody)).Bold().
					Padding(10, 0, 4, 0)
				for _, b := range rows {
					s.keysRow(c, t, vv, b)
				}
			}
			if s.conflict != "" {
				ui.Text(c, s.conflict).TextColor(t.Danger).FontSize(fonts.Scale(fonts.SizeItem)).Padding(6, 0)
			}
			// capture the next keypress for the editing action
			if s.capturing != "" {
				s.captureKeys(c)
			}
		},
	}
}

// keysRow is one binding of the keys page: its label, its live chord and
// the Edit/Reset links.
func (s *SettingsPane) keysRow(c *ui.Context, t *ui.Theme, vv settings.Values, b keymap.Binding) {
	ui.Row(c).Height(32).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, b.Label()).FontSize(fonts.Scale(fonts.SizeItem)).Grow(1).SingleLine()
		cur := s.W.EffectiveChord(b.Action)
		if s.capturing == b.Action {
			ui.Text(c, i18n.T("settings.features.keys.press_shortcut")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Accent)
		} else {
			ui.Text(c, cur).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
		}
		row := ui.Row(c).Children(func() {
			ui.Text(c, i18n.T("gotta.keybindings.edit")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Accent)
		})
		row.Cursor(ui.CursorPointer).HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown {
				s.capturing, s.conflict = b.Action, ""
				return true
			}
			return false
		})
		if _, ok := vv.KeyOverrides[b.Action]; ok {
			r2 := ui.Row(c).Children(func() {
				ui.Text(c, i18n.T("common.reset")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
			})
			r2.Cursor(ui.CursorPointer).HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputPointerDown {
					settings.Current().Set(func(v *settings.Values) { delete(v.KeyOverrides, b.Action) })
					return true
				}
				return false
			})
		}
	})
}

// captureKeys binds the next chord pressed to the action being edited:
// a layer over the page holds the keyboard while it shows. Key events
// only reach the focused element, so the layer takes the focus — an
// element that never did received nothing.
func (s *SettingsPane) captureKeys(c *ui.Context) {
	ui.Box(c).Fill().Focusable().Focus().HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputKeyDown {
			return false
		}
		if ev.Key == ui.KeyEscape && ev.Mods == 0 {
			s.capturing, s.conflict = "", ""
			return true
		}
		chord := chordOf(ev)
		if chord == "" {
			return true
		}
		action := s.capturing
		s.capturing = ""
		s.conflict = ""
		// Conflict warning, as Warp's editor shows: the chord already
		// bound elsewhere still saves but warns.
		for _, b := range keymap.Defaults {
			if b.Action != action && strings.EqualFold(chord, effectiveChord(b.Action)) {
				s.conflict = i18n.T("gotta.keybindings.conflict", chord, b.Label())
				break
			}
		}
		settings.Current().Set(func(v *settings.Values) {
			v.KeyOverrides[action] = chord
		})
		return true
	})
}

func chordOf(ev ui.InputEvent) string {
	var parts []string
	if ev.Mods&ui.Ctrl != 0 {
		parts = append(parts, "Ctrl")
	}
	if ev.Mods&ui.Alt != 0 {
		parts = append(parts, "Alt")
	}
	if ev.Mods&ui.Shift != 0 {
		parts = append(parts, "Shift")
	}
	name := keyName(ev.Key)
	if name == "" {
		return ""
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "+") + "+" + name
}

// effectiveChord resolves an action's live chord for the keys page.
func effectiveChord(action string) string {
	v := settings.Current().Values()
	if c, ok := v.KeyOverrides[action]; ok {
		return c
	}
	for _, b := range keymap.Defaults {
		if b.Action == action {
			return b.Win
		}
	}
	return ""
}

func keyName(k ui.Key) string {
	switch {
	case k >= ui.KeyA && k <= ui.KeyZ:
		return string(rune('A' + int(k-ui.KeyA)))
	case k >= ui.Key0 && k <= ui.Key9:
		return string(rune('0' + int(k-ui.Key0)))
	}
	for name, kk := range map[string]ui.Key{
		"PageUp": ui.KeyPageUp, "PageDown": ui.KeyPageDown,
		"Enter": ui.KeyEnter, "Tab": ui.KeyTab, "Escape": ui.KeyEscape,
		"Left": ui.KeyLeft, "Right": ui.KeyRight, "Up": ui.KeyUp, "Down": ui.KeyDown,
		",": ui.KeyComma, ".": ui.KeyPeriod, "-": ui.KeyMinus, "=": ui.KeyEqual,
		"[": ui.KeyBracketLeft, "]": ui.KeyBracketRight,
	} {
		if k == kk {
			return name
		}
	}
	return ""
}

// --- About -------------------------------------------------------------------

func (s *SettingsPane) aboutWidget(v settings.Values) widget {
	return widget{
		terms:  "about version credits licenses gotta updates 检查更新 自动更新",
		header: "",
		render: func(c *ui.Context) {
			t := c.Theme()
			ui.Text(c, "Gotta").FontSize(fonts.Scale(fonts.SizeDisplay)).Bold().Padding(0, 0, 4, 0)
			ui.Text(c, "Version "+config.CurrentVersion()).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted).Padding(0, 0, 12, 0)

			ui.Text(c, i18n.T("gotta.update.section")).FontSize(fonts.Scale(fonts.SizeSubtitle)).Bold().Padding(2, 0, 4, 0)
			s.toggleRow(c, i18n.T("gotta.update.auto_check"), &v, func(vv *settings.Values, b bool) { vv.AutoCheckUpdates = b }, v.AutoCheckUpdates)
			snap := updater.Default().Snapshot()
			inProgressOrAvail := s.W != nil && s.W.updateBadgeShown(snap)
			ui.Row(c).Gap(10).Padding(4, 0, 12, 0).AlignItems(ui.Center).Children(func() {
				btnLabel := i18n.T("gotta.update.check")
				if inProgressOrAvail {
					btnLabel = i18n.T("gotta.update.view_update")
				}
				if ui.Button(c, btnLabel).Clicked() && s.W != nil {
					if inProgressOrAvail {
						s.W.OpenUpdateDialog()
					} else {
						s.W.CheckForUpdates()
					}
				}
				if msg := aboutUpdateStatus(snap); msg != "" {
					ui.Text(c, msg).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
				}
			})

			for _, line := range []string{
				"A Windows terminal emulator built on Go and MyGo's native UI (MIT license).",
				"",
				"Credits and licenses:",
				"  • Windows Terminal — bundled ConPTY (Microsoft, MIT license)",
				"  • Hack typeface — bundled terminal font (MIT / Bitstream Vera license)",
				"  • Gotta Symbols — Cascadia Code subset + Nerd Fonts glyphs (SIL OFL 1.1 / MIT)",
				"  • MyGo — native UI framework (github.com/egoist/mygo, MIT license)",
				"  • Ghostty — libghostty-vt terminal emulation (MIT license)",
				"  • Lucide — UI icon set (ISC license)",
				"  • Simple Icons — file-type brand icons (CC0)",
			} {
				ui.Text(c, line).FontSize(fonts.Scale(fonts.SizeBody)).Padding(2, 0)
			}
		},
	}
}

func aboutUpdateStatus(snap updater.Snapshot) string {
	switch snap.Status {
	case updater.StatusChecking:
		return i18n.T("gotta.update.checking")
	case updater.StatusAvailable:
		if snap.Release != nil {
			return i18n.T("gotta.update.available_title", snap.Release.Version)
		}
	case updater.StatusDownloading:
		if snap.Release != nil {
			return i18n.T("gotta.update.downloading", snap.Release.Asset.Name)
		}
	case updater.StatusVerifying:
		return i18n.T("gotta.update.verifying")
	case updater.StatusApplying:
		return i18n.T("gotta.update.applying")
	case updater.StatusUpToDate:
		cur := snap.CurrentVersion
		if cur == "" {
			cur = config.CurrentVersion()
		}
		return i18n.T("gotta.update.up_to_date", cur)
	case updater.StatusError:
		return i18n.T("gotta.update.failed")
	}
	if !snap.LastCheck.IsZero() {
		return i18n.T("gotta.update.last_checked", snap.LastCheck.Local().Format("2006-01-02 15:04:05"))
	}
	return ""
}
