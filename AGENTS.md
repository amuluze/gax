# gax

axiom 的 Go + Viva 重写（motty 技术栈，无 WebView）。方案：`docs/plans/001-mvp-rewrite.md`。

## 技术栈

- Go 1.26（GOTOOLCHAIN=auto 自动拉取工具链）
- UI：`github.com/vivaui/viva` v0.7.1（proxy pin，不用 replace）
- SQLite：`modernc.org/sqlite`（纯 Go）
- 沙箱：macOS seatbelt（sandbox-exec），非 macOS fail-closed

## 常用命令

```bash
go build ./...          # 编译
go vet ./...            # 静态检查
go test ./...           # 全量测试
go run ./cmd/gax -workspace <dir> -demo   # headless 冒烟（demo transport）
go run ./cmd/gax -workspace <dir>         # 窗口模式
go run ./cmd/gax -workspace <dir> -ax <file.ax>   # 窗口 + 画布 rail
go run ./cmd/gax -workspace <dir> -provider openai -model gpt-4.1 -prompt "…"
```

## 包地图

| 包 | 职责 |
|---|---|
| `cmd/gax` | 入口：窗口默认；`-headless`/`-prompt` CLI；`-demo` 确定性回放；`-profile` 绑定已存 provider profile |
| `internal/agent` | 消息模型、流事件、turn 循环、压缩双预算、分支/重试/中断恢复、subagent、审批租约 |
| `internal/provider` | openai-compatible/anthropic SSE、demo、**profile 解析（axiom 黄金夹具对拍）**、profiles 存储、key 链、模型目录、退避重试 |
| `internal/store` | SQLite WAL、schema 迁移链、分支树、checkpoint 哈希、runtime manifest |
| `internal/tool` | read/ls/grep/write/bash/apply_changes/delegate + 审批门 |
| `internal/sandbox` | seatbelt profile 生成 + sandbox-exec + deny 归因 |
| `internal/rails` | 终端（motty term 移植）/SSH（ControlMaster）/浏览器（CDP screencast） |
| `internal/canvas` | .ax 保序解析 + 幂等序列化（字节对拍）、flex 布局、离屏渲染 + PNG |
| `internal/term` | 终端仿真引擎（Apache-2.0 移植自 motty，见 LICENSE/NOTICE） |
| `internal/ui` | Viva 窗口：chat 流/侧栏树/三态 rail/命令面板/设置/headless Driver 测试 |
| `internal/workspace` | 授权注册表（fail-closed）+ 敏感路径 deny |

## 约定

- 提交经 omp commit namespace；测试同目录 `*_test.go`；lived 验证（PTY/SSH/浏览器）无环境自动 Skip。
- fail-closed 原则：workspace 注册表、ssh-hosts、profiles 存储损坏一律拒读，不回退空集。
- 每阶段实施记录与偏离见 `docs/plans/001-mvp-rewrite.md` §8。

## 约定

- 行为契约对齐 axiom（`/Users/amu/Desktop/github/axiom/apps/desktop/src/agent`）：消息模型、
  流事件（ModelStreamEvent / AssistantMessageEvent 双轨）、stopReason、限额与软预算、
  审批租约语义不得私自变更；改契约先改 `docs/plans/001-mvp-rewrite.md` §5。
- fail-closed：沙箱不可用拒执行；注册表/存储损坏拒读写不回退空集。
- 安全路径只用 `crypto/rand`；凭据不落明文（Phase 2 接 vault 前 API key 只从环境变量读）。
- 大工具结果（>256KiB）外置内容寻址 Artifact，消息只留 SHA-256 引用。
- 测试与实现同目录 `_test.go`；行为变更必须有失败测试先行证明。
- 提交用 `git`，信息格式 `<scope>: <summary>`（如 `agent: turn loop with tool batches`）。
