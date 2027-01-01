package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/sdk/model"
)

type memStore struct {
	mu sync.Mutex
	m  map[string]string
}

func newMemStore(values map[string]string) *memStore {
	cp := make(map[string]string, len(values))
	for k, v := range values {
		cp[k] = v
	}
	return &memStore{m: cp}
}

func (m *memStore) Get(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.m[key]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (m *memStore) Set(ctx context.Context, key, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.m[key] = value
	return nil
}

func (m *memStore) raw(key string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.m[key]
}

func TestResolverStoredStaticSecretsAndIgnoresEnv(t *testing.T) {
	store := newMemStore(map[string]string{
		"env:GAX_AUTH_KEY": "stored-token",
		"env:GAX_ENV_WINS": "store-wins",
		"acct:header":      `{"kind":"header","name":"x-auth","value":"header-secret"}`,
		"acct:bearer":      `{"kind":"bearer","value":"bearer-secret"}`,
		"acct:badjson":     `{broken`,
		"acct:empty":       `{}`,
	})
	t.Setenv("GAX_ENV_KEY", "env-secret")
	t.Setenv("GAX_ENV_WINS", "env-loser")
	r := New(Options{Store: store})

	// Environment variables are never consulted: missing store row fails auth
	// even when the legacy env: label matches a populated variable.
	_, err := r.Resolve(t.Context(), model.TargetDescriptor{CredentialSource: "env:GAX_ENV_KEY"})
	var me *model.Error
	if !errors.As(err, &me) || me.Category != model.ErrorAuth {
		t.Fatalf("env must be ignored, got %+v %v", err, err)
	}
	cred, err := r.Resolve(t.Context(), model.TargetDescriptor{CredentialSource: "env:GAX_ENV_WINS"})
	if err != nil || cred.Source != "env:GAX_ENV_WINS" || cred.Kind != "api-key" || cred.Value != "store-wins" {
		t.Fatalf("stored env-label value should win: %+v %v", cred, err)
	}
	cred, err = r.Resolve(t.Context(), model.TargetDescriptor{CredentialSource: "env:GAX_AUTH_KEY"})
	if err != nil || cred.Source != "env:GAX_AUTH_KEY" || cred.Kind != "api-key" || cred.Value != "stored-token" {
		t.Fatalf("stored env fallback: %+v %v", cred, err)
	}
	cred, err = r.Resolve(t.Context(), model.TargetDescriptor{CredentialSource: "acct:header"})
	if err != nil || cred.Kind != "header" || cred.Name != "x-auth" || cred.Value != "header-secret" {
		t.Fatalf("header secret: %+v %v", cred, err)
	}
	cred, err = r.Resolve(t.Context(), model.TargetDescriptor{CredentialSource: "acct:bearer"})
	if err != nil || cred.Kind != "bearer" || cred.Value != "bearer-secret" {
		t.Fatalf("bearer secret: %+v %v", cred, err)
	}
	cred, err = r.Resolve(t.Context(), model.TargetDescriptor{CredentialSource: "none"})
	if err != nil || cred.Source != "none" || cred.Value != "" || cred.Kind != "" {
		t.Fatalf("none: %+v %v", cred, err)
	}
	cred, err = r.Resolve(t.Context(), model.TargetDescriptor{CredentialSource: ""})
	if err != nil || cred.Source != "none" {
		t.Fatalf("empty source: %+v %v", cred, err)
	}

	for _, src := range []string{"env:GAX_MISSING_1E", "acct:missing", "acct:badjson", "acct:empty", "keyring:x", "env:", "acct: "} {
		_, err := r.Resolve(t.Context(), model.TargetDescriptor{CredentialSource: src})
		var me *model.Error
		if !errors.As(err, &me) || me.Category != model.ErrorAuth || me.Replayable || me.Attempts != 0 {
			t.Fatalf("source %q: err=%#v %v", src, err, err)
		}
		if strings.Contains(err.Error(), "stored-token") || strings.Contains(err.Error(), "header-secret") || strings.Contains(err.Error(), "bearer-secret") {
			t.Fatalf("source %q leaked secret in error: %v", src, err)
		}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.Resolve(canceled, model.TargetDescriptor{CredentialSource: "env:GAX_ENV_KEY"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled resolve: %v", err)
	}
}

func TestResolverOAuthRefreshAndPersistence(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	var clock atomic.Pointer[time.Time]
	clock.Store(&now)
	var calls atomic.Int32
	var mu sync.Mutex
	var forms []map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/token" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		form := map[string]string{}
		for k := range r.PostForm {
			form[k] = r.PostForm.Get(k)
		}
		mu.Lock()
		forms = append(forms, form)
		mu.Unlock()
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":"access-%d","refresh_token":"refresh-%d","token_type":"Bearer","expires_in":3600}`, n, n)
	}))
	defer srv.Close()

	store := newMemStore(nil)
	initial := Secret{
		AccessToken:  "old-access",
		RefreshToken: "refresh-0",
		ExpiresAt:    now.Add(-time.Minute),
		TokenURL:     srv.URL + "/token",
		ClientID:     "client-id",
		ClientSecret: "client-secret",
		Scope:        "read:models",
	}
	encoded, _ := json.Marshal(initial)
	_ = store.Set(t.Context(), "acct:work", string(encoded))
	r := New(Options{Store: store, Now: func() time.Time { return *clock.Load() }, RefreshSkew: 2 * time.Minute})

	target := model.TargetDescriptor{CredentialSource: "acct:work"}
	cred, err := r.Resolve(t.Context(), target)
	if err != nil || cred.Source != "acct:work" || cred.Kind != "bearer" || cred.Value != "access-1" {
		t.Fatalf("first refresh: %+v %v", cred, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("token calls = %d", calls.Load())
	}
	mu.Lock()
	firstForm := forms[0]
	mu.Unlock()
	for k, want := range map[string]string{
		"grant_type": "refresh_token", "refresh_token": "refresh-0", "client_id": "client-id",
		"client_secret": "client-secret", "scope": "read:models",
	} {
		if firstForm[k] != want {
			t.Fatalf("form[%s] = %q want %q", k, firstForm[k], want)
		}
	}
	stored, ok := parseSecret(store.raw("acct:work"))
	if !ok || stored.AccessToken != "access-1" || stored.RefreshToken != "refresh-1" || !stored.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("persisted secret: %+v", stored)
	}

	cred, err = r.Resolve(t.Context(), target)
	if err != nil || cred.Value != "access-1" || calls.Load() != 1 {
		t.Fatalf("cached valid token: %+v %v calls=%d", cred, err, calls.Load())
	}

	later := now.Add(2 * time.Hour)
	clock.Store(&later)
	cred, err = r.Resolve(t.Context(), target)
	if err != nil || cred.Value != "access-2" || calls.Load() != 2 {
		t.Fatalf("second refresh: %+v %v calls=%d", cred, err, calls.Load())
	}
	mu.Lock()
	secondForm := forms[1]
	mu.Unlock()
	if secondForm["refresh_token"] != "refresh-1" {
		t.Fatalf("rotated refresh token not used: %+v", secondForm)
	}
	stored, _ = parseSecret(store.raw("acct:work"))
	if stored.AccessToken != "access-2" || stored.RefreshToken != "refresh-2" || !stored.ExpiresAt.Equal(later.Add(time.Hour)) {
		t.Fatalf("persisted second secret: %+v", stored)
	}
}

func TestResolverOAuthRefreshFailureSanitized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"refresh-secret-xyz"}`))
	}))
	defer srv.Close()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	secret, _ := json.Marshal(Secret{
		AccessToken: "expired-secret-access", RefreshToken: "refresh-super-secret",
		ExpiresAt: now.Add(-time.Hour), TokenURL: srv.URL, ClientID: "cid",
	})
	store := newMemStore(map[string]string{"acct:work": string(secret)})
	r := New(Options{Store: store, Now: func() time.Time { return now }})
	_, err := r.Resolve(t.Context(), model.TargetDescriptor{CredentialSource: "acct:work"})
	var me *model.Error
	if !errors.As(err, &me) || me.Category != model.ErrorAuth || me.Replayable || me.Attempts != 0 {
		t.Fatalf("refresh failure: %#v %v", err, err)
	}
	for _, leaked := range []string{"refresh-super-secret", "refresh-secret-xyz", "expired-secret-access", srv.URL} {
		if strings.Contains(err.Error(), leaked) {
			t.Fatalf("error leaked %q: %v", leaked, err)
		}
	}

	expiredNoRefresh, _ := json.Marshal(Secret{AccessToken: "expired", ExpiresAt: now.Add(-time.Minute)})
	store2 := newMemStore(map[string]string{"acct:no-refresh": string(expiredNoRefresh)})
	r2 := New(Options{Store: store2, Now: func() time.Time { return now }})
	_, err = r2.Resolve(t.Context(), model.TargetDescriptor{CredentialSource: "acct:no-refresh"})
	if !errors.As(err, &me) || me.Category != model.ErrorAuth {
		t.Fatalf("expired without refresh: %#v %v", err, err)
	}
}

func TestResolverOAuthConcurrentSingleFlight(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"access-1","refresh_token":"refresh-1","expires_in":3600}`))
	}))
	defer srv.Close()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	secret, _ := json.Marshal(Secret{
		RefreshToken: "refresh-0", ExpiresAt: now.Add(-time.Minute),
		TokenURL: srv.URL, ClientID: "cid",
	})
	store := newMemStore(map[string]string{"acct:work": string(secret)})
	r := New(Options{Store: store, Now: func() time.Time { return now }})
	const workers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	values := make(chan string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			cred, err := r.Resolve(t.Context(), model.TargetDescriptor{CredentialSource: "acct:work"})
			if err != nil {
				errs <- err
				return
			}
			values <- cred.Value
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	close(values)
	for err := range errs {
		t.Fatalf("concurrent resolve: %v", err)
	}
	count := 0
	for v := range values {
		count++
		if v != "access-1" {
			t.Fatalf("token = %q", v)
		}
	}
	if count != workers {
		t.Fatalf("resolved %d/%d", count, workers)
	}
	if calls.Load() != 1 {
		t.Fatalf("refresh calls = %d, want 1", calls.Load())
	}
}

type failingStore struct{ err error }

func (f failingStore) Get(context.Context, string) (string, error) { return "", f.err }
func (f failingStore) Set(context.Context, string, string) error   { return f.err }

func TestResolverSaveAPIKeyAndPresence(t *testing.T) {
	ctx := t.Context()
	store := newMemStore(nil)
	t.Setenv("OPENAI_API_KEY", "env-loser")
	r := New(Options{Store: store})

	if r.HasCredential(ctx, "env:OPENAI_API_KEY") {
		t.Fatal("empty store source must not report a credential")
	}
	if err := r.SaveAPIKey(ctx, "env:OPENAI_API_KEY", "  sk-live-secret  "); err != nil {
		t.Fatalf("SaveAPIKey: %v", err)
	}
	if got := store.raw("env:OPENAI_API_KEY"); got != "sk-live-secret" {
		t.Fatalf("stored value = %q", got)
	}
	if !r.HasCredential(ctx, "env:OPENAI_API_KEY") {
		t.Fatal("saved key must report presence without restart")
	}
	cred, err := r.Resolve(ctx, model.TargetDescriptor{CredentialSource: "env:OPENAI_API_KEY"})
	if err != nil || cred.Value != "sk-live-secret" || cred.Kind != "api-key" {
		t.Fatalf("Resolve stored key = %+v, %v", cred, err)
	}
	// Environment variables are ignored even when set.
	if cred, err := r.Resolve(ctx, model.TargetDescriptor{CredentialSource: "env:OPENAI_API_KEY"}); err != nil || cred.Value != "sk-live-secret" {
		t.Fatalf("stored key must ignore env, got %+v %v", cred, err)
	}

	if err := r.SaveAPIKey(ctx, "acct:work", " acct-secret "); err != nil {
		t.Fatalf("SaveAPIKey acct: %v", err)
	}
	if !r.HasCredential(ctx, "acct:work") {
		t.Fatal("acct credential missing")
	}
	if cred, err := r.Resolve(ctx, model.TargetDescriptor{CredentialSource: "acct:work"}); err != nil || cred.Value != "acct-secret" {
		t.Fatalf("acct Resolve = %+v, %v", cred, err)
	}

	for _, src := range []string{"", "none", "env:", "env:BAD NAME", "acct:", "acct: ", "keyring:x"} {
		if err := r.SaveAPIKey(ctx, src, "v"); err == nil {
			t.Fatalf("source %q should be rejected", src)
		}
	}
	for _, key := range []string{"", "   ", "a\nb", strings.Repeat("x", 8193)} {
		if err := r.SaveAPIKey(ctx, "acct:work", key); err == nil {
			t.Fatalf("key %q should be rejected", key)
		}
	}

	failing := New(Options{Store: failingStore{err: errors.New("store secret detail")}})
	err = failing.SaveAPIKey(ctx, "env:KEY", "super-secret-value")
	if !errors.Is(err, ErrStoreUnavailable) || strings.Contains(err.Error(), "super-secret-value") || strings.Contains(err.Error(), "store secret detail") {
		t.Fatalf("store failure = %v", err)
	}
	if failing.HasCredential(ctx, "env:KEY") {
		t.Fatal("failed store read must report no credential")
	}
}
