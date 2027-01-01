package workspace

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/config"
	"gotta/internal/daemon"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/keymap"
	"gotta/internal/lsp"
	"gotta/internal/notify"
	"gotta/internal/settings"
	"gotta/internal/theme"
	"gotta/internal/updater"
)

// settingPages is the left-nav order for the refactored Settings surface.
// Legacy "Features" routes to "Agents" via canonicalSettingPage.
var settingPages = []string{
	"Appearance",
	"Terminal",
	"Agents",
	"MCP",
	"Editor",
	"Notifications",
	"Keyboard shortcuts",
	"Machines",
	"About",
}

// settingToggle is a boolean setting exposed in the command palette as
// "Enable/Disable <name>".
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
	{"Restore session on startup", "terminal startup restore session", func(v *settings.Values) bool { return v.RestoreSession }, func(v *settings.Values, b bool) { v.RestoreSession = b }},
	{"Warn before quitting", "terminal startup warning before quitting quit", func(v *settings.Values) bool { return v.ConfirmQuit }, func(v *settings.Values, b bool) { v.ConfirmQuit = b }},
	{"Confirm close running session", "terminal session confirm close running command", func(v *settings.Values) bool { return v.ConfirmCloseSession }, func(v *settings.Values, b bool) { v.ConfirmCloseSession = b }},
	{"Copy on select", "terminal copy on select", func(v *settings.Values) bool { return v.CopyOnSelect }, func(v *settings.Values, b bool) { v.CopyOnSelect = b }},
	{"Audible bell", "terminal use audible bell", func(v *settings.Values) bool { return v.AudibleBell }, func(v *settings.Values, b bool) { v.AudibleBell = b }},
	{"Multiplexer integration (tmux)", "terminal mux tmux outline", func(v *settings.Values) bool { return v.MuxTmux }, func(v *settings.Values, b bool) { v.MuxTmux = b }},
	{"Multiplexer integration (zellij)", "terminal mux zellij outline", func(v *settings.Values) bool { return v.MuxZellij }, func(v *settings.Values, b bool) { v.MuxZellij = b }},
	{"Persistent background daemon", "agents daemon persistent background", func(v *settings.Values) bool { return v.DaemonEnabled }, func(v *settings.Values, b bool) { v.DaemonEnabled = b }},
	{"Persistent GUI tabs by default", "agents daemon gui tabs persistent default", func(v *settings.Values) bool { return v.DaemonDefaultForGUITabs }, func(v *settings.Values, b bool) { v.DaemonDefaultForGUITabs = b }},
	{"Auto-resume daemon sessions", "agents daemon auto resume", func(v *settings.Values) bool { return v.DaemonAutoResume }, func(v *settings.Values, b bool) { v.DaemonAutoResume = b }},
	{"Strip dangerous flags on resume", "agents daemon resume policy strip dangerous flags", func(v *settings.Values) bool { return v.ResumeStripDangerousFlags }, func(v *settings.Values, b bool) { v.ResumeStripDangerousFlags = b }},
	{"Auto-deploy remote daemon", "agents daemon remote ssh deploy", func(v *settings.Values) bool { return v.RemoteDaemonAutoDeploy }, func(v *settings.Values, b bool) { v.RemoteDaemonAutoDeploy = b }},
	{"Activity mode sidebar", "appearance sidebar activity mode priority session", func(v *settings.Values) bool { return v.SidebarActivityMode }, func(v *settings.Values, b bool) { v.SidebarActivityMode = b }},
	{"Expose AG-UI MCP tools", "agents mcp agui widget gotta-ui", func(v *settings.Values) bool { return v.AgentExposeUIMCP }, func(v *settings.Values, b bool) { v.AgentExposeUIMCP = b }},
	{"Explorer hidden files", "editor project explorer hidden files", func(v *settings.Values) bool { return v.EditorShowHiddenFiles }, func(v *settings.Values, b bool) { v.EditorShowHiddenFiles = b }},
	{"Explorer file sizes", "editor project explorer file sizes", func(v *settings.Values) bool { return v.EditorShowFileSizes }, func(v *settings.Values, b bool) { v.EditorShowFileSizes = b }},
	{"Pin Files panel root", "editor explorer pin root follow", func(v *settings.Values) bool { return v.ExplorerFollowPinned }, func(v *settings.Values, b bool) { v.ExplorerFollowPinned = b }},
	{"Pin Git panel repository", "editor git pin repo follow", func(v *settings.Values) bool { return v.GitFollowPinned }, func(v *settings.Values, b bool) { v.GitFollowPinned = b }},
	{"Editor soft wrap", "editor code soft wrap", func(v *settings.Values) bool { return v.EditorSoftWrap }, func(v *settings.Values, b bool) { v.EditorSoftWrap = b }},
	{"Editor line numbers", "editor code line numbers gutter", func(v *settings.Values) bool { return v.EditorLineNumbers }, func(v *settings.Values, b bool) { v.EditorLineNumbers = b }},
	{"Language Server (LSP)", "editor lsp language server intelligence completion diagnostics 语言服务", func(v *settings.Values) bool { return v.LSPEnabled }, func(v *settings.Values, b bool) { v.LSPEnabled = b }},
	{"LSP inlay hints", "editor lsp inlay hints types parameters 内联提示", func(v *settings.Values) bool { return v.LSPInlayHints }, func(v *settings.Values, b bool) { v.LSPInlayHints = b }},
	{"LSP format on save", "editor lsp format on save 保存时格式化", func(v *settings.Values) bool { return v.LSPFormatOnSave }, func(v *settings.Values, b bool) { v.LSPFormatOnSave = b }},
	{"LSP auto-start servers", "editor lsp auto start language server 自动启动语言服务", func(v *settings.Values) bool { return v.LSPAutoStart }, func(v *settings.Values, b bool) { v.LSPAutoStart = b }},
	{"Enable desktop notifications", "notifications desktop alert 桌面通知", func(v *settings.Values) bool { return v.Notifications.Enabled }, func(v *settings.Values, b bool) { v.Notifications.Enabled = b }},
	{"Notify on approval requests", "notifications approval permission 审批通知", func(v *settings.Values) bool { return v.Notifications.OnApproval }, func(v *settings.Values, b bool) { v.Notifications.OnApproval = b }},
	{"Notify when an agent finishes", "notifications turn done finished 完成通知", func(v *settings.Values) bool { return v.Notifications.OnTurnDone }, func(v *settings.Values, b bool) { v.Notifications.OnTurnDone = b }},
	{"Notify on errors", "notifications error failed 出错通知", func(v *settings.Values) bool { return v.Notifications.OnError }, func(v *settings.Values, b bool) { v.Notifications.OnError = b }},
	{"Notify on CLI & terminal agents", "notifications cli terminal osc 7501 终端代理通知", func(v *settings.Values) bool { return v.Notifications.OnCLIAgent }, func(v *settings.Values, b bool) { v.Notifications.OnCLIAgent = b }},
	{"Unread badge count", "notifications badge count unread attention 角标计数", func(v *settings.Values) bool { return v.Notifications.BadgeCount }, func(v *settings.Values, b bool) { v.Notifications.BadgeCount = b }},
	{"Play notification sound", "notifications sound audio 提示音", func(v *settings.Values) bool { return v.Notifications.Sound }, func(v *settings.Values, b bool) { v.Notifications.Sound = b }},
	{"Automatically check for updates", "about auto check updates 自动检查更新", func(v *settings.Values) bool { return v.AutoCheckUpdates }, func(v *settings.Values, b bool) { v.AutoCheckUpdates = b }},
}

// SettingsPane is the Settings surface as a PaneContent leaf.
type SettingsPane struct {
	W         *Workspace
	Page      string
	query     string
	keysQuery string
	keysGen   uint64

	synced     bool
	lastSynced settings.Values

	fontBuf     float64
	lineBuf     float64
	edFontBuf   float64
	edLineBuf   float64
	chatFontBuf float64
	uiBuf           float64
	zoomBuf         float64
	divWidBuf       float64
	mirrorBuf       string
	webCompanionBuf string

	// themesHnd measures the themes grid container for responsive columns.
	themesHnd ui.Handle
	// divColor and divOpen drive the divider color picker popover.
	divColor ui.Color
	divOpen  bool

	// Keyboard shortcut capture state.
	capturing        string
	wantCaptureFocus bool
	pendingChord     string
	captureWarn      string
	conflict         string

	// Modal, disclosure, & page-transition animation state.
	entered        bool
	lastPage       string
	skillsOpen     bool
	creditsOpen    bool
	moreThemesOpen bool

	// Embedded hub panes for Settings → MCP and Settings → Machines.
	mcpPane        *MCPHubPane
	agentsPane     *AgentsPane
	machinesProbed bool

	// Async Language Server binary detection cache for Settings → Editor.
	lspProbedMgr        *lsp.Manager
	lspProbeStarted     bool
	lspProbing          bool
	lspProbeGen         uint64
	lspDetected         map[string]lsp.DetectedServer
	lspLastInstallState map[string]lsp.InstallState
}

func (s *SettingsPane) ensureMCPPane() *MCPHubPane {
	if s.mcpPane == nil {
		s.mcpPane = NewMCPHubPane(s.W)
	}
	return s.mcpPane
}

func (s *SettingsPane) ensureAgentsPane(targetID string) *AgentsPane {
	if s.agentsPane == nil {
		s.agentsPane = NewAgentsPane(s.W, targetID)
	} else if targetID != "" {
		s.agentsPane.TargetID = targetID
		s.agentsPane.agentPickedManually = false
		if s.W != nil {
			_, s.agentsPane.Cwd = s.W.suggestedCwdForTarget(targetID)
		}
	}
	return s.agentsPane
}

// NewSettingsPane returns the leaf with buffers initialized from current settings.
func NewSettingsPane(w *Workspace, page string) *SettingsPane {
	s := &SettingsPane{
		W:       w,
		Page:    canonicalSettingPage(page),
		keysGen: sceneKeysQueryGen,
	}
	s.syncBuffers(settings.Current().Values())
	return s
}

func (s *SettingsPane) syncBuffers(v settings.Values) {
	if !s.synced || s.lastSynced.FontSize != v.FontSize {
		s.fontBuf = float64(v.FontSize)
	}
	if !s.synced || s.lastSynced.LineHeight != v.LineHeight {
		s.lineBuf = float64(v.LineHeight)
	}
	if !s.synced || s.lastSynced.EditorFontSize != v.EditorFontSize {
		s.edFontBuf = float64(v.EditorFontSize)
	}
	if !s.synced || s.lastSynced.EditorLineHeight != v.EditorLineHeight {
		s.edLineBuf = float64(v.EditorLineHeight)
	}
	if !s.synced || s.lastSynced.ChatFontSize != v.ChatFontSize {
		s.chatFontBuf = float64(v.ChatFontSize)
	}
	if !s.synced || s.lastSynced.UITextScale != v.UITextScale {
		s.uiBuf = float64(v.UITextScale)
	}
	if !s.synced || s.lastSynced.UIZoom != v.UIZoom {
		s.zoomBuf = float64(v.UIZoom)
	}
	if !s.synced || s.lastSynced.PaneDividerWidth != v.PaneDividerWidth {
		s.divWidBuf = float64(v.PaneDividerWidth)
	}
	if !s.synced || s.lastSynced.UpdateMirror != v.UpdateMirror {
		s.mirrorBuf = v.UpdateMirror
	}
	if !s.synced || s.lastSynced.DaemonWebCompanionAddr != v.DaemonWebCompanionAddr {
		s.webCompanionBuf = v.DaemonWebCompanionAddr
	}
	s.lastSynced = v
	s.synced = true
}

func canonicalSettingPage(page string) string {
	trimmed := strings.TrimSpace(page)
	if trimmed == "" {
		return settingPages[0]
	}
	if strings.EqualFold(trimmed, "Features") {
		return "Agents"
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

// OpenSettingsPage opens the floating Tern-style Settings modal on page, or
// switches the open modal to page without creating a tab.
func (w *Workspace) OpenSettingsPage(page string) {
	canon := canonicalSettingPage(page)
	if w.settingsPane == nil {
		w.settingsPane = NewSettingsPane(w, canon)
	} else if page != "" {
		w.settingsPane.Page = canon
	}
	if !w.settingsOpen {
		w.settingsPane.entered = false
	}
	if canon == "Machines" {
		w.settingsPane.ensureAgentsPane("")
		if !w.settingsPane.machinesProbed {
			w.settingsPane.machinesProbed = true
			w.ProbeAllEnvironments()
		}
	}
	w.settingsOpen = true
	w.changed()
}

// OpenMachinesSettings opens Settings directly on the Agents & Machines page,
// pre-selecting targetID when supplied.
func (w *Workspace) OpenMachinesSettings(targetID string) {
	if w.settingsPane == nil {
		w.settingsPane = NewSettingsPane(w, "Machines")
	}
	ap := w.settingsPane.ensureAgentsPane(targetID)
	w.OpenSettingsPage("Machines")
	if targetID != "" {
		if _, ok := w.daemonMgrFor().envProbes[ap.TargetID]; !ok {
			w.ProbeEnvironment(ap.TargetID)
		} else {
			w.CheckAgentUpdates(ap.TargetID, false)
		}
	}
}

// CloseSettings dismisses the floating Settings modal.
func (w *Workspace) CloseSettings() {
	if !w.settingsOpen {
		return
	}
	w.settingsOpen = false
	if w.settingsPane != nil {
		w.settingsPane.clearCapture()
		w.settingsPane.divOpen = false
		w.settingsPane.entered = false
	}
	w.changed()
}

func (w *Workspace) settingsOverlay(c *ui.Context, _ *theme.Theme) {
	t := c.Theme()
	sp := w.settingsPane
	if sp == nil {
		return
	}
	ui.Overlay(c, func() {
		// Layer 1 (in-flow): optional backdrop blur controlled by appearance.window.modal_blur.
		modalBackdrop(c, func() {
			// Layer 2 (Absolute #1): dim scrim + click-outside closes modal.
			ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Background(ui.RGBA(0, 0, 0, modalScrimAlpha(0.44))).
				OnClick(func() {
					if sp.capturing == "" {
						w.CloseSettings()
					}
				})
			// Layer 3 (Absolute #2): centered floating rounded Settings card with Tern entrance motion.
			ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Padding(34, 48).Justify(ui.Center).AlignItems(ui.Center).PassThrough().Children(func() {
				st := theme.CurrentStyle()
				card := ui.Row(c).Grow(1).Shrink(1).MaxWidth(1180).FillHeight().MaxHeight(820).MinHeight(0).
					Radius(st.ModalRadius).Background(t.Background).
					Shadow(0, 24, 60, 0, ui.RGBA(0, 0, 0, 0.56)).Clip()
				if st.ModalBorderW > 0 {
					card = card.Border(st.ModalBorderW, theme.CardBorder(t))
				}
				if !sp.entered {
					card.Jump("in", 0)
					sp.entered = true
				}
				v := card.AnimateTo("in", 1, animModal)
				card = card.Opacity(0.2 + 0.8*v).
					Translate(0, -10*(1-v)).
					Scale(0.965+0.035*v, 0.965+0.035*v).
					TransformOrigin(0.5, 0.5)
				card.OnClick(func() {}).Children(func() {
					sp.renderSurface(c, t, true)
				})
			})
		})
	})
	if sp.capturing != "" && sp.Page == "Keyboard shortcuts" {
		sp.captureKeysOverlay(c, t)
	}
}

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

func pageLabel(pg string) string {
	switch pg {
	case "Appearance":
		return i18n.T("gotta.nav.appearance")
	case "Terminal":
		return i18n.T("gotta.settings.page_terminal")
	case "Agents":
		return i18n.T("gotta.settings.page_agents")
	case "Voice":
		return i18n.T("gotta.nav.voice")
	case "MCP":
		return i18n.T("gotta.mcp.title")
	case "Editor":
		return i18n.T("gotta.settings.page_editor")
	case "Notifications":
		return i18n.T("gotta.settings.page_notifications")
	case "Keyboard shortcuts":
		return i18n.T("gotta.nav.keyboard")
	case "Machines":
		return i18n.T("gotta.env.sidebar_hub")
	case "About":
		return i18n.T("gotta.settings.page_about")
	}
	return pg
}

func pageIcon(pg string) *ui.SVG {
	switch pg {
	case "Appearance":
		return icons.Sparkles
	case "Terminal":
		return icons.Terminal
	case "Agents":
		return icons.Brain
	case "Voice":
		return icons.Mic
	case "MCP":
		return icons.Globe
	case "Editor":
		return icons.File
	case "Notifications":
		return icons.Bookmark
	case "Keyboard shortcuts":
		return icons.Menu
	case "Machines":
		return icons.Monitor
	case "About":
		return icons.Monitor
	}
	return icons.Settings
}

func (s *SettingsPane) View(c *ui.Context) ui.Element {
	t := c.Theme()
	el := ui.Row(c).FillHeight().FillWidth().Background(t.Background).Children(func() {
		s.renderSurface(c, t, false)
	})
	if s.capturing != "" && s.Page == "Keyboard shortcuts" {
		s.captureKeysOverlay(c, t)
	}
	return el
}

func (s *SettingsPane) renderSurface(c *ui.Context, t *ui.Theme, modal bool) {
	v := settings.Current().Values()
	s.syncBuffers(v)
	page := s.Page
	if s.keysGen != sceneKeysQueryGen {
		s.keysGen = sceneKeysQueryGen
		s.keysQuery = sceneKeysQueryVal
	}

	appPages := []string{"Appearance", "Terminal", "Agents", "Voice", "MCP", "Editor", "Notifications", "Keyboard shortcuts"}
	sysPages := []string{"Machines", "About"}

	renderNavRow := func(pg string) {
		if s.query != "" && !s.pageMatches(pg, v) {
			return
		}
		it := pg
		active := pg == page
		st := theme.CurrentStyle()
		navRad := st.ControlRadius
		if st.Tab == theme.TabTonalPill {
			navRad = st.PillRadius
		}
		row := ui.Row(c).Height(32).FillWidth().Radius(navRad).Cursor(ui.CursorPointer)
		fg := t.TextMuted
		icCol := t.TextMuted
		weight := 400
		if active {
			fg = t.Text
			icCol = t.Accent
			weight = 600
		} else if row.Hovered() {
			row = row.Background(theme.PillHover(t))
			fg = t.Text
			icCol = t.Text
		}
		row.OnClick(func() {
			s.Page = it
		}).Children(func() {
			if active {
				renderActiveNavPlate(c, t, st, settingsNavMatchKey{})
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Padding(0, 10).Gap(9).
				AlignItems(ui.Center).PassThrough().Children(func() {
				ui.Icon(c, pageIcon(pg)).Size(14, 14).TextColor(icCol).Shrink(0)
				ui.Text(c, pageLabel(pg)).FontSize(fonts.Scale(fonts.SizeItem)).
					FontWeight(weight).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(48)
			})
		})
	}

	// Left navigation rail (Tern style: icon badge header, search, grouped nav, version + config footer).
	ui.Column(c).Width(244).Shrink(0).FillHeight().Background(theme.SidebarBg(t)).
		BorderEndWidth(1).BorderColor(theme.ChromeDivider(t)).
		Padding(16, 12, 12, 12).Gap(2).Children(func() {
		st := theme.CurrentStyle()
		ui.Row(c).FillWidth().Padding(0, 4, 12, 4).Gap(9).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Size(24, 24).Radius(st.ControlRadius).Background(t.Accent).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, icons.Settings).Size(14, 14).TextColor(t.AccentText)
			})
			ui.Text(c, i18n.T("gotta.settings.tab_title")).FontSize(fonts.Scale(fonts.SizeSubtitle)).
				FontWeight(600).TextColor(t.Text).SingleLine()
		})

		sBox := ui.Row(c).Height(32).FillWidth().Padding(0, 9).Gap(7).AlignItems(ui.Center)
		sBox = applyControlChrome(sBox, t, st, theme.InputBg(t), theme.CardBorder(t))
		sBox.Children(func() {
			ui.Icon(c, icons.Search).Size(13, 13).TextColor(t.TextMuted).Shrink(0)
			ui.TextInput(c.Key("settings-search"), &s.query).Grow(1).FillHeight().
				Placeholder(i18n.T("gotta.settings.search")).
				FontSize(fonts.Scale(fonts.SizeCaption)).
				Background(ui.Transparent).Border(0, ui.Transparent)
		})
		ui.Box(c).Height(12).Shrink(0)

		ui.Column(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().Gap(2).ClipY().Children(func() {
			hasApp := false
			for _, pg := range appPages {
				if s.query == "" || s.pageMatches(pg, v) {
					hasApp = true
					break
				}
			}
			if hasApp {
				ui.Text(c, i18n.T("gotta.settings.group_app")).
					FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
					TextColor(t.TextMuted.Alpha(0.7)).Padding(2, 10, 4, 10)
				for _, pg := range appPages {
					renderNavRow(pg)
				}
			}
			hasSys := false
			for _, pg := range sysPages {
				if s.query == "" || s.pageMatches(pg, v) {
					hasSys = true
					break
				}
			}
			if hasSys {
				ui.Box(c).Height(10).Shrink(0)
				ui.Text(c, i18n.T("gotta.settings.group_sys")).
					FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
					TextColor(t.TextMuted.Alpha(0.7)).Padding(2, 10, 4, 10)
				for _, pg := range sysPages {
					renderNavRow(pg)
				}
			}
		})

		ui.Box(c).Height(1).FillWidth().Shrink(0).Margin(8, 0, 8, 0).Background(theme.ChromeDivider(t))
		ui.Row(c).FillWidth().Shrink(0).Padding(0, 2).AlignItems(ui.Center).Gap(4).Children(func() {
			ui.Text(c, "v"+config.CurrentVersion()).
				Font(fonts.MonoStack("")).FontSize(fonts.Scale(fonts.SizeBadge) - 1).
				TextColor(t.TextMuted.Alpha(0.7)).SingleLine().Shrink(0)
			ui.Spacer(c)
			if cfgPath := settings.Current().File(); cfgPath != "" {
				openBtn := ui.Row(c).Height(24).Padding(0, 5).Gap(3).Radius(6).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip(cfgPath)
				fg := t.TextMuted
				if openBtn.Hovered() {
					openBtn = openBtn.Background(theme.PillHover(t))
					fg = t.Text
				}
				openBtn.OnClick(func() {
					if modal && s.W != nil {
						s.W.CloseSettings()
					}
					s.openConfigFile(cfgPath)
				}).Children(func() {
					ui.Icon(c, icons.File).Size(12, 12).TextColor(fg).Shrink(0)
					ui.Text(c, "settings.toml").
						Font(fonts.MonoStack("")).FontSize(fonts.Scale(fonts.SizeBadge) - 1).
						TextColor(fg).SingleLine()
				})
			}
		})
	})

	// Right panel: sticky header (title + icon reset + close) above scrollable animated page body.
	ui.Column(c).Grow(1).Shrink(1).MinWidth(0).FillHeight().Background(t.Background).Children(func() {
		ui.Row(c).FillWidth().Shrink(0).Padding(22, 30, 14, 34).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, pageLabel(s.Page)).FontSize(fonts.Scale(fonts.SizeTitle)).Bold().TextColor(t.Text).Grow(1)
			if s.Page != "About" && s.Page != "MCP" && s.Page != "Machines" {
				rstBtn := ui.Row(c).Size(28, 28).Radius(theme.CurrentStyle().ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.settings.reset_page")).Label(i18n.T("gotta.settings.reset_page"))
				fg := t.TextMuted
				if rstBtn.Hovered() {
					rstBtn = rstBtn.Background(theme.PillHover(t))
					fg = t.Text
				}
				rstBtn.OnClick(func() {
					s.resetCurrentPage()
				}).Children(func() {
					ui.Icon(c, icons.Refresh).Size(14, 14).TextColor(fg)
				})
			}
			if modal && s.W != nil {
				closeBtn := ui.Row(c).Size(28, 28).Radius(theme.CurrentStyle().ControlRadius).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Tooltip("Esc").Label(i18n.T("gotta.update.close"))
				fg := t.TextMuted
				if closeBtn.Hovered() {
					closeBtn = closeBtn.Background(theme.PillHover(t))
					fg = t.Text
				}
				closeBtn.OnClick(func() {
					s.W.CloseSettings()
				}).Children(func() {
					ui.Icon(c, icons.Close).Size(14, 14).TextColor(fg)
				})
			}
		})

		if s.Page == "Machines" {
			if s.query != "" && !s.pageMatches(s.Page, v) {
				ui.Column(c).FillWidth().Padding(6, 34, 40, 34).Children(func() {
					ui.Text(c, i18n.T("gotta.settings.no_match", s.query)).TextColor(t.TextMuted)
				})
				return
			}
			if !s.machinesProbed && s.W != nil {
				s.machinesProbed = true
				s.W.ProbeAllEnvironments()
			}
			body := ui.Column(c).FillWidth().Grow(1).Shrink(1).MinWidth(0).MinHeight(0).Padding(4, 24, 18, 24)
			if s.lastPage != s.Page {
				body.Jump("pg", 0)
				s.lastPage = s.Page
			}
			pv := body.AnimateTo("pg", 1, animPop)
			body = body.Opacity(0.25 + 0.75*pv).Translate(0, 6*(1-pv))
			body.Children(func() {
				s.ensureAgentsPane("").renderEmbedded(c, t)
			})
			return
		}

		ui.Scroll(c).Grow(1).Shrink(1).MinWidth(0).MinHeight(0).FillWidth().Children(func() {
			ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
				maxW := float32(760)
				if s.Page == "MCP" || s.Page == "Machines" {
					maxW = 920
				}
				body := ui.Column(c).Grow(1).Shrink(1).MinWidth(0).MaxWidth(maxW).Padding(6, 34, 40, 34)
				if s.lastPage != s.Page {
					body.Jump("pg", 0)
					s.lastPage = s.Page
				}
				pv := body.AnimateTo("pg", 1, animPop)
				body = body.Opacity(0.25 + 0.75*pv).Translate(0, 6*(1-pv))
				body.Children(func() {
					s.renderPageBody(c, t, v)
				})
			})
		})
	})
}

func (s *SettingsPane) openConfigFile(cfgPath string) {
	if s.W == nil || cfgPath == "" {
		return
	}
	if err := s.W.OpenPath(cfgPath, 0, 0); err != nil {
		s.W.say(err.Error())
	}
}

func (s *SettingsPane) pageMatches(pg string, v settings.Values) bool {
	for _, wgt := range s.widgets(pg, v) {
		if widgetMatch(wgt.terms, s.query) {
			return true
		}
	}
	return false
}

// --- Shared visual primitives ------------------------------------------------

type widget struct {
	terms  string
	header string
	render func(c *ui.Context)
}

func (s *SettingsPane) renderPageBody(c *ui.Context, t *ui.Theme, v settings.Values) {
	if s.Page != "Keyboard shortcuts" {
		s.clearCapture()
	}
	if s.Page == "MCP" {
		if s.query != "" && !s.pageMatches(s.Page, v) {
			ui.Text(c, i18n.T("gotta.settings.no_match", s.query)).TextColor(t.TextMuted)
			return
		}
		s.ensureMCPPane().renderContent(c, t, true)
		return
	}
	if s.Page == "Machines" {
		if s.query != "" && !s.pageMatches(s.Page, v) {
			ui.Text(c, i18n.T("gotta.settings.no_match", s.query)).TextColor(t.TextMuted)
			return
		}
		if !s.machinesProbed && s.W != nil {
			s.machinesProbed = true
			s.W.ProbeAllEnvironments()
		}
		s.ensureAgentsPane("").renderEmbedded(c, t)
		return
	}

	any := false
	for _, wgt := range s.widgets(s.Page, v) {
		if !widgetMatch(wgt.terms, s.query) {
			continue
		}
		any = true
		if wgt.header != "" {
			ui.Text(c, wgt.header).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
				TextColor(t.TextMuted.Alpha(0.85)).Padding(2, 4, 10, 4)
		}
		st := theme.CurrentStyle()
		card := ui.Column(c).FillWidth().Margin(0, 0, 26, 0).Padding(6, 20)
		card = applyCardChrome(card, t, st, t.Surface)
		card.Children(func() {
			wgt.render(c)
		})
	}
	if !any {
		ui.Text(c, i18n.T("gotta.settings.no_match", s.query)).TextColor(t.TextMuted)
	}
}

func (s *SettingsPane) resetCurrentPage() {
	def := settings.Default()
	pg := s.Page
	settings.Current().Set(func(v *settings.Values) {
		switch pg {
		case "Appearance":
			v.Theme = def.Theme
			v.SyncWithOS = def.SyncWithOS
			v.SelectedLightTheme = def.SelectedLightTheme
			v.SelectedDarkTheme = def.SelectedDarkTheme
			v.FontName = def.FontName
			v.FontSize = def.FontSize
			v.LineHeight = def.LineHeight
			v.UIFontName = def.UIFontName
			v.UITextScale = def.UITextScale
			v.UIZoom = def.UIZoom
			v.DimInactivePanes = def.DimInactivePanes
			v.PaneDividerColor = def.PaneDividerColor
			v.PaneDividerWidth = def.PaneDividerWidth
			v.ChatWidth = def.ChatWidth
			v.ChatFontSize = def.ChatFontSize
			v.CursorBlink = def.CursorBlink
			v.WindowOpacity = def.WindowOpacity
			v.WindowBlur = def.WindowBlur
			v.RenderMode = def.RenderMode
			v.TextSmoothing = def.TextSmoothing
			v.ChatWidth = def.ChatWidth
			v.ChatFontSize = def.ChatFontSize
			v.PromptSuggestions = def.PromptSuggestions
			v.SidebarActivityMode = def.SidebarActivityMode
			v.SidebarActivityGroup = def.SidebarActivityGroup
			v.Language = def.Language
		case "Terminal":
			v.RestoreSession = def.RestoreSession
			v.LazyRestoreTerminals = def.LazyRestoreTerminals
			v.ConfirmQuit = def.ConfirmQuit
			v.ConfirmCloseSession = def.ConfirmCloseSession
			v.CopyOnSelect = def.CopyOnSelect
			v.AudibleBell = def.AudibleBell
			v.MuxTmux = def.MuxTmux
			v.MuxZellij = def.MuxZellij
		case "Agents":
			v.DefaultAgent = def.DefaultAgent
			v.AgentWorkingSendMode = def.AgentWorkingSendMode
			v.AgentIdleSleepMinutes = def.AgentIdleSleepMinutes
			v.AgentExposeUIMCP = def.AgentExposeUIMCP
			v.DaemonEnabled = def.DaemonEnabled
			v.DaemonDefaultForGUITabs = def.DaemonDefaultForGUITabs
			v.DaemonAutoResume = def.DaemonAutoResume
			v.DaemonWebCompanionAddr = def.DaemonWebCompanionAddr
			v.ResumeStripDangerousFlags = def.ResumeStripDangerousFlags
			v.RemoteDaemonAutoDeploy = def.RemoteDaemonAutoDeploy
		case "Voice":
			v.VoiceEnabled = def.VoiceEnabled
			v.VoiceSource = def.VoiceSource
			v.VoiceProvider = def.VoiceProvider
			v.VoiceReleaseAction = def.VoiceReleaseAction
			v.VoiceConfirmKey = def.VoiceConfirmKey
			v.VoiceLanguage = def.VoiceLanguage
			v.VoiceLocalUseITN = def.VoiceLocalUseITN
		case "Editor":
			v.EditorShowHiddenFiles = def.EditorShowHiddenFiles
			v.EditorShowFileSizes = def.EditorShowFileSizes
			v.ExplorerFollowPinned = def.ExplorerFollowPinned
			v.GitFollowPinned = def.GitFollowPinned
			v.EditorFontName = def.EditorFontName
			v.EditorFontSize = def.EditorFontSize
			v.EditorLineHeight = def.EditorLineHeight
			v.EditorTabSize = def.EditorTabSize
			v.EditorSoftWrap = def.EditorSoftWrap
			v.EditorLineNumbers = def.EditorLineNumbers
		case "Notifications":
			v.Notifications = def.Notifications
		case "Keyboard shortcuts":
			v.KeyOverrides = map[string]string{}
		}
	})
	s.clearCapture()
	s.conflict = ""
	if s.W != nil {
		s.W.say(i18n.T("gotta.settings.reset_done", pageLabel(pg)))
	}
}

func rowDivider(c *ui.Context, t *ui.Theme) {
	ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(t).Alpha(0.65))
}

func settingRow(c *ui.Context, t *ui.Theme, title, tip string, control func()) {
	row := ui.Row(c).FillWidth().MinHeight(48).Padding(10, 0).Gap(20).AlignItems(ui.Center)
	if tip != "" {
		row = row.Tooltip(tip)
	}
	row.Children(func() {
		ui.Row(c).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FillWidth().FontSize(fonts.Scale(fonts.SizeBody)).TextColor(t.Text).SingleLine().Ellipsis("…")
		})
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(8).Children(control)
	})
}

func (s *SettingsPane) switchRow(c *ui.Context, t *ui.Theme, title, tip string, cur, disabled bool, set func(*settings.Values, bool)) {
	apply := func(next bool) {
		if disabled {
			return
		}
		settings.Current().Set(func(vv *settings.Values) { set(vv, next) })
	}
	row := ui.Row(c).FillWidth().MinHeight(48).Padding(10, 0).Gap(20).AlignItems(ui.Center)
	if tip != "" {
		row = row.Tooltip(tip)
	}
	fg := t.Text
	if disabled {
		fg = t.TextMuted.Alpha(0.55)
	} else {
		row = row.Cursor(ui.CursorPointer).OnClick(func() {
			apply(!cur)
		})
	}
	row.Children(func() {
		ui.Text(c, title).Grow(1).Shrink(1).MinWidth(0).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(fg).SingleLine().Ellipsis("…")
		styledSwitch(c, t, cur, disabled, apply)
	})
}

func (s *SettingsPane) widgets(pg string, v settings.Values) []widget {
	switch pg {
	case "Appearance":
		return s.appearanceWidgets(v)
	case "Terminal":
		return s.terminalWidgets(v)
	case "Agents":
		return s.agentsWidgets(v)
	case "Voice":
		return s.voiceWidgets(v)
	case "MCP":
		return []widget{{
			terms: "mcp hub server tools oauth context7 github loopback external import 服务 工具 外部",
		}}
	case "Editor":
		return s.editorWidgets(v)
	case "Notifications":
		return s.notificationsWidgets(v)
	case "Keyboard shortcuts":
		return []widget{s.keysWidget(v)}
	case "Machines":
		return []widget{{
			terms: "machines environments hosts local wsl ssh daemon agents versions upgrade skills install 代理 机器 环境 主机 版本 升级 技能",
		}}
	case "About":
		return s.aboutWidgets(v)
	}
	return nil
}

// --- Appearance --------------------------------------------------------------

func (s *SettingsPane) appearanceWidgets(v settings.Values) []widget {
	return []widget{
		{
			terms:  "appearance themes theme picker colors light dark tern 主题 浅色 深色",
			header: i18n.T("gotta.settings.cat_theme"),
			render: s.themesSection,
		},
		{
			terms:  "appearance text terminal ui font family size line height zoom scale 界面字体 终端字体 缩放",
			header: i18n.T("gotta.settings.cat_type"),
			render: s.textSection,
		},
		{
			terms:  "appearance panes dim inactive divider color width thickness chat width font size text narrow normal wide full prompt suggest ghost tab cursor blink window opacity transparency blur acrylic sidebar activity mode group priority session 分隔线 聊天宽度 对话字号 聊天字号 文字大小 正文字号 宽度 铺满 预测 提示 自动补全 光标 不透明度 亚克力 侧栏 活动 模式 优先级 会话",
			header: i18n.T("gotta.settings.cat_panes"),
			render: s.panesAndWindowSection,
		},
		{
			terms:  "appearance language display 界面语言 中文 english",
			header: i18n.T("gotta.settings.cat_lang"),
			render: func(c *ui.Context) {
				t := c.Theme()
				settingRow(c, t, i18n.T("settings.appearance.language.display"), "", func() {
					opts := []string{"system", "en", "zh-CN"}
					labels := map[string]string{
						"system": i18n.T("gotta.language.system"),
						"en":     "English",
						"zh-CN":  "简体中文",
					}
					sel := labels[v.Language]
					if sel == "" {
						sel = labels["system"]
					}
					pick := []string{labels["system"], labels["en"], labels["zh-CN"]}
					ui.Select(c, &sel, pick).Width(160).OnChange(func() {
						for _, o := range opts {
							if labels[o] == sel {
								settings.Current().Set(func(vv *settings.Values) { vv.Language = o })
							}
						}
					})
				})
			},
		},
	}
}

func (s *SettingsPane) themesSection(c *ui.Context) {
	t := c.Theme()
	v := settings.Current().Values()
	cur := s.W.CurrentTheme()
	wt := theme.Find(cur.Name)
	activeName := ""
	activePackID := ""
	if wt != nil {
		activeName = wt.Name
		activePackID = wt.Pack
	}
	packs := theme.Packs()

	const gap = float32(10)
	const cardMinW = float32(128)
	grid := ui.Column(c).FillWidth().Padding(12, 0, 6, 0).Gap(gap).Bind(&s.themesHnd)
	avail := s.themesHnd.Bounds(c).W
	cols := 4
	if avail > 0 {
		cols = int((avail + gap) / (cardMinW + gap))
		if cols < 2 {
			cols = 2
		}
		if cols > 4 {
			cols = 4
		}
	}

	grid.Children(func() {
		for row := 0; row*cols < len(packs); row++ {
			ui.Row(c).FillWidth().Gap(gap).Children(func() {
				for i := 0; i < cols; i++ {
					idx := row*cols + i
					if idx >= len(packs) {
						ui.Box(c).Grow(1).Shrink(1).MinWidth(0).Height(84)
						continue
					}
					pk := packs[idx]
					pk2 := pk
					pkStyle := theme.StyleForPack(pk.ID)
					active := activePackID == pk.ID
					rad := pkStyle.CardRadius
					if rad > 14 {
						rad = 14
					}
					card := ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Height(88).Radius(rad).Clip().
						Border(1, theme.CardBorder(t)).Cursor(ui.CursorPointer)
					if active {
						card = card.BorderColor(t.Accent).BorderWidth(2)
					} else if card.Hovered() {
						card = card.BorderColor(t.TextMuted.Alpha(0.5))
					}
					card.OnClick(func() {
						curDark := s.W.CurrentTheme().Dark
						settings.Current().Set(func(vv *settings.Values) {
							vv.SelectedDarkTheme = pk2.Dark.Name
							vv.SelectedLightTheme = pk2.Light.Name
							if !vv.SyncWithOS {
								if curDark {
									vv.Theme = pk2.Dark.Name
								} else {
									vv.Theme = pk2.Light.Name
								}
							}
						})
					}).Children(func() {
						// Split Dark | Light preview showing real control silhouettes (radius, border/tonal, switch, tab bar).
						ui.Row(c).Height(56).FillWidth().Children(func() {
							renderPackMiniPreview(c, pk.Dark, pkStyle)
							ui.Box(c).Width(1).FillHeight().Background(theme.ChromeDivider(t))
							renderPackMiniPreview(c, pk.Light, pkStyle)
						})
						ui.Row(c).Grow(1).FillWidth().Background(t.Background).AlignItems(ui.Center).Justify(ui.Center).Padding(0, 6).Gap(5).Children(func() {
							if active {
								ui.Box(c).Size(5, 5).Radius(3).Background(t.Accent).Shrink(0)
							}
							ui.Text(c, pk.Label).FontSize(fonts.Scale(fonts.SizeCaption)).
								FontWeight(map[bool]int{true: 600, false: 400}[active]).
								TextColor(map[bool]ui.Color{true: t.Text, false: t.TextMuted}[active]).
								SingleLine().Ellipsis("…")
						})
					})
				}
			})
		}
	})

	ui.Box(c).Height(6).Shrink(0)
	rowDivider(c, t)
	modeIdx := 1
	switch {
	case v.SyncWithOS:
		modeIdx = 2
	case !cur.Dark:
		modeIdx = 0
	}
	settingRow(c, t, i18n.T("gotta.theme.mode"), "", func() {
		styledSegment(c, t, []string{
			i18n.T("gotta.theme.light"),
			i18n.T("gotta.theme.dark"),
			i18n.T("gotta.theme.mode_system"),
		}, modeIdx, func(i int) {
			settings.Current().Set(func(vv *settings.Values) {
				switch i {
				case 0:
					vv.SyncWithOS = false
					if pk, ok := theme.PackForTheme(vv.Theme); ok {
						vv.SelectedLightTheme = pk.Light.Name
						vv.SelectedDarkTheme = pk.Dark.Name
						vv.Theme = pk.Light.Name
					} else if vv.SelectedLightTheme != "" {
						vv.Theme = vv.SelectedLightTheme
					} else {
						vv.Theme = "Light"
					}
				case 1:
					vv.SyncWithOS = false
					if pk, ok := theme.PackForTheme(vv.Theme); ok {
						vv.SelectedLightTheme = pk.Light.Name
						vv.SelectedDarkTheme = pk.Dark.Name
						vv.Theme = pk.Dark.Name
					} else if vv.SelectedDarkTheme != "" {
						vv.Theme = vv.SelectedDarkTheme
					} else {
						vv.Theme = "Dark"
					}
				case 2:
					vv.SyncWithOS = true
				}
			})
		})
	})

	if v.SyncWithOS {
		rowDivider(c, t)
		settingRow(c, t, i18n.T("gotta.theme.light"), "", func() {
			sel := v.SelectedLightTheme
			ui.Select(c, &sel, themeNames(true)).Width(168).OnChange(func() {
				settings.Current().Set(func(vv *settings.Values) { vv.SelectedLightTheme = sel })
			})
		})
		rowDivider(c, t)
		settingRow(c, t, i18n.T("gotta.theme.dark"), "", func() {
			sel2 := v.SelectedDarkTheme
			ui.Select(c, &sel2, themeNames(false)).Width(168).OnChange(func() {
				settings.Current().Set(func(vv *settings.Values) { vv.SelectedDarkTheme = sel2 })
			})
		})
	}

	var classic []*theme.ThemeDef
	for _, w := range theme.All() {
		if w.Pack == "" {
			classic = append(classic, w)
		}
	}
	if len(classic) == 0 {
		return
	}
	rowDivider(c, t)
	hdr := ui.Row(c).FillWidth().MinHeight(42).Padding(6, 0).Gap(8).
		AlignItems(ui.Center).Cursor(ui.CursorPointer)
	hdr.OnClick(func() {
		s.moreThemesOpen = !s.moreThemesOpen
	}).Children(func() {
		ui.Text(c, i18n.T("gotta.theme.more")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(t.Text).Grow(1)
		if activePackID == "" && activeName != "" {
			ui.Text(c, activeName).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(t.Accent).SingleLine()
		}
		ui.Text(c, fmt.Sprintf("%d", len(classic))).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(t.TextMuted).SingleLine()
		chev := icons.ChevEnd
		if s.moreThemesOpen {
			chev = icons.ChevDown
		}
		ui.Icon(c, chev).Size(12, 12).TextColor(t.TextMuted)
	})
	if !s.moreThemesOpen {
		return
	}

	classicCols := 4
	if avail > 0 {
		classicCols = int((avail + gap) / (120 + gap))
		if classicCols < 2 {
			classicCols = 2
		}
		if classicCols > 5 {
			classicCols = 5
		}
	}
	ui.Column(c).FillWidth().Padding(4, 0, 8, 0).Gap(gap).Children(func() {
		for row := 0; row*classicCols < len(classic); row++ {
			ui.Row(c).FillWidth().Gap(gap).Children(func() {
				for i := 0; i < classicCols; i++ {
					idx := row*classicCols + i
					if idx >= len(classic) {
						ui.Box(c).Grow(1).Shrink(1).MinWidth(0).Height(82)
						continue
					}
					th := classic[idx]
					th2 := th
					active := th.Name == activeName
					card := ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Height(82).Radius(9).Clip().
						Border(1, theme.CardBorder(t)).Cursor(ui.CursorPointer)
					if active {
						card = card.BorderColor(t.Accent).BorderWidth(2)
					} else if card.Hovered() {
						card = card.BorderColor(t.TextMuted.Alpha(0.5))
					}
					card.OnClick(func() {
						settings.Current().Set(func(vv *settings.Values) {
							vv.Theme = th2.Name
							vv.SyncWithOS = false
						})
					}).Children(func() {
						pv := ui.Box(c).Height(50).FillWidth()
						if th.Background.IsGradient {
							pv = pv.LinearGradient(th.Background.Gradient())
						} else {
							pv = pv.Background(th.Background.From)
						}
						pv.Children(func() {
							if img, settled := theme.Preview(th.Image); img != nil {
								ui.Image(c, img).Fill().Fit(ui.Cover).Opacity(float32(th.ImageOpacity) / 100)
							} else if !settled {
								c.After(80 * time.Millisecond)
							}
							ui.Box(c).Absolute().Right(6).Top(6).Size(10, 10).Radius(5).Background(th.Accent.From)
							ui.Text(c, "Aa").Absolute().Left(8).Top(20).TextColor(th.Foreground).FontSize(fonts.Scale(fonts.SizeSubtitle))
						})
						ui.Row(c).Grow(1).FillWidth().Background(t.Background).AlignItems(ui.Center).Justify(ui.Center).Padding(0, 6).Gap(4).Children(func() {
							if active {
								ui.Box(c).Size(5, 5).Radius(3).Background(t.Accent).Shrink(0)
							}
							ui.Text(c, th.Name).FontSize(fonts.Scale(fonts.SizeCaption)).
								FontWeight(map[bool]int{true: 600, false: 400}[active]).
								TextColor(map[bool]ui.Color{true: t.Text, false: t.TextMuted}[active]).
								SingleLine().Ellipsis("…")
						})
					})
				}
			})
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

func (s *SettingsPane) ensureFontsListed() {
	if !fonts.Ready() {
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

	settingRow(c, t, i18n.T("settings.appearance.text.terminal_font"), "", func() {
		fam := fonts.MonoFamily(v.FontName)
		ui.Combobox(c, &fam, fonts.Choices()).Width(260).OnChange(func() {
			next := fam
			settings.Current().Set(func(vv *settings.Values) { vv.FontName = next })
		})
	})
	ui.Row(c).FillWidth().Margin(0, 0, 8, 0).Padding(9, 12).Radius(8).
		Background(t.Background).Border(1, theme.ChromeDivider(t)).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "0123456789  go build ./...  ←→↑↓  ├─┼─┤").
			Font(fonts.MonoStack(v.FontName)).FontSize(v.FontSize).TextColor(t.TextMuted).SingleLine()
	})
	rowDivider(c, t)
	settingRow(c, t, i18n.T("settings.appearance.text.font_size"), "", func() {
		ui.NumberInput(c, &s.fontBuf, fonts.MinTerminalSize, fonts.MaxTerminalSize, 1).Width(110).OnChange(func() {
			settings.Current().Set(func(vv *settings.Values) { vv.FontSize = float32(s.fontBuf) })
		})
	})
	rowDivider(c, t)
	settingRow(c, t, i18n.T("settings.appearance.text.line_height"), "", func() {
		ui.NumberInput(c, &s.lineBuf, fonts.MinLineHeight, fonts.MaxLineHeight, 0.1).Width(110).OnChange(func() {
			settings.Current().Set(func(vv *settings.Values) { vv.LineHeight = float32(s.lineBuf) })
		})
	})
	rowDivider(c, t)
	settingRow(c, t, i18n.T("settings.appearance.text.ui_font"), "", func() {
		sysLabel := i18n.T("settings.appearance.text.ui_font_system")
		uiFam := v.UIFontName
		if uiFam == "" {
			uiFam = sysLabel
		}
		ui.Combobox(c, &uiFam, fonts.UIChoices(sysLabel)).Width(260).OnChange(func() {
			next := uiFam
			if next == sysLabel {
				next = ""
			}
			settings.Current().Set(func(vv *settings.Values) { vv.UIFontName = next })
		})
	})
	rowDivider(c, t)
	settingRow(c, t, i18n.T("settings.appearance.text.ui_scale"), i18n.T("gotta.settings.ui_scale_desc"), func() {
		ui.NumberInput(c, &s.uiBuf, fonts.MinUITextScale, fonts.MaxUITextScale, 0.02).Width(110).OnChange(func() {
			settings.Current().Set(func(vv *settings.Values) { vv.UITextScale = float32(s.uiBuf) })
		})
	})
	rowDivider(c, t)
	settingRow(c, t, i18n.T("settings.appearance.text.ui_zoom"), i18n.T("gotta.settings.ui_zoom_desc"), func() {
		ui.NumberInput(c, &s.zoomBuf, fonts.MinUIZoom, fonts.MaxUIZoom, 0.05).Width(110).OnChange(func() {
			settings.Current().Set(func(vv *settings.Values) { vv.UIZoom = float32(s.zoomBuf) })
		})
	})
}

func (s *SettingsPane) panesAndWindowSection(c *ui.Context) {
	t := c.Theme()
	v := settings.Current().Values()
	s.switchRow(c, t, i18n.T("settings.appearance.panes.dim_inactive"), i18n.T("gotta.settings.dim_desc"), v.DimInactivePanes, false,
		func(vv *settings.Values, b bool) { vv.DimInactivePanes = b })
	rowDivider(c, t)

	displayColor := s.divColor
	if !s.divOpen {
		if s.W != nil {
			displayColor = s.W.CurrentTheme().DividerColor
		} else {
			displayColor = t.Border
		}
	}
	settingRow(c, t, i18n.T("settings.appearance.panes.divider_color"), i18n.T("settings.appearance.panes.divider_color_hint"), func() {
		if v.PaneDividerColor != "" {
			rst := ui.Row(c).Size(24, 24).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.settings.follow_default"))
			fg := t.TextMuted
			if rst.Hovered() {
				rst = rst.Background(theme.PillHover(t))
				fg = t.Text
			}
			rst.OnClick(func() {
				settings.Current().Set(func(vv *settings.Values) { vv.PaneDividerColor = "" })
			}).Children(func() {
				ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(fg)
			})
		}
		ui.Text(c, theme.HexOf(displayColor)).Font(fonts.MonoStack("")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).SingleLine()
		sw := ui.Box(c).Width(24).Height(24).Radius(6).Border(1, theme.CardBorder(t)).
			Background(displayColor).Cursor(ui.CursorPointer)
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
	})
	rowDivider(c, t)
	settingRow(c, t, i18n.T("settings.appearance.panes.divider_width"), "", func() {
		ui.NumberInput(c, &s.divWidBuf, 1, 8, 1).Width(110).OnChange(func() {
			settings.Current().Set(func(vv *settings.Values) { vv.PaneDividerWidth = float32(s.divWidBuf) })
		})
	})
	rowDivider(c, t)
	settingRow(c, t, i18n.T("gotta.settings.chat_font_size"), i18n.T("gotta.settings.chat_font_size_desc"), func() {
		if v.ChatFontSize != fonts.DefaultChatSize && v.ChatFontSize > 0 {
			rst := ui.Row(c).Size(24, 24).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.settings.follow_default"))
			fg := t.TextMuted
			if rst.Hovered() {
				rst = rst.Background(theme.PillHover(t))
				fg = t.Text
			}
			rst.OnClick(func() {
				settings.Current().Set(func(vv *settings.Values) { vv.ChatFontSize = fonts.DefaultChatSize })
			}).Children(func() {
				ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(fg)
			})
		}
		ui.NumberInput(c, &s.chatFontBuf, fonts.MinChatSize, fonts.MaxChatSize, 1).Width(110).OnChange(func() {
			settings.Current().Set(func(vv *settings.Values) { vv.ChatFontSize = float32(s.chatFontBuf) })
		})
	})
	rowDivider(c, t)
	settingRow(c, t, i18n.T("gotta.settings.chat_width"), i18n.T("gotta.settings.chat_width_desc"), func() {
		ids := []string{"narrow", "normal", "wide", "wider", "full"}
		labels := []string{
			i18n.T("gotta.settings.chat_width_narrow"),
			i18n.T("gotta.settings.chat_width_normal"),
			i18n.T("gotta.settings.chat_width_wide"),
			i18n.T("gotta.settings.chat_width_wider"),
			i18n.T("gotta.settings.chat_width_full"),
		}
		curIdx := 1
		curW := strings.ToLower(strings.TrimSpace(v.ChatWidth))
		for i, id := range ids {
			if id == curW {
				curIdx = i
				break
			}
		}
		styledSegment(c, t, labels, curIdx, func(idx int) {
			if idx >= 0 && idx < len(ids) {
				picked := ids[idx]
				settings.Current().Set(func(vv *settings.Values) { vv.ChatWidth = picked })
			}
		})
	})
	rowDivider(c, t)
	settingRow(c, t, i18n.T("gotta.settings.prompt_suggest"), i18n.T("gotta.settings.prompt_suggest_desc"), func() {
		ids := []string{"auto", "llm", "off"}
		labels := []string{
			i18n.T("gotta.settings.prompt_suggest_auto"),
			i18n.T("gotta.settings.prompt_suggest_llm"),
			i18n.T("gotta.settings.prompt_suggest_off"),
		}
		curIdx := 0
		curMode := strings.ToLower(strings.TrimSpace(v.PromptSuggestions))
		for i, id := range ids {
			if id == curMode {
				curIdx = i
				break
			}
		}
		styledSegment(c, t, labels, curIdx, func(idx int) {
			if idx >= 0 && idx < len(ids) {
				picked := ids[idx]
				settings.Current().Set(func(vv *settings.Values) { vv.PromptSuggestions = picked })
			}
		})
	})
	rowDivider(c, t)
	s.switchRow(c, t, i18n.T("settings.appearance.cursor.blinking"), i18n.T("gotta.settings.cursor_blink_desc"), v.CursorBlink, false,
		func(vv *settings.Values, b bool) { vv.CursorBlink = b })
	rowDivider(c, t)
	settingRow(c, t, i18n.T("settings.appearance.window.opacity"), "", func() {
		op := float64(v.WindowOpacity)
		ui.Slider(c, &op, 20, 100).Width(140).OnChange(func() {
			settings.Current().Set(func(vv *settings.Values) { vv.WindowOpacity = float32(op) })
		})
		ui.Text(c, fmt.Sprintf("%.0f%%", op)).Width(38).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).SingleLine()
	})
	rowDivider(c, t)
	s.switchRow(c, t, i18n.T("settings.appearance.window.backdrop"), i18n.T("gotta.settings.backdrop_desc"), v.WindowBlur > 0, false,
		func(vv *settings.Values, b bool) {
			if b {
				vv.WindowBlur = 100
			} else {
				vv.WindowBlur = 0
			}
		})
	rowDivider(c, t)
	s.switchRow(c, t, i18n.T("gotta.settings.modal_blur"), i18n.T("gotta.settings.modal_blur_desc"), v.ModalBlur, false,
		func(vv *settings.Values, b bool) { vv.ModalBlur = b })
	rowDivider(c, t)
	settingRow(c, t, i18n.T("gotta.settings.render_mode"), i18n.T("gotta.settings.render_mode_desc"), func() {
		modeIdx := 0
		switch strings.ToLower(strings.TrimSpace(v.RenderMode)) {
		case "cpu":
			modeIdx = 1
		case "gpu":
			modeIdx = 2
		}
		styledSegment(c, t, []string{
			i18n.T("gotta.settings.render_auto"),
			i18n.T("gotta.settings.render_cpu"),
			i18n.T("gotta.settings.render_gpu"),
		}, modeIdx, func(i int) {
			next := "auto"
			switch i {
			case 1:
				next = "cpu"
			case 2:
				next = "gpu"
			}
			settings.Current().Set(func(vv *settings.Values) { vv.RenderMode = next })
		})
	})
	rowDivider(c, t)
	settingRow(c, t, i18n.T("gotta.settings.text_smoothing"), i18n.T("gotta.settings.text_smoothing_desc"), func() {
		smIdx := 0
		switch strings.ToLower(strings.TrimSpace(v.TextSmoothing)) {
		case "grayscale":
			smIdx = 1
		case "cleartype":
			smIdx = 2
		case "system":
			smIdx = 3
		}
		styledSegment(c, t, []string{
			i18n.T("gotta.settings.text_smooth_auto"),
			i18n.T("gotta.settings.text_smooth_grayscale"),
			i18n.T("gotta.settings.text_smooth_cleartype"),
			i18n.T("gotta.settings.text_smooth_system"),
		}, smIdx, func(i int) {
			next := "auto"
			switch i {
			case 1:
				next = "grayscale"
			case 2:
				next = "cleartype"
			case 3:
				next = "system"
			}
			_ = os.Setenv("MYGO_TEXT_SMOOTHING", next)
			settings.Current().Set(func(vv *settings.Values) { vv.TextSmoothing = next })
		})
	})
	rowDivider(c, t)
	s.switchRow(c, t, i18n.T("gotta.settings.sidebar_activity_mode"), i18n.T("gotta.settings.sidebar_activity_mode_desc"), v.SidebarActivityMode, false,
		func(vv *settings.Values, b bool) { vv.SidebarActivityMode = b })
	rowDivider(c, t)
	settingRow(c, t, i18n.T("gotta.settings.sidebar_activity_group"), i18n.T("gotta.settings.sidebar_activity_group_desc"), func() {
		grpIdx := 0
		if strings.EqualFold(strings.TrimSpace(v.SidebarActivityGroup), "session") {
			grpIdx = 1
		}
		styledSegment(c, t, []string{
			i18n.T("gotta.activity.group_priority"),
			i18n.T("gotta.activity.group_session"),
		}, grpIdx, func(i int) {
			mode := "priority"
			if i == 1 {
				mode = "session"
			}
			settings.Current().Set(func(vv *settings.Values) { vv.SidebarActivityGroup = mode })
		})
	})
}

// --- Terminal ----------------------------------------------------------------

func (s *SettingsPane) terminalWidgets(v settings.Values) []widget {
	return []widget{
		{
			terms:  "terminal startup restore session warn quit confirm close running 启动 恢复 退出 关闭",
			header: i18n.T("gotta.settings.cat_startup"),
			render: func(c *ui.Context) {
				t := c.Theme()
				s.switchRow(c, t, i18n.T("settings.features.session.restore"), i18n.T("gotta.settings.restore_desc"), v.RestoreSession, false,
					func(vv *settings.Values, b bool) { vv.RestoreSession = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.settings.lazy_restore"), i18n.T("gotta.settings.lazy_restore_desc"), v.LazyRestoreTerminals, !v.RestoreSession,
					func(vv *settings.Values, b bool) { vv.LazyRestoreTerminals = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("settings.features.quit_warning"), i18n.T("gotta.settings.quit_desc"), v.ConfirmQuit, false,
					func(vv *settings.Values, b bool) { vv.ConfirmQuit = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.features.confirm_close_running"), i18n.T("gotta.settings.close_running_desc"), v.ConfirmCloseSession, false,
					func(vv *settings.Values, b bool) { vv.ConfirmCloseSession = b })
			},
		},
		{
			terms:  "terminal copy on select audible bell 剪贴板 复制 响铃",
			header: i18n.T("gotta.settings.cat_terminal"),
			render: func(c *ui.Context) {
				t := c.Theme()
				s.switchRow(c, t, i18n.T("settings.features.copy_on_select"), i18n.T("gotta.settings.copy_select_desc"), v.CopyOnSelect, false,
					func(vv *settings.Values, b bool) { vv.CopyOnSelect = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("settings.features.bell.audible"), i18n.T("gotta.settings.bell_desc"), v.AudibleBell, false,
					func(vv *settings.Values, b bool) { vv.AudibleBell = b })
			},
		},
		{
			terms:  "terminal multiplexer mux tmux zellij outline 多路复用",
			header: i18n.T("gotta.features.category.mux"),
			render: func(c *ui.Context) {
				t := c.Theme()
				s.switchRow(c, t, i18n.T("gotta.features.mux_tmux"), i18n.T("gotta.settings.mux_tmux_desc"), v.MuxTmux, false,
					func(vv *settings.Values, b bool) { vv.MuxTmux = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.features.mux_zellij"), i18n.T("gotta.settings.mux_zellij_desc"), v.MuxZellij, false,
					func(vv *settings.Values, b bool) { vv.MuxZellij = b })
			},
		},
	}
}

// --- Agents ------------------------------------------------------------------

func (s *SettingsPane) agentsWidgets(v settings.Values) []widget {
	return []widget{
		{
			terms:  "agents default agent working send queue steer mcp gotta-ui agui widget 代理 默认 交互卡片",
			header: i18n.T("gotta.settings.cat_runtime"),
			render: func(c *ui.Context) {
				t := c.Theme()
				settingRow(c, t, i18n.T("gotta.settings.default_agent"), i18n.T("gotta.settings.default_agent_desc"), func() {
					cat := agentcli.Catalog()
					opts := make([]string, 0, len(cat))
					nameToID := make(map[string]string, len(cat))
					curLabel := ""
					for _, p := range cat {
						opts = append(opts, p.Name)
						nameToID[p.Name] = p.ID
						if strings.EqualFold(p.ID, v.DefaultAgent) || strings.EqualFold(p.Name, v.DefaultAgent) {
							curLabel = p.Name
						}
					}
					if curLabel == "" && len(opts) > 0 {
						curLabel = opts[0]
					}
					ui.Select(c, &curLabel, opts).Width(220).OnChange(func() {
						id := nameToID[curLabel]
						settings.Current().Set(func(vv *settings.Values) { vv.DefaultAgent = id })
					})
				})
				rowDivider(c, t)
				settingRow(c, t, i18n.T("gotta.features.agent_working_send"), i18n.T("gotta.settings.working_send_desc"), func() {
					qLbl := i18n.T("gotta.settings.send_queue_short")
					sLbl := i18n.T("gotta.settings.send_steer_short")
					idx := 0
					if strings.EqualFold(v.AgentWorkingSendMode, "steer") {
						idx = 1
					}
					styledSegment(c, t, []string{qLbl, sLbl}, idx, func(i int) {
						mode := "queue"
						if i == 1 {
							mode = "steer"
						}
						settings.Current().Set(func(vv *settings.Values) { vv.AgentWorkingSendMode = mode })
					})
				})
				rowDivider(c, t)
				settingRow(c, t, i18n.T("gotta.settings.agent_idle_sleep"), i18n.T("gotta.settings.agent_idle_sleep_desc"), func() {
					n := float64(v.AgentIdleSleepMinutes)
					if n < 0 {
						n = 0
					}
					if n > 60 {
						n = 60
					}
					ui.Slider(c, &n, 0, 60).Width(140).OnChange(func() {
						mins := int((n + 2.5) / 5) * 5
						settings.Current().Set(func(vv *settings.Values) { vv.AgentIdleSleepMinutes = mins })
					})
					lbl := i18n.T("gotta.settings.sleep_off")
					if v.AgentIdleSleepMinutes > 0 {
						lbl = i18n.T("gotta.settings.sleep_min", v.AgentIdleSleepMinutes)
					}
					ui.Text(c, lbl).Width(62).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).SingleLine()
				})
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.features.agent_expose_ui_mcp"), i18n.T("gotta.settings.ui_mcp_desc"), v.AgentExposeUIMCP, false,
					func(vv *settings.Values, b bool) { vv.AgentExposeUIMCP = b })
			},
		},
		{
			terms:  "daemon persistent background gui tabs web companion http api token osc 7577 resume policy strip dangerous flags remote ssh cli agent skill setup claude codex gemini opencode pi 持久化 守护 技能 标签 伴侣 监听 策略 高危",
			header: i18n.T("gotta.settings.cat_daemon"),
			render: func(c *ui.Context) {
				t := c.Theme()
				s.switchRow(c, t, i18n.T("gotta.features.daemon_enabled"), i18n.T("gotta.settings.daemon_enabled_desc"), v.DaemonEnabled, false,
					func(vv *settings.Values, b bool) { vv.DaemonEnabled = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.settings.daemon_gui_tabs"), i18n.T("gotta.settings.daemon_gui_tabs_desc"), v.DaemonDefaultForGUITabs, !v.DaemonEnabled,
					func(vv *settings.Values, b bool) { vv.DaemonDefaultForGUITabs = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.features.daemon_auto_resume"), i18n.T("gotta.settings.daemon_resume_desc"), v.DaemonAutoResume, !v.DaemonEnabled,
					func(vv *settings.Values, b bool) { vv.DaemonAutoResume = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.resume.strip_dangerous"), i18n.T("gotta.resume.strip_dangerous_desc"), v.ResumeStripDangerousFlags, !v.DaemonEnabled,
					func(vv *settings.Values, b bool) {
						vv.ResumeStripDangerousFlags = b
						stateDir := daemon.DefaultStateDir()
						if s.W != nil {
							stateDir = s.W.daemonStateDir()
						}
						syncResumePolicyFile(stateDir, b)
					})
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.features.daemon_remote_deploy"), i18n.T("gotta.settings.daemon_deploy_desc"), v.RemoteDaemonAutoDeploy, !v.DaemonEnabled,
					func(vv *settings.Values, b bool) { vv.RemoteDaemonAutoDeploy = b })
				rowDivider(c, t)
				settingRow(c, t, i18n.T("gotta.settings.web_companion_addr"), i18n.T("gotta.settings.web_companion_addr_desc"), func() {
					ti := ui.TextInput(c.Key("daemon-web-companion-addr"), &s.webCompanionBuf).
						Placeholder(i18n.T("gotta.companion.addr_placeholder")).
						Width(230)
					ti.OnChange(func() {
						val := strings.TrimSpace(s.webCompanionBuf)
						settings.Current().Set(func(vv *settings.Values) { vv.DaemonWebCompanionAddr = val })
					}).OnSubmit(func() {
						val := strings.TrimSpace(s.webCompanionBuf)
						settings.Current().Set(func(vv *settings.Values) { vv.DaemonWebCompanionAddr = val })
						if s.W != nil {
							s.W.ApplyWebCompanionAddr(val)
						}
					})
				})
				liveURL := ""
				tok := ""
				if s.W != nil {
					liveURL = s.W.LocalWebCompanionURL()
					tok = s.W.LocalDaemonToken()
				}
				ui.Row(c).FillWidth().MinHeight(34).Padding(2, 0, 8, 0).Gap(8).AlignItems(ui.Center).Children(func() {
					dot := t.TextMuted.Alpha(0.45)
					lbl := i18n.T("gotta.companion.stopped")
					if liveURL != "" {
						dot = theme.StatusDone(t)
						lbl = i18n.T("gotta.companion.running", liveURL)
					}
					ui.Box(c).Size(6, 6).Radius(3).Background(dot).Shrink(0)
					ui.Text(c, lbl).Font(fonts.MonoStack("")).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(t.TextMuted).Grow(1).SingleLine().Ellipsis("…")
					if liveURL != "" && s.W != nil {
						openBtn := ui.Row(c).Size(24, 24).Radius(theme.CurrentStyle().ControlRadius).
							Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).
							Tooltip(i18n.T("gotta.companion.open_url")).Label(i18n.T("gotta.companion.open_url"))
						fg := t.TextMuted
						if openBtn.Hovered() {
							openBtn = openBtn.Background(theme.PillHover(t))
							fg = t.Accent
						}
						urlCopy := liveURL
						openBtn.OnClick(func() {
							s.W.openExternalURL(urlCopy)
						}).Children(func() {
							ui.Icon(c, icons.Globe).Size(13, 13).TextColor(fg)
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
					if tok != "" && s.W != nil {
						cpBtn := ui.Row(c).Size(24, 24).Radius(theme.CurrentStyle().ControlRadius).
							Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).
							Tooltip(i18n.T("gotta.companion.copy_token")).Label(i18n.T("gotta.companion.copy_token"))
						fg := t.TextMuted
						if cpBtn.Hovered() {
							cpBtn = cpBtn.Background(theme.PillHover(t))
							fg = t.Text
						}
						tokCopy := tok
						cpBtn.OnClick(func() {
							s.W.writeClip(tokCopy)
							s.W.say(i18n.T("gotta.companion.token_copied"))
						}).Children(func() {
							ui.Icon(c, icons.Copy).Size(13, 13).TextColor(fg)
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
				})
				rowDivider(c, t)

				localUp, bgCount, remoteHosts, resumeCount := s.W.daemonStats()
				statLine := i18n.T("gotta.daemon.status_offline")
				dotCol := t.TextMuted.Alpha(0.5)
				if localUp {
					dm := s.W.daemonMgrFor()
					snap := dm.snaps["local"]
					statLine = i18n.T("gotta.daemon.status_running", snap.Info.PID, bgCount, remoteHosts, resumeCount)
					dotCol = theme.StatusDone(t)
				}
				ui.Row(c).FillWidth().MinHeight(48).Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(7, 7).Radius(4).Background(dotCol).Shrink(0)
					ui.Text(c, statLine).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).Grow(1).SingleLine().Ellipsis("…")

					dm := s.W.daemonMgrFor()
					installedSkills := 0
					for _, st := range dm.skills {
						if st.Current || st.Installed {
							installedSkills++
						}
					}
					if len(dm.skills) > 0 {
						chev := icons.ChevEnd
						if s.skillsOpen {
							chev = icons.ChevDown
						}
						skBtn := ui.Row(c).Height(26).Padding(0, 8).Gap(5).Radius(6).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if skBtn.Hovered() {
							skBtn = skBtn.Background(theme.PillHover(t))
						}
						skBtn.OnClick(func() {
							s.skillsOpen = !s.skillsOpen
						}).Children(func() {
							ui.Text(c, i18n.T("gotta.settings.skills_count", installedSkills, len(dm.skills))).
								FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).SingleLine()
							ui.Icon(c, chev).Size(10, 10).TextColor(t.TextMuted)
						})
					}
					if ui.Button(c, i18n.T("gotta.skill.setup_btn")).Clicked() {
						s.W.RunSkillSetup(nil)
					}
				})

				if s.skillsOpen {
					dm := s.W.daemonMgrFor()
					for _, st := range dm.skills {
						tag := i18n.T("gotta.skill.missing")
						col := t.TextMuted
						bg := t.Background
						if st.Current {
							tag = i18n.T("gotta.skill.installed")
							col = t.Success
							bg = t.Success.Alpha(0.14)
						} else if st.Installed {
							tag = i18n.T("gotta.skill.outdated")
							col = t.Warning
							bg = t.Warning.Alpha(0.14)
						}
						rowDivider(c, t)
						ui.Row(c).FillWidth().MinHeight(36).Padding(6, 4).Gap(10).AlignItems(ui.Center).Tooltip(st.Path).Children(func() {
							ui.Text(c, st.Name).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Text).Grow(1).SingleLine().Ellipsis("…")
							ui.Row(c).Padding(2, 8).Radius(5).Background(bg).Shrink(0).Children(func() {
								ui.Text(c, tag).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(col).SingleLine()
							})
						})
					}
				}
			},
		},
	}
}

// --- Editor ------------------------------------------------------------------

func (s *SettingsPane) editorWidgets(v settings.Values) []widget {
	out := []widget{
		{
			terms:  "editor project explorer git hidden files file sizes pin follow 锁定 文件 Git",
			header: i18n.T("gotta.settings.cat_files"),
			render: func(c *ui.Context) {
				t := c.Theme()
				s.switchRow(c, t, i18n.T("settings.editor.show_hidden_files"), "", v.EditorShowHiddenFiles, false,
					func(vv *settings.Values, b bool) { vv.EditorShowHiddenFiles = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.editor.show_file_sizes"), "", v.EditorShowFileSizes, false,
					func(vv *settings.Values, b bool) { vv.EditorShowFileSizes = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.settings.pin_explorer"), i18n.T("gotta.settings.pin_explorer_desc"), v.ExplorerFollowPinned, false,
					func(vv *settings.Values, b bool) { vv.ExplorerFollowPinned = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.settings.pin_git"), i18n.T("gotta.settings.pin_git_desc"), v.GitFollowPinned, false,
					func(vv *settings.Values, b bool) { vv.GitFollowPinned = b })
			},
		},
		{
			terms:  "editor code text font family size line height tab size soft wrap line numbers 编辑器字体 换行 行号",
			header: i18n.T("gotta.settings.cat_code"),
			render: func(c *ui.Context) {
				t := c.Theme()
				s.ensureFontsListed()
				settingRow(c, t, i18n.T("gotta.editor.font"), "", func() {
					followLabel := i18n.T("gotta.editor.font_follow_terminal")
					fam := v.EditorFontName
					if fam == "" {
						fam = followLabel
					}
					opts := append([]string{followLabel}, fonts.Choices()...)
					ui.Combobox(c, &fam, opts).Width(260).OnChange(func() {
						next := fam
						if next == followLabel {
							next = ""
						}
						settings.Current().Set(func(vv *settings.Values) { vv.EditorFontName = next })
					})
				})
				rowDivider(c, t)
				settingRow(c, t, i18n.T("gotta.editor.font_size"), "", func() {
					ui.NumberInput(c, &s.edFontBuf, fonts.MinEditorSize, fonts.MaxEditorSize, 1).Width(110).OnChange(func() {
						settings.Current().Set(func(vv *settings.Values) { vv.EditorFontSize = float32(s.edFontBuf) })
					})
				})
				rowDivider(c, t)
				settingRow(c, t, i18n.T("gotta.editor.line_height"), "", func() {
					ui.NumberInput(c, &s.edLineBuf, fonts.MinLineHeight, fonts.MaxLineHeight, 0.05).Width(110).OnChange(func() {
						settings.Current().Set(func(vv *settings.Values) { vv.EditorLineHeight = float32(s.edLineBuf) })
					})
				})
				rowDivider(c, t)
				settingRow(c, t, i18n.T("gotta.editor.tab_size_label"), "", func() {
					n := float64(v.EditorTabSize)
					ui.Slider(c, &n, 2, 8).Width(140).OnChange(func() {
						settings.Current().Set(func(vv *settings.Values) { vv.EditorTabSize = int(n + 0.5) })
					})
					ui.Text(c, fmt.Sprintf("%d", int(n+0.5))).Width(24).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).SingleLine()
				})
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.editor.soft_wrap"), "", v.EditorSoftWrap, false,
					func(vv *settings.Values, b bool) { vv.EditorSoftWrap = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("settings.editor.line_numbers"), "", v.EditorLineNumbers, false,
					func(vv *settings.Values, b bool) { vv.EditorLineNumbers = b })
				rowDivider(c, t)
				settingRow(c, t, i18n.T("gotta.editor.large_file_mb"), i18n.T("gotta.editor.large_file_mb_desc"), func() {
					n := float64(max(v.EditorLargeFileMB, 1))
					ui.Slider(c, &n, 1, 64).Width(140).OnChange(func() {
						settings.Current().Set(func(vv *settings.Values) { vv.EditorLargeFileMB = int(n + 0.5) })
					})
					ui.Text(c, fmt.Sprintf("%d MB", int(n+0.5))).Width(46).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted).SingleLine()
				})
			},
		},
	}
	if lspFeatureEnabled {
		out = append(out, widget{
			terms:  "editor lsp language server csharp python go rust inlay hints format on save lsp.toml gopls pyright rust-analyzer csharp-ls 语言服务器 补全 诊断",
			header: i18n.T("gotta.settings.cat_lsp"),
			render: func(c *ui.Context) {
				t := c.Theme()
				lspDis := !v.LSPEnabled
				s.switchRow(c, t, i18n.T("gotta.lsp.enable"), i18n.T("gotta.lsp.enable_desc"), v.LSPEnabled, false,
					func(vv *settings.Values, b bool) { vv.LSPEnabled = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.lsp.inlay_hints"), i18n.T("gotta.lsp.inlay_hints_desc"), v.LSPInlayHints, lspDis,
					func(vv *settings.Values, b bool) { vv.LSPInlayHints = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.lsp.format_on_save"), i18n.T("gotta.lsp.format_on_save_desc"), v.LSPFormatOnSave, lspDis,
					func(vv *settings.Values, b bool) { vv.LSPFormatOnSave = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.lsp.auto_start"), i18n.T("gotta.lsp.auto_start_desc"), v.LSPAutoStart, lspDis,
					func(vv *settings.Values, b bool) { vv.LSPAutoStart = b })
				rowDivider(c, t)
				s.renderLSPServersTable(c, t)
			},
		})
	}
	return out
}

func (s *SettingsPane) probeLSPServers(force bool) {
	if s.W == nil {
		return
	}
	if !force && (s.lspProbeStarted || s.lspProbing) {
		return
	}
	s.lspProbeStarted = true
	s.lspProbing = true
	s.lspProbeGen++
	gen := s.lspProbeGen
	w := s.W
	mgr := w.lspManager()
	s.lspProbedMgr = mgr
	root := w.focusedCWD()
	go func() {
		if force {
			w.ReloadLSPUserConfig()
		}
		found := mgr.AvailableServers(root)
		byID := make(map[string]lsp.DetectedServer, len(found))
		for _, d := range found {
			byID[d.Spec.ID] = d
		}
		w.post(func() {
			if s.lspProbeGen != gen || s.lspProbedMgr != mgr {
				return
			}
			s.lspDetected = byID
			s.lspProbing = false
			w.changed()
		})
	}()
}

func compactInstallSubline(prog lsp.InstallProgress) string {
	step := strings.TrimSpace(prog.Step)
	line := strings.TrimSpace(prog.LogLine)
	switch {
	case step != "" && line != "" && line != step:
		return step + " · " + line
	case line != "":
		return line
	case step != "":
		return step
	default:
		return strings.TrimSpace(prog.StrategyLabel)
	}
}

func formatInstallLogTooltip(prog lsp.InstallProgress) string {
	var parts []string
	if s := strings.TrimSpace(prog.Step); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(prog.Err); s != "" {
		parts = append(parts, s)
	}
	if len(prog.Logs) > 0 {
		start := max(0, len(prog.Logs)-8)
		parts = append(parts, strings.Join(prog.Logs[start:], "\n"))
	} else if s := strings.TrimSpace(prog.LogLine); s != "" && s != strings.TrimSpace(prog.Err) {
		parts = append(parts, s)
	}
	return strings.Join(parts, "\n")
}

func (s *SettingsPane) renderLSPServersTable(c *ui.Context, t *ui.Theme) {
	if s.W == nil {
		return
	}
	mgr := s.W.lspManager()
	if s.lspProbedMgr != mgr {
		s.lspProbedMgr = mgr
		s.lspProbeStarted = false
		s.lspProbing = false
		s.lspDetected = nil
		s.lspLastInstallState = nil
	}
	s.probeLSPServers(false)
	specs := mgr.Registry().All()

	// Build live status lookup by ServerID (preferring active/running/error).
	liveByID := map[string]lsp.ServerStatus{}
	for _, st := range mgr.Statuses() {
		prev, exists := liveByID[st.ServerID]
		if !exists || st.State == lsp.StateReady || st.State == lsp.StateIndexing ||
			(prev.State == lsp.StateStopped && st.State != lsp.StateStopped) {
			liveByID[st.ServerID] = st
		}
	}

	// Collect missing installable server IDs for the Install Missing header action.
	var missingInstallable []string
	anyInstalling := s.W.lspBatchInstalling()
	for _, spec := range specs {
		if spec.Disabled {
			continue
		}
		det, hasDet := s.lspDetected[spec.ID]
		prog := mgr.InstallStatus(spec.ID)
		if prog.State == lsp.InstallIdle && hasDet && det.InstallProgress != nil {
			prog = *det.InstallProgress
		}
		if prog.State == lsp.InstallRunning {
			anyInstalling = true
			continue
		}
		if hasDet && !det.Found && det.CanInstall && prog.State != lsp.InstallDone {
			missingInstallable = append(missingInstallable, spec.ID)
		}
	}

	// Header toolbar: Detected language servers + Install Missing icon + Refresh icon + Open lsp.toml button.
	ui.Row(c).FillWidth().MinHeight(40).Padding(8, 0, 6, 0).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("gotta.lsp.servers_title")).FontSize(fonts.Scale(fonts.SizeCaption)).
			FontWeight(600).TextColor(t.Text).Grow(1).SingleLine()

		// Slot 1: Install Missing icon-first button (or stable placeholder when all installed).
		switch {
		case anyInstalling:
			ui.Row(c).Size(26, 26).Radius(theme.CurrentStyle().ControlRadius).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
				Background(theme.StatusWorking(t).Alpha(0.12)).
				Tooltip(i18n.T("gotta.lsp.installing")).Label(i18n.T("gotta.lsp.installing")).
				Children(func() {
					ui.Spinner(c).Size(12, 12).TextColor(theme.StatusWorking(t))
				})
		case len(missingInstallable) > 0:
			instAllTip := i18n.T("gotta.lsp.install_missing_count", len(missingInstallable))
			instAllBtn := ui.Row(c).Size(26, 26).Radius(theme.CurrentStyle().ControlRadius).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(instAllTip).Label(i18n.T("gotta.lsp.install_missing"))
			bg := t.Accent.Alpha(0.10)
			if instAllBtn.Hovered() {
				bg = t.Accent.Alpha(0.20)
			}
			idsCopy := append([]string(nil), missingInstallable...)
			animPressScale(animHoverBg(instAllBtn, "bg", bg), "press", true).OnClick(func() {
				s.W.InstallMissingLSPServers(idsCopy)
			}).Children(func() {
				ui.Icon(c, icons.JumpDown).Size(13, 13).TextColor(t.Accent)
			})
		default:
			ui.Box(c).Size(0, 0)
		}

		// Slot 2: Refresh icon button.
		refBtn := ui.Row(c).Size(26, 26).Radius(theme.CurrentStyle().ControlRadius).
			Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
			Tooltip(i18n.T("gotta.lsp.refresh_servers")).Label(i18n.T("gotta.lsp.refresh_servers"))
		refBg := ui.Transparent
		refFg := t.TextMuted
		if refBtn.Hovered() {
			refBg = theme.PillHover(t)
			refFg = t.Text
		}
		animPressScale(animHoverBg(refBtn, "bg", refBg), "press", true).OnClick(func() {
			s.probeLSPServers(true)
		}).Children(func() {
			ui.Icon(c, icons.Refresh).Size(13, 13).TextColor(refFg)
		})

		// Slot 3: Edit lsp.toml button.
		if ui.Button(c, i18n.T("gotta.lsp.open_config")).Tooltip(i18n.T("gotta.lsp.open_config_tip")).Clicked() {
			s.W.OpenLSPConfig()
		}
	})

	visibleCount := 0
	for _, spec := range specs {
		if spec.Disabled {
			continue
		}
		visibleCount++
		spec := spec
		det, hasDet := s.lspDetected[spec.ID]
		live, hasLive := liveByID[spec.ID]

		prog := mgr.InstallStatus(spec.ID)
		if prog.State == lsp.InstallIdle && hasDet && det.InstallProgress != nil {
			prog = *det.InstallProgress
		}
		if s.lspLastInstallState == nil {
			s.lspLastInstallState = make(map[string]lsp.InstallState)
		}
		if prevState := s.lspLastInstallState[spec.ID]; prevState != prog.State {
			s.lspLastInstallState[spec.ID] = prog.State
			if prevState == lsp.InstallRunning && prog.State == lsp.InstallDone {
				s.probeLSPServers(true)
			}
		}

		installHint := spec.InstallHint
		if hasDet && det.InstallHint != "" {
			installHint = det.InstallHint
		}
		canInstall := hasDet && det.CanInstall
		installMethod := ""
		if hasDet {
			installMethod = det.InstallMethod
		}

		isInstalling := prog.State == lsp.InstallRunning
		isInstalled := !isInstalling && ((hasDet && det.Found) || prog.State == lsp.InstallDone)
		isInstallErr := !isInstalling && !isInstalled && prog.State == lsp.InstallError

		// Determine status indicator color, badge text, and subline.
		dotCol := t.TextMuted.Alpha(0.5)
		tagText := i18n.T("gotta.lsp.status_missing")
		tagFg := t.TextMuted
		tagBg := t.Text.Alpha(0.07)
		subtitle := installHint
		subTip := installHint
		subCol := t.TextMuted

		switch {
		case isInstalling:
			dotCol = theme.StatusWorking(t)
			if prog.Percent >= 0 {
				tagText = i18n.T("gotta.lsp.installing_pct", prog.Percent)
			} else {
				tagText = i18n.T("gotta.lsp.installing")
			}
			tagFg = theme.StatusWorking(t)
			tagBg = theme.StatusWorking(t).Alpha(0.15)
			subtitle = compactInstallSubline(prog)
			subTip = formatInstallLogTooltip(prog)
			if subTip == "" {
				subTip = subtitle
			}
		case isInstallErr:
			dotCol = theme.StatusError(t)
			tagText = i18n.T("gotta.lsp.status_install_error")
			tagFg = theme.StatusError(t)
			tagBg = theme.StatusError(t).Alpha(0.15)
			subtitle = strings.TrimSpace(prog.Err)
			if subtitle == "" {
				subtitle = compactInstallSubline(prog)
			}
			subTip = formatInstallLogTooltip(prog)
			if subTip == "" {
				subTip = subtitle
			}
			subCol = theme.StatusError(t)
		case isInstalled:
			dotCol = theme.BadgeTeal(t)
			tagText = i18n.T("gotta.lsp.status_installed")
			tagFg = theme.BadgeTealText(t)
			tagBg = theme.BadgeTeal(t)
			if hasDet && det.Command != "" {
				subtitle = det.Command
			} else if prog.ResolvedPath != "" {
				subtitle = prog.ResolvedPath
			}
			subTip = subtitle
		}

		if hasLive && !isInstalling {
			switch live.State {
			case lsp.StateReady:
				dotCol = theme.StatusDone(t)
				tagText = i18n.T("gotta.lsp.status_running")
				tagFg = theme.StatusDone(t)
				tagBg = theme.StatusDone(t).Alpha(0.15)
			case lsp.StateIndexing:
				dotCol = theme.StatusWorking(t)
				tagText = i18n.T("gotta.lsp.status_indexing")
				tagFg = theme.StatusWorking(t)
				tagBg = theme.StatusWorking(t).Alpha(0.15)
			case lsp.StateStarting:
				dotCol = theme.StatusWorking(t)
				tagText = i18n.T("gotta.lsp.status_starting")
				tagFg = theme.StatusWorking(t)
				tagBg = theme.StatusWorking(t).Alpha(0.15)
			case lsp.StateError:
				dotCol = theme.StatusError(t)
				tagText = i18n.T("gotta.lsp.status_error")
				tagFg = theme.StatusError(t)
				tagBg = theme.StatusError(t).Alpha(0.15)
				if live.Error != "" {
					subtitle = live.Error
					subTip = live.Error
					subCol = theme.StatusError(t)
				}
			}
		}

		srvID := spec.ID
		rowDivider(c, t)
		ui.Row(c).FillWidth().MinHeight(42).Padding(6, 4).Gap(8).AlignItems(ui.Center).Children(func() {
			// Slot 0: spinner while installing, status dot otherwise.
			if isInstalling {
				ui.Spinner(c).Size(11, 11).TextColor(dotCol).Shrink(0)
			} else {
				ui.Box(c).Size(7, 7).Radius(4).Background(dotCol).Shrink(0)
			}

			// Slot 1: server name + status/path/progress/error subline.
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
				name := spec.Name
				if name == "" {
					name = spec.ID
				}
				ui.Text(c, name).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
					TextColor(t.Text).SingleLine().Ellipsis("…")
				if subtitle != "" {
					ui.Text(c, subtitle).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(subCol).SingleLine().Ellipsis("…").Tooltip(subTip)
				} else {
					ui.Box(c).Size(0, 0)
				}
			})

			// Slot 2: status badge pill.
			ui.Row(c).Padding(2, 7).Radius(5).Background(tagBg).Shrink(0).Children(func() {
				ui.Text(c, tagText).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
					TextColor(tagFg).SingleLine()
			})

			// Slot 3: Cancel (while installing) / Retry Install (on error) / Install (when missing & CanInstall) / placeholder.
			switch {
			case isInstalling:
				cancelBtn := ui.Row(c).Size(24, 24).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(i18n.T("gotta.lsp.install_cancel")).Label(i18n.T("gotta.lsp.install_cancel"))
				cBg := ui.Transparent
				cFg := t.TextMuted
				if cancelBtn.Hovered() {
					cBg = theme.StatusError(t).Alpha(0.14)
					cFg = theme.StatusError(t)
				}
				animPressScale(animHoverBg(cancelBtn, "bg", cBg), "press", true).OnClick(func() {
					s.W.CancelInstallLSPServer(srvID)
				}).Children(func() {
					ui.Icon(c, icons.Close).Size(11, 11).TextColor(cFg)
				})
			case !isInstalled && canInstall:
				var tip string
				if isInstallErr {
					if installMethod != "" {
						tip = i18n.T("gotta.lsp.install_retry", installMethod)
					} else {
						tip = i18n.T("gotta.lsp.install_retry_short")
					}
				} else if installMethod != "" {
					tip = i18n.T("gotta.lsp.install_with", installMethod)
				} else {
					tip = i18n.T("gotta.lsp.install")
				}
				instBtn := ui.Row(c).Size(24, 24).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(tip).Label(tip)
				iBg := t.Accent.Alpha(0.10)
				iFg := t.Accent
				if isInstallErr {
					iBg = theme.StatusError(t).Alpha(0.10)
					iFg = theme.StatusError(t)
				}
				if instBtn.Hovered() {
					if isInstallErr {
						iBg = theme.StatusError(t).Alpha(0.20)
					} else {
						iBg = t.Accent.Alpha(0.20)
					}
				}
				animPressScale(animHoverBg(instBtn, "bg", iBg), "press", true).OnClick(func() {
					s.W.InstallLSPServer(srvID)
				}).Children(func() {
					ui.Icon(c, icons.JumpDown).Size(12, 12).TextColor(iFg)
				})
			default:
				ui.Box(c).Size(0, 0)
			}

			// Slot 4: Copy install command icon button (or placeholder).
			if installHint != "" {
				cpBtn := ui.Row(c).Size(24, 24).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(i18n.T("gotta.lsp.copy_install") + ": " + installHint).
					Label(i18n.T("gotta.lsp.copy_install"))
				cpBg := ui.Transparent
				cpFg := t.TextMuted
				if cpBtn.Hovered() {
					cpBg = theme.PillHover(t)
					cpFg = t.Text
				}
				hintCopy := installHint
				animPressScale(animHoverBg(cpBtn, "bg", cpBg), "press", true).OnClick(func() {
					s.W.writeClip(hintCopy)
					s.W.say(i18n.T("gotta.lsp.install_copied"))
				}).Children(func() {
					ui.Icon(c, icons.Copy).Size(12, 12).TextColor(cpFg)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}

			// Slot 5: Restart server icon button.
			rstBtn := ui.Row(c).Size(24, 24).Radius(theme.CurrentStyle().ControlRadius).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.lsp.restart_server")).Label(i18n.T("gotta.lsp.restart_server"))
			rstBg := ui.Transparent
			rstFg := t.TextMuted
			if rstBtn.Hovered() {
				rstBg = theme.PillHover(t)
				rstFg = t.Accent
			}
			animPressScale(animHoverBg(rstBtn, "bg", rstBg), "press", true).OnClick(func() {
				s.W.RestartLSPServer(srvID)
			}).Children(func() {
				ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(rstFg)
			})
		})
	}
	if visibleCount == 0 {
		ui.Row(c).FillWidth().Padding(8, 4).Children(func() {
			ui.Text(c, i18n.T("gotta.lsp.no_servers")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
		})
	}
}

// --- Notifications -----------------------------------------------------------

func (s *SettingsPane) notificationsWidgets(v settings.Values) []widget {
	n := v.Notifications
	dis := !n.Enabled
	return []widget{
		{
			terms:  "notifications desktop alert enable test 桌面通知 测试",
			header: i18n.T("gotta.settings.page_notifications"),
			render: func(c *ui.Context) {
				t := c.Theme()
				s.switchRow(c, t, i18n.T("gotta.settings.notify_enable"), i18n.T("gotta.settings.notify_enable_desc"), n.Enabled, false,
					func(vv *settings.Values, b bool) { vv.Notifications.Enabled = b })
				rowDivider(c, t)
				settingRow(c, t, i18n.T("gotta.settings.notify_test"), "", func() {
					if ui.Button(c, i18n.T("gotta.settings.send_test_btn")).Clicked() {
						notify.Send(notify.Event{
							Kind:  "turn_done",
							Title: "Gotta",
							Body:  i18n.T("gotta.settings.notify_test_sent"),
							Sound: n.Sound,
						})
						if s.W != nil {
							s.W.say(i18n.T("gotta.settings.notify_test_sent"))
						}
					}
				})
			},
		},
		{
			terms:  "notifications approval done error cli agent terminal osc badge count unread sound 审批 完成 出错 终端 代理 角标 未读 提示音",
			header: i18n.T("gotta.settings.notify_events"),
			render: func(c *ui.Context) {
				t := c.Theme()
				s.switchRow(c, t, i18n.T("gotta.settings.notify_approval"), "", n.OnApproval, dis,
					func(vv *settings.Values, b bool) { vv.Notifications.OnApproval = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.settings.notify_done"), "", n.OnTurnDone, dis,
					func(vv *settings.Values, b bool) { vv.Notifications.OnTurnDone = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.settings.notify_error"), "", n.OnError, dis,
					func(vv *settings.Values, b bool) { vv.Notifications.OnError = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.settings.notify_cli_agent"), i18n.T("gotta.settings.notify_cli_agent_desc"), n.OnCLIAgent, dis,
					func(vv *settings.Values, b bool) { vv.Notifications.OnCLIAgent = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.settings.notify_badge_count"), i18n.T("gotta.settings.notify_badge_count_desc"), n.BadgeCount, false,
					func(vv *settings.Values, b bool) { vv.Notifications.BadgeCount = b })
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.settings.notify_sound"), "", n.Sound, dis,
					func(vv *settings.Values, b bool) { vv.Notifications.Sound = b })
			},
		},
	}
}

// --- Keyboard shortcuts ------------------------------------------------------

var (
	sceneKeysQueryVal string
	sceneKeysQueryGen uint64
)

// SetKeysQuery sets the keys-page row filter from the scene hook.
func SetKeysQuery(q string) {
	sceneKeysQueryVal = q
	sceneKeysQueryGen++
}

func (s *SettingsPane) clearCapture() {
	s.capturing = ""
	s.wantCaptureFocus = false
	s.pendingChord = ""
	s.captureWarn = ""
}

func (s *SettingsPane) keysWidget(v settings.Values) widget {
	return widget{
		terms:  "keyboard shortcuts keybindings keymap keys edit reset clear conflict general tabs panes editor terminal window 快捷键 冲突",
		header: "",
		render: func(c *ui.Context) {
			t := c.Theme()
			vv := settings.Current().Values()

			ui.Row(c).FillWidth().Gap(8).Padding(10, 0, 10, 0).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Height(32).Grow(1).MaxWidth(360).Children(func() {
					ui.TextInput(c.Key("keys-search"), &s.keysQuery).Fill().
						Placeholder(i18n.T("settings.keybindings.search_placeholder")).
						FontSize(fonts.Scale(fonts.SizeItem)).
						Radius(7).Background(theme.InputBg(t)).Border(1, theme.CardBorder(t))
				})
				ui.Spacer(c)
				if len(vv.KeyOverrides) > 0 {
					btn := ui.Row(c).Size(28, 28).Radius(7).Justify(ui.Center).AlignItems(ui.Center).
						Border(1, theme.CardBorder(t)).Cursor(ui.CursorPointer).
						Tooltip(i18n.T("gotta.settings.reset_all_keys")).Label(i18n.T("gotta.settings.reset_all_keys"))
					fg := t.TextMuted
					if btn.Hovered() {
						btn = btn.Background(theme.PillHover(t))
						fg = t.Text
					}
					btn.OnClick(func() {
						settings.Current().Set(func(val *settings.Values) {
							val.KeyOverrides = map[string]string{}
						})
						s.conflict = ""
					}).Children(func() {
						ui.Icon(c, icons.Refresh).Size(13, 13).TextColor(fg)
					})
				}
			})

			// Precompute live duplicate chords so conflicts surface immediately.
			chordOwners := map[string]int{}
			for _, b := range keymap.Defaults {
				if !lspFeatureEnabled && isLSPOnlyAction(b.Action) {
					continue
				}
				ch := strings.ToLower(strings.TrimSpace(effectiveChord(b.Action)))
				if ch != "" {
					chordOwners[ch]++
				}
			}

			q := strings.ToLower(strings.TrimSpace(s.keysQuery))
			shown := 0
			for _, g := range keymap.Groups {
				var rows []keymap.Binding
				for _, b := range keymap.Defaults {
					if b.Group != g {
						continue
					}
					if !lspFeatureEnabled && isLSPOnlyAction(b.Action) {
						continue
					}
					if q != "" && !strings.Contains(strings.ToLower(b.Desc+" "+b.Label()+" "+b.Action+" "+effectiveChord(b.Action)), q) {
						continue
					}
					rows = append(rows, b)
				}
				if len(rows) == 0 {
					continue
				}
				shown += len(rows)
				ui.Text(c, i18n.T("gotta.keybindings.group."+g)).
					FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
					TextColor(t.TextMuted.Alpha(0.8)).Padding(16, 0, 6, 0)
				for i, b := range rows {
					if i > 0 {
						rowDivider(c, t)
					}
					ch := strings.ToLower(strings.TrimSpace(effectiveChord(b.Action)))
					clashes := ch != "" && chordOwners[ch] > 1
					s.keysRow(c, t, vv, b, clashes)
				}
			}
			if shown == 0 {
				ui.Text(c, i18n.T("gotta.settings.no_shortcuts")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted).Padding(8, 0)
			}
			if s.conflict != "" {
				ui.Text(c, s.conflict).TextColor(t.Danger).FontSize(fonts.Scale(fonts.SizeCaption)).Padding(8, 0, 0, 0)
			}
		},
	}
}

func renderKeycaps(c *ui.Context, t *ui.Theme, chord string) {
	chord = strings.TrimSpace(chord)
	if chord == "" {
		ui.Text(c, i18n.T("gotta.settings.key_unbind_hint")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted.Alpha(0.7)).SingleLine()
		return
	}
	parts := strings.Split(chord, "+")
	ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			ui.Row(c).Height(21).MinWidth(21).Padding(0, 6).Radius(5).
				Background(t.Background).Border(1, theme.CardBorder(t)).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, p).Font(fonts.MonoStack("")).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(t.Text).SingleLine()
			})
		}
	})
}

func (s *SettingsPane) keysRow(c *ui.Context, t *ui.Theme, vv settings.Values, b keymap.Binding, clashes bool) {
	ui.Row(c).Height(44).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, b.Label()).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.Text).Grow(1).SingleLine().Ellipsis("…")
		if clashes {
			ui.Row(c).Padding(1, 6).Radius(5).Background(t.Danger.Alpha(0.14)).Shrink(0).Children(func() {
				ui.Text(c, i18n.T("gotta.settings.conflict_tag")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(t.Danger).SingleLine()
			})
		}
		cur := effectiveChord(b.Action)
		if s.capturing == b.Action {
			ui.Text(c, i18n.T("settings.features.keys.press_shortcut")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Accent).SingleLine()
		} else {
			renderKeycaps(c, t, cur)
		}
		editBtn := ui.Row(c).Height(24).Padding(0, 8).Radius(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		editFg := t.TextMuted
		if editBtn.Hovered() {
			editBtn = editBtn.Background(theme.PillHover(t))
			editFg = t.Accent
		}
		editBtn.OnClick(func() {
			s.capturing = b.Action
			s.wantCaptureFocus = true
			s.pendingChord = ""
			s.captureWarn = ""
			s.conflict = ""
		}).Children(func() {
			ui.Text(c, i18n.T("gotta.keybindings.edit")).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(editFg).SingleLine()
		})
		if _, ok := vv.KeyOverrides[b.Action]; ok {
			r2 := ui.Row(c).Size(24, 24).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Tooltip(i18n.T("common.reset")).Label(i18n.T("common.reset"))
			fg := t.TextMuted
			if r2.Hovered() {
				r2 = r2.Background(theme.PillHover(t))
				fg = t.Text
			}
			r2.OnClick(func() {
				settings.Current().Set(func(val *settings.Values) {
					if val.KeyOverrides != nil {
						delete(val.KeyOverrides, b.Action)
					}
				})
				s.conflict = ""
			}).Children(func() {
				ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(fg)
			})
		}
	})
}

func (s *SettingsPane) captureKeysOverlay(c *ui.Context, t *ui.Theme) {
	actionLabel := s.capturing
	for _, b := range keymap.Defaults {
		if b.Action == s.capturing {
			actionLabel = b.Label()
			break
		}
	}
	ui.Overlay(c, func() {
		// Layer 1 (in-flow): optional backdrop blur controlled by appearance.window.modal_blur.
		modalBackdrop(c, func() {
			// Layer 2 (Absolute #1): dim scrim + click-outside cancel.
			layer := ui.Box(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Background(ui.RGBA(0, 0, 0, modalScrimAlpha(0.38))).Focusable().
				OnClick(func() {
					s.clearCapture()
				}).
				HandleInput(func(ev ui.InputEvent) bool {
					if ev.Kind != ui.InputKeyDown {
						return false
					}
					if ev.Key == ui.KeyEscape && ev.Mods == 0 {
						s.clearCapture()
						return true
					}
					if (ev.Key == ui.KeyBackspace || ev.Key == ui.KeyDelete) && ev.Mods == 0 {
						action := s.capturing
						s.clearCapture()
						s.conflict = ""
						settings.Current().Set(func(vv *settings.Values) {
							if vv.KeyOverrides == nil {
								vv.KeyOverrides = make(map[string]string)
							}
							vv.KeyOverrides[action] = ""
						})
						return true
					}
					chord := chordOf(ev)
					if chord == "" {
						return true
					}
					action := s.capturing
					var conflictWith string
					for _, b := range keymap.Defaults {
						if !lspFeatureEnabled && isLSPOnlyAction(b.Action) {
							continue
						}
						if b.Action != action && strings.EqualFold(chord, effectiveChord(b.Action)) {
							conflictWith = b.Label()
							break
						}
					}
					if conflictWith != "" && !strings.EqualFold(s.pendingChord, chord) {
						s.pendingChord = chord
						s.captureWarn = i18n.T("gotta.settings.key_conflict_block", conflictWith)
						return true
					}
					s.clearCapture()
					s.conflict = ""
					if conflictWith != "" {
						s.conflict = i18n.T("gotta.keybindings.conflict", chord, conflictWith)
					}
					settings.Current().Set(func(vv *settings.Values) {
						if vv.KeyOverrides == nil {
							vv.KeyOverrides = make(map[string]string)
						}
						vv.KeyOverrides[action] = chord
					})
					return true
				})
			if s.wantCaptureFocus {
				layer.Focus()
				s.wantCaptureFocus = false
			}
			// Layer 3 (Absolute #2): sharp unblurred modal card.
			ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).
				Justify(ui.Center).AlignItems(ui.Center).PassThrough().Children(func() {
				card := ui.Column(c).MinWidth(360).MaxWidth(460).Padding(24, 28).Gap(12).Radius(14).
					Background(t.Surface).Border(1, theme.CardBorder(t)).
					Shadow(0, 18, 42, 0, ui.RGBA(0, 0, 0, 0.45)).AlignItems(ui.Center)
				card.OnClick(func() {}).Children(func() {
					ui.Text(c, actionLabel).FontSize(fonts.Scale(fonts.SizeSubtitle)).FontWeight(600).TextColor(t.Text).SingleLine()
					if s.pendingChord != "" {
						renderKeycaps(c, t, s.pendingChord)
					} else {
						ui.Text(c, i18n.T("settings.features.keys.press_shortcut")).
							FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.Accent).SingleLine()
					}
					if s.captureWarn != "" {
						ui.Text(c, s.captureWarn).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.Warning).Wrap()
					}
					ui.Text(c, i18n.T("gotta.settings.key_capture_hint")).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(t.TextMuted).SingleLine()
				})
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
	// Allow standalone function keys (F1..F12); other keys require a modifier.
	isFn := strings.HasPrefix(name, "F") && len(name) >= 2 && name[1] >= '0' && name[1] <= '9'
	if len(parts) == 0 && !isFn {
		return ""
	}
	if len(parts) == 0 {
		return name
	}
	return strings.Join(parts, "+") + "+" + name
}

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
		"Space": ui.KeySpace, "Backspace": ui.KeyBackspace, "Delete": ui.KeyDelete,
		"Home": ui.KeyHome, "End": ui.KeyEnd,
		"PageUp": ui.KeyPageUp, "PageDown": ui.KeyPageDown,
		"Enter": ui.KeyEnter, "Tab": ui.KeyTab, "Escape": ui.KeyEscape,
		"Left": ui.KeyLeft, "Right": ui.KeyRight, "Up": ui.KeyUp, "Down": ui.KeyDown,
		"F1": ui.KeyF1, "F2": ui.KeyF2, "F3": ui.KeyF3, "F4": ui.KeyF4,
		"F5": ui.KeyF5, "F6": ui.KeyF6, "F7": ui.KeyF7, "F8": ui.KeyF8,
		"F9": ui.KeyF9, "F10": ui.KeyF10, "F11": ui.KeyF11, "F12": ui.KeyF12,
		",": ui.KeyComma, ".": ui.KeyPeriod, "-": ui.KeyMinus, "=": ui.KeyEqual,
		"[": ui.KeyBracketLeft, "]": ui.KeyBracketRight,
		"/": ui.KeySlash, ";": ui.KeySemicolon, "'": ui.KeyQuote,
		`\`: ui.KeyBackslash, "`": ui.KeyBackquote,
	} {
		if k == kk {
			return name
		}
	}
	return ""
}

// --- About -------------------------------------------------------------------

func (s *SettingsPane) aboutWidgets(v settings.Values) []widget {
	curVer := config.CurrentVersion()
	activeCh := updater.EffectiveChannel(v.UpdateChannel, curVer)
	return []widget{
		{
			terms:  "about version gotta updates channel beta stable mirror 检查更新 自动更新 测试版 渠道 镜像",
			header: "",
			render: func(c *ui.Context) {
				t := c.Theme()
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Padding(12, 0, 14, 0).Children(func() {
					ui.Column(c).Grow(1).Gap(3).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, "Gotta").FontSize(fonts.Scale(fonts.SizeDisplay)).Bold().TextColor(t.Text)
							ui.Text(c, "v"+curVer).Font(fonts.MonoStack("")).FontSize(fonts.Scale(fonts.SizeItem)).TextColor(t.TextMuted)
							if updater.IsPrerelease(curVer) {
								updateBetaPill(c, "about-ver-beta")
							}
						})
						ui.Text(c, i18n.T("gotta.settings.about_tagline")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
					})
				})
				rowDivider(c, t)
				s.switchRow(c, t, i18n.T("gotta.update.auto_check"), "", v.AutoCheckUpdates, false,
					func(vv *settings.Values, b bool) { vv.AutoCheckUpdates = b })
				rowDivider(c, t)
				hintKey := "gotta.update.channel_stable_hint"
				if activeCh == updater.ChannelBeta {
					hintKey = "gotta.update.channel_beta_hint"
				}
				settingRow(c, t, i18n.T("gotta.update.channel"), i18n.T(hintKey), func() {
					updateChannelSegment(c, "about-upd-ch", activeCh, func(ch updater.Channel) {
						setUpdateChannel(ch, true)
					})
				})
				rowDivider(c, t)
				settingRow(c, t, i18n.T("gotta.update.mirror_label"), i18n.T("gotta.update.mirror_hint"), func() {
					ti := ui.TextInput(c.Key("about-upd-mirror"), &s.mirrorBuf).
						Placeholder(i18n.T("gotta.update.mirror_placeholder")).
						Width(280)
					ti.OnChange(func() {
						val := strings.TrimSpace(s.mirrorBuf)
						settings.Current().Set(func(vv *settings.Values) { vv.UpdateMirror = val })
						updater.Default().NotifyConfigChanged()
					})
				})
				snap := updater.Default().Snapshot()
				ui.Column(c.Key("about-upd-card")).FillWidth().
					Background(t.Background).Border(1, theme.ChromeDivider(t)).
					Radius(9).Padding(12, 16).Margin(10, 0, 14, 0).Children(func() {
					if s.W != nil {
						s.W.renderUpdateStatusAndActions(c, snap, curVer, activeCh, false)
					} else {
						var tmp Workspace
						tmp.renderUpdateStatusAndActions(c, snap, curVer, activeCh, false)
					}
				})
			},
		},
		{
			terms:  "about credits licenses mit isc cc0 致谢 开源 许可",
			header: "",
			render: func(c *ui.Context) {
				t := c.Theme()
				licenses := []string{
					"Windows Terminal — ConPTY (MIT)",
					"Hack — terminal font (MIT / Bitstream Vera)",
					"Gotta Symbols — Cascadia + Nerd Fonts (OFL / MIT)",
					"MyGo — native UI framework (MIT)",
					"Ghostty — libghostty-vt (MIT)",
					"Lucide — icons (ISC)",
					"Simple Icons — brand icons (CC0)",
				}
				hdr := ui.Row(c).FillWidth().MinHeight(46).Padding(8, 0).Gap(8).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				hdr.OnClick(func() {
					s.creditsOpen = !s.creditsOpen
				}).Children(func() {
					ui.Text(c, i18n.T("gotta.settings.credits_title")).FontSize(fonts.Scale(fonts.SizeBody)).TextColor(t.Text).Grow(1)
					ui.Text(c, fmt.Sprintf("%d", len(licenses))).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(t.TextMuted).SingleLine()
					chev := icons.ChevEnd
					if s.creditsOpen {
						chev = icons.ChevDown
					}
					ui.Icon(c, chev).Size(12, 12).TextColor(t.TextMuted)
				})
				if s.creditsOpen {
					for _, line := range licenses {
						rowDivider(c, t)
						ui.Row(c).FillWidth().Padding(9, 0).Children(func() {
							ui.Text(c, line).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(t.TextMuted)
						})
					}
				}
			},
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
