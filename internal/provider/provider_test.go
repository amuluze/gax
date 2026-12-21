package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/amu/gax/internal/agent"
)

// sseServer 起一个返回逐行 SSE 的测试服务器，返回 URL 与收到的请求体。
func sseServer(t *testing.T, lines []string, captured *[]byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*captured = body
		w.Header().Set("Content-Type", "text/event-stream")
		for _, l := range lines {
			_, _ = w.Write([]byte(l + "\n\n"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func collect(t *testing.T, tr agent.Transport, req agent.ModelRequest) []agent.StreamEvent {
	t.Helper()
	ctx := context.Background()
	ch, err := tr.Stream(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	var evs []agent.StreamEvent
	for e := range ch {
		evs = append(evs, e)
	}
	return evs
}

func sampleRequest() agent.ModelRequest {
	return agent.ModelRequest{
		SessionID: "s", RunID: "r",
		SystemPrompt: "you are gax",
		Model:        agent.ModelRef{Provider: "openai", Model: "gpt-test"},
		Messages: []agent.Message{
			agent.NewUserMessage("hello"),
			{
				ID: "m2", Role: agent.RoleAssistant, StopReason: agent.StopToolUse,
				Blocks: []agent.Block{agent.ToolCallBlock{Call: agent.ToolCall{
					ID: "c1", Name: "read", RawArguments: `{"path":"a"}`, Arguments: json.RawMessage(`{"path":"a"}`),
				}}},
			},
			agent.NewToolResultMessage("read", "c1", "file content"),
		},
		Tools: []agent.ModelToolDefinition{{Name: "read", Description: "read file", InputSchema: `{"type":"object"}`}},
	}
}

func TestOpenAIDecode(t *testing.T) {
	var captured []byte
	srv := sseServer(t, []string{
		`data: {"id":"chatcmpl-1","model":"gpt-test","choices":[{"delta":{"role":"assistant"},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"delta":{"content":"你好"},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call9","function":{"name":"read","arguments":""}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":\"a\"}"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: {"id":"chatcmpl-1","choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7}}`,
		`data: [DONE]`,
	}, &captured)

	tr := &OpenAI{Options{BaseURL: srv.URL, APIKey: "k", Model: "gpt-test"}}
	evs := collect(t, tr, sampleRequest())

	if len(evs) == 0 || evs[0].Type != agent.EvStart || evs[0].ResponseID != "chatcmpl-1" {
		t.Fatalf("first events: %+v", evs)
	}
	// 恰好一个 done，且带 usage（finish 与 usage 分块到达）。
	var dones []agent.StreamEvent
	for _, e := range evs {
		if e.Type == agent.EvDone {
			dones = append(dones, e)
		}
	}
	if len(dones) != 1 {
		t.Fatalf("done events = %d, want 1: %+v", len(dones), evs)
	}
	if dones[0].StopReason != agent.StopToolUse || dones[0].Usage == nil || dones[0].Usage.InputTokens != 11 {
		t.Fatalf("done wrong: %+v", dones[0])
	}
	var sawToolDelta bool
	for _, e := range evs {
		if e.Type == agent.EvToolCallDelta && e.ArgumentsDelta == `{"path":"a"}` {
			sawToolDelta = true
		}
	}
	if !sawToolDelta {
		t.Fatal("tool call arguments delta missing")
	}
	// 请求编码
	var req openAIRequest
	if err := json.Unmarshal(captured, &req); err != nil {
		t.Fatal(err)
	}
	if req.Messages[0].Role != "system" || req.Messages[0].Content != "you are gax" {
		t.Fatalf("system message wrong: %+v", req.Messages[0])
	}
	last := req.Messages[len(req.Messages)-1]
	if last.Role != "tool" || last.ToolCallID != "c1" {
		t.Fatalf("tool message wrong: %+v", last)
	}
	if len(req.Tools) != 1 || req.Tools[0].Function.Name != "read" {
		t.Fatalf("tools wrong: %+v", req.Tools)
	}
	if !req.StreamOptions.IncludeUsage {
		t.Fatal("stream_options.include_usage must be set")
	}
}

func TestOpenAIMissingKey(t *testing.T) {
	tr := &OpenAI{Options{BaseURL: "http://127.0.0.1:1", Model: "m"}}
	if _, err := tr.Stream(context.Background(), sampleRequest()); err == nil {
		t.Fatal("expected error for missing key")
	}
}

func TestAnthropicDecode(t *testing.T) {
	var captured []byte
	srv := sseServer(t, []string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_9","model":"claude-test"},"usage":{"input_tokens":12}}`,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text"}}`,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tu1","name":"read"}}`,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a\"}"}}`,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":1}`,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
	}, &captured)

	tr := &Anthropic{Options{BaseURL: srv.URL, APIKey: "k", Model: "claude-test"}}
	evs := collect(t, tr, sampleRequest())

	if evs[0].Type != agent.EvStart || evs[0].ResponseID != "msg_9" {
		t.Fatalf("start wrong: %+v", evs[0])
	}
	var dones []agent.StreamEvent
	var toolStart bool
	for _, e := range evs {
		if e.Type == agent.EvDone {
			dones = append(dones, e)
		}
		if e.Type == agent.EvToolCallStart && e.ToolID == "tu1" && e.ToolName == "read" {
			toolStart = true
		}
	}
	if len(dones) != 1 || dones[0].StopReason != agent.StopToolUse {
		t.Fatalf("dones: %+v", dones)
	}
	if dones[0].Usage == nil || dones[0].Usage.InputTokens != 12 || dones[0].Usage.OutputTokens != 9 {
		t.Fatalf("usage wrong: %+v", dones[0].Usage)
	}
	if !toolStart {
		t.Fatal("tool_use start missing")
	}
	// 请求编码：tool_result 折进 user 消息；严格交替。
	var req anthropicRequest
	if err := json.Unmarshal(captured, &req); err != nil {
		t.Fatal(err)
	}
	if req.System != "you are gax" || req.MaxTokens != 8192 {
		t.Fatalf("system/max_tokens wrong: %q %d", req.System, req.MaxTokens)
	}
	var lastOK bool
	for i, m := range req.Messages {
		if i > 0 && m.Role == req.Messages[i-1].Role {
			t.Fatalf("adjacent same-role messages: %+v", req.Messages)
		}
		if m.Role == "user" && len(m.Content) > 0 && m.Content[len(m.Content)-1].Type == "tool_result" {
			tr2 := m.Content[len(m.Content)-1]
			lastOK = tr2.ToolUseID == "c1" && tr2.Content == "file content"
		}
	}
	if !lastOK {
		t.Fatal("tool_result block missing/malformed")
	}
	if len(req.Tools) != 1 || !strings.Contains(string(req.Tools[0].InputSchema), "object") {
		t.Fatalf("tools wrong: %+v", req.Tools)
	}
}

func TestDemoTransport(t *testing.T) {
	tr := &DemoTransport{Rounds: DefaultDemoScript()}
	evs := collect(t, tr, agent.ModelRequest{})
	if len(evs) != 4 || evs[len(evs)-1].Type != agent.EvDone {
		t.Fatalf("demo events: %+v", evs)
	}
	// 脚本耗尽后返回 error 事件（fail-closed）。
	evs2 := collect(t, tr, agent.ModelRequest{})
	if len(evs2) != 1 || evs2[0].Type != agent.EvError {
		t.Fatalf("exhausted demo: %+v", evs2)
	}
}
