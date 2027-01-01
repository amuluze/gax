# gax 验收证据矩阵 v1.1（K01–K63 / S1–S12）

> 修订：v1.1（2027-01-01）矩阵覆盖修复：9 项已存在编号测试由漏记升 `部分`，另补 5 项已存在编号测试的证据引用；汇总改为 3 / 30 / 9 / 0 / 34；doccheck `checkAcceptanceMatrix` 同步升级为覆盖守卫。
> 修订：v1.0（2027-01-01）首版。由批次台账证据行与仓库内按编号命名的测试机械推导，doccheck `checkAcceptanceMatrix` 校验编号全覆盖、状态词表、`通过` / `部分` 行引用的测试必须存在、汇总计数与表一致。本文件只记证据状态，不改条款。

## 1. 口径

- 编号定义见 [Go 内核设计 §8.1](go-kernel.md) 与 [架构设计 §9.2](architecture.md)。
- `通过`：`batches.md` §3.3.3 有以该编号命名的证据行且结果为通过。
- `部分`：仓库内有以该编号命名的 `Test*`（2027-01-01 全量 `-race` 运行通过），但台账无该编号的通过证据行，或 `batches.md` §3.3.4 第 5 条登记其全排列录制未执行；只证明条款子集有可重放证据。
- `未执行`：`batches.md` §3.3.4 第 5 条登记为全排列未执行，且仓库内无以该编号命名的测试。
- `不可验证`：需付费公网模型或真机人工交互才能取得证据（本版无）。
- `未登记`：台账无该编号的证据行，仓库内也无以该编号命名的测试；需人工把描述性命名的测试映射到条款后定级，不代表已确认未执行。
- 门禁覆盖：仓库内任何名字含该编号（`Kxx` / `Sxx`）的 `Test*` 必须被对应行证据引用；该行状态不得为 `未执行` / `未登记`；`部分` 行还须至少引用一个按该编号命名的测试。
- 改状态必须同时补证据（测试或台账行）：没有测试引用的 `通过` / `部分` 行会被门禁拒绝。

## 2. 汇总

汇总（2027-01-01）：通过 3 / 部分 30 / 未执行 9 / 不可验证 0 / 未登记 34

## 3. 矩阵

| 编号 | 状态 | 证据（按编号命名的测试） | 说明 |
|---|---|---|---|
| K01 | 未登记 | — | 接纳与取消幂等：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K02 | 未登记 | — | 认领撤回与汇合无死锁：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K03 | 部分 | `TestK03ConcurrentBatchOutOfOrderAndDeclarationProjection`（`sdk/tool_builtin_test.go`） | 工具批次乱序与证据落盘：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K04 | 未登记 | — | 后台 Shell 唤醒与双 Shell 隔离：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K05 | 未登记 | — | 视图快照、环溢出与 Hook 隔离：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K06 | 部分 | `TestFileK06NavigateTimeoutFailureAndCloseRace`（`sdk/file_k06_test.go`） | 树与存储一致性：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K07 | 未登记 | — | 释放与扩展权限边界：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K08 | 通过 | `TestOfflineDemoNeverReadsProjectConfig`、`TestFileRebindConfigFailureAndExportModes`（`sdk/controls_test.go`、`sdk/file_lifecycle_test.go`） | 会话目录、配置信任与资源发现：台账 `batches.md` §3.3.3 有按编号通过证据行 |
| K09 | 未登记 | — | 写前版本复核与编辑协议：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K10 | 未登记 | — | 模型目录 `Catalog` 与连接测试（G30）：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K11 | 部分 | `TestFileEmptyRootNavigateK11`（`sdk/file_k06_test.go`） | 空根不回弹：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K12 | 部分 | `TestFileK12PathClosureAndProjectionOrder`（`sdk/file_k06_test.go`） | 路径闭合：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K13 | 未登记 | — | 定向停止：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K14 | 未登记 | — | 未读认领：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K15 | 未登记 | — | 取回交接：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K16 | 未登记 | — | 元数据重算：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K17 | 未登记 | — | 仅用 SDK 恢复：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K18 | 通过 | `TestDesktopFullLoopWithTester`、`TestK18GapDirect`、`TestK18Stream10Approval11Stream12BarrierAndPostOrder`（`internal/ui/delivery_test.go`、`internal/ui/desktop_tester_test.go`） | 跨边界合并：台账 `batches.md` §3.3.3 有按编号通过证据行 |
| K19 | 部分 | `TestOldRunBackgroundJobSideNoteK19`（`sdk/tool_late_and_k19_test.go`） | 跨 Run 的旧作业：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K20 | 未登记 | — | 删除影响确认：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K21 | 部分 | `TestK21SyncBarriersGateToolExecutionAndNextGenerate`（`sdk/tool_builtin_test.go`） | 执行与刷盘：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K22 | 未登记 | — | 跨文件中断：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K23 | 部分 | `TestK23StopLengthWholeBatchRejectedOverRealOpenAI`（`sdk/model_1e_test.go`） | 截断工具批次：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K24 | 未登记 | — | 失效工作区：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K25 | 部分 | `TestK25AttachmentReaderScopeLeakAndExpiry`（`sdk/model_recovery_1e_test.go`）、`TestImagesK25K56BothAdapters`（`internal/providers/providers_1e_test.go`） | 多模态能力：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K26 | 未登记 | — | 工作区互斥：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K27 | 未登记 | — | 输出归属：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K28 | 未登记 | — | 稳定分页：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K29 | 未登记 | — | 资源与身份：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K30 | 部分 | `TestServiceApprovalAndParallelExecutionK30`（`sdk/tool_jobs_test.go`） | 服务与有限任务：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K31 | 未执行 | — | 重开同步：`batches.md` §3.3.4 第 5 条：窗口逐项录制全排列未执行；无按编号测试 |
| K32 | 未执行 | — | 崩溃交接：`batches.md` §3.3.4 第 5 条：窗口逐项录制全排列未执行；无按编号测试 |
| K33 | 部分 | `TestJobResultNotConsumedOnProviderFailureK33`（`sdk/tool_late_and_k19_test.go`） | 作业实际消费：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K34 | 未执行 | — | 绑定与策略：`batches.md` §3.3.4 第 5 条：窗口逐项录制全排列未执行；无按编号测试 |
| K35 | 部分 | `TestK35CompactionIdentityMutexCancelTimeoutAndClose`、`TestK35WaitingSessionRejectsManualCompact`（`sdk/compact_1e_test.go`） | 压缩身份：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K36 | 部分 | `TestK36OpenAIRetryThenSuccessAndBackoffTargetChangeStops`、`TestK36OverflowCompactionOnceAndStopsSecondOverflow`、`TestK36RetryAfterAndUsage`（`internal/ai/retry_test.go`、`sdk/model_1e_test.go`） | 可重放与次数：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K37 | 部分 | `TestK37CustomProtocolAndSnakeCaseModelsFile`（`sdk/model_1e_test.go`） | 协议工厂：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K38 | 部分 | `TestK38BlockVersionDedupForeignViewAndFailedStreamsLifecycle`（`internal/ui/session_model_test.go`） | 观察切面：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K39 | 未执行 | — | 核实证据：`batches.md` §3.3.4 第 5 条：窗口逐项录制全排列未执行；无按编号测试 |
| K40 | 未执行 | — | 删除与只读：`batches.md` §3.3.4 第 5 条：窗口逐项录制全排列未执行；无按编号测试 |
| K41 | 未执行 | — | 孤儿回收：`batches.md` §3.3.4 第 5 条：窗口逐项录制全排列未执行；无按编号测试 |
| K42 | 部分 | `TestK42RetryBudgetCountsFailedAttemptUsage`、`TestK42RetryBudgetStillAllowsRetriesWithinBudget`（`internal/coding/budget_attempt_usage_test.go`） | Run 上限：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K43 | 部分 | `TestK43CatalogTargetConfirmationAndEndpointChangeAnthropicE2E`、`TestK43EnvScrubAndK52WriteIntentEvidenceSurviveCollect`（`sdk/model_1e_test.go`、`sdk/tool_env_intent_test.go`） | 信任目标：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K44 | 部分 | `TestK44ReferenceHoldsSubsequentApprovalAtBarrier`（`internal/ui/session_model_test.go`）、`TestInputCapacityK44`（`internal/coding/steer_test.go`） | 消息容量：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K45 | 部分 | `TestK45HotTicketEvictionKeepsExactColdIdempotency`（`sdk/extension_lifecycle_1f_test.go`） | 缓存与资源：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K46 | 未登记 | — | CLI 闭环：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K47 | 未登记 | — | 事件证据：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| K48 | 部分 | `TestK48BorrowedAndFactoryDescriptorMismatchRejected`、`TestK48MismatchedBorrowedCatalogBindingNeverSends`（`internal/catalog/catalog_test.go`、`sdk/matrix_k48_test.go`） | 实际绑定：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K49 | 部分 | `TestK49ConversionFailureRecoveredOnReopen`（`internal/coding/matrix_k49_test.go`） | 接纳中停止：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K50 | 部分 | `TestK50BlobPutFailuresLeaveNoPublishedReferenceAndRetry`（`internal/store/matrix_k50_test.go`） | 引用耐久：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K51 | 部分 | `TestK51AbruptChildHelper`、`TestK51RealHostDeathJobUnknownBlocksUntilResolve`（`sdk/tool_crash_k51_test.go`）、`TestJobUnknownRecoveryAndOfflineResolveK51`（`sdk/tool_jobs_test.go`） | 失联进程：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K52 | 部分 | `TestK52BeforeRenameAndPublishFailure`（`internal/tools/builtin_files_test.go`）、`TestK43EnvScrubAndK52WriteIntentEvidenceSurviveCollect`（`sdk/tool_env_intent_test.go`） | 非协作写者：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K53 | 部分 | `TestFileNavigateDraftChoicesK53`（`sdk/file_session_test.go`） | 切叶与草稿：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K54 | 部分 | `TestCommandNextPromptHandoffAndStaleStagingK54`（`sdk/extension_1f_test.go`） | 异步命令来源：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K55 | 部分 | `TestK55IndependentSummaryTargetRequiresOwnConfirmation`、`TestK55K83CumulativeSummaryProjectionAndReload`（`sdk/compact_1e_test.go`） | 摘要继承：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K56 | 部分 | `TestK56ToolImageEncodedByBothAdaptersViaSession`（`sdk/model_1e_test.go`）、`TestImagesK25K56BothAdapters`（`internal/providers/providers_1e_test.go`） | 工具图片：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K57 | 部分 | `TestK57FenceClearFailureReopensFailClosed`、`TestK57LateEnableCannotOverrideQueuedRevocation`（`internal/coding/matrix_k57_test.go`） | 撤权失败：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K58 | 部分 | `TestLateEvidenceAndVerificationK58`（`sdk/tool_late_and_k19_test.go`） | 迟到证据：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K59 | 未执行 | — | 跨端口发布：`batches.md` §3.3.4 第 5 条：窗口逐项录制全排列未执行；无按编号测试 |
| K60 | 未执行 | — | 只读交错：`batches.md` §3.3.4 第 5 条：窗口逐项录制全排列未执行；无按编号测试 |
| K61 | 部分 | `TestK61JobOutputContinuationTruncatedAndApprovalRequestID`（`internal/ui/session_model_test.go`） | 定向回读：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K62 | 未执行 | — | 保存与救援：`batches.md` §3.3.4 第 5 条：窗口逐项录制全排列未执行；无按编号测试 |
| K63 | 未登记 | — | 纯内存装配：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| S1 | 未登记 | — | 空闲 Prompt 与运行中 Steer：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| S2 | 未登记 | — | 停止取回与认领竞态：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| S3 | 未登记 | — | 审批与迟到应答：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| S4 | 未登记 | — | 工具乱序完成、崩溃与顺序投影：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| S5a | 未登记 | — | 写后断流与重试停止：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| S5b | 未登记 | — | 输出截断与半截工具调用：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| S6 | 未登记 | — | 最小压缩与上下文切换模型：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| S7 | 未登记 | — | 会话树 Navigate / Branch / Fork：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| S8 | 未登记 | — | 双 Shell 独立与后台 Shell 去重：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| S9 | 未登记 | — | 进程内扩展端口隔离与配置信任：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| S10 | 通过 | `TestS10DesktopWorkspaceRepairReopenAndRebind`、`TestS10HeadlessImportGraphAndEntryLayout`（`cmd/gax/cli_test.go`、`internal/ui/s10_desktop_test.go`） | 双入口与导入图门禁：台账 `batches.md` §3.3.3 有按编号通过证据行 |
| S11 | 未登记 | — | 会话目录、配置信任与资源发现：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
| S12 | 未登记 | — | 模型目录管理、配置恢复与连接测试：台账与仓库均无按编号证据；需人工映射描述性命名的测试后定级 |
