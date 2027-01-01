package ui

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

type fakeCatalog struct {
	model.Catalog
	mu             sync.Mutex
	view           model.CatalogView
	impacts        []model.CatalogImpact
	impactCalls    int
	removedTok     []model.ImpactToken
	conflictOnce   bool
	testGate       <-chan struct{}
	testCalls      int
	saveCalls      int
	presets        []model.ProviderPreset
	savedProviders []model.ProviderSpec
	savedKeys      []string
	savedModels    []model.ModelSpec
	discoveryCalls int
	discoveryGate  <-chan struct{}
	discoveryErr   error
	discoveryView  *model.CatalogView
}

func (f *fakeCatalog) View(ctx context.Context) (model.CatalogView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.view, nil
}
func (f *fakeCatalog) Reload(ctx context.Context) (model.CatalogView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.view, nil
}
func (f *fakeCatalog) Protocols() []model.ProtocolInfo {
	return []model.ProtocolInfo{{APIType: "openai-compatible", DisplayName: "OpenAI 兼容"}, {APIType: "anthropic", DisplayName: "Anthropic"}}
}
func (f *fakeCatalog) Presets() []model.ProviderPreset { return f.presets }
func (f *fakeCatalog) SaveProvider(ctx context.Context, spec model.ProviderSpec, expected model.CatalogRevision) (model.CatalogRevision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saveCalls++
	f.savedProviders = append(f.savedProviders, spec)
	f.view.Revision++
	f.view.Providers = append(f.view.Providers, model.CatalogProvider{Spec: model.ProviderSpec{
		ID: spec.ID, Name: spec.Name, APIType: spec.APIType, Endpoint: spec.Endpoint, EnvVar: spec.EnvVar,
		Discovery: spec.Discovery, Enabled: true,
	}})
	return f.view.Revision, nil
}
func (f *fakeCatalog) SaveProviderKey(ctx context.Context, providerID, apiKey string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.savedKeys = append(f.savedKeys, apiKey)
	for i := range f.view.Providers {
		if f.view.Providers[i].Spec.ID == providerID {
			f.view.Providers[i].KeyState = model.KeySet
		}
	}
	return nil
}
func (f *fakeCatalog) SaveModel(ctx context.Context, providerID string, spec model.ModelSpec, expected model.CatalogRevision) (model.CatalogRevision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.savedModels = append(f.savedModels, spec)
	f.view.Revision++
	for i := range f.view.Providers {
		if f.view.Providers[i].Spec.ID == providerID {
			f.view.Providers[i].Models = append(f.view.Providers[i].Models, spec)
		}
	}
	return f.view.Revision, nil
}
func (f *fakeCatalog) Impact(ctx context.Context, ref model.ModelRef) (model.CatalogImpact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	idx := f.impactCalls
	f.impactCalls++
	if idx < len(f.impacts) {
		return f.impacts[idx], nil
	}
	return model.CatalogImpact{Token: "tok-last", Revision: f.view.Revision}, nil
}
func (f *fakeCatalog) RemoveProvider(ctx context.Context, id string, tok model.ImpactToken) (model.CatalogRevision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conflictOnce {
		f.conflictOnce = false
		return 0, model.ErrCatalogConflict
	}
	f.removedTok = append(f.removedTok, tok)
	f.view.Revision++
	return f.view.Revision, nil
}
func (f *fakeCatalog) RemoveModel(ctx context.Context, ref model.ModelRef, tok model.ImpactToken) (model.CatalogRevision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedTok = append(f.removedTok, tok)
	return f.view.Revision, nil
}
func (f *fakeCatalog) RefreshDiscovery(ctx context.Context, pid string) (model.CatalogView, error) {
	f.mu.Lock()
	f.discoveryCalls++
	g := f.discoveryGate
	view := f.view
	if f.discoveryView != nil {
		view = *f.discoveryView
	}
	err := f.discoveryErr
	f.mu.Unlock()
	if g != nil {
		<-g
	}
	return view, err
}
func (f *fakeCatalog) ProbeCapabilities(ctx context.Context, _, _ string) (model.ModelCapabilities, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return model.ModelCapabilities{}, nil
}

func (f *fakeCatalog) TestConnection(ctx context.Context, pid, mid string) (model.ConnectionTestResult, error) {
	f.mu.Lock()
	f.testCalls++
	g := f.testGate
	f.mu.Unlock()
	if g != nil {
		<-g
	}
	return model.ConnectionTestResult{OK: true, ProviderID: pid, ModelID: "m1"}, nil
}

func runDeliveryUntil(t *testing.T, fp *fakePoster, desc string, cond func() bool) {
	t.Helper()
	pumpUntil(t, fp, desc, cond)
}

func TestAddingPresetProviderTwiceUsesUniqueSuffixedID(t *testing.T) {
	preset := model.ProviderPreset{
		PresetID: "anthropic", DisplayName: "Anthropic", SuggestedID: "anthropic",
		APIType: "anthropic", DefaultEndpoint: "https://api.anthropic.com/v1/messages",
		EnvVar: "ANTHROPIC_API_KEY", LockedAPIType: true,
	}
	fc := &fakeCatalog{
		view: model.CatalogView{
			Revision:  1,
			Providers: []model.CatalogProvider{{Spec: model.ProviderSpec{ID: "anthropic", Name: "Anthropic", APIType: "anthropic"}}},
		},
		presets: []model.ProviderPreset{preset},
	}
	fp := &fakePoster{}
	cs := NewCatalogState(fc, NewUIDelivery(fp.post, "catalog"))
	cs.applyViewOnUI(fc.view)

	cs.OpenAddProvider(0)
	cs.AddKeySig.Set("sk-test")
	cs.SubmitProviderForm()
	runDeliveryUntil(t, fp, "first preset provider saved", func() bool {
		return len(cs.ViewSig.Peek().Providers) == 2
	})
	fc.mu.Lock()
	firstID := fc.savedProviders[0].ID
	fc.mu.Unlock()
	if firstID != "anthropic-2" {
		t.Fatalf("first preset add ID = %q, want anthropic-2", firstID)
	}

	cs.OpenAddProvider(0)
	cs.AddKeySig.Set("sk-test")
	cs.SubmitProviderForm()
	runDeliveryUntil(t, fp, "second preset provider saved", func() bool {
		return len(cs.ViewSig.Peek().Providers) == 3
	})
	fc.mu.Lock()
	secondID := fc.savedProviders[1].ID
	fc.mu.Unlock()
	if secondID != "anthropic-3" {
		t.Fatalf("second preset add ID = %q, want anthropic-3", secondID)
	}

	// Editing an existing provider must still keep its exact ID; a blank API
	// key in edit mode keeps the stored key unchanged.
	cs.OpenEditProvider(model.ProviderSpec{ID: "anthropic", Name: "Anthropic", APIType: "anthropic", Endpoint: "https://api.anthropic.com/v1/messages", EnvVar: "ANTHROPIC_API_KEY"})
	cs.NameSig.Set("Anthropic Edited")
	cs.SubmitProviderForm()
	runDeliveryUntil(t, fp, "edited provider saved", func() bool {
		return len(cs.ViewSig.Peek().Providers) == 4
	})
	fc.mu.Lock()
	editedID := fc.savedProviders[2].ID
	keyWrites := len(fc.savedKeys)
	fc.mu.Unlock()
	if editedID != "anthropic" {
		t.Fatalf("edited provider ID = %q, want anthropic", editedID)
	}
	if keyWrites != 2 {
		t.Fatalf("blank edit key must not call SaveProviderKey: writes=%d, want 2 (from adds only)", keyWrites)
	}
}

func TestRefreshDiscoveryUpdatesStateAndPreventsReentry(t *testing.T) {
	p := model.CatalogProvider{
		Spec:      model.ProviderSpec{ID: "p1", Name: "P1", APIType: "openai-compatible", Discovery: "openai-models-list"},
		KeyState:  model.KeyNotRequired,
		Discovery: &model.DiscoveryStatus{Type: "openai-models-list"},
	}
	gate := make(chan struct{})
	fc := &fakeCatalog{
		view:          model.CatalogView{Revision: 1, Providers: []model.CatalogProvider{p}},
		discoveryGate: gate,
		discoveryView: &model.CatalogView{Revision: 2, Providers: []model.CatalogProvider{p}},
	}
	fp := &fakePoster{}
	cs := NewCatalogState(fc, NewUIDelivery(fp.post, "catalog"))
	cs.applyViewOnUI(fc.view)
	if got := cs.DiscoveryStatusLabel(p); got != "" {
		t.Fatalf("initial discovery label = %q, want silent", got)
	}
	cached := p
	cached.Discovery = &model.DiscoveryStatus{Type: "openai-models-list", Cached: true}
	if got := cs.DiscoveryStatusLabel(cached); got != "" {
		t.Fatalf("fresh cached discovery label = %q, want silent", got)
	}
	stale := cached
	stale.Discovery = &model.DiscoveryStatus{Type: "openai-models-list", Cached: true, Stale: true}
	if got := cs.DiscoveryStatusLabel(stale); got != "模型列表已过期" {
		t.Fatalf("stale discovery label = %q", got)
	}

	cs.flashTTL = 150 * time.Millisecond
	cs.RefreshDiscovery("p1")
	runDeliveryUntil(t, fp, "discovery worker starts", func() bool { return cs.RefreshingDiscovery("p1") })
	if got := cs.DiscoveryStatusLabel(p); got != "正在刷新模型列表…" {
		t.Fatalf("refreshing label = %q", got)
	}
	cs.RefreshDiscovery("p1") // second call while in flight must be ignored.
	close(gate)
	runDeliveryUntil(t, fp, "discovery result applied", func() bool {
		return !cs.RefreshingDiscovery("p1") && cs.ViewSig.Peek().Revision == 2 && cs.FlashFor("p1").Text == "模型列表已刷新"
	})
	if cs.NoticeSig.Peek() != "" {
		t.Fatalf("refresh success should not leave a persistent page notice, got %q", cs.NoticeSig.Peek())
	}
	runDeliveryUntil(t, fp, "refresh success flash auto-dismissed", func() bool {
		return cs.FlashFor("p1").Text == ""
	})
	fc.mu.Lock()
	calls := fc.discoveryCalls
	fc.mu.Unlock()
	if calls != 1 {
		t.Fatalf("discovery calls = %d, want 1", calls)
	}
	if got := cs.DiscoveryStatusLabel(p); got != "" {
		t.Fatalf("label after cached=false view = %q, want silent", got)
	}
}

func TestCatalogStateUsesImpactTokenNotRevisionAndReconfirmsOnConflictK20S12(t *testing.T) {
	fc := &fakeCatalog{
		view: model.CatalogView{Revision: 7},
		impacts: []model.CatalogImpact{
			{Token: "impact-tok-1", Revision: 7, SessionCount: 2, DefaultAffected: true},
			{Token: "impact-tok-2", Revision: 9, SessionCount: 2, DefaultAffected: true}, // same count, different token
		},
		conflictOnce: true,
	}
	fp := &fakePoster{}
	d := NewUIDelivery(fp.post, "catalog")
	cs := NewCatalogState(fc, d)

	cs.RequestRemoveProvider("deepseek")
	runDeliveryUntil(t, fp, "impact token 1 loaded into modal", func() bool { return cs.ImpactSig.Peek() != nil })
	pi := cs.ImpactSig.Peek()
	if pi.Impact.Token != "impact-tok-1" || pi.Title == "" {
		t.Fatalf("unexpected PendingImpact: %+v", pi)
	}

	// First confirm hits ErrCatalogConflict -> must re-query Impact and re-open confirm even though count == 2 unchanged.
	cs.ConfirmRemove()
	runDeliveryUntil(t, fp, "conflict re-queries Impact token 2 and reopens modal", func() bool { return cs.ImpactSig.Peek() != nil })
	pi2 := cs.ImpactSig.Peek()
	if pi2.Impact.Token != "impact-tok-2" {
		t.Fatalf("after conflict expected new token impact-tok-2, got %+v (len(removed)=%d)", pi2, len(fc.removedTok))
	}
	if fc.impactCalls != 2 {
		t.Fatalf("Impact must be re-queried after conflict: calls=%d", fc.impactCalls)
	}
	if len(fc.removedTok) != 0 {
		t.Fatal("RemoveProvider must not succeed with stale token on conflict")
	}

	// Second confirm succeeds and submits Impact.Token, NOT expectedRevision.
	cs.ConfirmRemove()
	runDeliveryUntil(t, fp, "second confirm removes with token 2", func() bool {
		fc.mu.Lock()
		defer fc.mu.Unlock()
		return len(fc.removedTok) == 1
	})
	fc.mu.Lock()
	gotTok := fc.removedTok[0]
	fc.mu.Unlock()
	if gotTok != model.ImpactToken("impact-tok-2") {
		t.Fatalf("RemoveProvider token = %q, want impact-tok-2 (not revision 9)", gotTok)
	}
}

func TestCatalogStateTestConnectionNonReentrantAndLabels(t *testing.T) {
	gate := make(chan struct{})
	fc := &fakeCatalog{view: model.CatalogView{Revision: 1}, testGate: gate}
	fp := &fakePoster{}
	cs := NewCatalogState(fc, NewUIDelivery(fp.post, "catalog"))

	cs.flashTTL = 150 * time.Millisecond
	cs.TestConnection("p1", "")
	cs.TestConnection("p1", "") // second call while running must be ignored
	if got := cs.TestConnectionLabel("p1"); got != "正在测试连接…" {
		t.Fatalf("label during in-flight = %q, want 正在测试连接…", got)
	}
	close(gate)
	runDeliveryUntil(t, fp, "test connection finished", func() bool {
		_, done := cs.TestResultSig.Peek()["p1"]
		return done && !cs.TestingSig.Peek()["p1"] && cs.TestConnectionLabel("p1") == "" && cs.FlashFor("p1").Text == "连接正常"
	})
	if fc.testCalls != 1 {
		t.Fatalf("concurrent TestConnection should run once, ran %d times", fc.testCalls)
	}
	if cs.NoticeSig.Peek() != "" {
		t.Fatalf("connection success should stay card-local, got notice %q", cs.NoticeSig.Peek())
	}
	runDeliveryUntil(t, fp, "connection success flash auto-dismissed", func() bool {
		return cs.FlashFor("p1").Text == ""
	})
}

func TestLabelsAndSafeContinueStates(t *testing.T) {
	if got := ContextPercentText(session.ContextUsage{}); got != "—" {
		t.Fatalf("unknown context percent = %q, want —", got)
	}
	if got := ContextPercentText(session.ContextUsage{Known: true, Estimated: true, InputTokens: 8000, WindowTokens: 100000}); got != "8% · 估算" {
		t.Fatalf("estimated context = %q", got)
	}
	for st, want := range map[string]string{"ok": "完成", "denied": "未获许可", "canceled": "已取消", "skipped": "已跳过", "unknown": "执行结果待核实", "running": "运行中"} {
		l, _ := ToolStatusInfo(st)
		if l != want {
			t.Fatalf("ToolStatusInfo(%s) = %q want %q", st, l, want)
		}
	}
	base := session.Snapshot{State: session.StateIdle, TargetConfirmed: true, LastRun: &session.RunResult{Outcome: session.RunFailed, Reason: "run_budget"}}
	if ok, _ := SafeContinue(base, 0); !ok {
		t.Fatal("run_budget in safe idle state should allow explicit continue")
	}
	base.LastRun.Reason = "context_overflow"
	if ok, why := SafeContinue(base, 0); ok || why != "compact_first" {
		t.Fatalf("context_overflow should require compact first, got ok=%v why=%s", ok, why)
	}
	base.LastRun.Reason = "provider_error"
	if ok, _ := SafeContinue(base, 1); ok {
		t.Fatal("unknown tool results must block continue until verified")
	}
}

func TestAddBuiltinProviderRequiresOnlyAPIKeyAndSeedsModels(t *testing.T) {
	preset := model.ProviderPreset{
		PresetID: "minimax", DisplayName: "MiniMax", SuggestedID: "minimax",
		APIType: "openai-compatible", DefaultEndpoint: "https://api.minimax.io/v1",
		EnvVar: "MINIMAX_API_KEY", Discovery: "openai-models-list", LockedAPIType: true,
		Models: []model.ModelSpec{{ModelID: "MiniMax-M4", Name: "MiniMax-M4", ContextWindow: 1000000, MaxOutput: 262144}},
	}
	fc := &fakeCatalog{
		view:    model.CatalogView{Revision: 1},
		presets: []model.ProviderPreset{preset},
	}
	fp := &fakePoster{}
	cs := NewCatalogState(fc, NewUIDelivery(fp.post, "catalog"))
	cs.applyViewOnUI(fc.view)

	// Header entry (-1) opens on the first built-in provider; submitting without
	// the key is rejected locally.
	cs.OpenAddProvider(-1)
	cs.SubmitProviderForm()
	if cs.FormErrSig.Peek() != "请填入 API 密钥" {
		t.Fatalf("empty key form error = %q", cs.FormErrSig.Peek())
	}
	fc.mu.Lock()
	if fc.saveCalls != 0 {
		fc.mu.Unlock()
		t.Fatal("missing key must not write provider")
	}
	fc.mu.Unlock()

	// Supplying only the key fills all built-in metadata, seeds models and
	// triggers discovery automatically.
	cs.AddKeySig.Set("  sk-minimax-secret  ")
	cs.SubmitProviderForm()
	runDeliveryUntil(t, fp, "builtin provider saved with key", func() bool {
		fc.mu.Lock()
		defer fc.mu.Unlock()
		return len(fc.savedKeys) == 1
	})
	fc.mu.Lock()
	if len(fc.savedProviders) != 1 || fc.savedProviders[0].Name != "MiniMax" ||
		fc.savedProviders[0].Endpoint != "https://api.minimax.io/v1" ||
		fc.savedProviders[0].APIType != "openai-compatible" ||
		fc.savedProviders[0].EnvVar != "MINIMAX_API_KEY" ||
		fc.savedProviders[0].Discovery != "openai-models-list" {
		fc.mu.Unlock()
		t.Fatalf("saved provider = %+v", fc.savedProviders)
	}
	if fc.savedKeys[0] != "sk-minimax-secret" {
		fc.mu.Unlock()
		t.Fatalf("saved key = %q", fc.savedKeys[0])
	}
	if len(fc.savedModels) != 1 || fc.savedModels[0].ModelID != "MiniMax-M4" {
		fc.mu.Unlock()
		t.Fatalf("seeded models = %+v", fc.savedModels)
	}
	pid := fc.savedProviders[0].ID
	fc.mu.Unlock()
	runDeliveryUntil(t, fp, "auto discovery triggered", func() bool {
		fc.mu.Lock()
		defer fc.mu.Unlock()
		return fc.discoveryCalls == 1
	})
	if pid != "minimax" {
		t.Fatalf("provider id = %q", pid)
	}
	if cs.AddOpenSig.Peek() {
		t.Fatal("add-provider dialog should close after success")
	}
	if cs.AddKeySig.Peek() != "" {
		t.Fatal("API key input signal must be cleared after save")
	}
}

func TestEditProviderModalUpdatesKeyAndRefreshesDiscovery(t *testing.T) {
	p := model.CatalogProvider{
		Spec:     model.ProviderSpec{ID: "p1", Name: "P1", APIType: "openai-compatible", Endpoint: "https://api.example.com/v1", EnvVar: "P1_API_KEY", Discovery: "openai-models-list", Enabled: true},
		KeyState: model.KeyMissing,
	}
	fc := &fakeCatalog{view: model.CatalogView{Revision: 1, Providers: []model.CatalogProvider{p}}}
	fp := &fakePoster{}
	cs := NewCatalogState(fc, NewUIDelivery(fp.post, "catalog"))
	cs.applyViewOnUI(fc.view)

	cs.OpenEditProvider(p.Spec)
	if cs.AddKeySig.Peek() != "" {
		t.Fatalf("edit modal must start with blank key input, got %q", cs.AddKeySig.Peek())
	}
	cs.AddKeySig.Set("sk-edit-new")
	cs.SubmitProviderForm()
	runDeliveryUntil(t, fp, "edit modal key saved", func() bool {
		fc.mu.Lock()
		defer fc.mu.Unlock()
		return len(fc.savedKeys) == 1
	})
	runDeliveryUntil(t, fp, "discovery triggered after edit key save", func() bool {
		fc.mu.Lock()
		defer fc.mu.Unlock()
		return fc.discoveryCalls == 1
	})
	fc.mu.Lock()
	key := fc.savedKeys[0]
	saved := fc.savedProviders
	fc.mu.Unlock()
	if key != "sk-edit-new" || len(saved) != 1 || saved[0].ID != "p1" {
		t.Fatalf("edit key save = key=%q providers=%+v", key, saved)
	}
	if cs.AddOpenSig.Peek() || cs.AddKeySig.Peek() != "" {
		t.Fatalf("edit modal state after save: open=%v key=%q", cs.AddOpenSig.Peek(), cs.AddKeySig.Peek())
	}
	if cs.NoticeSig.Peek() == "" {
		t.Fatal("saving edit key should leave a notice")
	}
	for _, pv := range cs.ViewSig.Peek().Providers {
		if pv.Spec.ID == "p1" && pv.KeyState != model.KeySet {
			t.Fatalf("key state after edit save = %+v", cs.ViewSig.Peek().Providers)
		}
	}

	// Control characters in the key are rejected before any write.
	before := len(fc.savedKeys)
	cs.OpenEditProvider(p.Spec)
	cs.AddKeySig.Set("bad\nkey")
	cs.SubmitProviderForm()
	if cs.FormErrSig.Peek() != "API 密钥不能包含控制字符" {
		t.Fatalf("bad key form error = %q", cs.FormErrSig.Peek())
	}
	fc.mu.Lock()
	after := len(fc.savedKeys)
	fc.mu.Unlock()
	if after != before {
		t.Fatal("invalid edit key must not write")
	}
}
