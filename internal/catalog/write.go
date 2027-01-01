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

var discoveryKinds = map[string]bool{
	"":                      true,
	"openai-models-list":    true,
	"anthropic-models-list": true,
	"gemini-models-list":    true,
	"ollama":                true,
}

// providerSpecIssue returns the offending field and a user-facing reason when a
// provider entry violates the models.yml semantics shared by file loading and
// SaveProvider. APIType registration is checked separately because hand-written
// files may name a protocol whose adapter is not registered yet.
func providerSpecIssue(spec model.ProviderSpec) (field, reason string) {
	if spec.ID != "" && !providerIDRe.MatchString(spec.ID) {
		return "id", "provider id 格式无效"
	}
	if strings.TrimSpace(spec.Name) == "" {
		return "name", "name 不能为空"
	}
	if spec.APIType == "" {
		return "api_type", "api_type 不能为空"
	}
	if spec.ID == "demo" && spec.APIType != "demo" {
		return "id", "demo 为内置保留服务商 ID"
	}
	if spec.APIType == "demo" {
		if spec.Endpoint != "" {
			return "endpoint", "demo 服务商不允许填写 endpoint"
		}
		if spec.EnvVar != "" {
			return "env_var", "demo 服务商不允许填写 env_var"
		}
		if spec.Discovery != "" {
			return "discovery", "demo 服务商不支持 discovery"
		}
		return "", ""
	}
	ep := strings.TrimSpace(spec.Endpoint)
	if ep == "" {
		return "endpoint", "endpoint 不能为空"
	}
	u, err := url.Parse(ep)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "endpoint", "endpoint 必须为 http:// 或 https:// URL"
	}
	if spec.EnvVar != "" && !envVarRe.MatchString(spec.EnvVar) {
		return "env_var", "env_var 不是合法的环境变量名"
	}
	if !discoveryKinds[spec.Discovery] {
		return "discovery", "不支持的 discovery 类型: " + spec.Discovery
	}
	return "", ""
}

// modelSpecIssue mirrors providerSpecIssue for embedded model entries.
func modelSpecIssue(m model.ModelSpec) (field, reason string) {
	if m.ModelID == "" || strings.TrimSpace(m.ModelID) != m.ModelID {
		return "model_id", "model_id 不能为空且首尾不能有空白"
	}
	for _, r := range m.ModelID {
		if r < 0x20 || r == 0x7f {
			return "model_id", "model_id 不能包含控制字符"
		}
	}
	if m.ContextWindow <= 0 {
		return "context_window", "context_window 必须为正整数"
	}
	if m.MaxOutput <= 0 {
		return "max_output", "max_output 必须为正整数"
	}
	if m.MaxOutput > m.ContextWindow {
		return "max_output", "max_output 不能大于 context_window"
	}
	return "", ""
}

func validateProviderFields(apiTypes map[string]bool, spec model.ProviderSpec) error {
	if !apiTypes[spec.APIType] {
		return model.ErrCatalogInvalid
	}
	if field, _ := providerSpecIssue(spec); field != "" {
		return model.ErrCatalogInvalid
	}
	return nil
}

func validateModelSpec(m model.ModelSpec) error {
	if field, _ := modelSpecIssue(m); field != "" {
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

type commitOptions struct {
	expectedRev *model.CatalogRevision
	token       model.ImpactToken
	impactRef   model.ModelRef
	precheck    func([]storedProvider) error
}

// commitWrite validates the disk revision/fingerprint and mutation under the
// catalog lock, builds candidate provider bindings outside that lock, then
// revalidates and commits atomically. Candidate leases are released whenever
// the write is not published.
func (c *Catalog) commitWrite(ctx context.Context, opt commitOptions, build func([]storedProvider, model.ModelRef) (mutationResult, error)) (model.CatalogRevision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		prevRev      model.CatalogRevision
		prevFP       [32]byte
		prevCacheGen uint64
		prep         mutationResult
		effective    []storedProvider
		data         []byte
		newFP        [32]byte
	)
	// Phase 1: validate against a consistent catalog snapshot and prepare the
	// serialized mutation while holding the file lock.
	err := c.withFileLock(ctx, func() error {
		c.mu.RLock()
		loadErr := c.loadErr
		prevRev, prevFP = c.revision, c.fingerprint
		prevCacheGen = c.cacheGen
		cacheSnap := cloneModelCache(c.cache)
		providers := cloneStoredProviders(c.providers)
		def := c.defaultModel
		c.mu.RUnlock()
		if loadErr != nil {
			return model.ErrCatalogCorrupt
		}
		raw, _, rerr := readDisk(c.path)
		if rerr != nil {
			return model.ErrCatalogConflict
		}
		diskFP := sha256.Sum256(raw)
		if opt.precheck != nil {
			if err := opt.precheck(cloneStoredProviders(providers)); err != nil {
				return err
			}
		}
		if diskFP != prevFP {
			return model.ErrCatalogConflict
		}
		if opt.impactRef.Provider != "" {
			fresh, err := c.computeImpactUnderLock(ctx, opt.impactRef, diskFP)
			if err != nil {
				return err
			}
			if opt.token == "" || !hmac.Equal([]byte(fresh.Token), []byte(opt.token)) {
				return model.ErrCatalogConflict
			}
		}
		if opt.expectedRev != nil && *opt.expectedRev != prevRev {
			return model.ErrCatalogConflict
		}
		res, err := build(providers, def)
		if err != nil {
			return err
		}
		assignTargetGenerations(res.providers)
		out, err := marshalDiskYAML(res.providers, res.def)
		if err != nil {
			return err
		}
		prep, data, newFP = res, out, sha256.Sum256(out)
		effective = effectiveProviders(res.providers, cacheSnap)
		return nil
	})
	if err != nil {
		return 0, err
	}

	// Phase 2: construct provider bindings without holding the catalog lock.
	bindings, leases := c.buildBindings(effective)
	committed := false
	var newRev model.CatalogRevision
	err = c.withFileLock(ctx, func() error {
		c.mu.RLock()
		same := c.revision == prevRev && c.fingerprint == prevFP && c.cacheGen == prevCacheGen && c.loadErr == nil
		c.mu.RUnlock()
		if !same {
			return model.ErrCatalogConflict
		}
		raw, _, rerr := readDisk(c.path)
		if rerr != nil || sha256.Sum256(raw) != prevFP {
			return model.ErrCatalogConflict
		}
		if opt.impactRef.Provider != "" {
			fresh, err := c.computeImpactUnderLock(ctx, opt.impactRef, prevFP)
			if err != nil {
				return err
			}
			if opt.token == "" || !hmac.Equal([]byte(fresh.Token), []byte(opt.token)) {
				return model.ErrCatalogConflict
			}
		}
		if err := atomicWriteFile(c.path, data); err != nil {
			return err
		}
		c.mu.Lock()
		if c.revision != prevRev || c.fingerprint != prevFP || c.cacheGen != prevCacheGen || c.loadErr != nil {
			c.mu.Unlock()
			return model.ErrCatalogConflict
		}
		c.providers = prep.providers
		c.defaultModel = prep.def
		c.fingerprint = newFP
		c.revision = prevRev + 1
		c.bindings = bindings
		oldLeases := c.leases
		c.leases = leases
		newRev = c.revision
		c.mu.Unlock()
		retireLeaseMap(oldLeases)
		committed = true
		return nil
	})
	if !committed {
		retireLeaseMap(leases)
	}
	if err != nil {
		return 0, err
	}
	return newRev, nil
}

// hideDiscoveredModel records a cache tombstone for a model supplied only by
// discovery. models.yml is not touched; the effective view and bindings drop
// the model until the provider fingerprint changes or a later explicit
// SaveModel overrides it.
func (c *Catalog) hideDiscoveredModel(ctx context.Context, ref model.ModelRef, token model.ImpactToken) (model.CatalogRevision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var (
		prevRev      model.CatalogRevision
		prevFP       [32]byte
		prevCacheGen uint64
		newCache     modelCache
		effective    []storedProvider
		clearDefault bool
	)
	err := c.withFileLock(ctx, func() error {
		c.mu.RLock()
		if c.loadErr != nil {
			c.mu.RUnlock()
			return model.ErrCatalogCorrupt
		}
		prevRev, prevFP, prevCacheGen = c.revision, c.fingerprint, c.cacheGen
		providers := cloneStoredProviders(c.providers)
		cacheSnap := cloneModelCache(c.cache)
		def := c.defaultModel
		c.mu.RUnlock()
		raw, _, rerr := readDisk(c.path)
		if rerr != nil || sha256.Sum256(raw) != prevFP {
			return model.ErrCatalogConflict
		}
		idx, ok := findProvider(providers, ref.Provider)
		if !ok {
			return model.ErrCatalogNotFound
		}
		if _, explicit := findModel(providers[idx].Models, ref.Model); explicit {
			return model.ErrCatalogConflict
		}
		entry, ok := cacheEntryFor(cacheSnap, providers[idx])
		if !ok {
			return model.ErrCatalogNotFound
		}
		inEntry := false
		for _, m := range entry.Models {
			if m.ModelID == ref.Model {
				inEntry = true
				break
			}
		}
		if !inEntry {
			return model.ErrCatalogNotFound
		}
		if _, ok := findModel(effectiveModels(providers[idx], cacheSnap), ref.Model); !ok {
			return model.ErrCatalogNotFound
		}
		fresh, err := c.computeImpactUnderLock(ctx, ref, prevFP)
		if err != nil {
			return err
		}
		if token == "" || !hmac.Equal([]byte(fresh.Token), []byte(token)) {
			return model.ErrCatalogConflict
		}
		newCache = cloneModelCache(cacheSnap)
		e := newCache.Providers[ref.Provider]
		present := false
		for _, id := range e.Hidden {
			if id == ref.Model {
				present = true
				break
			}
		}
		if !present {
			e.Hidden = append(e.Hidden, ref.Model)
		}
		newCache.Providers[ref.Provider] = e
		effective = effectiveProviders(providers, newCache)
		clearDefault = def.Provider == ref.Provider && def.Model == ref.Model
		return nil
	})
	if err != nil {
		return 0, err
	}
	bindings, leases := c.buildBindings(effective)
	committed := false
	var newRev model.CatalogRevision
	err = c.withFileLock(ctx, func() error {
		c.mu.RLock()
		same := c.revision == prevRev && c.fingerprint == prevFP && c.cacheGen == prevCacheGen && c.loadErr == nil
		c.mu.RUnlock()
		if !same {
			return model.ErrCatalogConflict
		}
		raw, _, rerr := readDisk(c.path)
		if rerr != nil || sha256.Sum256(raw) != prevFP {
			return model.ErrCatalogConflict
		}
		fresh, err := c.computeImpactUnderLock(ctx, ref, prevFP)
		if err != nil {
			return err
		}
		if token == "" || !hmac.Equal([]byte(fresh.Token), []byte(token)) {
			return model.ErrCatalogConflict
		}
		if err := writeModelCache(c.cachePath, newCache); err != nil {
			return err
		}
		c.mu.Lock()
		if c.revision != prevRev || c.fingerprint != prevFP || c.cacheGen != prevCacheGen || c.loadErr != nil {
			c.mu.Unlock()
			return model.ErrCatalogConflict
		}
		c.cache = newCache
		c.cacheGen++
		c.revision = prevRev + 1
		c.bindings = bindings
		oldLeases := c.leases
		c.leases = leases
		if clearDefault && c.defaultModel == ref {
			c.defaultModel = model.ModelRef{}
		}
		newRev = c.revision
		c.mu.Unlock()
		retireLeaseMap(oldLeases)
		committed = true
		return nil
	})
	if !committed {
		retireLeaseMap(leases)
	}
	if err != nil {
		return 0, err
	}
	return newRev, nil
}

func (c *Catalog) runWrite(ctx context.Context, expectedRevision model.CatalogRevision, build func([]storedProvider, model.ModelRef) (mutationResult, error)) (model.CatalogRevision, error) {
	return c.commitWrite(ctx, commitOptions{expectedRev: &expectedRevision}, build)
}

// SaveProviderKey persists a static API key for the provider's env:<VAR>
// credential source in the configured credential store. It never touches
// models.yml, so CatalogRevision is unchanged and concurrent catalog writes are
// unaffected.
func (c *Catalog) SaveProviderKey(ctx context.Context, providerID, apiKey string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.cfg.IsClosed != nil && c.cfg.IsClosed() {
		return model.ErrCatalogClosed
	}
	c.mu.RLock()
	le := c.loadErr
	var p storedProvider
	found := false
	for _, cand := range c.providers {
		if cand.ID == providerID {
			p = cand
			found = true
			break
		}
	}
	c.mu.RUnlock()
	if le != nil {
		return model.ErrCatalogCorrupt
	}
	if !found {
		return model.ErrCatalogNotFound
	}
	if p.APIType == "demo" || p.EnvVar == "" {
		return model.ErrCatalogInvalid
	}
	key := strings.TrimSpace(apiKey)
	if key == "" || len(key) > 8192 {
		return model.ErrCatalogInvalid
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return model.ErrCatalogInvalid
		}
	}
	writer, ok := c.cfg.Auth.(model.APIKeyStore)
	if !ok {
		return model.ErrCredentialStoreUnavailable
	}
	source := model.CredentialSourceForEnv(p.EnvVar)
	if err := writer.SaveAPIKey(ctx, source, key); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return model.ErrCredentialStoreUnavailable
	}
	return nil
}

func (c *Catalog) SaveProvider(ctx context.Context, spec model.ProviderSpec, expectedRevision model.CatalogRevision) (model.CatalogRevision, error) {
	return c.runWrite(ctx, expectedRevision, func(providers []storedProvider, def model.ModelRef) (mutationResult, error) {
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
				Discovery:        spec.Discovery,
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
			if spec.Discovery != "" {
				existing.Discovery = spec.Discovery
			}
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
			Discovery:        spec.Discovery,
			TargetGeneration: randomHex(8),
			Models:           []model.ModelSpec{},
		}
		providers = append(providers, np)
		return mutationResult{providers: providers, def: def}, nil
	})
}

func (c *Catalog) SetProviderEnabled(ctx context.Context, providerID string, enabled bool, expectedRevision model.CatalogRevision) (model.CatalogRevision, error) {
	return c.runWrite(ctx, expectedRevision, func(providers []storedProvider, def model.ModelRef) (mutationResult, error) {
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
}

func (c *Catalog) SaveModel(ctx context.Context, providerID string, m model.ModelSpec, expectedRevision model.CatalogRevision) (model.CatalogRevision, error) {
	return c.runWrite(ctx, expectedRevision, func(providers []storedProvider, def model.ModelRef) (mutationResult, error) {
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
}

func (c *Catalog) SetDefaultModel(ctx context.Context, ref model.ModelRef, expectedRevision model.CatalogRevision) (model.CatalogRevision, error) {
	return c.runWrite(ctx, expectedRevision, func(providers []storedProvider, def model.ModelRef) (mutationResult, error) {
		if ref.Provider == "" && ref.Model == "" {
			return mutationResult{providers: providers, def: model.ModelRef{}}, nil
		}
		idx, ok := findProvider(providers, ref.Provider)
		if !ok {
			return mutationResult{}, model.ErrCatalogNotFound
		}
		p := providers[idx]
		if !p.Enabled || c.keyStateFor(ctx, p) == model.KeyMissing {
			return mutationResult{}, model.ErrCatalogInvalid
		}
		if ref.Model == "" {
			return mutationResult{}, model.ErrCatalogInvalid
		}
		c.mu.RLock()
		cacheSnap := cloneModelCache(c.cache)
		c.mu.RUnlock()
		if _, mok := findModel(effectiveModels(p, cacheSnap), ref.Model); !mok {
			return mutationResult{}, model.ErrCatalogNotFound
		}
		return mutationResult{providers: providers, def: ref}, nil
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
	return c.commitWrite(ctx, commitOptions{
		token:     token,
		impactRef: model.ModelRef{Provider: providerID},
		// Verify existence before token comparison per contract ordering.
		precheck: func(providers []storedProvider) error {
			if _, ok := findProvider(providers, providerID); !ok {
				return model.ErrCatalogNotFound
			}
			return nil
		},
	}, func(providers []storedProvider, def model.ModelRef) (mutationResult, error) {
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
}

func (c *Catalog) RemoveModel(ctx context.Context, ref model.ModelRef, token model.ImpactToken) (model.CatalogRevision, error) {
	c.mu.RLock()
	le := c.loadErr
	discoveredOnly := false
	for _, p := range c.providers {
		if p.ID != ref.Provider {
			continue
		}
		if ref.Model != "" {
			if _, explicit := findModel(p.Models, ref.Model); !explicit {
				if _, ok := findModel(effectiveModels(p, c.cache), ref.Model); ok {
					discoveredOnly = true
				}
			}
		}
		break
	}
	c.mu.RUnlock()
	if le != nil {
		return 0, model.ErrCatalogCorrupt
	}
	if discoveredOnly {
		return c.hideDiscoveredModel(ctx, ref, token)
	}
	return c.commitWrite(ctx, commitOptions{
		token:     token,
		impactRef: ref,
		precheck: func(providers []storedProvider) error {
			pIdx, ok := findProvider(providers, ref.Provider)
			if !ok {
				return model.ErrCatalogNotFound
			}
			if ref.Model == "" {
				return model.ErrCatalogInvalid
			}
			if _, mOk := findModel(providers[pIdx].Models, ref.Model); !mOk {
				return model.ErrCatalogNotFound
			}
			return nil
		},
	}, func(providers []storedProvider, def model.ModelRef) (mutationResult, error) {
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
}
