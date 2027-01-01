package workspace

import (
	"context"
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcfg"
	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/gateway"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/theme"
)

type poolUIState struct {
	loaded        bool
	expanded      bool
	showPicker    bool
	pickerQuery   string
	portBuf       string
	statusMsg     string
	errMsg        string
	selectedIdx   int
	modelQuery    string
	revealToken   bool
	showCatalog   bool
	fetchingIdx   int
	revealKeys    map[int]bool
	newModelBufs  map[int]string
	roleBufs        map[string]*string
	roleBufPool     *agentcfg.PoolConfig
	quotas          map[string]gateway.ProviderQuota
	quotasLoading   bool
	quotasAutoRan   bool
	quotasFetchedAt time.Time
}

func (s *poolUIState) ensureMaps() {
	if s.revealKeys == nil {
		s.revealKeys = map[int]bool{}
	}
	if s.newModelBufs == nil {
		s.newModelBufs = map[int]string{}
	}
	if s.roleBufs == nil {
		s.roleBufs = map[string]*string{}
	}
	if s.quotas == nil {
		s.quotas = map[string]gateway.ProviderQuota{}
	}
	if !s.loaded {
		s.fetchingIdx = -1
	}
}

func (s *poolUIState) roleBuf(pool *agentcfg.PoolConfig, slot string) *string {
	s.ensureMaps()
	cur := pool.RoleModel(slot)
	p, ok := s.roleBufs[slot]
	if !ok {
		v := cur
		p = &v
		s.roleBufs[slot] = p
		return p
	}
	if s.roleBufPool != pool {
		*p = cur
	}
	return p
}

func (w *Workspace) ensureGlobalPool() *agentcfg.PoolConfig {
	w.gwMu.Lock()
	needApply := false
	if w.gwPool == nil {
		p, err := agentcfg.LoadPool()
		if err != nil || p == nil {
			p = &agentcfg.PoolConfig{}
			p.Normalize()
		}
		w.gwPool = p
	}
	if w.gwSrv == nil {
		w.gwSrv = gateway.New(w.gwPool)
		needApply = w.gwPool.Gateway.Enabled
	}
	p := w.gwPool
	srv := w.gwSrv
	w.gwMu.Unlock()
	if needApply {
		_ = srv.Apply(p)
	}
	return p
}

// StartGateway ensures the local loopback gateway is running whenever enabled
// in providers.json, retrying briefly if the previous Gotta instance is still
// releasing the port during an update/relaunch.
func (w *Workspace) StartGateway() {
	if w == nil {
		return
	}
	p := w.ensureGlobalPool()
	if !p.Gateway.Enabled {
		return
	}
	w.gwMu.Lock()
	srv := w.gwSrv
	if srv == nil || srv.Running() {
		w.gwMu.Unlock()
		return
	}
	w.gwMu.Unlock()
	if err := srv.Apply(p); err == nil {
		return
	}
	w.gwMu.Lock()
	if w.gwRetryStop != nil || w.gwSrv != srv || srv.Running() || w.gwPool == nil || !w.gwPool.Gateway.Enabled {
		w.gwMu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	w.gwRetryStop = stopCh
	w.gwMu.Unlock()

	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		defer func() {
			w.gwMu.Lock()
			if w.gwRetryStop == stopCh {
				w.gwRetryStop = nil
			}
			w.gwMu.Unlock()
		}()
		for attempt := 0; attempt < 20; attempt++ {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
			}
			w.gwMu.Lock()
			curPool := w.gwPool
			curSrv := w.gwSrv
			w.gwMu.Unlock()
			if curPool == nil || !curPool.Gateway.Enabled || curSrv == nil || curSrv.Running() {
				return
			}
			if err := curSrv.Apply(curPool); err == nil {
				w.post(func() { w.changed() })
				return
			}
		}
	}()
}

// StopGateway cancels any pending gateway bind retry and stops the loopback listener.
func (w *Workspace) StopGateway() {
	if w == nil {
		return
	}
	w.gwMu.Lock()
	if w.gwRetryStop != nil {
		close(w.gwRetryStop)
		w.gwRetryStop = nil
	}
	srv := w.gwSrv
	w.gwMu.Unlock()
	if srv != nil {
		_ = srv.Stop()
	}
}

func (w *Workspace) gatewaySnapshot() gateway.Snapshot {
	w.ensureGlobalPool()
	w.gwMu.Lock()
	srv := w.gwSrv
	w.gwMu.Unlock()
	if srv == nil {
		return gateway.Snapshot{}
	}
	return srv.Snapshot()
}

func (w *Workspace) saveAndApplyGlobalPool(p *agentcfg.PoolConfig) error {
	if p == nil {
		return fmt.Errorf("nil pool")
	}
	p.Normalize()
	if err := agentcfg.SavePool(p); err != nil {
		return err
	}
	w.gwMu.Lock()
	w.gwPool = p
	if w.gwSrv == nil {
		w.gwSrv = gateway.New(p)
	}
	srv := w.gwSrv
	w.gwMu.Unlock()
	return srv.Apply(p)
}

func (a *AgentsPane) refreshPoolQuotas(force bool) {
	a.poolUI.ensureMaps()
	if a.poolUI.quotasLoading {
		return
	}
	a.W.ensureGlobalPool()
	a.W.gwMu.Lock()
	srv := a.W.gwSrv
	a.W.gwMu.Unlock()
	if srv == nil {
		return
	}
	a.poolUI.quotasLoading = true
	a.poolUI.quotasAutoRan = true
	w := a.W
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		res := srv.QueryAllQuotas(ctx, force)
		cancel()
		w.post(func() {
			a.poolUI.ensureMaps()
			m := make(map[string]gateway.ProviderQuota, len(res))
			for _, q := range res {
				m[strings.ToLower(strings.TrimSpace(q.ProviderID))] = q
			}
			a.poolUI.quotas = m
			a.poolUI.quotasFetchedAt = time.Now()
			a.poolUI.quotasLoading = false
			w.changed()
		})
	}()
	w.changed()
}

func (a *AgentsPane) maybeAutoRefreshQuotas(pool *agentcfg.PoolConfig) {
	if pool == nil || len(pool.Providers) == 0 || a.poolUI.quotasLoading || flag.Lookup("test.v") != nil {
		return
	}
	if !a.poolUI.quotasAutoRan || time.Since(a.poolUI.quotasFetchedAt) > 2*time.Minute {
		a.refreshPoolQuotas(false)
	}
}

func (a *AgentsPane) ensurePoolUIState() *agentcfg.PoolConfig {
	a.poolUI.ensureMaps()
	pool := a.W.ensureGlobalPool()
	if !a.poolUI.loaded {
		a.poolUI.loaded = true
		a.poolUI.portBuf = strconv.Itoa(pool.Gateway.Port)
	}
	return pool
}

func (a *AgentsPane) syncAllAgentsToPool(sel envTarget) {
	pool := a.ensurePoolUIState().Clone()
	specs := agentcfg.BuiltinSpecs()
	w := a.W
	targetID := sel.ID
	probedHome := sel.Probe.HomeDir
	a.poolUI.errMsg = ""
	a.poolUI.statusMsg = ""
	go func() {
		fsys, home, err := w.resolveTargetFSAndHome(targetID, probedHome)
		synced := 0
		var firstErr error
		syncedDocs := map[string]*agentcfg.Doc{}
		if err != nil {
			firstErr = err
		} else {
			for _, sp := range specs {
				mode := pool.ModeFor(sp.AgentID)
				if mode == agentcfg.ModeNative {
					continue
				}
				if doc, serr := agentcfg.SyncAgentToPool(fsys, targetID, home, sp, pool, mode); serr != nil {
					if firstErr == nil {
						firstErr = fmt.Errorf("%s: %w", sp.DisplayName, serr)
					}
				} else {
					synced++
					syncedDocs[sp.AgentID] = doc
				}
			}
		}
		w.post(func() {
			for aid, doc := range syncedDocs {
				var opts []agentproto.ModelOption
				defM := ""
				if doc != nil {
					defM = doc.DefaultModel
					for _, it := range doc.ModelOptionsGrouped() {
						lbl := it.Name
						if lbl == "" {
							lbl = it.Label
						}
						opts = append(opts, agentproto.ModelOption{
							ID:       it.ID,
							Name:     lbl,
							Provider: firstNonEmptyText(it.GroupName, it.GroupID),
						})
					}
				}
				w.notifyAgentConfigUpdated(targetID, aid, opts, defM)
			}
			if firstErr != nil {
				a.poolUI.errMsg = firstErr.Error()
			} else if synced == 0 {
				a.poolUI.statusMsg = i18n.T("gotta.pool.sync_none")
			} else {
				a.poolUI.statusMsg = i18n.T("gotta.pool.synced_fmt", synced)
				if a.cfg.agentID != "" && pool.ModeFor(a.cfg.agentID) != agentcfg.ModeNative {
					if sp, ok := agentcfg.FindSpec(a.cfg.agentID); ok {
						a.reloadAgentCfg(sel, sp)
					}
				}
			}
			w.changed()
		})
	}()
}

func (a *AgentsPane) switchAgentPoolMode(sel envTarget, spec agentcfg.AgentConfigSpec, mode string) {
	pool := a.ensurePoolUIState()
	pool.SetMode(spec.AgentID, mode)
	if mode == agentcfg.ModeGateway && !pool.Gateway.Enabled {
		pool.Gateway.Enabled = true
	}
	if err := a.W.saveAndApplyGlobalPool(pool); err != nil {
		a.cfg.errMsg = err.Error()
		a.W.changed()
		return
	}
	if mode == agentcfg.ModeNative {
		a.cfg.statusMsg = i18n.T("gotta.pool.saved")
		a.W.changed()
		return
	}
	cp := pool.Clone()
	w := a.W
	targetID := sel.ID
	probedHome := sel.Probe.HomeDir
	go func() {
		fsys, home, err := w.resolveTargetFSAndHome(targetID, probedHome)
		var synced *agentcfg.Doc
		if err == nil {
			synced, err = agentcfg.SyncAgentToPool(fsys, targetID, home, spec, cp, mode)
		}
		w.post(func() {
			if err != nil {
				a.cfg.errMsg = err.Error()
			} else {
				a.cfg.doc = synced
				a.cfg.statusMsg = i18n.T("gotta.pool.synced_fmt", 1)
				a.cfg.showSavedHint = true
				var opts []agentproto.ModelOption
				defM := ""
				if synced != nil {
					defM = synced.DefaultModel
					for _, it := range synced.ModelOptionsGrouped() {
						lbl := it.Name
						if lbl == "" {
							lbl = it.Label
						}
						opts = append(opts, agentproto.ModelOption{
							ID:       it.ID,
							Name:     lbl,
							Provider: firstNonEmptyText(it.GroupName, it.GroupID),
						})
					}
				}
				w.notifyAgentConfigUpdated(targetID, spec.AgentID, opts, defM)
			}
			w.changed()
		})
	}()
}

func (a *AgentsPane) envGlobalPoolCard(c *ui.Context, u *ui.Theme, sel envTarget) {
	pool := a.ensurePoolUIState()
	snap := a.W.gatewaySnapshot()
	_, _, totalPresets := agentcfg.CatalogMeta()

	st := theme.CurrentStyle()
	card := ui.Column(c).FillWidth().Padding(14, 16).Gap(10)
	card = applyCardChrome(card, u, st, u.Surface)
	card.Children(func() {
		// Header row: title + stats + gateway toggle + expand/sync/save
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("gotta.pool.title")).
						FontSize(fonts.Scale(fonts.SizeItem)).FontWeight(600).TextColor(u.Text).SingleLine()
					ui.Row(c).Padding(1, 6).Radius(5).Background(u.Accent.Alpha(0.12)).Shrink(0).Children(func() {
						ui.Text(c, i18n.T("gotta.pool.summary_fmt", len(pool.Providers), pool.TotalModels())).
							FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.Accent).SingleLine()
					})
				})
				if snap.Running && snap.Origin != "" {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ep := snap.Origin + "/v1"
						epBtn := ui.Row(c).Gap(4).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
							Tooltip(i18n.T("gotta.proto.copy"))
						epBtn.OnClick(func() {
							a.W.svc.WriteClipboard(ep)
							a.poolUI.statusMsg = i18n.T("gotta.pool.gateway_copied")
							a.W.changed()
						}).Children(func() {
							ui.Box(c).Size(6, 6).Radius(3).Background(theme.StatusDone(u))
							ui.Text(c, ep).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								TextColor(theme.StatusDone(u)).SingleLine()
						})
						ui.Text(c, i18n.T("gotta.pool.gateway_reqs_fmt", snap.TotalReqs)).
							FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
					})
				} else if snap.LastError != "" {
					ui.Text(c, snap.LastError).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(theme.RiskDestructiveFg(u)).SingleLine().Ellipsis("…")
				} else {
					ui.Text(c, i18n.T("gotta.pool.empty_hint")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(u.TextMuted).SingleLine().Ellipsis("…")
				}
			})

			// Gateway ON/OFF pill button
			gwBg := theme.InputBg(u)
			gwBd := theme.CardBorder(u)
			gwFg := u.TextMuted
			gwLbl := i18n.T("gotta.pool.gateway_off")
			if pool.Gateway.Enabled && snap.Running {
				gwBg = theme.StatusDone(u).Alpha(0.14)
				gwBd = theme.StatusDone(u).Alpha(0.45)
				gwFg = theme.StatusDone(u)
				gwLbl = i18n.T("gotta.pool.gateway_on")
			}
			gwBtn := ui.Row(c).Height(26).Padding(0, 9).Gap(5).Radius(6).
				Background(gwBg).Border(1, gwBd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if gwBtn.Hovered() {
				gwBtn = gwBtn.Background(gwBg.Mix(u.Text, 0.08))
			}
			gwBtn.OnClick(func() {
				pool.Gateway.Enabled = !pool.Gateway.Enabled
				if p, err := strconv.Atoi(strings.TrimSpace(a.poolUI.portBuf)); err == nil && p > 0 && p <= 65535 {
					pool.Gateway.Port = p
				}
				if err := a.W.saveAndApplyGlobalPool(pool); err != nil {
					a.poolUI.errMsg = err.Error()
				} else {
					a.poolUI.errMsg = ""
				}
				a.W.changed()
			}).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(gwFg)
				ui.Text(c, gwLbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
					TextColor(gwFg).SingleLine()
			})

			deltaGhostBtn(c, u, i18n.T("gotta.pool.sync_all"), false, func() {
				a.syncAllAgentsToPool(sel)
			})
			expLbl := i18n.T("gotta.pool.expand")
			if a.poolUI.expanded {
				expLbl = i18n.T("gotta.pool.collapse")
			}
			deltaGhostBtn(c, u, expLbl, false, func() {
				a.poolUI.expanded = !a.poolUI.expanded
				a.W.changed()
			})
		})

		if a.poolUI.errMsg != "" {
			ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(theme.RiskDestructiveBg(u)).Children(func() {
				ui.Text(c, a.poolUI.errMsg).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.RiskDestructiveFg(u)).Wrap()
			})
		} else if a.poolUI.statusMsg != "" {
			ui.Row(c).FillWidth().Padding(6, 10).Radius(6).Background(theme.StatusDone(u).Alpha(0.12)).Children(func() {
				ui.Text(c, a.poolUI.statusMsg).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(theme.StatusDone(u)).Wrap()
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		if !a.poolUI.expanded {
			return
		}

		// Controls row: Default model + Port + Add Provider 333 + Save
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.agentcfg.default_model")).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(u.TextMuted).SingleLine().Shrink(0)
			ui.TextInput(c, &pool.DefaultModel).Grow(1).MinWidth(120).Height(26).Padding(2, 8).Radius(6).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder("provider/model-id").
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			ui.Text(c, i18n.T("gotta.pool.gateway_port")).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).SingleLine().Shrink(0)
			ui.TextInput(c, &a.poolUI.portBuf).Width(64).Height(26).Padding(2, 6).Radius(6).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			addBtn := ui.Row(c).Height(26).Padding(0, 9).Gap(4).Radius(6).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if a.poolUI.showPicker {
				addBtn = addBtn.Background(u.Accent.Alpha(0.14)).Border(1, u.Accent.Alpha(0.5))
			} else if addBtn.Hovered() {
				addBtn = addBtn.Background(theme.PillHover(u))
			}
			addBtn.OnClick(func() {
				a.poolUI.showPicker = !a.poolUI.showPicker
				if !a.poolUI.showPicker {
					a.poolUI.pickerQuery = ""
				}
				a.W.changed()
			}).Children(func() {
				ui.Icon(c, icons.Plus).Size(11, 11).TextColor(u.TextMuted)
				ui.Text(c, i18n.T("gotta.agentcfg.add_provider")).FontSize(fonts.Scale(fonts.SizeBadge)).
					TextColor(u.Text).SingleLine()
				if totalPresets > 0 {
					ui.Text(c, fmt.Sprintf("%d", totalPresets)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(u.TextMuted).SingleLine()
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
			saveBtn := ui.Row(c).Height(26).Padding(0, 12).Radius(6).Background(u.Accent).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if saveBtn.Hovered() {
				saveBtn = saveBtn.Background(u.Accent.Alpha(0.88))
			}
			saveBtn.OnClick(func() {
				if p, err := strconv.Atoi(strings.TrimSpace(a.poolUI.portBuf)); err == nil && p > 0 && p <= 65535 {
					pool.Gateway.Port = p
				}
				if err := a.W.saveAndApplyGlobalPool(pool); err != nil {
					a.poolUI.errMsg = err.Error()
					a.poolUI.statusMsg = ""
				} else {
					a.poolUI.errMsg = ""
					a.poolUI.statusMsg = i18n.T("gotta.pool.saved")
					a.poolUI.quotasAutoRan = false
				}
				a.W.changed()
			}).Children(func() {
				ui.Text(c, i18n.T("gotta.agentcfg.save")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.AccentText).SingleLine()
			})
		})

		if a.poolUI.showPicker {
			a.renderPoolProviderPicker(c, u, pool, totalPresets)
		} else {
			ui.Box(c).Size(0, 0)
		}

		for i := range pool.Providers {
			a.renderPoolProviderCard(c, u, pool, i)
		}
	})
}

func (a *AgentsPane) fetchPoolProviderModels(idx int) {
	a.syncPoolProviderModels(idx, false)
}

func (a *AgentsPane) addAllPoolProviderModels(idx int) {
	a.syncPoolProviderModels(idx, true)
}

func (a *AgentsPane) syncPoolProviderModels(idx int, includeCatalog bool) {
	pool := a.ensurePoolUIState()
	if idx < 0 || idx >= len(pool.Providers) || a.poolUI.fetchingIdx >= 0 {
		return
	}
	pc := &pool.Providers[idx]
	targetID := strings.TrimSpace(pc.ID)
	targetLabel := strings.TrimSpace(pc.Name)
	if targetLabel == "" {
		targetLabel = targetID
	}
	beforeTotal := len(pc.Models)
	catAdded := 0
	if includeCatalog {
		if cat, ok := agentcfg.FindProviderPreset(pc.ID); ok && len(cat.Models) > 0 {
			mergeCatalogModels(pc, cat.Models)
			catAdded = len(pc.Models) - beforeTotal
		}
	}
	baseURL := strings.TrimSpace(pc.BaseURL)
	if baseURL == "" {
		if includeCatalog {
			msg := i18n.T("gotta.hub.pool_added_all_catalog", len(pc.Models), catAdded)
			if targetLabel != "" {
				msg = targetLabel + ": " + msg
			}
			a.poolUI.statusMsg = msg
			a.poolUI.errMsg = ""
		} else {
			a.poolUI.errMsg = i18n.T("gotta.agentcfg.missing_base_url")
		}
		a.W.changed()
		return
	}
	a.poolUI.fetchingIdx = idx
	a.poolUI.errMsg = ""
	a.poolUI.statusMsg = ""
	w := a.W
	resolvedKey := agentcfg.ResolveAPIKey(*pc)
	api := pc.API
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		found, err := agentcfg.FetchRemoteModels(ctx, baseURL, resolvedKey, api)
		cancel()
		w.post(func() {
			a.poolUI.fetchingIdx = -1
			if err != nil {
				msg := err.Error()
				if includeCatalog && catAdded > 0 {
					msg = i18n.T("gotta.hub.pool_add_all_partial", catAdded, err.Error())
				}
				if targetLabel != "" {
					msg = targetLabel + ": " + msg
				}
				a.poolUI.errMsg = msg
				w.changed()
				return
			}
			p := a.ensurePoolUIState()
			targetIdx := -1
			if targetID != "" {
				for i := range p.Providers {
					if strings.TrimSpace(p.Providers[i].ID) == targetID {
						targetIdx = i
						break
					}
				}
			} else if idx < len(p.Providers) {
				targetIdx = idx
			}
			if targetIdx >= 0 {
				beforeLive := len(p.Providers[targetIdx].Models)
				mergeCatalogModels(&p.Providers[targetIdx], found)
				added := len(p.Providers[targetIdx].Models) - beforeTotal
				if !includeCatalog {
					added = len(p.Providers[targetIdx].Models) - beforeLive
				}
				var msg string
				if includeCatalog {
					msg = i18n.T("gotta.hub.pool_added_all_live", len(found), len(p.Providers[targetIdx].Models), added)
				} else {
					msg = i18n.T("gotta.agentcfg.fetched_models", len(found), added)
				}
				if targetLabel != "" {
					msg = targetLabel + ": " + msg
				}
				a.poolUI.statusMsg = msg
			}
			w.changed()
		})
	}()
}

func (a *AgentsPane) regenerateGatewayToken() {
	pool := a.ensurePoolUIState()
	pool.Gateway.Token = agentcfg.NewGatewayToken()
	if err := a.W.saveAndApplyGlobalPool(pool); err != nil {
		a.poolUI.errMsg = err.Error()
		a.poolUI.statusMsg = ""
	} else {
		a.poolUI.errMsg = ""
		a.poolUI.statusMsg = i18n.T("gotta.hub.gw_token_regenerated")
	}
	a.W.changed()
}

func countManagedAgents(pool *agentcfg.PoolConfig) int {
	if pool == nil {
		return 0
	}
	n := 0
	for _, sp := range agentcfg.BuiltinSpecs() {
		if pool.ModeFor(sp.AgentID) != agentcfg.ModeNative {
			n++
		}
	}
	return n
}

func (a *AgentsPane) addPoolProvider(pool *agentcfg.PoolConfig, presetID string) {
	if presetID == "" {
		id := "custom"
		for n := 2; providerIDExists(pool.Providers, id); n++ {
			id = fmt.Sprintf("custom-%d", n)
		}
		pool.Providers = append(pool.Providers, agentcfg.ProviderConfig{
			ID:   id,
			Name: "Custom",
			API:  "openai-completions",
		})
		return
	}
	pre, ok := agentcfg.FindProviderPreset(presetID)
	if !ok {
		pool.Providers = append(pool.Providers, agentcfg.ProviderConfig{ID: presetID, Name: presetID, API: "openai-completions"})
		return
	}
	id := pre.ID
	for n := 2; providerIDExists(pool.Providers, id); n++ {
		id = fmt.Sprintf("%s-%d", pre.ID, n)
	}
	pool.Providers = append(pool.Providers, agentcfg.ProviderConfig{
		ID:      id,
		Name:    pre.Name,
		BaseURL: pre.BaseURL,
		API:     pre.API,
		EnvKey:  pre.EnvKey,
	})
}

func (a *AgentsPane) renderPoolProviderPicker(c *ui.Context, u *ui.Theme, pool *agentcfg.PoolConfig, total int) {
	renderCatalogPickerPanel(c, u, &a.poolUI.pickerQuery, total, func(presetID string) {
		a.addPoolProvider(pool, presetID)
		a.poolUI.showPicker = false
		a.poolUI.pickerQuery = ""
		a.W.changed()
	}, func() {
		a.poolUI.showPicker = false
		a.poolUI.pickerQuery = ""
		a.W.changed()
	})
}

func (a *AgentsPane) renderPoolProviderCard(c *ui.Context, u *ui.Theme, pool *agentcfg.PoolConfig, idx int) {
	pc := &pool.Providers[idx]
	reveal := a.poolUI.revealKeys[idx]
	ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(8).
		Background(theme.SidebarBg(u)).Border(1, theme.ChromeDivider(u)).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &pc.ID).Width(116).Height(24).Padding(2, 7).Radius(5).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
			apiBtn := ui.Row(c).Height(24).Padding(0, 8).Gap(4).Radius(5).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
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
			ui.Spacer(c)
			if cat, ok := agentcfg.FindProviderPreset(pc.ID); ok && len(cat.Models) > 0 {
				catBtn := ui.Row(c).Height(22).Padding(0, 8).Gap(4).Radius(5).
					Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(i18n.T("gotta.agentcfg.catalog_models_tip"))
				catBtn.PopoverMenuButton(func(m *ui.Menu) {
					if m.Item(i18n.T("gotta.agentcfg.catalog_add_all", len(cat.Models))).Chosen() {
						mergeCatalogModels(pc, cat.Models)
						a.W.changed()
					}
					m.Separator()
					for _, cm := range cat.Models {
						cm := cm
						lbl := cm.ID
						if cm.ContextWindow > 0 {
							lbl += fmt.Sprintf("  (%dk)", cm.ContextWindow/1000)
						}
						has := hasModelID(pc.Models, cm.ID)
						if m.Item(lbl).Checked(has).Chosen() && !has {
							pc.Models = append(pc.Models, cm)
							a.W.changed()
						}
					}
				}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd}).Children(func() {
					ui.Text(c, i18n.T("gotta.agentcfg.catalog_models")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.Text).SingleLine()
					ui.Text(c, fmt.Sprintf("%d", len(cat.Models))).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			delBtn := ui.Box(c).Size(22, 22).Radius(5).Center().Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.agentcfg.remove_provider"))
			delBtn.OnClick(func() {
				pool.Providers = append(pool.Providers[:idx], pool.Providers[idx+1:]...)
				a.W.changed()
			}).Children(func() {
				ui.Icon(c, icons.Trash).Size(11, 11).TextColor(u.TextMuted)
			})
		})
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
			eye := ui.Box(c).Size(22, 22).Radius(5).Center().Cursor(ui.CursorPointer).Shrink(0).
				OnClick(func() {
					a.poolUI.revealKeys[idx] = !reveal
					a.W.changed()
				})
			eye.Children(func() {
				col := u.TextMuted
				if reveal {
					col = u.Accent
				}
				ui.Icon(c, icons.Lock).Size(11, 11).TextColor(col)
			})
		})
		// Wrapped model chips + add model input
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			const modelsPerRow = 4
			for off := 0; off < len(pc.Models); off += modelsPerRow {
				end := min(off+modelsPerRow, len(pc.Models))
				ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
					for mi := off; mi < end; mi++ {
						mi := mi
						me := pc.Models[mi]
						fullID := me.ID
						if pc.ID != "" && !strings.Contains(fullID, "/") {
							fullID = pc.ID + "/" + me.ID
						}
						isDef := pool.DefaultModel == fullID
						bg, bd, fg := theme.InputBg(u), theme.ChromeDivider(u), u.TextMuted
						if isDef {
							bg, bd, fg = u.Accent.Alpha(0.16), u.Accent.Alpha(0.5), u.Accent
						}
						chip := ui.Row(c).Height(21).Padding(0, 6).Gap(4).Radius(5).
							Background(bg).Border(1, bd).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(1).MinWidth(0)
						chip.OnClick(func() {
							pool.DefaultModel = fullID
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
					ui.Spacer(c)
				})
			}
			buf := a.poolUI.newModelBufs[idx]
			ui.TextInput(c, &buf).Width(180).Height(22).Padding(1, 6).Radius(5).
				Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
				Placeholder(i18n.T("gotta.agentcfg.add_model_ph")).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
				OnChange(func() { a.poolUI.newModelBufs[idx] = buf }).
				OnSubmit(func() {
					mid := strings.TrimSpace(a.poolUI.newModelBufs[idx])
					if mid != "" {
						pc.Models = append(pc.Models, agentcfg.ModelEntry{ID: mid, Name: mid})
						a.poolUI.newModelBufs[idx] = ""
						a.W.changed()
					}
				})
		})
	})
}
