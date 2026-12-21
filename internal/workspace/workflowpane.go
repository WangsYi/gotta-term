package workspace

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
	"gotta/internal/workflow"
)

// WorkflowPane renders Gotta's DAG workflow & routine runner with visual
// stage-card pipeline canvas, template gallery, human gate controls, schedule
// summary, and run history.
type WorkflowPane struct {
	W            *Workspace
	activeWFID   string
	activeRunID  string
	showTpls     bool
	scroll       ui.ScrollState
	canvasScroll ui.ScrollState
	bannerErr    string
	bannerOK     string
}

func newWorkflowPane(w *Workspace) *WorkflowPane {
	return &WorkflowPane{W: w}
}

func (p *WorkflowPane) Title() string { return i18n.T("gotta.workflow.title") }
func (p *WorkflowPane) CWD() string   { return "" }
func (p *WorkflowPane) Close()        {}
func (p *WorkflowPane) Exited() bool  { return false }
func (p *WorkflowPane) OnExit(func()) {}

// OpenWorkflowDemo seeds demo workflows & a paused-at-gate run and opens WorkflowPane.
func (w *Workspace) OpenWorkflowDemo() {
	cwd := w.FocusedCWD()
	if cwd == "" {
		cwd = "."
	}
	w.Workflows().SeedDemo(cwd)
	w.OpenWorkflowsPage()
	w.changed()
}

func (p *WorkflowPane) setErr(msg string) {
	p.bannerErr = strings.TrimSpace(msg)
	p.bannerOK = ""
	if p.W != nil {
		p.W.changed()
	}
}

func (p *WorkflowPane) clearBanners() {
	p.bannerErr = ""
	p.bannerOK = ""
	if p.W != nil {
		p.W.changed()
	}
}

func (p *WorkflowPane) currentWorkflow(wfs []workflow.Workflow) *workflow.Workflow {
	if len(wfs) == 0 {
		return nil
	}
	for i := range wfs {
		if wfs[i].ID == p.activeWFID {
			return &wfs[i]
		}
	}
	p.activeWFID = wfs[0].ID
	return &wfs[0]
}

func (p *WorkflowPane) currentRun(runs []workflow.Run) *workflow.Run {
	if len(runs) == 0 {
		return nil
	}
	for i := range runs {
		if runs[i].ID == p.activeRunID {
			return &runs[i]
		}
	}
	p.activeRunID = runs[0].ID
	return &runs[0]
}

func (p *WorkflowPane) createFromTemplate(tplID string) {
	mgr := p.W.Workflows()
	cwd := p.W.FocusedCWD()
	wf, err := mgr.CreateFromTemplate(tplID, cwd)
	if err != nil {
		p.setErr(err.Error())
		return
	}
	p.activeWFID = wf.ID
	p.activeRunID = ""
	p.showTpls = false
	p.clearBanners()
}

func (p *WorkflowPane) startRun(wfID string) {
	mgr := p.W.Workflows()
	w := p.W
	go func() {
		run, err := mgr.StartRun(wfID)
		w.post(func() {
			if err != nil {
				p.setErr(err.Error())
				return
			}
			p.activeRunID = run.ID
			p.clearBanners()
		})
	}()
}

func (p *WorkflowPane) cancelRun(runID string) {
	mgr := p.W.Workflows()
	w := p.W
	go func() {
		err := mgr.CancelRun(runID)
		w.post(func() {
			if err != nil {
				p.setErr(err.Error())
				return
			}
			w.changed()
		})
	}()
}

func (p *WorkflowPane) approveGate(runID, nodeID string) {
	mgr := p.W.Workflows()
	w := p.W
	go func() {
		err := mgr.ApproveGate(runID, nodeID)
		w.post(func() {
			if err != nil {
				p.setErr(err.Error())
				return
			}
			w.changed()
		})
	}()
}

func (p *WorkflowPane) rejectGate(runID, nodeID string) {
	mgr := p.W.Workflows()
	w := p.W
	go func() {
		err := mgr.RejectGate(runID, nodeID, "rejected by user")
		w.post(func() {
			if err != nil {
				p.setErr(err.Error())
				return
			}
			w.changed()
		})
	}()
}

// workflowLayers groups DAG nodes into left-to-right topological columns.
func workflowLayers(nodes []workflow.Node) [][]workflow.Node {
	if len(nodes) == 0 {
		return nil
	}
	byID := make(map[string]workflow.Node, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	memo := make(map[string]int, len(nodes))
	visiting := make(map[string]bool, len(nodes))
	var depth func(id string) int
	depth = func(id string) int {
		if d, ok := memo[id]; ok {
			return d
		}
		if visiting[id] {
			return 0
		}
		visiting[id] = true
		n, ok := byID[id]
		maxD := 0
		if ok {
			for _, dep := range n.DependsOn {
				if d := depth(dep) + 1; d > maxD {
					maxD = d
				}
			}
		}
		delete(visiting, id)
		memo[id] = maxD
		return maxD
	}
	maxLayer := 0
	for _, n := range nodes {
		if d := depth(n.ID); d > maxLayer {
			maxLayer = d
		}
	}
	layers := make([][]workflow.Node, maxLayer+1)
	for _, n := range nodes {
		d := memo[n.ID]
		layers[d] = append(layers[d], n)
	}
	return layers
}

func wfStatusKey(st string) string {
	switch st {
	case workflow.RunRunning:
		return "working"
	case workflow.RunWaitingGate:
		return "blocked"
	case workflow.RunCompleted:
		return "done"
	case workflow.RunFailed, workflow.NodeRejected:
		return "error"
	default:
		return "idle"
	}
}

func wfNodeKindAccent(u *ui.Theme, kind string) ui.Color {
	switch kind {
	case workflow.NodeAgent:
		return u.Accent
	case workflow.NodeGate:
		return theme.StatusBlocked(u)
	default:
		return theme.BadgeTeal(u)
	}
}

func wfNodeKindIcon(kind string) *ui.SVG {
	switch kind {
	case workflow.NodeAgent:
		return icons.Brain
	case workflow.NodeGate:
		return icons.Lock
	default:
		return icons.Terminal
	}
}

func (p *WorkflowPane) renderBanner(c *ui.Context, u *ui.Theme) {
	if p.bannerErr == "" && p.bannerOK == "" {
		ui.Box(c).Size(0, 0)
		return
	}
	isErr := p.bannerErr != ""
	txt := p.bannerOK
	bg := theme.DiffAddBg(u)
	fg := theme.DiffAddFg(u)
	if isErr {
		txt = p.bannerErr
		bg = theme.RiskDestructiveBg(u)
		fg = theme.RiskDestructiveFg(u)
	}
	ui.Row(c).FillWidth().Padding(8, 12).Gap(8).Radius(8).
		Background(bg).Border(1, fg.Alpha(0.35)).AlignItems(ui.Center).Children(func() {
		ui.Text(c, txt).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(fg).Grow(1).MinWidth(0).Wrap()
		xBtn := ui.Row(c).Size(20, 20).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Shrink(0)
		xBtn.OnClick(func() { p.clearBanners() }).Children(func() {
			ui.Icon(c, icons.Close).Size(11, 11).TextColor(fg)
		})
	})
}

// View renders the Workflows management & visual pipeline canvas.
func (p *WorkflowPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	mgr := p.W.Workflows()
	wfs := mgr.ListWorkflows()
	cur := p.currentWorkflow(wfs)
	var runs []workflow.Run
	var curRun *workflow.Run
	if cur != nil {
		runs = mgr.ListRuns(cur.ID)
		curRun = p.currentRun(runs)
	}
	tpls := mgr.Templates()

	return ui.Scroll(c).TrackScroll(&p.scroll).Fill().Background(theme.PaneCardBg(u)).Children(func() {
		ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(1040).Padding(20, 20, 28, 20).Gap(16).Children(func() {
				// Top header + outer padding tuned so 4-stage pipelines fit cleanly at 1280 DIP with sidebars open.
				ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Text(c, i18n.T("gotta.workflow.title")).FontSize(fonts.Scale(fonts.SizeTitle)).
							FontWeight(600).TextColor(u.Text).SingleLine()
						ui.Text(c, i18n.T("gotta.workflow.subtitle")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted).Wrap()
					})
					newBtn := ui.Row(c).Height(30).Padding(0, 12).Gap(6).Radius(7).
						Background(u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					newBtn.OnClick(func() {
						p.showTpls = !p.showTpls
						p.W.changed()
					}).Children(func() {
						ui.Icon(c, icons.Plus).Size(13, 13).TextColor(u.AccentText)
						ui.Text(c, i18n.T("gotta.workflow.new")).FontSize(fonts.Scale(fonts.SizeCaption)).
							FontWeight(600).TextColor(u.AccentText).SingleLine()
					})
				})

				p.renderBanner(c, u)

				// Empty state or expanded template gallery
				if len(wfs) == 0 {
					ui.Column(c).FillWidth().Padding(18, 20).Gap(14).Radius(10).
						Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
						ui.Text(c, i18n.T("gotta.workflow.empty")).FontSize(fonts.Scale(fonts.SizeItem)).
							TextColor(u.TextMuted).Wrap()
						p.renderTemplates(c, u, tpls)
					})
					return
				}

				if p.showTpls {
					ui.Column(c).FillWidth().Padding(14, 16).Gap(10).Radius(10).
						Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
							ui.Text(c, i18n.T("gotta.workflow.templates")).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(600).TextColor(u.TextMuted).Grow(1).SingleLine()
							xBtn := ui.Row(c).Size(20, 20).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
								Cursor(ui.CursorPointer)
							xBtn.OnClick(func() {
								p.showTpls = false
								p.W.changed()
							}).Children(func() {
								ui.Icon(c, icons.Close).Size(11, 11).TextColor(u.TextMuted)
							})
						})
						p.renderTemplates(c, u, tpls)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}

				// Workflow switcher pills
				if len(wfs) > 1 {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						for i := range wfs {
							wf := wfs[i]
							active := cur != nil && cur.ID == wf.ID
							bg := theme.InputBg(u)
							bd := theme.CardBorder(u)
							fg := u.TextMuted
							if active {
								bg = theme.PillActive(u)
								bd = theme.PillActiveBorder(u)
								fg = u.Text
							}
							pill := ui.Row(c).Key("wf:"+wf.ID).Height(26).Padding(0, 10).Radius(6).
								Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							pill.OnClick(func() {
								p.activeWFID = wf.ID
								p.activeRunID = ""
								p.clearBanners()
							}).Children(func() {
								ui.Text(c, wf.Name).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
									TextColor(fg).MaxWidth(180).SingleLine().Ellipsis("…")
							})
						}
					})
				} else {
					ui.Box(c).Size(0, 0)
				}

				if cur == nil {
					return
				}

				// Active Workflow Summary & Run / Cancel Bar
				ui.Row(c).FillWidth().Padding(12, 16).Gap(12).Radius(10).
					Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						ui.Text(c, cur.Name).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).
							TextColor(u.Text).SingleLine().Ellipsis("…")
						if cur.Description != "" {
							ui.Text(c, cur.Description).FontSize(fonts.Scale(fonts.SizeCaption)).
								TextColor(u.TextMuted).Wrap()
						}
					})
					if curRun != nil && (curRun.Status == workflow.RunRunning || curRun.Status == workflow.RunWaitingGate) {
						cBtn := ui.Row(c).Height(28).Padding(0, 11).Radius(7).
							Background(theme.RiskDestructiveBg(u)).Border(1, theme.StatusError(u).Alpha(0.4)).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						cBtn.OnClick(func() { p.cancelRun(curRun.ID) }).Children(func() {
							ui.Text(c, i18n.T("gotta.swarm.cancel")).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(600).TextColor(theme.RiskDestructiveFg(u)).SingleLine()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
					runBtn := ui.Row(c).Height(28).Padding(0, 14).Gap(5).Radius(7).
						Background(u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					runBtn.OnClick(func() { p.startRun(cur.ID) }).Children(func() {
						ui.Text(c, i18n.T("gotta.workflow.run")).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.AccentText).SingleLine()
					})
				})

				// Inline Human Gate Approve / Reject Bar
				if curRun != nil {
					for _, n := range cur.Nodes {
						st := curRun.NodeStates[n.ID]
						if st.Status != workflow.NodeWaitingGate {
							continue
						}
						node := n
						ui.Row(c).Key("gate:"+node.ID).FillWidth().Padding(10, 14).Gap(10).Radius(9).
							Background(theme.RiskCautionBg(u)).Border(1, theme.RiskCautionFg(u).Alpha(0.4)).
							AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icons.Lock).Size(14, 14).TextColor(theme.RiskCautionFg(u)).Shrink(0)
							ui.Text(c, node.Title).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
								TextColor(theme.RiskCautionFg(u)).Grow(1).MinWidth(0).Wrap()
							rejBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
								Background(theme.RiskDestructiveBg(u)).Border(1, theme.StatusError(u).Alpha(0.4)).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							rejBtn.OnClick(func() { p.rejectGate(curRun.ID, node.ID) }).Children(func() {
								ui.Text(c, i18n.T("gotta.workflow.gate_reject")).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(600).TextColor(theme.RiskDestructiveFg(u)).SingleLine()
							})
							appBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
								Background(theme.StatusDone(u)).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							appBtn.OnClick(func() { p.approveGate(curRun.ID, node.ID) }).Children(func() {
								ui.Text(c, i18n.T("gotta.workflow.gate_approve")).FontSize(fonts.Scale(fonts.SizeBadge)).
									FontWeight(600).TextColor(u.AccentText).SingleLine()
							})
						})
					}
				}

				// Visual Pipeline Canvas (uses theme.Diagram* for Light & Dark fidelity)
				p.renderPipelineCanvas(c, u, *cur, curRun)

				// Schedule summary card
				if cur.Schedule != nil && strings.TrimSpace(cur.Schedule.CronExpr) != "" {
					p.renderScheduleCard(c, u, *cur.Schedule)
				} else {
					ui.Box(c).Size(0, 0)
				}

				// Run History list
				p.renderRunHistory(c, u, runs, curRun)
			})
		})
	})
}

func (p *WorkflowPane) renderPipelineCanvas(c *ui.Context, u *ui.Theme, wf workflow.Workflow, run *workflow.Run) {
	layers := workflowLayers(wf.Nodes)
	// Compact card width lets a 4-stage DAG fit inside ~680 DIP without clipping;
	// wider DAGs (5+ stages) remain smoothly scrollable horizontally.
	cardW := float32(140)
	if len(layers) <= 2 {
		cardW = 200
	} else if len(layers) == 3 {
		cardW = 168
	}
	ui.Column(c).FillWidth().Padding(12, 12).Radius(10).
		Background(theme.DiagramBg(u)).Border(1, theme.DiagramBorder(u)).Clip().Children(func() {
		ui.ScrollHorizontal(c).TrackScroll(&p.canvasScroll).FillWidth().Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Padding(4, 2, 6, 2).Children(func() {
				for li, layer := range layers {
					if li > 0 {
						// Flow connector arrow between pipeline stages.
						ui.Row(c).Gap(0).AlignItems(ui.Center).Shrink(0).Children(func() {
							ui.Box(c).Width(10).Height(2).Background(theme.DiagramLine(u))
							ui.Icon(c, icons.ChevEnd).Size(10, 10).TextColor(theme.DiagramLine(u))
						})
					}
					ui.Column(c).Key(fmt.Sprintf("layer:%d", li)).Gap(8).Shrink(0).Children(func() {
						for _, node := range layer {
							p.renderStageCard(c, u, node, run, cardW)
						}
					})
				}
			})
		})
	})
}

func (p *WorkflowPane) renderStageCard(c *ui.Context, u *ui.Theme, node workflow.Node, run *workflow.Run, width float32) {
	accent := wfNodeKindAccent(u, node.Kind)
	st := ""
	detail := node.Command
	if node.Kind == workflow.NodeAgent {
		detail = node.Prompt
	}
	if run != nil {
		if ns, ok := run.NodeStates[node.ID]; ok {
			st = ns.Status
			if ns.Error != "" {
				detail = ns.Error
			} else if ns.Output != "" {
				detail = ns.Output
			}
		}
	}
	if r := []rune(detail); len(r) > 160 {
		detail = string(r[:159]) + "…"
	}
	bd := theme.DiagramNodeBorder(u)
	if st == workflow.NodeWaitingGate {
		bd = theme.StatusBlocked(u)
	} else if st == workflow.NodeRunning {
		bd = u.Accent
	} else if st == workflow.NodeFailed || st == workflow.NodeRejected {
		bd = theme.StatusError(u)
	}
	ui.Column(c).Key("wfnode:"+node.ID).Width(width).Padding(9, 10).Gap(5).Radius(9).
		Background(theme.DiagramNodeBg(u)).Border(1, bd).Clip().Children(func() {
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, wfNodeKindIcon(node.Kind)).Size(11, 11).TextColor(accent).Shrink(0)
			ui.Text(c, strings.ToUpper(node.Kind)).FontSize(fonts.Scale(fonts.SizeBadge)).
				FontWeight(600).TextColor(accent).SingleLine().Shrink(0)
			if node.AgentID != "" {
				ui.Text(c, node.AgentID).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(theme.DiagramSubtext(u)).SingleLine().Ellipsis("…").MinWidth(0)
			}
			ui.Spacer(c)
			if st != "" {
				renderStatusDot(c, u, wfStatusKey(st))
			}
		})
		ui.Text(c, node.Title).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
			TextColor(theme.DiagramText(u)).Wrap()
		if strings.TrimSpace(detail) != "" {
			ui.Text(c, stripInlineBackticks(detail)).Font(fonts.Family).
				FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.DiagramSubtext(u)).
				FillWidth().MinWidth(0).Wrap()
		}
	})
}

func (p *WorkflowPane) renderScheduleCard(c *ui.Context, u *ui.Theme, sc workflow.Schedule) {
	tz := sc.Timezone
	if tz == "" {
		tz = "UTC"
	}
	nextStr := "—"
	if t, err := sc.NextRun(time.Now()); err == nil && !t.IsZero() {
		nextStr = t.Format("2006-01-02 15:04")
	}
	ui.Row(c).FillWidth().Padding(10, 14).Gap(10).Radius(9).
		Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icons.History).Size(13, 13).TextColor(u.Accent).Shrink(0)
		ui.Text(c, i18n.T("gotta.workflow.schedule")).FontSize(fonts.Scale(fonts.SizeBadge)).
			FontWeight(600).TextColor(u.TextMuted).SingleLine().Shrink(0)
		ui.Text(c, sc.CronExpr).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
			FontWeight(600).TextColor(u.Text).SingleLine().Shrink(0)
		ui.Text(c, tz).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Shrink(0)
		ui.Spacer(c)
		ui.Text(c, nextStr).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
			TextColor(theme.BadgeTeal(u)).SingleLine().Shrink(0)
	})
}

func (p *WorkflowPane) renderRunHistory(c *ui.Context, u *ui.Theme, runs []workflow.Run, curRun *workflow.Run) {
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Text(c, fmt.Sprintf("%s (%d)", i18n.T("gotta.workflow.history"), len(runs))).
			FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).SingleLine()
		if len(runs) == 0 {
			ui.Text(c, "—").FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			return
		}
		for i := range runs {
			r := runs[i]
			active := curRun != nil && curRun.ID == r.ID
			bg := theme.ComposerBg(u)
			bd := theme.CardBorder(u)
			if active {
				bg = theme.PillActive(u)
				bd = theme.PillActiveBorder(u)
			}
			row := ui.Row(c).Key("wfrun:"+r.ID).FillWidth().Padding(8, 12).Gap(8).Radius(8).
				Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			row.OnClick(func() {
				p.activeRunID = r.ID
				p.W.changed()
			}).Children(func() {
				renderStatusDot(c, u, wfStatusKey(r.Status))
				ui.Text(c, r.ID).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.Text).SingleLine().Shrink(0)
				ui.Text(c, agentStateLabel(wfStatusKey(r.Status))).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).SingleLine().Shrink(0)
				ui.Spacer(c)
				ui.Text(c, r.StartedAt.Format("2006-01-02 15:04:05")).Font(fonts.Family).
					FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Shrink(0)
			})
		}
	})
}

func (p *WorkflowPane) renderTemplates(c *ui.Context, u *ui.Theme, tpls []workflow.Workflow) {
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		for i := 0; i < len(tpls); i += 2 {
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				for j := 0; j < 2; j++ {
					if i+j >= len(tpls) {
						ui.Box(c).Grow(1).MinWidth(0)
						continue
					}
					tpl := tpls[i+j]
					card := ui.Column(c).Key("wftpl:"+tpl.ID).Grow(1).MinWidth(0).Padding(10, 12).Gap(5).Radius(9).
						Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Cursor(ui.CursorPointer)
					if card.Hovered() {
						card = card.Background(theme.PillHover(u))
					}
					card.OnClick(func() { p.createFromTemplate(tpl.ID) }).Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tpl.Name).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(600).
								TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							ui.Text(c, fmt.Sprintf("%d", len(tpl.Nodes))).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(theme.BadgeTeal(u)).SingleLine().Shrink(0)
						})
						ui.Text(c, tpl.Description).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).Wrap()
					})
				}
			})
		}
	})
}
