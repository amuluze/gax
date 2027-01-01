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

func TestOpenAIResponsesStreamToolsReasoningAndOpaque(t *testing.T) {
	t.Setenv("GAX_RESP_KEY_1E", "resp-secret")
	var gotPath, gotAuth string
	var gotBody map[string]any
	var rawBody string
	reasoningItem := `{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"plan step"}],"encrypted_content":"enc-1"}`
	messageItem := `{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"Hello world"}]}`
	callItem := `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"read","arguments":"{\"path\":\"b.go\"}"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		rawBody = string(raw)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		sseWrite(w, "response.output_item.added", `{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[]}}`)
		sseWrite(w, "response.reasoning_summary_text.delta", `{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs_1","delta":"plan "}`)
		sseWrite(w, "response.reasoning_summary_text.delta", `{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs_1","delta":"step"}`)
		sseWrite(w, "response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":`+reasoningItem+`}`)
		sseWrite(w, "response.output_item.added", `{"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","content":[]}}`)
		sseWrite(w, "response.output_text.delta", `{"type":"response.output_text.delta","output_index":1,"item_id":"msg_1","delta":"Hello "}`)
		sseWrite(w, "response.output_text.delta", `{"type":"response.output_text.delta","output_index":1,"item_id":"msg_1","delta":"world"}`)
		sseWrite(w, "response.output_item.done", `{"type":"response.output_item.done","output_index":1,"item":`+messageItem+`}`)
		sseWrite(w, "response.output_item.added", `{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"read","arguments":""}}`)
		sseWrite(w, "response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","output_index":2,"item_id":"fc_1","delta":"{\"path\":\""}`)
		sseWrite(w, "response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","output_index":2,"item_id":"fc_1","delta":"b.go\"}"}`)
		sseWrite(w, "response.output_item.done", `{"type":"response.output_item.done","output_index":2,"item":`+callItem+`}`)
		sseWrite(w, "response.completed", `{"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[`+reasoningItem+`,`+messageItem+`,`+callItem+`],"usage":{"input_tokens":42,"output_tokens":17,"input_tokens_details":{"cached_tokens":5}}}}`)
	}))
	defer srv.Close()

	spec := model.ProviderSpec{ID: "resp", Name: "Resp", APIType: "openai-responses", Endpoint: srv.URL + "/v1", EnvVar: "GAX_RESP_KEY_1E"}
	b := bindFor(t, OpenAIResponsesFactory(), spec, "gpt-resp")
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
	req := baseReq("gpt-resp")
	req.Attachments = ad
	req.System = []string{"sys1", "sys2"}
	req.MaxOutput = 4096
	req.Thinking = model.ThinkingConfig{Level: "exotic-level"}
	req.Tools = []model.ToolSpec{{Name: "read", Description: "Read file", Schema: `{"type":"object","properties":{"path":{"type":"string"}}}`}}
	req.ToolChoice = model.ToolChoice{Mode: "named", Name: "read"}
	req.History = []message.Message{
		{Role: "user", Parts: []message.Part{message.Text("hi"), message.Attachment{Ref: userImg}}},
		{Role: "assistant", Parts: []message.Part{
			message.Opaque{Scope: oldScope, Kind: responsesReasoningKind, Data: []byte(`{"type":"reasoning","id":"rs_old","summary":[],"encrypted_content":"enc-old"}`)},
			message.Opaque{Scope: scope, Kind: responsesReasoningKind, Data: []byte(`{"type":"reasoning","id":"rs_keep","summary":[{"type":"summary_text","text":"old"}],"encrypted_content":"enc-keep"}`)},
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
	if gotPath != "/v1/responses" || gotAuth != "Bearer resp-secret" {
		t.Fatalf("path/auth = %q %q", gotPath, gotAuth)
	}
	if gotText.String() != "Hello world" || gotReason.String() != "plan step" {
		t.Fatalf("streamed text/reasoning = %q / %q", gotText.String(), gotReason.String())
	}
	if gotBody["model"] != "gpt-resp" || gotBody["stream"] != true || gotBody["store"] != false {
		t.Fatalf("body core: %+v", gotBody)
	}
	if int(gotBody["max_output_tokens"].(float64)) != 4096 || gotBody["instructions"] != "sys1\n\nsys2" {
		t.Fatalf("tokens/instructions: %+v", gotBody)
	}
	reasoning := gotBody["reasoning"].(map[string]any)
	if reasoning["effort"] != "medium" {
		t.Fatalf("reasoning: %+v", reasoning)
	}
	include := gotBody["include"].([]any)
	if len(include) != 1 || include[0] != "reasoning.encrypted_content" {
		t.Fatalf("include: %+v", include)
	}
	tools := gotBody["tools"].([]any)
	tool := tools[0].(map[string]any)
	if tool["type"] != "function" || tool["name"] != "read" || tool["description"] != "Read file" {
		t.Fatalf("tool: %+v", tool)
	}
	if _, ok := tool["parameters"].(map[string]any); !ok {
		t.Fatalf("tool schema: %+v", tool["parameters"])
	}
	choice := gotBody["tool_choice"].(map[string]any)
	if choice["type"] != "function" || choice["name"] != "read" {
		t.Fatalf("tool_choice: %+v", choice)
	}
	input := gotBody["input"].([]any)
	if len(input) != 6 {
		t.Fatalf("input len = %d: %s", len(input), rawBody)
	}
	if !strings.Contains(rawBody, `"encrypted_content":"enc-keep"`) || strings.Contains(rawBody, "enc-old") || strings.Contains(rawBody, "rs_old") {
		t.Fatalf("opaque scope replay wrong: %s", rawBody)
	}
	first := input[0].(map[string]any)
	if first["role"] != "user" {
		t.Fatalf("first input: %+v", first)
	}
	firstRaw, _ := json.Marshal(first["content"])
	if !strings.Contains(string(firstRaw), `"input_text"`) || !strings.Contains(string(firstRaw), "data:image/png;base64,") {
		t.Fatalf("user image content: %s", firstRaw)
	}
	last := input[5].(map[string]any)
	lastRaw, _ := json.Marshal(last["content"])
	if !strings.Contains(string(lastRaw), "[工具图像输入] 工具 call_prev 返回的图片：") || !strings.Contains(string(lastRaw), "data:image/jpeg;base64,") {
		t.Fatalf("tool image content: %s", lastRaw)
	}
	if !strings.Contains(rawBody, `"call_id":"call_prev"`) || !strings.Contains(rawBody, `"output":"file body"`) {
		t.Fatalf("tool pairing: %s", rawBody)
	}
	if strings.Contains(rawBody, "artifact") || strings.Contains(rawBody, "raw-blob") {
		t.Fatalf("artifacts/rawBlob leaked to request: %s", rawBody)
	}
	if fin.Attempts != 1 || fin.Stop != model.StopToolCalls {
		t.Fatalf("final meta: %+v", fin)
	}
	if fin.Usage.Input == nil || *fin.Usage.Input != 42 || fin.Usage.Output == nil || *fin.Usage.Output != 17 || fin.Usage.CacheRead == nil || *fin.Usage.CacheRead != 5 {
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
	if len(fin.Assistant.Parts) != 3 {
		t.Fatalf("parts: %+v", fin.Assistant.Parts)
	}
	op, ok := fin.Assistant.Parts[0].(message.Opaque)
	if !ok || op.Kind != responsesReasoningKind || op.Scope != scope || !strings.Contains(string(op.Data), `"encrypted_content":"enc-1"`) {
		t.Fatalf("reasoning opaque: %+v", fin.Assistant.Parts[0])
	}
	if text, ok := fin.Assistant.Parts[1].(message.Text); !ok || string(text) != "Hello world" {
		t.Fatalf("text part: %+v", fin.Assistant.Parts[1])
	}
	call, ok := fin.Assistant.Parts[2].(message.Call)
	if !ok || call.ID != "call_1" || call.Name != "read" || call.Arguments != `{"path":"b.go"}` {
		t.Fatalf("call part: %+v", fin.Assistant.Parts[2])
	}
}

func TestOpenAIResponsesFactoryValidation(t *testing.T) {
	f := OpenAIResponsesFactory()
	spec := model.ProviderSpec{ID: "p1", APIType: "openai-responses", Endpoint: "http://127.0.0.1:8080", EnvVar: "KEY"}
	good := model.TargetDescriptor{Provider: "p1", Model: "m", Protocol: "openai-responses", Endpoint: "http://127.0.0.1:8080", CredentialSource: "env:KEY"}
	b, err := f.New(t.Context(), spec, []model.TargetDescriptor{good}, nil)
	if err != nil || b.Provider == nil || len(b.Targets) != 1 {
		t.Fatalf("valid binding: %+v %v", b, err)
	}
	if _, err := f.New(t.Context(), model.ProviderSpec{ID: "p1", APIType: "openai-compatible", Endpoint: "http://127.0.0.1:8080"}, []model.TargetDescriptor{good}, nil); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("api type mismatch: %v", err)
	}
	bad := good
	bad.Protocol = "anthropic"
	if _, err := f.New(t.Context(), spec, []model.TargetDescriptor{bad}, nil); !errors.Is(err, model.ErrCatalogInvalid) {
		t.Fatalf("target protocol mismatch: %v", err)
	}
}

func TestOpenAIResponsesNonStreamStopLengthAndErrors(t *testing.T) {
	t.Run("incomplete stop length", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"partial"}]},{"type":"function_call","id":"fc","call_id":"call_x","name":"write","arguments":"{}"}],"usage":{"input_tokens":10,"output_tokens":2}}`))
		}))
		defer srv.Close()
		spec := model.ProviderSpec{ID: "resp", APIType: "openai-responses", Endpoint: srv.URL + "/v1"}
		b := bindFor(t, OpenAIResponsesFactory(), spec, "m")
		fin, err := b.Provider.Generate(t.Context(), baseReq("m"), nil)
		if err != nil {
			t.Fatalf("generate: %v", err)
		}
		if fin.Stop != model.StopLength || fin.Attempts != 1 || len(fin.Assistant.Parts) != 2 {
			t.Fatalf("final: %+v", fin)
		}
		if text, ok := fin.Assistant.Parts[0].(message.Text); !ok || string(text) != "partial" {
			t.Fatalf("text: %+v", fin.Assistant.Parts[0])
		}
		if call, ok := fin.Assistant.Parts[1].(message.Call); !ok || call.ID != "call_x" || call.Name != "write" {
			t.Fatalf("call: %+v", fin.Assistant.Parts[1])
		}
	})
	t.Run("http context overflow", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"too long"}}`))
		}))
		defer srv.Close()
		spec := model.ProviderSpec{ID: "resp", APIType: "openai-responses", Endpoint: srv.URL}
		b := bindFor(t, OpenAIResponsesFactory(), spec, "m")
		_, err := b.Provider.Generate(t.Context(), baseReq("m"), nil)
		var me *model.Error
		if !errors.As(err, &me) || me.Category != model.ErrorContextOverflow || !me.Replayable || me.Attempts != 1 {
			t.Fatalf("err: %#v %v", err, err)
		}
	})
	t.Run("http rate limited retry after", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"type":"rate_limit_error","code":"rate_limit_exceeded","message":"slow"}}`))
		}))
		defer srv.Close()
		spec := model.ProviderSpec{ID: "resp", APIType: "openai-responses", Endpoint: srv.URL}
		b := bindFor(t, OpenAIResponsesFactory(), spec, "m")
		_, err := b.Provider.Generate(t.Context(), baseReq("m"), nil)
		var me *model.Error
		if !errors.As(err, &me) || me.Category != model.ErrorRateLimited || !me.Replayable || me.Attempts != 1 || me.RetryAfter != 2*time.Second {
			t.Fatalf("err: %#v %v", err, err)
		}
	})
	t.Run("stream failure with partial", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			sseWrite(w, "response.output_item.added", `{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"m1","role":"assistant","content":[]}}`)
			sseWrite(w, "response.output_text.delta", `{"type":"response.output_text.delta","output_index":0,"item_id":"m1","delta":"partial"}`)
			sseWrite(w, "response.failed", `{"type":"response.failed","response":{"status":"failed","error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"too long"}}}`)
		}))
		defer srv.Close()
		spec := model.ProviderSpec{ID: "resp", APIType: "openai-responses", Endpoint: srv.URL}
		b := bindFor(t, OpenAIResponsesFactory(), spec, "m")
		_, err := b.Provider.Generate(t.Context(), baseReq("m"), func(model.Delta) error { return nil })
		var me *model.Error
		if !errors.As(err, &me) || me.Category != model.ErrorContextOverflow || me.Replayable || me.Attempts != 1 || me.Partial == nil {
			t.Fatalf("err: %#v %v", err, err)
		}
		if text, ok := me.Partial.Parts[0].(message.Text); !ok || string(text) != "partial" {
			t.Fatalf("partial: %+v", me.Partial)
		}
	})
}
