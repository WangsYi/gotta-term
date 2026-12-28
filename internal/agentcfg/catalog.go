package agentcfg

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"sync"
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

var (
	catalogOnce    sync.Once
	catalogLoaded  []ProviderPreset
	catalogByID    map[string]ProviderPreset
	catalogSource  string
	catalogFetched string
)

func loadCatalog() {
	catalogOnce.Do(func() {
		catalogByID = map[string]ProviderPreset{}
		zr, err := gzip.NewReader(bytes.NewReader(providersCatalogGZ))
		if err != nil {
			return
		}
		defer zr.Close()
		var bundle rawCatalogBundle
		if err := json.NewDecoder(zr).Decode(&bundle); err != nil {
			return
		}
		catalogSource = bundle.Source
		catalogFetched = bundle.FetchedAt
		catalogLoaded = make([]ProviderPreset, 0, len(bundle.Providers))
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
			catalogLoaded = append(catalogLoaded, p)
			catalogByID[strings.ToLower(p.ID)] = p
		}
	})
}

// CatalogMeta returns the upstream source URL, fetch timestamp, and provider
// count of the embedded models.dev catalog.
func CatalogMeta() (source, fetchedAt string, count int) {
	loadCatalog()
	return catalogSource, catalogFetched, len(catalogLoaded)
}

// FindProviderPreset returns the preset with the given ID (case-insensitive).
// Legacy short aliases used by older configs/UI ("glm", "kimi", "qwen") map to
// their canonical models.dev entries.
func FindProviderPreset(id string) (ProviderPreset, bool) {
	loadCatalog()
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
	p.Models = slices.Clone(p.Models)
	return p, true
}

// FilterProviderPresets returns presets matching query across ID, Name,
// BaseURL, and EnvKey. Empty query returns all presets in featured-first order.
func FilterProviderPresets(query string) []ProviderPreset {
	loadCatalog()
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return slices.Clone(catalogLoaded)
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
			out = append(out, p)
		}
	}
	return out
}
