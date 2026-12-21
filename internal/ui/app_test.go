package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/provider"
	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/internal/tool"
	"github.com/amu/gax/internal/workspace"
)

// openDriver 以真实 painter/路由（无窗口）打开页面。
func openDriver(t *testing.T, m *Model, delivery *app.Delivery) *app.Driver {
	t.Helper()
	theme := gfx.DarkTheme()
	page := ui.NewPage(ui.PageConfig{View: m.page, Theme: &theme})
	driver, err := app.NewDriver(desktop.Configure(page, app.Config{
		Title: "gax", Width: 1180, Height: 780, Delivery: delivery,
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	return driver
}

// clickLabel 找到 label 精确匹配的控件点中心。
func clickLabel(t *testing.T, driver *app.Driver, label string) bool {
	t.Helper()
	for _, hit := range driver.Snapshot().Hits {
		if hit.Label == label {
			cx := hit.Bounds.X + hit.Bounds.Width/2
			cy := hit.Bounds.Y + hit.Bounds.Height/2
			if err := driver.Click(cx, cy); err != nil {
				t.Fatalf("click %s: %v", label, err)
			}
			return true
		}
	}
	return false
}

// pumpUntil 反复 drain delivery + repaint 直到 cond 成立或超时。
func pumpUntil(t *testing.T, driver *app.Driver, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_ = driver.Pump()
		_ = driver.Paint()
		if cond() {
			return
		}
	}
	t.Fatalf("timeout waiting for %s; budget=%q", what, "")
}

func newUIDeps(t *testing.T, rounds []provider.Round) (Deps, string, *store.Store) {
	t.Helper()
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := &workspace.Root{Path: real}
	dataDir := t.TempDir()
	st, err := store.Open(filepath.Join(dataDir, "gax.db"), filepath.Join(dataDir, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	reg := tool.NewMapRegistry()
	reg.Register(&tool.ReadTool{Root: root})
	reg.Register(&tool.WriteTool{Root: root})
	reg.Register(&tool.BashTool{Root: root})
	deps := Deps{
		Workspace:      root,
		Registry:       reg,
		Store:          st,
		Transport:      &provider.DemoTransport{Rounds: rounds, ModelName: "gax-demo"},
		Limits:         agent.DefaultLimits(),
		WorkspaceLabel: real,
		ModelLabel:     "demo · gax-demo",
	}
	return deps, real, st
}

func snapText(t *testing.T, driver *app.Driver) string {
	t.Helper()
	var b strings.Builder
	for _, l := range driver.Snapshot().Labels {
		b.WriteString(l.Value)
		b.WriteByte('\n')
	}
	return b.String()
}

// A9 headless 面：三区布局渲染 + 提交 → 流式回答 → 状态条。
func TestWindowSmokeChat(t *testing.T) {
	deps, _, st := newUIDeps(t, provider.DefaultDemoScript())
	delivery := &app.Delivery{}
	m := NewModel(deps)
	m.delivery = delivery
	m.split.Pos = 220
	driver := openDriver(t, m, delivery)

	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	text := snapText(t, driver)
	for _, want := range []string{"gax", "会话", "标准模式", "任务"} {
		if !strings.Contains(text, want) {
			t.Fatalf("layout missing %q\n%s", want, text)
		}
	}

	// 提交一句。
	m.input = "看看这个项目"
	if !clickLabel(t, driver, "发送") {
		t.Fatal("发送 button not found")
	}
	pumpUntil(t, driver, func() bool { return !m.running && strings.Contains(m.budget, "计费") }, "run finish")

	text = snapText(t, driver)
	if !strings.Contains(text, "看看这个项目") {
		t.Fatal("user bubble missing")
	}
	// markdown 控件的文字走字形绘制不进 Snapshot 标签：断言模型里的流式源。
	var mdSource string
	for _, it := range m.items {
		if it.role == agent.RoleAssistant && it.md != nil {
			mdSource = it.md.Source
		}
	}
	if !strings.Contains(mdSource, "确定性脚本回放") {
		t.Fatalf("assistant markdown source: %q items=%d", mdSource, len(m.items))
	}
	if !strings.Contains(m.budget, "结束 stop") {
		t.Fatalf("budget: %q", m.budget)
	}
	// 持久化：会话落库。
	sessions, err := st.ListSessions(10)
	if err != nil || len(sessions) == 0 {
		t.Fatalf("sessions: %d err=%v", len(sessions), err)
	}
}

// A5 UI 面：write 工具触发审批弹窗 → 允许 → 沙箱落盘。
func TestWindowApprovalDialog(t *testing.T) {
	rounds := []provider.Round{{
		{Type: agent.EvStart},
		{Type: agent.EvToolCallStart, Index: 0, ToolID: "c1", ToolName: "write"},
		{Type: agent.EvToolCallDelta, Index: 0, ArgumentsDelta: `{"path":"ui.txt","content":"approved"}`},
		{Type: agent.EvToolCallEnd, Index: 0},
		{Type: agent.EvDone, StopReason: agent.StopToolUse},
	}, {
		{Type: agent.EvStart},
		{Type: agent.EvTextDelta, ContentIndex: 0, Delta: "已写入。"},
		{Type: agent.EvDone, StopReason: agent.StopStop},
	}}
	deps, ws, _ := newUIDeps(t, rounds)
	delivery := &app.Delivery{}
	m := NewModel(deps)
	m.delivery = delivery
	m.split.Pos = 220
	driver := openDriver(t, m, delivery)

	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	m.input = "写一个文件"
	if !clickLabel(t, driver, "发送") {
		t.Fatal("发送 button not found")
	}
	// 审批弹窗出现。
	pumpUntil(t, driver, func() bool { return m.approvalOpen && m.approvalSeen }, "approval dialog")
	text := snapText(t, driver)
	if !strings.Contains(text, "允许执行？") || !strings.Contains(text, "允许一次") {
		t.Fatalf("dialog missing:\n%s", text)
	}
	// 点允许。
	if !clickLabel(t, driver, "允许一次") {
		t.Fatal("allow button not found")
	}
	pumpUntil(t, driver, func() bool { return !m.running }, "tool run finish")
	if _, err := os.Stat(filepath.Join(ws, "ui.txt")); err != nil {
		t.Fatalf("approved write did not land: %v", err)
	}
	if len(m.history) == 0 || m.history[2].Role != agent.RoleTool ||
		strings.Contains(m.history[2].TextContent(), "error:") {
		t.Fatalf("tool history: %+v", m.history)
	}
}

// 拒绝路径：弹窗 → 拒绝 → 工具不执行。
func TestWindowApprovalDeny(t *testing.T) {
	rounds := []provider.Round{{
		{Type: agent.EvStart},
		{Type: agent.EvToolCallStart, Index: 0, ToolID: "c1", ToolName: "write"},
		{Type: agent.EvToolCallDelta, Index: 0, ArgumentsDelta: `{"path":"no.txt","content":"x"}`},
		{Type: agent.EvToolCallEnd, Index: 0},
		{Type: agent.EvDone, StopReason: agent.StopToolUse},
	}, {
		{Type: agent.EvStart},
		{Type: agent.EvTextDelta, ContentIndex: 0, Delta: "好的，不写。"},
		{Type: agent.EvDone, StopReason: agent.StopStop},
	}}
	deps, ws, _ := newUIDeps(t, rounds)
	delivery := &app.Delivery{}
	m := NewModel(deps)
	m.delivery = delivery
	m.split.Pos = 220
	driver := openDriver(t, m, delivery)

	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	m.input = "试着写文件"
	if !clickLabel(t, driver, "发送") {
		t.Fatal("发送 button not found")
	}
	pumpUntil(t, driver, func() bool { return m.approvalOpen && m.approvalSeen }, "approval dialog")
	if !clickLabel(t, driver, "拒绝") {
		t.Fatal("deny button not found")
	}
	pumpUntil(t, driver, func() bool { return !m.running }, "deny finish")
	if _, err := os.Stat(filepath.Join(ws, "no.txt")); !os.IsNotExist(err) {
		t.Fatal("denied write must not land")
	}
	if len(m.history) < 3 || !strings.Contains(m.history[2].TextContent(), "用户拒绝") {
		t.Fatalf("deny message: %+v", m.history)
	}
}
