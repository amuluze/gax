package provider

import (
	"context"
	"errors"

	"github.com/amu/gax/internal/agent"
)

// Round 是 demo transport 脚本里的一轮事件序列。
type Round = []agent.StreamEvent

// DemoTransport 按脚本逐轮重放事件；脚本耗尽后每轮返回错误收口。
// 用于开发冒烟（`gax -demo`）与单测，与 axiom 的确定性 Demo Transport 同位。
type DemoTransport struct {
	// Rounds 是逐轮事件脚本；nil 则用默认问候脚本。
	Rounds []Round
	// ProviderName / ModelName 回填 start 事件。
	ProviderName string
	ModelName    string

	i int
}

// DefaultDemoScript 返回一轮文本问候 + stop。
func DefaultDemoScript() []Round {
	return []Round{{
		{Type: agent.EvStart, ResponseID: "demo-1", ResponseModel: "gax-demo"},
		{Type: agent.EvTextDelta, ContentIndex: 0, Delta: "你好，我是 gax 的 demo 模型。\n"},
		{Type: agent.EvTextDelta, ContentIndex: 0, Delta: "当前为确定性脚本回放，不访问网络。"},
		{Type: agent.EvDone, StopReason: agent.StopStop,
			Usage: &agent.TokenUsage{InputTokens: 8, OutputTokens: 21}},
	}}
}

// Stream 实现 agent.Transport。
func (d *DemoTransport) Stream(ctx context.Context, _ agent.ModelRequest) (<-chan agent.StreamEvent, error) {
	ch := make(chan agent.StreamEvent)
	var round Round
	if d.i >= len(d.Rounds) {
		round = Round{{Type: agent.EvError, Message: "demo script exhausted"}}
	} else {
		round = d.Rounds[d.i]
		d.i++
	}
	go func() {
		defer close(ch)
		for _, e := range round {
			select {
			case ch <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}

// 编译期断言。
var _ agent.Transport = (*DemoTransport)(nil)

// ErrNoAPIKey 是缺 key 的统一错误（fail-closed，不回退 demo）。
var ErrNoAPIKey = errors.New("provider: missing API key (set -api-key-env variable)")

func requireKey(key string) error {
	if key == "" {
		return ErrNoAPIKey
	}
	return nil
}

// modelOrDefault 兜底模型名。
func modelOrDefault(model, def string) string {
	if model == "" {
		return def
	}
	return model
}
