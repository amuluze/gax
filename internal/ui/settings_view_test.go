package ui

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/amu/gax/sdk/model"
	kui "github.com/amuluze/kite/ui"
)

func TestSettingsDialogCardGeometryAndResize(t *testing.T) {
	prov := &uiScriptProvider{}
	r, dataDir := newUITestRuntime(t, prov, nil)
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		app.BuildRootView()
	}, 1180, 780)
	tester.Pump()

	app.ApplyViewportOnUI(1180, 780)
	app.SettingsOpenSig.Set(true)
	tester.Pump()
	card := tester.FindKey("ui-dialog-card")
	if card == nil {
		t.Fatal("ui-dialog-card missing when settings open")
	}
	if b := card.Bounds(); int(b.W) != 760 || int(b.H) != 660 {
		t.Fatalf("1180x780 settings dialog card = %.0fx%.0f, want 760x660", b.W, b.H)
	}

	// General page now has three cards; its body must scroll via wheel/scrollbar.
	scroll := tester.FindKey("settings-body-scroll")
	if scroll == nil {
		t.Fatal("settings-body-scroll missing when settings open")
	}
	if !tester.ScrollKey("settings-body-scroll", 120) {
		t.Fatal("settings-body-scroll not scrollable by wheel")
	}
	if scroll.ScrollOffset() <= 0 {
		t.Fatalf("settings body did not scroll: offset=%v", scroll.ScrollOffset())
	}

	// Terminal settings card lives on General; the old Terminal tab must not exist.
	if tester.FindKey("settings-nav-terminal") != nil {
		t.Fatal("settings-nav-terminal should be removed after moving card to General")
	}
	if !tester.ClickKey("settings-nav-general") {
		t.Fatal("settings-nav-general not clickable")
	}
	tester.Pump()
	if app.SettingsTabSig.Peek() != "general" {
		t.Fatalf("nav click tab = %q, want general", app.SettingsTabSig.Peek())
	}
	for _, want := range []string{"字体", "字号", "回滚行数", "JetBrains Mono"} {
		if !tester.HasText(want) {
			t.Fatalf("settings general tab missing terminal setting %q; texts=%v", want, tester.Texts())
		}
	}
	for _, step := range []struct{ nav, text string }{
		{"about", "v1.5.2"},
		{"about", "原生窗口与自绘界面。"},
		{"about", "internal/term 自研 VT 屏幕模型。"},
		{"keys", "非 macOS 平台把 ⌘ 换成 Ctrl。快捷键暂不可自定义。"},
		{"archive", "还没有已归档的会话"},
	} {
		if tester.ClickKey("settings-nav-" + step.nav) {
			tester.Pump()
		}
		if !tester.HasText(step.text) {
			t.Fatalf("settings %s tab missing %q; texts=%v", step.nav, step.text, tester.Texts())
		}
	}
	if !tester.ClickKey("settings-nav-general") {
		t.Fatal("settings-nav-general not clickable")
	}
	tester.Pump()
	if !tester.ClickKey("select-theme-mode") {
		t.Fatal("theme dropdown trigger not clickable")
	}
	tester.Pump()
	if !tester.ClickKey("theme-opt-dark") {
		t.Fatal("theme-opt-dark popover option not clickable")
	}
	tester.Pump()
	if app.ThemeModeSig.Peek() != "dark" {
		t.Fatalf("theme after picking dark = %q", app.ThemeModeSig.Peek())
	}

	// Resize down to 800x600 -> 760x560 narrow dialog.
	app.ApplyViewportOnUI(800, 600)
	tester.Resize(800, 600)
	tester.Pump()
	tester.Pump()
	card = tester.FindKey("ui-dialog-card")
	if card == nil {
		t.Fatal("ui-dialog-card missing after resize to 800x600")
	}
	if b := card.Bounds(); int(b.W) != 760 || int(b.H) != 560 {
		t.Fatalf("800x600 settings dialog card = %.0fx%.0f, want 760x560", b.W, b.H)
	}
	if !tester.ClickKey("btn-close-settings") {
		t.Fatal("btn-close-settings not clickable")
	}
	tester.Pump()
	if app.SettingsOpenSig.Peek() {
		t.Fatal("close button should set SettingsOpenSig false")
	}
}

func TestSettingsModelDiscoveryListIntegration(t *testing.T) {
	prov := &uiScriptProvider{}
	r, dataDir := newUITestRuntime(t, prov, nil)
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		app.SettingsTabSig.Set("model")
		app.BuildRootView()
	}, 1180, 780)
	waitCatalogLoadedOnUI(t, tester, app)

	view := model.CatalogView{
		Revision: 7,
		Providers: []model.CatalogProvider{{
			Spec:      model.ProviderSpec{ID: "p1", Name: "P1", APIType: "openai-compatible", Endpoint: "https://p1.example/v1", Discovery: "openai-models-list", Enabled: true},
			KeyState:  model.KeyNotRequired,
			Discovery: &model.DiscoveryStatus{Type: "openai-models-list", Cached: true, FetchedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)},
			Models: []model.ModelSpec{
				{ModelID: "discovered", Name: "Discovered Model", ContextWindow: 32000, MaxOutput: 2048},
			},
		}},
	}
	app.catState.applyViewOnUI(view)
	app.SettingsOpenSig.Set(true)
	tester.Pump()

	if tester.FindKey("refresh-discovery-p1") == nil {
		t.Fatal("provider refresh discovery button missing")
	}
	if tester.FindKey("discovery-status-p1") != nil || tester.HasText("模型发现已缓存") {
		t.Fatal("fresh cached discovery status should stay silent in provider card")
	}
	if tester.FindKey("model-radio-p1-discovered") == nil {
		t.Fatal("discovered model row missing from settings model list")
	}
	if !tester.HasText("Discovered Model") {
		t.Fatal("discovered model name missing")
	}

	// Layout: provider card stays at the design width; the model table and
	// add-provider action align to the model-page card and header.
	provider := tester.FindKey("provider-p1")
	row := tester.FindKey("model-row-p1-discovered")
	remove := tester.FindKey("remove-model-p1-discovered")
	addProvider := tester.FindKey("btn-add-provider")
	addModel := tester.FindKey("add-model-btn-p1")
	if provider == nil || row == nil || remove == nil || addProvider == nil || addModel == nil {
		t.Fatalf("model layout nodes missing: provider=%v row=%v remove=%v addProvider=%v addModel=%v", provider, row, remove, addProvider, addModel)
	}
	pb := provider.Bounds()
	rb := row.Bounds()
	delB := remove.Bounds()
	apB := addProvider.Bounds()
	amB := addModel.Bounds()
	if int(pb.W) != 488 {
		t.Fatalf("provider card width = %.0f, want 488 (520 content width minus card padding)", pb.W)
	}
	if rb.X+rb.W > pb.X+pb.W+0.5 {
		t.Fatalf("model row overflows provider card: row.right=%.1f card.right=%.1f", rb.X+rb.W, pb.X+pb.W)
	}
	if delB.X+delB.W > pb.X+pb.W+0.5 {
		t.Fatalf("model delete button overflows provider card: button.right=%.1f card.right=%.1f", delB.X+delB.W, pb.X+pb.W)
	}
	if apB.Y+apB.H > pb.Y {
		t.Fatalf("add-provider action should stay in header above provider card: action.bottom=%.1f card.top=%.1f", apB.Y+apB.H, pb.Y)
	}
	if amB.X+amB.W > pb.X+pb.W+0.5 {
		t.Fatalf("add-model action overflows provider card: action.right=%.1f card.right=%.1f", amB.X+amB.W, pb.X+pb.W)
	}

	// Non-discovery providers do not expose the discovery control or status row.
	app.catState.applyViewOnUI(model.CatalogView{Revision: 8, Providers: []model.CatalogProvider{{
		Spec:     model.ProviderSpec{ID: "plain", Name: "Plain", APIType: "openai-compatible", Endpoint: "https://plain.example/v1", Enabled: true},
		KeyState: model.KeyNotRequired,
	}}})
	tester.Pump()
	if tester.FindKey("refresh-discovery-plain") != nil || tester.FindKey("discovery-status-plain") != nil {
		t.Fatal("discovery controls must not render without provider discovery config")
	}
}

// waitCatalogLoadedOnUI drains NewDesktopApp's initial catalog load before a
// test injects a view through applyViewOnUI. The real worker (viewWorker)
// posts the on-disk catalog and carries a load sequence, so a direct
// applyViewOnUI issued before that post lands is overwritten on the next
// pump (empty providers collapse the accordion); under GOMAXPROCS=1 that
// overwrite is deterministic. appliedSeq is a UI-thread field and the pump
// runs on the UI thread, so reading it here is race-free.
func waitCatalogLoadedOnUI(t *testing.T, tester *kui.Tester, app *DesktopApp) {
	t.Helper()
	pumpTesterUntil(t, tester, "initial catalog load applied", func() bool {
		return app.catState.appliedSeq == app.catState.loadSeq.Load()
	})
}

func TestSettingsModelAccordionAndMissingKeyRadioDisabled(t *testing.T) {
	prov := &uiScriptProvider{}
	r, dataDir := newUITestRuntime(t, prov, nil)
	var app *DesktopApp
	tester := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		app = NewDesktopApp(r, eng, AppOptions{DataDir: dataDir})
		app.SettingsTabSig.Set("model")
		app.BuildRootView()
	}, 1180, 780)
	waitCatalogLoadedOnUI(t, tester, app)

	view := model.CatalogView{
		Revision:     1,
		DefaultModel: model.ModelRef{Provider: "deepseek", Model: "ds-chat"},
		Providers: []model.CatalogProvider{
			{
				Spec:     model.ProviderSpec{ID: "ollama", Name: "Ollama", APIType: "openai-compatible", Endpoint: "http://localhost:11434/v1", Enabled: true},
				KeyState: model.KeyNotRequired,
			},
			{
				Spec:     model.ProviderSpec{ID: "deepseek", Name: "DeepSeek", APIType: "openai-compatible", Endpoint: "https://api.deepseek.com", EnvVar: "DEEPSEEK_API_KEY", Enabled: true},
				KeyState: model.KeyMissing,
				Models:   []model.ModelSpec{{Name: "DeepSeek Chat", ModelID: "ds-chat", ContextWindow: 128000, MaxOutput: 8192}},
			},
		},
	}
	app.catState.applyViewOnUI(view)
	app.SettingsOpenSig.Set(true)
	tester.Pump()

	// Default: ONLY first provider expanded; zero-model provider auto-opens add form.
	if got := app.catState.ExpandedProviderSig.Peek(); got != "ollama" {
		t.Fatalf("default expanded provider = %q, want ollama", got)
	}
	if tester.FindKey("input-new-model-id") == nil {
		t.Fatal("add-model form should be open by default for expanded zero-model provider")
	}
	if !tester.HasText("还没有添加 Ollama 模型") {
		t.Fatalf("zero-model empty copy missing: %v", tester.Texts())
	}
	if tester.FindKey("model-radio-deepseek-ds-chat") != nil {
		t.Fatal("deepseek model row should be hidden while collapsed")
	}

	// Click deepseek header -> accordion expands deepseek and collapses ollama.
	if !tester.ClickKey("provider-toggle-deepseek") {
		t.Fatal("provider-toggle-deepseek not clickable")
	}
	tester.Pump()
	if got := app.catState.ExpandedProviderSig.Peek(); got != "deepseek" {
		t.Fatalf("after accordion click expanded = %q, want deepseek", got)
	}
	radio := tester.FindKey("model-radio-deepseek-ds-chat")
	if radio == nil {
		t.Fatal("deepseek model radio missing when expanded")
	}
	noKey := tester.FindKey("pg-settings-model-nokey")
	toggle := tester.FindKey("provider-toggle-deepseek")
	if noKey == nil || toggle == nil {
		t.Fatalf("missing key chip or provider toggle: chip=%v toggle=%v", noKey, toggle)
	}
	if tester.FindKey("input-provider-key-deepseek") != nil || tester.FindKey("btn-save-provider-key-deepseek") != nil {
		t.Fatal("provider card must not expose inline API key editing; key updates belong to edit-provider modal")
	}
	if tester.FindKey("edit-provider-deepseek") == nil {
		t.Fatal("edit-provider action missing")
	}
	if !tester.ClickKey("edit-provider-deepseek") {
		t.Fatal("edit-provider action not clickable")
	}
	tester.Pump()
	tester.Pump()
	tester.Pump()
	if app.catState.EditTargetSig.Peek() != "deepseek" || app.catState.AddPresetSig.Peek() != -1 || !app.catState.AddOpenSig.Peek() {
		t.Fatalf("edit modal state: target=%q preset=%d open=%v", app.catState.EditTargetSig.Peek(), app.catState.AddPresetSig.Peek(), app.catState.AddOpenSig.Peek())
	}
	if tester.FindKey("input-edit-provider-key") == nil {
		t.Fatalf("edit-provider modal should expose API key input; addKey=%v dropdown=%v name=%v texts=%v",
			tester.FindKey("input-add-provider-key") != nil, tester.FindKey("btn-preset-dropdown") != nil, tester.FindKey("input-edit-provider-key") != nil, tester.Texts())
	}
	if !tester.HasText("更新 API 密钥；留空保持不变，输入新密钥将覆盖已保存密钥。") {
		t.Fatalf("edit-provider modal key hint missing: %v", tester.Texts())
	}
	if !tester.HasText("当前未保存 API 密钥；填入后保存即可生效。") {
		t.Fatalf("edit-provider modal key state copy missing: %v", tester.Texts())
	}
	if tester.HasText("接口类型") || tester.HasText("Endpoint") || tester.HasText("凭据标识") {
		t.Fatalf("built-in edit modal must hide technical fields; texts=%v", tester.Texts())
	}
	// Close edit modal again so the remaining assertions exercise the card.
	if !tester.ClickKey("btn-cancel-provider-add") {
		t.Fatal("edit-provider cancel not clickable")
	}
	tester.Pump()
	if noKey.Bounds().Y < toggle.Bounds().Y+toggle.Bounds().H {
		t.Fatalf("missing-key chip should sit in provider description row below header: chip.y=%.1f header.bottom=%.1f", noKey.Bounds().Y, toggle.Bounds().Y+toggle.Bounds().H)
	}
	// Clicking a missing-key radio must NOT change the default model.
	tester.ClickKey("model-radio-deepseek-ds-chat")
	tester.Pump()
	if app.catState.ViewSig.Peek().DefaultModel != view.DefaultModel {
		t.Fatalf("missing-key radio changed default model to %+v", app.catState.ViewSig.Peek().DefaultModel)
	}

	// Collapse again by clicking same header.
	tester.ClickKey("provider-toggle-deepseek")
	tester.Pump()
	if got := app.catState.ExpandedProviderSig.Peek(); got != "" {
		t.Fatalf("second header click should collapse, got %q", got)
	}
}

type modelSaveRecorder struct {
	model.Catalog
	mu      sync.Mutex
	view    model.CatalogView
	saved   []model.ModelSpec
	saveErr error
}

func (m *modelSaveRecorder) Protocols() []model.ProtocolInfo { return nil }
func (m *modelSaveRecorder) Presets() []model.ProviderPreset { return nil }
func (m *modelSaveRecorder) View(ctx context.Context) (model.CatalogView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.view, nil
}
func (m *modelSaveRecorder) SaveModel(ctx context.Context, providerID string, spec model.ModelSpec, rev model.CatalogRevision) (model.CatalogRevision, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saved = append(m.saved, spec)
	for i := range m.view.Providers {
		if m.view.Providers[i].Spec.ID == providerID {
			m.view.Providers[i].Models = append(m.view.Providers[i].Models, spec)
		}
	}
	m.view.Revision++
	return m.view.Revision, m.saveErr
}

func TestSubmitAddModelUsesContextAndOutputInputs(t *testing.T) {
	rec := &modelSaveRecorder{view: model.CatalogView{Revision: 3}}
	fp := &fakePoster{}
	cs := NewCatalogState(rec, NewUIDelivery(fp.post, "test"))
	p := model.CatalogProvider{Spec: model.ProviderSpec{ID: "p1", Name: "P1"}}
	cs.applyViewOnUI(model.CatalogView{Revision: 3, Providers: []model.CatalogProvider{p}})

	// Form auto-open semantics for zero-model provider + explicit collapse sentinel.
	a := &DesktopApp{}
	if !a.isAddFormOpen(cs, p) {
		t.Fatal("zero-model provider form should default open")
	}
	cs.ActiveFormForSig.Set(closedFormSentinelFor("p1"))
	if a.isAddFormOpen(cs, p) {
		t.Fatal("explicit collapse of zero-model form must keep it closed")
	}
	cs.ActiveFormForSig.Set("p1")

	// Invalid context rejected locally without SaveModel.
	cs.NewModelIDSig.Set("m-x")
	cs.NewModelContextSig.Set("not-a-number")
	cs.NewModelOutputSig.Set("4096")
	cs.SubmitAddModel("p1")
	if cs.FormErrSig.Peek() == "" {
		t.Fatal("invalid context should set FormErrSig")
	}
	rec.mu.Lock()
	n0 := len(rec.saved)
	rec.mu.Unlock()
	if n0 != 0 {
		t.Fatal("SaveModel must not run on invalid context")
	}

	cs.NewModelContextSig.Set("64000")
	cs.NewModelOutputSig.Set("4096")
	cs.SubmitAddModel("p1")
	runDeliveryUntil(t, fp, "model saved with custom context/output", func() bool {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return len(rec.saved) == 1 && cs.NewModelIDSig.Peek() == ""
	})
	rec.mu.Lock()
	got := rec.saved[0]
	rec.mu.Unlock()
	if got.ContextWindow != 64000 || got.MaxOutput != 4096 || got.ModelID != "m-x" {
		t.Fatalf("saved spec = %+v, want ctx 64000 out 4096 model m-x", got)
	}
}
