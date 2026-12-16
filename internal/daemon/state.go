package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

const (
	stateFileName  = "daemon.json"
	resumeFileName = "resume.json"
)

// DaemonState records the active daemon's listener address, bearer token, and PID.
type DaemonState struct {
	Addr      string `json:"addr"`
	Token     string `json:"token"`
	PID       int    `json:"pid"`
	Version   string `json:"version"`
	Host      string `json:"host"`
	StartedAt string `json:"started_at"`
}

func randomHex(bytesN int) string {
	b := make([]byte, bytesN)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func atomicWriteJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp-" + randomHex(4)
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadState reads daemon.json from stateDir.
func ReadState(stateDir string) (*DaemonState, error) {
	if stateDir == "" {
		stateDir = DefaultStateDir()
	}
	b, err := os.ReadFile(filepath.Join(stateDir, stateFileName))
	if err != nil {
		return nil, err
	}
	var st DaemonState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func writeState(stateDir string, st DaemonState) error {
	return atomicWriteJSON(filepath.Join(stateDir, stateFileName), st)
}

func removeStateIfOwned(stateDir string, pid int) {
	st, err := ReadState(stateDir)
	if err != nil || st.PID != pid {
		return
	}
	_ = os.Remove(filepath.Join(stateDir, stateFileName))
}

// ResumeStore persists verified OSC 7577 Program Resume records across restarts.
type ResumeStore struct {
	mu   sync.Mutex
	path string
	recs map[string]ResumeInfo // keyed by pane_id (or saved record ID)
}

func loadResumeStore(stateDir string) *ResumeStore {
	s := &ResumeStore{
		path: filepath.Join(stateDir, resumeFileName),
		recs: map[string]ResumeInfo{},
	}
	b, err := os.ReadFile(s.path)
	if err != nil {
		return s
	}
	var list []ResumeInfo
	if json.Unmarshal(b, &list) == nil {
		for _, r := range list {
			if r.ID == "" {
				r.ID = r.PaneID
			}
			if r.ID != "" && len(r.Argv) > 0 {
				s.recs[r.ID] = r
			}
		}
	}
	return s
}

func (s *ResumeStore) Set(rec ResumeInfo) {
	if rec.ID == "" {
		rec.ID = rec.PaneID
	}
	if rec.ID == "" || len(rec.Argv) == 0 {
		return
	}
	s.mu.Lock()
	s.recs[rec.ID] = rec
	s.saveLocked()
	s.mu.Unlock()
}

func (s *ResumeStore) Delete(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	if _, ok := s.recs[id]; ok {
		delete(s.recs, id)
		s.saveLocked()
	}
	s.mu.Unlock()
}

func (s *ResumeStore) Get(id string) (ResumeInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.recs[id]
	return r, ok
}

func (s *ResumeStore) List() []ResumeInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ResumeInfo, 0, len(s.recs))
	for _, r := range s.recs {
		out = append(out, r)
	}
	return out
}

func (s *ResumeStore) saveLocked() {
	list := make([]ResumeInfo, 0, len(s.recs))
	for _, r := range s.recs {
		list = append(list, r)
	}
	_ = atomicWriteJSON(s.path, list)
}
