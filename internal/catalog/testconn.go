package catalog

import (
	"context"
	"errors"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

const connectionTestTimeout = 15 * time.Second

func (c *Catalog) TestConnection(ctx context.Context, providerID, modelID string) (model.ConnectionTestResult, error) {
	res := model.ConnectionTestResult{ProviderID: providerID, ModelID: modelID}
	if c.cfg.IsClosed != nil && c.cfg.IsClosed() {
		return res, model.ErrCatalogClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}

	c.mu.RLock()
	le := c.loadErr
	var spec *storedProvider
	for _, p := range c.providers {
		if p.ID == providerID {
			cp := p
			cp.Models = effectiveModels(p, c.cache)
			spec = &cp
			break
		}
	}
	c.mu.RUnlock()

	if le != nil {
		res.Reason = "models.yml 配置损坏"
		return res, model.ErrCatalogCorrupt
	}
	if spec == nil {
		return res, model.ErrCatalogNotFound
	}

	var chosen model.ModelSpec
	found := false
	if modelID != "" {
		for _, m := range spec.Models {
			if m.ModelID == modelID {
				chosen, found = m, true
				break
			}
		}
	} else if len(spec.Models) > 0 {
		chosen, found = spec.Models[0], true
	}
	if !found {
		res.Reason = "没有可测试的模型"
		return res, nil
	}
	res.ModelID = chosen.ModelID

	if !spec.Enabled {
		res.Reason = "服务商已停用"
		return res, nil
	}
	if keyStateFor(*spec) == model.KeyMissing {
		res.Reason = "缺密钥：环境变量 " + spec.EnvVar + " 未设置"
		return res, nil
	}

	binding, _, ok := c.ResolveBinding(providerID, chosen.ModelID)
	if !ok || binding.Provider == nil {
		res.Reason = "模型绑定与目录目标不匹配"
		return res, nil
	}

	if c.cfg.ModelSlots != nil {
		select {
		case c.cfg.ModelSlots <- struct{}{}:
			defer func() { <-c.cfg.ModelSlots }()
		case <-ctx.Done():
			res.Reason = "已取消"
			return res, nil
		}
	}

	tctx, cancel := context.WithTimeout(ctx, connectionTestTimeout)
	defer cancel()
	deadline, _ := tctx.Deadline()
	maxOut := chosen.MaxOutput
	if maxOut <= 0 || maxOut > 16 {
		maxOut = 16
	}
	req := model.Request{
		Model:       chosen.ModelID,
		MaxOutput:   maxOut,
		MaxAttempts: 1,
		Attempt:     1,
		Deadline:    deadline,
		Thinking:    model.ThinkingConfig{Level: "off"},
		ToolChoice:  model.ToolChoice{Mode: "none"},
		History: []message.Message{{
			Role:  "user",
			Parts: []message.Part{message.Text("ping")},
		}},
	}

	start := time.Now()
	final, err := binding.Provider.Generate(tctx, req, nil)
	latency := time.Since(start)
	res.Latency = latency
	res.InvokedProvider = true

	attempts := final.Attempts
	var pe *model.Error
	if errors.As(err, &pe) {
		attempts = pe.Attempts
	}
	if spec.APIType == "demo" {
		attempts = 0
	}
	res.Attempts = attempts

	if ctx.Err() != nil {
		res.OK = false
		res.Reason = "已取消"
		return res, nil
	}
	if err == nil && final.Stop == model.StopEnd {
		res.OK = true
		res.Reason = ""
		return res, nil
	}
	res.OK = false
	if errors.As(err, &pe) {
		switch pe.Category {
		case model.ErrorAuth:
			res.Reason = "认证失败"
		case model.ErrorRateLimited:
			res.Reason = "请求过于频繁"
		case model.ErrorQuota:
			res.Reason = "额度不足"
		case model.ErrorModelUnavailable:
			res.Reason = "模型不可用"
		case model.ErrorContextOverflow:
			res.Reason = "上下文超限"
		case model.ErrorUnsupported:
			res.Reason = "不支持该请求"
		case model.ErrorConnection:
			res.Reason = "连接失败"
		default:
			res.Reason = "请求失败"
		}
	} else {
		res.Reason = "连接失败"
	}
	return res, nil
}
