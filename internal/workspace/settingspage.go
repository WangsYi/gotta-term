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
var settingPages = []string{"Appearance", "Features", "Notifications", "Keyboard shortcuts", "Editor", "About"}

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
	{"Enable desktop notifications", "notifications desktop alert 桌面通知", func(v *settings.Values) bool { return v.Notifications.Enabled }, func(v *settings.Values, b bool) { v.Notifications.Enabled = b }},
	{"Notify on approval requests", "notifications approval permission 审批通知", func(v *settings.Values) bool { return v.Notifications.OnApproval }, func(v *settings.Values, b bool) { v.Notifications.OnApproval = b }},
	{"Notify when an agent finishes", "notifications turn done finished 完成通知", func(v *settings.Values) bool { return v.Notifications.OnTurnDone }, func(v *settings.Values, b bool) { v.Notifications.OnTurnDone = b }},
	{"Notify on errors", "notifications error failed 出错通知", func(v *settings.Values) bool { return v.Notifications.OnError }, func(v *settings.Values, b bool) { v.Notifications.OnError = b }},
	{"Play notification sound", "notifications sound audio 提示音", func(v *settings.Values) bool { return v.Notifications.Sound }, func(v *settings.Values, b bool) { v.Notifications.Sound = b }},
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
	keysQuery string
	keysGen   uint64
	fontBuf   float64
	lineBuf   float64
	edFontBuf float64
	edLineBuf float64
	uiBuf     float64
	zoomBuf   float64
	// themesHnd measures the themes grid container for responsive columns.
	themesHnd ui.Handle
	// divColor and divOpen are the divider color picker: the color the
	// split draws (the theme's default when the setting is empty) and
	// whether its popover is open. divWidBuf edits the thickness.
	divColor  ui.Color
	divOpen   bool
	divWidBuf float64
	// capturing is the action whose chord the next press binds,
	// wantCaptureFocus requests one-shot focus on the capture overlay, and
	// conflict is the warning a clashing chord leaves on the page.
	capturing        string
	wantCaptureFocus bool
	conflict         string
	mirrorBuf        string
}

// NewSettingsPane returns the leaf.
func NewSettingsPane(w *Workspace, page string) *SettingsPane {
	v := settings.Current().Values()
	return &SettingsPane{W: w, Page: canonicalSettingPage(page), keysGen: sceneKeysQueryGen, fontBuf: float64(v.FontSize),
		lineBuf: float64(v.LineHeight), edFontBuf: float64(v.EditorFontSize),
		edLineBuf: float64(v.EditorLineHeight), uiBuf: float64(v.UITextScale),
		zoomBuf: float64(v.UIZoom), divWidBuf: float64(v.PaneDividerWidth),
		mirrorBuf: v.UpdateMirror}
}

func canonicalSettingPage(page string) string {
	trimmed := strings.TrimSpace(page)
	if trimmed == "" {
		return settingPages[0]
	}
	for _, pg := range settingPages {
		if strings.EqualFold(pg, trimmed) {
			return pg
		}
	}
	return trimmed
}

// SetQuery sets the settings search text (tests and the scene hook).
func (s *SettingsPane) SetQuery(q string) { s.query = q }

// Query returns the current filter text.
func (s *SettingsPane) Query() string { return s.query }

// SetKeysQuery sets this pane's keyboard shortcuts filter text.
func (s *SettingsPane) SetKeysQuery(q string) { s.keysQuery = q }

// KeysQuery returns this pane's keyboard shortcuts filter text.
func (s *SettingsPane) KeysQuery() string { return s.keysQuery }

func (s *SettingsPane) Title() string { return i18n.T("gotta.settings.tab_title") }
func (s *SettingsPane) CWD() string   { return "" }
func (s *SettingsPane) Close()        {}
func (s *SettingsPane) Exited() bool  { return false }
func (s *SettingsPane) OnExit(func()) {}

// OpenSettingsPage opens Settings at page, or focuses and updates the single
// existing Settings pane when one is already open.
func (w *Workspace) OpenSettingsPage(page string) {
	canon := canonicalSettingPage(page)
	for i, t := range w.Tabs {
		for _, n := range t.Leaves() {
			if sp, ok := n.Leaf.(*SettingsPane); ok {
				if page != "" {
					sp.Page = canon
				}
				t.Focused = n
				w.Activate(i)
				return
			}
		}
	}
	t := NewTabWith(NewSettingsPane(w, canon))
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
	if s.keysGen != sceneKeysQueryGen {
		s.keysGen = sceneKeysQueryGen
		s.keysQuery = sceneKeysQueryVal
	}
	el := ui.Row(c).FillHeight().FillWidth().Children(func() {
		// Nav rail: search box + pages; a non-matching page drops out of
		// the nav (Warp's filtered_pages behavior).
		ui.Column(c).Width(220).Shrink(0).FillHeight().Background(theme.SidebarBg(t)).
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
		ui.Scroll(c).Grow(1).Shrink(1).MinWidth(0).FillHeight().Children(func() {
			ui.Column(c).FillWidth().Padding(20, 28).Children(func() {
				s.renderPage(c, t, v)
			})
		})
	})

	// Render key capture inside a window-level Overlay (never at bottom of scroll).
	if s.capturing != "" && s.Page == "Keyboard shortcuts" {
		s.captureKeysOverlay(c, t)
	}
	return el
}

// pageLabel is the nav/title label of a settings page.
func pageLabel(pg string) string {
	switch pg {
	case "Appearance":
		return i18n.T("gotta.nav.appearance")
	case "Features":
		return i18n.T("gotta.nav.features")
	case "Notifications":
		return i18n.T("gotta.settings.page_notifications")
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

// notificationsWidgets configures OS desktop notifications for agent events.
func (s *SettingsPane) notificationsWidgets(v settings.Values) []widget {
	n := v.Notifications
	return []widget{{
		terms:  "notifications desktop alert approval done error sound 通知 审批 完成 出错 提示音",
		header: i18n.T("gotta.settings.page_notifications"),
		render: func(c *ui.Context) {
			s.toggleRow(c, i18n.T("gotta.settings.notify_enable"), &v, func(vv *settings.Values, b bool) { vv.Notifications.Enabled = b }, n.Enabled)
			s.toggleRow(c, i18n.T("gotta.settings.notify_approval"), &v, func(vv *settings.Values, b bool) { vv.Notifications.OnApproval = b }, n.OnApproval)
			s.toggleRow(c, i18n.T("gotta.settings.notify_done"), &v, func(vv *settings.Values, b bool) { vv.Notifications.OnTurnDone = b }, n.OnTurnDone)
			s.toggleRow(c, i18n.T("gotta.settings.notify_error"), &v, func(vv *settings.Values, b bool) { vv.Notifications.OnError = b }, n.OnError)
			s.toggleRow(c, i18n.T("gotta.settings.notify_sound"), &v, func(vv *settings.Values, b bool) { vv.Notifications.Sound = b }, n.Sound)
		},
	}}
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
				ui.Combobox(c, &fam, opts).Width(300).OnChange(func() {
					next := fam
					if next == followLabel {
						next = ""
					}
					settings.Current().Set(func(vv *settings.Values) { vv.EditorFontName = next })
				})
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
	case "Notifications":
		return s.notificationsWidgets(v)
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
		s.capturing, s.conflict, s.wantCaptureFocus = "", "", false // leaving the page drops a capture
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

// themesSection renders all built-in themes in a responsive equal-width grid
// (no Spacer crushing trailing cards into slivers) and the OS-sync pickers.
func (s *SettingsPane) themesSection(c *ui.Context) {
	t := c.Theme()
	v := settings.Current().Values()
	wt := theme.Find(s.W.CurrentTheme().Name)
	activeName := ""
	if wt != nil {
		activeName = wt.Name
	}
	all := theme.All()

	const gap = float32(10)
	const cardMinW = float32(126)
	grid := ui.Column(c).FillWidth().Gap(gap).Bind(&s.themesHnd)
	avail := s.themesHnd.Bounds(c).W
	cols := 4
	if avail > 0 {
		cols = int((avail + gap) / (cardMinW + gap))
		if cols < 2 {
			cols = 2
		}
		if cols > 5 {
			cols = 5
		}
	}

	grid.Children(func() {
		for row := 0; row*cols < len(all); row++ {
			ui.Row(c).FillWidth().Gap(gap).Children(func() {
				for i := 0; i < cols; i++ {
					idx := row*cols + i
					if idx >= len(all) {
						// Plain Grow(1) Box (NOT ui.Spacer) keeps columns equal width without crushing real cards.
						ui.Box(c).Grow(1).Shrink(1).MinWidth(0).Height(92)
						continue
					}
					w := all[idx]
					w2 := w
					card := ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Height(92).Radius(6).Clip().Border(1, t.Border)
					if w.Name == activeName {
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
						ui.Box(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Padding(0, 4).Children(func() {
							ui.Text(c, w.Name).FontSize(fonts.Scale(fonts.SizeCaption)).SingleLine().Ellipsis("…")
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
	})

	ui.Row(c).Gap(8).Padding(12, 0, 2, 0).AlignItems(ui.Center).Children(func() {
		b := v.SyncWithOS
		ui.Checkbox(c, &b, i18n.T("settings.appearance.theme.sync_with_os")).OnChange(func() {
			settings.Current().Set(func(vv *settings.Values) { vv.SyncWithOS = b })
		})
	})
	ui.Row(c).Gap(8).Padding(2, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("gotta.theme.light")+":").FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
		sel := v.SelectedLightTheme
		ui.Select(c, &sel, themeNames(true)).OnChange(func() {
			settings.Current().Set(func(v *settings.Values) { v.SelectedLightTheme = sel })
		})
		ui.Text(c, i18n.T("gotta.theme.dark")+":").FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
		sel2 := v.SelectedDarkTheme
		ui.Select(c, &sel2, themeNames(false)).OnChange(func() {
			settings.Current().Set(func(v *settings.Values) { v.SelectedDarkTheme = sel2 })
		})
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
// color and width.
func (s *SettingsPane) panesSection(c *ui.Context) {
	t := c.Theme()
	v := settings.Current().Values()
	s.toggleRow(c, i18n.T("settings.appearance.panes.dim_inactive"), &v,
		func(vv *settings.Values, b bool) { vv.DimInactivePanes = b }, v.DimInactivePanes)
	displayColor := s.divColor
	if !s.divOpen {
		if s.W != nil {
			displayColor = s.W.CurrentTheme().DividerColor
		} else {
			displayColor = t.Border
		}
	}
	ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("settings.appearance.panes.divider_color")).FontSize(fonts.Scale(fonts.SizeBody))
		sw := ui.Box(c).Width(22).Height(22).Radius(5).Border(1, t.Border).
			Background(displayColor).Cursor(ui.CursorPointer).
			Tooltip(i18n.T("settings.appearance.panes.divider_color_hint"))
		sw.OnClick(func() {
			if !s.divOpen {
				s.divColor = displayColor
			}
			s.divOpen = !s.divOpen
		})
		ui.Popover(c, sw, &s.divOpen, func() {
			ui.ColorPicker(c, &s.divColor).OnChange(func() {
				chosen := s.divColor
				settings.Current().Set(func(vv *settings.Values) {
					vv.PaneDividerColor = theme.HexOf(chosen)
				})
			})
		})
		ui.Text(c, theme.HexOf(displayColor)).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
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
			if s.W != nil && s.W.invalidate != nil {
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
		ui.Combobox(c, &fam, fonts.Choices()).Width(300).OnChange(func() {
			next := fam
			settings.Current().Set(func(v *settings.Values) { v.FontName = next })
		})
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
		ui.Combobox(c, &uiFam, fonts.UIChoices(sysLabel)).Width(300).OnChange(func() {
			next := uiFam
			if next == sysLabel {
				next = ""
			}
			settings.Current().Set(func(vv *settings.Values) { vv.UIFontName = next })
		})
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
		{terms: "features general session startup restore warn quit update channel beta stable 自动检查更新 测试版 渠道", header: i18n.T("settings.features.category.general"), render: func(c *ui.Context) {
			s.toggleRow(c, i18n.T("settings.features.session.restore"), &v, func(vv *settings.Values, b bool) { vv.RestoreSession = b }, v.RestoreSession)
			s.toggleRow(c, i18n.T("settings.features.quit_warning"), &v, func(vv *settings.Values, b bool) { vv.ConfirmQuit = b }, v.ConfirmQuit)
			s.toggleRow(c, i18n.T("gotta.update.auto_check"), &v, func(vv *settings.Values, b bool) { vv.AutoCheckUpdates = b }, v.AutoCheckUpdates)
			activeCh := updater.EffectiveChannel(v.UpdateChannel, config.CurrentVersion())
			ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("gotta.update.channel")).FontSize(fonts.Scale(fonts.SizeBody))
				updateChannelSegment(c, "feat-upd-ch", activeCh, func(ch updater.Channel) {
					setUpdateChannel(ch, false)
				})
			})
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
		terms:  "daemon persistent background osc 7577 resume remote ssh cli agent skill setup claude codex gemini opencode pi mcp swarm gotta-hub gotta-ui agui widget card state ui_ask_form token cache 持久化 守护 技能 集群 交互卡片 共享状态",
		header: i18n.T("gotta.features.category.daemon"),
		render: func(c *ui.Context) {
			t := c.Theme()
			s.toggleRow(c, i18n.T("gotta.features.daemon_enabled"), &v, func(vv *settings.Values, b bool) { vv.DaemonEnabled = b }, v.DaemonEnabled)
			s.toggleRow(c, i18n.T("gotta.features.daemon_auto_resume"), &v, func(vv *settings.Values, b bool) { vv.DaemonAutoResume = b }, v.DaemonAutoResume)
			s.toggleRow(c, i18n.T("gotta.features.daemon_remote_deploy"), &v, func(vv *settings.Values, b bool) { vv.RemoteDaemonAutoDeploy = b }, v.RemoteDaemonAutoDeploy)

			ui.Row(c).Gap(10).Padding(4, 0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("gotta.features.agent_working_send")).FontSize(fonts.Scale(fonts.SizeBody))
				qLbl := i18n.T("gotta.features.agent_working_queue")
				sLbl := i18n.T("gotta.features.agent_working_steer")
				cur := qLbl
				if strings.EqualFold(v.AgentWorkingSendMode, "steer") {
					cur = sLbl
				}
				ui.Select(c, &cur, []string{qLbl, sLbl}).OnChange(func() {
					mode := "queue"
					if cur == sLbl {
						mode = "steer"
					}
					settings.Current().Set(func(vv *settings.Values) { vv.AgentWorkingSendMode = mode })
				})
			})
			s.toggleRow(c, i18n.T("gotta.features.agent_expose_swarm_mcp"), &v, func(vv *settings.Values, b bool) { vv.AgentExposeSwarmMCP = b }, v.AgentExposeSwarmMCP)
			s.toggleRow(c, i18n.T("gotta.features.agent_expose_ui_mcp"), &v, func(vv *settings.Values, b bool) { vv.AgentExposeUIMCP = b }, v.AgentExposeUIMCP)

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

// Scene-hook handoff only (for main_scenes.go's keys-search action); each
// SettingsPane holds its own independent keysQuery field.
var (
	sceneKeysQueryVal string
	sceneKeysQueryGen uint64
)

// SetKeysQuery sets the keys-page row filter from the scene hook.
func SetKeysQuery(q string) {
	sceneKeysQueryVal = q
	sceneKeysQueryGen++
}

func (s *SettingsPane) keysWidget(v settings.Values) widget {
	return widget{
		terms:  "keyboard shortcuts keybindings keymap keys edit reset general tabs panes editor terminal window 分组",
		header: "",
		render: func(c *ui.Context) {
			t := c.Theme()
			ui.Row(c).Gap(8).Padding(0, 0, 6, 0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("settings.keybindings.search_placeholder")).FontSize(fonts.Scale(fonts.SizeBody))
				ui.TextInput(c, &s.keysQuery).Grow(1).MaxWidth(320).
					Radius(6).Background(theme.InputBg(t)).Border(1, theme.CardBorder(t))
			})
			q := strings.ToLower(s.keysQuery)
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
				s.capturing = b.Action
				s.wantCaptureFocus = true
				s.conflict = ""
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
					settings.Current().Set(func(v *settings.Values) {
						if v.KeyOverrides != nil {
							delete(v.KeyOverrides, b.Action)
						}
					})
					return true
				}
				return false
			})
		}
	})
}

// captureKeysOverlay binds the next chord pressed to the action being edited
// inside a centered window-level Overlay (taking one-shot focus).
func (s *SettingsPane) captureKeysOverlay(c *ui.Context, t *ui.Theme) {
	actionLabel := s.capturing
	for _, b := range keymap.Defaults {
		if b.Action == s.capturing {
			actionLabel = b.Label()
			break
		}
	}
	ui.Overlay(c, func() {
		layer := ui.Box(c).Fill().Background(ui.RGBA(0, 0, 0, 0.45)).
			Justify(ui.Center).AlignItems(ui.Center).Focusable().
			OnClick(func() {
				s.capturing, s.conflict, s.wantCaptureFocus = "", "", false
			}).
			HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind != ui.InputKeyDown {
					return false
				}
				if ev.Key == ui.KeyEscape && ev.Mods == 0 {
					s.capturing, s.conflict, s.wantCaptureFocus = "", "", false
					return true
				}
				chord := chordOf(ev)
				if chord == "" {
					return true
				}
				action := s.capturing
				s.capturing = ""
				s.wantCaptureFocus = false
				s.conflict = ""
				for _, b := range keymap.Defaults {
					if b.Action != action && strings.EqualFold(chord, effectiveChord(b.Action)) {
						s.conflict = i18n.T("gotta.keybindings.conflict", chord, b.Label())
						break
					}
				}
				settings.Current().Set(func(v *settings.Values) {
					if v.KeyOverrides == nil {
						v.KeyOverrides = make(map[string]string)
					}
					v.KeyOverrides[action] = chord
				})
				return true
			})
		if s.wantCaptureFocus {
			layer.Focus()
			s.wantCaptureFocus = false
		}
		layer.Children(func() {
			card := ui.Column(c).MinWidth(320).MaxWidth(440).Padding(22, 26).Gap(10).Radius(12).
				Background(theme.ComposerBg(t)).Border(1, t.Accent).AlignItems(ui.Center)
			card.OnClick(func() {}).Children(func() {
				ui.Text(c, actionLabel).FontSize(fonts.Scale(fonts.SizeSubtitle)).
					FontWeight(600).TextColor(t.Text).SingleLine()
				ui.Text(c, i18n.T("settings.features.keys.press_shortcut")).
					FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.Accent).SingleLine()
				ui.Text(c, "Esc").FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(t.TextMuted).SingleLine()
			})
		})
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
		terms:  "about version credits licenses gotta updates channel beta stable mirror 检查更新 自动更新 测试版 渠道 镜像",
		header: "",
		render: func(c *ui.Context) {
			t := c.Theme()
			curVer := config.CurrentVersion()
			ui.Text(c, "Gotta").FontSize(fonts.Scale(fonts.SizeDisplay)).Bold().Padding(0, 0, 4, 0)
			ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(0, 0, 12, 0).Children(func() {
				ui.Text(c, "Version "+curVer).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
				if updater.IsPrerelease(curVer) {
					updateBetaPill(c, "about-ver-beta")
				}
			})

			ui.Text(c, i18n.T("gotta.update.section")).FontSize(fonts.Scale(fonts.SizeSubtitle)).Bold().Padding(2, 0, 4, 0)
			s.toggleRow(c, i18n.T("gotta.update.auto_check"), &v, func(vv *settings.Values, b bool) { vv.AutoCheckUpdates = b }, v.AutoCheckUpdates)

			activeCh := updater.EffectiveChannel(v.UpdateChannel, curVer)
			ui.Row(c).Gap(10).Padding(4, 0, 2, 0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("gotta.update.channel")).FontSize(fonts.Scale(fonts.SizeBody))
				updateChannelSegment(c, "about-upd-ch", activeCh, func(ch updater.Channel) {
					setUpdateChannel(ch, true)
				})
			})
			hintKey := "gotta.update.channel_stable_hint"
			if activeCh == updater.ChannelBeta {
				hintKey = "gotta.update.channel_beta_hint"
			}
			ui.Text(c, i18n.T(hintKey)).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).Padding(0, 0, 6, 0).Wrap()

			ui.Column(c).Gap(3).Padding(2, 0, 8, 0).FillWidth().MaxWidth(480).Children(func() {
				ui.Text(c, i18n.T("gotta.update.mirror_label")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
				ti := ui.TextInput(c.Key("about-upd-mirror"), &s.mirrorBuf).
					Placeholder(i18n.T("gotta.update.mirror_placeholder")).
					FillWidth()
				ti.OnChange(func() {
					val := strings.TrimSpace(s.mirrorBuf)
					settings.Current().Set(func(vv *settings.Values) { vv.UpdateMirror = val })
					updater.Default().NotifyConfigChanged()
				})
				ui.Text(c, i18n.T("gotta.update.mirror_hint")).FontSize(fonts.Scale(fonts.SizeCaption)-1).TextColor(t.TextMuted).Wrap()
			})

			snap := updater.Default().Snapshot()
			ui.Column(c.Key("about-upd-card")).FillWidth().MaxWidth(560).
				Background(t.Background).Border(1, t.Border).Radius(8).Padding(12, 14).Margin(2, 0, 12, 0).Children(func() {
				if s.W != nil {
					s.W.renderUpdateStatusAndActions(c, snap, curVer, activeCh, false)
				} else {
					var tmp Workspace
					tmp.renderUpdateStatusAndActions(c, snap, curVer, activeCh, false)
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
	case updater.StatusReady:
		if snap.Release != nil {
			return i18n.T("gotta.update.ready_title", snap.Release.Version)
		}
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
