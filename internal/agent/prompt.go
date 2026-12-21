package agent

import (
	"fmt"
	"runtime"
	"sort"
	"strings"
)

// 本文件组装系统提示（对齐 axiom prompt 组装：身份/环境/工具摘要/行为规则
// 分节，输出确定性可复现）。

// PromptInput 是系统提示组装输入。
type PromptInput struct {
	Workspace string
	Platform  string // 空 = runtime.GOOS/GOARCH
	Mode      string // standard | full-access
	Sandbox   string // 例：macOS seatbelt (sandbox-exec)
	Tools     []ToolSpec
	Limits    Limits
}

// BuildSystemPrompt 生成系统提示。工具按名字排序，同输入同输出。
func BuildSystemPrompt(in PromptInput) string {
	platform := in.Platform
	if platform == "" {
		platform = runtime.GOOS + "/" + runtime.GOARCH
	}
	mode := in.Mode
	if mode == "" {
		mode = "standard"
	}
	var b strings.Builder
	b.WriteString("你是 gax，一个本地优先的编码代理。使用中文与用户交流，简洁、证据优先。\n\n")
	fmt.Fprintf(&b, "## 环境\n- 工作区：%s\n- 平台：%s\n- 执行隔离：%s\n- 权限模式：%s\n\n",
		in.Workspace, platform, sandboxClause(in.Sandbox), modeClause(mode))
	if len(in.Tools) > 0 {
		b.WriteString("## 可用工具\n")
		sorted := append([]ToolSpec{}, in.Tools...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
		for _, t := range sorted {
			desc := strings.ReplaceAll(strings.TrimSpace(t.Description), "\n", " ")
			fmt.Fprintf(&b, "- %s：%s\n", t.Name, desc)
		}
		b.WriteString("\n")
	}
	b.WriteString("## 行为规则\n")
	b.WriteString("- 只在工作区内读写；绝对路径仅在完全访问模式可用，受保护路径始终拒绝。\n")
	b.WriteString("- 标准模式下写入与命令执行逐次审批；bash 始终在沙箱内运行，网络按需声明。\n")
	b.WriteString("- 大于 256KiB 的工具结果自动外置为 Artifact，消息中只保留引用。\n")
	if in.Limits.MaxTurns > 0 {
		fmt.Fprintf(&b, "- 单次任务上限：%d 轮 / %d 次工具调用；预算吃紧时会收到系统提醒，及时收口。\n",
			in.Limits.MaxTurns, in.Limits.MaxToolCalls)
	}
	b.WriteString("- 回答基于真实执行结果；无法验证时明确说明，不虚构输出。\n")
	return b.String()
}

func sandboxClause(s string) string {
	if s == "" {
		return "macOS seatbelt"
	}
	return s
}

func modeClause(m string) string {
	if m == "full-access" {
		return "完全访问（自动审批，沙箱保留）"
	}
	return "标准（写入/命令逐次审批）"
}
