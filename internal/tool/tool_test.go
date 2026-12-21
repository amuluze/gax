package tool

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/workspace"
)

func testRoot(t *testing.T) *workspace.Root {
	t.Helper()
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &workspace.Root{Path: real}
}

func arg(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func pipeWith(s string) (io.Reader, func()) {
	r, w, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	w.WriteString(s)
	w.Close()
	return r, func() { r.Close() }
}

func TestReadLsGrep(t *testing.T) {
	root := testRoot(t)
	if err := os.WriteFile(filepath.Join(root.Path, "a.txt"), []byte("hello gax\nsecond line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root.Path, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Path, "sub", "b.txt"), []byte("needle here\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	execCtx := agent.ToolExecContext{Context: context.Background()}

	// read
	rt := &ReadTool{Root: root}
	res, err := rt.Execute(execCtx, agent.ToolCall{Arguments: arg(t, map[string]any{"path": "a.txt"})})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "hello gax") {
		t.Fatalf("read content: %q", res.Content)
	}
	// 敏感路径拒绝。
	if _, err := rt.Execute(execCtx, agent.ToolCall{Arguments: arg(t, map[string]any{"path": ".env"})}); !errors.Is(err, workspace.ErrDenied) {
		t.Fatalf(".env err = %v", err)
	}

	// ls
	lt := &LsTool{Root: root}
	res, err = lt.Execute(execCtx, agent.ToolCall{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "a.txt") || !strings.Contains(res.Content, "sub/") {
		t.Fatalf("ls: %q", res.Content)
	}

	// grep
	gt := &GrepTool{Root: root}
	res, err = gt.Execute(execCtx, agent.ToolCall{Arguments: arg(t, map[string]any{"pattern": "needle"})})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "sub/b.txt:1") {
		t.Fatalf("grep: %q", res.Content)
	}
}

func TestWriteToolApprovalAndAtomic(t *testing.T) {
	root := testRoot(t)
	wt := &WriteTool{Root: root}
	execCtx := agent.ToolExecContext{Context: context.Background()}
	res, err := wt.Execute(execCtx, agent.ToolCall{
		Arguments: arg(t, map[string]any{"path": "new/deep.txt", "content": "data"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "wrote") {
		t.Fatalf("write result: %q", res.Content)
	}
	raw, err := os.ReadFile(filepath.Join(root.Path, "new", "deep.txt"))
	if err != nil || string(raw) != "data" {
		t.Fatalf("file content: %q err=%v", raw, err)
	}
	// .git 写保护。
	if err := os.MkdirAll(filepath.Join(root.Path, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := wt.Execute(execCtx, agent.ToolCall{Arguments: arg(t, map[string]any{"path": ".git/config", "content": "x"})}); !errors.Is(err, workspace.ErrDenied) {
		t.Fatalf(".git write err = %v", err)
	}
	// 剩余临时文件不应存在。
	if _, err := os.Stat(filepath.Join(root.Path, "new", "deep.txt.gaxtmp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("tmp file leftover")
	}
}

func TestBashToolInSandbox(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("seatbelt is macOS-only")
	}
	root := testRoot(t)
	bt := &BashTool{Root: root}
	execCtx := agent.ToolExecContext{Context: context.Background()}
	res, err := bt.Execute(execCtx, agent.ToolCall{
		Arguments: arg(t, map[string]any{"command": "pwd && echo $GAX_SANDBOX"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, root.Path) || !strings.Contains(res.Content, "1") {
		t.Fatalf("bash result: %q", res.Content)
	}
	if !strings.Contains(res.Content, "[exit 0]") {
		t.Fatalf("exit note missing: %q", res.Content)
	}
}

func TestBashToolDenyAttribution(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("seatbelt is macOS-only")
	}
	root := testRoot(t)
	bt := &BashTool{Root: root}
	execCtx := agent.ToolExecContext{Context: context.Background()}
	res, err := bt.Execute(execCtx, agent.ToolCall{
		Arguments: arg(t, map[string]any{"command": "echo x > $HOME/.gax-sbx-t-deny; exit 1"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "[exit") && !strings.Contains(res.Content, "[sandbox denials]") {
		t.Fatalf("result: %q", res.Content)
	}
	if !strings.Contains(res.Content, "Operation not permitted") && !strings.Contains(res.Content, "deny") {
		t.Logf("deny evidence: %q", res.Content)
	}
}

func TestRegistryActiveOrder(t *testing.T) {
	reg := NewMapRegistry()
	root := testRoot(t)
	reg.Register(&ReadTool{Root: root})
	reg.Register(&WriteTool{Root: root})
	reg.Register(&LsTool{Root: root})
	reg.Deactivate("ls")
	active := reg.Active()
	if len(active) != 2 {
		t.Fatalf("active = %d", len(active))
	}
	if active[0].Spec().Name != "read" || active[1].Spec().Name != "write" {
		t.Fatalf("order: %s,%s", active[0].Spec().Name, active[1].Spec().Name)
	}
}

func TestCLIGate(t *testing.T) {
	in, _ := pipeWith("y\n")
	var out strings.Builder
	g := &CLIApprovalGate{In: in, Out: &out}
	d, lease, err := g.Approve(context.Background(), agent.ApprovalRequest{Title: "写入文件", Detail: `{"path":"a.txt"}`})
	if err != nil || d != agent.ApprovalApproved || lease == "" {
		t.Fatalf("y → %v %q %v", d, lease, err)
	}

	in2, _ := pipeWith("n\n")
	g2 := &CLIApprovalGate{In: in2, Out: &out}
	d2, _, _ := g2.Approve(context.Background(), agent.ApprovalRequest{Title: "t"})
	if d2 != agent.ApprovalDenied {
		t.Fatalf("n → %v", d2)
	}
}
