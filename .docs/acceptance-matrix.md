# gax 验收证据矩阵 v1.3（K01–K63 / S1–S12）

> 修订：v1.3（2027-01-01）随架构 v5.0 / 内核 v3.0 拆除显式授权闸门：K57 行证据换为 `TestK57NewSessionDefaultsYoloWithoutAuthorizationGates` / `TestK57ApprovalFloorStillClampsDefault`（撤权测试删除）；K46 行改名 `TestCLIPrintDefaultApprovalAndDenyK46`；K34 / S3 行移除撤权旧测试；矩阵汇总计数不变（3 / 73 / 0 / 0 / 0）。
> 修订：v1.2（2027-01-01）剩余 `未登记` / `未执行` 清零：将仓库既有可重放测试按条款编号映射（新增覆盖守卫强制编号测试被对应行引用），43 项定为 `部分`，汇总改为 3 / 73 / 0 / 0 / 0；`部分` 保留全排列 / 真机验收未执行的裁决，不提升为 `通过`。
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

汇总（2027-01-01）：通过 3 / 部分 73 / 未执行 0 / 不可验证 0 / 未登记 0

## 3. 矩阵

| 编号 | 状态 | 证据（按编号命名的测试） | 说明 |
|---|---|---|---|
| K01 | 部分 | `TestCommandLocalHandlingIdempotencyAndRunningK01S9`（`sdk/extension_1f_test.go`）、`TestOfflineSessionK01S1K47K63`（`sdk/offline_test.go`）、`TestSharedCapacityAndStopK01K29`（`internal/coding/boundary_test.go`）、`TestSteerTurnsAndContinueK01S1`（`internal/coding/steer_test.go`） | 接纳与取消幂等：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K02 | 部分 | `TestClaimBeforeCommitStopRecoversOnceK02K14S2`、`TestStopDuringClaimSyncKeepsSingleHistoryEntryK02K47`、`TestStopFirstPolicyWinsK02S2`（`internal/coding/handoff_test.go`） | 认领撤回与汇合无死锁：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K03 | 部分 | `TestK03ConcurrentBatchOutOfOrderAndDeclarationProjectionS4`（`sdk/tool_builtin_test.go`） | 工具批次乱序与证据落盘：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K04 | 部分 | `TestBashPersistentStateTimeoutHandoffAndWaitingWakeK04S8`（`sdk/tool_jobs_test.go`） | 后台 Shell 唤醒与双 Shell 隔离：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K05 | 部分 | `TestEventLogReplayAndLiveK05`、`TestEventLogSizeAndReferenceK05`（`internal/coding/events_test.go`）、`TestHooksTimeoutIsolationAndStrictVetoK05S9`、`TestOnEventQueueOverflowDropsWithoutBlockingCK05S9`（`internal/coding/hooks_1f_test.go`） | 视图快照、环溢出与 Hook 隔离：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K06 | 部分 | `TestFileK06NavigateTimeoutFailureAndCloseRace`（`sdk/file_k06_test.go`） | 树与存储一致性：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K07 | 部分 | `TestCommitThenDisposeK07`（`internal/coding/boundary_test.go`）、`TestInteractiveFalseNeedsConfirmK07S3`（`internal/coding/approval_test.go`）、`TestStagedResubmitAndDraftVersionsK15K07`（`internal/coding/steer_test.go`） | 释放与扩展权限边界：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K08 | 通过 | `TestOfflineDemoNeverReadsProjectConfig`、`TestFileRebindConfigFailureAndExportModesK24K34K62S11`（`sdk/controls_test.go`、`sdk/file_lifecycle_test.go`） | 会话目录、配置信任与资源发现：台账 `batches.md` §3.3.3 有按编号通过证据行 |
| K09 | 部分 | `TestBuiltinResourcesAndStrictArgsK09`、`TestEditModesAndPatchApplyK09`、`TestEditReplaceAndMultiPartialFailureK09`、`TestWriteCreateDiffVersionAndEvidenceK09`（`internal/tools/builtin_files_test.go`） | 写前版本复核与编辑协议：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K10 | 部分 | `TestExternalFingerprintConflictK10K20`、`TestImpactAndRemoveK10K20`、`TestMissingFileAndCRUDLifecycleK10S12`、`TestStrictParserAndCorruptHandlingK10S9S11S12`、`TestTestConnectionK10S12`（`internal/catalog/catalog_test.go`） | 模型目录 `Catalog` 与连接测试（G30）：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K11 | 部分 | `TestFileEmptyRootNavigateK11`（`sdk/file_k06_test.go`） | 空根不回弹：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K12 | 部分 | `TestFileK12PathClosureAndProjectionOrder`（`sdk/file_k06_test.go`） | 路径闭合：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K13 | 部分 | `TestOldRunAbortCannotCancelNewRunK13`（`internal/coding/handoff_test.go`） | 定向停止：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K14 | 部分 | `TestCanceledAndStaleClaimRequestsDoNotIssueTicketsK14`、`TestClaimBeforeCommitStopRecoversOnceK02K14S2`、`TestCommitReplyUnreadLeavesSingleHistoryEntryK14S2`（`internal/coding/handoff_test.go`） | 未读认领：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K15 | 部分 | `TestAbortTimeoutLeavesDurableRestoreK15S2`、`TestWithdrawRestoreAndInterruptK15S2`（`internal/coding/handoff_test.go`、`internal/coding/steer_test.go`）、`TestStagedResubmitAndDraftVersionsK15K07`（`internal/coding/steer_test.go`） | 取回交接：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K16 | 部分 | `TestMetadataFailureDoesNotPoisonNextOptionK16`（`internal/coding/steer_test.go`） | 元数据重算：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K17 | 部分 | `TestSnapshotRecoveryDuringStreamAndDraftK17`（`internal/coding/handoff_test.go`） | 仅用 SDK 恢复：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K18 | 通过 | `TestDesktopFullLoopWithTester`、`TestK18GapDirect`、`TestK18Stream10Approval11Stream12BarrierAndPostOrder`（`internal/ui/desktop_tester_test.go`、`internal/ui/session_model_test.go`、`internal/ui/delivery_test.go`） | 跨边界合并：台账 `batches.md` §3.3.3 有按编号通过证据行 |
| K19 | 部分 | `TestOldRunBackgroundJobSideNoteK19`（`sdk/tool_late_and_k19_test.go`） | 跨 Run 的旧作业：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K20 | 部分 | `TestCatalogStateUsesImpactTokenNotRevisionAndReconfirmsOnConflictK20S12`（`internal/ui/catalog_settings_test.go`）、`TestConcurrentWritesAndWithLockK20`、`TestExternalFingerprintConflictK10K20`、`TestImpactAndRemoveK10K20`（`internal/catalog/catalog_test.go`） | 删除影响确认：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K21 | 部分 | `TestK21SyncBarriersGateToolExecutionAndNextGenerateS4`（`sdk/tool_builtin_test.go`） | 执行与刷盘：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K22 | 部分 | `TestFileBadTailOnlyRepairIsByteStableOnSecondOpenK22`（`sdk/file_k06_test.go`）、`TestFileCrashTailRepairAndPendingReconcileK22K32S4`（`sdk/file_session_test.go`）、`TestFileReplacePublishedBeforeMetaSaveFailureK22`（`sdk/file_lifecycle_test.go`） | 跨文件中断：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K23 | 部分 | `TestK23StopLengthWholeBatchRejectedOverRealOpenAIS5b`（`sdk/model_1e_test.go`） | 截断工具批次：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K24 | 部分 | `TestFileCreateCloseResumeAndReadOnlyK24K31S11`（`sdk/file_session_test.go`）、`TestFileRebindConfigFailureAndExportModesK24K34K62S11`（`sdk/file_lifecycle_test.go`）、`TestFileSamePathReplacementAndRebindK24K34S11`（`sdk/file_boundary_test.go`） | 失效工作区：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K25 | 部分 | `TestK25AttachmentReaderScopeLeakAndExpiry`（`sdk/model_recovery_1e_test.go`）、`TestImagesK25K56BothAdapters`（`internal/providers/providers_1e_test.go`） | 多模态能力：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K26 | 部分 | `TestCrossSessionExecMutexAndCancelableWaitK26`（`sdk/tool_jobs_test.go`）、`TestGateMatrixAndCancellationK26`（`internal/gate/gate_test.go`） | 工作区互斥：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K27 | 部分 | `TestLateByteNonInterferenceK27`、`TestOneShotKillsLeftoverBackgroundGroupAndKeepsExitCodeK27`、`TestPersistentGrandchildPipeReturnsPromptlyK27`（`internal/shell/shell_test.go`） | 输出归属：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K28 | 部分 | `TestFileNavigateBranchForkAndTokensK28S7`（`sdk/file_session_test.go`） | 稳定分页：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K29 | 部分 | `TestBlobQuotaConcurrentPublishTwoBackendsK29`、`TestBlobQuotaSessionRootDedupAndReopenK29`（`internal/store/quota_test.go`）、`TestCompletionBufferStopsDispatchUntilCommitK29`、`TestToolOutputSlotCapSpillsToBlobK29`（`internal/coding/tool_output_test.go`）、`TestSharedCapacityAndStopK01K29`（`internal/coding/boundary_test.go`） | 资源与身份：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K30 | 部分 | `TestServiceApprovalAndParallelExecutionK30`（`sdk/tool_jobs_test.go`） | 服务与有限任务：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K31 | 部分 | `TestFileCreateCloseResumeAndReadOnlyK24K31S11`（`sdk/file_session_test.go`）、`TestFileWritableResumeSyncFailureDoesNotWriteOrClearPendingK31K32`（`sdk/file_edge_test.go`） | 重开同步：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K32 | 部分 | `TestFileCrashTailRepairAndPendingReconcileK22K32S4`（`sdk/file_session_test.go`）、`TestFileWritableResumeSyncFailureDoesNotWriteOrClearPendingK31K32`（`sdk/file_edge_test.go`） | 崩溃交接：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K33 | 部分 | `TestJobResultNotConsumedOnProviderFailureK33`（`sdk/tool_late_and_k19_test.go`） | 作业实际消费：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K34 | 部分 | `TestFileRebindConfigFailureAndExportModesK24K34K62S11`（`sdk/file_lifecycle_test.go`）、`TestFileSamePathReplacementAndRebindK24K34S11`（`sdk/file_boundary_test.go`）、`TestWorkspaceAndWriteApprovalK34S3`（`internal/coding/approval_test.go`） | 绑定与策略：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K35 | 部分 | `TestK35CompactionIdentityMutexCancelTimeoutAndCloseS6`、`TestK35WaitingSessionRejectsManualCompact`（`sdk/compact_1e_test.go`） | 压缩身份：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K36 | 部分 | `TestK36OpenAIRetryThenSuccessAndBackoffTargetChangeStops`（`sdk/model_1e_test.go`）、`TestK36OverflowCompactionOnceAndStopsSecondOverflowS5a`（`sdk/model_recovery_1e_test.go`）、`TestK36RetryAfterAndUsage`（`internal/ai/retry_test.go`） | 可重放与次数：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K37 | 部分 | `TestK37CustomProtocolAndSnakeCaseModelsFile`（`sdk/model_1e_test.go`） | 协议工厂：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K38 | 部分 | `TestK38BlockVersionDedupForeignViewAndFailedStreamsLifecycle`（`internal/ui/session_model_test.go`） | 观察切面：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K39 | 部分 | `TestFileForkVerificationAndBranchAttachmentBlobsK39K53K59`（`sdk/file_boundary_test.go`）、`TestFileVerificationFollowsCopiedTargetOnlyK39`（`sdk/file_edge_test.go`）、`TestVerificationTwoStepRecordsOnlyOnSaveK39`（`internal/ui/chat_view_test.go`）、`TestToolEventCarriesResultEntryK39`（`sdk/tool_event_result_entry_test.go`）、`TestUnknownTargetEntryUsesEventResultEntryK39`（`internal/ui/session_actions_test.go`） | 核实证据：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K40 | 部分 | `TestFileBlobStreamBlocksDeleteAndCollectK40K41`（`sdk/file_edge_test.go`）、`TestFileLifecycleCollectDeleteAndCrossInstanceBusyK40K41S11`（`sdk/file_lifecycle_test.go`） | 删除与只读：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K41 | 部分 | `TestFileBlobStreamBlocksDeleteAndCollectK40K41`（`sdk/file_edge_test.go`）、`TestFileLifecycleCollectDeleteAndCrossInstanceBusyK40K41S11`（`sdk/file_lifecycle_test.go`） | 孤儿回收：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K42 | 部分 | `TestK42RetryBudgetCountsFailedAttemptUsage`、`TestK42RetryBudgetStillAllowsRetriesWithinBudget`（`internal/coding/budget_attempt_usage_test.go`） | Run 上限：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K43 | 部分 | `TestK43CatalogTargetConfirmationAndEndpointChangeAnthropicE2E`（`sdk/model_1e_test.go`）、`TestK43EnvScrubAndK52WriteIntentEvidenceSurviveCollect`（`sdk/tool_env_intent_test.go`） | 信任目标：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K44 | 部分 | `TestInputCapacityK44`（`internal/coding/steer_test.go`）、`TestK44ReferenceHoldsSubsequentApprovalAtBarrier`（`internal/ui/session_model_test.go`） | 消息容量：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K45 | 部分 | `TestK45HotTicketEvictionKeepsExactColdIdempotency`（`sdk/extension_lifecycle_1f_test.go`） | 缓存与资源：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K46 | 部分 | `TestCLIChatApproveAndDenyInteractiveK46`、`TestCLIChatControlsLivePipeK46`、`TestCLIFullCodingLoopAndResumeK46`、`TestCLIPrintDefaultApprovalAndDenyK46`、`TestCLIPrintSIGINTExits130K46`、`TestCLISessionsListShowResolveUnknownWithoutOriginalCWDK46`、`TestCLIUnacceptedCtrlCByPromptIDCancelAdmissionK46`、`TestChatCancelCompactExactIDOnlyK46`（`cmd/gax/cli_test.go`） | CLI 闭环：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K47 | 部分 | `TestOfflineSessionK01S1K47K63`（`sdk/offline_test.go`）、`TestStopDuringClaimSyncKeepsSingleHistoryEntryK02K47`（`internal/coding/handoff_test.go`） | 事件证据：台账无按编号通过证据行，仅条款子集有可重放证据 |
| K48 | 部分 | `TestK48BorrowedAndFactoryDescriptorMismatchRejected`（`internal/catalog/catalog_test.go`）、`TestK48MismatchedBorrowedCatalogBindingNeverSends`（`sdk/matrix_k48_test.go`） | 实际绑定：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K49 | 部分 | `TestK49ConversionFailureRecoveredOnReopen`（`internal/coding/matrix_k49_test.go`） | 接纳中停止：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K50 | 部分 | `TestK50BlobPutFailuresLeaveNoPublishedReferenceAndRetry`（`internal/store/matrix_k50_test.go`） | 引用耐久：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K51 | 部分 | `TestK51AbruptChildHelper`、`TestK51RealHostDeathJobUnknownBlocksUntilResolve`（`sdk/tool_crash_k51_test.go`）、`TestJobUnknownRecoveryAndOfflineResolveK51`（`sdk/tool_jobs_test.go`） | 失联进程：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K52 | 部分 | `TestK52BeforeRenameAndPublishFailure`（`internal/tools/builtin_files_test.go`）、`TestK43EnvScrubAndK52WriteIntentEvidenceSurviveCollect`（`sdk/tool_env_intent_test.go`） | 非协作写者：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K53 | 部分 | `TestFileForkVerificationAndBranchAttachmentBlobsK39K53K59`（`sdk/file_boundary_test.go`）、`TestFileNavigateDraftChoicesK53S7`（`sdk/file_session_test.go`） | 切叶与草稿：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K54 | 部分 | `TestCommandNextPromptHandoffAndStaleStagingK54`（`sdk/extension_1f_test.go`） | 异步命令来源：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K55 | 部分 | `TestK55IndependentSummaryTargetRequiresOwnConfirmation`、`TestK55K83CumulativeSummaryProjectionAndReloadS6`（`sdk/compact_1e_test.go`） | 摘要继承：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K56 | 部分 | `TestK56ToolImageEncodedByBothAdaptersViaSession`（`sdk/model_1e_test.go`）、`TestImagesK25K56BothAdapters`（`internal/providers/providers_1e_test.go`） | 工具图片：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K57 | 部分 | `TestK57NewSessionDefaultsYoloWithoutAuthorizationGates`、`TestK57ApprovalFloorStillClampsDefault`（`internal/coding/matrix_k57_test.go`） | 新会话缺省 `yolo` 无授权闸门与审批下限收紧：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K58 | 部分 | `TestLateEvidenceAndVerificationK58`（`sdk/tool_late_and_k19_test.go`） | 迟到证据：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K59 | 部分 | `TestFileBranchCopyFailureInvisibleAndCleanedK59`（`sdk/file_edge_test.go`）、`TestFileForkVerificationAndBranchAttachmentBlobsK39K53K59`（`sdk/file_boundary_test.go`） | 跨端口发布：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K60 | 部分 | `TestFileReadOnlyConcurrentMetaConflictExhaustionK60`（`sdk/file_edge_test.go`） | 只读交错：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K61 | 部分 | `TestK61JobOutputContinuationTruncatedAndApprovalRequestID`（`internal/ui/session_model_test.go`） | 定向回读：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K62 | 部分 | `TestFileBackupRetainsOpaqueShareDropsItK62`、`TestFileRescueWithSaveErrAndRecoveryK62`（`sdk/file_edge_test.go`）、`TestFileRebindConfigFailureAndExportModesK24K34K62S11`（`sdk/file_lifecycle_test.go`） | 保存与救援：台账无按编号通过证据行；`batches.md` §3.3.4 第 5 条登记其窗口逐项录制全排列未执行 |
| K63 | 部分 | `TestIsolatedAssemblyK63S9`、`TestOfflineSessionK01S1K47K63`（`sdk/offline_test.go`） | 纯内存装配：台账无按编号通过证据行，仅条款子集有可重放证据 |
| S1 | 部分 | `TestOfflineSessionK01S1K47K63`（`sdk/offline_test.go`）、`TestSteerTurnsAndContinueK01S1`（`internal/coding/steer_test.go`） | 空闲 Prompt 与运行中 Steer：台账无按编号通过证据行，仅条款子集有可重放证据 |
| S2 | 部分 | `TestAbortTimeoutLeavesDurableRestoreK15S2`、`TestClaimBeforeCommitStopRecoversOnceK02K14S2`、`TestCommitReplyUnreadLeavesSingleHistoryEntryK14S2`、`TestStopFirstPolicyWinsK02S2`（`internal/coding/handoff_test.go`）、`TestWithdrawRestoreAndInterruptK15S2`（`internal/coding/steer_test.go`） | 停止取回与认领竞态：台账无按编号通过证据行，仅条款子集有可重放证据 |
| S3 | 部分 | `TestApprovalQuestionsAndModesS3`、`TestApprovalTimeoutAndForcedConfirmS3`、`TestInteractiveFalseNeedsConfirmK07S3`、`TestWorkspaceAndWriteApprovalK34S3`（`internal/coding/approval_test.go`） | 审批与迟到应答：台账无按编号通过证据行，仅条款子集有可重放证据 |
| S4 | 部分 | `TestFileCrashTailRepairAndPendingReconcileK22K32S4`（`sdk/file_session_test.go`）、`TestK03ConcurrentBatchOutOfOrderAndDeclarationProjectionS4`、`TestK21SyncBarriersGateToolExecutionAndNextGenerateS4`（`sdk/tool_builtin_test.go`） | 工具乱序完成、崩溃与顺序投影：台账无按编号通过证据行，仅条款子集有可重放证据 |
| S5a | 部分 | `TestBudgetS5a`（`sdk/offline_test.go`）、`TestCtxCancelDuringBackoffS5a`（`internal/ai/retry_test.go`）、`TestK36OverflowCompactionOnceAndStopsSecondOverflowS5a`（`sdk/model_recovery_1e_test.go`） | 写后断流与重试停止：台账无按编号通过证据行，仅条款子集有可重放证据 |
| S5b | 部分 | `TestAnthropicToolChoiceAndStopLengthAndBudgetS5b`、`TestOpenAIStopLengthPartialJSONAndToolImagesS5b`（`internal/providers/providers_1e_test.go`）、`TestK23StopLengthWholeBatchRejectedOverRealOpenAIS5b`（`sdk/model_1e_test.go`） | 输出截断与半截工具调用：台账无按编号通过证据行，仅条款子集有可重放证据 |
| S6 | 部分 | `TestAnthropicWireAndScopeAndStreamS6`（`internal/providers/providers_1e_test.go`）、`TestAutoCompactSoftThresholdS6`（`internal/coding/compact_test.go`）、`TestK35CompactionIdentityMutexCancelTimeoutAndCloseS6`、`TestK55K83CumulativeSummaryProjectionAndReloadS6`（`sdk/compact_1e_test.go`） | 最小压缩与上下文切换模型：台账无按编号通过证据行，仅条款子集有可重放证据 |
| S7 | 部分 | `TestFileNavigateBranchForkAndTokensK28S7`、`TestFileNavigateDraftChoicesK53S7`、`TestFileNavigatePendingRejectsDraftAndNewRunsS7`（`sdk/file_session_test.go`） | 会话树 Navigate / Branch / Fork：台账无按编号通过证据行，仅条款子集有可重放证据 |
| S8 | 部分 | `TestBashPersistentStateTimeoutHandoffAndWaitingWakeK04S8`（`sdk/tool_jobs_test.go`）、`TestUserPTYColoredOutputAndIMEIsolationS8`（`internal/termhost/termhost_test.go`） | 双 Shell 独立与后台 Shell 去重：台账无按编号通过证据行，仅条款子集有可重放证据 |
| S9 | 部分 | `TestCommandLocalHandlingIdempotencyAndRunningK01S9`（`sdk/extension_1f_test.go`）、`TestHooksTimeoutIsolationAndStrictVetoK05S9`、`TestOnEventQueueOverflowDropsWithoutBlockingCK05S9`（`internal/coding/hooks_1f_test.go`）、`TestIsolatedAssemblyK63S9`（`sdk/offline_test.go`）、`TestSkillsViaPublicReadAndReloadSkillsAndOfflinePurityS9`（`sdk/extension_lifecycle_1f_test.go`）、`TestStrictParserAndCorruptHandlingK10S9S11S12`（`internal/catalog/catalog_test.go`） | 进程内扩展端口隔离与配置信任：台账无按编号通过证据行，仅条款子集有可重放证据 |
| S10 | 通过 | `TestS10DesktopWorkspaceRepairReopenAndRebind`、`TestS10HeadlessImportGraphAndEntryLayout`（`cmd/gax/cli_test.go`、`internal/ui/s10_desktop_test.go`） | 双入口与导入图门禁：台账 `batches.md` §3.3.3 有按编号通过证据行 |
| S11 | 部分 | `TestFileCreateCloseResumeAndReadOnlyK24K31S11`（`sdk/file_session_test.go`）、`TestFileLifecycleCollectDeleteAndCrossInstanceBusyK40K41S11`、`TestFileRebindConfigFailureAndExportModesK24K34K62S11`（`sdk/file_lifecycle_test.go`）、`TestFileSamePathReplacementAndRebindK24K34S11`（`sdk/file_boundary_test.go`）、`TestProjectConfigTightensFloorAndDeniesPathsS11`、`TestApprovalModeDefaultLayersApplyToNewSessionsS11`、`TestReloadReappliesApprovalDefaultToUnstoredSessionS11`、`TestOpenOptionsApprovalModeOutranksStoredAndDefaultS11`、`TestForkCopiesStoredApprovalSelectionAndPerOpenOverrideS11`、`TestSaveGlobalApprovalModeWritesUserLayerS11`（`internal/coding/project_config_test.go`）、`TestSkillPriorityDiagnosticsAndSafeResourcesS11`（`internal/skills/skills_test.go`）、`TestStrictParserAndCorruptHandlingK10S9S11S12`（`internal/catalog/catalog_test.go`） | 会话目录、配置信任与资源发现：台账无按编号通过证据行，仅条款子集有可重放证据 |
| S12 | 部分 | `TestCatalogStateUsesImpactTokenNotRevisionAndReconfirmsOnConflictK20S12`（`internal/ui/catalog_settings_test.go`）、`TestDiscoveryProbeUpdatesViewWithoutTouchingModelsFileS12`（`sdk/discovery_e2e_test.go`）、`TestMissingFileAndCRUDLifecycleK10S12`、`TestStrictParserAndCorruptHandlingK10S9S11S12`、`TestTestConnectionK10S12`（`internal/catalog/catalog_test.go`） | 模型目录管理、配置恢复与连接测试：台账无按编号通过证据行，仅条款子集有可重放证据 |
