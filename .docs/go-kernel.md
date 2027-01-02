# gax Go 内核设计 v3.4（精简核心）

> **v3.4（2027-01-02）**：与 [架构设计 v5.5](architecture.md) 同步 Run 预算自动续跑——同一 Run 内的轮次、请求次数与 token 账本按窗口计量（`budgetTurnStart` / `budgetGenStart` / `budgetTokenStart`），窗口用尽且有进展时自动开启新窗口，最多 `maxAutoBudgetRenewals=16` 个自动窗口；`Turn` 等事件身份保持单调。自动续跑不重置不进展批次指纹（`no_progress` 仍按连续 3 批判定），自动窗口耗尽或无进展才报 `failed(run_budget)`。同步 [实现批次拆分 v3.2](batches.md)。

> **v3.3（2027-01-02）**：与 [架构设计 v5.4](architecture.md) 同步连接测试判定——`Catalog.TestConnection` 在 `Provider.Generate` 返回 `err==nil` 时即返回 `OK=true`（`MaxOutput=min(16, 模型上限)` 致 `StopLength` 不再误报失败）；15 秒测试超时返回 `OK=false, Reason="请求超时（15 秒）"`；`model.Error.Cause` 携带经脱敏分类的传输原因（`HTTP 5xx` 或底层网络错误，绝不直接拼进公开说明），失败原因映射为「连接被拒绝 / 域名解析失败 / 请求超时 / TLS 握手失败 / 连接被中断 / 服务端错误（HTTP N）/ 网络异常」等短句。公开签名不变。

> **v3.2（2027-01-02）**：与 [架构设计 v5.3](architecture.md) 同步 EventTool 携带结果条目——`ToolEvent` 增 `ResultEntry message.EntryID`（`Result` 非空时非空，为该结果所在历史条目的 ID），`updateCardStatus` 在协调者串行点上从 `resultsRecorded[ordinal]` 取值下发，时序与语义不变；桌面 `UnknownTargetEntry` 先取事件携带的条目、再回退 `HistSig` 反查，核实记录在 unknown 卡片出现当刻即可一次保存（此前卡片先于结果条目进入历史，窗口期内保存报「未找到待核实的工具结果」）。公开签名除新增字段外不变；K/G 编号不变，G12 说明列补记。证据见批次 §3.3.3。

> 2027-01-01：终端 rail 的渲染胶水上移——网格绘制、Kite 键名映射与 IME 表面改由 Kite 可选包 `github.com/amuluze/kite/ui/terminal`（Experimental）承担；`internal/ui` 以 `railScreen`（`terminal.Screen`，直接包住 `termhost.Snapshot`）与 `ptyDriver`（`terminal.Driver`，写 `termhost.Session`）接入，键事件经 `toTermKeyEvent` 表映射回 `internal/term` 本地 `KeyEvent`。公开签名、包清单与 K/G 编号不变，`internal/term` / `internal/termhost` 仍归 gax。同步 [架构设计 v5.1](architecture.md) §2.1/§6.5 与批次 §3.3.3 证据。2027-01-02：Kite PR #46 合入 `main` 后钉版推进为 `v1.5.4-0.20270101160347-d41d08522095`（合并提交 `d41d085220950032b773035e5d72b6161ebd3dee`）；同日 Kite PR #48（像素级目视后修复 `ui/terminal` 宽字符按格对齐、背景 / 下划线 / 删除线按连续段单矩形绘制）合入 `main` 后钉版再推进为 `v1.5.4-0.20270102020459-a3324148f4e7`（合并提交 `a3324148f4e7587e4c094606fe6c81505cfc4727`）；同日 Kite PR #49（`ui/terminal` 渲染 `Dim` / `Italic`）合入 `main` 后钉版再推进为 `v1.5.4-0.20270102024340-fda262115afa`（合并提交 `fda262115afaf7089896fbde719d9240622a2065`）；同日 Kite PR #50（`ui/terminal` 默认格宽取等宽字体实测步进、宽于单元格的回退字形缩小画入）合入 `main` 后钉版再推进为 `v1.5.4-0.20270102035040-9334b319e8b2`（合并提交 `9334b319e8b26ffc4bfab42c723256add2f33c8f`）。钉版正文以 G36 为准。

> 2027-01-01：与 [架构设计 v5.1](architecture.md) 同步用户终端退出即收起 rail 并回收工作区 PTY/会话（桌面宿主行为，不涉及公开签名与 K/G 编号）。
>
**v3.0（2027-01-01）**：拆除显式授权闸门并统一缺省审批——`session.ConfigControl` 移除 `SetWorkspaceEnabled` / `ConfirmTarget` / `ConfirmSummaryTarget`；`session.Snapshot` 移除 `WorkspaceEnabled` / `WorkspaceSavedEnabled` / `RevocationPending` / `TargetConfirmed` / `TargetChanged` / `SummaryTargetConfirmed`（保留 `WorkspaceID` / `TargetID` / `SummaryTargetID` 作为绑定与路由身份）；`journal.Meta` 移除 `WorkspaceEnabled` / `ConfirmedTargetID` / `ConfirmedSummaryTargetID`，`journal.Manifest` 移除 `DenyExecution`；审批缺省模式由 `write` 改为 `yolo`（分层 `approval_mode` 缺省与回落值），硬拒绝、`approval_floor`、`NeedsConfirm`、服务逐次确认与 `Interactive=false` 失败关闭保留；`SetModel` 不再承担目标确认（`TargetID` 仅作快照展示与出网前身份复核），摘要压缩不再经过 `target_unconfirmed` / `summary_target_unconfirmed` 闸门（目标变化仍以 `target_changed` 拒绝）；CLI 移除 `--enable-workspace` / `--confirm-target` 与 `/confirm-target` / `/confirm-summary-target`；K34/K43/K46/K55/K57 与 G31/G60/G69/G74/G85 同步改写。同步 [架构设计 v5.0](architecture.md) 与 [实现批次拆分 v3.0](batches.md)。

**v2.22（2027-01-01）**：新建会话审批档位改为分层默认 + 显式覆盖——`sdk.OpenOptions` 新增 `ApprovalMode session.ApprovalMode`（本次打开的显式选择；非法或低于下限时 `Open` 报 `ErrConflict`；新建落盘为 `Meta.ApprovalMode`，恢复仅本次生效不回写），`Runtime` 新增 `SetDefaultApprovalMode(ctx, mode) error`（原子写入用户层 `config.yml` 的 `approval_mode`，`<DataDir>/config.yml`，`DataDir` 为空时 `~/.gax/config.yml`；低于该文件 `approval_floor` 报 `ErrConflict`；`OfflineDemo` 报 `ErrUnsupported`）；`internal/coding` 的 `Config.GlobalConfig` 指定用户层路径（空为 `~/.gax/config.yml`），`loadConfig(globalPath, cwd)` 与 `ValidateProjectConfig(globalPath, cwd)` 读用户层与项目层的 `approval_floor` / `approval_mode` / `deny_paths`，`SaveGlobalApprovalMode(path, mode)` 为唯一写入口；G31 审批优先级改为 `OpenOptions.ApprovalMode` > `Meta.ApprovalMode` > 分层默认（项目只能收紧）再与下限取严，`Reload(ReloadConfig)` 让未存选择的会话跟随新默认、已存选择只被下限收紧回填，`Branch`/`Fork` 复制已存选择并继承本次覆盖。同步 [架构设计 v4.23](architecture.md) 与 [实现批次拆分 v2.23](batches.md)。

**v2.21（2027-01-01）**：模型 API 密钥改为**本地加密 SQLite 凭据库**——新增 `sdk/auth.SQLiteStore` 与 `OpenSQLiteStore(dataDir)`（`<DataDir>/gax.db`，AES-256-GCM，`<DataDir>/gax.db.key` 0600），`Store` 仅读写该库；`sdk/auth.Resolver` 移除环境变量加载与 `SystemStore` / `LookupEnv`，`env:<VAR>` 仅作为库内键名；`sdk.New` 在 `Options.Auth == nil` 时默认装配数据目录的加密 SQLite 解析器并在运行时关闭时关闭数据库；`Catalog.SaveProviderKey`、`View.KeyState`、连接测试与发现只认该凭据库（与显式注入的 `AuthResolver`），不再读取 `os.LookupEnv`。同步 [架构设计 v4.22](architecture.md) 与 [实现批次拆分 v2.22](batches.md)。

**v2.20（2027-01-01）**：`model.Catalog` 新增 `SaveProviderKey` 与 `ErrCredentialStoreUnavailable`，`ProviderPreset` 新增 `Discovery`；`sdk/model` 增加可选能力 `CredentialPresence` / `APIKeyStore`，`sdk/auth.Resolver` 实现 `HasCredential` / `SaveAPIKey`；`Catalog.View` 的 `KeyState` 识别环境变量与系统凭据库，预设表补齐内置 Endpoint、密钥变量与模型发现（含 `gemini-models-list`），密钥保存不写 `models.yml`、不改 `CatalogRevision`。同步 [架构设计 v4.21](architecture.md) 与 [实现批次拆分 v2.21](batches.md)。

**v2.19（2027-01-01）**：与 [架构设计 v4.20](architecture.md) 同步批次 3 第二个独立项首个切片——新增公开包 `sdk/auth`（`New(Options)`、`Store`、`SystemStore`、`Secret`、`ErrNotFound`、`ErrStoreUnavailable`），实现 `model.AuthResolver`；内核与 `sdk/model` 签名不变。

**v2.18（2027-01-01）**：与 [架构设计 v4.19](architecture.md) 同步批次 3 第二个独立切片——内置 `gemini` 协议工厂与 `Catalog.Protocols()` 枚举（新增 `gemini`→`Gemini`）；无公开签名或文件格式变更。

**v2.17（2027-01-01）**：与 [架构设计 v4.18](architecture.md) 同步批次 3 首个独立切片——内置 `openai-responses` 协议工厂与 `Catalog.Protocols()` 枚举（`anthropic` / `openai-compatible` / `openai-responses` / `demo` 与自定义协议）；无公开签名或文件格式变更。

**v2.16（2027-01-01）**：与 [架构设计 v4.17](architecture.md) 同步验收矩阵 v1.2（剩余 `未登记` / `未执行` 清零为 `部分`）与批次 v2.17；G01–G99 裁决与公开签名无变更。

**v2.15（2027-01-01）**：与 [架构设计 v4.16](architecture.md) 同步文档台账修复——修正适用范围的架构基线引用，同步验收证据矩阵 v1.1 与批次 v2.16；doccheck 验收矩阵守卫升级为编号测试覆盖检查；G01–G99 裁决与公开签名无变更。

**v2.14（2027-01-01）**：与 [架构设计 v4.15](architecture.md) 同步 P2 台账可信度——§8.2.1 登记 G94–G99 保留边界；`desktop.md` §8.3 的 `decided` 行统一括注并重分类（TC-04/08 → `wontfix`，TC-11/21 → `fixed`，TC-06/09/10 补实现落点）；`desktop.md` §8.4 登记稿面与应用差异清单（设计画布未回写）；新增 `.docs/acceptance-matrix.md` 与 doccheck `checkAcceptanceMatrix`；`batches.md` 补齐版本钉 `0.1.0` 与 v1.13 专项测试证据。

**v2.13（2027-01-01）**：P1 契约长尾闭合。①`Catalog.Reload` 同时重读 `models.yml.cache.json`：另一进程刷新的发现缓存经 `Reload` 收养并重建绑定（字节与缓存均未变时保留活实例与 TargetID），不再只能靠重启；②删除从未被 `sdk` 注入的 `catalog.Config.PublishRoute` 钩子，§3「路由快照联动」改为描述实际机制——`internal/catalog` 在锁内原子替换绑定表与租约并推进 Revision，会话在下一请求经 `ResolveModel` 取当前实例；③K42：每次尝试回报的用量经 `ai.CallHooks.OnAttemptUsage` 即时计入 Run 预算，重试连发不再越过 `MaxTokensPerRun`；④Headless CLI 新增 `gax models probe <provider/model>`（只读能力探测、JSON 输出、不写 `models.yml`，为 `ProbeCapabilities` 的唯一 CLI 入口）与 `--summary-model <provider/id>`（独立摘要目标，经 `/confirm-summary-target` 确认），`chat` 对非默认 `--output-format` 显式按输入错误退出而非静默忽略；⑤新增 SDK 级模型发现端到端测试 `sdk/discovery_e2e_test.go`（刷新 → 路由与目标确认 → 上下文窗口用量 → 缓存跨实例 → 能力探测）。

**v2.12（2027-01-01）**：G94–G99 按「实现机制」闭合，§5.2 限额与冷读机制全部落地（不改契约文本）。①写队列按序列化字节计量（条目行入队即编码 + 元数据信封，含在途一条），满 8 MiB 暂停新工具副作用槽与新模型请求的派发——等待只发生在 worker goroutine，ctx 与会话关闭可取消，控制面不受影响；②文本增量按 `(turn, attempt, block)` 与片段种类合并，16ms 窗口、512 字节、块 / 种类变化或非文本增量即封口，请求结束与重试交接强制 flush；C 在发布任何非 `EventMessage` 事件以及 `stop()` 捕获未完成预览之前先 flush，文本不跨边界、已发布 `Seq` 不改写；③正文热缓存 32 MiB 按字节 LRU：只逐出已确认、已定位且不在活动叶路径上的正文（含重开加载的前缀），未持久尾与活动路径常驻，超预算单对象只流式读；紧凑索引替代每次 `history.Build`，`HistoryEntry` / 分页在调用方 goroutine 经 `Reader.ReadRange` 定向回读，跨代或 ID 不符报 `ErrStale`，Navigate / Branch / Fork / Export / RecordVerification 先回填；`internal/history` 新增 `DecodeEntry`；④冷回执改为实例私有可丢弃磁盘索引 `sessions/<sid>/cold.index`（仅追加帧 + CRC32，0600，Close 删除，重开校验并截断残尾），记录精确 PromptID + 输入哈希 + 回执，`Submit` / `LookupInput` / `/command` 提交在调用方 goroutine 查询并核对完整内容，内存后端与 `OfflineDemo` 仍按配额拒绝且不建文件，`store.Backend` 新增 `SessionDir`；⑤Steer 待投递上限按目标 Run 计数（32 组 / Run）；⑥工具输出 8 MiB / 槽，超出经 Blob 路径发布为 `Artifacts` 并以显式截断标记替代，会话 32 MiB 完成缓冲在派发前预留、满时停止新派发。验收以 `internal/coding` 的 `write_queue_backpressure` / `delta_coalesce` / `history_cache` / `cold_index` / `cold_command` / `tool_output` / `steer_queue` 测试为准，证据见 [批次 §3.3.3](batches.md)。

**v2.11（2026-12-31）**：与 [架构设计 v4.12](architecture.md) 同步 P1 契约闭合。①请求快照补齐「固定基础指令块 → 项目说明（`AGENTS.md`，缺失时 `README.md` 补充，§5.2 上限截断并标来源）→ Skill 索引 → `BeforeRequest` 片段 → 会话尾部指令」，`ReloadConfig` 重读项目说明，`OfflineDemo` 不读；②`Snapshot.SkillDiagnostics` 与 `ConfigEvent.SkillDiagnostics` 暴露 Skill 解析诊断；③`CancelCompact` 不匹配 ID 返回 `ErrStale`；工具同名冲突（含内置保留名）在 `sdk.New` 返回 `ErrConflict`；Runtime 模型请求信号量默认 32 且不再静默压到 16；用户终端回滚默认统一 10000 行；④G94–G99 登记 §5.2 尚未实现的限额与冷读差异为 `open`；⑤§1.2 `Catalog` 代码块补 `RefreshDiscovery` / `ProbeCapabilities`，`Snapshot` / `ConfigEvent` / `HistoryItem` 代码块与源码对齐。以下为 v2.10 历史修订。

适用范围：`github.com/amu/gax`，Go 1.26，行为基线 [架构设计 v4.18](architecture.md)。本文规定公开 Go 类型、包依赖、goroutine 所有权、跨执行者汇合协议与持久化格式。代码块按首行路径分包，可独立做类型检查；只列影响并发、可替换性或兼容性的签名。本文为目标契约。批次 1A/1B 内存切片、公开控制面、1C 文件会话、1D 工具/Shell/作业切片、1E 模型/目录/重试/压缩切片及 1F 进程内扩展与 Headless CLI 切片已开放（精确已验范围与剩余未执行项见 [实现批次 §2.2](batches.md)、[§2.3](batches.md)、[§2.4](batches.md) 与 [§2.5](batches.md)）；批次 2 桌面切片已开放（见 [batches.md §3.3](batches.md)），其余未交付扩展方法与实现批次同步，不以空方法满足远期接口。`HistoryControl` 自 1E 起包含 `RecordVerification / Export / Compact / CancelCompact` 四个方法；普通模式默认装配文件三端口、6 个内置工具和 `internal/catalog` 实现的 `Runtime.Providers()`（`models.yml` 路径由 `Options.ModelsFile` 或 `<DataDir>/models.yml` 指定），接入 Anthropic Messages、OpenAI Chat Completions、OpenAI Responses 与 Gemini 适配器、环境变量 `AuthResolver`（或普通模式 `Options.Auth`）、`Options.Protocols` 自定义协议工厂、`internal/ai` 有限重试与 `History().Compact` 压缩；`Session.Jobs()`、`Runtime.ResolveUnknown` 已于 1D 开放；普通模式自 1F 起装配 `Options.Commands / SkillSources / Hooks`、支持 `Reload(ReloadSkills)` 与 `skill://` 读取，并实现有界热回执 + 精确冷索引与 `ManagedTool/ManagedProvider` 释放；Headless CLI `cmd/gax`（`print / chat / sessions`）已于 1F 开放；`OfflineDemo` 仍纯内存、拒绝一切触盘或外部端口与进程内扩展回调。

**v2.10（2026-12-31）**：与 [架构设计 v4.10](architecture.md) 及 [桌面设计](../DESIGN.md) v1.13 同步。①G28 落地为 gax 自研纯标准库 `internal/term`（不采用第三方终端引擎源码）；②G36 的 Kite 模块钉版推进为伪版本 `v1.5.3-0.20261230152923-4b631661e9a8`（PR #45，K-CANVAS / K-IME / K-VET / K-BUILD 已交付）；③G92 把 §1 包图/职责表与实现对齐（不存在 `internal/prompt`；`internal/agent` 仅单次调用适配；主 Loop、请求组装与工具调度在 `internal/coding`；补 `gate / skills / store / term / termhost / ui`）；④G93 登记桌面宿主增量（文档视图、工作区 `collapsed` 持久化、可拖栏宽、`AppOptions.PickDirectory`、原生红绿灯对齐、终端 rail 精简）。以下为 v2.9 历史修订。

**v2.9（2026-12-30）**：G76–G91 逐一对应 K48–K63。授权以实际绑定为准（§1、§4），数据引用须晚于对象持久化（§3、§7），进程死亡与作业终结分别取证（§5），跨端口发布与恢复有唯一可见点（§7）。历史裁决按后续修订解释；Kite 基线与门禁不变。签名可编译不等于行为已验收。

**核心决定：会话协调者独占运行状态与终态；主 Loop 独占当前执行进度；日志写者独占文件偏移与租约。三者通过带身份的值和容量受限的消息交接。进程内扩展只通过 `sdk/tool`、`sdk/model`、`sdk/extension` 与 `sdk/journal` 四类公开端口注入。**

## 0. 阅读导航

### 0.1 任务 → 最小阅读集合

| 任务 | 必读 | 按需补读 |
|------|------|----------|
| 改公开签名、装配入口或包边界 | §1、§3 | §5.1、architecture.md §1.2 |
| 改值、身份、所有权或取消语义 | §2、§3.1 | §5 |
| 改模型 / 工具 / 进程内扩展端口 | §4 | §1.1、§3 |
| 改 goroutine 汇合、限额或关停协议 | §5 | §2、§3.1 |
| 改事件、快照或重连语义 | §6 | §5.1 |
| 改 JSONL 格式、存储端口或重开修复 | §7 | §2、§8 |
| 查验收项 K01–K63 或登记契约缺口 | §8.1、§8.2 | architecture.md §9.2 |

### 0.2 阅读规则

1. 签名改动先读 §8.2 规则：行为冲突先登记 `Gxx` 再改签名，不删减行为或私加未声明字段。
2. 本文是跨包交接契约；只读任务涉及的公开签名与协议章节，不整读 `go-kernel.md`。

## 1. 包边界与装配

```mermaid
flowchart TD
    Hosts[cmd/gax Headless 默认 · desktop 标签引入 ui] --> SDK[sdk 装配根]
    EXT[进程内扩展] --> ExtPkg[sdk/extension · sdk/tool · sdk/model · sdk/journal]
    SDK --> Coding[internal/coding]
    SDK --> Adapters[internal/store · internal/jobs · internal/providers]
    SDK --> CatalogImpl[internal/catalog]
    CatalogImpl --> Model
    Coding --> Agent[internal/agent]
    Coding --> Tree[internal/history]
    Coding --> Compact[internal/compact]
    Coding --> Jobs[internal/jobs]
    Coding --> AI[internal/ai]
    Coding --> ToolsPort[sdk/tool]
    Coding --> ToolsImpl[internal/tools]
    Coding --> Shell[internal/shell]
    Coding --> Gate[internal/gate]
    Coding --> Skills[internal/skills]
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
| `sdk/model` | `ProviderBinding`、`TargetDescriptor`、`Provider`、`Request`、`ThinkingConfig`、`Delta`、`Final`、`Usage`、`Error`、`AuthResolver`、`Catalog` 接口及 `CatalogView / ProviderSpec / ModelSpec / ModelRef` 等目录值类型与 `ErrCatalog*` 哨兵错误；依赖 `context / time / errors / io / message` | 引用 `session`、具体存储或 GUI；在 `Request` 或 `Catalog` 返回值携带凭据原值 |
| `sdk/auth` | `Resolver`、`New(Options)`、`Store`、`SQLiteStore`、`OpenSQLiteStore(dataDir)`、`Secret` 与 `ErrNotFound / ErrStoreUnavailable`；本地加密 SQLite 凭据库（`<DataDir>/gax.db`，AES-256-GCM，`<DataDir>/gax.db.key` 0600）/ OAuth2 refresh_token 刷新；`HasCredential` / `SaveAPIKey` 可选能力供目录查询存在性与保存静态 API Key；依赖 `sdk/model`、标准库与纯 Go SQLite 驱动 | 引用 `internal/*`、从环境变量或系统 Keychain 加载 API 密钥、把密钥原值写入日志 / 错误 / 公开元数据、绕过 `AuthResolver` 直接注入适配器 |
| `sdk/tool` | `Registration`、`Tool`、`Depender`（可选接口）、`Effect`、`Resource`、`Invocation`、`Progress`；依赖 `message` | 引用 `internal/*`、窗口句柄或会话消息数组 |
| `sdk/journal` | `Store / Reader / Writer / Position`、`MetaStore / Manifest / Summary / Meta / MetaFilter`、`BlobStore` 与 `NewMemory()`；三端口均以 `SessionID` 寻址；生命周期守卫、删除墓碑与 Blob 清理；依赖 `message` | 判定 Run 状态；启动模型；依赖 `session` |
| `sdk/session` | `Session`（含 `Flush`）与 `Control / Inbox / Tree / Observer / Config / History / Jobs` 窄接口及值类型（含事件载荷具体类型）；依赖 `message`、`model` | 引用 `internal`、`sdk` 根包或具体存储实现 |
| `sdk/extension` | `Command`、`SkillSource`、`Hooks` 三点位类型；依赖 `message`、`model`、`session` | 持有会话可变状态写指针或绕过审批的工具执行器 |
| `sdk`（根） | 唯一装配根：`New(ctx, Options)`、`Runtime`（含 `Providers() model.Catalog`）、`OpenOptions`、`Clock`、`IDGen`；内部构造 `internal/catalog` 注入 `model.Catalog` | 导出 `internal/*` 具体类型；用全局变量记录「当前会话」 |

**内部包职责边界**：`internal/coding` 实现 `sdk/session.Session`（会话协调者，管接纳票据、Steer 队列与认领、暂存、Run 状态、审批挂起、`Revision/Seq`、历史内存索引），并持有概念上的主 Loop goroutine（`run.go`）、请求快照与系统提示/Skill 系统块组装、请求前/工具后 Hook、工具批次调度与审批裁决（`tool_exec.go` / `approval.go`）；不解析 SSE、不生成补丁 diff 字节细节、不调窗口；`internal/agent` 仅提供 `Loop.Send/Run` 单次模型调用薄适配（校验 `MaxAttempts==1`、停止原因与响应形状），不持有 Turn/Attempt 状态、不调度工具、不导入 `coding` 或 `store`；**当前实现不存在独立的 `internal/prompt` 包**（请求与 Skill 块在 `coding/run.go` / `model_request.go`，工具 Schema 在 `internal/tools.Registry.Specs`，Skill 索引在 `internal/skills`）；`internal/history` 管树索引、切点、模型投影与重开修复计划，不启动模型；`internal/store` 实现 JSONL 写者、租约、`MetaStore` 与 `BlobStore`；`internal/term` 提供纯 Go 的用户 PTY 屏幕仿真与键编码，不导入 Kite 或任何 GUI 框架（`internal/ui` 以 `railScreen` 把 `termhost.Snapshot` 交给 Kite 可选包 `kite/ui/terminal` 的视图拉取绘制，键事件经 `toTermKeyEvent` 表映射回 `term.KeyEvent` 编码；`internal/ui` 只被带 `desktop` 标签的 `cmd/gax/desktop.go` 引用）。

| 内部包 | 职责 | 允许依赖 | 构造与持有 |
|---|---|---|---|
| `internal/agent` | 单次模型调用薄适配：`Loop.Send/Run` 校验 `MaxAttempts==1`、停止原因与响应形状；不持状态、不调度工具 | `sdk/model`、`sdk/message` | `sdk` 构造 `Loop` 并作为 `coding.Config.Loop` 注入 |
| `internal/coding` | 会话协调者 C、run goroutine（概念主 Loop L）、请求与 Skill 系统块组装、Hook、工具批次调度与审批、持久化队列 | `internal/agent`、`internal/ai`、`internal/compact`、`internal/gate`、`internal/history`、`internal/jobs`、`internal/shell`、`internal/skills`、`internal/tools` 与公开 sdk 子包 | `sdk` 构造并实现 `sdk/session.Session`；`run.go` 驱动 Turn/Attempt，`tool_exec.go` 驱动工具槽 |
| `internal/ai` | 逻辑调用有限重试、退避、用量累加（流解析在 `internal/providers`） | `sdk/model` | 由 `internal/coding.generateWithRecovery` 直接调用（每请求构造 `ai.Caller`） |
| `internal/gate` | 跨会话工作区/规范路径资源预约门（整组原子授予、FIFO 公平、可取消、3×3 冲突矩阵） | `sdk/tool` | `sdk` 构造 `gate.New()` 注入 `coding.Config.Gate` |
| `internal/tools` | 工具注册/校验、6 个内置文件工具（`read/write/edit/glob/grep`；`bash` 由 coding 注册）、`Specs()` 与安全路径规则；审批与批次调度不在本包 | `sdk/tool`、`sdk/message`、`sdk/model`、`sdk/session` | `internal/coding` 在 Open 时构造 `tools.New`，工具实例随会话关闭 |
| `internal/shell` | Agent 持久 bash 管道进程与独立控制 FD 帧协议（单前台命令所有权、超时移交原进程给 jobs、新起干净前台 Shell、显式后台独立子进程） | `sdk/message` | `internal/coding` 的 `bashSession` 持有一个前台持久实例；`bash` 由 coding 注册，不经 `tool.Invocation` 传递 Shell 句柄；超时移交出的旧进程所有权转交 `internal/jobs` |
| `internal/catalog` | `models.yml` 读写与 CAS、`model.Catalog` 实现、影响预查与最小隔离 `TestConnection` | `sdk/model`、`sdk/message`、`sdk/session`、`sdk/journal` 与 `gopkg.in/yaml.v3` | 仅 `sdk` 装配根构造（注入 `MetaStore`、Provider 解析/工厂、路由快照发布回调与 `AuthResolver`），通过 `Runtime.Providers()` 暴露 `model.Catalog` 接口 |
| `internal/jobs` | 后台 Shell 作业表、输出游标、`JobID + completionSeq` 去重 | `sdk/message`、`internal/shell` | `sdk` 构造 `Manager`；`internal/coding` 持实例并接收作业信箱 |
| `internal/compact` | 累积压缩切点选择与 `coversUpTo` 单调性校验（摘要请求由 `internal/coding/compact.go` 发起） | `internal/history`、`sdk/message` | `internal/coding` 调用，不依赖 `internal/ai` |
| `internal/history` | 树索引、切点解析、模型投影、JSONL 编解码与重开修复 | `sdk/message`、`sdk/session` | `internal/coding` / `internal/compact` / `sdk` 使用 |
| `internal/store` | 文件 Store / MetaStore / BlobStore（flock 租约代次、原子写、Blob 配额） | `sdk/journal`、`sdk/message` | 仅 `sdk` 装配根构造（普通模式；OfflineDemo 用内存三端口） |
| `internal/skills` | 只读 Skill 索引（用户/项目/自定义/内置优先级与来源）、frontmatter 解析、`skill://` 正文与目录内资源读取 | `sdk/extension`、`gopkg.in/yaml.v3` | 由 `internal/coding` 在 Open/ReloadSkills 时构建原子索引，`read` 虚拟 URI 读取 |
| `internal/providers` | Anthropic / OpenAI 兼容 / OpenAI Responses / Gemini / demo 适配器 | `sdk/model`、`sdk/message` | 仅 `sdk` 构造注入，内核包不直接依赖 |
| `internal/term` | gax 自研纯标准库 VT/xterm 屏幕模型与键编码（无第三方/GUI 依赖） | 仅标准库 | `internal/termhost` 每用户终端持有一个实例；`internal/ui` 经 `toTermKeyEvent` 调用其键编码，网格经 `railScreen` 交给 `kite/ui/terminal` 视图拉取 |
| `internal/termhost` | 用户 PTY 池与 login shell 会话（`creack/pty`、后台读取、退出/重启/终止回收） | `internal/term`、`github.com/creack/pty` | `internal/ui` 的窗口级 `TerminalRail` 池（`AppOptions.Pool` 可注入测试池） |
| `internal/ui` | Kite 桌面窗口、信号绑定、会话控制器、终端 rail 控制器（PTY 会话、快照泵、`railScreen` / `ptyDriver` 适配器）、文档视图、文件夹选择/工作区状态（不带 `desktop` 标签，只 import `kite/ui` 及可选包 `kite/ui/markdown`、`kite/ui/terminal`） | `sdk`、`sdk/*`、`internal/term`、`internal/termhost`、`kite/ui`、`kite/ui/terminal` | 仅由 `cmd/gax/desktop.go` 在 `desktop` 构建引用 |

**导入图门禁与入口拆分（G36）**：`cmd/gax/main.go`（无标签）只含 `func main() { entry() }`；`cmd/gax/cli.go`（无标签）实现纯 Headless 的 `runHeadless`（`print`/`chat`/`sessions`），不导入 Kite 与 `internal/ui`；`cmd/gax/entry_headless.go`（`//go:build !desktop`）定义 `entry()`（调 `runHeadless(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)` 并 `os.Exit`）；`cmd/gax/desktop.go`（`//go:build desktop`）定义 `func init() { runtime.LockOSThread() }`（仅桌面构建锁主线程给 macOS AppKit）与 `entry()`（默认调 `runDesktop`，在主线程依次执行 Kite `app.NewApp()` → `a.NewWindow(app.Config{... TitleBarStyle: app.TitleBarHidden ...}, view)` 并检查返回 `error` → `a.Run()`；参数显式为 `print`/`chat`/`sessions` 或 `--headless` 时在创建窗口前直接转 `runHeadless`，不触碰 AppKit）。`internal/ui` 本身**不放 `desktop` 标签**、**只 import `github.com/amuluze/kite/ui` 及其可选包 `ui/markdown`、`ui/terminal`（不 import `kite/app`）**，只被 `cmd/gax/desktop.go` 引用——因此既能被 `go test ./internal/ui`（Kite `ui.NewTester` 无窗口测试）与 K-VET `go run github.com/amuluze/kite/cmd/kite vet ./internal/ui` 在无特殊标签下检查，又不会进入默认 `./cmd/gax` 依赖树。CI 校验：`go list -deps -f '{{.ImportPath}}' ./cmd/gax`（默认无标签）不含 `github.com/amuluze/kite`、窗口框架绑定与 `internal/ui`；另跑 `CGO_ENABLED=0 go build -tags desktop ./cmd/gax` 保证桌面可编译（Kite 纯 Go 无 cgo）。包依赖测试 `go list -deps` 检查公开子包不反向依赖 `internal`。

**宿主侧 `uiDelivery` 交接契约（`internal/ui` 内部接口，非公开 `sdk` API）**：`desktop.go` 把窗口的 `*ui.Engine`（来自 `w.Engine()`）注入 `internal/ui` 视图绑定器，绑定器持有 `uiDelivery` 门面。`uiDelivery` 提供三个内部方法：`PostLatest(slot SlotID, snapshot any)`（按 slot 在 `internal/ui` 内合并 `latest`、确保每 slot 至多有 1 个 `engine.Post` 闭包在途，主线程 `flush` 时应用最新完整快照）、`Post(fn func()) bool`（直通 `engine.Post` 并原样返回其 `bool`，调用方必查：Kite 中 `false` 仅表示 `Engine` 已关闭或 `fn==nil`，泵收到 `false` 即退出并释放订阅）、`Release()`（窗口 UI 主线程调用，释放该视图全部 slot，使迟到闭包变 no-op）。所有投递先核对 `(SessionID, Instance, viewEpoch)`，再按 §6 分别检查有序转换游标、消息块或终端网格版本，且只有窗口 UI 主线程允许调用 `ui.Signal.Set/Update`；禁止用进程级 `ui.Post` 投递窗口专用闭包（它会被其他窗口 `DrainPosted` 排空）。

**宿主选项与本地状态（v2.10，G93）**：`internal/ui` 的 `AppOptions.PickDirectory` 由 `cmd/gax/desktop.go` 映射为 Kite `w.OpenFile`（`AllowDirectories: true`）用于添加工作区与重新绑定；`WorkspaceEntry.Collapsed` 持久化在 `workspaces.json` 的 `collapsed` 字段；侧栏宽度（200–420，默认 264）与 rail 宽度（260–640，断点默认 400/360/300）仅保存在窗口信号中；文档视图只读取工作区根内 `README.md` / `readme.md` / `docs/README.md` / `docs/index.md`（≤1 MiB），不进入 `sdk`；`cmd/gax/trafficlights_darwin.go` 在主线程用 AppKit 标准窗口按钮对齐原生红绿灯，其他平台空操作。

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
    DataDir string // 为空时用默认 ~/.gax；默认文件存储与 ModelsFile 的路径基准
    ModelsFile string // models.yml 路径；空则取 <DataDir>/models.yml（DataDir 为空时 ~/.gax/models.yml）；目录端口固定读写此文件，不随自定义 Store 改变
    OfflineDemo bool // 自动装配内存三端口和内置 demo，不访问用户配置或凭据
    Protocols []model.ProtocolFactory // 注册协议，不按 providerID 覆盖实例

    // 存储三端口：非 OfflineDemo 且 Store == nil 时由 DataDir 构造默认文件三件套（并忽略 nil 的 Meta/Blobs，填入同源文件实现）。
    // 若显式传入 Store 而 Meta 或 Blobs 为 nil，Open 直接报 ErrUnsupported，绝不回退默认目录或按类型猜测。
    Store journal.Store
    Meta  journal.MetaStore
    Blobs journal.BlobStore

    Providers    map[string]model.ProviderBinding // providerID → 借用的实际绑定；拒绝协议保留字键，覆盖须匹配目录，不得替换内置 demo
    Tools        []tool.Registration      // 与内置工具合并；同名冲突报错并列出 Source
    Commands     []extension.Command
    SkillSources []extension.SkillSource
    Hooks        extension.Hooks
    Auth         model.AuthResolver // nil 时使用 <DataDir>/gax.db 的加密 SQLite 凭据解析器

    Clock Clock // nil 用真实系统时钟
    IDs   IDGen // nil 用 UUID/随机安全实现

    // 并发与预算限额（0 用默认表 go-kernel §5.2）
    MaxToolConcurrencyPerSession int
    MaxToolConcurrencyRuntime    int
    MaxModelRequestsPerRuntime   int
    MaxTurnsPerRun     int
    MaxGeneratesPerRun int
    MaxTokensPerRun    int64
    MaxNoProgress      int
}

type OpenOptions struct {
    CWD          string
    Resume       message.SessionID // 空 = 新建；非空只打开该身份，找不到报错，绝不自动建空会话顶替
    ReadOnly     bool
    Interactive  bool   // 宿主能否弹出审批应答；false 时需要的审批直接 ResultDenied
    Model        string // 形如 "providerID/modelID"（按第一个 "/" 分隔，providerID 不含 "/"，modelID 可含 "/"）；非空为显式指定并优先于 Meta 会话已存选择，空则按 Meta → Catalog 全局默认恢复
    SummaryModel string // 可选 providerID/modelID；空则跟随当前主模型，另选作为独立摘要目标（无需确认步骤）
    AllowedTools []string // nil = 默认全集；显式空切片 = 禁用所有模型工具；只能缩小不能扩大上级授权
    ApprovalMode session.ApprovalMode // 非空为本次打开的显式审批档位，优先于 Meta 已存选择与分层配置默认（G31）；非法或低于强制下限时 Open 报 ErrConflict。新建时作为会话选择落盘，恢复打开时仅本次生效、不回写 Meta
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
    Rebind(ctx context.Context, id message.SessionID, expectedCWD, newCWD string) error
    List(context.Context, SessionFilter) ([]SessionSummary, error) // 只读 MetaStore 的 ready 摘要，不打开日志、不取租约
    Archive(context.Context, message.SessionID, bool) error            // 置位/清除归档标记
    Delete(context.Context, message.SessionID) error                   // 仅已归档且无打开实例、无活动 Run；删除会话目录含 blobs/
    CollectBlobs(context.Context, message.SessionID) error // 仅关闭后独占清理
    ResolveUnknown(ctx context.Context, sid message.SessionID, id message.JobID, note string) error // 关闭后离线核实，无需原 CWD
    OpenSessions() []session.Session                                   // 当前进程已打开的会话句柄快照
    Providers() model.Catalog                                          // 模型目录、全局默认与连接测试端口（G30；Runtime 生命周期内有效，Close 后返回 ErrCatalogClosed）
    SetDefaultApprovalMode(context.Context, session.ApprovalMode) error // 把 approval_mode 原子写入用户层 config.yml（<DataDir>/config.yml，默认 ~/.gax/config.yml），作为未存选择会话的默认档位；非法或低于该文件 approval_floor 报 ErrConflict；不改变已打开会话；OfflineDemo 报 ErrUnsupported
    Close(context.Context) error
}
```

公开装配函数为 `sdk.New(ctx context.Context, options Options) (Runtime, error)`，在 `sdk` 根包实现并返回内部 `*runtime`（未导出类型通过接口暴露）。

**装配顺序**：校验选项与限额（先分流 OfflineDemo） → 构建时钟/IDGen → 绑定存储三件套（默认文件或显式三端口）→ 合并工具/Provider/命令/Skill/Hook 注册快照（同名冲突在 `New` 阶段报错；`models.yml` 条目由内置或显式注册的协议工厂按 `api_type` 实例化，`Options.Providers` 仅在 §1.2 校验通过后覆盖同 `providerID`）→ 建立共享 HTTP 连接池与信号量 → 返回 Runtime。任一步失败按逆序释放资源。

**离线装配（G91）**：`OfflineDemo=true` 优先于默认路径解析。直接创建同一 `journal.NewMemory()` 的三端口与内存只读目录，固定内置 `demo/offline`，不读用户目录、项目说明、环境凭据，不建锁文件或冷索引文件，不建网络路由、不启动文件工具或 Shell。显式设置 Store、Meta、Blobs（包括显式内存）、DataDir、ModelsFile、Auth、Providers、Protocols 或外部工具/命令/Skill/Hook 均在访问前拒绝，Open 只接受逻辑 CWD 和此离线模型。Clock / IDGen 可注入确定性实现；内存 Sync 只确认进程内提交，不声称断电可恢复。文件恢复、真实 Shell 或自定义端口测试走普通装配，显式临时根与离线适配器，不能借离线开关降低断言。

**历史身份与执行权限分开（G50）**：

- `ReadOnly` 要求 `Resume` 非空。按 ID 取共享生命周期守卫，仅在 ready 下按 §7.1 双读一致性协议捕获日志与 Meta，允许原目录移动、缺失或没有模型凭据；以记录的 CWD 展示，忽略传入目录，不读取项目指令、不启动 Shell/Loop、持共享删除守卫，不取写租约、不修复、不更新绑定。允许查询、订阅、导出和读可见附件，写入口返回 `ErrReadOnly`。
- 新建按 §7.1 独占预留 creating，已有会话 Open 先取共享生命周期守卫并检查 ready。除纯内存离线逻辑目录外，新建时规范化并验证目录。可写 `Resume` 先按 ID 查绑定，CWD 留空取绑定值；缺失、失效或规范化后不匹配返回 `session.ErrWorkspaceChanged`，不得静默绑定进程目录。预读校验 → `Acquire` → 在租约下重读日志、Meta 和绑定 → §7.3 校验、修复、Sync、Pending 与未决进程对账 → 重读项目配置和 Skill、应用 G31 → 组装会话与作业路由 → 发布实例。恢复历史不自动执行任何命令。打开失败不新建替代会话。
- `Runtime.Rebind` 只接受用户已确认的新有效目录。要求无打开实例，先取独占生命周期守卫，抢占同一生命周期入口和写租约（占用返回 `ErrBusy`），拒绝存在未核实进程的绑定；按已记录的 `expectedCWD` 比较旧值（旧路径可能已不存在），不匹配报 `ErrWorkspaceChanged`。校验新项目配置，以 CAS 一次更新 CWD 并清除已存会话审批选择（回落分层默认），不改历史 Header、选叶或输入。失败不启动任务。下次可写打开重新解析审批默认、工具与 Skill；只读句柄未关闭也返回 `ErrBusy`。

**G31 会话模型 / Thinking / 审批模式恢复优先级与持久化生效规则**：

- **恢复优先级**（`Open` 读取 `Meta` 后）：
  - **审批模式**：严格度 `yolo < write < always-ask`。选择按 `OpenOptions.ApprovalMode`（非空显式指定；非法或低于下限时 `Open` 报 `ErrConflict` 且不创建会话、不取租约；新建时作为会话选择落盘，恢复打开仅本次生效、不回写 `Meta`，显式 `SetApprovalMode` 后不再保留该覆盖）＞ `Meta.ApprovalMode` 合法已存选择 ＞ 分层配置默认 `approval_mode`（用户层 `<DataDir>/config.yml` 与项目层 `.gax/config.yml` 取更严者，项目层只能收紧；均未配置为 `yolo`）解析，再与 `ApprovalFloor`（用户与项目显式 `approval_floor` 及 `Config.ApprovalFloor` 中更严者，无强制约束时 `yolo`）取严。默认值仅填补缺少合法会话选择的情况，不等于强制下限，也不落盘：`Reload(ReloadConfig)` 重读默认后未存选择的会话跟随新默认，已存选择只被下限收紧；可写时回填非法或过宽的已存值，只读绝不回填且不扫描失效项目。`SetApprovalMode` 低于下限报 `ErrConflict`，重载收紧时未开始槽立即复核，不能借旧应答放宽。`Branch`/`Fork` 复制已存选择（空则保持为空）并继承本次覆盖。
  - **模型**：`OpenOptions.Model` 非空（按第一个 `/` 拆为 `providerID`、`modelID`）＞ `Meta.ModelProvider` 与 `Meta.ModelID` 同时非空的已存会话选择 ＞ `model.Catalog` 的全局默认模型（`CatalogView.DefaultModel`，亦为空表示无全局默认）。`OpenOptions.Model` 显式传入时立即作为初始选择并在打开阶段（可写打开）落盘到 `Meta`；从全局默认首次绑定也持久化 provider/model。选择本身不决定是否可发送，出网前按 §1.1 第 3 条复核实际路由。
  - **Thinking**：`Meta.ThinkingLevel` 非空 → 恢复 `ThinkingConfig{Level: Meta.ThinkingLevel, BudgetTokens: Meta.ThinkingBudgetTokens}`；为空 → 默认 `ThinkingConfig{}`（由适配器按模型默认映射并在 `Final.Notes` 说明）。
- **不可用选择不阻塞打开历史**：若恢复的 `Provider` 在 `models.yml` 中不存在、已停用、协议适配器未注册或模型不在目录内，**仍正常打开会话查看/导出历史**（`Snapshot.Model` 保留该选择供模型选择器显示不可用提示），绝不静默改选其他模型；在 C 准许新模型请求前（`Submit` 接纳执行模型请求前或发送前复核点）检查该选择可用性，不可用则本次模型请求失败并给出「所选模型已停用/移除或缺密钥，请先改选模型」原因（用户改选后可 `Continue` 续跑），不自动切到默认模型。
- **单飞提交（G42）**：C 按接收顺序登记字段操作、前置条件、任务号与容量 1 的回复槽，不把含前序未成功字段的整份 Meta 排队。每次只派一个任务，从最新**已确认** Meta 重新应用队首意图、验证字段修订和日志水位，以最新 `MetaCASRevision` 执行 `SaveMeta`。成功回执在 C 同一串行点替换已确认值、对配置操作推进 `ConfigRevision`、发事件并回包；在此之前开始的 `Generate` 用旧配置。普通失败丢弃该意图，不推进生效版本；独立意图重算，依赖失败结果的意图报 `ErrConflict`，不可把旧失败值带入下一写。草稿、暂存与取回、配置、选叶、归档、关闭共用此规则；打开实例的归档请求也经 C，未打开时取独占租约。`pendingNav` 不阻止排队不冲突的字段操作。
- **不确定提交**：调用方 ctx 仅取消等待；执行器若遇 rename 后报错、超时或 CAS 冲突，阻止后继写，租约内重读核对任务预期的版本、全部目标字段与代次。目标已发布则补做持久化确认后按成功处理；仍是旧值则按失败处理；无法确定或发现第三种值则停写并报告 `SaveErr`，保留未保存输入待明确恢复，不自作主张覆盖。关闭时最后一写也按最新确认状态重算。

**路由信任与审批裁决（G60、G69、G76；v3.0 收敛）**：

1. `WorkspaceID` 绑定规范路径与目录文件身份。使用替换或失效目录的可写 `Resume` 与 `Rebind` 报 `ErrWorkspaceChanged` 并要求显式重绑；v3.0 起没有每会话启用/撤销状态，`WorkspaceEnabled` / `WorkspaceSavedEnabled` / `RevocationPending` / `Manifest.DenyExecution` 字段已移除，只读与过往数据仍可按 ID 寻址。
2. 硬拒绝对所有模式生效，包括 `yolo`。无工作区启用检查，非读工具直接按强制审批下限、当前模式与 `NeedsConfirm` 裁决；`Interactive=false` 时需确认的调用失败关闭，`yolo` 不改变应答能力。`read/glob/grep`、项目说明、Skill 与内置编辑工具共用规范路径与敏感文件规则，包括路径别名、遍历、差异及错误片段；`.env` 默认禁读。执行前重验路径、冻结参数和声明水位。
3. **实际外发目标（G76）**：工厂及借用实例均交付 `model.ProviderBinding`。被选实例对每个可路由模型声明实际 `TargetDescriptor`，由装配根冻结，核对实际 provider/model、协议、规范端点、凭据来源、持久路由世代与当前目录。不得用目录元数据为未声明的实例推定目的地。任一缺失、重复或不符即拒绝发布（初装失败、更新保留旧可诊断路由但不得发送到已失效目标），不自动切换或退回工厂。`TargetID` 由装配根按上述非秘密身份生成，不能来自密钥或调用者指定；换址、换来源、换协议、删后重建或世代变化即产生不同 `TargetID`。`CatalogProvider.Models[].TargetID`、`Snapshot.TargetID` 与 `SummaryTargetID` 同源；禁止按名称、`APIType` 或自报离线放行自定义实例。
4. `SetModel` 只接受 provider/model 选择并按 G42 落盘 `ModelProvider/ModelID`（忽略传入的 `ModelSelection.TargetID`，仅快照展示当前派生 ID）。`OpenOptions.SummaryModel` 非空且与主模型不同时，`Snapshot.SummaryTargetID` 记录其派生身份，无需任何确认步骤或持久许可字段。重绑清除已存 `ApprovalMode`（回落分层默认）；`Branch`/`Fork` 按 G31 复制已存选择（空保持为空）。
5. 每个逻辑请求固定一个绑定与实例引用；每次实际出网前复核目标、凭据来源及当前目录（不再存在独立授权状态），退避或重试中有变即止，不向新旧任一目标重试；目标变化的压缩请求以 `target_changed` 拒绝。向 `AuthResolver` 传本次冻结描述而非再按名称查找，来源不符拒绝发送，禁止未经确认的跨目的地重定向；在途请求继续持原引用到结束。进程内 Provider 是可信代码：声明与一致性校验约束装配，不声称能观测或阻挡任意自定义 Go 实现另行联网。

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
    ErrCredentialStoreUnavailable = errors.New("model catalog: credential store unavailable")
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
    APIType  string // "anthropic" | "openai-compatible" | "openai-responses" | "gemini" | "demo" | 已注册协议类型；更新时不可改 APIType
    Endpoint string // demo 必须为空；其余须为 http:// 或 https:// URL（更新时校验）
    EnvVar   string // 密钥环境变量名；空 = 无需密钥；非空须匹配 ^[A-Za-z_][A-Za-z0-9_]*$；绝不存密钥原值
    Enabled  bool   // 新建固定按 true 落盘；更新时忽略本字段保留原值，启停一律用 SetProviderEnabled
    Discovery string // 可选模型发现方式："" | "openai-models-list" | "anthropic-models-list" | "gemini-models-list" | "ollama"
}
type ModelSpec struct {
    TargetID string // 只读解析值，SaveModel 不得用它指定或覆盖绑定身份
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
type ProtocolInfo struct{ APIType, DisplayName string } // 接口类型下拉选项（内置 anthropic→Anthropic、openai-compatible→OpenAI 兼容、openai-responses→OpenAI Responses、gemini→Gemini、demo→Demo，以及已注册自定义协议）
// 只包含可核对的非秘密身份。CredentialSource 如 env:NAME、acct:LABEL 或 none。
type TargetDescriptor struct {
    Provider, Model, Protocol string
    Endpoint, CredentialSource, Generation string
}
type ProviderBinding struct {
    Provider Provider
    Targets  []TargetDescriptor // 目录每个模型恰一项，发布前复制冻结
}
type ProtocolFactory struct {
    Info ProtocolInfo
    New func(context.Context, ProviderSpec, []TargetDescriptor, AuthResolver) (ProviderBinding, error)
}
type ProviderPreset struct {
    PresetID        string
    GroupLabel      string // 分组标签："官方 API" / "网关" / "本地" / "离线" / "自定义"
    DisplayName     string
    SuggestedID     string // 建议 providerID（冲突时 SaveProvider 加 -2 等后缀）
    APIType         string
    DefaultEndpoint string // 空串表示预设未登记 Endpoint，由用户在输入框填写
    EnvVar          string // 默认密钥环境变量名；空串 = 无需密钥（如 Ollama / Demo）
    Discovery       string // 内置模型发现方式："" | "openai-models-list" | "anthropic-models-list" | "gemini-models-list" | "ollama"
    LockedAPIType   bool   // 内建预设为 true（弹窗锁定类型下拉），自定义为 false
    Models          []ModelSpec // 预填候选模型目录供下拉选择；不限制用户自由输入目录外模型 ID
}
// ImpactToken 是不透明的确认凭据，不得用目录版本代替。
type ImpactToken string
type CatalogImpact struct {
    Token           ImpactToken
    Revision        CatalogRevision // 目录版本，仅展示与诊断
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
    Reload(context.Context) (CatalogView, error) // 重读磁盘 models.yml 与发现缓存 models.yml.cache.json：成功则刷新缓存指纹、原子替换路由绑定并推进 Revision，失败更新 LoadError 返回视图（err 为 nil）
    Protocols() []ProtocolInfo                   // 接口类型下拉动态来源
    Presets() []ProviderPreset                   // 内建静态预设表（不联网拉取远端模型列表）
    SaveProvider(ctx context.Context, spec ProviderSpec, expectedRevision CatalogRevision) (CatalogRevision, error)
    SetProviderEnabled(ctx context.Context, providerID string, enabled bool, expectedRevision CatalogRevision) (CatalogRevision, error)
    RemoveProvider(ctx context.Context, providerID string, token ImpactToken) (CatalogRevision, error)
    SaveModel(ctx context.Context, providerID string, m ModelSpec, expectedRevision CatalogRevision) (CatalogRevision, error)
    RemoveModel(ctx context.Context, ref ModelRef, token ImpactToken) (CatalogRevision, error)
    SetDefaultModel(ctx context.Context, ref ModelRef, expectedRevision CatalogRevision) (CatalogRevision, error)
    Impact(ctx context.Context, ref ModelRef) (CatalogImpact, error)
    TestConnection(ctx context.Context, providerID, modelID string) (ConnectionTestResult, error)
    SaveProviderKey(ctx context.Context, providerID, apiKey string) error // 将静态 API Key 保存到该服务商凭据源对应的凭据库；不写 models.yml、不改 CatalogRevision
    RefreshDiscovery(ctx context.Context, providerID string) (CatalogView, error)      // 刷新一个或全部（providerID 空）发现配置服务商的模型与能力，写入缓存并发布目录视图
    ProbeCapabilities(ctx context.Context, providerID, modelID string) (ModelCapabilities, error) // 只读探测单个模型能力并写入有效视图缓存，不修改 models.yml
}
```

- **文件格式、权限与原子写**：`models.yml` 用 `gopkg.in/yaml.v3`（带 `KnownFields` 严格字段校验，未知键报错并给行号）读写，结构含 `version: 1`、`default_model`（`provider`/`model` 或空）与 `providers` 列表（`id / name / api_type / endpoint / env_var / enabled` 与内嵌 `models`：`model_id / name / context_window / max_output / thinking_levels?`，另由目录维护 `target_generation` 作为非秘密世代值）。每次写先用临时文件 + fsync + rename + 目录 fsync 原子替换（父目录以 `0700` 创建，文件权限 `0600`），发布前失败不动原件和内存；rename 后同步结果不明时先阻止继续写，锁内核对文件并补同步，无法确认则报告错误并要求 Reload。解析用 `yaml.Node` 定位首个错误行/列写入 `CatalogFileError`。
- **并发与冲突（G46）**：同一规范化 `ModelsFile` 共用进程内锁与不随 rename 更换的 `<ModelsFile>.lock`（默认 `models.yml.lock`）独占锁。所有参与者按「生命周期守卫 → 会话写租约（如需）→ 目录锁」顺序；持目录锁不等待 C、不获取会话租约、不运行扩展。文件后端的引用变更（包括新建、显式选择、默认首次绑定、复制发布、删除）在同一锁域内发布 Meta 与不可变引用索引；内存后端用同源互斥区。未提供共享协调能力的独立后端只承诺本 Runtime 的一致性。首次文件不存在视为合法空目录，`Revision=1`；写与成功 `Reload` 各增 1。普通写核对 `expectedRevision`，删除从确认令牌取版本。锁内重读文件 SHA-256 与加载指纹比较，发布前再次核对；不符 `ErrCatalogConflict`，不覆盖。外部编辑器不遵守该锁时，指纹只能发现已发生的变化，不能承诺最后一次检查与 rename 间的原子 CAS。
- **影响确认**：`Impact` 在同一锁域取得当前目录与引用集合，文件后端以 ready 中包括归档的持久选择为准，合并本 Runtime 已发布的打开实例选择，按 SessionID 去重排序（不把已替换的旧 Meta 和新值并集计数）。`Token` 绑定目标类型与 ID、目录版本、文件指纹、完整排序 ID 集合和默认模型，不用标题样本或计数代替。`Remove*` 在持锁提交点按相同规则重算；令牌缺失、目标不匹配或集合变化（含等量换人）均返回 `ErrCatalogConflict`，须刷新并重新确认。校验通过后才发布目录；等锁的显式选择提交前复核目标仍可用。目录锁不跨用户确认期持有。
- **损坏拒绝写与重试**：`View` 在内存已加载失败状态下返回 `LoadError`（`Providers` 为空，UI 据此渲染 `pg-settings-model-error` 而不显示成「还没有添加服务商」）；`Reload` 重新读盘（即错误页「重试」按钮动作），成功后清空 `LoadError` 并发布新 Provider 路由快照。`LoadError != nil` 时调用任何写方法一律返回 `ErrCatalogCorrupt`，**绝不覆盖用户损坏的原文件**。`View` 中 `KeyState` 只做非网络密钥存在性检查：`EnvVar==""` 或 `APIType=="demo"` 为 `KeyNotRequired`；否则仅当注入的 `AuthResolver` 实现 `CredentialPresence` 且对 `model.CredentialSourceForEnv(EnvVar)`（库内键名，历史格式 `env:<VAR>`）报告存在时为 `KeySet`，其余为 `KeyMissing`；不读取任何环境变量，永不返回密钥原值。
- **保存服务商密钥（`SaveProviderKey`）**：仅当服务商存在、未损坏、未关闭、`EnvVar!=""` 且 `APIType!="demo"`，且注入的 `AuthResolver` 实现 `APIKeyStore` 时执行；校验 API Key 非空、无控制字符且长度 ≤8192，按 `model.CredentialSourceForEnv(EnvVar)`（库内键名 `env:<VAR>`，不再表示读取环境变量）加密写入凭据库，绝不写入 `models.yml`，也不推进 `CatalogRevision`。凭据库缺能力或写入失败统一返回 `ErrCredentialStoreUnavailable`，错误文本不含密钥原值。保存成功后无需重启，后续 `View` 的 `KeyState`、连接测试、发现与请求解析立即使用该凭据；环境变量不再参与加载或覆盖。
- **校验规则**：`SaveProvider` 新建生成/校验 `ID` 唯一；`APIType` 必须在 `Protocols()` 已注册协议类型内；非 `demo` 校验 `Endpoint` 为 `http(s)://`，`demo` 强制 `Endpoint=""`、`EnvVar=""`；`EnvVar` 非空仅校验为合法凭据标识（历史字段名，字母/数字/下划线且不以数字开头，绝不从环境变量读取）；更新时禁止改 `ID` 与 `APIType`、不改 `Enabled`。`SaveModel` 在目标服务商内按 `ModelID` upsert（改 `Name/ContextWindow/MaxOutput/ThinkingLevels`）；`SaveProvider` 更新不改该服务商现有 `Models` 列表。`SetDefaultModel` 要求 `ref` 目标存在且 `Provider.Enabled==true` 且 `KeyState != KeyMissing`（与 `DESIGN.md`「缺密钥时单选环禁用」「停用不能设为默认」一致）；`ref` 两字段均空表示显式清空全局默认。
- **停用与删除的全局默认联动**：`SetProviderEnabled(false)`、`RemoveProvider`、`RemoveModel` 若命中当前全局默认模型所在服务商/模型（停用按整个服务商判定），在同一次原子写里把全局默认清空（`ModelRef{}`）——不做隐式自动替换默认模型。会话已保存的 `ModelProvider/ModelID` **不改动**，下次请求前按 §1.1 G31 规则提示改选。`CatalogImpact` 预查合并去重统计引用目标（`Model` 非空精确匹配模型，否则匹配整 `Provider`）的会话：同锁域内的 `MetaStore.ListMeta` 轻量摘要 与已发布打开实例索引，按上一规则取最新生效选择。
- **模型发现**：`ProviderSpec.Discovery` 支持 `""` / `openai-models-list` / `anthropic-models-list` / `gemini-models-list` / `ollama`；`gemini-models-list` 以 `x-goog-api-key`（`bearer` 用 Authorization）访问 `<endpoint>/models`，解析 `models[]`（去掉 `models/` 前缀、过滤不支持 `generateContent` 的行、分页 `nextPageToken`，`inputTokenLimit`/`outputTokenLimit` 映射上下文与输出上限）；密钥只从注入的 `AuthResolver` / 加密 SQLite 凭据库解析，不再回退 `os.LookupEnv`；内置预设自带对应发现方式，保存 API Key 后由设置页自动触发刷新。
- **路由快照联动**：`models.yml` 每次成功写入或 `Reload` 成功后，`internal/catalog` 在锁内原子替换绑定表与租约并推进 Revision（`sdk` 不注入额外发布函数；会话在下一请求经 `ResolveModel` 取当前实例）（按 `api_type` 选协议工厂重建实例；`Options.Providers` 中同 `providerID` 借用绑定也须按 G76 重验，不能继承不匹配的新配置；未注册 `api_type` 的服务商条目标记为不可用而不 panic）。路由发布不代表用户已批准变更后的数据目标。新打开会话立即用新快照；已打开会话在下一请求解析 Provider 时按当前已生效的 `(ModelProvider, ModelID)` 从新快照取实例——在途 `Generate` 继续持有旧实例指针不受影响。`Session.Config().Reload(ReloadConfig)` 与 `Catalog.Reload` 共用同一重读与路由发布函数（`ReloadConfig` 同时重读 `config.yml` 项目/全局收紧配置）。此路由表更新只替换 `Provider` 实例与配置快照，不改变 Go 接口与进程内扩展注册表，不属于被禁止的「运行中热替换 Go 扩展代码」。
- **连接测试契约（`TestConnection`）**：
  1. 前置拦截：Runtime 已关闭返回 `ErrCatalogClosed`；`providerID` 不存在返回 `ErrCatalogNotFound`；服务商无模型且未给有效 `modelID`（或 `modelID` 不在服务商模型列表中）→ 不调用 Provider，返回 `OK=false, InvokedProvider=false, Reason="没有可测试的模型…"`（参数级明显错误如服务商不存在直接返回 Go `ErrCatalogNotFound`）；服务商 `Enabled=false` → 返回 `OK=false, InvokedProvider=false, Attempts=0, Reason="服务商已停用"`；`KeyState==KeyMissing` → **不发任何网络请求**，直接返回 `OK=false, InvokedProvider=false, Attempts=0, Reason="缺密钥：尚未保存 API 密钥"`。
  2. Provider 解析与 `demo`：按正式会话同一解析路径取 `Provider`（取通过校验的同一绑定，含注册协议工厂或借用实例；核对实际目标后按需认证）。`demo` 服务商本地直接调用一次离线 `Generate`（确定性 Provider 不出网，`Attempts=0`）成功返回 `OK=true, InvokedProvider=true, Attempts=0`。
  3. 最小隔离请求：直接调用 `Provider.Generate`（**不创建 Session、不经过 `internal/coding`、不读写 `history.jsonl`、不发 `Observer` 事件、不产生 `RunResult`、不累计任何 `Snapshot.Usage` 或会话用量**），`Request` 固定为：`Model=modelID`（`modelID` 为空时取该服务商 `Models[0].ModelID`）、`MaxOutput=min(16, 模型上限)`、`MaxAttempts=1`、`Attempt=1`、`Deadline=now+15s`（`ConnectionTestTimeout`）、`Thinking=ThinkingConfig{Level:"off"}`、`Tools=nil`、`ToolChoice=ToolChoice{Mode:"none"}`（禁工具调用防副作用）、`History` 仅含 **1 条固定测试 user 文本消息**（如 `"ping"`），**绝不携带任何会话历史、项目 AGENTS.md、Skill 索引或附件**。调用前后以 `Clock` 计量 `Latency`。
  4. 并发额度与结果脱敏：调用计入 Runtime `MaxModelRequestsPerRuntime` 信号量（带 `ctx` 等待，不占 C）；`ctx` 取消立即中止读取（`ErrorUnsafeReplay` 若 `ctx.Err()!=nil` 按取消语义返回 `OK=false, Reason="已取消"`）。成功（`err==nil`；`StopLength` 截断视为端点可用，不要求 `StopEnd`）返回 `OK=true, Reason=""`；测试超时返回 `OK=false, Reason="请求超时（15 秒）"`，其余失败原因取 `model.Error.Category` 映射的可读短句与脱敏传输短句（如「连接被拒绝」「域名解析失败」「服务端错误（HTTP N）」「网络异常」，不泄漏凭据、完整请求体或凭据库内容），UI 直接渲染「连接失败：<Reason>」并保留说明行密钥状态 chip。

**协议工厂（G63）**：注册表按 `Info.APIType` 唯一合并 `Options.Protocols` 和内置协议；空键、重名、缺工厂或试图覆盖保留字在 `sdk.New` 拒绝。`Protocols()` 按稳定顺序枚举，创建、保存、重载与测试共用解析器；先校验协议，再应用 `Options.Providers` 的实例覆盖（借用，不产生新的协议类型）。工厂在锁外接收目录预期的逐模型描述，返回绑定所持实例真实采用的描述，在发布前与预期逐项比较；凭据解析器也绑定同一来源。工厂在锁外以冻结规格构造候选，提交前复核版本与指纹，失败不发布，释放未采用的新实例。`target_generation` 缺失时新建世代，可写目录保存时固化；若只读且无稳定世代则既有确认不能跨进程复用。文件键只用上述 snake_case，未知键、camelCase 别名均拒绝；`TargetID` 不写作用户配置。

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
    TargetID string // 含路由世代；缺失或变化不得转发旧私有块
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
    Images []Attachment // 仅经授权的模型可见工具图片，原始证据不可隐式提升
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
            v.Images = append([]Attachment(nil), v.Images...)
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

type InputID string // 每次接纳分配，全会话跨实例唯一；不同于调用方的 PromptID

type PendingRecord struct {
    InputID InputID
    Prompt  PromptID
    Order   uint64
    Text    string
    Files   []Blob
}

type StagedInput struct {
    InputID InputID // 稳定定位；OriginPromptID 仅作追溯
    OriginPromptID PromptID
    Text           string
    Files          []Blob
    Revision       uint64 // 暂存项自身修订，撤回后更新防旧操作覆盖
}

// 取回凭据与输入一起持久化，旧 Run 退出不删除。
type RestoreBatch struct {
    ID    string
    Items []StagedInput // 原顺序，含来源 ID 与附件
}

type DraftState struct {
    Text     string
    Files    []Blob
    Revision uint64 // 草稿自身修订；Inbox.SaveDraft 返回新值，Submit 只清除已提交版本的草稿
}
```

- **构造校验与 JSON 保真**：`Message.Parts` 只接受上述 5 种非空值类型；适配器与历史编码器在边界拒绝未定义实现。工具 `Arguments` 保留原始 JSON 数值精度（用 `json.Decoder` + `UseNumber` 或原始 token 透传，禁止经 `float64` 中转丢失大整数）。
- **`Opaque` 三处规则（硬性）**：①本地 `history.jsonl` 持久化为独立内容块 `{type:"opaque", scope:{...}, kind:..., data:"<base64>"}`；②进入 `model.Request` 前只交给 `Scope` 及其非空 `TargetID` 完全匹配当前实际绑定（含模型、来源与世代）的适配器，跨模型/跨 Provider 一律剥离并按新协议重编码可见正文；③不进入诊断日志、普通 `Observer` 事件载荷与 `HistoryPage` 展示序列化（`Observer` 事件传文本预览，历史记录器在协调者内部单独写含 `Opaque` 的完整条目），分享导出剥离；显式备份或救援须在清单中披露实际包含的私有块。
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
    DraftRevision *uint64 // nil 不清草稿；非 nil 仅清除本次提交版本
    ID             message.PromptID // 必填，调用方生成；重新提交暂存项必须换新 ID
    Route          Route
    Target         message.RunID    // Steer 运行中必填目标 Run；过期或与活动 Run 不符拒绝，不降级为新 Prompt
    Text           string
    Files          []message.Blob
    OriginInputID message.InputID // 暂存重发用原项的稳定身份；本次接纳分配新的 InputID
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
    Reason      string // Rejected / Failed 时给机器可读原因码 + 可展示说明，如 "run_active_use_steer"
    FollowUp    message.PromptID // 本地命令返回 NextPrompt 时由协调者代为提交的新输入 ID；无则为空
}

type StopPolicy uint8
const (
    Interrupt StopPolicy = iota + 1 // 停止当前 Run；未提交的模型输入 移入暂存
    Withdraw                        // 停止当前 Run；可撤回的未提交模型输入 汇总到 StopResult.Restored
)
type StopResult struct {
    RestoreID string // 有可取回内容时非空；与 Snapshot.Restores 对应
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
    CancelAdmission(context.Context, message.PromptID) error // 先于 Accepted/Queued 的取消，不接受 RunID
    Submit(context.Context, Input) (Receipt, error)
    Abort(context.Context, message.RunID, StopPolicy) (StopResult, error)
    Respond(context.Context, Response) error
    LookupInput(context.Context, message.PromptID) (Receipt, error)
    WaitRun(context.Context, message.RunID) (RunResult, error)
    WaitForSettled(context.Context) (Cursor, error) // 返回 settled 事件的观察游标
}

type RestoreResolution struct {
    ToStaged bool               // true 时不改草稿；false 时提交用户确认的合并结果
    Draft    message.DraftState // Revision 是合并前读到的草稿修订
}

// Inbox：仅取消未认领项；ResolveRestore 一次性转入暂存或经确认合并草稿。
type Inbox interface {
    ResolveRestore(ctx context.Context, id string, resolution RestoreResolution) error
    CancelInput(ctx context.Context, id message.PromptID, toStaged bool) error // 仅未认领 Steer；toStaged=false 直接移除
    RemoveStaged(context.Context, message.InputID) error // 同实例与重开后均按持久身份操作
    SaveDraft(context.Context, message.DraftState) (uint64, error)            // 持久化草稿到 MetaStore，返回新修订
}

type Cut struct {
    View  ViewID // 来自观察快照；写操作拒绝任何字段漂移
    Entry message.EntryID
}
type DraftDecision struct {
    ExpectedRevision uint64
    Action string // preserve | stage | replace，空值不构成同意
}
type Draft struct {
    Text  string
    Files []message.Blob
}
type Tree interface {
    Navigate(context.Context, Cut, DraftDecision) (Draft, error)
    Branch(context.Context, Cut) (Session, Draft, error)
    Fork(context.Context, *Cut) (Session, error)
}

type ConfigRevision uint64
type ModelSelection struct{ Provider, Model, TargetID string }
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
    OperationID string // 手动压缩必填，调用方生成，实例内不复用
    Run    message.RunID // 可空：指定在何上下文执行；空则由会话决定
    Reason string
}
type CompactReceipt struct {
    Entry    message.EntryID // 实际写入的 compaction 条目；无收益未写入时为空
    Revision uint64
    Written  bool   // false 表示无收益或已有更新压缩，未产生新条目
    Reason   string
}
type SavePoint struct {
    View ViewID
    Synced uint64
    MetaCASRevision uint64
}
type ExportRequest struct {
    Mode string // 空同 share；backup / rescue 须用户明确选择
    IncludeBlobs bool // share 禁用；backup 必选；rescue 记录缺项
    TargetDir string // 必须为独立新目录，不得覆盖源或指向其子目录
}
type ExportResult struct {
    Entries int
    ContainsOpaque bool
    Lossy []string // 剔除内容、丢失条目、缺失对象与未确认水位
    Point SavePoint
}

type Verification struct {
    ID         string          // 会话内幂等键
    Target     message.EntryID // 原 unknown 工具结果，不是 CallID
    Conclusion string          // applied / not_applied / partial
    Text       string
}
type HistoryControl interface {
    RecordVerification(context.Context, Verification) (message.EntryID, error)
    CancelCompact(ctx context.Context, id string) error
    Compact(context.Context, CompactRequest) (CompactReceipt, error)
    Export(context.Context, ExportRequest) (ExportResult, error)
}

type JobState string
const (
    JobStarting JobState = "starting"
    JobUnknown JobState = "unknown" // 未能确认退出，不表示仍在运行或已终止
    JobResolved JobState = "resolved" // 已明确核实，不改写原始状态
    JobRunning   JobState = "running"
    JobCompleted JobState = "completed"
    JobFailed    JobState = "failed"
    JobCanceled  JobState = "canceled"
)
type JobSummary struct {
    WorkspaceID string
    NeedsReview bool // 不能根据 PID 猜测执行或退出情况
    Service      bool // 显式授权的常驻服务，不计入 Run 等待集合
    OriginRun    message.RunID
    ID           message.JobID
    State        JobState
    Command      string // 脱敏后的命令摘要（展示用截断）
    OriginLeaf   message.EntryID
    StartedAt    time.Time
    ExitCode     *int
}
type JobOutput struct {
    From uint64
    Truncated bool
    Cursor  uint64 // 下次读取传入的游标（字节偏移）
    Text    string
    EOF     bool
    FullRef *message.Blob // 完整输出溢出对象引用（若有）
}
type JobControl interface {
    ResolveUnknown(ctx context.Context, id message.JobID, note string) error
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
type ViewID struct {
    Instance, Generation string
    PathEpoch, Revision  uint64
    Leaf                 message.EntryID
}
type Stamp struct {
    View ViewID
    Session  message.SessionID
    At       Cursor
    // At.Instance 必须等于 View.Instance，路径代次取 View.PathEpoch。
    Run      message.RunID
    Prompt   message.PromptID
    Turn     uint64
    Attempt  uint64
    Batch    uint64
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
    Admitting []message.PromptID // 已预占但尚无接纳决定，含首个 Prompt
    View            ViewID // 与 Stamp.View 在同一串行点捕获
    WorkspaceID     string
    SummaryTargetID string
    ApprovalFloor   ApprovalMode
    TargetID        string
    CompactID       string
    FailedStreams   []StreamPreview // 未完成预览，仅当前实例
    PendingJobs     []message.EntryID // 已记录、主请求尚未确认的作业结果
    CWD            string
    ReadOnly       bool
    Model          ModelSelection
    Thinking       model.ThinkingConfig
    ApprovalMode   ApprovalMode
    ConfigRevision ConfigRevision
    SkillDiagnostics []string // Skill 索引解析诊断（来源: 路径: 错误）；无诊断为 nil
    Draft          message.DraftState
    Restores       []message.RestoreBatch
    Streams        []StreamPreview
    SaveErr        string
    Compacting     bool
    Stamp    Stamp
    Leaf     message.EntryID
    Revision, Verified, Written, Synced uint64
    State    RunState
    LastRun  *RunResult
    Active   []Card
    Pending   []PendingInput
    Staged    []message.StagedInput
    Questions []Interaction // 当前仍有效的待答审批
    Jobs      []JobSummary  // 本会话后台 Shell 作业快照（与 Jobs().List 同源，供重连补齐）
    Context   ContextUsage
    Usage     model.Usage   // 按 Attempt 去重累计的会话用量；未知项为 nil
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
    // ResultEntry 是 Result 所在历史条目的 ID（Result 非空时非空）：核实记录
    // （RecordVerification）的目标，UI 无需等结果条目进入 HistoryPage 再反查。
    ResultEntry message.EntryID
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
    Original EventKind
    Entry    message.EntryID // 历史型事件；空则按 Snapshot 恢复当前状态
}
func (ReferenceEvent) eventPayload() {}
type HistoryEvent struct { // EventHistory
    EntryID, ParentID message.EntryID
    Type     string // "message" | "job" | "compaction" | "meta_change" | "note" | "exec_start"
    Revision uint64
    Written  uint64
    Verified uint64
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
func (ConfigEvent) eventPayload()      {}
func (InboxEvent) eventPayload()       {}
func (ViewEvent) eventPayload()        {}
type Subscription interface {
    Next(context.Context) (Event, error) // 只允许单消费者调用；Close 解除阻塞
    Close() error
}
type HistoryItem struct {
    InputID message.InputID // 仅真实用户输入有值
    At time.Time // 日志时间戳，不用于推断拓扑
    EvidenceTarget message.EntryID // 私有迟到证据指向的唯一原结果
    Verification *Verification // 仅核实 note 非空，目标由 Target 决定
    Advance bool
    Batch   uint64
    Ordinal int // 仅工具结果有意义
    CanNavigate, CanBranch, CanFork bool // 对捕获前缀的结构校验结果；提交时重验
    ID       message.EntryID
    ParentID message.EntryID
    Type     string           // "message" | "job" | "compaction" | "meta_change" | "note" | "exec_start"
    Message  *message.Message // 展示投影（已剥离 Opaque）；非消息条目可为空并用 Summary 描述
    Summary  string
    Command  string // 仅 source=command 的本地命令记录原文（含 / 与参数）
    Synthetic bool // 崩溃修复补齐的 unknown 工具结果
    Source string
    ModelVisible bool
    JobID message.JobID
    ExitCode *int
    CoversUpTo message.EntryID // compaction 覆盖的最后一条路径条目
    Children int  // 子节点数；>1 即分支点（Branch / Fork 选择器据此标出可切点）
    OnPath   bool // 是否在当前叶回溯链上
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
    Flush(context.Context) (SavePoint, error) // 不关闭会话，不等待未来工作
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

`PutAttachment` 限制单件大小（如 20 MiB）与内容类型，仅在 `BlobStore.Put` 完成 §7.1 的耐久发布后才返回引用；`OpenAttachment` 校验该 `Blob` 在本会话可见引用集合内，调用方负责关闭返回流。

### 3.1 方法生效点与错误契约

| 入口 | 生效与返回 | 竞态与边界 |
|---|---|---|
| `Submit` | 按下文预占票据并持久交接后才接纳模型文本。首回执含身份、`Disposition` 与 `Outcome=OutcomePending`（`Rejected` 回执 `Outcome=OutcomeRejected`），`Handled` 本地命令若同步完成则回执即 `OutcomeDelivered`；其余最终结果经 `input` 事件与 `LookupInput` 返回 | `Route` 非法或 `Prompt` 在运行中提交拒绝（`run_active_use_steer`）；`Steer` 的 `Target` 非活动 Run 拒绝。`Continue=true` 仅空闲且历史非空时接受（否则 `Rejected`，原因 `run_active` / `empty_history`），只写一条不进模型的 `note` 记录续跑原因。`pendingNav` 在途期间，任何启动新 Run 的提交（`Prompt`、空闲 `Steer`、`Continue=true`）均以 `Rejected` 拒绝且 `Reason="nav_in_progress"`。带 `OriginInputID` 的提交被接纳时原子移除对应暂存项。命中 `extension.Command` 时在 worker goroutine 执行（运行中同样按命令处理、不进 Steer 队列），同 ID 执行期间重复提交返回原回执不重复执行副作用，`NextPrompt` 按 G82 复核来源后才可代提交（空闲 `Prompt` / 原 Run `Steer`）并在 `Receipt.FollowUp` 给出新 ID。同实例内相同 `ID` + 相同 `Route/Target/Continue/Text/Files/OriginInputID/DraftRevision` 返回原回执（幂等）；同 `ID` 不同内容报 `Conflict`。持久交接派发前取消不留工作；派发后 ctx 只中止等待，查询原 ID，不改投新请求 |
| `Abort` | 指定活动 `RunID` 与策略；按 §5.1 原子绑定目标与首个策略后即时取消，`Withdraw` 取回批次按下述规则保存，清理完成（流退出、前台工具槽终态落盘、未提交认领释放到暂存或 `Restored`）后返回 `StopResult` | 同 `Run` 并发 `Abort`：首个策略生效，相同策略共享同一结果，冲突策略报 `Conflict`。目标 Run 属于当前实例但已结束（终态仍在缓存）或会话空闲时返回 `StopResult{Restored: nil}` 与 `nil` 错误，不改队列与暂存（撤回暂存项走 `Inbox`）；目标 Run 不属于当前实例或未知时返回 `ErrClosed` |
| `Respond` | 校验 `RequestID` 仍在当前实例有效槽位、未过期、未答、未被撤销，然后一次性写入决策槽 | 槽位终止与应答互斥；应答通道独立于普通信箱容量，主任务在等审批时也可送达 |
| `Config`（`SetModel` / `SetThinking` / `SetApprovalMode`） | 请求进入 C 信箱，按接收顺序登记到与 `pendingNav` 共用的单飞 `state.json` 队列并立即返回信箱循环（C 不阻塞等盘） | 每次 `SaveMeta` 成功回执 `metaSaved` 在 C 串行提交点更新对应已生效内存字段并返回新 `ConfigRevision`（实例内单调递增）；普通落盘失败保持旧值并返回 `error`。已发出的模型 `Generate` 不受影响；审批模式收紧（如 `yolo→write`）在提交点立即对尚未裁决/未开始的工具槽按新模式执行，已执行工具不回滚。调用方 `ctx` 超时只解除自身等待 |
| `Config.Reload`（`ReloadConfig` / `ReloadSkills`） | `ReloadConfig` 与 `Catalog.Reload` 共用重读与路由发布逻辑（并读 `config.yml` 收紧规则），在 worker 完成解析与 Provider 构造后交 C 提交路由/配置快照；`ReloadSkills` 重扫只读 Skill 来源生成新索引供下一次请求使用 | 解析失败不覆盖可诊断旧状态、返回具体文件与行号错误；`ConfigRevision` 在 C 提交新快照时递增；不支持热替换 Go 扩展代码 |
| `WaitRun` | 只看指定 `RunID` 的已发布 `RunResult` | 终态缓存默认保留 每实例最多 256 个、最长 15 分钟；淘汰后报 `OutcomeUnknown`；绝不返回其他 Run 的结果 |
| `WaitForSettled` | 满足「`State==idle`、无接纳、认领、停止交接或压缩、Steer 队列空、无待发布终态」且对应 `settled` 事件已编号入观察序列时返回该事件的 `Cursor` | ctx 超时只返回 `context.DeadlineExceeded`，不取消会话任务；`BeginDispose` 后用 ctx 完成剩余关闭清理，已关闭会话返回 `Closed` |
| `Navigate` | 要求空闲且无接纳、认领、停止交接、压缩或其他树写操作。接受 `Cut{View,Entry}` 与 `DraftDecision`，按 §7.2 共用规则解析合法目标。C 登记 `pendingNav`，等捕获的整段前缀 Sync 后由存储执行器将选叶与草稿决定按同一 CAS 发布 | C 不阻塞；在途新 Run 被 `Rejected(nav_in_progress)`，其他切树、`SaveDraft`、改草稿的 `ResolveRestore` 返回 `ErrBusy`；查询与控制仍可用。按 §1.1 单飞排队，独立暂存更新重算。成功回执提交叶并递增 pathEpoch、发观察事件和一次容量 1 回复，切换本身不增加日志修订。超时仅退出等待；失败不切换，结果不明先对账，关闭写排在其后 |
| `Branch` / `Fork` | 源会话可保持打开；`Branch` 只接受用户消息；`Fork` 定点切点要求工具组闭合；一律要求源会话无活动 Run、无接纳、认领、停止交接或压缩且无在途 `pendingNav`（否则 `ErrBusy`） | Hook 无否决点（精简核心）；在 C 的串行点校验完整 Cut.View（整树 Fork 捕获当时视图），冻结前缀并发出复制意图，worker 按 §7.1 进行跨端口发布，只复制目标历史、核实记录与返回草稿需要的 Blob（或硬链）到新会话目录，提交前失败保持副本不可见、登记清理；提交不明先查清单，不删除已发布副本；新会话是独立句柄，不复制 Pending、暂存、待取回；已存审批选择按 G31 复制（空保持为空），无启用/确认状态，源句柄继续绑定源会话，调用方负责管理新句柄生命周期；新文件内条目按写入顺序重新连续编号逻辑 `Revision` |
| `Inbox` | `CancelInput` / `RemoveStaged` / `SaveDraft` / `ResolveRestore` 分别操作未认领 Steer、暂存项、草稿与待取回批次；`SaveDraft` 返回新草稿修订 | 已认领未提交项返回 `ErrBusy`（须 `Abort(Withdraw)`）；`RemoveStaged` 按 `InputID` 定位，重复移除幂等返回 `nil`；草稿写入走 `MetaStore` CAS，由存储执行器完成并回执，不阻塞 C 信箱；`pendingNav` 在途期间 `SaveDraft` 返回 `ErrBusy`（调用方保留本地草稿并稍后重试），`CancelInput` / `RemoveStaged` 正常生效但其 `state.json` 写排在在途任务之后串行下发 |

**阶段实现说明（项目配置与认领）**：非 `OfflineDemo` 的 `Config.Reload(ReloadConfig)` 当前重读用户层 `<DataDir>/config.yml` 与 `<CWD>/.gax/config.yml` 的 `approval_floor` / `approval_mode` / `deny_paths` 子集（见 [架构 §7.1](architecture.md)）；`models.yml` 目录重载与 `ReloadSkills` 属后续批次，`OfflineDemo` 的 `ReloadConfig` 按 G91 返回 `ErrUnsupported`。认领与提交现已通过每 Run 常驻 L 的 `requestID / claimID` 往返完成，取消方无需等待回执即可登记私有取消墓碑，C 在签票/提交前消费墓碑，LoopExit 与停止收口清理未提交认领；行为证据见 [批次 §2.2](batches.md)。

**错误契约**：前置条件、参数或通信失败返回 Go `error`，可用 `errors.Is` 判断 `context.Canceled`、`context.DeadlineExceeded` 及导出哨兵错误：`session.ErrClosed, ErrBusy, ErrStale, ErrConflict, ErrGap, ErrReadOnly, ErrUnsupported, ErrOutcomeUnknown, ErrWorkspaceChanged, ErrCleanupPending, ErrReadConflict, ErrJobUnknown`（`coding` 在边界包装，携带动作名与相关 ID，不含凭据）。**已接纳工作的失败**通过 `Receipt.Outcome`（`OutcomeFailed`）、工具 `Result.Status` 或 `RunResult` 报告，不用 `Submit` 同步 `error` 表达任务失败。

**输入持久交接与回执（G41、G58、G75）**：

- `SaveDraft` 与合并取回用草稿自身 Revision 做 CAS。C 先校验路由、目标 Run、输入大小与可接纳额度，预占队列和必要的新 Run 名额，冻结来源暂存项及同 ID 内容。相同 `PromptID` 的并发同内容请求共享一次决定，异内容报冲突。尚未派发的提交可撤销；派发后 ctx 超时不说明失败，先 `LookupInput`（预占未决返回 `ErrBusy`）。该段计入输入交接，禁止切叶和提前自然结束；撤销、关闭与停止只登记意图，C 不等盘。
- **接纳中取消（G77）**：从预占到决定，`Snapshot.Admitting` 与 `EventInbox` 暴露调用方的 PromptID。`Control.CancelAdmission` 在 C 控制槽登记取消，和发布接纳决定互斥。仅对已提交给 SDK 的本实例请求有效；调用入口先登记在途身份再投递普通信箱，避免优先槽越过尚未处理的提交。取消先赢且 CAS 未派发则清预占，`Rejected(admission_canceled)`，不动原稿；CAS 已派发则冻结后续认领和启动，先判明写入结果，若已写入，按该 InputID 将 Pending 原子转暂存，再以 `Rejected(admission_canceled)` 和已转存身份回包；原 CAS 确定失败则不清原稿。取消成功不返回 Accepted、没有新 Run、无模型或工具调用。转存失败保留 Pending、报 `SaveErr` 并止派，重开对账。宿主遇原稿已转移须按 Snapshot 更新，不制造重复本地副本。若接纳先赢，取消报 `ErrConflict`，查原 Receipt 再定向 `Abort` 或 `CancelInput`；未知 ID 报 `ErrStale`，已取消重复调用幂等。`BeginDispose` 与首条提交期间的 CLI 中断按同样规则收口。超时只解除等待。
- 带文本或附件的模型 `Prompt/Steer`（含 `NextPrompt`）分配唯一 `InputID`，同一次 Meta CAS 按顺序追加 `PendingRecord`，仅清除 `DraftRevision` 命中的草稿、移除 `OriginInputID` 命中的暂存项。草稿已更新则不清；来源不存在拒绝重发。草稿实际修改递增修订。取消裁决未完成或确认前不签票、不发 Accepted/Queued；确定失败保留原副本、释放预占，结果不明按 G42。已冻结停止且交接成功的项按同一策略收口。命令和 `Continue` 自身不清草稿、不移除暂存，不接受来源项；续跑不得夹带新文本或附件。
- C 认领先不写历史；复核成功后把整组按序提交，用户行持久字段 `payload.inputId` 等于 `PendingRecord.InputID`。W 确认相应 `Sync` 后，才能排队按 ID 清除 `Meta.Pending` 对应项，不能用旧快照覆盖后续提交；清理失败时逻辑上已提交组仍不可重发或撤回，重开按 §7.3 对账。`Snapshot.Pending` 是有序的未提交模型输入（含首条 Prompt 和认领中项），不是待清理的磁盘记录副本；宿主按 Route 区分 Steer。
- 停止收口时 C 对队列与认领按输入序号去重排序，只处理未提交组。`Interrupt` 转 `Meta.Staged`；`Withdraw` 转独立 `Meta.Restores` 批次，同次 CAS 才移除 `Meta.Pending` 旧归属。写成功后返回 `StopResult{RestoreID,Restored}`，对应 `OutcomeWithdrawn`。无项不生成批次。写失败保留持久 Pending 和内存待取回副本、标未保存并向等待者报错，不伪称跨崩溃可恢复；后继重试沿用 ID。`ctx` 超时仅退出等待，按 `Snapshot.Restores` 找回，包括可写重开后；终态 Run 再次 Abort 返回空，不是领取接口。
- `ResolveRestore` 对整个批次一次 CAS：`ToStaged` 按原顺序追加到暂存；否则校验草稿修订并写用户确认的合并结果（含选择保留的附件）；同次移除取回批次。批次已消费时幂等返回，不再改动草稿或追加暂存；冲突/失败不移除。只读视图可展示，不能确认。取回与暂存均不触发自动投递，不阻塞静稳。
- `CancelInput` 仅操作未认领的 Steer，先冻结再 CAS 从 Pending 转暂存或按用户指令丢弃，失败恢复。严格 Hook 否决、Run 失败且无停止策略时，未提交项默认转暂存；已提交组只报告失败，不返回暂存。近同时的停止与接纳以 C 的预占、冻结及回执为准，停止收口必须覆盖同 Run 所有先前已派发的交接。

**独立操作**：

- `Compact` 以 `(instance,OperationID)` 单飞，重复活动 ID 同参数共享结果，不同参数冲突，已结束的 ID 不复用。空闲压缩不创建 Run；与接纳、切树、另一次压缩互斥（`ErrBusy`，启动 Run 回执 `Rejected(compact_in_progress)`）；`waiting/stopping` 拒绝新压缩。运行中登记到下一安全边界，最后一个 Turn 也要收口，不得遗留等待者。`Snapshot.CompactID` 标识挂起或执行中的操作；自动任务由内核分配。`CancelCompact` 匹配该 ID 才取消，过期返回 `ErrStale`，不误停后继或主 Run。调用 ctx 仅控制等待；Run 内 Abort 或会话 Close 同样取消。C 在提交前校验取消意图、叶、路径、摘要目标身份与配置，取消先赢则不写、提交先赢不回滚，发 `EventView` 清进度。
- `RecordVerification` 仅在可写、空闲且无交接/压缩时接受，校验目标为本会话已持久化的真实或合成 `unknown` 结果、结论合法、说明非空。按 ID 与内容去重，重复同内容返回同一 EntryID、改内容报 `ErrConflict`。追加并 Sync 后返回，失败报未保存；不改原结果、不触发运行。`HistoryPage` 读回结构化记录，复制路径时随目标复制其核实记录（不含目标则不复制）。
- **切叶草稿（G81）**：定点树写必须在 C 受理时和发出意图时核对当前完整 `ViewID`，包含实例、路径代次、物理代次、选叶和 Revision；即使只发生一次同修订切叶也报 `ErrStale`。先冻结目标及候选草稿（非用户目标候选为空）；按已确认草稿修订检查 `ExpectedRevision`，不符报 `ErrConflict`。`preserve` 原样保留当前草稿，只返回候选供预览；`stage` 给非空旧草稿分配新 InputID、保留附件并转暂存，再写候选；`replace` 仅经明示同意直接写候选。缺少决定或超额不执行。真正写入前基于最新 Meta 重验草稿修订，改变草稿才增其修订。无论哪种选择，选叶、暂存及草稿作为一个意图提交，失败不局部生效。导航登记后仅允许与路径无关的旁路自然追加，已捕获前缀之外的记录按 §7.3 重演。
- **保存屏障（G90）**：可写 `Session.Flush` 在 C 捕获视图、当前逻辑尾 R 和已登记 Meta 意图的序号上界，覆盖此前在途交接及其必须派生的写、对象发布与生命周期回执。执行器按依赖排队（对象 → 日志 Sync → 引用/清理 Meta），不让后续独立写越过屏障。收到该前缀全部成功确认才返回 `SavePoint`，`Synced >= R`；不等未来日志、模型终态或观察消费。关涉该切面的失败、未判明发布或换代失效均返回带原因的错误，不拿更高水位掩盖失败。ctx 仅解除等待，不撤销写。只读报 `ErrReadOnly`；`settled` 不替代 Flush。
- **导出（G90）**：所有模式按固定视图在独立私有临时目录生成清单与输出，拒绝覆盖或经路径别名写回源目录；发布前检查文件和目录同步，最终原子发布。不导出凭据、授权令牌或可接管进程的身份（v3.0 起无独立工作区/目标确认授权实体）。`share` 默认仅导出脱敏展示文本，剔除私有块、附件字节、原命令参数、核实/迟到证据、输入箱与原始输出，不能可靠脱敏则省略并列入 Lossy。`backup` 明示同意后导出含私有消息和所有可达 Blob 的原生 JSONL 与 Meta，使用 Flush 切面并固定对应 Meta 副本；只读源无同步证明、缺对象或未保存时报错，禁止悄悄降级。`rescue` 在写失败时从可验证日志和 C 冻结的未保存尾部按 EntryID 合并，纳入可恢复输入，记录源 Generation、Verified/Written/Synced、缺失项与失败位置，不覆盖或修复源。私有模式须预告敏感内容，按实际披露 `ContainsOpaque`。清单不是运行状态，救援成功不改变源水位或清除 SaveErr。

## 4. 模型、工具与进程内扩展端口

```go
// sdk/model/provider.go
package model

import (
    "context"
    "io"
    "time"
    "github.com/amu/gax/sdk/message"
)

type ToolSpec struct{ Name, Description, Schema string }
type ToolChoice struct{ Mode, Name string } // Mode: "auto" | "none" | "required" | "named"
type ThinkingConfig struct {
    Level       string // "off" | "low" | "medium" | "high"；适配器不支持指定档时映射到最近支持档并在 Final.Notes 说明实际档位（Stop 不受影响）
    BudgetTokens int   // 可选显式思考预算，0 表示按 Level 默认；Level=="off" 时忽略
}
// 每次 Generate 独占的最小读取能力；不能按任意 ID 读取会话对象。
type AttachmentReader interface {
    Open(context.Context, message.Blob) (io.ReadCloser, error)
}
type Request struct {
    MaxOutput  int // 本次允许生成的最大 token 数，>0，不大于目录模型上限和剩余预算
    Attachments AttachmentReader // 无可见附件时 nil；仅当次请求有效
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
    Replayable bool // 仅表明能否安全重放，不能由本次额度耗尽推导；true 仍需类别与上层预算允许
    Attempts   int
    Partial    *message.Message // 错误前已收到的部分内容；有它或已执行工具时上层不得从头盲目重放
    Usage      *Usage
    Cause error // 仅内部分类，禁止含原始凭据；不得直接拼进公开说明
}
func (e *Error) Error() string {
    switch e.Category {
    case ErrorConnection, ErrorRateLimited, ErrorQuota, ErrorAuth, ErrorModelUnavailable,
        ErrorContextOverflow, ErrorProtocol, ErrorUnsafeReplay, ErrorUnsupported:
        return string(e.Category)
    default:
        return "provider_error"
    }
}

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
// 工厂创建、持有外部资源的实例实现此接口。
type ManagedProvider interface {
    Provider
    Close(context.Context) error
}

// sdk/auth
type Store interface {
    Get(ctx context.Context, key string) (string, error)
    Set(ctx context.Context, key, value string) error
}
type Secret struct {
    Kind, Name, Value string
    AccessToken, RefreshToken string
    ExpiresAt time.Time
    TokenURL, ClientID, ClientSecret, Scope string
}
type SQLiteStore struct { /* <DataDir>/gax.db 加密凭据库；<DataDir>/gax.db.key 主密钥 */ }
func OpenSQLiteStore(dataDir string) (*SQLiteStore, error)
func (s *SQLiteStore) Get(ctx context.Context, label string) (string, error)
func (s *SQLiteStore) Set(ctx context.Context, label, value string) error
func (s *SQLiteStore) Close() error
type Options struct {
    Store       Store
    HTTPClient  *http.Client
    Now         func() time.Time
    RefreshSkew time.Duration
}
func New(opts Options) *Resolver // 返回实现 model.AuthResolver、CredentialPresence 与 APIKeyStore 的解析器；环境变量不再读取

// AuthResolver 由内置 Provider 适配器在每次网络出网前调用；Value 只在适配器内存使用，禁止写入日志/事件/错误文本。
type AuthResolver interface {
    Resolve(ctx context.Context, target TargetDescriptor) (Credential, error)
}
// 可选能力：模型目录在不返回密钥的前提下查询凭据是否存在，并保存静态 API Key。
type CredentialPresence interface {
    HasCredential(ctx context.Context, source string) bool
}
type APIKeyStore interface {
    SaveAPIKey(ctx context.Context, source, apiKey string) error
}
type Credential struct {
    Source string // 须与 target.CredentialSource 相等；不可由密钥派生
    Kind  string // "bearer" | "api-key" | "header"
    Name  string // Kind=="header" 时的头名（如 "x-api-key"），其余可空
    Value string // 密钥原值；绝不出现在 Request、日志、事件与缓存键
}
```

- **凭据解析与保存**：`Resolve` 只读 `Store`：`env:<VAR>` 映射到库内键名 `env:<VAR>`（历史键名，绝不读取环境变量），`acct:<label>` 映射到 `acct:<label>`；`HasCredential` 与 `SaveAPIKey` 只操作同一 `Store`，不返回/不记录密钥值；`SaveAPIKey` 的 Store 写入失败映射为 `ErrStoreUnavailable`，不暴露底层错误原值；`HasCredential` 可缓存凭据库存在性并在同一 Resolver 的 `SaveAPIKey` 后立即失效更新。`SQLiteStore` 首次访问时在数据目录创建 `gax.db` 与 32 字节 `gax.db.key`（均 0600），每行以随机 12 字节 nonce + AES-256-GCM 加密，标签作为 AAD 绑定；数据库文件与日志只含密文与公开标签；损坏/换标签密文返回 `ErrStoreUnavailable`，缺失返回 `ErrNotFound`。`sdk.New` 默认以 `<DataDir>/gax.db` 构造该解析器，`Options.Auth` 非空时完全接管。
- **`Generate` 硬契约**：单生产者顺序调用 `onDelta`；返回即终结，返回后不得再调用 `onDelta`。`onDelta` 返回非 nil `error` 必须立即中止流读取并返回该原因。`ctx` 取消必须在有限时间内解除阻塞 socket read 与受背压回调，返回 `Error{Category: ErrorUnsafeReplay, Cause: context.Canceled}`（用户取消由 `ctx.Err()` 优先识别）。`MaxAttempts < 1` 视为协议参数错误直接返回 `ErrorUnsupported` 不发起网络；适配器内部每发起一次 HTTP/WS 请求前检查本地已发出网次数 `< MaxAttempts`，本地额度用尽只禁止继续出网，保留已有响应、真实类别、可重放性与实际次数；不合成限流错误，不为此修改 `Replayable`，下层不重置计数。重试与退避只在 `internal/ai` 发生：内置适配器不做自动重试（收到的 `MaxAttempts` 恒为 1），每次真实出网对应一个独立 Attempt 与一份 `Usage`；自定义 Provider 内部重试时必须遵守 `MaxAttempts` 并如实报告 `Attempts`。`Stop==StopLength` 时整批拒绝，哪怕已有完整调用或所有参数看似完整。适配器只返回可展示的正文与用量，丢弃所有 Call 和未完成私有续接数据；上层也核对 Stop 后才允许建槽。仅保留标为未完成的预览，不追加截断助手消息、不建槽、不执行、不伪造 `toolResult`，Run 以 `failed(output_truncated)` 收口；显式 `Continue` 只基于此前完整路径。
- **重试与用量（G62/G68）**：只有 `Replayable=true`、无可见片段/已生成工具意图等不安全事实，且目标未变、逻辑预算和 Run 预算均有余量，才允许瞬断、限流或 529 退避重试。上下文溢出也先过安全判定，至多一次压缩重建，不按限流退避；摘要另计一次或多次实际 Generate，不刷新原调用的 Deadline 或尝试计数。一次请求用唯一 `requestID` 区分主请求与摘要，Attempt 从 1 开始，按 `(instance,requestID,Attempt)` 去重，不用 Turn 编号合并两者。`StopError`、`StopCanceled`、`StopLength` 或非 nil error 均不算正常交付；只有合法的 `StopEnd/StopToolCalls` 可确认本次携带的输入。
- **附件（G51）**：L 从已过滤的 `Request.History`（含本次提交输入）中仅收集 `message.Attachment`（含合法 `Result.Images`）的完整 Blob 描述符。`sdk` 绑定当前会话 BlobStore 与允许集合，每次 Attempt 创建独立 `AttachmentReader`；`Open` 核对完整 ID、长度、媒体类型与授权，合并调用 ctx 与 Generate 生命周期，按需流式读取并校验，不允许用猜测 ID、`RawBlob`、工具溢出对象或另一个会话充当附件。调用方关闭流；取消或 Generate 返回时撤销、关闭遗留流并拒绝迟到读取。缺失项按历史规则显示错误，不能安全编码时在出网前拒绝。连接测试固定 `Attachments=nil`。
- **工具图片（G84）**：`read` 仅在合法范围、类型、大小与内容校验通过后生成 `Result.Images`。调度器核实同会话已发布且本槽有权披露的引用，杜绝仅凭摘要把 Artifacts 或 RawBlob 当图片。结果文本 Hook 不能修改图片。投影保持单一配对结果与图片顺序；Anthropic 作为相应工具结果的图像内容，不能直接表达图片的 OpenAI 兼容工具角色仅在目标支持视觉输入时于整批配对结果后派生带调用身份的受限图像上下文，不伪造持久用户输入。无法安全表达则返回 `ErrorUnsupported`，不得静默删图或发起降级请求。
- **推理与多模态参数传递**：`MaxOutput`、`Thinking`、`MaxAttempts`、`ToolChoice`、`Tools` 全部由 `Request` 按请求传入；Provider 实例**只持有冻结的目标描述、HTTP Client 与 `AuthResolver`**，因此可被多会话并发共享，支持 `SetThinking` 只改当前会话下一次请求。
- **输出限制**：主请求、摘要、重试都显式传递 `MaxOutput`，按 `min(目录上限, 窗口扣除本次输入后的余量, Run 可用输出)` 计算，非正则不出网。Thinking 预算计入预留，不能绕过上限。内置适配器将其映射到协议的最大输出字段，自定义协议无法表达时在发送前报 `ErrorUnsupported`。
- **厂商私有块传递边界**：`Final.Assistant` 可含 `Opaque`（供内部会话记录器持久化到 `history.jsonl`）；但 `Delta` 与 `Observer` 事件只携带 `text` / `reasoning` 文本增量，不广播 `Opaque.Data`。适配器收到 `Request.History` 后只编码同 `Scope` 的 `Opaque`，丢弃其他模型/账号的私有块（若历史转换器无法安全剥离必要语义，在 `Generate` 发请求前返回 `ErrorUnsupported`）。
- **错误出口**：Provider 返回的 Cause、请求体、响应原文与重定向地址不直接进入公开错误链、事件、指标或 UI；边界提取安全类别、次数和可展示固定文案，不向宿主透传 Cause 或任意 `Unwrap`。连接测试也使用此策略。用户取消以调用上下文为准。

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
    SideEffectStarted bool // 首次可能产生副作用前报告，调度器单调置位，不用 Summary 猜测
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
type ManagedTool interface {
    Tool
    Close(context.Context) error
}
// Depender 可选接口：调度器用类型断言检测；实现后除默认资源规则外还须满足自定义前序依赖。
type Depender interface {
    DependsOn(Invocation, Earlier) bool // 只读纯判定，禁止阻塞或持有共享锁回调外部代码；Ordinal 只允许引用更早项
}
```

- `Tool.Execute` 在参数冻结、审批已允许且依赖满足后才被调用。正常业务错误返回 `Result{Status: ResultError}`；被拒绝（内部二次权限检查）返回 `ResultDenied`。`Execute` 返回 Go `error` 表示工具宿主自身异常/失联（调度器仍补齐唯一终态记录：若 `Progress.SideEffectStarted` 已置位或无法排除副作用则按 `ResultUnknown` 并附脱敏原因，只有确定未开始才按 `ResultError`）。槽终态落盘发生在 `AfterTool` 之后：`toolResult.content` ＝ 模型最终可见文本（Hook 改写后），原始完整输出存 `rawBlob` / `artifacts` 引用。
- **资源声明与冲突（G52）**：批内只允许后序等前序，`Depender` 只能加边。资源键以 Session 显式 CWD 解析，路径规范化真实父目录、平台大小写与已存在对象身份；目录覆盖子树，别名不确定或 `Resources` 缺失、空、报错时降为未知。两只读兼容；两已知范围有交集且至少一方写/执行时互斥；任一范围未知且有写/执行时互斥（对称，与声明顺序无关）。`bash` 的 Shell ID 只用于进程串行，有限命令的文件影响按未知执行；显式常驻服务遵守下述例外。
- **跨会话仲裁**：同 Runtime 同工作区用共享门和路径锁；已知文件操作共享工作区门，按稳定全序取规范路径读/写锁；未知写或执行独占工作区，未知读与所有写/执行互斥（可用额外读写意向门）。重叠根或跨根访问按相交域保守合并，无法判定则用 Runtime 全域门。审批与等待锁不占执行名额，复核硬拒绝、资源解析结果及磁盘指纹后才动手，改变则拒绝重批；用户 PTY、其他进程不受锁控制，不承诺系统级隔离。有限后台作业继承资源门直至进程组回收，超时交接不释放再抢；等待可取消、不得持 C 或等另一个工具回包。
- **有限任务与服务（G56）**：普通前台、显式有限后台及超时转后台统一受门约束。后台有限期限从进入后台计，超限终止并回收进程组，释放资源后唤醒等待者；结果不明报 `unknown`。新前台 Shell 可初始化，冲突命令不能抢跑。未显式纳管的 `&` 后代不获得服务身份，命令结束时检查并回收可证明归属的遗留进程；无法确认停止时隔离并报告，不借关管道宣称已退出。
- 仅显式 `bash(mode=service)` 可请求并行常驻服务。先验硬策略允许，每次都要求交互确认（含 yolo），绑定命令、工作区身份和并行风险；无交互、拒绝、超时或项目禁用均拒绝，绝不从超时自动升级。独立一次性进程组，启动仍过声明 Sync、派发和作业额度；启动与冲突操作串行，管理器确认接管后放开门，以可能修改文件的外部写者对待，不能承诺隔离。槽返回 JobID 仅表示已启动，非就绪或成功证明。`Service=true` 不进等待集合、终结只在来源叶写旁路；显式 Cancel、会话 Close 仍负责终止回收。
- **Shell 环境**：从明确允许的基础环境构造新 `Env`（受控 PATH、HOME、临时目录与区域设置），不继承整个宿主环境；排除所有已登记凭据变量、`BASH_ENV`、`ENV`、导出函数与启动注入项，即使和允许项重名也拒绝传递。新建、重建、独立后台与服务同规则。新增敏感来源时旧 Shell 不得复用于后续执行，明确提示状态重置。该约束不把用户 PTY 或同 UID 命令变成沙箱。
- **外部写者（G80）**：仅 Runtime 协作域保证写互斥。`edit/write` 在锁内以读时内容摘要、目标与父目录稳定身份（新建则预期不存在）为条件。覆盖前将可恢复的基线和拟写内容作为私有 Blob 发布，先将两者的引用以 `note(source=write_intent,advance=false,modelVisible=false)` 按 batch/ordinal、文件身份落盘并 Sync；失败不写。完成临时文件同步后、发布前再验硬拒绝、真实父目录、目标身份与内容摘要。可用平台原子条件替换或独占创建，不支持时明确外部检查与替换间的竞争窗口。已知漂移拒绝，发布后复核并报告实际 diff；无法确认归属或部分写入按逐文件事实及 `unknown` 报告，保留证据，绝不自动覆盖式回滚或宣称对用户编辑器具有通用 CAS。私有快照受敏感路径与配额约束，仅出现在用户明确选择的私有备份/救援中。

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
    NextPrompt string // 仅按绑定来源派生一条普通模型输入，不再次解析为命令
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
- **命令来源（G82）**：C 派发 `Command.Run` 时冻结 `(instance, PromptID, OriginRun 或空, pathEpoch, 最近一次 Run 身份, 停止意图)`；工作回执、派生预占与接纳提交前均复核。起点为空闲且期间无 Run、切叶或冲突操作时才可启动 Prompt；起点为活动 Run 时只对未停止的同一 Run 提交 Steer。即使再次回到 idle，期间启动过另一 Run 也已失效。迟到文本不注入后继、不自动唤醒；仍可写时按来源 ID 去重，以新 InputID 持久化到暂存，写失败报告未保存。已销毁或 Close 后绝不再写，取消并明确报告未交付。派生文本只按模型输入校验，拒绝递归命令解析，原命令的 FollowUp 只指向真实派生回执。
- `OnEvent` 由每个会话独立的异步派发 goroutine 处理：事件从会话观察流复制入有界队列（默认容量 64），队列满丢弃新事件并累加诊断计数，**绝不阻塞协调者或写盘**；扩展执行超时或 panic 隔离并记诊断。

## 5. goroutine 所有权、汇合协议与限额

| 执行者 | 独占状态 | 允许与禁止 |
|---|---|---|
| Runtime 注册表（短锁） | 已打开会话表、共享执行额度信号量、连接池 | 短锁只保护 map/计数；锁内不做 I/O、不调用用户/扩展代码、不等待会话或向可能满的 channel 发送 |
| 每个会话一个协调者（goroutine C） | 接纳票据与 `PromptID` 索引、Steer 队列与 `claimID` 票据、暂存镜像、Run/状态机、`pathEpoch`、内存树索引、`Revision` 与事件 `Seq`、`pendingNav` 与在途元数据任务序号 | 只处理有序信箱消息；不执行 Hook、模型 I/O、工具、扩展代码；日志写通过有界队列异步交给 W，`state.json` 元数据写通过存储执行器单飞异步执行、回执经优先控制槽回 C，C 既不阻塞等 fsync 也不阻塞等 `SaveMeta` 回执（写队列满时暂停派发新的副作用工作并保留控制面处理） |
| 每个会话至多一个主 Loop（goroutine L，一次 Run 内常驻） | 当前 Turn/Attempt 状态、局部上下文快照与构建中的 `Request`、工具槽连续模型交付判断 | 按边界向 C 发请求并等 reply（带 `ctx.Done`）；消费 `Provider.Generate`；在 run goroutine 组装请求与 Skill 系统块并跑 Hook（`internal/coding`；工具 Schema 来自 `internal/tools`）；把工具调用交给有界调度器。Run 终结或让出进入 `waiting` 时退出并向 C 报告 `LoopExit{reason, turn}`，由 C 重新启动新 L 并传入 `RunID`、Turn 起点与已确认消息引用；不跨 Run 保留内存态，不直接改 `history.jsonl`，不决定 Run 终态 |
| 工具调度与执行器 | 每批槽表（`declared → waiting → running → terminal`）与信号量 | 每槽一个工作 goroutine（受会话与 Runtime 双重信号量限制）；审批等待、依赖等待在调度器中挂起不占信号量；完成消息发往 C 信箱 |
| 日志串行写者（每可写日志一个 goroutine W） | 文件描述符、物理字节偏移、租约、`Generation`、已写/已同步映射 | 从有界写队列取 `Append / Replace / Sync`；按顺序确认逻辑 `Revision` 区间；回报写回执。不能变更会话当前 `leafID`（`state.json` 统一由 C 发元数据任务给存储执行器并带 `MetaCASRevision` 乐观并发控制；同一 `SessionID` 的 `SaveMeta` 单飞串行执行，完成回执 `metaSaved` 投 C 优先控制槽，由 C 在串行点应用结果） |
| 后台作业管理（`internal/jobs`） | 后台进程句柄、输出环形缓冲与游标、`JobID + completionSeq` 去重表 | 子进程退出时只投递一次结果到所属 C 的作业信箱；不持有 C 的内部锁，不直接推进叶 |
| 用户终端后端（仅桌面） | 每工作区用户 PTY fd、屏幕网格与回滚、PTY 读取循环 | 与 Agent 会话完全解耦；持续读字节更新屏幕并发脏行信号给订阅 UI |

**协调者内部边界（G55）**：`runState` 管活动句柄、停止与终态，`inboxState` 管票据和输入归属，`approvalState` 管一次性应答，`metaState` 管已确认值与意图 FIFO，`historyState` 管路径与水位，`eventState` 管游标、流式累积与订阅，`jobState` 管投递资格，`disposeState` 管释放。它们是同一 C 内的纯状态组件，不增加 goroutine、锁或独立信箱。一次信箱步骤先校验 §5.3 身份、计算状态转移，再发布不可变工作描述；外部结果必须重新进 C，不能拿组件指针回写。

**统一处理步骤**：校验身份和前置 → 串行转移并预留资源 → 生成不可变意图 → 非阻塞派发 → 带身份的回执重新进 C。回执不得绕开代次检查，发事件只证明对应步骤的事实。

### 5.1 汇合协议（防止 C 与 L 环等的六条硬规则）

C（协调者）与 L（主 Loop）通信统一走以下结构化消息，而不是跨包共享 struct 加互斥锁：

1. **可取消请求（G40）**：L 在入队前预分配唯一 `requestID`，请求与单次容量 1 的 `replyCh` 都绑定 `(instance, runID, loopGen, requestID)`。入队和等待分别监听 `ctx.Done()`；已入队后取消只向控制槽登记 `cancelRequest`（按 requestID，不要求已收到 claimID），不等 C、不为每次取消新起无界 goroutine。C 每请求最多写一次回复，接收者离开也不会阻塞。取消先到则登记墓碑，普通请求到达即消费墓碑并拒绝签票；签票先到则通过 requestID 找回整组。每代退出用已入队请求的末序号作栅栏，扫清未提交认领并拒绝旧代迟到请求，排空后才回收墓碑。
2. **C 永不等待 L**：C 给 L 的通知走**非阻塞覆盖写**的 per-Loop 控制通道（容量 1，附带单调 `notifyGen`；写满时覆盖旧值，L 读到的最新代次即当前状态），停止信号走独立 channel；C 写通知永不阻塞。需要 Loop 响应的状态变更靠 Loop 主动回包事件驱动，C 发出通知后立即返回处理下一个信箱项。`Close` 流程 C 只向外部调用方承诺「收到 L 退出完成消息后推进关闭状态」，期间 C 继续处理 `Abort` 以外的查询与强制超时。
3. **消息优先级与公平**：C 的信箱循环每轮先排空「控制槽」（停止/关闭信号、`CancelAdmission`、审批 `Respond`、Loop 完成/认领请求、元数据写回执 `metaSaved`），再限量（如每次最多 16 条）处理普通 `Submit` / 配置请求，避免突发用户提交饿死工具完成、停止与选叶落盘回执。不能只靠 Go 原生 `select` 在多个 channel 间赌随机概率——用一个有显式优先级的多来源聚合队列（两个内部 slice 队列 + 唤醒 cond/channel）保证顺序可测。
4. **认领与提交**：C 保存请求到 `claimID`、票据到有序输入组与预分配 EntryID 列表的映射。`claimed → committed | released` 只转移一次。发送前复核失效沿用同一票据重建。`commitClaim` 在 C 先核对实例、Run、Loop 和停止意图，按 §5.2 接纳上限为整组预留入队空间后一次逻辑提交；已提交重试只返回既有确认，ID 或内容不一致报冲突。取消或 LoopExit 不得回退已提交组；未提交组由 C 按冻结策略归属，普通重准备保留队序，不能因 L 未读回复而遗失。
5. **定向停止（G39）**：C 原子发布不可变活动句柄 `(instance, runID, loopGen, runCancel, policy)`。`runCancel` 属于整个 Run，`waiting` 不撤销；换代、退出、提交认领、最终派发许可与首次停止共享一个短临界区（只校验和提交内存决定，不做 I/O）。入口先匹配目标实例和 RunID，CAS 冻结首个 policy，保留同一份句柄，解锁后只调用该句柄的 `runCancel` 并唤醒优先控制槽。CAS 失败重读时仍须匹配原目标；已结束、未知、不同策略按 §3.1 处理，绝不能改为取消当前其他 Run。C 在处理释放、提交、让出、重启和终态之前同步读取已冻结意图，即使取消信号或 LoopExit 先于 `abortCmd` 到达也按该策略收口。并发同策略等待者共享一次收口；调用方 ctx 不撤销停止。
6. **Loop 生命周期与重启**：L 在一次 Run 内常驻；Run 终结或让出进入 `waiting` 时 L 退出并向 C 报告 `LoopExit{reason, turn}`。唤醒续跑或新 Run 由 C 启动新 L goroutine，传入 `RunID`、Turn 起点与已确认消息引用；同 Run 跨 Loop 的 Turn 计数与被等待作业集合由 C 持有，新 Run 从 1 开始，L 不跨 Run 保留内存态。

### 5.2 默认限额（集中定义，不在各包私设默认）

| 项 | 默认值 | 行为 |
|---|---|---|
| 会话普通请求队列（C 信箱） | 64 条 | `Submit` 满时在调用方 ctx 内等待或立即返回 `ErrBusy`（统一行为：同步等可用槽位直到 ctx 到期，未入队前取消不算拒绝终态） |
| Steer 待投递队列 | 32 组 / Run | 满时 `Submit(Steer)` 立即回执 `Rejected(queue_full)`，不隐式丢弃 |
| `BeforeRequest` / `AfterTool` 超时 | 3s / 2s | 超时按 Hook 默认失败语义处理 |
| 观察订阅环（每订阅） | 256 条且 ≤ 1 MiB | 超出报 `Gap` 断开（或 `Next` 返回 `ErrGap`），由宿主重取 Snapshot |
| 会话事件历史环（供补发） | 1024 条且 ≤ 4 MiB | 所需下一序号已被淘汰时报 `ErrGap`，不静默丢事件 |
| 日志写队列（每会话） | 8 MiB（按序列化字节计） | 满时**暂停派发新的工具副作用槽和新模型请求**（已在执行的槽允许完成并暂留完成缓冲），但 `Abort`、`Respond`、查询继续正常处理 |
| 工具并发 | 每会话 4，Runtime 32（信号量） | 审批/依赖等待不占名额；`Concurrency.Limit=1` 的工具按工具粒度额外串行锁 |
| 模型请求并发（Runtime 共享） | 32（可配置） | 避免多会话同时请求打爆端点；等待信号量带 ctx 取消，不占 C |
| 逻辑请求尝试预算 | 3 次且 ≤ 120s | 由 `internal/ai` 独占：每次调用 `MaxAttempts=1` + 自增 `Attempt`，预算与 `Deadline` 双重约束；一次调用的本地上限不决定能否安全重放 |
| `WaitRun` 终态缓存 | 256 个或 15 分钟，先到先淘汰 | 超出按最旧淘汰；查询已淘汰 ID 返回 `ErrOutcomeUnknown` |
| 审批请求超时 | 5 分钟 | 过期自动拒绝并撤销 `Interaction`；取消、超时、运行停止后到达的 `Respond` 一律丢弃（架构 §6.2） |
| `bash` 前台超时 | 120s | 超时按参数 / 配置转后台（默认：原 Shell 进程连同输出缓冲移交 `jobs`，槽以 `ResultOK` 终结并返回 `JobID`，前台新起干净持久 Shell）或终止（杀进程组，槽按真实超时结果终结，架构 §6.4） |
| `OnEvent` 异步队列（每会话） | 64 条 | 满则丢弃新事件并累加诊断计数，绝不阻塞协调者或写盘（§4） |
| 文本增量合并 | 每 16ms 或累计 512 字节 | 仅 `EventMessage` 文本片段；建槽、终态、审批、Run 状态、输入 `Outcome`、`EventSettled` 为不可合并边界（§6） |
| 压缩触发阈值 | 输入占窗口 85%（软阈值） | 超过且即将继续下一轮时触发；溢出触发一次；同一 Run 自动压缩无进展最多重试 1 次（架构 §5.2） |
| 会话 `Close` 清理超时 | 10s | 清理上下文独立有限超时；超时未释放的租约保持锁定直到真实关闭（§5.4）；应用退出总截止不得短于此值 |
| 附件单件上限 | 20 MiB | `Session.PutAttachment` 拒绝超限或类型不允许的对象（§3） |
| 用户终端回滚缓冲 | 10000 行 | 设置「常规 → 终端 → 回滚行数」可改；超出后丢弃最早输出（架构 §6.5） |
| `Catalog.TestConnection` 超时 | 15s | 单次 `Generate` 独立 Deadline，`MaxAttempts=1` 绝不重试；`ctx` 取消立即中止 |
| bash `END` 后前台收敛窗口 | 25ms | 只限制前台回包延迟，不能决定字节归属；按下述独立管道协议处理 |
| `CatalogImpact.SessionTitles` 上限 | 5 条 | 受影响会话标题样本最多返回条数，完整总数读 `SessionCount` |
| 活动 Run | 16 / Runtime | 包含 waiting、stopping；启动前预占，满则 `Rejected(runtime_busy)`，终态释放，唤醒不重复占用 |
| 后台作业 | 4 / 会话，32 / Runtime | 显式后台先预占，满则拒绝；超时移交无额度则按 terminate 收口并说明原因，绝不重发；回收后归还 |
| 工具输出、完成缓冲 | 8 MiB / 槽，32 MiB / 会话 | 为可能完成的槽预留有界空间，超出转 Blob 或显式截断；满时停止新派发，控制消息不走此缓冲 |
| Blob 占用 | 512 MiB / 会话，4 GiB / Runtime 数据根 | 流式预留、发布转实占，失败退还；重开按已发布文件恢复，同根写入串行核额。附件超限拒绝，工具溢出失败保留截断标记与真实状态，不发布悬空引用 |
| 不合作的扩展回调 | 8 / Runtime 隔离额度 | 可能超时脱离的回调启动前取得许可，超时后至真实返回仍占用；耗尽拒绝新回调并诊断，不靠无限补 goroutine 维持吞吐 |
| 有限后台执行 | 30 分钟 | 独占门随进程组回收释放；显式确认的常驻服务除外 |
| Run 总额 | 每窗口 64 Turn、128 次 Generate、1,000,000 token；自动续跑最多 16 窗口 | 可收紧；主调用、重试和摘要共用，waiting 唤醒不重置；有进展时自动开新窗口（同一 Run，不重置 `no_progress` 指纹），自动窗口耗尽或无进展报 `failed(run_budget)` |
| 连续无进展批次 | 3 | 规范化调用与失败事实相同且无进展时终止为 `failed(no_progress)` |
| 模型输入 | 每项 256 KiB，未交接总量 4 MiB | 含预占与已认领，预检后才允许清草稿；超出 `Rejected(input_too_large)` 或 `Rejected(queue_full)` |
| 单个事件 | 256 KiB | 超出改发同序号引用，不把大事件当慢消费者 |
| 正文热缓存 | 32 MiB / 会话 | 按字节 LRU，正文可从稳定前缀按需重读，索引不持有完整内容 |
| 项目说明注入 | `AGENTS.md` 32 KiB / 1000 行；`README.md` 补充 16 KiB / 200 行 | 超出按字节与行截断并在块内标注来源；`AGENTS.md` 存在但被拒绝或不可读时不回退 `README.md`；`OfflineDemo` 不读项目说明 |

**背压与退出**：限额检查在派发前，长等待监听取消；已运行的副作用保有结果记录空间，超出单条日志队列容量的内容须外置或在接纳前拒绝。附带诊断不可挤占停止/关闭/回执槽。失联工具不提前释放冲突资源；无法证明终止时报告 `unknown` 并隔离相关资源，不能因超时虚报回收。

**Run 预算账本（G68）**：C 按 Run 持账，L 换代不重置。开始新 Turn 前扣一次；每次 Generate 前以请求身份预留一次调用和估算输入加 `MaxOutput`（含思考），不足则不派发。回执按实际已知用量一次结算，未知部分保留保守预留，估计值单列，不将未知记 0 或承诺精确计费上限。离线 Generate 也计调用次数，连接测试不属于 Run。空闲压缩用一次性独立账本，等待审批或作业不扣调用、Turn 或 token。连续比较规范化工具名、参数、目标资源版本及结果状态/有效内容（剔除随机 ID/时间），相同失败、拒绝或无新信息且无新副作用计一次；有进展、新人工输入或新作业结果重置无进展计数，不刷新总额。先如实记录最后一批结果再失败，绝不自动重启；需用户显式 `Continue` 才为续跑开启新账本。

**有界接纳与长会话（G70–G72）**：按实际编码字节（附件只计描述符）计量，取 Pending 表示与最终用户日志行含封套、转义、换行的较大值，分配身份时预留最坏开销。挂起总量计入在途 CAS、已认领及等历史提交的项目，不因认领释放。合法整组上限小于写队列容量；不足时暂停派发，不在 C 等待，不拆分提交。单项过大不改变草稿、暂存或文件。

文件后端只常驻紧凑拓扑、位置、配对和按需页索引，模型投影按预算顺序读取，UI 只读当前页。已确认正文可逐出；未持久尾、使用中的对象与待回包不逐出，独立受队列及完成缓冲背压。超出热预算的单对象按需流式读，不塞入 LRU。已完成请求/墓碑按退出栅栏释放，终结作业释放进程与管道，仅保留最近 256 个终态摘要和有界输出，历史证据仍可查。每实例最多 1024 条热回执；冷索引保留精确的 PromptID、内容身份和结果定位（实例私有的可丢弃磁盘索引，关闭清理；内存后端按配额拒绝新 ID），命中须核对完整内容，不得以 LRU 淘汰为由重复执行。冷索引查写由 worker 执行，空间不足拒绝新提交而非遗忘已接纳身份。

**持久 bash 输出（G53）**：同一 bash 主进程内执行，按 `(shellInstance, cmdID)` 为每条命令独立建立 stdout/stderr 管道（可在私有目录使用一次性 FIFO，读端先就绪，再对本次命令组重定向，握手后清除路径）。控制 FD 只接受当前 token 和 cmdID 的 `END`；不等输出 EOF。两个读循环从打开起绑定原命令，不在切换命令时改写接收者。窗口内收割在途数据，返回后仅向原命令有界尾缓冲或诊断 drain，迟到字节不改变已确认结果，不投给下一条；超限标截断并关闭旧读端，限制残留管道数量和存活期。超时移交连同读端、缓冲、资源门与进程组一起移交，结束或 Close 时回收。

**进程故障边界（G79）**：`END` 只证明对应命令返回，不证明全部后代已回收。进程组和资源门只属于当前存活实例；文件租约随进程退出不构成退出证据。

1. 受管执行（包括持久前台命令）按命令生成不复用的 JobID 与启动随机标识，所有状态经 C→W 记为不可投影的 `kind=job` 旁路。先预留额度、资源门、清单占用和结果空间，`starting` **Sync 后**才创建受控进程。启动守护是与被管进程组分离的短生命周期监督进程，不是常驻服务；持有子进程真实等待句柄，gax 独占存活管道写端，不允许子孙继承。启动门默认关闭，监督者先报告已阻塞的子进程与平台身份；C 等 `running`（表示已登记，尚不证明执行）**Sync 后**复核授权、停止和守卫才能发出执行许可。失败关闭许可、确认回收或登记 unknown，绝不重发。持久 bash 每条命令仍先同步本次记录，许可前不向 Shell 写入用户命令；进程身份沿用该 Shell 的监督记录，命令身份独立。前台记录为内部证据，不计后台名额，超时接管沿用该 JobID 与监督链，移交事实同步后才返回后台句柄。
2. 正常退出由监督者确认归属、收集真实退出与受管组回收事实。`terminal` 连同结果摘要、去重键和可达输出引用先同步，再释放对应资源/额度并向宿主发布确认；工具槽与作业结果仍各走原协议。若终结记录写失败，停止新副作用、明确未保存，不伪造已持久退出。父进程异常退出时，存活管道 EOF 触发监督者关闭启动门、尝试有界终止并等待仍受控的组。监督者本身故障、已脱离受控组、系统异常或平台不支持时不能保证自动清理；无法建立基本启动门和安全监督的后端拒绝受管启动，不能降级为无主执行。
3. 重开先扫描本会话所有分支上本地进程证据，而非只看叶上的 toolResult。无可验证终结（含只有 starting、已移交但无结果）的作业显示 `JobUnknown`、`NeedsReview=true`，只读仅投影；不按旧 PID/PGID 发信号，不自动接管、重跑、唤醒或假报成功。仅可信的原监督者终结证据可还原真实退出；任务曾返回 `ResultOK + JobID` 只代表移交成功。历史终结存在而结果 note 缺失时仅提供原作业诊断，不复活旧 Run。核实前禁止有冲突的新副作用、归档、删除和重绑，不因旧实例死亡或历史缓存淘汰解除阻断；未决项不受最近 256 个终态的淘汰规则限制。
4. 在同一受管数据根内，启动前先持久登记 `Manifest` 中的工作区占用索引，平台身份随 running 记录。其他实例派发前在同一工作区守卫下检查占用，无法确定身份或发现未决占用则拒绝冲突执行；确认并行且监督仍有效的服务遵守 G56。持有者异常退出后索引缺少终结证据一律保守阻断；索引孤项也可按 JobID 对账。跨数据根或非协作写者不受此协议约束。仅在终结或核实同步后移除索引，崩溃残留按同一身份幂等清除。`Jobs.ResolveUnknown` 要求本地用户明确核实并填写非空说明；只追加 `resolved` 证据，不能借此发送 OS 信号、重写真实结果或授予工程权限。相同 ID 和说明重复提交幂等，不同说明冲突。若工作区已失效，提供下述独占离线核实入口，避免重绑与核实互锁。

### 5.3 迟到结果判定表

| 来源 | 必须匹配的身份 | 不匹配处置 |
|---|---|---|
| 提交、释放与 LoopExit | instance、runID、loopGen、requestID（退出用该代栅栏） | 已提交不退回，旧代不得再签票或推进新状态；停止按冻结策略 |
| 审批与工作区写 | instance、Run、batch、ordinal、CallID、参数哈希、授权版本、目标资源版本 | 过期应答丢弃；未启动槽重新裁决，文件漂移拒绝写 |
| 视图与历史读 | SessionID、instance、viewEpoch；页面另验 pathEpoch、Generation、前缀 | 旧视图丢弃，跨代分页报 `ErrStale`，单纯追加不失效 |
| 模型流 `Delta` / `Final` | 当前 `instance`、`runID`、内部 `loopGen`、`turn`、`attempt` | 不进当前正文预览；已知 `Usage` 按原 `(requestID,Attempt)` 去重计入会话累计用量；释放连接与临时缓冲 |
| 工具槽完成 | 当前 `batch` 与 `ordinal`、调用前校验的 `Registration` 身份与授权版本 | 未终态时按原批次提交唯一 `toolResult`；已有终态时只追加绑定原结果的 `late_evidence` 旁路（若会话已 `Close` 或日志只读则保留在关闭诊断并明确报告未持久化），绝不投给同位置的新批次 |
| 压缩候选（配置写回按 metaSaved 行） | `instance`、预期 `pathEpoch`、`leaf` 与相关 `ConfigRevision` | 放弃候选，不写 `compaction` 条目；手动压缩失败或失效明确报告原因，不隐式重启新 Loop |
| 后台作业结果 | instance、SessionID、`OriginRun`、`OriginLeaf`、`JobID + completionSeq` | 仅有限作业、原 Run 未冻结且仍 running/waiting、原叶仍在当前路径时，写可见 `note(job_result)` 并登记未交付 EntryID；waiting 唤醒，running 留待下一边界。常驻、已停止、idle、其他 Run 或离开分支一律只旁路挂来源叶，不接管、不唤醒。终态事件与结果按键各一次 |
| 日志写回执 | 所属租约实例、`Generation`、连续 `Revision` 区间 | 只推进匹配代次的水位；旧 `Replace` 代次完成后发现已有新代次时报告冲突诊断，绝不回写覆盖新文件 |
| `SaveMeta` 元数据回执（`metaSaved`） | 会话 `instance`、C 下发的元数据任务序号、当前 `pendingNav`（若为选叶任务） | 实例已变（已重开）直接丢弃；属于当前在途元数据任务时按 C 串行状态提交或回滚对应 `pendingNav` 并写一次容量 1 `reply`；随后链式下发队列中下一个 `state.json` 写任务（带最新已确认的 `MetaCASRevision`）。`Close` 清理期间排在其后的关闭终态 `SaveMeta` 保证最后落盘 |

**作业交付（G59）**：进程完成不等于记录，更不等于消费。C 保留“已完成待写”和“已记录待交付”两组，后者按 EntryID 有序暴露为 `Snapshot.PendingJobs`。主请求构建时捕获模型可见路径尾和待交付集合，压缩不得覆盖未消费项。派发前在 C 复核可见尾、集合、配置和停止意图；变化则重建，旁路追加不触发无意义重建。提交用户组的预期推进与复核在同一串行点，后续变化按下一边界处理。主调用正常成功只消费本次实际携带的 ID；摘要、失败、截断、退避本身不得确认，旧请求重试成功也只确认其原集合。若结果在流中到达，`StopEnd` 后仍须再转一次 Turn；自然结束须无待交付、待写、交接或待等待的有限作业。终态检查与作业登记同属 C，停止优先；失败或停止不伪造交付、不自动启动，已记录事实留在历史，仍在途的迟到结果转旁路。

### 5.4 两阶段关停

1. `BeginDispose()` 同步设置原子 `disposed` 标志（此后 `Submit` / `SetModel` 等写入口立即返回 `ErrClosed`），注销 Runtime 内「新请求路由到本实例」的能力，按 §5.1 冻结停止（已有策略不改，否则 Interrupt），先冻结接纳与命令派生，再取消绑定 Run、独立压缩和待审批，向 C 信箱投 `disposeCmd`。
2. `Close(ctx)`：并发多次调用共享同一个 `done chan` 与结果变量（`sync.Once` 启动清理流程），调用方 `<-done` 或 `<-ctx.Done()`。清理流程由 C 串行信箱消息驱动推进（每一步只发起非阻塞投递或状态转移，不在 C 信箱循环里同步阻塞等待）：按 G77 收口在途接纳、等 L 退出并回收未提交认领（未提交输入按冻结策略持久化暂存或待取回批次）→ 仅对仍有可信监督句柄的任务终止并回收前台持久 Shell 进程组与本会话全部后台作业（含超时移交的旧 Shell 进程组）并取消工具执行 → 停派扩展并排空或隔离回调（`OnEvent` 不再接受新事件），按下述规则释放工具→ 把内存尾部补齐（含未配对的 `toolResult` 终态或 `unknown` 标记）发给日志写者并等待 `Sync` → 排空单飞元数据队列中已下发的任务后、最后把关闭时的选叶/草稿/暂存与已生效模型/审批选择写入 `state.json`（排在单飞队列末尾，保证不被迟到的 `SaveMeta` 覆盖；对应 `pendingNav` 调用方回包或按 `ErrClosed` 收口）→ 释放 `history.lease` 写锁 → 关闭订阅（发 `StateClosed` 或关闭订阅 `Next`）→ 释放 Runtime 会话表登记。清理上下文使用独立的有限超时（如 10s），不继承已取消的模型 ctx；清理超时仍未释放的租约保持锁定直到真实关闭完成，不提前解锁让另一进程写入损坏文件。`Close` 的调用方超时只解除该调用方等待。

**扩展退出（G73）**：每个 `Registration.New` 成功生成的实例归该会话所有；持资源者实现 `ManagedTool`。停止新调用、取消并等待执行/进度回调真实退出，按构造逆序仅调用一次 `Close(ctx)`；打开失败也释放已建实例。协议工厂创建的实例归 Runtime，持资源者实现 `ManagedProvider`。逻辑请求、摘要、连接测试先获得路由引用；新路由发布后旧实例停止新借用，最后一个借用者退出后才在 worker 上关闭一次。构造未发布、重载失败与 Runtime.Close 走同一回收路径。`Options.Providers` 是借用对象，由注入者在 Runtime 归还后关闭。不得在 C、目录锁或注册表锁内等待；超时报告未释放、保留引用与冲突隔离到真实退出，不重复关闭。

## 6. 事件、快照与重连

- `Snapshot` 与游标 `N` 在 C 的同一串行点捕获（`Cursor{Instance, Seq: 当前最新已编号 Seq}`）。`Subscribe(ctx, cursor)` 在 C 串行登记订阅并记录补发上界：若 `cursor.Instance != 当前 instance` 返回 `ErrStale`；若尚需补发且 `cursor.Seq + 1` 早于历史环最小序号，或游标大于当前尾部 `Seq` 返回 `ErrGap`（大于尾部说明客户端游标来自另一实例或本地伪造）；否则补发 `(cursor.Seq, 上界]` 事件并接着推送实时事件（通过统一的发送队列或「登记进订阅者列表时快照其补发尾指针 + 之后新事件入同一订阅队列」保证无空洞无重复）。
- 高频 `EventMessage` 文本增量可在 C 编号前按 `(turn, attempt, block)` 合并同一 Run 的相邻片段（如每 16ms 或累计 512 字节 flush 一次），但工具槽建槽、工具终态、审批建立/完成、Run 状态变更、输入 `Outcome` 变化、后台作业状态变更（`EventJobs`）、`EventConfig / EventInbox / EventView`、`EventSettled` 都是不可合并的边界事件。一旦分配 `Seq` 写入环就不可改写。慢消费者每订阅维护独立有界队列（256 条且 ≤1 MiB），写满标记 `overflowed`，由订阅 goroutine 向 `Next` 返回 `ErrGap`（或关闭并返回带 `ErrGap` 原因），不反向阻塞 C 或日志写者。
- **历史与 `Opaque` 隔离**：`EventHistory` 携带 `{EntryID, ParentID, Type, Revision, Verified, Written, Synced, SaveErr string}` 与面向 UI 的预览（不含 `Opaque`）；未超限的 `EventMessage` 终态只带 `EntryID` 与 `message.Message.Clone()` 剥离 `Opaque` 后的展示副本。完整含 `Opaque` 的值仅在 `coding` → 日志写队列内部信封中传递并写入 `history.jsonl`。
- **前缀分页（G54）**：首个 `HistoryPage` 捕获全树物理前缀上界 R、当时叶和路径版本；`Page.Revision` 与 `Page.View.Revision` 恒为 R，`Next` 绑定 instance、pathEpoch、Generation、R、当时叶和最后条目。后续页仅枚举该前缀，`Children`（只计推进分支）、`OnPath`、合法切点都按捕获值计算。普通追加不使游标失效或混入新记录；跨实例、切叶、重写、前缀不再可用或令牌篡改返回 `ErrStale`。切点写操作仍须验证当前完整 `Cut.View`，不得用旧页面授权覆盖新状态。
- **全量恢复与投递（G43/G44）**：配置、输入归属/草稿、选叶/压缩/保存状态变更分别发 `ConfigEvent`、`InboxEvent`、`ViewEvent`；失效通知提示重新取同一串行点的完整 Snapshot，不要求重放历史猜状态。`Pending` 按原序给出未提交模型输入，包括认领标记；`Streams` 保留未结束块的完整展示值。跨边界深拷贝，剥离私有块。恢复正文时以 EntryID 去重，若首个 Page 与快照路径不一致则重新绑定，追加通过事件补齐。
- **UI 游标不可混用**：泵连续消费每个 `Seq`，先折叠增量再提交不可丢转换，遇边界封存上一段合并槽，下一段不得覆盖已排队闭包引用的值。每视图有界排队，积压由泵暂停读取，溢出走 `ErrGap` 恢复。主线程只按有序转换进度处理状态，预览按 `(Run,Turn,Attempt,Block,Version)`，终端按独立网格版本；关闭块拒绝迟到预览。局部刷新绝不提高转换游标。只有完整会话快照可跳至恢复基线，丢弃已覆盖状态并从其 Cursor 重订阅；切视图先提升 viewEpoch 再 Release。
- 内部记录器（写日志）与策略 Hook **不订阅允许丢弃的观察环**：写日志走 C 直接发出的有序「日志写队列」（按 `Revision` 严格有序，写失败有重读核对与水位确认），`OnEvent` 订阅走异步尽力而为副本，两者互不替代。
- **后台作业事件**：`EventJobs` 载荷 `JobEvent{Job JobSummary, CompletionSeq uint64}`——作业状态每次变化发一次；unknown / resolved 是独立诊断（CompletionSeq=0），真实终态按 `JobID + completionSeq` 去重只发一次（`CompletionSeq` 与 `note(job_result)` 条目的 `completionSeq` 同值，非终态为 0）。`Snapshot.Jobs` 与 `Jobs().List` 同源，均包含服务标志，重连或 `ErrGap` 后靠快照补齐作业表，宿主不必轮询。作业输出不持久化每视图游标：重连后以 `Snapshot.Jobs` 为准，从 `ReadOutput(0)` 重放当前有界缓冲（每次读取带字节上限）。

**视图身份（G64）**：`Snapshot.View == Snapshot.Stamp.View`，其 Instance、Leaf 和 Revision 分别等于游标实例、当前叶和逻辑修订。`Event.Stamp.View` 是该事件串行点的视图。首页与快照比较完整 `ViewID`；不一致（含相同 Revision 的纯切叶）丢弃混合读，重新捕获。为避免连续追加时饥饿，`Observer.SnapshotPage` 在一次串行点捕获快照与首屏前缀，实际页面读取交 worker；后续用固定前缀令牌并从快照游标补增量。`MessageEvent.Version` 在每个已发布块更新时递增，`StreamPreview.Version` 同源。截断或断流在终止前把可见未完成块移至 `FailedStreams`，标失败、可重连，下一 Run、切叶、关闭即清，不写 JSONL，重开不恢复。

**超大事件（G71）**：C 在编号前计算冻结展示载荷的编码大小。超限只分配一个 Seq，发布 `EventReference`，携带原 Kind 和可用 EntryID；按事件的 `Stamp.View` 调 `HistoryEntry` 直取记录，未落盘从固定的逻辑尾读取。无条目的转换从同绑定、不早于该 Seq 的 Snapshot、`LookupInput` 或 `WaitRun` 恢复，审批必须保留请求身份且可在 `Questions` 核实。引用保留原 Stamp，作为不可合并屏障，不能再引用自身；单事件替换不触发 `ErrGap`。界面重同步不等于批准、重发或消费输入。

**定向回读（G89）**：`HistoryEntry` 使用与分页相同的前缀校验，允许纯追加，不得越过该前缀；跨代或切叶报 `ErrStale` 并重取 `SnapshotPage`。索引定位到 Offset/长度，worker 经 `Reader.ReadRange` 读取同代对象，不从头扫描。返回与列表同一展示投影、`InputID` 和 `At`，不透传原始私有数据。审批引用必须含 `RequestID`，重读 Questions 时仅仍有效的该 ID 可应答。`ReadOutput` 按字节游标返回实际起点 `From` 与下次游标；早于可读区时 `Truncated=true` 并从最早可读字节返回，不能以空串或 EOF 伪装没有丢失。

**事件事实与偏序（G75）**：下列箭头只约束同一身份，不规定无关槽之间的顺序。

| 场景 | 必须成立的先后关系 |
|---|---|
| 用户输入 | Pending 的 Meta CAS 成功 → `Accepted/Queued`（`OutcomePending`）→ 逻辑历史 `EventHistory` → `OutcomeCommitted` → W 确认 Sync、发布水位 → `OutcomeDurable` → 含该输入的主请求正常成功 → `OutcomeDelivered`。后者不是远端已读凭证。确认之前已停止或失败的已提交输入保留历史，报告 `OutcomeFailed` 和原因，不退回、不捏造 Delivered；输入未提交则按 §3.1 转移。 |
| 工具 | 声明逻辑提交 → 建槽；审批、资源、授权与相应水位齐备 → 执行；结果逻辑追加 → 槽终态通知 → 全批同步确认后才可发下一请求。取消未执行槽仍要配对，终态事件本身不证明 fsync。 |
| Run | 输入归属明确且前台槽收口 → 唯一 `RunResult` → 没有活动 Run、交接、独立操作或待发终态时 `EventSettled`。若后继已启动则等下一次静稳。`WaitRun` 不等静稳。 |

`Continue` 不生成新的用户消息，不伪造输入历史水位；成功主请求才终结对应回执。本地 `Handled` 只证明本地处理，派生 `FollowUp` 单独跟踪。`LookupInput` 返回最新 Outcome，重复 Submit 不产生新交接。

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
    Guard(ctx context.Context, sid message.SessionID, exclusive bool) (io.Closer, error) // 生命周期守卫，不是 history.lease

    Create(context.Context, message.SessionID, []byte) (Writer, error) // 首行完整且以 LF 结尾；目标已存在报 ErrExists
    Open(context.Context, message.SessionID) (Reader, error)           // 只读快照，不需要写租约
    Acquire(context.Context, message.SessionID) (Writer, error)        // 独占写租约（锁独立稳定租约文件）；成功后须重新读尾定位
    Delete(context.Context, message.SessionID) error // 独占且清单为 deleting 后删除日志与残余会话目录；缺失幂等，有写者 ErrLeaseBusy
}
type Reader interface {
    ReadRange(ctx context.Context, pos Position, n int64) (io.ReadCloser, error) // 同代 [Offset,Offset+n)，只读流持独立守卫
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
    Position   Position // 发布选叶时整个已同步前缀的末尾（空根同样取此前缀末尾）：界定已验证前缀与崩溃一致性，不用于推导叶
    Leaf       message.EntryID  // 选叶权威记录；"" 表示空根
    WorkspaceID      string // 绑定路径与目录文件身份
    Pending []message.PendingRecord // 持久交接，按 Order 升序
    Restores   []message.RestoreBatch // 待取回：稳定批次 ID + 原序输入，直到 ResolveRestore 提交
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
// 独立于可删除的 Meta、日志和 Blob，所有端口服从同一可见性决定。
type Lifecycle string
const (
    Creating Lifecycle = "creating"
    Ready Lifecycle = "ready"
    Deleting Lifecycle = "deleting"
    Deleted Lifecycle = "deleted"
)
type ProcessClaim struct {
    JobID message.JobID
    LaunchID, WorkspaceID string
    Service bool
}
type Manifest struct {
    Session message.SessionID
    Revision uint64 // 清单自身 CAS，独立于 MetaCASRevision
    State Lifecycle
    Claims []ProcessClaim
}
type Summary struct {
    Session message.SessionID
    CWD, Title string
    Archived bool
    CreatedAt, UpdatedAt time.Time
    EntryCount int
    ModelProvider, ModelID string
}
type MetaStore interface {
    LoadManifest(context.Context, message.SessionID) (Manifest, error)
    SaveManifest(ctx context.Context, expected uint64, value Manifest) (uint64, error)
    ListManifests(ctx context.Context, state Lifecycle) ([]Manifest, error) // 空状态枚举全部，供恢复/工作区占用检查
    LoadMeta(context.Context, message.SessionID) (Meta, error) // 不存在返回 ErrNotFound（或零值 + bool；统一返回 error）
    SaveMeta(context.Context, uint64, Meta) (uint64, error)     // expectedMetaCASRevision 乐观并发控制，返回新 MetaCASRevision
    ListMeta(context.Context, MetaFilter) ([]Summary, error) // 仅 ready 的轻量投影，含归档按过滤条件
    DeleteMeta(context.Context, message.SessionID) error        // 与 Store.Delete 一起用于彻底删除会话
}

type BlobStore interface {
    Put(ctx context.Context, sid message.SessionID, mediaType string, r io.Reader) (message.Blob, error) // 返回成功即完成校验、发布与耐久确认
    OpenBlob(ctx context.Context, sid message.SessionID, b message.Blob) (io.ReadCloser, error)
    DeleteBlobs(context.Context, message.SessionID) error // 独占删除全部对象，缺失幂等
    Sweep(ctx context.Context, sid message.SessionID, keep map[string]struct{}) error // 仅删除未标记对象及废弃临时文件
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
- 文件后端租约：会话目录为扁平 `~/.gax/sessions/<session-id>/`（无工作区维度），取得生命周期守卫后对其中固定文件 `history.lease`（锁文件名固定为该常量，不使用 `.lease` 别名）加 OS 文件锁（如 `flock`/`fcntl`），加锁后在锁保护内重读 `history.jsonl` 的真实尾部偏移并构造 `Generation` 校验；`Rename` 替换 `history.jsonl` 不影响 `history.lease` 上的锁（`history.lease` 本身不 rename、不写入会话内容）。进程内另维护一张规范化会话目录路径的活跃写者 map 防同进程绕过锁库。会话目录独立，复制用硬链时仅删除本目录的链接。生命周期守卫与 Manifest 必须位于会话目录之外，删除日志不能删除清单。

**生命周期守卫、发布与清理（G87）**：

1. 文件后端以数据根下按 SessionID 寻址的稳定锁对象实现进程内与跨进程共享/独占守卫，独立于 `history.lease`，不能随目录删除或换代重建锁。每个读写实例、复制源持共享守卫；创建及副本目标从预留到发布持独占守卫；`Reader.Snapshot`、导出以及打开的附件流要保有引用到实际 Close，即使原 Session 已关闭也不能提前释放。共享读不取写租约。多个会话按 ID 排序获取，统一顺序为生命周期守卫、会话写租约、工作区占用守卫（如需）、目录锁（如需）；冲突不在 C 中阻塞。注入的三端口必须遵守同一 Store 守卫域；内存后端提供相同语义。
2. `MetaStore` 是跨端口清单权威，文件后端将 `Manifest` 保存在独立于会话目录的私有文件，以 CAS、原子替换和目录同步发布。`Revision=0` 仅供创建；清单及同一会话的 Meta 变更串行核对，不共享版本号。`ListMeta` 只投影 ready 的标题、工作区、计数、时间、归档与选择，禁止返回消息、草稿、输入或授权。使用与 `SaveMeta` 的同一次发布可见的轻量摘要（或同版本派生索引，版本不符重建，不能拿陈旧摘要作影响确认）。`Runtime.List` 与 `Impact` 均由此读；同目录锁内发布引用，Impact 不反取会话锁。跨端口无法提供同一守卫与清单权威时拒绝装配，不退化成“各删各的”。
3. 新建、Branch、Fork：先检查目标身份从未存在并 CAS 预留 `creating`，再固定源快照与可达对象、持久发布目标 Blob、写日志并 Sync、CAS 发布 Meta，核验完整性后在目录锁内 CAS `ready`。只有 ready 可见、可打开、可计入模型引用。多会话守卫按 ID 排序，已持源守卫时不能阻塞反向取锁，使用非阻塞预约或释放临时预约重排后重验源视图。复制不转移活进程与未决占用，进程证据保留来源会话身份，只作历史。发布回执丢失按同 ID 核对，ready 不能回滚删除。失败或重启发现无持有者的 creating，独占后标 deleting 再清理，不自行授权、执行或猜测发布成功。若请求方超时，允许从 ready 列表找回已发布对象。
4. `Runtime.Delete` 非阻塞获取独占，锁内核验 ready、已归档、无实例/写者/活动工作及未核实作业，冲突 `ErrBusy` 或 `ErrJobUnknown`。持目录锁 CAS 为 `deleting` 即逻辑删除（从可见列表和引用消失），随后幂等 `DeleteBlobs → DeleteMeta → Store.Delete`，清理完成 CAS `deleted`。最终保留最小墓碑，不含用户正文、路径或授权，禁止复用身份。已 deleted 的重复删除成功，缺失清单不当已删。物理删除缺项视为已清理，部分失败报 `ErrCleanupPending`；按 ID 重调或启动时枚举 deleting 续清，不再要求 Meta 存在。CAS 结果不明先重读清单；无法确认时禁止破坏性动作。用户取消仅能取消逻辑提交前的工作。
5. 受管进程占用以清单中的 `(SessionID,JobID,LaunchID,WorkspaceID)` 为键，在同一数据根的短持工作区守卫下比较与预留；检查同根重叠工作区，不能排除冲突则拒绝。不在守卫内等待进程、C、扩展或用户。`Runtime.ResolveUnknown` 供原绑定失效时使用：仅 ready、无打开实例，独占生命周期守卫及写租约，按 §7.3 校验后在不进入项目、不重建 Shell、不发送请求的情况下记录人工核实；同 `Jobs.ResolveUnknown` 的身份、同步和清索引规则，仅限交互明确确认。`Archive(true)`、Rebind、Delete 均须先排除运行中及未核实占用；未决状态不阻止只读查看或上述核实。
6. `PutAttachment`、工具输出及正在复制的对象从发布到归属确定一直受当前实例/操作守卫保护。`Runtime.CollectBlobs` 只在关闭后独占执行；Close 释放所有借用和写租约后可尝试同一操作，冲突时跳过自动清理。仅处理 ready，未决作业先核实。校验全树所有分支、旁路、摘要、工具原证据、拟写基线、图片、作业与迟到证据及 artifacts、草稿、Pending、暂存、取回批次的引用，按 Blob ID 标记；任何损坏、读错、升级未知字段或归属不明时禁止 sweep。只清未标记对象与无活跃写者的临时文件；逐项确认删除后退还额度，失败保留未清项可重试。硬链按会话逻辑占用核额，不删其他会话链接。

**引用前的耐久屏障（G78）**：同目录私有临时对象流式限额、校验长度/类型/内容摘要 → 文件同步 → 不覆盖地原子发布 → 同步目录（新建层级也要确认父目录）。去重命中需验证现存对象且保证其耐久性；跨会话硬链须确认目标目录同步。任何一步失败或结果不明，禁止返回已可引用对象，禁止发布引用它的草稿、Pending、历史、核实证据或副本；相应接纳不消费输入来源。可重试前按内容核对并补同步或留待离线清理。自定义后端 `Put` 成功须提供等价可恢复性，内存后端只保证本进程。对宿主传入的 Blob 描述符逐一核实本会话可见性、全部描述字段与用途；不能把审计对象仅凭相同内容摘要提升为可外发图片。

**只读切面与定向读（G88、G89）**：共享生命周期守卫仅防删除。一次尝试依次捕获 ready 清单版本和 Meta A、同代固定日志快照、Meta B 和清单版本。前后须同一 ready/清单修订、相同 `MetaCASRevision`，位置与代次必须匹配所捕获文件的有效前缀；允许更晚的普通追加，绝不把追加混入已取流。明确版本变化或文件换代时关闭旧流并重新捕获，含首次最多三次，持续竞争报 `ErrReadConflict`，ctx 取消立即退出。稳定的跨代恢复窗口按 §7.3 有效 Header 锚做只读预览并标明待发布；无锚的稳定损坏按损坏报告，有活动替换且无法区分时只报读取冲突，不重试真实损坏、不写回。`Reader.ReadRange` 按该 Reader 固定视图的 Generation 和字节上界校验非负、溢出与越界；固定旧文件或报陈旧，不能在新文件沿用旧 Offset。读取只覆盖指定区间，流独立持有删除守卫至 Close。

### 7.2 原生 JSONL v1 线格式

文件首行为 Header（`id` 为 SessionID，不占 EntryID 与 Revision），后续每行一个 Entry：

```jsonl
{"type":"session","format":"gax","version":1,"id":"s1","generation":"g1","cwd":"/project","createdAt":"2026-12-29T08:00:00Z"}
{"type":"entry","id":"e1","parentId":null,"advance":true,"kind":"message","ts":"2026-12-29T08:00:01Z","payload":{"role":"user","inputId":"in-1","content":[{"type":"text","text":"修复测试"}]}}
{"type":"entry","id":"e2","parentId":"e1","advance":true,"kind":"message","batchId":1,"ts":"2026-12-29T08:00:02Z","payload":{"role":"assistant","content":[{"type":"toolCall","id":"cA","name":"edit","arguments":{"path":"a.go","oldText":"1","newText":"2"}},{"type":"toolCall","id":"cB","name":"read","arguments":{"path":"b.go"}}]}}
{"type":"entry","id":"e3","parentId":"e2","advance":true,"kind":"message","batchId":1,"ordinal":1,"ts":"2026-12-29T08:00:03Z","payload":{"role":"toolResult","toolCallId":"cB","status":"ok","content":[{"type":"text","text":"package b"}]}}
{"type":"entry","id":"e4","parentId":"e3","advance":true,"kind":"message","batchId":1,"ordinal":0,"ts":"2026-12-29T08:00:04Z","payload":{"role":"toolResult","toolCallId":"cA","status":"ok","content":[{"type":"text","text":"updated a.go (+1 -1)"}]}}
{"type":"entry","id":"e5","parentId":"e4","advance":true,"kind":"compaction","ts":"2026-12-29T08:05:00Z","payload":{"coversUpTo":"e4","usage":{},"summary":[{"type":"text","text":"已完成 a.go 修改并读取 b.go。"}],"model":"claude-x"}}
```

| 字段 / 条目类型 | 编码约束 |
|---|---|
| Header | `format="gax"`、`version=1`、`generation` 属于当前物理文件。整文件 `Replace`（迁移/修复）写入新 `generation`；`Append` 保持同一 `generation`。替换时须成对写 `recoveryLeaf`（允许空串）与 `recoveryCount`（捕获前缀的非 Header 条数），用于新代次已发布而旧 Meta 尚未切换时恢复；高于 1 的版本拒绝以可写方式打开 |
| Entry 外层 | `id` 非空唯一；`parentId` 为 `null`（仅根条目允许）或已出现条目 `id`；`advance`（默认 true）决定普通推进是否改变当前叶；`ts` 为 UTC RFC3339（展示参考，拓扑只看 `parentId`）。`kind`：`message` / `job`（受管启动与终结证据，仅旁路）/ `compaction` / `meta_change`（模型、审批模式变更展示记录，固定 `advance=false` 旁路、不推进叶也不参与配置状态恢复）/ `note`（本地命令说明、核实备注、作业结果等旁路或展示记录）/ `exec_start`（可选诊断用执行开始旁路记录，`advance=false`；不进模型投影，也不参与崩溃恢复状态裁决）。`parentId` 规则：`advance=true` 条目接**当前叶**；`advance=false` 旁路条目接当时的叶（所有作业旁路接 `OriginLeaf`，核实及迟到证据接目标结果），因此永不进入叶回溯链 |
| `message` payload | `{role, content:[...], inputId?, stopReason?}`（真实用户提交必有唯一 `inputId`；派生摘要/作业不伪造输入）；内容块类型：`text`、`image`（`blob` 引用）、`toolCall`（`id, name, arguments` 对象）、工具结果用 `role="toolResult"`（对应 Go 的 `Role="tool"`，外层携带 `batchId, ordinal`，payload 带 `toolCallId, status, content, images?, artifacts?, rawBlob?`，`synthetic:true` 标记崩溃修复补齐项；`content` 是模型最终可见文本（`AfterTool` 改写后），`images` 是 `Result.Images` 有序数组，每项 `{blob:{id,mediaType,size}}`，重开按图片用途校验；`artifacts` 来自 `Result.Artifacts`（模型可经 `read` 分页读取），`rawBlob` 来自 `Result.RawBlob`（工具原始完整输出，仅审计与 UI 展开，不进模型投影）、`opaque`（`scope, kind, data(base64)`） |
| 工具结果配对 | `batchId` 是该批助手消息条目分配的批次号。一批 `Call` 的结果条目共用该 `batchId` 与各自 `ordinal`；结果条目**不要求物理相邻**（批次中途可插入 `meta_change` / `note` / `exec_start` / 旁路记录），配对只按 `batchId` 归组 + `ordinal` 排序，每个 `(batchId, ordinal)` 只有一个不可改写的协议结果。可选 `kind="exec_start"`（`advance=false`）旁路仅供审计/诊断展示，不改变配对与恢复判定：崩溃重开对无持久化 `toolResult` 的缺失 `Call` 一律补 `status=unknown, synthetic=true`（不凭旁路或内存审批痕迹合成 `canceled/denied`）；运行期已持久化的真实 `ok / error / denied / skipped / canceled` 与上次修复已持久化的 `synthetic:true` 结果都视为已有持久化结果，原样保留、不重复补写 |
| `note` / `compaction` payload | `note`：`{source, modelVisible?, text, jobId?, completionSeq?, exitCode?, status?, artifacts?, verification?, evidence?, writeIntent?}`；仅有限任务的 `source="job_result"` 且 `modelVisible=true` 时投影为 `user` 角色文本 `[后台作业 <JobID> 完成 · 退出码 N] …`，`modelVisible` 缺省为 false 不进模型。`compaction`：`{coversUpTo, summary, model, usage}`；`coversUpTo` 是被摘要覆盖的最后一条路径条目，**无 `keepFrom` 之类第二切点** |
| `job` payload | 固定 `advance=false`，挂 `originLeaf`。`{sessionId, jobId, launchId, phase, originRun, originLeaf, workspaceId, service, commandId, process?, completionSeq?, status?, exitCode?, artifacts?, note?}`。`phase` 为 starting / running / handoff / terminal / unknown / resolved；`process` 含可验证的 PID、PGID、启动/引导身份与监督实例标识，不保存可执行命令或可复用控制凭证。`terminal` 按原作业唯一，人工核实只追加 resolved；均不进入模型。 |

`source="verification"` 的 note 固定 `advance=false, modelVisible=false`，`parentId` 接目标结果，`verification:{id,target,conclusion,text}` 独立绑定本会话 `unknown` 结果 EntryID，不靠相邻行或父链猜测。复制时随目标保留原关联；禁止产生孤立核实记录。已停止/换 Run/未授权交付的作业旁路与服务通知接 `OriginLeaf`。

`source="write_intent"` 的 `writeIntent` 保存 `{batchId,ordinal,resource,base?,intended}`，base 缺省表示创建前不存在，base 与 intended 为审计 Blob。`source="late_evidence"` 的 `evidence` 保存 `{id,target,status,text,artifacts?}`。两种 note 均为私有 `advance=false, modelVisible=false`，不向模型投影。迟到记录的 `parentId` 接目标结果。迟到事实按证据 ID 与内容幂等，目标必须是本会话已终结的工具结果；若该槽终态仍在途先等 C 裁决，绝不提前制造第二结果。旧身份回执不得投给新实例，日志关闭后明确报告证据未持久化。核实、迟到证据、拟写证据只随相应目标或批次复制，缺原父时挂副本内目标或对应声明。手动核实不会将 `unknown` 改写成成功。

**统一切点判定（G38）**：`internal/history` 对捕获前缀维护每个节点路径的开放批次及缺失 ordinal，旁路不可作目标，也不参与闭合。`Navigate` 选择用户消息先取父节点并复制草稿，其他消息取自身；`Branch` 只接受用户消息并取父节点；定点 `Fork` 取自身；压缩取 `coversUpTo` 并额外要求完整交互边界。解析后的空根合法，其他目标须是有效推进路径且调用组完整，包括推进父链上夹在 Call 与最后一个结果之间的 `advance=true` 可见 note 也不能切（它打断了路径上的工具段）；只以 `advance=false` 挂当时叶而不在目标父链上的旁路 note 不影响最终结果选择——当最终结果已闭合全部 Call 时，最终结果可选，模型投影剔除该旁路并按 `ordinal` 排列结果。所有操作共用同一个纯判定，错误返回 `ErrConflict`，不启动写盘或合成修复。整树复制保留原选叶，校验其闭合。选择器展示的能力位不能替代 C 在提交时的前置校验。
**模型投影算法（`internal/history` 纯函数，可 fuzz）**：
输入为沿 `leaf` 回溯 `parentId` 到根再反转得到的链；旁路记录（`advance=false`）不是叶的后代，天然不在链上。

1. **先过滤**：剔除不进模型的条目——`job`、`meta_change`、`exec_start`、`modelVisible` 缺省或为 false 的 `note`、以及任何内部记账条目。`note` 中 `modelVisible:true` 且 `source="job_result"` 的作业结果保留，编码为 `user` 角色文本消息。
2. **累积压缩（G83）**：`coversUpTo` 必须是当前路径中早于压缩记录的有效完整交互边界。首次取可见前缀；后续切点必须严格前进，摘要输入为上一有效摘要和其覆盖点之后至新切点的完整可见增量，不重复读取旧前缀，不漏掉上一摘要，不能包含未交付输入或未消费作业。全路径校验每个覆盖关系，不合法时禁止发送。投影只使用最后一条有效累积摘要作为 `user` 文本，随后保留新切点之后全部可见消息；压缩记录自身不再次转成消息。跨分支仅使用本路径摘要。派发摘要前按其实际目标重编码并独立验权、预算和附件能力；摘要自身溢出直接失败，严禁递归压缩。复核覆盖点、可见尾、待消费集合、目标与收益再提交；失效保留旧投影。
3. **工具结果归组**：按 `batchId` 排在所属助手消息之后，同组按 `ordinal` 升序；重放已有 EntryID 只确认原提交、不再 Append。物理日志出现同一槽的第二个协议结果视为损坏，隔离只读而非推测优先级，迟到事实遵守 G86。
4. **配对校验**：输出给 `Request.History` 前检查每个 `role=assistant` 的 `Call` 后面紧跟的投影工具结果恰好覆盖该批全部 `Call` 的 ID（`CallID` 匹配，`Result.For` 配对）；不足则该路径不可用于发模型（若是内存活路径则先由 C 补齐槽位，历史重开先走修复）。
5. **`Opaque`**：仅保留 `Scope.TargetID` 非空且与当前实际绑定（含世代、来源及模型）完全相同的块。主请求和摘要分别判定；其他剥离后重编码，必要语义不可表达则发送前失败。

### 7.3 写失败、水位与重开修复

- C 在内存中按写队列投递顺序为每条入队日志条目分配**连续逻辑 `Revision`**（从当前实例基线起连续递增 1 或恢复初值，**含 `advance=false` 旁路条目**，保证写者确认区间无空洞；`Revision` 是逻辑顺序号，不作为字段写进 JSONL 行，也不依赖文件字节偏移），并通过有序写队列发给 W；纯 `Navigate` 切叶不追加条目、不分配逻辑 `Revision`。W 按序 `Append`；多个小 `Append` 可以合并一次 `write(2)`，但若合并写返回部分字节数，W 在同一租约下重读当前 `Offset` 之后的字节，与预期拼接字节逐字节比对：完全一致则确认全部写入；部分匹配则截断该临时脏尾前**禁止**直接覆盖，改用按 G48 写恢复基线并用 `Replace` 原子重写完整已知前缀（新 `Generation`）恢复一致状态，再续写后续条目。无法恢复一致时停写并上报「未保存 + 持久性未知」，C 暂停新副作用但允许用户查看与导出内存尾部。**打开恢复初值（G57）**：令 k 为从 Header 起可连续校验的非 Header 条目数。初始 `Revision = Written = Verified = k`，`Synced = 0`（未确认，不是证明未保存）。只读打开保持此语义，不刷盘。可写打开持租约重读，对最终选定的完整前缀显式 `Sync`，包括没有任何修复的路径；成功后才将 Synced 推进至 k（含修复时为 k+s），才可发布新 Meta 或可执行实例。失败返回保存错误，仅允许重新只读查看，不清输入、不派发副作用。每次实例重新建账；复制按新文件的已写入顺序从 1 编号。
- `Sync(pos)` 完成后 W 回报「已同步到逻辑修订 R」，C 用连续区间账本推进 `Snapshot.Written` 与 `Synced`（只有从当前连续起点不间断确认才前进，防跳号虚报）。C 发布选叶 `SaveMeta` 前确认 `Meta.Position.Offset` 之前的日志已 `Synced`；有效水位 `Synced ≤ Verified ≤ Written ≤ Revision`，完整已验证的本地编码与连续写入确认可同步推进 Verified，不能据此推断 Synced。
- **重开修复细节**（`Acquire` 后、运行 L 启动前完成）：
  1. 校验完整行、索引、批次和代次。`Meta.Position` 指发布时捕获且已 Sync 的**整个日志前缀末尾**，绝不是被选择节点的偏移；`Leaf==""` 表示选空根，只有前缀本身为空时才是 Header 行尾。代次、行边界、Leaf 属于该前缀的有效路径（或空根）均成立时直接采用 `Meta.Leaf`。否则优先采用当前 Header 中校验通过的 `recoveryLeaf/recoveryCount`（计数范围、叶存在性及路径同样校验），标记 Meta 待修复；两者都不可用仅允许从头回放作诊断预览并报告 `LeafRecoveredFallback`，禁止将猜测选叶发布为可写。从选定前缀**之后**续演，`advance=false` 不动叶；有可信基线时只接受以当前叶为父的推进，断链隔离只读，无可信基线时按物理顺序采用有效推进条目的显式拓扑。不得以位置反推 Leaf。旧 Meta 其他可验证字段仍保留。
  2. 以当前叶路径上最后一个 `compaction` 覆盖点之后的路径尾部做未闭合检查：对该尾部内所有助手 `Call` 批次（按 `batchId` 归组，不要求物理相邻），找出没有**任何已持久化 `toolResult` 条目**（含上次修复写入的 `synthetic:true` 条目）对应 `toolCallId` 的调用项——已有真实结果或已有合成结果者一律排除，保证第二次打开不重复补写。
  3. 仅对缺项按 ordinal 补 `status=unknown, synthetic=true`，文本为「会话中断，工具是否已执行及副作用未知，请先检查现场（副作用未知，勿盲目重做）」。不凭 `exec_start` 或内存审批推断执行结果。不论是否缺项，截断尾行均先在同租约下将原件完整备份为 `history.corrupt-<ts>.jsonl`，备份失败不动原件；只在待发布的新副本中丢弃坏尾。中段损坏不能伪装为尾部截断。需要补项或清坏尾时，以完整前缀、修订后的 Header（新 Generation、修复后选叶与计数）和补项一次 `Replace + Sync`，再 CAS 发布 `state.json` 的新 Position 和 Leaf。若仅 Meta 过期则先 Sync 有效前缀再校正 Meta，绝不再次 Replace。修复补项从 k+1 连续编号，真实和 synthetic 结果均计入配对。
  4. 只读 `Open` 或 `ReadOnly=true` 跳过所有写入、Sync 与持久对账：在展示投影里为缺失调用生成临时虚拟 `unknown` 结果保证界面能渲染配对，但不写回文件。
  5. **Pending 对账**：在发布可写实例前，对上面已同步的完整物理前缀建 `inputId` 唯一索引，包含压缩覆盖和未选中分支。`Meta.Pending` 中已命中且文本及附件一致的只解除交接，不重投；未命中项按原 Order 一次性转入暂存（保留 InputID），不得自动开 Run。重复行、同 ID 不同内容或多重持久归属隔离报错。按最新 Meta 一次 CAS 完成移交与移除，失败停止可写打开；回执丢失时按 G42 核对。可与第 3 步的 Meta 发布合并；分开时任一步崩溃都重复对账，不凭草稿内容或 PromptID 判重。只读预览可展示未决项，不声明已恢复。
  6. 以 `Manifest.Claims` 和全树**本会话**的进程记录并集按 `(SessionID, JobID, LaunchID)` 核对，跨实例不凭 OS 编号推断归属。无终结的启动或移交依 §5.2 生成失联事实，允许安全查看、明确核实，不给旧作业重发、认领或自动启动模型的权限。副本保留的其他会话进程记录永不转为本地所有权。

**跨文件发布与副作用屏障（G47/G48）**：

- C 分配 `Revision` 仅表示入队，W 的 `Written` 表示实际完整 Append，`Synced` 表示该连续前缀 Sync 成功，三者不能互代。工具声明先 Append 确认再执行，任何 write/exec（包括转后台前的首次执行）还须 `Synced >= 声明修订`，审批或排队不能绕过。整批结果完成先后分别立即追加，下一次 `Generate` 前等 `Synced >= 该批最后结果修订`。可合并刷盘；L/调度器带取消等待水位通知，C 继续响应控制。失败暂停新副作用与依赖此历史的模型请求，暴露未保存结果，不重发工具。`settled` 仍不是保存成功证明。
- 进程退出后只能依赖实存可验证记录；断电只承诺已成功 Sync 的前缀与已完成目录同步的发布。副作用本身不与日志原子提交，只有声明存活时缺失结果一律 `unknown`。发布所有新代次（含部分写恢复、迁移、分支复制）时把该次**一致性切面**的选叶和记录数嵌入 Header，按新 Header 实际长度重新计算 Offset。替换与该会话 Meta 发布互斥，旧代次回执不得覆盖新代次；新日志发布前中断保留旧代，发布后 Meta 提交前中断走步骤 1 的 Header 基线，不能靠第二次合成来推进叶。完成目录同步和 Meta 确认前不开放新副作用。

## 8. 内核验证项与契约缺口表

### 8.1 验证项（实现必须提供的证据，不是已运行测试）

可移植 K 项先以「离线 `Provider`（带精确屏障）+ 内存 `journal.NewMemory()` + 手动 `Clock` + 可控工具」驱动，再把关键路径替换为文件 Store、真实 bash 子进程重跑；竞态用测试屏障停在指定边界，不用 `sleep` 猜顺序。用 `-race` 跑相关包；JSONL 解码、父链切点、工具结果按 `batchId` 归组重排与旁路过滤、重开修复用 fuzz 测不变量。

| 项 | 最小反例与判定 | 批次 |
|---|---|---|
| K01 接纳与取消幂等 | 并发同 `PromptID` 提交（同内容与不同内容）、提交与 ctx 取消同时发生；按派发前后核对持久归属，至多一次入队。运行中 `Prompt` 必拒绝；`Steer` 指向过期 `Target` 拒绝。`Continue=true` 在运行中拒绝、空历史拒绝，续跑不追加用户消息；命中 `Command` 的输入在运行中也按命令处理且同 ID 不重复执行副作用。`WaitRun(r1)` 在 r1 完成 r2 紧接启动时只返回 r1 结果；`WaitForSettled` 只在无队列、无认领交接后返回并给出 `settled` 游标 | 批次 1 |
| K02 认领撤回与汇合无死锁 | 屏障停在「L 持有 `claimID` 未提交」时并发 `Abort(Withdraw)` 与 `Abort(Interrupt)`：结果与 §3 表一致，无重复草稿，无丢输入；L 在 `askCoordinator` 等待时 C 处理其他任务并触发取消，L 在超时内退出且 C 从不阻塞。`claimID` 重复 `commit`（回包丢失重试）历史只追加一条 | 批次 1 |
| K03 工具批次乱序与证据落盘 | 并发上限=1 时验证串行，上限=4 时验证乱序：A（慢写）/B（不同路径快写）/C（等 A）混合审批拒绝与 Hook 超时；B 的 `toolResult` 在 A 完成前已 Append 进 Store；模型投影严格为声明序 A→B→C；未知范围 `write` 与已知路径 `write` 不并发（3×3 冲突表）；批次中途插入 `meta_change` / `note` / `advance=false` 旁路记录后投影仍为声明序且不拒发；在 A 未完成时杀掉模拟进程（不跑正常 Close）重开：B 的真实结果不被覆盖或补成 `unknown`，所有无持久化 `toolResult` 的缺失项（无论是否写过 `exec_start`）均补 `status=unknown, synthetic=true`，不合成 `denied/canceled`；连续打开两次比对第二次文件字节与条目数完全不变 | 批次 1 |
| K04 后台 Shell 唤醒与双 Shell 隔离 | 后台作业在派发函数返回前完成、在接管确认前/后重发完成通知：只投递一次；`bash` 超时转后台时该槽以 `ResultOK` 终结并给出 `JobID`；可交付的有限作业结果写成 `note(modelVisible, source=job_result)` 而非 `toolResult`，唤醒后下一次 `Generate` 的 `History` 通过完整配对与 Provider 编码；`idle` 时默认不自动起模型请求，`waiting` 时交付续跑，Run 仍在 `running`（模型未让出）时完成的作业以 `advance=true` 写入当前叶并在下一 Turn 的 `History` 可见；`waiting` 期间提交 `Steer` 立即重启 L 并在新 Turn 交付、不等作业；`originLeaf` 非当前祖先只写旁路不唤醒新分支；作业状态变化与终态各发一次 `jobs` 事件且终态按去重键不重复，`Snapshot.Jobs` 与 `Jobs().List` 一致；**G16 持久 Shell 所有权**：真实 bash 下连续两次 `cd`/`export` 后新命令可见上条 `cwd` 与变量；`sleep 1 &` 类孙进程继承控制 FD 时前台仍在收敛窗口内完成返回（不等孙进程退出）；前台命令超时转后台后旧 Shell 不被复用接收新前台命令——新前台 Shell 按最后同步 `cwd` 就绪，但必须等旧有限任务退出释放门后才能执行冲突命令，转后台结果文本如实说明环境变量/别名未迁移，旧命令最终经旧控制 FD `END` 帧返回真实退出码与输出且不重复交付；超时 `terminate` 或 `Abort` 杀掉进程组不留孤儿 `sleep` 且绝不重发；显式后台命令不占用持久前台 Shell；用户 PTY 与 Agent Shell 互不影响 | 批次 1（双 Shell 后端）/ 批次 2（用户 PTY 桌面联测） |
| K05 视图快照、环溢出与 Hook 隔离 | 快照与订阅之间插入完成事件，再溢出历史环：订阅端要么连续读到无空洞事件，要么拿到 `ErrGap`/`ErrStale` 并靠 Snapshot+HistoryPage 恢复，不重复批准审批；`BeforeRequest`/`AfterTool` 注入 panic 与超时：按策略保留原行为或否决请求，不落 `Opaque` 到 `Event`；`OnEvent` 永久阻塞消费者不影响会话完成与落盘 | 批次 1 |
| K06 树与存储一致性 | 使用当前 Cut.View 与显式草稿决定，选旧叶后只切叶不发消息再重开（含 Navigate 到中间叶与空根 `Leaf==""`）：`Meta.Leaf` 为权威，重开后叶与 `Snapshot.Leaf` 一致；纯 `Navigate` 前后逻辑 `Revision` 与 `Written/Synced` 不变、`pathEpoch` +1，重开初始 `Revision` 等于已验证前缀非 Header 条目数；用存储执行器屏障卡住 `Navigate` 的 `SaveMeta` 时 C 信箱不阻塞（查询与 `Respond` 正常处理、`metaSaved` 回执走优先控制槽），期间并发 `Navigate` 返回 `ErrBusy`、启动新 Run 的 `Submit` 回执 `Rejected(nav_in_progress)`、`SaveDraft` 返回 `ErrBusy`，调用方 `ctx` 超时离开后释放屏障 C 仍把内存叶与 `state.json` 提交一致；`SaveMeta` 失败时内存叶不变；`pendingNav` 在途时发起 `Close` 不会在关闭写 `state.json` 后被旧 `SaveMeta` 覆盖选叶；追加 `advance=false` 旁路用量记录且水位 `Written/Synced` 连续推进；写队列中途注入 `Append` 部分字节与磁盘写失败；双进程 `Acquire` 争用只有一个拿 `history.lease` 租约；`Replace` 后旧 `Writer` 拿旧 `Position` 再 `Append` 必须被拒绝（代次不匹配） | 批次 1 |
| K07 释放与扩展权限边界 | 日志写者被测试屏障阻塞时两个 `Close` 并发、其中一个 ctx 超时：另一个继续等真实清理完成，租约未提前释放，会话写入口立即 `ErrClosed`；`Interactive=false` 下任何需审批工具都返回 `ResultDenied`；`Command` 与 `Hooks` 无法取得绕过审批执行工具的能力；`Inbox` 只能操作未认领项、暂存与草稿，不能释放已认领未提交项 | 批次 1 |
| K08 会话目录、配置信任与资源发现 | `Runtime.List` 只读 `MetaStore` 即给出 `CWD / Title / EntryCount / CreatedAt`（不打开日志）；`Archive` / `Delete` 的 `ErrBusy` 边界成立且删除会清理本会话 `blobs/`；项目配置只能收紧（`yolo`→`write` 生效、试图放宽硬拒绝被拒）；损坏 `config.yml` / `models.yml` 报具体文件与行号不伪装空配置；`.env` 默认禁读且 `read` 不能绕过；Skill 同名按项目 > 用户 > 内置裁决并记录来源；无工作区启用或目标确认步骤；目录或文件身份变化不再撤销执行状态，工作区缺失仍可只读预览；可写 `Resume` 路径漂移报 `ErrWorkspaceChanged`，显式 `Rebind` 后才按新目录重启并清除已存审批选择；**G31 配置持久化与恢复**：`SetModel/SetThinking/SetApprovalMode` 在屏障卡住 `SaveMeta` 时 C 不阻塞，成功落盘提交后才改变生效选择并返回单调 `ConfigRevision`、落盘失败保留旧值；重开后恢复持久化的模型/Thinking/审批模式，优先级为 `OpenOptions.Model` > `Meta` > 全局默认（审批为 `OpenOptions.ApprovalMode` > `Meta.ApprovalMode` > 分层 `approval_mode` 默认 `yolo`，再与 `approval_floor` 取严）；`Navigate` 切叶后模型/审批不回滚，`meta_change` 为 `advance=false` 旁路不进叶链，`Branch`/`Fork` 新会话复制源会话当前选择；所选 Provider 被停用/删除后历史会话照常打开且下次模型请求明确报错要求改选、不静默换模型 | 批次 1 |
| K09 写前版本复核与编辑协议 | `edit` / `write` 在磁盘指纹与读取时不一致时拒绝写入并返回最新片段，已知冲突不发布，不承诺对未参与锁协议的编辑器提供原子 CAS；写后返回真实 unified diff；`edit` 两种表示（`replace` / `patch`）按配置二选一投影；多文件部分失败如实逐文件报告、不谎称全批回滚 | 批次 1 |
| K10 模型目录 `Catalog` 与连接测试（G30） | CRUD 与全局默认：`SaveProvider`/`SaveModel`/`RemoveProvider`/`RemoveModel`/`SetProviderEnabled`/`SetDefaultModel` 原子写 `models.yml`（文件权限 `0600`）并推进 `CatalogRevision`，`ID`/`APIType` 更新被拒改，`Enabled` 不被 `SaveProvider` 覆盖；`expectedRevision` 不符或外部编辑器改动磁盘文件指纹时返回 `ErrCatalogConflict` 且不覆盖；损坏 `models.yml` 时 `View.LoadError` 带文件与行号、`Providers` 为空，所有写方法返回 `ErrCatalogCorrupt` 且原文件字节不变，`Reload` 在修复文件后恢复并发布路由快照。默认与影响联动：`SetDefaultModel` 拒绝停用或缺密钥目标、允许显式清空；停用/删除命中全局默认时原子清空为留空、不自动换默认；`Impact` 合并 `ListMeta` 未打开会话与打开会话按 `SessionID` 去重给出 `SessionCount` 和不超过 5 条标题样本，`DefaultAffected` 准确，`Remove*` 要求 `ImpactToken`，若目录或引用集合已变须拒绝并重查。连接测试：缺密钥、已停用、无模型时 `InvokedProvider=false` 且假 `Provider` 调用计数为 0；正常调用假 `Provider` 时捕获 `Request` 断言 `MaxAttempts=1`、`Attempt=1`、`ToolChoice.Mode=="none"`、`Tools` 为空、`History` 仅 1 条固定测试消息且不含目标会话的任何历史文本/AGENTS.md/附件、15s `Deadline` 设置，且会话 `history.jsonl` 无新增条目、无新 `RunResult`、无任何 `Snapshot.Usage` 增加、不发布会话 `Observer` 事件；适配器失败原因含密钥子串时 `Reason` 已脱敏；`demo` 服务商本地 `Attempts=0` 成功；保存新 Endpoint 后新会话下一请求直接按新 Provider 实例解析，在途假 `Generate` 继续持有旧实例直到结束 | 批次 1 |
| K11 空根不回弹 | 在 U1→A1→U2→A2 上 Navigate(U1, replace) 后重开两次均为空根、草稿 U1，Position 仍在 A2 之后；从空根追加 U3 后只重演 U3，不复活旧分支。 | 1C |
| K12 路径闭合 | 构造 Call(A,B)→结果 B→可见作业 note→结果 A，另插旁路。中间节点及旁路不能选，拒绝时日志、草稿和叶不变；最终结果可选，按 A/B 投影。 | 1C |
| K13 定向停止 | 在读取 r1 句柄后暂停 Abort，终结 r1 并启动 r2 后放行；r2 流和工具均未收到取消。再测 waiting 唤醒换代，同 Run 首策略不变。 | 1B |
| K14 未读认领 | 分别卡在入队后签票前、签票后回复未读、提交后回包前取消；前两者输入回收各一次，后者仅一条历史，旧代请求不能再签票。 | 1B |
| K15 取回交接 | 调用方超时且用户另写草稿后重开，取回文本/附件顺序完整；用旧草稿修订合并报冲突，批次仍在；分别确认合并或转暂存，重复确认不产生第二份。 | 1B / 1C |
| K16 元数据重算 | 模型 A→B 写失败，后续 Thinking 成功；重开仍为 A 且新 Thinking 生效。再注入选叶失败、无关暂存更新、Close 和 rename 后回执丢失，内外一致或明确停写。 | 1B / 1C |
| K17 仅用 SDK 恢复 | 销毁宿主本地状态、令订阅溢出，在新观察者复原模型、审批、Thinking、待发/已认领、草稿附件、取回、完整流式块、压缩和保存错误；迟到接纳不清新草稿。 | 1B / 1E |
| K18 跨边界合并 | 冻结 UI 泵，按 10 预览、11 审批、12 预览入队；恢复后审批只建立一次，预览为 12。混入撤销、终态、换标签和终端刷新，旧块不复活。 | 2 |
| K19 跨 Run 的旧作业 | r1 后台仍运行时 Abort，在原分支启动 r2，在 r2 running 时交付旧结果两次；另用可控作业屏障覆盖 r2 waiting；仅一条旁路和一次终态通知，不进请求、不唤醒。 | 1D |
| K20 删除影响确认 | Impact 后另一个会话选择该模型、等量交换两会话引用、切换默认、重用其他目标令牌分别拒绝。两个进程同指纹并发写，先提交者保留，后者报冲突；刷新重确认后可删。 | 1E |
| K21 执行与刷盘 | 分别阻塞声明 Append、Sync、结果 Sync，确认前两处写/执行次数为 0，第三处下一请求次数为 0，控制面可用。断电模型丢弃未同步尾部，已执行缺结果补 unknown 且不重放。 | 1D |
| K22 跨文件中断 | 分别在 Replace 发布前、目录同步后但 SaveMeta 前、Meta 发布后中断；中间叶与空根均正确；含坏尾无缺项也备份修复。第二次重开不重复补写、Generation 稳定。 | 1C |
| K23 截断工具批次 | 无调用、仅完整调用、仅残缺调用、完整与残缺混合四种截断均零工具执行、零合成结果、无截断助手入历史；failed 后显式 Continue 从完整路径开始。 | 1E |
| K24 失效工作区 | 移动原目录后按 ID 只读查看不启动 Shell、不写盘；可写 Resume 拒绝，旧路径期望不符或有写者时重绑失败；确认新绑定后按新项目收紧并清除已存审批选择。 | 1C |
| K25 多模态能力 | 假 Provider 能读本次图片；伪造大小、其他会话对象、仅审计的 rawBlob 均拒绝。取消与正常返回均关闭泄留流，旧能力不能用于下次 Attempt。 | 1E |
| K26 工作区互斥 | 同批 edit→bash 及另一会话改同一文件不得交错；反序未知读与已知写也互斥；独立路径可并发；有限后台移交不放锁，取消等锁不卡 C，用户 PTY 改动触发写前拒绝。 | 1D |
| K27 输出归属 | 真实 bash 命令结束后回收遗留后代；由测试拥有的受控旧管道写端在下一命令开始后向两路写唯一标识，不依赖允许孤儿继续执行。验证新命令输出无污染，前台不等 EOF，移交、取消及 Close 真实回收受管组。 | 1D |
| K28 稳定分页 | 翻页间追加消息和旁路；枚举原前缀无重漏、OnPath 和 Children 不漂移。换叶、Replace、重开后旧令牌各报 ErrStale，旧修订切点不能写。 | 1C |
| K29 资源与身份 | 用小额度分别耗尽活动 Run、后台、输出/完成缓冲、Blob 及失控回调；控制面仍可停止、额度不提前释放、无半发布引用，真实回收后可再次接纳；旧代回执不污染新实例。 | 1B / 1D / 1F |
| K30 服务与有限任务 | 有限后台移交后挂起同根第二会话写和前台命令，超时终止回收后均可推进。服务在项目禁用、非交互、拒绝时零启动；逐次明示批准后常驻时可编辑、运行测试且原 Run 可结束，终止或 Close 后进程回收。 | 1D |
| K31 重开同步 | 保留 Append 后未 Sync 的完整行并重开。只读 Verified=Written=k、Synced=0，文件无写入；可写 Sync 卡住时不发布，失败不派发也不清 Pending，成功才确认 k。 | 1C |
| K32 崩溃交接 | 对草稿、暂存重发、运行中 Steer 分别在接纳 CAS 前后、签票后、整组部分写、历史 Sync 后和清 Pending 后中断。重开两次每个 InputID 恰有一份可恢复归属；未命中只转暂存，不执行，已命中不重投。 | 1B / 1C |
| K33 作业实际消费 | 在 BeforeRequest、发送后、StopEnd 之前分别注入最后作业结果。构建期重建、流中另起一 Turn；只在携带该 note 的主请求成功后清对应 ID。摘要、旁路、退避均不误消费，停止先赢不唤醒。 | 1D |
| K34 绑定与策略 | 同路径替换目录后只读可读、可写 Resume 与 Rebind 按显式身份校验；无工作区启用/撤权状态。默认 yolo 与分层 approval_mode 生效，Set 低于强制下限报冲突；硬拒绝在 yolo 仍有效；Interactive=false 需确认调用拒绝。 | 1B / 1C |
| K35 压缩身份 | 空闲摘要期间发 Prompt、Navigate、Fork、重复压缩均不越过互斥。等待方超时不取消，按 OperationID 取消或 Close 不写摘要、无虚假 Run；旧 ID 不影响后继，waiting 明确拒绝。 | 1E |
| K36 可重放与次数 | 首次安全 429/529 的 Attempts=1 仍可由 ai 发下一次 Generate，每次本地上限 1；不可重放、已输出、目标改变、预算耗尽均无下一次。溢出至多压缩一次且不重置账本。 | 1E |
| K37 协议工厂 | 自定义协议注册后可枚举、建服务商、Reload 和测试；保留字与重复键报错。验证真实 YAML snake_case 往返，camelCase 拒绝，捕获两内置适配器与工厂的最大输出及 Thinking 预算映射。 | 1E |
| K38 观察切面 | 快照与首页间纯 Navigate，Revision 相同但 View 不同，拒绝混拼；原子首屏与后续增量不重漏。块版本连续，失败预览在 Gap 后存在，换 Run、切叶或重开后消失。 | 1B / 1C / 2 |
| K39 核实证据 | 对 unknown 追加三类核实，重复 ID 不重复，冲突、非 unknown 和只读均拒绝；重开及按目标复制后关联不漂移，原结果字节不变，模型请求不含核实文本。 | 1C / 2 |
| K40 删除与只读 | 另一进程仅持只读句柄或其未关附件流时 Delete 返回 Busy。分别在墓碑、Blob、Meta、日志清理后中断，未标记则仍可见，已标记不复活；重试独立三后端最终清理。 | 1C |
| K41 孤儿回收 | 反复添删附件、模拟日志发布失败；活跃流期间不清。关闭后清孤儿并归还额度，保留所有分支、草稿、取回、Pending、原始证据及硬链副本；损坏时零误删。 | 1C |
| K42 Run 上限 | 下调每项预算，脚本循环正常工具响应、重复拒绝、重试、摘要、未知用量与 waiting 唤醒。到界不再请求；已有进展时自动开启新窗口续跑（最多 16 窗口），无进展、新窗口仍不足或窗口耗尽给出 run_budget 或 no_progress，等待不扣费，自动窗口耗尽后只能手动续跑。 | 1A / 1E |
| K43 信任目标 | 向宿主注入测试凭据及启动变量，检查所有 Agent 子进程均不继承，文件、搜索和 Skill 路径别名同拒绝。退避时换 Endpoint、来源或删除重建同名目标，均无重试，旧路由重试不能越过；新请求按新绑定复核。 | 1D / 1E |
| K44 消息容量 | 按转义后字节测单输入 256 KiB 和含认领的总量 4 MiB 边界及各超 1 字节；超限不清原稿、不阻塞。单事件超 256 KiB 变同 Seq 引用并能恢复，无伪 Gap、无重复审批。 | 1B |
| K45 缓存与资源 | 跨过正文和回执热容量，逐出后分页仍正确，同 PromptID 不重复执行。工具初始化中断、并发 Close、路由重载及最后借用者退出交错，拥有实例只关闭一次、借用实例不关闭，超时不提前释放。 | 1F |
| K46 CLI 闭环 | 真实临时目录用 chat --resume 打开，批准与拒绝、取回合并/暂存、终止作业与压缩；只读 show 不执行。分别验证正常、任务失败、参数或配置错误、用户停止退出码 0/1/2/130。 | 1F |
| K47 事件证据 | 屏障依次停在接纳 CAS、逻辑追加、Sync、主请求返回，检查 Input 回执不提前推进；提交后取消不退回、不伪造 Delivered，工具结果未同步不发下一请求；RunResult 严格早于对应静稳。 | 1A / 1B |
| K48 实际绑定 | 工厂与借用实例分别注入协议、端点、世代、来源不符的描述，连接测试和会话均不得向错误目标发送。测试真实解析器收到冻结目标；旧世代 Opaque 被剥离、伪装 demo 拒绝、底层错误含测试凭据时公开文本不泄漏。 | 1E |
| K49 接纳中停止 | 卡在派发前、Pending CAS 在途、回执成功和正式接纳后，交错 CancelAdmission、关闭和 Ctrl+C。取消先赢无 Run/模型/工具，原稿或暂存仅一份；接纳先赢只允许按原身份停止，转存失败重开仍可找回。 | 1A / 1B |
| K50 引用耐久 | 对新对象、去重对象及副本硬链分别在内容校验、文件同步、发布及目录同步处断电或注错。失败不清来源、不发布悬空引用；已接纳的文本和每个附件可按原字节恢复。 | 1C |
| K51 失联进程 | 真实子进程在 starting、运行登记前后、移交后和终态同步前后强制结束宿主。许可前零执行；验证监督者 EOF 回收、监督失效、旧 PID 被复用、未决跨会话占用与原目录失效。无证据则 unknown，禁止旧编号发信号和重放；核实同步后才清占用。 | 1D |
| K52 非协作写者 | 在读后、最终复核前和发布窗口内插入编辑器/服务写入，调换父目录。已知冲突零覆盖，证据保存失败零写入；无法确认时保留基线与拟写对象并告知核实，不承诺外部原子 CAS。 | 1D |
| K53 切叶与草稿 | 相同 Revision 先切叶使旧 Cut.View 失效；新草稿与导航排队交错，旧修订拒绝。分别验证 preserve、stage、replace 的草稿、附件及暂存；注入失败均无局部切换。 | 1C / 2 |
| K54 异步命令来源 | 命令返回前分别停止、换 Run、回到 idle、切叶或关闭；不得启动新任务或注入后继。可写时失效派生只暂存一次，文本以斜杠起始也不递归调用。 | 1F |
| K55 摘要继承 | 连续压缩两次捕获第二次请求必须含旧摘要与完整增量各一次。跨分支、倒退切点、未消费项拒绝；独立摘要目标换代零外发，摘要溢出不递归。 | 1E |
| K56 工具图片 | 以 read 读取授权图片，测试两种协议下正常、重开及跨目标编码；确认原图按需可读、调用只配对一次、RawBlob/Artifacts 不可冒充图片，不兼容目标发送前失败。 | 1D / 1E |
| K57 缺省审批与无前置闸门 | 新会话缺省 yolo 且无启用/确认步骤：write 与 exec 工具按模式裁决，硬拒绝（`.env`）拒绝；`approval_floor` 收紧或项目 `approval_mode` 收紧约束新会话；移除的授权字段不落盘、不阻塞打开。 | 1B / 1C |
| K58 迟到证据 | unknown 已被主请求消费后让工具迟到返回成功，同时人工核实。只一条原结果、两类私有记录各自幂等，旧请求投影不变，重复物理结果隔离。 | 1D |
| K59 跨端口发布 | 用独立后端在新建/复制的每个写点、ready 回执丢失及各删除步骤中断。List 与 Impact 只见完整 ready，未发布副本不可打开；重复清理不复活身份或误删已提交副本。 | 1C |
| K60 只读交错 | 在 Meta A、日志快照、Meta B 之间穿插 Navigate、追加与 Replace，确认只得到一致前缀或三次竞争后的 ErrReadConflict，旧流关闭、不修盘；稳定损坏不被重试掩盖。 | 1C |
| K61 定向回读 | 超出 LRU 后定向读取末条，记录实际读取区间，不从头读；跨代拒绝。确认输入 ID、时间、审批 RequestID 和输出淘汰区间；列表投影不返回草稿或 Pending。 | 1C / 2 |
| K62 保存与救援 | 暂停前序 Meta 和日志 Sync，后续追加不得推迟已捕获屏障。前序失败 Flush 明确失败；对照分享、显式备份和写失败救援，核验未保存尾、缺项清单与私有块隔离，源水位不变。 | 1C / 1F |
| K63 纯内存装配 | 只传 OfflineDemo=true 完成 Prompt 到 Close，记录零用户文件访问、凭据解析和网络调用。分别传入显式目录、后端、Provider 和认证器，均在访问前拒绝。 | 1A |

### 8.2 内核契约缺口登记表

规则（与 `DESIGN.md` §1.1 对齐）：当 `architecture.md` 行为契约与本文件签名冲突时，先在此登记（状态 `open`），由架构维护者裁决并**同步修改签名**；禁止在实现里用未登记的全局变量、类型断言后门或私有接口绕过本契约。`go-kernel.md` 的类型变更若改变外部可观察行为，必须同时改 `architecture.md`。

| 编号 | 冲突描述（行为条款 ↔ 当前签名） | 状态 | 裁决与签名修订 |
|---|---|---|---|
| G01 | 审批三档：`write` 与 `always-ask` 行为相同，且与稿面「读写自动」相反 | fixed（v4.1 / v2.1） | `architecture.md` §6.2 `write` 行改为「`read` 与 `write` 自动允许、`exec` 需确认」；S3 增加 `Effect=Write` 三档差异断言 |
| G02 | 选叶恢复：内核 §7.3 用「位置对应条目」当临时叶，架构 §4.4 用 `Meta.Leaf` | fixed | 内核改为以 `Meta.Leaf` 为权威（前缀与后续重演规则见 G37）；`Meta.FileGeneration` 与 `LogPosition` 合并为 `Position`；K06 增加中间叶与空根重开 |
| G03 | 工具结果「物理连续段」假设与 `parentID` 接上一物理条目冲突；`kind` 词表有 `reset` 残留、`exec_start` 未进表 | fixed | 主线条目 `parentID` 一律接当前叶、旁路接当时的叶；投影改为先过滤再按 `batchId` 归组 + `ordinal` 排序；`kind` 白名单补 `exec_start`、删除 `reset` |
| G04 | 后台作业结果写成 `toolResult` 会重复配对或产生孤儿 `Call` | fixed | 结果改为 `note(modelVisible, source=job_result)`；`bash` 转后台时槽立即以 `ResultOK` 终结；S8 / K04 断言唤醒后 `History` 合法 |
| G05 | 手动 `Compact` 复用 `Abort(Interrupt)` 会卡住 Steer 并伪造 `stopped` | fixed | 手动与自动压缩统一走 Turn 安全边界挂起执行，Run 不中断、Steer 队列不动 |
| G06 | 公开接口缺会话管理、草稿、暂存与单条撤回；存储寻址缺工作区维度 | fixed | `Runtime` 增 `List / Archive / Delete / OpenSessions`；`Session` 增 `Inbox`；`Meta` 增 `CWD / Title / EntryCount / CreatedAt`；布局扁平化为 `sessions/<session-id>/`；`BlobStore` 方法加 `SessionID`；`Store.Delete` / `MetaStore.DeleteMeta` / `ListMeta(filter)` |
| G07 | 资源冲突规则漏「一未知一已知」组合 | fixed | 改为显式 3×3 规则（未知 `write`/`exec` 与所有后序互斥等）；K03 增加用例 |
| G08 | `models.yml` → Provider 实例装配与 `Reload` 替换未定义；`Options.Providers` 键冲突规则与架构 §7.2 矛盾 | fixed | 定死：内置工厂按 `apiType` 实例化、`Options.Providers` 覆盖同 `providerID`、仅协议保留字冲突报错、`Reload` 生成新路由快照供下一次请求使用 |
| G09 | `AfterTool` 改写持久化二选一未定 | fixed | 定死：`content` ＝ 模型可见文本（Hook 后落盘），原始输出存 `rawBlob` / `artifacts` |
| G10 | `Final` 无元数据字段却承诺说明 Thinking 档位映射 | fixed | `Final.Notes []string` |
| G11 | `StopLength` 无处置规则；「继续请求」无 API 落点 | fixed | §5.3 增加 `StopLength` 行（整批处置以 G49 为准）；`Input.Continue` 语义；半截助手消息不落盘；场景拆分为 S5a / S5b |
| G12 | `EventPayload` 无导出具体类型；`HistoryPage` 范围与分支点信息缺失；`ContextUsage` 缺输出 token | fixed | 补 `InputEvent / RunEvent / MessageEvent / ToolEvent / InteractionEvent / HistoryEvent / SettledEvent`；`HistoryItem` 增 `Children / OnPath`，`HistoryPage` 定为全树物理顺序；`ContextUsage.OutputTokens` + `Snapshot.Usage`；v3.2（2027-01-02）`ToolEvent` 增 `ResultEntry`（结果条目 ID，随终态 `Result` 下发），UI 核实目标不再依赖结果条目先入历史 |
| G13 | `Command.Run` 执行归属、运行中命令、`FollowUpPrompt` 撞 `run_active_use_steer` | fixed | worker goroutine 执行、空闲与运行中都可提交、`NextPrompt` 由协调者按空闲/运行中选 `Prompt`/`Steer`、`Receipt.FollowUp`、同 ID 不重复执行 |
| G14 | `.env`「询问或禁读」二选一未定；`Branch` 活动 Run 允许性两处矛盾；`WaitForSettled` 不回游标 | fixed | `.env` 默认禁读；`Branch` / `Fork` 一律要求无活动 Run；`WaitForSettled` 返回 `Cursor` |
| G15 | 重试归属两层且 Attempt 用量不可表达；`Scope.Account` 允许密钥派生值；`internal/prompt` 归属矛盾；L 生命周期与 C→L 通道语义未闭合 | fixed | 重试与退避收敛到 `internal/ai`（适配器 `MaxAttempts=1`）；`Account` 只允许 `env:` / `acct:` 标签；请求组装归 `internal/coding`（v2.10 修订：不设独立 `internal/prompt`）；§5.1 增规则 6 与非阻塞覆盖写通道 |
| G16 | 持久 bash「超时转后台后继续复用同一进程」的命令所有权与输出归属未闭合 | fixed（v4.5 / v2.5） | 裁决「同一前台持久 Shell 同一时刻只跑一条命令；超时转后台即移交原进程给 jobs，前台另起干净持久 Shell」：①前台持久 bash 固定非交互管道模式（`--noprofile --norc`、关提示符与 history），在 bash 主进程内 `eval` 命令保留 `cd`/`export`/别名；stdout/stderr 走独立管道持续 drain，退出码与 `pwd` 走 `ExtraFiles` 独立控制 FD 的随机 `channelToken` 标记 `END` 帧；**完成判定只认 `END` 帧、绝不等管道 EOF**，帧后 25ms 收敛窗口收在途字节（防 `&` 孙进程继承控制 FD 拖住返回）。②超时默认策略转后台：旧 Shell 进程及其管道、已产出输出缓冲与最后 `originLeaf` 整体移交 `internal/jobs` 继续跑到该命令 `END` 帧并回收进程，**不再作为持久 Shell 复用**；会话立即以最后同步 `cwd` 新起干净前台持久 bash；工具槽立即以 `ResultOK` 终结返回 `JobID` 与已产出输出，文本如实说明环境变量/别名未迁移到新前台 Shell（`cwd` 已恢复到最后同步值）。③显式后台命令直接起独立一次性 bash 子进程交 `jobs` 管理，不经过也不占用持久前台 Shell。④超时 `terminate` 或用户 `Abort`：杀当前持久 Shell 整个进程组并标记失效（真实 `canceled` / 超时结果终结，绝不自动重发），下次调用可重建新 Shell 并提示状态重置。本机真实 bash 原型预验证（跨命令 `cd/export` 保留、`sleep 1.2 &` 8ms 出 `END`、超时移交后新前台 15ms 并发响应且旧任务按真实 `rc=0` 完成、新进程不继承旧 `export`）通过；移除「并发路径不实现」限制，实现验收按扩充后的 K04 与 S8 |
| G17 | 桌面主线程约束、事件跨线程投递与 VT 仿真选型未验证 | fixed（v4.5 / v2.5） | 入口与跨线程投递契约由 G36 定稿（Kite 主线程 `LockOSThread` → `a.Run()`，跨线程走目标窗口 `Engine.Post` 与 `internal/ui` 的 `uiDelivery`）；VT 引擎选型由 G28 定稿为 gax 自研纯标准库实现。桌面 AppKit 真机与性能验收归入批次 2 S8/S10 与架构 §8.3（契约 fixed 不等于真机已验） |
| G18 | `DraftState` 在 `sdk/session` 与 `sdk/journal` 重复定义；`Card.Ordinal` 为 `uint64` 而 `tool.Invocation.Ordinal` / `Earlier.Ordinal` 为 `int` | fixed（v2.2） | `DraftState` 下沉到 `sdk/message`（与 `StagedInput` 同处），`Inbox.SaveDraft` 与 `Meta.Draft` 共用；`Card.Ordinal` 改 `int` |
| G19 | 后台作业在 Run 仍 `running`（模型未让出）时完成，架构 §4.1 / §6.4 与本文件 §5.3 只定义 `waiting` 与 `idle` 两档归属，结果会被写成 `advance=false` 旁路而永不进模型；架构 §3.2 状态图声明 `waiting` 可被用户输入转回 `running`，但正文与 K04 无对应规则 | fixed（v4.2 / v2.2） | 归属改为按 Run 状态三档：`running` / `waiting` 且在原分支 → `advance=true` 的 `note(modelVisible)`（`waiting` 唤醒续跑、`running` 在下一安全边界进下一 Turn）；`stopping` / `idle` / 已停止 → 旁路挂当前叶；离开原分支 → 旁路挂 `originLeaf`。`waiting` 期间 Steer 由 C 立即重启 L 并在新 Turn 认领交付；K04 / S8 补断言 |
| G20 | §5.2 声明「默认限额集中定义」，但审批超时、`bash` 超时、`OnEvent` 队列、增量合并、压缩阈值、`Close` 清理超时、附件上限、终端回滚默认散落在架构与正文；退出总截止（5s）短于单会话清理超时（10s）；终端回滚默认（5000）与设计稿（10000）不一致 | fixed（v4.2 / v2.2） | §5.2 补齐 8 行默认限额；架构 §8.1 退出总截止改为不短于单会话清理超时；终端回滚默认统一 10000 行 |
| G21 | `models.yml` 接口类型只列 `anthropic` / `openai-compatible`，但架构 §1.1 与批次 1 承诺离线确定性 Provider、设计稿预设表含离线 `Demo`；模型条目「支持的 Thinking 档位」在设置页无对应字段 | fixed（v4.2 / v2.2） | 接口类型补 `demo` 保留字（无 Endpoint / 密钥），`Options.Providers` 冲突规则同步；Thinking 档位声明改为可选、缺省由适配器映射 |
| G22 | 架构 §4.3 把 `note` 整体列为「不进模型」，与架构 §4.1 / §6.4 作业结果 `note(modelVisible)` 进模型矛盾（本文件 §7.2 步骤 1 口径正确）；架构 §4.1 把旁路条目称为「叶的兄弟节点」（实为当时叶的子节点）；条目字段名（`type` / `timestamp`）与本文件 §7.2 线格式（`kind` / `ts`）不一致；架构 §2.1 分层图把 `history` 直接指向 `internal/store` 且缺 `internal/providers` | fixed（v4.2） | 架构 §4.3 改为只剔除 `modelVisible` 缺省 / false 的 `note`；§4.1 修正归属描述并采用线格式字段名；§2.1 分层图改为 `history → sdk/journal`、`ai → sdk/model`，`internal/store` / `internal/providers` 由 `sdk` 装配；架构图索引 §1 / §5 同步 |
| G23 | 架构 §4.1 ② 与 §6.4 ② 承诺后台作业完成时发 `jobs` 事件与 UI 通知，但本文件 `EventKind` 没有 jobs 载荷、`Snapshot` 也没有作业字段，宿主只能轮询 `Jobs().List` | fixed（v4.3 / v2.3） | `EventKind` 增 `EventJobs = "jobs"`；新增载荷 `JobEvent{Job JobSummary, CompletionSeq uint64}`（终态按 `JobID + completionSeq` 去重只发一次，`CompletionSeq` 与 `note(job_result)` 同值）；`Snapshot` 增 `Jobs []JobSummary`（与 `Jobs().List` 同源，供重连补齐）；`EventJobs` 列入不可合并边界事件；架构 §3.1 / §4.1 / §6.4 / §9.2 与 K04 同步 |
| G24 | `tool.Registration` 声明 `Approval.NeedsConfirm` 与 `Concurrency.Limit` 且有可观察行为，架构 §6.1 / §6.2 未覆盖 | fixed（v4.3 / v2.3） | 架构 §6.1 补声明项；§6.2 裁决顺序补「工具自带 `NeedsConfirm` 在模式裁决之后仍强制询问、`yolo` 不能放宽」，执行阶段补工具粒度并发上限 |
| G25 | `rawBlob` 出现在架构 §6.1 与本文件 §7.2 线格式，但 `message.Result` 无对应字段，无法落盘 | fixed（v2.3） | `message.Result` 增 `RawBlob *Blob`（`Clone()` 一并深拷贝）；明确 `Artifacts`（模型可经 `read` 分页读取）与 `RawBlob`（原始完整输出，仅审计与 UI 展开，不进模型投影）的分工 |
| G26 | `Session.PutAttachment / OpenAttachment`（单件上限、可见性校验）是公开宿主入口，架构 §3.1 窄接口表未列 | fixed（v4.3） | 架构 §3.1 增「附件」行，限额引用本文件 §5.2（默认 20 MiB） |
| G27 | 三张依赖图不一致：架构 §2.1 画 `agent → internal/shell`；本文件 §1 只画 `agent → sdk/tool`，且内部包职责段落缺 `tools / shell / jobs / compact / ai / providers`；架构图索引 §1 缺 `agent → internal/tools` 并把 shell 与 jobs 合成一个节点 | fixed（v4.3 / v2.3） | 统一为：`sdk` 构造 `internal/tools / shell / jobs / compact / ai / providers` 并按会话注入；`agent → internal/tools → internal/shell`（`bash` 经 `Registration.New(sessionID)` 取会话 Shell，`tool.Invocation` 不带 Shell 句柄）；`coding → internal/jobs`；本文件 §1 补内部包表与两条边，图索引 §1 拆分节点并补边（v2.10 G92 再按实现改为 `coding → tools/shell`，不再要求 `agent` 持 tools） |
| G28 | 设计稿「关于 → 致谢」已写死第三方终端引擎署名，而 VT 引擎选型未定稿 | fixed（v4.5 / v2.5；v2.10 改定自研） | VT 引擎定稿为 gax 自研纯标准库 `internal/term`，不采用任何第三方终端引擎源码；关于页稿面与 `desktop.md` §6.4 致谢文案同步改为「internal/term 自研 VT 屏幕模型。」/「VT100 / xterm」，`desktop.md` §8.3 TC-19 同步更新。`internal/term` 零 GUI 框架 import（本地 `KeyEvent`/`Key`/`Modifiers` 值类型，宿主侧转换自 G36 起对接 Kite `ui.KeyEvent`，搜索使用内部纯标准库 `regexp`/`strings` 实现）；`go list -deps` 仅标准库依赖；`THIRD_PARTY_NOTICES` 仅列实际使用的第三方依赖 |
| G29 | 架构 §4.2 / §4.4 用 `state.json` 的 `leafID` 描述选叶权威，本文件 `Meta.Leaf` 是同一字段的另一写法，易读成两个字段 | fixed（v4.3） | 架构 §4.2 的 `state.json` 条目标注「`leafID`＝内核 `Meta.Leaf` 的落盘字段名」，§4.4 沿用同一字段名 |
| G30 | 架构 §7.1 要求 `~/.gax/models.yml` 增删服务商 / 模型、原子保存、记录全局默认、解析失败显示错误态并重试，批次 2 还要求「连接测试（不发送用户历史、不计入任务）」；但 `Runtime` 只有 `Open / List / Archive / Delete / OpenSessions / Close`，没有目录读写、全局默认或连接测试入口，`Reload(ReloadConfig)` 是会话级且只返回错误 | fixed（v4.5 / v2.5） | 新增 `Runtime.Providers() model.Catalog` 与 `Options.ModelsFile`（默认 `<DataDir>/models.yml`），完整签名见本文件 §1.2 `sdk/model/catalog.go`，由 `internal/catalog` 实现、`sdk` 装配。要点：①`View`/`Reload` 返回 `CatalogView`（含 `LoadError{Path,Line,Column,Message}`、`KeyState` 三态与 `DefaultModel`），文件损坏时 `LoadError` 非空且写方法一律回 `ErrCatalogCorrupt` 不覆盖原文件，`Reload` 即错误页重试。②`SaveProvider`/`SetProviderEnabled`/`RemoveProvider`/`SaveModel`/`RemoveModel`/`SetDefaultModel` 全部以 `expectedRevision` + 磁盘 SHA-256 指纹双校验 CAS 原子写（临时文件 fsync rename，`0600` 权限），冲突回 `ErrCatalogConflict`。③`SetDefaultModel` 校验目标存在、启用且非缺密钥；停用/删除命中全局默认时同一原子写清空默认留空、不自动替换。④`Impact` 查 `MetaStore.ListMeta` ∪ 打开会话 `Snapshot` 按 `SessionID` 去重给出受影响会话数/样本与 `DefaultAffected` 供 400 确认弹窗与「影响范围变化须刷新后重新确认」（靠 `expectedRevision` CAS 强制）。⑤`Protocols()`/`Presets()` 提供下拉动态协议与静态预设表（不联网拉目录）。⑥`TestConnection` 前置拦截缺密钥/停用/无模型（`InvokedProvider=false` 绝不调 Provider），正常时直连 `Provider.Generate`（`MaxAttempts=1`、15s `Deadline`、`ToolChoice=none`、仅 1 条固定 ping 消息、不建 Session/不写日志/不进会话用量与事件、结果脱敏），目录保存后自动发布新全局路由快照（在途请求持旧实例），并同步支持会话 `Reload(ReloadConfig)`。`Catalog` 后端纳入批次 1 交付与 K10 验收（不再阻塞批次 1），批次 2 界面只消费该端口 |
| G31 | 本文件 §1.1 的 `Open` 步骤写「读取 `MetaStore` 恢复选叶 / 草稿 / 暂存 / 审批模式与 `cwd / title / entryCount / createdAt` → 恢复模型与工具视图」，但 `Meta` 没有审批模式、模型或 Thinking 字段；`meta_change` 条目只记录变更，且不保证在叶路径上，`Navigate` 后是否回滚未定义 | fixed（v4.5 / v2.5） | 采纳「持久化在 `Meta` 随同一 CAS 写入，`meta_change` 只作历史展示记录」方案（`sdk/journal` 仍只依赖 `message`，无需新包依赖）：①`journal.Meta` 新增 `ModelProvider`/`ModelID`/`ThinkingLevel`/`ThinkingBudgetTokens`/`ApprovalMode` 5 字段（`state.json` 落盘 `modelProvider`/`modelId`/`thinkingLevel`/`thinkingBudgetTokens`/`approvalMode`）。②恢复优先级：模型为 `OpenOptions.Model`（显式传入）> `Meta` 非空已存选择 > `Catalog` 全局默认；审批为 `OpenOptions.ApprovalMode`（新建落盘、恢复仅本次）> `Meta.ApprovalMode` > 分层配置默认 `approval_mode`（缺省 `yolo`，项目层只收紧）再与 `approval_floor` 取严（严格度 `yolo`<`write`<`always-ask`）；所选模型已停用/删除时仍正常打开历史、下次模型请求报具体原因要求改选而不静默换模型。③生效点：三种 `Set*` 与 `pendingNav` 共用单飞 `SaveMeta` 队列（C 不阻塞等盘），成功回执 `metaSaved` 在 C 串行提交点更新内存选择并推进实例内单调 `ConfigRevision`（FIFO 后发覆盖先发，已发出 `Generate` 不受影响；落盘失败保留旧值）。④`meta_change` 固定 `advance=false` 旁路（不推进叶、不污染对话树分叉、不进模型投影也不作恢复来源）；`Navigate` 不改模型/Thinking/审批，`Branch`/`Fork` 把当前已生效选择复制进新会话 `Meta`。同步修订 `architecture.md` §3.1 / §4.1 / §4.2 与 K08 / S12 |
| G32 | `Navigate` 生效点（本文件 §3.1）写「C 先登记待提交叶…用容量 1 reply 等确认」，与 `architecture.md` §3.5「C 绝不阻塞等待磁盘」及本文件 `Inbox` 行「不阻塞 C 信箱」直接冲突；且未规定在途期间并发 `Submit` / `SaveDraft` 或调用方超时后的选叶一致性 | fixed（v4.4 / v2.4） | `Navigate` 改为非阻塞两阶段：C 登记 `pendingNav` 并把 `SaveMeta` 交存储执行器单飞异步执行后立即返回信箱循环；完成回执 `metaSaved` 走优先控制槽（§5.1 规则 3）回 C 提交/回滚内存叶并向容量 1 `reply` 写一次结果；`pendingNav` 期间新 Run 启动 `Submit` 回执 `Rejected(nav_in_progress)`，并发 `Navigate`/`Branch`/`Fork`/`SaveDraft` 返回 `ErrBusy`；调用方 `ctx` 超时只解除自身等待，已派发 `SaveMeta` 完成后 C 仍提交内存保持一致；`Close` 关闭终态 `state.json` 排在单飞队列末尾防迟到覆盖。同步修订 `architecture.md` §3.5、§4.1，`go-kernel.md` §3.1 / §5 / §5.1 / §5.3 / §5.4 / K06 与 `architecture.md` S7 |
| G33 | 逻辑 `Revision` 要求「重放最大值恢复」（§7.3）但 JSONL 线格式（§7.2）无 `revision` 字段；`Meta.Revision` 注释却是元数据自身 CAS 修订，`state.json` 的 `revision` 与 `Snapshot.Revision` 同名异义；`architecture.md` §4.1 写 `Navigate` 更新 `Revision` 而 §3.1 不写，若纯切叶递增逻辑 `Revision` 会导致 W 的 `Written/Synced` 永远无法追上 `Revision` | fixed（v4.4 / v2.4） | 逻辑 `Revision` 只对入写队列的日志条目（含 `advance=false` 旁路）按序连续编号（不占 JSONL 字段），打开初始 `Revision = Written = Synced = 已验证完整前缀的非 Header 条目数`（`instance` 每次打开重生成；`Branch/Fork` 新文件重编）；纯 `Navigate` 只增 `pathEpoch` 与事件 `Seq`、更新 `Leaf`，不改逻辑 `Revision`/`Written/Synced`。`Meta.Revision` 改名 `MetaCASRevision`，`state.json` 对应落盘字段为 `metaRevision`，与逻辑 `Revision` 彻底分离。同步修订 `architecture.md` §4.1 / §4.2，`go-kernel.md` §3.1 / §7.1 / §7.3 / K06 与 `architecture.md` S7 |
| G34 | 崩溃恢复承诺「凭审批记录标 `denied/canceled`」（`architecture.md` §4.4、§4.3、本文件 §7.3），但审批决策不持久化；`exec_start` 定为 `advance=false` 旁路、不在叶回溯链上（§7.2），而恢复只扫叶路径尾部；§7.2 又写「恢复文案不假装区分得更细」自相矛盾；`architecture.md` §4.4 还引用 `Meta` 中不存在的「`state.json` 中断标记」，且「排除真实结果」未明确是否含 `synthetic:true`，影响二次打开幂等 | fixed（v4.4 / v2.4） | 区分运行期收口与崩溃重开：运行期取消/`StopLength` 由调度器补真实终态结果（`canceled` 等）并落盘；崩溃重开对无持久化 `toolResult` 的缺失 `Call` 一律补 `status=unknown, synthetic=true`（固定「副作用未知」文案，不合成 `canceled/denied`），`exec_start` 仅作可选诊断旁路、不参与恢复裁决。已持久化的 `toolResult`（含运行期真实结果与上次修复的 `synthetic:true` 条目）一律排除在补齐集合之外，保证第二次打开字节不变。删除未定义的「`state.json` 中断标记」与 `Meta` 字段引用，中断事实由 `synthetic` `unknown` 条目表达。同步修订 `architecture.md` §4.3 / §4.4、`DESIGN.md` 既有「已取消只用于已确认取消」口径与本文件 §7.2 / §7.3 / K03 与 `architecture.md` S4 |
| G35 | 租约锁文件命名不一致：`architecture.md` §4.2、本文件 §5.4、`batches.md` §2.1 与图索引 §6 用 `.lease`，本文件 §7.1 同一句内先写 `history.lease` 后又写 `.lease`，实现者若建两个锁文件会导致双进程防双写失效 | fixed（v4.4 / v2.4） | 全局统一锁文件名为 `history.lease`（常量，不随 `history.jsonl` rename），明确在架构 §4.2 目录布局、本文件 §5.4 / §7.1、`batches.md` §2.1 与图索引 §6 中统一命名 |
| G36 | 桌面 UI 框架定为专为 gax 打造并随 gax 协同迭代的 Kite；其入口模型（一次性 `view` + Signal）、`Engine.Post` 队列语义（无界 FIFO、无 `PostLatest`/`PostLimit`）、`ui.KeyEvent` 字段、自定义节点 IME 与 `Canvas` 文本能力构成新的实现契约，直接替换字符串会产生不可编译或行为漂移 | fixed（v4.6 / v2.6） | **Kite 钉版与包边界**：基线 API `github.com/amuluze/kite` `v1.5.2`（commit `7fd0890298d03c523080636992ff11b329ba9517`），2026-12-30 起模块钉版为伪版本 `v1.5.3-0.20261230152923-4b631661e9a8`（PR #45 合并提交 `4b631661e9a84c11eb90de2b2199b6f00e35e757`），2027-01-02 起推进为 `v1.5.4-0.20270101160347-d41d08522095`（PR #46 合并提交 `d41d085220950032b773035e5d72b6161ebd3dee`，新增可选包 `github.com/amuluze/kite/ui/terminal`），同日再推进为 `v1.5.4-0.20270102020459-a3324148f4e7`（PR #48 合并提交 `a3324148f4e7587e4c094606fe6c81505cfc4727`，`ui/terminal` 宽字符按格对齐与背景 / 下划线接缝修复），再推进为 `v1.5.4-0.20270102024340-fda262115afa`（PR #49 合并提交 `fda262115afaf7089896fbde719d9240622a2065`，`ui/terminal` 渲染 `Dim` / `Italic`），再推进为 `v1.5.4-0.20270102035040-9334b319e8b2`（PR #50 合并提交 `9334b319e8b26ffc4bfab42c723256add2f33c8f`，`ui/terminal` 默认格宽取等宽字体实测步进、宽于单元格的回退字形缩小画入），`go.mod` 无 `replace`；import `github.com/amuluze/kite/app`（`package app`）与 `github.com/amuluze/kite/ui`（`package ui`）；协同升级只钉固定 tag/commit 并同步文档，不跟浮动 `main`。纯 Go 无 cgo（`CGO_ENABLED=0`，依赖 `purego v0.11.1`，Apache-2.0），首期桌面平台 macOS 12+（`darwin && !ios`）。**入口**：`desktop.go` `init` `LockOSThread`；主线程 `a := app.NewApp()`（非主线程返回带 `initErr` 句柄，`NewWindow`/`Run` 报错且不碰 AppKit）→ `w, err := a.NewWindow(cfg, view)`（必须先成功建至少一个窗口；`TitleBarHidden` 保留原生红绿灯）→ `a.Run()`；`view` 只在 `NewWindow` 运行一次。关窗与 Cmd+Q 经 `OnShouldClose`（内禁调 `w.Close()`）走确认，`TerminateAfterLastWindowClosed` 显式设为 `*bool(false)`，所有 session 清理在 `a.Quit()` 前完成（事件循环外 `Quit` 可能不跑 Go defer）。**投递**：`Signal` 非线程安全且 `Draw` 内 `Set` 会 panic；只用目标窗口 `w.Engine().Post`（或 `Context.Post`），禁用进程级 `ui.Post` 承载窗口状态（会被任意窗口排空）；`Engine.Post` 是无界 FIFO、仅引擎关闭/fn nil 返回 `false`，无内建 `PostLatest`。gax 在 `internal/ui` 实现 `uiDelivery`（`PostLatest(slot, any)` 每 slot 在途闭包 ≤1、`Release` 幂等使迟到闭包失效；`Post(fn)` 必查 `bool`；闭包按 `Seq` 单调丢弃过期更新）。`internal/ui` 无标签、只 import `kite/ui` 及其 `markdown` / `terminal` 可选包、只被 `desktop.go` 引用，可用 `ui.NewTester` 无窗口测试。**键与终端**：`ui.KeyEvent{Key string, Text string, Mods Modifiers, Repeat bool}`（`ModShift/ModCtrl/ModAlt/ModCmd`）先由 Kite 可选包 `github.com/amuluze/kite/ui/terminal`（`terminal.View`，Experimental，2027-01-01 起承担网格绘制、IME 表面与键名映射）映射为终端规范 `terminal.KeyEvent`，`internal/ui` 再经 `toTermKeyEvent` 表映射到 `internal/term` 本地 `KeyEvent` 编码；`internal/term` 不 import Kite。**协同迭代工程项（已随 PR #45 交付，证据见批次 §3.3.3）**：K-IME（自定义焦点节点 `IMESurface`：非 TextInput/TextArea 节点接入 `interpretKeyEvents`、marked/range/commit 与候选窗 caret 回调）、K-CANVAS（`Canvas.DrawMonoLine / DrawText / MonoSpan` 等宽文本批次绘制原语）、K-VET（`cmd/kite` `vet` 子命令）、K-BUILD（`kite build` `-tags` 透传）；K-TERMINAL（可选包 `ui/terminal`，PR #46 合入 `main`，随钉版 `v1.5.4-0.20270101160347-d41d08522095` 交付；PR #48 的宽字符按格对齐与背景 / 下划线接缝修复随 `v1.5.4-0.20270102020459-a3324148f4e7` 交付，PR #49 的 `Dim` / `Italic` 渲染随 `v1.5.4-0.20270102024340-fda262115afa` 交付，PR #50 的格宽实测与回退字形拟合随 `v1.5.4-0.20270102035040-9334b319e8b2` 交付）；K-SOAK 已关闭（Kite `v1.5.1`/`v1.5.2` 树内均含 `soakprobe` 的 `proc_pid_rusage` 采样缓冲区越界修复与 `TestSampleProcDoesNotOverflowStruct`，2026-12-29 按原参数 2h 复跑 `通过`；gax 桌面 2 小时混合负载 soak 仍属批次 2 实现验收，当前记 `未执行`）。同步修订 `architecture.md` §2.1/§6.5/§8.1/§8.3/S10、`DESIGN.md` TC-22 与 `.pen/gax.ax` 关于页 Kite 行 |
| G37 | 空根把 Position 误设为 Header 末尾 | fixed（v4.7 / v2.7） | 选叶与整个已同步前缀尾分离，§7.3；K11 |
| G38 | 切到历史批次内部会伪造中断 | fixed（v4.7 / v2.7） | 导航、复制、压缩共用 §7.2 切点判定；K12 |
| G39 | 过期 Abort 能读到新 Run 取消函数 | fixed（v4.7 / v2.7） | 不可变活动句柄与首策略 CAS，§5.1；K13 |
| G40 | 取消方尚未拿到 claimID | fixed（v4.7 / v2.7） | 预分配 requestID、墓碑与退代清扫，§5.1；K14 |
| G41 | Withdraw 等待超时后内容不可再领 | fixed（v4.7 / v2.7） | 持久 RestoreBatch + ResolveRestore，§3.1；K15 |
| G42 | 前序失败字段污染后继全量写 | fixed（v4.7 / v2.7） | 基于确认值应用 FIFO 字段意图，§1.1；K16 |
| G43 | 缺少选择、草稿、输入与流式状态 | fixed（v4.7 / v2.7） | Snapshot、条件清空及类型化失效事件，§3/§6；K17 |
| G44 | 局部预览提前抬高全局 Seq | fixed（v4.7 / v2.7） | 渲染版本与有序转换分离，§6；K18 |
| G45 | 同分支误把旧 Run 结果交给新 Run | fixed（v4.7 / v2.7） | 同时匹配原 Run 与原路径，§5.3；K19 |
| G46 | 仅目录版本不足以冻结引用 | fixed（v4.7 / v2.7） | ImpactToken 与稳定锁域，§1.2；K20 |
| G47 | 队列接收、Append、Sync 被混用 | fixed（v4.7 / v2.7） | 声明与批尾水位屏障，§7.3；K21 |
| G48 | 日志换代后 Meta 仍可能引用旧代 | fixed（v4.7 / v2.7） | Header 恢复基线，§7.3；K22 |
| G49 | 丢弃半截 Call 后仍要求配对结果 | fixed（v4.7 / v2.7） | StopLength 无条件拒绝整批，§4；K23 |
| G50 | 查看历史与执行授权绑定过紧 | fixed（v4.7 / v2.7） | ReadOnly 与显式 Rebind 分离，§1.1；K24 |
| G51 | Provider 只有 Blob 描述符 | fixed（v4.7 / v2.7） | 请求期 AttachmentReader，§4；K25 |
| G52 | Shell ID 不表达文件冲突 | fixed（v4.7 / v2.7） | 共享资源门与跨会话路径锁，§4；K26 |
| G53 | 时间窗无法识别字节来源 | fixed（v4.7 / v2.7） | 按命令独立管道，§5.2；K27 |
| G54 | 尾部追加令分页失效 | fixed（v4.7 / v2.7） | 捕获固定前缀与路径，§6；K28 |
| G55 | 仅限制执行槽无法约束后台和滞留资源 | fixed（v4.7 / v2.7） | 单写者内部组件、代次矩阵与限额，§5；K29 |
| G56 | 常驻服务独占工作区会阻断开发 | fixed（v4.8 / v2.8） | 有限独占有截止，服务逐次确认并行，§4/§5.2；K30 |
| G57 | 可读前缀不证明断电持久 | fixed（v4.8 / v2.8） | Verified 独立，可写重开先 Sync，§7.3；K31 |
| G58 | 清除原稿后到写历史前可能丢输入 | fixed（v4.8 / v2.8） | Meta.Pending 与 inputId 恢复对账，§3.1/§7.3；K32 |
| G59 | 写入作业结果不等于请求已消费 | fixed（v4.8 / v2.8） | 待交付集合约束自然结束，§5.3；K33 |
| G60 | 启用工作区与审批能力混淆 | fixed（v4.8 / v2.8；v5.0 / v3.0 收敛） | v5.0 拆除显式工作区启用与目标确认，仅保留绑定身份、硬拒绝、强制下限与审批模式，§1.1；K34 |
| G61 | 空闲压缩没有可取消的 Run | fixed（v4.8 / v2.8） | 操作身份与独立取消，§3.1；K35 |
| G62 | 单次额度耗尽被当成不可重放 | fixed（v4.8 / v2.8） | 保留真实错误与可重放性，§4；K36 |
| G63 | 输出上限与协议没有装配落点 | fixed（v4.8 / v2.8） | ProtocolFactory 与 MaxOutput，§1.2/§4；K37 |
| G64 | 同修订切叶无法识别，失败预览丢失 | fixed（v4.8 / v2.8） | ViewID、块版本与失败生命周期，§6；K38 |
| G65 | 核实记录没有写入口与目标 | fixed（v4.8 / v2.8） | RecordVerification 与独立 note，§3.1/§7.2；K39 |
| G66 | 只读与分后端删除冲突 | fixed（v4.8 / v2.8） | 独立守卫与可续清墓碑，§7.1；K40 |
| G67 | 无归属附件耗尽额度 | fixed（v4.8 / v2.8） | 独占标记清理，§7.1；K41 |
| G68 | 单请求预算无法停止无限 Turn | fixed（v4.8 / v2.8） | Run 总账及无进展终止，§5.2；K42 |
| G69 | 环境凭据和路径、路由信任漂移 | fixed（v4.8 / v2.8） | 最小环境与固定发送目标（目标身份仅展示与出网前复核，无前置确认），§1.1/§4；K43 |
| G70 | 认领组可能永远放不进写队列 | fixed（v4.8 / v2.8） | 接纳前按编码字节限额，§5.2；K44 |
| G71 | 单个载荷可压垮空观察环 | fixed（v4.8 / v2.8） | 有界事件引用与恢复，§6；K44 |
| G72 | 长会话常驻状态膨胀 | fixed（v4.8 / v2.8） | 正文 LRU 与冷回执，§5.2；K45 |
| G73 | 工具和旧路由无退出协议 | fixed（v4.8 / v2.8） | 拥有者与最后引用退出，§5.4；K45 |
| G74 | CLI 恢复与审批等无操作定义 | fixed（v4.8 / v2.8；v5.0 / v3.0 强制授权参数移除） | 命令、选项与退出码见 batches.md §2.6，无 `--enable-workspace` / `--confirm-target`；K46 |
| G75 | 回执混淆提交、确认与消费者 | fixed（v4.8 / v2.8） | 统一处理步骤与事件偏序，§5/§6；K47 |
| G76 | 配置身份不一定等于执行实例 | fixed（v4.9 / v2.9） | 实际绑定，§1.1、§1.2、§4；K48 |
| G77 | 首个 Prompt 尚无 RunID 无法停止 | fixed（v4.9 / v2.9） | 接纳中停止，§3.1；K49 |
| G78 | 附件 rename 不能证明可断电恢复 | fixed（v4.9 / v2.9） | 引用耐久，§7.1；K50 |
| G79 | 宿主死亡后工具配对不能证明作业已结束 | fixed（v4.9 / v2.9） | 失联进程，§5.2、§7.2；K51 |
| G80 | 写前检查不等于外部原子条件替换 | fixed（v4.9 / v2.9） | 非协作写者，§4；K52 |
| G81 | 同 Revision 的旧切点及已有草稿可能被覆盖 | fixed（v4.9 / v2.9） | 切叶与草稿，§3.1；K53 |
| G82 | 迟到 NextPrompt 可启动或污染后继任务 | fixed（v4.9 / v2.9） | 异步命令来源，§4；K54 |
| G83 | 连续压缩可能丢失前缀或越权外发 | fixed（v4.9 / v2.9） | 摘要继承，§1.1、§7.2；K55 |
| G84 | 工具图片缺少合法模型表达 | fixed（v4.9 / v2.9） | 工具图片，§4、§7.2；K56 |
| G85 | 已存偏好不能代表当前许可 | fixed（v4.9 / v2.9；v5.0 / v3.0 收敛） | 显式工作区启用/撤权已随 v5.0 移除；仅保留绑定身份与分层审批收紧，§1.1；K57 |
| G86 | 运行期 unknown 与迟到真实结果双重配对 | fixed（v4.9 / v2.9） | 迟到证据，§5.3、§7.2；K58 |
| G87 | 独立端口的可见性与墓碑不同源 | fixed（v4.9 / v2.9） | 跨端口发布，§7.1；K59 |
| G88 | 正常换代可能被误判为损坏 | fixed（v4.9 / v2.9） | 只读交错，§7.1；K60 |
| G89 | 事件引用恢复依赖整树扫描 | fixed（v4.9 / v2.9） | 定向回读，§6、§7.1；K61 |
| G90 | 静稳不能替代保存，原件不能代替内存尾 | fixed（v4.9 / v2.9） | 保存与救援，§3.1；K62 |
| G91 | OfflineDemo 与默认文件三端口冲突 | fixed（v4.9 / v2.9） | 纯内存装配，§1.1；K63 |
| G92 | 文档曾把主 Loop / 请求快照 / 工具调度归 `internal/agent` 并引用不存在的 `internal/prompt`，与实现不符 | fixed（v4.10 / v2.10） | §1 包图/职责表按实现对齐：`internal/agent` 仅单次 `Loop.Send/Run` 薄适配；`internal/coding` 持 run goroutine、请求快照与 Skill 系统块组装、Hook、工具批次调度与审批；`internal/ai` 由 coding 调用；`internal/tools` 只管注册/校验/内置文件工具；`bash` 注册与 `internal/shell` 由 coding 持有；补 `internal/gate / skills / store / term / termhost / ui`；移除 `internal/prompt` |
| G93 | v1.13 桌面宿主增量未进入宿主契约（文档视图、工作区折叠、可拖栏宽、系统文件夹选择、原生红绿灯对齐、终端 rail 精简） | fixed（v4.10 / v2.10） | 宿主侧行为记录在架构 §6.5/§8.1 与 DESIGN §5.2–§5.4、TC-32–TC-39；不新增公开 `sdk` 签名；`internal/ui` 仅使用 `AppOptions.PickDirectory`、`WorkspaceEntry.Collapsed` 与窗口信号；`cmd/gax/trafficlights_darwin.go` 为 macOS 原生按钮对齐，其他平台空实现 |
| G94 | §5.2「日志写队列每会话 8 MiB 按序列化字节计、满时暂停派发新的工具副作用槽和新模型请求」未实现：写队列无字节累计，也不联动暂停派发 | fixed（v2.12） | 已实现：`internal/coding/backpressure.go` 入队即编码并按序列化字节计量（条目行 + 2 KiB 元数据信封，含在途一条），校验失败与写失败成对释放；满 8 MiB（`Config.WriteQueueLimit` 可调）置派发暂停，工具副作用槽与模型请求在 worker 上等待解除（ctx / 会话关闭可取消），控制面不受影响；`write_queue_backpressure_test.go` |
| G95 | §5.2「文本增量每 16ms 或累计 512 字节合并为 `EventMessage`」未实现：每个 `Delta` 直接发布一条 `EventMessage` | fixed（v2.12） | 已实现：`delta_coalesce.go` 按 `(turn, attempt, block)` 与片段种类合并，16ms 窗口 / 512 字节 / 块或种类变化 / 非文本增量即封口；请求结束、重试交接强制 flush；C 在发布任何非 `EventMessage` 事件与 `stop()` 捕获预览前先 flush，文本不跨边界、`Seq` 不改写；`delta_coalesce_test.go` |
| G96 | §5.2「正文热缓存 32 MiB / 会话按字节 LRU」与 K61「`HistoryEntry` 经 `Reader.ReadRange` 定向冷读」未实现：正文常驻内存，`HistoryEntry` 每次全量重建索引 | fixed（v2.12） | 已实现：`history_cache.go` 仅逐出已确认、已定位且不在活动叶路径上的正文（含重开加载的前缀），未持久尾与活动路径常驻，超预算单对象只流式读；紧凑索引替代每次 `history.Build`；`HistoryEntry` / 分页在调用方 goroutine 经 `Reader.ReadRange` 定向回读并记录区间，跨代或 ID 不符报 `ErrStale`；Navigate / Branch / Fork / Export / RecordVerification 先在工作 goroutine 回填；`internal/history.DecodeEntry`；`history_cache_test.go` |
| G97 | §5.2「冷索引保留精确 PromptID、内容身份与结果定位的实例私有可丢弃磁盘索引」未实现：冷回执为进程内 `map`（上限 65,536） | fixed（v2.12） | 已实现：`cold_index.go` 文件后端使用 `sessions/<sid>/cold.index`（仅追加帧 `[len][crc32][JSON]`，0600，Close 删除，重开校验并截断残尾），记录精确 PromptID + 输入哈希 + 回执；`Submit` / `LookupInput` / `/command` 提交在调用方 goroutine 查索引，命中核对完整内容（不同内容 `ErrConflict`），C 不触索引；内存后端与 `OfflineDemo` 保持配额拒绝、不建文件；`store.Backend.SessionDir`；`cold_index_test.go`、`cold_command_test.go` |
| G98 | §5.2「Steer 待投递队列 32 组 / Run」按会话 `pending` 长度计数，不是按 Run 计数 | fixed（v2.12） | 已实现：`admission.go` `pendingForRun` 按目标 Run 的待投递组计数，满 32 组仍立即 `Rejected(queue_full)`，其他 Run 的待投递项不占本 Run 预算；`steer_queue_test.go` |
| G99 | §5.2「工具输出、完成缓冲 8 MiB / 槽、32 MiB / 会话，超出转 Blob 或显式截断、满时停止新派发」只有 shell/jobs 每路流 8 MiB 截断，无会话级预留与停派发 | fixed（v2.12） | 已实现：`tool_output.go` 每槽输出 8 MiB，超出经 Blob 路径发布为 `Artifacts` 并以显式截断标记（含真实字节数与 Blob ID，发布失败则注明未保留）+ UTF-8 安全头部替代，状态不改；派发前预留会话 32 MiB 完成缓冲（至多 4 个在途槽），满时 worker 等待、提交 / 取消 / 关闭后释放；`tool_output_test.go` |

状态汇总（2027-01-02，v5.5 / v3.4）：**G01–G99 均已登记裁决，正文以最新版本为准**；v3.2 的 `ToolEvent.ResultEntry` 为 G12 事件 payload 契约的补全，不新增 G 编号。这里的 `fixed` 只表示契约与签名文本已闭合一致，不代表全部行为已验收；当前已实现和已重放的 1B 内存切片、1C 文件会话、1D 工具/Shell/作业、1E 模型/目录/重试/压缩与 1F 扩展/CLI 子集见 [批次 §2.2](batches.md)、[§2.3](batches.md)、[§2.4](batches.md)、[§2.5](batches.md) 与 [§2.6](batches.md)，其余内核验收全排列、真实工具/Shell/模型进程与桌面真机项仍未执行。G36 列出的 K-IME / K-CANVAS / K-VET 及 `ReadClipboardText`、`kite build -tags` 已合入 Kite 远端 `main`（PR #45，合并后提交 `4b631661e9a84c11eb90de2b2199b6f00e35e757`），gax 先以伪版本 `v1.5.3-0.20261230152923-4b631661e9a8` 钉版，2027-01-02 推进为 `v1.5.4-0.20270101160347-d41d08522095`（PR #46 合并提交 `d41d085220950032b773035e5d72b6161ebd3dee`，新增可选包 `ui/terminal`；无本地 `replace`），同日再推进为 `v1.5.4-0.20270102020459-a3324148f4e7`（PR #48 合并提交 `a3324148f4e7587e4c094606fe6c81505cfc4727`，`ui/terminal` 宽字符按格对齐与背景 / 下划线接缝修复），再推进为 `v1.5.4-0.20270102024340-fda262115afa`（PR #49 合并提交 `fda262115afaf7089896fbde719d9240622a2065`，`ui/terminal` 渲染 `Dim` / `Italic`），同日再推进为 `v1.5.4-0.20270102035040-9334b319e8b2`（PR #50 合并提交 `9334b319e8b26ffc4bfab42c723256add2f33c8f`，`ui/terminal` 格宽实测与回退字形拟合），并通过测试与 `kite vet` 门禁（精确验证边界与仍未执行的正式签名/公证、2h soak、中文输入法人工交互及 38 页并排视觉验收见 [批次 §3.3](batches.md)），不得以 Kite 现有 CI 绿或普通 `go vet` 豁免；K-SOAK 已随 Kite `v1.5.2` 关闭（`soakprobe` 的 `proc_pid_rusage` 采样缓冲区越界修复自 `v1.5.0` 起在树内 + 原参数 2h 复跑 `通过`），不再列为未交付项。后续实现或联调若发现新的行为/签名冲突，仍须先在本表登记 `open` 再同步修订签名与行为文档，不得以「全部 fixed」豁免登记流程。

#### 8.2.1 已实现限额项的保留边界（验收事实）

G94–G99 的机制已实现（见上表裁决列）；以下边界是验收时必须承认的事实，不是待办：

- **G94 写队列背压**：计量是「条目行序列化字节 + 2 KiB 元数据信封（`writeEnvelopeBytes`）」的保守上界，不等于落盘字节数；暂停只拦新派发的工具副作用槽与新模型请求（`waitDispatch` 先于完成缓冲预留与审批门），已在跑的槽继续跑完；控制面（提交、取消、审批应答、快照、事件）不受暂停影响。
- **G95 增量合并**：16ms / 512B 是合并窗口上界而非精确节流；C 在发布任何非 `EventMessage` 事件前与 `stop()` 捕获失败预览前强制 flush，文本不跨事件边界，`Seq` 不改写。
- **G96 正文 LRU 与冷读**：只读重开（无 `Reader`）既不逐出也不冷读；`adopted` 在 Reader 安装后的首次路径同步才置位，因此空闲重开的会话在首次写或分页前不主动逐出；只逐出已确认、已定位且不在活动叶路径上的正文，未持久尾与活动路径常驻。
- **G97 冷回执磁盘索引**：`Close` 删除 `cold.index`（契约要求关闭清理），所以跨 Clean Close 的幂等去重不可能成立，测试覆盖的是崩溃重开（校验并截断残尾）；内存后端与 `OfflineDemo` 不建文件，保持配额拒绝。
- **G98 Steer 队列**：按目标 Run 计数，其他 Run 的待投递项不占本 Run 预算；满 32 组立即 `Rejected(queue_full)`，不排队等待。
- **G99 工具输出缓冲**：完成缓冲预留在审批门之前（`reserveCompletion` 先于 `askToolGate` / `waitApproval`），所以 4 个槽同时等审批时第 5 个槽在 worker 上等待——这是「满时停止新派发」的必然结果；单槽超 8 MiB 转 Blob，发布失败（5s 超时或无 Blob 存储）时模型可见文本为显式截断标记并注明 `full output not retained`，状态不改。
