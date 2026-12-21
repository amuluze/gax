package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/provider"
	"github.com/amu/gax/internal/store"
	"github.com/vivaui/viva/app"
)

// seedBranchFixture 造父会话：user → assistant(tool call) → tool → assistant(text) → user。
func seedBranchFixture(t *testing.T, m *Model) store.Session {
	t.Helper()
	parent := store.Session{ID: agent.NewID("sess"), Workspace: m.deps.Workspace.Path, Provider: "ui", Title: "父会话"}
	if err := m.deps.Store.CreateSession(parent); err != nil {
		t.Fatal(err)
	}
	assistant := agent.Message{
		ID:   agent.NewID("msg"),
		Role: agent.RoleAssistant,
		Blocks: []agent.Block{agent.ToolCallBlock{Call: agent.ToolCall{
			ID: "c1", Name: "ls", RawArguments: "{}", Arguments: []byte("{}"),
		}}},
	}
	msgs := []agent.Message{
		agent.NewUserMessage("列出文件"),
		assistant,
		agent.NewToolResultMessage("ls", "c1", "[]"),
		{
			ID: agent.NewID("msg"), Role: agent.RoleAssistant,
			Blocks: []agent.Block{agent.TextBlock{Text: "目录是空的"}},
		},
		agent.NewUserMessage("谢谢"),
	}
	for _, msg := range msgs {
		if err := m.deps.Store.AppendMessage(parent.ID, msg); err != nil {
			t.Fatal(err)
		}
	}
	m.reloadRows()
	return parent
}

func findSessionByTitle(m *Model, suffix string) (store.Session, bool) {
	for _, r := range m.rows {
		if strings.HasSuffix(r.Title, suffix) {
			return r, true
		}
	}
	return store.Session{}, false
}

func paintN(t *testing.T, driver *app.Driver, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := driver.Pump(); err != nil {
			t.Fatalf("pump: %v", err)
		}
		if err := driver.Paint(); err != nil {
			t.Fatalf("paint: %v", err)
		}
	}
}

// clickAndWait 点击命中标签并等 cond（budget/状态变化）成立。
func clickAndWait(t *testing.T, driver *app.Driver, label string, cond func() bool) {
	t.Helper()
	if !clickLabel(t, driver, label) {
		var labels []string
		for _, h := range driver.Snapshot().Hits {
			labels = append(labels, h.Label)
		}
		t.Fatalf("按钮缺失 %q: hits=%v", label, labels)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_ = driver.Pump()
		if err := driver.Paint(); err != nil {
			t.Fatalf("paint: %v", err)
		}
		if cond() {
			return
		}
	}
	t.Fatalf("点击 %q 后条件未成立", label)
}

// TestBranchSelectedWholeSession 分支 = 全量前缀复制 + 切换到子会话（真实表面点击）。
func TestBranchSelectedWholeSession(t *testing.T) {
	deps, _, _ := newUIDeps(t, provider.DefaultDemoScript())
	m := NewModel(deps)
	delivery := &app.Delivery{}
	m.delivery = delivery
	m.split.Pos = 220
	parent := seedBranchFixture(t, m)
	driver := openDriver(t, m, delivery)
	paintN(t, driver, 2)

	// 点击父会话行选中，再点「分支」。
	clickAndWait(t, driver, "父会话", func() bool { return m.list.Selected() >= 0 })
	clickAndWait(t, driver, "分支", func() bool {
		return m.sessID != "" && m.sessID != parent.ID && len(m.history) == 5
	})

	if m.sessID == "" || m.sessID == parent.ID {
		t.Fatalf("sess = %q", m.sessID)
	}
	childID := m.sessID
	msgs, err := m.deps.Store.ListMessages(childID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 5 {
		t.Fatalf("child messages = %d, want 5", len(msgs))
	}
	if len(m.history) != 5 {
		t.Fatalf("history = %d, want 5", len(m.history))
	}
	child, ok := findSessionByTitle(m, store.BranchTitleSuffix("branch"))
	if !ok {
		t.Fatalf("树缺子会话: %v", m.rows)
	}
	if child.BranchKind != "branch" || child.ParentID != parent.ID {
		t.Fatalf("child lineage: kind=%s parent=%s", child.BranchKind, child.ParentID)
	}
}

// TestBranchSelectedRetryTrimsToBoundary 重试 = 截到含调用 assistant 的轮起点。
func TestBranchSelectedRetryTrimsToBoundary(t *testing.T) {
	deps, _, _ := newUIDeps(t, provider.DefaultDemoScript())
	m := NewModel(deps)
	delivery := &app.Delivery{}
	m.delivery = delivery
	m.split.Pos = 220
	parent := seedBranchFixture(t, m)
	driver := openDriver(t, m, delivery)
	paintN(t, driver, 2)

	clickAndWait(t, driver, "父会话", func() bool { return m.list.Selected() >= 0 })
	clickAndWait(t, driver, "重试", func() bool {
		return m.sessID != "" && m.sessID != parent.ID && len(m.history) == 1
	})

	msgs, err := m.deps.Store.ListMessages(m.sessID)
	if err != nil {
		t.Fatal(err)
	}
	// 边界 = tool call 所在轮前的 user → 前缀只含它。
	if len(msgs) != 1 || msgs[0].Role != agent.RoleUser || msgs[0].TextContent() != "列出文件" {
		t.Fatalf("retry 前缀 = %d 条, 首条=%v", len(msgs), roleOf(msgs))
	}
}

func roleOf(msgs []agent.Message) []agent.Role {
	out := make([]agent.Role, len(msgs))
	for i, m := range msgs {
		out[i] = m.Role
	}
	return out
}

// TestSwitchSessionResume 新会话清空上下文；切换回父会话恢复历史。
func TestSwitchSessionResume(t *testing.T) {
	deps, _, _ := newUIDeps(t, provider.DefaultDemoScript())
	m := NewModel(deps)
	parent := seedBranchFixture(t, m)
	m.newSession()
	if m.sessID == parent.ID || len(m.history) != 0 {
		t.Fatal("新会话应清空上下文")
	}
	if err := m.switchSession(parent.ID); err != nil {
		t.Fatal(err)
	}
	if m.sessID != parent.ID || len(m.history) != 5 {
		t.Fatalf("switch 失败: sess=%s history=%d", m.sessID, len(m.history))
	}
}

// TestBranchSelectedRejectsEmpty 空会话拒绝分支。
func TestBranchSelectedRejectsEmpty(t *testing.T) {
	deps, _, _ := newUIDeps(t, provider.DefaultDemoScript())
	m := NewModel(deps)
	empty := store.Session{ID: agent.NewID("sess"), Workspace: m.deps.Workspace.Path}
	if err := m.deps.Store.CreateSession(empty); err != nil {
		t.Fatal(err)
	}
	m.reloadRows()
	for i, r := range m.rows {
		if r.ID == empty.ID {
			m.list.Select(i)
		}
	}
	if _, err := m.branchSelected("branch"); err == nil {
		t.Fatal("空会话应拒绝")
	}
}
