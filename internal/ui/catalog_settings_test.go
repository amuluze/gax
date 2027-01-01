package ui

import (
	"context"
	"sync"
	"testing"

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
		ID: spec.ID, Name: spec.Name, APIType: spec.APIType, Endpoint: spec.Endpoint, EnvVar: spec.EnvVar, Enabled: true,
	}})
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

	// Editing an existing provider must still keep its exact ID.
	cs.OpenEditProvider(model.ProviderSpec{ID: "anthropic", Name: "Anthropic", APIType: "anthropic", Endpoint: "https://api.anthropic.com/v1/messages", EnvVar: "ANTHROPIC_API_KEY"})
	cs.NameSig.Set("Anthropic Edited")
	cs.SubmitProviderForm()
	runDeliveryUntil(t, fp, "edited provider saved", func() bool {
		return len(cs.ViewSig.Peek().Providers) == 4
	})
	fc.mu.Lock()
	editedID := fc.savedProviders[2].ID
	fc.mu.Unlock()
	if editedID != "anthropic" {
		t.Fatalf("edited provider ID = %q, want anthropic", editedID)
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
	if got := cs.DiscoveryStatusLabel(p); got != "模型发现未刷新" {
		t.Fatalf("initial discovery label = %q", got)
	}
	cached := p
	cached.Discovery = &model.DiscoveryStatus{Type: "openai-models-list", Cached: true}
	if got := cs.DiscoveryStatusLabel(cached); got != "模型发现已缓存" {
		t.Fatalf("cached discovery label = %q", got)
	}
	stale := cached
	stale.Discovery = &model.DiscoveryStatus{Type: "openai-models-list", Cached: true, Stale: true}
	if got := cs.DiscoveryStatusLabel(stale); got != "模型发现缓存已过期" {
		t.Fatalf("stale discovery label = %q", got)
	}

	cs.RefreshDiscovery("p1")
	runDeliveryUntil(t, fp, "discovery worker starts", func() bool { return cs.RefreshingDiscovery("p1") })
	if got := cs.DiscoveryStatusLabel(p); got != "正在发现模型…" {
		t.Fatalf("refreshing label = %q", got)
	}
	cs.RefreshDiscovery("p1") // second call while in flight must be ignored.
	close(gate)
	runDeliveryUntil(t, fp, "discovery result applied", func() bool {
		return !cs.RefreshingDiscovery("p1") && cs.ViewSig.Peek().Revision == 2 && cs.NoticeSig.Peek() == "已刷新模型发现"
	})
	fc.mu.Lock()
	calls := fc.discoveryCalls
	fc.mu.Unlock()
	if calls != 1 {
		t.Fatalf("discovery calls = %d, want 1", calls)
	}
	if got := cs.DiscoveryStatusLabel(p); got != "模型发现未刷新" {
		t.Fatalf("label after cached=false view = %q", got)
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

	cs.TestConnection("p1", "")
	cs.TestConnection("p1", "") // second call while running must be ignored
	if got := cs.TestConnectionLabel("p1"); got != "正在测试…" {
		t.Fatalf("label during in-flight = %q, want 正在测试…", got)
	}
	close(gate)
	runDeliveryUntil(t, fp, "test connection finished", func() bool { return cs.TestConnectionLabel("p1") == "连接正常" })
	if fc.testCalls != 1 {
		t.Fatalf("concurrent TestConnection should run once, ran %d times", fc.testCalls)
	}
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
