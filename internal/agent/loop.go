package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ToolSpec 是工具的静态描述。
type ToolSpec struct {
	Name        string
	Label       string
	Description string
	InputSchema string // JSON schema 字符串
	// ExecutionMode：sequential（默认）| parallel。Phase 0 全部串行执行。
	ExecutionMode string
	// RequiresApproval：标准模式下逐次审批（axiom 写/bash 语义）。
	RequiresApproval bool
	// RecoveryPolicy：never（默认）| idempotent（崩溃恢复重放用）。
	RecoveryPolicy string
	// IdempotencyKey：仅 idempotent 工具可设，恢复重放的幂等键。
	IdempotencyKey string
}

// ToolResult 是工具执行结果。
type ToolResult struct {
	Content string
	Details any
	// AddedToolNames：本次结果激活的后续工具（discover-gated，Phase 1）。
	AddedToolNames []string
	// Terminate：工具要求结束 run（如 close 工具）。
	Terminate bool
}

// ToolExecContext 是工具执行上下文，与 axiom AgentToolExecutionContext 对齐。
type ToolExecContext struct {
	Context       context.Context
	SessionID     string
	RunID         string
	ToolCallID    string
	ApprovalLease string
	// Report 上报进度（Phase 0 观察面预留）。
	Report func(content string, details any) error
}

// Tool 是 agent 工具接口。
type Tool interface {
	Spec() ToolSpec
	Execute(ctx ToolExecContext, call ToolCall) (ToolResult, error)
}

// ToolRegistry 提供工具查找与活动集。
type ToolRegistry interface {
	Lookup(name string) (Tool, bool)
	// Active 返回当前活动工具（发给模型的定义来源）。
	Active() []Tool
}

// ApprovalDecision 是审批决定。
type ApprovalDecision int

const (
	ApprovalDenied ApprovalDecision = iota
	ApprovalApproved
)

// ApprovalRequest 携带审批展示所需信息。
type ApprovalRequest struct {
	SessionID  string
	RunID      string
	ToolName   string
	ToolCallID string
	// Title / Summary / Detail：弹窗文案；Command 为 bash 命令串。
	Title, Summary, Detail, Command string
}

// ApprovalGate 是审批门；返回租约串与决定。deny 用 (Denied, "", nil) 表达，
// 仅在门本身故障时返回 error（fail-closed 视同 deny）。
type ApprovalGate interface {
	Approve(ctx context.Context, req ApprovalRequest) (ApprovalDecision, string, error)
}

// ArtifactExternalizer 把超限结果外置为内容寻址 Artifact。
type ArtifactExternalizer interface {
	Externalize(kind, content string) (*ArtifactRef, error)
}

// ExternalizeFunc 适配函数形态。
type ExternalizeFunc func(kind, content string) (*ArtifactRef, error)

// Externalize 实现 ArtifactExternalizer。
func (f ExternalizeFunc) Externalize(kind, content string) (*ArtifactRef, error) {
	return f(kind, content)
}

// PreviewBytes 是外置时保留在消息里的预览长度。
const PreviewBytes = 4 << 10

// RunResult 汇总一次 run。
type RunResult struct {
	Messages   []Message
	StopReason StopReason
	Error      string
	Turns      int
	ToolCalls  int
	Usage      TokenUsage
}

// RunProgress 是 run 过程的结构化进度事件（UI 工具卡实时状态源）。
type RunProgress struct {
	Kind       string // turn_start | turn_end | tool_start | tool_done | compact | budget
	Turn       int
	ToolName   string
	ToolCallID string
	Detail     string
}

// Runner 是 turn 循环。
type Runner struct {
	Transport    Transport
	Tools        ToolRegistry
	Limits       Limits
	Approvals    ApprovalGate
	Externalizer ArtifactExternalizer
	// Emit 观察助手投影事件；nil 则忽略。
	Emit func(UIEvent)
	// Progress 观察结构化进度；nil 则忽略。
	Progress func(RunProgress)
	// SystemPrompt 为空时用内置默认；窗口/CLI 层用 BuildSystemPrompt 组装。
	SystemPrompt string
	// ContextPolicy 为压缩策略；Summarizer 非空时启用自动压缩。
	ContextPolicy ContextPolicy
	Summarizer    Summarizer
	// ActiveTools 初始活动工具名；nil = 全量（discover-gated 的起点）。
	ActiveTools []string
}

type streamAccumulator struct {
	msg      Message
	blockIdx map[int]int // transport contentIndex → blocks 下标
	argRaw   map[int]*strings.Builder
	hasThink map[int]bool
}

func newAccumulator() *streamAccumulator {
	return &streamAccumulator{
		msg:      Message{ID: NewID("msg"), Role: RoleAssistant, CreatedAt: time.Now()},
		blockIdx: map[int]int{},
		argRaw:   map[int]*strings.Builder{},
		hasThink: map[int]bool{},
	}
}

// consume 消费流事件：累积助手消息并投影 UI 事件。返回 done 事件。
func (a *streamAccumulator) consume(e StreamEvent, emit func(UIEvent)) (*StreamEvent, error) {
	switch e.Type {
	case EvStart:
		a.msg.ResponseID = e.ResponseID
		a.msg.Model = e.ResponseModel
	case EvTextDelta:
		idx, ok := a.blockIdx[e.ContentIndex]
		if !ok {
			idx = len(a.msg.Blocks)
			a.msg.Blocks = append(a.msg.Blocks, TextBlock{})
			a.blockIdx[e.ContentIndex] = idx
			emit(UIEvent{Type: UITextStart, ContentIndex: idx})
		}
		tb := a.msg.Blocks[idx].(TextBlock)
		tb.Text += e.Delta
		a.msg.Blocks[idx] = tb
		emit(UIEvent{Type: UITextDelta, ContentIndex: idx, Delta: e.Delta})
	case EvThinkingStart:
		idx := len(a.msg.Blocks)
		a.msg.Blocks = append(a.msg.Blocks, ThinkingBlock{Signature: e.ThinkingSignature, Redacted: e.Redacted})
		a.blockIdx[e.ContentIndex] = idx
		a.hasThink[e.ContentIndex] = true
		emit(UIEvent{Type: UIThinkingStart, ContentIndex: idx})
	case EvThinkingDelta:
		if idx, ok := a.blockIdx[e.ContentIndex]; ok {
			tb := a.msg.Blocks[idx].(ThinkingBlock)
			tb.Thinking += e.Delta
			a.msg.Blocks[idx] = tb
			emit(UIEvent{Type: UIThinkingDelta, ContentIndex: idx, Delta: e.Delta})
		}
	case EvThinkingSignatureDelta:
		if idx, ok := a.blockIdx[e.ContentIndex]; ok {
			tb := a.msg.Blocks[idx].(ThinkingBlock)
			tb.Signature += e.Delta
			a.msg.Blocks[idx] = tb
		}
	case EvThinkingEnd:
		if idx, ok := a.blockIdx[e.ContentIndex]; ok {
			tb := a.msg.Blocks[idx].(ThinkingBlock)
			emit(UIEvent{Type: UIThinkingEnd, ContentIndex: idx, Content: tb.Thinking})
		}
	case EvToolCallStart:
		idx := len(a.msg.Blocks)
		a.msg.Blocks = append(a.msg.Blocks, ToolCallBlock{Call: ToolCall{ID: e.ToolID, Name: e.ToolName, ThoughtSignature: e.ThoughtSignature}})
		a.blockIdx[e.Index] = idx
		a.argRaw[e.Index] = &strings.Builder{}
		emit(UIEvent{Type: UIToolcallStart, ContentIndex: idx, ToolID: e.ToolID, ToolName: e.ToolName})
	case EvToolCallDelta:
		if b, ok := a.argRaw[e.Index]; ok {
			b.WriteString(e.ArgumentsDelta)
			if idx, ok := a.blockIdx[e.Index]; ok {
				emit(UIEvent{Type: UIToolcallDelta, ContentIndex: idx, Delta: e.ArgumentsDelta})
			}
		}
	case EvToolCallEnd:
		idx, ok := a.blockIdx[e.Index]
		if ok {
			tc := a.msg.Blocks[idx].(ToolCallBlock)
			raw := ""
			if b := a.argRaw[e.Index]; b != nil {
				raw = b.String()
			}
			tc.Call.RawArguments = raw
			if raw != "" {
				if err := json.Unmarshal([]byte(raw), &tc.Call.Arguments); err != nil {
					tc.Call.ArgumentError = err.Error()
				}
			}
			a.msg.Blocks[idx] = tc
			emit(UIEvent{Type: UIToolcallEnd, ContentIndex: idx, ToolID: tc.Call.ID, ToolName: tc.Call.Name})
		}
	case EvDone:
		a.msg.StopReason = e.StopReason
		if e.Usage != nil {
			a.msg.Usage = e.Usage
		}
		return &e, nil
	case EvError:
		return nil, errors.New(e.Message)
	}
	return nil, nil
}

// finish 补齐流未显式给 stopReason 的收口。
func (a *streamAccumulator) finish(reason StopReason) Message {
	if a.msg.StopReason == "" {
		a.msg.StopReason = reason
	}
	return a.msg
}

func (r *Runner) emit(ev UIEvent) {
	if r.Emit != nil {
		r.Emit(ev)
	}
}

// Run 执行一次完整 run：prompt 进入 → turn 循环 → 工具批 → 收口。
func (r *Runner) Run(ctx context.Context, sessionID string, history []Message, prompt string) (*RunResult, error) {
	runCtx, cancel := context.WithTimeout(ctx, r.Limits.MaxDuration)
	defer cancel()
	runID := NewID("run")

	res := &RunResult{}
	user := NewUserMessage(prompt)
	res.Messages = append(res.Messages, user)

	sys := r.SystemPrompt
	if sys == "" {
		sys = "You are gax, a local-first coding agent."
	}

	reminders := ComputeBudgetThresholds(r.Limits.MaxTotalTokens)
	reminded := map[int]bool{}
	policy := r.ContextPolicy
	if policy.ContextWindow <= 0 {
		policy = DefaultContextPolicy()
	}
	var cp *Checkpoint

	for {
		if runCtx.Err() != nil {
			res.StopReason = StopAborted
			// 超时中断仪式（有过采样轮才写）。
			if res.Turns > 0 && runCtx.Err() == context.DeadlineExceeded {
				res.Messages = append(res.Messages, NewTurnAbortedMessage("time-limit"))
			}
			return res, nil
		}
		if res.Turns >= r.Limits.MaxTurns {
			res.StopReason = StopError
			res.Error = fmt.Sprintf("达到最大模型轮数 %d", r.Limits.MaxTurns)
			return res, nil
		}
		if res.ToolCalls >= r.Limits.MaxToolCalls {
			res.StopReason = StopError
			res.Error = fmt.Sprintf("达到最大工具调用数 %d", r.Limits.MaxToolCalls)
			return res, nil
		}

		all := append(append([]Message{}, history...), res.Messages...)
		projected, perr := ProjectMessages(all, cp)
		if perr != nil {
			res.StopReason = StopError
			res.Error = perr.Error()
			return res, nil
		}
		req := ModelRequest{
			SessionID:    sessionID,
			RunID:        runID,
			SystemPrompt: sys,
			Messages:     projected,
			Tools:        r.modelTools(),
		}
		// 预算超限且具备压缩器：先压缩再请求（fail-closed：压缩阻断则终止）。
		if r.Summarizer != nil && EvaluateContextBudget(req, policy, cp).NeedsCompaction && res.Turns > 0 {
			r.progress(RunProgress{Kind: "compact", Turn: res.Turns, Detail: "预算超限，压缩上下文"})
			cres, cerr := CompactContext(runCtx, req, policy, CompactionPreTurn, r.Summarizer)
			if cerr != nil {
				res.StopReason = StopError
				res.Error = cerr.Error()
				return res, nil
			}
			cp = &cres.Checkpoint
			req.Messages = cres.Request.Messages
			r.progress(RunProgress{Kind: "compact", Turn: res.Turns,
				Detail: fmt.Sprintf("压缩完成：%d→%d tokens", cres.Before.EstimatedTokens, cres.After.EstimatedTokens)})
		}
		r.progress(RunProgress{Kind: "turn_start", Turn: res.Turns + 1})
		ch, err := r.Transport.Stream(runCtx, req)
		if err != nil {
			res.StopReason = StopError
			res.Error = err.Error()
			return res, nil
		}
		res.Turns++

		acc := newAccumulator()
	streamLoop:
		for {
			select {
			case e, ok := <-ch:
				if !ok {
					// 流关闭但无 done：视为传输错误。
					res.StopReason = StopError
					res.Error = "transport stream closed without done"
					m := acc.finish(StopError)
					res.Messages = append(res.Messages, m)
					return res, nil
				}
				done, err := acc.consume(e, r.emit)
				if err != nil {
					m := acc.finish(StopError)
					m.StopReason = StopError
					res.Messages = append(res.Messages, m)
					res.StopReason = StopError
					res.Error = err.Error()
					return res, nil
				}
				if done != nil {
					break streamLoop
				}
			case <-runCtx.Done():
				m := acc.finish(StopAborted)
				res.Messages = append(res.Messages, m)
				res.StopReason = StopAborted
				// 中断仪式（best-effort）：有过采样轮才写标记（对齐 axiom）。
				if res.Turns > 0 {
					res.Messages = append(res.Messages, NewTurnAbortedMessage("user-abort"))
				}
				return res, nil
			}
		}

		assistant := acc.finish("")
		r.progress(RunProgress{Kind: "turn_end", Turn: res.Turns,
			Detail: fmt.Sprintf("stop=%s", assistant.StopReason)})
		if assistant.Usage != nil {
			res.Usage.Add(*assistant.Usage)
			for _, th := range reminders {
				if !reminded[th.Percent] && res.Usage.Billable() >= th.Billable {
					reminded[th.Percent] = true
					rem := Message{
						ID: NewID("msg"), Role: RoleUser, CreatedAt: time.Now(),
						Blocks: []Block{TextBlock{Text: fmt.Sprintf(
							"[budget] 本 run 计费 token 已达 %d%% 阈值（%d），请尽快收口。",
							th.Percent, th.Billable)}},
					}
					res.Messages = append(res.Messages, rem)
				}
			}
		}
		res.Messages = append(res.Messages, assistant)

		calls := assistant.ToolCalls()
		if len(calls) == 0 {
			res.StopReason = assistant.StopReason
			if res.StopReason == "" {
				res.StopReason = StopStop
			}
			return res, nil
		}

		for _, call := range calls {
			if runCtx.Err() != nil {
				res.StopReason = StopAborted
				return res, nil
			}
			if res.ToolCalls >= r.Limits.MaxToolCalls {
				break
			}
			res.ToolCalls++
			r.progress(RunProgress{Kind: "tool_start", Turn: res.Turns,
				ToolName: call.Name, ToolCallID: call.ID})
			tm := r.execTool(runCtx, sessionID, runID, call)
			r.progress(RunProgress{Kind: "tool_done", Turn: res.Turns,
				ToolName: call.Name, ToolCallID: call.ID,
				Detail: firstLine(tm.TextContent())})
			res.Messages = append(res.Messages, tm)
			if tm.AddedToolNames != nil && len(tm.AddedToolNames) == 0 {
				res.Messages[len(res.Messages)-1].AddedToolNames = nil
			}
		}
		// 工具结果已回灌，继续下一轮。
	}
}

func (r *Runner) modelTools() []ModelToolDefinition {
	var defs []ModelToolDefinition
	if r.Tools == nil {
		return nil
	}
	for _, t := range r.Tools.Active() {
		spec := t.Spec()
		defs = append(defs, ModelToolDefinition{Name: spec.Name, Description: spec.Description, InputSchema: spec.InputSchema})
	}
	return defs
}

// activeNames 解析当前活动工具名集（对齐 axiom resolveActiveToolNames：
// 初始集 + 历史与本次 run 中成功工具结果追加的 AddedToolNames）。
func (r *Runner) activeNames(extra []Message) []string {
	if r.Tools == nil {
		return nil
	}
	var specs []ToolSpec
	for _, t := range r.Tools.Active() {
		specs = append(specs, t.Spec())
	}
	names, err := ResolveActiveToolNames(specs, extra, r.ActiveTools)
	if err != nil {
		// 注册表非法（重名等）属装配错误：fail-closed 全部不注入。
		return nil
	}
	return names
}

// progress 发进度事件（nil 安全）。
func (r *Runner) progress(p RunProgress) {
	if r.Progress != nil {
		r.Progress(p)
	}
}

// firstLine 取文本首行（进度摘要用）。
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// execTool 执行单个工具调用并产出工具结果消息（含审批与外置）。
func (r *Runner) execTool(ctx context.Context, sessionID, runID string, call ToolCall) Message {
	tool, ok := r.Tools.Lookup(call.Name)
	if !ok {
		return NewToolResultMessage(call.Name, call.ID, fmt.Sprintf("error: unknown tool %q", call.Name))
	}
	spec := tool.Spec()

	var lease string
	if spec.RequiresApproval && r.Approvals != nil {
		args := string(call.Arguments)
		if len(args) > 2000 {
			args = args[:2000] + "…"
		}
		req := ApprovalRequest{
			SessionID: sessionID, RunID: runID,
			ToolName: call.Name, ToolCallID: call.ID,
			Title: spec.Label, Summary: spec.Description, Detail: args,
		}
		decision, l, err := r.Approvals.Approve(ctx, req)
		if err != nil || decision != ApprovalApproved {
			reason := "用户拒绝"
			if err != nil {
				reason = "审批门错误: " + err.Error()
			}
			return NewToolResultMessage(call.Name, call.ID, "error: "+reason)
		}
		lease = l
	}

	execCtx := ToolExecContext{
		Context: ctx, SessionID: sessionID, RunID: runID,
		ToolCallID: call.ID, ApprovalLease: lease,
		Report: func(string, any) error { return nil },
	}
	res, err := tool.Execute(execCtx, call)
	if err != nil {
		return NewToolResultMessage(call.Name, call.ID, "error: "+err.Error())
	}

	content := res.Content
	msg := NewToolResultMessage(call.Name, call.ID, content)
	msg.AddedToolNames = res.AddedToolNames
	if r.Externalizer != nil && len(content) > r.Limits.MaxInlineToolResultBytes {
		ref, aerr := r.Externalizer.Externalize("text", content)
		if aerr != nil {
			return NewToolResultMessage(call.Name, call.ID, "error: artifact externalization failed: "+aerr.Error())
		}
		preview := content[:PreviewBytes]
		msg.Blocks = []Block{TextBlock{Text: preview + "\n…[内容过大已外置为 Artifact，完整内容见引用]"}}
		msg.Artifact = ref
	}
	return msg
}
