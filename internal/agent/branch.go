package agent

import (
	"errors"
	"fmt"
)

// 本文件对齐 axiom session/branch.ts：分支边界语义。
// 规则：历史前缀到某条消息为止；assistant 含工具调用本身不可作为边界，
// 必须带上其完整工具结果组（N 调用后紧跟 N 条结果且 ID 全匹配）。

// ErrSplitToolGroup 是边界拆散工具组错误。
var ErrSplitToolGroup = errors.New("agent: branch boundary splits tool call/result group")

// messageIndex 定位消息下标。
func messageIndex(msgs []Message, id string) (int, bool) {
	for i := range msgs {
		if msgs[i].ID == id {
			return i, true
		}
	}
	return -1, false
}

// BranchHistoryPrefix 返回到 throughMessageID（含）为止的前缀。
// 边界不得落在不完整工具组上。
func BranchHistoryPrefix(msgs []Message, throughMessageID string) ([]Message, error) {
	idx, ok := messageIndex(msgs, throughMessageID)
	if !ok {
		return nil, fmt.Errorf("agent: branch boundary %s not found", throughMessageID)
	}
	if err := assertCompleteToolGroup(msgs, idx); err != nil {
		return nil, err
	}
	return msgs[:idx+1], nil
}

// CanBranchThrough 判断能否以该消息为界分支。
func CanBranchThrough(msgs []Message, id string) bool {
	_, err := BranchHistoryPrefix(msgs, id)
	return err == nil
}

// assertCompleteToolGroup 校验边界处工具组完整（语义对齐 axiom：
// 前缀以边界消息**含**结尾）：
// - assistant 含工具调用：其结果不在前缀内 → 必然拆组，拒绝；
// - tool 结果：所属组（assistant + N 条结果）必须在前缀内收齐。
func assertCompleteToolGroup(msgs []Message, boundary int) error {
	b := msgs[boundary]
	switch b.Role {
	case RoleAssistant:
		if len(b.ToolCalls()) > 0 {
			return fmt.Errorf("%w: assistant %s has %d unanswered tool calls",
				ErrSplitToolGroup, b.ID, len(b.ToolCalls()))
		}
		return nil
	case RoleTool:
		start := boundary
		for start > 0 && msgs[start-1].Role == RoleTool {
			start--
		}
		if start == 0 || msgs[start-1].Role != RoleAssistant {
			return nil
		}
		want := map[string]bool{}
		for _, c := range msgs[start-1].ToolCalls() {
			want[c.ID] = true
		}
		for _, m := range msgs[start : boundary+1] {
			delete(want, m.ToolCallID)
		}
		if len(want) > 0 {
			return fmt.Errorf("%w: group of assistant %s missing %d tool results",
				ErrSplitToolGroup, msgs[start-1].ID, len(want))
		}
		return nil
	default:
		return nil
	}
}

// BranchableMessage 计算每条消息的分支可用性与重试边界
// （对齐 axiom getBranchMessageActions：assistant 无调用 → 可分支；
// tool 结果组完整 → 可分支；assistant 的重试边界 = 前一条可分支消息）。
type MessageActions struct {
	Branchable      bool
	RetryBoundaryID string
}

// BranchMessageActions 逐条计算。
func BranchMessageActions(msgs []Message) []MessageActions {
	out := make([]MessageActions, len(msgs))
	prevBranchable := false
	for i := range msgs {
		m := msgs[i]
		var a MessageActions
		switch m.Role {
		case RoleAssistant:
			a.Branchable = len(m.ToolCalls()) == 0
			// 重试边界：assistant 之前的最近可分支消息。
			if a.Branchable {
				a.RetryBoundaryID = m.ID
			} else if prevBranchable {
				a.RetryBoundaryID = nearestBranchable(msgs, i)
			}
		case RoleTool:
			a.Branchable = assertCompleteToolGroup(msgs, i) == nil
			if a.Branchable {
				a.RetryBoundaryID = m.ID
			}
		default:
			a.Branchable = true
			a.RetryBoundaryID = m.ID
		}
		out[i] = a
		prevBranchable = i > 0 && out[i-1].Branchable
	}
	return out
}

// nearestBranchable 找 idx 之前最近的可分支消息 ID。
func nearestBranchable(msgs []Message, idx int) string {
	acts := BranchMessageActions(msgs[:idx+1])
	for i := idx - 1; i >= 0; i-- {
		if acts[i].Branchable {
			return msgs[i].ID
		}
	}
	return ""
}

// RetryBoundaryFor 给定 assistant 消息 ID，返回重试应回退到的边界
// （前缀到该边界为止，随后以相同提示重新运行）。
func RetryBoundaryFor(msgs []Message, assistantID string) (string, error) {
	idx, ok := messageIndex(msgs, assistantID)
	if !ok {
		return "", fmt.Errorf("agent: retry target %s not found", assistantID)
	}
	if msgs[idx].Role != RoleAssistant {
		return "", fmt.Errorf("agent: retry target must be assistant")
	}
	if idx == 0 {
		return "", nil // 整段重试：清空前缀由调用方决定
	}
	boundary := nearestBranchable(msgs, idx)
	if boundary == "" {
		return "", nil
	}
	if !CanBranchThrough(msgs, boundary) {
		return "", ErrSplitToolGroup
	}
	return boundary, nil
}
