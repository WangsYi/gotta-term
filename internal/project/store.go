package project

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"gotta/internal/config"
)

const projectsFileVersion = 1

type projectsFile struct {
	Version  int        `json:"version"`
	Projects []*Project `json:"projects"`
}

// DefaultStorePath returns Gotta's persistent project registry file path:
// <config dir>/projects.json (e.g. %APPDATA%\gotta\projects.json on Windows).
func DefaultStorePath() (string, error) {
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "projects.json"), nil
}

// Store persists the project registry to a JSON file using atomic rename writes.
type Store struct {
	mu   sync.Mutex
	path string
}

// NewStore creates a Store backed by path.
func NewStore(path string) *Store {
	return &Store{path: path}
}

// Path returns the configured JSON file path.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Load reads persisted projects from disk. A missing file returns (nil, nil).
func (s *Store) Load() ([]*Project, error) {
	if s == nil || s.path == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("project store: read %s: %w", s.path, err)
	}
	if len(data) == 0 {
		return nil, nil
	}

	var wrapped projectsFile
	if err := json.Unmarshal(data, &wrapped); err == nil && (wrapped.Projects != nil || wrapped.Version > 0) {
		return normalizeLoadedProjects(wrapped.Projects), nil
	}

	// Fallback: accept a bare JSON array if hand-edited.
	var bare []*Project
	if err := json.Unmarshal(data, &bare); err != nil {
		return nil, fmt.Errorf("project store: parse %s: %w", s.path, err)
	}
	return normalizeLoadedProjects(bare), nil
}

// Save writes projects atomically to disk.
func (s *Store) Save(projects []*Project) error {
	if s == nil || s.path == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("project store: mkdir %s: %w", dir, err)
	}

	payload := projectsFile{
		Version:  projectsFileVersion,
		Projects: projects,
	}
	if payload.Projects == nil {
		payload.Projects = []*Project{}
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("project store: marshal: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".projects-*.tmp")
	if err != nil {
		return fmt.Errorf("project store: create temp: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("project store: write temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("project store: sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("project store: close temp: %w", err)
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		return fmt.Errorf("project store: replace %s: %w", s.path, err)
	}
	cleanup = false
	return nil
}

func normalizeLoadedProjects(in []*Project) []*Project {
	out := make([]*Project, 0, len(in))
	for _, p := range in {
		if p == nil || p.RootPath == "" {
			continue
		}
		p.TargetID = NormalizeTargetID(p.TargetID)
		if p.ID == "" {
			p.ID = ProjectID(p.TargetID, p.RootPath)
		}
		if p.Kind == "" {
			p.Kind = KindGeneric
		}
		if p.KindLabel == "" {
			p.KindLabel = p.Kind.Label()
		}
		out = append(out, p)
	}
	return out
}
