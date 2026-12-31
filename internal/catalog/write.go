package catalog

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"sort"
	"strings"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/model"
)

func validateProviderFields(apiTypes map[string]bool, spec model.ProviderSpec) error {
	if !apiTypes[spec.APIType] {
		return model.ErrCatalogInvalid
	}
	if strings.TrimSpace(spec.Name) == "" {
		return model.ErrCatalogInvalid
	}
	if spec.APIType == "demo" {
		if spec.Endpoint != "" || spec.EnvVar != "" {
			return model.ErrCatalogInvalid
		}
	} else {
		if spec.Endpoint == "" {
			return model.ErrCatalogInvalid
		}
		u, err := url.Parse(spec.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return model.ErrCatalogInvalid
		}
	}
	if spec.EnvVar != "" && !envVarRe.MatchString(spec.EnvVar) {
		return model.ErrCatalogInvalid
	}
	return nil
}

func validateModelSpec(m model.ModelSpec) error {
	if m.ModelID == "" || strings.TrimSpace(m.ModelID) != m.ModelID {
		return model.ErrCatalogInvalid
	}
	for _, r := range m.ModelID {
		if r < 0x20 || r == 0x7f {
			return model.ErrCatalogInvalid
		}
	}
	if m.ContextWindow <= 0 || m.MaxOutput <= 0 || m.MaxOutput > m.ContextWindow {
		return model.ErrCatalogInvalid
	}
	return nil
}

func findProvider(providers []storedProvider, id string) (int, bool) {
	for i, p := range providers {
		if p.ID == id {
			return i, true
		}
	}
	return -1, false
}

func findModel(models []model.ModelSpec, id string) (int, bool) {
	for i, m := range models {
		if m.ModelID == id {
			return i, true
		}
	}
	return -1, false
}

type mutationResult struct {
	providers []storedProvider
	def       model.ModelRef
}

// commitLocked validates disk revision/fingerprint, runs build, writes atomically and publishes state.
// Caller must already hold withFileLock. Returns new revision.
func (c *Catalog) commitLocked(ctx context.Context, expectedRev *model.CatalogRevision, token model.ImpactToken, impactRef model.ModelRef, build func([]storedProvider, model.ModelRef) (mutationResult, error)) (model.CatalogRevision, error) {
	c.mu.RLock()
	loadErr := c.loadErr
	cachedFP := c.fingerprint
	cachedRev := c.revision
	providers := cloneStoredProviders(c.providers)
	def := c.defaultModel
	c.mu.RUnlock()

	if loadErr != nil {
		return 0, model.ErrCatalogCorrupt
	}
	raw, _, err := readDisk(c.path)
	if err != nil {
		return 0, model.ErrCatalogConflict
	}
	diskFP := sha256.Sum256(raw)
	if impactRef.Provider != "" {
		fresh, err := c.computeImpactUnderLock(ctx, impactRef, diskFP)
		if err != nil {
			return 0, err
		}
		if token == "" || !hmac.Equal([]byte(fresh.Token), []byte(token)) {
			return 0, model.ErrCatalogConflict
		}
	}
	if expectedRev != nil {
		if *expectedRev != cachedRev || diskFP != cachedFP {
			return 0, model.ErrCatalogConflict
		}
	}
	res, err := build(providers, def)
	if err != nil {
		return 0, err
	}
	for i := range res.providers {
		if res.providers[i].TargetGeneration == "" {
			res.providers[i].TargetGeneration = randomHex(8)
		}
	}
	data, err := marshalDiskYAML(res.providers, res.def)
	if err != nil {
		return 0, err
	}
	bindings, leases := c.buildBindings(res.providers)
	if err := atomicWriteFile(c.path, data); err != nil {
		retireLeaseMap(leases)
		return 0, err
	}
	newFP := sha256.Sum256(data)
	c.mu.Lock()
	if c.revision != cachedRev || c.fingerprint != cachedFP || c.loadErr != nil {
		c.mu.Unlock()
		retireLeaseMap(leases)
		return 0, model.ErrCatalogConflict
	}
	c.providers = res.providers
	c.defaultModel = res.def
	c.fingerprint = newFP
	c.revision = cachedRev + 1
	c.bindings = bindings
	oldLeases := c.leases
	c.leases = leases
	newRev := c.revision
	c.mu.Unlock()
	retireLeaseMap(oldLeases)
	return newRev, nil
}

func (c *Catalog) runWrite(ctx context.Context, fn func() (model.CatalogRevision, error)) (model.CatalogRevision, error) {
	var newRev model.CatalogRevision
	err := c.withFileLock(ctx, func() error {
		r, err := fn()
		if err != nil {
			return err
		}
		newRev = r
		return nil
	})
	if err != nil {
		return 0, err
	}
	c.firePublish()
	return newRev, nil
}

func (c *Catalog) SaveProvider(ctx context.Context, spec model.ProviderSpec, expectedRevision model.CatalogRevision) (model.CatalogRevision, error) {
	return c.runWrite(ctx, func() (model.CatalogRevision, error) {
		return c.commitLocked(ctx, &expectedRevision, "", model.ModelRef{}, func(providers []storedProvider, def model.ModelRef) (mutationResult, error) {
			if err := validateProviderFields(c.protocolSet, spec); err != nil {
				return mutationResult{}, err
			}
			endpoint := ""
			if spec.APIType != "demo" {
				endpoint = model.NormalizeEndpoint(spec.Endpoint)
			}
			name := strings.TrimSpace(spec.Name)
			if spec.ID == "" {
				id := ""
				for range 100 {
					cand := "p-" + randomHex(6)
					if _, exists := findProvider(providers, cand); !exists {
						id = cand
						break
					}
				}
				if id == "" {
					return mutationResult{}, model.ErrCatalogInvalid
				}
				np := storedProvider{
					ID:               id,
					Name:             name,
					APIType:          spec.APIType,
					Endpoint:         endpoint,
					EnvVar:           spec.EnvVar,
					Enabled:          true,
					TargetGeneration: randomHex(8),
					Models:           []model.ModelSpec{},
				}
				providers = append(providers, np)
				return mutationResult{providers: providers, def: def}, nil
			}
			if !providerIDRe.MatchString(spec.ID) {
				return mutationResult{}, model.ErrCatalogInvalid
			}
			if idx, ok := findProvider(providers, spec.ID); ok {
				existing := providers[idx]
				if existing.APIType != spec.APIType {
					return mutationResult{}, model.ErrCatalogInvalid
				}
				existing.Name = name
				existing.Endpoint = endpoint
				existing.EnvVar = spec.EnvVar
				providers[idx] = existing
				return mutationResult{providers: providers, def: def}, nil
			}
			np := storedProvider{
				ID:               spec.ID,
				Name:             name,
				APIType:          spec.APIType,
				Endpoint:         endpoint,
				EnvVar:           spec.EnvVar,
				Enabled:          true,
				TargetGeneration: randomHex(8),
				Models:           []model.ModelSpec{},
			}
			providers = append(providers, np)
			return mutationResult{providers: providers, def: def}, nil
		})
	})
}

func (c *Catalog) SetProviderEnabled(ctx context.Context, providerID string, enabled bool, expectedRevision model.CatalogRevision) (model.CatalogRevision, error) {
	return c.runWrite(ctx, func() (model.CatalogRevision, error) {
		return c.commitLocked(ctx, &expectedRevision, "", model.ModelRef{}, func(providers []storedProvider, def model.ModelRef) (mutationResult, error) {
			idx, ok := findProvider(providers, providerID)
			if !ok {
				return mutationResult{}, model.ErrCatalogNotFound
			}
			providers[idx].Enabled = enabled
			if !enabled && def.Provider == providerID {
				def = model.ModelRef{}
			}
			return mutationResult{providers: providers, def: def}, nil
		})
	})
}

func (c *Catalog) SaveModel(ctx context.Context, providerID string, m model.ModelSpec, expectedRevision model.CatalogRevision) (model.CatalogRevision, error) {
	return c.runWrite(ctx, func() (model.CatalogRevision, error) {
		return c.commitLocked(ctx, &expectedRevision, "", model.ModelRef{}, func(providers []storedProvider, def model.ModelRef) (mutationResult, error) {
			idx, ok := findProvider(providers, providerID)
			if !ok {
				return mutationResult{}, model.ErrCatalogNotFound
			}
			if err := validateModelSpec(m); err != nil {
				return mutationResult{}, err
			}
			clean := model.ModelSpec{
				ModelID:        m.ModelID,
				Name:           m.Name,
				ContextWindow:  m.ContextWindow,
				MaxOutput:      m.MaxOutput,
				ThinkingLevels: append([]string(nil), m.ThinkingLevels...),
			}
			if clean.Name == "" {
				clean.Name = clean.ModelID
			}
			if mIdx, found := findModel(providers[idx].Models, m.ModelID); found {
				providers[idx].Models[mIdx] = clean
			} else {
				providers[idx].Models = append(providers[idx].Models, clean)
			}
			return mutationResult{providers: providers, def: def}, nil
		})
	})
}

func (c *Catalog) SetDefaultModel(ctx context.Context, ref model.ModelRef, expectedRevision model.CatalogRevision) (model.CatalogRevision, error) {
	return c.runWrite(ctx, func() (model.CatalogRevision, error) {
		return c.commitLocked(ctx, &expectedRevision, "", model.ModelRef{}, func(providers []storedProvider, def model.ModelRef) (mutationResult, error) {
			if ref.Provider == "" && ref.Model == "" {
				return mutationResult{providers: providers, def: model.ModelRef{}}, nil
			}
			idx, ok := findProvider(providers, ref.Provider)
			if !ok {
				return mutationResult{}, model.ErrCatalogNotFound
			}
			p := providers[idx]
			if !p.Enabled || keyStateFor(p) == model.KeyMissing {
				return mutationResult{}, model.ErrCatalogInvalid
			}
			if ref.Model == "" {
				return mutationResult{}, model.ErrCatalogInvalid
			}
			if _, mok := findModel(p.Models, ref.Model); !mok {
				return mutationResult{}, model.ErrCatalogNotFound
			}
			return mutationResult{providers: providers, def: ref}, nil
		})
	})
}

func (c *Catalog) Impact(ctx context.Context, ref model.ModelRef) (model.CatalogImpact, error) {
	if ref.Provider == "" {
		return model.CatalogImpact{}, model.ErrCatalogInvalid
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var imp model.CatalogImpact
	err := c.withFileLock(ctx, func() error {
		raw, _, _ := readDisk(c.path)
		fp := sha256.Sum256(raw)
		got, err := c.computeImpactUnderLock(ctx, ref, fp)
		if err != nil {
			return err
		}
		imp = got
		return nil
	})
	if err != nil {
		return model.CatalogImpact{}, err
	}
	return imp, nil
}

func (c *Catalog) computeImpactUnderLock(ctx context.Context, ref model.ModelRef, fp [32]byte) (model.CatalogImpact, error) {
	if ref.Provider == "" {
		return model.CatalogImpact{}, model.ErrCatalogInvalid
	}
	c.mu.RLock()
	rev := c.revision
	def := c.defaultModel
	c.mu.RUnlock()

	type refSel struct {
		provider string
		model    string
		title    string
	}
	byID := map[string]refSel{}
	if c.cfg.Meta != nil {
		list, err := c.cfg.Meta.ListMeta(ctx, journal.MetaFilter{IncludeArchived: true})
		if err != nil {
			return model.CatalogImpact{}, err
		}
		for _, s := range list {
			sid := string(s.Session)
			byID[sid] = refSel{provider: s.ModelProvider, model: s.ModelID, title: s.Title}
		}
	}
	if c.cfg.OpenSelections != nil {
		for _, os := range c.cfg.OpenSelections() {
			if os.SessionID == "" {
				continue
			}
			byID[os.SessionID] = refSel{provider: os.Provider, model: os.Model, title: os.Title}
		}
	}
	ids := make([]string, 0)
	titlesByID := make(map[string]string, len(byID))
	for sid, sel := range byID {
		if sel.provider != ref.Provider {
			continue
		}
		if ref.Model != "" && sel.model != ref.Model {
			continue
		}
		ids = append(ids, sid)
		title := sel.title
		if title == "" {
			title = sid
		}
		if title == "" {
			title = "(未命名)"
		}
		titlesByID[sid] = title
	}
	if ids == nil {
		ids = []string{}
	}
	sort.Strings(ids)
	titles := make([]string, 0, 5)
	for i, sid := range ids {
		if i >= 5 {
			break
		}
		titles = append(titles, titlesByID[sid])
	}
	defaultAffected := def.Provider == ref.Provider && (ref.Model == "" || def.Model == ref.Model)
	payload := struct {
		Ref            model.ModelRef        `json:"ref"`
		Revision       model.CatalogRevision `json:"revision"`
		FingerprintHex string                `json:"fingerprint_hex"`
		SessionIDs     []string              `json:"session_ids"`
		DefaultModel   model.ModelRef        `json:"default_model"`
	}{ref, rev, hex.EncodeToString(fp[:]), ids, def}
	rawJSON, _ := json.Marshal(payload)
	mac := hmac.New(sha256.New, c.impactKey[:])
	_, _ = mac.Write(rawJSON)
	token := model.ImpactToken(hex.EncodeToString(mac.Sum(nil)))
	return model.CatalogImpact{
		Token:           token,
		Revision:        rev,
		SessionCount:    len(ids),
		SessionTitles:   titles,
		DefaultAffected: defaultAffected,
	}, nil
}

func (c *Catalog) RemoveProvider(ctx context.Context, providerID string, token model.ImpactToken) (model.CatalogRevision, error) {
	var newRev model.CatalogRevision
	err := c.withFileLock(ctx, func() error {
		c.mu.RLock()
		le := c.loadErr
		c.mu.RUnlock()
		if le != nil {
			return model.ErrCatalogCorrupt
		}
		// Verify existence before token comparison per contract ordering.
		providersSnap := c.snapshotProviders()
		if _, ok := findProvider(providersSnap, providerID); !ok {
			return model.ErrCatalogNotFound
		}
		rev, err := c.commitLocked(ctx, nil, token, model.ModelRef{Provider: providerID}, func(providers []storedProvider, def model.ModelRef) (mutationResult, error) {
			idx, ok := findProvider(providers, providerID)
			if !ok {
				return mutationResult{}, model.ErrCatalogNotFound
			}
			providers = append(providers[:idx], providers[idx+1:]...)
			if def.Provider == providerID {
				def = model.ModelRef{}
			}
			return mutationResult{providers: providers, def: def}, nil
		})
		if err != nil {
			return err
		}
		newRev = rev
		return nil
	})
	if err != nil {
		return 0, err
	}
	c.firePublish()
	return newRev, nil
}

func (c *Catalog) RemoveModel(ctx context.Context, ref model.ModelRef, token model.ImpactToken) (model.CatalogRevision, error) {
	var newRev model.CatalogRevision
	err := c.withFileLock(ctx, func() error {
		c.mu.RLock()
		le := c.loadErr
		c.mu.RUnlock()
		if le != nil {
			return model.ErrCatalogCorrupt
		}
		providersSnap := c.snapshotProviders()
		pIdx, ok := findProvider(providersSnap, ref.Provider)
		if !ok {
			return model.ErrCatalogNotFound
		}
		if ref.Model == "" {
			return model.ErrCatalogInvalid
		}
		if _, mOk := findModel(providersSnap[pIdx].Models, ref.Model); !mOk {
			return model.ErrCatalogNotFound
		}
		rev, err := c.commitLocked(ctx, nil, token, ref, func(providers []storedProvider, def model.ModelRef) (mutationResult, error) {
			idx, ok := findProvider(providers, ref.Provider)
			if !ok {
				return mutationResult{}, model.ErrCatalogNotFound
			}
			mIdx, mOk := findModel(providers[idx].Models, ref.Model)
			if !mOk {
				return mutationResult{}, model.ErrCatalogNotFound
			}
			providers[idx].Models = append(providers[idx].Models[:mIdx], providers[idx].Models[mIdx+1:]...)
			if def.Provider == ref.Provider && def.Model == ref.Model {
				def = model.ModelRef{}
			}
			return mutationResult{providers: providers, def: def}, nil
		})
		if err != nil {
			return err
		}
		newRev = rev
		return nil
	})
	if err != nil {
		return 0, err
	}
	c.firePublish()
	return newRev, nil
}

func (c *Catalog) snapshotProviders() []storedProvider {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return cloneStoredProviders(c.providers)
}
