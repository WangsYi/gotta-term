package workspace

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

type questionDraft struct {
	activeIdx int
	selected  map[string]map[string]bool // questionID -> optionID -> selected
	otherOn   map[string]bool            // questionID -> "Other" toggled on
	otherText map[string]string          // questionID -> free-text / "Other" input
	valErr    string
}

func (p *AgentSessionPane) questionDraftFor(ent agentproto.Entry) *questionDraft {
	if p.questionDrafts == nil {
		p.questionDrafts = map[string]*questionDraft{}
	}
	d := p.questionDrafts[ent.ApprovalID]
	if d == nil {
		d = &questionDraft{
			selected:  map[string]map[string]bool{},
			otherOn:   map[string]bool{},
			otherText: map[string]string{},
		}
		for _, q := range ent.Questions {
			d.selected[q.ID] = map[string]bool{}
			if strings.TrimSpace(q.DefaultValue) != "" {
				d.otherText[q.ID] = q.DefaultValue
				if len(q.Options) > 0 && q.AllowOther {
					d.otherOn[q.ID] = true
				}
			}
		}
		p.questionDrafts[ent.ApprovalID] = d
	} else {
		for _, q := range ent.Questions {
			if d.selected[q.ID] == nil {
				d.selected[q.ID] = map[string]bool{}
			}
		}
	}
	return d
}

func (p *AgentSessionPane) respondQuestions(approvalID string, answers map[string][]string, label string, submitted bool) {
	if p.Sess == nil || approvalID == "" {
		return
	}
	if p.approvalSending == nil {
		p.approvalSending = map[string]bool{}
	}
	if p.approvalErr == nil {
		p.approvalErr = map[string]string{}
	}
	if p.approvalSending[approvalID] {
		return
	}
	p.approvalSending[approvalID] = true
	delete(p.approvalErr, approvalID)
	if p.W != nil {
		p.W.changed()
	}
	sess := p.Sess
	w := p.W
	go func() {
		err := sess.RespondQuestions(approvalID, answers, label, submitted)
		update := func() {
			delete(p.approvalSending, approvalID)
			if err != nil {
				p.approvalErr[approvalID] = err.Error()
				if w != nil {
					w.say(i18n.T("gotta.agent.approval_failed", err.Error()))
				}
			} else {
				delete(p.questionDrafts, approvalID)
			}
			if w != nil {
				w.changed()
			}
		}
		if w != nil {
			w.post(update)
		} else {
			update()
		}
	}()
}

func (p *AgentSessionPane) renderQuestionCard(c *ui.Context, u *ui.Theme, ent agentproto.Entry) {
	draft := p.questionDraftFor(ent)
	total := len(ent.Questions)
	if total == 0 {
		return
	}
	if draft.activeIdx < 0 {
		draft.activeIdx = 0
	} else if draft.activeIdx >= total {
		draft.activeIdx = total - 1
	}

	sending := p.approvalSending[ent.ApprovalID]
	errMsg := strings.TrimSpace(p.approvalErr[ent.ApprovalID])
	if errMsg == "" {
		errMsg = strings.TrimSpace(draft.valErr)
	}

	fg := u.Accent
	bg := u.Accent.Alpha(0.06)
	bd := u.Accent.Alpha(0.42)
	if ent.Resolved {
		fg = u.TextMuted
		bg = theme.ComposerBg(u)
		bd = theme.CardBorder(u)
	}

	st := theme.CurrentStyle()
	card := ui.Column(c).Key("qcard:" + ent.ApprovalID).FillWidth().Padding(14, 16).Gap(12).
		Radius(st.CardRadius).Background(bg)
	if st.CardBorderWidth > 0 {
		card = card.Border(st.CardBorderWidth, bd)
	}
	card.Children(func() {
		// Header row
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ListTree).Size(14, 14).TextColor(fg).Shrink(0)
			ui.Text(c, i18n.T("gotta.question.title")).FontSize(fonts.Scale(fonts.SizeCaption)).
				FontWeight(700).TextColor(fg).SingleLine().Shrink(0)
			if total > 1 && !ent.Resolved {
				ui.Row(c).Height(18).Padding(0, 6).Radius(4).
					Background(u.Text.Alpha(0.07)).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, i18n.T("gotta.question.step_progress", fmt.Sprintf("%d", draft.activeIdx+1), fmt.Sprintf("%d", total))).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
				})
			} else if total > 1 {
				ui.Row(c).Height(18).Padding(0, 6).Radius(4).
					Background(u.Text.Alpha(0.07)).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, i18n.T("gotta.question.count", fmt.Sprintf("%d", total))).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Spacer(c)
			if ent.Resolved {
				isCancel := len(ent.QuestionAnswers) == 0 && (strings.EqualFold(ent.ChosenLabel, "Cancelled") ||
					ent.ChosenLabel == i18n.T("gotta.widget.dismissed"))
				pillBg := theme.StatusDone(u).Alpha(0.15)
				pillFg := theme.StatusDone(u)
				pillText := i18n.T("gotta.widget.submitted")
				if isCancel {
					pillBg = u.Text.Alpha(0.08)
					pillFg = u.TextMuted
					pillText = i18n.T("gotta.widget.dismissed")
				}
				ui.Row(c).Height(22).Padding(0, 8).Gap(4).Radius(6).
					Background(pillBg).AlignItems(ui.Center).Shrink(0).Children(func() {
					if !isCancel {
						ui.Icon(c, icons.Check).Size(11, 11).TextColor(pillFg).Shrink(0)
					} else {
						ui.Box(c).Size(0, 0)
					}
					ui.Text(c, pillText).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(pillFg).SingleLine()
				})
			} else if ent.ToolName != "" {
				ui.Text(c, ent.ToolName).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted).SingleLine().Shrink(0)
			} else {
				ui.Box(c).Size(0, 0)
			}
		})

		// Resolved summary view
		if ent.Resolved {
			ui.Column(c).FillWidth().Gap(8).Children(func() {
				if len(ent.QuestionAnswers) == 0 {
					lbl := strings.TrimSpace(ent.ChosenLabel)
					if lbl == "" {
						lbl = i18n.T("gotta.widget.dismissed")
					}
					ui.Text(c, lbl).FontSize(fonts.ChatScale(fonts.SizeBadge)).TextColor(u.TextMuted).Wrap()
					return
				}
				for qi, q := range ent.Questions {
					vals := ent.QuestionAnswers[q.ID]
					if len(vals) == 0 {
						continue
					}
					ui.Row(c).Key(fmt.Sprintf("qres:%s:%d", ent.ApprovalID, qi)).
						FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
						qTitle := strings.TrimSpace(q.Header)
						if qTitle == "" {
							qTitle = strings.TrimSpace(q.Question)
						}
						if qTitle != "" {
							ui.Text(c, qTitle).FontSize(fonts.ChatScale(fonts.SizeBadge)).
								FontWeight(600).TextColor(u.TextMuted).SingleLine().Ellipsis("…").MaxWidth(220)
						}
						for vi, val := range vals {
							shown := val
							if q.IsSecret && strings.TrimSpace(shown) != "" {
								shown = i18n.T("gotta.question.secret_masked")
							}
							ui.Row(c).Key(fmt.Sprintf("qchip:%s:%d:%d", ent.ApprovalID, qi, vi)).
								Padding(2, 8).Radius(5).Background(theme.InputBg(u)).
								Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Children(func() {
								ui.Text(c, shown).FontSize(fonts.ChatScale(fonts.SizeBadge)).
									TextColor(u.Text).SingleLine()
							})
						}
					})
				}
			})
			return
		}

		// Tab strip for multi-question step navigation (always mounted slot for stable sibling IDs).
		if total > 1 {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				for qi, q := range ent.Questions {
					qi := qi
					isActive := qi == draft.activeIdx
					answered := questionHasAnswer(q, draft)
					tabBg := theme.InputBg(u)
					tabBd := theme.CardBorder(u)
					tabFg := u.TextMuted
					weight := 500
					switch {
					case isActive:
						tabBg = theme.PillActive(u)
						tabBd = theme.PillActiveBorder(u)
						tabFg = u.Accent
						weight = 600
					case answered:
						tabBg = theme.StatusDone(u).Alpha(0.10)
						tabBd = theme.StatusDone(u).Alpha(0.35)
						tabFg = u.Text
					}
					tab := ui.Row(c).Key(fmt.Sprintf("qtab:%s:%d", ent.ApprovalID, qi)).
						Height(26).Padding(0, 10).Gap(6).Radius(6).
						Background(tabBg).Border(1, tabBd).AlignItems(ui.Center).Shrink(0)
					if sending {
						tab = tab.Opacity(0.65)
					} else {
						tab = tab.Cursor(ui.CursorPointer)
						if tab.Hovered() && !isActive {
							tab = tab.Background(theme.PillHover(u))
						}
					}
					tab.OnClick(func() {
						if sending {
							return
						}
						draft.activeIdx = qi
						draft.valErr = ""
						if p.W != nil {
							p.W.changed()
						}
					}).Children(func() {
						if answered && !isActive {
							ui.Icon(c, icons.Check).Size(10, 10).TextColor(theme.StatusDone(u)).Shrink(0)
						} else {
							badgeBg := u.Text.Alpha(0.08)
							badgeFg := tabFg
							if isActive {
								badgeBg = u.Accent.Alpha(0.18)
								badgeFg = u.Accent
							}
							ui.Row(c).Size(16, 16).Radius(8).Background(badgeBg).
								AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
								ui.Text(c, fmt.Sprintf("%d", qi+1)).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
									FontWeight(700).TextColor(badgeFg).SingleLine()
							})
						}
						ui.Text(c, questionTabLabel(qi, q)).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(weight).TextColor(tabFg).SingleLine().Ellipsis("…").MaxWidth(180)
					})
				}
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		// Active question body (only the current step is rendered)
		qi := draft.activeIdx
		q := ent.Questions[qi]
		qKey := fmt.Sprintf("qstep:%s:%d:%s", ent.ApprovalID, qi, q.ID)
		ui.Column(c).Key(qKey).FillWidth().Gap(8).Children(func() {
			// Question header & prompt text
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					if hdr := strings.TrimSpace(q.Header); hdr != "" {
						ui.Text(c, hdr).FontSize(fonts.Scale(fonts.SizeCaption)).
							FontWeight(600).TextColor(u.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
					} else {
						ui.Box(c).Size(0, 0).Grow(1)
					}
					if q.MultiSelect {
						ui.Row(c).Height(18).Padding(0, 6).Radius(4).
							Background(u.Text.Alpha(0.07)).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Text(c, i18n.T("gotta.question.multi")).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
				})
				if qt := strings.TrimSpace(q.Question); qt != "" && qt != strings.TrimSpace(q.Header) {
					ui.Column(c).FillWidth().Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
						ui.Text(c, qt).FontSize(fonts.ChatScale(fonts.SizeCaption)).
							TextColor(u.Text).Wrap()
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})

			if len(q.Options) > 0 {
				selMap := draft.selected[q.ID]
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					for oi, opt := range q.Options {
						opt := opt
						optKey := opt.ID
						if optKey == "" {
							optKey = opt.Label
						}
						isSel := selMap[optKey]
						rowBg := theme.InputBg(u)
						rowBd := theme.CardBorder(u)
						lblCol := u.Text
						if isSel {
							rowBg = theme.PillActive(u)
							rowBd = theme.PillActiveBorder(u)
							lblCol = u.Accent
						}
						row := ui.Row(c).Key(fmt.Sprintf("%s:o%d", qKey, oi)).
							FillWidth().Padding(8, 10).Gap(10).Radius(8).
							Background(rowBg).Border(1, rowBd).AlignItems(ui.Center)
						if sending {
							row = row.Opacity(0.65)
						} else {
							row = row.Cursor(ui.CursorPointer)
							if row.Hovered() && !isSel {
								row = row.Background(theme.PillHover(u))
							}
						}
						row.OnClick(func() {
							if sending {
								return
							}
							draft.valErr = ""
							if q.MultiSelect {
								if selMap[optKey] {
									delete(selMap, optKey)
								} else {
									selMap[optKey] = true
								}
							} else {
								for k := range selMap {
									delete(selMap, k)
								}
								selMap[optKey] = true
								draft.otherOn[q.ID] = false
							}
							if p.W != nil {
								p.W.changed()
							}
						}).Children(func() {
							renderQuestionIndicator(c, u, q.MultiSelect, isSel)
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, opt.Label).FontSize(fonts.ChatScale(fonts.SizeCaption)).
									FontWeight(600).TextColor(lblCol).Wrap()
								if desc := strings.TrimSpace(opt.Description); desc != "" {
									ui.Text(c, desc).FontSize(fonts.ChatScale(fonts.SizeBadge)).
										TextColor(u.TextMuted).Wrap()
								}
							})
						})
					}

					if q.AllowOther {
						otherSel := draft.otherOn[q.ID]
						rowBg := theme.InputBg(u)
						rowBd := theme.CardBorder(u)
						lblCol := u.TextMuted
						if otherSel {
							rowBg = theme.PillActive(u)
							rowBd = theme.PillActiveBorder(u)
							lblCol = u.Accent
						}
						oRow := ui.Row(c).Key(qKey + ":other").
							FillWidth().Padding(8, 10).Gap(10).Radius(8).
							Background(rowBg).Border(1, rowBd).AlignItems(ui.Center)
						if sending {
							oRow = oRow.Opacity(0.65)
						} else {
							oRow = oRow.Cursor(ui.CursorPointer)
							if oRow.Hovered() && !otherSel {
								oRow = oRow.Background(theme.PillHover(u))
							}
						}
						oRow.OnClick(func() {
							if sending {
								return
							}
							draft.valErr = ""
							if q.MultiSelect {
								draft.otherOn[q.ID] = !otherSel
							} else {
								for k := range selMap {
									delete(selMap, k)
								}
								draft.otherOn[q.ID] = true
							}
							if p.W != nil {
								p.W.changed()
							}
						}).Children(func() {
							renderQuestionIndicator(c, u, q.MultiSelect, otherSel)
							ui.Text(c, i18n.T("gotta.question.other")).
								FontSize(fonts.ChatScale(fonts.SizeCaption)).
								FontWeight(500).TextColor(lblCol).SingleLine()
						})

						// Unconditionally mounted input slot to keep sibling indices stable.
						if otherSel {
							val := draft.otherText[q.ID]
							ph := strings.TrimSpace(q.Placeholder)
							if ph == "" {
								ph = i18n.T("gotta.question.other_placeholder")
							}
							inp := ui.TextInput(c, &val).Placeholder(ph).FillWidth().
								OnChange(func() {
									draft.otherText[q.ID] = val
									draft.valErr = ""
								})
							if q.IsSecret {
								inp.Password()
							}
						} else {
							ui.Box(c).Size(0, 0)
						}
					} else {
						ui.Box(c).Size(0, 0)
					}
				})
			} else {
				val := draft.otherText[q.ID]
				ph := strings.TrimSpace(q.Placeholder)
				if ph == "" {
					ph = i18n.T("gotta.question.input_placeholder")
				}
				if q.Multiline {
					ui.TextArea(c, &val).Placeholder(ph).FillWidth().MinHeight(64).
						OnChange(func() {
							draft.otherText[q.ID] = val
							draft.valErr = ""
						})
				} else {
					inp := ui.TextInput(c, &val).Placeholder(ph).FillWidth().
						OnChange(func() {
							draft.otherText[q.ID] = val
							draft.valErr = ""
						})
					if q.IsSecret {
						inp.Password()
					}
				}
			}
		})

		// Unconditionally mounted error banner slot
		if errMsg != "" {
			errCol := theme.StatusError(u)
			ui.Row(c).FillWidth().Padding(6, 10).Gap(6).Radius(6).
				Background(errCol.Alpha(0.12)).Border(1, errCol.Alpha(0.45)).
				AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Close).Size(11, 11).TextColor(errCol).Shrink(0)
				ui.Text(c, errMsg).FontSize(fonts.ChatScale(fonts.SizeBadge)).TextColor(errCol).Wrap()
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		// Footer buttons with stable sibling slots (Back | Next/Submit | Cancel | Spinner)
		isLast := draft.activeIdx >= total-1
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if total > 1 && draft.activeIdx > 0 {
				prevBtn := ui.Row(c).Height(28).Padding(0, 12).Gap(4).Radius(7).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
					AlignItems(ui.Center).Shrink(0)
				if sending {
					prevBtn = prevBtn.Opacity(0.6)
				} else {
					prevBtn = prevBtn.Cursor(ui.CursorPointer)
					if prevBtn.Hovered() {
						prevBtn = prevBtn.Background(theme.PillHover(u))
					}
				}
				prevBtn.OnClick(func() {
					if sending {
						return
					}
					draft.activeIdx--
					draft.valErr = ""
					if p.W != nil {
						p.W.changed()
					}
				}).Children(func() {
					ui.Icon(c, icons.ChevStart).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
					ui.Text(c, i18n.T("gotta.question.prev")).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(500).TextColor(u.Text).SingleLine()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}

			if !isLast {
				nextBtn := ui.Row(c).Height(28).Padding(0, 14).Gap(4).Radius(7).
					Background(u.Accent).Border(1, u.Accent).AlignItems(ui.Center).Shrink(0)
				if sending {
					nextBtn = nextBtn.Opacity(0.6)
				} else {
					nextBtn = nextBtn.Cursor(ui.CursorPointer)
					if nextBtn.Hovered() {
						nextBtn = nextBtn.Background(u.Accent.Alpha(0.86))
					}
				}
				nextBtn.OnClick(func() {
					if sending {
						return
					}
					draft.activeIdx++
					draft.valErr = ""
					if p.W != nil {
						p.W.changed()
					}
				}).Children(func() {
					ui.Text(c, i18n.T("gotta.question.next")).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(u.AccentText).SingleLine()
					ui.Icon(c, icons.ChevEnd).Size(11, 11).TextColor(u.AccentText).Shrink(0)
				})
			} else {
				subBtn := ui.Row(c).Height(28).Padding(0, 14).Gap(5).Radius(7).
					Background(u.Accent).Border(1, u.Accent).AlignItems(ui.Center).Shrink(0)
				if sending {
					subBtn = subBtn.Opacity(0.6)
				} else {
					subBtn = subBtn.Cursor(ui.CursorPointer)
					if subBtn.Hovered() {
						subBtn = subBtn.Background(u.Accent.Alpha(0.86))
					}
				}
				subBtn.OnClick(func() {
					if sending {
						return
					}
					answers, summary, missing, missingIdx := collectQuestionAnswers(ent.Questions, draft)
					if missingIdx >= 0 {
						draft.activeIdx = missingIdx
						draft.valErr = i18n.T("gotta.question.unanswered", missing)
						if p.W != nil {
							p.W.changed()
						}
						return
					}
					draft.valErr = ""
					p.respondQuestions(ent.ApprovalID, answers, summary, true)
				}).Children(func() {
					ui.Icon(c, icons.Check).Size(11, 11).TextColor(u.AccentText).Shrink(0)
					ui.Text(c, i18n.T("gotta.widget.submit")).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(u.AccentText).SingleLine()
				})
			}

			canBtn := ui.Row(c).Height(28).Padding(0, 12).Radius(7).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Shrink(0)
			if sending {
				canBtn = canBtn.Opacity(0.6)
			} else {
				canBtn = canBtn.Cursor(ui.CursorPointer)
				if canBtn.Hovered() {
					canBtn = canBtn.Background(theme.PillHover(u))
				}
			}
			canBtn.OnClick(func() {
				if sending {
					return
				}
				p.respondQuestions(ent.ApprovalID, nil, i18n.T("gotta.widget.dismissed"), false)
			}).Children(func() {
				ui.Text(c, i18n.T("gotta.widget.cancel")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(500).TextColor(u.TextMuted).SingleLine()
			})

			if sending {
				ui.Spinner(c).Size(14, 14).TextColor(u.Accent)
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Spacer(c)
		})
	})
}

func questionTabLabel(idx int, q agentproto.UserQuestion) string {
	if hdr := strings.TrimSpace(q.Header); hdr != "" {
		return hdr
	}
	return fmt.Sprintf("Q%d", idx+1)
}

func questionHasAnswer(q agentproto.UserQuestion, draft *questionDraft) bool {
	if len(q.Options) > 0 {
		sel := draft.selected[q.ID]
		for _, opt := range q.Options {
			key := opt.ID
			if key == "" {
				key = opt.Label
			}
			if sel[key] {
				return true
			}
		}
		if q.AllowOther && draft.otherOn[q.ID] && strings.TrimSpace(draft.otherText[q.ID]) != "" {
			return true
		}
		return false
	}
	return strings.TrimSpace(draft.otherText[q.ID]) != ""
}

func renderQuestionIndicator(c *ui.Context, u *ui.Theme, multi, selected bool) {
	if multi {
		bg := ui.Transparent
		bd := u.TextMuted.Alpha(0.55)
		if selected {
			bg = u.Accent
			bd = u.Accent
		}
		ui.Row(c).Size(16, 16).Radius(4).Background(bg).Border(1.5, bd).
			AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
			if selected {
				ui.Icon(c, icons.Check).Size(10, 10).TextColor(u.AccentText)
			} else {
				ui.Box(c).Size(0, 0)
			}
		})
		return
	}
	bd := u.TextMuted.Alpha(0.55)
	if selected {
		bd = u.Accent
	}
	ui.Row(c).Size(16, 16).Radius(8).Border(1.5, bd).
		AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
		if selected {
			ui.Box(c).Size(8, 8).Radius(4).Background(u.Accent)
		} else {
			ui.Box(c).Size(0, 0)
		}
	})
}

func collectQuestionAnswers(qs []agentproto.UserQuestion, draft *questionDraft) (answers map[string][]string, summary string, missing string, missingIdx int) {
	answers = make(map[string][]string, len(qs))
	var summaryParts []string
	for qi, q := range qs {
		var vals []string
		if len(q.Options) > 0 {
			sel := draft.selected[q.ID]
			for _, opt := range q.Options {
				key := opt.ID
				if key == "" {
					key = opt.Label
				}
				if sel[key] {
					vals = append(vals, key)
				}
			}
			if q.AllowOther && draft.otherOn[q.ID] {
				if ot := strings.TrimSpace(draft.otherText[q.ID]); ot != "" {
					vals = append(vals, ot)
				}
			}
		} else {
			if tv := strings.TrimSpace(draft.otherText[q.ID]); tv != "" {
				vals = append(vals, tv)
			}
		}
		if len(vals) == 0 {
			lbl := strings.TrimSpace(q.Header)
			if lbl == "" {
				lbl = strings.TrimSpace(q.Question)
			}
			if lbl == "" {
				lbl = q.ID
			}
			return nil, "", lbl, qi
		}
		answers[q.ID] = vals
		if q.IsSecret {
			summaryParts = append(summaryParts, i18n.T("gotta.question.secret_masked"))
		} else {
			summaryParts = append(summaryParts, strings.Join(vals, ", "))
		}
	}
	return answers, strings.Join(summaryParts, " · "), "", -1
}

func isGenericAllowOnceLabel(lbl string) bool {
	switch strings.ToLower(strings.TrimSpace(lbl)) {
	case "", "allow", "allow once", "allow_once", "approve", "yes":
		return true
	default:
		return false
	}
}

func isGenericAllowAlwaysLabel(lbl string) bool {
	switch strings.ToLower(strings.TrimSpace(lbl)) {
	case "", "allow always", "allow_always", "always allow":
		return true
	default:
		return false
	}
}

func isGenericRejectLabel(lbl string) bool {
	switch strings.ToLower(strings.TrimSpace(lbl)) {
	case "", "deny", "reject", "reject once", "reject_once", "no":
		return true
	default:
		return false
	}
}

// OpenQuestionCardDemo opens a demo tab showing a resolved question card and an
// active Codex multi-question interactive prompt card in tabbed step-by-step mode.
func (w *Workspace) OpenQuestionCardDemo() {
	now := time.Now()
	resolvedQ := []agentproto.UserQuestion{
		{
			ID:       "env",
			Header:   "Target environment",
			Question: "Which environment should I prepare the migration script for?",
			Options: []agentproto.QuestionOption{
				{ID: "Staging", Label: "Staging", Description: "Safe sandbox DB with anonymized data"},
				{ID: "Production", Label: "Production", Description: "Live primary database cluster"},
			},
		},
	}
	activeQ := []agentproto.UserQuestion{
		{
			ID:         "strategy",
			Header:     "Migration strategy",
			Question:   "How should we roll out the new session schema?",
			AllowOther: true,
			Options: []agentproto.QuestionOption{
				{ID: "Blue-Green", Label: "Blue-Green", Description: "Run both schemas side by side and cut over atomically"},
				{ID: "Rolling", Label: "Rolling", Description: "Add nullable columns first, backfill in background"},
				{ID: "Maintenance", Label: "Maintenance window", Description: "Short downtime during off-peak hours for a clean swap"},
			},
		},
		{
			ID:          "checks",
			Header:      "Safety checks",
			Question:    "Which verification steps should be included before cutover?",
			MultiSelect: true,
			Options: []agentproto.QuestionOption{
				{ID: "Dry run", Label: "Dry run", Description: "Execute against a cloned snapshot"},
				{ID: "Checksum", Label: "Row checksum", Description: "Verify row counts and hashes match"},
				{ID: "Rollback test", Label: "Rollback test", Description: "Confirm down-migration succeeds cleanly"},
			},
		},
		{
			ID:          "token",
			Header:      "Deploy token",
			Question:    "Enter the temporary staging token (masked in transcript):",
			Placeholder: "Paste token…",
			IsSecret:    true,
		},
	}
	activeEnt := agentproto.Entry{
		ID:         "q-active-1",
		Kind:       agentproto.EntryApproval,
		Timestamp:  now,
		ApprovalID: "codex-ui-demo-active",
		ToolName:   "requestUserInput",
		Text:       "Migration strategy",
		RiskLevel:  agentproto.RiskLow,
		Questions:  activeQ,
	}
	activeCopy := activeEnt
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex",
		Protocol:  "codex-rpc",
		TargetID:  "local",
		Cwd:       `E:\work\warp-go`,
		SessionID: "demo-questions-01",
		Title:     "Question Card Demo",
		State:     agentproto.StateBlocked,
		Mode:      "plan",
		Entries: []agentproto.Entry{
			{
				ID:        "u-1",
				Kind:      agentproto.EntryUser,
				Timestamp: now.Add(-2 * time.Minute),
				Text:      "Plan the session schema migration and ask me before deciding the rollout strategy.",
			},
			{
				ID:              "q-resolved-1",
				Kind:            agentproto.EntryApproval,
				Timestamp:       now.Add(-time.Minute),
				ApprovalID:      "codex-ui-demo-resolved",
				ToolName:        "requestUserInput",
				Text:            "Target environment",
				RiskLevel:       agentproto.RiskLow,
				Questions:       resolvedQ,
				Resolved:        true,
				ChosenLabel:     "Staging",
				QuestionAnswers: map[string][]string{"env": {"Staging"}},
			},
			activeEnt,
		},
		PendingApproval: &activeCopy,
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "codex",
		Cwd:      `E:\work\warp-go`,
		Label:    "Question Card Demo",
	})
	// Showcase active tab 1, answered tab 2 (checkmark), and unanswered tab 3.
	d := pane.questionDraftFor(activeEnt)
	d.activeIdx = 0
	d.selected["strategy"]["Blue-Green"] = true
	d.selected["checks"]["Dry run"] = true
	d.selected["checks"]["Rollback test"] = true
	w.pushTabIn(pane, "Question Card Demo", w.curSpaceKey())
}
