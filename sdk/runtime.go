package sdk

import (
	"context"
	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
	"time"
)

type Clock interface {
	Now() time.Time
	NewTimer(d time.Duration) Timer
}
type Timer interface {
	C() <-chan time.Time
	Stop() bool
}

type IDGen interface {
	NewID(kind string) string // 生成非空唯一 ID；测试注入递增序列保证确定性
}

// Options configures the runtime. OfflineDemo is pure in-memory; ordinary mode
// uses file storage under DataDir (or explicit Store+Meta+Blobs ports), enables
// the six built-in tools and exposes models.yml via Providers() (batch 1D/1E).
type Options struct {
	DataDir     string                  // 为空时用默认 ~/.gax；默认文件存储与 ModelsFile 的路径基准
	ModelsFile  string                  // models.yml 路径；空则取 <DataDir>/models.yml（DataDir 为空时 ~/.gax/models.yml）；目录端口固定读写此文件，不随自定义 Store 改变
	OfflineDemo bool                    // 自动装配内存三端口和内置 demo，不访问用户配置或凭据
	Protocols   []model.ProtocolFactory // 注册协议，不按 providerID 覆盖实例

	// In ordinary mode an explicit Store requires explicit Meta and Blobs too;
	// OfflineDemo owns its memory backend and rejects all three.
	Store journal.Store
	Meta  journal.MetaStore
	Blobs journal.BlobStore

	Providers    map[string]model.ProviderBinding // providerID → 借用的实际绑定；拒绝协议保留字键，覆盖须匹配目录，不得替换内置 demo
	Tools        []tool.Registration              // 与内置工具合并；同名冲突报错并列出 Source
	Commands     []extension.Command
	SkillSources []extension.SkillSource
	Hooks        extension.Hooks
	Auth         model.AuthResolver // nil 时使用默认环境变量解析器

	Clock Clock // nil 用真实系统时钟
	IDs   IDGen // nil 用 UUID/随机安全实现

	// 并发与预算限额（0 用默认表 go-kernel §5.2）
	MaxToolConcurrencyPerSession int
	MaxToolConcurrencyRuntime    int
	MaxModelRequestsPerRuntime   int
	MaxTurnsPerRun               int
	MaxGeneratesPerRun           int
	MaxTokensPerRun              int64
	MaxNoProgress                int
}

type OpenOptions struct {
	CWD          string
	Resume       message.SessionID // 空 = 新建；非空只打开该身份，找不到报错，绝不自动建空会话顶替
	ReadOnly     bool
	Interactive  bool     // 宿主能否弹出审批应答；false 时需要的审批直接 ResultDenied
	Model        string   // 形如 "providerID/modelID"（按第一个 "/" 分隔，providerID 不含 "/"，modelID 可含 "/"）；非空为显式指定并优先于 Meta 会话已存选择，空则按 Meta → Catalog 全局默认恢复
	SummaryModel string   // 可选 providerID/modelID；空则跟随当前主模型，另选须独立确认
	AllowedTools []string // nil = 默认全集；显式空切片 = 禁用所有模型工具；只能缩小不能扩大上级授权
	// ApprovalMode 非空为本次打开的显式审批档位，优先于 Meta 已存选择与分层配置默认（G31）；
	// 非法或低于强制下限时 Open 报 ErrConflict。新建时作为会话选择落盘，恢复打开时仅本次生效、不回写 Meta。
	ApprovalMode session.ApprovalMode
}

type SessionFilter struct {
	CWD             string // 空 = 全部工作区；非空按规范化路径精确匹配
	IncludeArchived bool   // false = 只列未归档
}
type SessionSummary struct {
	ID         message.SessionID
	CWD        string
	Title      string
	EntryCount int
	Archived   bool
	CreatedAt  time.Time
	UpdatedAt  time.Time
	State      session.RunState // 当前进程已打开时给出，否则为空串
}
type Runtime interface {
	Open(context.Context, OpenOptions) (session.Session, error)
	Rebind(ctx context.Context, id message.SessionID, expectedCWD, newCWD string) error
	List(context.Context, SessionFilter) ([]SessionSummary, error)                                  // 只读 MetaStore 的 ready 摘要，不打开日志、不取租约
	Archive(context.Context, message.SessionID, bool) error                                         // 置位或清除归档标记
	Delete(context.Context, message.SessionID) error                                                // 仅已归档且无打开实例、无活动 Run；删除会话目录含 blobs/
	CollectBlobs(context.Context, message.SessionID) error                                          // 仅关闭后独占清理
	ResolveUnknown(ctx context.Context, sid message.SessionID, id message.JobID, note string) error // 关闭后离线核实，无需原 CWD
	OpenSessions() []session.Session                                                                // 当前进程已打开的会话句柄快照
	Providers() model.Catalog                                                                       // 模型目录、全局默认与连接测试端口（G30；Runtime 生命周期内有效，Close 后返回 ErrCatalogClosed）
	SetDefaultApprovalMode(context.Context, session.ApprovalMode) error                             // 把 approval_mode 原子写入用户层 config.yml（<DataDir>/config.yml，默认 ~/.gax/config.yml），作为未存选择会话的默认档位；非法或低于该文件 approval_floor 报 ErrConflict；不改变已打开会话；OfflineDemo 报 ErrUnsupported
	Close(context.Context) error
}
