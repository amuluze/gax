# gax 文档系统规范 v1.26（项目版）

> **修订**：v1.26（2027-01-02）架构 v5.5 / 内核 v3.4 / 图索引 v3.2 / 批次 v3.2 / 设计 v1.30：Run 预算窗口有进展时自动续跑（同一 Run 最多 16 个自动窗口，无进展或自动窗口耗尽才 `failed(run_budget)`）；同步版本矩阵、README / DESIGN 根总纲 / 桌面产品面规范 / 图索引 / 批次头部的版本引用与 8 张架构图版本字串。

> **修订**：v1.25（2027-01-02）架构 v5.4 / 内核 v3.3 / 批次 v3.1 / 设计 v1.29：连接测试把 `err==nil`（含 `StopLength`）判为可用并输出脱敏失败原因；桌面界面字号默认 14px、状态条默认关闭、侧栏工作区去掉分支 pill、模型表与模型切换弹窗优化、输入 Enter 发送 / Shift+Enter 换行；同步版本矩阵、README / DESIGN 根总纲 / 桌面产品面规范 / 图索引 / 批次头部的版本引用与 8 张架构图版本字串；图索引 v3.1 不变。

> **修订**：v1.24（2027-01-02）架构 v5.3 / 内核 v3.2：EventTool 携带结果条目（`ToolEvent.ResultEntry`），桌面 unknown 工具卡片的「记录核实结果」在卡片出现当刻即可一次保存；同步版本矩阵、README / DESIGN 根总纲 / 桌面产品面规范 / 图索引 / 批次头部的版本引用与 8 张架构图版本字串；图索引 v3.1 / 批次 v3.0 / 设计 v1.28 不变。

> **修订**：v1.23（2027-01-01）图索引 v3.1：新增 6 张代码核验图（`.docs/assets/architecture-layers.svg` 等，见图索引 §7），同步版本矩阵中的 `architecture-diagrams v3.1`、README 文档索引与本文 §4 健康基线；架构 v5.1 / 内核 v3.0 / 批次 v3.0 / 设计 v1.28 不变。

> **修订**：v1.22（2027-01-01）架构 v5.1、设计 v1.28（终端 rail 在 shell 退出/输入 `exit` 时收起并回收工作区终端会话，再次打开新建 shell；`pg-rail-exited` 稿面待删），同步 DESIGN / desktop / README / 文档矩阵与版本引用；v1.21（2027-01-01）架构 v5.0、内核 v3.0、图索引 v3.0、批次 v3.0、设计 v1.27（拆除显式授权闸门：移除工作区启用与目标/摘要确认、默认审批 `yolo`、CLI/桌面/稿面同步；稿面移除 `pg-first-run-mode` 后 37 页；验收矩阵 v1.3 同步 K34/K43/K46/K55/K57、S3/S10/S11/S12 证据）。同步 AGENTS / README / DESIGN / desktop 与 SVG 版本引用；其余事实正文以各主文档为准。
>
> **修订**：v1.20（2027-01-01）架构 v4.23、内核 v2.22、图索引 v2.22、批次 v2.23、设计 v1.26（新建会话审批档位改为分层默认 `approval_mode` + `OpenOptions.ApprovalMode` 显式覆盖：`Runtime.SetDefaultApprovalMode` 原子写入用户层 `<DataDir>/config.yml`，设置页「审批模式」下拉同时写入新会话默认，CLI `--approval-mode` / `--yolo` 改经 `OpenOptions`；架构 §4.2 G31 / §6 审批 / §7.1 schema、内核 OpenOptions / Runtime 签名与 G31、桌面 §5.4 与 TC-03、README 配置键同步），验收矩阵保持 v1.2（S11 行补录 5 项按编号测试）；同步 AGENTS / README / 桌面规范与 SVG 版本引用。
>
> **修订**：v1.19（2027-01-01）设计 v1.25（添加工作区弹窗取消挂载时自动打开系统文件夹选择器，改为点击「选择文件夹…」触发；规范、自动化测试与视觉脚本同步），验收矩阵保持 v1.2；同步 README / DESIGN / AGENTS / 桌面规范与 SVG 版本引用。
>
> **修订**：v1.18（2027-01-01）架构 v4.22、内核 v2.21、图索引 v2.21、批次 v2.22、设计 v1.24（模型 API 密钥改为数据目录本地加密 SQLite 凭据库：`<DataDir>/gax.db` AES-256-GCM / `gax.db.key` 0600，移除环境变量与系统 Keychain 加载，设置页文案与 TC-52 同步），验收矩阵保持 v1.2；同步 README / DESIGN / AGENTS / 桌面规范与 SVG 版本引用。
>
> **修订**：v1.17（2027-01-01）架构 v4.21、内核 v2.20、图索引 v2.20、批次 v2.21、设计 v1.23（模型配置简化与系统凭据保存：Catalog.SaveProviderKey、ProviderPreset.Discovery、Gemini 模型发现、内建预设仅需 API Key 与卡片内联密钥保存及文档版本同步），验收矩阵保持 v1.2；同步 README / DESIGN / AGENTS / 桌面规范与 SVG 版本引用。
>
> **修订**：v1.16（2027-01-01）架构 v4.20、内核 v2.19、图索引 v2.19、批次 v2.20、设计 v1.22（批次 3 第二个独立项首个切片：AuthResolver 系统凭据库与 OAuth2 刷新及文档版本同步），验收矩阵保持 v1.2；同步 README / DESIGN / AGENTS / 桌面规范与 SVG 版本引用。

> **修订**：v1.15（2027-01-01）架构 v4.19、内核 v2.18、图索引 v2.18、批次 v2.19、设计 v1.21（批次 3 第二个独立切片：内置 Gemini 协议适配器与文档版本同步），验收矩阵保持 v1.2；同步 README / DESIGN / AGENTS / 桌面规范与 SVG 版本引用。

> **修订**：v1.14（2027-01-01）架构 v4.18、内核 v2.17、图索引 v2.17、批次 v2.18、设计 v1.20（批次 3 首个独立切片：内置 OpenAI Responses 协议适配器与文档版本同步），验收矩阵保持 v1.2；同步 README / DESIGN / AGENTS / 桌面规范与 SVG 版本引用。

> **修订**：v1.13（2027-01-01）架构 v4.17、内核 v2.16、图索引 v2.16、批次 v2.17、设计 v1.19、验收矩阵 v1.2（剩余 43 项 `未登记` / `未执行` 按编号测试映射清零为 `部分`，全排列与真机未执行仍保留），同步 README / DESIGN / AGENTS / 桌面规范与 SVG 版本引用。

> **修订**：v1.12（2027-01-01）架构 v4.16、内核 v2.15、图索引 v2.15、批次 v2.16、设计 v1.18、验收矩阵 v1.1（矩阵覆盖修复与 doccheck 编号测试覆盖守卫；修正内核基线引用、批次 `CancelCompact` 旧描述、TC-34 测试覆盖与架构图 G94–G99 过期状态），同步 README / DESIGN / AGENTS / 桌面规范与 SVG 版本引用。

> **修订**：v1.11（2027-01-01）架构 v4.15、内核 v2.14、图索引 v2.14、批次 v2.15、设计 v1.17（P2 台账可信度：新增 `.docs/acceptance-matrix.md` 与 `checkAcceptanceMatrix` 门禁、内核 §8.2.1 保留 G94–G99 边界、TC 重分类与 `desktop.md` §8.4 稿面差异清单、版本钉 `0.1.0`、v1.13 专项测试与微基准），同步 README / DESIGN / AGENTS / 桌面规范与 SVG 版本引用。

> **修订**：v1.10（2027-01-01）架构 v4.14、内核 v2.13、图索引 v2.13、批次 v2.14（P1 契约长尾闭合：发现缓存 Reload 收养、K42 即时用量、CLI `models probe` / `--summary-model` / `--output-format` 显式拒绝），同步 README / DESIGN / AGENTS / 桌面规范与 SVG 版本引用。

> **修订**：v1.9（2027-01-01）架构 v4.13、内核 v2.12、图索引 v2.12、批次 v2.13（G94–G99 限额与冷读机制按「实现机制」闭合，契约文本不变），同步 README / DESIGN / AGENTS / 桌面规范与 SVG 版本引用。

> **修订**：v1.8（2026-12-31）架构推进至 v4.12、内核 v2.11、图索引 v2.11、批次 v2.12（P1 契约闭合、G94–G99 登记为 `open`、doccheck 新增代码块成员对齐与引用测试存在性守卫），同步 README / DESIGN / 桌面规范与 SVG 版本引用。

> 更新：2026-12-31。本文规定 gax 仓库中「哪类事实写在哪、谁负责、怎样随代码更新、怎样证明没写错」。它不重复产品介绍、token 取值、接口签名或批次证据；这些分别属于下列权威载体。
>
> **修订**：v1.7（2026-12-31）批次证据基线推进至 v2.11（桌面桥接/视觉测试源码入库恢复、代码 CI `.github/workflows/go.yml` 登记），同步 README / DESIGN / 架构图索引与 SVG 版本引用。
> **修订**：v1.6（2026-12-31）门禁新增结构守卫：`.docs/go-kernel.md` 的 Go 代码块语法可解析且首行 `// path` 指向真实文件、全部受管文档 Markdown 表格列数一致、根 / `.docs/` 下未登记 Markdown 与未引用资产检出、`.gitignore` 保留过程产物忽略项；同步清理说明。
> v1.5（2026-12-31）清理过时内容：删除已收口的仓库内过程计划（`.plans/`），清理 README 中重复批次实现细节与过时状态句，修正架构 / 批次的失效状态与包名；门禁新增过程产物残留检查、过时状态短语黑名单与 README 入口体积上限（≤16 KiB）。
> v1.4（2026-12-31）门禁新增事实与引用校验：GitHub 风格标题锚点（`#anchor`）、导航表至少 3 条任务行且含 `§` 引用、README/AGENTS 的 `go` 命令包路径存在、`go.mod` Go 版本与文档一致、图标词表与 `internal/ui/icons.go` 集合一致、`model.Catalog` 方法数声明与 `sdk/model/catalog.go` 一致、受管文档在 `DOCUMENT.md` 登记。
> v1.3（2026-12-31）每份主文档新增「阅读导航」表（任务 → 最小必读 + 按需补读），支持按章懒加载；门禁增加导航表存在、章节号唯一、代码围栏闭合、架构图 SVG 版本与跨文档头部版本引用检查；四条长文档（架构 / 内核 / 批次 / 图索引）补齐 §0 导航。
> v1.2（2026-12-31）文档门禁接入 `go test ./scripts/doccheck`（随 `go test ./...` 运行）与 CI `.github/workflows/docs.yml`（push / PR）；检查面扩展到代码耦合事实：引用仓库路径存在、`internal/`/`sdk/` 包清单覆盖、`go.mod` 钉版与 `THIRD_PARTY_NOTICES`/README/架构同步、K/G/S/TC 引用范围、文档头修订日期与门禁登记。
> v1.1（2026-12-31）设计规范拆为根总纲 `DESIGN.md` + 产品面模块 `.docs/design/desktop.md`（v1.14），更新分层表、所有权与版本同步项；新增文档门禁 `scripts/doccheck`（`go run ./scripts/doccheck`）并登记到最小验证与健康状态。v1.0（2026-12-31）初版：事实分层、裁决顺序、更新流程与检查清单。

## 0. 定位与阅读顺序

gax 是 Go 实现、Kite 原生 GUI 为宿主、Headless CLI 可独立运行的桌面 Coding Agent。文档按事实类型分层，每类事实只有一个权威落点：

| 事实类型 | 权威载体 | 写什么 | 不写什么 |
|---|---|---|---|
| 入口、构建 / 运行 / 测试命令、当前已接入能力 | [README.md](README.md) | 可操作入口、公开控制面摘要、文档索引 | 行为裁决正文、视觉规格 |
| 行为契约：会话、双 Shell、会话树、压缩、审批、扩展口、失败语义 | [.docs/architecture.md](.docs/architecture.md)（v5.5） | 必须成立的行为、边界与可重放场景 S1–S12 | 视觉与交互呈现、实现进度细节 |
| Go 公开类型 / 包边界 / 并发与存储协议 / 内核验证项 | [.docs/go-kernel.md](.docs/go-kernel.md)（v3.4） | 公开签名、goroutine 所有权、JSONL 协议、K01–K63、G01–G99 裁决 | 产品介绍、视觉验收 |
| 架构图与跨层读图入口 | [.docs/architecture-diagrams.md](.docs/architecture-diagrams.md)（v3.2）与 `.docs/assets/*.svg` | 分层、双 Shell 隔离、投递与证据边界 | 新行为裁决（冲突时以架构正文为准） |
| 桌面设计意图、视觉基调、通用文案 / 无障碍 / 改稿规则 | [DESIGN.md](DESIGN.md)（根总纲，v1.30） | 应然设计意图、受众与基线、唯一视觉主角、通用规则与评审清单 | 产品面 token 取值、页面 / 组件规格、缺口台账、领域判定 |
| 桌面产品面 token、页面地图、布局、组件、文案表、响应式与视觉验收 | [.docs/design/desktop.md](.docs/design/desktop.md)（v1.30） | token 表、页面 / 弹层 / 组件规格、关键文案、`TC-xx` 缺口台账 | 领域判定、已实现声明、通用规则正文 |
| 设计稿（版式、色值字面量、文案原文、组件几何） | `.pen/gax.ax`（ax 1.6，37 页 / 14 symbol） | 长什么样 | 意图解释、状态机；`.pen/gax.back.ax` 为备份稿，不作权威 |
| 实现批次、里程碑与四态证据 | [.docs/batches.md](.docs/batches.md)（v3.2） | 批次拆分、每批已执行证据与未执行项 | 新契约正文 |
| K01–K63 / S1–S12 验收证据矩阵 | [.docs/acceptance-matrix.md](.docs/acceptance-matrix.md) | 按编号的证据状态、按编号命名的测试、汇总计数 | 行为契约、测试源码 |
| 当前实现事实与可运行验证 | `internal/`、`sdk/`、`cmd/`、`*_test.go` | 是否已实现、测试如何验证 | 规范来源；与文档冲突时记入缺口台账 |
| 第三方依赖与许可证 | [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES)、`go.mod` / `go.sum` | 实际模块版本、钉定 commit 与许可证 | 功能设计 |
| 过程计划（仅本地，不入库） | `.plans/`、`.specs/tasks/`（`.gitignore` 忽略） | 实施顺序与任务拆分（过程产物） | 稳定契约；收口后清理，结论回写长期文档，仓库内不得保留过程 Markdown |
| 协作入口、文档地图、开发命令与协作约束 | [AGENTS.md](AGENTS.md) | 导航中枢：文档地图、门禁命令、目录与协作约束 | 事实正文（指向所有者文档） |
| 文档系统规则（本文） | [DOCUMENT.md](DOCUMENT.md) | 文档分层、权威顺序、更新流程、门禁与检查 | 项目事实正文 |

**裁决顺序**（冲突时）：行为契约 `architecture.md` → 跨包契约 `go-kernel.md` → 设计根总纲 `DESIGN.md` → 产品面模块 `desktop.md` → 设计稿 `.pen/gax.ax` → 实现代码。Go 签名无法表达行为时先登记 `go-kernel.md` §8.2 缺口并修订签名，不得删减行为或私加未声明字段；设计稿与规范差异登记 `desktop.md` §8.3，不得静默反推设计意图。

**版本与日期**：主文档各自带版本号与修订日期（当前 `architecture v5.5` / `go-kernel v3.4` / `architecture-diagrams v3.2` / `batches v3.2`，2027-01-02；`DESIGN v1.30` / `desktop v1.30`，2027-01-02；本规范 v1.26）。设计规范拆分为根总纲与产品面模块后，两份设计文件共享同一版本号与内容基线；章节编号全局统一，未在 `DESIGN.md` 出现的编号属于 `desktop.md`。每次修订同时更新：文首版本与修订说明、`DESIGN.md` §1.1 的载体版本行、`README.md` 文档索引表、跨文档引用中的 `vX.Y`。历史修订段保留在文首，不删除历史裁决依据。

**证据口径**：验收与批次的单项状态只用四态：`通过 / 失败 / 未执行 / 不可验证`。设计缺口状态只用 `open / decided / fixed / wontfix`。`fixed` 只表示契约 / 规范 / 稿面差异已闭合，不代表真机截图或行为测试已通过；未执行项不得用源码审查、编译成功或上游结果冒充。

## 1. 所有权与维护

| 载体 | 维护触发 | 必须同步 |
|---|---|---|
| `README.md` | 新增入口 / 命令、接入界面能力、依赖钉版、文档版本 | 文档索引表、版本号、测试命令、未执行范围 |
| `.docs/architecture.md` | 行为、边界、包 / 进程归属、Kite 协同项变化 | 行为契约、S 场景、包图、版本与修订说明；影响 `DESIGN.md` §1.1、`batches.md` 时同改 |
| `.docs/go-kernel.md` | 公开签名、包依赖、goroutine 所有权、存储格式、内核裁决 | 签名/包表、K01–K63、G 缺口表、版本；冲突先登记 `open` 再修订 |
| `DESIGN.md`（根总纲） | 设计意图、视觉基调、通用文案 / 无障碍 / 改稿规则变化 | 对应章节、DESIGN.md §1.3 拆分状态、DESIGN.md §1.1 载体版本行、`README.md` 索引、版本 |
| `.docs/design/desktop.md`（产品面模块） | 交互 / 布局 / token / 文案 / 响应式变化，或实现与设计出现差异 | 对应章节、desktop.md §5.5 图标词表、§6.4 文案表、§8.2 验收口径、§8.3 `TC-xx` 台账；设计稿未同步时登记 `TC` |
| `.pen/gax.ax` | 设计意图与稿面同步的视觉变更 | token 与页面几何；`.pen/gax.back.ax` 仅备份，不随每次修订强制同步 |
| `.docs/batches.md` | 批次范围 / 证据变化 | 批次拆分、batches.md §3.3 实测命令 / 结果、未执行项、版本 |
| `.docs/acceptance-matrix.md` | 新增或改名按编号测试、台账证据变化 | 各编号证据状态、按编号测试引用与汇总计数（doccheck 覆盖守卫校验） |
| `.docs/architecture-diagrams.md` 与 `.docs/assets/*.svg` | 架构、包图或版本变化 | 图节点 / 连线和版本行；不新增裁决 |
| `THIRD_PARTY_NOTICES` / `go.mod` / `go.sum` | 依赖增减、版本升级、移除 vendored 源码 | 模块版本 / commit、许可证、直接 / 传递依赖说明；同步 README 钉版说明与涉及文档中的版本描述 |
| `AGENTS.md` | 文档地图、开发命令、协作约束或顶层目录变化 | 文档地图链接、门禁命令、协作约束；不复制事实正文 |
| `scripts/doccheck` 与 `.github/workflows/docs.yml` | 受管文档、检查项、门禁命令或 CI 触发条件变化 | 检查实现与测试（`doccheck_test.go`）、`DOCUMENT.md` §2.1/§4、`README.md` 索引、`AGENTS.md` 门禁命令 |
| `DOCUMENT.md` | 文档结构、权威顺序、流程或门禁变化 | 本文、`README.md` 文档索引、`AGENTS.md` 入口与 `scripts/doccheck` |

**入口与细节分离**：`README.md` 只作入口摘要（构建 / 运行 / 测试命令、公开控制面摘要、文档索引），不超过 16 KiB；实现细节、切片的已执行验证与未执行项归 `batches.md`、`architecture.md` 与 `go-kernel.md`，不在 README 复述。

**单一落点**：一条规则只在一处写正文，其他位置只引用（带章节号）。跨文件引用必须带文件限定（如 `desktop.md §5.2`、`go-kernel.md §8.2`）；行号引用仅在必要时使用，优先文件 / 符号引用。设计规范正文（`DESIGN.md` / `desktop.md`）不写实现状态，差异集中记入 `desktop.md` §8.3；设计细节不写进 `architecture.md` / `go-kernel.md`。

**当前、历史与计划**：`*.md` 主文档的正文写当前有效口径；文首「修订」段和 `batches.md` 的测试记录保留带日期的事实；`.plans/` 是过程产物，不参与契约裁决。历史快照保留来源和日期，不悄悄改成当前口径。

## 2. 更新流程（每次改动按序执行）

1. **判定事实类型与影响面**：行为 / 内核 / 设计（总纲或产品面）/ 批次证据 / 对外入口 / 依赖。涉及多个类型时，按裁决顺序先改上游，再改下游引用。
2. **改正文**：契约类改动先落 `architecture.md` / `go-kernel.md`；签名与行为冲突先登记 G 缺口（`open` → 裁决后 `fixed`）；设计意图 / 通用规则落 `DESIGN.md`，产品面规格落 `desktop.md`；批次与实测证据落 `batches.md`。
3. **同步版本与引用**：更新主文档标题与文首修订说明、`DESIGN.md` §1.1 版本行、`README.md` 文档索引表与功能摘要；全局搜索旧版本号、旧依赖版本（如 Kite 展示版本 vs `go.mod` 模块钉版）与已删除概念（例：不存在的 `internal/prompt`、已移除的 motty 署名）。
4. **登记差异与证据**：稿面未同步的交互进入 `desktop.md` §8.3 `TC-xx`；行为 / 签名缺口进入 `go-kernel.md` §8.2 `Gxx`；新增已执行验证写入 `batches.md` §3.3 表格，未执行的保持 `未执行` 并列明原因。
5. **依赖变动**：更新 `go.mod` / `go.sum` 与 `THIRD_PARTY_NOTICES`；确认 README 钉版说明、架构 §8.1 / 内核 G36 与批次 §3.3.1 一致。
6. **验证**：代码类改动按下方命令执行；文档类改动执行文档门禁与下方最小检查。最终报告只写实际执行过的检查及结果。

### 2.1 与代码改动对应的最小验证

| 变更 | 最小验证 | 当前仓库命令 |
|---|---|---|
| 仅文档 | 载体存在、链接有效、章节引用有效、版本一致、计数与编号覆盖一致、引用路径与包清单存在、依赖钉版一致、旧版本 / 已删概念无残留 | `go run ./scripts/doccheck` 或 `go test ./scripts/doccheck`（`go test ./...` 自动包含）；`git diff --check` |
| Go 代码（行为不变） | `gofmt` 检查、`go build ./...`、受影响包测试 | `go test ./affected/pkg`；`go vet ./affected/pkg` |
| Go 代码（行为变化） | 受影响测试 + 调用方断言；每项已命名边界场景执行 | `go test -race ./affected/pkg ./callers/pkg`；桌面 `CGO_ENABLED=0 go test -tags desktop ./internal/ui ./cmd/gax` |
| 依赖 / 构建 | 默认构建导入图、桌面构建、许可证声明 | `go list -deps ./cmd/gax` 不含 `github.com/amuluze/kite` / `internal/ui` / `internal/termhost`；`CGO_ENABLED=0 go build -tags desktop ./cmd/gax` |
| 设计 / 交互 | 设计文档章节、稿面（若改稿）与缺口台账；真机截图另记四态 | `go run ./scripts/doccheck`；按 `desktop.md` §8.2 执行；无窗口环境记 `不可验证` 或 `未执行` |

**文档门禁 `scripts/doccheck`** 有三种等效触发方式：`go run ./scripts/doccheck`（人工 / 本地）、`go test ./scripts/doccheck`（随 `go test ./...` 自动运行）、`.github/workflows/docs.yml`（push / PR 的 CI）。它检查结构一致性与代码耦合事实：受管文档存在与入口索引、根 / `.docs/` 未登记 Markdown 与未引用资产、内部链接与标题锚点（GitHub 风格 slug）、跨文件章节引用、主文档版本号与 `DOCUMENT.md` / `README.md` / `DESIGN.md` §1.1 的同步、跨文档头部版本引用、`.docs/assets/*.svg` 的架构 / 内核 / 批次版本、`.pen/gax.ax` 与设计文档的页 / token / symbol 计数、K01–K63 / G01–G99 / S1–S12 / TC-xx 编号覆盖且被引用编号必须存在、验收证据矩阵的编号测试覆盖（编号测试必须被对应行引用且不得落在 `未执行` / `未登记`）、设计根总纲大小上限、`README.md` 入口体积（≤16 KiB）、每份主文档的「阅读导航」表（≥3 条任务行且含 `§` 引用）、章节号唯一与代码围栏闭合、Markdown 表格列数一致、Go 代码块语法可解析且 `// path` 指向真实文件、文档头修订日期、引用的仓库路径存在（外部 Kite 路径白名单）、README/AGENTS 的 `go` 命令包路径存在、`internal/` / `sdk/` 包目录均出现在 `go-kernel.md` 包表、`go.mod` 钉版版本与 `THIRD_PARTY_NOTICES` / README / 架构基线一致且无 `replace`、`go.mod` Go 版本与文档一致、`desktop.md` 图标词表与 `internal/ui/icons.go` 集合一致、`model.Catalog` 方法数声明与 `sdk/model/catalog.go` 一致、`go-kernel.md` Go 代码块的结构体字段 / 接口方法与源码对齐、受管文档引用的 `Test*` 标识符在仓库测试源码中存在、每份受管文档在 `DOCUMENT.md` 登记、门禁在 README / DOCUMENT / AGENTS 中可发现、`.plans/` 与 `.specs/tasks/` 无残留过程 Markdown 且 `.gitignore` 保留其忽略项、已清理的过时状态短语不复发、无 `TODO` / `FIXME` 残留。它不证明契约语义正确、实现已落地或视觉验收通过。

全量测试、竞态（`go test -race ./...`）和 2 小时混合负载 soak 只在发版或批次门禁需要时执行；日常改动跑受影响包与其调用方测试，不用全量跑替代针对性验证。

## 3. 写作约定

- **事实与证据**：每条「已实现」必须有源码 / 测试 / 命令证据；没有则写 `未执行` / `未验证`，不写推测。命令、路径、版本、默认值以当前 `go.mod`、源码和测试为准；示例中的路径与版本要标明基线。
- **数字与计数**：页数、symbol、图标、token、接口方法数等数字必须来源于 `.pen/gax.ax` 或源码的静态核对并带日期（如「2026-12-29 静态扫描」）；不同来源（稿面 31 图标 vs 实现词表 33 图标）分别写明，不强行合并。可机检的计数（稿面计数、图标词表、`model.Catalog` 方法数）由门禁对照源码核对。
- **链接**：内部链接用仓库相对路径（如 `[DESIGN.md](DESIGN.md)`、`[.docs/go-kernel.md](.docs/go-kernel.md)`）；文档内章节引用用「文件 + §编号」，不要只写裸编号（跨文件时）。设计规范引用用 `DESIGN.md §x`（根总纲）或 `desktop.md §x`（产品面模块），模块内同文件引用可写 `§x`。
- **阅读导航与结构**：每份主文档（含设计产品面模块）以「阅读导航」表开头（`## 0. 阅读导航` 或 `## 阅读导航`；列固定为 `任务 | 必读 | 按需补读`），链接用 `§编号`；新增长章节或改章节归属时同步导航表。章节号在同一文件内唯一，代码围栏必须闭合——由门禁强制。
- **语言与格式**：正文中文；标识符、命令、配置键、错误码、路径保持原样；代码与行内标识用反引号。四态与状态枚举固定写法，不混用同义词。Markdown 表格同一表内列数一致；Go 代码块须为可解析的 Go 语法，`go-kernel.md` 的代码块首行写 `// <仓库相对路径>` 且路径必须存在。
- **不写**：未经验证的承诺、秘密 / 凭据、不可公开环境值、过时依赖名称、为实现细节造设计规则。设计稿未同步时，`desktop.md` 正文写应然，缺口记入 desktop.md §8.3，不反向改写设计意图来迁就实现。
- **反模式**：把测试 / 命令结果写进设计规范正文；把设计细节写进 `architecture.md`；把 `fixed` 当成真机验收；把旧版本 / 旧依赖名批量替换却不检查其他文档；把历史修订删掉；在多个文件重复同一规则正文。

## 4. 文档健康与当前待办

- **当前文档健康**：README / DESIGN 根总纲 / 桌面产品面规范 / 架构 / 内核 / 图索引 / 批次 / 三方声明 / 本规范均已同步到 2027-01-02 基线（架构 v5.5 / 内核 v3.4 / 图索引 v3.2 / 批次 v3.2 / 设计 v1.30 / 本规范 v1.26），各主文档带「阅读导航」表。文档门禁 `scripts/doccheck` 已建并运行：本地 `go run ./scripts/doccheck`、测试 `go test ./scripts/doccheck`（随 `go test ./...`）、CI `.github/workflows/docs.yml`（push / PR）。它覆盖 §2.1 列出的结构性与代码耦合检查；语义与实现一致性仍靠评审、测试与批次证据。
- **已知待办（不自动关闭）**：
  1. `.pen/gax.ax` 尚未同步 v1.13 新增的侧栏顶导航、工作区折叠、可拖栏宽、文档视图、文件夹选择器、终端 rail 精简与活动会话删除文案，以及 v1.15 终端设置卡并入常规页；差异已登记 `desktop.md` §8.3 TC-32–TC-40；2027-01-01 逐页核对后补充为 `desktop.md` §8.4 稿面与应用差异清单（8 项能力在稿面无页 / symbol / token、`pg-settings-terminal` 为唯一失效页、3 个 rail 页结构过期、3 个常规页缺 v1.15 终端卡、12 个应用状态无稿页），并注明回写稿面需设计画布工具链、删除失效页须同步本文与 `desktop.md` 的页数声明。
  2. 真机 37 页并排视觉验收、中文 IME 人工交互、2 小时混合负载 soak、Developer ID 签名与公证分发仍未执行，状态见 `batches.md` §3.3.4。
  3. 新增的桌面宿主交互（文档视图、工作区折叠、可拖栏宽、文件夹选择）已补专项自动化测试 `internal/ui/v113_host_interactions_test.go`（2027-01-01，`-race` 通过）；仍未覆盖：rail 本体（挂载真实用户 PTY）、`Runtime.Rebind` 异步往返、文档视图读取失败态（需不可读文件，跨平台不可移植）与真机截图。
  4. 文档门禁只覆盖结构与代码耦合一致性（链接、章节引用、版本、计数、编号范围、引用路径、包清单、依赖钉版、导航与围栏结构、门禁登记），不校验契约语义、实现落地或视觉验收；这些仍按 `batches.md` 四态记录。

## 5. 文档变更检查清单

- [ ] 按裁决顺序确认改的是哪一层（行为 / 内核 / 设计总纲 / 设计产品面 / 批次 / 入口 / 依赖），没有把不同事实混在同一段。
- [ ] 主文档版本号、修订日期、`DESIGN.md` §1.1、`README.md` 索引与跨文档版本引用已同步。
- [ ] 新增 / 删除的规则只有一个正文落点，其他位置为引用；跨文件章节引用带文件限定。
- [ ] 设计稿未同步或实现偏离已在 `desktop.md` §8.3 登记 `TC-xx`；签名 / 行为缺口已在 `go-kernel.md` §8.2 登记 `Gxx`；状态正确。
- [ ] 批次证据区分 `通过 / 失败 / 未执行 / 不可验证`，并附实际命令与日期；未执行的未写成通过。
- [ ] 依赖变化已同步 `go.mod` / `go.sum` / `THIRD_PARTY_NOTICES` 与 README / 架构 / 内核 / 批次说明。
- [ ] 已执行 `go run ./scripts/doccheck`（或 `go test ./scripts/doccheck`）并处理全部失败项；CI `.github/workflows/docs.yml` 覆盖同一检查；全局搜索旧版本号、旧依赖名、已删除概念无残留。
- [ ] 主文档的「阅读导航」表已随章节变化同步（`任务 | 必读 | 按需补读`）。
- [ ] 过程产物（`.plans/`、`.specs/tasks/`）已清理，结论已回写长期文档；README 未复述批次证据且 ≤16 KiB。
- [ ] 涉及代码按变更类型执行了对应测试；未执行项已如实标注。
