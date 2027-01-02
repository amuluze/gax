package ui

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amu/gax/sdk/model"
	kui "github.com/amuluze/kite/ui"
)

// PendingImpact holds an in-flight removal confirmation with its Impact Token.
type PendingImpact struct {
	IsProvider bool
	ProviderID string
	ModelID    string
	Title      string
	Detail     string
	Impact     model.CatalogImpact
}

// CatalogState drives the settings model pages from model.Catalog.
// All Signals are written only on the UI thread.
// CatalogFlash is a transient success reminder shown inline on one provider
// card (for example "模型列表已刷新" or "连接正常") and auto-dismissed.
type CatalogFlash struct {
	Text string
	Kind string // "discovery" | "connection"
}

type CatalogState struct {
	cat model.Catalog
	d   *UIDelivery

	ViewSig             *kui.Signal[model.CatalogView]
	ErrorSig            *kui.Signal[string]
	NoticeSig           *kui.Signal[string]
	FlashSig            *kui.Signal[map[string]CatalogFlash]
	TestingSig          *kui.Signal[map[string]bool]
	DiscoverySig        *kui.Signal[map[string]bool]
	TestResultSig       *kui.Signal[map[string]model.ConnectionTestResult]
	ImpactSig           *kui.Signal[*PendingImpact]
	AddOpenSig          *kui.Signal[bool]
	EditTargetSig       *kui.Signal[string]
	AddPresetSig        *kui.Signal[int]
	ProtoSig            *kui.Signal[string]
	NameSig             *kui.Signal[string]
	EndpointSig         *kui.Signal[string]
	EnvSig              *kui.Signal[string]
	FormErrSig          *kui.Signal[string]
	AddKeySig           *kui.Signal[string] // API key typed in add/edit provider modal
	NewModelIDSig       *kui.Signal[string]
	NewModelContextSig  *kui.Signal[string]
	NewModelOutputSig   *kui.Signal[string]
	ActiveFormForSig    *kui.Signal[string] // providerID whose Add-Model form is open
	ExpandedProviderSig *kui.Signal[string] // accordion: at most one provider expanded ("" = all collapsed)

	Protocols []model.ProtocolInfo
	Presets   []model.ProviderPreset

	mu     sync.Mutex // guards worker-facing last revision cache only
	cached model.CatalogView

	loadSeq    atomic.Uint64 // monotonic load request sequence (issued on UI thread)
	appliedSeq uint64        // highest sequence applied on UI thread

	flashSeq map[string]uint64 // per-provider timer generation; UI thread only
	flashTTL time.Duration     // default 3s when zero
}

func NewCatalogState(cat model.Catalog, d *UIDelivery) *CatalogState {
	return &CatalogState{
		cat:                 cat,
		d:                   d,
		ViewSig:             newSignal(model.CatalogView{}),
		ErrorSig:            newSignal(""),
		NoticeSig:           newSignal(""),
		FlashSig:            newSignal(map[string]CatalogFlash{}),
		TestingSig:          newSignal(map[string]bool{}),
		DiscoverySig:        newSignal(map[string]bool{}),
		TestResultSig:       newSignal(map[string]model.ConnectionTestResult{}),
		ImpactSig:           newSignal[*PendingImpact](nil),
		AddOpenSig:          newSignal(false),
		EditTargetSig:       newSignal(""),
		AddPresetSig:        newSignal(0),
		ProtoSig:            newSignal(""),
		NameSig:             newSignal(""),
		EndpointSig:         newSignal(""),
		EnvSig:              newSignal(""),
		FormErrSig:          newSignal(""),
		AddKeySig:           newSignal(""),
		NewModelIDSig:       newSignal(""),
		NewModelContextSig:  newSignal("200000"),
		NewModelOutputSig:   newSignal("8192"),
		ActiveFormForSig:    newSignal(""),
		ExpandedProviderSig: newSignal(""),
		Protocols:           cat.Protocols(),
		Presets:             cat.Presets(),
		flashSeq:            make(map[string]uint64),
	}
}

const defaultCatalogFlashTTL = 3 * time.Second

func (c *CatalogState) flashOnUI(providerID, kind, text string) {
	if providerID == "" || text == "" {
		return
	}
	if c.flashSeq == nil {
		c.flashSeq = make(map[string]uint64)
	}
	c.flashSeq[providerID]++
	seq := c.flashSeq[providerID]
	next := make(map[string]CatalogFlash, len(c.FlashSig.Peek())+1)
	for k, v := range c.FlashSig.Peek() {
		next[k] = v
	}
	next[providerID] = CatalogFlash{Text: text, Kind: kind}
	c.FlashSig.Set(next)
	ttl := c.flashTTL
	if ttl <= 0 {
		ttl = defaultCatalogFlashTTL
	}
	time.AfterFunc(ttl, func() { c.expireFlash(providerID, seq) })
}

// expireFlash runs on the timer goroutine and only re-posts to the UI thread,
// where the flash is cleared unless a newer one has replaced it. Keeping the
// UI closure out of the time.AfterFunc literal is what kite vet (KV103) reads
// as "posted, not written from the timer goroutine".
func (c *CatalogState) expireFlash(providerID string, seq uint64) {
	c.postUI(func() {
		if c.flashSeq[providerID] != seq {
			return
		}
		delete(c.flashSeq, providerID)
		cur := c.FlashSig.Peek()
		if _, ok := cur[providerID]; !ok {
			return
		}
		without := make(map[string]CatalogFlash, len(cur)-1)
		for k, v := range cur {
			if k != providerID {
				without[k] = v
			}
		}
		c.FlashSig.Set(without)
	})
}

func (c *CatalogState) clearFlashOnUI(providerID string) {
	if providerID == "" {
		return
	}
	if c.flashSeq == nil {
		c.flashSeq = make(map[string]uint64)
	}
	c.flashSeq[providerID]++
	cur := c.FlashSig.Peek()
	if _, ok := cur[providerID]; !ok {
		return
	}
	without := make(map[string]CatalogFlash, len(cur)-1)
	for k, v := range cur {
		if k != providerID {
			without[k] = v
		}
	}
	c.FlashSig.Set(without)
}

// FlashFor returns the active transient success reminder for a provider.
func (c *CatalogState) FlashFor(providerID string) CatalogFlash {
	return c.FlashSig.Get()[providerID]
}

func (c *CatalogState) postUI(fn func()) { _ = c.d.Post(fn) }

// LoadOnUI fetches initial View (worker).
func (c *CatalogState) LoadOnUI() { go c.viewWorker(false, c.loadSeq.Add(1)) }

// ReloadOnUI runs Catalog.Reload (重试 entry on pg-settings-model-error).
func (c *CatalogState) ReloadOnUI() { go c.viewWorker(true, c.loadSeq.Add(1)) }

func (c *CatalogState) viewWorker(reload bool, seq uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var v model.CatalogView
	var err error
	if reload {
		v, err = c.cat.Reload(ctx)
	} else {
		v, err = c.cat.View(ctx)
	}
	c.postUI(func() {
		// Older in-flight loads must never overwrite a newer result (no stale view revert).
		if seq <= c.appliedSeq {
			return
		}
		c.appliedSeq = seq
		if err != nil {
			c.ErrorSig.Set("读取模型目录失败：" + safeErrText(err))
			return
		}
		c.applyViewOnUI(v)
	})
}

func (c *CatalogState) applyViewOnUI(v model.CatalogView) {
	c.mu.Lock()
	c.cached = v
	c.mu.Unlock()
	c.ViewSig.Set(v)
	exp := c.ExpandedProviderSig.Peek()
	expFound := false
	for _, p := range v.Providers {
		if p.Spec.ID == exp {
			expFound = true
			break
		}
	}
	if !expFound {
		next := ""
		if len(v.Providers) > 0 {
			next = v.Providers[0].Spec.ID
		}
		if next != "" {
			c.ExpandedProviderSig.Set(next)
		} else if exp != "" {
			c.ExpandedProviderSig.Set("")
		}
	}
	if v.LoadError != nil {
		// LoadError is surfaced via ViewSig; write operations remain disabled in UI.
		c.ErrorSig.Set("")
	} else {
		c.ErrorSig.Set("")
	}
}

func (c *CatalogState) revision() model.CatalogRevision {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cached.Revision
}

// OpenAddProvider initializes the add-provider form. presetIdx < 0 selects the
// first built-in provider so the simplified flow opens directly on a provider
// picker plus an API key field; "custom" is chosen explicitly from the preset
// list.
func (c *CatalogState) OpenAddProvider(presetIdx int) {
	c.EditTargetSig.Set("")
	c.FormErrSig.Set("")
	c.AddKeySig.Set("")
	if presetIdx < 0 {
		for i, p := range c.Presets {
			if p.PresetID != "custom" {
				presetIdx = i
				break
			}
		}
	}
	c.AddPresetSig.Set(presetIdx)
	proto := "openai-compatible"
	if len(c.Protocols) > 0 {
		proto = c.Protocols[0].APIType
	}
	name, ep, env := "", "", ""
	if presetIdx >= 0 && presetIdx < len(c.Presets) {
		p := c.Presets[presetIdx]
		proto, name, ep, env = p.APIType, p.DisplayName, p.DefaultEndpoint, p.EnvVar
	}
	c.ProtoSig.Set(proto)
	c.NameSig.Set(name)
	c.EndpointSig.Set(ep)
	c.EnvSig.Set(env)
	c.AddOpenSig.Set(true)
}

// OpenEditProvider opens form for existing provider (ID/APIType immutable on save).
func (c *CatalogState) OpenEditProvider(p model.ProviderSpec) {
	c.EditTargetSig.Set(p.ID)
	c.AddPresetSig.Set(-1)
	c.FormErrSig.Set("")
	c.AddKeySig.Set("")
	c.ProtoSig.Set(p.APIType)
	c.NameSig.Set(p.Name)
	c.EndpointSig.Set(p.Endpoint)
	c.EnvSig.Set(p.EnvVar)
	c.AddOpenSig.Set(true)
}

// ApplyPresetToForm updates prefill fields when user picks a preset in the form.
func (c *CatalogState) ApplyPresetToForm(presetIdx int) {
	c.AddPresetSig.Set(presetIdx)
	c.AddKeySig.Set("")
	c.FormErrSig.Set("")
	if presetIdx >= 0 && presetIdx < len(c.Presets) {
		p := c.Presets[presetIdx]
		c.ProtoSig.Set(p.APIType)
		c.NameSig.Set(p.DisplayName)
		c.EndpointSig.Set(p.DefaultEndpoint)
		c.EnvSig.Set(p.EnvVar)
	}
}

// SubmitProviderForm validates locally and saves via Catalog (worker). Built-in
// presets ignore the editable name/type/endpoint/env fields and seed their
// built-in discovery and models; only the API key is taken from the user.
func (c *CatalogState) SubmitProviderForm() {
	editID := c.EditTargetSig.Peek()
	presetIdx := c.AddPresetSig.Peek()
	builtin := editID == "" && presetIdx >= 0 && presetIdx < len(c.Presets) && c.Presets[presetIdx].PresetID != "custom"
	rev := c.revision()
	if builtin {
		p := c.Presets[presetIdx]
		key := strings.TrimSpace(c.AddKeySig.Peek())
		if p.EnvVar != "" && key == "" {
			c.FormErrSig.Set("请填入 API 密钥")
			return
		}
		if key != "" && invalidKeyText(key) {
			c.FormErrSig.Set("API 密钥不能包含控制字符")
			return
		}
		spec := model.ProviderSpec{
			Name: p.DisplayName, APIType: p.APIType, Endpoint: p.DefaultEndpoint,
			EnvVar: p.EnvVar, Discovery: p.Discovery,
		}
		spec.ID = uniqueProviderID(c.ViewSig.Peek(), p.SuggestedID)
		c.FormErrSig.Set("")
		go c.saveProviderWorker(spec, key, p.Models, true, rev)
		return
	}
	name := strings.TrimSpace(c.NameSig.Peek())
	apiType := c.ProtoSig.Peek()
	ep := strings.TrimSpace(c.EndpointSig.Peek())
	env := strings.TrimSpace(c.EnvSig.Peek())
	if name == "" {
		c.FormErrSig.Set("名称不能为空")
		return
	}
	if apiType != "demo" && (strings.HasPrefix(ep, "http://") == false && strings.HasPrefix(ep, "https://") == false) {
		c.FormErrSig.Set("Endpoint 需为 http:// 或 https:// 地址")
		return
	}
	if env != "" && !validEnvName(env) {
		c.FormErrSig.Set("凭据标识需为合法变量名")
		return
	}
	key := ""
	if editID != "" && apiType != "demo" && env != "" {
		key = strings.TrimSpace(c.AddKeySig.Peek())
		if key != "" && invalidKeyText(key) {
			c.FormErrSig.Set("API 密钥不能包含控制字符")
			return
		}
	}
	spec := model.ProviderSpec{ID: editID, Name: name, APIType: apiType, Endpoint: ep, EnvVar: env}
	c.FormErrSig.Set("")
	go c.saveProviderWorker(spec, key, nil, false, rev)
}

func invalidKeyText(key string) bool {
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return len(key) > 8192
}

// uniqueProviderID returns base when unused, otherwise the first free
// base-2, base-3… suffix so adding a built-in preset twice never overwrites the
// existing provider through SaveProvider's update path.
func uniqueProviderID(view model.CatalogView, base string) string {
	if base == "" {
		return ""
	}
	used := make(map[string]bool, len(view.Providers))
	for _, p := range view.Providers {
		used[p.Spec.ID] = true
	}
	if !used[base] {
		return base
	}
	for n := 2; n < 1000; n++ {
		cand := base + "-" + strconv.Itoa(n)
		if !used[cand] {
			return cand
		}
	}
	return ""
}

func validEnvName(s string) bool {
	if s == "" {
		return true
	}
	for i, r := range s {
		if i == 0 {
			if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
				return false
			}
		} else if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func (c *CatalogState) saveProviderWorker(spec model.ProviderSpec, key string, seedModels []model.ModelSpec, newProvider bool, rev model.CatalogRevision) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	curRev, err := c.cat.SaveProvider(ctx, spec, rev)
	if err == nil && newProvider {
		for _, m := range seedModels {
			curRev, err = c.cat.SaveModel(ctx, spec.ID, m, curRev)
			if err != nil {
				break
			}
		}
	}
	keyErr := error(nil)
	if err == nil && key != "" {
		keyErr = c.cat.SaveProviderKey(ctx, spec.ID, key)
	}
	v, vErr := c.cat.View(ctx)
	c.postUI(func() {
		if vErr == nil {
			c.applyViewOnUI(v)
		}
		if err != nil {
			c.handleCatalogErrOnUI(err)
			return
		}
		c.AddOpenSig.Set(false)
		c.AddKeySig.Set("")
		c.ErrorSig.Set("")
		if keyErr != nil {
			if newProvider {
				c.NoticeSig.Set("已添加服务商")
			} else {
				c.NoticeSig.Set("已保存服务商")
			}
			c.handleCatalogErrOnUI(keyErr)
			return
		}
		c.NoticeSig.Set("已保存服务商")
		if key != "" || newProvider {
			for _, p := range v.Providers {
				if p.Spec.ID == spec.ID && p.Spec.Discovery != "" && p.KeyState != model.KeyMissing {
					c.RefreshDiscovery(spec.ID)
					break
				}
			}
		}
	})
}

func (c *CatalogState) ToggleProvider(providerID string, enabled bool) {
	rev := c.revision()
	go c.toggleProviderWorker(providerID, enabled, rev)
}

func (c *CatalogState) toggleProviderWorker(providerID string, enabled bool, rev model.CatalogRevision) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, err := c.cat.SetProviderEnabled(ctx, providerID, enabled, rev)
	v, _ := c.cat.View(ctx)
	c.postUI(func() {
		c.applyViewOnUI(v)
		if err != nil {
			c.handleCatalogErrOnUI(err)
		}
	})
}

func (c *CatalogState) SetDefaultModel(providerID, modelID string) {
	rev := c.revision()
	ref := model.ModelRef{Provider: providerID, Model: modelID}
	go c.setDefaultWorker(ref, rev)
}

func (c *CatalogState) setDefaultWorker(ref model.ModelRef, rev model.CatalogRevision) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, err := c.cat.SetDefaultModel(ctx, ref, rev)
	v, _ := c.cat.View(ctx)
	c.postUI(func() {
		c.applyViewOnUI(v)
		if err != nil {
			c.handleCatalogErrOnUI(err)
		}
	})
}

func closedFormSentinelFor(providerID string) string { return "-closed-" + providerID }

func (c *CatalogState) SubmitAddModel(providerID string) {
	mid := strings.TrimSpace(c.NewModelIDSig.Peek())
	if mid == "" {
		c.FormErrSig.Set("模型 ID 不能为空")
		return
	}
	ctxVal, ctxErr := strconv.Atoi(strings.TrimSpace(c.NewModelContextSig.Peek()))
	outVal, outErr := strconv.Atoi(strings.TrimSpace(c.NewModelOutputSig.Peek()))
	if ctxErr != nil || outErr != nil || ctxVal <= 0 || outVal <= 0 || ctxVal > 100000000 || outVal > ctxVal {
		c.FormErrSig.Set("上下文窗口与输出上限需为正整数，且输出上限不超过上下文窗口")
		return
	}
	spec := model.ModelSpec{ModelID: mid, Name: mid, ContextWindow: ctxVal, MaxOutput: outVal}
	c.FormErrSig.Set("")
	go c.saveModelWorker(providerID, spec, c.revision())
}

func (c *CatalogState) saveModelWorker(providerID string, spec model.ModelSpec, rev model.CatalogRevision) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, err := c.cat.SaveModel(ctx, providerID, spec, rev)
	v, _ := c.cat.View(ctx)
	c.postUI(func() {
		c.applyViewOnUI(v)
		if err != nil {
			c.handleCatalogErrOnUI(err)
			return
		}
		c.NewModelIDSig.Set("")
		c.NewModelContextSig.Set("200000")
		c.NewModelOutputSig.Set("8192")
		c.ActiveFormForSig.Set("")
		c.NoticeSig.Set("已添加模型")
	})
}

// RequestRemoveProvider queries Catalog.Impact in worker then opens 400 confirm dialog.
func (c *CatalogState) RequestRemoveProvider(providerID string) {
	go c.impactWorker(model.ModelRef{Provider: providerID}, true)
}

func (c *CatalogState) RequestRemoveModel(providerID, modelID string) {
	go c.impactWorker(model.ModelRef{Provider: providerID, Model: modelID}, false)
}

func (c *CatalogState) impactWorker(ref model.ModelRef, isProvider bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	imp, err := c.cat.Impact(ctx, ref)
	c.postUI(func() {
		if err != nil {
			c.handleCatalogErrOnUI(err)
			return
		}
		pi := &PendingImpact{
			IsProvider: isProvider,
			ProviderID: ref.Provider,
			ModelID:    ref.Model,
			Impact:     imp,
		}
		if isProvider {
			pi.Title = "移除服务商「" + ref.Provider + "」？"
			pi.Detail = buildImpactDetail(imp, true)
		} else {
			pi.Title = "移除模型「" + ref.Model + "」？"
			pi.Detail = buildImpactDetail(imp, false)
		}
		c.ImpactSig.Set(pi)
	})
}

func buildImpactDetail(imp model.CatalogImpact, isProvider bool) string {
	var b strings.Builder
	if isProvider {
		b.WriteString("仅从 gax 移除该服务商及其模型，不影响服务商账号。")
	} else {
		b.WriteString("仅从 gax 移除该模型，不影响服务商账号。")
	}
	if imp.SessionCount > 0 {
		b.WriteString(" ")
		b.WriteString(itoa(imp.SessionCount))
		b.WriteString(" 个会话正在使用该模型；移除后下一次请求前需选择可用模型。")
		if len(imp.SessionTitles) > 0 {
			titles := imp.SessionTitles
			if len(titles) > 3 {
				titles = titles[:3]
			}
			b.WriteString("（涉及：")
			b.WriteString(strings.Join(titles, "、"))
			b.WriteString("）")
		}
	}
	if imp.DefaultAffected {
		b.WriteString(" 无可用替代，默认模型将留空。")
	}
	return b.String()
}

// ConfirmRemove executes RemoveProvider / RemoveModel using Impact.Token (never expectedRevision).
// On ErrCatalogConflict: refresh View and re-query Impact, even when count is unchanged.
func (c *CatalogState) ConfirmRemove() {
	pi := c.ImpactSig.Peek()
	if pi == nil {
		return
	}
	tok := pi.Impact.Token
	ref := model.ModelRef{Provider: pi.ProviderID}
	if !pi.IsProvider {
		ref.Model = pi.ModelID
	}
	c.ImpactSig.Set(nil)
	go c.confirmRemoveWorker(ref, pi.IsProvider, tok)
}

func (c *CatalogState) confirmRemoveWorker(ref model.ModelRef, isProvider bool, tok model.ImpactToken) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var err error
	if isProvider {
		_, err = c.cat.RemoveProvider(ctx, ref.Provider, tok)
	} else {
		_, err = c.cat.RemoveModel(ctx, ref, tok)
	}
	v, _ := c.cat.View(ctx)
	if err != nil && errors.Is(err, model.ErrCatalogConflict) {
		// Conflict: refresh View and re-query Impact (token is not expectedRevision).
		imp, iErr := c.cat.Impact(ctx, ref)
		c.postUI(func() {
			c.applyViewOnUI(v)
			if iErr == nil {
				// Even if counts look identical, show fresh confirmation with new Token.
				pi := &PendingImpact{
					IsProvider: isProvider,
					ProviderID: ref.Provider,
					ModelID:    ref.Model,
					Impact:     imp,
					Title:      "目录已变化，请重新确认移除",
					Detail:     buildImpactDetail(imp, isProvider) + "（影响令牌已刷新，需重新确认）",
				}
				c.ImpactSig.Set(pi)
			}
			c.ErrorSig.Set("模型目录已被其他窗口修改，请核对新的影响后再确认。")
		})
		return
	}
	c.postUI(func() {
		c.applyViewOnUI(v)
		if err != nil {
			c.handleCatalogErrOnUI(err)
			return
		}
		c.ErrorSig.Set("")
		c.NoticeSig.Set("已移除")
	})
}

func (c *CatalogState) handleCatalogErrOnUI(err error) {
	switch {
	case errors.Is(err, model.ErrCatalogInvalid):
		msg := "校验失败：" + safeErrText(err)
		c.ErrorSig.Set(msg)
		c.FormErrSig.Set(msg)
	case errors.Is(err, model.ErrCredentialStoreUnavailable):
		msg := "本地加密数据库不可用，无法保存 API 密钥"
		c.ErrorSig.Set(msg)
		c.FormErrSig.Set(msg)
	case errors.Is(err, model.ErrCatalogConflict):
		c.ErrorSig.Set("目录版本已变化，已刷新列表，请重试")
		c.ReloadOnUI()
	case errors.Is(err, model.ErrCatalogCorrupt):
		c.ReloadOnUI()
		c.ErrorSig.Set("models.yml 无法解析，已拒绝读取：" + safeErrText(err))
	default:
		c.ErrorSig.Set(safeErrText(err))
	}
}

// RefreshDiscovery runs Catalog.RefreshDiscovery for one provider. Non-reentrant per provider.
func (c *CatalogState) RefreshDiscovery(providerID string) {
	cur := c.DiscoverySig.Peek()
	if cur[providerID] {
		return // 正在发现中，禁重入
	}
	c.clearFlashOnUI(providerID)
	next := map[string]bool{}
	for k, v := range cur {
		next[k] = v
	}
	next[providerID] = true
	c.DiscoverySig.Set(next)
	go c.refreshDiscoveryWorker(providerID)
}

func (c *CatalogState) refreshDiscoveryWorker(providerID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	v, err := c.cat.RefreshDiscovery(ctx, providerID)
	c.postUI(func() {
		next := map[string]bool{}
		for k, v := range c.DiscoverySig.Peek() {
			next[k] = v
		}
		delete(next, providerID)
		c.DiscoverySig.Set(next)
		if err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			// Keep the returned view; the catalog may have partially refreshed.
			if v.LoadError == nil && len(v.Providers) > 0 {
				c.applyViewOnUI(v)
			}
			c.ErrorSig.Set("模型发现未完成：" + safeErrText(err))
			return
		}
		if err != nil {
			c.applyViewOnUI(v)
			c.handleCatalogErrOnUI(err)
			return
		}
		c.applyViewOnUI(v)
		c.ErrorSig.Set("")
		c.flashOnUI(providerID, "discovery", "模型列表已刷新")
	})
}

func (c *CatalogState) RefreshingDiscovery(providerID string) bool {
	return c.DiscoverySig.Get()[providerID]
}

// DiscoveryStatusLabel renders only actionable discovery status. Fresh cached
// state is silent because the discovered model list is already visible.
func (c *CatalogState) DiscoveryStatusLabel(p model.CatalogProvider) string {
	if c.RefreshingDiscovery(p.Spec.ID) {
		return "正在刷新模型列表…"
	}
	if p.Discovery != nil && p.Discovery.Cached && p.Discovery.Stale {
		return "模型列表已过期"
	}
	return ""
}

// IsBuiltinProvider reports whether the provider ID belongs to a built-in
// preset (including suffixed duplicate additions such as minimax-2).
func (c *CatalogState) IsBuiltinProvider(spec model.ProviderSpec) bool {
	if spec.ID == "" {
		return false
	}
	for _, preset := range c.Presets {
		if preset.PresetID == "custom" || preset.SuggestedID == "" {
			continue
		}
		if spec.ID == preset.SuggestedID {
			return true
		}
		if suffix, ok := strings.CutPrefix(spec.ID, preset.SuggestedID+"-"); ok {
			if n, err := strconv.Atoi(suffix); err == nil && n >= 2 {
				return true
			}
		}
	}
	return false
}

// CurrentEditProvider returns the provider spec open in the edit modal,
// falling back to the form signals when the view lacks it.
func (c *CatalogState) CurrentEditProvider() model.ProviderSpec {
	id := c.EditTargetSig.Peek()
	for _, p := range c.ViewSig.Peek().Providers {
		if p.Spec.ID == id {
			return p.Spec
		}
	}
	return model.ProviderSpec{
		ID: id, Name: c.NameSig.Peek(), APIType: c.ProtoSig.Peek(),
		Endpoint: c.EndpointSig.Peek(), EnvVar: c.EnvSig.Peek(),
	}
}

// TestConnection runs Catalog.TestConnection (modelID "" tests first model). Non-reentrant per provider.
func (c *CatalogState) TestConnection(providerID, modelID string) {
	cur := c.TestingSig.Peek()
	if cur[providerID] {
		return // 正在测试中，禁重入
	}
	c.clearFlashOnUI(providerID)
	next := map[string]bool{}
	for k, v := range cur {
		next[k] = v
	}
	next[providerID] = true
	c.TestingSig.Set(next)
	go c.testConnWorker(providerID, modelID)
}

func (c *CatalogState) testConnWorker(providerID, modelID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := c.cat.TestConnection(ctx, providerID, modelID)
	if err != nil && res.Reason == "" {
		res.Reason = safeErrText(err)
	}
	c.postUI(func() {
		nextT := map[string]bool{}
		for k, v := range c.TestingSig.Peek() {
			nextT[k] = v
		}
		delete(nextT, providerID)
		c.TestingSig.Set(nextT)
		nextR := map[string]model.ConnectionTestResult{}
		for k, v := range c.TestResultSig.Peek() {
			nextR[k] = v
		}
		nextR[providerID] = res
		c.TestResultSig.Set(nextR)
		if res.OK {
			c.flashOnUI(providerID, "connection", "连接正常")
		}
	})
}

// TestConnectionLabel renders only actionable test status: in-flight or
// failure. A successful probe stays silent to keep the provider card clean.
func (c *CatalogState) TestConnectionLabel(providerID string) string {
	if c.TestingSig.Get()[providerID] {
		return "正在测试连接…"
	}
	r, ok := c.TestResultSig.Get()[providerID]
	if !ok || r.OK {
		return ""
	}
	if r.Reason == "" || r.Reason == "连接失败" {
		return "连接失败"
	}
	return "连接失败：" + r.Reason
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [16]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
