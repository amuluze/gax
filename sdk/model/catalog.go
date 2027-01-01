package model

import (
	"context"
	"errors"
	"time"
)

var (
	ErrCatalogConflict            = errors.New("model catalog: revision or file content changed")
	ErrCatalogCorrupt             = errors.New("model catalog: models.yml is unreadable or corrupt")
	ErrCatalogNotFound            = errors.New("model catalog: provider or model not found")
	ErrCatalogInvalid             = errors.New("model catalog: invalid specification")
	ErrCatalogClosed              = errors.New("model catalog: runtime is closed")
	ErrCredentialStoreUnavailable = errors.New("model catalog: credential store unavailable")
	ErrDiscoveryUnavailable       = errors.New("model catalog: discovery unavailable")
	ErrDiscoveryFailed            = errors.New("model catalog: discovery failed")
)

type CatalogRevision uint64
type ModelRef struct{ Provider, Model string } // Provider 为 providerID（不含 "/"）；Model 为 modelID（可含 "/"），Model 为空在 Impact 中表示整服务商

type KeyState string

const (
	KeyNotRequired KeyState = "not_required" // 无需密钥（对应 UI「无需密钥」chip）
	KeySet         KeyState = "set"          // 已设置（对应「已设置」chip）
	KeyMissing     KeyState = "missing"      // 缺密钥（对应「缺密钥」chip）
)

type ProviderSpec struct {
	ID        string // providerID：唯一且创建后不可变，匹配 ^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$；SaveProvider 新建传空时由后端生成安全唯一 ID
	Name      string // 显示名，非空
	APIType   string // "anthropic" | "openai-compatible" | "demo" | 已注册协议类型；更新时不可改 APIType
	Endpoint  string // demo 必须为空；其余须为 http:// 或 https:// URL（更新时校验）
	EnvVar    string // 密钥环境变量名；空 = 无需密钥；非空须匹配 ^[A-Za-z_][A-Za-z0-9_]*$；绝不存密钥原值
	Enabled   bool   // 新建固定按 true 落盘；更新时忽略本字段保留原值，启停一律用 SetProviderEnabled
	Discovery string // 可选模型发现方式："" | "openai-models-list" | "anthropic-models-list" | "ollama"
}
type ModelSpec struct {
	TargetID       string   // 只读解析值，SaveModel 不得用它指定或覆盖授权
	ModelID        string   // 服务商内唯一非空，允许含 "/"，首尾无空白、不含控制字符
	Name           string   // 显示名；空时保存为 ModelID
	ContextWindow  int      // >0
	MaxOutput      int      // >0 且 <= ContextWindow（预设或用户显式模型校验）
	ThinkingLevels []string // 可选档位声明（omitempty）；nil 由适配器映射，设置页不暴露编辑
}
type ModelCapabilities struct {
	ContextWindow  int       `json:"context_window,omitempty"`
	MaxOutput      int       `json:"max_output,omitempty"`
	ThinkingLevels []string  `json:"thinking_levels,omitempty"`
	Source         string    `json:"source,omitempty"` // "discovery" | "probe"
	ProbedAt       time.Time `json:"probed_at,omitempty"`
}

// DiscoveryStatus reports the cache state of a provider configured for model discovery.
type DiscoveryStatus struct {
	Type      string
	Cached    bool
	Stale     bool
	FetchedAt time.Time
	ExpiresAt time.Time
}
type CatalogProvider struct {
	Spec      ProviderSpec
	Models    []ModelSpec
	KeyState  KeyState         // 视图生成时的本地密钥存在性快照（仅非网络检查）
	Discovery *DiscoveryStatus // 仅在 ProviderSpec.Discovery 非空时给出
}
type CatalogFileError struct {
	Path    string
	Line    int    // yaml.v3 错误行号；无法定位时 0
	Column  int    // 列号；无法定位时 0
	Message string // 脱敏后的解析/读取错误原因，绝不含密钥值
}
type CatalogView struct {
	Revision     CatalogRevision
	Path         string            // 实际读写的 models.yml 路径
	DefaultModel ModelRef          // DefaultModel.Model == "" 表示当前全局默认留空
	Providers    []CatalogProvider // LoadError != nil 时为空切片，UI 渲染错误态而非「空列表」
	LoadError    *CatalogFileError // 非 nil 表示 models.yml 读取/解析失败，所有写方法拒绝执行
}
type ProtocolInfo struct{ APIType, DisplayName string } // 接口类型下拉选项（内置 anthropic→Anthropic、openai-compatible→OpenAI 兼容、demo→Demo，以及已注册自定义协议）
// 只包含可核对的非秘密身份。CredentialSource 如 env:NAME、acct:LABEL 或 none。
type TargetDescriptor struct {
	Provider, Model, Protocol              string
	Endpoint, CredentialSource, Generation string
}
type ProviderBinding struct {
	Provider Provider
	Targets  []TargetDescriptor // 目录每个模型恰一项，发布前复制冻结
}
type ProtocolFactory struct {
	Info ProtocolInfo
	New  func(context.Context, ProviderSpec, []TargetDescriptor, AuthResolver) (ProviderBinding, error)
}
type ProviderPreset struct {
	PresetID        string
	GroupLabel      string
	DisplayName     string
	SuggestedID     string // 建议 providerID（添加界面在冲突时加 -2 等后缀，避免覆盖已有服务商）
	APIType         string
	DefaultEndpoint string
	EnvVar          string
	Discovery       string // 内置模型发现方式；空表示不启用
	LockedAPIType   bool
	Models          []ModelSpec
}

type ImpactToken string

type CatalogImpact struct {
	Token           ImpactToken
	Revision        CatalogRevision
	SessionCount    int
	SessionTitles   []string
	DefaultAffected bool
}

type ConnectionTestResult struct {
	OK              bool
	ProviderID      string
	ModelID         string
	InvokedProvider bool
	Attempts        int
	Latency         time.Duration
	Reason          string
}

type Catalog interface {
	View(context.Context) (CatalogView, error)
	Reload(context.Context) (CatalogView, error)
	Protocols() []ProtocolInfo
	Presets() []ProviderPreset
	SaveProvider(ctx context.Context, spec ProviderSpec, expectedRevision CatalogRevision) (CatalogRevision, error)
	SetProviderEnabled(ctx context.Context, providerID string, enabled bool, expectedRevision CatalogRevision) (CatalogRevision, error)
	RemoveProvider(ctx context.Context, providerID string, token ImpactToken) (CatalogRevision, error)
	SaveModel(ctx context.Context, providerID string, m ModelSpec, expectedRevision CatalogRevision) (CatalogRevision, error)
	RemoveModel(ctx context.Context, ref ModelRef, token ImpactToken) (CatalogRevision, error)
	SetDefaultModel(ctx context.Context, ref ModelRef, expectedRevision CatalogRevision) (CatalogRevision, error)
	Impact(ctx context.Context, ref ModelRef) (CatalogImpact, error)
	TestConnection(ctx context.Context, providerID, modelID string) (ConnectionTestResult, error)
	// SaveProviderKey persists a static API key for the provider's credential
	// label in the configured encrypted credential store (or an injected
	// AuthResolver's APIKeyStore). It never writes the secret to models.yml,
	// never reads environment variables, and does not change CatalogRevision.
	SaveProviderKey(ctx context.Context, providerID, apiKey string) error
	// RefreshDiscovery refreshes discovered models and capabilities for one provider
	// (or all discovery-configured providers when providerID is empty), persists
	// them in the cache, and publishes the updated catalog view.
	RefreshDiscovery(ctx context.Context, providerID string) (CatalogView, error)
	// ProbeCapabilities probes metadata capabilities for one model and caches the
	// result in the effective catalog view without modifying models.yml.
	ProbeCapabilities(ctx context.Context, providerID, modelID string) (ModelCapabilities, error)
}
