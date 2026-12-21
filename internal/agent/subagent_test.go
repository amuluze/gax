package agent

import (
	"context"
	"strings"
	"testing"
	"time"
)

type stubTool struct {
	spec ToolSpec
}

func (s stubTool) Spec() ToolSpec { return s.spec }
func (s stubTool) Execute(ToolExecContext, ToolCall) (ToolResult, error) {
	return ToolResult{Content: "ok"}, nil
}

type mapReg struct{ tools map[string]Tool }

func (m *mapReg) Lookup(n string) (Tool, bool) { t, ok := m.tools[n]; return t, ok }
func (m *mapReg) Active() (out []Tool) {
	for _, n := range []string{"read", "ls", "grep", "find", "bash", "write", "delegate"} {
		if t, ok := m.tools[n]; ok {
			out = append(out, t)
		}
	}
	return out
}

func TestSubAgentToolNamesIntersection(t *testing.T) {
	// 父活跃含 read/grep/bash：交集 = read,grep（保持工厂顺序）。
	got := SubAgentToolNames([]string{"bash", "grep", "read"})
	if len(got) != 2 || got[0] != "read" || got[1] != "grep" {
		t.Fatalf("child tools = %v", got)
	}
	// 父不含任何只读工具 → 空（不可委派）。
	if got := SubAgentToolNames([]string{"bash"}); len(got) != 0 {
		t.Fatalf("want empty, got %v", got)
	}
}

func subTestSetup(t *testing.T, rounds [][]StreamEvent) (*Runner, *mapReg, *RunResultCollector) {
	t.Helper()
	tools := &mapReg{tools: map[string]Tool{
		"read": stubTool{spec: ToolSpec{Name: "read"}},
		"grep": stubTool{spec: ToolSpec{Name: "grep"}},
		"bash": stubTool{spec: ToolSpec{Name: "bash", RequiresApproval: true}},
	}}
	col := &RunResultCollector{}
	r := &Runner{
		Transport: &scriptTransport{rounds: rounds},
		Tools:     tools,
		Limits:    DefaultLimits(),
		Progress:  col.Add,
	}
	return r, tools, col
}

// RunResultCollector 收进度事件（并发安全：单 goroutine 回调）。
type RunResultCollector struct{ Events []RunProgress }

func (c *RunResultCollector) Add(p RunProgress) { c.Events = append(c.Events, p) }

// scriptTransport 按轮重放事件（与 loop_test 的 fakeTransport 同构）。
type scriptTransport struct{ rounds [][]StreamEvent }

func (s *scriptTransport) Stream(ctx context.Context, _ ModelRequest) (<-chan StreamEvent, error) {
	ch := make(chan StreamEvent)
	if len(s.rounds) == 0 {
		close(ch)
		return ch, nil
	}
	round := s.rounds[0]
	s.rounds = s.rounds[1:]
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

func TestRunSubAgentExplore(t *testing.T) {
	r, _, col := subTestSetup(t, [][]StreamEvent{{
		{Type: EvStart},
		{Type: EvTextDelta, ContentIndex: 0, Delta: "结论：模块 A 依赖 B。"},
		{Type: EvDone, StopReason: StopStop, Usage: &TokenUsage{InputTokens: 40, OutputTokens: 10}},
	}})
	res, err := r.RunSubAgent(context.Background(), SubAgentRequest{Kind: SubAgentExplore, Prompt: "探索 A"})
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != StopStop || res.Usage.InputTokens != 40 {
		t.Fatalf("res: %+v", res)
	}
	// 子代理最终文本在最后一条 assistant。
	last := res.Messages[len(res.Messages)-1]
	if !strings.Contains(last.TextContent(), "结论") {
		t.Fatalf("child text: %q", last.TextContent())
	}
	// 进度事件被转发（带 sub/ 前缀）。
	found := false
	for _, e := range col.Events {
		if strings.HasPrefix(e.Detail, "sub/") {
			found = true
		}
	}
	if !found {
		t.Fatalf("progress not forwarded: %+v", col.Events)
	}
}

func TestRunSubAgentCannotUseWriteTools(t *testing.T) {
	// 子代理尝试调用 bash：limitedRegistry 拒绝 → error 结果，run 继续到收口。
	r, _, _ := subTestSetup(t, [][]StreamEvent{
		{
			{Type: EvStart},
			{Type: EvToolCallStart, Index: 0, ToolID: "c1", ToolName: "bash"},
			{Type: EvToolCallDelta, Index: 0, ArgumentsDelta: `{"command":"rm -rf /"}`},
			{Type: EvToolCallEnd, Index: 0},
			{Type: EvDone, StopReason: StopToolUse},
		},
		{
			{Type: EvStart},
			{Type: EvTextDelta, ContentIndex: 0, Delta: "好，只读收口。"},
			{Type: EvDone, StopReason: StopStop},
		},
	})
	res, err := r.RunSubAgent(context.Background(), SubAgentRequest{Kind: SubAgentExplore, Prompt: "探索"})
	if err != nil {
		t.Fatal(err)
	}
	var toolMsg *Message
	for i := range res.Messages {
		if res.Messages[i].Role == RoleTool {
			toolMsg = &res.Messages[i]
		}
	}
	if toolMsg == nil || !strings.Contains(toolMsg.TextContent(), "unknown tool") {
		t.Fatalf("bash must be invisible to child: %+v", toolMsg)
	}
}

func TestRunSubAgentTurnBudget(t *testing.T) {
	// explore 默认 16 轮上限：脚本给 20 轮工具调用，第 17 轮前必须停。
	var rounds [][]StreamEvent
	for i := range 20 {
		rounds = append(rounds, []StreamEvent{
			{Type: EvStart},
			{Type: EvToolCallStart, Index: 0, ToolID: ToolCallID(i), ToolName: "read"},
			{Type: EvToolCallDelta, Index: 0, ArgumentsDelta: `{"path":"a"}`},
			{Type: EvToolCallEnd, Index: 0},
			{Type: EvDone, StopReason: StopToolUse},
		})
	}
	r, _, _ := subTestSetup(t, rounds)
	res, err := r.RunSubAgent(context.Background(), SubAgentRequest{Kind: SubAgentExplore, Prompt: "探索"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Turns > SubAgentExploreMaxTurns {
		t.Fatalf("turns = %d > %d", res.Turns, SubAgentExploreMaxTurns)
	}
}

func ToolCallID(i int) string { return "c" + time.Now().Format("150405") + "_" + itoa(i) }

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	digits := ""
	for i > 0 {
		digits = string(rune('0'+i%10)) + digits
		i /= 10
	}
	return digits
}
