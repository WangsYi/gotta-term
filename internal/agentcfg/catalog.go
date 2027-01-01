package agentcfg

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed providers.json.gz
var providersCatalogGZ []byte

type rawCatalogBundle struct {
	Source    string               `json:"source"`
	FetchedAt string               `json:"fetched_at"`
	Providers []rawCatalogProvider `json:"providers"`
}

type rawCatalogProvider struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	BaseURL  string            `json:"base_url,omitempty"`
	API      string            `json:"api,omitempty"`
	EnvKey   string            `json:"env_key,omitempty"`
	Doc      string            `json:"doc,omitempty"`
	Featured bool              `json:"featured,omitempty"`
	Models   []rawCatalogModel `json:"models,omitempty"`
}

type rawCatalogModel struct {
	ID     string `json:"id"`
	Name   string `json:"n,omitempty"`
	Ctx    int    `json:"ctx,omitempty"`
	Out    int    `json:"out,omitempty"`
	Reason bool   `json:"r,omitempty"`
	Img    bool   `json:"img,omitempty"`
}

const catalogIdleTTL = 2 * time.Minute

var (
	catalogMu         sync.Mutex
	catalogTimer      *time.Timer
	catalogLoaded     []ProviderPreset
	catalogByID       map[string]ProviderPreset
	catalogMetaLoaded bool
	catalogSource     string
	catalogFetched    string
	catalogCount      int
)

func ensureCatalogLocked() {
	if catalogLoaded != nil {
		resetCatalogTimerLocked()
		return
	}
	zr, err := gzip.NewReader(bytes.NewReader(providersCatalogGZ))
	if err != nil {
		return
	}
	defer zr.Close()
	var bundle rawCatalogBundle
	if err := json.NewDecoder(zr).Decode(&bundle); err != nil {
		return
	}
	byID := make(map[string]ProviderPreset, len(bundle.Providers))
	loaded := make([]ProviderPreset, 0, len(bundle.Providers))
	for _, rp := range bundle.Providers {
		p := ProviderPreset{
			ID:       rp.ID,
			Name:     rp.Name,
			BaseURL:  rp.BaseURL,
			API:      rp.API,
			EnvKey:   rp.EnvKey,
			Doc:      rp.Doc,
			Featured: rp.Featured,
		}
		if len(rp.Models) > 0 {
			p.Models = make([]ModelEntry, len(rp.Models))
			for i, rm := range rp.Models {
				name := rm.Name
				if name == "" {
					name = rm.ID
				}
				p.Models[i] = ModelEntry{
					ID:            rm.ID,
					Name:          name,
					ContextWindow: rm.Ctx,
					MaxTokens:     rm.Out,
					Reasoning:     rm.Reason,
					Images:        rm.Img,
				}
			}
		}
		loaded = append(loaded, p)
		byID[strings.ToLower(p.ID)] = p
	}
	catalogLoaded = loaded
	catalogByID = byID
	catalogSource = bundle.Source
	catalogFetched = bundle.FetchedAt
	catalogCount = len(loaded)
	catalogMetaLoaded = true
	resetCatalogTimerLocked()
}

func resetCatalogTimerLocked() {
	if catalogTimer != nil {
		catalogTimer.Stop()
	}
	catalogTimer = time.AfterFunc(catalogIdleTTL, ReleaseCatalogCache)
}

// ReleaseCatalogCache drops the parsed models.dev provider catalog from memory.
// It is transparently reloaded on the next lookup.
func ReleaseCatalogCache() {
	catalogMu.Lock()
	if catalogTimer != nil {
		catalogTimer.Stop()
		catalogTimer = nil
	}
	catalogLoaded = nil
	catalogByID = nil
	catalogMu.Unlock()
}

// CatalogLoaded reports whether the parsed provider catalog is currently held in RAM.
func CatalogLoaded() bool {
	catalogMu.Lock()
	loaded := catalogLoaded != nil
	catalogMu.Unlock()
	return loaded
}

func cloneProviderPreset(p ProviderPreset) ProviderPreset {
	p.Models = slices.Clone(p.Models)
	return p
}

// CatalogMeta returns the upstream source URL, fetch timestamp, and provider
// count of the embedded models.dev catalog.
func CatalogMeta() (source, fetchedAt string, count int) {
	catalogMu.Lock()
	defer catalogMu.Unlock()
	if !catalogMetaLoaded {
		ensureCatalogLocked()
	}
	return catalogSource, catalogFetched, catalogCount
}

// FindProviderPreset returns the preset with the given ID (case-insensitive).
// Legacy short aliases used by older configs/UI ("glm", "kimi", "qwen") map to
// their canonical models.dev entries.
func FindProviderPreset(id string) (ProviderPreset, bool) {
	catalogMu.Lock()
	defer catalogMu.Unlock()
	ensureCatalogLocked()
	key := strings.ToLower(strings.TrimSpace(id))
	switch key {
	case "glm":
		key = "zhipuai"
	case "kimi":
		key = "moonshotai-cn"
	case "qwen":
		key = "alibaba-cn"
	}
	p, ok := catalogByID[key]
	if !ok {
		return ProviderPreset{}, false
	}
	return cloneProviderPreset(p), true
}

// FilterProviderPresets returns presets matching query across ID, Name,
// BaseURL, and EnvKey. Empty query returns all presets in featured-first order.
func FilterProviderPresets(query string) []ProviderPreset {
	catalogMu.Lock()
	defer catalogMu.Unlock()
	ensureCatalogLocked()
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		out := make([]ProviderPreset, len(catalogLoaded))
		for i, p := range catalogLoaded {
			out[i] = cloneProviderPreset(p)
		}
		return out
	}
	terms := strings.Fields(q)
	var out []ProviderPreset
	for _, p := range catalogLoaded {
		hay := strings.ToLower(p.ID + " " + p.Name + " " + p.BaseURL + " " + p.EnvKey)
		match := true
		for _, t := range terms {
			if !strings.Contains(hay, t) {
				match = false
				break
			}
		}
		if match {
			out = append(out, cloneProviderPreset(p))
		}
	}
	return out
}
