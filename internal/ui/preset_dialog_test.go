package ui

import (
	"testing"

	kui "github.com/amuluze/kite/ui"
)

func TestProviderPresetPanelTwoColumnAndDemoOllamaFields(t *testing.T) {
	prov := &uiScriptProvider{}
	r, dataDir := newUITestRuntime(t, prov, nil)
	var app *DesktopApp
	tt := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		app.buildCatalogOverlays()
	}, 1180, 780)
	tt.Pump()

	app.catState.AddOpenSig.Set(true)
	tt.Pump()
	tt.Pump()

	if !tt.ClickKey("btn-preset-dropdown") {
		t.Fatal("preset dropdown not clickable")
	}
	tt.Pump()
	tt.Pump()

	if tt.FindKey("pg-settings-model-presets") == nil {
		t.Fatal("preset panel not mounted after opening dropdown")
	}
	// Expanded preset list replaces lower form fields (名称 / Endpoint) per pg-settings-model-presets.
	if tt.HasText("填服务商文档里的 API 地址") || tt.HasText("密钥从这个环境变量读取，不保存到 gax。") {
		t.Fatalf("form fields should be hidden while preset panel is expanded")
	}
	for _, g := range []string{"官方 API", "网关", "本地", "离线"} {
		if !tt.HasText(g) {
			t.Fatalf("missing preset group label %q", g)
		}
	}

	// Verify 2-column layout for 官方 API first pair (Anthropic and OpenAI share Y, differ in X).
	byKey := func(k string) *kui.Node {
		n := tt.FindKey(k)
		if n == nil {
			t.Fatalf("missing preset option key %s", k)
		}
		return n
	}
	findPresetByName := func(label string) *kui.Node {
		// Locate by matching text child or index from Presets.
		for i, p := range app.catState.Presets {
			if p.DisplayName == label {
				return byKey("preset-opt-" + itoa(i))
			}
		}
		t.Fatalf("preset %q not in catalog presets", label)
		return nil
	}
	pAnth := findPresetByName("Anthropic").Bounds()
	pOpenAI := findPresetByName("OpenAI").Bounds()
	if pAnth.W <= 0 || pOpenAI.W <= 0 {
		t.Fatalf("preset option bounds not laid out: %+v %+v", pAnth, pOpenAI)
	}
	if absFloat(pAnth.Y-pOpenAI.Y) > 1 || pOpenAI.X <= pAnth.X || absFloat(pAnth.W-pOpenAI.W) > 1 {
		t.Fatalf("Anthropic and OpenAI should sit side by side with equal width in 2-col row: anth=%+v openai=%+v", pAnth, pOpenAI)
	}
	pGemi := findPresetByName("Google Gemini").Bounds()
	if absFloat(pGemi.X-pAnth.X) > 1 || pGemi.Y <= pAnth.Y {
		t.Fatalf("second row left cell Google Gemini should align under Anthropic: %+v vs %+v", pGemi, pAnth)
	}
	// Ollama (single-item group) spans full width of two-col cell pair.
	pOllama := findPresetByName("Ollama").Bounds()
	if pOllama.W < pAnth.W*1.7 {
		t.Fatalf("Ollama single-item row should be full width, got W=%.1f vs 2-col cell W=%.1f", pOllama.W, pAnth.W)
	}
	// Entire expanded list (down to last Demo option) fits within the 780pt window without clipping.
	pDemoRow := findPresetByName("Demo").Bounds()
	if pDemoRow.Y+pDemoRow.H > 780 || pDemoRow.Y <= pOllama.Y {
		t.Fatalf("expanded preset list overflows window or overlaps groups: demo=%+v ollama=%+v", pDemoRow, pOllama)
	}

	// Select Demo: form returns, Demo hides API type / Endpoint / env fields and shows offline hint.
	pDemoIdx := -1
	for i, p := range app.catState.Presets {
		if p.PresetID == "demo" {
			pDemoIdx = i
		}
	}
	if pDemoIdx < 0 {
		t.Fatal("demo preset missing")
	}
	if !tt.ClickKey("preset-opt-" + itoa(pDemoIdx)) {
		t.Fatal("click demo preset failed")
	}
	tt.Pump()
	tt.Pump()
	if app.catState.AddOpenSig.Peek() != true {
		t.Fatal("selecting preset must not close provider-add dialog")
	}
	if !tt.HasText("离线回放，不需要 Endpoint 与密钥。") {
		t.Fatalf("demo offline hint missing; texts=%v", tt.Texts())
	}
	if tt.HasText("密钥从这个环境变量读取，不保存到 gax。") || tt.HasText("填服务商文档里的 API 地址") {
		t.Fatal("demo preset must hide Endpoint and env inputs")
	}
	// 名称 label/input remains visible for Demo (shows Demo value).
	if !tt.HasText("Demo") {
		t.Fatal("Demo name value should be prefilled and visible")
	}

	// Reopen dropdown and pick Ollama: hides env field, keeps Endpoint visible.
	tt.ClickKey("btn-preset-dropdown")
	tt.Pump()
	tt.Pump()
	ollamaIdx := -1
	for i, p := range app.catState.Presets {
		if p.PresetID == "ollama" {
			ollamaIdx = i
		}
	}
	if !tt.ClickKey("preset-opt-" + itoa(ollamaIdx)) {
		t.Fatal("click ollama preset failed")
	}
	tt.Pump()
	tt.Pump()
	if tt.HasText("密钥从这个环境变量读取，不保存到 gax。") {
		t.Fatal("Ollama preset must hide API key env field")
	}
	// Endpoint input itself is a TextInput whose value is Ollama URL.
	foundEp := false
	for _, txt := range tt.Texts() {
		if txt == "http://127.0.0.1:11434/v1" {
			foundEp = true
		}
	}
	if !foundEp {
		t.Fatalf("Ollama endpoint value not rendered in Endpoint input; texts=%v", tt.Texts())
	}
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
