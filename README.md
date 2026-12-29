# gax

设计稿与契约基线仓库（尚无实现代码）：Go 实现的桌面 Coding Agent，Kite 原生窗口（`github.com/amuluze/kite`，专为 gax 打造并随 gax 协同迭代）、双 Shell、精简核心。

| 文件 | 内容 |
|---|---|
| [DESIGN.md](DESIGN.md) | 设计规范 v1.9：意图基线、token、页面地图、组件规格、设计缺口台账 |
| [.docs/architecture.md](.docs/architecture.md) | 架构设计 v4.6：行为契约、内外部模型、权限边界、扩展口 |
| [.docs/go-kernel.md](.docs/go-kernel.md) | Go 内核设计 v2.6：公开类型与签名、goroutine 所有权、汇合协议、JSONL 格式 |
| [.docs/architecture-diagrams.md](.docs/architecture-diagrams.md) | 架构图索引 v2.6（另附跨层总览 [architecture-overview.svg](.docs/assets/architecture-overview.svg) 与 [architecture-deep-dive.svg](.docs/assets/architecture-deep-dive.svg)） |
| [.docs/batches.md](.docs/batches.md) | 实现批次拆分 v2.6：落地顺序与每批可验收边界 |
| [.pen/gax.ax](.pen/gax.ax) | 38 页设计稿、14 个 symbol（位于 `.pen`，用画布工具预览） |
