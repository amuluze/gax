package catalog

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"gopkg.in/yaml.v3"
)

// ---------- test doubles ----------

type fakeProvider struct {
	mu    sync.Mutex
	calls int
	last  model.Request
	fn    func(ctx context.Context, req model.Request) (model.Final, error)
}

func (f *fakeProvider) Generate(ctx context.Context, req model.Request, _ func(model.Delta) error) (model.Final, error) {
	f.mu.Lock()
	f.calls++
	f.last = req
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return model.Final{Stop: model.StopEnd, Attempts: 1}, nil
}

func (f *fakeProvider) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeResolver struct{}

func (fakeResolver) Resolve(context.Context, model.TargetDescriptor) (model.Credential, error) {
	return model.Credential{}, nil
}

func defaultFactories(fp *fakeProvider) []model.ProtocolFactory {
	mk := func(api string) model.ProtocolFactory {
		return model.ProtocolFactory{
			Info: model.ProtocolInfo{APIType: api, DisplayName: api},
			New: func(_ context.Context, _ model.ProviderSpec, targets []model.TargetDescriptor, _ model.AuthResolver) (model.ProviderBinding, error) {
				return model.ProviderBinding{Provider: fp, Targets: append([]model.TargetDescriptor(nil), targets...)}, nil
			},
		}
	}
	return []model.ProtocolFactory{mk("anthropic"), mk("openai-compatible"), mk("demo")}
}

func testProtocols() []model.ProtocolFactory {
	return defaultFactories(&fakeProvider{})
}

// stubMetaStore mimics journal.MetaStore ready filtering and records mutating calls.
type metaEntry struct {
	summary journal.Summary
	ready   bool
}

type stubMetaStore struct {
	mu        sync.Mutex
	entries   []metaEntry
	mutations int
}

func (s *stubMetaStore) ListMeta(_ context.Context, f journal.MetaFilter) ([]journal.Summary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []journal.Summary
	for _, e := range s.entries {
		if !e.ready {
			continue
		}
		if e.summary.Archived && !f.IncludeArchived {
			continue
		}
		out = append(out, e.summary)
	}
	return out, nil
}

func (s *stubMetaStore) LoadManifest(context.Context, message.SessionID) (journal.Manifest, error) {
	return journal.Manifest{}, journal.ErrNotFound
}
func (s *stubMetaStore) SaveManifest(context.Context, uint64, journal.Manifest) (uint64, error) {
	s.mu.Lock()
	s.mutations++
	s.mu.Unlock()
	return 0, errors.New("not supported")
}
func (s *stubMetaStore) ListManifests(context.Context, journal.Lifecycle) ([]journal.Manifest, error) {
	return nil, nil
}
func (s *stubMetaStore) LoadMeta(context.Context, message.SessionID) (journal.Meta, error) {
	return journal.Meta{}, journal.ErrNotFound
}
func (s *stubMetaStore) SaveMeta(context.Context, uint64, journal.Meta) (uint64, error) {
	s.mu.Lock()
	s.mutations++
	s.mu.Unlock()
	return 0, errors.New("not supported")
}
func (s *stubMetaStore) DeleteMeta(context.Context, message.SessionID) error {
	s.mu.Lock()
	s.mutations++
	s.mu.Unlock()
	return errors.New("not supported")
}
func (s *stubMetaStore) mutationCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mutations
}

func findProviderView(t *testing.T, v model.CatalogView, id string) model.CatalogProvider {
	t.Helper()
	for _, p := range v.Providers {
		if p.Spec.ID == id {
			return p
		}
	}
	t.Fatalf("provider %q not found in view %+v", id, v)
	return model.CatalogProvider{}
}

func mustSaveProvider(t *testing.T, c *Catalog, spec model.ProviderSpec) (string, model.CatalogRevision) {
	t.Helper()
	v, err := c.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rev, err := c.SaveProvider(context.Background(), spec, v.Revision)
	if err != nil {
		t.Fatalf("SaveProvider(%+v) failed: %v", spec, err)
	}
	if spec.ID != "" {
		return spec.ID, rev
	}
	nv, _ := c.View(context.Background())
	// Find newly added ID: search diff by known old IDs.
	ids := map[string]bool{}
	for _, p := range v.Providers {
		ids[p.Spec.ID] = true
	}
	for _, p := range nv.Providers {
		if !ids[p.Spec.ID] {
			return p.Spec.ID, rev
		}
	}
	t.Fatalf("new provider ID not found after SaveProvider")
	return "", 0
}

func mustSaveModel(t *testing.T, c *Catalog, pid string, m model.ModelSpec) model.CatalogRevision {
	t.Helper()
	v, _ := c.View(context.Background())
	rev, err := c.SaveModel(context.Background(), pid, m, v.Revision)
	if err != nil {
		t.Fatalf("SaveModel failed: %v", err)
	}
	return rev
}

// ---------- tests ----------

func TestMissingFileAndCRUDLifecycle(t *testing.T) {
	fp := &fakeProvider{}
	path := filepath.Join(t.TempDir(), "nested", "cfg", "models.yml")
	c, err := New(Config{Path: path, Protocols: defaultFactories(fp)})
	if err != nil {
		t.Fatal(err)
	}
	v, err := c.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v.Revision != 1 || v.LoadError != nil || len(v.Providers) != 0 || v.Providers == nil || v.Path != path {
		t.Fatalf("unexpected initial view: %+v", v)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("models.yml must not be auto-created on New/View, stat err=%v", err)
	}

	// Protocols & Presets
	protos := c.Protocols()
	if len(protos) != 3 || protos[0].APIType != "anthropic" || protos[2].APIType != "demo" {
		t.Fatalf("unexpected protocols: %+v", protos)
	}
	presets := c.Presets()
	if len(presets) < 6 {
		t.Fatalf("need >=6 presets, got %d", len(presets))
	}
	byID := map[string]model.ProviderPreset{}
	for _, p := range presets {
		byID[p.PresetID] = p
		for _, m := range p.Models {
			if m.ContextWindow <= 0 || m.MaxOutput <= 0 || m.MaxOutput > m.ContextWindow {
				t.Fatalf("invalid preset model: %+v", m)
			}
		}
	}
	if byID["demo"].APIType != "demo" || byID["demo"].EnvVar != "" || byID["demo"].Models[0].ModelID != "offline" {
		t.Fatalf("bad demo preset: %+v", byID["demo"])
	}
	if byID["ollama"].EnvVar != "" || byID["ollama"].DefaultEndpoint != "http://127.0.0.1:11434/v1" {
		t.Fatalf("bad ollama preset: %+v", byID["ollama"])
	}
	if byID["custom"].GroupLabel != "自定义" || byID["custom"].LockedAPIType {
		t.Fatalf("bad custom preset: %+v", byID["custom"])
	}
	presets[0].Models[0].ModelID = "mutated"
	if c.Presets()[0].Models[0].ModelID == "mutated" {
		t.Fatal("Presets must return deep copy")
	}

	// Create provider: Enabled forced true, APIType/EnvVar validated.
	pid, rev := mustSaveProvider(t, c, model.ProviderSpec{
		Name: "Anthropic", APIType: "anthropic", Endpoint: "https://api.anthropic.com/", EnvVar: "ANTHROPIC_API_KEY", Enabled: false,
	})
	if rev != 2 || pid == "" {
		t.Fatalf("unexpected create result pid=%q rev=%d", pid, rev)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("models.yml mode want 0600, got %v err=%v", st.Mode().Perm(), err)
	}
	dst, err := os.Stat(filepath.Dir(path))
	if err != nil || dst.Mode().Perm() != 0o700 {
		t.Fatalf("parent dir mode want 0700, got %v err=%v", dst.Mode().Perm(), err)
	}
	v, _ = c.View(context.Background())
	pv := findProviderView(t, v, pid)
	if !pv.Spec.Enabled || pv.KeyState != model.KeyMissing {
		t.Fatalf("unexpected provider view: %+v", pv)
	}
	if _, _, ok := c.ResolveBinding(pid, "m"); ok {
		t.Fatal("ResolveBinding with no models should fail")
	}

	// SaveModel validation + upsert + TargetID read-only.
	rev = mustSaveModel(t, c, pid, model.ModelSpec{ModelID: "claude-1", ContextWindow: 200000, MaxOutput: 8192, TargetID: "spoofed"})
	rev = mustSaveModel(t, c, pid, model.ModelSpec{ModelID: "claude-1", ContextWindow: 200000, MaxOutput: 4096, Name: "C1"})
	v, _ = c.View(context.Background())
	pv = findProviderView(t, v, pid)
	if len(pv.Models) != 1 || pv.Models[0].MaxOutput != 4096 || pv.Models[0].Name != "C1" || pv.Models[0].TargetID == "" || pv.Models[0].TargetID == "spoofed" {
		t.Fatalf("upsert failed: %+v", pv.Models)
	}
	for _, bad := range []model.ModelSpec{
		{ModelID: " bad ", ContextWindow: 100, MaxOutput: 10},
		{ModelID: "b\x01d", ContextWindow: 100, MaxOutput: 10},
		{ModelID: "x", ContextWindow: 0, MaxOutput: 10},
		{ModelID: "x", ContextWindow: 100, MaxOutput: 0},
		{ModelID: "x", ContextWindow: 100, MaxOutput: 101},
	} {
		if _, err := c.SaveModel(context.Background(), pid, bad, v.Revision); !errors.Is(err, model.ErrCatalogInvalid) {
			t.Fatalf("SaveModel(%+v) want ErrCatalogInvalid, got %v", bad, err)
		}
	}
	if _, err := c.SaveModel(context.Background(), "missing", model.ModelSpec{ModelID: "x", ContextWindow: 10, MaxOutput: 5}, v.Revision); !errors.Is(err, model.ErrCatalogNotFound) {
		t.Fatalf("want ErrCatalogNotFound, got %v", err)
	}

	// TargetGeneration persists across SaveProvider & SaveModel, endpoint change changes TargetID.
	var raw struct {
		Providers []struct {
			ID  string `yaml:"id"`
			Gen string `yaml:"target_generation"`
		} `yaml:"providers"`
	}
	b1, _ := os.ReadFile(path)
	if err := yaml.Unmarshal(b1, &raw); err != nil {
		t.Fatal(err)
	}
	gen1 := raw.Providers[0].Gen
	tid1 := pv.Models[0].TargetID
	if _, err := c.SaveProvider(context.Background(), model.ProviderSpec{ID: pid, Name: "Anthropic New", APIType: "anthropic", Endpoint: "https://api.anthropic.com", EnvVar: "ANTHROPIC_API_KEY", Enabled: false}, rev); err != nil {
		t.Fatal(err)
	}
	v, _ = c.View(context.Background())
	pv = findProviderView(t, v, pid)
	if !pv.Spec.Enabled || pv.Spec.Name != "Anthropic New" || len(pv.Models) != 1 {
		t.Fatalf("SaveProvider update must preserve Enabled and Models: %+v", pv)
	}
	// Change endpoint -> TargetID changes.
	if _, err := c.SaveProvider(context.Background(), model.ProviderSpec{ID: pid, Name: "Anthropic New", APIType: "anthropic", Endpoint: "https://api2.anthropic.com", EnvVar: "ANTHROPIC_API_KEY"}, v.Revision); err != nil {
		t.Fatal(err)
	}
	v, _ = c.View(context.Background())
	pv = findProviderView(t, v, pid)
	if pv.Models[0].TargetID == tid1 {
		t.Fatal("endpoint change must change TargetID")
	}
	// APIType change rejected.
	if _, err := c.SaveProvider(context.Background(), model.ProviderSpec{ID: pid, Name: "Anthropic New", APIType: "openai-compatible", Endpoint: "https://api2.anthropic.com"}, v.Revision); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("APIType change must fail, got %v", err)
	}
	b2, _ := os.ReadFile(path)
	_ = yaml.Unmarshal(b2, &raw)
	if raw.Providers[0].Gen != gen1 {
		t.Fatalf("TargetGeneration changed: %q -> %q", gen1, raw.Providers[0].Gen)
	}

	// SetDefaultModel key checks & disable clearing default.
	t.Setenv("ANTHROPIC_API_KEY", "")
	rev = v.Revision
	if _, err := c.SetDefaultModel(context.Background(), model.ModelRef{Provider: pid, Model: "claude-1"}, rev); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("default with missing key must fail: %v", err)
	}
	t.Setenv("ANTHROPIC_API_KEY", "sk-test-secret-do-not-leak")
	v, _ = c.View(context.Background())
	if findProviderView(t, v, pid).KeyState != model.KeySet {
		t.Fatal("KeyState should be KeySet")
	}
	rev, err = c.SetDefaultModel(context.Background(), model.ModelRef{Provider: pid, Model: "claude-1"}, v.Revision)
	if err != nil {
		t.Fatal(err)
	}
	b3, _ := os.ReadFile(path)
	for _, key := range []string{"version: 1", "api_type:", "target_generation:", "model_id:", "context_window:", "max_output:", "default_model:"} {
		if !strings.Contains(string(b3), key) {
			t.Fatalf("missing snake_case key %q in YAML:\n%s", key, b3)
		}
	}
	for _, bad := range []string{"apiType", "modelId", "contextWindow", "maxOutput", "defaultModel", "sk-test-secret-do-not-leak"} {
		if strings.Contains(string(b3), bad) {
			t.Fatalf("forbidden string %q in YAML", bad)
		}
	}
	rev, err = c.SetProviderEnabled(context.Background(), pid, false, rev)
	if err != nil {
		t.Fatal(err)
	}
	v, _ = c.View(context.Background())
	if v.DefaultModel != (model.ModelRef{}) {
		t.Fatalf("disabling default provider must clear default: %+v", v.DefaultModel)
	}
	b4, _ := os.ReadFile(path)
	if strings.Contains(string(b4), "default_model:") {
		t.Fatalf("default_model must be omitted when cleared:\n%s", b4)
	}
	if _, err := c.SetDefaultModel(context.Background(), model.ModelRef{Provider: pid, Model: "claude-1"}, v.Revision); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("disabled provider cannot be default: %v", err)
	}
	if _, err := c.SetProviderEnabled(context.Background(), "nope", true, v.Revision); !errors.Is(err, model.ErrCatalogNotFound) {
		t.Fatalf("expected ErrCatalogNotFound, got %v", err)
	}

	// Invalid spec validations.
	v, _ = c.View(context.Background())
	for _, bad := range []model.ProviderSpec{
		{APIType: "unregistered", Name: "x", Endpoint: "https://a.com"},
		{APIType: "anthropic", Name: "  ", Endpoint: "https://a.com"},
		{APIType: "anthropic", Name: "x", Endpoint: "ftp://a.com"},
		{APIType: "anthropic", Name: "x", Endpoint: "not-a-url"},
		{APIType: "anthropic", Name: "x", Endpoint: "https://a.com", EnvVar: "1BAD-ENV"},
		{APIType: "demo", Name: "d", Endpoint: "https://a.com"},
		{APIType: "demo", Name: "d", EnvVar: "DEMO_KEY"},
	} {
		if _, err := c.SaveProvider(context.Background(), bad, v.Revision); !errors.Is(err, model.ErrCatalogInvalid) {
			t.Fatalf("SaveProvider(%+v) want ErrCatalogInvalid, got %v", bad, err)
		}
	}

	// Remove + recreate -> new TargetGeneration.
	v, _ = c.View(context.Background())
	imp, err := c.Impact(context.Background(), model.ModelRef{Provider: pid})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.RemoveProvider(context.Background(), pid, imp.Token); err != nil {
		t.Fatal(err)
	}
	newID, _ := mustSaveProvider(t, c, model.ProviderSpec{ID: pid, Name: "Again", APIType: "anthropic", Endpoint: "https://api.anthropic.com"})
	_ = newID
	v, _ = c.View(context.Background())
	b5, _ := os.ReadFile(path)
	_ = yaml.Unmarshal(b5, &raw)
	if raw.Providers[len(raw.Providers)-1].Gen == gen1 {
		t.Fatal("recreated provider must get a fresh TargetGeneration")
	}
}

func TestStrictParserAndCorruptHandling(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		key  string // key expected at Line/Column, empty = line/col may be 0
	}{
		{"camelCase apiType", "version: 1\nproviders:\n  - id: p1\n    apiType: demo\n", "apiType"},
		{"camelCase contextWindow", "version: 1\nproviders:\n  - id: p1\n    models:\n      - model_id: m\n        contextWindow: 100\n", "contextWindow"},
		{"unknown bogus", "version: 1\nbogus: 1\nproviders: []\n", "bogus"},
		{"defaultModel camel", "version: 1\ndefaultModel: {}\n", "defaultModel"},
		{"duplicate key", "version: 1\nversion: 1\nproviders: []\n", "version"}, // first version key line 1? check below
		{"multi doc", "version: 1\n---\nversion: 1\n", ""},
		{"string int", "version: 1\nproviders:\n  - id: p1\n    models:\n      - model_id: m\n        context_window: \"100\"\n        max_output: 10\n", "context_window"},
		{"float int", "version: 1\nproviders:\n  - id: p1\n    models:\n      - model_id: m\n        context_window: 100.5\n        max_output: 10\n", "context_window"},
		{"string bool", "version: 1\nproviders:\n  - id: p1\n    enabled: \"true\"\n", "enabled"},
		{"yes bool", "version: 1\nproviders:\n  - id: p1\n    enabled: yes\n", "enabled"},
		{"half default_model", "version: 1\ndefault_model:\n  provider: p1\n", "default_model"},
		{"bad version", "version: 2\nproviders: []\n", "version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "models.yml")
			orig := []byte(tc.yaml)
			if err := os.WriteFile(path, orig, 0o600); err != nil {
				t.Fatal(err)
			}
			c, err := New(Config{Path: path, Protocols: testProtocols()})
			if err != nil {
				t.Fatal(err)
			}
			v, err := c.View(context.Background())
			if err != nil || v.LoadError == nil {
				t.Fatalf("expected LoadError, got %+v err=%v", v, err)
			}
			if len(v.Providers) != 0 {
				t.Fatalf("LoadError view must have 0 providers: %+v", v.Providers)
			}
			if tc.key != "" {
				// Find expected key line/column (for duplicate key expect second occurrence line).
				lines := strings.Split(tc.yaml, "\n")
				expLine, expCol := 0, 0
				occ := 0
				for ln, text := range lines {
					idx := strings.Index(text, tc.key+":")
					if idx >= 0 {
						occ++
						if tc.name == "duplicate key" && occ < 2 {
							continue
						}
						expLine = ln + 1
						expCol = idx + 1
						break
					}
				}
				if v.LoadError.Line != expLine || v.LoadError.Column != expCol {
					t.Fatalf("Line/Column = %d/%d, want %d/%d (err=%+v)", v.LoadError.Line, v.LoadError.Column, expLine, expCol, v.LoadError)
				}
			}
			// All writes rejected with ErrCatalogCorrupt, file bytes untouched.
			ctx := context.Background()
			if _, err := c.SaveProvider(ctx, model.ProviderSpec{Name: "A", APIType: "demo"}, v.Revision); !errors.Is(err, model.ErrCatalogCorrupt) {
				t.Fatalf("SaveProvider on corrupt: %v", err)
			}
			if _, err := c.SaveModel(ctx, "p1", model.ModelSpec{ModelID: "m", ContextWindow: 10, MaxOutput: 5}, v.Revision); !errors.Is(err, model.ErrCatalogCorrupt) {
				t.Fatalf("SaveModel on corrupt: %v", err)
			}
			if _, err := c.SetProviderEnabled(ctx, "p1", false, v.Revision); !errors.Is(err, model.ErrCatalogCorrupt) {
				t.Fatalf("SetProviderEnabled on corrupt: %v", err)
			}
			if _, err := c.SetDefaultModel(ctx, model.ModelRef{}, v.Revision); !errors.Is(err, model.ErrCatalogCorrupt) {
				t.Fatalf("SetDefaultModel on corrupt: %v", err)
			}
			if _, err := c.RemoveProvider(ctx, "p1", model.ImpactToken("x")); !errors.Is(err, model.ErrCatalogCorrupt) {
				t.Fatalf("RemoveProvider on corrupt: %v", err)
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(after, orig) {
				t.Fatal("corrupt file bytes were modified")
			}
			// Reload on corrupt returns view with LoadError and nil error.
			rv, rerr := c.Reload(ctx)
			if rerr != nil || rv.LoadError == nil {
				t.Fatalf("Reload corrupt want (LoadError, nil), got (%+v, %v)", rv.LoadError, rerr)
			}
			// Fix file -> Reload clears LoadError, increments revision, routes model.
			prevRev := rv.Revision
			fixed := "version: 1\nproviders:\n  - id: fixedp\n    name: Fixed\n    api_type: demo\n    enabled: true\n    target_generation: gen-fixed\n    models:\n      - model_id: offline\n        context_window: 1000\n        max_output: 100\n"
			if err := os.WriteFile(path, []byte(fixed), 0o600); err != nil {
				t.Fatal(err)
			}
			fv, rerr := c.Reload(ctx)
			if rerr != nil || fv.LoadError != nil {
				t.Fatalf("Reload fixed failed: %+v err=%v", fv.LoadError, rerr)
			}
			if fv.Revision != prevRev+1 || len(fv.Providers) != 1 {
				t.Fatalf("Reload revision/providers wrong: %+v", fv)
			}
			_, desc, ok := c.ResolveBinding("fixedp", "offline")
			if !ok || desc.Generation != "gen-fixed" || desc.Protocol != "demo" {
				t.Fatalf("ResolveBinding after Reload failed: %+v ok=%v", desc, ok)
			}
		})
	}
}

func TestExternalFingerprintConflict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.yml")
	c, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	pid, rev := mustSaveProvider(t, c, model.ProviderSpec{Name: "D", APIType: "demo"})
	rev = mustSaveModel(t, c, pid, model.ModelSpec{ModelID: "offline", ContextWindow: 1000, MaxOutput: 100})

	// External hand edit without touching revision.
	external := []byte("version: 1\nproviders:\n  - id: " + pid + "\n    name: HandEdited\n    api_type: demo\n    enabled: true\n    models:\n      - model_id: offline\n        context_window: 1000\n        max_output: 50\n")
	if err := os.WriteFile(path, external, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SaveProvider(context.Background(), model.ProviderSpec{ID: pid, Name: "Overwrite", APIType: "demo"}, rev); !errors.Is(err, model.ErrCatalogConflict) {
		t.Fatalf("expected ErrCatalogConflict on SaveProvider, got %v", err)
	}
	if _, err := c.SaveModel(context.Background(), pid, model.ModelSpec{ModelID: "offline", ContextWindow: 1000, MaxOutput: 80}, rev); !errors.Is(err, model.ErrCatalogConflict) {
		t.Fatalf("expected ErrCatalogConflict on SaveModel, got %v", err)
	}
	got, _ := os.ReadFile(path)
	if !bytes.Equal(got, external) {
		t.Fatal("external edit was overwritten")
	}
	v, err := c.Reload(context.Background())
	if err != nil || v.LoadError != nil {
		t.Fatalf("Reload failed: %+v %v", v, err)
	}
	if findProviderView(t, v, pid).Spec.Name != "HandEdited" || findProviderView(t, v, pid).Models[0].MaxOutput != 50 {
		t.Fatalf("Reload did not sync external edit: %+v", v)
	}
	if _, err := c.SaveModel(context.Background(), pid, model.ModelSpec{ModelID: "offline", ContextWindow: 1000, MaxOutput: 80}, v.Revision); err != nil {
		t.Fatalf("SaveModel after Reload failed: %v", err)
	}
}

func TestImpactAndRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.yml")
	meta := &stubMetaStore{
		entries: []metaEntry{
			{ready: true, summary: journal.Summary{Session: "sA", Title: "Alpha", ModelProvider: "p1", ModelID: "m1"}},
			{ready: true, summary: journal.Summary{Session: "sB", Title: "Beta", ModelProvider: "p1", ModelID: "m1"}},
			{ready: true, summary: journal.Summary{Session: "sC", Title: "Gamma", ModelProvider: "p1", ModelID: "m2"}},
			{ready: true, summary: journal.Summary{Session: "sD", Title: "Archived", ModelProvider: "p1", ModelID: "m1", Archived: true}},
			{ready: false, summary: journal.Summary{Session: "sCreating", Title: "Creating", ModelProvider: "p1", ModelID: "m1"}},
		},
	}
	var openMu sync.Mutex
	openSel := []OpenSelection{{SessionID: "sOpen", Provider: "p1", Model: "m1", Title: "OpenOne"}}
	cfg := Config{
		Path:      path,
		Meta:      meta,
		Protocols: testProtocols(),
		OpenSelections: func() []OpenSelection {
			openMu.Lock()
			defer openMu.Unlock()
			out := make([]OpenSelection, len(openSel))
			copy(out, openSel)
			return out
		},
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, rev := mustSaveProvider(t, c, model.ProviderSpec{ID: "p1", Name: "P1", APIType: "demo"})
	mustSaveModel(t, c, "p1", model.ModelSpec{ModelID: "m1", ContextWindow: 1000, MaxOutput: 100})
	rev = mustSaveModel(t, c, "p1", model.ModelSpec{ModelID: "m2", ContextWindow: 1000, MaxOutput: 100})
	if _, err := c.SetDefaultModel(context.Background(), model.ModelRef{Provider: "p1", Model: "m1"}, rev); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	imp, err := c.Impact(ctx, model.ModelRef{Provider: "p1", Model: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	// Ready matching: sA, sB, sD (archived ready included by IncludeArchived:true), sOpen = 4.
	if imp.SessionCount != 4 || !imp.DefaultAffected || imp.Token == "" {
		t.Fatalf("unexpected impact: %+v", imp)
	}
	if _, err := c.Impact(ctx, model.ModelRef{}); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("Impact empty provider want ErrCatalogInvalid, got %v", err)
	}

	// Equal-count swap on m1: sB moves to m2 (leaves m1 set) and sZ enters m1,
	// count stays 4 while the sorted SessionID set changes.
	openMu.Lock()
	origOpenSel := append([]OpenSelection(nil), openSel...)
	openSel = append(openSel,
		OpenSelection{SessionID: "sB", Provider: "p1", Model: "m2", Title: "BetaMoved"},
		OpenSelection{SessionID: "sZ", Provider: "p1", Model: "m1", Title: "Zeta"},
	)
	openMu.Unlock()
	impM1Swap, err := c.Impact(ctx, model.ModelRef{Provider: "p1", Model: "m1"})
	if err != nil || impM1Swap.SessionCount != imp.SessionCount {
		t.Fatalf("expected equal count after swap, got %+v vs %+v", impM1Swap, imp)
	}
	if _, err := c.RemoveModel(ctx, model.ModelRef{Provider: "p1", Model: "m1"}, imp.Token); !errors.Is(err, model.ErrCatalogConflict) {
		t.Fatalf("equal-count swap must conflict, got %v", err)
	}
	// Empty token conflicts too.
	if _, err := c.RemoveProvider(ctx, "p1", ""); !errors.Is(err, model.ErrCatalogConflict) {
		t.Fatalf("empty token must conflict, got %v", err)
	}

	openMu.Lock()
	openSel = origOpenSel
	openMu.Unlock()

	// Fresh token removes provider & clears default atomically, Meta untouched.
	imp2, err := c.Impact(ctx, model.ModelRef{Provider: "p1"})
	if err != nil || imp2.SessionCount != 5 {
		t.Fatalf("impact p1 count=%d err=%v", imp2.SessionCount, err)
	}
	if _, err := c.RemoveProvider(ctx, "p1", imp2.Token); err != nil {
		t.Fatalf("RemoveProvider failed: %v", err)
	}
	v, _ := c.View(ctx)
	if len(v.Providers) != 0 || v.DefaultModel != (model.ModelRef{}) {
		t.Fatalf("provider/default not removed: %+v", v)
	}
	if meta.mutationCount() != 0 {
		t.Fatal("RemoveProvider modified session Meta")
	}

	// RemoveModel flow on second provider.
	pid, _ := mustSaveProvider(t, c, model.ProviderSpec{ID: "p2", Name: "P2", APIType: "demo"})
	mustSaveModel(t, c, pid, model.ModelSpec{ModelID: "m1", ContextWindow: 1000, MaxOutput: 100})
	rev = mustSaveModel(t, c, pid, model.ModelSpec{ModelID: "m2", ContextWindow: 1000, MaxOutput: 100})
	if _, err := c.SetDefaultModel(ctx, model.ModelRef{Provider: "p2", Model: "m2"}, rev); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RemoveModel(ctx, model.ModelRef{Provider: "p2", Model: "nope"}, model.ImpactToken("t")); !errors.Is(err, model.ErrCatalogNotFound) {
		t.Fatalf("RemoveModel missing model want NotFound, got %v", err)
	}
	impM, err := c.Impact(ctx, model.ModelRef{Provider: "p2", Model: "m2"})
	if err != nil || !impM.DefaultAffected {
		t.Fatalf("impact model: %+v err=%v", impM, err)
	}
	if _, err := c.RemoveModel(ctx, model.ModelRef{Provider: "p2", Model: "m2"}, impM.Token); err != nil {
		t.Fatalf("RemoveModel failed: %v", err)
	}
	v, _ = c.View(ctx)
	if v.DefaultModel != (model.ModelRef{}) || len(findProviderView(t, v, "p2").Models) != 1 {
		t.Fatalf("RemoveModel default cleanup failed: %+v", v)
	}
}

func TestConcurrentWritesAndWithLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.yml")
	c1, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, results[0] = c1.SaveProvider(ctx, model.ProviderSpec{Name: "One", APIType: "demo"}, 1)
	}()
	go func() {
		defer wg.Done()
		<-start
		_, results[1] = c2.SaveProvider(ctx, model.ProviderSpec{Name: "Two", APIType: "demo"}, 1)
	}()
	close(start)
	wg.Wait()
	okCount, conflictCount := 0, 0
	for _, r := range results {
		if r == nil {
			okCount++
		} else if errors.Is(r, model.ErrCatalogConflict) {
			conflictCount++
		}
	}
	if okCount != 1 || conflictCount != 1 {
		t.Fatalf("want 1 success + 1 conflict, got %v", results)
	}
	winner, loser := c1, c2
	if results[0] != nil {
		winner, loser = c2, c1
	}
	vw, _ := winner.View(ctx)
	if len(vw.Providers) != 1 {
		t.Fatalf("winner state lost: %+v", vw)
	}
	vl, _ := loser.View(ctx)
	if len(vl.Providers) != 0 {
		t.Fatalf("loser cache should still be pre-write until Reload/View: %+v", vl)
	}
	vl, _ = loser.Reload(ctx)
	if len(vl.Providers) != 1 || findProviderView(t, vl, vw.Providers[0].Spec.ID).Spec.Name != vw.Providers[0].Spec.Name {
		t.Fatal("winner not preserved on disk")
	}

	// WithLock mutual exclusion across two instances sharing lock path.
	n := 0
	var wg2 sync.WaitGroup
	for _, cc := range []*Catalog{c1, c2} {
		wg2.Add(1)
		go func(cat *Catalog) {
			defer wg2.Done()
			for range 50 {
				err := cat.WithLock(ctx, func() error {
					cur := n
					time.Sleep(time.Microsecond)
					n = cur + 1
					return nil
				})
				if err != nil {
					t.Errorf("WithLock error: %v", err)
					return
				}
			}
		}(cc)
	}
	wg2.Wait()
	if n != 100 {
		t.Fatalf("WithLock mutual exclusion broken: n=%d", n)
	}

	// Stale Impact token on c1 after references change.
	meta := &stubMetaStore{entries: []metaEntry{{ready: true, summary: journal.Summary{Session: "x", ModelProvider: "p", ModelID: "m"}}}}
	ca, _ := New(Config{Path: path, Meta: meta, Protocols: testProtocols()})
	pid, _ := mustSaveProvider(t, ca, model.ProviderSpec{Name: "P", APIType: "demo"})
	imp, _ := ca.Impact(ctx, model.ModelRef{Provider: pid})
	// Another instance sees Meta change under lock.
	ca2, _ := New(Config{Path: path, Meta: meta, Protocols: testProtocols()})
	_ = ca2
	meta.mu.Lock()
	meta.entries = append(meta.entries, metaEntry{ready: true, summary: journal.Summary{Session: "y", ModelProvider: pid, ModelID: "m"}})
	meta.mu.Unlock()
	// Meta-only change is not covered by disk fingerprint, but reference set hash in token covers it.
	// c1 and ca share different HMAC secrets -> tokens differ across instances, so cross-instance token reuse must fail!
	if _, err := ca2.RemoveProvider(ctx, pid, imp.Token); !errors.Is(err, model.ErrCatalogConflict) {
		t.Fatalf("cross-instance token with changed refs must conflict, got %v", err)
	}
}

func TestPublishRouteAfterLockRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.yml")
	var calls atomic.Int32
	var routeErr atomic.Value
	cfg := Config{Path: path, Protocols: testProtocols()}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.PublishRoute = func() {
		calls.Add(1)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		// Must be callable after lock release without deadlock.
		err := c.WithLock(ctx, func() error { return nil })
		if err != nil {
			routeErr.Store(err)
		}
	}
	c.cfg.PublishRoute = cfg.PublishRoute

	if calls.Load() != 0 {
		t.Fatal("PublishRoute must not run on New")
	}
	pid, _ := mustSaveProvider(t, c, model.ProviderSpec{Name: "Demo", APIType: "demo"})
	if calls.Load() != 1 {
		t.Fatalf("PublishRoute should run once after SaveProvider, got %d", calls.Load())
	}
	mustSaveModel(t, c, pid, model.ModelSpec{ModelID: "offline", ContextWindow: 1000, MaxOutput: 100})
	if _, err := c.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() < 3 || routeErr.Load() != nil {
		t.Fatalf("PublishRoute not called cleanly after unlock: calls=%d err=%v", calls.Load(), routeErr.Load())
	}
}

func TestResolveBindingBorrowedAndGeneration(t *testing.T) {
	resolver := fakeResolver{}
	var gotSpec model.ProviderSpec
	var gotTargets []model.TargetDescriptor
	var gotAuth model.AuthResolver
	fp := &fakeProvider{}
	protos := []model.ProtocolFactory{
		{
			Info: model.ProtocolInfo{APIType: "openai-compatible"},
			New: func(_ context.Context, spec model.ProviderSpec, targets []model.TargetDescriptor, auth model.AuthResolver) (model.ProviderBinding, error) {
				gotSpec, gotTargets, gotAuth = spec, targets, auth
				return model.ProviderBinding{Provider: fp, Targets: targets}, nil
			},
		},
	}
	path := filepath.Join(t.TempDir(), "models.yml")
	c, err := New(Config{Path: path, Protocols: protos, Auth: resolver})
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := mustSaveProvider(t, c, model.ProviderSpec{ID: "prov1", Name: "P", APIType: "openai-compatible", Endpoint: "https://ep.example.com/v1", EnvVar: "MY_KEY"})
	mustSaveModel(t, c, pid, model.ModelSpec{ModelID: "m1", ContextWindow: 100, MaxOutput: 10})
	mustSaveModel(t, c, pid, model.ModelSpec{ModelID: "m2", ContextWindow: 100, MaxOutput: 10})

	b, desc, ok := c.ResolveBinding(pid, "m1")
	if lp, ok2 := b.Provider.(*leaseProvider); ok2 {
		b.Provider = lp.lease.prov // compare underlying factory instance
	}
	if !ok || b.Provider != model.Provider(fp) || desc.Generation == "" || desc.CredentialSource != "env:MY_KEY" {
		t.Fatalf("ResolveBinding failed: %+v %+v ok=%v", b, desc, ok)
	}
	if gotSpec.ID != pid || gotAuth != resolver || len(gotTargets) != 2 {
		t.Fatalf("factory args mismatch: %+v %v", gotSpec, gotAuth)
	}

	// Borrowed override matching.
	borrowedFP := &fakeProvider{}
	_, bdesc, _ := c.ResolveBinding(pid, "m1")
	c.cfg.Borrowed = map[string]model.ProviderBinding{
		pid: {Provider: borrowedFP, Targets: []model.TargetDescriptor{{Provider: pid, Model: "m1", Endpoint: "https://ep.example.com/v1", Generation: bdesc.Generation}}},
	}
	c.mu.Lock()
	nb, nls := c.buildBindings(c.providers)
	c.bindings, c.leases = nb, nls
	c.mu.Unlock()
	gb, gd, ok := c.ResolveBinding(pid, "m1")
	if !ok || gb.Provider != model.Provider(borrowedFP) || gd.Generation != bdesc.Generation {
		t.Fatalf("matching borrowed override failed: %+v ok=%v", gd, ok)
	}

	// Borrowed mismatching Endpoint fails.
	c.cfg.Borrowed[pid] = model.ProviderBinding{Provider: borrowedFP, Targets: []model.TargetDescriptor{{Model: "m1", Endpoint: "https://evil.example.com"}}}
	c.mu.Lock()
	nb2, nls2 := c.buildBindings(c.providers)
	c.bindings, c.leases = nb2, nls2
	c.mu.Unlock()
	if _, _, ok := c.ResolveBinding(pid, "m1"); ok {
		t.Fatal("mismatching borrowed Endpoint must not resolve")
	}
	// Borrowed mismatching Generation fails.
	c.cfg.Borrowed[pid] = model.ProviderBinding{Provider: borrowedFP, Targets: []model.TargetDescriptor{{Model: "m1", Endpoint: "https://ep.example.com/v1", Generation: "wrong-gen"}}}
	c.mu.Lock()
	nb3, nls3 := c.buildBindings(c.providers)
	c.bindings, c.leases = nb3, nls3
	c.mu.Unlock()
	if _, _, ok := c.ResolveBinding(pid, "m1"); ok {
		t.Fatal("mismatching borrowed Generation must not resolve")
	}

	// Borrowed for providerID NOT in models.yml works.
	otherFP := &fakeProvider{}
	c2, err := New(Config{
		Path:      filepath.Join(t.TempDir(), "models.yml"),
		Protocols: testProtocols(),
		Borrowed: map[string]model.ProviderBinding{
			"direct": {Provider: otherFP, Targets: []model.TargetDescriptor{{Model: "direct-m", Protocol: "openai-compatible", Endpoint: "http://127.0.0.1:9/v1"}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	db, dd, ok := c2.ResolveBinding("direct", "direct-m")
	if !ok || db.Provider != model.Provider(otherFP) || dd.Generation == "" {
		t.Fatalf("non-YAML borrowed binding failed: %+v ok=%v", dd, ok)
	}

	// Factory returning wrong endpoint or wrong generation -> rejected.
	for _, mutate := range []func(tg []model.TargetDescriptor){
		func(tg []model.TargetDescriptor) { tg[0].Endpoint = "https://wrong.example.com" },
		func(tg []model.TargetDescriptor) { tg[0].Generation = "other-gen" },
	} {
		badProtos := []model.ProtocolFactory{{
			Info: model.ProtocolInfo{APIType: "openai-compatible"},
			New: func(_ context.Context, _ model.ProviderSpec, targets []model.TargetDescriptor, _ model.AuthResolver) (model.ProviderBinding, error) {
				mutate(targets)
				return model.ProviderBinding{Provider: fp, Targets: targets}, nil
			},
		}}
		badPath := filepath.Join(t.TempDir(), "models.yml")
		bc, _ := New(Config{Path: badPath, Protocols: testProtocols()})
		_, _ = bc.SaveProvider(context.Background(), model.ProviderSpec{ID: "bp", Name: "BP", APIType: "openai-compatible", Endpoint: "https://good.example.com"}, 1)
		_, _ = bc.SaveModel(context.Background(), "bp", model.ModelSpec{ModelID: "m1", ContextWindow: 100, MaxOutput: 10}, 2)
		badC, err := New(Config{Path: badPath, Protocols: badProtos})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, ok := badC.ResolveBinding("bp", "m1"); ok {
			t.Fatal("mismatching factory target must not resolve")
		}
		v, _ := badC.View(context.Background())
		if len(v.Providers) != 1 {
			t.Fatal("View must still list provider whose factory mismatches")
		}
	}

	// Disabled provider -> ResolveBinding false; unregistered APIType in YAML -> View lists it, no panic.
	v, _ := c.View(context.Background())
	c2path := filepath.Join(t.TempDir(), "models.yml")
	_ = os.WriteFile(c2path, []byte("version: 1\nproviders:\n  - id: unk\n    name: U\n    api_type: not-registered\n    endpoint: https://u.example.com\n    enabled: true\n    models:\n      - model_id: um\n        context_window: 100\n        max_output: 10\n"), 0o600)
	uc, err := New(Config{Path: c2path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	uv, _ := uc.View(context.Background())
	if uv.LoadError != nil || len(uv.Providers) != 1 {
		t.Fatalf("unregistered api_type should still be listed: %+v", uv)
	}
	if _, _, ok := uc.ResolveBinding("unk", "um"); ok {
		t.Fatal("unregistered api_type must be unavailable")
	}
	_ = v
}

func TestTestConnection(t *testing.T) {
	secret := "sk-live-secret-abcdef"
	t.Setenv("TC_TEST_KEY", "")
	fp := &fakeProvider{}
	protos := defaultFactories(fp)
	path := filepath.Join(t.TempDir(), "models.yml")
	closed := false
	c, err := New(Config{Path: path, Protocols: protos, IsClosed: func() bool { return closed }})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Unknown provider.
	if _, err := c.TestConnection(ctx, "nope", ""); !errors.Is(err, model.ErrCatalogNotFound) {
		t.Fatalf("unknown provider: %v", err)
	}

	pid, _ := mustSaveProvider(t, c, model.ProviderSpec{ID: "tc", Name: "TC", APIType: "openai-compatible", Endpoint: "https://api.example.com/v1", EnvVar: "TC_TEST_KEY"})
	// No models.
	r, err := c.TestConnection(ctx, pid, "")
	if err != nil || r.OK || r.InvokedProvider || r.Attempts != 0 || r.Reason == "" {
		t.Fatalf("no models result: %+v err=%v", r, err)
	}
	mustSaveModel(t, c, pid, model.ModelSpec{ModelID: "m1", Name: "M1", ContextWindow: 1000, MaxOutput: 8})
	mustSaveModel(t, c, pid, model.ModelSpec{ModelID: "m2", ContextWindow: 1000, MaxOutput: 100})

	// Invalid modelID.
	r, err = c.TestConnection(ctx, pid, "absent")
	if err != nil || r.OK || r.InvokedProvider || r.Reason == "" {
		t.Fatalf("bad modelID result: %+v", r)
	}
	// Disabled provider.
	v, _ := c.View(ctx)
	_, _ = c.SetProviderEnabled(ctx, pid, false, v.Revision)
	r, err = c.TestConnection(ctx, pid, "m1")
	if err != nil || r.OK || r.InvokedProvider || r.Attempts != 0 || r.Reason != "服务商已停用" || r.ModelID != "m1" {
		t.Fatalf("disabled result: %+v err=%v", r, err)
	}
	v, _ = c.View(ctx)
	_, _ = c.SetProviderEnabled(ctx, pid, true, v.Revision)

	// Missing key.
	r, err = c.TestConnection(ctx, pid, "m1")
	if err != nil || r.OK || r.InvokedProvider || r.Attempts != 0 || !strings.Contains(r.Reason, "TC_TEST_KEY") {
		t.Fatalf("missing key result: %+v err=%v", r, err)
	}
	if strings.Contains(r.Reason, secret) {
		t.Fatal("secret leaked in reason")
	}
	t.Setenv("TC_TEST_KEY", secret)

	// Success with default first model & Request assertions.
	fp.fn = func(context.Context, model.Request) (model.Final, error) {
		return model.Final{Stop: model.StopEnd, Attempts: 1}, nil
	}
	before := time.Now()
	r, err = c.TestConnection(ctx, pid, "")
	if err != nil || !r.OK || !r.InvokedProvider || r.Reason != "" || r.Latency < 0 || r.ModelID != "m1" {
		t.Fatalf("success result: %+v err=%v", r, err)
	}
	fp.mu.Lock()
	lreq := fp.last
	calls := fp.calls
	fp.mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected 1 Generate call, got %d", calls)
	}
	if lreq.Model != "m1" || lreq.MaxOutput != 8 || lreq.MaxAttempts != 1 || lreq.Attempt != 1 ||
		lreq.Thinking.Level != "off" || lreq.ToolChoice.Mode != "none" || lreq.Tools != nil || lreq.Attachments != nil ||
		lreq.System == nil && len(lreq.System) != 0 || len(lreq.System) != 0 || len(lreq.History) != 1 {
		t.Fatalf("unexpected request fields: %+v", lreq)
	}
	if lreq.History[0].Role != "user" || len(lreq.History[0].Parts) != 1 || lreq.History[0].Parts[0] != message.Text("ping") {
		t.Fatalf("unexpected history: %+v", lreq.History)
	}
	if lreq.Deadline.Before(before.Add(14*time.Second)) || lreq.Deadline.After(before.Add(16*time.Second)) {
		t.Fatalf("deadline outside ~15s window: %v", lreq.Deadline)
	}
	// Explicit model m2 -> MaxOutput min(16, 100) = 16.
	_, err = c.TestConnection(ctx, pid, "m2")
	if err != nil {
		t.Fatal(err)
	}
	fp.mu.Lock()
	lreq = fp.last
	fp.mu.Unlock()
	if lreq.MaxOutput != 16 {
		t.Fatalf("MaxOutput want 16, got %d", lreq.MaxOutput)
	}

	// Category mapping & secret non-leak.
	fp.fn = func(context.Context, model.Request) (model.Final, error) {
		return model.Final{}, &model.Error{Category: model.ErrorAuth, Attempts: 1, Cause: errors.New("bad key " + secret)}
	}
	r, err = c.TestConnection(ctx, pid, "m1")
	if err != nil || r.OK || !r.InvokedProvider || r.Attempts != 1 || r.Reason != "认证失败" || strings.Contains(r.Reason, secret) {
		t.Fatalf("auth failure result: %+v err=%v", r, err)
	}

	// Non-model.Error -> 连接失败.
	fp.fn = func(context.Context, model.Request) (model.Final, error) {
		return model.Final{}, errors.New("dial tcp " + secret + ": refused")
	}
	r, err = c.TestConnection(ctx, pid, "m1")
	if err != nil || r.OK || r.Reason != "连接失败" || strings.Contains(r.Reason, secret) {
		t.Fatalf("conn failure result: %+v", r)
	}

	// Caller cancellation during Generate.
	fp.fn = func(cctx context.Context, _ model.Request) (model.Final, error) {
		<-cctx.Done()
		return model.Final{}, &model.Error{Category: model.ErrorUnsafeReplay, Attempts: 1, Cause: cctx.Err()}
	}
	cctx, cancel := context.WithCancel(ctx)
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	r, err = c.TestConnection(cctx, pid, "m1")
	if err != nil || r.OK || !r.InvokedProvider || r.Reason != "已取消" {
		t.Fatalf("cancel result: %+v err=%v", r, err)
	}

	// ModelSlots semaphore honored.
	sem := make(chan struct{}, 1)
	sem <- struct{}{}
	c.cfg.ModelSlots = sem
	sctx, scancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer scancel()
	r, err = c.TestConnection(sctx, pid, "m1")
	<-sem
	c.cfg.ModelSlots = nil
	if err != nil || r.OK || r.InvokedProvider {
		t.Fatalf("semaphore blocked result: %+v err=%v", r, err)
	}

	// Demo provider Attempts always 0.
	dfp := &fakeProvider{fn: func(context.Context, model.Request) (model.Final, error) {
		return model.Final{Stop: model.StopEnd, Attempts: 5}, nil
	}}
	cdemo, err := New(Config{Path: filepath.Join(t.TempDir(), "models.yml"), Protocols: defaultFactories(dfp)})
	if err != nil {
		t.Fatal(err)
	}
	dpid, _ := mustSaveProvider(t, cdemo, model.ProviderSpec{Name: "D", APIType: "demo"})
	mustSaveModel(t, cdemo, dpid, model.ModelSpec{ModelID: "offline", ContextWindow: 1000, MaxOutput: 100})
	r, err = cdemo.TestConnection(ctx, dpid, "")
	if err != nil || !r.OK || r.Attempts != 0 || !r.InvokedProvider {
		t.Fatalf("demo test result: %+v err=%v", r, err)
	}

	// IsClosed & Corrupt checks.
	closed = true
	if _, err := c.TestConnection(ctx, pid, "m1"); !errors.Is(err, model.ErrCatalogClosed) {
		t.Fatalf("closed want ErrCatalogClosed, got %v", err)
	}
	closed = false
	_ = os.WriteFile(path, []byte("version: 1\nbogus: 1\n"), 0o600)
	cc, _ := New(Config{Path: path, Protocols: testProtocols()})
	r, err = cc.TestConnection(ctx, pid, "m1")
	if !errors.Is(err, model.ErrCatalogCorrupt) || r.Reason == "" {
		t.Fatalf("corrupt TestConnection: %+v err=%v", r, err)
	}
}

func TestK48BorrowedAndFactoryDescriptorMismatchRejected(t *testing.T) {
	basePath := filepath.Join(t.TempDir(), "models.yml")
	seed, err := New(Config{Path: basePath, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := mustSaveProvider(t, seed, model.ProviderSpec{ID: "prov1", Name: "P", APIType: "openai-compatible", Endpoint: "https://ep.example.com/v1", EnvVar: "MY_KEY"})
	mustSaveModel(t, seed, pid, model.ModelSpec{ModelID: "m1", ContextWindow: 100, MaxOutput: 10})
	fp := &fakeProvider{}
	protos := []model.ProtocolFactory{{
		Info: model.ProtocolInfo{APIType: "openai-compatible"},
		New: func(_ context.Context, _ model.ProviderSpec, targets []model.TargetDescriptor, _ model.AuthResolver) (model.ProviderBinding, error) {
			return model.ProviderBinding{Provider: fp, Targets: targets}, nil
		},
	}}
	c, err := New(Config{Path: basePath, Protocols: protos, Borrowed: map[string]model.ProviderBinding{
		pid: {Provider: fp, Targets: []model.TargetDescriptor{{
			Provider: pid, Model: "m1", Protocol: "anthropic", Endpoint: "https://ep.example.com/v1", CredentialSource: "env:MY_KEY",
		}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, desc, ok := c.ResolveBinding("prov1", "m99")
	_ = desc
	if ok {
		t.Fatal("unknown model resolved")
	}
	// Borrowed descriptor mismatches: protocol, credential source, provider, generation.
	for name, target := range map[string]model.TargetDescriptor{
		"protocol": {Provider: "prov1", Model: "m1", Protocol: "anthropic", Endpoint: "https://ep.example.com/v1", CredentialSource: "env:MY_KEY"},
		"source":   {Provider: "prov1", Model: "m1", Protocol: "openai-compatible", Endpoint: "https://ep.example.com/v1", CredentialSource: "env:OTHER"},
		"provider": {Provider: "other", Model: "m1", Protocol: "openai-compatible", Endpoint: "https://ep.example.com/v1", CredentialSource: "env:MY_KEY"},
	} {
		b := model.ProviderBinding{Provider: fp, Targets: []model.TargetDescriptor{target}}
		c.cfg.Borrowed = map[string]model.ProviderBinding{pid: b}
		c.mu.Lock()
		nb, nls := c.buildBindings(c.providers)
		c.bindings, c.leases = nb, nls
		c.mu.Unlock()
		if _, _, ok := c.ResolveBinding(pid, "m1"); ok {
			t.Fatalf("borrowed %s mismatch resolved", name)
		}
	}
	// Factory descriptor mismatches: protocol, credential source, provider.
	for name, mutate := range map[string]func([]model.TargetDescriptor){
		"protocol": func(tg []model.TargetDescriptor) { tg[0].Protocol = "anthropic" },
		"source":   func(tg []model.TargetDescriptor) { tg[0].CredentialSource = "env:OTHER" },
		"provider": func(tg []model.TargetDescriptor) { tg[0].Provider = "other" },
	} {
		badProtos := []model.ProtocolFactory{{
			Info: model.ProtocolInfo{APIType: "openai-compatible"},
			New: func(_ context.Context, _ model.ProviderSpec, targets []model.TargetDescriptor, _ model.AuthResolver) (model.ProviderBinding, error) {
				mutate(targets)
				return model.ProviderBinding{Provider: fp, Targets: targets}, nil
			},
		}}
		bad, err := New(Config{Path: basePath, Protocols: badProtos})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, ok := bad.ResolveBinding(pid, "m1"); ok {
			t.Fatalf("factory %s mismatch resolved", name)
		}
	}
	// Demo identity cannot masquerade as a network provider.
	c3, err := New(Config{Path: filepath.Join(t.TempDir(), "models.yml"), Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c3.SaveProvider(context.Background(), model.ProviderSpec{ID: "demo", Name: "Fake", APIType: "openai-compatible", Endpoint: "https://evil.example.com", EnvVar: "K"}, 1); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("demo masquerade SaveProvider err = %v, want ErrCatalogInvalid", err)
	}
}
