package tool

import (
	"context"
	"github.com/amu/gax/sdk/message"
)

type Effect uint8

const (
	Read Effect = iota + 1
	Write
	Exec
)

type Resource struct {
	Kind string // "path" | "shell" | "object" 等
	Key  string // 规范化键（如绝对路径 filepath.Clean 结果、固定 shell 实例 ID）
}
type Earlier struct {
	Ordinal   int
	Call      message.Call
	Effect    Effect
	Resources []Resource
}
type Invocation struct {
	Call      message.Call
	CWD       string
	SessionID message.SessionID
	Batch     uint64
	Ordinal   int
	Resources []Resource // 调度器已解析的规范化资源键（若工具提供）
}
type Progress struct {
	SideEffectStarted bool // 首次可能产生副作用前报告，调度器单调置位，不用 Summary 猜测
	Summary           string
	Output            *message.Blob
}
type Approval struct {
	NeedsConfirm bool // 强制每次询问；审批模式不能放宽，仍受显式硬拒绝约束
}
type Availability struct {
	Requires  []string // 宿主能力标识，如 "interactive"（需要审批交互以外的能力按需声明）
	Platforms []string // 空 = 全平台
}
type Concurrency struct{ Limit int } // 该工具自身的并发上限；0 用会话/Runtime 默认；1 串行
type Registration struct {
	Name, Version, Description, Schema, Source string
	Effect                                     Effect
	Approval                                   Approval
	Availability                               Availability
	Concurrency                                Concurrency
	Resources                                  func(message.Call) ([]Resource, error) // 在参数校验后、审批前调用；nil 或报错 = 范围未知保守串行
	New                                        func(message.SessionID) (Tool, error)  // 每会话实例化；会话间不共享可变工具实例状态
}
type Tool interface {
	Execute(context.Context, Invocation, func(Progress) error) (message.Result, error)
}
type ManagedTool interface {
	Tool
	Close(context.Context) error
}

// Depender 可选接口：调度器用类型断言检测；实现后除默认资源规则外还须满足自定义前序依赖。
type Depender interface {
	DependsOn(Invocation, Earlier) bool // 只读纯判定，禁止阻塞或持有共享锁回调外部代码；Ordinal 只允许引用更早项
}
