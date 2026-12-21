package agent

import "time"

// Limits 与 axiom AgentLimits 对齐：轮次/工具/时长/字节为硬边界，
// token 为软预算（75%/90% 注入提醒，不硬停）。
type Limits struct {
	MaxTurns                 int
	MaxToolCalls             int
	MaxDuration              time.Duration
	MaxMessageBytes          int
	MaxInlineToolResultBytes int
	// MaxTotalTokens 为单 run 计费 token 软预算；0 = 不限制。
	MaxTotalTokens int64
}

// DefaultLimits 取 axiom DEFAULT_AGENT_LIMITS 数值。
func DefaultLimits() Limits {
	return Limits{
		MaxTurns:                 48,
		MaxToolCalls:             144,
		MaxDuration:              15 * time.Minute,
		MaxMessageBytes:          1 << 20,
		MaxInlineToolResultBytes: 256 << 10,
		MaxTotalTokens:           2_000_000,
	}
}

// BudgetThreshold 是预算提醒点。
type BudgetThreshold struct {
	Percent  int // 75 / 90
	Billable int64
}

// ComputeBudgetThresholds 对齐 axiom computeBudgetThresholds：按计费口径
// （output + 非缓存 input）的 75%/90% 生成提醒阈值；预算未设置时返回空。
func ComputeBudgetThresholds(max int64) []BudgetThreshold {
	if max <= 0 {
		return nil
	}
	return []BudgetThreshold{
		{Percent: 75, Billable: max * 3 / 4},
		{Percent: 90, Billable: max * 9 / 10},
	}
}
