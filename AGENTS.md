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
```

## 约定

- 行为契约对齐 axiom（`/Users/amu/Desktop/github/axiom/apps/desktop/src/agent`）：消息模型、
  流事件（ModelStreamEvent / AssistantMessageEvent 双轨）、stopReason、限额与软预算、
  审批租约语义不得私自变更；改契约先改 `docs/plans/001-mvp-rewrite.md` §5。
- fail-closed：沙箱不可用拒执行；注册表/存储损坏拒读写不回退空集。
- 安全路径只用 `crypto/rand`；凭据不落明文（Phase 2 接 vault 前 API key 只从环境变量读）。
- 大工具结果（>256KiB）外置内容寻址 Artifact，消息只留 SHA-256 引用。
- 测试与实现同目录 `_test.go`；行为变更必须有失败测试先行证明。
- 提交用 `git`，信息格式 `<scope>: <summary>`（如 `agent: turn loop with tool batches`）。
