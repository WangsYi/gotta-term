package workspace

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcfg"
	"gotta/internal/agentcli"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

type agentCfgState struct {
	targetID       string
	agentID        string
	doc            *agentcfg.Doc
	loading        bool
	saving         bool
	errMsg         string
	statusMsg      string
	showSavedHint  bool
	revealKeys     map[int]bool
	fetchingIdx    int
	newModelBufs   map[int]string
	profiles       []agentcfg.Profile
	profilesLoaded bool
	addingProfile  bool
	newProfileName string
	seq            uint64
}

func (s *agentCfgState) ensureMaps() {
	if s.revealKeys == nil {
		s.revealKeys = map[int]bool{}
	}
	if s.newModelBufs == nil {
		s.newModelBufs = map[int]string{}
	}
}

func (w *Workspace) resolveTargetFSAndHome(targetID, probedHome string) (vfs.FS, string, error) {
	switch {
	case targetID == "" || targetID == "local":
		home := strings.TrimSpace(probedHome)
		if home == "" {
			var err error
			home, err = os.UserHomeDir()
			if err != nil {
				return nil, "", err
			}
		}
		return vfs.Local, home, nil
	case strings.HasPrefix(targetID, "wsl:"):
		distro := strings.TrimPrefix(targetID, "wsl:")
		home := strings.TrimSpace(probedHome)
		if home == "" || home == "~" {
			return vfs.Posix, "", fmt.Errorf("WSL home directory not probed yet")
		}
		if !strings.HasPrefix(home, "//wsl.localhost/") {
			home = "//wsl.localhost/" + distro + "/" + strings.TrimLeft(home, "/")
		}
		return vfs.Posix, home, nil
	case strings.HasPrefix(targetID, "ssh:"):
		host := strings.TrimPrefix(targetID, "ssh:")
		sc, _ := w.pool().Acquire(host, "", nil)
		if sc == nil {
			return nil, "", fmt.Errorf("ssh client unavailable for %s", host)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		err := sc.Dial(ctx, nil)
		cancel()
		if err != nil {
			return nil, "", err
		}
		fsys := w.sshFSFor(host, nil, nil)
		if fsys == nil {
			return nil, "", fmt.Errorf("sshfs unavailable for %s", host)
		}
		home := strings.TrimSpace(probedHome)
		if home == "" || home == "~" {
			h, herr := fsys.Home()
			if herr != nil {
				return nil, "", herr
			}
			home = h
		}
		return fsys, home, nil
	default:
		return vfs.Local, probedHome, nil
	}
}

func (a *AgentsPane) ensureAgentCfgLoaded(sel envTarget, agentID string) {
	if agentID == "" {
		return
	}
	spec, ok := agentcfg.FindSpec(agentID)
	if !ok {
		a.cfg.targetID = sel.ID
		a.cfg.agentID = agentID
		a.cfg.doc = nil
		a.cfg.errMsg = ""
		return
	}
	if !a.cfg.profilesLoaded {
		a.cfg.profilesLoaded = true
		if list, err := agentcfg.LoadProfiles(); err == nil {
			a.cfg.profiles = list
		}
	}
	if a.cfg.targetID == sel.ID && a.cfg.agentID == agentID && (a.cfg.doc != nil || a.cfg.loading || a.cfg.errMsg != "") {
		return
	}
	a.reloadAgentCfg(sel, spec)
}

func (a *AgentsPane) reloadAgentCfg(sel envTarget, spec agentcfg.AgentConfigSpec) {
	a.cfg.ensureMaps()
	a.cfg.seq++
	seq := a.cfg.seq
	a.cfg.targetID = sel.ID
	a.cfg.agentID = spec.AgentID
	a.cfg.loading = true
	a.cfg.errMsg = ""
	a.cfg.statusMsg = ""
	a.cfg.showSavedHint = false
	a.cfg.fetchingIdx = -1
	clear(a.cfg.revealKeys)
	clear(a.cfg.newModelBufs)

	w := a.W
	targetID := sel.ID
	probedHome := sel.Probe.HomeDir
	go func() {
		fsys, home, err := w.resolveTargetFSAndHome(targetID, probedHome)
		var doc *agentcfg.Doc
		if err == nil {
			doc, err = agentcfg.Load(fsys, targetID, home, spec)
		}
		w.post(func() {
			if a.cfg.seq != seq {
				return
			}
			a.cfg.loading = false
			if err != nil {
				a.cfg.errMsg = err.Error()
				a.cfg.doc = nil
			} else {
				a.cfg.doc = doc
			}
			w.changed()
		})
	}()
}

func (a *AgentsPane) saveAgentCfg(sel envTarget) {
	if a.cfg.doc == nil || a.cfg.saving {
		return
	}
	a.cfg.saving = true
	a.cfg.errMsg = ""
	a.cfg.statusMsg = ""
	doc := a.cfg.doc.Clone()
	w := a.W
	targetID := sel.ID
	probedHome := sel.Probe.HomeDir
	go func() {
		fsys, _, err := w.resolveTargetFSAndHome(targetID, probedHome)
		if err == nil {
			err = agentcfg.Save(fsys, doc)
		}
		w.post(func() {
			a.cfg.saving = false
			if err != nil {
				a.cfg.errMsg = err.Error()
				w.say(err.Error())
			} else {
				a.cfg.doc = doc
				a.cfg.statusMsg = i18n.T("gotta.agentcfg.saved")
				a.cfg.showSavedHint = true
				w.say(i18n.T("gotta.agentcfg.saved_toast", doc.Spec.DisplayName))
				// Refresh cached model list for this agent/target.
				if ids := doc.AllModelIDs(); len(ids) > 0 {
					opts := make([]agentcli.ProbedModel, 0, len(ids))
					for _, id := range ids {
						opts = append(opts, agentcli.ProbedModel{ID: id, Name: id})
					}
					w.cacheProbedModels(targetID, doc.Spec.AgentID, opts)
				}
			}
			w.changed()
		})
	}()
}

func (w *Workspace) cacheProbedModels(targetID, agentID string, models []agentcli.ProbedModel) {
	_ = targetID
	_ = agentID
	_ = models
	// Clear cached probes so next picker open refreshes cleanly.
	if w.daemon != nil {
		w.daemon.mu.Lock()
		delete(w.daemon.modelProbed, targetID+"\x00"+agentID)
		w.daemon.mu.Unlock()
	}
}

func (a *AgentsPane) fetchProviderModels(idx int) {
	doc := a.cfg.doc
	if doc == nil || idx < 0 || idx >= len(doc.Providers) || a.cfg.fetchingIdx >= 0 {
		return
	}
	pc := doc.Providers[idx]
	if strings.TrimSpace(pc.BaseURL) == "" {
		a.cfg.errMsg = i18n.T("gotta.agentcfg.missing_base_url")
		a.W.changed()
		return
	}
	a.cfg.fetchingIdx = idx
	a.cfg.errMsg = ""
	a.cfg.statusMsg = i18n.T("gotta.agentcfg.fetching_models")
	seq := a.cfg.seq
	w := a.W
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		found, err := agentcfg.FetchRemoteModels(ctx, pc.BaseURL, pc.APIKey, pc.API)
		cancel()
		w.post(func() {
			if a.cfg.seq != seq {
				return
			}
			a.cfg.fetchingIdx = -1
			if err != nil {
				a.cfg.errMsg = err.Error()
				a.cfg.statusMsg = ""
				w.changed()
				return
			}
			if a.cfg.doc != nil && idx < len(a.cfg.doc.Providers) {
				seen := map[string]bool{}
				for _, m := range a.cfg.doc.Providers[idx].Models {
					seen[m.ID] = true
				}
				added := 0
				for _, fm := range found {
					if !seen[fm.ID] {
						seen[fm.ID] = true
						a.cfg.doc.Providers[idx].Models = append(a.cfg.doc.Providers[idx].Models, fm)
						added++
					}
				}
				a.cfg.statusMsg = i18n.T("gotta.agentcfg.fetched_models", len(found), added)
			}
			w.changed()
		})
	}()
}

func (a *AgentsPane) launchAgentLogin(sel envTarget, ag agentcli.DetectedAgent) {
	spec, _ := agentcfg.FindSpec(ag.Preset.ID)
	bin := ag.Path
	if bin == "" && len(ag.Preset.Binaries) > 0 {
		bin = ag.Preset.Binaries[0]
	}
	cmd := bin
	if len(spec.LoginArgs) > 0 {
		cmd = bin + " " + strings.Join(spec.LoginArgs, " ")
	}
	hint := i18n.T("gotta.agentcfg.login_started", ag.Preset.Name, cmd)
	if spec.LoginHint != "" {
		hint += " (" + spec.LoginHint + ")"
	}
	a.W.say(hint)
	req := LaunchAgentRequest{
		TargetID:   sel.ID,
		AgentID:    ag.Preset.ID,
		BinaryPath: ag.Path,
		Cwd:        a.Cwd,
		Label:      ag.Preset.Name + " Login",
		Placement:  "split-right",
	}
	if len(spec.LoginArgs) > 0 {
		// Launch interactive login in a plain shell on that exact target so
		// OAuth browser URLs / device codes render natively.
		req.AgentID = ""
		req.Prompt = cmd
	}
	a.W.LaunchAgent(req)
}

func (a *AgentsPane) openAgentConfigFile(sel envTarget, doc *agentcfg.Doc) {
	if doc == nil || doc.ConfigPath == "" {
		return
	}
	w := a.W
	targetID := sel.ID
	probedHome := sel.Probe.HomeDir
	path := doc.ConfigPath
	go func() {
		fsys, _, err := w.resolveTargetFSAndHome(targetID, probedHome)
		w.post(func() {
			if err != nil {
				w.say(err.Error())
				return
			}
			if oerr := w.OpenPathFS(fsys, path, 0, 0); oerr != nil {
				w.say(oerr.Error())
			}
		})
	}()
}

func (a *AgentsPane) applyProfile(sel envTarget, prof agentcfg.Profile) {
	w := a.W
	targetID := sel.ID
	probedHome := sel.Probe.HomeDir
	go func() {
		fsys, home, err := w.resolveTargetFSAndHome(targetID, probedHome)
		if err != nil {
			w.post(func() { a.cfg.errMsg = err.Error(); w.changed() })
			return
		}
		applied := 0
		for agentID, entry := range prof.Entries {
			spec, ok := agentcfg.FindSpec(agentID)
			if !ok {
				continue
			}
			doc, lerr := agentcfg.Load(fsys, targetID, home, spec)
			if lerr != nil {
				continue
			}
			changed := false
			if entry.DefaultModel != "" && doc.DefaultModel != entry.DefaultModel {
				doc.DefaultModel = entry.DefaultModel
				changed = true
			}
			if entry.ActiveProvider != "" && doc.ActiveProvider != entry.ActiveProvider {
				doc.ActiveProvider = entry.ActiveProvider
				changed = true
			}
			if changed && agentcfg.Save(fsys, doc) == nil {
				applied++
			}
		}
		w.post(func() {
			a.cfg.statusMsg = i18n.T("gotta.agentcfg.profile_applied", prof.Name, applied)
			if a.cfg.doc != nil {
				a.reloadAgentCfg(sel, a.cfg.doc.Spec)
			}
			w.changed()
		})
	}()
}

func (a *AgentsPane) restartMatchingSessions(sel envTarget, agentID string) {
	w := a.W
	restarted := 0
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if ap, ok := n.Leaf.(*AgentSessionPane); ok && ap != nil {
				if ap.TargetID == sel.ID && strings.EqualFold(ap.AgentID, agentID) {
					w.RestartAgentSession(ap)
					restarted++
				}
			}
		}
	}
	if restarted == 0 {
		w.say(i18n.T("gotta.agentcfg.no_running_sessions"))
	} else {
		w.say(i18n.T("gotta.agentcfg.restarted_sessions", restarted))
	}
}

func (a *AgentsPane) envModelConfigCard(c *ui.Context, u *ui.Theme, sel envTarget, agentID string) {
	if agentID == "" {
		ui.Box(c).Size(0, 0)
		return
	}
	spec, ok := agentcfg.FindSpec(agentID)
	if !ok {
		ui.Box(c).Size(0, 0)
		return
	}
	a.ensureAgentCfgLoaded(sel, agentID)
	a.cfg.ensureMaps()

	var detected agentcli.DetectedAgent
	for _, ag := range sel.Probe.Agents {
		if ag.Preset.ID == agentID {
			detected = ag
			break
		}
	}
	if detected.Preset.ID == "" {
		if p, found := agentcli.FindPreset(agentID); found {
			detected.Preset = p
		}
	}

	st := theme.CurrentStyle()
	card := ui.Column(c).FillWidth().Padding(16, 18).Gap(12)
	card = applyCardChrome(card, u, st, u.Surface)
	card.Children(func() {
		// Header: icon + title + auth badge + Login / Open File / Reload / Save
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ForAgent(spec.AgentID)).Size(16, 16).TextColor(u.Accent).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("gotta.agentcfg.title", spec.DisplayName)).
						FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).TextColor(u.Text).SingleLine()
					if a.cfg.doc != nil && a.cfg.doc.AuthConfigured {
						ui.Row(c).Padding(1, 6).Radius(5).Background(theme.StatusDone(u).Alpha(0.14)).Shrink(0).Children(func() {
							ui.Text(c, i18n.T("gotta.agentcfg.auth_ok")).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(theme.StatusDone(u)).SingleLine()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
				})
				pathTxt := spec.ConfigRelPath
				if a.cfg.doc != nil && a.cfg.doc.ConfigPath != "" {
					pathTxt = a.cfg.doc.ConfigPath
				}
				ui.Text(c, pathTxt).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted).SingleLine().Ellipsis("…")
			})

			deltaGhostBtn(c, u, i18n.T("gotta.agentcfg.login"), false, func() {
				a.launchAgentLogin(sel, detected)
			})
			deltaGhostBtn(c, u, i18n.T("gotta.agentcfg.open_file"), a.cfg.doc == nil, func() {
				a.openAgentConfigFile(sel, a.cfg.doc)
			})
			pBtn := ui.Box(c).Size(26, 26).Radius(6).Center().Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.agentcfg.reload")).Label(i18n.T("gotta.agentcfg.reload"))
			if pBtn.Hovered() {
				pBtn = pBtn.Background(theme.PillHover(u))
			}
			pBtn.OnClick(func() { a.reloadAgentCfg(sel, spec) }).Children(func() {
				ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(u.TextMuted)
			})
			if spec.SupportsStructuredEditor() && a.cfg.doc != nil {
				saveLbl := i18n.T("gotta.agentcfg.save")
				if a.cfg.saving {
					saveLbl = i18n.T("gotta.agentcfg.saving")
				}
				sb := ui.Row(c).Height(26).Padding(0, 12).Radius(6).
					Background(u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if a.cfg.saving {
					sb = sb.Background(u.Accent.Alpha(0.5))
				} else if sb.Hovered() {
					sb = sb.Background(u.Accent.Alpha(0.88))
				}
				sb.OnClick(func() { a.saveAgentCfg(sel) }).Children(func() {
					ui.Text(c, saveLbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
						TextColor(u.AccentText).SingleLine()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		})

		// Magpie-style global Profiles strip
		a.renderProfilesStrip(c, u, sel, spec)

		// Per-provider OAuth / API-key auth entries (Pi, OpenCode, Kimi, Claude, Codex, Gemini, etc.)
		a.renderAuthEntriesStrip(c, u, sel, detected)

		// Inline loading / error / saved status strip
		switch {
		case a.cfg.loading:
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Size(12, 12).TextColor(u.Accent)
				ui.Text(c, i18n.T("gotta.agentcfg.loading")).FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			})
		case a.cfg.errMsg != "":
			ui.Row(c).FillWidth().Padding(7, 10).Radius(6).Background(theme.RiskDestructiveBg(u)).Children(func() {
				ui.Text(c, a.cfg.errMsg).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.RiskDestructiveFg(u)).Wrap()
			})
		case a.cfg.statusMsg != "":
			ui.Row(c).FillWidth().Padding(6, 10).Gap(8).Radius(6).Background(theme.StatusDone(u).Alpha(0.12)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, a.cfg.statusMsg).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.StatusDone(u)).Grow(1).MinWidth(0)
				if a.cfg.showSavedHint {
					a.cardMiniAction(c, u, i18n.T("gotta.agentcfg.restart_sessions"), u.Accent, func() {
						a.restartMatchingSessions(sel, spec.AgentID)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
		}

		doc := a.cfg.doc
		if doc == nil {
			return
		}
		if spec.LoginHint != "" {
			ui.Text(c, i18n.T("gotta.agentcfg.login_hint_fmt", spec.DisplayName, spec.LoginHint)).
				FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted)
		}
		if !spec.SupportsStructuredEditor() {
			ui.Text(c, i18n.T("gotta.agentcfg.raw_only_hint")).
				FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			return
		}

		// Default Model row
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.agentcfg.default_model")).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(u.TextMuted).Width(76).Shrink(0)
			ui.TextInput(c, &doc.DefaultModel).Grow(1).MinWidth(120).Height(26).Padding(2, 8).Radius(6).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder("provider/model-id").
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			if ids := doc.AllModelIDs(); len(ids) > 1 {
				pickBtn := ui.Row(c).Height(26).Padding(0, 8).Gap(4).Radius(6).
					Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if pickBtn.Hovered() {
					pickBtn = pickBtn.Background(theme.PillHover(u))
				}
				pickBtn.PopoverMenuButton(func(m *ui.Menu) {
					for _, id := range ids {
						id := id
						if m.Item(id).Checked(doc.DefaultModel == id).Chosen() {
							doc.DefaultModel = id
							a.W.changed()
						}
					}
				}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd}).Children(func() {
					ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.TextMuted)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		})

		// Providers header + Add Provider Preset button
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.agentcfg.providers")).FontSize(fonts.Scale(fonts.SizeCaption)).
				FontWeight(600).TextColor(u.Text).SingleLine()
			ui.Text(c, fmt.Sprintf("%d", len(doc.Providers))).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).SingleLine()
			ui.Spacer(c)
			addBtn := ui.Row(c).Height(24).Padding(0, 9).Gap(4).Radius(6).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if addBtn.Hovered() {
				addBtn = addBtn.Background(theme.PillHover(u))
			}
			addBtn.PopoverMenuButton(func(m *ui.Menu) {
				for _, pre := range agentcfg.ProviderPresets() {
					pre := pre
					if m.Item(pre.Name + " (" + pre.ID + ")").Chosen() {
						id := pre.ID
						// Avoid colliding with an existing provider ID on multi-provider agents.
						if spec.SupportsMulti {
							exists := false
							for _, ep := range doc.Providers {
								if ep.ID == id {
									exists = true
									break
								}
							}
							if exists {
								id = fmt.Sprintf("%s-%d", pre.ID, len(doc.Providers)+1)
							}
							doc.Providers = append(doc.Providers, agentcfg.ProviderConfig{
								ID:      id,
								Name:    pre.Name,
								BaseURL: pre.BaseURL,
								API:     pre.API,
								EnvKey:  pre.EnvKey,
							})
						} else {
							doc.Providers = []agentcfg.ProviderConfig{{
								ID:      pre.ID,
								Name:    pre.Name,
								BaseURL: pre.BaseURL,
								API:     pre.API,
								EnvKey:  pre.EnvKey,
							}}
						}
						a.W.changed()
					}
				}
			}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd}).Children(func() {
				ui.Icon(c, icons.Plus).Size(11, 11).TextColor(u.TextMuted)
				ui.Text(c, i18n.T("gotta.agentcfg.add_provider")).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.Text).SingleLine()
			})
		})

		// Provider cards
		for i := range doc.Providers {
			a.renderProviderEditorCard(c, u, doc, i)
		}
		if len(doc.Providers) == 0 {
			ui.Text(c, i18n.T("gotta.agentcfg.no_providers")).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted)
		}
	})
}

func (a *AgentsPane) removeAuthEntry(sel envTarget, provider string) {
	if a.cfg.doc == nil {
		return
	}
	doc := a.cfg.doc.Clone()
	w := a.W
	targetID := sel.ID
	probedHome := sel.Probe.HomeDir
	go func() {
		fsys, _, err := w.resolveTargetFSAndHome(targetID, probedHome)
		if err == nil {
			err = agentcfg.RemoveAuthProvider(fsys, doc, provider)
		}
		w.post(func() {
			if err != nil {
				a.cfg.errMsg = err.Error()
			} else {
				a.cfg.doc = doc
				a.cfg.statusMsg = i18n.T("gotta.agentcfg.auth_removed", provider)
			}
			w.changed()
		})
	}()
}

func (a *AgentsPane) renderAuthEntriesStrip(c *ui.Context, u *ui.Theme, sel envTarget, detected agentcli.DetectedAgent) {
	doc := a.cfg.doc
	if doc == nil || len(doc.AuthEntries) == 0 {
		ui.Box(c).Size(0, 0)
		return
	}
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		const perRow = 3
		for off := 0; off < len(doc.AuthEntries); off += perRow {
			end := min(off+perRow, len(doc.AuthEntries))
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				if off == 0 {
					ui.Icon(c, icons.Lock).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
				} else {
					ui.Box(c).Size(11, 11).Shrink(0)
				}
				for _, ae := range doc.AuthEntries[off:end] {
					ae := ae
					dotCol := theme.StatusDone(u)
					if ae.Expired {
						dotCol = theme.StatusBlocked(u)
					}
					typLbl := "OAuth"
					if ae.Type == "api_key" {
						typLbl = "Key"
					} else if ae.Type == "token" {
						typLbl = "Token"
					}
					pillText := ae.Provider + " · " + typLbl
					if ae.Expired {
						pillText += " · " + i18n.T("gotta.agentcfg.auth_expired")
					}
					tip := pillText
					if ae.Account != "" {
						tip += "\n" + ae.Account
					}
					if ae.ExpiresAt > 0 {
						tip += "\n" + time.UnixMilli(ae.ExpiresAt).Format("2006-01-02 15:04")
					}
					pill := ui.Row(c).Height(22).Padding(0, 7).Gap(5).Radius(5).
						Background(dotCol.Alpha(0.11)).Border(1, dotCol.Alpha(0.28)).
						AlignItems(ui.Center).Shrink(1).MinWidth(0).Tooltip(tip)
					pill.Children(func() {
						ui.Box(c).Size(5, 5).Radius(3).Background(dotCol).Shrink(0)
						ui.Text(c, pillText).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							TextColor(u.Text).SingleLine().Ellipsis("…")
						if ae.Expired {
							reBtn := ui.Box(c).Size(14, 14).Center().Cursor(ui.CursorPointer).Shrink(0).
								Tooltip(i18n.T("gotta.agentcfg.auth_relogin")).
								OnClick(func() { a.launchAgentLogin(sel, detected) })
							reBtn.Children(func() {
								ui.Icon(c, icons.Refresh).Size(9, 9).TextColor(dotCol)
							})
						} else {
							ui.Box(c).Size(0, 0)
						}
						if ae.Removable {
							rmBtn := ui.Box(c).Size(14, 14).Center().Cursor(ui.CursorPointer).Shrink(0).
								Tooltip(i18n.T("gotta.agentcfg.auth_remove", ae.Provider)).
								OnClick(func() { a.removeAuthEntry(sel, ae.Provider) })
							rmBtn.Children(func() {
								ui.Text(c, "×").FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted)
							})
						} else {
							ui.Box(c).Size(0, 0)
						}
					})
				}
				ui.Spacer(c)
			})
		}
	})
}

func (a *AgentsPane) renderProfilesStrip(c *ui.Context, u *ui.Theme, sel envTarget, spec agentcfg.AgentConfigSpec) {
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icons.Bookmark).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
		for _, prof := range a.cfg.profiles {
			prof := prof
			chip := ui.Row(c).Height(22).Padding(0, 8).Gap(4).Radius(5).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.agentcfg.apply_profile_tip", prof.Name))
			if chip.Hovered() {
				chip = chip.Background(theme.PillHover(u))
			}
			chip.OnClick(func() { a.applyProfile(sel, prof) }).Children(func() {
				ui.Text(c, prof.Name).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.Text).SingleLine()
			})
		}
		if a.cfg.addingProfile {
			ui.TextInput(c, &a.cfg.newProfileName).Width(130).Height(22).Padding(1, 6).Radius(5).
				FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				Placeholder(i18n.T("gotta.agentcfg.profile_name_ph")).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
				AutoFocus().
				OnSubmit(func() {
					name := strings.TrimSpace(a.cfg.newProfileName)
					if name != "" && a.cfg.doc != nil {
						entry := agentcfg.ProfileEntry{
							DefaultModel:   a.cfg.doc.DefaultModel,
							ActiveProvider: a.cfg.doc.ActiveProvider,
						}
						prof := agentcfg.Profile{Name: name, Entries: map[string]agentcfg.ProfileEntry{spec.AgentID: entry}}
						for _, existing := range a.cfg.profiles {
							if strings.EqualFold(existing.Name, name) {
								merged := map[string]agentcfg.ProfileEntry{}
								for k, v := range existing.Entries {
									merged[k] = v
								}
								merged[spec.AgentID] = entry
								prof.Entries = merged
							}
						}
						if err := agentcfg.SaveProfile(prof); err == nil {
							if list, lerr := agentcfg.LoadProfiles(); lerr == nil {
								a.cfg.profiles = list
							}
							a.cfg.statusMsg = i18n.T("gotta.agentcfg.profile_saved", name)
						}
					}
					a.cfg.addingProfile = false
					a.cfg.newProfileName = ""
					a.W.changed()
				}).
				OnShortcut(0, ui.KeyEscape, func() {
					a.cfg.addingProfile = false
					a.cfg.newProfileName = ""
					a.W.changed()
				})
		} else {
			addP := ui.Row(c).Height(22).Padding(0, 7).Gap(3).Radius(5).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if addP.Hovered() {
				addP = addP.Background(theme.PillHover(u))
			}
			addP.OnClick(func() {
				a.cfg.addingProfile = true
				a.W.changed()
			}).Children(func() {
				ui.Icon(c, icons.Plus).Size(10, 10).TextColor(u.TextMuted)
				ui.Text(c, i18n.T("gotta.agentcfg.save_profile")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted).SingleLine()
			})
		}
	})
}

func (a *AgentsPane) renderProviderEditorCard(c *ui.Context, u *ui.Theme, doc *agentcfg.Doc, idx int) {
	pc := &doc.Providers[idx]
	reveal := a.cfg.revealKeys[idx]
	fetching := a.cfg.fetchingIdx == idx

	ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Radius(8).
		Background(theme.SidebarBg(u)).Border(1, theme.ChromeDivider(u)).Children(func() {
		// Row 1: Provider ID + API protocol selector + Fetch /v1/models + Delete
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &pc.ID).Width(116).Height(24).Padding(2, 7).Radius(5).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder("provider-id").
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			apiBtn := ui.Row(c).Height(24).Padding(0, 8).Gap(4).Radius(5).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if apiBtn.Hovered() {
				apiBtn = apiBtn.Background(theme.PillHover(u))
			}
			apiLbl := pc.API
			if apiLbl == "" {
				apiLbl = "openai-completions"
			}
			apiBtn.PopoverMenuButton(func(m *ui.Menu) {
				for _, api := range agentcfg.KnownAPIs() {
					api := api
					if m.Item(api).Checked(pc.API == api).Chosen() {
						pc.API = api
						a.W.changed()
					}
				}
			}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomStart, Self: ui.AnchorTopStart}).Children(func() {
				ui.Text(c, apiLbl).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
				ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted)
			})
			if ae, hasAuth := doc.HasOAuthFor(pc.ID); hasAuth {
				dot := theme.StatusDone(u)
				lbl := "OAuth"
				if ae.Type == "api_key" {
					lbl = "Key"
				}
				if ae.Expired {
					dot = theme.StatusBlocked(u)
					lbl += " · " + i18n.T("gotta.agentcfg.auth_expired")
				}
				ui.Row(c).Height(20).Padding(0, 6).Gap(4).Radius(5).Background(dot.Alpha(0.14)).
					AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Box(c).Size(5, 5).Radius(3).Background(dot)
					ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
						TextColor(dot).SingleLine()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Spacer(c)
			fetchLbl := i18n.T("gotta.agentcfg.fetch_models")
			if fetching {
				fetchLbl = i18n.T("gotta.agentcfg.fetching_models")
			}
			deltaGhostBtn(c, u, fetchLbl, fetching, func() { a.fetchProviderModels(idx) })
			delBtn := ui.Box(c).Size(22, 22).Radius(5).Center().Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.agentcfg.remove_provider")).Label(i18n.T("gotta.agentcfg.remove_provider"))
			if delBtn.Hovered() {
				delBtn = delBtn.Background(theme.RiskDestructiveBg(u))
			}
			delBtn.OnClick(func() {
				doc.Providers = append(doc.Providers[:idx], doc.Providers[idx+1:]...)
				a.W.changed()
			}).Children(func() {
				ui.Icon(c, icons.Trash).Size(11, 11).TextColor(u.TextMuted)
			})
		})

		// Row 2: Base URL + masked API Key
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &pc.BaseURL).Grow(1).MinWidth(140).Height(24).Padding(2, 7).Radius(5).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder("https://api.example.com/v1").
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			keyInp := ui.TextInput(c, &pc.APIKey).Width(170).Height(24).Padding(2, 7).Radius(5).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder("API Key / $ENV_KEY").
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			if !reveal {
				keyInp.Password()
			}
			eyeBtn := ui.Box(c).Size(22, 22).Radius(5).Center().Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.agentcfg.toggle_key"))
			if eyeBtn.Hovered() {
				eyeBtn = eyeBtn.Background(theme.PillHover(u))
			}
			eyeBtn.OnClick(func() {
				a.cfg.revealKeys[idx] = !reveal
				a.W.changed()
			}).Children(func() {
				ic := icons.Lock
				col := u.TextMuted
				if reveal {
					col = u.Accent
				}
				ui.Icon(c, ic).Size(11, 11).TextColor(col)
			})
		})

		// Row 3: Model list chips + inline add model input
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			shown := min(len(pc.Models), 6)
			for mi := 0; mi < shown; mi++ {
				mi := mi
				me := pc.Models[mi]
				fullID := me.ID
				if doc.Spec.SupportsMulti && pc.ID != "" && !strings.Contains(fullID, "/") {
					fullID = pc.ID + "/" + me.ID
				}
				isDef := doc.DefaultModel == fullID || doc.DefaultModel == me.ID
				bg := theme.InputBg(u)
				bd := theme.ChromeDivider(u)
				fg := u.TextMuted
				if isDef {
					bg = u.Accent.Alpha(0.16)
					bd = u.Accent.Alpha(0.5)
					fg = u.Accent
				}
				chip := ui.Row(c).Height(21).Padding(0, 6).Gap(4).Radius(5).
					Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(1).MinWidth(0).
					Tooltip(i18n.T("gotta.agentcfg.set_default_tip"))
				chip.OnClick(func() {
					doc.DefaultModel = fullID
					a.W.changed()
				}).Children(func() {
					ui.Text(c, me.ID).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(fg).SingleLine().Ellipsis("…")
					rm := ui.Box(c).Size(12, 12).Center().Cursor(ui.CursorPointer).Shrink(0).OnClick(func() {
						pc.Models = append(pc.Models[:mi], pc.Models[mi+1:]...)
						a.W.changed()
					})
					rm.Children(func() {
						ui.Text(c, "×").FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted)
					})
				})
			}
			if len(pc.Models) > shown {
				ui.Text(c, fmt.Sprintf("+%d", len(pc.Models)-shown)).
					FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).Shrink(0)
			}
			ui.Spacer(c)
			buf := a.cfg.newModelBufs[idx]
			ui.TextInput(c, &buf).Width(130).Height(22).Padding(1, 6).Radius(5).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				Placeholder(i18n.T("gotta.agentcfg.add_model_ph")).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
				OnChange(func() { a.cfg.newModelBufs[idx] = buf }).
				OnSubmit(func() {
					mid := strings.TrimSpace(a.cfg.newModelBufs[idx])
					if mid != "" {
						pc.Models = append(pc.Models, agentcfg.ModelEntry{ID: mid, Name: mid})
						a.cfg.newModelBufs[idx] = ""
						a.W.changed()
					}
				})
		})
	})
}
