// Package agent 实现 gax 的自研 Agent 核心：消息模型、流式事件、
// turn 循环、取消与限额。行为契约对齐 axiom apps/desktop/src/agent/core
// （见 docs/plans/001-mvp-rewrite.md §5.1），换语言不换语义。
package agent

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Role 是消息角色。
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// StopReason 与 axiom AssistantStopReason 对齐。
type StopReason string

const (
	StopStop    StopReason = "stop"
	StopToolUse StopReason = "tool_use"
	StopLength  StopReason = "length"
	StopError   StopReason = "error"
	StopAborted StopReason = "aborted"
)

// Block 是消息内容块的求和类型（text/image/thinking/tool_call）。
type Block interface {
	blockKind() string
}

// TextBlock 是纯文本块。
type TextBlock struct {
	Text string `json:"text"`
}

func (TextBlock) blockKind() string { return "text" }

// ImageBlock 是图片块，Data 为 base64 编码。
type ImageBlock struct {
	MediaType string `json:"mediaType"`
	Data      string `json:"data"`
}

func (ImageBlock) blockKind() string { return "image" }

// ThinkingBlock 是思考块；Signature 为 provider 签名（回传保持推理链）。
type ThinkingBlock struct {
	Thinking  string `json:"thinking"`
	Signature string `json:"signature,omitempty"`
	Redacted  bool   `json:"redacted,omitempty"`
}

func (ThinkingBlock) blockKind() string { return "thinking" }

// ToolCallBlock 持有一条工具调用。
type ToolCallBlock struct {
	Call ToolCall `json:"call"`
}

func (ToolCallBlock) blockKind() string { return "tool_call" }

// ToolCall 与 axiom ToolCall 对齐：Arguments 是解析后的 JSON（解析失败时为
// nil，错误记在 ArgumentError），RawArguments 始终保留原始增量拼接串。
type ToolCall struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Arguments        json.RawMessage `json:"arguments,omitempty"`
	RawArguments     string          `json:"rawArguments"`
	ArgumentError    string          `json:"argumentError,omitempty"`
	ThoughtSignature string          `json:"thoughtSignature,omitempty"`
}

// TokenUsage 是单次响应的 token 用量。
type TokenUsage struct {
	InputTokens      int64 `json:"inputTokens"`
	OutputTokens     int64 `json:"outputTokens"`
	CacheReadTokens  int64 `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int64 `json:"cacheWriteTokens,omitempty"`
}

// Billable 对齐 axiom 计费口径：output + 非缓存 input；缓存命中不计入。
func (u TokenUsage) Billable() int64 {
	return u.OutputTokens + u.InputTokens
}

// Add 累加用量。
func (u *TokenUsage) Add(o TokenUsage) {
	u.InputTokens += o.InputTokens
	u.OutputTokens += o.OutputTokens
	u.CacheReadTokens += o.CacheReadTokens
	u.CacheWriteTokens += o.CacheWriteTokens
}

// ArtifactRef 指向内容寻址 Artifact 存储中的外置大结果。
type ArtifactRef struct {
	SHA256 string `json:"sha256"`
	Kind   string `json:"kind"` // text | json | image
	Path   string `json:"path,omitempty"`
	Size   int64  `json:"size"`
}

// Message 是会话内的一条消息。content blocks 经 blockCodec 序列化。
type Message struct {
	ID     string  `json:"id"`
	Role   Role    `json:"role"`
	Blocks []Block `json:"blocks,omitempty"`
	// Tool 角色专属：对应的调用 ID 与工具名。
	ToolCallID string `json:"toolCallId,omitempty"`
	ToolName   string `json:"toolName,omitempty"`
	// Assistant 角色专属。
	StopReason StopReason  `json:"stopReason,omitempty"`
	ResponseID string      `json:"responseId,omitempty"`
	Provider   string      `json:"provider,omitempty"`
	Model      string      `json:"model,omitempty"`
	Usage      *TokenUsage `json:"usage,omitempty"`
	// Tool 角色专属：大结果外置引用与激活的后续工具。
	Artifact       *ArtifactRef `json:"artifact,omitempty"`
	AddedToolNames []string     `json:"addedToolNames,omitempty"`
	CreatedAt      time.Time    `json:"createdAt"`
}

// NewID 生成 crypto/rand 十六进制 ID。
func NewID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("agent: crypto/rand failed: %v", err))
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

// NewUserMessage 构造带文本内容的 user 消息。
func NewUserMessage(text string) Message {
	return Message{
		ID:        NewID("msg"),
		Role:      RoleUser,
		Blocks:    []Block{TextBlock{Text: text}},
		CreatedAt: time.Now(),
	}
}

// NewToolResultMessage 构造工具结果消息（工具名 + 调用 ID + 文本内容）。
func NewToolResultMessage(toolName, toolCallID, content string) Message {
	return Message{
		ID:         NewID("msg"),
		Role:       RoleTool,
		ToolName:   toolName,
		ToolCallID: toolCallID,
		Blocks:     []Block{TextBlock{Text: content}},
		CreatedAt:  time.Now(),
	}
}

// IsError 判断工具结果是否为错误态。
func (m *Message) IsError() bool {
	return m.Role == RoleTool && strings.HasPrefix(m.TextContent(), errorResultPrefix)
}

// errorResultPrefix 是工具错误的统一前缀（execTool 写入）。
const errorResultPrefix = "error: "

// HasToolCalls 报告是否为带工具调用的 assistant 消息。
func (m Message) HasToolCalls() bool {
	for _, b := range m.Blocks {
		if _, ok := b.(ToolCallBlock); ok {
			return true
		}
	}
	return false
}

// TextContent 返回文本块的纯文本投影（对齐 axiom content 语义）。
func (m *Message) TextContent() string {
	out := ""
	for _, b := range m.Blocks {
		if t, ok := b.(TextBlock); ok {
			if out != "" {
				out += "\n"
			}
			out += t.Text
		}
	}
	return out
}

// ToolCalls 返回消息中的全部工具调用。
func (m *Message) ToolCalls() []ToolCall {
	var calls []ToolCall
	for _, b := range m.Blocks {
		if tc, ok := b.(ToolCallBlock); ok {
			calls = append(calls, tc.Call)
		}
	}
	return calls
}

// MarshalBlock / UnmarshalBlock 是带 kind 判别的块编解码。
func MarshalBlock(b Block) ([]byte, error) {
	wire := struct {
		Kind  string `json:"kind"`
		Block Block  `json:"-"`
	}{Kind: b.blockKind(), Block: b}
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		Kind string          `json:"kind"`
		Body json.RawMessage `json:"body"`
	}{Kind: wire.Kind, Body: raw})
}

// UnmarshalBlock 按 kind 还原内容块。
func UnmarshalBlock(data []byte) (Block, error) {
	var tagged struct {
		Kind string          `json:"kind"`
		Body json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(data, &tagged); err != nil {
		return nil, err
	}
	switch tagged.Kind {
	case "text":
		var b TextBlock
		err := json.Unmarshal(tagged.Body, &b)
		return b, err
	case "image":
		var b ImageBlock
		err := json.Unmarshal(tagged.Body, &b)
		return b, err
	case "thinking":
		var b ThinkingBlock
		err := json.Unmarshal(tagged.Body, &b)
		return b, err
	case "tool_call":
		var b ToolCallBlock
		err := json.Unmarshal(tagged.Body, &b)
		return b, err
	default:
		return nil, fmt.Errorf("agent: unknown block kind %q", tagged.Kind)
	}
}

// MarshalJSON 走 tagged 块编码。
func (m Message) MarshalJSON() ([]byte, error) {
	type alias Message
	a := alias(m)
	a.Blocks = nil
	blocks := make([]json.RawMessage, 0, len(m.Blocks))
	for _, b := range m.Blocks {
		raw, err := MarshalBlock(b)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, raw)
	}
	return json.Marshal(struct {
		alias
		Blocks []json.RawMessage `json:"blocks,omitempty"`
	}{a, blocks})
}

// UnmarshalJSON 还原 tagged 块。
func (m *Message) UnmarshalJSON(data []byte) error {
	type alias Message
	var w struct {
		alias
		Blocks []json.RawMessage `json:"blocks,omitempty"`
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	*m = Message(w.alias)
	for _, raw := range w.Blocks {
		b, err := UnmarshalBlock(raw)
		if err != nil {
			return err
		}
		m.Blocks = append(m.Blocks, b)
	}
	return nil
}
