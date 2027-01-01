package catalog

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/amu/gax/sdk/auth"
	"github.com/amu/gax/sdk/model"
)

type testCredentialStore struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *testCredentialStore) Get(_ context.Context, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[key]
	if !ok {
		return "", auth.ErrNotFound
	}
	return v, nil
}

func (s *testCredentialStore) Set(_ context.Context, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key] = value
	return nil
}

func TestSaveProviderKeyPersistsToCredentialStoreNotModelsYml(t *testing.T) {
	secret := "sk-stored-secret-9988"
	store := &testCredentialStore{m: map[string]string{}}
	resolver := auth.New(auth.Options{Store: store})
	var authHeader string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authHeader = r.Header.Get("Authorization")
		mu.Unlock()
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"m1","name":"M1","context_window":8192,"max_output":1024}]}`))
	}))
	defer srv.Close()

	path := filepath.Join(t.TempDir(), "models.yml")
	c, err := New(Config{Path: path, Protocols: testProtocols(), Auth: resolver})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rev, err := c.SaveProvider(ctx, model.ProviderSpec{
		ID: "p1", Name: "P1", APIType: "openai-compatible", Endpoint: srv.URL + "/v1",
		EnvVar: "STORED_KEY", Discovery: "openai-models-list",
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	v, err := c.View(ctx)
	if err != nil || findProviderView(t, v, "p1").KeyState != model.KeyMissing {
		t.Fatalf("initial key state = %+v err=%v", v, err)
	}
	if err := c.SaveProviderKey(ctx, "p1", secret); err != nil {
		t.Fatalf("SaveProviderKey: %v", err)
	}
	v, err = c.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := findProviderView(t, v, "p1").KeyState; got != model.KeySet {
		t.Fatalf("key state after save = %q, want KeySet (no restart)", got)
	}
	if v.Revision != rev {
		t.Fatalf("credential save must not change CatalogRevision: %d != %d", v.Revision, rev)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatal("secret must never be written to models.yml")
	}
	// Discovery now resolves the stored key and sends it to the provider.
	if _, err := c.RefreshDiscovery(ctx, "p1"); err != nil {
		t.Fatalf("RefreshDiscovery with stored key: %v", err)
	}
	mu.Lock()
	gotHeader := authHeader
	mu.Unlock()
	if gotHeader != "Bearer "+secret {
		t.Fatalf("discovery Authorization = %q", gotHeader)
	}
	v, _ = c.View(ctx)
	if p := findProviderView(t, v, "p1"); len(p.Models) != 1 || p.Models[0].ModelID != "m1" {
		t.Fatalf("discovered models = %+v", p.Models)
	}

	// Validation and missing-store errors.
	if err := c.SaveProviderKey(ctx, "p1", "   "); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("empty key err = %v", err)
	}
	if err := c.SaveProviderKey(ctx, "p1", "bad\nkey"); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("control key err = %v", err)
	}
	if err := c.SaveProviderKey(ctx, "missing", "sk"); !errors.Is(err, model.ErrCatalogNotFound) {
		t.Fatalf("missing provider err = %v", err)
	}

	// A provider without an env var (for example Demo) needs no key.
	rev2, _ := c.SaveProvider(ctx, model.ProviderSpec{ID: "demo2", Name: "Demo", APIType: "demo"}, v.Revision)
	_ = rev2
	if err := c.SaveProviderKey(ctx, "demo2", "sk"); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("keyless provider err = %v", err)
	}

	// Catalog without an APIKeyStore-capable resolver rejects key writes cleanly.
	path2 := filepath.Join(t.TempDir(), "models.yml")
	c2, err := New(Config{Path: path2, Protocols: testProtocols()})
	if err != nil {
		t.Fatal(err)
	}
	rev3, err := c2.SaveProvider(ctx, model.ProviderSpec{
		ID: "p2", Name: "P2", APIType: "openai-compatible", Endpoint: "https://example.com/v1", EnvVar: "ENV_ONLY_KEY",
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	_ = rev3
	if err := c2.SaveProviderKey(ctx, "p2", "sk"); !errors.Is(err, model.ErrCredentialStoreUnavailable) {
		t.Fatalf("missing store err = %v", err)
	}
}
