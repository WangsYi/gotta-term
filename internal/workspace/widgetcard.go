package workspace

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

func widgetToneColors(u *ui.Theme, tone string) (accent, bg, border ui.Color) {
	switch strings.ToLower(strings.TrimSpace(tone)) {
	case "success":
		accent = theme.StatusDone(u)
		bg = accent.Alpha(0.08)
		border = accent.Alpha(0.32)
	case "warn", "warning":
		accent = theme.RiskCautionFg(u)
		bg = theme.RiskCautionBg(u)
		border = accent.Alpha(0.38)
	case "error", "danger":
		accent = theme.StatusError(u)
		bg = accent.Alpha(0.09)
		border = accent.Alpha(0.38)
	default:
		accent = theme.BadgeTeal(u)
		bg = theme.ComposerBg(u)
		border = theme.CardBorder(u)
	}
	return accent, bg, border
}

func (p *AgentSessionPane) ensureWidgetMaps() {
	if p.widgetFormVals == nil {
		p.widgetFormVals = map[string]map[string]string{}
	}
	if p.widgetCollapsed == nil {
		p.widgetCollapsed = map[string]bool{}
	}
}

func (p *AgentSessionPane) widgetFieldMap(widgetID string, fields []agentproto.WidgetField) map[string]string {
	p.ensureWidgetMaps()
	vals := p.widgetFormVals[widgetID]
	if vals == nil {
		vals = map[string]string{}
		p.widgetFormVals[widgetID] = vals
	}
	for _, f := range fields {
		if _, exists := vals[f.Name]; !exists {
			def := f.Default
			if f.Kind == "select" && def == "" && len(f.Options) > 0 {
				def = f.Options[0]
			}
			if f.Kind == "checkbox" && def == "" {
				def = "false"
			}
			vals[f.Name] = def
		}
	}
	return vals
}

func (p *AgentSessionPane) renderWidgetEntry(c *ui.Context, u *ui.Theme, ent agentproto.Entry) {
	w := ent.Widget
	if w == nil {
		return
	}
	p.ensureWidgetMaps()
	accent, bg, bd := widgetToneColors(u, w.Tone)
	collapsed := p.widgetCollapsed[w.ID]

	ui.Column(c).Key("wdg:" + w.ID).FillWidth().Padding(12, 14).Gap(10).Radius(10).
		Background(bg).Border(1, bd).Children(func() {
		// Header row (always mounted to keep sibling indices stable).
		hdr := ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center)
		if w.Collapsible {
			hdr = hdr.Cursor(ui.CursorPointer)
			hdr.OnClick(func() {
				p.widgetCollapsed[w.ID] = !collapsed
				if p.W != nil {
					p.W.changed()
				}
			})
		}
		hdr.Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(accent).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				title := strings.TrimSpace(w.Title)
				if title == "" {
					title = i18n.T("gotta.widget.default_title")
				}
				ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
					TextColor(u.Text).SingleLine().Ellipsis("…").MinWidth(0)
				if sub := strings.TrimSpace(w.Subtitle); sub != "" {
					ui.Text(c, sub).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).Wrap()
				}
			})
			switch w.Status {
			case "submitted":
				ui.Row(c).Height(20).Padding(0, 7).Gap(4).Radius(5).
					Background(theme.StatusDone(u).Alpha(0.15)).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Icon(c, icons.Check).Size(10, 10).TextColor(theme.StatusDone(u))
					ui.Text(c, i18n.T("gotta.widget.submitted")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						FontWeight(600).TextColor(theme.StatusDone(u)).SingleLine()
				})
			case "dismissed":
				ui.Row(c).Height(20).Padding(0, 7).Radius(5).
					Background(u.Text.Alpha(0.08)).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, i18n.T("gotta.widget.dismissed")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						FontWeight(600).TextColor(u.TextMuted).SingleLine()
				})
			default:
				if w.Collapsible {
					chev := icons.ChevDown
					if collapsed {
						chev = icons.Chevron
					}
					ui.Icon(c, chev).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
				} else {
					ui.Box(c).Size(0, 0)
				}
			}
		})

		bodyCol := ui.Column(c).FillWidth().Gap(8)
		if collapsed {
			bodyCol.Children(func() { ui.Box(c).Size(0, 0) })
			return
		}
		bodyCol.Children(func() {
			for i := range w.Nodes {
				p.renderWidgetNode(c, u, w, &w.Nodes[i])
			}
		})
	})
}

func (p *AgentSessionPane) renderWidgetNode(c *ui.Context, u *ui.Theme, w *agentproto.WidgetSpec, n *agentproto.WidgetNode) {
	if n == nil {
		return
	}
	nodeKey := w.ID + ":" + n.ID
	switch n.Type {
	case agentproto.WidgetCard:
		accent, bg, bd := widgetToneColors(u, n.Tone)
		ui.Column(c).Key(nodeKey).FillWidth().Padding(10, 12).Gap(8).Radius(8).
			Background(bg).Border(1, bd).Children(func() {
			if n.Title != "" {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(4, 12).Radius(2).Background(accent).Shrink(0)
					ui.Text(c, n.Title).FontSize(fonts.Scale(fonts.SizeCaption)).
						FontWeight(600).TextColor(u.Text).SingleLine().Ellipsis("…").MinWidth(0)
				})
			}
			for i := range n.Children {
				p.renderWidgetNode(c, u, w, &n.Children[i])
			}
		})

	case agentproto.WidgetMetricRow:
		ui.Row(c).Key(nodeKey).FillWidth().Gap(8).Wrap().Children(func() {
			for i, m := range n.Metrics {
				accent, _, _ := widgetToneColors(u, m.Tone)
				ui.Column(c).Key(fmt.Sprintf("%s:m%d", nodeKey, i)).Grow(1).MinWidth(110).
					Padding(8, 10).Gap(2).Radius(7).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
					ui.Text(c, m.Label).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(u.TextMuted).SingleLine().Ellipsis("…")
					ui.Row(c).Gap(6).AlignItems(ui.Baseline).Children(func() {
						ui.Text(c, m.Value).FontSize(fonts.Scale(fonts.SizeItem + 1)).
							FontWeight(700).TextColor(accent).SingleLine()
						if m.Delta != "" {
							ui.Text(c, m.Delta).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								TextColor(u.TextMuted).SingleLine()
						}
					})
				})
			}
		})

	case agentproto.WidgetKVGrid:
		ui.Column(c).Key(nodeKey).FillWidth().Padding(8, 10).Gap(5).Radius(7).
			Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
			if n.Title != "" {
				ui.Text(c, n.Title).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.TextMuted).SingleLine()
			}
			for i, item := range n.Items {
				it := item
				row := ui.Row(c).Key(fmt.Sprintf("%s:kv%d", nodeKey, i)).FillWidth().Gap(10).AlignItems(ui.Center)
				if it.Copy {
					row = row.Cursor(ui.CursorPointer)
					row.OnClick(func() { p.copyText(it.Value) })
				}
				row.Children(func() {
					ui.Text(c, it.Label).Width(110).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).SingleLine().Ellipsis("…").Shrink(0)
					ui.Text(c, it.Value).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.Text).Grow(1).MinWidth(0).Wrap()
					if it.Copy {
						ui.Icon(c, icons.Copy).Size(11, 11).TextColor(u.TextMuted.Alpha(0.7)).Shrink(0)
					}
				})
			}
		})

	case agentproto.WidgetTable:
		ui.Column(c).Key(nodeKey).FillWidth().Radius(7).
			Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Clip().Children(func() {
			if n.Title != "" {
				ui.Row(c).FillWidth().Padding(6, 10).Background(u.Text.Alpha(0.03)).Children(func() {
					ui.Text(c, n.Title).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(u.TextMuted).SingleLine()
				})
			}
			ui.ScrollHorizontal(c).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Children(func() {
					// Header
					ui.Row(c).FillWidth().Padding(6, 10).Gap(10).Background(u.Text.Alpha(0.04)).Children(func() {
						for ci, col := range n.Columns {
							ui.Text(c, col.Label).Key(fmt.Sprintf("%s:h%d", nodeKey, ci)).
								Grow(1).MinWidth(90).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								FontWeight(700).TextColor(u.TextMuted).SingleLine().Ellipsis("…")
						}
					})
					// Rows
					for ri, row := range n.Rows {
						rBg := ui.Transparent
						if ri%2 == 1 {
							rBg = u.Text.Alpha(0.02)
						}
						ui.Row(c).Key(fmt.Sprintf("%s:r%d", nodeKey, ri)).FillWidth().
							Padding(5, 10).Gap(10).Background(rBg).AlignItems(ui.Center).Children(func() {
							for ci, col := range n.Columns {
								val := row[col.Key]
								switch col.Kind {
								case "badge":
									tCol := theme.BadgeTeal(u)
									lv := strings.ToLower(val)
									if strings.Contains(lv, "fail") || strings.Contains(lv, "err") || strings.Contains(lv, "失败") {
										tCol = theme.StatusError(u)
									} else if strings.Contains(lv, "warn") || strings.Contains(lv, "pending") || strings.Contains(lv, "待") {
										tCol = theme.RiskCautionFg(u)
									} else if strings.Contains(lv, "pass") || strings.Contains(lv, "ok") || strings.Contains(lv, "done") || strings.Contains(lv, "就绪") || strings.Contains(lv, "通过") {
										tCol = theme.StatusDone(u)
									}
									ui.Row(c).Key(fmt.Sprintf("%s:r%dc%d", nodeKey, ri, ci)).Grow(1).MinWidth(90).Children(func() {
										ui.Row(c).Padding(1, 7).Radius(4).Background(tCol.Alpha(0.15)).Children(func() {
											ui.Text(c, val).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
												FontWeight(600).TextColor(tCol).SingleLine()
										})
									})
								case "file":
									fPath := val
									fc := ui.Row(c).Key(fmt.Sprintf("%s:r%dc%d", nodeKey, ri, ci)).Grow(1).MinWidth(90).
										Cursor(ui.CursorPointer)
									fc.OnClick(func() { p.openChatFile(fPath, 0, 0) }).Children(func() {
										ui.Text(c, fPath).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
											TextColor(u.Accent).SingleLine().Ellipsis("…")
									})
								case "mono":
									ui.Text(c, val).Key(fmt.Sprintf("%s:r%dc%d", nodeKey, ri, ci)).Grow(1).MinWidth(90).
										Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
										TextColor(u.Text).SingleLine().Ellipsis("…")
								default:
									ui.Text(c, val).Key(fmt.Sprintf("%s:r%dc%d", nodeKey, ri, ci)).Grow(1).MinWidth(90).
										FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Text).SingleLine().Ellipsis("…")
								}
							}
						})
					}
				})
			})
		})

	case agentproto.WidgetChecklist:
		ui.Column(c).Key(nodeKey).FillWidth().Padding(8, 10).Gap(4).Radius(7).
			Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
			if n.Title != "" {
				ui.Text(c, n.Title).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.TextMuted).SingleLine()
			}
			// Read live items from SharedState if bound.
			items := n.CheckItems
			if n.Bind != "" && p.Sess != nil {
				if raw, ok := agentproto.JSONPointerGet(p.Sess.Snapshot().SharedState, n.Bind); ok {
					if arr, ok := raw.([]any); ok {
						bound := make([]agentproto.WidgetCheckItem, 0, len(arr))
						for idx, elem := range arr {
							if m, ok := elem.(map[string]any); ok {
								lbl := firstNonEmptyStr(m, "label", "title", "name")
								chk := firstBool(m, "done", "checked")
								bound = append(bound, agentproto.WidgetCheckItem{
									ID:      fmt.Sprintf("%d", idx),
									Label:   lbl,
									Checked: chk,
								})
							}
						}
						if len(bound) > 0 {
							items = bound
						}
					}
				}
			}
			for i, ci := range items {
				idx := i
				chk := ci.Checked
				lbl := ci.Label
				ui.Row(c).Key(fmt.Sprintf("%s:c%d", nodeKey, idx)).FillWidth().Children(func() {
					ui.Checkbox(c, &chk, lbl).OnChange(func() {
						if p.Sess == nil {
							return
						}
						if n.Bind != "" {
							boolKey := "done"
							if raw, ok := agentproto.JSONPointerGet(p.Sess.Snapshot().SharedState, fmt.Sprintf("%s/%d", n.Bind, idx)); ok {
								if m, ok := raw.(map[string]any); ok {
									if _, has := m["checked"]; has {
										boolKey = "checked"
									}
								}
							}
							_, _ = p.Sess.PatchSharedState([]agentproto.JSONPatchOp{
								{Op: "replace", Path: fmt.Sprintf("%s/%d/%s", n.Bind, idx, boolKey), Value: chk},
							}, true)
							if p.W != nil {
								p.W.changed()
							}
							return
						}
						// Local non-bound widget checklist toggle: update widget spec in place.
						if wCopy := cloneWidgetForToggle(w, n.ID, idx, chk); wCopy != nil {
							p.Sess.UpsertWidget(*wCopy)
							if p.W != nil {
								p.W.changed()
							}
						}
					})
				})
			}
		})

	case agentproto.WidgetForm:
		if w.Status != "active" {
			ui.Column(c).Key(nodeKey).FillWidth().Padding(8, 10).Gap(4).Radius(7).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
				if len(w.Result) == 0 {
					ui.Text(c, i18n.T("gotta.widget.dismissed")).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted)
					return
				}
				keys := make([]string, 0, len(w.Result))
				for k := range w.Result {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					ui.Row(c).Gap(8).Children(func() {
						ui.Text(c, k).Width(100).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
						ui.Text(c, fmt.Sprintf("%v", w.Result[k])).Font(fonts.Family).
							FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Text).Wrap()
					})
				}
			})
			return
		}
		vals := p.widgetFieldMap(w.ID, n.Fields)
		ui.Column(c).Key(nodeKey).FillWidth().Padding(10, 12).Gap(8).Radius(7).
			Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
			for fi, f := range n.Fields {
				fld := f
				fk := fmt.Sprintf("%s:f%d:%s", nodeKey, fi, fld.Name)
				ui.Column(c).Key(fk).FillWidth().Gap(3).Children(func() {
					if fld.Kind != "checkbox" {
						lbl := fld.Label
						if fld.Required {
							lbl += " *"
						}
						ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.TextMuted).SingleLine()
					}
					switch fld.Kind {
					case "textarea":
						v := vals[fld.Name]
						ui.TextArea(c, &v).Placeholder(fld.Placeholder).FillWidth().MinHeight(56).
							OnChange(func() { vals[fld.Name] = v })
					case "select":
						v := vals[fld.Name]
						opts := fld.Options
						if len(opts) == 0 {
							opts = []string{v}
						}
						ui.Select(c, &v, opts).OnChange(func() { vals[fld.Name] = v })
					case "radio":
						ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
							for oi, opt := range fld.Options {
								ov := opt
								sel := vals[fld.Name] == ov
								pBg := theme.ComposerBg(u)
								pBd := theme.CardBorder(u)
								pFg := u.Text
								if sel {
									pBg = theme.PillActive(u)
									pBd = theme.PillActiveBorder(u)
									pFg = u.Accent
								}
								rb := ui.Row(c).Key(fmt.Sprintf("%s:o%d", fk, oi)).Height(26).Padding(0, 10).Radius(6).
									Background(pBg).Border(1, pBd).AlignItems(ui.Center).Cursor(ui.CursorPointer)
								rb.OnClick(func() {
									vals[fld.Name] = ov
									if p.W != nil {
										p.W.changed()
									}
								}).Children(func() {
									ui.Text(c, ov).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).TextColor(pFg).SingleLine()
								})
							}
						})
					case "checkbox":
						checked := strings.EqualFold(vals[fld.Name], "true")
						ui.Checkbox(c, &checked, fld.Label).OnChange(func() {
							if checked {
								vals[fld.Name] = "true"
							} else {
								vals[fld.Name] = "false"
							}
						})
					default:
						v := vals[fld.Name]
						ui.TextInput(c, &v).Placeholder(fld.Placeholder).FillWidth().
							OnChange(func() { vals[fld.Name] = v })
					}
				})
			}

			subLbl := strings.TrimSpace(n.SubmitLabel)
			if subLbl == "" {
				subLbl = i18n.T("gotta.widget.submit")
			}
			canLbl := strings.TrimSpace(n.CancelLabel)
			if canLbl == "" {
				canLbl = i18n.T("gotta.widget.cancel")
			}
			ui.Row(c).FillWidth().Gap(8).Padding(2, 0, 0, 0).AlignItems(ui.Center).Children(func() {
				subBtn := ui.Row(c).Height(28).Padding(0, 14).Radius(7).
					Background(u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if subBtn.Hovered() {
					subBtn = subBtn.Background(u.Accent.Alpha(0.86))
				}
				subBtn.OnClick(func() { p.resolveWidgetForm(w, n.Fields, true) }).Children(func() {
					ui.Text(c, subLbl).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(u.AccentText).SingleLine()
				})

				canBtn := ui.Row(c).Height(28).Padding(0, 12).Radius(7).
					Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if canBtn.Hovered() {
					canBtn = canBtn.Background(theme.PillHover(u))
				}
				canBtn.OnClick(func() { p.resolveWidgetForm(w, n.Fields, false) }).Children(func() {
					ui.Text(c, canLbl).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(500).TextColor(u.TextMuted).SingleLine()
				})
			})
		})

	case agentproto.WidgetProgressSteps:
		ui.Column(c).Key(nodeKey).FillWidth().Padding(8, 10).Gap(6).Radius(7).
			Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
			if n.Title != "" {
				ui.Text(c, n.Title).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.TextMuted).SingleLine()
			}
			for si, st := range n.Steps {
				ui.Row(c).Key(fmt.Sprintf("%s:s%d", nodeKey, si)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					switch strings.ToLower(st.Status) {
					case "running", "in_progress":
						ui.Spinner(c).Size(12, 12).TextColor(theme.StatusWorking(u))
					case "done", "completed":
						ui.Icon(c, icons.Check).Size(12, 12).TextColor(theme.StatusDone(u)).Shrink(0)
					case "failed", "error":
						ui.Icon(c, icons.Close).Size(12, 12).TextColor(theme.StatusError(u)).Shrink(0)
					default:
						ui.Box(c).Size(6, 6).Radius(3).Background(u.TextMuted.Alpha(0.45)).Shrink(0)
					}
					ui.Text(c, st.Title).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.Text).Grow(1).MinWidth(0).Wrap()
					if st.Detail != "" {
						ui.Text(c, st.Detail).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							TextColor(u.TextMuted).SingleLine().Ellipsis("…").Shrink(0)
					}
				})
			}
		})

	case agentproto.WidgetActionBar:
		ui.Row(c).Key(nodeKey).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			for ai, act := range n.Actions {
				a := act
				aBg := theme.InputBg(u)
				aFg := u.Text
				aBd := theme.CardBorder(u)
				switch strings.ToLower(a.Style) {
				case "primary":
					aBg = u.Accent
					aFg = u.AccentText
					aBd = u.Accent
				case "danger":
					aBg = theme.StatusError(u).Alpha(0.14)
					aFg = theme.StatusError(u)
					aBd = theme.StatusError(u).Alpha(0.45)
				}
				btn := ui.Row(c).Key(fmt.Sprintf("%s:a%d", nodeKey, ai)).Height(28).Padding(0, 12).Radius(7).
					Background(aBg).Border(1, aBd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if btn.Hovered() {
					btn = btn.Opacity(0.88)
				}
				btn.OnClick(func() { p.triggerWidgetAction(w, a) }).Children(func() {
					ui.Text(c, a.Label).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(aFg).SingleLine()
				})
			}
		})
	}
}

func (p *AgentSessionPane) renderActivityEntry(c *ui.Context, u *ui.Theme, ent agentproto.Entry) {
	act := ent.Activity
	if act == nil || act.Dismissed {
		return
	}
	p.ensureWidgetMaps()
	kind := strings.ToLower(strings.TrimSpace(act.Kind))
	collapsed := p.widgetCollapsed["act:"+act.ID]
	status := strings.ToLower(strings.TrimSpace(act.Status))
	statusCol := theme.StatusWorking(u)
	switch status {
	case "done", "completed":
		statusCol = theme.StatusDone(u)
	case "error", "failed":
		statusCol = theme.StatusError(u)
	}

	switch kind {
	case "btw":
		p.renderBTWActivityCard(c, u, act, status, statusCol, collapsed)
	case "subagent":
		p.renderSubagentActivityCard(c, u, act, status, statusCol, collapsed)
	case "hook":
		p.renderHookActivityCard(c, u, act, status, statusCol, collapsed)
	case "review":
		p.renderReviewActivityCard(c, u, act, status, statusCol, collapsed)
	case "artifact":
		p.renderArtifactActivityCard(c, u, act)
	default:
		ui.Column(c).Key("act:" + act.ID).FillWidth().Padding(8, 12).Gap(6).Radius(8).
			Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
			hdr := ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			hdr.OnClick(func() {
				p.widgetCollapsed["act:"+act.ID] = !collapsed
				if p.W != nil {
					p.W.changed()
				}
			}).Children(func() {
				if status == "running" {
					ui.Spinner(c).Size(12, 12).TextColor(statusCol)
				} else {
					ui.Box(c).Size(7, 7).Radius(4).Background(statusCol).Shrink(0)
				}
				ui.Text(c, act.Title).FontSize(fonts.Scale(fonts.SizeCaption)).
					FontWeight(600).TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if act.Kind != "" {
					ui.Row(c).Padding(1, 6).Radius(4).Background(u.Text.Alpha(0.06)).Shrink(0).Children(func() {
						ui.Text(c, act.Kind).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
					})
				}
				chev := icons.ChevDown
				if collapsed {
					chev = icons.Chevron
				}
				ui.Icon(c, chev).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
			})
			if collapsed {
				ui.Box(c).Size(0, 0)
				return
			}
			if act.Detail != "" {
				ui.Text(c, act.Detail).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Wrap()
			}
			for i, st := range act.Steps {
				renderActivityStepRow(c, u, fmt.Sprintf("act:%s:s%d", act.ID, i), st)
			}
		})
	}
}

func renderActivityStepRow(c *ui.Context, u *ui.Theme, key string, st agentproto.WidgetStep) {
	ui.Row(c).Key(key).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		switch strings.ToLower(st.Status) {
		case "running", "in_progress":
			ui.Spinner(c).Size(10, 10).TextColor(theme.StatusWorking(u))
		case "done", "completed":
			ui.Icon(c, icons.Check).Size(10, 10).TextColor(theme.StatusDone(u)).Shrink(0)
		case "failed", "error":
			ui.Icon(c, icons.Close).Size(10, 10).TextColor(theme.StatusError(u)).Shrink(0)
		default:
			ui.Box(c).Size(5, 5).Radius(3).Background(u.TextMuted.Alpha(0.4)).Shrink(0)
		}
		ui.Text(c, st.Title).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Text).Grow(1).MinWidth(0).Wrap()
	})
}

func (p *AgentSessionPane) renderSubagentActivityCard(c *ui.Context, u *ui.Theme, act *agentproto.ActivityCard, status string, statusCol ui.Color, _ bool) {
	st := theme.CurrentStyle()
	borderCol := theme.CardBorder(u)
	if status == "running" {
		borderCol = u.Accent.Alpha(0.45)
	} else if status == "error" || status == "failed" {
		borderCol = theme.StatusError(u).Alpha(0.45)
	}
	doneSteps := 0
	for _, step := range act.Steps {
		if strings.EqualFold(step.Status, "done") || strings.EqualFold(step.Status, "completed") {
			doneSteps++
		}
	}
	openSub := func() {
		if p.Sess == nil || p.W == nil {
			return
		}
		tid := ""
		if len(act.ThreadIDs) > 0 {
			tid = act.ThreadIDs[0]
		}
		ts := p.Sess.OpenSubagentView(*act, tid)
		p.W.OpenSideThreadPane(p, ts.ID, true)
	}
	rowW := p.composerHandle.Bounds(c).W
	compactStrip := rowW > 0 && rowW < 480
	tip := act.Title
	if act.Model != "" || act.Effort != "" {
		me := act.Model
		if act.Effort != "" {
			if me != "" {
				me += " · " + act.Effort
			} else {
				me = act.Effort
			}
		}
		tip += " · " + me
	}
	row := ui.Row(c).Key("act:"+act.ID).FillWidth().Height(30).Padding(0, 4, 0, 10).Gap(4).
		Radius(st.ControlRadius).Background(theme.ComposerBg(u)).AlignItems(ui.Center).Clip()
	if st.ControlBorderW > 0 {
		row = row.Border(st.ControlBorderW, borderCol)
	}
	if row.Hovered() {
		row = row.Background(theme.PillHover(u))
	}
	row.Children(func() {
		hit := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).FillHeight().Gap(7).
			AlignItems(ui.Center).Cursor(ui.CursorPointer).Clip().Tooltip(tip)
		hit.OnClick(openSub).Children(func() {
			if status == "running" {
				ui.Spinner(c).Size(11, 11).TextColor(statusCol)
			} else {
				ui.Icon(c, icons.GitBranch).Size(12, 12).TextColor(statusCol).Shrink(0)
			}
			ui.Text(c, act.Title).FontSize(fonts.Scale(fonts.SizeCaption)).
				FontWeight(600).TextColor(u.Text).Grow(1).MinWidth(40).SingleLine().Ellipsis("…")
			role := act.Role
			if role == "" {
				role = i18n.T("gotta.activity.subagent")
			}
			ui.Row(c).Padding(1, 6).Radius(st.BadgeRadius).Background(u.Accent.Alpha(0.12)).Shrink(0).Children(func() {
				ui.Text(c, role).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(u.Accent).SingleLine()
			})
			if !compactStrip && (act.Model != "" || act.Effort != "") {
				me := act.Model
				if act.Effort != "" {
					if me != "" {
						me += " · " + act.Effort
					} else {
						me = act.Effort
					}
				}
				ui.Row(c).Padding(1, 6).Radius(st.BadgeRadius).Background(u.Text.Alpha(0.06)).Shrink(0).Children(func() {
					ui.Text(c, me).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
				})
			}
			if len(act.Steps) > 0 {
				ui.Text(c, fmt.Sprintf("%d/%d", doneSteps, len(act.Steps))).
					Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine().Shrink(0)
			}
			openLbl := "↗"
			if !compactStrip {
				openLbl = i18n.T("gotta.activity.open_details") + " ↗"
			}
			ui.Text(c, openLbl).
				FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(u.Accent).SingleLine().Shrink(0)
		})
		boardBtn := ui.Row(c).Size(22, 22).Radius(st.BadgeRadius).Justify(ui.Center).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.open_board"))
		if boardBtn.Hovered() {
			boardBtn = boardBtn.Background(theme.PillHover(u))
		}
		boardBtn.OnClick(func() {
			if p.W != nil {
				p.W.OpenSubagentsBoardPane(p, true)
			}
		}).Children(func() {
			ui.Icon(c, icons.ListTree).Size(11, 11).TextColor(u.TextMuted)
		})
	})
}

func (p *AgentSessionPane) renderBTWActivityCard(c *ui.Context, u *ui.Theme, act *agentproto.ActivityCard, status string, _ ui.Color, _ bool) {
	st := theme.CurrentStyle()
	teal := theme.BadgeTeal(u)
	borderCol := teal.Alpha(0.42)
	if status == "error" || status == "failed" {
		borderCol = theme.StatusError(u).Alpha(0.45)
	}
	q := strings.TrimSpace(act.Prompt)
	if q == "" {
		q = act.Title
	}
	openBTW := func() {
		if p.Sess == nil || p.W == nil {
			return
		}
		ts := p.Sess.OpenBTWView(*act)
		p.W.OpenSideThreadPane(p, ts.ID, true)
	}
	rowW := p.composerHandle.Bounds(c).W
	compactStrip := rowW > 0 && rowW < 480
	row := ui.Row(c).Key("act:"+act.ID).FillWidth().Height(30).Padding(0, 4, 0, 10).Gap(4).
		Radius(st.ControlRadius).Background(teal.Alpha(0.06)).AlignItems(ui.Center).Clip()
	if st.ControlBorderW > 0 {
		row = row.Border(st.ControlBorderW, borderCol)
	}
	if row.Hovered() {
		row = row.Background(teal.Alpha(0.12))
	}
	row.Children(func() {
		hit := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).FillHeight().Gap(7).
			AlignItems(ui.Center).Cursor(ui.CursorPointer).Clip().Tooltip(q)
		hit.OnClick(openBTW).Children(func() {
			if status == "running" {
				ui.Spinner(c).Size(11, 11).TextColor(teal)
			} else {
				ui.Icon(c, icons.Sparkles).Size(12, 12).TextColor(teal).Shrink(0)
			}
			ui.Row(c).Padding(1, 6).Radius(st.BadgeRadius).Background(teal.Alpha(0.18)).Shrink(0).Children(func() {
				ui.Text(c, i18n.T("gotta.activity.btw")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					FontWeight(700).TextColor(teal).SingleLine()
			})
			ui.Text(c, q).FontSize(fonts.Scale(fonts.SizeCaption)).
				FontWeight(500).TextColor(u.Text).Grow(1).MinWidth(40).SingleLine().Ellipsis("…")
			openLbl := "↗"
			if !compactStrip {
				openLbl = i18n.T("gotta.activity.open_chat") + " ↗"
			}
			ui.Text(c, openLbl).
				FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(teal).SingleLine().Shrink(0)
		})
		closeBtn := ui.Row(c).Size(22, 22).Radius(st.BadgeRadius).Justify(ui.Center).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.dismiss"))
		if closeBtn.Hovered() {
			closeBtn = closeBtn.Background(theme.PillHover(u))
		}
		closeBtn.OnClick(func() {
			if p.Sess != nil {
				p.Sess.DismissActivity(act.ID)
			}
			if p.W != nil {
				p.W.changed()
			}
		}).Children(func() {
			ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
		})
	})
}

func (p *AgentSessionPane) renderReviewActivityCard(c *ui.Context, u *ui.Theme, act *agentproto.ActivityCard, status string, statusCol ui.Color, collapsed bool) {
	ui.Column(c).Key("act:" + act.ID).FillWidth().Padding(8, 12).Gap(5).Radius(8).
		Background(u.Accent.Alpha(0.06)).Border(1, u.Accent.Alpha(0.32)).Children(func() {
		hdr := ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		hdr.OnClick(func() {
			p.widgetCollapsed["act:"+act.ID] = !collapsed
			if p.W != nil {
				p.W.changed()
			}
		}).Children(func() {
			if status == "running" {
				ui.Spinner(c).Size(12, 12).TextColor(statusCol)
			} else {
				ui.Icon(c, icons.Search).Size(12, 12).TextColor(u.Accent).Shrink(0)
			}
			ui.Row(c).Padding(1, 6).Radius(4).Background(u.Accent.Alpha(0.14)).Shrink(0).Children(func() {
				ui.Text(c, i18n.T("gotta.activity.review")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					FontWeight(600).TextColor(u.Accent).SingleLine()
			})
			ui.Text(c, act.Title).FontSize(fonts.Scale(fonts.SizeCaption)).
				FontWeight(600).TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			chev := icons.ChevDown
			if collapsed {
				chev = icons.Chevron
			}
			ui.Icon(c, chev).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
		})
		if !collapsed && act.Detail != "" {
			ui.Text(c, act.Detail).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Wrap()
		}
	})
}

func (p *AgentSessionPane) renderArtifactActivityCard(c *ui.Context, u *ui.Theme, act *agentproto.ActivityCard) {
	st := theme.CurrentStyle()
	artID := strings.TrimPrefix(act.ID, "artifact:")
	row := ui.Row(c).Key("act:"+act.ID).FillWidth().Height(32).Padding(0, 8, 0, 10).Gap(7).
		Radius(st.ControlRadius).Background(u.Accent.Alpha(0.06)).AlignItems(ui.Center).
		Cursor(ui.CursorPointer).Clip().Tooltip(i18n.T("gotta.inspector.tab_artifacts") + ": " + act.Title)
	if st.ControlBorderW > 0 {
		row = row.Border(st.ControlBorderW, u.Accent.Alpha(0.35))
	}
	if row.Hovered() {
		row = row.Background(u.Accent.Alpha(0.13))
	}
	row.OnClick(func() {
		if p.W != nil {
			p.W.OpenArtifactsDrawer(artID)
		}
	}).Children(func() {
		ui.Icon(c, icons.File).Size(12, 12).TextColor(u.Accent).Shrink(0)
		ui.Text(c, act.Title).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
			TextColor(u.Text).Grow(1).MinWidth(40).SingleLine().Ellipsis("…")
		if act.Role != "" {
			ui.Row(c).Padding(1, 6).Radius(st.BadgeRadius).Background(u.Accent.Alpha(0.14)).Shrink(0).Children(func() {
				ui.Text(c, act.Role).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
					TextColor(u.Accent).SingleLine()
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
		if act.Model != "" {
			ui.Text(c, act.Model).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				TextColor(u.TextMuted).SingleLine().Shrink(0)
		} else {
			ui.Box(c).Size(0, 0)
		}
		ui.Icon(c, icons.PanelRight).Size(12, 12).TextColor(u.Accent).Shrink(0)
	})
}

func (p *AgentSessionPane) renderHookActivityCard(c *ui.Context, u *ui.Theme, act *agentproto.ActivityCard, status string, statusCol ui.Color, collapsed bool) {
	ui.Column(c).Key("act:" + act.ID).FillWidth().Padding(5, 10).Gap(4).Radius(7).
		Background(u.Text.Alpha(0.025)).Border(1, theme.CardBorder(u)).Children(func() {
		hdr := ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		hdr.OnClick(func() {
			p.widgetCollapsed["act:"+act.ID] = !collapsed
			if p.W != nil {
				p.W.changed()
			}
		}).Children(func() {
			if status == "running" {
				ui.Spinner(c).Size(10, 10).TextColor(statusCol)
			} else {
				ui.Box(c).Size(6, 6).Radius(3).Background(statusCol).Shrink(0)
			}
			ui.Row(c).Padding(0, 5).Radius(3).Background(u.Text.Alpha(0.06)).Shrink(0).Children(func() {
				ui.Text(c, i18n.T("gotta.activity.hook")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted).SingleLine()
			})
			ui.Text(c, act.Title).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if collapsed && act.Detail != "" {
				ui.Text(c, singleLinePreview(act.Detail, 40)).Font(fonts.Family).
					FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted.Alpha(0.75)).SingleLine().Shrink(1)
			}
		})
		if !collapsed && act.Detail != "" {
			ui.Text(c, act.Detail).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).Wrap()
		}
	})
}

func (p *AgentSessionPane) resolveWidgetForm(w *agentproto.WidgetSpec, fields []agentproto.WidgetField, submitted bool) {
	if w == nil {
		return
	}
	var values map[string]any
	if submitted {
		rawVals := p.widgetFieldMap(w.ID, fields)
		values = make(map[string]any, len(fields))
		for _, f := range fields {
			rv := strings.TrimSpace(rawVals[f.Name])
			if f.Required && f.Kind != "checkbox" && rv == "" {
				if p.W != nil {
					p.W.say(i18n.T("gotta.widget.required", f.Label))
					p.W.changed()
				}
				return
			}
			if f.Kind == "checkbox" {
				values[f.Name] = strings.EqualFold(rv, "true")
			} else {
				values[f.Name] = rv
			}
		}
	}
	if p.uiBridge != nil && w.Blocking {
		p.uiBridge.ResolveForm(w.ID, submitted, values)
		return
	}
	status := "dismissed"
	if submitted {
		status = "submitted"
	}
	if p.Sess != nil {
		p.Sess.ResolveWidget(w.ID, status, values)
	}
	if submitted && p.Sess != nil {
		b, _ := json.Marshal(values)
		p.Prompt = fmt.Sprintf("[Widget %s submitted]: %s", w.ID, string(b))
		p.submitPrompt()
	} else if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) triggerWidgetAction(w *agentproto.WidgetSpec, act agentproto.WidgetAction) {
	switch strings.ToLower(strings.TrimSpace(act.HostAction)) {
	case "open_file":
		if act.Target != "" {
			p.openChatFile(act.Target, 0, 0)
		}
	case "open_artifact":
		if p.W != nil {
			p.W.OpenArtifactsDrawer(act.Target)
		}
	case "copy":
		if act.Target != "" {
			p.copyText(act.Target)
		}
	case "run_command":
		if act.Target != "" && p.W != nil {
			p.W.SpawnDaemonTab(p.TargetID, act.Label, "", p.CWD(), []string{act.Target})
		}
	default:
		if p.Sess != nil {
			p.Prompt = fmt.Sprintf("[Widget Action %s:%s] %s", w.ID, act.ID, act.Label)
			p.submitPrompt()
		}
	}
}

func cloneWidgetForToggle(w *agentproto.WidgetSpec, nodeID string, itemIdx int, checked bool) *agentproto.WidgetSpec {
	if w == nil {
		return nil
	}
	norm := agentproto.NormalizeWidgetSpec(*w)
	var walk func(nodes []agentproto.WidgetNode)
	walk = func(nodes []agentproto.WidgetNode) {
		for i := range nodes {
			if nodes[i].ID == nodeID && itemIdx >= 0 && itemIdx < len(nodes[i].CheckItems) {
				nodes[i].CheckItems[itemIdx].Checked = checked
				return
			}
			if len(nodes[i].Children) > 0 {
				walk(nodes[i].Children)
			}
		}
	}
	walk(norm.Nodes)
	return &norm
}

func firstNonEmptyStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			if s := strings.TrimSpace(fmt.Sprintf("%v", v)); s != "" {
				return s
			}
		}
	}
	return ""
}

func firstBool(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := m[k].(bool); ok {
			return v
		}
	}
	return false
}
