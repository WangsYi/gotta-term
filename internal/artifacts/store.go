// Package artifacts stores versioned agent outputs (markdown, HTML, code, diffs)
// with inline line annotations that can be formatted back into agent prompts.
package artifacts

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gotta/internal/config"
)

// Kind constants for supported artifact content types.
const (
	KindMarkdown = "markdown"
	KindHTML     = "html"
	KindCode     = "code"
	KindDiff     = "diff"
)

// Version holds a single immutable snapshot of an artifact's contents.
type Version struct {
	Num       int       `json:"num"`
	Content   string    `json:"content"`
	Summary   string    `json:"summary,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Annotation represents a user review note pinned to a line or quote of an artifact.
type Annotation struct {
	ID        string    `json:"id"`
	Line      int       `json:"line,omitempty"`
	Quote     string    `json:"quote,omitempty"`
	Body      string    `json:"body"`
	Resolved  bool      `json:"resolved,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Artifact is a versioned, annotatable output produced by an agent or user.
type Artifact struct {
	ID          string       `json:"id"`
	Title       string       `json:"title"`
	Kind        string       `json:"kind"` // "markdown" | "html" | "code" | "diff"
	Language    string       `json:"language,omitempty"`
	SessionID   string       `json:"session_id,omitempty"`
	ProjectDir  string       `json:"project_dir,omitempty"`
	Versions    []Version    `json:"versions"`
	Annotations []Annotation `json:"annotations,omitempty"`
	UpdatedAt   time.Time    `json:"updated_at"`
}

// Latest returns the most recent Version, or a zero Version if empty.
func (a Artifact) Latest() Version {
	if len(a.Versions) == 0 {
		return Version{}
	}
	return a.Versions[len(a.Versions)-1]
}

// UnresolvedCount returns the number of annotations that have not been resolved.
func (a Artifact) UnresolvedCount() int {
	n := 0
	for _, ann := range a.Annotations {
		if !ann.Resolved {
			n++
		}
	}
	return n
}

func cloneArtifact(a Artifact) Artifact {
	out := a
	if a.Versions != nil {
		out.Versions = make([]Version, len(a.Versions))
		copy(out.Versions, a.Versions)
	}
	if a.Annotations != nil {
		out.Annotations = make([]Annotation, len(a.Annotations))
		copy(out.Annotations, a.Annotations)
	}
	return out
}

type persistedFile struct {
	Artifacts []Artifact `json:"artifacts"`
}

// Store persists versioned artifacts and annotations as atomic JSON.
type Store struct {
	mu      sync.RWMutex
	path    string
	items   map[string]Artifact
	nextSeq atomic.Int64
}

// NewStore creates a Store backed by path (defaults to `<config.Dir()>/artifacts.json`).
func NewStore(path string) *Store {
	path = strings.TrimSpace(path)
	if path == "" {
		if dir, err := config.Dir(); err == nil {
			path = filepath.Join(dir, "artifacts.json")
		}
	}
	s := &Store{
		path:  path,
		items: map[string]Artifact{},
	}
	_ = s.Load()
	return s
}

func (s *Store) nextID(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, s.nextSeq.Add(1))
}

func normalizeKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case KindHTML:
		return KindHTML
	case KindCode:
		return KindCode
	case KindDiff:
		return KindDiff
	default:
		return KindMarkdown
	}
}

func normDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	return strings.ToLower(filepath.Clean(dir))
}

// Load reads artifacts from disk. Missing files are treated as empty stores.
func (s *Store) Load() error {
	if s == nil || s.path == "" {
		return nil
	}
	b, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var pf persistedFile
	if err := json.Unmarshal(b, &pf); err != nil {
		return err
	}
	var maxSeq int64
	bump := func(id string) {
		if idx := strings.LastIndexByte(id, '-'); idx >= 0 && idx+1 < len(id) {
			if n, err := strconv.ParseInt(id[idx+1:], 10, 64); err == nil && n > maxSeq {
				maxSeq = n
			}
		}
	}

	s.mu.Lock()
	s.items = make(map[string]Artifact, len(pf.Artifacts))
	for _, a := range pf.Artifacts {
		if a.ID == "" {
			continue
		}
		bump(a.ID)
		for _, ann := range a.Annotations {
			bump(ann.ID)
		}
		s.items[a.ID] = cloneArtifact(a)
	}
	for {
		cur := s.nextSeq.Load()
		if cur >= maxSeq || s.nextSeq.CompareAndSwap(cur, maxSeq) {
			break
		}
	}
	s.mu.Unlock()
	return nil
}

// Save atomically persists the current artifacts store to disk.
func (s *Store) Save() error {
	if s == nil || s.path == "" {
		return nil
	}
	s.mu.RLock()
	list := make([]Artifact, 0, len(s.items))
	for _, a := range s.items {
		list = append(list, cloneArtifact(a))
	}
	s.mu.RUnlock()

	sort.Slice(list, func(i, j int) bool {
		return list[i].UpdatedAt.After(list[j].UpdatedAt)
	})

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(persistedFile{Artifacts: list}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".artifacts-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// Upsert appends a new version to an existing artifact matching (projectDir, title, kind),
// or creates a new artifact starting at Version 1.
func (s *Store) Upsert(title, kind, lang, sessionID, projectDir, content, summary string) Artifact {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "Untitled Artifact"
	}
	kind = normalizeKind(kind)
	lang = strings.TrimSpace(lang)
	sessionID = strings.TrimSpace(sessionID)
	projectDir = strings.TrimSpace(projectDir)
	summary = strings.TrimSpace(summary)
	now := time.Now().UTC()
	pNorm := normDir(projectDir)

	s.mu.Lock()
	var matched *Artifact
	for id, a := range s.items {
		if strings.EqualFold(a.Title, title) && a.Kind == kind && normDir(a.ProjectDir) == pNorm {
			cp := a
			matched = &cp
			_ = id
			break
		}
	}
	if matched != nil {
		nextNum := len(matched.Versions) + 1
		if nextNum > 0 && len(matched.Versions) > 0 {
			last := matched.Versions[len(matched.Versions)-1].Num
			if last >= nextNum {
				nextNum = last + 1
			}
		}
		matched.Versions = append(matched.Versions, Version{
			Num:       nextNum,
			Content:   content,
			Summary:   summary,
			CreatedAt: now,
		})
		if lang != "" {
			matched.Language = lang
		}
		if sessionID != "" {
			matched.SessionID = sessionID
		}
		matched.UpdatedAt = now
		s.items[matched.ID] = *matched
		out := cloneArtifact(*matched)
		s.mu.Unlock()
		_ = s.Save()
		return out
	}

	art := Artifact{
		ID:         s.nextID("art"),
		Title:      title,
		Kind:       kind,
		Language:   lang,
		SessionID:  sessionID,
		ProjectDir: projectDir,
		Versions: []Version{
			{
				Num:       1,
				Content:   content,
				Summary:   summary,
				CreatedAt: now,
			},
		},
		UpdatedAt: now,
	}
	s.items[art.ID] = art
	out := cloneArtifact(art)
	s.mu.Unlock()
	_ = s.Save()
	return out
}

// List returns artifacts sorted newest-first. When projectDir is non-empty,
// only artifacts belonging to that project directory are returned.
func (s *Store) List(projectDir string) []Artifact {
	if s == nil {
		return nil
	}
	filter := normDir(projectDir)
	s.mu.RLock()
	out := make([]Artifact, 0, len(s.items))
	for _, a := range s.items {
		if filter != "" && normDir(a.ProjectDir) != filter {
			continue
		}
		out = append(out, cloneArtifact(a))
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// Get fetches a single artifact by ID.
func (s *Store) Get(id string) (Artifact, bool) {
	if s == nil {
		return Artifact{}, false
	}
	s.mu.RLock()
	a, ok := s.items[id]
	s.mu.RUnlock()
	if !ok {
		return Artifact{}, false
	}
	return cloneArtifact(a), true
}

// AddAnnotation attaches a review note to artifact id.
func (s *Store) AddAnnotation(id string, line int, quote, body string) (Annotation, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return Annotation{}, fmt.Errorf("artifacts: annotation body is empty")
	}
	s.mu.Lock()
	a, ok := s.items[id]
	if !ok {
		s.mu.Unlock()
		return Annotation{}, fmt.Errorf("artifacts: %q not found", id)
	}
	ann := Annotation{
		ID:        s.nextID("ann"),
		Line:      line,
		Quote:     strings.TrimSpace(quote),
		Body:      body,
		CreatedAt: time.Now().UTC(),
	}
	a.Annotations = append(a.Annotations, ann)
	a.UpdatedAt = time.Now().UTC()
	s.items[id] = a
	s.mu.Unlock()
	_ = s.Save()
	return ann, nil
}

// ResolveAnnotation marks annotation annID on artifact id as resolved.
func (s *Store) ResolveAnnotation(id, annID string) error {
	s.mu.Lock()
	a, ok := s.items[id]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("artifacts: %q not found", id)
	}
	found := false
	for i := range a.Annotations {
		if a.Annotations[i].ID == annID {
			a.Annotations[i].Resolved = true
			found = true
			break
		}
	}
	if !found {
		s.mu.Unlock()
		return fmt.Errorf("artifacts: annotation %q not found on %q", annID, id)
	}
	a.UpdatedAt = time.Now().UTC()
	s.items[id] = a
	s.mu.Unlock()
	_ = s.Save()
	return nil
}

// Delete removes artifact id from the store.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	if _, ok := s.items[id]; !ok {
		s.mu.Unlock()
		return fmt.Errorf("artifacts: %q not found", id)
	}
	delete(s.items, id)
	s.mu.Unlock()
	return s.Save()
}

// FormatFeedbackPrompt renders unresolved annotations on artifact id into an
// agent-ready markdown prompt. Returns "" if there are no unresolved annotations.
func (s *Store) FormatFeedbackPrompt(id string) string {
	a, ok := s.Get(id)
	if !ok {
		return ""
	}
	var unresolved []Annotation
	for _, ann := range a.Annotations {
		if !ann.Resolved {
			unresolved = append(unresolved, ann)
		}
	}
	if len(unresolved) == 0 {
		return ""
	}
	latest := a.Latest()
	var sb strings.Builder
	fmt.Fprintf(&sb, "Please revise the artifact **%s** (%s, v%d) based on the following review feedback:\n\n",
		a.Title, a.Kind, latest.Num)
	for i, ann := range unresolved {
		if ann.Line > 0 {
			fmt.Fprintf(&sb, "%d. **Line %d**: %s\n", i+1, ann.Line, ann.Body)
		} else {
			fmt.Fprintf(&sb, "%d. %s\n", i+1, ann.Body)
		}
		if ann.Quote != "" {
			fmt.Fprintf(&sb, "   > %s\n", strings.ReplaceAll(ann.Quote, "\n", "\n   > "))
		}
	}
	return strings.TrimSpace(sb.String())
}

// ExportToFile writes the latest version content of artifact id to dstPath.
func (s *Store) ExportToFile(id, dstPath string) error {
	return s.ExportVersionToFile(id, 0, dstPath)
}

// ExportVersionToFile writes the selected version content (or latest when
// verNum <= 0) of artifact id to dstPath.
func (s *Store) ExportVersionToFile(id string, verNum int, dstPath string) error {
	a, ok := s.Get(id)
	if !ok {
		return fmt.Errorf("artifacts: %q not found", id)
	}
	dstPath = strings.TrimSpace(dstPath)
	if dstPath == "" {
		return fmt.Errorf("artifacts: empty export path")
	}
	var content string
	if verNum <= 0 {
		content = a.Latest().Content
	} else {
		found := false
		for _, v := range a.Versions {
			if v.Num == verNum {
				content = v.Content
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("artifacts: version %d not found on %q", verNum, id)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dstPath, []byte(content), 0o644)
}
