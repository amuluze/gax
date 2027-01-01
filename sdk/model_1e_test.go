package sdk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

func anthTextSSE(text string) string {
	// Use plain non-streaming-compatible SSE frames in standard Anthropic format.
	blocks := []string{
		`{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","content":[],"usage":{"input_tokens":10,"output_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%s}}`, jsonString(text)),
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
		`{"type":"message_stop"}`,
	}
	var b strings.Builder
	for _, s := range blocks {
		b.WriteString("data: ")
		b.WriteString(s)
		b.WriteString("\n\n")
	}
	return b.String()
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func openAITextSSE(text string) string {
	return "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":" + jsonString(text) + "},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":3}}\n\n" +
		"data: [DONE]\n\n"
}

func TestK37CustomProtocolAndSnakeCaseModelsFile(t *testing.T) {
	ctx := t.Context()
	type captured struct {
		spec    model.ProviderSpec
		targets []model.TargetDescriptor
		req     model.Request
		calls   int
	}
	var mu sync.Mutex
	var caps []captured
	var lastReq model.Request
	pf := model.ProtocolFactory{
		Info: model.ProtocolInfo{APIType: "custom-x", DisplayName: "Custom X"},
		New: func(_ context.Context, spec model.ProviderSpec, targets []model.TargetDescriptor, auth model.AuthResolver) (model.ProviderBinding, error) {
			mu.Lock()
			caps = append(caps, captured{spec: spec, targets: append([]model.TargetDescriptor(nil), targets...)})
			mu.Unlock()
			p := providerFunc(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
				mu.Lock()
				lastReq = req
				mu.Unlock()
				return textEndFinal("custom-pong"), nil
			})
			_ = p
			return model.ProviderBinding{
				Provider: providerFunc(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
					mu.Lock()
					lastReq = req
					mu.Unlock()
					return textEndFinal("custom-pong"), nil
				}),
				Targets: append([]model.TargetDescriptor(nil), targets...),
			}, nil
		},
	}
	// Protocol conflict / reserved / missing factory rejection.
	for _, bad := range [][]model.ProtocolFactory{
		{{Info: model.ProtocolInfo{APIType: "anthropic"}, New: pf.New}},
		{{Info: model.ProtocolInfo{APIType: "openai-responses"}, New: pf.New}},
		{{Info: model.ProtocolInfo{APIType: "gemini"}, New: pf.New}},
		{{Info: model.ProtocolInfo{APIType: "custom-x"}, New: pf.New}, {Info: model.ProtocolInfo{APIType: "custom-x"}, New: pf.New}},
		{{Info: model.ProtocolInfo{APIType: "custom-x"}}},
		{{Info: model.ProtocolInfo{APIType: ""}, New: pf.New}},
	} {
		r, err := sdk.New(ctx, sdk.Options{DataDir: t.TempDir(), Protocols: bad, Auth: testEnvAuth{}})
		if err == nil {
			r.Close(context.Background())
			t.Fatalf("expected New to reject protocol config %+v", bad)
		}
	}

	dir := t.TempDir()
	modelsFile := filepath.Join(dir, "custom-models.yml")
	r, err := sdk.New(ctx, sdk.Options{DataDir: filepath.Join(dir, "data"), ModelsFile: modelsFile, Protocols: []model.ProtocolFactory{pf}, Auth: testEnvAuth{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	cat := r.Providers()
	foundProto := false
	for _, p := range cat.Protocols() {
		if p.APIType == "custom-x" {
			foundProto = true
		}
	}
	if !foundProto {
		t.Fatal("Protocols() did not enumerate custom protocol")
	}
	if len(cat.Presets()) < 5 {
		t.Fatal("Presets() empty")
	}
	rev, err := cat.SaveProvider(ctx, model.ProviderSpec{ID: "cx", Name: "CX", APIType: "custom-x", Endpoint: "http://127.0.0.1:9911/v1"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	rev, err = cat.SaveModel(ctx, "cx", model.ModelSpec{ModelID: "cm", ContextWindow: 8000, MaxOutput: 512}, rev)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(modelsFile)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, key := range []string{"api_type:", "model_id:", "context_window:", "max_output:"} {
		if !strings.Contains(s, key) {
			t.Fatalf("models.yml missing snake_case key %q:\n%s", key, s)
		}
	}
	if strings.Contains(s, "apiType") || strings.Contains(s, "contextWindow") {
		t.Fatalf("models.yml contains camelCase keys:\n%s", s)
	}
	if st, _ := os.Stat(modelsFile); st.Mode().Perm() != 0o600 {
		t.Fatalf("models.yml perm = %o, want 600", st.Mode().Perm())
	}
	// TestConnection via custom factory provider: MaxOutput=min(16,512)=16, Tools nil, ToolChoice none.
	res, err := cat.TestConnection(ctx, "cx", "cm")
	if err != nil || !res.OK || !res.InvokedProvider {
		t.Fatalf("TestConnection failed: %+v %v", res, err)
	}
	mu.Lock()
	tcReq := lastReq
	mu.Unlock()
	if tcReq.MaxOutput != 16 || tcReq.MaxAttempts != 1 || tcReq.Attempt != 1 || len(tcReq.Tools) != 0 || tcReq.ToolChoice.Mode != "none" || tcReq.Thinking.Level != "off" || len(tcReq.History) != 1 {
		t.Fatalf("unexpected TestConnection request: %+v", tcReq)
	}

	// Session run via custom protocol provider: MaxOutput capped to model 512 and Thinking forwarded.
	sess, err := r.Open(ctx, sdk.OpenOptions{CWD: dir, Model: "cx/cm", Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(context.Background())
	snap, _ := sess.Observer().Snapshot(ctx)
	if _, err := sess.Config().ConfirmTarget(ctx, snap.TargetID); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Config().SetThinking(ctx, model.ThinkingConfig{Level: "medium", BudgetTokens: 333}); err != nil {
		t.Fatal(err)
	}
	runRes := submitAndWait(t, sess, "cx-run-1", "hello custom")
	if runRes.Outcome != session.RunCompleted {
		t.Fatalf("custom run failed: %+v", runRes)
	}
	mu.Lock()
	sessReq := lastReq
	mu.Unlock()
	if sessReq.Model != "cm" || sessReq.MaxOutput != 512 || sessReq.Thinking.Level != "medium" || sessReq.Thinking.BudgetTokens != 333 {
		t.Fatalf("session request did not carry model MaxOutput/Thinking: MaxOutput=%d Thinking=%+v", sessReq.MaxOutput, sessReq.Thinking)
	}

	// Corrupt file with camelCase key -> LoadError with position, writes rejected with ErrCatalogCorrupt, file untouched.
	corrupt := "version: 1\nproviders:\n  - id: bad\n    apiType: openai-compatible\n"
	if err := os.WriteFile(modelsFile, []byte(corrupt), 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := cat.Reload(ctx)
	if err != nil {
		t.Fatalf("Reload on corrupt must return nil err, got %v", err)
	}
	if v.LoadError == nil || v.LoadError.Line == 0 || v.LoadError.Column == 0 || len(v.Providers) != 0 {
		t.Fatalf("expected LoadError with line/col and empty providers: %+v", v)
	}
	if _, err := cat.SaveProvider(ctx, model.ProviderSpec{ID: "y", Name: "Y", APIType: "demo"}, v.Revision); !errors.Is(err, model.ErrCatalogCorrupt) {
		t.Fatalf("write on corrupt want ErrCatalogCorrupt, got %v", err)
	}
	after, _ := os.ReadFile(modelsFile)
	if string(after) != corrupt {
		t.Fatal("corrupt file was overwritten")
	}
	// Repair and Reload -> recovers.
	os.WriteFile(modelsFile, raw, 0o600)
	v2, err := cat.Reload(ctx)
	if err != nil || v2.LoadError != nil {
		t.Fatalf("Reload after repair failed: %+v %v", v2, err)
	}
}

func TestK43CatalogTargetConfirmationAndEndpointChangeAnthropicE2E(t *testing.T) {
	ctx := t.Context()
	t.Setenv("GAX_1E_TEST_KEY", "sk-env-secret-777")
	var mu sync.Mutex
	var bodies1, bodies2 [][]byte
	var auth1 []string
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io_ReadAll(r)
		mu.Lock()
		bodies1 = append(bodies1, b)
		auth1 = append(auth1, r.Header.Get("x-api-key"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(anthTextSSE("srv1 reply")))
	}))
	defer srv1.Close()
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io_ReadAll(r)
		mu.Lock()
		bodies2 = append(bodies2, b)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(anthTextSSE("srv2 reply")))
	}))
	defer srv2.Close()

	dir := t.TempDir()
	r, err := sdk.New(ctx, sdk.Options{DataDir: filepath.Join(dir, "data"), Auth: testEnvAuth{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	cat := r.Providers()
	rev, err := cat.SaveProvider(ctx, model.ProviderSpec{ID: "anth", Name: "Anth", APIType: "anthropic", Endpoint: srv1.URL, EnvVar: "GAX_1E_TEST_KEY"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	rev, err = cat.SaveModel(ctx, "anth", model.ModelSpec{ModelID: "claude-test", ContextWindow: 50000, MaxOutput: 3000}, rev)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cat.SetDefaultModel(ctx, model.ModelRef{Provider: "anth", Model: "claude-test"}, rev); err != nil {
		t.Fatal(err)
	}

	sess, err := r.Open(ctx, sdk.OpenOptions{CWD: dir, Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(context.Background())
	snap, _ := sess.Observer().Snapshot(ctx)
	if snap.Model.Provider != "anth" || snap.Model.Model != "claude-test" {
		t.Fatalf("new session did not pick catalog DefaultModel: %+v", snap.Model)
	}
	if snap.TargetConfirmed || snap.TargetChanged || snap.TargetID == "" || snap.TargetID == "anth/claude-test" {
		t.Fatalf("catalog target should start unconfirmed with binding-derived TargetID: %+v", snap)
	}
	// Unconfirmed -> zero network sends.
	rec, err := sess.Control().Submit(ctx, session.Input{ID: "u1", Route: session.Prompt, Text: "unconfirmed prompt"})
	if err != nil {
		t.Fatal(err)
	}
	ur, _ := sess.Control().WaitRun(ctx, rec.Run)
	if ur.Outcome != session.RunFailed || ur.Reason != "target_unconfirmed" {
		t.Fatalf("expected target_unconfirmed failure, got %+v", ur)
	}
	mu.Lock()
	if len(bodies1) != 0 {
		t.Fatalf("unconfirmed target sent %d HTTP requests", len(bodies1))
	}
	mu.Unlock()
	// Stale confirmation rejected.
	if _, err := sess.Config().ConfirmTarget(ctx, "stale-id"); !errors.Is(err, session.ErrStale) {
		t.Fatalf("stale ConfirmTarget err = %v", err)
	}
	if _, err := sess.Config().ConfirmTarget(ctx, snap.TargetID); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Config().SetThinking(ctx, model.ThinkingConfig{Level: "low", BudgetTokens: 1400}); err != nil {
		t.Fatal(err)
	}
	res1 := submitAndWait(t, sess, "u2", "hello over anthropic")
	if res1.Outcome != session.RunCompleted {
		t.Fatalf("confirmed anthropic run failed: %+v", res1)
	}
	mu.Lock()
	if len(bodies1) != 1 || auth1[0] != "sk-env-secret-777" {
		t.Fatalf("unexpected srv1 requests/auth: n=%d auth=%v", len(bodies1), auth1)
	}
	var wire1 map[string]any
	json.Unmarshal(bodies1[0], &wire1)
	mu.Unlock()
	if wire1["model"] != "claude-test" || wire1["max_tokens"].(float64) != 3000 {
		t.Fatalf("wire model/max_tokens mismatch: %v %v", wire1["model"], wire1["max_tokens"])
	}
	if th, ok := wire1["thinking"].(map[string]any); !ok || th["budget_tokens"].(float64) != 1400 {
		t.Fatalf("thinking budget not passed to anthropic wire: %v", wire1["thinking"])
	}

	// Endpoint change on same provider/model invalidates confirmation and TargetID.
	revNow := catRevision(t, cat)
	if _, err := cat.SaveProvider(ctx, model.ProviderSpec{ID: "anth", Name: "Anth", APIType: "anthropic", Endpoint: srv2.URL, EnvVar: "GAX_1E_TEST_KEY"}, revNow); err != nil {
		t.Fatal(err)
	}
	snap2, _ := sess.Observer().Snapshot(ctx)
	if snap2.TargetID == snap.TargetID || snap2.TargetConfirmed || !snap2.TargetChanged {
		t.Fatalf("endpoint change must change TargetID and invalidate confirmation: %+v", snap2)
	}
	if _, err := sess.Config().ConfirmTarget(ctx, snap.TargetID); !errors.Is(err, session.ErrStale) {
		t.Fatalf("old TargetID must fail ConfirmTarget after endpoint change: %v", err)
	}
	rec3, _ := sess.Control().Submit(ctx, session.Input{ID: "u3", Route: session.Prompt, Text: "should not send"})
	r3, _ := sess.Control().WaitRun(ctx, rec3.Run)
	mu.Lock()
	n2 := len(bodies2)
	mu.Unlock()
	if r3.Reason != "target_unconfirmed" || n2 != 0 {
		t.Fatalf("after endpoint change unconfirmed request hit network: res=%+v srv2hits=%d", r3, n2)
	}
	// Confirming new TargetID routes to new endpoint.
	if _, err := sess.Config().ConfirmTarget(ctx, snap2.TargetID); err != nil {
		t.Fatal(err)
	}
	if snap3, _ := sess.Observer().Snapshot(ctx); !snap3.TargetConfirmed || snap3.TargetChanged {
		t.Fatalf("confirmed target should clear TargetChanged: %+v", snap3)
	}
	res4 := submitAndWait(t, sess, "u4", "send to srv2")
	mu.Lock()
	n2After := len(bodies2)
	mu.Unlock()
	if res4.Outcome != session.RunCompleted || n2After != 1 {
		t.Fatalf("confirmed new target did not reach srv2: res=%+v n2=%d", res4, n2After)
	}
}

func catRevision(t *testing.T, cat model.Catalog) model.CatalogRevision {
	t.Helper()
	v, err := cat.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v.Revision
}

type providerFunc func(context.Context, model.Request, func(model.Delta) error) (model.Final, error)

func (f providerFunc) Generate(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	return f(ctx, req, emit)
}

func io_ReadAll(r *http.Request) ([]byte, error) {
	defer r.Body.Close()
	var buf bytes.Buffer
	_, err := buf.ReadFrom(r.Body)
	return buf.Bytes(), err
}

func TestK36OpenAIRetryThenSuccessAndBackoffTargetChangeStops(t *testing.T) {
	ctx := t.Context()
	t.Setenv("GAX_1E_OAI_KEY", "oai-test-key-xyz")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		_, _ = io_ReadAll(r)
		if n < 3 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"type":"rate_limit_error","message":"slow down"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(openAITextSSE("recovered after 429")))
	}))
	defer srv.Close()

	dir := t.TempDir()
	r, err := sdk.New(ctx, sdk.Options{DataDir: filepath.Join(dir, "data"), Auth: testEnvAuth{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	cat := r.Providers()
	rev, err := cat.SaveProvider(ctx, model.ProviderSpec{ID: "oai", Name: "OAI", APIType: "openai-compatible", Endpoint: srv.URL + "/v1", EnvVar: "GAX_1E_OAI_KEY"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = cat.SaveModel(ctx, "oai", model.ModelSpec{ModelID: "gpt-x", ContextWindow: 50000, MaxOutput: 2048}, rev)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := r.Open(ctx, sdk.OpenOptions{CWD: dir, Model: "oai/gpt-x", Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(context.Background())
	snap, _ := sess.Observer().Snapshot(ctx)
	if _, err := sess.Config().ConfirmTarget(ctx, snap.TargetID); err != nil {
		t.Fatal(err)
	}
	rr := submitAndWait(t, sess, "r429", "retry me")
	if rr.Outcome != session.RunCompleted || hits.Load() != 3 {
		t.Fatalf("expected retry success with 3 HTTP attempts, got res=%+v hits=%d", rr, hits.Load())
	}
	found := false
	for _, it := range openPages(t, sess) {
		if it.Message != nil {
			for _, p := range it.Message.Parts {
				if tx, ok := p.(message.Text); ok && string(tx) == "recovered after 429" {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatal("recovered assistant text missing from history")
	}

	// K43: first request returns 429 with Retry-After 2s only after target changed to another server.
	var firstStarted = make(chan struct{})
	release429 := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release429) }) })
	var s1Hits, s2Hits atomic.Int32
	s1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io_ReadAll(r)
		s1Hits.Add(1)
		close(firstStarted)
		<-release429
		w.Header().Set("Retry-After", "2")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"type":"rate_limit_error","message":"rate"}}`))
	}))
	defer s1.Close()
	s2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io_ReadAll(r)
		s2Hits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(openAITextSSE("should never happen")))
	}))
	defer s2.Close()

	rev = catRevision(t, cat)
	rev, err = cat.SaveProvider(ctx, model.ProviderSpec{ID: "oai", Name: "OAI", APIType: "openai-compatible", Endpoint: s1.URL, EnvVar: "GAX_1E_OAI_KEY"}, rev)
	if err != nil {
		t.Fatal(err)
	}
	sess2, err := r.Open(ctx, sdk.OpenOptions{CWD: dir, Model: "oai/gpt-x", Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close(context.Background())
	snap2, _ := sess2.Observer().Snapshot(ctx)
	if _, err := sess2.Config().ConfirmTarget(ctx, snap2.TargetID); err != nil {
		t.Fatal(err)
	}
	subRes, err := sess2.Control().Submit(ctx, session.Input{ID: "backoff-target", Route: session.Prompt, Text: "trigger backoff"})
	if err != nil {
		t.Fatal(err)
	}
	<-firstStarted
	// Change endpoint during in-flight request so subsequent backoff must abort.
	_, err = cat.SaveProvider(ctx, model.ProviderSpec{ID: "oai", Name: "OAI", APIType: "openai-compatible", Endpoint: s2.URL, EnvVar: "GAX_1E_OAI_KEY"}, rev)
	if err != nil {
		t.Fatal(err)
	}
	releaseOnce.Do(func() { close(release429) })
	start := time.Now()
	doneRun, err := sess2.Control().WaitRun(ctx, subRes.Run)
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	if doneRun.Outcome != session.RunFailed {
		t.Fatalf("expected failed run after target switch in backoff, got %+v", doneRun)
	}
	if s1Hits.Load() != 1 || s2Hits.Load() != 0 {
		t.Fatalf("target changed during backoff must not retry: s1=%d s2=%d", s1Hits.Load(), s2Hits.Load())
	}
	if elapsed > 1*time.Second {
		t.Fatalf("backoff did not abort promptly after target change: %v", elapsed)
	}

	// 401 auth failure: no retry, no secret in public reason.
	t.Setenv("GAX_1E_OAI_KEY", "super-secret-key-123456")
	var authHits atomic.Int32
	s401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io_ReadAll(r)
		authHits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key super-secret-key-123456"}}`))
	}))
	defer s401.Close()
	rev = catRevision(t, cat)
	rev, err = cat.SaveProvider(ctx, model.ProviderSpec{ID: "oai", Name: "OAI", APIType: "openai-compatible", Endpoint: s401.URL, EnvVar: "GAX_1E_OAI_KEY"}, rev)
	if err != nil {
		t.Fatal(err)
	}
	_, err = cat.SaveModel(ctx, "oai", model.ModelSpec{ModelID: "gpt-y", ContextWindow: 50000, MaxOutput: 100}, rev)
	if err != nil {
		t.Fatal(err)
	}
	sess3, err := r.Open(ctx, sdk.OpenOptions{CWD: dir, Model: "oai/gpt-y", Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sess3.Close(context.Background())
	snap3, _ := sess3.Observer().Snapshot(ctx)
	if _, err := sess3.Config().ConfirmTarget(ctx, snap3.TargetID); err != nil {
		t.Fatal(err)
	}
	recA, _ := sess3.Control().Submit(ctx, session.Input{ID: "auth1", Route: session.Prompt, Text: "auth fail"})
	ra, _ := sess3.Control().WaitRun(ctx, recA.Run)
	if ra.Outcome != session.RunFailed || authHits.Load() != 1 || strings.Contains(ra.Reason, "super-secret") {
		t.Fatalf("auth failure retry/leak check failed: res=%+v hits=%d", ra, authHits.Load())
	}
}

func TestK23StopLengthWholeBatchRejectedOverRealOpenAIS5b(t *testing.T) {
	ctx := t.Context()
	t.Setenv("GAX_1E_K23_KEY", "k23-key")
	dir := t.TempDir()
	cwd := t.TempDir()
	targetFile := filepath.Join(cwd, "never_written.txt")
	args, _ := json.Marshal(map[string]string{"path": targetFile, "content": "SHOULD NOT BE WRITTEN"})
	fullArgs := string(args)
	half := len(fullArgs) / 2

	var trunc atomic.Bool
	trunc.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io_ReadAll(r)
		w.Header().Set("Content-Type", "text/event-stream")
		if trunc.Load() {
			// Mix a complete-looking tool call with finish_reason length: whole batch must be rejected.
			c1, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_len1", "type": "function", "function": map[string]any{"name": "write", "arguments": fullArgs[:half]}}}}, "finish_reason": nil}}})
			c2, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "function": map[string]any{"arguments": fullArgs[half:]}}}}, "finish_reason": nil}}})
			fmt.Fprintf(w, "data: %s\n\ndata: %s\n\n", c1, c2)
			fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":20}}\n\ndata: [DONE]\n\n")
			return
		}
		_, _ = w.Write([]byte(openAITextSSE("clean continue")))
	}))
	defer srv.Close()

	r, err := sdk.New(ctx, sdk.Options{DataDir: filepath.Join(dir, "data"), Auth: testEnvAuth{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	cat := r.Providers()
	rev, err := cat.SaveProvider(ctx, model.ProviderSpec{ID: "k23p", Name: "K23", APIType: "openai-compatible", Endpoint: srv.URL, EnvVar: "GAX_1E_K23_KEY"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = cat.SaveModel(ctx, "k23p", model.ModelSpec{ModelID: "m", ContextWindow: 50000, MaxOutput: 2048}, rev)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := r.Open(ctx, sdk.OpenOptions{CWD: cwd, Model: "k23p/m", Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close(context.Background())
	enableToolsForTest(t, sess)
	snap, _ := sess.Observer().Snapshot(ctx)
	if _, err := sess.Config().ConfirmTarget(ctx, snap.TargetID); err != nil {
		t.Fatal(err)
	}

	rec, err := sess.Control().Submit(ctx, session.Input{ID: "k23-1", Route: session.Prompt, Text: "call write"})
	if err != nil {
		t.Fatal(err)
	}
	rr, _ := sess.Control().WaitRun(ctx, rec.Run)
	if rr.Outcome != session.RunFailed || rr.Reason != "output_truncated" {
		t.Fatalf("StopLength must fail with output_truncated: %+v", rr)
	}
	if _, err := os.Stat(targetFile); !os.IsNotExist(err) {
		t.Fatal("truncated tool call executed side-effect file write!")
	}
	for _, it := range openPages(t, sess) {
		if it.Message == nil {
			continue
		}
		for _, p := range it.Message.Parts {
			switch p.(type) {
			case message.Result, message.Call:
				t.Fatalf("truncated batch persisted call/result into history: %+v", it)
			}
		}
	}

	// Explicit Continue resumes from clean committed path.
	trunc.Store(false)
	crec, err := sess.Control().Submit(ctx, session.Input{ID: "k23-cont", Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	cr, _ := sess.Control().WaitRun(ctx, crec.Run)
	if cr.Outcome != session.RunCompleted {
		t.Fatalf("Continue after output_truncated failed: %+v", cr)
	}
}

func TestK56ToolImageEncodedByBothAdaptersViaSession(t *testing.T) {
	ctx := t.Context()
	cwd := t.TempDir()
	// Write a valid tiny PNG file.
	f, err := os.Create(filepath.Join(cwd, "pic.png"))
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 3, 2))
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	f.Close()

	t.Setenv("GAX_1E_IMG_KEY", "img-key")
	var anthBodies, oaiBodies [][]byte
	var anthHits, oaiHits atomic.Int32
	anthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io_ReadAll(r)
		n := anthHits.Add(1)
		muBodiesLock.Lock()
		anthBodies = append(anthBodies, b)
		muBodiesLock.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			// Tool use read pic.png.
			sse := strings.Join([]string{
				`{"type":"message_start","message":{"usage":{"input_tokens":5,"output_tokens":1}}}`,
				`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tu_img1","name":"read","input":{}}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"pic.png\"}"}}`,
				`{"type":"content_block_stop","index":0}`,
				`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":4}}`,
				`{"type":"message_stop"}`,
			}, "\n\n")
			var b strings.Builder
			for _, line := range strings.Split(sse, "\n\n") {
				b.WriteString("data: " + line + "\n\n")
			}
			_, _ = w.Write([]byte(b.String()))
			return
		}
		_, _ = w.Write([]byte(anthTextSSE("anth saw image")))
	}))
	defer anthSrv.Close()
	oaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io_ReadAll(r)
		n := oaiHits.Add(1)
		muBodiesLock.Lock()
		oaiBodies = append(oaiBodies, b)
		muBodiesLock.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			c1 := `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_img1","type":"function","function":{"name":"read","arguments":"{\"path\":\"pic.png\"}"}}]}}]}`
			fmt.Fprint(w, "data: "+c1+"\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		_, _ = w.Write([]byte(openAITextSSE("oai saw image")))
	}))
	defer oaiSrv.Close()

	for _, tc := range []struct {
		id, api, endpoint, modelID string
	}{
		{"anthimg", "anthropic", anthSrv.URL, "claude-v"},
		{"oaiimg", "openai-compatible", oaiSrv.URL, "gpt-v"},
	} {
		t.Run(tc.api, func(t *testing.T) {
			dir := t.TempDir()
			r, err := sdk.New(ctx, sdk.Options{DataDir: filepath.Join(dir, "data"), Auth: testEnvAuth{}})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close(context.Background())
			cat := r.Providers()
			rev, err := cat.SaveProvider(ctx, model.ProviderSpec{ID: tc.id, Name: tc.id, APIType: tc.api, Endpoint: tc.endpoint, EnvVar: "GAX_1E_IMG_KEY"}, 1)
			if err != nil {
				t.Fatal(err)
			}
			_, err = cat.SaveModel(ctx, tc.id, model.ModelSpec{ModelID: tc.modelID, ContextWindow: 50000, MaxOutput: 2048}, rev)
			if err != nil {
				t.Fatal(err)
			}
			sess, err := r.Open(ctx, sdk.OpenOptions{CWD: cwd, Model: tc.id + "/" + tc.modelID, Interactive: true})
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close(ctx)
			enableToolsForTest(t, sess)
			snap, _ := sess.Observer().Snapshot(ctx)
			if _, err := sess.Config().ConfirmTarget(ctx, snap.TargetID); err != nil {
				t.Fatal(err)
			}
			res := submitAndWait(t, sess, "img-run", "read the picture")
			if res.Outcome != session.RunCompleted {
				t.Fatalf("image tool run failed: %+v", res)
			}
			muBodiesLock.Lock()
			defer muBodiesLock.Unlock()
			bodies := anthBodies
			if tc.api != "anthropic" {
				bodies = oaiBodies
			}
			if len(bodies) < 2 {
				t.Fatalf("expected 2 requests, got %d", len(bodies))
			}
			second := string(bodies[len(bodies)-1])
			if tc.api == "anthropic" {
				if !strings.Contains(second, `"type":"image"`) || !strings.Contains(second, `"media_type":"image/png"`) || !strings.Contains(second, `"tool_use_id":"tu_img1"`) {
					t.Fatalf("anthropic tool image not encoded properly: %s", second)
				}
			} else {
				if !strings.Contains(second, "data:image/png;base64,") || !strings.Contains(second, `"tool_call_id":"call_img1"`) {
					t.Fatalf("openai tool image derived context missing: %s", second)
				}
			}
			if strings.Count(second, `"pic.png"`) > 4 {
				t.Fatalf("suspicious duplicate image payload count: %s", second)
			}
		})
	}
}

var muBodiesLock sync.Mutex
