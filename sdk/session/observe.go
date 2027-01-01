package session

import (
	"context"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"time"
)

type Cursor struct {
	Instance string
	Seq      uint64
}
type ViewID struct {
	Instance, Generation string
	PathEpoch, Revision  uint64
	Leaf                 message.EntryID
}
type Stamp struct {
	View    ViewID
	Session message.SessionID
	At      Cursor
	// At.Instance 必须等于 View.Instance，路径代次取 View.PathEpoch。
	Run     message.RunID
	Prompt  message.PromptID
	Turn    uint64
	Attempt uint64
	Batch   uint64
}
type Interaction struct {
	Source    string // 工具来源
	Mode      ApprovalMode
	Service   bool // 常驻并行风险必须单独明示
	ID        string
	Kind      string // 精简核心固定 "approval"；保留扩展类型字段
	Body      string // 展示摘要：工具名、最终参数关键字段与影响（非敏感信息）
	ExpiresAt time.Time
}
type Card struct {
	Key, Kind, Status, Preview string
	Entry                      message.EntryID
	Batch                      uint64
	Ordinal                    int // 与 tool.Invocation.Ordinal 同型
}
type RunState string

const (
	StateIdle     RunState = "idle"
	StateRunning  RunState = "running"
	StateWaiting  RunState = "waiting"
	StateStopping RunState = "stopping"
	StateClosed   RunState = "closed"
)

type ContextUsage struct {
	InputTokens  int64 // 最近一次请求的输入 token
	OutputTokens int64 // 最近一次请求的输出 token（上下文浮层第 3 行）
	WindowTokens int64
	Known        bool
	Estimated    bool
}
type PendingInput struct {
	Route   Route
	Receipt Receipt
	Text    string
	Files   []message.Blob
	Claimed bool
}
type StreamPreview struct {
	Run           message.RunID
	Turn, Attempt uint64
	Block         int
	Kind, Text    string // 累积完整展示文本，不含 Opaque
	Version       uint64 // 只在该流的该块内比较
}
type Snapshot struct {
	Admitting                           []message.PromptID // 已预占但尚无接纳决定，含首个 Prompt
	View                                ViewID             // 与 Stamp.View 在同一串行点捕获
	WorkspaceID                         string
	WorkspaceEnabled                    bool
	WorkspaceSavedEnabled               bool // Meta 偏好，不证明本次授权
	RevocationPending                   bool
	SummaryTargetID                     string
	SummaryTargetConfirmed              bool
	ApprovalFloor                       ApprovalMode
	TargetID                            string
	TargetConfirmed                     bool
	TargetChanged                       bool // 曾经确认过目标且与当前目标不同（首次未确认=false）
	CompactID                           string
	FailedStreams                       []StreamPreview   // 未完成预览，仅当前实例
	PendingJobs                         []message.EntryID // 已记录、主请求尚未确认的作业结果
	CWD                                 string
	ReadOnly                            bool
	Model                               ModelSelection
	Thinking                            model.ThinkingConfig
	ApprovalMode                        ApprovalMode
	ConfigRevision                      ConfigRevision
	SkillDiagnostics                    []string // Skill 索引解析诊断（来源: 路径: 错误）；无诊断为 nil
	Draft                               message.DraftState
	Restores                            []message.RestoreBatch
	Streams                             []StreamPreview
	SaveErr                             string
	Compacting                          bool
	Stamp                               Stamp
	Leaf                                message.EntryID
	Revision, Verified, Written, Synced uint64
	State                               RunState
	LastRun                             *RunResult
	Active                              []Card
	Pending                             []PendingInput
	Staged                              []message.StagedInput
	Questions                           []Interaction // 当前仍有效的待答审批
	Jobs                                []JobSummary  // 本会话后台 Shell 作业快照（与 Jobs().List 同源，供重连补齐）
	Context                             ContextUsage
	Usage                               model.Usage // 按 Attempt 去重累计的会话用量；未知项为 nil
}
type EventKind string

const (
	EventConfig      EventKind = "config"
	EventReference   EventKind = "reference"
	EventInbox       EventKind = "inbox"
	EventView        EventKind = "view"
	EventInput       EventKind = "input"
	EventRun         EventKind = "run"
	EventMessage     EventKind = "message"
	EventTool        EventKind = "tool"
	EventJobs        EventKind = "jobs" // 后台 Shell 作业状态变化与终态结果
	EventInteraction EventKind = "interaction"
	EventHistory     EventKind = "history" // 含新增历史条目摘要与 Written/Synced/保存失败状态
	EventSettled     EventKind = "settled"
)

type EventPayload interface{ eventPayload() }
type Event struct {
	Stamp   Stamp
	Kind    EventKind
	Payload EventPayload
}

// 事件载荷具体类型：宿主按 Kind 做类型断言；新增 Kind 时同时新增载荷类型
type InputEvent struct { // EventInput
	Receipt Receipt
}
type RunEvent struct { // EventRun
	State  RunState
	Result *RunResult // 终态时非空
}
type MessageEvent struct { // EventMessage
	Version  uint64 // 与 StreamPreview.Version 同域；终态封口
	Entry    message.EntryID
	Block    int
	Kind     string           // "text" | "reasoning"
	Fragment string           // 增量片段（可合并）
	Final    *message.Message // 终态完整消息（已剥离 Opaque）
}
type ToolEvent struct { // EventTool
	Card   Card
	Result *message.Result // 槽终态时非空
}
type JobEvent struct { // EventJobs
	Job           JobSummary // 作业当前状态快照；失联时 State=unknown，核实后为 resolved，与真实退出分别呈现
	CompletionSeq uint64     // 终态结果的完成序号，与 note(job_result) 条目的 completionSeq 同值；非终态为 0
}
type InteractionEvent struct { // EventInteraction
	Interaction Interaction
	Resolved    bool // true = 已答 / 已撤销 / 已过期
}

// 带 Stamp 的不可合并失效通知；从 Snapshot 同一串行点恢复。
type ConfigEvent struct {
	Revision         ConfigRevision
	SkillDiagnostics []string // 本次配置提交后的 Skill 索引解析诊断；无诊断为 nil
}
type InboxEvent struct{ DraftRevision uint64 }
type ViewEvent struct{ Reason string } // navigate / compact / save_error / workspace_changed / target_changed
type ReferenceEvent struct {
	RequestID string // 审批请求或撤销引用必填，过期不可再答
	Original  EventKind
	Entry     message.EntryID // 历史型事件；空则按 Snapshot 恢复当前状态
}

func (ReferenceEvent) eventPayload() {}

type HistoryEvent struct { // EventHistory
	EntryID, ParentID message.EntryID
	Type              string // "message" | "job" | "compaction" | "meta_change" | "note" | "exec_start"
	Revision          uint64
	Written           uint64
	Verified          uint64
	Synced            uint64
	SaveErr           string
	Preview           string
}
type SettledEvent struct { // EventSettled
	LastInput message.PromptID
	Cursor    Cursor
}

func (InputEvent) eventPayload()       {}
func (RunEvent) eventPayload()         {}
func (MessageEvent) eventPayload()     {}
func (ToolEvent) eventPayload()        {}
func (JobEvent) eventPayload()         {}
func (InteractionEvent) eventPayload() {}
func (HistoryEvent) eventPayload()     {}
func (SettledEvent) eventPayload()     {}
func (ConfigEvent) eventPayload()      {}
func (InboxEvent) eventPayload()       {}
func (ViewEvent) eventPayload()        {}

type Subscription interface {
	Next(context.Context) (Event, error) // 只允许单消费者调用；Close 解除阻塞
	Close() error
}
type HistoryItem struct {
	InputID                         message.InputID // 仅真实用户输入有值
	At                              time.Time       // 日志时间戳，不用于推断拓扑
	EvidenceTarget                  message.EntryID // 私有迟到证据指向的唯一原结果
	Verification                    *Verification   // 仅核实 note 非空，目标由 Target 决定
	Advance                         bool
	Synthetic                       bool // 崩溃修复补写的 unknown 结果
	Batch                           uint64
	Ordinal                         int  // 仅工具结果有意义
	CanNavigate, CanBranch, CanFork bool // 对捕获前缀的结构校验结果；提交时重验
	ID                              message.EntryID
	ParentID                        message.EntryID
	Type                            string           // "message" | "job" | "compaction" | "meta_change" | "note" | "exec_start"
	Message                         *message.Message // 展示投影（已剥离 Opaque）；非消息条目可为空并用 Summary 描述
	Summary                         string
	Command                         string          // 仅 source=command 的本地命令记录原文（含 / 与参数）
	Source                          string          // 非消息来源标签（如 verification / job_result / late_evidence）
	ModelVisible                    bool            // 仅 job_result 且 true 时进入模型 user 文本投影
	JobID                           message.JobID   // 仅 job_result note 关联的后台作业 ID
	ExitCode                        *int            // 仅 job_result note 关联的真实退出码
	CoversUpTo                      message.EntryID // compaction 覆盖的最后一条路径条目
	Children                        int             // 子节点数；>1 即分支点（Branch / Fork 选择器据此标出可切点）
	OnPath                          bool            // 是否在当前叶回溯链上
}
type Page struct {
	View     ViewID // 首次捕获的前缀，后续页不变
	Entries  []HistoryItem
	Next     string // 空表示末页；分页令牌绑定 instance、pathEpoch、Generation、固定前缀 Revision 和最后条目
	Revision uint64
}
type Observer interface {
	HistoryEntry(ctx context.Context, view ViewID, id message.EntryID) (HistoryItem, error)
	Snapshot(context.Context) (Snapshot, error)
	Subscribe(context.Context, Cursor) (Subscription, error)
	HistoryPage(context.Context, string, int) (Page, error)
	SnapshotPage(ctx context.Context, limit int) (Snapshot, Page, error)
}
