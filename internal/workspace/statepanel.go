package workspace

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

func (w *Workspace) renderStateDrawer(c *ui.Context, u *ui.Theme) {
	ap := w.focusedAgentPane()
	if ap == nil || ap.Sess == nil {
		ui.Box(c).Grow(1).FillWidth().Center().Padding(14).Children(func() {
			ui.Text(c, i18n.T("gotta.state.empty")).TextColor(u.TextMuted).
				FontSize(fonts.Scale(fonts.SizeCaption)).Wrap()
		})
		return
	}
	snap := ap.Sess.Snapshot()
	if len(snap.SharedState) == 0 && len(snap.StateChanges) == 0 {
		ui.Box(c).Grow(1).FillWidth().Center().Padding(14).Children(func() {
			ui.Text(c, i18n.T("gotta.state.empty")).TextColor(u.TextMuted).
				FontSize(fonts.Scale(fonts.SizeCaption)).Wrap()
		})
		return
	}

	mode := w.stateViewMode
	if mode != "json" {
		mode = "friendly"
	}

	ui.Column(c).Fill().MinWidth(0).Children(func() {
		// Header bar: Friendly / JSON switcher + version badge
		ui.Row(c).FillWidth().Padding(8, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			for _, tab := range []struct {
				id  string
				lbl string
			}{
				{"friendly", i18n.T("gotta.state.view_friendly")},
				{"json", i18n.T("gotta.state.view_json")},
			} {
				active := mode == tab.id
				bg := theme.InputBg(u)
				bd := theme.CardBorder(u)
				fg := u.TextMuted
				if active {
					bg = theme.PillActive(u)
					bd = theme.PillActiveBorder(u)
					fg = u.Accent
				}
				tb := ui.Row(c).Key("state-mode:"+tab.id).Height(22).Padding(0, 8).Radius(5).
					Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				tb.OnClick(func() {
					w.stateViewMode = tab.id
					w.changed()
				}).Children(func() {
					ui.Text(c, tab.lbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						FontWeight(600).TextColor(fg).SingleLine()
				})
			}
			ui.Spacer(c)
			ui.Row(c).Padding(1, 6).Radius(4).Background(theme.HostBadgeBg(u)).Shrink(0).Children(func() {
				ui.Text(c, fmt.Sprintf("v%d", snap.StateVersion)).Font(fonts.Family).
					FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(theme.HostBadgeFg(u)).SingleLine()
			})
		})
		ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u))

		ui.Scroll(c).Grow(1).FillWidth().ClipY().Children(func() {
			ui.Column(c).FillWidth().Padding(10, 10).Gap(8).Children(func() {
				if mode == "json" {
					w.renderStateJSONView(c, u, snap)
				} else {
					w.renderStateFriendlyView(c, u, ap, snap)
				}
			})
		})

		// Pending user-edit sync footer
		if len(snap.ClientStatePatch) > 0 {
			ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u))
			ui.Row(c).FillWidth().Padding(6, 10).Gap(4).AlignItems(ui.Center).
				Background(theme.BadgeTeal(u).Alpha(0.08)).Children(func() {
				ui.Text(c, i18n.T("gotta.state.pending_sync", len(snap.ClientStatePatch))).
					FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
					TextColor(theme.BadgeTeal(u)).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				undoLbl := i18n.T("gotta.state.undo")
				undoBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(undoLbl).Label(undoLbl)
				undoCol := u.TextMuted
				if undoBtn.Hovered() {
					undoBtn = undoBtn.Background(theme.PillHover(u))
					undoCol = u.Text
				}
				undoBtn.OnClick(func() {
					ap.Sess.UndoClientState()
					w.changed()
				}).Children(func() {
					ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(undoCol)
				})
				syncLbl := i18n.T("gotta.state.sync_now")
				syncBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(syncLbl).Label(syncLbl)
				if syncBtn.Hovered() {
					syncBtn = syncBtn.Background(u.Accent.Alpha(0.18))
				}
				syncBtn.OnClick(func() {
					ap.syncSharedStateNow()
				}).Children(func() {
					ui.Icon(c, icons.ArrowUp).Size(12, 12).TextColor(u.Accent)
				})
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
	})
}

func (w *Workspace) renderStateFriendlyView(c *ui.Context, u *ui.Theme, ap *AgentSessionPane, snap agentproto.Snapshot) {
	keys := make([]string, 0, len(snap.SharedState))
	for k := range snap.SharedState {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		key := k
		ptr := "/" + agentproto.EscapeJSONPointer(key)
		val := snap.SharedState[key]
		w.renderStateValueCard(c, u, ap, key, ptr, val)
	}
}

func (w *Workspace) renderStateValueCard(c *ui.Context, u *ui.Theme, ap *AgentSessionPane, label, ptr string, val any) {
	ui.Column(c).Key("st:"+ptr).FillWidth().Padding(8, 10).Gap(5).Radius(7).
		Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		switch tv := val.(type) {
		case bool:
			chk := tv
			ui.Checkbox(c, &chk, label).OnChange(func() {
				_, _ = ap.Sess.PatchSharedState([]agentproto.JSONPatchOp{
					{Op: "replace", Path: ptr, Value: chk},
				}, true)
				w.changed()
			})
		case []any:
			ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).SingleLine()
			if isTaskObjectSlice(tv) {
				for idx, elem := range tv {
					i := idx
					m := elem.(map[string]any)
					tLbl := firstNonEmptyStr(m, "label", "title", "name")
					boolKey := "done"
					if _, has := m["checked"]; has {
						boolKey = "checked"
					}
					chk := firstBool(m, "done", "checked")
					ui.Row(c).Key(fmt.Sprintf("st:%s/%d", ptr, i)).FillWidth().Children(func() {
						ui.Checkbox(c, &chk, tLbl).OnChange(func() {
							_, _ = ap.Sess.PatchSharedState([]agentproto.JSONPatchOp{
								{Op: "replace", Path: fmt.Sprintf("%s/%d/%s", ptr, i, boolKey), Value: chk},
							}, true)
							w.changed()
						})
					})
				}
			} else {
				ui.Row(c).FillWidth().Gap(4).Wrap().Children(func() {
					for i, elem := range tv {
						ui.Row(c).Key(fmt.Sprintf("st:%s:p%d", ptr, i)).Padding(1, 6).Radius(4).
							Background(u.Text.Alpha(0.06)).Children(func() {
							ui.Text(c, fmt.Sprintf("%v", elem)).Font(fonts.Family).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.Text).SingleLine()
						})
					}
				})
			}
		case map[string]any:
			ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).SingleLine()
			ckeys := make([]string, 0, len(tv))
			for ck := range tv {
				ckeys = append(ckeys, ck)
			}
			sort.Strings(ckeys)
			for _, ck := range ckeys {
				cptr := ptr + "/" + agentproto.EscapeJSONPointer(ck)
				cv := tv[ck]
				ui.Row(c).Key("st:"+cptr).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, ck).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine().Shrink(0)
					ui.Text(c, fmt.Sprintf("%v", cv)).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(u.Text).Grow(1).MinWidth(0).Wrap()
				})
			}
		default:
			strVal := fmt.Sprintf("%v", val)
			editing := w.stateEditKey == ptr
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, label).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
					TextColor(u.TextMuted).SingleLine().Shrink(0)
				ui.Spacer(c)
				if !editing {
					edLbl := i18n.T("gotta.mcp.edit")
					eb := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
						Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
						Tooltip(edLbl).Label(edLbl)
					edCol := u.TextMuted
					if eb.Hovered() {
						eb = eb.Background(theme.PillHover(u))
						edCol = u.Text
					}
					eb.OnClick(func() {
						w.stateEditKey = ptr
						w.stateEditBuf = strVal
						w.changed()
					}).Children(func() {
						ui.Icon(c, icons.File).Size(12, 12).TextColor(edCol)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
			if editing {
				buf := w.stateEditBuf
				ui.TextInput(c, &buf).FillWidth().OnChange(func() { w.stateEditBuf = buf })
				ui.Row(c).Gap(4).Children(func() {
					apLbl := i18n.T("gotta.state.apply")
					apBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
						Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).
						Tooltip(apLbl).Label(apLbl)
					if apBtn.Hovered() {
						apBtn = apBtn.Background(u.Accent.Alpha(0.18))
					}
					apBtn.OnClick(func() {
						var parsed any = w.stateEditBuf
						if _, isNum := val.(float64); isNum {
							if f, err := strconv.ParseFloat(strings.TrimSpace(w.stateEditBuf), 64); err == nil {
								parsed = f
							}
						}
						_, _ = ap.Sess.PatchSharedState([]agentproto.JSONPatchOp{
							{Op: "replace", Path: ptr, Value: parsed},
						}, true)
						w.stateEditKey = ""
						w.stateEditBuf = ""
						w.changed()
					}).Children(func() {
						ui.Icon(c, icons.Check).Size(12, 12).TextColor(u.Accent)
					})
					cnLbl := i18n.T("gotta.widget.cancel")
					cnBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
						Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).
						Tooltip(cnLbl).Label(cnLbl)
					cnCol := u.TextMuted
					if cnBtn.Hovered() {
						cnBtn = cnBtn.Background(theme.PillHover(u))
						cnCol = u.Text
					}
					cnBtn.OnClick(func() {
						w.stateEditKey = ""
						w.stateEditBuf = ""
						w.changed()
					}).Children(func() {
						ui.Icon(c, icons.Close).Size(12, 12).TextColor(cnCol)
					})
				})
			} else {
				ui.Text(c, strVal).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.Text).Wrap()
			}
		}
	})
}

func (w *Workspace) renderStateJSONView(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot) {
	if len(snap.StateChanges) > 0 {
		ui.Column(c).FillWidth().Padding(8, 10).Gap(3).Radius(7).
			Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
			ui.Text(c, i18n.T("gotta.state.recent_changes")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				FontWeight(700).TextColor(u.TextMuted).SingleLine()
			start := len(snap.StateChanges) - 8
			if start < 0 {
				start = 0
			}
			for i := len(snap.StateChanges) - 1; i >= start; i-- {
				ch := snap.StateChanges[i]
				sym := "~"
				col := theme.RiskCautionFg(u)
				if ch.Op == "add" {
					sym = "+"
					col = theme.StatusDone(u)
				} else if ch.Op == "remove" {
					sym = "-"
					col = theme.StatusError(u)
				}
				ui.Row(c).Key(fmt.Sprintf("chg-%d", i)).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Text(c, sym).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(700).TextColor(col).Shrink(0)
					ui.Text(c, ch.Path).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.Text).SingleLine().Ellipsis("…")
				})
			}
		})
	}
	pretty, _ := json.MarshalIndent(snap.SharedState, "", "  ")
	if len(pretty) == 0 {
		pretty = []byte("{}")
	}
	ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(7).
		Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, "JSON").FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(700).TextColor(u.TextMuted)
			ui.Spacer(c)
			cpLbl := i18n.T("gotta.proto.copy")
			cpBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(cpLbl).Label(cpLbl)
			cpCol := u.TextMuted
			if cpBtn.Hovered() {
				cpBtn = cpBtn.Background(theme.PillHover(u))
				cpCol = u.Text
			}
			cpBtn.OnClick(func() {
				w.svc.WriteClipboard(string(pretty))
				w.say(i18n.T("gotta.proto.copied"))
			}).Children(func() {
				ui.Icon(c, icons.Copy).Size(12, 12).TextColor(cpCol)
			})
		})
		ui.Column(c).FillWidth().Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
			ui.Text(c, string(pretty)).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				TextColor(u.Text).Wrap()
		})
	})
}

func isTaskObjectSlice(arr []any) bool {
	if len(arr) == 0 {
		return false
	}
	for _, elem := range arr {
		m, ok := elem.(map[string]any)
		if !ok {
			return false
		}
		if firstNonEmptyStr(m, "label", "title", "name") == "" {
			return false
		}
		_, hasDone := m["done"].(bool)
		_, hasChk := m["checked"].(bool)
		if !hasDone && !hasChk {
			return false
		}
	}
	return true
}
