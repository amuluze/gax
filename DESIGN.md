# gax 设计规范

> **定位**：gax 桌面窗口的设计意图、token、布局、组件、状态、文案与验收口径。稿件为 `.pen/gax.ax`（设计即代码，ax 1.6），承载「长什么样」；本文件承载「为什么这样」「哪些不可变」。
>
> **裁决顺序**：行为契约（若项目中另有）→ 本文件 → `.pen/gax.ax` → 实现代码。
>
> **事实时态**：本文件写应然，不标「已实现」。稿件、实现与本文件的差异集中登记在项目缺口台账，不反向改写本规范。
>
> **当前基线**：`.pen/gax.ax`（ax 1.6，21 页，30 个图标名）；最后核对：2026-12-28。

## 0. 阅读导航

### 0.1 任务 → 最小阅读集合

| 任务 | 必读 | 按需补读 |
|------|------|----------|
| 定基调；新增颜色 / 字号 / 间距 / 圆角 | §3.1、§4 | §2 |
| 改主窗口骨架（标题栏 / 侧栏 / 主卡片 / 状态条） | §5.2 | §7.2 |
| 改消息列、输入窗口、工具卡、会话状态 | §5.3 | §3.3、§5.5 |
| 改终端 rail | §5.2、§5.3「终端 rail」 | §4.3、§5.5 |
| 改设置弹窗与模型管理 | §5.4 | §5.5、§6.4 |
| 新增页面、改稿 | §5.1、§8.1 | §5.5 |
| 写或改界面文案 | §6 | §5.4 |
| 键盘、焦点、窄窗口、对比度 | §7 | §5.2、§5.5 |
| 视觉验收 | §8.2 | §8.1 |

### 0.2 阅读规则

1. 已知组件时先查 §5.5 的组件行与 §5.3 的所属工作区，再读页面；只有共享 token 受影响时才读 §4。
2. 稿件不整读：按 §5.1 的页 id 定位子树。
3. 实现是否落地以代码与测试为准，本文件不回答。
4. 新增或移动章节时同步本表与 §0.1。

## 1. 文档定位与分层

### 1.1 载体与权威范围

| 载体 | 权威范围 | 不负责 |
|------|----------|--------|
| `.pen/gax.ax` | 版式、间距、色值字面量、文案原文、组件几何、页面状态字段 | 意图解释、状态机、失败语义 |
| 本文件 | 设计意图、token 登记与治理、布局 / 组件 / 状态规格、文案、无障碍、验收口径 | 领域判定、实现状态 |
| 行为契约（若另有） | 审批租约、stopReason、压缩双预算、fail-closed 的判定 | 呈现 |
| 实现代码与测试 | 是否已实现 | 规范来源 |
| 项目缺口台账 | 稿件、实现与本文件的差异及处置 | 规范正文 |

### 1.2 冲突裁决

1. 行为或约束冲突：以行为契约为准，本文件只改呈现。
2. 设计应然冲突：按文首裁决顺序定位「谁需要改」再改；稿件不得静默放宽本文件，实现不得反推设计意图。
3. 当前实现是否落地：以代码与测试为准，差异进缺口台账，不改写本文件。
4. 仅叙述不同：保留唯一所有者，其余改为引用。

### 1.3 拆分状态

单产品面，未拆分。当前 `DESIGN.md` 同时承载设计意图与单产品面的页面 / 组件规格；出现第二个产品面或本文件超出按章懒加载上限时，再拆分产品面专属章节，本文件只留意图基线、token 与验收。

### 1.4 维护约定

- 改稿后回写本文件对应章节；本文件新增规则须在稿中有落点，否则进缺口台账。
- 语义色、字号、基础间距与圆角只取 §4 的 token；组件单次几何量登记在 §5.2–§5.5，不得复制成全局档位。
- 领域判定（限额、注册表、预算阈值）只引用行为契约，本文件只写这些状态如何呈现、哪些操作被禁用、失败时保留什么输入。
- 审批与沙箱不在界面呈现：稿与本文件不含审批卡、待审批态、沙箱说明与审批设置。

### 1.5 规则适用面

全部章节适用于 gax 桌面窗口。§3.3、§6、§7、§8 是通用规则在 gax 的落地取值；§4–§5 只属于本产品面。

## 2. 产品面与设计意图

### 2.1 受众与核心任务

| 产品面 | 用户 | 设计目标 | 视觉语言 |
|--------|------|----------|----------|
| gax 桌面窗口 | 在本机仓库里用自然语言驱动 Agent 做工程任务的开发者；单人、键盘优先 | 几秒内判断：Agent 在做什么、是否已停下、失败在哪一步；然后直接输入下一条 | 暖灰纸感表面阶梯 + 唯一青色强调；靠表面层级与 1px 线分区 |

gax 是单窗口桌面 Agent：左侧工作区与会话列表、中央对话与输入窗口、底部通栏状态条；会话右侧可展开终端 rail，设置以居中的模态弹窗承载常规 / 模型 / 终端 / 快捷键 / 会话归档 / 关于。用户的主任务只有一个——把任务交给 Agent，并随时看清它做到哪一步。因此运行中、已停止、失败三种状态必须在不动鼠标的情况下可辨。

当前设计稿共 21 页：会话窗口 6 页、终端 rail 1 页、设置弹窗与各分类 14 页。主机 / 浏览器 / 画布 rail、命令面板、导出弹窗与断点稿页当前没有稿页，不在本版页面地图内；恢复或新增界面须先补稿并在 §5.1 登记。

### 2.2 设计意图基线

| 基线区 | 回答 | 章节 |
|--------|------|------|
| 受众与核心任务 | 给谁用、最重要的事 | §2.1 |
| 视觉语言 | 色彩（明暗成对）、字体、字号档、圆角、间距 | §3.1、§4 |
| 语气与文案规则 | 怎么说话、空态与危险操作怎么写 | §6 |
| 禁用的默认套路 | 哪些套路在 gax 不成立 | §3.2 |
| 唯一视觉主角 | 页面上唯一允许被强调的东西 | §3.1 |

### 2.3 参考来源与取舍

| 参考做法 | gax 取用 / 不取用 |
|----------|-------------------|
| 窗口壳 + 内缩圆角工作区，面板间 1px 线，无阴影 | 采用：`bg-sidebar` 壳 + `bg-main` 主卡片，1px `border-subtle`；不用阴影与描边卡片 |
| 状态灯：空闲空心环 / 忙碌呼吸 / 故障实心，核心 7px | 采用为会话状态点：运行中 `accent` 呼吸、失败 `diff-red`、已中断空心环 |
| 终端侧栏：输入底与浅深对应的终端色板、等宽字体、行高 1.6 | 采用为 `term-*` 色板与终端 rail 内容区；亮色浅底深字、暗色深底浅字 |
| 设置：左分类导航 + 右分组卡 + 行内控件 | 采用同构：设置导航 200、卡片 r10、行内标签 / 说明 / 控件；行高随说明自适应 |
| 服务商 → 模型两级管理，服务商行带操作与启用开关 | 采用：已添加服务商平铺列表，内建预设移进「添加服务商」弹窗；不采用服务商品牌图标 |
| 空态用图标砖 + 标题 + 动作 | 不采用图标砖：新会话以问候 + 输入窗口 + 快速开始行作空态；会话列表用标题 + 一句因果 |
| accent 为墨色、开关用 success 绿、字号与圆角可调 | 不采用：青色是唯一品牌色，开关用 `accent`，字号与圆角暂不可调 |
| 卡片套件、装饰插画、渐变、重投影 | 不采用：卡片只作真实容器（工具卡、错误卡、设置卡、服务商列表卡），其余靠表面与留白 |

## 3. 视觉基调与通用状态

### 3.1 视觉基调

四个词：**纸感**（暖灰四级表面阶梯：壳 → 主卡片 → 卡片 → 输入底）、**克制**（全窗口只有一种彩色强调）、**致密**（13px 基准、1px 线、行高 28–30、无阴影）、**工程感**（数据一律等宽，终端区用独立的 `term-*` 色板）。分区只靠两件事：表面取值与 1px `border-subtle`；全稿不画描边、不投影。

**唯一视觉主角**是输入窗口右下的圆形按钮：有输入时是发送，运行中是停止（无输入时弱化为 `accent-soft` 底），是会话主窗口里唯一的常驻实心 `accent` 控件；其余保持安静。次一级的 `accent` 只用于当前状态、当前导航项与主按钮（添加服务商 / 添加模型等）。

### 3.2 禁令与本项目禁用的默认套路

共同禁令：不引入第二品牌色族、不用渐变 / 重投影 / 装饰插画、不用状态色做大面积背景、不写无 token 的字面色值、不新开字号 / 间距 / 圆角档。gax 另外禁用：

| 禁用套路 | 反例（gax 的做法） |
|----------|--------------------|
| 奶油底 + 衬线大标题 + 陶土强调 | 底色是暖灰，但字体是无衬线、强调色是青；最大字号 20px 只给品牌字与问候标题 |
| 卡片套件：每条消息、每个分区都套边框卡片 + 阴影 | 卡片只有三类：工具卡 / 错误卡 / 设置与服务商卡；助手正文与设置分区靠 1px 线与留白 |
| 状态色铺底 | soft 色只上 chip、用户气泡；一张卡里状态色面积不超过一个 chip |
| 等宽小字当装饰 | `font-mono` 只用于真实数据：路径、命令、分支、版本、模型 ID、终端、百分比、日期与数量 |
| 全大写 eyebrow、中点串标签、按钮尾箭头 | 分组标签是 11px/600 的正常大小写（「工作区」「应用」「官方 API」）；中点「·」只连接并列的数据字段，不超过三段；按钮不加箭头 |
| 按工具类型着色的图标集 | 工具图标一律 `accent`，状态靠 chip 表达 |
| 入场 fade-up、hover 位移或缩放 | 动效只有状态过渡：运行中呼吸点、流式光标；尊重 reduced motion |

### 3.3 通用状态表达

| 状态 | gax 的表达 |
|------|-----------|
| 默认 | 内容直接呈现；选中会话行以 `bg-card` 底标识，不只靠字重 |
| Hover | 只换表面、不改尺寸与位置：壳面（侧栏行、标题栏图标按钮）用 `bg-hover`，卡面用 `bg-input`；不出现仅 hover 可见的操作按钮；上下文统计在悬停上下文行时以浮层显示（§5.3），静态稿只画触发区、不表达浮层；稿内暂无 `bg-hover` 实例 |
| Focus | 仅键盘焦点呈现：2px `text-secondary` 环、外偏移 2、跟随控件圆角（§7.2） |
| Disabled | `text-tertiary` 文字 + `bg-input` 底；不可用原因由上下文可知：读取失败时「添加服务商」按钮禁用（`pg-settings-model-error`）；无模型的供应商「测试连接」图标禁用（`pg-settings-model-nomodels`）；缺密钥的服务商模型不能设为默认，服务商说明行的 chip「缺密钥」说明原因（`pg-settings-model-nokey`） |
| 运行中 | `accent` 状态点（呼吸，reduced motion 下常亮）+ chip「运行中」；侧栏行与标题栏标签页同步（`pg-run`、`pg-rail`） |
| Loading | 保留最终布局：流式生成占位为一行「正在生成…」，高度同一行正文；载入历史时消息列保留滚动容器高度并显示「正在载入会话…」（§5.3，`pg-loading`） |
| Empty | 标题 + 一句因果 + 入口；不画骨架（§5.3）。`pg-first-run`（侧栏空会话列表）、`pg-settings-model-empty`（头行的主按钮）、`pg-settings-model-nomodels`（空模型列表 + 紧随其后的添加模型表单） |
| Stale / 过期 | 会话被中断：标签页状态点变空心环、侧栏行 chip「已中断」；用户主动停止时消息列末行为「已停止」。中断后不再显示为运行中（判定引用 stopReason=aborted；`pg-stopped`） |
| Error | 单个工具用失败 chip（`danger-soft` + `diff-red`），整轮运行用错误卡并在状态条同步摘要，都带可定位的原因文字；输入与滚动位保留；存储读取失败进设置内容区顶部，不弹窗打断（`pg-failed`、`pg-settings-model-error`） |
| Success | 「完成」chip（`success-soft` + `diff-green`），与失败 chip 同形、只差色与文字 |

状态不只用颜色表达：每个状态点都配 chip、提示行文字或可访问名称。

## 4. Token 体系（52 项，2026-12-28 与 `.pen/gax.ax` 顶层 `tokens` 对账）

### 4.1 命名与来源

- 全部 token 定义在稿顶层 `tokens`，本文件只登记名称、明暗取值与用途；稿内以 `$名称` 引用，本文件以行内代码引用。
- 命名按族：表面 `bg-*`、文字 `text-*`、强调 `accent*`、状态 `warn*` / `success-soft` / `danger-soft` / `diff-*`、字体 `font-*`、字号 `text-<档>`、间距 `space-<px>`。
- 颜色全部为明暗成对（`traffic-*` 与 `scrim` 两主题同值）；不接受只定义一个主题的颜色。

### 4.2 语义使用规则

1. `accent` 只做「可点」和「当前」：主按钮、发送 / 停止按钮、开关开启轨、激活 rail 图标、运行中状态、工具图标、品牌色标；不作大面积背景。弱化态只把实心底降为 `accent-soft`，图标仍用 `accent`（空闲且无输入时的发送按钮）。
2. 状态色成组：实色（点、图标、文字）+ `soft`（chip 底）。成功 / 失败的实色由 `diff-green` / `diff-red` 兼任；警告由 `warn` / `warn-soft`。
3. 数字、路径、命令、分支、版本、模型 ID、上下文用量、终端一律 `font-mono`。
4. 字号承载层级不承载情绪；档位 → 用途见 §4.4。
5. 字重只用 400 / 500 / 600；700 仅品牌字。
6. `font-mono` 不用于正文文案；`font-mono` 在模型 ID、Endpoint、变量名、路径、日期和尺寸等真实数据之外不出现。
7. 字体 token 表达优先级：首选未安装时回退系统字体，不要求内置。
8. 文字与其底的对比度按 §7.2 底线执行；新组合入稿前先测并记录。

### 4.3 色彩 token（27 项）

| token | light | dark | 用途 |
|-------|-------|------|------|
| `bg-sidebar` | `#F0EFEA` | `#1C1B19` | 窗口壳：页面底、标题栏、侧栏、设置导航列、工作区行内的分支 pill |
| `bg-main` | `#F8F7F3` | `#161514` | 主卡片、rail 卡片、设置与确认弹窗底 |
| `bg-card` | `#FFFFFF` | `#232220` | 表面：输入窗口、工具卡、错误卡、会话标签页、工作区行、选中会话行、新会话占位行、设置分组卡、服务商列表卡、字段卡 |
| `bg-input` | `#EEEDE8` | `#2F2E2B` | 输入与次级控件底：命令块、输出块、次级按钮、开关关闭轨、设置下拉与值框、上下文条轨道、上下文悬停浮层、rail 说明 chip、禁用态按钮、空提示条；卡面上的 hover 底 |
| `bg-hover` | `#E6E5E0` | `#2D2C2A` | 壳面 hover：侧栏行、标题栏图标按钮（静态稿不表达瞬时态，稿内暂无实例） |
| `bg-active` | `#CFCECA` | `#3E3D3B` | 壳面当前态：标题栏激活的终端 rail 按钮（`pg-rail`） |
| `scrim` | `#0A0A0999` | `#0A0A0999` | 弹层遮罩 |
| `border-subtle` | `#D8D5CD` | `#3A3934` | 1px 分隔线（唯一的线 token；不用于描边卡片） |
| `text-primary` | `#24231F` | `#F2F1EC` | 标题、正文、选中行文字、命令块文字、输入值 |
| `text-secondary` | `#59574F` | `#A6A498` | 次级文字、图标按钮默认色、输入占位、焦点环、上下文浮层数据行、模型上下文数值 |
| `text-tertiary` | `#69665E` | `#9B998F` | 三级文字：快捷键提示、状态条、脚注、元信息、分组标签、未激活 rail 图标、上下文浮层用量行、禁用文字 |
| `accent` | `#0B6862` | `#14B8A6` | 唯一品牌色：主按钮、发送 / 停止按钮、开关开启轨、运行中状态、工具图标、品牌色标、默认 chip |
| `accent-soft` | `#0B686224` | `#14B8A624` | 用户气泡底、运行中 chip 底、默认 chip 底、空闲且无输入时的发送按钮底（弱化） |
| `text-inverse` | `#F8F7F3` | `#0E0E0D` | `accent` 实心底上的文字与图标、开关开启旋钮 |
| `success-soft` | `#3FB27F26` | `#3FB27F24` | 完成 chip、已设置 chip 底 |
| `danger-soft` | `#C4342B26` | `#F4716B24` | 失败 chip 底 |
| `warn` | `#B45309` | `#FEBC2E` | 排队指示点；上下文条达软预算时的填充；缺密钥 chip 文字与警告图标 |
| `warn-soft` | `#FEBC2E26` | `#FEBC2E24` | 缺密钥 chip 底（`pg-settings-model-nokey`） |
| `diff-green` | `#257048` | `#3FB27F` | 成功与新增：完成 / 已设置 chip 文字、diff 增行、终端提示符与成功输出、测试成功图标 |
| `diff-red` | `#B32B22` | `#F57F79` | 失败与删除：失败 chip 文字、diff 删行、错误图标与错误摘要、危险按钮底、已归档会话行的「删除」文字与图标 |
| `traffic-red` / `traffic-yellow` / `traffic-green` | `#FF5F57` / `#FEBC2E` / `#28C840` | 同左 | 窗口红绿灯：平台原生控件，稿内仅为占位表达，实现不绘制 |
| `term-bg` | `#EEEDE8` | `#0A0A09` | 终端区底：亮色取输入底档、暗色取深底；终端区只用下列 `term-*` |
| `term-text` | `#24231F` | `#F2F1EC` | 终端命令与普通输出；亮色与 `text-primary` 同值不同义，仍只引用 `term-*` |
| `term-dim` | `#69665E` | `#9B998F` | 终端横幅与次要输出；亮色与 `text-tertiary` 同值不同义 |
| `term-green` | `#257048` | `#3FB27F` | 终端提示符、成功输出与光标；亮色与 `diff-green` 同值不同义 |

### 4.4 排版 token（8 项）

| token | 取值 | 字重 / 行高 | 用途 |
|-------|------|-------------|------|
| `font-ui` | Inter → 系统界面字体回退 | — | 全部界面文字 |
| `font-mono` | JetBrains Mono → 系统等宽回退 | — | 路径、命令、分支、版本、模型 ID、Endpoint、环境变量、日期、数量、终端 |
| `text-2xl` | 20px | 700 品牌；500 问候标题 | 侧栏品牌字、新会话问候、关于页品牌字 |
| `text-lg` | 14px | 600 | 弹窗标题、设置内容区标题、设置导航品牌字、确认弹窗标题 |
| `text-md` | 13px | 400 正文与输入；500 行标题与控件文字、模型名；600 卡片标题、工具名 | 消息正文、气泡、会话与设置导航行标题、按钮、设置行标题、字段标签 |
| `text-sm` | 12px | 400 正文；500 主按钮与标签页标题；600 工具名 / 错误卡标题 | 工具名与参数、按钮文字、标签页标题、归档会话动作与分组数量 |
| `text-xs` | 11px | 400（行高 1.4）；500 版本号与模型数/日期；600 分组标签、卡片标题 | 状态条、快捷键提示、上下文悬停浮层、设置行说明、命令 / 输出块（mono）、工作区分支 pill（mono）、归档路径与日期、rail 脚注、终端（mono，行高 1.6）、列头与密钥提示 |
| `text-2xs` | 10px | 500 百分比（mono）；600 chip 文字 | 仅 chip 与上下文百分比，不作句子 |

### 4.5 间距与圆角

间距档（17 项，`space-<px>`）：

| 档 | 值 | 用途 |
|----|----|------|
| `space-1` `space-3` `space-18` | 1 / 3 / 18px | 预留：稿已定义、未被引用；新组件消费前先在稿中落实例 |
| `space-2` | 2px | chip 纵向内边距、空列表标题与说明的间距、会话列表与归档列表行间距、预设列表行间距 |
| `space-4` | 4px | 侧栏纵向 gap、行内操作按钮间距、分支图标与文字间距、队列指示间距 |
| `space-5` | 5px | 快速开始 chip 与预设行的纵向内边距 |
| `space-6` | 6px | 上下文行 gap、状态条、按键行与空会话列表的纵向内边距 / gap、分隔线与提示的间距 |
| `space-7` | 7px | 会话行、新会话行、设置导航行的纵向内边距；模型 chip 图标与文字间距 |
| `space-8` | 8px | 基准间隙：行内 gap、卡片内 gap、窗口主体 padding、主卡片与 rail 的间距、按钮组 gap |
| `space-10` | 10px | 标题栏 gap、用户气泡纵向内边距、设置行纵向内边距、模型 / 服务商行纵向内边距、卡片标题下内边距 |
| `space-12` | 12px | 消息项间距、状态条 gap、卡片横向内边距、侧栏横向内边距、输入区 / 卡片内部 gap、快捷键与归档动作行间距 |
| `space-14` | 14px | 设置分组卡与字段卡内边距、按钮横向内边距、底栏 gap、设置导航顶部内边距、模型预设列表与行头内部间距 |
| `space-16` | 16px | 标题栏与状态条的横向内边距、输入窗口横向内边距、消息列纵向外边距、设置内容区顶部与横向内边距、设置行 label-control gap、模型下拉列头对齐 |
| `space-20` | 20px | 设置内容区 gap 与内边距、会话列表左缩进、模态弹窗内边距 |
| `space-24` | 24px | 消息列、输入窗口的横向外边距 |
| `space-32` | 32px | 新会话页问候块与输入区之间的块间距 |
| `space-40` | 40px | 新会话页纵向内边距 |

圆角档（稿内为字面量，尚未入 token；登记为 §4.6 预留）：6 控件 / 输入框 / 键帽 / 品牌色标 · 8 行 / 按钮 / 会话标签页 / 工具卡 / 错误卡 / 预设行 · 10 设置分组卡 / 服务商列表卡 / 字段卡 / 开关轨 · 12 主卡片 / rail 卡片 / 用户气泡 · 14 输入窗口 / 弹窗 / 终端内容区 · 999 chip / 单选环 / 发送按钮 / 分支 pill。

### 4.6 预留 token（稿未登记）

实现不得消费本表，直到稿顶层 `tokens` 登记同名 token（设计规则 §4.3）。派生规则：`A 向 B 混 n%` = 各通道 `A + (B − A) × n%`。已按此规则登记入稿的派生 token：`bg-hover`（亮 5%、暗 8%，`bg-sidebar` 向 `text-primary` 混合；亮色取 8% 时 `text-tertiary` 降到 4.30:1，故取 5%）、`bg-active`（两主题 16%）。

| 预留 token | light | dark | 派生 | 用途 |
|------------|-------|------|------|------|
| `accent-hover` | `#0F5E59` | `#33C0B0` | `accent` 向 `text-primary` 混 14% | `accent` 实心按钮 hover |
| `radius-control` | 6px | | | 输入框、下拉、值框、键帽、品牌色标 |
| `radius-item` | 8px | | | 图标按钮、行、会话标签页、工具卡、错误卡、预设行 |
| `radius-card` | 10px | | | 设置分组卡、服务商列表卡、字段卡、开关轨 |
| `radius-surface` | 12px | | | 主卡片、rail 卡片、用户气泡 |
| `radius-modal` | 14px | | | 输入窗口、弹窗、终端内容区 |
| `radius-pill` | 999px | | | chip、单选环、发送按钮、分支 pill |

### 4.7 Token 治理

新增、删除、别名与对账规则：token 数量只在 §4 标题声明并带对账日期；§4.3–§4.5 的分项计数与 §5.1 的稿页 id 必须与 `.pen/gax.ax` 逐项一致。颜色、字号、间距全部引用 §4；组件局部几何量（宽度、高度、圆角档、固定列宽）写在 §5，不得另立全局 token。对比度与稿件逐项对账为人工复核；新增颜色组合按 §7.2 计算并记录。

## 5. 页面、布局与组件规格

### 5.1 页面地图

分组按界面面划分，稿内页序即下表行序：`session`（会话主窗口的状态流）→ `rail`（终端 rail 展开态）→ `settings-general`（设置 · 常规，暗 / 亮对等）→ `settings-model`（设置 · 模型，服务商与模型管理）→ `settings-other`（设置 · 其他分类：终端 / 快捷键 / 会话 / 关于）。

| 分组 | 页 | 稿页 id · 视口 | 用途 | 稿 |
|------|----|----------------|------|----|
| session | 新会话 | `pg-new` · 1180×780 | 会话工作区空态 + 居中输入窗口 + 快速开始行 | 有 |
| session | 新会话 · 空会话列表 | `pg-first-run` · 1180×780 | 首次启动：侧栏会话列表为空（标题 + 一句因果） | 有 |
| session | 会话 · 载入中 | `pg-loading` · 1180×780 | 切换或恢复会话：消息列保持高度 + 顶部一行（加载态） | 有 |
| session | 会话 · 运行中 | `pg-run` · 1180×780 | 消息列 + 工具卡序列 + 排队指示（运行态） | 有 |
| session | 会话 · 已停止 | `pg-stopped` · 1180×780 | 用户停止后的消息列：工具卡序列 + 末行「已停止」空心环 | 有 |
| session | 会话 · 运行失败 | `pg-failed` · 1180×780 | 展开的失败工具卡 + 错误卡 + 状态条摘要（错误态） | 有 |
| rail | 会话 · 终端 rail | `pg-rail` · 1180×780 | 右侧终端 rail 卡片（login shell）+ 收窄的消息列与输入窗口 | 有 |
| settings-general | 设置 · 常规（暗） | `pg-settings` · 1180×780 | 设置弹窗壳 + 常规页（界面 / 工作区） | 有 |
| settings-general | 设置 · 常规（亮） | `pg-settings-light` · 1180×780 | 亮色对等校验 | 有 |
| settings-model | 设置 · 模型 | `pg-settings-model` · 1180×780 | 已添加服务商列表：展开 Anthropic（密钥行 + 模型表 + 添加模型按钮），折叠 OpenAI / Ollama | 有 |
| settings-model | 设置 · 模型 · 空列表 | `pg-settings-model-empty` · 1180×780 | 没有服务商：一句因果，入口是头行的「添加服务商」（空态） | 有 |
| settings-model | 设置 · 模型 · 服务商还没有模型 | `pg-settings-model-nomodels` · 1180×780 | Ollama 展开但无模型：空模型列表 + 默认展开的添加模型表单；折叠 Anthropic 带「默认」chip | 有 |
| settings-model | 设置 · 模型 · 已添加但缺密钥 | `pg-settings-model-nokey` · 1180×780 | DeepSeek 展开但缺密钥：说明行「缺密钥」chip + 密钥提示 + 禁用单选环；折叠 Anthropic 带「默认」chip | 有 |
| settings-model | 设置 · 模型 · 读取失败 | `pg-settings-model-error` · 1180×780 | profiles 损坏：错误行 + 重试，添加禁用，列表不回退为空（错误态） | 有 |
| settings-model | 设置 · 模型 · 添加服务商 | `pg-settings-model-add` · 1180×780 | 添加服务商弹窗（480）：服务商预设下拉 + 名称 / 接口类型 / Endpoint / 密钥环境变量 | 有 |
| settings-model | 设置 · 模型 · 添加服务商 · 预设展开 | `pg-settings-model-presets` · 1180×780 | 服务商下拉展开：自定义 + 四组内建预设 | 有 |
| settings-model | 确认弹窗 · 移除服务商 | `pg-settings-model-remove` · 1180×780 | 危险操作确认（400） | 有 |
| settings-other | 设置 · 终端 | `pg-settings-terminal` · 1180×780 | 字体 / 字号 / 回滚行数 | 有 |
| settings-other | 设置 · 快捷键 | `pg-settings-keys` · 1180×780 | 快捷键表（动作 + 键帽）与平台提示 | 有 |
| settings-other | 设置 · 会话 | `pg-settings-sessions` · 1180×780 | 已归档的会话：按工作区分组的标题 + 日期 · 消息数 + 恢复 / 删除 | 有 |
| settings-other | 设置 · 关于 | `pg-settings-about` · 1180×780 | 版本 / 运行环境 / 致谢 | 有 |

稿内其余页面按 token 双主题取值，用 `-export-theme light` 即得亮色版，不逐页另画；`pg-settings-light` 用于常规页的亮色对等核对。

**稿页 ↔ 窗口状态**：单窗口、单路由；稿页 `state` 字段即窗口状态，可组合。当前稿的取值：

- `view`: `new-chat` / `session`
- `run`: `running` / `aborted` / `failed`
- `load`: `loading`
- `rail`: `terminal`
- `modal`: `settings` / `provider-add` / `confirm`
- `tab`: `general` / `model` / `term` / `keys` / `sessions` / `about`
- `theme`: `light`
- `sessions`: `empty`
- `provider`: `anthropic` / `none` / `ollama` / `deepseek`（指定展开或空列表的服务商）
- `key`: `unset`
- `preset`: `open`
- `profiles`: `error`

示例：`pg-settings-model-nokey` = 设置 · 模型 + 展开 DeepSeek + 密钥未设置；`pg-rail` = 运行中 + 终端 rail。无深链、无权限回落（本地单用户）。主机 / 浏览器 / 画布 rail、命令面板、导出弹窗与断点稿页当前没有稿页，不在本版页面地图内；如需新增，先按 §8.1 补稿并登记。

### 5.2 布局系统

基准画布 1180×780，窗口底色 `bg-sidebar`。骨架自上而下：

```text
标题栏 44 ·············································· bg-sidebar
窗口主体  padding 4 / 8 / 8 / 0 · gap 8
  侧栏 264          主卡片 fill · bg-main · r12 [· rail 400 · bg-main · r12]
  （纵向）           内容区 fill
状态条 ················································ bg-sidebar（窗口级通栏，可隐藏）
```

| 区域 | 固定顺序（自上而下 / 自左而右） |
|------|--------------------------------|
| 标题栏（高 44，横向内边距 16，gap 10，底 `bg-sidebar`，下方无线） | ① 红绿灯 ×3（12px，间距 8；平台原生） ② 侧栏开关 28×28 r8（`panel-left` 16 `text-secondary`） ③ 会话标签页（有活动会话时）：`bg-card` r8，内边距 6/10，gap 8 = 标题 `text-md`/500 `text-primary` + 状态点 7（运行中 `accent`、失败 `diff-red`、已中断空心环 `text-secondary`、载入中不画）+ `x` 12 `text-tertiary` ④ 新建 28×28 r8（`plus` 16 `text-secondary`） ⑤ 弹性空隙 ⑥ 三项：终端 rail（`square-terminal` 16；关闭时 `text-secondary`，无会话时 `text-tertiary`，激活时 `bg-active` 底 + `accent` 图标）、主题（`sun-moon` 16 `text-secondary`）、设置（`settings` 16 `text-secondary`），各 28×28 r8，间距 10 |
| 侧栏（宽 264，纵向 gap 4，内边距 0 / 12 / 12 / 12，底 `bg-sidebar`） | ① 品牌行：色标 18×18 `accent` r6 +「gax」`text-2xl`/700 ② 分组标签「工作区」`text-xs`/600 `text-tertiary` + 右侧新增工作区图标 `square-plus` 15 `text-secondary`（裸图标，命中区 28×28） ③ 工作区行 r8：`bg-card` 底，内边距 6/8，gap 8；`folder` 15 `text-secondary` + 名称 `text-md`/500 `text-primary` + 分支 pill（`bg-sidebar` r999，内边距 2/8，`font-mono` `text-xs`/500 `text-secondary`）+ 弹性 + `message-square-plus` 13 + `trash` 13（`text-tertiary`，裸图标命中区 28×28） ④ 工作区下会话列表（滚动，gap 2，上内边距 4，左缩进 20，标题与工作区名对齐）：会话行 r8，内边距 7/8/7/12；默认透明、标题 `text-md`/400 `text-secondary`；选中 `bg-card` + `text-primary`/500；行尾状态 chip；选中的常态会话行行尾常显归档动作 `archive` 13 `text-tertiary`（提示「归档会话」，`pg-loading` 的选中行展示）；运行中的会话不可归档，不显示该动作 ⑤ 末尾「显示更早会话（N）」`text-sm` `text-tertiary`，内边距 7/8/7/12 |
| 主卡片（fill，`bg-main`，r12，纵向） | ① 内容区 fill（§5.3）；新会话页为居中空态；会话页为消息列（fill）+ 输入窗口（纵向排布，外边距 8/24） |
| 状态条（窗口级，通栏，高约 27，底 `bg-sidebar`） | 内边距 6 / 16，gap 12：①「路径 · 分支」`font-mono` `text-xs` `text-tertiary`（如 `~/Desktop/github/gax · main`）② 弹性空隙 ③ 版本「gax 0.1.0」`font-mono` `text-xs`/500 `text-secondary`。脱离主卡片，贯通侧栏与主卡片全宽；与标题栏同壳面、同横向内边距，右端与标题栏右侧按钮组同一竖列；可在设置「常规 → 界面」隐藏（§5.4），隐藏时窗口底部不留空 |
| rail 卡片（宽 400，960–1179 时 360；`bg-main`，r12，纵向，与主卡片间距 8） | ① 头行：内边距 8/12，gap 8；`square-terminal` 14 `accent` + 名称「终端」`text-md`/500 + 说明 chip「login shell」（`bg-input` r999，内边距 2/8，`text-2xs` `text-tertiary`）+ 弹性 + 关闭 28×28 r8（`x` 15 `text-secondary`） ② 内容区：外层内边距 4 / 12 / 0 / 12；内部终端区 `bg-main` 内的 `term-bg` r14 块，内边距 12 / 16，gap 6 ③ 脚注：内边距 8 / 12 / 12 / 12，gap 8；状态 `font-mono` `text-xs` `text-tertiary` + 弹性 + 快捷键提示「⌘T」`text-xs` `text-tertiary`（界面字体）；稿内无头行 / 脚注分隔线与工具行 |

- 工作区组：每个工作区 = 工作区行 + 紧随其后的缩进会话列表（列表左缩进 20，标题与工作区名对齐），多个工作区纵向连续排列（稿内以单个 `gax` 工作区演示）。工作区行右侧 `message-square-plus`（提示「新会话 ⌘⇧N」）开新会话、`trash` 移除工作区；分组标签右侧 `square-plus` 新增工作区。新会话视图（`pg-new`）在会话列表首行显示选中「新会话」占位行（`bg-card` r8 + 文字 `text-md`/500 +「⌘⇧N」`text-xs` `text-tertiary`）；空会话列表（`pg-first-run`）显示「还没有会话」空态，不重复占位行。
- 会话行标题：单行，超出省略号；gax 画布不画省略号，稿内 mock 标题取放得下的长度。选中态用 `bg-card` 与 `text-primary`/500，不只靠字重。
- 侧栏折叠（标题栏开关）：侧栏不占宽，窗口主体左内边距变 8，主卡片占满；会话切换经标题栏标签页与 ⌘K。断点稿未画，行为按 §7.2。
- 固定高度元素（标题栏、rail 头行、状态条）不压缩；只有消息列、会话列表、终端内容区、设置内容区滚动。
- 终端 rail 展开时，主卡片消息列宽 444（稿 `pg-rail`），输入窗口随主卡片内容宽伸缩；状态条保持「路径 · 分支 + 版本」不变，不额外拆出分支图标。
- 稿内各 session 页逐实例复制标题栏、侧栏、输入窗口、状态条，是有意的逐实例表达，不是缺陷；抽 symbol 的前置条件见 §5.6。

### 5.3 工作区规格

#### 新会话（会话工作区空态，`pg-new`）

意图：直接说出任务，并知道 gax 在哪里做事。主卡片内纵向居中列（内边距 40 / 24，gap 32）：

1. 问候块（gap 8）：标题「在 gax 中开始新任务」`text-2xl`/500 `text-primary`；说明「gax 在当前工作区读代码、改文件、跑命令，每一步都在对话里可见。」`text-md`/400 `text-secondary`。
2. 输入区（宽 840，纵向 gap 12）：输入窗口（见下）+ 快速开始行。
3. 快速开始行（左对齐、与输入窗口同宽，alignItems center，gap 8）：标签「试试这样问」`text-xs` `text-tertiary` + 三个 chip（`bg-input` r8，内边距 5 / 10，`text-xs` `text-secondary`）：「说明当前仓库的模块结构」/「修复当前失败的测试」/「检查没有测试覆盖的改动」。点 chip 把文案填入输入行、不直接发送。

#### 会话 · 消息列

意图：一眼看出 Agent 说了什么、调了什么、是否已停下。列宽 840 居中（rail 展开时 444），外层 chat 容器内边距 16 / 24、alignItems center。内容自上而下按时间排列，项间距 12：

| 元素 | 几何（token） | 状态与文案 |
|------|---------------|------------|
| 用户消息 | 整行容器右对齐；气泡 `accent-soft` r12，内边距 10 / 12，`text-md` `text-primary`；最大宽度为列宽 80% | 稿内为右对齐长句；多行换行 |
| 助手正文 | 无底、整列宽 `fill_container`，`text-md`/400 `text-primary`，行高 1.5 | 流式输出时末尾跟运行提示行 |
| 工具卡 | 整列宽 `bg-card` r8，折叠态内边距 8 / 12，gap 8，alignItems center；图标 13 `accent` + 名称 `font-mono` `text-sm`/600 `text-primary` + 参数 `font-mono` `text-sm`/400 `text-secondary`（单行，超出省略）+ 增删 `+N` / `-N` `font-mono` `text-xs`/600（`diff-green` / `diff-red`）+ 弹性 + 状态 chip + 大小或耗时 `font-mono` `text-xs` `text-tertiary` + `chevron-down` 13 `text-tertiary` | chip：运行中 / 完成 / 失败。展开后在卡内追加输出块（`bg-input` r8，内边距 8 / 10，`font-mono` `text-xs` `text-primary`，行高 1.6，超 16 行块内滚动）；展开后头行 `chevron-down` 换成 `chevron-up`，卡片改为纵向布局（`pg-failed`） |
| 运行提示行 | 状态点 8 + 文字 `text-xs` `text-tertiary`，gap 8 | 「正在生成…」（`accent` 实心点，呼吸；reduced motion 常亮）/「已停止」（空心环：`text-tertiary` 外框 + `bg-main` 内圆，5px 内圆） |

- 工具图标映射：`read` → `file-search`；`bash` → `square-terminal`；`apply_changes` / `write` → `file-pen`；`ls` → `folder-open`；`grep` → `text-search`；`delegate` → `users`；表外工具补稿时在此登记，登记前用 `file-search`（当前稿内只出现 `file-search`、`square-terminal`、`file-pen`）。
- 工具卡展开内容：`bash` 显示命令或输出块（`bg-input` r8，内边距 8 / 10，`font-mono` `text-xs` `text-primary`，行高 1.6，定宽换行）；`write` / `apply_changes` 显示 `+N -N` 摘要，展开为 diff 块（增行 `diff-green`、删行 `diff-red`）。
- 工具结果超过 16 行在输出块内滚动；折叠态不换行、不撑高单行。

#### 会话 · 输入窗口

意图：任何时刻都能输入，且知道按下去会发生什么。输入窗口是一张 `bg-card` r14 卡片，内部 gap 4，卡片 body 内边距 10 / 16 / 12 / 16、gap 10；自上而下：上下文行 → 输入行 → 底栏；上下文行收在卡片内顶部，不悬在卡片外。宽 840 居中，外层输入区垂直内边距 8 / 24；rail 展开时宽随主卡片内容（`pg-rail` 中约 444）。

| 部件 | 规格 |
|------|------|
| 上下文行 | 位于输入卡片内顶部；gap 6：百分比 `font-mono` `text-2xs`/500 `text-tertiary`（定宽 28、高 14，左对齐；轨道起点不随位数移动）+ 2px 轨道 `bg-input` r1 + 填充 r1（`pg-run`/`pg-rail`）。填充宽度 = 轨道宽 × 百分比（取整；0% 不画填充节点）。颜色随预算：未达软预算 `accent`，达软预算 `warn`，达硬预算 `diff-red`；悬停整行（百分比与轨道）显示上下文浮层，移出即隐藏，载入中不显示 |
| 上下文浮层 | 悬停上下文行时显示，锚在上下文行上方（可叠在卡片上缘之上），不占布局位置；底 `bg-input` r8，内边距 8 / 10，gap 2，宽 fit（内容自适应），不画描边与投影。左对齐最多三行：①「上下文 <百分比> 已用」`text-xs`/600 `text-primary` ②「<已用> / <窗口> tokens」`font-mono` `text-xs` `text-secondary` ③「输入 <N> · 输出 <N>」`font-mono` `text-xs` `text-tertiary`（无用量时省略；窗口取当前模型的上下文窗口）。静态稿只画触发区，不留浮层实例 |
| 输入行 | `text-cursor-input` 15 `text-tertiary` + 文本 `text-md`：空闲/占位为 `text-secondary`，有输入或排队消息为 `text-primary`（排队消息前缀「排队一条消息：」时降为 `text-secondary`）；多行自增高至 8 行后内滚动；⌘回车 发送 |
| 底栏（高 30） | gap 14：模型 chip（`sparkles` 14 `accent` + 模型名 `text-md`/500 `text-primary` + `chevron-down` 12 `text-tertiary`，gap 7）· 分支（`git-branch` 12 + `font-mono` `text-xs` `text-tertiary`，gap 4）· 排队指示（`warn` 点 7 + 条数 `font-mono` `text-xs` `text-tertiary`，gap 4；无排队时为空）· 弹性 · 发送按钮 30×30 圆（`r999`） |

| 状态 | 占位 / 上下文悬停浮层 | 发送按钮 |
|------|----------------------|----------|
| 空闲、无输入 | 占位「向 gax 描述任务，⌘回车 发送；运行中输入会排队为后续消息。」；悬停：上下文 0% 已用 / 0 / <窗口> tokens | `accent-soft` 底 + `accent` `arrow-up` 15（弱化） |
| 空闲、有输入 | 占位同上；悬停内容同上 | `accent` + `text-inverse` `arrow-up` 15 |
| 运行中 | 运行中提交的输入转为排队消息：原文留在输入行、前缀「排队一条消息：」、颜色降为 `text-secondary`；底栏出现 `warn` 排队点与条数；悬停：上下文 <百分比> 已用 / <已用> / <窗口> tokens / 输入 <N> · 输出 <N> | `accent` + `text-inverse` `square` 12（停止） |
| 载入中 | 占位同空闲；上下文行百分比位「—」且悬停不显示浮层（会话尚未载入，用量未知，不写 0） | 同空闲无输入（弱化 `accent-soft` + `arrow-up`） |

#### 会话状态页（`pg-loading` / `pg-run` / `pg-stopped` / `pg-failed`）

| 状态 | 消息列与输入区 | 侧栏与标题栏 | 状态条 |
|------|----------------|--------------|--------|
| 载入中（`pg-loading`） | 消息列保持滚动容器高度，顶部一行「正在载入会话…」`text-xs` `text-tertiary`；不画骨架；输入区上下文百分比「—」，占位与空闲一致，发送按钮弱化 | 标题栏标签页只有标题与 `x`，**不画状态点**（运行状态未知）；侧栏选中行 `bg-card` + `text-primary`/500 + 归档动作 `archive` | 正常：路径 · 分支 + 版本 |
| 运行中（`pg-run`） | 用户气泡 + 助手正文 + 工具卡（完成 / 失败示例）+ 流式正文 + 运行提示行「正在生成…」；输入区在卡片内顶部显示百分比与 2px 填充，排队消息占位与底栏排队点；发送按钮为停止 | 标签页 `bg-card` + 标题 + `accent` 状态点 7 + `x`；侧栏选中行 `bg-card` + 标题 +「运行中」chip（`accent-soft`/`accent`）；运行中不显示归档动作 | 正常：路径 · 分支 + 版本 |
| 已停止（`pg-stopped`） | 同消息列；末尾空心环状态点 8 +「已停止」`text-xs` `text-tertiary`；输入区恢复普通文本与箭头发送（若有输入用 `accent` 实心发送按钮） | 标签页状态点为空心环（外框 7 / 内圆 4 `bg-card`）；侧栏选中行 chip「已中断」（`bg-input` + `text-secondary`） | 正常：路径 · 分支 + 版本 |
| 运行失败（`pg-failed`） | 失败工具卡展开输出块；消息列末尾错误卡；输入区回到占位文本与弱化箭头按钮 | 标签页状态点 `diff-red` 7；侧栏选中行 chip「失败」（`danger-soft`/`diff-red`） | 在路径 · 分支之后、弹性空隙之前插入 `diff-red` 摘要「运行失败：<原因>」（稿：`运行失败：529 overloaded`） |

**错误卡**：`bg-card` r8，内边距 8 / 12，gap 8，纵向。头行（alignItems center，gap 8）：`circle-x` 13 `diff-red` + 标题「运行失败」`text-sm`/600 `text-primary` + 弹性 +「重试」次级按钮（`bg-input` r8，内边距 6 / 14，`text-sm` `text-primary`）。下一行原因：`font-mono` `text-xs` `text-secondary`，定宽换行（稿 816，行高 1.6），例「POST /v1/chat/completions → 529 overloaded · 已按退避重试 5 次（62 s），本轮输出未完成」。失败 chip 标记单个工具，错误卡标记整轮运行。

**三态与归档**：

- 空：会话工作区 = 新会话页（`pg-new`）；工作区下的会话列表为空时显示「还没有会话」（`text-xs`/500 `text-secondary`）+「发送第一条任务后会出现在这里。」（`text-xs` `text-tertiary`，定宽 200，gap 2，外层 padding 10/10/0/10、gap 6），不再重复入口行——入口是工作区行的 `message-square-plus` 与中央输入窗口（`pg-first-run`）。
- 加载：见上表（`pg-loading`）。
- 错误：见错误卡（`pg-failed`）与 §5.4 模型读取失败（`pg-settings-model-error`）。
- 归档：在侧栏选中会话行点 `archive`（提示「归档会话」）归档；归档不删消息与 artifact，只把会话从工作区侧栏列表移入设置 → 会话的「已归档的会话」列表；运行中的会话先停止再归档，不显示归档动作。恢复后回到原工作区的侧栏列表；彻底删除需经过确认弹窗（§5.4）。

#### 终端 rail（`pg-rail`）

意图：看 Agent 刚才看到的输出，或自己动手。rail 是用户通道，与 Agent 的工具调用分开展示；头行 chip 说明通道类型。展开时主卡片消息列宽缩到 444，输入窗口随主卡片伸缩；标题栏终端按钮为激活态（`bg-active` 底 + `accent` 图标）；状态条保持「路径 · 分支 + 版本」，不改为单独分支图标。

| 部件 | 规格 |
|------|------|
| rail 卡片 | 宽 400，高 fill，`bg-main` r12，纵向；与主卡片间距 8（窗口主体 gap）；无头行分隔线 / 工具行 / 脚注分隔线 |
| 头行 | 内边距 8 / 12，gap 8，alignItems center：`square-terminal` 14 `accent` +「终端」`text-md`/500 `text-primary` + 说明 chip「login shell」（pill，内边距 2/8，`bg-input`，`text-2xs`/400 `text-tertiary`）+ 弹性 + 关闭 28×28 r8（`x` 15 `text-secondary`） |
| 内容区 | 外层内边距 `4 / 12 / 0 / 12`；内部终端块 `term-bg` 底 r14，内边距 `12 / 16 / 12 / 16`，gap 6，纵向填充。终端区只用 `term-*` 四色（`term-bg`、`term-text`、`term-dim`、`term-green`）：亮色主题浅底深字，暗色主题深底浅字；`font-mono` `text-xs`，每行（含提示符行与续行）行高 1.6。提示符与成功输出 `term-green`，命令与普通输出 `term-text`，横幅与次要输出 `term-dim`；光标 `term-green` 块 7×13。稿内示例行：横幅「Last login: …」/ 提示符 + 命令「gax $  go test ./internal/canvas/」/ 成功输出「ok      internal/canvas   0.412s」/ 新提示符 + 光标 |
| 脚注 | 内边距 `8 / 12 / 12 / 12`，gap 8，alignItems center：状态「bash · 80×24 · cwd <路径>」`font-mono` `text-xs` `text-tertiary` + 弹性 +「⌘T」`text-xs` `text-tertiary`（界面字体） |
| 关闭 | 头行右侧 `x` 按钮：关闭后桌面回到会话主窗口布局（rail 卡片消失，主卡片与消息列恢复 840；终端会话保留其运行状态） |

**状态条**：窗口级底部通栏（不属于主卡片，贯通侧栏与主卡片；底 `bg-sidebar`，上方不画分隔线），内边距 6 / 16，gap 12。左起：「路径 · 分支」`font-mono` `text-xs` `text-tertiary` · 弹性 · 版本「gax 0.1.0」`font-mono` `text-xs`/500 `text-secondary`。工作区名与模型不在状态条重复出现：侧栏工作区行与输入窗口模型 chip 各有一处。整轮运行失败时在路径 · 分支之后、弹性空隙之前插入 `diff-red` 摘要；fail-closed 报错以 `diff-red` 文字替换左起首项并保留原因原文。可在设置「常规 → 界面 → 状态条」隐藏。

### 5.4 弹层体系

| 弹层 | 宽 | 高 | 底 · 圆角 | 结构 |
|------|----|----|-----------|------|
| 设置 | 760 | 660，内容区内滚动 | `bg-main` · r14，`clip` | 遮罩 `scrim` 居中；左导航 200（`bg-sidebar`，填充高）+ 内容区（gap 20，内边距 16 / 20 / 20 / 20） |
| 添加服务商 | 480 | 自适应 | `bg-main` · r14 | 遮罩 `scrim` 居中；内边距 20，gap 12：标题行 → 一句说明 → 字段卡 → 取消 → 添加（编辑视图：保存） |
| 确认 | 400 | 自适应 | `bg-main` · r14 | 遮罩 `scrim` 居中；内边距 20，gap 12：标题 `text-lg`/600 + 说明 + 取消 → 危险按钮 |

宽度阶梯当前只有 400 / 480 / 760 三档（确认：移除服务商 / 短表单：添加服务商 / 双栏设置），禁止按页另起宽度。遮罩一律 `scrim`；所有弹层 Esc 关闭，无强制流程；弹层底不画阴影。

#### 设置弹窗壳

导航列（`bg-sidebar`，内边距 14 / 10 / 10 / 10，纵向）：

- 品牌行：色标 18×18 `accent` r6 +「设置」`text-lg`/600 `text-primary`，内边距 4 / 6 / 12 / 6，gap 8。
- 分组「应用」（上内边距 14）：分组标签「应用」`text-xs`/600 `text-tertiary`，内边距 4 / 10；行：常规（`sliders-horizontal`）、模型（`plug`）、终端（`square-terminal`）、快捷键（`keyboard`）。
- 分组「系统」（上内边距 14）：分组标签「系统」`text-xs`/600 `text-tertiary`，内边距 4 / 10；行：会话（`messages-square`）、关于（`info`）。
- 导航行：内边距 7 / 10，gap 10，r8；图标 14；选中行 `bg-card` 底，图标 `text-secondary`，文字 `text-md`/500 `text-primary`；未选中图标 `text-tertiary`、文字 `text-md`/400 `text-secondary`。底部弹性空隙；不设搜索框、不放版本号或配置文件链接。
- 内容区：头行高 30（分类名 `text-lg`/600 `text-primary` + 弹性 + 模型页主按钮 + 间距 12 + 关闭 28×28 r8 `x` 16 `text-secondary`）→ 内容卡片。设置弹窗左导航与内容区等高，内容区溢出时只在内容区内滚动。

设置各分类：

| 分类 | 分组卡与行 | 稿页 |
|------|-----------|------|
| 常规 | 「界面」：主题（下拉）/ 界面字号（下拉）/ 状态条（开关，默认开）；「工作区」：数据目录（值框 + `folder-open`） | `pg-settings`、`pg-settings-light` |
| 模型 | 头行之下单张服务商列表卡：每行一个已添加的服务商；展开行追加说明行、密钥行、模型表与添加模型表单；头行右侧主按钮「添加服务商」 | `pg-settings-model` 等 8 页 |
| 终端 | 「终端」卡：字体（下拉）/ 字号（值框，px）/ 回滚行数（值框） | `pg-settings-terminal` |
| 快捷键 | 「快捷键」卡：动作 + 键帽；卡下一句「非 macOS 平台把 ⌘ 换成 Ctrl。快捷键暂不可自定义。」 | `pg-settings-keys` |
| 会话 | 头行「已归档的会话」+ 总数「N 个」；按工作区分组的归档会话列表（标题 + 日期 · 消息数 + 恢复 / 删除）；底部说明条 | `pg-settings-sessions` |
| 关于 | 品牌块（色标 18 + gax `text-2xl`/700 + 版本 + 平台信息）+「运行环境」卡 +「致谢」卡 | `pg-settings-about` |

#### 常规页（`pg-settings` / `pg-settings-light`）

两张分组卡（`bg-card` r10，内边距 14 / 16，纵向 gap 0）；卡标题 `text-md`/600 `text-primary`，下内边距 12；行内边距 10 / 0，gap 16，alignItems center；相邻行之间 1px `border-subtle` 分隔线（`rect`）。

| 分组卡 | 行：标签（`text-md`/500 `text-primary`）+ 说明（`text-xs` `text-tertiary`，gap 2） | 右侧控件 |
|--------|-----------------------------------------------------------------------------|----------|
| 界面 | 主题：「跟随系统，或固定为深色 / 浅色。」 | 下拉 180×30：`bg-input` r6，内边距 6 / 10，gap 8；值 `跟随系统（深色）`（稿 `pg-settings`）/`跟随系统（浅色）`（稿 `pg-settings-light`）`text-md` `text-primary` + `chevron-down` 13 `text-tertiary` |
| 界面 | 界面字号：「界面文字按比例缩放，终端与代码块同比例跟随。」 | 下拉 180×30：值 `13px` `font-mono` `text-md` `text-primary` + `chevron-down` 13 `text-tertiary` |
| 界面 | 状态条：「在窗口底部显示工作区路径、分支与版本。」 | 开关 36×20 r10，内边距 2；开 = `accent` 轨 + 16 `text-inverse` 旋钮在右（稿）；关 = `bg-input` 轨 + `text-secondary` 旋钮在左；默认开 |
| 工作区 | 数据目录：「会话、profiles、检查点与 ssh-hosts.json 的存放位置。」（行高 1.4） | 值框 180×30：`bg-input` r6，内边距 6 / 10，gap 8；`~/.gax` `font-mono` `text-md` `text-primary` + `folder-open` 13 `text-tertiary` |

亮色稿与暗色稿结构完全一致，只由 token 的 light 档取色；空 / 加载 / 错误态不额外画页面，状态条开关变化即时作用于窗口底部状态条。

#### 模型页（`pg-settings-model*`）

结构是「服务商 → 模型」两级：用户添加过的服务商排成一张列表，每个服务商名下挂它的模型。内容区在头行之下只有一张服务商列表卡（内容宽 520）；没有常驻的供应商目录，内建服务商移进「添加服务商」弹窗的预设下拉。一个服务商 = 预设（自定义时为所选接口类型）+ 名称 + Endpoint + 密钥环境变量 + 启用状态；Endpoint 属于服务商，不逐模型填。每个模型行包含 modelId / 模型名 / 上下文窗口 / 输出上限，默认模型跨服务商单选。

**头行**：「模型」`text-lg`/600 + 弹性 + 主按钮「添加服务商」（`accent` 底 r8，内边距 6 / 14，gap 6，`plus` 13 `text-inverse` + `text-sm`/500 `text-inverse`）+ 间距 12 + 关闭 28×28 r8。

**服务商列表卡**（`bg-card` r10，内边距 14 / 16，纵向）：

- 服务商行之间 1px `border-subtle` 分隔线；服务商行 = 行头（折叠态只有行头；展开态追加说明行 / 密钥行 / 模型表 / 添加模型表单）；同一时间只展开一行，点行头切换、再点收起。
- 行头（高 28，gap 8；展开态内边距 10 / 0 / 2 / 0，折叠态内边距 10 / 0 / 10 / 0）：`chevron-down` 13 `text-tertiary`（展开后换 `chevron-up`）+ 名称 `text-md`（展开行 `text-primary`/500，其余 `text-secondary`/400）+ 模型数「N 个模型」`text-xs` `text-tertiary`（还没有模型时不显示）+ 默认 chip（`accent-soft` + `accent`，pill 内边距 2/8，`text-2xs`/600「默认」，仅当全局默认模型在本服务商下且该行折叠时显示）+ 弹性 + 展开态行内操作：测试连接（`plug-zap` 15）/ 编辑（`file-pen` 15）/ 删除（`trash` 15）图标按钮各 28×28 r8，间距 4，再隔 8 是启用开关；折叠态只保留开关。图标 `text-secondary`；三个按钮没有文字标签，提示分别为「测试连接」「编辑」「删除」（稿内不画）。
- 启用开关：36×20，r10，内边距 2；开 = `accent` 轨 + 16 `text-inverse` 旋钮在右；关 = `bg-input` 轨 + 16 `text-secondary` 旋钮在左。
- 说明行（仅展开态；左缩进 21 = 展开箭头 13 + 间距 8，下内边距 10，gap 8，alignItems center）：接口类型 `text-xs` `text-tertiary` +「·」+ Endpoint（`font-mono` `text-xs` `text-tertiary`，定宽 280 换行，行高 1.4）+ 弹性 + 密钥状态 chip（已设置 / 缺密钥 / 无需密钥，见 §5.5）。接口类型显示名：Anthropic / OpenAI Responses / OpenAI 兼容。缺密钥只在服务商说明行表达一次，模型行不重复该 chip。
- 展开部分（左缩进 21，底部内边距 2，纵向）：1px 线 → 密钥行 → 模型表 → 添加模型表单。

1. **密钥行**（仅需要密钥的服务商；上内边距 10，gap 8）：左侧标签 `text-xs`/600 `text-tertiary`「API 密钥」（定宽 56）+ 变量名 `font-mono` `text-xs` `text-secondary`。未设置时下方一行提示（行内边距 `0 / 0 / 8 / 0`，gap 6，alignItems start）：图标框高 15 内 `triangle-exclamation-point` 13 `warn` + 文字「设置这个环境变量后重启 gax，模型才可用。」（`text-xs` `text-secondary`，定宽 290，行高 1.4）。无需密钥的服务商没有密钥行（稿 `pg-settings-model-nomodels` 的 Ollama）。行尾不重复「从环境变量读取」。
2. **模型表**（上内边距 10）：
   - 表头行（内边距 10 / 0 / 8 / 0，alignItems center）：「模型」`text-xs`/600 `text-tertiary` + 弹性 +「添加模型」次级按钮（`bg-input` r8，内边距 6 / 14，gap 6，`plus` 13 `text-primary` + `text-sm` `text-primary`；表单展开时改「收起」，无图标，如 `pg-settings-model-nomodels`）。
   - 列头（内边距 0 / 0 / 4 / 0，gap 8）：`默认` 宽 22 / `模型` fill / `上下文` 宽 40 右对齐 / `输出上限` 宽 44 右对齐 / 删除列占位宽 28；`text-2xs` `text-tertiary`。
   - 模型行（单行，内边距 8 / 0 / 8 / 8，行间不画线，gap 8，alignItems center；左内边距 8 让单选环落在「默认」列内）：单选环 14（框架 14×14，内边距 1.5；选中 = `accent` 外环 + 11 `accent` 内圆；未选中 = `text-tertiary` 外环 + 11 `bg-card` 内圆；缺密钥时单选环禁用不选）+ 模型名 `text-md`/500 `text-primary`（定宽 120，超出换行，行高 1.4）+ 模型 ID `font-mono` `text-xs` `text-tertiary`（定宽 173，超出换行，行高 1.4，使后续列与列头对齐）+ 上下文 `font-mono` `text-xs` `text-secondary`（宽 40 右对齐，如 `200K`）+ 输出上限 `font-mono` `text-xs` `text-tertiary`（宽 44 右对齐，如 `32K`）+ 删除按钮 28×28 r8（`trash` 15 `text-secondary`）；主表与缺密钥表同宽，行宽 467 恰好占满。
3. **添加模型表单**（默认收起；点「添加模型」展开，展开时该按钮改「收起」、无图标；当前服务商没有模型时默认展开，稿 `pg-settings-model-nomodels`）：
   - 无模型时先显示空模型列表（内边距 8 / 0 / 10 / 0，gap 4，纵向）：标题「还没有添加 <服务商> 模型」`text-md`/500 `text-primary` + 说明「填入模型 ID 后点「添加」，它会出现在这里。」`text-xs` `text-tertiary`（定宽 300，行高 1.4）；其下 1px `border-subtle` 线。
   - 表单区（内边距 10 / 0 / 0 / 0，gap 8，纵向）：
     - 字段「模型」：标签行（gap 8）`模型` `text-xs` `text-tertiary` + 弹性 + 输入提示 `text-xs` `text-tertiary`（服务商在模型目录内「选择或输入模型 ID」，其余「填入供应商文档里的模型 ID」）；控件整行高 30，`bg-input` r6，内边距 6 / 10，`text-md`（目录内下拉占位「选择模型」，展开后是与列头同形的目录表：模型 / 上下文 / 输出上限；否则自由输入，占位「模型 ID」）。
     - 一行内联参数（gap 12，alignItems center）：`上下文窗口` 标签 + 数值框 88×30（`bg-input` r6，内边距 6 / 10，`font-mono` `text-md` `text-primary`，默认 `200000`）；`输出上限` 标签 + 数值框 88×30（默认 `8192`）。
     - 按钮行（上内边距 2，gap 8，右对齐）：取消（次级按钮 `bg-input` r8，内边距 6 / 14，`text-sm` `text-primary`）→ 添加（主按钮 `accent` r8，内边距 6 / 14，`text-sm`/500 `text-inverse`）。
- **行内操作与交互状态**：
  - 测试连接：无模型的服务商禁用（`text-tertiary`，`pg-settings-model-nomodels` 的 Ollama 行）；点击后行尾出现「正在测试…」chip，结果在说明行下方追加一行：成功 `plug-zap` 13 `diff-green` +「连接正常」，失败 `circle-x` 13 `diff-red` +「连接失败：<原因>」（`text-xs` `text-secondary`，定宽换行）；说明行的密钥状态 chip 保留，测试结果不替换它；缺密钥时不发请求，显示缺密钥提示。
  - 启用开关：关闭后该服务商的模型不出现在输入窗口的模型列表里，也不能设为默认；它名下有默认模型时，默认改到列表中下一个启用服务商的第一个可用模型（跳过缺密钥的与无模型的）。关闭状态轨道 `bg-input` + 左置 `text-secondary` 旋钮（稿 `pg-settings-model` Ollama 行）。
  - 删除服务商：走 400 确认弹窗（`pg-settings-model-remove`）；删除模型走同形确认（无稿页）。
- **空列表**（`pg-settings-model-empty`）：服务商列表卡内两行（gap 4，内边距 14 / 16）：标题「还没有添加服务商」`text-md`/500 `text-primary` + 说明「点「添加服务商」选一个内建服务商，或填自定义地址；添加后在这里为它添加模型。」`text-xs` `text-tertiary`，定宽 440，行高 1.4；入口是头行主按钮。
- **服务商缺密钥**（`pg-settings-model-nokey`）：展开 DeepSeek；说明行密钥状态 chip「缺密钥」（`warn-soft` + `warn`）+ 密钥行下提示；模型行不重复该 chip，单选环全部为未选中态（禁用，原因由说明行 chip 给出）；折叠的 Anthropic 行带「默认」chip。
- **读取失败**（`pg-settings-model-error`）：头行主按钮禁用（`bg-input` 底 + `plus`/文字 `text-tertiary`）；内容区顶部错误行（gap 8，alignItems center）：
  - 图标框高 15 内 `circle-x` 14 `diff-red`；
  - 文字列（fill，gap 2，纵向，两行各定宽 412，`text-xs` `text-primary`，行高 1.4）：「provider-profiles.json 无法解析，已拒绝读取：<原因>。」/「列表不会回退为空，添加服务商在修复前不可用。」；
  - 「重试」次级按钮（`bg-input` r8，内边距 6 / 14，`text-sm` `text-primary`）靠右。
  - 下方修复指引卡（`bg-card` r10，内边距 14 / 16，gap 2，纵向）：`修复或移除这个文件后点「重试」：`（`text-xs` `text-tertiary`）/ `~/.gax/provider-profiles.json`（`font-mono` `text-xs` `text-secondary`）/ `损坏时不会覆盖原文件。`（`text-xs` `text-tertiary`）。

**「添加服务商」弹窗**（`pg-settings-model-add`，宽 480；编辑视图标题「编辑服务商」、预设下拉锁定、按钮「保存」）：

- 标题行（gap 8，alignItems center）：`添加服务商` `text-lg`/600 `text-primary` + 弹性 + 关闭 28×28 r8（`x` 16 `text-secondary`）。
- 说明：「密钥不在这里填写，只填读取它的环境变量名。」`text-xs` `text-secondary`，定宽 440，行高 1.4。
- 字段卡（`bg-card` r10，内边距 14 / 16，gap 12，纵向）：
  1. 服务商：字段标签 row（gap 8）：`服务商` `text-xs` `text-tertiary` + 弹性 + 提示「内建服务商会预填下面的字段」`text-xs` `text-tertiary`；下拉整行高 30，`bg-input` r6，内边距 6 / 10，gap 8，值 `自定义` `text-md` `text-primary` + `chevron-down` 13 `text-tertiary`（展开后换 `chevron-up`）。
  2. 名称：标签 `text-xs` `text-tertiary`；输入框整行高 30，`bg-input` r6，内边距 6 / 10，`text-md`（占位「我的服务商」`text-tertiary`；选预设预填预设显示名）。
  3. 接口类型：标签 `text-xs` `text-tertiary`；下拉整行高 30，值 `OpenAI 兼容`（或 `Anthropic`）+ `chevron-down` 13 `text-tertiary`；自定义可选 OpenAI 兼容 / Anthropic，内建预设锁定为对应类型、只读（不复用下拉）。
  4. Endpoint：标签 `text-xs` `text-tertiary`；输入框整行高 30，占位「填服务商文档里的 API 地址」`text-md` `text-tertiary`；预填与已填值用 `font-mono`。
  5. 密钥环境变量：标签 `text-xs` `text-tertiary`；输入框整行高 30，值 `OPENAI_API_KEY`（或对应预设变量）`font-mono` `text-md` `text-primary`；下方说明「密钥从这个环境变量读取，不保存到 gax。」`text-xs` `text-tertiary`。Ollama 隐藏密钥环境变量字段，Demo 隐藏接口类型 / Endpoint / 密钥并显示「离线回放，不需要 Endpoint 与密钥。」。
- 按钮行（gap 8，justifyContent end）：取消（次级按钮）→ 添加（主按钮；编辑视图为「保存」）。
- 校验：名称不能为空；Endpoint 需为 `http://` 或 `https://` 地址；密钥环境变量需为合法变量名；校验失败在对应字段下显示原因，不关闭弹窗。
- **预设下拉展开**（`pg-settings-model-presets`）：列表紧接在「服务商」字段下方，展开时替换下方字段区域（稿内展开态字段卡内只有服务商字段与列表）；列表 gap 2，上内边距 4。列表 = 自定义（整行）+ 官方 API（Anthropic / OpenAI / Google Gemini / DeepSeek / 智谱 GLM / Kimi / MiniMax）+ 网关（OpenCode Go / Command Code / OrcaRouter）+ 本地（Ollama）+ 离线（Demo）。分组标签 `text-xs`/600 `text-tertiary`，外包内边距 `6 / 10 / 0 / 10`；预设行高约 29（内边距 5 / 10，r8），`text-md`/400 `text-secondary`；选中项 `bg-input` r8 + `text-primary`/500。分组内双列紧凑排布（行内 gap 4，每格宽 `fill_container`，奇数项右补空格子；单一项的本地 / 离线组占整行）。

| 预设 | 分组 | 接口类型 | 默认 Endpoint | 密钥来源环境变量 |
|------|------|----------|----------------|------------------|
| Anthropic | 官方 API | Anthropic | `https://api.anthropic.com/v1/messages` | `ANTHROPIC_API_KEY` |
| OpenAI | 官方 API | OpenAI Responses | 未登记（§6.3 登记后才预填） | `OPENAI_API_KEY` |
| Google Gemini | 官方 API | OpenAI 兼容 | 未登记 | `GEMINI_API_KEY` |
| DeepSeek | 官方 API | OpenAI 兼容 | `https://api.deepseek.com` | `DEEPSEEK_API_KEY` |
| 智谱 GLM | 官方 API | OpenAI 兼容 | 未登记 | `ZHIPU_API_KEY` |
| Kimi | 官方 API | OpenAI 兼容 | 未登记 | `MOONSHOT_API_KEY` |
| MiniMax | 官方 API | OpenAI 兼容 | 未登记 | 无专属变量，取 `GAX_API_KEY` |
| OpenCode Go / Command Code / OrcaRouter | 网关 | OpenAI 兼容 | 未登记 | 无专属变量，取 `GAX_API_KEY` |
| Ollama | 本地 | OpenAI 兼容 | `http://localhost:11434/v1` | 无需密钥 |
| 自定义 · OpenAI 兼容 | 自定义 | OpenAI 兼容 | 必填 | `OPENAI_API_KEY` |
| 自定义 · Anthropic | 自定义 | Anthropic | 必填 | `ANTHROPIC_API_KEY` |
| Demo | 离线 | — | — | 无需密钥 |

**确认弹窗 · 移除服务商**（`pg-settings-model-remove`）：宽 400，内边距 20，gap 12，`bg-main` r14。标题「移除服务商「<名称>」？」`text-lg`/600 `text-primary`；说明定宽 360，`text-md`/400 `text-secondary`，行高 1.5：「只从 gax 移除 <名称> 和它的 N 个模型，不影响服务商那边的账号。移除后这些模型不再出现在模型列表里；默认模型在它名下时会自动切到下一个启用的模型。之后要用，重新添加服务商即可。」；按钮行（gap 8，justifyContent end）：取消（次级）→ 移除服务商（危险按钮：`diff-red` 底 r8，内边距 6 / 14，`text-inverse` `text-sm`/500）。无关闭图标；Esc 或取消不发请求。

**确认弹窗通则**：所有危险操作（删除模型、移除服务商、彻底删除归档会话、移除工作区、关闭运行中的会话）采用 400 宽确认：标题含对象、说明含执行通道与不可恢复后果、取消 → 危险按钮；状态机为等待确认 → 确认中（按钮 loading、弹层保持、禁止重复提交）→ 失败反馈（保留弹层与输入并显示原因）；成功后关闭弹层并更新列表。删除模型确认文案：「移除模型「<名称>」？」/「只从 gax 移除 <服务商> 的模型 <模型 ID>，不影响服务商那边的账号；默认模型在它名下时会自动切到下一个可用模型。」/ 取消 / 移除模型。

#### 终端设置（`pg-settings-terminal`）

内容区头行「终端」`text-lg`/600 + 关闭；下方单张「终端」卡（`bg-card` r10，内边距 14 / 16，纵向）；三行（标签 `text-md`/500 `text-primary`，说明 `text-xs` `text-tertiary`，gap 2；行内边距 10 / 0，gap 16；行间 1px `border-subtle`）：

| 行 | 说明 | 控件（180×30，`bg-input` r6，内边距 6 / 10） |
|----|------|---------------------------------------------|
| 字体 | 未安装时回退系统等宽字体。 | 下拉：`JetBrains Mono` `font-mono` `text-md` `text-primary` + `chevron-down` 13 `text-tertiary` |
| 字号 | 终端 rail 与输出块共用。 | 值框：`11px` `font-mono` `text-md` `text-primary` |
| 回滚行数 | 超出后最早的输出被丢弃。 | 值框：`10000` `font-mono` `text-md` `text-primary` |

#### 快捷键（`pg-settings-keys`）

内容区头行「快捷键」+ 关闭；单张「快捷键」卡（`bg-card` r10，内边距 14 / 16，纵向）：行（内边距 10 / 0，gap 6，alignItems center）左为动作 `text-md`/500 `text-primary`，右侧键帽组（gap 6）：键帽 `bg-input` r6，内边距 2 / 6，`font-mono` `text-xs` `text-secondary`。行间 1px `border-subtle`。行序与键位：

| 动作 | 键帽 |
|------|------|
| 新会话 | `⌘` `⇧` `N` |
| 命令面板 | `⌘` `K` |
| 终端 rail 开关 | `⌘` `T` |
| 发送 | `⌘` `回车` |
| 关闭最上层弹层 | `Esc` |
| 面板内移动与执行 | `↑` `↓` `Enter` |

卡下说明：「非 macOS 平台把 ⌘ 换成 Ctrl。快捷键暂不可自定义。」`text-xs` `text-tertiary`。

#### 会话（已归档，`pg-settings-sessions`）

内容区头行（高 30，gap 12，alignItems center）：「已归档的会话」`text-lg`/600 `text-primary` + 弹性 + 总数「6 个」`text-sm` `text-secondary` + 关闭 28×28 r8。头行之下纵向排列工作区组卡（`bg-card` r10，内边距 12 / 14，组间 gap 12；内容区滚动）：

- 组头（gap 10，alignItems center）：`folder` 15 `text-tertiary` + 标题列（fill，纵向 gap 2：工作区名 `text-md`/500 `text-primary` + 路径 `font-mono` `text-xs` `text-tertiary`）+ 弹性 + 归档数「N 个」`text-sm` `text-tertiary`。
- 组头下分隔区：上下内边距 10 / 0，内含 1px `border-subtle` 线。
- 会话行列表（纵向 gap 2，内边距 8 / 0）：每行内边距 8 / 10，r8，gap 10，alignItems center；左侧纵向 gap 2：标题 `text-md`/500 `text-primary` + 元信息 `text-xs` `text-tertiary`（有消息时「YYYY/MM/DD · N 条消息」，无消息只写日期）；右侧动作组（gap 4）：恢复（`archive-restore` 13 `text-secondary` +「恢复」`text-sm` `text-primary`，内边距 6/8 r8，gap 4）、删除（`trash` 13 `diff-red` +「删除」`text-sm` `diff-red`，内边距 6/8 r8，gap 4）；两个动作常显，hover 行底 `bg-hover`。
- 底部说明条（`bg-input` r8，内边距 8 / 12，gap 8，alignItems center）：`info` 13 `text-tertiary` +「已归档的会话不会自动删除。删除后不可恢复，相关 artifact 会被清理。」`text-xs` `text-secondary`。
- 行为：点「恢复」不弹确认，归档会话回到所属工作区的侧栏列表（加载 / 启动恢复逻辑同普通会话），并从已归档列表移除。点「删除」弹 400 确认弹窗：标题「彻底删除会话「<标题>」？」；说明「只从本机彻底删除这条归档会话及其消息，不影响工作区里的文件。删除后不可恢复，相关 artifact 会被清理。」；取消 / 危险按钮「彻底删除」。
- 空态：内容区不放组卡，居中显示 `archive-restore` 18 `text-tertiary` +「还没有已归档的会话」`text-md`/500 `text-secondary` +「在侧栏会话行上点「归档会话」，归档后的会话会出现在这里，可恢复或删除。」（`text-xs` `text-tertiary`，定宽 320，gap 8）；入口是侧栏选中会话行的归档动作。

#### 关于（`pg-settings-about`）

内容区头行「关于」`text-lg`/600 + 关闭 28×28 r8。头行之下纵向 gap 20：

1. 品牌块（padding 4 / 0，gap 6，纵向）：首行（gap 8，alignItems center）色标 18×18 `accent` r6 +「gax」`text-2xl`/700 `text-primary`；版本「0.1.0」`text-md`/500 `font-mono` `text-secondary`；平台信息「go1.26 · darwin/arm64」`font-mono` `text-xs` `text-tertiary`。
2. 「运行环境」卡（`bg-card` r10，内边距 14 / 16）：卡标题 `text-md`/600 `text-primary`（下内边距 12）；三行（行内边距 10 / 0，gap 16，行间 1px 线）：

| 行 | 说明 | 值（180×30，`bg-input` r6，内边距 6 / 10，`font-mono` `text-md` `text-primary`） |
|----|------|--------------------------------------------------------------------------------------|
| Viva | 窗口与自绘界面。 | `v0.7.1` |
| Go | 构建工具链。 | `1.26` |
| 数据目录 | 会话、profiles、检查点与 ssh-hosts.json 的存放位置。 | `~/.gax` |

3. 「致谢」卡（`bg-card` r10，内边距 14 / 16）：卡标题「致谢」；两行（同上结构）：

| 行 | 说明 | 值 |
|----|------|----|
| 终端引擎 | internal/term 移植自 motty。 | `motty · Apache-2.0` |
| 画布字体 | 设计稿导出用的内嵌子集。 | `Noto Sans SC · OFL` |

### 5.5 组件基线与状态模型

组件基线与色板不单设稿页，只存在于本节；改稿不得引用「基线页」。

**图标词表**：稿内 `icon.name` 一律取 Lucide 的现行图标名，2026-12-28 核对 `lucide-icons/lucide` 现行 `icons/` 目录：当前稿内 30 个名字全部存在，无已弃用别名：`archive`、`archive-restore`、`arrow-up`、`chevron-down`、`chevron-up`、`circle-x`、`file-pen`、`file-search`、`folder`、`folder-open`、`git-branch`、`info`、`keyboard`、`message-square-plus`、`messages-square`、`panel-left`、`plug`、`plug-zap`、`plus`、`settings`、`sliders-horizontal`、`sparkles`、`square`、`square-plus`、`square-terminal`、`sun-moon`、`text-cursor-input`、`trash`、`triangle-exclamation-point`、`x`。新增图标先确认现行名，不用 npm 包里仍保留的旧别名（如 `trash-2`、`file-json`、`triangle-alert`）。

| 组件 | 几何（token） | 变体 / 状态 |
|------|---------------|-------------|
| 图标按钮 | 28×28，r8，图标 16（列表行 / 模型行的行内操作 15） | 默认 `text-secondary` · hover `bg-hover` · 激活 `bg-active` + `accent` 图标 · 禁用 `text-tertiary`；没有文字标签的（行内操作、删除）带同名提示，稿内不画 |
| 行（会话 / 导航 / 工作区 / 预设） | r8，内边距 7 / 10（会话行左 12；工作区行 6 / 8；预设行 5 / 10），高约 30（预设行约 29） | 默认 · hover `bg-hover` · 选中 `bg-card`（预设下拉内为 `bg-input`）· 禁用 |
| 服务商行 | 列表卡内，行间 1px 线：行头（高 28）+ 说明行，纵向内边距 10 / 10，说明行与展开部分左缩进 21 | 收起（`chevron-down`，名称 `text-secondary`）· hover 行底 `bg-input` · 展开（`chevron-up`，名称 `text-primary`/500） |
| 状态 chip | pill，内边距 2 / 8，`text-2xs`/600 | 运行中 `accent-soft` + `accent` · 默认 `accent-soft` + `accent`（折叠的服务商行）· 完成 `success-soft` + `diff-green` · 失败 `danger-soft` + `diff-red` · 已中断 `bg-input` + `text-secondary`；密钥状态：已设置 `success-soft` + `diff-green`、缺密钥 `warn-soft` + `warn`、无需密钥 `bg-input` + `text-tertiary`；说明 chip（`login shell`、`无需密钥`）`bg-input` + `text-tertiary`（`text-2xs`/400） |
| 密钥行 | 上内边距 10：「API 密钥」`text-xs`/600 `text-tertiary`（宽 56）+ 变量名 `font-mono` `text-xs` `text-secondary`；未设置时下方一行 `triangle-exclamation-point` 13 `warn` + 提示（定宽 290 换行） | 展开的服务商行之下；无需密钥时整行不显示 |
| 状态点 | 7（标签页、排队指示）· 8（提示行） | 常亮 · 呼吸（运行中）· 空心环（已中断 = 外框 `text-secondary` / 内圆 `bg-card`；已停止 = 外框 `text-tertiary` / 内圆 `bg-main`）；空心环写成「圆底 frame + 内层表面色 ellipse」 |
| 单选环 | 14 外框，内边距 1.5，内圆 11 | 选中实心 `accent` · 未选中 `text-tertiary` 外环 + `bg-card` 内圆（模型列表；列头「默认」标明用途）· 禁用 = 与未选中同形，原因由说明行 chip 说明 |
| 键帽 | `bg-input` r6，内边距 2 / 6，`font-mono` `text-xs` `text-secondary` | 快捷键页 |
| 气泡 | r12，内边距 10 / 12，`accent-soft` | 用户消息 |
| 工具卡 | `bg-card` r8，内边距 8 / 12；折叠态横向单行 gap 8，展开态纵向 gap 8 | 折叠 / 展开；运行中 / 完成 / 失败；展开后头行 `chevron-up` + 输出块 |
| 命令块 / 输出块 | `bg-input` r8，内边距 8 / 10，`font-mono` `text-xs`，行高 1.6 | 超 16 行块内滚动；错误输出可用 `text-primary`，摘要用 `text-secondary` |
| 发送 / 停止按钮 | 30×30 圆 r999 | 发送 `accent` + `arrow-up`（无输入时弱化为 `accent-soft` 底 + `accent` 图标）· 停止 `accent` + `text-inverse` `square` 12 |
| 上下文条 | 输入卡片内顶部；2px 轨道 `bg-input` r1 + 填充 r1 | `accent` / `warn` / `diff-red`；0% 不画填充 |
| 上下文浮层 | `bg-input` r8，内边距 8 / 10，gap 2，宽 fit；不画描边与投影 | 悬停上下文行显示，最多三行：首行 `text-xs`/600 `text-primary`，数据行 `font-mono` `text-xs` `text-secondary` / `text-tertiary`；移出隐藏，载入中不显示 |
| 开关 | 36×20，r10，内边距 2；旋钮 16 | 开 = `accent` 轨 + `text-inverse` 旋钮在右 · 关 = `bg-input` 轨 + `text-secondary` 旋钮在左（轨道与卡面只有 1.17:1，状态靠旋钮位置分辨）· 禁用 |
| 下拉 / 值框 | `bg-input` r6，内边距 6 / 10，高 30，宽 180（模型下拉、添加服务商的服务商与接口类型下拉整行）；`text-md` + `chevron-down` 13 `text-tertiary`（展开后 `chevron-up`） | 默认 · 展开 · 禁用；模型下拉展开后为目录表（模型 / 上下文 / 输出上限），预设下拉展开后为分组列表（§5.4） |
| 会话标签页 | `bg-card` r8，内边距 6 / 10，gap 8 | 运行中（`accent` 点 7）/ 失败（`diff-red` 点 7）/ 已中断（空心环 7）/ 载入中（不画状态点） |
| 分隔线 | 1px `border-subtle`；在设置卡内用高 1 的 `rect` | — |
| 错误卡 | `bg-card` r8，内边距 8 / 12，纵向 gap 8 | 头行（`circle-x` 13 `diff-red` + 标题 + 弹性 + 次级按钮）+ 原因行（`font-mono` `text-xs` `text-secondary`，定宽换行） |
| 已归档会话行 | 内边距 8 / 10，r8，行间 gap 2；标题 `text-md`/500 `text-primary` + 元信息 `text-xs` `text-tertiary`（gap 2）；恢复 `archive-restore` 13 `text-secondary` +「恢复」`text-sm` `text-primary`；删除 `trash` 13 `diff-red` +「删除」`text-sm` `diff-red`；动作内边距 6 / 8、r8、gap 4 | 默认透明 · hover `bg-hover`；两个动作常显；删除走确认弹窗（§5.4） |
| 空会话列表 | 标题 `text-xs`/500 `text-secondary` + 一句因果 `text-xs` `text-tertiary`（定宽 200），gap 2；外层 padding 10/10/0/10，gap 6 | 单态 |
| 快速开始 chip | `bg-input` r8，内边距 5 / 10，`text-xs` `text-secondary` | 单态；点一下填入输入行，不直接发送 |
| 目录表列头 | `text-2xs` `text-tertiary`；「默认」列宽 22，数值列宽 40 / 44、右对齐，数值 `font-mono` `text-xs`（上下文 `text-secondary`、输出上限 `text-tertiary`） | 模型列表；模型下拉展开后同形；模型名宽 120，模型 ID 定宽 173（主表与缺密钥表同宽；行宽 467 恰好占满），行左内边距 8 对齐列头 |
| 空列表块（服务商 / 模型 / 归档） | 标题 `text-md`/500 `text-primary` + 一句因果 `text-xs` `text-tertiary`（定宽换行：服务商 440、模型 300、归档 320），gap 4；弹窗与设置页的空态放在承载列表的卡内 | 入口在头行的主按钮、紧随其后的表单（模型列表为空时添加模型表单默认展开）或侧栏归档动作；归档空态另含 `archive-restore` 18 `text-tertiary` 图标，定宽 320，gap 8 |
| 弹窗标题行 | 标题 `text-lg`/600 + 弹性 + 关闭 28×28 r8（`x` 16 `text-secondary`） | 添加服务商弹窗、设置内容区头行；确认弹窗无关闭图标 |
| 设置导航项 | 内边距 7 / 10，gap 10，r8，图标 14 | 选中 `bg-card` + `text-primary`/500；未选中 `text-secondary` + 图标 `text-tertiary` |
| 设置分组卡 | `bg-card` r10，内边距 14 / 16；卡标题 `text-md`/600 + 下内边距 12；行内边距 10 / 0，gap 16 | 行间 1px `border-subtle`；最后一行不加分隔线 |
| 字段 / 表单 | 标签 `text-xs` `text-tertiary` 在上（gap 4）；控件高 30，`bg-input` r6，内边距 6 / 10，`text-md`（占位 `text-tertiary`）；整行输入随容器拉伸 | 聚焦、禁用、校验失败；带说明的字段在控件下一行放 `text-xs` `text-tertiary` 说明 |
| 状态条 | 窗口级通栏，内边距 6 / 16，gap 12；底 `bg-sidebar` | 单态；可隐藏（§5.4 常规页）；错误时用 `diff-red` 摘要 |
| 终端 rail | 宽 400，`bg-main` r12；头行内边距 8/12；内容区外框 4/12/0/12，内部 `term-bg` r14 内边距 12/16；脚注内边距 8/12/12/12 | 展开 / 关闭；关闭后主卡片恢复 840 消息列；终端区只用 `term-*`；光标 7×13 `term-green` |

### 5.6 设计符号

稿内目前无 symbol：标题栏、侧栏、输入窗口、状态条在各 session 页逐实例复制，设置弹窗壳在各分类页各一份。gax 画布的 `children` 遍历不展开 symbol，抽 symbol 前先补画布的 symbol 展开，否则画布 rail 与 `-export-pages` 渲染为空。符号到源码的落点索引属实现文档，本文件只列符号。

## 6. 文案与语气

### 6.1 禁令

稿与规范不出现 API key、内部凭据或不可公开的环境值；凭据类字段按 §5.4 遮蔽。API key 只从环境变量读取，界面只显示变量名与是否已设置，不在弹窗里填密钥值。其余见设计规则 §6.1。

### 6.2 写法

空态、危险操作、命令与路径、成功与失败反馈的写法遵循以下口径：状态优先、短句、主动语态；对用户说「你」的地方一律省略主语。技术名词保留原文（bash、login shell、profile、rail、PNG、SHA-256）。句式：进行时「正在…」；完成「已<动作> <对象>」；失败「<对象>失败：<原因>」。按钮写结果而不是动作类别。

### 6.3 可公开标识白名单

当前登记 3 项。新增任何真实地址、账号、编号前先登记本表，未登记一律按 §6.1 处理。

| 标识 | 出现位置 | 性质 |
|------|----------|------|
| `https://api.anthropic.com/v1/messages` | §5.4 模型页服务商说明行 / 添加服务商预设 | Anthropic 公开 API 地址 |
| `https://api.deepseek.com` | 同上（`pg-settings-model-nokey`） | DeepSeek 公开 API 地址 |
| `http://localhost:11434/v1` | 同上（`pg-settings-model-nomodels` 的 Ollama） | Ollama 本地默认地址（非公网） |

`~/.gax/provider-profiles.json` 与 `~/.gax` 是本机路径示例，不含凭据；`GAX_API_KEY` 等变量名只是来源标识，不携带值。

### 6.4 产品面语气与关键文案

| 位置 | 文案 |
|------|------|
| 新会话问候 / 说明 | 在 gax 中开始新任务 / gax 在当前工作区读代码、改文件、跑命令，每一步都在对话里可见。 |
| 输入占位 | 向 gax 描述任务，⌘回车 发送；运行中输入会排队为后续消息。 |
| 运行中排队前缀 | 排队一条消息：\<原文\> |
| 上下文悬停 | 上下文 <百分比> 已用 / <已用> / <窗口> tokens / 输入 <N> · 输出 <N> |
| 运行提示 / 停止提示 | 正在生成… / 已停止 |
| 载入提示 | 正在载入会话… |
| 空会话列表 | 还没有会话 / 发送第一条任务后会出现在这里。 |
| 快速开始 | 试试这样问 / 说明当前仓库的模块结构 / 修复当前失败的测试 / 检查没有测试覆盖的改动 |
| 标题栏标签页工具提示 | 关闭会话（`x` 图标按钮，稿内不画） |
| 侧栏工作区动作提示 | 新会话 ⌘⇧N / 移除工作区 / 新增工作区 / 归档会话 |
| 状态条 | `<路径> · <分支>` / `gax 0.1.0`；运行失败摘要「运行失败：<原因>」 |
| 终端 rail | 标题「终端」；说明 chip「login shell」；脚注「bash · 80×24 · cwd <路径>」+「⌘T」 |
| 状态 chip | 运行中 / 完成 / 失败 / 已中断 / 默认 |
| 密钥状态 chip | 已设置 / 缺密钥 / 无需密钥 |
| 错误卡 | 运行失败 / 重试；原因行给出接口、状态码、重试次数与结果 |
| 设置导航 | 应用：常规 / 模型 / 终端 / 快捷键；系统：会话 / 关于；品牌行「设置」 |
| 设置 · 常规 | 界面：主题 / 界面字号 / 状态条；主题说明「跟随系统，或固定为深色 / 浅色。」，字号说明「界面文字按比例缩放，终端与代码块同比例跟随。」，状态条说明「在窗口底部显示工作区路径、分支与版本。」；工作区：数据目录 /「会话、profiles、检查点与 ssh-hosts.json 的存放位置。」 |
| 设置 · 终端 | 字体 / 字号 / 回滚行数；说明「未安装时回退系统等宽字体。」/「终端 rail 与输出块共用。」/「超出后最早的输出被丢弃。」 |
| 设置 · 快捷键 | 新会话 / 命令面板 / 终端 rail 开关 / 发送 / 关闭最上层弹层 / 面板内移动与执行；说明「非 macOS 平台把 ⌘ 换成 Ctrl。快捷键暂不可自定义。」 |
| 设置 · 模型 | 添加服务商；展开行内操作提示「测试连接」「编辑」「删除」；模型数「N 个模型」；密钥行「API 密钥」+ 变量名；模型表「模型」「添加模型」/「收起」、「默认」「模型」「上下文」「输出上限」；表单「上下文窗口」「输出上限」「取消」「添加」 |
| 模型密钥提示 | 设置这个环境变量后重启 gax，模型才可用。 |
| 添加模型的输入提示 | 选择或输入模型 ID / 填入供应商文档里的模型 ID |
| 空模型列表 | 还没有添加 <服务商> 模型 / 填入模型 ID 后点「添加」，它会出现在这里。 |
| 测试连接 | 正在测试… / 连接正常 / 连接失败：<原因>；密钥未设置时显示「缺密钥」提示；无模型时禁用 |
| 空服务商列表 | 还没有添加服务商 / 点「添加服务商」选一个内建服务商，或填自定义地址；添加后在这里为它添加模型。 |
| 添加服务商弹窗 | 添加服务商 / 编辑服务商；说明「密钥不在这里填写，只填读取它的环境变量名。」；字段：服务商（提示「内建服务商会预填下面的字段」）/ 名称（选预设预填，自定义占位「我的服务商」）/ 接口类型（自定义可选 OpenAI 兼容 / Anthropic；内建预设只读锁定）/ Endpoint（占位「填服务商文档里的 API 地址」）/ 密钥环境变量（说明「密钥从这个环境变量读取，不保存到 gax。」）；取消 / 添加 / 保存 |
| 预设分组与选项 | 自定义；官方 API：Anthropic / OpenAI / Google Gemini / DeepSeek / 智谱 GLM / Kimi / MiniMax；网关：OpenCode Go / Command Code / OrcaRouter；本地：Ollama；离线：Demo |
| 添加服务商校验 | 名称不能为空；Endpoint 需为 http:// 或 https:// 地址；密钥环境变量需为合法变量名；校验失败在字段下显示，不关闭弹窗 |
| 移除服务商确认 | 标题「移除服务商「<名称>」？」；说明「只从 gax 移除 <名称> 和它的 N 个模型，不影响服务商那边的账号。移除后这些模型不再出现在模型列表里；默认模型在它名下时会自动切到下一个启用的模型。之后要用，重新添加服务商即可。」；取消 / 移除服务商 |
| 移除模型确认 | 标题「移除模型「<名称>」？」；说明「只从 gax 移除 <服务商> 的模型 <模型 ID>，不影响服务商那边的账号；默认模型在它名下时会自动切到下一个可用模型。」；取消 / 移除模型 |
| 设置读取失败 | 「provider-profiles.json 无法解析，已拒绝读取：<原因>。」/「列表不会回退为空，添加服务商在修复前不可用。」/ 重试；修复指引「修复或移除这个文件后点「重试」：」/ `~/.gax/provider-profiles.json` /「损坏时不会覆盖原文件。」 |
| 已归档的会话 | 标题「已归档的会话」+ 总数「N 个」；组头工作区名 / 路径 /「N 个」；会话行 = 标题 +「YYYY/MM/DD · N 条消息」（无消息只写日期）+ 恢复 / 删除；说明「已归档的会话不会自动删除。删除后不可恢复，相关 artifact 会被清理。」 |
| 空已归档会话 | 还没有已归档的会话 / 在侧栏会话行上点「归档会话」，归档后的会话会出现在这里，可恢复或删除。 |
| 彻底删除会话确认 | 标题「彻底删除会话「<标题>」？」；说明「只从本机彻底删除这条归档会话及其消息，不影响工作区里的文件。删除后不可恢复，相关 artifact 会被清理。」；取消 / 彻底删除 |
| 设置 · 关于 | 运行环境：Viva / Go / 数据目录；致谢：终端引擎 / 画布字体；说明「窗口与自绘界面。」/「构建工具链。」/「internal/term 移植自 motty。」/「设计稿导出用的内嵌子集。」 |

## 7. 无障碍与响应式

### 7.1 共同底线

状态不只靠颜色、焦点环不被裁切、交互元素可 Tab 到达、Esc 关闭弹层、无页面级横向溢出。

### 7.2 产品面规格

| 项 | 要求 |
|----|------|
| 设计视口 | 1180×780 |
| 最小支持宽度 | 800×600；低于时窗口不再缩小（不支持更窄，不横向滚动） |
| 断点 | ≥ 1180：侧栏 264、消息列与输入窗口 840、rail 400。960–1179：消息列与输入窗口随主卡片伸缩，rail 360。开启 rail 且窗口宽 < 1130（主卡片将不足 444）：侧栏自动折叠。800–959：侧栏默认折叠 |
| rail 宽度 | 默认 400，最小 300，最大 420，不超过内容区 40% |
| 最小可点区域 | 图标按钮 28×28；发送按钮 30×30；开关 36×20；行高 ≥ 28；chip 不可点；裸图标动作（会话标签页 `x` 12、工作区行 `message-square-plus` / `trash` 13、会话行 `archive` 13、分组标签 `square-plus` 15）稿内只画图标本体，命中区 28×28 透明；模型 / 供应商行内操作 28×28 |
| 焦点环 | 2px `text-secondary`，外偏移 2，跟随控件圆角；仅键盘焦点呈现 |
| 溢出策略 | 页面级禁止；消息列、会话列表、终端内容区、设置内容区各自内滚动；单行路径与命令省略号；模型名 / 模型 ID 与 Endpoint / 错误原因按定宽换行 |
| 移动端 | 不适用（桌面单窗口） |
| 快捷键 | ⌘⇧N 新会话 · ⌘K 命令面板 · ⌘T 终端 rail 开关 · ⌘回车 发送 · Esc 关闭最上层弹层 · ↑ ↓ Enter 在面板内导航执行；非 macOS 平台 ⌘ 换 Ctrl；暂不可自定义 |
| 最小字号 | 正文与控件 13（`text-md`）；说明与元信息 11（`text-xs`）；10（`text-2xs`）仅限 chip 与等宽百分比 |
| 对比度 | 文字与其底 ≥ 4.5:1（WCAG AA；10–13px 均按普通文本计），图标与控件边界 ≥ 3:1；soft 底按实际所在表面合成后计算（卡面上叠 `bg-card`，侧栏行与侧栏 chip 叠 `bg-sidebar`）。新组合入稿前按此门槛计算并记录 |

## 8. 变更治理与视觉验收

### 8.1 改稿流程与新增页面

改稿 → 回写本文件 → 实现对齐 → 视觉验收 → 行为有变则同步行为契约与实现文档。

新增页面：落在既有分组（`session` / `rail` / `settings-general` / `settings-model` / `settings-other`，见 §5.1）；复用 §4 token 与 §5.5 组件几何；补齐空 / 加载 / 错误三态；在 §5.1 登记并在文首更新页数。实现侧：语义色、状态色、间距档、圆角与正文字号必须取 §4 token，不在组件上写死颜色；改弹层、表单、状态 chip 时回到 §5.4、§5.5 对照。

### 8.2 视觉验收口径

- 对照对象是本文件与稿件 `.pen/gax.ax`，不是实现现状。
- 视口清单：1180×780（设计视口，当前稿全部页面）；明暗两主题各验一遍（亮色可用 `-export-theme light` 导出）。
- 页面清单：§5.1 全部 21 页；`pg-settings-light` 验证亮色对等；`pg-rail` 验证 rail 展开与主卡片收窄。
- gax 是 Viva 原生窗口，不是浏览器：验收在真实窗口截图上执行，稿侧用 `-export-pages` 导出同视口 PNG 并排比对。
- 无窗口环境时标「未完成并说明阻塞」，不得以源码检查冒充截图验收；证据按四态 `通过` / `失败` / `未执行` / `不可验证` 记录。
- 视觉验收不替代行为契约的测试。

### 8.3 设计缺口台账

稿件、实现与本文件的差异集中记录在项目缺口台账（若项目维护）；修复一条、更新一条；裁决为长期规则的内容回写本文件，台账只留指向。

## 9. 评审清单

- [ ] 任务按 §0.1 读取了最小章节集合，未预读无关章节。
- [ ] 改稿已回写本文件；新增规则在稿中有落点，否则已进缺口台账。
- [ ] 新增 / 变更 token 遵循「稿 → 本文件 → 实现」顺序；§4 标题的数量与分项计数已带日期对账。
- [ ] 新增页面落在既有分组，补齐空 / 加载 / 错误三态，并登记 §5.1。
- [ ] 弹层宽度落在 400 / 480 / 760 三档内。
- [ ] 领域判定只引用行为契约，未复制判定正文。
- [ ] 每个状态在 §3.3 与 §5.5 中有表达，且不只用颜色传达。
- [ ] 焦点环、键盘路径、最小可点区域与最小支持宽度未被改动，或已同步 §7.2。
- [ ] 文案无真实凭据；新增公开标识已登记 §6.3。
- [ ] 规范与稿件、实现的差异已记入缺口台账并带状态与证据。
- [ ] 视觉验收已在真实窗口按视口清单执行，或已标记未完成并说明阻塞。
