package catalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/amu/gax/sdk/model"
)

// TestReloadPicksUpDiscoveryCacheRefreshedByAnotherInstance pins that Reload
// re-reads models.yml.cache.json: a catalog instance that loaded an empty
// cache adopts the discovery results another instance on the same models.yml
// wrote, without any network call of its own, and keeps adopting later
// refreshes. Unchanged bytes and cache keep the fast path (same live
// provider instance, so TargetID stays stable).
func TestReloadPicksUpDiscoveryCacheRefreshedByAnotherInstance(t *testing.T) {
	var listHits atomic.Int32
	extra := atomic.Bool{} // when set, the list also advertises m3
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			listHits.Add(1)
			if extra.Load() {
				_, _ = w.Write([]byte(`{"data":[{"id":"m1","context_window":64000,"max_output":4096},{"id":"m2"},{"id":"m3"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"m1","context_window":64000,"max_output":4096},{"id":"m2"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	path := filepath.Join(t.TempDir(), "models.yml")
	ctx := context.Background()
	// The observer instance exists before any discovery happened.
	observer, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	writer, err := New(Config{Path: path, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.SaveProvider(ctx, model.ProviderSpec{
		ID: "p1", Name: "P1", APIType: "openai-compatible",
		Endpoint: srv.URL + "/v1", Discovery: "openai-models-list",
	}, 1); err != nil {
		t.Fatal(err)
	}
	// The observer learns models.yml (provider without explicit models) but
	// has not seen any discovery cache yet.
	if _, err := observer.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	v, err := observer.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p := findProviderView(t, v, "p1"); len(p.Models) != 0 {
		t.Fatalf("observer before any discovery = %+v", p.Models)
	}
	if _, err := writer.RefreshDiscovery(ctx, "p1"); err != nil {
		t.Fatalf("RefreshDiscovery: %v", err)
	}
	if listHits.Load() != 1 {
		t.Fatalf("list hits after refresh = %d, want 1", listHits.Load())
	}

	// The observer still holds the empty cache from its last Reload.
	v, err = observer.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p := findProviderView(t, v, "p1"); len(p.Models) != 0 {
		t.Fatalf("observer must not see the cache before Reload: %+v", p.Models)
	}
	if _, err := observer.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	v, err = observer.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p := findProviderView(t, v, "p1")
	if len(p.Models) != 2 || p.Models[0].ModelID != "m1" || p.Models[0].ContextWindow != 64000 {
		t.Fatalf("observer after Reload = %+v", p.Models)
	}
	if p.Discovery == nil || !p.Discovery.Cached || p.Discovery.Stale {
		t.Fatalf("observer discovery status after Reload = %+v", p.Discovery)
	}
	if listHits.Load() != 1 {
		t.Fatalf("Reload must adopt the cache without a network fetch: hits=%d", listHits.Load())
	}
	if _, _, ok := observer.ResolveBinding("p1", "m1"); !ok {
		t.Fatal("discovered model must be routable after Reload")
	}

	// A later refresh by the writer is adopted by the next Reload as well.
	extra.Store(true)
	if _, err := writer.RefreshDiscovery(ctx, "p1"); err != nil {
		t.Fatal(err)
	}
	if _, err := observer.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	v, _ = observer.View(ctx)
	if p := findProviderView(t, v, "p1"); len(p.Models) != 3 || p.Models[2].ModelID != "m3" {
		t.Fatalf("observer after second Reload = %+v", p.Models)
	}
	if listHits.Load() != 2 {
		t.Fatalf("only the writer may fetch: hits=%d", listHits.Load())
	}

	// Unchanged bytes and cache: the live binding instance is kept.
	_, descBefore, _ := observer.ResolveBinding("p1", "m1")
	if _, err := observer.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	_, descAfter, _ := observer.ResolveBinding("p1", "m1")
	if model.ComputeTargetID(descBefore) != model.ComputeTargetID(descAfter) || descBefore.Generation != descAfter.Generation {
		t.Fatalf("fast path must keep the binding stable: %+v → %+v", descBefore, descAfter)
	}
	if listHits.Load() != 2 {
		t.Fatalf("no-op Reload must not fetch: hits=%d", listHits.Load())
	}
}
