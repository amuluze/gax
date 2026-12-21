package agent

import "context"

// EventType 与 axiom ModelStreamEvent 的判别值对齐（transport 层）。
type EventType string

const (
	EvStart                  EventType = "start"
	EvTextDelta              EventType = "text_delta"
	EvThinkingStart          EventType = "thinking_start"
	EvThinkingDelta          EventType = "thinking_delta"
	EvThinkingSignatureDelta EventType = "thinking_signature_delta"
	EvThinkingEnd            EventType = "thinking_end"
	EvToolCallStart          EventType = "tool_call_start"
	EvToolCallDelta          EventType = "tool_call_delta"
	EvToolCallEnd            EventType = "tool_call_end"
	EvDone                   EventType = "done"
	EvError                  EventType = "error"
)

// StreamEvent 是 transport 层流事件（扁平结构，字段按 Type 取用）。
type StreamEvent struct {
	Type              EventType   `json:"type"`
	ResponseID        string      `json:"responseId,omitempty"`
	ResponseModel     string      `json:"responseModel,omitempty"`
	Delta             string      `json:"delta,omitempty"`
	ContentIndex      int         `json:"contentIndex,omitempty"`
	ThinkingSignature string      `json:"thinkingSignature,omitempty"`
	Redacted          bool        `json:"redacted,omitempty"`
	Index             int         `json:"index,omitempty"`
	ToolID            string      `json:"toolId,omitempty"`
	ToolName          string      `json:"toolName,omitempty"`
	NameDelta         string      `json:"nameDelta,omitempty"`
	ArgumentsDelta    string      `json:"argumentsDelta,omitempty"`
	ThoughtSignature  string      `json:"thoughtSignature,omitempty"`
	StopReason        StopReason  `json:"stopReason,omitempty"`
	Usage             *TokenUsage `json:"usage,omitempty"`
	Message           string      `json:"message,omitempty"`
}

// UIEventType 与 axiom AssistantMessageEvent 对齐（UI 投影层，带 contentIndex）。
type UIEventType string

const (
	UIInvalid       UIEventType = ""
	UITextStart     UIEventType = "text_start"
	UITextDelta     UIEventType = "text_delta"
	UITextEnd       UIEventType = "text_end"
	UIThinkingStart UIEventType = "thinking_start"
	UIThinkingDelta UIEventType = "thinking_delta"
	UIThinkingEnd   UIEventType = "thinking_end"
	UIToolcallStart UIEventType = "toolcall_start"
	UIToolcallDelta UIEventType = "toolcall_delta"
	UIToolcallEnd   UIEventType = "toolcall_end"
)

// UIEvent 是发给观察者的助手消息投影事件。
type UIEvent struct {
	Type         UIEventType `json:"type"`
	ContentIndex int         `json:"contentIndex"`
	Delta        string      `json:"delta,omitempty"`
	Content      string      `json:"content,omitempty"`
	ToolID       string      `json:"toolId,omitempty"`
	ToolName     string      `json:"toolName,omitempty"`
}

// Transport 把 ModelRequest 变成流事件。channel 在 done/error 后关闭；
// 取消经 ctx 传播。
type Transport interface {
	Stream(ctx context.Context, req ModelRequest) (<-chan StreamEvent, error)
}

// ModelRequest 与 axiom ModelRequest 对齐。
type ModelRequest struct {
	SessionID       string
	RunID           string
	SystemPrompt    string
	Model           ModelRef
	Messages        []Message
	Tools           []ModelToolDefinition
	MaxOutputTokens int
	// StablePrefix 是跨 run 稳定的前缀消息（axiom stablePrefix 同位）：
	// 估算请求字节时排除（对齐 modelRequestByteLength 的 stablePrefix 剔除），
	// provider 层（P4）用它做 prompt cache 复用。
	StablePrefix []Message
}

// ModelRef 标识 provider 与模型。
type ModelRef struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// ModelToolDefinition 是发给模型的活动工具定义。
type ModelToolDefinition struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema string `json:"inputSchema"` // JSON schema 字符串
}
