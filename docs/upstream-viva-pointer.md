# Viva 上游需求：自绘控件的指针事件路由

**状态**：待提给 Viva 上游（v0.7.1）
**最后核实**：2026-12-21（viva v0.7.1 源码；评估记录见 `docs/plans/001-mvp-rewrite.md` §8 Phase 6「指针命中透传」）
**受益**：gax 浏览器 rail（链接点击/滚轮/输入透传页面）、画布 rail（节点点选/框选/pan）

## 现状（已核实 v0.7.1 源码）

1. `codeeditor.Canvas`（`ui/codeeditor/canvas.go`）有 `Pointer func(gfx.PointerEvent) gfx.EventResult` 字段——**终端画布已有指针回调**，但 `ui.Box`/`Slot` 通用层没有：
   - `ui/facade.go` 的 `Hit(HitOptions)` 无任何指针回调字段；
   - 页级只有键盘（`ui.Actions`，`Host.OnPointer` 存在于 base 层但不经 facade 暴露给页面回调）。
2. 自绘控件拿不到指针坐标 → 依赖命中点击坐标的交互（画布点选、浏览器页面点击）无法实现。
3. WebKit 路线存在但不可达：`app.WebHost`/`app.WebView`（`app/web.go`，两步宿主 + `canvas.NativeView(id, rect)` 挖洞 + `window.viva` bridge）是 **app 层** API，`ui` facade 未暴露——ui.Page 模型下无法混入原生 WebView。

## 请求（两条任一即可解锁）

### 方案 A：Slot/Control 级指针路由钩子

```go
// 建议：HitOptions 增加指针回调（与 Key/Scroll/Text 同型）
type HitOptions struct {
    // 现有字段……
    Pointer func(gfx.PointerEvent) gfx.EventResult // 按下/移动/释放路由到此命中区
    Wheel   func(gfx.ScrollEvent) gfx.EventResult  // 滚轮
}
```

语义要求：
- 回调收到**控件局部坐标**（或附带全局 + 局部），绘制期命中区在层内保持原 z 序；
- `EventResult` 与键盘一致（Stop / Continue）；
- headless Driver 的 Snapshot 可回放指针事件（测试面，与 Click 对应）。

### 方案 B：ui 层 WebView facade

```go
// 建议：ui 暴露原生网页视图槽（app.WebHost 的 facade 化）
func WebHost(cfg WebHostConfig) *WebHost           // 窗口线程创建
func (h *WebHost) Open(cfg app.WebViewConfig) (*WebPage, error)
func WebPageView(page *WebPage) Box                // 绘制为 NativeView 洞 + 指针直达页面
```

gax 浏览器 rail 即可从「CDP 截屏帧 + 无输入」切换为「真 WebView + 原生交互」，CDP 退为辅助（打印/截图/自动化）。

## gax 侧已备

- 画布 rail：布局树/盒模型/导出全就绪（`internal/canvas`），只缺命中→节点映射的坐标入口；
- 浏览器 rail：CDP 客户端完整（导航/历史/截屏），`Input.dispatchMouseEvent` 等透传命令已预留，只缺屏幕坐标来源。
