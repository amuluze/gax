package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// fakeTransport 按脚本逐轮发射事件。
type fakeTransport struct {
	rounds [][]StreamEvent
	i      int
	block  chan struct{} // 非 nil 时在第一轮发射 start 后阻塞直到 ctx 取消
}

func (f *fakeTransport) Stream(ctx context.Context, _ ModelRequest) (<-chan StreamEvent, error) {
	ch := make(chan StreamEvent)
	if f.block != nil {
		go func() {
			defer close(ch)
			ch <- StreamEvent{Type: EvStart, ResponseID: "r1"}
			select {
			case <-ctx.Done():
			case <-f.block:
			}
		}()
		return ch, nil
	}
	// 同步取轮次再发：Stream 的多次调用可能背靠背发生，
	// 在 goroutine 里自增会与下一轮读取竞争导致脚本重放。
	if f.i >= len(f.rounds) {
		close(ch)
		return ch, nil
	}
	round := f.rounds[f.i]
	f.i++
	go func() {
		defer close(ch)
		for _, e := range round {
			ch <- e
		}
	}()
	return ch, nil
}

type fakeTool struct {
	spec ToolSpec
	fn   func(ToolExecContext, ToolCall) (ToolResult, error)
}

func (t *fakeTool) Spec() ToolSpec { return t.spec }
func (t *fakeTool) Execute(ctx ToolExecContext, c ToolCall) (ToolResult, error) {
	return t.fn(ctx, c)
}

type fakeRegistry struct{ tools []Tool }

func (r *fakeRegistry) Lookup(name string) (Tool, bool) {
	for _, t := range r.tools {
		if t.Spec().Name == name {
			return t, true
		}
	}
	return nil, false
}
func (r *fakeRegistry) Active() []Tool { return r.tools }

type fakeGate struct {
	decision ApprovalDecision
	calls    int
}

func (g *fakeGate) Approve(context.Context, ApprovalRequest) (ApprovalDecision, string, error) {
	g.calls++
	if g.decision == ApprovalApproved {
		return ApprovalApproved, "lease-1", nil
	}
	return ApprovalDenied, "", nil
}

type memExternalizer struct{ items map[string]string }

func (m *memExternalizer) Externalize(kind, content string) (*ArtifactRef, error) {
	sum := fakeSHA(content)
	m.items[sum] = content
	return &ArtifactRef{SHA256: sum, Kind: kind, Size: int64(len(content))}, nil
}

func fakeSHA(s string) string {
	// 测试用确定性伪哈希；真实 SHA-256 在 store 包测。
	const hexdigits = "0123456789abcdef"
	var b strings.Builder
	for i := 0; i < 64; i++ {
		b.WriteByte(hexdigits[(int(s[i%len(s)])+i)%16])
	}
	return b.String()
}

func toolCallEvents(index int, id, name, args string) []StreamEvent {
	return []StreamEvent{
		{Type: EvStart},
		{Type: EvToolCallStart, Index: index, ToolID: id, ToolName: name, ContentIndex: index},
		{Type: EvToolCallDelta, Index: index, ArgumentsDelta: args},
		{Type: EvToolCallEnd, Index: index},
		{Type: EvDone, StopReason: StopToolUse},
	}
}

// A1：完整 tool_use 轮次 → 工具执行 → 结果回灌 → stop。
func TestLoopToolRound(t *testing.T) {
	writeTool := &fakeTool{
		spec: ToolSpec{Name: "write", Label: "Write", Description: "写文件", InputSchema: `{"type":"object"}`, RequiresApproval: true},
		fn: func(_ ToolExecContext, c ToolCall) (ToolResult, error) {
			return ToolResult{Content: "ok wrote"}, nil
		},
	}
	tr := &fakeTransport{rounds: [][]StreamEvent{
		toolCallEvents(0, "call1", "write", `{"path":"a.txt"}`),
		{
			{Type: EvStart},
			{Type: EvTextDelta, ContentIndex: 0, Delta: "done"},
			{Type: EvDone, StopReason: StopStop, Usage: &TokenUsage{InputTokens: 10, OutputTokens: 5}},
		},
	}}
	gate := &fakeGate{decision: ApprovalApproved}
	var uis []UIEvent
	r := &Runner{
		Transport: tr,
		Tools:     &fakeRegistry{tools: []Tool{writeTool}},
		Limits:    DefaultLimits(),
		Approvals: gate,
		Emit:      func(e UIEvent) { uis = append(uis, e) },
	}
	res, err := r.Run(context.Background(), "s1", nil, "please write")
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != StopStop {
		t.Fatalf("stop = %v, want stop (err %s)", res.StopReason, res.Error)
	}
	if res.ToolCalls != 1 || res.Turns != 2 {
		t.Fatalf("turns=%d toolCalls=%d, want 2/1", res.Turns, res.ToolCalls)
	}
	if gate.calls != 1 {
		t.Fatalf("gate calls = %d, want 1", gate.calls)
	}
	// 消息序列：user, assistant(tool_use), tool, assistant(stop)
	if len(res.Messages) != 4 {
		t.Fatalf("messages = %d, want 4", len(res.Messages))
	}
	if res.Messages[1].StopReason != StopToolUse {
		t.Fatalf("assistant stop = %v", res.Messages[1].StopReason)
	}
	tm := res.Messages[2]
	if tm.Role != RoleTool || tm.ToolCallID != "call1" || tm.TextContent() != "ok wrote" {
		t.Fatalf("tool message wrong: %+v", tm)
	}
	if res.Usage.Billable() != 15 {
		t.Fatalf("usage billable = %d, want 15", res.Usage.Billable())
	}
	// UI 投影含 toolcall_start/end 与 text 事件
	var sawToolStart, sawTextDelta bool
	for _, e := range uis {
		if e.Type == UIToolcallStart {
			sawToolStart = true
		}
		if e.Type == UITextDelta && e.Delta == "done" {
			sawTextDelta = true
		}
	}
	if !sawToolStart || !sawTextDelta {
		t.Fatalf("ui events missing: toolStart=%v textDelta=%v", sawToolStart, sawTextDelta)
	}
}

// A2：取消后以 aborted 收口，不再执行工具。
func TestLoopCancel(t *testing.T) {
	executed := false
	tool := &fakeTool{
		spec: ToolSpec{Name: "read", Label: "Read"},
		fn: func(ToolExecContext, ToolCall) (ToolResult, error) {
			executed = true
			return ToolResult{Content: "x"}, nil
		},
	}
	tr := &fakeTransport{rounds: [][]StreamEvent{toolCallEvents(0, "c", "read", `{}`)}}
	// 第二轮阻塞等待取消。
	tr2 := &fakeTransport{block: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seq := 0
	executedCh := make(chan struct{})
	tool.fn = func(ToolExecContext, ToolCall) (ToolResult, error) {
		executed = true
		close(executedCh)
		return ToolResult{Content: "x"}, nil
	}
	transport := transportFunc(func(ctx context.Context, _ ModelRequest) (<-chan StreamEvent, error) {
		if seq == 0 {
			seq++
			return tr.Stream(ctx, ModelRequest{})
		}
		return tr2.Stream(ctx, ModelRequest{})
	})
	r := &Runner{
		Transport: transport,
		Tools:     &fakeRegistry{tools: []Tool{tool}},
		Limits:    DefaultLimits(),
	}
	go func() {
		// 等第一轮工具执行完再取消。
		<-executedCh
		cancel()
	}()
	res, err := r.Run(ctx, "s1", nil, "go")
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != StopAborted {
		t.Fatalf("stop = %v, want aborted", res.StopReason)
	}
	if !executed {
		t.Fatal("first tool should have executed")
	}
}

type transportFunc func(ctx context.Context, req ModelRequest) (<-chan StreamEvent, error)

func (f transportFunc) Stream(ctx context.Context, req ModelRequest) (<-chan StreamEvent, error) {
	return f(ctx, req)
}

// A3：maxTurns 硬停。
func TestLoopMaxTurns(t *testing.T) {
	tool := &fakeTool{spec: ToolSpec{Name: "read", Label: "Read"}, fn: func(ToolExecContext, ToolCall) (ToolResult, error) {
		return ToolResult{Content: "x"}, nil
	}}
	rounds := toolCallEvents(0, "c", "read", `{}`)
	tr := &fakeTransport{}
	for range 5 {
		tr.rounds = append(tr.rounds, rounds)
	}
	r := &Runner{
		Transport: tr,
		Tools:     &fakeRegistry{tools: []Tool{tool}},
		Limits:    Limits{MaxTurns: 2, MaxToolCalls: 100, MaxDuration: 10_000_000_000, MaxMessageBytes: 1 << 20, MaxInlineToolResultBytes: 256 << 10},
	}
	res, err := r.Run(context.Background(), "s1", nil, "go")
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != StopError || !strings.Contains(res.Error, "最大模型轮数") {
		t.Fatalf("stop=%v err=%q", res.StopReason, res.Error)
	}
	if res.Turns != 2 {
		t.Fatalf("turns = %d, want 2", res.Turns)
	}
}

// A3：token 软预算 75% 提醒注入。
func TestLoopBudgetReminder(t *testing.T) {
	tool := &fakeTool{spec: ToolSpec{Name: "read", Label: "Read"}, fn: func(ToolExecContext, ToolCall) (ToolResult, error) {
		return ToolResult{Content: "x"}, nil
	}}
	tr := &fakeTransport{rounds: [][]StreamEvent{
		toolCallEvents(0, "c", "read", `{}`),
		{{Type: EvStart}, {Type: EvDone, StopReason: StopStop, Usage: &TokenUsage{InputTokens: 800, OutputTokens: 0}}},
	}}
	lim := DefaultLimits()
	lim.MaxTotalTokens = 1000
	r := &Runner{Transport: tr, Tools: &fakeRegistry{tools: []Tool{tool}}, Limits: lim}
	res, err := r.Run(context.Background(), "s1", nil, "go")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range res.Messages {
		if strings.Contains(m.TextContent(), "75%") {
			found = true
		}
	}
	if !found {
		t.Fatal("budget reminder not injected")
	}
}

// A4：超限工具结果外置为 Artifact，消息留预览。
func TestLoopExternalization(t *testing.T) {
	big := strings.Repeat("a", 300<<10)
	tool := &fakeTool{spec: ToolSpec{Name: "read", Label: "Read"}, fn: func(ToolExecContext, ToolCall) (ToolResult, error) {
		return ToolResult{Content: big}, nil
	}}
	tr := &fakeTransport{rounds: [][]StreamEvent{
		toolCallEvents(0, "c", "read", `{}`),
		{{Type: EvStart}, {Type: EvDone, StopReason: StopStop}},
	}}
	ext := &memExternalizer{items: map[string]string{}}
	lim := DefaultLimits()
	r := &Runner{Transport: tr, Tools: &fakeRegistry{tools: []Tool{tool}}, Limits: lim, Externalizer: ext}
	res, err := r.Run(context.Background(), "s1", nil, "go")
	if err != nil {
		t.Fatal(err)
	}
	tm := res.Messages[2]
	if tm.Artifact == nil {
		t.Fatal("artifact not set")
	}
	if ext.items[tm.Artifact.SHA256] != big {
		t.Fatal("artifact content mismatch")
	}
	if len(tm.TextContent()) >= len(big) {
		t.Fatal("message should keep only preview")
	}
	if !strings.Contains(tm.TextContent(), "已外置") {
		t.Fatal("preview should note externalization")
	}
}

// A5：deny 路径产生 error 工具结果；免审批工具不过门。
func TestLoopApproval(t *testing.T) {
	writeTool := &fakeTool{
		spec: ToolSpec{Name: "write", Label: "Write", RequiresApproval: true},
		fn: func(ToolExecContext, ToolCall) (ToolResult, error) {
			t.Fatal("write must not execute when denied")
			return ToolResult{}, nil
		},
	}
	readTool := &fakeTool{
		spec: ToolSpec{Name: "read", Label: "Read"},
		fn:   func(ToolExecContext, ToolCall) (ToolResult, error) { return ToolResult{Content: "ok"}, nil },
	}
	// 同一 assistant 响应里的两个工具调用共享一个 done。
	tr := &fakeTransport{rounds: [][]StreamEvent{
		{
			{Type: EvStart},
			{Type: EvToolCallStart, Index: 0, ToolID: "c1", ToolName: "write"},
			{Type: EvToolCallDelta, Index: 0, ArgumentsDelta: `{}`},
			{Type: EvToolCallEnd, Index: 0},
			{Type: EvToolCallStart, Index: 1, ToolID: "c2", ToolName: "read"},
			{Type: EvToolCallDelta, Index: 1, ArgumentsDelta: `{}`},
			{Type: EvToolCallEnd, Index: 1},
			{Type: EvDone, StopReason: StopToolUse},
		},
		{{Type: EvStart}, {Type: EvDone, StopReason: StopStop}},
	}}
	gate := &fakeGate{decision: ApprovalDenied}
	r := &Runner{
		Transport: tr,
		Tools:     &fakeRegistry{tools: []Tool{writeTool, readTool}},
		Limits:    DefaultLimits(),
		Approvals: gate,
	}
	res, err := r.Run(context.Background(), "s1", nil, "go")
	if err != nil {
		t.Fatal(err)
	}
	// 消息序列：user, assistant, tool(write denied), tool(read ok), assistant
	if len(res.Messages) != 5 {
		t.Fatalf("messages = %d stop=%v err=%q, want 5", len(res.Messages), res.StopReason, res.Error)
	}
	if !strings.Contains(res.Messages[2].TextContent(), "用户拒绝") {
		t.Fatalf("deny text missing: %q", res.Messages[2].TextContent())
	}
	if res.Messages[3].TextContent() != "ok" {
		t.Fatalf("read result wrong: %q", res.Messages[3].TextContent())
	}
	if gate.calls != 1 {
		t.Fatalf("gate calls = %d, want 1 (read skips gate)", gate.calls)
	}
}

// 消息 JSON round-trip。
func TestMessageJSONRoundTrip(t *testing.T) {
	m := Message{
		ID: "msg_1", Role: RoleAssistant, StopReason: StopToolUse,
		Blocks: []Block{
			TextBlock{Text: "hi"},
			ThinkingBlock{Thinking: "think", Signature: "sig"},
			ToolCallBlock{Call: ToolCall{ID: "c1", Name: "read", Arguments: json.RawMessage(`{"path":"x"}`), RawArguments: `{"path":"x"}`}},
		},
		Usage: &TokenUsage{InputTokens: 1, OutputTokens: 2},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var back Message
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.TextContent() != "hi" || len(back.ToolCalls()) != 1 || back.ToolCalls()[0].Name != "read" {
		t.Fatalf("round-trip mismatch: %+v", back)
	}
	if back.Usage == nil || back.Usage.OutputTokens != 2 {
		t.Fatalf("usage mismatch: %+v", back.Usage)
	}
}
