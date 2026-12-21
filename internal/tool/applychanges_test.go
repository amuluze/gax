package tool

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/internal/agent"
)

func applyArgs(t *testing.T, ops string) agent.ToolCall {
	t.Helper()
	return agent.ToolCall{ID: "ac1", Name: "apply_changes", Arguments: []byte(ops), RawArguments: ops}
}

func shaOf(t *testing.T, s string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// 满意路径：create + patch + move + trash 混合批次。
func TestApplyChangesHappyPath(t *testing.T) {
	root := testRoot(t)
	// 预置将被 patch 与 move/trash 的文件。
	if err := os.WriteFile(filepath.Join(root.Path, "a.txt"), []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Path, "old.txt"), []byte("obsolete"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := &ApplyChangesTool{Root: root}
	res, err := tool.Execute(agent.ToolExecContext{}, applyArgs(t, `{"operations":[
		{"type":"create-file","path":"src/new.go","content":"package main"},
		{"type":"patch-file","path":"a.txt","oldText":"world","newText":"gax","expectedSha256":"`+shaOf(t, "hello world")+`"},
		{"type":"move","from":"old.txt","to":"docs/moved.txt"},
		{"type":"trash","path":"a.txt"}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "applied 4 operations") {
		t.Fatalf("result: %s", res.Content)
	}
	// create 落盘。
	if data, _ := os.ReadFile(filepath.Join(root.Path, "src", "new.go")); string(data) != "package main" {
		t.Fatalf("create: %q", data)
	}
	// patch 生效后又被 trash → 文件不在，但在恢复区。
	if _, err := os.Stat(filepath.Join(root.Path, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("trash target must be gone: %v", err)
	}
	ents, _ := os.ReadDir(filepath.Join(root.Path, trashDirName))
	if len(ents) != 1 {
		t.Fatalf("trash entries = %d", len(ents))
	}
	// move 生效。
	if data, _ := os.ReadFile(filepath.Join(root.Path, "docs", "moved.txt")); string(data) != "obsolete" {
		t.Fatalf("move: %q", data)
	}
}

// 失败回滚：第 3 条 move 源缺失 → 前面 create/patch 全部还原。
func TestApplyChangesRollback(t *testing.T) {
	root := testRoot(t)
	if err := os.WriteFile(filepath.Join(root.Path, "b.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := &ApplyChangesTool{Root: root}
	// apply 期失败（oldText 缺失）→ 以 error 返回（loop 层转错误结果），前两步回滚。
	_, err := tool.Execute(agent.ToolExecContext{}, applyArgs(t, `{"operations":[
		{"type":"create-file","path":"x.txt","content":"transient"},
		{"type":"patch-file","path":"b.txt","oldText":"keep","newText":"changed"},
		{"type":"patch-file","path":"b.txt","oldText":"no-such-substring","newText":"z"}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "rolled back 2 ops") {
		t.Fatalf("err = %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(root.Path, "b.txt")); string(data) != "keep" {
		t.Fatalf("patch not rolled back: %q", data)
	}
	if _, err := os.Stat(filepath.Join(root.Path, "x.txt")); !os.IsNotExist(err) {
		t.Fatal("create not rolled back")
	}
}

// patch CAS 冲突：期望哈希不符 → 预检拒绝，无副作用。
func TestApplyChangesShaMismatch(t *testing.T) {
	root := testRoot(t)
	if err := os.WriteFile(filepath.Join(root.Path, "c.txt"), []byte("actual"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := &ApplyChangesTool{Root: root}
	// 预检失败以 error 返回（loop 层转错误结果），文件无副作用。
	_, err := tool.Execute(agent.ToolExecContext{}, applyArgs(t, `{"operations":[
		{"type":"patch-file","path":"c.txt","oldText":"actual","newText":"x","expectedSha256":"`+strings.Repeat("0", 64)+`"}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "sha mismatch") {
		t.Fatalf("err = %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(root.Path, "c.txt")); string(data) != "actual" {
		t.Fatalf("file must be untouched: %q", data)
	}
}

// 互不重叠校验：同目标两条操作拒绝。
func TestApplyChangesOverlapRejected(t *testing.T) {
	root := testRoot(t)
	tool := &ApplyChangesTool{Root: root}
	_, err := tool.Execute(agent.ToolExecContext{}, applyArgs(t, `{"operations":[
		{"type":"create-file","path":"d.txt","content":"1"},
		{"type":"create-file","path":"./d.txt","content":"2"}
	]}`))
	if err == nil || !strings.Contains(err.Error(), "overlapping") {
		t.Fatalf("err = %v", err)
	}
}

// 上限：33 条拒绝；单文件超 1MiB 拒绝。
func TestApplyChangesLimits(t *testing.T) {
	root := testRoot(t)
	tool := &ApplyChangesTool{Root: root}

	var sb strings.Builder
	sb.WriteString(`{"operations":[`)
	for range 33 {
		sb.WriteString(`{"type":"create-directory","path":"d1"},`)
	}
	sb.WriteString(`{"type":"create-directory","path":"d2"}]}`)
	if _, err := tool.Execute(agent.ToolExecContext{}, applyArgs(t, sb.String())); err == nil || !strings.Contains(err.Error(), "exceeds max 32") {
		t.Fatalf("err = %v", err)
	}

	big := strings.Repeat("x", 1<<20+1)
	_, err := tool.Execute(agent.ToolExecContext{}, agent.ToolCall{ID: "ac2", Name: "apply_changes",
		Arguments:    []byte(`{"operations":[{"type":"create-file","path":"big.txt","content":"` + big + `"}]}`),
		RawArguments: `{"operations":[{"type":"create-file","path":"big.txt","content":"` + big + `"}]}`})
	if err == nil || !strings.Contains(err.Error(), "1MiB") {
		t.Fatalf("err = %v", err)
	}
}
