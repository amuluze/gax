# gax 设计缺口台账

> 最后更新: 2026-12-23
> 规范正文: `DESIGN.md`；稿件: `.pen/gax.ax`（26 页）；实现: `internal/ui`；画布: `internal/canvas`
> 条目结构、状态枚举与生命周期: 技能 `design` 的 `references/design-spec.md` §8.3

状态枚举：`open`（已确认、未处理）/ `decided`（已裁决、待实施）/ `fixed`（已修复、附验证证据）/ `wontfix`（裁决不处理、附理由）。修复一条、更新一条；裁决为长期规则的内容回写 `DESIGN.md`，本台账只留指向。

## 1. 当前缺口

### 1.1 稿件与规范（`.pen/gax.ax` ↔ `DESIGN.md`）

| 编号 | 问题 | 状态 | 证据 | 影响 | 处置结论 |
|------|------|------|------|------|----------|
| DG-08 | 圆角档位（6 / 8 / 10 / 12 / 14 / 999）未入稿顶层 tokens，稿内为字面量 | open | 稿内 `cornerRadius` 字面量；`internal/canvas/render.go` `renderBox` 只读 `float64` | 圆角无法与实现逐项对账 | 阻塞于画布：`cornerRadius` 支持 token 引用后再登记 `radius-*`（`DESIGN.md` §4.6） |
| DG-09 | 标题栏、侧栏、输入窗口、状态条、设置弹窗壳逐实例复制，未抽 symbol | open | 各 session 页与设置分类页；`internal/canvas/layout.go` `layoutSubtree` 只读 `children`，不展开 symbol | 改一处需同步多页 | 阻塞于画布：先补 symbol 展开，否则画布 rail 与 `-export-pages` 把实例渲染为空 |
| DG-10 | 用户气泡无最大宽度（规范为列宽 80%） | open | 节点 `r-userbubble` 等；gax 布局尺寸只有 fixed / fill / fit（`layout.go` `sizeModeOf`），无 min / max 约束 | 长消息占满整行 | 阻塞于布局引擎；在此之前稿内气泡文案保持单行 |
| DG-11 | `docs/plans/001-mvp-rewrite.md` §5 第 5 条写审批为模态弹窗，稿为流内审批卡 | decided | 重写方案 §5；稿 `pg-approval`、`pg-stopped` | 规范采用稿（审批卡），方案与稿不一致 | 回写重写方案 §5 与 §8 |
| DG-23 | 设置各分类的内容为拟定：终端、会话、关于的全部行，以及模型、主机表单的字段与文案 | open | 稿 `pg-settings-terminal`、`pg-settings-sessions`、`pg-settings-about`、`pg-settings-model`、`pg-settings-hosts`；`DESIGN.md` §5.4 标「拟定」 | 未经确认的设置项不得实现 | 用户逐行确认后回写 §5.4 并去掉「拟定」；不采纳的行从稿中删除 |
| DG-24 | 稿件方言与 axiom `axSchema` 1.6 严格键集不一致：`frame` 带 `name`、`icon` 用 `width` / `height`（schema 为 `size`）、`text` 带 `textGrowth`、`lineHeight` 写数值（schema 为 `{unit, value}`） | open | axiom 公开导出 `apps/desktop/src/agent/design/axSchema.ts` 的 `AX_ALLOWED_KEYS`；gax `internal/canvas` 只按现有方言读取 | 同一份稿过不了 axiom 画布的严格校验 | 待裁决以谁的方言为准；裁决前新页沿用现有写法 |

### 1.2 实现与规范（`internal/ui`、`internal/canvas` ↔ `DESIGN.md`）

| 编号 | 问题 | 状态 | 证据 | 影响 | 处置结论 |
|------|------|------|------|------|----------|
| DG-12 | 主题取 Viva `gfx.DarkTheme()`（冷灰、墨色 primary），未消费稿 token，无亮色主题 | open | `internal/ui/app.go` `Run` | 颜色体系与 `DESIGN.md` §4 不一致 | 由 token 表映射组件库主题；补亮色 |
| DG-13 | 无 44 标题栏 / 会话标签页 / 圆角主卡片 / 底部状态条；侧栏含「分支 / 重试 / 新会话」按钮行；rail 宽 420 | open | `internal/ui/app.go` `Model.page`、`Model.chatPane` | 骨架与 `DESIGN.md` §5.2 不一致 | 按 §5.2 重排 |
| DG-14 | 审批为 `ui.AlertDialog` | open | `internal/ui/gate.go` `Approve`；`internal/ui/app.go` `Model.approvalDialog` | 与 §5.3 审批卡不符，打断消息列 | 改为流内审批卡 |
| DG-15 | 输入窗口无上下文行、模型 chip、排队指示、圆形发送 / 停止按钮；发送为文字按钮 | open | `internal/ui/app.go` `Model.chatColumn` | 与 §5.3 不一致 | 按 §5.3 重做 |
| DG-16 | 工具卡为「工具 <name>」粗体 + 文本，无图标、chip、耗时、展开 | open | `internal/ui/app.go` `Model.renderItem` | 工具状态不可辨 | 按 §5.3 重做 |
| DG-17 | 设置为 520 宽 Modal，仅 profiles 列表与表单 | open | `internal/ui/settings.go` `Model.settingsModal` | 与 §5.4 设置弹窗不符 | 按 §5.4 重做；profiles 归入「模型」分类 |
| DG-18 | 命令面板为 420 宽 Modal + 描边按钮，无键盘导航 | open | `internal/ui/palette.go` `Model.paletteModal` | 与 §5.4 不符 | 按 §5.4 重做 |
| DG-19 | 终端 rail 字号 13 / 行高 18 / 内边距 8×6 | open | `internal/ui/termview.go` 常量 `termFontSize` / `termLineH` / `termPadX` / `termPadY` | 与 §5.3 不一致 | 对齐 `text-xs` / 行高 1.6 / 内边距 12 |
| DG-20 | gax 画布渲染保真度不足以做视觉验收：`ellipse` 画成矩形、`icon` 画成色块，不渲染 `stroke` / `shadow` / `clip` / `textAlign`；`drawRounded` 的角部判定 `r.Max.X-1-int(radius)` 少 1px，半径 ≤ 4px 的圆缺角 | open | `internal/canvas/render.go` `renderBox` / `drawRounded`；2026-12-23 导出 `pg-stopped`，节点 `ab-hint1-dot` 的空心环只剩左侧弧 | 画布 rail 与 `-export-pages` 看到的不是设计本身 | 画布渲染器补 ellipse / icon / stroke 并修 `drawRounded`；在此之前以 `DESIGN.md` 文字规格为准，不用画布导出判定形状类验收 |
| DG-21 | 内嵌字体子集只有 994 个码位：既有页缺 9 字（哈 尽 形 捷 牌 贴 遍 遮），本次新增页再缺 20 字（↑ ↓ 匹 去 坏 掉 暗 植 气 池 泡 珀 琥 磁 绘 识 铃） | open | `internal/canvas/assets/NotoSansSC-Regular-subset.ttf` 的 cmap；仓库无子集再生成脚本 | 画布 rail 与导出 PNG 中这些字显示为空白 | 由稿内文案重建子集并留再生成脚本；验收时用 `GAX_CANVAS_FONT` 指向全量字体（本次用 `/System/Library/Fonts/Supplemental/Arial Unicode.ttf`） |
| DG-22 | gax 画布布局方言静默丢语义：`padding` 非数组被忽略（`expandPadding`）、尺寸不支持百分比与 min / max、`cornerRadius` 只读数值、不展开 symbol | open | `internal/canvas/layout.go` `expandPadding` / `resolveSize`；`render.go` `renderBox` | 稿里的简写在该画布上不报错也不生效 | 画布侧补齐或把方言写进校验并报错；稿内已全部改用 4 项数组与 px 数值（DG-25） |

## 2. 测量记录

对比度按 WCAG 2.x 相对亮度计算；soft 底按叠在 `bg-card` 上合成。测量日期 2026-12-23，针对 `.pen/gax.ax` 当前 token；一次性计算，脚本未入库。首版（2026-12-22）有两行与复测不符（完成 chip 亮色记 4.88，失败 chip 暗色记 4.48），以本表为准。

| 组合 | light | dark |
|------|-------|------|
| `accent` 文字 / `bg-sidebar` · `bg-main` · `bg-card` · `bg-input` | 4.75 · 5.11 · 5.47 · 4.67 | 6.91 · 7.33 · 6.39 · 5.46 |
| `accent` 文字 / `accent-soft` 叠 `bg-card` | 4.50 | 5.09 |
| `text-inverse` / `accent` | 5.11 | 7.76 |
| `diff-red` / `danger-soft` 叠 `bg-card` | 5.10 | 5.01 |
| `diff-green` / `success-soft` 叠 `bg-card` | 5.27 | 4.77 |
| `warn` / `warn-soft` 叠 `bg-card` | 4.64 | 6.84 |
| `text-tertiary` / `bg-input` | 4.89 | 4.75 |
| `text-tertiary` / `bg-hover` | 4.55 | 4.88 |
| `text-secondary` / `text-tertiary` | 1.263 | 1.141 |
| `term-dim` · `term-green` · `term-text` / `term-bg` | 6.93 · 7.44 · 17.51 | 6.93 · 7.44 · 17.51 |
| `accent` 图标 / `bg-active`（非文字，底线 3:1） | 3.48 | 4.36 |
| `bg-active` / `bg-sidebar` | 1.368 | 1.586 |
| `bg-hover` / `bg-sidebar` | 1.096 | 1.234 |

修复前（2026-12-22，旧 token）：`accent` 文字 3.19–3.74、`text-inverse` / `accent` 3.49、`diff-red` / `danger-soft` 4.33 / 4.48、`text-secondary` / `text-tertiary` 1.033、`text-tertiary` / `term-bg` 3.45、`bg-input` / `bg-sidebar` 1.018。余量最小的一项是亮色 `accent` 在 `accent-soft` 上（4.50），再调亮 `accent` 前先复测。

## 3. 历史变更记录

| 日期 | 条目 | 问题 | 修复 | 验证证据 |
|------|------|------|------|----------|
| 2026-12-22 | DG-01 – DG-19 | 建账（随 `DESIGN.md` 首版） | — | — |
| 2026-12-23 | DG-01 fixed | 亮色 `accent` 作小字文本与 `text-inverse` 的底不达标 | `accent` 亮 `#0D9488` → `#0F766E`，`accent-soft` 亮同步为 `#0F766E24` | §2：4.67–5.47 与 5.11；亮色导出 `pg-new`、`pg-approval` 目检 |
| 2026-12-23 | DG-02 fixed | 失败 chip 文字在 `danger-soft` 上不达标 | `diff-red` 亮 `#C4342B` → `#B32B22`，暗 `#F4716B` → `#F57F79`（暗色首版记 4.48、复测 4.54 临界，故一并调整） | §2：5.10 / 5.01 |
| 2026-12-23 | DG-03 fixed | 亮色 `text-secondary` 与 `text-tertiary` 不可分辨 | `text-secondary` 亮 `#66645D` → `#59574F` | §2：1.263 |
| 2026-12-23 | DG-04 fixed | 标题栏激活 rail 按钮亮色不可见；壳面 hover / 按下无 token | 稿登记 `bg-hover`（亮 `#E6E5E0`、暗 `#2D2C2A`）与 `bg-active`（亮 `#CFCECA`、暗 `#3E3D3B`）；`t-tb-term` 底改 `$bg-active` | §2：`bg-active` / `bg-sidebar` 1.368（原 1.018）；亮色导出 `pg-rail` 目检 |
| 2026-12-23 | DG-05 fixed | 终端 rail 用主题 token，亮色取值在 `term-bg` 上不可读（横幅 3.45:1，命令文字近乎不可见） | 稿登记 `term-text` / `term-dim` / `term-green`（两主题同值）；`t-term-l1` / `p1` / `c1` / `l3` / `p2` 改引用 | §2：6.93 / 7.44 / 17.51；亮色导出 `pg-rail`、`pg-ssh` 目检 |
| 2026-12-23 | DG-06 fixed | 上下文条填充写 `"12%"`，与标签不符且 gax 不解析百分比（填充宽 0） | 填充改为 px：0% 无填充节点、5% = 41、8% = 35、12% = 99（轨道宽按 JetBrains Mono 0.6em 估算） | 明暗导出 `pg-run` / `pg-approval` / `pg-rail` 目检：填充可见且与标签一致 |
| 2026-12-23 | DG-07 fixed | 稿未覆盖 12 类页面与三态 | 新增 20 页：`pg-ssh`、`pg-browser`、`pg-canvas`、`pg-palette`、`pg-palette-empty`、`pg-export`、`pg-confirm`、`pg-failed`、`pg-stopped`、`pg-loading`、`pg-first-run`、`pg-narrow-rail`、`pg-min`、`pg-settings-model`、`pg-settings-terminal`、`pg-settings-keys`、`pg-settings-sessions`、`pg-settings-hosts`、`pg-settings-hosts-error`、`pg-settings-about` | `gax -ax .pen/gax.ax -export-pages` 明暗两主题各 26 页全部导出并逐页目检；结构检查：2623 个节点 id 唯一、`$token` 引用全部有定义、无字面色、无未知键 |
| 2026-12-23 | DG-25 fixed | 稿内 6 处 `padding` 不是数组（4 处 `"padding": 0`、2 处 `"padding": "$space-4"`），ax schema 要求数组，gax 画布直接忽略 | 删除 `padding: 0`；设置关闭按钮去掉 `padding`（居中由 justify / align 提供） | `AX_ALLOWED_KEYS` 与 `AxNode.padding?: Array`；gax `expandPadding`；`pg-settings` 前后渲染逐像素一致（暗色 0 px 差异） |
| 2026-12-23 | DG-20 – DG-22、DG-23、DG-24 | 建账（随本次补页与画布取证） | — | — |
