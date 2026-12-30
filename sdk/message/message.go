package message

type SessionID string
type EntryID string // "" 仅用于表示空根或切到根之前；普通条目 ID 非空
type RunID string
type PromptID string
type JobID string
type CallID string

type Blob struct {
	ID        string // SHA-256 十六进制摘要，内容寻址
	MediaType string
	Size      int64
}

type Call struct {
	ID        CallID
	Name      string
	Arguments string // 已校验的 JSON 对象文本，非双重转义字符串
}

type Part interface{ isPart() }
type Text string
type Attachment struct{ Ref Blob }
type Scope struct {
	TargetID                                     string // 含路由世代；缺失或变化不得转发旧私有块
	Provider, Protocol, Model, Endpoint, Account string // Account 是凭据来源标签：只允许 "env:<VAR>" 或用户显式 "acct:<label>"，禁止任何由密钥派生的值（含 hash 前缀）；它会随 history.jsonl 落盘
}
type Opaque struct {
	Scope Scope
	Kind  string // 适配器自定义，如 "thinking_signature" / "reasoning_item"
	Data  []byte // 原始协议字节或私有 JSON
}
type ResultStatus string

const (
	ResultOK       ResultStatus = "ok"
	ResultError    ResultStatus = "error"
	ResultDenied   ResultStatus = "denied"
	ResultSkipped  ResultStatus = "skipped"
	ResultCanceled ResultStatus = "canceled"
	ResultUnknown  ResultStatus = "unknown"
)

type Result struct {
	Images    []Attachment // 仅经授权的模型可见工具图片，原始证据不可隐式提升
	For       CallID
	Status    ResultStatus
	Text      string // 模型可见文本（溢出截断后指向 Artifacts）
	Artifacts []Blob // 模型可按需分页读取的溢出 / 大对象引用
	RawBlob   *Blob  // 工具原始完整输出：仅审计与 UI 展开用，不进模型投影；落盘为 toolResult.rawBlob
}

func (Text) isPart()       {}
func (Attachment) isPart() {}
func (Opaque) isPart()     {}
func (Call) isPart()       {}
func (Result) isPart()     {}

type Message struct {
	Role  string // "user" | "assistant" | "tool"（进入 Provider 前由适配器编码为其协议角色）
	Parts []Part
}

func (m Message) Clone() Message {
	out := Message{Role: m.Role, Parts: make([]Part, len(m.Parts))}
	for i, p := range m.Parts {
		switch v := p.(type) {
		case Opaque:
			cp := append([]byte(nil), v.Data...)
			out.Parts[i] = Opaque{Scope: v.Scope, Kind: v.Kind, Data: cp}
		case Result:
			v.Images = append([]Attachment(nil), v.Images...)
			arts := append([]Blob(nil), v.Artifacts...)
			v.Artifacts = arts
			if v.RawBlob != nil {
				rb := *v.RawBlob
				v.RawBlob = &rb
			}
			out.Parts[i] = v
		default:
			out.Parts[i] = p // Text / Attachment / Call 为纯值
		}
	}
	return out
}

type InputID string // 每次接纳分配，全会话跨实例唯一；不同于调用方的 PromptID

type PendingRecord struct {
	InputID InputID
	Prompt  PromptID
	Order   uint64
	Text    string
	Files   []Blob
}

type StagedInput struct {
	InputID        InputID // 稳定定位；OriginPromptID 仅作追溯
	OriginPromptID PromptID
	Text           string
	Files          []Blob
	Revision       uint64 // 暂存项自身修订，撤回后更新防旧操作覆盖
}

// 取回凭据与输入一起持久化，旧 Run 退出不删除。
type RestoreBatch struct {
	ID    string
	Items []StagedInput // 原顺序，含来源 ID 与附件
}

type DraftState struct {
	Text     string
	Files    []Blob
	Revision uint64 // 草稿自身修订；Inbox.SaveDraft 返回新值，Submit 只清除已提交版本的草稿
}
