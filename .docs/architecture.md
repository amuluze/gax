# gax 架构设计 v5.5（精简核心基线）

> **v5.5 修订（2027-01-02）**：Run 预算窗口耗尽且本窗口已有进展时，自动开启新的预算窗口继续同一 Run（最多 16 个自动窗口，无需手动点击「继续请求」）；轮次、请求次数与 token 账本按窗口重置，`Turn` 等事件身份保持 Run 内单调。无进展、自动窗口耗尽或下一次请求仍超出新窗口才 `failed(run_budget)`。同步 [Go 内核设计 v3.4](go-kernel.md)、[实现批次拆分 v3.2](batches.md) 与桌面设计 v1.30。

> **v5.4 修订（2027-01-02）**：与 [Go 内核设计](go-kernel.md) v3.3 同步连接测试判定——`Provider.Generate` 返回 `err==nil` 即视为端点、凭据与模型可用（`ping` 被 16 token 上限截断的 `StopLength` 不再误报连接失败）；15 秒测试超时返回「请求超时（15 秒）」，传输错误按脱敏短句映射（「连接被拒绝」「域名解析失败」「服务端错误（HTTP 5xx）」等），不输出原始错误文本；UI 渲染「连接失败：<Reason>」不重复前缀。同步桌面设计 v1.29。

> **v5.3 修订（2027-01-02）**：与 [Go 内核设计](go-kernel.md) v3.2 同步 EventTool 携带结果条目（`ToolEvent.ResultEntry`）——unknown 工具卡片出现当刻「记录核实结果」即可一次保存，不再依赖结果条目先进入历史；S 场景与公开入口不变。

> 2027-01-01：与 [Go 内核设计](go-kernel.md) v3.0 §1 同步终端 rail 渲染胶水上移为 Kite 可选包 `github.com/amuluze/kite/ui/terminal`（Experimental）：`internal/ui` 只以 `railScreen` / `ptyDriver` 两个适配器对接，网格绘制、Kite 键名映射与 IME 表面归视图；行为契约与 S 场景不变。2027-01-02：Kite PR #46 合入 `main` 后钉版推进为 `v1.5.4-0.20270101160347-d41d08522095`（合并提交 `d41d085220950032b773035e5d72b6161ebd3dee`）；同日 Kite PR #48（`ui/terminal` 宽字符按格对齐、背景 / 下划线接缝修复）合入 `main` 后钉版再推进为 `v1.5.4-0.20270102020459-a3324148f4e7`（合并提交 `a3324148f4e7587e4c094606fe6c81505cfc4727`）；同日 Kite PR #49（`ui/terminal` 渲染 `Dim` / `Italic`）合入 `main` 后钉版再推进为 `v1.5.4-0.20270102024340-fda262115afa`（合并提交 `fda262115afaf7089896fbde719d9240622a2065`）；同日 Kite PR #50（`ui/terminal` 默认格宽取等宽字体实测步进、宽于单元格的回退字形缩小画入）合入 `main` 后钉版再推进为 `v1.5.4-0.20270102035040-9334b319e8b2`（合并提交 `9334b319e8b26ffc4bfab42c723256add2f33c8f`）。钉版正文以 [Go 内核设计](go-kernel.md) G36 与本文 §8.1 为准。

> **v5.1 修订（2027-01-01）**：用户终端退出即关闭 rail——终端内 `exit` 或 shell 进程退出（含右键「终止用户终端」）不再保留最后屏幕、退出码或「重新启动」按钮；桌面宿主收起当前显示该工作区的终端 rail，并回收该工作区终端会话与 PTY，再次打开终端时新建 login shell。手动收起 rail 仍保留并继续读取 PTY。同步 [桌面产品面规范 v1.28](design/desktop.md)。
>
> **v5.0 修订（2027-01-01）**：拆除显式授权闸门并统一缺省审批——移除工作区「启用工程操作」（`SetWorkspaceEnabled` / `WorkspaceEnabled` / `WorkspaceSavedEnabled` / `RevocationPending` / `Manifest.DenyExecution` / `workspace_disabled`）与主请求「确认发送目标」/ 摘要「确认摘要目标」（`ConfirmTarget` / `ConfirmSummaryTarget` / `ConfirmedTargetID` / `ConfirmedSummaryTargetID` / `TargetConfirmed` / `TargetChanged` / `SummaryTargetConfirmed` / `target_unconfirmed`）；`TargetID` 与 `SummaryTargetID` 仅作路由身份展示与变更核验，发送前不再有前置确认；审批模式缺省改为 `yolo`（分层 `approval_mode` 缺省与回落值），硬拒绝（`.env` 等凭据与 `deny_paths`）、`approval_floor`、服务逐次确认、工具自带 `NeedsConfirm` 与 `Interactive=false` 失败关闭全部保留；CLI 移除 `--enable-workspace` / `--confirm-target` / `/confirm-target` / `/confirm-summary-target`，`--approval-mode` / `--yolo` 仍为本次打开的显式覆盖；桌面移除首次启用弹窗（`pg-first-run-mode`，稿面 38 → 37 页）、工作区横幅与目标确认横幅，设置页保留审批模式下拉（同时写入用户层默认）；同步 [Go 内核设计 v3.0](go-kernel.md)、[实现批次拆分 v3.0](batches.md) 与桌面设计 v1.27。
>
> **v4.23 修订（2027-01-01）**：新建会话审批档位改为**分层默认 + 显式覆盖**——用户层 `config.yml`（`<DataDir>/config.yml`，`DataDir` 为空时 `~/.gax/config.yml`）与项目 `.gax/config.yml` 新增 `approval_mode` 键（未存选择会话的默认档位，项目层只能收紧），`OpenOptions.ApprovalMode` 为本次打开的显式选择（G31 优先级最高；新建时落盘为会话选择，恢复打开仅本次生效、不回写 `Meta`），`Runtime.SetDefaultApprovalMode` 原子写入用户层默认，未存选择的会话在 `Reload(ReloadConfig)` 时跟随新默认而已存选择只被下限收紧；CLI `--approval-mode` / `--yolo` 改经 `OpenOptions.ApprovalMode` 传入，设置页「审批模式」下拉同时写入用户层默认；同步 [Go 内核设计 v2.22](go-kernel.md)、[实现批次拆分 v2.23](batches.md) 与桌面设计 v1.26。
>
> **v4.22 修订（2027-01-01）**：模型 API 密钥改为**本地加密 SQLite 凭据库**——密钥以 AES-256-GCM 加密存于 `<DataDir>/gax.db`（主密钥 `<DataDir>/gax.db.key` 0600），由 `sdk/auth.SQLiteStore` 读写；`sdk/auth.Resolver`、`Catalog.SaveProviderKey`、`View.KeyState`、连接测试、发现与内置 Provider 适配器均不再读取环境变量（也不使用系统 Keychain）；`sdk.New` 在 `Options.Auth == nil` 时默认装配该数据目录凭据库，`cmd/gax` 桌面与 Headless 共用；`models.yml` 的 `env_var` 仅保留为加密库键名标识（不读环境）；同步 [Go 内核设计 v2.21](go-kernel.md)、[实现批次拆分 v2.22](batches.md) 与桌面设计 v1.24。

> **v4.21 修订（2027-01-01）**：模型配置简化——内建预设补齐 Endpoint、环境变量、模型发现（含 Gemini 原生 `gemini-models-list`）与种子模型，添加内建服务商仅需填入 API Key；`Catalog.SaveProviderKey` 把 API Key 写入凭据库（不写 `models.yml`、不改 `CatalogRevision`；v4.22 改为本地加密 SQLite 实现，不再读取环境变量）；`Catalog.View.KeyState` 与连接测试、发现即时识别已保存密钥，无需重启；`ProviderPreset.Discovery` 公开；同步 [Go 内核设计 v2.20](go-kernel.md)、[实现批次拆分 v2.21](batches.md) 与桌面设计 v1.23。

> **v4.20 修订（2027-01-01）**：批次 3 第二个独立项首个切片——`AuthResolver` 系统凭据库与 OAuth2 刷新：新增公开包 `sdk/auth`（`New(Options)`、`Store`、`SystemStore`、`Secret`），经 `sdk.Options.Auth` 注入；`env:` 先环境后凭据库、`acct:` 仅凭据库；OAuth2 bundle 到期前并发单飞刷新并轮换持久化，错误仅返回脱敏 `ErrorAuth`；不新增内核接口。同步 [Go 内核设计 v2.19](go-kernel.md) 与 [实现批次拆分 v2.20](batches.md)。见 [批次 §5.3](batches.md)。

> **v4.19 修订（2027-01-01）**：批次 3 第二个独立切片——新增内置 `gemini` 协议（`GeminiFactory`）：Google Gemini 原生 `streamGenerateContent?alt=sse`（及 JSON 响应兼容）、`systemInstruction` / `contents`（`text` / `inlineData` / `functionCall` / `functionResponse`）、`functionDeclarations` 与 `toolConfig`、`generationConfig.maxOutputTokens` 与 `thinkingConfig`（`thinkingBudget` / `includeThoughts`）、`finishReason` 与用量映射；`thoughtSignature` 以 `message.Opaque{Kind:"gemini_thought_signature"}` 绑定 `Scope` 持久化并去重回放；HTTP / SSE 错误分类与 `Attempts=1`；不含 Vertex、模型发现与预设变更。同步 [Go 内核设计 v2.18](go-kernel.md) 与 [实现批次拆分 v2.19](batches.md)。见 [批次 §5.2](batches.md)。

> **v4.18 修订（2027-01-01）**：批次 3 首个独立切片——新增内置 `openai-responses` 协议（`OpenAIResponsesFactory`）：`/responses` 端点与 Bearer 认证、`instructions` / `input` 项（`input_text` / `input_image` / `function_call` / `function_call_output`）、扁平 function tools / `tool_choice`、`max_output_tokens`、`reasoning.effort` 与 `include:["reasoning.encrypted_content"]`、SSE 与 `response.completed/incomplete/failed` 映射；推理输出以 `message.Opaque{Kind:"openai_responses_reasoning"}` 绑定 `Scope` 持久化并在跨目标时剥离；`incomplete_details.reason=max_output_tokens` 映射 `StopLength`；模型发现与只读能力探测支持 `/responses` 端点去尾。见 [批次 §5](batches.md)。

> **v4.17 修订（2027-01-01）**：仅同步文档台账——[Go 内核设计](go-kernel.md) 升至 v2.16、[实现批次拆分](batches.md) 升至 v2.17、验收证据矩阵升至 v1.2（剩余 `未登记` / `未执行` 清零为 `部分`）；行为契约文本未变。

> **v4.16 修订（2027-01-01）**：仅同步文档台账——[Go 内核设计](go-kernel.md) 升至 v2.15、[实现批次拆分](batches.md) 升至 v2.16、验收证据矩阵升至 v1.1；修复内核基线版本引用、批次 `CancelCompact` 旧描述与架构图 G94–G99 过期状态；行为契约文本未变。

> **v4.15 修订（2027-01-01）**：仅同步版本引用——[Go 内核设计](go-kernel.md) 升至 v2.14（P2 台账：内核 §8.2.1 保留 G94–G99 边界、验收证据矩阵与 `desktop.md` TC 重分类），行为契约文本未变。

> **v4.14 修订（2027-01-01）**：与 [Go 内核设计](go-kernel.md) v2.13 同步 P1 契约长尾闭合（发现缓存 `Reload` 收养、K42 即时用量、路由快照联动文字按实际机制修订），Headless CLI 契约补齐三项既有能力入口：`--summary-model <provider/id>` 显式选择独立摘要模型（与主模型不同时须 `/confirm-summary-target <id>` 单独确认）、`gax models probe <provider/model>` 只读探测模型能力并输出 JSON（不写 `models.yml`）、`--output-format json` 仅 `print` 支持而 `chat` 传入即按输入错误退出（不再静默忽略）。其余契约文本不变；实现与证据见 [批次 §3.3.3](batches.md)。以下为 v4.13 历史修订。
>
> **v4.13 修订（2027-01-01）**：与 [Go 内核设计](go-kernel.md) v2.12 同步 G94–G99 限额与冷读机制闭合——写队列序列化字节背压与派发暂停、文本增量 16ms / 512 字节合并、正文 32 MiB 字节 LRU 与 `Reader.ReadRange` 定向冷读、冷回执可丢弃磁盘索引、Steer 32 组 / Run、工具输出 8 MiB / 槽与会话 32 MiB 完成缓冲预留；§5.2 与 §6 契约文本不变，实现与证据见 [批次 §3.3.3](batches.md)。以下为 v4.12 历史修订。
>
> **v4.12 修订（2026-12-31）**：与 [Go 内核设计](go-kernel.md) v2.11 同步系统提示与契约闭合：请求快照按「固定基础指令块 → 项目说明 → Skill 索引 → `BeforeRequest` 片段 → 会话尾部指令」组装，项目说明按 §5.2 上限截断并标注来源，`AGENTS.md` 存在但被拒绝或不可读时不回退 `README.md`，`OfflineDemo` 不读项目说明；Skill 解析诊断经 `Snapshot.SkillDiagnostics` 与 `ConfigEvent.SkillDiagnostics` 暴露给宿主。`CancelCompact` 对不匹配 ID 返回 `ErrStale`，工具同名冲突在 `sdk.New` 阶段返回 `ErrConflict`，Runtime 模型请求信号量默认 32 且不再静默压到 16，用户终端回滚默认统一 10000 行。
>

> **v4.11 修订（2026-12-31）**：与 [桌面设计](../DESIGN.md) v1.16 同步会话窗口显示与输入边界：已完成思考行只在当前窗口保留流式推理文本（内核不持久化）；消息列未投递输入气泡按 `InputID` 去重，本地命令输出与续跑说明行作为已持久化非模型历史展示；`@file` 内联补全只插入工作区相对路径纯文本，不创建附件引用或上下文；新会话无工作区时保留待附加图片与草稿，确认添加工作区后打开会话且不自动提交；剪贴板图片粘贴仅由 macOS 宿主提供。Go 内核设计仍为 v2.10，Kite 钉版与终端门禁不变。
>
> **v4.10 修订（2026-12-31）**：与 [Go 内核设计](go-kernel.md) v2.10 的 G92–G93 和 [桌面设计](../DESIGN.md) v1.13 同步。①VT 引擎确定为 gax 自研纯标准库 `internal/term`（不再移植 motty，`THIRD_PARTY_NOTICES` 移除 motty）；②Kite 模块钉版推进到伪版本 `v1.5.3-0.20261230152923-4b631661e9a8`（PR #45，K-CANVAS / K-IME / K-VET / K-BUILD 已交付）；③桌面宿主增量：文档视图、工作区折叠与可调栏宽、原生文件夹选择器、非归档会话删除确认、原生红绿灯垂直对齐、终端 rail 精简；④包图与实现对齐：移除不存在的 `internal/prompt`，`internal/agent` 为单次模型调用薄适配，主 Loop / 请求组装 / 工具调度在 `internal/coding`。
>
> **v4.9 修订（2026-12-30）**：与 [Go 内核设计](go-kernel.md) v2.9 的 G76–G91、K48–K63 和 [桌面设计](../DESIGN.md) v1.12 同步。把授权、数据、进程与事务四个边界落实到派发、保存、重开和失败路径；保留既有执行约束及 Kite v1.5.2 与终端门禁。
>
> 设计基线 · 2026-12-31。本文规定目标行为和实现边界，不代表已实现或已通过验收；当前 Go 实现范围见批次 §2.2（1A/1B 内存切片）、§2.3（1C 文件会话、崩溃恢复、会话树与生命周期切片）、§2.4（1D 内置文件工具、监督 bash、后台作业与核实切片）、§2.5（1E 模型适配器、有限重试、模型目录与压缩切片）与 §2.6（1F 进程内扩展与 Headless CLI 切片），未覆盖的行为仍属设计目标。窗口视觉与交互见 [DESIGN.md](../DESIGN.md) 根总纲与[桌面产品面规范](design/desktop.md)，Go 包依赖、公开签名与并发协议见 [Go 内核设计](go-kernel.md)，落地顺序见 [实现批次拆分](batches.md)，架构图索引见 [架构图](architecture-diagrams.md)。本文取代 v3.1（历史版本可从 git 记录查阅）。

**gax 是用 Go 实现、以 Kite 原生 GUI（`github.com/amuluze/kite`，专为 gax 打造并协同迭代）为主入口的桌面 Coding Agent。** 精简核心只做三件大事并做扎实：**会话闭环**（模型流、工具、输入调整、审批、压缩、会话树与重开恢复）、**双终端**（模型使用的持久 Agent Shell 与后台命令、用户独立的桌面终端 rail）、**进程内可扩展端口**（工具、Provider、命令与 Skill、生命周期 Hook 四类注册与订阅接口）。

## 0. 阅读导航

### 0.1 任务 → 最小阅读集合

| 任务 | 必读 | 按需补读 |
|------|------|----------|
| 定范围、裁剪边界与裁决顺序 | §1 | §2、go-kernel.md §1 |
| 改输入 / 运行 / 审批 / 失败语义 | §3、§6 | §8.2 |
| 改会话树 / 存储 / 恢复 / 导出 | §4 | §2.1–§2.3 |
| 改模型 / 上下文 / 重试 / 压缩 | §5 | §2.1 |
| 改工具 / Shell / 作业 / 配置 / 扩展 / 信任边界 | §6、§7 | §2 |
| 改桌面宿主、窗口或投递契约 | §8 | go-kernel.md §3、§5 |
| 查验收场景 S1–S12 与实施顺序 | §9 | batches.md §4 |

### 0.2 阅读规则

1. 按上表读最小集合；涉及签名或并发协议再读 `go-kernel.md` 对应章节，不整读两份长文。
2. 本文规定行为契约；与 `DESIGN.md`、`desktop.md` 或 `.pen/gax.ax` 冲突时以本文为准，差异登记到对应缺口台账。

## 1. 设计原则、范围与裁剪边界

1. **先定义会话与终端行为，再选择宿主呈现。** Headless（CLI / Print）与 Kite 桌面共用同一个 `sdk` 与执行内核；有没有窗口不改变工具注册、审批规则或会话树语义。
2. **执行内核原生实现，单进程自足。** Go 1.26 实现会话协调、模型流、工具调度、双 Shell、历史树与压缩。不依赖常驻 daemon、外部数据库、Node/Python 扩展宿主或内嵌 Web 服务。语言服务器、用户 Shell 等外部程序按能力使用，不是打开会话的前提。
3. **单一写者与显式身份。** 会话协调者独占运行状态与 Run 终态，主 Loop 独占当前执行进度，日志写者独占文件偏移与租约；三者通过带身份的值和消息交接，不共享可变会话对象。
4. **可扩展性落在稳定的进程内端口，而不是预建插件平台。** 内置工具、第三方 Go 工具、内置 Provider、自定义 Provider、本地命令与 Skill 全部走同一公开接口注册。外部扩展（MCP、子进程插件、RPC 客户端）未来作为适配器接入这些端口，不反向进入内核。
5. **按可观察证据验收。** 每条行为以可重放场景验证：输入何时生效、模型看到什么、哪些工具有副作用、事件顺序、落盘与重开结果。证据状态四选一：`未执行 / 通过 / 失败 / 不可验证`。

### 1.1 核心保留与裁剪非目标

| 领域 | 精简核心保留（当前基线） | 裁出核心（非当前目标） | 未来扩展挂点（§7.3） |
|---|---|---|---|
| 输入与运行 | `Prompt`（空闲启动）+ `Steer`（运行中调整方向，下一安全边界生效）+ `Abort`（仅停止 / 停止并取回）+ `Continue`（空闲时不追加用户消息续跑）；本地斜杠命令可零次模型调用直接完成；单条撤回、暂存编辑与持久待取回批次 | `Aside`、`FollowUp`、`AbortAndPrompt` 路由；`immediate/wait` 中断细分；`one-at-a-time/all` 批量策略；流内中断重采样 | `Route` 可向后新增枚举值；「继续请求」用 `Input.Continue` 表达而不新增 `Route`；不为兼容旧值改变 `Steer` 边界语义 |
| 会话执行 | 单会话最多一个活动 Run 与一个主 Loop；`Run / Turn / Attempt` 分层；`RunResult`（成功/失败/停止）与静稳 `settled` | `Loop` 作为公开三层嵌套实体与多 Loop 嵌套恢复状态机；公开 `WaitForRunEnd`（保留 `WaitRun` 与 `WaitForSettled`） | 多阶段连续执行仍在单 Loop 内完成，不暴露额外状态层 |
| 会话树 | 树形 JSONL 与父链；`Navigate` / `Branch` / `Fork`；重开校验与中断尾部修复 | 助手块级截断（`Cut.Block`）；离开分支自动生成模型摘要；`checkpoint` / `rewind` 探索回收工具 | `Tree` 接口与条目类型可扩展新条目，不改 `parentId` 链 |
| 上下文 | 输入预算估算与上下文百分比；手动 + 阈值/溢出最小压缩（模型摘要生成新条目，不删旧历史） | 分支摘要合并、Provider 原生历史替换、空闲自动压缩、多候选无收益循环策略 | 压缩通过内部策略接口迭代；`Hooks.BeforeRequest` 可补充只读上下文 |
| 模型 | `model.Provider` 端口；Anthropic Messages、OpenAI Chat Completions 兼容（含 Ollama 类端点）、OpenAI Responses（批次 3 首个切片）、Gemini（批次 3 第二个切片）与离线确定性 Provider；`AuthResolver` 默认从 `<DataDir>/gax.db` 本地加密 SQLite 凭据库读取，`sdk/auth` 提供 AES-256-GCM 加密存储与 OAuth2 刷新，不读环境变量；`SetModel` / `SetThinking`；有限 Attempt 预算与瞬断/限流退避 | Vertex、Bedrock 等内建矩阵；凭据池轮换、多角色自动回退链；Provider 服务端会话租约暂存 | 新协议经 `model.ProtocolFactory` 注册；OAuth/凭据库实现 `AuthResolver` |
| 工具与审批 | 内置 `read / write / edit / glob / grep / bash`；进程内 `tool.Registration` 注册与 `AllowedTools` 筛选；三档审批（默认 `yolo`，分层 `approval_mode` 缺省值）+ 强制下限与硬拒绝；结果 Hook 改写模型可见文本 | `ask / todo / task / wait / eval / checkpoint / rewind` 内置工具；magic 辅助模型编辑与 4 种 Edit 协议矩阵；`always-ask-cached`；工具推测执行；沙箱/隔离执行后端 | 新工具经 `tool.Registration` 注册；进程隔离作为未来外部执行后端接入 |
| Shell 与后台 | Agent 持久 bash（cwd/变量保留、超时转后台）；本会话后台 Shell 作业列表、取消、输出读取与去重结果交付；独立确认的常驻服务只通知 | 子代理、Advisor、Collab、`AgentRegistry` / Agent Hub；`each/all` 分组暂扣窗口与 run-ms 计时重设算法 | 子代理可作为进程内 `task` 工具调用 `Runtime.Open` 实现 |
| 会话模式 | 审批模式三档（`write` / `always-ask` / `yolo`），无独立「模式状态机」 | Plan / Goal / Loop / Vibe / Prewalk 五种内建模式及其交接状态机 | 用 `Hooks.BeforeRequest`（追加提示）+ 工具 `Selection`（筛选工具）组合实现模式扩展 |
| 配置与扩展 | 分层配置（默认 → 用户 → 项目收紧 → 会话）；`models.yml`；命令注册表、SkillSource、进程内生命周期 Hook（3 个点位） | MCP Host、外部扩展进程协议、JS 扩展宿主、插件商店与热加载；运行中 Go 代码热替换 | MCP 远端工具适配为 `tool.Registration` 注入 `tool.Registry` |
| 宿主与互操作 | Kite 桌面主窗口 + 终端 rail；Headless CLI / Print；JSONL 原生格式版本化 | RPC / daemon 对外服务、通用多进程调度（保留本机写租约与目录引用锁）；外部会话格式导入导出互操作；记忆后端；Eval Python/JS 内核；SessionSecrets 代号投影与流式规则中断 | `session.Session` 窄接口可直接被 RPC 适配器映射；原生格式用 `version` 演进迁移器 |
| 桌面界面 | 窗口壳（标题栏/侧栏/标签/状态条）、消息与工具卡、输入窗口（草稿/Steer 待发/暂存）、审批确认、模型设置与选择、命令面板、终端 rail、文档视图、工作区折叠与可调栏宽、原生文件夹选择器、归档会话 | Agent Hub、子代理树视图、独立差异审阅页、浏览器/画布/SSH 主机 rail、图形化分支树编辑器 | 新视图只订阅 `Observer` 与调用窄接口，不持有执行状态 |

### 1.2 裁决顺序

1. **行为契约优先**：本文规定可观察行为。
2. **跨包交接其次**：`go-kernel.md` 规定 Go 类型与并发协议。若 Go 签名无法实现本文行为，属于内核契约缺陷，记入 `go-kernel.md` §8 缺口表并修订签名；不得为迁就旧签名删减行为，也不得以行为条款为由私加未声明字段。
3. **呈现服从契约**：`DESIGN.md` 与 `.pen/gax.ax` 只规定呈现，不裁决运行行为。

### 1.3 四个边界

| 边界 | 要回答的问题 | 裁决与入口 |
|---|---|---|
| 授权 | 谁能改工程，历史实际发给谁？ | 审批模式与强制下限决定工具能否执行（§6.2）；[实际路由](#51-provider-流与认证端口)按绑定计算并展示 `TargetID`，发送前复核路由而不需用户前置确认；[硬拒绝](#71-配置与资源发现)始终生效。 |
| 数据 | 哪些内容可见、能恢复、能外发？ | [树与草稿](#41-会话树语义)按视图和修订裁决；[存储与导出](#42-存储布局与三个存储端口)先保证对象持久再发布引用；[工具证据](#43-工具结果完成即落盘证据模型按声明序投影)与可见图文分离，[文件覆盖](#63-内置工具与-edit-协议)保留恢复依据。 |
| 进程 | 哪个命令已获准执行，退出能否证明？ | [Agent Shell 与作业](#64-agent-持久-shell-与后台-shell-作业)先同步身份再放行；无法证明退出时隔离冲突，不凭 PID 接管；[用户终端](#65-桌面用户终端终端-rail)独立。 |
| 事务 | 并发停止、部分失败、重开后谁有权提交？ | [输入接纳](#33-输入模型promptsteer-与停止取回)可在取得 RunID 前取消；[创建与删除](#42-存储布局与三个存储端口)只发布完整会话；[重开](#44-重开校验与中断修复)只读取一致前缀，可写修复另建代次。 |

## 2. 运行关系与所有权

### 2.1 模块分层

```mermaid
flowchart TB
    GUI[Kite 桌面 desktop / ui] --> SDK[公开 sdk 装配根]
    CLI[Headless CLI / Print] --> SDK
    EXT[进程内扩展 Go 包] --> EXTAPI[公开 sdk/extension · tool · model]
    SDK --> S[internal/coding 会话协调者与主 Loop goroutine]
    S --> A[internal/agent 单次模型调用适配]
    S --> H[internal/history 会话树与投影]
    S --> CP[internal/compact 上下文压缩]
    S --> AI[internal/ai 有限重试与退避]
    S --> T[internal/tools 工具注册与内置工具]
    S --> SH[internal/shell Agent 持久 Shell]
    S --> G[internal/gate 跨会话资源门]
    S --> SK[internal/skills Skill 索引]
    S --> J[internal/jobs 有限作业与常驻服务]
    J -. 启动与终态证据 .-> S
    SH --> WG[每次启动的父进程看护与执行闸]
    J --> WG
    H --> JN[sdk/journal Store / MetaStore / BlobStore 端口]
    AI --> MP[sdk/model 每模型固定 ProviderBinding]
    MP --> AU[按实际 TargetDescriptor 解析凭据]
    SDK --> ST[internal/store JSONL / 元数据 / Blob 文件实现]
    SDK --> PV[internal/providers Anthropic / OpenAI 兼容 / OpenAI Responses / Gemini / demo 适配器]
    SDK --> CAT[internal/catalog 模型目录实现]
    CAT --> MP
    GUI --> TM[internal/term + internal/termhost 用户终端]
    GUI --> KTV["kite/ui/terminal 字符网格视图 · Experimental"]
    KTV -. Screen / Driver 适配 .-> TM
    EXTAPI -. 进程内注册 .-> SDK
```

依赖方向：`host（cli / desktop）→ sdk → internal/coding`（`internal/coding` 另导入 `agent / ai / compact / gate / history / jobs / shell / skills / tools`）；`agent` 仅依赖 `sdk/message` 与 `sdk/model`，不依赖 `history`、`store`、`config` 或具体厂商。**当前实现没有独立的 `internal/prompt` 包**：请求快照、系统提示与 Skill 系统块（`internal/skills.Index.SystemBlock`）在 `internal/coding`（`run.go` / `model_request.go`）组装，工具 Schema 来自 `internal/tools.Registry.Specs`，请求前 Hook 在 `internal/coding.generateWithRecovery` 追加。`sdk` 是唯一装配根，直接构造具体实现并通过端口注入内核，不使用服务定位器或全局「当前会话」。`internal/history` 只经 `sdk/journal` 端口落盘，`internal/ai` 只经 `sdk/model` 端口出网；`internal/store`（文件实现）与 `internal/providers`（协议适配器）仅由 `sdk` 构造并注入，内核包不直接依赖（包边界以 `go-kernel.md` §1 为准）。

**装配与持有**：`internal/agent`（单次 `Loop.Send/Run` 适配）、`internal/gate`、`internal/jobs`、`internal/providers`、`internal/store` 与 `internal/catalog` 由 `sdk` 构造；`internal/coding` 在 Open 时构造 `internal/tools.Registry`、`bashSession`（`internal/shell`）与 `internal/skills` 索引，并直接调用 `internal/ai`（`generateWithRecovery`）与 `internal/compact`；工具批次调度与审批裁决也在 `internal/coding`（`run.go` / `tool_exec.go` / `approval.go`），`internal/tools` 只负责注册校验与内置工具，不导入 `internal/shell`。`bash` 工具由 `coding` 以普通 `tool.Registration` 注册，`tool.Invocation` 不携带 Shell 句柄；`coding` 持 `internal/jobs` 实例并接收作业信箱。模型目录实现 `internal/catalog` 同样由 `sdk` 构造并暴露为 `model.Catalog`（§7.1）。包边界以 `go-kernel.md` §1 的内部包表为准。

**构建隔离**：`cmd/gax/main.go` 与 `cli.go` 不带标签，`entry_headless.go`（`//go:build !desktop`）与 `desktop.go`（`//go:build desktop`）互斥提供 `entry`（详见 `go-kernel.md` §1 与 G36）；只有 `desktop.go` 导入 Kite 壳层 `github.com/amuluze/kite/app` 与 `internal/ui`，`internal/ui` 自身不带标签且只 import Kite 跨平台核心包 `github.com/amuluze/kite/ui` 及其可选包 `ui/markdown`、`ui/terminal`（不 import `kite/app`）。默认构建（不带标签）只包含 Headless 与纯 Go 终端仿真，不含 Kite 依赖。CI 用 `go list -deps ./cmd/gax` 断言默认构建传递依赖不含 `github.com/amuluze/kite`、窗口绑定与用户 PTY 视图包；Kite 核心 `ui` 与壳层 `app` 均已核实可在 `CGO_ENABLED=0` 下跨平台编译（含 Linux），因此 `go test ./internal/ui` 配合 Kite `ui.NewTester` 可无窗口运行。

### 2.2 作用域与所有权

| 生命周期 | 拥有者与数据 | 结束方式 |
|---|---|---|
| Runtime | 一个 `sdk.Runtime` 实例：模型目录快照、进程内注册表快照（Tool / Provider / Command / Skill / Hook）、共享 HTTP 连接池与限流、已打开会话注册、后台 Shell 作业路由、工作区与规范路径资源门 | `Close(ctx)` 停止新建会话并关闭所持会话，释放共享资源；同进程可建多个独立 Runtime |
| Workspace | 明确的规范化 `cwd`、项目配置只读视图、工作区级用户终端（仅桌面 `TerminalManager` 按工作区持有一个）；工作区列表（路径与排序）是宿主状态，由桌面持久化到 `~/.gax/workspaces.json`，内核不持有工作区注册表 | 移除工作区前用 `Runtime.List` 展示关联会话与终端；不删除仓库文件与历史 |
| AgentSession | 独立会话树与历史句柄、主 Loop（一次 Run 内常驻，让出或终结即退出）、模型与思考等级、审批模式、工具视图、Agent 持久 Shell、Steer 待投递队列、暂存与待取回批次、草稿、压缩状态 | `BeginDispose` 拒绝新工作，`Close(ctx)` 幂等等待清理；GUI 切换标签不是 `Close` |
| Run / Turn / Attempt | Run 是一次连续工作期（可因等待有限后台命令处于 `waiting`）；Turn 是一次模型响应及其工具批次；Attempt 是一次真实模型请求尝试 | Run 终结后拒绝旧身份迟到结果推进新状态；关闭视图不销毁 Run |
| View | 窗口选中会话、`viewEpoch`、滚动锚点、展开态、焦点、IME 预编辑；草稿按会话保存于 `MetaStore` | 可重建；重进视图只换观察对象，不影响后台会话 |

禁止 `os.Chdir`、改写进程环境或按「最后打开的会话」路由请求。所有会话、工具与 Shell 操作显式携带 `CWD` 或会话绑定路径。桌面多会话各自可以拥有活动 Run，不设全局「同一时刻只允许一个 Run」的互斥锁；资源压力由 Runtime 共享的模型请求并发与工具执行并发配额约束。

**资源边界（G55）**：每 Runtime 最多 16 个活动 Run（含等待和停止中）、32 个作业（含服务）且每会话最多 4 个；每槽输出预算 8 MiB，超限截断标记并按需转 Blob，每会话预留 32 MiB 收口空间，不供新工作挤占。Blob 上限每会话 512 MiB、Runtime 数据根 4 GiB，发布及复制前预占，容量不足拒绝发布，不留悬空引用。不可协作的回调以 Runtime 最多 8 个隔离名额约束，启动前取额，超时隔离迟到结果、直到真实退出才还额；不能以取消 ctx 假装已释放。容量不足时明确报告限流或保存错误，拒绝新工作，不跳过审批、丢终态或无界堆积。

### 2.3 Runtime 会话管理入口

除 `Open` / `Close` 外，`Runtime` 提供会话目录与生命周期入口（签名见 `go-kernel.md` §1.1）；`Runtime.Providers()` 另返回模型目录端口 `model.Catalog`（见 §7.1），与 Runtime 同生命周期（`Close` 后调用返回 `ErrCatalogClosed`）：

| 入口 | 语义 | 约束 |
|---|---|---|
| `List(ctx, SessionFilter)` | 按工作区 `CWD` 与归档状态筛选，返回 `SessionSummary`（`ID / CWD / Title / EntryCount / Archived / CreatedAt / UpdatedAt / State`） | 只读 `MetaStore.ListMeta` 的 ready 摘要，不打开日志、不获取写租约 |
| `Archive(ctx, id, archived)` | 置位或清除归档标记 | 归档前须结束相关运行且无未解决的作业归属；不删除历史、草稿或暂存 |
| `Delete(ctx, id)` | 排他登记删除墓碑，按 §4.2 清理三个存储端口 | 仅允许已归档、无打开实例、无活动 Run、无未解决作业归属 的会话，否则 `ErrBusy`；删除后应用内不可恢复 |
| `ResolveUnknown(ctx, sessionID, jobID, note) error` | 目录失效时关闭只读实例后离线核实 | 仅 ready、无打开实例，持独占守卫及写租约核对未决身份；只写核实证据，不加载项目、不发信号、不启用执行 |
| `CollectBlobs(ctx, id) error` | 离线回收未引用对象 | 需取得独占维护权，仍有打开实例或读流报 `ErrBusy`；失败不删可达对象 |
| `OpenSessions()` | 当前进程已打开的会话句柄快照 | 供「后台保留运行」的标签重新找回会话 |
| `Rebind(ctx, sessionID, expectedCWD, newCWD) error` | 用户明确确认后迁移工作区绑定 | 仅已关闭、可写且无未解决作业归属的会话，独占租约下核对旧绑定与新目录，条件写入 `Meta.CWD` 与新目录身份并清除会话已存审批选择（回落分层默认）；不搬仓库、不自动续跑 |

`Meta.Title` 由协调者在首条用户消息落盘后写入（取该消息文本前若干字符并截断），`Meta.EntryCount` 与 `Meta.CreatedAt` 随追加维护；侧栏与归档页所需字段一律来自 `MetaStore`，不读日志正文。

**历史与工作区分离（G50）**：`Resume` 只读按 ID 寻址，旧目录缺失也能查看历史与附件，不创建或进入目录，不加载项目执行环境，不修复、不写回、不启动模型、命令、工具或 PTY。可写恢复不得偷偷采用当前目录；绑定缺失或指定路径与规范化 `Meta.CWD` 不符时报 `ErrWorkspaceChanged`，界面提供只读查看或关闭后显式 `Runtime.Rebind`。重绑后重新加载新项目配置与收紧策略、清除已存审批选择（回落分层默认）；旧草稿和历史不等于执行许可。

**绑定身份（G60、G85；v5.0 收敛）**：`Meta.WorkspaceID` 绑定规范 CWD 与目录文件身份，不只比较路径，用于只读/可写恢复与 `Rebind` 校验以及界面展示。v5.0 起不再有每会话工作区启用/撤销状态：`WorkspaceEnabled`、`WorkspaceSavedEnabled`、`RevocationPending` 与 `Manifest.DenyExecution` 全部移除，新会话、恢复、Branch/Fork 副本与重绑均无前置启用步骤；非读工具直接按 §6.2 审批裁决与硬拒绝规则执行，与 `yolo`、已答审批或宿主交互性无关。原路径目录被替换仍使可写 Resume 报 `ErrWorkspaceChanged` 并须显式重绑；已越过副作用起点的操作按真实结果收口，不声称回滚。

## 3. 会话执行、输入与事件

### 3.1 宿主窄接口

宿主只持有 `session.Session`，通过访问器拿窄接口（完整签名见 `go-kernel.md` §3）：

| 接口 | 方法 | 核心语义 |
|---|---|---|
| `Control` | `Submit` | 提交 `Prompt`（空闲启动 Run）、`Steer`（运行中排队调整方向）或 `Continue`（空闲时不追加用户消息续跑）；返回接纳/排队/本地已处理/拒绝回执，不等模型结束 |
| | `CancelAdmission(ctx,promptID) error` | 停止尚无 RunID 的接纳，按 §3.3 与接纳提交串行裁决 |
| | `Abort` | 对指定活动 Run 执行 `Interrupt`（未提交模型输入 转暂存）或 `Withdraw`（停止并取回未提交模型输入 到持久待取回批次），清理完成后返回；目标 Run 已结束或会话空闲时返回空 `Restored`，不改队列与暂存 |
| | `Respond` | 定向应答一次性审批请求；过期、已答或非本实例请求拒绝。主任务在等该应答时此入口必须可用 |
| | `LookupInput` | 按 `PromptID` 查询最近回执与最终 `Outcome`；同 ID 同内容幂等，同 ID 不同内容报冲突 |
| | `WaitRun` | 只等指定 Run 的已发布终态 `RunResult`；后继 Run 不阻塞它。终态缓存淘汰后明确报 `OutcomeUnknown` |
| | `WaitForSettled` | 等当前无活动 Run、无接纳交接、无待投递输入、无计划唤醒时返回 `settled` 事件的观察游标；超时不取消会话工作 |
| `Inbox` | `CancelInput` / `RemoveStaged` / `SaveDraft` / `ResolveRestore` | 单条撤回**未认领** Steer（`toStaged` 决定转暂存或直接移除）、按稳定 InputID 移除暂存项、保存草稿并返回新草稿修订；已认领未提交项返回 `Busy`（须 `Abort(Withdraw)`） ；待取回批次仅通过 §3.3 的条件合并或转暂存消费 |
| `Tree` | `Navigate` / `Branch` / `Fork` | 基于完整 `ViewID` 与 `EntryID` 切点操作，导航另带草稿决策，不用界面行号；详见 §4.1 |
| `Observer` | `Snapshot` / `Subscribe` / `HistoryPage` / `HistoryEntry` | 快照与游标原子对应；按游标增量订阅，环溢出明确报 `Gap` 后重取快照；历史按**全树物理顺序**分页，条目带子节点数（>1 即分支点）与是否在当前叶路径上；快照含本会话后台作业表（`Snapshot.Jobs`），作业状态变化与终态走 `jobs` 事件（`JobEvent`） |
| `Config` | `SetModel` / `SetThinking` / `SetApprovalMode` / `Reload` | 前三种选择变更由 C 按接收顺序排入与 `pendingNav` 共用的单飞 `SaveMeta` 队列（C 不阻塞等盘），在每次落盘成功回执 `metaSaved` 的串行提交点更新对应已生效选择并返回实例内单调递增的新 `ConfigRevision`（FIFO 后发覆盖先发，不影响已发出的在途 `Generate`；落盘失败保持旧值返回 `error`，调用方 `ctx` 只控制自身等待）；持久化字段随 `Meta` 保存到 `state.json` 跨重开恢复（§4.1 / §4.2）。`Reload`（`ReloadConfig`/`ReloadSkills`）重读外部配置与 Skill 索引，与 `Catalog.Reload` 共用路由快照重建函数，在 worker 解析后交 C 提交；重载失败保留可诊断旧状态 |
| `History` | `Compact` / `CancelCompact` / `RecordVerification` / `Export` | 定向手动压缩与取消（§5.2）；对未知工具结果追加核实说明（§4.4）；按 §4.2 分享、备份或抢救，不触发模型或工具 |
| `Jobs` | `List` / `Cancel` / `ReadOutput` / `ResolveUnknown` | 查询、取消本会话受管 Shell 作业、读取增量输出或核实未知归属；不控制其他会话 |
| 保存 | `Session.Flush(ctx) (session.SavePoint, error)` | 等捕获的日志与元数据前缀持久化，不关闭会话（§4.2） |
| 生命周期 | `BeginDispose` / `Close` | 两阶段释放；`Close` 幂等并等待真实清理，调用方 ctx 超时只解除自身等待 |
| 附件 | `PutAttachment` / `OpenAttachment` | 把图片等附件发布到本会话 `BlobStore`（单件上限与类型限制见 `go-kernel.md` §5.2，默认 20 MiB），按 `Blob` 读回并校验该对象在本会话可见引用集合内；未挂接对象由会话固定，调用方负责关闭返回流并释放其独立读保护 |

模型文本 `Submit` 在持久交接派发前可随调用方 ctx 取消；一旦派发 `Meta.Pending` CAS，ctx 超时只解除等待，不能撤回在途提交。应答不明在本实例按 `PromptID` 调 `LookupInput`，重开查历史与暂存，不盲目重投。接纳后执行归会话所有，关闭视图不取消工作。

**唯一观察来源（G43）**：`Observer.Snapshot` 在同一游标给出 `Model / Thinking / ApprovalMode / ConfigRevision`、`WorkspaceID / ApprovalFloor`、`TargetID`、`SummaryTargetID`、`Admitting []message.PromptID`、`View`、`Draft`、`Pending []PendingInput`（`Receipt / Text / Files / Claimed`）、暂存、`Restores`、活动 `Streams` 与未完成预览 `FailedStreams`、`Verified`、`SaveErr`、`CWD / ReadOnly / Compacting / CompactID`，以及运行、作业、审批与保存水位。`EventConfig / EventInbox / EventView` 是带游标的分类失效通知；宿主重读不早于该游标的快照，不能从回执、侧栏缓存或目录反推第二套状态。

### 3.2 执行单位与状态

- **Session** 是可恢复的会话树；**Run** 是一次连续工作期（空闲被输入唤醒 → 若干 Turn → 结束，或因有限后台命令未完成进入 `waiting`）；**Turn** 是一次模型响应及随后整批工具处理；**Attempt** 是一次底层模型请求传输，只用于流归属与用量去重，不是用户任务。
- 单会话同一时刻最多一个活动 Run、一个主 Loop。协调者串行处理所有改变运行状态的事件。
- 公开 `RunState` 只有 5 个稳定值：`idle`、`running`、`waiting`（Run 未终结，主动让出等待有限后台命令结果）、`stopping`（收到停止意图正在收口）、`closed`（会话实例已释放，不写入历史终态事件冒充成功）。
- 最近一次已终结 Run 的结果由 `Snapshot.LastRun`（`completed / failed / stopped` + `Reason`）提供，重连或重抓快照后界面仍能区分「已完成 / 已停止 / 运行失败」。

```mermaid
stateDiagram-v2
    [*] --> idle
    idle --> idle: 接纳取消先赢，未派发则撤销，已写入则转暂存
    idle --> running: 接纳成功且未冻结的 Prompt / 空闲 Steer 或 Continue
    running --> running: 工具批次完成进入下一 Turn / 边界注入 Steer
    running --> waiting: 无待消费输入或结果，仍等本 Run 同路径有限作业
    waiting --> running: 有限作业结果记账待模型消费
    waiting --> running: 用户 Steer（C 立即重启 L，新 Turn 认领交付；§6.4 唤醒规则③）
    running --> stopping: Abort
    waiting --> stopping: Abort
    running --> idle: Run 终结发布 RunResult
    stopping --> idle: 收口前台流与工具并发布 RunResult
```

- **自然终结**：模型返回非工具调用结束原因、无接纳交接、待消费输入或待模型消费的作业 note、无待执行工具、无正在让出等待的后台作业，协调者检查并关闭 `RunID`（发一次 `RunResult` 终态事件）。循环内部让出（如 Turn 之间取 Steer）**不产生公开 Run 终态**。
- **等待与唤醒**：若模型让出但本 Run 仍有同路径且允许唤醒的有限后台 Shell 作业，Run 进入 `waiting` 而非结束；任一被等待作业可见结果记账后转回 `running` 续跑；模型尚未让出（Run 仍 `running`）时完成的作业结果在下一安全边界进入下一 Turn；`waiting` 期间到达的用户 Steer 同样转回 `running`（§6.4 唤醒规则③）。结果记账不等于模型消费；必须通过 §4.1 消费检查后才能自然结束，服务不参与等待。
- **静稳 `settled`**：满足「无活动 Run、无处于交接中的输入、Steer 队列与暂存投递无待消费项、无待发布终态回调、无在途手动压缩」时在相关 `RunResult` 发布之后发布一次 `settled` 事件（携带最后处理的输入 ID 与观察游标）。`WaitForSettled` 等待该条件。纯后台只读查询、订阅者消费慢、不构成执行或交接屏障的普通日志 `Sync`不阻塞 `settled`（未落盘标记由 `Snapshot.Written / Synced` 单独呈现）。
- **销毁不伪造成功**：`Close` 中断活动 Run 时按 `stopped`（原因 `session_closed`）记录或明确以关闭原因唤醒 `WaitRun`/`WaitForSettled` 等待者；不合成 `completed`。
- **Run 总预算（G68）**：默认每 Run 至多 64 Turn、128 次 `Generate`（包括重试、Run 内摘要和离线调用）、输入输出合计 100 万 token 每窗口。C 跨 Loop 保存账本，每次派发前以输入估算和输出上限预占，未知用量保留保守估算，已知按尝试去重结算；窗口用尽且本窗口已有模型成功回复等进展时，自动开启新的预算窗口继续同一 Run（最多 16 个自动窗口，无需手动点击「继续请求」），下一次请求仍超出新窗口、窗口无进展或自动窗口耗尽时拒绝下一步并 `failed(run_budget)`。连续 3 批相同且失败、被拒或无进展的工具调用（按工具、规范参数和有效结果比对，不计随机调用 ID）则 `failed(no_progress)`，有进展或批次变化重计，自动续跑不重置该计数。等待不耗预算，唤醒不重置；不得自动开新 Run 绕过限制，仅有的显式 `Continue` 作为自动窗口耗尽后的手动续接入口。

### 3.3 输入模型：Prompt、Steer 与停止取回

输入先经斜杠命令解析：命中已注册 `extension.Command` 时，由协调者路由到 worker goroutine 执行 `Command.Run`（C 只路由与登记，不执行扩展代码；命令拿到受限上下文，不得绕过审批直接调内部工具执行器），完成后以 `Handled` 回执返回并产生输入结果事件，**不启动模型请求**。命令在空闲与运行中都可提交，运行中同样按本地命令处理、不进入 Steer 队列；同一 `PromptID` 在命令执行期间重复提交返回原回执，不重复执行副作用。

**命令后续输入（G82）**：命令派发时冻结实例、来源 Run（含空闲代次）、路径与停止栅栏。`CommandResult.NextPrompt` 非空时分配新 `PromptID`，由 `Receipt.FollowUp` 关联，只作模型文本，绝不重新解析斜杠命令。交接与提交时复核来源：原空闲期仍有效才用 `Prompt`，原 Run 仍活动且匹配才用定向 `Steer`；换 Run、切叶或停止后迟到的文本只持久转暂存，不注入后继、不唤醒。关闭开始后禁止新启动，收口期间对已收到的有效载荷只做安全交接，保存失败明确报错，关闭后迟到回调不得再写。命令本身与 `Continue` 不消费模型文本、草稿或暂存来源；`NextPrompt` 是独立模型输入，受下述接纳门槛约束。

**接纳（G58、G70）**：模型输入（含首条 Prompt、空闲或运行中 Steer）按编码后字节数预检，单条 ≤256 KiB，全部待处理合计 ≤4 MiB（含已认领、在途预占，附件计引用）；超限提前拒绝，不启动 Run、不清来源。每次新提交分配跨重开唯一 `InputID`。同一次 `Meta` CAS 把 `InputID / PromptID / 文本 / 附件 / 顺序` 写入 `Meta.Pending`，同时按版本清草稿、按稳定 InputID 移除并核对暂存来源；来源失效或持久化失败不接纳。确认前保留接纳占位，不让 Run 提前结束或树操作越过；确认且接纳胜出后才返回 `Accepted/Queued` 并允许认领。

**接纳期停止（G77）**：C 在 `Snapshot.Admitting` 公示占位，宿主不必等待 RunID 即可 `Control.CancelAdmission(ctx,promptID)`。与接纳发布共享仲裁点：未派发 CAS 就取消，不清来源、不写入；已派发则冻结交接，等真实结果，写成后以一次 Meta CAS 将对应 Pending 原样转暂存，不启动 Run、不签票或派发。写确定失败保留来源，结果不明先核盘，转存失败保留 Pending 与 `SaveErr`，不得假报成功。接纳先赢则返回 `ErrConflict`，查回执后定向 `Abort` 或对未认领项 `CancelInput`，不误停后继。`Close` 与 CLI Ctrl+C 走同一裁决，不以取消等待 ctx 代替停止。

| 输入/动作 | 空闲时 | 运行中 | 生效边界与限制 |
|---|---|---|---|
| `Submit(Route=Prompt)` | 启动新 Run（`Accepted`） | 拒绝（`Rejected`，原因 `run_active_use_steer`）；UI 在运行中提交按钮固定使用 `Steer` | 保证活动 Run 期间只有一条用户输入队列，杜绝多通道优先级歧义；命令的 `NextPrompt` 仅在来源 Run 仍有效时用定向 `Steer`，不套用本行 |
| `Submit(Continue=true)` | 不追加用户消息，直接以当前历史启动新 Run（`Accepted`）；历史为空时拒绝（`empty_history`） | 拒绝（`Rejected`，原因 `run_active`） | 「继续请求」与失败后续跑的唯一入口：只写一条不进模型的 `note` 记录续跑原因；历史若含未配对 `Call`（只可能来自崩溃修复）先按 §4.4 补齐再发；不重做已落盘工具 |
| `Submit(Route=Steer)` | 等同 `Prompt` 启动新 Run（`Accepted`） | 进入 Steer 待投递队列（`Queued`，关联当前 `RunID`；指向过期 Run 拒绝且不回退为新任务） | 在**安全边界**认领：①当前模型流自然结束或当前工具批次完成之后、下一次模型请求发送之前；②若模型本要让出，Steer 直接促成下一 Turn；③Run 处于 `waiting` 时到达的 Steer 立即唤醒：C 重启 L 并在新 Turn 认领交付，不等后台作业（§6.4 唤醒规则③）。Steer 注入成为正式用户消息进入历史，每个输入组只交付一次 |
| `Abort(Interrupt)` | 空闲或目标 Run 已结束：返回空 `StopResult`，不改队列与暂存 | 取消当前流读取、退避与待审批请求；已在运行的前台工具按取消语义收口（能取消则取消，不可中断系统调用等其自然返回或转后台，结果如实记录） | 未提交模型输入 **转入会话暂存（staged）**并持久化到 `MetaStore`，不自动投递、不填入输入框草稿；`StopResult.Restored` 为空 |
| `Abort(Withdraw)`（停止并取回） | 空闲或目标 Run 已结束：返回空 `Restored`；撤回暂存项改用 `Inbox.RemoveStaged` / `Inbox.CancelInput` | 同 `Interrupt` 清理流程 | 未提交模型输入（含已认领组）按原序持久化为待取回批次；确认后返回 `StopResult.RestoreID` 与 `Restored`，不消费原有暂存、不直接覆盖草稿 |

**认领三时点与唯一持有者**：

1. **排队持有**：`Submit` 接纳后归协调者所有，按序编号并返回 `Receipt`。
2. **认领准备**：主 Loop 在安全边界预分配 `requestID` 并向协调者申请输入；协调者给出一组待提交输入 并签发 `claimID`，状态记为「已认领未提交」。此刻**不写入历史**。
3. **确认或释放**：
   - 请求准备完成、发送前复核通过时，C 在同一串行点核对停止意图和 `claimID`，为各输入追加带 `payload.inputId` 的用户消息、更新叶并提交认领，发 `OutcomeCommitted`。对应日志前缀 `Sync` 成功后发 `OutcomeDurable`，才可经 Meta CAS 从持久 Pending 移除；清理失败保留可核对的副本与 `SaveErr`，不重复入史。
   - 仅包含相应输入的常规主 `Generate` 成功完成后发 `OutcomeDelivered`；准备、发包、失败尝试、截断和摘要都不算，不声称远端已读。提交后取消不回滚，未达到下一阶段就保留真实进度；接纳的持久托管不是历史提交，历史同步也不是模型交付（G75）。
   - 构建期间配置/叶代次失效需重建快照时，**沿用同一 `claimID`** 重新准备，不重新出队、不重复生成用户消息条目（首次确认前历史里还没有它）。
   - 若请求前被取消、Hook 否决且不重试、或 `Abort(Withdraw)` 到达：尚未写入历史的认领组以一次 Meta CAS 从 Pending 转出，`Interrupt` 归入暂存，`Withdraw` 归入持久待取回批次，`LookupInput` 返回 `OutcomeWithdrawn`。已写入历史的组不再退回。

**幂等与 ID 规则**：`PromptID` 在会话实例内幂等；同 ID 同路由同文本返回原回执，同 ID 不同内容返回 `Conflict`（命令执行期间重复提交同 ID 返回原回执，不重复执行）。界面或用户对暂存项点「重新提交」时**必须生成新的 `PromptID`**（不复用已终结为 `Withdrawn` 的旧 ID），可附原 ID 供界面追溯但不参与幂等键；编辑、移除与重投暂存项用跨实例唯一的`StagedInput.InputID` 定位，重投传 `Input.OriginInputID`；`StagedInput.OriginPromptID` 只作溯源，不能用可跨实例重复的 PromptID。`Inbox.CancelInput` / `RemoveStaged` 只接受未认领或暂存项，已认领未提交项返回 `Busy`。

**草稿与待取回（G41）**：提交可带 `Input.DraftRevision *uint64`；仅模型输入接纳且匹配时清除对应版本，未带、拒绝或已有新修订时不清。`Meta.Restores` 与 `Snapshot.Restores` 为 `[]message.RestoreBatch`（`ID string`、`Items []StagedInput`，保留原 ID、文本、附件与顺序）。`Withdraw` 的持久交接失败不得清掉唯一副本或报告成功；展示 `SaveErr`，保留待保存项。调用方超时不撤销写入，重连或重开按批次 ID 找回已保存项，不再发一次 Abort 取数据。

`Inbox.ResolveRestore(ctx,id, RestoreResolution{ToStaged bool, Draft message.DraftState})` 用一次元数据 CAS 同时删除批次并按原序转暂存，或写入调用方经用户确认合并的草稿（`Draft.Revision` 作预期版本）。批次不存在不能重复消费；版本冲突或写失败不消耗批次；应答丢失先重读快照核对，不重复拼接。未领取项不阻塞静稳、不自动投递。

**CLI（G74）**：`gax chat --resume <id>` 按保存绑定恢复，不自动重放；`--approval-mode <yolo|write|always-ask>` 与 `--yolo` 是本次打开的显式审批覆盖（高于已存选择与分层默认），无工作区启用或目标确认参数。交互控制 `/approve <id>`、`/deny <id>`、`/restore <id> staged|merge`、`/jobs`、`/cancel <job-id>`、`/resolve-job <id> <说明>`、`/flush`、`/cancel-compact <id>` 直达对应窄接口，不作提示词发送。合并须展示并确认新草稿，版本冲突保留批次。`print` / `chat` 可用 `--summary-model <provider/id>` 显式选择独立摘要模型（与主模型不同时摘要请求走该目标，无需单独确认）；`gax models probe <provider/model>` 只读探测模型能力并以 JSON 输出，不写 `models.yml`；`--output-format json` 仅 `print` 支持，`chat` 传入非默认值按输入错误退出。退出码：0 成功、1 任务失败、2 配置或输入错误、130 已停止。

### 3.4 一条完整执行路径

```mermaid
sequenceDiagram
    participant H as CLI / GUI
    participant C as 会话协调者 (coding)
    participant L as 主 Loop (agent)
    participant P as Provider (model)
    participant T as 工具批次 (tools)

    H->>C: Submit(Prompt, p1)
    C->>C: 发布 Admitting p1，Pending 与来源同一 CAS
    break 取消先赢或交接失败
        C-->>H: 保留来源或转暂存；结果不明核盘，不启动 r1
    end
    C-->>H: Receipt{Accepted, Run=r1}
    C->>L: 启动 r1（携带待提交输入引用）
    L->>C: PrepareClaim(instance,r1,loopGen,requestID)
    C-->>L: claim(p1) + 路径、可见尾、待消费 note 与目标快照
    L->>C: 发送前复核并申请提交认领
    C-->>H: p1 Committed → Sync 后 Durable
    C-->>L: 核对停止、已确认绑定与最终图文作用域，许可派发
    L->>P: Generate(History, Tools, Attachments, Thinking, MaxOutput, MaxAttempts=1)
    P-->>L: Delta 增量 → Final(含工具调用 c1, c2)
    L->>C: 追加助手消息条目（推进叶）
    C-->>H: p1 Delivered
    C-->>H: Event(tool) 建槽 c1, c2
    C-->>L: 写或执行须等待声明 Synced；失败禁止副作用
    H->>C: Submit(Steer, s1)
    C-->>H: Pending CAS 成功后 Receipt{Queued}
    par 工具按依赖与并发执行
        L->>T: 复核硬拒绝与资源门，bash 另等启动记录同步后放行
        T-->>C: 各槽完成即提交证据，C 追加并发工具事件
    end
    C-->>L: 全批结果 Synced 后准许继续，否则失败收口
    L->>C: BoundaryYield / 申请边界输入（合并 s1 认领）
    C-->>L: claim(s1)
    L->>L: 上下文投影加入 c1, c2 结果（按 ordinal）+ s1 用户消息
    L->>C: 申请提交 s1，C 与停止意图串行裁决
    C-->>H: s1 Committed → Sync 后 Durable
    L->>P: 下一 Turn Generate
    P-->>L: Final(无工具调用)
    L-->>C: 成功主请求所含输入与 note 身份
    C-->>H: s1 Delivered
    L-->>C: Loop 让出原因
    C->>C: 停止优先，清扫认领，核对输入、有限作业与待消费 note
    C-->>H: Run 终态事件（RunResult=completed）→ settled
```

### 3.5 会话协调者与主 Loop 的汇合规则

两个执行者通过消息和端口交接，**不允许互相持有对方锁或同步调用对方内部方法**：

1. 协调者（goroutine C）独占会话运行状态、Steer 队列与认领票据、暂存表、历史内存树索引、`Revision` 与事件 `Seq`（以及 `pendingNav` 与在途元数据任务序号）。C 的每个信箱处理步骤只做纯内存操作与非阻塞投递（日志写队列满时按 §6.2 规则暂停派发新的副作用工作；`state.json` 元数据写 `SaveMeta` 同样经存储执行器单飞异步执行、回执经优先控制槽回 C，C 本身绝不阻塞等待磁盘或 `SaveMeta` 回执）。
2. 主 Loop（goroutine L）通过请求消息向 C 申请输入认领、提交历史条目和报告让出；L 的每个请求携带容量为 1 的缓冲 reply channel，并同时 `select` 自己的 `ctx.Done()`。C 回复只写该容量 1 channel（永不阻塞）。L 入队前分配 `requestID`，认领绑定 `(instance, RunID, loopGen, requestID)`。即使没读到回复、未知 `claimID` 也能按请求取消：取消先到则 C 留墓碑拦截迟到申请，后到则释放该请求已有的未提交认领；重复释放无效。C 在 Loop 退出、停止或代次失效时兜底清扫，待旧请求不可再生效才回收墓碑，不靠 L 必能发送释放消息。
3. C 永不执行用户扩展 Hook、模型请求、工具函数或磁盘 I/O。`BeforeRequest`、`AfterTool`、`OnEvent`（异步派发除外）以及请求快照构建都在 L 或工作 goroutine 上执行。
4. `Abort` 只对匹配的原子活动句柄生效：不可变 `(instance, RunID, loopGen, cancel)`，`cancel` 属于 Run，`waiting` 仍保留。先 CAS 冻结首个停止策略，再调用对应 cancel；竞争者不得换策略或取消后继，换代须重核身份。C 用同一原子仲裁点串行化提交与停止：停止先赢则禁止提交/派发，提交先赢则已提交输入不退。退出、终态、换代和唤醒前必须先处理已冻结意图，不依赖信箱到达顺序。`CancelAdmission`、`Abort`、`Respond`、`metaSaved` 走保留控制槽。
5. **Loop 生命周期**：L 在一次 Run 内常驻；Run 终结、或让出进入 `waiting` 时 L 退出并向 C 报告 `LoopExit{reason, turn}`。唤醒续跑或新 Run 由 C 重新启动 L goroutine，并把 `RunID`、Turn 起点与已确认消息引用作为启动参数传入；L 不跨 Run 保留内存态，同 Run 跨 Loop 的预算、Turn 计数、被等待的有限作业与待消费 note 集合由 C 持有。

**C 内部分工与回执校验（均由 C 单写，不另起状态机 goroutine）**：每次处理遵循「校验身份和前置 → 内存状态迁移 → 登记有身份的意图 → 非阻塞派发 → 按作用域核验回执」。容量不足保留有界意图或在接纳前拒绝，不以入队代替成功；迟到回执只结清原有资源或证据，不改后继状态。

| 状态组件 | 关联身份 | 失效处理 |
|---|---|---|
| Run 与请求 | 实例、RunID、loopGen、Turn、Attempt | 迟到增量不改正文，已知用量按尝试去重 |
| 输入与审批 | requestID、claimID 或一次性审批身份（§6.2） | 清扫未提交项，不重复消费 |
| 树、保存与选叶 | pathEpoch、Revision、Generation、元数据任务序号 | 拒绝旧路径提交；已派发写仍核对实际结果 |
| 作业与观察 | JobID + 启动 nonce、completionSeq、OriginRun；实例 + Seq | 作业按 §4.1 归属；观察缺口重新同步 |

**长会话（G72）**：常驻紧凑树索引而非全部正文；正文按位置惰性读取，每会话 LRU 上限 32 MiB，超大项分段读取不强留。认领与取消墓碑过安全期即回收；回执热缓存有界，冷项保留精确去重索引和可回查结果，淘汰不能使相同 `PromptID` 重做副作用、误判冲突或无法区分不同内容。

## 4. 会话树、存储与恢复

### 4.1 会话树语义

`internal/history` 维护 `header`、按物理顺序的 `entries` 紧凑索引、`byID` 索引、子节点列表和当前 `leafID`。普通追加条目携带 `{type:"entry", id, parentId, advance, kind, ts, payload}`（字段名与 `go-kernel.md` §7.2 线格式一致，`kind` ∈ `message / compaction / meta_change / note / exec_start / job`，其中 `meta_change` 固定为 `advance=false` 旁路展示记录——不推进叶、不进叶回溯链、不进模型投影、不作模型/审批状态恢复来源；下文叙述中的 `parentID` 即线格式 `parentId`）：`advance=true` 推进当前叶；旁路记录（如迟到用量统计、旧分支后台结果备注）用 `advance=false` 追加在文件末尾，其 `parentId` 默认指向**当时的叶**（作业生命周期与旁路结果固定指向 `OriginLeaf`，核实说明与迟到证据指向原结果），永不进入叶回溯链，也**不改变当前叶**。所有 `advance=true` 条目（含 `toolResult`）的 `parentID` 一律接**当前叶**，不接上一物理条目；物理顺序只反映真实完成与写入顺序，拓扑只由 `parentID` 决定，绝不按时间戳排序。

| 操作 | 切点规则（`Cut{View: ViewID, Entry}`，与当前完整视图不匹配报 `Stale`） | 返回与效果 |
|---|---|---|
| `Navigate(ctx, cut, session.DraftDecision{ExpectedRevision, Action})` | 用户消息取父叶（首条取空根），原消息文本与附件为候选草稿；其他合法目标取自身，候选为空 | **不新建会话**。C 登记 `pendingNav`，将选叶和草稿决策作为同一 `SaveMeta` CAS；确认后才提交内存叶和草稿、递增 `pathEpoch`、更新 `Snapshot.Leaf` 并发观察事件（新 `Seq`），返回候选与错误。失败不改叶或草稿。纯切叶不追加日志，`Revision` 与 `Written / Synced` 不变；不改模型、Thinking 或审批模式，不请求摘要，保留旧分支 |
| `Branch(ctx, Cut)` | `Cut.Entry` **必须是用户消息**（非用户消息报参数错误），否则同 Navigate 规则定位到该用户消息之前 | **新建独立 `Session`**：新 `SessionID`、新文件，复制根到切点的祖先链与必要元数据，并复制源会话当前已生效的模型、Thinking 与审批模式到新会话 `Meta`（不复制执行句柄、未投递队列或挂起审批请求），返回 `(新 Session, 草稿, nil)`。源会话与源句柄保持不变 |
| `Fork(ctx, *Cut)` | `nil` 复制**整棵树**（含所有兄弟分支、标签、选叶状态）；非空复制根至 `Cut.Entry` 的当前分支路径（包含目标条目），切点处必须工具组闭合（未闭合报 `ErrConflict` 并指出未闭合调用） | 新 `SessionID`、新句柄；复制的条目保留原 `EntryID`（`EntryID` 只在会话内唯一）以便追溯，`history.jsonl` 记录来源会话 ID。新会话同时复制源会话当前已生效的模型、Thinking 与审批模式到其 `Meta`；返回的新会话归调用者管理，源句柄不变 |

**草稿决策（G81）**：先核对当前 `Draft.Revision` 与 `ExpectedRevision`。`preserve` 保留现有草稿及其修订，仅返回候选；`stage` 先将现有非空草稿（含附件）以独立 InputID 转暂存，再放入候选；`replace` 由用户明示以候选覆盖。非空草稿冲突未选择、修订变化或暂存无法保存时拒绝整次操作；不能只切叶或由 UI 事后另写草稿。

`Cut.Block`（块级截断）在精简核心移除：`Snapshot.Leaf`、`state.json` 与切点均以完整 `EntryID` 表示，保证选叶可无损恢复。界面若要在长助手回答中途开分支，用户选择该回答之前的用户消息或整条助手消息。

**统一合法切点（G38）**：先按操作解析实际目标（`Navigate` 用户消息及 `Branch` 取父，定点 `Fork` 含目标，整树副本沿用已选叶），再沿目标父链验证。旁路条目不可选；除空根外须是推进条目，所有声明批次均已一一配对。助手声明、部分结果，以及位于推进父链上打断批次路径的可见 note，一律 `ErrConflict`，不补结果、不改叶、不建副本；仅以 `advance=false` 挂在当时叶、不在父链上的旁路 note 在最终结果闭合全部 Call 后不阻止选最终结果。`HistoryItem` 提供 `Advance / Batch / Ordinal` 与按同一规则计算的 `CanNavigate / CanBranch / CanFork`；提交时仍复核实际修订与状态。

**历史分页（G54、G89）**：首页冻结 `Page.View`（实例、路径代次、日志代次、选叶与前缀修订，见 §8.1），续页令牌同时绑定末条 EntryID。按该前缀物理顺序读取，子节点数、叶路径与可切点标识同样基于该视图；后续追加不插队、不造成重漏，刷新首页才见新条目。换实例、切叶或 Replace 令旧页失效，拒绝混拼并从首页重取。`Observer.HistoryEntry(ctx,view,id)` 只回读该视图前缀内的指定条目，与分页共用权限和展示过滤；`HistoryItem.InputID`、`At` 提供输入身份与记录时间，不靠文本猜测。正文缓存未命中由 `Reader.ReadRange(ctx,position,n)` 按绑定代次与字节范围读取，拒绝跨代拼接。

**活动状态保护**：会话有活动 Run（含 `running / waiting`）、处于 `stopping`、有接纳交接、手动压缩或存在「已认领未提交」输入时，`Navigate`、`Branch` 与 `Fork` 一律返回 `Busy`（调用方先 `Abort` 并等 `WaitForSettled` 再操作），避免复制半截工具批次；`Branch` / `Fork` 在 C 的串行点取一致性只读快照复制，`Cut.View` 同时校验实例、路径代次、日志代次、选叶与逻辑修订，纯切叶后旧切点也失效。界面切换标签页只切换观察对象，绝不触发 `Navigate` 或 `Abort`。副本不继承工程和外发授权、活动作业所有权或待处理输入；随被复制的未知结果一并复制其核实说明和迟到证据，不携带未复制目标的孤立说明。

**`pendingNav` 在途并发与超时规则（G32）**：`Navigate` 要求 `State==idle` 且调用方等待回执（`ctx` 只控制调用方自身等待，不阻塞 C）。自 `pendingNav` 登记到 `SaveMeta` 回执回 C 期间：①再次 `Navigate`、`Branch`、`Fork`、`Inbox.SaveDraft` 返回 `Busy`（界面禁用重复树操作入口，`SaveDraft` 遇 `Busy` 保留本地草稿防抖重试）；②启动新 Run 的 `Submit`（`Prompt`、空闲 `Steer`、`Continue=true`）以回执 `Rejected`、`Reason="nav_in_progress"` 拒绝；③`Abort`、`Respond`、查询、`Observer` 及 `Inbox.CancelInput` / `RemoveStaged` 正常处理（后两者的 `state.json` 写排在单飞队列后续位置串行执行）。④存储执行器对同一 `SessionID` 的 `SaveMeta` 单飞串行执行，完成回执 `metaSaved` 走 C 优先控制槽；调用方 `ctx` 超时离开后，已派发的 `SaveMeta` 仍由存储执行器以有界超时执行到底，C 收到回执仍在串行点提交或回滚内存叶并向容量 1 的 `reply` 非阻塞写结果（无人读也不阻塞），保证内存选叶与已落盘 `state.json` 一致。⑤`Close` 清理时把关闭终态 `state.json` 排在单飞元数据队列末尾写入，确保不会被迟到的在途 `SaveMeta` 覆盖。

**元数据提交（G42）**：队列只存 FIFO 字段意图、依赖和预期业务版本，禁止入队时复制整份旧 Meta。派发时以最近确认的 Meta 重验前置、合并本次字段并使用其 `MetaCASRevision`；选叶还要等捕获前缀同步。一次仅一个在途写，成功才提交内存与发布事件。失败不带入后续写，依赖失败项的意图明确失败，独立意图重新基于确认值合并。rename 后超时等结果不明时暂停队列，重读核对修订与目标值，无法确认则保留错误并禁止覆盖，绝不盲重试或假回滚。

**后台结果归属与条目类型（G45）**：作业启动即固定 `OriginRun`（RunID）与 `OriginLeaf`。生命周期记录按 §6.4 单独同步，后台完成结果按 `JobID + completionSeq` 去重后仅写 `kind=note, source=job_result`（`jobId, completionSeq, exitCode, status, text, artifacts`），不重复为已结槽写 `toolResult`。①只有有限作业的来源 Run 仍活动、无冻结停止意图、当前叶等于或后继于来源叶时，才接当前叶写 `advance=true, modelVisible=true`，编码为 `user` 角色的 `[后台作业 <JobID> 完成 · 退出码 N] …`；`running` 在下一边界准备交付，`waiting` 唤醒一次。②服务、已停止、正在停止、空闲、另一 Run（哪怕同一分支）或不同路径，只在来源叶挂不可见于模型的 `advance=false` 旁路并通知，不唤醒、不注入后续请求。

**消费屏障（G59）**：作业完成、结果已记录、模型已消费分开记账。C 在追加可见 note 的同一迁移中把其 `EntryID` 记入本 Run 待消费集合，不因作业移出运行表而删除。派发前比较快照可见尾和待消费集合，变化则重建，未消费项不许被摘要覆盖。仅在常规主 `Generate` 成功后扣除该次实际包含的 ID；摘要、失败、重试动作均不消费，在途新增项留待下一 Turn。自然结束前再检查，有待消费项就继续，停止优先且不因残留集合复活 Run。

### 4.2 存储布局与三个存储端口

默认文件布局在 `~/.gax/sessions/<session-id>/`（扁平目录，`SessionID` 全局唯一；不把用户路径拼成目录，导入或指定的 `SessionID` 校验字符集防路径穿越；工作区信息记在 `state.json` 的 `cwd` 字段，因此项目目录改名或移动不会让会话失联）：

- `history.jsonl`：版本化 JSONL 树日志，UTF-8，每行一个完整 JSON 对象并以 LF 结尾。
- `state.json`：会话选叶状态（`position`＝捕获的整个已同步前缀尾部的日志 `Position{Generation, Offset}`、`leafID`＝内核 `Meta.Leaf` 的落盘字段名）、`metaRevision`（＝内核 `Meta.MetaCASRevision`，元数据记录自身的 CAS 修订号，区别于逻辑条目 `Revision`）、归档标记、草稿与暂存列表修订、持久输入 `pending`、待取回批次 `restores`、工作区身份与保存偏好、已确认主请求及摘要目标、会话持久化选择（`modelProvider`/`modelId`＝内核 `Meta.ModelProvider/ModelID`、`thinkingLevel`/`thinkingBudgetTokens`＝`ThinkingLevel/ThinkingBudgetTokens`、`approvalMode`＝`Meta.ApprovalMode`），以及侧栏与归档页所需的 `cwd`、`title`、`entryCount`、`createdAt`。原子写入（临时文件 + fsync + rename + 目录 fsync）；选叶/草稿/暂存与模型/审批变更共用单飞 `SaveMeta` 队列按 `MetaCASRevision` CAS 写入。
- `history.lease`：固定命名的独立租约锁文件（实现常量统一为 `history.lease`，不使用 `.lease` 别名），仅承载本机 OS 文件锁、不写入会话内容；文件本身不随 `history.jsonl` 的 `Replace` rename 而改变 inode。
- `blobs/<sha256>`：不可变大对象（图片、大段工具溢出输出等），先写私有临时文件、校验长度与 SHA-256，依次文件 fsync → 原子发布 → 目录 fsync；全部成功才算 `BlobStore.Put` 成功（G78）。Blob 按会话目录隔离，`Branch` / `Fork` 复制新会话时一并复制（或硬链）本会话引用的对象，新会话目录自包含。
- `index/`（可选、纯派生）：会话列表最近排序缓存。可由 `MetaStore` 的 ready 摘要重建；**精简核心不引入 SQLite 作为会话打开、选叶或归档的前置**。

三个公开存储端口（均在 `sdk/journal`）分工独立：

| 端口 | 职责 | 约束 |
|---|---|---|
| `Store` | `Create / Open(只读) / Acquire(独占写)` 返回 `Reader / Writer`；`ReadRange`、`Append(pos, bytes)`、`Replace(pos, r)`、`Sync(pos)`、`Delete`（清理本端日志） | 全部方法以 `SessionID` 寻址（扁平布局下无需工作区维度）；单会话单写者：租约绑定稳定锁对象（本机文件锁加在固定 `history.lease` 文件而非会被 rename 的 `history.jsonl` inode 上），每次写入比对预期 `(Generation, Offset)`；`Replace` 必须生成新 `Generation`；`Append` 返回已发布位置不隐含 `fsync`，`Sync` 才推进持久化水位 |
| `MetaStore` | 读写 `state.json` 对应的选叶、归档、Pending、草稿、暂存项、待取回批次与 `cwd / title / entryCount / createdAt`（按 `MetaCASRevision` 与各自修订号条件更新）；维护独立生命周期清单；`ListMeta` 按工作区与归档状态仅返回可见的轻量 `[]journal.Summary`，完整 Meta 按 ID 读取；`DeleteMeta` 不删清单 | 叶选择与草稿只在对应日志位置已 `Sync` 后发布；`position.Generation` 必须匹配当前日志代次，否则拒绝保存陈旧选叶；元数据损坏时报具体不可用项，不用最后一条物理消息猜测用户意图；`SaveMeta` 由存储执行器按会话单飞串行执行并携带 `expectedMetaCASRevision` CAS，完成回执交 C 优先控制槽，C 不阻塞等盘 |
| `BlobStore` | `Put(ctx, sessionID, mediaType, r)`（发布不可变对象返回 `message.Blob`）、`OpenBlob(ctx, sessionID, b)`（按会话目录隔离读取，可见性由上层校验） | 日志追加、草稿或 Pending 等 Meta CAS、克隆发布都须等待对象持久化；复用、硬链或复制同样核验目标内容与目录持久性，失败不发布引用；对象不跨会话共享，删除会话即删除其 `blobs/`，独立存储也须支持按会话清理与离线回收 |

`sdk.Options` 显式接收这三个端口（见 `go-kernel.md` §1.1）：使用默认磁盘存储时三者指向同一 `DataDir`；显式注入自定义 `Store` 而未同时注入 `MetaStore` / `BlobStore` 时，`Open` 返回 `Unsupported`，**绝不靠类型断言猜测内存实现或偷偷写用户默认目录**。普通模式的内存测试通过 `journal.NewMemory()` 显式取得同源三接口；`OfflineDemo` 自行装配，禁止显式存储（§7.1）。

**跨端发布与删除（G66、G67、G87）**：三个存储可独立部署，唯一可见性依据是 `MetaStore` 中独立于会话 Meta 的持久生命周期清单 `Manifest`。按会话在稳定位置设跨进程保护；统一顺序为生命周期保护（涉及多个 ID 按 ID 排序）→ 所需写租约 → 工作区占用守卫（如需）→ 短持目录引用锁；目录锁内不得反取会话锁。打开、读取、复制与导出持共享保护至操作或句柄结束，Blob 流独立持有至流关闭。目录 `List`、`Impact` 和普通打开只见 `ready`；恢复按 ID 读清单，不从残留文件猜状态。

1. 创建、Branch、Fork 排他预留新 ID 为 `creating`，在不可见状态写齐并同步对象、日志和 Meta，复核目录引用后在目录锁内 CAS 发布 `ready`。失败副本不返回句柄、不纳入影响统计；按原 ID 转清理流程，不发布半成品。
2. 删除须排他取得生命周期保护，在锁内复查归档、占用与未解决作业，目录锁内 CAS `ready → deleting` 后才可清除各端。依次幂等清除 Blob、Meta 与日志，全部成功才转 `deleted`；**永久保留墓碑，不能重开或复用 ID**。各状态迁移按预期状态 CAS，回执不明按 ID 核实，部分失败报告未清项，重试从已证实的阶段继续，不因某端缺失跳过其他端。

`PutAttachment` 等新发布而未挂接的对象在所属会话内固定，不因尚无日志引用被提前删除。关闭时释放临时固定，或显式调用 `Runtime.CollectBlobs(ctx,id)` 触发离线回收；只有取得排他保护、无活跃引用者时才从整树（含旁路、非当前分支、原始证据）和完整 Meta（含 Pending、草稿、暂存、待取回）标记可达对象，再扫未引用对象。不能证明引用集完整则不扫；关闭时仍忙则推迟，不强夺读流。

**水位与保存状态**：`Snapshot` 区分 `Seq`（观察事件序号，含纯切叶等不发日志条目的状态事件）、`Revision`（逻辑条目修订号）、`Verified`（重开时结构验证通过的非 Header 前缀条目数）与 `Written`、`Synced`（按逻辑修订号计算的已追加与已 fsync 水位，满足 `Synced ≤ Written ≤ Revision`）。逻辑 `Revision` 只对**进入日志写队列的条目**（含 `advance=false` 旁路条目）由 C 按序连续分配（含旁路是为了让 W 的确认区间无空洞，保证已确认水位能推进到与 `Revision` 齐平），不作为字段写进 JSONL；纯 `Navigate` 切叶不占逻辑 `Revision`，只递增 `pathEpoch` 与 `Seq`。字节偏移只存在于 `journal.Position` 内部账本，与逻辑修订号分表映射；`Meta.MetaCASRevision`（`state.json` 的 `metaRevision`）只保护元数据自身 CAS，与逻辑 `Revision` 无关。重开时以`Revision = Written = Verified`、`Synced = 0` 起步；结构完整不是本次同步证明。只读始终以 0 表示同步未知，不标成未保存；可写须在租约内先对验证前缀 `Sync` 成功，再按需修复并同步新增条目，完成前不发布可写句柄、不允许外部副作用，失败报错（G57）。写失败时保留内存尾部、发 `history` 保存失败事件并标「未保存」，禁止把未落盘状态显示为已保存或静默丢弃重写。`state.json` 的 `leafID` 是选叶的权威记录，`position` 只用于界定「发布选叶时已验证的前缀」与崩溃一致性，**不用于推导叶**。

**保存与导出（G90）**：`Session.Flush(ctx)` 在 C 串行点捕获日志前缀和此前已登记的 Meta 意图栅栏，等待相应 `Sync` 与元数据持久确认，成功返回 `session.SavePoint`。不关闭、不要求静稳、不无限追赶后续工作；失败或等待超时不冒报成功。`History.Export` 固定视图与对象保护，按 `ExportRequest.Mode` 区分三种用途：

- `share`（默认）：按展示白名单脱敏，不含私有 Opaque、原始证据、私有说明、凭据或授权；不是可恢复备份。
- `backup`：须显式选择并告知含私有历史与附件；只从可证明同步且一致的日志前缀、Meta 和可达对象制作，不能证明完整就失败。v5.0 起无独立授权实体可携带；副本不继承会话已存审批选择（回落分层默认）。
- `rescue`：保存失败时允许包含内存尾部，清单标明各水位、未同步范围、缺失对象或未确认元数据、不假装完整备份。任何导出成功都不等于源会话已保存，不清 `SaveErr`。

**会话模型与审批持久化恢复（G31）**：可写打开读取 `Meta` 后按固定优先级恢复会话选择——模型：`OpenOptions.Model`（非空，按首个 `/` 拆 `providerID/modelID`）> `Meta` 中非空的 `ModelProvider/ModelID` > `Catalog` 全局默认模型（仍为空则无默认，待用户选择）；审批模式：默认选择与强制下限分开——选择按 `OpenOptions.ApprovalMode`（非空显式指定；非法或低于下限时打开报 `ErrConflict`，不创建会话；新建时落盘为会话选择，恢复打开仅本次生效、不回写 `Meta`）> `Meta.ApprovalMode` 已存会话选择 > 分层配置默认 `approval_mode`（用户层与项目层取更严者，项目层只能收紧，均未配置为 `yolo`）解析，再与强制下限取严（下限取用户与项目显式 `approval_floor` 及上层下限中最严者，严格度 `yolo` < `write` < `always-ask`）；无已存选择的会话不落盘默认值，`Reload(ReloadConfig)` 时跟随新默认，已存选择比当前下限宽松或非法时取更严/合法值并回填；只读打开只校验合法性与展示。恢复出的模型若已停用、被移除、协议未注册或模型不在目录中，**不阻塞打开历史**，`Snapshot` 保留该选择供界面显示不可用，下一次启动模型请求前明确报错提示改选，绝不静默换到默认模型。`SetModel/SetThinking/SetApprovalMode` 在对应 `SaveMeta` 落盘成功回执提交后才生效（详见 §3.1 `Config` 行）。只读打开仅展示已存选择，不加载项目执行环境或写回 `state.json`。

### 4.3 工具结果：完成即落盘证据，模型按声明序投影

精简核心废除「连续前缀就绪才写入历史」对持久化的阻塞，改为把**证据持久化顺序**与**模型阅读顺序**彻底解耦：

1. **建槽**：模型正常完成（不含 `StopLength`）并返回一条含 `N` 个 `Call` 的助手消息时，先追加这条助手消息（分配 `batchID`），并为每个调用按声明位置建立 `ordinal = 0..N-1` 的槽记录。声明追加确认后才可开始；任何 `write / exec` 的副作用还须先确认 `Synced` 覆盖声明。
2. **执行与落盘**：每个槽终结（成功 `ok`、失败 `error`、拒绝 `denied`、取消 `canceled`、跳过 `skipped`、执行效果未知 `unknown`）时，**立即**向 `history.jsonl` 追加一条 `toolResult` 条目，携带 `{batchId, toolCallId, ordinal, status, content}`，模型可见图片另存 `payload.images`，`parentID` 接**当前叶**。
   - 同一批次的 `toolResult` 物理顺序＝真实完成顺序，**不保证相邻**：批次中途可能插入 `meta_change`、`note`、`exec_start` 或旁路记录，投影不得依赖物理相邻（见第 3 条）。
   - B 先完成即独立提交并安排同步，不等 A；崩溃后以实际可验证记录为准，不能把入队或 Append 当作 fsync。下一次 `Generate`（含摘要）前必须确认 `Synced` 覆盖全批结果。声明或结果写入/同步失败即阻止新副作用及继续出网，报 `SaveErr`，已开始项如实收口、不重放。
3. **模型投影重排**：构造模型上下文时，投影层**先剔除不进模型的条目**（`meta_change`、`exec_start`、`job`、`modelVisible` 缺省或为 false 的 `note`、`advance=false` 旁路；`note(modelVisible=true, source=job_result)` 作业结果按 §4.1 保留并编码为 `user` 文本），再把路径上每个助手消息的 `toolResult` **按 `batchId` 归组**、组内按 `ordinal` 升序排列，紧跟该助手消息之后。模型看到的永远是声明顺序，而磁盘记录的是真实完成顺序。
4. **未配对补齐（区分运行期收口与崩溃重开）**：已建槽批次运行期取消或跳过由调度器补齐**真实终态结果**（已确认未执行的 `canceled` / `skipped` 等）并落盘；重开修复时，当前叶路径上缺少**已持久化 `toolResult` 条目**的 `Call`（只可能来自崩溃、截断尾行或此前未落盘写入）按 §4.4 统一补写 `status=unknown`、`synthetic=true` 的合成结果，**不合成 `canceled` 或 `denied`**（副作用是否发生无法从崩溃现场证明，与 `DESIGN.md`「已取消只用于已确认的取消结果」一致）。已持久化的 `toolResult`——无论运行期真实结果还是上次修复写入的 `synthetic:true` 条目——一律保留并计入配对，第二次打开不重复补写。切点操作本身（`Fork` 定点要求闭合、`Navigate` 要求空闲）不触发写补；只读打开的未闭合展示用内存虚拟 `unknown`，不写回文件。投影绝不允许带悬空 `Call` 发送给模型。

**迟到证据（G86）**：每槽恰有一条不可变 `toolResult`。超时、失联或恢复封口后收到可核对来源的真实补充证据，只按原结果 EntryID 追加私有 `advance=false, source=late_evidence` 的 note，保留证据引用并去重；不覆盖终态、不再配对、不推进叶、不投影、不算用户核实。用户判断另走 §4.4 `RecordVerification`。

### 4.4 重开校验与中断修复

打开会话分**只读预览**（`Open` 只读句柄或 `ReadOnly`）与**可写打开**（`Acquire` 租约后执行）：

**只读一致性（G88）**：在共享保护下先读 Meta，再取固定日志快照，再读 Meta；比较前后 Meta 修订、位置的 Generation 与 Offset，并核对快照代次及前缀边界。只有证实并发变动才重取，最多 3 次尝试，仍冲突报 `ErrReadConflict`。稳定损坏、权限或 I/O 错误直接诊断，不当竞态吞掉。只读不加写租约、不 Sync、不修复、不迁移或清理。

1. 校验 `header` 的 `format="gax"` 与 `version`（高于当前支持版本拒绝写入，可读已知字段则只读展示）；逐行读取（支持长行分段缓冲，不用默认 64KB Scanner 限制）；建立 `ID → parentID/类型` 索引，拒绝或隔离重复 ID、断链、环。遇到物理截断尾行或损坏行：保留原始文件不动，只读展示到最后一条完整且可验证的条目，明确报告「首个损坏位置」，绝不就地截断或当空会话打开。
2. 检查引用对象：必需 `Blob` 缺失时在对应条目显示缺失错误，不伪造原文；最终请求依赖缺失的图片时拒绝派发，不以错误占位冒充图像。
3. **选叶恢复（G37）**：`Meta.Leaf` 是选择，`Position` 是捕获的整个前缀尾（含旁路与未选中的后续分支），不是所选叶对应行尾。纯切叶也须等该前缀 Sync 后才发布；`Leaf=""` 表示空根，只有前缀无条目时位置才是 Header 行尾。核对代次、完整行边界与前缀内叶身份，从该选择开始只回放水位之后合法的追加（旁路不推进，推进项必须接当时叶）。不把尾行当作叶；代次不符优先检查下述恢复锚，无法证明位置或父链时报告异常，不擅自推进或续跑。
4. **中断尾部修复（仅可写打开且确认取得独占写租约后执行一次）**：只检查当前叶路径上最后一个 `compaction` 覆盖点之后的尾部——对存在未配对 `Call` 的助手批次（按 `batchId` 归组，**排除已存在持久化 `toolResult` 条目（含 `synthetic:true`）的 `CallID`**），按声明 `ordinal` 顺序为缺失项追加 `toolResult`：**一律 `status=unknown`、`synthetic=true`**，文本统一为「会话中断，工具是否已执行及副作用未知，请先检查现场（副作用未知，勿盲目重做）」。运行期已持久化的真实结果（含已持久化的 `denied / canceled`）原样保留不覆盖；崩溃恢复不凭内存审批痕迹或 `exec_start` 旁路推断「未执行」（审批决策不持久化，`exec_start` 为 `advance=false` 旁路、不在叶回溯链上，仅作可选诊断记录）。精简核心**不额外伪造助手发言**，只补上述合成工具结果，**不需要额外的 `state.json` 中断标记字段**（`Meta` 无此字段，中断事实由 `synthetic` `unknown` 结果表达）。若需修复尾部，先将脏文件完整持久留证为 `history.corrupt-<ts>.jsonl`，成功后只在新 `Replace` 副本中去掉损坏尾行，不截断原件；中段损坏不得丢掉后段强修。
5. **跨文件崩溃窗口（G48）**：仅在需要替换时，以验证前缀与缺失结果构造新代次，Header 内嵌 `recoveryLeaf`（允许空根）与 `recoveryCount`（替换时非 Header 条目数）。租约下依次 `Replace` → `Sync` → `SaveMeta` 发布新位置与叶。前两步与元数据写之间崩溃，旧 Meta 代次不匹配时校验新 Header 锚与计数，以该前缀末尾为水位恢复叶，再回放合法后缀，保留原有草稿、选择和待取回项，仅补缺失的发布步骤。同代有效 Meta 优先；再次打开不重复替换、不重复合成、不改变干净日志字节或 Revision。
6. **输入对账（G58）**：检查已验证整树的用户消息 `payload.inputId`，不能按文本、PromptID、叶或时间猜测。可写打开完成日志同步后，在一次 Meta CAS 中清除已匹配的 Pending，将未匹配项按原序以原 InputID 转暂存一次；失败阻止可写发布，再开仍按同一身份对账。只读不迁移，损坏导致证据不全时不擅自消费。绝不自动执行重开输入。

7. **作业对账（G79）**：按 §6.4 校验启动与终结证据，缺少可证终态的本会话启动记录恢复为 `JobUnknown`；只读仅展示，绝不因工具槽已配对就推断进程已退出。

工具副作用不在日志事务内：日志只能证明「记录到的执行开始/结果」，**从不自动重放未完成的工具，也不因目标文件存在就推断写入成功**。`unknown` 状态在工具卡显示「执行结果待核实」，用户可在卡内记录核实说明；槽未知本身不锁住会话，不解除 §6.4 对进程归属不明的限制。`History.RecordVerification(ctx, session.Verification{ID, Target, Conclusion, Text})` 返回 `(message.EntryID, error)`；只对本会话 `status=unknown` 的 toolResult EntryID 接受 `applied / not_applied / partial`，按核实 ID 幂等，异内容冲突。只追加指向目标的私有 `advance=false` note，不改原始状态、选叶或模型请求；新判断用新 ID 追加，复制按 §4.1 随目标走（G65）。

## 5. 模型、上下文与恢复

### 5.1 Provider 流与认证端口

`model.Provider` 是进程内流端口（`Generate(ctx, Request, onDelta) (Final, error)`）：

**实际路由（G76）**：`Options.Providers` 是 `map[string]model.ProviderBinding`（借用）；`ProtocolFactory.New` 返回同类绑定（工厂产物由 SDK 持有）。`model.ProviderBinding{Provider, Targets []TargetDescriptor}` 按模型提供不可变 `model.TargetDescriptor`，共同描述实际服务商、协议、规范 endpoint、凭据来源、路由代次与可用模型集合。按模型解析，逐项核对目录与绑定，模型不在集合、身份或代次不符就拒绝，不能借同名覆盖偷换目的地。`TargetID` 由实际绑定与具体模型确定，只有内建 demo 可走离线豁免，禁止自定义路由覆盖 demo。连接测试、正式发送、摘要和每次重试一律取对应的已校验绑定，既不借另一实例的测试结论，也不在适配器内重新按名称找路由。此约束是可信实现的契约，不是对进程内代码的沙箱。

- 一次 `Generate` 只有一个终结结果（`Final` 或 `error`），返回后绝不再调用 `onDelta`；`onDelta` 单生产者按序调用，`onDelta` 返回错误必须立即取消读取并退出。传入 ctx 取消必须能解除阻塞的网络读写。
- `Request` 携带 `Model`、`Thinking`（`Level` + `BudgetTokens`，不靠 Provider 可变状态；不支持的档位映射到最近支持档并在 `Final.Notes` 说明）、`MaxOutput`（模型输出上限，同时参与窗口与 Run 预留）、`System`、`History`（已转换/过滤私有块）、`Tools`、`ToolChoice`、`Attachments`、`Attempt`、`Deadline` 和 `MaxAttempts`。每次传 `MaxAttempts=1`，仅限制本次调用最多一次出网，不准内置或第三方适配器重试、降级重发；真实次数在 `Final.Attempts / Error.Attempts` 如实报告。
- **附件能力（G51、G84）**：`model.Request.Attachments` 为每次 `Generate` 单独签发的 `model.AttachmentReader`，`Open(ctx, message.Blob) (io.ReadCloser, error)` 只允许最终投影仍可见的用户图片及工具 `message.Result.Images []message.Attachment` 中的本会话图片。`Images` 在 JSONL 为 `payload.images`，与 `Artifacts`、`RawBlob` 分离；后两者不自动授予读取权。模型或协议不能表达最终图片时在发送前返回 `unsupported`，不得悄悄转成文本或发出部分请求。拒绝猜测摘要、其他会话、已过滤历史和仅作 `rawBlob` 的证据；不给目录、路径或通用 BlobStore。调用方关闭流，请求结束或取消即撤权并关闭未归还流，重试重新签发。
- 内置适配器在构造时绑定 `AuthResolver` 与受限 HTTP Client（连接池按 Runtime 共享，认证头按请求解析）。`AuthResolver.Resolve(ctx,target model.TargetDescriptor)` 只按所持绑定解析凭据，默认只读 `<DataDir>/gax.db` 中按凭据标识加密存储的密钥（AES-256-GCM，主密钥 `<DataDir>/gax.db.key` 0600），**不读取环境变量、不使用系统 Keychain**，不能随另一次目录重载改用新凭据来源；`sdk/auth` 提供内置的 `AuthResolver` / `SQLiteStore` 实现（加密本地凭据库与 OAuth2 刷新；见 §7.3 与批次 §5.3/§5.5），自定义实现仍经 `Options.Auth` 注入，无需改 Loop。凭据原文不出现在 `Request`、事件、日志、错误或 `state.json` 中；公开 `model.Error` 仅携脱敏分类、说明及必要的尝试元数据，不暴露原始 cause、可解包错误链或响应正文，已知密钥串脱敏只作兜底。
- 流增量与最终 `Final.Assistant` 来自同一次调用，最终消息完整替换预览。推理签名、服务端续接字段等封装为 `message.Opaque`（绑定 `Scope.TargetID` 及 `Provider / Protocol / Model / Endpoint / Account`；`Account` 只允许 `env:<VAR>` 名或用户显式标签 `acct:<label>`，**禁止**任何由密钥派生的值含 hash 前缀），规则如下：
  - **本地 `history.jsonl`：必须持久化**（含 `scope` 与 base64 编码 `data`），使重开后精确匹配的同目标可续接；
  - **跨目标转发**：仅当 `Scope.TargetID`（含代次）和全部作用域字段匹配才可携带，缺失或不符一律剥离；同模型换址或重建也不例外；切模型时适配器重新编码完整消息与工具结果，必要语义无法表达时在发送前报 `unsupported`，不静默降级丢内容；
  - **诊断日志、指标、普通事件流与默认导出**：不输出 `Opaque` 原文（事件里流式预览只发文本/推理摘要或通用文本增量，私有签名只在历史记录器内部传递并持久化；默认分享不直接复制私有日志，私有备份见 §4.2）。

- **推理文本与展示边界（v4.11）**：推理文本不是 `Opaque`；reasoning Delta 仅作展示，不写入 `history.jsonl`，`MessageEvent.Final` 与 `HistoryPage` 剥离 `Opaque` 后不携带推理正文。桌面只在当前窗口按流式 Delta 保留已终结条目的思考行，重开或重载后不恢复；用户条目永不生成思考行；历史中仅持久化的命令输出、续跑说明等旁路 note 可重开恢复。
- 保留 Provider Prompt Cache 友好的稳定前缀（系统提示块顺序稳定、工具 Schema 顺序稳定、历史只追加不改写）；缓存命中与用量以服务端返回为准，本地不建复杂的跨会话缓存租约管理器。

**批次 3 首个内置协议（OpenAI Responses，v4.18）**：注册名为 `openai-responses` 的 `model.ProtocolFactory`（`providers.OpenAIResponsesFactory`），与 Anthropic / OpenAI 兼容 / Demo 同为内置协议并出现在 `Catalog.Protocols()`；端点尾 `/responses` 原样使用，尾 `/v1` 拼 `/responses`，其它去尾斜杠后拼 `/responses`；使用 Bearer 认证与 `AuthResolver`（同 §5.1）。请求以 `instructions` 拼接 `Request.System`，`input` 按顺序表达用户 `input_text` / `input_image`、助手 `output_text`、`function_call` 与 `function_call_output`（工具结果图片沿用 §5.1 附件能力，以受限用户图片上下文附加，`Artifacts` / `RawBlob` 不外发）；工具为扁平 `function` 定义，`tool_choice` 支持 `auto` / `none` / `required` / `named`；发送 `max_output_tokens`，思考档位映射为 `reasoning.effort` 并请求 `include:["reasoning.encrypted_content"]`。流式读取 `response.output_text.delta`、`response.reasoning_summary_text.delta`、`response.function_call_arguments.delta`、`response.output_item.done`、`response.completed`、`response.incomplete`、`response.failed` 与 `error`，非流式 JSON 同样支持；`response.incomplete` 的 `incomplete_details.reason=max_output_tokens` 映射为 `StopLength`（整批拒绝语义同 §5.3）。推理输出项封装为 `message.Opaque{Kind:"openai_responses_reasoning"}` 绑定完整 `Scope` 持久化，仅同 Scope 原样回放，跨目标 / 代次 / 端点剥离；HTTP 与 SSE 错误分类、`Attempts=1` 及脱敏规则同其它内置适配器；`openai-models-list` 发现与只读能力探测对 `/responses` 端点去尾后按 `/models` 路径工作。

**批次 3 第二个内置协议（Gemini，v4.19）**：注册名为 `gemini` 的 `model.ProtocolFactory`（`providers.GeminiFactory`），在 `Catalog.Protocols()` 中显示为 `Gemini`；端点以 `/models` 结尾原样保持，否则追加 `/models`，请求 `/{model}:streamGenerateContent?alt=sse`（若服务端返回 JSON 也按同结构解析）。认证默认发送 `x-goog-api-key`（`EnvAuthResolver` 的 `api-key`），`Credential.Kind=="bearer"` 时发送 `Authorization: Bearer`，自定义 `header` 原样设置。请求以 `systemInstruction` 拼接 `Request.System`，`contents` 按历史输出 `user` / `model` 角色：用户文本与图片为 `text` / `inlineData`，助手文本与工具调用为 `text` / `functionCall`，工具结果为 `functionResponse`（名称由历史 `Call` 的 ID 映射解析，缺失时才回退为 ID）；工具结果图片仅在本次 `Generate` 经 `Request.Attachments` 受限读取后以附加 `user` 的 `inlineData` 与工具图像标记发送，`Artifacts` / `RawBlob` 不外发；工具定义为 `functionDeclarations`，`toolConfig.functionCallingConfig` 映射 `auto/none/required/named` 为 `AUTO/NONE/ANY/allowedFunctionNames`；`maxOutputTokens` 写入 `generationConfig`，思考档位经既有映射写入 `thinkingConfig.thinkingBudget` / `includeThoughts` 并在 `Final.Notes` 说明归一化。流式与非流式结构解析 `candidates[].content.parts` 的文本、思考文本与函数调用；`thoughtSignature` 原样保存为 `message.Opaque{Kind:"gemini_thought_signature"}`，仅在完整 `Scope` 相等时回放原 part，并在重放时跳过由同 part 派生的重复文本 / `Call`，跨目标 / 代次 / 端点剥离；`finishReason` 映射 `STOP`→`StopEnd`、`MAX_TOKENS`→`StopLength`、安全 / 畸形 / 其他终止→`StopError`，存在调用时为 `StopToolCalls`；`usageMetadata` 将 `promptTokenCount` 映射 Input、`candidatesTokenCount+thoughtsTokenCount` 映射 Output、`cachedContentTokenCount` 映射 CacheRead；HTTP 与 SSE 错误分类、`Attempts=1` 及脱敏规则同其它内置适配器。本切片不包含 Vertex、Gemini 模型发现与预设表变更（v4.21 已补 `gemini-models-list` 模型发现与内置预设表）。

### 5.2 上下文估算与最小压缩

- **估算与展示**：每次请求准备时按当前模型窗口、输出预留与最近一次服务端 `Usage`（或本地 tokenizer/字符启发式，标明估算）计算下一次输入占用百分比；`Snapshot.Context` 给出最近一次请求的输入/输出 token 与窗口占用，`Snapshot.Usage` 给出按 Attempt 去重累计的会话用量，`Snapshot` 与上下文浮层只展示当前会话所选模型的占用。无法估算时显示「—」。
- **触发**：①用户手动调用 `History().Compact` 或界面「压缩上下文」；②估算输入超过模型窗口软阈值（默认 85%）且即将继续下一轮；③模型返回满足 §5.3 安全条件的 `ErrorContextOverflow`。
- **累积切点与生成（G83）**：沿当前选叶的祖先链选择完整交互边界，保留最近若干完整轮；不拆工具组，不覆盖尚未交付的用户输入、待消费 note 或认领中的输入，无法证明交付时保守保留。再次压缩必须把前次有效摘要和其后新覆盖的投影一起输入，`coversUpTo` 必须是合法推进祖先，严格后继于上次覆盖点；无法推进就不压缩。可用已标注的已读文件摘要增强提示，不要求从自然语言抽取确定性语义账本。摘要同样受预算、权限与取消约束；摘要自身溢出直接失败，不递归压缩。
- **摘要外发**：默认同一实际目标；通过 `OpenOptions.SummaryModel` 配置独立目标时由 `Snapshot.SummaryTargetID` 展示路由身份（无需确认步骤）。摘要提交与派发前复核路径代次、目标身份与可用性；目标变化或不可用不发送摘要，不回退到其他路由。
- **提交规则**：摘要完成后向 C 提交时复核 `pathEpoch`、预期叶/Revision、前次摘要、交付边界和目标身份，把压缩记录作为**新 `compaction` 条目**追加到日志（含 `coversUpTo EntryID`＝被摘要覆盖的最后一条路径条目、摘要消息、模型与 token 用量），**不删除任何旧 JSONL 记录**。投影规则见 `go-kernel.md` §7.2：只投影路径上最新有效累积摘要一次，以它替换截至 `coversUpTo` 的前缀，其后保留完整消息链，不重放旧摘要；不使用 `keepFrom` 之类第二个切点字段。提交前验证压缩后模型投影确实比原投影短；无收益则不写空压缩，报具体原因。
- **手动操作身份（G61）**：调用方提供唯一 `CompactRequest.OperationID`，C 登记后由 `Snapshot.CompactID` 展示，`History.CancelCompact(ctx,id) error` 只取消匹配的挂起或进行中操作，旧 ID 不伤后继。调用方 ctx 只控制自身等待；`Close` 取消并收口。取消与提交在 C 串行裁决，取消先赢不写条目，已提交不回滚。
- **中途压缩与并发**：运行中仅登记一次，在当前 Turn 工具收口后、下次模型请求前执行，`Abort` 同时取消本 Run 摘要；不消费 Steer 或作业 note，不隐式重启任务。空闲手动压缩从登记到收口与新 Run、树操作互斥，`waiting`、停止中、树操作在途或已有压缩时拒绝，不靠唤醒来完成。`CompactReceipt` 如实报告提交或无收益；失败、取消不写空压缩。

### 5.3 有限恢复与错误分类

一个逻辑请求（一个 Turn 的模型调用）共享总尝试预算：默认 3 次出网、总窗口不超过 120 秒（可由配置收紧；单次请求 Deadline 与预算同时生效）。`internal/ai` 持有预算账本并**独占重试与退避**：每次调用以 `Request.MaxAttempts=1` 发给适配器并自增 `Attempt`，用 `Final.Attempts / Error.Attempts` 核对实际消耗，下层不得重置次数；每次真实出网对应一个独立 Attempt 记录与一份 `Usage`（用量按 Attempt 去重累计，未知为 `nil` 不记 0）。`MaxAttempts=1` 不是 `Error.Replayable`：后者表达能否安全重放，不因本次额度用尽而置 false。只有适配器明确允许、没有不安全的可见输出或工具调用、目标仍为已确认的同一固定路由且请求与 Run 预算尚足时才允许自动恢复；无法证明即停止。

| 情况 | 决策 |
|---|---|
| 连接瞬断、`ErrorRateLimited`、529/overloaded 等可重试错误，且未产生不可安全重放的可见内容/工具调用 | 按指数退避（尊重 `Retry-After` 与上限）重试，每次退避可被用户 `Abort` 立即打断；每次真实出网产生独立 Attempt 记录，用量按 Attempt 去重累计，未知用量为 `nil` 不记 0 |
| 流中途断开但已产生可见正文或工具调用，无法证明服务端未执行副作用 | 不盲目从头重放；标记部分输出与错误原因，Run 以 `failed` 结束并保留「继续请求」入口（用户显式触发 `Submit(Continue=true)`，不重做已落盘的工具）；含未配对 `Call` 的半截助手消息**不落盘**，只作内存预览并标「未完成」 |
| `StopLength`（输出截断） | 整个响应仅保留未完成预览，即使有完整 `Call` 也整批拒绝：不写助手声明、不建槽、不审批、不执行、不补虚构结果。无论是否含调用均 `failed(output_truncated)`；仅用户显式 `Continue` 从已提交历史续跑 |
| 适配器返回 `Error.Replayable=false` | 一律不重试，即使类别落在可重试表内（适配器判定优先于类别表） |
| `ErrorContextOverflow` | 仅常规主请求在上述安全条件成立时不走退避，转 §5.2 压缩并重试原目标一次；无收益、再溢出或不可重放即失败 |
| 配额、认证失败、模型不可用（`ErrorAuth / ErrorQuota / ErrorModelUnavailable`） | 不做凭据轮换或自动切到未授权的其他模型；向用户报告具体模型与原因，保留草稿和「打开模型设置 / 切换模型后继续请求」。用户切换模型只改本会话选择，不改全局默认 |
| 用户 `Abort`、会话 `Close`、权限拒绝 | 立即停止恢复流程；权限拒绝是该工具的结果（`ResultDenied`），模型可在下一 Turn 自行调整方案，不算传输失败 |

**展示边界（v4.11）**：内核不发布请求阶段或重试时序；桌面运行状态行只按 UI 观测阶段与静默时长显示「等待模型响应 / 正在生成… / 正在执行工具 / 已 Ns 无新数据」，不显示重试倒计时或帧计数。错误、退避与 Attempt 记录仍以本节分类为准。

### 5.4 请求快照构建

请求快照由 Loop 在工作 goroutine 上组装：①向 C 读取一致性视图（当前路径投影、已认领未提交输入、可见尾和待消费 note、模型与 Thinking 选择、审批模式、工具注册版本 `ConfigRevision`）；②组装 `Request`（系统提示 = 固定基础指令块 → 项目说明（如 `AGENTS.md`，按 §5.2 上限截断并标来源）→ Skill 索引（名称+简述+URI）→ `BeforeRequest` 扩展片段 → 会话尾部指令；工具 Schema 按会话 `AllowedTools` 与注册表筛选固定版本；历史投影过滤私有/非模型条目并重排工具结果）；③**发送前向 C 复核**：若可见尾、待消费集合、`pathEpoch`、工具/配置相关代次已失效或权限收紧撤销了本次将调用的前提，丢弃构建结果（或剥离已撤权工具定义重建），沿用同一 `claimID` 重新准备；首次派发前改选模型须重取已确认目标并重编码；逻辑请求一旦派发，重试不得追随新路由。每次发送（含摘要和重试）都复核 §7.1 的实际绑定、对应确认状态、最终图片能力、停止意图和预算；目标不匹配、未授权或能力不足则停止，不把永久错误当作快照失效循环重建。快照构建期间 C 不持锁等待 L。项目说明与 Skill 索引在会话打开与 `Reload` 时于 C 之外读取并原子替换，请求组装只读快照指针，不在 C 上做文件 I/O。

**输入与展示边界（v4.11）**：请求快照只纳入最终投影可见的历史与已保存的用户附件引用；`@file` 补全只向草稿插入工作区相对路径纯文本，不创建附件引用、不自动注入文件上下文；未保存成功的附件不进入快照。持久化的本地命令输出（`Source=command`）与续跑说明（`Summary=continue`）作为非模型旁路历史展示，不进入模型请求，也不改写历史。

## 6. 工具、审批与双终端

### 6.1 进程内工具注册与选择

工具集合分三层（不再有 Command/Eval/On-demand 多形态呈现矩阵）：

1. **Registry（注册表）**：`Runtime` 构建时由内置工具与 `Options.Tools`（进程内第三方 `tool.Registration`）合并。同名冲突报错并列出 `Source`，禁止后注册的项目工具静默覆盖内置或已注册工具。注册后运行期只读。
2. **Selection（会话选择）**：按 `OpenOptions.AllowedTools`（`nil` = 默认全集，显式空切片 = 禁用全部模型工具）、配置禁用列表、工具 `Availability`（平台/宿主能力检查）计算当前会话可用集。
3. **Schema 投影**：把选中工具的 `Name / Description / Schema` 固定映射为 Provider 顶层工具定义；请求发送时按快照版本固化。工具执行前再次核对 `Registration` 身份与当前授权版本，旧版本工具不因同名重载而替换（运行期不支持热替换）。

每个 `Registration` 声明 `Effect`（`read / write / exec`，未知外部注册工具默认 `exec`）、`Schema`（JSON Schema 文本）、可选 `Resources(call)`（返回规范化资源键，如 `{Kind:"path", Key:"<abs path>"}`）与 `New(sessionID)` 工厂（按会话实例化工具，避免跨会话状态串用），以及可选 `Approval{NeedsConfirm}`（工具自带强制询问：审批模式不能放宽，仍受硬拒绝约束）、`Availability`（平台 / 宿主能力声明，不满足则不进本会话 Selection）与 `Concurrency{Limit}`（工具粒度并发上限：0 用会话 / Runtime 默认，1 串行）。

执行路径：`完整 JSON 参数解析与 Schema 校验` → `BeforeTool 前置策略（硬拒绝路径/命令规则）` → `审批裁决（§6.2）` → `声明持久化屏障与资源依赖就绪后进入有界执行器` → `Execute(ctx, inv, progress)` → `AfterTool Hook 改写模型可见摘要（不删原始证据）` → `落盘 toolResult（`content`＝模型最终可见文本，原始完整输出存 `rawBlob` / `artifacts` 引用）+ 发工具事件`。落盘发生在 `AfterTool` 之后，保证重开后模型看到的上下文与重启前一致。

- **参数与改参**：模型原始参数一经校验即冻结；精简核心不提供任意改参 Hook，避免审批后参数被换（`BeforeRequest` 只改提示不改工具参数）。因此审批通过的就是实际执行的参数。
- **结果契约**：业务失败返回 `message.Result{Status: ResultError}`；审批拒绝返回 `ResultDenied`；未执行被取消或依赖条件不满足跳过返回 `ResultSkipped` / `ResultCanceled`；已启动但无法确认结果返回 `ResultUnknown`。只有传输层/调度器内部失联用 Go `error`，执行器仍会为该槽补齐唯一终态结果，不留悬空 `Call`。大段输出写入 `BlobStore`（Artifact），模型只收到允许展示的头尾摘要（明确允许的资源另经 `read` 受控分页），不会因此获得原始 Blob 能力；可见图片单独走 §5.1，原始字节不刷进事件广播。
- **取消不等于回滚**：取消通过 `Invocation` 的 `ctx` 传递，工具自行响应；已经写盘的文件或执行的命令不声称已回滚，卡片如实保留部分效果说明。 `write / exec` 必须在首次可能改变外部状态之前报告 `Progress.SideEffectStarted`，一旦越过该点不能因取消或回调失联就推断未执行；没有确证时记 `unknown`。

### 6.2 工具批次调度与审批

**批次三阶段**：

1. **建槽**：一次性为所有声明调用建槽（含未知名工具，直接标 `ResultError`「未知工具」不执行）；解析 `Resources`（解析失败或为空视为范围未知，按第 2 条的未知范围规则保守串行）。内置工具的资源规则默认可由系统预计算（`bash` 为未知范围 `exec`，持久前台另取本会话 Shell 串行键，独立服务例外见 §6.4），第三方工具未提供 `Resources` 时按 `Effect` 归入未知范围。
2. **执行（G52）**：Runtime 跨会话共享资源门。已知文件操作取工作区共享门，再按规范绝对路径排序去重取读/写锁（解析符号链接，新文件规范化现存父目录；同键写优先合并）。未知写或执行（含默认及有限后台 `bash`，不含另经授权的服务）独占工作区；未知读与所有写及执行互斥、与读共享，不能仅靠路径锁。统一次序申请，批内冲突后槽等前槽，跨会话同资源不得越过互斥；等待可取消且不占执行名额。有限后台移交同时移交资源门直到作业退出回收；新 Shell 就绪不表示冲突命令可执行。独立确认的服务、用户 PTY、其他进程不受此门管辖，写前仍复核授权、路径与磁盘指纹。独立项可并发（每会话默认并发上限 4、Runtime 默认 32，配置可降为 1 即完全串行；工具自带 `Concurrency.Limit` 在会话 / Runtime 信号量之外按工具粒度再限，1 即该工具串行）。第三方可用可选接口 `Depender`（`go-kernel.md` §4 中 `sdk/tool`）声明额外前序依赖，但只允许依赖 `Ordinal` 更早的槽，且不能消除内置强制规则。等待依赖、等待审批、等待子回调的槽**不占执行器并发名额**。审批与调度内部使用有向等待图 + 前序序号约束，禁止后项等前项的同时前项等后项。
3. **完成与投影**：槽终结立即发 `tool` 事件（UI 卡片按真实完成先后更新，不等慢兄弟），并由 C 串行追加 `toolResult` 证据条目（§4.3，`parentID` 接当前叶，不依赖物理相邻）。下一请求必须经过 §4.3 全批 `Synced` 屏障，入队、编号或 `Written` 均不够。取消时未开始槽补齐 `canceled`，已执行者按真实结果或 `unknown` 记录。

**审批裁决**（内置工具与所有 `Registration` 工具共用同一入口，Headless 与 GUI 一致）：

| 模式 | 无额外规则时行为 |
|---|---|
| `write`（稿面「读写自动」） | `read` 与 `write` 自动允许（仍受硬拒绝规则约束）；`exec` 需用户确认 |
| `always-ask` | `read` 自动允许；所有 `write` 与 `exec` 需确认（含 MCP/未来外部工具，未声明 Effect 一律视为 `exec`） |
| `yolo`（**默认模式**，稿面「全部自动」） | 自动批准三类工具，但不覆盖服务逐次确认、工具强制确认、强制审批下限或硬拒绝规则（如凭证目录禁读、用户配置的拒绝清单） |

- 裁决顺序：硬拒绝规则（配置禁读/禁写路径、敏感凭据文件） → 工具参数级策略 → 强制审批下限与会话模式取严 → 服务逐次确认及工具自带 `Approval.NeedsConfirm`（声明即每次询问，`yolo` 也不能放宽） → 无交互应答能力时的失败关闭（`OpenOptions.Interactive=false` 时，需要确认的调用直接返回 `ResultDenied` 并说明「当前宿主无法询问，请改用交互模式」，绝不自动放行）。
- 项目配置（`.gax/config.yml`）只能**收紧**审批（如把 `yolo` 降为 `write`），不能放宽用户全局硬拒绝；默认档位 `approval_mode`（§7.1）同样只能收紧。`Snapshot.ApprovalFloor` 是显式强制下限，不是初始默认值 `yolo`；`SetApprovalMode` 与 `OpenOptions.ApprovalMode` 试图低于下限返回 `ErrConflict`。
- 审批请求绑定 `(实例, RunID, batchID, ordinal, CallID, 参数哈希)`，设置超时（默认 5 分钟，过期自动拒绝），`Respond` 一次性消费；取消、超时、运行停止后到达的应答全部丢弃。GUI 弹卡显示来源、工具名、最终参数摘要与影响；审批等待期间用户仍可查看会话、操作终端 rail 或按停止。 审批不代替声明 Sync 或资源门，派发前再校验停止意图、当前权限与参数身份。
- 新会话无需前置启用或确认：缺省 `yolo` 直接按上述规则逐次裁决，不存在工作区启用或目标确认闸门（v5.0）；硬拒绝、项目 `deny_paths`/`approval_floor`、服务逐次确认与 `NeedsConfirm` 仍生效。审批模式不提供系统沙箱。

### 6.3 内置工具与 Edit 协议

内置模型工具固定为 6 个：`read`、`write`、`edit`、`glob`、`grep`、`bash`（参数契约精简明确，详细字段在工具实现 Schema 中固化）：

- `read`：支持行范围、图片附件读取（持久发布后将 `Attachment` 放入 `Result.Images`）、单行与总量截断；被截断进入 Blob 的部分标记「未完整读取」。返回内容携带文件内容版本（内容 SHA-256，不能仅用 mtime 与长度）。
- `edit`：聚焦两种编辑表示并按模型/配置选择一种 Schema 投影：①`replace`（`path + oldText + newText`，默认要求精确唯一匹配或显式 `replaceAll`）；②`patch`（unified diff 文本应用）。读侧记录会话实际展示过的范围，编辑大块未读区域时提示先 `read` 复核（软约束，不伪造已读状态）；写前复核磁盘当前内容指纹，与读取时不一致则拒绝写入并返回最新相关片段（检测到冲突即停止，竞态限制见下）。写后返回真实 unified diff 与逐文件状态。部分多文件操作失败如实逐文件报告，不谎称全批回滚。精简核心不含 magic 辅助模型、不含 LSP 诊断矩阵（LSP 可未来作为独立工具注册）。
- `write`：创建新文件或显式覆盖；已存在文件覆盖前复核版本，返回 diff 摘要。
- `glob` / `grep`：只读遍历与内容搜索（尊重 `.gitignore` 与内置忽略目录），结果有上限与溢出 Blob 引用。
- `bash`：默认通过本会话 Agent 持久 Shell 执行，显式后台与服务用独立进程，支持超时与转后台（见 §6.4）。

**覆盖边界（G80）**：`write` 与 `edit` 对遵守同一资源门协议的写者串行化；在稳定父目录身份下核对文件身份、完整内容摘要或预期不存在。覆盖前持久保留可恢复的原始基线和拟写内容证据，证据保存失败不写。临时文件就绪后在 rename 紧前再次核验父目录和目标，变化即拒绝；发布后核验实际结果。用户终端、服务及外部编辑器不受门约束，最后核验与 rename 之间仍可能竞争，不承诺可移植的原子比较替换。发布后不符、写入结果不明或同步失败须报告不确定性，不能证明效果时记 `unknown`，提供恢复证据，禁止自动覆盖回滚。

### 6.4 Agent 持久 Shell 与后台 Shell 作业

**启动与回收（G79）**：前台持久 bash 的每条命令、显式后台、超时移交与服务均受同一启动保护。`kind=job` 是挂在 `OriginLeaf` 的 `advance=false` 私有旁路，不进模型，不代替工具槽或后台完成 note。以 JobID 和本次启动 nonce 关联来源 Run、来源叶、工作区及服务标志；PID 不是身份。

1. 启动前先追加 `starting` 并 `Sync`，失败不启动。新进程在执行闸前等待，持久 bash 复用时也不提前投递下一命令。取得 PID、PGID、进程出生及系统启动身份后，追加含完整身份的 `running`，`Sync` 成功并复核授权和停止意图才释放执行闸。失败即保持闸关闭并清理，不重发。超时移交沿用原 JobID、nonce 与保护，不再启动一次。
2. 每次进程启动附随仅与父进程同寿命的看护，不建常驻 daemon；专用生命管道 EOF 时，校验身份后尝试清理受管进程组。前台命令结束或受管进程确认退出回收后将真实终态写入 `terminal` 并 `Sync`，复用前台进程只结束本命令。无法证明退出时记录 `unknown` 而非伪造终态；同步失败报保存错误，不把失联当退出；看护不能保证清理脱离进程组的后代，禁止只凭 PID/PGID 发信号。
3. 重开见 `starting` 或 `running` 而无可验证 `terminal` 或 `resolved` 时（含 `unknown`），在 `Snapshot.Jobs` 和列表展示 `JobUnknown`；不重连、不重跑、不唤醒、不自动杀进程。归属未决期间禁止冲突副作用及归档、删除、重绑；服务也不能因过去曾获并发许可绕过未知归属限制。只读仅展示；用户人工核查或取得退出证明后，才可经 `Jobs.ResolveUnknown(ctx,id,note)` 持久记录 `resolved` 核实结论，确认后解除限制，不发送信号、不改原工具结果。若原目录失效，先关闭只读句柄，通过 §2.3 的 `Runtime.ResolveUnknown` 独占核实，再允许重绑。管理入口 `gax sessions resolve-job <session-id> <job-id> <说明>` 要求明确交互确认，不借恢复动作自动核实。

**Agent 持久 Shell**（`internal/shell`）：

- **进程模型与状态保留**：每个会话同一时刻只有一个前台持久 Agent bash（`bash --noprofile --norc`，固定非交互**管道**模式、不开 PTY，清 `PS1`/`PROMPT_COMMAND` 与历史 `set +o history`，以 `SysProcAttr.Setpgid` 建独立进程组），在同一 bash 主进程内用 `{ ...; }` 包裹 `eval` 执行命令（**不 fork 包裹子 shell**），从而跨调用保留 `cwd`、环境变量、Shell 函数与别名（绝不调用宿主进程的 `os.Chdir`）。每个前台持久 Shell 同一时刻**最多执行一条前台命令**，不为并发前台命令共享同一 bash 进程。交互式全屏程序（vim 等）由非交互参数拒绝或提示用户在用户终端 rail 手动运行；命令明确需要交互输入时不伪造假 TTY 应答。
- **控制帧协议与完成判据（G16）**：每个 `cmdID` 在持久 bash 命令组上独立重定向 stdout、stderr，使用本次专属的一对管道由读取 goroutine 持续 drain（缓冲有界，溢出写 Blob）；退出码与 `pwd` 经 `ExtraFiles` 传入的**独立控制 FD（子进程内 fd 3）**回传，格式带每次启动随机生成的 128-bit `channelToken` 与 `cmdID`：`<token>:END:<cmdID>:<rc>:<base64(pwd)>\n`（命令包装在 `eval` 返回后先取 `rc=$?` 与 `pwd -P` 的 base64 编码，再单次 `printf` 把完整帧写入 fd 3）。**命令完成判定只认控制 FD 上匹配当前 `cmdID` 与 token 的 `END` 帧，绝不等待 stdout/stderr 管道 EOF**：帧到后最多再等 **25ms** 收割在途字节，仅限制返回延迟，不用于判断归属。旧管道迟到字节只能归旧命令或标截断后丢弃，有界排空后关闭；下一命令绝不复用旧输出通道，孙进程持有写端也不会串流或无限拖住回收。随机 token 用于防止普通 `printf` 误撞帧，非对抗同 UID 恶意 Shell 的安全边界。命令在帧尾回报 `pwd -P`，C/工具据此更新「最后同步 `cwd`」。
- **前台超时与两种处理路径**：单次前台命令默认超时 120s（参数/配置可改），超时策略二选一：①`转后台`（**默认**）：不杀进程、不重新执行命令，把旧持久 bash 进程连同其管道、已产出输出缓冲、`OriginRun / OriginLeaf`、工作区独占门与该 `cmdID` **整体移交 `internal/jobs`** 沿用同一 `JobID` 继续运行（旧 Shell 不再接收任何新前台命令、不再作为持久 Shell 复用），`jobs` 继续等旧控制 FD 上该 `END` 帧拿真实退出码并在完成后按已核实身份回收旧进程组；与此同时 `internal/shell` 立即以**最后同步 `cwd`** 为会话新起一个干净持久 bash 作为当前前台持久 Shell。工具槽立即以 `ResultOK` 终结并返回 `JobID` 与当前已产出输出摘要，结果文本**如实说明**「命令已转后台（JobID）；新持久 Shell 已就绪（执行仍须等资源门），目录已恢复为 `<lastCWD>`，原 Shell 内的环境变量/函数/别名未迁移（需要时请重新 export）」。②`终止`（`terminate`）：按已核实身份终止并回收受管进程组，槽按实际效果或 `unknown` 终结并说明目录/变量状态已丢失。
- **取消、Shell 失效与进程回收**：用户 `Abort` 终止前台 bash 与超时 `terminate` 同规则——核验身份后终止并回收受管进程组，失败报告未决归属，不承诺清理脱离的后代（已在内存或已写盘的副作用不回滚），工具槽按真实效果收口，不能证明结果时标 `unknown`；会话持久 Shell 随之标记退出失效。Shell 进程意外退出返回明确「Shell 进程已退出，之前的目录/变量状态已丢失」错误，**绝不自动把上一条未执行完的命令重发一遍**；下一次 `bash` 调用可显式重建新持久 Shell（初始 `cwd` 取最后同步 `cwd`、env 回到会话基线并在结果说明中提示状态已重置）。

**后台 Shell 作业（精简 `JobManager`）**：

- 管理本会话有限后台命令及显式常驻服务（没有子代理作业、评审作业或通用外部守护任务托管承诺）。「显式指定后台」（`bash` 工具显式后台参数）经启动保护为命令创建独立一次性 bash 子进程交 `internal/jobs` 管理直到退出回收（初始 `cwd` 取持久 Shell 最后同步 `cwd`），不占用也不改变持久前台 Shell。`JobID` 在会话内稳定，记录 `OriginRun / OriginLeaf`、命令摘要、进程句柄、开始时间、状态（含 `JobUnknown`）与有界输出缓冲（溢出写 Blob，支持 `ReadOutput` 增量读取；`JobOutput.From` 给出实际起点，游标已落在保留窗口前则 `Truncated` 明示缺口，不伪装连续输出）。
- **有限作业（G56）**：默认 `bash` 是未知范围执行，前台、显式有限后台及超时移交全程持同一工作区独占门，直到真实退出并回收。转后台前取得作业配额，无法接管则尝试终止并如实收口，无法证实回收则保持冲突阻断。有限后台寿命最多 30 分钟，到期按已核实身份终止并回收，未决按上述规则处理；不得自动升级为服务。`&` 等未跟踪后代不是托管服务，不能继承为作业或据此宣称长期存活。
- **常驻服务（G56）**：仅显式 `bash mode=service`，每次启动必须交互确认命令、目录及“将与后续写操作并发，可能修改同一文件”的风险；策略可禁，`yolo` 不豁免，无交互拒绝。按启动保护放行独立进程组后返回 JobID，`JobSummary.Service=true`；按外部写者处理，不长期占工作区门，后续写仍复核磁盘。仍受作业名额、输出、取消与 Close 回收约束，不受有限后台 30 分钟期限限制。这不是隔离执行。服务不阻塞 Run 结束或静稳、不唤醒、不注入，完成只在 `OriginLeaf` 旁路记录。
- `bash` 命令超时转后台时，该工具槽**立即**以 `ResultOK` 终结（文本说明已转后台并给出 `JobID`），保证批次配对完整；后续作业完成不再写 `toolResult`。超时转后台移交出的旧 Shell 进程不再作为前台持久 Shell 复用，由 `internal/jobs` 读到该命令的 `END` 帧并收割输出后按已核实身份回收旧进程组；`JobID + completionSeq` 去重规则不变（完成只交付一次）。
- **去重结果交付**：每个作业终结只产生一次结果记录（键为 `JobID + completionSeq`），投递到所属会话协调者的作业信箱；结果条目类型与归属见 §4.1「后台结果归属与条目类型」（`note(modelVisible, source=job_result)`，**不写成 `toolResult`**）。会话已停止（`stopping` / 已终态）时只把结果写为 `advance=false` 旁路条目并发 UI 通知，不启动模型。作业状态每次变化与终态各发一次 `jobs` 事件（终态按去重键只发一次），宿主不必轮询后台命令。
- **唤醒规则**：①只有 §4.1 同 Run 同路径的有限作业可见结果逐个记为待消费，等待时重启一次 L，运行中不打断流、不并发起第二个 L。②其他结果只通知，空闲也不自动启动或附加摘要。③`waiting` 期间 Steer 不等作业，C 先检查冻结停止意图再重启 L；与结果同时到达仍只能有一个新 Loop，后到项在安全边界消费。
- 用户 `Abort` 停止当前 Run 不强制杀掉所有后台作业：界面/契约提供显式 `Jobs().Cancel`；但已停止 Run 的迟到作业结果不能复活该 Run。会话 `Close` 时取消并回收本会话仍可证归属的后台作业和服务（含超时移交的旧 Shell 进程组）与当前前台持久 Shell 进程组；失败或无法确认则报告并保留未决证据，绝不因关闭而自动核销。

### 6.5 桌面用户终端（终端 rail）

用户终端由 `internal/termhost`（`Pool`/`Session` 纯 Go 后端）与 `internal/ui` 的 `TerminalRail`（桌面绑定）按工作区管理，与 Agent Shell **物理上是两个独立进程、两套状态、两个入口**：

- **进程与 PTY**：每个工作区至多一个用户 login shell（`$SHELL` → `/bin/zsh` → `/bin/bash` → `/bin/sh`，`-l` 启动），由 `internal/termhost.Pool` 按工作区路径复用/隔离，`Session` 持有 `creack/pty` `StartWithSize`（独立进程组，`TERM=xterm-256color`、`COLORTERM=truecolor`、`TERM_PROGRAM=gax`），后台 goroutine 持续读 PTY 并在 rail 收起时继续消费；正确处理窗口 `resize`、stdin 写入、子进程回收与退出码。`cwd` 初始化为工作区路径（工作区路径失效时明确提示，不静默落到 `/`）。`internal/termhost` 与 Agent 会话/Job 生命周期互不依赖，`Terminate`/`Close` 只结束该用户 shell 进程组。
- **屏幕仿真（纯 Go，不依赖 Kite 或任何 GUI 框架；选型已定稿 G28，宿主适配按 G36）**：维护终端网格（行列、光标、字符属性、当前样式）、有界回滚缓冲（默认 10000 行，可在设置「常规 → 终端 → 回滚行数」修改，见 `design/desktop.md` §5.4）、ANSI/VT100/xterm 控制序列解析、UTF-8 宽字符（CJK 双宽与组合字符）、回滚搜索与脏行标记。引擎为 gax 自研纯标准库 `internal/term`：不使用任何第三方终端引擎源码，也不以 `go get` 引入外部终端模块；`internal/term` 内定义本地值类型 `KeyEvent`/`Key`/`Modifiers`（本地常量独立定义，**不要求与 Kite 常量数值对齐**，映射全部收敛在 `internal/ui`），搜索使用内部纯标准库 `regexp`/`strings` 实现。`go list -deps` **不含任何 GUI 框架或非标准库依赖**。`internal/term` 只输出「某次更新的脏行/光标/模式快照」并提供键编码纯函数，**不 import Kite 或任何 GUI 包**。当前实现（`cell.go` / `parser.go` / `terminal.go` / `keys.go` / `search.go` / `width.go`）覆盖主/备用屏、光标与保存状态、滚动区域、擦除/插入/删除、SGR 与 256/truecolor、UTF-8 与 CJK 双宽、有界回滚（默认 10000）、标题/模式/kitty 键盘协议标志、DSR/DA/windowOp 应答、resize 重排、回滚搜索与行版本；键编码支持 classic / kitty / modifyOtherKeys、括号粘贴与命令行编辑。
- **渲染与交互（Kite `ui` + G36 协同边界）**：网格绘制、Kite 键名映射与 IME 表面由 Kite 可选包 `github.com/amuluze/kite/ui/terminal`（`terminal.View`，Experimental，仅依赖公开 `ui` 与标准库）承担；`internal/ui` 以两个适配器接入：`railScreen` 实现 `terminal.Screen`（只读拉取接口，直接包住 `termhost.Snapshot`，不二次拷贝；`term.Cell` / `term.Color` / `term.Cursor` 按位与种类转换为视图词表），`ptyDriver` 实现 `terminal.Driver`（`WriteKey` 经 `toTermKeyEvent` 表映射回 `internal/term` 本地 `KeyEvent` 后编码，`WriteText` / `Paste` / `SetPreedit` / `Resize` 写 `termhost.Session`）。终端可视区为视图自带的 `Focusable()` 自定义节点（非 `TextArea` 伪装输入框），非 IME 键盘事件通过 `OnKey`（签名 `func(ui.KeyEvent) bool`，自焦点节点向上冒泡、返回 `true` 消费）接收 Kite `ui.KeyEvent{Key, Text, Mods, Repeat}`（字段与 `ModShift/ModCtrl/ModAlt/ModCmd` 位值已按 `v1.5.2` `ui/engine.go` 核实：`Key` 为 `"Enter"/"Backspace"/"Left"/...` 命名键或空串，`Text` 为可打印字符，`Mods` 为 `ModShift=1<<0` 起位掩码）：视图把命名键映射为终端规范 `terminal.KeyEvent`（`Text` 保存和弦字符，`Typed` 仅在无 Ctrl/Alt/Meta 时非空），`ModCmd` 组合冒泡交桌面快捷键/原生菜单，`Cmd+V` 由视图读引擎剪贴板后 `Driver.Paste`，`Screen.Ended()` 后吞掉普通输入（仅 `ModCmd` 组合与 Escape 冒泡），宿主可用 `KeyFilter` 覆写路由。**Kite `Canvas` 文本绘制（K-CANVAS，已随 PR #45 交付）**：基线 `v1.5.2` 的 `ui.Canvas` 只有矩形/路径/图片/渐变/变换方法，无 `DrawText` 类方法；PR #45 后模块钉版 `v1.5.3-0.20261230152923-4b631661e9a8` 提供 `Canvas.DrawMonoLine / DrawText / MonoSpan` 等宽文本行/Span 批次绘制原语（共享 CoreText 度量缓存）。视图在 `Draw` 内读取 `Screen`，终端刷新经 `SetScreen` 调用 `Repaint()` 只重绘不重排，§8.3 性能指标以该网格绘制路径测量。PTY 读取循环与 `internal/term` 网格更新在后台 goroutine 执行，给 Kite 窗口的绘制通知经 `uiDelivery.PostLatest(terminalGridSlot, snapshot)` 合并（见 §8.1）；网格尺寸请求由视图在绘制后经 `Context.Post` 发给 `Driver.Resize`（在途合并，驱动不理睬时不重复）。
- **终端中文 IME 分流（K-IME，已随 PR #45 交付）**：Kite 基线 `v1.5.2` 的非自定义 `TextInput/TextArea` 节点尚不能接入系统 IME——源码核实 `keyDown` 仅在文本输入控件聚焦（`textFocus`）时调用 `interpretKeyEvents:`（`internal/macos/view.go`），且 `SetMarkedTextRange`、`CommitTextRange`、`FocusedIME*`、`FocusedCaretRect` 对非文本控件节点直接忽略（`ui/composition.go`）。Kite 随 gax 协同在 PR #45 交付**自定义焦点节点 IME 表面** `IMESurface`（`IMESurfaceState` / `Node.IMESurface`；引擎 `SetMarkedText`/`UnmarkText`/`CommitText`/`FocusedTextState`/`FocusedIMEText`/`FocusedIMERanges`/`FocusedCaretRect` 委托给自定义焦点表面），使终端自定义节点聚焦时也走 `interpretKeyEvents:` 并维护该节点的 `marked` 预编辑状态、`hasMarkedText`/`markedRange`/`selectedRange` 与候选窗光标矩形回调，提交的 UTF-8 文本经 commit 回调直接写 PTY 而不改任何 `TextArea` signal。分流铁律不变：**中文 IME 组词（marked text 非空）期间 Enter 只交 `interpretKeyEvents` 确认候选、绝不编码成 `\r` 写 PTY，也不触发会话发送**；组词结束后的已提交文本与粘贴文本走文本/粘贴通道写入 PTY，滚轮与 resize 转成 PTY resize 或控制序列。用户选中复制通过系统剪贴板（Kite `MenuActionCopy` 或 `ui` 剪贴板接口）。K-IME 与 K-CANVAS 已随模块钉版交付，并通过引擎/PTY 层测试（见批次 §3.3.3）；真机中文输入法人工交互、38 页并排视觉验收与终端刷新性能项仍按批次 §3.3 记 `未执行`。
- **生命周期规则**：
  - 收起 rail 只退订 UI 绘制订阅，**继续读取 PTY 字节防止子进程因管道写满而卡死**，屏幕状态继续更新；重开 rail 立即用当前屏幕快照恢复绘制。
  - 用户切换会话或新建会话不影响其他工作区的终端；停止 Agent Run **绝不终止用户终端**。
  - 终端内 `exit` 或进程退出：立即收起当前显示该工作区的终端 rail，并丢弃该工作区终端会话与 PTY（移除失败不保留死屏）；再次打开终端时新建 login shell，不保留最后屏幕、退出码或「重新启动」按钮。终端已退出但仍惊现快照到达时同样不写 PTY、不保留输入焦点。
  - 终端右键菜单「终止用户终端」/「收起终端」（v1.13；不再有独立头行与脚注）：终止项仅在 PTY 存活时启用，弹 400 宽确认说明「终止用户终端？只结束该终端的 shell，不影响 Agent 任务。」，确认后终止并回收 PTY，随后按退出规则收起 rail 并清理该工作区会话；终止失败保留诊断。
  - **隔离边界**：Agent 没有任何工具能向用户 PTY 写键盘输入、读取用户终端私有屏幕内容或继承其 Shell 变量。Agent 与用户终端都可能修改同一工作区文件，按 §6.3 尽力检测冲突并保留恢复证据，不承诺阻止任意并发写入。

## 7. 配置、进程内扩展与本地信任边界

### 7.1 配置与资源发现

- 配置优先级：`默认值 → <DataDir>/config.yml（DataDir 为空时 ~/.gax/config.yml）→ 项目 .gax/config.yml（仅允许收紧权限，不可放宽硬拒绝/审批）→ 会话已存选择 → OpenOptions.ApprovalMode（本次打开）`。每个键有类型、默认值与允许层校验；读取或解析失败报告具体文件与行号，**绝不把损坏配置当成空配置静默继续**（`models.yml` 读取失败在设置页显示错误态 `pg-settings-model-error`）。
- **项目 `.gax/config.yml` 精简 schema**：用户层与项目层共用，只接受三个键：`approval_floor`（`yolo` / `write` / `always-ask`，与上层强制下限取更严值）、`approval_mode`（同三档，未存选择会话的默认档位，与上层默认取更严值、缺省 `yolo`；宽于下限时按下限取严而不是报错）和 `deny_paths`（非空字符串列表；相对工作区的文件/目录前缀或支持 `*`、`**`、`?` 的路径模式，只会追加硬拒绝）。默认敏感凭据硬拒绝始终保留，没有项目键可以关闭；未知键、重复键、非字符串/非法档位/非法通配与多文档 YAML 均报带文件、行、列的错误，绝不静默忽略。非 `OfflineDemo` 在 Open 前与 `Config.Reload(ReloadConfig)` 时重读；解析失败不改当前生效策略。项目配置只作声明式权限读取，不执行任何项目代码。用户层由 `Runtime.SetDefaultApprovalMode` 原子写入 `approval_mode`（临时文件 + fsync + rename，保留其他键与注释；值低于该文件 `approval_floor` 报 `ErrConflict`，损坏文件拒绝改写且字节不变）；该写入不改变已打开会话，项目层只手写。
- `~/.gax/models.yml`（或 `Options.ModelsFile` 指定路径）定义服务商（`id`、`name`、`api_type` ∈ `anthropic` / `openai-compatible` / `openai-responses` / `gemini` / `demo` 或已注册协议类型、`endpoint`、`env_var` 凭据标识（历史字段名，仅作 `<DataDir>/gax.db` 中的键名标识，空＝无需密钥；**绝不读取环境变量**）、`enabled`）与内嵌模型条目（`model_id`、显示名 `name`、上下文窗口 `context_window`、最大输出 `max_output`、可选 `thinking_levels` 档位声明——缺省由适配器映射，设置页不暴露该字段），以及文件级全局默认模型 `default_model`（`provider`/`model` 或空表示留空）。会话选择、全局默认分别记录：全局默认存于 `models.yml` 由 `Catalog` 管理，会话选择存于 `Meta`（§4.2）。内建少量静态预设方便添加（预设下拉见 `design/desktop.md` §5.4，**不从远端联网拉取模型列表**），添加后持久化到该文件。`target_generation` 为内核维护的持久路由代次，非用户设置；删除再建必须换代。
- **模型目录端口 `model.Catalog`（G30，签名见 `go-kernel.md` §1.2）**：由 `Runtime.Providers()` 返回（`internal/catalog` 实现、`sdk` 构造，**后端随批次 1 交付**）。`View`/`Reload` 返回 `CatalogView`（含 `Revision`、`DefaultModel`、`Providers` 及其 `KeyState` 三态快照、`LoadError`）；`Protocols()` 返回当前已注册协议类型供接口类型下拉动态渲染（内置 `anthropic`→Anthropic、`openai-compatible`→OpenAI 兼容、`openai-responses`→OpenAI Responses、`gemini`→Gemini、`demo`→Demo），`Presets()` 返回内建静态预设表（内置 Endpoint、凭据标识、模型发现方式、种子模型；添加内建服务商只需用户补填 API Key）。`SaveProviderKey` 将 API Key 加密写入 `<DataDir>/gax.db`（键为 `env:<VAR>` 历史键名）且不写 `models.yml`、不改 `CatalogRevision`，`View.KeyState` 经 `CredentialPresence` 即时反映结果，连接测试与模型发现共用 `AuthResolver`；凭据库缺失能力或写入失败返回 `ErrCredentialStoreUnavailable`。所有目录写方法（`SaveProvider`/`SetProviderEnabled`/`RemoveProvider`/`SaveModel`/`RemoveModel`/`SetDefaultModel`）用 `yaml.v3` 严格解析 + 临时文件 fsync rename 原子写（权限 `0600`），保存失败不改原文件；非移除写校验 `expectedRevision`，移除用影响令牌；写前均复核磁盘 SHA-256 指纹，发现外部改动报 `ErrCatalogConflict`，不承诺对不遵循锁协议的任意编辑器实现原子 CAS。`SaveProvider` 更新不改 `ID`/`APIType`/`Enabled` 与现有模型列表；启停只走 `SetProviderEnabled`。`Options.Protocols []model.ProtocolFactory` 在装配时注册额外协议，协议名冲突即拒绝；`Catalog.Protocols()` 与实例化使用同一注册表，直接注入的 Provider 绑定不是可复用协议工厂。
- **独立离线入口（G91）**：`Options.OfflineDemo=true` 自动装配同源内存 Store / MetaStore / BlobStore 和固定 `demo/offline`，仅接受逻辑工作区。显式存储、`DataDir`、`ModelsFile`、认证注入、真实 Provider 或自定义协议、其他会触及磁盘的选项在任何用户 I/O 前拒绝；不扫用户或项目配置、Skill，不读凭据、不启 Shell、不出网、不写目录。文件行为测试须用普通模式、临时根和显式离线适配器，不能借此模式触盘。
- **损坏拒绝写、重试与密钥状态**：`models.yml` 读取/解析失败时用 `yaml.Node` 定位行号/列号写入 `CatalogView.LoadError` 并置 `Providers` 为空（界面渲染 `pg-settings-model-error` 错误态而非空列表）；此时所有写方法返回 `ErrCatalogCorrupt`，**绝不覆盖损坏原文件**。「重试」按钮调 `Catalog.Reload` 重读文件，修复后成功恢复并发布新路由快照。`SetDefaultModel` 校验目标服务商启用且密钥状态非 `KeyMissing`（`KeyMissing` 拒绝，与稿面「缺密钥时单选环禁用」一致；`ref` 两字段空表示清空默认）。停用服务商或删除模型/服务商若命中当前全局默认，在同一次原子写里把全局默认清空留空，**不自动改选其他默认模型**；会话已存选择不变，下次请求前提示改选。
- **影响预查与确认刷新（G46）**：`Catalog.Impact(ModelRef)` 返回去重会话数、标题样本、`DefaultAffected` 与 `CatalogImpact.Token`（`model.ImpactToken`，绑定目标、`CatalogRevision`、排序去重的受影响 SessionID 集合和默认选择）。文件后端以已持久化选择为准，只计 ready 会话（包括未打开与已归档），按 SessionID 与已发布实例去重；不以 UI 缓存或标题作身份。`RemoveProvider / RemoveModel` 接受此令牌而非 `expectedRevision`。同一目录文件用稳定的 `models.yml.lock` 跨 Runtime、进程序列化所有目录写与引用变化（选择落盘、创建、删除、Branch、Fork）；提交时在锁内重读并重算影响直到写完。即使目录修订及数量未变，引用集合换人也报 `ErrCatalogConflict`，重新预查、展示并再次确认；不可核实影响也拒绝删除。命中默认则原子清空，不代选。
- **连接测试契约（`Catalog.TestConnection`）**：供服务商行「测试连接」使用（UI 在无模型时禁用按钮并在点击后显示「正在测试…」防并发重复点击；后端同时兜底无模型拦截）。①前置拦截：**绑定不匹配、缺密钥、服务商已停用、无模型**时不调用任何 `Provider`、不发起网络请求（结果 `InvokedProvider=false`、`Attempts=0`），直接返回 `OK=false` 与对应脱敏原因（缺密钥原因为「缺密钥：尚未保存 API 密钥」，不再携带环境变量名）。②正常测试：按 §5.1 与正式会话共用所选模型的已校验绑定和凭据来源并**直接调用 `Provider.Generate`**——不创建 `Session`、不经过协调者 `coding`、**不发送任何用户会话历史 / `AGENTS.md` / Skill 索引 / 附件**，`History` 只放 1 条固定测试文本消息（`ping`），`System` 为空或固定短指令，`Tools=nil`、`ToolChoice=ToolChoice{Mode:"none"}`（禁工具调用防副作用）、`Thinking=Level:"off"`、`MaxOutput` 受所选模型上限约束、`MaxAttempts=1`（不重试）、独立 `Deadline` **15s**。③结果与隔离：不写 `history.jsonl`、不发会话 `Observer` 事件、不产生 `RunResult`、不计入任何会话 `Usage`；仅内建 `demo` 走本地确定性 `Generate`（网络出网数 `Attempts=0`）。调用共享 Runtime `MaxModelRequestsPerRuntime` 信号量并响应 `ctx` 取消。返回 `ConnectionTestResult{OK, ModelID, InvokedProvider, Attempts, Latency, Reason}`：`err==nil` 即成功（`StopLength` 截断也不视为连接失败）；测试超时返回「请求超时（15 秒）」，失败原因按错误类别与脱敏传输短句映射（绝不包含凭据原值或原始错误文本），UI 显示「连接失败：<Reason>」且保留说明行密钥状态 chip。
- **目录与路由联动（G69）**：`Catalog` 写入或 `Reload` 成功发布新路由快照，`Session.Config().Reload(ReloadConfig)` 共用此路径。新请求可解析新实例，在途 `Generate` 持旧引用至返回；不能只按同名 provider/model 自动把历史发往新地址。`Snapshot.TargetID` 绑定实际服务商、模型、协议、规范 endpoint、凭据来源和路由代次，绝不包含密钥或其派生值。同名换址、换协议、换凭据来源或删除重建均使既有请求的目标身份核验与重试失效，新请求按新绑定复核。
- **目标身份与路由复核（v5.0 起无外发确认闸门）**：`Snapshot.TargetID` 为按实际绑定计算的路由身份（服务商、模型、协议、规范 endpoint、凭据来源和路由代次，不含密钥），仅用于展示与变更检测。历史、项目提示、摘要或附件在发送前不再要求前置确认；逻辑请求固定实际路由及凭据来源，每次出网前复核当前实际目标，变更即停（目标变化的压缩请求按 §5.2 以 `target_changed` 拒绝），不以重试、重定向或协议回退绕过。`SetModel` 仅改模型选择，不再承担目标确认。
- 凭据通过 `AuthResolver` 解析：只读 `<DataDir>/gax.db` 本地加密 SQLite 凭据库（AES-256-GCM；主密钥 `<DataDir>/gax.db.key` 0600；`sdk/auth`），不读环境变量；设置页可输入 API Key 并保存到该库（`Catalog.SaveProviderKey`），仅显示「已设置 / 未设置 / 无需密钥」与数据库标签，不显示密钥明文、不写 `models.yml`、不写入 `config.yml`；保存后立即生效，无需重启，数据库与密钥文件权限均为 0600。
- 项目说明：按规则读取工作区根 `AGENTS.md`（不存在时才读 `README.md` 前若干行作为可选补充，默认以 `AGENTS.md` 为准），作为项目上下文块注入，超长按字节/行截断并注明来源路径（上限见 `go-kernel.md` §5.2）。`AGENTS.md` 存在但被敏感路径或项目 `deny_paths` 拒绝、或经 `os.Root` 读取失败（如逃逸符号链接）时不注入且不回退 `README.md`；`OfflineDemo` 不读项目说明；`Config.Reload(ReloadConfig)` 重读项目说明。
- **Skill 发现（只读索引 + 按需加载）**：扫描用户目录 `~/.gax/skills/<name>/SKILL.md` 与项目目录 `<workspace>/.gax/skills/<name>/SKILL.md`（及通过 `SkillSource` 注册的进程内来源）。解析 frontmatter 的 `name` 与 `description`（解析失败给出诊断不中断全部索引）；同名项目与用户冲突按明确优先级（项目 > 用户 > 内置）裁决并记录来源。只把名称、描述与 `skill://<name>` URI 注入系统提示索引；模型需要时通过通用资源读取（内置 `read` 支持 `skill://` 与文件路径受控解析，返回 `SKILL.md` 正文与其目录内相对资源路径说明）。**Skill 正文只是文本指令，不自动获得执行权限**；Skill 内附带的脚本仍需模型通过 `bash` 调用并走正常审批。解析与来源诊断不静默丢弃：会话 `Snapshot.SkillDiagnostics` 与每次配置提交的 `ConfigEvent.SkillDiagnostics` 暴露「来源: 路径: 错误」，宿主可展示或忽略。

### 7.2 四类进程内扩展端口

扩展以普通 Go 包形式在编译期链接进二进制，通过 `sdk.Options` 显式注入，在 Runtime 构建时组装为不可变快照；`Open` 会话时绑定快照版本，**不支持运行中热替换 Go 扩展代码**（如需更新配置或 Skill 目录索引，用 `Config().Reload` 重新扫描只读文件来源，生成新索引供下一次请求使用）。

| 端口 | 公开包与接口 | 能做什么 | 边界与失败语义 |
|---|---|---|---|
| **1. 工具扩展** | `sdk/tool`：`Registration` / `Tool` | 向 Registry 增加自定义工具（代码搜索、内部 CLI 封装、业务 API 等），出现在 Selection 与模型 Schema 中，与内置工具走完全相同的审批、并发、取消、落盘与工具卡流程 | 必须声明 `Effect`；未声明 `Resources` 保守串行；`Execute` 必须响应 ctx 取消。纯 Go 函数无法被强杀，超时后协调者不傻等，槽标记为未确认/超时但进程内失控 goroutine 由文档明确告知开发者负责 |
| **2. Provider 扩展** | `sdk/model`：`ProviderBinding` / `Options.Providers` / `Options.Protocols` | 在 `sdk.New`、`Catalog` 保存或 `Reload`、会话 `Reload(ReloadConfig)` 时，按 `api_type` 工厂构造或按服务商 ID 取显式借用绑定，逐模型核验 §5.1；与内置协议保留字冲突或替换 demo 均拒绝。在途调用持旧绑定，不默许重试切换 | 必须遵守 `Generate` 单终结、ctx 取消、`MaxAttempts` 预算与 `Thinking` 语义；无法满足的参数在发送前返回 `model.Error{Category: ErrorUnsupported}` |
| **3. 命令与 Skill 扩展** | `sdk/extension`：`Command` / `SkillSource` | `Command`：注册斜杠命令（如 `/review`）与命令面板动作；`Run` 在 worker goroutine 执行（协调者只路由与登记），返回文本即 `Handled` 不启动模型，非空 `NextPrompt` 按 §3.3 冻结来源交接，过期转暂存；空闲与运行中都可提交；`SkillSource`：动态提供 Skill 元数据与 `SKILL.md` 内容（如从企业内部仓库只读拉取） | `Command.Run` 拿到受限上下文（工作区 cwd、会话只读信息、交互/通知回调），**不直接拿到可变会话状态指针**；需要改文件/跑命令必须返回提示词走主 Loop 或显式通过审批入口；同 `PromptID` 执行期间重复提交不重复执行副作用 |
| **4. 生命周期 Hook** | `sdk/extension`：`Hooks`（仅 3 个点位） | ①`BeforeRequest(ctx, Info) (Patch, error)`：在每次模型请求前运行，可追加只读上下文文本块到系统尾部（如内部工程规范片段），或返回错误否决本次请求（本次输入未写入历史则释放认领）；②`AfterTool(ctx, Info) (ResultPatch, error)`：工具完成后运行，可改写**模型看到的文本摘要**（如压缩冗长日志），不改落盘的原始证据与状态码；③`OnEvent(ctx, Event)`：只读订阅会话事件流，用于审计、埋点、自定义同步 | Hook 带独立超时（默认 `BeforeRequest` 3s、`AfterTool` 2s；`OnEvent` 异步投递到有界队列，扩展消费慢则丢弃并记诊断，绝不阻塞会话或历史落盘）。同步 Hook panic 被运行时 recover 并转成诊断错误：`BeforeRequest` 失败按「不追加片段」处理（配置为严格模式时才否决请求），`AfterTool` 失败保留原结果；**审批裁决不经过第三方 Hook**，因此第三方 Hook 故障不可能把审批放宽成允许 |

**进程内信任前提（必须写明）**：进程内 Go 扩展与 gax 主进程同地址空间、同 OS 权限，**不是沙箱**。只安装可信扩展。未来若需不可信第三方插件，应实现一个进程隔离适配器，把远端子进程的调用桥接成 `tool.Registration` / `Command` 再注入上述同一批端口，内核无需改动。

**实例释放（G73）**：会话工厂创建的 Tool 与路由工厂创建的 Provider 可实现 `Close(ctx)`。会话关闭、路由替换或 Runtime 退出时先停止发新引用，等在途执行、连接测试及隔离回调等最后引用真实归还，再由所有者调用一次，关闭失败或超时如实报告。`Options.Providers` 绑定中的 Provider 是借用实例，SDK 不擅自关闭。

### 7.3 面向后期的扩展挂点（如何在不改内核的情况下长回来）

| 后期想加的能力 | 在精简架构上的接入方式（不需要重开内核） |
|---|---|
| **MCP 工具服务器** | 写一个独立的 `mcp` 适配器包：管理 stdio/HTTP 连接、初始化与重连，把每个远端 tool 转成 `tool.Registration`（`Effect` 默认 `exec` 或 `write`、从参数提取 `Resources`、包装 `Execute` 转发 JSON-RPC）注册进 `tool.Registry`。审批、并发名额、事件卡片、落盘全部自动复用现有内核 |
| **子代理 `task` / Agent 协作** | 把 `task` 做成一个**进程内扩展工具**（`tool.Registration`）：`Execute` 内部调用 `sdk.Runtime.Open` 创建独立 `SessionID` 的子会话（继承受限 `AllowedTools` 与 `Effect` 上限），运行它自己的完整 Loop，把最终文本作为 `message.Result` 返回父会话。子会话天然拥有自己的 JSONL 树、审批和持久化，父会话内核完全无感。后期 Agent Hub 界面只需用 `Runtime` 打开的会话列表和 `Observer` 渲染 |
| **Plan / Goal / Loop 等会话模式** | 做成模式扩展包：用 `Hooks.BeforeRequest` 注入模式提示片段与完成条件，用一个模式配置项通过会话工具 `Selection`（或包装一层过滤 `AllowedTools` 的配置入口）收窄可用工具（如 Plan 模式剔除 `write/edit`）；模式状态存为扩展自定义日志条目（`history` 保留未知类型透传，只读展示忽略） |
| **OAuth / 加密凭据库** | 已提供 `sdk/auth` 适配器包（批次 §5.3–§5.5）：`auth.OpenSQLiteStore(dataDir)` 创建 `<DataDir>/gax.db` 加密 SQLite 凭据库（AES-256-GCM，主密钥 `<DataDir>/gax.db.key` 0600）；`auth.New` 返回 `model.AuthResolver`，并实现可选 `CredentialPresence` / `APIKeyStore`：`Resolve` 只读该 `Store`（`env:<VAR>` 仅作库内键名，不读环境变量）、按需做 OAuth2 refresh_token 刷新并回写 Store；`SaveAPIKey` 供 `Catalog.SaveProviderKey` 写入静态 API Key，`HasCredential` 供 `View.KeyState` 查询存在性（不返回密钥）；`sdk.New` 在 `Options.Auth == nil` 时默认按 `<DataDir>/gax.db` 构造，内置 Provider 适配器统一调用，无感知 |
| **RPC / 远程客户端** | 写 `host/rpc` 适配器，把 `session.Session` 的 `Control / Tree / Observer / Config / History / Jobs` 一一映射为版本化 JSON-RPC 帧；`Observer.Subscribe` 的游标与 `Gap` 重同步就是为跨进程断线重连设计的，内核不需要引入 socket 监听 |
| **外部扩展进程 / 插件系统** | 在进程内写一层「扩展代理」实现 `tool.Tool` 与 `extension.Command`，通过带版本握手的 stdio JSON-RPC 与子进程通信，把子进程能力代理进 `Registry`。内核只看到普通进程内接口 |

### 7.4 本地安全与信任边界

- 默认不监听任何网络端口。打开项目不等于信任项目：`.gax/config.yml` 只读取声明式配置与权限收紧项；项目里的脚本、Skill 脚本、外部命令绝不因打开工作区而自动执行（必须经过 `bash` 工具审批或用户手动在终端运行）。
- 敏感路径保护：审批硬拒绝默认覆盖明显的密钥文件（如 `~/.ssh/id_*`、`~/.aws/credentials`；`.env` **默认禁读**，用户可在配置中显式改为询问），具体默认规则在工具审批配置中集中声明且可测试，统一覆盖 `read`、`grep`、`glob`、项目说明、Skill 与其他受控文件读取入口。逐项核对真实路径及符号链接，先过滤再读、匹配或返回路径、片段与 Blob；不能借搜索绕过拒绝或询问。
- 所有 Agent Shell（含新建、重建、有限后台、服务）从最小允许环境启动，移除 `BASH_ENV`、`ENV`、导入函数、启动注入变量、密钥变量及配置的凭据来源，不继承宿主完整环境。此措施不限制同 UID 任意命令访问文件或网络；`bash` 仍是有风险的 `exec`，不宣称路径规则能沙箱化它。
- 日志与诊断默认只记关联 ID（`sessionId / runId / toolCallId / attempt`）、耗时、字节数、用量计数与错误类别；**不默认记录请求正文、命令全文、密钥、用户终端字节**。需要调试时由显式诊断开关开启并落独立本地文件。

## 8. Native GUI 是宿主

### 8.1 宿主职责与视图同步

`internal/ui`（由 `cmd/gax/desktop.go` 在 `desktop` 标签下装配）负责窗口、工作区/标签、系统菜单、弹层焦点与退出流程；`ui` 只渲染不可变快照并发出定向 `session.Session` 调用。窗口直接嵌入 `sdk.Runtime`，不要求本机先跑 RPC 服务，也不另建「窗口内调度器」（`AppCore` 若存在只做生命周期与视图绑定门面）。工作区列表（路径、排序、移除、折叠 `collapsed`）是宿主状态，由桌面持久化到 `~/.gax/workspaces.json`；移除工作区前用 `Runtime.List(CWD)` 展示关联会话并检查该工作区终端，不删除仓库文件与历史。侧栏宽度（200–420，默认 264）与 rail 宽度（260–640，断点默认 400/360/300）仅保存在窗口信号中，不跨重启持久化；宿主通过 `AppOptions.PickDirectory` 打开系统文件夹选择器，用于添加工作区与重新绑定。工作区「文档」视图只读取该工作区根内 `README.md` / `readme.md` / `docs/README.md` / `docs/index.md`（≤1 MiB），不进入 SDK 或会话状态。

  - **Kite 选型、平台与钉版（G36）**：桌面框架为专为 gax 打造、随 gax 协同迭代的 Kite（仓库 `https://github.com/amuluze/kite`，module `github.com/amuluze/kite`），基线 API **`v1.5.2`**（commit `7fd0890298d03c523080636992ff11b329ba9517`；壳层 import 路径 `github.com/amuluze/kite/app`，核心视图包 `github.com/amuluze/kite/ui`；`v1.4.0` 及更早的根包 `package kite` 布局不用于本基线）。2026-12-30 起模块钉版为 **`v1.5.3-0.20261230152923-4b631661e9a8`**（PR #45 合并提交 `4b631661e9a84c11eb90de2b2199b6f00e35e757`，已包含 K-CANVAS / K-IME / K-VET / K-BUILD，`go.mod` 无 `replace`）；2027-01-02 起钉版推进为 **`v1.5.4-0.20270101160347-d41d08522095`**（PR #46 合并提交 `d41d085220950032b773035e5d72b6161ebd3dee`，新增可选包 `github.com/amuluze/kite/ui/terminal`；Kite 自身 `go test ./...` 与文档门禁在 PR CI 通过）；同日再推进为 **`v1.5.4-0.20270102020459-a3324148f4e7`**（PR #48 合并提交 `a3324148f4e7587e4c094606fe6c81505cfc4727`，修复 `ui/terminal` 宽字符按格对齐与背景 / 下划线接缝；Kite 自身测试与文档门禁在 PR CI 通过）；再推进为 **`v1.5.4-0.20270102024340-fda262115afa`**（PR #49 合并提交 `fda262115afaf7089896fbde719d9240622a2065`，`ui/terminal` 渲染 `Dim` / `Italic`；Kite 自身测试与文档门禁在 PR CI 通过）；再推进为 **`v1.5.4-0.20270102035040-9334b319e8b2`**（PR #50 合并提交 `9334b319e8b26ffc4bfab42c723256add2f33c8f`，`ui/terminal` 默认格宽取等宽字体实测步进、宽于单元格的回退字形缩小画入；Kite 自身测试与文档门禁在 PR CI 通过）。Kite 纯 Go 无 cgo（`CGO_ENABLED=0` 可构建，直接依赖仅 `github.com/ebitengine/purego v0.11.1`），用 CoreGraphics/CoreText 绘制，许可证 Apache-2.0（`Copyright 2026 amuluze`）。Kite `go.mod` 声明 `go 1.25.0`，与 gax `go 1.26.0` 兼容。相对 `v1.5.1`，`v1.5.2` 的公开 API、G8 基线（1769）与框架运行时行为完全一致（0 新增、0 删除、0 签名变更），变更仅在内部 `soakprobe` 工具与文档，故本次基线上移不改变任何 gax 侧签名契约。协同迭代升级规则：只通过固定 tag 或固定 commit 钉版升级 Kite，升级时同步运行 Kite 自身 `CGO_ENABLED=0 go test ./...`、gax `go test ./internal/ui` 与 S8/S10 及 §8.3 验收；若 Kite API 变更引起行为/契约变化，按规则先在本仓库 G 表登记再同步修订文档。Kite 当前只支持桌面 macOS（`darwin && !ios`，macOS 12+；其他平台 `app` 编译为返回 `errUnsupported` 的桩）——gax 桌面首期目标即 macOS 12+ 原生窗口；Headless CLI（默认 `!desktop` 构建）不 import Kite，保持纯 Go 可跨平台编译。Kite `ui` 与 `app` 包均已核实 `CGO_ENABLED=0` 下可交叉编译到 Linux，因此 `internal/ui` 的无窗口逻辑测试可在非 macOS CI 上执行。
- **主线程与入口锁定（G36）**：桌面构建唯一入口文件为 `cmd/gax/desktop.go`（`//go:build desktop`），其 `init` 调 `runtime.LockOSThread()`（Headless 默认构建不含该文件，不锁主线程）。`runDesktop` 必须在初始 OS 主线程执行：先调 `a := app.NewApp()`——Kite `NewApp()` 在非主线程调用时仍返回非 nil 句柄，但内部记录 `initErr`，后续 `NewWindow`/`Run` 直接返回该错误且不触碰 AppKit；随后必须在 `a.Run()` 之前显式 `w, err := a.NewWindow(cfg, view)`（`cfg` 设 `Width:1180, Height:780, MinWidth:800, MinHeight:600, Resizable:true`、`TitleBarStyle: app.TitleBarHidden`），确认 `err == nil`（保证至少一个窗口已创建）后调用 `a.Run()` 阻塞进入 AppKit 主循环。`TitleBarHidden` 隐藏标题栏背景与文字、内容延伸至窗口顶部但保留系统原生红绿灯，自绘标题栏容器用 `.WindowDrag()` 并给红绿灯留安全区（见 `design/desktop.md` §5.2）；`cmd/gax/trafficlights_darwin.go` 在初始主线程与首个 UI tick 通过 purego 调用 AppKit `standardWindowButton` 将系统红绿灯垂直对齐到 44pt 标题栏中线，非 macOS 为空实现（仍为原生控件，不绘制假红绿灯）。Kite 视图函数 `view` **只在 `NewWindow` 时运行一次**，后续更新全部由 `ui.Signal`/`ui.Memo`/`Effect`/`Bind` 驱动，重绘由 `ui` 引擎管理，不存在每帧重跑整棵视图的渲染模式。`main.go`（无标签，只含 `main`）、`cli.go`（无标签，纯 Headless `runHeadless`）与互斥的 `entry_headless.go`（`!desktop`）/ `desktop.go`（`desktop`）保证同一构建只有一个 `entry` 实现且 `main` 不重定义；`internal/ui` 不带 build 标签、只 import `github.com/amuluze/kite/ui`、只由 `desktop.go` 引用（窗口句柄/`*ui.Engine` 由 `desktop.go` 传入）。窗口/页面可变状态与所有 `ui.Signal.Set/Update` 只在窗口 UI（主）线程读写：Kite `Signal` 是普通结构体字段加进程级响应式构建上下文，**本身非线程安全**；在 `Node.Draw`/`DrawOver` 回调内调用 `Signal.Set` 会直接 panic（绘制回调内只能 `Peek()` 读值并在外部更新后调节点 `Repaint()`）。
- **关窗、保留后台与退出（Kite `OnShouldClose` / `Quit` 契约）**：`app.Config.OnShouldClose` 在主线程执行，拦截用户关闭按钮、`Cmd+W` 与 Kite 标准菜单 `DefaultMainMenu` 的 `Quit`（Kite 默认菜单 Quit 尊重 `OnShouldClose`），返回 `false` 取消关闭；该回调内**禁止调用 `w.Close()`**（会重入/绕过）。用户关闭仍有接纳交接或活动 Run 的窗口时路由到与 §8.1 多会话退出一致的确认流程（后台保留运行 vs 全部停止并退出）。`TerminateAfterLastWindowClosed` 显式设为指向 `false` 的 `*bool`（Kite 默认是 `true` 关最后一个窗口即退出），配合 `OnLastWindowClosed` 与 `OnReopen` 由 gax 显式决定「后台保留 + Dock 重开恢复窗口」或「确认后退出」。程序内调用 `w.Close()` 会绕过 `OnShouldClose`（仅限已完成确认/清理后调用）；`App.Quit()` 在 AppKit 事件循环未运行时可能直接终止进程而不执行 Go `defer`（Kite 源码注释明确警告），因此**会话 `Close`、草稿落盘与资源回收必须在调用 `a.Quit()` 之前完成**，绝不依赖退出 defer。打包可用 Kite CLI 的 `.app` 组装/签名流程；`kite build` 已在 PR #45 交付 **K-BUILD**（`-tags` 透传如 `desktop`）。本机 ad-hoc `.app` 打包与严格验签已通过（见批次 §3.3.3），Developer ID 正式签名与公证分发仍未执行。
- **跨线程投递唯一走 `w.Engine().Post` + `internal/ui` 的 `uiDelivery`（G36）**：后台 goroutine（`Observer.Subscribe` 事件泵、PTY 读取与终端网格更新循环、`Catalog.TestConnection` 异步任务、命令/后台任务回调）**不得直接读写 `ui.Signal`、UI 页面状态或 `internal/term` 正被读取的共享网格（须经快照拷贝），也不得把 `*ui.Node` / `*ui.Engine` 跨 goroutine 传递持有**。Kite 提供窗口私有队列 `(*ui.Engine).Post(fn func()) bool`（`w.Engine()` 获取）：任意 goroutine 可安全调用、永不内联执行 `fn`、只唤醒本窗口的 pump。注意两个 Kite 源码事实：①全局 `ui.Post` 是**进程级共享队列**，会被任意窗口的 `Engine.DrainPosted` 排空——因此窗口绑定回调**禁用 `ui.Post`**，只用目标窗口 `w.Engine().Post`（或该窗口 `ui.Context.Post`）；②Kite `Engine.Post` 底层是无界 FIFO slice，**没有队列上限 `PostLimit`**，只在 `Engine` 已关闭（`Engine.Close` 或窗口关闭）或 `fn == nil` 时返回 `false`，Kite 也**没有内建 `PostLatest` slot**。为此 gax 在 `internal/ui` 实现 `uiDelivery` 门面（纯适配层，只用公开 `Engine.Post`）：
  - **可替换的幂等完整快照**（流式预览已累积文本快照、终端完整网格视图快照）：走 `uiDelivery.PostLatest(slot, snapshot)`。`slot` 在视图创建时一次性预注册（每视图固定少量 slot，绝不每事件新建）。`uiDelivery` 内部用互斥锁为每 slot 维护 `latest` 与 `scheduled`：写入时替换 `latest`，仅当 `scheduled == false` 时置 `true` 并调用一次 `engine.Post(flush)`——因此每个 slot 在 Kite 无界队列中**最多只有 1 个待执行闭包**，天然合并突发刷新。`flush` 在窗口 UI 线程执行，取出最新 `snapshot`、清 `scheduled` 后一次性应用到 Signal/绑定（若执行期间又有新值进入且 `!scheduled` 则再排一次，保证不丢最新态）。视图销毁时在主线程调 `Release()` 释放全部 slot（置 disposed 并清空 `latest`），迟到闭包执行时发现已释放或 `viewEpoch` 不匹配直接 no-op。**只传当前完整最新状态，绝不传增量 delta 或终态/新建/审批建立等不可丢转换。**
  - **不可丢状态转换**（Run 状态变更、`RunResult` 终态、审批请求建立/撤销、错误态、`Gap` 重同步信号）：走 `uiDelivery.Post(fn)`（内部直调 `engine.Post(fn)`），**必须检查 `bool` 返回值**。按 Kite 语义返回 `false` 意味着 `Engine` 已关闭/正在关闭：后台泵直接退出并关闭订阅，不再往死队列重投；若 `false` 发生在视图生命周期标记尚未结束的异常时序，置 `resyncNeeded` 原子标记，并在重进视图或下一次有效投递时重新拉取 `Observer.Snapshot` + `HistoryPage` 全量恢复。同一窗口 FIFO 不代表渲染版本就是会话游标。
  - **连续游标与渲染版本分离（G44）**：事件泵按连续 `Seq` 消费，记录每段覆盖区间；状态转换必须依序应用，跨度只允许合并相邻同块预览，遇审批、工具边界、错误、终态或重同步先封口旧段，禁止后段覆盖屏障前的 slot。可将旧段最终值随屏障有序提交，再开启新段。流块各自比较 `MessageEvent.Version`，终端按独立网格版本去旧；两者都不能推进会话恢复基线，不能因较新的预览先画就跳过旧审批或终态。缺号暂停增量，只有同绑定的完整会话快照可重置恢复基线，再从其游标连续订阅；旧代闭包不得复活已终结流块。
- **应用线程不做阻塞调用（G36）**：Kite 应用/窗口主线程回调（按钮、快捷键、`OnShouldClose`、输入框事件）只做纯 UI Signal 更新与任务派发；所有可能等待信箱、磁盘 fsync 或网络的公开方法（`Submit`、`CancelAdmission`、`Abort`、`Respond`、`Flush`、`History.Export`、`Jobs.ResolveUnknown`、`Navigate`/`Branch`/`Fork`、`Inbox.SaveDraft`、`History.Compact`、`Close`、`Config` 变更、`Catalog` 的 `View`/`Reload`/`Save*`/`Remove*`/`Impact`/`TestConnection`）以及 `Subscribe` 阻塞读取，一律放到 **worker goroutine** 用带有限超时的 `ctx` 执行，完成后通过上述 `uiDelivery` 方法把不可变结果（字符串、计数、布尔、错误摘要）投递回窗口 UI 线程更新 loading/按钮/chip。每个 `sessionId` 的事件泵 goroutine 把事件先转为剥离 `Opaque` 的不可变展示副本再投递（与 `go-kernel.md` §6 一致），终端中文 IME 组合态处理见架构 §6.5 的 K-IME 契约。
- **Kite 协同迭代工程门禁（K-IME / K-CANVAS / K-VET / K-BUILD；K-SOAK 已关闭）**：Kite 与 gax 一起迭代，但契约必须区分「已在 Kite 基线源码核实的 API」与「需协同补齐的 Kite 交付物」。除 §6.5 的 K-IME、K-CANVAS 与上条的 K-BUILD 外，本节记录未关闭硬门禁 K-VET 与已关闭项 K-SOAK：①**K-VET（`kite vet` 静态检查）**：PR #45 前 Kite `cmd/kite` 只有 `build / dmg / notarize / icon`，无 `vet`；现已随 PR #45 交付 `vet` 子命令（`go run github.com/amuluze/kite/cmd/kite vet ./internal/ui`），静态拦截：未检查的 `Engine.Post`/`Context.Post` 返回值、后台 goroutine 函数体中未包在 `Post` 闭包内的 `Signal.Set/Update`、跨 goroutine 传递 `*ui.Node`/`*ui.Engine`、`Draw`/`DrawOver` 内的 `Signal.Set/Update`、对窗口状态使用进程级 `ui.Post`。K-VET 已通过（`kite vet: ok`，见批次 §3.3.3），仍不得以普通 `go vet` 替代（`go vet ./...` 每批必跑）。②**K-SOAK（Kite 交互长时稳定性闭合，已关闭 2026-12-30）**：Kite 上游 `soakprobe -mode interactive`（25 动作/s 混合输入）2026-12-28 首跑在 `wall=1919.6s` 以 `SIGSEGV` 失败，根因定位为 `internal/tools/soakprobe` 的 `rusageInfoV4` 只镜像 80 字节而 `proc_pid_rusage`（`RUSAGE_INFO_V4`）写入 296 字节导致越界写堆（并非 `lruCache`）；上游 296 字节镜像补全与回归测试 `TestSampleProcDoesNotOverflowStruct` 自 `v1.5.0` 起在树内，`v1.5.1`/`v1.5.2`（commit `7fd0890298d03c523080636992ff11b329ba9517`）均沿用该修复，`v1.5.2` 另收录接入 P1–P4 且开启 Metal 的 2h 交互 soak 补跑 `通过`；2026-12-29 按原参数 2h 复跑 `通过`（`SOAK_VERDICT ok=true`、`wall=7299.5s`），该协同交付项关闭。gax 桌面自身的 2 小时混合负载 soak（1 万条消息会话 + 100 文本增量/s + 终端 30 次/s 刷新）仍属批次 2 实现验收项（当前状态 `未执行`），不得以 Kite 复跑结果替代。

- **观察对象绑定**：每个窗口视图绑定 `sessionId + instance + viewEpoch`。每次切换标签、关闭重开标签、Navigate 后观察同一 Session 的新状态，视图比较 `Stamp` 与递增的 `viewEpoch`（切换标签递增视图自己的代次），`A → B → A` 时第一次 A 的迟到事件因 `viewEpoch` 不匹配被丢弃。会话句柄本身不因焦点变化重定向。`Snapshot.View`、`Page.View` 与 `Event.Stamp.View` 共用 `session.ViewID{Instance, PathEpoch, Generation, Leaf, Revision}`；宿主 `viewEpoch` 不能替代它。正文与快照只在同一冻结视图拼接，追加后旧页可继续读原前缀，但与新快照不符须重新对齐；事件按 Seq 推进，切叶、换代或换实例不得复用旧正文。
- **快照 + 游标订阅**：进入会话先取 `Snapshot`（含游标 `Cursor`），再用 `Subscribe(ctx, cursor)` 订阅增量；事件流仅按屏障内同一内容块合并文本增量（节流合并相邻 delta，不合并工具边界与终态）。订阅返回 `Gap` / `Stale` 或实例变更时，重新取 `Snapshot` + `HistoryPage` 补齐正文，不清空草稿、不重新提交未确认输入。历史节点列表（Branch / Fork 选择）用 `HistoryPage` 全树分页，条目带子节点数（>1 即分支点）与是否在当前叶路径上。
- **事件与预览恢复（G64、G71）**：每个编码事件 ≤256 KiB，超限在原 `Seq` 用 `EventReference` 替代正文，保留原种类和可用的 EntryID、`ReferenceEvent.RequestID`，按同一视图 `HistoryEntry` 补正文或重取完整快照定位对应请求，不能静默截断、另占序号或跳过屏障。断流、截断等未完成预览在同实例 `Snapshot.FailedStreams` 恢复，下一 Run、导航或关闭清除，不写历史，重开不可恢复。
- **草稿与输入展示**：输入框只渲染当前草稿；模型输入持久接纳后只清除本次提交版本的草稿（比较草稿修订号，迟到回执不清掉用户刚打的新字）；未确认前不伪造用户气泡，用户气泡由 `history/message` 事件生成。未提交 Steer 显示在「待发摘要」区（支持撤回）；`staged` 暂存项单独一区显示，按稳定 InputID 支持编辑（取出为新草稿）、移除、重新提交（新 `PromptID`）。不提供「暂停/恢复队列」按钮。 待取回区按 `Snapshot.Restores` 展示，确认合并或转暂存才调 `ResolveRestore`；超时、修订冲突重读并保留本地编辑。只读视图标明绑定与缺失目录，禁用执行和修改入口。

- **会话窗口显示与剪贴板（v4.11）**：未投递输入气泡按 `Receipt.InputID` 与历史去重，已写入历史的不再渲染；用户气泡附件标签只读 `Blob` 元数据，不加载字节、不生成缩略图；消息列「复制」只写系统剪贴板（`Engine.WriteClipboardText`），不改会话；消息列键盘滚动与提交后粘底跟随属宿主视图行为，不改变会话状态；图片预览只读本会话可见引用（`OpenAttachment`），关闭或切换标签释放流。剪贴板图片粘贴仅 macOS 宿主通过 `AppOptions.ReadClipboardImage` 提供（AppKit `generalPasteboard` 取 `NSImage` 转 PNG），文本剪贴板优先；其他平台不声称支持图片粘贴。
- **新会话附件与工作区（v4.11）**：输入区附件须先 `PutAttachment` 成功才写入草稿引用；新会话首次添加图片即打开当前工作区会话并把草稿与图片路径交给其 composer，不自动提交；无工作区或打开失败时保留草稿与待附加图片路径（可逐项移除），确认添加工作区后自动打开会话并保留草稿与附件，不自动发送。
- **多会话与关闭**：多会话可各自有活动 Run，后台会话只刷新侧栏/标签状态点与 chip，不拉取全量流式绘制。关闭仍有接纳交接或活动 Run 的标签弹确认，提供「在后台保留运行」（关闭视图，会话继续活在 Runtime 中，可通过侧栏重新打开）或「停止并释放」（按 `Snapshot.Admitting` 定向 `CancelAdmission`，接纳已赢则查回执定向 `Abort`，再 `Close`）。退出应用时停止接纳新会话，列出接纳中输入、活动 Run、运行中与归属未决作业，保存草稿；保存失败可重试 `Flush` 或另作 `rescue`，不得把导出当保存成功，按用户选择「全部停止并退出」或「取消退出」，并行 `Close` 各会话，总清理截止不短于单会话清理超时（`go-kernel.md` §5.4，默认 10s），超时项显示未确认中断原因。

### 8.2 窗口组成与状态映射

保留的视觉骨架（具体几何、token 与文案见 `DESIGN.md` 与 `design/desktop.md`）：标题栏（标签与状态点、终端 rail 开关、主题、设置）、左侧工作区与会话侧栏、中央主卡片（消息流 + 工具卡 + 审批卡 + 输入窗口）、底部可隐藏状态条、右侧终端 rail。

- 精简核心状态映射：`Snapshot.State`（`idle/running/waiting/stopping/closed`）+ `Snapshot.LastRun`（`completed/failed/stopped`）+ 工具卡状态 + 是否有待审批 `Questions` 共同决定界面呈现：运行中 / 等待确认（有待答审批）/ 等待后台命令（`waiting`）/ 正在停止 / 已停止（`LastRun=stopped`）/ 已中断（异常停止原因）/ 已完成（`LastRun=completed`）/ 失败（`LastRun=failed`）。单工具失败或 `unknown` 只影响该工具卡，不把整个会话染成失败。稿面 `pg-waiting`（等待审批）对应 `State==running && len(Questions)>0`；`State==waiting` 只指等待后台命令，两者不得共用同一路由。
- 会话树操作入口：精简核心用**会话菜单 / 命令面板 / 工具卡或消息上下文动作**提供「从此处编辑（Navigate）」「在新会话分支（Branch）」「分叉副本（Fork）」，弹出通用列表选择`HistoryItem` 允许的节点（按操作能力过滤，令牌失效则重取）（若需要专门树选择弹层视觉，先按 `DESIGN.md` §8.1 补稿登记后实现；在补稿前用系统/通用列表弹窗承载）。所有树操作遇活动 Run 时按契约提示先停止，不静默杀任务。导航携带所见 View 与草稿修订，非空冲突明确选择保留、转暂存或覆盖，不用返回候选静默替换编辑框。
- 会话窗口展示：读取分组、已完成思考行、用户气泡附件标签、未投递输入气泡、本地命令输出卡与续跑说明行、输入区内联补全与图片预览按 `design/desktop.md` §5.3–§5.5 呈现；其中思考行只在当前窗口保留，`@file` 仅纯文本路径，图片粘贴仅 macOS 宿主。
- 上下文压缩入口：输入窗口上下文行悬停浮层或菜单提供「立即压缩上下文」，压缩中显示进度状态（Hook/模型摘要耗时可见，独立摘要目标展示 `Snapshot.SummaryTargetID`，手动操作按 `Snapshot.CompactID` 定向取消，等待有限作业时不可发起）。
- 「继续请求」入口：错误卡在 `LastRun=failed` 且原因可安全续接（`output_truncated`、`run_budget`、`no_progress` 或流中断，且历史无未配对 `Call`）时显示，点击提交 `Submit(Continue=true)`，不重做已落盘工具、不追加用户消息。
- 会话窗口键盘与复制：消息列可点击聚焦，`End` 跳到最新并重新启用粘底跟随，`Home` 到顶，`PageUp/PageDown` 按视口翻页，`Up/Down` 按行步入并关闭跟随；提交（Prompt / Steer / Continue）重新启用跟随；输入框保持自身键位；已终结助手正文提供「复制」，写剪贴板成功显示「已复制」、无后端显示「复制失败」。

### 8.3 性能与体验验收目标（目标值，非实测结果）

在真实 macOS 设备记录硬件、系统与缩放后测量：视口 1180×780（60 Hz）与最小 800×600；1 万条混合消息会话中前台每秒 100 个文本增量合并输入、用户终端每秒 30 次屏幕刷新持续 60 秒。目标：主线程单帧工作 p95 ≤ 16.7 ms，输入到可见反馈 p95 ≤ 50 ms，**纯终端刷新引起的聊天列布局次数为 0**，收起终端 rail 后用户进程输出继续被消费不阻塞。另验中文 IME 组词优先（Enter 选字不触发发送）、键盘焦点回退、明暗双主题、28×28 命中区域、减少动效与基本读屏标签。无窗口预检可用 Kite `ui.NewTester(view, w, h)` 驱动真实布局/事件并以 `Tester.ViewRuns()`/`Remakes()` 等诊断计数辅助验证「终端刷新不重跑聊天列视图绑定」，但性能数值与截图仍以真实 macOS 窗口实测为准；无渲染/真机环境时按「不可验证」如实记录，不以 Headless 测试冒充界面验收。K-IME 与 K-CANVAS 已随 Kite 钉版交付；中文 IME 人工交互与终端 30 次/s 刷新性能项仍记 `未执行`。

## 9. 实施顺序与可重放验收

### 9.1 批次原则

实施顺序与每批范围见 [batches.md](batches.md)：共 3 个批次——**批次 1（内核、持久化与双 Shell 后端闭环 + Headless CLI）→ 批次 2（Kite 桌面会话与终端 rail 宿主）→ 批次 3（按需接入生态扩展与更多协议）**。精简核心把压缩、树分支与进程内扩展端口纳入核心契约，避免后期返工拆改数据结构；外部 MCP、子代理、RPC 明确作为扩展适配器而非内核前提。 外层批次不变，先经准备阶段 0 冻结契约；批次 1 按 1A（Memory + demo、Prompt、RunResult、settled、Close）→ 1B（Steer、停止、审批、观察与元数据意图）→ 1C（文件、恢复、树与分页）→ 1D（工具、Shell 与作业）→ 1E（真实模型、重试、压缩与 Catalog）→ 1F（扩展与 CLI）推进。

### 9.2 可重放行为验证场景

S 场景和 K01–K63 的整体状态须按验收点拆分：1A/1B 内存子项、1C 文件会话、1D 工具/Shell/作业、1E 模型/目录/重试/压缩与 1F 扩展/Headless CLI 子集已通过重放（精确子项与测试文件见 [实现批次 §2.2](batches.md)、[§2.3](batches.md)、[§2.4](batches.md)、[§2.5](batches.md) 与 [§2.6](batches.md)），整行包含的真实工具/Shell/真实模型/全排列断电/桌面部分仍为 `未执行`。涉及磁盘的完整 S 场景目标仍是在普通模式固定临时数据根、工作区、显式离线可重放 `model.ProviderBinding`（支持用测试屏障精确暂停在指定流增量或错误点）、可控文件工具副作用与 `journal` 手动时钟驱动同一场景；竞态顺序用屏障同步，不用 `sleep` 猜时序。归一化随机 ID、时间戳、临时路径与相邻文本分片后断言关键事件偏序、历史条目、文件副作用与输入终态。

| 验收场景 | 必须观察到的事实 |
|---|---|
| S1 空闲 Prompt 与运行中 Steer | 空闲 `Prompt` 启动 Run；运行中 `Prompt` 明确拒绝；运行中发 3 条 `Steer` 在当前流或工具批次安全边界只认领交付一次，顺序不变，写入历史各一次，最终只一个 Run 终态与一个 `settled` ；草稿修订不匹配不清新字，Gap 后快照恢复排队、认领、流块与配置；单条与含认领的总量分别在 256 KiB/4 MiB 边界和超限一字节时验证，超限不动来源；卡住 Pending CAS 无接纳，超时后按回执找回；接纳后、日志追加后、同步后清 Pending 前分别崩溃，按 InputID 对账，未入史仅暂存一次，同名 PromptID 不误删；成功偏序为持久接纳 → Committed → Durable → Delivered → RunResult → settled，摘要和失败不冒充交付；首条无 RunID 时 `Admitting` 可见，分别在派发前、Pending CAS 在途、接纳后定向取消，观察来源未动、成功项只转暂存一次且零 Run、`ErrConflict` 后定向停止；转存失败保留证据，Close/Ctrl+C 不漏停 |
| S2 停止取回与认领竞态 | 分别卡在认领申请前、回包未读、提交前与提交后；停止先赢则无历史和发送，提交先赢不退回。取消先到或 Loop 退出无孤儿认领；并发停止只用首个策略，旧句柄不能取消新 Run，等待中停止不能被唤醒。`Interrupt` 转暂存，`Withdraw` 得 `OutcomeWithdrawn` 与持久批次；丢应答重开仍在，冲突保留，确认合并或转暂存只消费一次，重投新 `PromptID`；提交后停止但尚未成功请求时不报 Delivered；命令与 Continue 不清模型文本来源；卡住命令后停止、换 Run、切叶或关闭，迟到 `NextPrompt` 不进入后继，过期交接持久暂存，斜杠文本不递归执行，关闭后不启动 |
| S3 审批与迟到应答 | 新会话缺省 `yolo` 且无前置启用/确认步骤，三档两两不同：注册一个 `Effect=Write` 工具，无强制下限时 `yolo` 与 `write` 自动允许、`always-ask` 需确认；硬拒绝（如 `.env` 禁读）在任何模式（含 `yolo`）均生效；`write` 模式下 `bash`（`exec`）触发审批，拒绝返回 `ResultDenied` 但 Run 可继续；超时/停止后迟到 `Respond` 无效；`Interactive=false` 时需确认的调用直接拒绝不放行；Hook 故障不改变审批结果；两会话同路径别名写互斥，未知读阻写，等待资源可取消；低于显式下限改选报冲突；`approval_floor: always-ask` 或项目 `approval_mode` 收紧仍约束新会话；目录替换后的可写 Resume 报 `ErrWorkspaceChanged` 且须重新绑定 |
| S4 工具乱序完成、崩溃与顺序投影 | A（慢写）、B（快写）、C 并发，B 先完成先落盘，模型历史投影仍为声明序 A→B→C；批次中途插入 `meta_change`、`note` 与 `advance=false` 旁路记录后投影仍为声明序且不拒发；在 B 已 Sync 且 A 未完成时模拟进程崩溃重开：B 的真实结果被保留不被覆盖或标为 `unknown`，只有缺失项被补合成结果且**全部**为 `status=unknown, synthetic=true`（无论是否写过 `exec_start`，不合成 `canceled/denied`），修复后第二次打开字节、条目数与 `Revision` 完全不变 ；卡住声明 Sync 无写入，卡住结果 Sync 无下次请求，失败显示保存错误且不重放，越过副作用起点失联不记未执行；核实说明定向追加、重复 ID 不重写、原 unknown 不变、投影不可见，副本仅随目标携带说明；迟到真实证据只追加定向私有 `late_evidence`，不改槽、不算核实；同长度同时间戳换内容、父目录替换在发布前检测到即拒绝，覆盖留可恢复基线与拟写证据，最后窗口竞态无法判定则报 `unknown` |
| S5a 写后断流与重试停止 | 上一批工具已完成、下一 Turn 流中途断开：不自动重放工具；退避或限流重试中发 `Abort`，退避与在途流立即终止，迟到增量不进入新 Run 正文，已知 Attempt 用量不重复累计；`MaxAttempts=1` 下可安全重放仍可由上层按预算重试，`Replayable=false` 不重试，`ErrorContextOverflow` 仅安全时压缩重试一次；`Submit(Continue=true)` 续跑不追加用户消息、不重做已落盘工具 ；旧代审批和流事件不得修改新 Run；用缩小预算分别触及 Turn、Generate（含重试与摘要）、未知用量预占上限和连续三批无进展，区分 run_budget 与 no_progress，等待不消耗、唤醒不重置 |
| S5b 输出截断与半截工具调用 | 分别注入无调用、完整调用、完整与半截混合的 `StopLength`；均仅见未完成预览、`failed(output_truncated)`，零声明、槽、审批、副作用与补造结果，仅显式 `Continue` 从原历史续跑；同实例 Gap 从 FailedStreams 恢复，下一 Run、导航或重开不复活 |
| S6 最小压缩与上下文切换模型 | 长会话超阈值或手动 `Compact` 生成一条新 `compaction` 记录，旧 JSONL 记录未删除，新投影工具组完整且字节确实缩短；摘要期间 `Abort` 或摘要失败不写空压缩、不隐式重启已停止任务；压缩无收益不写记录；切换模型后重编码历史且剥离旧模型 `Opaque`，私有 `Opaque` 在同一精确目标重开后仍可恢复且不出现于普通事件正文 ；附件仅可读请求内引用，拒绝 rawBlob 与跨会话读取，取消后旧流与再次打开均失效；空闲手动压缩互斥 Run 与树操作，等待态拒绝，调用超时不取消；匹配 ID 或 Close 能取消，旧 ID 不伤后继；连续两次压缩第二次含上次摘要且覆盖单调推进，未交付输入和 note 不被覆盖，摘要溢出不递归；独立摘要目标换代零发送；工具图片从 `payload.images` 重开可用，仅最终可见图片可读，Artifacts 不能借权，协议不支持时发送前失败 |
| S7 会话树 Navigate / Branch / Fork 与旧路径作业 | `U1→A1→U2→A2` 下按当前 View 和草稿修订对 U2 `Navigate` 返回候选 U2 且不新建会话；纯 `Navigate` 前后逻辑 `Revision` 与 `Written/Synced` 不变、`pathEpoch` +1，重开后选叶与 `Revision` 初值（已验证前缀非 Header 条目数）正确；用存储屏障卡住 `Navigate` 的 `SaveMeta` 时 C 不阻塞（查询与 `Respond` 正常），期间并发 `Navigate` 报 `Busy`、启动新 Run 的 `Submit` 回执 `Rejected(nav_in_progress)`、`SaveDraft` 报 `Busy`，调用方超时离开后释放屏障仍保证内存叶与 `state.json` 一致；按刷新后的切点 `Branch` U2 新建会话、源句柄不变；`Fork` 定点与整树复制正确；切叶后旧路径后台 Shell 完成只写 `advance=false` 旁路结果与通知，**不唤醒当前新分支**；活动 Run 未停止时 `Navigate` 报 `Busy` ；切到首条前空根重开不复活旧分支；三操作拒绝非法切点（含批中 note），追加不扰分页，换代或切叶旧令牌失效；Replace 后 SaveMeta 前崩溃仍按锚恢复，脏副本留存；只读重开 Written=Verified、Synced=0 表示未知，拦住租约内 Sync 不发布可写、无副作用，失败不假报同步；副本不继承工作区启用实体；已存审批选择按 G31 规则复制；同 Revision 切叶使旧 Cut 失效，草稿三个决策与附件重开一致，缺选择、修订冲突或 CAS 失败叶与草稿均不变；只读前后夹入追加、选叶与 Replace，不混代，连续三次竞态报 `ErrReadConflict`，稳定损坏不重试；脏尾仅从新副本剔除 |
| S8 双 Shell 独立与后台 Shell 去重 | Agent 在持久 Shell 改 `cd`/环境变量不影响桌面用户 PTY，反之亦然；Agent `Close` 或停止 Run 不杀用户终端；`bash` 超时转后台时该槽以 `ResultOK` 终结并给出 `JobID`；有限后台作业完成只记录一次（接管/通知交错不重复），结果写成 `note(modelVisible, source=job_result)` 而非 `toolResult`，唤醒后下一次 `Generate` 的 `History` 通过完整配对与 Provider 编码；会话 `idle` 时不因后台完成自动发起模型请求，Run 处于 `waiting` 时能唤醒续跑，Run 仍在 `running` 时完成的作业结果以 `advance=true` 进入下一 Turn 的 `History`，`waiting` 期间提交的 Steer 立即以新 Turn 交付、不等作业；作业状态变化与终态各发一次 `jobs` 事件且终态不重复，`Snapshot.Jobs` 与 `Jobs().List` 一致；收起终端 rail 后 PTY 持续输出不卡死，重开屏幕一致，Shell 崩溃不偷偷重发上条命令；G16 协议与所有权：由受控旧管道写端在 END 后持有管道，前台仍在收敛窗口内返回，不等 EOF；前台超时转后台后旧 Shell 不再接收新前台命令，新前台 Shell 以最后同步 `cwd` 就绪，但冲突命令须待旧作业退出释放工作区门且工具结果如实说明环境变量未迁移，旧后台任务最终按真实退出码与输出只记录一次；超时 `terminate` 与用户 `Abort` 回收可核实的受管测试进程组且不重发上条命令；显式后台命令不占用持久前台 Shell ；K27 受控旧写端跨 25ms 写出不串入下一命令，不依赖后代存活；停止后同路径新 Run 不接管旧作业；K04 以旧作业退出后才放行冲突命令为准；有限后台到 30 分钟回收，不自动转服务。`mode=service` 在 yolo 仍逐次询问，策略拒绝或非交互均不启动；确认后并发写须复核指纹，服务不阻止结束、不唤醒、不注入，取消与 Close 回收。结果分别在构建中与最后一次请求在途到达，重建或进入下一 Turn，不能空耗或提前结束；摘要、失败和重试动作不消费，只有包含它的成功主请求消费，旧作业旁路始终指向 OriginLeaf；分别在前台每条命令、后台和服务启动前后及终态同步前中断，`starting` 未同步不启动、`running` 未同步不执行；看护收到 EOF 尝试清理，PID 复用不误杀。重开无终态展示 `JobUnknown`，禁止冲突、归档、删除和重绑，不接管、不唤醒；只读不能核销，人工核实记录持久后才解禁，旧输出游标可见 From 与 Truncated |
| S9 进程内扩展端口隔离与配置信任 | 注册自定义 `Tool`（走同一审批入口）、自定义 `ProviderBinding`、`Command`（本地命令零模型调用完成）与 `SkillSource`；`BeforeRequest`/`AfterTool` 超时与 panic 被隔离且不泄露敏感参数，`OnEvent` 慢消费不阻塞会话；损坏 `models.yml` 报具体错误不伪装空列表；只注入自定义 `Store` 未给 `MetaStore/BlobStore` 明确报 `Unsupported` ；耗尽 Run、作业、输出、收口、Blob 与隔离名额时不越限，回调超时未退出不还额，控制与收口可用；长历史换页淘汰正文仍可回读，热回执淘汰后同 ID 不重做、不同内容仍冲突，旧认领回收；换路由、停止和关闭并发时受管实例最后归还才关闭一次，借用实例不关闭；缓存淘汰后按位置读范围、按冻结视图与 ID 补回含 InputID 和 At 的历史，错误代次拒绝；`OfflineDemo` 自动内存装配，冲突选项在用户 I/O 前拒绝 |
| S10 双入口与导入图门禁 | Headless CLI 与（批次 2）Kite 桌面跑同一 SDK 完成「读代码→改文件→跑测试→解释失败再修复→重开续聊」；默认构建（无 `desktop` tag）`go list -deps` 不含 `github.com/amuluze/kite`、`internal/ui`、窗口绑定与用户 PTY 视图包；入口文件按 `main.go`/`cli.go`（无标签）+ `entry_headless.go`（`!desktop`）/`desktop.go`（`desktop`）互斥组织无 `main` 重定义，`desktop.go` 在主线程 `LockOSThread` 后依次 `app.NewApp()` → `NewWindow`（检查 error）→ `a.Run()`，`internal/ui` 无标签、只 import `kite/ui` 且仅被 `desktop.go` 引用；桌面构建 `CGO_ENABLED=0 go build -tags desktop ./cmd/gax` 通过，并运行 K-VET 门禁 `go run github.com/amuluze/kite/cmd/kite vet ./internal/ui` 通过（无未检查 `Engine.Post`/`Context.Post` 返回值、无后台直写 `Signal`、无跨 goroutine 传 `*ui.Node`/`*ui.Engine`、无 `Draw` 内 `Set`、无窗口状态误用进程级 `ui.Post`；K-VET 交付前该项状态为 `未执行`）；后台 goroutine 投递经目标窗口 `w.Engine().Post` 上的 `uiDelivery` 在窗口 UI 线程执行，`PostLatest` 合并槽不用于不可丢终态转换，会话事件按连续 `Seq` 校验，预览和终端分别按块与网格版本去旧；发布验收另须满足 K-BUILD 打包；K-SOAK 已于 Kite `v1.5.2` 关闭（上游 `soakprobe` 采样缓冲区越界修复自 `v1.5.0` 起在树内，原参数 2h 复跑 `通过`），gax 桌面 2 小时混合负载 soak 仍按批次 2 验收执行 ；交错投递新预览、PTY 网格和较早审批、终态，转换无遗漏，Gap 仅靠完整会话快照恢复；跨 View 混页拒绝，超 256 KiB 事件按原 Seq 引用补齐；`gax chat --resume <id>` 验证审批/拒绝、取回转暂存与确认合并、列举/取消作业、取消压缩和退出码 0/1/2/130，Print 无交互不代答；引用事件按 RequestID 找回审批，重开 CLI 无前置授权步骤，接纳中 Ctrl+C、核实未知作业与 `/flush` 走对应窄接口 |
| S11 会话目录、配置信任与资源发现 | `Runtime.List` 只读 `MetaStore` 即给出侧栏与归档页所需 `CWD / Title / EntryCount / CreatedAt`（不打开日志）；`Archive` / `Delete` 语义与 `ErrBusy` 边界成立，删除后本会话 `blobs/` 一并清理；项目配置只能收紧审批（把 `yolo` 降为 `write` 生效、试图放宽硬拒绝被拒）；用户层与项目层 `approval_mode` 作为未存选择会话的默认档位且项目层只能收紧，`OpenOptions.ApprovalMode` 优先于已存选择与默认、低于下限时打开报 `ErrConflict` 且不创建会话，`Runtime.SetDefaultApprovalMode` 原子写入用户层且不改已打开会话；损坏 `config.yml` / `models.yml` 报具体文件与行号不伪装空配置；`.env` 默认禁读且 `read` 不能绕过；Skill 同名冲突按项目 > 用户 > 内置裁决并记录来源；目录丢失仍按 ID 只读查看，无修复与执行；错绑可写返回 `ErrWorkspaceChanged`，重绑需关闭、确认与旧值匹配，重读策略并回落审批默认；跨进程只读句柄和独立附件流均阻止删除；三个存储端口中途失败后墓碑阻止重开且重试清净；未挂接对象在线固定，离线回收仅删不可达对象；路径别名、grep、glob 不泄漏敏感文件，Agent 的启动变量与凭据变量均清除；独立三端创建和复制各步失败不进 List 与 Impact，删除清净后墓碑仍阻止复用；ListMeta 只返 ready 摘要，按 ID 恢复；对象校验、文件同步、发布、目录同步任一失败均无持久引用。卡住前序日志或 Meta 意图时 Flush 不提前成功，后续追加不拖延已捕获前缀；分享脱敏、私有备份一致、抢救标明内存尾与缺项，均不假报源已保存 |
| S12 模型目录管理、配置恢复与连接测试 | `Runtime.Providers()` 完成服务商/模型 CRUD 与全局默认设置并原子写 `models.yml`（`0600`），非移除写 `expectedRevision` 错误或写前检测到外部手改返回冲突且不覆盖；写入损坏 `models.yml` 后 `View` 给出带行号的 `LoadError`、写方法全部拒绝且原文件字节不变，`Reload` 在修复后恢复；停用或删除命中全局默认时默认原子清空留空、会话已存选择不自动替换，确认弹窗用 `Impact` 统计含未打开会话的去重引用数且 CAS 过期时刷新重确认；会话 `SetModel`/`SetApprovalMode` 落盘生效后重开恢复该选择（`OpenOptions.Model` 显式覆盖优先；`OpenOptions.ApprovalMode` 新建落盘、恢复仅本次生效），`Navigate` 不改选择；连接测试在缺密钥/停用/无模型时不发任何请求（`InvokedProvider=false`），正常测试 `Request` 不含任何目标会话历史与工具调用（`ToolChoice=none`、`MaxAttempts=1`）且测试前后目标会话 `history.jsonl`、用量与事件流零变化，失败原因不泄漏密钥原文；`Catalog` 修改服务商 Endpoint 后新请求解析新实例并立即用新绑定，在途请求持旧实例完成 ；跨进程改选使引用等量换人时旧令牌删除失败；交错草稿、选叶、配置写不互相覆盖，前写失败不污染独立后写，结果不明先核盘；注册协议可列举和实例化，snake_case 往返且 MaxOutput 到达请求，离线 demo 不访问磁盘、凭据或真实路由；同名换地址、协议、凭据来源或删后重建时不自动转发历史，旧目标重试不能越过，新请求按新绑定复核；连接测试不改变会话选择；注入与工厂绑定分别制造模型、地址、协议、凭据来源和代次不符及 demo 覆盖，测试和正式请求均拒绝；有效测试、发送与重试用同一实际绑定解析凭据，换代剥离旧 Opaque，公开错误不可解包出密钥或原始响应 |

每条验收记录包含：`场景编号 + 平台/配置 + 期望行为 + 实际结果 + 差异原因 + 证据链接/输出 + 状态（未执行/通过/失败/不可验证）`。
