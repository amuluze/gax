# Plan: gax 桌面对齐 `.pen/gax.ax`（按建议顺序，优先行为硬伤与弹层）

## 背景与权威
- `.pen/gax.ax`：版式、间距、颜色字面量、组件几何、弹层宽度与静态文案（`DESIGN.md` §1.1）。
- `DESIGN.md`：状态语义（停止/中断、单 Steer 通道、工具核实私有追加、Modal 宽度档 400/480/760、Esc 栈、焦点陷阱、§7.2 断点与最小命中区）。§8.3 `decided` 项补充的交互（如「已跳过」chip、待领取批处理、会话树通用列表）保留行为，不得删功能。
- 约束：`internal/ui` 只 import `kite/ui`（与 `ui/markdown`），不 import `kite/app`；信号写在 UI 线程；阻塞 SDK 调用走 worker。

## 共用契约（Foundation 先落地并编译通过）
- `internal/ui/icons.go`：`lucideIcon(name string, size float64, color func() kui.Color) *kui.Node`，覆盖 §5.5 全部 31 个图标（24×24 描边 2，`CapRound`/`JoinRound`），节点 `Key("icon-"+name)` 便于测试。
- `internal/ui/primitives.go`（方法均在 `*DesktopApp`）：
  - `fontScaleOnUI() float64` / `fs(base float64) func() float64`：字号随 `FontScalePctSig` 缩放。
  - `iconBtn(name string, size float64, fg func() kui.Color, key string, onClick func()) *kui.Node`：28×28 r8 透明底、NoShrink、Tooltip 由调用方按需补。
  - `chip(label func() string, tone func() string) *kui.Node`：pill `pad 2/8`、`text-2xs`、600 字重；tone ∈ `run|ok|err|warn|muted|plain`（muted=`bg-input`+`text-secondary`）。
  - `modalHeader(title string, onClose func(), key string) *kui.Node`：标题 `text-lg`/600 `text-primary` + 弹性 + 28×28 `x` 关闭（用于 `Dialog` `Title:""` 自定义头行）。
  - `secBtn(label func() string, key string, onClick func()) *kui.Node`：`bg-input` r8 h28 `pad 6/14` `text-sm`。
  - `priBtn(label func() string, key string, onClick func()) *kui.Node`：`accent` r8 h28 `pad 6/14` `text-inverse` `text-sm`/500。
  - `dangerBtn(label string, key string, onClick func()) *kui.Node`：`diff-red` r8 h28 `pad 6/14` `text-inverse` `text-sm`/500。
  - `dialogBoolBridge(read func() bool, write func(bool)) (*kui.Signal[bool], func(kui.DialogCloseReason))`：桥接非 bool 开关源到 `Dialog`。
- `Dialog` 用法：`Title: ""`（自绘 `modalHeader`），`Width` ∈ 400/480/760，`Height` 仅设置弹窗固定（`min(660, H-40)`，窄窗 560）。`Dialog` 自带遮罩吞点击、Esc 只关最上层、焦点陷阱与恢复。内层 `.Pad(4)` 补足到视觉 20px 边距（card 自带 Pad 16）。外层几何断言用 `ui-dialog-card`（宽=W、高=H）。
- `SessionController` 新增（`session_model.go`）：
  - `EnableDialogSig *kui.Signal[bool]`：首次启用工程操作弹窗开关（banner 按钮置 true，弹窗放窗口级 `buildSessionDialogs`）。
  - `ToolArgsSig *kui.Signal[map[string]string]`：callID → 参数摘要/原始 JSON，供工具卡参数列。
  - `VerifChoiceSig` / `VerifChoiceKeySig` / `VerifBusySig`：待核实两步选择（`applied|not_applied|partial`）+ 记录中防重入；`RecordVerification` 内部写 `VerifBusySig`。
  - `CancellingAdmissionSig *kui.Signal[bool]`：取消首条接纳在途。
  - `SetModel(sel session.ModelSelection, onDone func(error))`：worker 执行 `Config().SetModel`，完成经 `postUI` 刷新快照并回调；选中当前已确认模型时传 `snap.TargetID` 避免清空 `ConfirmedTargetID`；失败不关弹窗并写 `ActionErrSig`。
  - `PrimaryButtonAction()`：`StateWaiting`（后台等待）也走停止 `Abort(..., Interrupt)`，与 `StateRunning` 同圆钮停止。
- `DesktopApp` 新增（`app.go`）：
  - `SystemDarkSig *kui.Signal[bool]` / `SetSystemDark(dark bool)`：解析 `ThemeModeSig=="system"` 的有效暗色；`AppOptions.SystemDark func() bool` 由 `cmd/gax/desktop.go` 注入。
  - `LoadStateSig *kui.Signal[string]`（`""`/`"loading"`/`"failed"`）与 `LoadErrorSig *kui.Signal[string]`，`ResumeSession`/`openSessionWorker` 维护；`RetryLoadSessionOnUI()` 重试上次恢复 ID；`AppNoticeSig`/`AppErrSig` 在主视图有可见渲染。
- 标签（`labels.go`）：`RunStopped` 且 `Reason` ∈ `user_abort|canceled` → `已停止`，其余 `RunStopped` → `已中断`；`ToolStatusInfo` `ResultDenied` → `warn`；`RunChipLabel` 空闲/已完成返回 `""`；`StateStopping` 返回 `正在停止`；`ContextPercentText` 只返回 `N%` 或 `—`（估算标注放浮层首行）；`ContextBarTone(u)` → `accent|warn|diff-red`。

## 并行切片（文件互斥）
1. Overlays（负责 `view_overlays.go`、新增 `view_session_dialogs.go`、`overlay_dialog_test.go`）：
   - 全部改 `Dialog`：palette（480，聚焦搜索框 `palette-input`，`PaletteIndexSig` 高亮当前行 bg-input，分「当前工作区」/「会话」两组，行尾快捷键，页脚 `↑ ↓ 选择　回车执行　Esc 关闭`，点击项后键盘 Enter 也走 `RunPaletteItem`）；model-picker（标题「选择下一条消息的模型」，当前请求行 mono，当前会话项标「下一条」/bg-input，全局默认标「全局默认」，规则句，页脚「打开模型设置」「取消」，点击调新 `SetModel` 成功才关）；tree dialog（480）；provider-add（480、modalHeader、副标题紧随标题、bg-card r10 表单卡、模式下拉排除 demo、预设按 `GroupLabel` 分组可展开面板并带 `Key("pg-settings-model-presets")`、字段整行宽）；remove provider/model（400，`diff-red` 按钮，标题用显示名——`catalog_settings.go` 由 Settings 负责 `pi.Title` 改显示名，Overlays 只渲染 `pi.Title`/`pi.Detail` 不加多余统计行）；其余确认弹窗宽 400、右对齐按钮。
   - 新增 `buildSessionDialogs()`（挂到窗口 Dialog host）：`ShowPendingPanelSig` 管理待发 480 弹窗（`pg-queue` 待发视图：「管理待发」标题+序号+分组头+说明+撤回（已认领禁撤）+底注；`pg-queue-staged` 暂存视图：「暂存 N 条」+「不会自动执行」+说明+每行文本/「来自 调整方向 · 未投递」+「编辑」切输入+「移除」红+「重新提交」accent+底注；保留 Restores 待领取转入暂存/合并草稿入口）与 `EnableDialogSig` 首次启用 480 弹窗（`modalHeader`、`frm-desc`、模式行 + 三行影响文案 + 信任提示 + 取消/「启用并继续」`btn-enable-workspace`）。同时 `buildOverlays` 由父代理统一调用 `buildSessionDialogs`。
2. Settings（负责 `view_settings.go`、`catalog_settings.go`、`settings_view_test.go`）：
   - `buildSettingsOverlay` 用 `Dialog`（760 × `min(660, VH-40)`，8c00 时 760×560；导航 200、右上 `modalHeader` 关闭、内部 header 固定 body Scroll）；保留 `settings-nav-<tab>`（`archive` 内部值不变）、`btn-reload-catalog`、各测试 Key（`btn-add-provider`、provider card `provider-<id>`、`test-conn-<id>` 等）。
   - `CatalogState`：服务商展开 `ExpandedProviderSig`（默认展开第一个服务商；无模型服务商默认展开添加模型表单 `ActiveFormForSig`），`pi.Title` 用 `p.Spec.Name` 显示名，`buildImpactDetail` 带服务商显示名与模型数；添加模型增 `NewModelContextSig`（默认 200000）/`NewModelOutputSig`（默认 8192）输入并真实落库，空服务商模型列表默认展开表单；`缺密钥` 服务商「设为默认」禁用。
   - 常规/终端/快捷键/会话归档/关于按 `.ax` 几何、值框（180×30）、键帽、两行归档行、关于品牌块与右侧版本胶囊（`v1.5.2`、`1.26`、`~/.gax`、`motty · Apache-2.0`、`Noto Sans SC · OFL`）对齐；数据目录显示 `~/.gax`（或 home 缩写）；审批标签统一 `读写自动` / `写与执行都询问` / `全部自动`（同步 `labels.go` 由父代理改 `ApprovalLabel`? — 为避免改父文件，`ApprovalLabel` 保持键映射或父代理统一改为 `写与执行都询问`；父代理负责 `labels.go` 改 `ApprovalLabel` 为 `写与执行都询问`，Settings 的 Select 列表同步用这三个字面量）。
3. Chat（负责 `view_chat.go`、`chat_view_test.go`）：
   - 移除稿外会话页头栏；保留启用 banner（按钮 `btn-open-enable-workspace` 打开 `ctrl.EnableDialogSig`，弹窗本体由 Overlays 负责）；审批卡/目标确认/压缩/保存错误等状态条带保留必要行为但按卡几何收紧。
   - 消息列 `chatwrap` `PadXY(24,16)` 居中、内列宽 `min(840, 可用宽)`；按历史顺序交错渲染工具卡（按 `message.Call.ID` 匹配 `CardsSig`/`ToolArgsSig`），用户气泡右对齐最大宽 80%（`accent-soft` r12 `pad 10/12`）；末尾运行提示行（点/空心环 + 文案：正在生成…/等待确认/等待后台命令/正在停止…/已停止/已中断（`session_closed` 加「· 应用退出时任务未完成。」）/已完成）；加载态显示「正在载入会话…」。
   - 工具卡 `bg-card` r8 `pad 8/12` gap 8：图标映射（read→file-search, bash→square-terminal, edit/write→file-pen, glob→folder-open, grep→text-search，其余 file-search）13 accent；名称 mono `text-sm`/600 `text-primary`；参数 mono `text-sm` `text-secondary` 单行省略；edit/write 有输出时 `+N -N`；chip `text-2xs`/600；大小（`formatBytes` 或耗时若可得）mono `text-xs` `text-tertiary`；chevron-down/up 展开；整头行可点（`ToggleCardExpand`）；输出块 `bg-input` r8 `pad 8/10` mono `text-xs` lineHeight ~17.6，超 16 行块内 `Scroll` 定高；`pg-tool-unknown` 自动展开并渲染原因句/路径/「查看变更」/三选一（Key 保持 `verify-applied-<key>`、`verify-not-<key>`、`verify-partial-<key>`，只改选择信号不落库）+ 核实说明 `TextInput`（绑定 `VerificationNoteSig`）+ 「记录核实结果」（Key `btn-save-verification-<key>`，点击调用 `RecordVerification` 落库并防重复）+ 暂缓提示；composer 上方非阻塞提示「单个工具结果待核实，不阻塞会话；记录后不会自动重试。」。
   - 错误卡 `bg-card` r8 `pad 8/12`：头行 `circle-x` 13 `diff-red` + 「运行失败」`text-sm`/600 `text-primary` + 弹性 + 「继续请求」（`btn-continue-run`，仍走 `SafeContinue`）/「立即压缩」/「重试保存」；原因 mono `text-xs` `text-secondary` + 「从上次工具结果继续请求模型，不会重跑测试。」；`CompactErrSig`/`ActionErrSig` 单独普通提示行，不混进运行失败卡。
   - 审批卡 `bg-card` r10 `pad 12/14` gap 8：图标+「需要确认：执行命令」+ 模式 chip；来源/影响；参数块 `bg-input` r8 mono `text-xs`；右对齐「拒绝」（次级）/「允许」（accent，保留 `allow-<id>`/`deny-<id>` Key 和 `pg-waiting` Key）；常驻或过期提示「请求过期或运行撤销后不能再应答。」。
   - Composer：容器 `Padding 8/24` 居中，宽 `min(840, ...)`；待发/暂存/待领取摘要独立成行在输入卡**上方**（`bg-card` r8 pad 8/12：待发 `待发 N 条`+`下一安全边界生效`+`管理待发` `btn-manage-pending` + `下一条 · 调整方向：<首条>`；暂存 `暂存 N 条`/`停止后未投递，不自动发送`），不再内嵌队列管理面板；卡体 `bg-card` r14 pad `10/16/12/16` gap 10：上下文行（`text-2xs`/500 mono 宽 28 百分比 + 2px `bg-input` r1 轨道 + `ContextBarTone` 填充，宽 = 轨道×pct/100，`0%`/未知不画；悬停/聚焦弹 `Popover` `PopoverTop` 浮层显示 3 行 token 文案 + 「立即压缩」/「取消压缩」按钮，不占布局）→ 输入行（`text-cursor-input` 15 `text-tertiary` + 透明背景无边框 TextArea 绑定 `DraftSig`，Key `composer-input`，占位按状态切换：默认 `向 gax 描述任务，⌘回车发送。运行中投递调整方向。`、载入中 `载入后可继续输入。`、失败 `载入失败，暂不可发送。`）→ 底栏 gap 14 高 30：`sparkles` 14 accent + 模型名 `text-md`/500 + chevron-down 12 的模型按钮（`btn-model-picker`）+ `git-branch` 12 + mono 分支文本（无分支字段时 `main`? 不伪造：无分支时不画分支文字或显示工作区目录基名? 用 session branch 字段若无则不画文本——保持 git-branch 图标仅在已知分支时显示）+ 弹性 + 快捷键提示（运行中 `⌘回车 投递调整方向`，空闲 `⌘回车 发送`）+ 30×30 r999 圆钮（`btn-primary-send`：图标节点 `Key("icon-arrow-up")` 或 `Key("icon-square")`，配色保持现有正确逻辑，`StateRunning|StateWaiting` 为停止，Admitting 为取消提交，Stoppings/取消在途禁用）。
   - `pg-model-unavailable`：无可用模型时（无全局默认且 session Model 为空，或目录无可用模型）composer 上方提示「尚无可用模型。添加模型或检查密钥后再发送，草稿会保留。」+「打开模型设置」按钮，模型 chip 显示「无可用模型」，发送禁用 `bg-input`+`text-tertiary`；`pg-workspace-missing`（`s.ReadOnly` 或目录不可用）：composer 位置显示「工作区不可用，只能查看历史」+「重新绑定」按钮（调 `a.RequestRebind`）+ 路径；载入失败时显示「无法载入会话 / 重试载入」卡（`RetryLoadOnUI`）。同时渲染 `AppNoticeSig`/`AppErrSig` 可见提示条（或在 shell 层渲染——约定由父代理在 shell 主区渲染全局 `AppNoticeSig`/`AppErrSig`，Chat 不重复）。

## 文案冲突裁决（按 `.ax` 为文案原文所有者 + 保持行为契约）
- 审批三档下拉项：`读写自动` / `写与执行都询问` / `全部自动`（`DESIGN.md` §5.4 明定三档名）；常规页说明按 `DESIGN.md` §6.4 或 `.ax` 冲突处取 `.ax` `s-apr-desc`「读取与写入自动允许；执行命令前请求确认。」（去掉与工程启用状态混淆的前缀，同时保留工程启用按钮说明）。
- 首次启用说明句：保留 `DESIGN.md` §6.4 会话路径确认句（行为契约要求按会话确认路径与审批规则），放在 `.ax` 480 弹层结构内；说明下补 `可在 设置 → 常规 中随时修改。`。

## 验收
- `CGO_ENABLED=0 go test ./internal/ui -count=1`、`-tags desktop` `go test ./internal/ui ./cmd/gax`。
- `go vet ./internal/ui`、`kite vet ./internal/ui`。
- 真机 `TestNativeWindowVisualCapture` 扩展截图覆盖：`pg-new`（含输入卡与横排建议）、`pg-first-run`、`pg-run`/`pg-completed` 会话与工具卡、`pg-waiting`（如可构造）、`pg-queue` 弹窗、`pg-command-palette`、`pg-rail` 与 `pg-narrow`（800×600 真终端 rail）、设置常规/模型/关于/窄窗、模型选择/命令面板。逐张目检核对颜色、几何、无越界裁切。
