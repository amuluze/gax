# gax

Go 实现的桌面 Coding Agent：Kite 原生窗口（`github.com/amuluze/kite`）为主入口，Headless CLI（`print` / `chat` / `sessions`）共用同一 `sdk` 与执行内核；双 Shell、精简核心，Go 1.26。

## 文档地图

| 文档 | 内容 |
|---|---|
| [DOCUMENT.md](DOCUMENT.md) | 文档分层、权威顺序、更新流程、文档门禁与检查清单（改文档前先读） |
| [.docs/architecture.md](.docs/architecture.md) | 行为契约 v4.18：会话、双 Shell、会话树、压缩、审批、扩展口、S1–S12 |
| [.docs/go-kernel.md](.docs/go-kernel.md) | Go 公开签名、包边界、并发 / 存储协议、K01–K63、G01–G99 |
| [DESIGN.md](DESIGN.md) | 设计规范根总纲 v1.20：设计意图、视觉基调、通用规则、评审清单 |
| [.docs/design/desktop.md](.docs/design/desktop.md) | 桌面产品面模块 v1.20：token、页面、布局、组件、文案、验收与 TC 缺口台账 |
| [.docs/batches.md](.docs/batches.md) | 批次拆分与四态证据 v2.18 |
| [.docs/acceptance-matrix.md](.docs/acceptance-matrix.md) | K01–K63 / S1–S12 验收证据矩阵：证据状态、编号测试引用与未登记桶（doccheck 覆盖守卫） |
| [.docs/architecture-diagrams.md](.docs/architecture-diagrams.md) | 架构图索引与 `.docs/assets/*.svg` |
| [README.md](README.md) | 入口、构建 / 运行 / 测试命令、已接入能力、文档索引 |
| [.pen/gax.ax](.pen/gax.ax) | 38 页设计稿、14 个 symbol（稿面，不作意图权威） |

裁决顺序：`architecture.md` → `go-kernel.md` → `DESIGN.md` → `desktop.md` → `.pen/gax.ax` → 实现代码。

## 文档健康

以 `go run ./scripts/doccheck` 的退出码为准；同一检查随 `go test ./scripts/doccheck`（`go test ./...`）与 CI `.github/workflows/docs.yml` 运行。代码门禁 CI 另见 `.github/workflows/go.yml`（macOS：gofmt、doccheck、vet、K-VET、双构建与 race 测试）。行为与视觉验收的四态证据见 `.docs/batches.md` §3.3。

## 开发命令

- 文档门禁：`go run ./scripts/doccheck`；测试 / CI 同一检查：`go test ./scripts/doccheck`
- 构建（Headless，默认）：`go build ./cmd/gax`
- 构建（桌面）：`CGO_ENABLED=0 go build -tags desktop -o gax-desktop ./cmd/gax`
- 测试：`go test -race ./...`；按变更类型选择最小验证见 `DOCUMENT.md` §2.1
- 任务快捷入口（`Taskfile.yml`）：`task --list` 查看全部；常用 `task build` / `task build:desktop` / `task build:app` / `task test` / `task test:ui` / `task test:desktop` / `task doccheck` / `task doccheck:test` / `task vet` / `task check` / `task clean`

## 协作约束

- 改文档前先读 `DOCUMENT.md`；按各主文档「阅读导航」表（任务 → 最小阅读集合）按章懒加载，不整读 `DESIGN.md` / `.docs/` 长文档。
- 一条规则只有一个正文落点；跨文件章节引用带文件限定（如 `desktop.md §5.2`、`go-kernel.md §8.2`）。
- 未执行 / 不可验证不写成通过；`fixed` 不等于真机验收。
- 设计稿与规范、实现的差异登记 `desktop.md` §8.3 `TC-xx`；签名 / 行为缺口登记 `go-kernel.md` §8.2 `Gxx`。
- 文档变更后运行 `go run ./scripts/doccheck`；代码变更按 `DOCUMENT.md` §2.1 执行对应最小验证。
- 文首历史修订段与批次证据保留日期，不删改。
