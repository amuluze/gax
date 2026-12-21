package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/amu/gax/internal/agent"
)

const defaultOpenAIBase = "https://api.openai.com/v1"

// OpenAI 是 openai-compatible（chat/completions SSE）transport。
type OpenAI struct{ Options }

// Stream 实现 agent.Transport。
func (o *OpenAI) Stream(ctx context.Context, req agent.ModelRequest) (<-chan agent.StreamEvent, error) {
	if err := requireKey(o.APIKey); err != nil {
		return nil, err
	}
	body, err := o.buildRequest(req)
	if err != nil {
		return nil, err
	}
	url := strings.TrimSuffix(defaultOr(o.BaseURL, defaultOpenAIBase), "/") + "/chat/completions"
	httpReq, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+o.APIKey)

	ch := make(chan agent.StreamEvent)
	go func() {
		defer close(ch)
		st := &openAIState{}
		err := postSSE(ctx, o.client(), httpReq, func(payload []byte) error {
			return emitJSON(payload, func(chunk *openAIChunk) error {
				for _, e := range st.mapChunk(chunk, o.Model) {
					select {
					case ch <- e:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return nil
			})
		})
		// include_usage 的用量块晚于 finish 块到达：缓冲的 done 在流尾统一补发。
		if err == nil && st.done != nil {
			select {
			case ch <- *st.done:
			case <-ctx.Done():
			}
		}
		if err != nil && ctx.Err() == nil {
			ch <- agent.StreamEvent{Type: agent.EvError, Message: err.Error()}
		}
	}()
	return ch, nil
}

func defaultOr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// ---- 请求编码 ----

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    any              `json:"content,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type openAIToolCall struct {
	Index    int    `json:"index,omitempty"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function"`
}

type openAITool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type openAIRequest struct {
	Model         string          `json:"model"`
	Messages      []openAIMessage `json:"messages"`
	Tools         []openAITool    `json:"tools,omitempty"`
	Stream        bool            `json:"stream"`
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options,omitempty"`
	MaxTokens int `json:"max_tokens,omitempty"`
}

// BuildChatRequest 把 agent 请求编码为 chat/completions 载荷（导出供契约测试）。
func (o *OpenAI) BuildChatRequest(req agent.ModelRequest) ([]byte, error) {
	return o.buildRequest(req)
}

func (o *OpenAI) buildRequest(req agent.ModelRequest) ([]byte, error) {
	out := openAIRequest{
		Model:  modelOrDefault(o.Model, req.Model.Model),
		Stream: true,
		StreamOptions: &struct {
			IncludeUsage bool `json:"include_usage"`
		}{IncludeUsage: true},
	}
	if o.MaxOutputTokens > 0 {
		out.MaxTokens = o.MaxOutputTokens
	} else if req.MaxOutputTokens > 0 {
		out.MaxTokens = req.MaxOutputTokens
	}
	if sys := req.SystemPrompt; sys != "" {
		out.Messages = append(out.Messages, openAIMessage{Role: "system", Content: sys})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case agent.RoleUser:
			out.Messages = append(out.Messages, openAIMessage{Role: "user", Content: m.TextContent()})
		case agent.RoleAssistant:
			am := openAIMessage{Role: "assistant", Content: m.TextContent()}
			for _, c := range m.ToolCalls() {
				tc := openAIToolCall{ID: c.ID, Type: "function"}
				tc.Function.Name = c.Name
				tc.Function.Arguments = c.RawArguments
				am.ToolCalls = append(am.ToolCalls, tc)
			}
			if am.Content == "" && len(am.ToolCalls) > 0 {
				am.Content = nil
			}
			out.Messages = append(out.Messages, am)
		case agent.RoleTool:
			out.Messages = append(out.Messages, openAIMessage{
				Role: "tool", Content: m.TextContent(), ToolCallID: m.ToolCallID,
			})
		}
	}
	for _, t := range req.Tools {
		var ot openAITool
		ot.Type = "function"
		ot.Function.Name = t.Name
		ot.Function.Description = t.Description
		if t.InputSchema != "" {
			ot.Function.Parameters = json.RawMessage(t.InputSchema)
		} else {
			ot.Function.Parameters = json.RawMessage(`{"type":"object"}`)
		}
		out.Tools = append(out.Tools, ot)
	}
	return json.Marshal(out)
}

// ---- 流解码 ----

type openAIChunk struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Delta struct {
			Content          string           `json:"content"`
			ReasoningContent string           `json:"reasoning_content"`
			ToolCalls        []openAIToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
}

type openAIState struct {
	started  bool
	thinkIdx map[int]bool
	toolSeen map[int]bool
	done     *agent.StreamEvent // finish_reason 到达但 usage 未定时先缓冲
}

func (s *openAIState) mapChunk(c *openAIChunk, fallbackModel string) []agent.StreamEvent {
	var out []agent.StreamEvent
	if !s.started {
		s.started = true
		model := c.Model
		if model == "" {
			model = fallbackModel
		}
		out = append(out, agent.StreamEvent{Type: agent.EvStart, ResponseID: c.ID, ResponseModel: model})
	}
	if s.thinkIdx == nil {
		s.thinkIdx = map[int]bool{}
		s.toolSeen = map[int]bool{}
	}
	for _, ch := range c.Choices {
		d := ch.Delta
		if d.ReasoningContent != "" {
			// 兼容 deepseek 风格 reasoning_content：懒发 thinking_start。
			if !s.thinkIdx[0] {
				s.thinkIdx[0] = true
				out = append(out, agent.StreamEvent{Type: agent.EvThinkingStart, ContentIndex: 0})
			}
			out = append(out, agent.StreamEvent{Type: agent.EvThinkingDelta, ContentIndex: 0, Delta: d.ReasoningContent})
		}
		if d.Content != "" {
			out = append(out, agent.StreamEvent{Type: agent.EvTextDelta, ContentIndex: 1, Delta: d.Content})
		}
		for _, tc := range d.ToolCalls {
			if tc.ID != "" || tc.Function.Name != "" {
				if !s.toolSeen[tc.Index] {
					s.toolSeen[tc.Index] = true
					out = append(out, agent.StreamEvent{
						Type: agent.EvToolCallStart, Index: tc.Index,
						ToolID: tc.ID, ToolName: tc.Function.Name,
					})
				} else if tc.Function.Name != "" {
					// 名字分片补发（极少数 provider 分片发 name）。
					out = append(out, agent.StreamEvent{Type: agent.EvToolCallDelta, Index: tc.Index, NameDelta: tc.Function.Name})
				}
			}
			if tc.Function.Arguments != "" {
				out = append(out, agent.StreamEvent{Type: agent.EvToolCallDelta, Index: tc.Index, ArgumentsDelta: tc.Function.Arguments})
			}
		}
		if ch.FinishReason != "" {
			s.done = &agent.StreamEvent{Type: agent.EvDone, StopReason: mapFinishReason(ch.FinishReason)}
			if c.Usage != nil {
				s.done.Usage = &agent.TokenUsage{
					InputTokens:  c.Usage.PromptTokens,
					OutputTokens: c.Usage.CompletionTokens,
				}
				out = append(out, *s.done)
				s.done = nil
			}
		}
	}
	if c.Usage != nil && s.done != nil {
		// include_usage：用量块在 finish 块之后单独到达。
		s.done.Usage = &agent.TokenUsage{
			InputTokens:  c.Usage.PromptTokens,
			OutputTokens: c.Usage.CompletionTokens,
		}
		out = append(out, *s.done)
		s.done = nil
	}
	return out
}

func mapFinishReason(s string) agent.StopReason {
	switch s {
	case "tool_calls", "function_call":
		return agent.StopToolUse
	case "length":
		return agent.StopLength
	default:
		return agent.StopStop
	}
}

var _ agent.Transport = (*OpenAI)(nil)
