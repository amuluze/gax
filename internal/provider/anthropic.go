package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/amu/gax/internal/agent"
)

const defaultAnthropicBase = "https://api.anthropic.com"

const anthropicVersion = "2023-06-01"

// Anthropic 是 anthropic-compatible（/v1/messages SSE）transport。
type Anthropic struct{ Options }

// Stream 实现 agent.Transport。
func (a *Anthropic) Stream(ctx context.Context, req agent.ModelRequest) (<-chan agent.StreamEvent, error) {
	if err := requireKey(a.APIKey); err != nil {
		return nil, err
	}
	body, err := a.buildRequest(req)
	if err != nil {
		return nil, err
	}
	base := defaultOr(a.BaseURL, defaultAnthropicBase)
	// BaseURL 允许带 /v1（兼容中转），不带则补。
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	httpReq, err := http.NewRequest(http.MethodPost, strings.TrimSuffix(base, "/")+"/messages", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", a.APIKey)
	httpReq.Header.Set("anthropic-version", anthropicVersion)

	ch := make(chan agent.StreamEvent)
	go func() {
		defer close(ch)
		st := &anthropicState{}
		err := postSSE(ctx, a.client(), httpReq, func(payload []byte) error {
			return emitJSON(payload, func(ev *anthropicSSE) error {
				for _, e := range st.mapEvent(ev, a.Model) {
					select {
					case ch <- e:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return nil
			})
		})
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

// ---- 请求编码 ----

type anthropicBlock struct {
	Type string `json:"type"`
	// text
	Text string `json:"text,omitempty"`
	// thinking
	Thinking  string `json:"thinking,omitempty"`
	Signature string `json:"signature,omitempty"`
	// tool_use / tool_result
	ID    string `json:"id,omitempty"`
	Name  string `json:"name,omitempty"`
	Input any    `json:"input,omitempty"`
	// tool_result
	ToolUseID string `json:"tool_use_id,omitempty"`
	Content   string `json:"content,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
}

type anthropicMessage struct {
	Role    string           `json:"role"`
	Content []anthropicBlock `json:"content"`
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anthropicRequest struct {
	Model     string             `json:"model"`
	MaxTokens int                `json:"max_tokens"`
	System    string             `json:"system,omitempty"`
	Messages  []anthropicMessage `json:"messages"`
	Tools     []anthropicTool    `json:"tools,omitempty"`
	Stream    bool               `json:"stream"`
}

// BuildMessagesRequest 导出请求编码（契约测试用）。
func (a *Anthropic) BuildMessagesRequest(req agent.ModelRequest) ([]byte, error) {
	return a.buildRequest(req)
}

func (a *Anthropic) buildRequest(req agent.ModelRequest) ([]byte, error) {
	maxTokens := a.MaxOutputTokens
	if maxTokens == 0 {
		if req.MaxOutputTokens > 0 {
			maxTokens = req.MaxOutputTokens
		} else {
			maxTokens = 8192 // anthropic 必填
		}
	}
	out := anthropicRequest{
		Model:     modelOrDefault(a.Model, req.Model.Model),
		MaxTokens: maxTokens,
		System:    req.SystemPrompt,
		Stream:    true,
	}
	for _, m := range req.Messages {
		var blocks []anthropicBlock
		switch m.Role {
		case agent.RoleUser:
			blocks = append(blocks, anthropicBlock{Type: "text", Text: m.TextContent()})
			out.Messages = appendMessage(out.Messages, "user", blocks)
		case agent.RoleAssistant:
			for _, b := range m.Blocks {
				switch tb := b.(type) {
				case agent.TextBlock:
					blocks = append(blocks, anthropicBlock{Type: "text", Text: tb.Text})
				case agent.ThinkingBlock:
					blocks = append(blocks, anthropicBlock{Type: "thinking", Thinking: tb.Thinking, Signature: tb.Signature})
				case agent.ToolCallBlock:
					input := map[string]any{}
					if len(tb.Call.Arguments) > 0 {
						_ = json.Unmarshal(tb.Call.Arguments, &input)
					}
					blocks = append(blocks, anthropicBlock{Type: "tool_use", ID: tb.Call.ID, Name: tb.Call.Name, Input: input})
				}
			}
			out.Messages = appendMessage(out.Messages, "assistant", blocks)
		case agent.RoleTool:
			isErr := strings.HasPrefix(m.TextContent(), "error:")
			blocks = append(blocks, anthropicBlock{
				Type: "tool_result", ToolUseID: m.ToolCallID,
				Content: m.TextContent(), IsError: isErr,
			})
			// tool_result 只能出现在 user 消息内。
			out.Messages = appendMessage(out.Messages, "user", blocks)
		}
	}
	for _, t := range req.Tools {
		schema := json.RawMessage(t.InputSchema)
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		out.Tools = append(out.Tools, anthropicTool{Name: t.Name, Description: t.Description, InputSchema: schema})
	}
	return json.Marshal(out)
}

// appendMessage 合并同角色相邻消息（anthropic 要求严格交替，连续同角色块并入上一条）。
func appendMessage(msgs []anthropicMessage, role string, blocks []anthropicBlock) []anthropicMessage {
	if len(blocks) == 0 {
		return msgs
	}
	if n := len(msgs); n > 0 && msgs[n-1].Role == role {
		msgs[n-1].Content = append(msgs[n-1].Content, blocks...)
		return msgs
	}
	return append(msgs, anthropicMessage{Role: role, Content: blocks})
}

// ---- 流解码 ----

type anthropicSSE struct {
	Type  string `json:"type"`
	Index *int   `json:"index"`
	// content_block_delta 与 message_delta 复用 delta 键但形状不同：
	// 合并为一个结构按需取用。
	Delta struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Message struct {
		ID    string `json:"id"`
		Model string `json:"model"`
	} `json:"message"`
	Usage *struct {
		InputTokens  int64 `json:"input_tokens"`
		OutputTokens int64 `json:"output_tokens"`
	} `json:"usage"`
	ContentBlock struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
}

type anthropicState struct {
	started   bool
	done      *agent.StreamEvent
	usage     *agent.TokenUsage
	stopTyped string
	blockKind map[int]string
}

func (s *anthropicState) mapEvent(ev *anthropicSSE, fallbackModel string) []agent.StreamEvent {
	var out []agent.StreamEvent
	switch ev.Type {
	case "message_start":
		if !s.started {
			s.started = true
			model := ev.Message.Model
			if model == "" {
				model = fallbackModel
			}
			out = append(out, agent.StreamEvent{Type: agent.EvStart, ResponseID: ev.Message.ID, ResponseModel: model})
		}
		if ev.Usage != nil {
			s.usage = &agent.TokenUsage{InputTokens: ev.Usage.InputTokens}
		}
	case "content_block_start":
		idx := 0
		if ev.Index != nil {
			idx = *ev.Index
		}
		if s.blockKind == nil {
			s.blockKind = map[int]string{}
		}
		switch ev.ContentBlock.Type {
		case "thinking":
			s.blockKind[idx] = "thinking"
			out = append(out, agent.StreamEvent{Type: agent.EvThinkingStart, ContentIndex: idx})
		case "text":
			s.blockKind[idx] = "text"
		case "tool_use":
			s.blockKind[idx] = "tool_use"
			out = append(out, agent.StreamEvent{
				Type: agent.EvToolCallStart, Index: idx,
				ToolID: ev.ContentBlock.ID, ToolName: ev.ContentBlock.Name,
			})
		}
	case "content_block_delta":
		idx := 0
		if ev.Index != nil {
			idx = *ev.Index
		}
		switch s.blockKind[idx] {
		case "text":
			if ev.Delta.Text != "" {
				out = append(out, agent.StreamEvent{Type: agent.EvTextDelta, ContentIndex: idx, Delta: ev.Delta.Text})
			}
		case "thinking":
			if ev.Delta.Thinking != "" {
				out = append(out, agent.StreamEvent{Type: agent.EvThinkingDelta, ContentIndex: idx, Delta: ev.Delta.Thinking})
			}
			if ev.Delta.Signature != "" {
				out = append(out, agent.StreamEvent{Type: agent.EvThinkingSignatureDelta, ContentIndex: idx, Delta: ev.Delta.Signature})
			}
		case "tool_use":
			if ev.Delta.PartialJSON != "" {
				out = append(out, agent.StreamEvent{Type: agent.EvToolCallDelta, Index: idx, ArgumentsDelta: ev.Delta.PartialJSON})
			}
		}
	case "content_block_stop":
		idx := 0
		if ev.Index != nil {
			idx = *ev.Index
		}
		if s.blockKind[idx] == "tool_use" {
			out = append(out, agent.StreamEvent{Type: agent.EvToolCallEnd, Index: idx})
		}
	case "message_delta":
		s.stopTyped = ev.Delta.StopReason
		if ev.Usage != nil && s.usage != nil {
			s.usage.OutputTokens = ev.Usage.OutputTokens
		}
	case "message_stop":
		s.done = &agent.StreamEvent{
			Type:       agent.EvDone,
			StopReason: mapAnthropicStop(s.stopTyped),
			Usage:      s.usage,
		}
		out = append(out, *s.done)
		s.done = nil
	case "error":
		out = append(out, agent.StreamEvent{Type: agent.EvError, Message: "anthropic stream error"})
	}
	return out
}

func mapAnthropicStop(s string) agent.StopReason {
	switch s {
	case "tool_use":
		return agent.StopToolUse
	case "max_tokens":
		return agent.StopLength
	case "refusal", "stop_sequence":
		return agent.StopStop
	default:
		return agent.StopStop
	}
}

var _ agent.Transport = (*Anthropic)(nil)
