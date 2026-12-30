package session

import (
	"context"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"time"
)

type Route uint8

const (
	Prompt Route = iota + 1 // 仅空闲时启动新 Run；运行中提交明确拒绝
	Steer                   // 空闲等同 Prompt 启动；运行中进入 Steer 待投递队列
)

type Input struct {
	DraftRevision *uint64          // nil 不清草稿；非 nil 仅清除本次提交版本
	ID            message.PromptID // 必填，调用方生成；重新提交暂存项必须换新 ID
	Route         Route
	Target        message.RunID // Steer 运行中必填目标 Run；过期或与活动 Run 不符拒绝，不降级为新 Prompt
	Text          string
	Files         []message.Blob
	OriginInputID message.InputID // 暂存重发用原项的稳定身份；本次接纳分配新的 InputID
	Continue      bool            // true = 不追加用户消息、以当前历史续跑（仅空闲且历史非空时接受；「继续请求」唯一入口）
}
type Disposition string

const (
	Accepted Disposition = "accepted"
	Queued   Disposition = "queued"
	Handled  Disposition = "handled" // 本地命令已处理完成（或 NextPrompt 已转交，此时 Outcome 随对应模型输入跟踪）
	Rejected Disposition = "rejected"
)

type Outcome string

const (
	OutcomePending   Outcome = "pending"
	OutcomeCommitted Outcome = "committed" // 已提交到逻辑历史，不能退回
	OutcomeDurable   Outcome = "durable"   // 用户条目已同步，不代表发送
	OutcomeDelivered Outcome = "delivered" // 包含此输入的主请求正常完成；本地命令指本地处理完成
	OutcomeWithdrawn Outcome = "withdrawn"
	OutcomeRejected  Outcome = "rejected"
	OutcomeFailed    Outcome = "failed"
)

type Receipt struct {
	InputID     message.InputID // 有持久输入交接时返回
	ID          message.PromptID
	Disposition Disposition
	Run         message.RunID // 启动的 Run 或目标 Run；纯本地命令未启动模型时可为空
	Outcome     Outcome
	Reason      string           // Rejected / Failed 时给机器可读原因码 + 可展示说明，如 "run_active_use_steer"
	FollowUp    message.PromptID // 本地命令返回 NextPrompt 时由协调者代为提交的新输入 ID；无则为空
}

type StopPolicy uint8

const (
	Interrupt StopPolicy = iota + 1 // 停止当前 Run；未提交的模型输入 移入暂存
	Withdraw                        // 停止当前 Run；可撤回的未提交模型输入 汇总到 StopResult.Restored
)

type StopResult struct {
	RestoreID string  // 有可取回内容时非空；与 Snapshot.Restores 对应
	Restored  []Input // 仅 Withdraw 填充，按原队列顺序，每个 PromptID 最多出现一次
}

type RunOutcome string

const (
	RunCompleted RunOutcome = "completed"
	RunFailed    RunOutcome = "failed"
	RunStopped   RunOutcome = "stopped"
)

type RunResult struct {
	ID      message.RunID
	Outcome RunOutcome
	Reason  string // 如 "completed", "user_abort", "session_closed", "model_unavailable", "context_overflow"
}

type Response struct {
	RequestID string // 审批请求 ID
	Decision  string // "allow" | "deny"
}

type Control interface {
	CancelAdmission(context.Context, message.PromptID) error // 先于 Accepted/Queued 的取消，不接受 RunID
	Submit(context.Context, Input) (Receipt, error)
	Abort(context.Context, message.RunID, StopPolicy) (StopResult, error)
	Respond(context.Context, Response) error
	LookupInput(context.Context, message.PromptID) (Receipt, error)
	WaitRun(context.Context, message.RunID) (RunResult, error)
	WaitForSettled(context.Context) (Cursor, error) // 返回 settled 事件的观察游标
}
type ConfigRevision uint64
type ModelSelection struct{ Provider, Model, TargetID string }
type ApprovalMode string

const (
	ApprovalWrite     ApprovalMode = "write"
	ApprovalAlwaysAsk ApprovalMode = "always-ask"
	ApprovalYolo      ApprovalMode = "yolo"
)

type SavePoint struct {
	View            ViewID
	Synced          uint64
	MetaCASRevision uint64
}
type Verification struct {
	ID         string          // 会话内幂等键
	Target     message.EntryID // 原 unknown 工具结果，不是 CallID
	Conclusion string          // applied / not_applied / partial
	Text       string
}
type JobState string

const (
	JobStarting  JobState = "starting"
	JobUnknown   JobState = "unknown"  // 未能确认退出，不表示仍在运行或已终止
	JobResolved  JobState = "resolved" // 已明确核实，不改写原始状态
	JobRunning   JobState = "running"
	JobCompleted JobState = "completed"
	JobFailed    JobState = "failed"
	JobCanceled  JobState = "canceled"
)

type JobSummary struct {
	WorkspaceID string
	NeedsReview bool // 不能根据 PID 猜测执行或退出情况
	Service     bool // 显式授权的常驻服务，不计入 Run 等待集合
	OriginRun   message.RunID
	ID          message.JobID
	State       JobState
	Command     string // 脱敏后的命令摘要（展示用截断）
	OriginLeaf  message.EntryID
	StartedAt   time.Time
	ExitCode    *int
}

type JobOutput struct {
	From      uint64
	Truncated bool
	Cursor    uint64
	Text      string
	EOF       bool
	FullRef   *message.Blob
}
type JobControl interface {
	ResolveUnknown(ctx context.Context, id message.JobID, note string) error
	List(context.Context) ([]JobSummary, error)
	Cancel(context.Context, message.JobID) (JobSummary, error)
	ReadOutput(context.Context, message.JobID, uint64, int) (JobOutput, error)
}

type RestoreResolution struct {
	ToStaged bool               // true 时不改草稿；false 时提交用户确认的合并结果
	Draft    message.DraftState // Revision 是合并前读到的草稿修订
}

type Inbox interface {
	ResolveRestore(ctx context.Context, id string, resolution RestoreResolution) error
	CancelInput(ctx context.Context, id message.PromptID, toStaged bool) error
	RemoveStaged(context.Context, message.InputID) error
	SaveDraft(context.Context, message.DraftState) (uint64, error)
}

type ReloadScope uint8

const (
	ReloadConfig ReloadScope = iota + 1
	ReloadSkills
)

type ConfigControl interface {
	SetWorkspaceEnabled(ctx context.Context, expectedWorkspaceID string, enabled bool) (ConfigRevision, error)
	ConfirmTarget(ctx context.Context, expectedTargetID string) (ConfigRevision, error)
	ConfirmSummaryTarget(ctx context.Context, expectedTargetID string) (ConfigRevision, error)
	SetModel(context.Context, ModelSelection) (ConfigRevision, error)
	SetThinking(context.Context, model.ThinkingConfig) (ConfigRevision, error)
	SetApprovalMode(context.Context, ApprovalMode) (ConfigRevision, error)
	Reload(context.Context, ReloadScope) (ConfigRevision, error)
}
