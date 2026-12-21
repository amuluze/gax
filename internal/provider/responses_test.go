package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/amu/gax/internal/agent"
)

// responsesFixtureSSE 是手工构造的真实事件序（与 axiom 消费的事件类型一致）。
const responsesFixtureSSE = `data: {"type":"response.created","response":{"id":"resp_1","model":"gpt-4.1"}}

data: {"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1"}}

data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"想一下"}

data: {"type":"response.reasoning_summary_part.done","output_index":0}

data: {"type":"response.reasoning_summary_text.done","output_index":0,"text":"想一下再答"}

data: {"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"想一下再答"}]}}

data: {"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"msg_1"}}

data: {"type":"response.output_text.delta","output_index":1,"delta":"你好"}

data: {"type":"response.output_text.delta","output_index":1,"delta":"，世界"}

data: {"type":"response.output_text.done","output_index":1,"text":"你好，世界！"}

data: {"type":"response.output_item.done","output_index":1,"item":{"type":"message","id":"msg_1","content":[{"type":"output_text","text":"你好，世界！"}]}}

data: {"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","call_id":"call_7","name":"ls","arguments":""}}

data: {"type":"response.function_call_arguments.delta","output_index":2,"delta":"{\"dir"}

data: {"type":"response.function_call_arguments.done","output_index":2,"arguments":"{\"dir\":\"/tmp\"}"}

data: {"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","call_id":"call_7","name":"ls","arguments":"{\"dir\":\"/tmp\"}"}}

data: {"type":"response.completed","response":{"id":"resp_1","usage":{"input_tokens":100,"output_tokens":30,"input_tokens_details":{"cached_tokens":40}}}}

`

// TestResponsesStreamFixture 事件序/usage/stop 全链路断言（httptest 假端点）。
func TestResponsesStreamFixture(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("请求体解码失败: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(responsesFixtureSSE))
	}))
	defer srv.Close()

	p := &OpenAIResponses{Options: Options{BaseURL: srv.URL, APIKey: "k", Model: "gpt-4.1", MaxOutputTokens: 512}}
	toolSchema := `{"type":"object","properties":{"dir":{"type":"string"}}}`
	req := agent.ModelRequest{
		RunID: "run1", SystemPrompt: "你是 gax",
		Model:    agent.ModelRef{Provider: "openai", Model: "gpt-4.1"},
		Messages: []agent.Message{agent.NewUserMessage("列出 /tmp")},
		Tools:    []agent.ModelToolDefinition{{Name: "ls", Description: "列目录", InputSchema: toolSchema}},
	}
	events, err := p.Stream(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	var out []agent.StreamEvent
	for e := range events {
		out = append(out, e)
	}

	// 事件序断言。
	types := make([]string, len(out))
	for i, e := range out {
		types[i] = string(e.Type)
	}
	want := []string{
		"start",
		"thinking_start",
		"thinking_delta", // "想一下"
		"thinking_delta", // 补差 "再答"
		"thinking_signature_delta",
		"thinking_end",
		"text_delta", // "你好"
		"text_delta", // "，世界"
		"text_delta", // 补差 "！"
		"tool_call_start",
		"tool_call_delta", // 初始 arguments 空 → 无；首 delta
		"tool_call_delta", // 补差 }
		"tool_call_end",
		"done",
	}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("事件序:\n got %v\nwant %v", types, want)
	}
	// 关键载荷。
	if out[1].ContentIndex != out[3].ContentIndex || out[6].ContentIndex != out[8].ContentIndex {
		t.Fatal("slot contentIndex 不一致")
	}
	if out[7].Delta != "，世界" || out[8].Delta != "！" {
		t.Fatalf("text deltas = %q %q", out[7].Delta, out[8].Delta)
	}
	toolStart := out[9]
	if !strings.Contains(toolStart.ToolID, "call_7") || toolStart.ToolName != "ls" {
		t.Fatalf("tool start = %+v", toolStart)
	}
	done := out[len(out)-1]
	if done.StopReason != agent.StopToolUse {
		t.Fatalf("stop = %q, want tool_use", done.StopReason)
	}
	if done.Usage == nil || done.Usage.InputTokens != 100 || done.Usage.OutputTokens != 30 || done.Usage.CacheReadTokens != 40 {
		t.Fatalf("usage = %+v", done.Usage)
	}

	// 请求体契约。
	if gotBody["store"] != false || gotBody["instructions"] != "你是 gax" {
		t.Fatalf("store/instructions: %v", gotBody)
	}
	if gotBody["max_output_tokens"] != float64(512) {
		t.Fatalf("max_output_tokens: %v", gotBody["max_output_tokens"])
	}
	input, _ := gotBody["input"].([]any)
	if len(input) != 1 {
		t.Fatalf("input = %d 项", len(input))
	}
	first, _ := input[0].(map[string]any)
	if first["role"] != "user" {
		t.Fatalf("首项 = %v", first)
	}
	tools, _ := gotBody["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools = %d", len(tools))
	}
	tool0, _ := tools[0].(map[string]any)
	if tool0["type"] != "function" || tool0["strict"] != false || tool0["name"] != "ls" {
		t.Fatalf("tool schema = %v", tool0)
	}
}

// TestResponsesInputMappingRounTrip 历史 → input 项映射（assistant 文本折叠、
// 工具调用/结果配对、复合 ID 拆分）。
func TestResponsesInputMappingRounTrip(t *testing.T) {
	p := &OpenAIResponses{}
	req := agent.ModelRequest{
		Model: agent.ModelRef{Model: "gpt-4.1"},
		Messages: []agent.Message{
			agent.NewUserMessage("q1"),
			{
				ID: agent.NewID("msg"), Role: agent.RoleAssistant,
				Blocks: []agent.Block{
					agent.TextBlock{Text: "先答"},
					agent.ToolCallBlock{Call: agent.ToolCall{ID: "call_7|item_9", Name: "ls", RawArguments: "{\"a\":1}"}},
					agent.TextBlock{Text: "补充"},
				},
			},
			agent.NewToolResultMessage("ls", "call_7|item_9", "[]"),
		},
	}
	body, err := p.buildResponsesRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	// 经 JSON roundtrip 断言形状（构造侧是 []map[string]any）。
	raw, _ := json.Marshal(body["input"])
	var input []map[string]any
	_ = json.Unmarshal(raw, &input)
	// user / assistant(先答) / function_call / assistant(补充) / function_call_output
	if len(input) != 5 {
		t.Fatalf("input = %d 项: %s", len(input), raw)
	}
	second := input[1]
	if second["role"] != "assistant" {
		t.Fatalf("项2 = %v", second)
	}
	call := input[2]
	if call["call_id"] != "call_7" || call["id"] != "item_9" || call["arguments"] != "{\"a\":1}" {
		t.Fatalf("function_call = %v", call)
	}
	out := input[4]
	if out["call_id"] != "call_7" || out["output"] != "[]" {
		t.Fatalf("function_call_output = %v", out)
	}
}

// TestResponsesIncompleteAndTruncation incomplete→length；流中断→可重试错误。
func TestResponsesIncompleteAndTruncation(t *testing.T) {
	t.Run("incomplete", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`data: {"type":"response.created","response":{"id":"r"}}
data: {"type":"response.incomplete","response":{"status":"incomplete","usage":{"input_tokens":1,"output_tokens":2}}}
`))
		}))
		defer srv.Close()
		p := &OpenAIResponses{Options: Options{BaseURL: srv.URL, APIKey: "k"}}
		events, err := p.Stream(context.Background(), agent.ModelRequest{RunID: "r"})
		if err != nil {
			t.Fatal(err)
		}
		var last agent.StreamEvent
		for e := range events {
			last = e
		}
		if last.Type != agent.EvDone || last.StopReason != agent.StopLength {
			t.Fatalf("终态 = %v %v", last.Type, last.StopReason)
		}
	})
	t.Run("truncated", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`data: {"type":"response.created","response":{"id":"r"}}

`))
			// 无终态，直接断流。
		}))
		defer srv.Close()
		p := &OpenAIResponses{Options: Options{BaseURL: srv.URL, APIKey: "k"}}
		events, err := p.Stream(context.Background(), agent.ModelRequest{RunID: "r"})
		if err != nil {
			t.Fatal(err)
		}
		var last agent.StreamEvent
		for e := range events {
			last = e
		}
		if last.Type != agent.EvError {
			t.Fatalf("截断应产 error 事件: %v", last.Type)
		}
		if !retryableStatus(last.Message) {
			t.Fatalf("截断应判可重试: %q", last.Message)
		}
	})
}
