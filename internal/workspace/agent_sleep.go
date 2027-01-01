package workspace

import (
	"context"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"gotta/internal/agentcfg"
	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/daemon"
	"gotta/internal/i18n"
	"gotta/internal/settings"
)

type agentSleepState struct {
	AgentID        string
	AgentName      string
	TargetID       string
	Cwd            string
	Label          string
	BinPath        string
	ResumeToken    string
	SessionID      string
	SessionFile    string
	Model          string
	ThinkingLevel  string
	Title          string
	Protocol       string
	HandoffContext string
	Yolo           bool
	Usage          agentproto.Usage
	Entries        []agentproto.Entry
	StartedAt      time.Time
}

func (p *AgentSessionPane) touchActivity() {
	if p != nil {
		p.lastActivityAt = time.Now()
	}
}

// IsSleeping reports whether this agent pane's backend process has been
// hibernated to free memory while keeping its transcript visible.
func (p *AgentSessionPane) IsSleeping() bool {
	return p != nil && p.sleeping
}

func (w *Workspace) canAutoSleepAgent(t *Tab, p *AgentSessionPane, now time.Time, threshold time.Duration) bool {
	if w == nil || threshold <= 0 || p == nil || p.sleeping || p.resuming || p.closed || p.pendingOp != "" {
		return false
	}
	if t == nil || t == w.ActiveTab() {
		return false
	}
	if p.Sess == nil || p.Sess.Exited() {
		return false
	}
	if p.lastActivityAt.IsZero() || now.Sub(p.lastActivityAt) < threshold {
		return false
	}
	snap := p.Sess.Snapshot()
	if snap.State != agentproto.StateIdle && snap.State != agentproto.StateDone {
		return false
	}
	if snap.PendingApproval != nil && !snap.PendingApproval.Resolved {
		return false
	}
	if len(snap.QueuedPrompts) > 0 {
		return false
	}
	return true
}

// SleepAgentSession hibernates an idle structured agent session: stops its
// live backend/daemon process to reclaim RAM, releases decoded image caches,
// and keeps the full transcript visible with a Sleeping badge.
func (w *Workspace) SleepAgentSession(p *AgentSessionPane) bool {
	if w == nil || p == nil || p.sleeping || p.resuming || p.closed || p.Sess == nil {
		return false
	}
	var tab *Tab
	var node *PaneNode
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if n.Leaf == p {
				tab, node = tb, n
				break
			}
		}
		if node != nil {
			break
		}
	}
	if tab == nil || node == nil {
		return false
	}
	prev := p.Sess.Snapshot()
	if prev.State != agentproto.StateIdle && prev.State != agentproto.StateDone {
		return false
	}
	if prev.PendingApproval != nil && !prev.PendingApproval.Resolved {
		return false
	}

	agentID := strings.TrimSpace(p.AgentID)
	if agentID == "" {
		agentID = strings.TrimSpace(prev.AgentID)
	}
	targetID := strings.TrimSpace(p.TargetID)
	if targetID == "" {
		targetID = strings.TrimSpace(node.TargetID)
	}
	if targetID == "" {
		targetID = "local"
	}
	cwd := strings.TrimSpace(p.CWD())
	if cwd == "" {
		cwd = strings.TrimSpace(node.DaemonCwd)
	}
	if cwd == "" {
		cwd = strings.TrimSpace(prev.Cwd)
	}

	tok := ""
	if pre, ok := agentcli.FindPreset(agentID); ok && pre.ResumeByFile && strings.TrimSpace(prev.SessionFile) != "" {
		tok = strings.TrimSpace(prev.SessionFile)
	} else {
		tok = strings.TrimSpace(prev.SessionID)
	}
	handoff := ""
	if tok == "" && len(prev.Entries) > 0 && p.Sess != nil {
		handoff = p.Sess.BuildForkContext("")
	}

	saved := &agentSleepState{
		AgentID:        agentID,
		AgentName:      prev.AgentName,
		TargetID:       targetID,
		Cwd:            cwd,
		Label:          p.CustomLabel,
		BinPath:        p.BinPath,
		ResumeToken:    tok,
		SessionID:      prev.SessionID,
		SessionFile:    prev.SessionFile,
		Model:          prev.Usage.Model,
		ThinkingLevel:  prev.ThinkingLevel,
		Title:          prev.Title,
		Protocol:       prev.Protocol,
		HandoffContext: handoff,
		Yolo:           prev.Yolo,
		Usage:          prev.Usage,
		Entries:        append([]agentproto.Entry(nil), prev.Entries...),
		StartedAt:      prev.StartedAt,
	}

	oldSess := p.Sess
	oldHost := node.DaemonHost
	oldDaemonID := node.DaemonAgentID

	p.sleepSaved = saved
	p.sleeping = true
	p.pendingOp = ""
	p.pendingLabel = ""
	p.queueErr = ""
	p.showModelPicker = false
	p.showResumePicker = false
	node.DaemonAgentID = ""

	p.Sess = agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:       saved.AgentID,
		AgentName:     saved.AgentName,
		Protocol:      saved.Protocol,
		TargetID:      saved.TargetID,
		Cwd:           saved.Cwd,
		Title:         saved.Title,
		SessionID:     saved.SessionID,
		SessionFile:   saved.SessionFile,
		State:         agentproto.StateIdle,
		ThinkingLevel: saved.ThinkingLevel,
		Yolo:          saved.Yolo,
		Usage:         saved.Usage,
		Entries:       saved.Entries,
		StartedAt:     saved.StartedAt,
	})
	p.releaseViewCaches()
	clear(p.itemHeights)

	var killCli *daemon.Client
	if oldDaemonID != "" {
		host := oldHost
		if host == "" {
			host = "local"
		}
		killCli = w.daemonClient(host)
	}
	go func() {
		if oldSess != nil {
			oldSess.Close()
		}
		if killCli != nil && oldDaemonID != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			_ = killCli.KillAgent(ctx, oldDaemonID)
			cancel()
		}
		debug.FreeOSMemory()
	}()

	w.markStateDirty()
	w.changed()
	return true
}

// WakeAgentSession transparently resumes a sleeping agent session in place.
// When autoSubmitPrompt is non-empty, it is submitted as soon as the session
// wakes up.
func (w *Workspace) WakeAgentSession(p *AgentSessionPane, autoSubmitPrompt string, autoSubmitFiles []string) bool {
	if w == nil || p == nil || !p.sleeping || p.resuming {
		return false
	}
	var tab *Tab
	var node *PaneNode
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if n.Leaf == p {
				tab, node = tb, n
				break
			}
		}
		if node != nil {
			break
		}
	}
	if tab == nil || node == nil {
		return false
	}

	saved := p.sleepSaved
	if saved == nil {
		var prev agentproto.Snapshot
		if p.Sess != nil {
			prev = p.Sess.Snapshot()
		}
		saved = &agentSleepState{
			AgentID:       p.AgentID,
			AgentName:     prev.AgentName,
			TargetID:      p.TargetID,
			Cwd:           p.CWD(),
			Label:         p.CustomLabel,
			BinPath:       p.BinPath,
			SessionID:     prev.SessionID,
			SessionFile:   prev.SessionFile,
			Model:         prev.Usage.Model,
			ThinkingLevel: prev.ThinkingLevel,
			Title:         prev.Title,
			Protocol:      prev.Protocol,
			Yolo:          prev.Yolo,
			Usage:         prev.Usage,
			Entries:       append([]agentproto.Entry(nil), prev.Entries...),
			StartedAt:     prev.StartedAt,
		}
		if pre, ok := agentcli.FindPreset(saved.AgentID); ok && pre.ResumeByFile && strings.TrimSpace(saved.SessionFile) != "" {
			saved.ResumeToken = strings.TrimSpace(saved.SessionFile)
		} else {
			saved.ResumeToken = strings.TrimSpace(saved.SessionID)
		}
	}

	p.sleeping = false
	p.sleepSaved = nil
	p.resuming = true
	p.pendingOp = "reconnect"
	p.pendingLabel = i18n.T("gotta.composer.resuming")
	p.pendingSince = time.Now()
	p.queueErr = ""
	p.touchActivity()

	draftPrompt := p.Prompt
	draftFiles := p.attachmentPaths()
	if strings.TrimSpace(autoSubmitPrompt) != "" {
		draftPrompt = ""
		draftFiles = nil
	}
	if len(autoSubmitFiles) > 0 && len(draftFiles) == 0 {
		draftFiles = append([]string(nil), autoSubmitFiles...)
	}

	req := LaunchAgentRequest{
		TargetID:                 saved.TargetID,
		AgentID:                  saved.AgentID,
		BinaryPath:               saved.BinPath,
		Cwd:                      saved.Cwd,
		Label:                    saved.Label,
		Prompt:                   strings.TrimSpace(autoSubmitPrompt),
		Yolo:                     saved.Yolo,
		ResumeSessionID:          saved.ResumeToken,
		Model:                    saved.Model,
		ThinkingLevel:            saved.ThinkingLevel,
		PriorEntries:             saved.Entries,
		HandoffContext:           saved.HandoffContext,
		DraftPrompt:              draftPrompt,
		DraftFiles:               draftFiles,
		Placement:                "replace",
		ReplaceTab:               tab,
		ReplaceNode:              node,
		FallbackFreshOnResumeErr: true,
	}

	w.changed()
	if w.resumeAgentHook != nil {
		w.resumeAgentHook(req)
		return true
	}
	w.LaunchStructuredAgent(req)
	return true
}

// SweepIdleAgents puts any eligible inactive idle agent sessions to sleep
// according to AgentIdleSleepMinutes and reclaims idle OS heap pages when
// no agent is actively working. Returns the number of sessions slept.
func (w *Workspace) SweepIdleAgents(now time.Time) int {
	if w == nil {
		return 0
	}
	mins := settings.Current().Values().AgentIdleSleepMinutes
	threshold := time.Duration(mins) * time.Minute
	var targets []*AgentSessionPane
	hasWorking := false
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			ap, ok := n.Leaf.(*AgentSessionPane)
			if !ok || ap == nil || ap.Sess == nil {
				continue
			}
			if !ap.sleeping && !ap.Sess.Exited() {
				if st := ap.Sess.Meta().State; st == agentproto.StateWorking || st == agentproto.StateStarting {
					hasWorking = true
				}
			}
			if mins > 0 && tb != w.ActiveTab() && w.canAutoSleepAgent(tb, ap, now, threshold) {
				targets = append(targets, ap)
			}
		}
	}
	slept := 0
	for _, ap := range targets {
		if w.SleepAgentSession(ap) {
			slept++
		}
	}
	w.releaseInactiveViewCaches()
	if slept > 0 {
		agentcfg.ReleaseCatalogCache()
		w.lastIdleFreeAt = now
		go func() {
			runtime.GC()
			debug.FreeOSMemory()
		}()
		return slept
	}
	if !hasWorking && (w.lastIdleFreeAt.IsZero() || now.Sub(w.lastIdleFreeAt) >= 2*time.Minute) {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		if ms.HeapIdle > ms.HeapReleased && ms.HeapIdle-ms.HeapReleased >= 16<<20 {
			w.lastIdleFreeAt = now
			ClearMarkdownCaches()
			go debug.FreeOSMemory()
		}
	}
	return slept
}

func (w *Workspace) ensureIdleSleepTicker() {
	if w == nil {
		return
	}
	w.sleepOnce.Do(func() {
		stop := make(chan struct{})
		w.sleepMu.Lock()
		w.sleepStop = stop
		w.sleepMu.Unlock()
		go func() {
			tk := time.NewTicker(60 * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-stop:
					return
				case now := <-tk.C:
					w.post(func() { w.SweepIdleAgents(now) })
				}
			}
		}()
	})
}

func (w *Workspace) stopIdleSleepTicker() {
	if w == nil {
		return
	}
	w.sleepMu.Lock()
	ch := w.sleepStop
	w.sleepStop = nil
	w.sleepMu.Unlock()
	if ch != nil {
		close(ch)
	}
}
