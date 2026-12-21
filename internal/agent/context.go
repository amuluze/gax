package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 本文件对齐 axiom context/budget.ts + compaction.ts 的行为契约：
// 双预算（token/字节）软阈值触发、ToolCall/ToolResult 不可拆分分组、
// 结构化摘要检查点、压缩后 80% 恢复水位断言。

// ContextPolicy 是上下文窗口策略（axiom ContextPolicy 数值默认对齐）。
type ContextPolicy struct {
	ContextWindow        int64 // 模型上下文窗口（token）
	ReserveTokens        int64 // 输出预留
	KeepRecentTokens     int64 // 压缩时保留的近期 token 量
	RequestByteThreshold int64 // 请求字节软阈值
	HardRequestByteLimit int64 // 请求字节硬上限
}

const (
	hardModelRequestBytes      = 2 << 20 // 2 MiB
	minRequestByteThreshold    = 512 << 10
	defaultReserveTokens       = 16_384
	defaultKeepRecentTokens    = 20_000
	maxRequestByteThreshold    = hardModelRequestBytes - 256<<10
	CompactionRecoveryRatio    = 0.8
	MaxSummaryInputBytes       = 512 << 10
	MaxSummaryOutputBytes      = 128 << 10
	MaxMessageSummaryBytes     = 12 << 10
	MaxToolArgumentBytes       = 4 << 10
	SummaryPromptVersion       = 5
	SummaryMessagePrefix       = "context-summary:"
	PostTurnTokenSoftRatio     = 0.85
	PostTurnByteSoftRatio      = 0.9
	defaultTokenBytesPerTok    = 3
	compactionMaxSummaryRounds = 1
)

// DefaultContextPolicy 返回 axiom DEFAULT_CONTEXT_POLICY_SETTINGS 对齐值。
func DefaultContextPolicy() ContextPolicy {
	return ContextPolicy{
		ContextWindow:        200_000,
		ReserveTokens:        defaultReserveTokens,
		KeepRecentTokens:     defaultKeepRecentTokens,
		RequestByteThreshold: maxRequestByteThreshold,
		HardRequestByteLimit: hardModelRequestBytes,
	}
}

// CompactionReason 标记触发来源。
type CompactionReason string

const (
	CompactionNone           CompactionReason = ""
	CompactionTokenThreshold CompactionReason = "token_threshold"
	CompactionByteThreshold  CompactionReason = "byte_threshold"
	CompactionManual         CompactionReason = "manual"
	CompactionPreTurn        CompactionReason = "pre_turn"
)

// BudgetUsage 是一次预算评估结果。
type BudgetUsage struct {
	EstimatedTokens      int64
	ContextWindow        int64
	TokenThreshold       int64
	RequestBytes         int64
	RequestByteThreshold int64
	HardRequestByteLimit int64
	TokenPercent         float64
	BytePercent          float64
	NeedsCompaction      bool
	Reason               CompactionReason
}

// SoftExceeded 是回合后软水位检查（0.85 token / 0.9 字节）。
func (u BudgetUsage) SoftExceeded() bool {
	if u.EstimatedTokens > int64(float64(u.TokenThreshold)*PostTurnTokenSoftRatio) {
		return true
	}
	return u.RequestBytes > int64(float64(u.RequestByteThreshold)*PostTurnByteSoftRatio)
}

// messageJSONBytes 序列化消息的 UTF-8 字节数。
func messageJSONBytes(m Message) int {
	b, err := json.Marshal(m)
	if err != nil {
		// 不可序列化块理论不可达（codec 全覆盖）；按文本投影兜底。
		return len(m.TextContent())
	}
	return len(b)
}

// EstimateMessageTokens 估算单条消息 token：字节/3 向上取整，至少 1。
func EstimateMessageTokens(m Message) int {
	return int(maxInt64(1, ceilDiv(int64(messageJSONBytes(m)), defaultTokenBytesPerTok)))
}

// EstimateContextTokens 对齐 axiom estimateContextTokens：序列化估算与
// 最近可靠 usage 回推取大者。
func EstimateContextTokens(req ModelRequest, cp *Checkpoint) int64 {
	total := int64(len(req.SystemPrompt))
	for _, t := range req.Tools {
		total += int64(len(t.Name) + len(t.Description) + len(t.InputSchema))
	}
	for _, m := range req.Messages {
		total += int64(messageJSONBytes(m))
	}
	serialized := maxInt64(1, ceilDiv(total, defaultTokenBytesPerTok))
	idx, tokens, ok := lastReliableUsage(req.Messages, cp)
	if !ok {
		return serialized
	}
	trailing := int64(0)
	for _, m := range req.Messages[idx+1:] {
		trailing += int64(EstimateMessageTokens(m))
	}
	return maxInt64(serialized, tokens+trailing)
}

// lastReliableUsage 找检查点之后最近一条带可信 usage 的助手消息。
func lastReliableUsage(msgs []Message, cp *Checkpoint) (int, int64, bool) {
	var since time.Time
	if cp != nil {
		since = cp.CreatedAt
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role != RoleAssistant || m.Usage == nil || m.StopReason == StopError || m.StopReason == StopAborted {
			continue
		}
		if !since.IsZero() && !m.CreatedAt.After(since) {
			continue
		}
		tokens := m.Usage.InputTokens + m.Usage.OutputTokens
		if tokens > 0 {
			return i, tokens, true
		}
	}
	return 0, 0, false
}

// EvaluateContextBudget 评估当前请求的预算占用。
func EvaluateContextBudget(req ModelRequest, policy ContextPolicy, cp *Checkpoint) BudgetUsage {
	bytes := int64(len(req.SystemPrompt))
	for _, t := range req.Tools {
		bytes += int64(len(t.Name) + len(t.Description) + len(t.InputSchema))
	}
	for _, m := range req.Messages {
		bytes += int64(messageJSONBytes(m))
	}
	tokens := EstimateContextTokens(req, cp)
	tokenThreshold := maxInt64(1, policy.ContextWindow-policy.ReserveTokens)
	tokenExceeded := tokens > tokenThreshold
	byteExceeded := bytes > policy.RequestByteThreshold
	reason := CompactionNone
	switch {
	case byteExceeded:
		reason = CompactionByteThreshold
	case tokenExceeded:
		reason = CompactionTokenThreshold
	}
	return BudgetUsage{
		EstimatedTokens:      tokens,
		ContextWindow:        policy.ContextWindow,
		TokenThreshold:       tokenThreshold,
		RequestBytes:         bytes,
		RequestByteThreshold: policy.RequestByteThreshold,
		HardRequestByteLimit: policy.HardRequestByteLimit,
		TokenPercent:         float64(tokens) / float64(policy.ContextWindow) * 100,
		BytePercent:          float64(bytes) / float64(policy.HardRequestByteLimit) * 100,
		NeedsCompaction:      tokenExceeded || byteExceeded,
		Reason:               reason,
	}
}

// ---- 分组与边界：ToolCall/ToolResult 不可拆分 ----

// MessageGroup 是一个不可拆分的上下文分组（工具结果并入其助手消息）。
type MessageGroup struct {
	Messages []Message
	Tokens   int64
}

// IsProjectionMessage 判断投影级注入消息（摘要）；压缩分组排除它们。
func IsProjectionMessage(m Message) bool {
	return strings.HasPrefix(m.ID, SummaryMessagePrefix)
}

// GroupContextMessages 按角色分组：tool 结果并入前一 assistant 组；
// 其余角色各成一组。投影消息被排除。
func GroupContextMessages(msgs []Message) []MessageGroup {
	var groups []MessageGroup
	for _, m := range msgs {
		if IsProjectionMessage(m) {
			continue
		}
		if m.Role == RoleTool && len(groups) > 0 && groups[len(groups)-1].Messages[0].Role == RoleAssistant {
			g := &groups[len(groups)-1]
			g.Messages = append(g.Messages, m)
			g.Tokens += int64(EstimateMessageTokens(m))
			continue
		}
		groups = append(groups, MessageGroup{Messages: []Message{m}, Tokens: int64(EstimateMessageTokens(m))})
	}
	return groups
}

// CompactionBoundary 是压缩边界切分结果。
type CompactionBoundary struct {
	History    []Message // 进入摘要的历史
	TurnPrefix []Message // 若保留起点落在 turn 中段，回退到的 turn 开头（并入摘要）
	Kept       []Message // 原样保留的近期消息
	ThroughID  string    // 摘要覆盖到的最后一条消息 ID
}

// PrepareCompactionBoundary 对齐 axiom：firstKept 落在 assistant 开头的组时，
// 向前回退到最近的 user 开头组，避免把一个 turn 拦腰截断。
func PrepareCompactionBoundary(groups []MessageGroup, firstKeptGroup int) CompactionBoundary {
	if firstKeptGroup > len(groups) {
		firstKeptGroup = len(groups)
	}
	turnStart := firstKeptGroup
	if firstKeptGroup < len(groups) && groups[firstKeptGroup].Messages[0].Role == RoleAssistant {
		for turnStart > 0 && groups[turnStart].Messages[0].Role != RoleUser {
			turnStart--
		}
	}
	hasTurnStart := firstKeptGroup < len(groups) &&
		groups[firstKeptGroup].Messages[0].Role == RoleAssistant &&
		turnStart < len(groups) && groups[turnStart].Messages[0].Role == RoleUser
	historyEnd := firstKeptGroup
	if hasTurnStart {
		historyEnd = turnStart
	}
	var hist, prefix []Message
	for _, g := range groups[:historyEnd] {
		hist = append(hist, g.Messages...)
	}
	if hasTurnStart {
		for _, g := range groups[turnStart:firstKeptGroup] {
			prefix = append(prefix, g.Messages...)
		}
	}
	var kept []Message
	for _, g := range groups[firstKeptGroup:] {
		kept = append(kept, g.Messages...)
	}
	b := CompactionBoundary{History: hist, TurnPrefix: prefix, Kept: kept}
	summarized := append(append([]Message{}, hist...), prefix...)
	if len(summarized) > 0 {
		b.ThroughID = summarized[len(summarized)-1].ID
	}
	return b
}

// ---- 检查点 ----

// Checkpoint 是一次压缩的持久化结果。
type Checkpoint struct {
	ID                   string
	Summary              string
	ThroughMessageID     string
	ExcludedMessageIDs   []string
	Reason               CompactionReason
	EstimatedTokensAfter int64
	RequestBytesAfter    int64
	SummaryHash          string
	CreatedAt            time.Time
}

// HashContextSummary 是摘要内容哈希（sha256 hex，完整性校验用）。
func HashContextSummary(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// ContextSummaryMessage 把检查点包成 user 投影消息。
func ContextSummaryMessage(cp Checkpoint) Message {
	return Message{
		ID:        SummaryMessagePrefix + cp.ID,
		Role:      RoleUser,
		Blocks:    []Block{TextBlock{Text: fmt.Sprintf("此前对话已压缩为以下可审计上下文检查点：\n\n<context-summary>\n%s\n</context-summary>", cp.Summary)}},
		CreatedAt: cp.CreatedAt,
	}
}

// ---- 压缩执行 ----

// Summarizer 生成压缩叙事。实现方负责调用模型（无工具单轮）。
type Summarizer interface {
	Summarize(ctx context.Context, conversation string, maxOutputBytes int) (string, error)
}

// CheckpointHeadings 是结构化摘要模板（对齐 axiom CHECKPOINT_HEADINGS v5）。
const CheckpointHeadings = "## 目标\n## 约束与偏好\n## 进度\n### 已完成\n### 进行中\n### 受阻\n## 关键决策\n## 后续步骤\n## 关键上下文"

// CheckpointRules 是摘要保留规则（对齐 axiom CHECKPOINT_RULES）。
const CheckpointRules = "保持简洁，必须保留精确文件路径、函数名、错误信息、用户限制以及未完成工作。若对话中经 load_skill 加载过 Skill，必须在「## 关键上下文」列出已加载的 Skill 名单及各自推进到的阶段或未完成的步骤，供后续轮次按需重新加载。"

// SummarySystemPrompt 是压缩器系统提示（对齐 axiom SUMMARY_SYSTEM_PROMPT 语义）。
const SummarySystemPrompt = "你是 gax 的上下文压缩器。只生成结构化检查点，不要继续对话，不要调用工具。\n\n按以下小节输出（空小节写「（无）」）：\n\n" +
	CheckpointHeadings + "\n\n" + CheckpointRules

// CompactionProgressError 表示压缩未能恢复安全水位（阻止自动继续防循环）。
type CompactionProgressError struct {
	Msg string
}

func (e *CompactionProgressError) Error() string { return e.Msg }

// SerializeConversation 把消息串成摘要输入文本（中段截断到 MaxSummaryInputBytes）。
func SerializeConversation(msgs []Message) string {
	parts := make([]string, 0, len(msgs))
	for _, m := range msgs {
		parts = append(parts, serializeMessageForSummary(m))
	}
	return truncateMiddleUTF8(strings.Join(parts, "\n\n"), MaxSummaryInputBytes)
}

func serializeMessageForSummary(m Message) string {
	role := string(m.Role)
	text := m.TextContent()
	if m.Role == RoleAssistant && len(m.ToolCalls()) > 0 {
		var b strings.Builder
		b.WriteString(text)
		for _, c := range m.ToolCalls() {
			args := c.RawArguments
			if int64(len(args)) > MaxToolArgumentBytes {
				args = truncateMiddleUTF8(args, MaxToolArgumentBytes)
			}
			fmt.Fprintf(&b, "\n[tool_call %s(%s)]", c.Name, args)
		}
		text = b.String()
	}
	if m.Role == RoleTool {
		text = truncateMiddleUTF8(text, MaxMessageSummaryBytes)
	}
	if text == "" {
		text = "（空）"
	}
	return role + ": " + text
}

// truncateMiddleUTF8 保头保尾截断（对齐 axiom truncateMiddleToUtf8Bytes）。
func truncateMiddleUTF8(s string, maxBytes int64) string {
	if int64(len(s)) <= maxBytes {
		return s
	}
	if maxBytes < 8 {
		return s[:maxBytes]
	}
	head := maxBytes * 2 / 3
	tail := maxBytes - head
	marker := "\n…[已截断]…\n"
	return s[:head] + marker + s[len(s)-int(tail)+len(marker):]
}

// CompactionResult 汇总一次压缩。
type CompactionResult struct {
	Checkpoint Checkpoint
	Request    ModelRequest
	Before     BudgetUsage
	After      BudgetUsage
}

// pickFirstKeptGroup 选择保留起点：最后一组恒保留，在 KeepRecentTokens
// 预算内向历史方向扩张；返回值 ≥1 保证至少留一组可摘要历史。
func pickFirstKeptGroup(groups []MessageGroup, policy ContextPolicy) int {
	kept := int64(0)
	i := len(groups) - 1
	for i > 0 {
		if kept+groups[i].Tokens > policy.KeepRecentTokens {
			break
		}
		kept += groups[i].Tokens
		i--
	}
	return i
}

// CompactContext 执行一次压缩：分组 → 边界 → 摘要 → 投影请求 → 断言。
// 返回检查点与压缩后的模型请求。
func CompactContext(ctx context.Context, req ModelRequest, policy ContextPolicy,
	reason CompactionReason, sum Summarizer) (*CompactionResult, error) {
	if sum == nil {
		return nil, errors.New("agent: nil summarizer")
	}
	before := EvaluateContextBudget(req, policy, nil)
	groups := GroupContextMessages(req.Messages)
	if len(groups) == 0 {
		return nil, errors.New("agent: nothing to compact")
	}
	boundary := PrepareCompactionBoundary(groups, pickFirstKeptGroup(groups, policy))
	summarized := append(append([]Message{}, boundary.History...), boundary.TurnPrefix...)
	if len(summarized) == 0 {
		return nil, errors.New("agent: no summarizable history")
	}
	narrative, err := sum.Summarize(ctx, SerializeConversation(summarized), MaxSummaryOutputBytes)
	if err != nil {
		return nil, fmt.Errorf("agent: summarize: %w", err)
	}
	narrative = strings.TrimSpace(narrative)
	if narrative == "" {
		return nil, errors.New("agent: empty summary")
	}
	cp := Checkpoint{
		ID:               NewID("cp"),
		Summary:          narrative,
		ThroughMessageID: boundary.ThroughID,
		Reason:           reason,
		CreatedAt:        time.Now(),
	}
	projected := ModelRequest{
		SessionID:       req.SessionID,
		RunID:           req.RunID,
		SystemPrompt:    req.SystemPrompt,
		Model:           req.Model,
		Tools:           req.Tools,
		MaxOutputTokens: req.MaxOutputTokens,
		Messages:        append([]Message{ContextSummaryMessage(cp)}, boundary.Kept...),
	}
	after := EvaluateContextBudget(projected, policy, &cp)
	cp.EstimatedTokensAfter = after.EstimatedTokens
	cp.RequestBytesAfter = after.RequestBytes
	cp.SummaryHash = HashContextSummary(narrative)

	// 硬上限断言。
	if after.RequestBytes > policy.HardRequestByteLimit {
		return nil, errors.New("agent: compaction result exceeds hard byte limit")
	}
	if after.EstimatedTokens > policy.ContextWindow {
		return nil, errors.New("agent: compaction result exceeds context window")
	}
	// 自动压缩必须恢复到 80% 水位或有进展，否则阻断防循环。
	if reason != CompactionManual {
		headroom := after.EstimatedTokens <= int64(float64(after.TokenThreshold)*CompactionRecoveryRatio) &&
			after.RequestBytes <= int64(float64(policy.RequestByteThreshold)*CompactionRecoveryRatio)
		if !headroom {
			progress := after.EstimatedTokens < before.EstimatedTokens || after.RequestBytes < before.RequestBytes
			if !progress {
				return nil, &CompactionProgressError{Msg: "agent: compaction made no progress; blocking auto-continue"}
			}
			return nil, &CompactionProgressError{Msg: "agent: compaction did not recover to 80% headroom; blocking auto-continue"}
		}
	}
	return &CompactionResult{Checkpoint: cp, Request: projected, Before: before, After: after}, nil
}

// ---- 投影 ----

// hasMeaningfulAssistantContent 判断助手消息是否进入模型上下文
// （对齐 axiom：纯 thinking/空响应排除；error/aborted 保留作边界）。
func hasMeaningfulAssistantContent(m Message) bool {
	for _, b := range m.Blocks {
		switch b.(type) {
		case TextBlock, ToolCallBlock:
			return true
		}
	}
	return false
}

// ProjectMessages 构建发给模型的上下文投影：检查点摘要 + 保留消息。
// 边界/排除消息缺失或拆散 ToolCall/ToolResult 组时报错（fail-closed）。
func ProjectMessages(history []Message, cp *Checkpoint) ([]Message, error) {
	ids := make(map[string]int, len(history))
	for i, m := range history {
		ids[m.ID] = i
	}
	var recent []Message
	if cp == nil {
		recent = history
	} else {
		idx, ok := ids[cp.ThroughMessageID]
		if !ok {
			return nil, fmt.Errorf("agent: checkpoint boundary %s not in history", cp.ThroughMessageID)
		}
		excluded := make(map[string]bool, len(cp.ExcludedMessageIDs))
		for _, id := range cp.ExcludedMessageIDs {
			if _, ok := ids[id]; !ok {
				return nil, fmt.Errorf("agent: excluded message %s not in history", id)
			}
			excluded[id] = true
		}
		for _, m := range history[idx+1:] {
			if !excluded[m.ID] {
				recent = append(recent, m)
			}
		}
	}
	// 过滤空 assistant（error/aborted 保留）。
	out := make([]Message, 0, len(recent)+1)
	if cp != nil {
		out = append(out, ContextSummaryMessage(*cp))
	}
	for _, m := range recent {
		if m.Role == RoleAssistant && m.StopReason != StopError && m.StopReason != StopAborted &&
			!hasMeaningfulAssistantContent(m) {
			continue
		}
		out = append(out, m)
	}
	// ToolCall/ToolResult 组完整性：每个 tool 结果前面必须有其调用的 assistant。
	seen := map[string]bool{}
	for _, m := range out {
		if m.Role == RoleAssistant {
			for _, c := range m.ToolCalls() {
				seen[c.ID] = true
			}
		}
		if m.Role == RoleTool && !seen[m.ToolCallID] {
			return nil, fmt.Errorf("agent: projection splits tool call/result group (call %s)", m.ToolCallID)
		}
	}
	return out, nil
}

// ---- 小工具 ----

func ceilDiv(a, b int64) int64 { return (a + b - 1) / b }
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
