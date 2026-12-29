# gax 架构设计 v4.6（精简核心基线）
>
> **v4.6 修订（2026-12-29）**：按内核缺口表 **G36** 将桌面 UI 框架由 Viva 整体替换为 **`Kite`（`github.com/amuluze/kite`，`v1.5.0-rc.1`）**——Kite 是专为 gax 打造的 Go 原生桌面 UI 框架，随 gax 一起协同迭代开发。①桌面壳层改用 `github.com/amuluze/kite/app`、视图与自绘改用 `github.com/amuluze/kite/ui`（壳层 `/app` 布局自 `v1.5.0-rc.1` 起生效；钉版 commit `6776da16b055460a14cf5416bf06e59f33ee70cf`，协同升级必须钉固定 tag/commit 并同步 G 表，不跟浮动 `main`）。②入口改为 `app.NewApp()` → `a.NewWindow(...)`（一次性 `view` + 信号驱动绑定）→ `a.Run()`，主线程 `runtime.LockOSThread()` 保留；Kite 无 `RunApplication`/`ErrNoWindows`，改用 `TitleBarHidden`（原生红绿灯）与 `OnShouldClose`/`TerminateAfterLastWindowClosed` 接管关窗与退出确认。③跨线程投递不再使用旧框架 `Delivery`/`PostLatest`/`PostLimit`：统一走目标窗口 `w.Engine().Post`（禁用进程级 `ui.Post` 承载窗口状态），由 `internal/ui` 的 `uiDelivery` 门面实现每 slot 最多 1 个在途闭包的合并快照投递与必查返回值的 `Post`；Kite `Signal` 非线程安全、只能在窗口 UI 线程 `Set`。④终端键转换改为 Kite `ui.KeyEvent{Key, Text, Mods, Repeat}` 映射到 `internal/term` 本地类型，`internal/term` 零 GUI 框架 import。⑤Kite 当前源码尚未覆盖或需协同补齐的能力明确列为 **Kite 协同迭代契约项**：自定义焦点节点 IME 表面（**K-IME**）、`Canvas` 等宽文本批次绘制原语（**K-CANVAS**）、`kite vet` 静态门禁（**K-VET**）、`kite build -tags` 透传（**K-BUILD**）以及上游交互 soak `SIGSEGV` 已知失败项闭合（**K-SOAK**）；这些工程项未交付验收前，对应批次 2 终端中文 IME、终端性能、UI 静态门禁与桌面可发布验收项一律记 `未执行`，不得以 `go vet` 或 CI 绿冒充通过。⑥默认构建隔离对象改为 `github.com/amuluze/kite`，关于页「运行环境」改显示 `Kite` / `v1.5.0-rc.1`（`DESIGN.md` TC-22）。以下 v4.5 及更早修订记录中的 Viva 表述仅作历史存档，现行桌面契约一律以本节后的 v4.6 正文为准。
>
> **v4.5 修订（2026-12-29）**：按内核缺口表 G16 / G17 / G28 / G30 / G31 裁决闭合全部剩余 `open` 项——**G01–G35 至此全部 `fixed`，当前无 `open` 契约缺口**。①§6.4 Agent 持久 bash 定死「非交互管道 + 独立控制 FD 随机 token `END` 帧完成判定（不等 EOF）」；超时转后台移交原进程给 `jobs` 跑到退出回收、前台立即按最后同步 `cwd` 新起干净持久 bash（环境变量/别名不迁移并如实说明），显式后台起独立一次性 bash；终止/Abort 杀进程组不重发。②§8.1 落地 Viva v0.7.1 主线程与 `Delivery` 跨线程投递契约（`Post` 查 false、`PostLatest` 仅完整幂等快照、阻塞调用全在 worker）；入口拆为 `main.go`/`cli.go`（无标签）与 `entry_headless.go`/`desktop.go` 互斥标签文件，`internal/ui` 无标签只由 `desktop.go` 引用。③§6.5 VT 引擎定稿源码移植 `t8y2/motty` `internal/term`（固定 commit `e9d9521e788975a5b9b8efe755b2b03e24f5e8bc`，Apache-2.0），本地 `KeyEvent` 类型与内部 `find` 实现去除 Viva 耦合，关于页 motty 致谢保留不改。④§7.1 新增 `model.Catalog` 目录端口（`Runtime.Providers()`）：CRUD/全局默认/影响预查/最小隔离连接测试、CAS + 文件指纹冲突、损坏拒绝写不覆盖。⑤§3.1 / §4.1 / §4.2 会话模型/Thinking/审批选择随 `Meta` 单飞 `SaveMeta` 持久化并明确恢复优先级与生效点；`meta_change` 固定 `advance=false`；`Navigate` 不改选择，`Branch`/`Fork` 复制选择。配套 K04 / K08 / K10 与本文 S8 / S10 / S12 更新。逐项裁决见 [Go 内核设计](go-kernel.md) §8.2。契约缺口关闭不代表实现测试或真机验收已执行：实现行为证据仍按 K01–K10、S1–S12 与 §8.3 批次验收记录。
>
> **v4.4 修订（2026-12-29）**：按内核缺口表 G32–G35 裁决同步闭合 4 处契约缺陷：§3.5 / §4.1 `Navigate` 改为非阻塞两阶段 `SaveMeta`（C 不阻塞等盘，`pendingNav` 期间冲突入口按 `nav_in_progress` / `Busy` 拒绝，调用方超时后仍保持内存与 `state.json` 一致）；§4.1 / §4.2 分离逻辑 `Revision`（仅对入写队列的日志条目连续编号，纯 `Navigate` 只增 `pathEpoch` 不改 `Revision`）与 `Meta.MetaCASRevision`（`state.json` 落盘 `metaRevision`）；§4.3 / §4.4 崩溃重开未配对 `Call` 统一补 `status=unknown, synthetic=true`（与 `DESIGN.md`「已取消只用于已确认取消」对齐，删除无持久证据的审批/`exec_start` 细分与未定义的 `state.json` 中断标记字段，明确已持久化结果含 `synthetic` 参与配对排除以保证二次打开幂等）；§4.2 租约锁文件统一为 `history.lease`。K03 / K06 与本文 S4 / S7 同步加断言。逐项裁决见 [Go 内核设计](go-kernel.md) §8.2（G32–G35）；其余 open 缺口仍为 G16、G17、G28、G30、G31。
>
> **v4.3 修订（2026-12-29）**：§2.1 分层图把 `agent → internal/shell` 改为 `internal/tools → internal/shell`（`bash` 工具经 `Registration.New(sessionID)` 取本会话 Shell，`tool.Invocation` 不带 Shell 句柄，`agent` 无需直接依赖 Shell），并写明 `internal/tools / shell / jobs / compact / ai / providers` 由 `sdk` 构造注入；§3.1 宿主窄接口补 `PutAttachment / OpenAttachment`；§6.1 / §6.2 补 `Registration` 的 `Approval.NeedsConfirm` 与 `Concurrency.Limit` 及其裁决位置；§4.2 标注 `state.json` 的 `leafID` 即内核 `Meta.Leaf` 的落盘字段名；按 G23 裁决落地后台作业事件（`jobs` 事件与 `Snapshot.Jobs`），§3.1 / §4.1 / §6.4 / §9.2 同步。逐项裁决见 [Go 内核设计](go-kernel.md) §8.2（G23、G24、G26、G27、G29）；另登记 G30 / G31 为 open。
>
> **v4.2 修订（2026-12-29）**：工具结果投影过滤口径改为「只剔除 `modelVisible` 缺省/false 的 `note`」（作业结果 `note` 进模型）并修正旁路条目归属描述；条目字段名对齐 JSONL 线格式；补齐 `waiting` 期间 Steer 唤醒与 Run 运行中后台作业结果的归属；`models.yml` 接口类型补 `demo` 保留字、Thinking 档位声明改为可选；终端回滚默认与 VT 实现来源对齐设计稿；退出总清理截止对齐内核清理超时；分层图对齐内核包边界。逐项裁决见 [Go 内核设计](go-kernel.md) §8.2。
>
> **v4.1 修订（2026-12-29）**：审批三档语义与稿面对齐（`write`＝读写自动、执行需确认）；选叶恢复以 `state.json` 的 `leafID` 为权威；工具结果投影改为「先过滤、再按 `batchId` 归组」，不再假设物理相邻；后台作业结果改为 `note(modelVisible)` 条目；手动压缩改走 Turn 安全边界；补齐会话管理、草稿、暂存与单条撤回接口并把存储寻址扁平化；重试与退避收敛到 `internal/ai`；`StopLength` 与「继续请求」定规则。逐项裁决见 [Go 内核设计](go-kernel.md) §8.2。

> 设计基线 · 2026-12-29。本文规定目标行为和实现边界，不代表已实现或已通过验收；当前仓库处于设计基线阶段，尚无 Go 实现。窗口视觉与交互见 [DESIGN.md](../DESIGN.md)，Go 包依赖、公开签名与并发协议见 [Go 内核设计](go-kernel.md)，落地顺序见 [实现批次拆分](batches.md)，架构图索引见 [架构图](architecture-diagrams.md)。本文取代 v3.1（历史版本可从 git 记录查阅）。

**gax 是用 Go 实现、以 Kite 原生 GUI（`github.com/amuluze/kite`，专为 gax 打造并协同迭代）为主入口的桌面 Coding Agent。** 精简核心只做三件大事并做扎实：**会话闭环**（模型流、工具、输入调整、审批、压缩、会话树与重开恢复）、**双终端**（模型使用的持久 Agent Shell 与后台命令、用户独立的桌面终端 rail）、**进程内可扩展端口**（工具、Provider、命令与 Skill、生命周期 Hook 四类注册与订阅接口）。

## 1. 设计原则、范围与裁剪边界

1. **先定义会话与终端行为，再选择宿主呈现。** Headless（CLI / Print）与 Kite 桌面共用同一个 `sdk` 与执行内核；有没有窗口不改变工具注册、审批规则或会话树语义。
2. **执行内核原生实现，单进程自足。** Go 1.26 实现会话协调、模型流、工具调度、双 Shell、历史树与压缩。不依赖常驻 daemon、外部数据库、Node/Python 扩展宿主或内嵌 Web 服务。语言服务器、用户 Shell 等外部程序按能力使用，不是打开会话的前提。
3. **单一写者与显式身份。** 会话协调者独占运行状态与 Run 终态，主 Loop 独占当前执行进度，日志写者独占文件偏移与租约；三者通过带身份的值和消息交接，不共享可变会话对象。
4. **可扩展性落在稳定的进程内端口，而不是预建插件平台。** 内置工具、第三方 Go 工具、内置 Provider、自定义 Provider、本地命令与 Skill 全部走同一公开接口注册。外部扩展（MCP、子进程插件、RPC 客户端）未来作为适配器接入这些端口，不反向进入内核。
5. **按可观察证据验收。** 每条行为以可重放场景验证：输入何时生效、模型看到什么、哪些工具有副作用、事件顺序、落盘与重开结果。证据状态四选一：`未执行 / 通过 / 失败 / 不可验证`。

### 1.1 核心保留与裁剪非目标

| 领域 | 精简核心保留（当前基线） | 裁出核心（非当前目标） | 未来扩展挂点（§7.3） |
|---|---|---|---|
| 输入与运行 | `Prompt`（空闲启动）+ `Steer`（运行中调整方向，下一安全边界生效）+ `Abort`（仅停止 / 停止并取回）+ `Continue`（空闲时不追加用户消息续跑）；本地斜杠命令可零次模型调用直接完成；单条撤回与暂存编辑 | `Aside`、`FollowUp`、`AbortAndPrompt` 路由；`immediate/wait` 中断细分；`one-at-a-time/all` 批量策略；流内中断重采样 | `Route` 可向后新增枚举值；「继续请求」用 `Input.Continue` 表达而不新增 `Route`；不为兼容旧值改变 `Steer` 边界语义 |
| 会话执行 | 单会话最多一个活动 Run 与一个主 Loop；`Run / Turn / Attempt` 分层；`RunResult`（成功/失败/停止）与静稳 `settled` | `Loop` 作为公开三层嵌套实体与多 Loop 嵌套恢复状态机；公开 `WaitForRunEnd`（保留 `WaitRun` 与 `WaitForSettled`） | 多阶段连续执行仍在单 Loop 内完成，不暴露额外状态层 |
| 会话树 | 树形 JSONL 与父链；`Navigate` / `Branch` / `Fork`；重开校验与中断尾部修复 | 助手块级截断（`Cut.Block`）；离开分支自动生成模型摘要；`checkpoint` / `rewind` 探索回收工具 | `Tree` 接口与条目类型可扩展新条目，不改 `parentId` 链 |
| 上下文 | 输入预算估算与上下文百分比；手动 + 阈值/溢出最小压缩（模型摘要生成新条目，不删旧历史） | 分支摘要合并、Provider 原生历史替换、空闲自动压缩、多候选无收益循环策略 | 压缩通过内部策略接口迭代；`Hooks.BeforeRequest` 可补充只读上下文 |
| 模型 | `model.Provider` 端口；首批 Anthropic Messages、OpenAI Chat Completions 兼容（含 Ollama 类端点）与离线确定性 Provider；`SetModel` / `SetThinking`；有限 Attempt 预算与瞬断/限流退避 | OpenAI Responses、Gemini/Vertex、Bedrock 等首批内建矩阵；OAuth 与系统凭据库（先做环境变量 `AuthResolver`）；凭据池轮换、多角色自动回退链；Provider 服务端会话租约暂存 | 新协议实现 `model.Provider` 注册；OAuth/凭据库实现 `AuthResolver` |
| 工具与审批 | 内置 `read / write / edit / glob / grep / bash`；进程内 `tool.Registration` 注册与 `AllowedTools` 筛选；三档审批（默认 `write`）+ 首次启用确认；结果 Hook 改写模型可见文本 | `ask / todo / task / wait / eval / checkpoint / rewind` 内置工具；magic 辅助模型编辑与 4 种 Edit 协议矩阵；`always-ask-cached`；工具推测执行；沙箱/隔离执行后端 | 新工具经 `tool.Registration` 注册；进程隔离作为未来外部执行后端接入 |
| Shell 与后台 | Agent 持久 bash（cwd/变量保留、超时转后台）；本会话后台 Shell 作业列表、取消、输出读取与去重结果交付 | 子代理、Advisor、Collab、`AgentRegistry` / Agent Hub；`each/all` 分组暂扣窗口与 run-ms 计时重设算法 | 子代理可作为进程内 `task` 工具调用 `Runtime.Open` 实现 |
| 会话模式 | 审批模式三档（`write` / `always-ask` / `yolo`），无独立「模式状态机」 | Plan / Goal / Loop / Vibe / Prewalk 五种内建模式及其交接状态机 | 用 `Hooks.BeforeRequest`（追加提示）+ 工具 `Selection`（筛选工具）组合实现模式扩展 |
| 配置与扩展 | 分层配置（默认 → 用户 → 项目收紧 → 会话）；`models.yml`；命令注册表、SkillSource、进程内生命周期 Hook（3 个点位） | MCP Host、外部扩展进程协议、JS 扩展宿主、插件商店与热加载；运行中 Go 代码热替换 | MCP 远端工具适配为 `tool.Registration` 注入 `tool.Registry` |
| 宿主与互操作 | Kite 桌面主窗口 + 终端 rail；Headless CLI / Print；JSONL 原生格式版本化 | RPC / daemon 对外服务、多进程共享协调（保留本机文件写者租约防双开）；外部会话格式导入导出互操作；记忆后端；Eval Python/JS 内核；SessionSecrets 代号投影与流式规则中断 | `session.Session` 窄接口可直接被 RPC 适配器映射；原生格式用 `version` 演进迁移器 |
| 桌面界面 | 窗口壳（标题栏/侧栏/标签/状态条）、消息与工具卡、输入窗口（草稿/Steer 待发/暂存）、审批确认、模型设置与选择、命令面板、终端 rail、归档会话 | Agent Hub、子代理树视图、独立差异审阅页、浏览器/画布/SSH 主机 rail、图形化分支树编辑器 | 新视图只订阅 `Observer` 与调用窄接口，不持有执行状态 |

### 1.2 裁决顺序

1. **行为契约优先**：本文规定可观察行为。
2. **跨包交接其次**：`go-kernel.md` 规定 Go 类型与并发协议。若 Go 签名无法实现本文行为，属于内核契约缺陷，记入 `go-kernel.md` §8 缺口表并修订签名；不得为迁就旧签名删减行为，也不得以行为条款为由私加未声明字段。
3. **呈现服从契约**：`DESIGN.md` 与 `.pen/gax.ax` 只规定呈现，不裁决运行行为。

## 2. 运行关系与所有权

### 2.1 模块分层

```mermaid
flowchart TB
    GUI[Kite 桌面 desktop / ui] --> SDK[公开 sdk 装配根]
    CLI[Headless CLI / Print] --> SDK
    EXT[进程内扩展 Go 包] --> EXTAPI[公开 sdk/extension · tool · model]
    SDK --> S[internal/coding 会话协调者]
    S --> A[internal/agent 主 Loop]
    S --> H[internal/history 会话树与投影]
    S --> CP[internal/compact 上下文压缩]
    A --> AI[internal/ai 流归一与预算]
    A --> PR[internal/prompt 系统提示与工具 Schema 投影]
    A --> T[internal/tools 工具与审批]
    T --> SH[internal/shell Agent 持久 Shell]
    S --> J[internal/jobs 后台 Shell 作业]
    H --> JN[sdk/journal Store / MetaStore / BlobStore 端口]
    AI --> MP[sdk/model Provider 端口]
    SDK --> ST[internal/store JSONL / 元数据 / Blob 文件实现]
    SDK --> PV[internal/providers Anthropic / OpenAI 兼容 / demo 适配器]
    SDK --> CAT[internal/catalog 模型目录实现]
    CAT --> MP
    GUI --> TM[internal/term 用户 PTY 与屏幕仿真]
    EXTAPI -. 进程内注册 .-> SDK
```

依赖方向：`host（cli / desktop）→ sdk → internal/coding → internal/agent → internal/ai`；`history` 可保存带类型的消息与工具结果，`agent` 不依赖 `history`、`store`、`config` 或具体厂商。`internal/prompt` 是纯函数库（系统提示块组装、工具 Schema 投影、Skill 索引渲染），由 `agent` 在工作 goroutine 调用，`coding` 不依赖它。`sdk` 是唯一装配根，直接构造具体实现并通过端口注入内核，不使用服务定位器或全局「当前会话」。`internal/history` 只经 `sdk/journal` 端口落盘，`internal/ai` 只经 `sdk/model` 端口出网；`internal/store`（文件实现）与 `internal/providers`（协议适配器）仅由 `sdk` 构造并注入，内核包不直接依赖（包边界以 `go-kernel.md` §1 为准）。

**装配与持有**：`internal/tools`、`internal/shell`、`internal/jobs`、`internal/compact`、`internal/ai` 与 `internal/providers` 都由 `sdk` 构造并按会话注入；`agent` 持注入的 `internal/tools` 实例驱动工具批次，不自行构造 Shell 进程——`bash` 工具经 `Registration.New(sessionID)` 取得本会话 Agent Shell（`tool.Invocation` 不携带 Shell 句柄），因此依赖边是 `agent → internal/tools → internal/shell`；`coding` 持 `internal/jobs` 实例并接收作业信箱。模型目录实现 `internal/catalog` 同样由 `sdk` 构造并暴露为 `model.Catalog`（§7.1）。包边界以 `go-kernel.md` §1 的内部包表为准。

**构建隔离**：`cmd/gax/main.go` 与 `cli.go` 不带标签，`entry_headless.go`（`//go:build !desktop`）与 `desktop.go`（`//go:build desktop`）互斥提供 `entry`（详见 `go-kernel.md` §1 与 G36）；只有 `desktop.go` 导入 Kite 壳层 `github.com/amuluze/kite/app` 与 `internal/ui`，`internal/ui` 自身不带标签且只 import Kite 跨平台核心包 `github.com/amuluze/kite/ui`（不 import `kite/app`）。默认构建（不带标签）只包含 Headless 与纯 Go 终端仿真，不含 Kite 依赖。CI 用 `go list -deps ./cmd/gax` 断言默认构建传递依赖不含 `github.com/amuluze/kite`、窗口绑定与用户 PTY 视图包；Kite 核心 `ui` 与壳层 `app` 均已核实可在 `CGO_ENABLED=0` 下跨平台编译（含 Linux），因此 `go test ./internal/ui` 配合 Kite `ui.NewTester` 可无窗口运行。

### 2.2 作用域与所有权

| 生命周期 | 拥有者与数据 | 结束方式 |
|---|---|---|
| Runtime | 一个 `sdk.Runtime` 实例：模型目录快照、进程内注册表快照（Tool / Provider / Command / Skill / Hook）、共享 HTTP 连接池与限流、已打开会话注册、后台 Shell 作业路由 | `Close(ctx)` 停止新建会话并关闭所持会话，释放共享资源；同进程可建多个独立 Runtime |
| Workspace | 明确的规范化 `cwd`、项目配置只读视图、工作区级用户终端（仅桌面 `TerminalManager` 按工作区持有一个）；工作区列表（路径与排序）是宿主状态，由桌面持久化到 `~/.gax/workspaces.json`，内核不持有工作区注册表 | 移除工作区前用 `Runtime.List` 展示关联会话与终端；不删除仓库文件与历史 |
| AgentSession | 独立会话树与历史句柄、主 Loop（一次 Run 内常驻，让出或终结即退出）、模型与思考等级、审批模式、工具视图、Agent 持久 Shell、Steer 待投递队列与暂存、草稿、压缩状态 | `BeginDispose` 拒绝新工作，`Close(ctx)` 幂等等待清理；GUI 切换标签不是 `Close` |
| Run / Turn / Attempt | Run 是一次连续工作期（可因等待后台命令处于 `waiting`）；Turn 是一次模型响应及其工具批次；Attempt 是一次真实模型请求尝试 | Run 终结后拒绝旧身份迟到结果推进新状态；关闭视图不销毁 Run |
| View | 窗口选中会话、`viewEpoch`、滚动锚点、展开态、焦点、IME 预编辑；草稿按会话保存于 `MetaStore` | 可重建；重进视图只换观察对象，不影响后台会话 |

禁止 `os.Chdir`、改写进程环境或按「最后打开的会话」路由请求。所有会话、工具与 Shell 操作显式携带 `CWD` 或会话绑定路径。桌面多会话各自可以拥有活动 Run，不设全局「同一时刻只允许一个 Run」的互斥锁；资源压力由 Runtime 共享的模型请求并发与工具执行并发配额约束。

### 2.3 Runtime 会话管理入口

除 `Open` / `Close` 外，`Runtime` 提供会话目录与生命周期入口（签名见 `go-kernel.md` §1.1）；`Runtime.Providers()` 另返回模型目录端口 `model.Catalog`（见 §7.1），与 Runtime 同生命周期（`Close` 后调用返回 `ErrCatalogClosed`）：

| 入口 | 语义 | 约束 |
|---|---|---|
| `List(ctx, SessionFilter)` | 按工作区 `CWD` 与归档状态筛选，返回 `SessionSummary`（`ID / CWD / Title / EntryCount / Archived / CreatedAt / UpdatedAt / State`） | 只读 `MetaStore`，不打开日志、不获取写租约 |
| `Archive(ctx, id, archived)` | 置位或清除归档标记 | 归档前须结束相关运行；不删除历史、草稿或暂存 |
| `Delete(ctx, id)` | 彻底删除会话目录（`history.jsonl`、`state.json`、本会话 `blobs/`） | 仅允许已归档、无打开实例、无活动 Run 的会话，否则 `ErrBusy`；删除后应用内不可恢复 |
| `OpenSessions()` | 当前进程已打开的会话句柄快照 | 供「后台保留运行」的标签重新找回会话 |

`Meta.Title` 由协调者在首条用户消息落盘后写入（取该消息文本前若干字符并截断），`Meta.EntryCount` 与 `Meta.CreatedAt` 随追加维护；侧栏与归档页所需字段一律来自 `MetaStore`，不读日志正文。

## 3. 会话执行、输入与事件

### 3.1 宿主窄接口

宿主只持有 `session.Session`，通过访问器拿窄接口（完整签名见 `go-kernel.md` §3）：

| 接口 | 方法 | 核心语义 |
|---|---|---|
| `Control` | `Submit` | 提交 `Prompt`（空闲启动 Run）、`Steer`（运行中排队调整方向）或 `Continue`（空闲时不追加用户消息续跑）；返回接纳/排队/本地已处理/拒绝回执，不等模型结束 |
| | `Abort` | 对指定活动 Run 执行 `Interrupt`（未投递 Steer 转暂存）或 `Withdraw`（停止并取回未投递 Steer 为返回草稿），清理完成后返回；目标 Run 已结束或会话空闲时返回空 `Restored`，不改队列与暂存 |
| | `Respond` | 定向应答一次性审批请求；过期、已答或非本实例请求拒绝。主任务在等该应答时此入口必须可用 |
| | `LookupInput` | 按 `PromptID` 查询最近回执与最终 `Outcome`；同 ID 同内容幂等，同 ID 不同内容报冲突 |
| | `WaitRun` | 只等指定 Run 的已发布终态 `RunResult`；后继 Run 不阻塞它。终态缓存淘汰后明确报 `OutcomeUnknown` |
| | `WaitForSettled` | 等当前无活动 Run、无接纳交接、无待投递输入、无计划唤醒时返回 `settled` 事件的观察游标；超时不取消会话工作 |
| `Inbox` | `CancelInput` / `RemoveStaged` / `SaveDraft` | 单条撤回**未认领** Steer（`toStaged` 决定转暂存或直接移除）、移除暂存项、保存草稿并返回新草稿修订；已认领未提交项返回 `Busy`（须 `Abort(Withdraw)`） |
| `Tree` | `Navigate` / `Branch` / `Fork` | 基于稳定 `EntryID` 与 `Revision` 切点操作，不用界面行号；详见 §4.1 |
| `Observer` | `Snapshot` / `Subscribe` / `HistoryPage` | 快照与游标原子对应；按游标增量订阅，环溢出明确报 `Gap` 后重取快照；历史按**全树物理顺序**分页，条目带子节点数（>1 即分支点）与是否在当前叶路径上；快照含本会话后台作业表（`Snapshot.Jobs`），作业状态变化与终态走 `jobs` 事件（`JobEvent`） |
| `Config` | `SetModel` / `SetThinking` / `SetApprovalMode` / `Reload` | 前三种选择变更由 C 按接收顺序排入与 `pendingNav` 共用的单飞 `SaveMeta` 队列（C 不阻塞等盘），在每次落盘成功回执 `metaSaved` 的串行提交点更新对应已生效选择并返回实例内单调递增的新 `ConfigRevision`（FIFO 后发覆盖先发，不影响已发出的在途 `Generate`；落盘失败保持旧值返回 `error`，调用方 `ctx` 只控制自身等待）；持久化字段随 `Meta` 保存到 `state.json` 跨重开恢复（§4.1 / §4.2）。`Reload`（`ReloadConfig`/`ReloadSkills`）重读外部配置与 Skill 索引，与 `Catalog.Reload` 共用路由快照重建函数，在 worker 解析后交 C 提交；重载失败保留可诊断旧状态 |
| `History` | `Compact` / `Export` | 手动触发压缩（仅返回本次实际写入结果）；导出原生 JSONL 与元数据，不触发模型或工具 |
| `Jobs` | `List` / `Cancel` / `ReadOutput` | 查询、取消本会话后台 Shell 作业或读取其增量输出；不控制其他会话 |
| 生命周期 | `BeginDispose` / `Close` | 两阶段释放；`Close` 幂等并等待真实清理，调用方 ctx 超时只解除自身等待 |
| 附件 | `PutAttachment` / `OpenAttachment` | 把图片等附件发布到本会话 `BlobStore`（单件上限与类型限制见 `go-kernel.md` §5.2，默认 20 MiB），按 `Blob` 读回并校验该对象在本会话可见引用集合内；调用方负责关闭返回流 |

所有 `Submit` 使用调用方 ctx 控制**接纳阶段**（等入队或返回 Busy/取消）；一旦回执为 `Accepted/Queued`，后续执行归会话所有，调用方 ctx 取消或关闭窗口不取消它。RPC/网络未来若透传 `Submit`，断线后用 `LookupInput` 查询结果。

### 3.2 执行单位与状态

- **Session** 是可恢复的会话树；**Run** 是一次连续工作期（空闲被输入唤醒 → 若干 Turn → 结束，或因后台命令未完成进入 `waiting`）；**Turn** 是一次模型响应及随后整批工具处理；**Attempt** 是一次底层模型请求传输，只用于流归属与用量去重，不是用户任务。
- 单会话同一时刻最多一个活动 Run、一个主 Loop。协调者串行处理所有改变运行状态的事件。
- 公开 `RunState` 只有 5 个稳定值：`idle`、`running`、`waiting`（Run 未终结，主动让出等待后台命令结果）、`stopping`（收到停止意图正在收口）、`closed`（会话实例已释放，不写入历史终态事件冒充成功）。
- 最近一次已终结 Run 的结果由 `Snapshot.LastRun`（`completed / failed / stopped` + `Reason`）提供，重连或重抓快照后界面仍能区分「已完成 / 已停止 / 运行失败」。

```mermaid
stateDiagram-v2
    [*] --> idle
    idle --> running: 接纳 Prompt / 空闲 Steer / 允许的唤醒
    running --> running: 工具批次完成进入下一 Turn / 边界注入 Steer
    running --> waiting: 所有当前工作已交付且仍有本会话后台作业未完成
    waiting --> running: 所等待的后台作业结果交付并续跑
    waiting --> running: 用户 Steer（C 立即重启 L，新 Turn 认领交付；§6.4 唤醒规则③）
    running --> stopping: Abort
    waiting --> stopping: Abort
    running --> idle: Run 终结发布 RunResult
    stopping --> idle: 收口前台流与工具并发布 RunResult
```

- **自然终结**：模型返回非工具调用结束原因、无待消费 Steer、无待执行工具、无正在让出等待的后台作业，协调者检查并关闭 `RunID`（发一次 `RunResult` 终态事件）。循环内部让出（如 Turn 之间取 Steer）**不产生公开 Run 终态**。
- **等待与唤醒**：若模型让出但本会话仍有它启动且允许唤醒的后台 Shell 作业，Run 进入 `waiting` 而非结束；任一被等待作业结果完成交付后转回 `running` 续跑；模型尚未让出（Run 仍 `running`）时完成的作业结果在下一安全边界进入下一 Turn；`waiting` 期间到达的用户 Steer 同样转回 `running`（§6.4 唤醒规则③）。所有作业终结或被取消后若仍无后续工作，Run 正常结束。
- **静稳 `settled`**：满足「无活动 Run、无处于交接中的输入、Steer 队列与暂存投递无待消费项、无待发布终态回调」时发布一次 `settled` 事件（携带最后处理的输入 ID 与观察游标）。`WaitForSettled` 等待该条件。纯后台只读查询、订阅者消费慢、日志 `Sync` 磁盘刷盘不阻塞 `settled`（未落盘标记由 `Snapshot.Written / Synced` 单独呈现）。
- **销毁不伪造成功**：`Close` 中断活动 Run 时按 `stopped`（原因 `session_closed`）记录或明确以关闭原因唤醒 `WaitRun`/`WaitForSettled` 等待者；不合成 `completed`。

### 3.3 输入模型：Prompt、Steer 与停止取回

输入先经斜杠命令解析：命中已注册 `extension.Command` 时，由协调者路由到 worker goroutine 执行 `Command.Run`（C 只路由与登记，不执行扩展代码；命令拿到受限上下文，不得绕过审批直接调内部工具执行器），完成后以 `Handled` 回执返回并产生输入结果事件，**不启动模型请求**。命令在空闲与运行中都可提交，运行中同样按本地命令处理、不进入 Steer 队列；同一 `PromptID` 在命令执行期间重复提交返回原回执，不重复执行副作用。`CommandResult.NextPrompt` 非空时由协调者代为提交：会话空闲用 `Route=Prompt`，有活动 Run 用 `Route=Steer` 指向该 Run，并在回执 `Receipt.FollowUp` 给出新 `PromptID`。

| 输入/动作 | 空闲时 | 运行中 | 生效边界与限制 |
|---|---|---|---|
| `Submit(Route=Prompt)` | 启动新 Run（`Accepted`） | 拒绝（`Rejected`，原因 `run_active_use_steer`）；UI 在运行中提交按钮固定使用 `Steer` | 保证活动 Run 期间只有一条用户输入队列，杜绝多通道优先级歧义；命令的 `NextPrompt` 在运行中改用 `Steer`，不套用本行 |
| `Submit(Continue=true)` | 不追加用户消息，直接以当前历史启动新 Run（`Accepted`）；历史为空时拒绝（`empty_history`） | 拒绝（`Rejected`，原因 `run_active`） | 「继续请求」与失败后续跑的唯一入口：只写一条不进模型的 `note` 记录续跑原因；历史若含未配对 `Call`（只可能来自崩溃修复）先按 §4.4 补齐再发；不重做已落盘工具 |
| `Submit(Route=Steer)` | 等同 `Prompt` 启动新 Run（`Accepted`） | 进入 Steer 待投递队列（`Queued`，关联当前 `RunID`；指向过期 Run 拒绝且不回退为新任务） | 在**安全边界**认领：①当前模型流自然结束或当前工具批次完成之后、下一次模型请求发送之前；②若模型本要让出，Steer 直接促成下一 Turn；③Run 处于 `waiting` 时到达的 Steer 立即唤醒：C 重启 L 并在新 Turn 认领交付，不等后台作业（§6.4 唤醒规则③）。Steer 注入成为正式用户消息进入历史，每个输入组只交付一次 |
| `Abort(Interrupt)` | 空闲或目标 Run 已结束：返回空 `StopResult`，不改队列与暂存 | 取消当前流读取、退避与待审批请求；已在运行的前台工具按取消语义收口（能取消则取消，不可中断系统调用等其自然返回或转后台，结果如实记录） | 未投递 Steer **转入会话暂存（staged）**并持久化到 `MetaStore`，不自动投递、不填入输入框草稿；`StopResult.Restored` 为空 |
| `Abort(Withdraw)`（停止并取回） | 空闲或目标 Run 已结束：返回空 `Restored`；撤回暂存项改用 `Inbox.RemoveStaged` / `Inbox.CancelInput` | 同 `Interrupt` 清理流程 | 把可撤回的用户 Steer（含已认领但**尚未写入历史/确认发送**的组）按原顺序汇总到 `StopResult.Restored` 并从队列与暂存移除；桌面只把 `Restored` 填入草稿，绝不覆盖用户已在输入框写的新草稿（桌面合并策略：草稿非空时放入暂存或提示，由用户确认合并） |

**认领三时点与唯一持有者**：

1. **排队持有**：`Submit` 接纳后归协调者所有，按序编号并返回 `Receipt`。
2. **认领准备**：主 Loop 在安全边界向协调者申请输入；协调者给出一组 Steer 并签发 `claimID`，状态记为「已认领未提交」。此刻**不写入历史**。
3. **确认或释放**：
   - 请求准备完成、发送前复核通过时，Loop 随请求把该组消息正式提交到会话历史（追加用户消息条目，更新叶），并向协调者确认 `claimID` → `OutcomeDelivered`。
   - 构建期间配置/叶代次失效需重建快照时，**沿用同一 `claimID`** 重新准备，不重新出队、不重复生成用户消息条目（首次确认前历史里还没有它）。
   - 若请求前被取消、Hook 否决且不重试、或 `Abort(Withdraw)` 到达：尚未写入历史的认领组被释放，`Interrupt` 归入暂存，`Withdraw` 归入 `Restored`，`LookupInput` 返回 `OutcomeWithdrawn`。已写入历史的组不再退回。

**幂等与 ID 规则**：`PromptID` 在会话实例内幂等；同 ID 同路由同文本返回原回执，同 ID 不同内容返回 `Conflict`（命令执行期间重复提交同 ID 返回原回执，不重复执行）。界面或用户对暂存项点「重新提交」时**必须生成新的 `PromptID`**（不复用已终结为 `Withdrawn` 的旧 ID），可附原 ID 供界面追溯但不参与幂等键；带 `OriginPromptID` 的 `Submit` 被接纳时**原子移除**对应暂存项。`Inbox.CancelInput` / `RemoveStaged` 只接受未认领或暂存项，已认领未提交项返回 `Busy`。

### 3.4 一条完整执行路径

```mermaid
sequenceDiagram
    participant H as CLI / GUI
    participant C as 会话协调者 (coding)
    participant L as 主 Loop (agent)
    participant P as Provider (model)
    participant T as 工具批次 (tools)

    H->>C: Submit(Prompt, p1)
    C-->>H: Receipt{Accepted, Run=r1}
    C->>L: 启动 r1（携带已确认消息引用）
    L->>C: PrepareClaim(r1)（申请 Steer / 快照许可）
    C-->>L: 认领票据 claim(p2?) + 会话/路径快照
    L->>P: Generate(Request{History, Tools, Thinking, MaxAttempts})
    P-->>L: Delta 增量 → Final(含工具调用 c1, c2)
    L->>C: 追加助手消息条目（推进叶）
    C-->>H: Event(tool) 建槽 c1, c2
    H->>C: Submit(Steer, s1)
    C-->>H: Receipt{Queued}
    par 工具按依赖与并发执行
        L->>T: 审批通过槽并发执行
        T-->>C: 各槽完成即追加 toolResult 证据条目 + 发工具事件
    end
    L->>C: BoundaryYield / 申请边界输入（合并 s1 认领）
    C-->>L: claim(s1)
    L->>L: 上下文投影加入 c1, c2 结果（按 ordinal）+ s1 用户消息
    L->>C: 确认提交 s1 到历史（一次且仅一次）
    C-->>H: Event(input) s1 Delivered
    L->>P: 下一 Turn Generate
    P-->>L: Final(无工具调用)
    L-->>C: Loop 让出原因
    C->>C: 串行检查：无后续 Steer / 无待等后台作业
    C-->>H: Run 终态事件（RunResult=completed）→ settled
```

### 3.5 会话协调者与主 Loop 的汇合规则

两个执行者通过消息和端口交接，**不允许互相持有对方锁或同步调用对方内部方法**：

1. 协调者（goroutine C）独占会话运行状态、Steer 队列与认领票据、暂存表、历史内存树索引、`Revision` 与事件 `Seq`（以及 `pendingNav` 与在途元数据任务序号）。C 的每个信箱处理步骤只做纯内存操作与非阻塞投递（日志写队列满时按 §6.2 规则暂停派发新的副作用工作；`state.json` 元数据写 `SaveMeta` 同样经存储执行器单飞异步执行、回执经优先控制槽回 C，C 本身绝不阻塞等待磁盘或 `SaveMeta` 回执）。
2. 主 Loop（goroutine L）通过请求消息向 C 申请输入认领、提交历史条目和报告让出；L 的每个请求携带容量为 1 的缓冲 reply channel，并同时 `select` 自己的 `ctx.Done()`。C 回复只写该容量 1 channel（永不阻塞）；L 若因取消提前离开，通过信箱发 `ReleaseClaim(claimID)` 由 C 幂等回收未提交认领。
3. C 永不执行用户扩展 Hook、模型请求、工具函数或磁盘 I/O。`BeforeRequest`、`AfterTool`、`OnEvent`（异步派发除外）以及请求快照构建都在 L 或工作 goroutine 上执行。
4. 取消分两层：底层 `context.CancelFunc`（可安全由控制 goroutine 直接调用，立即中断 HTTP 流和子进程读取）负责快速止血；C 随后在自己的串行信箱里完成 Run 状态收口与终态发布。`Abort`、`Respond` 与元数据写回执 `metaSaved` 走优先控制通道/高优先级信箱槽，不被普通输入队列塞满阻塞。
5. **Loop 生命周期**：L 在一次 Run 内常驻；Run 终结、或让出进入 `waiting` 时 L 退出并向 C 报告 `LoopExit{reason, turn}`。唤醒续跑或新 Run 由 C 重新启动 L goroutine，并把 `RunID`、Turn 起点与已确认消息引用作为启动参数传入；L 不跨 Run 保留内存态，跨 Run 的 Turn 计数与被等待的后台作业集合由 C 持有。

## 4. 会话树、存储与恢复

### 4.1 会话树语义

`internal/history` 维护 `header`、按物理顺序的 `entries`、`byID` 索引、子节点列表和当前 `leafID`。普通追加条目携带 `{type:"entry", id, parentId, advance, kind, ts, payload}`（字段名与 `go-kernel.md` §7.2 线格式一致，`kind` ∈ `message / compaction / meta_change / note / exec_start`，其中 `meta_change` 固定为 `advance=false` 旁路展示记录——不推进叶、不进叶回溯链、不进模型投影、不作模型/审批状态恢复来源；下文叙述中的 `parentID` 即线格式 `parentId`）：`advance=true` 推进当前叶；旁路记录（如迟到用量统计、旧分支后台结果备注）用 `advance=false` 追加在文件末尾，其 `parentId` 指向**当时的叶**（旧分支作业结果指向 `originLeaf`），因此是当时叶的子节点、只与该叶之后的后继条目互为兄弟，永不进入叶回溯链，也**不改变当前叶**。所有 `advance=true` 条目（含 `toolResult`）的 `parentID` 一律接**当前叶**，不接上一物理条目；物理顺序只反映真实完成与写入顺序，拓扑只由 `parentID` 决定，绝不按时间戳排序。

| 操作 | 切点规则（`Cut{Revision, Entry}`，`Revision` 为当前逻辑条目修订号，不匹配报 `Stale`） | 返回与效果 |
|---|---|---|
| `Navigate(ctx, Cut)` | 目标为**用户消息**：叶切到该用户消息的 `parentID`（首条用户消息则切到空根 `""`），该用户消息转为草稿；目标为其他消息：叶直接切到该条目，`Draft` 为空 | **不新建会话句柄**。C 登记 `pendingNav` 后异步下发 `SaveMeta`（C 不阻塞等盘），`state.json` 落盘确认后在 C 串行点提交内存叶：递增 `pathEpoch`、更新 `Snapshot.Leaf` 并发观察事件（新 `Seq`）；纯切叶不追加日志条目，**逻辑 `Revision` 与 `Written / Synced` 不变**，返回 `(Draft, error)`。落盘失败内存叶不变、返回错误。不改会话已生效的模型、Thinking 或审批模式（选择持久化在 `Meta`，不随切叶回滚）；不产生模型摘要调用；旧分支完整保留在日志中 |
| `Branch(ctx, Cut)` | `Cut.Entry` **必须是用户消息**（非用户消息报参数错误），否则同 Navigate 规则定位到该用户消息之前 | **新建独立 `Session`**：新 `SessionID`、新文件，复制根到切点的祖先链与必要元数据，并复制源会话当前已生效的模型、Thinking 与审批模式到新会话 `Meta`（不复制执行句柄、未投递队列或挂起审批请求），返回 `(新 Session, 草稿, nil)`。源会话与源句柄保持不变 |
| `Fork(ctx, *Cut)` | `nil` 复制**整棵树**（含所有兄弟分支、标签、选叶状态）；非空复制根至 `Cut.Entry` 的当前分支路径（包含目标条目），切点处必须工具组闭合（未闭合报 `Conflict` 并指出未闭合调用） | 新 `SessionID`、新句柄；复制的条目保留原 `EntryID`（`EntryID` 只在会话内唯一）以便追溯，`history.jsonl` 记录来源会话 ID。新会话同时复制源会话当前已生效的模型、Thinking 与审批模式到其 `Meta`；返回的新会话归调用者管理，源句柄不变 |

`Cut.Block`（块级截断）在精简核心移除：`Snapshot.Leaf`、`state.json` 与切点均以完整 `EntryID` 表示，保证选叶可无损恢复。界面若要在长助手回答中途开分支，用户选择该回答之前的用户消息或整条助手消息。

**活动状态保护**：会话有活动 Run（含 `running / waiting`）、处于 `stopping`、或存在「已认领未提交」输入时，`Navigate`、`Branch` 与 `Fork` 一律返回 `Busy`（调用方先 `Abort` 并等 `WaitForSettled` 再操作），避免复制半截工具批次；`Branch` / `Fork` 在 C 的串行点取一致性只读快照复制，`Cut.Revision` 保证切点未失效。界面切换标签页只切换观察对象，绝不触发 `Navigate` 或 `Abort`。

**`pendingNav` 在途并发与超时规则（G32）**：`Navigate` 要求 `State==idle` 且调用方等待回执（`ctx` 只控制调用方自身等待，不阻塞 C）。自 `pendingNav` 登记到 `SaveMeta` 回执回 C 期间：①再次 `Navigate`、`Branch`、`Fork`、`Inbox.SaveDraft` 返回 `Busy`（界面禁用重复树操作入口，`SaveDraft` 遇 `Busy` 保留本地草稿防抖重试）；②启动新 Run 的 `Submit`（`Prompt`、空闲 `Steer`、`Continue=true`）以回执 `Rejected`、`Reason="nav_in_progress"` 拒绝；③`Abort`、`Respond`、查询、`Observer` 及 `Inbox.CancelInput` / `RemoveStaged` 正常处理（后两者的 `state.json` 写排在单飞队列后续位置串行执行）。④存储执行器对同一 `SessionID` 的 `SaveMeta` 单飞串行执行，完成回执 `metaSaved` 走 C 优先控制槽；调用方 `ctx` 超时离开后，已派发的 `SaveMeta` 仍由存储执行器以有界超时执行到底，C 收到回执仍在串行点提交或回滚内存叶并向容量 1 的 `reply` 非阻塞写结果（无人读也不阻塞），保证内存选叶与已落盘 `state.json` 一致。⑤`Close` 清理时把关闭终态 `state.json` 排在单飞元数据队列末尾写入，确保不会被迟到的在途 `SaveMeta` 覆盖。

**后台结果归属与条目类型**：后台 Shell 作业启动时记录 `originLeaf` 与 `originPath`（当时的祖先路径）。作业结果**不写成 `toolResult`**（该槽在命令转后台时已终结并写过配对结果），而是写成 `kind="note"` 且 `payload.modelVisible=true`、`source="job_result"` 的作业结果条目（`{jobId, completionSeq, exitCode, status, text, artifacts}`）。归属规则：①当前叶仍是 `originLeaf` 的后代且 Run 处于 `running` 或 `waiting`（不含 `stopping`） → 作为 `advance=true` 条目追加在当前叶（`parentID`＝当前叶），交付一次：Run 处于 `waiting` 等待该作业时唤醒续跑；Run 正在运行（模型尚未让出）时在下一安全边界随请求进入下一 Turn，不额外唤醒、不打断当前流；两者投影均编码为 `user` 角色的 `[后台作业 <JobID> 完成 · 退出码 N] …` 文本消息；②当前叶仍在原分支但 Run 已 `idle` 或已停止 → `advance=false` 旁路挂在当前叶，只发 `jobs` 事件与通知，不启动模型；③用户已 `Navigate` 离开原分支 → `advance=false` 旁路挂在 `originLeaf`，只发 `jobs` 事件与 UI 通知，**绝不唤醒当前新分支的模型请求**。作业状态每次变化与终态各发一次 `jobs` 事件（终态按 `JobID + completionSeq` 去重只发一次），重连靠 `Snapshot.Jobs` 补齐作业表。

### 4.2 存储布局与三个存储端口

默认文件布局在 `~/.gax/sessions/<session-id>/`（扁平目录，`SessionID` 全局唯一；不把用户路径拼成目录，导入或指定的 `SessionID` 校验字符集防路径穿越；工作区信息记在 `state.json` 的 `cwd` 字段，因此项目目录改名或移动不会让会话失联）：

- `history.jsonl`：版本化 JSONL 树日志，UTF-8，每行一个完整 JSON 对象并以 LF 结尾。
- `state.json`：会话选叶状态（`position`＝发布选叶时的日志 `Position{Generation, Offset}`、`leafID`＝内核 `Meta.Leaf` 的落盘字段名）、`metaRevision`（＝内核 `Meta.MetaCASRevision`，元数据记录自身的 CAS 修订号，区别于逻辑条目 `Revision`）、归档标记、草稿与暂存列表修订、会话持久化选择（`modelProvider`/`modelId`＝内核 `Meta.ModelProvider/ModelID`、`thinkingLevel`/`thinkingBudgetTokens`＝`ThinkingLevel/ThinkingBudgetTokens`、`approvalMode`＝`Meta.ApprovalMode`），以及侧栏与归档页所需的 `cwd`、`title`、`entryCount`、`createdAt`。原子写入（临时文件 + fsync + rename + 目录 fsync）；选叶/草稿/暂存与模型/审批变更共用单飞 `SaveMeta` 队列按 `MetaCASRevision` CAS 写入。
- `history.lease`：固定命名的独立租约锁文件（实现常量统一为 `history.lease`，不使用 `.lease` 别名），仅承载本机 OS 文件锁、不写入会话内容；文件本身不随 `history.jsonl` 的 `Replace` rename 而改变 inode。
- `blobs/<sha256>`：不可变大对象（图片、大段工具溢出输出等），先写私有临时文件、校验长度与 SHA-256 后原子发布；日志只引用已发布对象。Blob 按会话目录隔离，`Branch` / `Fork` 复制新会话时一并复制（或硬链）本会话引用的对象，新会话目录自包含。
- `index/`（可选、纯派生）：会话列表最近排序缓存。可直接扫描各会话 `state.json` 与 `history.jsonl` 头重建；**精简核心不引入 SQLite 作为会话打开、选叶或归档的前置**。

三个公开存储端口（均在 `sdk/journal`）分工独立：

| 端口 | 职责 | 约束 |
|---|---|---|
| `Store` | `Create / Open(只读) / Acquire(独占写)` 返回 `Reader / Writer`；`Append(pos, bytes)`、`Replace(pos, r)`、`Sync(pos)`、`Delete`（删除会话目录） | 全部方法以 `SessionID` 寻址（扁平布局下无需工作区维度）；单会话单写者：租约绑定稳定锁对象（本机文件锁加在固定 `history.lease` 文件而非会被 rename 的 `history.jsonl` inode 上），每次写入比对预期 `(Generation, Offset)`；`Replace` 必须生成新 `Generation`；`Append` 返回已发布位置不隐含 `fsync`，`Sync` 才推进持久化水位 |
| `MetaStore` | 读写 `state.json` 对应的选叶、归档、草稿、暂存项与 `cwd / title / entryCount / createdAt`（按 `MetaCASRevision` 与各自修订号条件更新）；`ListMeta(filter)` 按工作区与归档状态筛选；`DeleteMeta` | 叶选择与草稿只在对应日志位置已 `Sync` 后发布；`position.Generation` 必须匹配当前日志代次，否则拒绝保存陈旧选叶；元数据损坏时报具体不可用项，不用最后一条物理消息猜测用户意图；`SaveMeta` 由存储执行器按会话单飞串行执行并携带 `expectedMetaCASRevision` CAS，完成回执交 C 优先控制槽，C 不阻塞等盘 |
| `BlobStore` | `Put(ctx, sessionID, mediaType, r)`（发布不可变对象返回 `message.Blob`）、`OpenBlob(ctx, sessionID, b)`（按会话目录隔离读取，可见性由上层校验） | 先发布对象再写引用它的日志行；对象不跨会话共享，删除会话即删除其 `blobs/`，无需引用计数回收 |

`sdk.Options` 显式接收这三个端口（见 `go-kernel.md` §1.1）：使用默认磁盘存储时三者指向同一 `DataDir`；显式注入自定义 `Store` 而未同时注入 `MetaStore` / `BlobStore` 时，`Open` 返回 `Unsupported`，**绝不靠类型断言猜测内存实现或偷偷写用户默认目录**。测试通过 `journal.NewMemory()` 显式取得同源三接口。

**水位与保存状态**：`Snapshot` 区分 `Seq`（观察事件序号，含纯切叶等不发日志条目的状态事件）、`Revision`（逻辑条目修订号）与 `Written`、`Synced`（按逻辑修订号计算的已追加与已 fsync 水位，满足 `Synced ≤ Written ≤ Revision`）。逻辑 `Revision` 只对**进入日志写队列的条目**（含 `advance=false` 旁路条目）由 C 按序连续分配（含旁路是为了让 W 的确认区间无空洞，保证已确认水位能推进到与 `Revision` 齐平），不作为字段写进 JSONL；纯 `Navigate` 切叶不占逻辑 `Revision`，只递增 `pathEpoch` 与 `Seq`。字节偏移只存在于 `journal.Position` 内部账本，与逻辑修订号分表映射；`Meta.MetaCASRevision`（`state.json` 的 `metaRevision`）只保护元数据自身 CAS，与逻辑 `Revision` 无关。重开时以已验证完整前缀的非 Header 条目数恢复初始 `Revision`（已验证前缀视为已持久化，`Written = Synced = Revision` 初值；修复新增合成条目紧接编号并在本次 `Sync` 后推进水位）。写失败时保留内存尾部、发 `history` 保存失败事件并标「未保存」，禁止把未落盘状态显示为已保存或静默丢弃重写。`state.json` 的 `leafID` 是选叶的权威记录，`position` 只用于界定「发布选叶时已验证的前缀」与崩溃一致性，**不用于推导叶**。

**会话模型与审批持久化恢复（G31）**：可写打开读取 `Meta` 后按固定优先级恢复会话选择——模型：`OpenOptions.Model`（非空，按首个 `/` 拆 `providerID/modelID`）> `Meta` 中非空的 `ModelProvider/ModelID` > `Catalog` 全局默认模型（仍为空则无默认，待用户选择）；审批模式：项目分层配置只收紧上限优先（严格度 `yolo` < `write` < `always-ask`，若 `Meta` 存的会话值比当前项目配置宽松则取配置更严值并回填），否则取 `Meta.ApprovalMode`，为空时取分层配置解析值。恢复出的模型若已停用、被移除、协议未注册或模型不在目录中，**不阻塞打开历史**，`Snapshot` 保留该选择供界面显示不可用，下一次启动模型请求前明确报错提示改选，绝不静默换到默认模型。`SetModel/SetThinking/SetApprovalMode` 在对应 `SaveMeta` 落盘成功回执提交后才生效（详见 §3.1 `Config` 行）。只读打开使用相同解析结果但不写回 `state.json`。

### 4.3 工具结果：完成即落盘证据，模型按声明序投影

精简核心废除「连续前缀就绪才写入历史」对持久化的阻塞，改为把**证据持久化顺序**与**模型阅读顺序**彻底解耦：

1. **建槽**：模型返回一条含 `N` 个 `Call` 的助手消息时，先落盘这条助手消息（分配 `batchID`），并为每个调用按声明位置建立 `ordinal = 0..N-1` 的槽记录。未在声明前落盘的工具绝不开始执行。
2. **执行与落盘**：每个槽终结（成功 `ok`、失败 `error`、拒绝 `denied`、取消 `canceled`、跳过 `skipped`、执行效果未知 `unknown`）时，**立即**向 `history.jsonl` 追加一条 `toolResult` 条目，携带 `{batchId, toolCallId, ordinal, status, content}`，`parentID` 接**当前叶**。
   - 同一批次的 `toolResult` 物理顺序＝真实完成顺序，**不保证相邻**：批次中途可能插入 `meta_change`、`note`、`exec_start` 或旁路记录，投影不得依赖物理相邻（见第 3 条）。
   - 这样 `B` 先完成就先落盘，A 卡住不会阻挡 B 的证据持久化；进程此刻崩溃，重开也能读到 B 的真实结果，不会把 B 误标为未知副作用。
3. **模型投影重排**：构造模型上下文时，投影层**先剔除不进模型的条目**（`meta_change`、`exec_start`、`modelVisible` 缺省或为 false 的 `note`、`advance=false` 旁路；`note(modelVisible=true, source=job_result)` 作业结果按 §4.1 保留并编码为 `user` 文本），再把路径上每个助手消息的 `toolResult` **按 `batchId` 归组**、组内按 `ordinal` 升序排列，紧跟该助手消息之后。模型看到的永远是声明顺序，而磁盘记录的是真实完成顺序。
4. **未配对补齐（区分运行期收口与崩溃重开）**：运行期取消、`StopLength` 截断或批次跳过由调度器补齐**真实终态结果**（已确认未执行的 `canceled` / `skipped` 等）并落盘；重开修复时，当前叶路径上缺少**已持久化 `toolResult` 条目**的 `Call`（只可能来自崩溃、截断尾行或此前未落盘写入）按 §4.4 统一补写 `status=unknown`、`synthetic=true` 的合成结果，**不合成 `canceled` 或 `denied`**（副作用是否发生无法从崩溃现场证明，与 `DESIGN.md`「已取消只用于已确认的取消结果」一致）。已持久化的 `toolResult`——无论运行期真实结果还是上次修复写入的 `synthetic:true` 条目——一律保留并计入配对，第二次打开不重复补写。切点操作本身（`Fork` 定点要求闭合、`Navigate` 要求空闲）不触发写补；只读打开的未闭合展示用内存虚拟 `unknown`，不写回文件。投影绝不允许带悬空 `Call` 发送给模型。

### 4.4 重开校验与中断修复

打开会话分**只读预览**（`Open` 只读句柄或 `ReadOnly`）与**可写打开**（`Acquire` 租约后执行）：

1. 校验 `header` 的 `format="gax"` 与 `version`（高于当前支持版本拒绝写入，可读已知字段则只读展示）；逐行读取（支持长行分段缓冲，不用默认 64KB Scanner 限制）；建立 `ID → parentID/类型` 索引，拒绝或隔离重复 ID、断链、环。遇到物理截断尾行或损坏行：保留原始文件不动，只读展示到最后一条完整且可验证的条目，明确报告「首个损坏位置」，绝不就地截断或当空会话打开。
2. 检查引用对象：必需 `Blob` 缺失时在对应条目显示缺失错误，模型投影中该项用明确错误占位而不伪造原文。
3. **选叶恢复**：`state.json` 的 `leafID` 是选叶的权威记录。若 `position.Generation` 与当前文件一致、`position.Offset` 恰好落在某完整行末尾、且 `leafID` 在该位置之前的已验证前缀内（`leafID==""` 表示空根，位置取 Header 行尾），则以 `leafID` 为临时叶，再应用 `position.Offset` 之后所有 `advance=true` 的条目得到叶；否则回退到按最后有效 `advance=true` 主链推导叶并提示「上次选叶记录已失效」。**不得**用「`position.Offset` 对应的条目」当临时叶——那会把叶推到文件尾部主链。选叶纯切换（只切叶没发新消息）因此能可靠跨重启保存。
4. **中断尾部修复（仅可写打开且确认取得独占写租约后执行一次）**：只检查当前叶路径上最后一个 `compaction` 覆盖点之后的尾部——对存在未配对 `Call` 的助手批次（按 `batchId` 归组，**排除已存在持久化 `toolResult` 条目（含 `synthetic:true`）的 `CallID`**），按声明 `ordinal` 顺序为缺失项追加 `toolResult`：**一律 `status=unknown`、`synthetic=true`**，文本统一为「会话中断，工具是否已执行及副作用未知，请先检查现场（副作用未知，勿盲目重做）」。运行期已持久化的真实结果（含已持久化的 `denied / canceled`）原样保留不覆盖；崩溃恢复不凭内存审批痕迹或 `exec_start` 旁路推断「未执行」（审批决策不持久化，`exec_start` 为 `advance=false` 旁路、不在叶回溯链上，仅作可选诊断记录）。精简核心**不额外伪造助手发言**，只补上述合成工具结果，**不需要额外的 `state.json` 中断标记字段**（`Meta` 无此字段，中断事实由 `synthetic` `unknown` 结果表达）。若文件尾部存在截断脏行，先把原文件复制为 `history.corrupt-<ts>.jsonl` 留证，再在同租约下截断到最后一个已验证完整 LF 偏移；随后用 `Replace` 整体原子替换（已知完整前缀 + 合成条目，新 `Generation`）+ `Sync`，并更新 `state.json`（新 `position` 与 `leafID`，`metaRevision` 按 CAS 推进）。由于合成结果本身即持久化 `toolResult` 且与选叶更新在同一轮修复落盘，第二次打开不会再次补写。只读打开不动原文件。

工具副作用不在日志事务内：日志只能证明「记录到的执行开始/结果」，**从不自动重放未完成的工具，也不因目标文件存在就推断写入成功**。`unknown` 状态在工具卡显示「执行结果待核实」，用户可在卡内记录核实说明，但不锁住会话。

## 5. 模型、上下文与恢复

### 5.1 Provider 流与认证端口

`model.Provider` 是进程内流端口（`Generate(ctx, Request, onDelta) (Final, error)`）：

- 一次 `Generate` 只有一个终结结果（`Final` 或 `error`），返回后绝不再调用 `onDelta`；`onDelta` 单生产者按序调用，`onDelta` 返回错误必须立即取消读取并退出。传入 ctx 取消必须能解除阻塞的网络读写。
- `Request` 携带 `Model`、`Thinking`（`Level` + `BudgetTokens`，`SetThinking` 的结果由此进模型，不靠 Provider 实例上的会话可变状态；档位不被适配器支持时映射到最近支持档并在 `Final.Notes` 说明实际档位）、`MaxAttempts`（**本次 `Generate` 内允许发起的最大网络出网次数硬上限**，配合 `Attempt` 初始序号与 `Deadline`；适配器内部若做协议降级或重试，每次出网前必须自检不超过 `MaxAttempts`）、`System`、`History`（已转换/过滤私有块的消息列表）、`Tools`、`ToolChoice`。重试与退避由 `internal/ai` 独占：内置适配器不做自动重试（`ai` 以 `MaxAttempts=1` 调用并自增 `Attempt`）；自定义 Provider 若内部重试，必须遵守 `MaxAttempts` 并在 `Final.Attempts / Error.Attempts` 如实报告出网次数。
- 内置适配器在构造时绑定 `AuthResolver` 与受限 HTTP Client（连接池按 Runtime 共享，认证头按请求解析）。`AuthResolver` 默认实现读取环境变量与 `models.yml` 中指定的变量名；未来 OAuth、Keychain/系统凭据库通过实现 `AuthResolver` 接入，无需改 Loop。凭据原文不出现在 `Request`、事件、日志、错误或 `state.json` 中（错误信息输出前做已知密钥串脱敏兜底）。
- 流增量与最终 `Final.Assistant` 来自同一次调用，最终消息完整替换预览。推理签名、服务端续接字段等封装为 `message.Opaque`（绑定 `Scope{Provider, Protocol, Model, Endpoint, Account}`；`Account` 只允许 `env:<VAR>` 名或用户显式标签 `acct:<label>`，**禁止**任何由密钥派生的值含 hash 前缀），规则如下：
  - **本地 `history.jsonl`：必须持久化**（含 `scope` 与 base64 编码 `data`），保证关闭重开后同模型续接签名不丢；
  - **跨模型转发：必须重编码或剥离**，绝不把模型 A 的 `Opaque` 原样塞给模型 B；切模型时适配器重新编码完整消息与工具结果，必要语义无法表达时在发送前报 `unsupported`，不静默降级丢内容；
  - **诊断日志、指标、普通事件流与默认导出**：不输出 `Opaque` 原文（事件里流式预览只发文本/推理摘要或通用文本增量，私有签名只在历史记录器内部传递并持久化；默认导出目录若包含 `history.jsonl` 须明确说明含私有续接块，跨工具交换格式另议）。
- 保留 Provider Prompt Cache 友好的稳定前缀（系统提示块顺序稳定、工具 Schema 顺序稳定、历史只追加不改写）；缓存命中与用量以服务端返回为准，本地不建复杂的跨会话缓存租约管理器。

### 5.2 上下文估算与最小压缩

- **估算与展示**：每次请求准备时按当前模型窗口、输出预留与最近一次服务端 `Usage`（或本地 tokenizer/字符启发式，标明估算）计算下一次输入占用百分比；`Snapshot.Context` 给出最近一次请求的输入/输出 token 与窗口占用，`Snapshot.Usage` 给出按 Attempt 去重累计的会话用量，`Snapshot` 与上下文浮层只展示当前会话所选模型的占用。无法估算时显示「—」。
- **触发**：①用户手动调用 `History().Compact` 或界面「压缩上下文」；②估算输入超过模型窗口软阈值（默认 85%）且即将继续下一轮；③模型返回 `ErrorContextOverflow`。
- **切点与生成**：选择完整交互边界（不拆开助手 `Call` 与其 `toolResult` 组、不切开认领未提交的输入），保留最近若干轮完整消息，把较早的有效路径消息交给摘要请求（复用当前模型或显式配置的摘要模型，摘要请求同样受预算与取消约束）。支持读取条目标注的已读文件摘要增强提示，但**不要求从自然语言抽取确定性语义账本**。
- **提交规则**：摘要完成后向 C 提交时复核 `pathEpoch` 与预期叶/Revision，把压缩记录作为**新 `compaction` 条目**追加到日志（含 `coversUpTo EntryID`＝被摘要覆盖的最后一条路径条目、摘要消息、模型与 token 用量），**不删除任何旧 JSONL 记录**。投影规则见 `go-kernel.md` §7.2：摘要块插在 `coversUpTo` 之后，其后保留完整链；不使用 `keepFrom` 之类第二个切点字段。提交前验证压缩后模型投影确实比原投影短；无收益则不写空压缩，报具体原因。
- **中途压缩与并发**：手动与自动压缩统一走 **Turn 安全边界**——运行中调用 `History().Compact` 只向协调者登记一次挂起压缩请求，在当前 Turn 工具批次收口后、下一次模型请求前执行摘要与提交；Run 不中断、Steer 队列与已认领输入不动，`CompactReceipt` 在压缩提交或判定无收益后返回（调用方 ctx 只控制等待）。空闲时直接执行。摘要期间 `Abort` 取消摘要，不写空压缩、不重启已停止任务。溢出走压缩后仍超限则明确报错，不做无限压缩循环（同一 Run 自动压缩重试最多 1 次无进展即停）。

### 5.3 有限恢复与错误分类

一个逻辑请求（一个 Turn 的模型调用）共享总尝试预算：默认 3 次出网、总窗口不超过 120 秒（可由配置收紧；单次请求 Deadline 与预算同时生效）。`internal/ai` 持有预算账本并**独占重试与退避**：每次调用以 `Request.MaxAttempts=1` 发给适配器并自增 `Attempt`，用 `Final.Attempts / Error.Attempts` 核对实际消耗，下层不得重置次数；每次真实出网对应一个独立 Attempt 记录与一份 `Usage`（用量按 Attempt 去重累计，未知为 `nil` 不记 0）。自定义 Provider 内部重试时必须遵守 `Request.MaxAttempts` 并如实报告 `Attempts`。

| 情况 | 决策 |
|---|---|
| 连接瞬断、`ErrorRateLimited`、529/overloaded 等可重试错误，且未产生不可安全重放的可见内容/工具调用 | 按指数退避（尊重 `Retry-After` 与上限）重试，每次退避可被用户 `Abort` 立即打断；每次真实出网产生独立 Attempt 记录，用量按 Attempt 去重累计，未知用量为 `nil` 不记 0 |
| 流中途断开但已产生可见正文或工具调用，无法证明服务端未执行副作用 | 不盲目从头重放；标记部分输出与错误原因，Run 以 `failed` 结束并保留「继续请求」入口（用户显式触发 `Submit(Continue=true)`，不重做已落盘的工具）；含未配对 `Call` 的半截助手消息**不落盘**，只作内存预览并标「未完成」 |
| `StopLength`（输出截断） | 参数已完整解析的 `Call` 正常建槽执行；参数未完整解析的 `Call` 不建槽、不执行，整批未执行项补 `ResultCanceled`（原因 `output_truncated`）。本 Turn 无工具调用时 Run 以 `failed`（原因 `output_truncated`）结束并保留「继续请求」入口，不自动重放 |
| 适配器返回 `Error.Replayable=false` | 一律不重试，即使类别落在可重试表内（适配器判定优先于类别表） |
| `ErrorContextOverflow` | 不走网络退避，直接转 §5.2 压缩流程一次 |
| 配额、认证失败、模型不可用（`ErrorAuth / ErrorQuota / ErrorModelUnavailable`） | 不做凭据轮换或自动切到未授权的其他模型；向用户报告具体模型与原因，保留草稿和「打开模型设置 / 切换模型后继续请求」。用户切换模型只改本会话选择，不改全局默认 |
| 用户 `Abort`、会话 `Close`、权限拒绝 | 立即停止恢复流程；权限拒绝是该工具的结果（`ResultDenied`），模型可在下一 Turn 自行调整方案，不算传输失败 |

### 5.4 请求快照构建

请求快照由 Loop 在工作 goroutine 上组装：①向 C 读取一致性视图（当前路径投影、已认领未提交 Steer、模型与 Thinking 选择、审批模式、工具注册版本 `ConfigRevision`）；②组装 `Request`（系统提示 = 固定基础指令块 → 项目说明（如 `AGENTS.md`，截断并标来源）→ Skill 索引（名称+简述+URI）→ `BeforeRequest` 扩展片段 → 会话尾部指令；工具 Schema 按会话 `AllowedTools` 与注册表筛选固定版本；历史投影过滤私有/非模型条目并重排工具结果）；③**发送前向 C 复核**：若 `pathEpoch`、工具/配置相关代次已失效或权限收紧撤销了本次将调用的前提，丢弃构建结果（或剥离已撤权工具定义重建），沿用同一 `claimID` 重新准备；模型选择若仅在下一次请求生效，以 C 在复核时给出的当前会话模型为准重新编码。快照构建期间 C 不持锁等待 L。

## 6. 工具、审批与双终端

### 6.1 进程内工具注册与选择

工具集合分三层（不再有 Command/Eval/On-demand 多形态呈现矩阵）：

1. **Registry（注册表）**：`Runtime` 构建时由内置工具与 `Options.Tools`（进程内第三方 `tool.Registration`）合并。同名冲突报错并列出 `Source`，禁止后注册的项目工具静默覆盖内置或已注册工具。注册后运行期只读。
2. **Selection（会话选择）**：按 `OpenOptions.AllowedTools`（`nil` = 默认全集，显式空切片 = 禁用全部模型工具）、配置禁用列表、工具 `Availability`（平台/宿主能力检查）计算当前会话可用集。
3. **Schema 投影**：把选中工具的 `Name / Description / Schema` 固定映射为 Provider 顶层工具定义；请求发送时按快照版本固化。工具执行前再次核对 `Registration` 身份与当前授权版本，旧版本工具不因同名重载而替换（运行期不支持热替换）。

每个 `Registration` 声明 `Effect`（`read / write / exec`，未知外部注册工具默认 `exec`）、`Schema`（JSON Schema 文本）、可选 `Resources(call)`（返回规范化资源键，如 `{Kind:"path", Key:"<abs path>"}`）与 `New(sessionID)` 工厂（按会话实例化工具，避免跨会话状态串用），以及可选 `Approval{NeedsConfirm}`（工具自带强制询问：审批模式不能放宽，仍受硬拒绝约束）、`Availability`（平台 / 宿主能力声明，不满足则不进本会话 Selection）与 `Concurrency{Limit}`（工具粒度并发上限：0 用会话 / Runtime 默认，1 串行）。

执行路径：`完整 JSON 参数解析与 Schema 校验` → `BeforeTool 前置策略（硬拒绝路径/命令规则）` → `审批裁决（§6.2）` → `资源依赖就绪后进入有界执行器` → `Execute(ctx, inv, progress)` → `AfterTool Hook 改写模型可见摘要（不删原始证据）` → `落盘 toolResult（`content`＝模型最终可见文本，原始完整输出存 `rawBlob` / `artifacts` 引用）+ 发工具事件`。落盘发生在 `AfterTool` 之后，保证重开后模型看到的上下文与重启前一致。

- **参数与改参**：模型原始参数一经校验即冻结；精简核心不提供任意改参 Hook，避免审批后参数被换（`BeforeRequest` 只改提示不改工具参数）。因此审批通过的就是实际执行的参数。
- **结果契约**：业务失败返回 `message.Result{Status: ResultError}`；审批拒绝返回 `ResultDenied`；未执行被取消或依赖条件不满足跳过返回 `ResultSkipped` / `ResultCanceled`；已启动但无法确认结果返回 `ResultUnknown`。只有传输层/调度器内部失联用 Go `error`，执行器仍会为该槽补齐唯一终态结果，不留悬空 `Call`。大段输出写入 `BlobStore`（Artifact），模型收到头尾摘要 + Blob 引用（可通过 `read` 分页读取），原始字节不刷进事件广播。
- **取消不等于回滚**：取消通过 `Invocation` 的 `ctx` 传递，工具自行响应；已经写盘的文件或执行的命令不声称已回滚，卡片如实保留部分效果说明。

### 6.2 工具批次调度与审批

**批次三阶段**：

1. **建槽**：一次性为所有声明调用建槽（含未知名工具，直接标 `ResultError`「未知工具」不执行）；解析 `Resources`（解析失败或为空视为范围未知，按第 2 条的未知范围规则保守串行）。内置工具的资源规则默认可由系统预计算（`bash` 固定为 `{Kind:"shell", Key:<本会话 Agent Shell ID>}`），第三方工具未提供 `Resources` 时按 `Effect` 归入未知范围。
2. **执行**：默认冲突规则（只允许 `ordinal` 晚者等早者，天然无环）：①任一方资源范围**未知**时——未知 `write`/`exec` 与所有后序槽互斥，未知 `read` 与后序 `write`/`exec` 互斥、与其后序 `read` 可并发；②双方资源已知时——同一 `Kind+Key` 上任一方为 `write`/`exec` 即互斥（读-写、写-写、执行互斥），`read` 对 `read` 可并发；③无资源交集的独立项可并发（每会话默认并发上限 4、Runtime 默认 32，配置可降为 1 即完全串行；工具自带 `Concurrency.Limit` 在会话 / Runtime 信号量之外按工具粒度再限，1 即该工具串行）。第三方可用可选接口 `Depender`（`go-kernel.md` §4 中 `sdk/tool`）声明额外前序依赖，但只允许依赖 `Ordinal` 更早的槽，且不能消除内置强制规则。等待依赖、等待审批、等待子回调的槽**不占执行器并发名额**。审批与调度内部使用有向等待图 + 前序序号约束，禁止后项等前项的同时前项等后项。
3. **完成与投影**：槽终结立即发 `tool` 事件（UI 卡片按真实完成先后更新，不等慢兄弟），并由 C 串行追加 `toolResult` 证据条目（§4.3，`parentID` 接当前叶，不依赖物理相邻）。模型只在**整批所有槽都有终态结果且全部落盘到日志追加队列**后进入下一 Turn（向 Provider 发下一请求前确认这一批的日志 `Append` 已被写者接收并编号，崩溃恢复依据已确认水位；模型读取的顺序始终按 `batchId` 归组 + `ordinal` 重排）。取消时未开始槽补齐 `canceled`（已执行未确认取消的按真实结果或 `unknown` 记录）。

**审批裁决**（内置工具与所有 `Registration` 工具共用同一入口，Headless 与 GUI 一致）：

| 模式 | 无额外规则时行为 |
|---|---|
| `write`（**默认模式**，稿面「读写自动」） | `read` 与 `write` 自动允许（仍受硬拒绝规则约束）；`exec` 需用户确认 |
| `always-ask` | `read` 自动允许；所有 `write` 与 `exec` 需确认（含 MCP/未来外部工具，未声明 Effect 一律视为 `exec`） |
| `yolo` | 自动批准三类工具，但不覆盖显式硬拒绝规则（如凭证目录禁读、用户配置的拒绝清单） |

- 裁决顺序：硬拒绝规则（配置禁读/禁写路径、敏感凭据文件） → 工具参数级策略 → 会话/全局审批模式 → 工具自带 `Approval.NeedsConfirm`（声明即每次询问，`yolo` 也不能放宽） → 无交互应答能力时的失败关闭（`OpenOptions.Interactive=false` 时，需要确认的调用直接返回 `ResultDenied` 并说明「当前宿主无法询问，请在配置中允许或改用交互模式」，绝不自动放行）。
- 项目配置（`.gax/config.yml`）只能**收紧**审批（如把 `yolo` 降为 `write`），不能放宽用户全局硬拒绝。
- 审批请求绑定 `(实例, RunID, batchID, ordinal, CallID, 参数哈希)`，设置超时（默认 5 分钟，过期自动拒绝），`Respond` 一次性消费；取消、超时、运行停止后到达的应答全部丢弃。GUI 弹卡显示来源、工具名、最终参数摘要与影响；审批等待期间用户仍可查看会话、操作终端 rail 或按停止。
- 首次启用工程操作：桌面首次在某工作区触发非只读执行前弹 `pg-first-run-mode` 说明默认模式与影响；Headless 无交互终端时按非交互拒绝规则处理。审批模式与沙箱隔离是两件事，精简核心不提供系统沙箱承诺。

### 6.3 内置工具与 Edit 协议

内置模型工具固定为 6 个：`read`、`write`、`edit`、`glob`、`grep`、`bash`（参数契约精简明确，详细字段在工具实现 Schema 中固化）：

- `read`：支持行范围、图片附件读取（生成 `Attachment` 引用）、单行与总量截断；被截断进入 Blob 的部分标记「未完整读取」。返回内容携带文件内容版本（SHA-256 或 mtime+size 复合指纹）。
- `edit`：聚焦两种编辑表示并按模型/配置选择一种 Schema 投影：①`replace`（`path + oldText + newText`，默认要求精确唯一匹配或显式 `replaceAll`）；②`patch`（unified diff 文本应用）。读侧记录会话实际展示过的范围，编辑大块未读区域时提示先 `read` 复核（软约束，不伪造已读状态）；写前复核磁盘当前内容指纹，与读取时不一致则拒绝写入并返回最新相关片段（不覆盖外部或用户终端的改动）。写后返回真实 unified diff 与逐文件状态。部分多文件操作失败如实逐文件报告，不谎称全批回滚。精简核心不含 magic 辅助模型、不含 LSP 诊断矩阵（LSP 可未来作为独立工具注册）。
- `write`：创建新文件或显式覆盖；已存在文件覆盖前复核版本，返回 diff 摘要。
- `glob` / `grep`：只读遍历与内容搜索（尊重 `.gitignore` 与内置忽略目录），结果有上限与溢出 Blob 引用。
- `bash`：通过本会话 Agent 持久 Shell 执行，支持超时与转后台（见 §6.4）。

### 6.4 Agent 持久 Shell 与后台 Shell 作业

**Agent 持久 Shell**（`internal/shell`）：

- **进程模型与状态保留**：每个会话同一时刻只有一个前台持久 Agent bash（`bash --noprofile --norc`，固定非交互**管道**模式、不开 PTY，清 `PS1`/`PROMPT_COMMAND` 与历史 `set +o history`，以 `SysProcAttr.Setpgid` 建独立进程组），在同一 bash 主进程内用 `{ ...; }` 包裹 `eval` 执行命令（**不 fork 包裹子 shell**），从而跨调用保留 `cwd`、环境变量、Shell 函数与别名（绝不调用宿主进程的 `os.Chdir`）。每个前台持久 Shell 同一时刻**最多执行一条前台命令**，不为并发前台命令共享同一 bash 进程。交互式全屏程序（vim 等）由非交互参数拒绝或提示用户在用户终端 rail 手动运行；命令明确需要交互输入时不伪造假 TTY 应答。
- **控制帧协议与完成判据（G16）**：stdout、stderr 走两根独立管道由读取 goroutine 持续 drain（缓冲有界，溢出写 Blob）；退出码与 `pwd` 经 `ExtraFiles` 传入的**独立控制 FD（子进程内 fd 3）**回传，格式带每次启动随机生成的 128-bit `channelToken` 与 `cmdID`：`<token>:END:<cmdID>:<rc>:<base64(pwd)>\n`（命令包装在 `eval` 返回后先取 `rc=$?` 与 `pwd -P` 的 base64 编码，再单次 `printf` 把完整帧写入 fd 3）。**命令完成判定只认控制 FD 上匹配当前 `cmdID` 与 token 的 `END` 帧，绝不等待 stdout/stderr 管道 EOF**：帧到后再收 **25ms** 输出收敛窗口收割在途字节即视为本命令输出（窗口外残留的后台孙进程输出不阻塞返回）。随机 token 用于防止普通 `printf` 误撞帧，非对抗同 UID 恶意 Shell 的安全边界。命令在帧尾回报 `pwd -P`，C/工具据此更新「最后同步 `cwd`」。
- **前台超时与两种后台路径**：单次前台命令默认超时 120s（参数/配置可改），超时策略二选一：①`转后台`（**默认**）：不杀进程、不重新执行命令，把旧持久 bash 进程连同其管道、已产出输出缓冲、`originLeaf` 与该 `cmdID` **整体移交 `internal/jobs`** 作为一个 `JobID` 继续运行（旧 Shell 不再接收任何新前台命令、不再作为持久 Shell 复用），`jobs` 继续等旧控制 FD 上该 `END` 帧拿真实退出码并在完成后回收整个旧进程组；与此同时 `internal/shell` 立即以**最后同步 `cwd`** 为会话新起一个干净持久 bash 作为当前前台持久 Shell。工具槽立即以 `ResultOK` 终结并返回 `JobID` 与当前已产出输出摘要，结果文本**如实说明**「命令已转后台（JobID）；前台已在新持久 Shell 中继续，目录已恢复为 `<lastCWD>`，原 Shell 内的环境变量/函数/别名未迁移（需要时请重新 export）」。②`终止`（`terminate`）：杀当前持久 Shell 的整个进程组，槽按真实超时结果终结并说明目录/变量状态已丢失。
- **取消、Shell 失效与进程回收**：用户 `Abort` 终止前台 bash 与超时 `terminate` 同规则——杀整个进程组保证不留孤儿 `sleep`/子进程（已在内存或已写盘的副作用不回滚），工具槽补真实 `canceled` 终态；会话持久 Shell 随之标记退出失效。Shell 进程意外退出返回明确「Shell 进程已退出，之前的目录/变量状态已丢失」错误，**绝不自动把上一条未执行完的命令重发一遍**；下一次 `bash` 调用可显式重建新持久 Shell（初始 `cwd` 取最后同步 `cwd`、env 回到会话基线并在结果说明中提示状态已重置）。

**后台 Shell 作业（精简 `JobManager`）**：

- 只管理本会话前台超时转后台或被显式指定后台运行的 Shell 命令作业（没有子代理作业、评审作业或通用外部守护任务托管承诺）。「显式指定后台」（`bash` 工具显式后台参数）直接为命令创建独立一次性 bash 子进程交 `internal/jobs` 管理直到退出回收（初始 `cwd` 取持久 Shell 最后同步 `cwd`），不占用也不改变持久前台 Shell。`JobID` 在会话内稳定，记录 `originLeaf`、命令摘要、进程句柄、开始时间、状态（`running / completed / failed / canceled`）与有界输出缓冲（溢出写 Blob，支持 `ReadOutput(afterCursor)` 增量读取）。
- `bash` 命令超时转后台时，该工具槽**立即**以 `ResultOK` 终结（文本说明已转后台并给出 `JobID`），保证批次配对完整；后续作业完成不再写 `toolResult`。超时转后台移交出的旧 Shell 进程不再作为前台持久 Shell 复用，由 `internal/jobs` 读到该命令的 `END` 帧并收割输出后回收整个旧进程组；`JobID + completionSeq` 去重规则不变（完成只交付一次）。
- **去重结果交付**：每个作业终结只产生一次结果记录（键为 `JobID + completionSeq`），投递到所属会话协调者的作业信箱；结果条目类型与归属见 §4.1「后台结果归属与条目类型」（`note(modelVisible, source=job_result)`，**不写成 `toolResult`**）。会话已停止（`stopping` / 已终态）时只把结果写为 `advance=false` 旁路条目并发 UI 通知，不启动模型。作业状态每次变化与终态各发一次 `jobs` 事件（终态按去重键只发一次），宿主不必轮询后台命令。
- **唤醒规则（简单且安全）**：①若 Run 正处于 `waiting`（模型让出且仍有它启动的后台作业未完成），首个满足释放条件的结果交付给会话并唤醒续跑，交付内容作为 `user` 角色的作业结果文本进入下一 Turn 的 `Request.History`（只消费一次，不产生孤儿 `Call`）；Run 尚在 `running`（模型未让出）时作业完成，结果按 §4.1 ① 以 `advance=true` 写入当前叶并在下一安全边界进入下一 Turn，不唤醒也不打断当前流；多个并行后台作业默认按**逐个完成即交付**（`each`），不做 v3.1 的 `all` 分组暂扣计时窗口（模型可用显式等待指令或后续轮次处理剩余项）；②若会话已回到 `idle`（Run 已正常结束），后台作业完成**默认不自动发起新模型请求**，只发 `jobs` 状态/工具结果可用通知并可在下次用户输入时附带摘要（是否允许空闲后台唤醒由显式配置 `backgroundWakeOnIdle` 控制，默认 `false`）；③Run 处于 `waiting` 时用户提交的 `Steer` 不等后台作业：C 立即重启 L 并在新 Turn 认领交付该 Steer，被等待作业的后续结果按①处理（此时 Run 为 `running`，走「下一安全边界进入下一 Turn」）；`Prompt` 在 `waiting` 期间仍按活动 Run 拒绝。
- 用户 `Abort` 停止当前 Run 不强制杀掉所有后台作业：界面/契约提供显式 `Jobs().Cancel`；但已停止 Run 的迟到作业结果不能复活该 Run。会话 `Close` 时取消并回收本会话全部未结束后台作业（含超时移交的旧 Shell 进程组）与当前前台持久 Shell 进程组，不遗留孤儿进程。

### 6.5 桌面用户终端（终端 rail）

用户终端由 `TerminalManager`（纯 Go 后端 + 桌面绑定）按工作区管理，与 Agent Shell **物理上是两个独立进程、两套状态、两个入口**：

- **进程与 PTY**：每个工作区至多一个用户 login shell（读用户默认 SHELL，如 `zsh -l`），用 `github.com/creack/pty` 分配 PTY，正确处理窗口 `resize`、stdin 写入、子进程回收与退出码。`cwd` 初始化为工作区路径（工作区路径失效时明确提示，不静默落到 `/`）。
- **屏幕仿真（纯 Go，不依赖 Kite 或任何 GUI 框架；选型已定稿 G28，宿主适配按 G36）**：维护终端网格（行列、光标、字符属性、当前样式）、有界回滚缓冲（默认 10000 行，可在设置「终端 → 回滚行数」修改，见 `DESIGN.md` §5.4）、ANSI/VT100/xterm 控制序列解析、UTF-8 宽字符（CJK 双宽与组合字符）、回滚搜索与脏行标记。引擎**定稿为源码移植 `https://github.com/t8y2/motty` 的 `internal/term`**（Apache-2.0），固定上游提交 **`e9d9521e788975a5b9b8efe755b2b03e24f5e8bc`**——采用 vendored 源码移植（放 `third_party/motty/LICENSE` 原文并保留文件修改声明），**不**以 `go get` 外部模块方式引入（上游 `module motty` 非远程模块路径且 `go.mod` 要求 `go 1.26.12` 会抬升工具链；Kite `v1.5.0-rc.1` 的 `go.mod` 仅要求 `go 1.25.0`，不会抬升 gax 的 Go 1.26 工具链）。移植时在 `internal/term` 内彻底去除上游 `gfx` 类型耦合：`keyboard.go`/`keys.go`/`win32input.go` 的 `gfx.KeyEvent`/`gfx.Key`/`gfx.Modifiers` 替换为 `internal/term` 本地值类型 `KeyEvent`/`Key`/`Modifiers`（本地常量独立定义，**不要求与 Kite 常量数值对齐**，映射全部收敛在 `internal/ui`），`search.go` 的 `text/find` 编译调用替换为 `internal/term` 内部纯标准库 `regexp`/`strings` 实现。本机预验证（非正式批次验收）已证明：按此纯标准库边界解耦后上游全部 **55 个 `_test.go` 测试文件在 Go 1.26.0 下全部通过**，且 `go list -deps` **不含任何 GUI 框架或非标准库依赖**。许可与署名落点：`third_party/motty/LICENSE` 存上游 Apache-2.0 全文，根 `THIRD_PARTY_NOTICES` 记录仓库 URL、上述 commit SHA、Apache-2.0、`Copyright 2026 Motty contributors` 及适用 NOTICE 声明（仅 `Motty / Copyright 2026 Motty contributors`；未移植的 rdpcore、ConPTY、图标、配色方案条目不带入，若后期引入对应组件须先补 LICENSE/NOTICE 再改关于页）。`internal/term` 只输出「某次更新的脏行/光标/模式快照」并提供键编码纯函数，**不 import Kite 或任何 GUI 包**。
- **渲染与交互（Kite `ui` + G36 协同边界）**：Kite 侧（`internal/ui`）消费 `internal/term` 的脏行/光标/选区快照做自绘（等宽字体、行高 1.6、`term-*` 色板、块光标、选区高亮）。终端可视区采用 `Focusable()` 自定义节点承载（非 `TextArea` 伪装输入框），非 IME 键盘事件通过 `OnKey`（签名 `func(ui.KeyEvent) bool`，自焦点节点向上冒泡、返回 `true` 消费）接收 Kite `ui.KeyEvent{Key, Text, Mods, Repeat}`（字段与 `ModShift/ModCtrl/ModAlt/ModCmd` 位值已按 `v1.5.0-rc.1` `ui/engine.go` 核实：`Key` 为 `"Enter"/"Backspace"/"Left"/...` 命名键或空串，`Text` 为可打印字符，`Mods` 为 `ModShift=1<<0` 起位掩码）：`internal/ui` 转换器把命名键映射为方向/控制字节，`Key==""` 时按 `Text` 编码 UTF-8，`ModCmd` 组合优先交桌面快捷键/原生菜单（不在 `internal/ui` 二次转发给 PTY）。**Kite `Canvas` 文本绘制（协同项 K-CANVAS）**：当前 Kite `v1.5.0-rc.1` 的 `ui.Canvas`（`ui/canvas.go`）只有矩形/路径/图片/渐变/变换方法，尚无 `DrawText` 类文本批次绘制方法；Kite 随 gax 协同提供 `Canvas` 等宽文本行/Span 批次绘制原语（共享 CoreText 度量缓存，在 `Draw`/`DrawOver` 内以 `Peek` 读网格快照 + 节点 `Repaint()` 只重绘不重排）。在该原语交付前可用 `ui.List` + 行级等宽 `RichText` 做功能联调，但 §8.3 性能指标必须以最终网格绘制路径实测。PTY 读取循环与 `internal/term` 网格更新在后台 goroutine 执行，给 Kite 窗口的绘制通知经 `uiDelivery.PostLatest(terminalGridSlot, snapshot)` 合并（见 §8.1）。
- **终端中文 IME 分流（协同项 K-IME，硬前置）**：非自定义 `TextInput/TextArea` 节点在 Kite `v1.5.0-rc.1` 尚不能接入系统 IME——源码核实 `keyDown` 仅在文本输入控件聚焦（`textFocus`）时调用 `interpretKeyEvents:`（`internal/macos/view.go`），且 `SetMarkedTextRange`、`CommitTextRange`、`FocusedIME*`、`FocusedCaretRect` 对非文本控件节点直接忽略（`ui/composition.go`）。因此 Kite 随 gax 协同提供**自定义焦点节点 IME 表面**（API 在 Kite 仓库定稿后回填精确签名），使终端自定义节点聚焦时也走 `interpretKeyEvents:` 并维护该节点的 `marked` 预编辑状态、`hasMarkedText`/`markedRange`/`selectedRange` 与候选窗光标矩形回调，提交的 UTF-8 文本经 commit 回调直接写 PTY 而不改任何 `TextArea` signal。分流铁律不变：**中文 IME 组词（marked text 非空）期间 Enter 只交 `interpretKeyEvents` 确认候选、绝不编码成 `\r` 写 PTY，也不触发会话发送**；组词结束后的已提交文本与粘贴文本走文本/粘贴通道写入 PTY，滚轮与 resize 转成 PTY resize 或控制序列。用户选中复制通过系统剪贴板（Kite `MenuActionCopy` 或 `ui` 剪贴板接口）。**K-IME 与 K-CANVAS 未交付并通过验收前，S8 / §8.3 的桌面中文 IME 与终端刷新性能项一律记 `未执行`**。
- **生命周期规则**：
  - 收起 rail 只退订 UI 绘制订阅，**继续读取 PTY 字节防止子进程因管道写满而卡死**，屏幕状态继续更新；重开 rail 立即用当前屏幕快照恢复绘制。
  - 用户切换会话或新建会话不影响其他工作区的终端；停止 Agent Run **绝不终止用户终端**。
  - 终端内 `exit` 或进程退出：保留最后一屏画面、移除活动光标、禁用键盘输入（只保留滚动回滚），脚注显示退出码与「重新启动」按钮；重开 rail 不自动拉起新 shell，显式点击重启才创建新 PTY。
  - 头行「终止」按钮仅在 PTY 存活时出现，弹 400 宽确认说明「结束此终端中的进程，不会停止 Agent 会话」，确认后终止并回收 PTY；终止失败保留诊断。
  - **隔离边界**：Agent 没有任何工具能向用户 PTY 写键盘输入、读取用户终端私有屏幕内容或继承其 Shell 变量。Agent 与用户终端都可能修改同一工作区文件，靠 `edit`/`write` 写前版本复核暴露冲突。

## 7. 配置、进程内扩展与本地信任边界

### 7.1 配置与资源发现

- 配置优先级：`默认值 → ~/.gax/config.yml → 项目 .gax/config.yml（仅允许收紧权限，不可放宽硬拒绝/审批） → 会话覆盖`。每个键有类型、默认值与允许层校验；读取或解析失败报告具体文件与行号，**绝不把损坏配置当成空配置静默继续**（`models.yml` 读取失败在设置页显示错误态 `pg-settings-model-error`）。
- `~/.gax/models.yml`（或 `Options.ModelsFile` 指定路径）定义服务商（`id`、`name`、`apiType` ∈ `anthropic` / `openai-compatible` / `demo` 或已注册协议类型、`endpoint`、`envVar` 密钥环境变量名（空＝无需密钥）、`enabled`）与内嵌模型条目（`modelId`、显示名 `name`、上下文窗口 `contextWindow`、最大输出 `maxOutput`、可选 `thinkingLevels` 档位声明——缺省由适配器映射，设置页不暴露该字段），以及文件级全局默认模型 `default_model`（`provider`/`model` 或空表示留空）。会话选择、全局默认分别记录：全局默认存于 `models.yml` 由 `Catalog` 管理，会话选择存于 `Meta`（§4.2）。内建少量静态预设方便添加（预设下拉见 `DESIGN.md` §5.4，**不从远端联网拉取模型列表**），添加后持久化到该文件。
- **模型目录端口 `model.Catalog`（G30，签名见 `go-kernel.md` §1.2）**：由 `Runtime.Providers()` 返回（`internal/catalog` 实现、`sdk` 构造，**后端随批次 1 交付**）。`View`/`Reload` 返回 `CatalogView`（含 `Revision`、`DefaultModel`、`Providers` 及其 `KeyState` 三态快照、`LoadError`）；`Protocols()` 返回当前已注册协议类型供接口类型下拉动态渲染（内置 `anthropic`→Anthropic、`openai-compatible`→OpenAI 兼容、`demo`→Demo），`Presets()` 返回内建静态预设表。所有写方法（`SaveProvider`/`SetProviderEnabled`/`RemoveProvider`/`SaveModel`/`RemoveModel`/`SetDefaultModel`）用 `yaml.v3` 严格解析 + 临时文件 fsync rename 原子写（权限 `0600`），保存失败不改原文件；写方法同时校验 `expectedRevision` 与磁盘文件 SHA-256 指纹（不一致报 `ErrCatalogConflict`，防止静默覆盖外部编辑器手改）。`SaveProvider` 更新不改 `ID`/`APIType`/`Enabled` 与现有模型列表；启停只走 `SetProviderEnabled`。
- **损坏拒绝写、重试与密钥状态**：`models.yml` 读取/解析失败时用 `yaml.Node` 定位行号/列号写入 `CatalogView.LoadError` 并置 `Providers` 为空（界面渲染 `pg-settings-model-error` 错误态而非空列表）；此时所有写方法返回 `ErrCatalogCorrupt`，**绝不覆盖损坏原文件**。「重试」按钮调 `Catalog.Reload` 重读文件，修复后成功恢复并发布新路由快照。`SetDefaultModel` 校验目标服务商启用且密钥状态非 `KeyMissing`（`KeyMissing` 拒绝，与稿面「缺密钥时单选环禁用」一致；`ref` 两字段空表示清空默认）。停用服务商或删除模型/服务商若命中当前全局默认，在同一次原子写里把全局默认清空留空，**不自动改选其他默认模型**；会话已存选择不变，下次请求前提示改选。
- **影响预查与确认刷新（`Catalog.Impact`）**：打开移除服务商/模型确认弹窗前调 `Impact(ModelRef)` 得到 `Revision`、去重受影响会话数与标题样本（合并 `MetaStore.ListMeta` 中未打开会话 `Meta` 的模型选择与当前打开会话 `Snapshot` 模型，按 `SessionID` 去重）以及 `DefaultAffected`。UI 据此渲染「N 个会话正在使用该服务商」与默认模型变化说明；确认删除时把该 `Revision` 作为 `expectedRevision` 传给 `Remove*`——若预查后目录或影响已变，`Remove*` 因 CAS 失败返回 `ErrCatalogConflict`，UI 重新查 `Impact` 刷新说明后再确认（严格满足 `DESIGN.md`「影响范围变化须刷新后重新确认」）。UI 弹窗不传替代默认模型，受影响的全局默认移除后一律留空。
- **连接测试契约（`Catalog.TestConnection`）**：供服务商行「测试连接」使用（UI 在无模型时禁用按钮并在点击后显示「正在测试…」防并发重复点击；后端同时兜底无模型拦截）。①前置拦截：**缺密钥、服务商已停用、无模型**时不调用任何 `Provider`、不发起网络请求（结果 `InvokedProvider=false`、`Attempts=0`），直接返回 `OK=false` 与对应脱敏原因（缺密钥原因含环境变量名）。②正常测试：按与正式会话相同的 Provider 解析路径（含 `Options.Providers` 覆盖）取实例并**直接调用 `Provider.Generate`**——不创建 `Session`、不经过协调者 `coding`、**不发送任何用户会话历史 / `AGENTS.md` / Skill 索引 / 附件**，`History` 只放 1 条固定测试文本消息（`ping`），`System` 为空或固定短指令，`Tools=nil`、`ToolChoice=ToolChoice{Mode:"none"}`（禁工具调用防副作用）、`Thinking=Level:"off"`、`MaxAttempts=1`（不重试）、独立 `Deadline` **15s**。③结果与隔离：不写 `history.jsonl`、不发会话 `Observer` 事件、不产生 `RunResult`、不计入任何会话 `Usage`；`demo` 服务商走本地确定性 `Generate`（网络出网数 `Attempts=0`）。调用共享 Runtime `MaxModelRequestsPerRuntime` 信号量并响应 `ctx` 取消。返回 `ConnectionTestResult{OK, ModelID, InvokedProvider, Attempts, Latency, Reason}`：失败原因按错误类别映射为可读短句并经密钥脱敏兜底（绝不包含凭据原值），UI 显示「连接失败：<Reason>」且保留说明行密钥状态 chip。
- **目录与路由联动**：`Catalog` 每次成功写入或 `Reload` 成功后自动在 Runtime 发布新的全局 Provider 路由快照（内置工厂按新 `ProviderSpec` 实例化；`Options.Providers` 显式注入实例按 G08 覆盖规则优先）。新会话立即使用新路由；已打开会话在下次模型请求解析 Provider 时按已生效 `(ModelProvider, ModelID)` 从新快照取实例，在途 `Generate` 继续持有旧实例到结束（只替换 `Provider` 配置实例，不改 Go 扩展注册表，不属于热替换扩展代码）。`Session.Config().Reload(ReloadConfig)` 与 `Catalog.Reload` 共用重读和路由发布函数。
- 凭据默认只支持环境变量（通过 `AuthResolver` 解析，设置页只显示「已设置 / 未设置」与变量名，不显示密钥明文）；凭据文件不写进 `config.yml` 普通文本字段。
- 项目说明：按规则读取工作区根 `AGENTS.md`（若不存在可读 `README.md` 前若干行作为可选补充，默认以 `AGENTS.md` 为准），作为项目上下文块注入，超长按字节/行截断并注明来源路径。
- **Skill 发现（只读索引 + 按需加载）**：扫描用户目录 `~/.gax/skills/<name>/SKILL.md` 与项目目录 `<workspace>/.gax/skills/<name>/SKILL.md`（及通过 `SkillSource` 注册的进程内来源）。解析 frontmatter 的 `name` 与 `description`（解析失败给出诊断不中断全部索引）；同名项目与用户冲突按明确优先级（项目 > 用户 > 内置）裁决并记录来源。只把名称、描述与 `skill://<name>` URI 注入系统提示索引；模型需要时通过通用资源读取（内置 `read` 支持 `skill://` 与文件路径受控解析，返回 `SKILL.md` 正文与其目录内相对资源路径说明）。**Skill 正文只是文本指令，不自动获得执行权限**；Skill 内附带的脚本仍需模型通过 `bash` 调用并走正常审批。

### 7.2 四类进程内扩展端口

扩展以普通 Go 包形式在编译期链接进二进制，通过 `sdk.Options` 显式注入，在 Runtime 构建时组装为不可变快照；`Open` 会话时绑定快照版本，**不支持运行中热替换 Go 扩展代码**（如需更新配置或 Skill 目录索引，用 `Config().Reload` 重新扫描只读文件来源，生成新索引供下一次请求使用）。

| 端口 | 公开包与接口 | 能做什么 | 边界与失败语义 |
|---|---|---|---|
| **1. 工具扩展** | `sdk/tool`：`Registration` / `Tool` | 向 Registry 增加自定义工具（代码搜索、内部 CLI 封装、业务 API 等），出现在 Selection 与模型 Schema 中，与内置工具走完全相同的审批、并发、取消、落盘与工具卡流程 | 必须声明 `Effect`；未声明 `Resources` 保守串行；`Execute` 必须响应 ctx 取消。纯 Go 函数无法被强杀，超时后协调者不傻等，槽标记为未确认/超时但进程内失控 goroutine 由文档明确告知开发者负责 |
| **2. Provider 扩展** | `sdk/model`：`Provider` / `Options.Providers` | 注册自定义模型后端（本地推理服务、私有网关、新协议、回放器）。装配规则：`models.yml` 的每个服务商条目由内置工厂按 `apiType` 在 `sdk.New`、`Catalog` 保存/`Reload` 及会话 `Reload(ReloadConfig)` 时实例化为 Provider（键＝`providerID`）；`Options.Providers` 显式注入的实例**覆盖**同 `providerID` 的内置工厂结果，仅当键与内置协议保留字（`anthropic` / `openai-compatible` / `demo`）冲突时报错；`Reload` 生成新路由快照供下一次请求使用，在途 `Generate` 继续持有旧实例 | 必须遵守 `Generate` 单终结、ctx 取消、`MaxAttempts` 预算与 `Thinking` 语义；无法满足的参数在调用前返回 `model.Error{Category: ErrorUnsupported}` |
| **3. 命令与 Skill 扩展** | `sdk/extension`：`Command` / `SkillSource` | `Command`：注册斜杠命令（如 `/review`）与命令面板动作；`Run` 在 worker goroutine 执行（协调者只路由与登记），返回文本即 `Handled` 不启动模型，返回非空 `NextPrompt` 才由协调者代为提交（空闲 `Prompt` / 运行中 `Steer`）；空闲与运行中都可提交；`SkillSource`：动态提供 Skill 元数据与 `SKILL.md` 内容（如从企业内部仓库只读拉取） | `Command.Run` 拿到受限上下文（工作区 cwd、会话只读信息、交互/通知回调），**不直接拿到可变会话状态指针**；需要改文件/跑命令必须返回提示词走主 Loop 或显式通过审批入口；同 `PromptID` 执行期间重复提交不重复执行副作用 |
| **4. 生命周期 Hook** | `sdk/extension`：`Hooks`（仅 3 个点位） | ①`BeforeRequest(ctx, Info) (Patch, error)`：在每次模型请求前运行，可追加只读上下文文本块到系统尾部（如内部工程规范片段），或返回错误否决本次请求（本次输入未写入历史则释放认领）；②`AfterTool(ctx, Info) (ResultPatch, error)`：工具完成后运行，可改写**模型看到的文本摘要**（如压缩冗长日志），不改落盘的原始证据与状态码；③`OnEvent(ctx, Event)`：只读订阅会话事件流，用于审计、埋点、自定义同步 | Hook 带独立超时（默认 `BeforeRequest` 3s、`AfterTool` 2s；`OnEvent` 异步投递到有界队列，扩展消费慢则丢弃并记诊断，绝不阻塞会话或历史落盘）。同步 Hook panic 被运行时 recover 并转成诊断错误：`BeforeRequest` 失败按「不追加片段」处理（配置为严格模式时才否决请求），`AfterTool` 失败保留原结果；**审批裁决不经过第三方 Hook**，因此第三方 Hook 故障不可能把审批放宽成允许 |

**进程内信任前提（必须写明）**：进程内 Go 扩展与 gax 主进程同地址空间、同 OS 权限，**不是沙箱**。只安装可信扩展。未来若需不可信第三方插件，应实现一个进程隔离适配器，把远端子进程的调用桥接成 `tool.Registration` / `Command` 再注入上述同一批端口，内核无需改动。

### 7.3 面向后期的扩展挂点（如何在不改内核的情况下长回来）

| 后期想加的能力 | 在精简架构上的接入方式（不需要重开内核） |
|---|---|
| **MCP 工具服务器** | 写一个独立的 `mcp` 适配器包：管理 stdio/HTTP 连接、初始化与重连，把每个远端 tool 转成 `tool.Registration`（`Effect` 默认 `exec` 或 `write`、从参数提取 `Resources`、包装 `Execute` 转发 JSON-RPC）注册进 `tool.Registry`。审批、并发名额、事件卡片、落盘全部自动复用现有内核 |
| **子代理 `task` / Agent 协作** | 把 `task` 做成一个**进程内扩展工具**（`tool.Registration`）：`Execute` 内部调用 `sdk.Runtime.Open` 创建独立 `SessionID` 的子会话（继承受限 `AllowedTools` 与 `Effect` 上限），运行它自己的完整 Loop，把最终文本作为 `message.Result` 返回父会话。子会话天然拥有自己的 JSONL 树、审批和持久化，父会话内核完全无感。后期 Agent Hub 界面只需用 `Runtime` 打开的会话列表和 `Observer` 渲染 |
| **Plan / Goal / Loop 等会话模式** | 做成模式扩展包：用 `Hooks.BeforeRequest` 注入模式提示片段与完成条件，用一个模式配置项通过会话工具 `Selection`（或包装一层过滤 `AllowedTools` 的配置入口）收窄可用工具（如 Plan 模式剔除 `write/edit`）；模式状态存为扩展自定义日志条目（`history` 保留未知类型透传，只读展示忽略） |
| **OAuth / 系统凭据库** | 实现 `model.AuthResolver`（在 `Resolve` 内做 token 过期刷新、Keychain 读取），通过 `sdk.Options.Auth` 注入；内置 Provider 适配器统一调用它，无感知 |
| **RPC / 远程客户端** | 写 `host/rpc` 适配器，把 `session.Session` 的 `Control / Tree / Observer / Config / History / Jobs` 一一映射为版本化 JSON-RPC 帧；`Observer.Subscribe` 的游标与 `Gap` 重同步就是为跨进程断线重连设计的，内核不需要引入 socket 监听 |
| **外部扩展进程 / 插件系统** | 在进程内写一层「扩展代理」实现 `tool.Tool` 与 `extension.Command`，通过带版本握手的 stdio JSON-RPC 与子进程通信，把子进程能力代理进 `Registry`。内核只看到普通进程内接口 |

### 7.4 本地安全与信任边界

- 默认不监听任何网络端口。打开项目不等于信任项目：`.gax/config.yml` 只读取声明式配置与权限收紧项；项目里的脚本、Skill 脚本、外部命令绝不因打开工作区而自动执行（必须经过 `bash` 工具审批或用户手动在终端运行）。
- 敏感路径保护：审批硬拒绝默认覆盖明显的密钥文件（如 `~/.ssh/id_*`、`~/.aws/credentials`；`.env` **默认禁读**，用户可在配置中显式改为询问），具体默认规则在工具审批配置中集中声明且可测试，`read` 工具不能绕过。
- 日志与诊断默认只记关联 ID（`sessionId / runId / toolCallId / attempt`）、耗时、字节数、用量计数与错误类别；**不默认记录请求正文、命令全文、密钥、用户终端字节**。需要调试时由显式诊断开关开启并落独立本地文件。

## 8. Native GUI 是宿主

### 8.1 宿主职责与视图同步

`internal/desktop`（或 `internal/ui`）负责窗口、工作区/标签、系统菜单、弹层焦点与退出流程；`ui` 只渲染不可变快照并发出定向 `session.Session` 调用。窗口直接嵌入 `sdk.Runtime`，不要求本机先跑 RPC 服务，也不另建「窗口内调度器」（`AppCore` 若存在只做生命周期与视图绑定门面）。工作区列表（路径、排序、移除）是宿主状态，由桌面持久化到 `~/.gax/workspaces.json`；移除工作区前用 `Runtime.List(CWD)` 展示关联会话并检查该工作区终端，不删除仓库文件与历史。

- **Kite 选型、平台与钉版（G36）**：桌面框架为专为 gax 打造、随 gax 协同迭代的 Kite（仓库 `https://github.com/amuluze/kite`，module `github.com/amuluze/kite`），基线钉版 **`v1.5.0-rc.1`**（commit `6776da16b055460a14cf5416bf06e59f33ee70cf`；壳层 import 路径 `github.com/amuluze/kite/app`，核心视图包 `github.com/amuluze/kite/ui`；`v1.4.0` 及更早的根包 `package kite` 布局不用于本基线）。Kite 纯 Go 无 cgo（`CGO_ENABLED=0` 可构建，直接依赖仅 `github.com/ebitengine/purego v0.11.1`），用 CoreGraphics/CoreText 绘制，许可证 Apache-2.0（`Copyright 2026 amuluze`）。Kite `go.mod` 声明 `go 1.25.0`，与 gax `go 1.26.0` 兼容。协同迭代升级规则：只通过固定 tag 或固定 commit 钉版升级 Kite，升级时同步运行 Kite 自身 `CGO_ENABLED=0 go test ./...`、gax `go test ./internal/ui` 与 S8/S10 及 §8.3 验收；若 Kite API 变更引起行为/契约变化，按规则先在本仓库 G 表登记再同步修订文档。Kite 当前只支持桌面 macOS（`darwin && !ios`，macOS 12+；其他平台 `app` 编译为返回 `errUnsupported` 的桩）——gax 桌面首期目标即 macOS 12+ 原生窗口；Headless CLI（默认 `!desktop` 构建）不 import Kite，保持纯 Go 可跨平台编译。Kite `ui` 与 `app` 包均已核实 `CGO_ENABLED=0` 下可交叉编译到 Linux，因此 `internal/ui` 的无窗口逻辑测试可在非 macOS CI 上执行。
- **主线程与入口锁定（G36，取代 G17 旧框架裁决）**：桌面构建唯一入口文件为 `cmd/gax/desktop.go`（`//go:build desktop`），其 `init` 调 `runtime.LockOSThread()`（Headless 默认构建不含该文件，不锁主线程）。`runDesktop` 必须在初始 OS 主线程执行：先调 `a := app.NewApp()`——Kite `NewApp()` 在非主线程调用时仍返回非 nil 句柄，但内部记录 `initErr`，后续 `NewWindow`/`Run` 直接返回该错误且不触碰 AppKit（没有旧框架的 `app.RunApplication(start)` 回调，也没有 `ErrNoWindows`）；随后必须在 `a.Run()` 之前显式 `w, err := a.NewWindow(cfg, view)`（`cfg` 设 `Width:1180, Height:780, MinWidth:800, MinHeight:600, Resizable:true`、`TitleBarStyle: app.TitleBarHidden`），确认 `err == nil`（保证至少一个窗口已创建）后调用 `a.Run()` 阻塞进入 AppKit 主循环。`TitleBarHidden` 隐藏标题栏背景与文字、内容延伸至窗口顶部但保留系统原生红绿灯，自绘标题栏容器用 `.WindowDrag()` 并给红绿灯留安全区（见 `DESIGN.md` §5.2）。Kite 视图函数 `view` **只在 `NewWindow` 时运行一次**，后续更新全部由 `ui.Signal`/`ui.Memo`/`Effect`/`Bind` 驱动，重绘由 `ui` 引擎管理，不存在每帧重跑整棵视图的渲染模式。`main.go`（无标签，只含 `main`）、`cli.go`（无标签，纯 Headless `runHeadless`）与互斥的 `entry_headless.go`（`!desktop`）/ `desktop.go`（`desktop`）保证同一构建只有一个 `entry` 实现且 `main` 不重定义；`internal/ui` 不带 build 标签、只 import `github.com/amuluze/kite/ui`、只由 `desktop.go` 引用（窗口句柄/`*ui.Engine` 由 `desktop.go` 传入）。窗口/页面可变状态与所有 `ui.Signal.Set/Update` 只在窗口 UI（主）线程读写：Kite `Signal` 是普通结构体字段加进程级响应式构建上下文，**本身非线程安全**；在 `Node.Draw`/`DrawOver` 回调内调用 `Signal.Set` 会直接 panic（绘制回调内只能 `Peek()` 读值并在外部更新后调节点 `Repaint()`）。
- **关窗、保留后台与退出（Kite `OnShouldClose` / `Quit` 契约）**：`app.Config.OnShouldClose` 在主线程执行，拦截用户关闭按钮、`Cmd+W` 与 Kite 标准菜单 `DefaultMainMenu` 的 `Quit`（Kite 默认菜单 Quit 尊重 `OnShouldClose`），返回 `false` 取消关闭；该回调内**禁止调用 `w.Close()`**（会重入/绕过）。用户关闭仍有活动 Run 的窗口时路由到与 §8.1 多会话退出一致的确认流程（后台保留运行 vs 全部停止并退出）。`TerminateAfterLastWindowClosed` 显式设为指向 `false` 的 `*bool`（Kite 默认是 `true` 关最后一个窗口即退出），配合 `OnLastWindowClosed` 与 `OnReopen` 由 gax 显式决定「后台保留 + Dock 重开恢复窗口」或「确认后退出」。程序内调用 `w.Close()` 会绕过 `OnShouldClose`（仅限已完成确认/清理后调用）；`App.Quit()` 在 AppKit 事件循环未运行时可能直接终止进程而不执行 Go `defer`（Kite 源码注释明确警告），因此**会话 `Close`、草稿落盘与资源回收必须在调用 `a.Quit()` 之前完成**，绝不依赖退出 defer。打包可用 Kite CLI 的 `.app` 组装/签名流程，但当前 `kite build`（Kite `cmd/kite`）尚无 `-tags` 透传参数：列为协同项 **K-BUILD**（Kite `kite build` 支持 `-tags` 如 `desktop`）；K-BUILD 交付前发布包先以 `CGO_ENABLED=0 go build -tags desktop` 产出二进制再组装 `.app`，开发联调可直接 `go build -tags desktop`。
- **跨线程投递唯一走 `w.Engine().Post` + `internal/ui` 的 `uiDelivery`（G36）**：后台 goroutine（`Observer.Subscribe` 事件泵、PTY 读取与终端网格更新循环、`Catalog.TestConnection` 异步任务、命令/后台任务回调）**不得直接读写 `ui.Signal`、UI 页面状态或 `internal/term` 正被读取的共享网格（须经快照拷贝），也不得把 `*ui.Node` / `*ui.Engine` 跨 goroutine 传递持有**。Kite 提供窗口私有队列 `(*ui.Engine).Post(fn func()) bool`（`w.Engine()` 获取）：任意 goroutine 可安全调用、永不内联执行 `fn`、只唤醒本窗口的 pump。注意两个 Kite 源码事实：①全局 `ui.Post` 是**进程级共享队列**，会被任意窗口的 `Engine.DrainPosted` 排空——因此窗口绑定回调**禁用 `ui.Post`**，只用目标窗口 `w.Engine().Post`（或该窗口 `ui.Context.Post`）；②Kite `Engine.Post` 底层是无界 FIFO slice，**没有队列上限 `PostLimit`**，只在 `Engine` 已关闭（`Engine.Close` 或窗口关闭）或 `fn == nil` 时返回 `false`，Kite 也**没有内建 `PostLatest` slot**。为此 gax 在 `internal/ui` 实现 `uiDelivery` 门面（纯适配层，只用公开 `Engine.Post`）：
  - **可替换的幂等完整快照**（流式预览已累积文本快照、终端脏行/网格视图快照、`Snapshot` 整体状态）：走 `uiDelivery.PostLatest(slot, snapshot)`。`slot` 在视图创建时一次性预注册（每视图固定少量 slot，绝不每事件新建）。`uiDelivery` 内部用互斥锁为每 slot 维护 `latest` 与 `scheduled`：写入时替换 `latest`，仅当 `scheduled == false` 时置 `true` 并调用一次 `engine.Post(flush)`——因此每个 slot 在 Kite 无界队列中**最多只有 1 个待执行闭包**，天然合并突发刷新。`flush` 在窗口 UI 线程执行，取出最新 `snapshot`、清 `scheduled` 后一次性应用到 Signal/绑定（若执行期间又有新值进入且 `!scheduled` 则再排一次，保证不丢最新态）。视图销毁时在主线程调 `Release()` 释放全部 slot（置 disposed 并清空 `latest`），迟到闭包执行时发现已释放或 `viewEpoch` 不匹配直接 no-op。**只传当前完整最新状态，绝不传增量 delta 或终态/新建/审批建立等不可丢转换。**
  - **不可丢状态转换**（Run 状态变更、`RunResult` 终态、审批请求建立/撤销、错误态、`Gap` 重同步信号）：走 `uiDelivery.Post(fn)`（内部直调 `engine.Post(fn)`），**必须检查 `bool` 返回值**。按 Kite 语义返回 `false` 意味着 `Engine` 已关闭/正在关闭：后台泵直接退出并关闭订阅，不再往死队列重投；若 `false` 发生在视图生命周期标记尚未结束的异常时序，置 `resyncNeeded` 原子标记，并在重进视图或下一次有效投递时重新拉取 `Observer.Snapshot` + `HistoryPage` 全量恢复。同一 `engine` 的所有投递共用一个 FIFO 队列，所有更新展示的闭包携带事件游标 `Seq`，执行前若发现游标早于本视图已应用的最大 `Seq` 则丢弃过期更新，防止旧快照覆盖新终态。
- **应用线程不做阻塞调用（G36）**：Kite 应用/窗口主线程回调（按钮、快捷键、`OnShouldClose`、输入框事件）只做纯 UI Signal 更新与任务派发；所有可能等待信箱、磁盘 fsync 或网络的公开方法（`Submit`、`Abort`、`Respond`、`Navigate`/`Branch`/`Fork`、`Inbox.SaveDraft`、`History.Compact`、`Close`、`Config` 变更、`Catalog` 的 `View`/`Reload`/`Save*`/`Remove*`/`Impact`/`TestConnection`）以及 `Subscribe` 阻塞读取，一律放到 **worker goroutine** 用带有限超时的 `ctx` 执行，完成后通过上述 `uiDelivery` 方法把不可变结果（字符串、计数、布尔、错误摘要）投递回窗口 UI 线程更新 loading/按钮/chip。每个 `sessionId` 的事件泵 goroutine 把事件先转为剥离 `Opaque` 的不可变展示副本再投递（与 `go-kernel.md` §6 一致），终端中文 IME 组合态处理见 §6.5 的 K-IME 契约。
- **Kite 协同迭代工程门禁（K-IME / K-CANVAS / K-VET / K-BUILD / K-SOAK）**：Kite 与 gax 一起迭代，但契约必须区分「已在 Kite 基线源码核实的 API」与「需协同补齐的 Kite 交付物」。除 §6.5 的 K-IME、K-CANVAS 与上条的 K-BUILD 外，还有两项硬门禁：①**K-VET（`kite vet` 静态检查）**：当前 Kite `cmd/kite` 只有 `build / dmg / notarize / icon` 子命令，尚无 `vet`。Kite 随 gax 协同在 `cmd/kite` 增加 `vet` 子命令（批次 2 以 `go run github.com/amuluze/kite/cmd/kite vet ./internal/ui` 运行），静态拦截：未检查的 `Engine.Post`/`Context.Post` 返回值、后台 goroutine 函数体中未包在 `Post` 闭包内的 `Signal.Set/Update`、跨 goroutine 传递 `*ui.Node`/`*ui.Engine`、`Draw`/`DrawOver` 内的 `Signal.Set/Update`、对窗口状态使用进程级 `ui.Post`。K-VET 交付前批次 2 不得以普通 `go vet` 替代标记完成（`go vet ./...` 仍每批必跑）。②**K-SOAK（Kite 交互长时稳定性闭合）**：Kite 上游 README 已如实记录其 `soakprobe -mode interactive`（25 动作/s 混合输入）在约 32 分钟处以 `SIGSEGV` 崩溃（`internal/macos` `lruCache.getOrAdd`），根因尚未定位且明确**不被豁免**。gax 桌面存在长时间多会话流式刷新与终端高频绘制，Kite 侧必须随 gax 协同定位修复该缺陷，并以 Kite 原参数 soak 复跑通过 + gax 桌面负载 soak（1 万条消息会话 + 100 文本增量/s + 终端 30 次/s 刷新持续 2 小时）无崩溃作为批次 2 桌面发布硬门槛；单元测试或 CI 全绿不抵消此项 `失败`。

- **观察对象绑定**：每个窗口视图绑定 `sessionId + instance + viewEpoch`。每次切换标签、关闭重开标签、Navigate 后观察同一 Session 的新状态，视图比较 `Stamp` 与递增的 `viewEpoch`（切换标签递增视图自己的代次），`A → B → A` 时第一次 A 的迟到事件因 `viewEpoch` 不匹配被丢弃。会话句柄本身不因焦点变化重定向。
- **快照 + 游标订阅**：进入会话先取 `Snapshot`（含游标 `Cursor`），再用 `Subscribe(ctx, cursor)` 订阅增量；事件流按内容块合并文本增量（节流合并相邻 delta，不合并工具边界与终态）。订阅返回 `Gap` / `Stale` 或实例变更时，重新取 `Snapshot` + `HistoryPage` 补齐正文，不清空草稿、不重新提交未确认输入。历史节点列表（Branch / Fork 选择）用 `HistoryPage` 全树分页，条目带子节点数（>1 即分支点）与是否在当前叶路径上。
- **草稿与输入展示**：输入框只渲染当前草稿；`Submit` 接纳后只清除本次提交版本的草稿（比较草稿修订号，迟到回执不清掉用户刚打的新字）；未确认前不伪造用户气泡，用户气泡由 `history/message` 事件生成。未投递 Steer 显示在「待发摘要」区（支持撤回）；`staged` 暂存项单独一区显示，支持编辑（取出为新草稿）、移除、重新提交（新 `PromptID`）。不提供「暂停/恢复队列」按钮。
- **多会话与关闭**：多会话可各自有活动 Run，后台会话只刷新侧栏/标签状态点与 chip，不拉取全量流式绘制。关闭仍有活动 Run 的标签弹确认，提供「在后台保留运行」（关闭视图，会话继续活在 Runtime 中，可通过侧栏重新打开）或「停止并释放」（先 `Abort`/`Close`）。退出应用时停止接纳新会话，列出活动 Run 与运行中后台命令，保存草稿，按用户选择「全部停止并退出」或「取消退出」，并行 `Close` 各会话，总清理截止不短于单会话清理超时（`go-kernel.md` §5.4，默认 10s），超时项显示未确认中断原因。

### 8.2 窗口组成与状态映射

保留的视觉骨架（具体几何、token 与文案见 `DESIGN.md`）：标题栏（标签与状态点、终端 rail 开关、主题、设置）、左侧工作区与会话侧栏、中央主卡片（消息流 + 工具卡 + 审批卡 + 输入窗口）、底部可隐藏状态条、右侧终端 rail。

- 精简核心状态映射：`Snapshot.State`（`idle/running/waiting/stopping/closed`）+ `Snapshot.LastRun`（`completed/failed/stopped`）+ 工具卡状态 + 是否有待审批 `Questions` 共同决定界面呈现：运行中 / 等待确认（有待答审批）/ 等待后台命令（`waiting`）/ 正在停止 / 已停止（`LastRun=stopped`）/ 已中断（异常停止原因）/ 已完成（`LastRun=completed`）/ 失败（`LastRun=failed`）。单工具失败或 `unknown` 只影响该工具卡，不把整个会话染成失败。稿面 `pg-waiting`（等待审批）对应 `State==running && len(Questions)>0`；`State==waiting` 只指等待后台命令，两者不得共用同一路由。
- 会话树操作入口：精简核心用**会话菜单 / 命令面板 / 工具卡或消息上下文动作**提供「从此处编辑（Navigate）」「在新会话分支（Branch）」「分叉副本（Fork）」，弹出通用列表选择历史用户节点（若需要专门树选择弹层视觉，先按 `DESIGN.md` §8.1 补稿登记后实现；在补稿前用系统/通用列表弹窗承载）。所有树操作遇活动 Run 时按契约提示先停止，不静默杀任务。
- 上下文压缩入口：输入窗口上下文行悬停浮层或菜单提供「立即压缩上下文」，压缩中显示进度状态（Hook/模型摘要耗时可见，可停止）。
- 「继续请求」入口：错误卡在 `LastRun=failed` 且原因可安全续接（`output_truncated`、流中断且历史无未配对 `Call`）时显示，点击提交 `Submit(Continue=true)`，不重做已落盘工具、不追加用户消息。

### 8.3 性能与体验验收目标（目标值，非实测结果）

在真实 macOS 设备记录硬件、系统与缩放后测量：视口 1180×780（60 Hz）与最小 800×600；1 万条混合消息会话中前台每秒 100 个文本增量合并输入、用户终端每秒 30 次屏幕刷新持续 60 秒。目标：主线程单帧工作 p95 ≤ 16.7 ms，输入到可见反馈 p95 ≤ 50 ms，**纯终端刷新引起的聊天列布局次数为 0**，收起终端 rail 后用户进程输出继续被消费不阻塞。另验中文 IME 组词优先（Enter 选字不触发发送）、键盘焦点回退、明暗双主题、28×28 命中区域、减少动效与基本读屏标签。无窗口预检可用 Kite `ui.NewTester(view, w, h)` 驱动真实布局/事件并以 `Tester.ViewRuns()`/`Remakes()` 等诊断计数辅助验证「终端刷新不重跑聊天列视图绑定」，但性能数值与截图仍以真实 macOS 窗口实测为准；无渲染/真机环境时按「不可验证」如实记录，不以 Headless 测试冒充界面验收。K-IME 与 K-CANVAS 协同项未交付验收前，中文 IME 与终端 30 次/s 刷新性能项状态固定为 `未执行`。

## 9. 实施顺序与可重放验收

### 9.1 批次原则

实施顺序与每批范围见 [batches.md](batches.md)：共 3 个批次——**批次 1（内核、持久化与双 Shell 后端闭环 + Headless CLI）→ 批次 2（Kite 桌面会话与终端 rail 宿主）→ 批次 3（按需接入生态扩展与更多协议）**。精简核心把压缩、树分支与进程内扩展端口纳入核心契约，避免后期返工拆改数据结构；外部 MCP、子代理、RPC 明确作为扩展适配器而非内核前提。

### 9.2 可重放行为验证场景

固定临时工作区、离线可重放 `model.Provider`（支持用测试屏障精确暂停在指定流增量或错误点）、可控文件工具副作用与 `journal` 手动时钟驱动同一场景；竞态顺序用屏障同步，不用 `sleep` 猜时序。归一化随机 ID、时间戳、临时路径与相邻文本分片后断言关键事件偏序、历史条目、文件副作用与输入终态。

| 验收场景 | 必须观察到的事实 |
|---|---|
| S1 空闲 Prompt 与运行中 Steer | 空闲 `Prompt` 启动 Run；运行中 `Prompt` 明确拒绝；运行中发 3 条 `Steer` 在当前流或工具批次安全边界只认领交付一次，顺序不变，写入历史各一次，最终只一个 Run 终态与一个 `settled` |
| S2 停止取回与认领竞态 | Steer 处于「已认领未写入历史」时并发 `Abort(Withdraw)`：该组不进入模型上下文也不留在历史，`Restored` 返回且只返回一次，`LookupInput` 为 `OutcomeWithdrawn`；`Abort(Interrupt)` 则进入 `staged` 暂存且不自动重发；重新提交使用新 `PromptID` 成功执行 |
| S3 审批与迟到应答 | 三档两两不同：注册一个 `Effect=Write` 工具，`write` 模式自动允许、`always-ask` 需确认、`yolo` 自动批准但硬拒绝（如 `.env` 禁读）仍生效；`write` 模式下 `bash`（`exec`）触发审批，拒绝返回 `ResultDenied` 但 Run 可继续；超时/停止后迟到 `Respond` 无效；`Interactive=false` 时未授权 `exec` 直接拒绝不放行；Hook 故障不改变审批结果 |
| S4 工具乱序完成、崩溃与顺序投影 | A（慢写）、B（快写）、C 并发，B 先完成先落盘，模型历史投影仍为声明序 A→B→C；批次中途插入 `meta_change`、`note` 与 `advance=false` 旁路记录后投影仍为声明序且不拒发；在 A 未完成时模拟进程崩溃重开：B 的真实结果被保留不被覆盖或标为 `unknown`，只有缺失项被补合成结果且**全部**为 `status=unknown, synthetic=true`（无论是否写过 `exec_start`，不合成 `canceled/denied`），修复后第二次打开字节、条目数与 `Revision` 完全不变 |
| S5a 写后断流与重试停止 | 上一批工具已完成、下一 Turn 流中途断开：不自动重放工具；退避或限流重试中发 `Abort`，退避与在途流立即终止，迟到增量不进入新 Run 正文，已知 Attempt 用量不重复累计；`ErrorContextOverflow` 不走进退避而触发压缩；`Submit(Continue=true)` 续跑不追加用户消息、不重做已落盘工具 |
| S5b 输出截断与半截工具调用 | 流在工具参数中途截断（`StopLength`）：该批未执行项补 `ResultCanceled(output_truncated)`、不留悬空 `Call`、不执行任何副作用；含未配对 `Call` 的半截助手消息不落盘；无工具调用时 Run 以 `failed(output_truncated)` 结束并可 `Continue` 续跑 |
| S6 最小压缩与上下文切换模型 | 长会话超阈值或手动 `Compact` 生成一条新 `compaction` 记录，旧 JSONL 记录未删除，新投影工具组完整且字节确实缩短；摘要期间 `Abort` 或摘要失败不写空压缩、不隐式重启已停止任务；压缩无收益不写记录；切换模型后重编码历史且剥离旧模型 `Opaque`，私有 `Opaque` 在同模型重开后仍可恢复且不出现于普通事件正文 |
| S7 会话树 Navigate / Branch / Fork 与旧路径作业 | `U1→A1→U2→A2` 下对 U2 `Navigate` 返回草稿 U2 且不新建会话；纯 `Navigate` 前后逻辑 `Revision` 与 `Written/Synced` 不变、`pathEpoch` +1，重开后选叶与 `Revision` 初值（已验证前缀非 Header 条目数）正确；用存储屏障卡住 `Navigate` 的 `SaveMeta` 时 C 不阻塞（查询与 `Respond` 正常），期间并发 `Navigate` 报 `Busy`、启动新 Run 的 `Submit` 回执 `Rejected(nav_in_progress)`、`SaveDraft` 报 `Busy`，调用方超时离开后释放屏障仍保证内存叶与 `state.json` 一致；`Branch(U2)` 新建会话、源句柄不变；`Fork` 定点与整树复制正确；切叶后旧路径后台 Shell 完成只写 `advance=false` 旁路结果与通知，**不唤醒当前新分支**；活动 Run 未停止时 `Navigate` 报 `Busy` |
| S8 双 Shell 独立与后台 Shell 去重 | Agent 在持久 Shell 改 `cd`/环境变量不影响桌面用户 PTY，反之亦然；Agent `Close` 或停止 Run 不杀用户终端；`bash` 超时转后台时该槽以 `ResultOK` 终结并给出 `JobID`；后台作业完成只交付一次（接管/通知交错不重复），结果写成 `note(modelVisible, source=job_result)` 而非 `toolResult`，唤醒后下一次 `Generate` 的 `History` 通过完整配对与 Provider 编码；会话 `idle` 时默认不因后台完成自动发起模型请求，Run 处于 `waiting` 时能唤醒续跑，Run 仍在 `running` 时完成的作业结果以 `advance=true` 进入下一 Turn 的 `History`，`waiting` 期间提交的 Steer 立即以新 Turn 交付、不等作业；作业状态变化与终态各发一次 `jobs` 事件且终态不重复，`Snapshot.Jobs` 与 `Jobs().List` 一致；收起终端 rail 后 PTY 持续输出不卡死，重开屏幕一致，Shell 崩溃不偷偷重发上条命令；G16 协议与所有权：前台命令带 `sleep 1 &` 类后台子进程时仍在收敛窗口内返回不等管道 EOF；前台超时转后台后旧 Shell 不再接收新前台命令，新前台 Shell 以最后同步 `cwd` 在旧命令运行期间独立完成下一条命令且工具结果如实说明环境变量未迁移，旧后台任务最终按真实退出码与输出只交付一次；超时 `terminate` 与用户 `Abort` 杀掉旧进程组不留孤儿 `sleep` 且不重发上条命令；显式后台命令不占用持久前台 Shell |
| S9 进程内扩展端口隔离与配置信任 | 注册自定义 `Tool`（走同一审批入口）、自定义 `Provider`、`Command`（本地命令零模型调用完成）与 `SkillSource`；`BeforeRequest`/`AfterTool` 超时与 panic 被隔离且不泄露敏感参数，`OnEvent` 慢消费不阻塞会话；损坏 `models.yml` 报具体错误不伪装空列表；只注入自定义 `Store` 未给 `MetaStore/BlobStore` 明确报 `Unsupported` |
| S10 双入口与导入图门禁 | Headless CLI 与（批次 2）Kite 桌面跑同一 SDK 完成「读代码→改文件→跑测试→解释失败再修复→重开续聊」；默认构建（无 `desktop` tag）`go list -deps` 不含 `github.com/amuluze/kite`、`internal/ui`、窗口绑定与用户 PTY 视图包；入口文件按 `main.go`/`cli.go`（无标签）+ `entry_headless.go`（`!desktop`）/`desktop.go`（`desktop`）互斥组织无 `main` 重定义，`desktop.go` 在主线程 `LockOSThread` 后依次 `app.NewApp()` → `NewWindow`（检查 error）→ `a.Run()`，`internal/ui` 无标签、只 import `kite/ui` 且仅被 `desktop.go` 引用；桌面构建 `CGO_ENABLED=0 go build -tags desktop ./cmd/gax` 通过，并运行 K-VET 门禁 `go run github.com/amuluze/kite/cmd/kite vet ./internal/ui` 通过（无未检查 `Engine.Post`/`Context.Post` 返回值、无后台直写 `Signal`、无跨 goroutine 传 `*ui.Node`/`*ui.Engine`、无 `Draw` 内 `Set`、无窗口状态误用进程级 `ui.Post`；K-VET 交付前该项状态为 `未执行`）；后台 goroutine 投递经目标窗口 `w.Engine().Post` 上的 `uiDelivery` 在窗口 UI 线程执行，`PostLatest` 合并槽不用于不可丢终态转换，所有投递闭包 `Seq` 单调校验；发布验收另须满足 K-BUILD 打包与 K-SOAK 稳定性门禁 |
| S11 会话目录、配置信任与资源发现 | `Runtime.List` 只读 `MetaStore` 即给出侧栏与归档页所需 `CWD / Title / EntryCount / CreatedAt`（不打开日志）；`Archive` / `Delete` 语义与 `ErrBusy` 边界成立，删除后本会话 `blobs/` 一并清理；项目配置只能收紧审批（把 `yolo` 降为 `write` 生效、试图放宽硬拒绝被拒）；损坏 `config.yml` / `models.yml` 报具体文件与行号不伪装空配置；`.env` 默认禁读且 `read` 不能绕过；Skill 同名冲突按项目 > 用户 > 内置裁决并记录来源；`Resume` 时 `CWD` 与 `Meta.CWD` 不一致仍可打开、工具用新 `CWD` 并发 `workspace_changed` 事件 |
| S12 模型目录管理、配置恢复与连接测试 | `Runtime.Providers()` 完成服务商/模型 CRUD 与全局默认设置并原子写 `models.yml`（`0600`），错误 `expectedRevision` 或外部手改文件后写返回冲突且不覆盖；写入损坏 `models.yml` 后 `View` 给出带行号的 `LoadError`、写方法全部拒绝且原文件字节不变，`Reload` 在修复后恢复；停用或删除命中全局默认时默认原子清空留空、会话已存选择不自动替换，确认弹窗用 `Impact` 统计含未打开会话的去重引用数且 CAS 过期时刷新重确认；会话 `SetModel`/`SetApprovalMode` 落盘生效后重开恢复该选择（`OpenOptions.Model` 显式覆盖优先），`Navigate` 不改选择；连接测试在缺密钥/停用/无模型时不发任何请求（`InvokedProvider=false`），正常测试 `Request` 不含任何目标会话历史与工具调用（`ToolChoice=none`、`MaxAttempts=1`）且测试前后目标会话 `history.jsonl`、用量与事件流零变化，失败原因不泄漏密钥原文；`Catalog` 修改服务商 Endpoint 后新会话用新实例、在途请求持旧实例完成 |

每条验收记录包含：`场景编号 + 平台/配置 + 期望行为 + 实际结果 + 差异原因 + 证据链接/输出 + 状态（未执行/通过/失败/不可验证）`。
