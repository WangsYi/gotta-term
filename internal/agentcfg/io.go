package agentcfg

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gotta/internal/vfs"
)

func joinHome(fsys vfs.FS, home, rel string) string {
	rel = strings.TrimLeft(rel, "/")
	if fsys == nil || fsys.Local() {
		return filepath.Join(home, filepath.FromSlash(rel))
	}
	return fsys.Join(home, rel)
}

func readOptional(fsys vfs.FS, path string) string {
	if path == "" {
		return ""
	}
	if fsys == nil || fsys.Local() {
		b, err := os.ReadFile(path)
		if err != nil {
			return ""
		}
		return string(b)
	}
	b, err := fsys.Read(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// Load reads and parses one agent's config, optional settings, and optional auth
// file from local disk, WSL, or a remote SSHFS mount.
func Load(fsys vfs.FS, targetID, home string, spec AgentConfigSpec) (*Doc, error) {
	if strings.TrimSpace(home) == "" {
		return nil, fmt.Errorf("agentcfg: home dir unknown for %s", targetID)
	}
	cfgPath := joinHome(fsys, home, spec.ConfigRelPath)
	setPath := ""
	if spec.SettingsRelPath != "" {
		setPath = joinHome(fsys, home, spec.SettingsRelPath)
	}
	authPath := ""
	if spec.AuthRelPath != "" {
		authPath = joinHome(fsys, home, spec.AuthRelPath)
	}
	raw := readOptional(fsys, cfgPath)
	if strings.TrimSpace(raw) == "" && spec.Format == FormatOMPYAML {
		// Fall back to legacy ~/.omp/agent/models.json if models.yml is absent.
		legacyPath := joinHome(fsys, home, ".omp/agent/models.json")
		if leg := readOptional(fsys, legacyPath); strings.TrimSpace(leg) != "" {
			raw = leg
		}
	}
	setRaw := readOptional(fsys, setPath)
	authRaw := readOptional(fsys, authPath)
	d := ParseDoc(spec, raw, setRaw, authRaw)
	d.TargetID = targetID
	d.ConfigPath = cfgPath
	d.SettingsPath = setPath
	d.AuthPath = authPath
	return d, nil
}

// Save renders d back to its native file(s) atomically with a .bak backup and
// restrictive 0600 permissions for local files.
func Save(fsys vfs.FS, d *Doc) error {
	if d == nil {
		return fmt.Errorf("agentcfg: nil doc")
	}
	mainText, setText, authText, err := RenderDoc(d)
	if err != nil {
		return err
	}
	if err := writeSafe(fsys, d.ConfigPath, mainText); err != nil {
		return err
	}
	if d.SettingsPath != "" && setText != d.SettingsRaw && strings.TrimSpace(setText) != "" {
		if err := writeSafe(fsys, d.SettingsPath, setText); err != nil {
			return err
		}
		d.SettingsRaw = setText
	}
	if d.AuthPath != "" && authText != d.AuthRaw && strings.TrimSpace(authText) != "" {
		if err := writeSafe(fsys, d.AuthPath, authText); err != nil {
			return err
		}
		d.AuthRaw = authText
	}
	d.RawText = mainText
	d.Exists = strings.TrimSpace(mainText) != ""
	return nil
}

func writeSafe(fsys vfs.FS, path, content string) error {
	if path == "" {
		return nil
	}
	if fsys == nil || fsys.Local() {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if prev, err := os.ReadFile(path); err == nil && len(prev) > 0 {
			_ = os.WriteFile(path+".bak", prev, 0o600)
		}
		tmp := path + ".gotta.tmp"
		if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
			return err
		}
		return os.Rename(tmp, path)
	}
	dir := fsys.Dir(path)
	if dir != "" {
		_ = fsys.MkdirAll(dir)
	}
	return fsys.Write(path, []byte(content))
}
