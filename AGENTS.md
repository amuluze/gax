# gax

axiom 的 Go + Viva 重写（motty 技术栈，无 WebView）：单二进制桌面 Agent 应用。

## 摘要

gax 由入口 `cmd/gax` 与 `internal/` 下 11 个包组成：`agent`（turn 循环）经 `provider` 调模型、经 `tool` / `sandbox` / `workspace` 执行工具、经 `store` 持久化；`ui` 用 Viva 窗口呈现 chat 流，并挂载四态 rail——终端、主机（SSH）与浏览器走 `rails`，.ax 画布走 `canvas`（`DESIGN.md` §5.2）。

核心链路：

- **对话**：`cmd/gax` → `internal/agent` turn 循环（经 `internal/provider` 流式请求模型，消息经 `internal/store` 落 SQLite）→ `ModelStreamEvent` / `AssistantMessageEvent` 双轨事件投影到 `internal/ui`
- **工具执行**：`internal/agent` → `internal/tool`（审批门）→ `internal/sandbox` seatbelt 沙箱 + `internal/workspace` 授权校验 → 工具结果回灌模型
- **rail**：`internal/ui` → `internal/rails`（PTY / SSH / CDP）或 `internal/canvas`（.ax 布局与离屏渲染）→ 位图上屏（标准库 image 经 `internal/gfxutil` 转 Viva 位图）

## 文档地图

| 文档 | 说明 |
|------|------|
| [DOCUMENT.md](DOCUMENT.md) | 文档分层、所有权、写作与生命周期、门禁与评审清单；gax 的落地约定与级别见其 §0.3、§0.4 |
| [TEST.md](TEST.md) | 测试分层、变更到测试矩阵、证据记录四态与领域证据回链；gax 工具链见其 §0.3 |
| [AGENTS.md](AGENTS.md) | 本文件：协作入口（命令、目录、约束、工作流） |
| [README.md](README.md) | 用户入口：项目是什么、核心能力、系统架构概览、快速开始与最小配置条件、已知限制、文档索引 |
| [.omp/skills/](.omp/skills/) | 11 个工程闭环技能（brainstorm / diagnose → plan → implement → finish，及 domain、design、test-authoring 等）；`*/SKILL.md` 为入口，显式调用 `/skill:<name>`；本地、不入库，新克隆后用 `../skills/scripts/install.sh .` 重装；新会话生效 |
| [docs/plans/001-mvp-rewrite.md](docs/plans/001-mvp-rewrite.md) | 重写总方案（下文称「重写方案」）：阶段验收表、§5 行为契约与关键设计决策、§8 各阶段实施记录与偏离、遗留项清单 |
| [docs/kite-needs.md](docs/kite-needs.md) | gax 消费的 Viva API 清单及向 kite 迁移的组件需求（按优先级） |
| [docs/upstream-viva-pointer.md](docs/upstream-viva-pointer.md) | 提给 Viva 上游的指针事件路由需求：浏览器 / 画布 rail 交互的阻塞项与两条解法 |
| [docs/MANIFEST.json](docs/MANIFEST.json) | 文档清单（机器可读）：受管文档与内容契约、声明计数与 id 集合、G2 事实来源与忽略登记；G1 / G2 门禁（`./scripts/doc-check.sh` / `./scripts/doc-fact.sh`）的唯一数据源 |
|[DESIGN.md](DESIGN.md)|设计规范（单产品面，未拆分）：设计意图、token、布局、组件、状态、文案、无障碍与验收口径；界面改动先按其 §0.1 取最小阅读集合|
|[docs/design-gaps.md](docs/design-gaps.md)|设计缺口台账：稿件、规范与实现的差异（`open` / `decided` / `fixed` / `wontfix`）；补稿或改 UI 前先读|

## 文档健康

- 状态：以当前检出执行 `./scripts/doc-check.sh`（G1）与 `./scripts/doc-fact.sh`（G2）的退出码为准（均含门禁自测）；仓库无 CI
- 检查目标：9（来源：`docs/MANIFEST.json`）
- 级别：L1 已落地（`DOCUMENT.md` §0.4）：协作入口、`README`、项目版 `DOCUMENT.md` / `TEST.md`、根 `DESIGN.md`（单产品面未拆分）、设计缺口台账、文档清单 + G1 机器检查；`docs/` 模块文档按需未建，Domain Spec 与盘点台账未建
- 建议：①G3 执行验证与 CI 未建；G2 尚未覆盖的 Domain Spec 编号与元数据、接口契约与运行时注册在清单 `facts.unimplemented` 登记，对应目录建立后须先补反例再实现对账；②行为契约仍只存在于过程文档 `docs/plans/001-mvp-rewrite.md` §5（`DOCUMENT.md` §3.10 禁止任务文档作为长期约束唯一副本），稳定后回写 `.specs/domain/`；③新增受管文档时同步本文档地图与 `docs/MANIFEST.json`；稿件与规范、实现的差异见 `docs/design-gaps.md`

## 关键目录

| 目录 | 职责 |
|------|------|
| `cmd/gax/` | 入口：flag 解析、依赖装配、窗口 / headless REPL / 一次性 prompt / 会话恢复 / 全页导出 |
| `internal/` | 全部实现包，职责见下方包地图 |
| `docs/` | 实现文档：重写方案、上游需求、迁移需求清单 |
| `scripts/` | 实测脚本（真实 API 验证，不进 CI）与文档门禁 `doc-check.sh`（G1 结构检查）、`doc-fact.sh`（G2 事实对账）；规则实现分别在 `doccheck/`、`docfact/`，共用底座 `docgate/` |
| `.pen/` | `.ax` 设计稿：单文件 `gax.ax`（38 页，含主窗口 / 设置弹窗 / 输入窗口等，页清单见 `DESIGN.md` §5.1）；画布 rail 与 PNG 导出的输入 |
| `.omp/skills/` | 项目级技能（本地、不入库，见 `.gitignore`） |
| `.specs/`、`.plans/` | Task Spec / Domain Spec / Plan 目录；尚未创建，按需由技能建立 |

包地图：

| 包 | 职责 |
|---|---|
| `cmd/gax` | 入口：窗口默认；`-headless` / `-prompt` 走 CLI；`-resume` 恢复最近会话；`-demo` 确定性回放；`-profile` 绑定已存 provider profile；`-ax` 启用画布 rail |
| `internal/agent` | 消息模型、流事件、turn 循环、压缩双预算、分支/重试/中断恢复、subagent、审批租约 |
| `internal/provider` | openai-compatible / openai-responses / anthropic SSE、demo、profile 解析（axiom 黄金夹具对拍）、profiles 存储、key 链、模型目录、退避重试 |
| `internal/store` | SQLite WAL、schema 迁移链、分支树、checkpoint 哈希、runtime manifest |
| `internal/tool` | read/ls/grep/write/bash/apply_changes/delegate + 审批门 |
| `internal/sandbox` | seatbelt profile 生成 + sandbox-exec + deny 归因 |
| `internal/workspace` | 授权注册表（fail-closed）+ 敏感路径 deny |
| `internal/rails` | 终端（motty term 移植）/SSH（ControlMaster）/浏览器（CDP screencast） |
| `internal/canvas` | .ax 保序解析 + 幂等序列化（字节对拍）、flex 布局、离屏渲染 + PNG |
| `internal/gfxutil` | 标准库 image → Viva `gfx.Bitmap` 桥接（YCbCr→RGBA、不可变位图），rail 渲染用 |
| `internal/term` | 终端仿真引擎（Apache-2.0 移植自 motty，见 `internal/term/LICENSE.motty` / `internal/term/NOTICE.motty`） |
| `internal/ui` | Viva 窗口：chat 流/侧栏树/四态 rail/命令面板/设置/headless Driver 测试 |

项目约定（`DOCUMENT.md` §0.3 的项目取值在此落笔）：

- 实现文档目录为 `docs/`（默认 `.docs/`）
- 总方案目录 `docs/plans/`：`001-mvp-rewrite.md` 是长期维护的阶段方案、行为契约现居地（§5），不是任务 Plan；元数据用引用块 `> 状态: <版本> · 实施至 Phase N` 与 `> 最后更新:`，任务状态枚举不适用于它
- Task Spec `.specs/tasks/<task-id>.md`、Domain Spec `.specs/domain/<topic>.md`、Plan `.plans/<task-id>.md`，同一任务同一 `task-id`
- 任务文档元数据用引用块 `> 状态:`；状态枚举 `planned` / `in_progress` / `done` / `dropped`
- 验证结果四态 `通过` / `失败` / `未执行` / `不可验证`（`TEST.md` §8.1）
- 文档清单 `docs/MANIFEST.json`（JSON；`DOCUMENT.md` §0.3 默认的 `.docs/MANIFEST.yml` 是 L2 起，gax 在 L1 提前落地）；文档门禁命令 `./scripts/doc-check.sh`（G1 结构，含门禁自测）与 `./scripts/doc-fact.sh`（G2 事实对账，含门禁自测），`doc:verify`（G3 执行验证）未建

## 开发命令

工作目录均为仓库根。

```bash
# 验证（仓库无 CI；提交前本地基线）
gofmt -l cmd internal scripts    # 零输出即通过
go build ./...
go vet ./...
go test ./...                    # lived 用例（PTY / SSH / 浏览器 / seatbelt / 字体）缺环境时自动 Skip 并打印原因
go test -race ./...              # 竞态基线（agent / rails / ui 等并发敏感包）
./scripts/doc-check.sh           # G1 文档结构门禁（先跑门禁自测，再对当前检出检查）
./scripts/doc-fact.sh            # G2 事实对账（先跑门禁自测，再对 token / 命令 / 证据台账检查）

# 构建
go build -o gax ./cmd/gax        # 产物 /gax 已入 .gitignore

# 运行（本地；不可用于 CI）
go run ./cmd/gax -workspace <dir> -demo -prompt "…"                 # headless 一次性冒烟（demo transport，不访问网络）
go run ./cmd/gax -workspace <dir>                                   # 窗口模式（真实 provider，key 走环境变量链）
go run ./cmd/gax -workspace <dir> -resume                          # 恢复最近会话（manifest / 检查点哈希校验，漂移即拒绝）
go run ./cmd/gax -workspace <dir> -ax <file.ax>                     # 窗口 + 画布 rail
go run ./cmd/gax -workspace <dir> -ax <file.ax> -export-pages <dir> [-export-theme light] [-export-scale 0.5]   # 全页导出 PNG 后退出
go run ./cmd/gax -workspace <dir> -provider openai -model gpt-4.1 -prompt "…"   # 真实 provider 一次性 prompt
./scripts/verify-api.sh                                            # 真实 API 三段实测（基础回合 / 恢复 / 压缩）；不进 CI
```

## 协作工作流

1. **懒加载**：先读本文件；跨模块或契约相关改动再读重写方案 §5（行为契约）与 §8（对应阶段的实施记录与偏离）；界面改动先按 `DESIGN.md` §0.1 取最小阅读集合，再按技能 `design` 的导航读取，不预读无关内容。
2. **先 Spec 后实现**：新功能或复杂缺陷先建 Task Spec 与 Plan（同一 `task-id`）；简单修复走短路径，但验收必须可客观判定。
3. **约束顺序**：行为契约以重写方案 §5 为准（Domain Spec 建立后以 `.specs/domain/` 为准）；Plan 只写实施路径；发现契约缺口先补 §5，不在 Task Spec 里重复发明规则。
4. **测试先行**：行为变更先有失败测试再实现；按 `TEST.md` §3 选最低成本层级，没有 live 证据的验收不算通过。
5. **过程产物**：`.specs/tasks/`、`.plans/` 收口后归档或清理；稳定结论回写重写方案 §8 或 Domain Spec。
6. **文档同步**：目录、命令、包边界变化后更新本文件；新增受管文档同步文档地图。
7. **提交**：仅在用户明确要求时提交，不自动推送；信息格式见关键约束。

## 技术栈

- 语言 / 工具链：Go 1.26（`GOTOOLCHAIN=auto` 自动拉取）
- UI：`github.com/vivaui/viva` v0.7.1（proxy pin，不用 `replace`；GPU 自绘，无 WebView）
- 持久化：`modernc.org/sqlite`（纯 Go，无 cgo）
- 模型传输：`net/http` + 手写 SSE 解码（openai-compatible / openai-responses / anthropic）
- 沙箱：macOS seatbelt（`sandbox-exec`）；`internal/sandbox` 全文件带 `//go:build darwin`，非 macOS 当前无法构建（`GOOS=linux go build ./...` 实测失败），运行时沙箱不可用则拒执行、不回退宿主直跑
- 终端 / 浏览器 / SSH：`internal/term` + `creack/pty`；外部 Chromium + CDP（`coder/websocket`）；系统 `ssh` ControlMaster
- 字体：嵌入 Noto Sans SC 子集（OFL，`internal/canvas/assets/LICENSE-NotoSansSC.txt`）

## 关键约束

- **行为契约**：消息模型、流事件双轨（`ModelStreamEvent` / `AssistantMessageEvent`）、stopReason、限额与软预算、审批租约语义对齐 axiom（兄弟仓库 `../axiom/apps/desktop/src/agent`），不得私自变更；改契约先改重写方案 §5。
- **fail-closed**：沙箱不可用拒执行、不回退宿主直跑；workspace 注册表、ssh-hosts、provider profiles 存储损坏一律拒读写，不回退空集（重写方案 §5）。
- **凭据**：安全随机只用 `crypto/rand`；API key 只从环境变量读，不落明文（接 vault 前的过渡约定）。
- **大结果**：工具结果 >256KiB 外置为内容寻址 Artifact，消息只留 SHA-256 引用。
- **Viva 依赖**：固定 v0.7.1 且不用 `replace`；升级必须显式改 `go.mod` / `go.sum`（重写方案 §7）。
- **测试**：测试与实现同目录 `*_test.go`；行为变更必须有失败测试先行；lived 用例 Skip 不等于通过，证据按 `TEST.md` §8.1 记 `未执行`。
- **文档同步**：每阶段完成在重写方案 §8 追加实施记录与偏离；改目录 / 命令 / 包边界时更新本文件。
- **提交**：信息格式 `<scope>: <summary>`（如 `agent: turn loop with tool batches`）；omp 宿主下经 commit namespace 提交；提交与推送仅在用户明确要求时进行。
