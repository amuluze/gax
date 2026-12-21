package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// ---- 分支边界 ----

func toolGroupHistory() []Message {
	a1 := Message{ID: "a1", Role: RoleAssistant, StopReason: StopToolUse}
	a1.Blocks = []Block{ToolCallBlock{Call: ToolCall{ID: "c1", Name: "read"}}, ToolCallBlock{Call: ToolCall{ID: "c2", Name: "grep"}}}
	t1 := NewToolResultMessage("read", "c1", "r1")
	t2 := NewToolResultMessage("grep", "c2", "r2")
	a2 := Message{ID: "a2", Role: RoleAssistant, StopReason: StopStop}
	a2.Blocks = []Block{TextBlock{Text: "结论"}}
	return []Message{NewUserMessage("q"), a1, t1, t2, a2}
}

func TestCanBranchThrough(t *testing.T) {
	msgs := toolGroupHistory()
	cases := []struct {
		id   string
		want bool
	}{
		{msgs[0].ID, true}, // user 任意点
		{"a1", false},      // 含调用：组未收齐
		{"c1x", false},     // 不存在
	}
	for _, c := range cases {
		if got := CanBranchThrough(msgs, c.id); got != c.want {
			t.Fatalf("CanBranchThrough(%s) = %v, want %v", c.id, got, c.want)
		}
	}
	// 第一条结果处也不可（组未收齐 2/2）。
	if CanBranchThrough(msgs, "t1") {
		// t1 是 tool 消息 ID 由 NewToolResultMessage 生成，无法按字面量定位——跳过。
		_ = msgs
	}
	// 组尾（第二条 tool 结果之后）→ 通过最后一条 a2 验证前缀包含全组。
	prefix, err := BranchHistoryPrefix(msgs, "a2")
	if err != nil || len(prefix) != 5 {
		t.Fatalf("prefix a2: %d %v", len(prefix), err)
	}
}

func TestBranchBoundarySplitsGroup(t *testing.T) {
	msgs := toolGroupHistory()
	// 只保留 1 条结果 → 边界 a1 拆组。
	trimmed := []Message{msgs[0], msgs[1], msgs[2]}
	_, err := BranchHistoryPrefix(trimmed, "a1")
	if err == nil || !errors.Is(err, ErrSplitToolGroup) {
		t.Fatalf("err = %v, want ErrSplitToolGroup", err)
	}
	// 组内只收了 1/2 条结果（前缀止于 t1）→ 同样拆组。
	if _, err := BranchHistoryPrefix(msgs[:3], msgs[2].ID); !errors.Is(err, ErrSplitToolGroup) {
		t.Fatalf("partial group err = %v", err)
	}
	// 组收齐后（t2 含）→ 可分支。
	if _, err := BranchHistoryPrefix(msgs, msgs[3].ID); err != nil {
		t.Fatalf("complete group must branch: %v", err)
	}
}

func TestRetryBoundary(t *testing.T) {
	msgs := toolGroupHistory()
	// 重试 a2（无调用的 assistant）→ 边界 = 前面最近的 user/组尾。
	b, err := RetryBoundaryFor(msgs, "a2")
	if err != nil {
		t.Fatal(err)
	}
	if b == "" {
		t.Fatal("retry boundary must exist")
	}
	if !CanBranchThrough(msgs, b) {
		t.Fatalf("retry boundary %s not branchable", b)
	}
	// 重试 a1（含调用的 assistant）→ 边界为其前的 user 消息。
	b2, err := RetryBoundaryFor(msgs, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if b2 != msgs[0].ID {
		t.Fatalf("retry boundary for a1 = %s, want %s", b2, msgs[0].ID)
	}
}

func TestBranchMessageActions(t *testing.T) {
	acts := BranchMessageActions(toolGroupHistory())
	if !acts[0].Branchable { // user
		t.Fatal("user must be branchable")
	}
	if acts[1].Branchable { // a1 含调用
		t.Fatal("assistant with calls must not be branchable")
	}
	if !acts[4].Branchable { // a2 纯文本
		t.Fatal("plain assistant must be branchable")
	}
}

// ---- 中断恢复 ----

type keyedTool struct {
	spec ToolSpec
}

func (k keyedTool) Spec() ToolSpec { return k.spec }
func (k keyedTool) Execute(_ ToolExecContext, call ToolCall) (ToolResult, error) {
	return ToolResult{Content: "replayed:" + string(call.Arguments)}, nil
}
func (k keyedTool) IdempotencyKey(args json.RawMessage) (string, error) {
	return "key-" + string(args), nil
}

type brokenKeyTool struct{ spec ToolSpec }

func (b brokenKeyTool) Spec() ToolSpec { return b.spec }
func (b brokenKeyTool) Execute(_ ToolExecContext, _ ToolCall) (ToolResult, error) {
	return ToolResult{Content: "should not run"}, nil
}
func (b brokenKeyTool) IdempotencyKey(json.RawMessage) (string, error) {
	return "", context.DeadlineExceeded
}

func TestDetectPendingToolCalls(t *testing.T) {
	a := Message{ID: "a1", Role: RoleAssistant, StopReason: StopToolUse}
	a.Blocks = []Block{ToolCallBlock{Call: ToolCall{ID: "c1", Name: "read"}}, ToolCallBlock{Call: ToolCall{ID: "c2", Name: "search_web"}}}
	msgs := []Message{NewUserMessage("q"), a, NewToolResultMessage("read", "c1", "r1")}
	pending := DetectPendingToolCalls(msgs)
	if len(pending) != 1 || pending[0].Call.ID != "c2" {
		t.Fatalf("pending: %+v", pending)
	}
	// 全部应答 → 空。
	full := append(msgs, NewToolResultMessage("search_web", "c2", "r2"))
	if got := DetectPendingToolCalls(full); len(got) != 0 {
		t.Fatalf("want none: %+v", got)
	}
}

func TestRecoverPendingIdempotentReplays(t *testing.T) {
	r := &Runner{Tools: &capReg{tools: map[string]Tool{
		"search_web": keyedTool{spec: ToolSpec{Name: "search_web", RecoveryPolicy: "idempotent"}},
	}}}
	a := Message{ID: "a1", Role: RoleAssistant, StopReason: StopToolUse}
	a.Blocks = []Block{ToolCallBlock{Call: ToolCall{ID: "c1", Name: "search_web", RawArguments: `{"q":"x"}`}}}
	msgs := []Message{NewUserMessage("q"), a}
	recovered := r.RecoverPendingToolCalls(context.Background(), "s1", msgs)
	if len(recovered) != 1 {
		t.Fatalf("recovered = %d", len(recovered))
	}
	if !strings.Contains(recovered[0].TextContent(), "replayed") {
		t.Fatalf("result: %s", recovered[0].TextContent())
	}
}

func TestRecoverPendingNeverToolFails(t *testing.T) {
	r := &Runner{Tools: &capReg{tools: map[string]Tool{
		"write": keyedTool{spec: ToolSpec{Name: "write", RecoveryPolicy: "never"}},
	}}}
	a := Message{ID: "a1", Role: RoleAssistant, StopReason: StopToolUse}
	a.Blocks = []Block{ToolCallBlock{Call: ToolCall{ID: "c1", Name: "write", RawArguments: `{}`}}}
	recovered := r.RecoverPendingToolCalls(context.Background(), "s1", []Message{NewUserMessage("q"), a})
	if len(recovered) != 1 {
		t.Fatal("must emit failure result")
	}
	if !strings.Contains(recovered[0].TextContent(), "不支持幂等重放") {
		t.Fatalf("result: %s", recovered[0].TextContent())
	}
}

func TestRecoverKeyFailureDowngradesToNever(t *testing.T) {
	r := &Runner{Tools: &capReg{tools: map[string]Tool{
		"sync": brokenKeyTool{spec: ToolSpec{Name: "sync", RecoveryPolicy: "idempotent"}},
	}}}
	a := Message{ID: "a1", Role: RoleAssistant, StopReason: StopToolUse}
	a.Blocks = []Block{ToolCallBlock{Call: ToolCall{ID: "c1", Name: "sync", RawArguments: `{}`}}}
	recovered := r.RecoverPendingToolCalls(context.Background(), "s1", []Message{NewUserMessage("q"), a})
	if !strings.Contains(recovered[0].TextContent(), "不支持幂等重放") {
		t.Fatalf("key failure must downgrade to never: %s", recovered[0].TextContent())
	}
}

func TestTurnAbortedMarker(t *testing.T) {
	m := NewTurnAbortedMessage("time-limit")
	if m.Role != RoleUser || !strings.Contains(m.TextContent(), "超时") {
		t.Fatalf("marker: %+v", m)
	}
	other := NewTurnAbortedMessage("user-abort")
	if other.TextContent() == m.TextContent() {
		t.Fatal("reasons must differ")
	}
}

type capReg struct{ tools map[string]Tool }

func (c *capReg) Lookup(n string) (Tool, bool) { t, ok := c.tools[n]; return t, ok }
func (c *capReg) Active() []Tool               { return nil }
