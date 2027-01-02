# gax 架构图 v3.2（精简核心）

> **v3.2 修订（2027-01-02）**：同步 [架构设计 v5.5](architecture.md)、[Go 内核设计 v3.4](go-kernel.md) 与 [实现批次拆分 v3.2](batches.md) 的 Run 预算自动续跑语义（已有进展时自动开新窗口，最多 16 窗口；`no_progress` 指纹不重置）。

> **v3.1 修订（2027-01-01）**：新增 6 张代码核验图（见 §7）——分层与包依赖、会话内核所有权与通道、一条 Turn 端到端时序、输入生命周期、双 Shell 进程边界、桌面宿主投递；均由 `go list` 与源码静态核验，只表达结构与边界，不新增裁决，冲突时以 `architecture.md` 为准。

> 图形索引 · 2027-01-02。依据 [架构设计 v5.5](architecture.md)、[Go 内核设计 v3.4](go-kernel.md) 与 [实现批次拆分 v3.2](batches.md) 整理，不新增行为裁决；与正文冲突时以架构正文为准。桌面基线为 Kite（`github.com/amuluze/kite` 模块钉版 `v1.5.3-0.20261230152923-4b631661e9a8`，基线 API `v1.5.2`）。图示为设计约束，覆盖 G01–G99；图中状态说明对应设计冻结时点；当前离线实现与验收范围见[批次 §2.2](batches.md)。本版（v3.0）同步架构 v5.0 / 内核 v3.0（拆除显式授权闸门：移除工作区启用/撤权、目标与摘要确认，缺省审批 `yolo`，保留硬拒绝、项目下限与服务逐次确认）、批次 v3.0 与验收矩阵 v1.3；v2.22 同步架构 v4.23 / 内核 v2.22（新建会话审批档位分层默认与显式覆盖）；v2.21 同步验收矩阵 v1.2、模型密钥本地加密 SQLite 存储切片（`<DataDir>/gax.db` / AES-256-GCM / 去环境变量与系统凭据库 / KeyState / SaveProviderKey）及深度架构图 G94–G99 状态。

- [跨层总览图](assets/architecture-overview.svg)：沿宿主 → SDK → 内核读到文件、网络和子进程，区分会话状态、实际发送目标与进程归属。
- [深度架构图](assets/architecture-deep-dive.svg)：沿内核箭头 ①–④ 追踪认领、停止与逐槽证据，再看下方的启动、提交和重开顺序。窄屏可打开原图放大。
- 代码核验图集（§7）：分层与包依赖、会话内核所有权与通道、一条 Turn 端到端时序、输入生命周期、双 Shell 进程边界、桌面宿主投递，共 6 张，2027-01-01 由 `go list` 依赖导出与源码静态阅读核验。

四个边界的读图入口：**授权**看 §2–3 的实际目标与 §5 的审批策略与工作区绑定；**数据**看 §5 的可见证据和 §6 的发布、回读与导出；**进程**看 §1 的输出归属和 §5 的失联处置；**事务**看 §4 的接收竞态与 §6 的跨存储可见性。下文 G76–G91 逐项标出对应门禁 K48–K63。

## 0. 阅读导航

### 0.1 任务 → 最小阅读集合

| 任务 | 必读 | 按需补读 |
|------|------|----------|
| 跨层总览与进程/数据归属 | 跨层总览图（`assets/architecture-overview.svg`） | §1–§2 |
| 包依赖、构建隔离或扩展挂点 | §1、§2 | architecture.md §7.3 |
| 会话执行闭环、输入与停止取回 | §3、§4 | go-kernel.md §5 |
| 工具批次、证据落盘与模型投影 | §5 | architecture.md §4.3 |
| 持久化、发布与重开 | §6 | go-kernel.md §7 |
| 核对冻结裁决与验收范围 | 文首说明与图注 | batches.md §3.3 |
| 代码核验图集（分层 / 内核 / 时序 / 输入 / 双 Shell / 投递） | §7 | §1–§6 |

### 0.2 读图规则

1. 图只表达结构与边界，不新增裁决；与架构正文冲突时以 `architecture.md` 为准。
2. 改架构或包图后同步本文件与 `.docs/assets/*.svg`，并运行文档门禁。
3. 新增或改动 SVG 必须在本文件登记链接（门禁检查未引用资产与 SVG 内的架构 / 内核 / 批次版本引用），并注明核验方式与日期。

## 1. 分层、依赖与构建隔离

实线为允许的导入/装配方向，虚线为接口实现或扩展注入。`sdk/message` 作为共享值类型被各公开包依赖，图中省略这些边。

```mermaid
flowchart TB
    subgraph HOST["宿主入口"]
        KITE["cmd/gax -tags desktop<br/>internal/ui + Kite 窗口"]
        TERM["internal/term + internal/termhost<br/>纯 Go VT 仿真 + 用户 PTY"]
        CLI["cmd/gax 默认构建<br/>Headless CLI（print / chat）"]
    end

    subgraph PUB["公开 sdk 层"]
        ROOT["sdk<br/>New / Runtime.Open / 扩展注入"]
        SES["sdk/session<br/>Control · Inbox · Tree · Observer<br/>Config · History · Jobs"]
        MOD["sdk/model<br/>ProviderBinding · Request · AttachmentReader<br/>TargetDescriptor · AuthResolver · Catalog"]
        TOOL["sdk/tool<br/>Registration · Tool"]
        EXT["sdk/extension<br/>Command · SkillSource · Hooks"]
        JRN["sdk/journal<br/>Store · MetaStore · BlobStore"]
    end

    subgraph KER["internal/ 内核（不依赖 Kite）"]
        COD["internal/coding<br/>会话协调者 C + 主 Loop"]
        AG["internal/agent<br/>单次模型调用适配"]
        AI["internal/ai<br/>预算与退避"]
        HIST["internal/history<br/>树索引 · 切点 · 模型投影"]
        COMP["internal/compact<br/>最小压缩"]
        GATE["internal/gate<br/>跨会话资源门"]
        SKILLS["internal/skills<br/>Skill 索引与 skill://"]
        TH["internal/termhost<br/>用户 PTY 池与 login shell"]
        TOOLS["internal/tools<br/>工具注册与内置工具"]
        SH["internal/shell<br/>Agent 持久 Shell"]
        JOBS["internal/jobs<br/>有限作业与服务"]
        ST["internal/store<br/>JSONL / Meta / Blob 文件实现"]
        PROV["internal/providers<br/>Anthropic / OpenAI 兼容 / OpenAI Responses / Gemini / demo 适配器"]
        CAT["internal/catalog<br/>models.yml 目录与连接测试"]
    end

    KITE --> ROOT
    KITE --> TERM
    CLI --> ROOT
    KITE --> TH
    TH --> TERM
    ROOT --> COD
    ROOT --> ST
    ROOT --> GATE
    ROOT --> JOBS
    ROOT --> PROV
    ROOT --> CAT
    CAT --> MOD
    ROOT -. 注入接口 .-> SES

    COD -. 实现 .-> SES
    COD --> AG
    COD --> HIST
    COD --> COMP
    COD --> JOBS
    COD --> GATE
    COD --> SKILLS
    COD --> AI
    COD --> TOOL
    COD --> TOOLS
    COD --> SH
    AI --> MOD
    HIST --> JRN
    COMP --> HIST

    ST -. 实现 .-> JRN
    TOOLS -. 实现 .-> TOOL
    PROV -. 实现 .-> MOD
```

约束：

- `Kite` 只出现在 `-tags desktop` 构建分支；默认构建 `go list -deps` 不含 `github.com/amuluze/kite`、`internal/ui` 与用户 PTY 视图。
- 用户终端（`KITE + TERM`）与 Agent Shell（`SH`）各自独立进程，互不读写对方屏幕或 stdin。
- `agent` 不导入 `history`、`store`、`config`、`coding`，仅做单次 `Loop.Send/Run` 适配；`sdk` 构造 `agent`、`gate`、`jobs`、`providers`、`store` 与 `catalog`；`coding` 构造 `tools.Registry`、`bashSession`（`internal/shell`）与 `internal/skills` 索引，并调用 `internal/ai` / `internal/compact`；`internal/tools` 不导入 `internal/shell`（v2.10 G92）。
- `history` 只经 `sdk/journal` 端口落盘、`ai` 只经 `sdk/model` 端口出网；`internal/store` 与 `internal/providers` 仅由 `sdk` 装配根构造并注入，内核包不直接依赖。
- 当前实现没有独立的 `internal/prompt` 包：请求快照、系统提示与 Skill 系统块在 `internal/coding`（`run.go` / `model_request.go`）组装，工具 Schema 来自 `internal/tools.Registry.Specs`，Skill 索引来自 `internal/skills`。
- 桌面入口与跨线程门禁（G36）：`cmd/gax/main.go` 与 `cli.go` 不带标签，`entry_headless.go`（`!desktop`）与 `desktop.go`（`desktop`）互斥提供 `entry`；`desktop.go` 的 `init` 调 `runtime.LockOSThread()`，主线程依次调用 Kite `app.NewApp()` → `a.NewWindow(...)`（`view` 只执行一次，信号驱动绑定）→ `a.Run()`。跨线程 UI 更新统一走目标窗口 `w.Engine().Post`（禁用进程级 `ui.Post` 承载窗口状态），由 `internal/ui` 的 `uiDelivery` 门面提供每 slot 最多 1 个在途闭包的 `PostLatest` 合并与直通 `Post`（必查 `bool`：Kite 中 false 仅表示引擎已关闭）；`Signal.Set/Update` 只在窗口 UI 线程执行，所有阻塞型 `Session`/`Catalog` 调用在 worker goroutine。`internal/ui` 无标签、只 import `github.com/amuluze/kite/ui`、只被 `desktop.go` 引用；CI 加跑 K-VET `go run github.com/amuluze/kite/cmd/kite vet ./internal/ui`（已随 PR #45 交付并通过）与 `CGO_ENABLED=0 go build -tags desktop`；Kite 模块钉版为 `v1.5.3-0.20261230152923-4b631661e9a8`（`go.mod` 无 `replace`）。
- 双 Shell 边界（G16 / G36）：前台持久 bash 同一时刻只跑一条前台命令（独立控制 FD 的 `END` 帧判完成、不等管道 EOF）；超时转后台把原进程移交 `internal/jobs` 跑到退出回收，前台可立即换 Shell，但不解除旧作业持有的工作区锁；以最后同步 `cwd` 新起干净持久 bash（`export` 变量不迁移）；显式有限后台起独立一次性 bash；服务须另行确认（§5）。用户终端 `internal/term` 为纯标准库自研 VT 屏幕模型（本地 `KeyEvent` 类型，不 import Kite 或任何 GUI 框架，`internal/term` 与默认构建均不含 Kite）；Kite 侧键事件为 `ui.KeyEvent{Key, Text, Mods, Repeat}`，由 `internal/ui` 转换。终端网格绘制原语（K-CANVAS）与自定义焦点节点中文 IME 表面（K-IME）已随 PR #45 交付；真机人工 IME、38 页并排与性能/截图验收仍记 `未执行`（见批次 §3.3）。

- 命令输出（G53 / K27）：按 `cmdID` 分配专属 stdout、stderr 管道，只有控制 FD 的 `END` 帧表示正常完成。结束后有界排空，25ms 只是延迟预算，不是归属判据；用受控旧管道写端在下一命令启动后写入标识，验证两路均不串流，不依赖子进程逃逸或存活。

### 桌面投递：有序转换与局部绘制分开（G43 / G44 / G64 / G71）

```mermaid
flowchart LR
    O["Observer"] --> T{"状态转换游标连续？"}
    T -- 是 --> P["有序 Post<br/>按序应用转换"]
    T -- 缺口 --> S["重抓完整会话 Snapshot<br/>重设恢复基线"]
    P --> U["目标窗口 UI 线程"]
    S --> U
    O --> B["流块按 MessageEvent.Version 合并 PostLatest"] --> U
    PT["用户 PTY"] --> G["终端网格按独立版本 PostLatest"] --> U
```

`EventConfig / EventInbox / EventView` 是类型化失效通知，按游标重读权威状态。`Snapshot` 覆盖 `Model / Thinking / ApprovalMode / ConfigRevision`、`Draft / Pending / Restores`、`Streams / SaveErr / CWD / ReadOnly / Compacting` 等；`Pending` 保留回执、文本、文件与认领标记。局部刷新不推进会话恢复基线，块版本与网格版本也不推进转换游标；不得跨转换或快照屏障合并，屏障前的迟到绘制不能覆盖新状态。

`Snapshot.View / Page.View / Event.Stamp.View` 共用 `session.ViewID{Instance, PathEpoch, Generation, Leaf, Revision}`；按同一捕获前缀对齐分页与增量，拒绝旧视图回包。超过 256 KiB 的事件在原 `Seq` 改发 `EventReference`，保留原种类和适用的 `ReferenceEvent.RequestID`。有历史 ID 时用 `Observer.HistoryEntry(ctx, view, id)` 在原视图回读，否则刷新快照；`HistoryItem.InputID / At` 供输入对账与时间展示，`JobOutput.Truncated / From` 标出缺失和实际起点（G89 / K61）。`Snapshot.FailedStreams` 只供本实例恢复失败片段，到下一 Run、导航或关闭为止，不跨重开。

## 2. 进程内扩展端口与后期扩展挂点

所有扩展都是受信的进程内 Go 接口实现，通过 `sdk.Options` 在 `sdk.New` 时注入。协议检查和回调限额不是沙箱。

```mermaid
flowchart LR
    subgraph EXT4["四类进程内扩展端口"]
        T["tool.Registration<br/>自定义工具"]
        P["model.ProtocolFactory / ProviderBinding<br/>实际路由与模型集合"]
        C["extension.Command / SkillSource<br/>本地命令与技能"]
        H["extension.Hooks<br/>BeforeRequest / AfterTool / OnEvent"]
    end

    REG["Runtime 只读注册快照<br/>同名冲突报错 · Open 绑定版本"]
    LOOP["统一执行内核<br/>审批与调度 → 写入或执行前同步声明<br/>→ 执行 → 结果入队并同步"]
    HOOKS["Hook 运行器<br/>Loop/worker 执行 · 超时/panic 隔离<br/>OnEvent 有界异步队列"]

    T --> REG --> LOOP
    P --> REG
    C --> REG
    H --> HOOKS --> LOOP

    subgraph FUT["后期适配器（不改内核，不在核心批次内）"]
        MCP["MCP 适配器<br/>远端 tool → tool.Registration"]
        SUB["子代理 task 工具<br/>内部调用 Runtime.Open 子会话"]
        OAUTH["OAuth 凭据<br/>实现 model.AuthResolver"]
        MODE["Plan 等模式扩展<br/>BeforeRequest + Selection"]
        RPC["RPC 适配器<br/>包装 session.Session 窄接口"]
    end

    MCP --> T
    SUB --> T
    OAUTH --> P
    MODE --> H
    RPC -. 仅调用公开接口 .-> LOOP
```

`Options.Protocols` 注册 `[]model.ProtocolFactory`，`Catalog.Protocols` 枚举协议；`models.yml` 使用 `api_type / env_var / model_id / context_window / max_output / thinking_levels / default_model`，请求携 `Request.MaxOutput`。

- **实际绑定（G76 / K48）**：`Options.Providers` 借用 `map[string]model.ProviderBinding`，`ProtocolFactory.New` 返回受管绑定。受管 Tool / Provider 可实现 `Close(ctx)`，最后引用排空后关闭。绑定含 `Provider` 和不可变的 `Targets []model.TargetDescriptor`；按模型核对实际提供方、协议、端点、凭据来源、路由代次与可用模型集合，和目录不符即拒绝。`TargetID` 纳入实际绑定，连接测试、正式发送、重试与 `AuthResolver.Resolve(ctx, target)` 用同一目标；公开 `model.Error` 不带原始错误链。只有 `Opaque.Scope.TargetID` 完整匹配（含代次）才保留该部件，否则剥离。
- **离线分支（G91 / K63）**：只有内置 demo 是离线路由，不能用自定义绑定覆盖。`OfflineDemo=true` 自动装配三套内存存储，拒绝显式存储、`DataDir`、`ModelsFile`、凭据配置、真实提供方和其他触盘选项，不访问用户文件、凭据或网络。文件验收走普通模式的显式离线适配器与临时根。

## 3. 会话执行闭环与汇合协议

```mermaid
flowchart TB
    U["宿主 Submit / CancelAdmission / Respond / Config"] --> C["协调者 C（唯一写者）<br/>优先控制槽 + 普通信箱"]
    C -- 已接收且允许启动 --> L["主 Loop L：预分配 requestID<br/>向 C 请求认领，选择等待 replyCh 或取消"]
    L --> Q["C 签发绑定 Run 与 loopGen 的 claimID<br/>尚未写历史"]
    Q --> R["L 构建请求快照并调用 BeforeRequest"]
    R --> V{"C 复核身份、停止、代次、可见尾与待投递集合"}
    V -- 同票仍有效但需重建 --> R
    V -- 已停止或身份失效 --> X["C 回收未提交票据，拒绝迟到提交"]
    X -- 当前 L 停止 --> Y
    V -- 通过 --> A["C 提交认领组并确认<br/>有用户消息才追加历史"]
    A --> Z{"实际绑定仍匹配且已确认、预算足够<br/>并能发送全部可见图片？"}
    Z -- 否 --> Y
    Z -- 是 --> M["L 调用 Provider.Generate<br/>成功的正常主请求才消费所含输入与作业通知"]
    M --> F{"Final.Stop"}
    F -- 工具调用 --> T["工具批次：声明、审批、执行与逐槽证据（§5）"]
    T -- 全部结果已同步 --> B{"安全边界有 Steer 或后续工作？"}
    B -- 有 --> L
    B -- 无 --> Y["LoopExit：C 先处理已冻结的停止意图"]
    F -- 自然结束或失败或取消 --> Y
    T -- 同步失败 --> Y
    AB["Abort：匹配活动句柄<br/>CAS 冻结策略 → 取消 Run → 投优先控制槽"] --> C
    Y --> J{"C 裁决当前 Run"}
    J -- 可继续且有待投递工作 --> L
    J -- 仅待原 Run 原分支有限作业 --> WA["waiting：无 L，保留 Run 句柄"]
    WA -- 合格作业结果或新 Steer 或停止 --> J
    J -- 终结 --> E["C 发布唯一 RunResult<br/>静稳后发 EventSettled"]
```

硬约束：

- C 永不调用 Hook、模型 I/O、工具或同步等磁盘 fsync；C 回复 `replyCh` 容量恒为 1，写回永不阻塞。
- `askCoordinator` 发送前分配 `requestID`；取消不依赖 L 是否已收到 `claimID`。C 按请求记取消墓碑，拒绝迟到请求，幂等回收已签发而未提交的认领；退出时按 Loop 身份清扫。`commit` 携票据和预分配的 `EntryID` 防重写。
- 不可变活动句柄以原子方式发布，绑定 `instance / runID / loopGen / cancel`；取消作用域是 Run。仅匹配身份的停止请求能冻结策略，先冻结再取消；C 串行裁决提交与停止，处理退出、终结或重启前排空对应停止意图。旧句柄不能停止后继 Run 或新一代 L。
- 公开 `Snapshot.State` 只有 `idle / running / waiting / stopping / closed` 五态；最近一次结果读 `Snapshot.LastRun`（`completed / failed / stopped`），切换视图重抓快照不会丢失「已完成/失败/已停止」区分。
- C→L 通知走非阻塞覆盖写通道（容量 1 + 单调 `notifyGen`），停止信号走独立 channel；C 写通知永不阻塞。
- 一个 Run 同时至多一个 L；进入 `waiting` 时 L 退出并报告 `LoopExit{reason, turn}`，续跑由 C 用同一 `RunID`、新 `loopGen`、Turn 起点与已确认消息引用重启。有限作业按 `JobID + seq` 去重；仅 `OriginRun` 仍在 `running / waiting` 且当前路径包含 `OriginLeaf` 时，`note(job_result)` 才可进模型或唤醒。停止、空闲、换分支或换 Run 只记旁路，不跨 Run 接管；旧作业旁路挂 `OriginLeaf`，`advance=false`。
- 作业完成、记入历史与投递分开。可见 note 以 `EntryID` 待投递，发送前可见尾或集合变化就重建；摘要、失败或进入重试都不消费。仍有待投递项不能自然结束，停止优先。服务从不进入等待条件。
- 默认每窗口最多 64 Turn、128 次 Generate（含摘要和重试）、总计 100 万 token（未知时估算并预留），等待不耗额度。窗口用尽且已有进展时自动开启新窗口续跑（同一 Run，最多 16 窗口，无需手动点击），下一次请求仍超出新窗口、无进展或自动窗口耗尽才 `failed(run_budget)`；连续三批相同且失败、被拒或无进展的工具调用以 `failed(no_progress)` 结束，自动续跑不重置该指纹；自动窗口耗尽后仍可显式 Continue。
- `MaxAttempts=1` 只约束单次底层调用，不证明 `Replayable`。每个逻辑请求固定协议、端点和凭据来源，发送前重验；仅安全时重试，`ErrorContextOverflow` 最多触发一次安全压缩恢复。目标变化即使同名也阻断发送，按 `Snapshot.TargetID` 展示并在每次出网前复核，不暴露密钥。
- 手动压缩只允许空闲启动，与新 Run 和树操作互斥，`waiting` 拒绝。用 `CompactRequest.OperationID` 对齐 `Snapshot.CompactID`，调用上下文只控制等待；`History.CancelCompact(ctx,id)` 精确取消，关闭也取消。
- 累积摘要（G83 / K55）把上次有效摘要和新增可覆盖段一起送入摘要请求，`coversUpTo` 只沿当前祖先链的合法切点单调前移，不跨过未投递输入或 note，不递归压缩。默认与主请求共用目标；`OpenOptions.SummaryModel` 另选目标时按 `Snapshot.SummaryTargetID` 复核并展示，无需单独确认。
- C 依次校验、转移状态、生成意图、非阻塞派发、核对回执作用域。正文按会话用 32 MiB LRU，索引精简，退役认领并限制热回执数量，仍须精确幂等。
- C 的状态组件共用单写者，身份表区分会话实例、Run、Loop、请求与票据。每 Runtime 最多 16 个活动 Run、32 个作业（每会话 4 个）、8 个隔离的不合作回调；回调退出才释放额度。限额不足时不放行新工作。

## 4. 输入与停止取回状态

```mermaid
stateDiagram-v2
    [*] --> admitting: 预检通过，按 PromptID 可见
    admitting --> [*]: 派发前取消，保留来源
    admitting --> saving: 派发 Pending 与来源的同一次 CAS
    saving --> frozen: 接收前取消，冻结启动
    frozen --> staged: CAS 已成功，原子转暂存，不启动
    frozen --> [*]: 确定未写入，保留来源
    saving --> queued: CAS 成功且接收先胜
    saving --> [*]: 确定失败则拒绝并保留来源
    queued --> claimed: C 在安全边界签发票据 claimID
    claimed --> claimed: 快照失效但票据有效，同票重准备
    claimed --> committed: C 复核并写入逻辑历史 OutcomeCommitted
    claimed --> staged: Interrupt 释放未提交认领
    claimed --> pickup: Withdraw 持久化待取回批次
    queued --> staged: Interrupt 或 CancelInput 转暂存
    queued --> pickup: Withdraw 持久化待取回批次
    queued --> [*]: CancelInput 直接移除
    pickup --> staged: ResolveRestore 原子转暂存
    pickup --> draft: ResolveRestore 确认合并并校验草稿修订
    staged --> [*]: RemoveStaged 移除
    draft --> [*]: 新 PromptID 再次 Submit
    staged --> admitting: OriginInputID 指向暂存来源，重新提交
    committed --> durable: 用户条目同步 OutcomeDurable
    durable --> [*]: 可清除持久 Pending
```

- **接收前停止（G77 / K49）**：首条 Prompt 尚无 `RunID` 时也能按 `Snapshot.Admitting` 中的 `PromptID` 调 `Control.CancelAdmission(ctx, promptID)`。派发前取消不写入；写入中先冻结，结果不明先对账，已写入的输入只转暂存。若接收先胜，取消返回 `ErrConflict`，改按确切 Run 调 `Abort`，或对未认领 Steer 调 `CancelInput`。`Close` 与 CLI Ctrl+C 走相同裁决。
- **命令回包（G82 / K54）**：派发命令时捕获实例、Run、路径和停止边界。`Command.NextPrompt` 返回时重验；失效只持久转暂存，不注入后继 Run，不把正文重解析为斜杠命令，关闭后不得启动。
- 已写入历史的认领组（`committed`）不再退回，即使取消也不回滚。上图展示持久化路径；`OutcomeDelivered` 另由包含该输入的正常主 Generate 成功判定，不是远端已读证明。`RunResult` 先于静稳通知。
- 输入编码后单项最多 256 KiB，待处理合计最多 4 MiB（含已认领），超限接收前拒绝。`Meta.Pending` 保留跨重开唯一的每次提交 `inputID`、`promptID`、正文、文件和顺序；来源草稿或暂存与入队同一次 CAS 更新。接收后的 `CancelInput` 只适用于未认领 Steer；中断和取回同样原子转移未提交项。
- 重开以已验证用户历史的 `payload.inputId` 对账；匹配项不重投，未匹配项按序只转暂存一次，绝不自动执行。只读只展示，不写回。
- 草稿、暂存、待取回批次彼此独立。`Withdraw` 把未提交项按 `message.RestoreBatch{ID, Items}` 写入 `Meta.Restores`，由 `Snapshot.Restores` 恢复；`StopResult.RestoreID / Restored` 不是唯一副本。调用超时或窗口关闭后仍能按 ID 取回。
- `Inbox.ResolveRestore(ctx, id, RestoreResolution{ToStaged, Draft})` 以一次 CAS 消费批次并转暂存，或按预期草稿 `Revision` 写入用户确认的合并稿；冲突不吞批次、不覆盖新输入。`Inbox.CancelInput` 只作用于未认领 Steer；`RemoveStaged` 按 `StagedInput.InputID` 移除。重发用 `Input.OriginInputID` 指向该来源，分配新的 `PromptID` 与 `inputID`，接收失败保留原暂存。
- `Inbox.SaveDraft` 返回新修订；`Submit` 仅在 `Input.DraftRevision` 非空且匹配时清除对应版本的草稿。命令和 `Submit(Continue=true)` 不消费输入正文，不追加用户消息。

## 5. 工具批次、证据落盘与模型投影

```mermaid
flowchart TB
    F{"含 Call 的模型输出"} -- StopLength --> X["整批仅预览：output_truncated<br/>不建槽、不执行、不伪造结果；显式 Continue"]
    F -- 正常工具调用 --> A["追加助手声明：batchId，A=0、B=1"]
    A --> B["建槽：Effect / Resources / Depender<br/>审批和依赖等待不占执行名额"]
    B -- 写入或执行 --> G{"通过审批策略与硬拒绝？"}
    G -- 否 --> DEN["记录 denied，不执行"]
    DEN --> E
    G -- 是 --> S["W 同步助手声明"]
    S -- 已同步 --> V{"复核审批、敏感路径与资源门禁"}
    V -- 被拒绝 --> DEN
    V -- 通过 --> C["复核敏感路径后执行，bash 另过启动门<br/>UI 按完成顺序更新"]
    B -- 只读且资源门禁通过 --> C
    C --> D["例：B 先完成，立即追加 toolResult 1<br/>A 后完成，再追加 toolResult 0；各接当时的叶"]
    D --> E["W 同步全部结果"]
    E -- 已同步 --> P["模型投影：过滤旁路与不可见项<br/>按 batchId 归组，按 ordinal 重排"]
    P --> M["下一次 Generate：History 中 A → B，全部配对"]
    S -- 失败 --> H["阻断后续副作用和请求，报告错误，不自动重放"]
    E -- 失败 --> H
```

- `Append` 入队不等于 `Synced`。C 不等盘，执行方等同步回执；`Progress.SideEffectStarted` 标明副作用是否已经开始。结果未同步就崩溃不能断言结果已保存。槽输出上限 8 MiB，每会话为完成回执预留 32 MiB。
- **审批策略与工作区绑定（G85 / K57）**：工作区绑定规范 CWD 与目录文件身份，`Snapshot.WorkspaceID` 标识当前绑定；无工作区启用/撤权闸门与目标确认步骤，打开会话即按分层默认 `approval_mode`（缺省 `yolo`）裁决。改绑或目录身份替换使原可写绑定失效（`ErrWorkspaceChanged`），`Runtime.Rebind` 要求关闭、旧 CWD 匹配与新 `.gax/config.yml` 合法并清除已存审批选择；复制只携带目标目录身份。
- 策略不绕过硬拒绝与 `ApprovalFloor`；并行服务仍逐次确认，`yolo` 不豁免。所有读取入口（含 grep、glob）统一检查敏感路径，Agent 清理环境中的 `BASH_ENV` 和密钥变量。
- Runtime 内跨会话共用工作区门禁。已知文件操作持共享锁并按规范路径有序取读写锁；未知写或执行默认独占，未知读与写、执行互斥。等待可取消。有限 bash 超时移交不释放锁，有限后台最长 30 分钟，届时终止，退出才解锁。
- `bash mode=service` 用独立进程；须逐次交互说明并确认并发写风险，yolo 不豁免，非交互拒绝，项目可禁止。不得自动升级或接管未跟踪子进程。服务与用户 PTY 都可能并发改盘，不能靠长期占锁隔离，操作前须复核磁盘；服务仍受配额和清理约束，`JobSummary.Service` 标识，仅记旁路，不阻塞 Run 终结、不唤醒、不注入。
- **外部竞争（G80 / K52）**：协作写者持锁；覆盖前保留可恢复的原内容和拟写证据，紧邻 rename 复核内容摘要与父目录身份。已知变化不覆盖，效果无法判定时报 `unknown`，不向外部编辑器承诺可移植的原子 CAS。
- **图片（G84 / K56）**：工具结果 `message.Result.Images []message.Attachment` 写入 `payload.images`，与 `Artifacts / RawBlob` 分离。每次 `Generate` 的 `model.Request.Attachments` 仅允许经 `AttachmentReader.Open(ctx, blob)` 读取最终可见投影中授权的图片引用，不开放私有产物或原始输出；不支持该投影时发送前报 `unsupported`。调用结束撤销访问并关闭已开流。Blob 限额为每会话 512 MiB、每 Runtime 数据根 4 GiB。
- **迟到证据（G86 / K58）**：每槽只有一个不可改写的 `toolResult`。迟到事实只追加私有 `note`（`source=late_evidence`，目标为结果 `EntryID`），不重复配对、不进模型，也不冒充 §6 的用户核实。

### 启动门与进程失联（G79 / K51）

```mermaid
flowchart TB
    A["声明已同步，获准执行"] --> S["starting 同步后才启动受控进程"]
    S --> R["门内登记进程身份并同步 running"]
    R -- 复核通过 --> C["放行本次命令"]
    C -- 确认结束 --> T["同步 terminal"]
    S -. 重开无终态 .-> U["JobUnknown：展示并阻断冲突副作用"]
    R -. 重开无终态 .-> U
    U -- 证明已退出或人工核实并记录 --> V["解除该项阻断，不重发命令"]
```

- 前台持久 bash **每条命令**、有限后台和服务均过启动门；已有 Shell 也须在放行命令前完成前两次同步，失败不放行。`kind=job` 生命周期旁路记录 `JobID`、启动 nonce、PID/PGID、进程出生及系统启动身份、来源和服务标志，不进模型，与有限作业的 `note(job_result)` 分开。
- 每次启动配随父进程存活的看护，管道 EOF 时尽力清理受控进程组，不常驻，不保证回收脱离组的后代。重开仅凭 PID 不发信号；缺终态项列入 `Snapshot.Jobs`，不自动接管、执行、唤醒或杀进程。未核清前拒绝冲突副作用及归档、删除、改绑。只读仅展示；`Jobs.ResolveUnknown(ctx, id, note)` 记录人工核实，不控制进程。
- CLI 用 `gax chat --resume <id>` 按 ID 恢复，默认按分层 `approval_mode`（缺省 `yolo`）裁决，无启用/目标确认步骤。交互命令：`/approve <id>`、`/deny <id>`、`/restore <id> staged|merge`、`/jobs`、`/cancel <job-id>`、`/resolve-job <id> <说明>`、`/cancel-compact <id>`、`/flush`。退出码 0 成功、1 任务失败、2 参数/配置/输入错误、130 已停止。

## 6. 持久化与重开拓扑

```mermaid
flowchart TB
    C["协调者 C<br/>Revision · Seq · 内存叶"] -->|"有序写队列（8MiB 背压暂停新副作用，不堵控制）"| W["日志串行写者 W<br/>独占 fd / Offset / history.lease 文件锁"]
    W --> S["journal.Store<br/>history.jsonl<br/>Append vs Sync 分离 · Replace 换 Generation"]
    C -->|"字段意图 FIFO → 单飞执行器确认前缀 Sync 后 CAS"| M["journal.MetaStore<br/>state.json：叶 + 整段前缀尾位置<br/>Pending、草稿、暂存、待取回、工作区与选择"]
    T["工具、附件或复制生产者"] --> B["journal.BlobStore.Put<br/>校验内容 → 文件 fsync → 原子发布 → 目录 fsync"]
    B -- 成功后可引用 --> W
    B -- 成功后可引用 --> M

    S --> Q["捕获日志前缀；只读时以前后两次 Meta 夹读"]
    M --> Q
    Q -- 只读且确认竞争 --> RETRY["有界重试，耗尽报 ErrReadConflict"]
    Q -- 快照一致 --> R["校验 Header、完整行、父链与重复 ID<br/>保留损坏原件，仅使用可验证数据"]
    R --> V{"Meta 叶与前缀位置有效且同代？"}
    V -- 是 --> A["以 Meta.Leaf 为起点（可为空根）<br/>仅重演 Position 之后有效的推进条目"]
    V -- 否 --> H["换代时优先用有效 Header 的 recoveryLeaf / recoveryCount<br/>仅重演锚点之后的推进；无有效锚点才从头重演并提示"]
    A --> P{"持独占写租约并请求可写？"}
    H --> P
    P -- 否 --> N["不改日志；只读预览仅虚拟补齐缺失结果"]
    P -- 是 --> FIX{"需要修复？"}
    FIX -- 否 --> SY
    FIX -- 是 --> D["脏尾先备份，仅在新副本剔除<br/>缺失结果补 unknown、synthetic"]
    D --> G["单次 Replace：新代 Header 携恢复叶和覆盖条数<br/>与修复条目同文件生效"]
    G --> SY["持租约 Sync 已验证前缀或修复后的新代"]
    SY -- 成功 --> I["对账 Pending，按需 SaveMeta 后开放写入"]
    SY -- 失败 --> ERR["不发布可写状态，不放行副作用"]
```

- **发布（G78 / K50）**：按会话写不可变 SHA-256 对象。`BlobStore.Put` 须校验内容、同步文件、原子发布并同步父目录后才算成功；任何一步失败均不得发布引用，包括日志、Meta CAS 和跨会话复制。
- **可见性（G87 / K59）**：三存储共享的生命周期清单 `Manifest` 由 `MetaStore` 独立于可删除的 Meta 持有。按 ID 排序取会话生命周期保护，再取所需写租约，最后取目录锁，禁止反向取锁。幂等 CAS 按 `creating → ready → deleting → deleted` 推进；创建或复制完整持久化才发布 `ready`，失败副本不可见并清理。删除先转 `deleting` 再跨存储清理，完成后永久保留 `deleted` 墓碑。
- **回读（G89 / K61）**：无需 SQLite。`MetaStore.ListMeta` 仅列可见会话的轻量 `[]journal.Summary`，目录影响计算也只看 `ready`；恢复按 ID 定位，正文通过 `Reader.ReadRange(ctx, position, n)` 按需读取。
- **只读（G88 / K60）**：读取 Meta → 捕获日志快照 → 再读 Meta，比对修订、代次和偏移。只对确认的并发变化重试，最多 3 次，仍冲突报 `ErrReadConflict`；稳定损坏不冒充竞争，不修盘、不回写。
- 重开时 `Snapshot.Verified` 表示结构验证通过的前缀修订，`Written=Verified`，`Synced=0`；只读始终不推断已同步，0 表示未知，不表示未保存。水位 `Synced ≤ Written ≤ Revision` 是逻辑修订号账本，与 `journal.Position.Offset` 字节偏移分开维护：逻辑 `Revision` 只对进入写队列的日志条目（含 `advance=false` 旁路）连续编号，纯 `Navigate` 切叶只增 `pathEpoch` 与事件 `Seq`、不改 `Revision`；`state.json` 的 `metaRevision`（`Meta.MetaCASRevision`）只是元数据自身 CAS 修订，与逻辑 `Revision` 无关。
- `Meta.Leaf` 指选择，`Position` 指此次捕获并同步的**整段日志前缀尾**，不是所选条目的末尾。即使选空根或切回旧叶，也不重演前缀内的旧推进；锚点后的有效追加才可继续推进。换代后若 `SaveMeta` 尚未成功，不把旧代偏移套到新文件。已存在的真实或合成结果均计入配对，不重复修复。
- `Navigate / Branch / Fork` 用 `Cut{View, Entry}` 绑定完整 `ViewID`，先解析实际目标，再共享合法切点检查。旁路、未闭合批次内的任何切点（含穿插的作业 note）返回 `ErrConflict`。`HistoryItem` 提供 `Advance / Batch / Ordinal` 与 `CanNavigate / CanBranch / CanFork`。分页令牌绑定实例、`pathEpoch`、日志代次、捕获前缀修订及末条 ID；追加不扰动已有分页，重写使令牌失效。
- **切叶与草稿（G81 / K53）**：`Navigate(ctx, cut, session.DraftDecision{ExpectedRevision, Action})` 在一次 CAS 内提交选叶与草稿决定。非空草稿冲突必须选择：`preserve` 保留原稿、只返回候选；`stage` 暂存原稿再放入候选；`replace` 明示覆盖。修订不符不切叶、不改稿。
- 所有 `SaveMeta` 按会话单飞异步执行；字段意图按 FIFO 在派发时基于最近确认的 Meta 重建，成功才提交，失败使依赖意图失败，写入结果不明先对账。C 下发后立即返回信箱循环；导航由优先槽 `metaSaved` 成功回执提交内存叶。`pendingNav` 期间新 Run `Submit` 回执 `Rejected(nav_in_progress)`，并发 `Navigate` / `SaveDraft` 返回 `Busy`；`Close` 终态写排在队尾。
- 会话目录扁平化为 `~/.gax/sessions/<session-id>/`（无工作区维度），租约锁文件固定为 `history.lease`（不随 `history.jsonl` rename）；`Meta.CWD` 记录工作区；`BlobStore` 按会话隔离，所有读者（含已打开的 Blob 流）持独立于写租约的共享删除保护。删除需独占并先立墓碑，再跨存储清理，部分失败可幂等重试。未挂接对象须固定保护，仅在关闭或显式 `Runtime.CollectBlobs(ctx,id)` 取得独占后离线标记清扫。
- `History.RecordVerification(ctx, session.Verification{ID,Target,Conclusion,Text})` 只针对 `unknown` 的 toolResult 条目 ID，结论为 `applied / not_applied / partial`。追加私有旁路 note（`advance=false`），随目标复制，不改原结果、不进模型。
- 只读 Resume 按会话 ID 打开，即使 CWD 缺失也不创建目录、不执行副作用。可写打开的工作区不符返回 `ErrWorkspaceChanged`；显式确认后仅在会话关闭且可独占写时用 `Runtime.Rebind(ctx, sessionID, expectedCWD, newCWD)` 改绑，清除已存审批选择并重载项目，不自动执行。
- 目录删除（G46）：`RemoveProvider / RemoveModel` 接受 `CatalogImpact.Token`（`model.ImpactToken`），绑定目标、`CatalogRevision`、已排序的受影响会话 ID 和默认项。提交时持稳定的 `models.yml.lock` 重验，跨 Runtime / 进程串行化目录写和文件会话引用变更（持久选择、新建、删除、分支、分叉）；不承诺对任意外部编辑器的原子 CAS。
- **换代修复**：脏尾先复制为 `history.corrupt-<ts>.jsonl` 留证，再把截至最后一个已验证完整 LF 的前缀写入 `Replace` 新副本，绝不原地截断原件。崩溃重开未配对缺失项一律补 `status=unknown, synthetic=true`，随新代锚点一次替换；只读仅在内存虚拟配对。不合成 `canceled/denied`，已持久化的真实结果原样保留，`exec_start` 不参与补配判定；进程归属另按 §5 的 `kind=job` 恢复。
- **保存与导出（G90 / K62）**：`Session.Flush(ctx)` 等待捕获的日志前缀同步和对应 Meta 意图确认，返回 `session.SavePoint` 与错误，不关闭会话。`History.Export` 按 `ExportRequest.Mode` 导出：默认 `share` 脱敏；显式 `backup` 含私有内容，要求已同步且一致的日志与 Meta；`rescue` 可带内存尾部，用清单标明水位和缺失项。授权不可移植，导出成功不代表源会话已保存。
- 会话模型与审批恢复（G31）：`state.json` 持久化 `modelProvider / modelId / thinkingLevel / thinkingBudgetTokens / approvalMode`（对应 `Meta` 同名字段），随单飞 `SaveMeta` 同一 CAS 写入；模型恢复优先级为 `OpenOptions.Model` > `Meta` > `Catalog` 全局默认；审批优先级为 `OpenOptions.ApprovalMode`（新建落盘、恢复仅本次）> `Meta` > 分层默认 `approval_mode`（项目只收紧），再与项目配置只收紧的下限取严，未存选择的会话在 `Reload(ReloadConfig)` 时跟随新默认。`SetModel/SetThinking/SetApprovalMode` 在落盘回执提交点生效（C 不等盘），`Navigate` 不改选择，`Branch`/`Fork` 复制已存选择并继承本次覆盖；`meta_change` 固定 `advance=false` 旁路，只作展示不作恢复来源。所选模型停用/删除后会话照常打开查看历史，下次模型请求明确提示改选、不静默换模型。

## 7. 代码核验图集（v3.2）

本节 6 张图由 2027-01-01 的 `go list` 依赖导出与源码静态阅读核验（`internal/coding`、`sdk`、`internal/*`、`cmd/gax`、`internal/ui`），只表达结构、所有权与边界，不新增裁决；与 §1–§6 或 `architecture.md` / `go-kernel.md` 冲突时以正文为准。

### 7.1 分层与包依赖

- [分层与包依赖图](assets/architecture-layers.svg)：宿主 → sdk 装配根 → `internal/coding`，以及「coding 直接导入的 9 个内核包」与「仅 sdk 构造注入的 store / providers / catalog」两组边界；Kite 只出现在 `internal/ui` 与 `desktop` 标签文件。对应 architecture.md §2.1 与 go-kernel.md §1。

### 7.2 会话内核：所有权、goroutine 与通道

- [会话内核所有权图](assets/architecture-session-kernel.svg)：协调者 C 独占会话状态、写者 W 独占租约与偏移并单飞落盘、主 Loop L 与工具槽 worker 只经优先控制槽回调；图下汇总通道容量与配额。对应 architecture.md §3.5 与 go-kernel.md §5。

### 7.3 一条 Turn 的端到端时序

- [Turn 端到端时序图](assets/architecture-turn-sequence.svg)：Submit 接纳与 Pending CAS、认领与提交、模型请求与退避、工具批次逐槽证据落盘、投影重排、续跑与 Run 终态共 27 步。对应 architecture.md §3.4 与 §4.3。

### 7.4 输入生命周期

- [输入生命周期图](assets/architecture-input-lifecycle.svg)：admitting → saving → queued → claimed → committed → durable → delivered，以及取消转暂存、待取回批次与草稿合并共 15 条迁移。对应 architecture.md §3.3 与 §4.1。

### 7.5 双 Shell 与进程边界

- [双 Shell 进程边界图](assets/architecture-dual-shell.svg)：Agent 持久 bash、看护 helper 启动闸、作业移交与用户 login shell / VT 仿真的物理隔离；启动门、未决归属与回收规则。对应 architecture.md §6.4 与 §6.5。

### 7.6 桌面宿主投递

- [桌面宿主投递图](assets/architecture-desktop-delivery.svg)：订阅 worker 的有序转换、缺口重抓、可合并值的 PostLatest、超大事件引用冷读与终端网格版本；只有窗口 UI 线程写 Signal。对应 architecture.md §8.1。
