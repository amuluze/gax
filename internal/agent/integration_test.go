// 集成测试：agent loop × 沙箱工具 × SQLite × demo transport 的纵切闭环。
// 外部测试包避免与 tool/store 的内部测试冲突。
package agent_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/provider"
	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/internal/tool"
	"github.com/amu/gax/internal/workspace"
)

// 纵切验收（docs/plans/001-mvp-rewrite.md A1+A5+A8 live 面等价物）：
// demo 脚本 → write 工具（沙箱落地）→ bash 工具（seatbelt 内回读）→ 文本收口，
// 全部消息持久化进 SQLite，可重启读回。
func TestVerticalSlice(t *testing.T) {
	dir := t.TempDir()
	wsReal, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	root := &workspace.Root{Path: wsReal}

	st, err := store.Open(filepath.Join(dir, "gax.db"), filepath.Join(dir, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	reg := tool.NewMapRegistry()
	reg.Register(&tool.ReadTool{Root: root})
	reg.Register(&tool.WriteTool{Root: root})
	reg.Register(&tool.BashTool{Root: root})

	script := []provider.Round{
		{
			{Type: agent.EvStart, ResponseModel: "demo"},
			{Type: agent.EvToolCallStart, Index: 0, ToolID: "c1", ToolName: "write"},
			{Type: agent.EvToolCallDelta, Index: 0, ArgumentsDelta: `{"path":"notes.txt","content":"from agent"}`},
			{Type: agent.EvToolCallEnd, Index: 0},
			{Type: agent.EvDone, StopReason: agent.StopToolUse},
		},
		{
			{Type: agent.EvStart},
			{Type: agent.EvToolCallStart, Index: 0, ToolID: "c2", ToolName: "bash"},
			{Type: agent.EvToolCallDelta, Index: 0, ArgumentsDelta: `{"command":"cat notes.txt && echo sandbox=$GAX_SANDBOX"}`},
			{Type: agent.EvToolCallEnd, Index: 0},
			{Type: agent.EvDone, StopReason: agent.StopToolUse},
		},
		{
			{Type: agent.EvStart},
			{Type: agent.EvTextDelta, ContentIndex: 0, Delta: "完成：已写入并回读验证。"},
			{Type: agent.EvDone, StopReason: agent.StopStop,
				Usage: &agent.TokenUsage{InputTokens: 100, OutputTokens: 20}},
		},
	}
	transport := &provider.DemoTransport{Rounds: script}

	runner := &agent.Runner{
		Transport: transport,
		Tools:     reg,
		Limits:    agent.DefaultLimits(),
		Approvals: tool.AllowAllGate{},
		Externalizer: agent.ExternalizeFunc(func(kind, content string) (*agent.ArtifactRef, error) {
			return st.SaveArtifact(kind, content)
		}),
	}

	sessID := agent.NewID("sess")
	if err := st.CreateSession(store.Session{ID: sessID, Workspace: wsReal, Provider: "demo"}); err != nil {
		t.Fatal(err)
	}
	res, err := runner.Run(context.Background(), sessID, nil, "请记录笔记并验证")
	if err != nil {
		t.Fatal(err)
	}
	if res.StopReason != agent.StopStop {
		t.Fatalf("stop=%v err=%s", res.StopReason, res.Error)
	}
	if res.ToolCalls != 2 {
		t.Fatalf("toolCalls=%d, want 2", res.ToolCalls)
	}

	// 持久化本 run 消息（对齐 main.runTurn 行为）。
	for _, m := range res.Messages {
		if err := st.AppendMessage(sessID, m); err != nil {
			t.Fatal(err)
		}
	}

	// 沙箱落地证据：write 真实落盘，bash 在 seatbelt 内回读。
	raw, err := os.ReadFile(filepath.Join(wsReal, "notes.txt"))
	if err != nil || string(raw) != "from agent" {
		t.Fatalf("notes.txt: %q err=%v", raw, err)
	}
	// 序列：user(0) assistant(c1)(1) tool(write)(2) assistant(c2)(3) tool(bash)(4) assistant(5)
	bashMsg := res.Messages[4]
	if bashMsg.Role != agent.RoleTool || !strings.Contains(bashMsg.TextContent(), "from agent") ||
		!strings.Contains(bashMsg.TextContent(), "sandbox=1") {
		t.Fatalf("bash tool message: %+v text=%q", bashMsg.Role, bashMsg.TextContent())
	}

	// 持久化证据：重启 store 读回全部消息。
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := store.Open(filepath.Join(dir, "gax.db"), filepath.Join(dir, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	sessions, err := st2.ListSessions(10)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions after reopen: %d err=%v", len(sessions), err)
	}
	msgs, err := st2.ListMessages(sessID)
	if err != nil {
		t.Fatal(err)
	}
	// user, assistant(c1), tool(write), assistant(c2), tool(bash), assistant(stop) = 6
	if len(msgs) != 6 {
		t.Fatalf("persisted messages = %d, want 6", len(msgs))
	}
	if msgs[5].StopReason != agent.StopStop || !strings.Contains(msgs[5].TextContent(), "回读验证") {
		t.Fatalf("final message: %+v", msgs[5])
	}
	if msgs[5].Usage == nil || msgs[5].Usage.Billable() != 120 {
		t.Fatalf("usage: %+v", msgs[5].Usage)
	}
}
