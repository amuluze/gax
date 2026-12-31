package journal

import (
	"context"
	"github.com/amu/gax/sdk/message"
	"io"
	"time"
)

type Position struct {
	Generation string
	Offset     int64 // 字节偏移（相对当前物理文件起点）
}
type Store interface {
	Guard(ctx context.Context, sid message.SessionID, exclusive bool) (io.Closer, error) // 生命周期守卫，不是 history.lease

	Create(context.Context, message.SessionID, []byte) (Writer, error) // 首行完整且以 LF 结尾；目标已存在报 ErrExists
	Open(context.Context, message.SessionID) (Reader, error)           // 只读快照，不需要写租约
	Acquire(context.Context, message.SessionID) (Writer, error)        // 独占写租约（锁独立稳定租约文件）；成功后须重新读尾定位
	Delete(context.Context, message.SessionID) error                   // 独占且清单为 deleting 后删除日志与残余会话目录；缺失幂等，有写者 ErrLeaseBusy
}
type Reader interface {
	ReadRange(ctx context.Context, pos Position, n int64) (io.ReadCloser, error) // 同代 [Offset,Offset+n)，只读流持独立守卫
	Snapshot(context.Context) (io.ReadCloser, Position, error)                   // 流截止在捕获 Position.Offset，后续追加不可见；调用方负责 Close
	Close() error
}
type Writer interface {
	Reader
	Append(context.Context, Position, []byte) (Position, error)     // 只接受 LF 结尾完整记录；条件 Append 按 Generation+Offset 核对；返回已写入位置，不含 fsync
	Replace(context.Context, Position, io.Reader) (Position, error) // 同目录临时文件写全量 + fsync + rename + 目录 fsync；返回新 Generation
	Sync(context.Context, Position) error                           // 持久化到该位置；崩溃恢复需显式调用
}

type Meta struct {
	Session                  message.SessionID
	MetaCASRevision          uint64          // 元数据记录自身 CAS 修订（state.json 落盘字段 metaRevision）；与逻辑树 Revision / Snapshot.Revision 无关
	Position                 Position        // 发布选叶时整个已同步前缀的末尾（空根同样取此前缀末尾）：界定已验证前缀与崩溃一致性，不用于推导叶
	Leaf                     message.EntryID // 选叶权威记录；"" 表示空根
	WorkspaceID              string          // 绑定路径与目录文件身份
	WorkspaceEnabled         bool
	ConfirmedTargetID        string                  // 最近用户明确确认的发送目标
	ConfirmedSummaryTargetID string                  // 与主目标不同的摘要许可，不能从主目标继承
	Pending                  []message.PendingRecord // 持久交接，按 Order 升序
	Restores                 []message.RestoreBatch  // 待取回：稳定批次 ID + 原序输入，直到 ResolveRestore 提交
	Archived                 bool
	Draft                    message.DraftState // 与 Inbox.SaveDraft 同源值类型
	Staged                   []message.StagedInput
	ModelProvider            string // 会话已生效模型 providerID；与 ModelID 同时非空或同时为空（落盘 state.json 的 modelProvider）
	ModelID                  string // 会话已生效模型 modelID，可含 "/"（落盘 modelId）
	ThinkingLevel            string // "off" | "low" | "medium" | "high"；空串 = 未显式指定（落盘 thinkingLevel）
	ThinkingBudgetTokens     int    // >=0，0 = 按 Level 默认预算（落盘 thinkingBudgetTokens）
	ApprovalMode             string // "write" | "always-ask" | "yolo"；空串 = 未显式覆盖，按分层配置解析（落盘 approvalMode）
	CWD                      string // 规范化工作区路径（侧栏分组与 Resume 校验）
	Title                    string // 首条用户消息前若干字符（截断）
	EntryCount               int    // 已写入条目数（侧栏与归档页「N 条消息」）
	CreatedAt                time.Time
	UpdatedAt                time.Time
}
type MetaFilter struct {
	CWD             string // 空 = 全部工作区
	IncludeArchived bool   // false = 只列未归档
}

// 独立于可删除的 Meta、日志和 Blob，所有端口服从同一可见性决定。
type Lifecycle string

const (
	Creating Lifecycle = "creating"
	Ready    Lifecycle = "ready"
	Deleting Lifecycle = "deleting"
	Deleted  Lifecycle = "deleted"
)

type ProcessClaim struct {
	JobID                 message.JobID
	LaunchID, WorkspaceID string
	Service               bool
}
type Manifest struct {
	Session       message.SessionID
	Revision      uint64 // 清单自身 CAS，独立于 MetaCASRevision
	State         Lifecycle
	DenyExecution bool
	Claims        []ProcessClaim
}
type Summary struct {
	Session                message.SessionID
	CWD, Title             string
	Archived               bool
	CreatedAt, UpdatedAt   time.Time
	EntryCount             int
	ModelProvider, ModelID string
}
type MetaStore interface {
	LoadManifest(context.Context, message.SessionID) (Manifest, error)
	SaveManifest(ctx context.Context, expected uint64, value Manifest) (uint64, error)
	ListManifests(ctx context.Context, state Lifecycle) ([]Manifest, error) // 空状态枚举全部，供恢复/工作区占用检查
	LoadMeta(context.Context, message.SessionID) (Meta, error)              // 不存在返回 ErrNotFound（或零值 + bool；统一返回 error）
	SaveMeta(context.Context, uint64, Meta) (uint64, error)                 // expectedMetaCASRevision 乐观并发控制，返回新 MetaCASRevision
	ListMeta(context.Context, MetaFilter) ([]Summary, error)                // 仅 ready 的轻量投影，含归档按过滤条件
	DeleteMeta(context.Context, message.SessionID) error                    // 与 Store.Delete 一起用于彻底删除会话
}

type BlobStore interface {
	Put(ctx context.Context, sid message.SessionID, mediaType string, r io.Reader) (message.Blob, error) // 返回成功即完成校验、发布与耐久确认
	OpenBlob(ctx context.Context, sid message.SessionID, b message.Blob) (io.ReadCloser, error)
	DeleteBlobs(context.Context, message.SessionID) error                             // 独占删除全部对象，缺失幂等
	Sweep(ctx context.Context, sid message.SessionID, keep map[string]struct{}) error // 仅删除未标记对象及废弃临时文件
}

// NewMemory 返回同一内存后端的三个端口实现（显式赋给 Options.Store / Meta / Blobs）。
type MemoryBackend interface {
	Store
	MetaStore
	BlobStore
}
