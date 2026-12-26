# gax

axiom 的 Go + Viva 重写：单二进制桌面 Agent 应用（GPU 自绘，无 WebView）。在本机仓库里用自然语言驱动 Agent 读代码、改文件、跑命令，每一步都在对话里可见。

当前状态：Phase 0–6 已完成（2026-12-21），遗留项见[重写方案 §8](docs/plans/001-mvp-rewrite.md)。仓库无 CI，验证靠本地命令，见 [AGENTS.md](AGENTS.md)。

## 核心能力

| 能力 | 说明 |
|------|------|
| 流式对话 | turn 循环 + 工具批执行；`ModelStreamEvent` / `AssistantMessageEvent` 双轨事件投影到窗口 |
| 工具 | `read` / `ls` / `grep` / `write` / `bash` / `apply_changes` / `delegate`（只读子代理） |
| 审批与沙箱 | `write` / `bash` / `apply_changes` 逐次审批（窗口弹窗；headless 走终端 `y/N`），`-allow-all` 自动批准且沙箱仍保留；`bash` 在 macOS seatbelt 内执行，沙箱不可用即拒绝执行、不回退宿主直跑 |
| 持久化与恢复 | SQLite（`~/.gax/gax.db`）+ 大结果外置 Artifact（>256 KiB 留 SHA-256 引用）；`-resume` 恢复最近会话，manifest / 检查点哈希漂移即拒绝 |
| 上下文 | token + 字节双预算压缩、结构化检查点、中断工具幂等重放、分支 / 重试 |
| 四态 rail | 终端（login shell，PTY）/ 主机（SSH，系统 `ssh` ControlMaster + 主机注册表）/ 浏览器（外部 Chromium + CDP 截屏帧）/ 画布（`.ax` 设计稿位图 + PNG 导出） |
| Provider | openai-compatible / openai-responses / anthropic 三种 SSE 格式 + 确定性 demo transport；429 / 5xx 退避重试（流首事件前可重放） |
| 界面 | 会话树、⌘K 命令面板、设置（provider profiles）、headless Driver 测试 |

## 系统架构概览

```mermaid
flowchart LR
  U[用户输入] --> UI[internal/ui<br/>Viva 窗口 / headless]
  UI --> AG[internal/agent<br/>turn 循环 · 压缩 · 分支]
  AG --> PR[internal/provider<br/>SSE 传输]
  AG --> TL[internal/tool<br/>工具 + 审批门]
  TL --> SB[internal/sandbox<br/>seatbelt]
  TL --> WS[internal/workspace<br/>授权校验]
  AG --> ST[internal/store<br/>SQLite · Artifact]
  UI --> RL[internal/rails<br/>PTY · SSH · CDP]
  UI --> CV[internal/canvas<br/>.ax 布局 · 离屏渲染]
  RL --> GF[internal/gfxutil<br/>image → gfx.Bitmap]
  CV --> GF
```

包职责的权威清单在 [AGENTS.md 包地图](AGENTS.md)；行为契约在[重写方案 §5](docs/plans/001-mvp-rewrite.md)，界面规范在 [DESIGN.md](DESIGN.md)。本文件不作为实现事实源，与实现冲突时以代码与上述文档为准。

## 快速开始

### 前置条件

- **macOS**：`internal/sandbox` 全部文件带 `//go:build darwin`，`GOOS=linux go build ./...` 实测失败——当前只能在 macOS 上构建与运行。
- **Go 1.26**：`go.mod` 为 `go 1.26.0`，`GOTOOLCHAIN=auto` 自动拉取。
- **API key**（非 demo 模式必需）：只从环境变量读，不落盘、不进界面。`-api-key-env` 指定的变量优先，否则按 `GAX_API_KEY` → `OPENAI_API_KEY` → `ANTHROPIC_API_KEY` → `ZHIPU_API_KEY` → `DEEPSEEK_API_KEY` → `MOONSHOT_API_KEY` → `GEMINI_API_KEY` 取第一个非空值。
- **可选**：浏览器 rail 需要本机 Chromium 系浏览器（`GAX_BROWSER` 可指定路径；指向不存在的文件即报错，不静默回退）；主机 rail（SSH）需要系统 `ssh` 与可达主机。

### 最小冒烟（无网络、无 key）

工作目录：仓库根。

```shell
go run ./cmd/gax -workspace <dir> -demo -prompt "…"
```

`-workspace` 必填；`-demo` 走确定性脚本 transport，不访问网络。

### 接入真实模型

```shell
export OPENAI_API_KEY=…                                            # 或 GAX_API_KEY / 其它厂商变量
go run ./cmd/gax -workspace <dir>                                   # 窗口模式
go run ./cmd/gax -workspace <dir> -headless                         # 终端 REPL（审批走 y/N）
go run ./cmd/gax -workspace <dir> -provider anthropic -model <id> -prompt "…"   # 一次性 prompt
go run ./cmd/gax -workspace <dir> -resume                           # 恢复最近会话
```

### 画布与导出

```shell
go run ./cmd/gax -workspace <dir> -ax .pen/gax.ax                   # 窗口 + 画布 rail
go run ./cmd/gax -workspace <dir> -ax .pen/gax.ax -export-pages <dir> [-export-theme light] [-export-scale 0.5]
```

### 构建与验证

```shell
go build -o gax ./cmd/gax
gofmt -l cmd internal scripts   # 零输出即通过
go vet ./...
go test ./...             # lived 用例（PTY / SSH / 浏览器 / seatbelt / 字体）缺环境时自动 Skip
./scripts/doc-check.sh    # G1 文档结构门禁（先跑门禁自测）
./scripts/doc-fact.sh     # G2 事实对账（先跑门禁自测）
```

完整命令、目录约定与约束见 [AGENTS.md](AGENTS.md)。

## 已知限制与未实现项

- **仅 macOS**：见前置条件；非 macOS 既不能构建，也没有沙箱降级路径。
- **浏览器 rail 无输入透传**：只显示 CDP screencast 帧，点击 / 滚轮 / 键盘未接（上游阻塞项：[docs/upstream-viva-pointer.md](docs/upstream-viva-pointer.md)）。
- **画布渲染保真有限**：不渲染 `stroke` / `shadow` / `clip` / `textAlign`，`ellipse` / `icon` 为占位，不展开 symbol，内嵌字体子集缺 19 个字（[docs/design-gaps.md](docs/design-gaps.md) DG-20 / DG-21 / DG-22）。视觉验收以 `DESIGN.md` 文字规格为准，不用画布导出判定形状。
- **设计稿「拟定」内容未确认**：设置各分类、SSH 主机列表与表单、服务商列表的行与文案，以及新会话快速开始行的文案未经确认，不得实现（DG-23）。
- **设计稿只覆盖会话窗口与设置**：2026-12-26 清理后 `.pen/gax.ax` 只剩 20 页（会话窗口 + 设置），rail（终端 / 浏览器 / 画布）、主机 rail、命令面板、导出弹窗与断点稿页已删，这些界面按 `DESIGN.md` 文字规格实现、无稿可核（DG-32）。
- **审批与沙箱的界面呈现未裁决**：设计与稿件自 2026-12-23 起不再呈现审批，实现仍有审批弹窗与文案（DG-11 / DG-14）。
- **未实现**：SFTP 目录浏览、快捷键全集、窗口布局持久化、openai-responses 的 reasoning / cache_control 深参数（[重写方案 §8 遗留项](docs/plans/001-mvp-rewrite.md)）。
- **无 CI**：G1 文档结构门禁 `./scripts/doc-check.sh` 与 G2 事实对账 `./scripts/doc-fact.sh` 已建（均含门禁自测）；G3 执行验证未建，文档变更仍需按 `DOCUMENT.md` §9 人工清单核对。

## 文档索引

| 文档 | 内容 |
|------|------|
| [AGENTS.md](AGENTS.md) | 协作入口：命令、目录与包地图、约束、工作流 |
| [DOCUMENT.md](DOCUMENT.md) | 文档分层、所有权、写作与生命周期、门禁与评审清单 |
| [TEST.md](TEST.md) | 测试分层、变更到测试矩阵、证据四态与领域证据回链 |
| [DESIGN.md](DESIGN.md) | 设计意图、token、布局、组件、状态、文案、无障碍与验收口径 |
| [docs/design-gaps.md](docs/design-gaps.md) | 稿件 / 规范 / 实现的差异台账（`open` / `decided` / `fixed` / `wontfix`） |
| [docs/plans/001-mvp-rewrite.md](docs/plans/001-mvp-rewrite.md) | 重写总方案：阶段验收、§5 行为契约、§8 实施记录与遗留项 |
| [docs/kite-needs.md](docs/kite-needs.md) | 向 kite 迁移的组件需求（历史快照） |
| [docs/upstream-viva-pointer.md](docs/upstream-viva-pointer.md) | 提给 Viva 上游的指针事件路由需求 |
| [docs/MANIFEST.json](docs/MANIFEST.json) | 文档清单（机器可读）：受管文档与内容契约、声明计数与 id 集合、G2 事实来源；G1 / G2 门禁的数据源 |
| `.pen/gax.ax` | 设计稿（20 页，设计即代码；只含会话窗口与设置相关页）；画布 rail 与 PNG 导出的输入 |
