package catalog

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/sdk/model"
)

func loadErrPosition(rawYAML, key string) (int, int) {
	lines := strings.Split(rawYAML, "\n")
	for ln, text := range lines {
		if idx := strings.Index(text, key+":"); idx >= 0 {
			return ln + 1, idx + 1
		}
	}
	return 0, 0
}

func TestLoadRejectsInvalidProviderAndModelSemantics(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		key  string
	}{
		{
			name: "provider id slash",
			yaml: "version: 1\nproviders:\n  - id: bad/id\n    name: X\n    api_type: demo\n",
			key:  "id",
		},
		{
			name: "provider empty name",
			yaml: "version: 1\nproviders:\n  - id: p1\n    name: \"\"\n    api_type: demo\n",
			key:  "name",
		},
		{
			name: "provider empty api type",
			yaml: "version: 1\nproviders:\n  - id: p1\n    name: X\n    api_type: \"\"\n",
			key:  "api_type",
		},
		{
			name: "provider bad endpoint",
			yaml: "version: 1\nproviders:\n  - id: p1\n    name: X\n    api_type: openai-compatible\n    endpoint: ftp://x\n",
			key:  "endpoint",
		},
		{
			name: "provider bad env var",
			yaml: "version: 1\nproviders:\n  - id: p1\n    name: X\n    api_type: openai-compatible\n    endpoint: https://x.example/v1\n    env_var: 1BAD\n",
			key:  "env_var",
		},
		{
			name: "demo endpoint",
			yaml: "version: 1\nproviders:\n  - id: p1\n    name: X\n    api_type: demo\n    endpoint: https://x.example\n",
			key:  "endpoint",
		},
		{
			name: "demo env var",
			yaml: "version: 1\nproviders:\n  - id: p1\n    name: X\n    api_type: demo\n    env_var: KEY\n",
			key:  "env_var",
		},
		{
			name: "model id whitespace",
			yaml: "version: 1\nproviders:\n  - id: p1\n    name: X\n    api_type: demo\n    models:\n      - model_id: \" m \"\n        context_window: 10\n        max_output: 5\n",
			key:  "model_id",
		},
		{
			name: "model zero context",
			yaml: "version: 1\nproviders:\n  - id: p1\n    name: X\n    api_type: demo\n    models:\n      - model_id: m\n        context_window: 0\n        max_output: 1\n",
			key:  "context_window",
		},
		{
			name: "model zero output",
			yaml: "version: 1\nproviders:\n  - id: p1\n    name: X\n    api_type: demo\n    models:\n      - model_id: m\n        context_window: 10\n        max_output: 0\n",
			key:  "max_output",
		},
		{
			name: "model output exceeds context",
			yaml: "version: 1\nproviders:\n  - id: p1\n    name: X\n    api_type: demo\n    models:\n      - model_id: m\n        context_window: 10\n        max_output: 11\n",
			key:  "max_output",
		},
		{
			name: "model missing context",
			yaml: "version: 1\nproviders:\n  - id: p1\n    name: X\n    api_type: demo\n    models:\n      - model_id: m\n        max_output: 5\n",
			key:  "model_id",
		},
		{
			name: "model missing output",
			yaml: "version: 1\nproviders:\n  - id: p1\n    name: X\n    api_type: demo\n    models:\n      - model_id: m\n        context_window: 10\n",
			key:  "model_id",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "models.yml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			c, err := New(Config{Path: path, Protocols: testProtocols()})
			if err != nil {
				t.Fatal(err)
			}
			v, err := c.View(context.Background())
			if err != nil || v.LoadError == nil || len(v.Providers) != 0 {
				t.Fatalf("want semantic LoadError, got view=%+v err=%v", v, err)
			}
			wantLine, wantCol := loadErrPosition(tc.yaml, tc.key)
			if v.LoadError.Line != wantLine || v.LoadError.Column != wantCol {
				t.Fatalf("LoadError position = %d/%d, want %d/%d (%+v)", v.LoadError.Line, v.LoadError.Column, wantLine, wantCol, v.LoadError)
			}
			if v.LoadError.Message == "" {
				t.Fatal("LoadError.Message must be non-empty")
			}
			if _, err := c.SaveProvider(context.Background(), model.ProviderSpec{Name: "A", APIType: "demo"}, v.Revision); !errors.Is(err, model.ErrCatalogCorrupt) {
				t.Fatalf("write on semantic LoadError = %v, want ErrCatalogCorrupt", err)
			}
		})
	}
}

func TestReloadReadErrorReturnsLoadErrorAndKeepsLastGoodRouting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.yml")
	c, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pid, _ := mustSaveProvider(t, c, model.ProviderSpec{ID: "p1", Name: "P1", APIType: "demo"})
	_ = mustSaveModel(t, c, pid, model.ModelSpec{ModelID: "m1", ContextWindow: 100, MaxOutput: 10})
	v, _ := c.View(ctx)
	before := v.Revision
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	rv, rerr := c.Reload(ctx)
	if rerr != nil {
		t.Fatalf("Reload read failure must return nil error, got %v", rerr)
	}
	if rv.LoadError == nil || len(rv.Providers) != 0 || rv.Revision != before+1 {
		t.Fatalf("Reload read failure view = %+v", rv)
	}
	if _, _, ok := c.ResolveBinding(pid, "m1"); !ok {
		t.Fatal("last good routing must remain resolvable during read failure")
	}
	if _, err := c.SaveProvider(ctx, model.ProviderSpec{ID: "x", Name: "X", APIType: "demo"}, rv.Revision); !errors.Is(err, model.ErrCatalogCorrupt) {
		t.Fatalf("write during read failure = %v, want ErrCatalogCorrupt", err)
	}
	_ = os.Remove(path)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	fv, rerr := c.Reload(ctx)
	if rerr != nil || fv.LoadError != nil || len(fv.Providers) != 1 || fv.Revision != before+2 {
		t.Fatalf("Reload recovery = %+v err=%v", fv, rerr)
	}
}

type countingFactoryProvider struct {
	fakeProvider
	closes atomic.Int32
	onNew  func()
}

func (p *countingFactoryProvider) Close(context.Context) error {
	p.closes.Add(1)
	return nil
}

func TestReloadUnchangedPreservesGenerationAndInstances(t *testing.T) {
	yaml := "version: 1\nproviders:\n  - id: p1\n    name: P1\n    api_type: openai-compatible\n    endpoint: https://ep.example/v1\n    enabled: true\n    models:\n      - model_id: m1\n        context_window: 100\n        max_output: 10\n"
	path := filepath.Join(t.TempDir(), "models.yml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	var news atomic.Int32
	var mu sync.Mutex
	var created []*countingFactoryProvider
	pf := model.ProtocolFactory{
		Info: model.ProtocolInfo{APIType: "openai-compatible"},
		New: func(_ context.Context, _ model.ProviderSpec, targets []model.TargetDescriptor, _ model.AuthResolver) (model.ProviderBinding, error) {
			news.Add(1)
			p := &countingFactoryProvider{}
			mu.Lock()
			created = append(created, p)
			mu.Unlock()
			return model.ProviderBinding{Provider: p, Targets: append([]model.TargetDescriptor(nil), targets...)}, nil
		},
	}
	c, err := New(Config{Path: path, Protocols: []model.ProtocolFactory{pf}})
	if err != nil {
		t.Fatal(err)
	}
	if news.Load() != 1 {
		t.Fatalf("initial factory calls = %d, want 1", news.Load())
	}
	v1, _ := c.View(context.Background())
	tid1 := v1.Providers[0].Models[0].TargetID
	rev1 := v1.Revision
	rv, err := c.Reload(context.Background())
	if err != nil || rv.LoadError != nil {
		t.Fatalf("Reload unchanged failed: %+v err=%v", rv, err)
	}
	if rv.Revision != rev1+1 || news.Load() != 1 {
		t.Fatalf("unchanged Reload must not rebuild bindings: rev=%d news=%d", rv.Revision, news.Load())
	}
	if rv.Providers[0].Models[0].TargetID != tid1 {
		t.Fatalf("unchanged Reload changed TargetID: %q -> %q", tid1, rv.Providers[0].Models[0].TargetID)
	}

	changed := strings.Replace(yaml, "max_output: 10", "max_output: 20", 1)
	if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	rv2, err := c.Reload(context.Background())
	if err != nil || rv2.LoadError != nil {
		t.Fatalf("Reload changed failed: %+v err=%v", rv2, err)
	}
	if news.Load() != 2 {
		t.Fatalf("changed Reload factory calls = %d, want 2", news.Load())
	}
	mu.Lock()
	first := created[0]
	mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for first.closes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if first.closes.Load() != 1 {
		t.Fatalf("retired provider Close calls = %d, want 1", first.closes.Load())
	}
}

func TestFactoryConstructedOutsideCatalogLock(t *testing.T) {
	var cat *Catalog
	var lockErr atomic.Value
	var news atomic.Int32
	pf := model.ProtocolFactory{
		Info: model.ProtocolInfo{APIType: "openai-compatible"},
		New: func(_ context.Context, _ model.ProviderSpec, targets []model.TargetDescriptor, _ model.AuthResolver) (model.ProviderBinding, error) {
			news.Add(1)
			if cat != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				err := cat.WithLock(ctx, func() error { return nil })
				cancel()
				if err != nil {
					lockErr.Store(err)
				}
			}
			return model.ProviderBinding{Provider: &fakeProvider{}, Targets: append([]model.TargetDescriptor(nil), targets...)}, nil
		},
	}
	path := filepath.Join(t.TempDir(), "models.yml")
	var err error
	cat, err = New(Config{Path: path, Protocols: []model.ProtocolFactory{pf}})
	if err != nil {
		t.Fatal(err)
	}
	rev, err := cat.SaveProvider(context.Background(), model.ProviderSpec{ID: "p1", Name: "P1", APIType: "openai-compatible", Endpoint: "https://ep.example/v1"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cat.SaveModel(context.Background(), "p1", model.ModelSpec{ModelID: "m1", ContextWindow: 100, MaxOutput: 10}, rev); err != nil {
		t.Fatal(err)
	}
	if err := lockErr.Load(); err != nil {
		t.Fatalf("factory ran while catalog file lock was held: %v", err)
	}
	if news.Load() != 1 {
		t.Fatalf("factory calls = %d, want 1", news.Load())
	}
}

type managedCloseProvider struct {
	fakeProvider
	closed chan struct{}
	once   sync.Once
}

func (p *managedCloseProvider) Close(context.Context) error {
	p.once.Do(func() { close(p.closed) })
	return nil
}

func TestRejectedFactoryProvidersAreClosed(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		new  func(mp *managedCloseProvider) model.ProtocolFactory
	}{
		{
			name: "factory error with provider",
			new: func(mp *managedCloseProvider) model.ProtocolFactory {
				return model.ProtocolFactory{
					Info: model.ProtocolInfo{APIType: "openai-compatible"},
					New: func(_ context.Context, _ model.ProviderSpec, _ []model.TargetDescriptor, _ model.AuthResolver) (model.ProviderBinding, error) {
						return model.ProviderBinding{Provider: mp}, errors.New("boom")
					},
				}
			},
		},
		{
			name: "all targets rejected",
			new: func(mp *managedCloseProvider) model.ProtocolFactory {
				return model.ProtocolFactory{
					Info: model.ProtocolInfo{APIType: "openai-compatible"},
					New: func(_ context.Context, _ model.ProviderSpec, targets []model.TargetDescriptor, _ model.AuthResolver) (model.ProviderBinding, error) {
						bad := append([]model.TargetDescriptor(nil), targets...)
						for i := range bad {
							bad[i].Generation = "wrong-generation"
						}
						return model.ProviderBinding{Provider: mp, Targets: bad}, nil
					},
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mp := &managedCloseProvider{closed: make(chan struct{})}
			path := filepath.Join(t.TempDir(), "models.yml")
			c, err := New(Config{Path: path, Protocols: []model.ProtocolFactory{tc.new(mp)}})
			if err != nil {
				t.Fatal(err)
			}
			rev, err := c.SaveProvider(ctx, model.ProviderSpec{ID: "p1", Name: "P1", APIType: "openai-compatible", Endpoint: "https://ep.example/v1"}, 1)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.SaveModel(ctx, "p1", model.ModelSpec{ModelID: "m1", ContextWindow: 100, MaxOutput: 10}, rev); err != nil {
				t.Fatal(err)
			}
			select {
			case <-mp.closed:
			case <-time.After(2 * time.Second):
				t.Fatal("rejected factory provider was not closed")
			}
		})
	}
}

func TestRemoveConflictsAfterExternalEditWithoutReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.yml")
	c, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pid, _ := mustSaveProvider(t, c, model.ProviderSpec{ID: "p1", Name: "P1", APIType: "demo"})
	_ = mustSaveModel(t, c, pid, model.ModelSpec{ModelID: "m1", ContextWindow: 100, MaxOutput: 10})
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	external := append([]byte(raw), []byte("\n# external edit\n")...)
	if err := os.WriteFile(path, external, 0o600); err != nil {
		t.Fatal(err)
	}
	imp, err := c.Impact(ctx, model.ModelRef{Provider: pid})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.RemoveProvider(ctx, pid, imp.Token); !errors.Is(err, model.ErrCatalogConflict) {
		t.Fatalf("RemoveProvider after external edit = %v, want ErrCatalogConflict", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(external) {
		t.Fatal("RemoveProvider overwrote externally edited models.yml")
	}
}

func waitForProviderCloses(t *testing.T, p *countingFactoryProvider, want int32) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for p.closes.Load() != want && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := p.closes.Load(); got != want {
		t.Fatalf("provider Close calls = %d, want %d", got, want)
	}
}

func TestCloseOwnedWaitsForBorrowAndClosesOnce(t *testing.T) {
	const yaml = "version: 1\nproviders:\n  - id: p1\n    name: P1\n    api_type: openai-compatible\n    endpoint: https://ep.example/v1\n    enabled: true\n    models:\n      - model_id: m1\n        context_window: 100\n        max_output: 10\n"
	path := filepath.Join(t.TempDir(), "models.yml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	owned := &countingFactoryProvider{}
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	owned.fn = func(ctx context.Context, _ model.Request) (model.Final, error) {
		startOnce.Do(func() { close(started) })
		select {
		case <-release:
			return model.Final{Stop: model.StopEnd, Attempts: 1}, nil
		case <-ctx.Done():
			return model.Final{}, ctx.Err()
		}
	}
	borrowed := &countingFactoryProvider{}
	pf := model.ProtocolFactory{
		Info: model.ProtocolInfo{APIType: "openai-compatible"},
		New: func(_ context.Context, _ model.ProviderSpec, targets []model.TargetDescriptor, _ model.AuthResolver) (model.ProviderBinding, error) {
			return model.ProviderBinding{Provider: owned, Targets: append([]model.TargetDescriptor(nil), targets...)}, nil
		},
	}
	cat, err := New(Config{
		Path:      path,
		Protocols: []model.ProtocolFactory{pf},
		Borrowed: map[string]model.ProviderBinding{
			"borrowed": {Provider: borrowed, Targets: []model.TargetDescriptor{{Provider: "borrowed", Model: "bm"}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	binding, _, ok := cat.ResolveBinding("p1", "m1")
	if !ok || binding.Provider == nil {
		t.Fatal("owned factory binding not resolvable")
	}
	if _, _, ok := cat.ResolveBinding("borrowed", "bm"); !ok {
		t.Fatal("borrowed binding not resolvable")
	}
	genErr := make(chan error, 1)
	go func() {
		_, err := binding.Provider.Generate(context.Background(), model.Request{}, nil)
		genErr <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("Generate did not start")
	}

	shortCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	err = cat.CloseOwned(shortCtx)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CloseOwned while Generate in flight = %v, want context.DeadlineExceeded", err)
	}
	if owned.closes.Load() != 0 {
		t.Fatalf("ManagedProvider closed while Generate still in flight: %d", owned.closes.Load())
	}

	close(release)
	select {
	case err := <-genErr:
		if err != nil {
			t.Fatalf("in-flight Generate failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight Generate did not return")
	}
	waitForProviderCloses(t, owned, 1)
	if err := cat.CloseOwned(context.Background()); err != nil {
		t.Fatalf("second CloseOwned: %v", err)
	}
	if owned.closes.Load() != 1 {
		t.Fatalf("ManagedProvider Close called %d times, want 1", owned.closes.Load())
	}
	if borrowed.closes.Load() != 0 {
		t.Fatalf("borrowed provider was closed by CloseOwned: %d", borrowed.closes.Load())
	}
	if _, err := binding.Provider.Generate(context.Background(), model.Request{}, nil); err == nil {
		t.Fatal("retired proxy keeps serving Generate after CloseOwned")
	}
	if owned.closes.Load() != 1 {
		t.Fatalf("failed post-CloseOwned Generate re-closed provider: %d", owned.closes.Load())
	}
}

func TestFactoryCandidateDiscardedOnCommitConflict(t *testing.T) {
	const yaml = "version: 1\nproviders:\n  - id: p1\n    name: P1\n    api_type: openai-compatible\n    endpoint: https://ep.example/v1\n    enabled: true\n    models:\n      - model_id: m1\n        context_window: 100\n        max_output: 10\n"
	path := filepath.Join(t.TempDir(), "models.yml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	var mu sync.Mutex
	var created []*countingFactoryProvider
	pf := model.ProtocolFactory{
		Info: model.ProtocolInfo{APIType: "openai-compatible"},
		New: func(_ context.Context, _ model.ProviderSpec, targets []model.TargetDescriptor, _ model.AuthResolver) (model.ProviderBinding, error) {
			n := calls.Add(1)
			p := &countingFactoryProvider{}
			mu.Lock()
			created = append(created, p)
			mu.Unlock()
			if n == 2 {
				// Simulate an external editor racing outside the factory call; the
				// candidate built in Phase 2 must be rejected and released.
				raw, err := os.ReadFile(path)
				if err != nil {
					return model.ProviderBinding{}, err
				}
				if err := os.WriteFile(path, append(raw, []byte("\n# external edit during factory\n")...), 0o600); err != nil {
					return model.ProviderBinding{}, err
				}
			}
			return model.ProviderBinding{Provider: p, Targets: append([]model.TargetDescriptor(nil), targets...)}, nil
		},
	}
	cat, err := New(Config{Path: path, Protocols: []model.ProtocolFactory{pf}})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("initial factory calls = %d, want 1", calls.Load())
	}
	ctx := context.Background()
	v, err := cat.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = cat.SaveProvider(ctx, model.ProviderSpec{ID: "p1", Name: "P1", APIType: "openai-compatible", Endpoint: "https://ep2.example/v1"}, v.Revision)
	if !errors.Is(err, model.ErrCatalogConflict) {
		t.Fatalf("SaveProvider after concurrent external edit = %v, want ErrCatalogConflict", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("factory calls = %d, want 2", calls.Load())
	}
	mu.Lock()
	if len(created) != 2 {
		mu.Unlock()
		t.Fatalf("created providers = %d, want 2", len(created))
	}
	first, second := created[0], created[1]
	mu.Unlock()
	waitForProviderCloses(t, second, 1)
	rawAfter, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawAfter), "# external edit during factory") {
		t.Fatal("conflict overwrote externally edited models.yml")
	}
	if _, _, ok := cat.ResolveBinding("p1", "m1"); !ok {
		t.Fatal("conflict retired the previously published binding")
	}
	if err := cat.CloseOwned(ctx); err != nil {
		t.Fatalf("CloseOwned after conflict: %v", err)
	}
	waitForProviderCloses(t, first, 1)
	if err := cat.CloseOwned(ctx); err != nil {
		t.Fatalf("repeat CloseOwned: %v", err)
	}
	if first.closes.Load() != 1 || second.closes.Load() != 1 {
		t.Fatalf("Close calls first=%d second=%d, want 1 each", first.closes.Load(), second.closes.Load())
	}
}
