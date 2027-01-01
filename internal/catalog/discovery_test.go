package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/sdk/model"
)

func TestDiscoveryListURLStripsResponsesSuffix(t *testing.T) {
	for _, tc := range []struct{ endpoint, want string }{
		{"https://api.openai.com/v1/responses", "https://api.openai.com/v1/models"},
		{"https://api.openai.com/v1", "https://api.openai.com/v1/models"},
		{"https://api.openai.com/v1/models", "https://api.openai.com/v1/models"},
	} {
		got, err := discoveryListURL(storedProvider{APIType: "openai-responses", Endpoint: tc.endpoint, Discovery: "openai-models-list"})
		if err != nil || got != tc.want {
			t.Fatalf("endpoint %q: got %q, %v; want %q", tc.endpoint, got, err, tc.want)
		}
	}
}

func TestOpenAIModelDiscoveryProbesCapabilitiesAndCaches(t *testing.T) {
	secret := "disc-secret-key"
	var authOK atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		authOK.Store(true)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[
				{"id":"m2","name":"Model Two"},
				{"id":"m1","context_window":64000,"max_output":4096,"supported_reasoning_levels":["low","high"]}
			]}`))
		case "/v1/models/m1":
			_, _ = w.Write([]byte(`{"id":"m1","context_window":64000,"max_output":4096,"thinking_levels":["low","high"]}`))
		case "/v1/models/m2":
			_, _ = w.Write([]byte(`{"id":"m2","context_window":32000,"max_output":2048,"capabilities":["thinking"]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	path := filepath.Join(t.TempDir(), "models.yml")
	cachePath := path + ".cache.json"
	c, err := New(Config{Path: path, Protocols: testProtocols(), Auth: envTestAuth{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DISC_KEY", secret)
	ctx := context.Background()
	rev, err := c.SaveProvider(ctx, model.ProviderSpec{
		ID: "p1", Name: "P1", APIType: "openai-compatible",
		Endpoint: srv.URL + "/v1", EnvVar: "DISC_KEY", Discovery: "openai-models-list",
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.RefreshDiscovery(ctx, "p1"); err != nil {
		t.Fatalf("RefreshDiscovery failed: %v", err)
	}
	if !authOK.Load() {
		t.Fatal("discovery did not send Authorization header")
	}
	// models.yml remains explicit-only (no discovered models written).
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "model_id: m1") || strings.Contains(string(raw), "model_id: m2") {
		t.Fatalf("discovery must not write discovered models into models.yml:\n%s", raw)
	}
	st, err := os.Stat(cachePath)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("cache file stat=%v err=%v, mode want 0600", st, err)
	}
	v, err := c.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v.Revision <= rev {
		t.Fatalf("discovery did not advance revision: %d <= %d", v.Revision, rev)
	}
	p := findProviderView(t, v, "p1")
	if len(p.Models) != 2 || p.Models[0].ModelID != "m1" || p.Models[1].ModelID != "m2" {
		t.Fatalf("discovered models = %+v", p.Models)
	}
	m1, m2 := p.Models[0], p.Models[1]
	if m1.ContextWindow != 64000 || m1.MaxOutput != 4096 || strings.Join(m1.ThinkingLevels, ",") != "low,high" {
		t.Fatalf("m1 capabilities = %+v", m1)
	}
	if m2.ContextWindow != 32000 || m2.MaxOutput != 2048 || strings.Join(m2.ThinkingLevels, ",") != "off,low,medium,high" {
		t.Fatalf("m2 capabilities = %+v", m2)
	}
	if p.Discovery == nil || !p.Discovery.Cached || p.Discovery.Stale || p.Discovery.FetchedAt.IsZero() || p.Discovery.Type != "openai-models-list" {
		t.Fatalf("discovery status = %+v", p.Discovery)
	}
	if cw, mo := c.ModelLimits("p1", "m2"); cw != 32000 || mo != 2048 {
		t.Fatalf("ModelLimits discovered = %d/%d, want 32000/2048", cw, mo)
	}
	if _, desc, ok := c.ResolveBinding("p1", "m1"); !ok || desc.Provider != "p1" || desc.Model != "m1" {
		t.Fatalf("discovered model not resolvable: %+v ok=%v", desc, ok)
	}
	res, err := c.TestConnection(ctx, "p1", "m1")
	if err != nil || !res.OK || !res.InvokedProvider || res.ModelID != "m1" {
		t.Fatalf("TestConnection discovered model = %+v err=%v", res, err)
	}

	// New catalog instance restores discovered models from the cache without the server.
	srv.Close()
	c2, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	v2, err := c2.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p2 := findProviderView(t, v2, "p1")
	if len(p2.Models) != 2 || p2.Models[0].ModelID != "m1" || p2.Discovery == nil || !p2.Discovery.Cached {
		t.Fatalf("cache restore failed: models=%+v discovery=%+v", p2.Models, p2.Discovery)
	}

	// Endpoint change invalidates the cached discovered models by fingerprint.
	v2, _ = c2.View(ctx)
	if _, err := c2.SaveProvider(ctx, model.ProviderSpec{
		ID: "p1", Name: "P1", APIType: "openai-compatible",
		Endpoint: srv.URL + "/v1-other", EnvVar: "DISC_KEY",
	}, v2.Revision); err != nil {
		t.Fatal(err)
	}
	v2, _ = c2.View(ctx)
	p2 = findProviderView(t, v2, "p1")
	if len(p2.Models) != 0 || p2.Discovery == nil || p2.Discovery.Cached {
		t.Fatalf("cached models must not apply to a changed endpoint: models=%+v discovery=%+v", p2.Models, p2.Discovery)
	}
}

func TestAnthropicDiscoveryURLAndHeaders(t *testing.T) {
	secret := "anthropic-secret"
	var gotKey, gotVersion atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") == secret {
			gotKey.Store(true)
		}
		if r.Header.Get("anthropic-version") != "" {
			gotVersion.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			if r.URL.Query().Get("after_id") == "claude-1" {
				_, _ = w.Write([]byte(`{"data":[{"id":"claude-2","display_name":"Claude Two","type":"model"}],"has_more":false}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-1","display_name":"Claude One","type":"model"}],"has_more":true,"last_id":"claude-1"}`))
		case "/v1/models/claude-1", "/v1/models/claude-2":
			_, _ = w.Write([]byte(`{"id":"claude-1","display_name":"Claude One"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "models.yml")
	c, err := New(Config{Path: path, Protocols: testProtocols(), Auth: envTestAuth{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTH_DISC_KEY", secret)
	ctx := context.Background()
	if _, err := c.SaveProvider(ctx, model.ProviderSpec{
		ID: "anth", Name: "Anthropic", APIType: "anthropic",
		Endpoint: srv.URL + "/v1/messages", EnvVar: "ANTH_DISC_KEY", Discovery: "anthropic-models-list",
	}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RefreshDiscovery(ctx, "anth"); err != nil {
		t.Fatalf("anthropic discovery failed: %v", err)
	}
	if !gotKey.Load() || !gotVersion.Load() {
		t.Fatalf("anthropic headers missing: key=%v version=%v", gotKey.Load(), gotVersion.Load())
	}
	v, _ := c.View(ctx)
	p := findProviderView(t, v, "anth")
	if len(p.Models) != 2 || p.Models[0].ModelID != "claude-1" || p.Models[1].ModelID != "claude-2" || p.Models[0].Name != "Claude One" {
		t.Fatalf("anthropic discovered models = %+v", p.Models)
	}
	if p.Models[0].ContextWindow != defaultContextWindow || p.Models[0].MaxOutput != defaultMaxOutput {
		t.Fatalf("expected default limits, got %+v", p.Models[0])
	}
}

func TestOllamaDiscoveryUsesShowMetadata(t *testing.T) {
	var showCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"qwen3:8b","model":"qwen3:8b"},{"name":"llama3:latest","model":"llama3:latest"}]}`))
		case "/api/show":
			showCalls.Add(1)
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch body.Model {
			case "qwen3:8b":
				_, _ = w.Write([]byte(`{"model_info":{"qwen3.context_length":32768},"capabilities":["completion","tools","thinking"]}`))
			default:
				_, _ = w.Write([]byte(`{"model_info":{"llama.context_length":8192},"capabilities":["completion"]}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "models.yml")
	c, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := c.SaveProvider(ctx, model.ProviderSpec{
		ID: "oll", Name: "Ollama", APIType: "openai-compatible",
		Endpoint: srv.URL + "/v1", Discovery: "ollama",
	}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RefreshDiscovery(ctx, "oll"); err != nil {
		t.Fatalf("ollama discovery failed: %v", err)
	}
	if showCalls.Load() != 2 {
		t.Fatalf("/api/show calls = %d, want 2", showCalls.Load())
	}
	v, _ := c.View(ctx)
	p := findProviderView(t, v, "oll")
	if len(p.Models) != 2 {
		t.Fatalf("ollama models = %+v", p.Models)
	}
	var qwen, llama model.ModelSpec
	for _, m := range p.Models {
		switch m.ModelID {
		case "qwen3:8b":
			qwen = m
		case "llama3:latest":
			llama = m
		}
	}
	if qwen.ContextWindow != 32768 || strings.Join(qwen.ThinkingLevels, ",") != "off,low,medium,high" {
		t.Fatalf("qwen metadata = %+v", qwen)
	}
	if llama.ContextWindow != 8192 || llama.MaxOutput != 8192 || len(llama.ThinkingLevels) != 0 {
		t.Fatalf("llama metadata = %+v", llama)
	}
}

func TestProbeCapabilitiesExplicitAndDiscoveredModels(t *testing.T) {
	var detail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"disc"}]}`))
		case "/v1/models/disc":
			if !detail.Load() {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(`{"id":"disc","context_window":32000,"max_output":4096,"thinking_levels":["high"]}`))
		case "/v1/models/explicit":
			_, _ = w.Write([]byte(`{"id":"explicit","context_window":64000,"max_output":2048,"thinking_levels":["low","medium"]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "models.yml")
	c, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rev, err := c.SaveProvider(ctx, model.ProviderSpec{
		ID: "p1", Name: "P1", APIType: "openai-compatible",
		Endpoint: srv.URL + "/v1", Discovery: "openai-models-list",
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.SaveModel(ctx, "p1", model.ModelSpec{
		ModelID: "explicit", ContextWindow: 100000, MaxOutput: 5000,
	}, rev); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ProbeCapabilities(ctx, "p1", "missing"); !errors.Is(err, model.ErrCatalogNotFound) {
		t.Fatalf("probe missing model = %v, want ErrCatalogNotFound", err)
	}
	caps, err := c.ProbeCapabilities(ctx, "p1", "explicit")
	if err != nil {
		t.Fatalf("probe explicit failed: %v", err)
	}
	if caps.ContextWindow != 64000 || caps.MaxOutput != 2048 || strings.Join(caps.ThinkingLevels, ",") != "low,medium" || caps.Source != "probe" {
		t.Fatalf("probe caps = %+v", caps)
	}
	v, _ := c.View(ctx)
	p := findProviderView(t, v, "p1")
	if len(p.Models) != 1 || p.Models[0].ContextWindow != 100000 || p.Models[0].MaxOutput != 5000 || strings.Join(p.Models[0].ThinkingLevels, ",") != "low,medium" {
		t.Fatalf("explicit model after probe = %+v", p.Models)
	}

	if _, err := c.RefreshDiscovery(ctx, "p1"); err != nil {
		t.Fatal(err)
	}
	v, _ = c.View(ctx)
	p = findProviderView(t, v, "p1")
	var disc model.ModelSpec
	for _, m := range p.Models {
		if m.ModelID == "disc" {
			disc = m
		}
	}
	if disc.ContextWindow != defaultContextWindow || disc.MaxOutput != defaultMaxOutput || len(disc.ThinkingLevels) != 0 {
		t.Fatalf("discovered fallback defaults = %+v", disc)
	}
	detail.Store(true)
	caps, err = c.ProbeCapabilities(ctx, "p1", "disc")
	if err != nil || caps.ContextWindow != 32000 || caps.MaxOutput != 4096 || strings.Join(caps.ThinkingLevels, ",") != "high" {
		t.Fatalf("probe discovered = %+v err=%v", caps, err)
	}
	v, _ = c.View(ctx)
	p = findProviderView(t, v, "p1")
	for _, m := range p.Models {
		if m.ModelID == "disc" {
			disc = m
		}
	}
	if disc.ContextWindow != 32000 || disc.MaxOutput != 4096 || strings.Join(disc.ThinkingLevels, ",") != "high" {
		t.Fatalf("discovered model after probe = %+v", disc)
	}

	// Reloading a new catalog restores both probed results from cache.
	srv.Close()
	c2, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	v2, _ := c2.View(ctx)
	p2 := findProviderView(t, v2, "p1")
	if len(p2.Models) != 2 {
		t.Fatalf("restored models = %+v", p2.Models)
	}
	for _, m := range p2.Models {
		if m.ModelID == "explicit" && strings.Join(m.ThinkingLevels, ",") != "low,medium" {
			t.Fatalf("restored explicit capabilities = %+v", m)
		}
		if m.ModelID == "disc" && (m.ContextWindow != 32000 || strings.Join(m.ThinkingLevels, ",") != "high") {
			t.Fatalf("restored discovered capabilities = %+v", m)
		}
	}
}

func TestRemoveDiscoveredModelHideTombstone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"m1","context_window":1000,"max_output":100},{"id":"m2","context_window":1000,"max_output":100}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "models.yml")
	c, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := c.SaveProvider(ctx, model.ProviderSpec{
		ID: "p1", Name: "P1", APIType: "openai-compatible",
		Endpoint: srv.URL + "/v1", Discovery: "openai-models-list",
	}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RefreshDiscovery(ctx, "p1"); err != nil {
		t.Fatal(err)
	}
	imp, err := c.Impact(ctx, model.ModelRef{Provider: "p1", Model: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	rev, err := c.RemoveModel(ctx, model.ModelRef{Provider: "p1", Model: "m1"}, imp.Token)
	if err != nil {
		t.Fatalf("RemoveModel discovered failed: %v", err)
	}
	v, _ := c.View(ctx)
	if v.Revision != rev {
		t.Fatalf("revision = %d, want %d", v.Revision, rev)
	}
	p := findProviderView(t, v, "p1")
	if len(p.Models) != 1 || p.Models[0].ModelID != "m2" {
		t.Fatalf("models after hide = %+v", p.Models)
	}
	if _, _, ok := c.ResolveBinding("p1", "m1"); ok {
		t.Fatal("hidden discovered model must not resolve")
	}
	if _, err := c.RefreshDiscovery(ctx, "p1"); err != nil {
		t.Fatal(err)
	}
	v, _ = c.View(ctx)
	p = findProviderView(t, v, "p1")
	if len(p.Models) != 1 || p.Models[0].ModelID != "m2" {
		t.Fatalf("hidden tombstone lost after refresh: %+v", p.Models)
	}
	c2, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	v2, _ := c2.View(ctx)
	p2 := findProviderView(t, v2, "p1")
	if len(p2.Models) != 1 || p2.Models[0].ModelID != "m2" {
		t.Fatalf("hidden tombstone lost after cache reload: %+v", p2.Models)
	}
}

func TestDiscoveryCacheCorruptStaleAndValidation(t *testing.T) {
	var nowMu sync.Mutex
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			calls.Add(1)
			_, _ = w.Write([]byte(`{"data":[{"id":"m1","context_window":1000,"max_output":100}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "models.yml")
	cachePath := path + ".cache.json"
	if err := os.WriteFile(cachePath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := New(Config{Path: path, Protocols: testProtocols(), Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := c.SaveProvider(ctx, model.ProviderSpec{
		ID: "p1", Name: "P1", APIType: "openai-compatible",
		Endpoint: srv.URL + "/v1", Discovery: "openai-models-list",
	}, 1); err != nil {
		t.Fatal(err)
	}
	v, _ := c.View(ctx)
	if findProviderView(t, v, "p1").Discovery == nil {
		t.Fatal("configured discovery status missing")
	}
	if _, err := c.RefreshDiscovery(ctx, "p1"); err != nil {
		t.Fatalf("refresh after corrupt cache failed: %v", err)
	}
	v, _ = c.View(ctx)
	p := findProviderView(t, v, "p1")
	if p.Discovery == nil || !p.Discovery.Cached || p.Discovery.Stale || p.Discovery.FetchedAt.IsZero() {
		t.Fatalf("fresh discovery status = %+v", p.Discovery)
	}
	nowMu.Lock()
	now = now.Add(defaultDiscoveryTTL + time.Hour)
	nowMu.Unlock()
	v, _ = c.View(ctx)
	p = findProviderView(t, v, "p1")
	if p.Discovery == nil || !p.Discovery.Stale || len(p.Models) != 1 {
		t.Fatalf("stale discovery view = status %+v models %+v", p.Discovery, p.Models)
	}
	if _, err := c.RefreshDiscovery(ctx, "p1"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("discovery calls = %d, want 2", calls.Load())
	}
	// Discovery config validation and preservation.
	v, _ = c.View(ctx)
	if _, err := c.SaveProvider(ctx, model.ProviderSpec{
		ID: "p1", Name: "P1", APIType: "openai-compatible",
		Endpoint: srv.URL + "/v1", Discovery: "bogus",
	}, v.Revision); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("invalid discovery save = %v", err)
	}
	if _, err := c.SaveProvider(ctx, model.ProviderSpec{
		ID: "p2", Name: "P2", APIType: "demo", Discovery: "ollama",
	}, v.Revision); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("demo discovery save = %v", err)
	}
	revP2, err := c.SaveProvider(ctx, model.ProviderSpec{
		ID: "p2", Name: "P2", APIType: "openai-compatible",
		Endpoint: srv.URL + "/v1",
	}, v.Revision)
	if err != nil {
		t.Fatal(err)
	}
	// Update without Discovery preserves the existing discovery config.
	rev, err := c.SaveProvider(ctx, model.ProviderSpec{
		ID: "p1", Name: "P1 Renamed", APIType: "openai-compatible",
		Endpoint: srv.URL + "/v1",
	}, revP2)
	if err != nil {
		t.Fatal(err)
	}
	if rev == 0 {
		t.Fatal("expected updated revision")
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "discovery: openai-models-list") {
		t.Fatalf("discovery field lost on update:\n%s", raw)
	}

	// Error paths.
	if _, err := c.RefreshDiscovery(ctx, "missing"); !errors.Is(err, model.ErrCatalogNotFound) {
		t.Fatalf("refresh missing provider = %v", err)
	}
	if _, err := c.RefreshDiscovery(ctx, "p2"); !errors.Is(err, model.ErrDiscoveryUnavailable) {
		t.Fatalf("refresh without discovery = %v", err)
	}
	t.Setenv("DISC_MISSING_KEY", "")
	if _, err := c.SaveProvider(ctx, model.ProviderSpec{
		ID: "p3", Name: "P3", APIType: "openai-compatible",
		Endpoint: srv.URL + "/v1", EnvVar: "DISC_MISSING_KEY", Discovery: "openai-models-list",
	}, rev); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RefreshDiscovery(ctx, "p3"); !errors.Is(err, model.ErrDiscoveryUnavailable) {
		t.Fatalf("refresh missing key = %v", err)
	}
	// models.yml semantic validation rejects unknown discovery type.
	badYAML := "version: 1\nproviders:\n  - id: p1\n    name: P1\n    api_type: openai-compatible\n    endpoint: https://x.example/v1\n    discovery: bogus\n"
	badPath := filepath.Join(t.TempDir(), "models.yml")
	if err := os.WriteFile(badPath, []byte(badYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	bc, err := New(Config{Path: badPath, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	bv, _ := bc.View(ctx)
	if bv.LoadError == nil || bv.LoadError.Line != 7 {
		t.Fatalf("invalid discovery YAML LoadError = %+v", bv.LoadError)
	}
}

func TestGeminiModelDiscoveryUsesNativeListAndAPIKeyHeader(t *testing.T) {
	secret := "gemini-disc-secret"
	var gotKey atomic.Bool
	var gotBearer atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("x-goog-api-key") == secret {
			gotKey.Store(true)
		}
		if r.Header.Get("Authorization") != "" {
			gotBearer.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("pageToken") == "p2" {
			_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-flash","displayName":"Gemini 2.5 Flash","inputTokenLimit":1048576,"outputTokenLimit":65536,"supportedGenerationMethods":["generateContent"]}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-pro","displayName":"Gemini 2.5 Pro","inputTokenLimit":1048576,"outputTokenLimit":65536,"supportedGenerationMethods":["generateContent"]},{"name":"models/text-embedding-004","displayName":"Embedding","inputTokenLimit":2048,"outputTokenLimit":1,"supportedGenerationMethods":["embedContent"]}],"nextPageToken":"p2"}`))
	}))
	defer srv.Close()

	fp := &fakeProvider{}
	protos := append(defaultFactories(fp), model.ProtocolFactory{
		Info: model.ProtocolInfo{APIType: "gemini", DisplayName: "Gemini"},
		New: func(_ context.Context, _ model.ProviderSpec, targets []model.TargetDescriptor, _ model.AuthResolver) (model.ProviderBinding, error) {
			return model.ProviderBinding{Provider: fp, Targets: append([]model.TargetDescriptor(nil), targets...)}, nil
		},
	})
	path := filepath.Join(t.TempDir(), "models.yml")
	c, err := New(Config{Path: path, Protocols: protos, Auth: envTestAuth{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GEM_DISC_KEY", secret)
	ctx := context.Background()
	if _, err := c.SaveProvider(ctx, model.ProviderSpec{
		ID: "gem", Name: "Gemini", APIType: "gemini",
		Endpoint: srv.URL + "/v1beta", EnvVar: "GEM_DISC_KEY", Discovery: "gemini-models-list",
	}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RefreshDiscovery(ctx, "gem"); err != nil {
		t.Fatalf("gemini discovery: %v", err)
	}
	if !gotKey.Load() || gotBearer.Load() {
		t.Fatalf("gemini discovery auth headers: x-goog=%v bearer=%v", gotKey.Load(), gotBearer.Load())
	}
	v, err := c.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := findProviderView(t, v, "gem")
	if len(p.Models) != 2 || p.Models[0].ModelID != "gemini-2.5-flash" || p.Models[1].ModelID != "gemini-2.5-pro" {
		t.Fatalf("gemini models = %+v", p.Models)
	}
	if p.Models[0].Name != "Gemini 2.5 Flash" || p.Models[0].ContextWindow != 1048576 || p.Models[0].MaxOutput != 65536 {
		t.Fatalf("gemini model capabilities = %+v", p.Models[0])
	}
}
