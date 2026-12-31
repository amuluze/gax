# gax

Go 实现的桌面 Coding Agent，Kite 原生窗口（`github.com/amuluze/kite`，专为 gax 打造并随 gax 协同迭代）、双 Shell、精简核心。

## 桌面窗口与 Headless 入口（批次 2）

- **入口与构建**：默认 `go build ./cmd/gax` 是纯 Headless 二进制（不含 Kite、`internal/ui`、PTY 视图，走 `print`/`chat`/`sessions`）。Kite 依赖已通过标准 Go Modules 钉到 `v1.5.3-0.20261230152923-4b631661e9a8`（对应远端 `main` 合并 PR #45 后的提交 `4b631661e9a84c11eb90de2b2199b6f00e35e757`，为 `v1.5.2` tag 的直系后代，已包含 K-CANVAS、K-IME、`kite vet`、`ReadClipboardText` 和 `kite build -tags`）。`go.mod` **不含 `replace`**，普通构建与 CI 直接通过模块代理下载即可，不要求同级目录存在 `../kite`：
  - 打包 macOS `.app`（官方 Kite 流水线，含 ad-hoc 签名与自动验签）：`go run github.com/amuluze/kite/cmd/kite build -dir . -o dist/gax.app -name gax -id com.amu.gax -version 0.2.0 -tags desktop -sign - ./cmd/gax`，运行 `open dist/gax.app`（本仓库已生成并启动 `dist/gax.app`）
  - 构建桌面二进制：`CGO_ENABLED=0 go build -tags desktop -o gax-desktop ./cmd/gax`
  - 运行桌面窗口：`./gax-desktop`（默认进入 Kite `TitleBarHidden` 主窗口 1180×780；显式传 `print` / `chat` / `sessions` 或 `--headless` 转 Headless `runHeadless`）
  - Kite 协同仓库内交付了 K-CANVAS（`Canvas.DrawMonoLine`/`DrawText`/`MonoSpan`）、K-IME（自定义焦点节点 `IMESurface`）与 `kite vet`（`go run github.com/amuluze/kite/cmd/kite vet ./internal/ui`），并附 `THIRD_PARTY_NOTICES` 与 `third_party/motty/LICENSE`。
- **已接入界面**：标题栏/多标签（关闭可选后台保留或停止释放）/侧栏工作区与归档/状态条；消息 Markdown、工具卡与 diff 展开、`pg-waiting` 审批、`pg-tool-unknown` 私有核实、后台作业与并行服务分列、未知作业核实、可安全时的「继续请求」；输入草稿防抖、运行中 `⌘回车` Steer 与撤回、暂存/取回处理、上下文百分比与手动压缩/取消压缩；480 通用历史节点选择器承载 Navigate/Branch/Fork/整树 Fork；设置六页签（含模型目录两级 CRUD、`Impact.Token` 移除确认与冲突重确认、测试连接、损坏 `models.yml` 拒绝读取与重试、归档恢复/删除、关于页 Kite 首行）；⌘K 命令面板聚合窗口动作、扩展命令与 Skill（Skill 只填草稿不直接发送）；每工作区独立用户 PTY 终端 rail 走 K-CANVAS 网格绘制与 K-IME 组词桥接。
- **测试**：`go test -race ./internal/ui ./internal/term ./internal/termhost`（无窗口 `ui.NewTester` + 真实 PTY 测试）；桌面标签与真机窗口测试 `CGO_ENABLED=0 go test -tags desktop ./internal/ui ./cmd/gax`（含子进程初始主线程 `LockOSThread` 的真实原生窗口冒烟与窗口截图采样、桌面 S10 仓库修复重开）。
- **快捷键**：`⌘⇧N` 新会话、`⌘K` 命令面板、`⌘T` 终端 rail 开关、`⌘回车` 发送或投递调整方向（运行中圆钮为停止）、`Esc` 关闭最上层弹层。
- **未执行范围**：完整 38 页逐页并排视觉验收、中文系统输入法人工交互验收与持续 2 小时混合负载 soak 尚未执行（`kite build -tags desktop` 本机 ad-hoc `.app` 已通过；Developer ID 正式签名与 Apple 公证分发未执行）；精确四态记录见 [.docs/batches.md §3.3](.docs/batches.md)。

## Headless SDK 与 Headless CLI（批次 1A–1F：1A–1B 内存、1C 文件会话、1D 工具/作业、1E 模型/目录/压缩、1F 扩展与 CLI）

Go 1.26。在仓库根执行 `go test -race ./...` 运行当前测试；完整离线会话示例见 [offline_test.go](sdk/offline_test.go)，公开控制面见 [controls_test.go](sdk/controls_test.go)，并发审批与交接场景见 [boundary_test.go](internal/coding/boundary_test.go)、[steer_test.go](internal/coding/steer_test.go)、[handoff_test.go](internal/coding/handoff_test.go)、[approval_test.go](internal/coding/approval_test.go) 和 [project_config_test.go](internal/coding/project_config_test.go)。

`sdk.New(ctx, sdk.Options{OfflineDemo:true})` 固定使用 `demo/offline`，流式回显文本，不需要密钥或真实工作目录，也不读取项目配置。内存 Sync 只确认当前进程内写入。

当前内存切片已支持：

- `Prompt`、运行中 `Steer`、`Continue`、运行中 `Prompt` 拒绝与定向停止。
- 每个 Run 一个常驻 L goroutine：按 `requestID` 预分配向 C 申请与提交认领，回执通道容量为 1；取消墓碑、旧代拒绝与 `claimID` 回收避免丢回包遗留认领。
- `CancelAdmission`、`Abort(Interrupt)` / `Abort(Withdraw)`、持久待取回批次与 `ResolveRestore`。
- `Inbox.SaveDraft` / `RemoveStaged` / `CancelInput`；同一确认 Meta 值的字段意图串行写入。
- `Config` 模型选择、Thinking、审批模式、目标确认和工作区显式启用/撤销；每次打开默认未启用。
- `PutAttachment` / `OpenAttachment`；草稿、暂存与取回保留附件引用。
- `Snapshot` 中的准入占位、待发 Steer、认领、流式预览、失败预览、草稿、暂存、取回、配置、问题与保存错误。
- 核心内部的工具参数校验、三档审批、强制确认、敏感路径拒绝、非交互失败关闭、超时与一次性应答（通过 `Control.Respond` 调用）。在 1A–1C 内存切片与 `OfflineDemo` 中只使用测试注入工具；普通模式自 1D 起默认启用 6 个内置工具并支持 `Options.Tools` 合并。
- Run 的 Turn、Generate、Token 预算与连续相同工具批次的 `no_progress` 终止；等待不消耗预算，失败后由显式 `Continue` 开启新 Run。

### 项目审批配置

非 `OfflineDemo` 装配在 Open 与 `Config.Reload(ReloadConfig)` 时读取 `<cwd>/.gax/config.yml`，只接受两个键：

```yaml
approval_floor: write # yolo | write | always-ask
deny_paths:          # 相对工作区的文件/目录前缀，或含 *、**、? 的路径模式
  - private/secrets
  - "assets/**/*.pem"
```

`approval_floor` 与上层下限取更严值；`deny_paths` 只会追加硬拒绝，不能关闭默认 `.env`、SSH/AWS 凭据等硬拒绝。未知键（如 `hard_deny: false`）、重复键、非法值、坏通配或多文档 YAML 在创建会话前报错，包含文件路径、行号和列号；不合法的 `ReloadConfig` 保留旧的已生效下限与拒绝路径。`ReloadConfig` 重读这份项目配置并同步触发普通模式 `models.yml` 目录重载（1E）；`Reload(ReloadSkills)` 已于 1F 开放，重扫用户/项目/自定义/内置 Skill 索引供下一次请求使用。

### 1F 进程内扩展与 Headless CLI

普通模式 `sdk.Options` 开放装配 `Commands`、`SkillSources` 与 `Hooks`（`BeforeRequest` / `AfterTool` / `OnEvent` 三点位），`OfflineDemo` 仍全部拒绝以保持纯内存：

- **本地命令 `Command`**：输入以 `/name args` 命中注册命令时由 worker goroutine 执行，不启动模型、本地结果记为 `note(source=command)` 不进模型历史；运行中收到命令同样本地处理；同 `PromptID` 幂等不重复副作用，异内容 `ErrConflict`。`NextPrompt` 仅按命令派发时冻结的来源（原空闲代次未变则 `Prompt`、原活动 `Run` 仍存活则定向 `Steer`）交接并写 `Receipt.FollowUp`，不再解析斜杠；跨换 Run、回 idle、切叶或停止后迟到的派生文本只在可写时持久转暂存一次，不注入后继、不唤醒，关闭后迟到返回零写入（K01/K54/G82）。
- **Hook 隔离与限额**：`BeforeRequest`（默认 3s）在 L 侧请求前运行，非严格模式忽略失败/panic/超时段，`StrictBeforeRequest` 否决请求且零模型出网（`failed(hook_vetoed)`）；`AfterTool`（默认 2s）在工具落盘前改写模型可见 `Text`，原文自动存为审计 `RawBlob`（不改 `Status`）；`OnEvent` 走每会话 64 容量异步队列，慢消费丢事件计数且绝不阻塞 C/写盘，事件副本剥离 `Opaque`。所有回调统一 recover、独立超时，并共享 Runtime 级 **8 个隔离名额**——超时未真实退出的回调持续占额直至退出，名额满时快速失败，永不超发 goroutine（K05/G73）。
- **Skill 索引与 `skill://`**：`internal/skills` 合并内置、自定义 `SkillSource`、用户 `~/.gax/skills` 与项目 `.gax/skills`（优先级项目 > 用户 > 自定义 > 内置，同名记录 `Source`），解析失败单独记诊断不中断其余；`System` 注入稳定索引块，内置 `read` 支持 `skill://<name>` 与目录内 `skill://<name>/<rel>`（`os.OpenRoot` 防路径与符号链接逃逸）；`Config().Reload(ReloadSkills)` 原子刷新索引。
- **资源释放与回执有界（G73/G72/K45）**：`ManagedTool` 按构造逆序仅 `Close` 一次（含初始化中途失败已建实例）；协议工厂创建的 `ManagedProvider` 由 Runtime 租约持有，路由替换后等在途借用真实归还才在 worker 上 `Close` 一次，借用 `Options.Providers` 实例绝不关闭；热票据上限 1024（只淘汰已终结输入），淘汰后进入精确冷索引（内存上限 65536 条，满则对新 ID 失败关闭），同 `PromptID` 同内容命中原回执不重复执行、异内容 `ErrConflict`。
- **Headless CLI `cmd/gax`**（默认构建无 Kite/桌面依赖）：
  - `gax print [flags] "任务"`：非交互失败关闭审批，默认不确认目标时打印脱敏 `TargetID` 并退出 **2**（零网络发送）；`--confirm-target <精确 TargetID>` 或目标已持久确认后才发送。`--yolo` 仅设档位并告警，不授予工作区/目标权限；每次打开须显式 `--enable-workspace` 才启用工程授权。成功 **0**、任务失败 **1**、参数/配置/未确认 **2**、用户停止 **130**；助手正文写 stdout、工具摘要写 stderr，`--output-format json` 输出 JSON 终态。运行中 Ctrl+C 按原回执核对 `RunID` 发 `Abort(Interrupt)`，未接纳时按 `PromptID` 发 `CancelAdmission`。
  - `gax chat [--resume <id> --enable-workspace ...]`：行交互不自动续跑，运行中普通输入转 Steer；`/confirm-target`、`/confirm-summary-target`、`/approve` `/deny`、`/restore <id> staged|merge`（merge 展示草稿并要求确认）、`/jobs` `/cancel <job-id>`、`/resolve-job <id> <说明>`、`/flush`、`/cancel-compact <id>`、`/continue`、`/withdraw`、`/exit` 直达对应窄接口。
  - `gax sessions list`（只走 `Runtime.List`）、`gax sessions show <id>`（只读打开，原 CWD 删除也可查看，不执行不修复、不输出 `Opaque`）、`gax sessions resolve-job <sid> <jid> <说明>`（stdin `yes` 交互确认后离线 `Runtime.ResolveUnknown`，不发信号）。

1F 证据：`internal/skills/skills_test.go`、`internal/coding/hooks_1f_test.go`、`sdk/extension_1f_test.go`、`sdk/extension_lifecycle_1f_test.go`、`cmd/gax/cli_test.go`（含真实编译二进制退出码与 SIGINT、真实仓库读改测修续聊闭环与导入图检查）。未执行项（32 MiB 正文 LRU 与磁盘冷索引、桌面 S10、断电/故障全排列等）见 [.docs/batches.md](.docs/batches.md) §2.6。

### 1E 模型适配器、有限重试、模型目录与压缩

- **协议适配器与认证**：新增 Anthropic Messages 与 OpenAI Chat Completions 兼容适配器（SSE 流、工具调用/结果配对、`ToolChoice`、Thinking 档位/预算映射与 `Final.Notes`、`MaxOutput` 原样传递、错误分类矩阵与 `Retry-After`、ctx/onDelta 取消、公开 `model.Error` 不含密钥且无 `Unwrap` 链）和环境变量 `AuthResolver`（`Options.Auth` 可注入自定义解析器并收到冻结的 `TargetDescriptor`）。`Opaque`（Anthropic 思考签名）持久化在 `history.jsonl`，仅在 `Scope.TargetID` 与全部字段精确匹配时回放，跨目标剥离。
- **图片与能力边界**：工具 `Result.Images` 与用户图片按本次可见投影经 `Request.Attachments` 读取编码；`Artifacts/RawBlob` 不授权读取。不支持图片或无 reader 时发送前报 `ErrorUnsupported` 且零网络请求；伪造大小、未被引用的审计 Blob 均拒绝；请求结束/取消关闭泄漏流，重试重新签发 reader，请求结束后旧 reader 过期失效。
- **`internal/ai` 重试与预算**：每次底层 `Generate` 固定 `MaxAttempts=1`，逻辑请求默认预算 3 次 / 120s 窗口；只对 `Replayable=true` 的 `ErrorConnection/ErrorRateLimited` 且未产生可见输出/Partial 时按 `Retry-After`/指数退避重试，退避可被 Abort 立即打断；`CheckRoute` 在每次出网与退避前复核冻结 `TargetID` 与确认状态（退避中改端点零重试）。`StopLength` 即使有完整工具调用也整批拒绝（`failed(output_truncated)`、零执行零结果），仅显式 `Continue` 续跑。`ErrorContextOverflow` 可安全重放时执行一次内联压缩并重试一次（共享物理尝试账本，第二次溢出即失败）。
- **`models.yml` 目录与 `Runtime.Providers()`**：普通模式 `Providers()` 返回完整 13 方法 `model.Catalog`（`View / Reload / Protocols / Presets / SaveProvider / SetProviderEnabled / RemoveProvider / SaveModel / RemoveModel / SetDefaultModel / Impact / TestConnection`），`Options.ModelsFile` 可重定向路径，`Options.Protocols` 注册自定义协议（保留字/重名/缺工厂拒绝）。YAML 仅 snake_case 且 `yaml.Node` 定位未知/重复/类型错误行与列；损坏置 `LoadError` 并拒绝一切写（`ErrCatalogCorrupt`），`Reload` 修复恢复；`0600` 原子写 + `models.yml.lock` 跨进程 `flock` + 指纹/版本 CAS；移除用 HMAC `ImpactToken`（绑定目标、版本、指纹、排序 SessionID 集合与默认模型，等量换人亦冲突）；停用/删除命中默认原子清空默认，不改会话已存选择；`TestConnection` 前置拦截零调用、正常仅 `ping` 无工具无附件 `MaxAttempts=1` 15s Deadline 且原因脱敏。普通模式会话 `Config().Reload(ReloadConfig)` 同步重载目录；`OfflineDemo` 的 `Providers()` 为纯内存实现不触盘。
- **目标确认与路由**：目录网络目标以完整 `TargetDescriptor` 哈希生成 `TargetID`（含协议、端点、凭据来源、模型、世代），新建默认未确认，未确认请求 `failed(target_unconfirmed)` 零外发；同名换 Endpoint/凭据/协议/世代即使 `TargetConfirmed=false` 且旧 `ConfirmTarget` 报 `ErrStale`。支持自定义借用绑定测试保留兼容 `provider/model` ID。
- **累积压缩**：`HistoryControl` 开放 `Compact` 与 `CancelCompact`，`Snapshot.CompactID/Compacting` 可见。空闲压缩期间与新 Prompt、树操作、其他压缩互斥，`waiting` 拒绝；旧 OperationID 不误伤后继，调用方等待超时不取消摘要，`Close` 取消并收口不写空记录。切点保持完整工具组、沿祖先单调推进且不吞未消费 note；二次压缩继承前次摘要并只输入增量，模型投影只保留最新累积摘要一次加 `coversUpTo` 后消息并持久化到 JSONL（重开一致）。独立 `OpenOptions.SummaryModel` 须 `ConfirmSummaryTarget` 单独确认才外发。

1E 证据：`internal/providers/providers_1e_test.go`、`internal/providers/auth_target_test.go`、`internal/catalog/catalog_test.go`、`internal/ai/retry_test.go`、`internal/compact/cut_test.go`、`sdk/model_1e_test.go`、`sdk/model_recovery_1e_test.go`、`sdk/compact_1e_test.go`。未执行项（真实公网付费 API 联调、运行中手动压缩延迟登记与 85% 软阈值自动压缩、部分 K42/K38 全排列组合等）逐条列于 [.docs/batches.md](.docs/batches.md) §2.5。

### 1D 内置工具、持久 bash 与后台作业

普通模式（非 `OfflineDemo`）默认启用 `read / write / edit / glob / grep / bash` 六个内置工具（`AllowedTools` 可缩小范围，`Options.Tools` 可注入自定义工具；同名冲突报错列出 Source），`OfflineDemo` 保持纯内存不启用文件/Shell 工具：

- **文件工具**：`read` 返回内容版本（`gax-version: <sha256>`）、行范围与截断 Artifact 标记，图片经持久 Blob 后放入 `Result.Images`；`write` / `edit`（`replace` / `patch` 二选一 Schema）做写前内容指纹复核、写前 baseline/intended 证据 Blob 持久化、rename 前父目录与目标身份重核、写后真实 unified diff 与逐文件状态报告；写成功后写私有 `source="write_intent"` 审计记录。`.env` 等敏感路径与项目 `deny_paths` 覆盖读取、枚举和搜索。原生日志往返 `payload.images`。
- **并发调度与刷盘门**：助手声明 Sync 后才执行工具；同批槽并发运行、结果按真实完成物理 Append+Sync，模型投影严格按批次与声明 `ordinal` 配对；所有结果 Sync 后才进入下一次 `Generate`；三档审批、`yolo` 下的敏感路径硬拒绝与逐次强制确认、未决作业占用阻断在调度前/执行前复核。
- **工作区资源门**：Runtime 共享跨会话资源门（互斥预约表，整组原子授予、FIFO 公平、等待可取消且不持执行并发名额），实现已知/未知读写的 3×3 冲突矩阵与规范路径读写锁；有限后台/超时移交的作业把资源门持有到进程组回收。
- **持久 bash 与监督**：重执行短生命周期监督 helper 持真实子进程 `Wait` 句柄和关闭的启动闸（`starting` Sync → 创建子进程并阻塞在闸前 → 含进程身份的 `running` Sync → 放行），父进程异常退出时存活管道 EOF 触发受管进程组清理。持久非交互 bash 保留 `cd/export`；每命令独立 FIFO stdout/stderr + fd3 随机 token `END` 帧判定（不等 EOF，25ms 收敛窗口）。子进程使用白名单最小环境（剔除 `BASH_ENV`/`ENV`/导出函数与凭据变量）。
- **后台作业与核实**：前台超时默认把旧 Shell 进程组与资源门移交 `internal/jobs` 并先同步 `handoff` 再返回 `ResultOK + JobID`；有限作业结果写成 `note(source=job_result)`（活动同路径 Run 写 `advance=true` 模型可见文本并支持 `waiting` 唤醒，旧 Run/切叶写旁路），只在携带它的正常主请求成功后消费 `PendingJobs`。新增公开 `Session.Jobs()`（`List / Cancel / ReadOutput / ResolveUnknown`）与 `Runtime.ResolveUnknown`（原 CWD 失效也可离线核实，绝不只凭 PID 发信号）：缺终态作业重开为 `JobUnknown`，未决归属阻断冲突副作用、归档、删除和重绑；`bash mode=service` 每次强制交互确认，`yolo` 不豁免。
- **并发原语与 Provider 测试注入**：普通模式支持 `Options.Providers` 注入非保留字 `demo` 的借用 `ProviderBinding`（按 `OpenOptions.Model` 或 `SetModel` 路由），便于离线脚本驱动真实工具闭环；`Options.MaxToolConcurrencyPerSession / MaxToolConcurrencyRuntime` 生效。

1D 证据：`internal/tools/builtin_files_test.go`、`internal/shell/shell_test.go`、`internal/jobs/jobs_test.go`、`internal/gate/gate_test.go`、`internal/history/job_codec_test.go` 以及 `sdk/tool_builtin_test.go`、`sdk/tool_jobs_test.go`、`sdk/tool_late_and_k19_test.go`、`sdk/tool_crash_k51_test.go`、`sdk/tool_env_intent_test.go`。未执行项（真实网络 Provider 图片编码、`models.yml`、Hook 点位、项目级禁服务配置键、部分微秒级断电全排列等）逐条列于 [.docs/batches.md](.docs/batches.md) §2.4。

### 1C 文件会话、崩溃恢复与会话树

普通模式 `sdk.New(ctx, sdk.Options{DataDir: dataDir})`（`DataDir` 为空时用 `~/.gax`）默认装配 `internal/store` 的文件 Store / MetaStore / BlobStore 三端口；显式注入自定义 `Store` 时必须同时给出同源的 `Meta` 和 `Blobs`，否则在 Open 前返回 `ErrUnsupported`。1C 阶段普通模式的模型仍固定为内置离线 `demo/offline`，不访问外部模型 API；真实 Provider / `models.yml` 目录在 1E 接入。

已开放并经真实磁盘与故障注入测试验证的 1C 能力：

- `Open(Resume)` 可写重开与 `ReadOnly` 只读重开：跨进程 flock 生命周期守卫与独立 `history.lease` 写租约、`Generation/Offset` 条件写；只读不 Sync、不修复、不写 Meta、不加载项目执行环境，`Verified=Written=有效前缀、Synced=0`。
- 可写恢复顺序 `Sync 有效前缀 → 备份含坏尾的完整原件（history.corrupt-*.jsonl）→ 缺失工具项补 unknown, synthetic=true → Replace（新 Generation）→ Sync → ReconcilePending → SaveMeta`；Header `recoveryLeaf/recoveryCount` 在 Replace 后、SaveMeta 前崩溃时恢复选叶，二次重开幂等（字节与条目数不变）。
- `Meta.Pending` 对账：已持久化输入按 `inputId` 命中出队，未命中项按 Order 只转一次 Staged，不重发；重开与每次可写打开均不自动恢复工程执行授权（`WorkspaceEnabled` 初值 false，`WorkspaceSavedEnabled` 仅作偏好）。
- 失效与移动目录：只读按 ID 查看（原目录已不存在也可），可写路径不符、目录被同路径替换或 `WorkspaceID` 不符报 `ErrWorkspaceChanged`；关闭全部句柄后 `Runtime.Rebind` 独占校验旧绑定与新项目配置，清除启用、旧会话审批覆盖和发送确认。
- `Tree()`：`Navigate`（含空根 `Leaf==""`、`preserve/stage/replace` 三种草稿决定、`pendingNav` 在途拒绝与超时后继续提交一致）与 `Branch` / `Fork`（跨端口先持久复制引用 Blob 再 Append/Sync 日志、CAS Meta、发布 Manifest `ready`；失败副本保持不可见并清理）。切叶与核实旁路按路径隔离，核实 note 不推进叶、不进模型请求。
- `History()`（分期接口，1C 当前只含 `RecordVerification` 与 `Export`，`Compact/CancelCompact` 随 1E 实现再加入接口）：导出默认 `share` 文本脱敏、显式 `backup`（须 `IncludeBlobs=true` 且 Flush 一致）保留原生 JSONL（含 Opaque）与 Blob 并清除授权、写失败可 `rescue` 导出含未确认内存尾并在 manifest 标明水位与缺项；导出不改变源会话 `SaveErr`。
- Runtime 目录与生命周期：`List`（只读 `ListMeta`）、`Archive`、`Delete`（仅已归档、无打开实例/流/写者，先写 `deleting` 墓碑，按 Blob → Meta → Store.Delete 清理后写永久 `deleted` 墓碑，中断返回 `ErrCleanupPending` 并可按 ID 幂等重试）、`CollectBlobs`（离线独占、完整引用扫描，解析或读取失败零误删）、`OpenSessions`。
- Blob 配额与去重：单对象 ≤20 MiB，文件后端在根级阻塞 flock 下串行核额发布（每会话 512 MiB、数据根 4 GiB；同内容去重不重复计费；重开按已发布文件恢复用量；失败不留临时文件）。

1C 验收证据：`sdk/file_session_test.go`、`sdk/file_lifecycle_test.go`、`sdk/file_edge_test.go`、`sdk/file_boundary_test.go`（含真实子进程持有写租约与只读共享守卫）、`sdk/file_k06_test.go` 和 `internal/store`（含跨进程 flock 与 Blob 配额并发测试）。剩余未执行：完整工具/Shell 作业部分（1D）、`compact`（1E）、`models.yml` 与真实模型 Provider、`Options.Providers/Auth` 自定义装配、LRU 正文缓存淘汰后的 `ReadRange` 区间计量、逐点全排列断电注入与全量投影 fuzz；MCP、Headless CLI 和桌面窗口分别在后续批次接入。下表描述目标架构，接口按可用行为逐批开放。

| 文件 | 内容 |
|---|---|
| [DESIGN.md](DESIGN.md) | 设计规范 v1.12：意图基线、token、页面地图、交互与恢复状态、设计缺口台账 |
| [.docs/architecture.md](.docs/architecture.md) | 架构设计 v4.9：授权、数据、进程与事务边界，执行与恢复、扩展口、S1–S12 场景 |
| [.docs/go-kernel.md](.docs/go-kernel.md) | Go 内核设计 v2.9：公开签名、并发与存储协议、K01–K63 验收项、G01–G91 裁决 |
| [.docs/architecture-diagrams.md](.docs/architecture-diagrams.md) | 架构图索引 v2.9（另附跨层总览 [architecture-overview.svg](.docs/assets/architecture-overview.svg) 与 [architecture-deep-dive.svg](.docs/assets/architecture-deep-dive.svg)） |
| [.docs/batches.md](.docs/batches.md) | 实现批次拆分 v2.9：契约准备 0、内核纵向切片 1A–1F、桌面 2、按需扩展 3 |
| [.pen/gax.ax](.pen/gax.ax) | 38 页设计稿、14 个 symbol（位于 `.pen`，用画布工具预览） |
