package sdk_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/auth"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

type oauthMemStore struct {
	mu sync.Mutex
	m  map[string]string
}

func (m *oauthMemStore) Get(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.m[key]
	if !ok {
		return "", auth.ErrNotFound
	}
	return v, nil
}

func (m *oauthMemStore) Set(ctx context.Context, key, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.m[key] = value
	return nil
}

func TestOAuthAuthResolverBuiltInProviderEndToEnd(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	var tokenCalls, chatCalls atomic.Int32
	var mu sync.Mutex
	var formValues map[string]string
	var authHeaders []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			tokenCalls.Add(1)
			if r.Method != http.MethodPost {
				http.Error(w, "method", http.StatusMethodNotAllowed)
				return
			}
			if err := r.ParseForm(); err != nil {
				http.Error(w, "form", http.StatusBadRequest)
				return
			}
			form := map[string]string{}
			for k := range r.PostForm {
				form[k] = r.PostForm.Get(k)
			}
			mu.Lock()
			formValues = form
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"access_token":"access-1","refresh_token":"refresh-1","token_type":"Bearer","expires_in":3600}`)
		case "/v1/chat/completions":
			chatCalls.Add(1)
			mu.Lock()
			authHeaders = append(authHeaders, r.Header.Get("Authorization"))
			mu.Unlock()
			if r.Header.Get("Authorization") != "Bearer access-1" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"message":"bad token"}}`))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, openAITextSSE("oauth ok"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	store := &oauthMemStore{m: map[string]string{}}
	initial, _ := json.Marshal(auth.Secret{
		AccessToken: "expired-access", RefreshToken: "refresh-0", ExpiresAt: now.Add(-time.Hour),
		TokenURL: srv.URL + "/oauth/token", ClientID: "cid", ClientSecret: "csecret", Scope: "models",
	})
	store.m["env:GAX_OAUTH_E2E"] = string(initial)
	resolver := auth.New(auth.Options{
		Store:      store,
		HTTPClient: srv.Client(),
		Now:        func() time.Time { return now },
	})
	r, err := sdk.New(ctx, sdk.Options{DataDir: filepath.Join(t.TempDir(), "data"), Auth: resolver})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	cat := r.Providers()
	rev, err := cat.SaveProvider(ctx, model.ProviderSpec{
		ID: "oauth-e2e", Name: "OAuth Provider", APIType: "openai-compatible",
		Endpoint: srv.URL + "/v1", EnvVar: "GAX_OAUTH_E2E",
	}, 1)
	if err != nil {
		t.Fatalf("SaveProvider: %v", err)
	}
	if _, err := cat.SaveModel(ctx, "oauth-e2e", model.ModelSpec{ModelID: "gpt-oauth", Name: "GPT OAuth", ContextWindow: 50000, MaxOutput: 2048}, rev); err != nil {
		t.Fatalf("SaveModel: %v", err)
	}
	sess, err := r.Open(ctx, sdk.OpenOptions{CWD: t.TempDir(), Model: "oauth-e2e/gpt-oauth", Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(ctx)
	snap, err := sess.Observer().Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Config().ConfirmTarget(ctx, snap.TargetID); err != nil {
		t.Fatalf("ConfirmTarget: %v", err)
	}
	for i, prompt := range []string{"first oauth request", "second oauth request"} {
		res := submitAndWait(t, sess, fmt.Sprintf("oauth-run-%d", i+1), prompt)
		if res.Outcome != session.RunCompleted {
			t.Fatalf("run %d outcome: %+v", i+1, res)
		}
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("token calls = %d, want 1", tokenCalls.Load())
	}
	if chatCalls.Load() != 2 {
		t.Fatalf("chat calls = %d, want 2", chatCalls.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(authHeaders) != 2 || authHeaders[0] != "Bearer access-1" || authHeaders[1] != "Bearer access-1" {
		t.Fatalf("auth headers: %v", authHeaders)
	}
	for k, want := range map[string]string{
		"grant_type": "refresh_token", "refresh_token": "refresh-0", "client_id": "cid",
		"client_secret": "csecret", "scope": "models",
	} {
		if formValues[k] != want {
			t.Fatalf("token form[%s] = %q want %q", k, formValues[k], want)
		}
	}
	raw, _ := store.Get(ctx, "env:GAX_OAUTH_E2E")
	var stored auth.Secret
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		t.Fatalf("stored secret json: %v", err)
	}
	if stored.AccessToken != "access-1" || stored.RefreshToken != "refresh-1" || !stored.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("stored secret: %+v", stored)
	}
	if strings.Contains(raw, "expired-access") || strings.Contains(raw, "refresh-0") {
		t.Fatalf("old secret values persisted: %s", raw)
	}
}
