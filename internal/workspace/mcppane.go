package workspace

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/mcphub"
	"gotta/internal/theme"
)

// MCPHubPane manages Gotta's built-in Loopback MCP Server and user-configured
// external MCP servers injected across all structured agents.
type MCPHubPane struct {
	W        *Workspace
	newName  string
	newCmd   string
	scroll   ui.ScrollState
}

func NewMCPHubPane(w *Workspace) *MCPHubPane {
	return &MCPHubPane{W: w}
}

func (m *MCPHubPane) Title() string { return i18n.T("gotta.mcp.title") }
func (m *MCPHubPane) CWD() string   { return "" }
func (m *MCPHubPane) Close()        {}
func (m *MCPHubPane) Exited() bool  { return false }
func (m *MCPHubPane) OnExit(func()) {}

// OpenMCPHubPage opens or focuses the singleton MCP Hub management tab.
func (w *Workspace) OpenMCPHubPage() {
	w.ensureSwarmMgr()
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

func (m *MCPHubPane) addServerSubmit() {
	name := strings.TrimSpace(m.newName)
	raw := strings.TrimSpace(m.newCmd)
	if name == "" || raw == "" {
		return
	}
	cfg := mcphub.ServerConfig{Name: name, Enabled: true, Source: "gotta"}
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
		m.W.say(err.Error())
		return
	}
	m.newName = ""
	m.newCmd = ""
	m.W.changed()
}

// View renders the Loopback MCP Hub & External MCP Marketplace page.
func (m *MCPHubPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	hub := m.W.ensureMCPHub()
	m.W.ensureSwarmMgr()
	tools := hub.Tools()
	servers := m.W.ensureMCPStore().List()

	return ui.Scroll(c).TrackScroll(&m.scroll).Fill().Background(theme.PaneCardBg(u)).Children(func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(880).Padding(22, 28, 30, 28).Gap(18).Children(func() {
				// Header + 1-click Discover External Configs
				ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).Gap(4).Children(func() {
						ui.Text(c, i18n.T("gotta.mcp.title")).FontSize(fonts.Scale(fonts.SizeTitle)).
							FontWeight(600).TextColor(u.Text).SingleLine()
						ui.Text(c, i18n.T("gotta.mcp.subtitle")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted).Wrap()
					})
					impBtn := ui.Row(c).Height(30).Padding(0, 12).Gap(6).Radius(7).
						Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if impBtn.Hovered() {
						impBtn = impBtn.Background(theme.PillHover(u))
					}
					impBtn.OnClick(func() {
						found := mcphub.DiscoverExternal()
						st := m.W.ensureMCPStore()
						for _, sc := range found {
							_ = st.AddOrUpdate(sc)
						}
						if len(found) == 0 {
							m.W.say(i18n.T("gotta.mcp.no_external_found"))
						} else {
							m.W.say(i18n.T("gotta.mcp.imported_count", len(found)))
						}
						m.W.changed()
					}).Children(func() {
						ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(u.Accent)
						ui.Text(c, i18n.T("gotta.mcp.import_ext")).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.Text).SingleLine()
					})
				})

				// Built-in Loopback MCP Card
				ui.Column(c).FillWidth().Padding(14, 16).Gap(10).Radius(10).
					Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						renderStatusDot(c, u, "done")
						ui.Text(c, i18n.T("gotta.mcp.hub_status")).FontSize(fonts.Scale(fonts.SizeItem)).
							FontWeight(600).TextColor(u.Text).SingleLine()
						ui.Text(c, hub.URL()).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(theme.BadgeTeal(u)).Grow(1).SingleLine().Ellipsis("…")
					})
					ui.Text(c, fmt.Sprintf("%s (%d)", i18n.T("gotta.mcp.builtin_tools"), len(tools))).
						FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).SingleLine()
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						for _, td := range tools {
							td := td
							ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
								ui.Text(c, td.Name).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(600).TextColor(u.Accent).MinWidth(120).SingleLine()
								ui.Text(c, td.Description).FontSize(fonts.Scale(fonts.SizeCaption)).
									TextColor(u.TextMuted).Grow(1).SingleLine().Ellipsis("…")
							})
						}
					})
				})

				// Add External MCP Server Form
				ui.Column(c).FillWidth().Padding(14, 16).Gap(10).Radius(10).
					Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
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
						addBtn := ui.Row(c).Height(30).Padding(0, 12).Radius(7).Background(u.Accent).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						addBtn.OnClick(func() { m.addServerSubmit() }).Children(func() {
							ui.Text(c, i18n.T("gotta.mcp.add")).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(600).TextColor(u.AccentText).SingleLine()
						})
					})
				})

				// External MCP Servers List
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, fmt.Sprintf("%s (%d)", i18n.T("gotta.mcp.external_servers"), len(servers))).
						FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).SingleLine()
					if len(servers) == 0 {
						ui.Text(c, i18n.T("gotta.mcp.none_external")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted).Wrap()
					}
					for i := range servers {
						sc := servers[i]
						detail := sc.Command + " " + strings.Join(sc.Args, " ")
						if sc.Transport == "http" {
							detail = sc.URL
						}
						ui.Row(c).FillWidth().Padding(10, 14).Gap(10).Radius(9).
							Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
							AlignItems(ui.Center).Children(func() {
							st := "idle"
							if sc.Enabled {
								st = "done"
							}
							renderStatusDot(c, u, st)
							ui.Column(c).Grow(1).Gap(2).Children(func() {
								ui.Text(c, sc.Name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
									TextColor(u.Text).SingleLine()
								ui.Text(c, strings.TrimSpace(detail)).Font(fonts.Family).
									FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Ellipsis("…")
							})
							tog := ui.Row(c).Height(24).Padding(0, 9).Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							togLbl := "OFF"
							if sc.Enabled {
								tog = tog.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
								togLbl = "ON"
							}
							tog.OnClick(func() {
								_ = m.W.ensureMCPStore().SetEnabled(sc.Name, !sc.Enabled)
								m.W.changed()
							}).Children(func() {
								ui.Text(c, togLbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
									TextColor(u.Text).SingleLine()
							})
							rm := ui.Row(c).Height(24).Padding(0, 9).Radius(6).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer)
							rm.OnClick(func() {
								_ = m.W.ensureMCPStore().Remove(sc.Name)
								m.W.changed()
							}).Children(func() {
								ui.Text(c, i18n.T("gotta.mcp.remove")).FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(theme.StatusError(u)).SingleLine()
							})
						})
					}
				})
			})
		})
	})
}
