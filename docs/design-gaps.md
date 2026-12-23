# gax 设计缺口台账

> 最后更新: 2026-12-23
> 规范正文: `DESIGN.md`；稿件: `.pen/gax.ax`（34 页）；实现: `internal/ui`；画布: `internal/canvas`
> 条目结构、状态枚举与生命周期: 技能 `design` 的 `references/design-spec.md` §8.3

状态枚举：`open`（已确认、未处理）/ `decided`（已裁决、待实施）/ `fixed`（已修复、附验证证据）/ `wontfix`（裁决不处理、附理由）。修复一条、更新一条；裁决为长期规则的内容回写 `DESIGN.md`，本台账只留指向。

## 1. 当前缺口

### 1.1 稿件与规范（`.pen/gax.ax` ↔ `DESIGN.md`）

| 编号 | 问题 | 状态 | 证据 | 影响 | 处置结论 |
|------|------|------|------|------|----------|
| DG-08 | 圆角档位（6 / 8 / 10 / 12 / 14 / 999）未入稿顶层 tokens，稿内为字面量 | open | 稿内 `cornerRadius` 字面量；`internal/canvas/render.go` `renderBox` 只读 `float64` | 圆角无法与实现逐项对账 | 阻塞于画布：`cornerRadius` 支持 token 引用后再登记 `radius-*`（`DESIGN.md` §4.6） |
| DG-09 | 标题栏、侧栏、输入窗口、状态条、设置弹窗壳逐实例复制，未抽 symbol | open | 各 session 页与设置分类页；`internal/canvas/layout.go` `layoutSubtree` 只读 `children`，不展开 symbol | 改一处需同步多页 | 阻塞于画布：先补 symbol 展开，否则画布 rail 与 `-export-pages` 把实例渲染为空 |
| DG-10 | 用户气泡无最大宽度（规范为列宽 80%） | open | 节点 `r-userbubble` 等；gax 布局尺寸只有 fixed / fill / fit（`layout.go` `sizeModeOf`），无 min / max 约束 | 长消息占满整行 | 阻塞于布局引擎；在此之前稿内气泡文案保持单行 |
| DG-11 | 行为契约仍定义逐次审批与 seatbelt 沙箱（重写方案 §5 第 2 条审批租约、A5 / A6 验收、第 5 条界面结构里的审批弹窗），稿与 `DESIGN.md` 自 2026-12-23 起不再呈现审批与沙箱 | open | 重写方案 §5、§8 A5 / A6；稿：`pg-approval` 已删、`pg-stopped` 改为纯中断态、设置「执行与审批」卡改为「执行」；`DESIGN.md` §1.4 | 契约与设计不一致：按契约实现会出现设计里没有的审批界面 | 待裁决：改契约与实现（审批与沙箱不再有界面呈现），或恢复稿内呈现；裁决前实现不得自行发明审批界面，重写方案 §5 不在改稿时顺手改 |
| DG-23 | 设置各分类与 SSH 主机弹窗的内容为拟定：终端、会话、关于的全部行；模型页的服务商行（行内操作、启用开关的语义、测试连接的状态与文案）、预设列表（显示名、分组、密钥来源变量名、默认 Endpoint）、「添加服务商」弹窗字段、移除服务商确认、添加模型字段；主机弹窗的全部字段与文案 | open | 稿 `pg-settings-model`、`pg-settings-model-empty`、`pg-settings-model-nomodels`、`pg-settings-model-nokey`、`pg-settings-model-add`、`pg-settings-model-presets`、`pg-settings-model-remove`、`pg-settings-terminal`、`pg-settings-sessions`、`pg-settings-about`、`pg-hosts`、`pg-hosts-empty`、`pg-hosts-edit`；`DESIGN.md` §5.1、§5.4 标「拟定」 | 未经确认的设置项不得实现 | 用户逐行确认后回写 §5.1、§5.4 并去掉「拟定」；不采纳的行从稿中删除；参照截图里未取的四项（API 密钥输入框、品牌图标、模型列表地址 / 代理 / 请求格式、导入）如要采纳，先改约束（凭据、`DESIGN.md` §3.2）再补稿 |
| DG-24 | 稿件方言与 axiom `axSchema` 1.6 严格键集不一致：`frame` 带 `name`、`icon` 用 `width` / `height`（schema 为 `size`）、`text` 带 `textGrowth`、`lineHeight` 写数值（schema 为 `{unit, value}`） | open | axiom 公开导出 `apps/desktop/src/agent/design/axSchema.ts` 的 `AX_ALLOWED_KEYS`；gax `internal/canvas` 只按现有方言读取 | 同一份稿过不了 axiom 画布的严格校验 | 待裁决以谁的方言为准；裁决前新页沿用现有写法 |

### 1.2 实现与规范（`internal/ui`、`internal/canvas` ↔ `DESIGN.md`）

| 编号 | 问题 | 状态 | 证据 | 影响 | 处置结论 |
|------|------|------|------|------|----------|
| DG-12 | 主题取 Viva `gfx.DarkTheme()`（冷灰、墨色 primary），未消费稿 token，无亮色主题 | open | `internal/ui/app.go` `Run` | 颜色体系与 `DESIGN.md` §4 不一致 | 由 token 表映射组件库主题；补亮色 |
| DG-13 | 无 44 标题栏 / 会话标签页 / 圆角主卡片 / 底部状态条；侧栏含「分支 / 重试 / 新会话」按钮行；rail 宽 420 | open | `internal/ui/app.go` `Model.page`、`Model.chatPane` | 骨架与 `DESIGN.md` §5.2 不一致 | 按 §5.2 重排 |
| DG-14 | 实现仍带审批与沙箱的界面：审批弹窗、新会话与状态条里的沙箱 / 审批文案；稿与规范已无对应呈现 | open | `internal/ui/app.go` `Model.approvalDialog`（「允许一次」）、`Model.budget` 初值、空会话提示文案；`internal/ui/gate.go` `Approve` | 实现出现设计里不存在的审批界面与文案 | 随 DG-11 的裁决处理：取消则删除审批弹窗路径并改文案；恢复则按裁决后的稿重做 |
| DG-15 | 输入窗口无上下文行、模型 chip、排队指示、圆形发送 / 停止按钮；发送为文字按钮 | open | `internal/ui/app.go` `Model.chatColumn` | 与 §5.3 不一致 | 按 §5.3 重做 |
| DG-16 | 工具卡为「工具 <name>」粗体 + 文本，无图标、chip、耗时、展开 | open | `internal/ui/app.go` `Model.renderItem` | 工具状态不可辨 | 按 §5.3 重做 |
| DG-17 | 设置为 520 宽 Modal，仅 profiles 列表与表单，没有服务商列表（行内操作、启用开关）、添加服务商弹窗、模型表与密钥状态 | open | `internal/ui/settings.go` `Model.settingsModal` | 与 §5.4 设置弹窗不符 | 按 §5.4 重做；「模型」分类为服务商列表卡（展开行 = 密钥行 + 模型表 + 卡内展开的添加模型表单）与「添加服务商」弹窗；服务商这一层与取 key 的差距见 DG-26 |
| DG-18 | 命令面板为 420 宽 Modal + 描边按钮，无键盘导航 | open | `internal/ui/palette.go` `Model.paletteModal` | 与 §5.4 不符 | 按 §5.4 重做 |
| DG-19 | 终端 rail 字号 13 / 行高 18 / 内边距 8×6 | open | `internal/ui/termview.go` 常量 `termFontSize` / `termLineH` / `termPadX` / `termPadY` | 与 §5.3 不一致 | 对齐 `text-xs` / 行高 1.6 / 内边距 12 |
| DG-20 | gax 画布渲染保真度不足以做视觉验收：`ellipse` 画成矩形、`icon` 画成色块，不渲染 `stroke` / `shadow` / `clip` / `textAlign`；`drawRounded` 的角部判定 `r.Max.X-1-int(radius)` 少 1px，半径 ≤ 4px 的圆缺角 | open | `internal/canvas/render.go` `renderBox` / `drawRounded`；2026-12-23 导出 `pg-stopped`，节点 `ab-hint1-dot` 的空心环只剩左侧弧 | 画布 rail 与 `-export-pages` 看到的不是设计本身 | 画布渲染器补 ellipse / icon / stroke 并修 `drawRounded`；在此之前以 `DESIGN.md` 文字规格为准，不用画布导出判定形状类验收 |
| DG-21 | 内嵌字体子集只有 994 个码位：稿内文案缺 19 字（↑ ↓ 匹 哈 坏 尽 形 捷 暗 植 池 珀 琥 绘 者 谱 贴 遍 铃；2026-12-23 清理审批与沙箱文案后复测，同日增补模型页后新增「谱」，重排模型页后「识」随「标识」标签一起消失，改为服务商列表后新增「者」） | open | `internal/canvas/assets/NotoSansSC-Regular-subset.ttf` 的 cmap；仓库无子集再生成脚本 | 画布 rail 与导出 PNG 中这些字显示为空白 | 由稿内文案重建子集并留再生成脚本；验收时用 `GAX_CANVAS_FONT` 指向全量字体（本次用 `/System/Library/Fonts/Supplemental/Arial Unicode.ttf`） |
| DG-22 | gax 画布布局方言静默丢语义：`padding` 非数组被忽略（`expandPadding`）、尺寸不支持百分比与 min / max、`cornerRadius` 只读数值、不展开 symbol | open | `internal/canvas/layout.go` `expandPadding` / `resolveSize`；`render.go` `renderBox`；稿内仍有 4 处 `padding` 是字符串 token（`t-rail-body`、`nw-rail-body`、`s-art-seg`、`l-art-seg`） | 稿里的简写在该画布上不报错也不生效 | 画布侧补齐或把方言写进校验并报错；稿内其余已是 4 项数组与 px 数值（DG-25），这 4 处改成数组会改变 `pg-rail`、`pg-narrow-rail`、`pg-settings`、`pg-settings-light` 的渲染，随下一次改稿处理 |
| DG-26 | 模型页的服务商这一层在实现中不存在：profile 是一模型一条（`Profile`：providerId / apiFormat / endpoint / modelId …），没有服务商名、启用状态与测试连接；预设的显示名 → providerId 映射、分组与默认 Endpoint 只有零散实现（`providerDefs` 有 16 个 providerId 但没有显示名与分组；传输层只有 Anthropic、OpenAI 两个默认地址）；`ResolveAPIKey` 是不分服务商的全局链（`GAX_API_KEY` → `OPENAI_API_KEY` → …）；模型目录没有 Gemini 与 Ollama 条目 | open | `internal/provider/profile.go` `Profile`、`providerDefs`；`anthropic.go` `defaultAnthropicBase`、`openai.go` `defaultOpenAIBase`；`apikeys.go` `APIKeyEnvVars`；`models.go`；`DESIGN.md` §5.4「模型分类」的映射表与 §6.3 | 按设计实现要先定义服务商实体与它的存储（profiles 按服务商分组），并改变取 key 的顺序（现实现命中链上首个非空变量，不分服务商）；`DESIGN.md` §6.3 只登记了 4 个默认 Endpoint，其余预设预填不了 | 待裁决：按 §5.4 落地服务商层（含按服务商取 key、启用开关）属于行为契约变更，先改重写方案 §5 / §8 再实现；裁决前界面不得自行发明显示名与默认地址 |
| DG-27 | 主机配置与设计不符：实现只有 SSH rail 工具行下的内联添加表单（名称 / 用户名 / 主机 / 端口），没有标题栏主机按钮、SSH 主机弹窗、编辑与删除，也没有 Identity file 与额外参数字段 | open | `internal/ui/app.go` `Model.sshAddOpen` 内联表单（只填 name / user / host / port 后调 `sshReg.Add`）；`internal/rails/sshhosts.go` `HostRegistry.Add` / `Remove` / `Save`；稿 `pg-hosts`、`pg-hosts-empty`、`pg-hosts-edit`、`pg-hosts-error` | 已保存的主机无法在界面里修改或删除，注册表支持的两个字段没有入口 | 按 §5.4「SSH 主机弹窗」实现；字段对应 `rails.SSHHost`；字段与文案随 DG-23 确认 |

## 2. 测量记录

对比度按 WCAG 2.x 相对亮度计算；soft 底按叠在 `bg-card` 上合成。测量日期 2026-12-23，针对 `.pen/gax.ax` 当前 token；一次性计算，脚本未入库。首版（2026-12-22）有两行与复测不符（完成 chip 亮色记 4.88，失败 chip 暗色记 4.48），以本表为准。

| 组合 | light | dark |
|------|-------|------|
| `accent` 文字 / `bg-sidebar` · `bg-main` · `bg-card` · `bg-input` | 4.75 · 5.11 · 5.47 · 4.67 | 6.91 · 7.33 · 6.39 · 5.46 |
| `accent` 文字 / `accent-soft` 叠 `bg-card` | 4.50 | 5.09 |
| `text-inverse` / `accent` | 5.11 | 7.76 |
| `diff-red` / `danger-soft` 叠 `bg-card` | 5.10 | 5.01 |
| `diff-green` / `success-soft` 叠 `bg-card` | 5.27 | 4.77 |
| `diff-green` / `success-soft` 叠 `bg-main`（已设置 chip） | 4.94 | 5.55 |
| `warn` / `warn-soft` 叠 `bg-card` | 4.64 | 6.84 |
| `warn` / `warn-soft` 叠 `bg-main`（不达标，未采用） | 4.36 | 8.07 |
| `warn` 图标 / `bg-main`（非文字，底线 3:1） | 4.68 | 10.81 |
| `text-tertiary` / `bg-input` | 4.89 | 4.75 |
| `text-secondary` / `bg-input`（未设置 chip） | 6.18 | 5.42 |
| `text-tertiary` / `bg-main` · `bg-card` | 5.35 · 5.73 | 6.38 · 5.56 |
| `text-secondary` / `bg-main` | 6.75 | 7.28 |
| `text-tertiary` / `bg-hover` | 4.55 | 4.88 |
| `text-secondary` / `text-tertiary` | 1.263 | 1.141 |
| `term-dim` · `term-green` · `term-text` / `term-bg` | 6.93 · 7.44 · 17.51 | 6.93 · 7.44 · 17.51 |
| `accent` 图标 / `bg-active`（非文字，底线 3:1） | 3.48 | 4.36 |
| `bg-active` / `bg-sidebar` | 1.368 | 1.586 |
| `bg-hover` / `bg-sidebar` | 1.096 | 1.234 |

修复前（2026-12-22，旧 token）：`accent` 文字 3.19–3.74、`text-inverse` / `accent` 3.49、`diff-red` / `danger-soft` 4.33 / 4.48、`text-secondary` / `text-tertiary` 1.033、`text-tertiary` / `term-bg` 3.45、`bg-input` / `bg-sidebar` 1.018。余量最小的一项是亮色 `accent` 在 `accent-soft` 上（4.50），再调亮 `accent` 前先复测。

2026-12-23 增补 SSH 主机弹窗与模型页时复测新组合：除 `warn` 文字在 `warn-soft` 叠 `bg-main` 上（亮色 4.36）外全部达标，所以「未设置」chip 用中性配色，`warn` 文字只出现在卡片上的「缺密钥」chip，在 `bg-main` 上只作图标使用。
同日重排模型页后复测新增组合，全部达标：`diff-green` 图标 / `bg-main`（供应商行的勾）5.61 · 6.85、/ `bg-card`（选中行）6.02 · 5.97（非文字，底线 3:1）；`warn` / `bg-card`（密钥提示行的图标）5.02 · 9.42；`warn` / `warn-soft` 叠 `bg-card`（「缺密钥」chip，现画在 `pg-settings-model-nokey`）4.64 · 6.84；`text-secondary` / `bg-card`（变量名、密钥提示）7.24 · 6.35。
同日把模型页改为服务商列表后复测新增组合，文字全部达标（亮 · 暗）：`text-primary` / `bg-input`（预设选中行、输入框值）13.42 · 12.01；`text-inverse` / `diff-red`（移除服务商按钮）5.96 · 7.54；`text-inverse` / `accent`（添加服务商按钮）5.11 · 7.76；`text-tertiary` / `bg-card`（接口类型、Endpoint）5.73 · 5.56；`text-secondary` / `bg-card`（服务商名、变量名）7.24 · 6.35；已设置 chip 现在画在列表卡上，`diff-green` / `success-soft` 叠 `bg-card` 5.26 · 4.76。非文字（底线 3:1）：行内操作图标（`text-secondary` / `bg-card`）7.24 · 6.35；展开箭头与删除模型图标（`text-tertiary` / `bg-card`）5.73 · 5.56；开关关闭态的旋钮（`text-secondary`）对关轨 6.18 · 5.42、对卡面 7.24 · 6.35。关轨（`bg-input`）对卡面只有 1.17 · 1.17，所以开关的两态靠旋钮位置分辨，不靠轨道色。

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
| 2026-12-23 | DG-11、DG-14 改写；稿件整理 | 会话列表里重试子会话与「显示更早会话」行左缩进 24，与其余行不对齐；稿内 1 页、多处文案与 2 张设置卡含沙箱与审批内容 | 17 行改为同一左边距 12；删 `pg-approval`，`pg-stopped` 去掉已拒绝审批卡、换成失败工具卡；新会话说明、终端 rail chip 与说明、画布页排队文案、移除工作区说明、会话标题 mock 改写；设置「执行与审批」去掉审批模式与沙箱两行并更名「执行」，「授权工作区」改为「已添加的工作区」 | `gax -ax .pen/gax.ax -export-pages` 明暗两主题各 25 页全部导出并做总览，改动处放大目检；JSON 可解析，2457 个节点 id 唯一，`$token` 引用全部有定义；稿内沙箱 / 审批词汇检索只剩主机读取失败页的「已拒绝读取」（存储 fail-closed，不是审批） |
| 2026-12-23 | DG-17、DG-21、DG-23 改写；新增 DG-26、DG-27；稿件整理（主机与模型） | 主机配置放在设置导航里，离使用它的 SSH rail 太远；模型设置是一张裸的 profile 表单（Provider 填 id、Endpoint 与模型 ID 手填），没有常见供应商与密钥状态 | 设置导航删「主机」，删 `pg-settings-hosts`、`pg-settings-hosts-error`；标题栏工具组在设置图标左侧加主机按钮（`server`，12 个窗口页）；新增 `overlay` 组 4 页 `pg-hosts` / `pg-hosts-empty` / `pg-hosts-edit` / `pg-hosts-error`（宽 620）；`pg-settings-model` 重做为「供应商目录 → 该供应商的模型」双栏，新增 `pg-settings-model-empty`、`pg-settings-model-error`；稿由 25 页变为 29 页 | `gax -ax .pen/gax.ax -export-pages` 明暗两主题各 29 页全部导出，改动页放大目检并做总览；JSON 可解析，2721 个节点 id 唯一，`$token` 引用全部有定义，无字面色；未改动的 16 个窗口页除标题栏新增按钮外、6 个设置页除删除导航项外与改前逐节点一致；新配色组合对比度见 §2 |
| 2026-12-23 | DG-17、DG-21、DG-23 改写；稿件整理（模型页重排） | 模型页在 760 宽弹窗里排了三列，详情只剩 328 宽；添加表单常驻约 210px 且与卡头按钮重复；模型 ID 超过约 17 个字符就把删除按钮挤出卡片（`claude-3-5-sonnet-20241022` 实测）；14 个供应商行里 9 行同挂「未设置」chip；单选环没有列头；「添加模型」次级按钮缺圆角 | 详情加宽到 348（供应商目录 176 → 160、间距 16 → 12）；右栏的头行与两张卡并为一张供应商卡（卡头 + 密钥行 + 模型表），添加表单收进卡内、默认收起，列表为空时默认展开；模型行改为两行，ID 独占一行；列头加「默认」；供应商行的状态 chip 换成图标（`check` / `minus`），密钥状态只在密钥行出现一次；新增 `pg-settings-model-nokey`；读取失败页的原因按句分行、文件路径改等宽单独一行；稿由 29 页变为 30 页 | `gax -ax .pen/gax.ax -export-pages` 明暗两主题各 30 页全部导出，4 个模型页放大目检；未改动的 26 页与改前逐像素一致；JSON 可解析，2889 个节点 id 唯一，`$token` 引用全部有定义，无字面色；26 字符的模型 ID 留在卡内；新组合对比度见 §2 |
| 2026-12-23 | DG-17、DG-21、DG-22、DG-23、DG-26 改写；新增 `pg-settings-model-nomodels`、`pg-settings-model-add`、`pg-settings-model-presets`、`pg-settings-model-remove`；稿件整理（模型页改为服务商列表） | 模型页把 14 个内建供应商全列在左栏，9 行同挂未设置，添加过的服务商与它的状态要点进去才看得到；详情栏只有 348 宽；没有添加服务商的入口（自定义服务商只能是目录里的两行），没有测试连接、启用与删除；Endpoint 逐模型填 | 按用户提供的参照截图改为「已添加服务商的平铺列表 + 添加服务商弹窗」：列表卡内容宽 520，每行 = 名称 + 模型数 + 行内操作（测试连接 / 编辑 / 删除）+ 启用开关，说明行「接口类型 · Endpoint」+ 密钥状态 chip，展开的行下接密钥行、模型表（模型行回到单行）与添加模型表单；头行加主按钮「添加服务商」；内建供应商移进弹窗的预设下拉（分组不变）；Endpoint 上移到服务商层；新增空模型列表、添加服务商、预设展开、移除服务商确认 4 页；稿由 30 页变为 34 页。未取参照里的 API 密钥输入框、品牌图标、模型列表地址 / 代理 / 请求格式与导入（`DESIGN.md` §2.3） | `gax -ax .pen/gax.ax -export-pages` 明暗两主题各 34 页全部导出，8 个模型页放大目检；未改动的 26 页与改前逐像素一致；JSON 可解析，3044 个节点 id 唯一，`$token` 引用全部有定义，无字面色；新增组合对比度见 §2 |
