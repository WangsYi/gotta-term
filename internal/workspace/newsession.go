package workspace

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/settings"
	"gotta/internal/swarm"
	"gotta/internal/theme"
	"gotta/internal/vfs"
)

// NewSessionPane is Kettu's inline New Session Canvas — a distraction-free
// composer sitting directly in the main workspace instead of a modal dialog.
type NewSessionPane struct {
	W                   *Workspace
	TargetID            string // "local", "wsl:<distro>", "ssh:<host>"
	AgentID             string // "" = plain shell, else agentcli preset ID
	agentPickedManually bool
	Cwd                 string
	Label               string
	Prompt              string
	Yolo                bool
	UseCLI              bool
	Model               string
	ThinkingLevel       string
	Worktree            bool
	worktreeErr         string
	Placement           string // "replace", "split-right", "split-below"
	editingDir          bool
	editingModel        bool
	showLabel           bool
	browsingDir         bool
	browseDir           string
	browseEntries       []string
	browseLoading       bool
	browseErr           string
	browseSeq           uint64
	browseScroll        ui.ScrollState
	browseReadDir       func(targetID, dir string) (resolvedDir string, dirs []string, err error) // optional test hook
	launching           bool
	wantFocus           bool
	promptComposing     bool
	scroll              ui.ScrollState
}

// NewNewSessionPane builds an inline NewSessionPane pre-bound to targetID & cwd.
func NewNewSessionPane(w *Workspace, targetID, cwd string) *NewSessionPane {
	if targetID == "" {
		targetID, _ = w.focusedEnvAndCwd()
		if targetID == "" {
			targetID = "local"
		}
	}
	if cwd == "" {
		_, cwd = w.suggestedCwdForTarget(targetID)
	}
	sel := settings.Current().Values().DefaultAgent
	if sel == "" {
		sel = "claude"
	}
	return &NewSessionPane{
		W:         w,
		TargetID:  targetID,
		AgentID:   sel,
		Cwd:       cwd,
		Placement: "replace",
		wantFocus: true,
	}
}

func (n *NewSessionPane) Title() string { return i18n.T("gotta.newsession.title") }
func (n *NewSessionPane) CWD() string   { return n.Cwd }
func (n *NewSessionPane) Close()        {}
func (n *NewSessionPane) Exited() bool  { return false }
func (n *NewSessionPane) OnExit(func()) {}

// OpenNewSession opens or focuses an inline New Session Canvas, optionally
// pre-populated with targetID and project directory cwd.
func (w *Workspace) OpenNewSession(targetID, cwd string) {
	w.agentAsk = nil
	if targetID == "" {
		targetID = "local"
		if fTarget, fCwd := w.focusedEnvAndCwd(); fTarget != "" && cwd == "" {
			targetID = fTarget
			if fCwd != "" {
				cwd = fCwd
			}
		}
	}
	for i, t := range w.Tabs {
		if t == nil || t.Focused == nil {
			continue
		}
		if ns, ok := t.Focused.Leaf.(*NewSessionPane); ok {
			ns.applyTargetAndDir(targetID, cwd)
			ns.wantFocus = true
			w.Activate(i)
			if _, ok := w.daemonMgrFor().envProbes[ns.TargetID]; !ok {
				w.ProbeEnvironment(ns.TargetID)
			}
			ns.maybeProbeModels()
			return
		}
	}
	ns := NewNewSessionPane(w, targetID, cwd)
	t := NewTabWith(ns)
	t.Space = w.spaceForTab(w.curSpaceKey(), t)
	w.Tabs = append(w.Tabs, t)
	w.Activate(len(w.Tabs) - 1)
	w.ProbeAllEnvironments()
	if _, ok := w.daemonMgrFor().envProbes[ns.TargetID]; !ok {
		w.ProbeEnvironment(ns.TargetID)
	}
	ns.maybeProbeModels()
	if w.invalidate != nil {
		w.invalidate()
	}
}

// OpenNewSessionReplacingEmpty morphs the blank startup tab into Kettu's
// inline New Session Canvas so launch never leaves a spare empty terminal row.
func (w *Workspace) OpenNewSessionReplacingEmpty() {
	targetID := "local"
	_, cwd := w.suggestedCwdForTarget(targetID)
	ns := NewNewSessionPane(w, targetID, cwd)
	if len(w.Tabs) == 1 && w.Tabs[0] != nil && w.Tabs[0].LeafCount() == 1 && w.Tabs[0].Focused != nil {
		n := w.Tabs[0].Focused
		if n.Leaf != nil {
			n.Leaf.Close()
		}
		n.Leaf = ns
		n.DaemonHost = ""
		n.DaemonPaneID = ""
		n.DaemonAgentID = ""
		n.DaemonLabel = ""
		n.confKey = ""
		w.Tabs[0].Focused = n
		w.Activate(0)
	} else {
		t := NewTabWith(ns)
		t.Space = w.spaceForTab(w.curSpaceKey(), t)
		w.Tabs = append(w.Tabs, t)
		w.Activate(len(w.Tabs) - 1)
	}
	w.ProbeAllEnvironments()
	if _, ok := w.daemonMgrFor().envProbes[ns.TargetID]; !ok {
		w.ProbeEnvironment(ns.TargetID)
	}
	ns.maybeProbeModels()
}

func (ns *NewSessionPane) applyTargetAndDir(targetID, cwd string) {
	if targetID != "" && targetID != ns.TargetID {
		nextCwd := cwd
		if nextCwd == "" {
			_, nextCwd = ns.W.suggestedCwdForTarget(targetID)
		}
		ns.TargetID = targetID
		ns.Cwd = nextCwd
		ns.Model = ""
		ns.editingModel = false
		ns.worktreeErr = ""
		ns.editingDir = false
		ns.browsingDir = false
		ns.browseDir = ""
		ns.browseEntries = nil
		ns.browseLoading = false
		ns.browseErr = ""
		ns.browseSeq++
		if _, ok := ns.W.daemonMgrFor().envProbes[targetID]; !ok {
			ns.W.ProbeEnvironment(targetID)
		} else {
			ns.maybeProbeModels()
		}
		return
	}
	if cwd != "" {
		ns.Cwd = cwd
		ns.worktreeErr = ""
	}
	if ns.Cwd == "" {
		_, ns.Cwd = ns.W.suggestedCwdForTarget(ns.TargetID)
	}
}

func (ns *NewSessionPane) maybeProbeModels() {
	if ns == nil || ns.W == nil {
		return
	}
	sel, agentID := ns.resolveEffectiveTargetAndAgent(ns.W.ListEnvTargets())
	if agentID == "" || !agentcli.SupportsModelProbe(agentID) {
		return
	}
	if !sel.Probed {
		if sel.Kind == agentcli.EnvLocal {
			ns.W.ProbeAgentModels(sel.ID, agentID, "", false)
		}
		return
	}
	for _, ag := range sel.Probe.Agents {
		if ag.Preset.ID == agentID && ag.Installed {
			ns.W.ProbeAgentModels(sel.ID, agentID, ag.Path, false)
			return
		}
	}
}

func (ns *NewSessionPane) closeOrBack() {
	if ns.browsingDir {
		ns.browsingDir = false
		ns.W.changed()
		return
	}
	if ns.editingDir {
		ns.editingDir = false
		ns.W.changed()
		return
	}
	if ns.editingModel {
		ns.editingModel = false
		ns.W.changed()
		return
	}
	w := ns.W
	if len(w.Tabs) <= 1 {
		return
	}
	for i, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, l := range tb.Leaves() {
			if l.Leaf == ns {
				w.CloseTab(i)
				return
			}
		}
	}
}

func (ns *NewSessionPane) pickLocalFolder() {
	def := resolveLocalAgentCwd(ns.Cwd)
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      ns.W.Win,
			Title:       i18n.T("gotta.env.browse_dir"),
			DefaultPath: def,
			Directory:   true,
		})
		if err == nil && len(paths) > 0 {
			ns.W.post(func() {
				ns.Cwd = paths[0]
				ns.editingDir = false
				ns.worktreeErr = ""
				ns.W.AddProject(ns.TargetID, ns.Cwd)
				ns.W.changed()
			})
		}
	}()
}

func posixParentDir(p string) string {
	p = strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(p), `\`, `/`), "/")
	if p == "" || p == "/" {
		return "/"
	}
	idx := strings.LastIndex(p, "/")
	if idx <= 0 {
		return "/"
	}
	return p[:idx]
}

func posixJoinDir(base, name string) string {
	base = strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(base), `\`, `/`), "/")
	name = strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(name), `\`, `/`), "/")
	if base == "" {
		return "/" + name
	}
	return base + "/" + name
}

func sortDirNames(names []string) {
	sort.Slice(names, func(i, j int) bool {
		di := strings.HasPrefix(names[i], ".")
		dj := strings.HasPrefix(names[j], ".")
		if di != dj {
			return !di
		}
		return strings.ToLower(names[i]) < strings.ToLower(names[j])
	})
}

func (ns *NewSessionPane) openRemoteFolderBrowser(sel envTarget) {
	ns.browsingDir = true
	ns.editingDir = false
	start := strings.TrimSpace(ns.Cwd)
	if start == "" || isWindowsDrivePath(start) {
		start = strings.TrimSpace(sel.Probe.HomeDir)
		if start == "" {
			start = "~"
		}
	}
	ns.loadRemoteFolder(sel, start)
}

func (ns *NewSessionPane) loadRemoteFolder(sel envTarget, dir string) {
	ns.browseSeq++
	seq := ns.browseSeq
	ns.browseLoading = true
	ns.browseErr = ""
	if dir != "" {
		ns.browseDir = dir
	}
	ns.W.changed()

	readFn := ns.browseReadDir
	probeHome := strings.TrimSpace(sel.Probe.HomeDir)
	targetID := sel.ID
	kind := sel.Kind

	go func() {
		var (
			resolved string
			dirs     []string
			err      error
		)
		if readFn != nil {
			resolved, dirs, err = readFn(targetID, dir)
		} else if kind == agentcli.EnvSSH {
			host := strings.TrimPrefix(targetID, "ssh:")
			fsys := ns.W.sshFSFor(host, nil, nil)
			if fsys == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
				sc, _ := ns.W.pool().Acquire(host, "", nil)
				if derr := sc.Dial(ctx, nil); derr != nil {
					cancel()
					err = derr
				} else {
					cancel()
					fsys = vfs.NewSSHWithBackend(host, nil, sc)
				}
			}
			if err == nil && fsys != nil {
				resolved = strings.TrimSpace(dir)
				if resolved == "" || resolved == "~" {
					if h, herr := fsys.Home(); herr == nil && h != "" {
						resolved = h
					} else if probeHome != "" {
						resolved = probeHome
					} else {
						resolved = "/"
					}
				} else if strings.HasPrefix(resolved, "~/") {
					if h, herr := fsys.Home(); herr == nil && h != "" {
						resolved = posixJoinDir(h, strings.TrimPrefix(resolved, "~/"))
					} else if probeHome != "" {
						resolved = posixJoinDir(probeHome, strings.TrimPrefix(resolved, "~/"))
					}
				}
				var ents []vfs.Entry
				ents, err = fsys.ReadDir(resolved)
				if err == nil {
					for _, e := range ents {
						if e.Dir && e.Name != "." && e.Name != ".." {
							dirs = append(dirs, e.Name)
						}
					}
					sortDirNames(dirs)
				}
			}
		} else if kind == agentcli.EnvWSL {
			distro := strings.TrimPrefix(targetID, "wsl:")
			resolved = strings.TrimSpace(dir)
			if resolved == "" || resolved == "~" {
				if probeHome != "" {
					resolved = probeHome
				} else {
					resolved = "/"
				}
			} else if strings.HasPrefix(resolved, "~/") && probeHome != "" {
				resolved = posixJoinDir(probeHome, strings.TrimPrefix(resolved, "~/"))
			}
			resolved = "/" + strings.TrimLeft(strings.ReplaceAll(resolved, `\`, "/"), "/")
			unc := "//wsl.localhost/" + distro + resolved
			if !strings.HasSuffix(unc, "/") {
				unc += "/"
			}
			var ents []vfs.Entry
			ents, err = vfs.Posix.ReadDir(unc)
			if err == nil {
				for _, e := range ents {
					if e.Dir && e.Name != "." && e.Name != ".." {
						dirs = append(dirs, e.Name)
					}
				}
				sortDirNames(dirs)
			}
		} else {
			err = fmt.Errorf("unsupported environment: %s", targetID)
		}

		ns.W.post(func() {
			if ns.browseSeq != seq || ns.TargetID != targetID {
				return
			}
			ns.browseLoading = false
			if err != nil {
				ns.browseErr = err.Error()
			} else {
				ns.browseDir = resolved
				ns.browseEntries = dirs
			}
			ns.W.changed()
		})
	}()
}

// resolveEffectiveTargetAndAgent returns the displayed target and agent ID
// without mutating ns inside View.
func (ns *NewSessionPane) resolveEffectiveTargetAndAgent(targets []envTarget) (envTarget, string) {
	var sel envTarget
	found := false
	for _, tgt := range targets {
		if tgt.ID == ns.TargetID {
			sel = tgt
			found = true
			break
		}
	}
	if !found && len(targets) > 0 {
		sel = targets[0]
	}
	agentID := ns.AgentID
	if !ns.agentPickedManually && sel.Probed && agentID != "" {
		agentID = pickInstalledAgent(sel.Probe.Agents, agentID)
	}
	return sel, agentID
}

func (ns *NewSessionPane) submitLaunch(sel envTarget, agentID string) {
	ns.submitLaunchWithOpts(sel, agentID, "", false)
}

func (ns *NewSessionPane) submitLaunchWithOpts(sel envTarget, agentID, resumeID string, contLatest bool) {
	if ns.launching {
		return
	}
	ns.TargetID = sel.ID
	ns.AgentID = agentID
	ns.worktreeErr = ""

	if ns.Worktree && agentID != "" && sel.Kind == agentcli.EnvLocal {
		repoDir := resolveLocalAgentCwd(ns.Cwd)
		ns.launching = true
		ns.W.changed()
		workerName := ns.Label
		if strings.TrimSpace(workerName) == "" {
			workerName = agentID
		}
		stamp := fmt.Sprintf("ns-%d", time.Now().UnixNano()%1_000_000)
		go func() {
			wtPath, _, err := swarm.CreateWorktree(repoDir, stamp, workerName)
			ns.W.post(func() {
				ns.launching = false
				if err != nil {
					ns.worktreeErr = err.Error()
					ns.W.changed()
					return
				}
				ns.dispatchLaunch(sel, agentID, wtPath, resumeID, contLatest)
			})
		}()
		return
	}

	ns.dispatchLaunch(sel, agentID, ns.Cwd, resumeID, contLatest)
}

func (ns *NewSessionPane) dispatchLaunch(sel envTarget, agentID, cwd, resumeID string, contLatest bool) {
	binPath := ""
	if agentID != "" {
		for _, ag := range sel.Probe.Agents {
			if ag.Preset.ID == agentID && ag.Installed {
				binPath = ag.Path
				break
			}
		}
	}
	var repTab *Tab
	var repNode *PaneNode
	placement := ns.Placement
	if placement == "" || placement == "replace" {
		placement = "replace"
		for _, tb := range ns.W.Tabs {
			if tb == nil {
				continue
			}
			for _, l := range tb.Leaves() {
				if l.Leaf == ns {
					repTab = tb
					repNode = l
					break
				}
			}
		}
	}
	var launchPreset agentcli.Preset
	var hasLaunchPreset bool
	if agentID != "" {
		launchPreset, hasLaunchPreset = agentcli.FindPreset(agentID)
	}
	caps := launchCapsFor(launchPreset, hasLaunchPreset, ns.UseCLI)
	modelVal := ""
	if caps.model {
		modelVal = ns.Model
	}
	thinkingVal := ""
	if caps.thinking {
		thinkingVal = ns.ThinkingLevel
	}
	req := LaunchAgentRequest{
		TargetID:        sel.ID,
		AgentID:         agentID,
		BinaryPath:      binPath,
		Cwd:             cwd,
		Label:           ns.Label,
		Prompt:          ns.Prompt,
		Yolo:            caps.permission && ns.Yolo,
		ResumeSessionID: resumeID,
		ContinueLatest:  contLatest,
		Model:           modelVal,
		ThinkingLevel:   thinkingVal,
		Placement:       placement,
		ReplaceTab:      repTab,
		ReplaceNode:     repNode,
	}
	if !ns.UseCLI && agentID != "" {
		if pre, ok := agentcli.FindPreset(agentID); ok && pre.SupportsStructured() {
			ns.W.LaunchStructuredAgent(req)
		} else {
			ns.W.LaunchAgent(req)
		}
	} else {
		ns.W.LaunchAgent(req)
	}
	if placement != "replace" {
		ns.Prompt = ""
		if ns.W != nil {
			ns.W.changed()
		}
	}
}

type newSessionCaps struct {
	structured bool
	permission bool
	model      bool
	thinking   bool
}

func launchCapsFor(preset agentcli.Preset, hasPreset, useCLI bool) newSessionCaps {
	if !hasPreset {
		return newSessionCaps{}
	}
	structured := preset.SupportsStructured()
	if structured && !useCLI {
		perm := false
		if spec, ok := agentproto.LookupProtocol(preset.StructuredMode); ok {
			perm = spec.Capabilities.Permission != agentproto.PermissionNone
		}
		mdl := preset.StructuredFlags.ModelFlag != "" || preset.StructuredMode == "codex-rpc"
		th := preset.StructuredFlags.ThinkingFlag != "" ||
			preset.StructuredMode == "codex-rpc" ||
			preset.StructuredMode == "claude-stream"
		return newSessionCaps{
			structured: true,
			permission: perm,
			model:      mdl,
			thinking:   th,
		}
	}
	return newSessionCaps{
		structured: structured,
		permission: len(preset.YoloArgs) > 0,
		model:      preset.Flags.ModelFlag != "",
		thinking:   preset.Flags.ThinkingFlag != "",
	}
}

// View renders Kettu's inline New Session Canvas as a calm, structured
// 2-column dropdown form followed by the focused prompt & launch card.
func (ns *NewSessionPane) View(c *ui.Context) ui.Element {
	u := c.Theme()
	w := ns.W
	targets := w.ListEnvTargets()
	sel, agentID := ns.resolveEffectiveTargetAndAgent(targets)

	var installedAgents []agentcli.DetectedAgent
	var missingAgents []agentcli.DetectedAgent
	var curAgent *agentcli.DetectedAgent
	for i := range sel.Probe.Agents {
		ag := sel.Probe.Agents[i]
		if ag.Installed {
			installedAgents = append(installedAgents, ag)
		} else {
			missingAgents = append(missingAgents, ag)
		}
		if ag.Preset.ID == agentID {
			aCopy := ag
			curAgent = &aCopy
		}
	}

	var curPreset agentcli.Preset
	var hasPreset bool
	if agentID != "" {
		curPreset, hasPreset = agentcli.FindPreset(agentID)
	}
	caps := launchCapsFor(curPreset, hasPreset, ns.UseCLI)

	var hasLiveTabs bool
	for _, tb := range w.Tabs {
		if tb != nil && !isUtilityTab(tb) {
			hasLiveTabs = true
			break
		}
	}

	probeTxt := i18n.T("gotta.newsession.probing")
	if sel.Probed {
		probeTxt = i18n.T("gotta.newsession.detected_count", len(installedAgents))
	}

	envIconFor := func(kind string) *ui.SVG {
		switch kind {
		case agentcli.EnvWSL:
			return icons.Terminal
		case agentcli.EnvSSH:
			return icons.Globe
		default:
			return icons.Monitor
		}
	}

	selectBox := func(height float32, tooltip string) ui.Element {
		box := ui.Row(c).FillWidth().Height(height).Padding(0, 10).Gap(8).Radius(7).
			Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
			AlignItems(ui.Center).Cursor(ui.CursorPointer)
		if tooltip != "" {
			box = box.Tooltip(tooltip)
		}
		if box.Hovered() {
			box = box.Background(theme.PillHover(u))
		}
		return box
	}

	compactSelect := func(active bool, tooltip string) ui.Element {
		box := ui.Row(c).Height(28).Padding(0, 8).Gap(5).Radius(6).
			AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
		if tooltip != "" {
			box = box.Tooltip(tooltip)
		}
		if active {
			box = box.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
		} else {
			box = box.Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
			if box.Hovered() {
				box = box.Background(theme.PillHover(u))
			}
		}
		return box
	}

	root := ui.Scroll(c).TrackScroll(&ns.scroll).Fill().Background(theme.PaneCardBg(u)).Focusable().
		OnShortcut(0, ui.KeyEscape, func() {
			ns.closeOrBack()
		}).
		HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyEscape && ev.Mods == 0 {
				ns.closeOrBack()
				return true
			}
			return false
		})

	return root.Children(func() {
		ui.Column(c).FillWidth().Padding(22, 28, 24, 28).AlignItems(ui.Center).Children(func() {
			ui.Column(c).FillWidth().MaxWidth(760).Gap(12).Children(func() {
				// 1. Compact Header Row
				ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Row(c).Size(28, 28).Radius(8).Background(theme.PillActive(u)).
						Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Icon(c, icons.Terminal).Size(14, 14).TextColor(u.Accent)
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, i18n.T("gotta.newsession.title")).FontSize(fonts.Scale(fonts.SizeTitle)).
							FontWeight(600).TextColor(u.Text).SingleLine().Ellipsis("…")
						ui.Text(c, i18n.T("gotta.newsession.subtitle")).FontSize(fonts.Scale(fonts.SizeCaption)).
							TextColor(u.TextMuted).Wrap()
					})
					ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, probeTxt).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).SingleLine().Shrink(0)
						refBtn := ui.Row(c).Size(26, 26).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.env.refresh"))
						if refBtn.Hovered() {
							refBtn = refBtn.Background(theme.PillHover(u))
						}
						refBtn.OnClick(func() {
							w.ProbeEnvironment(sel.ID)
						}).Children(func() {
							ui.Icon(c, icons.Refresh).Size(13, 13).TextColor(u.TextMuted)
						})
						hubBtn := ui.Row(c).Height(26).Padding(0, 8).Gap(5).Radius(6).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						hubFg := u.TextMuted
						if hubBtn.Hovered() {
							hubBtn = hubBtn.Background(theme.PillHover(u))
							hubFg = u.Text
						}
						hubBtn.OnClick(func() {
							w.OpenAgentsPage(sel.ID)
						}).Children(func() {
							ui.Text(c, i18n.T("gotta.env.sidebar_hub")).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(500).TextColor(hubFg).SingleLine()
						})
					})
				})

				// 2. Unified 2-Row Icon-First Form Card
				ui.Column(c).FillWidth().Radius(10).Background(theme.ComposerBg(u)).
					Border(1, theme.CardBorder(u)).Padding(10, 12, 6, 12).Children(func() {
					// Row 1: Environment | Agent | compact Mode toggle (when supported)
					ui.Row(c).FillWidth().Gap(0).AlignItems(ui.Start).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Children(func() {
							envBox := selectBox(32, i18n.T("gotta.newsession.row_env")+": "+sel.Name)
							envBox.PopoverMenuButton(func(m *ui.Menu) {
								for _, tgt := range targets {
									tgt := tgt
									lbl := tgt.Name
									if tgt.Probed {
										cnt := 0
										for _, ag := range tgt.Probe.Agents {
											if ag.Installed {
												cnt++
											}
										}
										lbl = fmt.Sprintf("%s  (%d)", tgt.Name, cnt)
									}
									if m.Item(lbl).Checked(tgt.ID == sel.ID).Chosen() {
										ns.applyTargetAndDir(tgt.ID, "")
										w.changed()
									}
								}
								m.Separator()
								if m.Item(i18n.T("gotta.daemon.connect_ssh")).Chosen() {
									w.OpenRemoteDaemonDialog()
								}
								if m.Item(i18n.T("gotta.env.refresh")).Chosen() {
									w.ProbeEnvironment(sel.ID)
								}
								if m.Item(i18n.T("gotta.env.sidebar_hub")).Chosen() {
									w.OpenAgentsPage(sel.ID)
								}
							}).Children(func() {
								ui.Icon(c, envIconFor(sel.Kind)).Size(13, 13).TextColor(u.Accent).Shrink(0)
								ui.Text(c, sel.Name).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).
									TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								if sel.Probed {
									ui.Text(c, fmt.Sprintf("%d", len(installedAgents))).
										FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).
										SingleLine().Shrink(0)
								}
								ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
							})
						})

						ui.Column(c).Grow(1).MinWidth(0).Padding(0, 0, 0, 8).Children(func() {
							agentIcon := icons.Terminal
							agentTitle := i18n.T("gotta.env.plain_shell")
							agentVer := ""
							if curAgent != nil {
								agentIcon = icons.ForAgent(curAgent.Preset.ID)
								agentTitle = curAgent.Preset.Name
								if curAgent.Version != "" {
									agentVer = "v" + curAgent.Version
								} else if sel.Probed && !curAgent.Installed {
									agentVer = i18n.T("gotta.newsession.not_installed")
								}
							} else if hasPreset {
								agentIcon = icons.ForAgent(curPreset.ID)
								agentTitle = curPreset.Name
								if sel.Probed {
									agentVer = i18n.T("gotta.newsession.not_installed")
								}
							}
							agBox := selectBox(32, i18n.T("gotta.newsession.row_agent"))
							agBox.PopoverMenuButton(func(m *ui.Menu) {
								for _, ag := range installedAgents {
									ag := ag
									lbl := ag.Preset.Name
									if ag.Version != "" {
										lbl += "  ·  v" + ag.Version
									}
									if m.Item(lbl).Checked(agentID == ag.Preset.ID).Chosen() {
										if ns.AgentID != ag.Preset.ID {
											ns.Model = ""
											ns.editingModel = false
										}
										ns.AgentID = ag.Preset.ID
										ns.agentPickedManually = true
										ns.maybeProbeModels()
										w.changed()
									}
								}
								if len(installedAgents) > 0 {
									m.Separator()
								}
								if m.Item(i18n.T("gotta.env.plain_shell")).Checked(agentID == "").Chosen() {
									if ns.AgentID != "" {
										ns.Model = ""
										ns.editingModel = false
									}
									ns.AgentID = ""
									ns.agentPickedManually = true
									w.changed()
								}
								if len(missingAgents) > 0 {
									m.Separator()
									m.Submenu(fmt.Sprintf("%s (%d)", i18n.T("gotta.newsession.not_installed"), len(missingAgents)), func(sm *ui.Menu) {
										for _, ag := range missingAgents {
											ag := ag
											if sm.Item(ag.Preset.Name).Checked(agentID == ag.Preset.ID).Chosen() {
												if ns.AgentID != ag.Preset.ID {
													ns.Model = ""
													ns.editingModel = false
												}
												ns.AgentID = ag.Preset.ID
												ns.agentPickedManually = true
												w.changed()
											}
										}
									})
								}
								m.Separator()
								if m.Item(i18n.T("gotta.env.sidebar_hub")).Chosen() {
									w.OpenAgentsPage(sel.ID)
								}
							}).Children(func() {
								ui.Icon(c, agentIcon).Size(13, 13).TextColor(u.Accent).Shrink(0)
								ui.Text(c, agentTitle).FontSize(fonts.Scale(fonts.SizeCaption)).FontWeight(500).
									TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								if agentVer != "" {
									ui.Text(c, agentVer).FontSize(fonts.Scale(fonts.SizeBadge)).
										TextColor(u.TextMuted).SingleLine().Shrink(0)
								}
								ui.Icon(c, icons.ChevDown).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
							})
						})

						if agentID != "" && caps.structured {
							ui.Row(c).Shrink(0).Padding(0, 0, 0, 8).Tooltip(i18n.T("gotta.newsession.opt_mode")).Children(func() {
								ui.Row(c).Height(32).Padding(2, 2).Gap(2).Radius(7).Shrink(0).
									Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
									AlignItems(ui.Center).Children(func() {
									nativeActive := !ns.UseCLI
									natBg := ui.Transparent
									natFg := u.TextMuted
									if nativeActive {
										natBg = theme.PillActive(u)
										natFg = u.Accent
									}
									natBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(5).Shrink(0).
										Background(natBg).Justify(ui.Center).AlignItems(ui.Center).
										Cursor(ui.CursorPointer)
									if !nativeActive && natBtn.Hovered() {
										natBtn = natBtn.Background(theme.PillHover(u))
									}
									natBtn.OnClick(func() {
										ns.UseCLI = false
										w.changed()
									}).Children(func() {
										ui.Text(c, i18n.T("gotta.proto.mode_native", curPreset.ProtocolBadge())).
											FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
											TextColor(natFg).SingleLine()
									})

									cliActive := ns.UseCLI
									cliBg := ui.Transparent
									cliFg := u.TextMuted
									if cliActive {
										cliBg = theme.PillActive(u)
										cliFg = u.Text
									}
									cliBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(5).Shrink(0).
										Background(cliBg).Justify(ui.Center).AlignItems(ui.Center).
										Cursor(ui.CursorPointer)
									if !cliActive && cliBtn.Hovered() {
										cliBtn = cliBtn.Background(theme.PillHover(u))
									}
									cliBtn.OnClick(func() {
										ns.UseCLI = true
										w.changed()
									}).Children(func() {
										ui.Text(c, i18n.T("gotta.proto.mode_cli")).
											FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
											TextColor(cliFg).SingleLine()
									})
								})
							})
						} else {
							ui.Box(c).Size(0, 0)
						}
					})

					// Row 2: Merged Directory + Capability-Driven Options Bar (icon-first)
					ui.Row(c).FillWidth().Padding(8, 0, 0, 0).Wrap().Gap(0).AlignItems(ui.Center).Children(func() {
						// 1. Directory dropdown (icon + path only)
						ui.Row(c).Shrink(0).Padding(0, 6, 4, 0).Children(func() {
							dirDisplay := shortHeaderPath(ns.Cwd)
							if dirDisplay == "" {
								dirDisplay = "~"
							}
							dirBox := compactSelect(false, ns.Cwd)
							_, projects := w.sidebarProjects("")
							quickDirs, _ := w.suggestedCwdForTarget(sel.ID)
							dirBox.PopoverMenuButton(func(m *ui.Menu) {
								if m.Item(i18n.T("gotta.newsession.pick_dir")).Chosen() {
									if sel.Kind == agentcli.EnvLocal {
										ns.pickLocalFolder()
									} else {
										ns.openRemoteFolderBrowser(sel)
									}
								}
								m.Separator()

								var sameProjects, otherProjects []sidebarProject
								for _, p := range projects {
									if p.targetID == sel.ID {
										sameProjects = append(sameProjects, p)
									} else {
										otherProjects = append(otherProjects, p)
									}
								}
								limit := min(len(sameProjects), 8)
								seenDirs := make([]struct{ targetID, dir string }, 0, limit+len(quickDirs))
								for _, p := range sameProjects[:limit] {
									p := p
									lbl := p.name
									if sp := shortHeaderPath(p.dir); sp != "" && sp != p.name {
										lbl += "  ·  " + sp
									}
									seenDirs = append(seenDirs, struct{ targetID, dir string }{p.targetID, p.dir})
									if m.Item(lbl).Checked(w.sameProject(p.targetID, p.dir, sel.ID, ns.Cwd)).Chosen() {
										ns.applyTargetAndDir(p.targetID, p.dir)
										ns.editingDir = false
										w.changed()
									}
								}
								var extra []string
								for _, qd := range quickDirs {
									dup := false
									for _, sd := range seenDirs {
										if w.sameProject(sd.targetID, sd.dir, sel.ID, qd) ||
											(sd.targetID == sel.ID && strings.EqualFold(sd.dir, qd)) {
											dup = true
											break
										}
									}
									if !dup {
										extra = append(extra, qd)
									}
								}
								if limit > 0 && len(extra) > 0 {
									m.Separator()
								}
								for _, qd := range extra {
									qd := qd
									if m.Item(qd).Checked(strings.EqualFold(qd, ns.Cwd)).Chosen() {
										ns.Cwd = qd
										ns.editingDir = false
										ns.browsingDir = false
										ns.worktreeErr = ""
										w.changed()
									}
								}
								if len(otherProjects) > 0 {
									if limit > 0 || len(extra) > 0 {
										m.Separator()
									}
									m.Submenu(i18n.T("gotta.newsession.other_envs"), func(sm *ui.Menu) {
										otherLim := min(len(otherProjects), 8)
										for _, p := range otherProjects[:otherLim] {
											p := p
											lbl := p.name
											if sp := shortHeaderPath(p.dir); sp != "" && sp != p.name {
												lbl += "  ·  " + sp
											}
											if p.envLabel != "" {
												lbl += "  " + p.envLabel
											}
											if sm.Item(lbl).Chosen() {
												ns.applyTargetAndDir(p.targetID, p.dir)
												ns.editingDir = false
												w.changed()
											}
										}
									})
								}
								m.Separator()
								if m.Item(i18n.T("gotta.newsession.edit_dir")).Chosen() {
									ns.editingDir = !ns.editingDir
									if ns.editingDir {
										ns.browsingDir = false
									}
									w.changed()
								}
							}).Children(func() {
								ui.Icon(c, icons.ProjectFolder).Size(12, 12).TextColor(u.Accent).Shrink(0)
								ui.Text(c, dirDisplay).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
									TextColor(u.Text).SingleLine().MaxWidth(180).Ellipsis("…")
								ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
							})
						})

						// 2. Folder browse icon button (local OS dialog or inline remote/WSL browser)
						ui.Row(c).Shrink(0).Padding(0, 6, 4, 0).Children(func() {
							brActive := ns.browsingDir && sel.Kind != agentcli.EnvLocal
							brTip := i18n.T("gotta.env.browse_dir")
							if sel.Kind != agentcli.EnvLocal {
								brTip = i18n.T("gotta.newsession.browse_title")
							}
							brBtn := ui.Row(c).Size(28, 28).Radius(6).
								Justify(ui.Center).AlignItems(ui.Center).
								Cursor(ui.CursorPointer).Shrink(0).Tooltip(brTip)
							brFg := u.TextMuted
							if brActive {
								brBtn = brBtn.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
								brFg = u.Accent
							} else {
								brBtn = brBtn.Background(theme.InputBg(u)).Border(1, theme.CardBorder(u))
								if brBtn.Hovered() {
									brBtn = brBtn.Background(theme.PillHover(u))
									brFg = u.Text
								}
							}
							brBtn.OnClick(func() {
								if sel.Kind == agentcli.EnvLocal {
									ns.pickLocalFolder()
								} else if ns.browsingDir {
									ns.browsingDir = false
									w.changed()
								} else {
									ns.openRemoteFolderBrowser(sel)
								}
							}).Children(func() {
								ui.Icon(c, icons.FolderOpen).Size(13, 13).TextColor(brFg)
							})
						})

						// 3. Permission compact dropdown (icon + value only)
						if agentID != "" && caps.permission {
							ui.Row(c).Shrink(0).Padding(0, 6, 4, 0).Children(func() {
								permLabel := i18n.T("gotta.newsession.ask_mode")
								permFg := u.Text
								icCol := u.TextMuted
								if ns.Yolo {
									permLabel = i18n.T("gotta.newsession.yolo_mode")
									permFg = theme.StatusBlocked(u)
									icCol = theme.StatusBlocked(u)
								}
								permBox := compactSelect(ns.Yolo, i18n.T("gotta.newsession.opt_perm"))
								permBox.PopoverMenuButton(func(m *ui.Menu) {
									if m.Item(i18n.T("gotta.newsession.ask_mode")).Checked(!ns.Yolo).Chosen() {
										ns.Yolo = false
										w.changed()
									}
									if m.Item(i18n.T("gotta.newsession.yolo_mode")).Checked(ns.Yolo).Chosen() {
										ns.Yolo = true
										w.changed()
									}
								}).Children(func() {
									ui.Icon(c, icons.Lock).Size(11, 11).TextColor(icCol).Shrink(0)
									ui.Text(c, permLabel).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
										TextColor(permFg).SingleLine().Shrink(0)
									ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
								})
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// 4. Model compact dropdown (sparkles icon + value only)
						if agentID != "" && caps.model {
							ui.Row(c).Shrink(0).Padding(0, 6, 4, 0).Children(func() {
								mdlVal := ns.Model
								mdlTip := i18n.T("gotta.newsession.model")
								mdlFg := u.Text
								mdlIc := u.Accent
								if mdlVal == "" {
									mdlVal = i18n.T("gotta.newsession.default")
									mdlFg = u.TextMuted
									mdlIc = u.TextMuted
								} else {
									mdlTip = mdlTip + ": " + ns.Model
									if idx := strings.IndexByte(mdlVal, '/'); idx >= 0 && idx < len(mdlVal)-1 {
										mdlVal = mdlVal[idx+1:]
									}
								}
								mdlBox := compactSelect(ns.Model != "", mdlTip)
								mdlBox.PopoverMenuButton(func(m *ui.Menu) {
									if m.Item(i18n.T("gotta.newsession.default")).Checked(ns.Model == "").Chosen() {
										ns.Model = ""
										ns.editingModel = false
										w.changed()
									}
									cached := w.CachedAgentModels(sel.ID, agentID)
									if len(cached) > 0 {
										m.Separator()
										byProv := map[string][]agentproto.ModelOption{}
										var providers []string
										for _, pm := range cached {
											pKey := strings.TrimSpace(pm.Provider)
											if _, seen := byProv[pKey]; !seen {
												providers = append(providers, pKey)
											}
											byProv[pKey] = append(byProv[pKey], pm)
										}
										modelItemLabel := func(pm agentproto.ModelOption, withProv bool) string {
											name := strings.TrimSpace(pm.Name)
											if name == "" {
												name = pm.ID
											}
											if withProv && strings.TrimSpace(pm.Provider) != "" {
												return name + "  ·  " + strings.TrimSpace(pm.Provider)
											}
											return name
										}
										if len(cached) > 12 && len(providers) > 1 {
											for _, prov := range providers {
												prov := prov
												list := byProv[prov]
												subTitle := prov
												if subTitle == "" {
													subTitle = i18n.T("gotta.newsession.default")
												}
												subTitle = fmt.Sprintf("%s (%d)", subTitle, len(list))
												m.Submenu(subTitle, func(sm *ui.Menu) {
													for _, pm := range list {
														pm := pm
														if sm.Item(modelItemLabel(pm, false)).Checked(ns.Model == pm.ID).Chosen() {
															ns.Model = pm.ID
															ns.editingModel = false
															w.changed()
														}
													}
												})
											}
										} else {
											multiProv := len(providers) > 1
											for _, pm := range cached {
												pm := pm
												if m.Item(modelItemLabel(pm, multiProv)).Checked(ns.Model == pm.ID).Chosen() {
													ns.Model = pm.ID
													ns.editingModel = false
													w.changed()
												}
											}
										}
									} else if w.IsProbingAgentModels(sel.ID, agentID) {
										m.Separator()
										m.Item(i18n.T("gotta.newsession.models_loading")).Disabled(true)
									} else {
										m.Separator()
										m.Item(i18n.T("gotta.newsession.models_on_launch")).Disabled(true)
									}
									m.Separator()
									if agentcli.SupportsModelProbe(agentID) && curAgent != nil && curAgent.Installed {
										if m.Item(i18n.T("gotta.newsession.refresh_models")).Chosen() {
											w.ProbeAgentModels(sel.ID, agentID, curAgent.Path, true)
										}
									}
									if m.Item(i18n.T("gotta.newsession.custom_model")).Chosen() {
										ns.editingModel = !ns.editingModel
										w.changed()
									}
								}).Children(func() {
									ui.Icon(c, icons.Sparkles).Size(11, 11).TextColor(mdlIc).Shrink(0)
									ui.Text(c, mdlVal).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
										TextColor(mdlFg).SingleLine().MaxWidth(140).Ellipsis("…")
									ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
								})
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// 5. Thinking compact dropdown (brain icon + value only)
						if agentID != "" && caps.thinking {
							ui.Row(c).Shrink(0).Padding(0, 6, 4, 0).Children(func() {
								thVal := ns.ThinkingLevel
								thFg := u.Text
								thIc := u.Accent
								if thVal == "" {
									thVal = i18n.T("gotta.newsession.default")
									thFg = u.TextMuted
									thIc = u.TextMuted
								}
								thBox := compactSelect(ns.ThinkingLevel != "", i18n.T("gotta.newsession.thinking"))
								thBox.PopoverMenuButton(func(m *ui.Menu) {
									for _, lv := range []string{"", "low", "medium", "high", "max"} {
										lv := lv
										lbl := lv
										if lbl == "" {
											lbl = i18n.T("gotta.newsession.default")
										}
										if m.Item(lbl).Checked(ns.ThinkingLevel == lv).Chosen() {
											ns.ThinkingLevel = lv
											w.changed()
										}
									}
								}).Children(func() {
									ui.Icon(c, icons.Brain).Size(11, 11).TextColor(thIc).Shrink(0)
									ui.Text(c, thVal).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
										TextColor(thFg).SingleLine().Shrink(0)
									ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
								})
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// 6. Placement compact ghost dropdown (icon + value only)
						if hasLiveTabs {
							ui.Row(c).Shrink(0).Padding(0, 6, 4, 0).Children(func() {
								placeIcon := icons.PiP
								placeLabel := i18n.T("gotta.newsession.open_here")
								switch ns.Placement {
								case "split-right":
									placeIcon = icons.PanelRight
									placeLabel = i18n.T("gotta.env.place_right")
								case "split-below":
									placeIcon = icons.PanelBottom
									placeLabel = i18n.T("gotta.env.place_below")
								}
								plBtn := ui.Row(c).Height(28).Padding(0, 7).Gap(5).Radius(6).
									AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
									Tooltip(i18n.T("gotta.newsession.opt_place"))
								plFg := u.TextMuted
								if plBtn.Hovered() {
									plBtn = plBtn.Background(theme.PillHover(u))
									plFg = u.Text
								}
								plBtn.PopoverMenuButton(func(m *ui.Menu) {
									curPlace := ns.Placement
									if curPlace == "" {
										curPlace = "replace"
									}
									for _, opt := range []struct{ id, key string }{
										{"replace", "gotta.newsession.open_here"},
										{"split-right", "gotta.env.place_right"},
										{"split-below", "gotta.env.place_below"},
									} {
										opt := opt
										if m.Item(i18n.T(opt.key)).Checked(curPlace == opt.id).Chosen() {
											ns.Placement = opt.id
											w.changed()
										}
									}
								}).Children(func() {
									ui.Icon(c, placeIcon).Size(12, 12).TextColor(plFg).Shrink(0)
									ui.Text(c, placeLabel).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
										TextColor(plFg).SingleLine().Shrink(0)
									ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
								})
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// 7. Isolated Worktree compact toggle (git branch icon)
						if agentID != "" && sel.Kind == agentcli.EnvLocal {
							ui.Row(c).Shrink(0).Padding(0, 6, 4, 0).Children(func() {
								wtRow := ui.Row(c).Height(28).Padding(0, 7).Gap(5).Radius(6).
									AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
									Tooltip(i18n.T("gotta.newsession.worktree_desc"))
								wtFg := u.TextMuted
								wtIc := u.TextMuted
								if ns.Worktree {
									wtRow = wtRow.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
									wtFg = u.Text
									wtIc = u.Accent
								} else if wtRow.Hovered() {
									wtRow = wtRow.Background(theme.PillHover(u))
									wtFg = u.Text
									wtIc = u.Text
								}
								wtRow.OnClick(func() {
									ns.Worktree = !ns.Worktree
									ns.worktreeErr = ""
									ns.wantFocus = true
									w.changed()
								}).Children(func() {
									ui.Icon(c, icons.GitBranch).Size(12, 12).TextColor(wtIc).Shrink(0)
									ui.Text(c, i18n.T("gotta.newsession.worktree")).
										FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
										TextColor(wtFg).SingleLine()
								})
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// 8. Session label icon toggle
						ui.Row(c).Shrink(0).Padding(0, 0, 4, 0).Children(func() {
							trimmedLbl := strings.TrimSpace(ns.Label)
							lblFg := u.TextMuted
							lblBtn := ui.Row(c).Height(28).Radius(6).
								Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
								Tooltip(i18n.T("gotta.newsession.label_btn"))
							if trimmedLbl == "" {
								lblBtn = lblBtn.Width(28)
							} else {
								lblBtn = lblBtn.Padding(0, 8).Gap(5)
							}
							if ns.showLabel || trimmedLbl != "" {
								lblBtn = lblBtn.Background(theme.PillActive(u))
								lblFg = u.Accent
							} else if lblBtn.Hovered() {
								lblBtn = lblBtn.Background(theme.PillHover(u))
								lblFg = u.Text
							}
							lblBtn.OnClick(func() {
								ns.showLabel = !ns.showLabel
								w.changed()
							}).Children(func() {
								ui.Icon(c, icons.Bookmark).Size(12, 12).TextColor(lblFg).Shrink(0)
								if trimmedLbl != "" {
									ui.Text(c, trimmedLbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
										TextColor(u.Text).SingleLine().MaxWidth(120).Ellipsis("…")
								}
							})
						})
					})

					// Inline remote/WSL folder browser underneath Row 2
					if ns.browsingDir && sel.Kind != agentcli.EnvLocal {
						ui.Column(c).FillWidth().Padding(6, 0, 4, 0).Children(func() {
							ui.Column(c).FillWidth().Radius(8).Background(theme.InputBg(u)).
								Border(1, theme.CardBorder(u)).Padding(8, 10).Gap(6).Children(func() {
								curBrowse := ns.browseDir
								if curBrowse == "" {
									curBrowse = ns.Cwd
								}
								canUp := curBrowse != "" && curBrowse != "/" && curBrowse != "~"
								ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
									upBtn := ui.Row(c).Size(24, 24).Radius(5).
										Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
										Tooltip(i18n.T("gotta.newsession.browse_up"))
									upFg := u.TextMuted.Alpha(0.35)
									if canUp {
										upBtn = upBtn.Cursor(ui.CursorPointer)
										upFg = u.TextMuted
										if upBtn.Hovered() {
											upBtn = upBtn.Background(theme.PillHover(u))
											upFg = u.Text
										}
									}
									upBtn.OnClick(func() {
										if canUp && !ns.browseLoading {
											ns.loadRemoteFolder(sel, posixParentDir(curBrowse))
										}
									}).Children(func() {
										ui.Icon(c, icons.ArrowUp).Size(12, 12).TextColor(upFg)
									})

									ui.Text(c, curBrowse).FontSize(fonts.Scale(fonts.SizeBadge)).
										FontWeight(500).TextColor(u.Text).Grow(1).MinWidth(0).
										SingleLine().Ellipsis("…")

									refBtn := ui.Row(c).Size(24, 24).Radius(5).
										Justify(ui.Center).AlignItems(ui.Center).
										Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.env.refresh"))
									if refBtn.Hovered() {
										refBtn = refBtn.Background(theme.PillHover(u))
									}
									refBtn.OnClick(func() {
										if !ns.browseLoading {
											ns.loadRemoteFolder(sel, curBrowse)
										}
									}).Children(func() {
										ui.Icon(c, icons.Refresh).Size(12, 12).TextColor(u.TextMuted)
									})

									useBtn := ui.Row(c).Height(24).Padding(0, 10).Radius(5).
										Background(u.Accent).Justify(ui.Center).AlignItems(ui.Center).
										Cursor(ui.CursorPointer).Shrink(0)
									if useBtn.Hovered() {
										useBtn = useBtn.Background(u.Accent.Alpha(0.88))
									}
									useBtn.OnClick(func() {
										if curBrowse != "" {
											ns.Cwd = curBrowse
											ns.browsingDir = false
											ns.worktreeErr = ""
											w.AddProject(sel.ID, ns.Cwd)
											w.changed()
										}
									}).Children(func() {
										ui.Text(c, i18n.T("gotta.newsession.browse_select")).
											FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
											TextColor(u.AccentText).SingleLine()
									})

									clsBtn := ui.Row(c).Size(24, 24).Radius(5).
										Justify(ui.Center).AlignItems(ui.Center).
										Cursor(ui.CursorPointer).Shrink(0)
									if clsBtn.Hovered() {
										clsBtn = clsBtn.Background(theme.PillHover(u))
									}
									clsBtn.OnClick(func() {
										ns.browsingDir = false
										w.changed()
									}).Children(func() {
										ui.Icon(c, icons.Close).Size(12, 12).TextColor(u.TextMuted)
									})
								})

								ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

								ui.Scroll(c).TrackScroll(&ns.browseScroll).FillWidth().Height(180).Children(func() {
									ui.Column(c).FillWidth().Gap(2).Children(func() {
										if ns.browseLoading {
											ui.Row(c).FillWidth().Height(48).Gap(8).
												Justify(ui.Center).AlignItems(ui.Center).Children(func() {
												ui.Spinner(c).Size(13, 13).TextColor(u.Accent)
												ui.Text(c, i18n.T("gotta.newsession.browse_loading")).
													FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
											})
										} else if ns.browseErr != "" {
											ui.Row(c).FillWidth().Padding(8, 6).Gap(8).AlignItems(ui.Center).Children(func() {
												ui.Text(c, ns.browseErr).FontSize(fonts.Scale(fonts.SizeBadge)).
													TextColor(theme.StatusError(u)).Grow(1).MinWidth(0).Wrap()
												rtBtn := ui.Row(c).Height(24).Padding(0, 10).Radius(5).
													Background(theme.PillHover(u)).Justify(ui.Center).
													AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
												rtBtn.OnClick(func() {
													ns.loadRemoteFolder(sel, curBrowse)
												}).Children(func() {
													ui.Text(c, i18n.T("gotta.newsession.browse_retry")).
														FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
														TextColor(u.Text).SingleLine()
												})
											})
										} else if len(ns.browseEntries) == 0 {
											ui.Row(c).FillWidth().Height(44).
												Justify(ui.Center).AlignItems(ui.Center).Children(func() {
												ui.Text(c, i18n.T("gotta.newsession.browse_empty")).
													FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine()
											})
										} else {
											for _, name := range ns.browseEntries {
												name := name
												full := posixJoinDir(curBrowse, name)
												row := ui.Row(c).FillWidth().Height(26).Padding(0, 6).Gap(6).
													Radius(5).AlignItems(ui.Center).Cursor(ui.CursorPointer)
												hov := row.Hovered()
												if hov {
													row = row.Background(theme.PillHover(u))
												}
												row.OnClick(func() {
													ns.loadRemoteFolder(sel, full)
												}).Children(func() {
													ui.Icon(c, icons.FolderOpen).Size(12, 12).
														TextColor(u.Accent.Alpha(0.85)).Shrink(0)
													ui.Text(c, name).FontSize(fonts.Scale(fonts.SizeBadge)).
														FontWeight(500).TextColor(u.Text).
														Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
													chkBtn := ui.Row(c).Size(20, 20).Radius(4).
														Justify(ui.Center).AlignItems(ui.Center).
														Cursor(ui.CursorPointer).Shrink(0).
														Tooltip(i18n.T("gotta.newsession.browse_select"))
													if chkBtn.Hovered() {
														chkBtn = chkBtn.Background(theme.PillActive(u))
													}
													chkBtn.OnClick(func() {
														ns.Cwd = full
														ns.browsingDir = false
														ns.worktreeErr = ""
														w.AddProject(sel.ID, ns.Cwd)
														w.changed()
													}).Children(func() {
														icCol := u.TextMuted.Alpha(0.6)
														if hov {
															icCol = u.Accent
														}
														ui.Icon(c, icons.Check).Size(11, 11).TextColor(icCol)
													})
												})
											}
										}
									})
								})
							})
						})
					} else {
						ui.Box(c).Size(0, 0)
					}

					// Inline editors underneath Row 2
					if ns.editingDir {
						ui.Row(c).FillWidth().Padding(6, 0, 4, 0).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &ns.Cwd).Grow(1).Height(28).FontSize(fonts.Scale(fonts.SizeCaption)).
								Placeholder(i18n.T("gotta.env.cwd_hint")).Radius(7).
								Background(theme.InputBg(u)).Border(1, u.Accent).
								OnSubmit(func() {
									ns.editingDir = false
									ns.worktreeErr = ""
									w.AddProject(sel.ID, ns.Cwd)
									w.changed()
								})
							okBtn := ui.Row(c).Height(28).Padding(0, 12).Radius(7).Background(u.Accent).
								Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							okBtn.OnClick(func() {
								ns.editingDir = false
								ns.worktreeErr = ""
								w.AddProject(sel.ID, ns.Cwd)
								w.changed()
							}).Children(func() {
								ui.Text(c, i18n.T("gotta.newsession.apply")).
									FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
									TextColor(u.AccentText).SingleLine()
							})
						})
					} else {
						ui.Box(c).Size(0, 0)
					}

					if agentID != "" && ns.editingModel && caps.model {
						ui.Row(c).FillWidth().Padding(6, 0, 4, 0).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &ns.Model).Grow(1).Height(28).FontSize(fonts.Scale(fonts.SizeCaption)).
								Placeholder("provider/model").Radius(7).
								Background(theme.InputBg(u)).Border(1, u.Accent).
								OnSubmit(func() {
									ns.editingModel = false
									w.changed()
								})
							mOkBtn := ui.Row(c).Height(28).Padding(0, 12).Radius(7).Background(u.Accent).
								Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							mOkBtn.OnClick(func() {
								ns.editingModel = false
								w.changed()
							}).Children(func() {
								ui.Text(c, i18n.T("gotta.newsession.apply")).
									FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
									TextColor(u.AccentText).SingleLine()
							})
						})
					} else {
						ui.Box(c).Size(0, 0)
					}

					if ns.showLabel {
						ui.Row(c).FillWidth().Padding(6, 0, 4, 0).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.TextInput(c, &ns.Label).Grow(1).Height(28).FontSize(fonts.Scale(fonts.SizeCaption)).
								Placeholder(i18n.T("gotta.daemon.label_hint")).Radius(7).
								Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
								OnSubmit(func() {
									if !ns.launching {
										ns.submitLaunch(sel, agentID)
									}
								})
						})
					} else {
						ui.Box(c).Size(0, 0)
					}
				})

				// 3. Focused Prompt & Launch Card
				ui.Column(c).FillWidth().Radius(10).Background(theme.ComposerBg(u)).
					Border(1, theme.ComposerBorder(u)).Padding(10, 14, 10, 14).Gap(8).Children(func() {
					promptHint := i18n.T("gotta.newsession.prompt_agent")
					if agentID == "" {
						promptHint = i18n.T("gotta.newsession.prompt_shell")
					}
					promptLines := strings.Count(ns.Prompt, "\n") + 1
					promptH := float32(min(max(promptLines*20+16, 48), 132))
					inp := ui.TextArea(c, &ns.Prompt).FillWidth().MinHeight(48).Height(promptH).
						FontSize(fonts.Scale(fonts.SizeItem)).
						Placeholder(promptHint).Background(ui.Transparent).Border(0, ui.Transparent).
						OnTextKey(func(k ui.TextKey) bool {
							if ns.promptComposing {
								return false
							}
							if k.Key == ui.KeyEscape && k.Mods == 0 {
								ns.closeOrBack()
								return true
							}
							if k.Key == ui.KeyEnter && k.Mods == 0 {
								if !ns.launching {
									ns.Prompt = k.Text()
									ns.submitLaunch(sel, agentID)
									k.SetText(ns.Prompt)
								}
								return true
							}
							return false
						})
					ns.promptComposing = inp.Composing()
					if ns.wantFocus {
						inp.Focus()
						ns.wantFocus = false
					}

					if ns.worktreeErr != "" {
						ui.Row(c).FillWidth().Padding(6, 8).Radius(6).
							Background(theme.StatusError(u).Alpha(0.12)).Children(func() {
							ui.Text(c, ns.worktreeErr).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(theme.StatusError(u)).Wrap()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}

					// Build concise live summary without duplicating interactive button labels.
					summaryParts := []string{}
					if d := shortHeaderPath(ns.Cwd); d != "" {
						summaryParts = append(summaryParts, d)
					}
					if agentID == "" {
						summaryParts = append(summaryParts, "Shell")
					} else {
						aName := agentID
						if curAgent != nil {
							aName = curAgent.Preset.Name
						} else if hasPreset {
							aName = curPreset.Name
						}
						if hasPreset && curPreset.SupportsStructured() {
							if ns.UseCLI {
								summaryParts = append(summaryParts, aName+" (raw)")
							} else {
								summaryParts = append(summaryParts, aName+" ("+curPreset.ProtocolBadge()+")")
							}
						} else {
							summaryParts = append(summaryParts, aName)
						}
						if caps.permission && ns.Yolo {
							summaryParts = append(summaryParts, "YOLO")
						}
						if ns.Worktree && sel.Kind == agentcli.EnvLocal {
							summaryParts = append(summaryParts, "worktree")
						}
					}
					summaryTxt := strings.Join(summaryParts, " · ")

					ui.Row(c).FillWidth().Height(30).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, summaryTxt).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

						// Resume session popover button
						if agentID != "" {
							resBtn := ui.Row(c).Height(28).Padding(0, 10).Gap(5).Radius(7).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							resFg := u.TextMuted
							if resBtn.Hovered() {
								resBtn = resBtn.Background(theme.PillHover(u))
								resFg = u.Text
							}
							resBtn.PopoverMenuButton(func(m *ui.Menu) {
								if m.Item(i18n.T("gotta.composer.continue_latest")).Chosen() {
									ns.submitLaunchWithOpts(sel, agentID, "", true)
								}
								m.Separator()
								saved := agentproto.DefaultHistory().ListResumableInScope(agentID, sel.ID, ns.Cwd, "", true, 12)
								if len(saved) == 0 {
									m.Item(i18n.T("gotta.composer.no_sessions_dir")).Disabled(true)
								} else {
									for _, ss := range saved {
										ss := ss
										lbl := ss.Title
										if lbl == "" {
											lbl = ss.SessionID
										}
										if ss.Model != "" {
											lbl += "  ·  " + ss.Model
										}
										if m.Item(lbl).Chosen() {
											ns.submitLaunchWithOpts(sel, agentID, ss.ResumeToken(), false)
										}
									}
								}
								allSaved := agentproto.DefaultHistory().ListResumableInScope(agentID, sel.ID, ns.Cwd, "", false, 15)
								if len(allSaved) > len(saved) {
									m.Separator()
									m.Submenu(i18n.T("gotta.composer.all_dirs"), func(sm *ui.Menu) {
										for _, ss := range allSaved {
											ss := ss
											lbl := ss.Title
											if lbl == "" {
												lbl = ss.SessionID
											}
											if dir := shortHeaderPath(ss.Cwd); dir != "" {
												lbl += "  ·  " + dir
											}
											if sm.Item(lbl).Chosen() {
												ns.submitLaunchWithOpts(sel, agentID, ss.ResumeToken(), false)
											}
										}
									})
								}
							}).Children(func() {
								ui.Icon(c, icons.History).Size(12, 12).TextColor(resFg).Shrink(0)
								ui.Text(c, i18n.T("gotta.composer.resume")).FontSize(fonts.Scale(fonts.SizeCaption)).
									FontWeight(500).TextColor(resFg).SingleLine()
							})
						} else {
							ui.Box(c).Size(0, 0)
						}

						// Primary Launch Button
						goBtn := ui.Row(c).Height(30).Padding(0, 16).Gap(6).Radius(15).
							Background(u.Accent).Justify(ui.Center).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0)
						if goBtn.Hovered() && !ns.launching {
							goBtn = goBtn.Background(u.Accent.Alpha(0.88))
						}
						goBtn.OnClick(func() {
							if !ns.launching {
								ns.submitLaunch(sel, agentID)
							}
						}).Children(func() {
							if ns.launching {
								ui.Spinner(c).Size(12, 12).TextColor(u.AccentText)
								ui.Text(c, i18n.T("gotta.proto.starting")).FontSize(fonts.Scale(fonts.SizeCaption)).
									FontWeight(600).TextColor(u.AccentText).SingleLine()
							} else {
								ui.Text(c, i18n.T("gotta.newsession.start")).FontSize(fonts.Scale(fonts.SizeCaption)).
									FontWeight(600).TextColor(u.AccentText).SingleLine()
							}
						})
					})
				})
			})
		})
	})
}
