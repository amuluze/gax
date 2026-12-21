package agent

import (
	"errors"
	"fmt"
	"strings"
)

// 本文件对齐 axiom core/deferredTools.ts：注册表校验与 discover-gated
// 活动工具集解析（默认全量；成功工具结果可追加激活）。

// ValidateRegistry 校验工具注册表：名字非空且唯一；幂等策略与
// idempotencyKey 必须成对出现。
func ValidateRegistry(specs []ToolSpec) error {
	seen := map[string]bool{}
	for _, s := range specs {
		if strings.TrimSpace(s.Name) == "" {
			return errors.New("agent: tool name must not be empty")
		}
		if seen[s.Name] {
			return fmt.Errorf("agent: duplicate tool name %s", s.Name)
		}
		seen[s.Name] = true
		if s.RecoveryPolicy == "idempotent" && s.IdempotencyKey == "" {
			return fmt.Errorf("agent: idempotent tool %s requires idempotencyKey", s.Name)
		}
		if s.RecoveryPolicy != "idempotent" && s.IdempotencyKey != "" {
			return fmt.Errorf("agent: tool %s may set idempotencyKey only when idempotent", s.Name)
		}
	}
	return nil
}

// AddedToolsFromMessage 提取成功工具结果追加激活的工具名。
func AddedToolsFromMessage(m Message) []string {
	if m.Role != RoleTool || m.IsError() {
		return nil
	}
	return m.AddedToolNames
}

// ResolveActiveToolNames 解析活动工具名集：initial 为空 = 全量；
// 追加只能激活已注册工具，重复名报错（fail-closed）。
func ResolveActiveToolNames(registry []ToolSpec, msgs []Message, initial []string) ([]string, error) {
	if err := ValidateRegistry(registry); err != nil {
		return nil, err
	}
	reg := map[string]bool{}
	for _, s := range registry {
		reg[s.Name] = true
	}
	active := map[string]bool{}
	if len(initial) == 0 {
		for _, s := range registry {
			active[s.Name] = true
		}
	} else {
		for _, n := range initial {
			if !reg[n] {
				return nil, fmt.Errorf("agent: unknown tool %s", n)
			}
			active[n] = true
		}
	}
	for _, m := range msgs {
		for _, n := range AddedToolsFromMessage(m) {
			if !reg[n] {
				continue // 未注册名直接忽略（对齐 axiom filter registered）
			}
			active[n] = true
		}
	}
	out := make([]string, 0, len(active))
	for _, s := range registry {
		if active[s.Name] {
			out = append(out, s.Name)
		}
	}
	return out, nil
}
