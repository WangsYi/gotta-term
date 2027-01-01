package workspace

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcfg"
	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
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
	addingProfile     bool
	newProfileName    string
	showOfficialKey    bool
	officialKeyBuf     string
	officialKeyReveal  bool
	showProviderPicker bool
	providerQuery      string
	authBusy           bool
	roleBufs           map[string]*string
	roleBufDoc         *agentcfg.Doc
	seq                uint64
}

func (s *agentCfgState) ensureMaps() {
	if s.revealKeys == nil {
		s.revealKeys = map[int]bool{}
	}
	if s.newModelBufs == nil {
		s.newModelBufs = map[int]string{}
	}
	if s.roleBufs == nil {
		s.roleBufs = map[string]*string{}
	}
}

func (s *agentCfgState) roleBuf(doc *agentcfg.Doc, roleID string) *string {
	s.ensureMaps()
	key := doc.TargetID + "\x00" + doc.Spec.AgentID + "\x00" + roleID
	cur := ""
	if doc.RoleModels != nil {
		cur = doc.RoleModels[roleID]
	}
	p, ok := s.roleBufs[key]
	if !ok {
		v := cur
		p = &v
		s.roleBufs[key] = p
		return p
	}
	if s.roleBufDoc != doc {
		*p = cur
	}
	return p
}

func (s *agentCfgState) envBuf(doc *agentcfg.Doc, envKey string) *string {
	s.ensureMaps()
	key := doc.TargetID + "\x00" + doc.Spec.AgentID + "\x00env\x00" + envKey
	cur := ""
	if doc.EnvVars != nil {
		cur = doc.EnvVars[envKey]
	}
	p, ok := s.roleBufs[key]
	if !ok {
		v := cur
		p = &v
		s.roleBufs[key] = p
		return p
	}
	if s.roleBufDoc != doc {
		*p = cur
	}
	return p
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
	a.cfg.showOfficialKey = false
	a.cfg.officialKeyBuf = ""
	a.cfg.officialKeyReveal = false
	a.cfg.showProviderPicker = false
	a.cfg.providerQuery = ""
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
				// Refresh cached model list & live composer pickers for this agent/target.
				var opts []agentproto.ModelOption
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
				w.notifyAgentConfigUpdated(targetID, doc.Spec.AgentID, opts, doc.DefaultModel)
			}
			w.changed()
		})
	}()
}

func firstNonEmptyText(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (w *Workspace) notifyAgentConfigUpdated(targetID, agentID string, models []agentproto.ModelOption, defaultModel ...string) {
	if w == nil {
		return
	}
	tID := strings.TrimSpace(targetID)
	if tID == "" {
		tID = "local"
	}
	aID := strings.ToLower(strings.TrimSpace(agentID))
	defModel := ""
	if len(defaultModel) > 0 {
		defModel = strings.TrimSpace(defaultModel[0])
	}
	if aID != "" {
		if len(models) > 0 {
			w.CacheAgentModels(tID, aID, models)
		} else {
			w.ClearCachedAgentModels(tID, aID)
		}
		if w.daemon != nil {
			w.daemon.mu.Lock()
			if w.daemon.modelProbed != nil {
				delete(w.daemon.modelProbed, agentModelCacheKey(tID, aID))
				delete(w.daemon.modelProbed, tID+"\x00"+aID)
			}
			w.daemon.mu.Unlock()
		}
	}
	for _, tab := range w.Tabs {
		if tab == nil {
			continue
		}
		for _, leaf := range tab.Leaves() {
			pane, ok := leaf.Leaf.(*AgentSessionPane)
			if !ok || pane == nil {
				continue
			}
			pt := strings.TrimSpace(pane.TargetID)
			if pt == "" {
				pt = "local"
			}
			if pt != tID {
				continue
			}
			if aID != "" {
				k := pane.modelRoleKey(aID)
				delete(pane.modelRoleCache, k)
				delete(pane.modelRoleEfforts, k)
				delete(pane.modelRoleCandidates, k)
				delete(pane.modelRoleLoading, k)
				if pane.showModelPicker && strings.EqualFold(firstNonEmptyText(pane.modelPickerAgentID, pane.AgentID), aID) {
					pane.ensureModelRolesLoaded(aID)
				}
				if defModel != "" && strings.EqualFold(pane.AgentID, aID) && pane.Sess != nil && !pane.closed {
					snap := pane.Sess.Snapshot()
					switch snap.State {
					case agentproto.StateWorking, agentproto.StateStarting, agentproto.StateExited, agentproto.StateError:
						continue
					}
					if modelOptionActive(snap.Usage.Model, agentproto.ModelOption{ID: defModel}) {
						continue
					}
					targetWire := defModel
					matchedLive := false
					for _, opt := range snap.AvailableModels {
						if modelOptionActive(defModel, opt) && strings.TrimSpace(opt.ID) != "" {
							targetWire = opt.ID
							matchedLive = true
							break
						}
					}
					// If an ACP subprocess hasn't advertised this model yet (e.g. a newly
					// added provider not loaded on disk at process start), avoid sending a
					// doomed SetModel call — it needs a session restart via the saved hint.
					if strings.EqualFold(snap.Protocol, "acp") && len(snap.AvailableModels) > 0 && !matchedLive {
						continue
					}
					sess := pane.Sess
					p := pane
					go func() {
						ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						_ = sess.SetModel(ctx, targetWire)
						cancel()
						w.post(func() {
							p.cachedSnapSess = nil
							w.changed()
						})
					}()
				}
			} else {
				pane.modelRoleCache = nil
				pane.modelRoleEfforts = nil
				pane.modelRoleCandidates = nil
				pane.modelRoleLoading = nil
				if pane.showModelPicker {
					pane.ensureModelRolesLoaded(firstNonEmptyText(pane.modelPickerAgentID, pane.AgentID))
				}
			}
		}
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
	a.launchAgentLoginMethod(sel, ag, agentcfg.LoginMethod{
		ID:   "default",
		Args: spec.LoginArgs,
	})
}

func (a *AgentsPane) launchAgentLoginMethod(sel envTarget, ag agentcli.DetectedAgent, m agentcfg.LoginMethod) {
	spec, _ := agentcfg.FindSpec(ag.Preset.ID)
	switch m.Kind {
	case "api_key":
		if ag.Preset.ID == "minimax" {
			a.cfg.showOfficialKey = true
			a.cfg.officialKeyBuf = ""
			a.cfg.errMsg = ""
			a.W.changed()
			return
		}
		if doc := a.cfg.doc; doc != nil {
			a.addProviderCard(doc, spec, m.Provider)
			a.W.changed()
		}
		return
	case "source":
		a.runAgentAuthCmd(sel, ag, m.Args, nil, i18n.T("gotta.agentcfg.saved_toast", spec.DisplayName))
		return
	}

	bin := ag.Path
	if bin == "" && len(ag.Preset.Binaries) > 0 {
		bin = ag.Preset.Binaries[0]
	}
	cmd := bin
	if len(m.Args) > 0 {
		cmd = bin + " " + strings.Join(m.Args, " ")
	}
	hint := i18n.T("gotta.agentcfg.login_started", ag.Preset.Name, cmd)
	if spec.LoginHint != "" && len(m.Args) == 0 {
		hint += " (" + spec.LoginHint + ")"
	}
	a.W.say(hint)
	req := LaunchAgentRequest{
		TargetID:   sel.ID,
		AgentID:    ag.Preset.ID,
		BinaryPath: ag.Path,
		Cwd:        a.Cwd,
		Label:      ag.Preset.Name + " Login",
		ExtraArgs:  append([]string(nil), m.Args...),
		Placement:  "tab",
	}
	a.W.settingsOpen = false
	a.W.LaunchAgent(req)
	a.W.changed()
}

func (a *AgentsPane) addProviderCard(doc *agentcfg.Doc, spec agentcfg.AgentConfigSpec, presetID string) {
	if doc == nil {
		return
	}
	var pc agentcfg.ProviderConfig
	if presetID == "" {
		id := "custom"
		if spec.SupportsMulti {
			for n := 2; providerIDExists(doc.Providers, id); n++ {
				id = fmt.Sprintf("custom-%d", n)
			}
		}
		api := spec.DefaultAPI
		if api == "" {
			api = "openai-completions"
		}
		pc = agentcfg.ProviderConfig{ID: id, Name: "Custom", API: api}
	} else {
		if pre, found := agentcfg.FindProviderPreset(presetID); found {
			id := pre.ID
			if spec.SupportsMulti && providerIDExists(doc.Providers, id) {
				for n := 2; providerIDExists(doc.Providers, id); n++ {
					id = fmt.Sprintf("%s-%d", pre.ID, n)
				}
			}
			pc = agentcfg.ProviderConfig{
				ID:      id,
				Name:    pre.Name,
				BaseURL: pre.BaseURL,
				API:     pre.API,
				EnvKey:  pre.EnvKey,
			}
		} else {
			pc = agentcfg.ProviderConfig{ID: presetID, Name: presetID, API: spec.DefaultAPI}
		}
	}
	if spec.SupportsMulti {
		doc.Providers = append(doc.Providers, pc)
	} else {
		doc.Providers = []agentcfg.ProviderConfig{pc}
	}
}

func providerIDExists(list []agentcfg.ProviderConfig, id string) bool {
	for _, p := range list {
		if strings.EqualFold(p.ID, id) {
			return true
		}
	}
	return false
}

func (a *AgentsPane) applyOfficialMiniMaxKey(sel envTarget, ag agentcli.DetectedAgent, key string) {
	key = strings.TrimSpace(key)
	if key == "" {
		a.cfg.errMsg = i18n.T("gotta.agentcfg.official_key_ph")
		a.W.changed()
		return
	}
	const envName = "GOTTA_MINIMAX_API_KEY"
	a.runAgentAuthCmd(sel, ag, []string{"provider", "set-minimax-key", "--api-key-env", envName}, []string{envName + "=" + key}, i18n.T("gotta.agentcfg.official_key_saved"))
}

func (a *AgentsPane) runAgentAuthCmd(sel envTarget, ag agentcli.DetectedAgent, args, extraEnv []string, okMsg string) {
	if a.cfg.authBusy {
		return
	}
	spec, _ := agentcfg.FindSpec(ag.Preset.ID)
	bin := ag.Path
	if bin == "" && len(ag.Preset.Binaries) > 0 {
		bin = ag.Preset.Binaries[0]
	}
	if bin == "" {
		a.cfg.errMsg = i18n.T("gotta.agent.not_installed", ag.Preset.Name)
		a.W.changed()
		return
	}
	a.cfg.authBusy = true
	a.cfg.errMsg = ""
	a.cfg.statusMsg = ""
	w := a.W
	targetID := sel.ID
	go func() {
		var out bytes.Buffer
		var err error
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		switch {
		case strings.HasPrefix(targetID, "ssh:") || strings.HasPrefix(targetID, "wsl:"):
			// Build POSIX script keeping secret env var scoped to the single command.
			var envPrefix strings.Builder
			for _, kv := range extraEnv {
				if k, v, ok := strings.Cut(kv, "="); ok {
					envPrefix.WriteString(k + "='" + strings.ReplaceAll(v, "'", `'\''`) + "' ")
				}
			}
			line := envPrefix.String() + agentcli.BuildPosixShellLine(append([]string{bin}, args...))
			if strings.HasPrefix(targetID, "wsl:") {
				distro := strings.TrimPrefix(targetID, "wsl:")
				cmd := exec.CommandContext(ctx, "wsl.exe", "-d", distro, "--", "sh", "-lc", agentcli.PosixPathSetupScript()+line)
				hideCmdWindow(cmd)
				cmd.Stdout = &out
				cmd.Stderr = &out
				err = cmd.Run()
			} else {
				host := strings.TrimPrefix(targetID, "ssh:")
				if fsys := w.sshFSFor(host, nil, nil); fsys != nil {
					var b []byte
					b, err = fsys.Exec(agentcli.PosixPathSetupScript()+line, 20*time.Second)
					out.Write(b)
				} else {
					err = fmt.Errorf("SSH host %s not connected", host)
				}
			}
		default:
			var cmd *exec.Cmd
			lower := strings.ToLower(bin)
			if runtime.GOOS == "windows" && (strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")) {
				comspec := os.Getenv("COMSPEC")
				if comspec == "" {
					comspec = "cmd.exe"
				}
				cmdArgs := append([]string{"/d", "/c", bin}, args...)
				cmd = exec.CommandContext(ctx, comspec, cmdArgs...)
			} else {
				cmd = exec.CommandContext(ctx, bin, args...)
			}
			hideCmdWindow(cmd)
			cmd.Env = append(os.Environ(), extraEnv...)
			cmd.Stdout = &out
			cmd.Stderr = &out
			err = cmd.Run()
		}
		w.post(func() {
			a.cfg.authBusy = false
			if err != nil {
				msg := strings.TrimSpace(out.String())
				if msg == "" {
					msg = err.Error()
				}
				a.cfg.errMsg = msg
			} else {
				a.cfg.showOfficialKey = false
				a.cfg.officialKeyBuf = ""
				a.reloadAgentCfg(sel, spec)
				a.cfg.statusMsg = okMsg
				w.say(okMsg)
			}
			w.changed()
		})
	}()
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
		var savedDocs []*agentcfg.Doc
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
				savedDocs = append(savedDocs, doc)
			}
		}
		w.post(func() {
			for _, doc := range savedDocs {
				var opts []agentproto.ModelOption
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
				w.notifyAgentConfigUpdated(targetID, doc.Spec.AgentID, opts, doc.DefaultModel)
			}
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
	selID := strings.TrimSpace(sel.ID)
	if selID == "" {
		selID = "local"
	}
	cfgModel := ""
	if a.cfg.doc != nil && strings.EqualFold(a.cfg.doc.Spec.AgentID, agentID) {
		cfgModel = strings.TrimSpace(a.cfg.doc.DefaultModel)
	}
	restarted := 0
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if ap, ok := n.Leaf.(*AgentSessionPane); ok && ap != nil {
				pt := strings.TrimSpace(ap.TargetID)
				if pt == "" {
					pt = "local"
				}
				if pt == selID && strings.EqualFold(ap.AgentID, agentID) {
					w.RestartAgentSessionWithConfigModel(ap, cfgModel)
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
					if a.cfg.doc != nil && a.cfg.doc.EnvVars["minimaxModelSource"] != "" {
						src := a.cfg.doc.EnvVars["minimaxModelSource"]
						ui.Row(c).Padding(1, 6).Radius(5).Background(u.Accent.Alpha(0.12)).Shrink(0).Children(func() {
							ui.Text(c, i18n.T("gotta.agentcfg.source_label", src)).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.Accent).SingleLine()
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

			if len(spec.LoginMethods) > 1 {
				loginBtn := ui.Row(c).Height(28).Padding(0, 10).Gap(4).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0)
				loginBtn = applyControlChrome(loginBtn, u, st, theme.InputBg(u), theme.CardBorder(u))
				if loginBtn.Hovered() {
					loginBtn = loginBtn.Background(theme.PillHover(u))
				}
				loginBtn.PopoverMenuButton(func(m *ui.Menu) {
					prevGroup := ""
					for _, lm := range spec.LoginMethods {
						lm := lm
						grp := lm.Kind
						if grp == "api_key" {
							grp = ""
						}
						if prevGroup != "" && grp != prevGroup {
							m.Separator()
						}
						prevGroup = grp
						lbl := lm.Label
						if lm.LabelKey != "" {
							lbl = i18n.T(lm.LabelKey)
						}
						if m.Item(lbl).Chosen() {
							a.launchAgentLoginMethod(sel, detected, lm)
						}
					}
				}, ui.PopoverMenuButtonOptions{At: ui.AnchorBottomEnd, Self: ui.AnchorTopEnd}).Children(func() {
					ui.Text(c, i18n.T("gotta.agentcfg.login")).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
						TextColor(u.Text).SingleLine()
					ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted)
				})
			} else {
				deltaGhostBtn(c, u, i18n.T("gotta.agentcfg.login"), false, func() {
					a.launchAgentLogin(sel, detected)
				})
			}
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

		// Connection mode strip (Native / Direct / Gateway) + Import to global pool
		pool := a.ensurePoolUIState()
		curMode := pool.ModeFor(spec.AgentID)
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Padding(2, 2).Gap(2).Radius(6).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
				AlignItems(ui.Center).Tooltip(i18n.T("gotta.pool.mode_tip")).Shrink(0).Children(func() {
				for _, opt := range []struct{ id, key string }{
					{agentcfg.ModeNative, "gotta.pool.mode_native"},
					{agentcfg.ModeDirect, "gotta.pool.mode_direct"},
					{agentcfg.ModeGateway, "gotta.pool.mode_gateway"},
				} {
					opt := opt
					active := curMode == opt.id
					bg := ui.Transparent
					fg := u.TextMuted
					if active {
						bg = u.Accent.Alpha(0.18)
						fg = u.Accent
					}
					seg := ui.Row(c).Height(20).Padding(0, 8).Radius(4).Background(bg).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if !active && seg.Hovered() {
						seg = seg.Background(theme.PillHover(u))
						fg = u.Text
					}
					seg.OnClick(func() {
						if curMode != opt.id {
							a.switchAgentPoolMode(sel, spec, opt.id)
						}
					}).Children(func() {
						weight := 400
						if active {
							weight = 600
						}
						ui.Text(c, i18n.T(opt.key)).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							FontWeight(weight).TextColor(fg).SingleLine()
					})
				}
			})
			if a.cfg.doc != nil && len(a.cfg.doc.Providers) > 0 {
				deltaGhostBtn(c, u, i18n.T("gotta.pool.import_here"), false, func() {
					p := a.ensurePoolUIState()
					added := agentcfg.ImportProvidersFromDoc(p, a.cfg.doc)
					if err := a.W.saveAndApplyGlobalPool(p); err != nil {
						a.cfg.errMsg = err.Error()
					} else {
						a.cfg.errMsg = ""
						a.cfg.statusMsg = i18n.T("gotta.pool.imported_fmt", added)
						a.poolUI.expanded = true
					}
					a.W.changed()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Spacer(c)
		})

		// Magpie-style global Profiles strip
		a.renderProfilesStrip(c, u, sel, spec)

		// Per-provider OAuth / API-key auth entries (Pi, OpenCode, Kimi, Claude, Codex, Gemini, etc.)
		a.renderAuthEntriesStrip(c, u, sel, detected)

		// Inline official API key input (e.g. MiniMax Code `provider set-minimax-key`)
		if a.cfg.showOfficialKey && spec.AgentID == "minimax" {
			ui.Row(c).FillWidth().Padding(8, 10).Gap(6).Radius(6).
				Background(theme.SidebarBg(u)).Border(1, u.Accent.Alpha(0.45)).AlignItems(ui.Center).Children(func() {
				keyInp := ui.TextInput(c, &a.cfg.officialKeyBuf).Grow(1).MinWidth(140).Height(26).Padding(2, 8).Radius(5).
					Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
					Placeholder(i18n.T("gotta.agentcfg.official_key_ph")).
					Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
					OnSubmit(func() {
						a.applyOfficialMiniMaxKey(sel, detected, a.cfg.officialKeyBuf)
					})
				if !a.cfg.officialKeyReveal {
					keyInp.Password()
				}
				eyeBtn := ui.Box(c).Size(24, 24).Radius(5).Center().Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(i18n.T("gotta.agentcfg.toggle_key"))
				if eyeBtn.Hovered() {
					eyeBtn = eyeBtn.Background(theme.PillHover(u))
				}
				eyeBtn.OnClick(func() {
					a.cfg.officialKeyReveal = !a.cfg.officialKeyReveal
					a.W.changed()
				}).Children(func() {
					col := u.TextMuted
					if a.cfg.officialKeyReveal {
						col = u.Accent
					}
					ui.Icon(c, icons.Lock).Size(11, 11).TextColor(col)
				})
				applyLbl := i18n.T("gotta.agentcfg.official_key_apply")
				if a.cfg.authBusy {
					applyLbl = i18n.T("gotta.agentcfg.saving")
				}
				ab := ui.Row(c).Height(26).Padding(0, 10).Radius(5).Background(u.Accent).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
				if a.cfg.authBusy {
					ab = ab.Background(u.Accent.Alpha(0.5))
				} else if ab.Hovered() {
					ab = ab.Background(u.Accent.Alpha(0.88))
				}
				ab.OnClick(func() {
					if !a.cfg.authBusy {
						a.applyOfficialMiniMaxKey(sel, detected, a.cfg.officialKeyBuf)
					}
				}).Children(func() {
					ui.Text(c, applyLbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
						TextColor(u.AccentText).SingleLine()
				})
				cls := ui.Box(c).Size(22, 22).Radius(5).Center().Cursor(ui.CursorPointer).Shrink(0).
					OnClick(func() {
						a.cfg.showOfficialKey = false
						a.cfg.officialKeyBuf = ""
						a.W.changed()
					})
				cls.Children(func() {
					ui.Text(c, "×").FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
				})
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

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

		// Providers header + searchable provider picker toggle
		_, _, totalPresets := agentcfg.CatalogMeta()
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.agentcfg.providers")).FontSize(fonts.Scale(fonts.SizeCaption)).
				FontWeight(600).TextColor(u.Text).SingleLine()
			ui.Text(c, fmt.Sprintf("%d", len(doc.Providers))).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted).SingleLine()
			ui.Spacer(c)
			addBtn := ui.Row(c).Height(24).Padding(0, 9).Gap(4).Radius(6).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if a.cfg.showProviderPicker {
				addBtn = addBtn.Background(u.Accent.Alpha(0.14)).Border(1, u.Accent.Alpha(0.5))
			} else if addBtn.Hovered() {
				addBtn = addBtn.Background(theme.PillHover(u))
			}
			addBtn.OnClick(func() {
				a.cfg.showProviderPicker = !a.cfg.showProviderPicker
				if !a.cfg.showProviderPicker {
					a.cfg.providerQuery = ""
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
		})

		if a.cfg.showProviderPicker {
			a.renderProviderPicker(c, u, doc, spec, totalPresets)
		} else {
			ui.Box(c).Size(0, 0)
		}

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
		const perRow = 2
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
			if cat, ok := agentcfg.FindProviderPreset(pc.ID); ok && len(cat.Models) > 0 {
				catBtn := ui.Row(c).Height(22).Padding(0, 8).Gap(4).Radius(5).
					Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(i18n.T("gotta.agentcfg.catalog_models_tip"))
				if catBtn.Hovered() {
					catBtn = catBtn.Background(theme.PillHover(u))
				}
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
					ui.Text(c, i18n.T("gotta.agentcfg.catalog_models")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(u.Text).SingleLine()
					ui.Text(c, fmt.Sprintf("%d", len(cat.Models))).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(u.TextMuted).SingleLine()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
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

		// Row 3: Wrapped model chips (all models visible & editable) + add model input
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			const modelsPerRow = 4
			for off := 0; off < len(pc.Models); off += modelsPerRow {
				end := min(off+modelsPerRow, len(pc.Models))
				ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
					for mi := off; mi < end; mi++ {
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
					ui.Spacer(c)
				})
			}
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				buf := a.cfg.newModelBufs[idx]
				ui.TextInput(c, &buf).Width(180).Height(22).Padding(1, 6).Radius(5).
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
				ui.Spacer(c)
			})
		})
	})
}

func (a *AgentsPane) renderProviderPicker(c *ui.Context, u *ui.Theme, doc *agentcfg.Doc, spec agentcfg.AgentConfigSpec, total int) {
	renderCatalogPickerPanel(c, u, &a.cfg.providerQuery, total, func(presetID string) {
		a.addProviderCard(doc, spec, presetID)
		a.cfg.showProviderPicker = false
		a.cfg.providerQuery = ""
		a.W.changed()
	}, func() {
		a.cfg.showProviderPicker = false
		a.cfg.providerQuery = ""
		a.W.changed()
	})
}

func renderCatalogPickerPanel(c *ui.Context, u *ui.Theme, query *string, total int, onPick func(presetID string), onClose func()) {
	matches := agentcfg.FilterProviderPresets(*query)
	const maxShown = 80
	shown := matches
	if len(shown) > maxShown {
		shown = shown[:maxShown]
	}

	ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Radius(8).
		Background(theme.SidebarBg(u)).Border(1, u.Accent.Alpha(0.42)).Children(func() {
		// Row 1: search input + count + custom button + close
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, query).Grow(1).MinWidth(140).Height(26).Padding(2, 8).Radius(6).
				FontSize(fonts.Scale(fonts.SizeBadge)).
				Placeholder(i18n.T("gotta.agentcfg.provider_search_ph")).
				Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u)).
				AutoFocus().
				OnSubmit(func() {
					if len(matches) > 0 {
						onPick(matches[0].ID)
					}
				}).
				OnShortcut(0, ui.KeyEscape, func() { onClose() })
			countLbl := fmt.Sprintf("%d", len(matches))
			if strings.TrimSpace(*query) != "" && total > 0 {
				countLbl = fmt.Sprintf("%d / %d", len(matches), total)
			}
			ui.Text(c, countLbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine().Shrink(0)
			customBtn := ui.Row(c).Height(26).Padding(0, 9).Gap(4).Radius(6).
				Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			if customBtn.Hovered() {
				customBtn = customBtn.Background(theme.PillHover(u))
			}
			customBtn.OnClick(func() { onPick("") }).Children(func() {
				ui.Icon(c, icons.Plus).Size(10, 10).TextColor(u.TextMuted)
				ui.Text(c, i18n.T("gotta.agentcfg.custom_provider")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.Text).SingleLine()
			})
			cls := ui.Box(c).Size(22, 22).Radius(5).Center().Cursor(ui.CursorPointer).Shrink(0).
				OnClick(func() { onClose() })
			cls.Children(func() {
				ui.Text(c, "×").FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted)
			})
		})

		if len(shown) == 0 {
			ui.Text(c, i18n.T("gotta.agentcfg.provider_no_match")).FontSize(fonts.Scale(fonts.SizeBadge)).
				TextColor(u.TextMuted)
			return
		}

		// Row 2: scrollable results
		ui.Scroll(c).FillWidth().MaxHeight(240).Children(func() {
			ui.Column(c).FillWidth().Padding(0, 10, 0, 0).Gap(3).Children(func() {
				for _, pre := range shown {
					pre := pre
					row := ui.Row(c).FillWidth().Padding(6, 10).Gap(8).Radius(6).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).
						Background(theme.InputBg(u))
					if row.Hovered() {
						row = row.Background(theme.PillHover(u))
					}
					row.OnClick(func() { onPick(pre.ID) }).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
							ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, pre.Name).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
									TextColor(u.Text).SingleLine().Ellipsis("…")
								ui.Text(c, pre.ID).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
									TextColor(u.TextMuted).SingleLine().Shrink(0)
								ui.Spacer(c)
							})
							sub := pre.BaseURL
							if sub == "" {
								sub = pre.EnvKey
							}
							if sub != "" {
								ui.Text(c, sub).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
									TextColor(u.TextMuted).SingleLine().Ellipsis("…")
							} else {
								ui.Box(c).Size(0, 0)
							}
						})
						if len(pre.Models) > 0 {
							ui.Row(c).Width(36).Height(18).Radius(4).Background(u.Accent.Alpha(0.12)).
								Center().Shrink(0).Children(func() {
								ui.Text(c, fmt.Sprintf("%d", len(pre.Models))).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
									TextColor(u.Accent).SingleLine()
							})
						} else {
							ui.Box(c).Size(36, 0).Shrink(0)
						}
						apiTag := pre.API
						if apiTag == "" {
							apiTag = "openai-completions"
						}
						ui.Text(c, apiTag).Width(134).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							TextColor(u.TextMuted).SingleLine().Shrink(0)
					})
				}
			})
		})
	})
}

func hasModelID(list []agentcfg.ModelEntry, id string) bool {
	for _, m := range list {
		if m.ID == id {
			return true
		}
	}
	return false
}

func mergeCatalogModels(pc *agentcfg.ProviderConfig, catalog []agentcfg.ModelEntry) {
	byID := make(map[string]int, len(pc.Models))
	for i, m := range pc.Models {
		byID[m.ID] = i
	}
	for _, cm := range catalog {
		if i, ok := byID[cm.ID]; ok {
			cur := &pc.Models[i]
			if (cur.Name == "" || cur.Name == cur.ID) && cm.Name != "" && cm.Name != cm.ID {
				cur.Name = cm.Name
			}
			if cur.ContextWindow == 0 && cm.ContextWindow > 0 {
				cur.ContextWindow = cm.ContextWindow
			}
			if cur.MaxTokens == 0 && cm.MaxTokens > 0 {
				cur.MaxTokens = cm.MaxTokens
			}
			if len(cur.Endpoints) == 0 && len(cm.Endpoints) > 0 {
				cur.Endpoints = append([]string(nil), cm.Endpoints...)
			}
			continue
		}
		byID[cm.ID] = len(pc.Models)
		pc.Models = append(pc.Models, cm)
	}
}
