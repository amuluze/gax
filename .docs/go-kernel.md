# gax Go 内核设计

适用范围：`github.com/amu/gax`，Go 1.26，行为基线 [架构 v3.1](architecture.md)。本文是拟议接口和实现约束，不代表仓库已有这些包。代码块按首行路径分包，可独立做类型检查；只列对并发、可替换性或兼容性有影响的签名，不是生成空包的清单。

**核心决定：会话协调者独占写权限，Agent Loop 独占执行进度，日志写者独占文件。** 三者通过有身份的值交接。模型、工具、窗口都不能拿到一个可任意修改的 `*AgentSession`。实现一次工具调用不需要先引入数据库、RPC 服务或桌面事件循环。

## 1. 包边界与装配

```mermaid
flowchart TD
    Hosts[desktop / print / rpc] --> SDK[sdk]
    SDK --> Coding[internal/coding]
    SDK --> Adapters[provider / tools / shell / task / store]
    Coding --> Agent[internal/agent]
    Coding --> Tree[internal/history]
    Coding --> Policy[inputs / modes / recovery / jobs]
    Coding --> Build[internal/prompt]
    Agent --> AI[internal/ai]
    Agent --> Batch[internal/batch]
    AI --> Model[sdk/model]
    Batch --> Tool[sdk/tool]
    Tree --> Journal[sdk/journal]
    Coding --> Session[sdk/session]
    Model --> Msg[sdk/message]
    Tool --> Msg
    Session --> Msg
```

箭头表示允许的导入方向，省略标准库与适配器实现端口的边。`sdk` 是唯一装配根，直接构造具体适配器并注入内核，不另设通用服务容器。宿主只引用公开包。包名按问题划分，不为每个状态拆包。

| 边界 | 所有者与最小依赖 | 禁止的反向依赖 |
|---|---|---|
| `sdk/message` | 模型与工具共享的内容值、引用、调用标识 | 不携带 Session、传输连接、UI 控件或数据库句柄 |
| `sdk/session` | 面向宿主的会话控制、观测、树操作；由 `coding` 实现 | 不引用 `internal`、`sdk` 根包或具体存储 |
| `sdk/model`、`sdk/tool`、`sdk/journal` | 嵌入者可实现的流、工具与存储端口 | 不依赖具体厂商、内建工具及文件格式适配器 |
| `internal/agent` | 当前循环的局部消息、Turn/Attempt 进度；依赖调用侧定义的 Prepare、Invoke、Dispatch、Yield 端口 | 不导入 `coding`、目录发现、配置文件、会话树或具体 Provider |
| `internal/coding` | 接纳、会话状态、生命周期、事件序号；编排模式、恢复与路径重建 | 不解析 SSE、编辑补丁或 JSONL 字节；不调用窗口 |
| `internal/history` 与 `internal/store` | 前者管树索引、切点、模型投影；后者实现日志、租约与对象发布 | 文件写者不判定 Run 结束；历史引擎不启动模型 |
| `internal/task`、`internal/jobs` | 子代理工厂由装配层注入；JobManager 只持目标地址、结果与通知端口 | 子会话不共享父协调者的可变状态，不反向导入装配根 |

**构建约束**：`cmd/gax` 的平台入口选择桌面或无窗口启动；无窗口构建的传递依赖中不能出现 Viva、窗口绑定与用户 PTY 视图。Agent Shell 自己的 PTY 后端仍可用。Viva 初始化和主线程策略只在桌面入口处理。`go.mod` 里的间接依赖不是内核 API；SQLite 不是打开会话的前置条件。

**装配顺序**：Runtime 建立连接池、资源限额、目录快照和作业路由 → `Open` 规范化工作区并确认访问范围 → 打开日志并取得所需租约 → 校验历史和恢复资格 → 恢复模型选择、模式、规则和内容保护 → 创建工具视图、Prompt Builder、子任务端口 → 注册投递地址并发布会话。失败按逆序释放，不能发布半初始化句柄。打开历史不要求登录模型；仅查看不启动项目脚本、工具进程、扩展副作用或修复写入。

### 1.1 公开装配入口

`sdk.New(ctx context.Context, options sdk.Options) (sdk.Runtime, error)` 创建独立 Runtime。注册表在构建时复制，资源按需获取；`Open` 的 ctx 只控制打开阶段，返回后实例不再依附调用方。空 Resume 表示新建，非空只打开给定身份；找不到目标不能自动建空会话。调用方可指定内存仓库和离线 Provider，走与桌面相同的执行循环。

```go
// sdk/runtime.go
package sdk

import (
    "context"
    "github.com/amu/gax/sdk/journal"
    "github.com/amu/gax/sdk/message"
    "github.com/amu/gax/sdk/model"
    "github.com/amu/gax/sdk/session"
    "github.com/amu/gax/sdk/tool"
)

type Options struct {
    Store journal.Store
    Providers map[string]model.Provider
    Tools []tool.Registration
}
type OpenOptions struct {
    CWD string
    Resume message.SessionID
    ReadOnly bool
    Interactive bool
    Model string
    AllowedTools []string
}
type Runtime interface {
    Open(context.Context, OpenOptions) (session.Session, error)
    Close(context.Context) error
}
```

`AllowedTools == nil` 采用有效配置，显式空列表则禁用所有模型工具；两者都不能扩大上级授权。`Interactive` 仅表示宿主能提供交互应答，不是默认批准。禁用交互时必须在等待前返回明确拒绝。只读句柄不创建可执行 Run，关闭也不向历史追加记录。注入的共享 Provider 必须支持并发调用，连接状态不得跨会话串用；工具通过工厂按会话生成。

## 2. 值、身份和所有权

```go
// sdk/message/message.go
package message

type SessionID string
type EntryID string
type RunID string
type PromptID string
type JobID string
type CallID string

type Blob struct {
    ID, MediaType string
    Size int64
}

type Call struct {
    ID CallID
    Name string
    Arguments string
}

type Part interface { isPart() }
type Text string
type Attachment struct { Ref Blob }
type Scope struct {
    Provider, Protocol, Model, Endpoint, Account string // Account 为凭据身份引用，不是原始凭据
}
type Opaque struct {
    Scope Scope
    Kind string
    Data []byte
}
type ResultStatus string
const (
    ResultOK ResultStatus = "ok"
    ResultError ResultStatus = "error"
    ResultDenied ResultStatus = "denied"
    ResultSkipped ResultStatus = "skipped"
    ResultCanceled ResultStatus = "canceled"
    ResultUnknown ResultStatus = "unknown"
)
type Result struct {
    For CallID
    Status ResultStatus
    Text string
    Artifacts []Blob
}
func (Text) isPart() {}
func (Attachment) isPart() {}
func (Opaque) isPart() {}
func (Call) isPart() {}
func (Result) isPart() {}

type Message struct {
    Role string
    Parts []Part
}
```

- `Message` 是可携带的语义投影，不是日志线格式。只接受已知非空值类型；构造边界校验角色与块的组合。`Call` 是助手块，`Result` 关联调用；工具输出按类型保留结构化明细和原始证据，不能从卡片文字反推。原生推理签名、续接信息和不可转发字段由对应适配器封装为 `Opaque`：`Scope` 绑定 Provider、协议、模型、端点与凭据身份引用，只由同范围适配器解释；不出现在模型正文、工具输入、公开日志或导出中，跨模型转发前必须重编码；适配器无法表达必要语义时在调用前返回不支持，不能降级成普通文本。
- 公开标识均不透明，不解析前缀、长度或时间。`EntryID` 只在会话内唯一；Fork 可以保留路径条目 ID。调用主键是 `(session, run, loopEpoch, turn, batch, ordinal)`，厂商 `CallID` 只用于该消息的协议配对。批内重复且无法区分的 ID 在执行前报协议错误，不随意合并。重试 Attempt 不是重做工具的授权。
- `sessionId` 是持久身份，`instance` 是每次打开的实例代次，`pathEpoch` 在切叶或重写路径时递增，`loopEpoch` 在每次启动 Loop 时递增。日常追加只改变 `revision`，不会让同一路径的后台结果失效。换模型、重载工具与修改权限各有独立版本，不用一个全局版本取消所有工作。
- 调用者在同步调用期间不得并发改入参。跨越异步边界时，接收者只保留已取得所有权的值；外部传入的可变切片在留存前复制，内部已冻结块按引用共享。只读约定不能保护导出的 Go slice：跨到不受控扩展、宿主时复制可变容器或用迭代器。大对象传受范围检查的 `Blob`，不复制历史全文或在事件中广播原始字节。

## 3. 宿主契约

架构文档中的 `AgentSession` 职责由 `coding` 的会话协调者承担；宿主只持有 `session.Session` 句柄与下述窄接口。会话句柄绑定一个打开实例，不随焦点变化重定向；新身份由新句柄承载，宿主在新句柄发布成功后再交换观察对象。RPC 的当前会话是连接本地的映射，旧命令不能命中新目标。

```go
// sdk/session/session.go
package session

import (
    "context"
    "io"
    "github.com/amu/gax/sdk/message"
)

type Route uint8
const (
    Prompt Route = iota + 1
    Steer
    Aside
    FollowUp
    AbortAndPrompt
)

type Input struct {
    ID message.PromptID
    Route Route
    // Target is required for operations aimed at a particular running task.
    Target message.RunID
    Text string
    Files []message.Blob
}
type Disposition string
const (
    Accepted Disposition = "accepted"
    Queued Disposition = "queued"
    Handled Disposition = "handled"
    Rejected Disposition = "rejected"
)
type Outcome string
const (
    OutcomePending Outcome = "pending"
    OutcomeDelivered Outcome = "delivered"
    OutcomeWithdrawn Outcome = "withdrawn"
    OutcomeRejected Outcome = "rejected"
    OutcomeFailed Outcome = "failed"
)
type Receipt struct {
    ID message.PromptID
    Disposition Disposition
    Run message.RunID
    Outcome Outcome
    Reason string
}
type StopPolicy uint8
const (
    Interrupt StopPolicy = iota + 1
    Withdraw
    DeliverQueued
)
type StopResult struct { Restored []Input }
type RunOutcome string
const (
    RunCompleted RunOutcome = "completed"
    RunFailed RunOutcome = "failed"
    RunStopped RunOutcome = "stopped"
    RunClosed RunOutcome = "closed"
)
type RunResult struct {
    ID message.RunID
    Outcome RunOutcome
    Reason string
}
type Response struct {
    RequestID string
    Decision string
    Body string
}

type Control interface {
    Submit(context.Context, Input) (Receipt, error)
    Abort(context.Context, message.RunID, StopPolicy) (StopResult, error)
    Respond(context.Context, Response) error
    LookupInput(context.Context, message.PromptID) (Receipt, error)
    WaitRun(context.Context, message.RunID) (RunResult, error)
    WaitForRunEnd(context.Context) error
    WaitForSettled(context.Context) error
}

type Cut struct {
    Revision uint64
    Entry message.EntryID
    Block *int
}
type Draft struct {
    Text string
    Files []message.Blob
}
type Tree interface {
    Navigate(context.Context, Cut) (Draft, error)
    Branch(context.Context, Cut) (Session, Draft, error)
    Fork(context.Context, *Cut) (Session, error)
}

type ConfigRevision uint64
type ModelSelection struct { Provider, Model, Role string }
type ThinkingLevel string
type ModeName string
type ReloadScope uint8
const (
    ReloadTools ReloadScope = iota + 1
    ReloadConfig
    ReloadExtensions
)
type ConfigControl interface {
    SetModel(context.Context, ModelSelection) (ConfigRevision, error)
    SetThinking(context.Context, ThinkingLevel) (ConfigRevision, error)
    SetMode(context.Context, ModeName) (ConfigRevision, error)
    Reload(context.Context, ReloadScope) (ConfigRevision, error)
}

type CompactRequest struct {
    Run message.RunID
    Reason string
}
type CompactReceipt struct {
    Entry message.EntryID
    Revision uint64
}
type ExportRequest struct {
    Format string
    IncludeBlobs bool
}
type ExportResult struct {
    Entries int
    Lossy []string
}
type HistoryControl interface {
    Compact(context.Context, CompactRequest) (CompactReceipt, error)
    Export(context.Context, ExportRequest) (ExportResult, error)
}

type JobQuery struct { Run message.RunID }
type JobState string
type JobSummary struct {
    ID message.JobID
    State JobState
}
type JobAction string
type JobControl interface {
    List(context.Context, JobQuery) ([]JobSummary, error)
    Control(context.Context, message.JobID, JobAction) (JobSummary, error)
}
type AgentRef struct {
    Root, Parent, Session message.SessionID
}
type AgentState string
type AgentSummary struct {
    Ref AgentRef
    State AgentState
}
type AgentAction string
type AgentControl interface {
    List(context.Context, AgentRef) ([]AgentSummary, error)
    Control(context.Context, AgentRef, AgentAction) (AgentSummary, error)
}

type Session interface {
    ID() message.SessionID
    Control() Control
    Tree() Tree
    Observer() Observer
    Config() ConfigControl
    History() HistoryControl
    Jobs() JobControl
    Agents() AgentControl
    PutAttachment(context.Context, string, io.Reader) (message.Blob, error)
    OpenAttachment(context.Context, message.Blob) (io.ReadCloser, error)
    BeginDispose()
    Close(context.Context) error
}
```

宿主以媒体类型和字节流调用 `PutAttachment`，限制单件大小与会话配额，确认发布后才能加入输入；取消不返回半个引用。读取时按该实例可见的引用集合校验，调用方负责关闭流。文件名、内容摘要和媒体类型本身都不是访问授权。

### 3.1 方法的生效点

| 入口 | 生效与返回 | 竞态及错误 |
|---|---|---|
| `Submit` | 协调者接纳并登记 `PromptID` 时归会话所有；返回接纳/排队/本地已处理，不等模型。首回执只填接纳 `Disposition`，`Outcome` 为 `OutcomePending`；处理终态经事件与 `LookupInput` 返回。尚无 Run 时 `Receipt.Run` 为空 | 空路由拒绝。指向活动 Run 的动作校验目标，过期不降级成新 Prompt。`AbortAndPrompt` 先登记替换意图，旧 Run 清理完成后再投递；清理失败报告该输入失败 |
| `Abort` | 必须指定活动 Run 和一种策略；首次生效时冻结处置方案，等清理和输入归还后返回 | 同目标同策略并发等待同一结果，冲突策略拒绝。撤回结果按输入 ID 合并，不能因重复读取而产生两份草稿 |
| `Respond` | 只接受仍有效的一次性请求；绑定实例、路径、调用、最终参数版本与授权通道 | 过期、已回答或无权均不生效；主任务在等此应答时该入口仍可用 |
| `WaitRun(id)` | gax 专用：只看指定 Run 的已发布终态，后继 Run 不延迟返回 | 终态按有界缓存保留，已淘汰明确报结果不可用；不能返回另一个 Run 的结果 |
| `WaitForRunEnd` | 先等执行空闲，再确认无活动 Run；紧接着有后继 Run 就继续等 | 不是等待指定 ID，也不保证所有宿主回调已刷新。释放时解除等待并报告关闭，不合成成功结果 |
| `WaitForSettled` | 无活动 Run、接纳交接、收尾回调、可投递消息或计划续跑；对应结果事件已入观察序列 | 不等纯观察者消费、被动服务退出或磁盘同步；返回后仍可能有新提交 |
| `Navigate / Branch / Fork` | `Cut.Revision` 必须匹配；`Block` 仅用于支持块切点的导航。`Fork(nil)` 是整树，定点 Fork 包含目标；Branch 只接受用户请求 | Hook 否决、路径改变、附件复制失败，不切换观察对象。新会话交给调用者管理，源句柄保持绑定，旧路径的作业不迁移 |

**接纳与超时**：每个实例按 `PromptID` 保留在途和近期完成收据。相同 ID、相同内容与路由返回原收据；内容不同报冲突。接纳前取消不留工作，接纳后取消调用方等待不传播到 Run。以接纳票据的单次状态转换裁决取消与接纳，不能用一次 `select` 随机决定已提交操作是否存在。远端断线且未收到回执时先查原 ID，超出保留期返回未知，不能宣称跨进程恰好一次。`prompt_result` 对应单次输入处理，不以 Run 终态复制给所有输入。

**控制面其余操作**：模型、思考等级、模式和重载经 `Config()`；压缩和导出经 `History()`；Job 与 Agent 控制经 `Jobs()` / `Agents()`。设置请求携带预期配置代次，生效后返回新版本。历史分页令牌绑定会话、路径选择、修订与最后一个条目，修订失效返回刷新要求。RPC、斜杠命令和窗口动作都在边界转换为同一操作，内核不解析 UI 文案。`Session` 只提供句柄与上述窄接口访问器，不把所有控制方法铺在同一个接口上。

**错误契约**：调用前置条件或通信失败用 `error`；支持 `errors.Is` 判断 `context.Canceled`、`context.DeadlineExceeded` 和稳定类别 `Closed / Busy / Stale / Conflict / Gap / ReadOnly / Unsupported / OutcomeUnknown`。错误可携带动作、相关 ID 和可公开原因，不传原始凭据。已接纳工作的失败经输入结果、工具结果或运行结果报告。审批拒绝是工具结果，等待超时不是任务失败。

## 4. 模型与工具端口

```go
// sdk/model/provider.go
package model

import (
    "context"
    "time"
    "github.com/amu/gax/sdk/message"
)

type ToolSpec struct { Name, Description, Schema string }
type ToolChoice struct { Mode, Name string } // auto / required / named
type Request struct {
    Model string
    System []string
    History []message.Message
    Tools []ToolSpec
    ToolChoice ToolChoice
    MaxOutput int
    Attempt int
    Deadline time.Time
}
type Usage struct { Input, Output, CacheRead, CacheWrite *int64 }
type StopReason string
const (
    StopEnd StopReason = "end"
    StopToolCalls StopReason = "tool_calls"
    StopLength StopReason = "length"
    StopError StopReason = "error"
    StopCanceled StopReason = "canceled"
    StopPaused StopReason = "paused"
)
type ErrorCategory string
const (
    ErrorConnection ErrorCategory = "connection"
    ErrorRateLimited ErrorCategory = "rate_limited"
    ErrorQuota ErrorCategory = "quota"
    ErrorAuth ErrorCategory = "auth"
    ErrorModelUnavailable ErrorCategory = "model_unavailable"
    ErrorContextOverflow ErrorCategory = "context_overflow"
    ErrorProtocol ErrorCategory = "protocol"
    ErrorUnsafeReplay ErrorCategory = "unsafe_replay"
    ErrorUnsupported ErrorCategory = "unsupported"
)
type Error struct {
    Category ErrorCategory
    RetryAfter time.Duration
    Replayable bool
    Attempts int
    Temporary bool
    Usage *Usage
    Partial *message.Message
    Cause error
}
func (e *Error) Error() string {
    if e.Cause != nil { return string(e.Category) + ": " + e.Cause.Error() }
    return string(e.Category)
}
func (e *Error) Unwrap() error { return e.Cause }

type Final struct {
    Assistant message.Message
    Stop StopReason
    Usage Usage
    Attempts int
}
type Delta struct {
    Block int
    Kind, Fragment string
}
type Provider interface {
    Generate(context.Context, Request, func(Delta) error) (Final, error)
}
```

- 一次 `Generate` 只产生一个终结结果，单生产者顺序调用回调，返回即为终结。不得返回后继续回调。回调出错取消读取并返回原因；取消必须能唤醒阻塞读和受背压的写。`Final` 由同一尝试收集，成功时替代预览；错误时可携带已知用量与部分内容，但不得派发残缺调用。`nil` 计数表示未知，不能当零。
- `internal/ai` 在外层领取逻辑请求的 Attempt 总预算，把剩余额度通过 `Request.Deadline` 和调用次数交给适配器；适配器可在尚无不可重放输出时做有限协议降级（例如 WebSocket → SSE），并用 `Final.Attempts` / `Error.Attempts` 报告实际出网次数，下层不得重置预算。厂商 SDK 的隐式重试要关闭或纳入同一预算。适配器通过构造时注入的受限连接和凭据解析能力工作；`Request` 不传授权原值。每个适配器按端点、账号、协议、历史前缀取得独立续接租约，只有被接受的最终响应可推进续接状态。中途不确定则废弃租约。
- Provider 错误用 `model.Error` 分类：`Replayable=false`、已存在 `Partial` 内容或已执行工具时不得自动重放；`ErrorContextOverflow` 走压缩或允许的上下文扩展而非网络退避；`ErrorRateLimited` / `ErrorAuth` / `ErrorModelUnavailable` 交 TurnRecovery 决定退避、身份轮换或角色回退；未知归类按 `ErrorUnsafeReplay` 保守处理。错误携带的 `Usage` 按原尝试去重累计。
- `Request` 表示公有语义面，包含实际模型、工具选择、工具集合、输出与预算信息；原生协议选项、推理与多模态细节由能力协商的适配器持有，不能靠把原始 JSON 混进正文来补。无法表示必要字段时在调用前返回 `ErrorUnsupported`。切换模型从当前路径重新编码，不把旧模型的 `Opaque` 续接对象塞给新模型。

```go
// sdk/tool/tool.go
package tool

import (
    "context"
    "github.com/amu/gax/sdk/message"
)

type Effect uint8
const (
    Read Effect = iota + 1
    Write
    Exec
)
type Resource struct {
    Kind string // "path", "shell", "object", ...
    Key string
}
type Earlier struct {
    Ordinal int
    Call message.Call
    Effect Effect
    Resources []Resource
}
type Invocation struct {
    Call message.Call
    CWD string
    Ordinal int
    Resources []Resource
}
type Progress struct { Summary string; Output *message.Blob }
type Approval struct {
    NeedsConfirm bool // 强制询问；模式不能放宽，仍受显式拒绝约束
}
type Availability struct {
    Requires []string // 宿主能力标识
    Platforms []string // 空表示全平台
}
type Concurrency struct { Limit int } // 0 用 Runtime 默认；1 为串行
type Presentation struct {
    Route string // top / command / eval / on-demand
    Name string
    Schema string
    EvalNamespace string
}
type Registration struct {
    Name, Version, Description, Schema, Source string
    Effect Effect
    Approval Approval
    Availability Availability
    Concurrency Concurrency
    Presentations []Presentation
    Resources func(message.Call) ([]Resource, error)
    New func(message.SessionID) (Tool, error)
}
type Tool interface {
    DependsOn(Invocation, Earlier) bool
    Execute(context.Context, Invocation, func(Progress) error) (message.Result, error)
}
```

`Tool` 是已实例化的执行能力，不等于模型看到的 Schema。`Registration` 的 `Source`、`Approval`、`Availability`、`Concurrency`、`Presentations` 对应架构 §6.1 的注册元数据：Selection 按角色、模式、设置和平台过滤，Presentation 按模型能力把同一工具映射为顶层工具、命令、Eval 命名空间或按需入口；`Presentations` 为空表示沿用 `Schema` 的顶层入口。`Resources` 在最终参数上解析规范化资源键（路径、持久 Shell、对象等）；为空或返回错误表示范围未知，调度器缓存每槽结果并按 `Kind+Key` 索引比较前序，只有自定义谓词无法由资源解释时才调用 `DependsOn`。`DependsOn` 是快速纯判定，由调度器逐个传入较早调用；不让插件持有其他工具的完成 channel。内置强制依赖不能被外部工具的 `false` 消除。不可解析资源范围时使用保守依赖。`Execute` 只在参数冻结、授权有效且依赖满足后运行；正常业务错误用失败结果，适配器失联用 `error`，执行器据实际进度补齐唯一结果，不把连接失败等价为“没执行”。

### 4.1 调用批次的实现约束

1. 创建逐槽记录，标记 `declared → prepared → waiting → running → terminal`。拒绝、取消、跳过可从执行前直接到终态。先做参数转换与校验，影响基于最终参数；尚未准备好的前序不能被当成无影响。对每项只引用前序索引，不复制整批参数。`Resources` 按 `Kind+Key` 建索引，未解析或未知范围保守等待；只有自定义谓词才需要遍历前序。
2. 调度者只把就绪槽交给有界执行器，审批、依赖、等待子调用的父项不占同一稀缺名额。约束有方向；跨批次共享文件仍需写前复核版本。审批等待期间参数、权限或工具实现改变时撤销旧批准，不将旧调用发给同名替代品。
3. 槽终结立即释放依赖并产生完成事件；另有 `nextPublish` 从 0 开始，仅连续终态的前缀进入历史。模型收到全部有序结果后才能开始依赖该批的请求。取消后中断尚未开始的项，已开始的工具按完成、确认取消、转后台、结果未知分别处理。后台化转移进程所有权，不再执行命令。
4. 例：A 写 a，B 写 b，C 读 a，预先判定 B 与 A 无关。B 先完成时 UI 显示 B 结束、历史仍待 A；A 失败后 C 可检查 a 当前内容。发布 A 失败和 B 成功，随后发布 C 的实际结果。不能按 A 的失败推断其未修改文件。

## 5. goroutine 所有权与消息交接

原则是**一个可变事实只有一个写者**，不要求所有操作在一条 goroutine 串行执行。以下为会话活动时的逻辑执行者；空闲时不保留模型流或轮询定时器。

| 执行者 | 独占状态 | 接收与交还 |
|---|---|---|
| Runtime 注册与资源管理 | 已打开实例、创建中的保留项、共享执行额度、服务租约 | 短锁保护注册与计数；锁内不做 I/O、调用用户代码、等待会话或向阻塞通道发送 |
| 每个活动会话一个协调者 | 接纳票据、队列、Run、epoch、模式、活动叶、历史内存索引、事件序号 | 接收用户意图和完成消息；输出不可变视图与执行指令。不能同步等待模型、工具、Hook、写盘或弹窗 |
| 每个会话至多一个主 Loop | 当前轮请求、局部上下文、工具槽和连续发布位置 | 按边界向协调者申请输入与快照，发回消息或让出原因。不直接推进叶或决定 Run 终态 |
| 每个活动 Attempt 一个流读取者 | 解码器、增量合并、临时参数、推测工作 | 顺序产生增量与唯一最终结果；结束时释放连接。可直接在 Loop 调用栈读取，不强制再开 goroutine |
| 有界工具与辅助工作执行器 | 各自一次调用；子会话、摘要、Advisor 使用独立预算 | 阻塞工作不占协调者。执行器按 Runtime 上限与会话配额调度，等待其他任务时归还可复用额度 |
| 每个可写日志一个串行写者 | 文件描述符、物理偏移、写入租约、已确认持久位置 | 从有界待写队列取操作，回报已写、已同步或失败。不能变更活动叶 |
| JobManager | 作业终态、分组窗口、结果认领 | 以地址投递，不持有会话锁等待确认；同一 Job 的投递竞争在管理器内裁决 |

### 5.1 控制面不能被数据面堵住

- 普通接纳队列有上限；满时在调用者上下文内等待或接纳前报 Busy。模型增量、进度与诊断使用独立有界通道，按消息和内容块合并；最终消息、工具结果与输入处置不能丢。对不可合并数据施加可取消的背压，不无限创建 goroutine 绕过限额。
- 取消通过独立的运行句柄按目标触发，首次记录停止原因与策略后再通知 Loop，不经过普通输入队列。交互应答按已注册请求槽定向送达；每槽只接受一次，数量受活动交互数限制。关闭入口广播停止接纳，绝不靠关闭多生产者仍可能写入的 channel 来叫醒等待者。
- 每个已接纳的异步操作在派发前登记完成位置。协调者优先处理已到达的停止、应答和完成，再限量处理普通命令，不能依赖随机 `select` 保证优先级。慢调用方离开后，容量一的回执槽或共享完成信号仍可结算，不反向堵住生产者。等待执行额度、写队列或回执时均有取消出口。
- 控制与数据分路不改变因果顺序：每个生产者将不可丢边界放入同一有序序列，终态带最后已发序号；先处理缺失前序，或由完整最终值替代明确可合并的预览。不能让结束通知越过前一项工具结果。协调者只提交已通过身份检查的结果。

**默认限额**（初始默认值；按压测调整时只集中修改 Runtime 配置与本表，不得各包私设静默默认值）：

| 项 | 默认 | 说明 |
|---|---|---|
| 会话接纳队列 | 32 组 | 满时在调用者上下文内等待或接纳前报 Busy |
| 事件订阅环 | 256 条且 ≤ 1 MiB / 订阅 | 超出或缺口报 Gap，重新抓取快照 |
| 会话事件历史环 | 1024 条且 ≤ 4 MiB | 慢消费者断开，不阻塞历史写入 |
| WaitRun 终态保留 | 256 个且 ≥ 15 分钟 / 实例 | 淘汰后明确报 OutcomeUnknown，不返回另一个 Run 的结果 |
| 日志写队列 | 8 MiB | 满时暂停新持久工作与新副作用，不阻塞控制通道 |
| 工具并发 | 每会话 8，Runtime 64 | 依赖未满足与等待审批的槽不占名额 |
| 逻辑请求尝试预算 | 3 次且 ≤ 120 秒 | Transport 与 Provider 共用，下层不能重置 |
| 后台结果暂扣窗口 | 5–60 秒 | 计算规则见架构 §7.1 |

### 5.2 迟到结果的判定

| 来源 | 必须匹配 | 不匹配时 |
|---|---|---|
| 模型增量或完成 | 实例、Run、Loop、Turn、Attempt | 不进入当前正文；已知成本按原尝试去重，释放旧资源 |
| 工具结果 | 原批次和槽；开始前再验工具及授权版本 | 已发生的副作用仍保留原路径证据，不能投给新调用或假装回滚 |
| 压缩、切点、模型交接 | 实例、路径、预期叶与相关配置代次 | 放弃候选；仍需要时用新快照重新规划，不能覆盖之后的用户选择 |
| 后台结果 | 目标实例、路径、交付 ID 与持有策略；不要求原 Loop 仍活跃 | 路径变更则附原路径或标记未送达；用户停止后只保留结果，不复活旧 Run |
| 写入回执 | 所属日志、租约代次、文件代次、预期尾位置 | 不推进新文件的保存标记；核对旧写入，不能按新路径重试 |

### 5.3 工作交接和关停

以“模型派发后台任务后立即让出”为例。作业开始前先登记目标与唤醒责任。即使任务同步完成，协调者也不会在结果尚未进入可投递队列时误报结束。

```mermaid
sequenceDiagram
    participant A as Loop
    participant S as AgentSession
    participant J as JobManager
    participant W as Worker
    A->>S: 申请后台任务并登记在途交接
    S->>J: 注册目标和交付策略
    J->>W: 启动
    W-->>J: 完成并持有结果
    A-->>S: 让出
    S->>S: 交接未完或仍有唤醒责任，不终结
    J->>S: 可交付批次及唯一认领令牌
    S->>S: 检查路径，登记可投递消息
    S-->>J: 确认接管
    S->>A: 按策略续跑或仅记录
```

`wait` 和自动推送使用同一认领表。暂扣未释放时两者都不得取得结果。确认前若接收方取消则释放认领；确认丢失时以相同投递 ID 查询或重交，接收方返回先前处置，不重复注入。确认指接管，不表示模型已经读取。JobManager 在接管前保持唤醒责任，会话登记后才确认；短时重叠按 ID 去重。进程内去重不承诺跨崩溃重发外部副作用。

关闭遵循两阶段释放：

1. `BeginDispose` 同步禁止新接纳、撤销路由和自动唤醒。取消 Run、退避、压缩、待审批和资源获取；未确认输入按原身份归还。已登记的收尾消息仍可提交。
2. 收回主循环与执行器，停止或显式转交作业，处理最后的工具证据和未决调用。关闭 Hook 只运行一次，不能再开新主循环。清理使用独立、有上限的上下文，不继承已经取消的模型上下文。
3. 写退出记录并同步，释放日志租约和共享资源，终止订阅与等待者。并发 `Close(ctx)` 共享同一清理和最终错误；调用方超时只解除自己的等待，不能提前解锁仍在写入的文件。失联的外部进程可按策略终止；不受控的进程内 Go 调用不能强杀，不得报告已释放。

## 6. 事件、快照与重连

```go
// sdk/session/observe.go
package session

import (
    "context"
    "github.com/amu/gax/sdk/message"
)

type Cursor struct {
    Instance string
    Seq uint64
}
type Stamp struct {
    Session message.SessionID
    At Cursor
    PathEpoch, LoopEpoch uint64
    Run message.RunID
    Prompt message.PromptID
    Turn, Attempt, Batch uint64
    Job message.JobID
}
type Interaction struct {
    ID, Kind, Body string
}
type Card struct {
    Key, Kind, Status, Preview string
    Entry message.EntryID
}
type RunState string
const (
    StateIdle RunState = "idle"
    StateRunning RunState = "running"
    StateContinuing RunState = "continuing"
    StateWaiting RunState = "waiting"
    StateStopping RunState = "stopping"
    StateEnding RunState = "ending"
    StateClosed RunState = "closed"
)
type Snapshot struct {
    Stamp Stamp
    Leaf message.EntryID
    Revision, Written, Synced uint64
    State RunState
    Active []Card
    Pending []Receipt
    Questions []Interaction
}
type EventKind string
const (
    EventInput EventKind = "input"
    EventRun EventKind = "run"
    EventLoop EventKind = "loop"
    EventMessage EventKind = "message"
    EventTool EventKind = "tool"
    EventInteraction EventKind = "interaction"
    EventHistory EventKind = "history"
    EventSave EventKind = "save"
    EventSettled EventKind = "settled"
)
type EventPayload interface { eventPayload() }
type Event struct {
    Stamp Stamp
    Kind EventKind
    Payload EventPayload
}
type Subscription interface {
    Next(context.Context) (Event, error)
    Close() error
}
type Page struct {
    Entries []Card
    Next string
    Revision uint64
}
type Observer interface {
    Snapshot(context.Context) (Snapshot, error)
    Subscribe(context.Context, Cursor) (Subscription, error)
    HistoryPage(context.Context, string, int) (Page, error)
}
```

**三个位置独立**：`Seq` 是实例内观察序号，`Revision` 是树与选择的逻辑修订，`Written / Synced` 是按顺序发布与同步的逻辑水位。预览可增加 Seq 而不改变修订，写入确认也不能成为模型消息。水位满足 `Synced ≤ Written ≤ Revision`；重开使用新实例，旧游标一律失效。

公开事件按稳定种类分派；`Payload` 是密封接口，具体载荷类型按事件族定义，为只读值且不是任意厂商原始流。进程内宿主直接读取类型化值，只有 RPC 适配器在边界编码为版本化 JSON。高频流在编号前合并，已编号的事件不可改写。UI 用关联键原位更新，不依赖可翻译的展示文本。

| 事件族 | 必需关联及载荷 | 次序约束 |
|---|---|---|
| input | PromptID、通道、处置、原因 | 接纳先于对应结果；每个已接纳 ID 一个最终处理结果。宿主确认与实际投递分离 |
| run / loop | Run、Loop、状态、让出原因、是否等待 | 可多次暂停与续跑；正常关闭 Run 只有一次终态。销毁不合成成功 |
| message | 尝试、稳定消息键、块序号、文本增量或最终内容引用 | 同一尝试内顺序追加；最终消息替换预览，重试不拼接旧文本 |
| tool | 批次、序位、调用 ID、进度、结果或证据引用 | 实际完成顺序更新卡片；历史条目按声明序发布 |
| interaction | 请求 ID、作用域、表单或批准摘要、有效期 | 建立后才接受应答；完成、撤销和过期互斥。重连不重建第二次授权 |
| history / save | 修订、叶、条目引用、写入水位与错误 | 逻辑提交与落盘确认分开；旧写入完成不清除更新修订的未保存标记 |
| settled | 会话实例、最后已处理输入的关联 | 已接纳工作结果与收尾均已发布，之后允许有新提交 |

**无缝订阅**：协调者在同一观察点捕获快照和游标 N，订阅从 N 之后开始。保留按条数和字节双限的事件环；订阅登记与确定补发上界在同一串行入口，补发和实时流用同一读指针。若 N 早于可用前缀、超过尾部或实例已变，明确报 Gap 或 Stale，重新抓取快照。慢消费者不能钉住整个环；只允许单消费者调用 Next，Close 幂等并解除阻塞。订阅关闭不等于关闭会话。

**恢复边界**：快照含尚在运行的预览、待应答和待处理输入，已完成正文按历史分页补齐。命令收据、工具证据和被退回的草稿不能只存在事件环；漏掉终态时通过 `LookupInput`、`WaitRun` 或历史分页补齐。第一页传空令牌，后续使用 `Next`，空 Next 表示末页。RPC 适配器使用自己的请求关联表，不能从展示快照推造已经发出的协议帧，无法补齐时显式断开并要求重新同步。记录器和策略 Hook 不订阅这个允许断开的视图流。

## 7. 持久化协议

### 7.1 存储端口与写入所有权

```go
// sdk/journal/store.go
package journal

import (
    "context"
    "io"
    "github.com/amu/gax/sdk/message"
)

type Position struct {
    Generation string
    Offset int64
}
type Store interface {
    Create(context.Context, message.SessionID, []byte) (Writer, error)
    Open(context.Context, message.SessionID) (Reader, error)
    Acquire(context.Context, message.SessionID) (Writer, error)
}
type Reader interface {
    Snapshot(context.Context) (io.ReadCloser, Position, error)
    Close() error
}
type Writer interface {
    Reader
    Append(context.Context, Position, []byte) (Position, error)
    Replace(context.Context, Position, io.Reader) (Position, error)
    Sync(context.Context, Position) error
}
```

- `Create` 仅当目标不存在时创建完整首行。`Open` 只读；`Acquire` 获取唯一写权后重新读取尾部，不沿用预览时的偏移。快照读取截止到捕获位置，不跟随之后的追加，使用后关闭流。文件替换时旧快照仍可读至其原上界。
- 写者绑定具体租约，不让上层伪造写者令牌。每次变更比较预期文件代次与字节偏移；替换必须变更代次。文件后端锁定独立稳定的租约对象，不锁会被 rename 换掉的日志 inode；远程后端在服务端验证写者代次。旧写者即使晚到也不能覆盖新写者。进程内另按规范化存储身份防止同进程双开。
- `Append` 只接受以 LF 结束的完整记录，返回已发布位置，不隐含稳定落盘。`Sync` 负责指定位置之前的持久化。普通连续追加可以合并 I/O，但不承诺整批原子；需要全有或全无时用同目录临时文件构造完整候选，验证、同步、原子替换并同步目录。不能把跨文件操作伪装成同一事务。
- `Store` 是日志端口，不是工作区文件系统。元数据、附件与草稿分别由同一存储配置下的元数据仓库和对象仓库提供。只注入自定义日志且缺少配套能力时，需在使用持久附件、草稿或叶偏好前显式报不支持，不能偷偷落到默认用户目录。内存模式全部采用进程内对象，禁止宣称已写入磁盘。

### 7.2 原生 JSONL v1

原生格式与外部交换格式分开演进。文件根为 `~/.gax/sessions/<workspace-key>/<session-id>/`；目录键由存储端生成和校验，不把导入 ID 或 cwd 直接拼接成路径。`history.jsonl` 使用 UTF-8、每行一个对象，首行为版本头。以下为同一文件的最小示例：

```jsonl
{"type":"session","format":"gax","version":1,"id":"s1","generation":"g1","cwd":"/project","createdAt":"2026-12-28T08:00:00Z"}
{"type":"message","id":"e1","parentId":null,"timestamp":"2026-12-28T08:00:01Z","advance":true,"payload":{"role":"user","content":[{"type":"text","text":"读取说明"}]}}
{"type":"message","id":"e2","parentId":"e1","timestamp":"2026-12-28T08:00:02Z","advance":true,"payload":{"role":"assistant","content":[{"type":"toolCall","id":"c1","name":"read","arguments":{"path":"README.md"}}]}}
{"type":"message","id":"e3","parentId":"e2","timestamp":"2026-12-28T08:00:03Z","advance":true,"payload":{"role":"toolResult","toolCallId":"c1","status":"ok","content":[{"type":"text","text":"# gax"}]}}
{"type":"message","id":"e4","parentId":"e3","timestamp":"2026-12-28T08:00:04Z","advance":true,"payload":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"说明只有标题 gax。"}]}}
```

| 数据 | 编解码与恢复约束 |
|---|---|
| Header | `format + version` 决定解码器，`generation` 属于本次物理文件。迁移与整树重写换代次，Fork 还换会话身份。高版本不降级写入 |
| Entry | ID 唯一，父节点已出现或为 null，时间用 UTC RFC3339；追加顺序由物理位置确定。`advance=false` 允许迟到计费等旁路记录，不移动叶。重放不依赖时间戳排序 |
| 消息 | 内容块有类型。Go 调用参数保存已校验的 JSON 文本，写入时作为对象而不是双重转义字符串；厂商原始字段与数值精度不能通过无类型浮点中转。工具结果以路径内最近未闭合批次和调用 ID 配对，合成记录另记来源 |
| 其他条目 | 模型或模式变更、分支摘要、压缩、重置、规则注入、审批、执行开始和退出诊断分别编码。不可识别的条目保留原始值；影响投影却无法解释时只读，不以跳过未知记录生成新请求 |
| 选择与偏好 | `state.json` 原子保存会话 ID、文件代次、选择时的日志位置、可空叶 ID、归档与独立修订。草稿另按输入 ID 和草稿修订保存，不写入模型消息。SQLite 不参与决定叶或授权 |
| 大对象 | 先写私有临时对象，核对类型、长度与内容摘要，再发布不可变引用。日志持久化前确保其对象可恢复。取消或崩溃可能产生孤立对象，引用扫描不完整时宁可保留。跨会话复制不得保留仅源会话有权读取的临时路径 |

**重开算法**：验证头和父链，同时建 `ID → 偏移/父节点/条目类型` 索引，正文按页或当前投影读取；长行使用有上限的分段读取，不依赖默认 Scanner 行长。若选择记录匹配文件代次、位置恰在完整行末、叶在该前缀内，则先恢复该选择，再应用其后 `advance=true` 的条目。否则从头重演并提示失效选择。这样只切叶不发消息仍能保存选择，之后新追加也不会被旧元数据遮住。元数据只在被引用日志位置已同步后发布。树的内存修订和事件游标不从行数推导。

**外部格式互操作**：外部适配器先区分逻辑 Header、厂商字段和物理布局。导入先在独立目标验证源树和附件，保留来源身份、未知可透传字段和引用映射，再发布到 gax 数据根。原生 `advance`、草稿、未持久的选叶等不能冒充外部字段；导出前列出不可表示项。反向验收必须由独立的外部读取器实际加载导出结果，而不是由 gax 自己读回。

### 7.3 写失败与恢复裁决

内存历史先分配逻辑修订，写者按修订顺序确认。普通追加、显式选择依赖的元数据、整体替换分别登记所需回执；水位只能越过连续满足条件的修订。若写队列达到字节上限，暂停接纳新的持久工作和新副作用，不阻塞控制通道。为在途调用保留终态记录位置，正文过大使用已发布对象；对象也不可写时保留受限内存证据并报告未保存，禁止以成功摘要替代丢失正文。

| 故障点 | 恢复动作 | 禁止动作 |
|---|---|---|
| Append 超时或部分写 | 在同一写权下重读原位置之后的字节；完整匹配既有记录则确认，确证零写入才可重试。部分匹配、代次变化或冲突转入待核实 | 不按相同请求重新执行工具；不直接重发整批 |
| 尾行截断、重复 ID、断链、必需 Blob 缺失 | 保留原件和首个坏位置，只读展示可验证前缀，修复发布到独立副本 | 不就地截断、不把坏行当作正常的进程退出 |
| 已写未同步、替换后目录同步失败 | 报告持久性未知，重新确认当前代次及完整内容后再同步 | 不让迟到回执覆盖新代次；不承诺断电可恢复 |
| 调用已启动但结果未知 | 保留执行开始与已知结果。按以下谓词决定是否补齐中断记录，显式标注执行效果未知 | 不自动重放、不从文件存在推断成功 |

**恢复不是普通 Continue。** 退出判定只看最近 reset 边界之后的有效尾部。SDK 常规重开要有覆盖该尾部的退出证据；正常退出且无待执行调用、无调用的终态助手、失败或中断轮次后已收口的工具结果不补写。无退出记录不等于已确认异常退出。只有显式恢复、已排除旧执行者且有可用模型元数据时，才可按假定退出路径评估；缺证据时只提供诊断。

符合条件时按声明顺序补齐缺失的直接调用结果，再加唯一的合成 aborted 助手记录；嵌套 Eval 子调用不是独立模型块。修复采用整体替换或等价原子发布，避免只写了结果、退出证据落在新尾部之前而导致二次判断不同。新快照发布后重新建索引，第二次打开不得再次补写。非正常关闭可能没有任何持久执行开始记录，所以日志只能证明已记录的事实，不能提供文件系统或外部服务的恰好一次执行。

## 8. Go 内核验证边界

下列 K 项是实现必须提供的证据，不是已运行的测试，对应[架构 §10](architecture.md) 的行为场景。先以同一脚本驱动可控 Provider、工具、内存日志和手动时钟，再把关键路径换成文件、真实子进程和外部适配器。竞态用屏障停在指定边界，不用 sleep 猜测顺序。

| 内核项 | 最小反例与判定 | 阶段 |
|---|---|---|
| K01 接纳 | 取消与接纳同时发生，同 ID 再提交；最多一次入队、一次工具副作用。串接两个 Run，指定等待只返回前一个，空闲等待不能提前结束 | P0 |
| K02 流与切换 | 第一次尝试晚于降级尝试完成，切换路径后收到旧增量；正文只来自有效尝试，已知用量不重记 | P0 |
| K03 批次 | 并发额度设为一，前序失败、等待撤销、嵌套工具回调分别执行；不能死锁，检查完成顺序与历史顺序 | P0 |
| K04 唤醒 | 任务在派发返回前完成；在接管前、接管后分别断开，交错主动等待和分组超时 | P0 |
| K05 视图 | 快照与订阅间插入完成事件，再让环溢出并重开同一 ID；要么连续读到事件，要么明确 Gap/Stale 并恢复，不重复批准 | P0 |
| K06 树与日志 | 选择旧叶后追加、只切叶、追加旁路用量、替换中断、双写者、崩溃后连开两次；比较文件字节、活动路径与合成记录数 | P1 |
| K07 释放 | 写者被阻塞时两个 Close 并行，其中一个超时；另一个等待真实清理。验证租约未提前释放、Hook 只执行一次、无旧路由残留 | P2 |

依赖检查以无窗口入口的传递导入图和外部模块编译 SDK 为准。并发路径用 Go race detector 运行相应包；日志解码、切点与配对适合用 fuzz 检查不变量。用长历史与高频增量分别测快照分配、保留字节和每次增量成本，禁止为每个 token 复制全树。原生窗口与真实 Provider 的端到端验收继续按架构 §9–10 单独执行。
