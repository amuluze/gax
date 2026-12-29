# gax Go 内核设计 v2.3（精简核心）

适用范围：`github.com/amu/gax`，Go 1.26，行为基线 [架构设计 v4.3](architecture.md)。本文规定公开 Go 类型、包依赖、goroutine 所有权、跨执行者汇合协议与持久化格式。代码块按首行路径分包，可独立做类型检查；只列影响并发、可替换性或兼容性的签名。本文是拟议契约，不代表仓库已有这些包。**v2.1 修订**：补齐会话管理与草稿/暂存/单条撤回接口、事件载荷具体类型、扁平存储寻址与 `Meta` 侧栏字段、`Final.Notes`、`StopLength` 与 `Input.Continue`、工具结果 `rawBlob` 与 `note(modelVisible)` 作业结果条目、投影改为先过滤再按 `batchId` 归组、选叶恢复以 `Meta.Leaf` 为权威；逐项裁决见 §8.2。**v2.2 修订**：`DraftState` 下沉到 `sdk/message`，消除 `session` / `journal` 两处重复定义；`Card.Ordinal` 与 `tool.Invocation.Ordinal` 统一为 `int`；§5.2 补齐此前散落在正文的默认限额；后台作业结果在 Run 运行中（未让出）的归属与 `waiting` 期 Steer 唤醒写入 §5.3 / K04；`Options.Providers` 保留字补 `demo`；G17 入口文件名对齐 §1 门禁。**v2.3 修订**：§1 补齐 `internal/tools / shell / jobs / compact / ai / providers` 的包边界与装配归属（`agent` 持注入的 `internal/tools` 实例，`bash` 经 `Registration.New(sessionID)` 取本会话 Shell，依赖边为 `agent → internal/tools → internal/shell`）；`message.Result` 增 `RawBlob`（`rawBlob` 线格式字段此前无类型落点）；按 G23 裁决新增 `EventJobs` / `JobEvent` 与 `Snapshot.Jobs`（后台作业不再只能轮询）；删除「代码块已 `go vet ./...` 通过」的表述——仓库当前没有任何 Go 包（`go vet ./...` 只报 `matched no packages`）。**代码块验证状态（2026-12-29）**：按首行路径把 9 个代码块抽取到临时模块后 `go vet ./...` 与 `go build ./...` 全部通过；`gofmt -l` 会列出全部 9 个块（文档用 4 空格缩进、非 gofmt 规范，抽取后需自行 gofmt）；仓库内仍无 Go 包，行为验证项见 §8.1；§8.2 登记 G23–G31（G30 / G31 为 open）。

**核心决定：会话协调者独占运行状态与终态；主 Loop 独占当前执行进度；日志写者独占文件偏移与租约。三者通过带身份的值和容量受限的消息交接。进程内扩展只通过 `sdk/tool`、`sdk/model`、`sdk/extension` 与 `sdk/journal` 四类公开端口注入。**

## 1. 包边界与装配

```mermaid
flowchart TD
    Hosts[cmd/gax Headless 默认 · desktop 标签引入 ui] --> SDK[sdk 装配根]
    EXT[进程内扩展] --> ExtPkg[sdk/extension · sdk/tool · sdk/model · sdk/journal]
    SDK --> Coding[internal/coding]
    SDK --> Adapters[internal/store · internal/tools · internal/shell · internal/jobs · internal/providers]
    Coding --> Agent[internal/agent]
    Coding --> Tree[internal/history]
    Coding --> Compact[internal/compact]
    Agent --> Prompt[internal/prompt]
    Coding --> Jobs[internal/jobs]
    Agent --> AI[internal/ai]
    Agent --> ToolsPort[sdk/tool]
    Agent --> ToolsImpl[internal/tools]
    ToolsImpl --> Shell[internal/shell]
    AI --> Model[sdk/model]
    Tree --> Journal[sdk/journal]
    Tree --> Msg[sdk/message]
    Model --> Msg
    ToolsPort --> Msg
    Journal --> Msg
    Session[sdk/session] --> Msg
    Session --> Model
    ExtPkg --> Session
    Coding --> Session
```

| 公开包 | 拥有内容与允许依赖 | 禁止 |
|---|---|---|
| `sdk/message` | `SessionID / EntryID / RunID / PromptID / JobID / CallID`、`Message`、`Part`（`Text / Attachment / Opaque / Call / Result`）、`Blob`、`ResultStatus`、`Scope`、`StagedInput`、`DraftState`（草稿值类型，`session.Inbox` 与 `journal.Meta` 共用）；`Clone()` 深拷贝；仅标准库 | 引用 `Session`、HTTP Client、UI 控件、数据库句柄 |
| `sdk/model` | `Provider`、`Request`、`ThinkingConfig`、`Delta`、`Final`、`Usage`、`Error`、`AuthResolver`；依赖 `context / time / message` | 引用 `session`、具体存储或 GUI；在 `Request` 携带凭据原值 |
| `sdk/tool` | `Registration`、`Tool`、`Depender`（可选接口）、`Effect`、`Resource`、`Invocation`、`Progress`；依赖 `message` | 引用 `internal/*`、窗口句柄或会话消息数组 |
| `sdk/journal` | `Store / Reader / Writer / Position`、`MetaStore / Meta / MetaFilter`、`BlobStore` 与 `NewMemory()`；三端口均以 `SessionID` 寻址；`Store.Delete` / `MetaStore.DeleteMeta`；依赖 `message` | 判定 Run 状态；启动模型；依赖 `session` |
| `sdk/session` | `Session` 与 `Control / Inbox / Tree / Observer / Config / History / Jobs` 窄接口及值类型（含事件载荷具体类型）；依赖 `message`、`model` | 引用 `internal`、`sdk` 根包或具体存储实现 |
| `sdk/extension` | `Command`、`SkillSource`、`Hooks` 三点位类型；依赖 `message`、`model`、`session` | 持有会话可变状态写指针或绕过审批的工具执行器 |
| `sdk`（根） | 唯一装配根：`New(ctx, Options)`、`Runtime`、`OpenOptions`、`Clock`、`IDGen` | 导出 `internal/*` 具体类型；用全局变量记录「当前会话」 |

**内部包职责边界**：`internal/coding` 实现 `sdk/session.Session`（会话协调者，管接纳票据、Steer 队列与认领、暂存、Run 状态、审批挂起、`Revision/Seq`、历史内存索引），不解析 SSE、不生成补丁 diff 字节细节、不调窗口；`internal/agent` 只做单 Loop 的 Turn/Attempt 循环、请求快照准备、流消费与工具批次驱动，通过端口函数与 `coding` 交接，不导入 `coding` 或 `store`；`internal/prompt` 是纯函数库（系统提示块组装、工具 Schema 投影、Skill 索引渲染），由 `internal/agent` 在工作 goroutine 调用，`coding` 不依赖它；`internal/history` 管树索引、切点、模型投影与重开修复计划，不启动模型；`internal/store` 实现 JSONL 写者、租约、`MetaStore` 与 `BlobStore`；`internal/term` 提供纯 Go 的用户 PTY 屏幕仿真，不导入 Viva（仅供 `internal/ui` 在 `desktop` 标签下消费其快照）。

| 内部包 | 职责 | 允许依赖 | 构造与持有 |
|---|---|---|---|
| `internal/ai` | Attempt 预算账本、重试与退避、流归一 | `sdk/model`、`sdk/message` | `sdk` 构造，注入 `internal/agent` |
| `internal/tools` | 6 个内置工具、审批裁决器、批次调度与有界执行器 | `sdk/tool`、`sdk/message`、`internal/shell` | `sdk` 构造并按会话注入；`internal/agent` 持注入实例驱动批次，不自行构造 |
| `internal/shell` | Agent 持久 bash 进程与协议帧 | `sdk/message` | 每会话一个实例；`bash` 工具经 `Registration.New(sessionID)` 取得，不经 `tool.Invocation` 传递 |
| `internal/jobs` | 后台 Shell 作业表、输出游标、`JobID + completionSeq` 去重 | `sdk/message`、`internal/shell` | `sdk` 构造；`internal/coding` 持实例并接收作业信箱 |
| `internal/compact` | 压缩切点、摘要请求与收益校验 | `internal/ai`、`sdk/message` | `sdk` 构造，`internal/coding` 调用 |
| `internal/providers` | Anthropic / OpenAI 兼容 / demo 适配器 | `sdk/model`、`sdk/message` | 仅 `sdk` 构造注入，内核包不直接依赖 |

**导入图门禁**：`cmd/gax/main.go` 与 `cmd/gax/cli.go` 不带标签（纯 Headless）；`cmd/gax/desktop.go` 带 `//go:build desktop`，导入 Viva 与 `internal/ui`；`internal/ui` 只允许在 `//go:build desktop` 文件集中存在，或在 `cmd` 入口用接口注入避免 `internal/ui` 泄漏进默认依赖树。CI 校验：`go list -deps -f '{{.ImportPath}}' ./cmd/gax`（默认无标签）不含 `github.com/vivaui/viva`、窗口框架绑定与 `internal/ui`；另跑 `go build -tags desktop ./cmd/gax` 保证桌面可编译。包依赖测试 `go list -deps` 检查公开子包不反向依赖 `internal`。

### 1.1 公开装配入口

```go
// sdk/runtime.go
package sdk

import (
    "context"
    "time"
    "github.com/amu/gax/sdk/extension"
    "github.com/amu/gax/sdk/journal"
    "github.com/amu/gax/sdk/message"
    "github.com/amu/gax/sdk/model"
    "github.com/amu/gax/sdk/session"
    "github.com/amu/gax/sdk/tool"
)

type Clock interface {
    Now() time.Time
    NewTimer(d time.Duration) Timer
}
type Timer interface {
    C() <-chan time.Time
    Stop() bool
}

type IDGen interface {
    NewID(kind string) string // 生成非空唯一 ID；测试注入递增序列保证确定性
}

type Options struct {
    DataDir string // 为空时用默认 ~/.gax；仅在使用默认文件存储三件套时生效

    // 存储三端口：Store == nil 时由 DataDir 构造默认文件三件套（并忽略 nil 的 Meta/Blobs，填入同源文件实现）。
    // 若显式传入 Store 而 Meta 或 Blobs 为 nil，Open 直接报 ErrUnsupported，绝不回退默认目录或按类型猜测。
    Store journal.Store
    Meta  journal.MetaStore
    Blobs journal.BlobStore

    Providers    map[string]model.Provider // providerID -> Provider；覆盖同 providerID 的 models.yml 内置工厂结果；仅当键与内置协议保留字（anthropic / openai-compatible / demo）冲突时报错
    Tools        []tool.Registration      // 与内置工具合并；同名冲突报错并列出 Source
    Commands     []extension.Command
    SkillSources []extension.SkillSource
    Hooks        extension.Hooks
    Auth         model.AuthResolver // nil 时使用默认环境变量解析器

    Clock Clock // nil 用真实系统时钟
    IDs   IDGen // nil 用 UUID/随机安全实现

    // 并发与预算限额（0 用默认表 go-kernel §5.2）
    MaxToolConcurrencyPerSession int
    MaxToolConcurrencyRuntime    int
    MaxModelRequestsPerRuntime   int
}

type OpenOptions struct {
    CWD          string
    Resume       message.SessionID // 空 = 新建；非空只打开该身份，找不到报错，绝不自动建空会话顶替
    ReadOnly     bool
    Interactive  bool   // 宿主能否弹出审批应答；false 时需要的审批直接 ResultDenied
    Model        string // 形如 "providerID/modelID"，空用全局默认
    AllowedTools []string // nil = 默认全集；显式空切片 = 禁用所有模型工具；只能缩小不能扩大上级授权
}

type SessionFilter struct {
    CWD             string // 空 = 全部工作区；非空按规范化路径精确匹配
    IncludeArchived bool   // false = 只列未归档
}
type SessionSummary struct {
    ID         message.SessionID
    CWD        string
    Title      string
    EntryCount int
    Archived   bool
    CreatedAt  time.Time
    UpdatedAt  time.Time
    State      session.RunState // 当前进程已打开时给出，否则为空串
}
type Runtime interface {
    Open(context.Context, OpenOptions) (session.Session, error)
    List(context.Context, SessionFilter) ([]SessionSummary, error) // 只读 MetaStore，不打开日志、不取租约
    Archive(context.Context, message.SessionID, bool) error            // 置位/清除归档标记
    Delete(context.Context, message.SessionID) error                   // 仅已归档且无打开实例、无活动 Run；删除会话目录含 blobs/
    OpenSessions() []session.Session                                   // 当前进程已打开的会话句柄快照
    Close(context.Context) error
}
```

公开装配函数为 `sdk.New(ctx context.Context, options Options) (Runtime, error)`，在 `sdk` 根包实现并返回内部 `*runtime`（未导出类型通过接口暴露）。

**装配顺序**：校验选项与限额 → 构建时钟/IDGen → 绑定存储三件套（默认文件或显式三端口）→ 合并工具/Provider/命令/Skill/Hook 注册快照（同名冲突在 `New` 阶段报错；`models.yml` 条目由内置工厂按 `apiType` 实例化，`Options.Providers` 覆盖同 `providerID`）→ 建立共享 HTTP 连接池与信号量 → 返回 Runtime。`Open` 阶段顺序：规范化 `cwd` 并确认目录存在 → 按 `SessionID` 解析扁平会话目录（`~/.gax/sessions/<session-id>/`）→ 打开只读日志校验并决定是否需要中断修复 → 可写打开时 `Acquire` 租约、重读尾部、执行一次幂等修复 → 读取 `MetaStore` 恢复选叶/草稿/暂存/审批模式与 `cwd / title / entryCount / createdAt` → 恢复模型与工具视图、Skill 索引快照 → 创建 Loop 协调者、Shell 与作业路由并发布到 Runtime 注册表。任一步失败按逆序释放；打开历史查看**不要求模型已配置凭据**，不启动模型、工具或后台命令；纯只读打开不创建可执行 Run、不写任何记录、不获取写租约。`Resume` 时若 `OpenOptions.CWD` 与 `Meta.CWD` 不同：允许打开，工具与 Shell 一律使用本次 `OpenOptions.CWD`，`Meta.CWD` 更新为新值并保留 header `cwd` 作为来源记录，同时发一次 `history` 事件 `workspace_changed`。

## 2. 值、身份和所有权

```go
// sdk/message/message.go
package message

type SessionID string
type EntryID string // "" 仅用于表示空根或切到根之前；普通条目 ID 非空
type RunID string
type PromptID string
type JobID string
type CallID string

type Blob struct {
    ID        string // SHA-256 十六进制摘要，内容寻址
    MediaType string
    Size      int64
}

type Call struct {
    ID        CallID
    Name      string
    Arguments string // 已校验的 JSON 对象文本，非双重转义字符串
}

type Part interface{ isPart() }
type Text string
type Attachment struct{ Ref Blob }
type Scope struct {
    Provider, Protocol, Model, Endpoint, Account string // Account 是凭据来源标签：只允许 "env:<VAR>" 或用户显式 "acct:<label>"，禁止任何由密钥派生的值（含 hash 前缀）；它会随 history.jsonl 落盘
}
type Opaque struct {
    Scope Scope
    Kind  string // 适配器自定义，如 "thinking_signature" / "reasoning_item"
    Data  []byte // 原始协议字节或私有 JSON
}
type ResultStatus string

const (
    ResultOK      ResultStatus = "ok"
    ResultError   ResultStatus = "error"
    ResultDenied  ResultStatus = "denied"
    ResultSkipped ResultStatus = "skipped"
    ResultCanceled ResultStatus = "canceled"
    ResultUnknown ResultStatus = "unknown"
)

type Result struct {
    For       CallID
    Status    ResultStatus
    Text      string // 模型可见文本（溢出截断后指向 Artifacts）
    Artifacts []Blob // 模型可按需分页读取的溢出 / 大对象引用
    RawBlob   *Blob  // 工具原始完整输出：仅审计与 UI 展开用，不进模型投影；落盘为 toolResult.rawBlob
}

func (Text) isPart()       {}
func (Attachment) isPart() {}
func (Opaque) isPart()     {}
func (Call) isPart()       {}
func (Result) isPart()     {}

type Message struct {
    Role  string // "user" | "assistant" | "tool"（进入 Provider 前由适配器编码为其协议角色）
    Parts []Part
}

func (m Message) Clone() Message {
    out := Message{Role: m.Role, Parts: make([]Part, len(m.Parts))}
    for i, p := range m.Parts {
        switch v := p.(type) {
        case Opaque:
            cp := append([]byte(nil), v.Data...)
            out.Parts[i] = Opaque{Scope: v.Scope, Kind: v.Kind, Data: cp}
        case Result:
            arts := append([]Blob(nil), v.Artifacts...)
            v.Artifacts = arts
            if v.RawBlob != nil {
                rb := *v.RawBlob
                v.RawBlob = &rb
            }
            out.Parts[i] = v
        default:
            out.Parts[i] = p // Text / Attachment / Call 为纯值
        }
    }
    return out
}

type StagedInput struct {
    OriginPromptID PromptID
    Text           string
    Files          []Blob
    Revision       uint64 // 暂存项自身修订，撤回后更新防旧操作覆盖
}

type DraftState struct {
    Text     string
    Files    []Blob
    Revision uint64 // 草稿自身修订；Inbox.SaveDraft 返回新值，Submit 只清除已提交版本的草稿
}
```

- **构造校验与 JSON 保真**：`Message.Parts` 只接受上述 5 种非空值类型；适配器与历史编码器在边界拒绝未定义实现。工具 `Arguments` 保留原始 JSON 数值精度（用 `json.Decoder` + `UseNumber` 或原始 token 透传，禁止经 `float64` 中转丢失大整数）。
- **`Opaque` 三处规则（硬性）**：①本地 `history.jsonl` 持久化为独立内容块 `{type:"opaque", scope:{...}, kind:..., data:"<base64>"}`；②进入 `model.Request` 前只交给 `Scope` 完全匹配当前目标 Provider/协议/端点的适配器，跨模型/跨 Provider 一律剥离并按新协议重编码可见正文；③不进入诊断日志、普通 `Observer` 事件载荷与 `HistoryPage` 展示序列化（`Observer` 事件传文本预览，历史记录器在协调者内部单独写含 `Opaque` 的完整条目），默认导出若复制原 `history.jsonl` 必须在结果中声明包含私有续接块。
- **标识与代次**：`EntryID` 只在会话内唯一（`Fork` 保留路径条目原 ID 便于对照）；`SessionID` 持久唯一；`instance` 是每次 `Open` 打开实例的随机串，`Snapshot.Stamp.At.Instance` 与之相同，重开旧游标一律 `Stale`。`pathEpoch` 在 `Navigate` 或历史重写改变有效路径时递增；普通尾部追加不改变 `pathEpoch`，只增加 `Revision`。`RunID` 每次新 Run 唯一，`Turn` 在一个 Run 内从 1 递增，`Attempt` 在一个 Turn 内逻辑尝试序号递增，`batch` 号在会话内单调递增。底层工具调用主键是 `(instance, batch, ordinal)`，Provider 返回的 `CallID` 只用于该消息协议配对；同批内重复且无法区分的 `CallID` 在执行前报协议错误不执行（补齐 `ResultError`）。
- **可变切片拷贝**：跨越到扩展 Hook、宿主回调或不同 goroutine 的消息值先调 `Clone()`；内部已冻结块在不对外暴露切片的前提下可按引用共享。

## 3. 宿主契约

```go
// sdk/session/session.go
package session

import (
    "context"
    "time"
    "github.com/amu/gax/sdk/message"
    "github.com/amu/gax/sdk/model"
)

type Route uint8
const (
    Prompt Route = iota + 1 // 仅空闲时启动新 Run；运行中提交明确拒绝
    Steer                    // 空闲等同 Prompt 启动；运行中进入 Steer 待投递队列
)

type Input struct {
    ID             message.PromptID // 必填，调用方生成；重新提交暂存项必须换新 ID
    Route          Route
    Target         message.RunID    // Steer 运行中必填目标 Run；过期或与活动 Run 不符拒绝，不降级为新 Prompt
    Text           string
    Files          []message.Blob
    OriginPromptID message.PromptID // 可选：由暂存/撤回重新提交时记录来源用于界面追溯，不参与幂等键；被接纳时原子移除对应暂存项
    Continue       bool             // true = 不追加用户消息、以当前历史续跑（仅空闲且历史非空时接受；「继续请求」唯一入口）
}
type Disposition string
const (
    Accepted Disposition = "accepted"
    Queued   Disposition = "queued"
    Handled  Disposition = "handled"  // 本地命令已处理完成（或 NextPrompt 已转交，此时 Outcome 随对应模型输入跟踪）
    Rejected Disposition = "rejected"
)
type Outcome string
const (
    OutcomePending   Outcome = "pending"
    OutcomeDelivered Outcome = "delivered" // 已写入会话历史并随请求交给模型（或本地命令已执行完毕）
    OutcomeWithdrawn Outcome = "withdrawn"
    OutcomeRejected  Outcome = "rejected"
    OutcomeFailed    Outcome = "failed"
)
type Receipt struct {
    ID          message.PromptID
    Disposition Disposition
    Run         message.RunID // 启动的 Run 或目标 Run；纯本地命令未启动模型时可为空
    Outcome     Outcome
    Reason      string // Rejected / Failed 时给机器可读原因码 + 可展示说明，如 "run_active_use_steer"
    FollowUp    message.PromptID // 本地命令返回 NextPrompt 时由协调者代为提交的新输入 ID；无则为空
}

type StopPolicy uint8
const (
    Interrupt StopPolicy = iota + 1 // 停止当前 Run；未投递 Steer 移入暂存
    Withdraw                        // 停止当前 Run；可撤回的用户 Steer 汇总到 StopResult.Restored
)
type StopResult struct {
    Restored []Input // 仅 Withdraw 填充，按原队列顺序，每个 PromptID 最多出现一次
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
    Submit(context.Context, Input) (Receipt, error)
    Abort(context.Context, message.RunID, StopPolicy) (StopResult, error)
    Respond(context.Context, Response) error
    LookupInput(context.Context, message.PromptID) (Receipt, error)
    WaitRun(context.Context, message.RunID) (RunResult, error)
    WaitForSettled(context.Context) (Cursor, error) // 返回 settled 事件的观察游标
}

// Inbox：未投递输入与草稿的单条操作；已认领未提交项只能靠 Abort(Withdraw) 释放；草稿值类型为 message.DraftState（与 journal.Meta.Draft 同源）
type Inbox interface {
    CancelInput(ctx context.Context, id message.PromptID, toStaged bool) error // 仅未认领 Steer；toStaged=false 直接移除
    RemoveStaged(context.Context, message.PromptID) error                     // 按 OriginPromptID 移除暂存项
    SaveDraft(context.Context, message.DraftState) (uint64, error)            // 持久化草稿到 MetaStore，返回新修订
}

type Cut struct {
    Revision uint64
    Entry    message.EntryID // 完整条目 ID，无 Block 子块切点
}
type Draft struct {
    Text  string
    Files []message.Blob
}
type Tree interface {
    Navigate(context.Context, Cut) (Draft, error)
    Branch(context.Context, Cut) (Session, Draft, error)
    Fork(context.Context, *Cut) (Session, error)
}

type ConfigRevision uint64
type ModelSelection struct{ Provider, Model string }
type ApprovalMode string
const (
    ApprovalWrite     ApprovalMode = "write"
    ApprovalAlwaysAsk ApprovalMode = "always-ask"
    ApprovalYolo      ApprovalMode = "yolo"
)
type ReloadScope uint8
const (
    ReloadConfig ReloadScope = iota + 1 // 重读 models.yml / config.yml / 项目说明
    ReloadSkills                        // 重扫 Skill 来源索引
)
type ConfigControl interface {
    SetModel(context.Context, ModelSelection) (ConfigRevision, error)
    SetThinking(context.Context, model.ThinkingConfig) (ConfigRevision, error)
    SetApprovalMode(context.Context, ApprovalMode) (ConfigRevision, error)
    Reload(context.Context, ReloadScope) (ConfigRevision, error)
}

type CompactRequest struct {
    Run    message.RunID // 可空：指定在何上下文执行；空则由会话决定
    Reason string
}
type CompactReceipt struct {
    Entry    message.EntryID // 实际写入的 compaction 条目；无收益未写入时为空
    Revision uint64
    Written  bool   // false 表示无收益或已有更新压缩，未产生新条目
    Reason   string
}
type ExportRequest struct {
    Format       string // 精简核心仅支持 "jsonl"（复制原生 history.jsonl 至指定目标）
    IncludeBlobs bool
    TargetDir    string // 目标导出目录，必填且不得与当前会话存储目录相同
}
type ExportResult struct {
    Entries           int
    ContainsOpaque    bool // 导出原生 JSONL 时恒为 true，明确提示含私有续接块
    Lossy             []string
}

type HistoryControl interface {
    Compact(context.Context, CompactRequest) (CompactReceipt, error)
    Export(context.Context, ExportRequest) (ExportResult, error)
}

type JobState string
const (
    JobRunning   JobState = "running"
    JobCompleted JobState = "completed"
    JobFailed    JobState = "failed"
    JobCanceled  JobState = "canceled"
)
type JobSummary struct {
    ID           message.JobID
    State        JobState
    Command      string // 脱敏后的命令摘要（展示用截断）
    OriginLeaf   message.EntryID
    StartedAt    time.Time
    ExitCode     *int
}
type JobOutput struct {
    Cursor  uint64 // 下次读取传入的游标（字节偏移）
    Text    string
    EOF     bool
    FullRef *message.Blob // 完整输出溢出对象引用（若有）
}
type JobControl interface {
    List(context.Context) ([]JobSummary, error)
    Cancel(context.Context, message.JobID) (JobSummary, error)
    ReadOutput(context.Context, message.JobID, uint64, int) (JobOutput, error)
}
```

```go
// sdk/session/observe.go
package session

import (
    "context"
    "time"
    "github.com/amu/gax/sdk/message"
    "github.com/amu/gax/sdk/model"
)

type Cursor struct {
    Instance string
    Seq      uint64
}
type Stamp struct {
    Session  message.SessionID
    At       Cursor
    PathEpoch uint64
    Run      message.RunID
    Prompt   message.PromptID
    Turn     uint64
    Attempt  uint64
    Batch    uint64
}
type Interaction struct {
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
type Snapshot struct {
    Stamp    Stamp
    Leaf     message.EntryID
    Revision, Written, Synced uint64
    State    RunState
    LastRun  *RunResult
    Active   []Card
    Pending   []Receipt
    Staged    []message.StagedInput
    Questions []Interaction // 当前仍有效的待答审批
    Jobs      []JobSummary  // 本会话后台 Shell 作业快照（与 Jobs().List 同源，供重连补齐）
    Context   ContextUsage
    Usage     model.Usage   // 按 Attempt 去重累计的会话用量；未知项为 nil
}
type EventKind string
const (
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
    Job           JobSummary // 作业当前状态快照；终态时 State 为 completed / failed / canceled
    CompletionSeq uint64     // 终态结果的完成序号，与 note(job_result) 条目的 completionSeq 同值；非终态为 0
}
type InteractionEvent struct { // EventInteraction
    Interaction Interaction
    Resolved    bool // true = 已答 / 已撤销 / 已过期
}
type HistoryEvent struct { // EventHistory
    EntryID, ParentID message.EntryID
    Type     string // "message" | "compaction" | "meta_change" | "note" | "exec_start"
    Revision uint64
    Written  uint64
    Synced   uint64
    SaveErr  string
    Preview  string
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
type Subscription interface {
    Next(context.Context) (Event, error) // 只允许单消费者调用；Close 解除阻塞
    Close() error
}
type HistoryItem struct {
    ID       message.EntryID
    ParentID message.EntryID
    Type     string           // "message" | "compaction" | "meta_change" | "note" | "exec_start"
    Message  *message.Message // 展示投影（已剥离 Opaque）；非消息条目可为空并用 Summary 描述
    Summary  string
    Children int  // 子节点数；>1 即分支点（Branch / Fork 选择器据此标出可切点）
    OnPath   bool // 是否在当前叶回溯链上
}
type Page struct {
    Entries  []HistoryItem
    Next     string // 空表示末页；分页令牌绑定 instance、pathEpoch、Revision 与最后条目
    Revision uint64
}
type Observer interface {
    Snapshot(context.Context) (Snapshot, error)
    Subscribe(context.Context, Cursor) (Subscription, error)
    HistoryPage(context.Context, string, int) (Page, error)
}
```

```go
// sdk/session/lifecycle.go
package session

import (
    "context"
    "io"
    "github.com/amu/gax/sdk/message"
)

type Session interface {
    ID() message.SessionID
    Control() Control
    Inbox() Inbox
    Tree() Tree
    Observer() Observer
    Config() ConfigControl
    History() HistoryControl
    Jobs() JobControl
    PutAttachment(context.Context, string, io.Reader) (message.Blob, error)
    OpenAttachment(context.Context, message.Blob) (io.ReadCloser, error)
    BeginDispose()
    Close(context.Context) error
}
```

`PutAttachment` 限制单件大小（如 20 MiB）与内容类型，`BlobStore.Put` 计算 SHA-256 并校验成功发布后才返回引用；`OpenAttachment` 校验该 `Blob` 在本会话可见引用集合内，调用方负责关闭返回流。

### 3.1 方法生效点与错误契约

| 入口 | 生效与返回 | 竞态与边界 |
|---|---|---|
| `Submit` | 通过预占票据原子决定「接受并登记 `PromptID`」或「未接受」，不能靠 `select` 随机猜。首回执只填 `Disposition` 与 `Outcome=OutcomePending`（`Rejected` 回执 `Outcome=OutcomeRejected`），`Handled` 本地命令若同步完成则回执即 `OutcomeDelivered`；其余最终结果经 `input` 事件与 `LookupInput` 返回 | `Route` 非法或 `Prompt` 在运行中提交拒绝（`run_active_use_steer`）；`Steer` 的 `Target` 非活动 Run 拒绝。`Continue=true` 仅空闲且历史非空时接受（否则 `Rejected`，原因 `run_active` / `empty_history`），只写一条不进模型的 `note` 记录续跑原因。带 `OriginPromptID` 的提交被接纳时原子移除对应暂存项。命中 `extension.Command` 时在 worker goroutine 执行（运行中同样按命令处理、不进 Steer 队列），同 ID 执行期间重复提交返回原回执不重复执行副作用，`NextPrompt` 由协调者代为提交（空闲 `Prompt` / 运行中 `Steer`）并在 `Receipt.FollowUp` 给出新 ID。同实例内相同 `ID` + 相同 `Route/Text/Files` 返回原回执（幂等）；同 `ID` 不同内容报 `Conflict`。接纳前 ctx 取消不留工作；接纳后调用方 ctx 取消不传播到 Run |
| `Abort` | 指定活动 `RunID` 与策略；首次生效时冻结策略，取消立即触发（底层 ctx），清理完成（流退出、前台工具槽终态落盘、未提交认领释放到暂存或 `Restored`）后返回 `StopResult` | 同 `Run` 并发 `Abort`：首个策略生效，相同策略共享同一结果，冲突策略报 `Conflict`。目标 Run 属于当前实例但已结束（终态仍在缓存）或会话空闲时返回 `StopResult{Restored: nil}` 与 `nil` 错误，不改队列与暂存（撤回暂存项走 `Inbox`）；目标 Run 不属于当前实例或未知时返回 `ErrClosed` |
| `Respond` | 校验 `RequestID` 仍在当前实例有效槽位、未过期、未答、未被撤销，然后一次性写入决策槽 | 槽位终止与应答互斥；应答通道独立于普通信箱容量，主任务在等审批时也可送达 |
| `WaitRun` | 只看指定 `RunID` 的已发布 `RunResult` | 终态缓存默认保留 256 个且 ≥15 分钟/实例；淘汰后报 `OutcomeUnknown`；绝不返回其他 Run 的结果 |
| `WaitForSettled` | 满足「`State==idle`、无认领交接、Steer 队列空、无待发布终态」且对应 `settled` 事件已编号入观察序列时返回该事件的 `Cursor` | ctx 超时只返回 `context.DeadlineExceeded`，不取消会话任务；`BeginDispose` 后用 ctx 完成剩余关闭清理，已关闭会话返回 `Closed` |
| `Navigate` | 要求无活动 Run（`idle`）且 `Revision` 匹配；`Hook` 不涉及 Navigate（精简核心无树 Hook） | C 先登记待提交叶并把 `SaveMeta` 交给存储执行器，用容量 1 reply 等确认：成功后才提交内存叶、`pathEpoch` 与 `Snapshot.Leaf` 并回包；失败丢弃待提交态、内存叶不变（Navigate 要求 idle，期间只可能有 `advance=false` 迟到旁路）。选叶与切点草稿在同一次 `SaveMeta` 写入 `Meta.Leaf` 与 `Meta.Draft`，且对应日志位置已 `Sync` |
| `Branch` / `Fork` | 源会话可保持打开；`Branch` 只接受用户消息；`Fork` 定点切点要求工具组闭合；一律要求源会话无活动 Run 且无「已认领未提交」输入（否则 `ErrBusy`） | Hook 无否决点（精简核心）；在 C 的串行点取一致性只读快照复制，本会话引用的 Blob 一并复制（或硬链）到新会话目录，失败不创建半初始化新会话、返回错误并清理临时目录；新会话是独立句柄，源句柄继续绑定源会话，调用方负责管理新句柄生命周期 |
| `Inbox` | `CancelInput` / `RemoveStaged` / `SaveDraft` 只作用于未认领 Steer、暂存项与草稿；`SaveDraft` 返回新草稿修订 | 已认领未提交项返回 `ErrBusy`（须 `Abort(Withdraw)`）；`RemoveStaged` 按 `OriginPromptID` 定位，重复移除幂等返回 `nil`；草稿写入走 `MetaStore` CAS，由存储执行器完成并回执，不阻塞 C 信箱 |

**错误契约**：前置条件、参数或通信失败返回 Go `error`，可用 `errors.Is` 判断 `context.Canceled`、`context.DeadlineExceeded` 及导出哨兵错误：`session.ErrClosed, ErrBusy, ErrStale, ErrConflict, ErrGap, ErrReadOnly, ErrUnsupported, ErrOutcomeUnknown`（`coding` 在边界包装，携带动作名与相关 ID，不含凭据）。**已接纳工作的失败**通过 `Receipt.Outcome`（`OutcomeFailed`）、工具 `Result.Status` 或 `RunResult` 报告，不用 `Submit` 同步 `error` 表达任务失败。

## 4. 模型、工具与进程内扩展端口

```go
// sdk/model/provider.go
package model

import (
    "context"
    "time"
    "github.com/amu/gax/sdk/message"
)

type ToolSpec struct{ Name, Description, Schema string }
type ToolChoice struct{ Mode, Name string } // Mode: "auto" | "none" | "required" | "named"
type ThinkingConfig struct {
    Level       string // "off" | "low" | "medium" | "high"；适配器不支持指定档时映射到最近支持档并在 Final.Notes 说明实际档位（Stop 不受影响）
    BudgetTokens int   // 可选显式思考预算，0 表示按 Level 默认；Level=="off" 时忽略
}
type Request struct {
    Model      string // 具体 modelID（Provider 实例已知协议/端点，或由 model 路由到实例）
    Thinking   ThinkingConfig
    MaxAttempts int // 本次 Generate 内允许的最大网络出网次数硬上限（含首次；≥1，预算耗尽必须停止出网）；internal/ai 独占重试，内置适配器收到的恒为 1
    Attempt    int  // 当前逻辑请求已进入的尝试序号（从 1 开始；适配器内部每次出网递增并在 Final/Error.Attempts 报告真实总出网次数）
    Deadline   time.Time
    System     []string
    History    []message.Message // 已按当前 Scope 过滤/重编码过 Opaque，工具组已配对并按 batchId 归组 + ordinal 排序
    Tools      []ToolSpec
    ToolChoice ToolChoice
}
type Usage struct {
    Input, Output, CacheRead, CacheWrite *int64 // nil = 未知，不当 0
}
type StopReason string
const (
    StopEnd       StopReason = "end"
    StopToolCalls StopReason = "tool_calls"
    StopLength    StopReason = "length"
    StopError     StopReason = "error"
    StopCanceled  StopReason = "canceled"
)
type ErrorCategory string
const (
    ErrorConnection      ErrorCategory = "connection"
    ErrorRateLimited     ErrorCategory = "rate_limited"
    ErrorQuota           ErrorCategory = "quota"
    ErrorAuth            ErrorCategory = "auth"
    ErrorModelUnavailable ErrorCategory = "model_unavailable"
    ErrorContextOverflow ErrorCategory = "context_overflow"
    ErrorProtocol        ErrorCategory = "protocol"
    ErrorUnsafeReplay    ErrorCategory = "unsafe_replay"
    ErrorUnsupported     ErrorCategory = "unsupported"
)
type Error struct {
    Category   ErrorCategory
    RetryAfter time.Duration
    Replayable bool // false = 上层一律不重试（优先于类别表）；true 时仍需类别与预算允许
    Attempts   int
    Partial    *message.Message // 错误前已收到的部分内容；有它或已执行工具时上层不得从头盲目重放
    Usage      *Usage
    Cause      error
}
func (e *Error) Error() string {
    if e.Cause != nil { return string(e.Category) + ": " + e.Cause.Error() }
    return string(e.Category)
}
func (e *Error) Unwrap() error { return e.Cause }

type Final struct {
    Assistant message.Message // 完整助手消息，含完整 Call 块与必要的 Opaque（私有块由内部记录器持久化）
    Stop      StopReason
    Usage     Usage
    Attempts  int      // 本次 Generate 实际发生的网络出网次数
    Notes     []string // 适配器补充说明，如 Thinking 档位映射结果、协议降级提示
}
type Delta struct {
    Block    int
    Kind     string // "text" | "reasoning"（UI 可显示通用思考摘要；Opaque 签名不走 Delta）
    Fragment string
}
type Provider interface {
    Generate(context.Context, Request, func(Delta) error) (Final, error)
}

// AuthResolver 由内置 Provider 适配器在每次网络出网前调用；Value 只在适配器内存使用，禁止写入日志/事件/错误文本。
type AuthResolver interface {
    Resolve(ctx context.Context, providerID, modelID string) (Credential, error)
}
type Credential struct {
    Kind  string // "bearer" | "api-key" | "header"
    Name  string // Kind=="header" 时的头名（如 "x-api-key"），其余可空
    Value string // 密钥原值；绝不出现在 Request、日志、事件与缓存键
}
```

- **`Generate` 硬契约**：单生产者顺序调用 `onDelta`；返回即终结，返回后不得再调用 `onDelta`。`onDelta` 返回非 nil `error` 必须立即中止流读取并返回该原因。`ctx` 取消必须在有限时间内解除阻塞 socket read 与受背压回调，返回 `Error{Category: ErrorUnsafeReplay 或 Cause: context.Canceled}`（用户取消由 `ctx.Err()` 优先识别）。`MaxAttempts < 1` 视为协议参数错误直接返回 `ErrorUnsupported` 不发起网络；适配器内部每发起一次 HTTP/WS 请求前检查本地已发出网次数 `< MaxAttempts`，达到上限即返回 `Error{Category: ErrorRateLimited 或原类别, Replayable:false, Attempts: 已发生次数}`，**下层绝不自行重置计数**。重试与退避只在 `internal/ai` 发生：内置适配器不做自动重试（收到的 `MaxAttempts` 恒为 1），每次真实出网对应一个独立 Attempt 与一份 `Usage`；自定义 Provider 内部重试时必须遵守 `MaxAttempts` 并如实报告 `Attempts`。`Stop==StopLength` 时：参数已完整解析的 `Call` 照常返回在 `Final.Assistant`；参数未完整解析的 `Call` 必须整体丢弃（不返回半截 `Call`），由上层按 `architecture.md` §5.3 补 `ResultCanceled(output_truncated)`。
- **推理与多模态参数传递**：`Thinking`、`MaxAttempts`、`ToolChoice`、`Tools` 全部由 `Request` 按请求传入；Provider 实例**只持有无会话差别的端点配置、HTTP Client 与 `AuthResolver`**，因此可被多会话并发共享，支持 `SetThinking` 只改当前会话下一次请求。
- **厂商私有块传递边界**：`Final.Assistant` 可含 `Opaque`（供内部会话记录器持久化到 `history.jsonl`）；但 `Delta` 与 `Observer` 事件只携带 `text` / `reasoning` 文本增量，不广播 `Opaque.Data`。适配器收到 `Request.History` 后只编码同 `Scope` 的 `Opaque`，丢弃其他模型/账号的私有块（若历史转换器无法安全剥离必要语义，在 `Generate` 发请求前返回 `ErrorUnsupported`）。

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
    Kind string // "path" | "shell" | "object" 等
    Key  string // 规范化键（如绝对路径 filepath.Clean 结果、固定 shell 实例 ID）
}
type Earlier struct {
    Ordinal   int
    Call      message.Call
    Effect    Effect
    Resources []Resource
}
type Invocation struct {
    Call      message.Call
    CWD       string
    SessionID message.SessionID
    Batch     uint64
    Ordinal   int
    Resources []Resource // 调度器已解析的规范化资源键（若工具提供）
}
type Progress struct {
    Summary string
    Output  *message.Blob
}
type Approval struct {
    NeedsConfirm bool // 强制每次询问；审批模式不能放宽，仍受显式硬拒绝约束
}
type Availability struct {
    Requires  []string // 宿主能力标识，如 "interactive"（需要审批交互以外的能力按需声明）
    Platforms []string // 空 = 全平台
}
type Concurrency struct{ Limit int } // 该工具自身的并发上限；0 用会话/Runtime 默认；1 串行
type Registration struct {
    Name, Version, Description, Schema, Source string
    Effect       Effect
    Approval     Approval
    Availability Availability
    Concurrency  Concurrency
    Resources    func(message.Call) ([]Resource, error) // 在参数校验后、审批前调用；nil 或报错 = 范围未知保守串行
    New          func(message.SessionID) (Tool, error)  // 每会话实例化；会话间不共享可变工具实例状态
}
type Tool interface {
    Execute(context.Context, Invocation, func(Progress) error) (message.Result, error)
}
// Depender 可选接口：调度器用类型断言检测；实现后除默认资源规则外还须满足自定义前序依赖。
type Depender interface {
    DependsOn(Invocation, Earlier) bool // 只读纯判定，禁止阻塞或持有共享锁回调外部代码；Ordinal 只允许引用更早项
}
```

- `Tool.Execute` 在参数冻结、审批已允许且依赖满足后才被调用。正常业务错误返回 `Result{Status: ResultError}`；被拒绝（内部二次权限检查）返回 `ResultDenied`。`Execute` 返回 Go `error` 表示工具宿主自身异常/失联（调度器仍补齐唯一终态记录：若 `Progress` 报告已开始副作用则按 `ResultUnknown` 处理并附 `err.Error()`，否则按 `ResultError`）。槽终态落盘发生在 `AfterTool` 之后：`toolResult.content` ＝ 模型最终可见文本（Hook 改写后），原始完整输出存 `rawBlob` / `artifacts` 引用。
- **资源依赖默认规则（无需实现 `Depender`）**：只允许 `ordinal` 晚者等早者（天然无环）。①任一方资源范围**未知**（`Resources` 为 nil 或报错）时——未知 `write`/`exec` 与所有后序槽互斥；未知 `read` 与后序 `write`/`exec` 互斥，与其后序 `read` 可并发。②双方资源已知时——同一 `Kind+Key` 上任一方为 `write`/`exec` 即互斥（读-写、写-写、执行互斥），`read` 对 `read` 可并发。③内置 `bash` 的资源键固定为 `{Kind:"shell", Key:<本会话 Agent Shell ID>}`，因此同会话 `bash` 串行。附加 `Depender` 仅在自定义规则无法由资源键表达时生效，且内置强制规则不能被外部返回 `false` 消除。

```go
// sdk/extension/extension.go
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
    Text string // 本地命令处理结果说明，作为系统/本地消息记录展示（不进模型历史）
    NextPrompt string // 非空时由协调者代为提交：会话空闲用 Route=Prompt，有活动 Run 用 Route=Steer 指向该 Run；新 PromptID 写在 Receipt.FollowUp
}
type Command struct {
    Name, Description string // Name 不带斜杠前缀，如 "status"、"commit"
    Run func(ctx context.Context, cc CommandContext, args string) (CommandResult, error)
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
    BeforeRequest []BeforeRequestHook
    AfterTool     []AfterToolHook
    OnEvent       []EventHook
    StrictBeforeRequest bool // false（默认）：BeforeRequest 失败记诊断并忽略本次片段；true：失败否决本次请求并释放认领
}
```

- `BeforeRequest` 顺序执行（单扩展超时默认 3s）、`AfterTool` 在工具槽终结后执行（默认 2s），统一在 **Loop 或 worker goroutine** 调用，运行时包装 `recover`、超时 ctx 与输入 `Clone()`。`AfterTool` 的改写结果即落盘 `toolResult.content`（模型最终可见文本），原始完整输出以 `rawBlob` / `artifacts` 引用保留供审计；落盘时序固定为「工具返回 → `AfterTool` → 追加 `toolResult`」，因此重开后模型看到的上下文与重启前一致。`Command.Run` 同样在 worker goroutine 执行（C 只路由与登记），空闲与运行中都可提交。
- `OnEvent` 由每个会话独立的异步派发 goroutine 处理：事件从会话观察流复制入有界队列（默认容量 64），队列满丢弃新事件并累加诊断计数，**绝不阻塞协调者或写盘**；扩展执行超时或 panic 隔离并记诊断。

## 5. goroutine 所有权、汇合协议与限额

| 执行者 | 独占状态 | 允许与禁止 |
|---|---|---|
| Runtime 注册表（短锁） | 已打开会话表、共享执行额度信号量、连接池 | 短锁只保护 map/计数；锁内不做 I/O、不调用用户/扩展代码、不等待会话或向可能满的 channel 发送 |
| 每个会话一个协调者（goroutine C） | 接纳票据与 `PromptID` 索引、Steer 队列与 `claimID` 票据、暂存镜像、Run/状态机、`pathEpoch`、内存树索引、`Revision` 与事件 `Seq` | 只处理有序信箱消息；不执行 Hook、模型 I/O、工具、扩展代码；写盘通过有界队列异步交给日志写者，不阻塞等 fsync（写队列满时暂停派发新的副作用工作并保留控制面处理） |
| 每个会话至多一个主 Loop（goroutine L，一次 Run 内常驻） | 当前 Turn/Attempt 状态、局部上下文快照与构建中的 `Request`、工具槽连续模型交付判断 | 按边界向 C 发请求并等 reply（带 `ctx.Done`）；消费 `Provider.Generate`；在工作 goroutine 跑 Hook 与 `internal/prompt` 纯函数；把工具调用交给有界调度器。Run 终结或让出进入 `waiting` 时退出并向 C 报告 `LoopExit{reason, turn}`，由 C 重新启动新 L 并传入 `RunID`、Turn 起点与已确认消息引用；不跨 Run 保留内存态，不直接改 `history.jsonl`，不决定 Run 终态 |
| 工具调度与执行器 | 每批槽表（`declared → waiting → running → terminal`）与信号量 | 每槽一个工作 goroutine（受会话与 Runtime 双重信号量限制）；审批等待、依赖等待在调度器中挂起不占信号量；完成消息发往 C 信箱 |
| 日志串行写者（每可写日志一个 goroutine W） | 文件描述符、物理字节偏移、租约、`Generation`、已写/已同步映射 | 从有界写队列取 `Append / Replace / Sync`；按顺序确认逻辑 `Revision` 区间；回报写回执。不能变更会话当前 `leafID`（`state.json` 统一由 C 发元数据任务给存储执行器并带 CAS 修订，存储执行器完成后回执给 C） |
| 后台作业管理（`internal/jobs`） | 后台进程句柄、输出环形缓冲与游标、`JobID + completionSeq` 去重表 | 子进程退出时只投递一次结果到所属 C 的作业信箱；不持有 C 的内部锁，不直接推进叶 |
| 用户终端后端（仅桌面） | 每工作区用户 PTY fd、屏幕网格与回滚、PTY 读取循环 | 与 Agent 会话完全解耦；持续读字节更新屏幕并发脏行信号给订阅 UI |

### 5.1 汇合协议（防止 C 与 L 环等的六条硬规则）

C（协调者）与 L（主 Loop）通信统一走以下结构化消息，而不是跨包共享 struct 加互斥锁：

1. **请求—回复携带取消**：L 调用 `askCoordinator(ctx, req)`：创建 `replyCh := make(chan reply, 1)`，把 `req{..., reply: replyCh}` 放入 C 的普通请求队列（容量见下表，放入时 `select` 也监听 `ctx.Done()`）。等待时执行：
   ```go
   select {
   case r := <-replyCh:
       return handleReply(r) // 若携带 claimID，随后由提交或 release 收口
   case <-ctx.Done():
       // 若 req 曾获得 claim，单独发 releaseClaim{claimID} 到 C 信箱（不等待回复）
       notifyReleaseAsync(claimID)
       return ctx.Err()
   }
   ```
   C 回复只做一次非阻塞 `<-` 反向的 `replyCh <- resp`（容量恒为 1，且 C 对该请求最多回复一次，因此**永不阻塞**）。
2. **C 永不等待 L**：C 给 L 的通知走**非阻塞覆盖写**的 per-Loop 控制通道（容量 1，附带单调 `notifyGen`；写满时覆盖旧值，L 读到的最新代次即当前状态），停止信号走独立 channel；C 写通知永不阻塞。需要 Loop 响应的状态变更靠 Loop 主动回包事件驱动，C 发出通知后立即返回处理下一个信箱项。`Close` 流程 C 只向外部调用方承诺「收到 L 退出完成消息后推进关闭状态」，期间 C 继续处理 `Abort` 以外的查询与强制超时。
3. **消息优先级与公平**：C 的信箱循环每轮先排空「控制槽」（停止/关闭信号、审批 `Respond`、Loop 完成/认领请求），再限量（如每次最多 16 条）处理普通 `Submit` / 配置请求，避免突发用户提交饿死工具完成与停止。不能只靠 Go 原生 `select` 在多个 channel 间赌随机概率——用一个有显式优先级的多来源聚合队列（两个内部 slice 队列 + 唤醒 cond/channel）保证顺序可测。
4. **认领幂等回收**：C 维护 `claims[claimID]` 状态（`claimed → committed | released`）。`commitClaim` 携带 `claimID + 预分配 EntryID`：若历史里已存在该 `EntryID`（例如 L 提交后 C 已落盘但回包丢失前 L 超时重发），C 识别为已完成并返回既有确认，不追加第二条用户消息。`releaseClaim` 对已 `committed` 的票据是空操作，对未提交的票据按当前 Run 是否处于 `Withdraw` 决定写入暂存或暂留队列。
5. **Abort 即时止血与串行收口分离**：`Abort` 由宿主 goroutine 调用时，在入口校验会话实例后立即调用当前 Run 的 `context.CancelFunc()`（并发安全），并同时把 `abortCmd{runID, policy, reply}` 投递到 C 的优先控制槽。这样即使 C 正在处理一批普通配置消息，流读取和前台命令也在毫秒级收到取消信号；C 随后在串行上下文里冻结未投递队列、处理迟到结果归属并最终回复 `StopResult`。`Abort` 的 ctx 只控制调用方是否继续等 `reply`，不会撤销已经生效的停止。
6. **Loop 生命周期与重启**：L 在一次 Run 内常驻；Run 终结或让出进入 `waiting` 时 L 退出并向 C 报告 `LoopExit{reason, turn}`。唤醒续跑或新 Run 由 C 启动新 L goroutine，传入 `RunID`、Turn 起点与已确认消息引用；跨 Run 的 Turn 计数与被等待的后台作业集合由 C 持有，L 不跨 Run 保留内存态。

### 5.2 默认限额（集中定义，不在各包私设默认）

| 项 | 默认值 | 行为 |
|---|---|---|
| 会话普通请求队列（C 信箱） | 64 条 | `Submit` 满时在调用方 ctx 内等待或立即返回 `ErrBusy`（统一行为：同步等可用槽位直到 ctx 到期，未入队前取消不算拒绝终态） |
| Steer 待投递队列 | 32 组 / Run | 满时 `Submit(Steer)` 返回 `Queued` 失败回执（`Disposition=Rejected`, `Reason="queue_full"`）或同步等待至 ctx 到期——精简固定为**立即回执 `Rejected` 并提示用户稍后重试**，不隐式丢弃 |
| `BeforeRequest` / `AfterTool` 超时 | 3s / 2s | 超时按 Hook 默认失败语义处理 |
| 观察订阅环（每订阅） | 256 条且 ≤ 1 MiB | 超出报 `Gap` 断开（或 `Next` 返回 `ErrGap`），由宿主重取 Snapshot |
| 会话事件历史环（供补发） | 1024 条且 ≤ 4 MiB | 订阅起点早于环内最早序号时报 `ErrGap`，不静默丢事件 |
| 日志写队列（每会话） | 8 MiB（按序列化字节计） | 满时**暂停派发新的工具副作用槽和新模型请求**（已在执行的槽允许完成并暂留完成缓冲），但 `Abort`、`Respond`、查询继续正常处理 |
| 工具并发 | 每会话 4，Runtime 32（信号量） | 审批/依赖等待不占名额；`Concurrency.Limit=1` 的工具按工具粒度额外串行锁 |
| 模型请求并发（Runtime 共享） | 32（可配置） | 避免多会话同时请求打爆端点；等待信号量带 ctx 取消，不占 C |
| 逻辑请求尝试预算 | 3 次且 ≤ 120s | 由 `internal/ai` 独占：每次调用 `MaxAttempts=1` + 自增 `Attempt`，预算与 `Deadline` 双重约束；自定义 Provider 内部重试仍受 `MaxAttempts` 约束 |
| `WaitRun` 终态缓存 | 256 个且 ≥15 分钟 | 超出按最旧淘汰；查询已淘汰 ID 返回 `ErrOutcomeUnknown` |
| 审批请求超时 | 5 分钟 | 过期自动拒绝并撤销 `Interaction`；取消、超时、运行停止后到达的 `Respond` 一律丢弃（架构 §6.2） |
| `bash` 前台超时 | 120s | 超时按参数 / 配置转后台（槽以 `ResultOK` 终结并返回 `JobID`）或终止（架构 §6.4） |
| `OnEvent` 异步队列（每会话） | 64 条 | 满则丢弃新事件并累加诊断计数，绝不阻塞协调者或写盘（§4） |
| 文本增量合并 | 每 16ms 或累计 512 字节 | 仅 `EventMessage` 文本片段；建槽、终态、审批、Run 状态、输入 `Outcome`、`EventSettled` 为不可合并边界（§6） |
| 压缩触发阈值 | 输入占窗口 85%（软阈值） | 超过且即将继续下一轮时触发；溢出触发一次；同一 Run 自动压缩无进展最多重试 1 次（架构 §5.2） |
| 会话 `Close` 清理超时 | 10s | 清理上下文独立有限超时；超时未释放的租约保持锁定直到真实关闭（§5.4）；应用退出总截止不得短于此值 |
| 附件单件上限 | 20 MiB | `Session.PutAttachment` 拒绝超限或类型不允许的对象（§3） |
| 用户终端回滚缓冲 | 10000 行 | 设置「终端 → 回滚行数」可改；超出后丢弃最早输出（架构 §6.5） |

### 5.3 迟到结果判定表

| 来源 | 必须匹配的身份 | 不匹配处置 |
|---|---|---|
| 模型流 `Delta` / `Final` | 当前 `instance`、`runID`、内部 `loopGen`、`turn`、`attempt` | 不进当前正文预览；已知 `Usage` 按原 `Attempt` 去重计入会话累计用量；释放连接与临时缓冲 |
| 工具槽完成 | 当前 `batch` 与 `ordinal`、调用前校验的 `Registration` 身份与授权版本 | 已开始产生的真实副作用证据仍按原批次追加 `toolResult` 落盘（若会话已 `Close` 或日志只读则保留在关闭诊断并明确报告未持久化），绝不投给同位置的新批次 |
| 压缩 / 配置 / 切模型结果 | `instance`、预期 `pathEpoch`、`leaf` 与相关 `ConfigRevision` | 放弃候选，不写 `compaction` 条目；手动压缩失败或失效明确报告原因，不隐式重启新 Loop |
| 后台作业结果 | 会话 `SessionID`、`JobID + completionSeq` 去重键、`originLeaf` | 未重复消费前提下按 `originLeaf` 是否在当前叶祖先链上、以及 Run 状态决定：Run 处于 `running` / `waiting` 且在原分支 → `advance=true` 的 `note(modelVisible, source=job_result)` 条目，`waiting` 时唤醒续跑、`running` 时在下一安全边界进入下一 Turn 的 `History`；Run 处于 `stopping` / 已 `idle` / 已停止 → `advance=false` 旁路挂在当前叶，只发 `jobs` 事件与通知；已离开原分支 → 旁路挂 `originLeaf`，只发 `jobs` 事件与通知不唤醒；已停止 Run 不因它复活。作业状态每次变化与终态各发一次 `jobs` 事件，终态按去重键只发一次 |
| 日志写回执 | 所属租约实例、`Generation`、连续 `Revision` 区间 | 只推进匹配代次的水位；旧 `Replace` 代次完成后发现已有新代次时报告冲突诊断，绝不回写覆盖新文件 |

### 5.4 两阶段关停

1. `BeginDispose()` 同步设置原子 `disposed` 标志（此后 `Submit` / `SetModel` 等写入口立即返回 `ErrClosed`），注销 Runtime 内「新请求路由到本实例」的能力，直接调用活动 Run 与审批超时的 `CancelFunc`，向 C 信箱投 `disposeCmd`。
2. `Close(ctx)`：并发多次调用共享同一个 `done chan` 与结果变量（`sync.Once` 启动清理流程），调用方 `<-done` 或 `<-ctx.Done()`。清理流程在 C 串行上下文中推进：等 L 退出当前边界并回收未提交认领（未提交 Steer 尝试落 `MetaStore` 暂存）→ 停掉或回收本会话后台作业并取消工具执行 → 执行只读关闭 Hook（`OnEvent` 不再接受新事件）→ 把内存尾部补齐（含未配对的 `toolResult` 终态或 `unknown` 标记）发给日志写者并等待 `Sync` → 写 `state.json`（选叶与暂存）→ 释放 `.lease` 写锁 → 关闭订阅（发 `StateClosed` 或关闭订阅 `Next`）→ 释放 Runtime 会话表登记。清理上下文使用独立的有限超时（如 10s），不继承已取消的模型 ctx；清理超时仍未释放的租约保持锁定直到真实关闭完成，不提前解锁让另一进程写入损坏文件。`Close` 的调用方超时只解除该调用方等待。

## 6. 事件、快照与重连

- `Snapshot` 与游标 `N` 在 C 的同一串行点捕获（`Cursor{Instance, Seq: 当前最新已编号 Seq}`）。`Subscribe(ctx, cursor)` 在 C 串行登记订阅并记录补发上界：若 `cursor.Instance != 当前 instance` 返回 `ErrStale`；若 `cursor.Seq` 早于历史环最小序号或大于当前尾部 `Seq` 返回 `ErrGap`（大于尾部说明客户端游标来自另一实例或本地伪造）；否则补发 `(cursor.Seq, 上界]` 事件并接着推送实时事件（通过统一的发送队列或「登记进订阅者列表时快照其补发尾指针 + 之后新事件入同一订阅队列」保证无空洞无重复）。
- 高频 `EventMessage` 文本增量可在 C 编号前按 `(turn, attempt, block)` 合并相邻片段（如每 16ms 或累计 512 字节 flush 一次），但工具槽建槽、工具终态、审批建立/完成、Run 状态变更、输入 `Outcome` 变化、后台作业状态变更（`EventJobs`）、`EventSettled` 都是不可合并的边界事件。一旦分配 `Seq` 写入环就不可改写。慢消费者每订阅维护独立有界队列（256 条且 ≤1 MiB），写满标记 `overflowed`，由订阅 goroutine 向 `Next` 返回 `ErrGap`（或关闭并返回带 `ErrGap` 原因），不反向阻塞 C 或日志写者。
- **历史与 `Opaque` 隔离**：`EventHistory` 携带 `{EntryID, ParentID, Type, Revision, Written, Synced, SaveErr string}` 与面向 UI 的预览（不含 `Opaque`）；`EventMessage` 终态只带 `EntryID` 与 `message.Message.Clone()` 剥离 `Opaque` 后的展示副本。完整含 `Opaque` 的值仅在 `coding` → 日志写队列内部信封中传递并写入 `history.jsonl`。
- **`HistoryPage` 范围**：按**全树物理顺序**分页（不是只走当前叶路径），`HistoryItem.Children > 1` 标出分支点、`OnPath` 标出是否在当前叶回溯链上；分页令牌绑定 `instance / pathEpoch / Revision` 与最后条目，任一代次变化即失效。Branch / Fork 节点选择器据此枚举跨分支用户消息。
- 内部记录器（写日志）与策略 Hook **不订阅允许丢弃的观察环**：写日志走 C 直接发出的有序「日志写队列」（按 `Revision` 严格有序，写失败有重读核对与水位确认），`OnEvent` 订阅走异步尽力而为副本，两者互不替代。
- **后台作业事件**：`EventJobs` 载荷 `JobEvent{Job JobSummary, CompletionSeq uint64}`——作业状态每次变化发一次，终态按 `JobID + completionSeq` 去重只发一次（`CompletionSeq` 与 `note(job_result)` 条目的 `completionSeq` 同值，非终态为 0）。`Snapshot.Jobs` 与 `Jobs().List` 同源，重连或 `ErrGap` 后靠快照补齐作业表，宿主不必轮询。作业输出不持久化每视图游标：重连后以 `Snapshot.Jobs` 为准，从 `ReadOutput(0)` 重放当前有界缓冲（每次读取带字节上限）。

## 7. 持久化协议

### 7.1 存储端口完整签名

```go
// sdk/journal/store.go
package journal

import (
    "context"
    "io"
    "time"
    "github.com/amu/gax/sdk/message"
)

type Position struct {
    Generation string
    Offset     int64 // 字节偏移（相对当前物理文件起点）
}
type Store interface {
    Create(context.Context, message.SessionID, []byte) (Writer, error) // 首行完整且以 LF 结尾；目标已存在报 ErrExists
    Open(context.Context, message.SessionID) (Reader, error)           // 只读快照，不需要写租约
    Acquire(context.Context, message.SessionID) (Writer, error)        // 独占写租约（锁独立稳定租约文件）；成功后须重新读尾定位
    Delete(context.Context, message.SessionID) error                   // 删除整个会话目录（history.jsonl / state.json / blobs/）；有活跃写者时返回 ErrLeaseBusy
}
type Reader interface {
    Snapshot(context.Context) (io.ReadCloser, Position, error) // 流截止在捕获 Position.Offset，后续追加不可见；调用方负责 Close
    Close() error
}
type Writer interface {
    Reader
    Append(context.Context, Position, []byte) (Position, error) // 只接受 LF 结尾完整记录；条件 Append 按 Generation+Offset 核对；返回已写入位置，不含 fsync
    Replace(context.Context, Position, io.Reader) (Position, error) // 同目录临时文件写全量 + fsync + rename + 目录 fsync；返回新 Generation
    Sync(context.Context, Position) error                      // 持久化到该位置；崩溃恢复需显式调用
}

type Meta struct {
    Session    message.SessionID
    Revision   uint64   // 元数据记录自身 CAS 修订
    Position   Position // 发布选叶时的日志位置：界定已验证前缀与崩溃一致性，不用于推导叶
    Leaf       message.EntryID  // 选叶权威记录；"" 表示空根
    Archived   bool
    Draft      message.DraftState // 与 Inbox.SaveDraft 同源值类型
    Staged     []message.StagedInput
    CWD        string    // 规范化工作区路径（侧栏分组与 Resume 校验）
    Title      string    // 首条用户消息前若干字符（截断）
    EntryCount int       // 已写入条目数（侧栏与归档页「N 条消息」）
    CreatedAt  time.Time
    UpdatedAt  time.Time
}
type MetaFilter struct {
    CWD             string // 空 = 全部工作区
    IncludeArchived bool   // false = 只列未归档
}
type MetaStore interface {
    LoadMeta(context.Context, message.SessionID) (Meta, error) // 不存在返回 ErrNotFound（或零值 + bool；统一返回 error）
    SaveMeta(context.Context, uint64, Meta) (uint64, error)     // expectedRevision 乐观并发控制，返回新 Revision
    ListMeta(context.Context, MetaFilter) ([]Meta, error)       // 侧栏会话列表与归档列表；不打开大日志
    DeleteMeta(context.Context, message.SessionID) error        // 与 Store.Delete 一起用于彻底删除会话
}

type BlobStore interface {
    Put(ctx context.Context, sid message.SessionID, mediaType string, r io.Reader) (message.Blob, error) // 按会话目录隔离；流式计算 SHA-256/长度，临时文件写完后原子发布
    OpenBlob(ctx context.Context, sid message.SessionID, b message.Blob) (io.ReadCloser, error)
}

// NewMemory 返回同一内存后端的三个端口实现（显式赋给 Options.Store / Meta / Blobs）。
type MemoryBackend interface {
    Store
    MetaStore
    BlobStore
}
```

内存工厂函数 `journal.NewMemory() MemoryBackend` 返回同一内存后端的实例，调用方将其分别赋给 `Options.Store`、`Options.Meta`、`Options.Blobs` 三个字段。

- 包级哨兵错误在 `journal` 定义：`ErrNotFound, ErrExists, ErrConflict, ErrLeaseBusy, ErrUnsupported`，`sdk` / `coding` 映射到 `session.Err*`。`MetaStore` 文件后端写入时同样走临时文件 + fsync + rename + 目录 fsync；写入的 `Meta.Position.Generation` 必须匹配当前日志 `Generation`，否则拒绝保存陈旧选叶位置。
- 文件后端租约：会话目录为扁平 `~/.gax/sessions/<session-id>/`（无工作区维度），对其中固定 `history.lease` 文件加 OS 文件锁（如 `flock`/`fcntl`），加锁后在锁保护内重读 `history.jsonl` 的真实尾部偏移并构造 `Generation` 校验；`Rename` 替换 `history.jsonl` 不影响 `.lease` 上的锁。进程内另维护一张规范化会话目录路径的活跃写者 map 防同进程绕过锁库。对象不跨会话共享，删除会话即删除其 `blobs/`，无需引用计数回收。

### 7.2 原生 JSONL v1 线格式

文件首行为 Header（不是普通条目，无 `id`），后续每行一个 Entry：

```jsonl
{"type":"session","format":"gax","version":1,"id":"s1","generation":"g1","cwd":"/project","createdAt":"2026-12-29T08:00:00Z"}
{"type":"entry","id":"e1","parentId":null,"advance":true,"kind":"message","ts":"2026-12-29T08:00:01Z","payload":{"role":"user","content":[{"type":"text","text":"修复测试"}]}}
{"type":"entry","id":"e2","parentId":"e1","advance":true,"kind":"message","batchId":1,"ts":"2026-12-29T08:00:02Z","payload":{"role":"assistant","content":[{"type":"toolCall","id":"cA","name":"edit","arguments":{"path":"a.go","oldText":"1","newText":"2"}},{"type":"toolCall","id":"cB","name":"bash","arguments":{"command":"go test"}}]}}
{"type":"entry","id":"e3","parentId":"e2","advance":true,"kind":"message","batchId":1,"ordinal":1,"ts":"2026-12-29T08:00:03Z","payload":{"role":"toolResult","toolCallId":"cB","status":"ok","content":[{"type":"text","text":"ok pkg 0.3s"}]}}
{"type":"entry","id":"e4","parentId":"e3","advance":true,"kind":"message","batchId":1,"ordinal":0,"ts":"2026-12-29T08:00:04Z","payload":{"role":"toolResult","toolCallId":"cA","status":"ok","content":[{"type":"text","text":"updated a.go (+1 -1)"}]}}
{"type":"entry","id":"e5","parentId":"e4","advance":true,"kind":"compaction","ts":"2026-12-29T08:05:00Z","payload":{"coversUpTo":"e1","summary":[{"type":"text","text":"已完成 a.go 修复并通过测试。"}],"model":"claude-x"}}
```

| 字段 / 条目类型 | 编码约束 |
|---|---|
| Header | `format="gax"`、`version=1`、`generation` 属于当前物理文件。整文件 `Replace`（迁移/修复）写入新 `generation`；`Append` 保持同一 `generation`。高于 1 的版本拒绝以可写方式打开 |
| Entry 外层 | `id` 非空唯一；`parentId` 为 `null`（仅根条目允许）或已出现条目 `id`；`advance`（默认 true）决定普通推进是否改变当前叶；`ts` 为 UTC RFC3339（展示参考，拓扑只看 `parentId`）。`kind`：`message` / `compaction` / `meta_change`（模型、审批模式变更记录）/ `note`（本地命令说明、核实备注、作业结果等旁路或展示记录）/ `exec_start`（工具执行开始证据，`advance=false`）。`parentId` 规则：`advance=true` 条目接**当前叶**；`advance=false` 旁路条目接当时的叶（旧分支作业结果接 `originLeaf`），因此永不进入叶回溯链 |
| `message` payload | `{role, content:[...], stopReason?}`；内容块类型：`text`、`image`（`blob` 引用）、`toolCall`（`id, name, arguments` 对象）、`toolResult`（外层携带 `batchId, ordinal`，块内 `toolCallId, status, content, artifacts?, rawBlob?`，`synthetic:true` 标记崩溃修复补齐项；`content` 是模型最终可见文本（`AfterTool` 改写后），`artifacts` 来自 `Result.Artifacts`（模型可经 `read` 分页读取），`rawBlob` 来自 `Result.RawBlob`（工具原始完整输出，仅审计与 UI 展开，不进模型投影）、`opaque`（`scope, kind, data(base64)`） |
| 工具结果配对 | `batchId` 是该批助手消息条目分配的批次号。一批 `Call` 的结果条目共用该 `batchId` 与各自 `ordinal`；结果条目**不要求物理相邻**（批次中途可插入 `meta_change` / `note` / `exec_start` / 旁路记录），配对只按 `batchId` 归组 + `ordinal` 排序。工具执行开始证据在后台长任务或易丢证据场景可选写 `kind="exec_start"`（`advance=false`）记录；未写 `exec_start` 时崩溃恢复对无结果调用按 `unknown` 补齐，恢复文案不假装区分得更细 |
| `note` / `compaction` payload | `note`：`{source, modelVisible?, text, jobId?, completionSeq?, exitCode?, status?, artifacts?}`；`source="job_result"` 且 `modelVisible=true` 时投影为 `user` 角色文本 `[后台作业 <JobID> 完成 · 退出码 N] …`，`modelVisible` 缺省为 false 不进模型。`compaction`：`{coversUpTo, summary, model, usage}`；`coversUpTo` 是被摘要覆盖的最后一条路径条目，**无 `keepFrom` 之类第二切点** |

**模型投影算法（`internal/history` 纯函数，可 fuzz）**：
输入为沿 `leaf` 回溯 `parentId` 到根再反转得到的链；旁路记录（`advance=false`）不是叶的后代，天然不在链上。

1. **先过滤**：剔除不进模型的条目——`meta_change`、`exec_start`、`modelVisible` 缺省或为 false 的 `note`、以及任何内部记账条目。`note` 中 `modelVisible:true` 且 `source="job_result"` 的作业结果保留，编码为 `user` 角色文本消息。
2. **压缩**：取链上最后一个 `compaction` 条目为准；丢弃 `coversUpTo` 及其之前的模型可见消息，在 `coversUpTo` 之后插入一条 `user` 角色的摘要消息（`compaction.summary`），其后保留 `coversUpTo` 到叶的完整链。`compaction` 条目自身不作为消息出现。
3. **工具结果归组**：把链上所有 `toolResult` 按 `batchId` 归到其所属助手消息之后，组内按 `ordinal` 升序排序（**不依赖物理相邻**；若同 `batchId` 同 `ordinal` 出现两条且指向同一调用，保留首个非 synthetic 的真实结果；无法裁决则判只读损坏并报告，不静默发冲突给模型）。
4. **配对校验**：输出给 `Request.History` 前检查每个 `role=assistant` 的 `Call` 后面紧跟的投影工具结果恰好覆盖该批全部 `Call` 的 ID（`CallID` 匹配，`Result.For` 配对）；不足则该路径不可用于发模型（若是内存活路径则先由 C 补齐槽位，历史重开先走修复）。
5. **`Opaque`**：仅保留 `Scope` 与当前目标 Provider/协议/端点/模型兼容的块（账号标签变化时按策略判定，保守剥离重编码）。

### 7.3 写失败、水位与重开修复

- C 在内存中先给条目分配逻辑 `Revision`（从打开时重放最大 `Revision` 或按内存索引单调递增计数，不依赖文件行数）并通过有序写队列发给 W。W 按序 `Append`；多个小 `Append` 可以合并一次 `write(2)`，但若合并写返回部分字节数，W 在同一租约下重读当前 `Offset` 之后的字节，与预期拼接字节逐字节比对：完全一致则确认全部写入；部分匹配则截断该临时脏尾前**禁止**直接覆盖，改用同 `Replace` 原子重写完整已知前缀（新 `Generation`）恢复一致状态，再续写后续条目。无法恢复一致时停写并上报「未保存 + 持久性未知」，C 暂停新副作用但允许用户查看与导出内存尾部。
- `Sync(pos)` 完成后 W 回报「已同步到逻辑修订 R」，C 用连续区间账本推进 `Snapshot.Written` 与 `Synced`（只有从当前连续起点不间断确认才前进，防跳号虚报）。C 发布选叶 `SaveMeta` 前确认 `Meta.Position.Offset` 之前的日志已 `Synced`（或至少已 `Write` 且与元数据同次崩溃语义一致；契约采用**必须先 Sync 再发布选叶元数据**，保证 `state.json` 引用的字节断电后也在盘上）。
- **重开修复细节**（`Acquire` 后、运行 L 启动前完成）：
  1. 读取有效完整前缀，建立条目索引。`state.json` 的 `Leaf` 是选叶权威记录：若 `Position.Generation` 与当前文件一致、`Position.Offset` 正好落在某完整行末尾、且 `Leaf` 在该位置之前的已验证前缀内（`Leaf==""` 表示空根，位置取 Header 行尾），则以 `Leaf` 为临时叶，再应用 `Position.Offset` 之后所有 `advance=true` 条目得到候选叶；否则用从头按物理顺序重演 `advance=true` 得到的叶并标记 `LeafRecoveredFallback=true`。**不得**用「`Position.Offset` 对应的条目」当临时叶——那会把叶推到文件尾部主链。
  2. 以当前叶路径上最后一个 `compaction` 覆盖点之后的路径尾部做未闭合检查：对最后一个助手 `Call` 批次（按 `batchId` 归组，不要求物理相邻），找出没有真实结果 `toolCallId` 的调用项。
  3. 若有缺项：只为缺项按声明 `ordinal` 顺序补 `toolResult`（状态 `unknown`，`synthetic:true`，文本说明「会话中断，工具是否已执行及副作用未知，请先检查现场」；若能从审批记录证明该调用从未获准执行则标 `denied` / `canceled`）。若文件尾部存在截断脏行，先把原文件复制为 `history.corrupt-<ts>.jsonl` 留证，再在同租约下截断到最后一个已验证完整 LF 偏移。随后使用**单次 `Replace` 原子写入**新文件（含新 `Generation`，已知完整前缀原字节 + 追加的合成条目 + 若有选叶修正一并写入新 Header/新位置），fsync + rename + 目录 fsync 后更新 `state.json`（新 `Position` 与 `Leaf`）。由于选叶与工具补齐在同一个新文件中原子发布，**第二次打开不会看到「结果已写但退出标记没写」的半截状态**，不会重复补写。
  4. 只读 `Open` 或 `ReadOnly=true` 跳过第 3 步：在展示投影里为缺失调用生成临时虚拟 `unknown` 结果保证界面能渲染配对，但不写回文件。

## 8. 内核验证项与契约缺口表

### 8.1 验证项（实现必须提供的证据，不是已运行测试）

所有 K 项先以「离线 `Provider`（带精确屏障）+ 内存 `journal.NewMemory()` + 手动 `Clock` + 可控工具」驱动，再把关键路径替换为文件 Store、真实 bash 子进程重跑；竞态用测试屏障停在指定边界，不用 `sleep` 猜顺序。用 `-race` 跑相关包；JSONL 解码、父链切点、工具结果按 `batchId` 归组重排与旁路过滤、重开修复用 fuzz 测不变量。

| 项 | 最小反例与判定 | 批次 |
|---|---|---|
| K01 接纳与取消幂等 | 并发同 `PromptID` 提交（同内容与不同内容）、提交与 ctx 取消同时发生；至多一次入队。运行中 `Prompt` 必拒绝；`Steer` 指向过期 `Target` 拒绝。`Continue=true` 在运行中拒绝、空历史拒绝，续跑不追加用户消息；命中 `Command` 的输入在运行中也按命令处理且同 ID 不重复执行副作用。`WaitRun(r1)` 在 r1 完成 r2 紧接启动时只返回 r1 结果；`WaitForSettled` 只在无队列、无认领交接后返回并给出 `settled` 游标 | 批次 1 |
| K02 认领撤回与汇合无死锁 | 屏障停在「L 持有 `claimID` 未提交」时并发 `Abort(Withdraw)` 与 `Abort(Interrupt)`：结果与 §3 表一致，无重复草稿，无丢输入；L 在 `askCoordinator` 等待时 C 处理其他任务并触发取消，L 在超时内退出且 C 从不阻塞。`claimID` 重复 `commit`（回包丢失重试）历史只追加一条 | 批次 1 |
| K03 工具批次乱序与证据落盘 | 分别测并发上限=1 与上限=4：A（慢写）/B（快写）/C（等 A）混合审批拒绝与 Hook 超时；B 的 `toolResult` 在 A 完成前已 Append 进 Store；模型投影严格为声明序 A→B→C；未知范围 `write` 与已知路径 `write` 不并发（3×3 冲突表）；批次中途插入 `meta_change` / `note` / `advance=false` 旁路记录后投影仍为声明序且不拒发；在 A 未完成时杀掉模拟进程（不跑正常 Close）重开：B 的真实结果不被补成 `unknown`，只给缺失项补 `synthetic` 记录；连续打开两次比对第二次文件字节无变化 | 批次 1 |
| K04 后台 Shell 唤醒与双 Shell 隔离 | 后台作业在派发函数返回前完成、在接管确认前/后重发完成通知：只投递一次；`bash` 超时转后台时该槽以 `ResultOK` 终结并给出 `JobID`；作业结果写成 `note(modelVisible, source=job_result)` 而非 `toolResult`，唤醒后下一次 `Generate` 的 `History` 通过完整配对与 Provider 编码；`idle` 时默认不自动起模型请求，`waiting` 时交付续跑，Run 仍在 `running`（模型未让出）时完成的作业以 `advance=true` 写入当前叶并在下一 Turn 的 `History` 可见；`waiting` 期间提交 `Steer` 立即重启 L 并在新 Turn 交付、不等作业；`originLeaf` 非当前祖先只写旁路不唤醒新分支；作业状态变化与终态各发一次 `jobs` 事件且终态按去重键不重复，`Snapshot.Jobs` 与 `Jobs().List` 一致；用户 PTY 与 Agent Shell 互不影响 | 批次 1（双 Shell 后端）/ 批次 2（用户 PTY 桌面联测） |
| K05 视图快照、环溢出与 Hook 隔离 | 快照与订阅之间插入完成事件，再溢出历史环：订阅端要么连续读到无空洞事件，要么拿到 `ErrGap`/`ErrStale` 并靠 Snapshot+HistoryPage 恢复，不重复批准审批；`BeforeRequest`/`AfterTool` 注入 panic 与超时：按策略保留原行为或否决请求，不落 `Opaque` 到 `Event`；`OnEvent` 永久阻塞消费者不影响会话完成与落盘 | 批次 1 |
| K06 树与存储一致性 | 选旧叶后只切叶不发消息再重开（含 Navigate 到中间叶与空根 `Leaf==""`）：`Meta.Leaf` 为权威，重开后叶与 `Snapshot.Leaf` 一致；`SaveMeta` 失败时内存叶不变；追加 `advance=false` 旁路用量记录；写队列中途注入 `Append` 部分字节与磁盘写失败；双进程 `Acquire` 争用只有一个拿租约；`Replace` 后旧 `Writer` 拿旧 `Position` 再 `Append` 必须被拒绝（代次不匹配） | 批次 1 |
| K07 释放与扩展权限边界 | 日志写者被测试屏障阻塞时两个 `Close` 并发、其中一个 ctx 超时：另一个继续等真实清理完成，租约未提前释放，会话写入口立即 `ErrClosed`；`Interactive=false` 下任何需审批工具都返回 `ResultDenied`；`Command` 与 `Hooks` 无法取得绕过审批执行工具的能力；`Inbox` 只能操作未认领项、暂存与草稿，不能释放已认领未提交项 | 批次 1 |
| K08 会话目录、配置信任与资源发现 | `Runtime.List` 只读 `MetaStore` 即给出 `CWD / Title / EntryCount / CreatedAt`（不打开日志）；`Archive` / `Delete` 的 `ErrBusy` 边界成立且删除会清理本会话 `blobs/`；项目配置只能收紧（`yolo`→`write` 生效、试图放宽硬拒绝被拒）；损坏 `config.yml` / `models.yml` 报具体文件与行号不伪装空配置；`.env` 默认禁读且 `read` 不能绕过；Skill 同名按项目 > 用户 > 内置裁决并记录来源；`Resume` 时 `CWD` 与 `Meta.CWD` 不一致仍可打开、工具用新 `CWD` 并发 `workspace_changed` | 批次 1 |
| K09 写前版本复核与编辑协议 | `edit` / `write` 在磁盘指纹与读取时不一致时拒绝写入并返回最新片段，不覆盖外部或用户终端改动；写后返回真实 unified diff；`edit` 两种表示（`replace` / `patch`）按配置二选一投影；多文件部分失败如实逐文件报告、不谎称全批回滚 | 批次 1 |

### 8.2 内核契约缺口登记表

规则（与 `DESIGN.md` §1.1 对齐）：当 `architecture.md` 行为契约与本文件签名冲突时，先在此登记（状态 `open`），由架构维护者裁决并**同步修改签名**；禁止在实现里用未登记的全局变量、类型断言后门或私有接口绕过本契约。`go-kernel.md` 的类型变更若改变外部可观察行为，必须同时改 `architecture.md`。

| 编号 | 冲突描述（行为条款 ↔ 当前签名） | 状态 | 裁决与签名修订 |
|---|---|---|---|
| G01 | 审批三档：`write` 与 `always-ask` 行为相同，且与稿面「读写自动」相反 | fixed（v4.1 / v2.1） | `architecture.md` §6.2 `write` 行改为「`read` 与 `write` 自动允许、`exec` 需确认」；S3 增加 `Effect=Write` 三档差异断言 |
| G02 | 选叶恢复：内核 §7.3 用「位置对应条目」当临时叶，架构 §4.4 用 `Meta.Leaf` | fixed | 内核改为以 `Meta.Leaf` 为权威（空根特判、删除「向后重演推导叶」）；`Meta.FileGeneration` 与 `LogPosition` 合并为 `Position`；K06 增加中间叶与空根重开 |
| G03 | 工具结果「物理连续段」假设与 `parentID` 接上一物理条目冲突；`kind` 词表有 `reset` 残留、`exec_start` 未进表 | fixed | 主线条目 `parentID` 一律接当前叶、旁路接当时的叶；投影改为先过滤再按 `batchId` 归组 + `ordinal` 排序；`kind` 白名单补 `exec_start`、删除 `reset` |
| G04 | 后台作业结果写成 `toolResult` 会重复配对或产生孤儿 `Call` | fixed | 结果改为 `note(modelVisible, source=job_result)`；`bash` 转后台时槽立即以 `ResultOK` 终结；S8 / K04 断言唤醒后 `History` 合法 |
| G05 | 手动 `Compact` 复用 `Abort(Interrupt)` 会卡住 Steer 并伪造 `stopped` | fixed | 手动与自动压缩统一走 Turn 安全边界挂起执行，Run 不中断、Steer 队列不动 |
| G06 | 公开接口缺会话管理、草稿、暂存与单条撤回；存储寻址缺工作区维度 | fixed | `Runtime` 增 `List / Archive / Delete / OpenSessions`；`Session` 增 `Inbox`；`Meta` 增 `CWD / Title / EntryCount / CreatedAt`；布局扁平化为 `sessions/<session-id>/`；`BlobStore` 方法加 `SessionID`；`Store.Delete` / `MetaStore.DeleteMeta` / `ListMeta(filter)` |
| G07 | 资源冲突规则漏「一未知一已知」组合 | fixed | 改为显式 3×3 规则（未知 `write`/`exec` 与所有后序互斥等）；K03 增加用例 |
| G08 | `models.yml` → Provider 实例装配与 `Reload` 替换未定义；`Options.Providers` 键冲突规则与架构 §7.2 矛盾 | fixed | 定死：内置工厂按 `apiType` 实例化、`Options.Providers` 覆盖同 `providerID`、仅协议保留字冲突报错、`Reload` 生成新路由快照供下一次请求使用 |
| G09 | `AfterTool` 改写持久化二选一未定 | fixed | 定死：`content` ＝ 模型可见文本（Hook 后落盘），原始输出存 `rawBlob` / `artifacts` |
| G10 | `Final` 无元数据字段却承诺说明 Thinking 档位映射 | fixed | `Final.Notes []string` |
| G11 | `StopLength` 无处置规则；「继续请求」无 API 落点 | fixed | §5.3 增加 `StopLength` 行；`Input.Continue` 语义；半截助手消息不落盘；S5 拆 S5a / S5b |
| G12 | `EventPayload` 无导出具体类型；`HistoryPage` 范围与分支点信息缺失；`ContextUsage` 缺输出 token | fixed | 补 `InputEvent / RunEvent / MessageEvent / ToolEvent / InteractionEvent / HistoryEvent / SettledEvent`；`HistoryItem` 增 `Children / OnPath`，`HistoryPage` 定为全树物理顺序；`ContextUsage.OutputTokens` + `Snapshot.Usage` |
| G13 | `Command.Run` 执行归属、运行中命令、`FollowUpPrompt` 撞 `run_active_use_steer` | fixed | worker goroutine 执行、空闲与运行中都可提交、`NextPrompt` 由协调者按空闲/运行中选 `Prompt`/`Steer`、`Receipt.FollowUp`、同 ID 不重复执行 |
| G14 | `.env`「询问或禁读」二选一未定；`Branch` 活动 Run 允许性两处矛盾；`WaitForSettled` 不回游标 | fixed | `.env` 默认禁读；`Branch` / `Fork` 一律要求无活动 Run；`WaitForSettled` 返回 `Cursor` |
| G15 | 重试归属两层且 Attempt 用量不可表达；`Scope.Account` 允许密钥派生值；`internal/prompt` 归属矛盾；L 生命周期与 C→L 通道语义未闭合 | fixed | 重试与退避收敛到 `internal/ai`（适配器 `MaxAttempts=1`）；`Account` 只允许 `env:` / `acct:` 标签；`internal/prompt` 归 `agent` 调用；§5.1 增规则 6 与非阻塞覆盖写通道 |
| G16 | 持久 bash「超时转后台后继续复用同一进程」的命令所有权与输出归属未闭合 | **open** | 需 1–2 天 spike（帧协议、`&`、重定向、`cd` 同步、转后台后立即发新命令）后裁决；候选方案为「同一 Shell 同一时刻只跑一条命令，转后台后前台另起干净 Shell」。裁决前不实现 `internal/shell` 的并发路径 |
| G17 | Viva 桌面主线程约束、事件跨线程投递与 VT 仿真选型未验证 | **open** | 批次 2 前置 spike；影响 `cmd/gax` 入口文件拆分（按 §1 导入图门禁命名：`main.go` + `cli.go` 默认构建，`desktop.go` 带 `desktop` 标签）；VT 引擎按架构 §6.5 优先验证 motty 移植可行性 |
| G18 | `DraftState` 在 `sdk/session` 与 `sdk/journal` 重复定义；`Card.Ordinal` 为 `uint64` 而 `tool.Invocation.Ordinal` / `Earlier.Ordinal` 为 `int` | fixed（v2.2） | `DraftState` 下沉到 `sdk/message`（与 `StagedInput` 同处），`Inbox.SaveDraft` 与 `Meta.Draft` 共用；`Card.Ordinal` 改 `int` |
| G19 | 后台作业在 Run 仍 `running`（模型未让出）时完成，架构 §4.1 / §6.4 与本文件 §5.3 只定义 `waiting` 与 `idle` 两档归属，结果会被写成 `advance=false` 旁路而永不进模型；架构 §3.2 状态图声明 `waiting` 可被用户输入转回 `running`，但正文与 K04 无对应规则 | fixed（v4.2 / v2.2） | 归属改为按 Run 状态三档：`running` / `waiting` 且在原分支 → `advance=true` 的 `note(modelVisible)`（`waiting` 唤醒续跑、`running` 在下一安全边界进下一 Turn）；`stopping` / `idle` / 已停止 → 旁路挂当前叶；离开原分支 → 旁路挂 `originLeaf`。`waiting` 期间 Steer 由 C 立即重启 L 并在新 Turn 认领交付；K04 / S8 补断言 |
| G20 | §5.2 声明「默认限额集中定义」，但审批超时、`bash` 超时、`OnEvent` 队列、增量合并、压缩阈值、`Close` 清理超时、附件上限、终端回滚默认散落在架构与正文；退出总截止（5s）短于单会话清理超时（10s）；终端回滚默认（5000）与设计稿（10000）不一致 | fixed（v4.2 / v2.2） | §5.2 补齐 8 行默认限额；架构 §8.1 退出总截止改为不短于单会话清理超时；终端回滚默认统一 10000 行 |
| G21 | `models.yml` 接口类型只列 `anthropic` / `openai-compatible`，但架构 §1.1 与批次 1 承诺离线确定性 Provider、设计稿预设表含离线 `Demo`；模型条目「支持的 Thinking 档位」在设置页无对应字段 | fixed（v4.2 / v2.2） | 接口类型补 `demo` 保留字（无 Endpoint / 密钥），`Options.Providers` 冲突规则同步；Thinking 档位声明改为可选、缺省由适配器映射 |
| G22 | 架构 §4.3 把 `note` 整体列为「不进模型」，与 §4.1 / §6.4 作业结果 `note(modelVisible)` 进模型矛盾（本文件 §7.2 步骤 1 口径正确）；§4.1 把旁路条目称为「叶的兄弟节点」（实为当时叶的子节点）；条目字段名（`type` / `timestamp`）与 §7.2 线格式（`kind` / `ts`）不一致；架构 §2.1 分层图把 `history` 直接指向 `internal/store` 且缺 `internal/providers` | fixed（v4.2） | 架构 §4.3 改为只剔除 `modelVisible` 缺省 / false 的 `note`；§4.1 修正归属描述并采用线格式字段名；§2.1 分层图改为 `history → sdk/journal`、`ai → sdk/model`，`internal/store` / `internal/providers` 由 `sdk` 装配；架构图索引 §1 / §5 同步 |
| G23 | 架构 §4.1 ② 与 §6.4 ② 承诺后台作业完成时发 `jobs` 事件与 UI 通知，但本文件 `EventKind` 没有 jobs 载荷、`Snapshot` 也没有作业字段，宿主只能轮询 `Jobs().List` | fixed（v4.3 / v2.3） | `EventKind` 增 `EventJobs = "jobs"`；新增载荷 `JobEvent{Job JobSummary, CompletionSeq uint64}`（终态按 `JobID + completionSeq` 去重只发一次，`CompletionSeq` 与 `note(job_result)` 同值）；`Snapshot` 增 `Jobs []JobSummary`（与 `Jobs().List` 同源，供重连补齐）；`EventJobs` 列入不可合并边界事件；架构 §3.1 / §4.1 / §6.4 / §9.2 与 K04 同步 |
| G24 | `tool.Registration` 声明 `Approval.NeedsConfirm` 与 `Concurrency.Limit` 且有可观察行为，架构 §6.1 / §6.2 未覆盖 | fixed（v4.3 / v2.3） | 架构 §6.1 补声明项；§6.2 裁决顺序补「工具自带 `NeedsConfirm` 在模式裁决之后仍强制询问、`yolo` 不能放宽」，执行阶段补工具粒度并发上限 |
| G25 | `rawBlob` 出现在架构 §6.1 与本文件 §7.2 线格式，但 `message.Result` 无对应字段，无法落盘 | fixed（v2.3） | `message.Result` 增 `RawBlob *Blob`（`Clone()` 一并深拷贝）；明确 `Artifacts`（模型可经 `read` 分页读取）与 `RawBlob`（原始完整输出，仅审计与 UI 展开，不进模型投影）的分工 |
| G26 | `Session.PutAttachment / OpenAttachment`（单件上限、可见性校验）是公开宿主入口，架构 §3.1 窄接口表未列 | fixed（v4.3） | 架构 §3.1 增「附件」行，限额引用本文件 §5.2（默认 20 MiB） |
| G27 | 三张依赖图不一致：架构 §2.1 画 `agent → internal/shell`；本文件 §1 只画 `agent → sdk/tool`，且内部包职责段落缺 `tools / shell / jobs / compact / ai / providers`；架构图索引 §1 缺 `agent → internal/tools` 并把 shell 与 jobs 合成一个节点 | fixed（v4.3 / v2.3） | 统一为：`sdk` 构造 `internal/tools / shell / jobs / compact / ai / providers` 并按会话注入；`agent → internal/tools → internal/shell`（`bash` 经 `Registration.New(sessionID)` 取会话 Shell，`tool.Invocation` 不带 Shell 句柄）；`coding → internal/jobs`；本文件 §1 补内部包表与两条边，图索引 §1 拆分节点并补边 |
| G28 | 设计稿「关于 → 致谢」已写死 `internal/term 移植自 motty`，而 VT 引擎选型随 G17 spike 未定稿 | **open** | G17 定稿为 motty 时无需改稿；改选其他库时按 `DESIGN.md` §8.1 改关于页并同步 LICENSE / NOTICE；裁决前实现不得据现稿写 `THIRD_PARTY_NOTICES`（`DESIGN.md` §8.3 TC-19） |
| G29 | 架构 §4.2 / §4.4 用 `state.json` 的 `leafID` 描述选叶权威，本文件 `Meta.Leaf` 是同一字段的另一写法，易读成两个字段 | fixed（v4.3） | 架构 §4.2 的 `state.json` 条目标注「`leafID`＝内核 `Meta.Leaf` 的落盘字段名」，§4.4 沿用同一字段名 |
| G30 | 架构 §7.1 要求 `~/.gax/models.yml` 增删服务商 / 模型、原子保存、记录全局默认、解析失败显示错误态并重试，批次 2 §3.1.5 还要求「连接测试（不发送用户历史、不计入任务）」；但 `Runtime` 只有 `Open / List / Archive / Delete / OpenSessions / Close`，没有目录读写、全局默认或连接测试入口，`Reload(ReloadConfig)` 是会话级且只返回错误 | **open** | 建议：`Runtime` 增目录端口（形如 `Providers() Catalog`：`View` 返回服务商 / 模型 / 启用状态 / 密钥「已设置 / 未设置」/ 解析错误态（文件 + 行号）；`SaveProvider / RemoveProvider / SaveModel / RemoveModel / SetDefaultModel` 原子写 `models.yml` 并返回目录修订；`TestConnection` 只做一次最小请求，不携带历史、不写用量与日志）；裁决前批次 2 的模型设置（8 页）与连接测试不可实现，UI 不得用 `Generate` 冒充测试 |
| G31 | 本文件 §1.1 的 `Open` 步骤写「读取 `MetaStore` 恢复选叶 / 草稿 / 暂存 / 审批模式与 `cwd / title / entryCount / createdAt` → 恢复模型与工具视图」，但 `Meta` 没有审批模式、模型或 Thinking 字段；`meta_change` 条目只记录变更，且不保证在叶路径上，`Navigate` 后是否回滚未定义 | **open** | 建议：会话级审批模式与模型 / Thinking 选择作为 `Meta` 字段随 `SaveMeta` 以同一 CAS 持久化，`meta_change` 只作历史可见记录；`Navigate` 不改选择，`Branch` / `Fork` 复制当前选择；或改 §1.1 措辞为「从当前叶路径最后一个 `meta_change` 重放」，并规定其 `advance` 语义与 `Navigate` 行为 |
