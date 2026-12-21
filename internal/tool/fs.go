package tool

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/workspace"
)

const (
	maxReadBytes    = 1 << 20 // 1 MiB 文本读取上限
	maxGrepHits     = 100
	maxLsEntries    = 2000
	skipDirNames    = ".git"
	skipDirSuffixes = "" // Phase 1: gitignore-aware 遍历
)

func schemaMust(s string) string { return s }

// ReadTool 读取文本文件（绝对或工作区相对路径）。
type ReadTool struct{ Root *workspace.Root }

func (t *ReadTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{
		Name: "read", Label: "读取文件",
		Description: "读取工作区内文本文件。输入 {path, offset?, limit?}。",
		InputSchema: schemaMust(`{"type":"object","required":["path"],"properties":{"path":{"type":"string"},"offset":{"type":"integer"},"limit":{"type":"integer"}}}`),
	}
}

func (t *ReadTool) Execute(ctx agent.ToolExecContext, call agent.ToolCall) (agent.ToolResult, error) {
	var in struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := decodeArgs(call.Arguments, &in); err != nil {
		return errResult(err)
	}
	abs, err := t.Root.Resolve(in.Path, workspace.ModeRead)
	if err != nil {
		return errResult(err)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return errResult(err)
	}
	if len(data) > maxReadBytes {
		data = data[:maxReadBytes]
	}
	lines := strings.Split(string(data), "\n")
	start, end := 0, len(lines)
	if in.Offset > 0 {
		start = min(in.Offset-1, len(lines))
	}
	if in.Limit > 0 && start+in.Limit < end {
		end = start + in.Limit
	}
	var b strings.Builder
	for i := start; i < end; i++ {
		fmt.Fprintf(&b, "%6d\t%s\n", i+1, lines[i])
	}
	return agent.ToolResult{Content: b.String()}, nil
}

// LsTool 列目录。
type LsTool struct{ Root *workspace.Root }

func (t *LsTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{
		Name: "ls", Label: "列目录",
		Description: "列出工作区目录条目。输入 {path?}（默认根）。",
		InputSchema: schemaMust(`{"type":"object","properties":{"path":{"type":"string"}}}`),
	}
}

func (t *LsTool) Execute(ctx agent.ToolExecContext, call agent.ToolCall) (agent.ToolResult, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decodeArgs(call.Arguments, &in); err != nil {
		return errResult(err)
	}
	if in.Path == "" {
		in.Path = "."
	}
	abs, err := t.Root.Resolve(in.Path, workspace.ModeRead)
	if err != nil {
		return errResult(err)
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return errResult(err)
	}
	var b strings.Builder
	count := 0
	for _, e := range entries {
		if count >= maxLsEntries {
			b.WriteString("… 条目过多，已截断\n")
			break
		}
		info, ierr := e.Info()
		size := ""
		if ierr == nil && !e.IsDir() {
			size = fmt.Sprintf("%10d ", info.Size())
		} else if e.IsDir() {
			size = "       dir "
		}
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		fmt.Fprintf(&b, "%s%s\n", size, name)
		count++
	}
	return agent.ToolResult{Content: b.String()}, nil
}

// GrepTool 正则搜索（跳过 .git 等目录）。
type GrepTool struct{ Root *workspace.Root }

func (t *GrepTool) Spec() agent.ToolSpec {
	return agent.ToolSpec{
		Name: "grep", Label: "正则搜索",
		Description: "在工作区内按正则搜索文件内容。输入 {pattern, path?, max_results?}。",
		InputSchema: schemaMust(`{"type":"object","required":["pattern"],"properties":{"pattern":{"type":"string"},"path":{"type":"string"},"max_results":{"type":"integer"}}}`),
	}
}

func (t *GrepTool) Execute(ctx agent.ToolExecContext, call agent.ToolCall) (agent.ToolResult, error) {
	var in struct {
		Pattern    string `json:"pattern"`
		Path       string `json:"path"`
		MaxResults int    `json:"max_results"`
	}
	if err := decodeArgs(call.Arguments, &in); err != nil {
		return errResult(err)
	}
	re, err := regexp.Compile(in.Pattern)
	if err != nil {
		return errResult(fmt.Errorf("bad pattern: %w", err))
	}
	base := "."
	if in.Path != "" {
		base = in.Path
	}
	abs, err := t.Root.Resolve(base, workspace.ModeRead)
	if err != nil {
		return errResult(err)
	}
	max := in.MaxResults
	if max <= 0 || max > maxGrepHits {
		max = maxGrepHits
	}
	var b strings.Builder
	hits := 0
	truncated := false
	err = filepath.WalkDir(abs, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || hits >= max {
			if hits >= max {
				truncated = true
			}
			return fs.SkipAll
		}
		if d.IsDir() {
			if d.Name() == skipDirNames {
				return fs.SkipDir
			}
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil || len(data) > maxReadBytes {
			return nil
		}
		rel, rerr := filepath.Rel(abs, p)
		if rerr != nil {
			rel = p
		}
		for ln, line := range strings.Split(string(data), "\n") {
			if re.MatchString(line) {
				fmt.Fprintf(&b, "%s:%d: %s\n", rel, ln+1, truncateLine(line))
				hits++
				if hits >= max {
					truncated = true
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil && !errorsIsSkip(err) {
		return errResult(err)
	}
	if truncated {
		b.WriteString(fmt.Sprintf("… 命中超过 %d 条，已截断\n", max))
	}
	if b.Len() == 0 {
		return agent.ToolResult{Content: "（无命中）"}, nil
	}
	return agent.ToolResult{Content: b.String()}, nil
}

func errorsIsSkip(err error) bool { return false }

func truncateLine(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}

// decodeArgs 解析工具入参；空参按零值（ls 默认根等）。
func decodeArgs(raw json.RawMessage, v any) error {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "{}" {
		return nil
	}
	return json.Unmarshal(raw, v)
}

func errResult(err error) (agent.ToolResult, error) {
	return agent.ToolResult{}, err
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
