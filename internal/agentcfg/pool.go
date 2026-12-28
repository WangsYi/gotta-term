package agentcfg

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gotta/internal/config"
	"gotta/internal/vfs"
)

// Agent connection modes in the centralized pool.
const (
	ModeNative  = "native"  // leave agent's own config/OAuth untouched
	ModeDirect  = "direct"  // sync global pool providers directly into agent config
	ModeGateway = "gateway" // point agent at Gotta's local reverse proxy gateway
)

const DefaultGatewayPort = 18790

// GatewaySettings configures Gotta's optional Magpie-style local reverse proxy.
type GatewaySettings struct {
	Enabled bool   `json:"enabled"`
	Port    int    `json:"port"`
	Token   string `json:"token,omitempty"`
}

// Endpoint returns the base HTTP origin for the local loopback gateway.
func (g GatewaySettings) Origin() string {
	port := g.Port
	if port <= 0 {
		port = DefaultGatewayPort
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

// PoolConfig is Gotta's centralized, cross-agent provider pool persisted at
// %APPDATA%\gotta\providers.json (or $GOTTA_CONFIG_DIR/providers.json).
type PoolConfig struct {
	Version      int               `json:"version"`
	DefaultModel string            `json:"default_model,omitempty"`
	RoleModels   map[string]string `json:"role_models,omitempty"` // canonical slots: fast, subagent, advisor, reasoning
	SmallModel   string            `json:"small_model,omitempty"` // legacy alias migrated to RoleModels[SlotFast]
	Gateway      GatewaySettings   `json:"gateway"`
	Providers    []ProviderConfig  `json:"providers,omitempty"`
	AgentModes   map[string]string `json:"agent_modes,omitempty"`
}

// PoolRoleSlots returns the ordered canonical cross-agent model role slots.
func PoolRoleSlots() []string {
	return []string{SlotFast, SlotSubagent, SlotAdvisor, SlotReasoning}
}

// NewGatewayToken returns a random virtual bearer token written into agent
// configs instead of real upstream API keys.
func NewGatewayToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "gt-local-gateway"
	}
	return "gt-" + hex.EncodeToString(b[:])
}

func poolPath() (string, error) {
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "providers.json"), nil
}

// Normalize ensures sensible defaults on a loaded or newly created PoolConfig.
func (p *PoolConfig) Normalize() {
	if p == nil {
		return
	}
	if p.Version <= 0 {
		p.Version = 1
	}
	if p.Gateway.Port <= 0 || p.Gateway.Port > 65535 {
		p.Gateway.Port = DefaultGatewayPort
	}
	if strings.TrimSpace(p.Gateway.Token) == "" {
		p.Gateway.Token = NewGatewayToken()
	}
	if p.AgentModes == nil {
		p.AgentModes = map[string]string{}
	}
	if p.RoleModels == nil {
		p.RoleModels = map[string]string{}
	}
	if sm := strings.TrimSpace(p.SmallModel); sm != "" {
		if strings.TrimSpace(p.RoleModels[SlotFast]) == "" {
			p.RoleModels[SlotFast] = sm
		}
		p.SmallModel = ""
	}
}

// RoleModel returns the configured model for a canonical slot (fast, subagent,
// advisor, reasoning).
func (p *PoolConfig) RoleModel(slot string) string {
	if p == nil {
		return ""
	}
	if v := strings.TrimSpace(p.RoleModels[slot]); v != "" {
		return v
	}
	if slot == SlotFast {
		return strings.TrimSpace(p.SmallModel)
	}
	return ""
}

// SetRoleModel sets or clears a canonical slot in p.RoleModels.
func (p *PoolConfig) SetRoleModel(slot, model string) {
	if p == nil {
		return
	}
	if p.RoleModels == nil {
		p.RoleModels = map[string]string{}
	}
	if v := strings.TrimSpace(model); v != "" {
		p.RoleModels[slot] = v
	} else {
		delete(p.RoleModels, slot)
	}
}

// ModeFor returns the configured mode for agentID (defaulting to ModeNative).
func (p *PoolConfig) ModeFor(agentID string) string {
	if p == nil || p.AgentModes == nil {
		return ModeNative
	}
	m := strings.ToLower(strings.TrimSpace(p.AgentModes[strings.ToLower(strings.TrimSpace(agentID))]))
	switch m {
	case ModeDirect, ModeGateway:
		return m
	default:
		return ModeNative
	}
}

// SetMode updates agentID's routing mode.
func (p *PoolConfig) SetMode(agentID, mode string) {
	if p == nil {
		return
	}
	if p.AgentModes == nil {
		p.AgentModes = map[string]string{}
	}
	key := strings.ToLower(strings.TrimSpace(agentID))
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ModeDirect:
		p.AgentModes[key] = ModeDirect
	case ModeGateway:
		p.AgentModes[key] = ModeGateway
	default:
		delete(p.AgentModes, key)
	}
}

// Clone deep-copies p for safe concurrent/UI usage.
func (p *PoolConfig) Clone() *PoolConfig {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Providers = make([]ProviderConfig, len(p.Providers))
	for i, pr := range p.Providers {
		pr.Models = slices.Clone(pr.Models)
		cp.Providers[i] = pr
	}
	cp.AgentModes = make(map[string]string, len(p.AgentModes))
	for k, v := range p.AgentModes {
		cp.AgentModes[k] = v
	}
	if p.RoleModels != nil {
		cp.RoleModels = make(map[string]string, len(p.RoleModels))
		for k, v := range p.RoleModels {
			cp.RoleModels[k] = v
		}
	}
	return &cp
}

// TotalModels counts all configured models across all pool providers.
func (p *PoolConfig) TotalModels() int {
	if p == nil {
		return 0
	}
	n := 0
	for _, pr := range p.Providers {
		n += len(pr.Models)
	}
	return n
}

// ModelOptionsGrouped returns deduplicated pool models annotated with their
// owning configured provider so aggregator providers (e.g. CommandCode) keep
// all of their vendor-prefixed models under one real provider group.
func (p *PoolConfig) ModelOptionsGrouped() []ModelOptionGroupItem {
	if p == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []ModelOptionGroupItem
	for _, pr := range p.Providers {
		gid := strings.TrimSpace(pr.ID)
		gname := strings.TrimSpace(pr.Name)
		if gname == "" {
			gname = gid
		}
		for _, m := range pr.Models {
			mid := strings.TrimSpace(m.ID)
			if mid == "" {
				continue
			}
			full := mid
			if gid != "" && !strings.Contains(mid, "/") {
				full = gid + "/" + mid
			}
			if seen[full] {
				continue
			}
			seen[full] = true
			out = append(out, ModelOptionGroupItem{
				ID:        full,
				Label:     mid,
				Name:      strings.TrimSpace(m.Name),
				GroupID:   gid,
				GroupName: gname,
			})
		}
	}
	return out
}

// AllModelIDs returns deduplicated "provider/model" IDs across the pool.
func (p *PoolConfig) AllModelIDs() []string {
	if p == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, pr := range p.Providers {
		pid := strings.TrimSpace(pr.ID)
		for _, m := range pr.Models {
			mid := strings.TrimSpace(m.ID)
			if mid == "" {
				continue
			}
			full := mid
			if pid != "" && !strings.Contains(mid, "/") {
				full = pid + "/" + mid
			}
			if !seen[full] {
				seen[full] = true
				out = append(out, full)
			}
		}
	}
	return out
}

// ResolveAPIKey returns the effective upstream API key for pr, expanding
// $ENV_VAR references and falling back to pr.EnvKey from the process env.
func ResolveAPIKey(pr ProviderConfig) string {
	k := strings.TrimSpace(pr.APIKey)
	if strings.HasPrefix(k, "$") {
		return strings.TrimSpace(os.Getenv(strings.TrimPrefix(k, "$")))
	}
	if k != "" {
		return k
	}
	if env := strings.TrimSpace(pr.EnvKey); env != "" {
		return strings.TrimSpace(os.Getenv(env))
	}
	return ""
}

// LoadPool reads providers.json from the app config dir. Returns an empty
// normalized PoolConfig when the file does not exist yet.
func LoadPool() (*PoolConfig, error) {
	path, err := poolPath()
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			p := &PoolConfig{}
			p.Normalize()
			return p, nil
		}
		return nil, err
	}
	var p PoolConfig
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("agentcfg: parse providers.json: %w", err)
	}
	p.Normalize()
	return &p, nil
}

// SavePool writes p atomically with 0600 permissions and a .bak backup.
func SavePool(p *PoolConfig) error {
	if p == nil {
		return fmt.Errorf("agentcfg: nil pool")
	}
	p.Normalize()
	path, err := poolPath()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeSafe(vfs.Local, path, string(data))
}

// ImportProvidersFromDoc merges providers from an agent Doc into pool without
// duplicating existing provider IDs. Returns the number of newly added providers.
func ImportProvidersFromDoc(pool *PoolConfig, doc *Doc) int {
	if pool == nil || doc == nil {
		return 0
	}
	pool.Normalize()
	existing := map[string]bool{}
	for _, p := range pool.Providers {
		existing[strings.ToLower(strings.TrimSpace(p.ID))] = true
	}
	added := 0
	for _, src := range doc.Providers {
		id := strings.ToLower(strings.TrimSpace(src.ID))
		if id == "" || existing[id] || id == "gotta-gateway" {
			continue
		}
		cp := src
		cp.Models = slices.Clone(src.Models)
		pool.Providers = append(pool.Providers, cp)
		existing[id] = true
		added++
	}
	if pool.DefaultModel == "" && strings.TrimSpace(doc.DefaultModel) != "" {
		pool.DefaultModel = strings.TrimSpace(doc.DefaultModel)
	}
	return added
}

// BuildSyncedDoc applies pool settings to doc according to mode ("direct" or
// "gateway") without touching unrelated config fields or OAuth entries.
func BuildSyncedDoc(doc *Doc, pool *PoolConfig, mode string) *Doc {
	if doc == nil || pool == nil {
		return doc
	}
	cp := doc.Clone()
	pool.Normalize()

	if cp.RoleModels == nil {
		cp.RoleModels = map[string]string{}
	}
	applyPoolRoles := func(transform func(string) string) {
		for _, role := range cp.Spec.ModelRoles {
			if role.PoolSlot == "" {
				continue
			}
			val := pool.RoleModel(role.PoolSlot)
			if val == "" {
				continue
			}
			cp.RoleModels[role.ID] = transform(val)
		}
	}

	switch mode {
	case ModeDirect:
		if cp.Spec.SupportsMulti {
			byID := map[string]int{}
			for i, existing := range cp.Providers {
				byID[strings.ToLower(existing.ID)] = i
			}
			for _, pr := range pool.Providers {
				clone := pr
				clone.Models = slices.Clone(pr.Models)
				key := strings.ToLower(clone.ID)
				if idx, ok := byID[key]; ok {
					cp.Providers[idx] = clone
				} else {
					byID[key] = len(cp.Providers)
					cp.Providers = append(cp.Providers, clone)
				}
			}
			if pool.DefaultModel != "" {
				cp.DefaultModel = pool.DefaultModel
			}
			applyPoolRoles(func(v string) string { return v })
		} else if len(pool.Providers) > 0 {
			picked := pool.Providers[0]
			if pid, _, ok := strings.Cut(pool.DefaultModel, "/"); ok {
				for _, pr := range pool.Providers {
					if strings.EqualFold(pr.ID, pid) {
						picked = pr
						break
					}
				}
			}
			picked.Models = slices.Clone(picked.Models)
			cp.Providers = []ProviderConfig{picked}
			if pool.DefaultModel != "" {
				if _, mid, ok := strings.Cut(pool.DefaultModel, "/"); ok {
					cp.DefaultModel = mid
				} else {
					cp.DefaultModel = pool.DefaultModel
				}
			}
			applyPoolRoles(func(v string) string {
				if _, mid, ok := strings.Cut(v, "/"); ok {
					return mid
				}
				return v
			})
		}

	case ModeGateway:
		origin := pool.Gateway.Origin()
		baseURL := origin + "/v1"
		api := cp.Spec.DefaultAPI
		if api == "" {
			api = "openai-completions"
		}
		if api == "anthropic-messages" {
			// Anthropic SDK appends /v1/messages itself.
			baseURL = origin
		}
		var models []ModelEntry
		for _, pr := range pool.Providers {
			for _, m := range pr.Models {
				mid := strings.TrimSpace(m.ID)
				if mid == "" {
					continue
				}
				fullID := mid
				if pr.ID != "" && !strings.Contains(mid, "/") {
					fullID = pr.ID + "/" + mid
				}
				me := m
				me.ID = fullID
				if me.Name == "" {
					me.Name = fullID
				}
				models = append(models, me)
			}
		}
		gwProvider := ProviderConfig{
			ID:      "gotta-gateway",
			Name:    "Gotta Gateway",
			BaseURL: baseURL,
			APIKey:  pool.Gateway.Token,
			API:     api,
			Models:  models,
		}
		if cp.Spec.SupportsMulti {
			replaced := false
			for i, existing := range cp.Providers {
				if strings.EqualFold(existing.ID, "gotta-gateway") {
					cp.Providers[i] = gwProvider
					replaced = true
					break
				}
			}
			if !replaced {
				cp.Providers = append([]ProviderConfig{gwProvider}, cp.Providers...)
			}
			if pool.DefaultModel != "" {
				cp.DefaultModel = "gotta-gateway/" + pool.DefaultModel
			} else if len(models) > 0 {
				cp.DefaultModel = "gotta-gateway/" + models[0].ID
			}
			applyPoolRoles(func(v string) string {
				if strings.HasPrefix(v, "gotta-gateway/") {
					return v
				}
				return "gotta-gateway/" + v
			})
		} else {
			cp.Providers = []ProviderConfig{gwProvider}
			if pool.DefaultModel != "" {
				cp.DefaultModel = pool.DefaultModel
			} else if len(models) > 0 {
				cp.DefaultModel = models[0].ID
			}
			applyPoolRoles(func(v string) string { return v })
		}
	}
	return cp
}

// SyncAgentToPool loads spec's config on targetID/home, applies the pool's
// configured mode for spec.AgentID (or overrideMode if non-empty), and saves
// it atomically with .bak backup.
func SyncAgentToPool(fsys vfs.FS, targetID, home string, spec AgentConfigSpec, pool *PoolConfig, overrideMode string) (*Doc, error) {
	if pool == nil {
		return nil, fmt.Errorf("agentcfg: nil pool")
	}
	mode := overrideMode
	if mode == "" {
		mode = pool.ModeFor(spec.AgentID)
	}
	doc, err := Load(fsys, targetID, home, spec)
	if err != nil {
		return nil, err
	}
	if mode == ModeNative {
		return doc, nil
	}
	synced := BuildSyncedDoc(doc, pool, mode)
	if err := Save(fsys, synced); err != nil {
		return nil, err
	}
	return synced, nil
}
