package workspace

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcfg"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

type modelPopupState struct {
	openKey   string
	openFlag  bool
	query     string
	group     string // "" = All groups
	wantFocus bool
	scroll    ui.ScrollState
}

type modelGroupBucket struct {
	id    string
	name  string
	items []agentcfg.ModelOptionGroupItem
}

func groupModelOptions(items []agentcfg.ModelOptionGroupItem) []modelGroupBucket {
	byKey := map[string]int{}
	var out []modelGroupBucket
	for _, it := range items {
		gid := strings.TrimSpace(it.GroupID)
		gname := strings.TrimSpace(it.GroupName)
		if gid == "" {
			gid = "__other__"
			gname = i18n.T("gotta.hub.model_group_other")
		} else if gname == "" {
			gname = gid
		}
		if idx, ok := byKey[gid]; ok {
			out[idx].items = append(out[idx].items, it)
		} else {
			byKey[gid] = len(out)
			out = append(out, modelGroupBucket{
				id:    gid,
				name:  gname,
				items: []agentcfg.ModelOptionGroupItem{it},
			})
		}
	}
	return out
}

func (a *AgentsPane) buildModelOptionsForAgent(doc *agentcfg.Doc, spec agentcfg.AgentConfigSpec, pool *agentcfg.PoolConfig, curMode string) []agentcfg.ModelOptionGroupItem {
	seen := map[string]bool{}
	var out []agentcfg.ModelOptionGroupItem
	add := func(it agentcfg.ModelOptionGroupItem) {
		it.ID = strings.TrimSpace(it.ID)
		if it.ID == "" || seen[it.ID] {
			return
		}
		seen[it.ID] = true
		if it.Label == "" {
			it.Label = it.ID
		}
		out = append(out, it)
	}

	// In Direct/Gateway mode, build from the pool so every model stays grouped
	// under the user's REAL configured provider (e.g. CommandCode, Kimi For
	// Coding) instead of flattening aggregator prefixes like meta/ or nvidia/.
	if curMode != agentcfg.ModeNative && pool != nil {
		for _, it := range pool.ModelOptionsGrouped() {
			if curMode == agentcfg.ModeGateway && spec.SupportsMulti && !strings.HasPrefix(it.ID, "gotta-gateway/") {
				it.ID = "gotta-gateway/" + it.ID
			}
			add(it)
		}
	}
	if doc != nil {
		if curMode == agentcfg.ModeNative {
			for _, it := range doc.ModelOptionsGrouped() {
				add(it)
			}
		} else {
			// Preserve any currently saved values even if they're no longer in the pool.
			add(agentcfg.ModelOptionGroupItem{ID: doc.DefaultModel, Label: doc.DefaultModel})
			for _, r := range spec.ModelRoles {
				if v := strings.TrimSpace(doc.RoleModels[r.ID]); v != "" {
					add(agentcfg.ModelOptionGroupItem{ID: v, Label: v})
				}
			}
		}
	}
	return out
}

func (a *AgentsPane) renderGroupedModelPickerBtn(
	c *ui.Context,
	u *ui.Theme,
	popupKey string,
	items []agentcfg.ModelOptionGroupItem,
	current string,
	allowClear bool,
	height float32,
	onPick func(id string),
) {
	if len(items) == 0 && !(allowClear && strings.TrimSpace(current) != "") {
		ui.Box(c).Size(0, 0)
		return
	}
	isOpen := a.modelPopup.openKey == popupKey && a.modelPopup.openFlag
	pickBtn := ui.Row(c).Height(height).Padding(0, 8).Radius(6).
		Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
		AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
	if isOpen {
		pickBtn = pickBtn.Background(u.Accent.Alpha(0.14)).Border(1, u.Accent.Alpha(0.5))
	} else if pickBtn.Hovered() {
		pickBtn = pickBtn.Background(theme.PillHover(u))
	}
	pickBtn.OnClick(func() {
		if a.modelPopup.openKey == popupKey && a.modelPopup.openFlag {
			a.modelPopup.openKey = ""
			a.modelPopup.openFlag = false
		} else {
			a.modelPopup.openKey = popupKey
			a.modelPopup.openFlag = true
			a.modelPopup.query = ""
			a.modelPopup.group = ""
			a.modelPopup.wantFocus = true
			a.modelPopup.scroll.Y = 0
		}
		a.W.changed()
	}).Children(func() {
		ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.TextMuted)
	})

	if !isOpen {
		return
	}

	ui.PopoverBase(c, pickBtn, &a.modelPopup.openFlag, func(panel ui.Element) {
		panel.Key("grouped-model-picker-"+popupKey).
			AttachTo(pickBtn, ui.AnchorBottomEnd, ui.AnchorTopEnd).
			Margin(4, 0, 0, 0).Width(392).Radius(10).
			Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
			Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.36)).Clip().Children(func() {
			// 1. Search bar
			ui.Row(c).FillWidth().Height(36).Padding(0, 10).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Search).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
				inp := ui.TextInput(c, &a.modelPopup.query).Grow(1).Height(24).
					FontSize(fonts.Scale(fonts.SizeBadge)).
					Placeholder(i18n.T("gotta.hub.model_search_ph")).
					Background(ui.Transparent).Border(0, ui.Transparent)
				if a.modelPopup.wantFocus {
					inp.Focus()
					a.modelPopup.wantFocus = false
				}
				if a.modelPopup.query != "" {
					clr := ui.Row(c).Size(18, 18).Radius(4).Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if clr.Hovered() {
						clr = clr.Background(theme.PillHover(u))
					}
					clr.OnClick(func() {
						a.modelPopup.query = ""
						a.modelPopup.scroll.Y = 0
						a.W.changed()
					}).Children(func() {
						ui.Icon(c, icons.Close).Size(9, 9).TextColor(u.TextMuted)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

			// Compute groups from full item list (so pills show total counts per provider).
			allGroups := groupModelOptions(items)
			if len(allGroups) >= 2 {
				type chipEntry struct {
					id, name string
					count    int
				}
				chips := make([]chipEntry, 0, len(allGroups)+1)
				chips = append(chips, chipEntry{id: "", name: i18n.T("gotta.hub.model_group_all"), count: len(items)})
				for _, g := range allGroups {
					chips = append(chips, chipEntry{id: g.id, name: g.name, count: len(g.items)})
				}
				const perRow = 3
				ui.Column(c).FillWidth().Padding(6, 8).Gap(4).Children(func() {
					for off := 0; off < len(chips); off += perRow {
						end := min(off+perRow, len(chips))
						ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
							for _, ch := range chips[off:end] {
								ch := ch
								active := a.modelPopup.group == ch.id
								fg := u.TextMuted
								el := ui.Row(c).Height(21).Padding(0, 7).Gap(4).Radius(5).
									AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(1).MinWidth(0)
								if active {
									el = el.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
									fg = u.Accent
								} else if el.Hovered() {
									el = el.Background(theme.PillHover(u))
									fg = u.Text
								} else {
									el = el.Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
								}
								el.OnClick(func() {
									a.modelPopup.group = ch.id
									a.modelPopup.scroll.Y = 0
									a.W.changed()
								}).Children(func() {
									ui.Text(c, ch.name).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
										FontWeight(500).TextColor(fg).MaxWidth(120).SingleLine().Ellipsis("…")
									ui.Text(c, fmt.Sprintf("%d", ch.count)).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
										TextColor(fg.Alpha(0.75)).SingleLine().Shrink(0)
								})
							}
							ui.Spacer(c)
						})
					}
				})
				ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
			}

			// Filter items by group + search query.
			q := strings.ToLower(strings.TrimSpace(a.modelPopup.query))
			var filtered []agentcfg.ModelOptionGroupItem
			for _, it := range items {
				gid := strings.TrimSpace(it.GroupID)
				if gid == "" {
					gid = "__other__"
				}
				if a.modelPopup.group != "" && gid != a.modelPopup.group {
					continue
				}
				if q != "" {
					hay := strings.ToLower(it.ID + " " + it.Label + " " + it.Name + " " + it.GroupID + " " + it.GroupName)
					if !strings.Contains(hay, q) {
						continue
					}
				}
				filtered = append(filtered, it)
			}
			groups := groupModelOptions(filtered)

			ui.Scroll(c).TrackScroll(&a.modelPopup.scroll).FillWidth().MaxHeight(300).Children(func() {
				ui.Column(c).FillWidth().Padding(6, 6).Gap(2).Children(func() {
					if allowClear && strings.TrimSpace(current) != "" {
						clrRow := ui.Row(c).FillWidth().Height(28).Padding(0, 8).Radius(6).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if clrRow.Hovered() {
							clrRow = clrRow.Background(theme.PillHover(u))
						}
						clrRow.OnClick(func() {
							a.modelPopup.openKey = ""
							a.modelPopup.openFlag = false
							onPick("")
							a.W.changed()
						}).Children(func() {
							ui.Text(c, i18n.T("gotta.agentcfg.role_clear")).
								FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Accent).SingleLine()
						})
						if len(groups) > 0 {
							ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u)).Margin(2, 4)
						}
					}
					if len(groups) == 0 {
						ui.Text(c, i18n.T("gotta.hub.model_no_match")).
							FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Padding(10, 8)
						return
					}
					for gi, g := range groups {
						if gi > 0 {
							ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u).Alpha(0.6)).Margin(3, 4)
						}
						ui.Row(c).FillWidth().Padding(4, 8, 2, 8).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, g.name).FontSize(fonts.Scale(fonts.SizeBadge - 1.5)).
								FontWeight(600).TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							ui.Text(c, fmt.Sprintf("%d", len(g.items))).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
								TextColor(u.TextMuted.Alpha(0.75)).SingleLine().Shrink(0)
						})
						for _, it := range g.items {
							it := it
							active := strings.TrimSpace(current) == it.ID
							tip := it.ID
							if it.Name != "" && it.Name != it.Label && it.Name != it.ID {
								tip = it.Name + " (" + it.ID + ")"
							}
							row := ui.Row(c).FillWidth().Height(28).Padding(0, 8).Gap(6).Radius(6).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip(tip)
							if active {
								row = row.Background(u.Accent.Alpha(0.14))
							} else if row.Hovered() {
								row = row.Background(theme.PillHover(u))
							}
							row.OnClick(func() {
								a.modelPopup.openKey = ""
								a.modelPopup.openFlag = false
								onPick(it.ID)
								a.W.changed()
							}).Children(func() {
								ui.Text(c, it.Label).Font(fonts.Family).
									FontSize(fonts.Scale(fonts.SizeBadge - 0.5)).
									TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								if active {
									ui.Icon(c, icons.Check).Size(11, 11).TextColor(u.Accent).Shrink(0)
								}
							})
						}
					}
				})
			})
		})
	})

	if !a.modelPopup.openFlag && a.modelPopup.openKey == popupKey {
		a.modelPopup.openKey = ""
	}
}
