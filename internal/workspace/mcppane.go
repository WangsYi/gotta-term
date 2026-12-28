package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/mcphub"
	"gotta/internal/settings"
	"gotta/internal/theme"
)

const (
	mcpTabOverview = "overview"
	mcpTabTools    = "tools"
	mcpTabCalls    = "calls"
	mcpTabLogs     = "logs"
	mcpTabSettings = "settings"

	mcpHubServerID = "gotta-hub"
)

// MCPHubPane manages Gotta's built-in Loopback MCP Server and user-configured
// external MCP servers injected across all structured agents.
type MCPHubPane struct {
	W         *Workspace
	newName   string
	newCmd    string
	scroll    ui.ScrollState
	importing bool

	selected  string // mcpHubServerID or external ServerConfig.Name
	activeTab string // mcpTabOverview | mcpTabTools | mcpTabCalls | mcpTabLogs | mcpTabSettings

	// Probe state keyed by server name.
	probing map[string]bool
	probes  map[string]mcphub.ProbeResult

	// Inline Edit Server form state (Settings tab).
	editFor      string
	editCmdOrURL string
	editEnv      string
	editHeaders  string
	editAuthType string
	editOAuth    string
	editDisabled map[string]bool

	// Inline feedback banner.
	bannerErr string
	bannerOK  string
}

func NewMCPHubPane(w *Workspace) *MCPHubPane {
	return &MCPHubPane{
		W:         w,
		selected:  mcpHubServerID,
		activeTab: mcpTabOverview,
		probing:   map[string]bool{},
		probes:    map[string]mcphub.ProbeResult{},
	}
}

func (m *MCPHubPane) Title() string { return i18n.T("gotta.mcp.title") }
func (m *MCPHubPane) CWD() string   { return "" }
func (m *MCPHubPane) Close()        {}
func (m *MCPHubPane) Exited() bool  { return false }
func (m *MCPHubPane) OnExit(func()) {}

func (m *MCPHubPane) setErr(msg string) {
	m.bannerErr = strings.TrimSpace(msg)
	m.bannerOK = ""
	if m.W != nil {
		m.W.changed()
	}
}

func (m *MCPHubPane) setOK(msg string) {
	m.bannerOK = strings.TrimSpace(msg)
	m.bannerErr = ""
	if m.W != nil {
		m.W.changed()
	}
}

func (m *MCPHubPane) clearBanners() {
	m.bannerErr = ""
	m.bannerOK = ""
	if m.W != nil {
		m.W.changed()
	}
}

// OpenMCPHubPage opens or focuses the singleton MCP Hub management tab.
func (w *Workspace) OpenMCPHubPage() {
	w.ensureMCPHub()
	for i, t := range w.Tabs {
		if t == nil {
			continue
		}
		for _, n := range t.Leaves() {
			if _, ok := n.Leaf.(*MCPHubPane); ok {
				t.Focused = n
				w.Activate(i)
				return
			}
		}
	}
	mp := NewMCPHubPane(w)
	t := NewTabWith(mp)
	t.Space = w.spaceForTab(w.curSpaceKey(), t)
	w.Tabs = append(w.Tabs, t)
	w.Activate(len(w.Tabs) - 1)
	w.changed()
}

// OpenMCPDemo populates realistic external MCP servers, live calls, and logs
// against the loopback MCP Hub and opens MCPHubPane (scene hook).
func (w *Workspace) OpenMCPDemo() {
	hub := w.ensureMCPHub()
	st := w.ensureMCPStore()
	_ = st.AddOrUpdate(mcphub.ServerConfig{
		Name:      "context7",
		Transport: "stdio",
		Command:   "npx",
		Args:      []string{"-y", "@upstash/context7-mcp"},
		PresetID:  "context7",
		AuthType:  "none",
		Enabled:   true,
		Source:    "gotta",
	})
	_ = st.AddOrUpdate(mcphub.ServerConfig{
		Name:        "github",
		Transport:   "http",
		URL:         "https://api.githubcopilot.com/mcp/",
		PresetID:    "github",
		AuthType:    "oauth",
		OAuthStatus: "connected",
		Enabled:     true,
		Source:      "gotta",
	})
	w.OpenMCPHubPage()
	url := hub.URL()
	tok := hub.Token()
	if url != "" {
		go func() {
			body, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "tools/list",
			})
			req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, bytes.NewReader(body))
			if err != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			if tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
			}
			resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
			if err == nil && resp != nil {
				_ = resp.Body.Close()
			}
			w.post(func() { w.changed() })
		}()
	}
	w.changed()
}

func (m *MCPHubPane) addServerSubmit() {
	name := strings.TrimSpace(m.newName)
	raw := strings.TrimSpace(m.newCmd)
	if name == "" || raw == "" {
		return
	}
	cfg := mcphub.ServerConfig{Name: name, Enabled: true, Source: "gotta", AuthType: "none"}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		cfg.Transport = "http"
		cfg.URL = raw
	} else {
		fields := strings.Fields(raw)
		cfg.Transport = "stdio"
		cfg.Command = fields[0]
		if len(fields) > 1 {
			cfg.Args = fields[1:]
		}
	}
	if err := m.W.ensureMCPStore().AddOrUpdate(cfg); err != nil {
		m.setErr(err.Error())
		return
	}
	m.newName = ""
	m.newCmd = ""
	m.selected = name
	m.clearBanners()
}

func (m *MCPHubPane) installPreset(p mcphub.MCPPreset) {
	cfg := p.ToServerConfig()
	if err := m.W.ensureMCPStore().AddOrUpdate(cfg); err != nil {
		m.setErr(err.Error())
		return
	}
	m.selected = cfg.Name
	m.activeTab = mcpTabSettings
	m.loadEditorFor(cfg)
	m.clearBanners()
}

func (m *MCPHubPane) discoverExternalAsync() {
	if m.importing {
		return
	}
	m.importing = true
	w := m.W
	st := w.ensureMCPStore()
	w.changed()
	go func() {
		found := mcphub.DiscoverExternal()
		existing := map[string]bool{}
		for _, cur := range st.List() {
			existing[strings.ToLower(strings.TrimSpace(cur.Name))] = true
		}
		var firstErr error
		added := 0
		for _, sc := range found {
			key := strings.ToLower(strings.TrimSpace(sc.Name))
			if key == "" || existing[key] {
				continue
			}
			existing[key] = true
			if err := st.AddOrUpdate(sc); err != nil {
				if firstErr == nil {
					firstErr = err
				}
			} else {
				added++
			}
		}
		w.post(func() {
			m.importing = false
			if firstErr != nil {
				m.setErr(firstErr.Error())
				return
			}
			if len(found) == 0 {
				m.setOK(i18n.T("gotta.mcp.no_external_found"))
				w.say(i18n.T("gotta.mcp.no_external_found"))
			} else {
				msg := i18n.T("gotta.mcp.imported_count", added)
				m.setOK(msg)
				w.say(msg)
			}
		})
	}()
}

func (m *MCPHubPane) probeServerAsync(srv mcphub.ServerConfig) {
	if m.probing == nil {
		m.probing = map[string]bool{}
	}
	if m.probes == nil {
		m.probes = map[string]mcphub.ProbeResult{}
	}
	if m.probing[srv.Name] {
		return
	}
	m.probing[srv.Name] = true
	w := m.W
	hub := w.ensureMCPHub()
	w.changed()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		res := hub.Probe(ctx, srv)
		w.post(func() {
			m.probing[srv.Name] = false
			m.probes[srv.Name] = res
			if !res.OK {
				m.setErr(fmt.Sprintf("%s: %s", srv.Name, res.Err))
			} else {
				m.setOK(fmt.Sprintf("%s · %d ms · %d", srv.Name, res.LatencyMs, len(res.Tools)))
			}
		})
	}()
}

func formatKVLines(mp map[string]string, sep string) string {
	if len(mp) == 0 {
		return ""
	}
	keys := make([]string, 0, len(mp))
	for k := range mp {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+sep+mp[k])
	}
	return strings.Join(lines, "\n")
}

func parseKVLines(raw, sep string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, sep)
		if !ok && sep != "=" {
			k, v, ok = strings.Cut(line, "=")
		}
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if k != "" {
			out[k] = strings.TrimSpace(v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (m *MCPHubPane) loadEditorFor(sc mcphub.ServerConfig) {
	m.editFor = sc.Name
	if sc.Transport == "http" {
		m.editCmdOrURL = sc.URL
	} else {
		parts := append([]string{sc.Command}, sc.Args...)
		m.editCmdOrURL = strings.TrimSpace(strings.Join(parts, " "))
	}
	m.editEnv = formatKVLines(sc.Env, "=")
	m.editHeaders = formatKVLines(sc.Headers, ": ")
	auth := strings.ToLower(strings.TrimSpace(sc.AuthType))
	if auth != "bearer" && auth != "oauth" {
		auth = "none"
	}
	m.editAuthType = auth
	m.editOAuth = sc.OAuthStatus
	m.editDisabled = map[string]bool{}
	for _, id := range sc.DisabledAgents {
		m.editDisabled[strings.ToLower(strings.TrimSpace(id))] = true
	}
}

func (m *MCPHubPane) saveEditorFor(orig mcphub.ServerConfig) {
	cfg := orig
	raw := strings.TrimSpace(m.editCmdOrURL)
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		cfg.Transport = "http"
		cfg.URL = raw
		cfg.Command = ""
		cfg.Args = nil
	} else if raw != "" {
		fields := strings.Fields(raw)
		cfg.Transport = "stdio"
		cfg.Command = fields[0]
		cfg.Args = fields[1:]
		cfg.URL = ""
	}
	cfg.Env = parseKVLines(m.editEnv, "=")
	cfg.Headers = parseKVLines(m.editHeaders, ":")
	cfg.AuthType = m.editAuthType
	cfg.OAuthStatus = m.editOAuth
	var dis []string
	for id, off := range m.editDisabled {
		if off {
			dis = append(dis, id)
		}
	}
	sort.Strings(dis)
	cfg.DisabledAgents = dis
	if err := m.W.ensureMCPStore().AddOrUpdate(cfg); err != nil {
		m.setErr(err.Error())
		return
	}
	m.setOK(cfg.Name)
}

func (m *MCPHubPane) findExternal(servers []mcphub.ServerConfig, name string) (mcphub.ServerConfig, bool) {
	for _, sc := range servers {
		if sc.Name == name {
			return sc, true
		}
	}
	return mcphub.ServerConfig{}, false
}

func (m *MCPHubPane) renderBanner(c *ui.Context, u *ui.Theme) {
	if m.bannerErr == "" && m.bannerOK == "" {
		ui.Box(c).Size(0, 0)
		return
	}
	isErr := m.bannerErr != ""
	txt := m.bannerOK
	bg := theme.DiffAddBg(u)
	fg := theme.DiffAddFg(u)
	if isErr {
		txt = m.bannerErr
		bg = theme.RiskDestructiveBg(u)
		fg = theme.RiskDestructiveFg(u)
	}
	ui.Row(c).FillWidth().Padding(8, 12).Gap(8).Radius(8).
		Background(bg).Border(1, fg.Alpha(0.35)).AlignItems(ui.Center).Children(func() {
		ui.Text(c, txt).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(fg).Grow(1).MinWidth(0).Wrap()
		xBtn := ui.Row(c).Size(20, 20).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Shrink(0)
		if xBtn.Hovered() {
			xBtn = xBtn.Background(fg.Alpha(0.12))
		}
		xBtn.OnClick(func() { m.clearBanners() }).Children(func() {
			ui.Icon(c, icons.Close).Size(11, 11).TextColor(fg)
		})
	})
}

func (m *MCPHubPane) renderTabPill(c *ui.Context, u *ui.Theme, id, label string) {
	active := m.activeTab == id
	bg := ui.Transparent
	fg := u.TextMuted
	bd := ui.Transparent
	if active {
		bg = theme.PillActive(u)
		fg = u.Text
		bd = theme.PillActiveBorder(u)
	}
	btn := ui.Row(c).Key("mcptab:"+id).Height(26).Padding(0, 10).Radius(6).
		Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
	if !active && btn.Hovered() {
		btn = btn.Background(theme.PillHover(u))
		fg = u.Text
	}
	btn.OnClick(func() {
		m.activeTab = id
		m.W.changed()
	}).Children(func() {
		ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
			TextColor(fg).SingleLine()
	})
}

// View renders the Loopback MCP Hub & External MCP Marketplace page.
func (m *MCPHubPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	return ui.Scroll(c).TrackScroll(&m.scroll).Fill().Background(theme.PaneCardBg(u)).Children(func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(960).Padding(22, 28, 30, 28).Gap(16).Children(func() {
				m.renderContent(c, u, false)
			})
		})
	})
}

func (m *MCPHubPane) renderContent(c *ui.Context, u *ui.Theme, embedded bool) {
	hub := m.W.ensureMCPHub()
	tools := hub.Tools()
	servers := m.W.ensureMCPStore().List()

	if m.selected == "" {
		m.selected = mcpHubServerID
	}
	if m.activeTab == "" {
		m.activeTab = mcpTabOverview
	}
	var selExt *mcphub.ServerConfig
	if m.selected != mcpHubServerID {
		if sc, ok := m.findExternal(servers, m.selected); ok {
			selExt = &sc
		} else {
			m.selected = mcpHubServerID
		}
	}

	ui.Column(c).FillWidth().Gap(16).Children(func() {
				// Header + 1-click Discover External Configs (async off UI thread)
				ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
						if !embedded {
							ui.Text(c, i18n.T("gotta.mcp.title")).FontSize(fonts.Scale(fonts.SizeTitle)).
								FontWeight(600).TextColor(u.Text).SingleLine()
						}
						ui.Text(c, i18n.T("gotta.mcp.subtitle")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted).Wrap()
					})
					impBtn := ui.Row(c).Height(30).Padding(0, 12).Gap(6).Radius(7).
						Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if impBtn.Hovered() {
						impBtn = impBtn.Background(theme.PillHover(u))
					}
					impLbl := i18n.T("gotta.mcp.import_ext")
					if m.importing {
						impLbl = i18n.T("gotta.mcp.testing")
					}
					impBtn.OnClick(func() { m.discoverExternalAsync() }).Children(func() {
						ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(u.Accent)
						ui.Text(c, impLbl).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.Text).SingleLine()
					})
				})

				m.renderBanner(c, u)

				// Server selector list: built-in loopback + configured external servers
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					// Built-in Loopback row
					hubSel := m.selected == mcpHubServerID
					hubBg := theme.ComposerBg(u)
					hubBd := theme.CardBorder(u)
					if hubSel {
						hubBg = theme.PillActive(u)
						hubBd = theme.PillActiveBorder(u)
					}
					st := theme.CurrentStyle()
					hubRow := ui.Row(c).Key("srv:hub").FillWidth().Padding(10, 14).Gap(10).Radius(st.CardRadius).
						Background(hubBg).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if hubSel || st.CardBorderWidth > 0 {
						hubRow = hubRow.Border(1, hubBd)
					}
					if a := cardShadowAlpha(u, st); a > 0 {
						hubRow = hubRow.Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, a*0.6))
					}
					hubRow.OnClick(func() {
						m.selected = mcpHubServerID
						m.W.changed()
					}).Children(func() {
						renderStatusDot(c, u, "done")
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, i18n.T("gotta.mcp.hub_status")).FontSize(fonts.Scale(fonts.SizeItem)).
								FontWeight(600).TextColor(u.Text).SingleLine()
							ui.Text(c, hub.URL()).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(theme.BadgeTeal(u)).SingleLine().Ellipsis("…")
						})
						exposeUI := settings.Current().Values().AgentExposeUIMCP
						uiLbl := i18n.T("gotta.mcp.ui_bridge_off")
						uiBg := theme.InputBg(u)
						uiBd := theme.CardBorder(u)
						uiFg := u.TextMuted
						if exposeUI {
							uiLbl = i18n.T("gotta.mcp.ui_bridge_on")
							uiBg = theme.BadgeTeal(u).Alpha(0.14)
							uiBd = theme.BadgeTeal(u).Alpha(0.35)
							uiFg = theme.BadgeTeal(u)
						}
						uiBtn := ui.Row(c).Height(22).Padding(0, 8).Radius(5).
							Background(uiBg).Border(1, uiBd).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
							Tooltip(i18n.T("gotta.mcp.ui_bridge_tip"))
						if uiBtn.Hovered() {
							uiBtn = uiBtn.Background(theme.PillHover(u))
						}
						uiBtn.OnClick(func() {
							next := !settings.Current().Values().AgentExposeUIMCP
							settings.Current().Set(func(vv *settings.Values) { vv.AgentExposeUIMCP = next })
							if m.W != nil {
								m.W.changed()
							}
						}).Children(func() {
							ui.Text(c, uiLbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(uiFg).SingleLine()
						})
						exposeBr := settings.Current().Values().AgentExposeBrowserMCP
						brLbl := i18n.T("gotta.mcp.browser_bridge_off")
						brBg := theme.InputBg(u)
						brBd := theme.CardBorder(u)
						brFg := u.TextMuted
						if exposeBr {
							brLbl = i18n.T("gotta.mcp.browser_bridge_on")
							brBg = theme.BadgeTeal(u).Alpha(0.14)
							brBd = theme.BadgeTeal(u).Alpha(0.35)
							brFg = theme.BadgeTeal(u)
						}
						brBtn := ui.Row(c).Height(22).Padding(0, 8).Radius(5).
							Background(brBg).Border(1, brBd).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
							Tooltip(i18n.T("gotta.mcp.browser_bridge_tip"))
						if brBtn.Hovered() {
							brBtn = brBtn.Background(theme.PillHover(u))
						}
						brBtn.OnClick(func() {
							next := !settings.Current().Values().AgentExposeBrowserMCP
							settings.Current().Set(func(vv *settings.Values) { vv.AgentExposeBrowserMCP = next })
							if m.W != nil {
								m.W.changed()
							}
						}).Children(func() {
							ui.Text(c, brLbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(brFg).SingleLine()
						})
						ui.Row(c).Padding(2, 7).Radius(5).Background(theme.BadgeTeal(u).Alpha(0.14)).Shrink(0).Children(func() {
							ui.Text(c, fmt.Sprintf("%d", len(tools))).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(600).TextColor(theme.BadgeTeal(u)).SingleLine()
						})
					})

					// External servers
					ui.Text(c, fmt.Sprintf("%s (%d)", i18n.T("gotta.mcp.external_servers"), len(servers))).
						FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).SingleLine()
					if len(servers) == 0 {
						ui.Text(c, i18n.T("gotta.mcp.none_external")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted).Wrap()
					}
					for i := range servers {
						sc := servers[i]
						detail := strings.TrimSpace(sc.Command + " " + strings.Join(sc.Args, " "))
						if sc.Transport == "http" {
							detail = sc.URL
						}
						isSel := m.selected == sc.Name
						rowBg := theme.ComposerBg(u)
						rowBd := theme.CardBorder(u)
						if isSel {
							rowBg = theme.PillActive(u)
							rowBd = theme.PillActiveBorder(u)
						}
						row := ui.Row(c).Key("srv:"+sc.Name).FillWidth().Padding(10, 14).Gap(8).Radius(9).
							Background(rowBg).Border(1, rowBd).AlignItems(ui.Center).Cursor(ui.CursorPointer)
						row.OnClick(func() {
							m.selected = sc.Name
							m.loadEditorFor(sc)
							m.W.changed()
						}).Children(func() {
							st := "idle"
							if sc.Enabled {
								st = "done"
							}
							renderStatusDot(c, u, st)
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Text(c, sc.Name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
										TextColor(u.Text).SingleLine().Shrink(0)
									if strings.EqualFold(sc.AuthType, "oauth") {
										ui.Row(c).Padding(1, 6).Radius(4).Background(theme.BadgeTeal(u).Alpha(0.14)).Shrink(0).Children(func() {
											ui.Text(c, i18n.T("gotta.mcp.oauth")).FontSize(fonts.Scale(fonts.SizeBadge)).
												FontWeight(600).TextColor(theme.BadgeTeal(u)).SingleLine()
										})
									}
								})
								ui.Text(c, detail).Font(fonts.Family).
									FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Ellipsis("…")
							})
							// Test Connection quick button
							probeLbl := i18n.T("gotta.mcp.test_conn")
							if m.probing[sc.Name] {
								probeLbl = i18n.T("gotta.mcp.testing")
							}
							testBtn := ui.Row(c).Height(24).Padding(0, 8).Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if testBtn.Hovered() {
								testBtn = testBtn.Background(theme.PillHover(u))
							}
							testBtn.OnClick(func() {
								m.selected = sc.Name
								m.probeServerAsync(sc)
							}).Children(func() {
								ui.Text(c, probeLbl).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Text).SingleLine()
							})
							// Edit quick button
							editBtn := ui.Row(c).Height(24).Padding(0, 8).Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if editBtn.Hovered() {
								editBtn = editBtn.Background(theme.PillHover(u))
							}
							editBtn.OnClick(func() {
								m.selected = sc.Name
								m.activeTab = mcpTabSettings
								m.loadEditorFor(sc)
								m.W.changed()
							}).Children(func() {
								ui.Text(c, i18n.T("gotta.mcp.edit")).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Text).SingleLine()
							})
							// Localized ON / OFF toggle
							tog := ui.Row(c).Height(24).Padding(0, 9).Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							togLbl := i18n.T("gotta.mcp.off")
							if sc.Enabled {
								tog = tog.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
								togLbl = i18n.T("gotta.mcp.on")
							}
							tog.OnClick(func() {
								if err := m.W.ensureMCPStore().SetEnabled(sc.Name, !sc.Enabled); err != nil {
									m.setErr(err.Error())
									return
								}
								m.W.changed()
							}).Children(func() {
								ui.Text(c, togLbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
									TextColor(u.Text).SingleLine()
							})
							// Remove button
							rm := ui.Row(c).Height(24).Padding(0, 9).Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if rm.Hovered() {
								rm = rm.Background(theme.RiskDestructiveBg(u))
							}
							rm.OnClick(func() {
								if err := m.W.ensureMCPStore().Remove(sc.Name); err != nil {
									m.setErr(err.Error())
									return
								}
								if m.selected == sc.Name {
									m.selected = mcpHubServerID
								}
								m.W.changed()
							}).Children(func() {
								ui.Text(c, i18n.T("gotta.mcp.remove")).FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(theme.StatusError(u)).SingleLine()
							})
						})
					}
				})

				// Tabbed Detail Inspector Card for Selected Server
				m.renderSelectedDetail(c, u, hub, tools, selExt)

				// Add External MCP Server Form
				st := theme.CurrentStyle()
				addCard := ui.Column(c).FillWidth().Padding(14, 16).Gap(10)
				addCard = applyCardChrome(addCard, u, st, theme.ComposerBg(u))
				addCard.Children(func() {
					ui.Text(c, i18n.T("gotta.mcp.add_server")).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(u.TextMuted).SingleLine()
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &m.newName).Width(160).Height(30).FontSize(fonts.Scale(fonts.SizeCaption)).
							Placeholder(i18n.T("gotta.mcp.name_hint")).Padding(0, 8).Radius(7).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
						ui.TextInput(c, &m.newCmd).Grow(1).Height(30).FontSize(fonts.Scale(fonts.SizeCaption)).
							Placeholder(i18n.T("gotta.mcp.cmd_hint")).Padding(0, 8).Radius(7).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
							OnSubmit(func() { m.addServerSubmit() })
						addBtn := ui.Row(c).Height(30).Padding(0, 12).Radius(st.ControlRadius).Background(u.Accent).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						addBtn.OnClick(func() { m.addServerSubmit() }).Children(func() {
							ui.Text(c, i18n.T("gotta.mcp.add")).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(600).TextColor(u.AccentText).SingleLine()
						})
					})
				})

				// Presets 1-click installer gallery
				m.renderPresets(c, u, servers)
	})
}

func (m *MCPHubPane) renderSelectedDetail(c *ui.Context, u *ui.Theme, hub *mcphub.Server, builtinTools []mcphub.ToolDef, ext *mcphub.ServerConfig) {
	title := i18n.T("gotta.mcp.hub_status")
	if ext != nil {
		title = ext.Name
	}
	st := theme.CurrentStyle()
	detCard := ui.Column(c).FillWidth().Padding(14, 16).Gap(12)
	detCard = applyCardChrome(detCard, u, st, theme.ComposerBg(u))
	detCard.Children(func() {
		// Detail header + 5-tab bar
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
				TextColor(u.Text).SingleLine().Shrink(0)
			ui.Spacer(c)
			ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
				m.renderTabPill(c, u, mcpTabOverview, i18n.T("gotta.mcp.tab_overview"))
				m.renderTabPill(c, u, mcpTabTools, i18n.T("gotta.mcp.tab_tools"))
				m.renderTabPill(c, u, mcpTabCalls, i18n.T("gotta.mcp.tab_calls"))
				m.renderTabPill(c, u, mcpTabLogs, i18n.T("gotta.mcp.tab_logs"))
				m.renderTabPill(c, u, mcpTabSettings, i18n.T("gotta.mcp.tab_settings"))
			})
		})
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		switch m.activeTab {
		case mcpTabTools:
			m.renderToolsTab(c, u, builtinTools, ext)
		case mcpTabCalls:
			m.renderCallsTab(c, u, hub)
		case mcpTabLogs:
			m.renderLogsTab(c, u, hub)
		case mcpTabSettings:
			m.renderSettingsTab(c, u, ext)
		default:
			m.renderOverviewTab(c, u, hub, builtinTools, ext)
		}
	})
}

func (m *MCPHubPane) renderOverviewTab(c *ui.Context, u *ui.Theme, hub *mcphub.Server, builtinTools []mcphub.ToolDef, ext *mcphub.ServerConfig) {
	if ext == nil {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			renderStatusDot(c, u, "done")
			ui.Text(c, hub.URL()).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(theme.BadgeTeal(u)).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		})
		ui.Text(c, fmt.Sprintf("%s (%d)", i18n.T("gotta.mcp.builtin_tools"), len(builtinTools))).
			FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).SingleLine()
		m.renderBuiltinToolRows(c, u, builtinTools)
		return
	}

	// External server overview
	endpoint := strings.TrimSpace(ext.Command + " " + strings.Join(ext.Args, " "))
	if ext.Transport == "http" {
		endpoint = ext.URL
	}
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, endpoint).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(u.Text).Grow(1).MinWidth(0).Wrap()
			probeLbl := i18n.T("gotta.mcp.test_conn")
			if m.probing[ext.Name] {
				probeLbl = i18n.T("gotta.mcp.testing")
			}
			tBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
				Background(u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			tBtn.OnClick(func() { m.probeServerAsync(*ext) }).Children(func() {
				ui.Text(c, probeLbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
					TextColor(u.AccentText).SingleLine()
			})
		})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Padding(2, 7).Radius(5).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
				ui.Text(c, ext.Transport).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
			})
			if ext.AuthType != "" && ext.AuthType != "none" {
				lbl := ext.AuthType
				if strings.EqualFold(ext.AuthType, "oauth") {
					lbl = i18n.T("gotta.mcp.oauth")
					if ext.OAuthStatus != "" {
						lbl += " · " + ext.OAuthStatus
					}
				}
				ui.Row(c).Padding(2, 7).Radius(5).Background(theme.BadgeTeal(u).Alpha(0.14)).Children(func() {
					ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
						TextColor(theme.BadgeTeal(u)).SingleLine()
				})
			}
			if ext.Source != "" {
				ui.Text(c, ext.Source).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
			}
		})
		if res, ok := m.probes[ext.Name]; ok {
			fg := theme.StatusDone(u)
			msg := fmt.Sprintf("OK · %d ms · %d", res.LatencyMs, len(res.Tools))
			if !res.OK {
				fg = theme.StatusError(u)
				msg = res.Err
			}
			ui.Row(c).FillWidth().Padding(8, 10).Radius(7).Background(fg.Alpha(0.10)).
				Border(1, fg.Alpha(0.3)).Children(func() {
				ui.Text(c, msg).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(fg).Wrap()
			})
		}
	})
}

func (m *MCPHubPane) renderBuiltinToolRows(c *ui.Context, u *ui.Theme, tools []mcphub.ToolDef) {
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		for _, td := range tools {
			td := td
			ui.Row(c).Key("btool:" + td.Name).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
				ui.Text(c, td.Name).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.Accent).MinWidth(136).SingleLine().Shrink(0)
				ui.Text(c, td.Description).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.TextMuted).Grow(1).MinWidth(0).Wrap()
			})
		}
	})
}

func (m *MCPHubPane) renderToolsTab(c *ui.Context, u *ui.Theme, builtinTools []mcphub.ToolDef, ext *mcphub.ServerConfig) {
	if ext == nil {
		m.renderBuiltinToolRows(c, u, builtinTools)
		return
	}
	res, ok := m.probes[ext.Name]
	if !ok {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.mcp.test_conn")).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(u.TextMuted).Grow(1).MinWidth(0).Wrap()
			btn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			lbl := i18n.T("gotta.mcp.test_conn")
			if m.probing[ext.Name] {
				lbl = i18n.T("gotta.mcp.testing")
			}
			btn.OnClick(func() { m.probeServerAsync(*ext) }).Children(func() {
				ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Text).SingleLine()
			})
		})
		return
	}
	if !res.OK {
		ui.Text(c, res.Err).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(theme.StatusError(u)).Wrap()
		return
	}
	if len(res.Tools) == 0 {
		ui.Text(c, "0").FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
		return
	}
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		for _, td := range res.Tools {
			td := td
			ui.Row(c).Key("etool:" + td.Name).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
				ui.Text(c, td.Name).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.Accent).MinWidth(136).SingleLine().Shrink(0)
				ui.Text(c, td.Description).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.TextMuted).Grow(1).MinWidth(0).Wrap()
			})
		}
	})
}

func (m *MCPHubPane) renderCallsTab(c *ui.Context, u *ui.Theme, hub *mcphub.Server) {
	calls := hub.LiveCalls()
	if len(calls) == 0 {
		ui.Text(c, "—").FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
		return
	}
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		for i := len(calls) - 1; i >= 0; i-- {
			rec := calls[i]
			col := theme.StatusDone(u)
			if !rec.OK {
				col = theme.StatusError(u)
			}
			ui.Row(c).Key("call:"+rec.ID).FillWidth().Padding(6, 8).Gap(8).Radius(6).
				Background(theme.InputBg(u)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, rec.Timestamp.Format("15:04:05")).Font(fonts.Family).
					FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Shrink(0)
				ui.Text(c, rec.Tool).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(col).Shrink(0)
				detail := rec.Args
				if rec.Error != "" {
					detail = rec.Error
				}
				ui.Text(c, detail).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				ui.Text(c, fmt.Sprintf("%d ms", rec.DurationMs)).Font(fonts.Family).
					FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Shrink(0)
			})
		}
	})
}

func (m *MCPHubPane) renderLogsTab(c *ui.Context, u *ui.Theme, hub *mcphub.Server) {
	logs := hub.Logs()
	if len(logs) == 0 {
		ui.Text(c, "—").FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
		return
	}
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		for i := len(logs) - 1; i >= 0; i-- {
			le := logs[i]
			col := u.TextMuted
			switch le.Level {
			case "error":
				col = theme.StatusError(u)
			case "warn":
				col = theme.StatusBlocked(u)
			}
			ui.Row(c).Key(fmt.Sprintf("log:%d:%d", i, le.Timestamp.UnixNano())).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
				ui.Text(c, le.Timestamp.Format("15:04:05")).Font(fonts.Family).
					FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Shrink(0)
				ui.Text(c, strings.ToUpper(le.Level)).Font(fonts.Family).
					FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(col).MinWidth(44).SingleLine().Shrink(0)
				ui.Text(c, le.Source).Font(fonts.Family).
					FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.BadgeTeal(u)).Shrink(0)
				ui.Text(c, le.Message).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.Text).Grow(1).MinWidth(0).Wrap()
			})
		}
	})
}

func (m *MCPHubPane) renderSettingsTab(c *ui.Context, u *ui.Theme, ext *mcphub.ServerConfig) {
	if ext == nil {
		ui.Text(c, i18n.T("gotta.mcp.subtitle")).FontSize(fonts.Scale(fonts.SizeCaption)).
			TextColor(u.TextMuted).Wrap()
		return
	}
	if m.editFor != ext.Name {
		m.loadEditorFor(*ext)
	}
	ui.Column(c).FillWidth().Gap(10).Children(func() {
		ui.Text(c, i18n.T("gotta.mcp.cmd_hint")).FontSize(fonts.Scale(fonts.SizeBadge)).
			FontWeight(600).TextColor(u.TextMuted).SingleLine()
		ui.TextInput(c, &m.editCmdOrURL).FillWidth().Height(30).Font(fonts.Family).
			FontSize(fonts.Scale(fonts.SizeCaption)).Padding(0, 8).Radius(7).
			Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))

		// AuthType pills + OAuth badge/button
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			for _, at := range []string{"none", "bearer", "oauth"} {
				at := at
				lbl := at
				if at == "oauth" {
					lbl = i18n.T("gotta.mcp.oauth")
				}
				active := m.editAuthType == at
				bg := theme.InputBg(u)
				bd := theme.CardBorder(u)
				fg := u.TextMuted
				if active {
					bg = theme.PillActive(u)
					bd = theme.PillActiveBorder(u)
					fg = u.Text
				}
				pill := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
					Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				pill.OnClick(func() {
					m.editAuthType = at
					m.W.changed()
				}).Children(func() {
					ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
						TextColor(fg).SingleLine()
				})
			}
			if m.editAuthType == "oauth" {
				stLbl := i18n.T("gotta.mcp.oauth")
				if m.editOAuth != "" {
					stLbl += " · " + m.editOAuth
				}
				oBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
					Background(theme.BadgeTeal(u).Alpha(0.14)).Border(1, theme.BadgeTeal(u).Alpha(0.4)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				oBtn.OnClick(func() {
					if m.editOAuth == "connected" {
						m.editOAuth = "pending"
					} else {
						m.editOAuth = "connected"
					}
					m.W.changed()
				}).Children(func() {
					ui.Text(c, stLbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
						TextColor(theme.BadgeTeal(u)).SingleLine()
				})
			}
		})

		// Env & Headers editors
		ui.Row(c).FillWidth().Gap(10).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, i18n.T("gotta.mcp.env_label")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.TextMuted).SingleLine()
				ui.TextArea(c, &m.editEnv).FillWidth().Height(68).Font(fonts.Family).
					FontSize(fonts.Scale(fonts.SizeBadge)).Placeholder("KEY=VALUE").
					Padding(6, 8).Radius(7).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, i18n.T("gotta.mcp.headers_label")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.TextMuted).SingleLine()
				ui.TextArea(c, &m.editHeaders).FillWidth().Height(68).Font(fonts.Family).
					FontSize(fonts.Scale(fonts.SizeBadge)).Placeholder("Authorization: Bearer ...").
					Padding(6, 8).Radius(7).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
			})
		})

		// Per-agent access toggles
		ui.Text(c, i18n.T("gotta.mcp.per_agent")).FontSize(fonts.Scale(fonts.SizeBadge)).
			FontWeight(600).TextColor(u.TextMuted).SingleLine()
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			for _, pre := range agentcli.Catalog() {
				if !pre.SupportsStructured() {
					continue
				}
				pre := pre
				enabled := !m.editDisabled[strings.ToLower(pre.ID)]
				bg := theme.InputBg(u)
				bd := theme.CardBorder(u)
				fg := u.TextMuted
				if enabled {
					bg = theme.PillActive(u)
					bd = theme.PillActiveBorder(u)
					fg = u.Text
				}
				chip := ui.Row(c).Key("agtok:"+pre.ID).Height(26).Padding(0, 8).Gap(5).Radius(6).
					Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				chip.OnClick(func() {
					k := strings.ToLower(pre.ID)
					m.editDisabled[k] = !m.editDisabled[k]
					m.W.changed()
				}).Children(func() {
					ui.Icon(c, icons.ForAgent(pre.ID)).Size(12, 12).TextColor(agentBrandColor(u, pre.ID))
					ui.Text(c, pre.Name).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(fg).SingleLine()
				})
			}
		})

		// Save action
		ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
			saveBtn := ui.Row(c).Height(28).Padding(0, 14).Radius(7).Background(u.Accent).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			saveBtn.OnClick(func() { m.saveEditorFor(*ext) }).Children(func() {
				ui.Text(c, i18n.T("gotta.editor.save")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.AccentText).SingleLine()
			})
		})
	})
}

func (m *MCPHubPane) renderPresets(c *ui.Context, u *ui.Theme, servers []mcphub.ServerConfig) {
	installed := map[string]bool{}
	for _, sc := range servers {
		installed[strings.ToLower(sc.Name)] = true
		if sc.PresetID != "" {
			installed[strings.ToLower(sc.PresetID)] = true
		}
	}
	presets := mcphub.Presets()
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Text(c, i18n.T("gotta.mcp.presets")).FontSize(fonts.Scale(fonts.SizeBadge)).
			FontWeight(600).TextColor(u.TextMuted).SingleLine()
		for i := 0; i < len(presets); i += 2 {
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				for j := 0; j < 2; j++ {
					if i+j >= len(presets) {
						ui.Box(c).Grow(1).MinWidth(0)
						continue
					}
					p := presets[i+j]
					has := installed[strings.ToLower(p.ID)]
					ui.Row(c).Key("preset:"+p.ID).Grow(1).MinWidth(0).Padding(10, 12).Gap(10).Radius(9).
						Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, p.Name).FontSize(fonts.Scale(fonts.SizeCaption)).
									FontWeight(600).TextColor(u.Text).SingleLine().Shrink(0)
								if strings.EqualFold(p.AuthType, "oauth") {
									ui.Row(c).Padding(1, 5).Radius(4).Background(theme.BadgeTeal(u).Alpha(0.14)).Shrink(0).Children(func() {
										ui.Text(c, i18n.T("gotta.mcp.oauth")).FontSize(fonts.Scale(fonts.SizeBadge)).
											TextColor(theme.BadgeTeal(u)).SingleLine()
									})
								}
							})
							ui.Text(c, p.Description).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.TextMuted).Wrap()
						})
						if has {
							ui.Icon(c, icons.Check).Size(14, 14).TextColor(theme.StatusDone(u)).Shrink(0)
						} else {
							instBtn := ui.Row(c).Height(24).Padding(0, 9).Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							if instBtn.Hovered() {
								instBtn = instBtn.Background(theme.PillHover(u))
							}
							instBtn.OnClick(func() { m.installPreset(p) }).Children(func() {
								ui.Text(c, i18n.T("gotta.mcp.add")).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(600).TextColor(u.Text).SingleLine()
							})
						}
					})
				}
			})
		}
	})
}
