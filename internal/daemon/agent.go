package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"gotta/internal/agentcli"
	"gotta/internal/agentproto"
)

type agentSessionFactory func(ctx context.Context, opts agentproto.SessionOpts) (*agentproto.Session, error)

// SetAgentSessionFactory overrides the factory used by agent.create (intended for tests).
func (s *Server) SetAgentSessionFactory(fn func(ctx context.Context, opts agentproto.SessionOpts) (*agentproto.Session, error)) {
	s.mu.Lock()
	s.newAgentSessionFn = fn
	s.mu.Unlock()
}

type daemonAgent struct {
	srv       *Server
	id        string
	agentID   string
	targetID  string
	createdAt time.Time
	sess      *agentproto.Session

	mu            sync.Mutex
	label         string
	attached      int
	subNext       uint64
	subs          map[uint64]chan agentproto.Snapshot
	lastState     agentproto.State
	lastApproval  bool
	lastTitle     string
	lastEmit      time.Time
	closed        bool
	exited        bool
	exitBroadcast bool
}

func newDaemonAgent(srv *Server, id, label, agentID, targetID string, sess *agentproto.Session) *daemonAgent {
	snap := sess.Snapshot()
	da := &daemonAgent{
		srv:          srv,
		id:           id,
		agentID:      agentID,
		targetID:     targetID,
		createdAt:    time.Now().UTC(),
		sess:         sess,
		label:        strings.TrimSpace(label),
		subs:         map[uint64]chan agentproto.Snapshot{},
		lastState:    snap.State,
		lastApproval: snap.PendingApproval != nil,
		lastTitle:    snap.Title,
	}
	sess.OnChange(da.handleChange)
	sess.OnExit(da.handleExit)
	return da
}

func (da *daemonAgent) info() AgentInfo {
	snap := da.sess.Snapshot()
	da.mu.Lock()
	lbl := da.label
	att := da.attached
	exited := da.exited
	da.mu.Unlock()

	if lbl == "" {
		lbl = snap.Title
	}
	if lbl == "" {
		lbl = snap.AgentName
	}
	if lbl == "" {
		lbl = da.agentID
	}
	return AgentInfo{
		ID:                 da.id,
		Label:              lbl,
		Title:              snap.Title,
		AgentID:            da.agentID,
		AgentName:          snap.AgentName,
		Protocol:           snap.Protocol,
		TargetID:           da.targetID,
		Cwd:                snap.Cwd,
		Model:              snap.Usage.Model,
		State:              snap.State,
		Activity:           snap.Activity,
		HasPendingApproval: snap.PendingApproval != nil,
		SessionID:          snap.SessionID,
		Running:            !exited && snap.State != agentproto.StateExited,
		CreatedAt:          da.createdAt,
		AttachedCount:      att,
		Epoch:              da.srv.epoch,
		Revision:           da.srv.nextRevision(),
	}
}

func (da *daemonAgent) subscribe() (uint64, chan agentproto.Snapshot) {
	ch := make(chan agentproto.Snapshot, 1)
	da.mu.Lock()
	da.subNext++
	id := da.subNext
	da.subs[id] = ch
	da.attached++
	da.mu.Unlock()

	info := da.info()
	da.srv.emit(Event{Type: "agent.updated", Host: da.srv.host, AgentID: da.id, Agent: &info})
	return id, ch
}

func (da *daemonAgent) unsubscribe(id uint64) {
	da.mu.Lock()
	ch, ok := da.subs[id]
	if ok {
		delete(da.subs, id)
		close(ch)
		if da.attached > 0 {
			da.attached--
		}
	}
	da.mu.Unlock()
	if ok {
		info := da.info()
		da.srv.emit(Event{Type: "agent.updated", Host: da.srv.host, AgentID: da.id, Agent: &info})
	}
}

func (da *daemonAgent) broadcastSnapshot(snap agentproto.Snapshot) {
	da.mu.Lock()
	for _, ch := range da.subs {
		// Replace-latest non-blocking send so a slow/lagging client never stalls the agent.
		select {
		case ch <- snap:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- snap:
			default:
			}
		}
	}
	da.mu.Unlock()
}

func (da *daemonAgent) handleChange() {
	snap := da.sess.Snapshot()
	da.broadcastSnapshot(snap)

	hasAppr := snap.PendingApproval != nil
	now := time.Now()
	emitNow := false
	da.mu.Lock()
	if snap.State != da.lastState || hasAppr != da.lastApproval || snap.Title != da.lastTitle || now.Sub(da.lastEmit) >= 250*time.Millisecond {
		da.lastState = snap.State
		da.lastApproval = hasAppr
		da.lastTitle = snap.Title
		da.lastEmit = now
		emitNow = true
	}
	da.mu.Unlock()
	if emitNow {
		info := da.info()
		da.srv.emit(Event{Type: "agent.updated", Host: da.srv.host, AgentID: da.id, Agent: &info})
	}
}

func (da *daemonAgent) handleExit() {
	snap := da.sess.Snapshot()
	da.broadcastSnapshot(snap)

	da.mu.Lock()
	first := !da.exitBroadcast
	da.exited = true
	da.exitBroadcast = true
	da.lastState = agentproto.StateExited
	da.mu.Unlock()
	if first {
		info := da.info()
		da.srv.emit(Event{Type: "agent.exited", Host: da.srv.host, AgentID: da.id, Agent: &info})
	}
}

func (da *daemonAgent) close() {
	da.mu.Lock()
	if da.closed {
		da.mu.Unlock()
		return
	}
	da.closed = true
	da.mu.Unlock()
	da.sess.Close()
}

func (s *Server) createAgent(req CreateAgentRequest) (*CreateAgentResult, error) {
	id := strings.ToLower(strings.TrimSpace(req.AgentID))
	preset, ok := agentcli.FindPreset(id)
	if !ok {
		return nil, fmt.Errorf("unknown agent preset %q", req.AgentID)
	}
	if !preset.SupportsStructured() {
		return nil, fmt.Errorf("agent %q does not support structured mode", preset.ID)
	}
	targetID := strings.TrimSpace(req.TargetID)
	if targetID == "" {
		targetID = "local"
	}

	agentID := "ag-" + randomHex(4)
	sessionID := strings.TrimSpace(req.ParentSessionID)
	if sessionID == "" {
		sessionID = "default"
	}
	extraEnv := mergeEnvPairs([]string{
		"GOTTA_SERVER=" + s.Addr(),
		"GOTTA_HOST=" + s.host,
		"GOTTA_SESSION=" + sessionID,
		"GOTTA_AGENT=" + agentID,
	}, req.ExtraEnv)

	opts := agentproto.SessionOpts{
		Agent:           preset,
		BinaryPath:      strings.TrimSpace(req.BinaryPath),
		TargetID:        targetID,
		Cwd:             strings.TrimSpace(req.Cwd),
		Yolo:            req.Yolo,
		InitialPrompt:   req.InitialPrompt,
		InitialTitle:    req.InitialTitle,
		ResumeSessionID: req.ResumeSessionID,
		ContinueLatest:  req.ContinueLatest,
		Model:           req.Model,
		ThinkingLevel:   req.ThinkingLevel,
		ParentSessionID: req.ParentSessionID,
		PriorEntries:    req.PriorEntries,
		HandoffContext:  req.HandoffContext,
		HandoffNotice:   req.HandoffNotice,
		MCPServers:      req.MCPServers,
		ClaudeMCPConfig: strings.TrimSpace(req.ClaudeMCPConfig),
		ExtraEnv:        extraEnv,
	}

	factory := s.newAgentSessionFn
	if factory == nil {
		factory = agentproto.NewSession
	}
	sess, err := factory(context.Background(), opts)
	if err != nil {
		return nil, err
	}

	label := strings.TrimSpace(req.Label)
	da := newDaemonAgent(s, agentID, label, preset.ID, targetID, sess)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		da.close()
		return nil, errors.New("daemon closed")
	}
	if s.agents == nil {
		s.agents = map[string]*daemonAgent{}
	}
	s.agents[agentID] = da
	s.agentOrd = append(s.agentOrd, agentID)
	s.mu.Unlock()

	info := da.info()
	s.emit(Event{Type: "agent.created", Host: s.host, AgentID: agentID, Agent: &info})
	return &CreateAgentResult{
		Info:     info,
		Snapshot: sess.Snapshot(),
	}, nil
}

// mergeEnvPairs merges KEY=VALUE slices in order; later entries override earlier keys.
func mergeEnvPairs(groups ...[]string) []string {
	var out []string
	for _, g := range groups {
		for _, kv := range g {
			name, _, ok := strings.Cut(kv, "=")
			if !ok || strings.TrimSpace(name) == "" {
				continue
			}
			kept := out[:0]
			for _, cur := range out {
				cname, _, _ := strings.Cut(cur, "=")
				if !envKeyEqual(cname, name) {
					kept = append(kept, cur)
				}
			}
			out = append(kept, kv)
		}
	}
	return out
}

func (s *Server) resolveAgent(target string) (*daemonAgent, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, errors.New("agent target is empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if da, ok := s.agents[target]; ok {
		return da, nil
	}
	var match *daemonAgent
	for _, id := range s.agentOrd {
		da := s.agents[id]
		if da == nil {
			continue
		}
		if strings.HasPrefix(id, target) || (da.label != "" && da.label == target) {
			if match != nil {
				return nil, fmt.Errorf("ambiguous agent target %q", target)
			}
			match = da
		}
	}
	if match == nil {
		return nil, fmt.Errorf("agent %q not found", target)
	}
	return match, nil
}

func (s *Server) listAgents() []AgentInfo {
	s.mu.Lock()
	order := append([]string(nil), s.agentOrd...)
	agMap := make(map[string]*daemonAgent, len(s.agents))
	for k, v := range s.agents {
		agMap[k] = v
	}
	s.mu.Unlock()

	out := make([]AgentInfo, 0, len(order))
	for _, id := range order {
		if da := agMap[id]; da != nil {
			out = append(out, da.info())
		}
	}
	return out
}

func (s *Server) inspectAgent(target string) (*InspectAgentResult, error) {
	da, err := s.resolveAgent(target)
	if err != nil {
		return nil, err
	}
	return &InspectAgentResult{
		Info:     da.info(),
		Snapshot: da.sess.Snapshot(),
	}, nil
}

func (s *Server) renameAgent(target, label string) (*AgentInfo, error) {
	da, err := s.resolveAgent(target)
	if err != nil {
		return nil, err
	}
	da.mu.Lock()
	da.label = strings.TrimSpace(label)
	da.mu.Unlock()
	info := da.info()
	s.emit(Event{Type: "agent.updated", Host: s.host, AgentID: da.id, Agent: &info})
	return &info, nil
}

func (s *Server) killAgent(target string) error {
	da, err := s.resolveAgent(target)
	if err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.agents, da.id)
	kept := s.agentOrd[:0]
	for _, id := range s.agentOrd {
		if id != da.id {
			kept = append(kept, id)
		}
	}
	s.agentOrd = kept
	s.mu.Unlock()

	da.close()
	s.emit(Event{Type: "agent.removed", Host: s.host, AgentID: da.id})
	return nil
}

func (s *Server) agentAction(req AgentActionRequest) (*AgentActionResult, error) {
	da, err := s.resolveAgent(req.Target)
	if err != nil {
		return nil, err
	}
	sess := da.sess
	r := req.Req
	var res agentproto.ProxyActionResult
	ctx := context.Background()

	switch r.Action {
	case "send_prompt":
		err = sess.SendPromptWithOptions(ctx, r.Text, r.Images, r.Steer)
	case "edit_queued":
		err = sess.EditQueuedPrompt(r.QueueID, r.Text)
	case "steer_queued":
		err = sess.SteerQueuedPrompt(r.QueueID)
	case "move_queued":
		res.BoolVal = sess.MoveQueuedPrompt(r.QueueID, r.IntVal)
	case "drain_queue":
		err = sess.DrainQueue()
	case "remove_queued":
		sess.RemoveQueuedPrompt(r.QueueID)
	case "clear_queue":
		sess.ClearQueue()
	case "record_allow_always":
		sess.RecordAllowAlways(r.Cwd, r.ToolKey)
	case "revoke_allow_always":
		sess.RevokeAllowAlways(r.ToolKey)
	case "clear_allow_always":
		sess.ClearAllowAlways()
	case "respond_approval":
		err = sess.RespondApproval(r.ApprovalID, r.OptionID, r.Label, r.Allow)
	case "respond_questions":
		err = sess.RespondQuestions(r.ApprovalID, r.Answers, r.Label, r.Allow)
	case "set_yolo":
		sess.SetYolo(r.BoolVal)
	case "set_model":
		err = sess.SetModel(ctx, r.StrVal)
	case "set_thinking":
		err = sess.SetThinking(ctx, r.StrVal)
	case "set_mode":
		err = sess.SetMode(ctx, r.StrVal)
	case "set_fast_mode":
		err = sess.SetFastMode(ctx, r.BoolVal)
	case "compact":
		err = sess.Compact(ctx)
	case "clear":
		err = sess.Clear(ctx)
	case "fork":
		res.StrVal, err = sess.Fork(ctx, r.StrVal)
	case "btw":
		res.StrVal, err = sess.AskSideQuestion(ctx, r.Text)
	case "side_open":
		var st agentproto.SideThreadState
		st, err = sess.OpenBTWThread(ctx, r.Text)
		if err == nil {
			res.SideThread = &st
		}
	case "side_send":
		err = sess.SendBTWMessage(ctx, r.StrVal, r.Text)
	case "side_close":
		sess.CloseSideThread(r.StrVal)
	case "sub_open":
		if r.Activity != nil {
			st := sess.OpenSubagentView(*r.Activity, r.StrVal)
			res.SideThread = &st
		}
	case "sub_refresh":
		err = sess.RefreshSubagentThread(ctx, r.StrVal)
		if err == nil {
			if st, ok := sess.SideThread(r.StrVal); ok {
				res.SideThread = &st
			}
		}
	case "sub_send":
		err = sess.SendSubagentMessage(ctx, r.StrVal, r.Text)
	case "review":
		err = sess.StartReview(ctx, r.StrVal)
	case "set_goal":
		err = sess.SetGoal(ctx, r.StrVal)
	case "clear_goal":
		err = sess.ClearGoal(ctx)
	case "get_goal":
		res.StrVal, err = sess.GetGoal(ctx)
	case "revert":
		err = sess.RevertTurn(ctx, r.StrVal)
	case "shell":
		res.StrVal, err = sess.RunShellCommand(ctx, r.StrVal)
	case "rename":
		err = sess.RenameSession(ctx, r.StrVal)
	case "refresh_catalog":
		err = sess.RefreshCatalog(ctx)
	case "dismiss_activity":
		sess.DismissActivity(r.StrVal)
	case "list_remote_sessions":
		res.RemoteSessions = sess.ListRemoteSessions(ctx)
	case "cancel":
		err = sess.Cancel()
	case "upsert_widget":
		if r.Widget != nil {
			res.StrVal = sess.UpsertWidget(*r.Widget)
		}
	case "resolve_widget":
		res.BoolVal = sess.ResolveWidget(r.WidgetID, r.WidgetStatus, r.WidgetResult)
	case "upsert_activity":
		if r.Activity != nil {
			res.StrVal = sess.UpsertActivity(*r.Activity)
		}
	case "upsert_artifact":
		if r.Artifact != nil {
			art := sess.UpsertArtifact(r.Artifact.ID, r.Artifact.Title, r.Artifact.Kind, r.Artifact.Lang, r.Artifact.Content, r.Artifact.Summary)
			res.Artifact = &art
		}
	case "add_artifact_annotation":
		ann, ok := sess.AddArtifactAnnotation(r.ArtifactID, r.IntVal, r.Quote, r.Text)
		res.BoolVal = ok
		if ok {
			res.Annotation = &ann
		}
	case "resolve_artifact_annotation":
		res.BoolVal = sess.ResolveArtifactAnnotation(r.ArtifactID, r.AnnotationID)
	case "set_shared_state":
		sess.SetSharedStateSnapshot(r.SharedState)
	case "patch_shared_state":
		res.IntVal, err = sess.PatchSharedState(r.PatchOps, r.FromUser)
	case "undo_client_state":
		res.BoolVal = sess.UndoClientState()
	case "consume_client_state":
		res.StrVal = sess.ConsumeClientStateContext()
	default:
		return nil, fmt.Errorf("unknown agent action %q", r.Action)
	}
	if err != nil {
		return nil, err
	}
	return &AgentActionResult{Res: res}, nil
}

func (s *Server) handleAgentAttach(conn net.Conn, br *bufio.Reader, req handshakeReq) {
	da, err := s.resolveAgent(req.AgentID)
	if err != nil {
		writeJSONLine(conn, handshakeResp{OK: false, Error: err.Error()})
		return
	}
	info := da.info()
	if err := writeJSONLine(conn, handshakeResp{OK: true, Agent: &info}); err != nil {
		return
	}

	subID, ch := da.subscribe()
	defer da.unsubscribe(subID)

	// Send initial full snapshot right after handshake.
	initSnap := da.sess.Snapshot()
	if b, merr := json.Marshal(initSnap); merr == nil {
		if werr := writeFrame(conn, frameSnapshot, b); werr != nil {
			return
		}
	}
	if initSnap.State == agentproto.StateExited {
		_ = writeFrame(conn, frameExited, []byte(initSnap.Err))
		return
	}

	// Watch for client socket disconnect (detaches only, never kills agent).
	disc := make(chan struct{})
	go func() {
		defer close(disc)
		buf := make([]byte, 64)
		for {
			if _, rerr := br.Read(buf); rerr != nil {
				return
			}
		}
	}()

	const streamCoalesceWindow = 100 * time.Millisecond
	lastSent := time.Now()
	lastState := initSnap.State
	lastHasAppr := initSnap.PendingApproval != nil
	var pending *agentproto.Snapshot
	flushTimer := time.NewTimer(streamCoalesceWindow)
	if !flushTimer.Stop() {
		select {
		case <-flushTimer.C:
		default:
		}
	}
	defer flushTimer.Stop()
	timerArmed := false

	sendSnap := func(snap agentproto.Snapshot) error {
		b, merr := json.Marshal(snap)
		if merr != nil {
			return nil
		}
		if werr := writeFrame(conn, frameSnapshot, b); werr != nil {
			return werr
		}
		lastSent = time.Now()
		lastState = snap.State
		lastHasAppr = snap.PendingApproval != nil
		pending = nil
		if timerArmed {
			if !flushTimer.Stop() {
				select {
				case <-flushTimer.C:
				default:
				}
			}
			timerArmed = false
		}
		if snap.State == agentproto.StateExited {
			_ = writeFrame(conn, frameExited, []byte(snap.Err))
			return errors.New("agent exited")
		}
		return nil
	}

	for {
		select {
		case <-disc:
			return
		case <-flushTimer.C:
			timerArmed = false
			if pending != nil {
				if err := sendSnap(*pending); err != nil {
					return
				}
			}
		case snap, ok := <-ch:
			if !ok {
				return
			}
			hasAppr := snap.PendingApproval != nil
			urgent := snap.State != lastState || hasAppr != lastHasAppr || snap.State == agentproto.StateExited
			elapsed := time.Since(lastSent)
			if urgent || elapsed >= streamCoalesceWindow {
				if err := sendSnap(snap); err != nil {
					return
				}
				continue
			}
			cp := snap
			pending = &cp
			if !timerArmed {
				flushTimer.Reset(streamCoalesceWindow - elapsed)
				timerArmed = true
			}
		}
	}
}
