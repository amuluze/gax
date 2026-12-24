# gax 设计规范

> **定位**：gax 桌面窗口（当前唯一产品面）的设计意图、token、布局、组件、状态、文案与验收口径。稿件为 `.pen/gax.ax`（设计即代码，ax 1.6），承载「长什么样」；本文件承载「为什么这样」「哪些不可变」。
>
> **裁决顺序**：Domain Spec（未建立；行为契约暂在 `docs/plans/001-mvp-rewrite.md` §5）→ 本文件 → `.pen/gax.ax` → 实现代码（`internal/ui`）。
>
> **事实时态**：本文件写应然，不标「已实现」。稿件、实现与本文件的差异只记入 `docs/design-gaps.md`。通用规则正文在技能 `design` 的 `references/design-spec.md`（下称「设计规则」），本文件不复制。最后核对：2026-12-23。

## 0. 阅读导航

### 0.1 任务 → 最小阅读集合

| 任务 | 必读 | 按需补读 |
|------|------|----------|
| 定基调；新增颜色 / 字号 / 间距 / 圆角 | §3.1、§4 | 设计规则 §4 |
| 改主窗口骨架（标题栏 / 侧栏 / 主卡片 / rail / 状态条） | §5.2 | §7.2 |
| 改 chat 流、输入窗口、工具卡 | §5.3 | §3.3、§5.5 |
| 新增或改弹层（设置 / 命令面板 / 导出 / 确认） | §5.4 | §5.5 |
| 新增页面、改稿 | §5.1、§8.1 | `docs/design-gaps.md` |
| 写或改界面文案 | §6 | 设计规则 §6 |
| 键盘、焦点、窄窗口、对比度 | §7 | §5.2 |
| 视觉验收 | §8.2 | `docs/design-gaps.md` |

### 0.2 阅读规则

1. 已知组件时先查 §5.5 的组件行与 §5.3 的所属工作区，再读页面；只有共享 token 受影响时才读 §4。
2. 稿件不整读：按 §5.1 的页 id 用画布工具定位子树。
3. 实现是否落地以代码与测试为准，本文件不回答。
4. 新增或移动章节时同步本表与 `AGENTS.md`「协作工作流」的懒加载条目。

## 1. 文档定位与分层

### 1.1 载体与权威范围

| 载体 | 权威范围 | 不负责 |
|------|----------|--------|
| `.pen/gax.ax` | 版式、间距、色值字面量、文案原文、组件几何 | 意图解释、状态机、失败语义 |
| 本文件 | 设计意图、token 登记与治理、布局 / 组件 / 状态规格、文案、无障碍、验收口径 | 领域判定、实现状态 |
| 行为契约（`docs/plans/001-mvp-rewrite.md` §5，下称「行为契约」） | 审批租约、stopReason、压缩双预算、fail-closed 的判定 | 呈现 |
| `internal/ui` 代码与测试 | 是否已实现 | 规范来源 |
| `docs/design-gaps.md` | 稿件、实现与本文件的差异及处置 | 规范正文 |
| 设计规则（技能 `design` 的 `references/design-spec.md`，下称「设计规则」） | 通用设计规则正文 | 项目取值 |

### 1.2 冲突裁决

1. 行为或约束冲突：以行为契约为准，本文件只改呈现。
2. 设计应然冲突：按文首裁决顺序定位「谁需要改」再改；稿件不得静默放宽本文件，实现不得反推设计意图。
3. 当前实现是否落地：以代码与测试为准，差异进缺口台账，不改写本文件。
4. 仅叙述不同：保留唯一所有者，其余改为引用。

### 1.3 拆分状态

单产品面，未拆分。出现第二个产品面（如 Web / relay 面），或正文超出按章懒加载上限（设计规则 §1.3）时，把 §4–§7 的产品面专属章节一次迁到 `internal/ui/DESIGN.md`，本文件只留 §0–§3、§8–§9；迁移一次切换全部引用与导航。

### 1.4 维护约定

- 改稿后回写本文件对应章节；本文件新增规则须在稿中有落点，否则进缺口台账。
- 语义色、字号、基础间距与圆角只取 §4 的 token；组件单次几何量登记在 §5.2、§5.3，不得复制成全局档位。
- 领域判定（限额、注册表）只引用行为契约，本文件只写这些状态如何呈现、哪些操作被禁用、失败时保留什么输入。
- 审批与沙箱不在界面呈现：稿与本文件不含审批卡、待审批态、沙箱说明与审批设置（2026-12-23 起）。行为契约 §5 与实现尚未同步，差异与处置见 `docs/design-gaps.md` DG-11、DG-14。

### 1.5 规则适用面

全部章节适用于 gax 桌面窗口。§3.3、§6.1、§6.2、§7.1 与 §8 是通用规则在 gax 的落地取值；§4–§5 只属于本产品面。

## 2. 产品面与设计意图

### 2.1 受众与核心任务

| 产品面 | 实现位置 | 用户 | 设计目标 | 视觉语言 |
|--------|----------|------|----------|----------|
| gax 桌面窗口 | `internal/ui`（Go + Viva v0.7.1，GPU 自绘，无 WebView） | 在本机仓库里用自然语言驱动 Agent 做工程任务的开发者；单人、键盘优先 | 几秒内判断：Agent 在做什么、是否已停下、失败在哪一步；然后直接输入下一条 | 暖灰纸感表面阶梯 + 唯一青色强调；靠表面层级与 1px 线分区 |

gax 是单窗口桌面 Agent：左侧会话、中央对话、右侧四态 rail（终端 / 主机、浏览器、.ax 画布）。用户的主任务只有一个——把任务交给 Agent，并随时看清它做到哪一步。因此运行中、已停止、失败三种状态必须在不动鼠标的情况下可辨。

### 2.2 设计意图基线

| 基线区 | 回答 | 章节 |
|--------|------|------|
| 受众与核心任务 | 给谁用、最重要的事 | §2.1 |
| 视觉语言 | 色彩（明暗成对）、字体、字号档、圆角、间距 | §3.1、§4 |
| 语气与文案规则 | 怎么说话、空态与危险操作怎么写 | §6 |
| 禁用的默认套路 | 哪些套路在 gax 不成立 | §3.2 |
| 唯一视觉主角 | 页面上唯一允许被强调的东西 | §3.1 |

### 2.3 参考来源与取舍

布局语言参照 motty（`t8y2/motty`，`main` 分支 2026-12-22 快照；数值仅作对照，不是本规范取值）。gax 的 token 以 `.pen/gax.ax` 为准，不从 motty 色板推导。下表括号里的文件路径都是 motty 仓库的路径，gax 内没有对应文件。

| motty 做法 | gax 取用 |
|------------|----------|
| 窗口壳 `shell` + 内缩圆角工作区 `workspace`，面板间 1px `line`，无阴影（`internal/workbench/theme.go`、`dock_plan.go`） | 采用：`bg-sidebar` 壳 + `bg-main` 主卡片，1px `border-subtle`；不用阴影与描边卡片 |
| 主标题栏 36、面板标题条 34、导航宽 204（`workbench.go`） | 标题栏 44（容纳红绿灯）、rail 头行 44、侧栏 264（会话标题更长） |
| 状态灯：空闲空心环 / 忙碌呼吸光晕 / 在线实心 / 故障实心，核心 7px（`status_light.go`） | 采用为会话状态点：运行中 `accent` 呼吸、失败 `diff-red`、已中断空心环 |
| AI 面板：宽 380（最小 300）、内边距 14、消息间距 10、用户气泡不超过行宽 80%（`ai_panel*.go`） | rail 400（最小 300、最大 420）；消息间距 12；气泡上限 80%；发送按钮 30 |
| 设置：分类导航宽 208（行高 36、间距 4、图标 18）+ 内容列 760（分组卡、行高 64、组间距 24、值区 180）（`settings_*.go`） | 采用同构：设置弹窗内导航 200、控件宽 180、行内边距 10；行高随说明行数自适应 |
| 命令面板：宽 620、可见 10 行、行距 34（`command_palette_paint.go`） | 采用：⌘K 面板宽 620、行距 34 |
| 空态：图标砖 + 标题 + 动作（`empty_state.go`） | 不用图标砖：新会话页以问候 + 输入窗口 + 快速开始行作空态；空会话列表用标题 + 一句因果 |
| 最小窗 720×465（`window_sizes.go`） | 最小 800×600 |
| 交互色由基础色向文字色按固定比例混合派生（`application_theme_palette.go`） | 采用派生规则生成 §4.6 的预留 token |
| accent 为墨色、开关用 success 绿、界面字号与圆角可调 | 不采用：青色是唯一品牌色（稿已定），开关用 `accent`，字号与圆角暂不可调 |

模型设置参照两处。omp 的模型中心（omp v19.8.11 `omp://providers.md`、`omp://models.md`）给出「服务商 → 模型」两级与模型表的列（模型 / 上下文 / 输出上限）；用户 2026-12-23 提供的另一款客户端的服务商设置截图给出页面骨架：已添加服务商的平铺列表，每行带「协议 · 地址 · 密钥状态」与行内操作（测试、编辑、删除、启用开关），添加走带内建预设下拉的弹窗。gax 取用：列表只列用户添加过的服务商，状态与操作都在行上，添加走带预设的弹窗；预设分组沿用官方 API / 网关 / 本地 / 离线。不取四处：API 密钥输入框（密钥只从环境变量读，§5.4）、服务商品牌图标（§3.2 不引入第二品牌色族）、模型列表地址 / 代理 / 请求格式（实现没有对应能力）、导入（没有可导入的格式）。gax 的预设集合以 `internal/provider` 的 `providerDefs` 为准，映射见 §5.4。

## 3. 视觉基调与通用状态

### 3.1 视觉基调

四个词：**纸感**（暖灰四级表面阶梯：壳 → 主卡片 → 卡片 → 输入底）、**克制**（全窗口只有一种彩色强调）、**致密**（13px 基准、1px 线、行高 28–30、无阴影）、**工程感**（数据一律等宽，终端区用独立的 `term-*` 色板：亮色浅底深字、暗色深底浅字）。分区只靠两件事：表面取值与 1px `border-subtle`；全稿不画描边、不投影。

**唯一视觉主角**是输入窗口右下的圆形按钮：有输入时是发送，运行中是停止（无输入时弱化为 `accent-soft` 底），是会话主窗口里唯一的常驻实心 `accent` 控件；其余保持安静。

### 3.2 禁令与本项目禁用的默认套路

共同禁令见设计规则 §3.2（不引入第二品牌色族、不用渐变 / 重投影 / 装饰插画、不用状态色做大面积背景、不写无 token 的字面色值、不新开字号 / 间距 / 圆角档）。gax 另外禁用：

| 禁用套路 | 反例（gax 的做法） |
|----------|--------------------|
| 奶油底 + 衬线大标题 + 陶土强调 | 底色是暖灰，但字体是无衬线、强调色是青；最大字号 20px 只给品牌字与问候标题 |
| 卡片套件：每条消息、每个分区都套边框卡片 + 阴影 | 卡片只有三类：工具卡、错误卡、设置分组卡；助手正文与设置分区靠 1px 线与留白 |
| 状态色铺底 | soft 色只上 chip、用户气泡；一张卡里状态色面积不超过一个 chip |
| 等宽小字当装饰 | `font-mono` 只用于真实数据：路径、命令、分支、版本、token 用量、终端 |
| 全大写 eyebrow、中点串标签、按钮尾箭头 | 分组标签是 11px/600 的正常大小写（「工作区」「应用」）；中点「·」只连接并列的数据字段，不超过三段；按钮不加箭头 |
| 按工具类型着色的图标集 | 工具图标一律 `accent`，状态靠 chip 表达 |
| 入场 fade-up、hover 位移或缩放 | 动效只有状态过渡：运行中呼吸点、流式光标；尊重 reduced motion |

### 3.3 通用状态表达

| 状态 | gax 的表达 |
|------|-----------|
| 默认 | 内容直接呈现；选中会话行以 `bg-card` 底标识，不只靠字重 |
| Hover | 只换表面、不改尺寸与位置：壳面（侧栏行、标题栏图标按钮）用 `bg-hover`，卡面用 `bg-input`；不出现仅 hover 可见的操作按钮；静态稿不表达 hover，稿内暂无 `bg-hover` 实例 |
| Focus | 仅键盘焦点呈现：2px `text-secondary` 环、外偏移 2、跟随控件圆角（§7.2） |
| Disabled | `text-tertiary` 文字 + `bg-input` 底；不可用原因由上下文可知（如读取失败时「添加主机」「添加服务商」按钮禁用，稿 `pg-ssh-hosts-error`、`pg-settings-model-error`；缺密钥的模型不能设为默认，行尾 chip「缺密钥」说明原因，稿 `pg-settings-model-nokey`） |
| 运行中 | `accent` 状态点（呼吸，reduced motion 下常亮）+ chip「运行中」；侧栏行与标题栏标签页同步 |
| Loading | 保留最终布局：流式生成占位为一行「正在生成…」，高度同一行正文；载入历史时消息列保留滚动容器高度（§5.3） |
| Empty | 标题 + 一句因果 + 入口；不画骨架（§5.3）。稿 `pg-first-run`（入口是侧栏已有的「新会话」行与中央输入窗口）、`pg-ssh-empty`（rail 内容区的主按钮）、`pg-settings-model-empty`（头行的主按钮）、`pg-settings-model-nomodels`（紧随其后的表单） |
| Stale / 过期 | 会话被中断：标签页状态点变空心环、侧栏行 chip「已中断」；用户主动停止时消息列末行为「已停止」。中断后不再显示为运行中（判定引用 stopReason=aborted；稿 `pg-stopped`） |
| Error | 单个工具用失败 chip（`danger-soft` + `diff-red`），整轮运行用错误卡并在状态条同步摘要，都带可定位的原因文字；输入与滚动位保留；fail-closed 报错进状态条、设置内容区顶部、rail 内容区或用户已打开的弹窗内，不另弹窗打断（稿 `pg-failed`、`pg-settings-model-error`、`pg-ssh-hosts-error`） |
| Success | 「完成」chip（`success-soft` + `diff-green`），与失败 chip 同形、只差色与文字 |

状态不只用颜色表达：每个状态点都配 chip 或提示行文字。

## 4. Token 体系（52 项，2026-12-24 与 `.pen/gax.ax` 顶层 `tokens` 对账）

### 4.1 命名与来源

- 全部 token 定义在稿顶层 `tokens`，本文件只登记名称、明暗取值与用途；稿内以 `$名称` 引用，本文件以行内代码引用。
- 命名按族：表面 `bg-*`、文字 `text-*`、强调 `accent*`、状态 `warn*` / `success-soft` / `danger-soft` / `diff-*`、字体 `font-*`、字号 `text-<档>`、间距 `space-<px>`。
- 不使用 motty 的 token 名；两套系统各自独立。

### 4.2 语义使用规则

1. `accent` 只做「可点」和「当前」：主按钮、发送 / 停止按钮、开关开启轨、激活 rail 图标、运行中状态；不作大面积背景。弱化态只把实心底降为 `accent-soft`，图标仍用 `accent`（空闲且无输入时的发送按钮）。
2. 状态色成组：实色（点、图标、文字）+ `soft`（chip 底）。成功 / 失败的实色由 `diff-green` / `diff-red` 兼任（稿内「完成」「失败」chip 即如此）。
3. 数字一律 `font-mono`：路径、命令、分支、版本、token 用量、终端、上下文百分比。
4. 字号承载层级不承载情绪；档位 → 用途见 §4.4。
5. 字重只用 400 / 500 / 600；700 仅品牌字。
6. `font-mono` 不用于正文文案。
7. 字体 token 表达优先级：首选未安装时回退系统字体，不要求内置。
8. 文字与其底的对比度按 §7.2 的底线执行；现有 token 组合已复测达标（`docs/design-gaps.md` §2），新组合入稿前先测并记录。

### 4.3 色彩 token（27 项）

| token | light | dark | 用途 |
|-------|-------|------|------|
| `bg-sidebar` | `#F0EFEA` | `#1C1B19` | 窗口壳：页面底、标题栏、侧栏、设置导航列 |
| `bg-main` | `#F8F7F3` | `#161514` | 主卡片、rail 卡片、设置与确认弹窗底 |
| `bg-card` | `#FFFFFF` | `#232220` | 表面：输入窗口、工具卡、会话标签页、选中会话行、设置分组卡、命令面板 |
| `bg-input` | `#EEEDE8` | `#2F2E2B` | 输入与次级控件底：命令块、分段控件轨道、次级按钮、开关关闭轨、设置下拉与值框、上下文条轨道、rail 说明 chip；卡面上的 hover 底 |
| `bg-hover` | `#E6E5E0` | `#2D2C2A` | 壳面 hover：侧栏行、标题栏图标按钮（静态稿不表达瞬时态，稿内暂无实例） |
| `bg-active` | `#CFCECA` | `#3E3D3B` | 壳面当前态：标题栏激活的 rail 按钮 |
| `scrim` | `#0A0A0999` | `#0A0A0999` | 弹层遮罩 |
| `border-subtle` | `#D8D5CD` | `#3A3934` | 1px 分隔线（唯一的线 token；不用于描边卡片） |
| `text-primary` | `#24231F` | `#F2F1EC` | 标题、正文、选中行文字、命令块文字 |
| `text-secondary` | `#59574F` | `#A6A498` | 次级文字、图标按钮默认色、输入占位、焦点环 |
| `text-tertiary` | `#69665E` | `#9B998F` | 三级文字：快捷键提示、状态条、脚注、元信息、分组标签、未激活 rail 图标 |
| `accent` | `#0B6862` | `#14B8A6` | 唯一品牌色：主按钮、发送 / 停止按钮、开关开启轨、运行中状态、工具图标、品牌色标 |
| `accent-soft` | `#0B686224` | `#14B8A624` | 用户气泡底、运行中 chip 底、新会话行高亮、空闲且无输入时的发送按钮底（弱化） |
| `text-inverse` | `#F8F7F3` | `#0E0E0D` | `accent` 实心底上的文字与图标 |
| `warn` | `#B45309` | `#FEBC2E` | 排队指示点；上下文条达软预算时的填充（§5.3）；密钥提示图标；缺密钥 chip 文字（§5.5） |
| `warn-soft` | `#FEBC2E26` | `#FEBC2E24` | 缺密钥 chip 底（§5.5；稿 `pg-settings-model-nokey`） |
| `diff-green` | `#257048` | `#3FB27F` | 成功与新增：完成 chip 与已设置 chip 文字、diff 增行、终端提示符与成功输出 |
| `success-soft` | `#3FB27F26` | `#3FB27F24` | 完成 chip、已设置 chip 底 |
| `diff-red` | `#B32B22` | `#F57F79` | 失败与删除：失败 chip 文字、diff 删行、错误图标与错误摘要、危险按钮底 |
| `danger-soft` | `#C4342B26` | `#F4716B24` | 失败 chip 底 |
| `traffic-red` / `traffic-yellow` / `traffic-green` | `#FF5F57` / `#FEBC2E` / `#28C840` | 同左 | 窗口红绿灯：平台原生控件，稿内仅为占位表达，实现不绘制 |
| `term-bg` | `#EEEDE8` | `#0A0A09` | 终端区底：亮色取输入底档、暗色取深底；终端区只用下列 `term-*`（§5.3） |
| `term-text` | `#24231F` | `#F2F1EC` | 终端命令与普通输出；亮色与 `text-primary` 同值不同义，仍只引用 `term-*` |
| `term-dim` | `#69665E` | `#9B998F` | 终端横幅与次要输出；亮色与 `text-tertiary` 同值不同义 |
| `term-green` | `#257048` | `#3FB27F` | 终端提示符、成功输出与光标；亮色与 `diff-green` 同值不同义 |

### 4.4 排版 token（8 项）

| token | 取值 | 字重 / 行高 | 用途 |
|-------|------|-------------|------|
| `font-ui` | Inter → 系统界面字体回退 | — | 全部界面文字 |
| `font-mono` | JetBrains Mono → 系统等宽回退 | — | 路径、命令、分支、版本、token 用量、终端 |
| `text-2xl` | 20px | 700 品牌；500 问候标题 | 侧栏品牌字、新会话问候 |
| `text-lg` | 14px | 600 | 弹窗标题、设置导航品牌字 |
| `text-md` | 13px | 400 正文（行高 1.5）；500 行标题与控件文字（输入行与模型表模型名行高 1.4）；600 卡片标题、工具名 | 消息正文、气泡、会话与设置导航行标题、按钮、设置行标题 |
| `text-sm` | 12px | 400–600 | 工具名与参数、分支名（mono）、「显示更早会话（N）」 |
| `text-xs` | 11px | 400（行高 1.4）；500 版本号（mono）；600 分组标签 | 状态条、快捷键提示、设置行说明、命令块（mono）、rail 脚注、rail 工具行（页选择与缩放分段、主机当前主机按钮）、终端（mono，行高 1.6） |
| `text-2xs` | 10px | 500 百分比（mono）；600 chip 文字 | 仅 chip 与上下文百分比，不作句子 |

### 4.5 间距与圆角

间距档（17 项，`space-<px>`）：

| 档 | 值 | 用途 |
|----|----|------|
| `space-5` | 5px | 预设下拉行的纵向内边距（§5.4）、快速开始 chip 的纵向内边距（§5.3） |
| `space-1` `space-3` `space-18` | 1 / 3 / 18px | 预留：稿已定义、无引用；新组件消费前先在稿中落实例 |
| `space-2` | 2px | chip 纵向内边距、分段控件与开关的内边距与间距、空会话列表标题与说明的间距 |
| `space-4` | 4px | 侧栏与输入窗口的纵向 gap、rail 图标按钮间距 |
| `space-6` | 6px | 上下文行 gap、状态条与行纵向内边距 |
| `space-7` | 7px | 会话行、新会话行、设置导航行的纵向内边距 |
| `space-8` | 8px | 基准间隙：行内 gap、卡片内 gap、窗口主体 padding、主卡片与 rail 的间距 |
| `space-10` | 10px | 标题栏 gap、用户气泡纵向内边距、设置行纵向内边距 |
| `space-12` | 12px | 消息间距、状态条 gap、卡片横向内边距、侧栏横向内边距、rail 内容区内边距、输入窗口与快速开始行的间距 |
| `space-14` | 14px | 输入窗口内 gap 与纵向内边距、设置分组卡内边距、按钮横向内边距 |
| `space-16` | 16px | 标题栏横向内边距、输入窗口横向内边距、消息列纵向外边距、设置卡横向内边距 |
| `space-20` | 20px | 设置内容区 gap 与横向内边距 |
| `space-24` | 24px | 消息列、输入窗口、状态条的横向外边距 |
| `space-32` `space-40` | 32 / 40px | 新会话页块间距、纵向内边距 |

圆角档（稿内为字面量，尚未入 token；登记为 §4.6 预留）：6 控件 · 8 行与卡 · 10 设置分组卡 · 12 主卡片 / rail / 气泡 · 14 输入窗口与弹窗 · 999 pill。

### 4.6 预留 token（稿未登记）

实现不得消费本表，直到稿顶层 `tokens` 登记同名 token（设计规则 §4.3）。派生规则参照 §2.3：`A 向 B 混 n%` = 各通道 `A + (B − A) × n%`。已按此规则登记入稿的派生 token：`bg-hover`（亮 5%、暗 8%，`bg-sidebar` 向 `text-primary` 混合；亮色取 8% 时 `text-tertiary` 降到 4.30:1，故取 5%）、`bg-active`（两主题 16%）。圆角 token 登记的前置条件：gax 画布的 `cornerRadius` 只读数值，token 引用会让圆角消失（`docs/design-gaps.md` DG-08）。

| 预留 token | light | dark | 派生 | 用途 |
|------------|-------|------|------|------|
| `accent-hover` | `#0F5E59` | `#33C0B0` | `accent` 向 `text-primary` 混 14% | `accent` 实心按钮 hover |
| `radius-control` | 6px | | | 设置下拉、值框、分段滑块、设置关闭按钮、品牌色标 |
| `radius-item` | 8px | | | 图标按钮、行、会话标签页、工具卡、命令块、分段轨道 |
| `radius-card` | 10px | | | 设置分组卡 |
| `radius-surface` | 12px | | | 主卡片、rail 卡片、用户气泡、命令面板 |
| `radius-modal` | 14px | | | 输入窗口、弹窗 |
| `radius-pill` | 999px | | | chip、发送按钮、开关 |

### 4.7 Token 治理

新增、删除、别名与对账规则见设计规则 §4.3。gax 的落地口径：token 数量只在 §4 标题声明并带对账日期；`./scripts/doc-check.sh` 对账 §4 标题的总数、§4.3–§4.5 的分项计数与 §5.1 的稿页 id（清单 `docs/MANIFEST.json`，分项口径写在 `where` 里）；对比度与稿件逐项对账仍为人工（`AGENTS.md`「文档健康」）。对比度复测与处置记录见 `docs/design-gaps.md` §2。

## 5. 页面、布局与组件规格

### 5.1 页面地图

分组按界面面划分，稿内页序即下表行序：`session`（会话主窗口的状态流）→ `rail`（终端 / 浏览器 / 画布三种单态 rail）→ `hosts`（主机 rail：会话、列表、连接生命周期、表单、空态与错误态）→ `overlay`（命令面板与弹窗）→ `breakpoint`（窗口尺寸断点）→ `settings`（设置弹窗壳与其余分类）→ `settings-model`（设置 · 模型）。

| 分组 | 页 | 稿页 id · 视口 | 用途 | 稿 |
|------|----|----------------|------|----|
| session | 新会话 | `pg-new` · 1180×780 | 会话工作区空态 + 居中输入窗口 + 快速开始行 | 有 |
| session | 新会话 · 空会话列表 | `pg-first-run` · 1180×780 | 首次启动：侧栏会话列表为空（标题 + 一句因果的空态） | 有 |
| session | 会话 · 载入中 | `pg-loading` · 1180×780 | 切换或恢复会话：消息列保持高度 + 顶部一行（加载态） | 有 |
| session | 会话 · 运行中 | `pg-run` · 1180×780 | 消息列 + 工具卡 + 排队指示 | 有 |
| session | 会话 · 已停止 | `pg-stopped` · 1180×780 | 用户停止后的消息列：工具卡序列 + 末行「已停止」空心环 | 有 |
| session | 会话 · 运行失败 | `pg-failed` · 1180×780 | 展开的失败工具卡 + 错误卡 + 状态条摘要（错误态） | 有 |
| rail | 会话 · 终端 rail | `pg-rail` · 1180×780 | 右侧 rail 卡片 + 收窄的消息列 | 有 |
| rail | 会话 · 浏览器 rail | `pg-browser` · 1180×780 | 导航行 + 页面查看器 | 有 |
| rail | 会话 · 画布 rail | `pg-canvas` · 1180×780 | 页选择 / 缩放 / 导出 + 位图 | 有 |
| hosts | 会话 · 主机 rail | `pg-ssh` · 1180×780 | 主机 rail（与终端 rail 互斥）：工具行只有当前主机按钮，内容区是已连接的 SSH 会话 | 有 |
| hosts | 会话 · 主机 rail · 主机列表 | `pg-ssh-hosts` · 1180×780 | 点当前主机按钮：内容区换成已保存主机列表（名称 + 连接说明 +「使用中」chip + 编辑 / 删除）+ 添加主机 | 有（拟定） |
| hosts | 会话 · 主机 rail · 连接中 | `pg-ssh-connecting` · 1180×780 | 点了主机行：目标行 chip「连接中」、该行编辑 / 删除禁用，主机位「连接中…」，脚注「正在连接 backup…」 | 有（拟定） |
| hosts | 会话 · 主机 rail · 连接失败 | `pg-ssh-connect-failed` · 1180×780 | 目标行 chip「连接失败」，主机位「未连接」，脚注给 ssh 报错原文（`diff-red`），点行重试 | 有（拟定） |
| hosts | 会话 · 主机 rail · 会话已退出 | `pg-ssh-exited` · 1180×780 | 会话结束回到主机列表：退出的那台 chip「已退出」，主机位「未连接」，脚注给退出码 | 有（拟定） |
| hosts | 会话 · 主机 rail · 添加主机 | `pg-ssh-host-form` · 1180×780 | 内容区的添加 / 编辑主机表单 | 有（拟定） |
| hosts | 会话 · 主机 rail · 没有主机 | `pg-ssh-empty` · 1180×780 | 主机 rail 打开但没有已保存的主机：主机位禁用占位，内容区空态 + 添加主机（空态） | 有（拟定） |
| hosts | 会话 · 主机 rail · 主机列表读取失败 | `pg-ssh-hosts-error` · 1180×780 | 注册表损坏：主机位禁用占位 + 错误行 + 修复指引 + 重试，添加主机禁用，列表不回退为空（错误态） | 有（拟定） |
| overlay | 命令面板 | `pg-palette` · 1180×780 | ⌘K：搜索框 + 命令列表 + 键盘提示 | 有 |
| overlay | 命令面板 · 无匹配 | `pg-palette-empty` · 1180×780 | 查询无结果 | 有 |
| overlay | 导出 PNG 弹窗 | `pg-export` · 1180×780 | 短表单弹层（480） | 有 |
| overlay | 确认弹窗 · 移除工作区 | `pg-confirm` · 1180×780 | 危险操作确认（400） | 有 |
| overlay | 确认弹窗 · 移除主机 | `pg-hosts-remove` · 1180×780 | 主机列表行内删除：危险操作确认（400） | 有（拟定） |
| overlay | 确认弹窗 · 移除服务商 | `pg-settings-model-remove` · 1180×780 | 危险操作确认（400） | 有（拟定） |
| breakpoint | 会话 · 终端 rail · 960×600 | `pg-narrow-rail` · 960×600 | 断点：侧栏折叠、rail 360 | 有 |
| breakpoint | 会话 · 侧栏折叠 · 800×600 | `pg-min` · 800×600 | 最小支持窗口 | 有 |
| settings | 设置 · 常规（暗） | `pg-settings` · 1180×780 | 设置弹窗壳 + 常规页 | 有 |
| settings | 设置 · 常规（亮） | `pg-settings-light` · 1180×780 | 亮色对等校验 | 有 |
| settings | 设置 · 终端 | `pg-settings-terminal` · 1180×780 | 字体 / 字号 / 回滚 / Shell / 响铃 | 有（拟定） |
| settings | 设置 · 快捷键 | `pg-settings-keys` · 1180×780 | §7.2 的快捷键表 | 有 |
| settings | 设置 · 会话 | `pg-settings-sessions` · 1180×780 | 启动时 / 软预算提示 / 自动命名 | 有（拟定） |
| settings | 设置 · 关于 | `pg-settings-about` · 1180×780 | 版本 / 运行环境 / 致谢 | 有（拟定） |
| settings-model | 设置 · 模型 | `pg-settings-model` · 1180×780 | 已添加服务商的列表卡：每行 = 名称 + 模型数 + 行内操作 + 启用开关，说明行「接口类型 · Endpoint」+ 密钥状态 chip；展开的行下接密钥行与模型表，添加模型表单收起 | 有（拟定） |
| settings-model | 设置 · 模型 · 空列表 | `pg-settings-model-empty` · 1180×780 | 没有服务商：一句因果，入口是头行的「添加服务商」（空态） | 有（拟定） |
| settings-model | 设置 · 模型 · 服务商还没有模型 | `pg-settings-model-nomodels` · 1180×780 | 刚添加、还没有模型的服务商展开：空模型列表 + 默认展开的添加模型表单（自由输入模型 ID）（空态） | 有（拟定） |
| settings-model | 设置 · 模型 · 已添加但缺密钥 | `pg-settings-model-nokey` · 1180×780 | 服务商未设置密钥：说明行 chip「未设置」+ 密钥提示；模型行尾 chip「缺密钥」，单选环禁用 | 有（拟定） |
| settings-model | 设置 · 模型 · 读取失败 | `pg-settings-model-error` · 1180×780 | profiles 损坏：错误行 + 重试，添加禁用，列表不回退为空（错误态） | 有 |
| settings-model | 设置 · 模型 · 添加服务商 | `pg-settings-model-add` · 1180×780 | 添加服务商弹窗（480）：服务商预设下拉 + 名称 / 接口类型 / Endpoint / 密钥环境变量 | 有（拟定） |
| settings-model | 设置 · 模型 · 添加服务商 · 预设展开 | `pg-settings-model-presets` · 1180×780 | 服务商下拉展开：自定义 + 四组内建预设 | 有（拟定） |

「拟定」= 稿已画、行与文案未经确认（`docs/design-gaps.md` DG-23），未确认前不得实现。稿内其余页面按 token 双主题取值，用 `-export-theme light` 即得亮色版，不逐页另画。

稿页 ↔ 窗口状态：单窗口、单路由；稿页 `state` 字段即窗口状态（`view` / `run` / `rail` / `modal` / `tab` / `theme` / `load` / `sessions` / `width` / `sidebar` / `hosts` / `provider` / `key` / `preset` / `profiles` / `conn`），可组合（`pg-rail` = 运行中 + 终端 rail，`pg-narrow-rail` = 运行中 + 终端 rail + 宽 960 + 侧栏折叠，`pg-ssh-hosts` = 运行中 + 主机 rail + 主机列表，`pg-ssh-empty` = 运行中 + 主机 rail + 没有已保存的主机，`pg-settings-model-nokey` = 设置 · 模型 + 展开 DeepSeek + 密钥未设置）。`rail` 取 `terminal` / `hosts` / `browser` / `canvas`（同一时间只开一个），`hosts` 取 `list` / `form` / `empty` / `error`，`modal` 取 `hosts-remove`（移除主机确认），`conn` 取 `connecting` / `failed` / `exited`（SSH 连接生命周期，只在 `hosts` = `list` 时出现）。无深链、无权限回落（本地单用户）。

### 5.2 布局系统

基准画布 1180×780，窗口底色 `bg-sidebar`。骨架自上而下：

```text
标题栏 44 ·············································· bg-sidebar
窗口主体  padding 4 / 8 / 8 / 0 · gap 8
  侧栏 264          主卡片 fill · bg-main · r12 [· rail 400 · bg-main · r12]
  （纵向）           内容区 fill → 1px 线 → 状态条
```

| 区域 | 固定顺序（自上而下 / 自左而右） |
|------|--------------------------------|
| 标题栏（高 44，横向内边距 16，gap 10，底 `bg-sidebar`，下方无线） | ① 红绿灯 ×3（12px，间距 8；平台原生） ② 侧栏开关 28×28（`panel-left` 16） ③ 会话标签页（有活动会话时）：`bg-card` r8，内边距 6/10，gap 8 = 标题 `text-md`/500 + 状态点 7 + `x` 12 ④ 新建 28×28（`plus`） ⑤ 弹性空隙 ⑥ rail 组（间距 4）：终端 / 主机 / 浏览器 / 画布 28×28，关闭时图标 `text-secondary`（无会话时 `text-tertiary`），激活时 `bg-active` 底 + `accent` 图标；主机按钮（`server` 16）切换主机 rail（§5.3），与终端 rail 互斥，打开期间为激活态；画布项仅在启用 `-ax` 时出现 ⑦ 搜索、帮助、主题、设置各 28×28，图标 `text-secondary` |
| 侧栏（宽 264，纵向 gap 4，内边距 0 / 12 / 12 / 12，底 `bg-sidebar`） | ① 品牌行：色标 18×18 `accent` r6 +「gax」`text-2xl`/700 ② 新会话行 r8：`square-pen` 14 +「新会话」`text-md`/500 +「⌘⇧N」`text-xs`；新会话视图下 `accent-soft` 底 + `accent`，否则无底、图标 `text-secondary` ③ 分组标签「工作区」`text-xs`/600 `text-tertiary` ④ 工作区行 r8：`folder` 15 + 名称 `text-md`/500 + 分支 `font-mono` `text-sm` `text-tertiary` + `message-square-plus` 13 + `trash` 13（常显 `text-tertiary`） ⑤ 会话列表（滚动，gap 2）：会话行 r8，内边距 7 / 8 / 7 / 12，全部同一左边距；分支与重试子会话只靠文字 `text-tertiary` 区分，不缩进；「显示更早会话（N）」`text-sm` `text-tertiary` ⑥ 弹性空隙 ⑦ 版本块（无分割线）：「gax 0.1.0」`font-mono` `text-xs`/500 `text-secondary` |
| 主卡片（fill，`bg-main`，r12，纵向） | ① 内容区 fill（§5.3） ② 1px `border-subtle` ③ 状态条：内边距 6 / 24，gap 12（§5.3） |
| rail 卡片（宽 400，960–1179 时 360；`bg-main`，r12，纵向，与主卡片间距 8） | ① 头行 44：类型图标 14 `accent` + 名称 `text-md`/500 + 说明 chip（主机没有）+ 弹性 + 关闭 28×28 ② 1px 线 ③ 工具行（内边距 8 / 12，控件高 28；只有主机 rail 有：当前主机按钮（点击把内容区从会话换成主机列表）；终端 rail 没有工具行，浏览器与画布见 §5.3）+ 1px 线 ④ 内容区 fill ⑤ 1px 线 ⑥ 脚注：内边距 6 / 12，状态 `text-xs` `text-tertiary` + 弹性 + 快捷键提示（只有终端 rail 有「⌘T」）；数据型状态（终端会话、主机会话、浏览器 URL、画布页信息）用 `font-mono`，状态句用界面字体 |

- 会话行：默认标题 `text-md` `text-secondary`；hover `bg-hover`；选中 `bg-card` + `text-primary`/500 + 状态 chip。标题单行，超出省略号；gax 画布不画省略号，稿内 mock 标题取放得下的长度（`docs/design-gaps.md` DG-22）。
- 侧栏折叠（标题栏开关）：侧栏不占宽，窗口主体左内边距变 8，主卡片占满；会话切换经标题栏标签页与 ⌘K。稿 `pg-narrow-rail`、`pg-min`。
- 固定高度元素（标题栏、rail 头行、状态条）不压缩；只有消息列、会话列表、rail 内容区、设置内容区滚动。
- 稿内各 session 页逐实例复制标题栏、侧栏、输入窗口、状态条，是有意的逐实例表达，不是缺陷；抽 symbol 的前置条件见 §5.6。

### 5.3 工作区规格

**新会话（会话工作区空态）**。意图：直接说出任务，并知道 gax 在哪里做事。内容区居中列（纵向居中，内边距 40 / 24，gap 32）：问候块（「在 gax 中开始新任务」`text-2xl`/500 + 说明「gax 在当前工作区读代码、改文件、跑命令，每一步都在对话里可见。」`text-md` `text-secondary`，gap 8）→ 输入区（宽 840，纵向 gap 12）= 输入窗口 + 快速开始行。快速开始行左对齐、与输入窗口同宽：标签「试试这样问」`text-xs` `text-tertiary` + 三个 chip（`bg-input` r8，内边距 5 / 10，`text-xs` `text-secondary`），gap 8；点 chip 把文案填入输入行、不直接发送；文案为拟定（`docs/design-gaps.md` DG-23）：「说明当前仓库的模块结构」「修复当前失败的测试」「检查没有测试覆盖的改动」。快速开始行只在会话工作区空态出现，有消息后消失（稿 `pg-new`、`pg-first-run`）。

**会话 · 消息列**。意图：一眼看出 Agent 说了什么、调了什么、是否已停下。列宽 840 居中（rail 时 444，与输入窗口同宽），外边距 16 / 24，项间距 12：

| 元素 | 几何（token） | 状态与文案 |
|------|---------------|------------|
| 用户消息 | 右对齐气泡：`accent-soft`，r12，内边距 10 / 12，`text-md`；最大宽度为列宽 80% | — |
| 助手正文 | 无底、整列宽、`text-md`/400、行高 1.5；代码块 `font-mono` `text-xs`，底 `bg-input` r8，内边距 8 / 10 | 流式输出时末尾跟运行提示行 |
| 工具卡 | 整列宽 `bg-card` r8，内边距 8 / 12，gap 8：图标 13 `accent` + 名称 `font-mono` `text-sm`/600 + 参数 `font-mono` `text-sm` `text-secondary`（单行，超出省略）+ 增删 `+N` / `-N` `font-mono` `text-xs`/600（`diff-green` / `diff-red`）+ 弹性 + 状态 chip + 大小或耗时 `font-mono` `text-xs` `text-tertiary` + `chevron-down` 13 | chip：运行中 / 完成 / 失败。展开后在卡内追加输出块（`bg-input` r8，内边距 8 / 10，`font-mono` `text-xs`，行高 1.6，超 16 行块内滚动） |
| 运行提示行 | 状态点 8 + 文字 `text-xs` `text-tertiary`，gap 8 | 「正在生成…」（`accent` 呼吸）/「已停止」（空心环 `text-tertiary`） |

- 工具图标映射：`read` → `file-search`；`bash` → `square-terminal`；`apply_changes` / `write` → `file-pen`；`ls` → `folder-open`；`grep` → `text-search`；`delegate` → `users`；表外工具补稿时在此登记，登记前用 `file-search`。工具卡展开后头行的 `chevron-down` 换成 `chevron-up`（稿 `pg-failed`）。
- 工具卡展开内容：`bash` 显示命令或输出块（`bg-input` r8，内边距 8 / 10，`font-mono` `text-xs` `text-primary`）；`write` / `apply_changes` 显示 `+N -N` 摘要，展开为 diff 块（增行 `diff-green`、删行 `diff-red`）。

**会话 · 输入窗口**。意图：任何时刻都能输入，且知道按下去会发生什么。自上而下 gap 4：上下文行 → 窗体（`bg-card` r14，内边距 14 / 16 / 12 / 16，内部 gap 14：输入行 → 底栏）。宽 840 居中，外边距 8 / 24；rail 时随主卡片伸缩。

| 部件 | 规格 |
|------|------|
| 上下文行 | gap 6：百分比 `font-mono` `text-2xs`/500 `text-tertiary`（定宽 28、高 14，左对齐；轨道起点不随位数移动）+ 2px 轨道 `bg-input` r1 + 填充 r1；填充宽度 = 轨道宽 × 百分比（取整；0% 不画填充节点）。颜色随预算：未达软预算 `accent`，达软预算 `warn`，达硬预算 `diff-red`（阈值引用行为契约的压缩双预算） |
| 输入行 | `text-cursor-input` 15 `text-tertiary` + 占位 `text-md` `text-secondary`；多行自增高至 8 行后内滚动；⌘回车 发送 |
| 底栏（高 30） | gap 14：模型 chip（`sparkles` 14 `accent` + 模型名 `text-md`/500 + `chevron-down` 12）· 分支（`git-branch` 12 + `font-mono` `text-xs` `text-tertiary`）· 排队指示（`warn` 点 7 + 条数 `font-mono` `text-xs`）· 弹性 · 用量文字 `font-mono` `text-xs` `text-tertiary` · 发送按钮 30 圆 |

| 状态 | 占位 / 用量文字 | 发送按钮 |
|------|-----------------|----------|
| 空闲、无输入 | 「向 gax 描述任务，⌘回车 发送；运行中输入会排队为后续消息。」/「上下文 0 / 200K」 | `accent-soft` 底 + `accent` `arrow-up`（弱化） |
| 空闲、有输入 | 同上 | `accent` + `arrow-up` |
| 运行中 | 运行中提交的输入转为排队消息：原文留在输入行、前缀「排队一条消息：」、颜色降为 `text-secondary` /「输入 12.4K · 输出 3.1K」 | `accent` + `square`（停止） |
| 载入中 | 占位同空闲；上下文行百分比位「—」、用量「上下文 — / 200K」（会话尚未载入，用量未知，不写 0） | 同空闲 |

**Rail 内容区**。意图：看 Agent 刚才看到的输出，或自己动手。rail 是用户通道，与 Agent 的工具调用分开展示；头行 chip 说明通道类型。

| rail | 头行 chip 与内容区 | 脚注 |
|------|---------------------|------|
| 终端 | 「login shell」；没有工具行，只跑本机 shell；内容区底 `term-bg`，内边距 12，gap 6；`font-mono` `text-xs`，每行（含提示符行与续行）`lineHeight` 1.6；提示符与成功输出 `term-green`，命令与普通输出 `term-text`，横幅与次要输出 `term-dim`（终端区只用 `term-*`：亮色主题浅底深字，暗色主题深底浅字，取值见 §4.3）；光标 `term-green` 块 7×13 | 「bash · 80×24 · cwd <路径>」+「⌘T」 |
| 主机 | 独立的 rail（标题栏主机按钮切换，与终端 rail 互斥）：头行 `server` 14 +「主机」，不放 chip，当前主机只在工具行出现一次；工具行只有当前主机按钮（`bg-input` r6，高 28，定宽 160，显示主机名称，超出省略；点击把内容区从会话换成主机列表，列表里点另一台 = 断开当前会话再连新的——连接时机为拟定，`docs/design-gaps.md` DG-23；内容区是主机列表时箭头换 `chevron-up`，再点回到会话内容区）+ 弹性，工具行不放「添加主机」。内容区五种内容：已连接的 SSH 会话（同终端，稿 `pg-ssh`）、主机列表（稿 `pg-ssh-hosts`）、添加 / 编辑表单（稿 `pg-ssh-host-form`）、没有主机的空态（稿 `pg-ssh-empty`）、读取失败（稿 `pg-ssh-hosts-error`），后四种的规格见 §5.4「SSH 主机列表」；连接中 / 连接失败 / 会话退出三态都停在主机列表，状态写在列表行 chip、主机位与脚注（§5.4「连接生命周期」）。没有已保存的主机时主机位换成禁用占位「没有已保存的主机」，读取失败时换成禁用占位「主机列表不可用」，三态期间换成占位「连接中…」或「未连接」；空态内容区不留终端底，居中放「还没有保存的主机」+「保存后在这里选择主机，连接走系统 ssh。」（定宽 240）与主按钮「添加主机」 | 会话态同终端（等宽）；主机列表与表单态「连接走系统 ssh」；连接中 / 连接失败 / 会话退出三态换成对应状态文字（界面字体，§5.4）；空态与错误态没有脚注 |
| 浏览器 | chip「Chromium · CDP」；工具行：后退 / 前进 / 停止 / 刷新各 28×28 r8（图标 16）+ 地址栏（`bg-input` r8，高 28，`lock` 12 + URL `font-mono` `text-xs`）+「前往」次级按钮；内容区 `bg-input` r8 的页面查看器；指针与键盘透传属上游阻塞项，见 `docs/upstream-viva-pointer.md` | 当前 URL（`font-mono`，超 48 字符省略） |
| 画布 | chip「<文件名> · ax <版本>」；工具行：页选择（`bg-input` r6，高 28，内边距 6 / 10，`font-mono`）+ 缩放分段「适应 / 50% / 100% / 200%」（`text-xs`）+ 弹性 +「导出 PNG」次级按钮；内容区 `bg-input` r8 容器内居中的位图 | 当前页名 · 尺寸 · 缩放（`font-mono`，超 48 字符省略） |

浏览器页查看器里的缩略图与画布内容区的预览位图是缩略 mock：几何用字面量（间距 2 / 3、圆角 1–4），不取 §4 token，也不对账。

**状态条**。左起：工作区名 `text-xs`/600 `text-secondary` ·「路径 · 分支」`font-mono` `text-xs` `text-tertiary` · 模型 `text-xs` `text-tertiary` · 弹性 ·「⌘K 命令面板」。rail 展开时省略路径，分支改为「`git-branch` 12 + 分支名 `font-mono` `text-xs` `text-tertiary`」接在工作区名之后，与输入窗口底栏的分支同形（稿 `pg-rail`、`pg-ssh`、`pg-browser`、`pg-canvas`、`pg-narrow-rail`、`pg-min`）。fail-closed 报错（profiles、ssh-hosts、工作区注册表损坏）以 `diff-red` 文字替换左起首项并保留原因原文。整轮运行失败时在模型名之后、弹性空隙之前插入 `diff-red` 摘要（如「运行失败：529 overloaded」，稿 `pg-failed`）。

**三态**：

- 空：会话工作区 = 新会话页；会话列表为空时在列表位显示「还没有会话」（`text-xs`/500 `text-secondary`）+「发送第一条任务后会出现在这里。」（`text-xs` `text-tertiary`，定宽 220，gap 2），不再重复入口行——侧栏顶部已有高亮的「新会话 ⌘⇧N」行，任务入口是中央输入窗口（稿 `pg-first-run`）。
- 加载：切换或恢复会话时消息列保持滚动容器高度，顶部一行「正在载入会话…」`text-xs` `text-tertiary`；不画骨架，输入窗口与状态条照常（稿 `pg-loading`）。载入期间标题栏标签页不画状态点（运行状态未知），输入窗口的用量位写「—」（上下文行百分比位与底栏用量都写「—」，不写 0）。
- 错误：一轮运行失败（stopReason=error）在消息列末尾放错误卡（`bg-card` r8，内边距 8 / 12：头行 = `circle-x` 13 `diff-red` +「运行失败」`text-sm`/600 + 弹性 +「重试」次级按钮；下一行为原因 `font-mono` `text-xs` `text-secondary`，定宽换行），标签页状态点与侧栏 chip 转为失败色，状态条同步摘要。失败 chip 标记单个工具，错误卡标记整轮运行（稿 `pg-failed`）。设置读存储失败的错误态见 §5.4。

### 5.4 弹层体系

| 弹层 | 宽 | 高 | 底 · 圆角 | 结构 |
|------|----|----|-----------|------|
| 设置 | 760 | 660，内容区内滚动 | `bg-main` · r14，`clip` | 左导航 200（`bg-sidebar`）+ 内容区（gap 20，内边距 16 / 20 / 20 / 20） |
| 命令面板 | 620 | 自适应，最多 10 行 × 行距 34；距窗口上沿 96 | `bg-card` · r12 | 搜索框（内边距 12）→ 命令列表（内边距 4）→ 键盘提示行 |
| 导出 PNG | 480 | 自适应 | `bg-main` · r14 | 内边距 20，gap 12：标题「导出 PNG」+ 一句说明（`text-xs` `text-secondary`，定宽 440）+ 字段（输出目录整行 / 主题下拉 180 + 缩放分段，三段等宽拉伸）+ 取消 → 导出 |
| 确认 | 400 | 自适应 | `bg-main` · r14 | 内边距 20，gap 12：标题 `text-lg`/600 + 说明（对象、执行通道、不可恢复后果）+ 取消 → 危险按钮 |
| 添加服务商 | 480 | 自适应 | `bg-main` · r14 | 内边距 20，gap 12：标题行（标题 `text-lg`/600 + 关闭 28×28）→ 一句说明 → 字段卡（服务商预设下拉整行；名称、接口类型、Endpoint、密钥环境变量各整行）→ 取消 → 添加（编辑视图：保存） |

宽度阶梯只有 400 / 480 / 620 / 760 四档，由内容形态决定（确认：移除工作区、移除服务商、移除主机 / 短表单：导出 PNG 与添加服务商 / 列表：命令面板 / 双栏设置），禁止按页另起宽度。遮罩一律 `scrim`；所有弹层 Esc 关闭，无强制流程。

**设置弹窗**。导航列（`bg-sidebar`，内边距 14 / 10 / 10 / 10）：品牌行（色标 18 +「设置」`text-lg`/600）→ 搜索框（`bg-card` r8，`search` 14 + 占位）→ 分组「应用」（常规 / 模型 / 终端 / 快捷键）与「系统」（会话 / 关于）：分组标签 `text-xs`/600 `text-tertiary`，行高约 30（内边距 7 / 10，gap 10），图标 14，选中行 `bg-card` r8 + `text-primary`/500，未选中图标 `text-tertiary`、文字 `text-secondary` → 弹性 → 底部「v0.1.0」+ `file-braces` 12 +「settings.json」（`font-mono` `text-xs` `text-tertiary`）。内容区：头行（高 30：分类名 `text-lg`/600 + 弹性 + 关闭 28×28）→ 分组卡（`bg-card` r10，内边距 14 / 16：卡标题 `text-md`/600 → 行，行间 1px 线）。行 = 标签块（标题 `text-md`/500 + 说明 `text-xs` `text-tertiary`，行高 1.4，gap 2）+ 控件（宽 180），纵向内边距 10，gap 16。单卡分类（终端 / 快捷键 / 会话）的卡不重复分类名作标题，行从卡顶直接开始。设置以搜索框过滤导航与行；「模型」分类不用分组卡，头行的主按钮插在弹性空隙与关闭之间（间距 12），内容区是下文的单张服务商列表卡。主机不在设置里，走主机 rail 的主机列表（§5.3 与下文「主机列表」）。

**命令面板**。打开即聚焦搜索框（占位「输入命令名…」；有词时文字 `text-primary` + `accent` 光标）；行为「名称 `text-md` + 弹性 + 快捷键提示 `text-xs` `text-tertiary`」，行距 34，选中行 `bg-input` r8；底部键盘提示行「↑ ↓ 移动」「Enter 执行」「Esc 关闭」（gap 12，内边距 8 / 12）；↑ ↓ 移动、Enter 执行、Esc 关闭；无匹配时列表位一行居中「没有匹配的命令」（稿 `pg-palette`、`pg-palette-empty`）。rail 同一时间只开一个，命令集随状态增减：未开 rail = 新会话 ⌘⇧N / 打开终端 rail ⌘T / 打开主机 rail / 打开浏览器 rail / 打开画布 rail / 分支选中会话 / 重试选中会话；开着某 rail 时该行变为「关闭 <rail> rail」；画布 rail 打开时追加「导出当前页 PNG」。

**设置各分类**。「拟定」的行未经确认（`docs/design-gaps.md` DG-23），未确认前不得实现：

| 分类 | 分组卡与行 |
|------|-----------|
| 常规 | 「界面」：主题（下拉）/ 界面字号（下拉）；「执行」：大结果外置（分段 256 KiB / 1 MiB）；「工作区」：已添加的工作区（「管理（N）」次级按钮）/ 数据目录（值框 + `folder-open`） |
| 模型（拟定） | 头行之下单张服务商列表卡：每行一个已添加的服务商（行内操作 + 启用开关 + 密钥状态），展开的行下接密钥行、模型表与默认收起的「添加模型」表单；头行右侧是主按钮「添加服务商」；见下文「模型分类」 |
| 终端（拟定） | 字体（下拉）/ 字号（值框，px）/ 回滚行数（值框）/ Shell（下拉）/ 响铃（开关） |
| 快捷键 | §7.2 的快捷键表：动作 + 键帽；卡下一句「非 macOS 平台把 ⌘ 换成 Ctrl。快捷键暂不可自定义。」 |
| 会话（拟定） | 启动时（下拉：新会话 / 恢复最近会话）/ 软预算提示（开关）/ 自动命名（开关） |
| 关于（拟定） | 品牌块（色标 18 + gax `text-2xl`/700 + 版本 `font-mono`）+「运行环境」（Viva / Go / 数据目录）+「致谢」（motty · Apache-2.0、Noto Sans SC · OFL） |

**模型分类**。结构是「服务商 → 模型」两级（§2.3）：用户添加过的服务商排成一张列表，每个服务商名下挂它的模型。内容区在头行之下只有一张服务商列表卡，内容宽 520；没有常驻的供应商目录，内建服务商移进「添加服务商」弹窗的预设下拉。头行 =「模型」`text-lg`/600 + 弹性 + 主按钮「添加服务商」（带 `plus` 13 `text-inverse`）+ 间距 12 + 关闭 28×28。一个服务商 = 预设（自定义时为所选接口类型）+ 名称 + Endpoint + 密钥环境变量 + 启用状态；Endpoint 属于服务商，不逐模型填。字段与行仍为拟定（`docs/design-gaps.md` DG-23）。

- 服务商列表卡（`bg-card` r10，内边距 14 / 16）。服务商行 = 行头 + 说明行（+ 展开部分），行间 1px 线，纵向内边距 10 / 10；同一时间只展开一行，点行头切换、再点收起。
  - 行头（高 28，gap 8）= `chevron-down` 13 `text-tertiary`（展开后换 `chevron-up`）+ 名称 `text-md`（展开行 `text-primary`/500，其余 `text-secondary`）+ 模型数「N 个模型」`text-xs` `text-tertiary`（还没有模型时不显示）+ 弹性 + 行内操作：测试连接（`plug-zap` 15）/ 编辑（`file-pen` 15）/ 删除（`trash` 15）图标按钮 28，间距 4，再隔 8 是启用开关。图标 `text-secondary`；三个按钮没有文字标签，各带同名提示（测试连接 / 编辑 / 删除）。
  - 说明行（左缩进 21 = 展开箭头宽 + 间距，下内边距 10，gap 8）= 接口类型（`text-xs` `text-tertiary`）+「·」+ Endpoint（`font-mono` `text-xs` `text-tertiary`，定宽 280 换行）+ 弹性 + 密钥状态 chip（已设置 / 未设置 / 无需密钥，配色见 §5.5）。接口类型取 `apiFormat` 的显示名：Anthropic / OpenAI Responses / OpenAI 兼容。状态全称放在这一行：列表只列用户添加过的服务商，不会再出现整列「未设置」的噪音。
  - 展开部分（左缩进 21）：1px 线 → 密钥行 → 模型表 → 添加模型表单。
  1. 密钥行（上内边距 10）=「API 密钥」`text-xs`/600 `text-tertiary`（宽 56）+ 变量名（`font-mono` `text-xs` `text-secondary`）+ 弹性 +「从环境变量读取」`text-xs` `text-tertiary`；未设置时下方一行提示：`triangle-exclamation-point` 13 `warn` +「设置这个环境变量后重启 gax，模型才可用。」（`text-xs` `text-secondary`，定宽 290 换行）；变量名就在上一行，提示里不再重复。无需密钥的服务商没有密钥行（稿 `pg-settings-model` 的 Ollama 行）。说明行的「未设置」chip 用中性配色：`warn` 文字在 `bg-main` 上不达标（`docs/design-gaps.md` §2）。
  2. 模型表（上内边距 10）。表头行 =「模型」`text-xs`/600 `text-tertiary` + 弹性 +「添加模型」次级按钮（带 `plus` 13；表单展开时改「收起」、无图标）。列头 =「默认」（宽 22，压在单选环上方，说明单选环的用途）/「模型」/「上下文」（宽 40，右对齐）/「输出上限」（宽 44，右对齐），`text-2xs` `text-tertiary`。模型行单行（内边距 8 / 0，行间不画线，gap 8）= 单选环 14（默认模型，跨服务商单选）+ 模型名 `text-md`/500（定宽 120，超出换行）+ 模型 ID（`font-mono` `text-xs` `text-tertiary`，定宽 180，超出换行）+ 上下文（`text-secondary`）与输出上限（`text-tertiary`）（`font-mono` `text-xs`，右对齐）+ 删除图标按钮 28。内容宽从 348 放到 520 后，25–30 个字符的真实 ID（`claude-3-5-sonnet-20241022`）与名称、数值列同排仍留在卡内，所以不再独占一行。已保存但密钥未设置的模型：数值列与删除之间加 chip「缺密钥」（`warn-soft` + `warn`，此时 ID 列宽 126），单选环禁用（稿 `pg-settings-model-nokey`）。空态（稿 `pg-settings-model-nomodels`）：列表位「还没有添加 <服务商> 模型」`text-md`/500 +「在下面填入模型 ID 并点「添加」，它会出现在这里。」`text-xs` `text-tertiary`（定宽 300），其下 1px 线接默认展开的添加模型表单。
  3. 添加模型表单（默认收起；点「添加模型」展开，展开时该按钮改「收起」；当前服务商没有模型时默认展开，稿 `pg-settings-model-nomodels`）。展开后接在模型表下（1px 线，上内边距 10，gap 8）：字段「模型」→ 按钮行（弹性 + 取消 → 添加）。「模型」标签行右侧带输入提示：服务商在模型目录内「选择或输入模型 ID」，其余「填入供应商文档里的模型 ID」。模型控件：服务商在模型目录内时为整行下拉（占位「选择模型」，展开后是与列头同形的目录表：模型 / 上下文 / 输出上限）；否则为自由输入（占位「模型 ID」）。稿内画的是自由输入这一种；下拉只在规范里，不单设稿页。
- 行内操作的状态。测试连接：点后说明行的 chip 位换成「正在测试…」，结果为 chip「连接正常」（`success-soft` + `diff-green`）或「连接失败」（`danger-soft` + `diff-red`），失败时下一行放原因（`text-xs` `text-secondary`）；密钥未设置时不发请求，直接显示「未设置密钥」。启用开关：关闭后该服务商的模型不出现在输入窗口的模型列表里，也不能设为默认；它名下有默认模型时，默认改到第一个启用服务商的第一个模型（稿 `pg-settings-model` 的 Ollama 行画的是关闭态）。编辑：打开「添加服务商」弹窗的编辑视图。删除：弹确认（400），标题「移除服务商「<名称>」？」，说明「只从 gax 移除 <名称> 和它的 N 个模型，不影响服务商那边的账号。移除后这些模型不再出现在模型列表里；默认模型在它名下时要重新选一个。之后要用，重新添加服务商即可。」，取消 → 危险按钮「移除服务商」（稿 `pg-settings-model-remove`）。测试连接的进行与结果两态只在规范里，不单设稿页。
- 空列表（稿 `pg-settings-model-empty`）：卡内两行「还没有添加服务商」`text-md`/500 +「点「添加服务商」选一个内建服务商，或填自定义地址；添加后在这里管理它的模型。」（`text-xs` `text-tertiary`，定宽 440），入口是头行的主按钮。
- 「添加服务商」弹窗（宽 480，稿 `pg-settings-model-add`；编辑视图标题「编辑服务商」、预设下拉锁定、按钮「保存」）：标题行（`text-lg`/600 + 弹性 + 关闭 28×28）→ 一句说明「密钥不在这里填写，只填读取它的环境变量名。」（`text-xs` `text-secondary`，定宽 440）→ 字段卡（`bg-card` r10，内边距 14 / 16，gap 12）：服务商（整行下拉，默认「自定义」，标签行右侧提示「内建服务商会预填下面的字段」）→ 名称（占位「我的服务商」）→ 接口类型（下拉：OpenAI 兼容 / Anthropic）→ Endpoint（占位「填服务商文档里的 API 地址」；选了预设则预填，自定义必填）→ 密钥环境变量（`font-mono`，如 `OPENAI_API_KEY`；输入框下一行说明「密钥从这个环境变量读取，不保存到 gax。」）→ 取消 → 添加。
- 预设下拉展开（稿 `pg-settings-model-presets`）：列表接在「服务商」字段下方、盖住下面的字段；选中项 `bg-input` r8 + `text-primary`/500。列表 = 自定义 + 官方 API（Anthropic / OpenAI / Google Gemini / DeepSeek / 智谱 GLM / Kimi / MiniMax）/ 网关（OpenCode Go / Command Code / OrcaRouter）/ 本地（Ollama）/ 离线（Demo）；分组标签 `text-xs`/600 `text-tertiary`（放在内边距 6 / 10 / 0 / 10 的外框里；gax 画布不计入 text 节点的 padding），预设行高约 29（内边距 5 / 10，r8），`text-md` `text-secondary`。选预设即预填名称、接口类型、Endpoint 与密钥环境变量，四项都仍可改。稿内把列表画在字段卡内、与字段同宽，不画浮层。

| 预设 | providerId（`internal/provider`） | 接口类型（`apiFormat`） | 默认 Endpoint（§6.3 登记后才预填） | 密钥来源环境变量 |
|------|-----------------------------------|------------------------|----------------------------------|------------------|
| Anthropic | `generic-anthropic-compatible` | Anthropic | `https://api.anthropic.com/v1/messages` | `ANTHROPIC_API_KEY` |
| OpenAI | `openai` | OpenAI Responses | `https://api.openai.com/v1` | `OPENAI_API_KEY` |
| Google Gemini | `gemini` | OpenAI 兼容 | 未登记 | `GEMINI_API_KEY` |
| DeepSeek | `deepseek` | OpenAI 兼容 | `https://api.deepseek.com` | `DEEPSEEK_API_KEY` |
| 智谱 GLM | `zhipu-glm` | OpenAI 兼容 | 未登记 | `ZHIPU_API_KEY` |
| Kimi | `kimi` | OpenAI 兼容 | 未登记 | `MOONSHOT_API_KEY` |
| MiniMax | `minimax-chat` | OpenAI 兼容 | 未登记 | 无专属变量，取 `GAX_API_KEY` |
| OpenCode Go / Command Code / OrcaRouter | `opencode-go` / `command-code` / `orcarouter` | OpenAI 兼容 | 未登记 | 无专属变量，取 `GAX_API_KEY` |
| Ollama | `ollama` | OpenAI 兼容 | `http://localhost:11434/v1` | 无需密钥 |
| 自定义 · OpenAI 兼容 | `custom-openai-compatible`（Endpoint 必填） | OpenAI 兼容 | 无 | `OPENAI_API_KEY` |
| 自定义 · Anthropic | `custom-anthropic-compatible`、`kimi-coding`（Endpoint 必填） | Anthropic | 无 | `ANTHROPIC_API_KEY` |
| Demo | `demo` | — | — | 无需密钥 |

`generic-openai-compatible` 与「自定义 · OpenAI 兼容」同形，归入该预设。

**主机列表**。主机管理在主机 rail 里：rail 负责选用与管理（选主机、连接、增改删），标题栏主机按钮切换这条 rail（与终端 rail 互斥），不再有独立弹窗。列表（稿 `pg-ssh-hosts`）：内容区（`bg-main`，内边距 12，gap 12）= 列表卡（`bg-card` r10，内边距 14 / 16）+ 右对齐的主按钮「添加主机」（带 `plus` 13 `text-inverse`）。主机行（gap 8，内边距 10 / 0，行间 1px 线）= 名称块 + 弹性 + 行内操作：名称块第一行是名称 `text-md`/500 与「使用中」chip（gap 8，只在 rail 正连着的那台上出现，rail 没连它时不画），第二行是连接说明（纵向 gap 2）；行内操作是编辑（`file-pen` 15）/ 删除（`trash` 15）图标按钮 28（间距 4）。连接说明是 `font-mono` `text-xs` `text-tertiary`：`user@host`，端口不是 22 时带 `:端口`（与 `internal/rails` 的 `SSHHost.Target()` 同形）→ Identity file → 额外参数，用「·」连接、只列已填的项。行点击 = 连接这台主机（连接时机为拟定，`docs/design-gaps.md` DG-23）。删除走确认弹窗（稿 `pg-hosts-remove`，400）：标题「移除主机「<名称>」？」+ 说明（只从 gax 的主机列表移除 <名称>（<user@host>），不改动远端主机上的任何东西；移除后主机 rail 不再能连它，当前会话会断开；之后要用，重新添加主机即可）+ 取消 → 移除主机。

**连接生命周期**。三态都停在主机列表（`hosts` = `list`），只改列表行 chip、工具行主机位与脚注；内容区不换页，SSH 会话不存在时内容区从会话回到列表，连上之后才切回会话内容区（稿 `pg-ssh`）。连接中（稿 `pg-ssh-connecting`）：目标行 chip「连接中」（`accent-soft` + `accent`），该行的编辑 / 删除禁用（`text-tertiary`），其余行照常；主机位是占位「连接中…」；脚注「正在连接 <名称>…」。连接失败（稿 `pg-ssh-connect-failed`）：目标行 chip「连接失败」（`danger-soft` + `diff-red`），行内操作恢复；主机位占位「未连接」；脚注写原因「连接 <名称> 失败：<ssh 报错原文>。」（`text-xs` `diff-red`），点该行即重试，不另设按钮。会话退出（稿 `pg-ssh-exited`）：退出那台 chip「已退出」（`bg-input` + `text-secondary`）；主机位占位「未连接」；脚注「<名称> 会话已结束（exit <码>）。点主机行重新连接。」，退出码非 0 时脚注改 `diff-red`。三态期间都不画终端底。三态的 chip 与文案仍为拟定（`docs/design-gaps.md` DG-23、DG-29）。

空态（稿 `pg-ssh-empty`）：内容区不留终端底，居中放「还没有保存的主机」`text-md`/500 +「保存后在这里选择主机，连接走系统 ssh。」（`text-xs` `text-tertiary`，定宽 240）与主按钮「添加主机」（与说明相隔 12）；工具行主机位是禁用占位「没有已保存的主机」。

添加 / 编辑（稿 `pg-ssh-host-form`）：内容区 = 标题「添加主机」/「编辑主机」`text-md`/600 → 字段卡（`bg-card` r10，内边距 14 / 16，gap 12）→ 取消 → 保存。字段卡内：名称整行 → 用户 | 主机（等分）→ 端口（定宽 96）| Identity file（拉伸）→ 额外参数整行；同一行是一组：名称是标识，用户与主机是连接目标，端口与 Identity file 是连接选项。Identity file 与额外参数带一句说明（「私钥文件路径；留空用 ssh 默认身份。」定宽 212、「原样追加到 ssh 命令尾，如 -J ci-runner。」定宽 344）。主机、端口、Identity file 与额外参数的值用 `font-mono`，名称与用户用界面字体。字段对应 `internal/rails` 的 `SSHHost`（name / user / host / port / identityFile / extraArgs）；Identity file 是私钥文件路径，不是私钥内容。字段与文案仍为拟定（`docs/design-gaps.md` DG-23）。

读存储失败的错误态（设置页稿 `pg-settings-model-error`，主机列表稿 `pg-ssh-hosts-error`）：设置页在内容区顶部、主机列表在 rail 内容区顶部放错误行 = `circle-x` 14 `diff-red` + 原因（`text-xs` `text-primary`；设置页两句各占一行、各定宽 412，主机列表一句、定宽 280）+「重试」次级按钮靠右；设置页头行的「添加服务商」禁用（`bg-input` + `text-tertiary`），主机列表按钮行的「添加主机」留在原位禁用、工具行主机位换成禁用占位「主机列表不可用」，只留修复指引：设置页三行（「修复或移除这个文件后点「重试」：」/ 文件路径 `font-mono` `text-secondary` /「损坏时不会把它当成空列表，也不会覆盖原文件。」），主机列表在错误行下一句（定宽 376）；服务商列表、模型列表、主机列表与表单都不显示。列表不回退为空，原文件不被覆盖。主机注册表与 profiles 都是本地文件、同步读取，读取失败即进入错误态，没有独立的加载态。

| 变体 | 底 | 字 | 几何 | 用途 |
|------|----|----|------|------|
| 主 | `accent`（hover `accent-hover`） | `text-inverse` `text-sm`/500 | 内边距 6 / 14，r8 | 保存、导出、添加主机与添加服务商（带 `plus` 13 `text-inverse`）、添加（添加模型表单、添加服务商弹窗） |
| 次级 | `bg-input` | `text-primary` `text-sm`/400 | 内边距 6 / 14，r8 | 管理（N）、重试、导出 PNG、添加模型（带 `plus` 13 `text-primary`；展开或收起卡内的添加模型表单，展开时改「收起」并去掉 `plus`） |
| 禁用 | `bg-input` | `text-tertiary` `text-sm`/400 | 内边距 6 / 14，r8 | 读取失败时的添加服务商、添加主机 |
| 幽灵 | 透明 | `text-secondary` | — | 弹窗的关闭文字按钮 |
| 图标 | 透明 → hover `bg-hover` | 图标 16 `text-secondary` | 28×28，r8 | 标题栏、rail 头行 |
| 危险 | `diff-red` | `text-inverse` | 内边距 6 / 14，r8 | 仅确认弹窗的执行按钮 |

- 底部按钮顺序固定：主操作在最右（取消 → 保存 / 导出 / 移除工作区 / 移除服务商 / 添加）；只有一个操作时右对齐单独放（主机 rail 主机列表的添加主机）。
- 表单字段：标签 `text-xs` `text-tertiary` 在上（gap 4）；输入框 `bg-input` r6，内边距 6 / 10，高 30，`text-md`（占位 `text-tertiary`）；下拉宽 180（模型下拉、添加服务商弹窗的服务商与接口类型下拉整行）；整行输入框随容器拉伸，双列表单每列等分（gap 16）；带说明的字段在输入框下一行放说明（`text-xs` `text-tertiary`）；值是主机名、端口、路径或命令时用 `font-mono`。
- 凭据类字段一律遮蔽并标注「已保存」，留空表示保留已保存值；gax 的 API key 只从环境变量读取，不落界面也不进表单：模型设置只显示密钥来源的环境变量名与是否已设置，「添加服务商」弹窗填的也只是变量名（上文「模型分类」），Identity file 只填私钥文件路径。
- 危险操作（删除模型、删除服务商、删除主机、移除工作区、关闭运行中的会话）：文案含对象、执行通道与不可恢复后果；状态机为等待确认 → 确认中（按钮 loading、弹层保持、禁止重复提交）→ 失败反馈（保留弹层与输入）；取消不发任何请求。

### 5.5 组件基线与状态模型

组件基线与色板不单设稿页，只存在于本节；改稿不得引用「基线页」。

图标词表：稿内 `icon.name` 一律取 Lucide 的现行图标名（2026-12-24 对 `lucide-icons/lucide` main 的 `icons/` 目录核对：稿内 39 个名字全部存在，无已弃用别名）；新增图标先在该目录确认现行名，不用 npm 包里仍保留的旧别名（如 `trash-2`、`file-json`、`triangle-alert`）。

| 组件 | 几何（token） | 变体 / 状态 |
|------|---------------|-------------|
| 图标按钮 | 28×28，r8，图标 16（列表行的行内操作 15：服务商行、主机行、模型行） | 默认 `text-secondary` · hover `bg-hover` · 激活 `bg-active` + `accent` 图标 · 禁用 `text-tertiary`；没有文字标签的（行内操作、删除）带同名提示，稿内不画 |
| 行（会话 / 导航 / 工作区 / 预设） | r8，内边距 7 / 10（会话行左 12；预设行 5 / 10），高约 30（预设行约 29） | 默认 · hover `bg-hover` · 选中 `bg-card`（预设下拉内为 `bg-input`） · 禁用 |
| 服务商行 | 列表卡内，行间 1px 线：行头（高 28）+ 说明行，纵向内边距 10 / 10，说明行与展开部分左缩进 21 | 收起（`chevron-down`，名称 `text-secondary`）· hover 行底 `bg-input` · 展开（`chevron-up`，名称 `text-primary`/500）|
| 状态 chip | pill，内边距 2 / 8，`text-2xs`/600 | 运行中 `accent-soft` + `accent` · 完成 `success-soft` + `diff-green` · 失败 `danger-soft` + `diff-red` · 已中断 `bg-input` + `text-secondary` · 使用中 `accent-soft` + `accent` · 连接中 `accent-soft` + `accent` · 连接失败 `danger-soft` + `diff-red` · 已退出 `bg-input` + `text-secondary`（主机 rail 主机列表行：使用中 = rail 正连着的那台，连接中 / 连接失败 = 正在连或刚失败的那台，已退出 = 会话刚结束的那台） · 密钥状态：已设置 `success-soft` + `diff-green`、未设置 `bg-input` + `text-secondary`、无需密钥 `bg-input` + `text-tertiary`、缺密钥 `warn-soft` + `warn` |
| 密钥行 | 上内边距 10：「API 密钥」`text-xs`/600 `text-tertiary`（宽 56）+ 变量名 `font-mono` `text-xs` `text-secondary` + 弹性 +「从环境变量读取」`text-xs` `text-tertiary`；未设置时下方一行 `triangle-exclamation-point` 13 `warn` + 提示（定宽 290 换行） | 展开的服务商行之下；无需密钥时整行不显示 |
| 说明 chip | pill，内边距 2 / 8，`bg-input`，`text-2xs` `text-tertiary` | 单态 |
| 状态点 | 7（标签页、排队指示）· 8（提示行） | 常亮 · 呼吸（运行中）· 空心环 1.5px（已中断 = `text-secondary`，已停止 = `text-tertiary`）；空心环在稿内写成「圆底 frame + 内层表面色 ellipse」 |
| 单选环 | 14，线宽 1.5 | 选中实心 `accent` · 未选中空心 `text-tertiary`（模型列表；模型表列头「默认」标明用途） · 禁用 = 与未选中同形，原因由行尾 chip 说明 |
| 键帽 | `bg-input` r6，内边距 2 / 6，`font-mono` `text-xs` `text-secondary` | 快捷键页 |
| 气泡 | r12，内边距 10 / 12，`accent-soft` | 用户消息 |
| 工具卡 | `bg-card` r8 | 折叠 / 展开；运行中 / 完成 / 失败 |
| 命令块 / 输出块 | `bg-input` r8，内边距 8 / 10，`font-mono` `text-xs` | 超 16 行块内滚动 |
| 发送 / 停止按钮 | 30 圆 | 发送 `accent` + `arrow-up`（无输入时弱化为 `accent-soft` 底 + `accent` 图标）· 停止 `accent` + `square` |
| 上下文条 | 2px 轨道 `bg-input` r1 + 填充 r1 | `accent` / `warn` / `diff-red` |
| 分段控件 | 轨道 `bg-input` r8，内边距 2，gap 2；选中段 `bg-card` r6，内边距 4 / 10；段文字 `font-mono` `text-xs`，选中段 500 `text-primary`、未选中段 `text-secondary`；所在行留白时等宽拉伸（导出缩放） | 大结果外置 2 段 · 导出缩放 3 段 · 画布缩放 4 段 |
| 开关 | 36×20，r10，内边距 2；旋钮 16 | 开 = `accent` 轨 + `text-inverse` 旋钮在右 · 关 = `bg-input` 轨 + `text-secondary` 旋钮在左（轨道与卡面只有 1.17:1，状态靠旋钮位置分辨） · 禁用 |
| 下拉 / 值框 | `bg-input` r6，内边距 6 / 10，宽 180（模型下拉、添加服务商弹窗的服务商与接口类型下拉整行），`text-md` + `chevron-down` 13 `text-tertiary`（展开后 `chevron-up`） | 默认 · 展开 · 禁用；模型下拉展开后为目录表（模型 / 上下文 / 输出上限），预设下拉展开后为分组列表（§5.4） |
| 搜索框 | `bg-card` r8，内边距 6 / 10，gap 8，图标 14 | 空（占位 `text-tertiary`）· 有词 |
| 会话标签页 | `bg-card` r8，内边距 6 / 10，gap 8 | 运行中 / 失败（状态点 7）/ 已中断（空心环 7）/ 载入中（不画状态点） |
| 分隔线 | 1px `border-subtle` | — |
| 命令面板行 | 高 34（内边距 8 / 12），r8 | 默认 · 选中 `bg-input` |
| 错误卡 | `bg-card` r8，内边距 8 / 12 | 头行（`circle-x` 13 `diff-red` + 标题 + 弹性 + 次级按钮）+ 原因行 |
| 空会话列表 | 标题 `text-xs`/500 `text-secondary` + 一句因果 `text-xs` `text-tertiary`（定宽 220），gap 2 | 单态 |
| 快速开始 chip | `bg-input` r8，内边距 5 / 10，`text-xs` `text-secondary` | 单态；点一下填入输入行，不直接发送 |
| 目录表列头 | `text-2xs` `text-tertiary`；「默认」列宽 22，数值列宽 40 / 44、右对齐，数值 `font-mono` `text-xs`（上下文 `text-secondary`、输出上限 `text-tertiary`） | 模型列表；模型下拉展开后同形 |
| 空服务商列表 / 空模型列表 / 空主机列表 | 标题 `text-md`/500 + 一句因果 `text-xs` `text-tertiary`（定宽换行：服务商 440、模型 300、主机 rail 内容区 240），gap 4；弹窗与设置页的空态放在承载列表的卡内，主机 rail 的空态直接放在 rail 内容区（无卡、无终端底） | 入口在头行的主按钮、按钮行或紧随其后的表单（模型列表为空时添加模型表单默认展开）；主机 rail 空态是内容区居中的主按钮「添加主机」，与说明相隔 12 |
| 弹窗标题行 | 标题 `text-lg`/600 + 弹性 + 关闭 28×28 r8（`x` 16 `text-secondary`） | 添加服务商弹窗 |

### 5.6 设计符号

稿内目前无 symbol：标题栏、侧栏、输入窗口、状态条在各 session 页逐实例复制，设置弹窗壳在各分类页各一份。gax 画布不展开 symbol（`internal/canvas/layout.go` 只读 `children`），抽 symbol 前先补画布的 symbol 展开，否则画布 rail 与 `-export-pages` 渲染为空（`docs/design-gaps.md` DG-09）。符号到源码的落点索引属实现文档（未建立），本文件只列符号。

## 6. 文案与语气

### 6.1 禁令

稿与规范不出现 API key、内部凭据或不可公开的环境值；凭据类字段按 §5.4 遮蔽。其余见设计规则 §6.1。

### 6.2 写法

空态、危险操作、命令与路径、成功与失败反馈的写法见设计规则 §6.2；gax 的落地句式见 §6.4。

### 6.3 可公开标识白名单

当前登记 4 项。新增任何真实地址、账号、编号前先登记本表，未登记一律按 §6.1 处理。

| 标识 | 出现位置 | 性质 |
|------|----------|------|
| `https://api.anthropic.com/v1/messages` | §5.4「模型分类」的默认 Endpoint；稿 `pg-settings-model` 等页的服务商说明行 | Anthropic 公开 API 地址 |
| `https://api.openai.com/v1` | 同上 | OpenAI 公开 API 地址 |
| `https://api.deepseek.com` | 同上（稿 `pg-settings-model-nokey`） | DeepSeek 公开 API 地址 |
| `http://localhost:11434/v1` | 同上 | Ollama 本地默认地址（非公网） |

### 6.4 产品面语气

状态优先、短句、主动语态；对用户说「你」的地方一律省略主语。技术名词保留原文（bash、login shell、profile、rail、PNG、SHA-256）。句式：进行时「正在…」；完成「已<动作> <对象>」；失败「<对象>失败：<原因>」。按钮写结果而不是动作类别。

| 位置 | 文案 |
|------|------|
| 新会话问候 | 在 gax 中开始新任务 |
| 新会话说明 | gax 在当前工作区读代码、改文件、跑命令，每一步都在对话里可见。 |
| 输入占位 | 向 gax 描述任务，⌘回车 发送；运行中输入会排队为后续消息。 |
| 运行提示 | 正在生成… |
| 终端 rail chip | login shell |
| 状态条 | ⌘K 命令面板 |
| 设置分组 | 界面 / 执行 / 工作区 |
| 空会话列表 | 还没有会话 / 发送第一条任务后会出现在这里。 |
| 快速开始 | 试试这样问 / 说明当前仓库的模块结构 / 修复当前失败的测试 / 检查没有测试覆盖的改动 |
| 载入 | 正在载入会话… |
| 错误卡 | 运行失败 / 重试 |
| 停止提示 | 已停止 |
| 状态 chip | 运行中 / 完成 / 失败 / 已中断 |
| 密钥状态 chip | 已设置 / 未设置 / 无需密钥 / 缺密钥 |
| 模型密钥提示 | 设置这个环境变量后重启 gax，模型才可用。 |
| 添加模型的输入提示 | 选择或输入模型 ID / 填入供应商文档里的模型 ID |
| 空模型列表 | 还没有添加 <服务商> 模型 / 在下面填入模型 ID 并点「添加」，它会出现在这里。 |
| 添加模型表单 | 模型；占位「选择模型」「模型 ID」；取消 / 添加 |
| 服务商行 | 添加服务商；模型数「N 个模型」；接口类型 Anthropic / OpenAI Responses / OpenAI 兼容；行内操作的提示「测试连接」「编辑」「删除」 |
| 测试连接 | 正在测试… / 连接正常 / 连接失败：<原因>；密钥未设置时显示「未设置密钥」 |
| 空服务商列表 | 还没有添加服务商 / 点「添加服务商」选一个内建服务商，或填自定义地址；添加后在这里管理它的模型。 |
| 添加服务商弹窗 | 添加服务商 / 编辑服务商；说明「密钥不在这里填写，只填读取它的环境变量名。」；字段：服务商（提示「内建服务商会预填下面的字段」）/ 名称（占位「我的服务商」）/ 接口类型（OpenAI 兼容 / Anthropic）/ Endpoint（占位「填服务商文档里的 API 地址」）/ 密钥环境变量（说明「密钥从这个环境变量读取，不保存到 gax。」）；取消 / 添加 / 保存 |
| 移除服务商确认 | 标题「移除服务商「<名称>」？」；说明「只从 gax 移除 <名称> 和它的 N 个模型，不影响服务商那边的账号。移除后这些模型不再出现在模型列表里；默认模型在它名下时要重新选一个。之后要用，重新添加服务商即可。」；取消 / 移除服务商 |
| 主机列表 | 主机行 chip「使用中」；行内操作的提示「编辑」「删除」；按钮「添加主机」；脚注「连接走系统 ssh」 |
| 添加 / 编辑主机 | 添加主机 / 编辑主机；字段：名称 / 用户 / 主机 / 端口 / Identity file（说明「私钥文件路径；留空用 ssh 默认身份。」）/ 额外参数（说明「原样追加到 ssh 命令尾，如 -J ci-runner。」）；取消 / 保存 |
| 空主机列表 | 还没有保存的主机 / 保存后在这里选择主机，连接走系统 ssh。 / 添加主机；主机位的占位「没有已保存的主机」 |
| 主机列表读取失败 | 「ssh-hosts.json 无法解析，已拒绝读取：<原因>。列表不会回退为空，SSH 在修复前不可用。」/「修复或移除 ~/.gax/ssh-hosts.json 后点「重试」。注册表损坏时不会把它当成空列表，也不会覆盖原文件。」/ 重试 / 主机位的占位「主机列表不可用」 |
| 移除主机确认 | 标题「移除主机「<名称>」？」；说明「只从 gax 的主机列表移除 <名称>（<user@host>），不改动远端主机上的任何东西。移除后主机 rail 不再能连它，当前会话会断开。之后要用，重新添加主机即可。」；取消 / 移除主机 |
| 连接生命周期 | 连接中：行 chip「连接中」、主机位「连接中…」、脚注「正在连接 <名称>…」；连接失败：行 chip「连接失败」、主机位「未连接」、脚注「连接 <名称> 失败：<ssh 报错原文>。」；会话退出：行 chip「已退出」、主机位「未连接」、脚注「<名称> 会话已结束（exit <码>）。点主机行重新连接。」 |
| 命令面板 | 占位「输入命令名…」；无匹配「没有匹配的命令」；键盘提示「↑ ↓ 移动」「Enter 执行」「Esc 关闭」 |
| 导出 PNG 弹窗 | 导出 PNG / 取消 / 导出 |
| 移除工作区确认 | 标题「移除工作区「<名称>」？」；说明「只从列表移除 <路径>，不删除工作区里的任何文件。移除后 gax 不再打开这个目录，它的 N 个会话也不再出现在列表里；需要时重新添加工作区。」；取消 / 移除工作区 |
| 设置读取失败 | 「<文件> 无法解析，已拒绝读取：<原因>。列表不会回退为空，<功能>在修复前不可用。」（模型页：<功能> = 添加服务商）/ 重试 |
| 设置分组 | 模型：API 密钥 / 模型 / 添加模型 / 添加服务商；关于：运行环境 / 致谢 |
| 工作区管理行 | 已添加的工作区 / 管理（N） |

## 7. 无障碍与响应式

### 7.1 共同底线

状态不只靠颜色、焦点环不被裁切、交互元素可 Tab 到达、Esc 关闭弹层、无页面级横向溢出——见设计规则 §7.1。

### 7.2 产品面规格

| 项 | 要求 |
|----|------|
| 设计视口 | 1180×780 |
| 最小支持宽度 | 800×600；低于时窗口不再缩小（不支持更窄，不横向滚动） |
| 断点 | ≥ 1180：侧栏 264、消息列与输入窗口 840、rail 400。960–1179：消息列与输入窗口随主卡片伸缩，rail 360。开启 rail 且窗口宽 < 1130（主卡片将不足 444）：侧栏自动折叠。800–959：侧栏默认折叠 |
| rail 宽度 | 默认 400，最小 300，最大 420，不超过内容区 40% |
| 最小可点区域 | 图标按钮 28×28；发送按钮 30×30；开关 36×20；行高 ≥ 28；chip 不可点；工具行控件（主机位、页选择、地址栏、导航图标）高 28；裸图标动作（会话标签页 `x` 12、工作区行 `message-square-plus` / `trash` 13）稿内只画图标本体，命中区 28×28 透明 |
| 焦点环 | 2px `text-secondary`，外偏移 2，跟随控件圆角；仅键盘焦点呈现 |
| 溢出策略 | 页面级禁止；消息列、会话列表、设置内容区、终端、命令块各自内滚动；单行路径与命令省略号 |
| 移动端 | 不适用（桌面单窗口） |
| 快捷键 | ⌘⇧N 新会话 · ⌘K 命令面板 · ⌘T 终端 rail 开关 · ⌘回车 发送 · Esc 关闭最上层弹层 · ↑ ↓ Enter 在面板内导航执行；非 macOS 平台 ⌘ 换 Ctrl；暂不可自定义 |
| 最小字号 | 正文与控件 13（`text-md`）；说明与元信息 11（`text-xs`）；10（`text-2xs`）仅限 chip 与等宽百分比 |
| 对比度 | 文字与其底 ≥ 4.5:1（WCAG AA；10–13px 均按普通文本计），图标与控件边界 ≥ 3:1；soft 底按实际所在表面合成后计算（卡面上叠 `bg-card`，侧栏行与侧栏 chip 叠 `bg-sidebar`）。2026-12-24 复测：现有 token 组合全部达标（最低为亮色 `warn` 文字在 `warn-soft` 叠 `bg-card` 上 4.64:1），记录见 `docs/design-gaps.md` §2 |

## 8. 变更治理与视觉验收

### 8.1 改稿流程与新增页面

改稿 → 回写本文件 → 实现对齐 → 视觉验收 → 行为有变则同步行为契约与实现文档。

新增页面：落在既有分组（`session` / `rail` / `hosts` / `overlay` / `breakpoint` / `settings` / `settings-model`，见 §5.1）；复用 §4 token 与 §5.5 组件几何；补齐空 / 加载 / 错误三态；在 §5.1 登记。实现侧：语义色、状态色、间距档、圆角与正文字号必须取 §4 token，组件库主题由 token 表映射得出，不在组件上写死颜色；改弹层、表单、状态 chip 时回到 §5.4、§5.5 对照。

### 8.2 视觉验收口径

- 对照对象是本文件与稿件，不是实现现状。
- 视口清单：1180×780（设计视口）、1180×780 + rail 展开、960×600、800×600。页面清单：§5.1 全部页面；明暗两主题各验一遍。
- gax 是 Viva 原生窗口，不是浏览器：验收在真实窗口截图上执行，稿侧用 `-export-pages` 导出同视口 PNG 并排比对。
- 无窗口环境时标「未完成并说明阻塞」，不得以源码检查冒充截图验收。证据按 `TEST.md` §8.1 四态记录。
- 视觉验收不替代行为契约的测试。

### 8.3 设计缺口台账

稿件、实现与本文件的差异集中记录在 `docs/design-gaps.md`（状态 `open` / `decided` / `fixed` / `wontfix`，条目结构见设计规则 §8.3）。修复一条、更新一条；裁决为长期规则的内容回写本文件，台账只留指向。

## 9. 评审清单

- [ ] 任务按 §0.1 读取了最小章节集合，未预读无关章节。
- [ ] 改稿已回写本文件；新增规则在稿中有落点，否则已进缺口台账。
- [ ] 新增 / 变更 token 遵循「稿 → 本文件 → 实现」顺序；§4 标题的数量已带日期对账。
- [ ] 新增页面落在既有分组，补齐空 / 加载 / 错误三态，并登记 §5.1。
- [ ] 弹层宽度落在 400 / 480 / 620 / 760 四档内。
- [ ] 领域判定只引用行为契约，未复制判定正文。
- [ ] 每个状态在 §3.3 与 §5.5 中有表达，且不只用颜色传达。
- [ ] 焦点环、键盘路径、最小可点区域与最小支持宽度未被改动，或已同步 §7.2。
- [ ] 文案无真实凭据；新增公开标识已登记 §6.3。
- [ ] 规范与稿件、实现的差异已记入缺口台账并带状态与证据。
- [ ] 视觉验收已在真实窗口按视口清单执行，或已标记未完成并说明阻塞。
