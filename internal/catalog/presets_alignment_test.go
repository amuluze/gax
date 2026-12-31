package catalog

import "testing"

// TestPresetsMatchDesignGroupsAndEndpoints verifies .docs/design/desktop.md §5.4 preset table
// and pg-settings-model-presets four-group list (自定义 + 官方 API 7 + 网关 3 + 本地 1 + 离线 1).
func TestPresetsMatchDesignGroupsAndEndpoints(t *testing.T) {
	list := DefaultPresets()
	byGroup := map[string][]string{}
	byPresetID := map[string]struct {
		apiType string
		ep      string
		env     string
		name    string
	}{}
	seenSugg := map[string]bool{}
	for _, p := range list {
		if p.PresetID == "custom" {
			continue
		}
		byGroup[p.GroupLabel] = append(byGroup[p.GroupLabel], p.DisplayName)
		byPresetID[p.PresetID] = struct {
			apiType string
			ep      string
			env     string
			name    string
		}{p.APIType, p.DefaultEndpoint, p.EnvVar, p.DisplayName}
		if p.SuggestedID == "" || seenSugg[p.SuggestedID] {
			t.Fatalf("preset %s missing or duplicate SuggestedID %q", p.PresetID, p.SuggestedID)
		}
		seenSugg[p.SuggestedID] = true
		if p.LockedAPIType != true && p.PresetID != "" {
			t.Fatalf("built-in preset %s must lock API type", p.PresetID)
		}
	}

	wantNames := map[string][]string{
		"官方 API": {"Anthropic", "OpenAI", "Google Gemini", "DeepSeek", "智谱 GLM", "Kimi", "MiniMax"},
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
		id      string
		apiType string
		ep      string
		env     string
	}{
		{"anthropic", "anthropic", "https://api.anthropic.com/v1/messages", "ANTHROPIC_API_KEY"},
		{"openai", "openai-compatible", "https://api.openai.com/v1", "OPENAI_API_KEY"},
		{"gemini", "openai-compatible", "", "GEMINI_API_KEY"},
		{"deepseek", "openai-compatible", "https://api.deepseek.com", "DEEPSEEK_API_KEY"},
		{"zhipu", "openai-compatible", "", "ZHIPU_API_KEY"},
		{"kimi", "openai-compatible", "", "MOONSHOT_API_KEY"},
		{"minimax", "openai-compatible", "", "GAX_API_KEY"},
		{"opencode-go", "openai-compatible", "", "GAX_API_KEY"},
		{"command-code", "openai-compatible", "", "GAX_API_KEY"},
		{"orcarouter", "openai-compatible", "", "GAX_API_KEY"},
		{"ollama", "openai-compatible", "http://127.0.0.1:11434/v1", ""},
		{"demo", "demo", "", ""},
	}
	for _, c := range checks {
		got, ok := byPresetID[c.id]
		if !ok {
			t.Fatalf("missing preset id %q", c.id)
		}
		if got.apiType != c.apiType || got.ep != c.ep || got.env != c.env {
			t.Fatalf("preset %s = (%s, %q, %q), want (%s, %q, %q)", c.id, got.apiType, got.ep, got.env, c.apiType, c.ep, c.env)
		}
	}
}
