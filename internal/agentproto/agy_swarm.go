package agentproto

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

var (
	agySwarmPollInterval atomic.Int64
	agyBrainRootOverride atomic.Value // string
)

func init() {
	agySwarmPollInterval.Store(int64(1500 * time.Millisecond))
	agyBrainRootOverride.Store("")
}

func getAgySwarmPollInterval() time.Duration {
	if ns := agySwarmPollInterval.Load(); ns > 0 {
		return time.Duration(ns)
	}
	return 1500 * time.Millisecond
}

func getAgyBrainRootOverride() string {
	if v, ok := agyBrainRootOverride.Load().(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

const (
	agyMaxBoardMessages     = 200
	agyMaxTranscriptTailB   = 512 * 1024
	agyMaxTranscriptSteps   = 160
	agyTranscriptLineMaxBuf = 256 * 1024
)

func agyBrainRoots() []string {
	if ov := getAgyBrainRootOverride(); ov != "" {
		return []string{ov}
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".gemini", "antigravity-cli", "brain"),
		filepath.Join(home, ".gemini", "antigravity", "brain"),
	}
}

func findAgySessionBrain(sessionID string) (brainRoot, sessionDir string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || strings.ContainsAny(sid, `/\`) {
		return "", ""
	}
	for _, root := range agyBrainRoots() {
		cand := filepath.Join(root, sid)
		if fi, err := os.Stat(cand); err == nil && fi.IsDir() {
			return root, cand
		}
	}
	return "", ""
}

func (d *acpDriver) startAgySwarmWatcher(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	d.mu.Lock()
	stopCh := d.stopCh
	d.mu.Unlock()
	if stopCh == nil {
		return
	}
	d.agyWG.Add(1)
	go func() {
		defer d.agyWG.Done()
		select {
		case <-stopCh:
			return
		default:
		}
		d.scanAgyBrainOnce(sid)
		tk := time.NewTicker(getAgySwarmPollInterval())
		defer tk.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-tk.C:
				d.scanAgyBrainOnce(sid)
			}
		}
	}()
}

func agyFileFingerprint(b *strings.Builder, label, path string) {
	fi, err := os.Stat(path)
	if err != nil {
		b.WriteString(label)
		b.WriteString(":missing;")
		return
	}
	fmt.Fprintf(b, "%s:%d:%d;", label, fi.Size(), fi.ModTime().UnixNano())
}

type agySwarmMetaFile struct {
	Version   int    `json:"version"`
	Backend   string `json:"backend"`
	SwarmID   string `json:"swarm_id"`
	CreatedAt string `json:"created_at"`
}

type agyMembersFile struct {
	Title   string                     `json:"title"`
	Members map[string]agyMemberRecord `json:"members"`
}

type agyMemberRecord struct {
	ConversationID string `json:"conversation_id"`
	Role           string `json:"role"`
	Model          string `json:"model"`
	AppliedModel   string `json:"applied_model"`
	WorkspaceMode  string `json:"workspace_mode"`
	Phase          string `json:"phase"`
	WakeMode       string `json:"wake_mode"`
	WaitSince      int    `json:"wait_since"`
	LastReadSeq    int    `json:"last_read_seq"`
	Killed         bool   `json:"killed"`
}

type agyPlanFile struct {
	Goal struct {
		Title string `json:"title"`
		Line  string `json:"line"`
	} `json:"goal"`
	Tasks   map[string]string `json:"tasks"`
	Threads []SwarmThread     `json:"threads"`
}

type agySubagentFile struct {
	ConversationID     string `json:"conversationId"`
	SubagentDescriptor struct {
		TypeName string `json:"typeName"`
		Role     string `json:"role"`
	} `json:"subagentDescriptor"`
	State         string   `json:"state"`
	WorkspaceUris []string `json:"workspaceUris"`
}

func agyMemberStatus(rec agyMemberRecord) string {
	if rec.Killed {
		return "killed"
	}
	if strings.EqualFold(rec.WakeMode, "working") {
		return "working"
	}
	if strings.EqualFold(rec.Phase, "STOPPED") {
		return "stopped"
	}
	return "waiting"
}

func readAgyBoardMessages(path string) []SwarmMessage {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	var msgs []SwarmMessage
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var m SwarmMessage
		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		if m.Agent == "" && strings.TrimSpace(m.Text) == "" {
			continue
		}
		msgs = append(msgs, m)
	}
	if len(msgs) > agyMaxBoardMessages {
		msgs = msgs[len(msgs)-agyMaxBoardMessages:]
	}
	return msgs
}

func (d *acpDriver) scanAgyBrainOnce(sessionID string) {
	brainRoot, sessDir := findAgySessionBrain(sessionID)
	if sessDir == "" {
		return
	}
	sysDir := filepath.Join(sessDir, ".system_generated")
	swarmDir := filepath.Join(sysDir, "swarm")
	subDir := filepath.Join(sysDir, "subagents")

	var fp strings.Builder
	agyFileFingerprint(&fp, "sw", filepath.Join(swarmDir, "swarm.json"))
	agyFileFingerprint(&fp, "mb", filepath.Join(swarmDir, "members.json"))
	agyFileFingerprint(&fp, "pl", filepath.Join(swarmDir, "plan.json"))
	agyFileFingerprint(&fp, "bd", filepath.Join(swarmDir, "board.jsonl"))

	subEntries, _ := os.ReadDir(subDir)
	var subFiles []string
	for _, e := range subEntries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		p := filepath.Join(subDir, e.Name())
		subFiles = append(subFiles, p)
	}
	sort.Strings(subFiles)
	for _, p := range subFiles {
		agyFileFingerprint(&fp, filepath.Base(p), p)
	}
	curFP := fp.String()

	d.mu.Lock()
	if d.closed || curFP == d.agyLastFP {
		d.mu.Unlock()
		return
	}
	d.agyBrainRoot = brainRoot
	d.agyLastFP = curFP
	d.mu.Unlock()

	var swMeta agySwarmMetaFile
	hasSwarmMeta := false
	if b, err := os.ReadFile(filepath.Join(swarmDir, "swarm.json")); err == nil && json.Unmarshal(b, &swMeta) == nil && swMeta.SwarmID != "" {
		hasSwarmMeta = true
	}
	var mbFile agyMembersFile
	hasMembers := false
	if b, err := os.ReadFile(filepath.Join(swarmDir, "members.json")); err == nil && json.Unmarshal(b, &mbFile) == nil && (len(mbFile.Members) > 0 || mbFile.Title != "") {
		hasMembers = true
	}
	var plFile agyPlanFile
	hasPlan := false
	if b, err := os.ReadFile(filepath.Join(swarmDir, "plan.json")); err == nil && json.Unmarshal(b, &plFile) == nil {
		hasPlan = true
	}
	boardMsgs := readAgyBoardMessages(filepath.Join(swarmDir, "board.jsonl"))

	briefByAgent := map[string]string{}
	for _, msg := range boardMsgs {
		txt := strings.TrimSpace(msg.Text)
		if !strings.HasPrefix(txt, "@") {
			continue
		}
		fields := strings.Fields(txt)
		if len(fields) == 0 {
			continue
		}
		target := strings.ToLower(strings.TrimPrefix(fields[0], "@"))
		if target != "" && briefByAgent[target] == "" {
			briefByAgent[target] = txt
		}
	}

	swarmMemberByConv := map[string]SwarmMember{}
	if hasSwarmMeta || hasMembers || hasPlan || len(boardMsgs) > 0 {
		members := make([]SwarmMember, 0, len(mbFile.Members))
		for name, rec := range mbFile.Members {
			mdl := strings.TrimSpace(rec.AppliedModel)
			if mdl == "" {
				mdl = strings.TrimSpace(rec.Model)
			}
			task := ""
			if hasPlan && plFile.Tasks != nil {
				task = strings.TrimSpace(plFile.Tasks[name])
			}
			sm := SwarmMember{
				Name:           name,
				ConversationID: strings.TrimSpace(rec.ConversationID),
				Role:           strings.TrimSpace(rec.Role),
				Model:          mdl,
				WorkspaceMode:  strings.TrimSpace(rec.WorkspaceMode),
				Status:         agyMemberStatus(rec),
				Task:           task,
				WaitSince:      rec.WaitSince,
				LastReadSeq:    rec.LastReadSeq,
				Killed:         rec.Killed,
			}
			members = append(members, sm)
			if sm.ConversationID != "" {
				swarmMemberByConv[sm.ConversationID] = sm
			}
		}
		sort.Slice(members, func(i, j int) bool {
			ic := strings.EqualFold(members[i].Role, "coordinator")
			jc := strings.EqualFold(members[j].Role, "coordinator")
			if ic != jc {
				return ic
			}
			return strings.ToLower(members[i].Name) < strings.ToLower(members[j].Name)
		})
		sw := &SwarmState{
			ID:        swMeta.SwarmID,
			Title:     strings.TrimSpace(mbFile.Title),
			GoalTitle: strings.TrimSpace(plFile.Goal.Title),
			GoalLine:  strings.TrimSpace(plFile.Goal.Line),
			Backend:   strings.TrimSpace(swMeta.Backend),
			CreatedAt: strings.TrimSpace(swMeta.CreatedAt),
			Members:   members,
			Threads:   plFile.Threads,
			Messages:  boardMsgs,
		}
		if sw.Title == "" {
			sw.Title = sw.GoalTitle
		}
		if sw.ID == "" {
			sw.ID = sessionID
		}
		d.emit(Event{Kind: "swarm_update", Swarm: sw})
	}

	// Merge subagent records from members.json (excluding coordinator) and subagents/*.json.
	type mergedSub struct {
		convID string
		title  string
		role   string
		model  string
		prompt string
		status string
	}
	merged := map[string]mergedSub{}
	for convID, sm := range swarmMemberByConv {
		if strings.EqualFold(sm.Role, "coordinator") {
			continue
		}
		prompt := sm.Task
		if prompt == "" {
			prompt = briefByAgent[strings.ToLower(sm.Name)]
		}
		st := "done"
		switch sm.Status {
		case "working":
			st = "running"
		case "waiting", "stopped", "killed":
			st = "done"
		}
		merged[convID] = mergedSub{
			convID: convID,
			title:  sm.Name,
			role:   firstNonEmpty(sm.Role, "worker"),
			model:  sm.Model,
			prompt: prompt,
			status: st,
		}
	}
	for _, p := range subFiles {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var sf agySubagentFile
		if json.Unmarshal(b, &sf) != nil || strings.TrimSpace(sf.ConversationID) == "" {
			continue
		}
		convID := strings.TrimSpace(sf.ConversationID)
		ms, exists := merged[convID]
		if !exists {
			ms = mergedSub{
				convID: convID,
				title:  firstNonEmpty(sf.SubagentDescriptor.Role, sf.SubagentDescriptor.TypeName, shortThreadID(convID)),
				role:   firstNonEmpty(sf.SubagentDescriptor.TypeName, "subagent"),
			}
			upState := strings.ToUpper(sf.State)
			switch {
			case strings.Contains(upState, "ERROR") || strings.Contains(upState, "FAIL"):
				ms.status = "error"
			case strings.Contains(upState, "ALIVE") || strings.Contains(upState, "RUNNING"):
				ms.status = "running"
			default:
				ms.status = "done"
			}
		} else {
			if ms.title == "" {
				ms.title = firstNonEmpty(sf.SubagentDescriptor.Role, shortThreadID(convID))
			}
			if ms.role == "" {
				ms.role = firstNonEmpty(sf.SubagentDescriptor.TypeName, "worker")
			}
		}
		merged[convID] = ms
	}

	now := time.Now()
	for convID, ms := range merged {
		sig := fmt.Sprintf("%s|%s|%s|%s|%s", ms.title, ms.role, ms.model, ms.status, ms.prompt)
		d.mu.Lock()
		if d.agySubSigs == nil {
			d.agySubSigs = map[string]string{}
		}
		if d.agySubSigs[convID] == sig {
			d.mu.Unlock()
			continue
		}
		d.agySubSigs[convID] = sig
		d.mu.Unlock()

		card := ActivityCard{
			ID:        "agy-sub-" + convID,
			Kind:      "subagent",
			Title:     ms.title,
			Role:      ms.role,
			Model:     ms.model,
			Prompt:    ms.prompt,
			Status:    ms.status,
			ThreadIDs: []string{convID},
			StartedAt: now,
			UpdatedAt: now,
		}
		d.emit(Event{Kind: "activity_upsert", Activity: &card})
	}
}

func findAgyTranscriptFile(preferredRoot, threadID string) string {
	tid := strings.TrimSpace(threadID)
	if tid == "" || strings.ContainsAny(tid, `/\`) {
		return ""
	}
	var roots []string
	if strings.TrimSpace(preferredRoot) != "" {
		roots = append(roots, preferredRoot)
	}
	for _, r := range agyBrainRoots() {
		if r != preferredRoot {
			roots = append(roots, r)
		}
	}
	for _, root := range roots {
		cand := filepath.Join(root, tid, ".system_generated", "logs", "transcript.jsonl")
		if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
			return cand
		}
	}
	return ""
}

type agyTranscriptStep struct {
	StepIndex int    `json:"step_index"`
	Source    string `json:"source"`
	Type      string `json:"type"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
	Content   string `json:"content"`
	ToolCalls []struct {
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	} `json:"tool_calls"`
}

func cleanAgyUserRequest(s string) string {
	s = strings.TrimSpace(s)
	if start := strings.Index(s, "<USER_REQUEST>"); start >= 0 {
		s = s[start+len("<USER_REQUEST>"):]
		if end := strings.Index(s, "</USER_REQUEST>"); end >= 0 {
			s = s[:end]
		}
	}
	if idx := strings.Index(s, "<ADDITIONAL_METADATA>"); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

func summarizeAgyToolCall(name string, args map[string]any) string {
	if len(args) == 0 {
		return name
	}
	for _, k := range []string{"CommandLine", "Path", "query", "Recipient", "toolSummary", "text"} {
		if v, ok := args[k]; ok {
			str := strings.Trim(strings.TrimSpace(fmt.Sprint(v)), `"`)
			if str != "" {
				r := []rune(str)
				if len(r) > 96 {
					str = string(r[:96]) + "…"
				}
				return name + " — " + str
			}
		}
	}
	return name
}

func (d *acpDriver) ReadSubagentThread(_ context.Context, threadID string) ([]SideMessage, error) {
	d.mu.Lock()
	root := d.agyBrainRoot
	d.mu.Unlock()
	path := findAgyTranscriptFile(root, threadID)
	if path == "" {
		return nil, fmt.Errorf("transcript not found for %s", threadID)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	skipFirst := false
	if fi.Size() > agyMaxTranscriptTailB {
		if _, err := f.Seek(fi.Size()-agyMaxTranscriptTailB, io.SeekStart); err == nil {
			skipFirst = true
		}
	}

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), agyTranscriptLineMaxBuf)
	var steps []agyTranscriptStep
	first := true
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if first && skipFirst {
			first = false
			continue
		}
		first = false
		if line == "" {
			continue
		}
		var st agyTranscriptStep
		if json.Unmarshal([]byte(line), &st) != nil {
			continue
		}
		steps = append(steps, st)
	}
	if len(steps) > agyMaxTranscriptSteps {
		steps = steps[len(steps)-agyMaxTranscriptSteps:]
	}

	var msgs []SideMessage
	var fallbackSys string
	for _, st := range steps {
		var ts time.Time
		if st.CreatedAt != "" {
			if parsed, perr := time.Parse(time.RFC3339, st.CreatedAt); perr == nil {
				ts = parsed
			}
		}
		switch strings.ToUpper(st.Type) {
		case "USER_INPUT":
			txt := cleanAgyUserRequest(st.Content)
			if txt != "" {
				msgs = append(msgs, SideMessage{
					ID:        fmt.Sprintf("srv-u-%d", st.StepIndex),
					Role:      "user",
					Text:      txt,
					CreatedAt: ts,
				})
			}
		case "PLANNER_RESPONSE":
			for i, tc := range st.ToolCalls {
				if strings.TrimSpace(tc.Name) == "" {
					continue
				}
				msgs = append(msgs, SideMessage{
					ID:        fmt.Sprintf("srv-tc-%d-%d", st.StepIndex, i),
					Role:      "tool",
					ToolName:  tc.Name,
					Text:      summarizeAgyToolCall(tc.Name, tc.Args),
					Status:    "done",
					CreatedAt: ts,
				})
			}
			if txt := strings.TrimSpace(st.Content); txt != "" {
				msgs = append(msgs, SideMessage{
					ID:        fmt.Sprintf("srv-a-%d", st.StepIndex),
					Role:      "assistant",
					Text:      txt,
					CreatedAt: ts,
				})
			}
		case "SYSTEM_MESSAGE":
			if fallbackSys == "" {
				if txt := strings.TrimSpace(st.Content); txt != "" {
					fallbackSys = txt
				}
			}
		}
	}
	if len(msgs) == 0 && fallbackSys != "" {
		msgs = append(msgs, SideMessage{
			ID:   "srv-sys-0",
			Role: "system",
			Text: fallbackSys,
		})
	}
	return msgs, nil
}

func (d *acpDriver) SendSubagentTurn(_ context.Context, _ string, _ string, _ func(string)) (string, error) {
	return "", fmt.Errorf("direct messaging to ACP subagent threads is not supported")
}
