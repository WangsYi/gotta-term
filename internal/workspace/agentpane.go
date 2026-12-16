package workspace

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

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

	Prompt        string
	scroll        ui.ScrollState
	wantFocus     bool
	stickyBottom  bool
	lastEntryLen  int
	prevMaxY      float32
	expanded      map[string]bool
	copiedNotice  string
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

		// 1px architectural hairline above Delta inline composer
		ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

		// 2. Delta Inline Prompt Row (borderless, crisp icon + input + Stop/Send)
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
	segs := splitAssistantSegments(ent.Text)
	if len(segs) == 0 {
		return
	}
	ui.Column(c).FillWidth().Padding(4, 2).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ForAgent(p.AgentID)).Size(13, 13).TextColor(brandCol)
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
		for _, seg := range segs {
			seg := seg
			if seg.isCode {
				ui.Column(c).FillWidth().Radius(9).Background(theme.InputBg(u)).
					Border(1, theme.CardBorder(u)).Children(func() {
					ui.Row(c).FillWidth().Height(26).Padding(0, 10).
						Background(u.Text.Alpha(0.03)).AlignItems(ui.Center).Children(func() {
						lang := seg.lang
						if lang == "" {
							lang = "code"
						}
						ui.Text(c, lang).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).SingleLine()
						ui.Spacer(c)
						cb := ui.Row(c).Height(20).Padding(0, 6).Gap(4).Radius(4).
							AlignItems(ui.Center).Cursor(ui.CursorPointer)
						if cb.Hovered() {
							cb = cb.Background(theme.PillHover(u))
						}
						cb.OnClick(func() {
							p.copyText(seg.body)
						}).Children(func() {
							ui.Icon(c, icons.Copy).Size(11, 11).TextColor(u.TextMuted)
							ui.Text(c, i18n.T("gotta.proto.copy")).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.TextMuted).SingleLine()
						})
					})
					ui.Column(c).FillWidth().Padding(8, 12, 10, 12).Children(func() {
						ui.Text(c, seg.body).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.Text).Wrap()
					})
				})
			} else if strings.TrimSpace(seg.body) != "" {
				ui.Text(c, strings.TrimSpace(seg.body)).FontSize(fonts.Scale(fonts.SizeItem)).
					TextColor(u.Text).Wrap()
			}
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
	ui.Row(c).FillWidth().Height(32).Padding(0, 16).Gap(8).
		Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
		renderStatusDot(c, u, st)
		ui.Text(c, agentStateLabel(st)).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
			TextColor(u.Text).SingleLine()

		if cwd := shortHeaderPath(p.CWD()); cwd != "" {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.FolderOpen).Size(11, 11).TextColor(u.TextMuted)
				ui.Text(c, cwd).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		// Quick split into raw CLI terminal
		cliBtn := ui.Row(c).Height(22).Padding(0, 7).Gap(4).Radius(5).
			Background(u.Text.Alpha(0.04)).AlignItems(ui.Center).Cursor(ui.CursorPointer)
		if cliBtn.Hovered() {
			cliBtn = cliBtn.Background(theme.PillHover(u))
		}
		cliBtn.Tooltip(i18n.T("gotta.proto.open_cli_tip")).OnClick(func() {
			p.openCLIFallback()
		}).Children(func() {
			ui.Icon(c, icons.Terminal).Size(11, 11).TextColor(u.TextMuted)
			ui.Text(c, i18n.T("gotta.proto.open_cli")).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).SingleLine()
		})

		act := snap.ActivityOrApproval()
		if act != "" {
			ui.Text(c, act).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).
				Grow(1).MinWidth(40).SingleLine().Ellipsis("…")
		} else {
			ui.Spacer(c)
		}

		// Jump to bottom pill when user scrolled up
		if p.scroll.MaxY > 24 && p.scroll.Y < p.scroll.MaxY-28 {
			jb := ui.Row(c).Height(20).Padding(0, 7).Gap(4).Radius(5).
				Background(theme.PillHover(u)).AlignItems(ui.Center).Cursor(ui.CursorPointer)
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

		if snap.Usage.InputTokens+snap.Usage.OutputTokens > 0 {
			tok := fmt.Sprintf("↑%s ↓%s", formatTokens(snap.Usage.InputTokens), formatTokens(snap.Usage.OutputTokens))
			ui.Text(c, tok).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
		} else {
			ui.Box(c).Size(0, 0)
		}

		if snap.Usage.Model != "" {
			ui.Row(c).Height(20).Padding(0, 7).Radius(5).Background(brandCol.Alpha(0.14)).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, snap.Usage.Model).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(brandCol).SingleLine()
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		ui.Row(c).Height(20).Padding(0, 7).Radius(5).Background(theme.BadgeTeal(u).Alpha(0.16)).
			AlignItems(ui.Center).Children(func() {
			ui.Text(c, p.ProtocolBadge()).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
				TextColor(theme.BadgeTeal(u)).SingleLine()
		})
	})
}

func (p *AgentSessionPane) renderComposer(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot, brandCol ui.Color) {
	ui.Column(c).FillWidth().Background(theme.PaneCardBg(u)).AlignItems(ui.Center).Children(func() {
		ui.Row(c).FillWidth().MaxWidth(780).Padding(8, 28, 8, 28).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ForAgent(p.AgentID)).Size(16, 16).TextColor(brandCol).Shrink(0)
			inp := ui.TextInput(c, &p.Prompt).Grow(1).Height(34).
				FontSize(fonts.Scale(fonts.SizeItem)).
				Placeholder(i18n.T("gotta.proto.followup_hint")).
				Background(ui.Transparent).Border(0, ui.Transparent).
				OnSubmit(func() { p.submitPrompt() })
			if p.wantFocus {
				inp.Focus()
				p.wantFocus = false
			}

			if snap.State == agentproto.StateWorking || snap.State == agentproto.StateBlocked {
				stopBtn := ui.Row(c).Height(26).Padding(0, 10).Gap(4).Radius(6).
					Background(theme.StatusError(u).Alpha(0.14)).Border(1, theme.StatusError(u).Alpha(0.45)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if stopBtn.Hovered() {
					stopBtn = stopBtn.Background(theme.StatusError(u).Alpha(0.24))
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
				ui.Box(c).Size(0, 0)
			}

			sendDisabled := p.Sess == nil || p.Sess.Exited()
			sendBg := u.Accent
			sendFg := u.AccentText
			if sendDisabled {
				sendBg = theme.InputBg(u)
				sendFg = u.TextMuted
			}
			sendBtn := ui.Row(c).Height(26).Padding(0, 12).Gap(5).Radius(6).
				Background(sendBg).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if !sendDisabled && sendBtn.Hovered() {
				sendBtn = sendBtn.Background(u.Accent.Alpha(0.88))
			}
			sendBtn.OnClick(func() {
				if !sendDisabled {
					p.submitPrompt()
				}
			}).Children(func() {
				ui.Text(c, i18n.T("gotta.proto.send")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(sendFg).SingleLine()
			})
		})
	})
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
	if replaceNode != nil {
		if cur, ok := replaceNode.Leaf.(*NewSessionPane); ok {
			ns = cur
			ns.launching = true
			w.changed()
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
			MCPServers:      mcpServers,
			ClaudeMCPConfig: claudeCfg,
			ExtraEnv:        extraEnv,
		})
		if err != nil {
			w.post(func() {
				if ns != nil {
					ns.launching = false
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
// entries (user prompt, thought, tool calls, code block, and pending approval)
// for scene screenshots and visual inspection.
func (w *Workspace) OpenAgentDemo() {
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "agy",
		AgentName: "Antigravity (agy)",
		Protocol:  "acp",
		TargetID:  "local",
		Cwd:       `E:\work\warp-go`,
		SessionID: "demo-acp-01",
		State:     agentproto.StateBlocked,
		Activity:  "Waiting approval: go test ./...",
		Usage: agentproto.Usage{
			InputTokens:  12400,
			OutputTokens: 1850,
			Model:        "gemini-2.5-pro",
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
				Text:      "Found the root cause in `transport_windows.go`. `.cmd` and `.bat` shims now resolve via `cmd.exe /d /c` with `CreationFlags: 0x08000000`:\n\n```go\nif strings.EqualFold(ext, \".cmd\") || strings.EqualFold(ext, \".bat\") {\n    return exec.CommandContext(ctx, \"cmd.exe\", append([]string{\"/d\", \"/c\"}, argv...)...)\n}\n```\n\nReady to verify the ACP unit tests now.",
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
