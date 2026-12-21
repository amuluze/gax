package tool

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/workspace"
)

// 本文件对齐 axiom tools/applyChangesTool.ts 的事务语义：
// ≤32 条互不重叠的操作、单文件 1MiB / 整批 2MiB、期望哈希 CAS、
// 整体成功或整体回滚、trash 进入工作区可恢复区。

const (
	applyMaxOperations   = 32
	applyMaxTextBytes    = 1 << 20
	applyMaxBatchButtons = 2 << 20
	trashDirName         = ".gax-trash"
)

// applyOp 是单条变更操作。
type applyOp struct {
	Type           string `json:"type"` // create-file | patch-file | create-directory | move | trash
	Path           string `json:"path,omitempty"`
	Content        string `json:"content,omitempty"`
	ExpectedSHA256 string `json:"expectedSha256,omitempty"`
	OldText        string `json:"oldText,omitempty"`
	NewText        string `json:"newText,omitempty"`
	From           string `json:"from,omitempty"`
	To             string `json:"to,omitempty"`
}

// ApplyChangesTool 一次审批、原子应用一批工作区变更。
type ApplyChangesTool struct{ Root *workspace.Root }

func (t *ApplyChangesTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{
		Name: "apply_changes", Label: "批量变更",
		Description:      "在单次审批后原子地应用最多 32 条互不重叠的工作区变更（create-file / patch-file / create-directory / move / trash）。整体成功或整体回滚。",
		InputSchema:      schemaMust(`{"type":"object","required":["operations"],"properties":{"operations":{"type":"array","maxItems":32,"items":{"type":"object","required":["type","path"],"properties":{"type":{"enum":["create-file","patch-file","create-directory","move","trash"]},"path":{"type":"string"},"content":{"type":"string"},"expectedSha256":{"type":"string"},"oldText":{"type":"string"},"newText":{"type":"string"},"from":{"type":"string"},"to":{"type":"string"}}}}}}`),
		RequiresApproval: true,
		RecoveryPolicy:   "never",
	}
}

func (t *ApplyChangesTool) Execute(ctx agent.ToolExecContext, call agent.ToolCall) (agent.ToolResult, error) {
	var in struct {
		Operations []applyOp `json:"operations"`
	}
	if err := decodeArgs(call.Arguments, &in); err != nil {
		return errResult(err)
	}
	if len(in.Operations) == 0 {
		return errResult(errString("apply_changes: empty operations"))
	}
	if len(in.Operations) > applyMaxOperations {
		return errResult(errString(fmt.Sprintf("apply_changes: %d operations exceeds max %d", len(in.Operations), applyMaxOperations)))
	}
	batch := 0
	for _, op := range in.Operations {
		for _, s := range []string{op.Content, op.OldText, op.NewText} {
			if int64(len(s)) > applyMaxTextBytes {
				return errResult(errString("apply_changes: single text exceeds 1MiB"))
			}
			batch += len(s)
		}
	}
	if int64(batch) > applyMaxBatchButtons {
		return errResult(errString("apply_changes: batch text exceeds 2MiB"))
	}

	// 1) 预检：解析全部路径、校验重叠、快照受影响路径。
	plan, err := t.plan(in.Operations)
	if err != nil {
		return errResult(err)
	}

	// 2) 逐条应用；任何失败 → 逆序恢复快照。
	for i, step := range plan.steps {
		if err := step.apply(t.Root); err != nil {
			plan.rollback(t.Root, i)
			return errResult(errString(fmt.Sprintf("apply_changes: op %d (%s %s) failed: %v; rolled back %d ops",
				i, step.op.Type, displayPath(step.op), err, i)))
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "applied %d operations:\n", len(plan.steps))
	for i, step := range plan.steps {
		fmt.Fprintf(&b, "  %d. %s %s\n", i, step.op.Type, displayPath(step.op))
	}
	return agent.ToolResult{Content: b.String()}, nil
}

func displayPath(op applyOp) string {
	if op.From != "" {
		return op.From + " → " + op.To
	}
	return op.Path
}

// pathSnapshot 记录单条路径的原始状态。
type pathSnapshot struct {
	abs     string
	existed bool
	content string
}

func snapPath(abs string) pathSnapshot {
	s := pathSnapshot{abs: abs}
	if data, err := os.ReadFile(abs); err == nil {
		s.existed = true
		s.content = string(data)
	}
	return s
}

func (s pathSnapshot) restore() error {
	if !s.existed {
		return os.RemoveAll(s.abs)
	}
	if err := os.MkdirAll(filepath.Dir(s.abs), 0o755); err != nil {
		return err
	}
	return os.WriteFile(s.abs, []byte(s.content), 0o644)
}

type planStep struct {
	op      applyOp
	dstAbs  string
	srcAbs  string // move 专用
	snaps   []pathSnapshot
	trashTo string // trash 落点
}

type applyPlan struct {
	steps []planStep
}

// plan 解析路径、校验重叠、校验 CAS、快照全部受影响路径。
func (t *ApplyChangesTool) plan(ops []applyOp) (*applyPlan, error) {
	p := &applyPlan{}
	claimed := map[string]int{} // canonical 目标 → 首个声明它的操作序号
	claim := func(real string, opIdx int) error {
		if owner, clash := claimed[real]; clash && owner != opIdx {
			return fmt.Errorf("overlapping target %s (op %d vs %d)", real, owner, opIdx)
		}
		claimed[real] = opIdx
		return nil
	}
	for i, op := range ops {
		step := planStep{op: op}
		switch op.Type {
		case "create-file", "patch-file", "create-directory", "trash":
			abs, err := t.Root.Resolve(op.Path, workspace.ModeWrite)
			if err != nil {
				return nil, fmt.Errorf("op %d: %w", i, err)
			}
			step.dstAbs = abs
			// 同路径的顺序依赖（patch→trash 等）合法；只有 create-* 与
			// move 的最终目标不允许二义（两条操作都声称产出它）。
			if op.Type == "create-file" || op.Type == "create-directory" {
				if err := claim(abs, i); err != nil {
					return nil, err
				}
			}
			step.snaps = append(step.snaps, snapPath(abs))
			if op.Type == "patch-file" {
				if _, err := os.ReadFile(abs); err != nil {
					return nil, fmt.Errorf("op %d: patch target %s: %w", i, op.Path, err)
				}
				if op.ExpectedSHA256 != "" {
					cur, _ := os.ReadFile(abs)
					if got := sha256Hex(cur); got != op.ExpectedSHA256 {
						return nil, fmt.Errorf("op %d: sha mismatch for %s: want %s got %s", i, op.Path, op.ExpectedSHA256, got)
					}
				}
			}
			if op.Type == "trash" {
				if _, err := os.Stat(abs); err != nil {
					return nil, fmt.Errorf("op %d: trash target %s: %w", i, op.Path, err)
				}
				step.trashTo = filepath.Join(t.Root.Path, trashDirName,
					fmt.Sprintf("%d_%s", time.Now().UnixNano(), filepath.Base(abs)))
			}
		case "move":
			src, err := t.Root.Resolve(op.From, workspace.ModeWrite)
			if err != nil {
				return nil, fmt.Errorf("op %d: %w", i, err)
			}
			dst, err := t.Root.Resolve(op.To, workspace.ModeWrite)
			if err != nil {
				return nil, fmt.Errorf("op %d: %w", i, err)
			}
			step.srcAbs, step.dstAbs = src, dst
			// 源存在性与 CAS 在 apply 时复核（预检只做解析与重叠），
			// 使 apply 期失败可触发真实回滚。
			if err := claim(src, i); err != nil {
				return nil, err
			}
			if err := claim(dst, i); err != nil {
				return nil, err
			}
			step.snaps = append(step.snaps, snapPath(src), snapPath(dst))
		default:
			return nil, fmt.Errorf("op %d: unknown type %q", i, op.Type)
		}
		p.steps = append(p.steps, step)
	}
	return p, nil
}

func cur2(abs string) []byte {
	b, _ := os.ReadFile(abs)
	return b
}

// rollback 把前 applied 步恢复到快照态（逆序）。trash 的快照恢复源路径；
// 移入 trash 的副本留在恢复区，不造成数据丢失。
func (p *applyPlan) rollback(root *workspace.Root, applied int) {
	for i := applied - 1; i >= 0; i-- {
		for _, s := range p.steps[i].snaps {
			_ = s.restore()
		}
	}
}

// apply 执行单步。
func (s planStep) apply(root *workspace.Root) error {
	switch s.op.Type {
	case "create-file":
		if err := os.MkdirAll(filepath.Dir(s.dstAbs), 0o755); err != nil {
			return err
		}
		return os.WriteFile(s.dstAbs, []byte(s.op.Content), 0o644)
	case "create-directory":
		return os.MkdirAll(s.dstAbs, 0o755)
	case "patch-file":
		cur, err := os.ReadFile(s.dstAbs)
		if err != nil {
			return err
		}
		if s.op.ExpectedSHA256 != "" {
			if got := sha256Hex(cur); got != s.op.ExpectedSHA256 {
				return fmt.Errorf("sha mismatch: want %s got %s", s.op.ExpectedSHA256, got)
			}
		}
		if !strings.Contains(string(cur), s.op.OldText) {
			return fmt.Errorf("oldText not found in %s", s.op.Path)
		}
		return os.WriteFile(s.dstAbs, []byte(strings.Replace(string(cur), s.op.OldText, s.op.NewText, 1)), 0o644)
	case "move":
		data, err := os.ReadFile(s.srcAbs)
		if err != nil {
			return fmt.Errorf("move source %s: %w", s.op.From, err)
		}
		if s.op.ExpectedSHA256 != "" {
			if got := sha256Hex(data); got != s.op.ExpectedSHA256 {
				return fmt.Errorf("sha mismatch: want %s got %s", s.op.ExpectedSHA256, got)
			}
		}
		if err := os.MkdirAll(filepath.Dir(s.dstAbs), 0o755); err != nil {
			return err
		}
		return os.Rename(s.srcAbs, s.dstAbs)
	case "trash":
		if err := os.MkdirAll(filepath.Dir(s.trashTo), 0o755); err != nil {
			return err
		}
		return os.Rename(s.dstAbs, s.trashTo)
	}
	return fmt.Errorf("unknown op %s", s.op.Type)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// errString 包装静态错误串。
func errString(s string) error { return &pathError{msg: s} }

type pathError struct{ msg string }

func (e *pathError) Error() string { return e.msg }
