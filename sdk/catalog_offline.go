package sdk

import (
	"context"
	"sync"

	catalogpkg "github.com/amu/gax/internal/catalog"
	"github.com/amu/gax/internal/providers"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

// offlineCatalog is a pure in-memory model.Catalog for OfflineDemo runtimes:
// it never touches files, environment credentials or network endpoints.
type offlineCatalog struct {
	mu     sync.Mutex
	closed func() bool
}

func newOfflineCatalog(closed func() bool) model.Catalog {
	return &offlineCatalog{closed: closed}
}

func (c *offlineCatalog) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.closed != nil && c.closed() {
		return model.ErrCatalogClosed
	}
	return nil
}

func (c *offlineCatalog) View(ctx context.Context) (model.CatalogView, error) {
	if err := c.check(ctx); err != nil {
		return model.CatalogView{}, err
	}
	return model.CatalogView{
		Revision: 1, DefaultModel: model.ModelRef{Provider: "demo", Model: "offline"},
		Providers: []model.CatalogProvider{{
			Spec:     model.ProviderSpec{ID: "demo", Name: "Demo", APIType: "demo", Enabled: true},
			KeyState: model.KeyNotRequired,
			Models:   []model.ModelSpec{{TargetID: "demo/offline", ModelID: "offline", Name: "Offline", ContextWindow: 1_000_000, MaxOutput: 262144}},
		}},
	}, nil
}

func (c *offlineCatalog) Reload(ctx context.Context) (model.CatalogView, error) {
	return c.View(ctx)
}

func (c *offlineCatalog) Protocols() []model.ProtocolInfo {
	return []model.ProtocolInfo{
		{APIType: "anthropic", DisplayName: "Anthropic"},
		{APIType: "openai-compatible", DisplayName: "OpenAI 兼容"},
		{APIType: "openai-responses", DisplayName: "OpenAI Responses"},
		{APIType: "gemini", DisplayName: "Gemini"},
		{APIType: "demo", DisplayName: "Demo"},
	}
}

func (c *offlineCatalog) Presets() []model.ProviderPreset {
	return catalogpkg.DefaultPresets()
}

func (c *offlineCatalog) SaveProvider(ctx context.Context, _ model.ProviderSpec, _ model.CatalogRevision) (model.CatalogRevision, error) {
	return 0, c.rejectWrite(ctx)
}
func (c *offlineCatalog) SaveProviderKey(ctx context.Context, _, _ string) error {
	return c.rejectWrite(ctx)
}
func (c *offlineCatalog) SetProviderEnabled(ctx context.Context, _ string, _ bool, _ model.CatalogRevision) (model.CatalogRevision, error) {
	return 0, c.rejectWrite(ctx)
}
func (c *offlineCatalog) RemoveProvider(ctx context.Context, _ string, _ model.ImpactToken) (model.CatalogRevision, error) {
	return 0, c.rejectWrite(ctx)
}
func (c *offlineCatalog) SaveModel(ctx context.Context, _ string, _ model.ModelSpec, _ model.CatalogRevision) (model.CatalogRevision, error) {
	return 0, c.rejectWrite(ctx)
}
func (c *offlineCatalog) RemoveModel(ctx context.Context, _ model.ModelRef, _ model.ImpactToken) (model.CatalogRevision, error) {
	return 0, c.rejectWrite(ctx)
}
func (c *offlineCatalog) SetDefaultModel(ctx context.Context, _ model.ModelRef, _ model.CatalogRevision) (model.CatalogRevision, error) {
	return 0, c.rejectWrite(ctx)
}
func (c *offlineCatalog) Impact(ctx context.Context, _ model.ModelRef) (model.CatalogImpact, error) {
	if err := c.rejectWrite(ctx); err != nil {
		return model.CatalogImpact{}, err
	}
	return model.CatalogImpact{}, model.ErrCatalogInvalid
}

func (c *offlineCatalog) rejectWrite(ctx context.Context) error {
	if err := c.check(ctx); err != nil {
		return err
	}
	return model.ErrCatalogInvalid
}

func (c *offlineCatalog) RefreshDiscovery(ctx context.Context, _ string) (model.CatalogView, error) {
	if err := c.check(ctx); err != nil {
		return model.CatalogView{}, err
	}
	v, _ := c.View(ctx)
	return v, model.ErrDiscoveryUnavailable
}

func (c *offlineCatalog) ProbeCapabilities(ctx context.Context, _, _ string) (model.ModelCapabilities, error) {
	if err := c.check(ctx); err != nil {
		return model.ModelCapabilities{}, err
	}
	return model.ModelCapabilities{}, model.ErrDiscoveryUnavailable
}

func (c *offlineCatalog) TestConnection(ctx context.Context, providerID, modelID string) (model.ConnectionTestResult, error) {
	if err := c.check(ctx); err != nil {
		return model.ConnectionTestResult{}, err
	}
	res := model.ConnectionTestResult{ProviderID: providerID, ModelID: modelID}
	if providerID != "demo" {
		return res, model.ErrCatalogNotFound
	}
	if modelID == "" {
		modelID = "offline"
	}
	res.ModelID = modelID
	demo := providers.Demo{}
	final, err := demo.Generate(ctx, model.Request{
		Model: modelID, MaxOutput: 16, MaxAttempts: 1, Attempt: 1,
		Thinking:   model.ThinkingConfig{Level: "off"},
		ToolChoice: model.ToolChoice{Mode: "none"},
		History:    []message.Message{{Role: "user", Parts: []message.Part{message.Text("ping")}}},
	}, nil)
	res.InvokedProvider = true
	res.Attempts = 0
	if err == nil && final.Stop == model.StopEnd {
		res.OK = true
		return res, nil
	}
	res.Reason = "连接失败"
	return res, nil
}

// catalogLockedMeta serializes Meta.SaveMeta writes with catalog writes and Impact
// checks under the shared <models.yml>.lock file lock.
type catalogLockedMeta struct {
	journal.MetaStore
	lock func(ctx context.Context, fn func() error) error
}

func (m *catalogLockedMeta) SaveMeta(ctx context.Context, expected uint64, value journal.Meta) (uint64, error) {
	var rev uint64
	err := m.lock(ctx, func() error {
		r, err := m.MetaStore.SaveMeta(ctx, expected, value)
		rev = r
		return err
	})
	if err != nil {
		return 0, err
	}
	return rev, nil
}
