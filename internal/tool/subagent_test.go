package tool

import (
	"context"
	"strings"
	"testing"

	"github.com/amu/gax/internal/agent"
)

type fakeSubRunner struct{ res *agent.RunResult }

func (f fakeSubRunner) RunSubAgent(_ context.Context, req agent.SubAgentRequest) (*agent.RunResult, error) {
	if req.Kind == "" || req.Prompt == "" {
		return nil, errString("bad request")
	}
	return f.res, nil
}

func TestDelegateTool(t *testing.T) {
	final := agent.Message{ID: "a1", Role: agent.RoleAssistant}
	final.Blocks = []agent.Block{agent.TextBlock{Text: "审查结论：无阻塞问题。"}}
	tool := &DelegateTool{Runner: fakeSubRunner{res: &agent.RunResult{
		Messages:   []agent.Message{agent.NewUserMessage("t"), final},
		StopReason: agent.StopStop,
		Turns:      3, ToolCalls: 5,
		Usage: agent.TokenUsage{InputTokens: 100, OutputTokens: 20},
	}}}
	res, err := tool.Execute(agent.ToolExecContext{}, agent.ToolCall{
		ID: "d1", Name: "delegate",
		Arguments:    []byte(`{"kind":"review","task":"审查 fs.go"}`),
		RawArguments: `{"kind":"review","task":"审查 fs.go"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "审查结论") || !strings.Contains(res.Content, "turns=3") {
		t.Fatalf("content: %s", res.Content)
	}
	if tool.Spec().RequiresApproval {
		t.Fatal("readonly delegation must not require approval")
	}
	// 空任务拒绝。
	if _, err := tool.Execute(agent.ToolExecContext{}, agent.ToolCall{
		ID: "d2", Name: "delegate", Arguments: []byte(`{"kind":"review","task":" "}`),
	}); err == nil {
		t.Fatal("empty task must fail")
	}
}
