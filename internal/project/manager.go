package project

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"gotta/internal/vfs"
)

var (
	ErrProjectNotFound = errors.New("project: not found")
	ErrInvalidProject  = errors.New("project: invalid project root")
	ErrFSRequired      = errors.New("project: filesystem required for remote target")
	ErrTaskNotFound    = errors.New("project: custom task not found")
	ErrInvalidTask     = errors.New("project: task command is required")
)

// Manager is the thread-safe persistent registry and lifecycle controller for
// Gotta's projects across local, WSL, and remote SSH targets.
type Manager struct {
	mu        sync.RWMutex
	store     *Store
	registry  *Registry
	projects  map[string]*Project
	nextSubID int
	listeners map[int]func()
	now       func() time.Time
}

// NewManager creates a Manager persisted at storePath using reg.
// If storePath is empty, DefaultStorePath() (%APPDATA%\gotta\projects.json) is used.
// If reg is nil, DefaultRegistry() is used.
func NewManager(storePath string, reg *Registry) (*Manager, error) {
	if storePath == "" {
		var err error
		storePath, err = DefaultStorePath()
		if err != nil {
			return nil, err
		}
	}
	if reg == nil {
		reg = DefaultRegistry()
	}
	store := NewStore(storePath)
	loaded, err := store.Load()
	if err != nil {
		return nil, err
	}
	m := &Manager{
		store:     store,
		registry:  reg,
		projects:  make(map[string]*Project, len(loaded)),
		listeners: map[int]func(){},
		now:       time.Now,
	}
	for _, p := range loaded {
		m.projects[p.ID] = p
	}
	return m, nil
}

// NewDefaultManager creates a Manager backed by DefaultStorePath() and DefaultRegistry().
func NewDefaultManager() (*Manager, error) {
	return NewManager("", nil)
}

// NewInMemoryManager creates a Manager with no disk persistence (handy for tests).
func NewInMemoryManager(reg *Registry) *Manager {
	if reg == nil {
		reg = DefaultRegistry()
	}
	return &Manager{
		registry:  reg,
		projects:  map[string]*Project{},
		listeners: map[int]func(){},
		now:       time.Now,
	}
}

// Registry returns the Analyzer Registry used by this Manager.
func (m *Manager) Registry() *Registry { return m.registry }

// StorePath returns the path to the backing JSON store, or "" if in-memory.
func (m *Manager) StorePath() string { return m.store.Path() }

// OnChange subscribes fn to be invoked whenever the project registry mutates.
// The returned function unsubscribes fn.
func (m *Manager) OnChange(fn func()) func() {
	if fn == nil {
		return func() {}
	}
	m.mu.Lock()
	id := m.nextSubID
	m.nextSubID++
	m.listeners[id] = fn
	m.mu.Unlock()
	return func() {
		m.mu.Lock()
		delete(m.listeners, id)
		m.mu.Unlock()
	}
}

func (m *Manager) notify() {
	m.mu.RLock()
	fns := make([]func(), 0, len(m.listeners))
	for _, fn := range m.listeners {
		fns = append(fns, fn)
	}
	m.mu.RUnlock()
	for _, fn := range fns {
		fn()
	}
}

// Register registers (or updates) a project at (targetID, rootPath), running
// ecosystem analysis over fsys and persisting to disk.
func (m *Manager) Register(ctx context.Context, targetID, rootPath string, fsys vfs.FS) (*Project, error) {
	return m.Open(ctx, targetID, rootPath, fsys)
}

// Open opens or registers a project at (targetID, rootPath), runs ecosystem
// analysis over fsys, updates LastOpenedAt, preserves existing user state
// (Pinned, CustomTasks, valid ActiveSubProject/ActiveEnv), and persists.
func (m *Manager) Open(ctx context.Context, targetID, rootPath string, fsys vfs.FS) (*Project, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	target := NormalizeTargetID(targetID)
	rootPath = strings.TrimSpace(rootPath)
	if rootPath == "" {
		return nil, ErrInvalidProject
	}
	if fsys == nil {
		if target == TargetLocal {
			fsys = vfs.Local
		} else {
			return nil, ErrFSRequired
		}
	}

	if abs, err := fsys.Abs(rootPath); err == nil && abs != "" {
		rootPath = abs
	} else {
		rootPath = fsys.Clean(rootPath)
	}

	// Run VFS analysis outside the lock so slow local/SSH I/O never stalls reads.
	analysis := m.registry.Analyze(ctx, fsys, rootPath)
	id := ProjectID(target, rootPath)
	now := m.now().UTC()

	m.mu.Lock()
	existing := m.projects[id]
	var proj *Project
	if existing != nil {
		proj = existing.Clone()
		proj.RootPath = rootPath
		proj.TargetID = target
		proj.LastOpenedAt = now
		applyAnalysis(proj, analysis)
	} else {
		proj = &Project{
			ID:           id,
			RootPath:     rootPath,
			TargetID:     target,
			LastOpenedAt: now,
		}
		applyAnalysis(proj, analysis)
	}

	m.projects[id] = proj
	err := m.saveLocked()
	result := proj.Clone()
	m.mu.Unlock()

	if err != nil {
		return nil, err
	}
	m.notify()
	return result, nil
}

// Refresh re-analyzes an already-registered project against fsys, preserving
// user customizations (Pinned, LastOpenedAt, CustomTasks, active selections).
func (m *Manager) Refresh(ctx context.Context, id string, fsys vfs.FS) (*Project, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.RLock()
	existing, ok := m.projects[id]
	if !ok {
		m.mu.RUnlock()
		return nil, ErrProjectNotFound
	}
	target := existing.TargetID
	rootPath := existing.RootPath
	m.mu.RUnlock()

	if fsys == nil {
		if target == TargetLocal {
			fsys = vfs.Local
		} else {
			return nil, ErrFSRequired
		}
	}

	analysis := m.registry.Analyze(ctx, fsys, rootPath)

	m.mu.Lock()
	cur, ok := m.projects[id]
	if !ok {
		m.mu.Unlock()
		return nil, ErrProjectNotFound
	}
	updated := cur.Clone()
	applyAnalysis(updated, analysis)
	m.projects[id] = updated
	err := m.saveLocked()
	result := updated.Clone()
	m.mu.Unlock()

	if err != nil {
		return nil, err
	}
	m.notify()
	return result, nil
}

// Remove removes a project from the registry and persists the change.
func (m *Manager) Remove(id string) error {
	m.mu.Lock()
	if _, ok := m.projects[id]; !ok {
		m.mu.Unlock()
		return ErrProjectNotFound
	}
	delete(m.projects, id)
	err := m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	m.notify()
	return nil
}

// Pin sets or clears a project's Pinned flag.
func (m *Manager) Pin(id string, pinned bool) error {
	m.mu.Lock()
	p, ok := m.projects[id]
	if !ok {
		m.mu.Unlock()
		return ErrProjectNotFound
	}
	p.Pinned = pinned
	err := m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	m.notify()
	return nil
}

// Get returns a deep copy of the project with the given ID.
func (m *Manager) Get(id string) (*Project, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.projects[id]
	if !ok {
		return nil, false
	}
	return p.Clone(), true
}

// List returns deep copies of all registered projects sorted with pinned
// projects first, then by LastOpenedAt descending, then by Name ascending.
func (m *Manager) List() []*Project {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Project, 0, len(m.projects))
	for _, p := range m.projects {
		out = append(out, p.Clone())
	}
	sortProjects(out)
	return out
}

// FindByPath locates the deepest registered enclosing project for (targetID, path).
func (m *Manager) FindByPath(targetID, p string) (*Project, bool) {
	target := NormalizeTargetID(targetID)
	canonP := canonicalPathForKey(target, p)
	if canonP == "" {
		return nil, false
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var best *Project
	bestLen := -1
	for _, proj := range m.projects {
		if NormalizeTargetID(proj.TargetID) != target {
			continue
		}
		canonRoot := canonicalPathForKey(target, proj.RootPath)
		if canonRoot == "" {
			continue
		}
		if pathWithinRoot(canonP, canonRoot) && len(canonRoot) > bestLen {
			best = proj
			bestLen = len(canonRoot)
		}
	}
	if best == nil {
		return nil, false
	}
	return best.Clone(), true
}

// SetActiveSubProject selects the active sub-project (by ID or Name, or "" to clear).
func (m *Manager) SetActiveSubProject(id, sub string) error {
	m.mu.Lock()
	p, ok := m.projects[id]
	if !ok {
		m.mu.Unlock()
		return ErrProjectNotFound
	}
	sub = strings.TrimSpace(sub)
	if sub != "" {
		for _, sp := range p.SubProjects {
			if sp.ID == sub || sp.Name == sub {
				sub = sp.ID
				break
			}
		}
	}
	p.ActiveSubProject = sub
	err := m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	m.notify()
	return nil
}

// SetActiveSolution updates the active solution file for a project and, when
// fsys is provided for a C# project, re-analyzes sub-projects and tasks scoped
// to that solution while preserving the full discovered Solutions list.
func (m *Manager) SetActiveSolution(ctx context.Context, id, solutionRel string, fsys vfs.FS) (*Project, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.RLock()
	existing, ok := m.projects[id]
	if !ok {
		m.mu.RUnlock()
		return nil, ErrProjectNotFound
	}
	kind := existing.Kind
	rootPath := existing.RootPath
	target := existing.TargetID
	m.mu.RUnlock()

	if fsys == nil && target == TargetLocal {
		fsys = vfs.Local
	}
	solClean := cleanRelSlash(solutionRel)
	var reanalyzed *Analysis
	if fsys != nil && kind == KindCSharp {
		if a, ok := AnalyzeDotNetForSolution(ctx, fsys, rootPath, solClean); ok {
			reanalyzed = a
		}
	}

	m.mu.Lock()
	p, ok := m.projects[id]
	if !ok {
		m.mu.Unlock()
		return nil, ErrProjectNotFound
	}
	updated := p.Clone()
	if reanalyzed != nil {
		updated.SolutionFile = solClean
		applyAnalysis(updated, reanalyzed)
		if solClean != "" {
			updated.SolutionFile = solClean
		}
	} else {
		updated.SolutionFile = solClean
	}
	m.projects[id] = updated
	err := m.saveLocked()
	result := updated.Clone()
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	m.notify()
	return result, nil
}

// SetActiveEnv selects the active environment (by ID or Name, or "" to clear).
func (m *Manager) SetActiveEnv(id, env string) error {
	m.mu.Lock()
	p, ok := m.projects[id]
	if !ok {
		m.mu.Unlock()
		return ErrProjectNotFound
	}
	env = strings.TrimSpace(env)
	if env != "" {
		for _, e := range p.Environments {
			if e.ID == env || e.Name == env {
				env = e.ID
				break
			}
		}
	}
	p.ActiveEnv = env
	err := m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	m.notify()
	return nil
}

// AddCustomTask adds or updates a user-defined task on the project.
func (m *Manager) AddCustomTask(id string, task Task) error {
	if strings.TrimSpace(task.Command) == "" {
		return ErrInvalidTask
	}
	task = task.Clone()
	if task.Kind == "" {
		task.Kind = TaskCustom
	}
	if strings.TrimSpace(task.Name) == "" {
		task.Name = task.CommandLine()
	}

	m.mu.Lock()
	p, ok := m.projects[id]
	if !ok {
		m.mu.Unlock()
		return ErrProjectNotFound
	}

	if strings.TrimSpace(task.ID) == "" {
		task.ID = generateCustomTaskID(p.CustomTasks, task.Name)
	}
	replaced := false
	for i := range p.CustomTasks {
		if p.CustomTasks[i].ID == task.ID {
			p.CustomTasks[i] = task
			replaced = true
			break
		}
	}
	if !replaced {
		p.CustomTasks = append(p.CustomTasks, task)
	}
	err := m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	m.notify()
	return nil
}

// RemoveCustomTask deletes a user-defined task by ID from the project.
func (m *Manager) RemoveCustomTask(id, taskID string) error {
	m.mu.Lock()
	p, ok := m.projects[id]
	if !ok {
		m.mu.Unlock()
		return ErrProjectNotFound
	}
	idx := -1
	for i := range p.CustomTasks {
		if p.CustomTasks[i].ID == taskID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return ErrTaskNotFound
	}
	p.CustomTasks = append(p.CustomTasks[:idx], p.CustomTasks[idx+1:]...)
	err := m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		return err
	}
	m.notify()
	return nil
}

// TasksFor returns the merged list of auto-detected and custom tasks for project id.
// Custom tasks sharing an ID with an auto-detected task override it in-place;
// remaining custom tasks are appended in order.
func (m *Manager) TasksFor(id string) []Task {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.projects[id]
	if !ok {
		return nil
	}

	customByID := make(map[string]Task, len(p.CustomTasks))
	for _, ct := range p.CustomTasks {
		customByID[ct.ID] = ct
	}

	usedCustom := make(map[string]bool, len(p.CustomTasks))
	out := make([]Task, 0, len(p.Tasks)+len(p.CustomTasks))
	for _, t := range p.Tasks {
		if override, ok := customByID[t.ID]; ok {
			out = append(out, override.Clone())
			usedCustom[t.ID] = true
		} else {
			out = append(out, t.Clone())
		}
	}
	for _, ct := range p.CustomTasks {
		if !usedCustom[ct.ID] {
			out = append(out, ct.Clone())
		}
	}
	return out
}

func (m *Manager) saveLocked() error {
	if m.store == nil {
		return nil
	}
	snapshot := make([]*Project, 0, len(m.projects))
	for _, p := range m.projects {
		snapshot = append(snapshot, p.Clone())
	}
	sortProjects(snapshot)
	return m.store.Save(snapshot)
}

func applyAnalysis(proj *Project, a *Analysis) {
	if a == nil {
		return
	}
	proj.Name = a.Name
	proj.Kind = a.Kind
	proj.KindLabel = a.KindLabel
	if proj.KindLabel == "" {
		proj.KindLabel = proj.Kind.Label()
	}
	proj.Solutions = append([]string(nil), a.Solutions...)
	prevSol := strings.TrimSpace(proj.SolutionFile)
	if prevSol != "" && len(a.Solutions) > 0 {
		matched := ""
		for _, s := range a.Solutions {
			if strings.EqualFold(s, prevSol) {
				matched = s
				break
			}
		}
		if matched != "" {
			proj.SolutionFile = matched
		} else {
			proj.SolutionFile = a.SolutionFile
		}
	} else {
		proj.SolutionFile = a.SolutionFile
	}
	proj.SubProjects = nil
	if len(a.SubProjects) > 0 {
		proj.SubProjects = make([]SubProject, len(a.SubProjects))
		for i, sp := range a.SubProjects {
			proj.SubProjects[i] = sp.Clone()
		}
	}
	proj.Tasks = nil
	if len(a.Tasks) > 0 {
		proj.Tasks = make([]Task, len(a.Tasks))
		for i, t := range a.Tasks {
			proj.Tasks[i] = t.Clone()
		}
	}
	proj.Environments = nil
	if len(a.Environments) > 0 {
		proj.Environments = make([]Environment, len(a.Environments))
		for i, e := range a.Environments {
			proj.Environments[i] = e.Clone()
		}
	}
	proj.Metadata = cloneStringMap(a.Metadata)

	// Reconcile ActiveSubProject: preserve if still valid, else pick default Exe or first.
	if proj.ActiveSubProject != "" && len(proj.SubProjects) > 0 {
		stillValid := false
		for _, sp := range proj.SubProjects {
			if sp.ID == proj.ActiveSubProject {
				stillValid = true
				break
			}
		}
		if !stillValid {
			proj.ActiveSubProject = ""
		}
	}
	if proj.ActiveSubProject == "" && len(proj.SubProjects) > 0 {
		for _, sp := range proj.SubProjects {
			if sp.OutputType == "Exe" {
				proj.ActiveSubProject = sp.ID
				break
			}
		}
		if proj.ActiveSubProject == "" {
			proj.ActiveSubProject = proj.SubProjects[0].ID
		}
	}

	// Reconcile ActiveEnv: preserve if still valid, else pick Default or first.
	if proj.ActiveEnv != "" && len(proj.Environments) > 0 {
		stillValid := false
		for _, e := range proj.Environments {
			if e.ID == proj.ActiveEnv {
				stillValid = true
				break
			}
		}
		if !stillValid {
			proj.ActiveEnv = ""
		}
	}
	if proj.ActiveEnv == "" && len(proj.Environments) > 0 {
		for _, e := range proj.Environments {
			if e.Default {
				proj.ActiveEnv = e.ID
				break
			}
		}
		if proj.ActiveEnv == "" {
			proj.ActiveEnv = proj.Environments[0].ID
		}
	}
}

func sortProjects(list []*Project) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Pinned != list[j].Pinned {
			return list[i].Pinned
		}
		if !list[i].LastOpenedAt.Equal(list[j].LastOpenedAt) {
			return list[i].LastOpenedAt.After(list[j].LastOpenedAt)
		}
		ni, nj := strings.ToLower(list[i].Name), strings.ToLower(list[j].Name)
		if ni != nj {
			return ni < nj
		}
		return list[i].ID < list[j].ID
	})
}

func pathWithinRoot(canonPath, canonRoot string) bool {
	if canonPath == canonRoot {
		return true
	}
	if strings.HasSuffix(canonRoot, "/") || strings.HasSuffix(canonRoot, `\`) {
		return strings.HasPrefix(canonPath, canonRoot)
	}
	if strings.HasPrefix(canonPath, canonRoot) && len(canonPath) > len(canonRoot) {
		next := canonPath[len(canonRoot)]
		return next == '/' || next == '\\'
	}
	return false
}

func generateCustomTaskID(existing []Task, name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if b.Len() > 0 {
			last := b.String()[b.Len()-1]
			if last != '-' {
				b.WriteByte('-')
			}
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		slug = "task"
	}
	base := "custom:" + slug
	has := func(candidate string) bool {
		for _, t := range existing {
			if t.ID == candidate {
				return true
			}
		}
		return false
	}
	if !has(base) {
		return base
	}
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if !has(cand) {
			return cand
		}
	}
}
