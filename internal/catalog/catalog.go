package catalog

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/model"
)

type OpenSelection struct {
	SessionID string
	Provider  string
	Model     string
	Title     string
}

type Config struct {
	Path           string
	CachePath      string // 空则取 <Path>.cache.json
	Now            func() time.Time
	HTTPClient     *http.Client
	Meta           journal.MetaStore
	Borrowed       map[string]model.ProviderBinding
	Protocols      []model.ProtocolFactory
	Auth           model.AuthResolver
	ModelSlots     chan struct{}
	IsClosed       func() bool
	OpenSelections func() []OpenSelection
}

type bindingKey struct {
	provider string
	model    string
}

type bindingEntry struct {
	provider model.Provider
	desc     model.TargetDescriptor
}

type Catalog struct {
	cfg         Config
	path        string
	cachePath   string
	lockPath    string
	localSem    chan struct{}
	now         func() time.Time
	client      *http.Client
	protocols   []model.ProtocolInfo
	factories   map[string]model.ProtocolFactory
	protocolSet map[string]bool
	impactKey   [32]byte

	mu           sync.RWMutex
	revision     model.CatalogRevision
	fingerprint  [32]byte
	loadErr      *model.CatalogFileError
	providers    []storedProvider
	defaultModel model.ModelRef
	bindings     map[bindingKey]bindingEntry
	leases       map[string]*providerLease
	cache        modelCache
	cacheGen     uint64
}

var _ model.Catalog = (*Catalog)(nil)

var (
	registryMu   sync.Mutex
	localSemByID = map[string]chan struct{}{}

	providerIDRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	envVarRe     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func localSemFor(lockPath string) chan struct{} {
	clean := filepath.Clean(lockPath)
	registryMu.Lock()
	defer registryMu.Unlock()
	sem, ok := localSemByID[clean]
	if !ok {
		sem = make(chan struct{}, 1)
		sem <- struct{}{}
		localSemByID[clean] = sem
	}
	return sem
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		sum := sha256.Sum256([]byte(time.Now().String()))
		b = sum[:nBytes]
	}
	return hex.EncodeToString(b)
}

func New(cfg Config) (*Catalog, error) {
	if cfg.Path == "" {
		return nil, model.ErrCatalogInvalid
	}
	seen := map[string]bool{}
	var protos []model.ProtocolInfo
	factories := map[string]model.ProtocolFactory{}
	for _, f := range cfg.Protocols {
		api := f.Info.APIType
		if api == "" || seen[api] {
			continue
		}
		seen[api] = true
		protos = append(protos, f.Info)
		if f.New != nil {
			factories[api] = f
		}
	}
	cachePath := cfg.CachePath
	if cachePath == "" {
		cachePath = filepath.Clean(cfg.Path) + ".cache.json"
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	c := &Catalog{
		cfg:         cfg,
		path:        filepath.Clean(cfg.Path),
		cachePath:   filepath.Clean(cachePath),
		lockPath:    filepath.Clean(cfg.Path) + ".lock",
		now:         now,
		client:      client,
		protocols:   protos,
		factories:   factories,
		protocolSet: seen,
		revision:    1,
		providers:   []storedProvider{},
		bindings:    map[bindingKey]bindingEntry{},
		cache:       emptyModelCache(),
	}
	if _, err := rand.Read(c.impactKey[:]); err != nil {
		c.impactKey = sha256.Sum256([]byte(randomHex(16)))
	}
	c.localSem = localSemFor(c.lockPath)

	// Initial load does not create models.yml (nor its lock file).
	c.loadInitialState()
	c.cache = c.loadCacheFile()
	effective := effectiveProviders(c.providers, c.cache)
	c.bindings, c.leases = c.buildBindings(effective)
	return c, nil
}

// withFileLock acquires the process-local semaphore and cross-process flock.
func (c *Catalog) withFileLock(ctx context.Context, fn func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.localSem:
	}
	defer func() { c.localSem <- struct{}{} }()

	if err := os.MkdirAll(filepath.Dir(c.lockPath), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(c.lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	fd := int(f.Fd())
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			return err
		}
		t := time.NewTimer(5 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
	defer func() { _ = syscall.Flock(fd, syscall.LOCK_UN) }()
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}

func (c *Catalog) WithLock(ctx context.Context, fn func() error) error {
	if fn == nil {
		return model.ErrCatalogInvalid
	}
	return c.withFileLock(ctx, fn)
}

// loadInitialState performs the initial read on a single-threaded Catalog.
func (c *Catalog) loadInitialState() {
	raw, exists, err := readDisk(c.path)
	if err != nil {
		c.loadErr = fileError(c.path, 0, 0, "读取 models.yml 失败: "+err.Error())
		c.defaultModel = model.ModelRef{}
		return
	}
	c.fingerprint = sha256.Sum256(raw)
	if !exists {
		c.loadErr = nil
		c.providers = []storedProvider{}
		c.defaultModel = model.ModelRef{}
		return
	}
	st, fe := parseDiskYAML(c.path, raw)
	if fe != nil {
		c.loadErr = fe
		c.defaultModel = model.ModelRef{}
		return
	}
	assignTargetGenerations(st.providers)
	c.loadErr = nil
	c.providers = st.providers
	c.defaultModel = st.defaultModel
}

func assignTargetGenerations(providers []storedProvider) {
	for i := range providers {
		if providers[i].TargetGeneration == "" {
			providers[i].TargetGeneration = randomHex(8)
		}
	}
}

func (c *Catalog) keyStateFor(ctx context.Context, p storedProvider) model.KeyState {
	if p.EnvVar == "" || p.APIType == "demo" {
		return model.KeyNotRequired
	}
	presence, ok := c.cfg.Auth.(model.CredentialPresence)
	if ok && presence.HasCredential(ctx, model.CredentialSourceForEnv(p.EnvVar)) {
		return model.KeySet
	}
	return model.KeyMissing
}

func expectedTarget(p storedProvider, modelID string, gen string) model.TargetDescriptor {
	ep := ""
	if p.APIType != "demo" {
		ep = model.NormalizeEndpoint(p.Endpoint)
	}
	return model.TargetDescriptor{
		Provider:         p.ID,
		Model:            modelID,
		Protocol:         p.APIType,
		Endpoint:         ep,
		CredentialSource: model.CredentialSourceForEnv(p.EnvVar),
		Generation:       gen,
	}
}

func (c *Catalog) View(ctx context.Context) (model.CatalogView, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	v := model.CatalogView{
		Revision:     c.revision,
		Path:         c.path,
		DefaultModel: c.defaultModel,
		Providers:    []model.CatalogProvider{},
	}
	if c.loadErr != nil {
		le := *c.loadErr
		v.LoadError = &le
		v.DefaultModel = model.ModelRef{}
		return v, nil
	}
	now := c.now()
	for _, p := range c.providers {
		effective := effectiveModels(p, c.cache)
		models := make([]model.ModelSpec, len(effective))
		for i, m := range effective {
			models[i] = m
			models[i].ThinkingLevels = append([]string(nil), m.ThinkingLevels...)
			models[i].TargetID = model.ComputeTargetID(expectedTarget(p, m.ModelID, p.TargetGeneration))
		}
		v.Providers = append(v.Providers, model.CatalogProvider{
			Spec:      p.spec(),
			Models:    models,
			KeyState:  c.keyStateFor(ctx, p),
			Discovery: discoveryStatusFor(p, c.cache, now),
		})
	}
	return v, nil
}

func (c *Catalog) Reload(ctx context.Context) (model.CatalogView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			v, _ := c.View(context.Background())
			return v, err
		}
		var (
			prevRev      model.CatalogRevision
			prevFP       [32]byte
			prevHadErr   bool
			newFP        [32]byte
			prevCacheGen uint64
			parsed       *diskState
			effective    []storedProvider
			needBuild    bool
			changed      bool
			appliedHere  bool
			fresh        modelCache
			cacheChanged bool
		)
		// Phase 1 under the catalog lock: read, parse, and either update
		// metadata in place (unchanged/corrupt/read failure) or prepare a
		// candidate snapshot whose bindings are built outside the lock. The
		// discovery cache file is re-read here too, so Reload is also the
		// pickup point for a cache refreshed by another process.
		err := c.withFileLock(ctx, func() error {
			raw, _, rerr := readDisk(c.path)
			c.mu.RLock()
			prevRev, prevFP, prevHadErr = c.revision, c.fingerprint, c.loadErr != nil
			prevCacheGen = c.cacheGen
			cacheSnap := cloneModelCache(c.cache)
			c.mu.RUnlock()
			fresh = c.loadCacheFile()
			cacheChanged = !sameModelCache(cacheSnap, fresh)
			if rerr != nil {
				c.mu.Lock()
				c.revision = prevRev + 1
				c.loadErr = fileError(c.path, 0, 0, "读取 models.yml 失败: "+rerr.Error())
				c.defaultModel = model.ModelRef{}
				c.mu.Unlock()
				appliedHere = true
				return nil
			}
			newFP = sha256.Sum256(raw)
			if !prevHadErr && newFP == prevFP && !cacheChanged {
				// Unchanged bytes and cache: keep the live provider instances
				// and generations (so TargetID stays stable) and only advance
				// the revision.
				c.mu.Lock()
				c.revision = prevRev + 1
				c.mu.Unlock()
				appliedHere = true
				return nil
			}
			st, fe := parseDiskYAML(c.path, raw)
			if fe != nil {
				c.mu.Lock()
				c.revision = prevRev + 1
				c.loadErr = fe
				c.defaultModel = model.ModelRef{}
				c.fingerprint = newFP
				c.mu.Unlock()
				appliedHere = true
				return nil
			}
			assignTargetGenerations(st.providers)
			if cacheChanged {
				cacheSnap = fresh
			}
			parsed = st
			effective = effectiveProviders(st.providers, cacheSnap)
			needBuild = true
			return nil
		})
		if err != nil {
			v, _ := c.View(context.Background())
			return v, err
		}
		if appliedHere {
			return c.View(ctx)
		}
		if !needBuild {
			continue
		}

		// Build candidate provider bindings without holding the catalog lock.
		bindings, leases := c.buildBindings(effective)

		var retry bool
		err = c.withFileLock(ctx, func() error {
			c.mu.RLock()
			same := c.revision == prevRev && c.fingerprint == prevFP && c.cacheGen == prevCacheGen && (c.loadErr != nil) == prevHadErr
			c.mu.RUnlock()
			if !same {
				retry = true
				return nil
			}
			raw, _, rerr := readDisk(c.path)
			if rerr != nil || sha256.Sum256(raw) != newFP {
				retry = true
				return nil
			}
			c.mu.Lock()
			if c.revision != prevRev || c.fingerprint != prevFP || c.cacheGen != prevCacheGen || (c.loadErr != nil) != prevHadErr {
				c.mu.Unlock()
				retry = true
				return nil
			}
			c.revision = prevRev + 1
			c.fingerprint = newFP
			c.loadErr = nil
			c.providers = parsed.providers
			c.defaultModel = parsed.defaultModel
			if cacheChanged {
				c.cache = fresh
				c.cacheGen++
			}
			oldLeases := c.leases
			c.bindings = bindings
			c.leases = leases
			c.mu.Unlock()
			retireLeaseMap(oldLeases)
			changed = true
			return nil
		})
		if retry {
			retireLeaseMap(leases)
			continue
		}
		if err != nil {
			retireLeaseMap(leases)
			v, _ := c.View(context.Background())
			return v, err
		}
		if !changed {
			retireLeaseMap(leases)
			continue
		}
		return c.View(ctx)
	}
}

func (c *Catalog) Protocols() []model.ProtocolInfo {
	return append([]model.ProtocolInfo(nil), c.protocols...)
}

func (c *Catalog) Presets() []model.ProviderPreset {
	return presets()
}

// DefaultPresets returns the built-in static preset list without disk access.
func DefaultPresets() []model.ProviderPreset { return presets() }

func presets() []model.ProviderPreset {
	// Official / gateway presets follow .docs/design/desktop.md §5.4 preset table and
	// pg-settings-model-presets grouping. Built-in endpoints, credential env vars,
	// discovery modes and seed models are hidden from the simplified add-provider
	// flow so the user only supplies the API key. Keep anthropic first and custom
	// last (PresetID "custom").
	noPresetModels := func() []model.ModelSpec { return []model.ModelSpec{} }
	src := []model.ProviderPreset{
		{
			PresetID:        "anthropic",
			GroupLabel:      "官方 API",
			DisplayName:     "Anthropic",
			SuggestedID:     "anthropic",
			APIType:         "anthropic",
			DefaultEndpoint: "https://api.anthropic.com/v1/messages",
			EnvVar:          "ANTHROPIC_API_KEY",
			Discovery:       "anthropic-models-list",
			LockedAPIType:   true,
			Models: []model.ModelSpec{
				{ModelID: "claude-sonnet-4-5", Name: "Claude Sonnet 4.5", ContextWindow: 200000, MaxOutput: 64000},
			},
		},
		{
			PresetID:        "openai",
			GroupLabel:      "官方 API",
			DisplayName:     "OpenAI",
			SuggestedID:     "openai",
			APIType:         "openai-compatible",
			DefaultEndpoint: "https://api.openai.com/v1",
			EnvVar:          "OPENAI_API_KEY",
			Discovery:       "openai-models-list",
			LockedAPIType:   true,
			Models: []model.ModelSpec{
				{ModelID: "gpt-4.1", Name: "GPT-4.1", ContextWindow: 1047576, MaxOutput: 32768},
			},
		},
		{PresetID: "gemini", GroupLabel: "官方 API", DisplayName: "Google Gemini", SuggestedID: "gemini", APIType: "gemini", DefaultEndpoint: "https://generativelanguage.googleapis.com/v1beta", EnvVar: "GEMINI_API_KEY", Discovery: "gemini-models-list", LockedAPIType: true, Models: noPresetModels()},
		{PresetID: "deepseek", GroupLabel: "官方 API", DisplayName: "DeepSeek", SuggestedID: "deepseek", APIType: "openai-compatible", DefaultEndpoint: "https://api.deepseek.com/v1", EnvVar: "DEEPSEEK_API_KEY", Discovery: "openai-models-list", LockedAPIType: true, Models: noPresetModels()},
		{PresetID: "zhipu", GroupLabel: "官方 API", DisplayName: "智谱 GLM", SuggestedID: "zhipu", APIType: "openai-compatible", DefaultEndpoint: "https://open.bigmodel.cn/api/paas/v4", EnvVar: "ZHIPU_API_KEY", Discovery: "openai-models-list", LockedAPIType: true, Models: noPresetModels()},
		{PresetID: "kimi", GroupLabel: "官方 API", DisplayName: "Kimi", SuggestedID: "kimi", APIType: "openai-compatible", DefaultEndpoint: "https://api.moonshot.cn/v1", EnvVar: "MOONSHOT_API_KEY", Discovery: "openai-models-list", LockedAPIType: true, Models: noPresetModels()},
		{PresetID: "minimax", GroupLabel: "官方 API", DisplayName: "MiniMax", SuggestedID: "minimax", APIType: "openai-compatible", DefaultEndpoint: "https://api.minimax.io/v1", EnvVar: "MINIMAX_API_KEY", Discovery: "openai-models-list", LockedAPIType: true, Models: noPresetModels()},
		{PresetID: "minimax-cn", GroupLabel: "官方 API", DisplayName: "MiniMax（中国站）", SuggestedID: "minimax-cn", APIType: "openai-compatible", DefaultEndpoint: "https://api.minimaxi.com/v1", EnvVar: "MINIMAX_CN_API_KEY", Discovery: "openai-models-list", LockedAPIType: true, Models: noPresetModels()},
		{PresetID: "opencode-go", GroupLabel: "网关", DisplayName: "OpenCode Go", SuggestedID: "opencode-go", APIType: "openai-compatible", DefaultEndpoint: "https://opencode.ai/inference/go/openai/v1", EnvVar: "OPENCODE_API_KEY", Discovery: "openai-models-list", LockedAPIType: true, Models: noPresetModels()},
		{PresetID: "command-code", GroupLabel: "网关", DisplayName: "Command Code", SuggestedID: "command-code", APIType: "openai-compatible", DefaultEndpoint: "https://api.commandcode.ai/provider/v1", EnvVar: "COMMAND_CODE_API_KEY", Discovery: "openai-models-list", LockedAPIType: true, Models: noPresetModels()},
		{PresetID: "orcarouter", GroupLabel: "网关", DisplayName: "OrcaRouter", SuggestedID: "orcarouter", APIType: "openai-compatible", DefaultEndpoint: "https://api.orcarouter.ai/v1", EnvVar: "ORCAROUTER_API_KEY", Discovery: "openai-models-list", LockedAPIType: true, Models: noPresetModels()},
		{
			PresetID:        "ollama",
			GroupLabel:      "本地",
			DisplayName:     "Ollama",
			SuggestedID:     "ollama",
			APIType:         "openai-compatible",
			DefaultEndpoint: "http://127.0.0.1:11434/v1",
			EnvVar:          "",
			Discovery:       "ollama",
			LockedAPIType:   true,
			Models: []model.ModelSpec{
				{ModelID: "qwen3:8b", Name: "Qwen3 8B", ContextWindow: 32768, MaxOutput: 8192},
			},
		},
		{
			PresetID:        "demo",
			GroupLabel:      "离线",
			DisplayName:     "Demo",
			SuggestedID:     "demo",
			APIType:         "demo",
			DefaultEndpoint: "",
			EnvVar:          "",
			LockedAPIType:   true,
			Models: []model.ModelSpec{
				{ModelID: "offline", Name: "Offline Demo", ContextWindow: 65536, MaxOutput: 8192},
			},
		},
		{
			PresetID:        "custom",
			GroupLabel:      "自定义",
			DisplayName:     "自定义服务商",
			SuggestedID:     "",
			APIType:         "openai-compatible",
			DefaultEndpoint: "",
			EnvVar:          "",
			LockedAPIType:   false,
			Models:          []model.ModelSpec{},
		},
	}
	out := make([]model.ProviderPreset, len(src))
	copy(out, src)
	for i := range out {
		out[i].Models = cloneModels(src[i].Models)
		if out[i].Models == nil {
			out[i].Models = []model.ModelSpec{}
		}
	}
	return out
}

func (c *Catalog) buildBindings(providers []storedProvider) (map[bindingKey]bindingEntry, map[string]*providerLease) {
	out := make(map[bindingKey]bindingEntry)
	leases := map[string]*providerLease{}
	inYAML := make(map[string]bool, len(providers))
	for _, p := range providers {
		inYAML[p.ID] = true
		expected := make([]model.TargetDescriptor, len(p.Models))
		for i, m := range p.Models {
			expected[i] = expectedTarget(p, m.ModelID, p.TargetGeneration)
		}
		if borrowed, ok := c.cfg.Borrowed[p.ID]; ok {
			if borrowed.Provider == nil {
				continue
			}
			for _, et := range expected {
				if len(borrowed.Targets) == 0 {
					out[bindingKey{p.ID, et.Model}] = bindingEntry{provider: borrowed.Provider, desc: et}
					continue
				}
				for _, t := range borrowed.Targets {
					if t.Model != et.Model {
						continue
					}
					if t.Provider != "" && t.Provider != p.ID {
						continue
					}
					if t.Protocol != "" && t.Protocol != et.Protocol {
						continue
					}
					if t.CredentialSource != "" && t.CredentialSource != et.CredentialSource {
						continue
					}
					if p.APIType != "demo" && t.Endpoint != "" && model.NormalizeEndpoint(t.Endpoint) != et.Endpoint {
						continue
					}
					if p.APIType == "demo" && t.Endpoint != "" && model.NormalizeEndpoint(t.Endpoint) != "" {
						continue
					}
					if t.Generation != "" && t.Generation != et.Generation {
						continue
					}
					out[bindingKey{p.ID, et.Model}] = bindingEntry{provider: borrowed.Provider, desc: et}
					break
				}
			}
			continue
		}
		f, ok := c.factories[p.APIType]
		if !ok || f.New == nil || len(expected) == 0 {
			continue
		}
		inputTargets := append([]model.TargetDescriptor(nil), expected...)
		b, err := f.New(context.Background(), p.spec(), inputTargets, c.cfg.Auth)
		if err != nil || b.Provider == nil {
			discardProvider(b.Provider)
			continue
		}
		lease := newProviderLease(b.Provider)
		provWrap := &leaseProvider{lease: lease}
		used := false
		for i, et := range expected {
			var rt model.TargetDescriptor
			found := false
			for _, cand := range b.Targets {
				if cand.Model == et.Model {
					rt, found = cand, true
					break
				}
			}
			if !found && len(b.Targets) == len(expected) && b.Targets[i].Model == "" {
				rt, found = b.Targets[i], true
			}
			if !found {
				continue
			}
			if rt.Provider != "" && rt.Provider != et.Provider {
				continue
			}
			if rt.Protocol != "" && rt.Protocol != et.Protocol {
				continue
			}
			if rt.CredentialSource != "" && rt.CredentialSource != et.CredentialSource {
				continue
			}
			if rt.Endpoint != "" && model.NormalizeEndpoint(rt.Endpoint) != et.Endpoint {
				continue
			}
			if rt.Generation != "" && rt.Generation != et.Generation {
				continue
			}
			out[bindingKey{p.ID, et.Model}] = bindingEntry{provider: provWrap, desc: et}
			used = true
		}
		if used {
			leases[p.ID] = lease
		} else {
			lease.retire()
		}
	}
	// Borrowed bindings for providerIDs not present in models.yml.
	for pid, b := range c.cfg.Borrowed {
		if inYAML[pid] || b.Provider == nil {
			continue
		}
		for _, t := range b.Targets {
			desc := t
			if desc.Provider == "" {
				desc.Provider = pid
			}
			desc.Endpoint = model.NormalizeEndpoint(desc.Endpoint)
			if desc.CredentialSource == "" {
				desc.CredentialSource = "none"
			}
			if desc.Generation == "" {
				sum := sha256.Sum256([]byte(desc.Provider + "\x00" + desc.Model + "\x00" + desc.Protocol + "\x00" + desc.Endpoint))
				desc.Generation = "borrowed-" + hex.EncodeToString(sum[:6])
			}
			if desc.Model == "" {
				continue
			}
			out[bindingKey{pid, desc.Model}] = bindingEntry{provider: b.Provider, desc: desc}
		}
	}
	return out, leases
}

// IsCatalogProvider reports whether providerID is an entry in models.yml.
func (c *Catalog) IsCatalogProvider(providerID string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, p := range c.providers {
		if p.ID == providerID {
			return true
		}
	}
	return false
}

// ModelLimits returns (contextWindow, maxOutput) for a catalog model, or (0, 0).
func (c *Catalog) ModelLimits(providerID, modelID string) (int, int) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, p := range c.providers {
		if p.ID == providerID {
			for _, m := range effectiveModels(p, c.cache) {
				if m.ModelID == modelID {
					return m.ContextWindow, m.MaxOutput
				}
			}
			return 0, 0
		}
	}
	return 0, 0
}

// DefaultModelRef returns the current global default model selection from models.yml.
func (c *Catalog) DefaultModelRef() model.ModelRef {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.defaultModel
}

func (c *Catalog) ResolveBinding(providerID, modelID string) (model.ProviderBinding, model.TargetDescriptor, bool) {
	if providerID == "" || modelID == "" {
		return model.ProviderBinding{}, model.TargetDescriptor{}, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, p := range c.providers {
		if p.ID == providerID {
			if !p.Enabled {
				return model.ProviderBinding{}, model.TargetDescriptor{}, false
			}
			break
		}
	}
	e, ok := c.bindings[bindingKey{providerID, modelID}]
	if !ok {
		return model.ProviderBinding{}, model.TargetDescriptor{}, false
	}
	return model.ProviderBinding{Provider: e.provider, Targets: []model.TargetDescriptor{e.desc}}, e.desc, true
}
