# gax Go 内核设计 v2.6（精简核心）

适用范围：`github.com/amu/gax`，Go 1.26，行为基线 [架构设计 v4.6](architecture.md)。本文规定公开 Go 类型、包依赖、goroutine 所有权、跨执行者汇合协议与持久化格式。代码块按首行路径分包，可独立做类型检查；只列影响并发、可替换性或兼容性的签名。本文是拟议契约，不代表仓库已有这些包。**v2.1 修订**：补齐会话管理与草稿/暂存/单条撤回接口、事件载荷具体类型、扁平存储寻址与 `Meta` 侧栏字段、`Final.Notes`、`StopLength` 与 `Input.Continue`、工具结果 `rawBlob` 与 `note(modelVisible)` 作业结果条目、投影改为先过滤再按 `batchId` 归组、选叶恢复以 `Meta.Leaf` 为权威；逐项裁决见 §8.2。**v2.2 修订**：`DraftState` 下沉到 `sdk/message`，消除 `session` / `journal` 两处重复定义；`Card.Ordinal` 与 `tool.Invocation.Ordinal` 统一为 `int`；§5.2 补齐此前散落在正文的默认限额；后台作业结果在 Run 运行中（未让出）的归属与 `waiting` 期 Steer 唤醒写入 §5.3 / K04；`Options.Providers` 保留字补 `demo`；G17 入口文件名对齐 §1 门禁。**v2.3 修订**：§1 补齐 `internal/tools / shell / jobs / compact / ai / providers` 的包边界与装配归属（`agent` 持注入的 `internal/tools` 实例，`bash` 经 `Registration.New(sessionID)` 取本会话 Shell，依赖边为 `agent → internal/tools → internal/shell`）；`message.Result` 增 `RawBlob`（`rawBlob` 线格式字段此前无类型落点）；按 G23 裁决新增 `EventJobs` / `JobEvent` 与 `Snapshot.Jobs`（后台作业不再只能轮询）；删除「代码块已 `go vet ./...` 通过」的表述——仓库当前没有任何 Go 包（`go vet ./...` 只报 `matched no packages`）。**v2.4 修订**：按 G32–G35 裁决闭合 4 处新发现契约缺陷（均 fixed）：①`Navigate` 改为非阻塞两阶段 `SaveMeta`（C 不阻塞等盘，回执 `metaSaved` 走优先控制槽提交内存叶，`pendingNav` 期间冲突入口按契约拒绝）；②区分逻辑 `Revision`（仅对入日志条目连续编号，纯 `Navigate` 不改）与 `Meta.MetaCASRevision`（`Meta` 字段改名，`state.json` 落盘 `metaRevision`）；③崩溃重开未配对 `Call` 统一补 `status=unknown, synthetic=true`（删除无持久证据的审批记录/`exec_start` 细分，保留运行期已持久化的真实结果，去掉未定义的 `state.json` 中断标记字段引用，并明确已持久化合成结果参与配对排除以防二次补写）；④租约锁文件统一命名为 `history.lease`。K03 / K06 / §3.1 / §5.1 / §5.3 / §5.4 / §7.1–7.3 同步修订，架构 §9.2 S4 / S7 同步加断言；G32–G35 登记于 §8.2。**代码块验证状态（2026-12-29）**：按首行路径把 10 个文件级代码块抽取到临时模块后 `go vet ./...` 与 `go build ./...` 全部通过（另 1 个 ```go 块为正文内嵌 `select` 片段）；`gofmt -l` 会列出全部 10 个文件块（文档用 4 空格缩进、非 gofmt 规范，抽取后需自行 gofmt）；仓库内仍无 Go 包，行为验证项见 §8.1；§8.2 登记 G01–G35，**v2.5 起全部 `fixed`（当前无 `open` 契约缺口）**。**v2.5 修订**：按 G16 / G17 / G28 / G30 / G31 裁决闭合剩余全部 open 项：①G16 持久 bash 定死「非交互管道 + 独立控制 FD 随机 token 的 `END` 帧完成判定（不等管道 EOF）」；前台超时转后台把原 Shell 进程连同输出缓冲移交 `internal/jobs` 跑到自然退出并回收，前台立即以最后同步 `cwd` 新起干净持久 bash（`export` 变量/别名不跨进程迁移并在结果文本如实说明）；显式后台命令直接起独立一次性 bash 交 `jobs`，不占持久前台 Shell；移除「并发路径不实现」限制。②G17 入口定为 `main.go` + `cli.go`（无标签）与互斥 `entry_headless.go`（`!desktop`）/ `desktop.go`（`desktop`，含 `init` `runtime.LockOSThread()`）；`internal/ui` 无标签只由 `desktop.go` 引用；跨线程 UI 更新唯一走 `app.Delivery`（`Post` 检查 false、`PostLatest` 仅传完整幂等快照且复用 slot），阻塞型 `Session`/`Catalog` 调用全部在 worker goroutine。③G28 VT 定稿源码移植 `t8y2/motty`（Apache-2.0）`internal/term` 固定提交 `e9d9521e788975a5b9b8efe755b2b03e24f5e8bc`，本地 `KeyEvent` 类型替代 `gfx`、`text/find` 调用替换为内部纯标准库实现；去 Viva 耦合预验证上游 55 个测试文件在 Go 1.26.0 全部通过且 0 非标准库依赖，关于页 motty 致谢保留不改。④G30 新增公开 `model.Catalog`（`Runtime.Providers()` 返回，后端 `internal/catalog`）与 `Options.ModelsFile`，覆盖 CRUD、`CatalogRevision` CAS + 文件指纹冲突、`pg-settings-model-error` 错误态与重试拒绝覆盖、`Impact` 跨会话影响预查、最小隔离 `TestConnection`。⑤G31 `Meta` 增 `ModelProvider / ModelID / ThinkingLevel / ThinkingBudgetTokens / ApprovalMode` 字段随 `SaveMeta` 单飞 CAS 持久化，明确恢复优先级与生效点；`meta_change` 固定 `advance=false` 仅作展示；`Navigate` 不回滚模型/审批选择，`Branch`/`Fork` 复制当前选择。新增 K10、扩充 K04 / K08，配套架构 S8 / S12。**v2.6 修订（2026-12-29）**：按 **G36** 将桌面 UI 框架由 Viva 替换为专为 gax 打造并随 gax 协同迭代的 **Kite**（`github.com/amuluze/kite` `v1.5.0-rc.1`，壳层 `github.com/amuluze/kite/app`、核心 `github.com/amuluze/kite/ui`，钉版 commit `6776da16b055460a14cf5416bf06e59f33ee70cf`）：桌面入口改为 `app.NewApp` → `a.NewWindow` → `a.Run()`（主线程 `LockOSThread`），跨线程投递改为目标窗口 `w.Engine().Post` 上的 `internal/ui` `uiDelivery` 门面（每 slot 最多 1 个在途闭包合并快照；直通 `Post` 必查 `bool`，Kite 中 false 仅表示引擎关闭）；`Signal` 只在窗口 UI 线程写；键事件改由 Kite `ui.KeyEvent` 在 `internal/ui` 转换。G01–G36 当前全部 `fixed`（仅指文本契约闭合；G36 中的 K-IME / K-CANVAS / K-VET / K-BUILD / K-SOAK 协同工程项尚未交付验收，详见 §8.2 汇总）。上方 v2.5 段里的 `app.Delivery`/`PostLatest`/`去 Viva 耦合` 等表述仅作历史记录。

**核心决定：会话协调者独占运行状态与终态；主 Loop 独占当前执行进度；日志写者独占文件偏移与租约。三者通过带身份的值和容量受限的消息交接。进程内扩展只通过 `sdk/tool`、`sdk/model`、`sdk/extension` 与 `sdk/journal` 四类公开端口注入。**

## 1. 包边界与装配

```mermaid
flowchart TD
    Hosts[cmd/gax Headless 默认 · desktop 标签引入 ui] --> SDK[sdk 装配根]
    EXT[进程内扩展] --> ExtPkg[sdk/extension · sdk/tool · sdk/model · sdk/journal]
    SDK --> Coding[internal/coding]
    SDK --> Adapters[internal/store · internal/tools · internal/shell · internal/jobs · internal/providers]
    SDK --> CatalogImpl[internal/catalog]
    CatalogImpl --> Model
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
| `sdk/model` | `Provider`、`Request`、`ThinkingConfig`、`Delta`、`Final`、`Usage`、`Error`、`AuthResolver`、`Catalog` 接口及 `CatalogView / ProviderSpec / ModelSpec / ModelRef` 等目录值类型与 `ErrCatalog*` 哨兵错误；依赖 `context / time / errors / message` | 引用 `session`、具体存储或 GUI；在 `Request` 或 `Catalog` 返回值携带凭据原值 |
| `sdk/tool` | `Registration`、`Tool`、`Depender`（可选接口）、`Effect`、`Resource`、`Invocation`、`Progress`；依赖 `message` | 引用 `internal/*`、窗口句柄或会话消息数组 |
| `sdk/journal` | `Store / Reader / Writer / Position`、`MetaStore / Meta / MetaFilter`、`BlobStore` 与 `NewMemory()`；三端口均以 `SessionID` 寻址；`Store.Delete` / `MetaStore.DeleteMeta`；依赖 `message` | 判定 Run 状态；启动模型；依赖 `session` |
| `sdk/session` | `Session` 与 `Control / Inbox / Tree / Observer / Config / History / Jobs` 窄接口及值类型（含事件载荷具体类型）；依赖 `message`、`model` | 引用 `internal`、`sdk` 根包或具体存储实现 |
| `sdk/extension` | `Command`、`SkillSource`、`Hooks` 三点位类型；依赖 `message`、`model`、`session` | 持有会话可变状态写指针或绕过审批的工具执行器 |
| `sdk`（根） | 唯一装配根：`New(ctx, Options)`、`Runtime`（含 `Providers() model.Catalog`）、`OpenOptions`、`Clock`、`IDGen`；内部构造 `internal/catalog` 注入 `model.Catalog` | 导出 `internal/*` 具体类型；用全局变量记录「当前会话」 |

**内部包职责边界**：`internal/coding` 实现 `sdk/session.Session`（会话协调者，管接纳票据、Steer 队列与认领、暂存、Run 状态、审批挂起、`Revision/Seq`、历史内存索引），不解析 SSE、不生成补丁 diff 字节细节、不调窗口；`internal/agent` 只做单 Loop 的 Turn/Attempt 循环、请求快照准备、流消费与工具批次驱动，通过端口函数与 `coding` 交接，不导入 `coding` 或 `store`；`internal/prompt` 是纯函数库（系统提示块组装、工具 Schema 投影、Skill 索引渲染），由 `internal/agent` 在工作 goroutine 调用，`coding` 不依赖它；`internal/history` 管树索引、切点、模型投影与重开修复计划，不启动模型；`internal/store` 实现 JSONL 写者、租约、`MetaStore` 与 `BlobStore`；`internal/term` 提供纯 Go 的用户 PTY 屏幕仿真与键编码，不导入 Kite 或任何 GUI 框架（由 `internal/ui` 消费其快照与编码方法，而 `internal/ui` 只被带 `desktop` 标签的 `cmd/gax/desktop.go` 引用）。

| 内部包 | 职责 | 允许依赖 | 构造与持有 |
|---|---|---|---|
| `internal/ai` | Attempt 预算账本、重试与退避、流归一 | `sdk/model`、`sdk/message` | `sdk` 构造，注入 `internal/agent` |
| `internal/tools` | 6 个内置工具、审批裁决器、批次调度与有界执行器 | `sdk/tool`、`sdk/message`、`internal/shell` | `sdk` 构造并按会话注入；`internal/agent` 持注入实例驱动批次，不自行构造 |
| `internal/shell` | Agent 持久 bash 管道进程与独立控制 FD 帧协议（单前台命令所有权、超时移交原进程给 jobs、新起干净前台 Shell、显式后台独立子进程） | `sdk/message` | 前台持久实例由会话持有一个；`bash` 工具经 `Registration.New(sessionID)` 取得，不经 `tool.Invocation` 传递；超时移交出的旧进程所有权转交 `internal/jobs` |
| `internal/catalog` | `models.yml` 读写与 CAS、`model.Catalog` 实现、影响预查与最小隔离 `TestConnection` | `sdk/model`、`sdk/message`、`sdk/session`、`sdk/journal` 与 `gopkg.in/yaml.v3` | 仅 `sdk` 装配根构造（注入 `MetaStore`、Provider 解析/工厂、路由快照发布回调与 `AuthResolver`），通过 `Runtime.Providers()` 暴露 `model.Catalog` 接口 |
| `internal/jobs` | 后台 Shell 作业表、输出游标、`JobID + completionSeq` 去重 | `sdk/message`、`internal/shell` | `sdk` 构造；`internal/coding` 持实例并接收作业信箱 |
| `internal/compact` | 压缩切点、摘要请求与收益校验 | `internal/ai`、`sdk/message` | `sdk` 构造，`internal/coding` 调用 |
| `internal/providers` | Anthropic / OpenAI 兼容 / demo 适配器 | `sdk/model`、`sdk/message` | 仅 `sdk` 构造注入，内核包不直接依赖 |

**导入图门禁与入口拆分（G36，取代 G17 旧框架部分）**：`cmd/gax/main.go`（无标签）只含 `func main() { os.Exit(entry(os.Args[1:])) }`；`cmd/gax/cli.go`（无标签）实现纯 Headless 的 `runHeadless`（`print`/`chat`/`sessions`），不导入 Kite 与 `internal/ui`；`cmd/gax/entry_headless.go`（`//go:build !desktop`）定义 `entry(args) int { return runHeadless(args) }`；`cmd/gax/desktop.go`（`//go:build desktop`）定义 `func init() { runtime.LockOSThread() }`（仅桌面构建锁主线程给 macOS AppKit）与 `entry`（默认调 `runDesktop`，在主线程依次执行 Kite `app.NewApp()` → `a.NewWindow(app.Config{... TitleBarStyle: app.TitleBarHidden ...}, view)` 并检查返回 `error` → `a.Run()`；参数显式为 `print`/`chat`/`sessions` 或 `--headless` 时也允许在创建窗口前直接转 `runHeadless`，不触碰 AppKit）。`internal/ui` 本身**不放 `desktop` 标签**、**只 import `github.com/amuluze/kite/ui`（不 import `kite/app`）**，只被 `cmd/gax/desktop.go` 引用——因此既能被 `go test ./internal/ui`（Kite `ui.NewTester` 无窗口测试）与 K-VET `go run github.com/amuluze/kite/cmd/kite vet ./internal/ui` 在无特殊标签下检查，又不会进入默认 `./cmd/gax` 依赖树。CI 校验：`go list -deps -f '{{.ImportPath}}' ./cmd/gax`（默认无标签）不含 `github.com/amuluze/kite`、窗口框架绑定与 `internal/ui`；另跑 `CGO_ENABLED=0 go build -tags desktop ./cmd/gax` 保证桌面可编译（Kite 纯 Go 无 cgo）。包依赖测试 `go list -deps` 检查公开子包不反向依赖 `internal`。

**宿主侧 `uiDelivery` 交接契约（`internal/ui` 内部接口，非公开 `sdk` API）**：`desktop.go` 把窗口的 `*ui.Engine`（来自 `w.Engine()`）注入 `internal/ui` 视图绑定器，绑定器持有 `uiDelivery` 门面。`uiDelivery` 提供三个内部方法：`PostLatest(slot SlotID, snapshot any)`（按 slot 在 `internal/ui` 内合并 `latest`、确保每 slot 至多有 1 个 `engine.Post` 闭包在途，主线程 `flush` 时应用最新完整快照）、`Post(fn func()) bool`（直通 `engine.Post` 并原样返回其 `bool`，调用方必查：Kite 中 `false` 仅表示 `Engine` 已关闭或 `fn==nil`，泵收到 `false` 即退出并释放订阅）、`Release()`（窗口 UI 主线程调用，释放该视图全部 slot，使迟到闭包变 no-op）。所有更新会话展示的闭包必须带观察游标并在执行时做 `Seq` 单调检查，且只有窗口 UI 主线程允许调用 `ui.Signal.Set/Update`；禁止用进程级 `ui.Post` 投递窗口专用闭包（它会被其他窗口 `DrainPosted` 排空）。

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
    ModelsFile string // models.yml 路径；空则取 <DataDir>/models.yml（DataDir 为空时 ~/.gax/models.yml）；目录端口固定读写此文件，不随自定义 Store 改变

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
    Model        string // 形如 "providerID/modelID"（按第一个 "/" 分隔，providerID 不含 "/"，modelID 可含 "/"）；非空为显式指定并优先于 Meta 会话已存选择，空则按 Meta → Catalog 全局默认恢复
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
    Providers() model.Catalog                                          // 模型目录、全局默认与连接测试端口（G30；Runtime 生命周期内有效，Close 后返回 ErrCatalogClosed）
    Close(context.Context) error
}
```

公开装配函数为 `sdk.New(ctx context.Context, options Options) (Runtime, error)`，在 `sdk` 根包实现并返回内部 `*runtime`（未导出类型通过接口暴露）。

**装配顺序**：校验选项与限额 → 构建时钟/IDGen → 绑定存储三件套（默认文件或显式三端口）→ 合并工具/Provider/命令/Skill/Hook 注册快照（同名冲突在 `New` 阶段报错；`models.yml` 条目由内置工厂按 `apiType` 实例化，`Options.Providers` 覆盖同 `providerID`）→ 建立共享 HTTP 连接池与信号量 → 返回 Runtime。`Open` 阶段顺序：规范化 `cwd` 并确认目录存在 → 按 `SessionID` 解析扁平会话目录（`~/.gax/sessions/<session-id>/`）→ 打开只读日志校验并决定是否需要中断修复 → 可写打开时 `Acquire` 租约、重读尾部、执行一次幂等修复 → 读取 `MetaStore` 恢复选叶/草稿/暂存/`MetaCASRevision`/`ModelProvider`/`ModelID`/`ThinkingLevel`/`ThinkingBudgetTokens`/`ApprovalMode` 与 `cwd / title / entryCount / createdAt` → 按 §1.1 G31 恢复优先级解析会话模型/Thinking/审批模式与工具视图、Skill 索引快照 → 创建 Loop 协调者、Shell 与作业路由并发布到 Runtime 注册表。任一步失败按逆序释放；打开历史查看**不要求模型已配置凭据**，不启动模型、工具或后台命令；纯只读打开不创建可执行 Run、不写任何记录、不获取写租约。`Resume` 时若 `OpenOptions.CWD` 与 `Meta.CWD` 不同：允许打开，工具与 Shell 一律使用本次 `OpenOptions.CWD`，`Meta.CWD` 更新为新值并保留 header `cwd` 作为来源记录，同时发一次 `history` 事件 `workspace_changed`。

**G31 会话模型 / Thinking / 审批模式恢复优先级与持久化生效规则**：

- **恢复优先级**（`Open` 读取 `Meta` 后）：
  - **审批模式**：审批严格度排序固定为 `yolo`（0，最宽松）< `write`（1）< `always-ask`（2，最严格）。`Meta.ApprovalMode` 非空且合法时，若其严格度低于当前分层配置解析出的审批模式（如项目配置已收紧为 `write` 而旧会话存的是 `yolo`），取更严格的分层配置值并登记首次单飞 `SaveMeta` 回填 `Meta.ApprovalMode`；否则采用 `Meta` 值。`Meta.ApprovalMode` 为空或非法值时，采用分层配置解析值（默认 `write`）并在可写打开时登记首次 `SaveMeta` 回填（只读打开不回填）。
  - **模型**：`OpenOptions.Model` 非空（按第一个 `/` 拆为 `providerID`、`modelID`）＞ `Meta.ModelProvider` 与 `Meta.ModelID` 同时非空的已存会话选择 ＞ `model.Catalog` 的全局默认模型（`CatalogView.DefaultModel`，亦为空表示无全局默认）。`OpenOptions.Model` 显式传入时立即作为初始选择并在打开阶段（可写打开）落盘到 `Meta`。
  - **Thinking**：`Meta.ThinkingLevel` 非空 → 恢复 `ThinkingConfig{Level: Meta.ThinkingLevel, BudgetTokens: Meta.ThinkingBudgetTokens}`；为空 → 默认 `ThinkingConfig{}`（由适配器按模型默认映射并在 `Final.Notes` 说明）。
- **不可用选择不阻塞打开历史**：若恢复的 `Provider` 在 `models.yml` 中不存在、已停用、协议适配器未注册或模型不在目录内，**仍正常打开会话查看/导出历史**（`Snapshot.Model` 保留该选择供模型选择器显示不可用提示），绝不静默改选其他模型；在 C 启动新模型请求前（`Submit` 接纳执行模型请求前或发送前复核点）检查该选择可用性，不可用则本次模型请求失败并给出「所选模型已停用/移除或缺密钥，请先改选模型」原因（用户改选后可 `Continue` 续跑），不自动切到默认模型。
- **生效与落盘点（复用 G32 单飞 `SaveMeta` 管道）**：`SetModel` / `SetThinking` / `SetApprovalMode` 不阻塞 C 信箱——C 在串行信箱登记变更并分配单调递增的配置序号，把合并了最新 `desiredMeta`（含已登记未完成的模型/审批目标）的 `SaveMeta` 排入**与 `pendingNav` 共用的单飞元数据队列**，立即返回信箱循环；`metaSaved` 回执走优先控制槽到 C，C 按 FIFO 顺序在串行提交点更新对应已生效内存字段、把 `ConfigRevision` 推进到该任务序号，并向调用方容量 1 `reply` 非阻塞写一次 `(ConfigRevision, nil)`（落盘失败保持旧内存值并返回 `error`）。因此**内存生效点＝该次 `SaveMeta` 成功回执提交点**：严格按接收顺序「后发覆盖先发」，在此之前发出的模型请求用旧配置，之后发出的用新配置，已发出的在途 `Generate` 完全不受影响。调用方 `ctx` 只控制自身等待，超时离开不影响已派发任务的一致性提交。`pendingNav` 在途期间这三种 `Set*` 配置变更**允许排队**（字段互不冲突，排在同一单飞队列按序执行）。会话模型/审批选择与 `Snapshot` 字段同步由 C 在提交点更新并发观察事件。

### 1.2 模型目录端口（`model.Catalog`，G30）

`Runtime.Providers()` 返回 `model.Catalog` 接口（实现在 `internal/catalog`，由 `sdk` 装配根构造注入 `MetaStore`、Provider 工厂/覆盖解析器、`AuthResolver`、打开会话查询回调与全局路由快照发布函数）。目录管理、预设、连接测试与 `Catalog` 后端在**批次 1**交付并可用纯标准库测试（离线 `demo` + 假 `Provider` 屏障），批次 2 模型设置界面只做消费与联测。

```go
// sdk/model/catalog.go
package model

import (
    "context"
    "errors"
    "time"
)

var (
    ErrCatalogConflict = errors.New("model catalog: revision or file content changed")
    ErrCatalogCorrupt  = errors.New("model catalog: models.yml is unreadable or corrupt")
    ErrCatalogNotFound = errors.New("model catalog: provider or model not found")
    ErrCatalogInvalid  = errors.New("model catalog: invalid specification")
    ErrCatalogClosed   = errors.New("model catalog: runtime is closed")
)

type CatalogRevision uint64
type ModelRef struct{ Provider, Model string } // Provider 为 providerID（不含 "/"）；Model 为 modelID（可含 "/"），Model 为空在 Impact 中表示整服务商

type KeyState string
const (
    KeyNotRequired KeyState = "not_required" // 无需密钥（对应 UI「无需密钥」chip）
    KeySet         KeyState = "set"          // 已设置（对应「已设置」chip）
    KeyMissing     KeyState = "missing"      // 缺密钥（对应「缺密钥」chip）
)

type ProviderSpec struct {
    ID       string // providerID：唯一且创建后不可变，匹配 ^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$；SaveProvider 新建传空时由后端生成安全唯一 ID
    Name     string // 显示名，非空
    APIType  string // "anthropic" | "openai-compatible" | "demo" | 已注册协议类型；更新时不可改 APIType
    Endpoint string // demo 必须为空；其余须为 http:// 或 https:// URL（更新时校验）
    EnvVar   string // 密钥环境变量名；空 = 无需密钥；非空须匹配 ^[A-Za-z_][A-Za-z0-9_]*$；绝不存密钥原值
    Enabled  bool   // 新建固定按 true 落盘；更新时忽略本字段保留原值，启停一律用 SetProviderEnabled
}
type ModelSpec struct {
    ModelID        string   // 服务商内唯一非空，允许含 "/"，首尾无空白、不含控制字符
    Name           string   // 显示名；空时保存为 ModelID
    ContextWindow  int      // >0
    MaxOutput      int      // >0 且 <= ContextWindow（预设或用户显式模型校验）
    ThinkingLevels []string // 可选档位声明（omitempty）；nil 由适配器映射，设置页不暴露编辑
}
type CatalogProvider struct {
    Spec     ProviderSpec
    Models   []ModelSpec
    KeyState KeyState // 视图生成时的本地密钥存在性快照（仅非网络检查）
}
type CatalogFileError struct {
    Path    string
    Line    int    // yaml.v3 错误行号；无法定位时 0
    Column  int    // 列号；无法定位时 0
    Message string // 脱敏后的解析/读取错误原因，绝不含密钥值
}
type CatalogView struct {
    Revision     CatalogRevision
    Path         string // 实际读写的 models.yml 路径
    DefaultModel ModelRef // DefaultModel.Model == "" 表示当前全局默认留空
    Providers    []CatalogProvider // LoadError != nil 时为空切片，UI 渲染错误态而非「空列表」
    LoadError    *CatalogFileError // 非 nil 表示 models.yml 读取/解析失败，所有写方法拒绝执行
}
type ProtocolInfo struct{ APIType, DisplayName string } // 接口类型下拉选项（内置 anthropic→Anthropic、openai-compatible→OpenAI 兼容、demo→Demo，以及已注册自定义协议）
type ProviderPreset struct {
    PresetID        string
    GroupLabel      string // 分组标签："官方 API" / "网关" / "本地" / "离线" / "自定义"
    DisplayName     string
    SuggestedID     string // 建议 providerID（冲突时 SaveProvider 加 -2 等后缀）
    APIType         string
    DefaultEndpoint string // 空串表示预设未登记 Endpoint，由用户在输入框填写
    EnvVar          string // 默认密钥环境变量名；空串 = 无需密钥（如 Ollama / Demo）
    LockedAPIType   bool   // 内建预设为 true（弹窗锁定类型下拉），自定义为 false
    Models          []ModelSpec // 预填候选模型目录供下拉选择；不限制用户自由输入目录外模型 ID
}
type CatalogImpact struct {
    Revision        CatalogRevision // 预查时的目录修订号，直接传给 Remove* 作 expectedRevision
    SessionCount    int             // 受影响的去重会话数（含未打开会话）
    SessionTitles   []string        // 有界标题样本（默认最多 5 条，见 §5.2），完整计数看 SessionCount
    DefaultAffected bool            // 当前全局默认模型是否落在被移除目标内
}
type ConnectionTestResult struct {
    OK               bool
    ProviderID       string
    ModelID          string // 实际测试的模型 ID
    InvokedProvider  bool   // 是否调用了 Provider.Generate；缺密钥/停用/无模型等前置失败为 false（用于断言未发请求）
    Attempts         int    // 实际网络出网次数（取 Final.Attempts / Error.Attempts；demo 恒为 0，前置失败为 0）
    Latency          time.Duration // 测试耗时（Clock 计量）
    Reason           string // 失败原因（已脱敏，不含密钥值、凭据头或用户数据）；成功为空串
}

type Catalog interface {
    View(context.Context) (CatalogView, error)
    Reload(context.Context) (CatalogView, error) // 重读磁盘 models.yml：成功则刷新缓存指纹与路由快照并推进 Revision，失败更新 LoadError 返回视图（err 为 nil）
    Protocols() []ProtocolInfo                   // 接口类型下拉动态来源
    Presets() []ProviderPreset                   // 内建静态预设表（不联网拉取远端模型列表）
    SaveProvider(ctx context.Context, spec ProviderSpec, expectedRevision CatalogRevision) (CatalogRevision, error)
    SetProviderEnabled(ctx context.Context, providerID string, enabled bool, expectedRevision CatalogRevision) (CatalogRevision, error)
    RemoveProvider(ctx context.Context, providerID string, expectedRevision CatalogRevision) (CatalogRevision, error)
    SaveModel(ctx context.Context, providerID string, m ModelSpec, expectedRevision CatalogRevision) (CatalogRevision, error)
    RemoveModel(ctx context.Context, ref ModelRef, expectedRevision CatalogRevision) (CatalogRevision, error)
    SetDefaultModel(ctx context.Context, ref ModelRef, expectedRevision CatalogRevision) (CatalogRevision, error)
    Impact(ctx context.Context, ref ModelRef) (CatalogImpact, error)
    TestConnection(ctx context.Context, providerID, modelID string) (ConnectionTestResult, error)
}
```

- **文件格式、权限与原子写**：`models.yml` 用 `gopkg.in/yaml.v3`（带 `KnownFields` 严格字段校验，未知键报错并给行号）读写，结构含 `version: 1`、`default_model`（`provider`/`model` 或空）与 `providers` 列表（`id / name / api_type / endpoint / env_var / enabled` 与内嵌 `models`：`model_id / name / context_window / max_output / thinking_levels?`）。每次写先用临时文件 + fsync + rename + 目录 fsync 原子替换（父目录以 `0700` 创建，文件权限 `0600`），写失败原文件字节不动、内存快照不变。解析用 `yaml.Node` 定位首个错误行/列写入 `CatalogFileError`。
- **并发与冲突（CAS + 磁盘指纹）**：所有写方法在 `internal/catalog` 内用互斥锁串行，且必须同时满足 `expectedRevision == 当前 View.Revision` 与磁盘文件 SHA-256 指纹等于内存已加载指纹；否则返回 `ErrCatalogConflict`（用户或另一进程用编辑器改了 `models.yml` 时不静默覆盖）。首次文件不存在视为合法空目录（`View` 初始 `Revision=1`、`LoadError=nil`、`DefaultModel` 空）；首次 `Save*` 时创建文件。每次成功写入或 `Reload` 成功重新加载后 `Revision+1` 并更新指纹；`Save*` 返回写入后的新 `Revision`。
- **损坏拒绝写与重试**：`View` 在内存已加载失败状态下返回 `LoadError`（`Providers` 为空，UI 据此渲染 `pg-settings-model-error` 而不显示成「还没有添加服务商」）；`Reload` 重新读盘（即错误页「重试」按钮动作），成功后清空 `LoadError` 并发布新 Provider 路由快照。`LoadError != nil` 时调用任何写方法一律返回 `ErrCatalogCorrupt`，**绝不覆盖用户损坏的原文件**。`View` 中 `KeyState` 只做非网络密钥存在性检查（默认实现查 `os.LookupEnv(EnvVar)` 非空，与默认 env `AuthResolver` 一致；`EnvVar==""` 或 `APIType=="demo"` 为 `KeyNotRequired`），永不返回密钥原值。
- **校验规则**：`SaveProvider` 新建生成/校验 `ID` 唯一；`APIType` 必须在 `Protocols()` 已注册协议类型内；非 `demo` 校验 `Endpoint` 为 `http(s)://`，`demo` 强制 `Endpoint=""`、`EnvVar=""`；`EnvVar` 非空校验合法 shell 变量名；更新时禁止改 `ID` 与 `APIType`、不改 `Enabled`。`SaveModel` 在目标服务商内按 `ModelID` upsert（改 `Name/ContextWindow/MaxOutput/ThinkingLevels`）；`SaveProvider` 更新不改该服务商现有 `Models` 列表。`SetDefaultModel` 要求 `ref` 目标存在且 `Provider.Enabled==true` 且 `KeyState != KeyMissing`（与 `DESIGN.md`「缺密钥时单选环禁用」「停用不能设为默认」一致）；`ref` 两字段均空表示显式清空全局默认。
- **停用与删除的全局默认联动**：`SetProviderEnabled(false)`、`RemoveProvider`、`RemoveModel` 若命中当前全局默认模型所在服务商/模型（停用按整个服务商判定），在同一次原子写里把全局默认清空（`ModelRef{}`）——不做隐式自动替换默认模型。会话已保存的 `ModelProvider/ModelID` **不改动**，下次请求前按 §1.1 G31 规则提示改选。`CatalogImpact` 预查合并去重统计引用目标（`Model` 非空精确匹配模型，否则匹配整 `Provider`）的会话：`MetaStore.ListMeta` 全部未删除会话的 `Meta` 模型字段 ∪ 当前 `OpenSessions` 快照中模型字段（按 `SessionID` 去重）。
- **路由快照联动**：`models.yml` 每次成功写入或 `Reload` 成功后，`internal/catalog` 通过 `sdk` 注入的发布函数原子替换 Runtime 全局 Provider 目录与路由快照（内置工厂按新 `ProviderSpec` 重建实例；`Options.Providers` 中同 `providerID` 显式注入的自定义实例仍按 G08 覆盖内置工厂结果，保留字冲突规则不变；未注册 `apiType` 的服务商条目标记为不可用而不 panic）。新打开会话立即用新快照；已打开会话在下一请求解析 Provider 时按当前已生效的 `(ModelProvider, ModelID)` 从新快照取实例——在途 `Generate` 继续持有旧实例指针不受影响。`Session.Config().Reload(ReloadConfig)` 与 `Catalog.Reload` 共用同一重读与路由发布函数（`ReloadConfig` 同时重读 `config.yml` 项目/全局收紧配置）。此路由表更新只替换 `Provider` 实例与配置快照，不改变 Go 接口与进程内扩展注册表，不属于被禁止的「运行中热替换 Go 扩展代码」。
- **连接测试契约（`TestConnection`）**：
  1. 前置拦截：Runtime 已关闭返回 `ErrCatalogClosed`；`providerID` 不存在返回 `ErrCatalogNotFound`；服务商无模型且未给有效 `modelID`（或 `modelID` 不在服务商模型列表中）→ 不调用 Provider，返回 `OK=false, InvokedProvider=false, Reason="没有可测试的模型…"`（参数级明显错误如服务商不存在直接返回 Go `ErrCatalogNotFound`）；服务商 `Enabled=false` → 返回 `OK=false, InvokedProvider=false, Attempts=0, Reason="服务商已停用"`；`KeyState==KeyMissing` → **不发任何网络请求**，直接返回 `OK=false, InvokedProvider=false, Attempts=0, Reason="缺密钥：环境变量 <EnvVar> 未设置"`。
  2. Provider 解析与 `demo`：按正式会话同一解析路径取 `Provider`（`Options.Providers` 覆盖优先，否则内置工厂按 `ProviderSpec` 构造绑定当前 `AuthResolver` 与共享 HTTP Client 的实例）。`demo` 服务商本地直接调用一次离线 `Generate`（确定性 Provider 不出网，`Attempts=0`）成功返回 `OK=true, InvokedProvider=true, Attempts=0`。
  3. 最小隔离请求：直接调用 `Provider.Generate`（**不创建 Session、不经过 `internal/coding`、不读写 `history.jsonl`、不发 `Observer` 事件、不产生 `RunResult`、不累计任何 `Snapshot.Usage` 或会话用量**），`Request` 固定为：`Model=modelID`（`modelID` 为空时取该服务商 `Models[0].ModelID`）、`MaxAttempts=1`、`Attempt=1`、`Deadline=now+15s`（`ConnectionTestTimeout`）、`Thinking=ThinkingConfig{Level:"off"}`、`Tools=nil`、`ToolChoice=ToolChoice{Mode:"none"}`（禁工具调用防副作用）、`History` 仅含 **1 条固定测试 user 文本消息**（如 `"ping"`），**绝不携带任何会话历史、项目 AGENTS.md、Skill 索引或附件**。调用前后以 `Clock` 计量 `Latency`。
  4. 并发额度与结果脱敏：调用计入 Runtime `MaxModelRequestsPerRuntime` 信号量（带 `ctx` 等待，不占 C）；`ctx` 取消立即中止读取（`ErrorUnsafeReplay` 若 `ctx.Err()!=nil` 按取消语义返回 `OK=false, Reason="已取消"`）。成功（`err==nil` 且 `Stop!=StopError`）返回 `OK=true, Reason=""`；失败原因取 `model.Error.Category` 映射的可读短句 + 经适配器密钥脱敏兜底后的摘要（不泄漏凭据、完整请求体或环境变量值），UI 直接渲染「连接失败：<Reason>」并保留说明行密钥状态 chip。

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
| `Submit` | 通过预占票据原子决定「接受并登记 `PromptID`」或「未接受」，不能靠 `select` 随机猜。首回执只填 `Disposition` 与 `Outcome=OutcomePending`（`Rejected` 回执 `Outcome=OutcomeRejected`），`Handled` 本地命令若同步完成则回执即 `OutcomeDelivered`；其余最终结果经 `input` 事件与 `LookupInput` 返回 | `Route` 非法或 `Prompt` 在运行中提交拒绝（`run_active_use_steer`）；`Steer` 的 `Target` 非活动 Run 拒绝。`Continue=true` 仅空闲且历史非空时接受（否则 `Rejected`，原因 `run_active` / `empty_history`），只写一条不进模型的 `note` 记录续跑原因。`pendingNav` 在途期间，任何启动新 Run 的提交（`Prompt`、空闲 `Steer`、`Continue=true`）均以 `Rejected` 拒绝且 `Reason="nav_in_progress"`。带 `OriginPromptID` 的提交被接纳时原子移除对应暂存项。命中 `extension.Command` 时在 worker goroutine 执行（运行中同样按命令处理、不进 Steer 队列），同 ID 执行期间重复提交返回原回执不重复执行副作用，`NextPrompt` 由协调者代为提交（空闲 `Prompt` / 运行中 `Steer`）并在 `Receipt.FollowUp` 给出新 ID。同实例内相同 `ID` + 相同 `Route/Text/Files` 返回原回执（幂等）；同 `ID` 不同内容报 `Conflict`。接纳前 ctx 取消不留工作；接纳后调用方 ctx 取消不传播到 Run |
| `Abort` | 指定活动 `RunID` 与策略；首次生效时冻结策略，取消立即触发（底层 ctx），清理完成（流退出、前台工具槽终态落盘、未提交认领释放到暂存或 `Restored`）后返回 `StopResult` | 同 `Run` 并发 `Abort`：首个策略生效，相同策略共享同一结果，冲突策略报 `Conflict`。目标 Run 属于当前实例但已结束（终态仍在缓存）或会话空闲时返回 `StopResult{Restored: nil}` 与 `nil` 错误，不改队列与暂存（撤回暂存项走 `Inbox`）；目标 Run 不属于当前实例或未知时返回 `ErrClosed` |
| `Respond` | 校验 `RequestID` 仍在当前实例有效槽位、未过期、未答、未被撤销，然后一次性写入决策槽 | 槽位终止与应答互斥；应答通道独立于普通信箱容量，主任务在等审批时也可送达 |
| `Config`（`SetModel` / `SetThinking` / `SetApprovalMode`） | 请求进入 C 信箱，按接收顺序登记到与 `pendingNav` 共用的单飞 `state.json` 队列并立即返回信箱循环（C 不阻塞等盘） | 每次 `SaveMeta` 成功回执 `metaSaved` 在 C 串行提交点更新对应已生效内存字段并返回新 `ConfigRevision`（实例内单调递增）；落盘失败保持旧值并返回 `error`。已发出的模型 `Generate` 不受影响；审批模式收紧（如 `yolo→write`）在提交点立即对尚未裁决/未开始的工具槽按新模式执行，已执行工具不回滚。调用方 `ctx` 超时只解除自身等待 |
| `Config.Reload`（`ReloadConfig` / `ReloadSkills`） | `ReloadConfig` 与 `Catalog.Reload` 共用重读与路由发布逻辑（并读 `config.yml` 收紧规则），在 worker 完成解析与 Provider 构造后交 C 提交路由/配置快照；`ReloadSkills` 重扫只读 Skill 来源生成新索引供下一次请求使用 | 解析失败不覆盖可诊断旧状态、返回具体文件与行号错误；`ConfigRevision` 在 C 提交新快照时递增；不支持热替换 Go 扩展代码 |
| `WaitRun` | 只看指定 `RunID` 的已发布 `RunResult` | 终态缓存默认保留 256 个且 ≥15 分钟/实例；淘汰后报 `OutcomeUnknown`；绝不返回其他 Run 的结果 |
| `WaitForSettled` | 满足「`State==idle`、无认领交接、Steer 队列空、无待发布终态」且对应 `settled` 事件已编号入观察序列时返回该事件的 `Cursor` | ctx 超时只返回 `context.DeadlineExceeded`，不取消会话任务；`BeginDispose` 后用 ctx 完成剩余关闭清理，已关闭会话返回 `Closed` |
| `Navigate` | 要求 `State==idle`（无活动 Run，不含 `running / waiting / stopping`）、无「已认领未提交」输入、`Cut.Revision` 等于当前逻辑 `Revision`（否则 `ErrStale`）；`Hook` 不涉及 Navigate（精简核心无树 Hook） | **非阻塞两阶段（C 绝不阻塞等盘）**：①调用方 goroutine 向 C 投 `navigateCmd{cut, reply}`（`reply` 容量恒为 1），等待时 `select` `<-reply` 与 `<-ctx.Done()`。②C 在串行点校验前置条件（若已有 `pendingNav` 则回 `ErrBusy`），登记 `pendingNav{目标 Leaf, 切点 Draft}`，把 `SaveMeta`（同一次写入 `Meta.Leaf` 与 `Meta.Draft`，对应日志位置须已 `Sync`）交给存储执行器后**立即返回信箱循环**，不在信箱步骤里等回执。③存储执行器对同一 `SessionID` 的 `state.json` 写**单飞串行**执行（前一个回执回 C 后才按最新 `MetaCASRevision` 下发下一个），完成消息 `metaSaved` 投 **C 优先控制槽**。④`pendingNav` 在途期间：启动新 Run 的 `Submit` 回执 `Rejected(nav_in_progress)`，再次 `Navigate` / `Branch` / `Fork` 回 `ErrBusy`，`Inbox.SaveDraft` 回 `ErrBusy`；`Abort` / `Respond` / 查询 / `Observer` / `Inbox.CancelInput` 与 `RemoveStaged` 正常处理（`CancelInput`/`RemoveStaged` 内存即时生效，其 `state.json` 写排在在途任务之后按序执行）。⑤`metaSaved` 到 C 后核对 `pendingNav` 与实例：成功则在串行点提交内存 `Leaf`、递增 `pathEpoch` 并更新 `Snapshot.Leaf`（纯切叶不写日志条目，逻辑 `Revision` 与 `Written/Synced` 不变）、发观察事件（分配新 `Seq`）；失败则内存叶不变。清除 `pendingNav` 后向容量 1 `reply` 非阻塞写一次结果（成功回 `(Draft, nil)`，失败回错误）。⑥调用方 `ctx` 只控制自身等待：已派发的 `SaveMeta` 由存储执行器以独立有界超时执行到底，调用方超时离开后 C 收到回执仍按⑤提交或回滚内存并写 `reply`（保证内存选叶与已落盘 `state.json` 一致且 C 永不阻塞） |
| `Branch` / `Fork` | 源会话可保持打开；`Branch` 只接受用户消息；`Fork` 定点切点要求工具组闭合；一律要求源会话无活动 Run、无「已认领未提交」输入且无在途 `pendingNav`（否则 `ErrBusy`） | Hook 无否决点（精简核心）；在 C 的串行点取一致性只读快照复制，本会话引用的 Blob 一并复制（或硬链）到新会话目录，失败不创建半初始化新会话、返回错误并清理临时目录；新会话是独立句柄，源句柄继续绑定源会话，调用方负责管理新句柄生命周期；新文件内条目按写入顺序重新连续编号逻辑 `Revision` |
| `Inbox` | `CancelInput` / `RemoveStaged` / `SaveDraft` 只作用于未认领 Steer、暂存项与草稿；`SaveDraft` 返回新草稿修订 | 已认领未提交项返回 `ErrBusy`（须 `Abort(Withdraw)`）；`RemoveStaged` 按 `OriginPromptID` 定位，重复移除幂等返回 `nil`；草稿写入走 `MetaStore` CAS，由存储执行器完成并回执，不阻塞 C 信箱；`pendingNav` 在途期间 `SaveDraft` 返回 `ErrBusy`（调用方保留本地草稿并稍后重试），`CancelInput` / `RemoveStaged` 正常生效但其 `state.json` 写排在在途任务之后串行下发 |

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
| 每个会话一个协调者（goroutine C） | 接纳票据与 `PromptID` 索引、Steer 队列与 `claimID` 票据、暂存镜像、Run/状态机、`pathEpoch`、内存树索引、`Revision` 与事件 `Seq`、`pendingNav` 与在途元数据任务序号 | 只处理有序信箱消息；不执行 Hook、模型 I/O、工具、扩展代码；日志写通过有界队列异步交给 W，`state.json` 元数据写通过存储执行器单飞异步执行、回执经优先控制槽回 C，C 既不阻塞等 fsync 也不阻塞等 `SaveMeta` 回执（写队列满时暂停派发新的副作用工作并保留控制面处理） |
| 每个会话至多一个主 Loop（goroutine L，一次 Run 内常驻） | 当前 Turn/Attempt 状态、局部上下文快照与构建中的 `Request`、工具槽连续模型交付判断 | 按边界向 C 发请求并等 reply（带 `ctx.Done`）；消费 `Provider.Generate`；在工作 goroutine 跑 Hook 与 `internal/prompt` 纯函数；把工具调用交给有界调度器。Run 终结或让出进入 `waiting` 时退出并向 C 报告 `LoopExit{reason, turn}`，由 C 重新启动新 L 并传入 `RunID`、Turn 起点与已确认消息引用；不跨 Run 保留内存态，不直接改 `history.jsonl`，不决定 Run 终态 |
| 工具调度与执行器 | 每批槽表（`declared → waiting → running → terminal`）与信号量 | 每槽一个工作 goroutine（受会话与 Runtime 双重信号量限制）；审批等待、依赖等待在调度器中挂起不占信号量；完成消息发往 C 信箱 |
| 日志串行写者（每可写日志一个 goroutine W） | 文件描述符、物理字节偏移、租约、`Generation`、已写/已同步映射 | 从有界写队列取 `Append / Replace / Sync`；按顺序确认逻辑 `Revision` 区间；回报写回执。不能变更会话当前 `leafID`（`state.json` 统一由 C 发元数据任务给存储执行器并带 `MetaCASRevision` 乐观并发控制；同一 `SessionID` 的 `SaveMeta` 单飞串行执行，完成回执 `metaSaved` 投 C 优先控制槽，由 C 在串行点应用结果） |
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
3. **消息优先级与公平**：C 的信箱循环每轮先排空「控制槽」（停止/关闭信号、审批 `Respond`、Loop 完成/认领请求、元数据写回执 `metaSaved`），再限量（如每次最多 16 条）处理普通 `Submit` / 配置请求，避免突发用户提交饿死工具完成、停止与选叶落盘回执。不能只靠 Go 原生 `select` 在多个 channel 间赌随机概率——用一个有显式优先级的多来源聚合队列（两个内部 slice 队列 + 唤醒 cond/channel）保证顺序可测。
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
| `bash` 前台超时 | 120s | 超时按参数 / 配置转后台（默认：原 Shell 进程连同输出缓冲移交 `jobs`，槽以 `ResultOK` 终结并返回 `JobID`，前台新起干净持久 Shell）或终止（杀进程组，槽按真实超时结果终结，架构 §6.4） |
| `OnEvent` 异步队列（每会话） | 64 条 | 满则丢弃新事件并累加诊断计数，绝不阻塞协调者或写盘（§4） |
| 文本增量合并 | 每 16ms 或累计 512 字节 | 仅 `EventMessage` 文本片段；建槽、终态、审批、Run 状态、输入 `Outcome`、`EventSettled` 为不可合并边界（§6） |
| 压缩触发阈值 | 输入占窗口 85%（软阈值） | 超过且即将继续下一轮时触发；溢出触发一次；同一 Run 自动压缩无进展最多重试 1 次（架构 §5.2） |
| 会话 `Close` 清理超时 | 10s | 清理上下文独立有限超时；超时未释放的租约保持锁定直到真实关闭（§5.4）；应用退出总截止不得短于此值 |
| 附件单件上限 | 20 MiB | `Session.PutAttachment` 拒绝超限或类型不允许的对象（§3） |
| 用户终端回滚缓冲 | 10000 行 | 设置「终端 → 回滚行数」可改；超出后丢弃最早输出（架构 §6.5） |
| `Catalog.TestConnection` 超时 | 15s | 单次 `Generate` 独立 Deadline，`MaxAttempts=1` 绝不重试；`ctx` 取消立即中止 |
| bash `END` 帧后输出收敛窗口 | 25ms | 收到控制 FD 的 `END` 帧后收割 stdout/stderr 在途字节的最长窗口；完成判定不等待管道 EOF（防 `&` 孙进程继承句柄拖住返回） |
| `CatalogImpact.SessionTitles` 上限 | 5 条 | 受影响会话标题样本最多返回条数，完整总数读 `SessionCount` |

### 5.3 迟到结果判定表

| 来源 | 必须匹配的身份 | 不匹配处置 |
|---|---|---|
| 模型流 `Delta` / `Final` | 当前 `instance`、`runID`、内部 `loopGen`、`turn`、`attempt` | 不进当前正文预览；已知 `Usage` 按原 `Attempt` 去重计入会话累计用量；释放连接与临时缓冲 |
| 工具槽完成 | 当前 `batch` 与 `ordinal`、调用前校验的 `Registration` 身份与授权版本 | 已开始产生的真实副作用证据仍按原批次追加 `toolResult` 落盘（若会话已 `Close` 或日志只读则保留在关闭诊断并明确报告未持久化），绝不投给同位置的新批次 |
| 压缩 / 配置 / 切模型结果 | `instance`、预期 `pathEpoch`、`leaf` 与相关 `ConfigRevision` | 放弃候选，不写 `compaction` 条目；手动压缩失败或失效明确报告原因，不隐式重启新 Loop |
| 后台作业结果 | 会话 `SessionID`、`JobID + completionSeq` 去重键、`originLeaf` | 未重复消费前提下按 `originLeaf` 是否在当前叶祖先链上、以及 Run 状态决定：Run 处于 `running` / `waiting` 且在原分支 → `advance=true` 的 `note(modelVisible, source=job_result)` 条目，`waiting` 时唤醒续跑、`running` 时在下一安全边界进入下一 Turn 的 `History`；Run 处于 `stopping` / 已 `idle` / 已停止 → `advance=false` 旁路挂在当前叶，只发 `jobs` 事件与通知；已离开原分支 → 旁路挂 `originLeaf`，只发 `jobs` 事件与通知不唤醒；已停止 Run 不因它复活。作业状态每次变化与终态各发一次 `jobs` 事件，终态按去重键只发一次 |
| 日志写回执 | 所属租约实例、`Generation`、连续 `Revision` 区间 | 只推进匹配代次的水位；旧 `Replace` 代次完成后发现已有新代次时报告冲突诊断，绝不回写覆盖新文件 |
| `SaveMeta` 元数据回执（`metaSaved`） | 会话 `instance`、C 下发的元数据任务序号、当前 `pendingNav`（若为选叶任务） | 实例已变（已重开）直接丢弃；属于当前在途元数据任务时按 C 串行状态提交或回滚对应 `pendingNav` 并写一次容量 1 `reply`；随后链式下发队列中下一个 `state.json` 写任务（带最新已确认的 `MetaCASRevision`）。`Close` 清理期间排在其后的关闭终态 `SaveMeta` 保证最后落盘 |

### 5.4 两阶段关停

1. `BeginDispose()` 同步设置原子 `disposed` 标志（此后 `Submit` / `SetModel` 等写入口立即返回 `ErrClosed`），注销 Runtime 内「新请求路由到本实例」的能力，直接调用活动 Run 与审批超时的 `CancelFunc`，向 C 信箱投 `disposeCmd`。
2. `Close(ctx)`：并发多次调用共享同一个 `done chan` 与结果变量（`sync.Once` 启动清理流程），调用方 `<-done` 或 `<-ctx.Done()`。清理流程由 C 串行信箱消息驱动推进（每一步只发起非阻塞投递或状态转移，不在 C 信箱循环里同步阻塞等待）：等 L 退出当前边界并回收未提交认领（未提交 Steer 尝试落 `MetaStore` 暂存）→ 停掉并回收前台持久 Shell 进程组与本会话全部后台作业（含超时移交的旧 Shell 进程组）并取消工具执行 → 执行只读关闭 Hook（`OnEvent` 不再接受新事件）→ 把内存尾部补齐（含未配对的 `toolResult` 终态或 `unknown` 标记）发给日志写者并等待 `Sync` → 排空单飞元数据队列中已下发的任务后、最后把关闭时的选叶/草稿/暂存与已生效模型/审批选择写入 `state.json`（排在单飞队列末尾，保证不被迟到的 `SaveMeta` 覆盖；对应 `pendingNav` 调用方回包或按 `ErrClosed` 收口）→ 释放 `history.lease` 写锁 → 关闭订阅（发 `StateClosed` 或关闭订阅 `Next`）→ 释放 Runtime 会话表登记。清理上下文使用独立的有限超时（如 10s），不继承已取消的模型 ctx；清理超时仍未释放的租约保持锁定直到真实关闭完成，不提前解锁让另一进程写入损坏文件。`Close` 的调用方超时只解除该调用方等待。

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
    MetaCASRevision uint64 // 元数据记录自身 CAS 修订（state.json 落盘字段 metaRevision）；与逻辑树 Revision / Snapshot.Revision 无关
    Position   Position // 发布选叶时的日志位置：界定已验证前缀与崩溃一致性，不用于推导叶
    Leaf       message.EntryID  // 选叶权威记录；"" 表示空根
    Archived   bool
    Draft      message.DraftState // 与 Inbox.SaveDraft 同源值类型
    Staged     []message.StagedInput
    ModelProvider         string // 会话已生效模型 providerID；与 ModelID 同时非空或同时为空（落盘 state.json 的 modelProvider）
    ModelID               string // 会话已生效模型 modelID，可含 "/"（落盘 modelId）
    ThinkingLevel         string // "off" | "low" | "medium" | "high"；空串 = 未显式指定（落盘 thinkingLevel）
    ThinkingBudgetTokens  int    // >=0，0 = 按 Level 默认预算（落盘 thinkingBudgetTokens）
    ApprovalMode          string // "write" | "always-ask" | "yolo"；空串 = 未显式覆盖，按分层配置解析（落盘 approvalMode）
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
    SaveMeta(context.Context, uint64, Meta) (uint64, error)     // expectedMetaCASRevision 乐观并发控制，返回新 MetaCASRevision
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
- 文件后端租约：会话目录为扁平 `~/.gax/sessions/<session-id>/`（无工作区维度），对其中固定文件 `history.lease`（锁文件名固定为该常量，不使用 `.lease` 别名）加 OS 文件锁（如 `flock`/`fcntl`），加锁后在锁保护内重读 `history.jsonl` 的真实尾部偏移并构造 `Generation` 校验；`Rename` 替换 `history.jsonl` 不影响 `history.lease` 上的锁（`history.lease` 本身不 rename、不写入会话内容）。进程内另维护一张规范化会话目录路径的活跃写者 map 防同进程绕过锁库。对象不跨会话共享，删除会话即删除其 `blobs/` 与整个会话目录（`history.lease` 一并删除），无需引用计数回收。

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
| Entry 外层 | `id` 非空唯一；`parentId` 为 `null`（仅根条目允许）或已出现条目 `id`；`advance`（默认 true）决定普通推进是否改变当前叶；`ts` 为 UTC RFC3339（展示参考，拓扑只看 `parentId`）。`kind`：`message` / `compaction` / `meta_change`（模型、审批模式变更展示记录，固定 `advance=false` 旁路、不推进叶也不参与配置状态恢复）/ `note`（本地命令说明、核实备注、作业结果等旁路或展示记录）/ `exec_start`（可选诊断用执行开始旁路记录，`advance=false`；不进模型投影，也不参与崩溃恢复状态裁决）。`parentId` 规则：`advance=true` 条目接**当前叶**；`advance=false` 旁路条目接当时的叶（旧分支作业结果接 `originLeaf`），因此永不进入叶回溯链 |
| `message` payload | `{role, content:[...], stopReason?}`；内容块类型：`text`、`image`（`blob` 引用）、`toolCall`（`id, name, arguments` 对象）、`toolResult`（外层携带 `batchId, ordinal`，块内 `toolCallId, status, content, artifacts?, rawBlob?`，`synthetic:true` 标记崩溃修复补齐项；`content` 是模型最终可见文本（`AfterTool` 改写后），`artifacts` 来自 `Result.Artifacts`（模型可经 `read` 分页读取），`rawBlob` 来自 `Result.RawBlob`（工具原始完整输出，仅审计与 UI 展开，不进模型投影）、`opaque`（`scope, kind, data(base64)`） |
| 工具结果配对 | `batchId` 是该批助手消息条目分配的批次号。一批 `Call` 的结果条目共用该 `batchId` 与各自 `ordinal`；结果条目**不要求物理相邻**（批次中途可插入 `meta_change` / `note` / `exec_start` / 旁路记录），配对只按 `batchId` 归组 + `ordinal` 排序。可选 `kind="exec_start"`（`advance=false`）旁路仅供审计/诊断展示，不改变配对与恢复判定：崩溃重开对无持久化 `toolResult` 的缺失 `Call` 一律补 `status=unknown, synthetic=true`（不凭旁路或内存审批痕迹合成 `canceled/denied`）；运行期已持久化的真实 `ok / error / denied / skipped / canceled` 与上次修复已持久化的 `synthetic:true` 结果都视为已有持久化结果，原样保留、不重复补写 |
| `note` / `compaction` payload | `note`：`{source, modelVisible?, text, jobId?, completionSeq?, exitCode?, status?, artifacts?}`；`source="job_result"` 且 `modelVisible=true` 时投影为 `user` 角色文本 `[后台作业 <JobID> 完成 · 退出码 N] …`，`modelVisible` 缺省为 false 不进模型。`compaction`：`{coversUpTo, summary, model, usage}`；`coversUpTo` 是被摘要覆盖的最后一条路径条目，**无 `keepFrom` 之类第二切点** |

**模型投影算法（`internal/history` 纯函数，可 fuzz）**：
输入为沿 `leaf` 回溯 `parentId` 到根再反转得到的链；旁路记录（`advance=false`）不是叶的后代，天然不在链上。

1. **先过滤**：剔除不进模型的条目——`meta_change`、`exec_start`、`modelVisible` 缺省或为 false 的 `note`、以及任何内部记账条目。`note` 中 `modelVisible:true` 且 `source="job_result"` 的作业结果保留，编码为 `user` 角色文本消息。
2. **压缩**：取链上最后一个 `compaction` 条目为准；丢弃 `coversUpTo` 及其之前的模型可见消息，在 `coversUpTo` 之后插入一条 `user` 角色的摘要消息（`compaction.summary`），其后保留 `coversUpTo` 到叶的完整链。`compaction` 条目自身不作为消息出现。
3. **工具结果归组**：把链上所有 `toolResult` 按 `batchId` 归到其所属助手消息之后，组内按 `ordinal` 升序排序（**不依赖物理相邻**；若同 `batchId` 同 `ordinal` 出现两条且指向同一调用，保留首个非 synthetic 的真实结果；无法裁决则判只读损坏并报告，不静默发冲突给模型）。
4. **配对校验**：输出给 `Request.History` 前检查每个 `role=assistant` 的 `Call` 后面紧跟的投影工具结果恰好覆盖该批全部 `Call` 的 ID（`CallID` 匹配，`Result.For` 配对）；不足则该路径不可用于发模型（若是内存活路径则先由 C 补齐槽位，历史重开先走修复）。
5. **`Opaque`**：仅保留 `Scope` 与当前目标 Provider/协议/端点/模型兼容的块（账号标签变化时按策略判定，保守剥离重编码）。

### 7.3 写失败、水位与重开修复

- C 在内存中按写队列投递顺序为每条入队日志条目分配**连续逻辑 `Revision`**（从当前实例基线起连续递增 1 或恢复初值，**含 `advance=false` 旁路条目**，保证写者确认区间无空洞；`Revision` 是逻辑顺序号，不作为字段写进 JSONL 行，也不依赖文件字节偏移），并通过有序写队列发给 W；纯 `Navigate` 切叶不追加条目、不分配逻辑 `Revision`。W 按序 `Append`；多个小 `Append` 可以合并一次 `write(2)`，但若合并写返回部分字节数，W 在同一租约下重读当前 `Offset` 之后的字节，与预期拼接字节逐字节比对：完全一致则确认全部写入；部分匹配则截断该临时脏尾前**禁止**直接覆盖，改用同 `Replace` 原子重写完整已知前缀（新 `Generation`）恢复一致状态，再续写后续条目。无法恢复一致时停写并上报「未保存 + 持久性未知」，C 暂停新副作用但允许用户查看与导出内存尾部。**打开恢复初值**：`Replace` 保留已知完整前缀的原顺序，因此已验证完整前缀中第 k 条非 Header 条目即对应逻辑 `Revision=k`；打开（含修复完成后）初始 `Revision = Written = Synced = 已验证完整前缀的非 Header 条目数`（已验证前缀字节视为已持久化；若修复补写了 s 条合成条目，则合成条目占 `k+1..k+s` 并在本次 `Replace + Sync` 后把水位推进至 `k+s`）。`instance` 每次 `Open` 重新生成，旧实例的 `Revision` 不与新实例混用；`Branch` / `Fork` 复制到新会话文件时按新文件写入顺序从 1 重新连续编号。
- `Sync(pos)` 完成后 W 回报「已同步到逻辑修订 R」，C 用连续区间账本推进 `Snapshot.Written` 与 `Synced`（只有从当前连续起点不间断确认才前进，防跳号虚报）。C 发布选叶 `SaveMeta` 前确认 `Meta.Position.Offset` 之前的日志已 `Synced`（或至少已 `Write` 且与元数据同次崩溃语义一致；契约采用**必须先 Sync 再发布选叶元数据**，保证 `state.json` 引用的字节断电后也在盘上）。
- **重开修复细节**（`Acquire` 后、运行 L 启动前完成）：
  1. 读取有效完整前缀，建立条目索引。`state.json` 的 `Leaf` 是选叶权威记录：若 `Position.Generation` 与当前文件一致、`Position.Offset` 正好落在某完整行末尾、且 `Leaf` 在该位置之前的已验证前缀内（`Leaf==""` 表示空根，位置取 Header 行尾），则以 `Leaf` 为临时叶，再应用 `Position.Offset` 之后所有 `advance=true` 条目得到候选叶；否则用从头按物理顺序重演 `advance=true` 得到的叶并标记 `LeafRecoveredFallback=true`。**不得**用「`Position.Offset` 对应的条目」当临时叶——那会把叶推到文件尾部主链。
  2. 以当前叶路径上最后一个 `compaction` 覆盖点之后的路径尾部做未闭合检查：对该尾部内所有助手 `Call` 批次（按 `batchId` 归组，不要求物理相邻），找出没有**任何已持久化 `toolResult` 条目**（含上次修复写入的 `synthetic:true` 条目）对应 `toolCallId` 的调用项——已有真实结果或已有合成结果者一律排除，保证第二次打开不重复补写。
  3. 若有缺项：只为缺项按声明 `ordinal` 顺序补 `toolResult`（状态一律为 `unknown`，`synthetic:true`，文本统一为「会话中断，工具是否已执行及副作用未知，请先检查现场（副作用未知，勿盲目重做）」）。**不**凭内存审批痕迹或未落盘审批状态改标 `denied` / `canceled`，`exec_start` 旁路也不改变该判定；只有已持久化的结果条目（含运行期真实 `canceled/denied`）才原样保留。若文件尾部存在截断脏行，先把原文件复制为 `history.corrupt-<ts>.jsonl` 留证，再在同租约下截断到最后一个已验证完整 LF 偏移。随后使用**单次 `Replace` 原子写入**新文件（含新 `Generation`，已知完整前缀原字节 + 追加的合成条目 + 若有选叶修正一并写入新 Header/新位置），fsync + rename + 目录 fsync 后更新 `state.json`（新 `Position` 与 `Leaf`，`MetaCASRevision` 按 CAS 推进）。崩溃中断事实由补写的 `synthetic` `unknown` 结果本身表达，**不需要额外的 `state.json` 中断标记字段**；选叶位置与合成工具结果都在本次修复中落盘，加上步骤 2 把 `synthetic:true` 条目计入已存在结果，**第二次打开不会重复补写**。修复写入的合成条目紧接前缀编号分配连续逻辑 `Revision`，随本次 `Sync` 一并确认 `Written / Synced` 水位。
  4. 只读 `Open` 或 `ReadOnly=true` 跳过第 3 步：在展示投影里为缺失调用生成临时虚拟 `unknown` 结果保证界面能渲染配对，但不写回文件。

## 8. 内核验证项与契约缺口表

### 8.1 验证项（实现必须提供的证据，不是已运行测试）

所有 K 项先以「离线 `Provider`（带精确屏障）+ 内存 `journal.NewMemory()` + 手动 `Clock` + 可控工具」驱动，再把关键路径替换为文件 Store、真实 bash 子进程重跑；竞态用测试屏障停在指定边界，不用 `sleep` 猜顺序。用 `-race` 跑相关包；JSONL 解码、父链切点、工具结果按 `batchId` 归组重排与旁路过滤、重开修复用 fuzz 测不变量。

| 项 | 最小反例与判定 | 批次 |
|---|---|---|
| K01 接纳与取消幂等 | 并发同 `PromptID` 提交（同内容与不同内容）、提交与 ctx 取消同时发生；至多一次入队。运行中 `Prompt` 必拒绝；`Steer` 指向过期 `Target` 拒绝。`Continue=true` 在运行中拒绝、空历史拒绝，续跑不追加用户消息；命中 `Command` 的输入在运行中也按命令处理且同 ID 不重复执行副作用。`WaitRun(r1)` 在 r1 完成 r2 紧接启动时只返回 r1 结果；`WaitForSettled` 只在无队列、无认领交接后返回并给出 `settled` 游标 | 批次 1 |
| K02 认领撤回与汇合无死锁 | 屏障停在「L 持有 `claimID` 未提交」时并发 `Abort(Withdraw)` 与 `Abort(Interrupt)`：结果与 §3 表一致，无重复草稿，无丢输入；L 在 `askCoordinator` 等待时 C 处理其他任务并触发取消，L 在超时内退出且 C 从不阻塞。`claimID` 重复 `commit`（回包丢失重试）历史只追加一条 | 批次 1 |
| K03 工具批次乱序与证据落盘 | 分别测并发上限=1 与上限=4：A（慢写）/B（快写）/C（等 A）混合审批拒绝与 Hook 超时；B 的 `toolResult` 在 A 完成前已 Append 进 Store；模型投影严格为声明序 A→B→C；未知范围 `write` 与已知路径 `write` 不并发（3×3 冲突表）；批次中途插入 `meta_change` / `note` / `advance=false` 旁路记录后投影仍为声明序且不拒发；在 A 未完成时杀掉模拟进程（不跑正常 Close）重开：B 的真实结果不被覆盖或补成 `unknown`，所有无持久化 `toolResult` 的缺失项（无论是否写过 `exec_start`）均补 `status=unknown, synthetic=true`，不合成 `denied/canceled`；连续打开两次比对第二次文件字节与条目数完全不变 | 批次 1 |
| K04 后台 Shell 唤醒与双 Shell 隔离 | 后台作业在派发函数返回前完成、在接管确认前/后重发完成通知：只投递一次；`bash` 超时转后台时该槽以 `ResultOK` 终结并给出 `JobID`；作业结果写成 `note(modelVisible, source=job_result)` 而非 `toolResult`，唤醒后下一次 `Generate` 的 `History` 通过完整配对与 Provider 编码；`idle` 时默认不自动起模型请求，`waiting` 时交付续跑，Run 仍在 `running`（模型未让出）时完成的作业以 `advance=true` 写入当前叶并在下一 Turn 的 `History` 可见；`waiting` 期间提交 `Steer` 立即重启 L 并在新 Turn 交付、不等作业；`originLeaf` 非当前祖先只写旁路不唤醒新分支；作业状态变化与终态各发一次 `jobs` 事件且终态按去重键不重复，`Snapshot.Jobs` 与 `Jobs().List` 一致；**G16 持久 Shell 所有权**：真实 bash 下连续两次 `cd`/`export` 后新命令可见上条 `cwd` 与变量；`sleep 1 &` 类孙进程继承控制 FD 时前台仍在收敛窗口内完成返回（不等孙进程退出）；前台命令超时转后台后旧 Shell 不被复用接收新前台命令——新前台 Shell 在旧命令仍运行时以最后同步 `cwd` 独立执行成功，转后台结果文本如实说明环境变量/别名未迁移，旧命令最终经旧控制 FD `END` 帧返回真实退出码与输出且不重复交付；超时 `terminate` 或 `Abort` 杀掉进程组不留孤儿 `sleep` 且绝不重发；显式后台命令不占用持久前台 Shell；用户 PTY 与 Agent Shell 互不影响 | 批次 1（双 Shell 后端）/ 批次 2（用户 PTY 桌面联测） |
| K05 视图快照、环溢出与 Hook 隔离 | 快照与订阅之间插入完成事件，再溢出历史环：订阅端要么连续读到无空洞事件，要么拿到 `ErrGap`/`ErrStale` 并靠 Snapshot+HistoryPage 恢复，不重复批准审批；`BeforeRequest`/`AfterTool` 注入 panic 与超时：按策略保留原行为或否决请求，不落 `Opaque` 到 `Event`；`OnEvent` 永久阻塞消费者不影响会话完成与落盘 | 批次 1 |
| K06 树与存储一致性 | 选旧叶后只切叶不发消息再重开（含 Navigate 到中间叶与空根 `Leaf==""`）：`Meta.Leaf` 为权威，重开后叶与 `Snapshot.Leaf` 一致；纯 `Navigate` 前后逻辑 `Revision` 与 `Written/Synced` 不变、`pathEpoch` +1，重开初始 `Revision` 等于已验证前缀非 Header 条目数；用存储执行器屏障卡住 `Navigate` 的 `SaveMeta` 时 C 信箱不阻塞（查询与 `Respond` 正常处理、`metaSaved` 回执走优先控制槽），期间并发 `Navigate` 返回 `ErrBusy`、启动新 Run 的 `Submit` 回执 `Rejected(nav_in_progress)`、`SaveDraft` 返回 `ErrBusy`，调用方 `ctx` 超时离开后释放屏障 C 仍把内存叶与 `state.json` 提交一致；`SaveMeta` 失败时内存叶不变；`pendingNav` 在途时发起 `Close` 不会在关闭写 `state.json` 后被旧 `SaveMeta` 覆盖选叶；追加 `advance=false` 旁路用量记录且水位 `Written/Synced` 连续推进；写队列中途注入 `Append` 部分字节与磁盘写失败；双进程 `Acquire` 争用只有一个拿 `history.lease` 租约；`Replace` 后旧 `Writer` 拿旧 `Position` 再 `Append` 必须被拒绝（代次不匹配） | 批次 1 |
| K07 释放与扩展权限边界 | 日志写者被测试屏障阻塞时两个 `Close` 并发、其中一个 ctx 超时：另一个继续等真实清理完成，租约未提前释放，会话写入口立即 `ErrClosed`；`Interactive=false` 下任何需审批工具都返回 `ResultDenied`；`Command` 与 `Hooks` 无法取得绕过审批执行工具的能力；`Inbox` 只能操作未认领项、暂存与草稿，不能释放已认领未提交项 | 批次 1 |
| K08 会话目录、配置信任与资源发现 | `Runtime.List` 只读 `MetaStore` 即给出 `CWD / Title / EntryCount / CreatedAt`（不打开日志）；`Archive` / `Delete` 的 `ErrBusy` 边界成立且删除会清理本会话 `blobs/`；项目配置只能收紧（`yolo`→`write` 生效、试图放宽硬拒绝被拒）；损坏 `config.yml` / `models.yml` 报具体文件与行号不伪装空配置；`.env` 默认禁读且 `read` 不能绕过；Skill 同名按项目 > 用户 > 内置裁决并记录来源；`Resume` 时 `CWD` 与 `Meta.CWD` 不一致仍可打开、工具用新 `CWD` 并发 `workspace_changed`；**G31 配置持久化与恢复**：`SetModel/SetThinking/SetApprovalMode` 在屏障卡住 `SaveMeta` 时 C 不阻塞，成功落盘提交后才改变生效选择并返回单调 `ConfigRevision`、落盘失败保留旧值；重开后恢复持久化的模型/Thinking/审批模式，优先级为 `OpenOptions.Model` > `Meta` > 全局默认（审批为项目收紧上限优先于宽松的 `Meta` 值）；`Navigate` 切叶后模型/审批不回滚，`meta_change` 为 `advance=false` 旁路不进叶链，`Branch`/`Fork` 新会话复制源会话当前选择；所选 Provider 被停用/删除后历史会话照常打开且下次模型请求明确报错要求改选、不静默换模型 | 批次 1 |
| K09 写前版本复核与编辑协议 | `edit` / `write` 在磁盘指纹与读取时不一致时拒绝写入并返回最新片段，不覆盖外部或用户终端改动；写后返回真实 unified diff；`edit` 两种表示（`replace` / `patch`）按配置二选一投影；多文件部分失败如实逐文件报告、不谎称全批回滚 | 批次 1 |
| K10 模型目录 `Catalog` 与连接测试（G30） | CRUD 与全局默认：`SaveProvider`/`SaveModel`/`RemoveProvider`/`RemoveModel`/`SetProviderEnabled`/`SetDefaultModel` 原子写 `models.yml`（文件权限 `0600`）并推进 `CatalogRevision`，`ID`/`APIType` 更新被拒改，`Enabled` 不被 `SaveProvider` 覆盖；`expectedRevision` 不符或外部编辑器改动磁盘文件指纹时返回 `ErrCatalogConflict` 且不覆盖；损坏 `models.yml` 时 `View.LoadError` 带文件与行号、`Providers` 为空，所有写方法返回 `ErrCatalogCorrupt` 且原文件字节不变，`Reload` 在修复文件后恢复并发布路由快照。默认与影响联动：`SetDefaultModel` 拒绝停用或缺密钥目标、允许显式清空；停用/删除命中全局默认时原子清空为留空、不自动换默认；`Impact` 合并 `ListMeta` 未打开会话与打开会话按 `SessionID` 去重给出 `SessionCount` 和不超过 5 条标题样本，`DefaultAffected` 准确，确认后若目录已变则 `Remove*` 因 CAS 拒绝须重查。连接测试：缺密钥、已停用、无模型时 `InvokedProvider=false` 且假 `Provider` 调用计数为 0；正常调用假 `Provider` 时捕获 `Request` 断言 `MaxAttempts=1`、`Attempt=1`、`ToolChoice.Mode=="none"`、`Tools` 为空、`History` 仅 1 条固定测试消息且不含目标会话的任何历史文本/AGENTS.md/附件、15s `Deadline` 设置，且会话 `history.jsonl` 无新增条目、无新 `RunResult`、无任何 `Snapshot.Usage` 增加、不发布会话 `Observer` 事件；适配器失败原因含密钥子串时 `Reason` 已脱敏；`demo` 服务商本地 `Attempts=0` 成功；保存新 Endpoint 后新会话下一请求用新 Provider 实例而在途假 `Generate` 继续持有旧实例直到结束 | 批次 1 |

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
| G16 | 持久 bash「超时转后台后继续复用同一进程」的命令所有权与输出归属未闭合 | fixed（v4.5 / v2.5） | 裁决「同一前台持久 Shell 同一时刻只跑一条命令；超时转后台即移交原进程给 jobs，前台另起干净持久 Shell」：①前台持久 bash 固定非交互管道模式（`--noprofile --norc`、关提示符与 history），在 bash 主进程内 `eval` 命令保留 `cd`/`export`/别名；stdout/stderr 走独立管道持续 drain，退出码与 `pwd` 走 `ExtraFiles` 独立控制 FD 的随机 `channelToken` 标记 `END` 帧；**完成判定只认 `END` 帧、绝不等管道 EOF**，帧后 25ms 收敛窗口收在途字节（防 `&` 孙进程继承控制 FD 拖住返回）。②超时默认策略转后台：旧 Shell 进程及其管道、已产出输出缓冲与最后 `originLeaf` 整体移交 `internal/jobs` 继续跑到该命令 `END` 帧并回收进程，**不再作为持久 Shell 复用**；会话立即以最后同步 `cwd` 新起干净前台持久 bash；工具槽立即以 `ResultOK` 终结返回 `JobID` 与已产出输出，文本如实说明环境变量/别名未迁移到新前台 Shell（`cwd` 已恢复到最后同步值）。③显式后台命令直接起独立一次性 bash 子进程交 `jobs` 管理，不经过也不占用持久前台 Shell。④超时 `terminate` 或用户 `Abort`：杀当前持久 Shell 整个进程组并标记失效（真实 `canceled` / 超时结果终结，绝不自动重发），下次调用可重建新 Shell 并提示状态重置。本机真实 bash 原型预验证（跨命令 `cd/export` 保留、`sleep 1.2 &` 8ms 出 `END`、超时移交后新前台 15ms 并发响应且旧任务按真实 `rc=0` 完成、新进程不继承旧 `export`）通过；移除「并发路径不实现」限制，实现验收按扩充后的 K04 与 S8 |
| G17 | Viva 桌面主线程约束、事件跨线程投递与 VT 仿真选型未验证 | fixed（v4.5 / v2.5） | **Viva 主线程与投递（基于本地缓存并实测 `github.com/vivaui/viva v0.7.1` 源码与运行）**：①入口定为 `app.RunApplication(start)`（`start` 在锁定的原生事件循环线程执行且须至少 `OpenWindow` 一次）；`cmd/gax/desktop.go`（`//go:build desktop`）的 `init` 调 `runtime.LockOSThread()` 满足 macOS AppKit；拆为 `main.go`（无标签只含 `main`）+ `cli.go`（无标签纯 Headless `runHeadless`）+ 互斥 `entry_headless.go`（`!desktop`）与 `desktop.go`（`desktop`），消除 `main` 重定义；`internal/ui` 不放标签、只被 `desktop.go` 引用（CI 默认 `go list -deps ./cmd/gax` 仍不含 Viva/`internal/ui`，且 `viva vet` 可无标签检查 `internal/ui`）。②跨线程到 UI 唯一走 `application.Delivery()`（`*app.Delivery`）：后台 goroutine 不碰 UI model 可变字段、不把 `ui`/`gfx` 节点传给 goroutine；幂等完整快照（流式预览累计文本、终端脏行快照）走 `PostLatest`（slot 每视图预注册复用、销毁 `Release`，满队不失败，绝不传增量或终态转换）；不可丢转换（Run 状态/终态、审批建立撤销、错误、`Gap`）走 `Post` 且必查返回 `false`（队列上限 `PostLimit=10000`），false 时置 `resyncNeeded` 并在下次成功投递/视图重进时 `Snapshot`+`HistoryPage` 重同步。③所有可能阻塞的 `Session`/`Catalog` 方法（`Submit`/`Abort`/`Navigate`/`SaveDraft`/`Compact`/`Close`/`Catalog` 写与 `TestConnection`/`Subscribe` 泵）均在 worker goroutine 带超时 `ctx` 执行，Viva 应用线程只跑纯 UI 状态与闭包。批次 2 门禁加 `go run github.com/vivaui/viva/cmd/viva vet ./internal/ui`（其 `uncheckedPost` 与跨 goroutine UI 检查）。本机已用 `headless.Open` + 真实泵循环实测 `Delivery`：200 并发 `Post` 全在 loop goroutine 执行、50 次 `PostLatest` 合并为 1 次最新值、`Release` 丢弃待执行项。④VT 选型与 G28 一并定稿为移植 motty（见 G28）；桌面 AppKit 真机与性能验收归入批次 2 S8/S10/§8.3（契约 fixed 不等于真机已验）。**〔自 v4.6 / G36 起被 Kite 方案取代：本行 `app.RunApplication`、`Delivery`、`PostLatest`/`PostLimit`、Viva `v0.7.1`、`viva vet` 与 `headless.Open` 实测记录仅作历史留存，禁止作为现行实现依据〕** |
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
| G28 | 设计稿「关于 → 致谢」已写死 `internal/term 移植自 motty`，而 VT 引擎选型随 G17 spike 未定稿 | fixed（v4.5 / v2.5） | VT 引擎定稿为 motty，按既定规则**关于页稿面与 `DESIGN.md` 致谢文案均不改**（`DESIGN.md` TC-19 同步转 `fixed`）。定稿来源：上游 `https://github.com/t8y2/motty`（Apache-2.0，`NOTICE` 含 `Motty / Copyright 2026 Motty contributors`），`internal/term` 目录，固定提交 `e9d9521e788975a5b9b8efe755b2b03e24f5e8bc`；采用**源码移植（vendored port）**而非 `go get` 依赖（上游 `module motty` 非远程模块路径且 `go.mod` 要求 `go 1.26.12` 会抬升工具链）。去上游 `gfx` 类型耦合移植边界（`internal/term` 零 GUI 框架 import；宿主侧转换自 G36 起对接 Kite `ui.KeyEvent`）：`keyboard.go`/`keys.go`/`win32input.go` 的 `gfx.KeyEvent`/`Key`/`Modifiers` 换成 `internal/term` 本地同名值类型（本地常量独立维护，不要求与宿主框架常量数值相等），`internal/ui` 侧做字段/键名映射转换；`search.go` 的 `text/find` 调用替换为 `internal/term` 内部纯标准库 `regexp`/`strings` 实现（其余引擎代码原本就只用标准库）。**本机预验证（非正式批次验收）**：按此边界移植后上游全部 **55 个 `_test.go` 测试文件在 Go 1.26.0 下 `go test` 全过**、`go build` 通过、`go list -deps` 无任何 GUI 框架或非标准库依赖。许可证落点：保留移植文件修改声明，上游 Apache-2.0 `LICENSE` 全文放 `third_party/motty/LICENSE`，根 `THIRD_PARTY_NOTICES` 写仓库 URL、commit SHA、Apache-2.0、`Copyright 2026 Motty contributors` 及适用的 `NOTICE` 文本（未移植的 rdpcore/ConPTY/图标/配色方案条目不带入） |
| G29 | 架构 §4.2 / §4.4 用 `state.json` 的 `leafID` 描述选叶权威，本文件 `Meta.Leaf` 是同一字段的另一写法，易读成两个字段 | fixed（v4.3） | 架构 §4.2 的 `state.json` 条目标注「`leafID`＝内核 `Meta.Leaf` 的落盘字段名」，§4.4 沿用同一字段名 |
| G30 | 架构 §7.1 要求 `~/.gax/models.yml` 增删服务商 / 模型、原子保存、记录全局默认、解析失败显示错误态并重试，批次 2 §3.1.5 还要求「连接测试（不发送用户历史、不计入任务）」；但 `Runtime` 只有 `Open / List / Archive / Delete / OpenSessions / Close`，没有目录读写、全局默认或连接测试入口，`Reload(ReloadConfig)` 是会话级且只返回错误 | fixed（v4.5 / v2.5） | 新增 `Runtime.Providers() model.Catalog` 与 `Options.ModelsFile`（默认 `<DataDir>/models.yml`），完整签名见 §1.2 `sdk/model/catalog.go`，由 `internal/catalog` 实现、`sdk` 装配。要点：①`View`/`Reload` 返回 `CatalogView`（含 `LoadError{Path,Line,Column,Message}`、`KeyState` 三态与 `DefaultModel`），文件损坏时 `LoadError` 非空且写方法一律回 `ErrCatalogCorrupt` 不覆盖原文件，`Reload` 即错误页重试。②`SaveProvider`/`SetProviderEnabled`/`RemoveProvider`/`SaveModel`/`RemoveModel`/`SetDefaultModel` 全部以 `expectedRevision` + 磁盘 SHA-256 指纹双校验 CAS 原子写（临时文件 fsync rename，`0600` 权限），冲突回 `ErrCatalogConflict`。③`SetDefaultModel` 校验目标存在、启用且非缺密钥；停用/删除命中全局默认时同一原子写清空默认留空、不自动替换。④`Impact` 查 `MetaStore.ListMeta` ∪ 打开会话 `Snapshot` 按 `SessionID` 去重给出受影响会话数/样本与 `DefaultAffected` 供 400 确认弹窗与「影响范围变化须刷新后重新确认」（靠 `expectedRevision` CAS 强制）。⑤`Protocols()`/`Presets()` 提供下拉动态协议与静态预设表（不联网拉目录）。⑥`TestConnection` 前置拦截缺密钥/停用/无模型（`InvokedProvider=false` 绝不调 Provider），正常时直连 `Provider.Generate`（`MaxAttempts=1`、15s `Deadline`、`ToolChoice=none`、仅 1 条固定 ping 消息、不建 Session/不写日志/不进会话用量与事件、结果脱敏），目录保存后自动发布新全局路由快照（在途请求持旧实例），并同步支持会话 `Reload(ReloadConfig)`。`Catalog` 后端纳入批次 1 交付与 K10 验收（不再阻塞批次 1），批次 2 界面只消费该端口 |
| G31 | 本文件 §1.1 的 `Open` 步骤写「读取 `MetaStore` 恢复选叶 / 草稿 / 暂存 / 审批模式与 `cwd / title / entryCount / createdAt` → 恢复模型与工具视图」，但 `Meta` 没有审批模式、模型或 Thinking 字段；`meta_change` 条目只记录变更，且不保证在叶路径上，`Navigate` 后是否回滚未定义 | fixed（v4.5 / v2.5） | 采纳「持久化在 `Meta` 随同一 CAS 写入，`meta_change` 只作历史展示记录」方案（`sdk/journal` 仍只依赖 `message`，无需新包依赖）：①`journal.Meta` 新增 `ModelProvider`/`ModelID`/`ThinkingLevel`/`ThinkingBudgetTokens`/`ApprovalMode` 5 字段（`state.json` 落盘 `modelProvider`/`modelId`/`thinkingLevel`/`thinkingBudgetTokens`/`approvalMode`）。②恢复优先级：模型为 `OpenOptions.Model`（显式传入）> `Meta` 非空已存选择 > `Catalog` 全局默认；审批为分层配置只收紧上限优先于 `Meta`（严格度 `yolo`<`write`<`always-ask`），否则取 `Meta`，空则取分层配置值；所选模型已停用/删除时仍正常打开历史、下次模型请求报具体原因要求改选而不静默换模型。③生效点：三种 `Set*` 与 `pendingNav` 共用单飞 `SaveMeta` 队列（C 不阻塞等盘），成功回执 `metaSaved` 在 C 串行提交点更新内存选择并推进实例内单调 `ConfigRevision`（FIFO 后发覆盖先发，已发出 `Generate` 不受影响；落盘失败保留旧值）。④`meta_change` 固定 `advance=false` 旁路（不推进叶、不污染对话树分叉、不进模型投影也不作恢复来源）；`Navigate` 不改模型/Thinking/审批，`Branch`/`Fork` 把当前已生效选择复制进新会话 `Meta`。同步修订 `architecture.md` §3.1 / §4.1 / §4.2 与 K08 / S12 |
| G32 | `Navigate` 生效点（本文件 §3.1）写「C 先登记待提交叶…用容量 1 reply 等确认」，与 `architecture.md` §3.5「C 绝不阻塞等待磁盘」及本文件 `Inbox` 行「不阻塞 C 信箱」直接冲突；且未规定在途期间并发 `Submit` / `SaveDraft` 或调用方超时后的选叶一致性 | fixed（v4.4 / v2.4） | `Navigate` 改为非阻塞两阶段：C 登记 `pendingNav` 并把 `SaveMeta` 交存储执行器单飞异步执行后立即返回信箱循环；完成回执 `metaSaved` 走优先控制槽（§5.1 规则 3）回 C 提交/回滚内存叶并向容量 1 `reply` 写一次结果；`pendingNav` 期间新 Run 启动 `Submit` 回执 `Rejected(nav_in_progress)`，并发 `Navigate`/`Branch`/`Fork`/`SaveDraft` 返回 `ErrBusy`；调用方 `ctx` 超时只解除自身等待，已派发 `SaveMeta` 完成后 C 仍提交内存保持一致；`Close` 关闭终态 `state.json` 排在单飞队列末尾防迟到覆盖。同步修订 `architecture.md` §3.5、§4.1，`go-kernel.md` §3.1 / §5 / §5.1 / §5.3 / §5.4 / K06 与 `architecture.md` S7 |
| G33 | 逻辑 `Revision` 要求「重放最大值恢复」（§7.3）但 JSONL 线格式（§7.2）无 `revision` 字段；`Meta.Revision` 注释却是元数据自身 CAS 修订，`state.json` 的 `revision` 与 `Snapshot.Revision` 同名异义；`architecture.md` §4.1 写 `Navigate` 更新 `Revision` 而 §3.1 不写，若纯切叶递增逻辑 `Revision` 会导致 W 的 `Written/Synced` 永远无法追上 `Revision` | fixed（v4.4 / v2.4） | 逻辑 `Revision` 只对入写队列的日志条目（含 `advance=false` 旁路）按序连续编号（不占 JSONL 字段），打开初始 `Revision = Written = Synced = 已验证完整前缀的非 Header 条目数`（`instance` 每次打开重生成；`Branch/Fork` 新文件重编）；纯 `Navigate` 只增 `pathEpoch` 与事件 `Seq`、更新 `Leaf`，不改逻辑 `Revision`/`Written/Synced`。`Meta.Revision` 改名 `MetaCASRevision`，`state.json` 对应落盘字段为 `metaRevision`，与逻辑 `Revision` 彻底分离。同步修订 `architecture.md` §4.1 / §4.2，`go-kernel.md` §3.1 / §7.1 / §7.3 / K06 与 `architecture.md` S7 |
| G34 | 崩溃恢复承诺「凭审批记录标 `denied/canceled`」（`architecture.md` §4.4、§4.3、本文件 §7.3），但审批决策不持久化；`exec_start` 定为 `advance=false` 旁路、不在叶回溯链上（§7.2），而恢复只扫叶路径尾部；§7.2 又写「恢复文案不假装区分得更细」自相矛盾；`architecture.md` §4.4 还引用 `Meta` 中不存在的「`state.json` 中断标记」，且「排除真实结果」未明确是否含 `synthetic:true`，影响二次打开幂等 | fixed（v4.4 / v2.4） | 区分运行期收口与崩溃重开：运行期取消/`StopLength` 由调度器补真实终态结果（`canceled` 等）并落盘；崩溃重开对无持久化 `toolResult` 的缺失 `Call` 一律补 `status=unknown, synthetic=true`（固定「副作用未知」文案，不合成 `canceled/denied`），`exec_start` 仅作可选诊断旁路、不参与恢复裁决。已持久化的 `toolResult`（含运行期真实结果与上次修复的 `synthetic:true` 条目）一律排除在补齐集合之外，保证第二次打开字节不变。删除未定义的「`state.json` 中断标记」与 `Meta` 字段引用，中断事实由 `synthetic` `unknown` 条目表达。同步修订 `architecture.md` §4.3 / §4.4、`DESIGN.md` 既有「已取消只用于已确认取消」口径与本文件 §7.2 / §7.3 / K03 与 `architecture.md` S4 |
| G35 | 租约锁文件命名不一致：`architecture.md` §4.2、本文件 §5.4、`batches.md` §2.1 与图索引 §6 用 `.lease`，本文件 §7.1 同一句内先写 `history.lease` 后又写 `.lease`，实现者若建两个锁文件会导致双进程防双写失效 | fixed（v4.4 / v2.4） | 全局统一锁文件名为 `history.lease`（常量，不随 `history.jsonl` rename），明确在架构 §4.2 目录布局、本文件 §5.4 / §7.1、`batches.md` §2.1 与图索引 §6 中统一命名 |
| G36 | 桌面 UI 框架原为第三方 Viva `v0.7.1`（壳层 `app.RunApplication` / `Delivery` / `viva vet`）；现改为专为 gax 打造并随 gax 协同迭代的 Kite，其入口模型（一次性 `view` + Signal）、`Engine.Post` 队列语义（无界 FIFO、无 `PostLatest`/`PostLimit`）、`ui.KeyEvent` 字段、自定义节点 IME 与 `Canvas` 文本能力均与旧裁决不同，直接替换字符串会产生不可编译或行为漂移契约 | fixed（v4.6 / v2.6） | **Kite 钉版与包边界**：`github.com/amuluze/kite` `v1.5.0-rc.1`（commit `6776da16b055460a14cf5416bf06e59f33ee70cf`），import `github.com/amuluze/kite/app`（`package app`）与 `github.com/amuluze/kite/ui`（`package ui`）；协同升级只钉固定 tag/commit 并同步文档，不跟浮动 `main`。纯 Go 无 cgo（`CGO_ENABLED=0`，依赖 `purego v0.11.1`，Apache-2.0），首期桌面平台 macOS 12+（`darwin && !ios`）。**入口**：`desktop.go` `init` `LockOSThread`；主线程 `a := app.NewApp()`（非主线程返回带 `initErr` 句柄，`NewWindow`/`Run` 报错且不碰 AppKit）→ `w, err := a.NewWindow(cfg, view)`（必须先成功建至少一个窗口；`TitleBarHidden` 保留原生红绿灯）→ `a.Run()`；Kite 无 `RunApplication`/`ErrNoWindows`；`view` 只在 `NewWindow` 运行一次。关窗与 Cmd+Q 经 `OnShouldClose`（内禁调 `w.Close()`）走确认，`TerminateAfterLastWindowClosed` 显式设为 `*bool(false)`，所有 session 清理在 `a.Quit()` 前完成（事件循环外 `Quit` 可能不跑 Go defer）。**投递**：`Signal` 非线程安全且 `Draw` 内 `Set` 会 panic；只用目标窗口 `w.Engine().Post`（或 `Context.Post`），禁用进程级 `ui.Post` 承载窗口状态（会被任意窗口排空）；`Engine.Post` 是无界 FIFO、仅引擎关闭/fn nil 返回 `false`，无内建 `PostLatest`。gax 在 `internal/ui` 实现 `uiDelivery`（`PostLatest(slot, any)` 每 slot 在途闭包 ≤1、`Release` 幂等使迟到闭包失效；`Post(fn)` 必查 `bool`；闭包按 `Seq` 单调丢弃过期更新）。`internal/ui` 无标签、只 import `kite/ui`、只被 `desktop.go` 引用，可用 `ui.NewTester` 无窗口测试。**键与终端**：`ui.KeyEvent{Key string, Text string, Mods Modifiers, Repeat bool}`（`ModShift/ModCtrl/ModAlt/ModCmd`）在 `internal/ui` 映射到 `internal/term` 本地 `KeyEvent`，`internal/term` 不 import Kite。**协同迭代工程项（非文本 open，但属批次 2 硬验收门禁，未交付前对应项记 `未执行`）**：K-IME（自定义焦点节点 IME 表面：非 TextInput/TextArea 节点接入 `interpretKeyEvents`、marked/range/commit 与候选窗 caret 回调）、K-CANVAS（`Canvas` 等宽文本批次绘制原语，当前 `Canvas` 无文本绘制方法）、K-VET（`cmd/kite` 增 `vet` 子命令，当前仅有 `build/dmg/notarize/icon`）、K-BUILD（`kite build` 增 `-tags` 透传）、K-SOAK（修复上游已记录未豁免的 `soakprobe -mode interactive` `lruCache` `SIGSEGV` 失败，并通过 Kite 原参数与 gax 2 小时混合负载 soak）。同步修订 `architecture.md` §2.1/§6.5/§8.1/§8.3/S10、`DESIGN.md` TC-22 与 `.pen/gax.ax` 关于页 Kite 行 |

状态汇总（2026-12-29，v4.6 / v2.6）：**G01–G36 全部 `fixed`，当前无 `open` 契约缺口**（G17 旧框架投递裁决自 G36 起由 Kite 方案取代，历史记录保留但不再作为实现依据）。这里的 `fixed` 只表示契约与签名文本已闭合一致；实现代码、K01–K10 / S1–S12 行为测试与桌面真机验收均仍处未执行阶段。G36 列出的 K-IME / K-CANVAS / K-VET / K-BUILD / K-SOAK 属 Kite 随 gax 协同迭代的未交付工程项，已在批次 2 设为硬门禁，未交付并验收前对应项必须记 `未执行`，不得以 Kite 现有 CI 绿或普通 `go vet` 豁免。后续实现或联调若发现新的行为/签名冲突，仍须先在本表登记 `open` 再同步修订签名与行为文档，不得以「全部 fixed」豁免登记流程。
