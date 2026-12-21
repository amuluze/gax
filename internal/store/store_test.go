package store

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/internal/agent"
)

func openTest(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "gax.db"), filepath.Join(dir, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, dir
}

// A8：会话/消息 round-trip。
func TestSessionMessageRoundTrip(t *testing.T) {
	s, _ := openTest(t)
	sess := Session{ID: agent.NewID("sess"), Title: "测试会话", Workspace: "/tmp/x", Provider: "demo", Model: "gax-demo"}
	if err := s.CreateSession(sess); err != nil {
		t.Fatal(err)
	}
	in := []agent.Message{
		agent.NewUserMessage("第一问"),
		{
			ID: agent.NewID("msg"), Role: agent.RoleAssistant, StopReason: agent.StopToolUse,
			Blocks: []agent.Block{
				agent.TextBlock{Text: "我看一下"},
				agent.ToolCallBlock{Call: agent.ToolCall{ID: "c1", Name: "read", RawArguments: `{"path":"a"}`}},
			},
		},
		agent.NewToolResultMessage("read", "c1", "content..."),
	}
	for _, m := range in {
		if err := s.AppendMessage(sess.ID, m); err != nil {
			t.Fatal(err)
		}
	}
	out, err := s.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 3 {
		t.Fatalf("messages = %d", len(out))
	}
	if out[0].TextContent() != "第一问" {
		t.Fatalf("user content: %q", out[0].TextContent())
	}
	calls := out[1].ToolCalls()
	if len(calls) != 1 || calls[0].Name != "read" || calls[0].ID != "c1" {
		t.Fatalf("tool call round-trip: %+v", calls)
	}
	if out[2].ToolCallID != "c1" || out[2].Role != agent.RoleTool {
		t.Fatalf("tool result: %+v", out[2])
	}
	sessions, err := s.ListSessions(10)
	if err != nil || len(sessions) != 1 || sessions[0].Title != "测试会话" {
		t.Fatalf("sessions: %+v err=%v", sessions, err)
	}
	// Touch 更新标题。
	if err := s.TouchSession(sess.ID, "改名"); err != nil {
		t.Fatal(err)
	}
	sessions, _ = s.ListSessions(10)
	if sessions[0].Title != "改名" {
		t.Fatalf("title: %q", sessions[0].Title)
	}
}

// A4：Artifact 内容寻址 + 校验。
func TestArtifactStore(t *testing.T) {
	s, _ := openTest(t)
	content := strings.Repeat("artifact-", 40000) // > 256KiB
	ref, err := s.SaveArtifact("text", content)
	if err != nil {
		t.Fatal(err)
	}
	if ref.Size != int64(len(content)) || ref.Kind != "text" || len(ref.SHA256) != 64 {
		t.Fatalf("ref: %+v", ref)
	}
	got, err := s.ReadArtifact(ref)
	if err != nil || got != content {
		t.Fatalf("read back: len=%d err=%v", len(got), err)
	}
	// 二次保存同内容：幂等（同 sha）。
	ref2, err := s.SaveArtifact("text", content)
	if err != nil || ref2.SHA256 != ref.SHA256 {
		t.Fatalf("dedupe: %+v vs %+v", ref2, ref)
	}
	// 篡改检测。
	tampered := *ref
	tampered.SHA256 = "deadbeef" + ref.SHA256[8:]
	if _, err := s.ReadArtifact(&tampered); err == nil {
		t.Fatal("tampered sha must fail")
	}
}

// schema 降级拒绝。
func TestSchemaDowngradeRejected(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "gax.db"), filepath.Join(dir, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	// 手动把版本改成未来代（模拟更高版本的库）。
	if _, err := s.db.Exec(`UPDATE meta SET value='99' WHERE key='schema_version'`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	// 重新打开应拒绝（降级打开 fail-closed）。
	db2, err := Open(filepath.Join(dir, "gax.db"), filepath.Join(dir, "artifacts"))
	if err == nil {
		db2.Close()
		t.Fatal("downgrade open must be rejected")
	}
}
