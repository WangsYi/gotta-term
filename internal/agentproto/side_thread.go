package agentproto

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

var btwSeq atomic.Uint64

// SideMessage represents one message or tool step inside a detached BTW side
// thread or a subagent conversation view.
type SideMessage struct {
	ID        string    `json:"id"`
	Role      string    `json:"role"` // "user" | "assistant" | "system" | "tool"
	Text      string    `json:"text,omitempty"`
	ToolName  string    `json:"tool_name,omitempty"`
	Status    string    `json:"status,omitempty"`
	CreatedAt time.Time `json:"created_at,omitempty"`
}

// SideThreadState tracks a live detached BTW conversation or subagent thread
// view owned by a parent Session.
type SideThreadState struct {
	ID         string        `json:"id"`
	Kind       string        `json:"kind"` // "btw" | "subagent"
	Title      string        `json:"title"`
	Prompt     string        `json:"prompt,omitempty"`
	Role       string        `json:"role,omitempty"`
	Model      string        `json:"model,omitempty"`
	Effort     string        `json:"effort,omitempty"`
	ThreadID   string        `json:"thread_id,omitempty"`
	ActivityID string        `json:"activity_id,omitempty"`
	Status     string        `json:"status"` // "idle" | "working" | "done" | "error"
	CanSend    bool          `json:"can_send,omitempty"`
	CanInspect bool          `json:"can_inspect,omitempty"`
	Messages   []SideMessage `json:"messages,omitempty"`
	Streaming  string        `json:"streaming,omitempty"`
	Err        string        `json:"err,omitempty"`
	CreatedAt  time.Time     `json:"created_at,omitempty"`
	UpdatedAt  time.Time     `json:"updated_at,omitempty"`
}

func cloneSideThreadState(st *SideThreadState) SideThreadState {
	if st == nil {
		return SideThreadState{}
	}
	cp := *st
	if len(st.Messages) > 0 {
		cp.Messages = append([]SideMessage(nil), st.Messages...)
	}
	return cp
}

func (s *Session) sideThreadsSnapshotLocked() []SideThreadState {
	if len(s.sideThreads) == 0 {
		return nil
	}
	out := make([]SideThreadState, 0, len(s.sideThreads))
	for _, st := range s.sideThreads {
		out = append(out, cloneSideThreadState(st))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *Session) syncSideThreadsFromSnapshotLocked(list []SideThreadState) {
	if len(list) == 0 {
		s.sideThreads = map[string]*SideThreadState{}
		return
	}
	next := make(map[string]*SideThreadState, len(list))
	for i := range list {
		cp := cloneSideThreadState(&list[i])
		if cp.ID != "" {
			next[cp.ID] = &cp
		}
	}
	s.sideThreads = next
}

func wrapOldDaemonSideErr(err error) error {
	if err != nil && strings.Contains(err.Error(), "unknown agent action") {
		return fmt.Errorf("当前后台守护进程（gotta-daemon）版本过旧，请重启守护进程以启用独立 BTW/子代理对话 (%w)", err)
	}
	return err
}

// SideThreads returns cloned snapshots of all detached BTW and subagent threads.
func (s *Session) SideThreads() []SideThreadState {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sideThreads) == 0 {
		return nil
	}
	out := make([]SideThreadState, 0, len(s.sideThreads))
	for _, st := range s.sideThreads {
		out = append(out, cloneSideThreadState(st))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// SubagentCount returns the number of tracked subagent threads without cloning
// message histories (safe for hot UI render paths).
func (s *Session) SubagentCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, st := range s.sideThreads {
		if st.Kind == "subagent" {
			n++
		}
	}
	return n
}

// BTWCount returns the number of tracked BTW side-chat threads without cloning
// message histories (safe for hot UI render paths).
func (s *Session) BTWCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, st := range s.sideThreads {
		if st.Kind == "btw" {
			n++
		}
	}
	return n
}

// BTWThreads returns cloned snapshots of all BTW side-chat threads in stable
// creation order (oldest first) so tab strips do not jump while streaming.
func (s *Session) BTWThreads() []SideThreadState {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []SideThreadState
	for _, st := range s.sideThreads {
		if st.Kind == "btw" {
			out = append(out, cloneSideThreadState(st))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// SubagentThreads returns cloned snapshots of all subagent threads in stable
// creation order (oldest first) so sub-tabs and tiled cards do not reorder on
// status or transcript updates.
func (s *Session) SubagentThreads() []SideThreadState {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []SideThreadState
	for _, st := range s.sideThreads {
		if st.Kind == "subagent" {
			out = append(out, cloneSideThreadState(st))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func sideMessagesEqual(a, b []SideMessage) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID ||
			a[i].Role != b[i].Role ||
			a[i].Text != b[i].Text ||
			a[i].ToolName != b[i].ToolName ||
			a[i].Status != b[i].Status {
			return false
		}
	}
	return true
}

// SideThread returns a cloned snapshot of the keyed BTW or subagent thread.
func (s *Session) SideThread(key string) (SideThreadState, bool) {
	if s == nil || key == "" {
		return SideThreadState{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.sideThreads[key]
	if !ok {
		return SideThreadState{}, false
	}
	return cloneSideThreadState(st), true
}

func (s *Session) syncSubagentFromActivityLocked(cp ActivityCard) {
	if !strings.EqualFold(cp.Kind, "subagent") {
		return
	}
	if s.sideThreads == nil {
		s.sideThreads = map[string]*SideThreadState{}
	}
	tid := ""
	if len(cp.ThreadIDs) > 0 {
		tid = strings.TrimSpace(cp.ThreadIDs[0])
	}
	key := "sub:" + cp.ID
	if tid != "" {
		key = "sub:" + tid
		// Migrate placeholder keyed by activity ID if it existed before threadId arrived.
		if old, ok := s.sideThreads["sub:"+cp.ID]; ok && "sub:"+cp.ID != key {
			if _, exists := s.sideThreads[key]; !exists {
				s.sideThreads[key] = old
				old.ID = key
				old.ThreadID = tid
			}
			delete(s.sideThreads, "sub:"+cp.ID)
		}
	}
	st, ok := s.sideThreads[key]
	if !ok {
		st = &SideThreadState{
			ID:         key,
			Kind:       "subagent",
			ActivityID: cp.ID,
			ThreadID:   tid,
			CreatedAt:  cp.StartedAt,
		}
		s.sideThreads[key] = st
	}
	if cp.Title != "" {
		st.Title = cp.Title
	}
	if p := strings.TrimSpace(cp.Prompt); p != "" {
		st.Prompt = p
	}
	if cp.Role != "" {
		st.Role = cp.Role
	}
	if cp.Model != "" {
		st.Model = cp.Model
	}
	if cp.Effort != "" {
		st.Effort = cp.Effort
	}
	if cp.ID != "" {
		st.ActivityID = cp.ID
	}
	if tid != "" {
		st.ThreadID = tid
	}
	switch normalizeActivityStatus(cp.Status) {
	case "running":
		st.Status = "working"
	case "error":
		st.Status = "error"
	default:
		st.Status = "done"
	}
	st.CanInspect = true
	st.CanSend = s.snap.Capabilities.SubagentChat && st.ThreadID != ""
	st.UpdatedAt = cp.UpdatedAt

	// Only populate synthetic messages from ActivityCard if we haven't loaded real
	// backend conversation turns (or while streaming from ActivityCard).
	hasBackendChat := false
	for _, m := range st.Messages {
		if strings.HasPrefix(m.ID, "srv-") || strings.HasPrefix(m.ID, "usr-") || strings.HasPrefix(m.ID, "ast-") {
			hasBackendChat = true
			break
		}
	}
	if !hasBackendChat {
		var msgs []SideMessage
		if p := strings.TrimSpace(cp.Prompt); p != "" {
			msgs = append(msgs, SideMessage{ID: "act-p-" + cp.ID, Role: "user", Text: p, CreatedAt: cp.StartedAt})
		}
		for i, step := range cp.Steps {
			txt := step.Title
			if step.Detail != "" && step.Detail != step.Title {
				txt += " — " + step.Detail
			}
			msgs = append(msgs, SideMessage{
				ID:        fmt.Sprintf("act-s-%s-%d", cp.ID, i),
				Role:      "tool",
				ToolName:  step.Title,
				Text:      txt,
				Status:    step.Status,
				CreatedAt: cp.UpdatedAt,
			})
		}
		if out := strings.TrimSpace(cp.Output); out != "" {
			msgs = append(msgs, SideMessage{ID: "act-o-" + cp.ID, Role: "assistant", Text: out, CreatedAt: cp.UpdatedAt})
		} else if det := strings.TrimSpace(cp.Detail); det != "" {
			msgs = append(msgs, SideMessage{ID: "act-d-" + cp.ID, Role: "system", Text: det, CreatedAt: cp.UpdatedAt})
		}
		st.Messages = msgs
	}
}

// OpenSubagentView ensures a subagent ActivityCard has a tracked SideThreadState
// and returns its key + snapshot.
func (s *Session) OpenSubagentView(act ActivityCard, threadID string) SideThreadState {
	if s == nil {
		return SideThreadState{}
	}
	if threadID != "" {
		found := false
		for _, id := range act.ThreadIDs {
			if id == threadID {
				found = true
				break
			}
		}
		if !found {
			act.ThreadIDs = append([]string{threadID}, act.ThreadIDs...)
		}
	}
	s.mu.Lock()
	if s.sideThreads == nil {
		s.sideThreads = map[string]*SideThreadState{}
	}
	s.syncSubagentFromActivityLocked(act)
	key := "sub:" + act.ID
	if threadID != "" {
		key = "sub:" + threadID
	} else if len(act.ThreadIDs) > 0 && act.ThreadIDs[0] != "" {
		key = "sub:" + act.ThreadIDs[0]
	}
	st, ok := s.sideThreads[key]
	if !ok {
		st = &SideThreadState{ID: key, Kind: "subagent", Title: act.Title, ActivityID: act.ID, ThreadID: threadID, CanInspect: true}
		s.sideThreads[key] = st
	}
	cp := cloneSideThreadState(st)
	s.rev.Add(1)
	s.mu.Unlock()
	s.notifyChange()
	return cp
}

// OpenBTWView ensures a persisted, restored, or demo BTW ActivityCard has a
// tracked SideThreadState so clicking its inline strip always opens a pane.
func (s *Session) OpenBTWView(act ActivityCard) SideThreadState {
	if s == nil {
		return SideThreadState{}
	}
	key := strings.TrimSpace(act.ID)
	if key == "" {
		key = fmt.Sprintf("btw-%d", time.Now().UnixNano())
	}
	s.mu.Lock()
	if s.sideThreads == nil {
		s.sideThreads = map[string]*SideThreadState{}
	}
	st, ok := s.sideThreads[key]
	if !ok {
		tid := ""
		if len(act.ThreadIDs) > 0 {
			tid = strings.TrimSpace(act.ThreadIDs[0])
		}
		title := strings.TrimSpace(act.Title)
		if title == "" || title == "BTW" {
			if p := strings.TrimSpace(act.Prompt); p != "" {
				r := []rune(p)
				if len(r) > 36 {
					title = string(r[:36]) + "…"
				} else {
					title = p
				}
			} else {
				title = "BTW"
			}
		}
		status := "done"
		switch normalizeActivityStatus(act.Status) {
		case "running":
			status = "working"
		case "error":
			status = "error"
		case "idle":
			status = "idle"
		}
		var msgs []SideMessage
		if p := strings.TrimSpace(act.Prompt); p != "" {
			msgs = append(msgs, SideMessage{ID: "act-p-" + key, Role: "user", Text: p, CreatedAt: act.StartedAt})
		}
		if out := strings.TrimSpace(act.Output); out != "" {
			msgs = append(msgs, SideMessage{ID: "act-o-" + key, Role: "assistant", Text: out, CreatedAt: act.UpdatedAt})
		}
		created := act.StartedAt
		if created.IsZero() {
			created = act.UpdatedAt
		}
		st = &SideThreadState{
			ID:         key,
			Kind:       "btw",
			Title:      title,
			ThreadID:   tid,
			ActivityID: act.ID,
			Status:     status,
			CanSend:    s.snap.Capabilities.SideChat && tid != "",
			CanInspect: true,
			Messages:   msgs,
			Err:        strings.TrimSpace(act.Detail),
			CreatedAt:  created,
			UpdatedAt:  act.UpdatedAt,
		}
		s.sideThreads[key] = st
	}
	cp := cloneSideThreadState(st)
	s.rev.Add(1)
	s.mu.Unlock()
	s.notifyChange()
	return cp
}

// OpenBTWThread starts a persistent multi-turn /btw side conversation thread
// (when the driver implements SideThreadDriver) and optionally sends initialQ.
func (s *Session) OpenBTWThread(ctx context.Context, initialQ string) (SideThreadState, error) {
	if s == nil {
		return SideThreadState{}, fmt.Errorf("session is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// OpenBTWThread starts a persistent multi-turn /btw side conversation thread
	// (proxied to gotta-daemon when running in a daemon-backed session).
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		res, err := pr.Action(ctx, ProxyActionRequest{Action: "side_open", Text: initialQ})
		if err != nil {
			return SideThreadState{}, wrapOldDaemonSideErr(err)
		}
		if res == nil || res.SideThread == nil {
			return SideThreadState{}, fmt.Errorf("daemon returned empty BTW thread")
		}
		cp := cloneSideThreadState(res.SideThread)
		s.mu.Lock()
		if s.sideThreads == nil {
			s.sideThreads = map[string]*SideThreadState{}
		}
		s.sideThreads[cp.ID] = &cp
		s.rev.Add(1)
		s.mu.Unlock()
		s.notifyChange()
		return cloneSideThreadState(&cp), nil
	}
	drv := s.driver
	caps := s.snap.Capabilities
	s.mu.Unlock()

	std, hasSideChat := drv.(SideThreadDriver)
	if !hasSideChat && !caps.SideQuestion {
		return SideThreadState{}, fmt.Errorf("/btw side chat is not supported by this agent")
	}

	var tid string
	var err error
	if hasSideChat {
		tid, err = std.OpenSideThread(ctx)
		if err != nil {
			return SideThreadState{}, err
		}
	}

	now := time.Now()
	key := fmt.Sprintf("btw-%d-%d", now.UnixNano(), btwSeq.Add(1))
	title := "BTW"
	if q := strings.TrimSpace(initialQ); q != "" {
		r := []rune(q)
		if len(r) > 36 {
			title = string(r[:36]) + "…"
		} else {
			title = q
		}
	}
	st := &SideThreadState{
		ID:         key,
		Kind:       "btw",
		Title:      title,
		ThreadID:   tid,
		Status:     "idle",
		CanSend:    hasSideChat,
		CanInspect: true,
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	s.mu.Lock()
	if s.sideThreads == nil {
		s.sideThreads = map[string]*SideThreadState{}
	}
	s.sideThreads[key] = st
	// Also record a compact link card in the main timeline so the user knows /btw ran.
	s.upsertActivityLocked(ActivityCard{
		ID:        key,
		Kind:      "btw",
		Title:     title,
		Prompt:    strings.TrimSpace(initialQ),
		Status:    "idle",
		ThreadIDs: func() []string {
			if tid != "" {
				return []string{tid}
			}
			return nil
		}(),
		StartedAt: now,
		UpdatedAt: now,
	})
	cp := cloneSideThreadState(st)
	s.rev.Add(1)
	s.mu.Unlock()
	s.notifyChange()

	if q := strings.TrimSpace(initialQ); q != "" {
		go func() { _ = s.SendBTWMessage(context.Background(), key, q) }()
	}
	return cp, nil
}

// SendBTWMessage sends a follow-up turn inside an open persistent BTW thread.
func (s *Session) SendBTWMessage(ctx context.Context, key, text string) error {
	text = strings.TrimSpace(text)
	if s == nil || key == "" || text == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		if cur, ok := s.sideThreads[key]; ok {
			cur.Status = "working"
			cur.Err = ""
			cur.Streaming = ""
			cur.UpdatedAt = time.Now()
		}
		s.rev.Add(1)
		s.mu.Unlock()
		s.notifyChange()
		_, err := pr.Action(ctx, ProxyActionRequest{Action: "side_send", StrVal: key, Text: text})
		if err != nil {
			err = wrapOldDaemonSideErr(err)
			s.mu.Lock()
			if cur, ok := s.sideThreads[key]; ok {
				cur.Status = "error"
				cur.Err = err.Error()
				cur.UpdatedAt = time.Now()
			}
			s.rev.Add(1)
			s.mu.Unlock()
			s.notifyChange()
		}
		return err
	}
	st, ok := s.sideThreads[key]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("side thread %q not found", key)
	}
	drv := s.driver
	tid := st.ThreadID
	st.Status = "working"
	st.Err = ""
	st.Streaming = ""
	st.UpdatedAt = time.Now()
	st.Messages = append(st.Messages, SideMessage{
		ID:        fmt.Sprintf("usr-%d", time.Now().UnixNano()),
		Role:      "user",
		Text:      text,
		CreatedAt: time.Now(),
	})
	if st.Title == "BTW" {
		r := []rune(text)
		if len(r) > 36 {
			st.Title = string(r[:36]) + "…"
		} else {
			st.Title = text
		}
	}
	actTitle := st.Title
	s.upsertActivityLocked(ActivityCard{
		ID:     key,
		Kind:   "btw",
		Title:  actTitle,
		Prompt: text,
		Status: "running",
	})
	s.rev.Add(1)
	s.mu.Unlock()
	s.notifyChange()

	var ans string
	var err error
	onDelta := func(delta string) {
		if delta == "" {
			return
		}
		s.mu.Lock()
		if cur, ok := s.sideThreads[key]; ok {
			cur.Streaming += delta
			cur.UpdatedAt = time.Now()
		}
		s.rev.Add(1)
		s.mu.Unlock()
		s.notifyChange()
	}
	if std, ok := drv.(SideThreadDriver); ok && tid != "" {
		ans, err = std.SendSideTurn(ctx, tid, text, onDelta)
	} else if sq, ok := drv.(SideQuestionDriver); ok {
		ans, err = sq.AskSideQuestion(ctx, text, onDelta)
	} else {
		err = fmt.Errorf("side chat is not supported by this agent")
	}

	s.mu.Lock()
	if cur, ok := s.sideThreads[key]; ok {
		final := strings.TrimSpace(ans)
		if final == "" {
			final = strings.TrimSpace(cur.Streaming)
		}
		cur.Streaming = ""
		cur.UpdatedAt = time.Now()
		if err != nil {
			cur.Status = "error"
			cur.Err = err.Error()
			if final != "" {
				cur.Messages = append(cur.Messages, SideMessage{
					ID:        fmt.Sprintf("ast-%d", time.Now().UnixNano()),
					Role:      "assistant",
					Text:      final,
					CreatedAt: time.Now(),
				})
			}
		} else {
			cur.Status = "done"
			if final != "" {
				cur.Messages = append(cur.Messages, SideMessage{
					ID:        fmt.Sprintf("ast-%d", time.Now().UnixNano()),
					Role:      "assistant",
					Text:      final,
					CreatedAt: time.Now(),
				})
			}
		}
		stAct := "done"
		det := ""
		if err != nil {
			stAct = "error"
			det = err.Error()
		}
		s.upsertActivityLocked(ActivityCard{
			ID:     key,
			Kind:   "btw",
			Title:  cur.Title,
			Status: stAct,
			Output: final,
			Detail: det,
		})
	}
	s.rev.Add(1)
	s.mu.Unlock()
	s.notifyChange()
	return err
}

func stripInheritedMainSessionMessages(msgs []SideMessage, subPrompt string, mainEntries []Entry) []SideMessage {
	if len(msgs) <= 1 {
		return msgs
	}
	if sp := strings.TrimSpace(subPrompt); sp != "" {
		spLen := len([]rune(sp))
		for i := 1; i < len(msgs); i++ {
			if msgs[i].Role != "user" {
				continue
			}
			mt := strings.TrimSpace(msgs[i].Text)
			if mt == sp || (spLen >= 20 && strings.HasPrefix(mt, sp)) {
				return msgs[i:]
			}
		}
	}
	if len(mainEntries) == 0 {
		return msgs
	}
	mainUsers := make(map[string]bool)
	for _, e := range mainEntries {
		if e.Kind == EntryUser {
			if u := strings.TrimSpace(e.Text); u != "" {
				mainUsers[u] = true
			}
		}
	}
	if len(mainUsers) == 0 {
		return msgs
	}
	// Group msgs into user-initiated turns, keeping any leading non-user items intact.
	var prefix []SideMessage
	var turns [][]SideMessage
	for _, m := range msgs {
		if m.Role == "user" {
			turns = append(turns, []SideMessage{m})
		} else if len(turns) == 0 {
			prefix = append(prefix, m)
		} else {
			last := len(turns) - 1
			turns[last] = append(turns[last], m)
		}
	}
	dropped := false
	for len(turns) >= 2 && mainUsers[strings.TrimSpace(turns[0][0].Text)] {
		turns = turns[1:]
		dropped = true
	}
	if !dropped {
		return msgs
	}
	var out []SideMessage
	for _, t := range turns {
		out = append(out, t...)
	}
	return out
}

// RefreshSubagentThread fetches real conversation turns from the backend driver
// when SubagentDriver is implemented and the subagent has a backend ThreadID.
func (s *Session) RefreshSubagentThread(ctx context.Context, key string) error {
	if s == nil || key == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		s.mu.Unlock()
		res, err := pr.Action(ctx, ProxyActionRequest{Action: "sub_refresh", StrVal: key})
		if err == nil && res != nil && res.SideThread != nil {
			cp := cloneSideThreadState(res.SideThread)
			changed := false
			s.mu.Lock()
			if s.sideThreads == nil {
				s.sideThreads = map[string]*SideThreadState{}
			}
			prev := s.sideThreads[key]
			prompt := cp.Prompt
			if prompt == "" && prev != nil {
				prompt = prev.Prompt
			}
			cp.Messages = stripInheritedMainSessionMessages(cp.Messages, prompt, s.snap.Entries)
			if cp.Prompt == "" {
				cp.Prompt = prompt
			}
			if prev == nil ||
				!sideMessagesEqual(prev.Messages, cp.Messages) ||
				prev.Status != cp.Status ||
				prev.Err != cp.Err ||
				prev.Streaming != cp.Streaming {
				s.sideThreads[key] = &cp
				s.rev.Add(1)
				changed = true
			}
			s.mu.Unlock()
			if changed {
				s.notifyChange()
			}
		}
		return wrapOldDaemonSideErr(err)
	}
	st, ok := s.sideThreads[key]
	if !ok {
		s.mu.Unlock()
		return nil
	}
	drv := s.driver
	tid := st.ThreadID
	s.mu.Unlock()
	sd, ok := drv.(SubagentDriver)
	if !ok || tid == "" {
		return nil
	}
	msgs, err := sd.ReadSubagentThread(ctx, tid)
	changed := false
	s.mu.Lock()
	if cur, ok := s.sideThreads[key]; ok {
		if err != nil {
			msg := err.Error()
			if cur.Err != msg {
				cur.Err = msg
				cur.UpdatedAt = time.Now()
				changed = true
			}
		} else {
			if cur.Err != "" {
				cur.Err = ""
				cur.UpdatedAt = time.Now()
				changed = true
			}
			msgs = stripInheritedMainSessionMessages(msgs, cur.Prompt, s.snap.Entries)
			if len(msgs) > 0 && !sideMessagesEqual(cur.Messages, msgs) {
				cur.Messages = msgs
				cur.UpdatedAt = time.Now()
				changed = true
			}
		}
	}
	if changed {
		s.rev.Add(1)
	}
	s.mu.Unlock()
	if changed {
		s.notifyChange()
	}
	return err
}

// SendSubagentMessage sends a direct follow-up message to an individual subagent
// thread when the driver implements SubagentDriver.
func (s *Session) SendSubagentMessage(ctx context.Context, key, text string) error {
	text = strings.TrimSpace(text)
	if s == nil || key == "" || text == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.proxy != nil {
		pr := s.proxy
		if cur, ok := s.sideThreads[key]; ok {
			if !cur.CanSend || cur.ThreadID == "" {
				s.mu.Unlock()
				return fmt.Errorf("this agent does not support direct messaging to subagents")
			}
			cur.Status = "working"
			cur.Err = ""
			cur.Streaming = ""
			cur.UpdatedAt = time.Now()
		}
		s.rev.Add(1)
		s.mu.Unlock()
		s.notifyChange()
		_, err := pr.Action(ctx, ProxyActionRequest{Action: "sub_send", StrVal: key, Text: text})
		if err != nil {
			err = wrapOldDaemonSideErr(err)
			s.mu.Lock()
			if cur, ok := s.sideThreads[key]; ok {
				cur.Status = "error"
				cur.Err = err.Error()
				cur.UpdatedAt = time.Now()
			}
			s.rev.Add(1)
			s.mu.Unlock()
			s.notifyChange()
		}
		return err
	}
	st, ok := s.sideThreads[key]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("subagent thread %q not found", key)
	}
	drv := s.driver
	tid := st.ThreadID
	canSend := st.CanSend
	if !canSend || tid == "" {
		s.mu.Unlock()
		return fmt.Errorf("this agent does not support direct messaging to subagents")
	}
	sd, ok := drv.(SubagentDriver)
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("subagent messaging driver unavailable")
	}
	st.Status = "working"
	st.Err = ""
	st.Streaming = ""
	st.UpdatedAt = time.Now()
	st.Messages = append(st.Messages, SideMessage{
		ID:        fmt.Sprintf("usr-%d", time.Now().UnixNano()),
		Role:      "user",
		Text:      text,
		CreatedAt: time.Now(),
	})
	s.rev.Add(1)
	s.mu.Unlock()
	s.notifyChange()

	ans, err := sd.SendSubagentTurn(ctx, tid, text, func(delta string) {
		if delta == "" {
			return
		}
		s.mu.Lock()
		if cur, ok := s.sideThreads[key]; ok {
			cur.Streaming += delta
			cur.UpdatedAt = time.Now()
		}
		s.rev.Add(1)
		s.mu.Unlock()
		s.notifyChange()
	})
	s.mu.Lock()
	if cur, ok := s.sideThreads[key]; ok {
		final := strings.TrimSpace(ans)
		if final == "" {
			final = strings.TrimSpace(cur.Streaming)
		}
		cur.Streaming = ""
		cur.UpdatedAt = time.Now()
		if err != nil {
			cur.Status = "error"
			cur.Err = err.Error()
		} else {
			cur.Status = "done"
			if final != "" {
				cur.Messages = append(cur.Messages, SideMessage{
					ID:        fmt.Sprintf("ast-%d", time.Now().UnixNano()),
					Role:      "assistant",
					Text:      final,
					CreatedAt: time.Now(),
				})
			}
		}
	}
	s.rev.Add(1)
	s.mu.Unlock()
	s.notifyChange()
	return err
}

// CloseSideThread releases a detached BTW side thread on the backend driver.
// Subagent viewer state is preserved so the user can reopen subagent history.
func (s *Session) CloseSideThread(key string) {
	if s == nil || key == "" {
		return
	}
	s.mu.Lock()
	pr := s.proxy
	st, ok := s.sideThreads[key]
	if !ok || st.Kind != "btw" {
		s.mu.Unlock()
		return
	}
	tid := st.ThreadID
	drv := s.driver
	delete(s.sideThreads, key)
	s.rev.Add(1)
	s.mu.Unlock()
	if pr != nil {
		go func() {
			_, _ = pr.Action(context.Background(), ProxyActionRequest{Action: "side_close", StrVal: key})
		}()
		s.DismissActivity(key)
		s.notifyChange()
		return
	}
	if std, ok := drv.(SideThreadDriver); ok && tid != "" {
		std.CloseSideThread(context.Background(), tid)
	}
	s.DismissActivity(key)
	s.notifyChange()
}
