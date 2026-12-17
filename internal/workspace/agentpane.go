package workspace

import (
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

// AgentSessionPane renders a Kettu-style native structured conversation timeline
// backed by an agentproto.Session (ACP, Pi RPC, Claude Stream-JSON, Codex App-Server).
type AgentSessionPane struct {
	W           *Workspace
	Sess        *agentproto.Session
	TargetID    string
	AgentID     string
	CwdDir      string
	CustomLabel string
	BinPath     string

	Prompt           string
	attachedFiles    []string
	imgCache         *mdImageCache
	scroll           ui.ScrollState
	wantFocus        bool
	stickyBottom     bool
	lastEntryLen     int
	prevMaxY         float32
	expanded         map[string]bool
	copiedNotice     string
	showResumePicker bool
	showModelPicker  bool
	resuming         bool
	resumeAllDirs    bool
	resumeIdx        int
	resumeScroll     ui.ScrollState
	modelIdx         int
	modelScroll      ui.ScrollState
	slashIdx         int
	lastSlashFilter  string
	remoteSessions   []agentproto.SavedSession
	remoteFetching   bool
	lastRemoteFetch  time.Time
	probedAgents     bool
}

// NewAgentSessionPane constructs a UI pane bound to a live agentproto.Session.
func NewAgentSessionPane(w *Workspace, sess *agentproto.Session, opts LaunchAgentRequest) *AgentSessionPane {
	p := &AgentSessionPane{
		W:            w,
		Sess:         sess,
		TargetID:     opts.TargetID,
		AgentID:      opts.AgentID,
		CwdDir:       opts.Cwd,
		CustomLabel:  strings.TrimSpace(opts.Label),
		BinPath:      opts.BinaryPath,
		imgCache:     newMDImageCache(),
		wantFocus:    true,
		stickyBottom: true,
		scroll:       ui.ScrollState{Y: math.MaxFloat32},
		expanded:     map[string]bool{},
	}
	if p.TargetID == "" && sess != nil {
		p.TargetID = sess.Snapshot().TargetID
	}
	if p.TargetID == "" {
		p.TargetID = "local"
	}
	if p.AgentID == "" && sess != nil {
		p.AgentID = sess.Snapshot().AgentID
	}
	if p.CwdDir == "" && sess != nil {
		p.CwdDir = sess.Snapshot().Cwd
	}
	if sess != nil {
		sess.OnChange(func() {
			if p.W != nil {
				p.W.post(func() { p.W.changed() })
			}
		})
	}
	return p
}

func (p *AgentSessionPane) Title() string {
	if p.CustomLabel != "" {
		return p.CustomLabel
	}
	if p.Sess != nil {
		snap := p.Sess.Snapshot()
		if snap.AgentName != "" {
			return snap.AgentName
		}
		if snap.AgentID != "" {
			return snap.AgentID
		}
	}
	if p.AgentID != "" {
		if pre, ok := agentcli.FindPreset(p.AgentID); ok {
			return pre.Name
		}
		return p.AgentID
	}
	return "Agent"
}

func (p *AgentSessionPane) CWD() string {
	if p.CwdDir != "" {
		return p.CwdDir
	}
	if p.Sess != nil {
		return p.Sess.Snapshot().Cwd
	}
	return ""
}

func (p *AgentSessionPane) Close() {
	if p.Sess != nil {
		p.Sess.Close()
	}
}

func (p *AgentSessionPane) Exited() bool {
	if p.Sess == nil {
		return true
	}
	return p.Sess.Exited()
}

func (p *AgentSessionPane) OnExit(fn func()) {
	if p.Sess == nil {
		if fn != nil {
			fn()
		}
		return
	}
	p.Sess.OnExit(fn)
}

// ProtocolBadge returns a short protocol label such as "ACP", "Pi RPC",
// "Stream JSON", or "Codex RPC".
func (p *AgentSessionPane) ProtocolBadge() string {
	if p.AgentID != "" {
		if pre, ok := agentcli.FindPreset(p.AgentID); ok {
			if b := pre.ProtocolBadge(); b != "" {
				return b
			}
		}
	}
	if p.Sess != nil {
		switch p.Sess.Snapshot().Protocol {
		case "acp":
			return "ACP"
		case "pi-rpc":
			return "Pi RPC"
		case "claude-stream":
			return "Stream JSON"
		case "codex-rpc":
			return "Codex RPC"
		}
	}
	return "RPC"
}

// NavAgent returns sidebar/overview agent metadata derived directly from the
// structured protocol snapshot.
func (p *AgentSessionPane) NavAgent() *navAgent {
	if p == nil || p.Sess == nil {
		return nil
	}
	snap := p.Sess.Snapshot()
	name := snap.AgentName
	if name == "" {
		name = p.Title()
	}
	state := string(snap.State)
	if state == string(agentproto.StateStarting) {
		state = "working"
	}
	if state == string(agentproto.StateExited) {
		state = "done"
	}
	msg := snap.ActivityOrApproval()
	return &navAgent{
		name:  name,
		state: state,
		msg:   msg,
		told:  true,
	}
}

func (p *AgentSessionPane) submitPrompt() {
	txt := strings.TrimSpace(p.Prompt)
	if txt == "" || p.Sess == nil {
		return
	}
	p.Prompt = ""
	p.stickyBottom = true
	p.scroll.Y = math.MaxFloat32
	if p.W != nil {
		p.W.changed()
	}
	sess := p.Sess
	w := p.W
	go func() {
		if err := sess.SendPrompt(context.Background(), txt); err != nil && w != nil {
			w.post(func() { w.say(err.Error()) })
		}
	}()
}

func (p *AgentSessionPane) copyText(s string) {
	if p.W != nil && s != "" {
		p.W.svc.WriteClipboard(s)
		p.W.say(i18n.T("gotta.proto.copied"))
	}
}

func (p *AgentSessionPane) openCLIFallback() {
	if p.W == nil {
		return
	}
	p.W.LaunchAgent(LaunchAgentRequest{
		TargetID:   p.TargetID,
		AgentID:    p.AgentID,
		BinaryPath: p.BinPath,
		Cwd:        p.CWD(),
		Label:      p.CustomLabel,
		Placement:  "split-right",
	})
}

// View renders the Kettu structured agent timeline, status footer, and composer.
func (p *AgentSessionPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	snap := agentproto.Snapshot{}
	if p.Sess != nil {
		snap = p.Sess.Snapshot()
	}
	agentID := p.AgentID
	if agentID == "" {
		agentID = snap.AgentID
	}
	brandCol := agentBrandColor(u, agentID)
	if brandCol.A == 0 {
		brandCol = u.Accent
	}

	// Follow timeline end unless the user explicitly scrolled up after layout.
	entriesChanged := len(snap.Entries) != p.lastEntryLen
	maxChanged := p.scroll.MaxY != p.prevMaxY
	if entriesChanged || maxChanged {
		p.lastEntryLen = len(snap.Entries)
		p.prevMaxY = p.scroll.MaxY
		if p.stickyBottom {
			p.scroll.Y = math.MaxFloat32
		}
	} else if p.scroll.MaxY > 24 && p.scroll.Y <= p.scroll.MaxY && p.scroll.Y < p.scroll.MaxY-28 {
		p.stickyBottom = false
	} else if p.scroll.MaxY > 0 && p.scroll.Y >= p.scroll.MaxY-12 {
		p.stickyBottom = true
		p.scroll.Y = math.MaxFloat32
	}
	if p.stickyBottom {
		p.scroll.Y = math.MaxFloat32
	}

	return ui.Column(c).Fill().Background(theme.PaneCardBg(u)).Children(func() {
		// 1. Scrollable Delta Document-Flow Timeline
		ui.Scroll(c).TrackScroll(&p.scroll).Grow(1).FillWidth().Children(func() {
			ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Column(c).FillWidth().MaxWidth(780).Padding(20, 28, 18, 28).Gap(14).Children(func() {
					if len(snap.Entries) == 0 {
						p.renderEmptyState(c, u, snap, brandCol)
					} else {
						for i := range snap.Entries {
							p.renderEntry(c, u, snap.Entries[i], brandCol)
						}
					}

					// Live activity footer inside timeline while working
					if snap.State == agentproto.StateWorking || snap.State == agentproto.StateStarting {
						act := strings.TrimSpace(snap.Activity)
						if act == "" {
							if snap.State == agentproto.StateStarting {
								act = i18n.T("gotta.proto.starting")
							} else {
								act = i18n.T("gotta.proto.working_hint")
							}
						}
						ui.Row(c).FillWidth().Gap(8).Padding(2, 4).AlignItems(ui.Center).Children(func() {
							ui.Spinner(c).Size(14, 14).TextColor(theme.StatusWorking(u))
							ui.Text(c, act).FontSize(fonts.Scale(fonts.SizeCaption)).
								TextColor(u.TextMuted).SingleLine().Ellipsis("…")
						})
					}
				})
			})
		})

		// 2. Minimalist Delta x Kettu Composer
		p.renderComposer(c, u, snap, brandCol)

		// 3. Whisper-quiet Delta Bottom Status Strip
		p.renderStatusStrip(c, u, snap, brandCol)
	})
}

func (p *AgentSessionPane) renderEmptyState(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot, brandCol ui.Color) {
	ui.Column(c).FillWidth().Margin(24, 0, 0, 0).Padding(22, 24).Gap(10).Radius(14).
		Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
		AlignItems(ui.Center).Children(func() {
		ui.Row(c).Size(40, 40).Radius(10).Background(brandCol.Alpha(0.14)).
			Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ForAgent(p.AgentID)).Size(20, 20).TextColor(brandCol)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, p.Title()).FontSize(fonts.Scale(fonts.SizeTitle)).FontWeight(600).
				TextColor(u.Text).SingleLine()
			badgeBg := theme.BadgeTeal(u).Alpha(0.16)
			ui.Row(c).Height(20).Padding(0, 7).Radius(5).Background(badgeBg).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, p.ProtocolBadge()).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
					TextColor(theme.BadgeTeal(u)).SingleLine()
			})
		})
		if cwd := p.CWD(); cwd != "" {
			ui.Text(c, fmt.Sprintf("%s  ·  %s", shortProjectEnvLabel(p.TargetID), cwd)).
				FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).Wrap()
		}
		hint := i18n.T("gotta.proto.ready_hint")
		if snap.State == agentproto.StateStarting {
			hint = i18n.T("gotta.proto.starting")
		} else if snap.Err != "" {
			hint = snap.Err
		}
		ui.Text(c, hint).FontSize(fonts.Scale(fonts.SizeCaption)).
			TextColor(u.TextMuted).Wrap()
	})
}

func (p *AgentSessionPane) renderEntry(c *ui.Context, u *ui.Theme, ent agentproto.Entry, brandCol ui.Color) {
	switch ent.Kind {
	case agentproto.EntryUser:
		// Delta document-flow prompt line: clean avatar pill + direct prompt text.
		ui.Row(c).FillWidth().Gap(10).Padding(2, 0).AlignItems(ui.Start).Children(func() {
			ui.Row(c).Size(20, 20).Radius(6).Background(u.Accent.Alpha(0.16)).
				Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, "Y").FontSize(10).FontWeight(700).TextColor(u.Accent).SingleLine()
			})
			ui.Text(c, ent.Text).FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(500).
				TextColor(u.Text).Grow(1).Wrap()
		})

	case agentproto.EntryThought:
		// Quiet inline disclosure row with a 2px left rail when expanded.
		open := p.expanded[ent.ID]
		preview := singleLinePreview(ent.Text, 88)
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			hdr := ui.Row(c).FillWidth().Gap(6).Padding(3, 0).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			hdr.OnClick(func() {
				p.expanded[ent.ID] = !p.expanded[ent.ID]
				if p.W != nil {
					p.W.changed()
				}
			}).Children(func() {
				chev := icons.Chevron
				if open {
					chev = icons.ChevDown
				}
				ui.Icon(c, chev).Size(11, 11).TextColor(u.TextMuted.Alpha(0.7))
				ui.Text(c, i18n.T("gotta.proto.thinking")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.TextMuted).SingleLine()
				if !open && preview != "" {
					ui.Text(c, preview).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted.Alpha(0.72)).Grow(1).MinWidth(40).SingleLine().Ellipsis("…")
				}
			})
			if open && strings.TrimSpace(ent.Text) != "" {
				ui.Row(c).FillWidth().Gap(10).PaddingStart(6).Children(func() {
					ui.Box(c).Width(2).FillHeight().Radius(1).Background(u.Text.Alpha(0.12))
					ui.Text(c, strings.TrimSpace(ent.Text)).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(u.TextMuted).Grow(1).Wrap()
				})
			}
		})

	case agentproto.EntryToolCall:
		open := p.expanded[ent.ID]
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			hdr := ui.Row(c).FillWidth().Gap(8).Padding(5, 8).Radius(6).
				Background(u.Text.Alpha(0.028)).AlignItems(ui.Center)
			hasDetail := strings.TrimSpace(ent.ToolDetail) != ""
			if hasDetail {
				hdr = hdr.Cursor(ui.CursorPointer).OnClick(func() {
					p.expanded[ent.ID] = !p.expanded[ent.ID]
					if p.W != nil {
						p.W.changed()
					}
				})
			}
			hdr.Children(func() {
				switch ent.ToolStatus {
				case "running":
					ui.Spinner(c).Size(13, 13).TextColor(theme.StatusWorking(u))
				case "failed":
					ui.Icon(c, icons.Close).Size(13, 13).TextColor(theme.StatusError(u))
				default:
					ui.Icon(c, icons.Check).Size(13, 13).TextColor(theme.StatusDone(u))
				}
				name := strings.TrimSpace(ent.ToolName)
				if name == "" {
					name = i18n.T("gotta.proto.tool_call")
				}
				ui.Text(c, name).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).
					TextColor(u.Text).Grow(1).MinWidth(60).SingleLine().Ellipsis("…")
				if ent.ToolKind != "" {
					ui.Text(c, ent.ToolKind).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted.Alpha(0.75)).SingleLine()
				}
				if hasDetail {
					chev := icons.Chevron
					if open {
						chev = icons.ChevDown
					}
					ui.Icon(c, chev).Size(11, 11).TextColor(u.TextMuted.Alpha(0.7))
				}
			})
			if open && hasDetail {
				ui.Column(c).FillWidth().Padding(8, 12).Radius(6).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
					ui.Text(c, trimToolOutput(ent.ToolDetail, 2400)).
						Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).Wrap()
				})
			}
		})

	case agentproto.EntryPlan:
		ui.Row(c).FillWidth().Gap(10).Padding(4, 2).Children(func() {
			ui.Box(c).Width(2).FillHeight().Radius(1).Background(u.Accent.Alpha(0.45))
			ui.Column(c).Grow(1).Gap(6).Children(func() {
				ui.Text(c, i18n.T("gotta.proto.plan_title")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.TextMuted).SingleLine()
				for _, st := range ent.PlanSteps {
					st := st
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						dotCol := u.TextMuted.Alpha(0.5)
						switch st.Status {
						case "in_progress":
							dotCol = theme.StatusWorking(u)
						case "completed":
							dotCol = theme.StatusDone(u)
						case "failed":
							dotCol = theme.StatusError(u)
						}
						ui.Box(c).Size(7, 7).Radius(4).Background(dotCol)
						ui.Text(c, st.Title).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.Text).Wrap()
					})
				}
			})
		})

	case agentproto.EntryApproval:
		p.renderApprovalCard(c, u, ent)

	case agentproto.EntryAssistant:
		p.renderAssistantEntry(c, u, ent, brandCol)

	case agentproto.EntrySystem:
		fg := u.TextMuted
		bg := u.Text.Alpha(0.03)
		bd := theme.CardBorder(u)
		if strings.Contains(strings.ToLower(ent.Text), "error") || strings.Contains(strings.ToLower(ent.Text), "failed") {
			fg = theme.StatusError(u)
			bg = fg.Alpha(0.08)
			bd = fg.Alpha(0.35)
		}
		ui.Row(c).FillWidth().Padding(8, 12).Radius(8).Background(bg).Border(1, bd).Children(func() {
			ui.Text(c, ent.Text).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(fg).Wrap()
		})
	}
}

func (p *AgentSessionPane) renderApprovalCard(c *ui.Context, u *ui.Theme, ent agentproto.Entry) {
	blk := theme.StatusBlocked(u)
	bg := blk.Alpha(0.11)
	bd := blk.Alpha(0.60)
	if ent.Resolved {
		bg = theme.ComposerBg(u)
		bd = theme.CardBorder(u)
	}
	ui.Column(c).FillWidth().Padding(14, 16).Gap(10).Radius(12).
		Background(bg).Border(1, bd).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Lock).Size(14, 14).TextColor(blk)
			ui.Text(c, i18n.T("gotta.proto.approval_title")).FontSize(fonts.Scale(fonts.SizeCaption)).
				FontWeight(700).TextColor(blk).SingleLine()
			if ent.ToolName != "" {
				ui.Text(c, ent.ToolName).FontSize(fonts.Scale(fonts.SizeCaption)).
					FontWeight(600).TextColor(u.Text).Grow(1).MinWidth(40).Ellipsis("…")
			}
			if ent.Resolved {
				ui.Row(c).Height(22).Padding(0, 8).Gap(4).Radius(6).
					Background(theme.StatusDone(u).Alpha(0.15)).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.Check).Size(11, 11).TextColor(theme.StatusDone(u))
					ui.Text(c, ent.ChosenLabel).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(theme.StatusDone(u)).SingleLine()
				})
			}
		})

		if strings.TrimSpace(ent.Text) != "" {
			ui.Text(c, ent.Text).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(u.Text).Wrap()
		}
		if strings.TrimSpace(ent.ToolDetail) != "" {
			ui.Column(c).FillWidth().Padding(8, 10).Radius(7).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
				ui.Text(c, trimToolOutput(ent.ToolDetail, 1200)).
					Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.Text).Wrap()
			})
		}

		if !ent.Resolved {
			opts := ent.Options
			if len(opts) == 0 {
				opts = []agentproto.ApprovalOption{
					{ID: "allow_once", Label: i18n.T("gotta.proto.allow_once"), Kind: "allow_once"},
					{ID: "reject", Label: i18n.T("gotta.proto.reject"), Kind: "reject"},
				}
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				for _, opt := range opts {
					opt := opt
					allow := opt.Kind != "reject"
					btnBg := theme.InputBg(u)
					btnFg := u.Text
					btnBd := theme.CardBorder(u)
					if opt.Kind == "allow_once" {
						btnBg = u.Accent
						btnFg = u.AccentText
						btnBd = u.Accent
					} else if !allow {
						btnFg = theme.StatusError(u)
						btnBd = theme.StatusError(u).Alpha(0.45)
					}
					btn := ui.Row(c).Height(28).Padding(0, 12).Gap(5).Radius(7).
						Background(btnBg).Border(1, btnBd).AlignItems(ui.Center).
						Cursor(ui.CursorPointer)
					if btn.Hovered() {
						if opt.Kind == "allow_once" {
							btn = btn.Background(u.Accent.Alpha(0.88))
						} else {
							btn = btn.Background(theme.PillHover(u))
						}
					}
					btn.OnClick(func() {
						if p.Sess != nil {
							go func() {
								_ = p.Sess.RespondApproval(ent.ApprovalID, opt.ID, opt.Label, allow)
							}()
						}
					}).Children(func() {
						ui.Text(c, opt.Label).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(btnFg).SingleLine()
					})
				}
			})
		}
	})
}

func (p *AgentSessionPane) renderAssistantEntry(c *ui.Context, u *ui.Theme, ent agentproto.Entry, brandCol ui.Color) {
	if strings.TrimSpace(ent.Text) == "" && len(ent.Images) == 0 {
		return
	}
	ui.Column(c).FillWidth().Padding(4, 2).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ForAgent(p.AgentID)).Size(14, 14).TextColor(brandCol)
			ui.Text(c, p.Title()).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
				TextColor(brandCol).SingleLine()
			ui.Spacer(c)
			cpBtn := ui.Row(c).Size(22, 22).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
				Cursor(ui.CursorPointer)
			if cpBtn.Hovered() {
				cpBtn = cpBtn.Background(theme.PillHover(u))
			}
			cpBtn.Tooltip(i18n.T("gotta.proto.copy_msg")).OnClick(func() {
				p.copyText(ent.Text)
			}).Children(func() {
				ui.Icon(c, icons.Copy).Size(12, 12).TextColor(u.TextMuted)
			})
		})
		if strings.TrimSpace(ent.Text) != "" {
			renderMarkdown(c, u, ent.Text, p.imgCache, p.CWD(), p.copyText, p.W)
		}
		for _, ib := range ent.Images {
			renderImageBlock(c, u, p.imgCache, p.CWD(), ib, p.W)
		}
	})
}

func (p *AgentSessionPane) renderStatusStrip(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot, brandCol ui.Color) {
	st := string(snap.State)
	if st == string(agentproto.StateStarting) {
		st = "working"
	}
	if st == string(agentproto.StateExited) {
		st = "done"
	}
	ui.Row(c).FillWidth().Height(28).Padding(0, 14).Gap(6).
		Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
		renderStatusDot(c, u, st)
		ui.Text(c, agentStateLabel(st)).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
			TextColor(u.Text).SingleLine().Shrink(0)

		if cwd := shortHeaderPath(p.CWD()); cwd != "" {
			cwdBtn := ui.Row(c).Height(20).Padding(0, 5).Gap(4).Radius(4).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(1)
			if cwdBtn.Hovered() {
				cwdBtn = cwdBtn.Background(theme.PillHover(u))
			}
			cwdBtn.Tooltip(p.CWD()).OnClick(func() {
				if p.W != nil {
					p.W.OpenProjectInExplorer(p.TargetID, p.CWD())
				}
			}).Children(func() {
				ui.Icon(c, icons.FolderOpen).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
				ui.Text(c, cwd).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).
					MaxWidth(110).SingleLine().Ellipsis("…")
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		act := snap.ActivityOrApproval()
		if p.resuming {
			act = i18n.T("gotta.composer.resuming")
		}
		if act != "" {
			ui.Text(c, act).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).
				Grow(1).MinWidth(30).Shrink(2).SingleLine().Ellipsis("…")
		} else {
			ui.Spacer(c)
		}

		// Jump to bottom pill when user scrolled up
		if p.scroll.MaxY > 24 && p.scroll.Y < p.scroll.MaxY-28 {
			jb := ui.Row(c).Height(20).Padding(0, 6).Gap(4).Radius(5).
				Background(theme.PillHover(u)).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			jb.OnClick(func() {
				p.stickyBottom = true
				p.scroll.ScrollTo(0, math.MaxFloat32, ui.Smooth)
				if p.W != nil {
					p.W.changed()
				}
			}).Children(func() {
				ui.Icon(c, icons.JumpDown).Size(11, 11).TextColor(u.Text)
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		// Live Context Window Occupancy Pill (clickable for breakdown + /compact)
		usedCtx, winCtx, pctCtx := snap.EffectiveContextUsage()
		if winCtx > 0 || pctCtx > 0 {
			ctxCol := u.TextMuted
			trackBg := u.Text.Alpha(0.12)
			barCol := u.Accent
			if pctCtx >= 85 {
				ctxCol = theme.StatusError(u)
				barCol = theme.StatusError(u)
			} else if pctCtx >= 60 {
				ctxCol = theme.StatusBlocked(u)
				barCol = theme.StatusBlocked(u)
			}
			fillW := float32(28*pctCtx) / 100
			if pctCtx > 0 && fillW < 3 {
				fillW = 3
			}
			tip := fmt.Sprintf("%d%%", pctCtx)
			if winCtx > 0 {
				tip = i18n.T("gotta.composer.ctx_window_fmt", formatTokens(usedCtx), formatTokens(winCtx), pctCtx)
			}
			ctxBtn := ui.Row(c).Height(20).Padding(0, 6).Gap(5).Radius(5).
				Background(u.Text.Alpha(0.05)).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(tip)
			if ctxBtn.Hovered() {
				ctxBtn = ctxBtn.Background(theme.PillHover(u))
			}
			ctxBtn.PopoverMenuButton(func(m *ui.Menu) {
				if winCtx > 0 {
					m.Item(i18n.T("gotta.composer.ctx_window_fmt", formatTokens(usedCtx), formatTokens(winCtx), pctCtx)).Disabled(true)
				} else {
					m.Item(fmt.Sprintf("%s: %d%%", i18n.T("gotta.composer.ctx_usage"), pctCtx)).Disabled(true)
				}
				if snap.Usage.InputTokens > 0 {
					m.Item(i18n.T("gotta.composer.ctx_tokens_in", formatTokens(snap.Usage.InputTokens))).Disabled(true)
				}
				if snap.Usage.OutputTokens > 0 {
					m.Item(i18n.T("gotta.composer.ctx_tokens_out", formatTokens(snap.Usage.OutputTokens))).Disabled(true)
				}
				if snap.Usage.CacheReadTokens > 0 {
					m.Item(i18n.T("gotta.composer.ctx_cache_read", formatTokens(snap.Usage.CacheReadTokens))).Disabled(true)
				}
				m.Separator()
				if m.Item(i18n.T("gotta.composer.ctx_compact_now")).Chosen() && p.Sess != nil {
					go func() { _ = p.Sess.Compact(context.Background()) }()
				}
				if m.Item(i18n.T("gotta.composer.cmd_clear")).Chosen() && p.Sess != nil {
					go func() { _ = p.Sess.Clear(context.Background()) }()
				}
			}).Children(func() {
				ui.Box(c).Size(28, 4).Radius(2).Background(trackBg).Clip().Children(func() {
					ui.Box(c).Size(fillW, 4).Radius(2).Background(barCol)
				})
				ui.Text(c, fmt.Sprintf("%d%%", pctCtx)).Font(fonts.Family).
					FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(ctxCol).SingleLine()
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		if snap.Usage.InputTokens+snap.Usage.OutputTokens > 0 {
			tok := fmt.Sprintf("↑%s ↓%s", formatTokens(snap.Usage.InputTokens), formatTokens(snap.Usage.OutputTokens))
			ui.Text(c, tok).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Shrink(0)
		} else {
			ui.Box(c).Size(0, 0)
		}

		if snap.SessionID != "" {
			shortSID := snap.SessionID
			if len(shortSID) > 8 {
				shortSID = shortSID[:8]
			}
			sidBtn := ui.Row(c).Height(20).Padding(0, 5).Radius(4).Background(u.Text.Alpha(0.05)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Tooltip(snap.SessionID)
			if sidBtn.Hovered() {
				sidBtn = sidBtn.Background(theme.PillHover(u))
			}
			sidBtn.OnClick(func() {
				if p.W != nil {
					p.W.svc.WriteClipboard(snap.SessionID)
					p.W.say(i18n.T("gotta.composer.copied_id"))
				}
			}).Children(func() {
				ui.Text(c, shortSID).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).SingleLine()
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		ui.Row(c).Height(20).Padding(0, 7).Radius(5).Background(theme.BadgeTeal(u).Alpha(0.16)).
			AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, p.ProtocolBadge()).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
				TextColor(theme.BadgeTeal(u)).SingleLine()
		})
	})
}

func (p *AgentSessionPane) renderComposer(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot, brandCol ui.Color) {
	ui.Column(c).FillWidth().Padding(4, 14, 6, 14).Background(theme.PaneCardBg(u)).
		AlignItems(ui.Center).Children(func() {
		// 1. Inline Slash Command Palette when prompt starts with "/"
		trimmed := strings.TrimSpace(p.Prompt)
		if strings.HasPrefix(trimmed, "/") {
			p.renderSlashPopup(c, u, snap, strings.TrimPrefix(trimmed, "/"))
		} else {
			ui.Box(c).Size(0, 0)
		}

		// 2. Inline Session Resume Picker (triggered by /resume)
		if p.showResumePicker {
			p.renderResumePicker(c, u, snap)
		} else {
			ui.Box(c).Size(0, 0)
		}

		// 3. Inline Model Picker (triggered by /model)
		if p.showModelPicker {
			p.renderModelPicker(c, u, snap, brandCol)
		} else {
			ui.Box(c).Size(0, 0)
		}

		cardBorder := theme.ComposerBorder(u)
		card := ui.Column(c).FillWidth().MaxWidth(780).Padding(5, 10, 5, 10).Gap(2).
			Radius(8).Background(theme.ComposerBg(u)).Border(1, cardBorder)
		card.Children(func() {
			// Attached @file chips
			if len(p.attachedFiles) > 0 {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					for idx, fp := range p.attachedFiles {
						idx, fp := idx, fp
						chip := ui.Row(c).Height(20).Padding(0, 7).Gap(4).Radius(5).
							Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u)).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						chip.OnClick(func() {
							p.attachedFiles = append(p.attachedFiles[:idx], p.attachedFiles[idx+1:]...)
							if p.W != nil {
								p.W.changed()
							}
						}).Children(func() {
							ui.Icon(c, icons.File).Size(11, 11).TextColor(u.Accent)
							ui.Text(c, filepath.Base(fp)).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.Text).SingleLine()
							ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
						})
					}
				})
			} else {
				ui.Box(c).Size(0, 0)
			}

			inp := ui.TextInput(c, &p.Prompt).FillWidth().Height(28).
				FontSize(fonts.Scale(fonts.SizeItem)).
				Placeholder(i18n.T("gotta.proto.followup_hint")).
				Background(ui.Transparent).Border(0, ui.Transparent).
				OnSubmit(func() { p.submitOrRunCommand() })
			if p.wantFocus {
				inp.Focus()
				p.wantFocus = false
			}

			// Whisper-quiet Delta x Kettu ghost control bar + single primary pill
			ui.Row(c).FillWidth().Height(24).Gap(4).AlignItems(ui.Center).Children(func() {
				// 1. [+] Unified ghost menu: Attach @file / Commands (/) / Resume / CLI split
				attBtn := ui.Row(c).Size(24, 24).Radius(6).
					Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.composer.attach"))
				if attBtn.Hovered() {
					attBtn = attBtn.Background(theme.PillHover(u))
				}
				attBtn.PopoverMenuButton(func(m *ui.Menu) {
					if p.TargetID == "" || p.TargetID == "local" {
						if m.Item(i18n.T("gotta.composer.pick_file")).Chosen() {
							p.pickAttachFile()
						}
						m.Separator()
						if ents, err := os.ReadDir(p.CWD()); err == nil {
							cnt := 0
							for _, ent := range ents {
								if cnt >= 8 {
									break
								}
								name := ent.Name()
								if strings.HasPrefix(name, ".") {
									continue
								}
								cnt++
								if m.Item("@" + name).Chosen() {
									p.attachFile(name)
								}
							}
						}
					} else {
						m.Item("@" + p.CWD()).Disabled(true)
					}
					m.Separator()
					m.Submenu(i18n.T("gotta.composer.commands"), func(sm *ui.Menu) {
						for _, cmd := range p.allSlashCommands(snap) {
							cmd := cmd
							lbl := "/" + cmd.Name
							if cmd.Description != "" {
								lbl += "  ·  " + cmd.Description
							}
							if sm.Item(lbl).Chosen() {
								p.executeSlashCommand(cmd.Name)
							}
						}
					})
					m.Submenu(i18n.T("gotta.composer.resume"), func(sm *ui.Menu) {
						if sm.Item(i18n.T("gotta.composer.continue_latest")).Chosen() {
							p.resumeWith("", true)
						}
						sm.Separator()
						saved := p.mergedResumableSessions(snap, false)
						if len(saved) == 0 {
							sm.Item(i18n.T("gotta.composer.no_sessions_dir")).Disabled(true)
						} else {
							for _, ss := range saved {
								ss := ss
								lbl := formatSavedSessionLabel(ss, false)
								if sm.Item(lbl).Checked(snap.SessionID == ss.SessionID).Chosen() {
									p.resumeWith(ss.ResumeToken(), false)
								}
							}
						}
						allSaved := p.mergedResumableSessions(snap, true)
						if len(allSaved) > len(saved) {
							sm.Separator()
							sm.Submenu(i18n.T("gotta.composer.all_dirs"), func(am *ui.Menu) {
								for _, ss := range allSaved {
									ss := ss
									if am.Item(formatSavedSessionLabel(ss, true)).Checked(snap.SessionID == ss.SessionID).Chosen() {
										p.resumeWith(ss.ResumeToken(), false)
									}
								}
							})
						}
					})
					m.Separator()
					if m.Item(i18n.T("gotta.proto.open_cli")).Chosen() {
						p.openCLIFallback()
					}
				}).Children(func() {
					ui.Icon(c, icons.Plus).Size(12, 12).TextColor(u.TextMuted)
				})

				// 2. [History] Resume saved session (ghost icon)
				resBtn := ui.Row(c).Size(24, 24).Radius(6).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Label(i18n.T("gotta.composer.resume")).Tooltip(i18n.T("gotta.composer.resume"))
				if resBtn.Hovered() {
					resBtn = resBtn.Background(theme.PillHover(u))
				}
				resBtn.PopoverMenuButton(func(m *ui.Menu) {
					p.refreshRemoteSessions()
					if m.Item(i18n.T("gotta.composer.continue_latest")).Chosen() {
						p.resumeWith("", true)
					}
					m.Separator()
					saved := p.mergedResumableSessions(snap, false)
					if len(saved) == 0 {
						m.Item(i18n.T("gotta.composer.no_sessions_dir")).Disabled(true)
					} else {
						for _, ss := range saved {
							ss := ss
							if m.Item(formatSavedSessionLabel(ss, false)).Checked(snap.SessionID == ss.SessionID).Chosen() {
								p.resumeWith(ss.ResumeToken(), false)
							}
						}
					}
					allSaved := p.mergedResumableSessions(snap, true)
					if len(allSaved) > len(saved) {
						m.Separator()
						m.Submenu(i18n.T("gotta.composer.all_dirs"), func(sm *ui.Menu) {
							for _, ss := range allSaved {
								ss := ss
								if sm.Item(formatSavedSessionLabel(ss, true)).Checked(snap.SessionID == ss.SessionID).Chosen() {
									p.resumeWith(ss.ResumeToken(), false)
								}
							}
						})
					}
				}).Children(func() {
					ui.Icon(c, icons.History).Size(12, 12).TextColor(u.TextMuted)
				})

				// 3. Hairline vertical separator
				ui.Box(c).Size(1, 12).Background(theme.ChromeDivider(u)).Margin(0, 2)

				// 4. Unified Agent + Live Model + Modes/Thinking/Fast Popover (Kettu / Orca style)
				mdlName := shortModelLabel(snap.Usage.Model, snap.AvailableModels)
				if mdlName == "" {
					mdlName = p.Title()
				}
				thinkOpts := thinkingOptionsFor(snap)
				mdlBtn := ui.Row(c).Height(24).Padding(0, 6).Gap(4).Radius(6).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(1).MinWidth(100)
				if mdlBtn.Hovered() {
					mdlBtn = mdlBtn.Background(theme.PillHover(u))
				}
				mdlBtn.PopoverMenuButton(func(m *ui.Menu) {
					// 4a. Live Models reported by current agent
					if len(snap.AvailableModels) > 0 {
						for _, opt := range snap.AvailableModels {
							opt := opt
							lbl := opt.DisplayName()
							if opt.Provider != "" && !strings.Contains(strings.ToLower(lbl), strings.ToLower(opt.Provider)) {
								lbl += "  ·  " + opt.Provider
							}
							if opt.ContextWindow > 0 {
								lbl += " (" + formatTokens(opt.ContextWindow) + ")"
							}
							if m.Item(lbl).Checked(modelOptionActive(snap.Usage.Model, opt)).Chosen() && p.Sess != nil {
								go func() { _ = p.Sess.SetModel(context.Background(), opt.ID) }()
							}
						}
					} else {
						if snap.Usage.Model != "" {
							m.Item(snap.Usage.Model).Checked(true).Disabled(true)
						} else {
							m.Item(i18n.T("gotta.composer.no_models")).Disabled(true)
						}
					}

					// 4b. Thinking Strength / Effort submenu right inside model dropdown
					if len(thinkOpts) > 0 {
						m.Separator()
						m.Submenu(i18n.T("gotta.composer.thinking"), func(sm *ui.Menu) {
							for _, lvl := range thinkOpts {
								lvl := lvl
								if sm.Item(lvl).Checked(strings.EqualFold(snap.ThinkingLevel, lvl)).Chosen() && p.Sess != nil {
									go func() { _ = p.Sess.SetThinking(context.Background(), lvl) }()
								}
							}
						})
					}

					// 4c. Execution / Permission / Collaboration Modes & Fast Tier
					if len(snap.AvailableModes) > 0 {
						if len(thinkOpts) == 0 {
							m.Separator()
						}
						m.Submenu(i18n.T("gotta.composer.mode"), func(sm *ui.Menu) {
							for _, md := range snap.AvailableModes {
								md := md
								lbl := md.DisplayName()
								if md.Description != "" {
									lbl += "  ·  " + md.Description
								}
								if sm.Item(lbl).Checked(strings.EqualFold(snap.Mode, md.ID)).Chosen() && p.Sess != nil {
									go func() { _ = p.Sess.SetMode(context.Background(), md.ID) }()
								}
							}
						})
					}
					if snap.SupportsFastMode {
						if len(thinkOpts) == 0 && len(snap.AvailableModes) == 0 {
							m.Separator()
						}
						if m.Item(i18n.T("gotta.composer.fast_mode")).Checked(snap.FastMode).Chosen() && p.Sess != nil {
							next := !snap.FastMode
							go func() { _ = p.Sess.SetFastMode(context.Background(), next) }()
						}
					}

					// 4d. In-place Switch Agent across installed structured CLIs
					installed, missing := p.targetAgents()
					m.Separator()
					m.Submenu(i18n.T("gotta.composer.switch_agent"), func(sm *ui.Menu) {
						for _, ag := range installed {
							ag := ag
							if !ag.Preset.SupportsStructured() {
								continue
							}
							lbl := ag.Preset.Name
							if b := ag.Preset.ProtocolBadge(); b != "" {
								lbl += "  ·  " + b
							}
							if sm.Item(lbl).Checked(strings.EqualFold(ag.Preset.ID, p.AgentID)).Chosen() {
								if !strings.EqualFold(ag.Preset.ID, p.AgentID) {
									p.switchAgent(ag.Preset.ID, ag.Path)
								}
							}
						}
						if len(missing) > 0 {
							sm.Separator()
							sm.Submenu(i18n.T("gotta.newsession.not_installed"), func(mm *ui.Menu) {
								for _, ag := range missing {
									ag := ag
									if ag.Preset.SupportsStructured() {
										mm.Item(ag.Preset.Name).Disabled(true)
									}
								}
							})
						}
						if p.W != nil {
							sm.Separator()
							if sm.Item(i18n.T("gotta.env.sidebar_hub")).Chosen() {
								p.W.OpenAgentsPage(p.TargetID)
							}
						}
					})
				}).Children(func() {
					ui.Icon(c, icons.ForAgent(p.AgentID)).Size(12, 12).TextColor(brandCol).Shrink(0)
					ui.Text(c, mdlName).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
						TextColor(u.Text).SingleLine().Ellipsis("…")
					ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
				})

				ui.Spacer(c)

				// 5a. Fast Speed Tier Ghost Toggle (Codex serviceTier=fast / Claude /fast / ACP)
				if snap.SupportsFastMode {
					fastFg := u.TextMuted
					fastBtn := ui.Row(c).Height(24).Padding(0, 6).Gap(3).Radius(6).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
						Tooltip(i18n.T("gotta.composer.cmd_fast"))
					if snap.FastMode {
						fastFg = theme.StatusBlocked(u)
						fastBtn = fastBtn.Background(fastFg.Alpha(0.14))
					} else if fastBtn.Hovered() {
						fastBtn = fastBtn.Background(theme.PillHover(u))
						fastFg = u.Text
					}
					fastBtn.OnClick(func() {
						if p.Sess != nil {
							next := !snap.FastMode
							go func() { _ = p.Sess.SetFastMode(context.Background(), next) }()
						}
					}).Children(func() {
						ui.Icon(c, icons.ChevEnd).Size(10, 10).TextColor(fastFg).Shrink(0)
						ui.Text(c, i18n.T("gotta.composer.fast_mode")).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(fastFg).SingleLine()
					})
				} else {
					ui.Box(c).Size(0, 0)
				}

				// 5b. Execution / Permission / Collaboration Mode Ghost Picker
				if len(snap.AvailableModes) > 0 {
					mdLbl := modeDisplayLabel(snap.Mode, snap.AvailableModes)
					if mdLbl == "" {
						mdLbl = i18n.T("gotta.composer.mode")
					}
					mdBtn := ui.Row(c).Height(24).Padding(0, 6).Gap(3).Radius(6).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if mdBtn.Hovered() {
						mdBtn = mdBtn.Background(theme.PillHover(u))
					}
					mdBtn.PopoverMenuButton(func(m *ui.Menu) {
						for _, md := range snap.AvailableModes {
							md := md
							lbl := md.DisplayName()
							if md.Description != "" {
								lbl += "  ·  " + md.Description
							}
							if m.Item(lbl).Checked(strings.EqualFold(snap.Mode, md.ID)).Chosen() && p.Sess != nil {
								go func() { _ = p.Sess.SetMode(context.Background(), md.ID) }()
							}
						}
					}).Children(func() {
						ui.Text(c, mdLbl).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
						ui.Icon(c, icons.ChevDown).Size(9, 9).TextColor(u.TextMuted.Alpha(0.75)).Shrink(0)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}

				// 5c. Dynamic Thinking Strength Ghost Picker
				if len(thinkOpts) > 0 {
					thinkLvl := snap.ThinkingLevel
					if thinkLvl == "" {
						thinkLvl = "auto"
					}
					thBtn := ui.Row(c).Height(24).Padding(0, 6).Gap(3).Radius(6).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if thBtn.Hovered() {
						thBtn = thBtn.Background(theme.PillHover(u))
					}
					thBtn.PopoverMenuButton(func(m *ui.Menu) {
						for _, lvl := range thinkOpts {
							lvl := lvl
							if m.Item(lvl).Checked(strings.EqualFold(snap.ThinkingLevel, lvl)).Chosen() && p.Sess != nil {
								go func() { _ = p.Sess.SetThinking(context.Background(), lvl) }()
							}
						}
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.composer.thinking")+":"+thinkLvl).
							FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
						ui.Icon(c, icons.ChevDown).Size(9, 9).TextColor(u.TextMuted.Alpha(0.75)).Shrink(0)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}

				// 6. Permission Ask / YOLO ghost toggle
				permFg := u.TextMuted
				permLbl := i18n.T("gotta.composer.ask_short")
				permBtn := ui.Row(c).Height(24).Padding(0, 6).Gap(4).Radius(6).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if snap.Yolo {
					permFg = theme.StatusBlocked(u)
					permBtn = permBtn.Background(permFg.Alpha(0.14))
					permLbl = i18n.T("gotta.composer.yolo_short")
				} else if permBtn.Hovered() {
					permBtn = permBtn.Background(theme.PillHover(u))
					permFg = u.Text
				}
				permBtn.OnClick(func() {
					if p.Sess != nil {
						p.Sess.SetYolo(!snap.Yolo)
					}
				}).Children(func() {
					ui.Icon(c, icons.Lock).Size(11, 11).TextColor(permFg).Shrink(0)
					ui.Text(c, permLbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
						TextColor(permFg).SingleLine()
				})

				// 7. Single primary action area (always 2 child slots for positional ID stability)
				isRunning := snap.State == agentproto.StateWorking || snap.State == agentproto.StateBlocked
				hasPrompt := strings.TrimSpace(p.Prompt) != ""

				if isRunning && hasPrompt {
					secStop := ui.Row(c).Height(24).Padding(0, 6).Radius(6).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if secStop.Hovered() {
						secStop = secStop.Background(theme.StatusError(u).Alpha(0.14))
					}
					secStop.OnClick(func() {
						if p.Sess != nil {
							go func() { _ = p.Sess.Cancel() }()
						}
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.proto.stop")).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(theme.StatusError(u)).SingleLine()
					})
				} else {
					ui.Box(c).Size(0, 0)
				}

				if isRunning && !hasPrompt {
					stopBtn := ui.Row(c).Height(24).Padding(0, 11).Radius(12).
						Background(theme.StatusError(u).Alpha(0.16)).
						Border(1, theme.StatusError(u).Alpha(0.38)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if stopBtn.Hovered() {
						stopBtn = stopBtn.Background(theme.StatusError(u).Alpha(0.26))
					}
					stopBtn.OnClick(func() {
						if p.Sess != nil {
							go func() { _ = p.Sess.Cancel() }()
						}
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.proto.stop")).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(theme.StatusError(u)).SingleLine()
					})
				} else {
					sendDisabled := p.Sess == nil || p.Sess.Exited()
					sendBg := u.Accent
					sendFg := u.AccentText
					if sendDisabled {
						sendBg = u.Text.Alpha(0.08)
						sendFg = u.TextMuted
					}
					sendBtn := ui.Row(c).Height(24).Padding(0, 11).Radius(12).
						Background(sendBg).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if !sendDisabled && sendBtn.Hovered() {
						sendBtn = sendBtn.Background(u.Accent.Alpha(0.88))
					}
					sendBtn.OnClick(func() {
						if !sendDisabled {
							p.submitOrRunCommand()
						}
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.proto.send")).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(sendFg).SingleLine()
					})
				}
			})
		})
	})
}

func (p *AgentSessionPane) renderResumePicker(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot) {
	saved := p.mergedResumableSessions(snap, p.resumeAllDirs)
	totalRows := 0
	if len(saved) > 0 {
		totalRows = 1 + len(saved)
	}
	if p.resumeIdx < 0 {
		p.resumeIdx = 0
	}
	if totalRows > 0 && p.resumeIdx >= totalRows {
		p.resumeIdx = totalRows - 1
	}

	ui.Column(c).FillWidth().MaxWidth(780).Margin(0, 0, 6, 0).Padding(8, 10).Gap(5).Radius(10).
		Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		// Header row: [History] Title + [Current folder | All folders] toggle + [X]
		ui.Row(c).FillWidth().Height(24).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.History).Size(12, 12).TextColor(u.Accent)
			ui.Text(c, i18n.T("gotta.composer.pick_session")).FontSize(fonts.Scale(fonts.SizeBadge)).
				FontWeight(600).TextColor(u.Text).SingleLine()
			if !p.resumeAllDirs {
				if dirLbl := shortHeaderPath(p.CWD()); dirLbl != "" {
					ui.Text(c, dirLbl).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).SingleLine().Shrink(1).Ellipsis("…")
				}
			}
			ui.Spacer(c)

			// Segmented scope toggle: 当前目录 | 所有目录
			ui.Row(c).Height(22).Padding(2, 2).Gap(2).Radius(6).Background(theme.InputBg(u)).
				Border(1, theme.CardBorder(u)).AlignItems(ui.Center).Shrink(0).Children(func() {
				for _, opt := range []struct {
					label   string
					allDirs bool
				}{
					{i18n.T("gotta.composer.current_dir"), false},
					{i18n.T("gotta.composer.all_dirs"), true},
				} {
					opt := opt
					active := p.resumeAllDirs == opt.allDirs
					tab := ui.Row(c).Height(18).Padding(0, 7).Radius(4).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					fg := u.TextMuted
					wt := 400
					if active {
						tab = tab.Background(theme.PillActive(u))
						fg = u.Text
						wt = 600
					} else if tab.Hovered() {
						tab = tab.Background(theme.PillHover(u))
						fg = u.Text
					}
					tab.OnClick(func() {
						p.resumeAllDirs = opt.allDirs
						p.resumeIdx = 0
						p.resumeScroll.Y = 0
						if opt.allDirs {
							p.refreshRemoteSessions()
						}
						if p.W != nil {
							p.W.changed()
						}
					}).Children(func() {
						ui.Text(c, opt.label).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(wt).
							TextColor(fg).SingleLine()
					})
				}
			})

			cls := ui.Row(c).Size(20, 20).Radius(5).Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if cls.Hovered() {
				cls = cls.Background(theme.PillHover(u))
			}
			cls.OnClick(func() {
				p.showResumePicker = false
				p.wantFocus = true
				if p.W != nil {
					p.W.changed()
				}
			}).Children(func() {
				ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
			})
		})

		if len(saved) == 0 {
			msgKey := "gotta.composer.no_sessions_dir"
			if p.resumeAllDirs {
				msgKey = "gotta.composer.no_sessions"
			}
			ui.Row(c).FillWidth().Padding(6, 8).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T(msgKey)).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).SingleLine()
				ui.Spacer(c)
				if !p.resumeAllDirs {
					allBtn := ui.Row(c).Height(22).Padding(0, 8).Radius(5).
						Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					allBtn.OnClick(func() {
						p.resumeAllDirs = true
						p.resumeIdx = 0
						p.resumeScroll.Y = 0
						p.refreshRemoteSessions()
						if p.W != nil {
							p.W.changed()
						}
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.composer.switch_all_dirs")).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.Accent).SingleLine()
					})
				}
			})
		} else {
			ui.Scroll(c).TrackScroll(&p.resumeScroll).FillWidth().MaxHeight(240).Children(func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					latestRow := ui.Row(c).FillWidth().Height(26).Padding(0, 8).Gap(8).Radius(6).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if p.resumeIdx == 0 {
						latestRow = latestRow.Background(theme.PillActive(u))
					} else if latestRow.Hovered() {
						latestRow = latestRow.Background(theme.PillHover(u))
					}
					latestRow.OnClick(func() {
						p.showResumePicker = false
						p.resumeWith("", true)
					}).Children(func() {
						ui.Icon(c, icons.ChevEnd).Size(11, 11).TextColor(u.Accent)
						ui.Text(c, i18n.T("gotta.composer.continue_latest")).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.Accent).SingleLine()
					})

					for i, ss := range saved {
						i, ss := i, ss
						selected := p.resumeIdx == i+1
						row := ui.Row(c).FillWidth().Height(26).Padding(0, 8).Gap(8).Radius(6).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if selected {
							row = row.Background(theme.PillActive(u))
						} else if row.Hovered() {
							row = row.Background(theme.PillHover(u))
						}
						title := strings.TrimSpace(ss.Title)
						if title == "" {
							title = ss.SessionID
						}
						meta := ""
						if p.resumeAllDirs {
							meta = shortHeaderPath(ss.Cwd)
						}
						if ss.Model != "" {
							mdl := ss.Model
							if _, after, ok := strings.Cut(mdl, "/"); ok && after != "" {
								mdl = after
							}
							if meta != "" {
								meta += " · "
							}
							meta += mdl
						}
						row.OnClick(func() {
							p.showResumePicker = false
							p.resumeWith(ss.ResumeToken(), false)
						}).Children(func() {
							ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
								TextColor(u.Text).Grow(1).MinWidth(80).SingleLine().Ellipsis("…")
							if meta != "" {
								ui.Text(c, meta).FontSize(fonts.Scale(fonts.SizeBadge)).
									TextColor(u.TextMuted).Shrink(0).MaxWidth(240).SingleLine().Ellipsis("…")
							}
						})
					}
				})
			})
		}

		ui.Text(c, i18n.T("gotta.composer.picker_keys")).FontSize(fonts.Scale(fonts.SizeBadge)).
			TextColor(u.TextMuted.Alpha(0.8)).Padding(2, 6, 0, 6).SingleLine()
	})
}

func (p *AgentSessionPane) renderModelPicker(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot, brandCol ui.Color) {
	if p.modelIdx < 0 {
		p.modelIdx = 0
	}
	if len(snap.AvailableModels) > 0 && p.modelIdx >= len(snap.AvailableModels) {
		p.modelIdx = len(snap.AvailableModels) - 1
	}
	ui.Column(c).FillWidth().MaxWidth(780).Margin(0, 0, 6, 0).Padding(8, 10).Gap(5).Radius(10).
		Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		ui.Row(c).FillWidth().Height(22).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ForAgent(p.AgentID)).Size(12, 12).TextColor(brandCol)
			ui.Box(c).Width(6)
			ui.Text(c, i18n.T("gotta.composer.model")).FontSize(fonts.Scale(fonts.SizeBadge)).
				FontWeight(600).TextColor(u.Text).SingleLine()
			ui.Spacer(c)
			cls := ui.Row(c).Size(20, 20).Radius(5).Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if cls.Hovered() {
				cls = cls.Background(theme.PillHover(u))
			}
			cls.OnClick(func() {
				p.showModelPicker = false
				p.wantFocus = true
				if p.W != nil {
					p.W.changed()
				}
			}).Children(func() {
				ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
			})
		})
		if len(snap.AvailableModels) == 0 {
			ui.Text(c, i18n.T("gotta.composer.no_models")).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).Padding(4, 8).SingleLine()
			return
		}
		ui.Scroll(c).TrackScroll(&p.modelScroll).FillWidth().MaxHeight(240).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for i, opt := range snap.AvailableModels {
					i, opt := i, opt
					active := modelOptionActive(snap.Usage.Model, opt)
					selected := i == p.modelIdx
					row := ui.Row(c).FillWidth().Height(26).Padding(0, 8).Gap(8).Radius(6).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if selected {
						row = row.Background(theme.PillActive(u))
					} else if row.Hovered() {
						row = row.Background(theme.PillHover(u))
					}
					row.OnClick(func() {
						p.showModelPicker = false
						if p.Sess != nil {
							go func() { _ = p.Sess.SetModel(context.Background(), opt.ID) }()
						}
						if p.W != nil {
							p.W.say(i18n.T("gotta.composer.model_hint", opt.DisplayName()))
							p.W.changed()
						}
					}).Children(func() {
						if active {
							ui.Box(c).Size(6, 6).Radius(3).Background(u.Accent).Shrink(0)
						} else {
							ui.Box(c).Size(6, 6).Shrink(0)
						}
						ui.Text(c, opt.DisplayName()).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.Text).SingleLine().Ellipsis("…")
						ui.Spacer(c)
						if opt.Provider != "" {
							ui.Text(c, opt.Provider).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.TextMuted).SingleLine().Shrink(0)
						}
					})
				}
			})
		})
		ui.Text(c, i18n.T("gotta.composer.model_keys")).FontSize(fonts.Scale(fonts.SizeBadge)).
			TextColor(u.TextMuted.Alpha(0.8)).Padding(2, 6, 0, 6).SingleLine()
	})
}

func (p *AgentSessionPane) slashHits(snap agentproto.Snapshot, filter string) []agentproto.SlashCommand {
	q := strings.ToLower(strings.TrimSpace(filter))
	var hits []agentproto.SlashCommand
	for _, cmd := range p.allSlashCommands(snap) {
		if q == "" || strings.Contains(strings.ToLower(cmd.Name), q) || strings.Contains(strings.ToLower(cmd.Description), q) {
			hits = append(hits, cmd)
			if len(hits) >= 7 {
				break
			}
		}
	}
	return hits
}

func (p *AgentSessionPane) renderSlashPopup(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot, filter string) {
	if filter != p.lastSlashFilter {
		p.lastSlashFilter = filter
		p.slashIdx = 0
	}
	hits := p.slashHits(snap, filter)
	if len(hits) == 0 || strings.Contains(strings.TrimSpace(filter), " ") {
		ui.Box(c).Size(0, 0)
		return
	}
	if p.slashIdx < 0 || p.slashIdx >= len(hits) {
		p.slashIdx = 0
	}
	ui.Column(c).FillWidth().MaxWidth(800).Margin(0, 0, 6, 0).Padding(6, 8).Gap(2).Radius(10).
		Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		for i, cmd := range hits {
			i, cmd := i, cmd
			row := ui.Row(c).FillWidth().Height(26).Padding(0, 8).Gap(10).Radius(6).
				AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if i == p.slashIdx {
				row = row.Background(theme.PillActive(u))
			} else if row.Hovered() {
				row = row.Background(theme.PillHover(u))
			}
			row.OnClick(func() { p.executeSlashCommand(cmd.Name) }).Children(func() {
				ui.Text(c, "/"+cmd.Name).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.Accent).MinWidth(88).SingleLine()
				ui.Text(c, cmd.Description).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.TextMuted).Grow(1).SingleLine().Ellipsis("…")
			})
		}
	})
}

func (p *AgentSessionPane) hasActivePopup() bool {
	if p.showResumePicker || p.showModelPicker {
		return true
	}
	trimmed := strings.TrimSpace(p.Prompt)
	if strings.HasPrefix(trimmed, "/") && !strings.Contains(trimmed, " ") {
		var snap agentproto.Snapshot
		if p.Sess != nil {
			snap = p.Sess.Snapshot()
		}
		return len(p.slashHits(snap, strings.TrimPrefix(trimmed, "/"))) > 0
	}
	return false
}

func keepPopupRowInView(st *ui.ScrollState, idx int) {
	const rowH = float32(28)
	const viewH = float32(240)
	top := float32(idx) * rowH
	bottom := top + rowH
	if top < st.Y {
		st.Y = top
	} else if bottom > st.Y+viewH {
		st.Y = bottom - viewH
	}
}

func (p *AgentSessionPane) popupKeys(c *ui.Context) {
	var snap agentproto.Snapshot
	if p.Sess != nil {
		snap = p.Sess.Snapshot()
	}
	switch {
	case p.showResumePicker:
		saved := p.mergedResumableSessions(snap, p.resumeAllDirs)
		total := 0
		if len(saved) > 0 {
			total = 1 + len(saved)
		}
		c.OnShortcut(0, ui.KeyDown, func() {
			if total > 0 {
				p.resumeIdx = (p.resumeIdx + 1) % total
				keepPopupRowInView(&p.resumeScroll, p.resumeIdx)
				if p.W != nil {
					p.W.changed()
				}
			}
		})
		c.OnShortcut(0, ui.KeyUp, func() {
			if total > 0 {
				p.resumeIdx = (p.resumeIdx - 1 + total) % total
				keepPopupRowInView(&p.resumeScroll, p.resumeIdx)
				if p.W != nil {
					p.W.changed()
				}
			}
		})
		c.OnShortcut(0, ui.KeyTab, func() {
			p.resumeAllDirs = !p.resumeAllDirs
			p.resumeIdx = 0
			p.resumeScroll.Y = 0
			if p.resumeAllDirs {
				p.refreshRemoteSessions()
			}
			if p.W != nil {
				p.W.changed()
			}
		})
		c.OnShortcut(0, ui.KeyEnter, func() {
			if total == 0 {
				if !p.resumeAllDirs {
					p.resumeAllDirs = true
					p.resumeIdx = 0
					p.resumeScroll.Y = 0
					p.refreshRemoteSessions()
					if p.W != nil {
						p.W.changed()
					}
				}
				return
			}
			p.showResumePicker = false
			if p.resumeIdx <= 0 {
				p.resumeWith("", true)
				return
			}
			if p.resumeIdx-1 < len(saved) {
				p.resumeWith(saved[p.resumeIdx-1].ResumeToken(), false)
			}
		})
		c.OnShortcut(0, ui.KeyEscape, func() {
			p.showResumePicker = false
			p.wantFocus = true
			if p.W != nil {
				p.W.changed()
			}
		})

	case p.showModelPicker:
		n := len(snap.AvailableModels)
		c.OnShortcut(0, ui.KeyDown, func() {
			if n > 0 {
				p.modelIdx = (p.modelIdx + 1) % n
				keepPopupRowInView(&p.modelScroll, p.modelIdx)
				if p.W != nil {
					p.W.changed()
				}
			}
		})
		c.OnShortcut(0, ui.KeyUp, func() {
			if n > 0 {
				p.modelIdx = (p.modelIdx - 1 + n) % n
				keepPopupRowInView(&p.modelScroll, p.modelIdx)
				if p.W != nil {
					p.W.changed()
				}
			}
		})
		c.OnShortcut(0, ui.KeyEnter, func() {
			if n > 0 && p.modelIdx >= 0 && p.modelIdx < n {
				opt := snap.AvailableModels[p.modelIdx]
				p.showModelPicker = false
				if p.Sess != nil {
					go func() { _ = p.Sess.SetModel(context.Background(), opt.ID) }()
				}
				if p.W != nil {
					p.W.say(i18n.T("gotta.composer.model_hint", opt.DisplayName()))
					p.W.changed()
				}
			}
		})
		c.OnShortcut(0, ui.KeyEscape, func() {
			p.showModelPicker = false
			p.wantFocus = true
			if p.W != nil {
				p.W.changed()
			}
		})

	default:
		trimmed := strings.TrimSpace(p.Prompt)
		filter := strings.TrimPrefix(trimmed, "/")
		hits := p.slashHits(snap, filter)
		n := len(hits)
		if n == 0 {
			return
		}
		c.OnShortcut(0, ui.KeyDown, func() {
			p.slashIdx = (p.slashIdx + 1) % n
			if p.W != nil {
				p.W.changed()
			}
		})
		c.OnShortcut(0, ui.KeyUp, func() {
			p.slashIdx = (p.slashIdx - 1 + n) % n
			if p.W != nil {
				p.W.changed()
			}
		})
		c.OnShortcut(0, ui.KeyTab, func() {
			idx := p.slashIdx
			if idx < 0 || idx >= n {
				idx = 0
			}
			p.executeSlashCommand(hits[idx].Name)
		})
		c.OnShortcut(0, ui.KeyEnter, func() {
			idx := p.slashIdx
			if idx < 0 || idx >= n {
				idx = 0
			}
			p.executeSlashCommand(hits[idx].Name)
		})
		c.OnShortcut(0, ui.KeyEscape, func() {
			p.Prompt = ""
			p.slashIdx = 0
			if p.W != nil {
				p.W.changed()
			}
		})
	}
}

func (p *AgentSessionPane) allSlashCommands(snap agentproto.Snapshot) []agentproto.SlashCommand {
	cmds := []agentproto.SlashCommand{
		{Name: "compact", Description: i18n.T("gotta.composer.cmd_compact")},
		{Name: "clear", Description: i18n.T("gotta.composer.cmd_clear")},
		{Name: "resume", Description: i18n.T("gotta.composer.cmd_resume")},
		{Name: "agent", Description: i18n.T("gotta.composer.cmd_agent")},
		{Name: "model", Description: i18n.T("gotta.composer.model")},
	}
	if len(snap.AvailableModes) > 0 {
		cmds = append(cmds, agentproto.SlashCommand{Name: "mode", Description: i18n.T("gotta.composer.cmd_mode")})
	}
	if snap.SupportsFastMode {
		cmds = append(cmds, agentproto.SlashCommand{Name: "fast", Description: i18n.T("gotta.composer.cmd_fast")})
	}
	if len(thinkingOptionsFor(snap)) > 0 {
		cmds = append(cmds, agentproto.SlashCommand{Name: "think", Description: i18n.T("gotta.composer.thinking")})
	}
	cmds = append(cmds,
		agentproto.SlashCommand{Name: "yolo", Description: i18n.T("gotta.composer.cmd_yolo")},
		agentproto.SlashCommand{Name: "swarm", Description: i18n.T("gotta.composer.cmd_swarm")},
		agentproto.SlashCommand{Name: "cli", Description: i18n.T("gotta.composer.cmd_cli")},
	)
	seen := map[string]bool{}
	for _, c := range cmds {
		seen[c.Name] = true
	}
	for _, ac := range snap.AvailableCommands {
		n := strings.TrimPrefix(ac.Name, "/")
		if n != "" && !seen[n] {
			seen[n] = true
			cmds = append(cmds, agentproto.SlashCommand{Name: n, Description: ac.Description})
		}
	}
	return cmds
}

func (p *AgentSessionPane) submitOrRunCommand() {
	trimmed := strings.TrimSpace(p.Prompt)
	if strings.HasPrefix(trimmed, "/") {
		fields := strings.Fields(strings.TrimPrefix(trimmed, "/"))
		if len(fields) > 0 && p.tryHostSlash(fields[0], fields[1:]) {
			p.Prompt = ""
			if p.W != nil {
				p.W.changed()
			}
			return
		}
	}
	if len(p.attachedFiles) > 0 && trimmed != "" {
		var refs []string
		for _, fp := range p.attachedFiles {
			refs = append(refs, "@"+fp)
		}
		p.Prompt = strings.Join(refs, " ") + "\n" + p.Prompt
		p.attachedFiles = nil
	}
	p.submitPrompt()
}

// OpenSlashCommandForScene opens a composer slash command cleanly from scene hooks.
func (p *AgentSessionPane) OpenSlashCommandForScene(name string) {
	p.executeSlashCommand(name)
}

func (p *AgentSessionPane) executeSlashCommand(name string) {
	p.Prompt = ""
	if p.tryHostSlash(name, nil) {
		if p.W != nil {
			p.W.changed()
		}
		return
	}
	p.Prompt = "/" + name + " "
	p.wantFocus = true
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) tryHostSlash(name string, args []string) bool {
	switch strings.ToLower(name) {
	case "compact":
		if p.Sess != nil {
			go func() { _ = p.Sess.Compact(context.Background()) }()
		}
		return true
	case "clear", "new":
		if p.Sess != nil {
			go func() { _ = p.Sess.Clear(context.Background()) }()
		}
		if p.W != nil {
			p.W.say(i18n.T("gotta.composer.cleared"))
		}
		return true
	case "resume":
		if len(args) == 0 {
			p.resumeAllDirs = false
			p.resumeIdx = 0
			p.resumeScroll.Y = 0
			p.showResumePicker = true
			p.showModelPicker = false
			p.refreshRemoteSessions()
			return true
		}
		q := strings.TrimSpace(strings.Join(args, " "))
		if strings.EqualFold(q, "latest") || strings.EqualFold(q, "last") {
			p.resumeWith("", true)
			return true
		}
		var snap agentproto.Snapshot
		if p.Sess != nil {
			snap = p.Sess.Snapshot()
		}
		ql := strings.ToLower(q)
		for _, allDirs := range []bool{false, true} {
			for _, ss := range p.mergedResumableSessions(snap, allDirs) {
				if strings.HasPrefix(strings.ToLower(ss.SessionID), ql) ||
					strings.Contains(strings.ToLower(ss.SessionFile), ql) ||
					strings.Contains(strings.ToLower(ss.Title), ql) {
					p.resumeWith(ss.ResumeToken(), false)
					return true
				}
			}
		}
		p.resumeWith(q, false)
		return true
	case "continue":
		p.resumeWith("", true)
		return true
	case "yolo":
		if p.Sess != nil {
			next := !p.Sess.Snapshot().Yolo
			p.Sess.SetYolo(next)
			if p.W != nil {
				if next {
					p.W.say(i18n.T("gotta.composer.yolo_on"))
				} else {
					p.W.say(i18n.T("gotta.composer.yolo_off"))
				}
			}
		}
		return true
	case "model":
		if len(args) == 0 {
			p.modelIdx = 0
			p.modelScroll.Y = 0
			if p.Sess != nil {
				snap := p.Sess.Snapshot()
				for i, opt := range snap.AvailableModels {
					if modelOptionActive(snap.Usage.Model, opt) {
						p.modelIdx = i
						break
					}
				}
			}
			p.showModelPicker = true
			p.showResumePicker = false
			return true
		}
		if p.Sess != nil {
			q := strings.TrimSpace(strings.Join(args, " "))
			snap := p.Sess.Snapshot()
			resolved := resolveModelChoice(snap.AvailableModels, q)
			go func() { _ = p.Sess.SetModel(context.Background(), resolved) }()
			if p.W != nil {
				p.W.say(i18n.T("gotta.composer.model_hint", resolved))
			}
		}
		return true
	case "think", "thinking":
		if p.Sess != nil {
			snap := p.Sess.Snapshot()
			opts := thinkingOptionsFor(snap)
			if len(opts) == 0 {
				if p.W != nil {
					p.W.say(i18n.T("gotta.composer.unsupported_opt", i18n.T("gotta.composer.thinking")))
				}
				return true
			}
			lvl := ""
			if len(args) > 0 {
				lvl = strings.TrimSpace(args[0])
			} else {
				idx := -1
				for i, o := range opts {
					if strings.EqualFold(o, snap.ThinkingLevel) {
						idx = i
						break
					}
				}
				lvl = opts[(idx+1)%len(opts)]
			}
			if lvl != "" {
				go func() { _ = p.Sess.SetThinking(context.Background(), lvl) }()
				if p.W != nil {
					p.W.say(i18n.T("gotta.composer.think_hint", lvl))
				}
			}
		}
		return true
	case "swarm":
		if p.W != nil {
			p.W.OpenSwarmPage()
		}
		return true
	case "agent":
		if len(args) > 0 {
			q := strings.ToLower(strings.TrimSpace(args[0]))
			installed, _ := p.targetAgents()
			for _, ag := range installed {
				if ag.Preset.SupportsStructured() && (strings.EqualFold(ag.Preset.ID, q) || strings.Contains(strings.ToLower(ag.Preset.Name), q)) {
					p.switchAgent(ag.Preset.ID, ag.Path)
					return true
				}
			}
			if pre, ok := agentcli.FindPreset(q); ok && pre.SupportsStructured() {
				p.switchAgent(pre.ID, "")
				return true
			}
		}
		if p.W != nil {
			p.W.OpenAgentsPage(p.TargetID)
		}
		return true
	case "mode":
		if p.Sess != nil {
			snap := p.Sess.Snapshot()
			if len(snap.AvailableModes) == 0 {
				if p.W != nil {
					p.W.say(i18n.T("gotta.composer.unsupported_opt", i18n.T("gotta.composer.mode")))
				}
				return true
			}
			target := ""
			if len(args) > 0 {
				q := strings.TrimSpace(strings.Join(args, " "))
				for _, m := range snap.AvailableModes {
					if strings.EqualFold(m.ID, q) || strings.EqualFold(m.Name, q) {
						target = m.ID
						break
					}
				}
				if target == "" {
					target = q
				}
			} else {
				idx := -1
				for i, m := range snap.AvailableModes {
					if strings.EqualFold(m.ID, snap.Mode) {
						idx = i
						break
					}
				}
				target = snap.AvailableModes[(idx+1)%len(snap.AvailableModes)].ID
			}
			if target != "" {
				go func() { _ = p.Sess.SetMode(context.Background(), target) }()
				if p.W != nil {
					p.W.say(i18n.T("gotta.composer.mode_hint", modeDisplayLabel(target, snap.AvailableModes)))
				}
			}
		}
		return true
	case "fast":
		if p.Sess != nil {
			snap := p.Sess.Snapshot()
			if !snap.SupportsFastMode {
				if p.W != nil {
					p.W.say(i18n.T("gotta.composer.unsupported_opt", i18n.T("gotta.composer.fast_mode")))
				}
				return true
			}
			next := !snap.FastMode
			if len(args) > 0 {
				a := strings.ToLower(strings.TrimSpace(args[0]))
				next = (a == "on" || a == "1" || a == "true")
			}
			go func() { _ = p.Sess.SetFastMode(context.Background(), next) }()
			if p.W != nil {
				if next {
					p.W.say(i18n.T("gotta.composer.fast_on"))
				} else {
					p.W.say(i18n.T("gotta.composer.fast_off"))
				}
			}
		}
		return true
	case "cli":
		p.openCLIFallback()
		return true
	}
	return false
}

func (p *AgentSessionPane) attachFile(f string) {
	for _, cur := range p.attachedFiles {
		if cur == f {
			return
		}
	}
	p.attachedFiles = append(p.attachedFiles, f)
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) pickAttachFile() {
	if p.W == nil {
		return
	}
	def := resolveLocalAgentCwd(p.CWD())
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      p.W.Win,
			Title:       i18n.T("gotta.composer.pick_file"),
			DefaultPath: def,
		})
		if err == nil && len(paths) > 0 {
			p.W.post(func() { p.attachFile(paths[0]) })
		}
	}()
}

func (p *AgentSessionPane) resumeWith(resumeID string, contLatest bool) {
	if p.W == nil {
		return
	}
	var snap agentproto.Snapshot
	if p.Sess != nil {
		snap = p.Sess.Snapshot()
	}
	if contLatest && strings.TrimSpace(resumeID) == "" {
		saved := p.mergedResumableSessions(snap, p.resumeAllDirs)
		if len(saved) > 0 {
			resumeID = saved[0].ResumeToken()
			contLatest = false
		} else if p.TargetID == "" || p.TargetID == "local" {
			key := "gotta.composer.no_sessions_dir"
			if p.resumeAllDirs {
				key = "gotta.composer.no_sessions"
			}
			p.W.say(i18n.T(key))
			p.W.changed()
			return
		}
	}
	var repTab *Tab
	var repNode *PaneNode
	for _, tb := range p.W.Tabs {
		if tb == nil {
			continue
		}
		for _, l := range tb.Leaves() {
			if l.Leaf == p {
				repTab = tb
				repNode = l
				break
			}
		}
	}
	p.resuming = true
	p.showResumePicker = false
	p.showModelPicker = false
	p.W.say(i18n.T("gotta.composer.resuming"))
	p.W.changed()
	p.W.LaunchStructuredAgent(LaunchAgentRequest{
		TargetID:        p.TargetID,
		AgentID:         p.AgentID,
		BinaryPath:      p.BinPath,
		Cwd:             p.CWD(),
		Label:           p.CustomLabel,
		ResumeSessionID: resumeID,
		ContinueLatest:  contLatest,
		Placement:       "replace",
		ReplaceTab:      repTab,
		ReplaceNode:     repNode,
	})
}

func (p *AgentSessionPane) mergedResumableSessions(snap agentproto.Snapshot, allDirs bool) []agentproto.SavedSession {
	local := agentproto.DefaultHistory().ListResumableInScope(p.AgentID, p.TargetID, p.CWD(), snap.SessionID, !allDirs, 30)
	seen := map[string]bool{}
	var out []agentproto.SavedSession
	add := func(ss agentproto.SavedSession) {
		if ss.SessionID == "" {
			return
		}
		if snap.SessionID != "" && strings.EqualFold(ss.SessionID, snap.SessionID) {
			return
		}
		k := strings.ToLower(ss.SessionID)
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, ss)
	}
	for _, ss := range local {
		add(ss)
	}
	normCwd := strings.TrimRight(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p.CWD()), `\`, `/`)), "/")
	for _, ss := range p.remoteSessions {
		if !allDirs && normCwd != "" {
			rc := strings.TrimRight(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(ss.Cwd), `\`, `/`)), "/")
			if rc != normCwd {
				continue
			}
		}
		add(ss)
	}
	if len(out) > 25 {
		out = out[:25]
	}
	return out
}

func (p *AgentSessionPane) refreshRemoteSessions() {
	if p.Sess == nil || p.W == nil || p.remoteFetching {
		return
	}
	if !p.lastRemoteFetch.IsZero() && time.Since(p.lastRemoteFetch) < 5*time.Second {
		return
	}
	p.remoteFetching = true
	p.lastRemoteFetch = time.Now()
	sess := p.Sess
	w := p.W
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		res := sess.ListRemoteSessions(ctx)
		cancel()
		w.post(func() {
			p.remoteFetching = false
			if len(res) > 0 {
				p.remoteSessions = res
				w.changed()
			}
		})
	}()
}

func formatSavedSessionLabel(ss agentproto.SavedSession, includeCwd bool) string {
	lbl := strings.TrimSpace(ss.Title)
	if lbl == "" {
		lbl = ss.SessionID
	}
	lbl = singleLinePreview(lbl, 44)
	if ss.Model != "" {
		mdl := ss.Model
		if _, after, ok := strings.Cut(mdl, "/"); ok && after != "" {
			mdl = after
		}
		lbl += " · " + mdl
	}
	if includeCwd {
		if cwd := shortHeaderPath(ss.Cwd); cwd != "" {
			lbl += " · " + cwd
		}
	}
	return lbl
}

func shortModelLabel(active string, models []agentproto.ModelOption) string {
	active = strings.TrimSpace(active)
	if active == "" {
		return ""
	}
	for _, opt := range models {
		if modelOptionActive(active, opt) {
			return opt.DisplayName()
		}
	}
	if _, after, ok := strings.Cut(active, "/"); ok && after != "" {
		return after
	}
	return active
}

func modelOptionActive(active string, opt agentproto.ModelOption) bool {
	a := strings.TrimSpace(active)
	if a == "" {
		return false
	}
	if strings.EqualFold(a, opt.ID) || (opt.Name != "" && strings.EqualFold(a, opt.Name)) {
		return true
	}
	aShort := a
	if _, after, ok := strings.Cut(a, "/"); ok && after != "" {
		aShort = after
	}
	oShort := opt.ID
	if _, after, ok := strings.Cut(opt.ID, "/"); ok && after != "" {
		oShort = after
	}
	return oShort != "" && strings.EqualFold(aShort, oShort)
}

func resolveModelChoice(models []agentproto.ModelOption, query string) string {
	q := strings.TrimSpace(query)
	if q == "" {
		return ""
	}
	for _, m := range models {
		if strings.EqualFold(m.ID, q) || (m.Name != "" && strings.EqualFold(m.Name, q)) {
			return m.ID
		}
	}
	for _, m := range models {
		if _, after, ok := strings.Cut(m.ID, "/"); ok && strings.EqualFold(after, q) {
			return m.ID
		}
	}
	ql := strings.ToLower(q)
	for _, m := range models {
		if strings.Contains(strings.ToLower(m.ID), ql) || strings.Contains(strings.ToLower(m.Name), ql) {
			return m.ID
		}
	}
	return q
}

func (p *AgentSessionPane) targetAgents() (installed, missing []agentcli.DetectedAgent) {
	if p.W == nil {
		return nil, nil
	}
	tgtID := p.TargetID
	if tgtID == "" {
		tgtID = "local"
	}
	for _, tgt := range p.W.ListEnvTargets() {
		if tgt.ID == tgtID {
			if !tgt.Probed && !p.probedAgents {
				p.probedAgents = true
				p.W.ProbeEnvironment(tgtID)
			}
			for _, ag := range tgt.Probe.Agents {
				if ag.Installed {
					installed = append(installed, ag)
				} else {
					missing = append(missing, ag)
				}
			}
			break
		}
	}
	if len(installed) == 0 && len(missing) == 0 && (tgtID == "" || tgtID == "local") {
		for _, pre := range agentcli.Catalog() {
			if det, ok := agentcli.ResolvePreset(pre.ID); ok && det.Installed {
				installed = append(installed, det)
			} else {
				missing = append(missing, agentcli.DetectedAgent{Preset: pre})
			}
		}
	}
	return installed, missing
}

func (p *AgentSessionPane) switchAgent(agentID, binPath string) {
	if p.W == nil || strings.TrimSpace(agentID) == "" {
		return
	}
	pre, ok := agentcli.FindPreset(agentID)
	name := agentID
	if ok {
		name = pre.Name
	}
	var repTab *Tab
	var repNode *PaneNode
	for _, tb := range p.W.Tabs {
		if tb == nil {
			continue
		}
		for _, l := range tb.Leaves() {
			if l.Leaf == p {
				repTab = tb
				repNode = l
				break
			}
		}
	}
	var yolo bool
	if p.Sess != nil {
		yolo = p.Sess.Snapshot().Yolo
	}
	p.resuming = true
	p.showResumePicker = false
	p.showModelPicker = false
	p.W.say(i18n.T("gotta.composer.switching_agent", name))
	p.W.changed()
	p.W.LaunchStructuredAgent(LaunchAgentRequest{
		TargetID:    p.TargetID,
		AgentID:     agentID,
		BinaryPath:  binPath,
		Cwd:         p.CWD(),
		Yolo:        yolo,
		Placement:   "replace",
		ReplaceTab:  repTab,
		ReplaceNode: repNode,
	})
}

func modeDisplayLabel(mode string, modes []agentproto.ModeOption) string {
	m := strings.TrimSpace(mode)
	if m == "" {
		return ""
	}
	for _, opt := range modes {
		if strings.EqualFold(opt.ID, m) {
			return opt.DisplayName()
		}
	}
	return m
}

func thinkingOptionsFor(snap agentproto.Snapshot) []string {
	if len(snap.AvailableThinking) > 0 {
		return snap.AvailableThinking
	}
	for _, opt := range snap.AvailableModels {
		if modelOptionActive(snap.Usage.Model, opt) && len(opt.ThinkingLevels) > 0 {
			return opt.ThinkingLevels
		}
	}
	return nil
}

// LaunchStructuredAgent starts a coding agent in Kettu native structured protocol
// mode (ACP / Pi RPC / Claude Stream-JSON / Codex App-Server) and mounts an
// AgentSessionPane into the requested target pane or new tab/split.
func (w *Workspace) LaunchStructuredAgent(req LaunchAgentRequest) {
	targetID := strings.TrimSpace(req.TargetID)
	if targetID == "" {
		targetID = "local"
	}
	preset, ok := agentcli.FindPreset(strings.ToLower(strings.TrimSpace(req.AgentID)))
	if !ok {
		w.say(i18n.T("gotta.agent.unknown", req.AgentID))
		return
	}
	if !preset.SupportsStructured() {
		w.LaunchAgent(req)
		return
	}

	bin := strings.TrimSpace(req.BinaryPath)
	if targetID == "local" && bin == "" {
		det, _ := agentcli.ResolvePreset(preset.ID)
		if !det.Installed {
			w.say(i18n.T("gotta.agent.not_installed", det.Preset.Name))
			return
		}
		bin = det.Path
	}

	label := strings.TrimSpace(req.Label)
	if label == "" {
		label = preset.Name
	}

	var replaceTab *Tab
	var replaceNode *PaneNode
	var targetTab *Tab
	var targetNode *PaneNode
	dir := DirH
	switch req.Placement {
	case "replace":
		replaceTab = req.ReplaceTab
		replaceNode = req.ReplaceNode
		if replaceTab == nil || replaceNode == nil {
			if at := w.ActiveTab(); at != nil && at.Focused != nil {
				replaceTab = at
				replaceNode = at.Focused
			}
		}
	case "split-right", "split-below":
		targetTab = w.ActiveTab()
		if targetTab != nil {
			targetNode = targetTab.Focused
		}
		if req.Placement == "split-below" {
			dir = DirV
		}
	}

	req.TargetID = targetID
	req.AgentID = preset.ID
	req.BinaryPath = bin
	mountOpts := launchMountOpts{
		targetID:    targetID,
		projectDir:  strings.TrimSpace(req.Cwd),
		label:       label,
		replaceTab:  replaceTab,
		replaceNode: replaceNode,
		splitTab:    targetTab,
		splitNode:   targetNode,
		dir:         dir,
	}

	var ns *NewSessionPane
	var oldAP *AgentSessionPane
	if replaceNode != nil {
		if cur, ok := replaceNode.Leaf.(*NewSessionPane); ok {
			ns = cur
			ns.launching = true
			w.changed()
		} else if ap, ok := replaceNode.Leaf.(*AgentSessionPane); ok {
			oldAP = ap
		}
	}

	var mcpServers []map[string]any
	var claudeCfg string
	var extraEnv []string
	if hub := w.ensureMCPHub(); hub != nil {
		w.ensureSwarmMgr()
		mcpServers = hub.ACPMCPServers()
		if cfg, err := hub.WriteClaudeMCPConfig(); err == nil {
			claudeCfg = cfg
		}
		extraEnv = hub.EnvVars()
	}

	go func() {
		sess, err := agentproto.NewSession(context.Background(), agentproto.SessionOpts{
			Agent:           preset,
			BinaryPath:      bin,
			TargetID:        targetID,
			Cwd:             strings.TrimSpace(req.Cwd),
			Yolo:            req.Yolo,
			InitialPrompt:   req.Prompt,
			ResumeSessionID: req.ResumeSessionID,
			ContinueLatest:  req.ContinueLatest,
			Model:           req.Model,
			ThinkingLevel:   req.ThinkingLevel,
			MCPServers:      mcpServers,
			ClaudeMCPConfig: claudeCfg,
			ExtraEnv:        extraEnv,
		})
		if err != nil {
			w.post(func() {
				if ns != nil {
					ns.launching = false
				}
				if oldAP != nil {
					oldAP.resuming = false
				}
				w.say(err.Error())
				w.changed()
			})
			return
		}
		pane := NewAgentSessionPane(w, sess, req)
		w.post(func() {
			if ns != nil {
				ns.launching = false
			}
			w.mountLaunchedPane(pane, "", "", mountOpts)
		})
	}()
}

type assistantSeg struct {
	isCode bool
	lang   string
	body   string
}

func splitAssistantSegments(text string) []assistantSeg {
	if text == "" {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []assistantSeg
	var buf []string
	inCode := false
	lang := ""
	flush := func(code bool) {
		if len(buf) == 0 {
			return
		}
		body := strings.Join(buf, "\n")
		if code || strings.TrimSpace(body) != "" {
			out = append(out, assistantSeg{isCode: code, lang: lang, body: body})
		}
		buf = nil
	}
	for _, ln := range lines {
		tr := strings.TrimSpace(ln)
		if strings.HasPrefix(tr, "```") {
			if !inCode {
				flush(false)
				inCode = true
				lang = strings.TrimSpace(strings.TrimPrefix(tr, "```"))
			} else {
				flush(true)
				inCode = false
				lang = ""
			}
			continue
		}
		buf = append(buf, ln)
	}
	flush(inCode)
	return out
}

func singleLinePreview(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes-1]) + "…"
}

func trimToolOutput(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes]) + "\n…"
}

func formatTokens(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}

// OpenAgentDemo opens a rich structured AgentSessionPane populated with demo
// entries (Markdown headings, table, checklists, SVG diagram, code block, and
// pending approval) for scene screenshots and visual inspection.
func (w *Workspace) OpenAgentDemo() {
	const demoSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="520" height="110" viewBox="0 0 520 110"><rect x="1" y="1" width="518" height="108" rx="10" fill="#182030" stroke="#334155"/><rect x="20" y="28" width="120" height="54" rx="8" fill="#1E293B" stroke="#4D9BF5"/><text x="80" y="53" fill="#E2E8F0" font-size="12" font-family="sans-serif" text-anchor="middle">Gotta UI</text><text x="80" y="70" fill="#94A3B8" font-size="10" font-family="sans-serif" text-anchor="middle">Loopback MCP</text><line x1="140" y1="55" x2="200" y2="55" stroke="#4D9BF5" stroke-width="2"/><rect x="200" y="28" width="120" height="54" rx="8" fill="#1E293B" stroke="#38BDF8"/><text x="260" y="53" fill="#E2E8F0" font-size="12" font-family="sans-serif" text-anchor="middle">ACP / RPC</text><text x="260" y="70" fill="#38BDF8" font-size="10" font-family="sans-serif" text-anchor="middle">JSON-RPC 2.0</text><line x1="320" y1="55" x2="380" y2="55" stroke="#34D399" stroke-width="2"/><rect x="380" y="28" width="120" height="54" rx="8" fill="#1E293B" stroke="#34D399"/><text x="440" y="53" fill="#E2E8F0" font-size="12" font-family="sans-serif" text-anchor="middle">Agent Session</text><text x="440" y="70" fill="#34D399" font-size="10" font-family="sans-serif" text-anchor="middle">Streaming + Tools</text></svg>`
	demoB64 := base64.StdEncoding.EncodeToString([]byte(demoSVG))

	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:       "agy",
		AgentName:     "Antigravity (agy)",
		Protocol:      "acp",
		TargetID:      "local",
		Cwd:           `E:\work\warp-go`,
		SessionID:     "demo-acp-01",
		State:             agentproto.StateBlocked,
		Activity:          "Waiting approval: go test ./...",
		Mode:              "code",
		AvailableModes: []agentproto.ModeOption{
			{ID: "code", Name: "Code", Description: "Full editing & tools"},
			{ID: "plan", Name: "Plan", Description: "Design before edits"},
			{ID: "ask", Name: "Ask", Description: "Read-only answers"},
		},
		SupportsFastMode:  false,
		ThinkingLevel:     "medium",
		AvailableThinking: []string{"off", "low", "medium", "high"},
		ContextWindow:     200000,
		AvailableModels: []agentproto.ModelOption{
			{ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro", Provider: "google", ContextWindow: 1000000},
			{ID: "gemini-2.5-flash", Name: "Gemini 2.5 Flash", Provider: "google", ContextWindow: 1000000},
			{ID: "claude-sonnet-4", Name: "Claude Sonnet 4", Provider: "anthropic", ContextWindow: 200000},
		},
		Usage: agentproto.Usage{
			InputTokens:     12400,
			OutputTokens:    1850,
			ContextTokens:   36800,
			CacheReadTokens: 8200,
			ContextPct:      18,
			Model:           "gemini-2.5-pro",
		},
		Entries: []agentproto.Entry{
			{
				ID:        "u-1",
				Kind:      agentproto.EntryUser,
				Timestamp: time.Now().Add(-45 * time.Second),
				Text:      "Check why ACP handshake timed out on Windows npm shims and patch SpawnTransport.",
			},
			{
				ID:        "th-1",
				Kind:      agentproto.EntryThought,
				Timestamp: time.Now().Add(-40 * time.Second),
				Text:      "On Windows, npm global binaries like agy.cmd and pi.cmd cannot be spawned directly via CreateProcess unless wrapped via cmd.exe /d /c.",
			},
			{
				ID:         "tc-1",
				Kind:       agentproto.EntryToolCall,
				Timestamp:  time.Now().Add(-30 * time.Second),
				ToolName:   "read_file",
				ToolKind:   "read",
				ToolStatus: "completed",
				ToolDetail: "internal/agentproto/transport_windows.go:1-64",
			},
			{
				ID:        "a-1",
				Kind:      agentproto.EntryAssistant,
				Timestamp: time.Now().Add(-18 * time.Second),
				Text:      "### Windows Shim Fix Summary\n\nFound **root cause** in `transport_windows.go`. `.cmd` shims now launch cleanly via `cmd.exe /d /c`:\n\n- [x] Hidden console flags (`0x08000000`) applied\n- [ ] Verify full `agentproto` test suite\n\n| Module | Protocol | Status |\n| --- | --- | --- |\n| `driver_acp.go` | ACP JSON-RPC | Ready |\n| `driver_pi.go` | Pi RPC | Ready |\n\n```go\nif strings.EqualFold(ext, \".cmd\") || strings.EqualFold(ext, \".bat\") {\n    return exec.CommandContext(ctx, \"cmd.exe\", append([]string{\"/d\", \"/c\"}, argv...)...)\n}\n```",
				Images: []agentproto.ImageBlock{
					{Alt: "Pipeline: Gotta Hub -> ACP / RPC -> Agent Session", MIMEType: "image/svg+xml", DataBase64: demoB64},
				},
			},
			{
				ID:         "ap-1",
				Kind:       agentproto.EntryApproval,
				Timestamp:  time.Now().Add(-5 * time.Second),
				ApprovalID: "perm-1",
				ToolName:   "run_command",
				Text:       "Run `go test -v ./internal/agentproto` in workspace?",
				ToolDetail: `CGO_ENABLED=0 go test -v ./internal/agentproto`,
				Options: []agentproto.ApprovalOption{
					{ID: "allow_once", Label: "Allow once", Kind: "allow_once"},
					{ID: "allow_always", Label: "Always allow", Kind: "allow_always"},
					{ID: "reject", Label: "Reject", Kind: "reject"},
				},
			},
		},
		PendingApproval: &agentproto.Entry{
			ID:         "ap-1",
			Kind:       agentproto.EntryApproval,
			ApprovalID: "perm-1",
			ToolName:   "run_command",
			Text:       "Run `go test -v ./internal/agentproto` in workspace?",
		},
	})
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "agy",
		Cwd:      `E:\work\warp-go`,
		Label:    "Antigravity (agy)",
	})
	w.pushTabIn(pane, "Antigravity (agy)", w.curSpaceKey())
	w.AddProject("local", `E:\work\warp-go`)
	w.changed()
}
