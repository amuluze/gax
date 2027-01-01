// Package auth provides a model.AuthResolver backed by an encrypted SQLite
// credential store and OAuth2 refresh token bundles. API keys are never read
// from environment variables. Secrets are only returned to provider adapters
// in memory and never included in errors or public metadata.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/amu/gax/sdk/model"
)

var (
	// ErrNotFound is returned by Store implementations when no credential is
	// stored for the requested key.
	ErrNotFound = errors.New("auth: credential not found")
	// ErrStoreUnavailable reports a credential store that cannot be read or
	// written (for example a damaged encrypted database or missing master key).
	ErrStoreUnavailable = errors.New("auth: credential store unavailable")
)

// Store reads and writes a secret string keyed by the public credential source
// label (for example "env:OPENAI_API_KEY" or "acct:work"). Values may be a
// plain static token or a JSON-encoded Secret.
type Store interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, value string) error
}

// Secret is the JSON payload stored for a credential source. A plain string
// value is accepted as an api-key secret; JSON is used for static credentials
// with an explicit kind, or for OAuth2 token bundles.
type Secret struct {
	Kind         string    `json:"kind,omitempty"`          // api-key | bearer | header; default api-key
	Name         string    `json:"name,omitempty"`          // header name when Kind=="header"
	Value        string    `json:"value,omitempty"`         // static secret value
	AccessToken  string    `json:"access_token,omitempty"`  // OAuth2 access token
	RefreshToken string    `json:"refresh_token,omitempty"` // OAuth2 refresh token
	ExpiresAt    time.Time `json:"expires_at,omitempty"`    // OAuth2 access token expiry
	TokenURL     string    `json:"token_url,omitempty"`     // OAuth2 token endpoint
	ClientID     string    `json:"client_id,omitempty"`
	ClientSecret string    `json:"client_secret,omitempty"`
	Scope        string    `json:"scope,omitempty"`
}

// Options configures New. Zero values use time.Now and the default HTTP
// client; Store is required for stored credentials and key persistence.
type Options struct {
	Store       Store
	HTTPClient  *http.Client
	Now         func() time.Time
	RefreshSkew time.Duration // default time.Minute
}

// Resolver resolves CredentialSource labels against the configured Store:
//   - "none" / ""      -> no credential;
//   - "env:<VAR>"      -> Store key "env:<VAR>" (legacy label; never reads os environment);
//   - "acct:<label>"   -> Store key "acct:<label>".
//
// A Store value may be a plain static token or a Secret JSON object. OAuth2
// bundles refresh their access token before expiry and persist rotated tokens.
type Resolver struct {
	store       Store
	client      *http.Client
	now         func() time.Time
	refreshSkew time.Duration

	mu       sync.Mutex
	inflight map[string]*refreshCall

	presenceMu    sync.Mutex
	storePresence map[string]bool
}

type refreshCall struct {
	done chan struct{}
	cred model.Credential
	err  error
}

// New returns a resolver configured with opts. Options are copied; the
// resolver is safe for concurrent Resolve calls.
func New(opts Options) *Resolver {
	client := opts.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	skew := opts.RefreshSkew
	if skew <= 0 {
		skew = time.Minute
	}
	return &Resolver{
		store:         opts.Store,
		client:        client,
		now:           now,
		refreshSkew:   skew,
		inflight:      make(map[string]*refreshCall),
		storePresence: make(map[string]bool),
	}
}

func authError() error {
	return &model.Error{Category: model.ErrorAuth, Replayable: false, Attempts: 0}
}

// Resolve implements model.AuthResolver.
func (r *Resolver) Resolve(ctx context.Context, target model.TargetDescriptor) (model.Credential, error) {
	if err := ctx.Err(); err != nil {
		return model.Credential{}, err
	}
	source := target.CredentialSource
	if source == "" || source == "none" {
		return model.Credential{Source: "none"}, nil
	}
	if name, ok := strings.CutPrefix(source, "env:"); ok {
		if name == "" || strings.ContainsAny(name, " \t\r\n") {
			return model.Credential{}, authError()
		}
		return r.resolveStored(ctx, source)
	}
	if label, ok := strings.CutPrefix(source, "acct:"); ok {
		if strings.TrimSpace(label) == "" {
			return model.Credential{}, authError()
		}
		return r.resolveStored(ctx, source)
	}
	return model.Credential{}, authError()
}

// HasCredential implements model.CredentialPresence. It checks the configured
// store only, never returning secret values. Store lookups are cached until
// SaveAPIKey updates the same source.
func (r *Resolver) HasCredential(ctx context.Context, source string) bool {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return false
		}
	}
	if name, ok := strings.CutPrefix(source, "env:"); ok {
		if name == "" || strings.ContainsAny(name, " \t\r\n") {
			return false
		}
		return r.hasStoredCredential(ctx, source)
	}
	if label, ok := strings.CutPrefix(source, "acct:"); ok {
		if strings.TrimSpace(label) == "" {
			return false
		}
		return r.hasStoredCredential(ctx, source)
	}
	return false
}

func (r *Resolver) hasStoredCredential(ctx context.Context, source string) bool {
	if r.store == nil {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r.presenceMu.Lock()
	if present, known := r.storePresence[source]; known {
		r.presenceMu.Unlock()
		return present
	}
	r.presenceMu.Unlock()
	raw, err := r.store.Get(ctx, source)
	if err != nil {
		return false
	}
	secret, ok := parseSecret(raw)
	present := ok && (secret.Value != "" || secret.AccessToken != "" || secret.RefreshToken != "")
	r.presenceMu.Lock()
	r.storePresence[source] = present
	r.presenceMu.Unlock()
	return present
}

// SaveAPIKey implements model.APIKeyStore. It stores a static API key for the
// given credential source label (env:<VAR> or acct:<label>) in the configured
// store. It never includes the key in returned errors.
func (r *Resolver) SaveAPIKey(ctx context.Context, source, apiKey string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	key := strings.TrimSpace(apiKey)
	if key == "" || strings.ContainsAny(key, "\r\n") || len(key) > 8192 {
		return authError()
	}
	if name, ok := strings.CutPrefix(source, "env:"); ok {
		if name == "" || strings.ContainsAny(name, " \t\r\n") {
			return authError()
		}
	} else if label, ok := strings.CutPrefix(source, "acct:"); ok {
		if strings.TrimSpace(label) == "" {
			return authError()
		}
	} else {
		return authError()
	}
	if r.store == nil {
		return ErrStoreUnavailable
	}
	if err := r.store.Set(ctx, source, key); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrStoreUnavailable) {
			return ErrStoreUnavailable
		}
		return ErrStoreUnavailable
	}
	r.presenceMu.Lock()
	r.storePresence[source] = true
	r.presenceMu.Unlock()
	return nil
}

func parseSecret(raw string) (Secret, bool) {
	if strings.TrimSpace(raw) == "" {
		return Secret{}, false
	}
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "{") {
		var s Secret
		if json.Unmarshal([]byte(trimmed), &s) != nil {
			return Secret{}, false
		}
		return s, true
	}
	return Secret{Kind: "api-key", Value: strings.TrimRight(raw, "\r\n")}, true
}

func credentialFromSecret(source string, s Secret) (model.Credential, error) {
	if s.AccessToken != "" {
		return model.Credential{Source: source, Kind: "bearer", Value: s.AccessToken}, nil
	}
	if s.Value == "" {
		return model.Credential{}, authError()
	}
	kind := s.Kind
	if kind == "" {
		kind = "api-key"
	}
	switch kind {
	case "api-key":
		return model.Credential{Source: source, Kind: "api-key", Value: s.Value}, nil
	case "bearer":
		return model.Credential{Source: source, Kind: "bearer", Value: s.Value}, nil
	case "header":
		if s.Name == "" || strings.ContainsAny(s.Name, "\r\n") {
			return model.Credential{}, authError()
		}
		return model.Credential{Source: source, Kind: "header", Name: s.Name, Value: s.Value}, nil
	default:
		return model.Credential{}, authError()
	}
}

func (r *Resolver) resolveStored(ctx context.Context, source string) (model.Credential, error) {
	if r.store == nil {
		return model.Credential{}, authError()
	}
	raw, err := r.store.Get(ctx, source)
	if err != nil {
		if ctx.Err() != nil {
			return model.Credential{}, ctx.Err()
		}
		return model.Credential{}, authError()
	}
	secret, ok := parseSecret(raw)
	if !ok {
		return model.Credential{}, authError()
	}
	now := r.now()
	expired := !secret.ExpiresAt.IsZero() && !now.Add(r.refreshSkew).Before(secret.ExpiresAt)
	if (secret.AccessToken == "" && secret.RefreshToken != "") || expired {
		if secret.RefreshToken == "" || secret.TokenURL == "" {
			return model.Credential{}, authError()
		}
		return r.refresh(ctx, source, secret)
	}
	return credentialFromSecret(source, secret)
}

type tokenResponse struct {
	AccessToken  string          `json:"access_token"`
	RefreshToken string          `json:"refresh_token"`
	TokenType    string          `json:"token_type"`
	ExpiresIn    json.RawMessage `json:"expires_in"`
}

func parseExpiresIn(raw json.RawMessage) int64 {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
			return v
		}
	}
	var f float64
	if json.Unmarshal(raw, &f) == nil {
		return int64(f)
	}
	return 0
}

func (r *Resolver) refresh(ctx context.Context, source string, stale Secret) (model.Credential, error) {
	r.mu.Lock()
	if call, ok := r.inflight[source]; ok {
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return model.Credential{}, ctx.Err()
		case <-call.done:
			return call.cred, call.err
		}
	}
	call := &refreshCall{done: make(chan struct{})}
	r.inflight[source] = call
	r.mu.Unlock()

	cred, err := r.doRefresh(ctx, source, stale)

	r.mu.Lock()
	call.cred, call.err = cred, err
	delete(r.inflight, source)
	close(call.done)
	r.mu.Unlock()
	return cred, err
}

func (r *Resolver) doRefresh(ctx context.Context, source string, stale Secret) (model.Credential, error) {
	if stale.RefreshToken == "" || stale.ClientID == "" || stale.TokenURL == "" {
		return model.Credential{}, authError()
	}
	tokenURL, err := url.Parse(stale.TokenURL)
	if err != nil || tokenURL.Host == "" || (tokenURL.Scheme != "https" && tokenURL.Scheme != "http") {
		return model.Credential{}, authError()
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", stale.RefreshToken)
	form.Set("client_id", stale.ClientID)
	if stale.ClientSecret != "" {
		form.Set("client_secret", stale.ClientSecret)
	}
	if stale.Scope != "" {
		form.Set("scope", stale.Scope)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return model.Credential{}, authError()
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return model.Credential{}, ctx.Err()
		}
		return model.Credential{}, authError()
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		if ctx.Err() != nil {
			return model.Credential{}, ctx.Err()
		}
		return model.Credential{}, authError()
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return model.Credential{}, authError()
	}
	var token tokenResponse
	if json.Unmarshal(body, &token) != nil || token.AccessToken == "" {
		return model.Credential{}, authError()
	}
	if token.TokenType != "" && !strings.EqualFold(token.TokenType, "bearer") {
		return model.Credential{}, authError()
	}
	next := stale
	next.AccessToken = token.AccessToken
	if token.RefreshToken != "" {
		next.RefreshToken = token.RefreshToken
	}
	if secs := parseExpiresIn(token.ExpiresIn); secs > 0 {
		next.ExpiresAt = r.now().Add(time.Duration(secs) * time.Second)
	} else {
		next.ExpiresAt = time.Time{}
	}
	encoded, err := json.Marshal(next)
	if err != nil {
		return model.Credential{}, authError()
	}
	if err := r.store.Set(ctx, source, string(encoded)); err != nil {
		if ctx.Err() != nil {
			return model.Credential{}, ctx.Err()
		}
		return model.Credential{}, authError()
	}
	return model.Credential{Source: source, Kind: "bearer", Value: token.AccessToken}, nil
}
