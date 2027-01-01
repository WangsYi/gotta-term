package workspace

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"gotta/internal/agentcfg"
	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
	"gotta/internal/daemon"
	"gotta/internal/fonts"
	"gotta/internal/i18n"
	"gotta/internal/icons"
	"gotta/internal/mcphub"
	"gotta/internal/notify"
	"gotta/internal/settings"
	"gotta/internal/sshconn"
	"gotta/internal/theme"
	"gotta/internal/vfs"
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

	Prompt               string
	promptFocused        bool
	promptComposing      bool
	wantCaretEnd         bool
	promptHistory        []string
	historyIdx           int
	historyDraft         string
	attachments          []*composerAttachment
	imgCache             *mdImageCache
	scroll               ui.ScrollState
	wantFocus            bool
	stickyBottom         bool
	needSnapBottom       bool
	lastEntryLen         int
	lastSnapRev          uint64
	lastPromptLen        int
	prevMaxY             float32
	prevViewH            float32
	timelineHnd          ui.Handle
	cachedItems          []timelineItem
	cachedItemsSess      *agentproto.Session
	cachedItemsRev       uint64
	cachedItemsEntryN    int
	cachedItemsLastID    string
	cachedItemsLastLen   int
	cachedItemsState     agentproto.State
	cachedItemsAt        time.Time
	itemHeights          map[string]float32
	itemHnds             map[string]*ui.Handle
	virtFontSize         float32
	virtChatWidth        float32
	virtViewW            float32
	virtViewH            float32
	virtSkippedCount     int
	expanded             map[string]bool
	cycleOpen            map[string]bool
	cycleShowAll         map[string]bool
	subGroupOpen         map[string]bool
	copiedNotice         string
	showResumePicker     bool
	showModelPicker      bool
	resuming             bool
	resumeAllDirs        bool
	resumeIdx            int
	resumeScroll         ui.ScrollState
	modelIdx             int
	modelScroll          ui.ScrollState
	modelPickerQuery     string
	modelPickerAgentID   string
	modelPickerGroup     string // "" = All provider groups
	modelPickerRole      string // "" = main session model, otherwise agentcfg.ModelRoleSpec.ID
	modelRoleCache       map[string]map[string]string
	modelRoleEfforts     map[string]map[string]string
	modelRoleCandidates  map[string][]agentproto.ModelOption
	modelRoleLoading     map[string]bool
	wantModelSearchFocus bool
	lastModelQuery       string
	slashIdx             int
	lastSlashFilter      string
	slashScroll          ui.ScrollState
	mentionIdx           int
	lastMentionFilter    string
	mentionScroll        ui.ScrollState
	atIdx                int
	lastAtFilter         string
	atScroll             ui.ScrollState
	atCacheKey           string
	atCacheAt            time.Time
	atCache              []atPathItem
	atFetching           bool
	suggestTurnKey       string
	suggestLLMText       string
	suggestDismissedKey  string
	suggestFetching      bool
	remoteSessions       []agentproto.SavedSession
	remoteFetching       bool
	lastRemoteFetch      time.Time
	probedAgents         bool
	localAgentsCacheAt   time.Time
	localAgentsInstalled []agentcli.DetectedAgent
	localAgentsMissing   []agentcli.DetectedAgent
	lightboxImg          *lightboxState
	fileRefCache         map[string]resolvedFileRef
	fileRefCwd           string

	// Wave 2 composer, approval, notification, and lifecycle state.
	queueErr             string
	queueEditingID       string
	approvalSending      map[string]bool
	approvalErr          map[string]string
	approvalExpanded     map[string]bool
	approvalEditing      map[string]bool
	approvalEditBuf      map[string]string
	approvalConfirmID    string
	approvalConfirmOptID string
	approvalConfirmLabel string
	questionDrafts       map[string]*questionDraft
	dismissedPickerToken string
	lastPickerPrompt     string
	findOpen             bool
	findQuery            string
	lastFindQuery        string
	findMatchIdx         int
	findWantFocus        bool
	jumpToEntryID        string
	diffSummaryOpen      bool
	selectedArtifactID   string
	selectedArtifactVer  int
	artifactAnnLine      string
	artifactAnnQuote     string
	artifactAnnComment   string
	claudeMCPConfig      string
	uiBridge         *sessionUIBridge
	browserBridge    *sessionBrowserBridge
	widgetFormVals   map[string]map[string]string
	widgetCollapsed  map[string]bool
	lastUserPrompt   string
	dirEntries       []string
	dirEntriesCwd    string
	dirFetching      bool
	tickActive       bool
	closed           bool
	pendingOp        string
	pendingLabel     string
	pendingSince     time.Time
	pendingSeq       uint64
	prevNotifyState  agentproto.State
	prevNotifyErr    string
	prevSessionID    string
	composerHandle   ui.Handle
	cachedSnapSess    *agentproto.Session
	cachedSnapRev     uint64
	cachedSnap        agentproto.Snapshot
	userEntryY        map[string]float32
	railHoverIdx      int
	railHoverY        float32
	railOffset        int
	railPinnedPreview bool // scenes-only helper to keep hover preview open for screenshots
	railCacheSess     *agentproto.Session
	railCacheRev      uint64
	railCacheLen      int
	railCacheSegs     []railSegment
	lastActivityAt    time.Time
	sleeping          bool
	sleepSaved        *agentSleepState
}

// NewAgentSessionPane constructs a UI pane bound to a live agentproto.Session.
func NewAgentSessionPane(w *Workspace, sess *agentproto.Session, opts LaunchAgentRequest) *AgentSessionPane {
	p := &AgentSessionPane{
		W:                w,
		Sess:             sess,
		TargetID:         opts.TargetID,
		AgentID:          opts.AgentID,
		CwdDir:           opts.Cwd,
		CustomLabel:      strings.TrimSpace(opts.Label),
		BinPath:          opts.BinaryPath,
		Prompt:           opts.DraftPrompt,
		historyIdx:       -1,
		imgCache:         newMDImageCache(),
		wantFocus:        true,
		stickyBottom:     true,
		needSnapBottom:   true,
		scroll:           ui.ScrollState{},
		expanded:         map[string]bool{},
		cycleOpen:        map[string]bool{},
		subGroupOpen:     map[string]bool{},
		fileRefCache:     map[string]resolvedFileRef{},
		approvalSending:  map[string]bool{},
		approvalErr:      map[string]string{},
		approvalExpanded: map[string]bool{},
		approvalEditing:  map[string]bool{},
		approvalEditBuf:  map[string]string{},
		widgetFormVals:   map[string]map[string]string{},
		widgetCollapsed:  map[string]bool{},
		userEntryY:       map[string]float32{},
		railHoverIdx:     -1,
		lastActivityAt:   time.Now(),
	}
	for _, fp := range opts.DraftFiles {
		p.attachLocalFiles([]string{fp})
	}
	if sess != nil {
		snap := sess.Snapshot()
		p.prevNotifyState = snap.State
		p.prevNotifyErr = snap.Err
		for _, ent := range snap.Entries {
			if ent.Kind == agentproto.EntryUser && strings.TrimSpace(ent.Text) != "" {
				p.recordPromptHistory(ent.Text)
				p.lastUserPrompt = ent.Text
			}
		}
	}
	if p.TargetID == "" && sess != nil {
		p.TargetID = sess.Meta().TargetID
	}
	if p.TargetID == "" {
		p.TargetID = "local"
	}
	if p.AgentID == "" && sess != nil {
		p.AgentID = sess.Meta().AgentID
	}
	if p.CwdDir == "" && sess != nil {
		p.CwdDir = sess.Meta().Cwd
	}
	if p.TargetID == "" || p.TargetID == "local" {
		agentproto.DefaultHistory().WarmLocalAsync(p.AgentID)
	}
	if sess != nil {
		p.bindSessionEvents()
	}
	return p
}

func (p *AgentSessionPane) bindSessionEvents() {
	if p == nil || p.Sess == nil {
		return
	}
	p.Sess.OnChange(func() {
		if p.W != nil {
			p.W.post(func() {
				p.touchActivity()
				p.checkStateNotify()
				p.W.changed()
			})
		}
	})
}

func (p *AgentSessionPane) viewSnapshot() agentproto.Snapshot {
	if p == nil || p.Sess == nil {
		return agentproto.Snapshot{}
	}
	rev := p.Sess.Rev()
	if rev != 0 && p.cachedSnapSess == p.Sess && p.cachedSnapRev == rev {
		return p.cachedSnap
	}
	snap := p.Sess.Snapshot()
	p.cachedSnapSess = p.Sess
	p.cachedSnapRev = rev
	p.cachedSnap = snap
	return snap
}

func (p *AgentSessionPane) releaseViewCaches() {
	if p == nil {
		return
	}
	p.cachedSnap = agentproto.Snapshot{}
	p.cachedSnapSess = nil
	p.cachedSnapRev = 0
	p.cachedItems = nil
	p.cachedItemsSess = nil
	p.cachedItemsRev = 0
	p.itemHnds = nil
	p.fileRefCache = nil
	p.atCache = nil
	p.atCacheKey = ""
	p.dirEntries = nil
	p.dirEntriesCwd = ""
	p.modelRoleCandidates = nil
	p.cycleShowAll = nil
	if p.imgCache != nil {
		p.imgCache.Clear()
	}
}

func isGenericAgentLabel(label, agentID, agentName string) bool {
	l := strings.TrimSpace(label)
	if l == "" {
		return true
	}
	if agentID != "" && strings.EqualFold(l, strings.TrimSpace(agentID)) {
		return true
	}
	if agentName != "" && strings.EqualFold(l, strings.TrimSpace(agentName)) {
		return true
	}
	if agentID != "" {
		if pre, ok := agentcli.FindPreset(strings.ToLower(strings.TrimSpace(agentID))); ok {
			if strings.EqualFold(l, strings.TrimSpace(pre.Name)) {
				return true
			}
			// Common short aliases used by CLI/daemon defaults.
			base := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(pre.Name), " cli"), " code")
			if base != "" && strings.EqualFold(l, base) {
				return true
			}
		}
	}
	return false
}

func (p *AgentSessionPane) agentDisplayName() string {
	if p.Sess != nil {
		meta := p.Sess.Meta()
		if meta.AgentName != "" {
			return meta.AgentName
		}
		if meta.AgentID != "" {
			if pre, ok := agentcli.FindPreset(meta.AgentID); ok {
				return pre.Name
			}
			return meta.AgentID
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

func (p *AgentSessionPane) runSessionOp(kind, label string, fn func() error) {
	if p == nil || fn == nil {
		return
	}
	p.pendingSeq++
	seq := p.pendingSeq
	p.pendingOp = kind
	p.pendingLabel = label
	p.pendingSince = time.Now()
	if p.W != nil {
		p.W.changed()
	}
	w := p.W
	go func() {
		err := fn()
		if w != nil {
			w.post(func() {
				if p.pendingSeq == seq {
					p.pendingOp = ""
					p.pendingLabel = ""
					p.pendingSince = time.Time{}
				}
				if err != nil {
					p.setQueueOrSendErr(err)
					w.say(err.Error())
				}
				w.changed()
			})
			return
		}
		if p.pendingSeq == seq {
			p.pendingOp = ""
			p.pendingLabel = ""
			p.pendingSince = time.Time{}
		}
	}()
}

func (p *AgentSessionPane) renderPendingOpPill(c *ui.Context, u *ui.Theme) {
	lbl := strings.TrimSpace(p.pendingLabel)
	if lbl == "" && p.resuming {
		lbl = i18n.T("gotta.composer.resuming")
	}
	age := ""
	if !p.pendingSince.IsZero() {
		if d := time.Since(p.pendingSince); d >= time.Second {
			age = formatCycleDuration(d, 0)
		}
	}
	ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
		if lbl == "" {
			return
		}
		applyChatWidth(ui.Row(c).Key("pending-op-pill").FillWidth(), chatMaxWidth()).
			Padding(0, 4, 4, 4).AlignItems(ui.Center).Transition(floatingPillTransition()).Children(func() {
			ui.Row(c).Height(22).Padding(0, 9).Gap(6).Radius(6).
				Background(u.Accent.Alpha(0.11)).Border(1, u.Accent.Alpha(0.28)).
				AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Size(10, 10).TextColor(u.Accent).Shrink(0)
				ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					FontWeight(600).TextColor(u.Text.Alpha(0.92)).SingleLine().
					ContentTransition(contentFadeTransition())
				if age != "" {
					ui.Text(c, "· "+age).Font(fonts.Family).
						FontSize(fonts.Scale(fonts.SizeBadge - 2)).
						TextColor(u.TextMuted).SingleLine().
						ContentTransition(numericRollTransition())
				}
			})
		})
	})
}

func (p *AgentSessionPane) Title() string {
	agentName := p.agentDisplayName()
	if p.CustomLabel != "" && !isGenericAgentLabel(p.CustomLabel, p.AgentID, agentName) {
		return p.CustomLabel
	}
	if p.Sess != nil {
		if t := strings.TrimSpace(p.Sess.Meta().Title); t != "" {
			return t
		}
	}
	if p.CustomLabel != "" {
		return p.CustomLabel
	}
	return agentName
}

func (p *AgentSessionPane) CWD() string {
	if p.CwdDir != "" {
		return p.CwdDir
	}
	if p.Sess != nil {
		return p.Sess.Meta().Cwd
	}
	return ""
}

func (p *AgentSessionPane) Close() {
	p.closed = true
	if p.uiBridge != nil {
		p.uiBridge.Close()
		p.uiBridge = nil
	}
	if p.browserBridge != nil {
		p.browserBridge.Close()
		p.browserBridge = nil
	}
	if p.claudeMCPConfig != "" {
		mcphub.CleanupClaudeMCPConfig(p.claudeMCPConfig)
		p.claudeMCPConfig = ""
	}
	if p.Sess != nil {
		p.Sess.Close()
	}
}

func (p *AgentSessionPane) isActivePane() bool {
	if p.W == nil {
		return false
	}
	at := p.W.ActiveTab()
	return at != nil && at.Focused != nil && at.Focused.Leaf == p
}

func (p *AgentSessionPane) checkStateNotify() {
	if p.closed || p.Sess == nil {
		return
	}
	snap := p.Sess.Snapshot()
	prev := p.prevNotifyState
	prevErr := p.prevNotifyErr
	prevSID := p.prevSessionID
	p.prevNotifyState = snap.State
	p.prevNotifyErr = snap.Err
	p.prevSessionID = snap.SessionID
	if p.W != nil && ((snap.SessionID != "" && snap.SessionID != prevSID) ||
		((snap.State == agentproto.StateDone || snap.State == agentproto.StateIdle) && prev == agentproto.StateWorking)) {
		p.W.markStateDirty()
	}

	// Mark owning non-active tab Unread on Working -> Done / Error / Blocked
	// (or entering Blocked / Error from another state).
	wasWorking := prev == agentproto.StateWorking || prev == agentproto.StateStarting
	becameAttention := (wasWorking && (snap.State == agentproto.StateDone || snap.State == agentproto.StateError || snap.State == agentproto.StateBlocked)) ||
		(snap.State == agentproto.StateBlocked && prev != agentproto.StateBlocked) ||
		(snap.State == agentproto.StateError && prev != agentproto.StateError)
	if becameAttention && p.W != nil && !p.isActivePane() {
		if tb, _ := p.W.tabOfPane(p); tb != nil {
			tb.Unread = true
		}
	}

	nc := settings.Current().Values().Notifications
	if !nc.Enabled {
		return
	}
	// Suppress OS notification only when this pane is active AND the host window is focused.
	if p.isActivePane() && (p.W == nil || p.W.Win == nil || p.W.Win.IsFocused()) {
		return
	}
	title := p.Title()
	switch {
	case snap.State == agentproto.StateBlocked && prev != agentproto.StateBlocked && nc.OnApproval:
		body := stripInlineBackticks(snap.ActivityOrApproval())
		if body == "" {
			body = i18n.T("gotta.proto.approval_title")
		}
		urg := notify.UrgencyNormal
		if snap.PendingApproval != nil && isApprovalEntryDestructive(snap.PendingApproval) {
			urg = notify.UrgencyCritical
		}
		notify.Send(notify.Event{Kind: notify.KindApproval, Title: title, Body: body, Sound: nc.Sound, Urgency: urg})
	case (snap.State == agentproto.StateError && prev != agentproto.StateError || (snap.Err != "" && snap.Err != prevErr)) && nc.OnError:
		body := snap.Err
		if body == "" {
			body = stripInlineBackticks(snap.Activity)
		}
		notify.Send(notify.Event{Kind: notify.KindError, Title: title, Body: body, Sound: nc.Sound, Urgency: notify.UrgencyCritical})
	case snap.State == agentproto.StateDone && (prev == agentproto.StateWorking || prev == agentproto.StateStarting) && nc.OnTurnDone:
		body := i18n.T("gotta.agent.state_done")
		notify.Send(notify.Event{Kind: notify.KindTurnDone, Title: title, Body: body, Sound: nc.Sound, Urgency: notify.UrgencyNormal})
	}
}

// OpenFind toggles or opens the in-chat timeline search bar (Ctrl+F / Ctrl+Shift+F).
func (p *AgentSessionPane) OpenFind() {
	if p == nil {
		return
	}
	if p.findOpen && strings.TrimSpace(p.findQuery) == "" {
		p.CloseFind()
		return
	}
	p.findOpen = true
	p.findWantFocus = true
	if p.W != nil {
		p.W.changed()
	}
}

// CloseFind dismisses the in-chat timeline search bar and restores composer focus.
func (p *AgentSessionPane) CloseFind() {
	if p == nil {
		return
	}
	p.findOpen = false
	p.findQuery = ""
	p.lastFindQuery = ""
	p.findMatchIdx = 0
	p.jumpToEntryID = ""
	p.wantFocus = true
	if p.W != nil {
		p.W.changed()
	}
}

// StopSession cancels the active turn if one is running.
// If canceling fails because the remote daemon client closed or disconnected,
// it automatically triggers reconnect/reattach instead of stranding the pane
// on "Stopping…" forever. Satisfies workspace session:stop dispatch.
func (p *AgentSessionPane) StopSession() {
	if p == nil || p.Sess == nil || p.pendingOp == "stop" {
		return
	}
	sess := p.Sess
	p.pendingSeq++
	seq := p.pendingSeq
	p.pendingOp = "stop"
	p.pendingLabel = i18n.T("gotta.proto.stopping_active")
	p.pendingSince = time.Now()
	if p.W != nil {
		p.W.changed()
	}
	w := p.W
	go func() {
		err := sess.Cancel()
		handle := func() {
			if p.pendingSeq == seq {
				p.pendingOp = ""
				p.pendingLabel = ""
				p.pendingSince = time.Time{}
			}
			if err != nil {
				if w != nil && strings.HasPrefix(p.TargetID, "ssh:") && isSSHDisconnectedErr(err) {
					host := strings.TrimPrefix(p.TargetID, "ssh:")
					msg := i18n.T("gotta.daemon.reconnecting_ssh", host)
					p.queueErr = msg
					w.say(msg)
					var node *PaneNode
					for _, tb := range w.Tabs {
						if tb == nil {
							continue
						}
						for _, n := range tb.Leaves() {
							if n.Leaf == p {
								node = n
								break
							}
						}
						if node != nil {
							break
						}
					}
					if liveCli := w.daemonClient(host); liveCli != nil && node != nil && node.DaemonAgentID != "" && sess.IsDaemonBacked() && !node.reattaching {
						node.reattaching = true
						p.pendingOp = "reconnect"
						p.pendingLabel = msg
						p.pendingSince = time.Now()
						go w.reattachPendingAgentLeafOpt(host, liveCli, node, true)
					} else if node == nil || !node.reattaching {
						w.ReconnectRemoteDaemon(host)
					}
				} else {
					p.setQueueOrSendErr(err)
					if w != nil {
						w.say(err.Error())
					}
				}
			}
			if w != nil {
				w.changed()
			}
		}
		if w != nil {
			w.post(handle)
		} else {
			handle()
		}
	}()
}

func (p *AgentSessionPane) ensureElapsedTick(active bool, interval time.Duration) {
	if !active || p.closed || p.tickActive || p.W == nil {
		return
	}
	if interval <= 0 {
		interval = time.Second
	}
	p.tickActive = true
	w := p.W
	time.AfterFunc(interval, func() {
		w.post(func() {
			p.tickActive = false
			if p.closed || p.Exited() {
				return
			}
			w.changed()
		})
	})
}

func (p *AgentSessionPane) refreshDirEntries() {
	if p.dirFetching || p.W == nil {
		return
	}
	if p.TargetID != "" && p.TargetID != "local" {
		return
	}
	cwd := p.CWD()
	if cwd == "" || (p.dirEntriesCwd == cwd && len(p.dirEntries) > 0) {
		return
	}
	p.dirFetching = true
	p.dirEntriesCwd = cwd
	w := p.W
	go func() {
		var names []string
		if ents, err := os.ReadDir(cwd); err == nil {
			for _, ent := range ents {
				if len(names) >= 8 {
					break
				}
				name := ent.Name()
				if strings.HasPrefix(name, ".") {
					continue
				}
				names = append(names, name)
			}
		}
		w.post(func() {
			p.dirFetching = false
			if p.dirEntriesCwd == cwd {
				p.dirEntries = names
				w.changed()
			}
		})
	}()
}

func (p *AgentSessionPane) isDisconnectedOrExited(snap agentproto.Snapshot) bool {
	if p == nil {
		return false
	}
	if p.sleeping {
		return false
	}
	if p.Sess == nil {
		return true
	}
	return p.Sess.Exited() || p.Sess.IsDisconnected() || snap.State == agentproto.StateExited || isDaemonDisconnectErrStr(snap.Err)
}

func (p *AgentSessionPane) reconnectSession() bool {
	if p == nil || p.W == nil {
		return false
	}
	w := p.W
	var node *PaneNode
	for _, tb := range w.Tabs {
		if tb == nil {
			continue
		}
		for _, n := range tb.Leaves() {
			if n.Leaf == p {
				node = n
				break
			}
		}
		if node != nil {
			break
		}
	}
	msg := i18n.T("gotta.composer.resuming")
	isSSH := strings.HasPrefix(p.TargetID, "ssh:")
	host := ""
	if isSSH {
		host = strings.TrimPrefix(p.TargetID, "ssh:")
		msg = i18n.T("gotta.daemon.reconnecting_ssh", host)
	}
	if p.resuming || (node != nil && node.reattaching) {
		p.queueErr = msg
		w.say(msg)
		w.changed()
		return false
	}
	p.queueErr = ""
	w.say(msg)
	if isSSH {
		liveCli := w.daemonClient(host)
		if liveCli != nil && node != nil && node.DaemonAgentID != "" && p.Sess != nil && p.Sess.IsDaemonBacked() {
			node.reattaching = true
			p.pendingOp = "reconnect"
			p.pendingLabel = msg
			p.pendingSince = time.Now()
			go w.reattachPendingAgentLeafOpt(host, liveCli, node, true)
		} else if liveCli != nil {
			w.RestartAgentSession(p)
		} else {
			p.pendingOp = "reconnect"
			p.pendingLabel = msg
			p.pendingSince = time.Now()
			w.ReconnectRemoteDaemon(host)
		}
	} else {
		w.RestartAgentSession(p)
	}
	w.changed()
	return true
}

func (p *AgentSessionPane) retryLastTurn(snap agentproto.Snapshot) {
	if p.isDisconnectedOrExited(snap) {
		p.reconnectSession()
		return
	}
	prompt := strings.TrimSpace(p.lastUserPrompt)
	if prompt == "" {
		for i := len(snap.Entries) - 1; i >= 0; i-- {
			if snap.Entries[i].Kind == agentproto.EntryUser && strings.TrimSpace(snap.Entries[i].Text) != "" {
				prompt = strings.TrimSpace(snap.Entries[i].Text)
				break
			}
		}
	}
	if prompt == "" || p.Sess == nil {
		return
	}
	if p.W != nil && (p.TargetID == "" || p.TargetID == "local") && flag.Lookup("test.v") == nil {
		p.W.StartGateway()
	}
	p.queueErr = ""
	p.stickyBottom = true
	p.needSnapBottom = true
	p.scroll.Y = p.scroll.MaxY
	sess := p.Sess
	w := p.W
	go func() {
		if err := sess.SendPromptWithOptions(context.Background(), prompt, nil, false); err != nil && w != nil {
			w.post(func() {
				if isDaemonSessionLostErr(err) {
					p.reconnectSession()
					return
				}
				p.setQueueOrSendErr(err)
				w.say(err.Error())
				w.changed()
			})
		}
	}()
}

func (p *AgentSessionPane) setQueueOrSendErr(err error) {
	if err == nil {
		p.queueErr = ""
		return
	}
	msg := err.Error()
	low := strings.ToLower(msg)
	if strings.Contains(low, "queue") && (strings.Contains(low, "full") || strings.Contains(low, "max") || strings.Contains(low, "limit")) {
		p.queueErr = i18n.T("gotta.agent.queue_full")
	} else {
		p.queueErr = msg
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

// ProtocolBadge returns the short badge label of the active structured protocol.
func (p *AgentSessionPane) ProtocolBadge() string {
	if p.Sess != nil {
		if proto := strings.TrimSpace(p.Sess.Meta().Protocol); proto != "" {
			return agentproto.ProtocolBadge(proto)
		}
	}
	if p.AgentID != "" {
		if pre, ok := agentcli.FindPreset(p.AgentID); ok {
			if pre.StructuredMode != "" {
				return agentproto.ProtocolBadge(pre.StructuredMode)
			}
			if b := pre.ProtocolBadge(); b != "" {
				return b
			}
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
	meta := p.Sess.Meta()
	name := meta.AgentName
	if name == "" {
		name = p.Title()
	}
	state := string(meta.State)
	if state == string(agentproto.StateStarting) {
		state = "working"
	}
	if state == string(agentproto.StateExited) {
		state = "done"
	}
	msg := stripInlineBackticks(formatLiveActivity(meta.ActivityOrApproval, meta.State))
	return &navAgent{
		name:  name,
		state: state,
		msg:   msg,
		told:  true,
	}
}

func (p *AgentSessionPane) submitPrompt() {
	wantSteer := strings.EqualFold(settings.Current().Values().AgentWorkingSendMode, "steer")
	p.submitPromptWithSteer(wantSteer)
}

func (p *AgentSessionPane) submitPromptWithSteer(wantSteer bool) {
	if p.W != nil && (p.TargetID == "" || p.TargetID == "local") && flag.Lookup("test.v") == nil {
		p.W.StartGateway()
	}
	txt := strings.TrimSpace(p.Prompt)
	// Handle editing an existing queued prompt.
	if p.queueEditingID != "" {
		editID := p.queueEditingID
		p.queueEditingID = ""
		p.queueErr = ""
		if p.Sess != nil && txt != "" {
			err := p.Sess.EditQueuedPrompt(editID, txt)
			if err == nil {
				p.Prompt = ""
				if p.W != nil {
					p.W.changed()
				}
				return
			}
			if agentproto.IsQueuedPromptNotFound(err) {
				// Queued prompt already flushed before the edit submitted;
				// keep the user's edited text and fall through to send normally.
				p.Prompt = txt
			} else {
				p.Prompt = ""
				p.setQueueOrSendErr(err)
				if p.W != nil {
					p.W.say(err.Error())
					p.W.changed()
				}
				return
			}
		} else {
			p.Prompt = ""
			if p.W != nil {
				p.W.changed()
			}
			return
		}
	}
	imgs, refs, stillUploading, preflightErr := p.collectSubmitAttachmentsChecked(txt)
	if preflightErr != nil {
		p.queueErr = preflightErr.Error()
		if p.W != nil {
			p.W.say(p.queueErr)
			p.W.changed()
		}
		return
	}
	if stillUploading {
		if p.W != nil {
			p.W.say(i18n.T("gotta.composer.uploading_wait"))
			p.W.changed()
		}
		return
	}
	if txt == "" && len(imgs) == 0 && len(refs) == 0 {
		return
	}
	if p.Sess != nil {
		snap := p.Sess.Snapshot()
		if (snap.State == agentproto.StateWorking || snap.State == agentproto.StateBlocked || snap.State == agentproto.StateStarting) &&
			!(wantSteer && snap.EffectiveCapabilities().Steer && snap.State == agentproto.StateWorking) &&
			len(snap.QueuedPrompts) >= agentproto.MaxQueuedPrompts {
			p.queueErr = i18n.T("gotta.agent.queue_full")
			if p.W != nil {
				p.W.say(p.queueErr)
				p.W.changed()
			}
			return
		}
	}
	if txt != "" {
		p.recordPromptHistory(txt)
		p.lastUserPrompt = txt
	}
	wireText := txt
	if p.Sess != nil {
		if stBlock := p.Sess.ConsumeClientStateContext(); stBlock != "" {
			if wireText != "" {
				wireText = stBlock + "\n\n" + wireText
			} else {
				wireText = stBlock
			}
		}
	}
	if len(refs) > 0 {
		prefix := strings.Join(refs, " ")
		if wireText != "" {
			wireText = prefix + "\n" + wireText
		} else {
			wireText = prefix
		}
	}
	// If hibernated to save memory, wake transparently and auto-submit this prompt.
	if p.sleeping && p.W != nil {
		files := p.attachmentPaths()
		p.Prompt = ""
		p.queueErr = ""
		p.historyIdx = -1
		p.historyDraft = ""
		p.attachments = nil
		p.W.WakeAgentSession(p, wireText, files)
		return
	}
	p.touchActivity()
	// If disconnected, exited, or already reconnecting, preserve the draft and
	// trigger/join recovery immediately instead of firing a doomed RPC.
	if p.W != nil && p.Sess != nil && (p.resuming || p.pendingOp == "reconnect" || p.isDisconnectedOrExited(p.Sess.Snapshot())) {
		p.reconnectSession()
		return
	}
	// Snapshot draft & attachments before clearing so send errors never lose user work.
	savedPrompt := p.Prompt
	savedAttachments := append([]*composerAttachment(nil), p.attachments...)
	p.Prompt = ""
	p.queueErr = ""
	p.historyIdx = -1
	p.historyDraft = ""
	p.attachments = nil
	p.stickyBottom = true
	p.needSnapBottom = true
	p.scroll.Y = p.scroll.MaxY
	if p.W != nil {
		p.W.changed()
	}
	if p.Sess == nil {
		return
	}
	sess := p.Sess
	w := p.W
	go func() {
		if err := sess.SendPromptWithOptions(context.Background(), wireText, imgs, wantSteer); err != nil {
			handleErr := func() {
				if strings.TrimSpace(p.Prompt) == "" && len(p.attachments) == 0 {
					p.Prompt = savedPrompt
					p.attachments = savedAttachments
				}
				lostErr := isDaemonSessionLostErr(err)
				if w != nil && lostErr {
					p.reconnectSession()
				} else {
					p.setQueueOrSendErr(err)
					if w != nil {
						w.say(err.Error())
					}
				}
				if w != nil {
					w.changed()
				}
			}
			if w != nil {
				w.post(handleErr)
			} else {
				handleErr()
			}
		}
	}()
}

// syncSharedStateNow immediately sends queued client-side SharedState edits to the agent.
func (p *AgentSessionPane) syncSharedStateNow() {
	if p == nil || p.Sess == nil {
		return
	}
	stBlock := p.Sess.ConsumeClientStateContext()
	if stBlock == "" {
		return
	}
	sess := p.Sess
	w := p.W
	if w != nil {
		w.changed()
	}
	go func() {
		if err := sess.SendPrompt(context.Background(), stBlock); err != nil && w != nil {
			w.post(func() {
				p.setQueueOrSendErr(err)
				w.say(err.Error())
				w.changed()
			})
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
	snap := p.viewSnapshot()
	agentID := p.AgentID
	if agentID == "" {
		agentID = snap.AgentID
	}
	if p.W != nil && len(snap.AvailableModels) > 0 && len(p.W.CachedAgentModels(p.TargetID, agentID)) == 0 {
		p.W.CacheAgentModels(p.TargetID, agentID, snap.AvailableModels)
	}
	brandCol := agentBrandColor(u, agentID)
	if brandCol.A == 0 {
		brandCol = u.Accent
	}

	// Follow timeline end unless the user explicitly scrolled up after layout.
	// Check user scroll-up against BOTH current MaxY and prevMaxY BEFORE updating
	// prevMaxY, so continuous streaming deltas (where maxChanged is almost always
	// true) never yank the viewport away from a tool/cycle header being clicked.
	// Track session Rev(), timeline viewport height, and composer length so
	// streaming line wraps and composer growth snap bottom via ScrollIntoView on
	// the SAME layout frame (after layoutBox, before place/paint) with zero
	// 1-frame jump or snap-back.
	// Never assign math.MaxFloat32 to ScrollState.Y: MyGo v0.10.0's laidOutOrigin
	// subtracts the unclamped scrollY when attaching popover menus/tooltips, which
	// sends every right-click context menu to the top edge of the window.
	snapRev := uint64(0)
	if p.Sess != nil {
		snapRev = p.Sess.Rev()
	}
	vpH := p.timelineHnd.Bounds(c).H
	viewHChanged := vpH > 0 && p.prevViewH > 0 && absFloat32(vpH-p.prevViewH) > 0.5
	if vpH > 0 {
		p.prevViewH = vpH
	}
	entriesChanged := len(snap.Entries) != p.lastEntryLen
	revChanged := snapRev != p.lastSnapRev
	promptChanged := len(p.Prompt) != p.lastPromptLen
	maxChanged := p.scroll.MaxY != p.prevMaxY
	snapNow := false
	if p.scroll.Y > p.scroll.MaxY {
		p.scroll.Y = p.scroll.MaxY
	}
	userScrolledUp := p.scroll.MaxY > 24 &&
		p.scroll.Y < p.scroll.MaxY-28 &&
		(p.prevMaxY <= 0 || p.scroll.Y < p.prevMaxY-28)
	if !p.scroll.Scrolling() && userScrolledUp {
		p.stickyBottom = false
	}
	if entriesChanged || revChanged || maxChanged || viewHChanged || promptChanged {
		p.lastEntryLen = len(snap.Entries)
		p.lastSnapRev = snapRev
		p.lastPromptLen = len(p.Prompt)
		p.prevMaxY = p.scroll.MaxY
		if p.stickyBottom && !p.scroll.Scrolling() {
			snapNow = true
		}
	} else if p.scroll.MaxY > 0 && p.scroll.Y >= p.scroll.MaxY-12 && !p.scroll.Scrolling() {
		p.stickyBottom = true
		p.scroll.Y = p.scroll.MaxY
	}
	if p.stickyBottom && !p.scroll.Scrolling() {
		if p.needSnapBottom {
			snapNow = true
			p.needSnapBottom = false
		}
		if !snapNow {
			p.scroll.Y = p.scroll.MaxY
		}
	}

	// Keep live elapsed timer ticking while work cycle / turn / op is active.
	// Throttle long-running turns (>2m) to 10s so idle/waiting turns don't trigger
	// continuous 1Hz full-tree rebuilds (especially painful over WAN RDP).
	isActiveTurn := snap.State == agentproto.StateWorking || snap.State == agentproto.StateStarting
	tickInterval := time.Second
	if p.pendingOp == "" && !p.resuming && snap.State == agentproto.StateWorking && !snap.TurnStartedAt.IsZero() && time.Since(snap.TurnStartedAt) >= 2*time.Minute {
		tickInterval = 10 * time.Second
	}
	p.ensureElapsedTick(isActiveTurn || p.pendingOp != "" || p.resuming, tickInterval)

	// Prefetch remote/runtime resumable sessions once the session ID is ready so
	// History / + menus display existing directory sessions on the very first click.
	if p.Sess != nil && snap.SessionID != "" && snap.EffectiveCapabilities().ListSessions && p.lastRemoteFetch.IsZero() && !p.remoteFetching {
		p.refreshRemoteSessions()
	}

	// Register approval keyboard shortcuts when an approval is pending (and no popup is active).
	if snap.PendingApproval != nil && !snap.PendingApproval.Resolved && len(snap.PendingApproval.Questions) == 0 && !p.hasActivePopup() && !p.findOpen {
		ap := *snap.PendingApproval
		risk, destructive := ap.RiskLevel, ap.Destructive
		if risk == "" {
			risk, destructive = agentproto.ClassifyApprovalRisk(ap.ToolName, ap.Text, ap.Command+"\n"+ap.ToolDetail)
		}
		isDest := destructive || risk == agentproto.RiskDestructive
		if !isDest && (!p.promptFocused || strings.TrimSpace(p.Prompt) == "") {
			c.OnShortcut(0, ui.KeyEnter, func() {
				optID, lbl := resolveAllowOnceOption(ap)
				p.respondApproval(ap.ApprovalID, optID, lbl, true)
			})
		}
		c.OnShortcut(0, ui.KeyEscape, func() {
			p.approvalConfirmID = ""
			p.respondApproval(ap.ApprovalID, "reject", i18n.T("gotta.agent.reject"), false)
		})
	}

	scrolledUp := p.scroll.MaxY > 24 && p.scroll.Y < p.scroll.MaxY-28

	return ui.Column(c).Fill().Background(theme.PaneCardBg(u)).Children(func() {
		// 0. Sleek top action bar with Find / Turn Outline / Fork / Raw Terminal quick actions
		p.renderPaneActionBar(c, u, snap, brandCol)

		// 0b. In-chat timeline find bar (Ctrl+F / Ctrl+Shift+F)
		p.renderFindBar(c, u, snap)

		// 1. Scrollable Delta Document-Flow Timeline + floating Jump-to-Bottom pill + left Timeline Rail
		showRail := p.timelineRailVisible(snap)
		padL := float32(28)
		if showRail {
			padL = 34
		}
		ui.Box(c).Grow(1).FillWidth().Children(func() {
			ui.Scroll(c).TrackScroll(&p.scroll).Fill().Bind(&p.timelineHnd).Children(func() {
				ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
					applyChatWidth(ui.Column(c).FillWidth(), chatMaxWidth()).Padding(16, 28, 18, padL).Gap(14).Children(func() {
						if len(snap.Entries) == 0 {
							p.renderEmptyState(c, u, snap, brandCol)
						} else {
							p.renderTimelineBlocks(c, u, snap, brandCol)
						}

						// Session/turn error banner with Retry/Reconnect CTA
						if p.showErrorBanner(snap) {
							p.renderErrorBanner(c, u, snap)
						} else {
							ui.Box(c).Size(0, 0)
						}

						// Live activity footer inside timeline while working / starting
						if isActiveTurn {
							act := singleLinePreview(stripInlineBackticks(formatLiveActivity(snap.Activity, snap.State)), 100)
							if act != "" {
								elapsed := ""
								if snap.State == agentproto.StateWorking && !snap.TurnStartedAt.IsZero() {
									if d := time.Since(snap.TurnStartedAt); d >= time.Second {
										elapsed = "· " + formatCycleDuration(d, 0)
									}
								}
								ui.Row(c).FillWidth().Gap(8).Padding(2, 4).AlignItems(ui.Center).Clip().Children(func() {
									ui.Spinner(c).Size(14, 14).TextColor(theme.StatusWorking(u)).Shrink(0)
									ui.Text(c, act).FontSize(fonts.Scale(fonts.SizeCaption)).
										TextColor(u.TextMuted).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…")
									if elapsed != "" {
										ui.Text(c, elapsed).Font(fonts.Family).
											FontSize(fonts.Scale(fonts.SizeBadge - 1)).
											TextColor(u.TextMuted.Alpha(0.72)).SingleLine().Shrink(0)
									}
								})
							}
						}
					})
					bottom := ui.Box(c).Size(0, 0)
					if snapNow {
						bottom.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollEnd})
					}
				})
			})

			// Floating Jump-to-Bottom ghost icon button anchored above composer when scrolled up.
			// Keep the transparent centering wrapper mounted so Exit animation plays smoothly
			// and PassThrough ensures clicks outside the 28x28 button reach the timeline.
			ui.Row(c).Absolute().Left(0).Right(0).Bottom(10).Justify(ui.Center).PassThrough().Children(func() {
				if !scrolledUp {
					return
				}
				jumpLbl := i18n.T("gotta.agent.jump_bottom")
				jb := ui.Row(c).Key("jump-bottom-pill").Size(28, 28).Radius(14).
					Border(1, theme.CardBorder(u)).
					Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.22)).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).
					Tooltip(jumpLbl).Label(jumpLbl).
					Transition(floatingPillTransition())
				jbBg := theme.ComposerBg(u)
				if jb.Hovered() {
					jbBg = theme.PillHover(u)
				}
				jb = animPressScale(animHoverBg(jb, "bg", jbBg), "sc", true)
				jb.OnClick(func() {
					p.stickyBottom = true
					p.needSnapBottom = false
					p.scroll.ScrollTo(0, p.scroll.MaxY, ui.Smooth)
					if p.W != nil {
						p.W.changed()
					}
				}).Children(func() {
					ui.Icon(c, icons.JumpDown).Size(13, 13).TextColor(u.Text)
				})
			})
			p.renderTimelineRail(c, u, snap)
		})

		// 2. Minimalist Delta x Kettu Composer
		p.renderComposer(c, u, snap, brandCol)

		// 3. Whisper-quiet Delta Bottom Status Strip
		p.renderStatusStrip(c, u, snap, brandCol)

		// 4. Full-window image lightbox modal overlay when an image was clicked
		p.renderLightboxOverlay(c, u)
	})
}

func (p *AgentSessionPane) renderPaneActionBar(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot, brandCol ui.Color) {
	ui.Row(c).FillWidth().Height(32).Padding(0, 14).Gap(6).
		Background(theme.PaneCardBg(u)).Border(0, ui.Transparent).
		AlignItems(ui.Center).Unselectable().Children(func() {
		ui.Icon(c, icons.ForAgent(p.AgentID)).Size(13, 13).TextColor(brandCol).Shrink(0)
		agentName := p.agentDisplayName()
		paneTitle := p.Title()
		titleEl := ui.Text(c, paneTitle).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
			TextColor(u.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(48)
		if paneTitle != agentName {
			titleEl.Tooltip(agentName + " · " + paneTitle)
		}
		ui.Row(c).Height(18).Padding(0, 6).Radius(theme.CurrentStyle().BadgeRadius).Background(theme.BadgeTeal(u)).
			AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, p.ProtocolBadge()).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
				TextColor(theme.BadgeTealText(u)).SingleLine()
		})
		ui.Spacer(c)

		st := theme.CurrentStyle()
		actionPill := func(ic *ui.SVG, tip string, fn func()) {
			btn := ui.Row(c).Size(24, 24).Radius(st.ControlRadius).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip).Label(tip)
			btnBg := ui.Transparent
			if btn.Hovered() {
				btnBg = theme.PillHover(u)
			}
			btn = animHoverBg(btn, "bg", btnBg)
			btn.OnClick(fn).Children(func() {
				ui.Icon(c, ic).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
			})
		}

		subCnt := 0
		var swarmSnap *agentproto.SwarmState
		if p.Sess != nil {
			subCnt = p.Sess.SubagentCount()
			swarmSnap = p.Sess.SwarmSnapshot()
		}
		if swarmSnap != nil {
			memberCnt := len(swarmSnap.Members)
			workingCnt := 0
			for _, m := range swarmSnap.Members {
				if m.Status == "working" {
					workingCnt++
				}
			}
			lbl := "Swarm"
			if memberCnt > 0 {
				lbl = fmt.Sprintf("Swarm · %d", memberCnt)
			} else if subCnt > 0 {
				lbl = fmt.Sprintf("Swarm · %d", subCnt)
			}
			tip := i18n.T("gotta.swarm.open_panel")
			if workingCnt > 0 {
				tip += fmt.Sprintf(" (%d %s)", workingCnt, i18n.T("gotta.swarm.status_working"))
			}
			btn := ui.Row(c).Height(24).Padding(0, 7).Gap(4).Radius(st.ControlRadius).
				Background(u.Accent.Alpha(0.12)).Border(1, u.Accent.Alpha(0.32)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip)
			if btn.Hovered() {
				btn = btn.Background(u.Accent.Alpha(0.2))
			}
			btn.OnClick(func() {
				if p.W != nil {
					p.W.OpenSubagentsBoardPane(p, true)
				}
			}).Children(func() {
				if workingCnt > 0 {
					ui.Spinner(c).Size(10, 10).TextColor(u.Accent)
				} else {
					ui.Icon(c, icons.Activity).Size(12, 12).TextColor(u.Accent).Shrink(0)
				}
				ui.Text(c, lbl).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
					TextColor(u.Accent).SingleLine()
			})
		} else if subCnt > 0 {
			cntStr := fmt.Sprintf("%d", subCnt)
			tip := fmt.Sprintf("%s (%d)", i18n.T("gotta.activity.open_board"), subCnt)
			btn := ui.Row(c).Height(24).Padding(0, 6).Gap(4).Radius(st.ControlRadius).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip)
			bg := ui.Transparent
			if btn.Hovered() {
				bg = theme.PillHover(u)
			}
			btn = animHoverBg(btn, "bg", bg)
			btn.OnClick(func() {
				if p.W != nil {
					p.W.OpenSubagentsBoardPane(p, true)
				}
			}).Children(func() {
				ui.Icon(c, icons.ListTree).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
				ui.Text(c, cntStr).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
					TextColor(u.TextMuted).SingleLine().ContentTransition(numericRollTransition())
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
		if caps := snap.EffectiveCapabilities(); caps.SideChat || caps.SideQuestion {
			btwCnt := 0
			if p.Sess != nil {
				btwCnt = p.Sess.BTWCount()
			}
			if btwCnt == 0 {
				actionPill(icons.Sparkles, i18n.T("gotta.activity.btw_new"), func() {
					if p.W != nil {
						p.W.OpenBTWChat(p, "")
					}
				})
			} else {
				cntStr := fmt.Sprintf("%d", btwCnt)
				tip := fmt.Sprintf("%s (%d)", i18n.T("gotta.activity.btw_threads"), btwCnt)
				btwBtn := ui.Row(c).Height(24).Padding(0, 6).Gap(4).Radius(st.ControlRadius).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip)
				btwBg := ui.Transparent
				if btwBtn.Hovered() {
					btwBg = theme.PillHover(u)
				}
				btwBtn = animHoverBg(btwBtn, "bg", btwBg)
				btwBtn.PopoverMenuButton(func(m *ui.Menu) {
					if m.Item("+ " + i18n.T("gotta.activity.btw_new")).Chosen() {
						if p.W != nil {
							p.W.OpenBTWChat(p, "")
						}
					}
					m.Separator()
					for idx, bt := range p.Sess.BTWThreads() {
						bt := bt
						lbl := strings.TrimSpace(bt.Title)
						if lbl == "" || lbl == "BTW" {
							lbl = fmt.Sprintf("BTW %d", idx+1)
						}
						switch bt.Status {
						case "working":
							lbl = "◌ " + lbl
						case "error":
							lbl = "! " + lbl
						}
						if m.Item(lbl).Chosen() {
							if p.W != nil {
								p.W.OpenSideThreadPane(p, bt.ID, true)
							}
						}
					}
				}).Children(func() {
					ui.Icon(c, icons.Sparkles).Size(12, 12).TextColor(theme.BadgeTeal(u)).Shrink(0)
					ui.Text(c, cntStr).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
						TextColor(u.TextMuted).SingleLine().ContentTransition(numericRollTransition())
				})
			}
		}
		// In-chat Find toggle ghost icon (Ctrl+F)
		actionPill(icons.Search, "Find in chat (Ctrl+F)", func() {
			p.OpenFind()
		})

		// Compact icon-only Turn Outline popover button to jump to any user/assistant turn or approval
		outlineBtn := ui.Row(c).Size(24, 24).Radius(st.ControlRadius).
			Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
			Tooltip("Turn outline").Label("Turn outline")
		outBg := ui.Transparent
		if outlineBtn.Hovered() {
			outBg = theme.PillHover(u)
		}
		outlineBtn = animHoverBg(outlineBtn, "bg", outBg)
		outlineBtn.PopoverMenuButton(func(m *ui.Menu) {
			turns := p.turnOutlineEntries(snap)
			if len(turns) == 0 {
				m.Item(i18n.T("gotta.find.no_results")).Disabled(true)
				return
			}
			for idx, ent := range turns {
				ent := ent
				prefix := "› "
				switch ent.Kind {
				case agentproto.EntryAssistant:
					prefix = "◆ "
				case agentproto.EntryApproval:
					prefix = "! "
				}
				preview := singleLinePreview(stripInlineBackticks(ent.Text), 42)
				if preview == "" {
					preview = singleLinePreview(ent.ToolName, 42)
				}
				if preview == "" {
					preview = fmt.Sprintf("#%d", idx+1)
				}
				if m.Item(prefix + preview).Chosen() {
					p.jumpToEntry(ent.ID)
				}
			}
		}).Children(func() {
			ui.Icon(c, icons.Menu).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
		})

		actionPill(icons.GitBranch, i18n.T("gotta.agent.fork"), func() {
			if p.W != nil {
				p.W.ForkAgentSession(p, "")
			}
		})
		actionPill(icons.Refresh, i18n.T("gotta.agent.restart_session"), func() {
			if p.W != nil {
				p.W.RestartAgentSession(p)
			}
		})
		actionPill(icons.Terminal, i18n.T("gotta.agent.raw_terminal"), func() {
			p.openCLIFallback()
		})
		actionPill(icons.PanelRight, i18n.T("gotta.agent.open_terminal_split"), func() {
			if p.W != nil {
				p.W.splitTerminalForPane(p, DirH)
			}
		})
	})
	ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
}

func resolveAllowOnceOption(ap agentproto.Entry) (optID, label string) {
	optID = "allow_once"
	label = i18n.T("gotta.agent.allow_once")
	for _, opt := range ap.Options {
		if opt.Kind == "allow_once" {
			if opt.ID != "" {
				optID = opt.ID
			}
			break
		}
	}
	return optID, label
}

func (p *AgentSessionPane) jumpToEntry(entryID string) {
	if p == nil || entryID == "" {
		return
	}
	p.jumpToEntryID = entryID
	p.stickyBottom = false
	p.needSnapBottom = false
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) turnOutlineEntries(snap agentproto.Snapshot) []agentproto.Entry {
	var out []agentproto.Entry
	for _, ent := range snap.Entries {
		switch ent.Kind {
		case agentproto.EntryUser, agentproto.EntryApproval:
			out = append(out, ent)
		case agentproto.EntryAssistant:
			if strings.TrimSpace(ent.Text) != "" || len(ent.Images) > 0 {
				out = append(out, ent)
			}
		}
	}
	return out
}

func entryMatchesQuery(ent agentproto.Entry, ql string) bool {
	if ql == "" {
		return false
	}
	for _, field := range []string{ent.Text, ent.ToolName, ent.ToolDetail, ent.Command, ent.DiffText, ent.TargetPath} {
		if strings.Contains(strings.ToLower(field), ql) {
			return true
		}
	}
	if ent.Widget != nil {
		if strings.Contains(strings.ToLower(ent.Widget.Title), ql) ||
			strings.Contains(strings.ToLower(ent.Widget.Subtitle), ql) {
			return true
		}
	}
	return false
}

func (p *AgentSessionPane) findMatchingEntries(snap agentproto.Snapshot) []agentproto.Entry {
	ql := strings.ToLower(strings.TrimSpace(p.findQuery))
	if ql == "" {
		return nil
	}
	var out []agentproto.Entry
	for _, ent := range snap.Entries {
		if isInvisibleTimelineEntry(ent) {
			continue
		}
		if entryMatchesQuery(ent, ql) {
			out = append(out, ent)
		}
	}
	return out
}

func (p *AgentSessionPane) stepFindMatch(snap agentproto.Snapshot, delta int) {
	matches := p.findMatchingEntries(snap)
	if len(matches) == 0 {
		p.findMatchIdx = 0
		return
	}
	p.findMatchIdx = (p.findMatchIdx + delta + len(matches)) % len(matches)
	p.jumpToEntry(matches[p.findMatchIdx].ID)
}

func (p *AgentSessionPane) renderFindBar(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot) {
	ui.Column(c).FillWidth().Children(func() {
		if !p.findOpen {
			return
		}
		if p.findQuery != p.lastFindQuery {
			p.lastFindQuery = p.findQuery
			p.findMatchIdx = 0
			if matches := p.findMatchingEntries(snap); len(matches) > 0 {
				p.jumpToEntryID = matches[0].ID
				p.stickyBottom = false
			}
		}
		matches := p.findMatchingEntries(snap)
		if p.findMatchIdx >= len(matches) {
			p.findMatchIdx = 0
		}
		st := theme.CurrentStyle()
		ui.Column(c).Key("chat-find-bar").FillWidth().Background(theme.ChromeBg(u)).
			Transition(sheetTransition()).Children(func() {
			ui.Row(c).FillWidth().Height(32).Padding(0, 12).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Search).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
				inp := ui.TextInput(c, &p.findQuery).Grow(1).MinWidth(100).Height(24).
					FontSize(fonts.Scale(fonts.SizeCaption)).
					Placeholder("Find in chat…").
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
					OnTextKey(func(k ui.TextKey) bool {
						switch k.Key {
						case ui.KeyEscape:
							p.CloseFind()
							return true
						case ui.KeyEnter:
							p.findQuery = k.Text()
							if k.Mods&ui.Shift != 0 {
								p.stepFindMatch(snap, -1)
							} else {
								p.stepFindMatch(snap, 1)
							}
							return true
						}
						return false
					})
				if p.findWantFocus {
					inp.Focus()
					p.findWantFocus = false
				}
				statusTxt := ""
				statusCol := u.TextMuted
				if strings.TrimSpace(p.findQuery) != "" {
					if len(matches) == 0 {
						statusTxt = i18n.T("gotta.find.no_matches")
						statusCol = theme.StatusError(u)
					} else {
						statusTxt = i18n.T("gotta.find.of", p.findMatchIdx+1, len(matches))
					}
				}
				ui.Text(c, statusTxt).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(statusCol).SingleLine().Shrink(0).
					ContentTransition(numericRollTransition())

				findIconBtn := func(ic *ui.SVG, tip, lbl string, fn func()) {
					b := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).
						Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
						Tooltip(tip).Label(lbl)
					bg := ui.Transparent
					if b.Hovered() {
						bg = theme.PillHover(u)
					}
					animHoverBg(b, "bg", bg).OnClick(fn).Children(func() {
						ui.Icon(c, ic).Size(11, 11).TextColor(u.TextMuted)
					})
				}
				findIconBtn(icons.ArrowUp, "Previous match (Shift+Enter)", "Previous match", func() { p.stepFindMatch(snap, -1) })
				findIconBtn(icons.JumpDown, "Next match (Enter)", "Next match", func() { p.stepFindMatch(snap, 1) })
				clsTip := i18n.T("gotta.find.close")
				findIconBtn(icons.Close, clsTip, clsTip, func() { p.CloseFind() })
			})
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
		})
	})
}

func (p *AgentSessionPane) showErrorBanner(snap agentproto.Snapshot) bool {
	return strings.TrimSpace(snap.Err) != "" && len(snap.Entries) > 0 && p.pendingOp != "reconnect" && !p.resuming
}

func (p *AgentSessionPane) renderErrorBanner(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot) {
	errCol := theme.StatusError(u)
	ui.Row(c).Key("chat-err-banner").FillWidth().Padding(10, 12).Gap(10).Radius(8).
		Background(errCol.Alpha(0.10)).Border(1, errCol.Alpha(0.45)).
		AlignItems(ui.Center).Clip().Transition(popSheetTransition()).Children(func() {
		ui.Icon(c, icons.Close).Size(13, 13).TextColor(errCol).Shrink(0)
		ui.Text(c, strings.TrimSpace(snap.Err)).FontSize(fonts.Scale(fonts.SizeCaption)).
			TextColor(errCol).Grow(1).MinWidth(0).Wrap()
		lost := p.isDisconnectedOrExited(snap)
		if lost || p.lastUserPrompt != "" || hasUserEntry(snap.Entries) {
			btnLabel := i18n.T("gotta.agent.retry_turn")
			onClick := func() { p.retryLastTurn(snap) }
			if lost {
				btnLabel = i18n.T("gotta.daemon.reconnect_session")
				onClick = func() { p.reconnectSession() }
			}
			rBtn := ui.Row(c).Height(24).Padding(0, 10).Gap(4).Radius(6).
				Border(1, errCol.Alpha(0.45)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
			rBg := errCol.Alpha(0.16)
			if rBtn.Hovered() {
				rBg = errCol.Alpha(0.26)
			}
			animPressScale(animHoverBg(rBtn, "bg", rBg), "sc", true).OnClick(onClick).Children(func() {
				ui.Icon(c, icons.Refresh).Size(11, 11).TextColor(errCol).Shrink(0)
				ui.Text(c, btnLabel).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(600).TextColor(errCol).SingleLine()
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
	})
}

func hasUserEntry(entries []agentproto.Entry) bool {
	for _, e := range entries {
		if e.Kind == agentproto.EntryUser && strings.TrimSpace(e.Text) != "" {
			return true
		}
	}
	return false
}

func (p *AgentSessionPane) renderEmptyState(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot, brandCol ui.Color) {
	st := theme.CurrentStyle()
	esCard := ui.Column(c).FillWidth().Margin(24, 0, 0, 0).Padding(22, 24).Gap(12).AlignItems(ui.Center)
	esCard = applyCardChrome(esCard, u, st, theme.ComposerBg(u))
	esCard.Children(func() {
		ui.Row(c).Size(40, 40).Radius(10).Background(brandCol.Alpha(0.14)).
			Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.ForAgent(p.AgentID)).Size(20, 20).TextColor(brandCol)
		})
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, p.Title()).FontSize(fonts.Scale(fonts.SizeTitle)).FontWeight(600).
				TextColor(u.Text).SingleLine()
			ui.Row(c).Height(20).Padding(0, 7).Radius(theme.CurrentStyle().BadgeRadius).Background(theme.BadgeTeal(u)).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, p.ProtocolBadge()).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
					TextColor(theme.BadgeTealText(u)).SingleLine()
			})
		})
		if cwd := p.CWD(); cwd != "" {
			ui.Text(c, fmt.Sprintf("%s  ·  %s", shortProjectEnvLabel(p.TargetID), cwd)).
				FontSize(fonts.Scale(fonts.SizeCaption)).TextColor(u.TextMuted).Wrap()
		}
		if p.pendingOp == "reconnect" || p.resuming {
			msg := firstNonEmpty(p.pendingLabel, i18n.T("gotta.composer.resuming"))
			ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Size(13, 13).TextColor(theme.StatusWorking(u)).Shrink(0)
				ui.Text(c, msg).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.TextMuted).Wrap()
			})
		} else if snap.Err != "" {
			p.renderErrorBanner(c, u, snap)
		} else if snap.State == agentproto.StateStarting {
			msg := formatLiveActivity(snap.Activity, snap.State)
			ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Size(13, 13).TextColor(theme.StatusWorking(u)).Shrink(0)
				ui.Text(c, msg).FontSize(fonts.Scale(fonts.SizeCaption)).
					TextColor(u.TextMuted).Wrap()
			})
		} else {
			ui.Text(c, i18n.T("gotta.proto.ready_hint")).FontSize(fonts.Scale(fonts.SizeCaption)).
				TextColor(u.TextMuted).Wrap()
		}

		// Quick-start prompt chips & Resume CTA
		ui.Row(c).Gap(6).Wrap().Justify(ui.Center).Children(func() {
			chips := []struct {
				label string
				cmd   string
			}{
				{i18n.T("gotta.composer.cmd_resume"), "/resume"},
				{i18n.T("gotta.composer.model"), "/model"},
			}
			for _, ch := range chips {
				ch := ch
				btn := ui.Row(c).Height(26).Padding(0, 10).Gap(5).Radius(7).
					Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if btn.Hovered() {
					btn = btn.Background(theme.PillHover(u))
				}
				btn.OnClick(func() {
					p.executeSlashCommand(strings.TrimPrefix(ch.cmd, "/"))
				}).Children(func() {
					ui.Text(c, ch.label).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(500).TextColor(u.Text).SingleLine()
				})
			}
		})
	})
}

func formatLiveActivity(raw string, st agentproto.State) string {
	switch strings.TrimSpace(raw) {
	case "__sending__":
		return i18n.T("gotta.proto.sending_active")
	case "__waiting__":
		return i18n.T("gotta.proto.waiting_active")
	case "__starting__":
		return i18n.T("gotta.proto.starting")
	case "__stopping__":
		return i18n.T("gotta.proto.stopping_active")
	case "__compacting__":
		return i18n.T("gotta.proto.compacting_active")
	case "__clearing__":
		return i18n.T("gotta.proto.clearing_active")
	case "__reviewing__":
		return i18n.T("gotta.proto.reviewing_active")
	case "__thinking__":
		return i18n.T("gotta.proto.thinking_active")
	case "__responding__":
		return i18n.T("gotta.proto.responding_active")
	case "":
		switch st {
		case agentproto.StateWorking:
			return i18n.T("gotta.proto.waiting_active")
		case agentproto.StateStarting:
			return i18n.T("gotta.proto.starting")
		}
	}
	return raw
}

func isPermModeYolo(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "yolo", "turbo", "always-proceed", "bypasspermissions", "full-auto", "dontask":
		return true
	}
	return false
}

func localizedModeDisplay(agentID string, md agentproto.ModeOption) (name, desc string) {
	if strings.EqualFold(agentID, "agy") {
		switch strings.ToLower(strings.TrimSpace(md.ID)) {
		case "default":
			return i18n.T("gotta.agy.mode.default"), i18n.T("gotta.agy.mode.default_desc")
		case "acceptedits", "accept-edits", "accept_edits":
			return i18n.T("gotta.agy.mode.accept_edits"), i18n.T("gotta.agy.mode.accept_edits_desc")
		case "auto":
			return i18n.T("gotta.agy.mode.auto"), i18n.T("gotta.agy.mode.auto_desc")
		case "yolo", "turbo", "always-proceed":
			return i18n.T("gotta.agy.mode.yolo"), i18n.T("gotta.agy.mode.yolo_desc")
		case "plan":
			return i18n.T("gotta.agy.mode.plan"), i18n.T("gotta.agy.mode.plan_desc")
		}
	}
	return md.DisplayName(), md.Description
}

func localizedModeLabel(agentID, mode string, modes []agentproto.ModeOption) string {
	m := strings.TrimSpace(mode)
	if m == "" {
		return ""
	}
	for _, opt := range modes {
		if strings.EqualFold(opt.ID, m) {
			name, _ := localizedModeDisplay(agentID, opt)
			return name
		}
	}
	if strings.EqualFold(agentID, "agy") {
		name, _ := localizedModeDisplay(agentID, agentproto.ModeOption{ID: m, Name: m})
		return name
	}
	return m
}

func readAgyDefaultPermission(fsys vfs.FS, home string) (toolPermission, agentMode string) {
	home = strings.TrimSpace(home)
	if home == "" {
		return "", ""
	}
	var data []byte
	var err error
	if fsys == nil || fsys.Local() {
		data, err = os.ReadFile(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"))
	} else {
		data, err = fsys.Read(fsys.Join(home, ".gemini/antigravity-cli/settings.json"))
	}
	if err != nil || len(data) == 0 {
		return "", ""
	}
	var parsed struct {
		ToolPermission string `json:"toolPermission"`
		AgentMode      string `json:"agentMode"`
	}
	if json.Unmarshal(data, &parsed) != nil {
		return "", ""
	}
	return strings.TrimSpace(parsed.ToolPermission), strings.TrimSpace(parsed.AgentMode)
}

type workSubGroup struct {
	id      string
	lead    agentproto.Entry
	entries []agentproto.Entry
}

type workCycle struct {
	id        string
	entries   []agentproto.Entry
	subGroups []workSubGroup
	active    bool
	durLabel  string
}

type timelineItem struct {
	entry *agentproto.Entry
	cycle *workCycle
}

func isWorkCycleEntry(k agentproto.EntryKind) bool {
	return k == agentproto.EntryThought || k == agentproto.EntryToolCall || k == agentproto.EntryPlan
}

func isInvisibleTimelineEntry(e agentproto.Entry) bool {
	switch e.Kind {
	case agentproto.EntryAssistant:
		return strings.TrimSpace(e.Text) == "" && len(e.Images) == 0
	case agentproto.EntryActivity:
		return e.Activity == nil || e.Activity.Dismissed
	default:
		return false
	}
}

func toolEntryDetail(ent agentproto.Entry) string {
	if strings.TrimSpace(ent.ToolDetail) != "" {
		return ent.ToolDetail
	}
	if strings.TrimSpace(ent.DiffText) != "" {
		return ent.DiffText
	}
	return ent.Command
}

func formatCycleDuration(d time.Duration, steps int) string {
	if d <= 0 {
		if steps > 0 {
			return i18n.T("gotta.proto.steps_count", steps)
		}
		return "1s"
	}
	secs := int(d.Round(time.Second).Seconds())
	if secs < 1 {
		secs = 1
	}
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	mins := secs / 60
	rem := secs % 60
	return fmt.Sprintf("%dm%ds", mins, rem)
}

func groupTimelineItems(entries []agentproto.Entry, state agentproto.State) []timelineItem {
	var items []timelineItem
	n := len(entries)
	for i := 0; i < n; {
		ent := entries[i]
		if isInvisibleTimelineEntry(ent) {
			i++
			continue
		}
		if !isWorkCycleEntry(ent.Kind) {
			cp := ent
			items = append(items, timelineItem{entry: &cp})
			i++
			continue
		}
		j := i
		hasRunning := false
		var seg []agentproto.Entry
		for j < n {
			cur := entries[j]
			if isInvisibleTimelineEntry(cur) {
				j++
				continue
			}
			if !isWorkCycleEntry(cur.Kind) {
				break
			}
			if cur.Kind == agentproto.EntryToolCall && cur.ToolStatus == "running" {
				hasRunning = true
			}
			seg = append(seg, cur)
			j++
		}
		active := hasRunning || (j == n && (state == agentproto.StateWorking || state == agentproto.StateStarting))
		var endTS time.Time
		if active {
			endTS = time.Now()
		} else if j < n && !entries[j].Timestamp.IsZero() {
			endTS = entries[j].Timestamp
		} else {
			endTS = seg[len(seg)-1].Timestamp
		}
		var dur time.Duration
		startTS := seg[0].Timestamp
		if !startTS.IsZero() && !endTS.IsZero() && endTS.After(startTS) {
			dur = endTS.Sub(startTS)
		}
		cid := "cyc-" + seg[0].ID
		if cid == "cyc-" {
			cid = fmt.Sprintf("cyc-%d", i)
		}
		var subs []workSubGroup
		if len(seg) >= 2 {
			const maxPerSub = 5
			for k := 0; k < len(seg); {
				endSub := k + maxPerSub
				if endSub > len(seg) {
					endSub = len(seg)
				}
				chunk := seg[k:endSub]
				lead := chunk[0]
				for _, ce := range chunk {
					if ce.Kind == agentproto.EntryToolCall {
						lead = ce
						break
					}
				}
				subs = append(subs, workSubGroup{
					id:      fmt.Sprintf("%s:g%d", cid, len(subs)),
					lead:    lead,
					entries: chunk,
				})
				k = endSub
			}
		}
		items = append(items, timelineItem{
			cycle: &workCycle{
				id:        cid,
				entries:   seg,
				subGroups: subs,
				active:    active,
				durLabel:  formatCycleDuration(dur, len(seg)),
			},
		})
		i = j
	}
	return items
}

func toolStepIcon(ent agentproto.Entry) *ui.SVG {
	if ent.Kind == agentproto.EntryThought {
		return icons.Brain
	}
	if ent.Kind == agentproto.EntryPlan {
		return icons.ListTree
	}
	k := strings.ToLower(strings.TrimSpace(ent.ToolKind))
	nm := strings.ToLower(strings.TrimSpace(ent.ToolName))
	switch {
	case strings.Contains(k, "search") || strings.Contains(k, "grep") || strings.Contains(nm, "grep") || strings.Contains(nm, "search") || strings.Contains(nm, "find"):
		return icons.Search
	case strings.Contains(k, "read") || strings.Contains(k, "edit") || strings.Contains(k, "write") || strings.Contains(nm, "file") || strings.Contains(nm, "read"):
		return icons.File
	default:
		return icons.Terminal
	}
}

func (p *AgentSessionPane) timelineItemsFor(snap agentproto.Snapshot) []timelineItem {
	n := len(snap.Entries)
	if n == 0 {
		p.cachedItems = nil
		p.cachedItemsSess = p.Sess
		p.cachedItemsRev = 0
		p.cachedItemsEntryN = 0
		p.cachedItemsLastID = ""
		p.cachedItemsLastLen = 0
		p.cachedItemsState = snap.State
		return nil
	}
	var rev uint64
	if p.Sess != nil {
		rev = p.Sess.Rev()
	}
	last := snap.Entries[n-1]
	lastLen := len(last.Text)
	now := time.Now()
	canReuse := p.cachedItems != nil &&
		p.cachedItemsEntryN == n &&
		p.cachedItemsLastID == last.ID &&
		p.cachedItemsLastLen == lastLen &&
		p.cachedItemsState == snap.State &&
		(p.Sess == nil || (rev != 0 && p.cachedItemsSess == p.Sess && p.cachedItemsRev == rev))
	hasActiveCycle := false
	if canReuse && snap.State != agentproto.StateWorking {
		for _, it := range p.cachedItems {
			if it.cycle != nil && it.cycle.active {
				hasActiveCycle = true
				break
			}
		}
	}
	reuseWindow := time.Second
	if snap.State == agentproto.StateWorking && !snap.TurnStartedAt.IsZero() && time.Since(snap.TurnStartedAt) >= 2*time.Minute {
		reuseWindow = 10 * time.Second
	}
	if canReuse && ((!hasActiveCycle && snap.State != agentproto.StateWorking) || now.Sub(p.cachedItemsAt) < reuseWindow) {
		return p.cachedItems
	}
	items := groupTimelineItems(snap.Entries, snap.State)
	p.cachedItems = items
	p.cachedItemsSess = p.Sess
	p.cachedItemsRev = rev
	p.cachedItemsEntryN = n
	p.cachedItemsLastID = last.ID
	p.cachedItemsLastLen = lastLen
	p.cachedItemsState = snap.State
	p.cachedItemsAt = now
	return items
}

func (p *AgentSessionPane) timelineItemKey(it timelineItem) (baseKey, heightKey string) {
	if it.cycle != nil {
		base := it.cycle.id
		open, set := p.cycleOpen[base]
		if !set {
			open = it.cycle.active
		}
		if open {
			return base, base + ":o"
		}
		return base, base + ":c"
	}
	if it.entry != nil {
		return it.entry.ID, it.entry.ID
	}
	return "", ""
}

func (p *AgentSessionPane) estimateTimelineItemHeight(it timelineItem, fontSize float32) float32 {
	if it.cycle != nil {
		open, set := p.cycleOpen[it.cycle.id]
		if !set {
			open = it.cycle.active
		}
		if !open {
			return 28
		}
		return float32(32 + min(len(it.cycle.entries), 10)*28)
	}
	if it.entry != nil {
		lines := 1 + len(it.entry.Text)/64 + strings.Count(it.entry.Text, "\n")
		if lines < 1 {
			lines = 1
		} else if lines > 40 {
			lines = 40
		}
		h := float32(48) + float32(lines)*fontSize*1.45
		if len(it.entry.Images) > 0 {
			h += 180
		}
		if h < 36 {
			h = 36
		} else if h > 900 {
			h = 900
		}
		return h
	}
	return 64
}

func (p *AgentSessionPane) renderTimelineBlocks(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot, brandCol ui.Color) {
	items := p.timelineItemsFor(snap)
	if len(items) == 0 {
		p.virtSkippedCount = 0
		return
	}
	if p.itemHeights == nil {
		p.itemHeights = map[string]float32{}
	}
	if p.itemHnds == nil {
		p.itemHnds = map[string]*ui.Handle{}
	}
	if p.userEntryY == nil {
		p.userEntryY = map[string]float32{}
	} else {
		clear(p.userEntryY)
	}
	vp := p.timelineHnd.Bounds(c)
	curFS := fonts.ChatFontSize()
	curCW := chatMaxWidth()
	if p.virtFontSize != curFS || p.virtChatWidth != curCW || (vp.W > 0 && p.virtViewW > 0 && absFloat32(vp.W-p.virtViewW) > 8) {
		clear(p.itemHeights)
		p.virtFontSize = curFS
		p.virtChatWidth = curCW
	}
	if vp.W > 0 {
		p.virtViewW = vp.W
	}
	if vp.H > 0 {
		p.virtViewH = vp.H
	}

	// Harvest previously laid-out heights from mounted handles.
	seenHarvest := make(map[string]bool, len(items))
	nextKey := func(seen map[string]bool, base, h string) (string, string) {
		if h == "" {
			return base, h
		}
		if !seen[h] {
			seen[h] = true
			return base, h
		}
		for dup := 1; ; dup++ {
			candH := fmt.Sprintf("%s#%d", h, dup)
			if !seen[candH] {
				seen[candH] = true
				return fmt.Sprintf("%s#%d", base, dup), candH
			}
		}
	}
	for _, it := range items {
		baseKey, hKey := p.timelineItemKey(it)
		_, hKey = nextKey(seenHarvest, baseKey, hKey)
		if hKey == "" {
			continue
		}
		if hnd, ok := p.itemHnds[hKey]; ok {
			if b := hnd.Bounds(c); b.H > 0 {
				p.itemHeights[hKey] = b.H
			}
		}
	}

	const (
		virtThreshold = 10
		timelineGap   = float32(14)
		overscan      = float32(160)
	)
	virtEnabled := len(items) > virtThreshold
	effH := vp.H
	if effH <= 0 {
		effH = p.virtViewH
		if effH <= 0 {
			effH = 900
		}
	}
	winTop := p.scroll.Y - overscan
	winBot := p.scroll.Y + effH + overscan
	curY := float32(16)
	skipped := 0
	seenHKey := make(map[string]bool, len(items))
	findQ := ""
	if p.findOpen {
		findQ = strings.ToLower(strings.TrimSpace(p.findQuery))
	}
	jumpID := p.jumpToEntryID
	jumped := false

	for i, it := range items {
		baseKey, hKey := p.timelineItemKey(it)
		baseKey, hKey = nextKey(seenHKey, baseKey, hKey)
		isJumpTarget := false
		isFindHit := false
		if it.entry != nil {
			if it.entry.Kind == agentproto.EntryUser && it.entry.ID != "" {
				p.userEntryY[it.entry.ID] = curY
			}
			if jumpID != "" && it.entry.ID == jumpID {
				isJumpTarget = true
			}
			if findQ != "" && entryMatchesQuery(*it.entry, findQ) {
				isFindHit = true
			}
		} else if it.cycle != nil {
			for _, ce := range it.cycle.entries {
				if jumpID != "" && ce.ID == jumpID {
					isJumpTarget = true
					p.cycleOpen[it.cycle.id] = true
				}
				if findQ != "" && entryMatchesQuery(ce, findQ) {
					isFindHit = true
				}
			}
		}
		itemH, hasH := p.itemHeights[hKey]
		if !hasH {
			itemH = p.estimateTimelineItemHeight(it, curFS)
		}
		var tailKeep bool
		if vp.H <= 0 && p.stickyBottom {
			tailKeep = i >= len(items)-4
		} else {
			tailKeep = (p.stickyBottom && i >= len(items)-4) || i >= len(items)-2
		}
		inView := (vp.H > 0 || !p.stickyBottom) && curY+itemH >= winTop && curY <= winBot
		keepLive := !virtEnabled || isJumpTarget || tailKeep || inView
		if !keepLive {
			ui.Box(c).Key(baseKey).FillWidth().Height(itemH)
			curY += itemH + timelineGap
			skipped++
			continue
		}
		var hnd *ui.Handle
		if hKey != "" {
			hnd = p.itemHnds[hKey]
			if hnd == nil {
				hnd = &ui.Handle{}
				p.itemHnds[hKey] = hnd
			}
		}
		if i == len(items)-1 && p.showErrorBanner(snap) && it.entry != nil &&
			it.entry.Kind == agentproto.EntrySystem &&
			strings.TrimSpace(it.entry.Text) == strings.TrimSpace(snap.Err) {
			continue
		}
		wrap := ui.Box(c).Key(baseKey).FillWidth()
		if isJumpTarget {
			wrap = wrap.Radius(8).Background(u.Accent.Alpha(0.10)).Border(1, u.Accent.Alpha(0.45))
			wrap.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollCenter})
			jumped = true
		} else if isFindHit {
			wrap = wrap.Radius(8).Background(u.Accent.Alpha(0.06))
		}
		if hnd != nil {
			wrap = wrap.Bind(hnd)
		}
		wrap.Children(func() {
			if it.cycle != nil {
				p.renderWorkCycleGroup(c, u, *it.cycle)
			} else if it.entry != nil {
				p.renderEntry(c, u, *it.entry, brandCol)
			}
		})
		curY += itemH + timelineGap
	}
	if jumped {
		p.jumpToEntryID = ""
	}
	p.virtSkippedCount = skipped
}

func absFloat32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func (p *AgentSessionPane) renderWorkCycleGroup(c *ui.Context, u *ui.Theme, cyc workCycle) {
	cid := cyc.id
	active := cyc.active
	open, set := p.cycleOpen[cid]
	if !set {
		open = active
	}
	lbl := i18n.T("gotta.proto.worked_for", cyc.durLabel)
	if active {
		lbl = i18n.T("gotta.proto.working_for", cyc.durLabel)
	}
	ui.Column(c).Key(cid).FillWidth().Gap(4).Children(func() {
		// Level 1: Work cycle summary header. Keep slot 0 always mounted so
		// active <-> completed transitions never reshuffle sibling IDs or drop
		// an in-flight click press during streaming output.
		hdr := ui.Row(c).Key(cid + ":hdr").FillWidth().Gap(6).Padding(2, 0).AlignItems(ui.Center).
			Cursor(ui.CursorPointer).Unselectable()
		hdrCol := u.TextMuted
		if hdr.Hovered() {
			hdrCol = u.Text
		}
		hdr.OnClick(func() {
			cur, ok := p.cycleOpen[cid]
			if !ok {
				cur = active
			}
			p.cycleOpen[cid] = !cur
			if p.W != nil {
				p.W.changed()
			}
		}).Children(func() {
			if active {
				ui.Spinner(c).Size(12, 12).TextColor(theme.StatusWorking(u))
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeCaption)).
				FontWeight(500).TextColor(hdrCol).SingleLine()
			animChevron(c, open, 11, hdrCol.Alpha(0.75))
		})
		if !open {
			return
		}
		// Level 2: Collapsible sub-groups (multi-step) or direct trace (1-step)
		ui.Column(c).Key(cid + ":body").FillWidth().Gap(4).Transition(collapsibleBodyTransition()).Children(func() {
			if len(cyc.subGroups) == 0 {
				p.renderCycleStepsWithRail(c, u, cid, cyc.entries)
				return
			}
			ui.Column(c).FillWidth().PaddingStart(8).Gap(4).Children(func() {
				for _, sg := range cyc.subGroups {
					sg := sg
					sgID := sg.id
					subOpen, subSet := p.subGroupOpen[sgID]
					if !subSet {
						subOpen = true
					}
					leadTitle := strings.TrimSpace(sg.lead.ToolName)
					if sg.lead.Kind == agentproto.EntryThought {
						leadTitle = i18n.T("gotta.proto.reasoning")
					} else if sg.lead.Kind == agentproto.EntryPlan {
						leadTitle = i18n.T("gotta.proto.plan_title")
					}
					if det := singleLinePreview(sg.lead.ToolDetail, 72); det != "" {
						if leadTitle != "" {
							leadTitle += " " + det
						} else {
							leadTitle = det
						}
					} else if sg.lead.Kind == agentproto.EntryThought {
						if prev := singleLinePreview(sg.lead.Text, 64); prev != "" {
							leadTitle += " · " + prev
						}
					}
					ui.Column(c).Key(sgID).FillWidth().Gap(4).Children(func() {
						sRow := ui.Row(c).Key(sgID + ":hdr").FillWidth().Gap(6).Padding(4, 6).Radius(6).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Unselectable()
						sBg := u.Text.Alpha(0.024)
						if sRow.Hovered() {
							sBg = theme.PillHover(u)
						}
						sRow = animHoverBg(sRow, "bg", sBg)
						sRow.OnClick(func() {
							cur, ok := p.subGroupOpen[sgID]
							if !ok {
								cur = true
							}
							p.subGroupOpen[sgID] = !cur
							if p.W != nil {
								p.W.changed()
							}
						}).Children(func() {
							ui.Icon(c, toolStepIcon(sg.lead)).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
							ui.Text(c, leadTitle).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.TextMuted).Grow(1).MinWidth(40).SingleLine().Ellipsis("…")
							ui.Text(c, i18n.T("gotta.proto.steps_count", len(sg.entries))).
								FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted.Alpha(0.65)).
								SingleLine().Shrink(0).ContentTransition(numericRollTransition())
							animChevron(c, subOpen, 10, u.TextMuted.Alpha(0.75))
						})
						if subOpen {
							ui.Column(c).Key(sgID + ":body").FillWidth().Transition(collapsibleBodyTransition()).Children(func() {
								p.renderCycleStepsWithRail(c, u, sgID, sg.entries)
							})
						}
					})
				}
			})
		})
	})
}

func (p *AgentSessionPane) renderCycleStepsWithRail(c *ui.Context, u *ui.Theme, scopeID string, entries []agentproto.Entry) {
	const (
		maxVisibleCycleSteps  = 20
		tailVisibleCycleSteps = 12
	)
	visible := entries
	hidden := 0
	if len(entries) > maxVisibleCycleSteps && (p.cycleShowAll == nil || !p.cycleShowAll[scopeID]) {
		hidden = len(entries) - tailVisibleCycleSteps
		visible = entries[hidden:]
	}
	ui.Row(c).FillWidth().PaddingStart(8).Gap(10).Children(func() {
		ui.Box(c).Width(2).FillHeight().Radius(1).Background(u.Text.Alpha(0.14))
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			if hidden > 0 {
				more := ui.Row(c).Padding(2, 6).Gap(6).Radius(5).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Unselectable()
				if more.Hovered() {
					more = more.Background(theme.PillHover(u))
				}
				more.OnClick(func() {
					if p.cycleShowAll == nil {
						p.cycleShowAll = map[string]bool{}
					}
					p.cycleShowAll[scopeID] = true
					if p.W != nil {
						p.W.changed()
					}
				}).Children(func() {
					ui.Icon(c, icons.ChevDown).Size(10, 10).TextColor(u.Accent)
					ui.Text(c, i18n.T("gotta.chat.expand_steps", hidden)).
						FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Accent).SingleLine()
				})
			}
			for _, ent := range visible {
				p.renderNestedStep(c, u, ent)
			}
		})
	})
}

func (p *AgentSessionPane) renderNestedStep(c *ui.Context, u *ui.Theme, ent agentproto.Entry) {
	switch ent.Kind {
	case agentproto.EntryThought:
		entID := ent.ID
		open := p.expanded[entID]
		preview := singleLinePreview(ent.Text, 84)
		ui.Column(c).Key(entID).FillWidth().Gap(4).Children(func() {
			hdr := ui.Row(c).Key(entID + ":hdr").FillWidth().Gap(6).Padding(2, 4).Radius(5).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Unselectable()
			hBg := ui.Transparent
			if hdr.Hovered() {
				hBg = theme.PillHover(u)
			}
			hdr = animHoverBg(hdr, "bg", hBg)
			hdr.OnClick(func() {
				p.expanded[entID] = !p.expanded[entID]
				if p.W != nil {
					p.W.changed()
				}
			}).Children(func() {
				ui.Icon(c, icons.Brain).Size(12, 12).TextColor(u.TextMuted).Shrink(0)
				ui.Text(c, i18n.T("gotta.proto.reasoning")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(500).TextColor(u.TextMuted).SingleLine().Shrink(0)
				if !open && preview != "" {
					ui.Text(c, preview).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted.Alpha(0.68)).Grow(1).MinWidth(30).SingleLine().Ellipsis("…")
				} else {
					ui.Spacer(c)
				}
				animChevron(c, open, 10, u.TextMuted.Alpha(0.7))
			})
			if open && strings.TrimSpace(ent.Text) != "" {
				ui.Row(c).Key(entID + ":body").FillWidth().Gap(8).PaddingStart(6).
					Transition(collapsibleBodyTransition()).
					Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
					ui.Box(c).Width(2).FillHeight().Radius(1).Background(u.Text.Alpha(0.12))
					ui.Text(c, strings.TrimSpace(ent.Text)).FontSize(fonts.Scale(fonts.SizeCaption)).
						TextColor(u.TextMuted).Grow(1).MinWidth(0).Wrap()
				})
			}
		})

	case agentproto.EntryToolCall:
		entID := ent.ID
		open := p.expanded[entID]
		detail := toolEntryDetail(ent)
		diffText := strings.TrimSpace(ent.DiffText)
		fileAbs, fileLine, fileCol, hasFile := p.resolveChatFileRef(detail)
		hasDetail := strings.TrimSpace(detail) != "" || diffText != ""
		ui.Column(c).Key(entID).FillWidth().Gap(4).Children(func() {
			hdr := ui.Row(c).Key(entID + ":hdr").FillWidth().Gap(6).Padding(3, 6).Radius(5).
				AlignItems(ui.Center).Unselectable()
			if hasDetail {
				hBg := ui.Transparent
				if hdr.Hovered() {
					hBg = theme.PillHover(u)
				}
				hdr = animHoverBg(hdr, "bg", hBg).Cursor(ui.CursorPointer).OnClick(func() {
					p.expanded[entID] = !p.expanded[entID]
					if p.W != nil {
						p.W.changed()
					}
				})
			}
			hdr.Children(func() {
				switch ent.ToolStatus {
				case "running":
					ui.Spinner(c).Size(12, 12).TextColor(theme.StatusWorking(u))
				case "failed":
					ui.Icon(c, icons.Close).Size(12, 12).TextColor(theme.StatusError(u))
				default:
					ui.Icon(c, toolStepIcon(ent)).Size(12, 12).TextColor(u.TextMuted)
				}
				name := singleLinePreview(ent.ToolName, 80)
				if name == "" {
					name = i18n.T("gotta.proto.tool_call")
				}
				if hasFile {
					ui.Text(c, name).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
						TextColor(u.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(30)
					chipLbl := shortToolFileLabel(fileAbs, p.CWD(), fileLine)
					fChip := ui.Row(c).Height(19).Padding(0, 6).Gap(4).Radius(4).
						AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(1).MinWidth(56).
						Tooltip(i18n.T("gotta.chat.open_file_tip", fileAbs))
					fBg := u.Accent.Alpha(0.11)
					if fChip.Hovered() {
						fBg = u.Accent.Alpha(0.22)
					}
					animHoverBg(fChip, "bg", fBg).OnClick(func() {
						p.openChatFile(fileAbs, fileLine, fileCol)
					}).ContextMenu(func(m *ui.Menu) {
						p.chatFileChipMenu(m, fileAbs, fileLine, fileCol)
					}).Children(func() {
						ui.Icon(c, icons.File).Size(10, 10).TextColor(u.Accent).Shrink(0)
						ui.Text(c, chipLbl).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							TextColor(u.Accent).SingleLine().Ellipsis("…")
					})
					ui.Spacer(c)
				} else if preview := singleLinePreview(detail, 76); preview != "" && preview != name {
					ui.Text(c, name).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
						TextColor(u.TextMuted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(30)
					ui.Text(c, preview).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted.Alpha(0.72)).Grow(1).MinWidth(30).SingleLine().Ellipsis("…")
				} else {
					ui.Text(c, name).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
						TextColor(u.TextMuted).Grow(1).MinWidth(30).SingleLine().Ellipsis("…")
				}
				if diffText != "" {
					_, addN, delN := parseDiffSummaryStats(diffText)
					ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
						if addN > 0 {
							ui.Text(c, fmt.Sprintf("+%d", addN)).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								FontWeight(600).TextColor(theme.DiffAddFg(u)).SingleLine()
						}
						if delN > 0 {
							ui.Text(c, fmt.Sprintf("-%d", delN)).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								FontWeight(600).TextColor(theme.DiffDelFg(u)).SingleLine()
						}
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
				if hasDetail {
					animChevron(c, open, 10, u.TextMuted.Alpha(0.7))
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
			if open && hasDetail {
				ui.Column(c).Key(entID + ":body").FillWidth().Padding(8, 12).Gap(6).Radius(theme.CurrentStyle().ControlRadius).
					Background(theme.InputBg(u)).Border(theme.CurrentStyle().ControlBorderW, theme.CardBorder(u)).
					Transition(collapsibleBodyTransition()).
					Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
					if strings.TrimSpace(detail) != "" && strings.TrimSpace(detail) != diffText {
						if diffText == "" && isUnifiedDiffText(detail) {
							renderDiffLines(c, u, detail, 2400)
						} else {
							ui.Text(c, trimToolOutput(detail, 2400)).
								Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
								TextColor(u.TextMuted).Wrap()
						}
					}
					if diffText != "" {
						renderDiffLines(c, u, diffText, 3200)
					}
				})
			}
		})

	case agentproto.EntryPlan:
		entID := ent.ID
		open := p.expanded[entID]
		doneCnt := 0
		for _, st := range ent.PlanSteps {
			if st.Status == "completed" {
				doneCnt++
			}
		}
		ui.Column(c).Key(entID).FillWidth().Gap(4).Children(func() {
			hdr := ui.Row(c).Key(entID + ":hdr").FillWidth().Gap(6).Padding(3, 6).Radius(5).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Unselectable()
			hBg := ui.Transparent
			if hdr.Hovered() {
				hBg = theme.PillHover(u)
			}
			hdr = animHoverBg(hdr, "bg", hBg)
			hdr.OnClick(func() {
				p.expanded[entID] = !p.expanded[entID]
				if p.W != nil {
					p.W.changed()
				}
			}).Children(func() {
				ui.Icon(c, icons.ListTree).Size(12, 12).TextColor(u.Accent.Alpha(0.85)).Shrink(0)
				ui.Text(c, i18n.T("gotta.proto.plan_title")).FontSize(fonts.Scale(fonts.SizeBadge)).
					FontWeight(500).TextColor(u.TextMuted).SingleLine().Shrink(0)
				ui.Text(c, fmt.Sprintf("%d/%d", doneCnt, len(ent.PlanSteps))).
					Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted.Alpha(0.72)).SingleLine().Shrink(0).
					ContentTransition(numericRollTransition())
				ui.Spacer(c)
				animChevron(c, open, 10, u.TextMuted.Alpha(0.7))
			})
			if open {
				ui.Row(c).Key(entID + ":body").FillWidth().Gap(8).PaddingStart(6).
					Transition(collapsibleBodyTransition()).
					Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
					ui.Box(c).Width(2).FillHeight().Radius(1).Background(u.Accent.Alpha(0.45))
					ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
						for _, st := range ent.PlanSteps {
							st := st
							ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
								dotCol := u.TextMuted.Alpha(0.5)
								switch st.Status {
								case "in_progress":
									dotCol = theme.StatusWorking(u)
								case "completed":
									dotCol = theme.StatusDone(u)
								case "failed":
									dotCol = theme.StatusError(u)
								}
								ui.Box(c).Size(6, 6).Radius(3).Background(dotCol).Shrink(0)
								ui.Text(c, st.Title).FontSize(fonts.Scale(fonts.SizeCaption)).
									TextColor(u.Text).Wrap()
							})
						}
					})
				})
			}
		})
	}
}

func (p *AgentSessionPane) renderEntry(c *ui.Context, u *ui.Theme, ent agentproto.Entry, brandCol ui.Color) {
	switch ent.Kind {
	case agentproto.EntryUser:
		// Right-aligned tinted chat bubble so user prompts stand out clearly from assistant responses.
		cb := p.mdCallbacks()
		row := ui.Row(c).FillWidth().Gap(6).Padding(8, 0, 2, 0).AlignItems(ui.Start)
		rowHovered := row.Hovered()
		row.Children(func() {
			ui.Spacer(c)
			if rowHovered {
				ui.Row(c).Gap(2).Padding(4, 0, 0, 0).AlignItems(ui.Center).Shrink(0).Unselectable().Children(func() {
					qBtn := ui.Row(c).Size(22, 22).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.chat.quote"))
					if qBtn.Hovered() {
						qBtn = qBtn.Background(theme.PillHover(u))
					}
					qBtn.OnClick(func() { p.quoteToPrompt(ent.Text) }).Children(func() {
						ui.Icon(c, icons.ChevStart).Size(11, 11).TextColor(u.TextMuted)
					})
					cBtn := ui.Row(c).Size(22, 22).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Tooltip(i18n.T("gotta.proto.copy_msg"))
					if cBtn.Hovered() {
						cBtn = cBtn.Background(theme.PillHover(u))
					}
					cBtn.OnClick(func() { p.copyText(ent.Text) }).Children(func() {
						ui.Icon(c, icons.Copy).Size(11, 11).TextColor(u.TextMuted)
					})
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			bubbleBg := u.Accent.Alpha(0.14)
			bubbleBd := u.Accent.Alpha(0.32)
			if !u.Dark {
				bubbleBg = u.Accent.Alpha(0.10)
				bubbleBd = u.Accent.Alpha(0.28)
			}
			bubble := ui.Column(c).MaxWidth(680).Padding(9, 14).Gap(6).Radius(12).
				Background(bubbleBg).Border(1, bubbleBd).
				Shrink(1).MinWidth(0).Selectable().SelectionColor(u.Accent.Alpha(0.32))
			bubble.ContextMenu(func(m *ui.Menu) {
				if m.Item(i18n.T("gotta.proto.copy_msg")).Chosen() {
					p.copyText(ent.Text)
				}
				if m.Item(i18n.T("gotta.chat.quote")).Chosen() {
					p.quoteToPrompt(ent.Text)
				}
				if m.Item(i18n.T("gotta.chat.edit_resend")).Chosen() {
					p.Prompt = ent.Text
					p.wantFocus = true
					if p.W != nil {
						p.W.changed()
					}
				}
				m.Separator()
				m.EditItems()
			}).Children(func() {
				if strings.TrimSpace(ent.Text) != "" {
					ui.Text(c, ent.Text).FontSize(fonts.ChatScale(fonts.SizeItem)).FontWeight(400).
						TextColor(u.Text).Wrap()
				}
				for _, ib := range ent.Images {
					renderImageBlock(c, u, p.imgCache, cb, ib)
				}
			})
		})

	case agentproto.EntryThought:
		// Quiet inline disclosure row with a 2px left rail when expanded.
		open := p.expanded[ent.ID]
		preview := singleLinePreview(ent.Text, 88)
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			hdr := ui.Row(c).FillWidth().Gap(6).Padding(3, 0).AlignItems(ui.Center).Cursor(ui.CursorPointer).Unselectable()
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
				ui.Text(c, i18n.T("gotta.proto.thinking")).FontSize(fonts.ChatScale(fonts.SizeBadge)).
					FontWeight(600).TextColor(u.TextMuted).SingleLine()
				if !open && preview != "" {
					ui.Text(c, preview).FontSize(fonts.ChatScale(fonts.SizeBadge)).
						TextColor(u.TextMuted.Alpha(0.72)).Grow(1).MinWidth(40).SingleLine().Ellipsis("…")
				}
			})
			if open && strings.TrimSpace(ent.Text) != "" {
				ui.Row(c).FillWidth().Gap(10).PaddingStart(6).
					Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
					ui.Box(c).Width(2).FillHeight().Radius(1).Background(u.Text.Alpha(0.12))
					ui.Text(c, strings.TrimSpace(ent.Text)).FontSize(fonts.ChatScale(fonts.SizeCaption)).
						TextColor(u.TextMuted).Grow(1).MinWidth(0).Wrap()
				})
			}
		})

	case agentproto.EntryToolCall:
		open := p.expanded[ent.ID]
		detail := toolEntryDetail(ent)
		diffText := strings.TrimSpace(ent.DiffText)
		fileAbs, fileLine, fileCol, hasFile := p.resolveChatFileRef(detail)
		ui.Column(c).FillWidth().Gap(5).Children(func() {
			hdr := ui.Row(c).FillWidth().Gap(8).Padding(5, 8).Radius(6).
				Background(u.Text.Alpha(0.028)).AlignItems(ui.Center).Unselectable()
			hasDetail := strings.TrimSpace(detail) != "" || diffText != ""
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
				name := singleLinePreview(ent.ToolName, 80)
				if name == "" {
					name = i18n.T("gotta.proto.tool_call")
				}
				ui.Text(c, name).FontSize(fonts.ChatScale(fonts.SizeCaption)).FontWeight(500).
					TextColor(u.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(30)
				if hasFile {
					chipLbl := shortToolFileLabel(fileAbs, p.CWD(), fileLine)
					fChip := ui.Row(c).Height(20).Padding(0, 7).Gap(4).Radius(5).
						Background(u.Accent.Alpha(0.11)).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(1).MinWidth(60).
						Tooltip(i18n.T("gotta.chat.open_file_tip", fileAbs))
					if fChip.Hovered() {
						fChip = fChip.Background(u.Accent.Alpha(0.22))
					}
					fChip.OnClick(func() {
						p.openChatFile(fileAbs, fileLine, fileCol)
					}).ContextMenu(func(m *ui.Menu) {
						p.chatFileChipMenu(m, fileAbs, fileLine, fileCol)
					}).Children(func() {
						ui.Icon(c, icons.File).Size(10, 10).TextColor(u.Accent).Shrink(0)
						ui.Text(c, chipLbl).Font(fonts.Family).FontSize(fonts.ChatScale(fonts.SizeBadge - 1)).
							TextColor(u.Accent).SingleLine().Ellipsis("…")
					})
					ui.Spacer(c)
				} else {
					ui.Spacer(c)
				}
				if diffText != "" {
					_, addN, delN := parseDiffSummaryStats(diffText)
					ui.Row(c).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
						if addN > 0 {
							ui.Text(c, fmt.Sprintf("+%d", addN)).Font(fonts.Family).FontSize(fonts.ChatScale(fonts.SizeBadge - 1)).
								FontWeight(600).TextColor(theme.DiffAddFg(u)).SingleLine()
						}
						if delN > 0 {
							ui.Text(c, fmt.Sprintf("-%d", delN)).Font(fonts.Family).FontSize(fonts.ChatScale(fonts.SizeBadge - 1)).
								FontWeight(600).TextColor(theme.DiffDelFg(u)).SingleLine()
						}
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
				if ent.ToolKind != "" {
					ui.Text(c, ent.ToolKind).FontSize(fonts.ChatScale(fonts.SizeBadge)).
						TextColor(u.TextMuted.Alpha(0.75)).SingleLine().Shrink(0)
				} else {
					ui.Box(c).Size(0, 0)
				}
				if hasDetail {
					chev := icons.Chevron
					if open {
						chev = icons.ChevDown
					}
					ui.Icon(c, chev).Size(11, 11).TextColor(u.TextMuted.Alpha(0.7)).Shrink(0)
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
			if open && hasDetail {
				ui.Column(c).FillWidth().Padding(8, 12).Gap(6).Radius(theme.CurrentStyle().ControlRadius).
					Background(theme.InputBg(u)).Border(theme.CurrentStyle().ControlBorderW, theme.CardBorder(u)).
					Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
					if strings.TrimSpace(detail) != "" && strings.TrimSpace(detail) != diffText {
						if diffText == "" && isUnifiedDiffText(detail) {
							renderDiffLines(c, u, detail, 2400)
						} else {
							ui.Text(c, trimToolOutput(detail, 2400)).
								Font(fonts.Family).FontSize(fonts.ChatScale(fonts.SizeBadge)).
								TextColor(u.TextMuted).Wrap()
						}
					}
					if diffText != "" {
						renderDiffLines(c, u, diffText, 3200)
					}
				})
			}
		})

	case agentproto.EntryPlan:
		ui.Row(c).FillWidth().Gap(10).Padding(4, 2).
			Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
			ui.Box(c).Width(2).FillHeight().Radius(1).Background(u.Accent.Alpha(0.45))
			ui.Column(c).Grow(1).MinWidth(0).Gap(6).Children(func() {
				ui.Text(c, i18n.T("gotta.proto.plan_title")).FontSize(fonts.ChatScale(fonts.SizeBadge)).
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
						ui.Text(c, st.Title).FontSize(fonts.ChatScale(fonts.SizeCaption)).
							TextColor(u.Text).Wrap()
					})
				}
			})
		})

	case agentproto.EntryApproval:
		p.renderApprovalCard(c, u, ent)

	case agentproto.EntryAssistant:
		p.renderAssistantEntry(c, u, ent, brandCol)

	case agentproto.EntryWidget:
		p.renderWidgetEntry(c, u, ent)

	case agentproto.EntryActivity:
		p.renderActivityEntry(c, u, ent)

	case agentproto.EntrySystem:
		fg := u.TextMuted
		bg := u.Text.Alpha(0.03)
		bd := theme.CardBorder(u)
		if strings.Contains(strings.ToLower(ent.Text), "error") || strings.Contains(strings.ToLower(ent.Text), "failed") {
			fg = theme.StatusError(u)
			bg = fg.Alpha(0.08)
			bd = fg.Alpha(0.35)
		}
		st := theme.CurrentStyle()
		sysCard := ui.Row(c).FillWidth().Padding(8, 12).Radius(st.ControlRadius).Background(bg).
			Clip().Selectable().SelectionColor(u.Accent.Alpha(0.32))
		if st.ControlBorderW > 0 {
			sysCard = sysCard.Border(st.ControlBorderW, bd)
		}
		sysCard.Children(func() {
			ui.Text(c, ent.Text).FontSize(fonts.ChatScale(fonts.SizeCaption)).
				TextColor(fg).Grow(1).MinWidth(0).Wrap()
		})
	}
}

func (p *AgentSessionPane) respondApproval(approvalID, optID, label string, allow bool) {
	if p.Sess == nil || approvalID == "" {
		return
	}
	if p.approvalSending == nil {
		p.approvalSending = map[string]bool{}
	}
	if p.approvalErr == nil {
		p.approvalErr = map[string]string{}
	}
	if p.approvalSending[approvalID] {
		return
	}
	p.approvalSending[approvalID] = true
	delete(p.approvalErr, approvalID)
	if p.W != nil {
		p.W.changed()
	}
	sess := p.Sess
	w := p.W
	go func() {
		err := sess.RespondApproval(approvalID, optID, label, allow)
		update := func() {
			delete(p.approvalSending, approvalID)
			if err != nil {
				p.approvalErr[approvalID] = err.Error()
				if w != nil {
					w.say(i18n.T("gotta.agent.approval_failed", err.Error()))
				}
			}
			if w != nil {
				w.changed()
			}
		}
		if w != nil {
			w.post(update)
		} else {
			update()
		}
	}()
}

func (p *AgentSessionPane) renderApprovalCard(c *ui.Context, u *ui.Theme, ent agentproto.Entry) {
	if len(ent.Questions) > 0 {
		p.renderQuestionCard(c, u, ent)
		return
	}
	risk, destructive := ent.RiskLevel, ent.Destructive
	if risk == "" {
		risk, destructive = agentproto.ClassifyApprovalRisk(ent.ToolName, ent.Text, ent.Command+"\n"+ent.ToolDetail)
	}
	isDest := destructive || risk == agentproto.RiskDestructive

	var bg, fg, bd, badgeBg, badgeFg ui.Color
	var riskLabel string
	switch {
	case isDest:
		bg = theme.RiskDestructiveBg(u)
		fg = theme.RiskDestructiveFg(u)
		bd = fg.Alpha(0.65)
		badgeBg = fg.Alpha(0.18)
		badgeFg = fg
		riskLabel = i18n.T("gotta.agent.risk_destructive")
	case risk == agentproto.RiskHigh:
		bg = theme.RiskCautionBg(u)
		fg = theme.RiskCautionFg(u)
		bd = fg.Alpha(0.65)
		badgeBg = fg.Alpha(0.18)
		badgeFg = fg
		riskLabel = i18n.T("gotta.agent.risk_high")
	case risk == agentproto.RiskMedium:
		bg = theme.RiskCautionBg(u)
		fg = theme.RiskCautionFg(u)
		bd = fg.Alpha(0.45)
		badgeBg = fg.Alpha(0.14)
		badgeFg = fg
		riskLabel = i18n.T("gotta.agent.risk_medium")
	default:
		fg = theme.BadgeTeal(u)
		bg = fg.Alpha(0.10)
		bd = fg.Alpha(0.45)
		badgeBg = theme.BadgeTeal(u)
		badgeFg = theme.BadgeTealText(u)
		riskLabel = i18n.T("gotta.agent.risk_low")
	}
	if ent.Resolved {
		bg = theme.ComposerBg(u)
		bd = theme.CardBorder(u)
		fg = u.TextMuted
	}

	sending := p.approvalSending[ent.ApprovalID]
	errMsg := p.approvalErr[ent.ApprovalID]

	st := theme.CurrentStyle()
	apCard := ui.Column(c).FillWidth().Padding(14, 16).Gap(10).Radius(st.CardRadius).Background(bg)
	if st.CardBorderWidth > 0 {
		apCard = apCard.Border(st.CardBorderWidth, bd)
	}
	apCard.Children(func() {
		// Header row: Lock icon + title + tool name + risk badge + resolved pill
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.Lock).Size(14, 14).TextColor(fg).Shrink(0)
			ui.Text(c, i18n.T("gotta.proto.approval_title")).FontSize(fonts.Scale(fonts.SizeCaption)).
				FontWeight(700).TextColor(fg).SingleLine().Shrink(0)
			if ent.ToolName != "" {
				ui.Text(c, ent.ToolName).Font(fonts.Family).FontSize(fonts.ChatScale(fonts.SizeCaption)).
					FontWeight(600).TextColor(u.Text).Grow(1).MinWidth(40).Ellipsis("…")
			} else {
				ui.Spacer(c)
			}
			// Risk Badge
			if !ent.Resolved {
				ui.Row(c).Height(20).Padding(0, 8).Radius(5).Background(badgeBg).
					AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c, riskLabel).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						FontWeight(700).TextColor(badgeFg).SingleLine()
				})
			} else {
				ui.Row(c).Height(22).Padding(0, 8).Gap(4).Radius(6).
					Background(theme.StatusDone(u).Alpha(0.15)).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Icon(c, icons.Check).Size(11, 11).TextColor(theme.StatusDone(u))
					ui.Text(c, ent.ChosenLabel).FontSize(fonts.Scale(fonts.SizeBadge)).
						FontWeight(600).TextColor(theme.StatusDone(u)).SingleLine()
				})
			}
		})

		// Summary text with literal markdown backticks stripped cleanly
		if sum := strings.TrimSpace(stripInlineBackticks(ent.Text)); sum != "" {
			ui.Column(c).FillWidth().Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
				ui.Text(c, sum).FontSize(fonts.ChatScale(fonts.SizeCaption)).
					TextColor(u.Text).Wrap()
			})
		}

		// Target file path chip if present
		if tp := strings.TrimSpace(ent.TargetPath); tp != "" {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.File).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
				ui.Text(c, tp).Font(fonts.Family).FontSize(fonts.ChatScale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted).SingleLine().Ellipsis("…")
			})
		}

		// Inline +/- tinted diff view when DiffText is provided
		diffRaw := strings.TrimSpace(ent.DiffText)
		if diffRaw != "" {
			const maxPreview = 1200
			expanded := p.approvalExpanded[ent.ID+":diff"]
			diffRunes := []rune(diffRaw)
			tooLong := len(diffRunes) > maxPreview
			shownDiff := diffRaw
			if tooLong && !expanded {
				shownDiff = string(diffRunes[:maxPreview]) + "\n…"
			}
			ui.Column(c).FillWidth().Radius(7).Background(theme.InputBg(u)).
				Border(1, theme.CardBorder(u)).Clip().Children(func() {
				ui.ScrollHorizontal(c).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Padding(6, 0).Gap(1).
						Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
						for _, ln := range strings.Split(strings.ReplaceAll(shownDiff, "\r\n", "\n"), "\n") {
							lnBg := ui.Transparent
							lnFg := u.TextMuted
							switch {
							case strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++"):
								lnBg = theme.DiffAddBg(u)
								lnFg = theme.DiffAddFg(u)
							case strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---"):
								lnBg = theme.DiffDelBg(u)
								lnFg = theme.DiffDelFg(u)
							case strings.HasPrefix(ln, "@@"):
								lnFg = u.Accent
							}
							ui.Row(c).FillWidth().Padding(1, 10).Background(lnBg).Children(func() {
								ui.Text(c, ln).Font(fonts.Family).FontSize(fonts.ChatScale(fonts.SizeBadge)).
									TextColor(lnFg).SingleLine()
							})
						}
					})
				})
				if tooLong {
					togLbl := i18n.T("gotta.agent.expand_detail")
					if expanded {
						togLbl = i18n.T("gotta.agent.collapse_detail")
					}
					tBtn := ui.Row(c).FillWidth().Height(24).Padding(0, 10).
						Background(u.Text.Alpha(0.03)).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if tBtn.Hovered() {
						tBtn = tBtn.Background(theme.PillHover(u))
					}
					tBtn.OnClick(func() {
						p.approvalExpanded[ent.ID+":diff"] = !expanded
						if p.W != nil {
							p.W.changed()
						}
					}).Children(func() {
						ui.Text(c, togLbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							FontWeight(600).TextColor(u.Accent).SingleLine()
					})
				}
			})
		}

		// Styled command / detail code block with expand/collapse toggle (>1200 chars)
		codeDetail := strings.TrimSpace(ent.Command)
		if codeDetail == "" {
			codeDetail = strings.TrimSpace(stripInlineBackticks(ent.ToolDetail))
		}
		if codeDetail != "" && codeDetail != diffRaw {
			const maxPreview = 1200
			expanded := p.approvalExpanded[ent.ID]
			detRunes := []rune(codeDetail)
			tooLong := len(detRunes) > maxPreview
			shown := codeDetail
			if tooLong && !expanded {
				shown = string(detRunes[:maxPreview]) + "\n…"
			}
			ui.Column(c).FillWidth().Radius(7).Background(theme.InputBg(u)).
				Border(1, theme.CardBorder(u)).Clip().Children(func() {
				ui.Column(c).FillWidth().Padding(8, 10).
					Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
					ui.Text(c, shown).Font(fonts.Family).FontSize(fonts.ChatScale(fonts.SizeBadge)).
						TextColor(u.Text).Wrap()
				})
				if tooLong {
					togLbl := i18n.T("gotta.agent.expand_detail")
					if expanded {
						togLbl = i18n.T("gotta.agent.collapse_detail")
					}
					tBtn := ui.Row(c).FillWidth().Height(24).Padding(0, 10).
						Background(u.Text.Alpha(0.03)).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if tBtn.Hovered() {
						tBtn = tBtn.Background(theme.PillHover(u))
					}
					tBtn.OnClick(func() {
						p.approvalExpanded[ent.ID] = !expanded
						if p.W != nil {
							p.W.changed()
						}
					}).Children(func() {
						ui.Text(c, togLbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
							FontWeight(600).TextColor(u.Accent).SingleLine()
					})
				}
			})
		}

		// Inline error banner when RespondApproval fails
		if errMsg != "" {
			errCol := theme.StatusError(u)
			ui.Row(c).FillWidth().Padding(6, 10).Gap(6).Radius(6).
				Background(errCol.Alpha(0.12)).Border(1, errCol.Alpha(0.45)).
				AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Close).Size(11, 11).TextColor(errCol).Shrink(0)
				ui.Text(c, i18n.T("gotta.agent.approval_failed", errMsg)).
					FontSize(fonts.ChatScale(fonts.SizeBadge)).TextColor(errCol).Wrap()
			})
		}

		// Editable HITL command editor (for non-resolved command approvals).
		if p.approvalEditing == nil {
			p.approvalEditing = map[string]bool{}
		}
		if p.approvalEditBuf == nil {
			p.approvalEditBuf = map[string]string{}
		}
		isEditingCmd := !ent.Resolved && p.approvalEditing[ent.ApprovalID]
		if isEditingCmd {
			editVal := p.approvalEditBuf[ent.ApprovalID]
			ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(7).
				Background(theme.InputBg(u)).Border(1, u.Accent.Alpha(0.45)).Children(func() {
				ui.TextInput(c, &editVal).Font(fonts.Family).FillWidth().
					OnChange(func() { p.approvalEditBuf[ent.ApprovalID] = editVal })
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					apBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
						Background(u.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					apBtn.OnClick(func() {
						edited := strings.TrimSpace(p.approvalEditBuf[ent.ApprovalID])
						p.approvalEditing[ent.ApprovalID] = false
						if edited == "" {
							return
						}
						p.respondApproval(ent.ApprovalID, "reject", i18n.T("gotta.approval.edited_label"), false)
						p.Prompt = "Use this edited command instead:\n" + edited
						p.submitPrompt()
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.approval.apply_edit")).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.AccentText).SingleLine()
					})
					cnBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
						Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					cnBtn.OnClick(func() {
						p.approvalEditing[ent.ApprovalID] = false
						if p.W != nil {
							p.W.changed()
						}
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.widget.cancel")).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).SingleLine()
					})
				})
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		// Localized action buttons + pending spinner + keycap hint
		if !ent.Resolved {
			opts := ent.Options
			if len(opts) == 0 {
				opts = []agentproto.ApprovalOption{
					{ID: "allow_once", Label: i18n.T("gotta.agent.allow_once"), Kind: "allow_once"},
					{ID: "reject", Label: i18n.T("gotta.agent.reject"), Kind: "reject"},
				}
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				for _, opt := range opts {
					opt := opt
					// Never allow "Always allow in folder" for destructive operations.
					if opt.Kind == "allow_always" && isDest {
						continue
					}
					allow := opt.Kind != "reject"
					// Preserve custom option labels from drivers (e.g. ACP); only localize empty or generic English ones.
					lbl := strings.TrimSpace(opt.Label)
					switch opt.Kind {
					case "allow_once":
						if isGenericAllowOnceLabel(lbl) {
							lbl = i18n.T("gotta.agent.allow_once")
						}
					case "allow_always":
						if isGenericAllowAlwaysLabel(lbl) {
							lbl = i18n.T("gotta.agent.always_allow_dir")
						}
					case "reject":
						if isGenericRejectLabel(lbl) {
							lbl = i18n.T("gotta.agent.reject")
						}
					}
					btnBg := theme.InputBg(u)
					btnFg := u.Text
					btnBd := theme.CardBorder(u)
					if opt.Kind == "allow_once" {
						if isDest {
							btnBg = theme.RiskDestructiveFg(u)
							btnFg = theme.RiskDestructiveBg(u)
							btnBd = btnBg
						} else {
							btnBg = u.Accent
							btnFg = u.AccentText
							btnBd = u.Accent
						}
					} else if !allow {
						btnFg = theme.StatusError(u)
						btnBd = theme.StatusError(u).Alpha(0.45)
					}
					btn := ui.Row(c).Height(28).Padding(0, 12).Gap(5).Radius(7).
						Background(btnBg).Border(1, btnBd).AlignItems(ui.Center).Shrink(0)
					if sending {
						btn = btn.Opacity(0.6)
					} else {
						btn = btn.Cursor(ui.CursorPointer)
						if btn.Hovered() {
							if opt.Kind == "allow_once" {
								btn = btn.Background(btnBg.Alpha(0.86))
							} else {
								btn = btn.Background(theme.PillHover(u))
							}
						}
					}
					btn.OnClick(func() {
						if sending {
							return
						}
						if allow && isDest {
							// Destructive confirm guard: require explicit 2-step confirmation.
							p.approvalConfirmID = ent.ApprovalID
							p.approvalConfirmOptID = opt.ID
							p.approvalConfirmLabel = lbl
							if p.W != nil {
								p.W.changed()
							}
							return
						}
						if p.approvalConfirmID == ent.ApprovalID {
							p.approvalConfirmID = ""
						}
						p.respondApproval(ent.ApprovalID, opt.ID, lbl, allow)
					}).Children(func() {
						ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(btnFg).SingleLine()
					})
				}
				if strings.TrimSpace(ent.Command) != "" && !isEditingCmd {
					edBtn := ui.Row(c).Height(28).Padding(0, 10).Radius(7).
						Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if edBtn.Hovered() {
						edBtn = edBtn.Background(theme.PillHover(u))
					}
					edBtn.OnClick(func() {
						p.approvalEditBuf[ent.ApprovalID] = ent.Command
						p.approvalEditing[ent.ApprovalID] = true
						if p.W != nil {
							p.W.changed()
						}
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.approval.edit_cmd")).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(500).TextColor(u.TextMuted).SingleLine()
					})
				}
				if sending {
					ui.Spinner(c).Size(14, 14).TextColor(fg)
				}
				ui.Spacer(c)
				if !isDest {
					ui.Text(c, i18n.T("gotta.agent.approval_keys_hint")).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(u.TextMuted.Alpha(0.75)).SingleLine()
				}
			})

			// Inline 2-step destructive confirmation bar (always mounted with placeholder)
			if isDest && p.approvalConfirmID == ent.ApprovalID {
				dFg := theme.RiskDestructiveFg(u)
				ui.Row(c).FillWidth().Padding(8, 10).Gap(8).Radius(7).
					Background(theme.RiskDestructiveBg(u)).Border(1, dFg.Alpha(0.60)).
					AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.Lock).Size(12, 12).TextColor(dFg).Shrink(0)
					ui.Text(c, "Destructive command — confirm execution?").
						FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
						TextColor(dFg).Grow(1).MinWidth(0).Wrap()
					cBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
						Background(dFg).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					if cBtn.Hovered() {
						cBtn = cBtn.Background(dFg.Alpha(0.86))
					}
					cBtn.OnClick(func() {
						optID := p.approvalConfirmOptID
						if optID == "" {
							optID = "allow_once"
						}
						lbl := p.approvalConfirmLabel
						if lbl == "" {
							lbl = i18n.T("gotta.agent.allow_once")
						}
						p.approvalConfirmID = ""
						p.approvalConfirmOptID = ""
						p.approvalConfirmLabel = ""
						p.respondApproval(ent.ApprovalID, optID, lbl, true)
					}).Children(func() {
						ui.Text(c, "Confirm destructive action").FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(700).TextColor(theme.RiskDestructiveBg(u)).SingleLine()
					})
					xBtn := ui.Row(c).Height(26).Padding(0, 10).Radius(6).
						Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
					xBtn.OnClick(func() {
						p.approvalConfirmID = ""
						p.approvalConfirmOptID = ""
						p.approvalConfirmLabel = ""
						if p.W != nil {
							p.W.changed()
						}
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.widget.cancel")).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).SingleLine()
					})
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		}
	})
}

func formatEntryTurnMetrics(m *agentproto.TurnMetrics, model string) (label, tooltip string) {
	if m == nil {
		return "", ""
	}
	baseLbl, baseTip := formatTurnMetricsSummary(m)
	var parts []string
	if baseLbl != "" {
		parts = append(parts, baseLbl)
	}
	if m.OutputTokens > 0 {
		parts = append(parts, "↓"+formatTokens(m.OutputTokens))
	}
	cost := m.CostUSD
	if cost <= 0 && (m.InputTokens > 0 || m.OutputTokens > 0) {
		cost = agentproto.EstimateTurnCostUSD(model, agentproto.Usage{
			InputTokens:      m.InputTokens,
			OutputTokens:     m.OutputTokens,
			CacheReadTokens:  m.CacheReadTok,
			CacheWriteTokens: m.CacheWriteTok,
			Model:            model,
		})
	}
	if cost > 0 {
		parts = append(parts, formatCostUSD(cost))
	}
	if len(parts) == 0 {
		return "", ""
	}
	label = strings.Join(parts, " · ")
	tooltip = baseTip
	if cost > 0 && !strings.Contains(tooltip, "Cost:") {
		if tooltip != "" {
			tooltip += "\n"
		}
		tooltip += "Cost: " + formatCostUSD(cost)
	}
	if tooltip == "" {
		tooltip = label
	}
	return label, tooltip
}

func (p *AgentSessionPane) renderAssistantEntry(c *ui.Context, u *ui.Theme, ent agentproto.Entry, brandCol ui.Color) {
	if strings.TrimSpace(ent.Text) == "" && len(ent.Images) == 0 {
		return
	}
	cb := p.mdCallbacks()
	model := ""
	if p.Sess != nil {
		model = p.viewSnapshot().Usage.Model
	}
	col := ui.Column(c).FillWidth().Padding(4, 2).Gap(8)
	hovered := col.Hovered()
	actOpacity := float32(0.0)
	if hovered {
		actOpacity = 1.0
	}
	col.Children(func() {
		// Compact right-aligned hover action strip without repeating the session title above every reply.
		ui.Row(c).FillWidth().Height(20).AlignItems(ui.Center).Unselectable().Children(func() {
			ui.Spacer(c)

			// Always-mounted hover-fading action icons (stable positional IDs)
			actBar := ui.Row(c).Gap(2).AlignItems(ui.Center).Shrink(0)
			animOpacity(actBar, "hov", actOpacity).Children(func() {
				msgIconBtn := func(ic *ui.SVG, tip string, fn func()) {
					b := ui.Row(c).Size(22, 22).Radius(5).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Tooltip(tip).Label(tip)
					bg := ui.Transparent
					if b.Hovered() {
						bg = theme.PillHover(u)
					}
					animHoverBg(b, "bg", bg).OnClick(fn).Children(func() {
						ui.Icon(c, ic).Size(12, 12).TextColor(u.TextMuted)
					})
				}

				// Save as Artifact
				msgIconBtn(icons.Bookmark, i18n.T("gotta.agent.save_artifact"), func() {
					if p.Sess == nil {
						return
					}
					title := singleLinePreview(stripInlineBackticks(ent.Text), 48)
					if title == "" {
						title = "Deliverable"
					}
					art := p.Sess.UpsertArtifact("", title, agentproto.ArtifactMarkdown, "", ent.Text, "")
					if p.W != nil {
						p.W.say(i18n.T("gotta.agent.saved_artifact"))
						p.W.OpenArtifactsDrawer(art.ID)
					}
				})

				// Fork from here
				msgIconBtn(icons.GitBranch, i18n.T("gotta.agent.fork_from_here"), func() {
					if p.W != nil {
						p.W.ForkAgentSession(p, ent.ID)
					}
				})

				// Quote
				msgIconBtn(icons.ChevStart, i18n.T("gotta.chat.quote"), func() {
					p.quoteToPrompt(ent.Text)
				})

				// Copy
				msgIconBtn(icons.Copy, i18n.T("gotta.proto.copy_msg"), func() {
					p.copyText(ent.Text)
				})
			})
		})
		body := ui.Column(c).FillWidth().Gap(8).Selectable().SelectionColor(u.Accent.Alpha(0.32))
		body.ContextMenu(func(m *ui.Menu) {
			if m.Item(i18n.T("gotta.chat.copy_markdown")).Chosen() {
				p.copyText(ent.Text)
			}
			if m.Item(i18n.T("gotta.chat.quote")).Chosen() {
				p.quoteToPrompt(ent.Text)
			}
			if m.Item(i18n.T("gotta.agent.save_artifact")).Chosen() && p.Sess != nil {
				title := singleLinePreview(stripInlineBackticks(ent.Text), 48)
				if title == "" {
					title = "Deliverable"
				}
				art := p.Sess.UpsertArtifact("", title, agentproto.ArtifactMarkdown, "", ent.Text, "")
				if p.W != nil {
					p.W.say(i18n.T("gotta.agent.saved_artifact"))
					p.W.OpenArtifactsDrawer(art.ID)
				}
			}
			if m.Item(i18n.T("gotta.agent.fork_from_here")).Chosen() && p.W != nil {
				p.W.ForkAgentSession(p, ent.ID)
			}
			m.Separator()
			m.EditItems()
		}).Children(func() {
			if strings.TrimSpace(ent.Text) != "" {
				renderMarkdown(c, u, ent.Text, p.imgCache, cb)
			}
			for _, ib := range ent.Images {
				renderImageBlock(c, u, p.imgCache, cb, ib)
			}
		})

		// Subtle per-turn metrics footer stamp (TTFT · TPS · tokens · cost)
		if mLbl, mTip := formatEntryTurnMetrics(ent.Metrics, model); mLbl != "" {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Unselectable().Children(func() {
				ui.Text(c, mLbl).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
					TextColor(u.TextMuted.Alpha(0.68)).SingleLine().Tooltip(mTip)
			})
		} else {
			ui.Box(c).Size(0, 0)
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
	stripW := p.composerHandle.Bounds(c).W
	compactStrip := stripW > 0 && stripW < 480
	ui.Row(c).FillWidth().Height(28).Padding(0, 14).Gap(6).
		Background(theme.ChromeBg(u)).AlignItems(ui.Center).Children(func() {
		if p.sleeping {
			pill := ui.Row(c).Height(20).Padding(0, 7).Gap(4).Radius(theme.CurrentStyle().BadgeRadius).
				Background(theme.PillActive(u)).Border(1, theme.CardBorder(u)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.agent.sleeping_tip")).Label(i18n.T("gotta.agent.wake")).
				OnClick(func() {
					if p.W != nil {
						p.W.WakeAgentSession(p, "", nil)
					}
				})
			pill.Children(func() {
				ui.Icon(c, icons.Moon).Size(10, 10).TextColor(u.TextMuted).Shrink(0)
				ui.Text(c, i18n.T("gotta.agent.sleeping_badge")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					FontWeight(600).TextColor(u.TextMuted).SingleLine()
			})
		} else {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				renderStatusDot(c, u, st)
				ui.Text(c, agentStateLabel(st)).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
					TextColor(u.Text).SingleLine().Shrink(0).ContentTransition(contentFadeTransition())
			})
		}

		if cwd := shortHeaderPath(p.CWD()); cwd != "" && !compactStrip {
			cwdBtn := ui.Row(c).Height(20).Padding(0, 5).Gap(4).Radius(4).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(1)
			cwdBg := ui.Transparent
			if cwdBtn.Hovered() {
				cwdBg = theme.PillHover(u)
			}
			animHoverBg(cwdBtn, "bg", cwdBg).Tooltip(p.CWD()).OnClick(func() {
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

		if !compactStrip && p.W != nil {
			if br := p.W.cachedGitBranchFor(p.TargetID, p.CWD()); br != "" {
				brBtn := ui.Row(c).Height(20).Padding(0, 5).Gap(4).Radius(4).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(1)
				brBg := ui.Transparent
				brCol := u.TextMuted
				if brBtn.Hovered() {
					brBg = theme.PillHover(u)
					brCol = u.Text
				}
				animHoverBg(brBtn, "bg", brBg).Tooltip(i18n.T("gotta.git.toggle") + ": " + br).OnClick(func() {
					p.W.OpenProjectInGit(p.TargetID, p.CWD())
				}).Children(func() {
					ui.Icon(c, icons.GitBranch).Size(11, 11).TextColor(brCol).Shrink(0)
					ui.Text(c, br).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(brCol).
						MaxWidth(120).SingleLine().Ellipsis("…")
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
		} else {
			ui.Box(c).Size(0, 0)
		}

		act := singleLinePreview(stripInlineBackticks(formatLiveActivity(snap.ActivityOrApproval(), snap.State)), 100)
		if p.pendingLabel != "" {
			act = p.pendingLabel
		} else if p.resuming {
			act = i18n.T("gotta.composer.resuming")
		}
		if act != "" {
			ui.Text(c, act).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).
				Grow(1).MinWidth(30).Shrink(2).SingleLine().Ellipsis("…")
		} else {
			ui.Spacer(c)
		}

		// Jump-to-bottom button is now a floating icon anchored above the composer.
		ui.Box(c).Size(0, 0)

		if !compactStrip && snap.Usage.InputTokens+snap.Usage.OutputTokens > 0 {
			tok := fmt.Sprintf("↑%s ↓%s", formatTokens(snap.Usage.InputTokens), formatTokens(snap.Usage.OutputTokens))
			ui.Text(c, tok).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.TextMuted).SingleLine().Shrink(0).
				ContentTransition(numericRollTransition())
		} else {
			ui.Box(c).Size(0, 0)
		}

		if !compactStrip {
			if mLbl, mTip := formatTurnMetricsSummary(snap.Metrics); mLbl != "" {
				ui.Text(c, mLbl).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted).SingleLine().Shrink(0).Tooltip(mTip).
					ContentTransition(numericRollTransition())
			} else {
				ui.Box(c).Size(0, 0)
			}
		} else {
			ui.Box(c).Size(0, 0)
		}

		if !compactStrip && snap.SessionID != "" {
			shortSID := snap.SessionID
			if len(shortSID) > 8 {
				shortSID = shortSID[:8]
			}
			sidBtn := ui.Row(c).Height(20).Padding(0, 5).Radius(4).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Tooltip(snap.SessionID)
			sidBg := u.Text.Alpha(0.05)
			if sidBtn.Hovered() {
				sidBg = theme.PillHover(u)
			}
			animHoverBg(sidBtn, "bg", sidBg).OnClick(func() {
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

		if !compactStrip {
			curChatSz := fonts.ChatFontSize()
			szLbl := fmt.Sprintf("%.0f", curChatSz)
			szBtn := ui.Row(c).Height(20).Padding(0, 5).Radius(4).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.settings.chat_font_size") + ": " + szLbl + "px")
			szBg := u.Text.Alpha(0.05)
			if szBtn.Hovered() {
				szBg = theme.PillHover(u)
			}
			animHoverBg(szBtn, "bg", szBg).PopoverMenuButton(func(m *ui.Menu) {
				presets := []float32{11, 12, 13, 14, 15, 16, 18, 20, 22, 24}
				for _, ps := range presets {
					ps := ps
					if m.Item(fmt.Sprintf("%.0fpx", ps)).Checked(curChatSz == ps).Chosen() {
						settings.Current().Set(func(vv *settings.Values) { vv.ChatFontSize = ps })
						if p.W != nil {
							p.W.changed()
						}
					}
				}
				m.Separator()
				if m.Item(i18n.T("gotta.settings.chat_font_reset")).Chosen() {
					settings.Current().Set(func(vv *settings.Values) { vv.ChatFontSize = fonts.DefaultChatSize })
					if p.W != nil {
						p.W.changed()
					}
				}
			}).Children(func() {
				ui.Text(c, szLbl).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted).SingleLine().ContentTransition(numericRollTransition())
			})

			widthLbl, widthID := chatWidthLabel()
			wBtn := ui.Row(c).Height(20).Padding(0, 5).Radius(4).Background(u.Text.Alpha(0.05)).
				AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(i18n.T("gotta.settings.chat_width") + ": " + widthLbl)
			if wBtn.Hovered() {
				wBtn = wBtn.Background(theme.PillHover(u))
			}
			wBtn.OnClick(func() {
				next := nextChatWidth(widthID)
				settings.Current().Set(func(vv *settings.Values) { vv.ChatWidth = next })
				if p.W != nil {
					p.W.changed()
				}
			}).Children(func() {
				ui.Text(c, widthLbl).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.TextMuted).SingleLine()
			})
		} else {
			ui.Box(c).Size(0, 0)
			ui.Box(c).Size(0, 0)
		}

		ui.Row(c).Height(20).Padding(0, 7).Radius(theme.CurrentStyle().BadgeRadius).Background(theme.BadgeTeal(u)).
			AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Text(c, p.ProtocolBadge()).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
				TextColor(theme.BadgeTealText(u)).SingleLine()
		})
	})
}

var chatWidthLevels = []struct {
	id    string
	maxW  float32
	label string
}{
	{"narrow", 680, "680"},
	{"normal", 780, "780"},
	{"wide", 960, "960"},
	{"wider", 1200, "1200"},
	{"full", 0, "100%"},
}

func currentChatWidthID() string {
	id := strings.ToLower(strings.TrimSpace(settings.Current().Values().ChatWidth))
	for _, lv := range chatWidthLevels {
		if lv.id == id {
			return lv.id
		}
	}
	return "normal"
}

func chatMaxWidth() float32 {
	id := currentChatWidthID()
	for _, lv := range chatWidthLevels {
		if lv.id == id {
			return lv.maxW
		}
	}
	return 780
}

func chatWidthLabel() (label, id string) {
	id = currentChatWidthID()
	for _, lv := range chatWidthLevels {
		if lv.id == id {
			return lv.label, lv.id
		}
	}
	return "780", "normal"
}

func nextChatWidth(cur string) string {
	for i, lv := range chatWidthLevels {
		if lv.id == cur {
			return chatWidthLevels[(i+1)%len(chatWidthLevels)].id
		}
	}
	return "normal"
}

func applyChatWidth(el ui.Element, maxW float32) ui.Element {
	if maxW > 0 {
		return el.MaxWidth(maxW)
	}
	return el
}

func (p *AgentSessionPane) syncPickerPrompt(prompt string) {
	if prompt != p.lastPickerPrompt {
		p.dismissedPickerToken = ""
		p.lastPickerPrompt = prompt
	}
}

func (p *AgentSessionPane) isPickerDismissed(kind, token string) bool {
	return p.dismissedPickerToken != "" && p.dismissedPickerToken == kind+":"+token
}

func (p *AgentSessionPane) dismissPicker(kind, token string) {
	p.dismissedPickerToken = kind + ":" + token
	p.lastPickerPrompt = p.Prompt
}

func parseDiffSummaryStats(diffText string) (files []string, added, deleted int) {
	seen := map[string]bool{}
	for _, ln := range strings.Split(strings.ReplaceAll(diffText, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(ln, "diff --git "):
			parts := strings.Fields(ln)
			if len(parts) >= 4 {
				f := strings.TrimPrefix(parts[3], "b/")
				if f != "" && !seen[f] {
					seen[f] = true
					files = append(files, f)
				}
			}
		case strings.HasPrefix(ln, "+++ "):
			f := strings.TrimSpace(strings.TrimPrefix(ln, "+++ "))
			f = strings.TrimPrefix(f, "b/")
			if f != "" && f != "/dev/null" && !seen[f] {
				seen[f] = true
				files = append(files, f)
			}
		case strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++"):
			added++
		case strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---"):
			deleted++
		}
	}
	return files, added, deleted
}

func (p *AgentSessionPane) renderDiffSummaryChip(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot) {
	diffRaw := strings.TrimSpace(snap.DiffSummary)
	ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
		if diffRaw == "" {
			return
		}
		files, addN, delN := parseDiffSummaryStats(diffRaw)
		lbl := "Diff"
		if len(files) > 0 {
			lbl = i18n.T("gotta.editor.files_count", len(files))
		}
		st := theme.CurrentStyle()
		applyChatWidth(ui.Column(c).Key("diff-summary-chip").FillWidth(), chatMaxWidth()).Margin(0, 0, 4, 0).Radius(8).
			Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Clip().
			Transition(floatingPillTransition()).Children(func() {
			hdr := ui.Row(c).FillWidth().Height(26).Padding(0, 6, 0, 10).Gap(6).
				AlignItems(ui.Center).Cursor(ui.CursorPointer)
			hdrBg := ui.Transparent
			if hdr.Hovered() {
				hdrBg = theme.PillHover(u)
			}
			animHoverBg(hdr, "bg", hdrBg).OnClick(func() {
				p.diffSummaryOpen = !p.diffSummaryOpen
				if p.W != nil {
					p.W.changed()
				}
			}).Children(func() {
				ui.Icon(c, icons.GitBranch).Size(11, 11).TextColor(u.Accent).Shrink(0)
				ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
					TextColor(u.Text).SingleLine().Shrink(0)
				if addN > 0 {
					ui.Text(c, fmt.Sprintf("+%d", addN)).Font(fonts.Family).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
						TextColor(theme.DiffAddFg(u)).SingleLine().Shrink(0).
						ContentTransition(numericRollTransition())
				} else {
					ui.Box(c).Size(0, 0)
				}
				if delN > 0 {
					ui.Text(c, fmt.Sprintf("-%d", delN)).Font(fonts.Family).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
						TextColor(theme.DiffDelFg(u)).SingleLine().Shrink(0).
						ContentTransition(numericRollTransition())
				} else {
					ui.Box(c).Size(0, 0)
				}
				if len(files) > 0 {
					ui.Text(c, singleLinePreview(strings.Join(files, ", "), 64)).Font(fonts.Family).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).
						Grow(1).MinWidth(20).SingleLine().Ellipsis("…")
				} else {
					ui.Spacer(c)
				}
				gitTip := i18n.T("gotta.inspector.git")
				gitBtn := ui.Row(c).Size(22, 22).Radius(st.ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(gitTip).Label(gitTip)
				gBg := ui.Transparent
				if gitBtn.Hovered() {
					gBg = theme.PillHover(u)
				}
				animHoverBg(gitBtn, "bg", gBg).OnClick(func() {
					if p.W != nil {
						p.W.GitOpen()
					}
				}).Children(func() {
					ui.Icon(c, icons.PanelRight).Size(11, 11).TextColor(u.Accent)
				})
				animChevron(c, p.diffSummaryOpen, 10, u.TextMuted)
			})
			ui.Column(c).FillWidth().Children(func() {
				if !p.diffSummaryOpen {
					return
				}
				ui.Column(c).Key("diff-summary-body").FillWidth().Transition(collapsibleBodyTransition()).Children(func() {
					ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
					ui.Scroll(c).FillWidth().MaxHeight(220).Children(func() {
						ui.Column(c).FillWidth().Padding(6, 8).Background(theme.InputBg(u)).
							Selectable().SelectionColor(u.Accent.Alpha(0.32)).Children(func() {
							renderDiffLines(c, u, diffRaw, 6000)
						})
					})
				})
			})
		})
	})
}

func (p *AgentSessionPane) renderComposer(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot, brandCol ui.Color) {
	p.syncPickerPrompt(p.Prompt)
	ui.Column(c).FillWidth().Padding(4, 14, 6, 14).Background(theme.PaneCardBg(u)).
		AlignItems(ui.Center).Children(func() {
		// 1. Inline Slash Command Palette when prompt starts with "/" or $/@ mention picker
		// Wrapped in an always-mounted container so Enter/Exit popSheetTransition runs cleanly
		// without perturbing sibling positional IDs in the composer column.
		ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
			trimmed := strings.TrimSpace(p.Prompt)
			if strings.HasPrefix(trimmed, "/") && !strings.Contains(trimmed, " ") && !p.isPickerDismissed("slash", trimmed) {
				p.renderSlashPopup(c, u, snap, strings.TrimPrefix(trimmed, "/"))
			} else if _, dq, ok := dollarTokenAtEnd(p.Prompt); ok && !p.isPickerDismissed("dollar", "$"+dq) {
				p.renderMentionPopup(c, u, snap, dq)
			} else if _, aq, ok := atTokenAtEnd(p.Prompt); ok && !p.isPickerDismissed("at", "@"+aq) {
				p.renderAtPathPopup(c, u, aq)
			}
		})

		// 1c. Voice recording / transcription HUD pill
		p.renderVoiceHUD(c, u)

		// 1d. Immediate pending operation status pill
		p.renderPendingOpPill(c, u)

		// 1e. Live turn diff summary chip (when snap.DiffSummary is non-empty)
		p.renderDiffSummaryChip(c, u, snap)

		// 1b. Active thread goal pill (Codex thread/goal/*)
		ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
			if strings.TrimSpace(snap.Goal) == "" {
				return
			}
			applyChatWidth(ui.Row(c).Key("active-goal-pill").FillWidth(), chatMaxWidth()).Padding(0, 4, 4, 4).Gap(6).
				AlignItems(ui.Center).Transition(floatingPillTransition()).Children(func() {
				innerMax := chatMaxWidth()
				if innerMax > 20 {
					innerMax -= 20
				}
				applyChatWidth(ui.Row(c), innerMax).Padding(2, 8).Gap(6).Radius(6).
					Background(u.Accent.Alpha(0.1)).Border(1, u.Accent.Alpha(0.28)).
					AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.Sparkles).Size(11, 11).TextColor(u.Accent).Shrink(0)
					ui.Text(c, i18n.T("gotta.composer.goal_label")+":").
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(700).TextColor(u.Accent).SingleLine().Shrink(0)
					ui.Text(c, snap.Goal).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						TextColor(u.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					clr := ui.Row(c).Size(16, 16).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0).Tooltip(i18n.T("gotta.activity.dismiss"))
					cBg := ui.Transparent
					if clr.Hovered() {
						cBg = theme.PillHover(u)
					}
					animHoverBg(clr, "bg", cBg).OnClick(func() {
						if p.Sess != nil {
							go func() { _ = p.Sess.ClearGoal(context.Background()) }()
						}
					}).Children(func() {
						ui.Icon(c, icons.Close).Size(9, 9).TextColor(u.TextMuted)
					})
				})
			})
		})

		// 2. Inline Session Resume Picker (triggered by /resume)
		ui.Column(c).FillWidth().AlignItems(ui.Center).Children(func() {
			if p.showResumePicker {
				p.renderResumePicker(c, u, snap)
			}
		})

		// 2b. Queued prompts strip (or queue error notice)
		if len(snap.QueuedPrompts) > 0 || p.queueErr != "" {
			p.renderQueuedPromptsStrip(c, u, snap)
		} else {
			ui.Box(c).Size(0, 0)
		}

		// 2b2. Pending SharedState edits chip (AG-UI bidirectional sync)
		if len(snap.ClientStatePatch) > 0 {
			applyChatWidth(ui.Row(c).FillWidth(), chatMaxWidth()).Padding(2, 4).Gap(6).AlignItems(ui.Center).Children(func() {
				chip := ui.Row(c).Height(20).Padding(0, 8).Gap(5).Radius(5).
					Background(theme.BadgeTeal(u).Alpha(0.14)).Border(1, theme.BadgeTeal(u).Alpha(0.32)).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				chip.OnClick(func() {
					if p.W != nil {
						p.W.OpenStateDrawer()
					}
				}).Children(func() {
					ui.Box(c).Size(5, 5).Radius(3).Background(theme.BadgeTeal(u)).Shrink(0)
					ui.Text(c, i18n.T("gotta.state.pending_sync", len(snap.ClientStatePatch))).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).
						TextColor(theme.BadgeTeal(u)).SingleLine()
				})
				ui.Spacer(c)
				sn := ui.Row(c).Height(20).Padding(0, 7).Radius(5).Background(u.Accent).
					AlignItems(ui.Center).Cursor(ui.CursorPointer)
				sn.OnClick(func() { p.syncSharedStateNow() }).Children(func() {
					ui.Text(c, i18n.T("gotta.state.sync_now")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
						FontWeight(600).TextColor(u.AccentText).SingleLine()
				})
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		// 2c. Editing-queued-prompt indicator
		if p.queueEditingID != "" {
			stillQueued := false
			for _, qp := range snap.QueuedPrompts {
				if qp.ID == p.queueEditingID {
					stillQueued = true
					break
				}
			}
			if !stillQueued {
				p.queueEditingID = ""
			}
		}
		if p.queueEditingID != "" {
			applyChatWidth(ui.Row(c).FillWidth(), chatMaxWidth()).Padding(2, 8).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("gotta.agent.queue_edit")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					FontWeight(600).TextColor(u.Accent).SingleLine()
				ui.Spacer(c)
				cn := ui.Row(c).Height(18).Padding(0, 6).Radius(4).AlignItems(ui.Center).Cursor(ui.CursorPointer)
				if cn.Hovered() {
					cn = cn.Background(theme.PillHover(u))
				}
				cn.OnClick(func() {
					p.queueEditingID = ""
					p.Prompt = ""
					if p.W != nil {
						p.W.changed()
					}
				}).Children(func() {
					ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
				})
			})
		} else {
			ui.Box(c).Size(0, 0)
		}

		var mdlBtn ui.Element
		st := theme.CurrentStyle()
		cardBorder := theme.ComposerBorder(u)
		card := applyChatWidth(ui.Column(c).FillWidth(), chatMaxWidth()).Padding(5, 10, 5, 10).Gap(2)
		card = card.Radius(st.CardRadius).Background(theme.ComposerBg(u))
		if st.CardBorderWidth > 0 {
			card = card.Border(st.CardBorderWidth, cardBorder)
		}
		if a := cardShadowAlpha(u, st); a > 0 {
			card = card.Shadow(0, 2, 10, 0, ui.RGBA(0, 0, 0, a*0.75))
		}
		if dropped := card.DroppedFiles(); len(dropped) > 0 {
			p.attachLocalFiles(dropped)
		}
		card.Children(func() {
			// Attached images / @file chips (Orca-style preview strip)
			p.renderAttachmentsStrip(c, u)

			overlayOpen := p.showResumePicker || p.showModelPicker || p.lightboxImg != nil
			sug := p.activePromptSuggestion(snap)
			p.maybeFetchLLMSuggestion(snap)
			phText := i18n.T("gotta.proto.followup_hint")
			phCol := u.TextMuted.Alpha(0.75)
			if sug != "" {
				phText = sug
				phCol = u.TextMuted.Alpha(0.58)
			}
			inp := ui.TextArea(c, &p.Prompt).Bind(&p.composerHandle).
				ReadOnly(overlayOpen).
				Lines(1, 8).FillWidth().
				FontSize(fonts.Scale(fonts.SizeItem)).
				Placeholder(phText).
				PlaceholderColor(phCol).
				Background(ui.Transparent).Border(0, ui.Transparent).
				Padding(4, 2).
				OnChange(func() {
					p.syncPickerPrompt(p.Prompt)
					if p.historyIdx >= 0 && p.historyIdx < len(p.promptHistory) && p.Prompt != p.promptHistory[p.historyIdx] {
						p.historyIdx = -1
					}
				}).
				OnPaste(func(string) bool {
					return p.handleComposerPaste(c.Services())
				}).
				OnTextKey(func(k ui.TextKey) bool {
					if p.promptComposing {
						return false
					}
					if p.showResumePicker || p.showModelPicker || p.lightboxImg != nil {
						return p.handleOverlayTextKey(k, snap)
					}
					txt := k.Text()
					p.syncPickerPrompt(txt)
					trimmed := strings.TrimSpace(txt)
					if strings.HasPrefix(trimmed, "/") && !strings.Contains(trimmed, " ") && !p.isPickerDismissed("slash", trimmed) {
						hits := p.slashHits(snap, strings.TrimPrefix(trimmed, "/"))
						if len(hits) > 0 {
							switch k.Key {
							case ui.KeyDown:
								p.slashIdx = (p.slashIdx + 1) % len(hits)
								keepPopupRowInView(&p.slashScroll, p.slashIdx)
								if p.W != nil {
									p.W.changed()
								}
								return true
							case ui.KeyUp:
								p.slashIdx = (p.slashIdx - 1 + len(hits)) % len(hits)
								keepPopupRowInView(&p.slashScroll, p.slashIdx)
								if p.W != nil {
									p.W.changed()
								}
								return true
							case ui.KeyTab, ui.KeyEnter:
								idx := p.slashIdx
								if idx < 0 || idx >= len(hits) {
									idx = 0
								}
								p.Prompt = txt
								p.executeSlashCommand(hits[idx].Name)
								k.SetText(p.Prompt)
								return true
							case ui.KeyEscape:
								// Non-destructive Esc: dismiss popup without wiping typed slash text.
								p.Prompt = txt
								p.dismissPicker("slash", trimmed)
								p.slashIdx = 0
								p.slashScroll.Y = 0
								if p.W != nil {
									p.W.changed()
								}
								return true
							}
							return false
						}
					} else if startIdx, dq, ok := dollarTokenAtEnd(txt); ok && !p.isPickerDismissed("dollar", "$"+dq) {
						mHits := p.mentionHits(snap, dq)
						if len(mHits) > 0 {
							switch k.Key {
							case ui.KeyDown:
								p.mentionIdx = (p.mentionIdx + 1) % len(mHits)
								keepPopupRowInView(&p.mentionScroll, p.mentionIdx)
								if p.W != nil {
									p.W.changed()
								}
								return true
							case ui.KeyUp:
								p.mentionIdx = (p.mentionIdx - 1 + len(mHits)) % len(mHits)
								keepPopupRowInView(&p.mentionScroll, p.mentionIdx)
								if p.W != nil {
									p.W.changed()
								}
								return true
							case ui.KeyTab, ui.KeyEnter:
								idx := p.mentionIdx
								if idx < 0 || idx >= len(mHits) {
									idx = 0
								}
								p.Prompt = txt
								p.applyMention(startIdx, mHits[idx].Name)
								k.SetText(p.Prompt)
								return true
							case ui.KeyEscape:
								// Non-destructive Esc: dismiss popup without deleting typed $token.
								p.Prompt = txt
								p.dismissPicker("dollar", "$"+dq)
								p.mentionIdx = 0
								p.mentionScroll.Y = 0
								if p.W != nil {
									p.W.changed()
								}
								return true
							}
							return false
						}
					} else if startIdx, aq, ok := atTokenAtEnd(txt); ok && !p.isPickerDismissed("at", "@"+aq) {
						aHits := p.atPathHits(aq)
						if len(aHits) > 0 {
							switch k.Key {
							case ui.KeyDown:
								p.atIdx = (p.atIdx + 1) % len(aHits)
								keepPopupRowInView(&p.atScroll, p.atIdx)
								if p.W != nil {
									p.W.changed()
								}
								return true
							case ui.KeyUp:
								p.atIdx = (p.atIdx - 1 + len(aHits)) % len(aHits)
								keepPopupRowInView(&p.atScroll, p.atIdx)
								if p.W != nil {
									p.W.changed()
								}
								return true
							case ui.KeyTab, ui.KeyEnter:
								idx := p.atIdx
								if idx < 0 || idx >= len(aHits) {
									idx = 0
								}
								p.Prompt = txt
								p.applyAtPath(startIdx, aHits[idx])
								k.SetText(p.Prompt)
								return true
							case ui.KeyEscape:
								// Non-destructive Esc: dismiss popup without deleting typed @token.
								p.Prompt = txt
								p.dismissPicker("at", "@"+aq)
								p.atIdx = 0
								p.atScroll.Y = 0
								if p.W != nil {
									p.W.changed()
								}
								return true
							}
							return false
						}
					}
					if strings.TrimSpace(txt) == "" && sug != "" {
						switch k.Key {
						case ui.KeyTab:
							p.Prompt = sug
							p.wantCaretEnd = true
							k.SetText(sug)
							if p.W != nil {
								p.W.changed()
							}
							return true
						case ui.KeyEscape:
							p.suggestDismissedKey = p.currentSuggestTurnKey(snap)
							if p.W != nil {
								p.W.changed()
							}
							return true
						}
					}
					switch k.Key {
					case ui.KeyEnter:
						// Shift+Enter inserts a newline inside the multi-line composer.
						if k.Mods&ui.Shift != 0 {
							return false
						}
						// Ctrl+Enter (or Super+Enter) forces Steer when supported.
						if k.Mods&(ui.Ctrl|ui.Super) != 0 {
							p.Prompt = txt
							p.submitPromptWithSteer(true)
							k.SetText(p.Prompt)
							return true
						}
						// Empty-composer single-key Enter approves non-destructive pending approval.
						if strings.TrimSpace(txt) == "" && len(p.attachments) == 0 &&
							snap.PendingApproval != nil && !snap.PendingApproval.Resolved &&
							len(snap.PendingApproval.Questions) == 0 && !p.hasActivePopup() {
							ap := *snap.PendingApproval
							if !isApprovalEntryDestructive(&ap) {
								optID, lbl := resolveAllowOnceOption(ap)
								p.respondApproval(ap.ApprovalID, optID, lbl, true)
								return true
							}
						}
						// Plain Enter submits prompt or runs slash command.
						p.Prompt = txt
						p.submitOrRunCommand()
						k.SetText(p.Prompt)
						return true
					case ui.KeyUp:
						if p.historyIdx >= 0 || !strings.Contains(txt, "\n") {
							p.Prompt = txt
							p.historyPrev()
							k.SetText(p.Prompt)
							return true
						}
					case ui.KeyDown:
						if p.historyIdx >= 0 {
							p.Prompt = txt
							p.historyNext()
							k.SetText(p.Prompt)
							return true
						}
					}
					return false
				})
			p.promptFocused = inp.Focused()
			p.promptComposing = inp.Composing()
			if p.wantCaretEnd {
				n := utf8.RuneCountInString(p.Prompt)
				inp.SetTextSelection(n, n)
				p.wantCaretEnd = false
			}
			if p.wantFocus {
				inp.Focus()
				p.wantFocus = false
			}

			// Whisper-quiet Delta x Kettu ghost control bar + circular primary action
			ui.Row(c).FillWidth().Height(28).Gap(4).AlignItems(ui.Center).Children(func() {
				// 1. [+] Unified ghost menu: Attach/Upload @file / Commands (/) / Resume / CLI split
				attBtn := ui.Row(c).Size(24, 24).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer).Shrink(0).
					Label(i18n.T("gotta.composer.attach")).Tooltip(i18n.T("gotta.composer.attach"))
				attBg := ui.Transparent
				if attBtn.Hovered() {
					attBg = theme.PillHover(u)
				}
				attBtn = animHoverBg(attBtn, "bg", attBg)
				attBtn.PopoverMenuButton(func(m *ui.Menu) {
					pickLbl := i18n.T("gotta.composer.pick_file")
					if p.TargetID != "" && p.TargetID != "local" {
						pickLbl = i18n.T("gotta.composer.pick_file_remote")
					}
					if m.Item(pickLbl).Chosen() {
						p.pickAttachFile()
					}
					m.Separator()
					if p.TargetID == "" || p.TargetID == "local" {
						p.refreshDirEntries()
						for _, name := range p.dirEntries {
							if m.Item("@" + name).Chosen() {
								p.attachLocalFiles([]string{name})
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
							if desc := singleLinePreview(cmd.Description, 44); desc != "" {
								lbl += "  ·  " + desc
							}
							if sm.Item(lbl).Chosen() {
								p.executeSlashCommand(cmd.Name)
							}
						}
					})
					if len(snap.AvailableMentions) > 0 {
						m.Submenu(i18n.T("gotta.composer.mentions"), func(sm *ui.Menu) {
							for _, mt := range snap.AvailableMentions {
								mt := mt
								lbl := "$" + mt.Name
								if mt.Kind != "" {
									lbl += " [" + mt.Kind + "]"
								}
								if desc := singleLinePreview(mt.Description, 44); desc != "" {
									lbl += "  ·  " + desc
								}
								if sm.Item(lbl).Chosen() {
									if p.Prompt != "" && !strings.HasSuffix(p.Prompt, " ") {
										p.Prompt += " "
									}
									p.Prompt += "$" + mt.Name + " "
									p.wantFocus = true
									p.wantCaretEnd = true
									if p.W != nil {
										p.W.changed()
									}
								}
							}
						})
					}
					m.Submenu(i18n.T("gotta.composer.resume"), func(sm *ui.Menu) {
						if sm.Item(i18n.T("gotta.composer.continue_latest")).Chosen() {
							p.resumeWith("", true)
						}
						sm.Separator()
						saved := p.mergedResumableSessions(snap, false)
						allSaved := p.mergedResumableSessions(snap, true)
						if len(saved) == 0 {
							emptyKey := "gotta.composer.no_sessions_dir"
							if p.remoteFetching {
								emptyKey = "gotta.composer.loading_sessions"
							}
							sm.Item(i18n.T(emptyKey)).Disabled(true)
						} else {
							for _, ss := range saved {
								ss := ss
								lbl := formatSavedSessionLabel(ss, false)
								if sm.Item(lbl).Checked(snap.SessionID == ss.SessionID).Chosen() {
									p.resumeWith(ss.ResumeToken(), false)
								}
							}
						}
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
				resBtn := ui.Row(c).Size(24, 24).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Label(i18n.T("gotta.composer.resume")).Tooltip(i18n.T("gotta.composer.resume"))
				resBg := ui.Transparent
				if resBtn.Hovered() {
					resBg = theme.PillHover(u)
				}
				resBtn = animHoverBg(resBtn, "bg", resBg)
				resBtn.PopoverMenuButton(func(m *ui.Menu) {
					p.refreshRemoteSessions()
					if m.Item(i18n.T("gotta.composer.continue_latest")).Chosen() {
						p.resumeWith("", true)
					}
					m.Separator()
					saved := p.mergedResumableSessions(snap, false)
					allSaved := p.mergedResumableSessions(snap, true)
					if len(saved) == 0 {
						emptyKey := "gotta.composer.no_sessions_dir"
						if p.remoteFetching {
							emptyKey = "gotta.composer.loading_sessions"
						}
						m.Item(i18n.T(emptyKey)).Disabled(true)
					} else {
						for _, ss := range saved {
							ss := ss
							if m.Item(formatSavedSessionLabel(ss, false)).Checked(snap.SessionID == ss.SessionID).Chosen() {
								p.resumeWith(ss.ResumeToken(), false)
							}
						}
					}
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

				// 4. Unified 2-Column Agent + Live Model + Thinking Dot-Slider Popover Trigger
				compW := p.composerHandle.Bounds(c).W
				compactBar := compW > 0 && compW < 480
				mdlName := shortModelLabel(snap.Usage.Model, snap.AvailableModels)
				if mdlName == "" && len(snap.AvailableModels) > 0 {
					mdlName = snap.AvailableModels[0].DisplayName()
				}
				if mdlName == "" {
					mdlName = p.agentDisplayName()
				}
				thinkOpts := thinkingOptionsFor(snap)
				mdlMinW := float32(100)
				if compactBar {
					mdlMinW = 56
				}
				mdlBtn = ui.Row(c).Height(24).Padding(0, 6).Gap(4).Radius(theme.CurrentStyle().ControlRadius).
					AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(1).MinWidth(mdlMinW).
					Label(i18n.T("gotta.composer.model"))
				mdlBg := ui.Transparent
				if p.showModelPicker {
					mdlBg = theme.PillActive(u)
				} else if mdlBtn.Hovered() {
					mdlBg = theme.PillHover(u)
				}
				mdlBtn = animHoverBg(mdlBtn, "bg", mdlBg)
				mdlBtn.OnClick(func() {
					if p.showModelPicker {
						p.showModelPicker = false
						p.wantFocus = true
					} else {
						p.openModelPicker(snap)
					}
					if p.W != nil {
						p.W.changed()
					}
				}).Children(func() {
					ui.Icon(c, icons.ForAgent(p.AgentID)).Size(12, 12).TextColor(brandCol).Shrink(0)
					ui.Text(c, mdlName).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(500).
						TextColor(u.Text).SingleLine().Ellipsis("…").
						ContentTransition(contentFadeTransition())
					animFlipChevron(c, p.showModelPicker, 10, u.TextMuted)
				})

				// 4a. Directly clickable inline Reasoning Effort chip
				if len(thinkOpts) > 0 {
					curThink := snap.ThinkingLevel
					thinkDisp := thinkingLevelDisplay(curThink)
					thinkTip := i18n.T("gotta.composer.thinking") + " (" + thinkDisp + ")"
					thBtn := ui.Row(c).Height(22).Padding(0, 5).Gap(3).Radius(theme.CurrentStyle().ControlRadius).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
						Tooltip(thinkTip).Label(thinkTip)
					thBg := ui.Transparent
					if thBtn.Hovered() {
						thBg = theme.PillHover(u)
					}
					thBtn = animHoverBg(thBtn, "bg", thBg)
					thBtn.PopoverMenuButton(func(m *ui.Menu) {
						for _, lv := range thinkOpts {
							lv := lv
							if m.Item(thinkingLevelDisplay(lv)).Checked(strings.EqualFold(curThink, lv)).Chosen() && p.Sess != nil {
								sess := p.Sess
								p.runSessionOp("thinking", i18n.T("gotta.op.switching_thinking", thinkingLevelDisplay(lv)), func() error {
									return sess.SetThinking(context.Background(), lv)
								})
							}
						}
					}).Children(func() {
						ui.Icon(c, icons.Brain).Size(11, 11).TextColor(u.TextMuted).Shrink(0)
						if !compactBar && curThink != "" &&
							!strings.EqualFold(curThink, "default") &&
							!strings.EqualFold(curThink, "auto") {
							ui.Text(c, "· "+thinkDisp).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								TextColor(u.TextMuted.Alpha(0.85)).SingleLine().Shrink(0).
								ContentTransition(contentFadeTransition())
						} else {
							ui.Box(c).Size(0, 0)
						}
					})
				} else {
					ui.Box(c).Size(0, 0)
				}

				// 4b. Circular Context Occupancy Ring + Prompt Cache Expiry Ring
				p.renderContextRing(c, u, snap)
				p.renderCacheExpiryRing(c, u, snap)

				ui.Spacer(c)

				caps := snap.EffectiveCapabilities()
				unifiedPerm := caps.Permission == agentproto.PermissionUnifiedMode && len(snap.AvailableModes) > 0
				hasSepPerm := caps.Permission == agentproto.PermissionToggle || (caps.Permission == agentproto.PermissionUnifiedMode && len(snap.AvailableModes) == 0)

				if compactBar && (caps.FastMode || len(snap.AvailableModes) > 0 || hasSepPerm) {
					// Narrow pane (<480px): fold secondary toggles into a single ⋯ menu so Send/Stop never clip.
					ui.Box(c).Size(0, 0)
					ui.Box(c).Size(0, 0)
					moreBtn := ui.Row(c).Size(24, 24).Radius(theme.CurrentStyle().ControlRadius).
						Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
						Tooltip(i18n.T("gotta.composer.mode")).Label(i18n.T("gotta.composer.mode"))
					if moreBtn.Hovered() {
						moreBtn = moreBtn.Background(theme.PillHover(u))
					}
					moreBtn.PopoverMenuButton(func(m *ui.Menu) {
						if caps.FastMode {
							if m.Item(i18n.T("gotta.composer.fast_mode")).Checked(snap.FastMode).Chosen() && p.Sess != nil {
								next := !snap.FastMode
								sess := p.Sess
								p.runSessionOp("fast", i18n.T("gotta.op.switching_fast"), func() error {
									return sess.SetFastMode(context.Background(), next)
								})
							}
						}
						if len(snap.AvailableModes) > 0 {
							m.Submenu(i18n.T("gotta.composer.mode"), func(sm *ui.Menu) {
								for _, md := range snap.AvailableModes {
									md := md
									mdName, _ := localizedModeDisplay(p.AgentID, md)
									if sm.Item(mdName).Checked(strings.EqualFold(snap.Mode, md.ID)).Chosen() && p.Sess != nil {
										sess := p.Sess
										mdID := md.ID
										p.runSessionOp("mode", i18n.T("gotta.op.switching_mode", mdName), func() error {
											return sess.SetMode(context.Background(), mdID)
										})
									}
								}
							})
						}
						if hasSepPerm {
							if m.Item(i18n.T("gotta.composer.yolo_short")).Checked(snap.Yolo).Chosen() && p.Sess != nil {
								p.Sess.SetYolo(!snap.Yolo)
							}
						}
					}).Children(func() {
						ui.Icon(c, icons.More).Size(12, 12).TextColor(u.TextMuted)
					})
				} else {
					// 5a. Fast Speed Tier Ghost Toggle (driven by Capabilities.FastMode)
					if caps.FastMode {
						fastFg := u.TextMuted
						fastBtn := ui.Row(c).Height(24).Padding(0, 6).Gap(3).Radius(theme.CurrentStyle().ControlRadius).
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
								sess := p.Sess
								p.runSessionOp("fast", i18n.T("gotta.op.switching_fast"), func() error {
									return sess.SetFastMode(context.Background(), next)
								})
							}
						}).Children(func() {
							ui.Icon(c, icons.ChevEnd).Size(10, 10).TextColor(fastFg).Shrink(0)
							ui.Text(c, i18n.T("gotta.composer.fast_mode")).FontSize(fonts.Scale(fonts.SizeBadge)).
								FontWeight(600).TextColor(fastFg).SingleLine()
						})
					} else {
						ui.Box(c).Size(0, 0)
					}

					// 5b + 6. Capability-mapped Mode & Permission Controls
					if len(snap.AvailableModes) > 0 {
						mdLbl := localizedModeLabel(p.AgentID, snap.Mode, snap.AvailableModes)
						if mdLbl == "" {
							mdLbl = i18n.T("gotta.composer.mode")
						}
						mdFg := u.TextMuted
						mdBtn := ui.Row(c).Height(24).Padding(0, 6).Gap(4).Radius(theme.CurrentStyle().ControlRadius).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						isYoloMode := unifiedPerm && (snap.Yolo || isPermModeYolo(snap.Mode))
						if isYoloMode {
							mdFg = theme.StatusBlocked(u)
							mdBtn = mdBtn.Background(mdFg.Alpha(0.14))
						} else if mdBtn.Hovered() {
							mdBtn = mdBtn.Background(theme.PillHover(u))
							if unifiedPerm {
								mdFg = u.Text
							}
						}
						mdBtn.PopoverMenuButton(func(m *ui.Menu) {
							for _, md := range snap.AvailableModes {
								md := md
								mdName, mdDesc := localizedModeDisplay(p.AgentID, md)
								lbl := mdName
								if desc := singleLinePreview(mdDesc, 72); desc != "" {
									lbl += "  ·  " + desc
								}
								if m.Item(lbl).Checked(strings.EqualFold(snap.Mode, md.ID)).Chosen() && p.Sess != nil {
									sess := p.Sess
									mdID := md.ID
									p.runSessionOp("mode", i18n.T("gotta.op.switching_mode", mdName), func() error {
										return sess.SetMode(context.Background(), mdID)
									})
								}
							}
						}).Children(func() {
							if unifiedPerm {
								ui.Icon(c, icons.Lock).Size(11, 11).TextColor(mdFg).Shrink(0)
								ui.Text(c, mdLbl).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(mdFg).SingleLine()
							} else {
								ui.Text(c, mdLbl).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(mdFg).SingleLine()
							}
							ui.Icon(c, icons.ChevDown).Size(9, 9).TextColor(mdFg.Alpha(0.75)).Shrink(0)
						})
					} else {
						ui.Box(c).Size(0, 0)
					}

					// 6. Separate Permission Ask / YOLO ghost toggle when driver exposes
					// independent permission approval (PermissionToggle, or unified without modes).
					if hasSepPerm {
						permFg := u.TextMuted
						permLbl := i18n.T("gotta.composer.ask_short")
						permBtn := ui.Row(c).Height(24).Padding(0, 6).Gap(4).Radius(theme.CurrentStyle().ControlRadius).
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
					} else {
						ui.Box(c).Size(0, 0)
					}
				}

				// 7. Voice input toggle + Circular primary Send / Stop buttons (shortcuts live in tooltips)
				p.renderVoiceComposerButton(c, u)
				p.renderCircularActionButtons(c, u, snap)
			})
		})

		// Floating 2-column Agent + Model + Thinking Popover anchored above mdlBtn
		p.renderModelPickerPopover(c, u, snap, mdlBtn, brandCol)
	})
}

func (p *AgentSessionPane) hasUploadingAttachments() bool {
	for _, att := range p.attachments {
		if att.uploading {
			return true
		}
	}
	return false
}

func (p *AgentSessionPane) renderQueuedPromptsStrip(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot) {
	caps := snap.EffectiveCapabilities()
	queueFull := len(snap.QueuedPrompts) >= agentproto.MaxQueuedPrompts
	applyChatWidth(ui.Column(c).FillWidth(), chatMaxWidth()).Margin(0, 0, 4, 0).Padding(6, 10).Gap(4).Radius(8).
		Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).Children(func() {
		if p.queueErr != "" || queueFull {
			errMsg := p.queueErr
			if errMsg == "" {
				errMsg = i18n.T("gotta.agent.queue_full")
			}
			errCol := theme.StatusError(u)
			ui.Row(c).FillWidth().Padding(4, 8).Gap(6).Radius(5).
				Background(errCol.Alpha(0.10)).Border(1, errCol.Alpha(0.40)).
				AlignItems(ui.Center).Clip().Children(func() {
				ui.Text(c, errMsg).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(errCol).Grow(1).MinWidth(0).Wrap()
				if p.queueErr != "" {
					cls := ui.Row(c).Size(16, 16).Radius(4).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0)
					cls.OnClick(func() {
						p.queueErr = ""
						if p.W != nil {
							p.W.changed()
						}
					}).Children(func() {
						ui.Icon(c, icons.Close).Size(9, 9).TextColor(errCol)
					})
				}
			})
		} else {
			ui.Box(c).Size(0, 0)
		}
		if len(snap.QueuedPrompts) == 0 {
			return
		}
		ui.Row(c).FillWidth().Height(22).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("gotta.proto.queued_count", len(snap.QueuedPrompts))).
				FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).TextColor(u.TextMuted).SingleLine()
			if snap.QueuePaused {
				ui.Row(c).Padding(0, 5).Radius(4).Background(theme.StatusBlocked(u).Alpha(0.14)).Shrink(0).Children(func() {
					ui.Text(c, "Paused").FontSize(fonts.Scale(fonts.SizeBadge - 2)).FontWeight(600).
						TextColor(theme.StatusBlocked(u)).SingleLine()
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			if caps.Steer {
				ui.Text(c, i18n.T("gotta.agent.steer_hint")).
					FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted.Alpha(0.7)).
					SingleLine().Ellipsis("…")
			} else {
				ui.Box(c).Size(0, 0)
			}
			ui.Spacer(c)
			// Drain queue icon button when queue is paused after Stop/Cancel
			if snap.QueuePaused {
				drainLbl := "Drain queue"
				drBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip("Send next / Drain queue").Label(drainLbl)
				if drBtn.Hovered() {
					drBtn = drBtn.Background(u.Accent.Alpha(0.18))
				}
				drBtn.OnClick(func() {
					if p.Sess == nil {
						return
					}
					sess := p.Sess
					w := p.W
					go func() {
						if err := sess.DrainQueue(); err != nil && w != nil {
							w.post(func() {
								p.setQueueOrSendErr(err)
								w.say(err.Error())
								w.changed()
							})
						}
					}()
				}).Children(func() {
					ui.Icon(c, icons.ChevEnd).Size(12, 12).TextColor(u.Accent)
				})
			} else {
				ui.Box(c).Size(0, 0)
			}
			clrLbl := i18n.T("gotta.proto.clear_queue")
			clr := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
				Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
				Tooltip(clrLbl).Label(clrLbl)
			clrCol := u.TextMuted
			if clr.Hovered() {
				clr = clr.Background(theme.PillHover(u))
				clrCol = theme.StatusError(u)
			}
			clr.OnClick(func() {
				if p.Sess != nil {
					p.Sess.ClearQueue()
					p.queueErr = ""
					p.queueEditingID = ""
				}
			}).Children(func() {
				ui.Icon(c, icons.Trash).Size(11, 11).TextColor(clrCol)
			})
		})
		for qIdx, qp := range snap.QueuedPrompts {
			qIdx, qp := qIdx, qp
			preview := singleLinePreview(qp.Text, 96)
			if preview == "" && len(qp.Images) > 0 {
				preview = i18n.T("gotta.composer.pasted_image")
			}
			ui.Row(c).Key("qp:"+qp.ID).FillWidth().Height(26).Padding(0, 4, 0, 8).Gap(2).Radius(5).
				Background(u.Text.Alpha(0.04)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, preview).FontSize(fonts.Scale(fonts.SizeBadge)).TextColor(u.Text.Alpha(0.88)).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(60)

				// Move Up ghost icon
				upBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
					Tooltip("Move up").Label("Move up")
				upCol := u.TextMuted.Alpha(0.35)
				if qIdx > 0 {
					upCol = u.TextMuted
					upBtn = upBtn.Cursor(ui.CursorPointer)
					if upBtn.Hovered() {
						upBtn = upBtn.Background(theme.PillHover(u))
						upCol = u.Text
					}
				}
				upBtn.OnClick(func() {
					if qIdx > 0 && p.Sess != nil {
						p.Sess.MoveQueuedPrompt(qp.ID, -1)
					}
				}).Children(func() {
					ui.Icon(c, icons.ArrowUp).Size(11, 11).TextColor(upCol)
				})

				// Move Down ghost icon
				dnBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
					Tooltip("Move down").Label("Move down")
				dnCol := u.TextMuted.Alpha(0.35)
				if qIdx < len(snap.QueuedPrompts)-1 {
					dnCol = u.TextMuted
					dnBtn = dnBtn.Cursor(ui.CursorPointer)
					if dnBtn.Hovered() {
						dnBtn = dnBtn.Background(theme.PillHover(u))
						dnCol = u.Text
					}
				}
				dnBtn.OnClick(func() {
					if qIdx < len(snap.QueuedPrompts)-1 && p.Sess != nil {
						p.Sess.MoveQueuedPrompt(qp.ID, 1)
					}
				}).Children(func() {
					ui.Icon(c, icons.JumpDown).Size(11, 11).TextColor(dnCol)
				})

				// Edit queued prompt ghost icon
				edLbl := i18n.T("gotta.agent.queue_edit")
				edBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(edLbl).Label(edLbl)
				edCol := u.TextMuted
				if edBtn.Hovered() {
					edBtn = edBtn.Background(theme.PillHover(u))
					edCol = u.Text
				}
				edBtn.OnClick(func() {
					p.queueEditingID = qp.ID
					p.Prompt = qp.Text
					p.wantFocus = true
					if p.W != nil {
						p.W.changed()
					}
				}).Children(func() {
					ui.Icon(c, icons.File).Size(11, 11).TextColor(edCol)
				})

				// Steer Now ghost icon
				stLbl := i18n.T("gotta.agent.queue_steer_now")
				stBtn := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(stLbl).Label(stLbl)
				if stBtn.Hovered() {
					stBtn = stBtn.Background(u.Accent.Alpha(0.18))
				}
				stBtn.OnClick(func() {
					if p.Sess == nil {
						return
					}
					sess := p.Sess
					w := p.W
					go func() {
						if err := sess.SteerQueuedPrompt(qp.ID); err != nil && w != nil {
							w.post(func() {
								if agentproto.IsQueuedPromptNotFound(err) {
									if p.queueErr != "" && agentproto.IsQueuedPromptNotFound(errors.New(p.queueErr)) {
										p.queueErr = ""
									}
									w.changed()
									return
								}
								p.setQueueOrSendErr(err)
								w.say(err.Error())
								w.changed()
							})
						}
					}()
				}).Children(func() {
					ui.Icon(c, icons.ChevEnd).Size(11, 11).TextColor(u.Accent)
				})

				// Remove ghost icon
				rmLbl := i18n.T("gotta.activity.dismiss")
				rm := ui.Row(c).Size(22, 22).Radius(theme.CurrentStyle().ControlRadius).
					Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
					Tooltip(rmLbl).Label(rmLbl)
				if rm.Hovered() {
					rm = rm.Background(theme.PillHover(u))
				}
				rm.OnClick(func() {
					if p.Sess != nil {
						p.Sess.RemoveQueuedPrompt(qp.ID)
						if p.queueEditingID == qp.ID {
							p.queueEditingID = ""
						}
						if p.Sess.Meta().QueuedPromptCount < agentproto.MaxQueuedPrompts {
							p.queueErr = ""
						}
					}
				}).Children(func() {
					ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
				})
			})
		}
	})
}

func (p *AgentSessionPane) renderCircularActionButtons(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot) {
	isRunning := snap.State == agentproto.StateWorking || snap.State == agentproto.StateBlocked || snap.State == agentproto.StateStarting
	hasPrompt := strings.TrimSpace(p.Prompt) != "" || len(p.attachments) > 0
	sendDisabled := p.Sess == nil || p.Sess.Exited()
	sendTip := i18n.T("gotta.proto.send") + " (Enter)"
	if isRunning {
		if strings.EqualFold(settings.Current().Values().AgentWorkingSendMode, "steer") && snap.EffectiveCapabilities().Steer {
			sendTip = i18n.T("gotta.proto.steer_send") + " (Enter)"
		} else {
			sendTip = i18n.T("gotta.proto.queue_send") + " (Enter)"
			if snap.EffectiveCapabilities().Steer {
				sendTip += " · " + i18n.T("gotta.agent.steer_hint")
			}
		}
	}

	drawSendBtn := func(active bool) {
		bg := u.Text.Alpha(0.09)
		fg := u.TextMuted.Alpha(0.45)
		cur := ui.CursorDefault
		if active {
			bg = u.Text
			fg = theme.ComposerBg(u)
			cur = ui.CursorPointer
		}
		btn := ui.Row(c).Size(28, 28).Radius(14).
			Justify(ui.Center).AlignItems(ui.Center).Cursor(cur).Shrink(0).
			Label(i18n.T("gotta.proto.send")).Tooltip(sendTip)
		if active && btn.Hovered() {
			bg = u.Text.Alpha(0.86)
		}
		btn = animPressScale(animHoverBg(btn, "bg", bg), "sc", active)
		btn.OnClick(func() {
			if active {
				p.submitOrRunCommand()
			}
		}).Children(func() {
			ui.Icon(c, icons.ArrowUp).Size(14, 14).TextColor(fg).Shrink(0)
		})
	}

	drawStopBtn := func() {
		stopBg := u.Text.Alpha(0.11)
		stopBd := u.Text.Alpha(0.08)
		btn := ui.Row(c).Size(28, 28).Radius(14).
			Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
			Label(i18n.T("gotta.proto.stop")).Tooltip(i18n.T("gotta.proto.stop"))
		if btn.Hovered() {
			stopBg = theme.StatusError(u).Alpha(0.20)
			stopBd = theme.StatusError(u).Alpha(0.35)
		}
		btn = animPressScale(animHoverBg(btn, "bg", stopBg).Border(1, btn.AnimateColor("bd", stopBd, animHover)), "sc", true)
		btn.OnClick(func() {
			p.StopSession()
		}).Children(func() {
			if p.pendingOp == "stop" {
				ui.Spinner(c).Size(12, 12).TextColor(theme.StatusError(u))
			} else {
				ui.Box(c).Size(10, 10).Radius(2.5).Background(theme.StatusError(u))
			}
		})
	}

	if isRunning && hasPrompt {
		// Working with queued/new input -> Circular Send + Circular Stop side by side
		drawSendBtn(!sendDisabled)
		drawStopBtn()
		return
	}
	// Slot 1 spacer keeps child count identical across all states.
	ui.Box(c).Size(0, 0)
	if isRunning && !hasPrompt {
		drawStopBtn()
	} else {
		drawSendBtn(!sendDisabled && hasPrompt)
	}
}

func (p *AgentSessionPane) renderContextRing(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot) {
	usedCtx, winCtx, pctCtx := snap.EffectiveContextUsage()
	if winCtx <= 0 && pctCtx <= 0 {
		ui.Box(c).Size(0, 0)
		return
	}
	ringCol := u.Accent
	txtCol := u.TextMuted
	if pctCtx >= 85 {
		ringCol = theme.StatusError(u)
		txtCol = ringCol
	} else if pctCtx >= 60 {
		ringCol = theme.StatusBlocked(u)
		txtCol = ringCol
	} else if pctCtx == 0 {
		ringCol = u.TextMuted.Alpha(0.5)
	}
	tip := fmt.Sprintf("%s: %d%%", i18n.T("gotta.composer.ctx_usage"), pctCtx)
	if winCtx > 0 {
		tip = i18n.T("gotta.composer.ctx_window_fmt", formatTokens(usedCtx), formatTokens(winCtx), pctCtx)
	}
	if snap.CompactionCount > 0 {
		tip += fmt.Sprintf(" · Compacted %d×", snap.CompactionCount)
	}
	btn := ui.Row(c).Height(22).Padding(0, 6, 0, 4).Gap(4).Radius(11).
		AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Tooltip(tip)
	btnBg := ui.Transparent
	if btn.Hovered() {
		btnBg = theme.PillHover(u)
	}
	btn = animHoverBg(btn, "bg", btnBg)
	animPct := btn.AnimateTo("ctxpct", float32(pctCtx), animPop)
	animRingCol := btn.AnimateColor("ctxcol", ringCol, animPop)
	btn.PopoverMenuButton(func(m *ui.Menu) {
		if winCtx > 0 {
			m.Item(i18n.T("gotta.composer.ctx_window_fmt", formatTokens(usedCtx), formatTokens(winCtx), pctCtx)).Disabled(true)
		} else {
			m.Item(fmt.Sprintf("%s: %d%%", i18n.T("gotta.composer.ctx_usage"), pctCtx)).Disabled(true)
		}
		if snap.CompactionCount > 0 {
			cmpTxt := fmt.Sprintf("Compacted: %d×", snap.CompactionCount)
			if !snap.LastCompactedAt.IsZero() {
				cmpTxt += " (" + snap.LastCompactedAt.Format("15:04") + ")"
			}
			m.Item(cmpTxt).Disabled(true)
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
			sess := p.Sess
			p.runSessionOp("compact", i18n.T("gotta.proto.compacting_active"), func() error {
				return sess.Compact(context.Background())
			})
		}
		if m.Item(i18n.T("gotta.composer.cmd_clear")).Chosen() && p.Sess != nil {
			sess := p.Sess
			p.runSessionOp("clear", i18n.T("gotta.proto.clearing_active"), func() error {
				return sess.Clear(context.Background())
			})
		}
	}).Children(func() {
		ui.Box(c).Size(15, 15).Draw(func(pt *ui.Painter, r ui.Rect) {
			ring := ui.Rect{X: r.X + 1.5, Y: r.Y + 1.5, W: r.W - 3, H: r.H - 3}
			pt.Stroke(ring, u.Text.Alpha(0.18), ring.W/2, 1.8)
			if animPct > 0.5 {
				const segs = 24
				cx := r.X + r.W/2
				cy := r.Y + r.H/2
				rad := (r.W - 3) / 2
				sweep := 2 * math.Pi * float64(animPct) / 100
				nPts := int(math.Ceil(float64(segs) * float64(animPct) / 100))
				if nPts < 2 {
					nPts = 2
				}
				pts := make([][2]float32, nPts+1)
				for i := 0; i <= nPts; i++ {
					ang := -math.Pi/2 + sweep*float64(i)/float64(nPts)
					pts[i] = [2]float32{
						cx + rad*float32(math.Cos(ang)),
						cy + rad*float32(math.Sin(ang)),
					}
				}
				pt.StrokePolyline(pts, 2.0, animRingCol)
			}
		})
		ui.Text(c, fmt.Sprintf("%d%%", pctCtx)).Font(fonts.Family).
			FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(600).TextColor(txtCol).SingleLine().
			ContentTransition(numericRollTransition())
	})
}

func promptCacheRemaining(snap agentproto.Snapshot, now time.Time) (rem time.Duration, frac float64, ok bool) {
	if snap.LastCacheWriteAt.IsZero() || snap.CacheTTLSeconds <= 0 {
		return 0, 0, false
	}
	ttlSec := snap.CacheTTLSeconds
	ttl := time.Duration(ttlSec) * time.Second
	rem = ttl - now.Sub(snap.LastCacheWriteAt)
	if rem < 0 {
		rem = 0
	}
	frac = float64(rem) / float64(ttl)
	if frac > 1 {
		frac = 1
	} else if frac < 0 {
		frac = 0
	}
	return rem, frac, true
}

func formatCacheRemainingLabel(rem time.Duration) string {
	if rem <= 0 {
		return "Prompt cache expired"
	}
	sec := int(rem.Seconds())
	m := sec / 60
	s := sec % 60
	return fmt.Sprintf("Prompt cache: %dm %ds", m, s)
}

func (p *AgentSessionPane) renderCacheExpiryRing(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot) {
	rem, frac, ok := promptCacheRemaining(snap, time.Now())
	if !ok {
		ui.Box(c).Size(0, 0)
		return
	}
	ringCol := u.TextMuted.Alpha(0.45)
	if frac > 0.35 {
		ringCol = theme.StatusDone(u)
	} else if frac > 0 {
		ringCol = theme.StatusBlocked(u)
	}
	tip := formatCacheRemainingLabel(rem)
	ui.Row(c).Size(20, 20).Radius(10).Justify(ui.Center).AlignItems(ui.Center).
		Shrink(0).Tooltip(tip).Label(tip).Children(func() {
		ui.Box(c).Size(12, 12).Draw(func(pt *ui.Painter, r ui.Rect) {
			ring := ui.Rect{X: r.X + 1.2, Y: r.Y + 1.2, W: r.W - 2.4, H: r.H - 2.4}
			pt.Stroke(ring, u.Text.Alpha(0.16), ring.W/2, 1.6)
			if frac > 0 {
				const segs = 20
				cx := r.X + r.W/2
				cy := r.Y + r.H/2
				rad := (r.W - 2.4) / 2
				sweep := 2 * math.Pi * frac
				nPts := int(math.Ceil(float64(segs) * frac))
				if nPts < 2 {
					nPts = 2
				}
				pts := make([][2]float32, nPts+1)
				for i := 0; i <= nPts; i++ {
					ang := -math.Pi/2 + sweep*float64(i)/float64(nPts)
					pts[i] = [2]float32{
						cx + rad*float32(math.Cos(ang)),
						cy + rad*float32(math.Sin(ang)),
					}
				}
				pt.StrokePolyline(pts, 1.8, ringCol)
			}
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

	applyChatWidth(ui.Column(c).Key("resume-picker").FillWidth(), chatMaxWidth()).Margin(0, 0, 6, 0).Padding(8, 10).Gap(5).Radius(10).
		Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
		Transition(popSheetTransition()).Children(func() {
		// Header row: [History] Title + [Current folder | All folders] toggle + [X]
		ui.Row(c).FillWidth().Height(24).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icons.History).Size(12, 12).TextColor(u.Accent)
			ui.Text(c, i18n.T("gotta.composer.pick_session")).FontSize(fonts.Scale(fonts.SizeBadge)).
				FontWeight(600).TextColor(u.Text).SingleLine()
			if p.remoteFetching {
				ui.Spinner(c).Size(10, 10).TextColor(u.Accent).Shrink(0)
			} else {
				ui.Box(c).Size(0, 0)
			}
			if !p.resumeAllDirs {
				if dirLbl := shortHeaderPath(p.CWD()); dirLbl != "" {
					ui.Text(c, dirLbl).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).SingleLine().Shrink(1).Ellipsis("…")
				}
			}
			ui.Spacer(c)

			// Segmented scope toggle: 当前目录 | 所有目录 with gliding active plate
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
					tabBg := ui.Transparent
					if active {
						fg = u.Text
						wt = 600
					} else if tab.Hovered() {
						tabBg = theme.PillHover(u)
						fg = u.Text
					}
					animHoverBg(tab, "bg", tabBg).OnClick(func() {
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
						if active {
							ui.Box(c).Key("resume-scope-plate").Absolute().Top(0).Bottom(0).Left(0).Right(0).
								Radius(4).Background(theme.PillActive(u)).PassThrough().ZIndex(-1).
								Transition(matchPlate(resumeScopeMatchKey{}))
						} else {
							ui.Box(c).Size(0, 0)
						}
						ui.Text(c, opt.label).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(wt).
							TextColor(fg).SingleLine()
					})
				}
			})

			cls := ui.Row(c).Size(20, 20).Radius(5).Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			clsBg := ui.Transparent
			if cls.Hovered() {
				clsBg = theme.PillHover(u)
			}
			animHoverBg(cls, "bg", clsBg).OnClick(func() {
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
			if p.remoteFetching {
				ui.Row(c).FillWidth().Padding(8, 8).Gap(7).AlignItems(ui.Center).Children(func() {
					ui.Spinner(c).Size(11, 11).TextColor(u.Accent).Shrink(0)
					ui.Text(c, i18n.T("gotta.composer.loading_sessions")).FontSize(fonts.Scale(fonts.SizeBadge)).
						TextColor(u.TextMuted).SingleLine()
				})
			} else {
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
			}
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

type modelPickerItem struct {
	agentID    string
	agentName  string
	binPath    string
	modelID    string // empty means switch to the agent itself without forcing a specific model ID
	label      string
	sublabel   string
	groupID    string
	groupName  string
	active     bool
	crossAgent bool
	clearRole  bool
}

// OpenModelPickerForScene opens the composer model picker popover on the
// requested role ("" = main) for -tags scenes visual verification.
func (p *AgentSessionPane) OpenModelPickerForScene(role string) {
	if p.Sess != nil {
		p.openModelPicker(p.Sess.Snapshot())
	} else {
		p.showModelPicker = true
	}
	p.modelPickerRole = role
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) openModelPicker(snap agentproto.Snapshot) {
	p.showModelPicker = true
	p.showResumePicker = false
	p.modelPickerQuery = ""
	p.lastModelQuery = ""
	p.modelPickerGroup = ""
	p.modelPickerRole = ""
	p.modelPickerAgentID = p.AgentID
	if p.modelPickerAgentID == "" {
		p.modelPickerAgentID = snap.AgentID
	}
	// Refresh on-disk roles & configured provider models for the active agent when reopening.
	k := p.modelRoleKey(p.modelPickerAgentID)
	if p.modelRoleCache != nil {
		delete(p.modelRoleCache, k)
	}
	if p.modelRoleEfforts != nil {
		delete(p.modelRoleEfforts, k)
	}
	if p.modelRoleCandidates != nil {
		delete(p.modelRoleCandidates, k)
	}
	p.wantModelSearchFocus = true
	p.modelScroll.Y = 0
	p.modelIdx = 0
	for i, opt := range snap.AvailableModels {
		if modelOptionActive(snap.Usage.Model, opt) {
			p.modelIdx = i
			break
		}
	}
}

func (p *AgentSessionPane) modelRoleKey(agentID string) string {
	return strings.TrimSpace(p.TargetID) + "\x00" + strings.ToLower(strings.TrimSpace(agentID))
}

func (p *AgentSessionPane) cachedRoleModel(agentID, roleID string) string {
	if roleID == "" || p.modelRoleCache == nil {
		return ""
	}
	return strings.TrimSpace(p.modelRoleCache[p.modelRoleKey(agentID)][roleID])
}

func (p *AgentSessionPane) cachedRoleEffort(agentID, roleID string) string {
	if roleID == "" || p.modelRoleEfforts == nil {
		return ""
	}
	return strings.TrimSpace(p.modelRoleEfforts[p.modelRoleKey(agentID)][roleID])
}

func (p *AgentSessionPane) ensureModelRolesLoaded(agentID string) {
	if p.W == nil || strings.TrimSpace(agentID) == "" {
		return
	}
	spec, ok := agentcfg.FindSpec(agentID)
	if !ok || len(spec.ModelRoles) == 0 {
		return
	}
	key := p.modelRoleKey(agentID)
	if p.modelRoleCache == nil {
		p.modelRoleCache = map[string]map[string]string{}
	}
	if p.modelRoleEfforts == nil {
		p.modelRoleEfforts = map[string]map[string]string{}
	}
	if p.modelRoleLoading == nil {
		p.modelRoleLoading = map[string]bool{}
	}
	if _, loaded := p.modelRoleCache[key]; loaded || p.modelRoleLoading[key] {
		return
	}
	p.modelRoleLoading[key] = true
	w := p.W
	targetID := p.TargetID
	probedHome := ""
	if dm := w.daemonMgrFor(); dm != nil {
		if pr, ok := dm.envProbes[targetID]; ok {
			probedHome = pr.HomeDir
		}
	}
	go func() {
		fsys, home, err := w.resolveTargetFSAndHome(targetID, probedHome)
		var roles map[string]string
		var efforts map[string]string
		var cands []agentproto.ModelOption
		if err == nil {
			if doc, lerr := agentcfg.Load(fsys, targetID, home, spec); lerr == nil && doc != nil {
				roles = make(map[string]string, len(doc.RoleModels))
				for k, v := range doc.RoleModels {
					roles[k] = v
				}
				efforts = make(map[string]string, len(doc.RoleEfforts))
				for k, v := range doc.RoleEfforts {
					efforts[k] = v
				}
				for _, it := range doc.ModelOptionsGrouped() {
					lbl := it.Name
					if lbl == "" {
						lbl = it.Label
					}
					cands = append(cands, agentproto.ModelOption{
						ID:       it.ID,
						Name:     lbl,
						Provider: firstNonEmptyText(it.GroupName, it.GroupID),
					})
				}
			}
		}
		if roles == nil {
			roles = map[string]string{}
		}
		if efforts == nil {
			efforts = map[string]string{}
		}
		w.post(func() {
			delete(p.modelRoleLoading, key)
			if p.modelRoleCache == nil {
				p.modelRoleCache = map[string]map[string]string{}
			}
			if p.modelRoleEfforts == nil {
				p.modelRoleEfforts = map[string]map[string]string{}
			}
			p.modelRoleCache[key] = roles
			p.modelRoleEfforts[key] = efforts
			if len(cands) > 0 {
				if p.modelRoleCandidates == nil {
					p.modelRoleCandidates = map[string][]agentproto.ModelOption{}
				}
				p.modelRoleCandidates[key] = cands
			}
			w.changed()
		})
	}()
}

func (p *AgentSessionPane) setAgentRoleEffort(agentID, roleID, effort string) {
	spec, ok := agentcfg.FindSpec(agentID)
	if !ok || roleID == "" {
		return
	}
	roleLabel := roleID
	for _, r := range spec.ModelRoles {
		if r.ID == roleID {
			roleLabel = i18n.T(r.LabelKey)
			break
		}
	}
	key := p.modelRoleKey(agentID)
	if p.modelRoleEfforts == nil {
		p.modelRoleEfforts = map[string]map[string]string{}
	}
	if p.modelRoleEfforts[key] == nil {
		p.modelRoleEfforts[key] = map[string]string{}
	}
	val := strings.ToLower(strings.TrimSpace(effort))
	if val == "" || val == "default" || val == "auto" {
		delete(p.modelRoleEfforts[key], roleID)
	} else {
		p.modelRoleEfforts[key][roleID] = val
	}
	if p.W == nil {
		return
	}
	w := p.W
	targetID := p.TargetID
	probedHome := ""
	if dm := w.daemonMgrFor(); dm != nil {
		if pr, ok := dm.envProbes[targetID]; ok {
			probedHome = pr.HomeDir
		}
	}
	go func() {
		fsys, home, err := w.resolveTargetFSAndHome(targetID, probedHome)
		if err == nil {
			var doc *agentcfg.Doc
			doc, err = agentcfg.Load(fsys, targetID, home, spec)
			if err == nil {
				if doc.RoleEfforts == nil {
					doc.RoleEfforts = map[string]string{}
				}
				if val == "" || val == "default" || val == "auto" {
					delete(doc.RoleEfforts, roleID)
				} else {
					doc.RoleEfforts[roleID] = val
				}
				err = agentcfg.Save(fsys, doc)
			}
		}
		w.post(func() {
			if err != nil {
				w.say(i18n.T("gotta.composer.role_save_failed", spec.DisplayName, roleLabel, err.Error()))
			} else {
				w.say(i18n.T("gotta.composer.role_effort_saved", spec.DisplayName, roleLabel, thinkingLevelDisplay(val)))
			}
			w.changed()
		})
	}()
}

func (p *AgentSessionPane) setAgentRoleModel(agentID, roleID, modelID, displayLabel string) {
	spec, ok := agentcfg.FindSpec(agentID)
	if !ok || roleID == "" {
		return
	}
	roleLabel := roleID
	for _, r := range spec.ModelRoles {
		if r.ID == roleID {
			roleLabel = i18n.T(r.LabelKey)
			break
		}
	}
	key := p.modelRoleKey(agentID)
	if p.modelRoleCache == nil {
		p.modelRoleCache = map[string]map[string]string{}
	}
	if p.modelRoleCache[key] == nil {
		p.modelRoleCache[key] = map[string]string{}
	}
	val := strings.TrimSpace(modelID)
	if val != "" {
		p.modelRoleCache[key][roleID] = val
	} else {
		delete(p.modelRoleCache[key], roleID)
	}
	if p.W == nil {
		return
	}
	w := p.W
	targetID := p.TargetID
	probedHome := ""
	if dm := w.daemonMgrFor(); dm != nil {
		if pr, ok := dm.envProbes[targetID]; ok {
			probedHome = pr.HomeDir
		}
	}
	go func() {
		fsys, home, err := w.resolveTargetFSAndHome(targetID, probedHome)
		if err == nil {
			var doc *agentcfg.Doc
			doc, err = agentcfg.Load(fsys, targetID, home, spec)
			if err == nil {
				if doc.RoleModels == nil {
					doc.RoleModels = map[string]string{}
				}
				if val != "" {
					doc.RoleModels[roleID] = val
				} else {
					delete(doc.RoleModels, roleID)
				}
				err = agentcfg.Save(fsys, doc)
			}
		}
		w.post(func() {
			if err != nil {
				w.say(i18n.T("gotta.composer.role_save_failed", spec.DisplayName, roleLabel, err.Error()))
			} else if val == "" {
				w.say(i18n.T("gotta.composer.role_cleared", spec.DisplayName, roleLabel))
			} else {
				lbl := displayLabel
				if lbl == "" {
					lbl = val
				}
				w.say(i18n.T("gotta.composer.role_saved", spec.DisplayName, roleLabel, lbl))
			}
			w.changed()
		})
	}()
}

func modelRolePillLabel(role agentcfg.ModelRoleSpec) string {
	switch role.ID {
	case "advisor":
		if role.PoolSlot == agentcfg.SlotAdvisor {
			return i18n.T("gotta.pool.slot_tag_advisor")
		}
	case "secondary":
		return i18n.T("gotta.pool.slot_tag_subagent")
	case "small":
		return i18n.T("gotta.pool.slot_tag_fast")
	case "review":
		return i18n.T("gotta.composer.role_pill_review")
	case "subagent":
		return i18n.T("gotta.pool.slot_tag_subagent")
	}
	return role.ID
}

func (p *AgentSessionPane) pickerAgents() []agentcli.DetectedAgent {
	installed, _ := p.targetAgents()
	var out []agentcli.DetectedAgent
	curID := strings.TrimSpace(p.AgentID)
	hasCur := false
	for _, ag := range installed {
		if !ag.Preset.SupportsStructured() {
			continue
		}
		if strings.EqualFold(ag.Preset.ID, curID) {
			hasCur = true
		}
		out = append(out, ag)
	}
	if !hasCur && curID != "" {
		pre, ok := agentcli.FindPreset(curID)
		if !ok {
			pre = agentcli.Preset{ID: curID, Name: p.Title()}
		}
		out = append([]agentcli.DetectedAgent{{
			Preset:    pre,
			Path:      p.BinPath,
			Installed: true,
		}}, out...)
	}
	return out
}

func (p *AgentSessionPane) buildModelPickerItems(snap agentproto.Snapshot, agents []agentcli.DetectedAgent) []modelPickerItem {
	curID := strings.TrimSpace(p.AgentID)
	if curID == "" {
		curID = strings.TrimSpace(snap.AgentID)
	}
	selID := strings.TrimSpace(p.modelPickerAgentID)
	if selID == "" {
		selID = curID
	}
	q := strings.ToLower(strings.TrimSpace(p.modelPickerQuery))

	agentMeta := map[string]agentcli.DetectedAgent{}
	for _, ag := range agents {
		agentMeta[strings.ToLower(ag.Preset.ID)] = ag
	}

	modelsFor := func(agID string) []agentproto.ModelOption {
		var diskCands []agentproto.ModelOption
		if p.modelRoleCandidates != nil {
			diskCands = p.modelRoleCandidates[p.modelRoleKey(agID)]
		}
		var cached []agentproto.ModelOption
		if p.W != nil {
			cached = p.W.CachedAgentModels(p.TargetID, agID)
		}
		var base []agentproto.ModelOption
		if strings.EqualFold(agID, curID) && len(snap.AvailableModels) > 0 {
			base = snap.AvailableModels
		} else if len(cached) > 0 {
			base = cached
		} else if len(diskCands) > 0 {
			base = diskCands
		} else {
			return nil
		}
		// Merge live session options with updated config/cache candidates so
		// models added in Settings appear immediately (keeping native wire IDs
		// from the live session and deduplicating custom_provider: prefixes).
		poolPIDs := map[string]bool{}
		if p.W != nil {
			if pool := p.W.ensureGlobalPool(); pool != nil {
				for _, pr := range pool.Providers {
					if pid := strings.ToLower(strings.TrimSpace(pr.ID)); pid != "" {
						poolPIDs[pid] = true
					}
				}
			}
		}
		dedupKey := func(m agentproto.ModelOption) string {
			norm := canonicalModelID(m.ID)
			raw := strings.TrimPrefix(norm, "gotta-gateway/")
			if pid, _, ok := strings.Cut(raw, "/"); ok && poolPIDs[pid] {
				return "pool:" + raw
			}
			isGW := strings.HasPrefix(norm, "gotta-gateway/") ||
				strings.EqualFold(m.Provider, "gotta-gateway") ||
				strings.EqualFold(m.Provider, "Gotta Gateway")
			if isGW {
				return "gw:" + raw
			}
			return norm
		}
		ownerByID := make(map[string]string, len(diskCands)+len(cached))
		for _, src := range [][]agentproto.ModelOption{cached, diskCands} {
			for _, m := range src {
				if m.Provider != "" {
					ownerByID[dedupKey(m)] = m.Provider
				}
			}
		}
		seen := make(map[string]bool, len(base))
		out := make([]agentproto.ModelOption, 0, len(base)+len(diskCands)+len(cached))
		appendUnique := func(m agentproto.ModelOption) {
			if strings.TrimSpace(m.ID) == "" {
				return
			}
			key := dedupKey(m)
			if seen[key] {
				return
			}
			seen[key] = true
			if m.Provider == "" {
				m.Provider = ownerByID[key]
			}
			out = append(out, m)
		}
		for _, m := range base {
			appendUnique(m)
		}
		for _, src := range [][]agentproto.ModelOption{diskCands, cached} {
			for _, m := range src {
				appendUnique(m)
			}
		}
		return out
	}

	poolOwner := func(modelID string, isGW bool) (string, string) {
		if p.W == nil {
			return "", ""
		}
		norm := canonicalModelID(modelID)
		if strings.HasPrefix(norm, "gotta-gateway/") {
			isGW = true
		}
		raw := strings.TrimPrefix(norm, "gotta-gateway/")
		pool := p.W.ensureGlobalPool()
		if pool == nil {
			return "", ""
		}
		for _, pr := range pool.Providers {
			pid := strings.TrimSpace(pr.ID)
			if pid == "" {
				continue
			}
			pname := firstNonEmptyText(pr.Name, pid)
			if strings.HasPrefix(raw, strings.ToLower(pid)+"/") {
				return pid, pname
			}
			// Only match bare/vendor-prefixed model IDs against pool.Providers
			// when routed through gotta-gateway/, so native agent models like
			// minimax/MiniMax-M4 stay under MiniMax Code instead of being
			// hijacked by an aggregator (e.g. CommandCode's minimax/minimax-m4).
			if isGW {
				for _, m := range pr.Models {
					if strings.EqualFold(m.ID, raw) {
						return pid, pname
					}
				}
			}
		}
		return "", ""
	}

	groupFor := func(ag agentcli.DetectedAgent, opt agentproto.ModelOption) (string, string) {
		isFromGW := strings.EqualFold(opt.Provider, "gotta-gateway") ||
			strings.EqualFold(opt.Provider, "Gotta Gateway") ||
			strings.HasPrefix(canonicalModelID(opt.ID), "gotta-gateway/")
		if gid, gname := poolOwner(opt.ID, isFromGW); gid != "" {
			return gid, gname
		}
		if prov := strings.TrimSpace(opt.Provider); prov != "" && !strings.EqualFold(prov, "gotta-gateway") && !strings.EqualFold(prov, "Gotta Gateway") {
			return strings.ToLower(prov), prov
		}
		agName := firstNonEmptyText(ag.Preset.Name, ag.Preset.ID)
		if agName == "" {
			return "__other__", i18n.T("gotta.hub.model_group_other")
		}
		return "agent:" + strings.ToLower(ag.Preset.ID), agName
	}

	roleID := strings.TrimSpace(p.modelPickerRole)
	activeModelFor := func(agID string, cross bool) string {
		if roleID != "" {
			return p.cachedRoleModel(agID, roleID)
		}
		if cross {
			return ""
		}
		return snap.Usage.Model
	}

	appendModels := func(items []modelPickerItem, ag agentcli.DetectedAgent, cross bool) []modelPickerItem {
		activeTarget := activeModelFor(ag.Preset.ID, cross)
		for _, opt := range modelsFor(ag.Preset.ID) {
			lbl := opt.DisplayName()
			sub := opt.Provider
			if opt.ContextWindow > 0 {
				cw := formatTokens(opt.ContextWindow)
				if sub != "" {
					sub += " · " + cw
				} else {
					sub = cw
				}
			}
			gid, gname := groupFor(ag, opt)
			if q != "" {
				hay := strings.ToLower(lbl + " " + opt.ID + " " + opt.Provider + " " + gname + " " + ag.Preset.Name + " " + ag.Preset.ID)
				if !strings.Contains(hay, q) {
					continue
				}
			}
			items = append(items, modelPickerItem{
				agentID:    ag.Preset.ID,
				agentName:  ag.Preset.Name,
				binPath:    ag.Path,
				modelID:    opt.ID,
				label:      lbl,
				sublabel:   sub,
				groupID:    gid,
				groupName:  gname,
				active:     modelOptionActive(activeTarget, opt),
				crossAgent: cross,
			})
		}
		return items
	}

	var items []modelPickerItem
	selAg, ok := agentMeta[strings.ToLower(selID)]
	if !ok {
		selAg = agentcli.DetectedAgent{Preset: agentcli.Preset{ID: selID, Name: selID}}
	}
	if roleID != "" {
		if q == "" && p.cachedRoleModel(selID, roleID) != "" {
			items = append(items, modelPickerItem{
				agentID:   selAg.Preset.ID,
				agentName: selAg.Preset.Name,
				label:     i18n.T("gotta.agentcfg.role_clear"),
				clearRole: true,
			})
		}
		items = appendModels(items, selAg, false)
		return items
	}
	cross := !strings.EqualFold(selID, curID)
	if cross && q == "" {
		items = append(items, modelPickerItem{
			agentID:    selAg.Preset.ID,
			agentName:  selAg.Preset.Name,
			binPath:    selAg.Path,
			label:      i18n.T("gotta.composer.switch_agent_ctx", selAg.Preset.Name),
			sublabel:   selAg.Preset.ProtocolBadge(),
			crossAgent: true,
		})
	}
	// Always scope model search/listing to the selected rail agent so clicking
	// a filtered model never silently hijacks the session to another agent
	// (e.g. OpenCode) or mixes duplicate gateway models across agents.
	items = appendModels(items, selAg, cross)
	if q != "" {
		// Offer explicit "Switch to <Agent>" action rows when query matches another agent's name/ID.
		for _, ag := range agents {
			if strings.EqualFold(ag.Preset.ID, curID) {
				continue
			}
			if strings.Contains(strings.ToLower(ag.Preset.Name), q) || strings.Contains(strings.ToLower(ag.Preset.ID), q) {
				items = append(items, modelPickerItem{
					agentID:    ag.Preset.ID,
					agentName:  ag.Preset.Name,
					binPath:    ag.Path,
					label:      i18n.T("gotta.composer.switch_agent_ctx", ag.Preset.Name),
					sublabel:   ag.Preset.ProtocolBadge(),
					groupID:    "__switch__",
					crossAgent: true,
				})
			}
		}
		return items
	}
	if !cross && len(items) == 0 && strings.TrimSpace(snap.Usage.Model) != "" {
		items = append(items, modelPickerItem{
			agentID:   curID,
			agentName: selAg.Preset.Name,
			modelID:   snap.Usage.Model,
			label:     shortModelLabel(snap.Usage.Model, nil),
			groupID:   "agent:" + strings.ToLower(curID),
			groupName: firstNonEmptyText(selAg.Preset.Name, curID),
			active:    true,
		})
	}
	return items
}

func (p *AgentSessionPane) activateModelPickerItem(it modelPickerItem) {
	if !p.showModelPicker && it.modelID == "" && it.agentID == "" {
		return
	}
	if roleID := strings.TrimSpace(p.modelPickerRole); roleID != "" {
		targetAgent := it.agentID
		if targetAgent == "" {
			targetAgent = p.modelPickerAgentID
		}
		if it.clearRole {
			p.setAgentRoleModel(targetAgent, roleID, "", "")
			return
		}
		if it.modelID != "" {
			p.setAgentRoleModel(targetAgent, roleID, it.modelID, it.label)
			return
		}
	}
	if it.crossAgent && it.agentID != "" && !strings.EqualFold(it.agentID, p.AgentID) {
		p.showModelPicker = false
		p.wantFocus = true
		p.switchAgent(it.agentID, it.binPath, it.modelID)
		return
	}
	// Keep the unified model popover open on same-agent model clicks so the user
	// can adjust thinking effort / mode / fast tier right below before dismissing.
	if it.modelID != "" && p.Sess != nil {
		sess := p.Sess
		mid := it.modelID
		p.runSessionOp("model", i18n.T("gotta.op.switching_model", it.label), func() error {
			return sess.SetModel(context.Background(), mid)
		})
		if p.W != nil {
			p.W.say(i18n.T("gotta.composer.model_hint", it.label))
		}
		return
	}
	if p.W != nil {
		p.W.changed()
	}
}

func thinkingLevelDisplay(lvl string) string {
	switch strings.ToLower(strings.TrimSpace(lvl)) {
	case "", "default":
		return i18n.T("gotta.composer.think_default")
	case "auto":
		return i18n.T("gotta.composer.think_auto")
	case "off", "none":
		return i18n.T("gotta.composer.think_off")
	case "minimal":
		return i18n.T("gotta.composer.think_minimal")
	case "low":
		return i18n.T("gotta.composer.think_low")
	case "medium", "med":
		return i18n.T("gotta.composer.think_medium")
	case "high":
		return i18n.T("gotta.composer.think_high")
	case "xhigh":
		return i18n.T("gotta.composer.think_xhigh")
	case "max":
		return i18n.T("gotta.composer.think_max")
	default:
		return lvl
	}
}

func (p *AgentSessionPane) renderModelPickerPopover(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot, anchor ui.Element, brandCol ui.Color) {
	if !p.showModelPicker {
		return
	}
	agents := p.pickerAgents()
	if strings.TrimSpace(p.modelPickerAgentID) == "" {
		p.modelPickerAgentID = p.AgentID
	}
	if p.modelPickerQuery != p.lastModelQuery {
		p.lastModelQuery = p.modelPickerQuery
		p.modelIdx = 0
		p.modelScroll.Y = 0
	}
	allItems := p.buildModelPickerItems(snap, agents)
	type pickerGroup struct {
		id, name string
		count    int
	}
	var groups []pickerGroup
	groupIdx := map[string]int{}
	modelCount := 0
	for _, it := range allItems {
		if it.clearRole || (it.crossAgent && it.modelID == "") {
			continue
		}
		modelCount++
		gid := it.groupID
		if gid == "" {
			gid = "__other__"
		}
		gname := it.groupName
		if gname == "" {
			gname = i18n.T("gotta.hub.model_group_other")
		}
		if gi, ok := groupIdx[gid]; ok {
			groups[gi].count++
		} else {
			groupIdx[gid] = len(groups)
			groups = append(groups, pickerGroup{id: gid, name: gname, count: 1})
		}
	}
	if p.modelPickerGroup != "" {
		if _, ok := groupIdx[p.modelPickerGroup]; !ok {
			p.modelPickerGroup = ""
		}
	}
	items := filterModelPickerItemsByGroup(allItems, p.modelPickerGroup)
	if p.modelIdx < 0 {
		p.modelIdx = 0
	}
	if len(items) > 0 && p.modelIdx >= len(items) {
		p.modelIdx = len(items) - 1
	}

	selectedAgentID := p.modelPickerAgentID
	if selectedAgentID == "" {
		selectedAgentID = p.AgentID
	}
	selSpec, selHasSpec := agentcfg.FindSpec(selectedAgentID)
	var selRoles []agentcfg.ModelRoleSpec
	if selHasSpec && len(selSpec.ModelRoles) > 0 {
		selRoles = selSpec.ModelRoles
		p.ensureModelRolesLoaded(selectedAgentID)
	}
	caps := snap.EffectiveCapabilities()
	activeRoleID := strings.TrimSpace(p.modelPickerRole)
	var activeRoleSpec *agentcfg.ModelRoleSpec
	if activeRoleID != "" {
		for i := range selRoles {
			if selRoles[i].ID == activeRoleID {
				activeRoleSpec = &selRoles[i]
				break
			}
		}
	}
	var thinkOpts []string
	curThink := snap.ThinkingLevel
	sliderForRole := activeRoleSpec != nil
	if sliderForRole {
		if activeRoleSpec.SupportsEffort {
			thinkOpts = agentcfg.RoleEffortOptions(selectedAgentID)
			curThink = p.cachedRoleEffort(selectedAgentID, activeRoleSpec.ID)
			if curThink == "" && len(thinkOpts) > 0 {
				curThink = thinkOpts[0]
			}
		}
	} else if strings.EqualFold(selectedAgentID, p.AgentID) {
		thinkOpts = thinkingOptionsFor(snap)
	}
	showBottomSlider := len(thinkOpts) > 0
	showModeFooter := !sliderForRole && strings.EqualFold(selectedAgentID, p.AgentID) && p.modelPickerQuery == "" && (len(snap.AvailableModes) > 0 || len(snap.AvailablePermissionModes) > 0 || caps.FastMode)

	ui.PopoverBase(c, anchor, &p.showModelPicker, func(panel ui.Element) {
		panel.Key("model-picker-popover").AttachTo(anchor, ui.AnchorTopLeft, ui.AnchorBottomLeft).
			Margin(0, 0, 8, 0).Width(420).Radius(12).
			Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
			Shadow(0, 10, 32, 0, ui.RGBA(0, 0, 0, 0.38)).Clip().
			Transition(popoverTransition()).Children(func() {
			// 1. Top Search Bar: "搜索所有模型和智能体..."
			ui.Row(c).FillWidth().Height(38).Padding(0, 12).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, icons.Search).Size(13, 13).TextColor(u.TextMuted).Shrink(0)
				searchInp := ui.TextInput(c, &p.modelPickerQuery).Grow(1).Height(26).
					FontSize(fonts.Scale(fonts.SizeBadge)).
					Placeholder(i18n.T("gotta.composer.search_models_agents")).
					Background(ui.Transparent).Border(0, ui.Transparent).
					OnSubmit(func() {
						if len(items) > 0 && p.modelIdx >= 0 && p.modelIdx < len(items) {
							p.activateModelPickerItem(items[p.modelIdx])
						}
					})
				if p.wantModelSearchFocus {
					searchInp.Focus()
					p.wantModelSearchFocus = false
				}
				if p.modelPickerQuery != "" {
					clr := ui.Row(c).Size(18, 18).Radius(4).Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer)
					if clr.Hovered() {
						clr = clr.Background(theme.PillHover(u))
					}
					clr.OnClick(func() {
						p.modelPickerQuery = ""
						p.modelIdx = 0
						if p.W != nil {
							p.W.changed()
						}
					}).Children(func() {
						ui.Icon(c, icons.Close).Size(9, 9).TextColor(u.TextMuted)
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
			})
			ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))

			// 2. Two-column body: Left Agent Icon Rail + Right Model List
			ui.Row(c).FillWidth().AlignItems(ui.Stretch).Children(func() {
				// Left Agent Icon Rail
				ui.Column(c).Width(46).Padding(6, 5).Gap(4).AlignItems(ui.Center).Children(func() {
					for _, ag := range agents {
						ag := ag
						isSel := p.modelPickerQuery == "" && strings.EqualFold(ag.Preset.ID, selectedAgentID)
						agCol := agentBrandColor(u, ag.Preset.ID)
						if agCol.A == 0 {
							agCol = u.TextMuted
						}
						btn := ui.Row(c).Size(34, 34).Radius(8).
							Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).
							Label(ag.Preset.Name).Tooltip(ag.Preset.Name + " · " + ag.Preset.ProtocolBadge())
						btnBg := ui.Transparent
						if !isSel {
							if btn.Hovered() {
								btnBg = theme.PillHover(u)
							} else {
								agCol = u.TextMuted
							}
						}
						animHoverBg(btn, "bg", btnBg).OnClick(func() {
							p.modelPickerAgentID = ag.Preset.ID
							p.modelPickerGroup = ""
							p.modelPickerRole = ""
							p.modelPickerQuery = ""
							p.lastModelQuery = ""
							p.modelIdx = 0
							p.modelScroll.Y = 0
							if p.W != nil {
								p.W.changed()
							}
						}).Children(func() {
							if isSel {
								ui.Box(c).Key("model-rail-plate").Absolute().Top(0).Bottom(0).Left(0).Right(0).
									Radius(8).Background(u.Text.Alpha(0.14)).Border(1, u.Text.Alpha(0.14)).
									PassThrough().ZIndex(-1).Transition(matchPlate(modelAgentRailMatchKey{}))
							} else {
								ui.Box(c).Size(0, 0)
							}
							ui.Icon(c, icons.ForAgent(ag.Preset.ID)).Size(16, 16).TextColor(agCol)
						})
					}
					if p.W != nil {
						hubBtn := ui.Row(c).Size(34, 28).Radius(7).
							Justify(ui.Center).AlignItems(ui.Center).Cursor(ui.CursorPointer).
							Tooltip(i18n.T("gotta.env.sidebar_hub"))
						if hubBtn.Hovered() {
							hubBtn = hubBtn.Background(theme.PillHover(u))
						}
						hubBtn.OnClick(func() {
							p.showModelPicker = false
							p.W.OpenMachinesSettings(p.TargetID)
						}).Children(func() {
							ui.Icon(c, icons.Settings).Size(13, 13).TextColor(u.TextMuted.Alpha(0.75))
						})
					}
				})

				// Vertical hairline divider between rail and model list
				ui.Box(c).Width(1).FillHeight().Background(theme.ChromeDivider(u))

				// Right Role Strip + Scrollable Model List
				ui.Column(c).Grow(1).MinWidth(200).Padding(6, 6).Gap(5).Children(func() {
					if len(selRoles) > 0 && p.modelPickerQuery == "" {
						type rolePill struct {
							id, label, tip string
							slot           string
						}
						pills := make([]rolePill, 0, len(selRoles)+1)
						pills = append(pills, rolePill{id: "", label: i18n.T("gotta.agentcfg.role_main"), tip: i18n.T("gotta.agentcfg.role_main")})
						for _, r := range selRoles {
							pills = append(pills, rolePill{
								id:    r.ID,
								label: modelRolePillLabel(r),
								tip:   i18n.T(r.LabelKey),
								slot:  r.PoolSlot,
							})
						}
						const perRow = 5
						ui.Column(c).FillWidth().Padding(0, 4, 2, 4).Gap(4).Children(func() {
							for off := 0; off < len(pills); off += perRow {
								end := min(off+perRow, len(pills))
								ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
									for _, pl := range pills[off:end] {
										pl := pl
										active := p.modelPickerRole == pl.id
										chip := ui.Row(c).Height(21).Padding(0, 7).Gap(4).Radius(6).
											AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).Tooltip(pl.tip)
										fg := u.TextMuted
										if active {
											chip = chip.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
											fg = u.Accent
										} else if chip.Hovered() {
											chip = chip.Background(theme.PillHover(u))
											fg = u.Text
										}
										hasVal := pl.id != "" && p.cachedRoleModel(selectedAgentID, pl.id) != ""
										chip.OnClick(func() {
											p.modelPickerRole = pl.id
											p.modelPickerGroup = ""
											p.modelIdx = 0
											p.modelScroll.Y = 0
											if p.W != nil {
												p.W.changed()
											}
										}).Children(func() {
											if hasVal {
												ui.Box(c).Size(5, 5).Radius(3).Background(poolSlotColor(u, pl.slot)).Shrink(0)
											} else {
												ui.Box(c).Size(0, 0)
											}
											ui.Text(c, pl.label).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
												FontWeight(600).TextColor(fg).SingleLine()
										})
									}
									ui.Spacer(c)
								})
							}
						})
						ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
					} else {
						ui.Box(c).Size(0, 0)
					}
					if len(groups) >= 2 {
						type pillOpt struct {
							id, name string
							count    int
						}
						gPills := make([]pillOpt, 0, len(groups)+1)
						gPills = append(gPills, pillOpt{id: "", name: i18n.T("gotta.hub.model_group_all"), count: modelCount})
						for _, g := range groups {
							gPills = append(gPills, pillOpt{id: g.id, name: g.name, count: g.count})
						}
						const perRow = 3
						ui.Column(c).FillWidth().Padding(0, 4, 2, 4).Gap(4).Children(func() {
							for off := 0; off < len(gPills); off += perRow {
								end := min(off+perRow, len(gPills))
								ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
									for _, gp := range gPills[off:end] {
										gp := gp
										active := p.modelPickerGroup == gp.id
										fg := u.TextMuted
										el := ui.Row(c).Height(20).Padding(0, 7).Gap(4).Radius(5).
											AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(1).MinWidth(0)
										if active {
											el = el.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
											fg = u.Accent
										} else if el.Hovered() {
											el = el.Background(theme.PillHover(u))
											fg = u.Text
										} else {
											el = el.Background(theme.InputBg(u)).Border(1, theme.ChromeDivider(u))
										}
										el.OnClick(func() {
											p.modelPickerGroup = gp.id
											p.modelIdx = 0
											p.modelScroll.Y = 0
											if p.W != nil {
												p.W.changed()
											}
										}).Children(func() {
											ui.Text(c, gp.name).FontSize(fonts.Scale(fonts.SizeBadge - 1.5)).
												FontWeight(500).TextColor(fg).MaxWidth(104).SingleLine().Ellipsis("…")
											ui.Text(c, fmt.Sprintf("%d", gp.count)).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
												TextColor(fg.Alpha(0.75)).SingleLine().Shrink(0)
										})
									}
									ui.Spacer(c)
								})
							}
						})
						ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
					} else {
						ui.Box(c).Size(0, 0)
					}
					if len(items) == 0 {
						msg := i18n.T("gotta.composer.no_models")
						if p.modelPickerQuery != "" {
							msg = i18n.T("gotta.composer.no_model_matches")
						}
						ui.Text(c, msg).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).Padding(10, 10).Wrap()
					} else {
						ui.Scroll(c).TrackScroll(&p.modelScroll).FillWidth().MaxHeight(236).Children(func() {
							ui.Column(c).FillWidth().Gap(2).Children(func() {
								type renderedGroup struct {
									id, name string
									indices  []int
								}
								var pinned []int
								var tailActions []int
								var gBlocks []renderedGroup
								gSeen := map[string]int{}
								for i, it := range items {
									if it.clearRole || (it.crossAgent && it.modelID == "" && p.modelPickerQuery == "") {
										pinned = append(pinned, i)
										continue
									}
									if it.crossAgent && it.modelID == "" && p.modelPickerQuery != "" {
										tailActions = append(tailActions, i)
										continue
									}
									gid := it.groupID
									if gid == "" {
										gid = "__other__"
									}
									gname := it.groupName
									if gname == "" {
										gname = i18n.T("gotta.hub.model_group_other")
									}
									if gi, ok := gSeen[gid]; ok {
										gBlocks[gi].indices = append(gBlocks[gi].indices, i)
									} else {
										gSeen[gid] = len(gBlocks)
										gBlocks = append(gBlocks, renderedGroup{id: gid, name: gname, indices: []int{i}})
									}
								}
								renderRow := func(i int) {
									it := items[i]
									focused := i == p.modelIdx
									row := ui.Row(c).FillWidth().Height(30).Padding(0, 10).Gap(8).Radius(7).
										AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip(it.modelID)
									if it.active {
										row = row.Background(u.Text.Alpha(0.11))
									} else if focused {
										row = row.Background(theme.PillActive(u))
									} else if row.Hovered() {
										row = row.Background(theme.PillHover(u))
									}
									lblCol := u.Text
									if (it.crossAgent && it.modelID == "") || it.clearRole {
										lblCol = u.Accent
									}
									row.OnClick(func() {
										p.modelIdx = i
										p.activateModelPickerItem(it)
									}).Children(func() {
										if it.crossAgent && it.modelID == "" {
											icCol := agentBrandColor(u, it.agentID)
											if icCol.A == 0 {
												icCol = u.TextMuted
											}
											ui.Icon(c, icons.ForAgent(it.agentID)).Size(12, 12).TextColor(icCol).Shrink(0)
										}
										ui.Text(c, it.label).FontSize(fonts.Scale(fonts.SizeBadge)).
											FontWeight(500).TextColor(lblCol).Grow(1).MinWidth(80).SingleLine().Ellipsis("…")
										if it.sublabel != "" && len(gBlocks) <= 1 {
											ui.Text(c, it.sublabel).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
												TextColor(u.TextMuted).Shrink(0).MaxWidth(110).SingleLine().Ellipsis("…")
										}
										if it.active {
											ui.Icon(c, icons.Check).Size(12, 12).TextColor(u.Text).Shrink(0)
										}
									})
								}
								for _, i := range pinned {
									renderRow(i)
								}
								if len(pinned) > 0 && len(gBlocks) > 0 {
									ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u)).Margin(2, 4)
								}
								for gi, gb := range gBlocks {
									if gi > 0 {
										ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u).Alpha(0.6)).Margin(3, 4)
									}
									if len(gBlocks) >= 2 || p.modelPickerGroup != "" {
										ui.Row(c).FillWidth().Padding(4, 10, 2, 10).Gap(6).AlignItems(ui.Center).Children(func() {
											ui.Text(c, gb.name).FontSize(fonts.Scale(fonts.SizeBadge - 1.5)).
												FontWeight(600).TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
											ui.Text(c, fmt.Sprintf("%d", len(gb.indices))).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
												TextColor(u.TextMuted.Alpha(0.75)).SingleLine().Shrink(0)
										})
									}
									for _, i := range gb.indices {
										renderRow(i)
									}
								}
								if len(tailActions) > 0 {
									if len(gBlocks) > 0 || len(pinned) > 0 {
										ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u)).Margin(2, 4)
									}
									for _, i := range tailActions {
										renderRow(i)
									}
								}
							})
						})
					}
					if strings.TrimSpace(p.modelPickerQuery) == "" && !strings.EqualFold(selectedAgentID, p.AgentID) {
						selName := selectedAgentID
						for _, ag := range agents {
							if strings.EqualFold(ag.Preset.ID, selectedAgentID) {
								selName = ag.Preset.Name
								break
							}
						}
						if p.W == nil || len(p.W.CachedAgentModels(p.TargetID, selectedAgentID)) == 0 {
							ui.Text(c, i18n.T("gotta.composer.switch_loads_models", selName)).
								FontSize(fonts.Scale(fonts.SizeBadge-1)).TextColor(u.TextMuted.Alpha(0.8)).
								Padding(6, 10, 4, 10).Wrap()
						}
					}
				})
			})

			// 3. Bottom Thinking Effort Filled Progress-Bar Slider (role-aware & capability-gated!)
			if showBottomSlider {
				ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
				curIdx := 0
				for i, lvl := range thinkOpts {
					if strings.EqualFold(curThink, lvl) {
						curIdx = i
						break
					}
				}
				lowCur := strings.ToLower(strings.TrimSpace(curThink))
				isOff := lowCur == "off" || lowCur == "none"
				barCol := u.Accent
				if sliderForRole && activeRoleSpec != nil {
					if rc := poolSlotColor(u, activeRoleSpec.PoolSlot); rc.A > 0 && activeRoleSpec.PoolSlot != "" {
						barCol = rc
					}
				}
				if isOff {
					barCol = u.TextMuted
				}
				ui.Row(c).FillWidth().Height(46).Padding(0, 12).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Row(c).MinWidth(58).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
						if sliderForRole && activeRoleSpec != nil {
							ui.Box(c).Size(6, 6).Radius(3).Background(barCol).Shrink(0)
						} else {
							ui.Icon(c, icons.Brain).Size(12, 12).TextColor(barCol).Shrink(0)
						}
						lblCol := u.Text
						if isOff {
							lblCol = u.TextMuted
						}
						ui.Text(c, thinkingLevelDisplay(curThink)).
							FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
							TextColor(lblCol).SingleLine()
					})

					// Continuous filled progress-bar slider (seamless fill + thumb + invisible step hit zones)
					n := len(thinkOpts)
					filledWeight := float32(curIdx + 1)
					emptyWeight := float32(n - curIdx - 1)
					if isOff {
						filledWeight = 0
						emptyWeight = float32(n)
					}
					trackBg := u.Text.Alpha(0.08)
					trackBd := u.Text.Alpha(0.11)
					fillAlpha := float32(0.88)
					if n > 1 && !isOff {
						fillAlpha = 0.72 + 0.28*float32(curIdx+1)/float32(n)
					}
					ui.Box(c).Grow(1).Height(22).Radius(11).
						Background(trackBg).Border(1, trackBd).Clip().Children(func() {
						// Layer 1: seamless continuous fill bar with circular thumb at right tip
						ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Gap(0).
							Padding(2, 2).AlignItems(ui.Center).PassThrough().Children(func() {
							if isOff {
								ui.Row(c).Size(16, 16).Radius(8).
									Background(ui.RGBA(255, 255, 255, 0.85)).
									Border(1, ui.RGBA(0, 0, 0, 0.25)).
									Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.30)).Shrink(0)
							} else {
								ui.Row(c).Grow(filledWeight).FillHeight().Radius(9).
									Background(barCol.Alpha(fillAlpha)).
									Justify(ui.End).AlignItems(ui.Center).Padding(0, 2, 0, 0).Children(func() {
									ui.Box(c).Size(12, 12).Radius(6).
										Background(ui.RGBA(255, 255, 255, 0.94)).
										Border(1, ui.RGBA(0, 0, 0, 0.16)).
										Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.28)).Shrink(0)
								})
							}
							if emptyWeight > 0 {
								ui.Box(c).Grow(emptyWeight).FillHeight()
							} else {
								ui.Box(c).Size(0, 0)
							}
						})

						// Layer 2: full-height clickable step hit zones + subtle unfilled ticks
						ui.Row(c).Absolute().Top(0).Bottom(0).Left(0).Right(0).Gap(0).
							AlignItems(ui.Center).Children(func() {
							for i, lvl := range thinkOpts {
								i, lvl := i, lvl
								filled := !isOff && i <= curIdx
								stop := ui.Row(c).Grow(1).FillHeight().
									Justify(ui.Center).AlignItems(ui.Center).
									Cursor(ui.CursorPointer).
									Tooltip(thinkingLevelDisplay(lvl)).Label(thinkingLevelDisplay(lvl))
								hovered := stop.Hovered()
								if hovered {
									stop = stop.Background(u.Text.Alpha(0.08))
								}
								stop.OnClick(func() {
									if sliderForRole && activeRoleSpec != nil {
										p.setAgentRoleEffort(selectedAgentID, activeRoleSpec.ID, lvl)
										return
									}
									if p.Sess != nil {
										sess := p.Sess
										p.runSessionOp("thinking", i18n.T("gotta.op.switching_thinking", thinkingLevelDisplay(lvl)), func() error {
											return sess.SetThinking(context.Background(), lvl)
										})
									}
									if p.W != nil {
										p.W.say(i18n.T("gotta.composer.think_hint", thinkingLevelDisplay(lvl)))
									}
								}).Children(func() {
									isHead := i == curIdx
									if isHead {
										ui.Box(c).Size(0, 0)
									} else if filled {
										dotA := float32(0.46)
										dotSz := float32(3)
										if hovered {
											dotA = 0.88
											dotSz = 5
										}
										ui.Box(c).Size(dotSz, dotSz).Radius(dotSz / 2).Background(ui.RGBA(255, 255, 255, dotA))
									} else {
										dotA := float32(0.32)
										dotSz := float32(3)
										if hovered {
											dotA = 0.80
											dotSz = 5
										}
										ui.Box(c).Size(dotSz, dotSz).Radius(dotSz / 2).Background(u.TextMuted.Alpha(dotA))
									}
								})
							}
						})
					})
				})
			}

			// 4. Optional Capability-Gated Mode & Fast Tier Footer (hidden when agent lacks them)
			if showModeFooter {
				ui.Box(c).FillWidth().Height(1).Background(theme.ChromeDivider(u))
				ui.Row(c).FillWidth().Height(34).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
					if len(snap.AvailableModes) > 0 {
						for _, md := range snap.AvailableModes {
							md := md
							mdName, _ := localizedModeDisplay(p.AgentID, md)
							active := strings.EqualFold(snap.Mode, md.ID)
							chip := ui.Row(c).Height(22).Padding(0, 8).Radius(6).
								AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
							fg := u.TextMuted
							if active {
								chip = chip.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
								fg = u.Accent
							} else if chip.Hovered() {
								chip = chip.Background(theme.PillHover(u))
								fg = u.Text
							}
							chip.OnClick(func() {
								if p.Sess != nil {
									sess := p.Sess
									mdID := md.ID
									p.runSessionOp("mode", i18n.T("gotta.op.switching_mode", mdName), func() error {
										return sess.SetMode(context.Background(), mdID)
									})
								}
							}).Children(func() {
								ui.Text(c, mdName).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
									FontWeight(600).TextColor(fg).SingleLine()
							})
						}
					}
					ui.Spacer(c)
					if len(snap.AvailablePermissionModes) > 0 {
						pmLabel := snap.PermissionMode
						for _, pm := range snap.AvailablePermissionModes {
							if strings.EqualFold(pm.ID, snap.PermissionMode) {
								pmLabel = pm.DisplayName()
								break
							}
						}
						if pmLabel == "" {
							pmLabel = i18n.T("gotta.composer.perm_mode")
						}
						pmBtn := ui.Row(c).Height(22).Padding(0, 7).Gap(4).Radius(6).
							Background(theme.InputBg(u)).Border(1, theme.CardBorder(u)).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
							Tooltip(i18n.T("gotta.composer.perm_mode"))
						if pmBtn.Hovered() {
							pmBtn = pmBtn.Background(theme.PillHover(u))
						}
						pmBtn.PopoverMenuButton(func(m *ui.Menu) {
							for _, pm := range snap.AvailablePermissionModes {
								pm := pm
								if m.Item(pm.DisplayName()).Checked(strings.EqualFold(snap.PermissionMode, pm.ID)).Chosen() {
									if p.Sess != nil {
										sess := p.Sess
										id := pm.ID
										p.runSessionOp("permission", i18n.T("gotta.op.switching_mode", pm.DisplayName()), func() error {
											return sess.SetPermissionMode(context.Background(), id)
										})
									}
								}
							}
						}, ui.PopoverMenuButtonOptions{At: ui.AnchorTopEnd, Self: ui.AnchorBottomEnd}).Children(func() {
							ui.Icon(c, icons.Lock).Size(10, 10).TextColor(u.TextMuted)
							ui.Text(c, pmLabel).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								FontWeight(500).TextColor(u.Text).SingleLine()
							ui.Icon(c, icons.ChevDown).Size(9, 9).TextColor(u.TextMuted)
						})
					}
					if caps.FastMode {
						fCol := u.TextMuted
						fChip := ui.Row(c).Height(22).Padding(0, 8).Gap(4).Radius(6).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
						if snap.FastMode {
							fCol = theme.StatusBlocked(u)
							fChip = fChip.Background(fCol.Alpha(0.16)).Border(1, fCol.Alpha(0.35))
						} else if fChip.Hovered() {
							fChip = fChip.Background(theme.PillHover(u))
							fCol = u.Text
						}
						fChip.OnClick(func() {
							if p.Sess != nil {
								next := !snap.FastMode
								sess := p.Sess
								p.runSessionOp("fast", i18n.T("gotta.op.switching_fast"), func() error {
									return sess.SetFastMode(context.Background(), next)
								})
							}
						}).Children(func() {
							ui.Icon(c, icons.ChevEnd).Size(10, 10).TextColor(fCol)
							ui.Text(c, i18n.T("gotta.composer.fast_mode")).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								FontWeight(600).TextColor(fCol).SingleLine()
						})
					}
				})
			}
		})
	})
}

func (p *AgentSessionPane) slashHits(snap agentproto.Snapshot, filter string) []agentproto.SlashCommand {
	q := strings.ToLower(strings.TrimSpace(filter))
	var hits []agentproto.SlashCommand
	for _, cmd := range p.allSlashCommands(snap) {
		if q == "" ||
			strings.Contains(strings.ToLower(cmd.Name), q) ||
			strings.Contains(strings.ToLower(cmd.Description), q) ||
			strings.Contains(strings.ToLower(cmd.Kind), q) {
			hits = append(hits, cmd)
		}
	}
	return hits
}

func dollarTokenAtEnd(text string) (startByte int, query string, ok bool) {
	if text == "" {
		return 0, "", false
	}
	trimmedStart := strings.TrimLeft(text, " \t")
	if strings.HasPrefix(trimmedStart, "/") && !strings.Contains(trimmedStart, " ") {
		return 0, "", false
	}
	i := len(text)
	for i > 0 {
		b := text[i-1]
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') ||
			b == '-' || b == '_' || b == '.' || b == ':' || b == '/' {
			i--
			continue
		}
		if b == '$' {
			if i-1 == 0 || text[i-2] == ' ' || text[i-2] == '\t' || text[i-2] == '\n' || text[i-2] == '(' || text[i-2] == '[' {
				return i - 1, text[i:], true
			}
			return 0, "", false
		}
		return 0, "", false
	}
	return 0, "", false
}

func (p *AgentSessionPane) mentionHits(snap agentproto.Snapshot, filter string) []agentproto.SlashCommand {
	q := strings.ToLower(strings.TrimSpace(filter))
	var hits []agentproto.SlashCommand
	for _, mt := range snap.AvailableMentions {
		if q == "" ||
			strings.Contains(strings.ToLower(mt.Name), q) ||
			strings.Contains(strings.ToLower(mt.DisplayName), q) ||
			strings.Contains(strings.ToLower(mt.Description), q) ||
			strings.Contains(strings.ToLower(mt.Kind), q) {
			hits = append(hits, mt)
		}
	}
	return hits
}

func (p *AgentSessionPane) applyMention(startByte int, name string) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "$")
	if startByte < 0 || startByte > len(p.Prompt) {
		startByte = len(p.Prompt)
	}
	p.Prompt = p.Prompt[:startByte] + "$" + name + " "
	p.mentionIdx = 0
	p.mentionScroll.Y = 0
	p.wantFocus = true
	p.wantCaretEnd = true
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) renderSlashPopup(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot, filter string) {
	if filter != p.lastSlashFilter {
		p.lastSlashFilter = filter
		p.slashIdx = 0
		p.slashScroll.Y = 0
	}
	hits := p.slashHits(snap, filter)
	if len(hits) == 0 || strings.Contains(strings.TrimSpace(filter), " ") {
		ui.Box(c).Size(0, 0)
		return
	}
	if p.slashIdx < 0 || p.slashIdx >= len(hits) {
		p.slashIdx = 0
	}
	applyChatWidth(ui.Column(c).Key("slash-popup").FillWidth(), chatMaxWidth()).Margin(0, 0, 6, 0).Padding(6, 6).Gap(2).Radius(10).
		Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
		Transition(popSheetTransition()).Children(func() {
		ui.Scroll(c).TrackScroll(&p.slashScroll).FillWidth().MaxHeight(260).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Padding(0, 2).Children(func() {
				for i, cmd := range hits {
					i, cmd := i, cmd
					row := ui.Row(c).Key("slash:" + cmd.Name).FillWidth().Height(28).Padding(0, 8).Gap(8).Radius(6).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					rBg := ui.Transparent
					if i == p.slashIdx {
						rBg = theme.PillActive(u)
					} else if row.Hovered() {
						rBg = theme.PillHover(u)
					}
					animHoverBg(row, "bg", rBg).OnClick(func() { p.executeSlashCommand(cmd.Name) }).Children(func() {
						ui.Text(c, "/"+cmd.Name).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(u.Accent).MinWidth(96).SingleLine().Shrink(0)
						if cmd.ArgsHint != "" {
							ui.Text(c, cmd.ArgsHint).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								TextColor(u.TextMuted.Alpha(0.75)).SingleLine().Shrink(0)
						}
						ui.Text(c, cmd.Description).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if cmd.Kind != "" {
							badgeBg := u.Text.Alpha(0.06)
							badgeFg := u.TextMuted
							switch cmd.Kind {
							case "skill":
								badgeBg = theme.BadgeTeal(u).Alpha(0.14)
								badgeFg = theme.BadgeTeal(u)
							case "plugin", "app", "extension":
								badgeBg = u.Accent.Alpha(0.12)
								badgeFg = u.Accent
							}
							ui.Row(c).Padding(1, 5).Radius(4).Background(badgeBg).Shrink(0).Children(func() {
								ui.Text(c, cmd.Kind).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
									FontWeight(600).TextColor(badgeFg).SingleLine()
							})
						}
					})
				}
			})
		})
	})
}

func (p *AgentSessionPane) renderMentionPopup(c *ui.Context, u *ui.Theme, snap agentproto.Snapshot, filter string) {
	if filter != p.lastMentionFilter {
		p.lastMentionFilter = filter
		p.mentionIdx = 0
		p.mentionScroll.Y = 0
	}
	hits := p.mentionHits(snap, filter)
	if len(hits) == 0 {
		ui.Box(c).Size(0, 0)
		return
	}
	if p.mentionIdx < 0 || p.mentionIdx >= len(hits) {
		p.mentionIdx = 0
	}
	startIdx, _, _ := dollarTokenAtEnd(p.Prompt)
	applyChatWidth(ui.Column(c).Key("mention-popup").FillWidth(), chatMaxWidth()).Margin(0, 0, 6, 0).Padding(6, 6).Gap(2).Radius(10).
		Background(theme.ComposerBg(u)).Border(1, theme.BadgeTeal(u).Alpha(0.4)).
		Transition(popSheetTransition()).Children(func() {
		ui.Scroll(c).TrackScroll(&p.mentionScroll).FillWidth().MaxHeight(240).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Padding(0, 2).Children(func() {
				for i, mt := range hits {
					i, mt := i, mt
					row := ui.Row(c).Key("mention:" + mt.Kind + ":" + mt.Name).FillWidth().Height(28).Padding(0, 8).Gap(8).Radius(6).
						AlignItems(ui.Center).Cursor(ui.CursorPointer)
					rBg := ui.Transparent
					if i == p.mentionIdx {
						rBg = theme.PillActive(u)
					} else if row.Hovered() {
						rBg = theme.PillHover(u)
					}
					animHoverBg(row, "bg", rBg).OnClick(func() { p.applyMention(startIdx, mt.Name) }).Children(func() {
						ui.Text(c, "$"+mt.Name).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge)).
							FontWeight(600).TextColor(theme.BadgeTeal(u)).MinWidth(112).SingleLine().Shrink(0)
						desc := mt.Description
						if desc == "" {
							desc = mt.DisplayName
						}
						ui.Text(c, desc).FontSize(fonts.Scale(fonts.SizeBadge)).
							TextColor(u.TextMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if mt.Kind != "" {
							ui.Row(c).Padding(1, 5).Radius(4).Background(theme.BadgeTeal(u).Alpha(0.14)).Shrink(0).Children(func() {
								ui.Text(c, mt.Kind).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
									FontWeight(600).TextColor(theme.BadgeTeal(u)).SingleLine()
							})
						}
					})
				}
			})
		})
	})
}

func (p *AgentSessionPane) hasActivePopup() bool {
	if p.lightboxImg != nil || p.showResumePicker || p.showModelPicker {
		return true
	}
	p.syncPickerPrompt(p.Prompt)
	var snap agentproto.Snapshot
	if p.Sess != nil {
		snap = p.Sess.Snapshot()
	}
	trimmed := strings.TrimSpace(p.Prompt)
	if strings.HasPrefix(trimmed, "/") && !strings.Contains(trimmed, " ") && !p.isPickerDismissed("slash", trimmed) {
		return len(p.slashHits(snap, strings.TrimPrefix(trimmed, "/"))) > 0
	}
	if _, dq, ok := dollarTokenAtEnd(p.Prompt); ok && !p.isPickerDismissed("dollar", "$"+dq) {
		return len(p.mentionHits(snap, dq)) > 0
	}
	if _, aq, ok := atTokenAtEnd(p.Prompt); ok && !p.isPickerDismissed("at", "@"+aq) {
		return len(p.atPathHits(aq)) > 0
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

func (p *AgentSessionPane) closeLightbox() {
	p.lightboxImg = nil
	p.wantFocus = true
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) resetLightboxZoom() {
	if p.lightboxImg != nil {
		p.lightboxImg.scale = 0
		if p.W != nil {
			p.W.changed()
		}
	}
}

func (p *AgentSessionPane) moveResumeSelection(delta, total int) {
	if total <= 0 {
		return
	}
	p.resumeIdx = (p.resumeIdx + delta + total) % total
	keepPopupRowInView(&p.resumeScroll, p.resumeIdx)
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) toggleResumeAllDirs() {
	p.resumeAllDirs = !p.resumeAllDirs
	p.resumeIdx = 0
	p.resumeScroll.Y = 0
	if p.resumeAllDirs {
		p.refreshRemoteSessions()
	}
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) confirmResumeSelection(saved []agentproto.SavedSession) {
	total := 0
	if len(saved) > 0 {
		total = 1 + len(saved)
	}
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
}

func (p *AgentSessionPane) closeResumePicker() {
	p.showResumePicker = false
	p.wantFocus = true
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) moveModelSelection(delta, n int) {
	if n <= 0 {
		return
	}
	p.modelIdx = (p.modelIdx + delta + n) % n
	keepPopupRowInView(&p.modelScroll, p.modelIdx)
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) closeModelPicker() {
	p.showModelPicker = false
	p.wantFocus = true
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) handleOverlayTextKey(k ui.TextKey, snap agentproto.Snapshot) bool {
	switch {
	case p.lightboxImg != nil:
		if k.Mods == 0 {
			switch k.Key {
			case ui.KeyEscape:
				p.closeLightbox()
				return true
			case ui.KeyEqual:
				p.adjustLightboxZoom(0.25)
				return true
			case ui.KeyMinus:
				p.adjustLightboxZoom(-0.25)
				return true
			case ui.Key0:
				p.resetLightboxZoom()
				return true
			}
		}
		switch k.Key {
		case ui.KeyEnter, ui.KeyUp, ui.KeyDown, ui.KeyTab, ui.KeyEscape:
			return true
		}
		return false

	case p.showResumePicker:
		saved := p.mergedResumableSessions(snap, p.resumeAllDirs)
		total := 0
		if len(saved) > 0 {
			total = 1 + len(saved)
		}
		if k.Mods == 0 {
			switch k.Key {
			case ui.KeyDown:
				p.moveResumeSelection(1, total)
				return true
			case ui.KeyUp:
				p.moveResumeSelection(-1, total)
				return true
			case ui.KeyTab:
				p.toggleResumeAllDirs()
				return true
			case ui.KeyEnter:
				p.confirmResumeSelection(saved)
				return true
			case ui.KeyEscape:
				p.closeResumePicker()
				return true
			}
		}
		switch k.Key {
		case ui.KeyEnter, ui.KeyUp, ui.KeyDown, ui.KeyTab, ui.KeyEscape:
			return true
		}
		return false

	case p.showModelPicker:
		items := filterModelPickerItemsByGroup(p.buildModelPickerItems(snap, p.pickerAgents()), p.modelPickerGroup)
		n := len(items)
		if k.Mods == 0 {
			switch k.Key {
			case ui.KeyDown:
				p.moveModelSelection(1, n)
				return true
			case ui.KeyUp:
				p.moveModelSelection(-1, n)
				return true
			case ui.KeyEnter:
				if n > 0 && p.modelIdx >= 0 && p.modelIdx < n {
					p.activateModelPickerItem(items[p.modelIdx])
				}
				return true
			case ui.KeyEscape:
				p.closeModelPicker()
				return true
			}
		}
		switch k.Key {
		case ui.KeyEnter, ui.KeyUp, ui.KeyDown, ui.KeyTab, ui.KeyEscape:
			return true
		}
		return false
	}
	return false
}

func (p *AgentSessionPane) popupKeys(c *ui.Context) {
	var snap agentproto.Snapshot
	if p.Sess != nil {
		snap = p.Sess.Snapshot()
	}
	switch {
	case p.lightboxImg != nil:
		c.OnShortcut(0, ui.KeyEscape, func() { p.closeLightbox() })
		c.OnShortcut(0, ui.KeyEqual, func() { p.adjustLightboxZoom(0.25) })
		c.OnShortcut(0, ui.KeyMinus, func() { p.adjustLightboxZoom(-0.25) })
		c.OnShortcut(0, ui.Key0, func() { p.resetLightboxZoom() })

	case p.showResumePicker:
		saved := p.mergedResumableSessions(snap, p.resumeAllDirs)
		total := 0
		if len(saved) > 0 {
			total = 1 + len(saved)
		}
		c.OnShortcut(0, ui.KeyDown, func() { p.moveResumeSelection(1, total) })
		c.OnShortcut(0, ui.KeyUp, func() { p.moveResumeSelection(-1, total) })
		c.OnShortcut(0, ui.KeyTab, func() { p.toggleResumeAllDirs() })
		c.OnShortcut(0, ui.KeyEnter, func() { p.confirmResumeSelection(saved) })
		c.OnShortcut(0, ui.KeyEscape, func() { p.closeResumePicker() })

	case p.showModelPicker:
		items := filterModelPickerItemsByGroup(p.buildModelPickerItems(snap, p.pickerAgents()), p.modelPickerGroup)
		n := len(items)
		c.OnShortcut(0, ui.KeyDown, func() { p.moveModelSelection(1, n) })
		c.OnShortcut(0, ui.KeyUp, func() { p.moveModelSelection(-1, n) })
		c.OnShortcut(0, ui.KeyEnter, func() {
			if n > 0 && p.modelIdx >= 0 && p.modelIdx < n {
				p.activateModelPickerItem(items[p.modelIdx])
			}
		})
		c.OnShortcut(0, ui.KeyEscape, func() { p.closeModelPicker() })

	default:
		p.syncPickerPrompt(p.Prompt)
		trimmed := strings.TrimSpace(p.Prompt)
		if strings.HasPrefix(trimmed, "/") && !strings.Contains(trimmed, " ") && !p.isPickerDismissed("slash", trimmed) {
			filter := strings.TrimPrefix(trimmed, "/")
			hits := p.slashHits(snap, filter)
			n := len(hits)
			if n == 0 {
				return
			}
			c.OnShortcut(0, ui.KeyDown, func() {
				p.slashIdx = (p.slashIdx + 1) % n
				keepPopupRowInView(&p.slashScroll, p.slashIdx)
				if p.W != nil {
					p.W.changed()
				}
			})
			c.OnShortcut(0, ui.KeyUp, func() {
				p.slashIdx = (p.slashIdx - 1 + n) % n
				keepPopupRowInView(&p.slashScroll, p.slashIdx)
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
				// Non-destructive Esc: dismiss popup without clearing p.Prompt.
				p.dismissPicker("slash", trimmed)
				p.slashIdx = 0
				p.slashScroll.Y = 0
				if p.W != nil {
					p.W.changed()
				}
			})
			return
		}
		if startIdx, dq, ok := dollarTokenAtEnd(p.Prompt); ok && !p.isPickerDismissed("dollar", "$"+dq) {
			mHits := p.mentionHits(snap, dq)
			n := len(mHits)
			if n == 0 {
				return
			}
			c.OnShortcut(0, ui.KeyDown, func() {
				p.mentionIdx = (p.mentionIdx + 1) % n
				keepPopupRowInView(&p.mentionScroll, p.mentionIdx)
				if p.W != nil {
					p.W.changed()
				}
			})
			c.OnShortcut(0, ui.KeyUp, func() {
				p.mentionIdx = (p.mentionIdx - 1 + n) % n
				keepPopupRowInView(&p.mentionScroll, p.mentionIdx)
				if p.W != nil {
					p.W.changed()
				}
			})
			c.OnShortcut(0, ui.KeyTab, func() {
				idx := p.mentionIdx
				if idx < 0 || idx >= n {
					idx = 0
				}
				p.applyMention(startIdx, mHits[idx].Name)
			})
			c.OnShortcut(0, ui.KeyEnter, func() {
				idx := p.mentionIdx
				if idx < 0 || idx >= n {
					idx = 0
				}
				p.applyMention(startIdx, mHits[idx].Name)
			})
			c.OnShortcut(0, ui.KeyEscape, func() {
				// Non-destructive Esc: dismiss popup without deleting typed $token.
				p.dismissPicker("dollar", "$"+dq)
				p.mentionIdx = 0
				p.mentionScroll.Y = 0
				if p.W != nil {
					p.W.changed()
				}
			})
			return
		}
		if startIdx, aq, ok := atTokenAtEnd(p.Prompt); ok && !p.isPickerDismissed("at", "@"+aq) {
			aHits := p.atPathHits(aq)
			n := len(aHits)
			if n == 0 {
				return
			}
			c.OnShortcut(0, ui.KeyDown, func() {
				p.atIdx = (p.atIdx + 1) % n
				keepPopupRowInView(&p.atScroll, p.atIdx)
				if p.W != nil {
					p.W.changed()
				}
			})
			c.OnShortcut(0, ui.KeyUp, func() {
				p.atIdx = (p.atIdx - 1 + n) % n
				keepPopupRowInView(&p.atScroll, p.atIdx)
				if p.W != nil {
					p.W.changed()
				}
			})
			c.OnShortcut(0, ui.KeyTab, func() {
				idx := p.atIdx
				if idx < 0 || idx >= n {
					idx = 0
				}
				p.applyAtPath(startIdx, aHits[idx])
			})
			c.OnShortcut(0, ui.KeyEnter, func() {
				idx := p.atIdx
				if idx < 0 || idx >= n {
					idx = 0
				}
				p.applyAtPath(startIdx, aHits[idx])
			})
			c.OnShortcut(0, ui.KeyEscape, func() {
				// Non-destructive Esc: dismiss popup without deleting typed @token.
				p.dismissPicker("at", "@"+aq)
				p.atIdx = 0
				p.atScroll.Y = 0
				if p.W != nil {
					p.W.changed()
				}
			})
		}
	}
}

func (p *AgentSessionPane) paneKeys(c *ui.Context) {
	c.OnShortcut(ui.Ctrl, ui.KeyF, func() { p.OpenFind() })
	c.OnShortcut(ui.Ctrl|ui.Shift, ui.KeyF, func() { p.OpenFind() })
	if p.findOpen {
		c.OnShortcut(0, ui.KeyEscape, func() { p.CloseFind() })
	}
	if p.hasActivePopup() {
		p.popupKeys(c)
		return
	}
	if (p.promptFocused || !c.FocusTakesText()) && (p.historyIdx >= 0 || !strings.Contains(p.Prompt, "\n")) {
		c.OnShortcut(0, ui.KeyUp, func() { p.historyPrev() })
		c.OnShortcut(0, ui.KeyDown, func() { p.historyNext() })
	}
}

func (p *AgentSessionPane) recordPromptHistory(prompt string) {
	txt := strings.TrimSpace(prompt)
	if txt == "" {
		return
	}
	if n := len(p.promptHistory); n > 0 && p.promptHistory[n-1] == txt {
		return
	}
	p.promptHistory = append(p.promptHistory, txt)
	if len(p.promptHistory) > 100 {
		p.promptHistory = append([]string(nil), p.promptHistory[len(p.promptHistory)-100:]...)
	}
}

func (p *AgentSessionPane) historyPrev() {
	if len(p.promptHistory) == 0 {
		return
	}
	if p.historyIdx < 0 {
		p.historyDraft = p.Prompt
		p.historyIdx = len(p.promptHistory) - 1
	} else if p.historyIdx > 0 {
		p.historyIdx--
	}
	p.Prompt = p.promptHistory[p.historyIdx]
	p.wantFocus = true
	p.wantCaretEnd = true
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) historyNext() {
	if p.historyIdx < 0 {
		return
	}
	if p.historyIdx < len(p.promptHistory)-1 {
		p.historyIdx++
		p.Prompt = p.promptHistory[p.historyIdx]
	} else {
		p.historyIdx = -1
		p.Prompt = p.historyDraft
	}
	p.wantFocus = true
	p.wantCaretEnd = true
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) allSlashCommands(snap agentproto.Snapshot) []agentproto.SlashCommand {
	caps := snap.EffectiveCapabilities()
	var cmds []agentproto.SlashCommand
	if caps.Compact {
		cmds = append(cmds, agentproto.SlashCommand{Name: "compact", Description: i18n.T("gotta.composer.cmd_compact"), Kind: "host"})
	}
	if caps.Clear {
		cmds = append(cmds, agentproto.SlashCommand{Name: "clear", Description: i18n.T("gotta.composer.cmd_clear"), Kind: "host"})
	}
	cmds = append(cmds,
		agentproto.SlashCommand{Name: "resume", Description: i18n.T("gotta.composer.cmd_resume"), Kind: "host"},
		agentproto.SlashCommand{Name: "agent", Description: i18n.T("gotta.composer.cmd_agent"), Kind: "host"},
		agentproto.SlashCommand{Name: "model", Description: i18n.T("gotta.composer.model"), Kind: "host"},
	)
	if len(snap.AvailableModes) > 0 {
		cmds = append(cmds, agentproto.SlashCommand{Name: "mode", Description: i18n.T("gotta.composer.cmd_mode"), Kind: "host"})
	}
	if caps.FastMode {
		cmds = append(cmds, agentproto.SlashCommand{Name: "fast", Description: i18n.T("gotta.composer.cmd_fast"), Kind: "host"})
	}
	if len(thinkingOptionsFor(snap)) > 0 {
		cmds = append(cmds, agentproto.SlashCommand{Name: "think", Description: i18n.T("gotta.composer.thinking"), Kind: "host"})
	}
	if caps.SideQuestion {
		cmds = append(cmds, agentproto.SlashCommand{Name: "btw", Description: i18n.T("gotta.composer.cmd_btw"), Kind: "host", ArgsHint: "<question>"})
	}
	if caps.Review {
		cmds = append(cmds, agentproto.SlashCommand{Name: "review", Description: i18n.T("gotta.composer.cmd_review"), Kind: "host", ArgsHint: "[branch|commit <sha>]"})
	}
	if caps.Goal {
		cmds = append(cmds, agentproto.SlashCommand{Name: "goal", Description: i18n.T("gotta.composer.cmd_goal"), Kind: "host", ArgsHint: "[objective|clear]"})
	}
	if caps.Revert {
		cmds = append(cmds, agentproto.SlashCommand{Name: "revert", Description: i18n.T("gotta.composer.cmd_revert"), Kind: "host"})
	}
	if caps.Rename || caps.Fork || caps.Review {
		cmds = append(cmds, agentproto.SlashCommand{Name: "rename", Description: i18n.T("gotta.composer.cmd_rename"), Kind: "host", ArgsHint: "<title>"})
	}
	if caps.ShellCmd {
		cmds = append(cmds, agentproto.SlashCommand{Name: "shell", Description: i18n.T("gotta.composer.cmd_shell"), Kind: "host", ArgsHint: "<command>"})
	}
	if caps.Skills || len(snap.AvailableMentions) > 0 {
		cmds = append(cmds, agentproto.SlashCommand{Name: "skills", Description: i18n.T("gotta.composer.cmd_skills"), Kind: "host"})
	}
	if caps.Plugins {
		cmds = append(cmds, agentproto.SlashCommand{Name: "plugins", Description: i18n.T("gotta.composer.cmd_plugins"), Kind: "host"})
	}
	cmds = append(cmds,
		agentproto.SlashCommand{Name: "fork", Description: i18n.T("gotta.agent.fork"), Kind: "host"},
		agentproto.SlashCommand{Name: "restart", Description: i18n.T("gotta.agent.restart_session"), Kind: "host"},
		agentproto.SlashCommand{Name: "handoff", Description: i18n.T("gotta.agent.handoff"), Kind: "host"},
		agentproto.SlashCommand{Name: "cli", Description: i18n.T("gotta.composer.cmd_cli"), Kind: "host"},
	)
	if caps.Permission != agentproto.PermissionNone {
		cmds = append(cmds, agentproto.SlashCommand{Name: "yolo", Description: i18n.T("gotta.composer.cmd_yolo"), Kind: "host"})
	}
	seen := map[string]bool{}
	for _, c := range cmds {
		seen[c.Name] = true
	}
	for _, ac := range snap.AvailableCommands {
		n := strings.TrimPrefix(ac.Name, "/")
		if n != "" && !seen[n] {
			seen[n] = true
			cp := ac
			cp.Name = n
			if cp.Kind == "" {
				cp.Kind = "agent"
			}
			cmds = append(cmds, cp)
		}
	}
	return cmds
}

func slashCommandNeedsArgs(name string, snap agentproto.Snapshot) bool {
	switch strings.ToLower(strings.TrimPrefix(name, "/")) {
	case "btw", "swarm", "teamwork", "boost", "goal", "review", "shell", "rename",
		"plan", "schedule", "browser", "grill-me", "learn":
		return true
	}
	for _, ac := range snap.AvailableCommands {
		if strings.EqualFold(strings.TrimPrefix(ac.Name, "/"), strings.TrimPrefix(name, "/")) {
			if ac.ArgsHint != "" || ac.Kind == "skill" || ac.Kind == "prompt" {
				return true
			}
			break
		}
	}
	return false
}

func (p *AgentSessionPane) submitOrRunCommand() {
	if p.W != nil && p.W.voice != nil && p.W.voice.state == "preview" && strings.TrimSpace(p.W.voice.preview) != "" {
		if p.W.voice.HandleRemoteConfirm() {
			return
		}
	}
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
	p.submitPrompt()
}

// OpenSlashCommandForScene opens a composer slash command cleanly from scene hooks.
func (p *AgentSessionPane) OpenSlashCommandForScene(name string) {
	p.executeSlashCommand(name)
}

func (p *AgentSessionPane) executeSlashCommand(name string) {
	var snap agentproto.Snapshot
	if p.Sess != nil {
		snap = p.Sess.Snapshot()
	}
	cleanName := strings.TrimPrefix(name, "/")
	prevPrompt := p.Prompt
	trimmed := strings.TrimSpace(prevPrompt)
	isBareSlash := strings.HasPrefix(trimmed, "/") && !strings.Contains(trimmed, " ")
	hasExistingDraft := trimmed != "" && !isBareSlash

	if slashCommandNeedsArgs(cleanName, snap) {
		if hasExistingDraft {
			p.Prompt = "/" + cleanName + " " + prevPrompt
		} else {
			p.Prompt = "/" + cleanName + " "
		}
		p.slashIdx = 0
		p.wantFocus = true
		p.wantCaretEnd = true
		if p.W != nil {
			p.W.changed()
		}
		return
	}
	if isBareSlash {
		p.Prompt = ""
	}
	if p.tryHostSlash(cleanName, nil) {
		if p.W != nil {
			p.W.changed()
		}
		return
	}
	if hasExistingDraft {
		p.Prompt = "/" + cleanName + " " + prevPrompt
	} else {
		p.Prompt = "/" + cleanName + " "
	}
	p.wantFocus = true
	p.wantCaretEnd = true
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) tryHostSlash(name string, args []string) bool {
	switch strings.ToLower(name) {
	case "compact":
		if p.Sess != nil {
			sess := p.Sess
			p.runSessionOp("compact", i18n.T("gotta.proto.compacting_active"), func() error {
				return sess.Compact(context.Background())
			})
		}
		return true
	case "clear", "new":
		if p.Sess != nil {
			sess := p.Sess
			p.runSessionOp("clear", i18n.T("gotta.proto.clearing_active"), func() error {
				return sess.Clear(context.Background())
			})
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
			snap := p.Sess.Snapshot()
			if snap.EffectiveCapabilities().Permission == agentproto.PermissionNone {
				if p.W != nil {
					p.W.say(i18n.T("gotta.composer.unsupported_opt", i18n.T("gotta.composer.perm_yolo")))
				}
				return true
			}
			next := !snap.Yolo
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
			var snap agentproto.Snapshot
			if p.Sess != nil {
				snap = p.Sess.Snapshot()
			}
			p.openModelPicker(snap)
			return true
		}
		if p.Sess != nil {
			q := strings.TrimSpace(strings.Join(args, " "))
			snap := p.Sess.Snapshot()
			resolved := resolveModelChoice(snap.AvailableModels, q)
			sess := p.Sess
			p.runSessionOp("model", i18n.T("gotta.op.switching_model", resolved), func() error {
				return sess.SetModel(context.Background(), resolved)
			})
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
				sess := p.Sess
				p.runSessionOp("thinking", i18n.T("gotta.op.switching_thinking", lvl), func() error {
					return sess.SetThinking(context.Background(), lvl)
				})
				if p.W != nil {
					p.W.say(i18n.T("gotta.composer.think_hint", lvl))
				}
			}
		}
		return true
	case "fork":
		if p.W != nil {
			if p.Sess != nil && p.Sess.Snapshot().EffectiveCapabilities().Fork {
				src := p
				p.runSessionOp("fork", i18n.T("gotta.op.forking"), func() error {
					newID, err := src.Sess.Fork(context.Background(), "")
					if p.W == nil {
						return err
					}
					p.W.post(func() {
						if err != nil || newID == "" {
							p.W.ForkAgentSession(src, "")
							return
						}
						snap := src.Sess.Snapshot()
						label := strings.TrimSpace(src.CustomLabel)
						if label == "" {
							label = src.AgentID
						}
						if label != "" {
							label += " (fork)"
						}
						p.W.LaunchStructuredAgent(LaunchAgentRequest{
							TargetID:        src.TargetID,
							AgentID:         src.AgentID,
							BinaryPath:      src.BinPath,
							Cwd:             src.CwdDir,
							Label:           label,
							Model:           snap.Usage.Model,
							ThinkingLevel:   snap.ThinkingLevel,
							ParentSessionID: snap.SessionID,
							ResumeSessionID: newID,
							Placement:       "tab",
						})
					})
					return nil
				})
				return true
			}
			p.W.ForkAgentSession(p, "")
		}
		return true
	case "btw":
		q := strings.TrimSpace(strings.Join(args, " "))
		if q == "" {
			p.Prompt = "/btw "
			p.wantFocus = true
			p.wantCaretEnd = true
			return true
		}
		if p.Sess != nil {
			caps := p.Sess.Snapshot().EffectiveCapabilities()
			if !caps.SideChat && !caps.SideQuestion {
				if p.W != nil {
					p.W.say(i18n.T("gotta.composer.btw_unsupported"))
				}
				return true
			}
			if p.W != nil {
				p.W.OpenBTWChat(p, q)
			} else {
				go func() { _, _ = p.Sess.AskSideQuestion(context.Background(), q) }()
			}
		}
		return true
	case "review":
		if p.Sess != nil && p.Sess.Snapshot().EffectiveCapabilities().Review {
			tgt := strings.TrimSpace(strings.Join(args, " "))
			sess := p.Sess
			p.runSessionOp("review", i18n.T("gotta.proto.reviewing_active"), func() error {
				return sess.StartReview(context.Background(), tgt)
			})
			return true
		}
		return false
	case "goal":
		if p.Sess != nil && p.Sess.Snapshot().EffectiveCapabilities().Goal {
			obj := strings.TrimSpace(strings.Join(args, " "))
			sess := p.Sess
			p.runSessionOp("goal", i18n.T("gotta.op.updating_goal"), func() error {
				switch {
				case obj == "":
					_, err := sess.GetGoal(context.Background())
					return err
				case strings.EqualFold(obj, "clear") || strings.EqualFold(obj, "none") || strings.EqualFold(obj, "off"):
					return sess.ClearGoal(context.Background())
				default:
					return sess.SetGoal(context.Background(), obj)
				}
			})
			return true
		}
		return false
	case "revert", "undo":
		if p.Sess != nil && p.Sess.Snapshot().EffectiveCapabilities().Revert {
			tid := ""
			if len(args) > 0 {
				tid = strings.TrimSpace(args[0])
			}
			sess := p.Sess
			p.runSessionOp("revert", i18n.T("gotta.op.reverting"), func() error {
				return sess.RevertTurn(context.Background(), tid)
			})
			return true
		}
		return false
	case "rename":
		title := strings.TrimSpace(strings.Join(args, " "))
		if title == "" {
			return false
		}
		p.CustomLabel = title
		if p.Sess != nil {
			sess := p.Sess
			p.runSessionOp("rename", i18n.T("gotta.op.renaming"), func() error {
				return sess.RenameSession(context.Background(), title)
			})
		}
		return true
	case "shell":
		cmd := strings.TrimSpace(strings.Join(args, " "))
		if cmd == "" {
			return false
		}
		if p.Sess != nil && p.Sess.Snapshot().EffectiveCapabilities().ShellCmd {
			sess := p.Sess
			p.runSessionOp("shell", i18n.T("gotta.op.running_shell"), func() error {
				_, err := sess.RunShellCommand(context.Background(), cmd)
				return err
			})
			return true
		}
		return false
	case "skills", "plugins":
		if p.Sess != nil {
			wantKind := "skill"
			if strings.EqualFold(name, "plugins") {
				wantKind = ""
			}
			sess := p.Sess
			p.runSessionOp("catalog", i18n.T("gotta.op.refreshing_catalog"), func() error {
				return sess.RefreshCatalog(context.Background())
			})
			snap := p.Sess.Snapshot()
			var lines []string
			for _, mt := range snap.AvailableMentions {
				if wantKind == "skill" && mt.Kind != "skill" {
					continue
				}
				if wantKind == "" && mt.Kind != "plugin" && mt.Kind != "app" {
					continue
				}
				line := "$" + mt.Name
				if mt.Kind != "" && wantKind == "" {
					line += " [" + mt.Kind + "]"
				}
				if mt.Description != "" {
					line += " — " + mt.Description
				}
				lines = append(lines, line)
			}
			if len(lines) == 0 {
				if p.W != nil {
					p.W.say(i18n.T("gotta.composer.no_mentions"))
				}
			} else {
				p.Sess.UpsertActivity(agentproto.ActivityCard{
					ID:     "catalog-" + strings.ToLower(name),
					Kind:   "step",
					Title:  "/" + strings.ToLower(name) + fmt.Sprintf(" (%d)", len(lines)),
					Status: "done",
					Detail: strings.Join(lines, "\n"),
				})
			}
		}
		return true
	case "handoff":
		if len(args) > 0 {
			q := strings.ToLower(strings.TrimSpace(args[0]))
			installed, _ := p.targetAgents()
			for _, ag := range installed {
				if ag.Preset.SupportsStructured() && (strings.EqualFold(ag.Preset.ID, q) || strings.Contains(strings.ToLower(ag.Preset.Name), q)) {
					p.switchAgent(ag.Preset.ID, ag.Path, "")
					return true
				}
			}
			if pre, ok := agentcli.FindPreset(q); ok && pre.SupportsStructured() {
				p.switchAgent(pre.ID, "", "")
				return true
			}
		}
		var snap agentproto.Snapshot
		if p.Sess != nil {
			snap = p.Sess.Snapshot()
		}
		p.openModelPicker(snap)
		return true
	case "agent":
		if len(args) > 0 {
			q := strings.ToLower(strings.TrimSpace(args[0]))
			installed, _ := p.targetAgents()
			for _, ag := range installed {
				if ag.Preset.SupportsStructured() && (strings.EqualFold(ag.Preset.ID, q) || strings.Contains(strings.ToLower(ag.Preset.Name), q)) {
					p.switchAgent(ag.Preset.ID, ag.Path, "")
					return true
				}
			}
			if pre, ok := agentcli.FindPreset(q); ok && pre.SupportsStructured() {
				p.switchAgent(pre.ID, "", "")
				return true
			}
		}
		var snap agentproto.Snapshot
		if p.Sess != nil {
			snap = p.Sess.Snapshot()
		}
		p.openModelPicker(snap)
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
				sess := p.Sess
				tgtLbl := localizedModeLabel(p.AgentID, target, snap.AvailableModes)
				p.runSessionOp("mode", i18n.T("gotta.op.switching_mode", tgtLbl), func() error {
					return sess.SetMode(context.Background(), target)
				})
				if p.W != nil {
					p.W.say(i18n.T("gotta.composer.mode_hint", tgtLbl))
				}
			}
		}
		return true
	case "fast":
		if p.Sess != nil {
			snap := p.Sess.Snapshot()
			if !snap.EffectiveCapabilities().FastMode {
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
			sess := p.Sess
			p.runSessionOp("fast", i18n.T("gotta.op.switching_fast"), func() error {
				return sess.SetFastMode(context.Background(), next)
			})
			if p.W != nil {
				if next {
					p.W.say(i18n.T("gotta.composer.fast_on"))
				} else {
					p.W.say(i18n.T("gotta.composer.fast_off"))
				}
			}
		}
		return true
	case "restart":
		if p.W != nil {
			p.W.RestartAgentSession(p)
		}
		return true
	case "cli":
		p.openCLIFallback()
		return true
	}
	return false
}

const (
	maxSingleAttachBytes = 16 << 20 // 16 MiB per local file
	maxTotalPayloadBytes = 20 << 20 // 20 MiB total submit payload preflight
	compressImageBytes   = 4 << 20  // 4 MiB image auto-compress threshold
	compressImageMaxDim  = 2048     // 2048px image auto-downscale max dimension
)

type composerAttachment struct {
	id         string
	kind       string // "image" | "file"
	name       string
	mime       string
	localPath  string
	remotePath string
	data       []byte
	img        ui.ImageSource
	width      int
	height     int
	sizeBytes  int64
	uploading  bool
	err        string
}

func formatByteSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func imageHasTransparency(img image.Image) bool {
	if op, ok := img.(interface{ Opaque() bool }); ok {
		return !op.Opaque()
	}
	b := img.Bounds()
	stepX := max(b.Dx()/32, 1)
	stepY := max(b.Dy()/32, 1)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			_, _, _, a := img.At(x, y).RGBA()
			if a < 0xffff {
				return true
			}
		}
	}
	return false
}

func resizeImageBilinear(src image.Image, dstW, dstH int) *image.NRGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 || dstW <= 0 || dstH <= 0 {
		return image.NewNRGBA(image.Rect(0, 0, max(dstW, 1), max(dstH, 1)))
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	xRatio := float64(sw) / float64(dstW)
	yRatio := float64(sh) / float64(dstH)
	for y := 0; y < dstH; y++ {
		sy := (float64(y)+0.5)*yRatio - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(math.Floor(sy))
		y1 := min(y0+1, sh-1)
		fy := sy - float64(y0)
		for x := 0; x < dstW; x++ {
			sx := (float64(x)+0.5)*xRatio - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(math.Floor(sx))
			x1 := min(x0+1, sw-1)
			fx := sx - float64(x0)

			c00 := color.NRGBAModel.Convert(src.At(sb.Min.X+x0, sb.Min.Y+y0)).(color.NRGBA)
			c10 := color.NRGBAModel.Convert(src.At(sb.Min.X+x1, sb.Min.Y+y0)).(color.NRGBA)
			c01 := color.NRGBAModel.Convert(src.At(sb.Min.X+x0, sb.Min.Y+y1)).(color.NRGBA)
			c11 := color.NRGBAModel.Convert(src.At(sb.Min.X+x1, sb.Min.Y+y1)).(color.NRGBA)

			blend := func(v00, v10, v01, v11 uint8) uint8 {
				top := float64(v00)*(1-fx) + float64(v10)*fx
				bot := float64(v01)*(1-fx) + float64(v11)*fx
				v := top*(1-fy) + bot*fy
				if v < 0 {
					return 0
				}
				if v > 255 {
					return 255
				}
				return uint8(v + 0.5)
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: blend(c00.R, c10.R, c01.R, c11.R),
				G: blend(c00.G, c10.G, c01.G, c11.G),
				B: blend(c00.B, c10.B, c01.B, c11.B),
				A: blend(c00.A, c10.A, c01.A, c11.A),
			})
		}
	}
	return dst
}

// compressImageIfNeeded inspects PNG/JPEG image dimensions and byte size.
// Images exceeding 4 MiB or 2048px are cleanly downscaled/compressed using
// stdlib image + image/jpeg + image/png (preserving alpha PNGs at reduced size).
func compressImageIfNeeded(mime string, data []byte) (outMime string, outData []byte, w, h int, compressed bool) {
	outMime = mime
	outData = data
	if len(data) == 0 {
		return outMime, outData, 0, 0, false
	}
	cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(data))
	if cfgErr == nil {
		w, h = cfg.Width, cfg.Height
	}
	if mime != "image/png" && mime != "image/jpeg" {
		return outMime, outData, w, h, false
	}
	needsDim := w > compressImageMaxDim || h > compressImageMaxDim
	needsSize := len(data) > compressImageBytes
	if !needsDim && !needsSize {
		return outMime, outData, w, h, false
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return outMime, outData, w, h, false
	}
	sb := src.Bounds()
	w, h = sb.Dx(), sb.Dy()
	cur := src
	if w > compressImageMaxDim || h > compressImageMaxDim {
		scale := float64(compressImageMaxDim) / float64(max(w, h))
		nw := max(int(math.Round(float64(w)*scale)), 1)
		nh := max(int(math.Round(float64(h)*scale)), 1)
		cur = resizeImageBilinear(src, nw, nh)
		w, h = nw, nh
	}
	hasAlpha := mime == "image/png" && imageHasTransparency(cur)
	if hasAlpha {
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		var buf bytes.Buffer
		if err := enc.Encode(&buf, cur); err == nil {
			// If transparent PNG still exceeds 4 MiB, scale down further while preserving alpha.
			if buf.Len() > compressImageBytes && max(w, h) > 512 {
				nw := max(int(float64(w)*0.7), 1)
				nh := max(int(float64(h)*0.7), 1)
				smaller := resizeImageBilinear(cur, nw, nh)
				var buf2 bytes.Buffer
				if err2 := enc.Encode(&buf2, smaller); err2 == nil && buf2.Len() < buf.Len() {
					return "image/png", buf2.Bytes(), nw, nh, true
				}
			}
			if needsDim || buf.Len() < len(data) {
				return "image/png", buf.Bytes(), w, h, true
			}
		}
		return outMime, outData, w, h, false
	}
	for _, q := range []int{84, 72, 60} {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, cur, &jpeg.Options{Quality: q}); err == nil {
			if buf.Len() <= compressImageBytes || q == 60 {
				if needsDim || buf.Len() < len(data) {
					return "image/jpeg", buf.Bytes(), w, h, true
				}
				break
			}
		}
	}
	return outMime, outData, w, h, false
}

var (
	agentClipRead     = defaultAgentClipRead
	agentUploadRemote func(p *AgentSessionPane, remoteName string, data []byte) (string, error)
)

func defaultAgentClipRead(svc ui.Services) (files []string, png []byte) {
	defer func() { _ = recover() }()
	d := svc.ReadClipboardData(transfer.FileList, transfer.PNG)
	if fs, err := d.Files(); err == nil && len(fs) > 0 {
		return fs, nil
	}
	if b, err := d.Read(transfer.PNG); err == nil && len(b) > 0 {
		return nil, b
	}
	if fs, err := mygo.Clipboard.ReadFiles(); err == nil && len(fs) > 0 {
		return fs, nil
	}
	if d, err := mygo.Clipboard.Read(transfer.PNG); err == nil {
		if b, rerr := d.Read(transfer.PNG); rerr == nil && len(b) > 0 {
			return nil, b
		}
	}
	return nil, nil
}

func isImageFileExt(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".svg":
		return "image/svg+xml"
	case ".bmp":
		return "image/bmp"
	}
	return ""
}

func (p *AgentSessionPane) renderAttachmentsStrip(c *ui.Context, u *ui.Theme) {
	if len(p.attachments) == 0 {
		ui.Box(c).Size(0, 0)
		return
	}
	ui.Row(c).FillWidth().Padding(2, 0, 6, 0).Gap(8).Wrap().Children(func() {
		for idx, att := range p.attachments {
			idx, att := idx, att
			if att.kind == "image" && att.img != nil {
				cardBg := theme.InputBg(u)
				bdCol := theme.CardBorder(u)
				if att.err != "" {
					bdCol = theme.StatusError(u).Alpha(0.75)
				}
				imgTip := i18n.T("gotta.chat.click_zoom")
				var metaParts []string
				if att.width > 0 && att.height > 0 {
					metaParts = append(metaParts, fmt.Sprintf("%d×%d", att.width, att.height))
				}
				szBytes := att.sizeBytes
				if szBytes <= 0 && len(att.data) > 0 {
					szBytes = int64(len(att.data))
				}
				if szBytes > 0 {
					metaParts = append(metaParts, formatByteSize(szBytes))
				}
				metaSummary := strings.Join(metaParts, " · ")
				if metaSummary != "" {
					imgTip = metaSummary + " · " + imgTip
				}
				chip := ui.Row(c).Height(52).Padding(4, 6).Gap(8).Radius(8).
					Background(cardBg).Border(1, bdCol).AlignItems(ui.Center).Tooltip(imgTip)
				chip.Children(func() {
					thumb := ui.Box(c).Size(44, 44).Radius(6).Clip().Cursor(ui.CursorPointer).
						Tooltip(imgTip)
					thumb.OnClick(func() {
						p.openLightbox(agentproto.ImageBlock{
							Alt:        att.name,
							MIMEType:   att.mime,
							Path:       att.localPath,
							DataBase64: base64.StdEncoding.EncodeToString(att.data),
						}, att.img)
					}).Children(func() {
						ui.Image(c, att.img).Size(44, 44).Radius(5)
					})
					ui.Column(c).Gap(2).MaxWidth(130).Children(func() {
						lbl := att.name
						if lbl == "" {
							lbl = i18n.T("gotta.composer.pasted_image")
						}
						ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).FontWeight(500).
							TextColor(u.Text).SingleLine().Ellipsis("…")
						if att.uploading {
							ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
								ui.Spinner(c).Size(10, 10).TextColor(theme.StatusWorking(u))
								ui.Text(c, "…").FontSize(fonts.Scale(fonts.SizeBadge - 2)).TextColor(u.TextMuted).SingleLine()
							})
						} else if att.err != "" {
							ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
								ui.Text(c, att.err).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
									TextColor(theme.StatusError(u)).Grow(1).MinWidth(20).SingleLine().Ellipsis("…")
								rt := ui.Row(c).Height(16).Padding(0, 4).Radius(3).
									Background(theme.StatusError(u).Alpha(0.16)).
									AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
								rt.OnClick(func() {
									att.err = ""
									att.uploading = true
									p.uploadAttachmentAsync(att, att.data)
									if p.W != nil {
										p.W.changed()
									}
								}).Children(func() {
									ui.Text(c, i18n.T("gotta.agent.retry_upload")).
										FontSize(fonts.Scale(fonts.SizeBadge - 2)).FontWeight(600).
										TextColor(theme.StatusError(u)).SingleLine()
								})
							})
						} else if att.remotePath != "" {
							ui.Text(c, att.remotePath).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
								TextColor(u.TextMuted).SingleLine().Ellipsis("…")
						} else if metaSummary != "" {
							ui.Text(c, metaSummary).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 2)).
								TextColor(u.TextMuted).SingleLine().Ellipsis("…")
						}
					})
					rm := ui.Row(c).Size(18, 18).Radius(9).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer)
					if rm.Hovered() {
						rm = rm.Background(theme.PillHover(u))
					}
					rm.OnClick(func() {
						if idx >= 0 && idx < len(p.attachments) && p.attachments[idx] == att {
							p.attachments = append(p.attachments[:idx], p.attachments[idx+1:]...)
							if p.W != nil {
								p.W.changed()
							}
						}
					}).Children(func() {
						ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
					})
				})
				continue
			}

			bdCol := theme.CardBorder(u)
			if att.err != "" {
				bdCol = theme.StatusError(u).Alpha(0.75)
			}
			fChip := ui.Row(c).Height(26).Padding(0, 8).Gap(6).Radius(6).
				Background(u.Accent.Alpha(0.11)).Border(1, bdCol).AlignItems(ui.Center)
			tip := att.localPath
			if att.remotePath != "" {
				tip = att.remotePath
			}
			if tip != "" {
				fChip = fChip.Tooltip(tip)
			}
			fChip.Children(func() {
				if att.uploading {
					ui.Spinner(c).Size(11, 11).TextColor(theme.StatusWorking(u))
				} else {
					ui.Icon(c, icons.File).Size(11, 11).TextColor(u.Accent).Shrink(0)
				}
				lbl := att.name
				if lbl == "" {
					lbl = att.remotePath
				}
				ui.Text(c, "@"+lbl).Font(fonts.Family).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
					TextColor(u.Accent).MaxWidth(180).SingleLine().Ellipsis("…")
				if att.err != "" {
					rt := ui.Row(c).Height(16).Padding(0, 5).Radius(3).
						Background(theme.StatusError(u).Alpha(0.16)).
						AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0).
						Tooltip(att.err)
					rt.OnClick(func() {
						att.err = ""
						att.uploading = true
						p.uploadAttachmentAsync(att, att.data)
						if p.W != nil {
							p.W.changed()
						}
					}).Children(func() {
						ui.Text(c, i18n.T("gotta.agent.retry_upload")).
							FontSize(fonts.Scale(fonts.SizeBadge - 2)).FontWeight(600).
							TextColor(theme.StatusError(u)).SingleLine()
					})
				} else {
					ui.Box(c).Size(0, 0)
				}
				rm := ui.Row(c).Size(16, 16).Radius(8).Justify(ui.Center).AlignItems(ui.Center).
					Cursor(ui.CursorPointer)
				if rm.Hovered() {
					rm = rm.Background(theme.PillHover(u))
				}
				rm.OnClick(func() {
					if idx >= 0 && idx < len(p.attachments) && p.attachments[idx] == att {
						p.attachments = append(p.attachments[:idx], p.attachments[idx+1:]...)
						if p.W != nil {
							p.W.changed()
						}
					}
				}).Children(func() {
					ui.Icon(c, icons.Close).Size(10, 10).TextColor(u.TextMuted)
				})
			})
		}
	})
}

func (p *AgentSessionPane) handleComposerPaste(svc ui.Services) bool {
	files, png := agentClipRead(svc)
	if len(files) > 0 {
		p.attachLocalFiles(files)
		return true
	}
	if len(png) > 0 {
		name := fmt.Sprintf("pasted-%d.png", time.Now().UnixMilli())
		p.attachRawBytes(name, "image/png", png)
		return true
	}
	return false
}

func (p *AgentSessionPane) hasAttachmentPath(path string) bool {
	for _, a := range p.attachments {
		if (a.localPath != "" && strings.EqualFold(a.localPath, path)) ||
			(a.remotePath != "" && a.remotePath == path) {
			return true
		}
	}
	return false
}

func (p *AgentSessionPane) attachLocalFiles(paths []string) {
	isSSH := strings.HasPrefix(p.TargetID, "ssh:")
	isWSL := strings.HasPrefix(p.TargetID, "wsl:")
	isRemote := isSSH || isWSL
	added := false
	for _, raw := range paths {
		fp := strings.TrimSpace(raw)
		if fp == "" {
			continue
		}
		// Already an in-target POSIX path (e.g. preserved from DraftFiles across agent switch).
		if isRemote && strings.HasPrefix(fp, "/") && !strings.HasPrefix(fp, "//") {
			if p.hasAttachmentPath(fp) {
				continue
			}
			mime := isImageFileExt(fp)
			kind := "file"
			if mime != "" {
				kind = "image"
			}
			p.attachments = append(p.attachments, &composerAttachment{
				id:         fmt.Sprintf("att-%d", time.Now().UnixNano()),
				kind:       kind,
				name:       pathpkg.Base(fp),
				mime:       mime,
				remotePath: fp,
			})
			added = true
			continue
		}

		// Local path or relative file reference.
		resolved := fp
		if !filepath.IsAbs(resolved) && !strings.HasPrefix(resolved, "//") {
			if cwd := resolveLocalAgentCwd(p.CWD()); cwd != "" {
				resolved = filepath.Join(cwd, resolved)
			}
		}
		if !strings.HasPrefix(resolved, "//") {
			resolved = filepath.Clean(resolved)
		}
		if p.hasAttachmentPath(resolved) {
			continue
		}
		mime := isImageFileExt(resolved)
		kind := "file"
		if mime != "" {
			kind = "image"
		}
		base := filepath.Base(resolved)
		att := &composerAttachment{
			id:        fmt.Sprintf("att-%d", time.Now().UnixNano()),
			kind:      kind,
			name:      base,
			mime:      mime,
			localPath: resolved,
		}
		// If file is already inside WSL UNC mount of the active distro, map its remote POSIX path directly.
		if isWSL && strings.HasPrefix(strings.ToLower(resolved), "//wsl.localhost/") {
			rest := strings.TrimPrefix(resolved, "//wsl.localhost/")
			if _, posixPart, ok := strings.Cut(rest, "/"); ok {
				att.remotePath = "/" + posixPart
			}
		}

		var fileBytes []byte
		fi, statErr := os.Stat(resolved)
		if statErr == nil && !fi.IsDir() {
			if fi.Size() > maxSingleAttachBytes {
				msg := fmt.Sprintf("File %s (%s) exceeds 16 MB attachment limit", base, formatByteSize(fi.Size()))
				p.queueErr = msg
				if p.W != nil {
					p.W.say(msg)
					p.W.changed()
				}
				continue
			}
			att.sizeBytes = fi.Size()
			if b, err := os.ReadFile(resolved); err == nil {
				fileBytes = b
				if kind == "image" {
					outMime, outData, iw, ih, _ := compressImageIfNeeded(mime, b)
					att.mime = outMime
					att.data = outData
					att.width = iw
					att.height = ih
					att.sizeBytes = int64(len(outData))
					fileBytes = outData
					if src, derr := ui.DecodeImage(outData); derr == nil {
						att.img = src
					}
				}
			}
		}
		if isRemote && att.remotePath == "" && statErr == nil && !fi.IsDir() {
			att.uploading = true
			p.attachments = append(p.attachments, att)
			p.uploadAttachmentAsync(att, fileBytes)
		} else {
			p.attachments = append(p.attachments, att)
		}
		added = true
	}
	if added && p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) attachRawBytes(name, mime string, data []byte) {
	if len(data) == 0 {
		return
	}
	if name == "" {
		name = fmt.Sprintf("pasted-%d.png", time.Now().UnixMilli())
	}
	if mime == "" {
		mime = "image/png"
	}
	outMime, outData, iw, ih, compressed := compressImageIfNeeded(mime, data)
	mime = outMime
	data = outData
	if compressed && mime == "image/jpeg" && strings.HasSuffix(strings.ToLower(name), ".png") {
		name = strings.TrimSuffix(name, filepath.Ext(name)) + ".jpg"
	}
	pasteDir := filepath.Join(os.TempDir(), "gotta-paste")
	_ = os.MkdirAll(pasteDir, 0o755)
	localTmp := filepath.Join(pasteDir, name)
	_ = os.WriteFile(localTmp, data, 0o600)

	var src ui.ImageSource
	if decoded, err := ui.DecodeImage(data); err == nil {
		src = decoded
	}
	att := &composerAttachment{
		id:        fmt.Sprintf("att-%d", time.Now().UnixNano()),
		kind:      "image",
		name:      name,
		mime:      mime,
		localPath: localTmp,
		data:      append([]byte(nil), data...),
		img:       src,
		width:     iw,
		height:    ih,
		sizeBytes: int64(len(data)),
	}
	if strings.HasPrefix(p.TargetID, "ssh:") || strings.HasPrefix(p.TargetID, "wsl:") {
		att.uploading = true
		p.attachments = append(p.attachments, att)
		p.uploadAttachmentAsync(att, att.data)
	} else {
		p.attachments = append(p.attachments, att)
	}
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) uploadAttachmentAsync(att *composerAttachment, data []byte) {
	targetID := p.TargetID
	w := p.W
	safeName := filepath.Base(att.name)
	if safeName == "" || safeName == "." {
		safeName = "file"
	}
	remoteName := fmt.Sprintf("/tmp/gotta-paste/%d-%s", time.Now().UnixMilli(), safeName)
	localSrc := att.localPath

	finish := func(remotePath string, err error) {
		update := func() {
			att.uploading = false
			if err != nil {
				att.err = err.Error()
				if w != nil {
					w.say(i18n.T("gotta.composer.attach_failed", err.Error()))
				}
			} else {
				att.remotePath = remotePath
			}
			if w != nil {
				w.changed()
			}
		}
		if w != nil {
			w.post(update)
		} else {
			update()
		}
	}

	go func() {
		payload := data
		if len(payload) == 0 && localSrc != "" {
			b, err := os.ReadFile(localSrc)
			if err != nil {
				finish("", err)
				return
			}
			payload = b
		}
		if agentUploadRemote != nil {
			rp, err := agentUploadRemote(p, remoteName, payload)
			finish(rp, err)
			return
		}
		switch {
		case strings.HasPrefix(targetID, "wsl:"):
			distro := strings.TrimPrefix(targetID, "wsl:")
			uncDir := "//wsl.localhost/" + distro + "/tmp/gotta-paste"
			uncFile := "//wsl.localhost/" + distro + remoteName
			if err := vfs.Posix.MkdirAll(uncDir); err != nil {
				finish("", err)
				return
			}
			if err := vfs.Posix.Write(uncFile, payload); err != nil {
				finish("", err)
				return
			}
			finish(remoteName, nil)
		case strings.HasPrefix(targetID, "ssh:"):
			if w == nil {
				finish("", fmt.Errorf("workspace unavailable"))
				return
			}
			host := strings.TrimPrefix(targetID, "ssh:")
			sc, _ := w.pool().Acquire(host, "", nil)
			dialCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			derr := sc.Dial(dialCtx, nil)
			cancel()
			if derr != nil {
				finish("", derr)
				return
			}
			_, _ = sc.Exec("mkdir -p /tmp/gotta-paste", 10*time.Second)
			if err := sc.Write(remoteName, payload); err != nil {
				finish("", err)
				return
			}
			finish(remoteName, nil)
		default:
			finish(localSrc, nil)
		}
	}()
}

func (p *AgentSessionPane) collectSubmitAttachments() ([]agentproto.ImageBlock, []string, bool) {
	imgs, refs, waiting, err := p.collectSubmitAttachmentsChecked(p.Prompt)
	if err != nil {
		p.queueErr = err.Error()
		if p.W != nil {
			p.W.say(p.queueErr)
			p.W.changed()
		}
		return nil, nil, false
	}
	return imgs, refs, waiting
}

func (p *AgentSessionPane) collectSubmitAttachmentsChecked(promptText string) ([]agentproto.ImageBlock, []string, bool, error) {
	var imgs []agentproto.ImageBlock
	var refs []string
	totalBytes := int64(len(promptText))
	for _, att := range p.attachments {
		if att.uploading {
			return nil, nil, true, nil
		}
		if att.err != "" {
			continue
		}
		attBytes := int64(len(att.data))
		if attBytes <= 0 {
			attBytes = att.sizeBytes
		}
		totalBytes += attBytes
		if totalBytes > maxTotalPayloadBytes {
			return nil, nil, false, fmt.Errorf("Total attachment payload (%s) exceeds 20 MB limit", formatByteSize(totalBytes))
		}
		effectivePath := att.localPath
		if att.remotePath != "" {
			effectivePath = att.remotePath
		}
		if att.kind == "image" && (len(att.data) > 0 || effectivePath != "") {
			b64 := ""
			if len(att.data) > 0 {
				b64 = base64.StdEncoding.EncodeToString(att.data)
			}
			imgs = append(imgs, agentproto.ImageBlock{
				Alt:        att.name,
				MIMEType:   att.mime,
				Path:       effectivePath,
				DataBase64: b64,
			})
			continue
		}
		if effectivePath != "" {
			refs = append(refs, "@"+effectivePath)
		}
	}
	return imgs, refs, false, nil
}

func (p *AgentSessionPane) attachmentPaths() []string {
	var out []string
	for _, att := range p.attachments {
		if att.remotePath != "" {
			out = append(out, att.remotePath)
		} else if att.localPath != "" {
			out = append(out, att.localPath)
		}
	}
	return out
}

func (p *AgentSessionPane) pickAttachFile() {
	if p.W == nil {
		return
	}
	def := ""
	if p.TargetID == "" || p.TargetID == "local" {
		def = resolveLocalAgentCwd(p.CWD())
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      p.W.Win,
			Title:       i18n.T("gotta.composer.pick_file"),
			DefaultPath: def,
		})
		if err == nil && len(paths) > 0 {
			p.W.post(func() { p.attachLocalFiles(paths) })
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
	var initTitle string
	if contLatest && strings.TrimSpace(resumeID) == "" {
		saved := p.mergedResumableSessions(snap, p.resumeAllDirs)
		if len(saved) > 0 {
			resumeID = saved[0].ResumeToken()
			initTitle = saved[0].Title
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
	} else if rid := strings.TrimSpace(resumeID); rid != "" {
		for _, ss := range p.mergedResumableSessions(snap, true) {
			if strings.EqualFold(ss.SessionID, rid) || strings.EqualFold(ss.SessionFile, rid) || strings.EqualFold(ss.ResumeToken(), rid) {
				initTitle = ss.Title
				break
			}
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
	p.pendingOp = "resume"
	p.pendingLabel = i18n.T("gotta.composer.resuming")
	p.pendingSince = time.Now()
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
		InitialTitle:    initTitle,
		ResumeSessionID: resumeID,
		ContinueLatest:  contLatest,
		Placement:       "replace",
		ReplaceTab:      repTab,
		ReplaceNode:     repNode,
	})
}

func normResumeCwd(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), `\`, `/`)
	s = strings.TrimPrefix(s, `//?/`)
	return strings.TrimRight(strings.ToLower(s), "/")
}

func (p *AgentSessionPane) effectiveCWD(snap agentproto.Snapshot) string {
	dir := strings.TrimSpace(p.CwdDir)
	if (dir == "" || dir == "." || strings.HasPrefix(dir, "~")) && snap.Cwd != "" && !strings.HasPrefix(strings.TrimSpace(snap.Cwd), "~") {
		return snap.Cwd
	}
	return p.CWD()
}

func filterSessionsByCwd(all []agentproto.SavedSession, cwd string) []agentproto.SavedSession {
	normCwd := normResumeCwd(cwd)
	if normCwd == "" {
		return all
	}
	var out []agentproto.SavedSession
	for _, ss := range all {
		if normResumeCwd(ss.Cwd) == normCwd {
			out = append(out, ss)
		}
	}
	return out
}

func (p *AgentSessionPane) mergedResumableSessions(snap agentproto.Snapshot, allDirs bool) []agentproto.SavedSession {
	effCwd := p.effectiveCWD(snap)
	local := agentproto.DefaultHistory().ListResumableInScope(p.AgentID, p.TargetID, effCwd, snap.SessionID, !allDirs, 80)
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
	normCwd := normResumeCwd(effCwd)
	for _, ss := range p.remoteSessions {
		if !allDirs && normCwd != "" {
			if normResumeCwd(ss.Cwd) != normCwd {
				continue
			}
		}
		add(ss)
	}
	if len(out) > 80 {
		out = out[:80]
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
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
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

func canonicalModelID(id string) string {
	s := strings.TrimSpace(id)
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "custom_provider:") {
		s = s[len("custom_provider:"):]
	}
	return strings.ToLower(strings.TrimSpace(s))
}

func filterModelPickerItemsByGroup(all []modelPickerItem, groupID string) []modelPickerItem {
	// Always emit items in the exact order rendered visually (pinned -> grouped
	// stably by first-seen provider -> explicit cross-agent switch tail rows) so
	// Up/Down/Enter keyboard navigation matches the rendered list 1:1.
	var pinned, tail []modelPickerItem
	var gOrder []string
	gBuckets := map[string][]modelPickerItem{}
	for _, it := range all {
		if it.clearRole || (it.crossAgent && it.modelID == "") {
			if it.clearRole || it.groupID == "" {
				pinned = append(pinned, it)
			} else {
				tail = append(tail, it)
			}
			continue
		}
		gid := it.groupID
		if gid == "" {
			gid = "__other__"
		}
		if groupID != "" && gid != groupID {
			continue
		}
		if _, seen := gBuckets[gid]; !seen {
			gOrder = append(gOrder, gid)
		}
		gBuckets[gid] = append(gBuckets[gid], it)
	}
	out := make([]modelPickerItem, 0, len(all))
	out = append(out, pinned...)
	for _, gid := range gOrder {
		out = append(out, gBuckets[gid]...)
	}
	out = append(out, tail...)
	return out
}

func modelOptionActive(active string, opt agentproto.ModelOption) bool {
	a := strings.TrimSpace(active)
	if a == "" {
		return false
	}
	ac := canonicalModelID(a)
	oc := canonicalModelID(opt.ID)
	if ac == oc || (opt.Name != "" && strings.EqualFold(a, opt.Name)) {
		return true
	}
	aBare := strings.TrimPrefix(ac, "gotta-gateway/")
	oBare := strings.TrimPrefix(oc, "gotta-gateway/")
	if aBare == oBare {
		return true
	}
	// Only match bare tail when neither side carries a conflicting vendor namespace.
	if !strings.Contains(aBare, "/") && strings.Contains(oBare, "/") {
		if _, after, ok := strings.Cut(oBare, "/"); ok && after == aBare {
			return true
		}
	}
	if strings.Contains(aBare, "/") && !strings.Contains(oBare, "/") {
		if _, after, ok := strings.Cut(aBare, "/"); ok && after == oBare {
			return true
		}
	}
	return false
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
	qc := canonicalModelID(q)
	for _, m := range models {
		if canonicalModelID(m.ID) == qc {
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
		if time.Since(p.localAgentsCacheAt) < 5*time.Second && (len(p.localAgentsInstalled) > 0 || len(p.localAgentsMissing) > 0) {
			return p.localAgentsInstalled, p.localAgentsMissing
		}
		for _, pre := range agentcli.Catalog() {
			if det, ok := agentcli.ResolvePreset(pre.ID); ok && det.Installed {
				installed = append(installed, det)
			} else {
				missing = append(missing, agentcli.DetectedAgent{Preset: pre})
			}
		}
		p.localAgentsCacheAt = time.Now()
		p.localAgentsInstalled = installed
		p.localAgentsMissing = missing
	}
	return installed, missing
}

// RestartAgentSession stops the current structured agent process (killing its
// daemon entry if any), clears cached models for that target/agent, and spawns
// a fresh replacement in-place so updated agent config files take effect.
func (w *Workspace) RestartAgentSession(p *AgentSessionPane) {
	w.restartAgentSession(p, "", false)
}

// RestartAgentSessionWithConfigModel restarts the session in-place using the
// newly saved defaultModel from config (or letting the agent pick its config
// default when configModel is empty) instead of restoring the previous stale
// runtime model ID.
func (w *Workspace) RestartAgentSessionWithConfigModel(p *AgentSessionPane, configModel string) {
	w.restartAgentSession(p, configModel, true)
}

func (w *Workspace) restartAgentSession(p *AgentSessionPane, configModel string, useConfigDefault bool) {
	if w == nil || p == nil || p.resuming {
		return
	}
	var repTab *Tab
	var repNode *PaneNode
	for _, tb := range w.Tabs {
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
		if repNode != nil {
			break
		}
	}
	if repTab == nil || repNode == nil {
		return
	}
	var prev agentproto.Snapshot
	if p.Sess != nil {
		prev = p.Sess.Snapshot()
	}
	agentID := strings.TrimSpace(p.AgentID)
	if agentID == "" {
		agentID = strings.TrimSpace(prev.AgentID)
	}
	if agentID == "" {
		return
	}
	targetID := strings.TrimSpace(p.TargetID)
	if targetID == "" {
		targetID = strings.TrimSpace(repNode.TargetID)
	}
	if targetID == "" {
		targetID = "local"
	}
	cwd := strings.TrimSpace(p.CWD())
	if cwd == "" {
		cwd = strings.TrimSpace(repNode.DaemonCwd)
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
	w.ClearCachedAgentModels(targetID, agentID)
	oldHost, oldAgentID := repNode.DaemonHost, repNode.DaemonAgentID
	repNode.DaemonAgentID = ""
	p.resuming = true
	p.pendingOp = "restart"
	p.pendingLabel = i18n.T("gotta.agent.restarting", p.Title())
	p.pendingSince = time.Now()
	p.queueErr = ""
	p.showModelPicker = false
	p.showResumePicker = false
	w.say(i18n.T("gotta.agent.restarting", p.Title()))
	w.changed()
	model := prev.Usage.Model
	if useConfigDefault {
		model = strings.TrimSpace(configModel)
	}
	req := LaunchAgentRequest{
		TargetID:                 targetID,
		AgentID:                  agentID,
		BinaryPath:               p.BinPath,
		Cwd:                      cwd,
		Label:                    p.CustomLabel,
		Yolo:                     prev.Yolo,
		ResumeSessionID:          tok,
		Model:                    model,
		ThinkingLevel:            prev.ThinkingLevel,
		PriorEntries:             prev.Entries,
		HandoffContext:           handoff,
		DraftPrompt:              p.Prompt,
		DraftFiles:               p.attachmentPaths(),
		Placement:                "replace",
		ReplaceTab:               repTab,
		ReplaceNode:              repNode,
		ReplaceKillDaemonHost:    oldHost,
		ReplaceKillDaemonAgentID: oldAgentID,
		FallbackFreshOnResumeErr: true,
	}
	if w.resumeAgentHook != nil {
		w.resumeAgentHook(req)
		return
	}
	w.LaunchStructuredAgent(req)
}

func (p *AgentSessionPane) switchAgent(agentID, binPath, targetModel string) {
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
	var prev agentproto.Snapshot
	if p.Sess != nil {
		prev = p.Sess.Snapshot()
	}
	handoff := agentproto.BuildHandoffContext(prev)
	notice := ""
	if len(prev.Entries) > 0 {
		notice = i18n.T("gotta.composer.handoff_notice", p.Title(), name)
	}
	p.resuming = true
	p.pendingOp = "switch"
	p.pendingLabel = i18n.T("gotta.composer.switching_agent", name)
	p.pendingSince = time.Now()
	p.showResumePicker = false
	p.showModelPicker = false
	p.W.say(i18n.T("gotta.composer.switching_agent", name))
	p.W.changed()
	p.W.LaunchStructuredAgent(LaunchAgentRequest{
		TargetID:       p.TargetID,
		AgentID:        agentID,
		BinaryPath:     binPath,
		Cwd:            p.CWD(),
		Yolo:           prev.Yolo,
		Model:          strings.TrimSpace(targetModel),
		PriorEntries:   prev.Entries,
		HandoffContext: handoff,
		HandoffNotice:  notice,
		DraftPrompt:    p.Prompt,
		DraftFiles:     p.attachmentPaths(),
		Placement:      "replace",
		ReplaceTab:     repTab,
		ReplaceNode:    repNode,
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

func thinkingOrderRank(lvl string) int {
	switch strings.ToLower(strings.TrimSpace(lvl)) {
	case "", "default", "auto":
		return 0
	case "off", "none":
		return 1
	case "minimal":
		return 2
	case "low":
		return 3
	case "medium", "med":
		return 4
	case "high":
		return 5
	case "xhigh":
		return 6
	case "max":
		return 7
	default:
		return 100
	}
}

func sortThinkingLevels(in []string) []string {
	out := append([]string(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		return thinkingOrderRank(out[i]) < thinkingOrderRank(out[j])
	})
	return out
}

func thinkingOptionsFor(snap agentproto.Snapshot) []string {
	if len(snap.AvailableThinking) > 0 {
		return sortThinkingLevels(snap.AvailableThinking)
	}
	for _, opt := range snap.AvailableModels {
		if modelOptionActive(snap.Usage.Model, opt) && len(opt.ThinkingLevels) > 0 {
			return sortThinkingLevels(opt.ThinkingLevels)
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
	var ns *NewSessionPane
	var oldAP *AgentSessionPane
	if req.ReplaceNode != nil {
		if cur, ok := req.ReplaceNode.Leaf.(*NewSessionPane); ok {
			ns = cur
		} else if ap, ok := req.ReplaceNode.Leaf.(*AgentSessionPane); ok {
			oldAP = ap
		}
	}
	resetPendingLaunch := func() {
		if ns != nil {
			ns.launching = false
		}
		if oldAP != nil {
			oldAP.resuming = false
			oldAP.pendingOp = ""
			oldAP.pendingLabel = ""
		}
		w.changed()
	}

	preset, ok := agentcli.FindPreset(strings.ToLower(strings.TrimSpace(req.AgentID)))
	if !ok {
		resetPendingLaunch()
		w.say(i18n.T("gotta.agent.unknown", req.AgentID))
		return
	}
	if !preset.SupportsStructured() {
		if oldAP != nil {
			oldAP.resuming = false
			oldAP.pendingOp = ""
			oldAP.pendingLabel = ""
			w.changed()
		}
		w.LaunchAgent(req)
		return
	}

	bin := strings.TrimSpace(req.BinaryPath)
	dm := w.daemonMgrFor()
	if targetID == "local" && bin == "" {
		det, _ := agentcli.ResolvePreset(preset.ID)
		if !det.Installed {
			resetPendingLaunch()
			w.say(i18n.T("gotta.agent.not_installed", det.Preset.Name))
			return
		}
		bin = det.Path
	} else if targetID != "local" && bin == "" {
		if probe, ok := dm.envProbes[targetID]; ok {
			for _, ag := range probe.Agents {
				if ag.Preset.ID == preset.ID && ag.Installed && strings.TrimSpace(ag.Path) != "" {
					bin = ag.Path
					break
				}
			}
		}
	}
	cachedHome := ""
	if probe, ok := dm.envProbes[targetID]; ok {
		cachedHome = strings.TrimSpace(probe.HomeDir)
	}

	label := strings.TrimSpace(req.Label)
	if isGenericAgentLabel(label, preset.ID, preset.Name) {
		label = ""
	}

	var replaceTab *Tab
	var replaceNode *PaneNode
	var targetTab *Tab
	var targetNode *PaneNode
	dir := DirH
	splitFirst := false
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
	case "split-right", "split-below", "split-left", "split-above":
		if st, sn, d, sf, ok := w.resolveLaunchSplit(req); ok {
			targetTab, targetNode, dir, splitFirst = st, sn, d, sf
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
		splitFirst:  splitFirst,
	}

	ns = nil
	oldAP = nil
	var placeholderPane *AgentSessionPane
	var placeholderNode *PaneNode
	if replaceNode != nil {
		if cur, ok := replaceNode.Leaf.(*NewSessionPane); ok {
			ns = cur
			ns.launching = true
			w.changed()
		} else if ap, ok := replaceNode.Leaf.(*AgentSessionPane); ok {
			oldAP = ap
		}
	} else {
		startMsg := i18n.T("gotta.op.starting_agent", preset.Name)
		if strings.HasPrefix(targetID, "ssh:") {
			startMsg = i18n.T("gotta.op.connecting_host", shortProjectEnvLabel(targetID))
		}
		demo := agentproto.NewDemoSession(agentproto.Snapshot{
			AgentID:   preset.ID,
			AgentName: preset.Name,
			Protocol:  preset.ProtocolBadge(),
			TargetID:  targetID,
			Cwd:       strings.TrimSpace(req.Cwd),
			Title:     req.InitialTitle,
			State:     agentproto.StateStarting,
			Activity:  startMsg,
			StartedAt: time.Now(),
		})
		placeholderPane = NewAgentSessionPane(w, demo, req)
		w.mountLaunchedPane(placeholderPane, "", "", mountOpts)
		if tb, n := w.tabOfPane(placeholderPane); tb != nil && n != nil {
			placeholderNode = n
		}
		w.changed()
	}

	setPlaceholderStatus := func(st agentproto.State, activity, errMsg string) {
		if placeholderPane == nil || placeholderPane.closed {
			return
		}
		placeholderPane.Sess = agentproto.NewDemoSession(agentproto.Snapshot{
			AgentID:   preset.ID,
			AgentName: preset.Name,
			Protocol:  preset.ProtocolBadge(),
			TargetID:  targetID,
			Cwd:       strings.TrimSpace(req.Cwd),
			Title:     req.InitialTitle,
			State:     st,
			Activity:  activity,
			Err:       errMsg,
			StartedAt: time.Now(),
		})
		placeholderPane.cachedSnapSess = nil
		w.changed()
	}

	exposeUI := targetID == "local" && settings.Current().Values().AgentExposeUIMCP
	exposeBrowser := settings.Current().Values().AgentExposeBrowserMCP
	if req.ExposeBrowserMCP != nil {
		exposeBrowser = *req.ExposeBrowserMCP
	}
	exposeBrowser = targetID == "local" && exposeBrowser
	mcpServers, claudeCfg, extraEnv := w.sessionMCPConfig(preset.ID, targetID, strings.TrimSpace(req.Cwd))
	var uiBridge *sessionUIBridge
	var browserBridge *sessionBrowserBridge
	claudeExtras := map[string]any{}
	if exposeUI || exposeBrowser {
		if hub := w.ensureMCPHub(); hub != nil {
			if exposeUI {
				uiBridge = newSessionUIBridge(w, hub)
				if desc, ok := hub.SessionMCPDescriptor("gotta-ui", uiBridge.sessionKey); ok {
					mcpServers = append(mcpServers, desc)
				}
				if preset.StructuredMode == "claude-stream" {
					if extraEntry, ok := hub.SessionClaudeMCPConfig(uiBridge.sessionKey); ok {
						claudeExtras["gotta-ui"] = extraEntry
					}
				}
			}
			if exposeBrowser {
				browserBridge = newSessionBrowserBridge(w, hub)
				if desc, ok := hub.SessionMCPDescriptor("gotta-browser", browserBridge.sessionKey); ok {
					mcpServers = append(mcpServers, desc)
				}
				if preset.StructuredMode == "claude-stream" {
					if extraEntry, ok := hub.SessionClaudeMCPConfig(browserBridge.sessionKey); ok {
						claudeExtras["gotta-browser"] = extraEntry
					}
				}
			}
			if len(claudeExtras) > 0 {
				if claudeCfg != "" {
					mcphub.CleanupClaudeMCPConfig(claudeCfg)
					claudeCfg = ""
				}
				if cfg, err := hub.WriteClaudeMCPConfigWithExtra(preset.ID, strings.TrimSpace(req.Cwd), false, claudeExtras); err == nil {
					claudeCfg = cfg
				}
			}
		}
	}

	rawCwd := strings.TrimSpace(req.Cwd)
	go func() {
		cwd := rawCwd
		homeDir := cachedHome
		var sshStarter agentproto.SSHExecStarter
		if strings.HasPrefix(targetID, "ssh:") {
			host := strings.TrimPrefix(targetID, "ssh:")
			sc, reused := w.pool().Acquire(host, "", nil)
			if reused && !sc.Connecting() && (!sc.Alive() || sc.Err() != nil) {
				_ = sc.Close()
				sc, _ = w.pool().Acquire(host, "", nil)
			}
			dialCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			derr := sc.Dial(dialCtx, nil)
			cancel()
			if derr != nil {
				if errors.Is(derr, sshconn.ErrAuthRequired) {
					w.post(func() {
						if ns != nil {
							ns.launching = false
						}
						if oldAP != nil {
							oldAP.resuming = false
							oldAP.pendingOp = ""
							oldAP.pendingLabel = ""
						}
						setPlaceholderStatus(agentproto.StateError, "", derr.Error())
						w.say(derr.Error())
						w.changed()
					})
					return
				}
			} else {
				sshStarter = sc
				if homeDir == "" && (cwd == "" || cwd == "~" || strings.HasPrefix(cwd, "~/")) {
					if h, herr := sc.Home(); herr == nil {
						homeDir = h
					}
				}
				if placeholderPane != nil {
					w.post(func() {
						setPlaceholderStatus(agentproto.StateStarting, i18n.T("gotta.op.starting_agent", preset.Name), "")
					})
				}
			}
		}
		if strings.HasPrefix(targetID, "ssh:") || strings.HasPrefix(targetID, "wsl:") {
			cwd = agentproto.ExpandPosixTilde(cwd, homeDir)
		}
		reqCopy := req
		if cwd != "" {
			reqCopy.Cwd = cwd
		}
		if strings.TrimSpace(reqCopy.Model) == "" &&
			strings.TrimSpace(reqCopy.ResumeSessionID) == "" &&
			!reqCopy.ContinueLatest &&
			preset.ID == "minimax" {
			if targetID == "local" || strings.HasPrefix(targetID, "wsl:") || sshStarter != nil {
				if spec, ok := agentcfg.FindSpec("minimax"); ok {
					if fsys, home, ferr := w.resolveTargetFSAndHome(targetID, homeDir); ferr == nil {
						if doc, lerr := agentcfg.Load(fsys, targetID, home, spec); lerr == nil && doc != nil {
							if dm := strings.TrimSpace(doc.DefaultModel); dm != "" {
								reqCopy.Model = dm
							}
						}
					}
				}
			}
		}
		if !reqCopy.Yolo &&
			strings.TrimSpace(reqCopy.ResumeSessionID) == "" &&
			!reqCopy.ContinueLatest &&
			preset.ID == "agy" {
			if targetID == "local" || strings.HasPrefix(targetID, "wsl:") || sshStarter != nil {
				if fsys, home, ferr := w.resolveTargetFSAndHome(targetID, homeDir); ferr == nil {
					if toolPerm, _ := readAgyDefaultPermission(fsys, home); strings.EqualFold(toolPerm, "always-proceed") || strings.EqualFold(toolPerm, "turbo") {
						reqCopy.Yolo = true
					}
				}
			}
		}

		if oldID := strings.TrimSpace(req.ReplaceKillDaemonAgentID); oldID != "" {
			kHost := strings.TrimSpace(req.ReplaceKillDaemonHost)
			if kHost == "" {
				kHost = "local"
			}
			if killCli := w.daemonClient(kHost); killCli != nil {
				kCtx, kCancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = killCli.KillAgent(kCtx, oldID)
				kCancel()
			}
		}

		// Auto-upgrade local MiniMax Code config so custom_provider models expose
		// thinking.effortOptions and reasoning: true in ACP.
		if targetID == "local" && strings.EqualFold(preset.ID, "minimax") {
			_, _ = agentcfg.EnsureMiniMaxCustomThinkingEffort(vfs.Local)
		}
		if targetID == "local" && flag.Lookup("test.v") == nil {
			w.StartGateway()
		}

		// Try launching via persistent gotta-daemon when enabled (local, WSL, or SSH),
		// falling back transparently to direct agentproto.NewSession if unavailable.
		var (
			sess          *agentproto.Session
			daemonHost    string
			daemonAgentID string
		)
		sv := settings.Current().Values()
		if sv.DaemonEnabled && os.Getenv("GOTTA_NO_DAEMON") == "" &&
			(targetID == "local" || strings.HasPrefix(targetID, "wsl:") || strings.HasPrefix(targetID, "ssh:")) {
			dHost := "local"
			dTarget := targetID
			if strings.HasPrefix(targetID, "ssh:") {
				dHost = strings.TrimPrefix(targetID, "ssh:")
				dTarget = "local"
			}
			dCli := w.daemonClient(dHost)
			if dCli == nil && dHost == "local" && flag.Lookup("test.v") == nil {
				dCtx, dCancel := context.WithTimeout(context.Background(), 6*time.Second)
				if c, cerr := daemon.EnsureLocal(dCtx, daemon.EnsureOpts{
					StateDir:   daemon.DefaultStateDir(),
					AutoResume: sv.DaemonAutoResume,
				}); cerr == nil {
					w.AttachDaemonClient("local", c)
					dCli = c
				}
				dCancel()
			} else if dCli == nil && dHost != "local" {
				dCtx, dCancel := context.WithTimeout(context.Background(), 20*time.Second)
				dCli = w.waitOrConnectRemoteDaemon(dCtx, dHost)
				dCancel()
			}
			if dCli != nil {
				cCtx, cCancel := context.WithTimeout(context.Background(), 30*time.Second)
				createReq := daemon.CreateAgentRequest{
					Label:           label,
					AgentID:         preset.ID,
					BinaryPath:      bin,
					TargetID:        dTarget,
					Cwd:             cwd,
					Yolo:            reqCopy.Yolo,
					InitialPrompt:   req.Prompt,
					InitialTitle:    req.InitialTitle,
					ResumeSessionID: req.ResumeSessionID,
					ContinueLatest:  req.ContinueLatest,
					Model:           reqCopy.Model,
					ThinkingLevel:   req.ThinkingLevel,
					ParentSessionID: req.ParentSessionID,
					PriorEntries:    req.PriorEntries,
					HandoffContext:  req.HandoffContext,
					HandoffNotice:   req.HandoffNotice,
					MCPServers:      mcpServers,
					ClaudeMCPConfig: claudeCfg,
					ExtraEnv:        extraEnv,
				}
				created, cerr := dCli.CreateAgent(cCtx, createReq)
				if cerr != nil && dHost != "local" && isSSHDisconnectedErr(cerr) {
					rCtx, rCancel := context.WithTimeout(context.Background(), 20*time.Second)
					if newCli := w.waitOrReconnectRemoteDaemon(rCtx, dHost, true); newCli != nil {
						dCli = newCli
						cCancel()
						cCtx, cCancel = context.WithTimeout(context.Background(), 30*time.Second)
						created, cerr = dCli.CreateAgent(cCtx, createReq)
					}
					rCancel()
				}
				if cerr != nil && req.FallbackFreshOnResumeErr && strings.TrimSpace(createReq.ResumeSessionID) != "" {
					// Recovery resume failed (e.g. session file not yet created after /clear):
					// retry fresh on the same daemon carrying prior entries + handoff context.
					fallbackReq := createReq
					if strings.TrimSpace(fallbackReq.HandoffNotice) == "" {
						fallbackReq.HandoffNotice = i18n.T("gotta.agent.resume_fallback_notice", preset.Name, createReq.ResumeSessionID)
					}
					fallbackReq.ResumeSessionID = ""
					fallbackReq.ContinueLatest = false
					if strings.TrimSpace(fallbackReq.HandoffContext) == "" && len(req.PriorEntries) > 0 {
						fallbackReq.HandoffContext = agentproto.BuildHandoffContext(agentproto.Snapshot{
							AgentID:   preset.ID,
							AgentName: preset.Name,
							Entries:   req.PriorEntries,
						})
					}
					created, cerr = dCli.CreateAgent(cCtx, fallbackReq)
				}
				cCancel()
				if cerr == nil && created != nil {
					aCtx, aCancel := context.WithTimeout(context.Background(), 10*time.Second)
					attached, _, aerr := dCli.AttachAgent(aCtx, created.Info.ID)
					if aerr != nil {
						if curCli := w.daemonClient(dHost); curCli != nil && curCli != dCli {
							attached, _, aerr = curCli.AttachAgent(aCtx, created.Info.ID)
							if aerr == nil && attached != nil {
								dCli = curCli
							}
						}
					}
					if aerr == nil && attached != nil {
						sess = attached
						daemonHost = dHost
						daemonAgentID = created.Info.ID
					} else {
						killCli := w.daemonClient(dHost)
						if killCli == nil {
							killCli = dCli
						}
						_ = killCli.KillAgent(aCtx, created.Info.ID)
					}
					aCancel()
				}
			}
		}

		var err error
		if sess == nil {
			directOpts := agentproto.SessionOpts{
				Agent:           preset,
				BinaryPath:      bin,
				TargetID:        targetID,
				Cwd:             cwd,
				Yolo:            reqCopy.Yolo,
				InitialPrompt:   req.Prompt,
				InitialTitle:    req.InitialTitle,
				ResumeSessionID: req.ResumeSessionID,
				ContinueLatest:  req.ContinueLatest,
				Model:           reqCopy.Model,
				ThinkingLevel:   req.ThinkingLevel,
				PriorEntries:    req.PriorEntries,
				HandoffContext:  req.HandoffContext,
				HandoffNotice:   req.HandoffNotice,
				SSHStarter:      sshStarter,
				MCPServers:      mcpServers,
				ClaudeMCPConfig: claudeCfg,
				ExtraEnv:        extraEnv,
			}
			sess, err = agentproto.NewSession(context.Background(), directOpts)
			if err != nil && req.FallbackFreshOnResumeErr && strings.TrimSpace(directOpts.ResumeSessionID) != "" {
				if strings.TrimSpace(directOpts.HandoffNotice) == "" {
					directOpts.HandoffNotice = i18n.T("gotta.agent.resume_fallback_notice", preset.Name, directOpts.ResumeSessionID)
				}
				directOpts.ResumeSessionID = ""
				directOpts.ContinueLatest = false
				if strings.TrimSpace(directOpts.HandoffContext) == "" && len(req.PriorEntries) > 0 {
					directOpts.HandoffContext = agentproto.BuildHandoffContext(agentproto.Snapshot{
						AgentID:   preset.ID,
						AgentName: preset.Name,
						Entries:   req.PriorEntries,
					})
				}
				sess, err = agentproto.NewSession(context.Background(), directOpts)
			}
		}
		if err != nil {
			if uiBridge != nil {
				uiBridge.Close()
			}
			if browserBridge != nil {
				browserBridge.Close()
			}
			if claudeCfg != "" {
				mcphub.CleanupClaudeMCPConfig(claudeCfg)
			}
			w.post(func() {
				if ns != nil {
					ns.launching = false
				}
				if oldAP != nil {
					oldAP.resuming = false
					oldAP.pendingOp = ""
					oldAP.pendingLabel = ""
				}
				setPlaceholderStatus(agentproto.StateError, "", err.Error())
				w.say(err.Error())
				w.changed()
			})
			return
		}
		if uiBridge != nil {
			uiBridge.BindSession(sess)
		}
		if placeholderPane != nil {
			w.post(func() {
				if placeholderPane.closed {
					if uiBridge != nil {
						uiBridge.Close()
					}
					if browserBridge != nil {
						browserBridge.Close()
					}
					if claudeCfg != "" {
						mcphub.CleanupClaudeMCPConfig(claudeCfg)
					}
					sess.Close()
					return
				}
				placeholderPane.Sess = sess
				placeholderPane.claudeMCPConfig = claudeCfg
				placeholderPane.uiBridge = uiBridge
				placeholderPane.browserBridge = browserBridge
				placeholderPane.cachedSnapSess = nil
				placeholderPane.cachedItems = nil
				placeholderPane.cachedItemsSess = nil
				placeholderPane.cachedItemsRev = 0
				clear(placeholderPane.cycleOpen)
				clear(placeholderPane.subGroupOpen)
				clear(placeholderPane.expanded)
				clear(placeholderPane.itemHeights)
				if cwd != "" && !strings.HasPrefix(cwd, "~") {
					placeholderPane.CwdDir = cwd
				}
				snap := sess.Snapshot()
				placeholderPane.prevNotifyState = snap.State
				placeholderPane.prevNotifyErr = snap.Err
				placeholderPane.bindSessionEvents()
				if placeholderNode != nil {
					placeholderNode.DaemonHost = daemonHost
					placeholderNode.DaemonAgentID = daemonAgentID
					if cwd != "" && !strings.HasPrefix(cwd, "~") {
						placeholderNode.DaemonCwd = cwd
						w.AddProject(targetID, cwd)
					}
				}
				if daemonAgentID != "" {
					w.refreshDaemonHost(daemonHost)
				}
				w.markStateDirty()
				w.changed()
			})
			return
		}
		pane := NewAgentSessionPane(w, sess, reqCopy)
		pane.claudeMCPConfig = claudeCfg
		pane.uiBridge = uiBridge
		pane.browserBridge = browserBridge
		w.post(func() {
			if ns != nil {
				ns.launching = false
			}
			mOpts := mountOpts
			mOpts.daemonAgentID = daemonAgentID
			if cwd != "" && !strings.HasPrefix(cwd, "~") {
				mOpts.projectDir = cwd
			}
			w.mountLaunchedPane(pane, daemonHost, "", mOpts)
			if daemonAgentID != "" {
				w.refreshDaemonHost(daemonHost)
			}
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

func formatTurnMetricsSummary(m *agentproto.TurnMetrics) (label, tooltip string) {
	if m == nil {
		return "", ""
	}
	var parts []string
	if m.TTFTMs > 0 {
		parts = append(parts, formatMetricDuration(m.TTFTMs))
	}
	if m.TPS > 0 {
		prefix := ""
		if m.TPSEstimated {
			prefix = "~"
		}
		parts = append(parts, fmt.Sprintf("%s%.0f t/s", prefix, m.TPS))
	}
	if len(parts) == 0 {
		return "", ""
	}
	label = strings.Join(parts, " · ")

	var lines []string
	if m.TTFTMs > 0 {
		lines = append(lines, fmt.Sprintf("%s: %s", i18n.T("gotta.metrics.ttft"), formatMetricDuration(m.TTFTMs)))
	}
	if m.FirstTextMs > 0 && m.FirstTextMs != m.TTFTMs {
		lines = append(lines, fmt.Sprintf("%s: %s", i18n.T("gotta.metrics.first_text"), formatMetricDuration(m.FirstTextMs)))
	}
	if m.TPS > 0 {
		if m.TPSEstimated {
			lines = append(lines, fmt.Sprintf("%s: ~%.1f tok/s (%s)", i18n.T("gotta.metrics.tps"), m.TPS, i18n.T("gotta.metrics.tps_est")))
		} else {
			lines = append(lines, fmt.Sprintf("%s: %.1f tok/s", i18n.T("gotta.metrics.tps"), m.TPS))
		}
	}
	if m.OutputTokens > 0 {
		lines = append(lines, fmt.Sprintf("%s: %s tok", i18n.T("gotta.metrics.output"), formatTokens(m.OutputTokens)))
	}
	if m.DurationMs > 0 {
		lines = append(lines, fmt.Sprintf("%s: %s", i18n.T("gotta.metrics.duration"), formatMetricDuration(m.DurationMs)))
	}
	if m.GenDurationMs > 0 {
		lines = append(lines, fmt.Sprintf("%s: %s", i18n.T("gotta.metrics.gen_time"), formatMetricDuration(m.GenDurationMs)))
	}
	if m.ToolDurationMs > 0 {
		lines = append(lines, fmt.Sprintf("%s: %s", i18n.T("gotta.metrics.tool_time"), formatMetricDuration(m.ToolDurationMs)))
	}
	if m.APIDurationMs > 0 {
		lines = append(lines, fmt.Sprintf("%s: %s", i18n.T("gotta.metrics.api_time"), formatMetricDuration(m.APIDurationMs)))
	}
	if m.HasCacheStats {
		lines = append(lines, fmt.Sprintf("%s: %d%%", i18n.T("gotta.metrics.cache_hit"), m.CacheHitPct))
	}
	if m.CostUSD > 0 {
		lines = append(lines, fmt.Sprintf("Cost: %s", formatCostUSD(m.CostUSD)))
	}
	if m.SampleTurns > 1 && m.AvgTPS > 0 {
		lines = append(lines, fmt.Sprintf("%s: %.1f tok/s (%d %s)", i18n.T("gotta.metrics.avg_tps"), m.AvgTPS, m.SampleTurns, i18n.T("gotta.metrics.turns")))
	}
	return label, strings.Join(lines, "\n")
}

func formatMetricDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	if ms < 60_000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
	}
	sec := ms / 1000
	return fmt.Sprintf("%dm%ds", sec/60, sec%60)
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
		AgentID:   "agy",
		AgentName: "Antigravity (agy)",
		Protocol:  "acp",
		TargetID:  "local",
		Cwd:       `E:\work\warp-go`,
		SessionID: "demo-acp-01",
		State:     agentproto.StateBlocked,
		Activity:  "Waiting approval: go test ./...",
		Mode:      "code",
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
		Metrics: &agentproto.TurnMetrics{
			TTFTMs:         820,
			FirstTextMs:    1240,
			DurationMs:     9400,
			GenDurationMs:  6200,
			ToolDurationMs: 3200,
			InputTokens:    4100,
			OutputTokens:   310,
			CacheReadTok:   2800,
			TPS:            50.0,
			CacheHitPct:    68,
			HasCacheStats:  true,
			AvgTPS:         47.5,
			SampleTurns:    3,
			Completed:      true,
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
				Timestamp:  time.Now().Add(-36 * time.Second),
				ToolName:   "bash",
				ToolKind:   "execute",
				ToolStatus: "completed",
				ToolDetail: "go test ./internal/agentproto -run TestTransport",
			},
			{
				ID:        "th-2",
				Kind:      agentproto.EntryThought,
				Timestamp: time.Now().Add(-32 * time.Second),
				Text:      "Checking transport_windows.go lines 1-64 to confirm CreateNoWindow flags match ConPTY expectations.",
			},
			{
				ID:         "tc-2",
				Kind:       agentproto.EntryToolCall,
				Timestamp:  time.Now().Add(-28 * time.Second),
				ToolName:   "read_file",
				ToolKind:   "read",
				ToolStatus: "completed",
				ToolDetail: "internal/agentproto/transport_windows.go:1-64",
			},
			{
				ID:        "a-1",
				Kind:      agentproto.EntryAssistant,
				Timestamp: time.Now().Add(-18 * time.Second),
				Text:      "### Windows Shim Fix Summary\n\nFound **root cause** in `internal/agentproto/transport_windows.go:1-64`. `.cmd` shims now launch cleanly via `cmd.exe /d /c` per https://agentclientprotocol.com :\n\n- [x] Hidden console flags (`0x08000000`) applied\n- [ ] Verify full `agentproto` test suite (`driver_acp.go`)\n\n| Module | Protocol | Status |\n| --- | --- | --- |\n| `driver_acp.go` | ACP JSON-RPC | Ready |\n| `driver_pi.go` | Pi RPC | Ready |\n\n```go\nif strings.EqualFold(ext, \".cmd\") || strings.EqualFold(ext, \".bat\") {\n    return exec.CommandContext(ctx, \"cmd.exe\", append([]string{\"/d\", \"/c\"}, argv...)...)\n}\n```",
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

// OpenAGUIDemo opens a showcase session demonstrating native AG-UI Generative UI
// cards, interactive form, activity/subagent card, editable approval card, and
// the independent right-side Shared State drawer (scene hook).
func (w *Workspace) OpenAGUIDemo() {
	sess := agentproto.NewDemoSession(agentproto.Snapshot{
		AgentID:   "agy",
		AgentName: "Antigravity (agy)",
		Protocol:  "ACP",
		TargetID:  "local",
		Cwd:       `E:\work\warp-go`,
		State:     agentproto.StateBlocked,
		Activity:  "Waiting for release confirmation",
		Capabilities: agentproto.Capabilities{
			Permission:    agentproto.PermissionToggle,
			Models:        true,
			Thinking:      true,
			Modes:         true,
			GenerativeUI:  true,
			SharedState:   true,
			FrontendTools: true,
			Subagents:     true,
		},
		Usage: agentproto.Usage{
			Model:         "gemini-2.5-pro",
			ContextTokens: 48200,
			ContextPct:    24,
		},
		ContextWindow: 200000,
		Entries: []agentproto.Entry{
			{ID: "u-1", Kind: agentproto.EntryUser, Text: "帮我规划 v0.2.0-beta.2 发布并生成交互确认卡。"},
			{
				ID:   "wdg-1",
				Kind: agentproto.EntryWidget,
				Widget: &agentproto.WidgetSpec{
					ID:       "rel-matrix",
					Title:    "发布检查矩阵",
					Subtitle: "由 gotta-ui 原生渲染（零 WebView）",
					Tone:     "success",
					Status:   "active",
					Nodes: []agentproto.WidgetNode{
						{
							ID:   "m1",
							Type: agentproto.WidgetMetricRow,
							Metrics: []agentproto.WidgetMetric{
								{Label: "单测通过", Value: "30/30", Tone: "success"},
								{Label: "Vet 告警", Value: "0", Tone: "success"},
								{Label: "缓存命中", Value: "87%", Delta: "+14%", Tone: "info"},
							},
						},
						{
							ID:    "t1",
							Type:  agentproto.WidgetTable,
							Title: "受影响模块",
							Columns: []agentproto.WidgetColumn{
								{Key: "file", Label: "文件", Kind: "file"},
								{Key: "role", Label: "变更"},
								{Key: "status", Label: "状态", Kind: "badge"},
							},
							Rows: []map[string]string{
								{"file": "internal/workspace/widgetcard.go", "role": "8 种原生组件", "status": "通过"},
								{"file": "internal/workspace/statepanel.go", "role": "共享状态抽屉", "status": "通过"},
								{"file": "internal/workspace/ui_bridge.go", "role": "gotta-ui 桥接", "status": "就绪"},
							},
						},
					},
				},
			},
			{
				ID:   "wdg-2",
				Kind: agentproto.EntryWidget,
				Widget: &agentproto.WidgetSpec{
					ID:       "rel-form",
					Title:    "确认发布参数",
					Subtitle: "提交后直接回传给当前本地 CLI",
					Tone:     "info",
					Status:   "active",
					Nodes: []agentproto.WidgetNode{
						{
							ID:          "f1",
							Type:        agentproto.WidgetForm,
							SubmitLabel: "确认继续",
							CancelLabel: "取消",
							Fields: []agentproto.WidgetField{
								{Name: "channel", Label: "发布渠道", Kind: "radio", Default: "Beta", Options: []string{"Beta", "Stable"}},
								{Name: "tag", Label: "版本号", Kind: "text", Default: "v0.2.0-beta.2", Required: true},
								{Name: "bundle_hc", Label: "附带 Bundled herdr core", Kind: "checkbox", Default: "true"},
							},
						},
					},
				},
			},
			{
				ID:   "act-1",
				Kind: agentproto.EntryActivity,
				Activity: &agentproto.ActivityCard{
					ID:     "sub-verifier",
					Kind:   "subagent",
					Title:  "子代理: verifier",
					Status: "done",
					Detail: "已完成协议单测与安装包校验",
					Steps: []agentproto.WidgetStep{
						{Title: "校验 RFC 6902 JSON Patch", Status: "done"},
						{Title: "校验 per-session MCP 隔离", Status: "done"},
					},
				},
			},
			{
				ID:         "ap-edit",
				Kind:       agentproto.EntryApproval,
				ApprovalID: "perm-edit-1",
				ToolName:   "run_command",
				RiskLevel:  agentproto.RiskMedium,
				Command:    "go test -v ./internal/agentproto ./internal/mcphub",
				Text:       "运行核心协议与 MCP 桥接测试？",
			},
		},
	})
	sess.SetSharedStateSnapshot(map[string]any{
		"channel": "beta",
		"tag":     "v0.2.0-beta.2",
		"dry_run": false,
		"tasks": []any{
			map[string]any{"title": "更新版本号", "done": true},
			map[string]any{"title": "编译 Windows NSIS", "done": true},
			map[string]any{"title": "上传 GitHub Release", "done": false},
		},
	})
	_, _ = sess.PatchSharedState([]agentproto.JSONPatchOp{
		{Op: "replace", Path: "/tasks/2/done", Value: true},
	}, true)
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "agy",
		Cwd:      `E:\work\warp-go`,
		Label:    "AG-UI Demo",
	})
	w.pushTabIn(pane, "AG-UI Demo", w.curSpaceKey())
	w.OpenStateDrawer()
}

// OpenCodexFeaturesDemo opens a realistic demo tab showcasing Codex 0.179.0
// slash commands, $ skills/plugins/apps, goal pill, subagent, BTW, review & hook cards.
func (w *Workspace) OpenCodexFeaturesDemo() {
	snap := agentproto.Snapshot{
		AgentID:   "codex",
		AgentName: "Codex",
		Protocol:  "codex-rpc",
		TargetID:  "local",
		Cwd:       `E:\work\warp-go`,
		SessionID: "01a29e6f-653f-7ab2",
		State:     agentproto.StateIdle,
		Goal:      "Complete Codex 0.179.0 slash, $ skill/plugin & subagent UI",
		Capabilities: agentproto.Capabilities{
			Permission:      agentproto.PermissionUnifiedMode,
			Models:          true,
			Thinking:        true,
			Modes:           true,
			FastMode:        true,
			MultimodalImage: true,
			Compact:         true,
			Clear:           true,
			Resume:          true,
			Steer:           true,
			Subagents:       true,
			Fork:            true,
			Review:          true,
			Goal:            true,
			Revert:          true,
			ShellCmd:        true,
			SideQuestion:    true,
			Skills:          true,
			Plugins:         true,
		},
		AvailableCommands: []agentproto.SlashCommand{
			{Name: "swarm", Description: "Coordinate parallel worker agents on the shared board", Kind: "agent", ArgsHint: "<task>"},
			{Name: "teamwork", Description: "Run a multi-agent engineering team", Kind: "agent", ArgsHint: "<goal>"},
			{Name: "boost", Description: "Deep thinking, strategic planning & rigorous verification", Kind: "agent", ArgsHint: "<prompt>"},
			{Name: "plan", Description: "Step-by-step interactive planning mode", Kind: "agent", ArgsHint: "<task>"},
			{Name: "grill-me", Description: "Interactive design interview to align requirements", Kind: "agent"},
			{Name: "schedule", Description: "Schedule a one-shot timer or recurring cron", Kind: "agent", ArgsHint: "<spec>"},
			{Name: "browser", Description: "Operate a web browser to test live UI", Kind: "agent", ArgsHint: "<url|task>"},
			{Name: "learn", Description: "Persist corrections for future tasks", Kind: "agent"},
			{Name: "usage", Description: "Show model quota & token usage", Kind: "agent"},
			{Name: "ext:lint", Description: "Run Pi lint extension", Kind: "extension"},
			{Name: "skill:deploy", Description: "Pi deploy helper skill", Kind: "skill"},
		},
		AvailableMentions: []agentproto.SlashCommand{
			{Name: "mygo-maintenance", DisplayName: "MyGo Maintenance", Description: "Maintain Go apps on github.com/egoist/mygo", Kind: "skill", Prefix: "$", Path: `E:\work\warp-go\.agents\skills\mygo-maintenance\SKILL.md`},
			{Name: "cloudbase", DisplayName: "CloudBase", Description: "Develop, deploy & debug CloudBase projects", Kind: "skill", Prefix: "$", Path: `C:\Users\wangs\.agents\skills\cloudbase\SKILL.md`},
			{Name: "linear", DisplayName: "Linear", Description: "Manage issues, cycles & specs", Kind: "plugin", Prefix: "$", Path: "plugin://linear@official"},
			{Name: "github", DisplayName: "GitHub", Description: "PRs, reviews & Actions workflows", Kind: "app", Prefix: "$", Path: "app://github"},
		},
		Entries: []agentproto.Entry{
			{ID: "u1", Kind: agentproto.EntryUser, Text: "Use $mygo-maintenance to audit driver_codex.go and verify /btw and subagent cards."},
			{
				ID:   "sub-1",
				Kind: agentproto.EntryActivity,
				Activity: &agentproto.ActivityCard{
					ID:        "sub-codex-1",
					Kind:      "subagent",
					Title:     "Audit Codex 0.179.0 RPC schema",
					Role:      "spawnAgent",
					Model:     "qwen38-flash-next-tp1",
					Effort:    "high",
					Prompt:    "Verify thread/fork(ephemeral:true) requires excludeTurns:true and check UserInput skill/mention types.",
					Output:    "Confirmed: ephemeral thread/fork requires excludeTurns:true; skill and mention both require name/path/type.",
					Status:    "done",
					ThreadIDs: []string{"01a29e6f-c844-7c61", "01a29e6f-9b21-40aa"},
					Steps: []agentproto.WidgetStep{
						{Title: "Check ThreadForkParams.json", Status: "done"},
						{Title: "Verify live thread/compact/start", Status: "done"},
						{Title: "Check TurnStartParams UserInput", Status: "done"},
					},
				},
			},
			{
				ID:   "btw-1",
				Kind: agentproto.EntryActivity,
				Activity: &agentproto.ActivityCard{
					ID:     "btw-demo-1",
					Kind:   "btw",
					Title:  "BTW",
					Prompt: "Does thread/fork alter the main conversation turn?",
					Output: "No. Ephemeral fork creates an isolated read-only thread (excludeTurns: true) and streams answers strictly into this side card.",
					Status: "done",
				},
			},
			{
				ID:   "rev-1",
				Kind: agentproto.EntryActivity,
				Activity: &agentproto.ActivityCard{
					ID:     "rev-demo-1",
					Kind:   "review",
					Title:  "Reviewing uncommittedChanges",
					Status: "running",
					Detail: "Checking internal/agentproto & internal/workspace",
				},
			},
			{
				ID:   "hk-1",
				Kind: agentproto.EntryActivity,
				Activity: &agentproto.ActivityCard{
					ID:     "hk-demo-1",
					Kind:   "hook",
					Title:  "PostToolUse · repo",
					Status: "done",
					Detail: "18ms · passed",
				},
			},
		},
	}
	sess := agentproto.NewDemoSession(snap)
	pane := NewAgentSessionPane(w, sess, LaunchAgentRequest{
		TargetID: "local",
		AgentID:  "codex",
		Cwd:      `E:\work\warp-go`,
		Label:    "Codex 0.179 Demo",
	})
	w.pushTabIn(pane, "Codex 0.179 Demo", w.curSpaceKey())
}

// ToggleProjectsActiveOnlyForScene toggles the Projects active-only filter from scene hooks.
func (w *Workspace) ToggleProjectsActiveOnlyForScene(on bool) {
	w.projectsActiveOnly = on
	w.changed()
}

// MarkActiveAgentWorkingForScene flips the active demo agent session to Working so
// screenshots can show the active-only filter and iconified status bar badge.
func (w *Workspace) MarkActiveAgentWorkingForScene() {
	if ap := w.focusedAgentPane(); ap != nil && ap.Sess != nil {
		snap := ap.Sess.Snapshot()
		snap.State = agentproto.StateWorking
		snap.Activity = "Running tests"
		ap.Sess = agentproto.NewDemoSession(snap)
	}
	w.changed()
}

type lightboxState struct {
	img    agentproto.ImageBlock
	src    ui.ImageSource
	scale  float32 // 0 = fit-to-window; >0 = explicit zoom multiplier
	scroll ui.ScrollState
}

type resolvedFileRef struct {
	abs string
	ok  bool
}

func (p *AgentSessionPane) isLocalFileTarget() bool {
	return !strings.HasPrefix(p.TargetID, "ssh:")
}

func (p *AgentSessionPane) chatFileChipMenu(m *ui.Menu, fileAbs string, fileLine, fileCol int) {
	if m.Item(i18n.T("gotta.chat.open_file")).Chosen() {
		p.openChatFile(fileAbs, fileLine, fileCol)
	}
	if p.W != nil && m.Item(i18n.T("gotta.chat.locate_in_files")).Chosen() {
		p.W.RevealPathInExplorer(p.TargetID, fileAbs)
	}
	if p.isLocalFileTarget() && p.W != nil {
		if m.Item(i18n.T("gotta.chat.open_path")).Chosen() {
			p.W.revealLocalPath(fileAbs)
		}
	}
	if m.Item(i18n.T("gotta.chat.copy_path")).Chosen() {
		p.copyText(fileAbs)
	}
}

func (p *AgentSessionPane) mdCallbacks() mdCallbacks {
	var revealPathFn func(string)
	if p.isLocalFileTarget() {
		revealPathFn = func(abs string) {
			if p.W != nil {
				p.W.revealLocalPath(abs)
			}
		}
	}
	return mdCallbacks{
		cwd:       p.CWD(),
		copyText:  p.copyText,
		quoteText: p.quoteToPrompt,
		openURL: func(u string) {
			if p.W != nil {
				p.W.openExternalURL(u)
			}
		},
		openFile: p.openChatFile,
		locateInFiles: func(abs string) {
			if p.W != nil {
				p.W.RevealPathInExplorer(p.TargetID, abs)
			}
		},
		revealPath: revealPathFn,
		openImage:  p.openLightbox,
		resolveRef: p.resolveChatFileRef,
		w:          p.W,
	}
}

func (p *AgentSessionPane) quoteToPrompt(text string) {
	t := strings.TrimSpace(text)
	if t == "" {
		return
	}
	r := []rune(t)
	if len(r) > 360 {
		t = string(r[:359]) + "…"
	}
	lines := strings.Split(strings.ReplaceAll(t, "\r\n", "\n"), "\n")
	for i := range lines {
		lines[i] = "> " + lines[i]
	}
	quoted := strings.Join(lines, "\n")
	if strings.TrimSpace(p.Prompt) == "" {
		p.Prompt = quoted + "\n\n"
	} else {
		p.Prompt = strings.TrimRight(p.Prompt, "\n") + "\n\n" + quoted + "\n"
	}
	p.wantFocus = true
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) openLightbox(ib agentproto.ImageBlock, src ui.ImageSource) {
	if src == nil {
		return
	}
	p.lightboxImg = &lightboxState{img: ib, src: src}
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) adjustLightboxZoom(delta float32) {
	if p.lightboxImg == nil {
		return
	}
	cur := p.lightboxImg.scale
	if cur <= 0 {
		cur = 1.0
	}
	cur += delta
	if cur < 0.25 {
		cur = 0.25
	}
	if cur > 4.0 {
		cur = 4.0
	}
	p.lightboxImg.scale = cur
	if p.W != nil {
		p.W.changed()
	}
}

// OpenLightboxForScene opens the lightbox overlay for the first decoded image in the session (scenes/tests).
func (p *AgentSessionPane) OpenLightboxForScene() {
	if p.Sess == nil {
		return
	}
	for _, ent := range p.Sess.Snapshot().Entries {
		for _, ib := range ent.Images {
			var u *ui.Theme
			if p.W != nil {
				if ct := p.W.CurrentTheme(); ct != nil {
					u = ct.UI()
				}
			}
			if cached := p.imgCache.resolve(ib, p.CWD(), u, nil); cached != nil && cached.src != nil {
				p.openLightbox(ib, cached.src)
				return
			}
		}
	}
}

// SetPromptForScene updates the composer draft text (scenes/tests).
func (p *AgentSessionPane) SetPromptForScene(s string) {
	p.Prompt = s
	p.wantFocus = true
	if p.W != nil {
		p.W.changed()
	}
}

// SubmitPromptForScene populates the composer draft and submits it through the
// standard composer send path (scenes/tests).
func (p *AgentSessionPane) SubmitPromptForScene(s string) {
	if strings.TrimSpace(s) != "" {
		p.Prompt = s
	}
	p.submitOrRunCommand()
	if p.W != nil {
		p.W.changed()
	}
}

// ExpandWorkCycleForScene expands the first completed work cycle in the timeline (scenes/tests).
func (p *AgentSessionPane) ExpandWorkCycleForScene() {
	if p.Sess == nil {
		return
	}
	for _, it := range groupTimelineItems(p.Sess.Snapshot().Entries, p.Sess.Snapshot().State) {
		if it.cycle != nil {
			p.cycleOpen[it.cycle.id] = true
			for _, sg := range it.cycle.subGroups {
				p.subGroupOpen[sg.id] = true
			}
			break
		}
	}
	p.stickyBottom = false
	p.scroll.Y = 0
	if p.W != nil {
		p.W.changed()
	}
}

// OpenAttachDemoForScene populates the composer attachment strip with a sample pasted image
// and a @file reference chip for screenshot inspection.
func (p *AgentSessionPane) OpenAttachDemoForScene() {
	const tinyPNGSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="96" height="96"><rect width="96" height="96" rx="14" fill="#1E293B"/><circle cx="48" cy="40" r="16" fill="#4D9BF5"/><rect x="20" y="64" width="56" height="12" rx="6" fill="#34D399"/></svg>`
	p.attachments = nil
	p.attachRawBytes("pasted-preview.svg", "image/svg+xml", []byte(tinyPNGSVG))
	p.attachLocalFiles([]string{"internal/agentproto/driver_acp.go"})
	if p.W != nil {
		p.W.changed()
	}
}

func (p *AgentSessionPane) renderLightboxOverlay(c *ui.Context, u *ui.Theme) {
	lb := p.lightboxImg
	if lb == nil || lb.src == nil {
		return
	}
	c.OnWindowShortcut(0, ui.KeyEscape, func() {
		p.lightboxImg = nil
		p.wantFocus = true
		if p.W != nil {
			p.W.changed()
		}
	})
	winW, winH := c.Size()
	if winW <= 0 {
		winW = 1040
	}
	if winH <= 0 {
		winH = 680
	}
	iw, ih := ui.ImageSize(lb.src)
	if iw <= 0 || ih <= 0 {
		iw, ih = 480, 240
	}
	var dw, dh float32
	if lb.scale <= 0 {
		maxW := winW * 0.84
		maxH := winH * 0.74
		if maxW < 180 {
			maxW = 180
		}
		if maxH < 140 {
			maxH = 140
		}
		sc := float32(1)
		// Allow upscaling small vector diagrams up to 2.2x so click-to-zoom actually enlarges them!
		fitScale := maxW / iw
		if sh := maxH / ih; sh < fitScale {
			fitScale = sh
		}
		if fitScale > 2.4 {
			fitScale = 2.4
		}
		if fitScale < 0.2 {
			fitScale = 0.2
		}
		sc = fitScale
		dw, dh = iw*sc, ih*sc
	} else {
		dw, dh = iw*lb.scale, ih*lb.scale
	}

	ui.Overlay(c, func() {
		backdrop := ui.Box(c).Key("lightbox-backdrop").Fill().Background(ui.RGBA(0, 0, 0, 0.84)).
			Transition(ui.ElementTransition{
				Animation:    &animFade,
				ExitDuration: 120 * time.Millisecond,
				Colors:       true,
				Enter:        &ui.Motion{Opacity: 0},
				Exit:         &ui.Motion{Opacity: 0},
			})
		backdrop.OnClick(func() {
			p.lightboxImg = nil
			p.wantFocus = true
			if p.W != nil {
				p.W.changed()
			}
		}).Children(func() {
			ui.Column(c).Fill().Padding(20, 28).Gap(12).AlignItems(ui.Center).Children(func() {
				// Top control bar (OnClick absorbs clicks on bar background without dismissing backdrop; child buttons handle their own OnClick).
				bar := ui.Row(c).Key("lightbox-bar").FillWidth().MaxWidth(920).Height(38).Padding(0, 12).Gap(8).
					Radius(10).Background(theme.ComposerBg(u)).Border(1, theme.CardBorder(u)).
					AlignItems(ui.Center).Unselectable().Transition(modalCardTransition())
				bar.OnClick(func() {}).Children(func() {
					title := strings.TrimSpace(lb.img.Alt)
					if title == "" {
						title = strings.TrimSpace(lb.img.Path)
					}
					if title == "" {
						title = strings.TrimSpace(lb.img.URL)
					}
					if title == "" {
						title = "Image"
					}
					ui.Text(c, title).FontSize(fonts.Scale(fonts.SizeBadge)).FontWeight(600).
						TextColor(u.Text).Grow(1).MinWidth(80).SingleLine().Ellipsis("…")
					ui.Text(c, fmt.Sprintf("%d×%d", int(iw), int(ih))).Font(fonts.Family).
						FontSize(fonts.Scale(fonts.SizeBadge - 1)).TextColor(u.TextMuted).SingleLine().Shrink(0)

					zoomPill := func(lbl, accLbl string, active bool, fn func()) {
						btn := ui.Row(c).Height(24).Padding(0, 8).Radius(6).AlignItems(ui.Center).
							Cursor(ui.CursorPointer).Shrink(0)
						if accLbl != "" {
							btn = btn.Label(accLbl)
						}
						fg := u.TextMuted
						if active {
							btn = btn.Background(theme.PillActive(u)).Border(1, theme.PillActiveBorder(u))
							fg = u.Accent
						} else if btn.Hovered() {
							btn = btn.Background(theme.PillHover(u))
							fg = u.Text
						}
						btn.OnClick(fn).Children(func() {
							ui.Text(c, lbl).FontSize(fonts.Scale(fonts.SizeBadge - 1)).
								FontWeight(600).TextColor(fg).SingleLine()
						})
					}

					zoomPill(i18n.T("gotta.chat.zoom_fit"), "", lb.scale <= 0, func() {
						lb.scale = 0
						if p.W != nil {
							p.W.changed()
						}
					})
					zoomPill("−", "Zoom out", false, func() { p.adjustLightboxZoom(-0.25) })
					zoomPill("100%", "", lb.scale == 1.0, func() {
						lb.scale = 1.0
						if p.W != nil {
							p.W.changed()
						}
					})
					zoomPill("+", "Zoom in", false, func() { p.adjustLightboxZoom(0.25) })

					srcRef := strings.TrimSpace(lb.img.Path)
					if srcRef == "" {
						srcRef = strings.TrimSpace(lb.img.URL)
					}
					if srcRef != "" {
						zoomPill(i18n.T("gotta.proto.copy"), "", false, func() { p.copyText(srcRef) })
					}
					if lb.img.URL != "" && ui.SafeToOpen(lb.img.URL) && p.W != nil {
						zoomPill(i18n.T("gotta.chat.open_external"), "", false, func() {
							p.W.openExternalURL(lb.img.URL)
						})
					}

					cls := ui.Row(c).Size(24, 24).Radius(6).Justify(ui.Center).AlignItems(ui.Center).
						Cursor(ui.CursorPointer).Shrink(0)
					if cls.Hovered() {
						cls = cls.Background(theme.PillHover(u))
					}
					cls.OnClick(func() {
						p.lightboxImg = nil
						p.wantFocus = true
						if p.W != nil {
							p.W.changed()
						}
					}).Children(func() {
						ui.Icon(c, icons.Close).Size(12, 12).TextColor(u.TextMuted)
					})
				})

				// Main image preview container
				ui.Scroll(c).TrackScroll(&lb.scroll).Grow(1).FillWidth().Children(func() {
					ui.Row(c).FillWidth().Justify(ui.Center).AlignItems(ui.Center).Padding(12, 12).Children(func() {
						frame := ui.Box(c).Key("lightbox-frame").Padding(8, 8).Radius(12).Background(theme.ComposerBg(u)).
							Border(1, theme.CardBorder(u)).Shadow(0, 16, 48, 0, ui.RGBA(0, 0, 0, 0.55)).
							Cursor(ui.CursorPointer).Transition(modalCardTransition())
						frame.OnClick(func() {
							if lb.scale <= 0 {
								lb.scale = 1.0
							} else {
								lb.scale = 0
							}
							if p.W != nil {
								p.W.changed()
							}
						}).Children(func() {
							ui.Image(c, lb.src).Size(dw, dh).Radius(6)
						})
					})
				})
			})
		})
	})
}

func (p *AgentSessionPane) resolveChatFileRef(raw string) (absPath string, line, col int, ok bool) {
	rel, ln, c, parsed := parseFileRef(raw)
	if !parsed {
		return "", 0, 0, false
	}
	cwd := p.CWD()
	if cwd != p.fileRefCwd || p.fileRefCache == nil {
		p.fileRefCwd = cwd
		p.fileRefCache = map[string]resolvedFileRef{}
	}
	if cached, found := p.fileRefCache[rel]; found {
		return cached.abs, ln, c, cached.ok
	}

	res := resolvedFileRef{}
	switch {
	case strings.HasPrefix(p.TargetID, "ssh:"):
		// Never run synchronous SSH stats on the UI thread; accept well-formed workspace-relative,
		// absolute, or home-relative (~/) paths and resolve them off-thread on click.
		cleaned := strings.ReplaceAll(rel, `\`, `/`)
		switch {
		case cleaned == "~" || strings.HasPrefix(cleaned, "~/"):
			res.abs = cleaned
			res.ok = true
		case strings.HasPrefix(cleaned, "/"):
			res.abs = vfs.Posix.Clean(cleaned)
			res.ok = true
		case cwd != "":
			res.abs = vfs.Posix.Join(cwd, cleaned)
			res.ok = true
		}
	case strings.HasPrefix(p.TargetID, "wsl:"):
		distro := strings.TrimPrefix(p.TargetID, "wsl:")
		cand := strings.ReplaceAll(rel, `\`, `/`)
		if strings.HasPrefix(cand, "//") {
			cand = vfs.Posix.Clean(cand)
		} else if strings.HasPrefix(cand, "/") && distro != "" {
			cand = vfs.Posix.Clean("//wsl.localhost/" + distro + cand)
		} else if cwd != "" {
			cand = vfs.Posix.Join(cwd, cand)
		}
		if _, err := vfs.Posix.Stat(cand); err == nil {
			res.abs = cand
			res.ok = true
		}
	default:
		cand := filepath.FromSlash(rel)
		if !filepath.IsAbs(cand) {
			if cwd != "" {
				cand = filepath.Join(cwd, cand)
			} else {
				cand = filepath.Clean(cand)
			}
		}
		if _, err := os.Stat(cand); err == nil {
			res.abs = filepath.Clean(cand)
			res.ok = true
		} else if !strings.ContainsAny(rel, `/\`) && p.W != nil {
			// Check already-loaded explorer entries in memory for bare filenames like "driver_acp.go".
			if exp := p.W.Explorer(); exp != nil && exp.tree != nil {
				for _, te := range exp.tree.Visible() {
					if !te.Dir && strings.EqualFold(filepath.Base(te.Path), rel) {
						res.abs = te.Path
						res.ok = true
						break
					}
				}
			}
		}
	}
	p.fileRefCache[rel] = res
	return res.abs, ln, c, res.ok
}

func (p *AgentSessionPane) openChatFile(absPath string, line, col int) {
	if p.W == nil || strings.TrimSpace(absPath) == "" {
		return
	}
	w := p.W
	targetID := p.TargetID
	switch {
	case strings.HasPrefix(targetID, "wsl:") || strings.HasPrefix(absPath, "//"):
		if fi, err := vfs.Posix.Stat(absPath); err == nil && fi.Dir {
			w.OpenProjectInExplorer(targetID, absPath)
			return
		}
		if err := w.OpenPathFS(vfs.Posix, absPath, line, col); err != nil {
			w.say(err.Error())
		}
	case strings.HasPrefix(targetID, "ssh:"):
		host := strings.TrimPrefix(targetID, "ssh:")
		if host == "" {
			return
		}
		// Prefer an already-connected explorer SSHFS on the UI thread when alive;
		// otherwise dial/verify off-thread so we never hit "ssh: not connected" or
		// open a broken error editor tab for directories or non-existent paths.
		var liveFS vfs.FS
		if w.testSSHFSFn == nil {
			if exp := w.Explorer(); exp != nil {
				if sh, ok := exp.fsys.(*vfs.SSHFS); ok && sh.Host == host && sh.Backend != nil && sh.Backend.Alive() {
					liveFS = sh
				}
			}
		}
		knownHome := w.knownHomeForTarget(targetID)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			fsys := liveFS
			if fsys == nil {
				var err error
				fsys, err = w.ensureConnectedSSHFS(ctx, host)
				if err != nil {
					w.post(func() { w.say(err.Error()) })
					return
				}
			}
			target := absPath
			if target == "~" || strings.HasPrefix(target, "~/") {
				home := ""
				if sh, ok := fsys.(*vfs.SSHFS); ok {
					if h, herr := sh.Home(); herr == nil && strings.TrimSpace(h) != "" {
						home = strings.TrimSpace(h)
					}
				}
				if home == "" {
					home = knownHome
				}
				if home != "" {
					if target == "~" {
						target = home
					} else {
						target = vfs.Posix.Clean(vfs.Posix.Join(home, strings.TrimPrefix(target, "~/")))
					}
				}
			}
			fi, statErr := fsys.Stat(target)
			if statErr != nil {
				// If a pooled backend died right before Stat, retry once with a fresh connection.
				if sh, ok := fsys.(*vfs.SSHFS); ok && sh.Backend != nil && !sh.Backend.Alive() {
					if retryFS, rerr := w.ensureConnectedSSHFS(ctx, host); rerr == nil && retryFS != nil {
						fsys = retryFS
						fi, statErr = fsys.Stat(target)
					}
				}
			}
			if statErr != nil {
				msg := statErr.Error()
				w.post(func() { w.say(msg) })
				return
			}
			if fi.Dir {
				w.post(func() { w.OpenProjectInExplorer(targetID, target) })
				return
			}
			w.post(func() {
				if err := w.OpenPathFS(fsys, target, line, col); err != nil {
					w.say(err.Error())
				}
			})
		}()
	default:
		if fi, err := os.Stat(absPath); err == nil && fi.IsDir() {
			w.OpenProjectInExplorer("local", absPath)
			return
		}
		if err := w.OpenPathFS(vfs.Local, absPath, line, col); err != nil {
			w.say(err.Error())
		}
	}
}

func shortToolFileLabel(absPath, cwd string, line int) string {
	lbl := absPath
	if cwd != "" {
		if rel, err := filepath.Rel(cwd, absPath); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
			lbl = filepath.ToSlash(rel)
		}
	}
	if line > 0 {
		lbl += fmt.Sprintf(":%d", line)
	}
	return lbl
}
