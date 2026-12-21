// Package provider 的 Provider Profile 解析：axiom providerProfile.ts 的 Go
// 逐字移植（TS reference 与 Rust provider_profiles.rs 的共享契约），由
// provider-parity-fixtures.json 黄金夹具锁死行为（testdata/）。
//
// 契约要点（与 TS 注释一一对应）：
//   - schema v1..v5 迁移链：v2 迁移 secret namespace，v3/v4 补 imageInput=catalog，
//     v5 允许显式声明；声明字段版本门禁（v4 携带即未知字段拒绝）；
//   - 三态 imageInput fail-closed（catalog/text/image，非法值报错不静默）；
//   - removed provider `minimax` → generic-anthropic-compatible 降级；
//   - legacy kind 迁移（demo/openai-compatible/openai-responses/anthropic 系）；
//   - demo 归一化固定契约（profileId=builtin.demo、无声明/secret 字段）；
//   - 规范化重校验（decode 后逐字段比对，非规范化数据 fail-closed）。
package provider

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// ---- 常量（generatedProviderData.ts PROVIDER_CONSTANTS）----

const (
	timeoutMinMs      = 1_000
	timeoutMaxMs      = 300_000
	timeoutDefaultMs  = 60_000
	maxOutputMin      = 1
	maxOutputMax      = 512_000
	maxOutputDefault  = 4_096
	contextMin        = 8_192
	contextMax        = 2_000_000
	contextDefault    = 128_000
	identifierMax     = 128
	endpointMax       = 4_096
	modelIDMax        = 256
	schemaV5          = 5 // PROVIDER_PROFILE_SCHEMA_VERSION
	schemaV4          = 4 // PREVIOUS
	schemaV3          = 3 // CURRENT_SECRET_NAMESPACE
	schemaV2          = 2 // SECRET_MIGRATION
	imageInputDeclMin = 5 // IMAGE_INPUT_DECLARATION_SCHEMA_VERSION
)

// ---- Provider 定义（generatedProviderData.ts PROVIDER_DATA）----

type providerAuth struct {
	none           bool
	defaultSecret  string
	required       bool
	legacyPrefixes []string
}

type providerDef struct {
	id         string
	apiFormat  string
	auth       providerAuth
	toolRefs   bool
	toolSearch bool
}

var providerDefs = map[string]providerDef{
	// demo 是一等公民 descriptor（离线离线档；auth none）。
	"demo":                         {"demo", "demo", providerAuth{true, "", false, nil}, false, false},
	"generic-openai-compatible":    {"generic-openai-compatible", "openai-compatible", providerAuth{false, "provider.openai-compatible.api-key", false, nil}, false, false},
	"custom-openai-compatible":     {"custom-openai-compatible", "openai-compatible", providerAuth{false, "provider.custom-openai-compatible.api-key", false, nil}, false, false},
	"openai":                       {"openai", "openai-responses", providerAuth{false, "provider.openai-responses.api-key", true, nil}, false, true},
	"generic-anthropic-compatible": {"generic-anthropic-compatible", "anthropic-compatible", providerAuth{false, "provider.generic-anthropic-compatible.api-key", false, []string{"provider.anthropic-compatible.api-key", "provider.minimax.api-key"}}, true, false},
	"custom-anthropic-compatible":  {"custom-anthropic-compatible", "anthropic-compatible", providerAuth{false, "provider.custom-anthropic-compatible.api-key", false, nil}, false, false},
	"zhipu-glm":                    {"zhipu-glm", "openai-compatible", providerAuth{false, "provider.zhipu-glm.api-key", false, nil}, false, false},
	"deepseek":                     {"deepseek", "openai-compatible", providerAuth{false, "provider.deepseek.api-key", false, nil}, false, false},
	"minimax-chat":                 {"minimax-chat", "openai-compatible", providerAuth{false, "provider.minimax-chat.api-key", false, nil}, false, false},
	"ollama":                       {"ollama", "openai-compatible", providerAuth{true, "", false, nil}, false, false},
	"gemini":                       {"gemini", "openai-compatible", providerAuth{false, "provider.gemini.api-key", true, nil}, false, false},
	"kimi":                         {"kimi", "openai-compatible", providerAuth{false, "provider.kimi.api-key", false, nil}, false, false},
	"kimi-coding":                  {"kimi-coding", "anthropic-compatible", providerAuth{false, "provider.kimi-coding.api-key", false, nil}, false, false},
	"orcarouter":                   {"orcarouter", "openai-compatible", providerAuth{false, "provider.orcarouter.api-key", false, nil}, false, false},
	"opencode-go":                  {"opencode-go", "openai-compatible", providerAuth{false, "provider.opencode-go.api-key", true, nil}, false, false},
	"command-code":                 {"command-code", "openai-compatible", providerAuth{false, "provider.command-code.api-key", true, nil}, false, false},
}

// legacyKinds 是 legacy 迁移入口接受的 kind 集合。
var legacyKinds = map[string]bool{
	"demo": true, "openai-compatible": true, "openai-responses": true,
	"anthropic-compatible": true, "minimax": true,
}

var identRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// ---- 归一化后的 Profile（与 TS ProviderProfile 对齐）----

// Profile 是 schema v5 规范化 profile。
type Profile struct {
	SchemaVersion   int        `json:"schemaVersion"`
	ProfileID       string     `json:"profileId"`
	ProviderID      string     `json:"providerId"`
	APIFormat       string     `json:"apiFormat"`
	Endpoint        string     `json:"endpoint"`
	ModelID         string     `json:"modelId"`
	ModelName       string     `json:"modelName,omitempty"`
	Website         string     `json:"website,omitempty"`
	TimeoutMs       int        `json:"timeoutMs"`
	MaxOutputTokens int        `json:"maxOutputTokens"`
	ContextWindow   int        `json:"contextWindow"`
	Capabilities    profileCap `json:"capabilities"`
	ImageInput      string     `json:"imageInput"`
	SecretID        string     `json:"secretId,omitempty"`
}

type profileCap struct {
	ToolReferences bool `json:"toolReferences"`
	ToolSearch     bool `json:"toolSearch"`
}

// DecodedProfile 带 decode 元数据（axiom DecodedProviderProfile）。
type DecodedProfile struct {
	Profile                        Profile
	RequiresPersistenceMigration   bool
	SecretSourceID, SecretTargetID string // 非空 = 存在 secret 迁移
}

// ---- 帮助函数 ----

func isRecord(m map[string]any) bool { return m != nil }

func assertExactFields(m map[string]any, allowed []string, label string) error {
	set := map[string]bool{}
	for _, k := range allowed {
		set[k] = true
	}
	var unexpected []string
	for k := range m {
		if !set[k] {
			unexpected = append(unexpected, k)
		}
	}
	if len(unexpected) > 0 {
		return fmt.Errorf("%s 包含未知字段：%s", label, strings.Join(unexpected, ", "))
	}
	return nil
}

func boundedInt(value float64, fallback, min, max int) int {
	v := int(value + 0.5) // Number.isFinite→round；NaN/Inf 走 fallback
	if v != int(value) && (value != value || value > 1e15 || value < -1e15) {
		v = fallback
	}
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func strictInt(value any, min, max int, label string) (int, error) {
	f, ok := value.(float64)
	if !ok || f != float64(int64(f)) || int(f) < min || int(f) > max {
		return 0, fmt.Errorf("%s 无效", label)
	}
	return int(f), nil
}

func legacyProviderID(kind string) string {
	switch kind {
	case "demo":
		return "demo"
	case "openai-compatible":
		return "generic-openai-compatible"
	case "openai-responses":
		return "openai"
	// 已移除的 minimax 内置入口统一降级（endpoint/modelId 原样保留）。
	default:
		return "generic-anthropic-compatible"
	}
}

func secretCompatible(providerID, secretID string) bool {
	def := providerDefs[providerID]
	if def.auth.none {
		return false
	}
	base := def.auth.defaultSecret
	return secretID == base || strings.HasPrefix(secretID, base+".")
}

func migrateSecretID(providerID string, value any) string {
	def := providerDefs[providerID]
	if def.auth.none {
		return ""
	}
	secret := asString(value)
	if secret == "" {
		return def.auth.defaultSecret
	}
	for _, legacy := range def.auth.legacyPrefixes {
		if secret == legacy {
			return def.auth.defaultSecret
		}
		if strings.HasPrefix(secret, legacy+".") {
			return def.auth.defaultSecret + secret[len(legacy):]
		}
	}
	return secret
}

func normalizeSecretID(providerID string, value any) (string, error) {
	if providerID == "demo" {
		return "", nil
	}
	def := providerDefs[providerID]
	if def.auth.none {
		return "", nil
	}
	secret := strings.TrimSpace(asString(value))
	if secret == "" {
		secret = def.auth.defaultSecret
	}
	if secret == "" || len(secret) > identifierMax || !identRe.MatchString(secret) {
		return "", fmt.Errorf("Provider Secret ID 无效")
	}
	if !secretCompatible(providerID, secret) {
		return "", fmt.Errorf("Provider Secret ID 与 Provider 身份不匹配")
	}
	return secret, nil
}

func normalizeImageInput(value any, label string) (string, error) {
	switch value {
	case nil:
		return "catalog", nil
	case "catalog", "text", "image":
		return value.(string), nil
	}
	return "", fmt.Errorf("%s 图片输入能力声明无效", label)
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

// ---- 核心归一化（normalizeProviderProfileDraftImpl）----

type draft struct {
	profileID, providerID, apiFormat, endpoint, modelID string
	modelName, website, secretID                        any // string or nil
	timeoutMs, maxOutputTokens, contextWindow           any // float64
	toolRefs, toolSearch                                any // bool
	imageInput                                          any
}

func normalizeDraft(p draft) (Profile, error) {
	def, known := providerDefs[p.providerID]
	if !known {
		return Profile{}, fmt.Errorf("不支持的 Provider")
	}
	if p.apiFormat != def.apiFormat {
		return Profile{}, fmt.Errorf("Provider 身份与 API 格式不匹配")
	}
	profileID := strings.TrimSpace(p.profileID)
	if profileID == "" || len(profileID) > identifierMax || !identRe.MatchString(profileID) {
		return Profile{}, fmt.Errorf("Provider Profile ID 无效")
	}
	if p.providerID == "demo" {
		return Profile{
			SchemaVersion: schemaV5, ProfileID: "builtin.demo", ProviderID: "demo",
			APIFormat: "demo", Endpoint: "", ModelID: "demo-v1",
			TimeoutMs: timeoutDefaultMs, MaxOutputTokens: maxOutputDefault,
			ContextWindow: contextDefault,
			Capabilities:  profileCap{},
			// demo 归一化固定契约不携带声明字段（能力恒为仅文本）。
			ImageInput: "",
		}, nil
	}
	endpoint := strings.TrimSpace(p.endpoint)
	modelID := strings.TrimSpace(p.modelID)
	modelName := strings.TrimSpace(asString(p.modelName))
	website := strings.TrimSpace(asString(p.website))
	if endpoint == "" {
		return Profile{}, fmt.Errorf("模型 Endpoint 不能为空")
	}
	if len(endpoint) > endpointMax {
		return Profile{}, fmt.Errorf("模型 Endpoint 过长")
	}
	if modelID == "" {
		return Profile{}, fmt.Errorf("模型 ID 不能为空")
	}
	if len(modelID) > modelIDMax {
		return Profile{}, fmt.Errorf("模型 ID 过长")
	}
	if len(modelName) > modelIDMax {
		return Profile{}, fmt.Errorf("模型名称过长")
	}
	if len(website) > modelIDMax {
		return Profile{}, fmt.Errorf("官网地址过长")
	}
	u, err := url.Parse(endpoint)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return Profile{}, fmt.Errorf("模型 Endpoint 不是有效 URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return Profile{}, fmt.Errorf("模型 Endpoint 仅支持 HTTP 或 HTTPS")
	}
	if u.User != nil {
		return Profile{}, fmt.Errorf("模型 Endpoint 不能包含用户名或密码")
	}
	secretID, err := normalizeSecretID(p.providerID, p.secretID)
	if err != nil {
		return Profile{}, err
	}
	imageInput, err := normalizeImageInput(p.imageInput, "Provider Profile")
	if err != nil {
		return Profile{}, err
	}
	out := Profile{
		SchemaVersion: schemaV5, ProfileID: profileID, ProviderID: p.providerID,
		APIFormat: p.apiFormat, Endpoint: endpoint, ModelID: modelID,
		TimeoutMs:       boundedInt(asFloat(p.timeoutMs), timeoutDefaultMs, timeoutMinMs, timeoutMaxMs),
		MaxOutputTokens: boundedInt(asFloat(p.maxOutputTokens), maxOutputDefault, maxOutputMin, maxOutputMax),
		ContextWindow:   boundedInt(asFloat(p.contextWindow), contextDefault, contextMin, contextMax),
		Capabilities: profileCap{
			ToolReferences: def.toolRefs && asBool(p.toolRefs),
			ToolSearch:     def.toolSearch && asBool(p.toolSearch),
		},
		ImageInput: imageInput,
		SecretID:   secretID,
		ModelName:  modelName,
		Website:    website,
	}
	if out.SecretID == "" {
		out.SecretID = ""
	}
	if out.ModelName == "" {
		out.ModelName = ""
	}
	if out.Website == "" {
		out.Website = ""
	}
	return out, nil
}

func asFloat(v any) float64 {
	f, _ := v.(float64)
	return f
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}
