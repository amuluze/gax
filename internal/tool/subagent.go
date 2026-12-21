package tool

import (
	"context"
	"fmt"
	"strings"

	"github.com/amu/gax/internal/agent"
)

// SubAgentRunner 是 delegate 工具的执行后端。
type SubAgentRunner interface {
	RunSubAgent(ctx context.Context, req agent.SubAgentRequest) (*agent.RunResult, error)
}

// DelegateTool 委派只读子代理（explore/review）。无需审批：子代理只读。
type DelegateTool struct{ Runner SubAgentRunner }

func (t *DelegateTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{
		Name:        "delegate",
		Label:       "委派子代理",
		Description: "把只读探索/审查任务委派给子代理（工具集为父会话活跃工具中的只读交集）。子代理不能再委派。",
		InputSchema: schemaMust(`{"type":"object","required":["kind","task"],"properties":{"kind":{"enum":["explore","review"]},"task":{"type":"string"}}}`),
		// 只读 → 不需要逐次审批；不可幂等重放（结果含一次性运行）。
		RequiresApproval: false,
		RecoveryPolicy:   "never",
	}
}

func (t *DelegateTool) Execute(ctx agent.ToolExecContext, call agent.ToolCall) (agent.ToolResult, error) {
	var in struct {
		Kind string `json:"kind"`
		Task string `json:"task"`
	}
	if err := decodeArgs(call.Arguments, &in); err != nil {
		return errResult(err)
	}
	if strings.TrimSpace(in.Task) == "" {
		return errResult(errString("delegate: empty task"))
	}
	res, err := t.Runner.RunSubAgent(ctx.Context, agent.SubAgentRequest{
		Kind:   agent.SubAgentKind(in.Kind),
		Prompt: in.Task,
	})
	if err != nil {
		return errResult(err)
	}
	// 最终文本 = 最后一条助手消息。
	final := ""
	for i := len(res.Messages) - 1; i >= 0; i-- {
		if res.Messages[i].Role == agent.RoleAssistant {
			final = res.Messages[i].TextContent()
			break
		}
	}
	if final == "" {
		return errResult(errString("delegate: subagent produced no text"))
	}
	summary := fmt.Sprintf("\n[subagent %s] turns=%d tools=%d tokens(in=%d,out=%d)",
		in.Kind, res.Turns, res.ToolCalls, res.Usage.InputTokens, res.Usage.OutputTokens)
	return agent.ToolResult{Content: final + summary}, nil
}
