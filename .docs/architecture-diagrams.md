# gax 架构图 v1.0

> 设计基线 · 2026-12-28。依据 [架构设计 v3.1](architecture.md)、[Go 内核设计](go-kernel.md) 与 [实现批次拆分](batches.md) 整理。本文件是图形索引，不新增行为裁决；与正文冲突时以架构正文为准。

## 1. 分层与依赖

实线表示允许的导入 / 装配方向，虚线表示端口实现或调用关系。`sdk/message` 被所有公开包共享为值类型，图中省略依赖边。

```mermaid
flowchart TB
    subgraph HOST["宿主入口（只引用公开 sdk 包）"]
        VIVA["desktop / ui<br/>Viva 原生窗口"]
        CLI["cmd/gax<br/>CLI / Print"]
        RPCH["host/rpc · daemon"]
    end

    subgraph SDK["sdk/ 公开层"]
        RUNTIME["sdk 装配根<br/>Runtime.Open"]
        SES["session<br/>Control / Tree / Observer<br/>Config / History / Jobs / Agents"]
        MOD["model<br/>Provider · Request · Error"]
        TOOL["tool<br/>Registration · Tool"]
        JRN["journal<br/>Store · Reader · Writer"]
        MSG["message<br/>Message · Part · Blob"]
    end

    subgraph KERNEL["internal/ 内核"]
        CODING["coding<br/>会话协调者"]
        AGENT["agent<br/>Loop · Turn · 工具批次"]
        AI["ai<br/>流归一 · Attempt 预算"]
        HIST["history<br/>树索引 · 切点 · 投影"]
        PROMPT["prompt<br/>请求快照"]
        POLICY["inputs · modes<br/>recovery · jobs"]
        ADAPT["tools · shell · native<br/>config · discovery · extension · mcp"]
        TASK["task · jobs · collab"]
        STORE["store<br/>JSONL 写者 · 元数据 · Blob"]
    end

    VIVA --> RUNTIME
    CLI --> RUNTIME
    RPCH --> RUNTIME

    RUNTIME --> SES
    RUNTIME --> MOD
    RUNTIME --> TOOL
    RUNTIME --> JRN
    RUNTIME --> CODING
    RUNTIME --> ADAPT
    RUNTIME --> STORE
    RUNTIME --> TASK

    CODING --> AGENT
    CODING --> HIST
    CODING --> PROMPT
    CODING --> POLICY
    CODING -.实现.-> SES

    AGENT --> AI
    AGENT -.调用.-> TOOL
    AI --> MOD

    HIST --> JRN
    STORE -.实现.-> JRN
    ADAPT -.实现.-> TOOL
    ADAPT -.实现.-> MOD
```

约束：

- 主要依赖方向为 `host / desktop → sdk → coding → agent → ai`；`agent` 不认识窗口、历史文件、会话树或具体服务商。
- `coding` 不解析 SSE、编辑补丁或 JSONL 字节；`history` 保存带类型的 Agent 消息，但 `agent` 不依赖 `history`。
- 子代理通过装配层注入的 `Spawn/Control` 窄端口创建完整会话，`task` 不反向导入装配根。
- 无窗口构建的传递导入图不得出现 Viva、窗口绑定与用户 PTY 视图；Agent Shell 自己的 PTY 后端仍可使用。

## 2. 执行闭环

外层决定能否开始或继续，内层决定下一次取消息和交还控制的位置；二者在同一执行者内运行，不争抢同一队列。

```mermaid
flowchart TB
    C["会话协调者<br/>唯一运行状态 writer"]
    P["请求准备<br/>路径修订 + 已认领输入 + 配置/模式代次<br/>+ 模型选择 + 工具注册代次"]
    V{"发送前复核<br/>代次未失效？"}
    R["模型流 Attempt<br/>唯一终结结果"]
    K{"结束原因"}
    T["工具批次<br/>建槽 → 依赖/并发执行 → 连续前缀发布"]
    I{"内层边界<br/>有实时 Steer / 仍有工具后续？"}
    O{"外层边界<br/>onBeforeYield 后检查<br/>Steer → Aside → Follow-up"}
    Y["Loop 退出<br/>返回让出原因与等待源"]
    E["发布唯一 agent_end<br/>静稳后 session_settled"]

    C -->|"接纳输入 / 允许的唤醒"| P
    P --> V
    V -- "失效：沿用同一输入认领重建" --> P
    V -- "有效" --> R
    R --> K
    K -- "工具调用" --> T
    T --> I
    I -- "有内容" --> P
    K -- "自然答复 / 失败 / 停止" --> O
    I -- "无内容" --> O
    O -- "有内容" --> P
    O -- "无内容" --> Y
    Y --> C
    C -->|"计划续跑 / 有唤醒源"| P
    C -->|"无后续工作"| E
```

约束：

- 会话协调者独占运行状态与事件序号；主 Loop 独占当前 Turn / Attempt 与工具槽的连续发布位置。
- 请求构建不持有会话锁；发送前复核失败丢弃准备结果，沿用同一输入认领重新准备。
- 一个 Run 可产生多个 Loop；压缩、重试、后台完成或子代理结果可在同一 Run 打开新 Loop。
- 只有会话协调者能发布 Run 终态；销毁不伪造成功 `agent_end`。

## 3. Run 状态机

```mermaid
stateDiagram-v2
    [*] --> Idle
    Idle --> Running: 输入或允许的唤醒
    Running --> Running: 工具结果或用户补充
    Running --> Continuing: 重试或压缩后续跑
    Running --> Waiting: 让出且存在外部唤醒源
    Continuing --> Running: 续跑
    Waiting --> Running: 投递输入或后台结果
    Running --> Ending: 无续跑与唤醒源
    Running --> Stopping: 用户停止
    Waiting --> Stopping: 用户停止
    Continuing --> Stopping: 用户停止
    Stopping --> Ending: 收口前台工作
    Ending --> Idle: 发出本次运行终态
```

- 每次循环退出先检查 `loopEpoch`，再看续跑计划、排队投递和允许唤醒的作业、子代理或协作消息。
- 仍有后续工作时发 `agent_pause`：`yielded=false` 为内部续跑，`yielded=true` 为已让出，`awaiting=true` 表示只等外部工作。
- 正常情况下只发一次 `agent_end`；`session_settled` 要求无接纳中的输入、可投递消息或计划工作。
- 快照另含 `closed` 状态，表示会话实例已释放；`Close(ctx)` 幂等等待清理，不合成成功终态。

## 4. 工具呈现与批次

工具的四层集合不能混用：

```mermaid
flowchart LR
    CAT["Catalog<br/>可发现定义与来源"] --> REG["Registry<br/>会话实例化"]
    REG --> SEL["Selection<br/>角色/模式/设置/依赖筛选"]
    SEL --> PRES["Presentation<br/>top / command / eval / on-demand"]
    PRES --> EXEC["同一版本工具<br/>同一审批入口"]
```

批次执行分三个时点：

1. **建槽**：按声明顺序一次性建立调用记录、影响分类与前序关系；未知工具不执行并返回错误。
2. **执行**：就绪槽并发执行；依赖未满足、等待审批、等待子调用的槽不占执行名额；只能等待更早项；同一持久 Shell 的状态变更保序。
3. **发布**：实际完成即更新 UI 工具卡，但历史每次只向模型释放从第 0 项起连续就绪的结果，最终模型看到声明顺序。

取消、失败、拒绝和跳过也必须配对为显式结果，不能留下悬空调用或假装执行。可选推测仅用于无不可逆影响、已满足读取权限的工作，不能提前写文件、启动外部作业或发布结果。

## 5. 持久化拓扑

```mermaid
flowchart LR
    COORD["coding 协调者<br/>内存修订 / 事件游标"] -->|"有界写队列，按修订顺序"| WRITER["日志串行写者<br/>独占 fd / 物理偏移 / 写入租约"]
    WRITER --> STORE["sdk/journal.Store 适配器"]
    STORE --> LOG["history.jsonl<br/>树形追加 · generation<br/>原子替换"]
    STORE --> META["state.json / 草稿修订<br/>叶选择 · 归档 · 退回输入"]
    STORE --> BLOB["Artifact / Blob 仓库<br/>先发布内容，再发布引用"]
    LOG -.可选重建.-> IDX["SQLite 派生索引<br/>搜索 / 最近列表"]
```

- 三个位置独立：`Seq` 是观察事件序号，`Revision` 是树与选择的逻辑修订，`Written / Synced` 是发布与持久化水位；满足 `Synced ≤ Written ≤ Revision`。
- 写入者绑定具体租约；每次变更比较预期 `(generation, offset)`；替换必须更新代次，旧写者迟到不能覆盖新写者。
- 先发布附件/Blob 内容，再写引用；损坏行、断链或缺失必需 Blob 时保留原件与首个坏位置，只读展示可验证前缀。
- 重开校验版本、重复 ID、断链、循环与对象引用；恢复只补证据允许的缺失中断工具结果，不自动重放未知副作用。
- SQLite 是可选派生索引，可从日志与元数据重建，不参与决定叶选择、授权或打开会话的前置条件。
