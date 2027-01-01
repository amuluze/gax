package catalog

import "testing"

// TestPresetsMatchDesignGroupsAndEndpoints verifies .docs/design/desktop.md §5.4 preset table
// and pg-settings-model-presets four-group list (自定义 + 官方 API 7 + 网关 3 + 本地 1 + 离线 1).
func TestPresetsMatchDesignGroupsAndEndpoints(t *testing.T) {
	list := DefaultPresets()
	byGroup := map[string][]string{}
	byPresetID := map[string]struct {
		apiType   string
		ep        string
		env       string
		discovery string
		name      string
	}{}
	seenSugg := map[string]bool{}
	for _, p := range list {
		if p.PresetID == "custom" {
			continue
		}
		byGroup[p.GroupLabel] = append(byGroup[p.GroupLabel], p.DisplayName)
		byPresetID[p.PresetID] = struct {
			apiType   string
			ep        string
			env       string
			discovery string
			name      string
		}{p.APIType, p.DefaultEndpoint, p.EnvVar, p.Discovery, p.DisplayName}
		if p.SuggestedID == "" || seenSugg[p.SuggestedID] {
			t.Fatalf("preset %s missing or duplicate SuggestedID %q", p.PresetID, p.SuggestedID)
		}
		seenSugg[p.SuggestedID] = true
		if p.LockedAPIType != true && p.PresetID != "" {
			t.Fatalf("built-in preset %s must lock API type", p.PresetID)
		}
	}

	wantNames := map[string][]string{
		"官方 API": {"Anthropic", "OpenAI", "Google Gemini", "DeepSeek", "智谱 GLM", "Kimi", "MiniMax", "MiniMax（中国站）"},
		"网关":     {"OpenCode Go", "Command Code", "OrcaRouter"},
		"本地":     {"Ollama"},
		"离线":     {"Demo"},
	}
	for g, want := range wantNames {
		got := byGroup[g]
		if len(got) != len(want) {
			t.Fatalf("group %s = %v, want %v", g, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("group %s[%d] = %q, want %q (all %v)", g, i, got[i], want[i], got)
			}
		}
	}
	if len(byGroup) != len(wantNames) {
		t.Fatalf("unexpected extra preset groups: %v", byGroup)
	}

	checks := []struct {
		id        string
		apiType   string
		ep        string
		env       string
		discovery string
	}{
		{"anthropic", "anthropic", "https://api.anthropic.com/v1/messages", "ANTHROPIC_API_KEY", "anthropic-models-list"},
		{"openai", "openai-compatible", "https://api.openai.com/v1", "OPENAI_API_KEY", "openai-models-list"},
		{"gemini", "gemini", "https://generativelanguage.googleapis.com/v1beta", "GEMINI_API_KEY", "gemini-models-list"},
		{"deepseek", "openai-compatible", "https://api.deepseek.com/v1", "DEEPSEEK_API_KEY", "openai-models-list"},
		{"zhipu", "openai-compatible", "https://open.bigmodel.cn/api/paas/v4", "ZHIPU_API_KEY", "openai-models-list"},
		{"kimi", "openai-compatible", "https://api.moonshot.cn/v1", "MOONSHOT_API_KEY", "openai-models-list"},
		{"minimax", "openai-compatible", "https://api.minimax.io/v1", "MINIMAX_API_KEY", "openai-models-list"},
		{"minimax-cn", "openai-compatible", "https://api.minimaxi.com/v1", "MINIMAX_CN_API_KEY", "openai-models-list"},
		{"opencode-go", "openai-compatible", "https://opencode.ai/inference/go/openai/v1", "OPENCODE_API_KEY", "openai-models-list"},
		{"command-code", "openai-compatible", "https://api.commandcode.ai/provider/v1", "COMMAND_CODE_API_KEY", "openai-models-list"},
		{"orcarouter", "openai-compatible", "https://api.orcarouter.ai/v1", "ORCAROUTER_API_KEY", "openai-models-list"},
		{"ollama", "openai-compatible", "http://127.0.0.1:11434/v1", "", "ollama"},
		{"demo", "demo", "", "", ""},
	}
	for _, c := range checks {
		got, ok := byPresetID[c.id]
		if !ok {
			t.Fatalf("missing preset id %q", c.id)
		}
		if got.apiType != c.apiType || got.ep != c.ep || got.env != c.env || got.discovery != c.discovery {
			t.Fatalf("preset %s = (%s, %q, %q, %q), want (%s, %q, %q, %q)", c.id, got.apiType, got.ep, got.env, got.discovery, c.apiType, c.ep, c.env, c.discovery)
		}
	}
}
