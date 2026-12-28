package agentcfg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gotta/internal/config"
)

// ProfileEntry captures one agent's default model and optional primary provider
// overrides inside a named Magpie-style Profile.
type ProfileEntry struct {
	DefaultModel   string `json:"default_model,omitempty"`
	ActiveProvider string `json:"active_provider,omitempty"`
}

// Profile is a named snapshot switching default models/providers across
// multiple coding agents in a single click.
type Profile struct {
	Name    string                  `json:"name"`
	Entries map[string]ProfileEntry `json:"entries"`
}

func profilesPath() (string, error) {
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "agent-profiles.json"), nil
}

// LoadProfiles reads saved profiles from %APPDATA%\gotta\agent-profiles.json.
func LoadProfiles() ([]Profile, error) {
	p, err := profilesPath()
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Profile
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SaveProfile inserts or replaces a profile by name (case-insensitive) with 0600 perms.
func SaveProfile(prof Profile) error {
	prof.Name = strings.TrimSpace(prof.Name)
	if prof.Name == "" {
		return nil
	}
	list, _ := LoadProfiles()
	updated := false
	for i := range list {
		if strings.EqualFold(list[i].Name, prof.Name) {
			list[i] = prof
			updated = true
			break
		}
	}
	if !updated {
		list = append(list, prof)
	}
	slices.SortFunc(list, func(a, b Profile) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return writeProfiles(list)
}

// DeleteProfile removes a profile by name.
func DeleteProfile(name string) error {
	list, err := LoadProfiles()
	if err != nil {
		return err
	}
	var kept []Profile
	for _, p := range list {
		if !strings.EqualFold(p.Name, name) {
			kept = append(kept, p)
		}
	}
	return writeProfiles(kept)
}

func writeProfiles(list []Profile) error {
	p, err := profilesPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
