// Package tool 实现 agent 工具协议：registry、文件工具、bash（沙箱内）、
// 审批门。审批语义对齐 axiom：标准模式写/bash 逐次审批。
package tool

import (
	"sort"
	"sync"

	"github.com/amu/gax/internal/agent"
)

// MapRegistry 是可增改的工具注册表（并发安全）。
type MapRegistry struct {
	mu     sync.RWMutex
	tools  map[string]agent.Tool
	active map[string]bool
}

// NewMapRegistry 构造空注册表；默认全部注册工具即活动。
func NewMapRegistry() *MapRegistry {
	return &MapRegistry{tools: map[string]agent.Tool{}, active: map[string]bool{}}
}

// Register 注册工具并置为活动。
func (r *MapRegistry) Register(t agent.Tool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools[t.Spec().Name] = t
	r.active[t.Spec().Name] = true
}

// Deactivate 摘出活动集（工具保留在完整注册表中）。
func (r *MapRegistry) Deactivate(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active[name] = false
}

// Activate 置为活动。
func (r *MapRegistry) Activate(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active[name] = true
}

// Lookup 实现 agent.ToolRegistry。
func (r *MapRegistry) Lookup(name string) (agent.Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// Active 实现 agent.ToolRegistry（名字序稳定，保证 prompt 可复现）。
func (r *MapRegistry) Active() []agent.Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []agent.Tool
	for name, t := range r.tools {
		if r.active[name] {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Spec().Name < out[j].Spec().Name })
	return out
}

var _ agent.ToolRegistry = (*MapRegistry)(nil)
