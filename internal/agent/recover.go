package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 本文件对齐 axiom 中断恢复：run 中断/超时时尾部可能残留
// assistant(tool calls) 无 tool results 的悬空状态。恢复语义：
// - idempotent 工具：以幂等键重放（键生成失败 → 降级 never）；
// - never 工具：不重放，写入失败结果说明中断前工作不可恢复；
// - 恢复后在历史尾部写 turn-aborted 标记（best-effort，无采样轮不写）。

// IdempotencyKeyer 允许工具按入参派生幂等键（1–512 字节）。
// 未实现时回退 ToolSpec.IdempotencyKey 静态键。
type IdempotencyKeyer interface {
	IdempotencyKey(args json.RawMessage) (string, error)
}

// NewTurnAbortedMessage 写入中断标记（对齐 interrupted_turn_history_marker）。
// reason ∈ user-abort | time-limit。无采样轮的调用方不写（调用方判断）。
func NewTurnAbortedMessage(reason string) Message {
	return Message{
		ID: NewID("msg"), Role: RoleUser, CreatedAt: time.Now(),
		Blocks: []Block{TextBlock{Text: fmt.Sprintf(
			"[系统] 上一轮在完成前被中断（%s）。若中断前的工作已部分完成，先核实现状再继续。",
			reasonLabel(reason))}},
	}
}

func reasonLabel(reason string) string {
	switch reason {
	case "time-limit":
		return "超时"
	case "user-abort":
		return "用户取消"
	default:
		return reason
	}
}

// PendingToolCall 是悬空的工具调用。
type PendingToolCall struct {
	Call ToolCall
	// AssistantID 是发起调用的助手消息 ID（恢复结果归属）。
	AssistantID string
}

// DetectPendingToolCalls 找历史尾部悬空工具调用：最后一条含调用的
// assistant 之后，缺失结果的调用 ID。
func DetectPendingToolCalls(msgs []Message) []PendingToolCall {
	// 找最后一条 assistant（含调用）。
	last := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == RoleAssistant && len(msgs[i].ToolCalls()) > 0 {
			last = i
			break
		}
	}
	if last < 0 {
		return nil
	}
	answered := map[string]bool{}
	for _, m := range msgs[last+1:] {
		if m.Role == RoleTool {
			answered[m.ToolCallID] = true
		}
	}
	var out []PendingToolCall
	for _, c := range msgs[last].ToolCalls() {
		if !answered[c.ID] {
			out = append(out, PendingToolCall{Call: c, AssistantID: msgs[last].ID})
		}
	}
	return out
}

// keyFor 解析工具幂等键：接口派生优先，回退静态键；失败降级 never。
func keyFor(t Tool, call ToolCall) (key string, idempotent bool) {
	spec := t.Spec()
	if spec.RecoveryPolicy != "idempotent" {
		return "", false
	}
	if k, ok := t.(IdempotencyKeyer); ok {
		raw, err := k.IdempotencyKey(call.Arguments)
		raw = strings.TrimSpace(raw)
		if err != nil || raw == "" || len(raw) > 512 {
			return "", false // 键生成失败 → 降级 never（对齐 axiom）
		}
		return raw, true
	}
	raw := strings.TrimSpace(spec.IdempotencyKey)
	if raw == "" || len(raw) > 512 {
		return "", false
	}
	return raw, true
}

// ErrRecoveryUnavailable 表示 pending 调用不可恢复（never 工具）。
var ErrRecoveryUnavailable = errors.New("agent: interrupted tool is not idempotent; cannot replay")

// RecoverPendingToolCalls 恢复悬空调用：返回应追加的消息序列
// （每调用一条结果；不可恢复的写失败结果文本）。gate 仅对可重放工具的
// 审批语义生效（恢复路径默认沿用原工具 RequiresApproval）。
func (r *Runner) RecoverPendingToolCalls(ctx context.Context, sessionID string, msgs []Message) []Message {
	pending := DetectPendingToolCalls(msgs)
	if len(pending) == 0 {
		return nil
	}
	var out []Message
	runID := NewID("run")
	for _, p := range pending {
		tool, ok := r.Tools.Lookup(p.Call.Name)
		if !ok {
			out = append(out, NewToolResultMessage(p.Call.Name, p.Call.ID,
				fmt.Sprintf("error: 中断恢复失败：工具 %q 已不存在", p.Call.Name)))
			continue
		}
		if _, idem := keyFor(tool, p.Call); !idem {
			out = append(out, NewToolResultMessage(p.Call.Name, p.Call.ID,
				fmt.Sprintf("error: %v（工具 %q 不支持幂等重放；请人工核实中断前状态）", ErrRecoveryUnavailable, p.Call.Name)))
			continue
		}
		// 幂等重放走正常执行路径（含审批与外置）。
		out = append(out, r.execTool(ctx, sessionID, runID, p.Call))
	}
	return out
}
