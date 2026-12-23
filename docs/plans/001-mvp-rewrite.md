# gax 重写方案：axiom → Go + Viva（motty 技术栈）

> 状态: v1 · 实施至 Phase 6（2026-12-21 完成），遗留项见 §8 末
> 最后更新: 2026-12-21
> 前置调研：motty 调研报告（2026-12-21）与 axiom 功能分析结论——可行但属全量重写；
> 本文档是可落地的实施方案：阶段、映射、验收、风险。
> 参考实现：axiom `/Users/amu/Desktop/github/axiom`（0.7.10，TS+Rust）；motty（Go+Viva）；Viva v0.7.1（proxy）。

---

## 1. 目标与非目标

**目标**
1. 用 Go + Viva（GPU 自绘、无 WebView）重写 axiom 的全部产品能力，产出单二进制桌面应用 `gax`。
2. 保留 axiom 的**行为契约**（消息模型、流式事件、工具协议、审批模型、持久化边界），换实现语言不换语义。
3. UI 参照 motty 的样式与布局语言重排（侧栏 + 工作区 + 底部状态栏、暗色暖灰阶梯、紧凑密度），在 axiom 的设计 token（青色 accent、13px 基准、8px 网格）上做适配——**不是逐像素复刻 axiom 的 React 布局**。
4. 消灭 TS↔Rust 双语言栈：137 个 Tauri IPC 命令、specta 绑定、双语言一致性审计（bash-policy/docs-path TS/Rust 对齐）整体消失。

**非目标（明确不做）**
- 不迁移 axiom 的 SQLite schema v24 历史数据（gax 从 v1 重新起步，提供只读导入工具为后续可选项）。
- 不复刻 `.ax` 画布的 DOM 精确投影管线（Phase 5 用 Viva gfx 重建，验收标准单独定义）。
- 不在重写期追加 axiom 没有的新能力。

## 2. 技术选型

| 项 | 选型 | 理由 |
|---|---|---|
| 语言/工具链 | Go 1.26（go.mod `go 1.26.0`，GOTOOLCHAIN=auto 自动拉取） | Viva 要求 1.26；motty 同栈 |
| UI 框架 | `github.com/vivaui/viva` **v0.7.1（proxy pin，不用 replace ../viva）** | go.sum 钉死版本，任何人可构建；API 漂移靠升级 go.mod 显式处理 |
| SQLite | `modernc.org/sqlite`（纯 Go，无 cgo） | motty 同款；交叉编译友好 |
| SSE/HTTP | `net/http` + 手写 SSE 解码 | 零新依赖；两个 provider 的流协议都很小 |
| 终端（Phase 3） | 移植 motty `internal/term`（Apache-2.0） | 2.2 万行成熟实现：kitty 协议/sixel/OSC 全套 |
| SSH（Phase 3） | 沿用 axiom 语义：系统 ssh ControlMaster + PTY；可选 motty sshconn | axiom 的用户信任级通道语义不变 |
| 浏览器 Rail（Phase 3） | 外部 Chromium + CDP（chromedp 或裸 WS） | axiom 原设计即外部子进程，语言无关 |
| 沙箱 | macOS seatbelt（sandbox-exec）profile 生成 + deny 日志归因 | OS 层机制，与语言无关；移植 axiom sandbox.rs 的 profile 形状 |
| 更新器（Phase 6） | Viva `update` 包 + minisign 双签（对齐 motty updatesign） | 比 axiom 现状（tauri-plugin-updater）更强 |
| 模块路径 | `github.com/amu/gax` | 本地优先；后续可 go mod edit 改 |

**Viva 直接复用清单**（免自研）：`components`（271 个 widget）、`markdown`（流式 chat 渲染）、`text`（编辑器引擎 + IME/拼音）、`code_editor`/`code_diff`/`code_merge`、`app` accessibility 节点、`update`、`headless`（无头测试）、`gfx`（画布/离屏光栅化，Phase 5 画布用）。

## 3. 包结构映射（axiom → gax；2026-12-21 定稿的初始映射）

当前包地图以 `AGENTS.md` 为准。实施中的落点差异：`internal/design` + `internal/ui/design` → `internal/canvas`；`internal/browser` → `internal/rails`；`internal/ui/terminal` → `internal/term` + `internal/ui/termview.go`；`internal/i18n` 未建。

| axiom（TS/Rust） | gax（Go） | 说明 |
|---|---|---|
| `src/agent/core`（messages/types/loop/snapshots/limits） | `internal/agent` | 消息模型、流事件、turn 循环、取消、限额 |
| `src/agent/transport` + Rust `model_http.rs` | `internal/provider` | Transport 接口 + openai-compatible / anthropic / demo 三实现 |
| `src/agent/tools` + Rust `workspace_command.rs`/`workspace_changes.rs` | `internal/tool` + `internal/workspace` | 工具协议、registry、审批门；工作区授权在 workspace 包 |
| Rust `sandbox.rs`（3888 行） | `internal/sandbox` | profile 生成、执行、deny 归因（macOS-only，fail-closed） |
| Rust `session_repository` + TS `persistence/` | `internal/store` | SQLite 会话/消息/Artifact；message codec 为 JSON |
| `src/agent/subagent`、`skills`、`context`、`prompt` | `internal/agent/*` 同包子包 | Phase 1 |
| xterm.js + Rust `terminal.rs` | motty term 移植 + `internal/ui/terminal` | Phase 3 |
| Rust `browser_session.rs`/`browser_locator.rs` | `internal/browser` | Phase 3（CDP） |
| `src/agent/design` + `src/components/design` + Rust `design_*` | `internal/design` + `internal/ui/design` | Phase 5（最重） |
| Tauri shell（137 commands、updater、dialog、single-instance） | Viva `app` + `update` + 原生对话框 | IPC 边界消失，同进程直调 |
| `src/i18n` | `internal/i18n`（对齐 Viva/motty i18n 形态） | Phase 6 |

## 4. 阶段计划

### Phase 0 — 可运行纵切（已完成，见 §8）

**范围**：单会话最小闭环——Viva 窗口（motty 风格布局）+ 流式 chat + 5 个工具（read/ls/grep/bash/write）+ 逐次审批 + seatbelt 沙箱 + SQLite 持久化 + demo transport（确定性脚本 provider，开发与测试用）+ headless CLI。

**验收（证据类型）**
| # | 验收 | 证据 | 判据 |
|---|---|---|---|
| A1 | agent loop：demo transport 完成一轮 tool_use → 工具执行 → 结果回灌 → stop | unit（`internal/agent` 测试） | 消息序列含 assistant(tool_use)+tool+assistant(stop)，事件流 start/delta/end 完整 |
| A2 | 取消：context cancel 后 loop 以 aborted 收口且不再发起新工具 | unit | stopReason=aborted，无 pending 工具执行 |
| A3 | 限额：maxTurns/maxToolCalls/maxDuration 硬停；token 软预算 75%/90% 注入提醒 | unit | 各自触发对应终止原因/提醒消息 |
| A4 | 工具大结果外置：>256KiB 写入 Artifact 存储，消息留 SHA-256 引用 | unit | store 中 message 仅存引用，artifact 文件存在且哈希一致 |
| A5 | 审批：write/bash 逐次审批，deny 产生 error 工具结果回灌模型；approve 一次一租约 | unit + headless live | deny 路径消息序列正确；headless 下 y/n 交互生效 |
| A6 | seatbelt：profile 生成 golden（deny default → allow 工作区/系统读 → 针对性 deny 凭据）；bash 在沙箱内执行，写工作区外被 deny 归因 | unit + live（macOS 实跑） | profile 文本快照一致；deny 行解析出 op+path |
| A7 | 工作区：敏感路径（~/.ssh、.env 等）deny；绝对路径出工作区拒绝；canonicalize 后校验 | unit | 拒绝清单逐项有断言 |
| A8 | 持久化：会话/消息 round-trip（codec 幂等）；重启恢复最近会话 | unit + live | store 测试 + headless 二次启动列出历史 |
| A9 | 窗口：Viva 窗口启动，motty 风格布局（左会话侧栏 / 中 chat 流 / 底 composer / 审批弹窗），暗色主题，中文输入可见 | live（实机窗口冒烟 + 截图） | 四区布局可见；demo transport 流式渲染 |
| A10 | `go vet ./... && go build ./... && go test ./...` 全绿 | CI 命令 | 零失败 |

**依赖起点**：go.mod 引入 viva v0.7.1 + modernc.org/sqlite。

### Phase 1 — Agent core 对齐 axiom 行为面

- 补齐：compaction（token+字节双预算软阈值 → Compaction Checkpoint，ToolCall/ToolResult 不可拆分）、stable prefix、context transform 管线、provider error 分类与 auto-retry、deferred tools（discover-gated）、apply_changes 批量写（≤32 互不重叠 + 失败回滚）、restore_trash、prompt 组装（system prompt layout + tools 摘要块）、subagent（explore/review，工具集 = 只读工厂 ∩ 父会话活跃工具）。
- 验收：对拍 axiom 的 `runAgentLoop.test.ts`/`toolExecution.test.ts` 语义清单（逐条映射成 Go 表驱动用例）；compaction 触发/恢复 unit；subagent 工具集交集 unit。
- 风险：axiom 测试 346 文件全量迁移不现实——按行为契约挑核心 60~80 条移植，其余靠 Phase 6 原生 E2E 兜底。

### Phase 2 — 持久化与恢复对齐

- schema v1 → 分支 lineage（branch/retry/continue）、checkpoint、runtime manifest、完整性校验恢复；Artifact 内容寻址存储与分支共享引用。
- 验收：迁移链（v1→vN）冒烟；分支树导航 unit；中断工具恢复（interrupted tool recovery）unit。
- 风险：axiom 的 schema v24 是 24 代迁移产物，gax 直接设计 v2 落到等价形态，不重放历史。

### Phase 3 — Rails：终端 / SSH / 浏览器

- 终端：移植 motty term（PTY、真彩、图片协议），用户通道语义（不审批、不沙箱、login shell）与 axiom 一致。
- SSH：主机注册表（fail-closed 损坏策略）+ ControlMaster；SFTP 目录浏览后置。
- 浏览器：Chromium allowlist（/Applications 已知 bundle）、隔离 profile、CDP 回环、screencast 增量帧 → Viva image_view；`ui_*` 工具（read 门 + write 逐次审批）接回工具协议。
- 验收：终端 live（PTY 实跑 vim/truecolor）；SSH live（连本机 sshd）；浏览器 live（dev server 页面快照 + 逐次审批导航）。

### Phase 4 — Provider 生产化

- openai-compatible / openai-responses / anthropic 三格式全参数（reasoning、cache_control、图片、deferred tools）；重排序探针；usage 统计与预算口径对齐 axiom（output+非缓存 input）。
- 验收：契约 fixtures 对拍 axiom `provider-parity-fixtures.json`（流事件序列逐条一致）；live 各一真实 provider。

### Phase 5 — 设计画布（.ax）

- `.ax` 解析器 Go 移植（先对拍 axiom `axParser` 的 round-trip 字节一致性测试）；Viva gfx 无限画布（pan/缩放/点选/页分组）；offscreen 光栅化导出 PNG；扫描验证像素统计管线重建。
- 验收：parser round-trip byte-for-byte 对拍 `internal/canvas/testdata/axiom.ax`；画布 live；导出 PNG 与 axiom 渲染并排人工评审（像素 parity 定义为「布局/字号/色彩 token 一致」而非逐像素相等——DOM 与 gfx 渲染器字形必有差异）。
- 风险：最高不确定性段。若 token 渲染保真不达标，降级方案：画布只做结构评审（框线/文字/标注），像素级验证走浏览器（保留外部 Chromium 渲染 HTML 投影管线）。

### Phase 6 — 产品化收尾

- 更新链（minisign 双签 + 拒绝降级 + Viva update 断点续传）、i18n（zh-CN 首发对齐 axiom locales）、无障碍（Viva accessnodes 全控件补标签）、原生 E2E（Viva headless/auto + macOS Accessibility）、DMG 签名公证（Developer ID）、Taskfile/CI。
- 验收：E2E 全绿；签名公证实跑；双主题对比度审计（对齐 axiom WCAG AA 口径）。

## 5. 关键设计决策

> 本节是行为契约的现居地。界面呈现的现行规范在 `DESIGN.md`；审批与沙箱的界面呈现自 2026-12-23 起已从设计与稿件移除，与下文第 2、5 条冲突，裁决前不改本节（`docs/design-gaps.md` DG-11、DG-14）。

1. **循环语义 1:1 保留**：`while(true)` turn 循环；stopReason ∈ stop/tool_use/length/error/aborted；事件双轨——transport 层 `ModelStreamEvent`（start/text_delta/thinking_*/tool_call_*/diagnostic/done/error）与 UI 投影层 `AssistantMessageEvent`（text_*/thinking_*/toolcall_* 带 contentIndex）；工具批执行到首个 `invalidatesPageState` 调用截断（其余 fail 掉并要求重新观测）。
2. **审批租约**：标准模式下写/bash 每次调用一张租约（工具执行上下文携带 `approvalLease` + `approvalSource`）；完全访问模式自动签发租约但**沙箱仍默认保留**（比 axiom 更保守：axiom 完全访问免沙箱，gax 把免沙箱做成显式二次确认）。
3. **seatbelt profile**：`(version 1)(deny default)` + last-match-wins；路径经 `-D NAME=VALUE` 参数化注入（免疫 profile 源码注入）；两层分级 sandboxSafe / networkRequired（网络层仍 deny 工作区外写与凭据读）；deny 归因走 `log stream --predicate 'sender == "Sandbox"'` 按进程组过滤，正则解析 `name(pid) deny(n) op path`。
4. **消息 codec**：gax v1 直接用带 schemaVersion 的 JSON（Go struct tag 定序），不做 axiom 的 TS 字典压缩；大结果外置（256KiB 阈值）语义保持。
5. **UI 布局（motty 参考 + axiom token 优化）**：
   - 结构：左窄侧栏（会话列表 + 工作区入口 + 设置齿轮）｜中央主区（chat 流式列，工具调用折叠卡片，diff 用 code_diff）｜底部 composer（多行 textarea + 模型选择 + 发送/停止）｜窗口底部细状态条（工作区名 · 模型 · token 预算 · 沙箱档位）。审批用模态弹窗（Viva alert_dialog）：diff 摘要 + Allow once / Deny。
   - 视觉：暗色默认（暖灰背景阶梯，取自 axiom tokens.css 数值），青色 accent `#14B8A6`，13px 基准，1px `$border-subtle` 分隔，动效仅状态过渡。亮色为对等主题。
   - 密度与信息层级按 motty 工作台语言（紧凑、分隔线层级、无大色块），组件形态用 Viva 现成 widget。
6. **fail-closed 原则贯穿**：沙箱不可用拒执行不回退宿主直跑；主机/工作区注册表损坏拒读写；provider 流中断按 error 收口不静默重放。

## 6. 里程碑

| 里程碑 | 内容 | 相对规模 |
|---|---|---|
| M0（Phase 0） | 可运行纵切 | ~8-10k LOC Go |
| M1（Phase 1+2） | core/持久化行为对齐 | ~25k |
| M2（Phase 3+4） | Rails + provider 生产化 | ~35k（含 term 移植） |
| M3（Phase 5） | 设计画布 | ~15k |
| M4（Phase 6） | 产品化 | ~10k + E2E |

## 7. 风险登记册

| 风险 | 等级 | 缓解 |
|---|---|---|
| Viva API 漂移（v0.x，单上游） | 高 | proxy pin v0.7.1；升级走显式 go.mod 变更 + 编译错误清单化；关键 UI 语义用 headless 测试钉住 |
| 画布像素保真不达标 | 高 | Phase 5 降级方案（结构评审 + 浏览器投影验证）已预置 |
| 346 个 axiom 测试无法全量迁移 | 中 | 契约测试精选移植 + 原生 E2E 兜底；每 Phase 验收表明确列证据类型 |
| seatbelt deny 归因的日志时序（~20ms 投递、短命进程丢失） | 中 | 对齐 axiom 实测参数：宽限期等待 + 进程组归属；归因失败标记 INCONCLUSIVE 而非误报 |
| 单人 bus factor（本仓库自身） | 中 | 每阶段验收表 + 本方案文档化，任何会话可续接 |

## 8. 实施记录

### Phase 0（2026-12-21 完成）

- 交付：`internal/{agent,provider,tool,workspace,sandbox,store,ui}` + `cmd/gax`（窗口模式默认，`-headless`/`-prompt` 走 CLI），约 5.5k 行 Go（不含测试）。
- 验收对照：A1–A8 unit 全绿（`go test ./...` 7 包）；A5/A6/A8 另有 live 面（CLI 审批、seatbelt 实跑 deny、会话重启读回 = `TestVerticalSlice`）；A9 窗口面 = `internal/ui` 三条 headless Driver 用例（布局渲染 / 审批弹窗允许 / 拒绝）+ 真窗口启动冒烟（存活并干净退出）。
- 偏离记录：①seatbelt 层无法按 IP 字面量 deny 云元数据地址（host 仅允许 * / localhost），元数据阻断移交宿主 egress 层（Phase 4，见 §5.3 注）；②deny 归因窗口固定 800ms + 读协程收尾上限 2s，归因缺失不判失败（对齐 axiom 实测时序参数）；③Phase 0 chat 工具卡在 run 结束后由消息序列重建，流式中仅占位——Phase 1 接 progress 流。
- 测试迁移：axiom 行为契约以 `internal/agent` 表驱动用例等价覆盖（A1–A5），非逐行移植。

### Phase 1（2026-12-21 完成）

- 交付（对齐 §Phase 1 清单）：
  - compaction：`internal/agent/context.go` —— token/字节双预算（`EvaluateContextBudget`）、字节/3 估算 + 最近可靠 usage 回推、ToolCall/ToolResult 不可拆分分组、turn 起点回退边界、结构化检查点（HEADINGS v5 + sha256）、80% 恢复水位断言（`CompactionProgressError` 阻断自动继续防循环）、`ProjectMessages` 投影（空 assistant 剔除、error/aborted 保留、拆组报错）。
  - turn 循环接线：预轮压缩（Summarizer 非 nil 时）、`ProjectMessages` 全轮生效、`TransportSummarizer`（单轮无工具摘要）。
  - stable prefix：`ModelRequest` 预留 `StablePrefix` 字段（P1 仅字段与字节估算排除语义，provider 侧缓存利用留 P4）。
  - prompt 管线：`internal/agent/prompt.go` —— 确定性分节组装（环境/工具摘要/行为规则），工具按名排序。
  - discover-gated：`internal/agent/deferred.go` —— 注册表校验（重名/空名/幂等键成对）、活动集 = 初始 ∪ 历史与 run 内成功结果 `AddedToolNames`；loop 按 `activeNames` 过滤注入。
  - apply_changes：`internal/tool/applychanges.go` —— ≤32 操作、单文件 1MiB/批 2MiB、patch/move CAS（sha256）、顺序依赖合法（patch→trash 同路径）、最终目标二义拒绝、apply 期失败逆序回滚、trash 入 `.gax-trash/`。
  - subagent：`internal/agent/subagent.go` —— 只读工厂（read/ls/grep/find）∩ 父活跃集、limitedRegistry 使写/delegate 对子不可见、explore 16 / review 24 轮、进度事件 sub/ 前缀转发；`internal/tool/subagent.go` delegate 工具（只读免审批）+ `cmd/gax` late-binding `runnerRef`。
  - 进度流：`RunProgress`（turn/tool/compact 事件）→ CLI 打印与 Viva 工具卡实时状态（`internal/ui` applyProgress 按调用 ID 匹配更新）。
- 验证：`go test ./...` 7 包全绿；`agent`/`ui` -race 通过；headless demo 冒烟（压缩器已启用路径）通过。
- 偏离记录：①axiom 的 byte 阈值默认 1.75MiB/硬 2MiB 对齐保留，token 窗口默认 200k（provider 侧 P4 按模型覆盖）；②stable prefix 的 provider 缓存利用（prompt cache key 排序）后移 P4，本期仅数据通路；③`delegate` 免审批（axiom 同为只读免批），子代理工具可见性由 limitedRegistry 硬隔离保证。

### Phase 2（2026-12-21 完成）

- 交付：
  - schema v1→v2 迁移链（`internal/store/store.go`）：lineage 列（parent_session_id/branch_kind/manifest）+ checkpoints 表；降级打开仍拒绝；`store/lineage_test.go` 以真实 v1 形状建库走迁移。
  - 分支（`store/lineage.go` + `agent/branch.go`）：`BranchSession` 前缀复制（seq 冲突拒写）、标题后缀「 · 分支/重试」、`SessionTree` 树展开（孤儿/环归位为根，对齐 flattenSessionTree）；`BranchHistoryPrefix`/`CanBranchThrough`/`RetryBoundaryFor`——**组完整性落在前缀内**（assistant 含未应答调用即拆组；tool 边界要求所属组 N/N 收齐），修正过程中发现的后视语义错误。
  - runtime manifest：`SaveManifest`/`LoadManifest`（损坏拒读）+ `ValidateManifest`（provider/model/workspace 漂移拒绝）；新会话创建即落 manifest；`gax -resume` 恢复路径校验。
  - 中断恢复（`agent/recover.go`）：`DetectPendingToolCalls` 找尾部悬空调用；idempotent 工具经 `IdempotencyKeyer`（入参派生 1–512 字节，生成失败降级 never）幂等重放；never 工具写失败结果提示人工核实；turn-aborted 标记（user-abort/time-limit，无采样轮不写）接入 loop。
  - checkpoint 落库：`SaveCheckpoint`（哈希入闸）+ `LatestCheckpoint`（读回校验，篡改拒绝）；`-resume` 打印恢复的检查点。
  - UI 侧栏：分支树 depth 缩进（`└`）+ 分支类型标记（⟳/⑂），数据源切 `SessionTree`。
- 验证：`go test ./...` 7 包全绿；`agent` -race 通过；live 冒烟——新会话落 manifest → `-resume` 续聊成功 → 换 workspace `-resume` 被 manifest 校验拒绝（fail-closed 实证）。
- 偏离记录：①axiom 的 session 树以 StoredAgentSession 全量载入，gax 按更新序 LIMIT 展开（语义等价，P6 大列表再分页）；②resume 未恢复 UI 会话分支操作入口（branch/retry 按钮），语义层已备（BranchSession/RetryBoundaryFor），交互入口随 P5 画布一起做。

### Phase 3a — 终端 Rail（2026-12-21 完成）

- 移植策略：motty Apache-2.0，其 `internal/term` 核心引擎（解析器/SGR/光标/滚动区/kitty·sixel·iterm 图形协议/OSC 133 命令块/搜索/选区/超链接，34 文件 ≈11.8k 行 + 上游测试 48 文件）自洽零内部依赖 → 按 LICENSE/NOTICE 随附复制为 `internal/term`（win32 输入文件与对应测试不移植：darwin 目标）。上游测试套件原样通过。
- PTY 会话（`internal/rails/termrail.go`）：creack/pty + login shell（`$SHELL -l`）、TERM=xterm-256color/COLORTERM=truecolor 强制、locale 缺省补齐、cwd=工作区、负进程组 SIGKILL 退出清理、Resize 同步引擎与 PTY、输出泵 → 引擎 → 重帧信号。
- 渲染面板（`internal/ui/termview.go`）：Viva `codeeditor.Canvas`（RoleTerminal：原生 IME preedit 覆盖光标格、纯文本键走 TextInsert、其余键走 KeyEvent）；单元格按同样式分组 `LabelRunsWithIdentity`（行 identity 用引擎 Row ID/Version，滚动仅重绘入视口行——与 motty 同一原语）；光标格反显、真彩/256 色/粗体/下划线/dim/背景色、滚轮回溯、状态行。
- 集成：chatPane 头部「终端」开关 → 右侧 420px rail（用户通道：不沙箱不审批）；窗口关闭 `defer stopRail()`。
- 验证：`go test ./...` **8 包**全绿（新增 rails）；rails live——真实 PTY 实跑 `echo`/`pwd`（cwd=工作区）、resize 断言、真彩 `printf '\033[38;2;255;0;0mRED'` 解析出 `(255,0,0)` TrueColor 单元、Close 后进程组退场；`ui` -race 通过；窗口冒烟存活。
- 偏离记录：①kitty 图形/sixel 的**渲染端**（图片位图上屏）后置——引擎已解析（image store 就绪），rail 面板 P3b/P5 接 `image_view` 上屏；②终端输入的键盘 focus 策略目前依赖画布点击聚焦，命令面板/快捷键路由随 P6 产品化；③模拟器格宽 0.6×字号为近似值，与 Viva MonoCellSize 实测校准随 P5 画布统一。

### Phase 3b — SSH Rail（2026-12-21 完成）

- 主机注册表（`internal/rails/sshhosts.go`）：`~/.gax/ssh-hosts.json`（0600，临时文件+rename 原子写）；损坏（JSON 非法/记录非法/重名）一律 `ErrRegistryCorrupt` 拒读拒开——fail-closed，不回退空集；CRUD（Add/Remove/List 名字序）。
- SSH 会话（`internal/rails/sshrail.go`）：系统 `ssh -tt` + ControlMaster（auto/600s persist，套接字 `~/.gax/cm/cm-<user@host:port>`，`%`→`%%` 转义；目录 0700 预建 + **路径 >100 字节显式报错**——unix 套接字 104 上限，ssh 只会远端报模糊错）；`EnsureMaster`（BatchMode 预热，SFTP/scp 后续复用）与 `MasterAlive` 探测；主机键确认留给系统 known_hosts——测试用 `StartSSHWithArgs` 隔离钩子，生产路径不弱化（实测本机旧键失效场景证明必要）。
- 引擎访问串行化：`Session.View(fn)`（会话锁内执行）——pump 写入/Resize/渲染/测试读全部经锁；Row 切片在锁内消费（跨 Write 失效）。`-race` 全绿。
- UI：rail 顶部 SSH 主机行（Select 已注册主机 + 连接 + 添加主机表单：名称/用户/主机/端口，保存即入注册表）；本地/SSH 共用 `openRail` 装配与输出泵；数据目录 `~/.gax`（路径短，满足套接字上限）。
- 验证：`go test ./...` 8 包全绿；`rails`/`ui` `-race -count=1` 通过；**live**——本机 sshd（Remote Login）真实连接：`echo ssh-live-$((6*7))` 远端展开 `ssh-live-42` 上屏、Close 后会话退场；无 sshd 环境自动 Skip。
- 偏离记录：①SFTP 目录浏览后置（计划即如此；ControlMaster 已就绪，复用即可）；②跳板机/ProxyJump 配置项后置（系统 ssh config 原生支持，注册表条目可后续加 `extraArgs`）。

### Phase 3c — 浏览器 Rail（2026-12-21 完成）

- 发现与启动（`internal/rails/browser.go`）：`GAX_BROWSER` 显式覆盖（不存在即 fail-closed，不静默回退）→ 平台候选表（Chromium/Chrome/Canary/Edge/Brave）；`--headless=new` + `--remote-debugging-port=0`（Chromium 自选端口写入 profile 的 `DevToolsActivePort`，读文件取端口——消灭预占端口 TOCTOU）；专用 profile `~/.gax/browser-profile`（0700）**每次启动重建**（顺带清 SingletonLock 陈锁）；独立进程组（Setpgid + TERM→KILL 清理，复用 terminal 的 procdump 助手）；从不传 `--remote-debugging-address` / `--no-sandbox`（`browserLaunchArgs` 纯函数 + 安全边界断言单测）。
- CDP 客户端（`internal/rails/cdp.go` + `browsersession.go`）：coder/websocket 页面级连接；请求-响应 pending 表 + 事件分发。三个实战坑全修并沉淀为代码注释：①websocket 默认读限 32KB，screencast base64 帧必炸 → `SetReadLimit(32MB)`；②帧 ACK 若用等响应的 Call（读循环内）= 自己等自己死锁 → `Notify` 只写不等；③CDP `sessionId` 是整数不是字符串（JSON 类型错误静默吞帧——探针计数器定位）。
- Screencast：`Page.startScreencast`（jpeg q62/1600×1200/逐帧）+ 每帧 ACK；jpeg 解码 → RGBA → `gfx.Bitmap`（新 ID/Version 供纹理失效），`Wake` 通道驱动重绘；frameNavigated/titleChanged 跟踪 URL/标题。
- 导航（`fixupURL`）：`://` scheme 检测（`localhost:3000` 不误判）、data/about/mailto 白名单原样、localhost/环回补 http、含点域名补 https、裸词不动（留给搜索引擎阶段）；Back/Forward 走 `Page.getNavigationHistory`+`navigateToHistoryEntry`；Stop= `Page.stopLoading`。
- UI（`internal/ui/browserview.go` + app 面板）：顶栏「浏览器」开关；导航行 ←→✕ + 地址框 + 前往/⟳；`ui.Scroll + ui.Image` 原生滚动显示位图；状态行显示 URL（rune 截断）。
- 验证：`go test ./...` 9 包全绿（新增 gfxutil）；rails/ui `-race -count=1` 通过；**live**（本机 Chromium，无浏览器 Skip）——启动→data: 红页导航→screencast 帧上屏（位图尺寸>0）→Close 进程组清理；启动参数安全边界断言；合成 jpeg 解码；URL 规范化表驱动。窗口冒烟存活。
- 偏离记录：①指针/键盘透传页面（点击坐标映射、wheel dispatch、insertText）后置 P6——Viva 命中坐标需事件 pass 全局指针位置，本期不放假实现；rail 位图可用 Scroll 滚动查看；②screencast 帧只做视口替换，不做长页拼接（axiom 同为视口帧）；③fit 缩放后置（MVP 原始像素）。

### Phase 4 — Provider 生产化（2026-12-21 完成）

- **Profile 解析对拍**（`internal/provider/profile.go|profile_decode.go`）：axiom `providerProfile.ts` 的 Go 逐字移植——schema v1..v5 迁移链（v2 secret namespace 迁移、v3/v4 补 `imageInput=catalog`、v5 显式声明 + 版本门禁）、三态声明 fail-closed、`minimax`→`generic-anthropic-compatible` 降级、legacy kind 迁移、demo 固定契约（**不带声明字段**，`ImageInput` omitempty）、secret 前缀迁移（anthropic/minimax 旧前缀）、规范化重校验逐字段比对。16 个 provider 定义（含 auth kind/defaultSecretId/required/legacyPrefixes/capabilities）机械提取自 `generatedProviderData.ts`。
  **验证：axiom `provider-parity-fixtures.json` 26/26 黄金夹具全过**（`testdata/` 复制 + `profile_fixtures_test.go` 按条对拍 profile/迁移标记/secret 迁移三元组；错误夹具只断言失败，文案跨语言不比）。
- **API key 解析链**（`apikeys.go`）：`GAX_API_KEY` 全局覆盖 → 厂商专属变量（OPENAI/ANTHROPIC/ZHIPU/DEEPSEEK/MOONSHOT/GEMINI），空白值跳过；缺失报 `ErrNoAPIKeyEnv` 并列出全部尝试变量 + 各厂商设置提示（`-api-key-env` 指定变量仍优先）。
- **模型目录**（`models.go`）：按模型 ID 前缀（大小写不敏感）查窗口/输出上限——Anthropic 200k、GPT-4.1 1M、GLM-5 200k、DeepSeek 128k、Kimi-K2 256k 等 21 条；未命中默认 200k/8192；main.go 把目录窗口写进 `ContextPolicy.ContextWindow`（turn 循环预算与 manifest 一致）并传 `MaxOutputTokens`。
- **限流退避**（`retry.go`）：`WithRetries` 包装 transport——连接期错误 + **流首事件前**的 429/5xx/网络瞬态可重试（3 次、0.5s 起全抖动指数、8s 封顶、`Retry-After` 头优先且 60s 封顶）；首事件已交付即不可重放（部分输出已落地，直接透传——对齐 axiom 断流语义）；401/400/404 快速失败。SSE 层错误格式统一 `provider: status <code> [retry-after=N]: body`（重试判定契约）。
- **验证**：`go test ./...` 9 包全绿；provider/agent `-race -count=1` 通过；live——无 key 环境报错带全链提示；机器 env 旧 key 走真实请求 401 **单次快速失败不重试**；demo 冒烟正常。
- 偏离记录：①openai-responses 独立格式后置（openai-compatible 覆盖 chat completions；responses API 待真实需求）；②reasoning/cache_control 深参数与重排序探针待 P6（传输骨架已就绪）；③profile 持久化（profiles 表）后置——解析器已就绪，等 UI 设置页。

### Phase 5a — .ax 解析器（2026-12-21 完成）

- **保序 JSON 值模型**（`internal/canvas/json.go`）：decoder token walk 构造 `axObj/axArr` 保序结构（Go map 丢键序）；数字统一 float64（对齐 `JSON.parse` 语义，`"1.50"→1.5`）。
- **JS 兼容编码**（`jsfmt.go`）：`jsNumber` 按 ECMAScript `Number::toString` 自渲染（指数切换点 21/-7 与 Go `'g'` 不同）；`jsString` 按 `JSON.stringify` 转义（控制字符短形式、**不转义** `<>&/` 与非 ASCII、U+2028/2029 原样——抹平 Go encoding/json 的 HTML 转义差异）。
- **幂等序列化**（`ax.go` + `emit.go`）：顶层 `ax/name/tokens/components/symbols(空省)/pages`；`KEY_ORDER` 50 键 + 文件序殿后；**只重排一层**——slot/children/body 递归重排，props/gradient/shadow 等**嵌套值保持文件序**（`.pen` 实测字节依赖此行为，多递归一层即失败）；页走 `AX_PAGE_KEYS`（tree 恒末位）；2 空格缩进 + 尾换行。
- **轻校验**：版本头/major≤1 fail-closed、顶层键、页键、节点 kind 白名单、pages 非空（完整九条硬规则诊断随画布视图补齐——axParser.ts 共 1432 行）。
- **验证**：`parse→serialize` 与 `internal/canvas/testdata/axiom.ax`（2.1MB，55k 行，现版写盘器产物）**逐字节一致** + 二次序列化幂等；`internal/canvas/testdata/axiom-website.ax` 是更早写盘器存的（页键序 group 在 layout 前，归一化必改键序）→ 归入稳定性语料（parse→serialize→parse 稳定 + 输出 canonical 形态断言）；9 个手写模式夹具同；JS 数字/字符串编码语义锚点表驱动；6 条有害输入拒绝。`go test ./...` 10 包全绿，canvas `-race` 通过。
- 偏离记录：①完整校验诊断（九条硬规则、带节点路径）随 P5b 画布视图补齐；②孤立代理项经 Go decoder 已替换 U+FFFD（well-formed 差异，.ax 实测无此内容）；③website 稿重写盘后（axiom 侧或 gax 保存路径）可升入 parity 语料。

### Phase 5b — 布局引擎（2026-12-21 完成）

- **视图盒布局**（`internal/canvas/layout.go`）：ax 节点树 → 绝对坐标 `Box`（gax 自建 flex 语义，词表对齐 axSchema：layout horizontal/vertical、justify start/center/end/space_between/space_around、align start/center/end、padding 1/2/4 项 CSS 展开、gap）。尺寸语义：数值 px / `$token` 引用 / `fill_container`（主轴均分剩余 + **交叉轴吃满内容区**）/ `fit_content`（递归内容求和）；文本叶按字体度量估算（14px 默认、0.6em 字宽、1.4em 行高）；icon 默认 16 方形。
- **token 展开**（`BuildLayoutTokens`）：`$type:"number"` 档 `"NNpx"` → px 表，布局期按 `$` 前缀引用解析（颜色/字体 token 不参与几何）。
- **验证**：真实稿布局——axiom.ax 87 页全部布局成功；页 0 根盒 1180×780（=声明值）+ 2 根（主区/侧栏）；87 页根盒显式尺寸逐一断言；文本叶/总盒数下限。语义锚点 7 例：vertical+center 主/交叉定位、fill 主轴分配（300-100=200）、交叉 fill（吃满 50）、space_between（gap=75 → x=125/250）、padding+gap（b.X=95）、`$space-8` 引用、文本估算（9 rune×14×0.6=75.6）。`go test ./...` 全绿，canvas `-race` 通过。
- 偏离记录：①文本叶是估算度量（渲染端字形精度随 P5c Viva 画布校准）；②axiom 实稿存在 clip 溢出（滚动区 frame 高于页根）——包含性断言只用于测试稿；③justify/align 的 stretch/baseline 等 axSchema 未收录值按 start 处理。

### Phase 5b+ — 画布渲染与 rail（2026-12-21 完成）

- **离屏渲染器**（`internal/canvas/render.go` + `png.go`）：布局盒 → RGBA 位图——fill 走 color token（主题侧）/字面 `#RGB/#RRGGBB/#RRGGBBAA`，gradient 取首 stop 近似，image/icon 灰底占位，text 画文字条占位（标准库无 CJK 字形，字形级渲染待嵌入字体）；cornerRadius scanline 圆角；clip 到页根（实稿滚动区溢出合法）。PNG 编码即导出原语（`ExportPNG`）。
- **应用 API**（`api.go`）：`CanvasDoc`（Load/Pages/PageName/LayoutPage/RenderPage/ExportPagePNG）——ui 层单一入口。
- **画布 rail**（`internal/ui/canvasview.go`）：顶栏「画布」开关（`-ax <path>` 启用）→ 页 Select + 缩放 −＋（fit 基准倍率 0.25–8）+ 导出（写 `<workspace>/.gax-export/page-NN.png`）+ `ui.Scroll+ui.Image` 位图查看（与浏览器 rail 同原语）；rail 三态（画布/浏览器/终端）与状态行页名。
- **验证**：像素语义断言——token 页背景（dark #202024）、红 rect @ padding (15,15)、gap 区非红、文字条占位色；hex 解析表驱动（3/6/8 位 + 非法）；PNG 魔数；真实稿页 0 0.5× 渲染 590×390 且内容像素占比 >1%。**headless UI 驱动**（Driver）：合成 2 页稿 → 点「画布」→ 点「导出」→ `page-01.png` PNG 头断言（页 Select 换页由值钳制与 Select 控件覆盖，未在本用例串）。真窗口 `-ax` 冒烟存活。全仓 10 包绿；ui/canvas `-race` 通过。
- 偏离记录：①交互式 pan/点选未做（位图经 Scroll 滚动查看；指针命中映射与浏览器 rail 同因待事件 pass 坐标，随 P6）；②文字条占位——CJK 字形渲染需嵌入字体（后续评估 gomennatus/CJK 子集化，体积换保真）；③PNG 导出当前页 ×2 主题固定 dark（导出对话框随 P6 产品化）。④真彩 PTY 用例并发 flake 修复：文本与色元判定并入同一 `View` 锁内轮询。

### Phase 6 — 产品化收尾（2026-12-21 完成）

- **会话分支/重试/切换 UI**：侧栏操作行（分支/重试/新会话）；分支=全量前缀复制、重试=回退到最后含调用 assistant 的轮起点（`RetryBoundaryFor`→`BranchHistoryPrefix`）；切换即载历史续聊；树缩进 + ⟳/⑂。**UI 驱动测试抓出真 bug**：`BranchSession` 复制沿用原 message ID 撞 `messages.id` 全局 PK → 复制重发 ID（工具调用/结果经内容 CallID 关联，不受影响）。
- **命令面板 ⌘K**：`ui.Actions` 页面级快捷键（Meta+k）+ `ui.Modal` 查询过滤；命令集随 rail 状态增减（新会话/三 rail/关闭/分支/重试/导出 PNG），与侧栏顶栏同一 Model 方法。偏离：Modal 内按钮点击路由依赖窗口事件层，headless Driver 未模拟——执行侧测试直调同源 run 闭包。
- **设置页 profiles**：`~/.gax/provider-profiles.json`（0600 原子写、逐条权威解析 fail-closed、损坏整库拒绝）；设置 Modal 列表/新增覆盖/删除（校验失败不污染存储）；`-profile <id>` 绑定 transport endpoint/model（密钥仍走环境变量链，`secretId` 是标识非本体）。
- **指针命中透传（评估结论）**：Box 级 pointer 回调在 Viva facade 层不存在（`HitOptions` 无回调字段；页级 `Host.OnPointer` 路由不经 facade 暴露）——**依赖缺口**，不做假实现。上游两条路：①facade 暴露页级 pointer 路由钩子；②`Slot().NativeView(app.WebView.ID)` 系统内嵌 WebKit（浏览器 rail 的另一条实现路线，兼得真交互）。列为 Viva 上游需求。
- **文档对齐**：AGENTS.md 补包地图/常用命令/约定。
- 验证：`go test ./...` 10 包全绿；ui/provider/store `-race` 通过；窗口冒烟存活。三笔提交：9766ce6（P0–P5b 全量）、c17bc70（分支 UI）、c261a06（命令面板）、d610514（设置页）。

### 遗留项清单（按优先级，2026-12-21 更新）

1. ~~openai-responses 独立格式~~ **已完成**（`internal/provider/responses.go`，httptest 夹具对拍：事件序/请求体契约/尾部对账/incomplete/截断可重试）。剩余：reasoning effort 档位与 cache_control 深参数（待真实 API 实测）。
2. ~~ProxyJump `extraArgs`~~ **已完成**（`SSHHost.ExtraArgs` 原样透传）；~~导出对话框~~ **已完成**（主题/倍率参数化，命令面板保留默认参数快径）。
3. **浏览器 rail 指针/键盘透传**：上游需求文档已备（`docs/upstream-viva-pointer.md`——方案 A：Hit 级 Pointer/Wheel 钩子；方案 B：ui 层 WebView facade，`app.WebHost`+`canvas.NativeView` 已在 app 层存在但 ui facade 未暴露）。
4. ~~CJK 字形渲染~~ **已完成**（`internal/canvas/textfont.go`：嵌入 Noto Sans SC 子集 310KB/1416 字形 OFL + `GAX_CANVAS_FONT` 运行时全覆盖覆盖；text 叶 fill=文字色语义修正；布局 advance 联动；墨水占比断言权重 400）。~~多行换行~~ 与 ~~自动换行~~ **已完成**（见第 9 条）。
5. ~~Kitty/sixel 图片上屏~~ **已完成**（termview 绘制层：placement→格子矩形映射、占格图垫文字下/kitty 浮上、Clip 裁剪；**修真 bug：ApplyImages 从未被调用，图片永不出屏**）。测试经真实 PTY 注入 kitty 转义端到端（诊断记录：PNG=f=100、上屏需 a=T、f=32 是裸 RGBA）。
6. **compaction LLM 摘要**：生产 provider 真实 Summarizer 已通（demo 路径验证）；实测脚本已备 `scripts/verify-api.sh`（key 环境就绪即可跑三段：基础回合/恢复/压缩触发）。
7. **画布像素 parity**：评审基线工具已备——`gax -ax … -export-pages <dir> [-export-theme light] [-export-scale 0.5]`（实测 axiom.ax 87 页 4.2s 全导出）；待与 axiom 渲染并排人工评审。
8. **产品化剩余**：快捷键全集、窗口布局持久化、SFTP 目录浏览。
9. ~~画布自动换行~~ **已完成**（`textGrowth: fixed-width/fixed-width-height` 按声明宽贪心换行——空格与 CJK 字符为断点、超长词硬切；axiom PenNodeView 语义对齐；`lineHeight` 数值=字体倍数）。axiom.ax 全库无 textGrowth（全走缺省 auto=nowrap，现有行为即正确）。
10. 工程卫生：构建产物已入 .gitignore（曾误提交一次二进制，已移除）。
