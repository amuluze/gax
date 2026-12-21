package provider

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// ErrNoAPIKeyEnv 表示解析链上找不到可用 API key（区别于 demo.ErrNoAPIKey）。
var ErrNoAPIKeyEnv = errors.New("未找到 API key")

// APIKeyEnvVars 按优先级排列的环境变量解析链：
// GAX_API_KEY 全局覆盖 > 厂商专属变量。fmtHint 是缺失时报错提示。
var APIKeyEnvVars = []struct {
	Env     string
	FmtHint string
}{
	{"GAX_API_KEY", "设置 GAX_API_KEY"},
	{"OPENAI_API_KEY", "OpenAI 兼容端点：设置 OPENAI_API_KEY"},
	{"ANTHROPIC_API_KEY", "Anthropic 兼容端点：设置 ANTHROPIC_API_KEY"},
	{"ZHIPU_API_KEY", "GLM 端点：设置 ZHIPU_API_KEY"},
	{"DEEPSEEK_API_KEY", "DeepSeek 端点：设置 DEEPSEEK_API_KEY"},
	{"MOONSHOT_API_KEY", "Kimi 端点：设置 MOONSHOT_API_KEY"},
	{"GEMINI_API_KEY", "Gemini 端点：设置 GEMINI_API_KEY"},
}

// ResolveAPIKey 依序探测环境变量，返回 (key, 来源变量名)。
// 值 trim 后为空视为不存在（防全空白 env）。
func ResolveAPIKey() (string, string) {
	for _, v := range APIKeyEnvVars {
		if key := strings.TrimSpace(os.Getenv(v.Env)); key != "" {
			return key, v.Env
		}
	}
	return "", ""
}

// RequireAPIKey 是 ResolveAPIKey 的报错版（带全部尝试过的变量名）。
func RequireAPIKey() (string, error) {
	key, _ := ResolveAPIKey()
	if key == "" {
		names := make([]string, len(APIKeyEnvVars))
		hints := make([]string, 0, len(APIKeyEnvVars))
		for i, v := range APIKeyEnvVars {
			names[i] = v.Env
			hints = append(hints, v.FmtHint)
		}
		return "", fmt.Errorf("%w（尝试过：%s）\n%s", ErrNoAPIKeyEnv, strings.Join(names, ", "), strings.Join(hints, "\n"))
	}
	return key, nil
}
