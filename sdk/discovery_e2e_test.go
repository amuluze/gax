package sdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/amu/gax/sdk"

	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

const (
	discoveryProviderID = "pd"
	discoveryKeyEnv     = "GAX_DISCOVERY_E2E_KEY"
	discoveryKey        = "disc-e2e-secret"
	discoveryDefaultID  = "disc-default" // list row without metadata -> 128000/8192 defaults
	discoveryWideID     = "disc-wide"    // list row advertising a window
	discoveryWideWindow = 64000
)

// discoveryFake is an OpenAI-compatible fake serving both the model list and
// chat completions. Detail probes 404 until `detail` is set; the list returns
// 500 once `fail` is set.
type discoveryFake struct {
	mu       sync.Mutex
	listHits atomic.Int32
	chatHits atomic.Int32
	detail   atomic.Bool
	fail     atomic.Bool
	auth     []string
	models   []string
}

func (f *discoveryFake) handler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	f.mu.Lock()
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
		f.listHits.Add(1)
		if f.fail.Load() {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[
			{"id":"` + discoveryWideID + `","context_window":` + itoa(discoveryWideWindow) + `,"max_output":4096,"thinking_levels":["low","high"]},
			{"id":"` + discoveryDefaultID + `"}
		]}`))
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/models/"):
		if !f.detail.Load() || r.URL.Path != "/v1/models/"+discoveryDefaultID {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"id":"` + discoveryDefaultID + `","context_window":200000,"max_output":8192,"thinking_levels":["medium"]}`))
	case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
		f.chatHits.Add(1)
		var body struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !body.Stream {
			http.Error(w, "expected stream", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.models = append(f.models, body.Model)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(openAITextSSE("discovery pong")))
	default:
		http.NotFound(w, r)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func discoveryChatModels(f *discoveryFake) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.models...)
}

// newDiscoveryRuntime starts the fake, opens a runtime on a fresh data dir and
// registers a credential-protected provider with discovery and no explicit models.
func newDiscoveryRuntime(t *testing.T, dir string) (sdk.Runtime, *discoveryFake, string, string) {
	t.Helper()
	fake := &discoveryFake{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(srv.Close)
	t.Setenv(discoveryKeyEnv, discoveryKey)
	r, err := sdk.New(t.Context(), sdk.Options{DataDir: dir, Auth: testEnvAuth{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	if _, err := r.Providers().SaveProvider(t.Context(), model.ProviderSpec{
		ID: discoveryProviderID, Name: "Discovered", APIType: "openai-compatible",
		Endpoint: srv.URL + "/v1", EnvVar: discoveryKeyEnv, Discovery: "openai-models-list",
	}, 1); err != nil {
		t.Fatal(err)
	}
	return r, fake, filepath.Join(dir, "models.yml"), filepath.Join(dir, "models.yml.cache.json")
}

func discoveryProviderView(t *testing.T, v model.CatalogView) model.CatalogProvider {
	t.Helper()
	for _, p := range v.Providers {
		if p.Spec.ID == discoveryProviderID {
			return p
		}
	}
	t.Fatalf("provider %q missing from catalog view: %+v", discoveryProviderID, v.Providers)
	return model.CatalogProvider{}
}

func discoveryModel(t *testing.T, p model.CatalogProvider, id string) model.ModelSpec {
	t.Helper()
	for _, m := range p.Models {
		if m.ModelID == id {
			return m
		}
	}
	t.Fatalf("model %q missing from provider models: %+v", id, p.Models)
	return model.ModelSpec{}
}

func TestDiscoveryRefreshPublishesCachedDiscoveredModels(t *testing.T) {
	ctx := t.Context()
	r, fake, modelsPath, cachePath := newDiscoveryRuntime(t, t.TempDir())
	v, err := r.Providers().View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := discoveryProviderView(t, v)
	if len(p.Models) != 0 || p.Discovery == nil || p.Discovery.Cached || !p.Discovery.Stale || p.Discovery.Type != "openai-models-list" {
		t.Fatalf("pre-refresh view: models=%+v discovery=%+v", p.Models, p.Discovery)
	}
	before, err := os.ReadFile(modelsPath)
	if err != nil {
		t.Fatal(err)
	}

	v, err = r.Providers().RefreshDiscovery(ctx, discoveryProviderID)
	if err != nil {
		t.Fatalf("RefreshDiscovery: %v", err)
	}
	if fake.listHits.Load() != 1 {
		t.Fatalf("list hits = %d, want 1", fake.listHits.Load())
	}
	p = discoveryProviderView(t, v)
	if len(p.Models) != 2 || discoveryModel(t, p, discoveryDefaultID).ContextWindow != 128000 || discoveryModel(t, p, discoveryDefaultID).MaxOutput != 8192 {
		t.Fatalf("discovered models: %+v", p.Models)
	}
	if wide := discoveryModel(t, p, discoveryWideID); wide.ContextWindow != discoveryWideWindow || wide.MaxOutput != 4096 || strings.Join(wide.ThinkingLevels, ",") != "low,high" || !strings.HasPrefix(wide.TargetID, discoveryProviderID+"/"+discoveryWideID+"@") {
		t.Fatalf("advertised-window model: %+v", wide)
	}
	if st := p.Discovery; st == nil || !st.Cached || st.Stale || st.Type != "openai-models-list" || st.FetchedAt.IsZero() || !st.ExpiresAt.After(st.FetchedAt) {
		t.Fatalf("discovery status after refresh: %+v", st)
	}
	// A fresh View reflects the published catalog without another fetch.
	v2, err := r.Providers().View(ctx)
	if err != nil || v2.Revision != v.Revision || len(discoveryProviderView(t, v2).Models) != 2 || fake.listHits.Load() != 1 {
		t.Fatalf("published view mismatch: rev %v→%v err=%v listHits=%d", v.Revision, v2.Revision, err, fake.listHits.Load())
	}
	// Discovery metadata lives in the sidecar cache (source=discovery), never in models.yml.
	after, err := os.ReadFile(modelsPath)
	if err != nil || string(after) != string(before) || strings.Contains(string(after), discoveryDefaultID) {
		t.Fatalf("models.yml changed by discovery: %s", after)
	}
	raw, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("cache file not written: %v", err)
	}
	var cache struct {
		Providers map[string]struct {
			DiscoveryType string `json:"discovery_type"`
			Capabilities  map[string]struct {
				ContextWindow int    `json:"context_window"`
				Source        string `json:"source"`
			} `json:"capabilities"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(raw, &cache); err != nil {
		t.Fatal(err)
	}
	entry, ok := cache.Providers[discoveryProviderID]
	if !ok || entry.DiscoveryType != "openai-models-list" {
		t.Fatalf("cache entry: %+v", entry)
	}
	if c := entry.Capabilities[discoveryDefaultID]; c.Source != "discovery" || c.ContextWindow != 0 {
		t.Fatalf("default model capability in cache: %+v", c)
	}
	if c := entry.Capabilities[discoveryWideID]; c.Source != "discovery" || c.ContextWindow != discoveryWideWindow {
		t.Fatalf("wide model capability in cache: %+v", c)
	}
	fake.mu.Lock()
	auth := append([]string(nil), fake.auth...)
	fake.mu.Unlock()
	if len(auth) != 2 || auth[0] != "Bearer "+discoveryKey || auth[1] != "Bearer "+discoveryKey {
		t.Fatalf("discovery requests not authenticated with env credential: %q", auth)
	}
}

func TestDiscoverySecondRuntimeServesCacheWithoutNetwork(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	r1, fake, _, cachePath := newDiscoveryRuntime(t, dir)
	if _, err := r1.Providers().RefreshDiscovery(ctx, discoveryProviderID); err != nil {
		t.Fatal(err)
	}
	if err := r1.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(cachePath); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("cache file stat=%v err=%v, want 0600", st, err)
	}
	hits := fake.listHits.Load()
	fake.fail.Store(true) // any network fetch would now fail the test

	r2, err := sdk.New(ctx, sdk.Options{DataDir: dir, Auth: testEnvAuth{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close(context.Background())
	v, err := r2.Providers().View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := discoveryProviderView(t, v)
	m := discoveryModel(t, p, discoveryDefaultID)
	if m.ContextWindow != 128000 || m.MaxOutput != 8192 || !strings.HasPrefix(m.TargetID, discoveryProviderID+"/"+discoveryDefaultID+"@") {
		t.Fatalf("cached model from second runtime: %+v", m)
	}
	if wide := discoveryModel(t, p, discoveryWideID); wide.ContextWindow != discoveryWideWindow || strings.Join(wide.ThinkingLevels, ",") != "low,high" {
		t.Fatalf("cached wide model from second runtime: %+v", wide)
	}
	if st := p.Discovery; st == nil || !st.Cached || st.Stale {
		t.Fatalf("second runtime discovery status: %+v", st)
	}
	if fake.listHits.Load() != hits {
		t.Fatalf("second runtime fetched the model list: hits %d → %d", hits, fake.listHits.Load())
	}
	// The cached model is routable: a session on the second runtime resolves a target.
	sess, err := r2.Open(ctx, sdk.OpenOptions{CWD: dir, Interactive: true, Model: discoveryProviderID + "/" + discoveryDefaultID})
	if err != nil {
		t.Fatalf("Open on cached discovered model: %v", err)
	}
	defer sess.Close(context.Background())
	snap, err := sess.Observer().Snapshot(ctx)
	if err != nil || snap.Model.Provider != discoveryProviderID || snap.Model.Model != discoveryDefaultID || snap.TargetID == "" || snap.TargetConfirmed {
		t.Fatalf("snapshot: %+v err=%v", snap, err)
	}
}

func TestDiscoverySessionRoutesAndReportsWindow(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	r, fake, _, _ := newDiscoveryRuntime(t, dir)
	if _, err := r.Providers().RefreshDiscovery(ctx, discoveryProviderID); err != nil {
		t.Fatal(err)
	}
	sess, err := r.Open(ctx, sdk.OpenOptions{CWD: dir, Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(context.Background())
	if _, err := sess.Config().SetModel(ctx, session.ModelSelection{Provider: discoveryProviderID, Model: discoveryDefaultID}); err != nil {
		t.Fatalf("SetModel to discovered model: %v", err)
	}
	snap, err := sess.Observer().Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Model.Provider != discoveryProviderID || snap.Model.Model != discoveryDefaultID || !strings.HasPrefix(snap.TargetID, discoveryProviderID+"/"+discoveryDefaultID+"@") || snap.TargetConfirmed {
		t.Fatalf("after SetModel: model=%+v target=%q confirmed=%v", snap.Model, snap.TargetID, snap.TargetConfirmed)
	}
	if snap.Context.Known {
		t.Fatalf("context usage known before any run: %+v", snap.Context)
	}
	// Unconfirmed target: run fails locally without reaching the chat endpoint.
	rec, err := sess.Control().Submit(ctx, session.Input{ID: "d1", Route: session.Prompt, Text: "before confirm"})
	if err != nil {
		t.Fatal(err)
	}
	ur, err := sess.Control().WaitRun(ctx, rec.Run)
	if err != nil || ur.Outcome != session.RunFailed || ur.Reason != "target_unconfirmed" || fake.chatHits.Load() != 0 {
		t.Fatalf("unconfirmed run: %+v err=%v chatHits=%d", ur, err, fake.chatHits.Load())
	}
	if _, err := sess.Config().ConfirmTarget(ctx, snap.TargetID); err != nil {
		t.Fatal(err)
	}
	snap, err = sess.Observer().Snapshot(ctx)
	if err != nil || !snap.TargetConfirmed || !strings.HasPrefix(snap.TargetID, discoveryProviderID+"/"+discoveryDefaultID+"@") {
		t.Fatalf("after confirm: target=%q confirmed=%v err=%v", snap.TargetID, snap.TargetConfirmed, err)
	}
	res := submitAndWait(t, sess, "d2", "hello discovered model")
	if res.Outcome != session.RunCompleted {
		t.Fatalf("run on discovered model: %+v", res)
	}
	if models := discoveryChatModels(fake); len(models) != 1 || models[0] != discoveryDefaultID {
		t.Fatalf("chat requests carried models %q, want [%q]", models, discoveryDefaultID)
	}
	snap, err = sess.Observer().Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Context.Known || snap.Context.WindowTokens != 128000 || snap.Context.InputTokens != 10 || snap.Context.OutputTokens != 3 {
		t.Fatalf("context usage after run: %+v", snap.Context)
	}
	if snap.State != session.StateIdle {
		t.Fatalf("session state after completed run: %q", snap.State)
	}
}

func TestDiscoveryProbeUpdatesViewWithoutTouchingModelsFileS12(t *testing.T) {
	ctx := t.Context()
	r, fake, modelsPath, _ := newDiscoveryRuntime(t, t.TempDir())
	if _, err := r.Providers().RefreshDiscovery(ctx, discoveryProviderID); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(modelsPath)
	if err != nil {
		t.Fatal(err)
	}
	// Detail endpoint absent -> probe reports unavailable and leaves the view alone.
	if _, err := r.Providers().ProbeCapabilities(ctx, discoveryProviderID, discoveryDefaultID); !errors.Is(err, model.ErrDiscoveryUnavailable) {
		t.Fatalf("probe without detail endpoint err = %v, want ErrDiscoveryUnavailable", err)
	}
	if _, err := r.Providers().ProbeCapabilities(ctx, discoveryProviderID, "nope"); !errors.Is(err, model.ErrCatalogNotFound) {
		t.Fatalf("probe unknown model err = %v, want ErrCatalogNotFound", err)
	}
	fake.detail.Store(true)
	caps, err := r.Providers().ProbeCapabilities(ctx, discoveryProviderID, discoveryDefaultID)
	if err != nil {
		t.Fatal(err)
	}
	if caps.ContextWindow != 200000 || caps.MaxOutput != 8192 || strings.Join(caps.ThinkingLevels, ",") != "medium" || caps.Source != "probe" || caps.ProbedAt.IsZero() {
		t.Fatalf("probe caps: %+v", caps)
	}
	v, err := r.Providers().View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m := discoveryModel(t, discoveryProviderView(t, v), discoveryDefaultID); m.ContextWindow != 200000 || m.MaxOutput != 8192 || strings.Join(m.ThinkingLevels, ",") != "medium" {
		t.Fatalf("view after probe: %+v", m)
	}
	if wide := discoveryModel(t, discoveryProviderView(t, v), discoveryWideID); wide.ContextWindow != discoveryWideWindow {
		t.Fatalf("probe leaked into sibling model: %+v", wide)
	}
	after, err := os.ReadFile(modelsPath)
	if err != nil || string(after) != string(before) {
		t.Fatalf("ProbeCapabilities modified models.yml:\n%s", after)
	}
	if fake.listHits.Load() != 1 || fake.chatHits.Load() != 0 {
		t.Fatalf("unexpected traffic: list=%d chat=%d", fake.listHits.Load(), fake.chatHits.Load())
	}
}
