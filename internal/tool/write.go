package tool

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/workspace"
)

// WriteTool 新建/替换工作区文件（标准模式逐次审批）。
type WriteTool struct{ Root *workspace.Root }

func (t *WriteTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{
		Name: "write", Label: "写入文件",
		Description: "新建或整体替换工作区内文本文件。输入 {path, content}。",
		InputSchema: schemaMust(`{"type":"object","required":["path","content"],"properties":{"path":{"type":"string"},"content":{"type":"string"}}}`),
		// 逐次审批（对齐 axiom 写工具语义）。
		RequiresApproval: true,
		// 写不可安全重放：崩溃恢复从不重放。
		RecoveryPolicy: "never",
	}
}

func (t *WriteTool) Execute(ctx agent.ToolExecContext, call agent.ToolCall) (agent.ToolResult, error) {
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decodeArgs(call.Arguments, &in); err != nil {
		return errResult(err)
	}
	abs, err := t.Root.Resolve(in.Path, workspace.ModeWrite)
	if err != nil {
		return errResult(err)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return errResult(err)
	}
	// 原子写：临时文件 + rename。
	tmp := abs + ".gaxtmp"
	if err := os.WriteFile(tmp, []byte(in.Content), 0o644); err != nil {
		return errResult(err)
	}
	if err := os.Rename(tmp, abs); err != nil {
		os.Remove(tmp)
		return errResult(err)
	}
	return agent.ToolResult{
		Content: fmt.Sprintf("wrote %s (%d bytes)", in.Path, len(in.Content)),
	}, nil
}
