package tool

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/sandbox"
	"github.com/amu/gax/internal/workspace"
)

// bashTimeoutMs 是单条命令硬截止。
const bashTimeoutMs = 120_000

// netPatterns 命中即归为 networkRequired 档（保守分类；Phase 1 接
// axiom contracts/bash-policy.json 全量端口）。
var netPatterns = regexp.MustCompile(
	`(^|\s|;|&&|\|)(curl|wget|ssh|scp|rsync|nc|netcat|telnet|ftp|ping|dig|nslookup|git\s+(push|pull|fetch|clone)|npm|pnpm|yarn|pip|cargo\s+(publish|install)|brew)\b`)

// BashTool 在 seatbelt 沙箱内执行任意命令串（对齐 axiom 自由命令模型）。
type BashTool struct {
	Root *workspace.Root
	// NetworkTier 分类器可注入（测试用）；nil 用内置保守规则。
	NetworkTier func(command string) bool
}

func (t *BashTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{
		Name: "bash", Label: "执行命令",
		Description:      "在 macOS 沙箱内于工作区根执行 bash 命令。输入 {command, network?}。network=true 时声明出站网络（仍不离沙箱）。",
		InputSchema:      schemaMust(`{"type":"object","required":["command"],"properties":{"command":{"type":"string"},"network":{"type":"boolean"}}}`),
		RequiresApproval: true,
		RecoveryPolicy:   "never",
	}
}

func (t *BashTool) tier(command string, declared bool) bool {
	if declared {
		return true
	}
	if t.NetworkTier != nil {
		return t.NetworkTier(command)
	}
	return netPatterns.MatchString(command)
}

func (t *BashTool) Execute(ctx agent.ToolExecContext, call agent.ToolCall) (agent.ToolResult, error) {
	var in struct {
		Command string `json:"command"`
		Network bool   `json:"network"`
	}
	if err := decodeArgs(call.Arguments, &in); err != nil {
		return errResult(err)
	}
	if strings.TrimSpace(in.Command) == "" {
		return errResult(errors.New("bash: empty command"))
	}
	res, err := sandbox.Run(ctx.Context, sandbox.Opts{
		Workspace:   t.Root.Path,
		Command:     in.Command,
		Network:     t.tier(in.Command, in.Network),
		Timeout:     bashTimeoutMs * time.Millisecond,
		CaptureDeny: true,
	})
	if err != nil {
		if errors.Is(err, sandbox.ErrUnavailable) {
			// fail-closed：沙箱不可用拒绝执行，不回退宿主直跑。
			return agent.ToolResult{}, err
		}
		return agent.ToolResult{}, err
	}
	var b strings.Builder
	if res.Stdout != "" {
		b.WriteString(res.Stdout)
	}
	if res.Stderr != "" {
		b.WriteString("[stderr] " + res.Stderr)
	}
	if len(res.Denied) > 0 {
		b.WriteString("[sandbox denials]")
		for _, d := range res.Denied {
			fmt.Fprintf(&b, "\n  %s deny %s", d.Op, d.Path)
		}
	}
	note := fmt.Sprintf("\n[exit %d]", res.ExitCode)
	if res.TimedOut {
		note = "\n[exit -1 超时被终止]"
	}
	out := b.String()
	if out == "" {
		out = note
	} else {
		out += note
	}
	return agent.ToolResult{Content: out}, nil
}
