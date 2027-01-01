package sdk_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/auth"
	"github.com/amu/gax/sdk/model"
)

func TestDefaultRuntimeUsesEncryptedSQLiteCredentialsAndIgnoresEnv(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	const envName = "GAX_SQLITE_DEFAULT_KEY"
	const secret = "sk-sqlite-runtime-secret-5566"
	t.Setenv(envName, "env-must-be-ignored")

	var mu sync.Mutex
	var authHeaders []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"M3-Test","name":"M3 Test","context_window":128000,"max_output":4096}]}`))
	}))
	defer srv.Close()

	r, err := sdk.New(ctx, sdk.Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	rev, err := r.Providers().SaveProvider(ctx, model.ProviderSpec{
		ID: "p1", Name: "P1", APIType: "openai-compatible", Endpoint: srv.URL + "/v1",
		EnvVar: envName, Discovery: "openai-models-list",
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	_ = rev
	v, err := r.Providers().View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v.Providers[0].KeyState != model.KeyMissing {
		t.Fatalf("environment variable must not satisfy KeyState, got %q", v.Providers[0].KeyState)
	}
	if _, err := r.Providers().RefreshDiscovery(ctx, "p1"); err == nil {
		t.Fatal("discovery must fail without a stored key even when env is set")
	}
	if err := r.Providers().SaveProviderKey(ctx, "p1", secret); err != nil {
		t.Fatalf("SaveProviderKey: %v", err)
	}
	// KeyState flips immediately and discovery uses the stored key.
	v, err = r.Providers().View(ctx)
	if err != nil || v.Providers[0].KeyState != model.KeySet {
		t.Fatalf("KeyState after save = %+v, %v", v.Providers, err)
	}
	if _, err := r.Providers().RefreshDiscovery(ctx, "p1"); err != nil {
		t.Fatalf("RefreshDiscovery with stored key: %v", err)
	}
	mu.Lock()
	if len(authHeaders) != 1 || authHeaders[0] != "Bearer "+secret {
		t.Fatalf("auth header = %v", authHeaders)
	}
	mu.Unlock()

	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, auth.CredentialDBFilename)
	keyPath := filepath.Join(dir, auth.CredentialKeyFilename)
	raw, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("credential DB missing in data dir: %v", err)
	}
	if !bytes.HasPrefix(raw, []byte("SQLite format 3\x00")) {
		t.Fatal("credential DB is not SQLite")
	}
	if bytes.Contains(raw, []byte(secret)) {
		t.Fatal("plaintext API key present in credential DB")
	}
	if info, err := os.Stat(keyPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("credential key file stat = %v, %v", info, err)
	}

	// Restart: new runtime in the same data dir resolves the persisted key
	// without any environment variable.
	r2, err := sdk.New(ctx, sdk.Options{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close(context.Background())
	v2, err := r2.Providers().View(ctx)
	if err != nil || len(v2.Providers) != 1 || v2.Providers[0].KeyState != model.KeySet {
		t.Fatalf("reopened KeyState = %+v, %v", v2.Providers, err)
	}
	if _, err := r2.Providers().RefreshDiscovery(ctx, "p1"); err != nil {
		t.Fatalf("RefreshDiscovery after restart: %v", err)
	}
	mu.Lock()
	if len(authHeaders) != 2 || authHeaders[1] != "Bearer "+secret {
		t.Fatalf("auth header after restart = %v", authHeaders)
	}
	mu.Unlock()
}
