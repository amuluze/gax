# kite 组件需求清单（gax → kite）

> 状态: 历史快照（统计日期未记录，文内计数不可复算，见 `DOCUMENT.md` §6.3）
> 现行事实: gax 仍 pin `github.com/vivaui/viva` v0.7.1（`go.mod`）；本清单未随 2026-12-23 的设计变更更新
> 审批面: P0 / P1 的审批壳与审批弹窗已与设计不符——2026-12-23 起设计与稿件不再呈现审批与沙箱（`docs/design-gaps.md` DG-11、DG-14），相关需求按裁决结果调整

**基线**：gax master（viva 实现，backup 分支同源）；kite @ master（~4.4k 行）
**方法**：对 gax 消费的 viva API 做逐符号统计（96 个符号、约 900 处调用），映射到 gax 功能面，按优先级排列。符号名保持 viva 命名以便 kite 对表实现。

## 优先级总览

| 级别 | 解锁的 gax 功能 | 缺口规模 |
|---|---|---|
| P0 | 窗口模式最小聊天壳（会话/流式对话/composer/审批） | 中 |
| P1 | 会话列表树、设置页、命令面板 | 中 |
| P2 | 终端 rail（kitty/sixel 图片含）、浏览器 rail 交互 | 大 |
| P3 | 画布 rail 交互（点选/pan）、快捷键全集 | 中 |

---

## P0 — 窗口运行时与最小聊天壳

### 1. 跨线程投递（等价 `app.Delivery.Post`）⭐ 关键路径
gax 流式响应来自后台 goroutine，每 token 更新信号 → 需要线程安全唤醒。

**现状**：kite `Signal.Set` 无锁（`ui/reactive.go`），跨 goroutine Set 有数据竞争；但 `internal/macos/app.go:277` 的 `Window.Invalidate()` 已实现 `performSelectorOnMainThread:` 主线程投递——原语已存在。

**需求**（三选一或组合）：
- `ui.Post(fn func())`：fn 在主线程执行（内部走 Invalidate 同款机制），fn 里安全 Set 信号；
- 或 Signal 加锁 + Set 自动触发主线程 apply；
- 或暴露 `kite.Invalidate()` + 文档化「信号只能在主线程 Set」约定，gax 侧自建队列。

### 2. 页面模型（等价 `ui.PageConfig{View: func()}` 每帧模式）
kite 是 run-once 视图 + 信号。gax 的动态列表（聊天流条目数可变、会话树增删）需要动态分支/列表能力：
- `ui.Show(cond, view)` 已有——需要**列表版**：`ui.Each(signalOfSliceLen, func(i) view)` 或文档化「整段重建」的模式（信号驱动 Show 切换重建子树）。
- gax 可接受「items 变更 → 重建聊天列」的粗粒度模型（流式文本频繁更新时最好只重建文本节点——需要验证 kite 信号粒度对 Text 的更新是节点级还是整树级）。

### 3. 控件补齐
| viva 符号 | gax 调用 | 用途 | kite 现状 |
|---|---|---|---|
| `ui.Scroll`（状态保持） | 6 | 聊天流滚动（流式时贴底） | **缺**；需滚动容器 + `ScrollToBottom()`/贴底语义 |
| `ui.TextArea`（多行 + Enter 提交 + IME） | 1 | composer | TextInput 单行已有；需多行 + `OnSubmit`（engine.go:423 已有 onSubmit 内部钩子，需暴露）+ 中文 IME（CoreText 已支持绘制，输入法事件路由待确认） |
| `ui.Center` | 6 | 布局 | 缺（Row/Column+Align 可凑） |
| `ui.Wrap` | 6 | 工具卡标签换行 | 缺（低优先，可先不换行） |
| 主题 token（`gfx.DarkTheme` 成对：Background/Foreground/Muted/Border/Accent/Field） | 7+ | 全部配色 | kite Theme 已有明暗 token 成对 ✅（核对 token 名覆盖） |

### 4. headless 测试面（等价 `app.Driver` Snapshot）
gax 全部 UI 靠无窗口驱动测试（421 行 UI 测试）。kite `ui.NewTester` 已有 ClickText/Type/Press/HasText/Scene ✅——已覆盖大半。**缺口**：
- 流式更新后的重绘同步点（等价 Driver.Paint/Pump：手动驱动一帧 + 等待异步 Post 执行）；
- `Texts()` 断言已够起步。

---

## P1 — 会话列表 / 设置 / 面板

| viva 符号 | 用途 | 建议 |
|---|---|---|
| `ui.ListState/ListRow`（选中 + 行渲染回调） | 会话树（分支缩进 ⟳⑂、点击切换） | `ui.Select`/列表控件：kite 需「可点击行 + 选中态」；先用 `Button` 列 + 信号管理选中可凑 |
| `ui.Modal/ModalSpec/AlertDialog` | 审批弹窗、设置页、导出对话框、删除确认 | kite 缺 Modal；P0 阶段 gax 可用**内联审批行**（composer 上方按钮排）替代；正式 Modal 建议后补（Overlay + 蒙层 + Esc 关闭） |
| `ui.Select`（下拉） | profile/主题/页选择 | 缺；内联按钮组可凑 |
| `ui.Splitter(+State)` | 左会话列表 / 右聊天 可拖分隔 | 缺；先固定宽度 Column |

---

## P2 — 终端 rail（最大件）

终端 = 自绘等宽网格 + 输入路由 + IME + 图片。viva 侧对应 `codeeditor.Canvas`（RoleTerminal）+ `gfx.Canvas`：

### 自绘画布原语（`codeeditor.Canvas` 等价物）
```go
// 建议：kite 增加自绘控件类型
type Canvas struct {
    Role    Role                    // 终端无障碍角色
    Draw    func(dc *DrawContext)   // 每帧自绘（dc.Canvas + dc.Rect + dc.Theme）
    Key     func(KeyEvent) EventResult
    Scroll  func(ScrollEvent) EventResult
    Pointer func(PointerEvent) EventResult
    Text    func(TextInputContext) *TextInput  // 原生 IME
}
```
gax 调用的绘制原语（`gfx.Canvas`，114 处 KeyEvent 引用的宿主）：
- `LabelRuns/LabelRunsWithIdentity(identity, value, bounds, style, cellWidth, runs)`：等宽行按同样式分组绘制；**identity 驱动行级缓存重绘**（滚动只画入视口行——性能关键）；
- `MonoCellSize(size, face)` / `MonoBaseline`：格宽/行高/基线度量；
- `Fill(rect, color)`、`DrawBitmap/DrawBitmapRegion(bitmap, source, bounds)`（kitty/sixel 图片上屏）、`Clip/Unclip`；
- 键盘：`gfx.KeyEvent`（114 处引用：KeyEnter/Backspace/Left/Right/Up/Down/Tab/Escape/Home/End/PageUp/PageDown/Delete/Insert/F1-12/字母 + ModifierShift/Control/Alt/Meta 组合）→ 引擎编码（`internal/term/keys.go`）；
- IME：`window.TextInputContext`（标记光标格、preedit 文本覆盖显示、TextInsert/TextState 事件）——中文输入的关键；
- `gfx.EventResult`（Stop/Continue）。

### 其他
- `gfx.Bitmap{Pix(BGRA premul), Width, Height, Stride, ID, Version}`：图片纹理失效协议（ID/Version 驱动上传缓存）——gax 引擎侧已按此结构产出，kite 收下即可；
- `text/find`：scrollback 搜索（gax `term/search.go`）——小型，gax 可自带实现摆脱依赖。

---

## P3 — 浏览器/画布交互

- `ui.Image(bitmap)`：位图视图（browser rail 截屏帧显示；滚动容器内）；
- **指针路由**（见 `docs/upstream-viva-pointer.md`）：画布点选/pan、浏览器页面点击——Hit 级 Pointer/Wheel 回调或 ui 层 WebView facade；
- 画布导出无需 kite（gax 自有离屏渲染 + PNG 编码）。

---

## gax 侧承诺

- P0 落地后 gax master 即开始迁移：`internal/ui` 重写为 kite 信号模型，`cmd/gax` 的 `ui.Run(Deps)` 入口签名不变，headless 模式（纯 Go，零 viva）不受影响；
- term/agent/provider/store/tool/workspace/rails/canvas 包已零 viva 依赖（除 `gfx` 类型与 `text/find`，迁移时以 `internal/gfx` 本地类型替代）；
- 每个 kite 组件落地后，gax 侧以现有无窗口测试面（kite Tester）对齐回归。

## 附：viva 符号全量清单

完整 96 符号统计未入库（原会话产物已随会话结束消失）；头部高频：`gfx.KeyEvent`(114)、`ui.Button`(29)、`ui.Row`(19)、`ui.Text`(18)、`gfx.Modifier*`(100+)、`gfx.Key*`(300+)、`ui.TextField`(11)、`app.Delivery`(11)、`ui.Scroll`(6)、`ui.Select`(3)、`ui.Modal`(3)、`codeeditor.Canvas`(2)。
