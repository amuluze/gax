package providers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

// testEnvAuth is test-only: production bindings always receive the encrypted
// SQLite resolver from Runtime; this preserves env-seeded fixtures.
type testEnvAuth struct{}

func (testEnvAuth) Resolve(ctx context.Context, target model.TargetDescriptor) (model.Credential, error) {
	if err := ctx.Err(); err != nil {
		return model.Credential{}, err
	}
	src := target.CredentialSource
	if src == "" || src == "none" {
		if src == "" {
			src = "none"
		}
		return model.Credential{Source: src}, nil
	}
	if strings.HasPrefix(src, "env:") {
		name := strings.TrimPrefix(src, "env:")
		if name != "" {
			if val, ok := os.LookupEnv(name); ok && val != "" {
				return model.Credential{Source: src, Kind: "api-key", Value: val}, nil
			}
		}
	}
	return model.Credential{}, &model.Error{Category: model.ErrorAuth, Replayable: false, Attempts: 0}
}

func bindFor(t *testing.T, f model.ProtocolFactory, spec model.ProviderSpec, models ...string) model.ProviderBinding {
	t.Helper()
	targets := make([]model.TargetDescriptor, len(models))
	for i, m := range models {
		targets[i] = model.TargetDescriptor{
			Provider:         spec.ID,
			Model:            m,
			Protocol:         spec.APIType,
			Endpoint:         spec.Endpoint,
			CredentialSource: model.CredentialSourceForEnv(spec.EnvVar),
			Generation:       "g1",
		}
	}
	b, err := f.New(context.Background(), spec, targets, testEnvAuth{})
	if err != nil {
		t.Fatalf("bind: %v", err)
	}
	return b
}

func baseReq(modelID string) model.Request {
	return model.Request{Model: modelID, MaxAttempts: 1, Attempt: 1, MaxOutput: 2048}
}

func sseWrite(w http.ResponseWriter, event, data string) {
	if event != "" {
		fmt.Fprintf(w, "event: %s\n", event)
	}
	fmt.Fprintf(w, "data: %s\n\n", data)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func TestDefaultAuthDeniesEnvAndSecretHygiene(t *testing.T) {
	r := denyAuthResolver{}
	ctx := context.Background()
	c, err := r.Resolve(ctx, model.TargetDescriptor{CredentialSource: "none"})
	if err != nil || c.Value != "" || c.Source != "none" {
		t.Fatalf("none: %+v %v", c, err)
	}
	c, err = r.Resolve(ctx, model.TargetDescriptor{CredentialSource: ""})
	if err != nil || c.Source != "none" {
		t.Fatalf("empty: %+v %v", c, err)
	}
	t.Setenv("GAX_TEST_SECRET_1E", "super-secret-token-xyz")
	if _, err := r.Resolve(ctx, model.TargetDescriptor{CredentialSource: "env:GAX_TEST_SECRET_1E"}); err == nil {
		t.Fatal("default resolver must not read environment credentials")
	}
	t.Setenv("GAX_TEST_SECRET_EMPTY_1E", "")
	for _, src := range []string{"env:GAX_TEST_SECRET_MISSING_1E", "env:GAX_TEST_SECRET_EMPTY_1E", "acct:work"} {
		_, err := r.Resolve(ctx, model.TargetDescriptor{CredentialSource: src})
		var me *model.Error
		if !errors.As(err, &me) || me.Category != model.ErrorAuth || me.Replayable || me.Attempts != 0 {
			t.Fatalf("auth err for %s: %#v", src, err)
		}
		s := fmt.Sprintf("%v %+v", err, err)
		if strings.Contains(s, "super-secret-token-xyz") {
			t.Fatalf("secret leaked: %s", s)
		}
		if u := errors.Unwrap(err); u != nil {
			t.Fatalf("unexpected unwrap: %v", u)
		}
	}
}

func TestFactoryValidationAndDemo(t *testing.T) {
	f := AnthropicFactory()
	spec := model.ProviderSpec{ID: "p1", APIType: "anthropic", Endpoint: "http://127.0.0.1:8080/", EnvVar: "KEY"}
	good := model.TargetDescriptor{Provider: "p1", Model: "m", Protocol: "anthropic", Endpoint: "http://127.0.0.1:8080", CredentialSource: "env:KEY"}
	cases := []model.TargetDescriptor{
		{Provider: "other", Model: "m", Protocol: "anthropic", Endpoint: "http://127.0.0.1:8080", CredentialSource: "env:KEY"},
		{Provider: "p1", Model: "m", Protocol: "openai-compatible", Endpoint: "http://127.0.0.1:8080", CredentialSource: "env:KEY"},
		{Provider: "p1", Model: "m", Protocol: "anthropic", Endpoint: "http://127.0.0.1:9999", CredentialSource: "env:KEY"},
		{Provider: "p1", Model: "m", Protocol: "anthropic", Endpoint: "http://127.0.0.1:8080", CredentialSource: "env:OTHER"},
	}
	for i, target := range cases {
		b, err := f.New(context.Background(), spec, []model.TargetDescriptor{good, target}, denyAuthResolver{})
		if err == nil || !errors.Is(err, model.ErrCatalogInvalid) || b.Provider != nil || len(b.Targets) != 0 {
			t.Fatalf("case %d expected invalid binding: %+v %v", i, b, err)
		}
	}
	if _, err := f.New(context.Background(), model.ProviderSpec{ID: "p1", APIType: "anthropic", Endpoint: "not-a-url"}, nil, denyAuthResolver{}); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("bad endpoint: %v", err)
	}
	df := DemoFactory()
	if df.Info.APIType != "demo" || df.Info.DisplayName != "Demo" {
		t.Fatalf("demo info: %+v", df.Info)
	}
	db, err := df.New(context.Background(), model.ProviderSpec{ID: "demo", APIType: "demo"}, []model.TargetDescriptor{{Provider: "demo", Model: "offline", Protocol: "demo", CredentialSource: "none"}}, denyAuthResolver{})
	if err != nil {
		t.Fatalf("demo bind: %v", err)
	}
	fin, err := db.Provider.Generate(t.Context(), model.Request{Model: "offline", MaxAttempts: 1, MaxOutput: 16}, func(model.Delta) error { return nil })
	if err != nil || fin.Attempts != 0 {
		t.Fatalf("demo generate: %+v %v", fin, err)
	}
	if _, err := df.New(context.Background(), model.ProviderSpec{ID: "demo", APIType: "demo", Endpoint: "http://x"}, nil, nil); err == nil {
		t.Fatal("demo with endpoint accepted")
	}
}

func TestAnthropicWireAndScopeAndStreamS6(t *testing.T) {
	t.Setenv("GAX_ANTH_KEY_1E", "sk-ant-secret-1e")
	var gotHeader string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("path %s", r.URL.Path)
		}
		gotHeader = r.Header.Get("x-api-key")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		sseWrite(w, "message_start", `{"type":"message_start","message":{"usage":{"input_tokens":42,"output_tokens":1}}}`)
		sseWrite(w, "content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		sseWrite(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello "}}`)
		sseWrite(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"world"}}`)
		sseWrite(w, "content_block_stop", `{"type":"content_block_stop","index":0}`)
		sseWrite(w, "content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_1","name":"read","input":{}}}`)
		sseWrite(w, "content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`)
		sseWrite(w, "content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"a.go\"}"}}`)
		sseWrite(w, "content_block_stop", `{"type":"content_block_stop","index":1}`)
		sseWrite(w, "content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"thinking","thinking":""}}`)
		sseWrite(w, "content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"thinking_delta","thinking":"plan"}}`)
		sseWrite(w, "content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"signature_delta","signature":"sig123"}}`)
		sseWrite(w, "content_block_stop", `{"type":"content_block_stop","index":2}`)
		sseWrite(w, "message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":17}}`)
		sseWrite(w, "message_stop", `{"type":"message_stop"}`)
	}))
	defer srv.Close()

	spec := model.ProviderSpec{ID: "an", APIType: "anthropic", Endpoint: srv.URL + "/v1", EnvVar: "GAX_ANTH_KEY_1E"}
	b := bindFor(t, AnthropicFactory(), spec, "claude-x")
	target := b.Targets[0]
	otherDesc := target
	otherDesc.Generation = "g2"
	otherDesc.Endpoint = srv.URL + "/other"
	oldScope := scopeForTarget(otherDesc)

	callID := message.CallID("call_0")
	resBlob := message.Blob{ID: "raw1", MediaType: "application/pdf"}
	history := []message.Message{
		{Role: "assistant", Parts: []message.Part{
			message.Opaque{Scope: oldScope, Kind: "anthropic_thinking", Data: []byte(`{"type":"thinking","thinking":"OLD_SCOPE","signature":"s"}`)},
			message.Opaque{Scope: scopeForTarget(target), Kind: "anthropic_thinking", Data: []byte(`{"type":"thinking","thinking":"KEEP_ME","signature":"sig"}`)},
			message.Call{ID: callID, Name: "read", Arguments: `{"path":"a.go"}`},
		}},
		{Role: "tool", Parts: []message.Part{
			message.Result{For: callID, Text: "part1", RawBlob: &resBlob, Artifacts: []message.Blob{resBlob}},
		}},
		{Role: "tool", Parts: []message.Part{
			message.Result{For: "call_00", Text: "part2"},
		}},
	}
	req := baseReq("claude-x")
	req.System = []string{"sys1", "sys2"}
	req.History = history
	req.MaxOutput = 4096
	req.Thinking = model.ThinkingConfig{Level: "exotic-level"}
	req.Tools = []model.ToolSpec{{Name: "read", Description: "Read file", Schema: `{"type":"object"}`}}
	req.ToolChoice = model.ToolChoice{Mode: "required"}

	var streamed strings.Builder
	fin, err := b.Provider.Generate(t.Context(), req, func(d model.Delta) error {
		if d.Kind == "text" {
			streamed.WriteString(d.Fragment)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("gen: %v", err)
	}
	if gotHeader != "sk-ant-secret-1e" {
		t.Fatalf("header %q", gotHeader)
	}
	if int(body["max_tokens"].(float64)) != 4096 || body["model"] != "claude-x" {
		t.Fatalf("body tokens/model: %+v", body)
	}
	th := body["thinking"].(map[string]any)
	bt := int(th["budget_tokens"].(float64))
	if bt < 1024 || bt >= 4096 {
		t.Fatalf("budget %d", bt)
	}
	foundNote := false
	for _, n := range fin.Notes {
		if strings.Contains(n, "thinking level mapped to") {
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatalf("notes %v", fin.Notes)
	}
	msgs := body["messages"].([]any)
	// assistant with Opaque+tool_use, then one merged user message with 2 tool results
	if len(msgs) != 2 {
		t.Fatalf("messages len %d: %+v", len(msgs), msgs)
	}
	assistantBlocks := msgs[0].(map[string]any)["content"].([]any)
	rawAsst, _ := json.Marshal(assistantBlocks)
	if strings.Contains(string(rawAsst), "OLD_SCOPE") || !strings.Contains(string(rawAsst), "KEEP_ME") {
		t.Fatalf("opaque filtering wrong: %s", rawAsst)
	}
	toolUser := msgs[1].(map[string]any)
	if toolUser["role"] != "user" || len(toolUser["content"].([]any)) != 2 {
		t.Fatalf("tool merge wrong: %+v", toolUser)
	}
	rawBody, _ := json.Marshal(body)
	if strings.Contains(string(rawBody), resBlob.ID) {
		t.Fatal("artifacts leaked")
	}
	if fin.Stop != model.StopToolCalls || fin.Attempts != 1 || streamed.String() != "Hello world" {
		t.Fatalf("final: %+v streamed=%q", fin, streamed.String())
	}
	if fin.Usage.Input == nil || *fin.Usage.Input != 42 || fin.Usage.Output == nil || *fin.Usage.Output != 17 {
		t.Fatalf("usage: %+v", fin.Usage)
	}
	var gotCall bool
	var gotThinking bool
	for _, p := range fin.Assistant.Parts {
		switch v := p.(type) {
		case message.Call:
			gotCall = true
			if v.ID != "call_1" || v.Name != "read" {
				t.Fatalf("call: %+v", v)
			}
			var obj map[string]string
			if err := json.Unmarshal([]byte(v.Arguments), &obj); err != nil || obj["path"] != "a.go" {
				t.Fatalf("args %q err %v", v.Arguments, err)
			}
		case message.Opaque:
			if v.Kind == "anthropic_thinking" {
				gotThinking = true
				if v.Scope != scopeForTarget(target) {
					t.Fatalf("scope mismatch: %+v", v.Scope)
				}
			}
		}
	}
	if !gotCall || !gotThinking {
		t.Fatalf("missing parts: %+v", fin.Assistant.Parts)
	}
}

func TestAnthropicToolChoiceAndStopLengthAndBudgetS5b(t *testing.T) {
	var gotChoice map[string]any
	var gotBudget float64
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		gotChoice, _ = body["tool_choice"].(map[string]any)
		if th, ok := body["thinking"].(map[string]any); ok {
			gotBudget, _ = th["budget_tokens"].(float64)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		sseWrite(w, "message_start", `{"type":"message_start","message":{"usage":{"input_tokens":1}}}`)
		sseWrite(w, "content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"f","input":{}}}`)
		sseWrite(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"x\":1}"}}`)
		sseWrite(w, "message_delta", `{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":5}}`)
	}))
	defer srv2.Close()
	spec := model.ProviderSpec{ID: "an", APIType: "anthropic", Endpoint: srv2.URL, EnvVar: ""}
	b := bindFor(t, AnthropicFactory(), spec, "m")
	req := baseReq("m")
	req.MaxOutput = 1500
	req.Thinking = model.ThinkingConfig{Level: "high", BudgetTokens: 99999}
	req.ToolChoice = model.ToolChoice{Mode: "named", Name: "f"}
	fin, err := b.Provider.Generate(t.Context(), req, func(model.Delta) error { return nil })
	if gotChoice == nil || gotChoice["type"] != "tool" || gotChoice["name"] != "f" || gotBudget < 1024 || gotBudget >= 1500 {
		t.Fatalf("choice=%v budget=%v", gotChoice, gotBudget)
	}
	if err != nil || fin.Stop != model.StopLength || fin.Attempts != 1 {
		t.Fatalf("fin %+v err %v", fin, err)
	}
	if len(fin.Assistant.Parts) != 1 {
		t.Fatalf("parts %+v", fin.Assistant.Parts)
	}
	if c, ok := fin.Assistant.Parts[0].(message.Call); !ok || c.Arguments != `{"x":1}` {
		t.Fatalf("call %+v", fin.Assistant.Parts[0])
	}
}

type trackedReader struct {
	data   string
	closed *int32
	pos    int
}

func (t *trackedReader) Read(p []byte) (int, error) {
	if t.pos >= len(t.data) {
		return 0, io.EOF
	}
	n := copy(p, t.data[t.pos:])
	t.pos += n
	return n, nil
}
func (t *trackedReader) Close() error { atomic.AddInt32(t.closed, 1); return nil }

type strictAttachments struct {
	allow map[string]bool
	open  []string
}

func (r *strictAttachments) Open(ctx context.Context, b message.Blob) (io.ReadCloser, error) {
	r.open = append(r.open, b.ID)
	if !r.allow[b.ID] {
		return nil, errors.New("not allowed")
	}
	var closed int32
	rc := &trackedReader{data: "BYTES_" + b.ID, closed: &closed}
	return &closeCheckRC{trackedReader: rc, closedPtr: rc.closed}, nil
}

type closeCheckRC struct {
	*trackedReader
	closedPtr *int32
}

func TestImagesK25K56BothAdapters(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fac    model.ProtocolFactory
		apiTyp string
	}{{"anthropic", AnthropicFactory(), "anthropic"}, {"openai", OpenAICompatibleFactory(), "openai-compatible"}} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			var lastBody []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				lastBody, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				if tc.apiTyp == "anthropic" {
					sseWrite(w, "message_start", `{"type":"message_start","message":{"usage":{"input_tokens":1}}}`)
					sseWrite(w, "message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`)
					sseWrite(w, "message_stop", `{"type":"message_stop"}`)
				} else {
					sseWrite(w, "", `{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`)
					sseWrite(w, "", `[DONE]`)
				}
			}))
			defer srv.Close()
			spec := model.ProviderSpec{ID: "p", APIType: tc.apiTyp, Endpoint: srv.URL}
			b := bindFor(t, tc.fac, spec, "m")

			raw := message.Blob{ID: "raw-blob", MediaType: "image/png"}
			art := message.Blob{ID: "artifact-blob", MediaType: "image/png"}
			userImg := message.Blob{ID: "user-img", MediaType: "image/png"}
			toolImg := message.Blob{ID: "tool-img", MediaType: "image/jpeg"}
			ad := &strictAttachments{allow: map[string]bool{"user-img": true, "tool-img": true}}
			req := baseReq("m")
			req.Attachments = ad
			req.History = []message.Message{
				{Role: "user", Parts: []message.Part{message.Attachment{Ref: userImg}}},
				{Role: "tool", Parts: []message.Part{message.Result{For: "c1", Text: "txt", Images: []message.Attachment{{Ref: toolImg}}, Artifacts: []message.Blob{art}, RawBlob: &raw}}},
			}
			fin, err := b.Provider.Generate(t.Context(), req, func(model.Delta) error { return nil })
			if err != nil || fin.Attempts != 1 {
				t.Fatalf("gen: %+v %v", fin, err)
			}
			bodyStr := string(lastBody)
			for _, blob := range []message.Blob{userImg, toolImg} {
				wantB64 := base64.StdEncoding.EncodeToString([]byte("BYTES_" + blob.ID))
				if !strings.Contains(bodyStr, wantB64) {
					t.Fatalf("missing base64 of %s in body", blob.ID)
				}
			}
			if strings.Contains(bodyStr, art.ID) || strings.Contains(bodyStr, raw.ID) {
				t.Fatalf("artifact or raw blob leaked in body: %s", bodyStr)
			}
			for _, id := range ad.open {
				if id != "user-img" && id != "tool-img" {
					t.Fatalf("opened unauthorized blob %s", id)
				}
			}

			// Nil reader with visible images -> Unsupported, Attempts 0, zero HTTP
			hits.Store(0)
			ad.open = nil
			req.Attachments = nil
			_, err = b.Provider.Generate(t.Context(), req, func(model.Delta) error { return nil })
			assertUnsupportedZero(t, err, &hits)

			// Reader error -> Unsupported, zero HTTP
			req.Attachments = &strictAttachments{allow: map[string]bool{}}
			_, err = b.Provider.Generate(t.Context(), req, func(model.Delta) error { return nil })
			assertUnsupportedZero(t, err, &hits)

			// Non-image media type -> Unsupported, zero HTTP
			adBadType := &strictAttachments{allow: map[string]bool{"user-img": true}}
			req.Attachments = adBadType
			badHist := []message.Message{{Role: "user", Parts: []message.Part{message.Attachment{Ref: message.Blob{ID: "user-img", MediaType: "text/plain"}}}}}
			req.History = badHist
			_, err = b.Provider.Generate(t.Context(), req, func(model.Delta) error { return nil })
			assertUnsupportedZero(t, err, &hits)
			_ = fin
		})
	}
}

func assertUnsupportedZero(t *testing.T, err error, hits *atomic.Int32) {
	t.Helper()
	var me *model.Error
	if !errors.As(err, &me) || me.Category != model.ErrorUnsupported || me.Attempts != 0 || hits.Load() != 0 {
		t.Fatalf("expected unsupported attempts 0 zero hits, got err=%v hits=%d", err, hits.Load())
	}
}

func TestOpenAIWireToolCallsAndStream(t *testing.T) {
	t.Setenv("GAX_OAI_KEY_1E", "sk-openai-secret-1e")
	var authHeader string
	var reqBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path %s", r.URL.Path)
		}
		authHeader = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&reqBody)
		w.Header().Set("Content-Type", "text/event-stream")
		sseWrite(w, "", `{"choices":[{"delta":{"role":"assistant","content":"Thinking"},"finish_reason":null}]}`)
		sseWrite(w, "", `{"choices":[{"delta":{"content":" more"},"finish_reason":null}]}`)
		sseWrite(w, "", `{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"c2","function":{"name":"second","arguments":"{\"b\":"}}]},"finish_reason":null}]}`)
		sseWrite(w, "", `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"first","arguments":"{\"a\":1"}}]},"finish_reason":null}]}`)
		sseWrite(w, "", `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":""}},{"index":1,"function":{"arguments":"2}"}}]},"finish_reason":"tool_calls"}]}`)
		sseWrite(w, "", `{"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7}}`)
		sseWrite(w, "", `[DONE]`)
	}))
	defer srv.Close()
	spec := model.ProviderSpec{ID: "oai", APIType: "openai-compatible", Endpoint: srv.URL, EnvVar: "GAX_OAI_KEY_1E"}
	b := bindFor(t, OpenAICompatibleFactory(), spec, "gpt-test")
	req := baseReq("gpt-test")
	req.MaxOutput = 777
	req.System = []string{"s1", "s2"}
	req.ToolChoice = model.ToolChoice{Mode: "none"}
	req.Thinking = model.ThinkingConfig{Level: "high"}
	req.Tools = []model.ToolSpec{{Name: "first", Description: "d", Schema: `{"type":"object"}`}}
	req.History = []message.Message{
		{Role: "assistant", Parts: []message.Part{message.Call{ID: "old", Name: "first", Arguments: `{"k":"v"}`}}},
		{Role: "tool", Parts: []message.Part{message.Result{For: "old", Text: "result text"}}},
	}
	fin, err := b.Provider.Generate(t.Context(), req, func(model.Delta) error { return nil })
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if authHeader != "Bearer sk-openai-secret-1e" || int(reqBody["max_tokens"].(float64)) != 777 {
		t.Fatalf("auth/max_tokens: %q %+v", authHeader, reqBody)
	}
	if reqBody["tool_choice"] != "none" || reqBody["reasoning_effort"] != "high" {
		t.Fatalf("choice/thinking: %+v", reqBody)
	}
	msgs := reqBody["messages"].([]any)
	if msgs[0].(map[string]any)["role"] != "system" || msgs[1].(map[string]any)["role"] != "system" {
		t.Fatalf("system messages: %+v", msgs)
	}
	asst := msgs[2].(map[string]any)
	calls := asst["tool_calls"].([]any)
	argsStr := calls[0].(map[string]any)["function"].(map[string]any)["arguments"].(string)
	var argsObj map[string]string
	if err := json.Unmarshal([]byte(argsStr), &argsObj); err != nil || argsObj["k"] != "v" {
		t.Fatalf("arguments double encode failed: %q %v", argsStr, err)
	}
	toolMsg := msgs[3].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "old" || toolMsg["content"] != "result text" {
		t.Fatalf("tool message: %+v", toolMsg)
	}
	if fin.Stop != model.StopToolCalls || fin.Usage.Input == nil || *fin.Usage.Input != 11 || fin.Usage.Output == nil || *fin.Usage.Output != 7 {
		t.Fatalf("final: %+v", fin)
	}
	if len(fin.Assistant.Parts) != 3 {
		t.Fatalf("parts count: %+v", fin.Assistant.Parts)
	}
	c0 := fin.Assistant.Parts[1].(message.Call)
	c1 := fin.Assistant.Parts[2].(message.Call)
	if c0.ID != "c1" || c0.Arguments != `{"a":1` || c1.ID != "c2" || c1.Arguments != `{"b":2}` {
		t.Fatalf("calls order/args: %+v %+v", c0, c1)
	}
}

func TestOpenAIStopLengthPartialJSONAndToolImagesS5b(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		sseWrite(w, "", `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"edit","arguments":"{\"file\":"}}]},"finish_reason":null}]}`)
		sseWrite(w, "", `{"choices":[{"delta":{},"finish_reason":"length"}]}`)
	}))
	defer srv.Close()
	spec := model.ProviderSpec{ID: "oai", APIType: "openai-compatible", Endpoint: srv.URL + "/v1"}
	b := bindFor(t, OpenAICompatibleFactory(), spec, "m")
	fin, err := b.Provider.Generate(t.Context(), baseReq("m"), func(model.Delta) error { return nil })
	if err != nil || fin.Stop != model.StopLength || fin.Attempts != 1 {
		t.Fatalf("fin %+v err %v", fin, err)
	}
	c := fin.Assistant.Parts[0].(message.Call)
	if c.Arguments != `{"file":` {
		t.Fatalf("partial args %q", c.Arguments)
	}
}

func TestErrorMatrixAndCancellationBothAdapters(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fac    model.ProtocolFactory
		apiTyp string
		path   string
	}{
		{"anthropic", AnthropicFactory(), "anthropic", "/v1/messages"},
		{"openai", OpenAICompatibleFactory(), "openai-compatible", "/chat/completions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Header.Get("X-Test-Case") {
				default:
					// select behavior via model name in body? decode body
				}
				b, _ := io.ReadAll(r.Body)
				mode := string(b)
				switch {
				case strings.Contains(mode, "case429"):
					w.Header().Set("Retry-After", "3")
					w.WriteHeader(429)
					io.WriteString(w, `{"error":{"type":"rate_limit_error","message":"slow down"}}`)
				case strings.Contains(mode, "case529"):
					w.WriteHeader(529)
					io.WriteString(w, "overloaded")
				case strings.Contains(mode, "case401"):
					w.WriteHeader(401)
					io.WriteString(w, "invalid x-api-key super-secret-value")
				case strings.Contains(mode, "case400ctx"):
					w.WriteHeader(400)
					io.WriteString(w, `{"error":{"message":"prompt is too long: 200000 tokens > 100000"}}`)
				case strings.Contains(mode, "case400other"):
					w.WriteHeader(400)
					io.WriteString(w, `{"error":{"message":"bad tool schema"}}`)
				case strings.Contains(mode, "caseCancel"):
					w.Header().Set("Content-Type", "text/event-stream")
					fl := w.(http.Flusher)
					if tc.apiTyp == "anthropic" {
						sseWrite(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`)
					} else {
						sseWrite(w, "", `{"choices":[{"delta":{"content":"partial"}}]}`)
					}
					fl.Flush()
					<-r.Context().Done()
				case strings.Contains(mode, "caseMidErr"):
					w.Header().Set("Content-Type", "text/event-stream")
					if tc.apiTyp == "anthropic" {
						sseWrite(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`)
						sseWrite(w, "error", `{"type":"error","error":{"type":"overloaded_error","message":"overloaded"}}`)
					} else {
						sseWrite(w, "", `{"choices":[{"delta":{"content":"partial"}}]}`)
						sseWrite(w, "", `{"error":{"type":"server_error","message":"boom"}}`)
					}
				default:
					w.Header().Set("Content-Type", "text/event-stream")
					if tc.apiTyp == "anthropic" {
						sseWrite(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"chunk1"}}`)
						sseWrite(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"chunk2"}}`)
					} else {
						sseWrite(w, "", `{"choices":[{"delta":{"content":"chunk1"}}]}`)
						sseWrite(w, "", `{"choices":[{"delta":{"content":"chunk2"}}]}`)
					}
				}
			}))
			defer srv.Close()

			// Custom auth header helper via custom AuthResolver to pass X-Test-Case not needed; model names trigger body branch.
			spec := model.ProviderSpec{ID: "p", APIType: tc.apiTyp, Endpoint: srv.URL}
			b := bindFor(t, tc.fac, spec, "case429", "case529", "case401", "case400ctx", "case400other", "caseCancel", "caseMidErr", "normal")

			_, err := b.Provider.Generate(t.Context(), baseReq("case429"), func(model.Delta) error { return nil })
			var me *model.Error
			if !errors.As(err, &me) || me.Category != model.ErrorRateLimited || !me.Replayable || me.RetryAfter != 3*time.Second || me.Attempts != 1 {
				t.Fatalf("429: %#v err %v", me, err)
			}

			_, err = b.Provider.Generate(t.Context(), baseReq("case529"), func(model.Delta) error { return nil })
			me = nil
			if !errors.As(err, &me) || !me.Replayable || me.Attempts != 1 {
				t.Fatalf("529: %#v", me)
			}

			_, err = b.Provider.Generate(t.Context(), baseReq("case401"), func(model.Delta) error { return nil })
			me = nil
			if !errors.As(err, &me) || me.Category != model.ErrorAuth || me.Replayable || me.Attempts != 1 {
				t.Fatalf("401: %#v", me)
			}
			if strings.Contains(err.Error(), "super-secret-value") || errors.Unwrap(err) != nil {
				t.Fatalf("secret unwrap leak: %v", err)
			}

			_, err = b.Provider.Generate(t.Context(), baseReq("case400ctx"), func(model.Delta) error { return nil })
			me = nil
			if !errors.As(err, &me) || me.Category != model.ErrorContextOverflow || me.Attempts != 1 {
				t.Fatalf("400ctx: %#v", me)
			}

			_, err = b.Provider.Generate(t.Context(), baseReq("case400other"), func(model.Delta) error { return nil })
			me = nil
			if !errors.As(err, &me) || me.Category != model.ErrorProtocol || me.Replayable {
				t.Fatalf("400other: %#v", me)
			}

			// Mid-stream error after text -> Replayable false and Partial populated.
			_, err = b.Provider.Generate(t.Context(), baseReq("caseMidErr"), func(model.Delta) error { return nil })
			me = nil
			if !errors.As(err, &me) || me.Replayable || me.Partial == nil || len(me.Partial.Parts) == 0 {
				t.Fatalf("miderr: %#v err=%v", me, err)
			}

			// onDelta sentinel stops immediately.
			sentinel := errors.New("stop-now")
			_, err = b.Provider.Generate(t.Context(), baseReq("normal"), func(model.Delta) error { return sentinel })
			if err != sentinel {
				t.Fatalf("expected sentinel, got %v", err)
			}

			// ctx cancel mid-SSE unblocks promptly.
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				_, err := b.Provider.Generate(ctx, baseReq("caseCancel"), func(model.Delta) error {
					cancel()
					return nil
				})
				done <- err
			}()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("expected cancel error")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("Generate did not unblock on cancel")
			}
		})
	}
}

func TestPreflightAuthMissingZeroAttempts(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	for _, tc := range []struct {
		apiTyp string
		fac    model.ProtocolFactory
	}{{"anthropic", AnthropicFactory()}, {"openai-compatible", OpenAICompatibleFactory()}} {
		spec := model.ProviderSpec{ID: "p", APIType: tc.apiTyp, Endpoint: srv.URL, EnvVar: "GAX_DEFINITELY_MISSING_VAR_1E"}
		b := bindFor(t, tc.fac, spec, "m")
		_, err := b.Provider.Generate(t.Context(), baseReq("m"), func(model.Delta) error { return nil })
		var me *model.Error
		if !errors.As(err, &me) || me.Category != model.ErrorAuth || me.Attempts != 0 {
			t.Fatalf("preflight: %#v", me)
		}
		// Unknown model -> unsupported, zero HTTP
		req := baseReq("unknown-model")
		_, err = b.Provider.Generate(t.Context(), req, func(model.Delta) error { return nil })
		if !errors.As(err, &me) || me.Category != model.ErrorUnsupported || me.Attempts != 0 {
			t.Fatalf("unknown model: %#v", me)
		}
		// MaxAttempts != 1 -> unsupported
		req = baseReq("m")
		req.MaxAttempts = 2
		_, err = b.Provider.Generate(t.Context(), req, func(model.Delta) error { return nil })
		if !errors.As(err, &me) || me.Category != model.ErrorUnsupported || me.Attempts != 0 {
			t.Fatalf("max attempts: %#v", me)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("server got %d hits", hits.Load())
	}
}
