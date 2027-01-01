package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/amu/gax/sdk/model"
)

type discoveryHTTPError struct{ Status int }

func (e *discoveryHTTPError) Error() string { return fmt.Sprintf("HTTP %d", e.Status) }

type discoveredRow struct {
	ID   string
	Name string
	Caps model.ModelCapabilities
}

func discoverySupported(p storedProvider) bool {
	switch p.Discovery {
	case "openai-models-list", "anthropic-models-list", "gemini-models-list", "ollama":
		return true
	default:
		return false
	}
}

func discoveryListURL(p storedProvider) (string, error) {
	if p.APIType == "demo" || strings.TrimSpace(p.Endpoint) == "" {
		return "", model.ErrDiscoveryUnavailable
	}
	ep := strings.TrimRight(strings.TrimSpace(p.Endpoint), "/")
	switch p.Discovery {
	case "openai-models-list":
		if strings.HasSuffix(ep, "/chat/completions") {
			ep = strings.TrimSuffix(ep, "/chat/completions")
		} else if strings.HasSuffix(ep, "/responses") {
			ep = strings.TrimSuffix(ep, "/responses")
		}
		if strings.HasSuffix(ep, "/models") {
			return ep, nil
		}
		return ep + "/models", nil
	case "anthropic-models-list":
		if strings.HasSuffix(ep, "/messages") {
			ep = strings.TrimSuffix(ep, "/messages")
		}
		if strings.HasSuffix(ep, "/models") {
			return ep, nil
		}
		if strings.HasSuffix(ep, "/v1") {
			return ep + "/models", nil
		}
		return ep + "/v1/models", nil
	case "gemini-models-list":
		if strings.HasSuffix(ep, "/models") {
			return ep, nil
		}
		return ep + "/models", nil
	case "ollama":
		if strings.HasSuffix(ep, "/v1/chat/completions") {
			ep = strings.TrimSuffix(ep, "/v1/chat/completions")
		} else if strings.HasSuffix(ep, "/chat/completions") {
			ep = strings.TrimSuffix(ep, "/chat/completions")
		} else if strings.HasSuffix(ep, "/v1") {
			ep = strings.TrimSuffix(ep, "/v1")
		}
		if strings.HasSuffix(ep, "/api/tags") {
			return ep, nil
		}
		return ep + "/api/tags", nil
	default:
		return "", model.ErrDiscoveryUnavailable
	}
}

func ollamaShowURL(p storedProvider) (string, error) {
	listURL, err := discoveryListURL(p)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(listURL, "/api/tags") + "/api/show", nil
}

func (c *Catalog) resolveDiscoveryCredential(ctx context.Context, p storedProvider) (model.Credential, error) {
	target := expectedTarget(p, "", p.TargetGeneration)
	if c.cfg.Auth != nil {
		cred, err := c.cfg.Auth.Resolve(ctx, target)
		if err != nil {
			var me *model.Error
			if errors.As(err, &me) {
				return model.Credential{}, fmt.Errorf("%w: %s", model.ErrDiscoveryUnavailable, me.Category)
			}
			return model.Credential{}, model.ErrDiscoveryUnavailable
		}
		return cred, nil
	}
	src := target.CredentialSource
	if src == "" || src == "none" {
		return model.Credential{Source: "none"}, nil
	}
	return model.Credential{}, model.ErrDiscoveryUnavailable
}

func applyDiscoveryCredential(req *http.Request, cred model.Credential, p storedProvider) {
	if cred.Kind == "header" && cred.Name != "" {
		req.Header.Set(cred.Name, cred.Value)
		return
	}
	if cred.Value == "" {
		return
	}
	switch {
	case p.APIType == "anthropic":
		req.Header.Set("x-api-key", cred.Value)
	case p.APIType == "gemini":
		if cred.Kind == "bearer" {
			req.Header.Set("Authorization", "Bearer "+cred.Value)
		} else {
			req.Header.Set("x-goog-api-key", cred.Value)
		}
	default:
		req.Header.Set("Authorization", "Bearer "+cred.Value)
	}
}

func (c *Catalog) fetchDiscoveryJSON(ctx context.Context, p storedProvider, method, rawURL string, payload []byte) (any, error) {
	reqCtx, cancel := context.WithTimeout(ctx, modelDiscoveryTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, rawURL, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid discovery URL", model.ErrDiscoveryFailed)
	}
	req.Header.Set("Accept", "application/json")
	if len(payload) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if p.APIType == "anthropic" {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	cred, err := c.resolveDiscoveryCredential(reqCtx, p)
	if err != nil {
		return nil, err
	}
	applyDiscoveryCredential(req, cred, p)
	resp, err := c.client.Do(req)
	if err != nil {
		if reqCtx.Err() != nil {
			return nil, reqCtx.Err()
		}
		return nil, fmt.Errorf("%w: request failed", model.ErrDiscoveryFailed)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, &discoveryHTTPError{Status: resp.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxDiscoveryResponseLen+1))
	if err != nil {
		if reqCtx.Err() != nil {
			return nil, reqCtx.Err()
		}
		return nil, fmt.Errorf("%w: read failed", model.ErrDiscoveryFailed)
	}
	if len(raw) > maxDiscoveryResponseLen {
		return nil, fmt.Errorf("%w: response too large", model.ErrDiscoveryFailed)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%w: invalid JSON", model.ErrDiscoveryFailed)
	}
	return out, nil
}

func (c *Catalog) discoverProvider(ctx context.Context, p storedProvider, previous providerCache) (providerCache, error) {
	rows, err := c.fetchDiscoveryRows(ctx, p)
	if err != nil {
		return providerCache{}, err
	}
	now := c.now()
	capsByID := map[string]model.ModelCapabilities{}
	for id, caps := range previous.Capabilities {
		caps.ThinkingLevels = append([]string(nil), caps.ThinkingLevels...)
		capsByID[id] = caps
	}
	specs := make([]model.ModelSpec, 0, len(rows))
	probeBudget := maxDiscoveryProbes
	for _, row := range rows {
		caps := mergeCapabilities(previous.Capabilities[row.ID], row.Caps)
		// Best-effort metadata probe for each discovered row. Failure leaves the
		// row's list metadata (and defaults below) in place.
		if probeBudget > 0 && (caps.ContextWindow == 0 || caps.MaxOutput == 0 || len(caps.ThinkingLevels) == 0) {
			probeBudget--
			if probed, perr := c.probeModelCapabilities(ctx, p, row.ID); perr == nil {
				caps = mergeCapabilities(caps, probed)
				if caps.Source == "" {
					caps.Source = capabilitySourceLabel
				}
			}
		}
		spec := finalizeDiscoveredModel(row.ID, row.Name, caps)
		specs = append(specs, spec)
		if caps.Source == "" {
			caps.Source = discoveredSourceLabel
		}
		caps.ProbedAt = now
		capsByID[row.ID] = caps
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].ModelID < specs[j].ModelID })
	entry := providerCache{
		Fingerprint:   providerFingerprint(p),
		DiscoveryType: p.Discovery,
		FetchedAt:     now,
		ExpiresAt:     now.Add(defaultDiscoveryTTL),
		Models:        specs,
		Capabilities:  capsByID,
	}
	if len(previous.Hidden) > 0 {
		entry.Hidden = append([]string(nil), previous.Hidden...)
	}
	return entry, nil
}

func (c *Catalog) fetchDiscoveryRows(ctx context.Context, p storedProvider) ([]discoveredRow, error) {
	base, err := discoveryListURL(p)
	if err != nil {
		return nil, err
	}
	rawURL := base
	seen := map[string]bool{}
	var out []discoveredRow
	for range 20 {
		payload, err := c.fetchDiscoveryJSON(ctx, p, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		var rows []discoveredRow
		if p.Discovery == "gemini-models-list" {
			rows, err = parseGeminiDiscoveryRows(payload)
		} else {
			rows, err = parseDiscoveryRows(payload)
		}
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if seen[row.ID] {
				continue
			}
			seen[row.ID] = true
			out = append(out, row)
		}
		if len(out) >= 2000 {
			break
		}
		if p.Discovery == "gemini-models-list" {
			m, ok := payload.(map[string]any)
			if !ok {
				break
			}
			token, _ := m["nextPageToken"].(string)
			if token == "" {
				break
			}
			u, err := url.Parse(base)
			if err != nil {
				break
			}
			q := u.Query()
			q.Set("pageToken", token)
			u.RawQuery = q.Encode()
			if u.String() == rawURL {
				break
			}
			rawURL = u.String()
			continue
		}
		if p.Discovery != "anthropic-models-list" {
			break
		}
		m, ok := payload.(map[string]any)
		if !ok {
			break
		}
		hasMore, _ := m["has_more"].(bool)
		lastID, _ := m["last_id"].(string)
		if !hasMore || lastID == "" {
			break
		}
		u, err := url.Parse(base)
		if err != nil {
			break
		}
		q := u.Query()
		q.Set("after_id", lastID)
		u.RawQuery = q.Encode()
		if u.String() == rawURL {
			break
		}
		rawURL = u.String()
	}
	return out, nil
}

func (c *Catalog) probeModelCapabilities(ctx context.Context, p storedProvider, modelID string) (model.ModelCapabilities, error) {
	if modelID == "" || strings.TrimSpace(modelID) != modelID {
		return model.ModelCapabilities{}, model.ErrCatalogInvalid
	}
	if p.APIType == "demo" || !discoveryKinds[p.Discovery] {
		return model.ModelCapabilities{}, model.ErrDiscoveryUnavailable
	}
	var payload any
	var err error
	switch {
	case p.Discovery == "ollama":
		showURL, uerr := ollamaShowURL(p)
		if uerr != nil {
			return model.ModelCapabilities{}, uerr
		}
		body, _ := json.Marshal(map[string]string{"model": modelID})
		payload, err = c.fetchDiscoveryJSON(ctx, p, http.MethodPost, showURL, body)
	case p.Discovery == "openai-models-list" || p.Discovery == "anthropic-models-list":
		base, uerr := discoveryListURL(p)
		if uerr != nil {
			return model.ModelCapabilities{}, uerr
		}
		payload, err = c.fetchDiscoveryJSON(ctx, p, http.MethodGet, base+"/"+url.PathEscape(modelID), nil)
	case p.Discovery == "":
		if p.APIType == "openai-compatible" || p.APIType == "openai-responses" {
			base := strings.TrimRight(strings.TrimSpace(p.Endpoint), "/")
			if strings.HasSuffix(base, "/chat/completions") {
				base = strings.TrimSuffix(base, "/chat/completions")
			} else if strings.HasSuffix(base, "/responses") {
				base = strings.TrimSuffix(base, "/responses")
			}
			payload, err = c.fetchDiscoveryJSON(ctx, p, http.MethodGet, base+"/models/"+url.PathEscape(modelID), nil)
		} else if p.APIType == "anthropic" {
			base := strings.TrimRight(strings.TrimSpace(p.Endpoint), "/")
			if strings.HasSuffix(base, "/messages") {
				base = strings.TrimSuffix(base, "/messages")
			}
			if !strings.HasSuffix(base, "/v1") {
				base += "/v1"
			}
			payload, err = c.fetchDiscoveryJSON(ctx, p, http.MethodGet, base+"/models/"+url.PathEscape(modelID), nil)
		} else {
			return model.ModelCapabilities{}, model.ErrDiscoveryUnavailable
		}
	default:
		return model.ModelCapabilities{}, model.ErrDiscoveryUnavailable
	}
	if err != nil {
		var he *discoveryHTTPError
		if errors.As(err, &he) && (he.Status == http.StatusNotFound || he.Status == http.StatusMethodNotAllowed || he.Status == http.StatusNotImplemented) {
			return model.ModelCapabilities{}, fmt.Errorf("%w: metadata endpoint unavailable", model.ErrDiscoveryUnavailable)
		}
		return model.ModelCapabilities{}, err
	}
	m, ok := payload.(map[string]any)
	if !ok {
		return model.ModelCapabilities{}, fmt.Errorf("%w: invalid capability metadata", model.ErrDiscoveryFailed)
	}
	caps := capabilitiesFromMap(m)
	caps.Source = capabilitySourceLabel
	caps.ProbedAt = c.now()
	return caps, nil
}

// parseGeminiDiscoveryRows parses GET <endpoint>/models responses:
// {"models":[{"name":"models/gemini-...","displayName":"...","inputTokenLimit":...,
// "outputTokenLimit":...,"supportedGenerationMethods":["generateContent",...]}]}
func parseGeminiDiscoveryRows(payload any) ([]discoveredRow, error) {
	m, ok := payload.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: discovery response missing model list", model.ErrDiscoveryFailed)
	}
	rawRows, ok := m["models"].([]any)
	if !ok {
		return nil, fmt.Errorf("%w: discovery response missing model list", model.ErrDiscoveryFailed)
	}
	out := make([]discoveredRow, 0, len(rawRows))
	seen := map[string]bool{}
	for _, raw := range rawRows {
		row, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if methods, ok := row["supportedGenerationMethods"].([]any); ok {
			canGenerate := false
			for _, method := range methods {
				if s, _ := method.(string); strings.EqualFold(s, "generateContent") || strings.EqualFold(s, "streamGenerateContent") {
					canGenerate = true
					break
				}
			}
			if !canGenerate {
				continue
			}
		}
		name := strings.TrimSpace(firstString(row, "name"))
		id := strings.TrimPrefix(name, "models/")
		if id == "" || seen[id] || strings.ContainsAny(id, "\r\n\x00") {
			continue
		}
		display := strings.TrimSpace(firstString(row, "displayName"))
		if display == "" {
			display = id
		}
		seen[id] = true
		out = append(out, discoveredRow{ID: id, Name: display, Caps: capabilitiesFromMap(row)})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: discovery response had no usable models", model.ErrDiscoveryFailed)
	}
	return out, nil
}

func parseDiscoveryRows(payload any) ([]discoveredRow, error) {
	var rawRows []any
	switch v := payload.(type) {
	case []any:
		rawRows = v
	case map[string]any:
		if arr, ok := v["data"].([]any); ok {
			rawRows = arr
		} else if arr, ok := v["models"].([]any); ok {
			rawRows = arr
		}
	}
	if rawRows == nil {
		return nil, fmt.Errorf("%w: discovery response missing model list", model.ErrDiscoveryFailed)
	}
	out := make([]discoveredRow, 0, len(rawRows))
	seen := map[string]bool{}
	for _, raw := range rawRows {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id := strings.TrimSpace(firstString(m, "id", "name", "model"))
		if id == "" || seen[id] {
			continue
		}
		badID := false
		for _, r := range id {
			if r < 0x20 || r == 0x7f {
				badID = true
				break
			}
		}
		if badID {
			continue
		}
		name := firstString(m, "name", "display_name", "id")
		caps := capabilitiesFromMap(m)
		seen[id] = true
		out = append(out, discoveredRow{ID: id, Name: name, Caps: caps})
	}
	return out, nil
}

func firstString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if v, ok := m[key]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	return ""
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func intValue(v any) int {
	switch n := v.(type) {
	case float64:
		if n > 0 && n < float64(int(^uint(0)>>1)) {
			return int(n)
		}
	case int:
		if n > 0 {
			return n
		}
	case int64:
		if n > 0 && n <= int64(int(^uint(0)>>1)) {
			return int(n)
		}
	case json.Number:
		if i, err := n.Int64(); err == nil && i > 0 && i <= int64(int(^uint(0)>>1)) {
			return int(i)
		}
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil && i > 0 {
			return i
		}
	}
	return 0
}

func firstPositiveInt(m map[string]any, keys ...string) int {
	for _, key := range keys {
		if v, ok := m[key]; ok {
			if n := intValue(v); n > 0 {
				return n
			}
		}
	}
	return 0
}

func stringValues(v any) []string {
	var out []string
	switch arr := v.(type) {
	case []any:
		for _, item := range arr {
			switch x := item.(type) {
			case string:
				out = append(out, x)
			case map[string]any:
				for _, key := range []string{"level", "effort", "name", "id"} {
					if s, ok := x[key].(string); ok && s != "" {
						out = append(out, s)
						break
					}
				}
			}
		}
	case []string:
		out = append(out, arr...)
	case string:
		for _, part := range strings.Split(arr, ",") {
			out = append(out, strings.TrimSpace(part))
		}
	}
	return out
}

func capabilitiesFromMap(m map[string]any) model.ModelCapabilities {
	var caps model.ModelCapabilities
	caps.ContextWindow = firstPositiveInt(m,
		"context_window", "contextWindow", "context_length", "contextLength",
		"max_model_len", "max_context_window", "maxContextWindow", "input_token_limit",
		"inputTokenLimit",
	)
	if caps.ContextWindow == 0 {
		caps.ContextWindow = firstPositiveInt(m, "max_input_tokens")
	}
	caps.MaxOutput = firstPositiveInt(m,
		"max_output", "maxOutput", "max_output_tokens", "maxOutputTokens",
		"max_completion_tokens", "max_tokens", "output_token_limit", "outputTokenLimit",
	)
	if limits := asMap(m["limits"]); limits != nil {
		if caps.ContextWindow == 0 {
			in, out := intValue(limits["max_input_tokens"]), intValue(limits["max_output_tokens"])
			if in > 0 && out > 0 {
				caps.ContextWindow = in + out
			}
		}
		if caps.MaxOutput == 0 {
			caps.MaxOutput = intValue(limits["max_output_tokens"])
		}
	}
	if info := asMap(m["model_info"]); info != nil {
		for k, v := range info {
			lk := strings.ToLower(k)
			if strings.HasSuffix(lk, "context_length") || strings.HasSuffix(lk, "context_window") || strings.HasSuffix(lk, "max_model_len") {
				if n := intValue(v); n > caps.ContextWindow {
					caps.ContextWindow = n
				}
			}
			if strings.HasSuffix(lk, "max_output_tokens") || strings.HasSuffix(lk, "max_tokens") {
				if n := intValue(v); n > caps.MaxOutput {
					caps.MaxOutput = n
				}
			}
		}
	}
	if tl := asMap(m["thinking"]); tl != nil {
		for _, key := range []string{"levels", "efforts", "supported_levels"} {
			if arr, ok := tl[key]; ok {
				caps.ThinkingLevels = append(caps.ThinkingLevels, stringValues(arr)...)
			}
		}
	}
	for _, key := range []string{"thinking_levels", "supported_reasoning_levels", "reasoning_levels", "reasoning_efforts"} {
		if arr, ok := m[key]; ok {
			caps.ThinkingLevels = append(caps.ThinkingLevels, stringValues(arr)...)
		}
	}
	hasThinkingCap := false
	if arr, ok := m["capabilities"]; ok {
		for _, s := range stringValues(arr) {
			switch strings.ToLower(s) {
			case "thinking", "reasoning":
				hasThinkingCap = true
			}
		}
	}
	if b, ok := m["reasoning"].(bool); ok && b {
		hasThinkingCap = true
	}
	if b, ok := m["supports_reasoning"].(bool); ok && b {
		hasThinkingCap = true
	}
	caps.ThinkingLevels = normalizeThinkingLevels(caps.ThinkingLevels)
	if hasThinkingCap && len(caps.ThinkingLevels) == 0 {
		caps.ThinkingLevels = defaultThinkingLevels()
	}
	if caps.ContextWindow > 0 && caps.MaxOutput > caps.ContextWindow {
		caps.MaxOutput = caps.ContextWindow
	}
	return caps
}

func mergeCapabilities(base, over model.ModelCapabilities) model.ModelCapabilities {
	out := base
	if over.ContextWindow > 0 {
		out.ContextWindow = over.ContextWindow
	}
	if over.MaxOutput > 0 {
		out.MaxOutput = over.MaxOutput
	}
	if len(over.ThinkingLevels) > 0 {
		out.ThinkingLevels = append([]string(nil), over.ThinkingLevels...)
	} else if len(out.ThinkingLevels) > 0 {
		out.ThinkingLevels = append([]string(nil), out.ThinkingLevels...)
	}
	if over.Source != "" {
		out.Source = over.Source
	}
	if !over.ProbedAt.IsZero() {
		out.ProbedAt = over.ProbedAt
	}
	if out.ContextWindow > 0 && out.MaxOutput > out.ContextWindow {
		out.MaxOutput = out.ContextWindow
	}
	return out
}

func finalizeDiscoveredModel(id, name string, caps model.ModelCapabilities) model.ModelSpec {
	ctxWindow := caps.ContextWindow
	if ctxWindow <= 0 {
		ctxWindow = defaultContextWindow
	}
	maxOut := caps.MaxOutput
	if maxOut <= 0 {
		maxOut = defaultMaxOutput
	}
	if maxOut > ctxWindow {
		maxOut = ctxWindow
	}
	if name == "" {
		name = id
	}
	return model.ModelSpec{
		ModelID:        id,
		Name:           name,
		ContextWindow:  ctxWindow,
		MaxOutput:      maxOut,
		ThinkingLevels: normalizeThinkingLevels(caps.ThinkingLevels),
	}
}

func (c *Catalog) checkDiscoveryProvider(ctx context.Context, p storedProvider) error {
	if !discoverySupported(p) {
		return fmt.Errorf("%w: provider %s has no supported discovery", model.ErrDiscoveryUnavailable, p.ID)
	}
	if !p.Enabled {
		return fmt.Errorf("%w: 服务商已停用", model.ErrDiscoveryUnavailable)
	}
	if c.keyStateFor(ctx, p) == model.KeyMissing {
		return fmt.Errorf("%w: 缺密钥：尚未保存 API 密钥", model.ErrDiscoveryUnavailable)
	}
	return nil
}

// RefreshDiscovery fetches the provider's model list and metadata, updates the
// persistent cache, and rebuilds effective provider bindings.
func (c *Catalog) RefreshDiscovery(ctx context.Context, providerID string) (model.CatalogView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.cfg.IsClosed != nil && c.cfg.IsClosed() {
		return model.CatalogView{}, model.ErrCatalogClosed
	}
	fail := func(err error) (model.CatalogView, error) {
		v, _ := c.View(context.Background())
		return v, err
	}
	if providerID == "" {
		c.mu.RLock()
		ids := make([]string, 0)
		for _, p := range c.providers {
			if p.Discovery != "" {
				ids = append(ids, p.ID)
			}
		}
		c.mu.RUnlock()
		if len(ids) == 0 {
			return fail(model.ErrDiscoveryUnavailable)
		}
		var out model.CatalogView
		var firstErr error
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				break
			}
			v, err := c.RefreshDiscovery(ctx, id)
			out = v
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
		if out.Providers == nil {
			v, _ := c.View(context.Background())
			out = v
		}
		return out, firstErr
	}
	c.mu.RLock()
	le := c.loadErr
	var p storedProvider
	found := false
	for _, cand := range c.providers {
		if cand.ID == providerID {
			p = cand
			found = true
			break
		}
	}
	cacheSnap := cloneModelCache(c.cache)
	c.mu.RUnlock()
	if le != nil {
		return fail(model.ErrCatalogCorrupt)
	}
	if !found {
		return fail(model.ErrCatalogNotFound)
	}
	if err := c.checkDiscoveryProvider(ctx, p); err != nil {
		return fail(err)
	}
	previous, _ := cacheEntryFor(cacheSnap, p)
	entry, err := c.discoverProvider(ctx, p, previous)
	if err != nil {
		return fail(err)
	}

	var (
		prevRev      model.CatalogRevision
		prevFP       [32]byte
		prevCacheGen uint64
		newCache     modelCache
		effective    []storedProvider
	)
	err = c.withFileLock(ctx, func() error {
		c.mu.RLock()
		if c.loadErr != nil {
			c.mu.RUnlock()
			return model.ErrCatalogCorrupt
		}
		prevRev, prevFP, prevCacheGen = c.revision, c.fingerprint, c.cacheGen
		providers := cloneStoredProviders(c.providers)
		cacheNow := cloneModelCache(c.cache)
		c.mu.RUnlock()
		raw, _, rerr := readDisk(c.path)
		if rerr != nil || sha256.Sum256(raw) != prevFP {
			return model.ErrCatalogConflict
		}
		idx, ok := findProvider(providers, providerID)
		if !ok || providerFingerprint(providers[idx]) != entry.Fingerprint {
			return model.ErrCatalogConflict
		}
		newCache = cloneModelCache(cacheNow)
		newCache.Providers[providerID] = entry
		effective = effectiveProviders(providers, newCache)
		return nil
	})
	if err != nil {
		return fail(err)
	}
	bindings, leases := c.buildBindings(effective)
	committed := false
	err = c.withFileLock(ctx, func() error {
		c.mu.RLock()
		same := c.revision == prevRev && c.fingerprint == prevFP && c.cacheGen == prevCacheGen && c.loadErr == nil
		c.mu.RUnlock()
		if !same {
			return model.ErrCatalogConflict
		}
		raw, _, rerr := readDisk(c.path)
		if rerr != nil || sha256.Sum256(raw) != prevFP {
			return model.ErrCatalogConflict
		}
		if err := writeModelCache(c.cachePath, newCache); err != nil {
			return err
		}
		c.mu.Lock()
		if c.revision != prevRev || c.fingerprint != prevFP || c.cacheGen != prevCacheGen || c.loadErr != nil {
			c.mu.Unlock()
			return model.ErrCatalogConflict
		}
		c.cache = newCache
		c.cacheGen++
		c.revision = prevRev + 1
		c.bindings = bindings
		oldLeases := c.leases
		c.leases = leases
		c.mu.Unlock()
		retireLeaseMap(oldLeases)
		committed = true
		return nil
	})
	if !committed {
		retireLeaseMap(leases)
	}
	if err != nil {
		return fail(err)
	}
	return c.View(ctx)
}

// ProbeCapabilities queries metadata capabilities for one model, stores the
// result in the cache, and makes it visible in the effective catalog view.
func (c *Catalog) ProbeCapabilities(ctx context.Context, providerID, modelID string) (model.ModelCapabilities, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.cfg.IsClosed != nil && c.cfg.IsClosed() {
		return model.ModelCapabilities{}, model.ErrCatalogClosed
	}
	c.mu.RLock()
	le := c.loadErr
	var p storedProvider
	found := false
	for _, cand := range c.providers {
		if cand.ID == providerID {
			p = cand
			found = true
			break
		}
	}
	cacheSnap := cloneModelCache(c.cache)
	c.mu.RUnlock()
	if le != nil {
		return model.ModelCapabilities{}, model.ErrCatalogCorrupt
	}
	if !found {
		return model.ModelCapabilities{}, model.ErrCatalogNotFound
	}
	if modelID == "" {
		return model.ModelCapabilities{}, model.ErrCatalogNotFound
	}
	known := false
	for _, m := range effectiveModels(p, cacheSnap) {
		if m.ModelID == modelID {
			known = true
			break
		}
	}
	if !known {
		return model.ModelCapabilities{}, model.ErrCatalogNotFound
	}
	if p.APIType == "demo" {
		return model.ModelCapabilities{}, model.ErrDiscoveryUnavailable
	}
	if !p.Enabled {
		return model.ModelCapabilities{}, fmt.Errorf("%w: 服务商已停用", model.ErrDiscoveryUnavailable)
	}
	if c.keyStateFor(ctx, p) == model.KeyMissing {
		return model.ModelCapabilities{}, fmt.Errorf("%w: 缺密钥：尚未保存 API 密钥", model.ErrDiscoveryUnavailable)
	}
	probed, err := c.probeModelCapabilities(ctx, p, modelID)
	if err != nil {
		return model.ModelCapabilities{}, err
	}
	previous, _ := cacheEntryFor(cacheSnap, p)
	merged := mergeCapabilities(previous.Capabilities[modelID], probed)
	merged.Source = capabilitySourceLabel
	merged.ProbedAt = c.now()

	var (
		prevRev      model.CatalogRevision
		prevFP       [32]byte
		prevCacheGen uint64
		newCache     modelCache
		final        model.ModelCapabilities
	)
	err = c.withFileLock(ctx, func() error {
		c.mu.RLock()
		if c.loadErr != nil {
			c.mu.RUnlock()
			return model.ErrCatalogCorrupt
		}
		prevRev, prevFP, prevCacheGen = c.revision, c.fingerprint, c.cacheGen
		providers := cloneStoredProviders(c.providers)
		cacheNow := cloneModelCache(c.cache)
		c.mu.RUnlock()
		raw, _, rerr := readDisk(c.path)
		if rerr != nil || sha256.Sum256(raw) != prevFP {
			return model.ErrCatalogConflict
		}
		idx, ok := findProvider(providers, providerID)
		if !ok || providerFingerprint(providers[idx]) != providerFingerprint(p) {
			return model.ErrCatalogConflict
		}
		fp := providerFingerprint(providers[idx])
		newCache = cloneModelCache(cacheNow)
		entry := newCache.Providers[providerID]
		if entry.Fingerprint != fp {
			entry = providerCache{Fingerprint: fp, DiscoveryType: providers[idx].Discovery}
		}
		if entry.Capabilities == nil {
			entry.Capabilities = map[string]model.ModelCapabilities{}
		}
		entry.Capabilities[modelID] = merged
		for i := range entry.Models {
			if entry.Models[i].ModelID != modelID {
				continue
			}
			if merged.ContextWindow > 0 {
				entry.Models[i].ContextWindow = merged.ContextWindow
			}
			if merged.MaxOutput > 0 {
				entry.Models[i].MaxOutput = merged.MaxOutput
			}
			if entry.Models[i].MaxOutput > entry.Models[i].ContextWindow {
				entry.Models[i].MaxOutput = entry.Models[i].ContextWindow
			}
			if len(merged.ThinkingLevels) > 0 {
				entry.Models[i].ThinkingLevels = append([]string(nil), merged.ThinkingLevels...)
			}
		}
		newCache.Providers[providerID] = entry
		final = merged
		if err := writeModelCache(c.cachePath, newCache); err != nil {
			return err
		}
		c.mu.Lock()
		if c.revision != prevRev || c.fingerprint != prevFP || c.cacheGen != prevCacheGen || c.loadErr != nil {
			c.mu.Unlock()
			return model.ErrCatalogConflict
		}
		c.cache = newCache
		c.cacheGen++
		c.revision = prevRev + 1
		c.mu.Unlock()
		return nil
	})
	if err != nil {
		return model.ModelCapabilities{}, err
	}
	return final, nil
}

func writeModelCache(path string, cache modelCache) error {
	data, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(path, data)
}
