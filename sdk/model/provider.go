package model

import (
	"context"
	"github.com/amu/gax/sdk/message"
	"io"
	"time"
)

type ToolSpec struct{ Name, Description, Schema string }
type ToolChoice struct{ Mode, Name string } // Mode: "auto" | "none" | "required" | "named"
type ThinkingConfig struct {
	Level        string // "off" | "low" | "medium" | "high"；适配器不支持指定档时映射到最近支持档并在 Final.Notes 说明实际档位（Stop 不受影响）
	BudgetTokens int    // 可选显式思考预算，0 表示按 Level 默认；Level=="off" 时忽略
}

// 每次 Generate 独占的最小读取能力；不能按任意 ID 读取会话对象。
type AttachmentReader interface {
	Open(context.Context, message.Blob) (io.ReadCloser, error)
}
type Request struct {
	MaxOutput   int              // 本次允许生成的最大 token 数，>0，不大于目录模型上限和剩余预算
	Attachments AttachmentReader // 无可见附件时 nil；仅当次请求有效
	Model       string           // 具体 modelID（Provider 实例已知协议/端点，或由 model 路由到实例）
	Thinking    ThinkingConfig
	MaxAttempts int // 本次 Generate 内允许的最大网络出网次数硬上限（含首次；≥1，预算耗尽必须停止出网）；internal/ai 独占重试，内置适配器收到的恒为 1
	Attempt     int // 当前逻辑请求已进入的尝试序号（从 1 开始；适配器内部每次出网递增并在 Final/Error.Attempts 报告真实总出网次数）
	Deadline    time.Time
	System      []string
	History     []message.Message // 已按当前 Scope 过滤/重编码过 Opaque，工具组已配对并按 batchId 归组 + ordinal 排序
	Tools       []ToolSpec
	ToolChoice  ToolChoice
}
type Usage struct {
	Input, Output, CacheRead, CacheWrite *int64 // nil = 未知，不当 0
}
type StopReason string

const (
	StopEnd       StopReason = "end"
	StopToolCalls StopReason = "tool_calls"
	StopLength    StopReason = "length"
	StopError     StopReason = "error"
	StopCanceled  StopReason = "canceled"
)

type ErrorCategory string

const (
	ErrorConnection       ErrorCategory = "connection"
	ErrorRateLimited      ErrorCategory = "rate_limited"
	ErrorQuota            ErrorCategory = "quota"
	ErrorAuth             ErrorCategory = "auth"
	ErrorModelUnavailable ErrorCategory = "model_unavailable"
	ErrorContextOverflow  ErrorCategory = "context_overflow"
	ErrorProtocol         ErrorCategory = "protocol"
	ErrorUnsafeReplay     ErrorCategory = "unsafe_replay"
	ErrorUnsupported      ErrorCategory = "unsupported"
)

type Error struct {
	Category   ErrorCategory
	RetryAfter time.Duration
	Replayable bool // 仅表明能否安全重放，不能由本次额度耗尽推导；true 仍需类别与上层预算允许
	Attempts   int
	Partial    *message.Message // 错误前已收到的部分内容；有它或已执行工具时上层不得从头盲目重放
	Usage      *Usage
	Cause      error // 仅内部分类，禁止含原始凭据；不得直接拼进公开说明
}

func (e *Error) Error() string {
	switch e.Category {
	case ErrorConnection, ErrorRateLimited, ErrorQuota, ErrorAuth, ErrorModelUnavailable,
		ErrorContextOverflow, ErrorProtocol, ErrorUnsafeReplay, ErrorUnsupported:
		return string(e.Category)
	default:
		return "provider_error"
	}
}

type Final struct {
	Assistant message.Message // 完整助手消息，含完整 Call 块与必要的 Opaque（私有块由内部记录器持久化）
	Stop      StopReason
	Usage     Usage
	Attempts  int      // 本次 Generate 实际发生的网络出网次数
	Notes     []string // 适配器补充说明，如 Thinking 档位映射结果、协议降级提示
}
type Delta struct {
	Block    int
	Kind     string // "text" | "reasoning"（UI 可显示通用思考摘要；Opaque 签名不走 Delta）
	Fragment string
}
type Provider interface {
	Generate(context.Context, Request, func(Delta) error) (Final, error)
}

// 工厂创建、持有外部资源的实例实现此接口。
type ManagedProvider interface {
	Provider
	Close(context.Context) error
}

// AuthResolver 由内置 Provider 适配器在每次网络出网前调用；Value 只在适配器内存使用，禁止写入日志/事件/错误文本。
type AuthResolver interface {
	Resolve(ctx context.Context, target TargetDescriptor) (Credential, error)
}

// CredentialPresence is an optional AuthResolver capability: it reports
// whether the named credential source currently resolves to a non-empty
// secret, without returning the secret value.
type CredentialPresence interface {
	HasCredential(ctx context.Context, source string) bool
}

// APIKeyStore is an optional AuthResolver capability: it persists a static API
// key for a credential source label (for example the legacy label
// "env:OPENAI_API_KEY", which maps to a row key and is not read from the
// process environment) in the underlying encrypted credential store.
type APIKeyStore interface {
	SaveAPIKey(ctx context.Context, source, apiKey string) error
}
type Credential struct {
	Source string // 须与 target.CredentialSource 相等；不可由密钥派生
	Kind   string // "bearer" | "api-key" | "header"
	Name   string // Kind=="header" 时的头名（如 "x-api-key"），其余可空
	Value  string // 密钥原值；绝不出现在 Request、日志、事件与缓存键
}
