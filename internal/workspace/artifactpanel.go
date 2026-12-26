package workspace

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// renderArtifactsDrawer renders the right inspector Artifacts / Deliverables
// viewer with version history, Markdown/SVG/diagram/code preview, export/copy,
// inline review annotations, and 1-click "Send feedback to chat".
func (w *Workspace) renderArtifactsDrawer(c *ui.Context, u *ui.Theme) {
	ap := w.focusedAgentPane()
	if ap == nil || ap.Sess == nil {
		ui.Box(c).Grow(1).FillWidth().Center().Padding(14).Children(func() {
			ui.Text(c, i18n.T("gotta.artifact.empty")).TextColor(u.TextMuted).
				FontSize(fonts.Scale(fonts.SizeCaption)).Wrap()
		})
		return
	}
	snap := ap.Sess.Snapshot()
	if len(snap.Artifacts) == 0 {
		ui.Box(c).Grow(1).FillWidth().Center().Padding(14).Children(func() {
			ui.Text(c, i18n.T("gotta.artifact.empty")).TextColor(u.TextMuted).
				FontSize(fonts.Scale(fonts.SizeCaption)).Wrap()
		})
		return
	}

	// Resolve selected artifact (default to most recently appended).
	selIdx := len(snap.Artifacts) - 1
	if ap.selectedArtifactID != "" {
		for i := range snap.Artifacts {
			if snap.Artifacts[i].ID == ap.selectedArtifactID {
				selIdx = i
				break
			}
		}
	}
	art := snap.Artifacts[selIdx]
	ap.selectedArtifactID = art.ID

	activeVer, activeContent, activeSummary := resolveArtifactVersion(art, ap.selectedArtifactVer)

	ui.Column(c).Fill().MinWidth(0).MinHeight(0).Children(func() {
		// 1. Artifact selector strip
		ui.Row(c).FillWidth().Padding(6, 8).Gap(4).AlignItems(ui.Center).Wrap().Shrink(0).Children(func() {
			for i := range snap.Artifacts {
				a := snap.Artifacts[i]
				selected := a.ID == art.ID
				bg := theme.InputBg(u)
				bd := theme.CardBorder(u)
				fg := u.TextMuted
				if selected {
					bg = theme.PillActive(u)
					bd = theme.PillActiveBorder(u)
					fg = u.Accent
				}
				unresolved := countUnresolvedAnnotations(a.Annotations)
				chip := ui.Row(c).Key("art-chip:"+a.ID).Height(24).Padding(0, 7).Gap(4).Radius(6).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(a.Title)
				chipBg := theme.InputBg(u)
				chipBd := theme.CardBorder(u)
				if selected {
					chipBg = ui.Transparent
					chipBd = ui.Transparent
				} else if chip.Hovered() {
					chipBg = theme.PillHover(u)
					fg = u.Text
				}
				animHoverBg(chip, "bg", chipBg).Border(1, chipBd).OnClick(func() {
					ap.selectedArtifactID = a.ID
					ap.selectedArtifactVer = 0
					w.changed()
				}).Children(func() {
					if selected {
						ui.Box(c).Key("art-chip-plate").Absolute().Top(0).Bottom(0).Left(0).Right(0).
							Radius(6).Background(bg).Border(1, bd).PassThrough().ZIndex(-1).
							Transition(matchPlate(artifactChipMatchKey{}))
					} else {
						ui.Box(c).Size(0, 0)
					}
					ui.Icon(c, artifactKindIcon(a.Kind)).Size(11, 11).TextColor(fg).Shrink(0)
					ui.Text(c, singleLinePreview(a.Title, 20)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						FontWeight(600).TextColor(fg).SingleLine()
					ui.Text(c, fmt.Sprintf("v%d", a.Version)).Font(fonts.Family).
						FontSize(fonts.Scale(fonts.SizeBadge - 2)).TextColor(u.TextMuted).SingleLine()
					if unresolved > 0 {
						ui.Box(c).Size(5, 5).Radius(3).Background(theme.StatusBlocked(u)).Shrink(0)
					} else {
						ui.Box(c).Size(0, 0)
					}
				})
			}
		})
		ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u)).Shrink(0)

		// 2. Selected artifact header: title, kind badge, version pills, copy/export ghost icons
		ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Shrink(0).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, art.Title).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
					TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(art.Title)
				ui.Row(c).Padding(1, 5).Radius(4).Background(theme.HostBadgeBg(u)).Shrink(0).Children(func() {
					ui.Text(c, strings.ToUpper(art.Kind)).Font(fonts.Family).
						FontSize(fonts.Scale(fonts.SizeBadge - 2)).FontWeight(600).
						TextColor(theme.HostBadgeFg(u)).SingleLine()
				})
				cpLbl := i18n.T("gotta.proto.copy")
				cpBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(cpLbl).Label(cpLbl)
				cpCol := u.TextMuted
				cpBg := ui.Transparent
				if cpBtn.Hovered() {
					cpBg = theme.PillHover(u)
					cpCol = u.Text
				}
				animHoverBg(cpBtn, "bg", cpBg).OnClick(func() {
					w.svc.WriteClipboard(activeContent)
					w.say(i18n.T("gotta.proto.copied"))
				}).Children(func() {
					ui.Icon(c, icons.Copy).Size(12, 12).TextColor(cpCol)
				})

				expLbl := i18n.T("gotta.artifact.export")
				expBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(expLbl).Label(expLbl)
				expCol := u.TextMuted
				expBg := ui.Transparent
				if expBtn.Hovered() {
					expBg = theme.PillHover(u)
					expCol = u.Text
				}
				animHoverBg(expBtn, "bg", expBg).OnClick(func() {
					if path, err := w.exportArtifactToFile(ap, art, activeVer, activeContent); err == nil {
						w.say(i18n.T("gotta.artifact.export") + ": " + filepath.Base(path))
					} else {
						w.say(err.Error())
					}
				}).Children(func() {
					ui.Icon(c, icons.FolderOpen).Size(12, 12).TextColor(expCol)
				})
			})

			// Version selector pills (v1..vN)
			if len(art.Versions) > 0 {
				ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, i18n.T("gotta.artifact.versions")+":").
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine().Shrink(0)
					for _, ver := range art.Versions {
						vNum := ver.Version
						isCur := vNum == activeVer
						vBg := theme.InputBg(u)
						vBd := theme.CardBorder(u)
						vFg := u.TextMuted
						if isCur {
							vBg = theme.PillActive(u)
							vBd = theme.PillActiveBorder(u)
							vFg = u.Accent
						}
						vb := ui.Row(c).Key(fmt.Sprintf("art-v:%s:%d", art.ID, vNum)).
							Height(20).Padding(0, 6).Radius(4).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						vbBg := theme.InputBg(u)
						vbBd := theme.CardBorder(u)
						if isCur {
							vbBg = ui.Transparent
							vbBd = ui.Transparent
						} else if vb.Hovered() {
							vbBg = theme.PillHover(u)
							vFg = u.Text
						}
						animHoverBg(vb, "bg", vbBg).Border(1, vbBd).OnClick(func() {
							ap.selectedArtifactVer = vNum
							w.changed()
						}).Children(func() {
							if isCur {
								ui.Box(c).Key("art-ver-plate").Absolute().Top(0).Bottom(0).Left(0).Right(0).
									Radius(4).Background(vBg).Border(1, vBd).PassThrough().ZIndex(-1).
									Transition(matchPlate(artifactVerMatchKey{}))
							} else {
								ui.Box(c).Size(0, 0)
							}
							ui.Text(c, fmt.Sprintf("v%d", vNum)).Font(fonts.Family).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
								TextColor(vFg).SingleLine()
						})
					}
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			if strings.TrimSpace(activeSummary) != "" {
				ui.Text(c, activeSummary).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).Wrap()
			} else {
				ui.Box(c).Size(0, 0)
			}
		})
		ui.Box(c).Height(1).FillWidth().Background(theme.ChromeDivider(u)).Shrink(0)

		// 3. Scrollable content preview + annotations + inline annotate form
		ui.Scroll(c).Grow(1).Shrink(1).MinHeight(0).FillWidth().ClipY().Children(func() {
			ui.Column(c).FillWidth().Padding(10, 10).Gap(10).Children(func() {
				// Content preview card
				ui.Column(c).FillWidth().Padding(10, 10).Gap(8).Radius(8).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
					Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
					renderArtifactPreview(c, u, ap, art, activeContent)
				})

				// Review Annotations list
				ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(8).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, "Annotations").FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.TextMuted).Grow(1).SingleLine()
						if len(art.Annotations) > 0 {
							ui.Row(c).Padding(0, 5).Radius(4).Background(theme.PillActive(u)).Shrink(0).Children(func() {
								ui.Text(c, fmt.Sprintf("%d", len(art.Annotations))).Font(fonts.Family).
									FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(u.Accent).SingleLine().
									ContentTransition(numericRollTransition())
							})
						} else {
							ui.Box(c).Size(0, 0)
						}
					})

					for _, ann := range art.Annotations {
						ann := ann
						ui.Column(c).Key("ann:"+ann.ID).FillWidth().Padding(6, 8).Gap(3).Radius(6).
							Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								if ann.Line > 0 {
									ui.Row(c).Padding(0, 5).Radius(4).Background(u.Accent.Alpha(0.12)).Shrink(0).Children(func() {
										ui.Text(c, fmt.Sprintf("L%d", ann.Line)).Font(fonts.Family).
											FontSize(fonts.Scale(fonts.SizeBadge - 2)).FontWeight(600).TextColor(u.Accent).SingleLine()
									})
								} else {
									ui.Box(c).Size(0, 0)
								}
								if ann.Quote != "" {
									ui.Text(c, "“"+singleLinePreview(ann.Quote, 36)+"”").
										FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).
										Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								} else {
									ui.Spacer(c)
								}
								if ann.Resolved {
									ui.Text(c, i18n.T("gotta.artifact.resolved")).
										FontSize(fonts.Scale(fonts.SizeBadge - 2)).FontWeight(600).
										TextColor(theme.StatusDone(u)).SingleLine().Shrink(0)
								} else {
									resTip := i18n.T("gotta.artifact.resolved")
									rb := ui.Row(c).Size(20, 20).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
										Cursor(ui.CursorPointer).Shrink(0).Tooltip(resTip).Label(resTip)
									if rb.Hovered() {
										rb = rb.Background(theme.PillHover(u))
									}
									rb.OnClick(func() {
										ap.Sess.ResolveArtifactAnnotation(art.ID, ann.ID)
										w.changed()
									}).Children(func() {
										ui.Icon(c, icons.Check).Size(11, 11).TextColor(theme.StatusDone(u))
									})
								}
							})
							ui.Text(c, ann.Comment).FontSize(fonts.Scale(fonts.SizeCaption)).
								TextColor(u.Text).Wrap()
						})
					}

					// Inline Annotate Form
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						lnVal := ap.artifactAnnLine
						ui.TextInput(c, &lnVal).Width(54).Placeholder("Ln").
							FontSize(fonts.Scale(fonts.SizeBadge)).
							OnChange(func() { ap.artifactAnnLine = lnVal })
						qVal := ap.artifactAnnQuote
						ui.TextInput(c, &qVal).Grow(1).MinWidth(0).Placeholder("Quote (optional)").
							FontSize(fonts.Scale(fonts.SizeBadge)).
							OnChange(func() { ap.artifactAnnQuote = qVal })
					})
					cmtVal := ap.artifactAnnComment
					ui.TextInput(c, &cmtVal).FillWidth().
						Placeholder(i18n.T("gotta.artifact.annotate_placeholder")).
						FontSize(fonts.Scale(fonts.SizeCaption)).
						OnChange(func() { ap.artifactAnnComment = cmtVal })

					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						addBtn := ui.Row(c).Height(24).Padding(0, 10).Gap(4).Radius(5).
							Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if addBtn.Hovered() {
							addBtn = addBtn.Background(theme.PillHover(u))
						}
						addBtn.OnClick(func() {
							comment := strings.TrimSpace(ap.artifactAnnComment)
							if comment == "" {
								return
							}
							lineNum, _ := strconv.Atoi(strings.TrimSpace(ap.artifactAnnLine))
							if _, ok := ap.Sess.AddArtifactAnnotation(art.ID, lineNum, strings.TrimSpace(ap.artifactAnnQuote), comment); ok {
								ap.artifactAnnLine = ""
								ap.artifactAnnQuote = ""
								ap.artifactAnnComment = ""
								w.changed()
							}
						}).Children(func() {
							ui.Icon(c, icons.Plus).Size(11, 11).TextColor(u.Text)
							ui.Text(c, i18n.T("gotta.artifact.annotate")).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(u.Text).SingleLine()
						})

						ui.Spacer(c)

						// 1-click "Send feedback to chat"
						fbBtn := ui.Row(c).Height(24).Padding(0, 10).Gap(4).Radius(5).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
							Tooltip(i18n.T("gotta.artifact.send_feedback")).Label(i18n.T("gotta.artifact.send_feedback"))
						fbBg := u.Accent
						if fbBtn.Hovered() {
							fbBg = u.Accent.Alpha(0.86)
						}
						animPressScale(animHoverBg(fbBtn, "bg", fbBg), "sc", true).OnClick(func() {
							w.sendArtifactFeedbackToChat(ap, art, activeVer)
						}).Children(func() {
							ui.Icon(c, icons.ArrowUp).Size(11, 11).TextColor(u.AccentText)
							ui.Text(c, i18n.T("gotta.artifact.send_feedback")).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
								TextColor(u.AccentText).SingleLine()
						})
					})
				})
			})
		})
	})
}

func resolveArtifactVersion(art agentproto.Artifact, requested int) (ver int, content, summary string) {
	if requested > 0 {
		for _, v := range art.Versions {
			if v.Version == requested {
				return v.Version, v.Content, v.Summary
			}
		}
	}
	ver = art.Version
	if ver <= 0 {
		ver = 1
	}
	return ver, art.Content, art.Summary
}

func countUnresolvedAnnotations(anns []agentproto.ArtifactAnnotation) int {
	n := 0
	for _, a := range anns {
		if !a.Resolved {
			n++
		}
	}
	return n
}

func artifactKindIcon(kind string) *ui.SVG {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case agentproto.ArtifactSVG, agentproto.ArtifactDiagram:
		return icons.Sparkles
	case agentproto.ArtifactHTML:
		return icons.Globe
	case agentproto.ArtifactCode:
		return icons.Terminal
	default:
		return icons.File
	}
}

func renderArtifactPreview(c *ui.Context, u *ui.Theme, ap *AgentSessionPane, art agentproto.Artifact, content string) {
	cb := ap.mdCallbacks()
	switch strings.ToLower(strings.TrimSpace(art.Kind)) {
	case agentproto.ArtifactMarkdown:
		renderMarkdown(c, u, content, ap.imgCache, cb)
	case agentproto.ArtifactSVG:
		b64 := base64.StdEncoding.EncodeToString([]byte(content))
		renderImageBlock(c, u, ap.imgCache, cb, agentproto.ImageBlock{
			Alt:        art.Title,
			MIMEType:   "image/svg+xml",
			DataBase64: b64,
		})
	case agentproto.ArtifactDiagram:
		if !renderDiagramBlock(c, u, content) {
			renderHighlightedCode(c, u, content, art.Lang)
		}
	case agentproto.ArtifactHTML:
		lang := art.Lang
		if lang == "" {
			lang = "html"
		}
		renderHighlightedCode(c, u, content, lang)
	default:
		renderHighlightedCode(c, u, content, art.Lang)
	}
}

func formatArtifactFeedback(art agentproto.Artifact, ver int, draftComment string) string {
	var lines []string
	lines = append(lines, fmt.Sprintf("[Artifact Review: %s (v%d)]", art.Title, ver))
	added := 0
	for _, ann := range art.Annotations {
		if ann.Resolved {
			continue
		}
		var prefix []string
		if ann.Line > 0 {
			prefix = append(prefix, fmt.Sprintf("L%d", ann.Line))
		}
		if strings.TrimSpace(ann.Quote) != "" {
			prefix = append(prefix, fmt.Sprintf("%q", strings.TrimSpace(ann.Quote)))
		}
		if len(prefix) > 0 {
			lines = append(lines, fmt.Sprintf("- %s: %s", strings.Join(prefix, " "), ann.Comment))
		} else {
			lines = append(lines, fmt.Sprintf("- %s", ann.Comment))
		}
		added++
	}
	if added == 0 && strings.TrimSpace(draftComment) != "" {
		lines = append(lines, "- "+strings.TrimSpace(draftComment))
		added++
	}
	if added == 0 {
		lines = append(lines, "- Please review and revise this artifact.")
	}
	return strings.Join(lines, "\n")
}

func (w *Workspace) sendArtifactFeedbackToChat(ap *AgentSessionPane, art agentproto.Artifact, ver int) {
	if ap == nil {
		return
	}
	note := formatArtifactFeedback(art, ver, ap.artifactAnnComment)
	if strings.TrimSpace(ap.Prompt) != "" {
		ap.Prompt = strings.TrimRight(ap.Prompt, "\n") + "\n\n" + note
	} else {
		ap.Prompt = note
	}
	ap.wantFocus = true
	ap.wantCaretEnd = true
	if w != nil {
		w.say(i18n.T("gotta.artifact.send_feedback"))
		w.changed()
	}
}

func (w *Workspace) exportArtifactToFile(ap *AgentSessionPane, art agentproto.Artifact, ver int, content string) (string, error) {
	ext := ".md"
	switch strings.ToLower(strings.TrimSpace(art.Kind)) {
	case agentproto.ArtifactHTML:
		ext = ".html"
	case agentproto.ArtifactSVG:
		ext = ".svg"
	case agentproto.ArtifactDiagram:
		ext = ".mmd"
	case agentproto.ArtifactCode:
		switch normalizeCodeLang(art.Lang) {
		case "go":
			ext = ".go"
		case "js":
			ext = ".js"
		case "python":
			ext = ".py"
		case "rust":
			ext = ".rs"
		case "sh":
			ext = ".sh"
		case "json":
			ext = ".json"
		case "yaml":
			ext = ".yaml"
		default:
			ext = ".txt"
		}
	}
	safeName := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, strings.TrimSpace(art.ID))
	if safeName == "" {
		safeName = "artifact"
	}
	dir := ""
	if ap != nil {
		dir = resolveLocalAgentCwd(ap.CWD())
	}
	if dir == "" {
		dir = os.TempDir()
	}
	outDir := filepath.Join(dir, ".gotta-artifacts")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		outDir = os.TempDir()
	}
	outPath := filepath.Join(outDir, fmt.Sprintf("%s-v%d%s", safeName, ver, ext))
	if err := os.WriteFile(outPath, []byte(content), 0o644); err != nil {
		return "", err
	}
	return outPath, nil
}
