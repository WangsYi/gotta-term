package workspace

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"gotta/internal/agentproto"
	"gotta/internal/mcphub"
)

type workflowPoolKey struct {
	agentID string
	cwd     string
}

type pooledWorkflowSession struct {
	key       workflowPoolKey
	sess      *agentproto.Session
	claudeCfg string
	notifyCh  chan struct{}
}

func (e *pooledWorkflowSession) close() {
	if e == nil {
		return
	}
	if e.sess != nil {
		e.sess.Close()
	}
	if e.claudeCfg != "" {
		mcphub.CleanupClaudeMCPConfig(e.claudeCfg)
	}
}

func normalizeWorkflowPoolKey(agentID, cwd string) workflowPoolKey {
	aid := strings.ToLower(strings.TrimSpace(agentID))
	if aid == "" {
		aid = "claude"
	}
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		dir = "."
	}
	dir = filepath.Clean(dir)
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	return workflowPoolKey{agentID: aid, cwd: dir}
}

// workflowSessionPool reuses live structured agent sessions across sequential
// workflow nodes that share the same (runID, agentID, cwd), isolating parallel
// nodes on separate sessions and tearing everything down when a run ends.
type workflowSessionPool struct {
	createFn func(ctx context.Context, agentID, cwd string) (*agentproto.Session, string, error)

	mu     sync.Mutex
	idle   map[string]map[workflowPoolKey][]*pooledWorkflowSession
	active map[string]int
	closed map[string]bool
}

func newWorkflowSessionPool(createFn func(ctx context.Context, agentID, cwd string) (*agentproto.Session, string, error)) *workflowSessionPool {
	return &workflowSessionPool{
		createFn: createFn,
		idle:     map[string]map[workflowPoolKey][]*pooledWorkflowSession{},
		active:   map[string]int{},
		closed:   map[string]bool{},
	}
}

func (p *workflowSessionPool) acquire(ctx context.Context, runID, agentID, cwd string) (*pooledWorkflowSession, error) {
	key := normalizeWorkflowPoolKey(agentID, cwd)

	var stale []*pooledWorkflowSession
	p.mu.Lock()
	if runID != "" && !p.closed[runID] {
		if byKey := p.idle[runID]; byKey != nil {
			list := byKey[key]
			for len(list) > 0 {
				last := list[len(list)-1]
				list = list[:len(list)-1]
				if last.sess != nil && !last.sess.Exited() {
					if len(list) == 0 {
						delete(byKey, key)
					} else {
						byKey[key] = list
					}
					if len(byKey) == 0 {
						delete(p.idle, runID)
					}
					p.active[runID]++
					p.mu.Unlock()
					for _, s := range stale {
						s.close()
					}
					return last, nil
				}
				stale = append(stale, last)
			}
			delete(byKey, key)
			if len(byKey) == 0 {
				delete(p.idle, runID)
			}
		}
	}
	if runID != "" {
		p.active[runID]++
	}
	p.mu.Unlock()

	for _, s := range stale {
		s.close()
	}

	sess, claudeCfg, err := p.createFn(ctx, key.agentID, strings.TrimSpace(cwd))
	if err != nil {
		if runID != "" {
			p.mu.Lock()
			p.releaseActiveLocked(runID)
			p.mu.Unlock()
		}
		return nil, err
	}
	entry := &pooledWorkflowSession{
		key:       key,
		sess:      sess,
		claudeCfg: claudeCfg,
		notifyCh:  make(chan struct{}, 1),
	}
	sess.OnChange(func() {
		select {
		case entry.notifyCh <- struct{}{}:
		default:
		}
	})
	return entry, nil
}

func (p *workflowSessionPool) releaseActiveLocked(runID string) {
	if p.active[runID] <= 1 {
		delete(p.active, runID)
		delete(p.closed, runID)
	} else {
		p.active[runID]--
	}
}

func (p *workflowSessionPool) release(runID string, entry *pooledWorkflowSession, reusable bool) {
	if entry == nil {
		return
	}
	shouldClose := true
	p.mu.Lock()
	if runID != "" {
		canKeep := reusable && !p.closed[runID] && entry.sess != nil && !entry.sess.Exited()
		if p.active[runID] <= 1 {
			delete(p.active, runID)
			if !canKeep {
				delete(p.closed, runID)
			}
		} else {
			p.active[runID]--
		}
		if canKeep {
			byKey := p.idle[runID]
			if byKey == nil {
				byKey = map[workflowPoolKey][]*pooledWorkflowSession{}
				p.idle[runID] = byKey
			}
			byKey[entry.key] = append(byKey[entry.key], entry)
			shouldClose = false
		}
	}
	p.mu.Unlock()

	if shouldClose {
		entry.close()
	}
}

func (p *workflowSessionPool) RunNode(ctx context.Context, runID, agentID, cwd, prompt string) (string, error) {
	if strings.TrimSpace(prompt) == "" {
		return "", nil
	}
	entry, err := p.acquire(ctx, runID, agentID, cwd)
	if err != nil {
		return "", err
	}
	out, turnErr := runWorkflowTurn(ctx, entry, prompt)
	p.release(runID, entry, turnErr == nil && entry.sess != nil && !entry.sess.Exited())
	return out, turnErr
}

func runWorkflowTurn(ctx context.Context, entry *pooledWorkflowSession, prompt string) (string, error) {
	prevLen := len(entry.sess.Snapshot().Entries)
	// Drain any stale wakeup signal left over from a previous turn or init.
	select {
	case <-entry.notifyCh:
	default:
	}

	if err := entry.sess.SendPrompt(ctx, prompt); err != nil {
		return "", err
	}
	for {
		s := entry.sess.Snapshot()
		switch s.State {
		case agentproto.StateDone:
			for i := len(s.Entries) - 1; i >= prevLen; i-- {
				if s.Entries[i].Kind == agentproto.EntryAssistant {
					return strings.TrimSpace(s.Entries[i].Text), nil
				}
			}
			return "", nil
		case agentproto.StateError, agentproto.StateExited:
			if s.Err != "" {
				return "", fmt.Errorf("%s", s.Err)
			}
			return "", fmt.Errorf("agent exited (%s)", s.State)
		}
		select {
		case <-ctx.Done():
			_ = entry.sess.Cancel()
			return "", ctx.Err()
		case <-entry.notifyCh:
		}
	}
}

func (p *workflowSessionPool) CloseRun(runID string) {
	if p == nil || runID == "" {
		return
	}
	var toClose []*pooledWorkflowSession
	p.mu.Lock()
	if byKey := p.idle[runID]; byKey != nil {
		for _, list := range byKey {
			toClose = append(toClose, list...)
		}
		delete(p.idle, runID)
	}
	if p.active[runID] > 0 {
		p.closed[runID] = true
	} else {
		delete(p.closed, runID)
	}
	p.mu.Unlock()

	for _, e := range toClose {
		e.close()
	}
}

func (p *workflowSessionPool) CloseAll() {
	if p == nil {
		return
	}
	var toClose []*pooledWorkflowSession
	p.mu.Lock()
	for runID, byKey := range p.idle {
		for _, list := range byKey {
			toClose = append(toClose, list...)
		}
		delete(p.idle, runID)
	}
	for runID, cnt := range p.active {
		if cnt > 0 {
			p.closed[runID] = true
		}
	}
	p.mu.Unlock()

	for _, e := range toClose {
		e.close()
	}
}
