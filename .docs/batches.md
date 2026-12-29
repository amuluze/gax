# gax 实现批次拆分 v2.3（精简核心）

> 依据：[架构设计 v4.3（精简核心基线）](architecture.md) 与 [Go 内核设计 v2.3](go-kernel.md)。本文只规定**落地顺序与每批可验收边界**，不改变行为契约。本文取代 v3.1 的 6 批次计划（历史版本可从 git 查阅）。**v2.3 修订（2026-12-29）**：仅同步依据版本引用与依赖图口径（`agent → internal/tools → internal/shell`），批次范围、顺序与验收边界不变。

## 0. 拆分原则

1. **先跑通会话与终端内核，再套桌面壳。** 批次 1 交付 Headless CLI 与全部核心后端（含双 Shell 后端与进程内扩展端口）；批次 2 交付 Viva 桌面窗口与终端 rail。两个阶段共用同一 `sdk` 和同一 Loop，不写两套执行逻辑。
2. **核心契约一次定型，避免后期拆数据。** 精简核心包含 `Steer` 与停止取回、会话树（JSONL 父链 + Navigate/Branch/Fork）、最小压缩、三档审批与四类进程内扩展端口。它们进入批次 1 的数据模型与接口，不在后期重做存储格式。
3. **外部生态作为扩展适配器后续接入。** MCP、子代理 `task`、会话模式扩展、OAuth、OpenAI Responses 等其他协议、RPC 都不是核心批次的前置；它们的接法已在 `architecture.md` §7.3 指定，后期按优先级独立排期，不预先承诺固定大版本。
4. **每批固定四项产物**：范围（对应架构章节 + K/S 项）、明确不做、设计稿映射（说明稿内未改文案的差异）、退出证据（可重放测试与真机记录，状态 `未执行 / 通过 / 失败 / 不可验证`）。无证据不得标通过。

## 1. 批次总览

| 批次 | 目标 | 核心交付 | 明确不包含（去向） | 退出证据 |
|---|---|---|---|---|
| **批次 1** | 会话、双 Shell 与扩展端口的 Headless 闭环 | `sdk` 装配与三存储端口 + `Runtime.List/Archive/Delete/OpenSessions`；会话协调者 + 主 Loop + `Prompt/Steer/Abort/Continue` + `Inbox`；JSONL 树 + 选叶元数据（`Meta.Leaf` 权威）+ Blob + 重开修复；会话树 `Navigate/Branch/Fork`（内核 API）；模型端口 + Anthropic Messages + OpenAI Chat Completions 兼容 + 离线 Provider + `Thinking` + `MaxAttempts`；6 个内置工具 + 三档审批 + 有限退避恢复；最小压缩（手动 + 阈值/溢出，Turn 安全边界）；Agent 持久 bash + 后台 Shell 作业（`waiting` 唤醒/去重/`note` 结果条目）；四类进程内扩展端口 + Skill 只读发现 + `skill://` 读取；Headless CLI（`print` 单轮/非交互执行与 `chat` 多轮交互）；默认无 `desktop` 标签构建与导入图门禁 | Viva 窗口与用户终端 rail 界面（批次 2）；用户 PTY 界面联测（K04 桌面部分批次 2）；OpenAI Responses/Gemini 等更多 Provider、OAuth、MCP、子代理、RPC、会话模式扩展（批次 3 按需扩展适配器） | K01–K09（K04 后端部分）通过；S1–S4、S5a、S5b、S6–S11（Headless 部分）通过；CLI 在真实临时仓库完成「读代码→改文件→跑测试→解释失败再修复→重开续聊」；`go vet`、`go test -race`、JSONL/投影 fuzz 无失败；默认构建依赖树无 Viva |
| **批次 2** | Viva 桌面会话与终端 rail 宿主 | `//go:build desktop` 桌面入口；窗口壳（标题栏/侧栏工作区与会话/标签/状态条）；消息流、工具卡（展开/diff/`unknown` 核实说明）、错误卡与「继续请求」；输入窗口（草稿隔离、Steer 待发与撤回、停止与停止取回、暂存编辑/移除/新 ID 重发、上下文百分比与浮层、手动压缩入口与进度）；审批请求卡与首次启用确认；模型选择器与模型设置（`models.yml` 服务商/模型/环境变量密钥状态/读取失败错误态）、常规/终端/快捷键/归档会话/关于设置；命令面板（复用 `Command` 与 Skill 索引）；会话树操作入口（会话菜单/命令面板/节点列表承载 Navigate/Branch/Fork，需专用弹层视觉先补稿）；后台 Shell 状态与终止入口；多会话各自独立 Run、后台保留与关闭/退出两阶段流程；`internal/term` 用户 login shell PTY + 屏幕仿真 + 终端 rail 绘制与键盘/IME/剪贴板交互 | 专用图形分支树编辑器页；后台作业独立大面板（首批用会话内入口查看）；子代理/Agent Hub、Ask 通用表单、独立差异审阅页；MCP/扩展设置页 | K04 桌面用户终端部分、S8、S10 全部通过；`architecture.md` §8.3 性能与体验目标与 §9.2 相关场景的真机测量记录（1180×780 与 800×600、明暗主题、中文 IME、1 万条消息 + 100 增量/s + 终端 30 次/s 刷新下纯终端聊天重排 0 次）；真机视觉截图对照 `DESIGN.md` 与 `.pen/gax.ax`（按本文与 DESIGN §8.3 的改稿差异口径核对）；默认构建仍不链 Viva |
| **批次 3** | 按需扩展适配器（可独立插队，无先后强依赖） | 以下每一项都是独立的纵向扩展包，单独评估、单独补验收：①更多 `model.Provider` 协议（OpenAI Responses、Gemini 等）与对应 `Opaque` 编码测试；②`AuthResolver` 的系统凭据库 / OAuth 实现；③MCP Host 适配器（远端工具映射为 `tool.Registration` 注入 Registry）；④`task` 子代理进程内工具（基于 `Runtime.Open` 独立子会话）；⑤Plan 等会话模式扩展包（`Hooks.BeforeRequest` + 工具 `Selection`）；⑥会话树图形选择弹层（先补稿）；⑦RPC 宿主适配器（包装 `session.Session` 窄接口） | 重新把外部扩展桥、daemon 或第二套执行循环塞进内核；未经契约修订直接往 Loop 里加私有通道 | 每个扩展项独立给出：进程内接口实现测试 + 对应端到端场景 +（有 UI 时）补稿与真机验收；证明内核未因接入该扩展而出现反向依赖或第二套循环 |

## 2. 批次 1 详细拆解（建议施工顺序）

批次 1 虽不做 Viva 窗口，内部仍按从底到上的顺序分四步交付，每步都有可跑证据，避免一次性写完再联调：

### 2.1 第 1 步：值类型、存储与历史树底座（无模型）

- 建 `sdk/message`、`sdk/journal`（`Store / MetaStore / BlobStore` 接口与 `journal.NewMemory()`、文件实现、`.lease` 锁、`Generation/Offset` 条件写与 `Replace` 原子发布、`Store.Delete` / `MetaStore.DeleteMeta` / `ListMeta(filter)`、按会话隔离的 `BlobStore`）、`internal/history`（树索引、切点校验、`Navigate/Branch/Fork` 复制逻辑、`go-kernel.md` §7.2 投影纯函数：先过滤、再按 `batchId` 归组 + `ordinal` 重排）。
- 建 `sdk` 的 `Clock / IDGen` 与内存/文件装配校验（显式 `Store` 缺 `Meta/Blobs` 报 `ErrUnsupported`）。
- 存储按扁平布局 `~/.gax/sessions/<session-id>/` 实现；`Meta` 写 `CWD / Title / EntryCount / CreatedAt`。
- 整理 `go.mod`：基线已清空为仅 `module` 与 `go` 指令（无 v3.1 遗留的 `// indirect` 占位依赖）；按真实 import 补直接依赖并生成 `go.sum`。
- **提前跑出证据**：K06 中存储/树/代次/双写者部分先过（含 Navigate 到中间叶与空根后重开、`Meta.Leaf` 为权威）；投影 fuzz 覆盖乱序 `toolResult`、缺项拒绝、`compaction` 覆盖、旁路记录过滤与批次中途插入 `meta_change` / `note` 的情形。

### 2.2 第 2 步：模型端口、工具端口、审批与双 Shell 后端

- 实现 `sdk/model` 内置两个真实适配器（Anthropic Messages、OpenAI Chat Completions 兼容，均支持 `Thinking` 参数映射、`MaxAttempts` 自检、`Opaque` 编码与 env `AuthResolver`）与离线可编程 Provider（支持脚本化 `Delta/Final/Error` 与屏障阻塞）。
- 实现 `sdk/tool`、`internal/tools`（`read / write / edit / glob / grep` + `bash` 工具适配）与审批裁决器（三档语义按架构 §6.2：`write`＝读写自动、执行需确认；硬拒绝含 `.env` 默认禁读；`Interactive=false` 失败关闭；超时与一次性 `Respond`）。工具冲突按 3×3 资源规则实现。`edit` 先交付 `replace` 精确替换，再交付 `patch` 二选一配置。
- 实现 `internal/shell`（持久 bash 协议帧、cwd 同步、超时转后台或终止、退出状态丢失提示、不自动重发）与 `internal/jobs`（后台 Shell 进程表、`JobID+completionSeq` 去重、`originLeaf` 绑定、输出游标与取消）。超时转后台时该槽立即以 `ResultOK` 终结并给出 `JobID`；作业结果写 `note(modelVisible, source=job_result)` 条目，不写 `toolResult`。`internal/shell` 的并发路径在 G16 spike 裁决前不实现。
- **提前跑出证据**：工具参数 JSON 保真测试；审批拒绝与迟到应答测试（S3）；真实临时目录中 `edit` 写前版本复核与冲突拒绝；持久 Shell 改 `cd` 跨调用保留、Shell 崩溃不偷偷重跑命令。

### 2.3 第 3 步：会话协调者、主 Loop、压缩与四类扩展端口

- 实现 `internal/coding`（C 串行信箱 + 优先级控制槽、`claimID` 认领/提交/释放、暂存持久化、Run 状态机与 `Snapshot.LastRun`、事件环与无缝订阅、`WaitRun / WaitForSettled`、`Inbox`（`CancelInput / RemoveStaged / SaveDraft`）、`Input.Continue` 续跑、事件载荷具体类型、两阶段释放）与 `internal/agent`（L 内层 Turn/Attempt 循环、Steer 边界认领合并、请求快照构建与发送前复核、`askCoordinator` 可取消等待、调用 `internal/prompt` 纯函数）。L 在 Run 内常驻，让出或终结时退出并由 C 重启。
- 实现 `internal/ai` 有限预算退避恢复（预算账本与重试独占、每次调用 `MaxAttempts=1`、`Retry-After`、用户取消优先、`ErrorContextOverflow` 转压缩、不盲目重放）与 `internal/compact`（最小压缩切点、摘要请求、缩短校验与 `compaction` 追加、无收益不写；手动与自动统一走 Turn 安全边界，不复用 `Abort(Interrupt)`）。
- 实现进程内扩展运行器（`tool` 合并与 Selection、`model.Provider` 合并与 `models.yml` 内置工厂实例化、`extension.Command` 在 worker 执行且空闲/运行中都可提交、`NextPrompt` 按状态选 `Prompt`/`Steer`、`SkillSource` 与文件 Skill 目录发现 + `skill://` 只读资源解析、`Hooks` 3 点位超时/panic 隔离与 `OnEvent` 异步有界队列）。
- **提前跑出证据**：K01、K02、K03、K05、K07、K08、K09 全过；S1–S4、S5a、S5b、S6、S7、S9、S11 用内存 Store 与文件 Store 各跑一遍通过。

### 2.4 第 4 步：Headless CLI 与双入口收口

- `cmd/gax` 默认构建（不带标签）：
  - `gax print "任务"`：非交互执行，默认 `Interactive=false` 走失败关闭审批，可显式传 `--approval-mode` 与 `--yolo`（明确警告）；流式输出助手文本到 stdout，工具摘要到 stderr，支持 `--output-format json` 输出关键终态 JSON（事件流为内部 `Observer` 事件编码，不作为稳定外部 ABI 承诺）。
  - `gax chat`：多轮终端交互（简单行编辑/标准 stdin 读取，**不是自研全屏 TUI**），支持 `/exit`、斜杠 `Command`（运行中输入斜杠命令仍按本地命令处理）、运行中输入一行作为 `Steer`（明确提示当前为 `Steer`）、`Ctrl+C` 触发 `Abort(Interrupt)`（再按一次或命令 `/withdraw` 取回）、`/continue` 提交 `Submit(Continue=true)`。
  - `gax sessions list / show <id>`：只读打开 JSONL 会话打印摘要与历史，验证无需凭据打开历史；`gax sessions list` 走 `Runtime.List`（`MetaStore` 字段，不打开日志）。
- `go.mod` 整理已在第 1 步完成；本步只复核 `go.sum`（`desktop` 标签下的 `github.com/vivaui/viva v0.7.1` 随批次 2 加入，见 §3.1）。
- 退出证据：S10 的 Headless 部分与导入图门禁通过，CLI 对临时真实仓库完成端到端修复测试并保存验收记录（平台、模型、命令、期望、实际、状态）。

## 3. 批次 2 详细范围与稿件映射

### 3.1 批次 2 必须交付的界面闭环

1. **窗口壳与多会话**：本批在 `desktop` 标签构建下加入 `github.com/vivaui/viva v0.7.1` 并复核 `go.sum`；标题栏、侧栏工作区/会话列表与状态 chip、标签页、可隐藏底部状态条；新建/切换/归档/恢复归档/彻底删除（归档走 `Runtime.Archive`、彻底删除走 `Runtime.Delete`，仅限已归档且未被占用）；会话列表与归档页字段来自 `Runtime.List` / `MetaStore`（`CWD / Title / EntryCount / CreatedAt`）；「后台保留」后用 `Runtime.OpenSessions()` 找回句柄；工作区列表持久化在 `~/.gax/workspaces.json`（宿主状态，移除前用 `Runtime.List(CWD)` 展示关联会话）；关闭运行中标签区分「后台保留」与「停止并释放」；切换标签只换观察对象，不打断任何会话的 Run。不设全局单活动 Run 互斥。
2. **消息、工具与错误**：虚拟/复用列表或稳定 key 渲染消息；流式文本按 `turn/attempt/block` 暂存、最终消息原位替换；工具卡状态（运行中/完成/失败/未获许可/已取消/已跳过/执行结果待核实；「已跳过」= `ResultSkipped`，样式同「已取消」）、展开输出与 diff 块、`pg-tool-unknown` 核实说明追加；单工具失败不染红整轮；审批请求卡（最终参数摘要、允许/拒绝、超时或撤销禁用）；错误卡与「继续请求」（仅在可安全续接时显示，提交 `Submit(Continue=true)`）。状态路由按架构 §8.2：`pg-waiting` 对应 `State==running && len(Questions)>0`，`State==waiting` 只指等待后台命令。
3. **输入窗口与精简输入通道**：
   - 草稿经 `Inbox.SaveDraft` 独立保存到 `MetaStore`（防抖保存，`Submit` 只清已提交草稿修订）；
   - 空闲发送 `Prompt`，运行中发送固定为 `Steer`（底栏不再提供三通道切换器，只显示「调整方向 · 下一安全边界生效」提示）；
   - 待发摘要显示 Steer 条数、预览顺序与撤回（单条撤回走 `Inbox.CancelInput`）；停止后未投递项进入 `staged` 暂存列表（编辑取出为新草稿、`Inbox.RemoveStaged` 移除、带 `OriginPromptID` 重新提交生成新 `PromptID`）；停止圆钮（`Square`）与可选「停止并取回」动作明确区分。
   - 上下文百分比条与浮层（估算标估算、未知显示「—」）、浮层/菜单内「立即压缩」与压缩中状态。
4. **会话树入口**：在会话菜单与命令面板提供「从历史节点继续（Navigate）/ 在新会话分支（Branch）/ 复制分叉（Fork）」，先以通用列表弹窗选择用户消息节点（列表项显示时间、序号与首行摘要）；节点数据来自 `Observer.HistoryPage`（全树物理顺序，`Children > 1` 标分支点、`OnPath` 标当前路径）。若需要专门树弹层视觉，先按 `DESIGN.md` §8.1 补稿并登记 `pg-branch-picker` 再替换通用列表。活动 Run 未停止时按钮禁用并附原因提示（或点击后明确引导先停止）。
5. **模型与设置**：`models.yml` 服务商→模型两级管理（预设下拉、添加服务商 480、移除确认 400、缺密钥/空列表/读取失败错误态）、连接测试（不发送用户历史、不计入任务）、会话模型选择（下一次请求生效，不修改全局默认；缺凭据打开历史不受阻）、常规设置（主题/字号/状态条/审批模式默认全局值）、终端设置、快捷键表、归档会话与关于页。（服务商 / 模型目录读写、全局默认与连接测试的公开接口待内核 §8.2 G30 裁决）
6. **命令面板**：⌘K 打开，聚合窗口动作、`extension.Command`（含进程内扩展注册命令）与 Skill 索引项（选 Skill 动作把 `/skill:<name>` 或加载提示填入草稿，不直接发送）。
7. **终端 rail（用户 PTY）**：按工作区独立 login shell + PTY + `internal/term` 屏幕仿真与 VT 序列解析（引第三方成熟库须核对许可证并登记 `THIRD_PARTY_NOTICES`）、脏行绘制与宽字符对齐、`term-*` 四色板与行高 1.6、键盘/粘贴/IME 提交文本进 PTY（组词中 Enter 不发送给会话也不误触快捷键）、收起持续读字节、退出保留末屏与退出码和显式重启、终止确认不影响 Agent。

### 3.2 现有 38 页稿在精简核心中的映射（`.pen/gax.ax` 已同步精简文案）

`.pen/gax.ax` 已于 2026-12-29 完成精简改稿（稿/规范差异项 TC-01、TC-03、TC-06、TC-07 在 `DESIGN.md` §8.3 标 `fixed`）：输入底栏不再含通道选择 chip、`pg-queue` 为单 Steer 顺序列表 + 撤回、占位与待发预览文案统一为「调整方向」、数据目录说明去掉「检查点」。稿内 `state.pending` 字段值 `"channels"` 按约定保留作定位字段；`pg-waiting` 的 `state.run` 为 `running`（`waiting=approval`，与架构 §8.2 映射一致）；14 个 symbol（`DESIGN.md` §5.6）实现时按展开后的几何核对。**真机视觉验收仍属批次 2 未执行项**，不得把稿改通过当成真机验收通过。

| 稿分组 | 精简核心对应页 | 稿面同步状态与实现注意点 |
|---|---|---|
| `session`（20 页） | 20 页全部复用 | 单 Steer 文案与 `pg-queue` 有序撤回列表已入稿；`pg-queue` 弹窗高度因减少两个分组头自适应收紧（`width=480`、自适应高度不变）；审批下拉只渲染三档（`write` 默认，无 `always-ask-cached`）；「停止并取回」入口按 `DESIGN.md` TC-02 放在停止旁菜单项 |
| `rail`（3 页） | `pg-rail`、`pg-rail-exited`、`pg-narrow` 全部复用 | 输入底栏通道 chip 已移除、提示统一「⌘回车 投递调整方向」；真机需验证 PTY 仿真与中文 IME |
| `settings-general`（3 页） | `pg-settings`、`pg-settings-light`、`pg-settings-narrow` 复用 | 数据目录说明已去「检查点」；「审批模式」下拉选项固定三档 |
| `settings-model`（8 页） | 全部复用 | 稿内无「角色 / 回退」字样；接口类型下拉在实现时动态列已注册协议（首批 `OpenAI 兼容` / `Anthropic`），OAuth/凭据库入口不在首批提供 |
| `settings-other`（4 页） | 全部复用 | 快捷键行已改「发送 / 调整方向」，底部说明对齐「快捷键暂不可自定义」 |

## 4. 每批进入实现与标记完成的硬门槛

- 行为条款对应 K 项或 S 项有可重放测试与证据记录；状态只能是 `未执行 / 通过 / 失败 / 不可验证` 四者之一。未实现条款引用架构章节与所属批次/扩展项，不在代码里留空实现、静默默认或假成功。K08（会话目录、配置信任与资源发现）与 K09（写前版本复核与编辑协议）覆盖架构 §7.1、§7.4 与 §6.3 中此前没有 K/S 项的条款。
- 批次 1 与批次 2 每批都跑：`go vet ./...`、受影响包 `go test -race ./...`、JSONL 解码/切点/投影 fuzz、导入图门禁（默认构建 `go list -deps` 无 Viva / `internal/ui`；公开子包不依赖 `internal`）。
- 进程内扩展测试覆盖：未注册同名冲突拒绝、扩展 Hook 超时与 panic 隔离、自定义 Provider 违反 `MaxAttempts` 的契约测试、自定义 Tool 与内置 Tool 走同一审批记录的断言。
- 设计稿与实现的差异在 `DESIGN.md` §8.3 有状态（`open / decided / fixed / wontfix`）与证据；真机未跑的项目显式标「未完成（阻塞原因）」，不用源码检查替代截图验收。
