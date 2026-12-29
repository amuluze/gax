# gax 架构图 v2.3（精简核心）

> 图形索引 · 2026-12-29（v2.3 同步 v4.3 / v2.3 修订）。依据 [架构设计 v4.3](architecture.md)、[Go 内核设计 v2.3](go-kernel.md) 与 [实现批次拆分 v2.3](batches.md) 整理，不新增行为裁决；与正文冲突时以架构正文为准。v2.3 只改 §1 依赖图：拆分 `internal/shell` 与 `internal/jobs` 节点，补 `agent → internal/tools → internal/shell`（见 go-kernel §8.2 G27）。

## 1. 分层、依赖与构建隔离

实线为允许的导入/装配方向，虚线为接口实现或扩展注入。`sdk/message` 作为共享值类型被各公开包依赖，图中省略这些边。

```mermaid
flowchart TB
    subgraph HOST["宿主入口"]
        VIVA["cmd/gax -tags desktop<br/>internal/ui + Viva 窗口"]
        TERM["internal/term<br/>用户 PTY + 纯 Go 屏幕仿真"]
        CLI["cmd/gax 默认构建<br/>Headless CLI（print / chat）"]
    end

    subgraph PUB["公开 sdk 层"]
        ROOT["sdk<br/>New / Runtime.Open / 扩展注入"]
        SES["sdk/session<br/>Control · Tree · Observer<br/>Config · History · Jobs"]
        MOD["sdk/model<br/>Provider · Request · AuthResolver"]
        TOOL["sdk/tool<br/>Registration · Tool"]
        EXT["sdk/extension<br/>Command · SkillSource · Hooks"]
        JRN["sdk/journal<br/>Store · MetaStore · BlobStore"]
    end

    subgraph KER["internal/ 内核（不依赖 Viva）"]
        COD["internal/coding<br/>会话协调者 C"]
        AG["internal/agent<br/>主 Loop L"]
        AI["internal/ai<br/>预算与退避"]
        HIST["internal/history<br/>树索引 · 切点 · 模型投影"]
        COMP["internal/compact<br/>最小压缩"]
        PROM["internal/prompt<br/>请求快照"]
        TOOLS["internal/tools<br/>内置工具与审批"]
        SH["internal/shell<br/>Agent 持久 Shell"]
        JOBS["internal/jobs<br/>后台 Shell 作业"]
        ST["internal/store<br/>JSONL / Meta / Blob 文件实现"]
        PROV["internal/providers<br/>Anthropic / OpenAI 兼容 / demo 适配器"]
    end

    VIVA --> ROOT
    VIVA --> TERM
    CLI --> ROOT
    ROOT --> COD
    ROOT --> ST
    ROOT --> TOOLS
    ROOT --> SH
    ROOT --> JOBS
    ROOT --> PROV
    ROOT -. 注入接口 .-> SES

    COD -. 实现 .-> SES
    COD --> AG
    COD --> HIST
    COD --> COMP
    COD --> JOBS
    AG --> PROM
    AG --> AI
    AG --> TOOL
    AG --> TOOLS
    TOOLS --> SH
    AI --> MOD
    HIST --> JRN
    COMP --> AI

    ST -. 实现 .-> JRN
    TOOLS -. 实现 .-> TOOL
    PROV -. 实现 .-> MOD
```

约束：

- `Viva` 只出现在 `-tags desktop` 构建分支；默认构建 `go list -deps` 不含 Viva、`internal/ui` 与用户 PTY 视图。
- 用户终端（`VIVA + TERM`）与 Agent Shell（`SH`）各自独立进程，互不读写对方屏幕或 stdin。
- `agent` 不导入 `history`、`store`、`config`、`coding`，只通过端口函数与 `coding` 交接；`internal/tools`、`internal/shell`、`internal/jobs`、`internal/compact`、`internal/ai`、`internal/providers` 均由 `sdk` 构造并注入，`agent` 持注入的 `internal/tools` 实例（`bash` 工具经 `Registration.New(sessionID)` 取本会话 Shell，故依赖边是 `agent → internal/tools → internal/shell`），`coding` 持 `internal/jobs` 实例。
- `history` 只经 `sdk/journal` 端口落盘、`ai` 只经 `sdk/model` 端口出网；`internal/store` 与 `internal/providers` 仅由 `sdk` 装配根构造并注入，内核包不直接依赖。
- `internal/prompt` 是纯函数库（系统提示块组装、工具 Schema 投影、Skill 索引渲染），由 `agent` 在工作 goroutine 调用；`coding` 不依赖它。

## 2. 进程内扩展端口与后期扩展挂点

所有扩展都是普通 Go 接口实现，通过 `sdk.Options` 在 `sdk.New` 时注入。

```mermaid
flowchart LR
    subgraph EXT4["四类进程内扩展端口"]
        T["tool.Registration<br/>自定义工具"]
        P["model.Provider<br/>自定义模型协议"]
        C["extension.Command / SkillSource<br/>本地命令与技能"]
        H["extension.Hooks<br/>BeforeRequest / AfterTool / OnEvent"]
    end

    REG["Runtime 只读注册快照<br/>同名冲突报错 · Open 绑定版本"]
    LOOP["统一执行内核<br/>审批 → 调度 → 执行 → 证据落盘"]
    HOOKS["Hook 运行器<br/>Loop/worker 执行 · 超时/panic 隔离<br/>OnEvent 有界异步队列"]

    T --> REG --> LOOP
    P --> REG
    C --> REG
    H --> HOOKS --> LOOP

    subgraph FUT["后期适配器（不改内核，不在核心批次内）"]
        MCP["MCP 适配器<br/>远端 tool → tool.Registration"]
        SUB["子代理 task 工具<br/>内部调用 Runtime.Open 子会话"]
        OAUTH["OAuth 凭据<br/>实现 model.AuthResolver"]
        MODE["Plan 等模式扩展<br/>BeforeRequest + Selection"]
        RPC["RPC 适配器<br/>包装 session.Session 窄接口"]
    end

    MCP --> T
    SUB --> T
    OAUTH --> P
    MODE --> H
    RPC -. 仅调用公开接口 .-> LOOP
```

## 3. 会话执行闭环与汇合协议

```mermaid
flowchart TB
    U["宿主 Submit / Abort / Respond / Config"] --> C["协调者 C（goroutine 唯一写者）<br/>信箱 + 优先控制槽"]
    C -->|"认领票据 claimID（未写历史）"| L["主 Loop L（goroutine 唯一执行者）<br/>askCoordinator：容量1 replyCh + ctx.Done"]
    L -->|"request 构建（不持 C 锁）<br/>BeforeRequest Hook（超时隔离）"| V{"发送前向 C 复核<br/>pathEpoch / 代次有效？"}
    V -- "失效：同一 claimID 重准备" --> L
    V -- "通过：提交认领组到历史并确认" --> C
    C -->|"追加用户消息（推进叶）"| W["日志写者 W<br/>Append / Sync / Replace 条件写"]
    L --> M["Provider.Generate<br/>Thinking · MaxAttempts 预算 · Opaque 重编码"]
    M --> F{"Final.Stop"}
    F -- "工具调用" --> T["工具批次<br/>建槽落盘助手消息 → 审批/依赖（不占名额）<br/>→ 有界并发执行"]
    T --> D["每个槽终结：立即落盘 toolResult 证据<br/>（含 batchId/ordinal）+ 更新 UI 卡"]
    D --> B{"边界取 Steer<br/>向 C 申请认领"}
    B -- "有 Steer：合并进下一 Turn" --> L
    B -- "无 Steer 且可让出" --> Y["L 报告让出原因"]
    F -- "自然结束 / 失败 / 取消" --> Y
    Y --> C
    C --> J{"裁决：还有 Steer / 后续工作 / 等待的后台作业？"}
    J -- "有待投递或续跑" --> L
    J -- "有后台作业未完成（Run 未停止）" --> WA["Run 置 waiting<br/>等去重作业结果唤醒 / 新 Steer 到达即重启 L"]
    WA --> J
    J -- "无后续" --> E["C 发布唯一 RunResult 终态<br/>静稳后发 EventSettled"]

    AB["Abort（任意宿主 goroutine）"] -->|"1. 立即 CancelFunc 止血<br/>2. 优先控制槽投 abortCmd"| C
```

硬约束：

- C 永不调用 Hook、模型 I/O、工具或同步等磁盘 fsync；C 回复 `replyCh` 容量恒为 1，写回永不阻塞。
- L 因取消提前离开 `askCoordinator` 时异步投递 `releaseClaim` 给 C 幂等回收票据；`commit` 携带预分配 `EntryID` 防重包重复写入。
- 公开 `Snapshot.State` 只有 `idle / running / waiting / stopping / closed` 五态；最近一次结果读 `Snapshot.LastRun`（`completed / failed / stopped`），切换视图重抓快照不会丢失「已完成/失败/已停止」区分。
- C→L 通知走非阻塞覆盖写通道（容量 1 + 单调 `notifyGen`），停止信号走独立 channel；C 写通知永不阻塞。
- L 在一次 Run 内常驻；Run 终结或让出进入 `waiting` 时退出并报告 `LoopExit{reason, turn}`，由 C 重启新 L（传入 `RunID`、Turn 起点与已确认消息引用）。

## 4. 输入与停止取回状态

```mermaid
stateDiagram-v2
    [*] --> queued: Submit(Steer) 回执 Queued
    queued --> claimed: C 在安全边界签发票据 claimID
    claimed --> queued: 构建代次失效重准备（沿用同一 claimID）
    claimed --> committed: 复核通过并写入历史 → Delivered
    claimed --> staged: Abort(Interrupt) 释放未提交认领
    claimed --> restored: Abort(Withdraw) 释放并返回 Restored
    queued --> staged: Abort(Interrupt) 未投递转暂存
    queued --> restored: Abort(Withdraw) 取回到草稿（调用方合并）
    queued --> [*]: Inbox.CancelInput(toStaged=false) 直接移除
    staged --> restored: Inbox.RemoveStaged 后取回到草稿 / 新 PromptID 重发（原子移除暂存项）
    committed --> [*]
    staged --> [*]: 用户在暂存列表移除
    restored --> [*]: 以新 PromptID 再次 Submit（不复用旧 ID）
```

- 已写入历史的认领组（`committed`）不再退回，不伪造撤回。
- 草稿输入框与 `staged` 暂存是两个独立容器：停止后草稿不被覆盖；`Withdraw` 返回的 `Restored` 若遇到非空草稿，由界面提供暂存或合并确认，不静默覆盖用户新打字。
- `Inbox.CancelInput` 只作用于**未认领** Steer（`toStaged` 决定转暂存或直接移除）；已认领未提交项只能靠 `Abort(Withdraw)` 释放。`Inbox.SaveDraft` 持久化草稿并返回新修订，`Submit` 只清除已提交版本的草稿；`Submit(Continue=true)` 是不追加用户消息的续跑入口。

## 5. 工具批次、证据落盘与模型投影

```mermaid
flowchart LR
    A["助手消息含 Call 列表（ordinal 0..N-1）<br/>先落盘该助手消息 + batchId"] --> B["建槽：声明 ordinal、Effect、Resources<br/>资源键冲突/自定义 Depender 建前序"]
    B --> C["执行：<br/>UI 卡按真实完成先后更新"]
    C --> D1["B 先完成 → 立即 Append toolResult(ordinal=1)"]
    D1 --> E1["磁盘顺序＝真实完成顺序（不保证相邻）<br/>parentID 一律接当前叶；崩溃时 B 真实结果已在盘上"]
    C --> D2["A 后完成 → 立即 Append toolResult(ordinal=0)"]
    D2 --> E1
    E1 --> P["模型投影纯函数：<br/>先剔除 meta_change / exec_start / 非 modelVisible note / 旁路<br/>再按 batchId 归组 + ordinal 升序重排"]
    P --> M["Request.History：严格 A→B→C 声明序<br/>全部配对、无悬空 Call"]
```

## 6. 持久化与重开拓扑

```mermaid
flowchart TB
    C["协调者 C<br/>Revision · Seq · 内存叶"] -->|"有序写队列（8MiB 背压暂停新副作用，不堵控制）"| W["日志串行写者 W<br/>独占 fd / Offset / .lease 文件锁"]
    W --> S["journal.Store<br/>history.jsonl<br/>Append vs Sync 分离 · Replace 换 Generation"]
    C -->|"确认对应位置 Sync 后 CAS 写元数据"| M["journal.MetaStore<br/>state.json：leafID（权威）+ position · 归档 · 草稿 · 暂存 · cwd/title/entryCount/createdAt"]
    T["工具/附件生产者"] -->|"先发布内容（SHA-256 临时文件+rename）"| B["journal.BlobStore<br/>blobs/<sha256> 不可变对象"]
    B -->|"引用 Blob.ID"| W

    S --> R["重开校验与一次性修复"]
    M --> R
    R --> R1["1. 校验 Header/父链/重复 ID/完整行末，保留损坏原件，只读预览到最后可验证点"]
    R --> R2["2. 以 state.json 的 leafID 为权威恢复选叶（空根特判），position 只界定已验证前缀；失效才回退重演 advance=true 并提示"]
    R --> R3["3. 仅可写 Acquire 且确认独占租约后：脏尾先备份 history.corrupt-<ts>.jsonl 并截断到最后一个完整 LF，再单次 Replace 原子补齐缺失 toolResult(synthetic)<br/>新 Generation + 新选叶位置同文件生效 → 第二次打开不重复补写"]
```

- 精简核心不使用 SQLite 作为会话存储、选叶或归档前置；会话列表通过 `MetaStore.ListMeta` 读取 `state.json` 元数据。
- 水位 `Synced ≤ Written ≤ Revision` 是逻辑修订号账本，与 `journal.Position.Offset` 字节偏移分开维护。
- 会话目录扁平化为 `~/.gax/sessions/<session-id>/`（无工作区维度），`Meta.CWD` 记录工作区；`BlobStore` 按会话隔离，删除会话即删除其 `blobs/`，无需引用计数回收。
- 修复前若尾部有截断脏行，先复制为 `history.corrupt-<ts>.jsonl` 留证并截断到最后一个已验证完整 LF 偏移；只读预览不动原文件。
