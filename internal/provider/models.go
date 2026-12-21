package provider

import "strings"

// ModelSpec 是已知模型的窗口与默认输出上限（保守公开值）。
type ModelSpec struct {
	ContextWindow int
	MaxOutput     int
}

// modelCatalog 是按模型 ID 前缀匹配的窗口覆盖表。
// agent 默认 200k 在此之上；未命中条目走默认值。
var modelCatalog = []struct {
	prefix string
	spec   ModelSpec
}{
	// Anthropic
	{"claude-opus-4", ModelSpec{ContextWindow: 200_000, MaxOutput: 32_000}},
	{"claude-sonnet-4", ModelSpec{ContextWindow: 200_000, MaxOutput: 64_000}},
	{"claude-haiku-4", ModelSpec{ContextWindow: 200_000, MaxOutput: 64_000}},
	{"claude-3-7-sonnet", ModelSpec{ContextWindow: 200_000, MaxOutput: 64_000}},
	{"claude-3-5-sonnet", ModelSpec{ContextWindow: 200_000, MaxOutput: 8_192}},
	{"claude-3-5-haiku", ModelSpec{ContextWindow: 200_000, MaxOutput: 8_192}},
	{"claude-3-opus", ModelSpec{ContextWindow: 200_000, MaxOutput: 4_096}},
	// OpenAI
	{"gpt-4.1", ModelSpec{ContextWindow: 1_000_000, MaxOutput: 32_768}},
	{"gpt-4o", ModelSpec{ContextWindow: 128_000, MaxOutput: 16_384}},
	{"gpt-4-turbo", ModelSpec{ContextWindow: 128_000, MaxOutput: 4_096}},
	{"o3", ModelSpec{ContextWindow: 200_000, MaxOutput: 100_000}},
	{"o4-mini", ModelSpec{ContextWindow: 200_000, MaxOutput: 100_000}},
	// 国产
	{"glm-4", ModelSpec{ContextWindow: 128_000, MaxOutput: 4_096}},
	{"glm-5", ModelSpec{ContextWindow: 200_000, MaxOutput: 32_768}},
	{"deepseek-chat", ModelSpec{ContextWindow: 128_000, MaxOutput: 8_192}},
	{"deepseek-reasoner", ModelSpec{ContextWindow: 128_000, MaxOutput: 64_000}},
	{"kimi-k2", ModelSpec{ContextWindow: 256_000, MaxOutput: 8_192}},
	{"moonshot-v1", ModelSpec{ContextWindow: 128_000, MaxOutput: 4_096}},
	{"minimax-m2", ModelSpec{ContextWindow: 200_000, MaxOutput: 32_768}},
	{"abab", ModelSpec{ContextWindow: 128_000, MaxOutput: 4_096}},
}

// DefaultContextWindow 是目录未命中时的窗口。
const DefaultContextWindow = 200_000

// DefaultMaxOutput 是目录未命中时的输出上限。
const DefaultMaxOutput = 8_192

// LookupModelSpec 按模型 ID 前缀查目录（大小写不敏感）。
func LookupModelSpec(modelID string) ModelSpec {
	id := strings.ToLower(modelID)
	for _, e := range modelCatalog {
		if strings.HasPrefix(id, e.prefix) {
			return e.spec
		}
	}
	return ModelSpec{ContextWindow: DefaultContextWindow, MaxOutput: DefaultMaxOutput}
}
