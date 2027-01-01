// Package sdk assembles the headless gax runtime.
package sdk

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"net/http"
	"sort"

	"github.com/amu/gax/internal/agent"
	catalogpkg "github.com/amu/gax/internal/catalog"
	"github.com/amu/gax/internal/coding"
	"github.com/amu/gax/internal/gate"
	"github.com/amu/gax/internal/providers"
	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/sdk/auth"
	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

type runtime struct {
	mu        sync.Mutex
	sessions  map[*coding.Session]message.SessionID // keyed by exact handle
	opening   sync.WaitGroup
	closing   bool
	done      chan struct{}
	err       error
	cfg       coding.Config
	fileMode  bool
	catalog   model.Catalog
	modelsCat *catalogpkg.Catalog
	authStore *auth.SQLiteStore
}

func New(ctx context.Context, o Options) (Runtime, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if o.MaxTurnsPerRun < 0 || o.MaxGeneratesPerRun < 0 || o.MaxTokensPerRun < 0 || o.MaxModelRequestsPerRuntime < 0 || o.MaxToolConcurrencyPerSession < 0 || o.MaxToolConcurrencyRuntime < 0 || o.MaxNoProgress < 0 {
		return nil, session.ErrUnsupported
	}
	providerMap := make(map[string]model.Provider)
	extraModels := make([]session.ModelSelection, 0)
	for key, binding := range o.Providers {
		// Protocol reserved key demo is never replaceable; borrowed bindings only.
		if key == "" || key == "demo" || strings.Contains(key, "/") || binding.Provider == nil {
			return nil, session.ErrUnsupported
		}
		providerMap[key] = binding.Provider
		for _, t := range binding.Targets {
			if t.Model != "" {
				extraModels = append(extraModels, session.ModelSelection{Provider: key, Model: t.Model, TargetID: key + "/" + t.Model})
			}
		}
	}
	seenCmd := map[string]bool{}
	for _, cmd := range o.Commands {
		if cmd.Name == "" || cmd.Run == nil || strings.TrimSpace(cmd.Name) != cmd.Name || strings.Contains(cmd.Name, "/") || strings.ContainsAny(cmd.Name, " \t\n") {
			return nil, session.ErrConflict
		}
		if seenCmd[cmd.Name] {
			return nil, session.ErrConflict
		}
		seenCmd[cmd.Name] = true
	}
	if !o.OfflineDemo {
		if err := validateToolRegistrations(o.Tools); err != nil {
			return nil, err
		}
	}
	if o.OfflineDemo {
		if o.DataDir != "" || o.ModelsFile != "" || o.Store != nil || o.Meta != nil || o.Blobs != nil || o.Auth != nil || len(o.Providers) != 0 || len(o.Protocols) != 0 || o.Tools != nil ||
			len(o.Commands) != 0 || len(o.SkillSources) != 0 || len(o.Hooks.BeforeRequest) != 0 || len(o.Hooks.AfterTool) != 0 || len(o.Hooks.OnEvent) != 0 || o.Hooks.StrictBeforeRequest {
			return nil, session.ErrUnsupported
		}
	}
	reservedAPI := map[string]bool{"anthropic": true, "openai-compatible": true, "openai-responses": true, "gemini": true, "demo": true}
	extraProtos := make([]model.ProtocolFactory, 0, len(o.Protocols))
	seenCustomAPI := map[string]bool{}
	for _, pf := range o.Protocols {
		api := pf.Info.APIType
		if api == "" || pf.New == nil {
			return nil, session.ErrUnsupported
		}
		if reservedAPI[api] || seenCustomAPI[api] {
			return nil, session.ErrConflict
		}
		seenCustomAPI[api] = true
		extraProtos = append(extraProtos, pf)
	}
	sort.Slice(extraProtos, func(i, j int) bool { return extraProtos[i].Info.APIType < extraProtos[j].Info.APIType })
	now := time.Now
	if o.Clock != nil {
		now = o.Clock.Now
	}
	newID := func(kind string) string { return kind + "-" + rand.Text() }
	if o.IDs != nil {
		var mu sync.Mutex
		newID = func(kind string) string { mu.Lock(); defer mu.Unlock(); return o.IDs.NewID(kind) }
	}
	loop := agent.Loop{Provider: providers.Demo{}, Slots: make(chan struct{}, cmp.Or(o.MaxModelRequestsPerRuntime, 32)), MaxTurns: cmp.Or(o.MaxTurnsPerRun, 64), MaxGenerates: cmp.Or(o.MaxGeneratesPerRun, 128), MaxTokens: cmp.Or(o.MaxTokensPerRun, 1_000_000)}
	var newTimer func(time.Duration) <-chan time.Time
	if o.Clock != nil {
		newTimer = func(d time.Duration) <-chan time.Time { return o.Clock.NewTimer(d).C() }
	}
	demoModel := session.ModelSelection{Provider: "demo", Model: "offline", TargetID: "demo/offline"}

	var storePort journal.Store
	var metaPort journal.MetaStore
	var blobPort journal.BlobStore
	var dataDir string
	if o.OfflineDemo {
		mem := journal.NewMemory()
		storePort, metaPort, blobPort = mem, mem, mem
	} else {
		dataDir = o.DataDir
		if dataDir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			dataDir = filepath.Join(home, ".gax")
		}
		if o.Store == nil && (o.Meta != nil || o.Blobs != nil) {
			return nil, session.ErrUnsupported
		}
		if o.Store != nil {
			if o.Meta == nil || o.Blobs == nil {
				return nil, session.ErrUnsupported
			}
			storePort, metaPort, blobPort = o.Store, o.Meta, o.Blobs
		} else {
			fs, err := store.New(dataDir)
			if err != nil {
				return nil, err
			}
			storePort, metaPort, blobPort = fs, fs, fs
		}
	}
	r := &runtime{sessions: make(map[*coding.Session]message.SessionID), done: make(chan struct{}), fileMode: !o.OfflineDemo}
	isClosed := func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.closing
	}
	if o.OfflineDemo {
		r.catalog = newOfflineCatalog(isClosed)
	} else {
		authResolver := o.Auth
		var authStore *auth.SQLiteStore
		if authResolver == nil {
			st, err := auth.OpenSQLiteStore(dataDir)
			if err != nil {
				return nil, err
			}
			authStore = st
			authResolver = auth.New(auth.Options{Store: st})
		}
		sharedHTTP := &http.Client{}
		protos := []model.ProtocolFactory{
			providers.AnthropicFactory(sharedHTTP),
			providers.OpenAICompatibleFactory(sharedHTTP),
			providers.OpenAIResponsesFactory(sharedHTTP),
			providers.GeminiFactory(sharedHTTP),
			providers.DemoFactory(),
		}
		protos = append(protos, extraProtos...)
		modelsPath := o.ModelsFile
		if modelsPath == "" {
			modelsPath = filepath.Join(dataDir, "models.yml")
		}
		borrowed := o.Providers
		if borrowed == nil {
			borrowed = map[string]model.ProviderBinding{}
		}
		cat, err := catalogpkg.New(catalogpkg.Config{
			Path: modelsPath, Now: now, HTTPClient: sharedHTTP,
			Meta: metaPort, Borrowed: borrowed, Protocols: protos, Auth: authResolver,
			ModelSlots: loop.Slots, IsClosed: isClosed,
			OpenSelections: func() []catalogpkg.OpenSelection {
				r.mu.Lock()
				hs := make([]*coding.Session, 0, len(r.sessions))
				for s := range r.sessions {
					if !s.Disposed() {
						hs = append(hs, s)
					}
				}
				r.mu.Unlock()
				out := make([]catalogpkg.OpenSelection, 0, len(hs))
				for _, s := range hs {
					sid, mp, mm := s.CurrentSessionModel()
					out = append(out, catalogpkg.OpenSelection{SessionID: string(sid), Provider: mp, Model: mm})
				}
				return out
			},
		})
		if err != nil {
			if authStore != nil {
				_ = authStore.Close()
			}
			return nil, err
		}
		// Catalog-managed providers must route only through the validated
		// binding. A borrowed instance whose descriptor mismatches the catalog
		// must not be used as a fallback route.
		for pid := range providerMap {
			if cat.IsCatalogProvider(pid) {
				delete(providerMap, pid)
			}
		}
		r.modelsCat = cat
		r.catalog = cat
		r.authStore = authStore
		metaPort = &catalogLockedMeta{MetaStore: metaPort, lock: cat.WithLock}
	}
	models := append([]session.ModelSelection{demoModel}, extraModels...)
	globalConfig := ""
	if !o.OfflineDemo {
		globalConfig = filepath.Join(dataDir, "config.yml")
	}
	r.cfg = coding.Config{
		Now: now, NewTimer: newTimer, NewID: newID,
		Store: storePort, Meta: metaPort, Blobs: blobPort,
		Tools: o.Tools, Runs: make(chan struct{}, 16), Loop: loop,
		Models: models, DefaultModel: demoModel,
		ApprovalFloor: session.ApprovalYolo, MaxNoProgress: cmp.Or(o.MaxNoProgress, 3), Offline: o.OfflineDemo,
		GlobalConfig: globalConfig,
		Providers:    providerMap, Gate: gate.New(),
		MaxToolConcurrencyPerSession: o.MaxToolConcurrencyPerSession,
		ToolRuntimeSlots:             make(chan struct{}, max(1, cmp.Or(o.MaxToolConcurrencyRuntime, 32))),
		OnOpen:                       r.register, OnClose: r.unregister,
		EnableBuiltins: !o.OfflineDemo,
		Commands:       append([]extension.Command(nil), o.Commands...),
		SkillSources:   append([]extension.SkillSource(nil), o.SkillSources...),
		Hooks:          o.Hooks,
		HookSlots:      make(chan struct{}, 8),
	}
	r.cfg.Jobs = newSharedJobsManager(r)
	if r.modelsCat != nil {
		cat := r.modelsCat
		r.cfg.ResolveModel = func(p, m string) (model.Provider, model.TargetDescriptor, bool, bool) {
			if b, desc, ok := cat.ResolveBinding(p, m); ok && b.Provider != nil {
				return b.Provider, desc, cat.IsCatalogProvider(p), true
			}
			return nil, model.TargetDescriptor{}, false, false
		}
		r.cfg.ModelLimits = cat.ModelLimits
		r.cfg.ReloadModels = func(ctx context.Context) error {
			_, err := cat.Reload(ctx)
			return err
		}
	}
	return r, nil
}

func (r *runtime) register(s *coding.Session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions == nil {
		r.sessions = make(map[*coding.Session]message.SessionID)
	}
	r.sessions[s] = s.ID()
}

func (r *runtime) unregister(s *coding.Session) {
	r.mu.Lock()
	delete(r.sessions, s)
	r.mu.Unlock()
}

func (r *runtime) openHandles(id message.SessionID) []*coding.Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*coding.Session
	for s, sid := range r.sessions {
		if sid == id && !s.Disposed() {
			out = append(out, s)
		}
	}
	return out
}

func (r *runtime) Open(ctx context.Context, o OpenOptions) (session.Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	validModel := func(ref string) bool {
		if ref == "" || ref == "demo/offline" {
			return true
		}
		i := strings.IndexByte(ref, '/')
		if i <= 0 {
			return false
		}
		if _, ok := r.cfg.Providers[ref[:i]]; ok {
			return true
		}
		return r.modelsCat != nil && r.modelsCat.IsCatalogProvider(ref[:i])
	}
	if !validModel(o.Model) || !validModel(o.SummaryModel) {
		return nil, session.ErrUnsupported
	}
	if o.ReadOnly && o.Resume == "" {
		return nil, session.ErrConflict
	}
	if !r.cfg.Offline && o.CWD != "" {
		abs, err := filepath.Abs(o.CWD)
		if err != nil {
			return nil, err
		}
		o.CWD = filepath.Clean(abs)
	}
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		return nil, session.ErrClosed
	}
	r.opening.Add(1)
	r.mu.Unlock()
	defer r.opening.Done()
	openCfg := r.cfg
	if openCfg.Offline == false && r.modelsCat != nil && o.Resume == "" {
		if def := r.modelsCat.DefaultModelRef(); def.Provider != "" && def.Model != "" && o.Model == "" {
			if b, desc, ok := r.modelsCat.ResolveBinding(def.Provider, def.Model); ok && b.Provider != nil {
				openCfg.DefaultModel = session.ModelSelection{Provider: def.Provider, Model: def.Model, TargetID: model.ComputeTargetID(desc)}
			}
		}
	}
	s, err := coding.Open(ctx, openCfg, coding.OpenOptions{
		CWD: o.CWD, Interactive: o.Interactive, AllowedTools: o.AllowedTools,
		Model: o.Model, SummaryModel: o.SummaryModel, Resume: o.Resume, ReadOnly: o.ReadOnly,
		ApprovalMode: o.ApprovalMode,
	}, nil)
	if err != nil {
		return nil, err
	}
	r.register(s)
	r.mu.Lock()
	closed := r.closing
	r.mu.Unlock()
	if closed {
		_ = s.Close(context.Background())
		return nil, session.ErrClosed
	}
	return s, nil
}

func (r *runtime) SetDefaultApprovalMode(ctx context.Context, mode session.ApprovalMode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	closing, cfg := r.closing, r.cfg
	r.mu.Unlock()
	if closing {
		return session.ErrClosed
	}
	if cfg.Offline {
		return session.ErrUnsupported
	}
	return coding.SaveGlobalApprovalMode(cfg.GlobalConfig, mode)
}

func (r *runtime) OpenSessions() []session.Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]session.Session, 0, len(r.sessions))
	for s := range r.sessions {
		if !s.Disposed() {
			out = append(out, s)
		}
	}
	return out
}

func (r *runtime) List(ctx context.Context, f SessionFilter) ([]SessionSummary, error) {
	r.mu.Lock()
	closed := r.closing
	r.mu.Unlock()
	if closed {
		return nil, session.ErrClosed
	}
	filter := journal.MetaFilter{IncludeArchived: f.IncludeArchived}
	if f.CWD != "" {
		abs, err := filepath.Abs(f.CWD)
		if err != nil {
			return nil, err
		}
		filter.CWD = filepath.Clean(abs)
	}
	rows, err := r.cfg.Meta.ListMeta(ctx, filter)
	if err != nil {
		return nil, err
	}
	list := make([]SessionSummary, 0, len(rows))
	for _, m := range rows {
		item := SessionSummary{ID: m.Session, CWD: m.CWD, Title: m.Title, EntryCount: m.EntryCount, Archived: m.Archived, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt}
		for _, s := range r.openHandles(m.Session) {
			snap, e := s.Snapshot(ctx)
			if e == nil {
				item.State = snap.State
				break
			}
			if !errors.Is(e, session.ErrClosed) {
				return nil, e
			}
		}
		list = append(list, item)
	}
	return list, nil
}
func (r *runtime) Providers() model.Catalog { return r.catalog }
func (r *runtime) Close(ctx context.Context) error {
	r.mu.Lock()
	if !r.closing {
		r.closing = true
		go r.shutdown()
	}
	r.mu.Unlock()
	select {
	case <-r.done:
		return r.err
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (r *runtime) shutdown() {
	r.opening.Wait()
	r.mu.Lock()
	all := make([]*coding.Session, 0, len(r.sessions))
	for s := range r.sessions {
		all = append(all, s)
	}
	r.mu.Unlock()
	for _, s := range all {
		s.BeginDispose()
	}
	for _, s := range all {
		r.err = errors.Join(r.err, s.Close(context.Background()))
	}
	if r.modelsCat != nil {
		// Close Runtime-owned factory Provider instances once after last borrow
		// returns; borrowed Options.Providers instances are never closed here.
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = r.modelsCat.CloseOwned(cctx)
		cancel()
	}
	if r.authStore != nil {
		r.err = errors.Join(r.err, r.authStore.Close())
	}
	close(r.done)
}
