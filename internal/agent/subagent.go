package agent

import (
	"context"
	"fmt"
	"strings"
)

// 本文件对齐 axiom subagent：子代理只有只读工具工厂（read/ls/grep/find）
// 与父会话活跃工具的交集，不能再委派；explore/review 各有轮数预算。

// SubAgentKind 是子代理类型。
type SubAgentKind string

const (
	SubAgentExplore SubAgentKind = "explore"
	SubAgentReview  SubAgentKind = "review"
)

// 子代理轮数预算（对齐 axiom contracts：explore 16 / review 24）。
const (
	SubAgentExploreMaxTurns = 16
	SubAgentReviewMaxTurns  = 24
)

// subAgentReadonlyFactories 是只读工具工厂名单（对齐 axiom
// SUBAGENT_READONLY_TOOL_FACTORIES）。子代理工具集 = 工厂 ∩ 父活跃工具。
var subAgentReadonlyFactories = []string{"read", "ls", "grep", "find"}

// SubAgentToolNames 计算子代理工具名集（保持工厂顺序）。
func SubAgentToolNames(parentActive []string) []string {
	active := map[string]bool{}
	for _, n := range parentActive {
		active[n] = true
	}
	var out []string
	for _, f := range subAgentReadonlyFactories {
		if active[f] {
			out = append(out, f)
		}
	}
	return out
}

// SubAgentRequest 描述一次委派。
type SubAgentRequest struct {
	Kind     SubAgentKind
	Prompt   string
	MaxTurns int // 0 = 按类型默认
}

// limitedRegistry 把父注册表限制为指定工具名（子代理不能再看到
// delegate 等写/委派工具）。
type limitedRegistry struct {
	parent ToolRegistry
	names  map[string]bool
}

func (l *limitedRegistry) Lookup(name string) (Tool, bool) {
	if !l.names[name] {
		return nil, false
	}
	return l.parent.Lookup(name)
}

func (l *limitedRegistry) Active() []Tool {
	var out []Tool
	for _, t := range l.parent.Active() {
		if l.names[t.Spec().Name] {
			out = append(out, t)
		}
	}
	return out
}

var _ ToolRegistry = (*limitedRegistry)(nil)

// subAgentSystemPrompt 生成子代理系统提示（工具段从名单派生，不另写清单
// ——对齐 axiom readonlyToolsSection 的单事实源原则）。
func subAgentSystemPrompt(kind SubAgentKind, tools []string, parentPrompt string) string {
	var role string
	switch kind {
	case SubAgentReview:
		role = "你是只读审查子代理：复核指定的代码或方案，输出问题清单与依据。"
	default:
		role = "你是只读探索子代理：收集事实并输出结构化结论，不做任何修改。"
	}
	var b strings.Builder
	b.WriteString(role)
	b.WriteString("\n\n只能使用以下工具（全部只读）：")
	for i, n := range tools {
		if i > 0 {
			b.WriteString("、")
		}
		b.WriteString(n)
	}
	b.WriteString("。\n不要尝试修改文件或执行命令。\n\n父会话系统提示（遵守其中的环境与路径规则）：\n")
	if parentPrompt == "" {
		b.WriteString("（无）")
	}
	b.WriteString(parentPrompt)
	return b.String()
}

// RunSubAgent 以父 Runner 的 transport/限额运行只读子代理。
// 子代理无法委派（工具集不含 delegate），usage 计入返回的 RunResult。
func (r *Runner) RunSubAgent(ctx context.Context, req SubAgentRequest) (*RunResult, error) {
	switch req.Kind {
	case SubAgentExplore, SubAgentReview:
	default:
		return nil, fmt.Errorf("agent: unknown subagent kind %q", req.Kind)
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return nil, fmt.Errorf("agent: subagent prompt is empty")
	}
	parentActive := r.activeNames(nil)
	childNames := SubAgentToolNames(parentActive)
	if len(childNames) == 0 {
		return nil, fmt.Errorf("agent: parent has no readonly tools active; cannot delegate")
	}
	maxTurns := req.MaxTurns
	if maxTurns <= 0 {
		if req.Kind == SubAgentReview {
			maxTurns = SubAgentReviewMaxTurns
		} else {
			maxTurns = SubAgentExploreMaxTurns
		}
	}
	limits := r.Limits
	limits.MaxTurns = maxTurns
	childNames2 := map[string]bool{}
	for _, n := range childNames {
		childNames2[n] = true
	}
	child := &Runner{
		Transport:    r.Transport,
		Tools:        &limitedRegistry{parent: r.Tools, names: childNames2},
		Limits:       limits,
		Approvals:    nil, // 只读工具不需要审批
		Externalizer: r.Externalizer,
		SystemPrompt: subAgentSystemPrompt(req.Kind, childNames, r.SystemPrompt),
		Progress: func(p RunProgress) {
			if r.Progress != nil {
				p.Detail = "sub/" + p.Detail
				r.Progress(p)
			}
		},
	}
	res, err := child.Run(ctx, r.childSessionID(), nil, req.Prompt)
	if err != nil {
		return nil, err
	}
	// 子代理禁止继续委派：如果模型仍调用了未知工具（delegate），
	// 结果里已带 error 文本；这里按 stop reason 正常返回，由父循环消费。
	return res, nil
}

// childSessionID 派生子会话 ID。
func (r *Runner) childSessionID() string { return NewID("subsess") }

// NewTransportSummarizer 用给定 transport 做单轮无工具摘要（压缩器适配）。
func NewTransportSummarizer(t Transport) Summarizer {
	return transportSummarizer{t: t}
}

type transportSummarizer struct{ t Transport }

func (s transportSummarizer) Summarize(ctx context.Context, conversation string, maxOutputBytes int) (string, error) {
	if s.t == nil {
		return "", fmt.Errorf("agent: nil transport for summarizer")
	}
	req := ModelRequest{
		SystemPrompt:    SummarySystemPrompt,
		MaxOutputTokens: maxOutputBytes / 4, // 粗略字节→token 上限
		Messages:        []Message{NewUserMessage(conversation)},
	}
	ch, err := s.t.Stream(ctx, req)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for e := range ch {
		switch e.Type {
		case EvTextDelta:
			b.WriteString(e.Delta)
			if int64(b.Len()) > int64(maxOutputBytes)*2 {
				return "", fmt.Errorf("agent: summary exceeds output budget")
			}
		case EvError:
			return "", fmt.Errorf("agent: summarizer stream error: %s", e.Message)
		case EvDone:
			if e.Usage != nil && e.Usage.OutputTokens <= 0 && b.Len() == 0 {
				return "", fmt.Errorf("agent: empty summary response")
			}
		}
	}
	return b.String(), nil
}
