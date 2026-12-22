package workspace

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"gotta/internal/artifacts"
	"gotta/internal/config"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// ArtifactsPane renders Gotta's versioned Artifacts library with Markdown,
// code, HTML, and diff preview, inline line annotations, feedback dispatch,
// and file export.
type ArtifactsPane struct {
	W             *Workspace
	activeID      string
	activeVersion int // 0 = latest
	filterProject bool
	annLine       string
	annBody       string
	mdCache       *mdImageCache
	scroll        ui.ScrollState
	previewScroll ui.ScrollState
	bannerErr     string
	bannerOK      string
}

func newArtifactsPane(w *Workspace) *ArtifactsPane {
	return &ArtifactsPane{
		W:       w,
		mdCache: newMDImageCache(),
	}
}

func (a *ArtifactsPane) Title() string { return i18n.T("gotta.artifact.title") }
func (a *ArtifactsPane) CWD() string   { return "" }
func (a *ArtifactsPane) Close()        {}
func (a *ArtifactsPane) Exited() bool  { return false }
func (a *ArtifactsPane) OnExit(func()) {}

// OpenArtifactsDemo seeds a rich versioned Markdown+Diff artifact with 2 versions
// and 1 annotation and opens ArtifactsPane (scene hook).
func (w *Workspace) OpenArtifactsDemo() {
	cwd := w.FocusedCWD()
	if cwd == "" {
		cwd = "."
	}
	st := w.Artifacts()
	v1 := "# Session Reconnect Plan\n\nInitial design for bounded backoff reconnect on daemon event streams.\n\n- Retry intervals: 1.5s, 4s, 10s\n- Reset backoff once connected"
	v2 := "# Session Reconnect Plan (v2)\n\nUpdated with monotonic **epoch/revision fencing** so stale snapshots never overwrite newer state.\n\n## Changes\n\n- [x] Bounded backoff: `1.5s`, `4s`, `10s`\n- [x] Epoch + revision check via `IsNewerThan`\n- [ ] Verify under packet drop simulation\n\n```diff\n--- a/internal/workspace/daemon_state.go\n+++ b/internal/workspace/daemon_state.go\n@@ -112,3 +112,7 @@\n func (w *Workspace) applyPaneInfo(p daemon.PaneInfo) {\n+    if !p.IsNewerThan(prev) {\n+        return\n+    }\n     prev = p\n }\n```\n"
	st.Upsert("Session Reconnect Plan", artifacts.KindMarkdown, "markdown", "demo-acp-01", cwd, v1, "Initial backoff draft")
	art := st.Upsert("Session Reconnect Plan", artifacts.KindMarkdown, "markdown", "demo-acp-01", cwd, v2, "Added epoch/revision fencing + diff")
	if len(art.Annotations) == 0 {
		_, _ = st.AddAnnotation(art.ID, 12, "Verify under packet drop simulation", "Add a deterministic unit test covering out-of-order revision updates.")
	}
	w.OpenArtifactsPage()
	if at := w.ActiveTab(); at != nil && at.Focused != nil {
		if ap, ok := at.Focused.Leaf.(*ArtifactsPane); ok {
			ap.activeID = art.ID
			ap.activeVersion = 0
		}
	}
	w.changed()
}

func (a *ArtifactsPane) setErr(msg string) {
	a.bannerErr = strings.TrimSpace(msg)
	a.bannerOK = ""
	if a.W != nil {
		a.W.changed()
	}
}

func (a *ArtifactsPane) setOK(msg string) {
	a.bannerOK = strings.TrimSpace(msg)
	a.bannerErr = ""
	if a.W != nil {
		a.W.changed()
	}
}

func (a *ArtifactsPane) clearBanners() {
	a.bannerErr = ""
	a.bannerOK = ""
	if a.W != nil {
		a.W.changed()
	}
}

func (a *ArtifactsPane) currentArtifact(list []artifacts.Artifact) *artifacts.Artifact {
	if len(list) == 0 {
		return nil
	}
	for i := range list {
		if list[i].ID == a.activeID {
			return &list[i]
		}
	}
	a.activeID = list[0].ID
	a.activeVersion = 0
	return &list[0]
}

func selectedVersion(art artifacts.Artifact, num int) artifacts.Version {
	if len(art.Versions) == 0 {
		return artifacts.Version{}
	}
	if num > 0 {
		for _, v := range art.Versions {
			if v.Num == num {
				return v
			}
		}
	}
	return art.Versions[len(art.Versions)-1]
}

func artifactExt(art artifacts.Artifact) string {
	switch art.Kind {
	case artifacts.KindHTML:
		return ".html"
	case artifacts.KindDiff:
		return ".diff"
	case artifacts.KindCode:
		switch strings.ToLower(art.Language) {
		case "go":
			return ".go"
		case "ts", "typescript":
			return ".ts"
		case "js", "javascript":
			return ".js"
		case "py", "python":
			return ".py"
		case "json":
			return ".json"
		default:
			return ".txt"
		}
	default:
		return ".md"
	}
}

func sanitizeFileSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "artifact"
	}
	return out
}

func (a *ArtifactsPane) addAnnotation(artID string) {
	body := strings.TrimSpace(a.annBody)
	if body == "" {
		return
	}
	line := 0
	if s := strings.TrimSpace(a.annLine); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			line = n
		}
	}
	if _, err := a.W.Artifacts().AddAnnotation(artID, line, "", body); err != nil {
		a.setErr(err.Error())
		return
	}
	a.annLine = ""
	a.annBody = ""
	a.clearBanners()
}

func (a *ArtifactsPane) resolveAnnotation(artID, annID string) {
	if err := a.W.Artifacts().ResolveAnnotation(artID, annID); err != nil {
		a.setErr(err.Error())
		return
	}
	a.W.changed()
}

func (a *ArtifactsPane) exportArtifact(art artifacts.Artifact) {
	w := a.W
	st := w.Artifacts()
	ver := selectedVersion(art, a.activeVersion)
	fname := fmt.Sprintf("%s-v%d%s", sanitizeFileSlug(art.Title), ver.Num, artifactExt(art))
	baseDir := art.ProjectDir
	if baseDir == "" {
		if d, err := config.Dir(); err == nil {
			baseDir = d
		}
	}
	dst := filepath.Join(baseDir, ".gotta-exports", fname)
	go func() {
		err := st.ExportVersionToFile(art.ID, ver.Num, dst)
		w.post(func() {
			if err != nil {
				a.setErr(err.Error())
				return
			}
			a.setOK(dst)
		})
	}()
}

func (a *ArtifactsPane) renderBanner(c *ui.Context, u *ui.Theme) {
	if a.bannerErr == "" && a.bannerOK == "" {
		ui.Box(c).Size(0, 0)
		return
	}
	isErr := a.bannerErr != ""
	txt := a.bannerOK
	bg := theme.DiffAddBg(u)
	fg := theme.DiffAddFg(u)
	if isErr {
		txt = a.bannerErr
		bg = theme.RiskDestructiveBg(u)
		fg = theme.RiskDestructiveFg(u)
	}
	ui.Row(c).FillWidth().Padding(8, 12).Gap(8).Radius(8).
		Background(bg).Border(1, fg.Alpha(0.35)).AlignItems(ui.Center).Children(func() {
		ui.Text(c, txt).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(fg).Grow(1).MinWidth(0).Wrap()
		xBtn := ui.Row(c).Size(20, 20).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Shrink(0)
		xBtn.OnClick(func() { a.clearBanners() }).Children(func() {
			ui.Icon(c, icons.Close).Size(11, 11).TextColor(fg)
		})
	})
}

func renderCodePreview(c *ui.Context, u *ui.Theme, content string) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	ui.Column(c).FillWidth().Gap(1).Children(func() {
		for i, line := range lines {
			ui.Row(c).FillWidth().Gap(10).Padding(1, 8).Children(func() {
				ui.Text(c, fmt.Sprintf("%3d", i+1)).Font(fonts.Family).
					FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).Shrink(0)
				ui.Text(c, line).Font(fonts.Family).
					FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Text).SingleLine()
			})
		}
	})
}

// View renders the versioned Artifacts page.
func (a *ArtifactsPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	st := a.W.Artifacts()
	projFilter := ""
	if a.filterProject {
		projFilter = a.W.FocusedCWD()
	}
	list := st.List(projFilter)
	cur := a.currentArtifact(list)

	return ui.Scroll(c).TrackScroll(&a.scroll).Fill().Background(theme.PaneCardBg(u)).Children(func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(980).Padding(22, 28, 30, 28).Gap(16).Children(func() {
				// Header + project filter toggle
				ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Text(c, i18n.T("gotta.artifact.title")).FontSize(fonts.Scale(fonts.SizeTitle)).
							FontWeight(600).TextColor(u.Text).SingleLine()
						ui.Text(c, i18n.T("gotta.artifact.subtitle")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted).Wrap()
					})
					if a.W.FocusedCWD() != "" {
						bg := theme.InputBg(u)
						bd := theme.CardBorder(u)
						fg := u.TextMuted
						if a.filterProject {
							bg = theme.PillActive(u)
							bd = theme.PillActiveBorder(u)
							fg = u.Text
						}
						fBtn := ui.Row(c).Height(28).Padding(0, 10).Gap(5).Radius(7).
							Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						fBtn.OnClick(func() {
							a.filterProject = !a.filterProject
							a.W.changed()
						}).Children(func() {
							ui.Icon(c, icons.Filter).Size(12, 12).TextColor(fg)
							ui.Text(c, filepath.Base(a.W.FocusedCWD())).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(fg).MaxWidth(140).SingleLine().Ellipsis("…")
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
				})

				a.renderBanner(c, u)

				if len(list) == 0 {
					ui.Column(c).FillWidth().Padding(22, 20).Gap(10).Radius(10).
						Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
						ui.Text(c, i18n.T("gotta.artifact.empty")).FontSize(fonts.Scale(fonts.SizeItem)).
							TextColor(u.TextMuted).Wrap()
					})
					return
				}

				// Artifact selector strip
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					for i := range list {
						art := list[i]
						active := cur != nil && cur.ID == art.ID
						bg := theme.InputBg(u)
						bd := theme.CardBorder(u)
						fg := u.TextMuted
						if active {
							bg = theme.PillActive(u)
							bd = theme.PillActiveBorder(u)
							fg = u.Text
						}
						pill := ui.Row(c).Key("art:"+art.ID).Height(28).Padding(0, 10).Gap(6).Radius(7).
							Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						pill.OnClick(func() {
							a.activeID = art.ID
							a.activeVersion = 0
							a.clearBanners()
						}).Children(func() {
							ui.Text(c, art.Title).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
								TextColor(fg).MaxWidth(180).SingleLine().Ellipsis("…")
							if un := art.UnresolvedCount(); un > 0 {
								ui.Row(c).Padding(1, 5).Radius(6).Background(theme.StatusBlocked(u).Alpha(0.18)).Children(func() {
									ui.Text(c, fmt.Sprintf("%d", un)).FontSize(fonts.Scale(fonts.SizeBadge)).
										FontWeight(600).TextColor(theme.StatusBlocked(u)).SingleLine()
								})
							}
						})
					}
				})

				if cur == nil {
					return
				}
				ver := selectedVersion(*cur, a.activeVersion)

				// Metadata + Version picker + Export / Send Feedback bar
				ui.Row(c).FillWidth().Padding(10, 14).Gap(8).Radius(10).
					Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Padding(2, 7).Radius(5).Background(theme.BadgeTeal(u).Alpha(0.14)).Shrink(0).Children(func() {
						ui.Text(c, strings.ToUpper(cur.Kind)).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(theme.BadgeTeal(u)).SingleLine()
					})
					ui.Text(c, i18n.T("gotta.artifact.versions")).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).SingleLine().Shrink(0)
					for _, v := range cur.Versions {
						v := v
						isSel := v.Num == ver.Num
						bg := theme.InputBg(u)
						bd := theme.CardBorder(u)
						fg := u.TextMuted
						if isSel {
							bg = theme.PillActive(u)
							bd = theme.PillActiveBorder(u)
							fg = u.Text
						}
						vBtn := ui.Row(c).Key(fmt.Sprintf("ver:%s:%d", cur.ID, v.Num)).Height(24).Padding(0, 8).Radius(5).
							Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						vBtn.OnClick(func() {
							a.activeVersion = v.Num
							a.W.changed()
						}).Children(func() {
							ui.Text(c, fmt.Sprintf("v%d", v.Num)).Font(fonts.Family).
								FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(fg).SingleLine()
						})
					}
					ui.Spacer(c)
					expBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
						Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if expBtn.Hovered() {
						expBtn = expBtn.Background(theme.PillHover(u))
					}
					expBtn.OnClick(func() { a.exportArtifact(*cur) }).Children(func() {
						ui.Text(c, i18n.T("gotta.artifact.export")).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.Text).SingleLine()
					})
					if cur.UnresolvedCount() > 0 {
						fbBtn := ui.Row(c).Height(26).Padding(0, 11).Radius(6).
							Background(u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						fbBtn.OnClick(func() {
							prompt := st.FormatFeedbackPrompt(cur.ID)
							if prompt != "" {
								a.W.SendArtifactFeedback(prompt)
							}
						}).Children(func() {
							ui.Text(c, i18n.T("gotta.artifact.send_feedback")).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(600).TextColor(u.AccentText).SingleLine()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
				})

				// Version preview card
				ui.Column(c).FillWidth().Padding(16, 18).Gap(10).Radius(10).
					Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
					if ver.Summary != "" {
						ui.Text(c, ver.Summary).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted).Wrap()
						ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
					}
					switch cur.Kind {
					case artifacts.KindDiff:
						ui.ScrollHorizontal(c).TrackScroll(&a.previewScroll).FillWidth().Children(func() {
							renderDiffLines(c, u, ver.Content)
						})
					case artifacts.KindCode, artifacts.KindHTML:
						ui.ScrollHorizontal(c).TrackScroll(&a.previewScroll).FillWidth().Children(func() {
							renderCodePreview(c, u, ver.Content)
						})
					default:
						if a.mdCache == nil {
							a.mdCache = newMDImageCache()
						}
						renderMarkdown(c, u, ver.Content, a.mdCache, mdCallbacks{
							cwd: cur.ProjectDir,
							w:   a.W,
						})
					}
				})

				// Inline Annotations & Composer
				ui.Column(c).FillWidth().Padding(14, 16).Gap(10).Radius(10).
					Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
					ui.Text(c, fmt.Sprintf("%s (%d)", i18n.T("gotta.artifact.annotate"), len(cur.Annotations))).
						FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).SingleLine()
					for _, ann := range cur.Annotations {
						ann := ann
						fg := u.Text
						if ann.Resolved {
							fg = u.TextMuted
						}
						ui.Row(c).Key("ann:"+ann.ID).FillWidth().Padding(8, 10).Gap(8).Radius(7).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).AlignItems(ui.Start).Children(func() {
							if ann.Line > 0 {
								ui.Row(c).Padding(1, 6).Radius(4).Background(theme.BadgeTeal(u).Alpha(0.14)).Shrink(0).Children(func() {
									ui.Text(c, fmt.Sprintf("L%d", ann.Line)).Font(fonts.Family).
										FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.BadgeTeal(u)).SingleLine()
								})
							}
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								if ann.Quote != "" {
									ui.Text(c, ann.Quote).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
										TextColor(u.TextMuted).Wrap()
								}
								ui.Text(c, ann.Body).FontSize(fonts.Scale(fonts.SizeCaption)).
									TextColor(fg).Wrap()
							})
							if ann.Resolved {
								ui.Text(c, i18n.T("gotta.artifact.resolved")).FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(theme.StatusDone(u)).SingleLine().Shrink(0)
							} else {
								rBtn := ui.Row(c).Height(22).Padding(0, 8).Radius(5).
									Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
									AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
								rBtn.OnClick(func() { a.resolveAnnotation(cur.ID, ann.ID) }).Children(func() {
									ui.Text(c, i18n.T("gotta.artifact.resolved")).FontSize(fonts.Scale(fonts.SizeBadge)).
										TextColor(u.Text).SingleLine()
								})
							}
						})
					}
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c, &a.annLine).Width(64).Height(30).Font(fonts.Family).
							FontSize(fonts.Scale(fonts.SizeCaption)).Placeholder("#").
							Padding(0, 8).Radius(7).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
						ui.TextInput(c, &a.annBody).Grow(1).Height(30).FontSize(fonts.Scale(fonts.SizeCaption)).
							Placeholder(i18n.T("gotta.artifact.annotate_placeholder")).
							Padding(0, 8).Radius(7).Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
							OnSubmit(func() { a.addAnnotation(cur.ID) })
						addBtn := ui.Row(c).Height(30).Padding(0, 12).Radius(7).Background(u.Accent).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						addBtn.OnClick(func() { a.addAnnotation(cur.ID) }).Children(func() {
							ui.Text(c, i18n.T("gotta.artifact.annotate")).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(600).TextColor(u.AccentText).SingleLine()
						})
					})
				})
			})
		})
	})
}

// renderArtifactsDrawer renders the compact versioned Artifacts list inside
// the right Inspector Drawer (called by inspector.go).
func renderArtifactsDrawer(c *ui.Context, w *Workspace, u ui.Theme) {
	up := &u
	st := w.Artifacts()
	list := st.List("")
	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("%s (%d)", i18n.T("gotta.artifact.title"), len(list))).
					FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).Grow(1).SingleLine()
				fullBtn := ui.Row(c).Height(24).Padding(0, 8).Radius(6).
					Background(theme.InputBg(up)).Border(1, theme.CardBorder(up)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if fullBtn.Hovered() {
					fullBtn = fullBtn.Background(theme.PillHover(up))
				}
				fullBtn.OnClick(func() { w.OpenArtifactsPage() }).Children(func() {
					ui.Text(c, i18n.T("gotta.overview.jump")).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.Text).SingleLine()
				})
			})
			if len(list) == 0 {
				ui.Text(c, i18n.T("gotta.artifact.empty")).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.TextMuted).Wrap()
				return
			}
			for i := range list {
				art := list[i]
				latest := art.Latest()
				row := ui.Column(c).Key("drwart:"+art.ID).FillWidth().Padding(8, 10).Gap(4).Radius(8).
					Background(theme.ComposerBg(up)).Border(1, theme.CardBorder(up)).Cursor(ui.CursorPointer)
				if row.Hovered() {
					row = row.Background(theme.PillHover(up))
				}
				row.OnClick(func() {
					w.OpenArtifactsPage()
					if at := w.ActiveTab(); at != nil && at.Focused != nil {
						if ap, ok := at.Focused.Leaf.(*ArtifactsPane); ok {
							ap.activeID = art.ID
							ap.activeVersion = 0
						}
					}
					w.changed()
				}).Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, art.Title).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
							TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						ui.Text(c, fmt.Sprintf("v%d", latest.Num)).Font(fonts.Family).
							FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.BadgeTeal(up)).Shrink(0)
					})
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, strings.ToUpper(art.Kind)).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).SingleLine().Shrink(0)
						if un := art.UnresolvedCount(); un > 0 {
							ui.Text(c, fmt.Sprintf("%d", un)).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(600).TextColor(theme.StatusBlocked(up)).SingleLine().Shrink(0)
						}
						if latest.Summary != "" {
							ui.Text(c, stripInlineBackticks(latest.Summary)).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						}
					})
				})
			}
		})
	})
}

func renderDiffLines(c *ui.Context, u *ui.Theme, diff string) {
	lines := strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n")
	ui.Column(c).FillWidth().Gap(1).Children(func() {
		for _, line := range lines {
			bg := ui.Transparent
			fg := u.Text
			switch {
			case strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "diff ") || strings.HasPrefix(line, "index "):
				fg = u.TextMuted
			case strings.HasPrefix(line, "@@"):
				fg = theme.BadgeTeal(u)
				bg = theme.BadgeTeal(u).Alpha(0.08)
			case strings.HasPrefix(line, "+"):
				bg = theme.DiffAddBg(u)
				fg = theme.DiffAddFg(u)
			case strings.HasPrefix(line, "-"):
				bg = theme.DiffDelBg(u)
				fg = theme.DiffDelFg(u)
			}
			ui.Row(c).FillWidth().Padding(1, 8).Background(bg).Children(func() {
				ui.Text(c, line).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(fg).SingleLine()
			})
		}
	})
}
