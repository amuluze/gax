package providers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

func TestGeminiStreamToolsThinkingAndOpaque(t *testing.T) {
	t.Setenv("GAX_GEMINI_KEY", "gem-secret")
	var gotPath, gotQuery, gotKey string
	var rawBody string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotKey = r.Header.Get("x-goog-api-key")
		raw, _ := io.ReadAll(r.Body)
		rawBody = string(raw)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		sseWrite(w, "", `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"thought":true,"text":"plan step","thoughtSignature":"sig-thought"},{"text":"Hello "}]}}]}`)
		sseWrite(w, "", `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"world"},{"functionCall":{"name":"read","args":{"path":"b.go"}},"thoughtSignature":"sig-call"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":42,"candidatesTokenCount":17,"thoughtsTokenCount":5,"cachedContentTokenCount":3}}`)
	}))
	defer srv.Close()

	spec := model.ProviderSpec{ID: "gem", Name: "Gemini", APIType: "gemini", Endpoint: srv.URL + "/v1beta", EnvVar: "GAX_GEMINI_KEY"}
	b := bindFor(t, GeminiFactory(), spec, "gemini-test")
	target := b.Targets[0]
	scope := scopeForTarget(target)
	other := target
	other.Generation = "g2"
	other.Endpoint = srv.URL + "/other"
	oldScope := scopeForTarget(other)

	userImg := message.Blob{ID: "user-img", MediaType: "image/png"}
	toolImg := message.Blob{ID: "tool-img", MediaType: "image/jpeg"}
	rawBlob := message.Blob{ID: "raw", MediaType: "image/png"}
	art := message.Blob{ID: "art", MediaType: "image/png"}
	ad := &strictAttachments{allow: map[string]bool{"user-img": true, "tool-img": true}}
	callID := message.CallID("call_prev")
	req := baseReq("gemini-test")
	req.Attachments = ad
	req.System = []string{"sys1", "sys2"}
	req.MaxOutput = 4096
	req.Thinking = model.ThinkingConfig{Level: "exotic-level"}
	req.Tools = []model.ToolSpec{{Name: "read", Description: "Read file", Schema: `{"type":"object","properties":{"path":{"type":"string"}}}`}}
	req.ToolChoice = model.ToolChoice{Mode: "named", Name: "read"}
	req.History = []message.Message{
		{Role: "user", Parts: []message.Part{message.Text("hi"), message.Attachment{Ref: userImg}}},
		{Role: "assistant", Parts: []message.Part{
			message.Opaque{Scope: oldScope, Kind: geminiThoughtKind, Data: []byte(`{"thought":true,"text":"old-thought","thoughtSignature":"sig-old"}`)},
			message.Opaque{Scope: scope, Kind: geminiThoughtKind, Data: []byte(`{"thought":true,"text":"prior-thought","thoughtSignature":"sig-keep"}`)},
			message.Opaque{Scope: scope, Kind: geminiThoughtKind, Data: []byte(`{"functionCall":{"name":"read","args":{"path":"a.go"}},"thoughtSignature":"sig-prev-call"}`)},
			message.Text("prior"),
			message.Call{ID: callID, Name: "read", Arguments: `{"path":"a.go"}`},
		}},
		{Role: "tool", Parts: []message.Part{
			message.Result{For: callID, Text: "file body", Images: []message.Attachment{{Ref: toolImg}}, Artifacts: []message.Blob{art}, RawBlob: &rawBlob},
		}},
	}

	var gotText, gotReason strings.Builder
	fin, err := b.Provider.Generate(t.Context(), req, func(d model.Delta) error {
		switch d.Kind {
		case "text":
			gotText.WriteString(d.Fragment)
		case "reasoning":
			gotReason.WriteString(d.Fragment)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if gotPath != "/v1beta/models/gemini-test:streamGenerateContent" || gotQuery != "alt=sse" || gotKey != "gem-secret" {
		t.Fatalf("wire path/query/key = %q %q %q", gotPath, gotQuery, gotKey)
	}
	if gotText.String() != "Hello world" || gotReason.String() != "plan step" {
		t.Fatalf("streamed text/reasoning = %q / %q", gotText.String(), gotReason.String())
	}
	if strings.Contains(rawBody, "sig-old") || !strings.Contains(rawBody, "sig-keep") || !strings.Contains(rawBody, "sig-prev-call") {
		t.Fatalf("opaque scope replay wrong: %s", rawBody)
	}
	if gotBody["systemInstruction"] == nil {
		t.Fatalf("missing systemInstruction: %s", rawBody)
	}
	sys := gotBody["systemInstruction"].(map[string]any)["parts"].([]any)[0].(map[string]any)
	if sys["text"] != "sys1\n\nsys2" {
		t.Fatalf("systemInstruction: %+v", sys)
	}
	gen := gotBody["generationConfig"].(map[string]any)
	if int(gen["maxOutputTokens"].(float64)) != 4096 {
		t.Fatalf("generationConfig: %+v", gen)
	}
	tc := gen["thinkingConfig"].(map[string]any)
	if int(tc["thinkingBudget"].(float64)) != 2048 || tc["includeThoughts"] != true {
		t.Fatalf("thinkingConfig: %+v", tc)
	}
	tools := gotBody["tools"].([]any)
	decls := tools[0].(map[string]any)["functionDeclarations"].([]any)
	decl := decls[0].(map[string]any)
	if decl["name"] != "read" || decl["description"] != "Read file" {
		t.Fatalf("tool declaration: %+v", decl)
	}
	if _, ok := decl["parameters"].(map[string]any); !ok {
		t.Fatalf("tool schema: %+v", decl["parameters"])
	}
	choice := gotBody["toolConfig"].(map[string]any)["functionCallingConfig"].(map[string]any)
	if choice["mode"] != "ANY" || len(choice["allowedFunctionNames"].([]any)) != 1 || choice["allowedFunctionNames"].([]any)[0] != "read" {
		t.Fatalf("toolConfig: %+v", choice)
	}
	contents := gotBody["contents"].([]any)
	if len(contents) != 4 {
		t.Fatalf("contents len = %d: %s", len(contents), rawBody)
	}
	first := contents[0].(map[string]any)
	if first["role"] != "user" {
		t.Fatalf("first content: %+v", first)
	}
	firstRaw, _ := json.Marshal(first["parts"])
	if !strings.Contains(string(firstRaw), `"text":"hi"`) || !strings.Contains(string(firstRaw), `"inlineData"`) || !strings.Contains(string(firstRaw), `"mimeType":"image/png"`) {
		t.Fatalf("user image parts: %s", firstRaw)
	}
	second := contents[1].(map[string]any)
	if second["role"] != "model" {
		t.Fatalf("assistant content: %+v", second)
	}
	secondParts := second["parts"].([]any)
	callParts := 0
	for _, raw := range secondParts {
		p := raw.(map[string]any)
		if _, ok := p["functionCall"]; ok {
			callParts++
			if p["thoughtSignature"] != "sig-prev-call" {
				t.Fatalf("signed call part lost signature: %+v", p)
			}
		}
	}
	if callParts != 1 {
		t.Fatalf("functionCall replay duplicates/loses call: %s", secondParts)
	}
	toolRaw, _ := json.Marshal(contents[2])
	if !strings.Contains(string(toolRaw), `"functionResponse"`) || !strings.Contains(string(toolRaw), `"name":"read"`) || !strings.Contains(string(toolRaw), `"result":"file body"`) {
		t.Fatalf("tool response content: %s", toolRaw)
	}
	imageRaw, _ := json.Marshal(contents[3])
	if !strings.Contains(string(imageRaw), "[工具图像输入] 工具 call_prev 返回的图片：") || !strings.Contains(string(imageRaw), `"mimeType":"image/jpeg"`) {
		t.Fatalf("tool image content: %s", imageRaw)
	}
	if len(ad.open) != 2 || ad.open[0] != "user-img" || ad.open[1] != "tool-img" {
		t.Fatalf("attachments opened: %v", ad.open)
	}
	if fin.Attempts != 1 || fin.Stop != model.StopToolCalls {
		t.Fatalf("final meta: %+v", fin)
	}
	if fin.Usage.Input == nil || *fin.Usage.Input != 42 || fin.Usage.Output == nil || *fin.Usage.Output != 22 || fin.Usage.CacheRead == nil || *fin.Usage.CacheRead != 3 {
		t.Fatalf("usage: %+v", fin.Usage)
	}
	foundNote := false
	for _, n := range fin.Notes {
		if strings.Contains(n, "thinking level mapped to medium") {
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatalf("notes: %v", fin.Notes)
	}
	if len(fin.Assistant.Parts) != 4 {
		t.Fatalf("parts: %+v", fin.Assistant.Parts)
	}
	for i := 0; i < 2; i++ {
		op, ok := fin.Assistant.Parts[i].(message.Opaque)
		if !ok || op.Kind != geminiThoughtKind || op.Scope != scope {
			t.Fatalf("opaque part %d: %+v", i, fin.Assistant.Parts[i])
		}
	}
	op0 := fin.Assistant.Parts[0].(message.Opaque)
	if !strings.Contains(string(op0.Data), `"thoughtSignature":"sig-thought"`) || !strings.Contains(string(op0.Data), `"thought":true`) {
		t.Fatalf("thought opaque: %s", op0.Data)
	}
	op1 := fin.Assistant.Parts[1].(message.Opaque)
	if !strings.Contains(string(op1.Data), `"thoughtSignature":"sig-call"`) || !strings.Contains(string(op1.Data), `"name":"read"`) {
		t.Fatalf("call opaque: %s", op1.Data)
	}
	if text, ok := fin.Assistant.Parts[2].(message.Text); !ok || string(text) != "Hello world" {
		t.Fatalf("text part: %+v", fin.Assistant.Parts[2])
	}
	call, ok := fin.Assistant.Parts[3].(message.Call)
	if !ok || call.ID != "gemini_call_1" || call.Name != "read" || call.Arguments != `{"path":"b.go"}` {
		t.Fatalf("call part: %+v", fin.Assistant.Parts[3])
	}
}

func TestGeminiFactoryValidation(t *testing.T) {
	f := GeminiFactory()
	spec := model.ProviderSpec{ID: "g1", APIType: "gemini", Endpoint: "http://127.0.0.1:8080/v1beta", EnvVar: "KEY"}
	good := model.TargetDescriptor{Provider: "g1", Model: "m", Protocol: "gemini", Endpoint: "http://127.0.0.1:8080/v1beta", CredentialSource: "env:KEY"}
	b, err := f.New(t.Context(), spec, []model.TargetDescriptor{good}, nil)
	if err != nil || b.Provider == nil || len(b.Targets) != 1 {
		t.Fatalf("valid binding: %+v %v", b, err)
	}
	if _, err := f.New(t.Context(), model.ProviderSpec{ID: "g1", APIType: "openai-compatible", Endpoint: "http://127.0.0.1:8080"}, []model.TargetDescriptor{good}, nil); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("api type mismatch: %v", err)
	}
	bad := good
	bad.Protocol = "anthropic"
	if _, err := f.New(t.Context(), spec, []model.TargetDescriptor{bad}, nil); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("target protocol mismatch: %v", err)
	}
}

func TestGeminiNonStreamMaxTokensAndErrors(t *testing.T) {
	bind := func(t *testing.T, srv *httptest.Server) model.Provider {
		t.Helper()
		spec := model.ProviderSpec{ID: "gem", APIType: "gemini", Endpoint: srv.URL + "/v1beta"}
		return bindFor(t, GeminiFactory(), spec, "m").Provider
	}
	t.Run("json finish max tokens", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"partial"},{"functionCall":{"name":"write","args":{}}}]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"thoughtsTokenCount":1}}`))
		}))
		defer srv.Close()
		fin, err := bind(t, srv).Generate(t.Context(), baseReq("m"), nil)
		if err != nil {
			t.Fatalf("generate: %v", err)
		}
		if fin.Stop != model.StopLength || fin.Attempts != 1 || len(fin.Assistant.Parts) != 2 {
			t.Fatalf("final: %+v", fin)
		}
		if fin.Usage.Input == nil || *fin.Usage.Input != 10 || fin.Usage.Output == nil || *fin.Usage.Output != 3 {
			t.Fatalf("usage: %+v", fin.Usage)
		}
		if text, ok := fin.Assistant.Parts[0].(message.Text); !ok || string(text) != "partial" {
			t.Fatalf("text: %+v", fin.Assistant.Parts[0])
		}
		if call, ok := fin.Assistant.Parts[1].(message.Call); !ok || call.Name != "write" || call.ID != "gemini_call_1" {
			t.Fatalf("call: %+v", fin.Assistant.Parts[1])
		}
	})
	t.Run("http context overflow", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"The input token count (900000) exceeds the maximum number of tokens allowed (8192)."}}`))
		}))
		defer srv.Close()
		_, err := bind(t, srv).Generate(t.Context(), baseReq("m"), nil)
		var me *model.Error
		if !errors.As(err, &me) || me.Category != model.ErrorContextOverflow || !me.Replayable || me.Attempts != 1 {
			t.Fatalf("err: %#v %v", err, err)
		}
	})
	t.Run("http invalid api key", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"API key not valid. Please pass a valid API key."}}`))
		}))
		defer srv.Close()
		_, err := bind(t, srv).Generate(t.Context(), baseReq("m"), nil)
		var me *model.Error
		if !errors.As(err, &me) || me.Category != model.ErrorAuth || me.Replayable || me.Attempts != 1 {
			t.Fatalf("err: %#v %v", err, err)
		}
	})
	t.Run("http rate limited retry after", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"rate limited"}}`))
		}))
		defer srv.Close()
		_, err := bind(t, srv).Generate(t.Context(), baseReq("m"), nil)
		var me *model.Error
		if !errors.As(err, &me) || me.Category != model.ErrorRateLimited || !me.Replayable || me.Attempts != 1 || me.RetryAfter != 3*time.Second {
			t.Fatalf("err: %#v %v", err, err)
		}
	})
	t.Run("stream failure with partial", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			sseWrite(w, "", `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"partial"}]}}]}`)
			sseWrite(w, "", `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"The input token count exceeds the maximum number of tokens allowed."}}`)
		}))
		defer srv.Close()
		_, err := bind(t, srv).Generate(t.Context(), baseReq("m"), func(model.Delta) error { return nil })
		var me *model.Error
		if !errors.As(err, &me) || me.Category != model.ErrorContextOverflow || me.Replayable || me.Attempts != 1 || me.Partial == nil {
			t.Fatalf("err: %#v %v", err, err)
		}
		if text, ok := me.Partial.Parts[0].(message.Text); !ok || string(text) != "partial" {
			t.Fatalf("partial: %+v", me.Partial)
		}
	})
}
