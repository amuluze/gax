package extension

import (
	"context"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

type CommandContext struct {
	SessionID message.SessionID
	CWD       string
	PromptID  message.PromptID // 本次命令对应的输入 ID
}
type CommandResult struct {
	Text       string // 本地命令处理结果说明，作为系统/本地消息记录展示（不进模型历史）
	NextPrompt string // 仅按绑定来源派生一条普通模型输入，不再次解析为命令
}
type Command struct {
	Name, Description string // Name 不带斜杠前缀，如 "status"、"commit"
	Run               func(ctx context.Context, cc CommandContext, args string) (CommandResult, error)
}

type SkillMeta struct {
	Name, Description string
	URI               string // 如 "skill://code-review"
	Source            string // "project" | "user" | 自定义来源标签
}
type SkillContent struct {
	Content string
	BaseDir string // 文件型 Skill 的所在目录（供 read 解析相对资源并做目录包含校验）；内存型可空
	Source  string
}
type SkillSource interface {
	List(context.Context) ([]SkillMeta, error)
	Load(ctx context.Context, uri string) (SkillContent, error)
}

type RequestInfo struct {
	Session  message.SessionID
	Run      message.RunID
	Model    string
	Revision uint64 // 当前会话树 Revision
	System   []string
}
type RequestPatch struct {
	ExtraSystem []string // 只追加到系统提示尾部扩展块；不能修改工具列表、审批模式或已认领输入
}
type BeforeRequestHook struct {
	Name string
	Run  func(context.Context, RequestInfo) (RequestPatch, error)
}
type AfterToolInfo struct {
	Session message.SessionID
	Name    string
	Status  message.ResultStatus
	Text    string
}
type ToolResultPatch struct {
	Text string // 替换模型可见文本；不改 Result.Status。落盘发生在 Hook 之后：content 存改写后文本，原始完整输出存 rawBlob / artifacts
}
type AfterToolHook struct {
	Name string
	Run  func(context.Context, AfterToolInfo) (ToolResultPatch, error)
}
type EventHook struct {
	Name string
	Run  func(context.Context, session.Event) error
}

type Hooks struct {
	BeforeRequest       []BeforeRequestHook
	AfterTool           []AfterToolHook
	OnEvent             []EventHook
	StrictBeforeRequest bool // false（默认）：BeforeRequest 失败记诊断并忽略本次片段；true：失败否决本次请求并释放认领
}
