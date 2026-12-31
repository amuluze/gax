package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/amu/gax/sdk/model"
)

const (
	modelCacheVersion       = 1
	defaultDiscoveryTTL     = 24 * time.Hour
	defaultContextWindow    = 128000
	defaultMaxOutput        = 8192
	discoveredSourceLabel   = "discovery"
	capabilitySourceLabel   = "probe"
	modelDiscoveryTimeout   = 15 * time.Second
	maxDiscoveryProbes      = 64
	maxDiscoveryResponseLen = 8 << 20
)

type modelCache struct {
	Version   int                      `json:"version"`
	Providers map[string]providerCache `json:"providers,omitempty"`
}

type providerCache struct {
	Fingerprint   string                             `json:"fingerprint"`
	DiscoveryType string                             `json:"discovery_type,omitempty"`
	FetchedAt     time.Time                          `json:"fetched_at,omitempty"`
	ExpiresAt     time.Time                          `json:"expires_at,omitempty"`
	Models        []model.ModelSpec                  `json:"models,omitempty"`
	Capabilities  map[string]model.ModelCapabilities `json:"capabilities,omitempty"`
	Hidden        []string                           `json:"hidden,omitempty"`
}

func emptyModelCache() modelCache {
	return modelCache{Version: modelCacheVersion, Providers: map[string]providerCache{}}
}

func cloneModelCache(in modelCache) modelCache {
	out := modelCache{Version: in.Version, Providers: make(map[string]providerCache, len(in.Providers))}
	if out.Version == 0 {
		out.Version = modelCacheVersion
	}
	for pid, e := range in.Providers {
		ce := providerCache{
			Fingerprint:   e.Fingerprint,
			DiscoveryType: e.DiscoveryType,
			FetchedAt:     e.FetchedAt,
			ExpiresAt:     e.ExpiresAt,
			Models:        cloneModelSpecs(e.Models),
		}
		if len(e.Capabilities) > 0 {
			ce.Capabilities = make(map[string]model.ModelCapabilities, len(e.Capabilities))
			for id, c := range e.Capabilities {
				c.ThinkingLevels = append([]string(nil), c.ThinkingLevels...)
				ce.Capabilities[id] = c
			}
		}
		if len(e.Hidden) > 0 {
			ce.Hidden = append([]string(nil), e.Hidden...)
		}
		out.Providers[pid] = ce
	}
	return out
}

func cloneModelSpecs(in []model.ModelSpec) []model.ModelSpec {
	if len(in) == 0 {
		return nil
	}
	out := make([]model.ModelSpec, len(in))
	for i, m := range in {
		out[i] = m
		out[i].TargetID = ""
		out[i].ThinkingLevels = append([]string(nil), m.ThinkingLevels...)
	}
	return out
}

// sameModelCache compares two caches by their JSON encoding: time values that
// round-tripped through disk compare equal to their in-memory originals.
func sameModelCache(a, b modelCache) bool {
	xa, ea := json.Marshal(a)
	xb, eb := json.Marshal(b)
	return ea == nil && eb == nil && bytes.Equal(xa, xb)
}

func providerFingerprint(p storedProvider) string {
	raw := strings.Join([]string{
		p.ID,
		p.APIType,
		model.NormalizeEndpoint(p.Endpoint),
		p.EnvVar,
		p.Discovery,
	}, "\x00")
	sum := sha256.Sum256([]byte("gax-model-provider-v1\x00" + raw))
	return hex.EncodeToString(sum[:])
}

func cacheEntryFor(cache modelCache, p storedProvider) (providerCache, bool) {
	entry, ok := cache.Providers[p.ID]
	if !ok || entry.Fingerprint == "" || entry.Fingerprint != providerFingerprint(p) {
		return providerCache{}, false
	}
	return entry, true
}

func effectiveProviders(providers []storedProvider, cache modelCache) []storedProvider {
	out := make([]storedProvider, len(providers))
	for i, p := range providers {
		out[i] = p
		out[i].Models = effectiveModels(p, cache)
	}
	return out
}

// effectiveModels merges explicit models.yml models with discovered and probed
// metadata. Explicit models always win; discovered models only fill missing IDs.
func effectiveModels(p storedProvider, cache modelCache) []model.ModelSpec {
	out := cloneModels(p.Models)
	if out == nil {
		out = []model.ModelSpec{}
	}
	entry, ok := cacheEntryFor(cache, p)
	if !ok {
		return out
	}
	if p.Discovery != "" && len(entry.Models) > 0 {
		hidden := make(map[string]bool, len(entry.Hidden))
		for _, id := range entry.Hidden {
			hidden[id] = true
		}
		for _, dm := range entry.Models {
			if hidden[dm.ModelID] {
				continue
			}
			if _, found := findModel(out, dm.ModelID); found {
				continue
			}
			cp := dm
			cp.TargetID = ""
			cp.ThinkingLevels = append([]string(nil), dm.ThinkingLevels...)
			out = append(out, cp)
		}
	}
	for i := range out {
		if len(out[i].ThinkingLevels) > 0 {
			continue
		}
		if caps, ok := entry.Capabilities[out[i].ModelID]; ok && len(caps.ThinkingLevels) > 0 {
			out[i].ThinkingLevels = append([]string(nil), caps.ThinkingLevels...)
		}
	}
	return out
}

func discoveryStatusFor(p storedProvider, cache modelCache, now time.Time) *model.DiscoveryStatus {
	if p.Discovery == "" {
		return nil
	}
	st := &model.DiscoveryStatus{Type: p.Discovery, Stale: true}
	if entry, ok := cacheEntryFor(cache, p); ok && !entry.FetchedAt.IsZero() {
		st.Cached = true
		st.FetchedAt = entry.FetchedAt
		st.ExpiresAt = entry.ExpiresAt
		st.Stale = entry.DiscoveryType != p.Discovery || (!entry.ExpiresAt.IsZero() && now.After(entry.ExpiresAt))
	}
	return st
}

func (c *Catalog) loadCacheFile() modelCache {
	empty := emptyModelCache()
	raw, err := os.ReadFile(c.cachePath)
	if err != nil || len(raw) == 0 {
		return empty
	}
	var cache modelCache
	if err := json.Unmarshal(raw, &cache); err != nil || cache.Version != modelCacheVersion {
		return empty
	}
	if cache.Providers == nil {
		cache.Providers = map[string]providerCache{}
	}
	for pid, entry := range cache.Providers {
		entry.Models = sanitizeCachedModels(entry.Models)
		entry.Capabilities = sanitizeCachedCapabilities(entry.Capabilities)
		if len(entry.Hidden) > 0 {
			hidden := entry.Hidden[:0]
			seen := map[string]bool{}
			for _, id := range entry.Hidden {
				if id != "" && !seen[id] {
					seen[id] = true
					hidden = append(hidden, id)
				}
			}
			entry.Hidden = hidden
		}
		cache.Providers[pid] = entry
	}
	return cache
}

func sanitizeCachedModels(in []model.ModelSpec) []model.ModelSpec {
	out := make([]model.ModelSpec, 0, len(in))
	seen := map[string]bool{}
	for _, m := range in {
		m.TargetID = ""
		m.ThinkingLevels = normalizeThinkingLevels(m.ThinkingLevels)
		if m.Name == "" {
			m.Name = m.ModelID
		}
		if fld, _ := modelSpecIssue(m); fld != "" {
			continue
		}
		if seen[m.ModelID] {
			continue
		}
		seen[m.ModelID] = true
		out = append(out, m)
	}
	return out
}

func sanitizeCachedCapabilities(in map[string]model.ModelCapabilities) map[string]model.ModelCapabilities {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]model.ModelCapabilities, len(in))
	for id, caps := range in {
		if id == "" {
			continue
		}
		caps.ThinkingLevels = normalizeThinkingLevels(caps.ThinkingLevels)
		if caps.ContextWindow < 0 {
			caps.ContextWindow = 0
		}
		if caps.MaxOutput < 0 {
			caps.MaxOutput = 0
		}
		if caps.ContextWindow > 0 && caps.MaxOutput > caps.ContextWindow {
			caps.MaxOutput = caps.ContextWindow
		}
		out[id] = caps
	}
	return out
}

func normalizeThinkingLevels(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		level := strings.ToLower(strings.TrimSpace(raw))
		switch level {
		case "minimal":
			level = "low"
		case "xhigh", "max":
			level = "high"
		case "off", "low", "medium", "high":
		default:
			continue
		}
		if level == "" || seen[level] {
			continue
		}
		seen[level] = true
		out = append(out, level)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func defaultThinkingLevels() []string {
	return []string{"off", "low", "medium", "high"}
}
