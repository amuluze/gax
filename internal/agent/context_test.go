package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// 契约对拍 axiom budget.test.ts / compaction 语义清单。

func bigHistory(n int) []Message {
	msgs := []Message{NewUserMessage("根目标")}
	for range n {
		a := Message{ID: NewID("msg"), Role: RoleAssistant, StopReason: StopToolUse, CreatedAt: time.Now()}
		a.Blocks = append(a.Blocks, TextBlock{Text: strings.Repeat("x", 3000)})
		a.Blocks = append(a.Blocks, ToolCallBlock{Call: ToolCall{ID: NewID("c"), Name: "read", RawArguments: `{"path":"a.go"}`}})
		msgs = append(msgs, a)
		msgs = append(msgs, NewToolResultMessage("read", a.ToolCalls()[0].ID, "result content"))
	}
	return msgs
}

func TestEstimateTokens(t *testing.T) {
	// 契约：整条消息 JSON 字节 / 3 向上取整，至少 1。
	m := NewUserMessage(strings.Repeat("a", 300))
	want := int((int64(messageJSONBytes(m)) + 2) / 3)
	if got := EstimateMessageTokens(m); got != want {
		t.Fatalf("estimate = %d, want %d (bytes=%d)", got, want, messageJSONBytes(m))
	}
	if EstimateMessageTokens(NewUserMessage("")) < 1 {
		t.Fatal("empty message must estimate >= 1")
	}
}

func TestBudgetEvaluateAndSoftWater(t *testing.T) {
	policy := DefaultContextPolicy()
	req := ModelRequest{SystemPrompt: strings.Repeat("s", 1000), Messages: bigHistory(5)}
	u := EvaluateContextBudget(req, policy, nil)
	if u.EstimatedTokens <= 0 || u.TokenThreshold != policy.ContextWindow-policy.ReserveTokens {
		t.Fatalf("usage: %+v", u)
	}
	if u.NeedsCompaction {
		t.Fatal("small request must not need compaction")
	}
	// 软水位：token 低于 85% 不触发。
	small := DefaultContextPolicy()
	small.ContextWindow = u.EstimatedTokens + small.ReserveTokens + 10
	u2 := EvaluateContextBudget(req, small, nil)
	if !u2.SoftExceeded() {
		t.Fatal("near-threshold usage must trip soft water")
	}
	// 字节阈值触发：byte 优先于 token。
	tiny := ContextPolicy{ContextWindow: 1_000_000, ReserveTokens: 1,
		RequestByteThreshold: 100, HardRequestByteLimit: 200}
	u3 := EvaluateContextBudget(req, tiny, nil)
	if u3.Reason != CompactionByteThreshold {
		t.Fatalf("reason = %s, want byte_threshold", u3.Reason)
	}
}

func TestGroupingKeepsToolPairs(t *testing.T) {
	groups := GroupContextMessages(bigHistory(3))
	if len(groups) != 4 { // user + (assistant+tool) * 3
		t.Fatalf("groups = %d, want 4", len(groups))
	}
	for i := 1; i < len(groups); i++ {
		if len(groups[i].Messages) != 2 {
			t.Fatalf("group %d must hold assistant+tool pair, got %d", i, len(groups[i].Messages))
		}
	}
}

func TestBoundaryBacktracksToTurnStart(t *testing.T) {
	msgs := bigHistory(2)
	// user, a1, tool1, a2, tool2
	groups := GroupContextMessages(msgs)
	// firstKept = 2（a2 组）→ 必须回退到 user 组 0（turn 完整进摘要）。
	b := PrepareCompactionBoundary(groups, 2)
	if len(b.Kept) != 2 { // a2+tool2
		t.Fatalf("kept = %d", len(b.Kept))
	}
	if len(b.History)+len(b.TurnPrefix) != 3 { // user, a1+tool1
		t.Fatalf("summarized = %d, want 3", len(b.History)+len(b.TurnPrefix))
	}
	if b.TurnPrefix[0].Role != RoleUser {
		t.Fatalf("turn prefix must start at user, got %s", b.TurnPrefix[0].Role)
	}
	if b.ThroughID == "" {
		t.Fatal("through id must be set")
	}
}

type scriptedSummarizer struct{ text string }

func (s scriptedSummarizer) Summarize(context.Context, string, int) (string, error) {
	return s.text, nil
}

func TestCompactContextHappyPath(t *testing.T) {
	policy := DefaultContextPolicy()
	policy.KeepRecentTokens = 1 // 强制只留一组
	req := ModelRequest{Messages: bigHistory(8)}
	res, err := CompactContext(context.Background(), req, policy, CompactionTokenThreshold, scriptedSummarizer{text: "## 目标\n测试"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Checkpoint.ThroughMessageID == "" || res.Checkpoint.SummaryHash == "" {
		t.Fatal("checkpoint incomplete")
	}
	if len(res.Request.Messages) < 2 {
		t.Fatalf("projected messages = %d", len(res.Request.Messages))
	}
	if res.Request.Messages[0].ID != SummaryMessagePrefix+res.Checkpoint.ID {
		t.Fatalf("first message must be summary, got %s", res.Request.Messages[0].ID)
	}
	// 压缩后必须低于 80% 水位（小请求必然满足）。
	if res.After.EstimatedTokens >= int64(float64(res.After.TokenThreshold)*CompactionRecoveryRatio) {
		t.Fatalf("after = %d, threshold %d", res.After.EstimatedTokens, res.After.TokenThreshold)
	}
}

// 压缩有进展但未回到 80% 水位 → 自动继续被阻断（防压缩重试循环）。
func TestCompactContextNoHeadroomBlocked(t *testing.T) {
	policy := ContextPolicy{ContextWindow: 8_000, ReserveTokens: 0,
		KeepRecentTokens: 7_000, RequestByteThreshold: 1 << 30, HardRequestByteLimit: 1 << 30}
	req := ModelRequest{Messages: bigHistory(8)}
	_, err := CompactContext(context.Background(), req, policy, CompactionTokenThreshold, scriptedSummarizer{text: "摘要"})
	var pe *CompactionProgressError
	if !errors.As(err, &pe) {
		t.Fatalf("err = %v, want CompactionProgressError", err)
	}
}

func TestCompactContextManualSkipsHeadroom(t *testing.T) {
	policy := ContextPolicy{ContextWindow: 8_000, ReserveTokens: 0,
		KeepRecentTokens: 7_000, RequestByteThreshold: 1 << 30, HardRequestByteLimit: 1 << 30}
	req := ModelRequest{Messages: bigHistory(8)}
	res, err := CompactContext(context.Background(), req, policy, CompactionManual, scriptedSummarizer{text: "摘要"})
	if err != nil {
		t.Fatalf("manual compaction must skip headroom assert: %v", err)
	}
	if res == nil || len(res.Request.Messages) < 2 {
		t.Fatalf("manual result: %+v", res)
	}
}

func TestProjectMessagesRoundTrip(t *testing.T) {
	history := bigHistory(3)
	groups := GroupContextMessages(history)
	b := PrepareCompactionBoundary(groups, 2)
	cp := &Checkpoint{ID: "cp_x", Summary: "s", ThroughMessageID: b.ThroughID, CreatedAt: time.Now()}
	out, err := ProjectMessages(history, cp)
	if err != nil {
		t.Fatal(err)
	}
	if out[0].ID != SummaryMessagePrefix+cp.ID {
		t.Fatalf("summary missing: %s", out[0].ID)
	}
	for _, m := range out[1:] {
		if m.ID == b.ThroughID {
			t.Fatal("through message must not reappear after summary")
		}
	}
}

func TestProjectMessagesRejectsSplitGroup(t *testing.T) {
	a := Message{ID: "a1", Role: RoleAssistant, StopReason: StopToolUse}
	a.Blocks = []Block{ToolCallBlock{Call: ToolCall{ID: "c1", Name: "read"}}}
	tool := NewToolResultMessage("read", "c1", "r")
	history := []Message{NewUserMessage("q"), a, tool}
	// 排除 assistant → tool 结果孤儿 → 必须报错。
	cp := &Checkpoint{ID: "cp", Summary: "s", ThroughMessageID: "q",
		ExcludedMessageIDs: []string{"a1"}, CreatedAt: time.Now()}
	if _, err := ProjectMessages(history, cp); err == nil {
		t.Fatal("split group must error")
	}
}

func TestProjectMessagesDropsEmptyAssistant(t *testing.T) {
	empty := Message{ID: "e1", Role: RoleAssistant, StopReason: StopStop, CreatedAt: time.Now()}
	empty.Blocks = []Block{ThinkingBlock{Thinking: "hmm"}}
	history := []Message{NewUserMessage("q"), empty, NewUserMessage("next")}
	out, err := ProjectMessages(history, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 {
		t.Fatalf("out = %d, want 2 (empty dropped)", len(out))
	}
	// error/aborted 空 assistant 保留作边界。
	aborted := Message{ID: "e2", Role: RoleAssistant, StopReason: StopAborted, CreatedAt: time.Now()}
	history = append(history, aborted)
	out, err = ProjectMessages(history, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 3 {
		t.Fatalf("aborted must stay: %d", len(out))
	}
}

func TestUsageBackfillFromReliableUsage(t *testing.T) {
	// 最后一条 assistant 带 usage：估算取 usage+trailing 与序列化的大者。
	a := Message{ID: "a", Role: RoleAssistant, StopReason: StopStop, CreatedAt: time.Now(),
		Usage: &TokenUsage{InputTokens: 50_000, OutputTokens: 1000}}
	a.Blocks = []Block{TextBlock{Text: "ok"}}
	req := ModelRequest{Messages: []Message{NewUserMessage("q"), a, NewUserMessage("follow-up " + strings.Repeat("z", 300))}}
	got := EstimateContextTokens(req, nil)
	if got < 51_000 {
		t.Fatalf("estimate = %d, want >= usage 51000", got)
	}
}

func TestTruncateMiddleUTF8(t *testing.T) {
	s := strings.Repeat("字", 1000) // 3000 bytes
	got := truncateMiddleUTF8(s, 300)
	if int64(len(got)) > 300 {
		t.Fatalf("len = %d", len(got))
	}
	if !strings.HasPrefix(got, "字字") || !strings.HasSuffix(got, "字字") {
		t.Fatal("head/tail must be preserved")
	}
}

func TestContextSummaryMessageShape(t *testing.T) {
	cp := Checkpoint{ID: "c1", Summary: "内容"}
	m := ContextSummaryMessage(cp)
	if !IsProjectionMessage(m) {
		t.Fatal("summary message must be projection")
	}
	if !strings.Contains(m.TextContent(), "<context-summary>") {
		t.Fatal("summary wrapper missing")
	}
}

// stable prefix 不计入请求字节估算（对齐 axiom modelRequestByteLength 剔除）。
func TestStablePrefixExcludedFromBudget(t *testing.T) {
	msgs := bigHistory(1)
	base := ModelRequest{Messages: msgs}
	withPrefix := ModelRequest{Messages: msgs, StablePrefix: bigHistory(5)}
	policy := DefaultContextPolicy()
	b1 := EvaluateContextBudget(base, policy, nil)
	b2 := EvaluateContextBudget(withPrefix, policy, nil)
	if b1.RequestBytes != b2.RequestBytes {
		t.Fatalf("stable prefix must not count: %d vs %d", b1.RequestBytes, b2.RequestBytes)
	}
	if b1.EstimatedTokens != b2.EstimatedTokens {
		t.Fatalf("tokens differ: %d vs %d", b1.EstimatedTokens, b2.EstimatedTokens)
	}
}

func TestSoftExceededByteRatio(t *testing.T) {
	u := BudgetUsage{
		EstimatedTokens: 1, TokenThreshold: 100,
		RequestBytes: 91, RequestByteThreshold: 100, // 91% > 90%
	}
	if !u.SoftExceeded() {
		t.Fatal("byte soft water must trip at >90%")
	}
	u.RequestBytes = 89
	if u.SoftExceeded() {
		t.Fatal("89% must not trip")
	}
}
