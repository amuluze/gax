# gax

Go 实现的桌面 Coding Agent，Kite 原生窗口（`github.com/amuluze/kite`，专为 gax 打造并随 gax 协同迭代）、双 Shell、精简核心；Headless CLI 与桌面窗口共用同一 `sdk` 与执行内核。Go 1.26。

## 快速开始

- 构建（Headless，默认）：`go build ./cmd/gax`（纯 Headless，不含 Kite、`internal/ui` 与 PTY 视图）。
- 构建并运行桌面窗口：`CGO_ENABLED=0 go build -tags desktop -o gax-desktop ./cmd/gax`；`./gax-desktop` 默认进入 Kite `TitleBarHidden` 主窗口（1180×780），显式传 `print` / `chat` / `sessions` 或 `--headless` 转 Headless。
- 打包 macOS `.app`（ad-hoc 签名与自动验签）：`go run github.com/amuluze/kite/cmd/kite build -dir . -o dist/gax.app -name gax -id com.amu.gax -version 0.1.0 -tags desktop -sign - ./cmd/gax`；运行 `open dist/gax.app`。Kite 静态检查：`go run github.com/amuluze/kite/cmd/kite vet ./internal/ui`。
- 测试：`go test -race ./...`；按变更类型的最小验证见 [DOCUMENT.md](DOCUMENT.md) §2.1。
- 文档门禁：`go run ./scripts/doccheck`（或 `go test ./scripts/doccheck`，随 `go test ./...` 与 CI 运行）。
- 任务快捷入口（`Taskfile.yml`，`task --list` 查看全部）：`task build`、`task build:desktop`、`task build:app`、`task test`、`task test:ui`、`task test:desktop`、`task doccheck`、`task doccheck:test`、`task vet`、`task check`、`task clean`。

Kite 依赖通过标准 Go Modules 钉到 `v1.5.4-0.20270102035040-9334b319e8b2`（远端 `main` PR #50 合并提交 `9334b319e8b26ffc4bfab42c723256add2f33c8f`，`v1.5.3` 的直系后代：PR #46 交付可选包 `ui/terminal`，PR #48 修复其宽字符对齐与背景 / 下划线接缝，PR #49 让其渲染 `Dim` / `Italic`，PR #50 让其默认格宽取等宽字体实测步进并把宽于单元格的回退字形缩入；PR #45 交付的 K-CANVAS、K-IME、`kite vet`、`ReadClipboardText`、`kite build -tags` 仍在）；`go.mod` 不含 `replace`，不要求同级目录存在 `../kite`。第三方声明见 [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES)。

## 入口与已接入能力

- **桌面窗口（Kite 宿主）**：标题栏多标签（关闭可选后台保留或停止释放）、侧栏工作区/归档/折叠与可拖宽、消息 Markdown 与工具卡、审批与私有核实、后台作业与并行服务分列、输入草稿与 Steer / 暂存 / 取回、上下文压缩、通用历史节点列表（Navigate / Branch / Fork）、命令面板、设置五页签（常规页含终端配置）与模型目录管理（内建服务商仅需填 API Key，密钥以 AES-256-GCM 加密存入数据目录 `<DataDir>/gax.db`，不读环境变量，并自动发现模型）、文档视图、系统文件夹选择器、终端 rail（自研 `internal/term` + `internal/termhost`）。快捷键：`⌘⇧N` 新会话、`⌘K` 命令面板、`⌘T` 终端 rail、`回车` 发送或投递调整方向、`Shift+回车` 输入换行、`Esc` 关闭最上层弹层。界面字号默认 14px、底部状态条默认关闭；模型切换弹窗支持筛选与 ↑↓ / Enter 键盘选择。设计规格见 [DESIGN.md](DESIGN.md) 与 [.docs/design/desktop.md](.docs/design/desktop.md)。
- **Headless SDK**：`sdk.New(ctx, sdk.Options{...})` 提供会话、输入与审批、工具、模型目录、压缩、进程内扩展端口与持久化；`OfflineDemo` 固定使用 `demo/offline`（纯内存、流式回显、无密钥、不读项目配置），内存 Sync 只确认当前进程内写入。离线示例见 [offline_test.go](sdk/offline_test.go)，公开控制面见 [controls_test.go](sdk/controls_test.go)，并发与审批场景见 [boundary_test.go](internal/coding/boundary_test.go)、[steer_test.go](internal/coding/steer_test.go)、[approval_test.go](internal/coding/approval_test.go)。
- **Headless CLI `cmd/gax`**（默认构建无 Kite / 桌面依赖）：
  - `gax print [flags] "任务"`：非交互默认新建会话审批档位 `yolo`（写/执行工具按模式裁决，硬拒绝与项目下限仍生效），无工作区启用或目标确认步骤，首次发送即按当前实际路由出网。`--approval-mode <档位>` / `--yolo` 仅设本次档位（经 `OpenOptions.ApprovalMode`：新建落盘为会话选择，恢复打开不回写；低于项目下限报错退出 2），未指定时取已存选择或配置默认。退出码：成功 **0**、任务失败 **1**、参数/配置错误 **2**、用户停止 **130**；`--output-format json` 输出 JSON 终态。
  - `gax chat [--resume <id> ...]`：行交互不自动续跑，运行中普通输入转 Steer；斜杠命令 `/approve` `/deny`、`/restore <id> staged|merge`、`/jobs` `/cancel <job-id>`、`/resolve-job <id> <说明>`、`/flush`、`/cancel-compact <id>`、`/continue`、`/withdraw`、`/exit`。
  - `gax sessions list`、`gax sessions show <id>`（只读，不执行不修复、不输出 `Opaque`）、`gax sessions resolve-job <sid> <jid> <说明>`。
  - `gax models probe <provider/model>`：只读探测模型能力（上下文窗口 / 最大输出 / 思考档位）并输出 JSON，不写 `models.yml`；`print` / `chat` 另支持 `--summary-model <provider/id>` 选择独立摘要模型（与主模型不同时摘要请求走该目标，无需单独确认）。`--output-format json` 仅 `print` 支持，`chat` 传入非默认值直接报错（退出 2）。
- **审批配置**：非 `OfflineDemo` 在 Open 与 `Config.Reload(ReloadConfig)` 时读取用户层 `<DataDir>/config.yml`（`DataDir` 为空时 `~/.gax/config.yml`）与 `<cwd>/.gax/config.yml`，只接受三个键：

```yaml
approval_floor: write # yolo | write | always-ask，强制下限
approval_mode: yolo   # yolo | write | always-ask，未存选择会话的默认档位（缺省 yolo）
deny_paths:           # 相对工作区的文件/目录前缀，或含 *、**、? 的路径模式
  - private/secrets
  - "assets/**/*.pem"
```

`approval_floor` 与上层下限取更严值；`approval_mode` 与上层默认取更严值（项目层只能收紧，宽于下限时按下限取严），未存选择的会话在 `Reload` 时跟随新默认；`deny_paths` 只追加硬拒绝，不能关闭默认 `.env`、SSH/AWS 凭据等硬拒绝。未知键、重复键、非法值、坏通配或多文档 YAML 在创建会话前报错并带文件、行、列；不合法的 `ReloadConfig` 保留旧的已生效策略。设置页「审批模式」下拉与 `Runtime.SetDefaultApprovalMode` 原子写入用户层 `approval_mode`（低于该文件 `approval_floor` 报 `ErrConflict`）。

各能力切片的实现细节、已执行验证与未执行项统一记录在 [.docs/batches.md](.docs/batches.md) §2.2–§2.6 与 §3.3；行为契约见 [.docs/architecture.md](.docs/architecture.md)，公开签名与并发协议见 [.docs/go-kernel.md](.docs/go-kernel.md)。

## 测试与验证

- SDK / 内核：`go test -race ./...`（完整套件）；受影响包及其调用方最小验证见 [DOCUMENT.md](DOCUMENT.md) §2.1。
- 桌面与终端：`go test -race ./internal/ui ./internal/term ./internal/termhost`（无窗口 `ui.NewTester` + 真实 PTY 测试）；桌面标签与真机窗口测试 `CGO_ENABLED=0 go test -tags desktop ./internal/ui ./cmd/gax`（含子进程 `LockOSThread` 原生窗口冒烟与截图采样、桌面 S10 仓库修复重开）。
- 文档：`go run ./scripts/doccheck`；`go test ./scripts/doccheck` 随 `go test ./...` 与 CI `.github/workflows/docs.yml` 运行。代码门禁由 `.github/workflows/go.yml` 在 macOS 上执行（gofmt、`go vet`、K-VET、双构建、默认与 UI 标签 race 测试、原生冒烟与隔离桥测试）。

## 未执行范围

完整 37 页逐页并排视觉验收、中文系统输入法人工交互验收、持续 2 小时混合负载 soak、Developer ID 正式签名与 Apple 公证分发未执行（本机 ad-hoc `.app` 打包与验签已通过）；精确四态记录见 [.docs/batches.md §3.3](.docs/batches.md)。

## 文档索引

文档分层、权威顺序与更新流程见 [DOCUMENT.md](DOCUMENT.md)；受管文档与入口：

| 文档 | 内容 |
|---|---|
| [DESIGN.md](DESIGN.md) | 设计规范 v1.29（根总纲）：设计意图、视觉基调、通用文案、无障碍底线、改稿规则与评审清单 |
| [.docs/design/desktop.md](.docs/design/desktop.md) | 桌面设计规范 v1.29（产品面模块）：token、页面地图、布局、组件、文案表、响应式、视觉验收口径与设计缺口台账 |
| [.docs/architecture.md](.docs/architecture.md) | 架构设计 v5.4：授权、数据、进程与事务边界，执行与恢复、扩展口、S1–S12 场景 |
| [.docs/go-kernel.md](.docs/go-kernel.md) | Go 内核设计 v3.3：公开签名、并发与存储协议、K01–K63 验收项、G01–G99 裁决 |
| [.docs/architecture-diagrams.md](.docs/architecture-diagrams.md) | 架构图索引 v3.1（跨层总览 [architecture-overview.svg](.docs/assets/architecture-overview.svg)、深度图 [architecture-deep-dive.svg](.docs/assets/architecture-deep-dive.svg) 与 6 张代码核验图「代码核验图集」） |
| [.docs/batches.md](.docs/batches.md) | 实现批次拆分 v3.1：契约准备 0、内核纵向切片 1A–1F、桌面 2、按需扩展 3 |
| [.docs/acceptance-matrix.md](.docs/acceptance-matrix.md) | K01–K63 / S1–S12 验收证据矩阵 v1.3：四态与未登记桶、按编号命名的测试、汇总计数与编号测试覆盖守卫 |
| [DOCUMENT.md](DOCUMENT.md) | 文档系统规范 v1.25：文档分层、权威顺序、版本与更新流程、文档门禁与检查清单 |
| [.pen/gax.ax](.pen/gax.ax) | 37 页设计稿、14 个 symbol（位于 `.pen`，用画布工具预览） |
| [AGENTS.md](AGENTS.md) | 协作入口：文档地图、门禁命令、开发命令与协作约束 |

文档门禁：`go run ./scripts/doccheck`（或 `go test ./scripts/doccheck`，随 `go test ./...` 与 CI `.github/workflows/docs.yml` 运行）；检查受管文档、内部链接与锚点、章节引用、版本同步、稿面计数、编号覆盖与验收矩阵编号测试覆盖、引用路径与包清单、依赖钉版、结构契约与事实计数。
